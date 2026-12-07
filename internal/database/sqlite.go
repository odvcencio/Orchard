package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

type SQLiteDB struct {
	db *sql.DB
}

func OpenSQLite(dsn string) (*SQLiteDB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Enable WAL mode and foreign keys
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("pragma %s: %w", pragma, err)
		}
	}
	db.SetMaxOpenConns(1)
	return &SQLiteDB{db: db}, nil
}

func (s *SQLiteDB) Close() error { return s.db.Close() }

func (s *SQLiteDB) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *SQLiteDB) Migrate(ctx context.Context) error {
	return runMigrations(ctx, s.db, "sqlite", []versionedMigration{
		{
			Version: 1,
			Name:    "baseline_schema",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, schema); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `INSERT INTO entity_index_fts(entity_index_fts) VALUES('rebuild')`)
				return err
			},
		},
		{
			Version: 2,
			Name:    "legacy_schema_backfills",
			Apply:   s.migrateLegacySchema,
		},
		{
			Version: 3,
			Name:    "user_sessions",
			Apply:   s.migrateUserSessionsSchema,
		},
		{
			Version: 4,
			Name:    "webhook_delivery_jobs",
			Apply:   s.migrateWebhookDeliveryJobsSchema,
		},
		{
			Version: 5,
			Name:    "review_dismissal",
			Apply:   s.migrateReviewDismissalSchema,
		},
		{
			Version: 6,
			Name:    "collaborator_permissions",
			Apply:   s.migrateCollaboratorPermissionsSchema,
		},
		{
			Version: 7,
			Name:    "email_verification",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				statements := []string{
					`ALTER TABLE users ADD COLUMN email_verified BOOLEAN NOT NULL DEFAULT FALSE`,
					`ALTER TABLE users ADD COLUMN email_verified_at DATETIME`,
				}
				for _, stmt := range statements {
					if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 8,
			Name:    "comment_threading",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				statements := []string{
					`ALTER TABLE pr_comments ADD COLUMN parent_comment_id INTEGER REFERENCES pr_comments(id) ON DELETE SET NULL`,
					`CREATE INDEX IF NOT EXISTS idx_pr_comments_parent ON pr_comments(parent_comment_id)`,
				}
				for _, stmt := range statements {
					if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
						return err
					}
				}
				return nil
			},
		},
		{
			Version: 9,
			Name:    "release_assets",
			Apply:   s.migrateReleaseAssetsSchema,
		},
		{
			Version: 10,
			Name:    "issue_metadata",
			Apply:   s.migrateIssueMetadataSchema,
		},
		{
			Version: 11,
			Name:    "org_teams",
			Apply:   s.migrateOrgTeamsSchema,
		},
		{
			Version: 12,
			Name:    "repo_workflows",
			Apply:   s.migrateWorkflowSchema,
		},
		{
			Version: 13,
			Name:    "workflow_run_artifacts",
			Apply:   s.migrateWorkflowRunArtifactsSchema,
		},
		{
			Version: 14,
			Name:    "repository_merge_policy",
			Apply:   s.migrateRepositoryMergePolicySchema,
		},
		{
			Version: 15,
			Name:    "protected_tag_rules",
			Apply:   s.migrateProtectedTagRulesSchema,
		},
		{
			Version: 16,
			Name:    "repository_archive_and_identity",
			Apply:   s.migrateRepositoryArchiveAndIdentitySchema,
		},
		{
			Version: 17,
			Name:    "repository_transfer_redirects",
			Apply:   s.migrateRepositoryTransferRedirectsSchema,
		},
		{
			Version: 18,
			Name:    "oauth_identities",
			Apply:   s.migrateOAuthIdentitiesSchema,
		},
		{
			Version: 19,
			Name:    "repo_push_mirrors",
			Apply:   s.migratePushMirrorsSchema,
		},
		{
			Version: 20,
			Name:    "auth_cleanup_and_job_lease_indexes",
			Apply:   s.migrateAuthCleanupAndJobLeaseIndexes,
		},
		{
			Version: 21,
			Name:    "hash_mapping_allow_multi_git_per_got",
			Apply:   s.migrateHashMappingAllowMultiGitPerGot,
		},
	},
	)
}

