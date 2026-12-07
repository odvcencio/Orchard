package database

import (
	"context"
	"database/sql"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

func (s *SQLiteDB) CreatePushMirror(ctx context.Context, m *models.PushMirror) error {
	if m.LastStatus == "" {
		m.LastStatus = "pending"
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO repo_push_mirrors (repo_id, remote_url, auth_token, enabled, sync_on_push, last_status, last_error)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.RepoID, m.RemoteURL, m.AuthToken, m.Enabled, m.SyncOnPush, m.LastStatus, m.LastError,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	m.ID = id
	m.HasToken = m.AuthToken != ""
	now := time.Now().UTC()
	m.CreatedAt = now
	m.UpdatedAt = now
	return nil
}

func (s *SQLiteDB) ListPushMirrors(ctx context.Context, repoID int64) ([]models.PushMirror, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, remote_url, auth_token, enabled, sync_on_push, last_sync_at, last_status, last_error, created_at, updated_at
		 FROM repo_push_mirrors WHERE repo_id = ? ORDER BY id ASC`,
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

func (s *SQLiteDB) GetPushMirror(ctx context.Context, repoID, id int64) (*models.PushMirror, error) {
	var m models.PushMirror
	var lastSync sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, remote_url, auth_token, enabled, sync_on_push, last_sync_at, last_status, last_error, created_at, updated_at
		 FROM repo_push_mirrors WHERE repo_id = ? AND id = ?`,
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

func (s *SQLiteDB) UpdatePushMirrorSyncStatus(ctx context.Context, id int64, status, errMsg string, syncedAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE repo_push_mirrors SET last_status = ?, last_error = ?, last_sync_at = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		status, errMsg, syncedAt.UTC(), id,
	)
	return err
}

func (s *SQLiteDB) DeletePushMirror(ctx context.Context, repoID, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM repo_push_mirrors WHERE repo_id = ? AND id = ?`,
		repoID, id,
	)
	return err
}
