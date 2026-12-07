package api

import (
	"net/http"
	"strings"
)

func (s *Server) handleAuthCapabilities(w http.ResponseWriter, r *http.Request) {
	bootstrapEnabled := strings.TrimSpace(s.bootstrapSSHToken) != ""
	jsonResponse(w, http.StatusOK, map[string]any{
		"magic_link_enabled":         true,
		"ssh_auth_enabled":           true,
		"ssh_bootstrap_enabled":      bootstrapEnabled,
		"ssh_bootstrap_mint_enabled": bootstrapEnabled,
		"git_ssh_enabled":            s.gitSSHEnabled,
		"git_ssh_host":               s.gitSSHAdvertisedHost,
		"git_ssh_port":               s.gitSSHAdvertisedPort,
		"git_ssh_user":               s.gitSSHUser,
		"passkey_enabled":            s.passkey != nil,
		"oauth_providers":            s.listOAuthProviderInfos(),
		"organizations_enabled":      s.enableOrganizations,
		"require_verified_email":     s.requireVerifiedEmail,
		"require_passkey_enrollment": s.requirePasskeyEnrollment,
	})
}
