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

func (s *SQLiteDB) CreateUser(ctx context.Context, u *models.User) error {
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
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, email, password_hash, is_admin, email_verified, email_verified_at) VALUES (?, ?, ?, ?, ?, ?)`,
		u.Username, u.Email, u.PasswordHash, u.IsAdmin, u.EmailVerified, verifiedAt)
	if err != nil {
		return err
	}
	u.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) GetUserByID(ctx context.Context, id int64) (*models.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE id = ?`, id))
}

func (s *SQLiteDB) GetUsersByIDs(ctx context.Context, ids []int64) (map[int64]*models.User, error) {
	result := make(map[int64]*models.User, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) GetUserByUsername(ctx context.Context, username string) (*models.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE username = ?`, username))
}

func (s *SQLiteDB) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	return s.scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, is_admin, email_verified, email_verified_at, created_at FROM users WHERE email = ?`, email))
}

func (s *SQLiteDB) HasVerifiedEmail(ctx context.Context, userID int64) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1
		 FROM users
		 WHERE id = ?
		   AND (email_verified = TRUE OR email_verified_at IS NOT NULL)
		 LIMIT 1`,
		userID,
	).Scan(&exists)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return exists == 1, nil
}

func (s *SQLiteDB) HasWebAuthnCredential(ctx context.Context, userID int64) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1
		 FROM webauthn_credentials
		 WHERE user_id = ?
		 LIMIT 1`,
		userID,
	).Scan(&exists)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return exists == 1, nil
}

func (s *SQLiteDB) scanUser(row *sql.Row) (*models.User, error) {
	u := &models.User{}
	if err := row.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.EmailVerified, &u.EmailVerifiedAt, &u.CreatedAt); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *SQLiteDB) MarkEmailVerified(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE users SET email_verified = TRUE, email_verified_at = CURRENT_TIMESTAMP WHERE id = ?`,
		userID)
	return err
}

func (s *SQLiteDB) UpdateUserPassword(ctx context.Context, userID int64, passwordHash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID)
	return err
}

func (s *SQLiteDB) UpdateUserProfile(ctx context.Context, userID int64, username, email string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var oldEmail string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, userID).Scan(&oldEmail); err != nil {
		return err
	}
	emailChanged := !strings.EqualFold(strings.TrimSpace(oldEmail), strings.TrimSpace(email))
	if _, err := tx.ExecContext(ctx,
		`UPDATE users
		 SET username = ?,
		     email = ?,
		     email_verified = CASE WHEN LOWER(email) = LOWER(?) THEN email_verified ELSE FALSE END,
		     email_verified_at = CASE WHEN LOWER(email) = LOWER(?) THEN email_verified_at ELSE NULL END
		 WHERE id = ?`,
		username, email, email, email, userID,
	); err != nil {
		return err
	}
	if emailChanged {
		if _, err := tx.ExecContext(ctx,
			`UPDATE magic_link_tokens SET used_at = CURRENT_TIMESTAMP WHERE user_id = ? AND used_at IS NULL`,
			userID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) UpsertUserEntitlement(ctx context.Context, entitlement *models.UserEntitlement) error {
	if entitlement == nil {
		return fmt.Errorf("entitlement is required")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO user_entitlements (
			user_id, feature, source, external_customer_id, active, expires_at, metadata_json, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, feature) DO UPDATE SET
			source = excluded.source,
			external_customer_id = excluded.external_customer_id,
			active = excluded.active,
			expires_at = excluded.expires_at,
			metadata_json = excluded.metadata_json,
			updated_at = CURRENT_TIMESTAMP`,
		entitlement.UserID,
		entitlement.Feature,
		entitlement.Source,
		entitlement.ExternalCustomerID,
		entitlement.Active,
		entitlement.ExpiresAt,
		entitlement.MetadataJSON,
	)
	return err
}

func (s *SQLiteDB) HasUserEntitlement(ctx context.Context, userID int64, feature string, at time.Time) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1
		 FROM user_entitlements
		 WHERE user_id = ?
		   AND feature = ?
		   AND active = TRUE
		   AND (expires_at IS NULL OR expires_at > ?)
		 LIMIT 1`,
		userID,
		feature,
		at,
	).Scan(&exists)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return exists == 1, nil
}

func (s *SQLiteDB) GetUserEntitlements(ctx context.Context, userID int64) ([]*models.UserEntitlement, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, feature, source, external_customer_id, active, expires_at, metadata_json, created_at, updated_at
		 FROM user_entitlements WHERE user_id = ?`, userID)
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

