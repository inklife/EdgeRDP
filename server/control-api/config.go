package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	defaultWebPort       = 4390
	defaultTunnelPort    = 4389
	defaultRDPRouterPort = 3389
)

type AppConfig struct {
	ServerDomain string          `yaml:"server_domain"`
	DBPath       string          `yaml:"db_path"`
	Web          WebConfig       `yaml:"web"`
	Tunnel       TunnelConfig    `yaml:"tunnel"`
	RDPRouter    RDPRouterConfig `yaml:"rdp_router"`
	HTTPS        HTTPSConfig     `yaml:"https"`
	Updates      UpdatesConfig   `yaml:"updates"`
	Security     SecurityConfig  `yaml:"security"`
}

type WebConfig struct {
	ListenHost   string `yaml:"listen_host"`
	ListenPort   int    `yaml:"listen_port"`
	PublicScheme string `yaml:"public_scheme"`
}

type TunnelConfig struct {
	ListenHost string `yaml:"listen_host"`
	ListenPort int    `yaml:"listen_port"`
	PublicPort int    `yaml:"public_port"`
	Mode       string `yaml:"mode"`
}

type RDPRouterConfig struct {
	ListenHost string `yaml:"listen_host"`
	ListenPort int    `yaml:"listen_port"`
}

type HTTPSConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Provider    string `yaml:"provider"`
	AutoInstall bool   `yaml:"auto_install"`
}

type UpdatesConfig struct {
	Dir     string `yaml:"dir"`
	Channel string `yaml:"channel"`
}

type SecurityConfig struct {
	SecretKey            string `yaml:"secret_key"`
	SessionTTLHours      int    `yaml:"session_ttl_hours"`
	CaptchaAfterFailures int    `yaml:"captcha_after_failures"`
	LockAfterFailures    int    `yaml:"lock_after_failures"`
}

func loadAppConfig(path string) (*AppConfig, error) {
	cfg := defaultAppConfig()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config: %w", err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config: %w", err)
		}
	}
	applyEnvOverrides(cfg)
	normalizeAppConfig(cfg)
	return cfg, nil
}

func defaultAppConfig() *AppConfig {
	return &AppConfig{
		ServerDomain: "localhost",
		DBPath:       "edgerdp.db",
		Web: WebConfig{
			ListenPort: defaultWebPort,
		},
		Tunnel: TunnelConfig{
			ListenHost: "0.0.0.0",
			ListenPort: defaultTunnelPort,
			PublicPort: defaultTunnelPort,
			Mode:       "tcp",
		},
		RDPRouter: RDPRouterConfig{
			ListenHost: "0.0.0.0",
			ListenPort: defaultRDPRouterPort,
		},
		HTTPS: HTTPSConfig{
			Provider:    "caddy",
			AutoInstall: true,
		},
		Updates: UpdatesConfig{
			Dir:     "updates",
			Channel: "stable",
		},
		Security: SecurityConfig{
			SessionTTLHours:      24,
			CaptchaAfterFailures: 3,
			LockAfterFailures:    5,
		},
	}
}

func applyEnvOverrides(cfg *AppConfig) {
	if v := os.Getenv("EDGERDP_DB"); v != "" {
		cfg.DBPath = v
	}
	if v := os.Getenv("EDGERDP_SERVER_DOMAIN"); v != "" {
		cfg.ServerDomain = v
	}
	if v := os.Getenv("EDGERDP_LISTEN"); v != "" {
		host, port := parseAddr(v, cfg.Web.ListenHost, cfg.Web.ListenPort)
		cfg.Web.ListenHost = host
		cfg.Web.ListenPort = port
	}
	if v := os.Getenv("EDGERDP_TUNNEL"); v != "" {
		host, port := parseAddr(v, cfg.Tunnel.ListenHost, cfg.Tunnel.ListenPort)
		cfg.Tunnel.ListenHost = host
		cfg.Tunnel.ListenPort = port
		cfg.Tunnel.PublicPort = port
	}
	if v := os.Getenv("EDGERDP_HTTPS"); v != "" {
		cfg.HTTPS.Enabled = strings.EqualFold(v, "true") || v == "1" || strings.EqualFold(v, "yes")
	}
	if v := os.Getenv("EDGERDP_UPDATES_DIR"); v != "" {
		cfg.Updates.Dir = v
	}
	if v := os.Getenv("EDGERDP_SECRET_KEY"); v != "" {
		cfg.Security.SecretKey = v
	}
	if v := os.Getenv("EDGERDP_SESSION_TTL_HOURS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Security.SessionTTLHours = n
		}
	}
	if v := os.Getenv("EDGERDP_CAPTCHA_AFTER_FAILURES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Security.CaptchaAfterFailures = n
		}
	}
	if v := os.Getenv("EDGERDP_LOCK_AFTER_FAILURES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Security.LockAfterFailures = n
		}
	}
}

