package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestAuditPass2_OAuthLinkRejectsAgentTokenAndRequiresLiveHumanSession(t *testing.T) {
	mockProvider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok"})
		case "/oauth/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":                "attacker-sub",
				"preferred_username": "attacker",
				"email":              "attacker@example.com",
				"email_verified":     true,
			})
		}
	}))
	defer mockProvider.Close()

	srv := setupAdminTestServer(t, ServerOptions{})
	srv.oauthProviders["oidc"] = &oauthProviderConfig{
		ID:           "oidc",
		Name:         "TestSSO",
		ClientID:     "cid",
		ClientSecret: "csec",
		AuthURL:      mockProvider.URL + "/oauth/authorize",
		TokenURL:     mockProvider.URL + "/oauth/token",
		UserInfoURL:  mockProvider.URL + "/oauth/userinfo",
		Scopes:       []string{"openid", "email"},
	}

	// Register human user.
	regRec := httptest.NewRecorder()
	srv.ServeHTTP(regRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewBufferString(`{"username":"victim","email":"victim@example.com","password":"Password123!"}`)))
	if regRec.Code != http.StatusCreated && regRec.Code != http.StatusOK {
		t.Fatalf("register status=%d body=%s", regRec.Code, regRec.Body.String())
	}
	var regResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)

	// Mint an agent token under victim's account.
	agentRec := httptest.NewRecorder()
	agentReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/agent-tokens", bytes.NewBufferString(`{"name":"bot","agent_type":"custom","scopes":"read"}`))
	agentReq.Header.Set("Authorization", "Bearer "+regResp.Token)
	srv.ServeHTTP(agentRec, agentReq)
	if agentRec.Code != http.StatusCreated && agentRec.Code != http.StatusOK {
		t.Fatalf("create agent token status=%d body=%s", agentRec.Code, agentRec.Body.String())
	}
	var agentResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(agentRec.Body.Bytes(), &agentResp)
	if agentResp.Token == "" {
		t.Fatalf("empty agent token: %s", agentRec.Body.String())
	}

	// Agent token MUST be rejected with 403 when attempting OAuth mode=link.
	startReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/start?mode=link", nil)
	startReq.Header.Set("Authorization", "Bearer "+agentResp.Token)
	startRec := httptest.NewRecorder()
	srv.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent token OAuth mode=link, got %d body=%s", startRec.Code, startRec.Body.String())
	}

	// Human session initiates link, then callback WITHOUT human session MUST fail.
	var sessionCookie *http.Cookie
	for _, c := range regRec.Result().Cookies() {
		if c.Name == "orchard_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("missing orchard_session cookie on register")
	}
	humanStartReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/start?mode=link", nil)
	humanStartReq.AddCookie(sessionCookie)
	humanStartRec := httptest.NewRecorder()
	srv.ServeHTTP(humanStartRec, humanStartReq)
	if humanStartRec.Code != http.StatusFound {
		t.Fatalf("human link start status=%d", humanStartRec.Code)
	}
	loc, _ := url.Parse(humanStartRec.Header().Get("Location"))
	stateNonce := loc.Query().Get("state")
	var stateCookie *http.Cookie
	for _, c := range humanStartRec.Result().Cookies() {
		if c.Name == oauthStateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil || stateNonce == "" {
		t.Fatal("missing state cookie or nonce")
	}

	// Replay callback without session cookie -> MUST redirect with oauth_error and NOT link identity!
	cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback?code=c&state="+url.QueryEscape(stateNonce), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	srv.ServeHTTP(cbRec, cbReq)
	if !strings.Contains(cbRec.Header().Get("Location"), "oauth_error=") {
		t.Fatalf("expected oauth_error when session missing on link callback, got %q", cbRec.Header().Get("Location"))
	}
	if ident, err := srv.db.GetOAuthIdentity(context.Background(), "oidc", "attacker-sub"); err == nil && ident != nil {
		t.Fatalf("OAuth identity was linked without active human session: %+v", ident)
	}
}

func TestAuditPass2_CSRFBlocksCrossOriginCookieMutations(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{})
	regRec := httptest.NewRecorder()
	srv.ServeHTTP(regRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewBufferString(`{"username":"csrfuser","email":"csrf@example.com","password":"Password123!"}`)))
	var sessionCookie *http.Cookie
	for _, c := range regRec.Result().Cookies() {
		if c.Name == "orchard_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("missing session cookie")
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/repos", bytes.NewBufferString(`{"name":"evil"}`))
	req.Host = "orchard.local"
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(sessionCookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin cookie POST, got %d body=%s", rec.Code, rec.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/repos", bytes.NewBufferString(`{"name":"evil2"}`))
	req2.Host = "orchard.local"
	req2.Header.Set("Sec-Fetch-Site", "cross-site")
	req2.AddCookie(sessionCookie)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Sec-Fetch-Site: cross-site cookie POST, got %d", rec2.Code)
	}
}

