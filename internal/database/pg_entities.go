package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Hash Mapping ---

func (p *PostgresDB) SetHashMapping(ctx context.Context, m *models.HashMapping) error {
	return p.SetHashMappings(ctx, []models.HashMapping{*m})
}

func (p *PostgresDB) SetHashMappings(ctx context.Context, mappings []models.HashMapping) error {
	if len(mappings) == 0 {
		return nil
	}
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO hash_mapping (repo_id, got_hash, git_hash, object_type) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (repo_id, git_hash) DO UPDATE SET
			 got_hash = EXCLUDED.got_hash,
			 object_type = EXCLUDED.object_type`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()

	for i := range mappings {
		m := mappings[i]
		if _, err := stmt.ExecContext(ctx, m.RepoID, m.GotHash, m.GitHash, m.ObjectType); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (p *PostgresDB) GetGotHash(ctx context.Context, repoID int64, gitHash string) (string, error) {
	var h string
	err := p.db.QueryRowContext(ctx,
		`SELECT got_hash FROM hash_mapping WHERE repo_id = $1 AND git_hash = $2`, repoID, gitHash).Scan(&h)
	return h, err
}

func (p *PostgresDB) GetGitHash(ctx context.Context, repoID int64, gotHash string) (string, error) {
	var h string
	err := p.db.QueryRowContext(ctx,
		`SELECT git_hash FROM hash_mapping WHERE repo_id = $1 AND got_hash = $2 LIMIT 1`, repoID, gotHash).Scan(&h)
	return h, err
}

func (p *PostgresDB) UpsertCommitMetadata(ctx context.Context, metadata *models.CommitMetadata) error {
	if metadata == nil {
		return fmt.Errorf("commit metadata is nil")
	}
	commitHash := strings.TrimSpace(metadata.CommitHash)
	if metadata.RepoID <= 0 || commitHash == "" {
		return fmt.Errorf("commit metadata requires repo id and commit hash")
	}
	if metadata.Generation <= 0 {
		return fmt.Errorf("commit metadata requires positive generation")
	}
	parentCount := metadata.ParentCount
	if parentCount < 0 {
		parentCount = 0
	}

	_, err := p.db.ExecContext(ctx,
		`INSERT INTO commit_metadata (repo_id, commit_hash, generation, parent_count)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (repo_id, commit_hash) DO UPDATE SET
			 generation = EXCLUDED.generation,
			 parent_count = EXCLUDED.parent_count,
			 updated_at = NOW()`,
		metadata.RepoID, commitHash, metadata.Generation, parentCount,
	)
	return err
}

func (p *PostgresDB) GetCommitMetadata(ctx context.Context, repoID int64, commitHash string) (*models.CommitMetadata, bool, error) {
	commitHash = strings.TrimSpace(commitHash)
	if repoID <= 0 || commitHash == "" {
		return nil, false, nil
	}

	meta := &models.CommitMetadata{}
	err := p.db.QueryRowContext(ctx,
		`SELECT repo_id, commit_hash, generation, parent_count, created_at, updated_at
		 FROM commit_metadata
		 WHERE repo_id = $1 AND commit_hash = $2`,
		repoID, commitHash,
	).Scan(&meta.RepoID, &meta.CommitHash, &meta.Generation, &meta.ParentCount, &meta.CreatedAt, &meta.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return meta, true, nil
}

func (p *PostgresDB) SetMergeBaseCache(ctx context.Context, repoID int64, leftHash, rightHash, baseHash string) error {
	leftHash, rightHash = normalizeMergeBasePair(leftHash, rightHash)
	baseHash = strings.TrimSpace(baseHash)
	if leftHash == "" || rightHash == "" || baseHash == "" {
		return fmt.Errorf("merge-base cache requires non-empty hashes")
	}
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO merge_base_cache (repo_id, left_hash, right_hash, base_hash)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT(repo_id, left_hash, right_hash) DO UPDATE SET
			 base_hash = EXCLUDED.base_hash,
			 updated_at = NOW()`,
		repoID, leftHash, rightHash, baseHash,
	)
	return err
}

