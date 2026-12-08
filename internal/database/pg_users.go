package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Users ---

func (p *PostgresDB) CreateUser(ctx context.Context, u *models.User) error {
	tenantID := tenantIDForContext(ctx)
	var verifiedAt *time.Time
	if u.EmailVerified {
		if u.EmailVerifiedAt != nil {
			verifiedAt = u.EmailVerifiedAt
		} else {
			now := time.Now().UTC()
			verifiedAt = &now
			u.EmailVerifiedAt = verifiedAt
		}
	}
	return p.db.QueryRowContext(ctx,
		`INSERT INTO users (username, email, password_hash, is_admin, email_verified, email_verified_at, tenant_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id, created_at`,
		u.Username, u.Email, u.PasswordHash, u.IsAdmin, u.EmailVerified, verifiedAt, tenantID).Scan(&u.ID, &u.CreatedAt)
}

func (p *PostgresDB) GetUserByID(ctx context.Context, id int64) (*models.User, error) {
	tenantID := tenantIDForContext(ctx)
	return p.scanUser(p.db.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE id = $1 AND tenant_id = $2`, id, tenantID))
}

func (p *PostgresDB) GetUsersByIDs(ctx context.Context, ids []int64) (map[int64]*models.User, error) {
	result := make(map[int64]*models.User, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	tenantID := tenantIDForContext(ctx)
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids)+1)
	args[0] = tenantID
	for i, id := range ids {
		placeholders[i] = fmt.Sprintf("$%d", i+2)
		args[i+1] = id
	}
	query := `SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE tenant_id = $1 AND id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		u := &models.User{}
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.EmailVerified, &u.EmailVerifiedAt, &u.CreatedAt); err != nil {
			return nil, err
		}
		result[u.ID] = u
	}
	return result, rows.Err()
}

func (p *PostgresDB) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	tenantID := tenantIDForContext(ctx)
	return p.scanUser(p.db.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE username = $1 AND tenant_id = $2`, username, tenantID))
}

func (p *PostgresDB) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	tenantID := tenantIDForContext(ctx)
	return p.scanUser(p.db.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE email = $1 AND tenant_id = $2`, email, tenantID))
}

func (p *PostgresDB) HasVerifiedEmail(ctx context.Context, userID int64) (bool, error) {
	tenantID := tenantIDForContext(ctx)
	var exists int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1 FROM users
		 WHERE id = $1
		   AND tenant_id = $2
		   AND email_verified_at IS NOT NULL
		 LIMIT 1`,
		userID, tenantID,
	).Scan(&exists)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return exists == 1, nil
}

func (p *PostgresDB) HasWebAuthnCredential(ctx context.Context, userID int64) (bool, error) {
	tenantID := tenantIDForContext(ctx)
	var exists int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1
		 FROM webauthn_credentials c
		 JOIN users u ON u.id = c.user_id
		 WHERE c.user_id = $1
		   AND u.tenant_id = $2
		 LIMIT 1`,
		userID, tenantID,
	).Scan(&exists)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return exists == 1, nil
}

func (p *PostgresDB) scanUser(row *sql.Row) (*models.User, error) {
	u := &models.User{}
	if err := row.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.EmailVerified, &u.EmailVerifiedAt, &u.CreatedAt); err != nil {
		return nil, err
	}
	return u, nil
}

