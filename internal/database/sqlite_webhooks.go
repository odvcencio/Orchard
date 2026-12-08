package database

import (
	"context"
	"database/sql"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Webhooks ---

func (s *SQLiteDB) CreateWebhook(ctx context.Context, hook *models.Webhook) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO repo_webhooks (repo_id, url, secret, events_csv, active)
		 VALUES (?, ?, ?, ?, ?)`,
		hook.RepoID, hook.URL, hook.Secret, hook.EventsCSV, hook.Active)
	if err != nil {
		return err
	}
	hook.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM repo_webhooks WHERE id = ?`, hook.ID).
		Scan(&hook.CreatedAt, &hook.UpdatedAt)
}

func (s *SQLiteDB) GetWebhook(ctx context.Context, repoID, webhookID int64) (*models.Webhook, error) {
	hook := &models.Webhook{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, url, secret, events_csv, active, created_at, updated_at
		 FROM repo_webhooks
		 WHERE repo_id = ? AND id = ?`, repoID, webhookID).
		Scan(&hook.ID, &hook.RepoID, &hook.URL, &hook.Secret, &hook.EventsCSV, &hook.Active, &hook.CreatedAt, &hook.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return hook, nil
}

func (s *SQLiteDB) ListWebhooks(ctx context.Context, repoID int64) ([]models.Webhook, error) {
	return s.ListWebhooksPage(ctx, repoID, 1<<30, 0)
}

func (s *SQLiteDB) ListWebhooksPage(ctx context.Context, repoID int64, limit, offset int) ([]models.Webhook, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, url, secret, events_csv, active, created_at, updated_at
		 FROM repo_webhooks
		 WHERE repo_id = ?
		 ORDER BY id DESC
		 LIMIT ? OFFSET ?`, repoID, limit, offset)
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

func (s *SQLiteDB) DeleteWebhook(ctx context.Context, repoID, webhookID int64) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM repo_webhooks WHERE repo_id = ? AND id = ?`, repoID, webhookID)
	return err
}

func (s *SQLiteDB) CreateWebhookDelivery(ctx context.Context, delivery *models.WebhookDelivery) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_deliveries (
			 repo_id, webhook_id, event, delivery_uid, attempt, status_code, success, error, request_body, response_body, duration_ms, redelivery_of_id
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		delivery.RepoID, delivery.WebhookID, delivery.Event, delivery.DeliveryUID, delivery.Attempt, delivery.StatusCode,
		delivery.Success, delivery.Error, delivery.RequestBody, delivery.ResponseBody, delivery.DurationMS, delivery.RedeliveryOfID)
	if err != nil {
		return err
	}
	delivery.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at FROM webhook_deliveries WHERE id = ?`, delivery.ID).
		Scan(&delivery.CreatedAt)
}