func (p *PostgresDB) GetMergeBaseCache(ctx context.Context, repoID int64, leftHash, rightHash string) (string, bool, error) {
	leftHash, rightHash = normalizeMergeBasePair(leftHash, rightHash)
	if leftHash == "" || rightHash == "" {
		return "", false, nil
	}
	var baseHash string
	err := p.db.QueryRowContext(ctx,
		`SELECT base_hash FROM merge_base_cache WHERE repo_id = $1 AND left_hash = $2 AND right_hash = $3`,
		repoID, leftHash, rightHash,
	).Scan(&baseHash)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return baseHash, true, nil
}

func (p *PostgresDB) EnqueueIndexingJob(ctx context.Context, job *models.IndexingJob) error {
	if job == nil {
		return fmt.Errorf("indexing job is nil")
	}
	status := job.Status
	if status == "" {
		status = models.IndexJobQueued
	}
	jobType := job.JobType
	if jobType == "" {
		jobType = models.IndexJobTypeCommitIndex
	}
	maxAttempts := job.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	nextAttemptAt := job.NextAttemptAt
	if nextAttemptAt.IsZero() {
		nextAttemptAt = time.Now().UTC()
	}

	row := p.db.QueryRowContext(ctx,
		`INSERT INTO indexing_jobs (
			 repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at
		 ) VALUES ($1, $2, $3, $4, 0, $5, '', $6)
		 ON CONFLICT (repo_id, commit_hash, job_type) DO UPDATE SET
			 status = CASE
				WHEN indexing_jobs.status = $7 THEN indexing_jobs.status
				ELSE $8
			 END,
			 last_error = CASE
				WHEN indexing_jobs.status = $7 THEN indexing_jobs.last_error
				ELSE ''
			 END,
			 next_attempt_at = CASE
				WHEN indexing_jobs.status = $7 THEN indexing_jobs.next_attempt_at
				ELSE EXCLUDED.next_attempt_at
			 END,
			 completed_at = CASE
				WHEN indexing_jobs.status = $7 THEN indexing_jobs.completed_at
				ELSE NULL
			 END,
			 updated_at = CASE
				WHEN indexing_jobs.status = $7 THEN indexing_jobs.updated_at
				ELSE NOW()
			 END
		 RETURNING id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at, created_at, updated_at, started_at, completed_at`,
		job.RepoID, job.CommitHash, jobType, status, maxAttempts, nextAttemptAt,
		models.IndexJobCompleted, models.IndexJobQueued,
	)

	loaded, err := scanPostgresIndexingJob(row)
	if err != nil {
		return err
	}
	*job = *loaded
	return nil
}

const pgIndexingJobLeaseTimeout = 10 * time.Minute