func (p *PostgresDB) MarkEmailVerified(ctx context.Context, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE users SET email_verified = TRUE, email_verified_at = NOW() WHERE id = $1 AND tenant_id = $2`,
		userID, tenantID)
	return err
}

func (p *PostgresDB) UpdateUserPassword(ctx context.Context, userID int64, passwordHash string) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `UPDATE users SET password_hash = $1 WHERE id = $2 AND tenant_id = $3`, passwordHash, userID, tenantID)
	return err
}

func (p *PostgresDB) UpdateUserProfile(ctx context.Context, userID int64, username, email string) error {
	tenantID := tenantIDForContext(ctx)
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var oldEmail string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, userID, tenantID).Scan(&oldEmail); err != nil {
		return err
	}
	emailChanged := !strings.EqualFold(strings.TrimSpace(oldEmail), strings.TrimSpace(email))
	if _, err := tx.ExecContext(ctx,
		`UPDATE users
		 SET username = $1,
		     email = $2,
		     email_verified = CASE WHEN LOWER(email) = LOWER($2) THEN email_verified ELSE FALSE END,
		     email_verified_at = CASE WHEN LOWER(email) = LOWER($2) THEN email_verified_at ELSE NULL END
		 WHERE id = $3 AND tenant_id = $4`,
		username, email, userID, tenantID,
	); err != nil {
		return err
	}
	if emailChanged {
		if _, err := tx.ExecContext(ctx,
			`UPDATE magic_link_tokens SET used_at = NOW() WHERE user_id = $1 AND used_at IS NULL`,
			userID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// WithUserEntitlementLock serializes per-user entitlement mutations across
// replicas using a transaction-scoped PostgreSQL advisory lock.
func (p *PostgresDB) WithUserEntitlementLock(ctx context.Context, userID int64, fn func(context.Context) error) error {
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(70421, $1)`, userID); err != nil {
		return err
	}
	if err := fn(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func (p *PostgresDB) UpsertUserEntitlement(ctx context.Context, entitlement *models.UserEntitlement) error {
	if entitlement == nil {
		return fmt.Errorf("entitlement is required")
	}
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO user_entitlements (
			user_id, feature, source, external_customer_id, active, expires_at, metadata_json, tenant_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (tenant_id, user_id, feature) DO UPDATE SET
			source = EXCLUDED.source,
			external_customer_id = EXCLUDED.external_customer_id,
			active = EXCLUDED.active,
			expires_at = EXCLUDED.expires_at,
			metadata_json = EXCLUDED.metadata_json,
			updated_at = NOW()`,
		entitlement.UserID,
		entitlement.Feature,
		entitlement.Source,
		entitlement.ExternalCustomerID,
		entitlement.Active,
		entitlement.ExpiresAt,
		entitlement.MetadataJSON,
		tenantID,
	)
	return err
}

func (p *PostgresDB) HasUserEntitlement(ctx context.Context, userID int64, feature string, at time.Time) (bool, error) {
	tenantID := tenantIDForContext(ctx)
	var exists int
	err := p.db.QueryRowContext(ctx,
		`SELECT 1
		 FROM user_entitlements
		 WHERE user_id = $1
		   AND feature = $2
		   AND active = TRUE
		   AND (expires_at IS NULL OR expires_at > $3)
		   AND tenant_id = $4
		 LIMIT 1`,
		userID,
		feature,
		at,
		tenantID,
	).Scan(&exists)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return exists == 1, nil
}

func (p *PostgresDB) GetUserEntitlements(ctx context.Context, userID int64) ([]*models.UserEntitlement, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, user_id, feature, source, external_customer_id, active, expires_at, metadata_json, created_at, updated_at
		 FROM user_entitlements WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*models.UserEntitlement
	for rows.Next() {
		e := &models.UserEntitlement{}
		if err := rows.Scan(&e.ID, &e.UserID, &e.Feature, &e.Source, &e.ExternalCustomerID, &e.Active, &e.ExpiresAt, &e.MetadataJSON, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}

func (p *PostgresDB) CreateMagicLinkToken(ctx context.Context, token *models.MagicLinkToken) error {
	return p.db.QueryRowContext(ctx,
		`INSERT INTO magic_link_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3) RETURNING id, created_at`,
		token.UserID, token.TokenHash, token.ExpiresAt).Scan(&token.ID, &token.CreatedAt)
}

func (p *PostgresDB) ConsumeMagicLinkToken(ctx context.Context, tokenHash string, now time.Time) (*models.User, error) {
	tx, err := p.beginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var tokenID int64
	u := &models.User{}
	err = tx.QueryRowContext(ctx,
		`SELECT m.id, u.id, u.username, u.email, u.password_hash, u.is_admin, u.email_verified, u.email_verified_at, u.created_at
		 FROM magic_link_tokens m
		 JOIN users u ON u.id = m.user_id
		 WHERE m.token_hash = $1 AND m.used_at IS NULL AND m.expires_at > $2
		 FOR UPDATE`,
		tokenHash, now).Scan(&tokenID, &u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.EmailVerified, &u.EmailVerifiedAt, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE magic_link_tokens SET used_at = $1 WHERE id = $2 AND used_at IS NULL`, now, tokenID)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return nil, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return u, nil
}

