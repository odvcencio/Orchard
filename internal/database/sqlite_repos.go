package database

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Repositories ---

func (s *SQLiteDB) CreateRepository(ctx context.Context, r *models.Repository) error {
	SetRepositoryDefaults(r)
	allowedMergeMethodsCSV, err := AllowedMergeMethodsCSV(r.AllowedMergeMethods, true)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO repositories (owner_user_id, owner_org_id, parent_repo_id, name, description, default_branch, allowed_merge_methods, delete_source_branch_on_merge, is_private, is_archived, storage_path)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.OwnerUserID, r.OwnerOrgID, r.ParentRepoID, r.Name, r.Description, r.DefaultBranch, allowedMergeMethodsCSV, BoolValue(r.DeleteSourceBranchOnMerge, true), r.IsPrivate, r.IsArchived, r.StoragePath)
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	r.AllowedMergeMethods = AllowedMergeMethodsFromCSV(allowedMergeMethodsCSV)
	r.DeleteSourceBranchOnMerge = BoolPtr(BoolValue(r.DeleteSourceBranchOnMerge, true))
	return nil
}

func (s *SQLiteDB) UpdateRepositoryStoragePath(ctx context.Context, id int64, storagePath string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE repositories SET storage_path = ? WHERE id = ?`, storagePath, id)
	return err
}

func (s *SQLiteDB) CloneRepoMetadata(ctx context.Context, sourceRepoID, targetRepoID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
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
					SELECT ?, git_hash, got_hash, object_type
					FROM hash_mapping
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO commit_metadata (repo_id, commit_hash, generation, parent_count, created_at, updated_at)
					SELECT ?, commit_hash, generation, parent_count, created_at, updated_at
					FROM commit_metadata
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO merge_base_cache (repo_id, left_hash, right_hash, base_hash, created_at, updated_at)
					SELECT ?, left_hash, right_hash, base_hash, created_at, updated_at
					FROM merge_base_cache
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO commit_indexes (repo_id, commit_hash, index_hash, created_at)
					SELECT ?, commit_hash, index_hash, created_at
					FROM commit_indexes
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO git_tree_entry_modes (repo_id, got_tree_hash, entry_name, mode, created_at)
					SELECT ?, got_tree_hash, entry_name, mode, created_at
					FROM git_tree_entry_modes
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_identities (repo_id, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit, created_at, updated_at)
					SELECT ?, stable_id, name, decl_kind, receiver, first_seen_commit, last_seen_commit, created_at, updated_at
					FROM entity_identities
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_versions (repo_id, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at)
					SELECT ?, stable_id, commit_hash, path, entity_hash, body_hash, name, decl_kind, receiver, created_at
					FROM entity_versions
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_index_commits (repo_id, commit_hash, symbol_count, created_at, updated_at)
					SELECT ?, commit_hash, symbol_count, created_at, updated_at
					FROM entity_index_commits
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO entity_index
						(repo_id, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at)
					SELECT ?, commit_hash, file_path, symbol_key, stable_id, kind, name, signature, receiver, language, doc_comment, start_line, end_line, created_at
					FROM entity_index
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO xref_definitions (repo_id, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at)
					SELECT ?, commit_hash, entity_id, file, package_name, kind, name, signature, receiver, start_line, end_line, callable, created_at
					FROM xref_definitions
					WHERE repo_id = ?`,
			args: []any{targetRepoID, sourceRepoID},
		},
		{
			query: `INSERT INTO xref_edges (repo_id, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at)
					SELECT ?, commit_hash, source_entity_id, target_entity_id, kind, source_file, source_line, resolution, count, created_at
					FROM xref_edges
					WHERE repo_id = ?`,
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

func (s *SQLiteDB) GetRepository(ctx context.Context, ownerName, repoName string) (*models.Repository, error) {
	r := &models.Repository{}
	err := scanRepository(s.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 u.username, COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE u.username = ? AND r.name = ?`, ownerName, repoName),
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
	// Fallback to org-owned repositories.
	err = scanRepository(s.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 o.name, COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 JOIN orgs o ON o.id = r.owner_org_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE o.name = ? AND r.name = ?`, ownerName, repoName),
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

func (s *SQLiteDB) GetRepositoryByRedirect(ctx context.Context, ownerName, repoName string) (*models.Repository, error) {
	r := &models.Repository{}
	err := scanRepository(s.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repo_path_redirects d
		 JOIN repositories r ON r.id = d.repo_id
		 LEFT JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE d.owner_name = ? AND d.repo_name = ?`, ownerName, repoName),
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

func (s *SQLiteDB) GetRepositoryByID(ctx context.Context, id int64) (*models.Repository, error) {
	r := &models.Repository{}
	err := scanRepository(s.db.QueryRowContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 LEFT JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.id = ?`, id),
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

func (s *SQLiteDB) ListUserRepositories(ctx context.Context, userID int64) ([]models.Repository, error) {
	return s.ListUserRepositoriesPage(ctx, userID, 1<<30, 0)
}

func (s *SQLiteDB) ListUserRepositoriesPage(ctx context.Context, userID int64, limit, offset int) ([]models.Repository, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 u.username, COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.owner_user_id = ?
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT ? OFFSET ?`, userID, limit, offset)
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

func (s *SQLiteDB) CountUserOwnedRepositoriesByVisibility(ctx context.Context, userID int64, isPrivate bool) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM repositories WHERE owner_user_id = ? AND is_private = ?`, userID, isPrivate).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLiteDB) ListRepositoryForks(ctx context.Context, parentRepoID int64) ([]models.Repository, error) {
	return s.ListRepositoryForksPage(ctx, parentRepoID, 1<<30, 0)
}

func (s *SQLiteDB) ListRepositoryForksPage(ctx context.Context, parentRepoID int64, limit, offset int) ([]models.Repository, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, '')
		 FROM repositories r
		 LEFT JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id
		 LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		 LEFT JOIN users pu ON pu.id = pr.owner_user_id
		 LEFT JOIN orgs po ON po.id = pr.owner_org_id
		 WHERE r.parent_repo_id = ?
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT ? OFFSET ?`, parentRepoID, limit, offset)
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

func (s *SQLiteDB) ListPublicRepositoriesPage(ctx context.Context, sortBy string, limit, offset int) ([]models.Repository, error) {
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
		(SELECT COUNT(*) FROM repo_stars WHERE repo_id = r.id) AS star_count
		FROM repositories r
		LEFT JOIN users u ON u.id = r.owner_user_id
		LEFT JOIN orgs o ON o.id = r.owner_org_id
		LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		LEFT JOIN users pu ON pu.id = pr.owner_user_id
		LEFT JOIN orgs po ON po.id = pr.owner_org_id
		WHERE r.is_private = 0
		ORDER BY ` + orderClause + `
		LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, query, limit, offset)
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

func (s *SQLiteDB) ListPublicRepositoriesByOwner(ctx context.Context, ownerName string) ([]models.Repository, error) {
	query := `SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		COALESCE(u.username, o.name, ''), COALESCE(pu.username, po.name, ''), COALESCE(pr.name, ''),
		(SELECT COUNT(*) FROM repo_stars WHERE repo_id = r.id) AS star_count
		FROM repositories r
		LEFT JOIN users u ON u.id = r.owner_user_id
		LEFT JOIN orgs o ON o.id = r.owner_org_id
		LEFT JOIN repositories pr ON pr.id = r.parent_repo_id
		LEFT JOIN users pu ON pu.id = pr.owner_user_id
		LEFT JOIN orgs po ON po.id = pr.owner_org_id
		WHERE r.is_private = 0 AND (u.username = ? OR o.name = ?)
		ORDER BY r.created_at DESC, r.id DESC`
	rows, err := s.db.QueryContext(ctx, query, ownerName, ownerName)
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

func (s *SQLiteDB) UpdateRepository(ctx context.Context, repo *models.Repository) error {
	if repo.DeleteSourceBranchOnMerge == nil {
		return fmt.Errorf("delete_source_branch_on_merge is required")
	}
	allowedMergeMethodsCSV, err := AllowedMergeMethodsCSV(repo.AllowedMergeMethods, false)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE repositories SET name = ?, description = ?, default_branch = ?, allowed_merge_methods = ?, delete_source_branch_on_merge = ?, is_private = ?, is_archived = ? WHERE id = ?`,
		repo.Name, repo.Description, repo.DefaultBranch, allowedMergeMethodsCSV, BoolValue(repo.DeleteSourceBranchOnMerge, true), repo.IsPrivate, repo.IsArchived, repo.ID)
	if err == nil {
		repo.AllowedMergeMethods = AllowedMergeMethodsFromCSV(allowedMergeMethodsCSV)
		repo.DeleteSourceBranchOnMerge = BoolPtr(BoolValue(repo.DeleteSourceBranchOnMerge, true))
	}
	return err
}