func (p *PostgresDB) ClaimIndexingJob(ctx context.Context) (*models.IndexingJob, error) {
	staleBefore := time.Now().UTC().Add(-pgIndexingJobLeaseTimeout)

	// Fail any abandoned in-progress jobs that already exhausted max_attempts.
	_, _ = p.db.ExecContext(ctx,
		`UPDATE indexing_jobs
		 SET status = $1,
			 last_error = 'worker lease expired after max attempts',
			 completed_at = NOW(),
			 updated_at = NOW()
		 WHERE status = $2
		   AND started_at IS NOT NULL
		   AND started_at <= $3
		   AND attempt_count >= max_attempts`,
		models.IndexJobFailed, models.IndexJobInProgress, staleBefore,
	)

	row := p.db.QueryRowContext(ctx,
		`WITH next_job AS (
			 SELECT id
			 FROM indexing_jobs
			 WHERE (status = $1 AND next_attempt_at <= NOW())
			    OR (status = $2 AND started_at IS NOT NULL AND started_at <= $3 AND attempt_count < max_attempts)
			 ORDER BY next_attempt_at ASC, id ASC
			 LIMIT 1
			 FOR UPDATE SKIP LOCKED
		 )
		 UPDATE indexing_jobs j
		 SET status = $2,
			 attempt_count = j.attempt_count + 1,
			 started_at = NOW(),
			 completed_at = NULL,
			 updated_at = NOW()
		 FROM next_job
		 WHERE j.id = next_job.id
		 RETURNING j.id, j.repo_id, COALESCE((SELECT tenant_id FROM repositories WHERE id = j.repo_id), ''), j.commit_hash, j.job_type, j.status, j.attempt_count, j.max_attempts, j.last_error, j.next_attempt_at, j.created_at, j.updated_at, j.started_at, j.completed_at`,
		models.IndexJobQueued, models.IndexJobInProgress, staleBefore,
	)
	job, err := scanPostgresIndexingJobWithTenant(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return job, nil
}

func (p *PostgresDB) CompleteIndexingJob(ctx context.Context, jobID int64, status models.IndexJobStatus, errMsg string) error {
	trimmedErr := strings.TrimSpace(errMsg)
	switch status {
	case models.IndexJobCompleted:
		trimmedErr = ""
	case models.IndexJobFailed:
		if trimmedErr == "" {
			trimmedErr = "job failed"
		}
	default:
		return fmt.Errorf("unsupported terminal status %q", status)
	}
	query := `UPDATE indexing_jobs
		 SET status = $1,
			 last_error = $2,
			 completed_at = NOW(),
			 updated_at = NOW()
		 WHERE id = $3 AND status = $4`
	args := []any{status, trimmedErr, jobID, models.IndexJobInProgress}
	if attempt, ok := ExpectedJobAttemptFromContext(ctx); ok {
		query += ` AND attempt_count = $5`
		args = append(args, attempt)
	}
	res, err := p.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) RequeueIndexingJob(ctx context.Context, jobID int64, errMsg string, nextAttemptAt time.Time) error {
	trimmedErr := strings.TrimSpace(errMsg)
	if trimmedErr == "" {
		trimmedErr = "job failed"
	}
	if nextAttemptAt.IsZero() {
		nextAttemptAt = time.Now().UTC()
	}
	query := `UPDATE indexing_jobs
		 SET status = CASE
				 WHEN attempt_count >= max_attempts THEN $1
				 ELSE $2
			 END,
			 last_error = $3,
			 next_attempt_at = CASE
				 WHEN attempt_count >= max_attempts THEN next_attempt_at
				 ELSE $4
			 END,
			 started_at = NULL,
			 completed_at = CASE
				 WHEN attempt_count >= max_attempts THEN NOW()
				 ELSE NULL
			 END,
			 updated_at = NOW()
		 WHERE id = $5 AND status = $6`
	args := []any{models.IndexJobFailed, models.IndexJobQueued, trimmedErr, nextAttemptAt, jobID, models.IndexJobInProgress}
	if attempt, ok := ExpectedJobAttemptFromContext(ctx); ok {
		query += ` AND attempt_count = $7`
		args = append(args, attempt)
	}
	res, err := p.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) GetIndexingJobStatus(ctx context.Context, repoID int64, commitHash string) (*models.IndexingJob, error) {
	row := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at, created_at, updated_at, started_at, completed_at
		 FROM indexing_jobs
		 WHERE repo_id = $1 AND commit_hash = $2
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`,
		repoID, commitHash,
	)
	job, err := scanPostgresIndexingJob(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return job, nil
}

func scanPostgresIndexingJobWithTenant(row *sql.Row) (*models.IndexingJob, error) {
	var job models.IndexingJob
	var jobType string
	var status string
	var startedAt sql.NullTime
	var completedAt sql.NullTime
	if err := row.Scan(
		&job.ID,
		&job.RepoID,
		&job.TenantID,
		&job.CommitHash,
		&jobType,
		&status,
		&job.AttemptCount,
		&job.MaxAttempts,
		&job.LastError,
		&job.NextAttemptAt,
		&job.CreatedAt,
		&job.UpdatedAt,
		&startedAt,
		&completedAt,
	); err != nil {
		return nil, err
	}
	job.JobType = models.IndexJobType(jobType)
	job.Status = models.IndexJobStatus(status)
	if startedAt.Valid {
		v := startedAt.Time
		job.StartedAt = &v
	}
	if completedAt.Valid {
		v := completedAt.Time
		job.CompletedAt = &v
	}
	return &job, nil
}

func scanPostgresIndexingJob(row *sql.Row) (*models.IndexingJob, error) {
	var job models.IndexingJob
	var jobType string
	var status string
	var startedAt sql.NullTime
	var completedAt sql.NullTime
	if err := row.Scan(
		&job.ID,
		&job.RepoID,
		&job.CommitHash,
		&jobType,
		&status,
		&job.AttemptCount,
		&job.MaxAttempts,
		&job.LastError,
		&job.NextAttemptAt,
		&job.CreatedAt,
		&job.UpdatedAt,
		&startedAt,
		&completedAt,
	); err != nil {
		return nil, err
	}
	job.JobType = models.IndexJobType(jobType)
	job.Status = models.IndexJobStatus(status)
	if startedAt.Valid {
		v := startedAt.Time
		job.StartedAt = &v
	}
	if completedAt.Valid {
		v := completedAt.Time
		job.CompletedAt = &v
	}
	return &job, nil
}

func (p *PostgresDB) SetCommitIndex(ctx context.Context, repoID int64, commitHash, indexHash string) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO commit_indexes (repo_id, commit_hash, index_hash) VALUES ($1, $2, $3)
		 ON CONFLICT (repo_id, commit_hash) DO UPDATE SET
			 index_hash = EXCLUDED.index_hash`,
		repoID, commitHash, indexHash)
	return err
}

