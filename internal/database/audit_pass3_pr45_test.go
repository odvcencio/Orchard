package database

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

func openPass3TestSQLiteDB(t *testing.T) (*SQLiteDB, *models.Repository) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "pass3.db")
	db, err := OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	u := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	repo := &models.Repository{
		OwnerUserID:   &u.ID,
		Name:          "demo",
		DefaultBranch: "main",
		StoragePath:   filepath.Join(t.TempDir(), "demo.got"),
	}
	if err := db.CreateRepository(ctx, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	return db, repo
}

func TestPass3LineageCompletionMarkerSeparatesPartialFromComplete(t *testing.T) {
	db, repo := openPass3TestSQLiteDB(t)
	ctx := context.Background()
	commitHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	// Partial write (no completion marker yet).
	if err := db.UpsertEntityIdentity(ctx, &models.EntityIdentity{
		RepoID:          repo.ID,
		StableID:        "ent-1",
		Name:            "Foo",
		DeclKind:        "function",
		FirstSeenCommit: commitHash,
		LastSeenCommit:  commitHash,
	}); err != nil {
		t.Fatalf("UpsertEntityIdentity: %v", err)
	}
	if err := db.SetEntityVersion(ctx, &models.EntityVersion{
		RepoID:     repo.ID,
		StableID:   "ent-1",
		CommitHash: commitHash,
		Path:       "main.go",
		EntityHash: "h1",
		BodyHash:   "b1",
		Name:       "Foo",
		DeclKind:   "function",
	}); err != nil {
		t.Fatalf("SetEntityVersion: %v", err)
	}

	hasAny, err := db.HasEntityVersionsForCommit(ctx, repo.ID, commitHash)
	if err != nil || !hasAny {
		t.Fatalf("expected HasEntityVersionsForCommit=true, got (%v, %v)", hasAny, err)
	}
	hasMarker, err := db.HasLineageCompleteMarker(ctx, repo.ID, commitHash)
	if err != nil || hasMarker {
		t.Fatalf("expected HasLineageCompleteMarker=false for partial commit, got (%v, %v)", hasMarker, err)
	}

	// Write completion marker and verify marker is hidden from list/count APIs.
	if err := db.UpsertEntityIdentity(ctx, &models.EntityIdentity{
		RepoID:          repo.ID,
		StableID:        LineageCompleteMarker,
		Name:            LineageCompleteMarker,
		DeclKind:        "marker",
		FirstSeenCommit: commitHash,
		LastSeenCommit:  commitHash,
	}); err != nil {
		t.Fatalf("UpsertEntityIdentity marker: %v", err)
	}
	if err := db.SetEntityVersion(ctx, &models.EntityVersion{
		RepoID:     repo.ID,
		StableID:   LineageCompleteMarker,
		CommitHash: commitHash,
		Path:       "",
		EntityHash: LineageCompleteMarker,
		Name:       LineageCompleteMarker,
		DeclKind:   "marker",
	}); err != nil {
		t.Fatalf("SetEntityVersion marker: %v", err)
	}

	hasMarker, err = db.HasLineageCompleteMarker(ctx, repo.ID, commitHash)
	if err != nil || !hasMarker {
		t.Fatalf("expected HasLineageCompleteMarker=true after marker write, got (%v, %v)", hasMarker, err)
	}
	list, err := db.ListEntityVersionsByCommit(ctx, repo.ID, commitHash)
	if err != nil {
		t.Fatalf("ListEntityVersionsByCommit: %v", err)
	}
	if len(list) != 1 || list[0].StableID != "ent-1" {
		t.Fatalf("expected marker filtered from ListEntityVersionsByCommit, got %+v", list)
	}
	count, err := db.CountEntityVersionsByCommitFiltered(ctx, repo.ID, commitHash, "", "", "")
	if err != nil || count != 1 {
		t.Fatalf("expected marker filtered from CountEntityVersionsByCommitFiltered, got (%d, %v)", count, err)
	}
}

