package main

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type BackendConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type ServerConfig struct {
	ListenHost     string `yaml:"listen_host"`
	ListenPort     int    `yaml:"listen_port"`
	IdleTimeout    int    `yaml:"idle_timeout"`
	ReadTimeout    int    `yaml:"read_timeout"`
	BackendTimeout int    `yaml:"backend_timeout"`
}

type DefaultBackendConfig struct {
	Enabled bool   `yaml:"enabled"`
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
}

type RdpNegotiationConfig struct {
	Flags                 int  `yaml:"flags"`
	ForceSelectedProtocol *int `yaml:"force_selected_protocol"`
}

type SecurityConfig struct {
	RejectUnknownSni bool `yaml:"reject_unknown_sni"`
	MaxConnPerIP     int  `yaml:"max_conn_per_ip"`
	MaxConnPerDevice int  `yaml:"max_conn_per_device"`
}

type Config struct {
	Server         ServerConfig             `yaml:"server"`
	Routes         map[string]BackendConfig `yaml:"routes"`
	DefaultBackend DefaultBackendConfig     `yaml:"default_backend"`
	RdpNegotiation RdpNegotiationConfig     `yaml:"rdp_negotiation"`
	Security       SecurityConfig           `yaml:"security"`
	DbPath         string                   `yaml:"db_path"`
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
	// normalize routes keys to lowercase
	normalized := make(map[string]BackendConfig, len(cfg.Routes))
	for k, v := range cfg.Routes {
		normalized[normalizeDomain(k)] = v
	}
	cfg.Routes = normalized
	return &cfg, nil
}

func normalizeDomain(s string) string {
	// simple lower-case
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			out = append(out, r+('a'-'A'))
		} else {
			out = append(out, r)
		}
	}
	return string(out)
}
