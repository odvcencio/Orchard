package database

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Hash Mapping ---

func (s *SQLiteDB) SetHashMapping(ctx context.Context, m *models.HashMapping) error {
	return s.SetHashMappings(ctx, []models.HashMapping{*m})
}

func (s *SQLiteDB) SetHashMappings(ctx context.Context, mappings []models.HashMapping) error {
	if len(mappings) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO hash_mapping (repo_id, got_hash, git_hash, object_type) VALUES (?, ?, ?, ?)
		 ON CONFLICT(repo_id, git_hash) DO UPDATE SET
			 got_hash = excluded.got_hash,
			 object_type = excluded.object_type`)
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

func (s *SQLiteDB) GetGotHash(ctx context.Context, repoID int64, gitHash string) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx,
		`SELECT got_hash FROM hash_mapping WHERE repo_id = ? AND git_hash = ?`, repoID, gitHash).Scan(&h)
	return h, err
}

func (s *SQLiteDB) GetGitHash(ctx context.Context, repoID int64, gotHash string) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx,
		`SELECT git_hash FROM hash_mapping WHERE repo_id = ? AND got_hash = ? LIMIT 1`, repoID, gotHash).Scan(&h)
	return h, err
}

func (s *SQLiteDB) UpsertCommitMetadata(ctx context.Context, metadata *models.CommitMetadata) error {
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

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO commit_metadata (repo_id, commit_hash, generation, parent_count)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(repo_id, commit_hash) DO UPDATE SET
			 generation = excluded.generation,
			 parent_count = excluded.parent_count,
			 updated_at = CURRENT_TIMESTAMP`,
		metadata.RepoID, commitHash, metadata.Generation, parentCount,
	)
	return err
}

