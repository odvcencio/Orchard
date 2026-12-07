package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientIPResolverTrustsLoopbackByDefault(t *testing.T) {
	resolver := newClientIPResolver(nil)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "127.0.0.1:4000"
	// Spoofed leftmost IP followed by the real client IP appended by the trusted proxy.
	req.Header.Set("X-Forwarded-For", "203.0.113.7, 198.51.100.4")

	if got := resolver.clientIPFromRequest(req); got != "198.51.100.4" {
		t.Fatalf("clientIPFromRequest() = %q, want rightmost untrusted IP %q", got, "198.51.100.4")
	}
}

func TestClientIPResolverIgnoresForwardedHeaderFromUntrustedProxy(t *testing.T) {
	resolver := newClientIPResolver(nil)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "198.51.100.10:4000"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")

	if got := resolver.clientIPFromRequest(req); got != "198.51.100.10" {
		t.Fatalf("clientIPFromRequest() = %q, want %q", got, "198.51.100.10")
	}
}

func TestClientIPResolverTrustsConfiguredProxyCIDR(t *testing.T) {
	resolver := newClientIPResolver([]string{"198.51.100.0/24"})

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "198.51.100.10:4000"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")

	if got := resolver.clientIPFromRequest(req); got != "203.0.113.7" {
		t.Fatalf("clientIPFromRequest() = %q, want %q", got, "203.0.113.7")
	}
}

func TestAdminRouteAccessRespectsForwardedHeadersFromTrustedProxy(t *testing.T) {
	resolver := newClientIPResolver([]string{"10.4.5.0/24"})
	access := newAdminRouteAccess([]string{"203.0.113.0/24"}, resolver)

	// Trusted proxy forwards an allowlisted IP — should be allowed.
	req := httptest.NewRequest(http.MethodGet, "/admin/health", nil)
	req.RemoteAddr = "10.4.5.6:4000"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")
	if !access.allows(req) {
		t.Fatal("allows() = false, want true when trusted proxy forwards allowlisted IP")
	}

	// Untrusted proxy forwards an allowlisted IP — should be denied (uses RemoteAddr).
	req2 := httptest.NewRequest(http.MethodGet, "/admin/health", nil)
	req2.RemoteAddr = "192.0.2.1:4000"
	req2.Header.Set("X-Forwarded-For", "203.0.113.7")
	if access.allows(req2) {
		t.Fatal("allows() = true, want false when untrusted proxy forwards allowlisted IP")
	}

	// Direct connection from allowlisted IP — should be allowed.
	req3 := httptest.NewRequest(http.MethodGet, "/admin/health", nil)
	req3.RemoteAddr = "203.0.113.8:4000"
	if !access.allows(req3) {
		t.Fatal("allows() = false, want true for allowlisted RemoteAddr")
	}
}
