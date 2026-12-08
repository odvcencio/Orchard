package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

const (
	agentTokenPrefix      = "oat_"
	maxAgentTokenLifetime = 24 * 365 // hours
	agentTokenAuthScheme  = "bearer "
)

var validAgentTypes = map[string]bool{
	"claude": true, "codex": true, "cursor": true, "custom": true,
}

var validScopes = map[string]bool{
	"*": true, "read": true, "write": true,
}

type createAgentTokenRequest struct {
	Name           string `json:"name"`
	AgentType      string `json:"agent_type"`
	Scopes         string `json:"scopes"`
	ExpiresInHours int    `json:"expires_in_hours"`
	RepoID         *int64 `json:"repo_id,omitempty"`
}

type createAgentTokenResponse struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Token       string     `json:"token"`
	TokenPrefix string     `json:"token_prefix"`
	AgentType   string     `json:"agent_type"`
	Scopes      string     `json:"scopes"`
	RepoID      *int64     `json:"repo_id,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (s *Server) handleCreateAgentToken(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())

	var req createAgentTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		jsonError(w, "name is required", http.StatusBadRequest)
		return
	}
	req.AgentType = strings.TrimSpace(strings.ToLower(req.AgentType))
	if req.AgentType == "" {
		req.AgentType = "custom"
	}
	if !validAgentTypes[req.AgentType] {
		jsonError(w, "agent_type must be one of: claude, codex, cursor, custom", http.StatusBadRequest)
		return
	}
	req.Scopes = strings.TrimSpace(req.Scopes)
	if req.Scopes == "" {
		req.Scopes = "*"
	}
	if !validScopes[req.Scopes] {
		jsonError(w, "scopes must be one of: *, read, write", http.StatusBadRequest)
		return
	}
	if req.ExpiresInHours < 0 || req.ExpiresInHours > maxAgentTokenLifetime {
		jsonError(w, "expires_in_hours must be between 0 and 8760", http.StatusBadRequest)
		return
	}

	// Validate repo_id if provided — user must own or be admin on the repo.
	if req.RepoID != nil {
		repo, err := s.db.GetRepositoryByID(r.Context(), *req.RepoID)
		if err != nil {
			jsonError(w, "repository not found", http.StatusBadRequest)
			return
		}
		allowed, err := s.userHasRepoAdminAccess(r.Context(), repo, claims.UserID)
		if err != nil {
			slog.Error("check repo agent token permissions", "error", err, "repo_id", repo.ID, "user_id", claims.UserID)
			jsonError(w, "failed to verify permissions", http.StatusInternalServerError)
			return
		}
		if !allowed {
			jsonError(w, "insufficient permissions on repository", http.StatusForbidden)
			return
		}
	}

	plainToken, tokenHash, prefix, err := generateAgentToken()
	if err != nil {
		jsonError(w, "failed to generate token", http.StatusInternalServerError)
		return
	}

	token := &models.AgentToken{
		UserID:      claims.UserID,
		RepoID:      req.RepoID,
		Name:        req.Name,
		TokenHash:   tokenHash,
		TokenPrefix: prefix,
		AgentType:   req.AgentType,
		Scopes:      req.Scopes,
	}
	if req.ExpiresInHours > 0 {
		expiresAt := time.Now().UTC().Add(time.Duration(req.ExpiresInHours) * time.Hour)
		token.ExpiresAt = &expiresAt
	}

	if err := s.db.CreateAgentToken(r.Context(), token); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	slog.Info("audit",
		"event", "agent_token_created",
		"user_id", claims.UserID,
		"token_name", token.Name,
		"agent_type", token.AgentType,
		"scopes", token.Scopes,
		"repo_id", token.RepoID,
		"ip", s.clientIPResolver.auditIP(r),
		"user_agent", r.UserAgent(),
	)

	s.runAsync(r.Context(), "email security token created", []any{"user_id", claims.UserID, "token_id", token.ID}, func(taskCtx context.Context) error {
		s.emailNotifySecurityTokenCreated(taskCtx, claims.UserID, token.Name, token.AgentType, token.Scopes)
		return nil
	})

	resp := createAgentTokenResponse{
		ID:          token.ID,
		Name:        token.Name,
		Token:       plainToken,
		TokenPrefix: token.TokenPrefix,
		AgentType:   token.AgentType,
		Scopes:      token.Scopes,
		RepoID:      token.RepoID,
		ExpiresAt:   token.ExpiresAt,
		CreatedAt:   token.CreatedAt,
	}
	jsonResponse(w, http.StatusCreated, resp)
}

func (s *Server) handleListAgentTokens(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	tokens, err := s.db.ListAgentTokens(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, tokens)
}

func (s *Server) handleListRepoAgentTokens(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.authorizeRepoActionRequest(w, r, repoActionManageSettings)
	if !ok {
		return
	}
	tokens, err := s.db.ListAgentTokensForRepo(r.Context(), repo.ID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	jsonResponse(w, http.StatusOK, tokens)
}

func (s *Server) handleRevokeAgentToken(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	tokenID, ok := parsePathPositiveInt64(w, r, "id", "agent token id")
	if !ok {
		return
	}
	if err := s.db.RevokeAgentToken(r.Context(), claims.UserID, tokenID); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	slog.Info("audit",
		"event", "agent_token_revoked",
		"user_id", claims.UserID,
		"token_id", tokenID,
		"ip", s.clientIPResolver.auditIP(r),
		"user_agent", r.UserAgent(),
	)

	w.WriteHeader(http.StatusNoContent)
}

// agentTokenMiddleware checks for oat_ prefixed Bearer tokens and
// authenticates them against the database. If valid, it sets claims
// in the context so that downstream JWT middleware is skipped.
func (s *Server) agentTokenMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if header == "" {
			next.ServeHTTP(w, r)
			return
		}
		lower := strings.ToLower(header)
		if !strings.HasPrefix(lower, agentTokenAuthScheme) {
			next.ServeHTTP(w, r)
			return
		}
		tokenValue := strings.TrimSpace(header[len(agentTokenAuthScheme):])
		if !strings.HasPrefix(tokenValue, agentTokenPrefix) {
			// Not an agent token — let JWT middleware handle it.
			next.ServeHTTP(w, r)
			return
		}

		token, err := s.db.GetAgentTokenByHash(r.Context(), hashAgentToken(tokenValue))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				jsonError(w, "invalid agent token", http.StatusUnauthorized)
				return
			}
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}
		if token.RevokedAt != nil || (token.ExpiresAt != nil && time.Now().UTC().After(*token.ExpiresAt)) {
			jsonError(w, "invalid agent token", http.StatusUnauthorized)
			return
		}

		// Touch last-used in background with detached context.
		tokenID := token.ID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := s.db.TouchAgentTokenUsed(ctx, tokenID, time.Now().UTC()); err != nil {
				slog.Warn("agent-token: failed to touch last-used", "error", err, "token_id", tokenID)
			}
		}()

		// Look up the user to populate the username in claims.
		user, err := s.db.GetUserByID(r.Context(), token.UserID)
		if err != nil {
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}

		slog.Info("audit",
			"event", "agent_token_used",
			"user_id", token.UserID,
			"token_name", token.Name,
			"agent_type", token.AgentType,
			"ip", s.clientIPResolver.auditIP(r),
			"user_agent", r.UserAgent(),
		)

		claims := &auth.Claims{
			UserID:         token.UserID,
			Username:       user.Username,
			AgentTokenHash: token.TokenHash,
			AgentName:      token.Name,
			AgentType:      token.AgentType,
			AgentScopes:    token.Scopes,
			AgentRepoID:    token.RepoID,
		}
		ctx := auth.SetClaims(r.Context(), claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func generateAgentToken() (plain, tokenHash, prefix string, err error) {
	raw := make([]byte, 24)
	if _, err = rand.Read(raw); err != nil {
		return "", "", "", err
	}
	tokenValue := agentTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	return tokenValue, hashAgentToken(tokenValue), tokenValue[:12], nil
}

func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