func (p *PostgresDB) GetCommitIndex(ctx context.Context, repoID int64, commitHash string) (string, error) {
	var h string
	err := p.db.QueryRowContext(ctx,
		`SELECT index_hash FROM commit_indexes WHERE repo_id = $1 AND commit_hash = $2`,
		repoID, commitHash).Scan(&h)
	return h, err
}

func (p *PostgresDB) SetGitTreeEntryModes(ctx context.Context, repoID int64, gotTreeHash string, modes map[string]string) error {
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM git_tree_entry_modes WHERE repo_id = $1 AND got_tree_hash = $2`,
		repoID, gotTreeHash); err != nil {
		tx.Rollback()
		return err
	}
	if len(modes) == 0 {
		return tx.Commit()
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO git_tree_entry_modes (repo_id, got_tree_hash, entry_name, mode) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (repo_id, got_tree_hash, entry_name) DO UPDATE SET mode = EXCLUDED.mode`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()
	for entryName, mode := range modes {
		if strings.TrimSpace(entryName) == "" || strings.TrimSpace(mode) == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, repoID, gotTreeHash, entryName, mode); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (p *PostgresDB) GetGitTreeEntryModes(ctx context.Context, repoID int64, gotTreeHash string) (map[string]string, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT entry_name, mode FROM git_tree_entry_modes WHERE repo_id = $1 AND got_tree_hash = $2`,
		repoID, gotTreeHash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	modes := make(map[string]string)
	for rows.Next() {
		var entryName, mode string
		if err := rows.Scan(&entryName, &mode); err != nil {
			return nil, err
		}
		modes[entryName] = mode
	}
	return modes, rows.Err()
}

func (p *PostgresDB) UpsertEntityIdentity(ctx context.Context, identity *models.EntityIdentity) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO entity_identities
			(repo_id, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (repo_id, stable_id) DO UPDATE SET
			 name = EXCLUDED.name,
			 decl_kind = EXCLUDED.decl_kind,
			 receiver = EXCLUDED.receiver,
			 last_seen_commit = EXCLUDED.last_seen_commit,
			 updated_at = NOW()`,
		identity.RepoID, identity.StableID, identity.Name, identity.DeclKind, identity.Receiver, identity.FirstSeenCommit, identity.LastSeenCommit)
	return err
}

