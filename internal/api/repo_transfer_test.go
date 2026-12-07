package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

func transferRepoSpec(t *testing.T, ts *httptest.Server, token, owner, repo string, body string) *http.Response {
	t.Helper()
	return authPostJSON(t, ts.URL+"/api/v1/repos/"+owner+"/"+repo+"/transfer", token, body)
}

func TestRepoTransfer_UserToOwnedOrgSpec(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, ownerID := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "source", false)

	org := &models.Org{Name: "acme", DisplayName: "Acme"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: ownerID,
		Role:   "owner",
	}); err != nil {
		t.Fatal(err)
	}

	resp := transferRepoSpec(t, ts, ownerToken, "owner", "source", `{"owner":"acme"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner to org transfer: expected 200, got %d", resp.StatusCode)
	}

	var updated models.Repository
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
		t.Fatal(err)
	}
	if updated.OwnerName != "acme" {
		t.Fatalf("owner to org transfer: expected owner acme, got %q", updated.OwnerName)
	}
	if updated.Name != "source" {
		t.Fatalf("owner to org transfer: expected repo name source, got %q", updated.Name)
	}

	oldResp := authGet(t, ts.URL+"/api/v1/repos/owner/source", "")
	defer oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusOK {
		t.Fatalf("old path after transfer: expected 200, got %d", oldResp.StatusCode)
	}
	var oldRepo models.Repository
	if err := json.NewDecoder(oldResp.Body).Decode(&oldRepo); err != nil {
		t.Fatal(err)
	}
	if oldRepo.OwnerName != "acme" || oldRepo.Name != "source" {
		t.Fatalf("old path after transfer resolved to %s/%s, want acme/source", oldRepo.OwnerName, oldRepo.Name)
	}

	newResp := authGet(t, ts.URL+"/api/v1/repos/acme/source", "")
	defer newResp.Body.Close()
	if newResp.StatusCode != http.StatusOK {
		t.Fatalf("new path after transfer: expected 200, got %d", newResp.StatusCode)
	}
	var newRepo models.Repository
	if err := json.NewDecoder(newResp.Body).Decode(&newRepo); err != nil {
		t.Fatal(err)
	}
	if newRepo.OwnerName != "acme" || newRepo.Name != "source" {
		t.Fatalf("new path after transfer resolved to %s/%s, want acme/source", newRepo.OwnerName, newRepo.Name)
	}
}

func TestRepoTransfer_RejectsAdminCollaboratorSpec(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, ownerID := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "source", false)
	collaboratorToken, collaboratorID := registerAndGetUserIDAndToken(t, ts.URL, "collaborator")

	repo, err := db.GetRepository(context.Background(), "owner", "source")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddCollaborator(context.Background(), &models.Collaborator{
		RepoID: repo.ID,
		UserID: collaboratorID,
		Role:   "admin",
	}); err != nil {
		t.Fatal(err)
	}

	org := &models.Org{Name: "acme", DisplayName: "Acme"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: ownerID,
		Role:   "owner",
	}); err != nil {
		t.Fatal(err)
	}

	resp := transferRepoSpec(t, ts, collaboratorToken, "owner", "source", `{"owner":"acme"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("admin collaborator transfer: expected 403, got %d", resp.StatusCode)
	}
}

func TestRepoTransfer_RejectsNonOwnerSpec(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken, ownerID := registerAndGetUserIDAndToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "source", false)
	strangerToken, _ := registerAndGetUserIDAndToken(t, ts.URL, "stranger")

	org := &models.Org{Name: "acme", DisplayName: "Acme"}
	if err := db.CreateOrg(context.Background(), org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: ownerID,
		Role:   "owner",
	}); err != nil {
		t.Fatal(err)
	}
	resp := transferRepoSpec(t, ts, strangerToken, "owner", "source", `{"owner":"acme"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-owner transfer: expected 403, got %d", resp.StatusCode)
	}
}

func TestRepoTransfer_RemovesStaleOrgTeamAccessSpec(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	orgOwnerToken, orgOwnerID := registerAndGetUserIDAndToken(t, ts.URL, "orgowner")
	_, newOwnerID := registerAndGetUserIDAndToken(t, ts.URL, "newowner")

	org := &models.Org{Name: "acme", DisplayName: "Acme"}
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
	if err := db.AddOrgMember(context.Background(), &models.OrgMember{
		OrgID:  org.ID,
		UserID: newOwnerID,
		Role:   "member",
	}); err != nil {
		t.Fatal(err)
	}
	team := &models.OrgTeam{
		OrgID:       org.ID,
		Slug:        "platform",
		Name:        "Platform",
		Description: "platform team",
	}
	if err := db.CreateOrgTeam(context.Background(), team); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgTeamMember(context.Background(), team.ID, orgOwnerID); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "source",
		Description:   "repo",
		DefaultBranch: "main",
		IsPrivate:     false,
		StoragePath:   "pending",
	}
	database.SetRepositoryDefaults(repo)
	if err := db.CreateRepository(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateRepositoryStoragePath(context.Background(), repo.ID, "/tmp/transfer-spec-"+repo.Name); err != nil {
		t.Fatal(err)
	}
	if err := db.AddRepoTeamAccess(context.Background(), &models.RepoTeamAccess{
		RepoID:            repo.ID,
		TeamID:            team.ID,
		OrgID:             org.ID,
		TeamSlug:          team.Slug,
		TeamName:          team.Name,
		Role:              models.CollaboratorRoleWrite,
		CanPush:           true,
		CanMerge:          true,
		CanManageIssues:   false,
		CanManageSettings: false,
	}); err != nil {
		t.Fatal(err)
	}

	resp := transferRepoSpec(t, ts, orgOwnerToken, "acme", "source", `{"owner":"newowner"}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("org transfer away: expected 200, got %d", resp.StatusCode)
	}

	var updated models.Repository
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
		t.Fatal(err)
	}
	if updated.OwnerName != "newowner" {
		t.Fatalf("org transfer away: expected owner newowner, got %q", updated.OwnerName)
	}

	accessList, err := db.ListRepoTeamAccess(context.Background(), repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(accessList) != 0 {
		t.Fatalf("expected stale org team access to be removed, got %d entries", len(accessList))
	}

	oldResp := authGet(t, ts.URL+"/api/v1/repos/acme/source", "")
	defer oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusOK {
		t.Fatalf("old org path after transfer: expected 200, got %d", oldResp.StatusCode)
	}
	var oldRepo models.Repository
	if err := json.NewDecoder(oldResp.Body).Decode(&oldRepo); err != nil {
		t.Fatal(err)
	}
	if oldRepo.OwnerName != "newowner" || oldRepo.Name != "source" {
		t.Fatalf("old org path after transfer resolved to %s/%s, want newowner/source", oldRepo.OwnerName, oldRepo.Name)
	}

	newResp := authGet(t, ts.URL+"/api/v1/repos/newowner/source", "")
	defer newResp.Body.Close()
	if newResp.StatusCode != http.StatusOK {
		t.Fatalf("new owner path after transfer: expected 200, got %d", newResp.StatusCode)
	}
	var newRepo models.Repository
	if err := json.NewDecoder(newResp.Body).Decode(&newRepo); err != nil {
		t.Fatal(err)
	}
	if newRepo.OwnerName != "newowner" || newRepo.Name != "source" {
		t.Fatalf("new owner path after transfer resolved to %s/%s, want newowner/source", newRepo.OwnerName, newRepo.Name)
	}
}
