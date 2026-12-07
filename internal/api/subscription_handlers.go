package api

import (
	"net/http"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/config"
	"github.com/odvcencio/orchard/internal/models"
)

type subscriptionStatusResponse struct {
	HasPrivateRepos bool                `json:"has_private_repos"`
	Active          bool                `json:"active"`
	Feature         string              `json:"feature,omitempty"`
	Source          string              `json:"source,omitempty"`
	ExpiresAt       *string             `json:"expires_at,omitempty"`
	Plan            string              `json:"plan"`
	Features        map[string]bool     `json:"features"`
	EnforcePro      bool                `json:"enforce_pro"`
	Quotas          map[string]proQuota `json:"quotas"`
}

func (s *Server) handleGetSubscription(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	entitlements, err := s.db.GetUserEntitlements(r.Context(), claims.UserID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return
	}

	now := time.Now().UTC()
	cfg := config.BillingFromEnv()
	access := activeProAccess(entitlements, now)
	if cfg.EnforceProEntitlements && access.plan() == billingPlanFree {
		user, err := s.db.GetUserByID(r.Context(), claims.UserID)
		if err != nil {
			jsonError(w, "internal error", http.StatusInternalServerError)
			return
		}
		access.admin = user.IsAdmin
	}
	resp := subscriptionStatusResponse{
		Plan:       access.plan(),
		Features:   access.features(cfg),
		EnforcePro: cfg.EnforceProEntitlements,
		Quotas:     s.proQuotas(cfg, access, claims.UserID, now),
	}
	for _, e := range entitlements {
		if e.Feature == models.EntitlementFeaturePrivateRepos && e.Active {
			if e.ExpiresAt != nil && e.ExpiresAt.Before(now) {
				continue
			}
			resp.HasPrivateRepos = true
			resp.Features[models.EntitlementFeaturePrivateRepos] = true
			resp.Active = true
			resp.Feature = e.Feature
			resp.Source = e.Source
			if e.ExpiresAt != nil {
				formatted := e.ExpiresAt.Format(time.RFC3339)
				resp.ExpiresAt = &formatted
			}
			break
		}
	}

	jsonResponse(w, http.StatusOK, resp)
}
