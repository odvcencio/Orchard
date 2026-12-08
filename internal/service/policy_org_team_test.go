package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	gotstore "github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
)

func TestEvaluateMergeGateResolvesOrgTeamOwners(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	db, err := database.OpenSQLite(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	owner := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	reviewer := &models.User{Username: "bob", Email: "bob@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, reviewer); err != nil {
		t.Fatal(err)
	}
	org := &models.Org{Name: "acme", DisplayName: "Acme"}
	if err := db.CreateOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(ctx, &models.OrgMember{OrgID: org.ID, UserID: owner.ID, Role: "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgMember(ctx, &models.OrgMember{OrgID: org.ID, UserID: reviewer.ID, Role: "member"}); err != nil {
		t.Fatal(err)
	}
	team := &models.OrgTeam{OrgID: org.ID, Slug: "platform", Name: "Platform"}
	if err := db.CreateOrgTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	if err := db.AddOrgTeamMember(ctx, team.ID, reviewer.ID); err != nil {
		t.Fatal(err)
	}

	repo := &models.Repository{
		OwnerOrgID:    &org.ID,
		Name:          "repo",
		DefaultBranch: "main",
		IsPrivate:     true,
		StoragePath:   filepath.Join(tmpDir, "repos", "repo"),
	}
	if err := db.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}

	store, err := gotstore.Open(repo.StoragePath)
	if err != nil {
		t.Fatal(err)
	}

	baseOwnersHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("func:ProcessOrder @team/platform\n")})
	if err != nil {
		t.Fatal(err)
	}
	baseBlobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n\nfunc ProcessOrder() int { return 1 }\n")})
	if err != nil {
		t.Fatal(err)
	}
	baseTreeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: ".graftowners", BlobHash: baseOwnersHash},
			{Name: "main.go", BlobHash: baseBlobHash},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	baseCommitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  baseTreeHash,
		Author:    "alice",
		Timestamp: 1700000000,
		Message:   "base",
	})
	if err != nil {
		t.Fatal(err)
	}

	featureBlobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n\nfunc ProcessOrder() int { return 2 }\n")})
	if err != nil {
		t.Fatal(err)
	}
	featureTreeHash, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: ".graftowners", BlobHash: baseOwnersHash},
			{Name: "main.go", BlobHash: featureBlobHash},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	featureCommitHash, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  featureTreeHash,
		Parents:   []object.Hash{baseCommitHash},
		Author:    "alice",
		Timestamp: 1700000100,
		Message:   "feature",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", baseCommitHash); err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/feature", featureCommitHash); err != nil {
		t.Fatal(err)
	}

	pr := &models.PullRequest{
		RepoID:       repo.ID,
		Title:        "process order",
		State:        models.PullRequestStateOpen,
		AuthorID:     owner.ID,
		SourceBranch: "feature",
		TargetBranch: "main",
	}
	if err := db.CreatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}

	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repo-root"))
	prSvc := NewPRService(db, repoSvc, NewBrowseService(repoSvc))
	if err := prSvc.UpsertBranchProtectionRule(ctx, &models.BranchProtectionRule{
		RepoID:                     repo.ID,
		Branch:                     "main",
		Enabled:                    true,
		RequireEntityOwnerApproval: true,
	}); err != nil {
		t.Fatal(err)
	}

	blockedGate, err := prSvc.EvaluateMergeGate(ctx, repo.ID, pr)
	if err != nil {
		t.Fatal(err)
	}
	if blockedGate.Allowed {
		t.Fatal("expected entity owner gate to block before approval")
	}
	if len(blockedGate.EntityOwnerApprovals) != 1 {
		t.Fatalf("expected one owner approval gate, got %+v", blockedGate.EntityOwnerApprovals)
	}
	approval := blockedGate.EntityOwnerApprovals[0]
	if approval.Satisfied {
		t.Fatalf("expected approval to be unsatisfied before review, got %+v", approval)
	}
	if !strings.Contains(strings.Join(approval.RequiredOwners, " "), "bob") {
		t.Fatalf("expected required owners to include bob, got %+v", approval.RequiredOwners)
	}
	if !strings.Contains(strings.Join(blockedGate.Reasons, " "), "@bob") {
		t.Fatalf("expected merge gate reason to mention bob, got %+v", blockedGate.Reasons)
	}

	if err := db.CreatePRReview(ctx, &models.PRReview{
		PRID:       pr.ID,
		AuthorID:   reviewer.ID,
		State:      models.ReviewStateApproved,
		Body:       "looks good",
		CommitHash: string(featureCommitHash),
	}); err != nil {
		t.Fatal(err)
	}

	allowedGate, err := prSvc.EvaluateMergeGate(ctx, repo.ID, pr)
	if err != nil {
		t.Fatal(err)
	}
	if !allowedGate.Allowed {
		t.Fatalf("expected entity owner gate to allow after approval, got %+v", allowedGate.Reasons)
	}
	if len(allowedGate.EntityOwnerApprovals) != 1 {
		t.Fatalf("expected one owner approval gate after review, got %+v", allowedGate.EntityOwnerApprovals)
	}
	approval = allowedGate.EntityOwnerApprovals[0]
	if !approval.Satisfied {
		t.Fatalf("expected approval to be satisfied after review, got %+v", approval)
	}
	if !strings.Contains(strings.Join(approval.ApprovedBy, " "), "bob") {
		t.Fatalf("expected approved_by to include bob, got %+v", approval.ApprovedBy)
	}
}
