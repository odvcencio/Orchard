package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestAuditPass2Batch3_PrivateForksHiddenAndSelfHostedReleasesEnabled(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{HostedMode: false})
	ctx := context.Background()

	// Register alice (owner) and bob (forker).
	for _, u := range []struct{ name, email string }{
		{"alice", "alice@example.com"},
		{"bob", "bob@example.com"},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register",
			bytes.NewBufferString(`{"username":"`+u.name+`","email":"`+u.email+`","password":"Password123!"}`)))
		if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
			t.Fatalf("register %s: status=%d body=%s", u.name, rec.Code, rec.Body.String())
		}
	}
	alice, _ := srv.db.GetUserByUsername(ctx, "alice")
	bob, _ := srv.db.GetUserByUsername(ctx, "bob")

	pubRepo, err := srv.repoSvc.Create(ctx, alice.ID, "pubrepo", "public", false)
	if err != nil {
		t.Fatal(err)
	}

	// Self-hosted mode must unlock releases by default when no allowlist is configured.
	if !srv.repoReleasesEnabled(pubRepo) {
		t.Fatal("expected releases to be enabled by default in self-hosted mode")
	}

	// Bob forks pubrepo and flips his fork to private.
	fork, err := srv.repoSvc.Fork(ctx, pubRepo.ID, bob.ID, "secret-fork")
	if err != nil {
		t.Fatal(err)
	}
	fork.IsPrivate = true
	if err := srv.repoSvc.Update(ctx, fork); err != nil {
		t.Fatal(err)
	}

	// Anonymous listing of pubrepo's forks MUST NOT include bob's private fork!
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/repos/alice/pubrepo/forks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list forks status=%d body=%s", rec.Code, rec.Body.String())
	}
	var forks []models.Repository
	if err := json.Unmarshal(rec.Body.Bytes(), &forks); err != nil {
		t.Fatal(err)
	}
	if len(forks) != 0 {
		t.Fatalf("expected private fork to be filtered out from anonymous listing, got %+v", forks)
	}

	// Outbound restricted HTTP client must NOT use HTTP_PROXY when allowPrivate=false.
	client := service.NewOutboundHTTPClient(5*time.Second, false)
	tr, ok := client.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("expected Proxy == nil on restricted outbound client")
	}

	// Route-aware body limits: release upload allows >2MiB, normal API stays at 2MiB.
	if got := apiRouteBodyLimit("/api/v1/repos/alice/pubrepo/releases/v1.0.0/assets"); got != 512<<20 {
		t.Fatalf("release asset body limit = %d, want 512MiB", got)
	}
	if got := apiRouteBodyLimit("/api/v1/repos"); got != maxAPIBodyBytes {
		t.Fatalf("default api body limit = %d, want %d", got, maxAPIBodyBytes)
	}
}
