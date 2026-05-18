package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type contextKey string

const userContextKey contextKey = "user"

type API struct {
	db      *DB
	logger  *slog.Logger
	limiter *loginLimiter
	cfg     *AppConfig
	tunnels *TunnelManager
	secret  string
}

func NewAPI(db *DB, logger *slog.Logger, cfg *AppConfig, secret string) *API {
	return &API{db: db, logger: logger, limiter: newLoginLimiter(cfg.Security.CaptchaAfterFailures, cfg.Security.LockAfterFailures), cfg: cfg, secret: secret}
}

func (a *API) SetTunnelManager(tm *TunnelManager) {
	a.tunnels = tm
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func normalizeSubdomain(value string) string {
	return strings.Trim(strings.ToLower(value), ".")
}

func validSubdomain(value string) bool {
	if value == "" || len(value) > 63 {
		return false
	}
	for _, r := range value {
		if r == '.' || r == '_' {
			return false
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		return false
	}
	return value[0] != '-' && value[len(value)-1] != '-'
}

// Middleware

func (a *API) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		a.logger.Debug("http request", "method", r.Method, "path", r.URL.Path, "duration", time.Since(start).String())
	})
}

func (a *API) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "missing authorization")
			return
		}
		user, err := a.db.GetUserBySessionToken(token)
		if err != nil {
			a.logger.Error("session lookup failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if user == nil {
			writeError(w, http.StatusUnauthorized, "invalid token")
			return
		}
		if user.MustChangePassword && !(r.URL.Path == "/api/me" && (r.Method == http.MethodGet || r.Method == http.MethodPut)) && r.URL.Path != "/api/logout" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "password change required", "must_change_password": true})
			return
		}
		ctx := context.WithValue(r.Context(), userContextKey, user)
		next(w, r.WithContext(ctx))
	}
}

func bearerToken(r *http.Request) (string, bool) {
	auth := r.Header.Get("Authorization")
	parts := strings.SplitN(auth, " ", 2)
	if len(parts) != 2 || parts[0] != "Bearer" || strings.TrimSpace(parts[1]) == "" {
		return "", false
	}
	return strings.TrimSpace(parts[1]), true
}

func currentUser(r *http.Request) *User {
	user, _ := r.Context().Value(userContextKey).(*User)
	return user
}

func clientIP(r *http.Request) string {
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		return strings.TrimSpace(parts[0])
	}
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		return realIP
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func auditUserID(user *User) *int64 {
	if user == nil {
		return nil
	}
	id := user.ID
	return &id
}

func int64Ptr(v int64) *int64 {
	return &v
}

func (a *API) audit(r *http.Request, eventType, result string, user *User, username, targetType string, targetID *int64, message string, metadata any) {
	if username == "" && user != nil {
		username = user.Username
	}
	meta := ""
	if metadata != nil {
		if data, err := json.Marshal(metadata); err == nil {
			meta = string(data)
		}
	}
	if err := a.db.AddAuditLog(eventType, result, auditUserID(user), username, clientIP(r), targetType, targetID, message, meta); err != nil {
		a.logger.Warn("write audit log failed", "err", err, "event", eventType)
	}
}

func parseBoolPtr(value string) (*bool, error) {
	if value == "" {
		return nil, nil
	}
	v, err := strconv.ParseBool(value)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func parseIntDefault(value string, fallback int) int {
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return n
}

func parseTimePtr(value string) (*time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		t, err := time.Parse(layout, value)
		if err == nil {
			return &t, nil
		}
	}
	return nil, strconv.ErrSyntax
}

func (a *API) loginError(w http.ResponseWriter, r *http.Request, status int, msg, eventResult, username string) {
	ip := clientIP(r)
	requiresCaptcha := a.limiter.requiresCaptcha(ip)
	resp := map[string]any{"error": msg, "requires_captcha": requiresCaptcha}
	if requiresCaptcha {
		captchaID, _, err := a.limiter.createCaptcha()
		if err == nil {
			resp["captcha_id"] = captchaID
			resp["captcha_image_url"] = "/api/captcha?id=" + captchaID
		}
	}
	a.audit(r, "login", eventResult, nil, username, "", nil, msg, nil)
	writeJSON(w, status, resp)
}

// Agent auth

func (a *API) authenticateAgent(password, subdomain string) (*Device, bool, error) {
	dev, err := a.db.GetDeviceByCredential(password)
	if err != nil || dev == nil {
		return nil, false, err
	}
	if !dev.Enabled {
		return dev, false, nil
	}
	if subdomain != "" && normalizeSubdomain(subdomain) != dev.Subdomain {
		return dev, false, nil
	}
	return dev, true, nil
}

