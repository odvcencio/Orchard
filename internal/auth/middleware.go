package auth

import (
	"context"
	"net/http"
	"strings"
)

type contextKey string

const claimsKey contextKey = "claims"

// Middleware extracts and validates JWT from the Authorization header or
// the orchard_session httpOnly cookie. Explicit bearer tokens are treated as
// authoritative credentials and rejected on validation failure; ambient
// browser cookies fall back to anonymous access so public pages can still load.
// If claims are already present (e.g., set by agent token middleware), JWT
// validation is skipped.
func Middleware(authSvc *Service) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// If claims already set (e.g., by agent token middleware), skip JWT.
			if GetClaims(r.Context()) != nil {
				next.ServeHTTP(w, r)
				return
			}

			var (
				tokenStr       string
				fromAuthHeader bool
			)

			// 1. Try Authorization header first (API clients, agents, CLI).
			if header := r.Header.Get("Authorization"); header != "" {
				if t, ok := strings.CutPrefix(header, "Bearer "); ok {
					tokenStr = t
					fromAuthHeader = true
				}
			}

			// 2. Fall back to httpOnly session cookie (browser sessions).
			if tokenStr == "" {
				if cookie, err := r.Cookie("orchard_session"); err == nil && cookie.Value != "" {
					tokenStr = cookie.Value
				}
			}

			if tokenStr == "" {
				next.ServeHTTP(w, r)
				return
			}

			claims, err := authSvc.ValidateToken(tokenStr)
			if err != nil {
				if fromAuthHeader {
					http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
					return
				}
				// Invalid/expired session cookies should not block public
				// routes; treat the request as anonymous instead.
				next.ServeHTTP(w, r)
				return
			}
			ctx := context.WithValue(r.Context(), claimsKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// SetClaims stores claims in a context. Used by agent token middleware
// to set claims before JWT validation runs.
func SetClaims(ctx context.Context, claims *Claims) context.Context {
	return context.WithValue(ctx, claimsKey, claims)
}

// GetClaims retrieves the JWT claims from a request context. Returns nil if unauthenticated.
func GetClaims(ctx context.Context) *Claims {
	c, _ := ctx.Value(claimsKey).(*Claims)
	return c
}

// RequireAuth is middleware that rejects unauthenticated requests.
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if GetClaims(r.Context()) == nil {
			http.Error(w, `{"error":"authentication required"}`, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