func (p *PostgresDB) CreateSSHAuthChallenge(ctx context.Context, challenge *models.SSHAuthChallenge) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO ssh_auth_challenges (id, user_id, fingerprint, challenge, expires_at) VALUES ($1, $2, $3, $4, $5)`,
		challenge.ID, challenge.UserID, challenge.Fingerprint, challenge.Challenge, challenge.ExpiresAt)
	return err
}

func (p *PostgresDB) ConsumeSSHAuthChallenge(ctx context.Context, id string, now time.Time) (*models.SSHAuthChallenge, error) {
	tx, err := p.beginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	ch := &models.SSHAuthChallenge{}
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, fingerprint, challenge, expires_at, used_at, created_at
		 FROM ssh_auth_challenges
		 WHERE id = $1 AND used_at IS NULL AND expires_at > $2
		 FOR UPDATE`,
		id, now).
		Scan(&ch.ID, &ch.UserID, &ch.Fingerprint, &ch.Challenge, &ch.ExpiresAt, &ch.UsedAt, &ch.CreatedAt)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE ssh_auth_challenges SET used_at = $1 WHERE id = $2 AND used_at IS NULL`, now, id)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return nil, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ch, nil
}

func (p *PostgresDB) CreateWebAuthnCredential(ctx context.Context, credential *models.WebAuthnCredential) error {
	return p.db.QueryRowContext(ctx,
		`INSERT INTO webauthn_credentials (user_id, credential_id, data_json) VALUES ($1, $2, $3) RETURNING id, created_at`,
		credential.UserID, credential.CredentialID, credential.DataJSON).Scan(&credential.ID, &credential.CreatedAt)
}

func (p *PostgresDB) ListWebAuthnCredentials(ctx context.Context, userID int64) ([]models.WebAuthnCredential, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, user_id, credential_id, data_json, created_at, last_used_at
		 FROM webauthn_credentials
		 WHERE user_id = $1
		 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.WebAuthnCredential
	for rows.Next() {
		var c models.WebAuthnCredential
		if err := rows.Scan(&c.ID, &c.UserID, &c.CredentialID, &c.DataJSON, &c.CreatedAt, &c.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *PostgresDB) GetWebAuthnCredentialByCredentialID(ctx context.Context, credentialID string) (*models.WebAuthnCredential, error) {
	c := &models.WebAuthnCredential{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, user_id, credential_id, data_json, created_at, last_used_at
		 FROM webauthn_credentials
		 WHERE credential_id = $1`, credentialID).
		Scan(&c.ID, &c.UserID, &c.CredentialID, &c.DataJSON, &c.CreatedAt, &c.LastUsedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (p *PostgresDB) UpdateWebAuthnCredential(ctx context.Context, credential *models.WebAuthnCredential) error {
	_, err := p.db.ExecContext(ctx,
		`UPDATE webauthn_credentials
		 SET data_json = $1, last_used_at = $2
		 WHERE user_id = $3 AND credential_id = $4`,
		credential.DataJSON, credential.LastUsedAt, credential.UserID, credential.CredentialID)
	return err
}

func (p *PostgresDB) DeleteWebAuthnCredential(ctx context.Context, id, userID int64) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2`, id, userID)
	return err
}

func (p *PostgresDB) UpsertOAuthIdentity(ctx context.Context, identity *models.OAuthIdentity) error {
	return p.db.QueryRowContext(ctx,
		`INSERT INTO oauth_identities (user_id, provider, provider_user_id, provider_username, email)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (user_id, provider) DO UPDATE SET
		   provider_user_id = EXCLUDED.provider_user_id,
		   provider_username = EXCLUDED.provider_username,
		   email = EXCLUDED.email
		 RETURNING id, created_at`,
		identity.UserID, identity.Provider, identity.ProviderUserID, identity.ProviderUsername, identity.Email).
		Scan(&identity.ID, &identity.CreatedAt)
}

func (p *PostgresDB) GetOAuthIdentity(ctx context.Context, provider, providerUserID string) (*models.OAuthIdentity, error) {
	id := &models.OAuthIdentity{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, user_id, provider, provider_user_id, provider_username, email, created_at
		 FROM oauth_identities
		 WHERE provider = $1 AND provider_user_id = $2`, provider, providerUserID).
		Scan(&id.ID, &id.UserID, &id.Provider, &id.ProviderUserID, &id.ProviderUsername, &id.Email, &id.CreatedAt)
	if err != nil {
		return nil, err
	}
	return id, nil
}

