package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/models"
)

func (s *SQLiteDB) GetWorkflowRunDetail(ctx context.Context, repoID, runID int64) (*models.WorkflowRunDetail, error) {
	run := &models.WorkflowRunDetail{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
		        details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at,
		        created_at, updated_at, log_text
		 FROM workflow_runs
		 WHERE repo_id = ? AND id = ?`,
		repoID, runID,
	).Scan(&run.ID, &run.RepoID, &run.WorkflowID, &run.WorkflowName, &run.SyncKey, &run.Trigger, &run.Status, &run.Conclusion, &run.Ref, &run.HeadCommit,
		&run.DetailsURL, &run.ExternalID, &run.PRID, &run.RequestedByUserID, &run.RunNumber, &run.Attempt, &run.StartedAt, &run.CompletedAt, &run.CreatedAt, &run.UpdatedAt, &run.LogText)
	if err != nil {
		return nil, err
	}
	artifacts, err := s.ListWorkflowRunArtifacts(ctx, repoID, runID)
	if err != nil {
		return nil, err
	}
	run.Artifacts = artifacts
	return run, nil
}

func (s *SQLiteDB) UpdateWorkflowRunLog(ctx context.Context, repoID, runID int64, logText string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE workflow_runs
		 SET log_text = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE repo_id = ? AND id = ?`,
		logText, repoID, runID,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *SQLiteDB) CreateWorkflowRunArtifact(ctx context.Context, artifact *models.WorkflowRunArtifact) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO workflow_run_artifacts (
			repo_id, run_id, name, content_type, size_bytes, sha256, storage_path, created_by_user_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		artifact.RepoID,
		artifact.RunID,
		artifact.Name,
		artifact.ContentType,
		artifact.Size,
		artifact.SHA256,
		artifact.StoragePath,
		artifact.CreatedByUserID,
	)
	if err != nil {
		return err
	}
	artifact.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at FROM workflow_run_artifacts WHERE id = ?`,
		artifact.ID,
	).Scan(&artifact.CreatedAt)
}

func (s *SQLiteDB) GetWorkflowRunArtifact(ctx context.Context, repoID, runID, artifactID int64) (*models.WorkflowRunArtifact, error) {
	artifact := &models.WorkflowRunArtifact{}
	err := s.db.QueryRowContext(ctx,
		`SELECT wa.id, wa.repo_id, wa.run_id, wa.name, wa.content_type, wa.size_bytes, wa.sha256, wa.storage_path,
		        wa.created_by_user_id, COALESCE(u.username, ''), wa.created_at
		 FROM workflow_run_artifacts wa
		 LEFT JOIN users u ON u.id = wa.created_by_user_id
		 WHERE wa.repo_id = ? AND wa.run_id = ? AND wa.id = ?`,
		repoID,
		runID,
		artifactID,
	).Scan(
		&artifact.ID,
		&artifact.RepoID,
		&artifact.RunID,
		&artifact.Name,
		&artifact.ContentType,
		&artifact.Size,
		&artifact.SHA256,
		&artifact.StoragePath,
		&artifact.CreatedByUserID,
		&artifact.CreatedByUsername,
		&artifact.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return artifact, nil
}

func (s *SQLiteDB) ListWorkflowRunArtifacts(ctx context.Context, repoID, runID int64) ([]models.WorkflowRunArtifact, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT wa.id, wa.repo_id, wa.run_id, wa.name, wa.content_type, wa.size_bytes, wa.sha256, wa.storage_path,
		        wa.created_by_user_id, COALESCE(u.username, ''), wa.created_at
		 FROM workflow_run_artifacts wa
		 LEFT JOIN users u ON u.id = wa.created_by_user_id
		 WHERE wa.repo_id = ? AND wa.run_id = ?
		 ORDER BY wa.created_at DESC, wa.id DESC`,
		repoID,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	artifacts := make([]models.WorkflowRunArtifact, 0)
	for rows.Next() {
		var artifact models.WorkflowRunArtifact
		if err := rows.Scan(
			&artifact.ID,
			&artifact.RepoID,
			&artifact.RunID,
			&artifact.Name,
			&artifact.ContentType,
			&artifact.Size,
			&artifact.SHA256,
			&artifact.StoragePath,
			&artifact.CreatedByUserID,
			&artifact.CreatedByUsername,
			&artifact.CreatedAt,
		); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, rows.Err()
}