func (s *SQLiteDB) CreateMagicLinkToken(ctx context.Context, token *models.MagicLinkToken) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO magic_link_tokens (user_id, token_hash, expires_at) VALUES (?, ?, ?)`,
		token.UserID, token.TokenHash, token.ExpiresAt)
	if err != nil {
		return err
	}
	token.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) ConsumeMagicLinkToken(ctx context.Context, tokenHash string, now time.Time) (*models.User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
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
		 WHERE m.token_hash = ? AND m.used_at IS NULL AND m.expires_at > ?`,
		tokenHash, now).Scan(&tokenID, &u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.EmailVerified, &u.EmailVerifiedAt, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE magic_link_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`, now, tokenID)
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

func (s *SQLiteDB) CreateSSHAuthChallenge(ctx context.Context, challenge *models.SSHAuthChallenge) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ssh_auth_challenges (id, user_id, fingerprint, challenge, expires_at) VALUES (?, ?, ?, ?, ?)`,
		challenge.ID, challenge.UserID, challenge.Fingerprint, challenge.Challenge, challenge.ExpiresAt)
	return err
}

func (s *SQLiteDB) ConsumeSSHAuthChallenge(ctx context.Context, id string, now time.Time) (*models.SSHAuthChallenge, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	ch := &models.SSHAuthChallenge{}
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, fingerprint, challenge, expires_at, used_at, created_at
		 FROM ssh_auth_challenges
		 WHERE id = ? AND used_at IS NULL AND expires_at > ?`,
		id, now).
		Scan(&ch.ID, &ch.UserID, &ch.Fingerprint, &ch.Challenge, &ch.ExpiresAt, &ch.UsedAt, &ch.CreatedAt)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE ssh_auth_challenges SET used_at = ? WHERE id = ? AND used_at IS NULL`, now, id)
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

func (s *SQLiteDB) CreateWebAuthnCredential(ctx context.Context, credential *models.WebAuthnCredential) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO webauthn_credentials (user_id, credential_id, data_json) VALUES (?, ?, ?)`,
		credential.UserID, credential.CredentialID, credential.DataJSON)
	if err != nil {
		return err
	}
	credential.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) ListWebAuthnCredentials(ctx context.Context, userID int64) ([]models.WebAuthnCredential, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, credential_id, data_json, created_at, last_used_at
		 FROM webauthn_credentials
		 WHERE user_id = ?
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

func (s *SQLiteDB) GetWebAuthnCredentialByCredentialID(ctx context.Context, credentialID string) (*models.WebAuthnCredential, error) {
	c := &models.WebAuthnCredential{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, credential_id, data_json, created_at, last_used_at
		 FROM webauthn_credentials
		 WHERE credential_id = ?`, credentialID).
		Scan(&c.ID, &c.UserID, &c.CredentialID, &c.DataJSON, &c.CreatedAt, &c.LastUsedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *SQLiteDB) UpdateWebAuthnCredential(ctx context.Context, credential *models.WebAuthnCredential) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE webauthn_credentials SET data_json = ?, last_used_at = ? WHERE user_id = ? AND credential_id = ?`,
		credential.DataJSON, credential.LastUsedAt, credential.UserID, credential.CredentialID)
	return err
}

func (s *SQLiteDB) DeleteWebAuthnCredential(ctx context.Context, id, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM webauthn_credentials WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

func (s *SQLiteDB) UpsertOAuthIdentity(ctx context.Context, identity *models.OAuthIdentity) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_identities (user_id, provider, provider_user_id, provider_username, email)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, provider) DO UPDATE SET
		   provider_user_id = excluded.provider_user_id,
		   provider_username = excluded.provider_username,
		   email = excluded.email`,
		identity.UserID, identity.Provider, identity.ProviderUserID, identity.ProviderUsername, identity.Email)
	if err != nil {
		return err
	}
	if id, err := res.LastInsertId(); err == nil && id > 0 {
		identity.ID = id
	}
	return nil
}

func (s *SQLiteDB) GetOAuthIdentity(ctx context.Context, provider, providerUserID string) (*models.OAuthIdentity, error) {
	id := &models.OAuthIdentity{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, provider, provider_user_id, provider_username, email, created_at
		 FROM oauth_identities
		 WHERE provider = ? AND provider_user_id = ?`, provider, providerUserID).
		Scan(&id.ID, &id.UserID, &id.Provider, &id.ProviderUserID, &id.ProviderUsername, &id.Email, &id.CreatedAt)
	if err != nil {
		return nil, err
	}
	return id, nil
}

func (s *SQLiteDB) ListOAuthIdentities(ctx context.Context, userID int64) ([]models.OAuthIdentity, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, provider, provider_user_id, provider_username, email, created_at
		 FROM oauth_identities
		 WHERE user_id = ?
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

func (s *SQLiteDB) DeleteOAuthIdentity(ctx context.Context, userID int64, provider string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM oauth_identities WHERE user_id = ? AND provider = ?`, userID, provider)
	return err
}