func TestPass3IndexingJobAttemptFencingRejectsStaleWorker(t *testing.T) {
	db, repo := openPass3TestSQLiteDB(t)
	ctx := context.Background()

	job := &models.IndexingJob{
		RepoID:      repo.ID,
		CommitHash:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		JobType:     models.IndexJobTypeCommitIndex,
		MaxAttempts: 3,
	}
	if err := db.EnqueueIndexingJob(ctx, job); err != nil {
		t.Fatalf("EnqueueIndexingJob: %v", err)
	}
	claimed, err := db.ClaimIndexingJob(ctx)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimIndexingJob: (%v, %v)", claimed, err)
	}
	if claimed.AttemptCount != 1 {
		t.Fatalf("expected attempt_count=1, got %d", claimed.AttemptCount)
	}

	// Simulate lease expiry & reclaim by attempt 2.
	stale := sqliteTimestamp(time.Now().UTC().Add(-20 * time.Minute))
	if _, err := db.db.ExecContext(ctx, `UPDATE indexing_jobs SET started_at = ? WHERE id = ?`, stale, claimed.ID); err != nil {
		t.Fatalf("backdate started_at: %v", err)
	}
	reclaimed, err := db.ClaimIndexingJob(ctx)
	if err != nil || reclaimed == nil || reclaimed.AttemptCount != 2 {
		t.Fatalf("expected reclaimed attempt_count=2, got (%+v, %v)", reclaimed, err)
	}

	// Stale worker #1 must be fenced out.
	staleCtx := WithExpectedJobAttempt(ctx, 1)
	if err := db.CompleteIndexingJob(staleCtx, claimed.ID, models.IndexJobCompleted, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected stale worker CompleteIndexingJob to return sql.ErrNoRows, got %v", err)
	}

	// Current worker #2 succeeds.
	freshCtx := WithExpectedJobAttempt(ctx, 2)
	if err := db.CompleteIndexingJob(freshCtx, reclaimed.ID, models.IndexJobCompleted, ""); err != nil {
		t.Fatalf("expected current worker CompleteIndexingJob to succeed, got %v", err)
	}
}

func TestPass3WebhookDeliveryJobAttemptFencingRejectsStaleWorker(t *testing.T) {
	db, repo := openPass3TestSQLiteDB(t)
	ctx := context.Background()

	wh := &models.Webhook{
		RepoID: repo.ID,
		URL:    "https://example.com/hook",
		Secret: "s3cr3t",
		Events: []string{"push"},
		Active: true,
	}
	if err := db.CreateWebhook(ctx, wh); err != nil {
		t.Fatalf("CreateWebhook: %v", err)
	}
	job := &models.WebhookDeliveryJob{
		RepoID:        repo.ID,
		WebhookID:     wh.ID,
		Event:         "push",
		DeliveryUID:   "uid-pass3-1",
		RequestBody:   `{"ok":true}`,
		Status:        "queued",
		MaxAttempts:   3,
		NextAttemptAt: time.Now().UTC().Add(-time.Second),
	}
	if err := db.EnqueueWebhookDeliveryJob(ctx, job); err != nil {
		t.Fatalf("EnqueueWebhookDeliveryJob: %v", err)
	}

	claimed, err := db.ClaimWebhookDeliveryJob(ctx, time.Now().UTC())
	if err != nil || claimed == nil || claimed.AttemptCount != 1 {
		t.Fatalf("expected claimed attempt_count=1, got (%+v, %v)", claimed, err)
	}

	// Backdate started_at so another worker reclaims attempt 2.
	stale := time.Now().UTC().Add(-15 * time.Minute)
	if _, err := db.db.ExecContext(ctx, `UPDATE webhook_delivery_jobs SET started_at = ? WHERE id = ?`, stale, claimed.ID); err != nil {
		t.Fatalf("backdate webhook started_at: %v", err)
	}
	reclaimed, err := db.ClaimWebhookDeliveryJob(ctx, time.Now().UTC())
	if err != nil || reclaimed == nil || reclaimed.AttemptCount != 2 {
		t.Fatalf("expected reclaimed attempt_count=2, got (%+v, %v)", reclaimed, err)
	}

	// Stale worker #1 cannot complete or requeue.
	if err := db.CompleteWebhookDeliveryJob(ctx, claimed.ID, 1, "delivered", "", time.Now().UTC()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected stale CompleteWebhookDeliveryJob sql.ErrNoRows, got %v", err)
	}
	if err := db.RequeueWebhookDeliveryJob(ctx, claimed.ID, 1, "timeout", time.Now().UTC()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected stale RequeueWebhookDeliveryJob sql.ErrNoRows, got %v", err)
	}

	// Worker #2 succeeds.
	if err := db.CompleteWebhookDeliveryJob(ctx, reclaimed.ID, 2, "delivered", "", time.Now().UTC()); err != nil {
		t.Fatalf("expected fresh CompleteWebhookDeliveryJob to succeed, got %v", err)
	}
}
