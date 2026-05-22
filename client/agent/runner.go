package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	tunnelTCPKeepAliveIdle     = 30 * time.Second
	tunnelTCPKeepAliveInterval = 10 * time.Second
	tunnelTCPKeepAliveCount    = 3
)

func runAgent(logger *slog.Logger, cfg *Config) error {
	return runAgentWithContext(context.Background(), logger, cfg)
}

func runAgentWithContext(parent context.Context, logger *slog.Logger, cfg *Config) error {
	api, info, err := loginWithRetry(parent, cfg, logger)
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	logger.Info("login success", "info", info)

	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	admin := NewAdminServer(cfg, logger, cancel)
	admin.SetInfo(info)

	admin.Start(ctx)

	if err := api.Heartbeat(cfg.Password, cfg.Subdomain, agentVersion); err != nil {
		logger.Warn("initial heartbeat failed", "err", err)
	}

	// Heartbeat goroutine
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := api.Heartbeat(cfg.Password, cfg.Subdomain, agentVersion); err != nil {
					logger.Warn("heartbeat failed", "err", err)
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	// Connection pool
	readyCh := make(chan struct{})
	var readyOnce sync.Once
	notifyReady := func() {
		readyOnce.Do(func() {
			admin.SetReady(true)
			close(readyCh)
		})
	}
	var wg sync.WaitGroup
	for i := 0; i < cfg.PoolSize; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				if err := runTunnel(ctx, cfg, logger, idx, notifyReady); err != nil {
					logger.Warn("tunnel error", "idx", idx, "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		}(i)
	}

	logger.Info("agent started", "pool_size", cfg.PoolSize)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-readyCh:
		logger.Info("agent ready", "pool_size", cfg.PoolSize)
		select {
		case <-sigCh:
		case <-ctx.Done():
		}
	case <-sigCh:
	case <-ctx.Done():
	}
	signal.Stop(sigCh)

	logger.Info("shutdown signal received")
	cancel()
	wg.Wait()
	logger.Info("agent stopped")
	return nil
}

func loginWithRetry(ctx context.Context, cfg *Config, logger *slog.Logger) (*APIClient, map[string]any, error) {
	const maxDelay = 2 * time.Minute
	delays := []time.Duration{30 * time.Second, time.Minute, maxDelay}
	attempt := 0
	for {
		api, info, err := loginWithFallback(cfg, logger)
		if err == nil {
			return api, info, nil
		}
		delay := maxDelay
		if attempt < len(delays) {
			delay = delays[attempt]
		}
		attempt++
		logger.Warn("api login failed, retrying", "err", err, "next_retry", delay.String())
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return nil, nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func loginWithFallback(cfg *Config, logger *slog.Logger) (*APIClient, map[string]any, error) {
	var lastErr error
	for _, baseURL := range cfg.APIBaseCandidates() {
		api := NewAPIClient(baseURL)
		info, err := api.Login(cfg.Password, cfg.Subdomain)
		if err == nil {
			return api, info, nil
		}
		logger.Warn("api login attempt failed", "base_url", baseURL, "err", err)
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no api endpoint configured")
	}
	return nil, nil, lastErr
}

func runTunnel(ctx context.Context, cfg *Config, logger *slog.Logger, idx int, onConnected func()) error {
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", cfg.TunnelAddress())
	if err != nil {
		return err
	}
	defer conn.Close()
	enableTCPKeepAlive(conn)

	// Send auth
	if _, err := fmt.Fprintf(conn, "AUTH %s\n", cfg.Password); err != nil {
		return err
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "AUTH_OK") {
		return fmt.Errorf("auth failed: %s", line)
	}

	logger.Info("tunnel connected", "idx", idx)
	if onConnected != nil {
		onConnected()
	}

	firstBytes := make(chan []byte, 1)
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		n, err := conn.Read(buf)
		if n > 0 {
			firstBytes <- append([]byte(nil), buf[:n]...)
			return
		}
		readErr <- err
	}()

	var prefix []byte
	select {
	case prefix = <-firstBytes:
	case err := <-readErr:
		if err == nil {
			err = io.EOF
		}
		return err
	case <-ctx.Done():
		return nil
	}

	// Connect local RDP
	localConn, err := net.Dial("tcp", cfg.LocalRDP)
	if err != nil {
		return fmt.Errorf("connect local rdp failed: %w", err)
	}
	defer localConn.Close()

	logger.Info("local rdp connected", "idx", idx, "addr", cfg.LocalRDP)

	// Bidirectional relay
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(localConn, io.MultiReader(bytes.NewReader(prefix), conn))
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, localConn)
		done <- struct{}{}
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
	return nil
}

func enableTCPKeepAlive(conn net.Conn) {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return
	}
	if err := tcpConn.SetKeepAliveConfig(net.KeepAliveConfig{
		Enable:   true,
		Idle:     tunnelTCPKeepAliveIdle,
		Interval: tunnelTCPKeepAliveInterval,
		Count:    tunnelTCPKeepAliveCount,
	}); err == nil {
		return
	}
	_ = tcpConn.SetKeepAlive(true)
	_ = tcpConn.SetKeepAlivePeriod(tunnelTCPKeepAliveIdle)
}
