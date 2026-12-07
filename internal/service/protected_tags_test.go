package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

func TestEvaluateProtectedTagUpdateGate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := database.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repo := &models.Repository{
		OwnerUserID:   &user.ID,
		Name:          "repo",
		DefaultBranch: "main",
		StoragePath:   "pending",
	}
	if err := db.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}

	svc := NewPRService(db, nil, nil)

	updateAllowed := &models.ProtectedTagRule{
		RepoID:      repo.ID,
		Pattern:     "v*",
		Enabled:     true,
		AllowUpdate: true,
		AllowDelete: false,
	}
	if err := db.UpsertProtectedTagRule(ctx, updateAllowed); err != nil {
		t.Fatal(err)
	}
	deleteAllowed := &models.ProtectedTagRule{
		RepoID:      repo.ID,
		Pattern:     "release/*",
		Enabled:     true,
		AllowUpdate: false,
		AllowDelete: true,
	}
	if err := db.UpsertProtectedTagRule(ctx, deleteAllowed); err != nil {
		t.Fatal(err)
	}

	if reasons, err := svc.EvaluateProtectedTagUpdateGate(ctx, repo.ID, "v1.0", "", object.Hash("new")); err != nil || len(reasons) != 0 {
		t.Fatalf("expected tag creation to pass, got reasons=%v err=%v", reasons, err)
	}
	if reasons, err := svc.EvaluateProtectedTagUpdateGate(ctx, repo.ID, "v1.0", object.Hash("old"), object.Hash("new")); err != nil || len(reasons) != 0 {
		t.Fatalf("expected allowed tag update to pass, got reasons=%v err=%v", reasons, err)
	}
	if reasons, err := svc.EvaluateProtectedTagUpdateGate(ctx, repo.ID, "v1.0", object.Hash("old"), ""); err != nil || len(reasons) == 0 {
		t.Fatalf("expected protected tag delete to be blocked, got reasons=%v err=%v", reasons, err)
	}
	if reasons, err := svc.EvaluateProtectedTagUpdateGate(ctx, repo.ID, "release/v1.0", object.Hash("old"), object.Hash("new")); err != nil || len(reasons) == 0 {
		t.Fatalf("expected protected tag update to be blocked, got reasons=%v err=%v", reasons, err)
	}
	if reasons, err := svc.EvaluateProtectedTagUpdateGate(ctx, repo.ID, "release/v1.0", object.Hash("old"), ""); err != nil || len(reasons) != 0 {
		t.Fatalf("expected allowed protected tag delete to pass, got reasons=%v err=%v", reasons, err)
	}
}
