-- Hash Mapping

-- name: SetHashMapping :exec
INSERT INTO hash_mapping (repo_id, got_hash, git_hash, object_type)
VALUES ($1, $2, $3, $4)
ON CONFLICT (repo_id, git_hash) DO UPDATE SET
    got_hash = EXCLUDED.got_hash,
    object_type = EXCLUDED.object_type;

-- name: GetGotHash :one
SELECT got_hash FROM hash_mapping
WHERE repo_id = $1 AND git_hash = $2;

-- name: GetGitHash :one
SELECT git_hash FROM hash_mapping
WHERE repo_id = $1 AND got_hash = $2;

-- Commit Metadata

-- name: UpsertCommitMetadata :exec
INSERT INTO commit_metadata (repo_id, commit_hash, generation, parent_count)
VALUES ($1, $2, $3, $4)
ON CONFLICT (repo_id, commit_hash) DO UPDATE SET
    generation = EXCLUDED.generation,
    parent_count = EXCLUDED.parent_count,
    updated_at = NOW();

-- name: GetCommitMetadata :one
SELECT repo_id, commit_hash, generation, parent_count, created_at, updated_at
FROM commit_metadata
WHERE repo_id = $1 AND commit_hash = $2;

-- Merge Base Cache

-- name: SetMergeBaseCache :exec
INSERT INTO merge_base_cache (repo_id, left_hash, right_hash, base_hash)
VALUES ($1, $2, $3, $4)
ON CONFLICT(repo_id, left_hash, right_hash) DO UPDATE SET
    base_hash = EXCLUDED.base_hash,
    updated_at = NOW();

-- name: GetMergeBaseCache :one
SELECT base_hash FROM merge_base_cache
WHERE repo_id = $1 AND left_hash = $2 AND right_hash = $3;

-- Indexing Jobs

-- name: EnqueueIndexingJob :one
INSERT INTO indexing_jobs (
    repo_id, commit_hash, job_type, status, attempt_count, max_attempts, last_error, next_attempt_at
) VALUES ($1, $2, $3, $4, 0, $5, '', $6)
ON CONFLICT (repo_id, commit_hash, job_type) DO UPDATE SET
    status = CASE
        WHEN indexing_jobs.status = 'completed' THEN indexing_jobs.status
        ELSE 'queued'
    END,
    last_error = CASE
        WHEN indexing_jobs.status = 'completed' THEN indexing_jobs.last_error
        ELSE ''
    END,
    next_attempt_at = CASE
        WHEN indexing_jobs.status = 'completed' THEN indexing_jobs.next_attempt_at
        ELSE EXCLUDED.next_attempt_at
    END,
    completed_at = CASE
        WHEN indexing_jobs.status = 'completed' THEN indexing_jobs.completed_at
        ELSE NULL
    END,
    updated_at = CASE
        WHEN indexing_jobs.status = 'completed' THEN indexing_jobs.updated_at
        ELSE NOW()
    END
RETURNING id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts,
    last_error, next_attempt_at, created_at, updated_at, started_at, completed_at;

