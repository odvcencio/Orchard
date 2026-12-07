package service

import (
	"testing"
	"time"
)

func TestOpJobStore_CreateAndGet(t *testing.T) {
	store := NewOpJobStore(10 * time.Minute)

	job, _ := store.Create(42)
	if job.ID == "" {
		t.Fatal("expected non-empty job ID")
	}
	if job.Status != "queued" {
		t.Fatalf("expected status 'queued', got %q", job.Status)
	}
	if job.UserID != 42 {
		t.Fatalf("expected userID 42, got %d", job.UserID)
	}

	got, ok := store.Get(job.ID)
	if !ok {
		t.Fatal("expected to find job")
	}
	if got.ID != job.ID {
		t.Fatalf("expected ID %q, got %q", job.ID, got.ID)
	}
}

func TestOpJobStore_GetNotFound(t *testing.T) {
	store := NewOpJobStore(10 * time.Minute)
	_, ok := store.Get("nonexistent")
	if ok {
		t.Fatal("expected not found")
	}
}

func TestOpJobStore_UpdateStatus(t *testing.T) {
	store := NewOpJobStore(10 * time.Minute)
	job, _ := store.Create(1)

	store.SetRunning(job.ID, "writing blobs")
	got, _ := store.Get(job.ID)
	if got.Status != "running" || got.Step != "writing blobs" {
		t.Fatalf("expected running/writing blobs, got %s/%s", got.Status, got.Step)
	}

	store.SetCompleted(job.ID, map[string]any{"commit_hash": "abc123"})
	got, _ = store.Get(job.ID)
	if got.Status != "completed" {
		t.Fatalf("expected completed, got %s", got.Status)
	}
	result := got.Result.(map[string]any)
	if result["commit_hash"] != "abc123" {
		t.Fatalf("expected commit_hash abc123, got %v", result["commit_hash"])
	}
}

func TestOpJobStore_SetFailed(t *testing.T) {
	store := NewOpJobStore(10 * time.Minute)
	job, _ := store.Create(1)

	store.SetFailed(job.ID, "branch diverged", "conflict")
	got, _ := store.Get(job.ID)
	if got.Status != "failed" {
		t.Fatalf("expected failed, got %s", got.Status)
	}
	if got.Error != "branch diverged" || got.ErrorCode != "conflict" {
		t.Fatalf("unexpected error fields: %s / %s", got.Error, got.ErrorCode)
	}
}

func TestOpJobStore_TTLEviction(t *testing.T) {
	store := NewOpJobStore(1 * time.Millisecond)
	job, _ := store.Create(1)

	time.Sleep(5 * time.Millisecond)
	store.evictExpired()

	_, ok := store.Get(job.ID)
	if ok {
		t.Fatal("expected job to be evicted")
	}
}

func TestOpJobStore_UserOwnership(t *testing.T) {
	store := NewOpJobStore(10 * time.Minute)
	job, _ := store.Create(42)

	got, ok := store.GetForUser(job.ID, 99)
	if ok {
		t.Fatalf("user 99 should not see user 42's job, got %+v", got)
	}

	got, ok = store.GetForUser(job.ID, 42)
	if !ok {
		t.Fatal("user 42 should see their own job")
	}
}