func (s *SQLiteDB) GetCommitMetadata(ctx context.Context, repoID int64, commitHash string) (*models.CommitMetadata, bool, error) {
	commitHash = strings.TrimSpace(commitHash)
	if repoID <= 0 || commitHash == "" {
		return nil, false, nil
	}

	meta := &models.CommitMetadata{}
	err := s.db.QueryRowContext(ctx,
		`SELECT repo_id, commit_hash, generation, parent_count, created_at, updated_at
		 FROM commit_metadata
		 WHERE repo_id = ? AND commit_hash = ?`,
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

func normalizeMergeBasePair(leftHash, rightHash string) (string, string) {
	leftHash = strings.TrimSpace(leftHash)
	rightHash = strings.TrimSpace(rightHash)
	if rightHash < leftHash {
		leftHash, rightHash = rightHash, leftHash
	}
	return leftHash, rightHash
}

func (s *SQLiteDB) SetMergeBaseCache(ctx context.Context, repoID int64, leftHash, rightHash, baseHash string) error {
	leftHash, rightHash = normalizeMergeBasePair(leftHash, rightHash)
	baseHash = strings.TrimSpace(baseHash)
	if leftHash == "" || rightHash == "" || baseHash == "" {
		return fmt.Errorf("merge-base cache requires non-empty hashes")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO merge_base_cache (repo_id, left_hash, right_hash, base_hash)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(repo_id, left_hash, right_hash) DO UPDATE SET
			 base_hash = excluded.base_hash,
			 updated_at = CURRENT_TIMESTAMP`,
		repoID, leftHash, rightHash, baseHash,
	)
	return err
}

func (s *SQLiteDB) GetMergeBaseCache(ctx context.Context, repoID int64, leftHash, rightHash string) (string, bool, error) {
	leftHash, rightHash = normalizeMergeBasePair(leftHash, rightHash)
	if leftHash == "" || rightHash == "" {
		return "", false, nil
	}
	var baseHash string
	err := s.db.QueryRowContext(ctx,
		`SELECT base_hash FROM merge_base_cache WHERE repo_id = ? AND left_hash = ? AND right_hash = ?`,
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

func (s *SQLiteDB) EnqueueIndexingJob(ctx context.Context, job *models.IndexingJob) error {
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
	nextAttempt := sqliteTimestamp(nextAttemptAt)

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO indexing_jobs (
			 repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at
		 ) VALUES (?, ?, ?, ?, 0, ?, '', datetime(?))
		 ON CONFLICT(repo_id, commit_hash, job_type) DO UPDATE SET
			 status = CASE
				WHEN indexing_jobs.status = ? THEN indexing_jobs.status
				ELSE ?
			 END,
			 last_error = CASE
				WHEN indexing_jobs.status = ? THEN indexing_jobs.last_error
				ELSE ''
			 END,
			 next_attempt_at = CASE
				WHEN indexing_jobs.status = ? THEN indexing_jobs.next_attempt_at
				ELSE excluded.next_attempt_at
			 END,
			 completed_at = CASE
				WHEN indexing_jobs.status = ? THEN indexing_jobs.completed_at
				ELSE NULL
			 END,
			 updated_at = CASE
				WHEN indexing_jobs.status = ? THEN indexing_jobs.updated_at
				ELSE CURRENT_TIMESTAMP
			 END`,
		job.RepoID, job.CommitHash, jobType, status, maxAttempts, nextAttempt,
		models.IndexJobCompleted, models.IndexJobQueued,
		models.IndexJobCompleted,
		models.IndexJobCompleted,
		models.IndexJobCompleted,
		models.IndexJobCompleted,
	)
	if err != nil {
		return err
	}

	loaded, err := s.getIndexingJobStatusByType(ctx, job.RepoID, job.CommitHash, jobType)
	if err != nil {
		return err
	}
	if loaded == nil {
		return sql.ErrNoRows
	}
	*job = *loaded
	return nil
}

const sqliteIndexingJobLeaseTimeout = 10 * time.Minute

func (s *SQLiteDB) ClaimIndexingJob(ctx context.Context) (*models.IndexingJob, error) {
	now := time.Now().UTC()
	nowTS := sqliteTimestamp(now)
	staleTS := sqliteTimestamp(now.Add(-sqliteIndexingJobLeaseTimeout))

	// Fail any abandoned in-progress jobs that already exhausted max_attempts.
	_, _ = s.db.ExecContext(ctx,
		`UPDATE indexing_jobs
		 SET status = ?,
			 last_error = 'worker lease expired after max attempts',
			 completed_at = ?,
			 updated_at = ?
		 WHERE status = ?
		   AND started_at IS NOT NULL
		   AND started_at <= ?
		   AND attempt_count >= max_attempts`,
		models.IndexJobFailed, nowTS, nowTS, models.IndexJobInProgress, staleTS,
	)

	row := s.db.QueryRowContext(ctx,
		`UPDATE indexing_jobs
		 SET status = ?,
			 attempt_count = attempt_count + 1,
			 started_at = ?,
			 completed_at = NULL,
			 updated_at = ?
		 WHERE id = (
			 SELECT id
			 FROM indexing_jobs
			 WHERE (status = ? AND next_attempt_at <= ?)
			    OR (status = ? AND started_at IS NOT NULL AND started_at <= ? AND attempt_count < max_attempts)
			 ORDER BY next_attempt_at ASC, id ASC
			 LIMIT 1
		 )
		 RETURNING id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at, created_at, updated_at, started_at, completed_at`,
		models.IndexJobInProgress, nowTS, nowTS,
		models.IndexJobQueued, nowTS,
		models.IndexJobInProgress, staleTS,
	)
	job, err := scanSQLiteIndexingJob(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return job, nil
}

func (s *SQLiteDB) CompleteIndexingJob(ctx context.Context, jobID int64, status models.IndexJobStatus, errMsg string) error {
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
		 SET status = ?,
			 last_error = ?,
			 completed_at = CURRENT_TIMESTAMP,
			 updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND status = ?`
	args := []any{status, trimmedErr, jobID, models.IndexJobInProgress}
	if attempt, ok := ExpectedJobAttemptFromContext(ctx); ok {
		query += ` AND attempt_count = ?`
		args = append(args, attempt)
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *SQLiteDB) RequeueIndexingJob(ctx context.Context, jobID int64, errMsg string, nextAttemptAt time.Time) error {
	trimmedErr := strings.TrimSpace(errMsg)
	if trimmedErr == "" {
		trimmedErr = "job failed"
	}
	if nextAttemptAt.IsZero() {
		nextAttemptAt = time.Now().UTC()
	}
	nextAttempt := sqliteTimestamp(nextAttemptAt)
	query := `UPDATE indexing_jobs
		 SET status = CASE
				 WHEN attempt_count >= max_attempts THEN ?
				 ELSE ?
			 END,
			 last_error = ?,
			 next_attempt_at = CASE
				 WHEN attempt_count >= max_attempts THEN next_attempt_at
				 ELSE datetime(?)
			 END,
			 started_at = NULL,
			 completed_at = CASE
				 WHEN attempt_count >= max_attempts THEN CURRENT_TIMESTAMP
				 ELSE NULL
			 END,
			 updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND status = ?`
	args := []any{models.IndexJobFailed, models.IndexJobQueued, trimmedErr, nextAttempt, jobID, models.IndexJobInProgress}
	if attempt, ok := ExpectedJobAttemptFromContext(ctx); ok {
		query += ` AND attempt_count = ?`
		args = append(args, attempt)
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *SQLiteDB) GetIndexingJobStatus(ctx context.Context, repoID int64, commitHash string) (*models.IndexingJob, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at, created_at, updated_at, started_at, completed_at
		 FROM indexing_jobs
		 WHERE repo_id = ? AND commit_hash = ?
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`,
		repoID, commitHash,
	)
	job, err := scanSQLiteIndexingJob(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return job, nil
}

func (s *SQLiteDB) getIndexingJobStatusByType(ctx context.Context, repoID int64, commitHash string, jobType models.IndexJobType) (*models.IndexingJob, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at, created_at, updated_at, started_at, completed_at
		 FROM indexing_jobs
		 WHERE repo_id = ? AND commit_hash = ? AND job_type = ?
		 LIMIT 1`,
		repoID, commitHash, jobType,
	)
	job, err := scanSQLiteIndexingJob(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return job, nil
}

func scanSQLiteIndexingJob(row *sql.Row) (*models.IndexingJob, error) {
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

func sqliteTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
}

func (s *SQLiteDB) SetCommitIndex(ctx context.Context, repoID int64, commitHash, indexHash string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO commit_indexes (repo_id, commit_hash, index_hash) VALUES (?, ?, ?)
		 ON CONFLICT(repo_id, commit_hash) DO UPDATE SET
			 index_hash = excluded.index_hash`,
		repoID, commitHash, indexHash)
	return err
}

func (s *SQLiteDB) GetCommitIndex(ctx context.Context, repoID int64, commitHash string) (string, error) {
	var h string
	err := s.db.QueryRowContext(ctx,
		`SELECT index_hash FROM commit_indexes WHERE repo_id = ? AND commit_hash = ?`,
		repoID, commitHash).Scan(&h)
	return h, err
}

func (s *SQLiteDB) SetGitTreeEntryModes(ctx context.Context, repoID int64, gotTreeHash string, modes map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM git_tree_entry_modes WHERE repo_id = ? AND got_tree_hash = ?`,
		repoID, gotTreeHash); err != nil {
		tx.Rollback()
		return err
	}
	if len(modes) == 0 {
		return tx.Commit()
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO git_tree_entry_modes (repo_id, got_tree_hash, entry_name, mode) VALUES (?, ?, ?, ?)
		 ON CONFLICT(repo_id, got_tree_hash, entry_name) DO UPDATE SET mode = excluded.mode`)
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

func (s *SQLiteDB) GetGitTreeEntryModes(ctx context.Context, repoID int64, gotTreeHash string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT entry_name, mode FROM git_tree_entry_modes WHERE repo_id = ? AND got_tree_hash = ?`,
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

func (s *SQLiteDB) UpsertEntityIdentity(ctx context.Context, identity *models.EntityIdentity) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO entity_identities
			(repo_id, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(repo_id, stable_id) DO UPDATE SET
			 name = excluded.name,
			 decl_kind = excluded.decl_kind,
			 receiver = excluded.receiver,
			 last_seen_commit = excluded.last_seen_commit,
			 updated_at = CURRENT_TIMESTAMP`,
		identity.RepoID, identity.StableID, identity.Name, identity.DeclKind, identity.Receiver, identity.FirstSeenCommit, identity.LastSeenCommit)
	return err
}

func (s *SQLiteDB) SetEntityVersion(ctx context.Context, version *models.EntityVersion) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO entity_versions
			(repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(repo_id, commit_hash, path, entity_hash) DO UPDATE SET
			 stable_id = excluded.stable_id,
			 body_hash = excluded.body_hash,
			 name = excluded.name,
			 decl_kind = excluded.decl_kind,
			 receiver = excluded.receiver`,
		version.RepoID, version.StableID, version.CommitHash, version.Path, version.EntityHash, version.BodyHash, version.Name, version.DeclKind, version.Receiver)
	return err
}

func (s *SQLiteDB) ListEntityVersionsByCommit(ctx context.Context, repoID int64, commitHash string) ([]models.EntityVersion, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
		 FROM entity_versions
		 WHERE repo_id = ? AND commit_hash = ? AND stable_id != '` + LineageCompleteMarker + `'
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

func (s *SQLiteDB) CountEntityVersionsByCommitFiltered(ctx context.Context, repoID int64, commitHash, stableID, name, bodyHash string) (int, error) {
	query := `SELECT COUNT(*) FROM entity_versions WHERE repo_id = ? AND commit_hash = ? AND stable_id != '` + LineageCompleteMarker + `'`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(stableID) != "" {
		query += ` AND stable_id = ?`
		args = append(args, stableID)
	}
	if strings.TrimSpace(name) != "" {
		query += ` AND name = ?`
		args = append(args, name)
	}
	if strings.TrimSpace(bodyHash) != "" {
		query += ` AND lower(body_hash) = lower(?)`
		args = append(args, bodyHash)
	}

	var count int
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLiteDB) ListEntityVersionsByCommitFilteredPage(ctx context.Context, repoID int64, commitHash, stableID, name, bodyHash string, limit, offset int) ([]models.EntityVersion, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	query := `SELECT repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
		 FROM entity_versions
		 WHERE repo_id = ? AND commit_hash = ? AND stable_id != '` + LineageCompleteMarker + `'`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(stableID) != "" {
		query += ` AND stable_id = ?`
		args = append(args, stableID)
	}
	if strings.TrimSpace(name) != "" {
		query += ` AND name = ?`
		args = append(args, name)
	}
	if strings.TrimSpace(bodyHash) != "" {
		query += ` AND lower(body_hash) = lower(?)`
		args = append(args, bodyHash)
	}
	query += ` ORDER BY path, entity_hash LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) HasEntityVersionsForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM entity_versions WHERE repo_id = ? AND commit_hash = ? LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteDB) HasLineageCompleteMarker(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM entity_versions WHERE repo_id = ? AND commit_hash = ? AND stable_id = ? LIMIT 1`,
		repoID, commitHash, LineageCompleteMarker).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteDB) SetEntityIndexEntries(ctx context.Context, repoID int64, commitHash string, entries []models.EntityIndexEntry) error {
	if strings.TrimSpace(commitHash) == "" {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM entity_index WHERE repo_id = ? AND commit_hash = ?`,
		repoID, commitHash); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO entity_index_commits (repo_id, commit_hash, symbol_count, updated_at)
		 VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(repo_id, commit_hash) DO UPDATE SET
			 symbol_count = excluded.symbol_count,
			 updated_at = CURRENT_TIMESTAMP`,
		repoID, commitHash, len(entries)); err != nil {
		return err
	}

	if len(entries) == 0 {
		return tx.Commit()
	}

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO entity_index
			(repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(repo_id, commit_hash, symbol_key) DO UPDATE SET
			 file_path = excluded.file_path,
			 stable_id = excluded.stable_id,
			 kind = excluded.kind,
			 name = excluded.name,
			 signature = excluded.signature,
			 receiver = excluded.receiver,
			 language = excluded.language,
			 doc_comment = excluded.doc_comment,
			 start_line = excluded.start_line,
			 end_line = excluded.end_line`)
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