func (p *PostgresDB) SetEntityVersion(ctx context.Context, version *models.EntityVersion) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO entity_versions
			(repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (repo_id, commit_hash, path, entity_hash) DO UPDATE SET
			 stable_id = EXCLUDED.stable_id,
			 body_hash = EXCLUDED.body_hash,
			 name = EXCLUDED.name,
			 decl_kind = EXCLUDED.decl_kind,
			 receiver = EXCLUDED.receiver`,
		version.RepoID, version.StableID, version.CommitHash, version.Path, version.EntityHash, version.BodyHash, version.Name, version.DeclKind, version.Receiver)
	return err
}

func (p *PostgresDB) ListEntityVersionsByCommit(ctx context.Context, repoID int64, commitHash string) ([]models.EntityVersion, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
		 FROM entity_versions
		 WHERE repo_id = $1 AND commit_hash = $2 AND stable_id != '` + LineageCompleteMarker + `'
		 ORDER BY path, entity_hash`,
		repoID, commitHash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	versions := make([]models.EntityVersion, 0)
	for rows.Next() {
		var v models.EntityVersion
		if err := rows.Scan(&v.RepoID, &v.StableID, &v.CommitHash, &v.Path, &v.EntityHash, &v.BodyHash, &v.Name, &v.DeclKind, &v.Receiver, &v.CreatedAt); err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

func (p *PostgresDB) CountEntityVersionsByCommitFiltered(ctx context.Context, repoID int64, commitHash, stableID, name, bodyHash string) (int, error) {
	query := `SELECT COUNT(*) FROM entity_versions WHERE repo_id = $1 AND commit_hash = $2 AND stable_id != '` + LineageCompleteMarker + `'`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(stableID) != "" {
		args = append(args, stableID)
		query += fmt.Sprintf(` AND stable_id = $%d`, len(args))
	}
	if strings.TrimSpace(name) != "" {
		args = append(args, name)
		query += fmt.Sprintf(` AND name = $%d`, len(args))
	}
	if strings.TrimSpace(bodyHash) != "" {
		args = append(args, bodyHash)
		query += fmt.Sprintf(` AND lower(body_hash) = lower($%d)`, len(args))
	}

	var count int
	if err := p.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (p *PostgresDB) ListEntityVersionsByCommitFilteredPage(ctx context.Context, repoID int64, commitHash, stableID, name, bodyHash string, limit, offset int) ([]models.EntityVersion, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	query := `SELECT repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
		 FROM entity_versions
		 WHERE repo_id = $1 AND commit_hash = $2 AND stable_id != '` + LineageCompleteMarker + `'`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(stableID) != "" {
		args = append(args, stableID)
		query += fmt.Sprintf(` AND stable_id = $%d`, len(args))
	}
	if strings.TrimSpace(name) != "" {
		args = append(args, name)
		query += fmt.Sprintf(` AND name = $%d`, len(args))
	}
	if strings.TrimSpace(bodyHash) != "" {
		args = append(args, bodyHash)
		query += fmt.Sprintf(` AND lower(body_hash) = lower($%d)`, len(args))
	}
	args = append(args, limit)
	query += fmt.Sprintf(` ORDER BY path, entity_hash LIMIT $%d`, len(args))
	args = append(args, offset)
	query += fmt.Sprintf(` OFFSET $%d`, len(args))

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	versions := make([]models.EntityVersion, 0, limit)
	for rows.Next() {
		var v models.EntityVersion
		if err := rows.Scan(&v.RepoID, &v.StableID, &v.CommitHash, &v.Path, &v.EntityHash, &v.BodyHash, &v.Name, &v.DeclKind, &v.Receiver, &v.CreatedAt); err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

func (p *PostgresDB) HasEntityVersionsForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1 FROM entity_versions WHERE repo_id = $1 AND commit_hash = $2 LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (p *PostgresDB) HasLineageCompleteMarker(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1 FROM entity_versions WHERE repo_id = $1 AND commit_hash = $2 AND stable_id = $3 LIMIT 1`,
		repoID, commitHash, LineageCompleteMarker).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (p *PostgresDB) SetEntityIndexEntries(ctx context.Context, repoID int64, commitHash string, entries []models.EntityIndexEntry) error {
	if strings.TrimSpace(commitHash) == "" {
		return nil
	}

	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM entity_index WHERE repo_id = $1 AND commit_hash = $2`,
		repoID, commitHash); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO entity_index_commits (repo_id, commit_hash, symbol_count, updated_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (repo_id, commit_hash) DO UPDATE SET
			 symbol_count = EXCLUDED.symbol_count,
			 updated_at = NOW()`,
		repoID, commitHash, len(entries)); err != nil {
		return err
	}

	if len(entries) == 0 {
		return tx.Commit()
	}

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO entity_index
			(repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		 ON CONFLICT (repo_id, commit_hash, symbol_key) DO UPDATE SET
			 file_path = EXCLUDED.file_path,
			 stable_id = EXCLUDED.stable_id,
			 kind = EXCLUDED.kind,
			 name = EXCLUDED.name,
			 signature = EXCLUDED.signature,
			 receiver = EXCLUDED.receiver,
			 language = EXCLUDED.language,
			 doc_comment = EXCLUDED.doc_comment,
			 start_line = EXCLUDED.start_line,
			 end_line = EXCLUDED.end_line`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, entry := range entries {
		if strings.TrimSpace(entry.SymbolKey) == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx,
			repoID,
			commitHash,
			entry.FilePath,
			entry.SymbolKey,
			entry.StableID,
			entry.Kind,
			entry.Name,
			entry.Signature,
			entry.Receiver,
			entry.Language,
			entry.DocComment,
			entry.StartLine,
			entry.EndLine,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (p *PostgresDB) ListEntityIndexEntriesByCommit(ctx context.Context, repoID int64, commitHash, kind string, limit int) ([]models.EntityIndexEntry, error) {
	query := `SELECT repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at
		FROM entity_index
		WHERE repo_id = $1 AND commit_hash = $2`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(kind) != "" {
		args = append(args, kind)
		query += fmt.Sprintf(` AND kind = $%d`, len(args))
	}
	query += ` ORDER BY file_path, start_line, name`
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(` LIMIT $%d`, len(args))
	}

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPostgresEntityIndexEntries(rows)
}

func (p *PostgresDB) SearchEntityIndexEntries(ctx context.Context, repoID int64, commitHash, textQuery, kind string, limit int) ([]models.EntityIndexEntry, error) {
	queryText := strings.TrimSpace(textQuery)
	if queryText == "" {
		return p.ListEntityIndexEntriesByCommit(ctx, repoID, commitHash, kind, limit)
	}

	vectorExpr := `to_tsvector('simple', coalesce(name, '') || ' ' || coalesce(signature, '') || ' ' || coalesce(doc_comment, ''))`
	query := `SELECT repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at
		FROM entity_index
		WHERE repo_id = $1 AND commit_hash = $2`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(kind) != "" {
		args = append(args, kind)
		query += fmt.Sprintf(` AND kind = $%d`, len(args))
	}

	args = append(args, queryText)
	searchArgPos := len(args)
	query += fmt.Sprintf(` AND (
		%s @@ plainto_tsquery('simple', $%d)
		OR name ILIKE '%%' || $%d || '%%'
		OR signature ILIKE '%%' || $%d || '%%'
		OR doc_comment ILIKE '%%' || $%d || '%%'
	)`, vectorExpr, searchArgPos, searchArgPos, searchArgPos, searchArgPos)
	query += fmt.Sprintf(` ORDER BY
		CASE WHEN %s @@ plainto_tsquery('simple', $%d) THEN 0 ELSE 1 END,
		ts_rank_cd(%s, plainto_tsquery('simple', $%d)) DESC,
		name, file_path, start_line`, vectorExpr, searchArgPos, vectorExpr, searchArgPos)
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(` LIMIT $%d`, len(args))
	}

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPostgresEntityIndexEntries(rows)
}

func (p *PostgresDB) HasEntityIndexForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1 FROM entity_index_commits WHERE repo_id = $1 AND commit_hash = $2 LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func scanPostgresEntityIndexEntries(rows *sql.Rows) ([]models.EntityIndexEntry, error) {
	entries := make([]models.EntityIndexEntry, 0)
	for rows.Next() {
		var entry models.EntityIndexEntry
		if err := rows.Scan(
			&entry.RepoID,
			&entry.CommitHash,
			&entry.FilePath,
			&entry.SymbolKey,
			&entry.StableID,
			&entry.Kind,
			&entry.Name,
			&entry.Signature,
			&entry.Receiver,
			&entry.Language,
			&entry.DocComment,
			&entry.StartLine,
			&entry.EndLine,
			&entry.CreatedAt,
		); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (p *PostgresDB) SetCommitXRefGraph(ctx context.Context, repoID int64, commitHash string, defs []models.XRefDefinition, edges []models.XRefEdge) error {
	if strings.TrimSpace(commitHash) == "" {
		return nil
	}

	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM xref_edges WHERE repo_id = $1 AND commit_hash = $2`,
		repoID, commitHash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM xref_definitions WHERE repo_id = $1 AND commit_hash = $2`,
		repoID, commitHash); err != nil {
		return err
	}

	if len(defs) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO xref_definitions
				(repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			 ON CONFLICT (repo_id, commit_hash, entity_id) DO UPDATE SET
				 file = EXCLUDED.file,
				 package_name = EXCLUDED.package_name,
				 kind = EXCLUDED.kind,
				 name = EXCLUDED.name,
				 signature = EXCLUDED.signature,
				 receiver = EXCLUDED.receiver,
				 start_line = EXCLUDED.start_line,
				 end_line = EXCLUDED.end_line,
				 callable = EXCLUDED.callable`)
		if err != nil {
			return err
		}
		defer stmt.Close()

		for i := range defs {
			d := defs[i]
			entityID := strings.TrimSpace(d.EntityID)
			if entityID == "" {
				continue
			}
			if _, err := stmt.ExecContext(ctx,
				repoID,
				commitHash,
				entityID,
				d.File,
				d.PackageName,
				d.Kind,
				d.Name,
				d.Signature,
				d.Receiver,
				d.StartLine,
				d.EndLine,
				d.Callable,
			); err != nil {
				return err
			}
		}
	}

	if len(edges) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO xref_edges
				(repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			 ON CONFLICT (repo_id, commit_hash, source_entity_id, target_entity_id, kind) DO UPDATE SET
				 source_file = EXCLUDED.source_file,
				 source_line = EXCLUDED.source_line,
				 resolution = EXCLUDED.resolution,
				 count = EXCLUDED.count`)
		if err != nil {
			return err
		}
		defer stmt.Close()

		for i := range edges {
			e := edges[i]
			sourceID := strings.TrimSpace(e.SourceEntityID)
			targetID := strings.TrimSpace(e.TargetEntityID)
			if sourceID == "" || targetID == "" {
				continue
			}
			kind := strings.TrimSpace(e.Kind)
			if kind == "" {
				kind = "call"
			}
			count := e.Count
			if count <= 0 {
				count = 1
			}
			if _, err := stmt.ExecContext(ctx,
				repoID,
				commitHash,
				sourceID,
				targetID,
				kind,
				e.SourceFile,
				e.SourceLine,
				e.Resolution,
				count,
			); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func (p *PostgresDB) HasXRefGraphForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1 FROM xref_definitions WHERE repo_id = $1 AND commit_hash = $2 LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == nil {
		return true, nil
	}
	if err != sql.ErrNoRows {
		return false, err
	}

	err = p.db.QueryRowContext(ctx,
		`SELECT 1 FROM xref_edges WHERE repo_id = $1 AND commit_hash = $2 LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (p *PostgresDB) FindXRefDefinitionsByName(ctx context.Context, repoID int64, commitHash, name string) ([]models.XRefDefinition, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at
		 FROM xref_definitions
		 WHERE repo_id = $1 AND commit_hash = $2 AND name = $3
		 ORDER BY file, start_line, entity_id`,
		repoID, commitHash, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	defs := make([]models.XRefDefinition, 0)
	for rows.Next() {
		var d models.XRefDefinition
		if err := rows.Scan(
			&d.RepoID,
			&d.CommitHash,
			&d.EntityID,
			&d.File,
			&d.PackageName,
			&d.Kind,
			&d.Name,
			&d.Signature,
			&d.Receiver,
			&d.StartLine,
			&d.EndLine,
			&d.Callable,
			&d.CreatedAt,
		); err != nil {
			return nil, err
		}
		defs = append(defs, d)
	}
	return defs, rows.Err()
}

func (p *PostgresDB) GetXRefDefinition(ctx context.Context, repoID int64, commitHash, entityID string) (*models.XRefDefinition, error) {
	var d models.XRefDefinition
	err := p.db.QueryRowContext(ctx,
		`SELECT repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at
		 FROM xref_definitions
		 WHERE repo_id = $1 AND commit_hash = $2 AND entity_id = $3`,
		repoID, commitHash, entityID).Scan(
		&d.RepoID,
		&d.CommitHash,
		&d.EntityID,
		&d.File,
		&d.PackageName,
		&d.Kind,
		&d.Name,
		&d.Signature,
		&d.Receiver,
		&d.StartLine,
		&d.EndLine,
		&d.Callable,
		&d.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (p *PostgresDB) ListXRefEdgesFrom(ctx context.Context, repoID int64, commitHash, sourceEntityID, kind string) ([]models.XRefEdge, error) {
	query := `SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at
		FROM xref_edges
		WHERE repo_id = $1 AND commit_hash = $2 AND source_entity_id = $3`
	args := []any{repoID, commitHash, sourceEntityID}
	if strings.TrimSpace(kind) != "" {
		query += ` AND kind = $4`
		args = append(args, kind)
	}
	query += ` ORDER BY target_entity_id, kind`

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	edges := make([]models.XRefEdge, 0)
	for rows.Next() {
		var e models.XRefEdge
		if err := rows.Scan(
			&e.RepoID,
			&e.CommitHash,
			&e.SourceEntityID,
			&e.TargetEntityID,
			&e.Kind,
			&e.SourceFile,
			&e.SourceLine,
			&e.Resolution,
			&e.Count,
			&e.CreatedAt,
		); err != nil {
			return nil, err
		}
		edges = append(edges, e)
	}
	return edges, rows.Err()
}

func (p *PostgresDB) ListXRefEdgesTo(ctx context.Context, repoID int64, commitHash, targetEntityID, kind string) ([]models.XRefEdge, error) {
	query := `SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at
		FROM xref_edges
		WHERE repo_id = $1 AND commit_hash = $2 AND target_entity_id = $3`
	args := []any{repoID, commitHash, targetEntityID}
	if strings.TrimSpace(kind) != "" {
		query += ` AND kind = $4`
		args = append(args, kind)
	}
	query += ` ORDER BY source_entity_id, kind`

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	edges := make([]models.XRefEdge, 0)
	for rows.Next() {
		var e models.XRefEdge
		if err := rows.Scan(
			&e.RepoID,
			&e.CommitHash,
			&e.SourceEntityID,
			&e.TargetEntityID,
			&e.Kind,
			&e.SourceFile,
			&e.SourceLine,
			&e.Resolution,
			&e.Count,
			&e.CreatedAt,
		); err != nil {
			return nil, err
		}
		edges = append(edges, e)
	}
	return edges, rows.Err()
}
