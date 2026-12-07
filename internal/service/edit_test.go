package service

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	gotstore "github.com/odvcencio/orchard/internal/graftstore"
)

func initTestRepo(t *testing.T) *gotstore.RepoStore {
	t.Helper()
	dir := t.TempDir()
	store, err := gotstore.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return store
}

func TestEditService_CreateCommit_SingleFile(t *testing.T) {
	store := initTestRepo(t)
	jobStore := NewOpJobStore(10 * time.Minute)
	svc := NewEditService(jobStore)

	content := base64.StdEncoding.EncodeToString([]byte("package main\n\nfunc main() {}\n"))

	req := CreateCommitRequest{
		Branch:  "main",
		Message: "initial commit",
		Author:  "test <test@test.com>",
		Changes: []FileChange{
			{Path: "main.go", Content: content, Action: "create"},
		},
	}

	jobID, err := svc.CreateCommit(context.Background(), store, req, 1)
	if err != nil {
		t.Fatalf("create commit: %v", err)
	}
	if jobID == "" {
		t.Fatal("expected non-empty job ID")
	}

	// Poll for completion
	var job OperationJob
	for i := 0; i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		j, ok := jobStore.Get(jobID)
		if ok && (j.Status == "completed" || j.Status == "failed") {
			job = j
			break
		}
	}

	if job.Status != "completed" {
		t.Fatalf("expected completed, got %s (error: %s)", job.Status, job.Error)
	}
	result, ok := job.Result.(CommitResult)
	if !ok {
		t.Fatalf("expected CommitResult, got %T", job.Result)
	}
	if result.CommitHash == "" {
		t.Fatal("expected non-empty commit hash")
	}
	if result.FilesChanged != 1 {
		t.Fatalf("expected 1 file changed, got %d", result.FilesChanged)
	}
}

func TestEditService_CreateCommit_CASConflict(t *testing.T) {
	store := initTestRepo(t)
	jobStore := NewOpJobStore(10 * time.Minute)
	svc := NewEditService(jobStore)

	// parent_hash that doesn't match anything (no ref exists)
	req := CreateCommitRequest{
		Branch:     "main",
		Message:    "will conflict",
		Author:     "test <test@test.com>",
		ParentHash: "0000000000000000000000000000000000000000000000000000000000000000",
		Changes: []FileChange{
			{Path: "x.go", Content: base64.StdEncoding.EncodeToString([]byte("x")), Action: "create"},
		},
	}

	_, err := svc.CreateCommit(context.Background(), store, req, 1)
	if err == nil {
		t.Fatal("expected CAS conflict error")
	}
}

func TestEditService_CreateBranch(t *testing.T) {
	store := initTestRepo(t)
	jobStore := NewOpJobStore(10 * time.Minute)
	svc := NewEditService(jobStore)

	// First create a commit on main
	content := base64.StdEncoding.EncodeToString([]byte("package main\n"))
	jobID, _ := svc.CreateCommit(context.Background(), store, CreateCommitRequest{
		Branch:  "main",
		Message: "init",
		Author:  "test <test@test.com>",
		Changes: []FileChange{{Path: "main.go", Content: content, Action: "create"}},
	}, 1)

	for i := 0; i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		j, _ := jobStore.Get(jobID)
		if j.Status == "completed" || j.Status == "failed" {
			break
		}
	}

	branchJobID, err := svc.CreateBranch(context.Background(), store, CreateBranchRequest{
		Name:      "feature/test",
		SourceRef: "main",
	}, 1)
	if err != nil {
		t.Fatalf("create branch: %v", err)
	}

	for i := 0; i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		j, _ := jobStore.Get(branchJobID)
		if j.Status == "completed" {
			result := j.Result.(BranchResult)
			if result.Name != "feature/test" {
				t.Fatalf("expected branch name feature/test, got %s", result.Name)
			}
			return
		}
		if j.Status == "failed" {
			t.Fatalf("branch creation failed: %s", j.Error)
		}
	}
	t.Fatal("branch creation timed out")
}
