package api_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/api"
	"github.com/odvcencio/orchard/internal/models"
)

func TestPolarWebhookMapsPlansAndPreservesOverlappingGrants(t *testing.T) {
	const (
		secret        = "polar-plan-test-secret"
		proExpiry     = "2097-01-01T00:00:00Z"
		teamExpiry    = "2096-01-01T00:00:00Z"
		privateExpiry = "2098-01-01T00:00:00Z"
	)
	t.Setenv("ORCHARD_POLAR_PRODUCT_IDS", "prod_private")
	t.Setenv("ORCHARD_POLAR_PRO_PRODUCT_IDS", " PRO_PLAN ")
	t.Setenv("ORCHARD_POLAR_TEAM_PRODUCT_IDS", "TEAM_PLAN")
	t.Setenv("ORCHARD_ENFORCE_PRO_ENTITLEMENTS", "true")
	server, db := setupTestServerWithOptions(t, api.ServerOptions{PolarWebhookSecret: secret})
	token := billingUserToken(t, server)
	customer := map[string]any{"email": "alice@example.com", "id": "customer_123"}
	product := func(id, plan, expires string) map[string]any {
		return map[string]any{"id": id, "product_id": plan, "current_period_end": expires}
	}
	legacy := product("sub_private", "prod_private", privateExpiry)
	pro := product("sub_pro", "pro_plan", proExpiry)
	team := product("sub_team", "team_plan", teamExpiry)
	snapshot := func(subscriptions ...any) {
		t.Helper()
		sendPolarWebhook(t, server, secret, map[string]any{
			"type": "customer.state_changed",
			"data": map[string]any{"customer": customer, "active_subscriptions": subscriptions},
		}, http.StatusOK)
	}
	delta := func(event string, subscription map[string]any, status int) {
		t.Helper()
		sendPolarWebhook(t, server, secret, map[string]any{
			"type": event,
			"data": map[string]any{"customer": customer, "subscription": subscription},
		}, status)
	}
	assertStatus := func(plan, expires string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/user/subscription", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		server.ServeHTTP(res, req)
		var status struct {
			Plan            string          `json:"plan"`
			EnforcePro      bool            `json:"enforce_pro"`
			Features        map[string]bool `json:"features"`
			HasPrivateRepos bool            `json:"has_private_repos"`
			Active          bool            `json:"active"`
			Feature         string          `json:"feature"`
			Source          string          `json:"source"`
			ExpiresAt       string          `json:"expires_at"`
		}
		if err := json.NewDecoder(res.Body).Decode(&status); err != nil {
			t.Fatal(err)
		}
		private := expires != ""
		if res.Code != http.StatusOK || status.Plan != plan || !status.EnforcePro ||
			status.HasPrivateRepos != private || status.Active != private || status.ExpiresAt != expires ||
			status.Features[models.EntitlementFeaturePrivateRepos] != private ||
			status.Features[models.EntitlementFeatureProBundle] != (plan != "free") ||
			status.Features[models.EntitlementFeatureTeamBundle] != (plan == "team") {
			t.Fatalf("status = %d, %+v, want %s plan expiring %q", res.Code, status, plan, expires)
		}
		if private && (status.Feature != models.EntitlementFeaturePrivateRepos || status.Source != "polar") {
			t.Fatalf("legacy private entitlement fields = %+v", status)
		}
		if !private && (status.Feature != "" || status.Source != "") {
			t.Fatalf("inactive legacy fields = %+v", status)
		}
	}

	delta("subscription.active", product("sub_unknown", "unrelated", privateExpiry), http.StatusAccepted)
	assertStatus("free", "")
	delta("subscription.active", legacy, http.StatusOK)
	assertStatus("free", privateExpiry)
	delta("subscription.active", pro, http.StatusOK)
	assertStatus("pro", privateExpiry)
	snapshot(legacy, pro, team)
	assertStatus("team", privateExpiry)

	user, err := db.GetUserByEmail(t.Context(), "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.GetUserEntitlements(t.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantExpiry := map[string]string{
		models.EntitlementFeaturePrivateRepos: privateExpiry,
		models.EntitlementFeatureProBundle:    proExpiry,
		models.EntitlementFeatureTeamBundle:   teamExpiry,
	}
	if len(rows) != len(wantExpiry) {
		t.Fatalf("got %d entitlements, want %d", len(rows), len(wantExpiry))
	}
	for _, row := range rows {
		if !row.Active || row.ExpiresAt == nil || row.ExpiresAt.Format(time.RFC3339) != wantExpiry[row.Feature] {
			t.Fatalf("unexpected entitlement: %+v", row)
		}
	}

	delta("subscription.revoked", team, http.StatusOK)
	delta("subscription.revoked", team, http.StatusOK)
	assertStatus("pro", privateExpiry)
	delta("subscription.revoked", pro, http.StatusOK)
	assertStatus("free", privateExpiry)
	snapshot()
	assertStatus("free", "")
	delta("subscription.active", team, http.StatusOK)
	assertStatus("team", teamExpiry)
	delta("subscription.updated", product("sub_team", "pro_plan", proExpiry), http.StatusOK)
	assertStatus("pro", proExpiry)
}