func (s *SQLiteDB) GetWebhookDelivery(ctx context.Context, repoID, webhookID, deliveryID int64) (*models.WebhookDelivery, error) {
	d := &models.WebhookDelivery{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, webhook_id, event, delivery_uid, attempt, status_code, success, error, request_body, response_body, duration_ms, redelivery_of_id, created_at
		 FROM webhook_deliveries
		 WHERE repo_id = ? AND webhook_id = ? AND id = ?`,
		repoID, webhookID, deliveryID).
		Scan(&d.ID, &d.RepoID, &d.WebhookID, &d.Event, &d.DeliveryUID, &d.Attempt, &d.StatusCode, &d.Success, &d.Error,
			&d.RequestBody, &d.ResponseBody, &d.DurationMS, &d.RedeliveryOfID, &d.CreatedAt)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (s *SQLiteDB) ListWebhookDeliveries(ctx context.Context, repoID, webhookID int64) ([]models.WebhookDelivery, error) {
	return s.ListWebhookDeliveriesPage(ctx, repoID, webhookID, 1<<30, 0)
}

func (s *SQLiteDB) ListWebhookDeliveriesPage(ctx context.Context, repoID, webhookID int64, limit, offset int) ([]models.WebhookDelivery, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, webhook_id, event, delivery_uid, attempt, status_code, success, error, request_body, response_body, duration_ms, redelivery_of_id, created_at
		 FROM webhook_deliveries
		 WHERE repo_id = ? AND webhook_id = ?
		 ORDER BY id DESC
		 LIMIT ? OFFSET ?`, repoID, webhookID, limit, offset)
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

func (s *SQLiteDB) EnqueueWebhookDeliveryJob(ctx context.Context, job *models.WebhookDeliveryJob) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO webhook_delivery_jobs (
			 repo_id, webhook_id, event, delivery_uid, request_body, redelivery_of_id, status, attempt_count, max_attempts, last_error, next_attempt_at
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.RepoID, job.WebhookID, job.Event, job.DeliveryUID, job.RequestBody, job.RedeliveryOfID,
		job.Status, job.AttemptCount, job.MaxAttempts, job.LastError, job.NextAttemptAt,
	)
	if err != nil {
		return err
	}
	job.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM webhook_delivery_jobs WHERE id = ?`, job.ID,
	).Scan(&job.CreatedAt, &job.UpdatedAt)
}

const webhookJobLeaseTimeout = 10 * time.Minute

func (s *SQLiteDB) ClaimWebhookDeliveryJob(ctx context.Context, now time.Time) (*models.WebhookDeliveryJob, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	staleBefore := now.Add(-webhookJobLeaseTimeout)

	// Mark expired in-progress deliveries that already exhausted max_attempts as failed.
	_, _ = tx.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = 'failed', last_error = 'worker lease expired', completed_at = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE status = 'in_progress' AND started_at IS NOT NULL AND started_at <= ? AND attempt_count >= max_attempts`,
		now, staleBefore,
	)

	job := &models.WebhookDeliveryJob{}
	err = tx.QueryRowContext(ctx,
		`SELECT id, repo_id, webhook_id, event, delivery_uid, request_body, redelivery_of_id, status, attempt_count, max_attempts, last_error, next_attempt_at, created_at, updated_at, started_at, completed_at
		 FROM webhook_delivery_jobs
		 WHERE (status = 'queued' AND next_attempt_at <= ?)
		    OR (status = 'in_progress' AND started_at IS NOT NULL AND started_at <= ? AND attempt_count < max_attempts)
		 ORDER BY next_attempt_at, id
		 LIMIT 1`,
		now, staleBefore,
	).Scan(
		&job.ID,
		&job.RepoID,
		&job.WebhookID,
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

	res, err := tx.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = 'in_progress', attempt_count = attempt_count + 1, started_at = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND (status = 'queued' OR (status = 'in_progress' AND started_at IS NOT NULL AND started_at <= ?))`,
		now,
		job.ID,
		staleBefore,
	)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, nil
	}
	job.Status = "in_progress"
	job.AttemptCount++
	job.StartedAt = &now

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

func (s *SQLiteDB) CompleteWebhookDeliveryJob(ctx context.Context, jobID int64, attemptCount int, status, lastError string, completedAt time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = ?, attempt_count = ?, last_error = ?, completed_at = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND status = 'in_progress' AND attempt_count = ?`,
		status,
		attemptCount,
		lastError,
		completedAt,
		jobID,
		attemptCount,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *SQLiteDB) RequeueWebhookDeliveryJob(ctx context.Context, jobID int64, attemptCount int, lastError string, nextAttemptAt time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE webhook_delivery_jobs
		 SET status = 'queued', attempt_count = ?, last_error = ?, next_attempt_at = ?, started_at = NULL, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND status = 'in_progress' AND attempt_count = ?`,
		attemptCount,
		lastError,
		nextAttemptAt,
		jobID,
		attemptCount,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *SQLiteDB) CreateInterestSignup(ctx context.Context, signup *models.InterestSignup) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO interest_signups (email, name, company, message, source) VALUES (?, ?, ?, ?, ?)`,
		signup.Email, signup.Name, signup.Company, signup.Message, signup.Source)
	if err != nil {
		return err
	}
	signup.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx, `SELECT created_at FROM interest_signups WHERE id = ?`, signup.ID).Scan(&signup.CreatedAt)
}

func (s *SQLiteDB) ListInterestSignupsPage(ctx context.Context, limit, offset int) ([]models.InterestSignup, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, name, company, message, source, created_at
		 FROM interest_signups
		 ORDER BY created_at DESC, id DESC
		 LIMIT ? OFFSET ?`,
		limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	signups := make([]models.InterestSignup, 0)
	for rows.Next() {
		var signup models.InterestSignup
		if err := rows.Scan(
			&signup.ID, &signup.Email, &signup.Name, &signup.Company, &signup.Message, &signup.Source, &signup.CreatedAt,
		); err != nil {
			return nil, err
		}
		signups = append(signups, signup)
	}
	return signups, rows.Err()
}
