package main

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	tunnelTCPKeepAliveIdle     = 30 * time.Second
	tunnelTCPKeepAliveInterval = 10 * time.Second
	tunnelTCPKeepAliveCount    = 3
	tunnelPoolCheckInterval    = 30 * time.Second
	tunnelIdleMaxAge           = 4 * time.Minute
)

type TunnelManager struct {
	db         *DB
	logger     *slog.Logger
	listenAddr string
	agents     map[int64]*agentPool
	listeners  map[int64]net.Listener
	mu         sync.RWMutex
}

type agentPool struct {
	deviceID   int64
	subdomain  string
	tunnelPort int
	conns      []*pooledAgentConn
	mu         sync.Mutex
}

type pooledAgentConn struct {
	conn      net.Conn
	done      chan struct{}
	once      sync.Once
	prefix    []byte
	createdAt time.Time
}

func newPooledAgentConn(conn net.Conn) *pooledAgentConn {
	return &pooledAgentConn{
		conn:      conn,
		done:      make(chan struct{}),
		createdAt: time.Now(),
	}
}

func (c *pooledAgentConn) close() {
	c.once.Do(func() {
		_ = c.conn.Close()
		close(c.done)
	})
}

func (c *pooledAgentConn) alive() bool {
	if len(c.prefix) > 0 {
		return true
	}

	_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Millisecond))
	buf := make([]byte, 1)
	n, err := c.conn.Read(buf)
	_ = c.conn.SetReadDeadline(time.Time{})

	if n > 0 {
		c.prefix = append(c.prefix, buf[:n]...)
		return true
	}
	if err == nil {
		return true
	}
	if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		return true
	}
	return false
}

func NewTunnelManager(db *DB, logger *slog.Logger, listenAddr string) *TunnelManager {
	return &TunnelManager{
		db:         db,
		logger:     logger,
		listenAddr: listenAddr,
		agents:     make(map[int64]*agentPool),
		listeners:  make(map[int64]net.Listener),
	}
}

func (tm *TunnelManager) Start() error {
	ln, err := net.Listen("tcp", tm.listenAddr)
	if err != nil {
		return err
	}
	tm.logger.Info("tunnel manager listening", "addr", tm.listenAddr)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				tm.logger.Warn("tunnel accept error", "err", err)
				continue
			}
			enableTCPKeepAlive(conn)
			go tm.handleAgent(conn)
		}
	}()
	return nil
}

func (tm *TunnelManager) StartHeartbeatMonitor(stop <-chan struct{}, timeout, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				tm.markStaleDevicesOffline(timeout)
			case <-stop:
				return
			}
		}
	}()
}

func (tm *TunnelManager) StartTunnelPoolMonitor(stop <-chan struct{}, interval, maxIdleAge time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				tm.maintainIdleAgentConns(maxIdleAge)
			case <-stop:
				return
			}
		}
	}()
}

func (tm *TunnelManager) maintainIdleAgentConns(maxIdleAge time.Duration) {
	tm.mu.RLock()
	pools := make([]*agentPool, 0, len(tm.agents))
	for _, pool := range tm.agents {
		pools = append(pools, pool)
	}
	tm.mu.RUnlock()

	now := time.Now()
	for _, pool := range pools {
		stale, rotated := tm.maintainPool(pool, now, maxIdleAge)
		if stale > 0 {
			tm.logger.Info("removed stale idle agent connections", "device", pool.deviceID, "count", stale)
		}
		if rotated > 0 {
			tm.logger.Info("rotated idle agent connection", "device", pool.deviceID, "max_idle_age", maxIdleAge.String())
		}
	}
}

func (tm *TunnelManager) maintainPool(pool *agentPool, now time.Time, maxIdleAge time.Duration) (int, int) {
	var toClose []*pooledAgentConn
	stale := 0
	rotated := 0
	rotatedOne := false

	pool.mu.Lock()
	kept := pool.conns[:0]
	for _, conn := range pool.conns {
		if !conn.alive() {
			toClose = append(toClose, conn)
			stale++
			continue
		}
		if maxIdleAge > 0 && !rotatedOne && now.Sub(conn.createdAt) >= maxIdleAge {
			toClose = append(toClose, conn)
			rotated++
			rotatedOne = true
			continue
		}
		kept = append(kept, conn)
	}
	pool.conns = kept
	pool.mu.Unlock()

	for _, conn := range toClose {
		conn.close()
	}
	return stale, rotated
}

