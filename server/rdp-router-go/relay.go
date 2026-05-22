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

const (
	rdpTCPKeepAliveIdle     = 30 * time.Second
	rdpTCPKeepAliveInterval = 10 * time.Second
	rdpTCPKeepAliveCount    = 3
)

type relayStats struct {
	ClientToBackend int64
	BackendToClient int64
}

type activityConn struct {
	net.Conn
	lastActivity *atomic.Int64
}

func (c activityConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.lastActivity.Store(time.Now().UnixNano())
	}
	return n, err
}

func relay(a, b net.Conn, idleTimeout time.Duration, logger *slog.Logger) relayStats {
	var wg sync.WaitGroup
	wg.Add(2)
	var clientToBackend atomic.Int64
	var backendToClient atomic.Int64
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	copyConn := func(dst net.Conn, src io.Reader, label string, counter *atomic.Int64) {
		defer wg.Done()
		n, err := io.Copy(dst, src)
		counter.Add(n)
		if err != nil && logger.Enabled(nil, slog.LevelDebug) {
			logger.Debug("relay copy done", "label", label, "bytes", n, "err", err)
		} else {
			logger.Debug("relay copy done", "label", label, "bytes", n)
		}
	}

	go copyConn(b, activityConn{Conn: a, lastActivity: &lastActivity}, "client->backend", &clientToBackend)
	go copyConn(a, activityConn{Conn: b, lastActivity: &lastActivity}, "backend->client", &backendToClient)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	if idleTimeout <= 0 {
		<-done
	} else {
		ticker := time.NewTicker(idleCheckInterval(idleTimeout))
		defer ticker.Stop()
		for {
			select {
			case <-done:
				goto relayDone
			case <-ticker.C:
				idleFor := time.Since(time.Unix(0, lastActivity.Load()))
				if idleFor >= idleTimeout {
					logger.Info("relay idle timeout", "idle_for", idleFor.String())
					_ = a.Close()
					_ = b.Close()
					<-done
					goto relayDone
				}
			}
		}
	}

relayDone:
	_ = a.Close()
	_ = b.Close()
	return relayStats{
		ClientToBackend: clientToBackend.Load(),
		BackendToClient: backendToClient.Load(),
	}
}

func idleCheckInterval(idleTimeout time.Duration) time.Duration {
	interval := idleTimeout / 4
	if interval < time.Second {
		return time.Second
	}
	if interval > 30*time.Second {
		return 30 * time.Second
	}
	return interval
}

func enableTCPKeepAlive(conn net.Conn) {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return
	}
	if err := tcpConn.SetKeepAliveConfig(net.KeepAliveConfig{
		Enable:   true,
		Idle:     rdpTCPKeepAliveIdle,
		Interval: rdpTCPKeepAliveInterval,
		Count:    rdpTCPKeepAliveCount,
	}); err == nil {
		return
	}
	_ = tcpConn.SetKeepAlive(true)
	_ = tcpConn.SetKeepAlivePeriod(rdpTCPKeepAliveIdle)
}
