package api

import (
	"net/http"
	"net/textproto"
	"regexp"
	"strings"

	"github.com/odvcencio/orchard/internal/database"
)

const defaultTenantHeader = "X-Orchard-Tenant-ID"

var validTenantIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func isValidTenantID(tenantID string) bool {
	return validTenantIDPattern.MatchString(tenantID)
}

type tenantContextOptions struct {
	enabled         bool
	headerName      string
	defaultTenantID string
}

func newTenantContextOptions(enabled bool, headerName, defaultTenantID string) tenantContextOptions {
	name := strings.TrimSpace(headerName)
	if name == "" {
		name = defaultTenantHeader
	}
	return tenantContextOptions{
		enabled:         enabled,
		headerName:      textproto.CanonicalMIMEHeaderKey(name),
		defaultTenantID: strings.TrimSpace(defaultTenantID),
	}
}

func tenantContextMiddleware(opts tenantContextOptions, ipResolver clientIPResolver, next http.Handler) http.Handler {
	if !opts.enabled {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := opts.defaultTenantID
		if ipResolver.trustXForwardedFor(r) {
			if headerTenantID := firstHeaderToken(r.Header.Values(opts.headerName)); headerTenantID != "" {
				if !isValidTenantID(headerTenantID) {
					jsonError(w, "invalid tenant identifier", http.StatusBadRequest)
					return
				}
				tenantID = headerTenantID
			}
		}

		if tenantID == "" {
			next.ServeHTTP(w, r)
			return
		}
		if !isValidTenantID(tenantID) {
			jsonError(w, "invalid tenant identifier", http.StatusBadRequest)
			return
		}

		next.ServeHTTP(w, r.WithContext(database.WithTenantID(r.Context(), tenantID)))
	})
}

func firstHeaderToken(values []string) string {
	for _, value := range values {
		for _, token := range strings.Split(value, ",") {
			if token = strings.TrimSpace(token); token != "" {
				return token
			}
		}
	}
	return ""
}
