package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type DeviceRoute struct {
	ID         int64
	Subdomain  string
	TunnelPort int
	Enabled    bool
	Online     bool
}

type RouteLookupResult struct {
	DeviceID      int64
	Subdomain     string
	Backend       BackendConfig
	Found         bool
	Allowed       bool
	FailureStage  string
	FailureReason string
}

type SessionLog struct {
	ID                   int64
	DeviceID             *int64
	ClientIP             string
	ClientPort           int
	SNI                  string
	Subdomain            string
	BackendAddress       string
	StartedAt            time.Time
	EndedAt              time.Time
	DurationMs           int64
	Status               string
	FailureStage         string
	FailureReason        string
	BytesClientToBackend int64
	BytesBackendToClient int64
}

func openSQLiteDB(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 5000; PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;"); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func loadRoutesFromDB(dbPath string) (map[string]BackendConfig, error) {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	defer db.Close()

	rows, err := db.Query(`
		SELECT id, subdomain, tunnel_port, enabled, online
		FROM devices WHERE tunnel_port IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("query devices: %w", err)
	}
	defer rows.Close()

	routes := make(map[string]BackendConfig)
	for rows.Next() {
		var dr DeviceRoute
		if err := rows.Scan(&dr.ID, &dr.Subdomain, &dr.TunnelPort, &dr.Enabled, &dr.Online); err != nil {
			continue
		}
		if !dr.Enabled || !dr.Online {
			continue
		}
		routes[normalizeDomain(dr.Subdomain)] = BackendConfig{Host: "127.0.0.1", Port: dr.TunnelPort}
	}
	return routes, rows.Err()
}

func getBackendForSNI(dbPath string, sni string) (*BackendConfig, error) {
	result, err := lookupRouteForSNI(dbPath, sni)
	if err != nil {
		return nil, err
	}
	if !result.Found {
		return nil, nil
	}
	if result.FailureReason != "" {
		return nil, errors.New(result.FailureReason)
	}
	return &result.Backend, nil
}

func lookupRouteForSNI(dbPath string, sni string) (*RouteLookupResult, error) {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	defer db.Close()

	subdomain := subdomainFromSNI(sni)
	var dr DeviceRoute
	err = db.QueryRow(`
		SELECT id, subdomain, tunnel_port, enabled, online
		FROM devices WHERE subdomain = ?`, subdomain,
	).Scan(&dr.ID, &dr.Subdomain, &dr.TunnelPort, &dr.Enabled, &dr.Online)
	if err == sql.ErrNoRows {
		return &RouteLookupResult{Found: false, FailureStage: "route_lookup", FailureReason: "unknown_sni"}, nil
	}
	if err != nil {
		return nil, err
	}
	result := &RouteLookupResult{
		DeviceID:  dr.ID,
		Subdomain: dr.Subdomain,
		Backend:   BackendConfig{Host: "127.0.0.1", Port: dr.TunnelPort},
		Found:     true,
		Allowed:   true,
	}
	if !dr.Enabled {
		result.Allowed = false
		result.FailureStage = "route_lookup"
		result.FailureReason = "device_disabled"
		return result, nil
	}
	if !dr.Online {
		result.Allowed = false
		result.FailureStage = "route_lookup"
		result.FailureReason = "device_offline"
		return result, nil
	}
	return result, nil
}

func createSession(dbPath string, deviceID int64, clientIP string) (int64, error) {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	res, err := db.Exec(
		"INSERT INTO connection_sessions (device_id, client_ip) VALUES (?, ?)",
		deviceID, clientIP,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func createExtendedSession(dbPath string, log SessionLog) (int64, error) {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if log.StartedAt.IsZero() {
		log.StartedAt = time.Now()
	}
	status := log.Status
	if status == "" {
		status = "started"
	}
	var deviceID any
	if log.DeviceID != nil && *log.DeviceID > 0 {
		deviceID = *log.DeviceID
	}
	res, err := db.Exec(`
		INSERT INTO connection_sessions
		    (device_id, client_ip, client_port, sni, subdomain, backend_address, started_at, status, failure_stage, failure_reason, bytes_client_to_backend, bytes_backend_to_client, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		deviceID, log.ClientIP, log.ClientPort, log.SNI, log.Subdomain, log.BackendAddress, log.StartedAt, status, log.FailureStage, log.FailureReason, log.BytesClientToBackend, log.BytesBackendToClient, time.Now(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func endSession(dbPath string, sessionID int64, status string) error {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(
		"UPDATE connection_sessions SET ended_at=?, status=? WHERE id=?",
		time.Now(), status, sessionID,
	)
	return err
}

func finishExtendedSession(dbPath string, log SessionLog) error {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if log.EndedAt.IsZero() {
		log.EndedAt = time.Now()
	}
	if log.DurationMs <= 0 && !log.StartedAt.IsZero() {
		log.DurationMs = log.EndedAt.Sub(log.StartedAt).Milliseconds()
	}
	_, err = db.Exec(`
		UPDATE connection_sessions
		SET ended_at=?, duration_ms=?, status=?, failure_stage=?, failure_reason=?,
		    backend_address=?, bytes_client_to_backend=?, bytes_backend_to_client=?
		WHERE id=?`,
		log.EndedAt, log.DurationMs, log.Status, log.FailureStage, log.FailureReason,
		log.BackendAddress, log.BytesClientToBackend, log.BytesBackendToClient, log.ID,
	)
	return err
}

func getDeviceIDBySubdomain(dbPath string, sni string) (int64, error) {
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var id int64
	subdomain := subdomainFromSNI(sni)
	err = db.QueryRow("SELECT id FROM devices WHERE subdomain = ?", subdomain).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("device not found")
	}
	return id, err
}

func subdomainFromSNI(sni string) string {
	subdomain := strings.ToLower(strings.Trim(sni, "."))
	if idx := strings.Index(subdomain, "."); idx > 0 {
		subdomain = subdomain[:idx]
	}
	return subdomain
}

func splitRemoteAddr(addr string) (string, int) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 0
	}
	port, _ := strconv.Atoi(portText)
	return host, port
}
