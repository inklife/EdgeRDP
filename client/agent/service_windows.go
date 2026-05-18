//go:build windows

package main

import (
	"context"
	"log/slog"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

type agentService struct {
	logger *slog.Logger
	cfg    *Config
}

func (s *agentService) Execute(args []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (ssec bool, errno uint32) {
	const cmdsAccepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runAgentWithContext(ctx, s.logger, s.cfg); err != nil {
			s.logger.Error("agent run error", "err", err)
		}
	}()

	changes <- svc.Status{State: svc.Running, Accepts: cmdsAccepted}

	for {
		select {
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			default:
				s.logger.Error("unexpected control request", "cmd", c.Cmd)
			}
		}
	}
}

func runService(logger *slog.Logger, cfg *Config) error {
	eventLog, err := eventlog.Open("EdgeRDPAgent")
	if err == nil {
		defer eventLog.Close()
	}
	return svc.Run("EdgeRDPAgent", &agentService{logger: logger, cfg: cfg})
}

func isWindowsService() bool {
	isSvc, err := svc.IsWindowsService()
	if err != nil {
		return false
	}
	return isSvc
}