func normalizeAppConfig(cfg *AppConfig) {
	cfg.ServerDomain = normalizeDomain(cfg.ServerDomain)
	if cfg.ServerDomain == "" {
		cfg.ServerDomain = "localhost"
	}
	if cfg.DBPath == "" {
		cfg.DBPath = "edgerdp.db"
	}
	if cfg.Web.ListenPort <= 0 {
		cfg.Web.ListenPort = defaultWebPort
	}
	if cfg.Web.ListenHost == "" {
		if cfg.HTTPS.Enabled {
			cfg.Web.ListenHost = "127.0.0.1"
		} else {
			cfg.Web.ListenHost = "0.0.0.0"
		}
	}
	if cfg.Web.PublicScheme == "" {
		if cfg.HTTPS.Enabled {
			cfg.Web.PublicScheme = "https"
		} else {
			cfg.Web.PublicScheme = "http"
		}
	}
	cfg.Web.PublicScheme = strings.ToLower(cfg.Web.PublicScheme)
	if cfg.Tunnel.ListenHost == "" {
		cfg.Tunnel.ListenHost = "0.0.0.0"
	}
	if cfg.Tunnel.ListenPort <= 0 {
		cfg.Tunnel.ListenPort = defaultTunnelPort
	}
	if cfg.Tunnel.PublicPort <= 0 {
		cfg.Tunnel.PublicPort = cfg.Tunnel.ListenPort
	}
	if cfg.Tunnel.Mode == "" {
		cfg.Tunnel.Mode = "tcp"
	}
	if cfg.RDPRouter.ListenHost == "" {
		cfg.RDPRouter.ListenHost = "0.0.0.0"
	}
	if cfg.RDPRouter.ListenPort <= 0 {
		cfg.RDPRouter.ListenPort = defaultRDPRouterPort
	}
	if cfg.HTTPS.Provider == "" {
		cfg.HTTPS.Provider = "caddy"
	}
	if cfg.Updates.Dir == "" {
		cfg.Updates.Dir = "updates"
	}
	if cfg.Updates.Channel == "" {
		cfg.Updates.Channel = "stable"
	}
	if cfg.Security.SessionTTLHours <= 0 {
		cfg.Security.SessionTTLHours = 24
	}
	if cfg.Security.CaptchaAfterFailures <= 0 {
		cfg.Security.CaptchaAfterFailures = 3
	}
	if cfg.Security.LockAfterFailures <= 0 {
		cfg.Security.LockAfterFailures = 5
	}
	if cfg.Security.LockAfterFailures < cfg.Security.CaptchaAfterFailures {
		cfg.Security.LockAfterFailures = cfg.Security.CaptchaAfterFailures
	}
	cfg.Updates.Channel = strings.Trim(strings.ToLower(cfg.Updates.Channel), "/")
	if cfg.Updates.Channel == "" {
		cfg.Updates.Channel = "stable"
	}
}

func (cfg *AppConfig) CredentialSecret() (string, error) {
	secret := strings.TrimSpace(cfg.Security.SecretKey)
	if secret != "" {
		return secret, nil
	}
	if isLocalDomain(cfg.ServerDomain) {
		return "edgerdp-local-development-secret-change-me", nil
	}
	return "", fmt.Errorf("security.secret_key or EDGERDP_SECRET_KEY is required for non-local server_domain %q", cfg.ServerDomain)
}

func isLocalDomain(domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	return domain == "" || domain == "localhost" || domain == "127.0.0.1" || domain == "::1" || strings.HasSuffix(domain, ".local")
}

func parseAddr(addr, defaultHost string, defaultPort int) (string, int) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.HasPrefix(addr, ":") {
			port, _ := strconv.Atoi(strings.TrimPrefix(addr, ":"))
			return defaultHost, port
		}
		return defaultHost, defaultPort
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 {
		port = defaultPort
	}
	return host, port
}

func normalizeDomain(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "https://")
	value = strings.TrimPrefix(value, "http://")
	value = strings.TrimSuffix(value, "/")
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	return strings.Trim(value, ".")
}

func (cfg *AppConfig) WebListenAddr() string {
	return net.JoinHostPort(cfg.Web.ListenHost, strconv.Itoa(cfg.Web.ListenPort))
}

func (cfg *AppConfig) TunnelListenAddr() string {
	return net.JoinHostPort(cfg.Tunnel.ListenHost, strconv.Itoa(cfg.Tunnel.ListenPort))
}

func (cfg *AppConfig) HTTPSURL() string {
	return "https://" + cfg.ServerDomain
}

func (cfg *AppConfig) HTTPFallbackURL() string {
	return "http://" + net.JoinHostPort(cfg.ServerDomain, strconv.Itoa(cfg.Web.ListenPort))
}

func (cfg *AppConfig) WebPublicURL() string {
	if cfg.Web.PublicScheme == "https" {
		return cfg.HTTPSURL()
	}
	return cfg.HTTPFallbackURL()
}

func (cfg *AppConfig) TunnelPublicAddress() string {
	return net.JoinHostPort(cfg.ServerDomain, strconv.Itoa(cfg.Tunnel.PublicPort))
}

func (cfg *AppConfig) RDPAddress(subdomain string) string {
	subdomain = strings.Trim(strings.ToLower(subdomain), ".")
	if subdomain == "" {
		return ""
	}
	return subdomain + "." + cfg.ServerDomain
}

func (cfg *AppConfig) PublicConfig() map[string]any {
	return map[string]any{
		"server_domain":      cfg.ServerDomain,
		"web_url":            cfg.WebPublicURL(),
		"admin_https_url":    cfg.HTTPSURL(),
		"admin_http_url":     cfg.HTTPFallbackURL(),
		"api_https_url":      cfg.HTTPSURL(),
		"api_http_url":       cfg.HTTPFallbackURL(),
		"tunnel_address":     cfg.TunnelPublicAddress(),
		"tunnel_port":        cfg.Tunnel.PublicPort,
		"tunnel_mode":        cfg.Tunnel.Mode,
		"rdp_port":           cfg.RDPRouter.ListenPort,
		"rdp_address_format": "{subdomain}." + cfg.ServerDomain,
		"https_enabled":      cfg.HTTPS.Enabled,
		"https_provider":     cfg.HTTPS.Provider,
		"http_fallback_port": cfg.Web.ListenPort,
		"update_url":         cfg.WebPublicURL() + "/edgerdp/update/" + cfg.Updates.Channel + "/windows-amd64.json",
	}
}
