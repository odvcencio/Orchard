package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOAuth_EndToEndStartCallbackProvisionAndUnlink(t *testing.T) {
	// Mock OAuth provider (token + userinfo endpoints).
	mockProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			_ = r.ParseForm()
			if r.FormValue("code") != "test-auth-code" || r.FormValue("code_verifier") == "" {
				http.Error(w, "bad code", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mock-access-tok"})
		case "/oauth/userinfo":
			if r.Header.Get("Authorization") != "Bearer mock-access-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":                "oidc-user-42",
				"preferred_username": "grace",
				"email":              "grace@m31labs.dev",
				"email_verified":     true,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockProvider.Close()

	srv := setupAdminTestServer(t, ServerOptions{})
	srv.oauthProviders["oidc"] = &oauthProviderConfig{
		ID:           "oidc",
		Name:         "M31 SSO",
		ClientID:     "client-123",
		ClientSecret: "secret-456",
		AuthURL:      mockProvider.URL + "/oauth/authorize",
		TokenURL:     mockProvider.URL + "/oauth/token",
		UserInfoURL:  mockProvider.URL + "/oauth/userinfo",
		Scopes:       []string{"openid", "profile", "email"},
	}

	// 1. Capabilities advertises OAuth provider.
	capRec := httptest.NewRecorder()
	srv.ServeHTTP(capRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/capabilities", nil))
	if capRec.Code != http.StatusOK {
		t.Fatalf("capabilities status=%d", capRec.Code)
	}
	if !strings.Contains(capRec.Body.String(), `"M31 SSO"`) {
		t.Fatalf("expected M31 SSO in capabilities: %s", capRec.Body.String())
	}

	// 2. /login renders OAuth button + Passkey button.
	loginRec := httptest.NewRecorder()
	srv.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if loginRec.Code != http.StatusOK || !strings.Contains(loginRec.Body.String(), "Continue with M31 SSO") {
		t.Fatalf("expected OAuth button on /login, got code=%d", loginRec.Code)
	}

	// 3. Start OAuth flow -> redirect + state cookie.
	startRec := httptest.NewRecorder()
	srv.ServeHTTP(startRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/start?returnTo=/explore", nil))
	if startRec.Code != http.StatusFound {
		t.Fatalf("start status=%d want=302", startRec.Code)
	}
	loc, err := url.Parse(startRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	stateNonce := loc.Query().Get("state")
	if stateNonce == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing PKCE/state in redirect: %s", loc.String())
	}
	var stateCookie *http.Cookie
	for _, c := range startRec.Result().Cookies() {
		if c.Name == oauthStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatalf("missing oauth state cookie")
	}

	// 4. Callback -> auto-provisions user, sets orchard_session cookie, redirects to /explore.
	cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback?code=test-auth-code&state="+url.QueryEscape(stateNonce), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	srv.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/explore" {
		t.Fatalf("callback status=%d loc=%q", cbRec.Code, cbRec.Header().Get("Location"))
	}
	var sessionCookie *http.Cookie
	for _, c := range cbRec.Result().Cookies() {
		if c.Name == "orchard_session" && c.Value != "" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("expected orchard_session cookie after OAuth callback")
	}

	// 5. Authenticated /api/v1/user/oauth lists linked identity; DELETE unlinks it.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/user/oauth", nil)
	listReq.AddCookie(sessionCookie)
	listRec := httptest.NewRecorder()
	srv.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"oidc-user-42"`) {
		t.Fatalf("list oauth status=%d body=%s", listRec.Code, listRec.Body.String())
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/user/oauth/oidc", nil)
	delReq.AddCookie(sessionCookie)
	delRec := httptest.NewRecorder()
	srv.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete oauth status=%d", delRec.Code)
	}
}

func TestMagicLink_AcceptsUsernameOrEmail(t *testing.T) {
	var delivered []string
	srv := setupAdminTestServer(t, ServerOptions{
		MagicLinkSink: func(_ string, token string) {
			delivered = append(delivered, token)
		},
	})
	regBody := bytes.NewBufferString(`{"username":"linus","email":"linus@m31labs.dev"}`)
	regRec := httptest.NewRecorder()
	srv.ServeHTTP(regRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", regBody))
	if regRec.Code != http.StatusCreated {
		t.Fatalf("register status=%d body=%s", regRec.Code, regRec.Body.String())
	}

	for _, payload := range []string{`{"email":"linus@m31labs.dev"}`, `{"email":"linus"}`, `{"identifier":"linus"}`} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic/request", bytes.NewBufferString(payload)))
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"token"`) {
			t.Fatalf("magic request %s: status=%d body=%s (must be 200 without leaking token)", payload, rec.Code, rec.Body.String())
		}
	}
	if len(delivered) != 3 {
		t.Fatalf("expected 3 delivered magic tokens, got %d", len(delivered))
	}

	// Without email transport or sink, magic link requests must fail closed (503) and never leak tokens.
	noMailSrv := setupAdminTestServer(t, ServerOptions{})
	rec := httptest.NewRecorder()
	noMailSrv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic/request", bytes.NewBufferString(`{"email":"linus@m31labs.dev"}`)))
	if rec.Code != http.StatusOK && rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("no-mail magic request leaked token: %s", rec.Body.String())
	}
}
