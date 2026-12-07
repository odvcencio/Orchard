package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type PostgresDB struct {
	db *sql.DB
}

type sqlExecContexter interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

const defaultTenantID = "default"

// PoolConfig holds optional connection-pool tuning parameters for PostgreSQL.
// Zero values fall back to sensible defaults.
type PoolConfig struct {
	MaxConns        int
	MinConns        int
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
}

func OpenPostgres(dsn string, pool PoolConfig) (*PostgresDB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	maxConns := pool.MaxConns
	if maxConns <= 0 {
		maxConns = 25
	}
	minConns := pool.MinConns
	// MinConns maps to SetMaxIdleConns (database/sql does not have a
	// minimum-connections concept; min idle is the closest equivalent).
	if minConns <= 0 {
		minConns = 5
	}
	maxLifetime := pool.MaxConnLifetime
	if maxLifetime <= 0 {
		maxLifetime = 30 * time.Minute
	}

	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(minConns)
	db.SetConnMaxLifetime(maxLifetime)
	if pool.MaxConnIdleTime > 0 {
		db.SetConnMaxIdleTime(pool.MaxConnIdleTime)
	}

	return &PostgresDB{db: db}, nil
}

func (p *PostgresDB) Close() error { return p.db.Close() }

func (p *PostgresDB) Ping(ctx context.Context) error {
	return p.db.PingContext(ctx)
}

func (p *PostgresDB) beginTx(ctx context.Context) (*sql.Tx, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if err := setPostgresTenantContext(ctx, tx); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func setPostgresTenantContext(ctx context.Context, execer sqlExecContexter) error {
	tenantID, ok := TenantIDFromContext(ctx)
	if !ok {
		return nil
	}
	if _, err := execer.ExecContext(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID); err != nil {
		return fmt.Errorf("set postgres tenant context: %w", err)
	}
	if _, err := execer.ExecContext(ctx, `SELECT set_config('app.tenant_rls_enabled', 'on', true)`); err != nil {
		return fmt.Errorf("set postgres tenant context: %w", err)
	}
	return nil
}

func (p *PostgresDB) Migrate(ctx context.Context) error {
	return runMigrations(ctx, p.db, "postgres", []versionedMigration{
		{
			Version: 1,
			Name:    "baseline_schema",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, pgSchema)
				return err
			},
		},
		{
			Version: 2,
			Name:    "tenancy_schema",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateTenancySchema(ctx, tx)
			},
		},
		{
			Version: 3,
			Name:    "legacy_schema_backfills",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateLegacySchema(ctx, tx)
			},
		},
		{
			Version: 4,
			Name:    "user_sessions",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateUserSessionsSchema(ctx, tx)
			},
		},
		{
			Version: 5,
			Name:    "webhook_delivery_jobs",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateWebhookDeliveryJobsSchema(ctx, tx)
			},
		},
		{
			Version: 6,
			Name:    "review_dismissal",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateReviewDismissalSchema(ctx, tx)
			},
		},
		{
			Version: 7,
			Name:    "collaborator_permissions",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateCollaboratorPermissionsSchema(ctx, tx)
			},
		},
		{
			Version: 8,
			Name:    "email_verification",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `
						ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT FALSE;
						ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified_at TIMESTAMPTZ;
					`)
				return err
			},
		},
		{
			Version: 9,
			Name:    "comment_threading",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `
						ALTER TABLE pr_comments ADD COLUMN IF NOT EXISTS parent_comment_id BIGINT REFERENCES pr_comments(id) ON DELETE SET NULL;
						CREATE INDEX IF NOT EXISTS idx_pr_comments_parent ON pr_comments(parent_comment_id);
					`)
				return err
			},
		},
		{
			Version: 10,
			Name:    "branch_protection_check_runs_tenancy",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `
						ALTER TABLE branch_protection_rules ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default');
						ALTER TABLE pr_check_runs ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default');
						CREATE INDEX IF NOT EXISTS idx_branch_protection_rules_tenant ON branch_protection_rules(tenant_id, repo_id, branch);
						CREATE INDEX IF NOT EXISTS idx_pr_check_runs_tenant ON pr_check_runs(tenant_id, pr_id);
					`)
				return err
			},
		},
		{
			Version: 11,
			Name:    "release_assets",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateReleaseAssetsSchema(ctx, tx)
			},
		},
		{
			Version: 12,
			Name:    "repair_legacy_tenancy_columns",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return repairLegacyTenancyColumns(ctx, tx)
			},
		},
		{
			Version: 13,
			Name:    "issue_metadata",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateIssueMetadataSchema(ctx, tx)
			},
		},
		{
			Version: 14,
			Name:    "org_teams",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateOrgTeamsSchema(ctx, tx)
			},
		},
		{
			Version: 15,
			Name:    "repo_workflows",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateWorkflowSchema(ctx, tx)
			},
		},
		{
			Version: 16,
			Name:    "workflow_run_artifacts",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateWorkflowRunArtifactsSchema(ctx, tx)
			},
		},
		{
			Version: 17,
			Name:    "repository_merge_policy",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateRepositoryMergePolicySchema(ctx, tx)
			},
		},
		{
			Version: 18,
			Name:    "protected_tag_rules",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateProtectedTagRulesSchema(ctx, tx)
			},
		},
		{
			Version: 19,
			Name:    "repository_archive_and_identity",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateRepositoryArchiveAndIdentitySchema(ctx, tx)
			},
		},
		{
			Version: 20,
			Name:    "repository_transfer_redirects",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateRepositoryTransferRedirectsSchema(ctx, tx)
			},
		},
		{
			Version: 21,
			Name:    "oauth_identities",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateOAuthIdentitiesSchema(ctx, tx)
			},
		},
		{
			Version: 22,
			Name:    "repo_push_mirrors",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migratePushMirrorsSchema(ctx, tx)
			},
		},
		{
			Version: 23,
			Name:    "hash_mapping_allow_multi_git_per_got",
			Apply: func(ctx context.Context, tx *sql.Tx) error {
				return p.migrateHashMappingAllowMultiGitPerGot(ctx, tx)
			},
		},
	},
	)
}

