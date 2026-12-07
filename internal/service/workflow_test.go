package service

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

func TestUpsertPRCheckRunSyncsWorkflowHistory(t *testing.T) {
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

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repos"))
	if _, err := repoSvc.Create(ctx, user.ID, "repo", "", false); err != nil {
		t.Fatal(err)
	}
	repo, err := db.GetRepository(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}
	pr := &models.PullRequest{
		RepoID:       repo.ID,
		Title:        "workflow sync",
		Body:         "",
		State:        models.PullRequestStateOpen,
		AuthorID:     user.ID,
		SourceBranch: "feature",
		TargetBranch: "main",
	}
	if err := db.CreatePullRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}

	prSvc := NewPRService(db, repoSvc, NewBrowseService(repoSvc))
	run := &models.PRCheckRun{
		PRID:       pr.ID,
		Name:       "ci/build",
		Status:     "completed",
		Conclusion: "success",
		HeadCommit: "abc123",
	}
	if err := prSvc.UpsertPRCheckRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	runs, err := db.ListWorkflowRunsPage(ctx, repo.ID, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected 1 workflow run, got %d", len(runs))
	}
	if runs[0].Trigger != WorkflowTriggerCheckRun {
		t.Fatalf("unexpected trigger: %+v", runs[0])
	}
	if runs[0].WorkflowName != "ci/build" {
		t.Fatalf("unexpected workflow name: %+v", runs[0])
	}
	if runs[0].Conclusion != "success" {
		t.Fatalf("unexpected workflow conclusion: %+v", runs[0])
	}
	if runs[0].PRID == nil || *runs[0].PRID != pr.ID {
		t.Fatalf("expected workflow run to reference PR %d, got %+v", pr.ID, runs[0].PRID)
	}

	run.Status = "completed"
	run.Conclusion = "failure"
	run.HeadCommit = "def456"
	if err := prSvc.UpsertPRCheckRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	runs, err = db.ListWorkflowRunsPage(ctx, repo.ID, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected 1 workflow run after upsert, got %d", len(runs))
	}
	if runs[0].Conclusion != "failure" || runs[0].HeadCommit != "def456" {
		t.Fatalf("expected workflow run update to persist, got %+v", runs[0])
	}
}

func TestWorkflowRunLogsAndArtifactsPersist(t *testing.T) {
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

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repoSvc := NewRepoService(db, filepath.Join(tmpDir, "repos"))
	if _, err := repoSvc.Create(ctx, user.ID, "repo", "", false); err != nil {
		t.Fatal(err)
	}
	repo, err := db.GetRepository(ctx, "alice", "repo")
	if err != nil {
		t.Fatal(err)
	}

	prSvc := NewPRService(db, repoSvc, NewBrowseService(repoSvc))
	workflow := &models.RepoWorkflow{
		RepoID:              repo.ID,
		Name:                "Build",
		Slug:                "build",
		Enabled:             true,
		AllowManualDispatch: true,
		DefaultRef:          "main",
		CreatedByUserID:     user.ID,
	}
	if err := prSvc.CreateRepoWorkflow(ctx, workflow); err != nil {
		t.Fatal(err)
	}
	run, err := prSvc.DispatchWorkflow(ctx, workflow, user.ID, "main")
	if err != nil {
		t.Fatal(err)
	}

	if err := prSvc.UpdateWorkflowRunLog(ctx, repo.ID, run.ID, "runner log contents"); err != nil {
		t.Fatal(err)
	}

	artifact, err := prSvc.UploadWorkflowRunArtifact(ctx, repo, run.ID, "workflow-artifact.txt", "text/plain", bytes.NewBufferString("artifact payload"), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.ID == 0 || artifact.RunID != run.ID {
		t.Fatalf("unexpected artifact metadata: %+v", artifact)
	}

	detail, err := prSvc.GetWorkflowRunDetail(ctx, repo.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.LogText != "runner log contents" {
		t.Fatalf("unexpected log text: %q", detail.LogText)
	}
	if len(detail.Artifacts) != 1 || detail.Artifacts[0].ID != artifact.ID {
		t.Fatalf("unexpected artifacts: %+v", detail.Artifacts)
	}

	openedArtifact, file, err := prSvc.OpenWorkflowRunArtifact(ctx, repo, run.ID, artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if openedArtifact.ID != artifact.ID {
		t.Fatalf("unexpected opened artifact: %+v", openedArtifact)
	}
	payload, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "artifact payload" {
		t.Fatalf("unexpected artifact contents: %q", string(payload))
	}
}
