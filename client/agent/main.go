package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const agentVersion = "0.1.2"
const maxAgentLogSize = 20 * 1024 * 1024

var programStartTime = time.Now()

func main() {
	configPath := defaultConfigPath()
	if len(os.Args) > 1 {
		configPath = os.Args[1]
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	level := slog.LevelInfo
	if cfg.LogLevel == "DEBUG" {
		level = slog.LevelDebug
	}
	logFile, err := newAgentLogWriter(configPath)
	if err != nil {
		logFile = os.Stdout
	}
	logger := slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: level}))

	if isWindowsService() {
		logger.Info("EdgeRDP Agent starting as Windows Service", "version", agentVersion)
		if err := runService(logger, cfg); err != nil {
			logger.Error("service error", "err", err)
			os.Exit(1)
		}
		return
	}

	logger.Info("EdgeRDP Agent starting", "version", agentVersion, "server_domain", cfg.ServerDomain)
	if err := runAgent(logger, cfg); err != nil {
		logger.Error("agent error", "err", err)
		os.Exit(1)
	}
}

type cappedLogWriter struct {
	mu   sync.Mutex
	path string
	file *os.File
}

func newAgentLogWriter(configPath string) (io.Writer, error) {
	path := filepath.Join(filepath.Dir(configPath), "agent.log")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}
	return &cappedLogWriter{path: path, file: file}, nil
}

func (w *cappedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if info, err := w.file.Stat(); err == nil && info.Size()+int64(len(p)) > maxAgentLogSize {
		_ = w.file.Close()
		if err := os.WriteFile(w.path, nil, 0644); err != nil {
			return 0, err
		}
		file, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return 0, err
		}
		w.file = file
	}
	return w.file.Write(p)
}

func defaultConfigPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		if dir, err := os.UserConfigDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		return "agent.yaml"
	}
	return filepath.Join(base, "EdgeRDP", "agent.yaml")
}
