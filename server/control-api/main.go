package main

import (
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	configPath := os.Getenv("EDGERDP_CONFIG")
	cfg, err := loadAppConfig(configPath)
	if err != nil {
		_, _ = os.Stderr.WriteString("load config: " + err.Error() + "\n")
		os.Exit(1)
	}
	credentialSecret, err := cfg.CredentialSecret()
	if err != nil {
		_, _ = os.Stderr.WriteString("security config: " + err.Error() + "\n")
		os.Exit(1)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	logger.Info(
		"EdgeRDP Control API starting",
		"db", cfg.DBPath,
		"server_domain", cfg.ServerDomain,
		"listen", cfg.WebListenAddr(),
		"tunnel", cfg.TunnelListenAddr(),
	)

	db, err := openDB(cfg.DBPath, NewCredentialCrypto(credentialSecret))
	if err != nil {
		logger.Error("open db failed", "err", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.seedAdmin(); err != nil {
		logger.Error("seed admin failed", "err", err)
		os.Exit(1)
	}

	api := NewAPI(db, logger, cfg, credentialSecret)

	server := &http.Server{
		Addr:    cfg.WebListenAddr(),
		Handler: api.Routes(),
	}

	tlsCert := os.Getenv("EDGERDP_TLS_CERT")
	tlsKey := os.Getenv("EDGERDP_TLS_KEY")
	go func() {
		if tlsCert != "" && tlsKey != "" {
			logger.Info("starting HTTPS server", "cert", tlsCert, "key", tlsKey)
			if err := server.ListenAndServeTLS(tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
				logger.Error("https server error", "err", err)
			}
		} else {
			if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				logger.Error("http server error", "err", err)
			}
		}
	}()

	// Start tunnel manager
	tm := NewTunnelManager(db, logger, cfg.TunnelListenAddr())
	api.SetTunnelManager(tm)
	if err := tm.Start(); err != nil {
		logger.Error("tunnel manager start failed", "err", err)
		os.Exit(1)
	}
	heartbeatStop := make(chan struct{})
	tm.StartHeartbeatMonitor(heartbeatStop, 90*time.Second, 30*time.Second)
	tm.StartTunnelPoolMonitor(heartbeatStop, tunnelPoolCheckInterval, tunnelIdleMaxAge)

	logger.Info("Control API ready", "addr", cfg.WebListenAddr(), "public_url", cfg.WebPublicURL())

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	logger.Info("shutdown signal received")
	close(heartbeatStop)
	if err := server.Close(); err != nil {
		logger.Error("server close error", "err", err)
	}
	logger.Info("Control API stopped")
}
