package api_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/auth"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestProHandlers(t *testing.T) {
	server, db := setupTestServer(t)
	ctx := t.Context()
	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "unused"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repos := service.NewRepoService(db, t.TempDir())
	repo, err := repos.Create(ctx, user.ID, "repo", "", true)
	if err != nil {
		t.Fatal(err)
	}
	other, err := repos.Create(ctx, user.ID, "other", "", false)
	if err != nil {
		t.Fatal(err)
	}
	pr := &models.PullRequest{
		RepoID: repo.ID, AuthorID: user.ID, Title: "Intelligence fixture",
		State: models.PullRequestStateOpen, SourceBranch: "feature", TargetBranch: "main",
	}
	if err := db.CreatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	seedSemanticDiffFixture(t, db, "alice", "repo")
	store, err := gotstore.Open(repo.StoragePath)
	if err != nil {
		t.Fatal(err)
	}
	tip, err := store.Refs.Get("heads/feature")
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"coord/feeds/alice-agent", "coord/integration/main"} {
		if err := store.Refs.Set(ref, tip); err != nil {
			t.Fatal(err)
		}
	}

	const sessionID = "pro-handler-test-session"
	if err := db.CreateUserSession(ctx, &models.UserSession{
		ID: fmt.Sprintf("%x", sha256.Sum256([]byte(sessionID))), UserID: user.ID, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	token, err := auth.NewService("test-secret", time.Hour).GenerateSessionToken(user.ID, user.Username, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	addAgentToken := func(value string, repoID int64) {
		t.Helper()
		agent := &models.AgentToken{
			UserID: user.ID, RepoID: &repoID, Name: value, TokenPrefix: value[:12],
			TokenHash: fmt.Sprintf("%x", sha256.Sum256([]byte(value))), AgentType: "custom", Scopes: "read",
		}
		if err := db.CreateAgentToken(ctx, agent); err != nil {
			t.Fatal(err)
		}
	}
	const wrongScope = "oat_wrong_repo_scope"
	const readScope = "oat_correct_repo_scope"
	addAgentToken(wrongScope, other.ID)
	addAgentToken(readScope, repo.ID)

	const repoPath = "/api/v1/repos/alice/repo"
	reportPath := fmt.Sprintf("%s/pulls/%d/intelligence", repoPath, pr.Number)
	statusPath := repoPath + "/coord/status"
	get := func(t *testing.T, path, token string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp := httptest.NewRecorder()
		server.ServeHTTP(resp, req)
		if resp.Code != expected {
			t.Fatalf("GET %s = %d, want %d\n%s", path, resp.Code, expected, resp.Body)
		}
		return resp
	}

	t.Run("intelligence", func(t *testing.T) {
		resp := get(t, reportPath, token, http.StatusOK)
		var report service.PRIntelligenceReport
		if err := json.Unmarshal(resp.Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if report.Number != pr.Number || report.Head != string(tip) || len(report.Changes) != 4 {
			t.Fatalf("unexpected intelligence report: %+v", report)
		}
	})
	t.Run("coord status", func(t *testing.T) {
		resp := get(t, statusPath, readScope, http.StatusOK)
		var status service.RepoCoordStatus
		if err := json.Unmarshal(resp.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if len(status.AgentFeeds) != 1 || status.AgentFeeds[0].AgentID != "alice-agent" ||
			len(status.IntegrationQueue) != 1 || status.IntegrationQueue[0].TipCommit != string(tip) {
			t.Fatalf("unexpected coord status: %+v", status)
		}
	})
	t.Run("missing and invalid PR", func(t *testing.T) {
		get(t, repoPath+"/pulls/999/intelligence", token, http.StatusNotFound)
		get(t, repoPath+"/pulls/0/intelligence", token, http.StatusBadRequest)
	})
	t.Run("unauthorized", func(t *testing.T) {
		for _, path := range []string{reportPath, statusPath} {
			get(t, path, "", http.StatusUnauthorized)
			get(t, path, wrongScope, http.StatusForbidden)
		}
		get(t, "/api/v1/repos/alice/other/coord/status", readScope, http.StatusForbidden)
	})
}
