package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/odvcencio/graft/pkg/object"
	"github.com/odvcencio/orchard/internal/models"
)

func TestEvaluateBranchUpdateGateBlocksProtectedBranchDeletion(t *testing.T) {
	ctx, prSvc, _, repo := setupPRMergeTestService(t)

	err := prSvc.UpsertBranchProtectionRule(ctx, &models.BranchProtectionRule{
		RepoID:            repo.ID,
		Branch:            "main",
		Enabled:           true,
		RequireApprovals:  true,
		RequiredApprovals: 1,
	})
	if err != nil {
		t.Fatalf("UpsertBranchProtectionRule: %v", err)
	}

	reasons, err := prSvc.EvaluateBranchUpdateGate(ctx, repo.ID, "main", object.Hash("abc"), "")
	if err != nil {
		t.Fatalf("EvaluateBranchUpdateGate: %v", err)
	}
	if len(reasons) == 0 {
		t.Fatal("expected protected branch deletion to be blocked")
	}
}

func TestMaterializeSourceTreeBlocksPathTraversal(t *testing.T) {
	_, _, store, _ := setupPRMergeTestService(t)
	blobHash, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package evil\n")})
	if err != nil {
		t.Fatal(err)
	}

	tmpDir, _, err := materializeSourceTree(store, []FileEntry{
		{Path: "../escaped.go", BlobHash: string(blobHash)},
	}, map[string]struct{}{"../escaped.go": {}})
	if err == nil {
		_ = os.RemoveAll(tmpDir)
		t.Fatal("expected materializeSourceTree to reject path traversal")
	}
}

func TestPRMergeRejectsBranchMoveAfterGateEvaluation(t *testing.T) {
	ctx, prSvc, store, repo := setupPRMergeTestService(t)
	mainCommit := writeMainCommit(t, store, "package main\n\nfunc Main() int { return 1 }\n", nil, "base", 1700000000)
	if err := store.Refs.Set("heads/main", mainCommit); err != nil {
		t.Fatal(err)
	}
	featBlob, err := store.Objects.WriteBlob(&object.Blob{Data: []byte("package main\n\nfunc Main() int { return 2 }\n")})
	if err != nil {
		t.Fatal(err)
	}
	featTree, err := store.Objects.WriteTree(&object.TreeObj{
		Entries: []object.TreeEntry{{Name: "main.go", BlobHash: featBlob}},
	})
	if err != nil {
		t.Fatal(err)
	}
	featCommit1, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  featTree,
		Parents:   []object.Hash{mainCommit},
		Author:    "alice",
		Timestamp: 1700000010,
		Message:   "feat 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/feat", featCommit1); err != nil {
		t.Fatal(err)
	}

	pr := &models.PullRequest{
		RepoID:       repo.ID,
		Number:       1,
		Title:        "Test PR",
		State:        models.PullRequestStateOpen,
		SourceBranch: "feat",
		TargetBranch: "main",
	}
	gate, err := prSvc.EvaluateMergeGate(ctx, repo.ID, pr)
	if err != nil || !gate.Allowed {
		t.Fatalf("EvaluateMergeGate: gate=%+v err=%v", gate, err)
	}
	if gate.SourceCommit != string(featCommit1) || gate.TargetCommit != string(mainCommit) {
		t.Fatalf("expected gate commits (%s, %s), got (%s, %s)", featCommit1, mainCommit, gate.SourceCommit, gate.TargetCommit)
	}

	// Simulate a concurrent push moving source branch after policy evaluation.
	featCommit2, err := store.Objects.WriteCommit(&object.CommitObj{
		TreeHash:  featTree,
		Parents:   []object.Hash{featCommit1},
		Author:    "alice",
		Timestamp: 1700000020,
		Message:   "sneaky commit",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/feat", featCommit2); err != nil {
		t.Fatal(err)
	}

	_, _, err = prSvc.Merge(ctx, "alice", "repo", pr, "alice", MergeOptions{
		Method:               MergeMethodStructural,
		ExpectedSourceCommit: object.Hash(gate.SourceCommit),
		ExpectedTargetCommit: object.Hash(gate.TargetCommit),
	})
	if err == nil {
		t.Fatal("expected Merge to fail when source branch moved after EvaluateMergeGate")
	}

	// Also test target branch move returns TargetBranchMovedError.
	if err := store.Refs.Set("heads/feat", featCommit1); err != nil {
		t.Fatal(err)
	}
	if err := store.Refs.Set("heads/main", featCommit2); err != nil {
		t.Fatal(err)
	}
	_, _, err = prSvc.Merge(ctx, "alice", "repo", pr, "alice", MergeOptions{
		Method:               MergeMethodStructural,
		ExpectedSourceCommit: object.Hash(gate.SourceCommit),
		ExpectedTargetCommit: object.Hash(gate.TargetCommit),
	})
	var moved *TargetBranchMovedError
	if !errors.As(err, &moved) {
		t.Fatalf("expected TargetBranchMovedError when target branch moved, got %v", err)
	}
}

func TestWebhookCreateRejectsPrivateAddressesByDefault(t *testing.T) {
	ctx := context.Background()
	webhookSvc := NewWebhookService(nil)

	for _, u := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://localhost:3000/hook",
		"http://10.0.0.5/hook",
	} {
		hook := &models.Webhook{RepoID: 1, URL: u, Active: true, Events: []string{"*"}}
		if err := webhookSvc.CreateWebhook(ctx, hook); err == nil {
			t.Errorf("expected CreateWebhook(%q) to be rejected by SSRF guard", u)
		}
	}
}

func TestLoadLanguageFromBlobRejectsDecompressionBomb(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	chunk := bytes.Repeat([]byte{'A'}, 1<<20) // 1 MiB
	for range 34 {                             // 34 MiB > 32 MiB cap
		if _, err := gz.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := loadLanguageFromBlob("bomb", buf.Bytes()); err == nil {
		t.Fatal("expected oversized gzip grammar blob to be rejected")
	}

	// Ensure storage path helper stays valid even with nested path.
	_ = filepath.Clean("unused")
}
