package database

import (
	"context"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Agent Tokens ---

func (p *PostgresDB) CreateAgentToken(ctx context.Context, token *models.AgentToken) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO agent_tokens (
			user_id, repo_id, name, token_hash, token_prefix, agent_type, scopes, expires_at, revoked_at, tenant_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		 RETURNING id, created_at, last_used_at`,
		token.UserID, token.RepoID, token.Name, token.TokenHash, token.TokenPrefix, token.AgentType, token.Scopes, token.ExpiresAt, token.RevokedAt, tenantID).
		Scan(&token.ID, &token.CreatedAt, &token.LastUsedAt)
}

func (p *PostgresDB) ListAgentTokens(ctx context.Context, userID int64) ([]models.AgentToken, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT t.id, t.user_id, t.repo_id, t.name, t.token_prefix, t.agent_type, t.scopes,
		        t.created_at, t.last_used_at, t.expires_at, t.revoked_at,
		        COALESCE(u.username, o.name, ''), COALESCE(r.name, '')
		 FROM agent_tokens t
		 LEFT JOIN repositories r ON r.id = t.repo_id
		 LEFT JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id
		 WHERE t.user_id = $1 AND t.tenant_id = $2
		 ORDER BY t.created_at DESC, t.id DESC`,
		userID, tenantID,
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

func (p *PostgresDB) ListAgentTokensForRepo(ctx context.Context, repoID int64) ([]models.AgentToken, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT t.id, t.user_id, t.repo_id, t.name, t.token_prefix, t.agent_type, t.scopes,
		        t.created_at, t.last_used_at, t.expires_at, t.revoked_at
		 FROM agent_tokens t
		 WHERE t.repo_id = $1 AND t.tenant_id = $2
		 ORDER BY t.created_at DESC, t.id DESC`,
		repoID, tenantID,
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
		); err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, rows.Err()
}

func (p *PostgresDB) RevokeAgentToken(ctx context.Context, userID, tokenID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE agent_tokens
		 SET revoked_at = COALESCE(revoked_at, NOW())
		 WHERE user_id = $1 AND id = $2 AND tenant_id = $3`,
		userID, tokenID, tenantID,
	)
	return err
}

func (p *PostgresDB) GetAgentTokenByHash(ctx context.Context, tokenHash string) (*models.AgentToken, error) {
	tenantID := tenantIDForContext(ctx)
	token := &models.AgentToken{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, user_id, repo_id, name, token_hash, token_prefix, agent_type, scopes, created_at, last_used_at, expires_at, revoked_at
		 FROM agent_tokens
		 WHERE token_hash = $1 AND tenant_id = $2`,
		tokenHash, tenantID,
	).Scan(
		&token.ID, &token.UserID, &token.RepoID, &token.Name, &token.TokenHash, &token.TokenPrefix, &token.AgentType, &token.Scopes,
		&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
	)
	if err != nil {
		return nil, err
	}
	return token, nil
}

func (p *PostgresDB) TouchAgentTokenUsed(ctx context.Context, tokenID int64, usedAt time.Time) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE agent_tokens
		 SET last_used_at = $1
		 WHERE id = $2 AND tenant_id = $3`,
		usedAt, tokenID, tenantID,
	)
	return err
}
