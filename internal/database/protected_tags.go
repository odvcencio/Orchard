package database

import (
	"context"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Protected Tags ---

func (s *SQLiteDB) UpsertProtectedTagRule(ctx context.Context, rule *models.ProtectedTagRule) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO protected_tag_rules (
			 repo_id, pattern, enabled, allow_update, allow_delete
		 ) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(repo_id, pattern) DO UPDATE SET
			 enabled = excluded.enabled,
			 allow_update = excluded.allow_update,
			 allow_delete = excluded.allow_delete,
			 updated_at = CURRENT_TIMESTAMP`,
		rule.RepoID, rule.Pattern, rule.Enabled, rule.AllowUpdate, rule.AllowDelete)
	if err != nil {
		return err
	}
	stored, err := s.GetProtectedTagRule(ctx, rule.RepoID, rule.Pattern)
	if err != nil {
		return err
	}
	*rule = *stored
	return nil
}

func (s *SQLiteDB) GetProtectedTagRule(ctx context.Context, repoID int64, pattern string) (*models.ProtectedTagRule, error) {
	rule := &models.ProtectedTagRule{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, pattern, enabled, allow_update, allow_delete, created_at, updated_at
		 FROM protected_tag_rules
		 WHERE repo_id = ? AND pattern = ?`,
		repoID, pattern).
		Scan(&rule.ID, &rule.RepoID, &rule.Pattern, &rule.Enabled, &rule.AllowUpdate, &rule.AllowDelete, &rule.CreatedAt, &rule.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *SQLiteDB) ListProtectedTagRules(ctx context.Context, repoID int64) ([]models.ProtectedTagRule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, pattern, enabled, allow_update, allow_delete, created_at, updated_at
		 FROM protected_tag_rules
		 WHERE repo_id = ?
		 ORDER BY pattern ASC, id ASC`,
		repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rules []models.ProtectedTagRule
	for rows.Next() {
		var rule models.ProtectedTagRule
		if err := rows.Scan(&rule.ID, &rule.RepoID, &rule.Pattern, &rule.Enabled, &rule.AllowUpdate, &rule.AllowDelete, &rule.CreatedAt, &rule.UpdatedAt); err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rules, nil
}

func (s *SQLiteDB) DeleteProtectedTagRule(ctx context.Context, repoID int64, pattern string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM protected_tag_rules WHERE repo_id = ? AND pattern = ?`,
		repoID, pattern)
	return err
}

func (p *PostgresDB) UpsertProtectedTagRule(ctx context.Context, rule *models.ProtectedTagRule) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO protected_tag_rules (
			 repo_id, pattern, enabled, allow_update, allow_delete, tenant_id
		 ) VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT(repo_id, pattern) DO UPDATE SET
			 enabled = EXCLUDED.enabled,
			 allow_update = EXCLUDED.allow_update,
			 allow_delete = EXCLUDED.allow_delete,
			 updated_at = NOW()
		 RETURNING id, repo_id, pattern, enabled, allow_update, allow_delete, created_at, updated_at`,
		rule.RepoID, rule.Pattern, rule.Enabled, rule.AllowUpdate, rule.AllowDelete, tenantID).
		Scan(&rule.ID, &rule.RepoID, &rule.Pattern, &rule.Enabled, &rule.AllowUpdate, &rule.AllowDelete, &rule.CreatedAt, &rule.UpdatedAt)
}

func (p *PostgresDB) GetProtectedTagRule(ctx context.Context, repoID int64, pattern string) (*models.ProtectedTagRule, error) {
	tenantID := tenantIDForContext(ctx)
	rule := &models.ProtectedTagRule{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, pattern, enabled, allow_update, allow_delete, created_at, updated_at
		 FROM protected_tag_rules
		 WHERE repo_id = $1 AND pattern = $2 AND tenant_id = $3`,
		repoID, pattern, tenantID).
		Scan(&rule.ID, &rule.RepoID, &rule.Pattern, &rule.Enabled, &rule.AllowUpdate, &rule.AllowDelete, &rule.CreatedAt, &rule.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (p *PostgresDB) ListProtectedTagRules(ctx context.Context, repoID int64) ([]models.ProtectedTagRule, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, pattern, enabled, allow_update, allow_delete, created_at, updated_at
		 FROM protected_tag_rules
		 WHERE repo_id = $1 AND tenant_id = $2
		 ORDER BY pattern ASC, id ASC`,
		repoID, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rules []models.ProtectedTagRule
	for rows.Next() {
		var rule models.ProtectedTagRule
		if err := rows.Scan(&rule.ID, &rule.RepoID, &rule.Pattern, &rule.Enabled, &rule.AllowUpdate, &rule.AllowDelete, &rule.CreatedAt, &rule.UpdatedAt); err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rules, nil
}

func (p *PostgresDB) DeleteProtectedTagRule(ctx context.Context, repoID int64, pattern string) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`DELETE FROM protected_tag_rules WHERE repo_id = $1 AND pattern = $2 AND tenant_id = $3`,
		repoID, pattern, tenantID)
	return err
}