func TestPolarWebhookGrantsAndRevokesPrivateRepoEntitlement(t *testing.T) {
	const secret = "polar-test-secret-123"
	server, _ := setupTestServerWithOptions(t, api.ServerOptions{

		RequirePrivatePlan: true,
		PolarWebhookSecret: secret,
		PolarProductIDs:    []string{"prod_private"},
	})
	token := billingUserToken(t, server)

	if code := createRepoExpectStatus(t, server, token, "private-before", true); code != http.StatusForbidden {
		t.Fatalf("create private repo before entitlement status = %d, want %d", code, http.StatusForbidden)
	}

	activePayload := map[string]any{
		"type": "customer.state_changed",
		"data": map[string]any{
			"customer": map[string]any{
				"email": "alice@example.com",
			},
			"active_subscriptions": []any{
				map[string]any{
					"status":             "active",
					"product_id":         "prod_private",
					"current_period_end": "2030-01-01T00:00:00Z",
				},
			},
		},
	}
	sendPolarWebhook(t, server, secret, activePayload, http.StatusOK)

	if code := createRepoExpectStatus(t, server, token, "private-after-grant", true); code != http.StatusCreated {
		t.Fatalf("create private repo after entitlement status = %d, want %d", code, http.StatusCreated)
	}

	inactivePayload := map[string]any{
		"type": "customer.state_changed",
		"data": map[string]any{
			"customer": map[string]any{
				"email": "alice@example.com",
			},
			"active_subscriptions": []any{},
		},
	}
	sendPolarWebhook(t, server, secret, inactivePayload, http.StatusOK)

	if code := createRepoExpectStatus(t, server, token, "private-after-revoke", true); code != http.StatusForbidden {
		t.Fatalf("create private repo after entitlement revoke status = %d, want %d", code, http.StatusForbidden)
	}
}

func TestPolarWebhookRejectsInvalidSignature(t *testing.T) {
	const secret = "polar-test-secret-456"
	server, _ := setupTestServerWithOptions(t, api.ServerOptions{

		RequirePrivatePlan: true,
		PolarWebhookSecret: secret,
	})
	payload := map[string]any{
		"type": "customer.state_changed",
		"data": map[string]any{
			"customer": map[string]any{
				"email": "alice@example.com",
			},
			"active_subscriptions": []any{},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/billing/polar/webhook", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", "evt_invalid")
	req.Header.Set("webhook-timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set("webhook-signature", "v1,invalid")

	resp := httptest.NewRecorder()
	server.ServeHTTP(resp, req)
	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("invalid signature webhook status = %d, want %d", resp.Code, http.StatusUnauthorized)
	}
}

func billingUserToken(t *testing.T, server http.Handler) string {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/auth/register",
		strings.NewReader(`{"username":"alice","email":"alice@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.ServeHTTP(resp, req)
	if resp.Code != http.StatusCreated {
		t.Fatalf("register status = %d, want %d: %s", resp.Code, http.StatusCreated, resp.Body)
	}
	var registration struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&registration); err != nil || registration.Token == "" {
		t.Fatalf("register did not return a token: %v", err)
	}
	return registration.Token
}

func createRepoExpectStatus(t *testing.T, server http.Handler, token, name string, isPrivate bool) int {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"name":    name,
		"private": isPrivate,
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/repos", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	server.ServeHTTP(resp, req)
	return resp.Code
}

func sendPolarWebhook(t *testing.T, server http.Handler, secret string, payload map[string]any, wantStatus int) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	msgID := "evt_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	ts := time.Now().UTC()
	signature := signPolarWebhookTestPayload(t, secret, msgID, ts, body)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/billing/polar/webhook", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(ts.Unix(), 10))
	req.Header.Set("webhook-signature", signature)

	resp := httptest.NewRecorder()
	server.ServeHTTP(resp, req)
	if resp.Code != wantStatus {
		t.Fatalf("webhook status = %d, want %d: %s", resp.Code, wantStatus, resp.Body)
	}
}

func signPolarWebhookTestPayload(t *testing.T, secret, msgID string, ts time.Time, body []byte) string {
	t.Helper()
	key := []byte(strings.TrimSpace(secret))
	if strings.HasPrefix(secret, "whsec_") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(secret), "whsec_"))
		if err != nil {
			t.Fatalf("decode webhook secret: %v", err)
		}
		key = decoded
	}
	canonical := fmt.Sprintf("%s.%d.%s", msgID, ts.Unix(), body)
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(canonical))
	sig := make([]byte, base64.StdEncoding.EncodedLen(h.Size()))
	base64.StdEncoding.Encode(sig, h.Sum(nil))
	return "v1," + string(sig)
}
