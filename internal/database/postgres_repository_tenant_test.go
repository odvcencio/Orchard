package database

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/odvcencio/orchard/internal/models"
)

func setupPostgresRepositoryTenantTestDB(t *testing.T) *PostgresDB {
	t.Helper()

	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	schema := []string{
		`CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			email TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			is_admin BOOLEAN NOT NULL DEFAULT FALSE,
			email_verified BOOLEAN NOT NULL DEFAULT FALSE,
			email_verified_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			tenant_id TEXT NOT NULL
		)`,
		`CREATE TABLE orgs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			tenant_id TEXT NOT NULL
		)`,
		`CREATE TABLE org_members (
			org_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			role TEXT NOT NULL DEFAULT 'member',
			tenant_id TEXT NOT NULL,
			PRIMARY KEY (org_id, user_id)
		)`,
		`CREATE TABLE repositories (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_user_id INTEGER,
			owner_org_id INTEGER,
			parent_repo_id INTEGER,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			default_branch TEXT NOT NULL DEFAULT 'main',
			allowed_merge_methods TEXT NOT NULL DEFAULT 'structural,squash,rebase',
			delete_source_branch_on_merge BOOLEAN NOT NULL DEFAULT TRUE,
			is_private BOOLEAN NOT NULL DEFAULT FALSE,
			is_archived BOOLEAN NOT NULL DEFAULT FALSE,
			storage_path TEXT NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			tenant_id TEXT NOT NULL
		)`,
		`CREATE TABLE collaborators (
			repo_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			role TEXT NOT NULL DEFAULT 'read',
			can_push BOOLEAN NOT NULL DEFAULT FALSE,
			can_merge BOOLEAN NOT NULL DEFAULT FALSE,
			can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
			can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
			tenant_id TEXT NOT NULL,
			PRIMARY KEY (repo_id, user_id)
		)`,
		`CREATE TABLE repo_stars (
			repo_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			tenant_id TEXT NOT NULL,
			PRIMARY KEY (repo_id, user_id)
		)`,
	}
	for _, stmt := range schema {
		if _, err := sqlDB.Exec(stmt); err != nil {
			t.Fatalf("exec schema statement: %v", err)
		}
	}

	return &PostgresDB{db: sqlDB}
}

func TestPostgresRepositoryTenantIsolationByID(t *testing.T) {
	db := setupPostgresRepositoryTenantTestDB(t)

	if _, err := db.db.Exec(`
		INSERT INTO users (id, username, email, password_hash, tenant_id)
		VALUES (1, 'alice', 'alice@example.com', 'hash-a', 'tenant-a'),
		       (2, 'bob', 'bob@example.com', 'hash-b', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	if _, err := db.db.Exec(`
		INSERT INTO repositories (id, owner_user_id, name, description, default_branch, is_private, storage_path, tenant_id)
		VALUES (11, 1, 'alpha', 'a', 'main', FALSE, '/tmp/a', 'tenant-a'),
		       (22, 2, 'beta',  'b', 'main', FALSE, '/tmp/b', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed repositories: %v", err)
	}

	repo, err := db.GetRepositoryByID(WithTenantID(context.Background(), "tenant-a"), 11)
	if err != nil {
		t.Fatalf("GetRepositoryByID tenant match: %v", err)
	}
	if repo.ID != 11 {
		t.Fatalf("repo.ID = %d, want 11", repo.ID)
	}

	_, err = db.GetRepositoryByID(WithTenantID(context.Background(), "tenant-a"), 22)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetRepositoryByID cross-tenant error = %v, want %v", err, sql.ErrNoRows)
	}
}

