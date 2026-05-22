package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type connStats struct {
	total  atomic.Uint64
	active atomic.Int64
	failed atomic.Uint64
}

func (s *connStats) start() {
	s.total.Add(1)
	s.active.Add(1)
}

func (s *connStats) end(failed bool) {
	s.active.Add(-1)
	if failed {
		s.failed.Add(1)
	}
}

func handleClient(clientConn net.Conn, cfg *Config, stats *connStats, logger *slog.Logger) {
	enableTCPKeepAlive(clientConn)

	start := time.Now()
	clientAddr := clientConn.RemoteAddr().String()
	clientIP, clientPort := splitRemoteAddr(clientAddr)
	var backendConn net.Conn
	failed := true
	var sessionID int64
	sessionLog := SessionLog{
		ClientIP:   clientIP,
		ClientPort: clientPort,
		StartedAt:  start,
		Status:     "started",
	}

	stats.start()
	defer func() {
		stats.end(failed)
		dur := time.Since(start)
		logger.Info("connection done", "client", clientAddr, "duration", dur.String(), "failed", failed)
		if sessionID == 0 && cfg.DbPath != "" && failed {
			sessionID = createRouterSession(cfg, sessionLog, logger)
		}
		if sessionID > 0 && cfg.DbPath != "" {
			sessionLog.ID = sessionID
			sessionLog.EndedAt = time.Now()
			sessionLog.DurationMs = sessionLog.EndedAt.Sub(start).Milliseconds()
			if failed {
				sessionLog.Status = "failed"
				if sessionLog.FailureStage == "" {
					sessionLog.FailureStage = "unknown"
				}
			} else {
				sessionLog.Status = "success"
			}
			if err := finishExtendedSession(cfg.DbPath, sessionLog); err != nil {
				logger.Warn("end session failed", "err", err)
			}
		}
		_ = clientConn.Close()
		if backendConn != nil {
			_ = backendConn.Close()
		}
	}()

	_ = clientConn.SetReadDeadline(time.Now().Add(time.Duration(cfg.Server.ReadTimeout) * time.Second))

	// 1. X.224 Connection Request
	x224Req, err := recvTPKT(clientConn)
	if err != nil {
		sessionLog.FailureStage = "x224_request"
		sessionLog.FailureReason = err.Error()
		logger.Warn("recv TPKT failed", "client", clientAddr, "err", err)
		return
	}
	logger.Info("x224 received", "client", clientAddr, "len", len(x224Req))

	// 2. Send RDP Negotiation Response
	negResp := buildRdpNegResponse(x224Req, cfg.RdpNegotiation.Flags, cfg.RdpNegotiation.ForceSelectedProtocol)
	if _, err := clientConn.Write(negResp); err != nil {
		sessionLog.FailureStage = "negotiation_response"
		sessionLog.FailureReason = err.Error()
		logger.Warn("send neg response failed", "client", clientAddr, "err", err)
		return
	}
	logger.Debug("neg response sent", "client", clientAddr)

	// 3. TLS ClientHello + SNI
	tlsRecord, err := recvTLSRecord(clientConn)
	if err != nil {
		sessionLog.FailureStage = "tls_client_hello"
		sessionLog.FailureReason = err.Error()
		logger.Warn("recv TLS record failed", "client", clientAddr, "err", err)
		return
	}
	sni := parseSNIFromClientHello(tlsRecord)
	sessionLog.SNI = sni
	sessionLog.Subdomain = subdomainFromSNI(sni)
	logger.Info("sni parsed", "client", clientAddr, "sni", sni)

	// 4. Route decision
	var backend BackendConfig
	var found bool

	var routeResult *RouteLookupResult
	if sni != "" && cfg.DbPath != "" {
		result, err := lookupRouteForSNI(cfg.DbPath, sni)
		if err != nil {
			sessionLog.FailureStage = "route_lookup"
			sessionLog.FailureReason = err.Error()
			logger.Warn("db route lookup failed", "client", clientAddr, "sni", sni, "err", err)
			return
		}
		routeResult = result
		if result.DeviceID > 0 {
			deviceID := result.DeviceID
			sessionLog.DeviceID = &deviceID
			sessionLog.Subdomain = result.Subdomain
		}
		if result.Found && result.Allowed {
			backend = result.Backend
			found = true
		} else if result.FailureReason != "" {
			sessionLog.FailureStage = result.FailureStage
			sessionLog.FailureReason = result.FailureReason
			logger.Warn("db route rejected", "client", clientAddr, "sni", sni, "reason", result.FailureReason)
			if cfg.Security.RejectUnknownSni || result.Found {
				sessionID = createRouterSession(cfg, sessionLog, logger)
				return
			}
		}
	}

	if !found && sni != "" {
		if b, ok := cfg.Routes[sni]; ok {
			backend = b
			found = true
		}
	}

	if !found {
		if cfg.Security.RejectUnknownSni || !cfg.DefaultBackend.Enabled {
			if sessionLog.FailureStage == "" {
				sessionLog.FailureStage = "route_lookup"
				sessionLog.FailureReason = "unknown_sni"
			}
			logger.Warn("unknown SNI rejected", "client", clientAddr, "sni", sni)
			sessionID = createRouterSession(cfg, sessionLog, logger)
			return
		}
		backend = BackendConfig{Host: cfg.DefaultBackend.Host, Port: cfg.DefaultBackend.Port}
	}

	backendAddr := fmt.Sprintf("%s:%d", backend.Host, backend.Port)
	sessionLog.BackendAddress = backendAddr
	logger.Info("routing", "client", clientAddr, "sni", sni, "backend", backendAddr)

	// Create session log if db_path configured
	if cfg.DbPath != "" {
		if sessionLog.DeviceID == nil && routeResult == nil && sni != "" {
			if deviceID, err := getDeviceIDBySubdomain(cfg.DbPath, sni); err == nil {
				sessionLog.DeviceID = &deviceID
			}
		}
		sessionID = createRouterSession(cfg, sessionLog, logger)
	}

	// 5. Connect backend
	backendConn, err = net.DialTimeout("tcp", backendAddr, time.Duration(cfg.Server.BackendTimeout)*time.Second)
	if err != nil {
		sessionLog.FailureStage = "backend_connect"
		sessionLog.FailureReason = err.Error()
		logger.Warn("connect backend failed", "client", clientAddr, "backend", backendAddr, "err", err)
		return
	}
	enableTCPKeepAlive(backendConn)
	_ = backendConn.SetReadDeadline(time.Now().Add(time.Duration(cfg.Server.ReadTimeout) * time.Second))

	// 6. Replay X.224 Request
	if _, err := backendConn.Write(x224Req); err != nil {
		sessionLog.FailureStage = "replay_x224"
		sessionLog.FailureReason = err.Error()
		logger.Warn("replay x224 failed", "client", clientAddr, "err", err)
		return
	}

	// 7. Read backend negotiation response
	backendResp, err := recvTPKT(backendConn)
	if err != nil {
		sessionLog.FailureStage = "backend_negotiation"
		sessionLog.FailureReason = err.Error()
		logger.Warn("recv backend TPKT failed", "client", clientAddr, "err", err)
		return
	}
	bFlags, bSelected, ok := parseBackendNegResponse(backendResp)
	if ok {
		logger.Info("backend neg response", "client", clientAddr, "flags", fmt.Sprintf("0x%02x", bFlags), "selected", fmt.Sprintf("0x%08x", bSelected))
	} else {
		logger.Info("backend neg response parsed", "client", clientAddr, "len", len(backendResp))
	}

	// 8. Forward TLS ClientHello
	if _, err := backendConn.Write(tlsRecord); err != nil {
		sessionLog.FailureStage = "forward_tls"
		sessionLog.FailureReason = err.Error()
		logger.Warn("forward TLS record failed", "client", clientAddr, "err", err)
		return
	}

	// 9. Transparent relay
	_ = clientConn.SetReadDeadline(time.Time{})
	_ = backendConn.SetReadDeadline(time.Time{})
	failed = false
	logger.Info("relay start", "client", clientAddr, "backend", backendAddr)
	relayStats := relay(clientConn, backendConn, time.Duration(cfg.Server.IdleTimeout)*time.Second, logger)
	sessionLog.BytesClientToBackend = relayStats.ClientToBackend
	sessionLog.BytesBackendToClient = relayStats.BackendToClient
	logger.Info("relay end", "client", clientAddr, "backend", backendAddr)
}

