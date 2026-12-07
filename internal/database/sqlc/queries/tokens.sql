-- name: CreateRepoRunnerToken :one
INSERT INTO repo_runner_tokens (
    repo_id, name, token_hash, token_prefix, created_by_user_id, expires_at, revoked_at, tenant_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING id, created_at, last_used_at;

-- name: ListRepoRunnerTokens :many
SELECT id, repo_id, name, token_prefix, created_by_user_id, created_at, last_used_at, expires_at, revoked_at
FROM repo_runner_tokens
WHERE repo_id = $1 AND tenant_id = $2
ORDER BY created_at DESC, id DESC;

-- name: RevokeRepoRunnerToken :exec
UPDATE repo_runner_tokens
SET revoked_at = COALESCE(revoked_at, NOW())
WHERE repo_id = $1 AND id = $2 AND tenant_id = $3;

-- name: GetRepoRunnerTokenByHash :one
SELECT id, repo_id, name, token_hash, token_prefix, created_by_user_id, created_at, last_used_at, expires_at, revoked_at
FROM repo_runner_tokens
WHERE token_hash = $1 AND tenant_id = $2;

-- name: TouchRepoRunnerTokenUsed :exec
UPDATE repo_runner_tokens
SET last_used_at = $1
WHERE id = $2 AND tenant_id = $3;

-- name: CreateAgentToken :one
INSERT INTO agent_tokens (
    user_id, repo_id, name, token_hash, token_prefix, agent_type, scopes, expires_at, revoked_at, tenant_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING id, created_at, last_used_at;

-- name: ListAgentTokens :many
SELECT t.id, t.user_id, t.repo_id, t.name, t.token_prefix, t.agent_type, t.scopes,
       t.created_at, t.last_used_at, t.expires_at, t.revoked_at,
       COALESCE(u.username, o.name, '') AS repo_owner,
       COALESCE(r.name, '') AS repo_name
FROM agent_tokens t
LEFT JOIN repositories r ON r.id = t.repo_id
LEFT JOIN users u ON u.id = r.owner_user_id
LEFT JOIN orgs o ON o.id = r.owner_org_id
WHERE t.user_id = $1 AND t.tenant_id = $2
ORDER BY t.created_at DESC, t.id DESC;

-- name: ListAgentTokensForRepo :many
SELECT t.id, t.user_id, t.repo_id, t.name, t.token_prefix, t.agent_type, t.scopes,
       t.created_at, t.last_used_at, t.expires_at, t.revoked_at
FROM agent_tokens t
WHERE t.repo_id = $1 AND t.tenant_id = $2
ORDER BY t.created_at DESC, t.id DESC;

-- name: RevokeAgentToken :exec
UPDATE agent_tokens
SET revoked_at = COALESCE(revoked_at, NOW())
WHERE user_id = $1 AND id = $2 AND tenant_id = $3;

-- name: GetAgentTokenByHash :one
SELECT id, user_id, repo_id, name, token_hash, token_prefix, agent_type, scopes,
       created_at, last_used_at, expires_at, revoked_at
FROM agent_tokens
WHERE token_hash = $1 AND tenant_id = $2;

-- name: TouchAgentTokenUsed :exec
UPDATE agent_tokens
SET last_used_at = $1
WHERE id = $2 AND tenant_id = $3;
