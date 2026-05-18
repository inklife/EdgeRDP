package main

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestMigrateLegacyDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(`
CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE devices (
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
CREATE TABLE device_credentials (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id INTEGER NOT NULL UNIQUE,
    credential TEXT NOT NULL,
    FOREIGN KEY (device_id) REFERENCES devices(id)
);
CREATE TABLE connection_sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    device_id INTEGER NOT NULL,
    client_ip TEXT NOT NULL,
    started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    ended_at DATETIME,
    status TEXT NOT NULL DEFAULT 'started',
    FOREIGN KEY (device_id) REFERENCES devices(id)
);
INSERT INTO users (username, password_hash) VALUES ('admin', 'admin');
INSERT INTO devices (id, name, subdomain, tunnel_port, enabled, online) VALUES (1, 'Legacy PC', 'legacy', 13389, 1, 1);
INSERT INTO device_credentials (device_id, credential) VALUES (1, 'legacy-secret');
INSERT INTO connection_sessions (device_id, client_ip, status) VALUES (1, '198.51.100.10', 'success');
`)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := openDB(dbPath, NewCredentialCrypto("test-secret"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	user, err := db.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if user == nil || !user.MustChangePassword || !passwordMatches(user.PasswordHash, "admin") || user.PasswordHash == "admin" {
		t.Fatalf("admin was not migrated to bcrypt with must_change_password: %#v", user)
	}

	cred, err := db.GetCredentialByDevice(1)
	if err != nil {
		t.Fatal(err)
	}
	if cred != "legacy-secret" {
		t.Fatalf("credential mismatch: %q", cred)
	}
	dev, err := db.GetDeviceByCredential("legacy-secret")
	if err != nil {
		t.Fatal(err)
	}
	if dev == nil || dev.ID != 1 {
		t.Fatalf("lookup hash did not resolve device: %#v", dev)
	}
	var plain string
	if err := db.conn.QueryRow("SELECT credential FROM device_credentials WHERE device_id=1").Scan(&plain); err != nil {
		t.Fatal(err)
	}
	if plain != "" {
		t.Fatalf("legacy plaintext credential not cleared: %q", plain)
	}

	if _, err := db.CreateExtendedSession(ConnectionSession{ClientIP: "203.0.113.9", SNI: "missing.example.com", Status: "failed", FailureStage: "route_lookup", FailureReason: "unknown_sni"}); err != nil {
		t.Fatalf("extended session with nil device failed: %v", err)
	}
}