func (s *SQLiteDB) TransferRepository(ctx context.Context, repoID int64, ownerUserID, ownerOrgID *int64, name string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE repositories SET owner_user_id = ?, owner_org_id = ?, name = ? WHERE id = ?`,
		ownerUserID, ownerOrgID, name, repoID,
	)
	return err
}

func (s *SQLiteDB) CreateRepoPathRedirect(ctx context.Context, redirect *models.RepoPathRedirect) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO repo_path_redirects (repo_id, owner_name, repo_name)
		 VALUES (?, ?, ?)
		 ON CONFLICT(owner_name, repo_name) DO UPDATE SET repo_id = excluded.repo_id`,
		redirect.RepoID, redirect.OwnerName, redirect.RepoName,
	)
	return err
}

func (s *SQLiteDB) DeleteRepository(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
	return err
}

// --- Stars ---

func (s *SQLiteDB) AddRepoStar(ctx context.Context, repoID, userID int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO repo_stars (repo_id, user_id) VALUES (?, ?)`,
		repoID, userID)
	return err
}

func (s *SQLiteDB) RemoveRepoStar(ctx context.Context, repoID, userID int64) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM repo_stars WHERE repo_id = ? AND user_id = ?`,
		repoID, userID)
	return err
}

func (s *SQLiteDB) IsRepoStarred(ctx context.Context, repoID, userID int64) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM repo_stars WHERE repo_id = ? AND user_id = ?`,
		repoID, userID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteDB) CountRepoStars(ctx context.Context, repoID int64) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM repo_stars WHERE repo_id = ?`,
		repoID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLiteDB) ListRepoStargazers(ctx context.Context, repoID int64) ([]models.User, error) {
	return s.ListRepoStargazersPage(ctx, repoID, 1<<30, 0)
}