func (s *SQLiteDB) ListEntityIndexEntriesByCommit(ctx context.Context, repoID int64, commitHash, kind string, limit int) ([]models.EntityIndexEntry, error) {
	query := `SELECT repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at
		FROM entity_index
		WHERE repo_id = ? AND commit_hash = ?`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(kind) != "" {
		query += ` AND kind = ?`
		args = append(args, kind)
	}
	query += ` ORDER BY file_path, start_line, name`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSQLiteEntityIndexEntries(rows)
}

func (s *SQLiteDB) SearchEntityIndexEntries(ctx context.Context, repoID int64, commitHash, textQuery, kind string, limit int) ([]models.EntityIndexEntry, error) {
	queryText := strings.TrimSpace(textQuery)
	if queryText == "" {
		return s.ListEntityIndexEntriesByCommit(ctx, repoID, commitHash, kind, limit)
	}

	ftsQuery := sqliteEntityIndexFTSQuery(queryText)
	if strings.TrimSpace(ftsQuery) == "" {
		return s.searchEntityIndexEntriesLike(ctx, repoID, commitHash, queryText, kind, limit)
	}

	stmt := `SELECT e.repo_id, e.commit_hash, e.file_path, e.symbol_key, e.stable_id, e.kind, e.name, e.signature, e.receiver, e.language, e.doc_comment, e.start_line, e.end_line, e.created_at
		FROM entity_index_fts
		JOIN entity_index e ON e.id = entity_index_fts.rowid
		WHERE e.repo_id = ? AND e.commit_hash = ?`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(kind) != "" {
		stmt += ` AND e.kind = ?`
		args = append(args, kind)
	}
	stmt += ` AND entity_index_fts MATCH ?`
	args = append(args, ftsQuery)
	stmt += ` ORDER BY bm25(entity_index_fts), e.name, e.file_path, e.start_line`
	if limit > 0 {
		stmt += ` LIMIT ?`
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return s.searchEntityIndexEntriesLike(ctx, repoID, commitHash, queryText, kind, limit)
	}
	defer rows.Close()
	ftsEntries, err := scanSQLiteEntityIndexEntries(rows)
	if err != nil {
		return nil, err
	}

	// FTS5 prefix search misses infix matches (for example "Order" in "ProcessOrder").
	// Merge LIKE-based substring hits so plain-text search behavior matches Postgres.
	likeEntries, err := s.searchEntityIndexEntriesLike(ctx, repoID, commitHash, queryText, kind, 0)
	if err != nil {
		if limit > 0 && len(ftsEntries) > limit {
			return ftsEntries[:limit], nil
		}
		return ftsEntries, nil
	}

	if len(ftsEntries) == 0 {
		if limit > 0 && len(likeEntries) > limit {
			return likeEntries[:limit], nil
		}
		return likeEntries, nil
	}

	seen := make(map[string]struct{}, len(ftsEntries))
	merged := make([]models.EntityIndexEntry, 0, len(ftsEntries)+len(likeEntries))
	for _, entry := range ftsEntries {
		key := entityIndexEntryKey(entry)
		seen[key] = struct{}{}
		merged = append(merged, entry)
	}
	for _, entry := range likeEntries {
		key := entityIndexEntryKey(entry)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		merged = append(merged, entry)
	}

	if limit > 0 && len(merged) > limit {
		return merged[:limit], nil
	}
	return merged, nil
}