func (s *SQLiteDB) migrateHashMappingAllowMultiGitPerGot(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE TABLE hash_mapping_new (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	git_hash TEXT NOT NULL,
	got_hash TEXT NOT NULL,
	object_type TEXT NOT NULL,
	PRIMARY KEY (repo_id, git_hash)
);
INSERT OR IGNORE INTO hash_mapping_new (repo_id, git_hash, got_hash, object_type)
SELECT repo_id, git_hash, got_hash, object_type FROM hash_mapping;
DROP TABLE hash_mapping;
ALTER TABLE hash_mapping_new RENAME TO hash_mapping;
CREATE INDEX IF NOT EXISTS idx_hash_mapping_git ON hash_mapping(repo_id, git_hash);
CREATE INDEX IF NOT EXISTS idx_hash_mapping_got ON hash_mapping(repo_id, got_hash);
`)
	return err
}

func (s *SQLiteDB) migrateAuthCleanupAndJobLeaseIndexes(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS idx_magic_link_tokens_expires_at ON magic_link_tokens(expires_at);
CREATE INDEX IF NOT EXISTS idx_ssh_auth_challenges_expires_at ON ssh_auth_challenges(expires_at);
CREATE INDEX IF NOT EXISTS idx_webauthn_sessions_expires_at ON webauthn_sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_indexing_jobs_status_started ON indexing_jobs(status, started_at);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_status_started ON webhook_delivery_jobs(status, started_at);
`)
	return err
}

