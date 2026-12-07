package api

import (
	"context"
	"log/slog"
	"time"
)

const (
	authArtifactCleanupInterval = 30 * time.Minute
	webhookDeliveryPollInterval = 500 * time.Millisecond
)

func (s *Server) startMaintenanceLoop(parent context.Context) {
	s.maintenanceMu.Lock()
	defer s.maintenanceMu.Unlock()
	if s.maintenanceStarted {
		return
	}

	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	s.maintenanceCancel = cancel
	s.maintenanceDone = done
	s.maintenanceStarted = true

	go s.runMaintenanceLoop(ctx, done)
}

func (s *Server) stopMaintenanceLoop(ctx context.Context) error {
	s.maintenanceMu.Lock()
	if !s.maintenanceStarted {
		s.maintenanceMu.Unlock()
		return nil
	}
	cancel := s.maintenanceCancel
	done := s.maintenanceDone
	s.maintenanceMu.Unlock()

	cancel()

	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}

	s.maintenanceMu.Lock()
	s.maintenanceCancel = nil
	s.maintenanceDone = nil
	s.maintenanceStarted = false
	s.maintenanceMu.Unlock()
	return nil
}

func (s *Server) runMaintenanceLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	s.runAuthArtifactCleanup(ctx)

	cleanupTicker := time.NewTicker(authArtifactCleanupInterval)
	defer cleanupTicker.Stop()
	webhookTicker := time.NewTicker(webhookDeliveryPollInterval)
	defer webhookTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-cleanupTicker.C:
			s.runAuthArtifactCleanup(ctx)
		case <-webhookTicker.C:
			s.processPendingWebhookDeliveries(ctx)
		}
	}
}

func (s *Server) runAuthArtifactCleanup(ctx context.Context) {
	result, err := s.db.CleanupExpiredAuthArtifacts(ctx, time.Now().UTC())
	if err != nil {
		slog.Warn("cleanup auth artifacts", "error", err)
		return
	}
	if result.Total() > 0 {
		slog.Info("cleanup auth artifacts",
			"magic_link_tokens", result.MagicLinkTokens,
			"ssh_auth_challenges", result.SSHAuthChallenges,
			"webauthn_sessions", result.WebAuthnSessions,
			"user_sessions", result.UserSessions,
		)
	}
}

func (s *Server) processPendingWebhookDeliveries(ctx context.Context) {
	for {
		processed, err := s.webhookWorker.ProcessNextDeliveryJob(ctx)
		if err != nil {
			slog.Warn("process webhook delivery job", "error", err)
			return
		}
		if !processed {
			return
		}
	}
}
