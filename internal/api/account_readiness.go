package api

import (
	"net/http"
	"strings"
)

func (s *Server) ensureAccountOnboarding(w http.ResponseWriter, r *http.Request, userID int64) bool {
	ready, reasons, err := s.accountOnboardingStatus(r.Context(), userID)
	if err != nil {
		jsonError(w, "internal error", http.StatusInternalServerError)
		return false
	}
	if ready {
		return true
	}
	jsonResponse(w, http.StatusForbidden, map[string]any{
		"error":   "account onboarding incomplete",
		"reasons": reasons,
	})
	return false
}

func formatOnboardingReasons(reasons []string) string {
	if len(reasons) == 0 {
		return "account onboarding incomplete"
	}
	return "account onboarding incomplete: " + strings.Join(reasons, ", ")
}