func (s *SQLiteDB) migrateLegacySchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE pr_comments ADD COLUMN entity_stable_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE pull_requests ADD COLUMN is_draft BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE repositories ADD COLUMN parent_repo_id INTEGER`,
		`ALTER TABLE branch_protection_rules ADD COLUMN require_entity_owner_approval BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE branch_protection_rules ADD COLUMN require_lint_pass BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE branch_protection_rules ADD COLUMN require_no_new_dead_code BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE branch_protection_rules ADD COLUMN require_signed_commits BOOLEAN NOT NULL DEFAULT FALSE`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) migrateUserSessionsSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS user_sessions (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL,
	last_used_at DATETIME,
	revoked_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_user_sessions_user_active ON user_sessions(user_id, revoked_at, expires_at);
CREATE INDEX IF NOT EXISTS idx_user_sessions_expires ON user_sessions(expires_at);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateWebhookDeliveryJobsSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS webhook_delivery_jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	webhook_id INTEGER NOT NULL REFERENCES repo_webhooks(id) ON DELETE CASCADE,
	event TEXT NOT NULL,
	delivery_uid TEXT NOT NULL,
	request_body TEXT NOT NULL DEFAULT '',
	redelivery_of_id INTEGER,
	status TEXT NOT NULL DEFAULT 'queued',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	started_at DATETIME,
	completed_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_claim ON webhook_delivery_jobs(status, next_attempt_at, id);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_webhook ON webhook_delivery_jobs(webhook_id, created_at DESC);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateReviewDismissalSchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE pr_reviews ADD COLUMN dismissed_at DATETIME`,
		`ALTER TABLE pr_reviews ADD COLUMN dismissed_by_user_id INTEGER REFERENCES users(id)`,
		`ALTER TABLE pr_reviews ADD COLUMN dismissal_reason TEXT NOT NULL DEFAULT ''`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) migrateCollaboratorPermissionsSchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE collaborators ADD COLUMN can_push BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE collaborators ADD COLUMN can_merge BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE collaborators ADD COLUMN can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE collaborators ADD COLUMN can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE`,
		`UPDATE collaborators
		 SET can_push = CASE WHEN role IN ('write', 'admin') THEN TRUE ELSE FALSE END
		 WHERE can_push = FALSE`,
		`UPDATE collaborators
		 SET can_merge = CASE WHEN role IN ('write', 'admin') THEN TRUE ELSE FALSE END
		 WHERE can_merge = FALSE`,
		`UPDATE collaborators
		 SET can_manage_issues = CASE WHEN role IN ('write', 'admin') THEN TRUE ELSE FALSE END
		 WHERE can_manage_issues = FALSE`,
		`UPDATE collaborators
		 SET can_manage_settings = CASE WHEN role = 'admin' THEN TRUE ELSE FALSE END
		 WHERE can_manage_settings = FALSE`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) migrateReleaseAssetsSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS release_assets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	tag_name TEXT NOT NULL,
	name TEXT NOT NULL,
	content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	storage_path TEXT NOT NULL,
	created_by_user_id INTEGER NOT NULL REFERENCES users(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_release_assets_repo_tag_created ON release_assets(repo_id, tag_name, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_release_assets_repo_id ON release_assets(repo_id, id);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateIssueMetadataSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS issue_labels (
	issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	color TEXT NOT NULL,
	PRIMARY KEY (issue_id, name)
);
CREATE TABLE IF NOT EXISTS issue_assignees (
	issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (issue_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_issue_labels_issue ON issue_labels(issue_id, name);
CREATE INDEX IF NOT EXISTS idx_issue_assignees_issue ON issue_assignees(issue_id, user_id);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateOrgTeamsSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS org_teams (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	org_id INTEGER NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
	slug TEXT NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(org_id, slug)
);
CREATE TABLE IF NOT EXISTS org_team_members (
	team_id INTEGER NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (team_id, user_id)
);
CREATE TABLE IF NOT EXISTS repo_team_access (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	team_id INTEGER NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'read',
	can_push BOOLEAN NOT NULL DEFAULT FALSE,
	can_merge BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, team_id)
);
CREATE INDEX IF NOT EXISTS idx_org_teams_org_slug ON org_teams(org_id, slug);
CREATE INDEX IF NOT EXISTS idx_org_team_members_team_user ON org_team_members(team_id, user_id);
CREATE INDEX IF NOT EXISTS idx_org_team_members_user_team ON org_team_members(user_id, team_id);
CREATE INDEX IF NOT EXISTS idx_repo_team_access_repo_team ON repo_team_access(repo_id, team_id);
UPDATE repo_team_access
SET can_push = CASE WHEN role IN ('write', 'admin') THEN TRUE ELSE FALSE END
WHERE can_push = FALSE;
UPDATE repo_team_access
SET can_merge = CASE WHEN role IN ('write', 'admin') THEN TRUE ELSE FALSE END
WHERE can_merge = FALSE;
UPDATE repo_team_access
SET can_manage_issues = CASE WHEN role IN ('write', 'admin') THEN TRUE ELSE FALSE END
WHERE can_manage_issues = FALSE;
UPDATE repo_team_access
SET can_manage_settings = CASE WHEN role = 'admin' THEN TRUE ELSE FALSE END
WHERE can_manage_settings = FALSE;
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateWorkflowSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS repo_workflows (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	slug TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_manual_dispatch BOOLEAN NOT NULL DEFAULT TRUE,
	default_ref TEXT NOT NULL DEFAULT '',
	created_by_user_id INTEGER NOT NULL REFERENCES users(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(repo_id, slug)
);
CREATE TABLE IF NOT EXISTS workflow_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	workflow_id INTEGER REFERENCES repo_workflows(id) ON DELETE SET NULL,
	workflow_name TEXT NOT NULL,
	sync_key TEXT NOT NULL UNIQUE,
	trigger TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	conclusion TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL DEFAULT '',
	head_commit TEXT NOT NULL DEFAULT '',
	details_url TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	pr_id INTEGER REFERENCES pull_requests(id) ON DELETE CASCADE,
	requested_by_user_id INTEGER REFERENCES users(id),
	run_number INTEGER NOT NULL DEFAULT 1,
	attempt INTEGER NOT NULL DEFAULT 1,
	started_at DATETIME,
	completed_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_repo_slug ON repo_workflows(repo_id, slug);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_repo_created ON repo_workflows(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_repo_created ON workflow_runs(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_repo_workflow ON workflow_runs(repo_id, workflow_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_sync_key ON workflow_runs(sync_key);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateWorkflowRunArtifactsSchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE workflow_runs ADD COLUMN log_text TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS workflow_run_artifacts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
			run_id INTEGER NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			content_type TEXT NOT NULL DEFAULT '',
			size_bytes INTEGER NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			storage_path TEXT NOT NULL,
			created_by_user_id INTEGER NOT NULL REFERENCES users(id),
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_workflow_run_artifacts_repo_run_created ON workflow_run_artifacts(repo_id, run_id, created_at DESC)`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) migrateRepositoryMergePolicySchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE repositories ADD COLUMN allowed_merge_methods TEXT NOT NULL DEFAULT 'structural,squash,rebase'`,
		`ALTER TABLE repositories ADD COLUMN delete_source_branch_on_merge BOOLEAN NOT NULL DEFAULT TRUE`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) migrateProtectedTagRulesSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS protected_tag_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	pattern TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_update BOOLEAN NOT NULL DEFAULT FALSE,
	allow_delete BOOLEAN NOT NULL DEFAULT FALSE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(repo_id, pattern)
);
CREATE INDEX IF NOT EXISTS idx_protected_tag_rules_repo_pattern ON protected_tag_rules(repo_id, pattern);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateRepositoryArchiveAndIdentitySchema(ctx context.Context, tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE repositories ADD COLUMN is_archived BOOLEAN NOT NULL DEFAULT FALSE`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_repositories_owner_org_name_unique ON repositories(owner_org_id, name)`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil && !isSQLiteDuplicateColumnErr(err) {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) migrateRepositoryTransferRedirectsSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS repo_path_redirects (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	owner_name TEXT NOT NULL,
	repo_name TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (owner_name, repo_name)
);
CREATE INDEX IF NOT EXISTS idx_repo_path_redirects_repo ON repo_path_redirects(repo_id);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migrateOAuthIdentitiesSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS oauth_identities (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	provider TEXT NOT NULL,
	provider_user_id TEXT NOT NULL,
	provider_username TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE (provider, provider_user_id),
	UNIQUE (user_id, provider)
);
CREATE INDEX IF NOT EXISTS idx_oauth_identities_user ON oauth_identities(user_id);
`); err != nil {
		return err
	}
	return nil
}

