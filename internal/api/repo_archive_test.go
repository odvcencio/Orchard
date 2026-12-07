package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestRepoRenameUpdatesRepositoryLookupPaths(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "original", false)

	ctx := context.Background()
	repo, err := db.GetRepository(ctx, "owner", "original")
	if err != nil {
		t.Fatal(err)
	}

	repoSvc := service.NewRepoService(db, t.TempDir())
	repo.Name = "renamed"
	if err := repoSvc.Update(ctx, repo); err != nil {
		t.Fatal(err)
	}

	if _, err := db.GetRepository(ctx, "owner", "original"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected old repository path to disappear, got err=%v", err)
	}

	renamedRepo, err := db.GetRepository(ctx, "owner", "renamed")
	if err != nil {
		t.Fatal(err)
	}
	if renamedRepo.Name != "renamed" {
		t.Fatalf("expected renamed repository name, got %q", renamedRepo.Name)
	}

	oldResp := authGet(t, ts.URL+"/api/v1/repos/owner/original", "")
	defer oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusOK {
		t.Fatalf("expected old repo route to redirect through lookup and return 200, got %d", oldResp.StatusCode)
	}
	var oldRepo models.Repository
	if err := json.NewDecoder(oldResp.Body).Decode(&oldRepo); err != nil {
		t.Fatal(err)
	}
	if oldRepo.OwnerName != "owner" || oldRepo.Name != "renamed" {
		t.Fatalf("expected old repo route to resolve to owner/renamed, got %s/%s", oldRepo.OwnerName, oldRepo.Name)
	}

	newResp := authGet(t, ts.URL+"/api/v1/repos/owner/renamed", "")
	defer newResp.Body.Close()
	if newResp.StatusCode != http.StatusOK {
		t.Fatalf("expected renamed repo route to return 200, got %d", newResp.StatusCode)
	}
	var newRepo models.Repository
	if err := json.NewDecoder(newResp.Body).Decode(&newRepo); err != nil {
		t.Fatal(err)
	}
	if newRepo.OwnerName != "owner" || newRepo.Name != "renamed" {
		t.Fatalf("expected renamed repo route to resolve to owner/renamed, got %s/%s", newRepo.OwnerName, newRepo.Name)
	}
}

func TestRepoRenameRejectsNameConflicts(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "source", false)
	createRepo(t, ts.URL, ownerToken, "target", false)

	ctx := context.Background()
	repo, err := db.GetRepository(ctx, "owner", "source")
	if err != nil {
		t.Fatal(err)
	}

	repoSvc := service.NewRepoService(db, t.TempDir())
	repo.Name = "target"
	err = repoSvc.Update(ctx, repo)
	if !errors.Is(err, service.ErrRepositoryNameConflict) {
		t.Fatalf("expected repository name conflict, got %v", err)
	}
}

func TestRepoArchiveLifecycle(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "archivable", false)
	collaboratorToken, collaboratorID := registerAndGetUserIDAndToken(t, ts.URL, "collaborator")

	repo, err := db.GetRepository(context.Background(), "owner", "archivable")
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

	unauthorizedArchive := authJSONRequest(t, http.MethodPut, ts.URL+"/api/v1/repos/owner/archivable/archive", collaboratorToken, "")
	unauthorizedArchive.Body.Close()
	if unauthorizedArchive.StatusCode != http.StatusForbidden {
		t.Fatalf("collaborator archive: expected 403, got %d", unauthorizedArchive.StatusCode)
	}

	archiveResp := authJSONRequest(t, http.MethodPut, ts.URL+"/api/v1/repos/owner/archivable/archive", ownerToken, "")
	archiveResp.Body.Close()
	if archiveResp.StatusCode != http.StatusNoContent {
		t.Fatalf("owner archive: expected 204, got %d", archiveResp.StatusCode)
	}

	repo, err = db.GetRepository(context.Background(), "owner", "archivable")
	if err != nil {
		t.Fatal(err)
	}
	if !repo.IsArchived {
		t.Fatal("expected repository to be marked archived in the database")
	}

	readResp := authGet(t, ts.URL+"/api/v1/repos/owner/archivable", "")
	var archivedRepo struct {
		IsArchived bool `json:"is_archived"`
	}
	if err := json.NewDecoder(readResp.Body).Decode(&archivedRepo); err != nil {
		readResp.Body.Close()
		t.Fatal(err)
	}
	readResp.Body.Close()
	if readResp.StatusCode != http.StatusOK {
		t.Fatalf("archived repo read: expected 200, got %d", readResp.StatusCode)
	}
	if !archivedRepo.IsArchived {
		t.Fatal("expected archived repo read response to surface is_archived=true")
	}

	ownerPatch := authJSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/repos/owner/archivable", ownerToken, `{"description":"blocked"}`)
	ownerPatch.Body.Close()
	if ownerPatch.StatusCode != http.StatusForbidden {
		t.Fatalf("owner patch on archived repo: expected 403, got %d", ownerPatch.StatusCode)
	}

	collaboratorPatch := authJSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/repos/owner/archivable", collaboratorToken, `{"description":"blocked"}`)
	collaboratorPatch.Body.Close()
	if collaboratorPatch.StatusCode != http.StatusForbidden {
		t.Fatalf("collaborator patch on archived repo: expected 403, got %d", collaboratorPatch.StatusCode)
	}

	unarchiveDenied := authJSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/repos/owner/archivable/archive", collaboratorToken, "")
	unarchiveDenied.Body.Close()
	if unarchiveDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("collaborator unarchive: expected 403, got %d", unarchiveDenied.StatusCode)
	}

	unarchiveResp := authJSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/repos/owner/archivable/archive", ownerToken, "")
	unarchiveResp.Body.Close()
	if unarchiveResp.StatusCode != http.StatusNoContent {
		t.Fatalf("owner unarchive: expected 204, got %d", unarchiveResp.StatusCode)
	}

	repo, err = db.GetRepository(context.Background(), "owner", "archivable")
	if err != nil {
		t.Fatal(err)
	}
	if repo.IsArchived {
		t.Fatal("expected repository to be unarchived in the database")
	}

	restoredPatch := authJSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/repos/owner/archivable", ownerToken, `{"description":"restored"}`)
	restoredPatch.Body.Close()
	if restoredPatch.StatusCode != http.StatusOK {
		t.Fatalf("owner patch after unarchive: expected 200, got %d", restoredPatch.StatusCode)
	}
}

func TestRepoDeleteStillWorksOnArchivedRepo(t *testing.T) {
	server, db := setupTestServer(t)
	ts := httptest.NewServer(server)
	defer ts.Close()

	ownerToken := registerAndGetToken(t, ts.URL, "owner")
	createRepo(t, ts.URL, ownerToken, "deleteme", false)

	archiveResp := authJSONRequest(t, http.MethodPut, ts.URL+"/api/v1/repos/owner/deleteme/archive", ownerToken, "")
	archiveResp.Body.Close()
	if archiveResp.StatusCode != http.StatusNoContent {
		t.Fatalf("archive before delete: expected 204, got %d", archiveResp.StatusCode)
	}

	deleteResp := authDelete(t, ts.URL+"/api/v1/repos/owner/deleteme", ownerToken)
	deleteBody := readBody(t, deleteResp)
	if deleteResp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete archived repo: expected 204, got %d (%s)", deleteResp.StatusCode, deleteBody)
	}

	if _, err := db.GetRepository(context.Background(), "owner", "deleteme"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected archived repo to be deleted, got err=%v", err)
	}
}
