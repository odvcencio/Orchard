package database

import (
	"context"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Agent Tokens ---

func (s *SQLiteDB) CreateAgentToken(ctx context.Context, token *models.AgentToken) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO agent_tokens (
			user_id, repo_id, name, token_hash, token_prefix, agent_type, scopes, expires_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		token.UserID, token.RepoID, token.Name, token.TokenHash, token.TokenPrefix, token.AgentType, token.Scopes, token.ExpiresAt, token.RevokedAt)
	if err != nil {
		return err
	}
	token.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, last_used_at FROM agent_tokens WHERE id = ?`,
		token.ID,
	).Scan(&token.CreatedAt, &token.LastUsedAt)
}

func (s *SQLiteDB) ListAgentTokens(ctx context.Context, userID int64) ([]models.AgentToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.id, t.user_id, t.repo_id, t.name, t.token_prefix, t.agent_type, t.scopes,
		        t.created_at, t.last_used_at, t.expires_at, t.revoked_at,
		        COALESCE(u.username, o.name, ''), COALESCE(r.name, '')
		 FROM agent_tokens t
		 LEFT JOIN repositories r ON r.id = t.repo_id
		 LEFT JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id
		 WHERE t.user_id = ?
		 ORDER BY t.created_at DESC, t.id DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tokens := make([]models.AgentToken, 0)
	for rows.Next() {
		var token models.AgentToken
		if err := rows.Scan(
			&token.ID, &token.UserID, &token.RepoID, &token.Name, &token.TokenPrefix, &token.AgentType, &token.Scopes,
			&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
			&token.RepoOwner, &token.RepoName,
		); err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, rows.Err()
}

func (s *SQLiteDB) ListAgentTokensForRepo(ctx context.Context, repoID int64) ([]models.AgentToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT t.id, t.user_id, t.repo_id, t.name, t.token_prefix, t.agent_type, t.scopes,
		        t.created_at, t.last_used_at, t.expires_at, t.revoked_at,
		        COALESCE(u2.username, ''), COALESCE(u2.username, '')
		 FROM agent_tokens t
		 LEFT JOIN users u2 ON u2.id = t.user_id
		 WHERE t.repo_id = ?
		 ORDER BY t.created_at DESC, t.id DESC`,
		repoID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tokens := make([]models.AgentToken, 0)
	for rows.Next() {
		var token models.AgentToken
		var creatorName string
		if err := rows.Scan(
			&token.ID, &token.UserID, &token.RepoID, &token.Name, &token.TokenPrefix, &token.AgentType, &token.Scopes,
			&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
			&creatorName, &creatorName,
		); err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, rows.Err()
}

func (s *SQLiteDB) RevokeAgentToken(ctx context.Context, userID, tokenID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE agent_tokens
		 SET revoked_at = COALESCE(revoked_at, CURRENT_TIMESTAMP)
		 WHERE user_id = ? AND id = ?`,
		userID, tokenID,
	)
	return err
}

func (s *SQLiteDB) GetAgentTokenByHash(ctx context.Context, tokenHash string) (*models.AgentToken, error) {
	token := &models.AgentToken{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, user_id, repo_id, name, token_hash, token_prefix, agent_type, scopes, created_at, last_used_at, expires_at, revoked_at
		 FROM agent_tokens
		 WHERE token_hash = ?`,
		tokenHash,
	).Scan(
		&token.ID, &token.UserID, &token.RepoID, &token.Name, &token.TokenHash, &token.TokenPrefix, &token.AgentType, &token.Scopes,
		&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
	)
	if err != nil {
		return nil, err
	}
	return token, nil
}

func (s *SQLiteDB) TouchAgentTokenUsed(ctx context.Context, tokenID int64, usedAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE agent_tokens SET last_used_at = ? WHERE id = ?`,
		usedAt, tokenID,
	)
	return err
}
