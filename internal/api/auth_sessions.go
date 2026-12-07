package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/models"
)

const userSessionTTL = 30 * 24 * time.Hour

// setSessionCookie sets an httpOnly cookie carrying the JWT session token.
// Browser clients use this automatically; CLI/agent clients continue using
// the Authorization header.
func setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     "orchard_session",
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// clearSessionCookie removes the session cookie from the browser.
func clearSessionCookie(w http.ResponseWriter) {
	setSessionCookie(w, "", -1)
}

func (s *Server) issueUserSessionToken(ctx context.Context, user *models.User) (string, error) {
	now := time.Now().UTC()
	sessionID, err := randomToken(24)
	if err != nil {
		return "", err
	}
	// Store only the SHA-256 hash of the session ID in the database so that
	// a DB compromise does not expose usable session tokens.
	sessionIDHash := sha256Hex(sessionID)
	session := &models.UserSession{
		ID:         sessionIDHash,
		UserID:     user.ID,
		ExpiresAt:  now.Add(userSessionTTL),
		LastUsedAt: &now,
	}
	if err := s.db.CreateUserSession(ctx, session); err != nil {
		return "", err
	}
	// The plain session ID goes into the JWT; validation will re-hash it.
	return s.authSvc.GenerateSessionToken(user.ID, user.Username, sessionID)
}

func (s *Server) refreshUserSessionToken(ctx context.Context, user *models.User, sessionID string) (string, error) {
	now := time.Now().UTC()
	// sessionID from JWT claims is the plain token; hash it for the DB lookup.
	sessionIDHash := sha256Hex(sessionID)
	if err := s.db.TouchUserSession(ctx, sessionIDHash, now, now.Add(userSessionTTL)); err != nil {
		return "", err
	}
	// Return the plain session ID in the new JWT.
	return s.authSvc.GenerateSessionToken(user.ID, user.Username, sessionID)
}

func (s *Server) validateUserSessionClaims(ctx context.Context, claims *auth.Claims) (int, string) {
	if claims == nil || claims.IsAgent() {
		return http.StatusOK, ""
	}
	if claims.SessionID == "" {
		return http.StatusUnauthorized, "invalid token"
	}
	sessionIDHash := sha256Hex(claims.SessionID)
	session, err := s.db.GetUserSession(ctx, sessionIDHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return http.StatusUnauthorized, "session revoked"
		}
		return http.StatusInternalServerError, "internal error"
	}
	if session.UserID != claims.UserID || session.RevokedAt != nil || !session.ExpiresAt.After(time.Now().UTC()) {
		return http.StatusUnauthorized, "session expired"
	}
	return http.StatusOK, ""
}

func (s *Server) sessionAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if status, msg := s.validateUserSessionClaims(r.Context(), claims); status != http.StatusOK {
			http.Error(w, `{"error":"`+msg+`"}`, status)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.IsAgent() || claims.SessionID == "" {
		jsonError(w, "authentication required", http.StatusUnauthorized)
		return
	}
	// Hash the plain session ID from JWT claims to match the stored hash.
	sessionIDHash := sha256Hex(claims.SessionID)
	if err := s.db.RevokeUserSession(r.Context(), sessionIDHash, claims.UserID, time.Now().UTC()); err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	slog.Info("audit",
		"event", "auth_logout",
		"user_id", claims.UserID,
		"username", claims.Username,
		"session_id", claims.SessionID,
		"ip", s.clientIPResolver.auditIP(r),
		"user_agent", r.UserAgent(),
	)

	clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}
