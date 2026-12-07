package database

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

func TestSQLiteJobLeaseRecovery(t *testing.T) {
	ctx := context.Background()
	db, err := OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	user := &models.User{Username: "alice", Email: "alice@example.com", PasswordHash: "x"}
	if err := db.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	repo := &models.Repository{OwnerUserID: &user.ID, Name: "repo", DefaultBranch: "main", StoragePath: "/tmp/repo"}
	if err := db.CreateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}

	// 1. Indexing job lease expiry recovery.
	job := &models.IndexingJob{
		RepoID:        repo.ID,
		CommitHash:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		JobType:       models.IndexJobTypeCommitIndex,
		MaxAttempts:   3,
		NextAttemptAt: time.Now().UTC().Add(-time.Minute),
	}
	if err := db.EnqueueIndexingJob(ctx, job); err != nil {
		t.Fatalf("EnqueueIndexingJob: %v", err)
	}
	claimed, err := db.ClaimIndexingJob(ctx)
	if err != nil || claimed == nil {
		t.Fatalf("first ClaimIndexingJob: job=%v err=%v", claimed, err)
	}
	// Backdate started_at by 15 minutes to simulate a crashed worker.
	stale := sqliteTimestamp(time.Now().UTC().Add(-15 * time.Minute))
	if _, err := db.db.ExecContext(ctx, `UPDATE indexing_jobs SET started_at = ? WHERE id = ?`, stale, claimed.ID); err != nil {
		t.Fatalf("backdate indexing_jobs: %v", err)
	}

	reclaimed, err := db.ClaimIndexingJob(ctx)
	if err != nil || reclaimed == nil || reclaimed.ID != claimed.ID || reclaimed.AttemptCount != 2 {
		t.Fatalf("expected stale indexing job to be reclaimed with attempt_count=2, got job=%+v err=%v", reclaimed, err)
	}

	// Simulate exhaustion (attempt_count == max_attempts) + stale lease -> fails cleanly.
	if _, err := db.db.ExecContext(ctx, `UPDATE indexing_jobs SET started_at = ?, attempt_count = max_attempts WHERE id = ?`, stale, claimed.ID); err != nil {
		t.Fatal(err)
	}
	none, err := db.ClaimIndexingJob(ctx)
	if err != nil || none != nil {
		t.Fatalf("expected exhausted stale job not to be reclaimed, got job=%+v err=%v", none, err)
	}
	var finalStatus string
	if err := db.db.QueryRowContext(ctx, `SELECT status FROM indexing_jobs WHERE id = ?`, claimed.ID).Scan(&finalStatus); err != nil {
		t.Fatal(err)
	}
	if finalStatus != string(models.IndexJobFailed) {
		t.Fatalf("expected exhausted stale job status=failed, got %q", finalStatus)
	}

	// 2. Webhook delivery job lease expiry recovery.
	hook := &models.Webhook{RepoID: repo.ID, URL: "https://example.com/hook", EventsCSV: "*", Active: true}
	if err := db.CreateWebhook(ctx, hook); err != nil {
		t.Fatalf("CreateWebhook: %v", err)
	}
	now := time.Now().UTC()
	wjob := &models.WebhookDeliveryJob{
		RepoID:        repo.ID,
		WebhookID:     hook.ID,
		Event:         "push",
		DeliveryUID:   "deliv-1",
		RequestBody:   `{"ok":true}`,
		Status:        "queued",
		MaxAttempts:   3,
		NextAttemptAt: now.Add(-time.Minute),
	}
	if err := db.EnqueueWebhookDeliveryJob(ctx, wjob); err != nil {
		t.Fatalf("EnqueueWebhookDeliveryJob: %v", err)
	}
	wClaimed, err := db.ClaimWebhookDeliveryJob(ctx, now)
	if err != nil || wClaimed == nil {
		t.Fatalf("first ClaimWebhookDeliveryJob: job=%v err=%v", wClaimed, err)
	}
	// Advance clock 15m -> stale in_progress webhook job should be reclaimed!
	wReclaimed, err := db.ClaimWebhookDeliveryJob(ctx, now.Add(15*time.Minute))
	if err != nil || wReclaimed == nil || wReclaimed.ID != wClaimed.ID {
		t.Fatalf("expected stale webhook job to be reclaimed, got job=%+v err=%v", wReclaimed, err)
	}
}
