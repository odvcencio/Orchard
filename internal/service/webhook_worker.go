package service

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/models"
)

// WebhookWorker processes webhook delivery jobs independently of the API server.
type WebhookWorker struct {
	db     database.DB
	client *http.Client
	svc    *WebhookService
}

func NewWebhookWorker(db database.DB) *WebhookWorker {
	return &WebhookWorker{db: db, client: &http.Client{Timeout: 10 * time.Second}}
}

// NewWebhookWorkerWithService shares an initialized WebhookService (including its PQC signing key).
func NewWebhookWorkerWithService(db database.DB, svc *WebhookService) *WebhookWorker {
	client := &http.Client{Timeout: 10 * time.Second}
	if svc != nil && svc.client != nil {
		client = svc.client
	}
	return &WebhookWorker{db: db, client: client, svc: svc}
}

func (w *WebhookWorker) ProcessNextDeliveryJob(ctx context.Context) (bool, error) {
	job, err := w.db.ClaimWebhookDeliveryJob(ctx, time.Now().UTC())
	if err != nil {
		return false, err
	}
	if job == nil {
		return false, nil
	}
	w.processClaimedDeliveryJob(ctx, job)
	return true, nil
}

func (w *WebhookWorker) processClaimedDeliveryJob(ctx context.Context, job *models.WebhookDeliveryJob) {
	jobCtx := ctx
	if job.TenantID != "" {
		jobCtx = database.WithTenantID(jobCtx, job.TenantID)
	}

	hook, err := w.db.GetWebhook(jobCtx, job.RepoID, job.WebhookID)
	attempt := job.AttemptCount
	if attempt <= 0 {
		attempt = 1
	}
	if err != nil {
		w.finalizeFailedDeliveryJob(jobCtx, job, attempt, fmt.Errorf("load webhook: %w", err))
		return
	}

	svc := w.svc
	if svc == nil {
		svc = &WebhookService{db: w.db, client: w.client}
	}
	_, err = svc.deliverAttempt(jobCtx, hook, job.Event, []byte(job.RequestBody), job.DeliveryUID, attempt, job.RedeliveryOfID)
	if err == nil {
		if completeErr := w.db.CompleteWebhookDeliveryJob(jobCtx, job.ID, attempt, webhookJobStatusDelivered, "", time.Now().UTC()); completeErr != nil {
			slog.Error("complete webhook delivery job", "job_id", job.ID, "error", completeErr)
		}
		return
	}

	if attempt < job.MaxAttempts {
		nextAttemptAt := time.Now().UTC().Add(webhookRetryDelay(attempt))
		if retryErr := w.db.RequeueWebhookDeliveryJob(jobCtx, job.ID, attempt, err.Error(), nextAttemptAt); retryErr != nil {
			slog.Error("requeue webhook delivery job", "job_id", job.ID, "error", retryErr)
		}
		return
	}

	w.finalizeFailedDeliveryJob(jobCtx, job, attempt, err)
}

func (w *WebhookWorker) finalizeFailedDeliveryJob(ctx context.Context, job *models.WebhookDeliveryJob, attemptCount int, err error) {
	if completeErr := w.db.CompleteWebhookDeliveryJob(ctx, job.ID, attemptCount, webhookJobStatusFailed, err.Error(), time.Now().UTC()); completeErr != nil {
		slog.Error("fail webhook delivery job", "job_id", job.ID, "error", completeErr)
	}
	slog.Error("webhook delivery failed",
		"job_id", job.ID,
		"webhook_id", job.WebhookID,
		"repo_id", job.RepoID,
		"event", job.Event,
		"error", err,
	)
}