func (s *SQLiteDB) ListRepoStargazersPage(ctx context.Context, repoID int64, limit, offset int) ([]models.User, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT u.id, u.username, u.email, u.password_hash, u.is_admin, u.email_verified, u.email_verified_at, u.created_at
		 FROM repo_stars rs
		 JOIN users u ON u.id = rs.user_id
		 WHERE rs.repo_id = ?
		 ORDER BY rs.created_at DESC, u.id DESC
		 LIMIT ? OFFSET ?`,
		repoID, limit, offset)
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

func (s *SQLiteDB) ListUserStarredRepositories(ctx context.Context, userID int64) ([]models.Repository, error) {
	return s.ListUserStarredRepositoriesPage(ctx, userID, 1<<30, 0)
}

func (s *SQLiteDB) ListUserStarredRepositoriesPage(ctx context.Context, userID int64, limit, offset int) ([]models.Repository, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.owner_user_id, r.owner_org_id, r.parent_repo_id, r.name, r.description, r.default_branch, r.allowed_merge_methods, r.delete_source_branch_on_merge, r.is_private, r.is_archived, r.storage_path, r.created_at,
		 COALESCE(u.username, o.name, '')
		 FROM repo_stars rs
		 JOIN repositories r ON r.id = rs.repo_id
		 LEFT JOIN users u ON u.id = r.owner_user_id
		 LEFT JOIN orgs o ON o.id = r.owner_org_id
		 WHERE rs.user_id = ?
		 ORDER BY rs.created_at DESC, r.id DESC
		 LIMIT ? OFFSET ?`,
		userID, limit, offset)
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