func (tm *TunnelManager) markStaleDevicesOffline(timeout time.Duration) {
	ids, err := tm.db.MarkStaleDevicesOffline(timeout)
	if err != nil {
		tm.logger.Warn("heartbeat cleanup failed", "err", err)
		return
	}
	for _, id := range ids {
		tm.closeIdleAgentConns(id)
		tm.logger.Info("device heartbeat timed out", "device", id, "timeout", timeout.String())
	}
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

func (tm *TunnelManager) closeIdleAgentConns(deviceID int64) {
	pool := tm.getPool(deviceID)
	if pool == nil {
		return
	}

	pool.mu.Lock()
	conns := pool.conns
	pool.conns = nil
	pool.mu.Unlock()

	for _, conn := range conns {
		conn.close()
	}
}

func (tm *TunnelManager) CloseDevice(deviceID int64) {
	tm.closeIdleAgentConns(deviceID)
	tm.mu.Lock()
	if ln, ok := tm.listeners[deviceID]; ok {
		_ = ln.Close()
		delete(tm.listeners, deviceID)
	}
	delete(tm.agents, deviceID)
	tm.mu.Unlock()
}

func (tm *TunnelManager) handleAgent(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		tm.logger.Warn("agent auth read failed", "err", err)
		return
	}
	line = strings.TrimSpace(line)
	parts := strings.SplitN(line, " ", 2)
	if len(parts) != 2 || parts[0] != "AUTH" {
		_, _ = conn.Write([]byte("AUTH_FAIL invalid_format\n"))
		return
	}
	cred := parts[1]

	dev, err := tm.db.GetDeviceByCredential(cred)
	if err != nil || dev == nil {
		_, _ = conn.Write([]byte("AUTH_FAIL invalid_credential\n"))
		return
	}
	if !dev.Enabled {
		_, _ = conn.Write([]byte("AUTH_FAIL device_disabled\n"))
		return
	}

	_ = conn.SetReadDeadline(time.Time{})
	if _, err := conn.Write([]byte("AUTH_OK\n")); err != nil {
		return
	}

	// ensure local listener exists
	if err := tm.ensureListener(dev); err != nil {
		tm.logger.Error("ensure listener failed", "device", dev.ID, "err", err)
		return
	}

	agentConn := newPooledAgentConn(conn)
	pool := tm.getOrCreatePool(dev)
	pool.mu.Lock()
	pool.conns = append(pool.conns, agentConn)
	pool.mu.Unlock()

	tm.logger.Info("agent connected", "device", dev.ID, "subdomain", dev.Subdomain)

	<-agentConn.done

	pool.mu.Lock()
	for i, c := range pool.conns {
		if c == agentConn {
			pool.conns = append(pool.conns[:i], pool.conns[i+1:]...)
			break
		}
	}
	pool.mu.Unlock()

	tm.logger.Info("agent disconnected", "device", dev.ID, "subdomain", dev.Subdomain)
}

func (tm *TunnelManager) getOrCreatePool(dev *Device) *agentPool {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if pool, ok := tm.agents[dev.ID]; ok {
		return pool
	}
	pool := &agentPool{
		deviceID:   dev.ID,
		subdomain:  dev.Subdomain,
		tunnelPort: dev.TunnelPort,
	}
	tm.agents[dev.ID] = pool
	return pool
}

func (tm *TunnelManager) ensureListener(dev *Device) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if _, ok := tm.listeners[dev.ID]; ok {
		return nil
	}

	addr := fmt.Sprintf("127.0.0.1:%d", dev.TunnelPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	tm.listeners[dev.ID] = ln
	tm.logger.Info("local listener started", "device", dev.ID, "addr", addr)

	go func() {
		for {
			clientConn, err := ln.Accept()
			if err != nil {
				tm.logger.Warn("local accept error", "device", dev.ID, "err", err)
				return
			}
			go tm.handleClient(dev.ID, clientConn)
		}
	}()
	return nil
}

func (tm *TunnelManager) handleClient(deviceID int64, clientConn net.Conn) {
	defer clientConn.Close()

	pool := tm.getPool(deviceID)
	if pool == nil {
		tm.logger.Warn("no agent pool for device", "device", deviceID)
		return
	}

	pool.mu.Lock()
	for len(pool.conns) > 0 && !pool.conns[0].alive() {
		staleConn := pool.conns[0]
		pool.conns = pool.conns[1:]
		staleConn.close()
	}
	if len(pool.conns) == 0 {
		pool.mu.Unlock()
		tm.logger.Warn("no idle agent connection", "device", deviceID)
		return
	}
	// take first idle connection
	agentConn := pool.conns[0]
	pool.conns = pool.conns[1:]
	pool.mu.Unlock()
	defer agentConn.close()

	tm.logger.Info("tunnel started", "device", deviceID, "client", clientConn.RemoteAddr())

	tm.relay(clientConn, agentConn)

	tm.logger.Info("tunnel ended", "device", deviceID)
}

func (tm *TunnelManager) getPool(deviceID int64) *agentPool {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.agents[deviceID]
}

type relayResult struct {
	direction string
	bytes     int64
	err       error
}

func (tm *TunnelManager) relay(clientConn net.Conn, agentConn *pooledAgentConn) {
	results := make(chan relayResult, 2)
	copyConn := func(direction string, dst, src net.Conn) {
		n, err := io.Copy(dst, src)
		results <- relayResult{direction: direction, bytes: n, err: err}
	}

	go copyConn("client->agent", agentConn.conn, clientConn)
	go func() {
		if len(agentConn.prefix) > 0 {
			if _, err := clientConn.Write(agentConn.prefix); err != nil {
				results <- relayResult{direction: "agent->client", bytes: int64(len(agentConn.prefix)), err: err}
				return
			}
			agentConn.prefix = nil
		}
		copyConn("agent->client", clientConn, agentConn.conn)
	}()

	first := <-results
	_ = clientConn.Close()
	_ = agentConn.conn.Close()
	second := <-results

	for _, result := range []relayResult{first, second} {
		if result.err != nil {
			tm.logger.Debug("tunnel relay copy ended", "direction", result.direction, "bytes", result.bytes, "err", result.err)
		} else {
			tm.logger.Debug("tunnel relay copy ended", "direction", result.direction, "bytes", result.bytes)
		}
	}
}
