package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

type registerRequest struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

type tokenResponse struct {
	Token string       `json:"token"`
	User  *models.User `json:"user"`
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Username == "" || req.Email == "" {
		jsonError(w, "username and email are required", http.StatusBadRequest)
		return
	}

	// All accounts are passwordless — store an unusable hash
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	hash, err := s.authSvc.HashPassword(string(random))
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	user := &models.User{
		Username:     req.Username,
		Email:        req.Email,
		PasswordHash: hash,
	}
	if err := s.db.CreateUser(r.Context(), user); err != nil {
		jsonError(w, "username or email already taken", http.StatusConflict)
		return
	}

	slog.Info("audit",
		"event", "auth_register",
		"username", user.Username,
		"email", user.Email,
		"email_verified", !s.requireVerifiedEmail,
		"ip", s.clientIPResolver.auditIP(r),
		"user_agent", r.UserAgent(),
	)

	if s.requireVerifiedEmail {
		magicToken, expiresAt, err := s.issueMagicLinkToken(r.Context(), user)
		if err != nil {
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}

		resp := map[string]any{
			"user":                        user,
			"requires_email_verification": true,
			"requires_passkey_enrollment": s.requirePasskeyEnrollment,
			"magic_expires_at":            expiresAt,
		}

		if s.emailSvc.Enabled() {
			loginURL := fmt.Sprintf("%s/login?token=%s", s.baseURL, magicToken)
			if err := s.emailSvc.MagicLink(r.Context(), user.Email, loginURL); err != nil {
				slog.Error("send signup magic link email", "error", err, "email", user.Email)
				// Email failed — expose token so the user can still complete verification.
				resp["magic_link_sent"] = false
				resp["magic_token"] = magicToken
			} else {
				resp["magic_link_sent"] = true
			}
		} else {
			// No email transport: expose token for dev/test environments.
			resp["magic_link_sent"] = false
			resp["magic_token"] = magicToken
		}

		jsonResponse(w, http.StatusCreated, resp)
		return
	}

	token, err := s.issueUserSessionToken(r.Context(), user)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Send welcome email (non-blocking).
	if s.emailSvc.Enabled() {
		s.runAsync(r.Context(), "email welcome", []any{"user_id", user.ID}, func(taskCtx context.Context) error {
			return s.emailSvc.Welcome(taskCtx, user.Email, user.Username)
		})
	}

	setSessionCookie(w, token, int(userSessionTTL.Seconds()))
	jsonResponse(w, http.StatusCreated, tokenResponse{Token: token, User: user})
}

func (s *Server) handleRefreshToken(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	user, err := s.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "user not found", http.StatusNotFound)
		return
	}
	token, err := s.refreshUserSessionToken(r.Context(), user, claims.SessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, "session expired", http.StatusUnauthorized)
			return
		}
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}
	slog.Info("audit",
		"event", "auth_refresh",
		"user_id", user.ID,
		"username", user.Username,
		"ip", s.clientIPResolver.auditIP(r),
		"user_agent", r.UserAgent(),
	)

	setSessionCookie(w, token, int(userSessionTTL.Seconds()))
	jsonResponse(w, http.StatusOK, tokenResponse{Token: token, User: user})
}

func (s *Server) handleGetCurrentUser(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	user, err := s.db.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "user not found", http.StatusNotFound)
		return
	}
	jsonResponse(w, http.StatusOK, user)
}