func (s *SQLiteDB) AddCollaborator(ctx context.Context, c *models.Collaborator) error {
	c.NormalizePermissions()
	_, err := s.db.ExecContext(ctx,
		`INSERT OR REPLACE INTO collaborators
			(repo_id, user_id, role, can_push, can_merge, can_manage_issues, can_manage_settings)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.RepoID, c.UserID, c.Role, c.CanPush, c.CanMerge, c.CanManageIssues, c.CanManageSettings)
	return err
}

func (s *SQLiteDB) GetCollaborator(ctx context.Context, repoID, userID int64) (*models.Collaborator, error) {
	c := &models.Collaborator{}
	err := s.db.QueryRowContext(ctx,
		`SELECT repo_id, user_id, role, can_push, can_merge, can_manage_issues, can_manage_settings
		 FROM collaborators
		 WHERE repo_id = ? AND user_id = ?`, repoID, userID).
		Scan(&c.RepoID, &c.UserID, &c.Role, &c.CanPush, &c.CanMerge, &c.CanManageIssues, &c.CanManageSettings)
	if err != nil {
		return nil, err
	}
	c.NormalizePermissions()
	return c, nil
}

func (s *SQLiteDB) ListCollaborators(ctx context.Context, repoID int64) ([]models.Collaborator, error) {
	return s.ListCollaboratorsPage(ctx, repoID, 1<<30, 0)
}

func (s *SQLiteDB) ListCollaboratorsPage(ctx context.Context, repoID int64, limit, offset int) ([]models.Collaborator, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT repo_id, user_id, role, can_push, can_merge, can_manage_issues, can_manage_settings
		 FROM collaborators
		 WHERE repo_id = ?
		 ORDER BY user_id
		 LIMIT ? OFFSET ?`, repoID, limit, offset)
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

func (s *SQLiteDB) RemoveCollaborator(ctx context.Context, repoID, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM collaborators WHERE repo_id = ? AND user_id = ?`, repoID, userID)
	return err
}

func (s *SQLiteDB) AddRepoTeamAccess(ctx context.Context, access *models.RepoTeamAccess) error {
	access.NormalizePermissions()
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO repo_team_access
			(repo_id, team_id, role, can_push, can_merge, can_manage_issues, can_manage_settings)
		 SELECT r.id, t.id, ?, ?, ?, ?, ?
		 FROM repositories r
		 JOIN org_teams t ON t.id = ? AND t.org_id = r.owner_org_id
		 WHERE r.id = ?
		 ON CONFLICT(repo_id, team_id) DO UPDATE SET
		  role = excluded.role,
		  can_push = excluded.can_push,
		  can_merge = excluded.can_merge,
		  can_manage_issues = excluded.can_manage_issues,
		  can_manage_settings = excluded.can_manage_settings`,
		access.Role, access.CanPush, access.CanMerge, access.CanManageIssues, access.CanManageSettings, access.TeamID, access.RepoID,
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

func (s *SQLiteDB) ListRepoTeamAccess(ctx context.Context, repoID int64) ([]models.RepoTeamAccess, error) {
	return s.ListRepoTeamAccessPage(ctx, repoID, 1<<30, 0)
}

func (s *SQLiteDB) ListRepoTeamAccessPage(ctx context.Context, repoID int64, limit, offset int) ([]models.RepoTeamAccess, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT a.repo_id, a.team_id, t.org_id, t.slug, t.name, a.role, a.can_push, a.can_merge, a.can_manage_issues, a.can_manage_settings, a.created_at
		 FROM repo_team_access a
		 JOIN repositories r ON r.id = a.repo_id
		 JOIN org_teams t ON t.id = a.team_id AND t.org_id = r.owner_org_id
		 WHERE a.repo_id = ?
		 ORDER BY t.name ASC, a.team_id ASC
		 LIMIT ? OFFSET ?`,
		repoID, limit, offset,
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

func (s *SQLiteDB) RemoveRepoTeamAccess(ctx context.Context, repoID, teamID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM repo_team_access WHERE repo_id = ? AND team_id = ?`, repoID, teamID)
	return err
}

func (s *SQLiteDB) ClearRepoTeamAccess(ctx context.Context, repoID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM repo_team_access WHERE repo_id = ?`, repoID)
	return err
}

func (s *SQLiteDB) HasRepoTeamAccessRules(ctx context.Context, repoID int64) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*)
		 FROM repo_team_access a
		 JOIN repositories r ON r.id = a.repo_id
		 JOIN org_teams t ON t.id = a.team_id AND t.org_id = r.owner_org_id
		 WHERE a.repo_id = ?`,
		repoID,
	).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *SQLiteDB) GetRepoTeamPermissions(ctx context.Context, repoID, userID int64) (models.CollaboratorPermissions, bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT a.can_push, a.can_merge, a.can_manage_issues, a.can_manage_settings, a.role
		 FROM repo_team_access a
		 JOIN repositories r ON r.id = a.repo_id
		 JOIN org_teams t ON t.id = a.team_id AND t.org_id = r.owner_org_id
		 JOIN org_team_members tm ON tm.team_id = a.team_id
		 WHERE a.repo_id = ? AND tm.user_id = ?`,
		repoID, userID,
	)
	if err != nil {
		return models.CollaboratorPermissions{}, false, err
	}
	defer rows.Close()
	permissions := models.CollaboratorPermissions{}
	found := false
	for rows.Next() {
		var perms models.CollaboratorPermissions
		var role string
		if err := rows.Scan(&perms.CanPush, &perms.CanMerge, &perms.CanManageIssues, &perms.CanManageSettings, &role); err != nil {
			return models.CollaboratorPermissions{}, false, err
		}
		found = true
		permissions = models.MergeCollaboratorPermissions(permissions, perms, models.CollaboratorPermissionsForRole(role))
	}
	if err := rows.Err(); err != nil {
		return models.CollaboratorPermissions{}, false, err
	}
	return permissions, found, nil
}