func (p *PostgresDB) ListOAuthIdentities(ctx context.Context, userID int64) ([]models.OAuthIdentity, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, user_id, provider, provider_user_id, provider_username, email, created_at
		 FROM oauth_identities
		 WHERE user_id = $1
		 ORDER BY provider ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.OAuthIdentity
	for rows.Next() {
		var item models.OAuthIdentity
		if err := rows.Scan(&item.ID, &item.UserID, &item.Provider, &item.ProviderUserID, &item.ProviderUsername, &item.Email, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (p *PostgresDB) DeleteOAuthIdentity(ctx context.Context, userID int64, provider string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM oauth_identities WHERE user_id = $1 AND provider = $2`, userID, provider)
	return err
}

func (p *PostgresDB) CreateWebAuthnSession(ctx context.Context, session *models.WebAuthnSession) error {
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO webauthn_sessions (id, user_id, flow, data_json, expires_at) VALUES ($1, $2, $3, $4, $5)`,
		session.ID, session.UserID, session.Flow, session.DataJSON, session.ExpiresAt)
	return err
}

func (p *PostgresDB) ConsumeWebAuthnSession(ctx context.Context, id, flow string, now time.Time) (*models.WebAuthnSession, error) {
	tx, err := p.beginTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	session := &models.WebAuthnSession{}
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, flow, data_json, expires_at, used_at, created_at
		 FROM webauthn_sessions
		 WHERE id = $1 AND flow = $2 AND used_at IS NULL AND expires_at > $3
		 FOR UPDATE`,
		id, flow, now).
		Scan(&session.ID, &session.UserID, &session.Flow, &session.DataJSON, &session.ExpiresAt, &session.UsedAt, &session.CreatedAt)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE webauthn_sessions SET used_at = $1 WHERE id = $2 AND used_at IS NULL`, now, id)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return nil, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return session, nil
}

func (p *PostgresDB) CreateUserSession(ctx context.Context, session *models.UserSession) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO user_sessions (id, user_id, expires_at, last_used_at)
		 SELECT $1, u.id, $3, $4
		 FROM users u
		 WHERE u.id = $2 AND u.tenant_id = $5
		 RETURNING created_at, updated_at`,
		session.ID,
		session.UserID,
		session.ExpiresAt,
		session.LastUsedAt,
		tenantID,
	).Scan(&session.CreatedAt, &session.UpdatedAt)
}

func (p *PostgresDB) GetUserSession(ctx context.Context, sessionID string) (*models.UserSession, error) {
	tenantID := tenantIDForContext(ctx)
	session := &models.UserSession{}
	err := p.db.QueryRowContext(ctx,
		`SELECT s.id, s.user_id, s.expires_at, s.last_used_at, s.revoked_at, s.created_at, s.updated_at
		 FROM user_sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.id = $1 AND u.tenant_id = $2`,
		sessionID,
		tenantID,
	).Scan(
		&session.ID,
		&session.UserID,
		&session.ExpiresAt,
		&session.LastUsedAt,
		&session.RevokedAt,
		&session.CreatedAt,
		&session.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return session, nil
}

func (p *PostgresDB) TouchUserSession(ctx context.Context, sessionID string, usedAt, expiresAt time.Time) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx,
		`UPDATE user_sessions s
		 SET last_used_at = $1, expires_at = $2, updated_at = NOW()
		 FROM users u
		 WHERE s.id = $3
		   AND s.revoked_at IS NULL
		   AND u.id = s.user_id
		   AND u.tenant_id = $4`,
		usedAt,
		expiresAt,
		sessionID,
		tenantID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) RevokeUserSession(ctx context.Context, sessionID string, userID int64, revokedAt time.Time) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE user_sessions s
		 SET revoked_at = $1, updated_at = NOW()
		 FROM users u
		 WHERE s.id = $2
		   AND s.user_id = $3
		   AND s.revoked_at IS NULL
		   AND u.id = s.user_id
		   AND u.tenant_id = $4`,
		revokedAt,
		sessionID,
		userID,
		tenantID,
	)
	return err
}

