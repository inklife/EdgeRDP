package main

import (
	"database/sql"
	"encoding/json"
	"time"
)

type JSONNullTime struct {
	sql.NullTime
}

func (t JSONNullTime) MarshalJSON() ([]byte, error) {
	if !t.Valid {
		return []byte("null"), nil
	}
	return json.Marshal(t.Time.Format(time.RFC3339))
}

type User struct {
	ID                 int64     `json:"id"`
	Username           string    `json:"username"`
	PasswordHash       string    `json:"-"`
	MustChangePassword bool      `json:"must_change_password"`
	CreatedAt          time.Time `json:"created_at"`
}

type Device struct {
	ID            int64        `json:"id"`
	Name          string       `json:"name"`
	Subdomain     string       `json:"subdomain"`
	Host          string       `json:"host"`
	Port          int          `json:"port"`
	TunnelPort    int          `json:"tunnel_port"`
	Enabled       bool         `json:"enabled"`
	Online        bool         `json:"online"`
	LastHeartbeat JSONNullTime `json:"last_heartbeat"`
	AgentVersion  *string      `json:"agent_version"`
	CreatedAt     time.Time    `json:"created_at"`
}

type ConnectionSession struct {
	ID                   int64        `json:"id"`
	DeviceID             *int64       `json:"device_id"`
	DeviceName           *string      `json:"device_name,omitempty"`
	Subdomain            string       `json:"subdomain"`
	SNI                  string       `json:"sni"`
	ClientIP             string       `json:"client_ip"`
	ClientPort           int          `json:"client_port"`
	BackendAddress       string       `json:"backend_address"`
	StartedAt            time.Time    `json:"started_at"`
	EndedAt              JSONNullTime `json:"ended_at"`
	DurationMs           *int64       `json:"duration_ms"`
	Status               string       `json:"status"`
	FailureStage         string       `json:"failure_stage"`
	FailureReason        string       `json:"failure_reason"`
	BytesClientToBackend int64        `json:"bytes_client_to_backend"`
	BytesBackendToClient int64        `json:"bytes_backend_to_client"`
	CreatedAt            time.Time    `json:"created_at"`
}

type DeviceListOptions struct {
	Page     int
	PageSize int
	Query    string
	Online   *bool
	Enabled  *bool
}

type SessionListOptions struct {
	Page     int
	PageSize int
	DeviceID *int64
	Status   string
	Query    string
	From     *time.Time
	To       *time.Time
}

type AuditLogListOptions struct {
	Page      int
	PageSize  int
	EventType string
	Result    string
	Query     string
	From      *time.Time
	To        *time.Time
}

type DeviceCounts struct {
	Total    int `json:"total"`
	Online   int `json:"online"`
	Enabled  int `json:"enabled"`
	Disabled int `json:"disabled"`
}

type DevicePage struct {
	Items    []Device     `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Counts   DeviceCounts `json:"counts"`
}

type SessionPage struct {
	Items    []ConnectionSession `json:"items"`
	Total    int                 `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
}

type AuditLog struct {
	ID          int64     `json:"id"`
	EventType   string    `json:"event_type"`
	Result      string    `json:"result"`
	ActorUserID *int64    `json:"actor_user_id"`
	Username    string    `json:"username"`
	IPAddress   string    `json:"ip_address"`
	TargetType  string    `json:"target_type"`
	TargetID    *int64    `json:"target_id"`
	Message     string    `json:"message"`
	Metadata    string    `json:"metadata"`
	CreatedAt   time.Time `json:"created_at"`
}

type AuditLogPage struct {
	Items    []AuditLog `json:"items"`
	Total    int        `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
}