func (p *PostgresDB) migrateHashMappingAllowMultiGitPerGot(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
ALTER TABLE hash_mapping DROP CONSTRAINT IF EXISTS hash_mapping_repo_id_got_hash_key;
CREATE INDEX IF NOT EXISTS idx_hash_mapping_got ON hash_mapping(repo_id, got_hash);
`)
	return err
}

func (p *PostgresDB) migrateLegacySchema(ctx context.Context, execer sqlExecContexter) error {
	statements := []string{
		`ALTER TABLE repositories ADD COLUMN IF NOT EXISTS parent_repo_id BIGINT REFERENCES repositories(id) ON DELETE SET NULL`,
		`ALTER TABLE pull_requests ADD COLUMN IF NOT EXISTS is_draft BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE pr_comments ADD COLUMN IF NOT EXISTS entity_stable_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE branch_protection_rules ADD COLUMN IF NOT EXISTS require_entity_owner_approval BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE branch_protection_rules ADD COLUMN IF NOT EXISTS require_lint_pass BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE branch_protection_rules ADD COLUMN IF NOT EXISTS require_no_new_dead_code BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE branch_protection_rules ADD COLUMN IF NOT EXISTS require_signed_commits BOOLEAN NOT NULL DEFAULT FALSE`,
	}
	for _, stmt := range statements {
		if _, err := execer.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (p *PostgresDB) migrateUserSessionsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS user_sessions (
	id TEXT PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at TIMESTAMPTZ NOT NULL,
	last_used_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_user_sessions_user_active ON user_sessions(user_id, revoked_at, expires_at);
CREATE INDEX IF NOT EXISTS idx_user_sessions_expires ON user_sessions(expires_at);
	`)
	return err
}