func (s *SQLiteDB) searchEntityIndexEntriesLike(ctx context.Context, repoID int64, commitHash, textQuery, kind string, limit int) ([]models.EntityIndexEntry, error) {
	stmt := `SELECT repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at
		FROM entity_index
		WHERE repo_id = ? AND commit_hash = ?`
	args := []any{repoID, commitHash}
	if strings.TrimSpace(kind) != "" {
		stmt += ` AND kind = ?`
		args = append(args, kind)
	}
	stmt += ` AND (
		instr(lower(name), lower(?)) > 0 OR
		instr(lower(signature), lower(?)) > 0 OR
		instr(lower(doc_comment), lower(?)) > 0
	)`
	args = append(args, textQuery, textQuery, textQuery)
	stmt += ` ORDER BY name, file_path, start_line`
	if limit > 0 {
		stmt += ` LIMIT ?`
		args = append(args, limit)
	}

	rows, err := s.db.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSQLiteEntityIndexEntries(rows)
}

func (s *SQLiteDB) HasEntityIndexForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM entity_index_commits WHERE repo_id = ? AND commit_hash = ? LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func scanSQLiteEntityIndexEntries(rows *sql.Rows) ([]models.EntityIndexEntry, error) {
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

func entityIndexEntryKey(entry models.EntityIndexEntry) string {
	if key := strings.TrimSpace(entry.SymbolKey); key != "" {
		return key
	}
	return strings.Join([]string{
		entry.FilePath,
		entry.Kind,
		entry.Name,
		strconv.Itoa(entry.StartLine),
		strconv.Itoa(entry.EndLine),
	}, "\x00")
}

func sqliteEntityIndexFTSQuery(text string) string {
	parts := strings.Fields(text)
	tokens := make([]string, 0, len(parts))
	for _, part := range parts {
		token := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				return unicode.ToLower(r)
			}
			return -1
		}, part)
		if token == "" {
			continue
		}
		token = strings.ReplaceAll(token, `"`, `""`)
		tokens = append(tokens, `"`+token+`"*`)
	}
	return strings.Join(tokens, " AND ")
}