func TestAuditPass2_InvalidTenantHeaderRejected(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{
		EnableTenantContext: true,
		TrustedProxyCIDRs:   []string{"127.0.0.1/32"},
	})
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Orchard-Tenant-ID", "../../escape")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal tenant ID, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuditPass2_MergeRebasePreservesTargetOnlyFilesAndProtectedBranchBlocksWebCommit(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{})
	ctx := context.Background()

	// Create user & repo.
	regRec := httptest.NewRecorder()
	srv.ServeHTTP(regRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewBufferString(`{"username":"dev","email":"dev@example.com","password":"Password123!"}`)))
	var regResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)
	user, err := srv.db.GetUserByUsername(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	repoModel, err := srv.repoSvc.Create(ctx, user.ID, "rebase-repo", "desc", false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := srv.repoSvc.OpenStoreByID(ctx, repoModel.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Base commit: base.txt
	baseBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("base\n")})
	baseTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "base.txt", Mode: object.TreeModeFile, BlobHash: baseBlob}}})
	baseCommit, _ := store.Objects.WriteCommit(&object.CommitObj{TreeHash: baseTree, Author: "dev", Timestamp: time.Now().Unix(), Message: "base"})

	// Target (main): adds target_only.txt
	tgtBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("keep me\n")})
	tgtTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "base.txt", Mode: object.TreeModeFile, BlobHash: baseBlob},
		{Name: "target_only.txt", Mode: object.TreeModeFile, BlobHash: tgtBlob},
	}})
	tgtCommit, _ := store.Objects.WriteCommit(&object.CommitObj{TreeHash: tgtTree, Parents: []object.Hash{baseCommit}, Author: "dev", Timestamp: time.Now().Unix(), Message: "target change"})
	if err := store.Refs.Set("heads/main", tgtCommit); err != nil {
		t.Fatal(err)
	}

	// Source (feat): adds feat.txt (does NOT have target_only.txt)
	featBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("feature\n")})
	featTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "base.txt", Mode: object.TreeModeFile, BlobHash: baseBlob},
		{Name: "feat.txt", Mode: object.TreeModeFile, BlobHash: featBlob},
	}})
	featCommit, _ := store.Objects.WriteCommit(&object.CommitObj{TreeHash: featTree, Parents: []object.Hash{baseCommit}, Author: "dev", Timestamp: time.Now().Unix(), Message: "feat change"})
	if err := store.Refs.Set("heads/feat", featCommit); err != nil {
		t.Fatal(err)
	}

	pr := &models.PullRequest{
		RepoID:       repoModel.ID,
		Number:       1,
		Title:        "Rebase test",
		State:        models.PullRequestStateOpen,
		AuthorID:     user.ID,
		SourceBranch: "feat",
		TargetBranch: "main",
	}
	if err := srv.db.CreatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}

	rebasedHash, _, err := srv.prSvc.Merge(ctx, "dev", "rebase-repo", pr, "dev", service.MergeOptions{
		Method: service.MergeMethodRebase,
	})
	if err != nil {
		t.Fatalf("Merge(rebase): %v", err)
	}
	rebasedCommit, err := store.Objects.ReadCommit(rebasedHash)
	if err != nil {
		t.Fatal(err)
	}
	rebasedTree, err := store.Objects.ReadTree(rebasedCommit.TreeHash)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, e := range rebasedTree.Entries {
		names[e.Name] = true
	}
	for _, want := range []string{"base.txt", "target_only.txt", "feat.txt"} {
		if !names[want] {
			t.Fatalf("rebased commit lost file %q (entries: %+v)", want, names)
		}
	}

	// Protect main branch -> direct web commit to main must be rejected with 403!
	if err := srv.prSvc.UpsertBranchProtectionRule(ctx, &models.BranchProtectionRule{
		RepoID:            repoModel.ID,
		Branch:            "main",
		Enabled:           true,
		RequireApprovals:  true,
		RequiredApprovals: 1,
	}); err != nil {
		t.Fatal(err)
	}
	commitBody, _ := json.Marshal(service.CreateCommitRequest{
		Branch:  "main",
		Message: "bypass",
		Changes: []service.FileChange{{Path: "x.txt", Action: "create", Content: base64.StdEncoding.EncodeToString([]byte("hi"))}},
	})
	webReq := httptest.NewRequest(http.MethodPost, "/api/v1/repos/dev/rebase-repo/commits", bytes.NewReader(commitBody))
	webReq.Header.Set("Authorization", "Bearer "+regResp.Token)
	webRec := httptest.NewRecorder()
	srv.ServeHTTP(webRec, webReq)
	if webRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for direct web commit to protected branch, got %d body=%s", webRec.Code, webRec.Body.String())
	}

	// Email change must reset email_verified to false!
	if err := srv.db.MarkEmailVerified(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.UpdateUserProfile(ctx, user.ID, "dev", "newdev@example.com"); err != nil {
		t.Fatal(err)
	}
	updated, err := srv.db.GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.EmailVerified {
		t.Fatal("expected UpdateUserProfile email change to reset email_verified to false")
	}
}
