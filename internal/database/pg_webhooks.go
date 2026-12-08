package database

import (
	"context"
	"database/sql"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Webhooks ---

func (p *PostgresDB) CreateWebhook(ctx context.Context, hook *models.Webhook) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO repo_webhooks (repo_id, url, secret, events_csv, active, tenant_id)
		 SELECT r.id, $2, $3, $4, $5, $6
		 FROM repositories r
		 WHERE r.id = $1 AND r.tenant_id = $6
		 RETURNING id, created_at, updated_at`,
		hook.RepoID, hook.URL, hook.Secret, hook.EventsCSV, hook.Active, tenantID).
		Scan(&hook.ID, &hook.CreatedAt, &hook.UpdatedAt)
}

func (p *PostgresDB) GetWebhook(ctx context.Context, repoID, webhookID int64) (*models.Webhook, error) {
	tenantID := tenantIDForContext(ctx)
	hook := &models.Webhook{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, url, secret, events_csv, active, created_at, updated_at
		 FROM repo_webhooks
		 WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`, repoID, webhookID, tenantID).
		Scan(&hook.ID, &hook.RepoID, &hook.URL, &hook.Secret, &hook.EventsCSV, &hook.Active, &hook.CreatedAt, &hook.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return hook, nil
}

func (p *PostgresDB) ListWebhooks(ctx context.Context, repoID int64) ([]models.Webhook, error) {
	return p.ListWebhooksPage(ctx, repoID, 1<<30, 0)
}

func (p *PostgresDB) ListWebhooksPage(ctx context.Context, repoID int64, limit, offset int) ([]models.Webhook, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, url, secret, events_csv, active, created_at, updated_at
		 FROM repo_webhooks
		 WHERE repo_id = $1 AND tenant_id = $2
		 ORDER BY id DESC
		 LIMIT $3 OFFSET $4`, repoID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hooks []models.Webhook
	for rows.Next() {
		var hook models.Webhook
		if err := rows.Scan(&hook.ID, &hook.RepoID, &hook.URL, &hook.Secret, &hook.EventsCSV, &hook.Active, &hook.CreatedAt, &hook.UpdatedAt); err != nil {
			return nil, err
		}
		hooks = append(hooks, hook)
	}
	return hooks, rows.Err()
}

func (p *PostgresDB) DeleteWebhook(ctx context.Context, repoID, webhookID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`DELETE FROM repo_webhooks WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`, repoID, webhookID, tenantID)
	return err
}

func (p *PostgresDB) CreateWebhookDelivery(ctx context.Context, delivery *models.WebhookDelivery) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO webhook_deliveries (
			 repo_id, webhook_id, event, delivery_uid, attempt, status_code, success, error, request_body, response_body, duration_ms, redelivery_of_id, tenant_id
		 )
		 SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
		 WHERE EXISTS (
			 SELECT 1
			 FROM repo_webhooks h
			 WHERE h.repo_id = $1
				AND h.id = $2
				AND h.tenant_id = $13
		 )
		 RETURNING id, created_at`,
		delivery.RepoID, delivery.WebhookID, delivery.Event, delivery.DeliveryUID, delivery.Attempt, delivery.StatusCode,
		delivery.Success, delivery.Error, delivery.RequestBody, delivery.ResponseBody, delivery.DurationMS, delivery.RedeliveryOfID, tenantID).
		Scan(&delivery.ID, &delivery.CreatedAt)
}