func (a *API) handleAgentLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Password  string `json:"password"`
		Subdomain string `json:"subdomain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	dev, ok, err := a.authenticateAgent(req.Password, req.Subdomain)
	if err != nil {
		a.logger.Error("db error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid credential")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":   dev.ID,
		"subdomain":   dev.Subdomain,
		"tunnel_port": dev.TunnelPort,
		"rdp_address": a.cfg.RDPAddress(dev.Subdomain),
	})
}

func (a *API) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Password     string `json:"password"`
		Subdomain    string `json:"subdomain"`
		AgentVersion string `json:"agent_version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	dev, ok, err := a.authenticateAgent(req.Password, req.Subdomain)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid credential")
		return
	}
	_ = a.db.SetDeviceOnline(dev.ID, true)
	if req.AgentVersion != "" {
		_, _ = a.db.conn.Exec("UPDATE devices SET agent_version=? WHERE id=?", req.AgentVersion, dev.ID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Handlers

func (a *API) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ip := clientIP(r)
	if !a.limiter.isAllowed(ip) {
		a.loginError(w, r, http.StatusTooManyRequests, "too many failed attempts, please try again later", "locked", "")
		return
	}
	var req struct {
		Username      string `json:"username"`
		Password      string `json:"password"`
		CaptchaID     string `json:"captcha_id"`
		CaptchaAnswer string `json:"captcha_answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if a.limiter.requiresCaptcha(ip) && !a.limiter.verifyCaptcha(req.CaptchaID, req.CaptchaAnswer) {
		a.limiter.recordFail(ip)
		a.loginError(w, r, http.StatusUnauthorized, "captcha answer is incorrect", "captcha_error", req.Username)
		return
	}
	user, err := a.db.GetUserByUsername(req.Username)
	if err != nil {
		a.logger.Error("db error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if user == nil || !passwordMatches(user.PasswordHash, req.Password) {
		a.limiter.recordFail(ip)
		a.loginError(w, r, http.StatusUnauthorized, "invalid credentials", "failed", req.Username)
		return
	}
	a.limiter.recordSuccess(ip)
	token, err := randomToken(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := a.db.CreateAdminSession(user.ID, token, ip, r.UserAgent(), time.Duration(a.cfg.Security.SessionTTLHours)*time.Hour); err != nil {
		a.logger.Error("create session failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.audit(r, "login", "success", user, "", "", nil, "login succeeded", nil)
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": user})
}

func (a *API) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	token, _ := bearerToken(r)
	_ = a.db.RevokeSessionToken(token)
	a.audit(r, "logout", "success", currentUser(r), "", "", nil, "logout", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) handleMe(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	if user == nil {
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, user)
	case http.MethodPut:
		var req struct {
			Username        string `json:"username"`
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}
		req.Username = strings.TrimSpace(req.Username)
		if req.Username == "" {
			writeError(w, http.StatusBadRequest, "username required")
			return
		}
		var newHash *string
		mustChange := user.MustChangePassword
		if req.NewPassword != "" {
			if len(req.NewPassword) < 6 {
				writeError(w, http.StatusBadRequest, "new password must be at least 6 characters")
				return
			}
			if !passwordMatches(user.PasswordHash, req.CurrentPassword) {
				a.audit(r, "account_update", "failed", user, "", "user", &user.ID, "current password mismatch", nil)
				writeError(w, http.StatusUnauthorized, "current password is incorrect")
				return
			}
			hashed, err := hashPassword(req.NewPassword)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			newHash = &hashed
			mustChange = false
		}
		updated, err := a.db.UpdateUser(user.ID, req.Username, newHash, mustChange)
		if err != nil {
			a.logger.Error("update user failed", "err", err)
			writeError(w, http.StatusInternalServerError, "update account failed")
			return
		}
		a.audit(r, "account_update", "success", updated, "", "user", &updated.ID, "account updated", map[string]any{"changed_password": newHash != nil})
		writeJSON(w, http.StatusOK, updated)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) handleDevices(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	switch r.Method {
	case http.MethodGet:
		online, err := parseBoolPtr(r.URL.Query().Get("online"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid online filter")
			return
		}
		enabled, err := parseBoolPtr(r.URL.Query().Get("enabled"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid enabled filter")
			return
		}
		page, err := a.db.ListDevices(DeviceListOptions{
			Page:     parseIntDefault(r.URL.Query().Get("page"), 1),
			PageSize: parseIntDefault(r.URL.Query().Get("page_size"), 20),
			Query:    r.URL.Query().Get("q"),
			Online:   online,
			Enabled:  enabled,
		})
		if err != nil {
			a.logger.Error("list devices", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		writeJSON(w, http.StatusOK, page)
	case http.MethodPost:
		var req struct {
			Name      string `json:"name"`
			Subdomain string `json:"subdomain"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Subdomain = normalizeSubdomain(req.Subdomain)
		if req.Name == "" || req.Subdomain == "" {
			writeError(w, http.StatusBadRequest, "name and subdomain required")
			return
		}
		if !validSubdomain(req.Subdomain) {
			writeError(w, http.StatusBadRequest, "subdomain must be a single DNS label")
			return
		}
		dev, err := a.db.CreateDevice(req.Name, req.Subdomain)
		if err != nil {
			a.logger.Error("create device", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		cred, err := generateDeviceCredential(dev.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if err := a.db.SetDeviceCredential(dev.ID, cred); err != nil {
			a.logger.Error("set credential", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		a.audit(r, "device_create", "success", user, "", "device", &dev.ID, "device created", map[string]any{"subdomain": dev.Subdomain})
		writeJSON(w, http.StatusCreated, map[string]any{"device": dev, "credential": cred})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func deviceIDFromPath(path string) (int64, string, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 3 {
		return 0, "", strconv.ErrSyntax
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	action := ""
	if len(parts) > 3 {
		action = parts[3]
	}
	return id, action, err
}

func (a *API) disconnectDevice(id int64) {
	if a.tunnels != nil {
		a.tunnels.CloseDevice(id)
	}
	_ = a.db.SetDeviceOnline(id, false)
}

func (a *API) handleDevice(w http.ResponseWriter, r *http.Request) {
	id, _, err := deviceIDFromPath(r.URL.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid device id")
		return
	}
	user := currentUser(r)
	switch r.Method {
	case http.MethodGet:
		dev, err := a.db.GetDevice(id)
		if err != nil {
			a.logger.Error("get device", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if dev == nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeJSON(w, http.StatusOK, dev)
	case http.MethodPut:
		var req struct {
			Name      string `json:"name"`
			Subdomain string `json:"subdomain"`
			Enabled   bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Subdomain = normalizeSubdomain(req.Subdomain)
		if req.Name == "" || req.Subdomain == "" {
			writeError(w, http.StatusBadRequest, "name and subdomain required")
			return
		}
		if !validSubdomain(req.Subdomain) {
			writeError(w, http.StatusBadRequest, "subdomain must be a single DNS label")
			return
		}
		dev, err := a.db.UpdateDevice(id, req.Name, req.Subdomain, req.Enabled)
		if err != nil {
			a.logger.Error("update device", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !req.Enabled {
			a.disconnectDevice(id)
		}
		a.audit(r, "device_update", "success", user, "", "device", &id, "device updated", map[string]any{"enabled": req.Enabled})
		writeJSON(w, http.StatusOK, dev)
	case http.MethodDelete:
		a.disconnectDevice(id)
		if err := a.db.DeleteDevice(id); err != nil {
			a.logger.Error("delete device", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		a.audit(r, "device_delete", "success", user, "", "device", &id, "device deleted", nil)
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) handleDeviceCredential(w http.ResponseWriter, r *http.Request) {
	id, _, err := deviceIDFromPath(r.URL.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid device id")
		return
	}
	user := currentUser(r)
	if dev, err := a.db.GetDevice(id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	} else if dev == nil {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		cred, err := a.db.GetCredentialByDevice(id)
		if err != nil {
			a.logger.Error("get credential", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		a.audit(r, "credential_view", "success", user, "", "device", &id, "credential viewed", nil)
		writeJSON(w, http.StatusOK, map[string]string{"credential": cred})
	case http.MethodPut:
		var req struct {
			Credential string `json:"credential"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}
		req.Credential = strings.TrimSpace(req.Credential)
		if len(req.Credential) < 8 {
			writeError(w, http.StatusBadRequest, "credential must be at least 8 characters")
			return
		}
		if err := a.db.SetDeviceCredential(id, req.Credential); err != nil {
			a.logger.Error("set credential", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		a.disconnectDevice(id)
		a.audit(r, "credential_update", "success", user, "", "device", &id, "credential updated", nil)
		writeJSON(w, http.StatusOK, map[string]string{"credential": req.Credential})
	case http.MethodPost:
		cred, err := generateDeviceCredential(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if err := a.db.SetDeviceCredential(id, cred); err != nil {
			a.logger.Error("set credential", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		a.disconnectDevice(id)
		a.audit(r, "credential_reset", "success", user, "", "device", &id, "credential reset", nil)
		writeJSON(w, http.StatusOK, map[string]string{"credential": cred})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *API) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var deviceID *int64
	if value := r.URL.Query().Get("device_id"); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid device_id")
			return
		}
		deviceID = &id
	}
	from, err := parseTimePtr(r.URL.Query().Get("from"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid from")
		return
	}
	to, err := parseTimePtr(r.URL.Query().Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid to")
		return
	}
	page, err := a.db.ListSessions(SessionListOptions{
		Page:     parseIntDefault(r.URL.Query().Get("page"), 1),
		PageSize: parseIntDefault(r.URL.Query().Get("page_size"), 20),
		DeviceID: deviceID,
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Query:    r.URL.Query().Get("q"),
		From:     from,
		To:       to,
	})
	if err != nil {
		a.logger.Error("list sessions", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *API) handleAuditLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	from, err := parseTimePtr(r.URL.Query().Get("from"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid from")
		return
	}
	to, err := parseTimePtr(r.URL.Query().Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid to")
		return
	}
	page, err := a.db.ListAuditLogs(AuditLogListOptions{
		Page:      parseIntDefault(r.URL.Query().Get("page"), 1),
		PageSize:  parseIntDefault(r.URL.Query().Get("page_size"), 20),
		EventType: strings.TrimSpace(r.URL.Query().Get("event_type")),
		Result:    strings.TrimSpace(r.URL.Query().Get("result")),
		Query:     r.URL.Query().Get("q"),
		From:      from,
		To:        to,
	})
	if err != nil {
		a.logger.Error("list audit logs", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *API) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	counts, _ := a.db.DeviceCounts()
	var totalSessions, failedSessions int
	_ = a.db.conn.QueryRow("SELECT COUNT(*) FROM connection_sessions").Scan(&totalSessions)
	_ = a.db.conn.QueryRow("SELECT COUNT(*) FROM connection_sessions WHERE status = 'failed'").Scan(&failedSessions)
	writeJSON(w, http.StatusOK, map[string]any{
		"total_devices":   counts.Total,
		"online_devices":  counts.Online,
		"enabled_devices": counts.Enabled,
		"total_sessions":  totalSessions,
		"failed_sessions": failedSessions,
		"server_domain":   a.cfg.ServerDomain,
		"web_url":         a.cfg.WebPublicURL(),
		"tunnel_address":  a.cfg.TunnelPublicAddress(),
		"rdp_port":        a.cfg.RDPRouter.ListenPort,
	})
}

func (a *API) handlePublicConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, a.cfg.PublicConfig())
}

func spaFileServer(root string) http.Handler {
	fs := http.FileServer(http.Dir(root))
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fs.ServeHTTP(w, r)
			return
		}
		cleaned := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
		fullPath := filepath.Join(absRoot, cleaned)
		rel, err := filepath.Rel(absRoot, fullPath)
		if err != nil || strings.HasPrefix(rel, "..") {
			http.NotFound(w, r)
			return
		}
		if info, err := os.Stat(fullPath); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(absRoot, "index.html"))
	})
}

func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()

	// Public
	mux.HandleFunc("/api/public/config", a.handlePublicConfig)
	mux.HandleFunc("/api/captcha", a.handleCaptchaImage)
	mux.HandleFunc("/api/login", a.handleLogin)
	mux.HandleFunc("/api/agent/login", a.handleAgentLogin)
	mux.HandleFunc("/api/agent/heartbeat", a.handleAgentHeartbeat)
	mux.HandleFunc("/edgerdp/update/", a.handlePublicUpdateManifest)
	mux.HandleFunc("/edgerdp/download/", a.handlePublicUpdateDownload)

	// Auth required
	mux.HandleFunc("/api/logout", a.requireAuth(a.handleLogout))
	mux.HandleFunc("/api/me", a.requireAuth(a.handleMe))
	mux.HandleFunc("/api/devices", a.requireAuth(a.handleDevices))
	mux.HandleFunc("/api/devices/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/credential") {
			a.requireAuth(a.handleDeviceCredential)(w, r)
		} else {
			a.requireAuth(a.handleDevice)(w, r)
		}
	})
	mux.HandleFunc("/api/sessions", a.requireAuth(a.handleSessions))
	mux.HandleFunc("/api/audit-logs", a.requireAuth(a.handleAuditLogs))
	mux.HandleFunc("/api/status", a.requireAuth(a.handleStatus))
	mux.HandleFunc("/api/updates/client", a.requireAuth(a.handleUpdateAdmin))

	// Static files (admin web). Unknown non-API paths fall back to index.html for SPA routing.
	mux.Handle("/", spaFileServer("./static"))

	handler := a.corsMiddleware(mux)
	handler = a.loggingMiddleware(handler)
	return handler
}
