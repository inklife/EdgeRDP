package main

import (
	"database/sql"
	"fmt"
	"net"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	conn   *sql.DB
	crypto *CredentialCrypto
}

func openDB(path string, crypto *CredentialCrypto) (*DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	if _, err := conn.Exec(`
		PRAGMA foreign_keys = ON;
		PRAGMA busy_timeout = 5000;
		PRAGMA journal_mode = WAL;
		PRAGMA synchronous = NORMAL;
	`); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.Ping(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	db := &DB{conn: conn, crypto: crypto}
	if err := db.migrate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return db, nil
}

func (db *DB) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    must_change_password INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS admin_sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    token_hash TEXT UNIQUE NOT NULL,
    ip_address TEXT,
    user_agent TEXT,
    expires_at DATETIME NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    last_seen_at DATETIME,
    revoked_at DATETIME,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS devices (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    subdomain TEXT UNIQUE NOT NULL,
    host TEXT NOT NULL DEFAULT '127.0.0.1',
    port INTEGER NOT NULL DEFAULT 3389,
    tunnel_port INTEGER UNIQUE,
    enabled INTEGER NOT NULL DEFAULT 1,
    online INTEGER NOT NULL DEFAULT 0,
    last_heartbeat DATETIME,
    agent_version TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS device_credentials (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id INTEGER NOT NULL UNIQUE,
    credential TEXT,
    credential_encrypted TEXT,
    lookup_hash TEXT UNIQUE,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS connection_sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id INTEGER,
    client_ip TEXT NOT NULL,
    client_port INTEGER NOT NULL DEFAULT 0,
    sni TEXT NOT NULL DEFAULT '',
    subdomain TEXT NOT NULL DEFAULT '',
    backend_address TEXT NOT NULL DEFAULT '',
    started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    ended_at DATETIME,
    duration_ms INTEGER,
    status TEXT NOT NULL DEFAULT 'started',
    failure_stage TEXT NOT NULL DEFAULT '',
    failure_reason TEXT NOT NULL DEFAULT '',
    bytes_client_to_backend INTEGER NOT NULL DEFAULT 0,
    bytes_backend_to_client INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_type TEXT NOT NULL,
    result TEXT NOT NULL,
    actor_user_id INTEGER,
    username TEXT NOT NULL DEFAULT '',
    ip_address TEXT NOT NULL DEFAULT '',
    target_type TEXT NOT NULL DEFAULT '',
    target_id INTEGER,
    message TEXT NOT NULL DEFAULT '',
    metadata TEXT NOT NULL DEFAULT '',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (actor_user_id) REFERENCES users(id) ON DELETE SET NULL
);
`
	if _, err := db.conn.Exec(schema); err != nil {
		return err
	}
	if err := db.rebuildConnectionSessionsIfNeeded(); err != nil {
		return err
	}
	if err := db.ensureColumn("users", "must_change_password", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	for _, col := range []struct {
		name string
		def  string
	}{
		{"credential_encrypted", "TEXT"},
		{"lookup_hash", "TEXT"},
		{"updated_at", "DATETIME"},
	} {
		if err := db.ensureColumn("device_credentials", col.name, col.def); err != nil {
			return err
		}
	}
	for _, col := range []struct {
		name string
		def  string
	}{
		{"client_port", "INTEGER NOT NULL DEFAULT 0"},
		{"sni", "TEXT NOT NULL DEFAULT ''"},
		{"subdomain", "TEXT NOT NULL DEFAULT ''"},
		{"backend_address", "TEXT NOT NULL DEFAULT ''"},
		{"duration_ms", "INTEGER"},
		{"failure_stage", "TEXT NOT NULL DEFAULT ''"},
		{"failure_reason", "TEXT NOT NULL DEFAULT ''"},
		{"bytes_client_to_backend", "INTEGER NOT NULL DEFAULT 0"},
		{"bytes_backend_to_client", "INTEGER NOT NULL DEFAULT 0"},
		{"created_at", "DATETIME"},
	} {
		if err := db.ensureColumn("connection_sessions", col.name, col.def); err != nil {
			return err
		}
	}
	if err := db.ensureIndexes(); err != nil {
		return err
	}
	if err := db.migrateUsersToBcrypt(); err != nil {
		return err
	}
	if err := db.migrateDeviceCredentials(); err != nil {
		return err
	}
	return db.backfillConnectionSessions()
}

func (db *DB) ensureIndexes() error {
	indexes := `
CREATE INDEX IF NOT EXISTS idx_devices_subdomain ON devices(subdomain);
CREATE INDEX IF NOT EXISTS idx_devices_online ON devices(online);
CREATE INDEX IF NOT EXISTS idx_devices_enabled ON devices(enabled);
CREATE INDEX IF NOT EXISTS idx_devices_created_at ON devices(created_at);
CREATE INDEX IF NOT EXISTS idx_device_credentials_lookup_hash ON device_credentials(lookup_hash);
CREATE INDEX IF NOT EXISTS idx_sessions_device ON connection_sessions(device_id);
CREATE INDEX IF NOT EXISTS idx_sessions_status ON connection_sessions(status);
CREATE INDEX IF NOT EXISTS idx_sessions_created_at ON connection_sessions(created_at);
CREATE INDEX IF NOT EXISTS idx_sessions_started_at ON connection_sessions(started_at);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at);
CREATE INDEX IF NOT EXISTS idx_audit_logs_event_type ON audit_logs(event_type);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_token_hash ON admin_sessions(token_hash);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_expires_at ON admin_sessions(expires_at);
`
	_, err := db.conn.Exec(indexes)
	return err
}

func (db *DB) rebuildConnectionSessionsIfNeeded() error {
	rows, err := db.conn.Query("PRAGMA table_info(connection_sessions)")
	if err != nil {
		return err
	}
	needsRebuild := false
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &defaultValue, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if colName == "device_id" && notNull == 1 {
			needsRebuild = true
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !needsRebuild {
		return nil
	}

	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("ALTER TABLE connection_sessions RENAME TO connection_sessions_old"); err != nil {
		return err
	}
	if _, err := tx.Exec(`
CREATE TABLE connection_sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id INTEGER,
    client_ip TEXT NOT NULL,
    client_port INTEGER NOT NULL DEFAULT 0,
    sni TEXT NOT NULL DEFAULT '',
    subdomain TEXT NOT NULL DEFAULT '',
    backend_address TEXT NOT NULL DEFAULT '',
    started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    ended_at DATETIME,
    duration_ms INTEGER,
    status TEXT NOT NULL DEFAULT 'started',
    failure_stage TEXT NOT NULL DEFAULT '',
    failure_reason TEXT NOT NULL DEFAULT '',
    bytes_client_to_backend INTEGER NOT NULL DEFAULT 0,
    bytes_backend_to_client INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE SET NULL
)`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO connection_sessions (id, device_id, client_ip, started_at, ended_at, status, created_at)
		SELECT id, device_id, client_ip, started_at, ended_at, status, started_at
		FROM connection_sessions_old`); err != nil {
		return err
	}
	if _, err := tx.Exec("DROP TABLE connection_sessions_old"); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) ensureColumn(table, name, definition string) error {
	rows, err := db.conn.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if colName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.conn.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, name, definition))
	return err
}