func (p *PostgresDB) GetWebhookDelivery(ctx context.Context, repoID, webhookID, deliveryID int64) (*models.WebhookDelivery, error) {
	tenantID := tenantIDForContext(ctx)
	d := &models.WebhookDelivery{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, webhook_id, event, delivery_uid, attempt, status_code, success, error, request_body, response_body, duration_ms, redelivery_of_id, created_at
		 FROM webhook_deliveries
		 WHERE repo_id = $1 AND webhook_id = $2 AND id = $3 AND tenant_id = $4`,
		repoID, webhookID, deliveryID, tenantID).
		Scan(&d.ID, &d.RepoID, &d.WebhookID, &d.Event, &d.DeliveryUID, &d.Attempt, &d.StatusCode, &d.Success, &d.Error,
			&d.RequestBody, &d.ResponseBody, &d.DurationMS, &d.RedeliveryOfID, &d.CreatedAt)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (p *PostgresDB) ListWebhookDeliveries(ctx context.Context, repoID, webhookID int64) ([]models.WebhookDelivery, error) {
	return p.ListWebhookDeliveriesPage(ctx, repoID, webhookID, 1<<30, 0)
}

func (p *PostgresDB) ListWebhookDeliveriesPage(ctx context.Context, repoID, webhookID int64, limit, offset int) ([]models.WebhookDelivery, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, webhook_id, event, delivery_uid, attempt, status_code, success, error, request_body, response_body, duration_ms, redelivery_of_id, created_at
		 FROM webhook_deliveries
		 WHERE repo_id = $1 AND webhook_id = $2 AND tenant_id = $3
		 ORDER BY id DESC
		 LIMIT $4 OFFSET $5`, repoID, webhookID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deliveries []models.WebhookDelivery
	for rows.Next() {
		var d models.WebhookDelivery
		if err := rows.Scan(&d.ID, &d.RepoID, &d.WebhookID, &d.Event, &d.DeliveryUID, &d.Attempt, &d.StatusCode, &d.Success, &d.Error,
			&d.RequestBody, &d.ResponseBody, &d.DurationMS, &d.RedeliveryOfID, &d.CreatedAt); err != nil {
			return nil, err
		}
		deliveries = append(deliveries, d)
	}
	return deliveries, rows.Err()
}

func (p *PostgresDB) EnqueueWebhookDeliveryJob(ctx context.Context, job *models.WebhookDeliveryJob) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO webhook_delivery_jobs (
			 repo_id, webhook_id, tenant_id, event, delivery_uid, request_body, redelivery_of_id, status, attempt_count, max_attempts, last_error, next_attempt_at
		 )
		 SELECT h.repo_id, h.id, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
		 FROM repo_webhooks h
		 WHERE h.repo_id = $1 AND h.id = $2 AND h.tenant_id = $3
		 RETURNING id, created_at, updated_at`,
		job.RepoID, job.WebhookID, tenantID, job.Event, job.DeliveryUID, job.RequestBody, job.RedeliveryOfID,
		job.Status, job.AttemptCount, job.MaxAttempts, job.LastError, job.NextAttemptAt,
	).Scan(&job.ID, &job.CreatedAt, &job.UpdatedAt)
}

func (p *PostgresDB) ClaimWebhookDeliveryJob(ctx context.Context, now time.Time) (*models.WebhookDeliveryJob, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	staleBefore := now.Add(-webhookJobLeaseTimeout)

	_, _ = tx.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = 'failed', last_error = 'worker lease expired', completed_at = $1, updated_at = NOW()
		 WHERE status = 'in_progress' AND started_at IS NOT NULL AND started_at <= $2 AND attempt_count >= max_attempts`,
		now, staleBefore,
	)

	job := &models.WebhookDeliveryJob{}
	err = tx.QueryRowContext(ctx,
		`WITH next_job AS (
			 SELECT id
			 FROM webhook_delivery_jobs
			 WHERE (status = 'queued' AND next_attempt_at <= $1)
			    OR (status = 'in_progress' AND started_at IS NOT NULL AND started_at <= $2 AND attempt_count < max_attempts)
			 ORDER BY next_attempt_at, id
			 FOR UPDATE SKIP LOCKED
			 LIMIT 1
		 )
		 UPDATE webhook_delivery_jobs j
		 SET status = 'in_progress', attempt_count = j.attempt_count + 1, started_at = $1, updated_at = NOW()
		 FROM next_job
		 WHERE j.id = next_job.id
		 RETURNING j.id, j.repo_id, j.webhook_id, j.tenant_id, j.event, j.delivery_uid, j.request_body, j.redelivery_of_id, j.status, j.attempt_count, j.max_attempts, j.last_error, j.next_attempt_at, j.created_at, j.updated_at, j.started_at, j.completed_at`,
		now, staleBefore,
	).Scan(
		&job.ID,
		&job.RepoID,
		&job.WebhookID,
		&job.TenantID,
		&job.Event,
		&job.DeliveryUID,
		&job.RequestBody,
		&job.RedeliveryOfID,
		&job.Status,
		&job.AttemptCount,
		&job.MaxAttempts,
		&job.LastError,
		&job.NextAttemptAt,
		&job.CreatedAt,
		&job.UpdatedAt,
		&job.StartedAt,
		&job.CompletedAt,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

func (p *PostgresDB) CompleteWebhookDeliveryJob(ctx context.Context, jobID int64, attemptCount int, status, lastError string, completedAt time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = $1, attempt_count = $2, last_error = $3, completed_at = $4, updated_at = NOW()
		 WHERE id = $5 AND status = 'in_progress' AND attempt_count = $2`,
		status,
		attemptCount,
		lastError,
		completedAt,
		jobID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) RequeueWebhookDeliveryJob(ctx context.Context, jobID int64, attemptCount int, lastError string, nextAttemptAt time.Time) error {
	res, err := p.db.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = 'queued', attempt_count = $1, last_error = $2, next_attempt_at = $3, started_at = NULL, updated_at = NOW()
		 WHERE id = $4 AND status = 'in_progress' AND attempt_count = $1`,
		attemptCount,
		lastError,
		nextAttemptAt,
		jobID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) CreateInterestSignup(ctx context.Context, signup *models.InterestSignup) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO interest_signups (email, name, company, message, source, tenant_id)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING id, created_at`,
		signup.Email, signup.Name, signup.Company, signup.Message, signup.Source, tenantID,
	).Scan(&signup.ID, &signup.CreatedAt)
}

func (p *PostgresDB) ListInterestSignupsPage(ctx context.Context, limit, offset int) ([]models.InterestSignup, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, email, name, company, message, source, created_at
		 FROM interest_signups
		 WHERE tenant_id = $1
		 ORDER BY created_at DESC, id DESC
		 LIMIT $2 OFFSET $3`,
		tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	signups := make([]models.InterestSignup, 0)
	for rows.Next() {
		var signup models.InterestSignup
		if err := rows.Scan(&signup.ID, &signup.Email, &signup.Name, &signup.Company, &signup.Message, &signup.Source, &signup.CreatedAt); err != nil {
			return nil, err
		}
		signups = append(signups, signup)
	}
	return signups, rows.Err()
}
