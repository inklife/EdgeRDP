package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"
)

type AdminServer struct {
	cfg      *Config
	logger   *slog.Logger
	shutdown func()
	info     map[string]any
	ready    bool
	mu       sync.RWMutex
}

func NewAdminServer(cfg *Config, logger *slog.Logger, shutdown func()) *AdminServer {
	return &AdminServer{
		cfg:      cfg,
		logger:   logger,
		shutdown: shutdown,
		info:     make(map[string]any),
	}
}

func (a *AdminServer) SetInfo(info map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.info = info
}

func (a *AdminServer) SetReady(ready bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ready = ready
}

func (a *AdminServer) getStatus() map[string]any {
	a.mu.RLock()
	defer a.mu.RUnlock()
	status := map[string]any{
		"version":       agentVersion,
		"uptime":        time.Since(programStartTime).String(),
		"os":            runtime.GOOS,
		"username":      currentUsername(),
		"server_domain": a.cfg.ServerDomain,
		"server":        a.cfg.HTTPSBaseURL(),
		"http_fallback": a.cfg.HTTPBaseURL(),
		"tunnel":        a.cfg.TunnelAddress(),
		"local_rdp":     a.cfg.LocalRDP,
		"rdp_address":   a.cfg.RDPAddress(),
		"ready":         a.ready,
	}
	for k, v := range a.info {
		status[k] = v
	}
	return status
}

func currentUsername() string {
	if runtime.GOOS == "windows" {
		if v := os.Getenv("USERNAME"); v != "" {
			return v
		}
	}
	if v := os.Getenv("USER"); v != "" {
		return v
	}
	return os.Getenv("USERNAME")
}

func (a *AdminServer) Start(ctx context.Context) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(a.getStatus())
	})
	mux.HandleFunc("/api/shutdown", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isLoopbackRemote(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "stopping"})
		if a.shutdown != nil {
			go func() {
				time.Sleep(100 * time.Millisecond)
				a.shutdown()
			}()
		}
	})
	mux.Handle("/", http.FileServer(http.Dir("./static")))

	server := &http.Server{
		Addr:    a.cfg.AdminAddress,
		Handler: mux,
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		a.logger.Warn("admin server port unavailable, using a random local port", "addr", server.Addr, "err", err)
		listener, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			a.logger.Error("admin server listen failed", "err", err)
			return
		}
	}

	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()

	go func() {
		a.logger.Info("admin server starting", "addr", listener.Addr().String())
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			a.logger.Error("admin server error", "err", err)
		}
	}()
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