func TestPostgresCreateRepositorySetsTenantIDFromContext(t *testing.T) {
	db := setupPostgresRepositoryTenantTestDB(t)

	if _, err := db.db.Exec(`
		INSERT INTO users (id, username, email, password_hash, tenant_id)
		VALUES (1, 'alice', 'alice@example.com', 'hash-a', 'tenant-a')
	`); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	ownerID := int64(1)
	repo := &models.Repository{
		OwnerUserID:   &ownerID,
		Name:          "tenant-aware-repo",
		Description:   "repo",
		DefaultBranch: "main",
		StoragePath:   "/tmp/repo",
	}
	if err := db.CreateRepository(WithTenantID(context.Background(), "tenant-a"), repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	if len(repo.AllowedMergeMethods) != 3 {
		t.Fatalf("allowed merge methods = %+v, want defaults", repo.AllowedMergeMethods)
	}
	if repo.DeleteSourceBranchOnMerge == nil || !*repo.DeleteSourceBranchOnMerge {
		t.Fatalf("delete_source_branch_on_merge = %+v, want true", repo.DeleteSourceBranchOnMerge)
	}

	var tenantID string
	if err := db.db.QueryRow(`SELECT tenant_id FROM repositories WHERE id = $1`, repo.ID).Scan(&tenantID); err != nil {
		t.Fatalf("query tenant_id: %v", err)
	}
	if tenantID != "tenant-a" {
		t.Fatalf("tenant_id = %q, want %q", tenantID, "tenant-a")
	}
}

func TestPostgresOrgMemberTenantIsolation(t *testing.T) {
	db := setupPostgresRepositoryTenantTestDB(t)

	if _, err := db.db.Exec(`
		INSERT INTO users (id, username, email, password_hash, tenant_id)
		VALUES (1, 'alice', 'alice@example.com', 'hash-a', 'tenant-a'),
		       (2, 'bob', 'bob@example.com', 'hash-b', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	if _, err := db.db.Exec(`
		INSERT INTO orgs (id, name, display_name, tenant_id)
		VALUES (11, 'eng', 'Engineering', 'tenant-a')
	`); err != nil {
		t.Fatalf("seed orgs: %v", err)
	}

	member := &models.OrgMember{OrgID: 11, UserID: 1, Role: "owner"}
	if err := db.AddOrgMember(WithTenantID(context.Background(), "tenant-a"), member); err != nil {
		t.Fatalf("AddOrgMember tenant match: %v", err)
	}

	var tenantID string
	if err := db.db.QueryRow(`SELECT tenant_id FROM org_members WHERE org_id = $1 AND user_id = $2`, member.OrgID, member.UserID).Scan(&tenantID); err != nil {
		t.Fatalf("query org_members tenant_id: %v", err)
	}
	if tenantID != "tenant-a" {
		t.Fatalf("tenant_id = %q, want %q", tenantID, "tenant-a")
	}

	denied := &models.OrgMember{OrgID: 11, UserID: 2, Role: "member"}
	if err := db.AddOrgMember(WithTenantID(context.Background(), "tenant-a"), denied); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("AddOrgMember cross-tenant error = %v, want %v", err, sql.ErrNoRows)
	}

	if _, err := db.db.Exec(`
		INSERT INTO org_members (org_id, user_id, role, tenant_id)
		VALUES (11, 2, 'member', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed inconsistent org_members row: %v", err)
	}

	members, err := db.ListOrgMembers(WithTenantID(context.Background(), "tenant-a"), 11)
	if err != nil {
		t.Fatalf("ListOrgMembers: %v", err)
	}
	if len(members) != 1 {
		t.Fatalf("ListOrgMembers() length = %d, want 1", len(members))
	}
}

func TestPostgresCollaboratorTenantIsolation(t *testing.T) {
	db := setupPostgresRepositoryTenantTestDB(t)

	if _, err := db.db.Exec(`
		INSERT INTO users (id, username, email, password_hash, tenant_id)
		VALUES (1, 'alice', 'alice@example.com', 'hash-a', 'tenant-a'),
		       (2, 'bob', 'bob@example.com', 'hash-b', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	if _, err := db.db.Exec(`
		INSERT INTO repositories (id, owner_user_id, name, description, default_branch, is_private, storage_path, tenant_id)
		VALUES (11, 1, 'alpha', 'a', 'main', FALSE, '/tmp/a', 'tenant-a')
	`); err != nil {
		t.Fatalf("seed repositories: %v", err)
	}

	collab := &models.Collaborator{RepoID: 11, UserID: 1, Role: "write"}
	if err := db.AddCollaborator(WithTenantID(context.Background(), "tenant-a"), collab); err != nil {
		t.Fatalf("AddCollaborator tenant match: %v", err)
	}

	var tenantID string
	if err := db.db.QueryRow(`SELECT tenant_id FROM collaborators WHERE repo_id = $1 AND user_id = $2`, collab.RepoID, collab.UserID).Scan(&tenantID); err != nil {
		t.Fatalf("query collaborators tenant_id: %v", err)
	}
	if tenantID != "tenant-a" {
		t.Fatalf("tenant_id = %q, want %q", tenantID, "tenant-a")
	}

	denied := &models.Collaborator{RepoID: 11, UserID: 2, Role: "read"}
	if err := db.AddCollaborator(WithTenantID(context.Background(), "tenant-a"), denied); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("AddCollaborator cross-tenant error = %v, want %v", err, sql.ErrNoRows)
	}

	if _, err := db.db.Exec(`
		INSERT INTO collaborators (repo_id, user_id, role, tenant_id)
		VALUES (11, 2, 'read', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed inconsistent collaborators row: %v", err)
	}

	collaborators, err := db.ListCollaborators(WithTenantID(context.Background(), "tenant-a"), 11)
	if err != nil {
		t.Fatalf("ListCollaborators: %v", err)
	}
	if len(collaborators) != 1 {
		t.Fatalf("ListCollaborators() length = %d, want 1", len(collaborators))
	}
}

func TestPostgresRepoStarTenantIsolation(t *testing.T) {
	db := setupPostgresRepositoryTenantTestDB(t)

	if _, err := db.db.Exec(`
		INSERT INTO users (id, username, email, password_hash, tenant_id)
		VALUES (1, 'alice', 'alice@example.com', 'hash-a', 'tenant-a')
	`); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	if _, err := db.db.Exec(`
		INSERT INTO repositories (id, owner_user_id, name, description, default_branch, is_private, storage_path, tenant_id)
		VALUES (11, 1, 'alpha', 'a', 'main', FALSE, '/tmp/a', 'tenant-a'),
		       (12, 1, 'beta', 'b', 'main', FALSE, '/tmp/b', 'tenant-a')
	`); err != nil {
		t.Fatalf("seed repositories: %v", err)
	}
	if _, err := db.db.Exec(`
		INSERT INTO repo_stars (repo_id, user_id, tenant_id)
		VALUES (11, 1, 'tenant-b')
	`); err != nil {
		t.Fatalf("seed inconsistent repo_stars row: %v", err)
	}

	count, err := db.CountRepoStars(WithTenantID(context.Background(), "tenant-a"), 11)
	if err != nil {
		t.Fatalf("CountRepoStars: %v", err)
	}
	if count != 0 {
		t.Fatalf("CountRepoStars() = %d, want 0", count)
	}

	starred, err := db.IsRepoStarred(WithTenantID(context.Background(), "tenant-a"), 11, 1)
	if err != nil {
		t.Fatalf("IsRepoStarred: %v", err)
	}
	if starred {
		t.Fatal("IsRepoStarred() = true, want false for cross-tenant star row")
	}

	stargazers, err := db.ListRepoStargazers(WithTenantID(context.Background(), "tenant-a"), 11)
	if err != nil {
		t.Fatalf("ListRepoStargazers: %v", err)
	}
	if len(stargazers) != 0 {
		t.Fatalf("ListRepoStargazers() length = %d, want 0", len(stargazers))
	}

	repos, err := db.ListUserStarredRepositories(WithTenantID(context.Background(), "tenant-a"), 1)
	if err != nil {
		t.Fatalf("ListUserStarredRepositories: %v", err)
	}
	if len(repos) != 0 {
		t.Fatalf("ListUserStarredRepositories() length = %d, want 0", len(repos))
	}

	if err := db.AddRepoStar(WithTenantID(context.Background(), "tenant-a"), 12, 1); err != nil {
		t.Fatalf("AddRepoStar tenant match: %v", err)
	}

	var tenantID string
	if err := db.db.QueryRow(`SELECT tenant_id FROM repo_stars WHERE repo_id = $1 AND user_id = $2`, 12, 1).Scan(&tenantID); err != nil {
		t.Fatalf("query repo_stars tenant_id: %v", err)
	}
	if tenantID != "tenant-a" {
		t.Fatalf("tenant_id = %q, want %q", tenantID, "tenant-a")
	}
}