-- name: ClaimIndexingJob :one
WITH next_job AS (
    SELECT id
    FROM indexing_jobs
    WHERE status = 'queued'
      AND next_attempt_at <= NOW()
    ORDER BY next_attempt_at ASC, id ASC
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE indexing_jobs j
SET status = 'in_progress',
    attempt_count = j.attempt_count + 1,
    started_at = NOW(),
    completed_at = NULL,
    updated_at = NOW()
FROM next_job
WHERE j.id = next_job.id
RETURNING j.id, j.repo_id, j.commit_hash, j.job_type, j.status, j.attempt_count,
    j.max_attempts, j.last_error, j.next_attempt_at, j.created_at, j.updated_at,
    j.started_at, j.completed_at;

-- name: CompleteIndexingJob :execrows
UPDATE indexing_jobs
SET status = $1,
    last_error = $2,
    completed_at = NOW(),
    updated_at = NOW()
WHERE id = $3 AND status = 'in_progress';

-- name: RequeueIndexingJobToQueued :exec
UPDATE indexing_jobs
SET status = 'queued',
    last_error = $1,
    next_attempt_at = $2,
    started_at = NULL,
    completed_at = NULL,
    updated_at = NOW()
WHERE id = $3 AND status = 'in_progress' AND attempt_count < max_attempts;

-- name: RequeueIndexingJobToFailed :exec
UPDATE indexing_jobs
SET status = 'failed',
    last_error = $1,
    completed_at = NOW(),
    updated_at = NOW()
WHERE id = $2 AND status = 'in_progress' AND attempt_count >= max_attempts;

-- name: GetIndexingJobStatus :one
SELECT id, repo_id, commit_hash, job_type, status, attempt_count, max_attempts,
       last_error, next_attempt_at, created_at, updated_at, started_at, completed_at
FROM indexing_jobs
WHERE repo_id = $1 AND commit_hash = $2
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- Commit Indexes

-- name: SetCommitIndex :exec
INSERT INTO commit_indexes (repo_id, commit_hash, index_hash)
VALUES ($1, $2, $3)
ON CONFLICT (repo_id, commit_hash) DO UPDATE SET
    index_hash = EXCLUDED.index_hash;

-- name: GetCommitIndex :one
SELECT index_hash FROM commit_indexes
WHERE repo_id = $1 AND commit_hash = $2;

-- Git Tree Entry Modes

-- name: DeleteGitTreeEntryModes :exec
DELETE FROM git_tree_entry_modes
WHERE repo_id = $1 AND got_tree_hash = $2;

-- name: InsertGitTreeEntryMode :exec
INSERT INTO git_tree_entry_modes (repo_id, got_tree_hash, entry_name, mode)
VALUES ($1, $2, $3, $4)
ON CONFLICT (repo_id, got_tree_hash, entry_name) DO UPDATE SET mode = EXCLUDED.mode;

-- name: GetGitTreeEntryModes :many
SELECT entry_name, mode FROM git_tree_entry_modes
WHERE repo_id = $1 AND got_tree_hash = $2;

-- Entity Identities

-- name: UpsertEntityIdentity :exec
INSERT INTO entity_identities
    (repo_id, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (repo_id, stable_id) DO UPDATE SET
    name = EXCLUDED.name,
    decl_kind = EXCLUDED.decl_kind,
    receiver = EXCLUDED.receiver,
    last_seen_commit = EXCLUDED.last_seen_commit,
    updated_at = NOW();

-- Entity Versions

-- name: SetEntityVersion :exec
INSERT INTO entity_versions
    (repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (repo_id, commit_hash, path, entity_hash) DO UPDATE SET
    stable_id = EXCLUDED.stable_id,
    body_hash = EXCLUDED.body_hash,
    name = EXCLUDED.name,
    decl_kind = EXCLUDED.decl_kind,
    receiver = EXCLUDED.receiver;

-- name: ListEntityVersionsByCommit :many
SELECT repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
FROM entity_versions
WHERE repo_id = $1 AND commit_hash = $2
ORDER BY path, entity_hash;

-- name: HasEntityVersionsForCommit :one
SELECT 1 FROM entity_versions
WHERE repo_id = $1 AND commit_hash = $2
LIMIT 1;

-- name: CountEntityVersionsByCommit :one
SELECT COUNT(*) FROM entity_versions
WHERE repo_id = $1 AND commit_hash = $2;

-- Entity Index

-- name: DeleteEntityIndexByCommit :exec
DELETE FROM entity_index
WHERE repo_id = $1 AND commit_hash = $2;

-- name: UpsertEntityIndexCommit :exec
INSERT INTO entity_index_commits (repo_id, commit_hash, symbol_count, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (repo_id, commit_hash) DO UPDATE SET
    symbol_count = EXCLUDED.symbol_count,
    updated_at = NOW();

-- name: InsertEntityIndexEntry :exec
INSERT INTO entity_index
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
    end_line = EXCLUDED.end_line;

-- name: ListEntityIndexEntriesByCommit :many
SELECT repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature,
       receiver, language, doc_comment, start_line, end_line, created_at
FROM entity_index
WHERE repo_id = $1 AND commit_hash = $2
ORDER BY file_path, start_line, name;

-- name: ListEntityIndexEntriesByCommitAndKind :many
SELECT repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature,
       receiver, language, doc_comment, start_line, end_line, created_at
FROM entity_index
WHERE repo_id = $1 AND commit_hash = $2 AND kind = $3
ORDER BY file_path, start_line, name;

-- name: HasEntityIndexForCommit :one
SELECT 1 FROM entity_index_commits
WHERE repo_id = $1 AND commit_hash = $2
LIMIT 1;

-- XRef Definitions

-- name: DeleteXRefEdgesByCommit :exec
DELETE FROM xref_edges
WHERE repo_id = $1 AND commit_hash = $2;

-- name: DeleteXRefDefinitionsByCommit :exec
DELETE FROM xref_definitions
WHERE repo_id = $1 AND commit_hash = $2;

-- name: InsertXRefDefinition :exec
INSERT INTO xref_definitions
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
    callable = EXCLUDED.callable;

-- name: InsertXRefEdge :exec
INSERT INTO xref_edges
    (repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (repo_id, commit_hash, source_entity_id, target_entity_id, kind) DO UPDATE SET
    source_file = EXCLUDED.source_file,
    source_line = EXCLUDED.source_line,
    resolution = EXCLUDED.resolution,
    count = EXCLUDED.count;

-- name: HasXRefDefinitionsForCommit :one
SELECT 1 FROM xref_definitions
WHERE repo_id = $1 AND commit_hash = $2
LIMIT 1;

-- name: HasXRefEdgesForCommit :one
SELECT 1 FROM xref_edges
WHERE repo_id = $1 AND commit_hash = $2
LIMIT 1;

-- name: FindXRefDefinitionsByName :many
SELECT repo_id, commit_hash, entity_id, file, package_name, kind, name, signature,
       receiver, start_line, end_line, callable, created_at
FROM xref_definitions
WHERE repo_id = $1 AND commit_hash = $2 AND name = $3
ORDER BY file, start_line, entity_id;

-- name: GetXRefDefinition :one
SELECT repo_id, commit_hash, entity_id, file, package_name, kind, name, signature,
       receiver, start_line, end_line, callable, created_at
FROM xref_definitions
WHERE repo_id = $1 AND commit_hash = $2 AND entity_id = $3;

-- name: ListXRefEdgesFrom :many
SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind,
       source_file, source_line, resolution, count, created_at
FROM xref_edges
WHERE repo_id = $1 AND commit_hash = $2 AND source_entity_id = $3
ORDER BY target_entity_id, kind;

-- name: ListXRefEdgesFromByKind :many
SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind,
       source_file, source_line, resolution, count, created_at
FROM xref_edges
WHERE repo_id = $1 AND commit_hash = $2 AND source_entity_id = $3 AND kind = $4
ORDER BY target_entity_id, kind;

-- name: ListXRefEdgesTo :many
SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind,
       source_file, source_line, resolution, count, created_at
FROM xref_edges
WHERE repo_id = $1 AND commit_hash = $2 AND target_entity_id = $3
ORDER BY source_entity_id, kind;

-- name: ListXRefEdgesToByKind :many
SELECT repo_id, commit_hash, source_entity_id, target_entity_id, kind,
       source_file, source_line, resolution, count, created_at
FROM xref_edges
WHERE repo_id = $1 AND commit_hash = $2 AND target_entity_id = $3 AND kind = $4
ORDER BY source_entity_id, kind;

-- Clone Repo Metadata (bulk copy operations)

-- name: CloneHashMappings :exec
INSERT INTO hash_mapping (repo_id, git_hash, got_hash, object_type)
SELECT $1, src.git_hash, src.got_hash, src.object_type
FROM hash_mapping src
WHERE src.repo_id = $2;

-- name: CloneCommitMetadata :exec
INSERT INTO commit_metadata (repo_id, commit_hash, generation, parent_count, created_at, updated_at)
SELECT $1, src.commit_hash, src.generation, src.parent_count, src.created_at, src.updated_at
FROM commit_metadata src
WHERE src.repo_id = $2;

-- name: CloneMergeBaseCache :exec
INSERT INTO merge_base_cache (repo_id, left_hash, right_hash, base_hash, created_at, updated_at)
SELECT $1, src.left_hash, src.right_hash, src.base_hash, src.created_at, src.updated_at
FROM merge_base_cache src
WHERE src.repo_id = $2;

-- name: CloneCommitIndexes :exec
INSERT INTO commit_indexes (repo_id, commit_hash, index_hash, created_at)
SELECT $1, src.commit_hash, src.index_hash, src.created_at
FROM commit_indexes src
WHERE src.repo_id = $2;

-- name: CloneGitTreeEntryModes :exec
INSERT INTO git_tree_entry_modes (repo_id, got_tree_hash, entry_name, mode, created_at)
SELECT $1, src.got_tree_hash, src.entry_name, src.mode, src.created_at
FROM git_tree_entry_modes src
WHERE src.repo_id = $2;

-- name: CloneEntityIdentities :exec
INSERT INTO entity_identities (repo_id, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit, created_at, updated_at)
SELECT $1, src.stable_id, src.name, src.decl_kind, src.receiver, src.first_seen_commit, src.last_seen_commit, src.created_at, src.updated_at
FROM entity_identities src
WHERE src.repo_id = $2;

-- name: CloneEntityVersions :exec
INSERT INTO entity_versions (repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at)
SELECT $1, src.stable_id, src.commit_hash, src.path, src.entity_hash, src.body_hash, src.name, src.decl_kind, src.receiver, src.created_at
FROM entity_versions src
WHERE src.repo_id = $2;

-- name: CloneEntityIndexCommits :exec
INSERT INTO entity_index_commits (repo_id, commit_hash, symbol_count, created_at, updated_at)
SELECT $1, src.commit_hash, src.symbol_count, src.created_at, src.updated_at
FROM entity_index_commits src
WHERE src.repo_id = $2;

-- name: CloneEntityIndex :exec
INSERT INTO entity_index
    (repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at)
SELECT $1, src.commit_hash, src.file_path, src.symbol_key, src.stable_id, src.kind, src.name, src.signature, src.receiver, src.language, src.doc_comment, src.start_line, src.end_line, src.created_at
FROM entity_index src
WHERE src.repo_id = $2;

-- name: CloneXRefDefinitions :exec
INSERT INTO xref_definitions (repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at)
SELECT $1, src.commit_hash, src.entity_id, src.file, src.package_name, src.kind, src.name, src.signature, src.receiver, src.start_line, src.end_line, src.callable, src.created_at
FROM xref_definitions src
WHERE src.repo_id = $2;

-- name: CloneXRefEdges :exec
INSERT INTO xref_edges (repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at)
SELECT $1, src.commit_hash, src.source_entity_id, src.target_entity_id, src.kind, src.source_file, src.source_line, src.resolution, src.count, src.created_at
FROM xref_edges src
WHERE src.repo_id = $2;