func (p *PostgresDB) migrateWebhookDeliveryJobsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS webhook_delivery_jobs (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	webhook_id BIGINT NOT NULL REFERENCES repo_webhooks(id) ON DELETE CASCADE,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	event TEXT NOT NULL,
	delivery_uid TEXT NOT NULL,
	request_body TEXT NOT NULL DEFAULT '',
	redelivery_of_id BIGINT,
	status TEXT NOT NULL DEFAULT 'queued',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	started_at TIMESTAMPTZ,
	completed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_claim ON webhook_delivery_jobs(status, next_attempt_at, id);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_webhook ON webhook_delivery_jobs(webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_tenant_webhook ON webhook_delivery_jobs(tenant_id, webhook_id, created_at DESC);
`)
	return err
}

func (p *PostgresDB) migrateReviewDismissalSchema(ctx context.Context, execer sqlExecContexter) error {
	statements := []string{
		`ALTER TABLE pr_reviews ADD COLUMN IF NOT EXISTS dismissed_at TIMESTAMPTZ`,
		`ALTER TABLE pr_reviews ADD COLUMN IF NOT EXISTS dismissed_by_user_id BIGINT REFERENCES users(id)`,
		`ALTER TABLE pr_reviews ADD COLUMN IF NOT EXISTS dismissal_reason TEXT NOT NULL DEFAULT ''`,
	}
	for _, stmt := range statements {
		if _, err := execer.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (p *PostgresDB) migrateCollaboratorPermissionsSchema(ctx context.Context, execer sqlExecContexter) error {
	statements := []string{
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS can_push BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS can_merge BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE`,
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
		if _, err := execer.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (p *PostgresDB) migrateTenancySchema(ctx context.Context, execer sqlExecContexter) error {
	statements := []string{
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE orgs ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE org_members ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE repositories ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE repo_stars ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE pull_requests ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE pr_comments ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE pr_reviews ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE issues ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE issue_comments ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE repo_webhooks ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE repo_runner_tokens ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE interest_signups ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE user_entitlements ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`CREATE INDEX IF NOT EXISTS idx_users_tenant_username ON users(tenant_id, username)`,
		`CREATE INDEX IF NOT EXISTS idx_users_tenant_email ON users(tenant_id, email)`,
		`CREATE INDEX IF NOT EXISTS idx_orgs_tenant_name ON orgs(tenant_id, name)`,
		`CREATE INDEX IF NOT EXISTS idx_org_members_tenant_user_org ON org_members(tenant_id, user_id, org_id)`,
		`CREATE INDEX IF NOT EXISTS idx_org_members_tenant_org_user ON org_members(tenant_id, org_id, user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_repositories_tenant_owner_name ON repositories(tenant_id, owner_user_id, owner_org_id, name)`,
		`CREATE INDEX IF NOT EXISTS idx_collaborators_tenant_repo_user ON collaborators(tenant_id, repo_id, user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_stars_tenant_repo ON repo_stars(tenant_id, repo_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_stars_tenant_user ON repo_stars(tenant_id, user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_pull_requests_tenant_repo_number ON pull_requests(tenant_id, repo_id, number DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_pr_comments_tenant_pr_created ON pr_comments(tenant_id, pr_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_pr_reviews_tenant_pr_created ON pr_reviews(tenant_id, pr_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_issues_tenant_repo_number ON issues(tenant_id, repo_id, number DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_issue_comments_tenant_issue_created ON issue_comments(tenant_id, issue_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_tenant_user_created ON notifications(tenant_id, user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_tenant_user_unread ON notifications(tenant_id, user_id, read_at, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_webhooks_tenant_repo ON repo_webhooks(tenant_id, repo_id, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_tenant_repo_webhook_time ON webhook_deliveries(tenant_id, repo_id, webhook_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_runner_tokens_tenant_repo_active ON repo_runner_tokens(tenant_id, repo_id, revoked_at, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_runner_tokens_tenant_hash ON repo_runner_tokens(tenant_id, token_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_tokens_tenant_user_active ON agent_tokens(tenant_id, user_id, revoked_at, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_tokens_tenant_hash ON agent_tokens(tenant_id, token_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_interest_signups_tenant_created ON interest_signups(tenant_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_user_entitlements_tenant_user_feature ON user_entitlements(tenant_id, user_id, feature)`,
		`CREATE INDEX IF NOT EXISTS idx_user_entitlements_tenant_feature_active ON user_entitlements(tenant_id, feature, active, expires_at)`,
	}
	for _, stmt := range statements {
		if _, err := execer.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := execer.ExecContext(ctx, pgTenancyRLS)
	return err
}

func repairLegacyTenancyColumns(ctx context.Context, execer sqlExecContexter) error {
	statements := []string{
		`ALTER TABLE org_members ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE collaborators ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE repo_stars ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`ALTER TABLE notifications ADD COLUMN IF NOT EXISTS tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')`,
		`CREATE INDEX IF NOT EXISTS idx_org_members_tenant_user_org ON org_members(tenant_id, user_id, org_id)`,
		`CREATE INDEX IF NOT EXISTS idx_org_members_tenant_org_user ON org_members(tenant_id, org_id, user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_collaborators_tenant_repo_user ON collaborators(tenant_id, repo_id, user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_stars_tenant_repo ON repo_stars(tenant_id, repo_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_repo_stars_tenant_user ON repo_stars(tenant_id, user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_tenant_user_created ON notifications(tenant_id, user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_tenant_user_unread ON notifications(tenant_id, user_id, read_at, created_at DESC)`,
	}
	for _, stmt := range statements {
		if _, err := execer.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := execer.ExecContext(ctx, pgTenancyRLS)
	return err
}

func (p *PostgresDB) migrateReleaseAssetsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS release_assets (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	tag_name TEXT NOT NULL,
	name TEXT NOT NULL,
	content_type TEXT NOT NULL DEFAULT 'application/octet-stream',
	size_bytes BIGINT NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	storage_path TEXT NOT NULL,
	created_by_user_id BIGINT NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);
CREATE INDEX IF NOT EXISTS idx_release_assets_repo_tag_created ON release_assets(repo_id, tag_name, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_release_assets_repo_id ON release_assets(repo_id, id);
CREATE INDEX IF NOT EXISTS idx_release_assets_tenant_repo_tag_created ON release_assets(tenant_id, repo_id, tag_name, created_at DESC);
ALTER TABLE release_assets ENABLE ROW LEVEL SECURITY;
ALTER TABLE release_assets FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'release_assets'
			AND policyname = 'release_assets_tenant_rls'
	) THEN
		CREATE POLICY release_assets_tenant_rls ON release_assets
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
`)
	return err
}

func (p *PostgresDB) migrateIssueMetadataSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS issue_labels (
	issue_id BIGINT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	color TEXT NOT NULL,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (issue_id, name)
);
CREATE TABLE IF NOT EXISTS issue_assignees (
	issue_id BIGINT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (issue_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_issue_labels_tenant_issue ON issue_labels(tenant_id, issue_id, name);
CREATE INDEX IF NOT EXISTS idx_issue_assignees_tenant_issue ON issue_assignees(tenant_id, issue_id, user_id);
ALTER TABLE issue_labels ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_labels FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'issue_labels'
			AND policyname = 'issue_labels_tenant_rls'
	) THEN
		CREATE POLICY issue_labels_tenant_rls ON issue_labels
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
ALTER TABLE issue_assignees ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_assignees FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'issue_assignees'
			AND policyname = 'issue_assignees_tenant_rls'
	) THEN
		CREATE POLICY issue_assignees_tenant_rls ON issue_assignees
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
	`)
	return err
}

func (p *PostgresDB) migrateOrgTeamsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS org_teams (
	id BIGSERIAL PRIMARY KEY,
	org_id BIGINT NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
	slug TEXT NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE (org_id, slug)
);
CREATE TABLE IF NOT EXISTS org_team_members (
	team_id BIGINT NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (team_id, user_id)
);
CREATE TABLE IF NOT EXISTS repo_team_access (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	team_id BIGINT NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'read',
	can_push BOOLEAN NOT NULL DEFAULT FALSE,
	can_merge BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (repo_id, team_id)
);
CREATE INDEX IF NOT EXISTS idx_org_teams_tenant_org_slug ON org_teams(tenant_id, org_id, slug);
CREATE INDEX IF NOT EXISTS idx_org_team_members_tenant_team_user ON org_team_members(tenant_id, team_id, user_id);
CREATE INDEX IF NOT EXISTS idx_org_team_members_tenant_user_team ON org_team_members(tenant_id, user_id, team_id);
CREATE INDEX IF NOT EXISTS idx_repo_team_access_tenant_repo_team ON repo_team_access(tenant_id, repo_id, team_id);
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
ALTER TABLE org_teams ENABLE ROW LEVEL SECURITY;
ALTER TABLE org_teams FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'org_teams'
			AND policyname = 'org_teams_tenant_rls'
	) THEN
		CREATE POLICY org_teams_tenant_rls ON org_teams
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
ALTER TABLE org_team_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE org_team_members FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'org_team_members'
			AND policyname = 'org_team_members_tenant_rls'
	) THEN
		CREATE POLICY org_team_members_tenant_rls ON org_team_members
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
ALTER TABLE repo_team_access ENABLE ROW LEVEL SECURITY;
ALTER TABLE repo_team_access FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repo_team_access'
			AND policyname = 'repo_team_access_tenant_rls'
	) THEN
		CREATE POLICY repo_team_access_tenant_rls ON repo_team_access
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
	`)
	return err
}

func (p *PostgresDB) migrateWorkflowSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS repo_workflows (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	slug TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_manual_dispatch BOOLEAN NOT NULL DEFAULT TRUE,
	default_ref TEXT NOT NULL DEFAULT '',
	created_by_user_id BIGINT NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE (repo_id, slug)
);
CREATE TABLE IF NOT EXISTS workflow_runs (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	workflow_id BIGINT REFERENCES repo_workflows(id) ON DELETE SET NULL,
	workflow_name TEXT NOT NULL,
	sync_key TEXT NOT NULL UNIQUE,
	trigger TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	conclusion TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL DEFAULT '',
	head_commit TEXT NOT NULL DEFAULT '',
	details_url TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	pr_id BIGINT REFERENCES pull_requests(id) ON DELETE CASCADE,
	requested_by_user_id BIGINT REFERENCES users(id),
	run_number INTEGER NOT NULL DEFAULT 1,
	attempt INTEGER NOT NULL DEFAULT 1,
	started_at TIMESTAMPTZ,
	completed_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_tenant_repo_slug ON repo_workflows(tenant_id, repo_id, slug);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_tenant_repo_created ON repo_workflows(tenant_id, repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_repo_created ON workflow_runs(tenant_id, repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_repo_workflow ON workflow_runs(tenant_id, repo_id, workflow_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_sync_key ON workflow_runs(sync_key);
ALTER TABLE repo_workflows ENABLE ROW LEVEL SECURITY;
ALTER TABLE repo_workflows FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repo_workflows'
			AND policyname = 'repo_workflows_tenant_rls'
	) THEN
		CREATE POLICY repo_workflows_tenant_rls ON repo_workflows
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
ALTER TABLE workflow_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE workflow_runs FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'workflow_runs'
			AND policyname = 'workflow_runs_tenant_rls'
	) THEN
		CREATE POLICY workflow_runs_tenant_rls ON workflow_runs
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
	`)
	return err
}

