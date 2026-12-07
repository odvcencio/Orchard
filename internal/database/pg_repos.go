package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Repositories ---

func (p *PostgresDB) CreateRepository(ctx context.Context, r *models.Repository) error {
	tenantID := tenantIDForContext(ctx)
	SetRepositoryDefaults(r)
	allowedMergeMethodsCSV, err := AllowedMergeMethodsCSV(r.AllowedMergeMethods, true)
	if err != nil {
		return err
	}
	err = p.db.QueryRowContext(ctx,
		`INSERT INTO repositories (owner_user_id, owner_org_id, parent_repo_id, name, description, default_branch, allowed_merge_methods, delete_source_branch_on_merge, is_private, is_archived, storage_path, tenant_id)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id, created_at`,
		r.OwnerUserID, r.OwnerOrgID, r.ParentRepoID, r.Name, r.Description, r.DefaultBranch, allowedMergeMethodsCSV, BoolValue(r.DeleteSourceBranchOnMerge, true), r.IsPrivate, r.IsArchived, r.StoragePath, tenantID).Scan(&r.ID, &r.CreatedAt)
	if err != nil {
		return err
	}
	r.AllowedMergeMethods = AllowedMergeMethodsFromCSV(allowedMergeMethodsCSV)
	r.DeleteSourceBranchOnMerge = BoolPtr(BoolValue(r.DeleteSourceBranchOnMerge, true))
	return nil
}

func (p *PostgresDB) UpdateRepositoryStoragePath(ctx context.Context, id int64, storagePath string) error {
	_, err := p.db.ExecContext(ctx, `UPDATE repositories SET storage_path = $1 WHERE id = $2`, storagePath, id)
	return err
}