func (p *PostgresDB) CleanupExpiredAuthArtifacts(ctx context.Context, now time.Time) (models.AuthCleanupResult, error) {
	var result models.AuthCleanupResult

	res, err := p.db.ExecContext(ctx, `DELETE FROM magic_link_tokens WHERE used_at IS NOT NULL OR expires_at <= $1`, now)
	if err != nil {
		return result, err
	}
	result.MagicLinkTokens, _ = res.RowsAffected()

	res, err = p.db.ExecContext(ctx, `DELETE FROM ssh_auth_challenges WHERE used_at IS NOT NULL OR expires_at <= $1`, now)
	if err != nil {
		return result, err
	}
	result.SSHAuthChallenges, _ = res.RowsAffected()

	res, err = p.db.ExecContext(ctx, `DELETE FROM webauthn_sessions WHERE used_at IS NOT NULL OR expires_at <= $1`, now)
	if err != nil {
		return result, err
	}
	result.WebAuthnSessions, _ = res.RowsAffected()

	res, err = p.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE revoked_at IS NOT NULL OR expires_at <= $1`, now)
	if err != nil {
		return result, err
	}
	result.UserSessions, _ = res.RowsAffected()

	return result, nil
}

// --- SSH Keys ---

func (p *PostgresDB) CreateSSHKey(ctx context.Context, k *models.SSHKey) error {
	return p.db.QueryRowContext(ctx,
		`INSERT INTO ssh_keys (user_id, name, fingerprint, public_key, key_type) VALUES ($1, $2, $3, $4, $5) RETURNING id, created_at`,
		k.UserID, k.Name, k.Fingerprint, k.PublicKey, k.KeyType).Scan(&k.ID, &k.CreatedAt)
}

func (p *PostgresDB) ListSSHKeys(ctx context.Context, userID int64) ([]models.SSHKey, error) {
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, user_id, name, fingerprint, public_key, key_type, created_at FROM ssh_keys WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []models.SSHKey
	for rows.Next() {
		var k models.SSHKey
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.Fingerprint, &k.PublicKey, &k.KeyType, &k.CreatedAt); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func (p *PostgresDB) GetSSHKeyByFingerprint(ctx context.Context, fp string) (*models.SSHKey, error) {
	k := &models.SSHKey{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, user_id, name, fingerprint, public_key, key_type, created_at FROM ssh_keys WHERE fingerprint = $1`, fp).
		Scan(&k.ID, &k.UserID, &k.Name, &k.Fingerprint, &k.PublicKey, &k.KeyType, &k.CreatedAt)
	if err != nil {
		return nil, err
	}
	return k, nil
}

func (p *PostgresDB) DeleteSSHKey(ctx context.Context, id, userID int64) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM ssh_keys WHERE id = $1 AND user_id = $2`, id, userID)
	return err
}