func (p *PostgresDB) migrateWorkflowRunArtifactsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
		ALTER TABLE workflow_runs ADD COLUMN IF NOT EXISTS log_text TEXT NOT NULL DEFAULT '';
		CREATE TABLE IF NOT EXISTS workflow_run_artifacts (
			id BIGSERIAL PRIMARY KEY,
			repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
			run_id BIGINT NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			content_type TEXT NOT NULL DEFAULT '',
			size_bytes BIGINT NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			storage_path TEXT NOT NULL,
			created_by_user_id BIGINT NOT NULL REFERENCES users(id),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
		);
		CREATE INDEX IF NOT EXISTS idx_workflow_run_artifacts_tenant_repo_run_created ON workflow_run_artifacts(tenant_id, repo_id, run_id, created_at DESC);
		ALTER TABLE workflow_run_artifacts ENABLE ROW LEVEL SECURITY;
		ALTER TABLE workflow_run_artifacts FORCE ROW LEVEL SECURITY;
	`)
	if err != nil {
		return err
	}
	_, err = execer.ExecContext(ctx, `
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'workflow_run_artifacts'
			AND policyname = 'workflow_run_artifacts_tenant_rls'
	) THEN
		CREATE POLICY workflow_run_artifacts_tenant_rls ON workflow_run_artifacts
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
	`)
	return err
}

func (p *PostgresDB) migrateRepositoryMergePolicySchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
		ALTER TABLE repositories ADD COLUMN IF NOT EXISTS allowed_merge_methods TEXT NOT NULL DEFAULT 'structural,squash,rebase';
		ALTER TABLE repositories ADD COLUMN IF NOT EXISTS delete_source_branch_on_merge BOOLEAN NOT NULL DEFAULT TRUE;
	`)
	return err
}

func (p *PostgresDB) migrateProtectedTagRulesSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS protected_tag_rules (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	pattern TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_update BOOLEAN NOT NULL DEFAULT FALSE,
	allow_delete BOOLEAN NOT NULL DEFAULT FALSE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(repo_id, pattern)
);
CREATE INDEX IF NOT EXISTS idx_protected_tag_rules_tenant ON protected_tag_rules(tenant_id, repo_id, pattern);
ALTER TABLE protected_tag_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE protected_tag_rules FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'protected_tag_rules'
			AND policyname = 'protected_tag_rules_tenant_rls'
	) THEN
		CREATE POLICY protected_tag_rules_tenant_rls ON protected_tag_rules
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
	`)
	return err
}

func (p *PostgresDB) migrateRepositoryArchiveAndIdentitySchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
		ALTER TABLE repositories ADD COLUMN IF NOT EXISTS is_archived BOOLEAN NOT NULL DEFAULT FALSE;
		CREATE UNIQUE INDEX IF NOT EXISTS idx_repositories_owner_org_name_unique
			ON repositories(owner_org_id, name)
			WHERE owner_org_id IS NOT NULL;
	`)
	return err
}

func (p *PostgresDB) migrateRepositoryTransferRedirectsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS repo_path_redirects (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	owner_name TEXT NOT NULL,
	repo_name TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (owner_name, repo_name)
);
CREATE INDEX IF NOT EXISTS idx_repo_path_redirects_repo ON repo_path_redirects(repo_id);
ALTER TABLE repo_path_redirects ENABLE ROW LEVEL SECURITY;
ALTER TABLE repo_path_redirects FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repo_path_redirects'
			AND policyname = 'repo_path_redirects_tenant_rls'
	) THEN
		CREATE POLICY repo_path_redirects_tenant_rls ON repo_path_redirects
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
	`)
	return err
}

func (p *PostgresDB) migrateOAuthIdentitiesSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS oauth_identities (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	provider TEXT NOT NULL,
	provider_user_id TEXT NOT NULL,
	provider_username TEXT NOT NULL DEFAULT '',
	email TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (provider, provider_user_id),
	UNIQUE (user_id, provider)
);
CREATE INDEX IF NOT EXISTS idx_oauth_identities_user ON oauth_identities(user_id);
	`)
	return err
}

