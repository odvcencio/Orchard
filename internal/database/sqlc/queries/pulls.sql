-- name: GetMaxPRNumber :one
SELECT COALESCE(MAX(number), 0)
FROM pull_requests
WHERE repo_id = $1 AND tenant_id = $2;

-- name: CreatePullRequest :one
INSERT INTO pull_requests (repo_id, number, title, body, state, author_id, source_branch, target_branch, source_commit, target_commit, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING id, created_at;

-- name: GetPullRequest :one
SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.author_id,
       u.username AS author_name,
       pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit,
       pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
FROM pull_requests pr
JOIN users u ON u.id = pr.author_id AND u.tenant_id = pr.tenant_id
WHERE pr.repo_id = $1 AND pr.number = $2 AND pr.tenant_id = $3;

-- name: ListPullRequestsPage :many
SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.author_id,
       u.username AS author_name,
       pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit,
       pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
FROM pull_requests pr
JOIN users u ON u.id = pr.author_id AND u.tenant_id = pr.tenant_id
WHERE pr.repo_id = $1 AND pr.tenant_id = $2
ORDER BY pr.number DESC
LIMIT $3 OFFSET $4;

-- name: ListPullRequestsByStatePage :many
SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.author_id,
       u.username AS author_name,
       pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit,
       pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
FROM pull_requests pr
JOIN users u ON u.id = pr.author_id AND u.tenant_id = pr.tenant_id
WHERE pr.repo_id = $1 AND pr.tenant_id = $2 AND pr.state = $3
ORDER BY pr.number DESC
LIMIT $4 OFFSET $5;

-- name: UpdatePullRequest :exec
UPDATE pull_requests
SET title = $1, body = $2, state = $3, source_commit = $4, target_commit = $5,
    merge_commit = $6, merge_method = $7, merged_at = $8
WHERE id = $9 AND tenant_id = $10;

-- name: CreatePRComment :one
INSERT INTO pr_comments (pr_id, author_id, body, file_path, entity_key, entity_stable_id, line_number, commit_hash, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, created_at;

-- name: ListPRCommentsPage :many
SELECT c.id, c.pr_id, c.author_id, u.username AS author_name, c.body, c.file_path,
       c.entity_key, c.entity_stable_id, c.line_number, c.commit_hash, c.created_at
FROM pr_comments c
JOIN users u ON u.id = c.author_id AND u.tenant_id = c.tenant_id
WHERE c.pr_id = $1 AND c.tenant_id = $2
ORDER BY c.created_at
LIMIT $3 OFFSET $4;

-- name: DeletePRComment :execrows
DELETE FROM pr_comments
WHERE id = $1 AND author_id = $2 AND tenant_id = $3;

-- name: CreatePRReview :one
INSERT INTO pr_reviews (pr_id, author_id, state, body, commit_hash, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, created_at;

-- name: ListPRReviewsPage :many
SELECT r.id, r.pr_id, r.author_id, u.username AS author_name, r.state, r.body, r.commit_hash, r.created_at
FROM pr_reviews r
JOIN users u ON u.id = r.author_id AND u.tenant_id = r.tenant_id
WHERE r.pr_id = $1 AND r.tenant_id = $2
ORDER BY r.created_at
LIMIT $3 OFFSET $4;

-- name: UpsertBranchProtectionRule :one
INSERT INTO branch_protection_rules (
    repo_id, branch, enabled, require_approvals, required_approvals,
    require_status_checks, require_entity_owner_approval, require_lint_pass,
    require_no_new_dead_code, require_signed_commits, required_checks_csv
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT(repo_id, branch) DO UPDATE SET
    enabled = EXCLUDED.enabled,
    require_approvals = EXCLUDED.require_approvals,
    required_approvals = EXCLUDED.required_approvals,
    require_status_checks = EXCLUDED.require_status_checks,
    require_entity_owner_approval = EXCLUDED.require_entity_owner_approval,
    require_lint_pass = EXCLUDED.require_lint_pass,
    require_no_new_dead_code = EXCLUDED.require_no_new_dead_code,
    require_signed_commits = EXCLUDED.require_signed_commits,
    required_checks_csv = EXCLUDED.required_checks_csv,
    updated_at = NOW()
RETURNING id, repo_id, branch, enabled, require_approvals, required_approvals,
    require_status_checks, require_entity_owner_approval, require_lint_pass,
    require_no_new_dead_code, require_signed_commits, required_checks_csv,
    created_at, updated_at;

-- name: GetBranchProtectionRule :one
SELECT id, repo_id, branch, enabled, require_approvals, required_approvals,
       require_status_checks, require_entity_owner_approval, require_lint_pass,
       require_no_new_dead_code, require_signed_commits, required_checks_csv,
       created_at, updated_at
FROM branch_protection_rules
WHERE repo_id = $1 AND branch = $2;

-- name: DeleteBranchProtectionRule :exec
DELETE FROM branch_protection_rules
WHERE repo_id = $1 AND branch = $2;

-- name: UpsertPRCheckRun :one
INSERT INTO pr_check_runs (
    pr_id, name, status, conclusion, details_url, external_id, head_commit
) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT(pr_id, name) DO UPDATE SET
    status = EXCLUDED.status,
    conclusion = EXCLUDED.conclusion,
    details_url = EXCLUDED.details_url,
    external_id = EXCLUDED.external_id,
    head_commit = EXCLUDED.head_commit,
    updated_at = NOW()
RETURNING id, pr_id, name, status, conclusion, details_url, external_id, head_commit, created_at, updated_at;

-- name: ListPRCheckRunsPage :many
SELECT id, pr_id, name, status, conclusion, details_url, external_id, head_commit, created_at, updated_at
FROM pr_check_runs
WHERE pr_id = $1
ORDER BY updated_at DESC, id DESC
LIMIT $2 OFFSET $3;