func createRouterSession(cfg *Config, log SessionLog, logger *slog.Logger) int64 {
	if cfg.DbPath == "" {
		return 0
	}
	id, err := createExtendedSession(cfg.DbPath, log)
	if err != nil {
		logger.Warn("create session failed", "err", err)
		return 0
	}
	return id
}

func main() {
	configPath := os.Getenv("EDGERDP_CONFIG")
	if configPath == "" {
		configPath = "config.yaml"
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	// Setup logger
	logLevel := slog.LevelInfo
	if os.Getenv("EDGERDP_LOG_LEVEL") == "DEBUG" {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))

	logger.Info("EdgeRDP SNI Router starting")
	logger.Info("config loaded",
		"listen", fmt.Sprintf("%s:%d", cfg.Server.ListenHost, cfg.Server.ListenPort),
		"routes_count", len(cfg.Routes),
		"default_backend", cfg.DefaultBackend.Enabled,
		"reject_unknown_sni", cfg.Security.RejectUnknownSni,
	)

	stats := &connStats{}

	listener, err := net.Listen("tcp", fmt.Sprintf("%s:%d", cfg.Server.ListenHost, cfg.Server.ListenPort))
	if err != nil {
		logger.Error("listen failed", "err", err)
		os.Exit(1)
	}
	defer listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup

	// Accept loop
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				select {
				case <-ctx.Done():
					return
				default:
					logger.Warn("accept failed", "err", err)
					continue
				}
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				handleClient(c, cfg, stats, logger)
			}(conn)
		}
	}()

	// Signal handling
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	logger.Info("shutdown signal received")
	cancel()
	_ = listener.Close()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		logger.Warn("shutdown timeout, forcing exit")
	}

	logger.Info("router stopped",
		"total_conns", stats.total.Load(),
		"failed_conns", stats.failed.Load(),
	)
}
