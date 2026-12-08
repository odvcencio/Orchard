package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
)

const repoEventKeepAliveInterval = 25 * time.Second

func (s *Server) handleRepoEvents(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoRequest(w, r, false)
	if !ok {
		return
	}
	claims := auth.GetClaims(r.Context())
	controller := http.NewResponseController(w)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	if err := controller.Flush(); err != nil {
		jsonError(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	events, unsubscribe := s.realtime.Subscribe(repo.ID)
	defer unsubscribe()

	ticker := time.NewTicker(repoEventKeepAliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-events:
			body, err := json.Marshal(event)
			if err != nil {
				slog.Error("realtime: marshal event", "error", err)
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, body); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		case <-ticker.C:
			// Re-verify authorization periodically so revoked sessions/tokens
			// or newly-privatized repositories stop streaming promptly.
			currentRepo, err := s.repoSvc.GetByID(r.Context(), repo.ID)
			if err != nil || currentRepo == nil {
				return
			}
			if currentRepo.IsPrivate {
				if claims == nil || claims.UserID <= 0 || !claims.CanAccessRepo(currentRepo.ID) {
					return
				}
				if claims.IsAgent() {
					if claims.AgentTokenHash == "" {
						return
					}
					tok, err := s.db.GetAgentTokenByHash(r.Context(), claims.AgentTokenHash)
					if err != nil || tok == nil || tok.RevokedAt != nil || (tok.ExpiresAt != nil && time.Now().UTC().After(*tok.ExpiresAt)) {
						return
					}
					if tok.RepoID != nil && *tok.RepoID != currentRepo.ID {
						return
					}
				} else if status, _ := s.validateUserSessionClaims(r.Context(), claims); status != http.StatusOK {
					return
				}
				allowed, err := s.userHasRepoPermission(r.Context(), currentRepo, claims.UserID, repoActionRead)
				if err != nil || !allowed {
					return
				}
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	}
}
