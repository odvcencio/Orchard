package database

import (
	"context"
	"database/sql"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

func (p *PostgresDB) CreatePushMirror(ctx context.Context, m *models.PushMirror) error {
	if m.LastStatus == "" {
		m.LastStatus = "pending"
	}
	err := p.db.QueryRowContext(ctx,
		`INSERT INTO repo_push_mirrors (repo_id, remote_url, auth_token, enabled, sync_on_push, last_status, last_error)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 RETURNING id, created_at, updated_at`,
		m.RepoID, m.RemoteURL, m.AuthToken, m.Enabled, m.SyncOnPush, m.LastStatus, m.LastError,
	).Scan(&m.ID, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return err
	}
	m.HasToken = m.AuthToken != ""
	return nil
}

func (p *PostgresDB) ListPushMirrors(ctx context.Context, repoID int64) ([]models.PushMirror, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, remote_url, auth_token, enabled, sync_on_push, last_sync_at, last_status, last_error, created_at, updated_at
		 FROM repo_push_mirrors WHERE repo_id = $1 ORDER BY id ASC`,
		repoID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []models.PushMirror
	for rows.Next() {
		var m models.PushMirror
		var lastSync sql.NullTime
		if err := rows.Scan(&m.ID, &m.RepoID, &m.RemoteURL, &m.AuthToken, &m.Enabled, &m.SyncOnPush, &lastSync, &m.LastStatus, &m.LastError, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		if lastSync.Valid {
			t := lastSync.Time
			m.LastSyncAt = &t
		}
		m.HasToken = m.AuthToken != ""
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *PostgresDB) GetPushMirror(ctx context.Context, repoID, id int64) (*models.PushMirror, error) {
	var m models.PushMirror
	var lastSync sql.NullTime
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, remote_url, auth_token, enabled, sync_on_push, last_sync_at, last_status, last_error, created_at, updated_at
		 FROM repo_push_mirrors WHERE repo_id = $1 AND id = $2`,
		repoID, id,
	).Scan(&m.ID, &m.RepoID, &m.RemoteURL, &m.AuthToken, &m.Enabled, &m.SyncOnPush, &lastSync, &m.LastStatus, &m.LastError, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if lastSync.Valid {
		t := lastSync.Time
		m.LastSyncAt = &t
	}
	m.HasToken = m.AuthToken != ""
	return &m, nil
}

func (p *PostgresDB) UpdatePushMirrorSyncStatus(ctx context.Context, id int64, status, errMsg string, syncedAt time.Time) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE repo_push_mirrors SET last_status = $1, last_error = $2, last_sync_at = $3, updated_at = NOW() WHERE id = $4`,
		status, errMsg, syncedAt.UTC(), id,
	)
	return err
}

func (p *PostgresDB) DeletePushMirror(ctx context.Context, repoID, id int64) error {
	_, err := p.db.ExecContext(ctx,
		`DELETE FROM repo_push_mirrors WHERE repo_id = $1 AND id = $2`,
		repoID, id,
	)
	return err
}
