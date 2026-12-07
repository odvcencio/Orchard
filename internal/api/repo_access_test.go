package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

// ---------- helpers local to repo_access tests ----------

// registerAndGetUserIDAndToken registers a user via HTTP and returns (token, userID).
func registerAndGetUserIDAndToken(t *testing.T, baseURL, username string) (string, int64) {
	t.Helper()
	body := fmt.Sprintf(`{"username":"%s","email":"%s@example.com"}`, username, username)
	resp, err := http.Post(baseURL+"/api/v1/auth/register", "application/json", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("register %s: expected 201, got %d (%s)", username, resp.StatusCode, string(b))
	}
	var regResp struct {
		Token string `json:"token"`
		User  struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&regResp); err != nil {
		t.Fatal(err)
	}
	if regResp.Token == "" {
		t.Fatalf("register %s: missing token", username)
	}
	return regResp.Token, regResp.User.ID
}

// mintTokenForUser creates a valid session-backed JWT for a user that already
// exists in the DB. It creates a session record and generates a JWT with the
// matching session ID, using the same secret ("test-secret") as the test server.
func mintTokenForUser(t *testing.T, db database.DB, userID int64, username string) string {
	t.Helper()
	// Generate a random session ID (matches issueUserSessionToken logic).
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	sessionID := hex.EncodeToString(raw)
	sessionIDHash := sha256Hex(sessionID)

	now := time.Now().UTC()
	session := &models.UserSession{
		ID:         sessionIDHash,
		UserID:     userID,
		ExpiresAt:  now.Add(24 * time.Hour),
		LastUsedAt: &now,
	}
	if err := db.CreateUserSession(context.Background(), session); err != nil {
		t.Fatalf("create session for %s: %v", username, err)
	}

	svc := auth.NewService("test-secret", 24*time.Hour)
	token, err := svc.GenerateSessionToken(userID, username, sessionID)
	if err != nil {
		t.Fatalf("mint token for %s: %v", username, err)
	}
	return token
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// authGet performs GET with optional Bearer token.
func authGet(t *testing.T, url, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// authPatch performs PATCH with optional Bearer token and JSON body.
func authPatch(t *testing.T, url, token, jsonBody string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPatch, url, bytes.NewBufferString(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// authPostJSON performs POST with optional Bearer token and JSON body.
func authPostJSON(t *testing.T, url, token, jsonBody string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// authDelete performs DELETE with optional Bearer token.
func authDelete(t *testing.T, url, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodDelete, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// =====================================================================
// 1. authorizeRepoActionRequest — integration tests via HTTP endpoints
// =====================================================================

func TestRepoAccess_PublicReadNoAuth(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "pub", false)

	resp := authGet(t, ts.URL+"/api/v1/repos/owner/pub", "")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public read no auth: expected 200, got %d", resp.StatusCode)
	}
}

func TestRepoAccess_PublicWriteRequiresAuth(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "pub", false)

	// PATCH /repos/{owner}/{repo} is behind requireAuth middleware,
	// so unauthenticated requests are rejected before authorizeRepoActionRequest.
	resp := authPatch(t, ts.URL+"/api/v1/repos/owner/pub", "", `{"description":"x"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("public write no auth: expected 401, got %d", resp.StatusCode)
	}
}

func TestRepoAccess_PrivateReadHidesExistence(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)

	// Unauthenticated user should see 404 (not 403) for private repos.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", "")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private read unauthenticated: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_PrivateReadByDifferentUser(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)
	strangerToken := registerAndGetToken(t, ts.URL, "stranger")

	// Authenticated user with no relationship should see 404 (hidden).
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", strangerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private read by stranger: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_PrivateReadByOwner(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)

	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", ownerToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("private read by owner: expected 200, got %d", resp.StatusCode)
	}
}

func TestRepoAccess_PrivateReadByReadCollaborator(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)
	readerToken, readerID := registerAndGetUserIDAndToken(t, ts.URL, "reader")

	repo, err := db.GetRepository(context.Background(), "owner", "secret")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: readerID,
		Role:   "read",
	})
	if err != nil {
		t.Fatal(err)
	}

	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", readerToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("private read by read collaborator: expected 200, got %d", resp.StatusCode)
	}
}

func TestRepoAccess_PrivateWriteFailsForReadCollaborator(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)
	readerToken, readerID := registerAndGetUserIDAndToken(t, ts.URL, "reader")

	repo, err := db.GetRepository(context.Background(), "owner", "secret")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: readerID,
		Role:   "read",
	})
	if err != nil {
		t.Fatal(err)
	}

	// PATCH requires manage_settings; read collaborator denied. Private => 404.
	resp := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", readerToken, `{"description":"x"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private write by read collaborator: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_PublicWriteFailsForReadCollaborator(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "pub", false)
	readerToken, readerID := registerAndGetUserIDAndToken(t, ts.URL, "reader")

	repo, err := db.GetRepository(context.Background(), "owner", "pub")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: readerID,
		Role:   "read",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Public repo: denied user gets 403 (existence not hidden).
	resp := authPatch(t, ts.URL+"/api/v1/repos/owner/pub", readerToken, `{"description":"x"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("public write by read collaborator: expected 403, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_PrivateWriteByWriteCollaborator(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)
	writerToken, writerID := registerAndGetUserIDAndToken(t, ts.URL, "writer")

	repo, err := db.GetRepository(context.Background(), "owner", "secret")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: writerID,
		Role:   "write",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Write collaborator cannot manage_settings. Private => 404.
	resp := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", writerToken, `{"description":"x"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private manage_settings by write collaborator: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_AdminCollaboratorCanManageSettings(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)
	adminCollabToken, adminCollabID := registerAndGetUserIDAndToken(t, ts.URL, "admincollab")

	repo, err := db.GetRepository(context.Background(), "owner", "secret")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: adminCollabID,
		Role:   "admin",
	})
	if err != nil {
		t.Fatal(err)
	}

	resp := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", adminCollabToken, `{"description":"updated by admin collab"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("private manage_settings by admin collaborator: expected 200, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_NonexistentRepo(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	resp := authGet(t, ts.URL+"/api/v1/repos/nobody/nothing", "")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("nonexistent repo: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_NonexistentRepoAuthenticated(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	token := registerAndGetToken(t, ts.URL, "alice")

	resp := authGet(t, ts.URL+"/api/v1/repos/nobody/nothing", token)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("nonexistent repo authenticated: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

// =====================================================================
// 2. userHasRepoPermission — tested via HTTP endpoints exercising each role
// =====================================================================

func TestRepoPermission_SiteAdminCanAccessAnyRepo(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	// Create owner and private repo.
	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)

	// Create admin user directly in the DB with IsAdmin=true,
	// then mint a JWT for them using the same secret the test server uses.
	adminUser := &models.User{
		Username: "siteadmin",
		Email:    "siteadmin@example.com",
		IsAdmin:  true,
	}
	if err := db.CreateUser(context.Background(), adminUser); err != nil {
		t.Fatal(err)
	}
	adminToken := mintTokenForUser(t, db, adminUser.ID, adminUser.Username)

	// Admin can read private repo they don't own.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", adminToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("site admin read private: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// Admin can manage_settings on private repo they don't own.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", adminToken, `{"description":"admin edit"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("site admin manage_settings private: expected 200, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_OwnerCanDoAnything(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "myrepo", false)

	// Read.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/myrepo", ownerToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner read: expected 200, got %d", resp.StatusCode)
	}

	// manage_settings (PATCH).
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/myrepo", ownerToken, `{"description":"owner update"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("owner manage_settings: expected 200, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_OwnerPrivateRepoFullAccess(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)

	// Read.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", ownerToken)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner read private: expected 200, got %d", resp.StatusCode)
	}

	// manage_settings.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", ownerToken, `{"description":"updated"}`)
	body := readBody(t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("owner manage_settings private: expected 200, got %d (%s)", resp2.StatusCode, body)
	}
}

func TestRepoPermission_OrgOwnerCanDoAnything(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	orgOwnerToken, orgOwnerID := registerAndGetUserIDAndToken(t, ts.URL, "orgowner")

	org := &models.Org{Name: "testorg", DisplayName: "Test Org"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}

	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: orgOwnerID,
		Role:   "owner",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "orgrepo",
		Description:   "org repo",
		DefaultBranch: "main",
		IsPrivate:     true,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	// Org owner can read.
	resp := authGet(t, ts.URL+"/api/v1/repos/testorg/orgrepo", orgOwnerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("org owner read: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// Org owner can manage_settings.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/testorg/orgrepo", orgOwnerToken, `{"description":"org owner update"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("org owner manage_settings: expected 200, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_OrgMemberCannotManageSettings(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	memberToken, memberID := registerAndGetUserIDAndToken(t, ts.URL, "member")

	org := &models.Org{Name: "testorg2", DisplayName: "Test Org 2"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}

	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: memberID,
		Role:   "member",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "orgrepo",
		Description:   "org repo",
		DefaultBranch: "main",
		IsPrivate:     true,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	// Member can read.
	resp := authGet(t, ts.URL+"/api/v1/repos/testorg2/orgrepo", memberToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("org member read: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// Member cannot manage_settings. Private repo => 404.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/testorg2/orgrepo", memberToken, `{"description":"member update"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("org member manage_settings: expected 404, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_OrgMemberCanReadPublicOrgRepo(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	memberToken, memberID := registerAndGetUserIDAndToken(t, ts.URL, "member")

	org := &models.Org{Name: "orgpub", DisplayName: "Org Pub"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}

	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: memberID,
		Role:   "member",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "pubrepo",
		Description:   "public org repo",
		DefaultBranch: "main",
		IsPrivate:     false,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	resp := authGet(t, ts.URL+"/api/v1/repos/orgpub/pubrepo", memberToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("org member read public: expected 200, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoPermission_OrgMemberKeepsLegacyPushWithoutTeamRules(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	memberToken, memberID := registerAndGetUserIDAndToken(t, ts.URL, "legacywriter")

	org := &models.Org{Name: "legacyorg", DisplayName: "Legacy Org"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: memberID,
		Role:   "member",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "repo",
		Description:   "legacy org repo",
		DefaultBranch: "main",
		IsPrivate:     true,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	resp := authPostJSON(
		t,
		ts.URL+"/api/v1/repos/legacyorg/repo/branches",
		memberToken,
		`{"name":"feature","source_ref":"main"}`,
	)
	body := readBody(t, resp)
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
		t.Fatalf("legacy org member push: expected auth pass-through, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoPermission_TeamRulesGateOrgMemberPushAccess(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, ownerID := registerAndGetUserIDAndToken(t, ts.URL, "teamowner")
	teamMemberToken, teamMemberID := registerAndGetUserIDAndToken(t, ts.URL, "teammember")
	plainMemberToken, plainMemberID := registerAndGetUserIDAndToken(t, ts.URL, "plainmember")

	org := &models.Org{Name: "teamorg", DisplayName: "Team Org"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	for _, member := range []struct {
		userID int64
		role   string
	}{
		{userID: ownerID, role: "owner"},
		{userID: teamMemberID, role: "member"},
		{userID: plainMemberID, role: "member"},
	} {
		if err := db.AddOrgMember(context.Background(), &models.OrgMember{
			OrgID:  org.ID,
			UserID: member.userID,
			Role:   member.role,
		}); err != nil {
			t.Fatal(err)
		}
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "repo",
		Description:   "team gated repo",
		DefaultBranch: "main",
		IsPrivate:     true,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	team := &models.OrgTeam{
		OrgID: org.ID,
		Slug:  "platform",
		Name:  "Platform",
	}
	if err := db.CreateOrgTeam(context.Background(), team); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgTeamMember(context.Background(), team.ID, teamMemberID); err != nil {
		t.Fatal(err)
	}
	if err := db.AddRepoTeamAccess(context.Background(), &models.RepoTeamAccess{
		RepoID: repo.ID,
		TeamID: team.ID,
		Role:   "write",
	}); err != nil {
		t.Fatal(err)
	}

	allowedResp := authPostJSON(
		t,
		ts.URL+"/api/v1/repos/teamorg/repo/branches",
		teamMemberToken,
		`{"name":"feature","source_ref":"main"}`,
	)
	allowedBody := readBody(t, allowedResp)
	if allowedResp.StatusCode == http.StatusForbidden || allowedResp.StatusCode == http.StatusNotFound {
		t.Fatalf("team member push with repo grant: expected auth pass-through, got %d (%s)", allowedResp.StatusCode, allowedBody)
	}

	deniedResp := authPostJSON(
		t,
		ts.URL+"/api/v1/repos/teamorg/repo/branches",
		plainMemberToken,
		`{"name":"feature","source_ref":"main"}`,
	)
	deniedBody := readBody(t, deniedResp)
	if deniedResp.StatusCode != http.StatusNotFound {
		t.Fatalf("plain org member push with team rules: expected 404, got %d (%s)", deniedResp.StatusCode, deniedBody)
	}

	ownerResp := authPostJSON(
		t,
		ts.URL+"/api/v1/repos/teamorg/repo/branches",
		ownerToken,
		`{"name":"owner-feature","source_ref":"main"}`,
	)
	ownerBody := readBody(t, ownerResp)
	if ownerResp.StatusCode == http.StatusForbidden || ownerResp.StatusCode == http.StatusNotFound {
		t.Fatalf("org owner push with team rules: expected auth pass-through, got %d (%s)", ownerResp.StatusCode, ownerBody)
	}
}

func TestRepoPermission_OrgMemberDeniedManageSettingsPublicRepo(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	memberToken, memberID := registerAndGetUserIDAndToken(t, ts.URL, "member")

	org := &models.Org{Name: "orgpub2", DisplayName: "Org Pub 2"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}

	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: memberID,
		Role:   "member",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "pubrepo",
		Description:   "public org repo",
		DefaultBranch: "main",
		IsPrivate:     false,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	// Public repo: denied user gets 403.
	resp := authPatch(t, ts.URL+"/api/v1/repos/orgpub2/pubrepo", memberToken, `{"description":"x"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("org member manage_settings public: expected 403, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoPermission_WriteCollaboratorCanPushButNotManageSettings(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "repo", true)
	writerToken, writerID := registerAndGetUserIDAndToken(t, ts.URL, "writer")

	repo, err := db.GetRepository(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: writerID,
		Role:   "write",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Write collaborator can read.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/repo", writerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("write collab read: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// Write collaborator cannot manage_settings. Private => 404.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/repo", writerToken, `{"description":"x"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("write collab manage_settings: expected 404, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_ReadCollaboratorCanOnlyRead(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "repo", true)
	readerToken, readerID := registerAndGetUserIDAndToken(t, ts.URL, "reader")

	repo, err := db.GetRepository(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: readerID,
		Role:   "read",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Read works.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/repo", readerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read collab read: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// manage_settings denied. Private => 404.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/repo", readerToken, `{"description":"x"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("read collab manage_settings: expected 404, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_NoRelationshipNoAccess(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)
	strangerToken := registerAndGetToken(t, ts.URL, "stranger")

	// Read denied (private, no relationship => 404).
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/secret", strangerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no relationship read private: expected 404, got %d (%s)", resp.StatusCode, body)
	}

	// manage_settings denied (private => 404).
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", strangerToken, `{"description":"x"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("no relationship manage_settings private: expected 404, got %d (%s)", resp2.StatusCode, body2)
	}
}

func TestRepoPermission_NoRelationshipPublicRepo(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "pub", false)
	strangerToken := registerAndGetToken(t, ts.URL, "stranger")

	// Read allowed (public).
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/pub", strangerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no relationship read public: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// manage_settings denied (public => 403).
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/pub", strangerToken, `{"description":"x"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("no relationship manage_settings public: expected 403, got %d (%s)", resp2.StatusCode, body2)
	}
}

// =====================================================================
// 3. userHasRepoOwnershipControl — tested via DELETE endpoint
//    (handleDeleteRepo checks authorizeRepoActionRequest + userHasRepoOwnershipControl)
// =====================================================================

func TestRepoOwnershipControl_OwnerCanDelete(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "deleteme", false)

	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/deleteme", ownerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("owner delete: expected 204 or 200, got %d (%s)", resp.StatusCode, body)
	}

	// Verify it's gone.
	resp2 := authGet(t, ts.URL+"/api/v1/repos/owner/deleteme", ownerToken)
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted repo should be gone: expected 404, got %d", resp2.StatusCode)
	}
}

func TestRepoOwnershipControl_SiteAdminCanDelete(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "deleteme", true)

	adminUser := &models.User{
		Username: "siteadmin",
		Email:    "siteadmin@example.com",
		IsAdmin:  true,
	}
	if err := db.CreateUser(context.Background(), adminUser); err != nil {
		t.Fatal(err)
	}
	adminToken := mintTokenForUser(t, db, adminUser.ID, adminUser.Username)

	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/deleteme", adminToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("site admin delete: expected 204 or 200, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoOwnershipControl_AdminCollaboratorCannotDelete(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "nodelete", true)
	adminCollabToken, adminCollabID := registerAndGetUserIDAndToken(t, ts.URL, "admincollab")

	repo, err := db.GetRepository(context.Background(), "owner", "nodelete")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: adminCollabID,
		Role:   "admin",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Admin collaborator passes authorizeRepoActionRequest(manage_settings)
	// but userHasRepoOwnershipControl denies them.
	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/nodelete", adminCollabToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("admin collab delete: expected 403, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoOwnershipControl_WriteCollaboratorCannotDelete(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "nodelete", true)
	writerToken, writerID := registerAndGetUserIDAndToken(t, ts.URL, "writer")

	repo, err := db.GetRepository(context.Background(), "owner", "nodelete")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: writerID,
		Role:   "write",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Write collaborator fails at authorizeRepoActionRequest(manage_settings).
	// Private => 404.
	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/nodelete", writerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("write collab delete: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoOwnershipControl_ReadCollaboratorCannotDelete(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "nodelete", true)
	readerToken, readerID := registerAndGetUserIDAndToken(t, ts.URL, "reader")

	repo, err := db.GetRepository(context.Background(), "owner", "nodelete")
	if err != nil {
		t.Fatal(err)
	}

	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: readerID,
		Role:   "read",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Read collaborator fails at authorizeRepoActionRequest(manage_settings).
	// Private => 404.
	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/nodelete", readerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("read collab delete: expected 404, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoOwnershipControl_OrgOwnerCanDelete(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	orgOwnerToken, orgOwnerID := registerAndGetUserIDAndToken(t, ts.URL, "orgowner")

	org := &models.Org{Name: "delorg", DisplayName: "Del Org"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: orgOwnerID,
		Role:   "owner",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "orgrepo",
		Description:   "org repo to delete",
		DefaultBranch: "main",
		IsPrivate:     false,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	resp := authDelete(t, ts.URL+"/api/v1/repos/delorg/orgrepo", orgOwnerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("org owner delete: expected 204 or 200, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoOwnershipControl_OrgMemberCannotDelete(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	memberToken, memberID := registerAndGetUserIDAndToken(t, ts.URL, "member")

	org := &models.Org{Name: "nodeletorg", DisplayName: "No Delete Org"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: memberID,
		Role:   "member",
	}); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "orgrepo",
		Description:   "org repo",
		DefaultBranch: "main",
		IsPrivate:     false,
	}
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}

	// Org member: manage_settings denied at authorizeRepoActionRequest.
	// Public repo => 403.
	resp := authDelete(t, ts.URL+"/api/v1/repos/nodeletorg/orgrepo", memberToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("org member delete: expected 403, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoOwnershipControl_StrangerCannotDelete(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "nodelete", false)
	strangerToken := registerAndGetToken(t, ts.URL, "stranger")

	// Stranger on public repo => 403.
	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/nodelete", strangerToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("stranger delete public: expected 403, got %d (%s)", resp.StatusCode, body)
	}
}

// =====================================================================
// Edge cases
// =====================================================================

func TestRepoAccess_PrivateRepoWriteNoAuthReturns401(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "secret", true)

	resp := authPatch(t, ts.URL+"/api/v1/repos/owner/secret", "", `{"description":"x"}`)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("private write no auth: expected 401, got %d (%s)", resp.StatusCode, body)
	}
}

func TestRepoAccess_CollaboratorRoleUpgrade(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "repo", true)
	collabToken, collabID := registerAndGetUserIDAndToken(t, ts.URL, "collab")

	repo, err := db.GetRepository(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatal(err)
	}

	// Start as read collaborator.
	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: collabID,
		Role:   "read",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Can read.
	resp := authGet(t, ts.URL+"/api/v1/repos/owner/repo", collabToken)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read collab read: expected 200, got %d (%s)", resp.StatusCode, body)
	}

	// Cannot manage_settings.
	resp2 := authPatch(t, ts.URL+"/api/v1/repos/owner/repo", collabToken, `{"description":"x"}`)
	body2 := readBody(t, resp2)
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("read collab manage_settings: expected 404, got %d (%s)", resp2.StatusCode, body2)
	}

	// Upgrade to admin.
	err = db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: collabID,
		Role:   "admin",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Now can manage_settings.
	resp3 := authPatch(t, ts.URL+"/api/v1/repos/owner/repo", collabToken, `{"description":"admin now"}`)
	body3 := readBody(t, resp3)
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("admin collab manage_settings after upgrade: expected 200, got %d (%s)", resp3.StatusCode, body3)
	}
}

func TestRepoAccess_DeleteNoAuth(t *testing.T) {
	server, _ := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "repo", false)

	// DELETE without auth => 401 from requireAuth.
	resp := authDelete(t, ts.URL+"/api/v1/repos/owner/repo", "")
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("delete no auth: expected 401, got %d (%s)", resp.StatusCode, body)
	}
}
