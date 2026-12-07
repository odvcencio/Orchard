package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/models"
)

func (p *PostgresDB) GetWorkflowRunDetail(ctx context.Context, repoID, runID int64) (*models.WorkflowRunDetail, error) {
	tenantID := tenantIDForContext(ctx)
	run := &models.WorkflowRunDetail{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
		        details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at,
		        created_at, updated_at, log_text
		 FROM workflow_runs
		 WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`,
		repoID, runID, tenantID,
	).Scan(&run.ID, &run.RepoID, &run.WorkflowID, &run.WorkflowName, &run.SyncKey, &run.Trigger, &run.Status, &run.Conclusion, &run.Ref, &run.HeadCommit,
		&run.DetailsURL, &run.ExternalID, &run.PRID, &run.RequestedByUserID, &run.RunNumber, &run.Attempt, &run.StartedAt, &run.CompletedAt, &run.CreatedAt, &run.UpdatedAt, &run.LogText)
	if err != nil {
		return nil, err
	}
	artifacts, err := p.ListWorkflowRunArtifacts(ctx, repoID, runID)
	if err != nil {
		return nil, err
	}
	run.Artifacts = artifacts
	return run, nil
}

func (p *PostgresDB) UpdateWorkflowRunLog(ctx context.Context, repoID, runID int64, logText string) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx,
		`UPDATE workflow_runs
		 SET log_text = $1, updated_at = NOW()
		 WHERE repo_id = $2 AND id = $3 AND tenant_id = $4`,
		logText, repoID, runID, tenantID,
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

func (p *PostgresDB) CreateWorkflowRunArtifact(ctx context.Context, artifact *models.WorkflowRunArtifact) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO workflow_run_artifacts (
			repo_id, run_id, name, content_type, size_bytes, sha256, storage_path, created_by_user_id, tenant_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, created_at`,
		artifact.RepoID,
		artifact.RunID,
		artifact.Name,
		artifact.ContentType,
		artifact.Size,
		artifact.SHA256,
		artifact.StoragePath,
		artifact.CreatedByUserID,
		tenantID,
	).Scan(&artifact.ID, &artifact.CreatedAt)
}

func (p *PostgresDB) GetWorkflowRunArtifact(ctx context.Context, repoID, runID, artifactID int64) (*models.WorkflowRunArtifact, error) {
	tenantID := tenantIDForContext(ctx)
	artifact := &models.WorkflowRunArtifact{}
	err := p.db.QueryRowContext(ctx,
		`SELECT wa.id, wa.repo_id, wa.run_id, wa.name, wa.content_type, wa.size_bytes, wa.sha256, wa.storage_path,
		        wa.created_by_user_id, COALESCE(u.username, ''), wa.created_at
		 FROM workflow_run_artifacts wa
		 LEFT JOIN users u ON u.id = wa.created_by_user_id AND u.tenant_id = wa.tenant_id
		 WHERE wa.repo_id = $1 AND wa.run_id = $2 AND wa.id = $3 AND wa.tenant_id = $4`,
		repoID,
		runID,
		artifactID,
		tenantID,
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

func (p *PostgresDB) ListWorkflowRunArtifacts(ctx context.Context, repoID, runID int64) ([]models.WorkflowRunArtifact, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT wa.id, wa.repo_id, wa.run_id, wa.name, wa.content_type, wa.size_bytes, wa.sha256, wa.storage_path,
		        wa.created_by_user_id, COALESCE(u.username, ''), wa.created_at
		 FROM workflow_run_artifacts wa
		 LEFT JOIN users u ON u.id = wa.created_by_user_id AND u.tenant_id = wa.tenant_id
		 WHERE wa.repo_id = $1 AND wa.run_id = $2 AND wa.tenant_id = $3
		 ORDER BY wa.created_at DESC, wa.id DESC`,
		repoID,
		runID,
		tenantID,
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