func (p *PostgresDB) migratePushMirrorsSchema(ctx context.Context, execer sqlExecContexter) error {
	_, err := execer.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS repo_push_mirrors (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	remote_url TEXT NOT NULL,
	auth_token TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	sync_on_push BOOLEAN NOT NULL DEFAULT TRUE,
	last_sync_at TIMESTAMPTZ,
	last_status TEXT NOT NULL DEFAULT 'pending',
	last_error TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (repo_id, remote_url)
);
CREATE INDEX IF NOT EXISTS idx_repo_push_mirrors_repo ON repo_push_mirrors(repo_id);
	`)
	return err
}

func tenantIDForContext(ctx context.Context) string {
	tenantID, ok := TenantIDFromContext(ctx)
	if !ok {
		return defaultTenantID
	}
	return tenantID
}

const pgSchema = `
CREATE TABLE IF NOT EXISTS users (
	id BIGSERIAL PRIMARY KEY,
	username TEXT NOT NULL UNIQUE,
	email TEXT NOT NULL UNIQUE,
	password_hash TEXT NOT NULL,
	is_admin BOOLEAN NOT NULL DEFAULT FALSE,
	email_verified BOOLEAN NOT NULL DEFAULT FALSE,
	email_verified_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS ssh_keys (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	fingerprint TEXT NOT NULL UNIQUE,
	public_key TEXT NOT NULL,
	key_type TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS magic_link_tokens (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at TIMESTAMPTZ NOT NULL,
	used_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS ssh_auth_challenges (
	id TEXT PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	fingerprint TEXT NOT NULL,
	challenge TEXT NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL,
	used_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS webauthn_credentials (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	credential_id TEXT NOT NULL UNIQUE,
	data_json TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	last_used_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS webauthn_sessions (
	id TEXT PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	flow TEXT NOT NULL,
	data_json TEXT NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL,
	used_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_sessions (
	id TEXT PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at TIMESTAMPTZ NOT NULL,
	last_used_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS orgs (
	id BIGSERIAL PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	display_name TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS org_members (
	org_id BIGINT NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'member',
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (org_id, user_id)
);

CREATE TABLE IF NOT EXISTS org_teams (
	id BIGSERIAL PRIMARY KEY,
	org_id BIGINT NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
	slug TEXT NOT NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE (org_id, slug)
);

CREATE TABLE IF NOT EXISTS org_team_members (
	team_id BIGINT NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (team_id, user_id)
);

CREATE TABLE IF NOT EXISTS repositories (
	id BIGSERIAL PRIMARY KEY,
	owner_user_id BIGINT REFERENCES users(id) ON DELETE CASCADE,
	owner_org_id BIGINT REFERENCES orgs(id) ON DELETE CASCADE,
	parent_repo_id BIGINT REFERENCES repositories(id) ON DELETE SET NULL,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	default_branch TEXT NOT NULL DEFAULT 'main',
	allowed_merge_methods TEXT NOT NULL DEFAULT 'structural,squash,rebase',
	delete_source_branch_on_merge BOOLEAN NOT NULL DEFAULT TRUE,
	is_private BOOLEAN NOT NULL DEFAULT FALSE,
	is_archived BOOLEAN NOT NULL DEFAULT FALSE,
	storage_path TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE(owner_user_id, name),
	UNIQUE(owner_org_id, name)
);

CREATE TABLE IF NOT EXISTS repo_path_redirects (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	owner_name TEXT NOT NULL,
	repo_name TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (owner_name, repo_name)
);

CREATE TABLE IF NOT EXISTS collaborators (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'read',
	can_push BOOLEAN NOT NULL DEFAULT FALSE,
	can_merge BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE IF NOT EXISTS repo_team_access (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	team_id BIGINT NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
	role TEXT NOT NULL DEFAULT 'read',
	can_push BOOLEAN NOT NULL DEFAULT FALSE,
	can_merge BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_issues BOOLEAN NOT NULL DEFAULT FALSE,
	can_manage_settings BOOLEAN NOT NULL DEFAULT FALSE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (repo_id, team_id)
);

CREATE TABLE IF NOT EXISTS repo_stars (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE IF NOT EXISTS pull_requests (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	number INTEGER NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'open',
	is_draft BOOLEAN NOT NULL DEFAULT FALSE,
	author_id BIGINT NOT NULL REFERENCES users(id),
	source_branch TEXT NOT NULL,
	target_branch TEXT NOT NULL,
	source_commit TEXT NOT NULL DEFAULT '',
	target_commit TEXT NOT NULL DEFAULT '',
	merge_commit TEXT NOT NULL DEFAULT '',
	merge_method TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	merged_at TIMESTAMPTZ,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(repo_id, number)
);

CREATE TABLE IF NOT EXISTS pr_comments (
	id BIGSERIAL PRIMARY KEY,
	pr_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
	author_id BIGINT NOT NULL REFERENCES users(id),
	body TEXT NOT NULL,
	file_path TEXT NOT NULL DEFAULT '',
	entity_key TEXT NOT NULL DEFAULT '',
	entity_stable_id TEXT NOT NULL DEFAULT '',
	line_number INTEGER,
	commit_hash TEXT NOT NULL DEFAULT '',
	parent_comment_id BIGINT REFERENCES pr_comments(id) ON DELETE SET NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS pr_reviews (
	id BIGSERIAL PRIMARY KEY,
	pr_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
	author_id BIGINT NOT NULL REFERENCES users(id),
	state TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	commit_hash TEXT NOT NULL DEFAULT '',
	dismissed_at TIMESTAMPTZ,
	dismissed_by_user_id BIGINT REFERENCES users(id),
	dismissal_reason TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS issues (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	number INTEGER NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'open',
	author_id BIGINT NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	closed_at TIMESTAMPTZ,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(repo_id, number)
);

CREATE TABLE IF NOT EXISTS issue_comments (
	id BIGSERIAL PRIMARY KEY,
	issue_id BIGINT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	author_id BIGINT NOT NULL REFERENCES users(id),
	body TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS issue_labels (
	issue_id BIGINT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	color TEXT NOT NULL,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (issue_id, name)
);

CREATE TABLE IF NOT EXISTS issue_assignees (
	issue_id BIGINT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	PRIMARY KEY (issue_id, user_id)
);

CREATE TABLE IF NOT EXISTS notifications (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	actor_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	type TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	resource_path TEXT NOT NULL DEFAULT '',
	repo_id BIGINT REFERENCES repositories(id) ON DELETE CASCADE,
	pr_id BIGINT REFERENCES pull_requests(id) ON DELETE CASCADE,
	issue_id BIGINT REFERENCES issues(id) ON DELETE CASCADE,
	read_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS branch_protection_rules (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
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
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(repo_id, branch)
);

CREATE TABLE IF NOT EXISTS protected_tag_rules (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	pattern TEXT NOT NULL,
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_update BOOLEAN NOT NULL DEFAULT FALSE,
	allow_delete BOOLEAN NOT NULL DEFAULT FALSE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(repo_id, pattern)
);

CREATE TABLE IF NOT EXISTS pr_check_runs (
	id BIGSERIAL PRIMARY KEY,
	pr_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	conclusion TEXT NOT NULL DEFAULT '',
	details_url TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	head_commit TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(pr_id, name)
);

CREATE TABLE IF NOT EXISTS repo_workflows (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	slug TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	allow_manual_dispatch BOOLEAN NOT NULL DEFAULT TRUE,
	default_ref TEXT NOT NULL DEFAULT '',
	created_by_user_id BIGINT NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE(repo_id, slug)
);

CREATE TABLE IF NOT EXISTS workflow_runs (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	workflow_id BIGINT REFERENCES repo_workflows(id) ON DELETE SET NULL,
	workflow_name TEXT NOT NULL,
	sync_key TEXT NOT NULL UNIQUE,
	trigger TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	conclusion TEXT NOT NULL DEFAULT '',
	ref TEXT NOT NULL DEFAULT '',
	head_commit TEXT NOT NULL DEFAULT '',
	details_url TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	pr_id BIGINT REFERENCES pull_requests(id) ON DELETE CASCADE,
	requested_by_user_id BIGINT REFERENCES users(id),
	run_number INTEGER NOT NULL DEFAULT 1,
	attempt INTEGER NOT NULL DEFAULT 1,
	started_at TIMESTAMPTZ,
	completed_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS repo_runner_tokens (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	token_prefix TEXT NOT NULL,
	created_by_user_id BIGINT NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	last_used_at TIMESTAMPTZ,
	expires_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS agent_tokens (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	repo_id BIGINT REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	token_prefix TEXT NOT NULL,
	agent_type TEXT NOT NULL DEFAULT 'custom',
	scopes TEXT NOT NULL DEFAULT '*',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	last_used_at TIMESTAMPTZ,
	expires_at TIMESTAMPTZ,
	revoked_at TIMESTAMPTZ,
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS repo_webhooks (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	url TEXT NOT NULL,
	secret TEXT NOT NULL DEFAULT '',
	events_csv TEXT NOT NULL DEFAULT '*',
	active BOOLEAN NOT NULL DEFAULT TRUE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	webhook_id BIGINT NOT NULL REFERENCES repo_webhooks(id) ON DELETE CASCADE,
	event TEXT NOT NULL,
	delivery_uid TEXT NOT NULL,
	attempt INTEGER NOT NULL DEFAULT 1,
	status_code INTEGER NOT NULL DEFAULT 0,
	success BOOLEAN NOT NULL DEFAULT FALSE,
	error TEXT NOT NULL DEFAULT '',
	request_body TEXT NOT NULL DEFAULT '',
	response_body TEXT NOT NULL DEFAULT '',
	duration_ms BIGINT NOT NULL DEFAULT 0,
	redelivery_of_id BIGINT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS webhook_delivery_jobs (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	webhook_id BIGINT NOT NULL REFERENCES repo_webhooks(id) ON DELETE CASCADE,
	event TEXT NOT NULL,
	delivery_uid TEXT NOT NULL,
	request_body TEXT NOT NULL DEFAULT '',
	redelivery_of_id BIGINT,
	status TEXT NOT NULL DEFAULT 'queued',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	started_at TIMESTAMPTZ,
	completed_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS interest_signups (
	id BIGSERIAL PRIMARY KEY,
	email TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	company TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	source TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE IF NOT EXISTS user_entitlements (
	id BIGSERIAL PRIMARY KEY,
	user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	feature TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT '',
	external_customer_id TEXT NOT NULL DEFAULT '',
	active BOOLEAN NOT NULL DEFAULT FALSE,
	expires_at TIMESTAMPTZ,
	metadata_json TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
	UNIQUE (tenant_id, user_id, feature)
);

CREATE TABLE IF NOT EXISTS hash_mapping (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	git_hash TEXT NOT NULL,
	got_hash TEXT NOT NULL,
	object_type TEXT NOT NULL,
	PRIMARY KEY (repo_id, git_hash)
);

CREATE TABLE IF NOT EXISTS commit_metadata (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	generation BIGINT NOT NULL,
	parent_count INTEGER NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE IF NOT EXISTS merge_base_cache (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	left_hash TEXT NOT NULL,
	right_hash TEXT NOT NULL,
	base_hash TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, left_hash, right_hash)
);

CREATE TABLE IF NOT EXISTS indexing_jobs (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	job_type TEXT NOT NULL DEFAULT 'commit_index',
	status TEXT NOT NULL DEFAULT 'queued',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	max_attempts INTEGER NOT NULL DEFAULT 3,
	last_error TEXT NOT NULL DEFAULT '',
	next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	started_at TIMESTAMPTZ,
	completed_at TIMESTAMPTZ,
	UNIQUE (repo_id, commit_hash, job_type)
);

CREATE TABLE IF NOT EXISTS commit_indexes (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	index_hash TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE IF NOT EXISTS git_tree_entry_modes (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	got_tree_hash TEXT NOT NULL,
	entry_name TEXT NOT NULL,
	mode TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, got_tree_hash, entry_name)
);

CREATE TABLE IF NOT EXISTS entity_identities (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	stable_id TEXT NOT NULL,
	name TEXT NOT NULL,
	decl_kind TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	first_seen_commit TEXT NOT NULL,
	last_seen_commit TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, stable_id)
);

CREATE TABLE IF NOT EXISTS entity_versions (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	stable_id TEXT NOT NULL,
	commit_hash TEXT NOT NULL,
	path TEXT NOT NULL,
	entity_hash TEXT NOT NULL,
	body_hash TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	decl_kind TEXT NOT NULL DEFAULT '',
	receiver TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, commit_hash, path, entity_hash),
	FOREIGN KEY (repo_id, stable_id) REFERENCES entity_identities(repo_id, stable_id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS entity_index_commits (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	symbol_count INTEGER NOT NULL DEFAULT 0,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE IF NOT EXISTS entity_index (
	id BIGSERIAL PRIMARY KEY,
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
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
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (repo_id, commit_hash, symbol_key)
);

CREATE TABLE IF NOT EXISTS xref_definitions (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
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
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (repo_id, commit_hash, entity_id)
);

CREATE TABLE IF NOT EXISTS xref_edges (
	repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	commit_hash TEXT NOT NULL,
	source_entity_id TEXT NOT NULL,
	target_entity_id TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'call',
	source_file TEXT NOT NULL DEFAULT '',
	source_line INTEGER NOT NULL DEFAULT 0,
	resolution TEXT NOT NULL DEFAULT '',
	count INTEGER NOT NULL DEFAULT 1,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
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
CREATE INDEX IF NOT EXISTS idx_entity_index_search ON entity_index
	USING GIN (to_tsvector('simple', coalesce(name, '') || ' ' || coalesce(signature, '') || ' ' || coalesce(doc_comment, '')));
CREATE INDEX IF NOT EXISTS idx_xref_definitions_repo_commit_name ON xref_definitions(repo_id, commit_hash, name);
CREATE INDEX IF NOT EXISTS idx_xref_edges_repo_commit_source ON xref_edges(repo_id, commit_hash, source_entity_id, kind);
CREATE INDEX IF NOT EXISTS idx_xref_edges_repo_commit_target ON xref_edges(repo_id, commit_hash, target_entity_id, kind);
CREATE INDEX IF NOT EXISTS idx_branch_protection_repo_branch ON branch_protection_rules(repo_id, branch);
CREATE INDEX IF NOT EXISTS idx_branch_protection_rules_tenant ON branch_protection_rules(tenant_id, repo_id, branch);
CREATE INDEX IF NOT EXISTS idx_pr_check_runs_pr ON pr_check_runs(pr_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_pr_check_runs_tenant ON pr_check_runs(tenant_id, pr_id);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_tenant_repo_slug ON repo_workflows(tenant_id, repo_id, slug);
CREATE INDEX IF NOT EXISTS idx_repo_workflows_tenant_repo_created ON repo_workflows(tenant_id, repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_repo_created ON workflow_runs(tenant_id, repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_tenant_repo_workflow ON workflow_runs(tenant_id, repo_id, workflow_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_workflow_runs_sync_key ON workflow_runs(sync_key);
CREATE INDEX IF NOT EXISTS idx_repo_runner_tokens_repo_active ON repo_runner_tokens(repo_id, revoked_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_repo_runner_tokens_hash ON repo_runner_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_repo_path_redirects_repo ON repo_path_redirects(repo_id);
CREATE INDEX IF NOT EXISTS idx_agent_tokens_user_active ON agent_tokens(user_id, revoked_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_tokens_hash ON agent_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_pull_requests_tenant_repo_number ON pull_requests(tenant_id, repo_id, number DESC);
CREATE INDEX IF NOT EXISTS idx_pr_comments_tenant_pr_created ON pr_comments(tenant_id, pr_id, created_at);
CREATE INDEX IF NOT EXISTS idx_pr_comments_parent ON pr_comments(parent_comment_id);
CREATE INDEX IF NOT EXISTS idx_pr_reviews_tenant_pr_created ON pr_reviews(tenant_id, pr_id, created_at);
CREATE INDEX IF NOT EXISTS idx_issues_repo_number ON issues(repo_id, number DESC);
CREATE INDEX IF NOT EXISTS idx_issues_tenant_repo_number ON issues(tenant_id, repo_id, number DESC);
CREATE INDEX IF NOT EXISTS idx_issue_comments_issue ON issue_comments(issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_issue_comments_tenant_issue_created ON issue_comments(tenant_id, issue_id, created_at);
CREATE INDEX IF NOT EXISTS idx_notifications_user_created ON notifications(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_user_unread ON notifications(user_id, read_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_repo_webhooks_repo ON repo_webhooks(repo_id);
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_webhook_time ON webhook_deliveries(webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_claim ON webhook_delivery_jobs(status, next_attempt_at, id);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_webhook ON webhook_delivery_jobs(webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_webhook_delivery_jobs_tenant_webhook ON webhook_delivery_jobs(tenant_id, webhook_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_interest_signups_created ON interest_signups(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_entitlements_user_feature ON user_entitlements(user_id, feature);
CREATE INDEX IF NOT EXISTS idx_user_entitlements_feature_active ON user_entitlements(feature, active, expires_at);
CREATE INDEX IF NOT EXISTS idx_repo_stars_repo ON repo_stars(repo_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_repo_stars_user ON repo_stars(user_id, created_at DESC);
`

const pgTenancyRLS = `
CREATE OR REPLACE FUNCTION orchard_tenant_rls_match(row_tenant_id TEXT)
RETURNS BOOLEAN
LANGUAGE SQL
STABLE
AS $$
	SELECT
		current_setting('app.tenant_rls_enabled', true) <> 'on'
		OR row_tenant_id = COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
$$;

ALTER TABLE users ENABLE ROW LEVEL SECURITY;
ALTER TABLE users FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'users'
			AND policyname = 'users_tenant_rls'
	) THEN
		CREATE POLICY users_tenant_rls ON users
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE orgs ENABLE ROW LEVEL SECURITY;
ALTER TABLE orgs FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'orgs'
			AND policyname = 'orgs_tenant_rls'
	) THEN
		CREATE POLICY orgs_tenant_rls ON orgs
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE org_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE org_members FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'org_members'
			AND policyname = 'org_members_tenant_rls'
	) THEN
		CREATE POLICY org_members_tenant_rls ON org_members
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE repositories ENABLE ROW LEVEL SECURITY;
ALTER TABLE repositories FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repositories'
			AND policyname = 'repositories_tenant_rls'
	) THEN
		CREATE POLICY repositories_tenant_rls ON repositories
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE collaborators ENABLE ROW LEVEL SECURITY;
ALTER TABLE collaborators FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'collaborators'
			AND policyname = 'collaborators_tenant_rls'
	) THEN
		CREATE POLICY collaborators_tenant_rls ON collaborators
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE repo_stars ENABLE ROW LEVEL SECURITY;
ALTER TABLE repo_stars FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repo_stars'
			AND policyname = 'repo_stars_tenant_rls'
	) THEN
		CREATE POLICY repo_stars_tenant_rls ON repo_stars
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE pull_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE pull_requests FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'pull_requests'
			AND policyname = 'pull_requests_tenant_rls'
	) THEN
		CREATE POLICY pull_requests_tenant_rls ON pull_requests
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE pr_comments ENABLE ROW LEVEL SECURITY;
ALTER TABLE pr_comments FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'pr_comments'
			AND policyname = 'pr_comments_tenant_rls'
	) THEN
		CREATE POLICY pr_comments_tenant_rls ON pr_comments
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE pr_reviews ENABLE ROW LEVEL SECURITY;
ALTER TABLE pr_reviews FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'pr_reviews'
			AND policyname = 'pr_reviews_tenant_rls'
	) THEN
		CREATE POLICY pr_reviews_tenant_rls ON pr_reviews
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE issues ENABLE ROW LEVEL SECURITY;
ALTER TABLE issues FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'issues'
			AND policyname = 'issues_tenant_rls'
	) THEN
		CREATE POLICY issues_tenant_rls ON issues
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE issue_comments ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_comments FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'issue_comments'
			AND policyname = 'issue_comments_tenant_rls'
	) THEN
		CREATE POLICY issue_comments_tenant_rls ON issue_comments
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE issue_labels ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_labels FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'issue_labels'
			AND policyname = 'issue_labels_tenant_rls'
	) THEN
		CREATE POLICY issue_labels_tenant_rls ON issue_labels
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE issue_assignees ENABLE ROW LEVEL SECURITY;
ALTER TABLE issue_assignees FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'issue_assignees'
			AND policyname = 'issue_assignees_tenant_rls'
	) THEN
		CREATE POLICY issue_assignees_tenant_rls ON issue_assignees
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'notifications'
			AND policyname = 'notifications_tenant_rls'
	) THEN
		CREATE POLICY notifications_tenant_rls ON notifications
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE repo_webhooks ENABLE ROW LEVEL SECURITY;
ALTER TABLE repo_webhooks FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repo_webhooks'
			AND policyname = 'repo_webhooks_tenant_rls'
	) THEN
		CREATE POLICY repo_webhooks_tenant_rls ON repo_webhooks
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE webhook_deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE webhook_deliveries FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'webhook_deliveries'
			AND policyname = 'webhook_deliveries_tenant_rls'
	) THEN
		CREATE POLICY webhook_deliveries_tenant_rls ON webhook_deliveries
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE repo_runner_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE repo_runner_tokens FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'repo_runner_tokens'
			AND policyname = 'repo_runner_tokens_tenant_rls'
	) THEN
		CREATE POLICY repo_runner_tokens_tenant_rls ON repo_runner_tokens
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE agent_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE agent_tokens FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'agent_tokens'
			AND policyname = 'agent_tokens_tenant_rls'
	) THEN
		CREATE POLICY agent_tokens_tenant_rls ON agent_tokens
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE interest_signups ENABLE ROW LEVEL SECURITY;
ALTER TABLE interest_signups FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'interest_signups'
			AND policyname = 'interest_signups_tenant_rls'
	) THEN
		CREATE POLICY interest_signups_tenant_rls ON interest_signups
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE user_entitlements ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_entitlements FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'user_entitlements'
			AND policyname = 'user_entitlements_tenant_rls'
	) THEN
		CREATE POLICY user_entitlements_tenant_rls ON user_entitlements
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE branch_protection_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE branch_protection_rules FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'branch_protection_rules'
			AND policyname = 'branch_protection_rules_tenant_rls'
	) THEN
		CREATE POLICY branch_protection_rules_tenant_rls ON branch_protection_rules
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE protected_tag_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE protected_tag_rules FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'protected_tag_rules'
			AND policyname = 'protected_tag_rules_tenant_rls'
	) THEN
		CREATE POLICY protected_tag_rules_tenant_rls ON protected_tag_rules
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;

ALTER TABLE pr_check_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE pr_check_runs FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
	IF NOT EXISTS (
		SELECT 1 FROM pg_policies
		WHERE schemaname = current_schema()
			AND tablename = 'pr_check_runs'
			AND policyname = 'pr_check_runs_tenant_rls'
	) THEN
		CREATE POLICY pr_check_runs_tenant_rls ON pr_check_runs
		USING (orchard_tenant_rls_match(tenant_id))
		WITH CHECK (orchard_tenant_rls_match(tenant_id));
	END IF;
END $$;
`

// Compile-time interface check
var _ DB = (*PostgresDB)(nil)
