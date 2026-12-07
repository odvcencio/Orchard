-- name: CreateUser :one
INSERT INTO users (username, email, password_hash, is_admin, tenant_id)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, username, email, password_hash, is_admin, created_at, tenant_id;

-- name: GetUserByID :one
SELECT id, username, email, password_hash, is_admin, created_at
FROM users
WHERE id = $1 AND tenant_id = $2;

-- name: GetUserByUsername :one
SELECT id, username, email, password_hash, is_admin, created_at
FROM users
WHERE username = $1 AND tenant_id = $2;

-- name: GetUserByEmail :one
SELECT id, username, email, password_hash, is_admin, created_at
FROM users
WHERE email = $1 AND tenant_id = $2;

-- name: UpdateUserPassword :exec
UPDATE users
SET password_hash = $1
WHERE id = $2 AND tenant_id = $3;

-- name: UpdateUserProfile :exec
UPDATE users
SET username = $1, email = $2
WHERE id = $3 AND tenant_id = $4;

-- name: HasVerifiedEmail :one
SELECT 1
FROM magic_link_tokens m
JOIN users u ON u.id = m.user_id
WHERE m.user_id = $1
  AND m.used_at IS NOT NULL
  AND u.tenant_id = $2
LIMIT 1;

-- name: HasWebAuthnCredential :one
SELECT 1
FROM webauthn_credentials c
JOIN users u ON u.id = c.user_id
WHERE c.user_id = $1
  AND u.tenant_id = $2
LIMIT 1;

-- name: CreateMagicLinkToken :one
INSERT INTO magic_link_tokens (user_id, token_hash, expires_at)
VALUES ($1, $2, $3)
RETURNING id, created_at;

-- name: GetMagicLinkTokenForConsume :one
SELECT m.id, u.id, u.username, u.email, u.password_hash, u.is_admin, u.created_at
FROM magic_link_tokens m
JOIN users u ON u.id = m.user_id
WHERE m.token_hash = $1 AND m.used_at IS NULL AND m.expires_at > $2
FOR UPDATE;

-- name: ConsumeMagicLinkToken :execrows
UPDATE magic_link_tokens
SET used_at = $1
WHERE id = $2 AND used_at IS NULL;

-- name: CreateSSHAuthChallenge :exec
INSERT INTO ssh_auth_challenges (id, user_id, fingerprint, challenge, expires_at)
VALUES ($1, $2, $3, $4, $5);

-- name: GetSSHAuthChallengeForConsume :one
SELECT id, user_id, fingerprint, challenge, expires_at, used_at, created_at
FROM ssh_auth_challenges
WHERE id = $1 AND used_at IS NULL AND expires_at > $2
FOR UPDATE;

-- name: ConsumeSSHAuthChallenge :execrows
UPDATE ssh_auth_challenges
SET used_at = $1
WHERE id = $2 AND used_at IS NULL;

-- name: CreateWebAuthnCredential :one
INSERT INTO webauthn_credentials (user_id, credential_id, data_json)
VALUES ($1, $2, $3)
RETURNING id, created_at;

-- name: ListWebAuthnCredentials :many
SELECT id, user_id, credential_id, data_json, created_at, last_used_at
FROM webauthn_credentials
WHERE user_id = $1
ORDER BY created_at DESC;

-- name: UpdateWebAuthnCredential :exec
UPDATE webauthn_credentials
SET data_json = $1, last_used_at = $2
WHERE user_id = $3 AND credential_id = $4;

-- name: DeleteWebAuthnCredential :exec
DELETE FROM webauthn_credentials
WHERE id = $1 AND user_id = $2;

-- name: CreateWebAuthnSession :exec
INSERT INTO webauthn_sessions (id, user_id, flow, data_json, expires_at)
VALUES ($1, $2, $3, $4, $5);

-- name: GetWebAuthnSessionForConsume :one
SELECT id, user_id, flow, data_json, expires_at, used_at, created_at
FROM webauthn_sessions
WHERE id = $1 AND flow = $2 AND used_at IS NULL AND expires_at > $3
FOR UPDATE;

-- name: ConsumeWebAuthnSession :execrows
UPDATE webauthn_sessions
SET used_at = $1
WHERE id = $2 AND used_at IS NULL;

-- name: CreateSSHKey :one
INSERT INTO ssh_keys (user_id, name, fingerprint, public_key, key_type)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, created_at;

-- name: ListSSHKeys :many
SELECT id, user_id, name, fingerprint, public_key, key_type, created_at
FROM ssh_keys
WHERE user_id = $1;

-- name: GetSSHKeyByFingerprint :one
SELECT id, user_id, name, fingerprint, public_key, key_type, created_at
FROM ssh_keys
WHERE fingerprint = $1;

-- name: DeleteSSHKey :exec
DELETE FROM ssh_keys
WHERE id = $1 AND user_id = $2;

-- name: UpsertUserEntitlement :exec
INSERT INTO user_entitlements (
    user_id, feature, source, external_customer_id, active, expires_at, metadata_json, tenant_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (tenant_id, user_id, feature) DO UPDATE SET
    source = EXCLUDED.source,
    external_customer_id = EXCLUDED.external_customer_id,
    active = EXCLUDED.active,
    expires_at = EXCLUDED.expires_at,
    metadata_json = EXCLUDED.metadata_json,
    updated_at = NOW();

-- name: HasUserEntitlement :one
SELECT 1
FROM user_entitlements
WHERE user_id = $1
  AND feature = $2
  AND active = TRUE
  AND (expires_at IS NULL OR expires_at > $3)
  AND tenant_id = $4
LIMIT 1;

-- name: GetUserEntitlements :many
SELECT id, user_id, feature, source, external_customer_id, active, expires_at, metadata_json, created_at, updated_at
FROM user_entitlements
WHERE user_id = $1 AND tenant_id = $2;

-- name: CreateInterestSignup :one
INSERT INTO interest_signups (email, name, company, message, source, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id, created_at;

-- name: ListInterestSignupsPage :many
SELECT id, email, name, company, message, source, created_at
FROM interest_signups
WHERE tenant_id = $1
ORDER BY created_at DESC, id DESC
LIMIT $2 OFFSET $3;
