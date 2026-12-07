package gitinterop

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/graftstore"
	"github.com/odvcencio/orchard/internal/models"
)

func TestEnsureGitMappingAndPushMirrorToRemote(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Source Orchard DB + store (simulating Graft-pushed commits with NO prior Git hash mappings).
	srcDB, err := database.OpenSQLite(filepath.Join(tmp, "src.db"))
	if err != nil {
		t.Fatalf("open src db: %v", err)
	}
	defer srcDB.Close()
	if err := srcDB.Migrate(ctx); err != nil {
		t.Fatalf("migrate src db: %v", err)
	}

	srcStore, err := gotstore.Open(filepath.Join(tmp, "src-repo"))
	if err != nil {
		t.Fatalf("open src store: %v", err)
	}

	// Destination Git Smart HTTP remote (backed by another Orchard SmartHTTPHandler).
	dstDB, err := database.OpenSQLite(filepath.Join(tmp, "dst.db"))
	if err != nil {
		t.Fatalf("open dst db: %v", err)
	}
	defer dstDB.Close()
	if err := dstDB.Migrate(ctx); err != nil {
		t.Fatalf("migrate dst db: %v", err)
	}

	dstStore, err := gotstore.Open(filepath.Join(tmp, "dst-repo"))
	if err != nil {
		t.Fatalf("open dst store: %v", err)
	}

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := srcDB.CreateUser(ctx, user); err != nil {
		t.Fatalf("create src user: %v", err)
	}
	srcRepo := &models.Repository{OwnerUserID: &user.ID, Name: "demo", DefaultBranch: "main"}
	if err := srcDB.CreateRepository(ctx, srcRepo); err != nil {
		t.Fatalf("create src repo: %v", err)
	}

	dstUser := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := dstDB.CreateUser(ctx, dstUser); err != nil {
		t.Fatalf("create dst user: %v", err)
	}
	dstRepo := &models.Repository{OwnerUserID: &dstUser.ID, Name: "demo", DefaultBranch: "main"}
	if err := dstDB.CreateRepository(ctx, dstRepo); err != nil {
		t.Fatalf("create dst repo: %v", err)
	}

	// Write a Graft-only commit directly into srcStore (no git hash mappings!).
	blobHash, err := srcStore.Objects.WriteBlob(&object.Blob{Data: []byte("hello mirror\n")})
	if err != nil {
		t.Fatalf("write blob: %v", err)
	}
	treeHash, err := srcStore.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "README.md", IsDir: false, BlobHash: blobHash},
		},
	})
	if err != nil {
		t.Fatalf("write tree: %v", err)
	}
	commitHash, err := srcStore.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  treeHash,
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000000,
		Message:   "initial graft commit\n",
	})
	if err != nil {
		t.Fatalf("write commit: %v", err)
	}
	if err := srcStore.Refs.Set("heads/main", commitHash); err != nil {
		t.Fatalf("set ref: %v", err)
	}

	// Verify InfoRefs lazily maps the Graft-only commit so git ls-remote sees refs/heads/main!
	srcHandler := NewSmartHTTPHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) { return srcStore, nil },
		srcDB,
		func(ctx context.Context, owner, repo string) (int64, error) { return srcRepo.ID, nil },
		nil,
		nil,
	)
	var infoBuf bytes.Buffer
	if err := srcHandler.backend.InfoRefs(ctx, repoIDString("alice", "demo"), "git-upload-pack", &infoBuf); err != nil {
		t.Fatalf("InfoRefs: %v", err)
	}
	if !strings.Contains(infoBuf.String(), "refs/heads/main") {
		t.Fatalf("expected lazily mapped refs/heads/main in InfoRefs output, got: %q", infoBuf.String())
	}

	// Spin up destination Smart HTTP server.
	dstHandler := NewSmartHTTPHandler(
		func(owner, repo string) (*gotstore.RepoStore, error) { return dstStore, nil },
		dstDB,
		func(ctx context.Context, owner, repo string) (int64, error) { return dstRepo.ID, nil },
		nil,
		nil,
	)
	mux := http.NewServeMux()
	dstHandler.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	remoteURL := ts.URL + "/git/alice/demo.git"

	// 1. Initial push mirror should transfer commit + tree + blob.
	stats, err := PushMirrorToRemote(ctx, srcStore, srcDB, srcRepo.ID, remoteURL, "test-token", ts.Client())
	if err != nil {
		t.Fatalf("initial PushMirrorToRemote: %v", err)
	}
	if stats.UpToDate || stats.RefsUpdated != 1 || stats.ObjectsPushed < 3 {
		t.Fatalf("unexpected initial push stats: %+v", stats)
	}

	// Confirm dstStore now has heads/main!
	dstRef, err := dstStore.Refs.Get("heads/main")
	if err != nil || dstRef == "" {
		t.Fatalf("expected dst heads/main to exist, err=%v ref=%q", err, dstRef)
	}

	// 2. Second sync with no new commits should be a clean UpToDate no-op.
	stats2, err := PushMirrorToRemote(ctx, srcStore, srcDB, srcRepo.ID, remoteURL, "test-token", ts.Client())
	if err != nil {
		t.Fatalf("second PushMirrorToRemote: %v", err)
	}
	if !stats2.UpToDate || stats2.ObjectsPushed != 0 {
		t.Fatalf("expected UpToDate no-op on second sync, got: %+v", stats2)
	}

	// 3. Add a second commit and verify incremental push sends only new objects!
	blob2, _ := srcStore.Objects.WriteBlob(&object.Blob{Data: []byte("second version\n")})
	tree2, _ := srcStore.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{
			{Name: "README.md", IsDir: false, BlobHash: blob2},
		},
	})
	commit2, _ := srcStore.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  tree2,
		Parents:   []object.Hash{commitHash},
		Author:    "Alice <alice@example.com>",
		Timestamp: 1700000100,
		Message:   "second commit\n",
	})
	if err := srcStore.Refs.Set("heads/main", commit2); err != nil {
		t.Fatalf("set ref 2: %v", err)
	}

	stats3, err := PushMirrorToRemote(ctx, srcStore, srcDB, srcRepo.ID, remoteURL, "test-token", ts.Client())
	if err != nil {
		t.Fatalf("incremental PushMirrorToRemote: %v", err)
	}
	if stats3.UpToDate || stats3.RefsUpdated != 1 || stats3.ObjectsPushed != 3 {
		t.Fatalf("expected incremental push of 3 objects, got: %+v", stats3)
	}
}