func (p *PostgresDB) CloneRepoMetadata(ctx context.Context, sourceRepoID, targetRepoID int64) error {
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	copyStatements := []struct {
		query string
		args  []any
	}{
		{
			query: `INSERT INTO hash_mapping (repo_id, git_hash, got_hash, object_type)
					SELECT $1, git_hash, got_hash, object_type
					FROM hash_mapping
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO commit_metadata (repo_id, commit_hash, generation, parent_count, created_at, updated_at)
					SELECT $1, commit_hash, generation, parent_count, created_at, updated_at
					FROM commit_metadata
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO merge_base_cache (repo_id, left_hash, right_hash, base_hash, created_at, updated_at)
					SELECT $1, left_hash, right_hash, base_hash, created_at, updated_at
					FROM merge_base_cache
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO commit_indexes (repo_id, commit_hash, index_hash, created_at)
					SELECT $1, commit_hash, index_hash, created_at
					FROM commit_indexes
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO git_tree_entry_modes (repo_id, got_tree_hash, entry_name, mode, created_at)
					SELECT $1, got_tree_hash, entry_name, mode, created_at
					FROM git_tree_entry_modes
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_identities (repo_id, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit, created_at, updated_at)
					SELECT $1, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit, created_at, updated_at
					FROM entity_identities
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_versions (repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at)
					SELECT $1, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
					FROM entity_versions
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_index_commits (repo_id, commit_hash, symbol_count, created_at, updated_at)
					SELECT $1, commit_hash, symbol_count, created_at, updated_at
					FROM entity_index_commits
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_index
						(repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at)
					SELECT $1, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at
					FROM entity_index
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO xref_definitions (repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at)
					SELECT $1, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at
					FROM xref_definitions
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO xref_edges (repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at)
					SELECT $1, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at
					FROM xref_edges
					WHERE repo_id = $2`,
			args: []any{targetRepoID, sourceRepoID},
		},
	}

	for _, stmt := range copyStatements {
		if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (p *PostgresDB) GetRepository(ctx context.Context, ownerName, repoName string) (*models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	r := &models.Repository{}
	// Try user-owned first, then org-owned
	err := scanRepository(p.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 u.username, COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE u.username = $1 AND r.name = $2 AND r.tenant_id = $3`, ownerName, repoName, tenantID),
		r,
		&r.OwnerName,
		&r.ParentOwner,
		&r.ParentName,
	)
	if err == nil {
		return r, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	// Try org-owned
	err = scanRepository(p.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 o.name, COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE o.name = $1 AND r.name = $2 AND r.tenant_id = $3`, ownerName, repoName, tenantID),
		r,
		&r.OwnerName,
		&r.ParentOwner,
		&r.ParentName,
	)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (p *PostgresDB) GetRepositoryByRedirect(ctx context.Context, ownerName, repoName string) (*models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	r := &models.Repository{}
	err := scanRepository(p.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repo_path_redirects d
		 JOIN repositories r ON r.id = d.repo_id AND r.tenant_id = d.tenant_id
		 LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE d.owner_name = $1 AND d.repo_name = $2 AND d.tenant_id = $3`, ownerName, repoName, tenantID),
		r,
		&r.OwnerName,
		&r.ParentOwner,
		&r.ParentName,
	)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (p *PostgresDB) GetRepositoryByID(ctx context.Context, id int64) (*models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	r := &models.Repository{}
	err := scanRepository(p.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.id = $1 AND r.tenant_id = $2`, id, tenantID),
		r,
		&r.OwnerName,
		&r.ParentOwner,
		&r.ParentName,
	)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (p *PostgresDB) ListUserRepositories(ctx context.Context, userID int64) ([]models.Repository, error) {
	return p.ListUserRepositoriesPage(ctx, userID, 1<<30, 0)
}

func (p *PostgresDB) ListUserRepositoriesPage(ctx context.Context, userID int64, limit, offset int) ([]models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.owner_user_id = $1 AND r.tenant_id = $2
		 UNION
		 SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 o.name, COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 JOIN org_members om ON om.org_id = o.id AND om.user_id = $1
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.tenant_id = $2
		 ORDER BY created_at DESC
		 LIMIT $3 OFFSET $4`, userID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []models.Repository
	for rows.Next() {
		var r models.Repository
		if err := scanRepository(rows, &r, &r.OwnerName, &r.ParentOwner, &r.ParentName); err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

func (p *PostgresDB) CountUserOwnedRepositoriesByVisibility(ctx context.Context, userID int64, isPrivate bool) (int, error) {
	tenantID := tenantIDForContext(ctx)
	var count int
	if err := p.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM repositories WHERE owner_user_id = $1 AND tenant_id = $2 AND is_private = $3`,
		userID, tenantID, isPrivate,
	).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (p *PostgresDB) ListRepositoryForks(ctx context.Context, parentRepoID int64) ([]models.Repository, error) {
	return p.ListRepositoryForksPage(ctx, parentRepoID, 1<<30, 0)
}

func (p *PostgresDB) ListRepositoryForksPage(ctx context.Context, parentRepoID int64, limit, offset int) ([]models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.parent_repo_id = $1 AND r.tenant_id = $2
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT $3 OFFSET $4`, parentRepoID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repos []models.Repository
	for rows.Next() {
		var r models.Repository
		if err := scanRepository(rows, &r, &r.OwnerName, &r.ParentOwner, &r.ParentName); err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

func (p *PostgresDB) ListPublicRepositoriesPage(ctx context.Context, sortBy string, limit, offset int) ([]models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	orderClause := "r.created_at DESC, r.id DESC"
	switch sortBy {
	case "stars":
		orderClause = "star_count DESC, r.id DESC"
	case "created":
		orderClause = "r.created_at DESC, r.id DESC"
	}
	query := `SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, ''),
		COUNT(rs.repo_id) AS star_count
		FROM repositories r
		LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		LEFT JOIN users pu ON pu.id = pr.owner_user_id
		LEFT JOIN orgs po ON po.id = pr.owner_org_id
		LEFT JOIN repo_stars rs ON rs.repo_id = r.id AND rs.tenant_id = r.tenant_id
		WHERE r.is_private = false AND r.tenant_id = $1
		GROUP BY r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
			u.username, o.name, pu.username, po.name, pr.name
		ORDER BY ` + orderClause + `
		LIMIT $2 OFFSET $3`
	rows, err := p.db.QueryContext(ctx, query, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []models.Repository
	for rows.Next() {
		var r models.Repository
		var starCount int
		if err := scanRepository(rows, &r, &r.OwnerName, &r.ParentOwner, &r.ParentName, &starCount); err != nil {
			return nil, err
		}
		r.StarCount = starCount
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

func (p *PostgresDB) ListPublicRepositoriesByOwner(ctx context.Context, ownerName string) ([]models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	query := `SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, ''),
		COUNT(rs.repo_id) AS star_count
		FROM repositories r
		LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		LEFT JOIN users pu ON pu.id = pr.owner_user_id
		LEFT JOIN orgs po ON po.id = pr.owner_org_id
		LEFT JOIN repo_stars rs ON rs.repo_id = r.id AND rs.tenant_id = r.tenant_id
		WHERE r.is_private = false AND r.tenant_id = $1 AND (u.username = $2 OR o.name = $2)
		GROUP BY r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
			u.username, o.name, pu.username, po.name, pr.name
		ORDER BY r.created_at DESC, r.id DESC`
	rows, err := p.db.QueryContext(ctx, query, tenantID, ownerName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []models.Repository
	for rows.Next() {
		var r models.Repository
		var starCount int
		if err := scanRepository(rows, &r, &r.OwnerName, &r.ParentOwner, &r.ParentName, &starCount); err != nil {
			return nil, err
		}
		r.StarCount = starCount
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

func (p *PostgresDB) UpdateRepository(ctx context.Context, repo *models.Repository) error {
	tenantID := tenantIDForContext(ctx)
	if repo.DeleteSourceBranchOnMerge == nil {
		return sql.ErrNoRows
	}
	allowedMergeMethodsCSV, err := AllowedMergeMethodsCSV(repo.AllowedMergeMethods, false)
	if err != nil {
		return err
	}
	_, err = p.db.ExecContext(ctx,
		`UPDATE repositories SET name = $1, description = $2, default_branch = $3, allowed_merge_methods = $4, delete_source_branch_on_merge = $5, is_private = $6, is_archived = $7 WHERE id = $8 AND tenant_id = $9`,
		repo.Name, repo.Description, repo.DefaultBranch, allowedMergeMethodsCSV, BoolValue(repo.DeleteSourceBranchOnMerge, true), repo.IsPrivate, repo.IsArchived, repo.ID, tenantID)
	if err == nil {
		repo.AllowedMergeMethods = AllowedMergeMethodsFromCSV(allowedMergeMethodsCSV)
		repo.DeleteSourceBranchOnMerge = BoolPtr(BoolValue(repo.DeleteSourceBranchOnMerge, true))
	}
	return err
}

func (p *PostgresDB) TransferRepository(ctx context.Context, repoID int64, ownerUserID, ownerOrgID *int64, name string) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE repositories SET owner_user_id = $1, owner_org_id = $2, name = $3 WHERE id = $4 AND tenant_id = $5`,
		ownerUserID, ownerOrgID, name, repoID, tenantID,
	)
	return err
}