func (s *SQLiteDB) migratePushMirrorsSchema(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS repo_push_mirrors (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	remote_url TEXT NOT NULL,
	auth_token TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	sync_on_push BOOLEAN NOT NULL DEFAULT TRUE,
	last_sync_at DATETIME,
	last_status TEXT NOT NULL DEFAULT 'pending',
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE (repo_id, remote_url)
);
CREATE INDEX IF NOT EXISTS idx_repo_push_mirrors_repo ON repo_push_mirrors(repo_id);
`); err != nil {
		return err
	}
	return nil
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	email TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	is_admin BOOLEAN NOT NULL DEFAULT FALSE,
	email_verified BOOLEAN NOT NULL DEFAULT FALSE,
	email_verified_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ssh_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	fingerprint TEXT NOT NULL UNIQUE,
	public_key TEXT NOT NULL,
	key_type TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS magic_link_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at DATETIME NOT NULL,
	used_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ssh_auth_challenges (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	fingerprint TEXT NOT NULL,
	challenge TEXT NOT NULL,
	expires_at DATETIME NOT NULL,
	used_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS webauthn_credentials (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	credential_id TEXT NOT NULL UNIQUE,
	data_json TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_used_at DATETIME
);

CREATE TABLE IF NOT EXISTS webauthn_sessions (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	flow TEXT NOT NULL,
	data_json TEXT NOT NULL,
	expires_at DATETIME NOT NULL,
	used_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_sessions (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL,
	last_used_at DATETIME,
	revoked_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS orgs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	display_name TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS org_members (
	org_id INTEGER NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'member',
	PRIMARY KEY (org_id, user_id)
);

CREATE TABLE IF NOT EXISTS org_teams (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	org_id INTEGER NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
	slug TEXT NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(org_id, slug)
);

CREATE TABLE IF NOT EXISTS org_team_members (
	team_id INTEGER NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (team_id, user_id)
);

CREATE TABLE IF NOT EXISTS repositories (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	owner_user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
	owner_org_id INTEGER,
	parent_repo_id INTEGER REFERENCES repositories(id) ON DELETE SET NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	default_branch TEXT NOT NULL DEFAULT 'main',
	allowed_merge_methods TEXT NOT NULL DEFAULT 'structural,squash,rebase',
	delete_source_branch_on_merge BOOLEAN NOT NULL DEFAULT TRUE,
	is_private BOOLEAN NOT NULL DEFAULT FALSE,
	is_archived BOOLEAN NOT NULL DEFAULT FALSE,
	storage_path TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(owner_user_id, name),
	UNIQUE(owner_org_id, name)
);

CREATE TABLE IF NOT EXISTS repo_path_redirects (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	owner_name TEXT NOT NULL,
	repo_name TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (owner_name, repo_name)
);

CREATE TABLE IF NOT EXISTS collaborators (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'read',
	can_push BOOLEAN NOT NULL DEFAULT FALSE,
	can_merge BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
	PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE IF NOT EXISTS repo_team_access (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	team_id INTEGER NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'read',
	can_push BOOLEAN NOT NULL DEFAULT FALSE,
	can_merge BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, team_id)
);

CREATE TABLE IF NOT EXISTS repo_stars (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE IF NOT EXISTS pull_requests (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	number INTEGER NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'open',
	is_draft BOOLEAN NOT NULL DEFAULT FALSE,
	author_id INTEGER NOT NULL REFERENCES users(id),
	source_branch TEXT NOT NULL,
	target_branch TEXT NOT NULL,
	source_commit TEXT NOT NULL DEFAULT '',
	target_commit TEXT NOT NULL DEFAULT '',
	merge_commit TEXT NOT NULL DEFAULT '',
	merge_method TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	merged_at DATETIME,
	UNIQUE(repo_id, number)
);

CREATE TABLE IF NOT EXISTS pr_comments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pr_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
	author_id INTEGER NOT NULL REFERENCES users(id),
	body TEXT NOT NULL,
	file_path TEXT NOT NULL DEFAULT '',
	entity_key TEXT NOT NULL DEFAULT '',
	entity_stable_id TEXT NOT NULL DEFAULT '',
	line_number INTEGER,
	commit_hash TEXT NOT NULL DEFAULT '',
	parent_comment_id INTEGER REFERENCES pr_comments(id) ON DELETE SET NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS pr_reviews (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pr_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
	author_id INTEGER NOT NULL REFERENCES users(id),
	state TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	commit_hash TEXT NOT NULL DEFAULT '',
	dismissed_at DATETIME,
	dismissed_by_user_id INTEGER REFERENCES users(id),
	dismissal_reason TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS issues (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	number INTEGER NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'open',
	author_id INTEGER NOT NULL REFERENCES users(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	closed_at DATETIME,
	UNIQUE(repo_id, number)
);

CREATE TABLE IF NOT EXISTS issue_comments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	author_id INTEGER NOT NULL REFERENCES users(id),
	body TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS issue_labels (
	issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	color TEXT NOT NULL,
	PRIMARY KEY (issue_id, name)
);

CREATE TABLE IF NOT EXISTS issue_assignees (
	issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (issue_id, user_id)
);

CREATE TABLE IF NOT EXISTS notifications (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	actor_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	type TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	resource_path TEXT NOT NULL DEFAULT '',
	repo_id INTEGER REFERENCES repositories(id) ON DELETE CASCADE,
	pr_id INTEGER REFERENCES pull_requests(id) ON DELETE CASCADE,
	issue_id INTEGER REFERENCES issues(id) ON DELETE CASCADE,
	read_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS branch_protection_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	branch TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	require_approvals BOOLEAN NOT NULL DEFAULT FALSE,
	required_approvals INTEGER NOT NULL DEFAULT 1,
	require_status_checks BOOLEAN NOT NULL DEFAULT FALSE,
	require_entity_owner_approval BOOLEAN NOT NULL DEFAULT FALSE,
	require_lint_pass BOOLEAN NOT NULL DEFAULT FALSE,
	require_no_new_dead_code BOOLEAN NOT NULL DEFAULT FALSE,
	require_signed_commits BOOLEAN NOT NULL DEFAULT FALSE,
	required_checks_csv TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(repo_id, branch)
);

CREATE TABLE IF NOT EXISTS protected_tag_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	pattern TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_update BOOLEAN NOT NULL DEFAULT FALSE,
	allow_delete BOOLEAN NOT NULL DEFAULT FALSE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(repo_id, pattern)
);

CREATE INDEX IF NOT EXISTS idx_protected_tag_rules_repo_pattern ON protected_tag_rules(repo_id, pattern);

CREATE TABLE IF NOT EXISTS pr_check_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pr_id INTEGER NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	conclusion TEXT NOT NULL DEFAULT '',
	details_url TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	head_commit TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(pr_id, name)
);

CREATE TABLE IF NOT EXISTS repo_workflows (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	slug TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_manual_dispatch BOOLEAN NOT NULL DEFAULT TRUE,
	default_ref TEXT NOT NULL DEFAULT '',
	created_by_user_id INTEGER NOT NULL REFERENCES users(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(repo_id, slug)
);

CREATE TABLE IF NOT EXISTS workflow_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	workflow_id INTEGER REFERENCES repo_workflows(id) ON DELETE SET NULL,
	workflow_name TEXT NOT NULL,
	sync_key TEXT NOT NULL UNIQUE,
	trigger TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	conclusion TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL DEFAULT '',
	head_commit TEXT NOT NULL DEFAULT '',
	details_url TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	pr_id INTEGER REFERENCES pull_requests(id) ON DELETE CASCADE,
	requested_by_user_id INTEGER REFERENCES users(id),
	run_number INTEGER NOT NULL DEFAULT 1,
	attempt INTEGER NOT NULL DEFAULT 1,
	started_at DATETIME,
	completed_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS repo_runner_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	token_prefix TEXT NOT NULL,
	created_by_user_id INTEGER NOT NULL REFERENCES users(id),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_used_at DATETIME,
	expires_at DATETIME,
	revoked_at DATETIME
);

CREATE TABLE IF NOT EXISTS agent_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	repo_id INTEGER REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	token_prefix TEXT NOT NULL,
	agent_type TEXT NOT NULL DEFAULT 'custom',
	scopes TEXT NOT NULL DEFAULT '*',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_used_at DATETIME,
	expires_at DATETIME,
	revoked_at DATETIME
);

CREATE TABLE IF NOT EXISTS repo_webhooks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	url TEXT NOT NULL,
	secret TEXT NOT NULL DEFAULT '',
	events_csv TEXT NOT NULL DEFAULT '*',
	active BOOLEAN NOT NULL DEFAULT TRUE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	webhook_id INTEGER NOT NULL REFERENCES repo_webhooks(id) ON DELETE CASCADE,
	event TEXT NOT NULL,
	delivery_uid TEXT NOT NULL,
	attempt INTEGER NOT NULL DEFAULT 1,
	status_code INTEGER NOT NULL DEFAULT 0,
	success BOOLEAN NOT NULL DEFAULT FALSE,
	error TEXT NOT NULL DEFAULT '',
	request_body TEXT NOT NULL DEFAULT '',
	response_body TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	redelivery_of_id INTEGER,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS webhook_delivery_jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	webhook_id INTEGER NOT NULL REFERENCES repo_webhooks(id) ON DELETE CASCADE,
	event TEXT NOT NULL,
	delivery_uid TEXT NOT NULL,
	request_body TEXT NOT NULL DEFAULT '',
	redelivery_of_id INTEGER,
	status TEXT NOT NULL DEFAULT 'queued',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	started_at DATETIME,
	completed_at DATETIME
);

CREATE TABLE IF NOT EXISTS interest_signups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	company TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_entitlements (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	feature TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	external_customer_id TEXT NOT NULL DEFAULT '',
	active BOOLEAN NOT NULL DEFAULT FALSE,
	expires_at DATETIME,
	metadata_json TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(user_id, feature)
);

CREATE TABLE IF NOT EXISTS hash_mapping (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	git_hash TEXT NOT NULL,
	got_hash TEXT NOT NULL,
	object_type TEXT NOT NULL,
	PRIMARY KEY (repo_id, git_hash)
);

CREATE TABLE IF NOT EXISTS commit_metadata (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	generation INTEGER NOT NULL,
	parent_count INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE IF NOT EXISTS merge_base_cache (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	left_hash TEXT NOT NULL,
	right_hash TEXT NOT NULL,
	base_hash TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, left_hash, right_hash)
);

CREATE TABLE IF NOT EXISTS indexing_jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	job_type TEXT NOT NULL DEFAULT 'commit_index',
	status TEXT NOT NULL DEFAULT 'queued',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	started_at DATETIME,
	completed_at DATETIME,
	UNIQUE (repo_id, commit_hash, job_type)
);

CREATE TABLE IF NOT EXISTS commit_indexes (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	index_hash TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE IF NOT EXISTS git_tree_entry_modes (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	got_tree_hash TEXT NOT NULL,
	entry_name TEXT NOT NULL,
	mode TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, got_tree_hash, entry_name)
);

CREATE TABLE IF NOT EXISTS entity_identities (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	stable_id TEXT NOT NULL,
	name TEXT NOT NULL,
	decl_kind TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	first_seen_commit TEXT NOT NULL,
	last_seen_commit TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, stable_id)
);

CREATE TABLE IF NOT EXISTS entity_versions (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	stable_id TEXT NOT NULL,
	commit_hash TEXT NOT NULL,
	path TEXT NOT NULL,
	entity_hash TEXT NOT NULL,
	body_hash TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	decl_kind TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, commit_hash, path, entity_hash),
	FOREIGN KEY (repo_id, stable_id) REFERENCES entity_identities(repo_id, stable_id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS entity_index_commits (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	symbol_count INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE IF NOT EXISTS entity_index (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	file_path TEXT NOT NULL,
	symbol_key TEXT NOT NULL,
	stable_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	signature TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	language TEXT NOT NULL DEFAULT '',
	doc_comment TEXT NOT NULL DEFAULT '',
	start_line INTEGER NOT NULL DEFAULT 0,
	end_line INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE (repo_id, commit_hash, symbol_key)
);

CREATE VIRTUAL TABLE IF NOT EXISTS entity_index_fts USING fts5(
	name,
	signature,
	doc_comment,
	content='entity_index',
	content_rowid='id',
	tokenize='unicode61'
);

CREATE TRIGGER IF NOT EXISTS entity_index_ai AFTER INSERT ON entity_index BEGIN
	INSERT INTO entity_index_fts(rowid, name, signature, doc_comment)
	VALUES (new.id, new.name, new.signature, new.doc_comment);
END;

CREATE TRIGGER IF NOT EXISTS entity_index_ad AFTER DELETE ON entity_index BEGIN
	INSERT INTO entity_index_fts(entity_index_fts, rowid, name, signature, doc_comment)
	VALUES ('delete', old.id, old.name, old.signature, old.doc_comment);
END;

CREATE TRIGGER IF NOT EXISTS entity_index_au AFTER UPDATE ON entity_index BEGIN
	INSERT INTO entity_index_fts(entity_index_fts, rowid, name, signature, doc_comment)
	VALUES ('delete', old.id, old.name, old.signature, old.doc_comment);
	INSERT INTO entity_index_fts(rowid, name, signature, doc_comment)
	VALUES (new.id, new.name, new.signature, new.doc_comment);
END;

CREATE TABLE IF NOT EXISTS xref_definitions (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	entity_id TEXT NOT NULL,
	file TEXT NOT NULL,
	package_name TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	name TEXT NOT NULL,
	signature TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	start_line INTEGER NOT NULL DEFAULT 0,
	end_line INTEGER NOT NULL DEFAULT 0,
	callable BOOLEAN NOT NULL DEFAULT FALSE,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, commit_hash, entity_id)
);

CREATE TABLE IF NOT EXISTS xref_edges (
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	source_entity_id TEXT NOT NULL,
	target_entity_id TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'call',
	source_file TEXT NOT NULL DEFAULT '',
	source_line INTEGER NOT NULL DEFAULT 0,
	resolution TEXT NOT NULL DEFAULT '',
	count INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (repo_id, commit_hash, source_entity_id, target_entity_id, kind)
);

CREATE INDEX IF NOT EXISTS idx_hash_mapping_git ON hash_mapping(repo_id, git_hash);
CREATE INDEX IF NOT EXISTS idx_hash_mapping_got ON hash_mapping(repo_id, got_hash);
CREATE INDEX IF NOT EXISTS idx_commit_metadata_repo_generation ON commit_metadata(repo_id, generation DESC);
CREATE INDEX IF NOT EXISTS idx_merge_base_cache_repo ON merge_base_cache(repo_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_magic_link_tokens_hash ON magic_link_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_magic_link_tokens_user ON magic_link_tokens(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ssh_auth_challenges_user ON ssh_auth_challenges(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webauthn_credentials_user ON webauthn_credentials(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webauthn_sessions_user_flow ON webauthn_sessions(user_id, flow, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_sessions_user_active ON user_sessions(user_id, revoked_at, expires_at);
CREATE INDEX IF NOT EXISTS idx_user_sessions_expires ON user_sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_indexing_jobs_claim ON indexing_jobs(status, next_attempt_at, id);
CREATE INDEX IF NOT EXISTS idx_indexing_jobs_repo_commit ON indexing_jobs(repo_id, commit_hash, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_commit_indexes_repo ON commit_indexes(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tree_modes_repo_tree ON git_tree_entry_modes(repo_id, got_tree_hash);
CREATE INDEX IF NOT EXISTS idx_entity_versions_repo_commit ON entity_versions(repo_id, commit_hash);
CREATE INDEX IF NOT EXISTS idx_entity_versions_repo_stable ON entity_versions(repo_id, stable_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_entity_versions_repo_bodyhash ON entity_versions(repo_id, body_hash);
CREATE INDEX IF NOT EXISTS idx_entity_index_commits_repo ON entity_index_commits(repo_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_entity_index_repo_commit ON entity_index(repo_id, commit_hash, file_path, start_line);
CREATE INDEX IF NOT EXISTS idx_entity_index_repo_kind ON entity_index(repo_id, commit_hash, kind);
CREATE INDEX IF NOT EXISTS idx_entity_index_repo_name ON entity_index(repo_id, commit_hash, name);
CREATE INDEX IF NOT EXISTS idx_xref_definitions_repo_commit_name ON xref_definitions(repo_id, commit_hash, name);
CREATE INDEX IF NOT EXISTS idx_xref_edges_repo_commit_source ON xref_edges(repo_id, commit_hash, source_entity_id, kind);
CREATE INDEX IF NOT EXISTS idx_xref_edges_repo_commit_target ON xref_edges(repo_id, commit_hash, target_entity_id, kind);
CREATE INDEX IF NOT EXISTS idx_branch_protection_repo_branch ON branch_protection_rules(repo_id, branch);
CREATE INDEX IF NOT EXISTS idx_pr_check_runs_pr ON pr_check_runs(pr_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_repo_slug ON repo_workflows(repo_id, slug);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_repo_created ON repo_workflows(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_repo_created ON workflow_runs(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_repo_workflow ON workflow_runs(repo_id, workflow_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_sync_key ON workflow_runs(sync_key);
CREATE INDEX IF NOT EXISTS idx_repo_runner_tokens_repo_active ON repo_runner_tokens(repo_id, revoked_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_repo_runner_tokens_hash ON repo_runner_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_agent_tokens_user_active ON agent_tokens(user_id, revoked_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_tokens_hash ON agent_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_agent_tokens_repo ON agent_tokens(repo_id);
CREATE INDEX IF NOT EXISTS idx_ssh_keys_user ON ssh_keys(user_id);
CREATE INDEX IF NOT EXISTS idx_repositories_owner_user ON repositories(owner_user_id);
CREATE INDEX IF NOT EXISTS idx_repositories_owner_org ON repositories(owner_org_id);
CREATE INDEX IF NOT EXISTS idx_repo_path_redirects_repo ON repo_path_redirects(repo_id);
CREATE INDEX IF NOT EXISTS idx_pull_requests_repo_number ON pull_requests(repo_id, number DESC);
CREATE INDEX IF NOT EXISTS idx_pull_requests_author ON pull_requests(author_id);
CREATE INDEX IF NOT EXISTS idx_pr_comments_pr ON pr_comments(pr_id, created_at);
CREATE INDEX IF NOT EXISTS idx_pr_comments_parent ON pr_comments(parent_comment_id);
CREATE INDEX IF NOT EXISTS idx_pr_reviews_pr ON pr_reviews(pr_id, created_at);
CREATE INDEX IF NOT EXISTS idx_issues_repo_number ON issues(repo_id, number DESC);
CREATE INDEX IF NOT EXISTS idx_issues_author ON issues(author_id);
CREATE INDEX IF NOT EXISTS idx_issue_comments_issue ON issue_comments(issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_issue_labels_issue ON issue_labels(issue_id, name);
CREATE INDEX IF NOT EXISTS idx_issue_assignees_issue ON issue_assignees(issue_id, user_id);
CREATE INDEX IF NOT EXISTS idx_notifications_user_created ON notifications(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_user_unread ON notifications(user_id, read_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_repo_webhooks_repo ON repo_webhooks(repo_id);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_webhook_time ON webhook_deliveries(webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_claim ON webhook_delivery_jobs(status, next_attempt_at, id);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_webhook ON webhook_delivery_jobs(webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_interest_signups_created ON interest_signups(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_entitlements_user_feature ON user_entitlements(user_id, feature);
CREATE INDEX IF NOT EXISTS idx_user_entitlements_feature_active ON user_entitlements(feature, active, expires_at);
CREATE INDEX IF NOT EXISTS idx_repo_stars_repo ON repo_stars(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_repo_stars_user ON repo_stars(user_id, created_at DESC);
`

// isSQLiteBusyErr checks whether the error indicates a SQLite busy/locked condition.
func isSQLiteBusyErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "SQLITE_BUSY") || strings.Contains(s, "database is locked")
}

// isSQLiteDuplicateColumnErr checks whether the error indicates a duplicate column in ALTER TABLE.
func isSQLiteDuplicateColumnErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "duplicate column name")
}

// Compile-time interface check
var _ DB = (*SQLiteDB)(nil)
