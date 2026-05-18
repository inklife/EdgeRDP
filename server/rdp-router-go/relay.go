package main

import (
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const bufferSize = 65536

type relayStats struct {
	ClientToBackend int64
	BackendToClient int64
}

func relay(a, b net.Conn, idleTimeout time.Duration, logger *slog.Logger) relayStats {
	var wg sync.WaitGroup
	wg.Add(2)
	var clientToBackend atomic.Int64
	var backendToClient atomic.Int64

	copyConn := func(dst, src net.Conn, label string, counter *atomic.Int64) {
		defer wg.Done()
		n, err := io.Copy(dst, src)
		counter.Add(n)
		if err != nil && logger.Enabled(nil, slog.LevelDebug) {
			logger.Debug("relay copy done", "label", label, "bytes", n, "err", err)
		} else {
			logger.Debug("relay copy done", "label", label, "bytes", n)
		}
	}

	go copyConn(b, a, "client->backend", &clientToBackend)
	go copyConn(a, b, "backend->client", &backendToClient)

	// Wait with timeout to detect idle
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(idleTimeout):
		logger.Info("relay idle timeout")
	}

	_ = a.Close()
	_ = b.Close()
	return relayStats{
		ClientToBackend: clientToBackend.Load(),
		BackendToClient: backendToClient.Load(),
	}
}