func (s *SQLiteDB) CreateWebAuthnSession(ctx context.Context, session *models.WebAuthnSession) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO webauthn_sessions (id, user_id, flow, data_json, expires_at) VALUES (?, ?, ?, ?, ?)`,
		session.ID, session.UserID, session.Flow, session.DataJSON, session.ExpiresAt)
	return err
}

func (s *SQLiteDB) ConsumeWebAuthnSession(ctx context.Context, id, flow string, now time.Time) (*models.WebAuthnSession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	session := &models.WebAuthnSession{}
	err = tx.QueryRowContext(ctx,
		`SELECT id, user_id, flow, data_json, expires_at, used_at, created_at
		 FROM webauthn_sessions
		 WHERE id = ? AND flow = ? AND used_at IS NULL AND expires_at > ?`,
		id, flow, now).
		Scan(&session.ID, &session.UserID, &session.Flow, &session.DataJSON, &session.ExpiresAt, &session.UsedAt, &session.CreatedAt)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE webauthn_sessions SET used_at = ? WHERE id = ? AND used_at IS NULL`, now, id)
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

func (s *SQLiteDB) CreateUserSession(ctx context.Context, session *models.UserSession) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO user_sessions (id, user_id, expires_at, last_used_at) VALUES (?, ?, ?, ?)`,
		session.ID, session.UserID, session.ExpiresAt, session.LastUsedAt)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM user_sessions WHERE id = ?`, session.ID,
	).Scan(&session.CreatedAt, &session.UpdatedAt)
}

func (s *SQLiteDB) GetUserSession(ctx context.Context, sessionID string) (*models.UserSession, error) {
	session := &models.UserSession{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, expires_at, last_used_at, revoked_at, created_at, updated_at
		 FROM user_sessions
		 WHERE id = ?`,
		sessionID,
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

func (s *SQLiteDB) TouchUserSession(ctx context.Context, sessionID string, usedAt, expiresAt time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE user_sessions
		 SET last_used_at = ?, expires_at = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND revoked_at IS NULL`,
		usedAt,
		expiresAt,
		sessionID,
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

func (s *SQLiteDB) RevokeUserSession(ctx context.Context, sessionID string, userID int64, revokedAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE user_sessions
		 SET revoked_at = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		revokedAt,
		sessionID,
		userID,
	)
	return err
}

func (s *SQLiteDB) CleanupExpiredAuthArtifacts(ctx context.Context, now time.Time) (models.AuthCleanupResult, error) {
	var result models.AuthCleanupResult

	res, err := s.db.ExecContext(ctx, `DELETE FROM magic_link_tokens WHERE used_at IS NOT NULL OR expires_at <= ?`, now)
	if err != nil {
		return result, err
	}
	result.MagicLinkTokens, _ = res.RowsAffected()

	res, err = s.db.ExecContext(ctx, `DELETE FROM ssh_auth_challenges WHERE used_at IS NOT NULL OR expires_at <= ?`, now)
	if err != nil {
		return result, err
	}
	result.SSHAuthChallenges, _ = res.RowsAffected()

	res, err = s.db.ExecContext(ctx, `DELETE FROM webauthn_sessions WHERE used_at IS NOT NULL OR expires_at <= ?`, now)
	if err != nil {
		return result, err
	}
	result.WebAuthnSessions, _ = res.RowsAffected()

	res, err = s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE revoked_at IS NOT NULL OR expires_at <= ?`, now)
	if err != nil {
		return result, err
	}
	result.UserSessions, _ = res.RowsAffected()

	return result, nil
}

// --- SSH Keys ---

func (s *SQLiteDB) CreateSSHKey(ctx context.Context, k *models.SSHKey) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO ssh_keys (user_id, name, fingerprint, public_key, key_type) VALUES (?, ?, ?, ?, ?)`,
		k.UserID, k.Name, k.Fingerprint, k.PublicKey, k.KeyType)
	if err != nil {
		return err
	}
	k.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) ListSSHKeys(ctx context.Context, userID int64) ([]models.SSHKey, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, user_id, name, fingerprint, public_key, key_type, created_at FROM ssh_keys WHERE user_id = ?`, userID)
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

func (s *SQLiteDB) GetSSHKeyByFingerprint(ctx context.Context, fp string) (*models.SSHKey, error) {
	k := &models.SSHKey{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, name, fingerprint, public_key, key_type, created_at FROM ssh_keys WHERE fingerprint = ?`, fp).
		Scan(&k.ID, &k.UserID, &k.Name, &k.Fingerprint, &k.PublicKey, &k.KeyType, &k.CreatedAt)
	if err != nil {
		return nil, err
	}
	return k, nil
}

func (s *SQLiteDB) DeleteSSHKey(ctx context.Context, id, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ssh_keys WHERE id = ? AND user_id = ?`, id, userID)
	return err
}
