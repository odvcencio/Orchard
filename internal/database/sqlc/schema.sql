-- Orchard PostgreSQL schema (consolidated from postgres.go)
-- All columns are present in CREATE TABLE (no ALTER TABLE migrations needed).

CREATE TABLE users (
    id BIGSERIAL PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    email TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    is_admin BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE ssh_keys (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    fingerprint TEXT NOT NULL UNIQUE,
    public_key TEXT NOT NULL,
    key_type TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE magic_link_tokens (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE ssh_auth_challenges (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    challenge TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE webauthn_credentials (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential_id TEXT NOT NULL UNIQUE,
    data_json TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ
);

CREATE TABLE webauthn_sessions (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    flow TEXT NOT NULL,
    data_json TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE orgs (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL DEFAULT '',
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE org_members (
    org_id BIGINT NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'member',
    PRIMARY KEY (org_id, user_id)
);

CREATE TABLE org_teams (
    id BIGSERIAL PRIMARY KEY,
    org_id BIGINT NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
    UNIQUE (org_id, slug)
);

CREATE TABLE org_team_members (
    team_id BIGINT NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
    PRIMARY KEY (team_id, user_id)
);

CREATE TABLE repositories (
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
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
    UNIQUE(owner_user_id, name),
    UNIQUE(owner_org_id, name)
);

CREATE TABLE repo_path_redirects (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    owner_name TEXT NOT NULL,
    repo_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default'),
    PRIMARY KEY (owner_name, repo_name)
);

CREATE TABLE collaborators (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL DEFAULT 'read',
    PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE repo_team_access (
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

CREATE TABLE repo_stars (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo_id, user_id)
);

CREATE TABLE pull_requests (
    id BIGSERIAL PRIMARY KEY,
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    number INTEGER NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'open',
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

CREATE TABLE pr_comments (
    id BIGSERIAL PRIMARY KEY,
    pr_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    author_id BIGINT NOT NULL REFERENCES users(id),
    body TEXT NOT NULL,
    file_path TEXT NOT NULL DEFAULT '',
    entity_key TEXT NOT NULL DEFAULT '',
    entity_stable_id TEXT NOT NULL DEFAULT '',
    line_number INTEGER,
    commit_hash TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE pr_reviews (
    id BIGSERIAL PRIMARY KEY,
    pr_id BIGINT NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
    author_id BIGINT NOT NULL REFERENCES users(id),
    state TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    commit_hash TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE issues (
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

CREATE TABLE issue_comments (
    id BIGSERIAL PRIMARY KEY,
    issue_id BIGINT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    author_id BIGINT NOT NULL REFERENCES users(id),
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE notifications (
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
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE branch_protection_rules (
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
    UNIQUE(repo_id, branch)
);

CREATE TABLE pr_check_runs (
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
    UNIQUE(pr_id, name)
);

CREATE TABLE repo_workflows (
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

CREATE TABLE workflow_runs (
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

CREATE TABLE repo_runner_tokens (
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

CREATE TABLE agent_tokens (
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

CREATE TABLE repo_webhooks (
    id BIGSERIAL PRIMARY KEY,
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    url TEXT NOT NULL,
    secret TEXT NOT NULL DEFAULT '',
    events_csv TEXT NOT NULL DEFAULT '*',
    active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE webhook_deliveries (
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
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE interest_signups (
    id BIGSERIAL PRIMARY KEY,
    email TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    company TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id TEXT NOT NULL DEFAULT COALESCE(NULLIF(current_setting('app.tenant_id', true), ''), 'default')
);

CREATE TABLE user_entitlements (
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

CREATE TABLE hash_mapping (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    git_hash TEXT NOT NULL,
    got_hash TEXT NOT NULL,
    object_type TEXT NOT NULL,
    PRIMARY KEY (repo_id, git_hash),
    UNIQUE (repo_id, got_hash)
);

CREATE TABLE commit_metadata (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    commit_hash TEXT NOT NULL,
    generation BIGINT NOT NULL,
    parent_count INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE merge_base_cache (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    left_hash TEXT NOT NULL,
    right_hash TEXT NOT NULL,
    base_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo_id, left_hash, right_hash)
);

CREATE TABLE indexing_jobs (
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

CREATE TABLE commit_indexes (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    commit_hash TEXT NOT NULL,
    index_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE git_tree_entry_modes (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    got_tree_hash TEXT NOT NULL,
    entry_name TEXT NOT NULL,
    mode TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo_id, got_tree_hash, entry_name)
);

CREATE TABLE entity_identities (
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

CREATE TABLE entity_versions (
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

CREATE TABLE entity_index_commits (
    repo_id BIGINT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    commit_hash TEXT NOT NULL,
    symbol_count INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo_id, commit_hash)
);

CREATE TABLE entity_index (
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

CREATE TABLE xref_definitions (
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

CREATE TABLE xref_edges (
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

-- Indexes (mirrors SQLite indexes for query performance)
CREATE INDEX idx_ssh_keys_user ON ssh_keys(user_id);
CREATE INDEX idx_magic_link_tokens_hash ON magic_link_tokens(token_hash);
CREATE INDEX idx_magic_link_tokens_user ON magic_link_tokens(user_id, created_at DESC);
CREATE INDEX idx_ssh_auth_challenges_user ON ssh_auth_challenges(user_id, created_at DESC);
CREATE INDEX idx_webauthn_credentials_user ON webauthn_credentials(user_id, created_at DESC);
CREATE INDEX idx_webauthn_sessions_user_flow ON webauthn_sessions(user_id, flow, created_at DESC);
CREATE INDEX idx_repositories_owner_user ON repositories(owner_user_id);
CREATE INDEX idx_repositories_owner_org ON repositories(owner_org_id);
CREATE INDEX idx_repo_path_redirects_repo ON repo_path_redirects(repo_id);
CREATE INDEX idx_pull_requests_repo_number ON pull_requests(repo_id, number DESC);
CREATE INDEX idx_pull_requests_author ON pull_requests(author_id);
CREATE INDEX idx_pr_comments_pr ON pr_comments(pr_id, created_at);
CREATE INDEX idx_pr_reviews_pr ON pr_reviews(pr_id, created_at);
CREATE INDEX idx_issues_repo_number ON issues(repo_id, number DESC);
CREATE INDEX idx_issues_author ON issues(author_id);
CREATE INDEX idx_issue_comments_issue ON issue_comments(issue_id, created_at);
CREATE INDEX idx_notifications_user_created ON notifications(user_id, created_at DESC);
CREATE INDEX idx_notifications_user_unread ON notifications(user_id, read_at, created_at DESC);
CREATE INDEX idx_branch_protection_repo_branch ON branch_protection_rules(repo_id, branch);
CREATE INDEX idx_pr_check_runs_pr ON pr_check_runs(pr_id, updated_at);
CREATE INDEX idx_repo_workflows_tenant_repo_slug ON repo_workflows(tenant_id, repo_id, slug);
CREATE INDEX idx_repo_workflows_tenant_repo_created ON repo_workflows(tenant_id, repo_id, created_at DESC);
CREATE INDEX idx_workflow_runs_tenant_repo_created ON workflow_runs(tenant_id, repo_id, created_at DESC);
CREATE INDEX idx_workflow_runs_tenant_repo_workflow ON workflow_runs(tenant_id, repo_id, workflow_id, created_at DESC);
CREATE INDEX idx_workflow_runs_sync_key ON workflow_runs(sync_key);
CREATE INDEX idx_repo_runner_tokens_repo_active ON repo_runner_tokens(repo_id, revoked_at, created_at DESC);
CREATE INDEX idx_repo_runner_tokens_hash ON repo_runner_tokens(token_hash);
CREATE INDEX idx_agent_tokens_user_active ON agent_tokens(user_id, revoked_at, created_at DESC);
CREATE INDEX idx_agent_tokens_repo ON agent_tokens(repo_id);
CREATE INDEX idx_agent_tokens_hash ON agent_tokens(token_hash);
CREATE INDEX idx_repo_webhooks_repo ON repo_webhooks(repo_id);
CREATE INDEX idx_webhook_deliveries_webhook_time ON webhook_deliveries(webhook_id, created_at DESC);
CREATE INDEX idx_interest_signups_created ON interest_signups(created_at DESC);
CREATE INDEX idx_user_entitlements_user_feature ON user_entitlements(user_id, feature);
CREATE INDEX idx_user_entitlements_feature_active ON user_entitlements(feature, active, expires_at);
CREATE INDEX idx_repo_stars_repo ON repo_stars(repo_id, created_at DESC);
CREATE INDEX idx_repo_stars_user ON repo_stars(user_id, created_at DESC);
CREATE INDEX idx_hash_mapping_git ON hash_mapping(repo_id, git_hash);
CREATE INDEX idx_hash_mapping_got ON hash_mapping(repo_id, got_hash);
CREATE INDEX idx_commit_metadata_repo_generation ON commit_metadata(repo_id, generation DESC);
CREATE INDEX idx_merge_base_cache_repo ON merge_base_cache(repo_id, updated_at DESC);
CREATE INDEX idx_indexing_jobs_claim ON indexing_jobs(status, next_attempt_at, id);
CREATE INDEX idx_indexing_jobs_repo_commit ON indexing_jobs(repo_id, commit_hash, created_at DESC);
CREATE INDEX idx_commit_indexes_repo ON commit_indexes(repo_id, created_at DESC);
CREATE INDEX idx_tree_modes_repo_tree ON git_tree_entry_modes(repo_id, got_tree_hash);
CREATE INDEX idx_entity_versions_repo_commit ON entity_versions(repo_id, commit_hash);
CREATE INDEX idx_entity_versions_repo_stable ON entity_versions(repo_id, stable_id, created_at DESC);
CREATE INDEX idx_entity_versions_repo_bodyhash ON entity_versions(repo_id, body_hash);
CREATE INDEX idx_entity_index_commits_repo ON entity_index_commits(repo_id, updated_at DESC);
CREATE INDEX idx_entity_index_repo_commit ON entity_index(repo_id, commit_hash, file_path, start_line);
CREATE INDEX idx_entity_index_repo_kind ON entity_index(repo_id, commit_hash, kind);
CREATE INDEX idx_entity_index_repo_name ON entity_index(repo_id, commit_hash, name);
CREATE INDEX idx_xref_definitions_repo_commit_name ON xref_definitions(repo_id, commit_hash, name);
CREATE INDEX idx_xref_edges_repo_commit_source ON xref_edges(repo_id, commit_hash, source_entity_id, kind);
CREATE INDEX idx_xref_edges_repo_commit_target ON xref_edges(repo_id, commit_hash, target_entity_id, kind);
