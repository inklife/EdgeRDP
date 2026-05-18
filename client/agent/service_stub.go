//go:build !windows

package main

import (
	"log/slog"
)

func runService(logger *slog.Logger, cfg *Config) error {
	return runAgent(logger, cfg)
}

func isWindowsService() bool {
	return false
}
