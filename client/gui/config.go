package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	ServerDomain             string `yaml:"server_domain" json:"server_domain"`
	Subdomain                string `yaml:"subdomain" json:"subdomain"`
	Password                 string `yaml:"password" json:"password"`
	TunnelPort               int    `yaml:"tunnel_port" json:"tunnel_port"`
	APIScheme                string `yaml:"api_scheme" json:"api_scheme"`
	HTTPFallbackPort         int    `yaml:"http_fallback_port" json:"http_fallback_port"`
	LocalRDP                 string `yaml:"local_rdp" json:"local_rdp"`
	AdminAddress             string `yaml:"admin_address" json:"admin_address"`
	LogLevel                 string `yaml:"log_level" json:"log_level"`
	PoolSize                 int    `yaml:"pool_size" json:"pool_size"`
	AutoStart                bool   `yaml:"auto_start" json:"auto_start"`
	UpdateURL                string `yaml:"update_url" json:"update_url"`
	UpdateFollowServerDomain bool   `yaml:"update_follow_server_domain" json:"update_follow_server_domain"`
	AutoCheckUpdate          *bool  `yaml:"auto_check_update" json:"auto_check_update"`
	LastUpdateCheck          string `yaml:"last_update_check" json:"last_update_check"`
}

func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	normalizeConfig(&cfg)
	return &cfg, nil
}

func normalizeConfig(cfg *Config) {
	cfg.ServerDomain = normalizeDomain(cfg.ServerDomain)
	cfg.Subdomain = strings.Trim(strings.ToLower(cfg.Subdomain), ".")
	if cfg.TunnelPort <= 0 {
		cfg.TunnelPort = 4389
	}
	if cfg.APIScheme == "" {
		cfg.APIScheme = "auto"
	}
	cfg.APIScheme = strings.ToLower(cfg.APIScheme)
	if cfg.HTTPFallbackPort <= 0 {
		cfg.HTTPFallbackPort = 4390
	}
	if cfg.LocalRDP == "" {
		cfg.LocalRDP = "127.0.0.1:3389"
	}
	if cfg.AdminAddress == "" {
		cfg.AdminAddress = "127.0.0.1:17777"
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "INFO"
	}
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = 3
	}
	if !cfg.AutoStart {
		cfg.AutoStart = true
	}
	if cfg.AutoCheckUpdate == nil {
		cfg.AutoCheckUpdate = boolPtr(true)
	}
	cfg.UpdateURL = strings.TrimSpace(cfg.UpdateURL)
	cfg.LastUpdateCheck = strings.TrimSpace(cfg.LastUpdateCheck)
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

func (cfg *Config) HTTPSBaseURL() string {
	return "https://" + cfg.ServerDomain
}

func (cfg *Config) HTTPBaseURL() string {
	return "http://" + net.JoinHostPort(cfg.ServerDomain, strconv.Itoa(cfg.HTTPFallbackPort))
}

func (cfg *Config) APIBaseCandidates() []string {
	switch cfg.APIScheme {
	case "https":
		return []string{cfg.HTTPSBaseURL()}
	case "http":
		return []string{cfg.HTTPBaseURL()}
	default:
		return []string{cfg.HTTPSBaseURL(), cfg.HTTPBaseURL()}
	}
}

func (cfg *Config) TunnelAddress() string {
	return net.JoinHostPort(cfg.ServerDomain, strconv.Itoa(cfg.TunnelPort))
}

func (cfg *Config) RDPAddress() string {
	if cfg.Subdomain == "" || cfg.ServerDomain == "" {
		return ""
	}
	return cfg.Subdomain + "." + cfg.ServerDomain
}

func (cfg *Config) AutoCheckUpdateEnabled() bool {
	if cfg.AutoCheckUpdate == nil {
		return true
	}
	return *cfg.AutoCheckUpdate
}
