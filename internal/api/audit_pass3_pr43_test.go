package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/models"
	"github.com/odvcencio/orchard/internal/service"
)

func TestPass3StatusRecorderUnwrapAndBodyLimits(t *testing.T) {
	// O-M13: statusRecorder must implement Unwrap() so http.ResponseController works.
	base := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: base, status: http.StatusOK}
	if rec.Unwrap() != base {
		t.Fatalf("statusRecorder.Unwrap() did not return underlying ResponseWriter")
	}

	// O-M14: release-assets and runner log/artifact routes must get expanded limits.
	if got := apiRouteBodyLimit("/api/v1/repos/alice/demo/release-assets"); got != 512<<20 {
		t.Fatalf("release-assets limit = %d, want %d", got, 512<<20)
	}
	if got := apiRouteBodyLimit("/api/v1/repos/alice/demo/actions/runs/42/artifacts"); got != 64<<20 {
		t.Fatalf("runner artifacts limit = %d, want %d", got, 64<<20)
	}
	if got := apiRouteBodyLimit("/api/v1/repos/alice/demo/actions/runs/42/log"); got != 16<<20 {
		t.Fatalf("runner log limit = %d, want %d", got, 16<<20)
	}
}

func TestPass3MagicLinkInvalidatedOnEmailChangeAndOAuthVerifiedPersisted(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{})
	ctx := context.Background()

	// O-M3: CreateUser with EmailVerified=true persists email_verified & HasVerifiedEmail.
	u := &models.User{
		Username:      "oauth_verified",
		Email:         "verified@example.com",
		EmailVerified: true,
	}
	if err := srv.db.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	gotUser, err := srv.db.GetUserByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if !gotUser.EmailVerified || gotUser.EmailVerifiedAt == nil {
		t.Fatalf("expected persisted EmailVerified=true and EmailVerifiedAt!=nil, got %+v", gotUser)
	}
	hasVerified, err := srv.db.HasVerifiedEmail(ctx, u.ID)
	if err != nil || !hasVerified {
		t.Fatalf("expected HasVerifiedEmail=true for verified user without magic links, got %v, %v", hasVerified, err)
	}

	// O-H10: Changing email invalidates outstanding magic links so old link cannot verify new address.
	tok, _, err := srv.issueMagicLinkToken(ctx, gotUser)
	if err != nil {
		t.Fatalf("issueMagicLinkToken: %v", err)
	}
	if err := srv.db.UpdateUserProfile(ctx, gotUser.ID, gotUser.Username, "new-unowned@example.com"); err != nil {
		t.Fatalf("UpdateUserProfile: %v", err)
	}
	if _, err := srv.db.ConsumeMagicLinkToken(ctx, sha256Hex(tok), time.Now().UTC()); err == nil {
		t.Fatalf("expected outstanding magic link to be invalidated after email change")
	}
}

func TestPass3MergedPRCannotBeReopenedByStaleUpdate(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{})
	ctx := context.Background()

	u := &models.User{Username: "alice", Email: "alice@example.com"}
	if err := srv.db.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	repo := &models.Repository{OwnerUserID: &u.ID, OwnerName: "alice", Name: "demo", DefaultBranch: "main"}
	if err := srv.db.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	pr := &models.PullRequest{
		RepoID:       repo.ID,
		Title:        "feat",
		State:        models.PullRequestStateOpen,
		AuthorID:     u.ID,
		SourceBranch: "feat",
		TargetBranch: "main",
	}
	if err := srv.db.CreatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}
	// Simulate concurrent reader loading open PR before merge.
	stalePR := *pr

	// Merge marks PR terminal.
	now := time.Now().UTC()
	pr.State = models.PullRequestStateMerged
	pr.MergeCommit = "abc123"
	pr.MergedAt = &now
	if err := srv.db.UpdatePullRequest(ctx, pr); err != nil {
		t.Fatalf("merge UpdatePullRequest: %v", err)
	}

	// Stale title edit must fail instead of reopening PR or wiping MergeCommit.
	stalePR.Title = "edited title"
	if err := srv.db.UpdatePullRequest(ctx, &stalePR); err == nil {
		t.Fatalf("expected stale UpdatePullRequest against merged PR to fail")
	}
	after, err := srv.db.GetPullRequest(ctx, repo.ID, pr.Number)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != models.PullRequestStateMerged || after.MergeCommit != "abc123" {
		t.Fatalf("merged PR corrupted by stale update: %+v", after)
	}
}