func (s *SQLiteDB) SetCommitXRefGraph(ctx context.Context, repoID int64, commitHash string, defs []models.XRefDefinition, edges []models.XRefEdge) error {
	if strings.TrimSpace(commitHash) == "" {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM xref_edges WHERE repo_id = ? AND commit_hash = ?`,
		repoID, commitHash); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM xref_definitions WHERE repo_id = ? AND commit_hash = ?`,
		repoID, commitHash); err != nil {
		return err
	}

	if len(defs) > 0 {
		stmt, err := tx.PrepareContext(ctx,
			`INSERT INTO xref_definitions
				(repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(repo_id, commit_hash, entity_id) DO UPDATE SET
				 file = excluded.file,
				 package_name = excluded.package_name,
				 kind = excluded.kind,
				 name = excluded.name,
				 signature = excluded.signature,
				 receiver = excluded.receiver,
				 start_line = excluded.start_line,
				 end_line = excluded.end_line,
				 callable = excluded.callable`)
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
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(repo_id, commit_hash, source_entity_id, target_entity_id, kind) DO UPDATE SET
				 source_file = excluded.source_file,
				 source_line = excluded.source_line,
				 resolution = excluded.resolution,
				 count = excluded.count`)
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

func (s *SQLiteDB) HasXRefGraphForCommit(ctx context.Context, repoID int64, commitHash string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM xref_definitions WHERE repo_id = ? AND commit_hash = ? LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == nil {
		return true, nil
	}
	if err != sql.ErrNoRows {
		return false, err
	}

	err = s.db.QueryRowContext(ctx,
		`SELECT 1 FROM xref_edges WHERE repo_id = ? AND commit_hash = ? LIMIT 1`,
		repoID, commitHash).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteDB) FindXRefDefinitionsByName(ctx context.Context, repoID int64, commitHash, name string) ([]models.XRefDefinition, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at
		 FROM xref_definitions
		 WHERE repo_id = ? AND commit_hash = ? AND name = ?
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

func (s *SQLiteDB) GetXRefDefinition(ctx context.Context, repoID int64, commitHash, entityID string) (*models.XRefDefinition, error) {
	var d models.XRefDefinition
	err := s.db.QueryRowContext(ctx,
		`SELECT repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at
		 FROM xref_definitions
		 WHERE repo_id = ? AND commit_hash = ? AND entity_id = ?`,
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

func (s *SQLiteDB) ListXRefEdgesFrom(ctx context.Context, repoID int64, commitHash, sourceEntityID, kind string) ([]models.XRefEdge, error) {
	query := `SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at
		FROM xref_edges
		WHERE repo_id = ? AND commit_hash = ? AND source_entity_id = ?`
	args := []any{repoID, commitHash, sourceEntityID}
	if strings.TrimSpace(kind) != "" {
		query += ` AND kind = ?`
		args = append(args, kind)
	}
	query += ` ORDER BY target_entity_id, kind`

	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) ListXRefEdgesTo(ctx context.Context, repoID int64, commitHash, targetEntityID, kind string) ([]models.XRefEdge, error) {
	query := `SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at
		FROM xref_edges
		WHERE repo_id = ? AND commit_hash = ? AND target_entity_id = ?`
	args := []any{repoID, commitHash, targetEntityID}
	if strings.TrimSpace(kind) != "" {
		query += ` AND kind = ?`
		args = append(args, kind)
	}
	query += ` ORDER BY source_entity_id, kind`

	rows, err := s.db.QueryContext(ctx, query, args...)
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