func (p *PostgresDB) CreateRepoPathRedirect(ctx context.Context, redirect *models.RepoPathRedirect) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`INSERT INTO repo_path_redirects (repo_id, owner_name, repo_name, tenant_id)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (owner_name, repo_name) DO UPDATE SET repo_id = EXCLUDED.repo_id, tenant_id = EXCLUDED.tenant_id`,
		redirect.RepoID, redirect.OwnerName, redirect.RepoName, tenantID,
	)
	return err
}

func (p *PostgresDB) DeleteRepository(ctx context.Context, id int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM repositories WHERE id = $1 AND tenant_id = $2`, id, tenantID)
	return err
}

// --- Stars ---

func (p *PostgresDB) AddRepoStar(ctx context.Context, repoID, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	result, err := p.db.ExecContext(ctx,
		`INSERT INTO repo_stars (repo_id, user_id, tenant_id)
		 SELECT r.id, u.id, $3
		 FROM repositories r
		 JOIN users u ON u.id = $2 AND u.tenant_id = $3
		 WHERE r.id = $1 AND r.tenant_id = $3
		 ON CONFLICT (repo_id, user_id) DO NOTHING`,
		repoID, userID, tenantID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		exists, existsErr := p.IsRepoStarred(ctx, repoID, userID)
		if existsErr != nil {
			return existsErr
		}
		if !exists {
			return sql.ErrNoRows
		}
	}
	return nil
}

func (p *PostgresDB) RemoveRepoStar(ctx context.Context, repoID, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`DELETE FROM repo_stars WHERE repo_id = $1 AND user_id = $2 AND tenant_id = $3`,
		repoID, userID, tenantID)
	return err
}

func (p *PostgresDB) IsRepoStarred(ctx context.Context, repoID, userID int64) (bool, error) {
	tenantID := tenantIDForContext(ctx)
	var exists bool
	if err := p.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM repo_stars WHERE repo_id = $1 AND user_id = $2 AND tenant_id = $3)`,
		repoID, userID, tenantID).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func (p *PostgresDB) CountRepoStars(ctx context.Context, repoID int64) (int, error) {
	tenantID := tenantIDForContext(ctx)
	var count int
	if err := p.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM repo_stars WHERE repo_id = $1 AND tenant_id = $2`,
		repoID, tenantID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (p *PostgresDB) ListRepoStargazers(ctx context.Context, repoID int64) ([]models.User, error) {
	return p.ListRepoStargazersPage(ctx, repoID, 1<<30, 0)
}

func (p *PostgresDB) ListRepoStargazersPage(ctx context.Context, repoID int64, limit, offset int) ([]models.User, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT u.id, u.username, u.email, u.password_hash, u.is_admin, u.email_verified, u.email_verified_at, u.created_at
		 FROM repo_stars rs
		 JOIN users u ON u.id = rs.user_id AND u.tenant_id = rs.tenant_id
		 WHERE rs.repo_id = $1 AND rs.tenant_id = $2
		 ORDER BY rs.created_at DESC, u.id DESC
		 LIMIT $3 OFFSET $4`,
		repoID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []models.User
	for rows.Next() {
		var u models.User
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.IsAdmin, &u.EmailVerified, &u.EmailVerifiedAt, &u.CreatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func (p *PostgresDB) ListUserStarredRepositories(ctx context.Context, userID int64) ([]models.Repository, error) {
	return p.ListUserStarredRepositoriesPage(ctx, userID, 1<<30, 0)
}

func (p *PostgresDB) ListUserStarredRepositoriesPage(ctx context.Context, userID int64, limit, offset int) ([]models.Repository, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, '')
		 FROM repo_stars rs
		 JOIN repositories r ON r.id = rs.repo_id AND r.tenant_id = rs.tenant_id
		 LEFT JOIN users u ON u.id = r.owner_user_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id AND o.tenant_id = r.tenant_id
		 WHERE rs.user_id = $1 AND rs.tenant_id = $2
		 ORDER BY rs.created_at DESC, r.id DESC
		 LIMIT $3 OFFSET $4`,
		userID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repos []models.Repository
	for rows.Next() {
		var r models.Repository
		if err := scanRepository(rows, &r, &r.OwnerName); err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

// --- Collaborators ---

func (p *PostgresDB) AddCollaborator(ctx context.Context, c *models.Collaborator) error {
	tenantID := tenantIDForContext(ctx)
	c.NormalizePermissions()
	result, err := p.db.ExecContext(ctx,
		`INSERT INTO collaborators (repo_id, user_id, role, can_push, can_merge, can_manage_issues, can_manage_settings, tenant_id)
		 SELECT r.id, u.id, $3, $4, $5, $6, $7, $8
		 FROM repositories r
		 JOIN users u ON u.id = $2 AND u.tenant_id = $8
		 WHERE r.id = $1 AND r.tenant_id = $8
		 ON CONFLICT (repo_id, user_id) DO UPDATE SET
		  role = EXCLUDED.role,
		  can_push = EXCLUDED.can_push,
		  can_merge = EXCLUDED.can_merge,
		  can_manage_issues = EXCLUDED.can_manage_issues,
		  can_manage_settings = EXCLUDED.can_manage_settings`,
		c.RepoID, c.UserID, c.Role, c.CanPush, c.CanMerge, c.CanManageIssues, c.CanManageSettings, tenantID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) GetCollaborator(ctx context.Context, repoID, userID int64) (*models.Collaborator, error) {
	tenantID := tenantIDForContext(ctx)
	c := &models.Collaborator{}
	err := p.db.QueryRowContext(ctx,
		`SELECT repo_id, user_id, role, can_push, can_merge, can_manage_issues, can_manage_settings
		 FROM collaborators
		 WHERE repo_id = $1 AND user_id = $2 AND tenant_id = $3`, repoID, userID, tenantID).
		Scan(&c.RepoID, &c.UserID, &c.Role, &c.CanPush, &c.CanMerge, &c.CanManageIssues, &c.CanManageSettings)
	if err != nil {
		return nil, err
	}
	c.NormalizePermissions()
	return c, nil
}

func (p *PostgresDB) ListCollaborators(ctx context.Context, repoID int64) ([]models.Collaborator, error) {
	return p.ListCollaboratorsPage(ctx, repoID, 1<<30, 0)
}

func (p *PostgresDB) ListCollaboratorsPage(ctx context.Context, repoID int64, limit, offset int) ([]models.Collaborator, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT repo_id, user_id, role, can_push, can_merge, can_manage_issues, can_manage_settings
		 FROM collaborators
		 WHERE repo_id = $1 AND tenant_id = $2
		 ORDER BY user_id
		 LIMIT $3 OFFSET $4`, repoID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var collabs []models.Collaborator
	for rows.Next() {
		var c models.Collaborator
		if err := rows.Scan(&c.RepoID, &c.UserID, &c.Role, &c.CanPush, &c.CanMerge, &c.CanManageIssues, &c.CanManageSettings); err != nil {
			return nil, err
		}
		c.NormalizePermissions()
		collabs = append(collabs, c)
	}
	return collabs, rows.Err()
}

func (p *PostgresDB) RemoveCollaborator(ctx context.Context, repoID, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM collaborators WHERE repo_id = $1 AND user_id = $2 AND tenant_id = $3`, repoID, userID, tenantID)
	return err
}

func (p *PostgresDB) AddRepoTeamAccess(ctx context.Context, access *models.RepoTeamAccess) error {
	tenantID := tenantIDForContext(ctx)
	access.NormalizePermissions()
	result, err := p.db.ExecContext(ctx,
		`INSERT INTO repo_team_access (repo_id, team_id, role, can_push, can_merge, can_manage_issues, can_manage_settings, tenant_id)
		 SELECT r.id, t.id, $3, $4, $5, $6, $7, $8
		 FROM repositories r
		 JOIN org_teams t ON t.id = $2 AND t.org_id = r.owner_org_id AND t.tenant_id = $8
		 WHERE r.id = $1 AND r.tenant_id = $8
		 ON CONFLICT (repo_id, team_id) DO UPDATE SET
		  role = EXCLUDED.role,
		  can_push = EXCLUDED.can_push,
		  can_merge = EXCLUDED.can_merge,
		  can_manage_issues = EXCLUDED.can_manage_issues,
		  can_manage_settings = EXCLUDED.can_manage_settings`,
		access.RepoID, access.TeamID, access.Role, access.CanPush, access.CanMerge, access.CanManageIssues, access.CanManageSettings, tenantID,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (p *PostgresDB) ListRepoTeamAccess(ctx context.Context, repoID int64) ([]models.RepoTeamAccess, error) {
	return p.ListRepoTeamAccessPage(ctx, repoID, 1<<30, 0)
}

func (p *PostgresDB) ListRepoTeamAccessPage(ctx context.Context, repoID int64, limit, offset int) ([]models.RepoTeamAccess, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT a.repo_id, a.team_id, t.org_id, t.slug, t.name, a.role, a.can_push, a.can_merge, a.can_manage_issues, a.can_manage_settings, a.created_at
		 FROM repo_team_access a
		 JOIN repositories r ON r.id = a.repo_id AND r.tenant_id = a.tenant_id
		 JOIN org_teams t ON t.id = a.team_id AND t.org_id = r.owner_org_id AND t.tenant_id = a.tenant_id
		 WHERE a.repo_id = $1 AND a.tenant_id = $2
		 ORDER BY t.name ASC, a.team_id ASC
		 LIMIT $3 OFFSET $4`,
		repoID, tenantID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accessList []models.RepoTeamAccess
	for rows.Next() {
		var access models.RepoTeamAccess
		if err := rows.Scan(
			&access.RepoID,
			&access.TeamID,
			&access.OrgID,
			&access.TeamSlug,
			&access.TeamName,
			&access.Role,
			&access.CanPush,
			&access.CanMerge,
			&access.CanManageIssues,
			&access.CanManageSettings,
			&access.CreatedAt,
		); err != nil {
			return nil, err
		}
		access.NormalizePermissions()
		accessList = append(accessList, access)
	}
	return accessList, rows.Err()
}

func (p *PostgresDB) RemoveRepoTeamAccess(ctx context.Context, repoID, teamID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM repo_team_access WHERE repo_id = $1 AND team_id = $2 AND tenant_id = $3`, repoID, teamID, tenantID)
	return err
}

func (p *PostgresDB) ClearRepoTeamAccess(ctx context.Context, repoID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx, `DELETE FROM repo_team_access WHERE repo_id = $1 AND tenant_id = $2`, repoID, tenantID)
	return err
}

func (p *PostgresDB) HasRepoTeamAccessRules(ctx context.Context, repoID int64) (bool, error) {
	tenantID := tenantIDForContext(ctx)
	var count int
	if err := p.db.QueryRowContext(ctx,
		`SELECT COUNT(*)
		 FROM repo_team_access a
		 JOIN repositories r ON r.id = a.repo_id AND r.tenant_id = a.tenant_id
		 JOIN org_teams t ON t.id = a.team_id AND t.org_id = r.owner_org_id AND t.tenant_id = a.tenant_id
		 WHERE a.repo_id = $1 AND a.tenant_id = $2`,
		repoID, tenantID,
	).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (p *PostgresDB) GetRepoTeamPermissions(ctx context.Context, repoID, userID int64) (models.CollaboratorPermissions, bool, error) {
	tenantID := tenantIDForContext(ctx)
	var perms models.CollaboratorPermissions
	var count int
	err := p.db.QueryRowContext(ctx,
		`SELECT
			COALESCE(BOOL_OR(a.can_push), FALSE),
			COALESCE(BOOL_OR(a.can_merge), FALSE),
			COALESCE(BOOL_OR(a.can_manage_issues), FALSE),
			COALESCE(BOOL_OR(a.can_manage_settings), FALSE),
			COUNT(*)
		 FROM repo_team_access a
		 JOIN repositories r ON r.id = a.repo_id AND r.tenant_id = a.tenant_id
		 JOIN org_teams t ON t.id = a.team_id AND t.org_id = r.owner_org_id AND t.tenant_id = a.tenant_id
		 JOIN org_team_members tm ON tm.team_id = a.team_id AND tm.tenant_id = a.tenant_id
		 WHERE a.repo_id = $1 AND tm.user_id = $2 AND a.tenant_id = $3`,
		repoID, userID, tenantID,
	).Scan(&perms.CanPush, &perms.CanMerge, &perms.CanManageIssues, &perms.CanManageSettings, &count)
	if err != nil {
		return models.CollaboratorPermissions{}, false, err
	}
	return perms, count > 0, nil
}