func (db *DB) migrateUsersToBcrypt() error {
	rows, err := db.conn.Query("SELECT id, password_hash FROM users")
	if err != nil {
		return err
	}
	defer rows.Close()
	type userRow struct {
		id   int64
		hash string
	}
	var updates []userRow
	for rows.Next() {
		var row userRow
		if err := rows.Scan(&row.id, &row.hash); err != nil {
			return err
		}
		if !strings.HasPrefix(row.hash, bcryptHashPrefix) {
			updates = append(updates, row)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, row := range updates {
		hashed, err := hashPassword(row.hash)
		if err != nil {
			return err
		}
		mustChange := 0
		if row.hash == "admin" {
			mustChange = 1
		}
		if _, err := db.conn.Exec("UPDATE users SET password_hash=?, must_change_password=? WHERE id=?", hashed, mustChange, row.id); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) migrateDeviceCredentials() error {
	rows, err := db.conn.Query("SELECT device_id, credential, credential_encrypted FROM device_credentials")
	if err != nil {
		return err
	}
	defer rows.Close()
	type credRow struct {
		deviceID  int64
		plain     sql.NullString
		encrypted sql.NullString
	}
	var rowsToUpdate []credRow
	for rows.Next() {
		var row credRow
		if err := rows.Scan(&row.deviceID, &row.plain, &row.encrypted); err != nil {
			return err
		}
		rowsToUpdate = append(rowsToUpdate, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, row := range rowsToUpdate {
		var plain string
		var err error
		if row.encrypted.Valid && row.encrypted.String != "" {
			plain, err = db.crypto.Decrypt(row.encrypted.String)
			if err != nil {
				return fmt.Errorf("decrypt credential for device %d: %w", row.deviceID, err)
			}
		} else if row.plain.Valid && row.plain.String != "" {
			plain = row.plain.String
		}
		if plain == "" {
			continue
		}
		encrypted, err := db.crypto.Encrypt(plain)
		if err != nil {
			return err
		}
		_, err = db.conn.Exec(`
			UPDATE device_credentials
			SET credential='', credential_encrypted=?, lookup_hash=?, updated_at=?
			WHERE device_id=?`,
			encrypted, db.crypto.LookupHash(plain), time.Now(), row.deviceID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) backfillConnectionSessions() error {
	_, err := db.conn.Exec(`
		UPDATE connection_sessions
		SET created_at = COALESCE(created_at, started_at),
		    duration_ms = CASE
		        WHEN ended_at IS NOT NULL AND duration_ms IS NULL THEN CAST((julianday(ended_at) - julianday(started_at)) * 86400000 AS INTEGER)
		        ELSE duration_ms
		    END
	`)
	return err
}

func (db *DB) seedAdmin() error {
	var count int
	err := db.conn.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	if err != nil {
		return err
	}
	if count == 0 {
		hashed, err := hashPassword("admin")
		if err != nil {
			return err
		}
		_, err = db.conn.Exec(
			"INSERT INTO users (username, password_hash, must_change_password) VALUES (?, ?, ?)",
			"admin", hashed, 1,
		)
		return err
	}
	return nil
}

func (db *DB) nextTunnelPort() (int, error) {
	var max sql.NullInt64
	err := db.conn.QueryRow("SELECT MAX(tunnel_port) FROM devices").Scan(&max)
	if err != nil {
		return 0, err
	}
	base := 13389
	start := base
	if max.Valid && int(max.Int64) >= base {
		start = int(max.Int64) + 1
	}
	for port := start; port < start+1000; port++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = ln.Close()
			return port, nil
		}
	}
	return 0, fmt.Errorf("no available tunnel port in range %d-%d", start, start+999)
}

func normalizePaging(page, pageSize int) (int, int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize, (page - 1) * pageSize
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// Devices

func (db *DB) ListDevices(opts DeviceListOptions) (*DevicePage, error) {
	page, pageSize, offset := normalizePaging(opts.Page, opts.PageSize)
	where := make([]string, 0)
	args := make([]any, 0)
	q := strings.TrimSpace(opts.Query)
	if q != "" {
		where = append(where, "(name LIKE ? OR subdomain LIKE ? OR agent_version LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	if opts.Online != nil {
		where = append(where, "online = ?")
		args = append(args, boolInt(*opts.Online))
	}
	if opts.Enabled != nil {
		where = append(where, "enabled = ?")
		args = append(args, boolInt(*opts.Enabled))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := db.conn.QueryRow("SELECT COUNT(*) FROM devices"+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := db.conn.Query(`
		SELECT id, name, subdomain, host, port, tunnel_port, enabled, online, last_heartbeat, agent_version, created_at
		FROM devices`+whereSQL+` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := make([]Device, 0)
	for rows.Next() {
		var d Device
		err := rows.Scan(&d.ID, &d.Name, &d.Subdomain, &d.Host, &d.Port, &d.TunnelPort, &d.Enabled, &d.Online, &d.LastHeartbeat, &d.AgentVersion, &d.CreatedAt)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	counts, err := db.DeviceCounts()
	if err != nil {
		return nil, err
	}
	return &DevicePage{Items: devices, Total: total, Page: page, PageSize: pageSize, Counts: counts}, nil
}

func (db *DB) DeviceCounts() (DeviceCounts, error) {
	var counts DeviceCounts
	err := db.conn.QueryRow(`
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN online = 1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN enabled = 1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN enabled = 0 THEN 1 ELSE 0 END), 0)
		FROM devices`).Scan(&counts.Total, &counts.Online, &counts.Enabled, &counts.Disabled)
	return counts, err
}

func (db *DB) GetDevice(id int64) (*Device, error) {
	var d Device
	err := db.conn.QueryRow(`
		SELECT id, name, subdomain, host, port, tunnel_port, enabled, online, last_heartbeat, agent_version, created_at
		FROM devices WHERE id = ?`, id,
	).Scan(&d.ID, &d.Name, &d.Subdomain, &d.Host, &d.Port, &d.TunnelPort, &d.Enabled, &d.Online, &d.LastHeartbeat, &d.AgentVersion, &d.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (db *DB) GetDeviceBySubdomain(subdomain string) (*Device, error) {
	var d Device
	err := db.conn.QueryRow(`
		SELECT id, name, subdomain, host, port, tunnel_port, enabled, online, last_heartbeat, agent_version, created_at
		FROM devices WHERE subdomain = ?`, subdomain,
	).Scan(&d.ID, &d.Name, &d.Subdomain, &d.Host, &d.Port, &d.TunnelPort, &d.Enabled, &d.Online, &d.LastHeartbeat, &d.AgentVersion, &d.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (db *DB) GetDeviceByTunnelPort(port int) (*Device, error) {
	var d Device
	err := db.conn.QueryRow(`
		SELECT id, name, subdomain, host, port, tunnel_port, enabled, online, last_heartbeat, agent_version, created_at
		FROM devices WHERE tunnel_port = ?`, port,
	).Scan(&d.ID, &d.Name, &d.Subdomain, &d.Host, &d.Port, &d.TunnelPort, &d.Enabled, &d.Online, &d.LastHeartbeat, &d.AgentVersion, &d.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (db *DB) CreateDevice(name, subdomain string) (*Device, error) {
	tunnelPort, err := db.nextTunnelPort()
	if err != nil {
		return nil, err
	}
	res, err := db.conn.Exec(
		"INSERT INTO devices (name, subdomain, tunnel_port) VALUES (?, ?, ?)",
		name, subdomain, tunnelPort,
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return db.GetDevice(id)
}

func (db *DB) UpdateDevice(id int64, name, subdomain string, enabled bool) (*Device, error) {
	_, err := db.conn.Exec(
		"UPDATE devices SET name=?, subdomain=?, enabled=? WHERE id=?",
		name, subdomain, boolInt(enabled), id,
	)
	if err != nil {
		return nil, err
	}
	return db.GetDevice(id)
}

func (db *DB) DeleteDevice(id int64) error {
	_, err := db.conn.Exec("DELETE FROM devices WHERE id = ?", id)
	return err
}

func (db *DB) SetDeviceOnline(id int64, online bool) error {
	if online {
		_, err := db.conn.Exec("UPDATE devices SET online=1, last_heartbeat=? WHERE id=?", time.Now(), id)
		return err
	}
	_, err := db.conn.Exec("UPDATE devices SET online=0 WHERE id=?", id)
	return err
}

func (db *DB) MarkStaleDevicesOffline(timeout time.Duration) ([]int64, error) {
	cutoff := time.Now().Add(-timeout)
	rows, err := db.conn.Query(`
		SELECT id FROM devices
		WHERE online = 1 AND (last_heartbeat IS NULL OR last_heartbeat < ?)`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return ids, nil
	}
	_, err = db.conn.Exec(`
		UPDATE devices SET online = 0
		WHERE online = 1 AND (last_heartbeat IS NULL OR last_heartbeat < ?)`, cutoff)
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Credentials

func (db *DB) GetCredentialByDevice(deviceID int64) (string, error) {
	var encrypted sql.NullString
	var legacy sql.NullString
	err := db.conn.QueryRow("SELECT credential_encrypted, credential FROM device_credentials WHERE device_id = ?", deviceID).Scan(&encrypted, &legacy)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if encrypted.Valid && encrypted.String != "" {
		return db.crypto.Decrypt(encrypted.String)
	}
	return legacy.String, nil
}

func (db *DB) GetDeviceByCredential(cred string) (*Device, error) {
	lookupHash := db.crypto.LookupHash(cred)
	var deviceID int64
	err := db.conn.QueryRow("SELECT device_id FROM device_credentials WHERE lookup_hash = ?", lookupHash).Scan(&deviceID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return db.GetDevice(deviceID)
}

func (db *DB) SetDeviceCredential(deviceID int64, cred string) error {
	encrypted, err := db.crypto.Encrypt(cred)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(`
		INSERT INTO device_credentials (device_id, credential, credential_encrypted, lookup_hash, updated_at)
		VALUES (?, '', ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET
		    credential='',
		    credential_encrypted=excluded.credential_encrypted,
		    lookup_hash=excluded.lookup_hash,
		    updated_at=excluded.updated_at`,
		deviceID, encrypted, db.crypto.LookupHash(cred), time.Now(),
	)
	return err
}

// Connection Sessions

func (db *DB) CreateSession(deviceID int64, clientIP string) (int64, error) {
	var ptr *int64
	if deviceID > 0 {
		ptr = &deviceID
	}
	return db.CreateExtendedSession(ConnectionSession{
		DeviceID:  ptr,
		ClientIP:  clientIP,
		StartedAt: time.Now(),
		Status:    "started",
	})
}

func (db *DB) CreateExtendedSession(s ConnectionSession) (int64, error) {
	if s.StartedAt.IsZero() {
		s.StartedAt = time.Now()
	}
	deviceID := any(nil)
	if s.DeviceID != nil && *s.DeviceID > 0 {
		deviceID = *s.DeviceID
	}
	res, err := db.conn.Exec(`
		INSERT INTO connection_sessions
		    (device_id, client_ip, client_port, sni, subdomain, backend_address, started_at, status, failure_stage, failure_reason, bytes_client_to_backend, bytes_backend_to_client, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		deviceID, s.ClientIP, s.ClientPort, s.SNI, s.Subdomain, s.BackendAddress, s.StartedAt, emptyDefault(s.Status, "started"), s.FailureStage, s.FailureReason, s.BytesClientToBackend, s.BytesBackendToClient, time.Now(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (db *DB) EndSession(sessionID int64, status string) error {
	now := time.Now()
	_, err := db.conn.Exec(`
		UPDATE connection_sessions
		SET ended_at=?,
		    duration_ms=CAST((julianday(?) - julianday(started_at)) * 86400000 AS INTEGER),
		    status=?
		WHERE id=?`,
		now, now, status, sessionID,
	)
	return err
}

func (db *DB) ListSessions(opts SessionListOptions) (*SessionPage, error) {
	page, pageSize, offset := normalizePaging(opts.Page, opts.PageSize)
	where := make([]string, 0)
	args := make([]any, 0)
	if opts.DeviceID != nil {
		where = append(where, "cs.device_id = ?")
		args = append(args, *opts.DeviceID)
	}
	if opts.Status != "" {
		where = append(where, "cs.status = ?")
		args = append(args, opts.Status)
	}
	q := strings.TrimSpace(opts.Query)
	if q != "" {
		where = append(where, "(cs.client_ip LIKE ? OR cs.sni LIKE ? OR cs.subdomain LIKE ? OR cs.backend_address LIKE ? OR d.name LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like, like, like)
	}
	if opts.From != nil {
		where = append(where, "cs.started_at >= ?")
		args = append(args, *opts.From)
	}
	if opts.To != nil {
		where = append(where, "cs.started_at <= ?")
		args = append(args, *opts.To)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	countSQL := "SELECT COUNT(*) FROM connection_sessions cs LEFT JOIN devices d ON d.id = cs.device_id" + whereSQL
	if err := db.conn.QueryRow(countSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := db.conn.Query(`
		SELECT cs.id, cs.device_id, d.name, cs.client_ip, cs.client_port, cs.sni, cs.subdomain, cs.backend_address,
		       cs.started_at, cs.ended_at, cs.duration_ms, cs.status, cs.failure_stage, cs.failure_reason,
		       cs.bytes_client_to_backend, cs.bytes_backend_to_client, cs.created_at
		FROM connection_sessions cs
		LEFT JOIN devices d ON d.id = cs.device_id`+whereSQL+`
		ORDER BY cs.started_at DESC, cs.id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]ConnectionSession, 0)
	for rows.Next() {
		var s ConnectionSession
		var deviceID sql.NullInt64
		var deviceName sql.NullString
		var duration sql.NullInt64
		if err := rows.Scan(
			&s.ID, &deviceID, &deviceName, &s.ClientIP, &s.ClientPort, &s.SNI, &s.Subdomain, &s.BackendAddress,
			&s.StartedAt, &s.EndedAt, &duration, &s.Status, &s.FailureStage, &s.FailureReason,
			&s.BytesClientToBackend, &s.BytesBackendToClient, &s.CreatedAt,
		); err != nil {
			return nil, err
		}
		if deviceID.Valid {
			v := deviceID.Int64
			s.DeviceID = &v
		}
		if deviceName.Valid {
			v := deviceName.String
			s.DeviceName = &v
		}
		if duration.Valid {
			v := duration.Int64
			s.DurationMs = &v
		}
		sessions = append(sessions, s)
	}
	return &SessionPage{Items: sessions, Total: total, Page: page, PageSize: pageSize}, rows.Err()
}

func emptyDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// Auth

func (db *DB) GetUserByUsername(username string) (*User, error) {
	var u User
	err := db.conn.QueryRow("SELECT id, username, password_hash, must_change_password, created_at FROM users WHERE username = ?", username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.MustChangePassword, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (db *DB) GetUserByID(id int64) (*User, error) {
	var u User
	err := db.conn.QueryRow("SELECT id, username, password_hash, must_change_password, created_at FROM users WHERE id = ?", id).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.MustChangePassword, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (db *DB) UpdateUser(id int64, username string, passwordHash *string, mustChange bool) (*User, error) {
	if passwordHash != nil {
		_, err := db.conn.Exec("UPDATE users SET username=?, password_hash=?, must_change_password=? WHERE id=?", username, *passwordHash, boolInt(mustChange), id)
		if err != nil {
			return nil, err
		}
	} else {
		_, err := db.conn.Exec("UPDATE users SET username=?, must_change_password=? WHERE id=?", username, boolInt(mustChange), id)
		if err != nil {
			return nil, err
		}
	}
	return db.GetUserByID(id)
}

func (db *DB) CreateAdminSession(userID int64, token, ip, userAgent string, ttl time.Duration) error {
	_, err := db.conn.Exec(`
		INSERT INTO admin_sessions (user_id, token_hash, ip_address, user_agent, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		userID, hashToken(token), ip, userAgent, time.Now().Add(ttl), time.Now(),
	)
	return err
}

func (db *DB) GetUserBySessionToken(token string) (*User, error) {
	tokenHash := hashToken(token)
	var userID int64
	err := db.conn.QueryRow(`
		SELECT user_id
		FROM admin_sessions
		WHERE token_hash = ? AND revoked_at IS NULL AND expires_at > ?`,
		tokenHash, time.Now(),
	).Scan(&userID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, _ = db.conn.Exec("UPDATE admin_sessions SET last_seen_at=? WHERE token_hash=?", time.Now(), tokenHash)
	return db.GetUserByID(userID)
}

func (db *DB) RevokeSessionToken(token string) error {
	_, err := db.conn.Exec("UPDATE admin_sessions SET revoked_at=? WHERE token_hash=?", time.Now(), hashToken(token))
	return err
}

func (db *DB) CleanupExpiredSessions() error {
	_, err := db.conn.Exec("DELETE FROM admin_sessions WHERE expires_at <= ? OR revoked_at IS NOT NULL", time.Now())
	return err
}

// Audit logs

func (db *DB) AddAuditLog(eventType, result string, actorUserID *int64, username, ip, targetType string, targetID *int64, message, metadata string) error {
	var actorValue any
	if actorUserID != nil {
		actorValue = *actorUserID
	}
	var targetValue any
	if targetID != nil {
		targetValue = *targetID
	}
	_, err := db.conn.Exec(`
		INSERT INTO audit_logs (event_type, result, actor_user_id, username, ip_address, target_type, target_id, message, metadata)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		eventType, result, actorValue, username, ip, targetType, targetValue, message, metadata,
	)
	return err
}

func (db *DB) ListAuditLogs(opts AuditLogListOptions) (*AuditLogPage, error) {
	page, pageSize, offset := normalizePaging(opts.Page, opts.PageSize)
	where := make([]string, 0)
	args := make([]any, 0)
	if opts.EventType != "" {
		where = append(where, "event_type = ?")
		args = append(args, opts.EventType)
	}
	if opts.Result != "" {
		where = append(where, "result = ?")
		args = append(args, opts.Result)
	}
	q := strings.TrimSpace(opts.Query)
	if q != "" {
		where = append(where, "(username LIKE ? OR ip_address LIKE ? OR message LIKE ? OR target_type LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like, like)
	}
	if opts.From != nil {
		where = append(where, "created_at >= ?")
		args = append(args, *opts.From)
	}
	if opts.To != nil {
		where = append(where, "created_at <= ?")
		args = append(args, *opts.To)
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := db.conn.QueryRow("SELECT COUNT(*) FROM audit_logs"+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := db.conn.Query(`
		SELECT id, event_type, result, actor_user_id, username, ip_address, target_type, target_id, message, metadata, created_at
		FROM audit_logs`+whereSQL+`
		ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]AuditLog, 0)
	for rows.Next() {
		var item AuditLog
		var actorID sql.NullInt64
		var targetID sql.NullInt64
		if err := rows.Scan(&item.ID, &item.EventType, &item.Result, &actorID, &item.Username, &item.IPAddress, &item.TargetType, &targetID, &item.Message, &item.Metadata, &item.CreatedAt); err != nil {
			return nil, err
		}
		if actorID.Valid {
			v := actorID.Int64
			item.ActorUserID = &v
		}
		if targetID.Valid {
			v := targetID.Int64
			item.TargetID = &v
		}
		items = append(items, item)
	}
	return &AuditLogPage{Items: items, Total: total, Page: page, PageSize: pageSize}, rows.Err()
}

func (db *DB) Close() error {
	return db.conn.Close()
}