func TestPass3MergeFileDirCollisionAndPrivateSSESessionCheck(t *testing.T) {
	srv := setupAdminTestServer(t, ServerOptions{})
	ctx := context.Background()

	// Verify validateUserSessionClaims accepts a real issued session token (O-H11).
	u := &models.User{Username: "sseuser", Email: "sse@example.com"}
	if err := srv.db.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	jwtTok, err := srv.issueUserSessionToken(ctx, u)
	if err != nil {
		t.Fatalf("issueUserSessionToken: %v", err)
	}
	claims, err := srv.authSvc.ValidateToken(jwtTok)
	if err != nil {
		t.Fatalf("ValidateToken: %v", err)
	}
	if status, msg := srv.validateUserSessionClaims(ctx, claims); status != http.StatusOK {
		t.Fatalf("validateUserSessionClaims rejected valid session: %d %s", status, msg)
	}

	// O-H3: File/directory collision during 3-way merge must be rejected as conflict.
	repo, err := srv.repoSvc.Create(ctx, u.ID, "collide", "", false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := srv.repoSvc.OpenStore(ctx, "sseuser", "collide")
	if err != nil {
		t.Fatal(err)
	}
	readmeBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("base\n")})
	baseTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "README.md", Mode: object.TreeModeFile, BlobHash: readmeBlob}}})
	baseCommit, _ := store.Objects.WriteCommit(&object.CommitObj{TreeHash: baseTree, Author: "a", Timestamp: 1, Message: "base"})

	// Target adds file "docs".
	docsFileBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("i am a file\n")})
	tgtTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "README.md", Mode: object.TreeModeFile, BlobHash: readmeBlob},
		{Name: "docs", Mode: object.TreeModeFile, BlobHash: docsFileBlob},
	}})
	tgtCommit, _ := store.Objects.WriteCommit(&object.CommitObj{TreeHash: tgtTree, Parents: []object.Hash{baseCommit}, Author: "a", Timestamp: 2, Message: "add docs file"})

	// Source adds directory "docs/guide.md".
	guideBlob, _ := store.Objects.WriteBlob(&object.Blob{Data: []byte("guide\n")})
	docsSubTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{{Name: "guide.md", Mode: object.TreeModeFile, BlobHash: guideBlob}}})
	srcTree, _ := store.Objects.WriteTree(&object.TreeObj{Entries: []object.TreeEntry{
		{Name: "README.md", Mode: object.TreeModeFile, BlobHash: readmeBlob},
		{Name: "docs", IsDir: true, Mode: object.TreeModeDir, SubtreeHash: docsSubTree},
	}})
	srcCommit, _ := store.Objects.WriteCommit(&object.CommitObj{TreeHash: srcTree, Parents: []object.Hash{baseCommit}, Author: "a", Timestamp: 3, Message: "add docs/guide.md"})

	_ = store.Refs.Set("heads/main", tgtCommit)
	_ = store.Refs.Set("heads/feat", srcCommit)

	pr, err := srv.prSvc.Create(ctx, repo.ID, u.ID, "collide", "", "feat", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	_, _, mergeErr := srv.prSvc.Merge(ctx, "sseuser", "collide", pr, "a", service.MergeOptions{})
	if mergeErr == nil || !strings.Contains(strings.ToLower(mergeErr.Error()), "conflict") {
		t.Fatalf("expected file/dir collision merge conflict, got: %v", mergeErr)
	}
	_ = bytes.NewReader(nil)
}
