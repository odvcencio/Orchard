package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Pull Requests ---

func (p *PostgresDB) CreatePullRequest(ctx context.Context, pr *models.PullRequest) error {
	tenantID := tenantIDForContext(ctx)
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Lock repository row to serialize PR number assignment per repository.
	var repoID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM repositories WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, pr.RepoID, tenantID).Scan(&repoID); err != nil {
		return err
	}

	var maxNum int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(number), 0) FROM pull_requests WHERE repo_id = $1 AND tenant_id = $2`, pr.RepoID, tenantID).Scan(&maxNum); err != nil {
		return err
	}
	pr.Number = maxNum + 1

	if err := tx.QueryRowContext(ctx,
		`INSERT INTO pull_requests (repo_id, number, title, body, state, is_draft, author_id, source_branch, target_branch, source_commit, target_commit, tenant_id)
		 SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
		 WHERE EXISTS (
			 SELECT 1
			 FROM users u
			 WHERE u.id = $7
			  AND u.tenant_id = $12
		 )
		 RETURNING id, created_at`,
		pr.RepoID, pr.Number, pr.Title, pr.Body, pr.State, pr.IsDraft, pr.AuthorID, pr.SourceBranch, pr.TargetBranch, pr.SourceCommit, pr.TargetCommit, tenantID).
		Scan(&pr.ID, &pr.CreatedAt); err != nil {
		return err
	}

	return tx.Commit()
}

func (p *PostgresDB) GetPullRequest(ctx context.Context, repoID int64, number int) (*models.PullRequest, error) {
	tenantID := tenantIDForContext(ctx)
	pr := &models.PullRequest{}
	err := p.db.QueryRowContext(ctx,
		`SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.is_draft, pr.author_id, u.username,
		        pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit, pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
		 FROM pull_requests pr
		 JOIN users u ON u.id = pr.author_id AND u.tenant_id = pr.tenant_id
		 WHERE pr.repo_id = $1 AND pr.number = $2 AND pr.tenant_id = $3`, repoID, number, tenantID).
		Scan(&pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Body, &pr.State, &pr.IsDraft, &pr.AuthorID, &pr.AuthorName,
			&pr.SourceBranch, &pr.TargetBranch, &pr.SourceCommit, &pr.TargetCommit,
			&pr.MergeCommit, &pr.MergeMethod, &pr.CreatedAt, &pr.MergedAt)
	if err != nil {
		return nil, err
	}
	return pr, nil
}

func (p *PostgresDB) GetPullRequestByID(ctx context.Context, id int64) (*models.PullRequest, error) {
	tenantID := tenantIDForContext(ctx)
	pr := &models.PullRequest{}
	err := p.db.QueryRowContext(ctx,
		`SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.is_draft, pr.author_id, u.username,
		        pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit, pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
		 FROM pull_requests pr
		 JOIN users u ON u.id = pr.author_id AND u.tenant_id = pr.tenant_id
		 WHERE pr.id = $1 AND pr.tenant_id = $2`, id, tenantID).
		Scan(&pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Body, &pr.State, &pr.IsDraft, &pr.AuthorID, &pr.AuthorName,
			&pr.SourceBranch, &pr.TargetBranch, &pr.SourceCommit, &pr.TargetCommit,
			&pr.MergeCommit, &pr.MergeMethod, &pr.CreatedAt, &pr.MergedAt)
	if err != nil {
		return nil, err
	}
	return pr, nil
}

func (p *PostgresDB) ListPullRequests(ctx context.Context, repoID int64, state string) ([]models.PullRequest, error) {
	return p.ListPullRequestsPage(ctx, repoID, state, 1<<30, 0)
}

func (p *PostgresDB) ListPullRequestsPage(ctx context.Context, repoID int64, state string, limit, offset int) ([]models.PullRequest, error) {
	tenantID := tenantIDForContext(ctx)
	query := `SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.is_draft, pr.author_id, u.username,
	         pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit, pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
		 FROM pull_requests pr
		 JOIN users u ON u.id = pr.author_id AND u.tenant_id = pr.tenant_id
		 WHERE pr.repo_id = $1 AND pr.tenant_id = $2`
	args := []any{repoID, tenantID}
	argPos := 3
	if state != "" {
		query += fmt.Sprintf(" AND pr.state = $%d", argPos)
		args = append(args, state)
		argPos++
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query += fmt.Sprintf(" ORDER BY pr.number DESC LIMIT $%d OFFSET $%d", argPos, argPos+1)
	args = append(args, limit, offset)

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var prs []models.PullRequest
	for rows.Next() {
		var pr models.PullRequest
		if err := rows.Scan(&pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Body, &pr.State, &pr.IsDraft, &pr.AuthorID, &pr.AuthorName,
			&pr.SourceBranch, &pr.TargetBranch, &pr.SourceCommit, &pr.TargetCommit,
			&pr.MergeCommit, &pr.MergeMethod, &pr.CreatedAt, &pr.MergedAt); err != nil {
			return nil, err
		}
		prs = append(prs, pr)
	}
	return prs, rows.Err()
}

func (p *PostgresDB) UpdatePullRequest(ctx context.Context, pr *models.PullRequest) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx,
		`UPDATE pull_requests SET title=$1, body=$2, state=$3, is_draft=$4, source_commit=$5, target_commit=$6, merge_commit=$7, merge_method=$8, merged_at=$9
		 WHERE id = $10 AND tenant_id = $11 AND state != 'merged'`,
		pr.Title, pr.Body, pr.State, pr.IsDraft, pr.SourceCommit, pr.TargetCommit, pr.MergeCommit, pr.MergeMethod, pr.MergedAt, pr.ID, tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// --- PR Comments ---

func (p *PostgresDB) CreatePRComment(ctx context.Context, c *models.PRComment) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO pr_comments (pr_id, author_id, body, file_path, entity_key, entity_stable_id, line_number, commit_hash, parent_comment_id, tenant_id)
		 SELECT p.id, $2, $3, $4, $5, $6, $7, $8, $9, $10
		 FROM pull_requests p
		 JOIN users u ON u.id = $2 AND u.tenant_id = $10
		 WHERE p.id = $1 AND p.tenant_id = $10
		 RETURNING id, created_at`,
		c.PRID, c.AuthorID, c.Body, c.FilePath, c.EntityKey, c.EntityStableID, c.LineNumber, c.CommitHash, c.ParentCommentID, tenantID).Scan(&c.ID, &c.CreatedAt)
}

func (p *PostgresDB) GetPRComment(ctx context.Context, commentID int64) (*models.PRComment, error) {
	tenantID := tenantIDForContext(ctx)
	c := &models.PRComment{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, pr_id, author_id, body, file_path, entity_key, entity_stable_id, line_number, commit_hash, parent_comment_id, created_at
		 FROM pr_comments WHERE id = $1 AND tenant_id = $2`, commentID, tenantID).
		Scan(&c.ID, &c.PRID, &c.AuthorID, &c.Body, &c.FilePath, &c.EntityKey, &c.EntityStableID, &c.LineNumber, &c.CommitHash, &c.ParentCommentID, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (p *PostgresDB) ListPRComments(ctx context.Context, prID int64) ([]models.PRComment, error) {
	return p.ListPRCommentsPage(ctx, prID, 1<<30, 0)
}

func (p *PostgresDB) ListPRCommentsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRComment, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT c.id, c.pr_id, c.author_id, u.username, c.body, c.file_path, c.entity_key, c.entity_stable_id, c.line_number, c.commit_hash, c.parent_comment_id, c.created_at
		 FROM pr_comments c
		 JOIN users u ON u.id = c.author_id AND u.tenant_id = c.tenant_id
		 WHERE c.pr_id = $1 AND c.tenant_id = $2
		 ORDER BY c.created_at
		 LIMIT $3 OFFSET $4`, prID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var comments []models.PRComment
	for rows.Next() {
		var c models.PRComment
		if err := rows.Scan(&c.ID, &c.PRID, &c.AuthorID, &c.AuthorName, &c.Body, &c.FilePath, &c.EntityKey, &c.EntityStableID, &c.LineNumber, &c.CommitHash, &c.ParentCommentID, &c.CreatedAt); err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

func (p *PostgresDB) DeletePRComment(ctx context.Context, commentID, authorID int64) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx, `DELETE FROM pr_comments WHERE id = $1 AND author_id = $2 AND tenant_id = $3`, commentID, authorID, tenantID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("comment not found or not owned by user")
	}
	return nil
}

// --- PR Reviews ---

func (p *PostgresDB) CreatePRReview(ctx context.Context, r *models.PRReview) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO pr_reviews (pr_id, author_id, state, body, commit_hash, tenant_id)
		 SELECT p.id, $2, $3, $4, $5, $6
		 FROM pull_requests p
		 JOIN users u ON u.id = $2 AND u.tenant_id = $6
		 WHERE p.id = $1 AND p.tenant_id = $6
		 RETURNING id, created_at`,
		r.PRID, r.AuthorID, r.State, r.Body, r.CommitHash, tenantID).Scan(&r.ID, &r.CreatedAt)
}

func (p *PostgresDB) ListPRReviews(ctx context.Context, prID int64) ([]models.PRReview, error) {
	return p.ListPRReviewsPage(ctx, prID, 1<<30, 0)
}

func (p *PostgresDB) ListPRReviewsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRReview, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT r.id, r.pr_id, r.author_id, u.username, r.state, r.body, r.commit_hash, r.dismissed_at, r.dismissed_by_user_id, COALESCE(du.username, ''), r.dismissal_reason, r.created_at
		 FROM pr_reviews r
		 JOIN users u ON u.id = r.author_id AND u.tenant_id = r.tenant_id
		 LEFT JOIN users du ON du.id = r.dismissed_by_user_id AND du.tenant_id = r.tenant_id
		 WHERE r.pr_id = $1 AND r.tenant_id = $2
		 ORDER BY r.created_at
		 LIMIT $3 OFFSET $4`, prID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reviews []models.PRReview
	for rows.Next() {
		var r models.PRReview
		if err := rows.Scan(
			&r.ID,
			&r.PRID,
			&r.AuthorID,
			&r.AuthorName,
			&r.State,
			&r.Body,
			&r.CommitHash,
			&r.DismissedAt,
			&r.DismissedByUserID,
			&r.DismissedByName,
			&r.DismissalReason,
			&r.CreatedAt,
		); err != nil {
			return nil, err
		}
		reviews = append(reviews, r)
	}
	return reviews, rows.Err()
}

func (p *PostgresDB) DismissPRReview(ctx context.Context, prID, reviewID, dismissedByUserID int64, reason string, dismissedAt time.Time) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx,
		`UPDATE pr_reviews
		 SET dismissed_at = $1, dismissed_by_user_id = $2, dismissal_reason = $3
		 WHERE id = $4 AND pr_id = $5 AND tenant_id = $6 AND dismissed_at IS NULL`,
		dismissedAt,
		dismissedByUserID,
		reason,
		reviewID,
		prID,
		tenantID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("review not found or already dismissed")
	}
	return nil
}

func (p *PostgresDB) DismissApprovedReviewsByPRID(ctx context.Context, prID int64, reason string, dismissedAt time.Time) (int, error) {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx,
		`UPDATE pr_reviews
		 SET dismissed_at = $1, dismissal_reason = $2
		 WHERE pr_id = $3 AND tenant_id = $4 AND state = 'approved' AND dismissed_at IS NULL`,
		dismissedAt, reason, prID, tenantID,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// --- Branch Protection ---

func (p *PostgresDB) UpsertBranchProtectionRule(ctx context.Context, rule *models.BranchProtectionRule) error {
	tenantID := tenantIDForContext(ctx)
	if rule.RequiredApprovals <= 0 {
		rule.RequiredApprovals = 1
	}
	return p.db.QueryRowContext(ctx,
		`INSERT INTO branch_protection_rules (
			 repo_id, branch, enabled, require_approvals, required_approvals, require_status_checks, require_entity_owner_approval, require_lint_pass, require_no_new_dead_code, require_signed_commits, required_checks_csv, tenant_id
		 ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		 ON CONFLICT(repo_id, branch) DO UPDATE SET
			 enabled = EXCLUDED.enabled,
			 require_approvals = EXCLUDED.require_approvals,
			 required_approvals = EXCLUDED.required_approvals,
			 require_status_checks = EXCLUDED.require_status_checks,
			 require_entity_owner_approval = EXCLUDED.require_entity_owner_approval,
			 require_lint_pass = EXCLUDED.require_lint_pass,
			 require_no_new_dead_code = EXCLUDED.require_no_new_dead_code,
			 require_signed_commits = EXCLUDED.require_signed_commits,
			 required_checks_csv = EXCLUDED.required_checks_csv,
			 updated_at = NOW()
		 RETURNING id, repo_id, branch, enabled, require_approvals, required_approvals, require_status_checks, require_entity_owner_approval, require_lint_pass, require_no_new_dead_code, require_signed_commits, required_checks_csv, created_at, updated_at`,
		rule.RepoID, rule.Branch, rule.Enabled, rule.RequireApprovals, rule.RequiredApprovals, rule.RequireStatusChecks, rule.RequireEntityOwnerApproval, rule.RequireLintPass, rule.RequireNoNewDeadCode, rule.RequireSignedCommits, rule.RequiredChecksCSV, tenantID).
		Scan(&rule.ID, &rule.RepoID, &rule.Branch, &rule.Enabled, &rule.RequireApprovals, &rule.RequiredApprovals,
			&rule.RequireStatusChecks, &rule.RequireEntityOwnerApproval, &rule.RequireLintPass, &rule.RequireNoNewDeadCode, &rule.RequireSignedCommits, &rule.RequiredChecksCSV, &rule.CreatedAt, &rule.UpdatedAt)
}

func (p *PostgresDB) GetBranchProtectionRule(ctx context.Context, repoID int64, branch string) (*models.BranchProtectionRule, error) {
	tenantID := tenantIDForContext(ctx)
	rule := &models.BranchProtectionRule{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, branch, enabled, require_approvals, required_approvals, require_status_checks, require_entity_owner_approval, require_lint_pass, require_no_new_dead_code, require_signed_commits, required_checks_csv, created_at, updated_at
		 FROM branch_protection_rules
		 WHERE repo_id = $1 AND branch = $2 AND tenant_id = $3`,
		repoID, branch, tenantID).
		Scan(&rule.ID, &rule.RepoID, &rule.Branch, &rule.Enabled, &rule.RequireApprovals, &rule.RequiredApprovals,
			&rule.RequireStatusChecks, &rule.RequireEntityOwnerApproval, &rule.RequireLintPass, &rule.RequireNoNewDeadCode, &rule.RequireSignedCommits, &rule.RequiredChecksCSV, &rule.CreatedAt, &rule.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (p *PostgresDB) DeleteBranchProtectionRule(ctx context.Context, repoID int64, branch string) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`DELETE FROM branch_protection_rules WHERE repo_id = $1 AND branch = $2 AND tenant_id = $3`, repoID, branch, tenantID)
	return err
}

// --- PR Check Runs ---

func (p *PostgresDB) UpsertPRCheckRun(ctx context.Context, run *models.PRCheckRun) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO pr_check_runs (
			 pr_id, name, status, conclusion, details_url, external_id, head_commit, tenant_id
		 ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT(pr_id, name) DO UPDATE SET
			 status = EXCLUDED.status,
			 conclusion = EXCLUDED.conclusion,
			 details_url = EXCLUDED.details_url,
			 external_id = EXCLUDED.external_id,
			 head_commit = EXCLUDED.head_commit,
			 updated_at = NOW()
		 RETURNING id, pr_id, name, status, conclusion, details_url, external_id, head_commit, created_at, updated_at`,
		run.PRID, run.Name, run.Status, run.Conclusion, run.DetailsURL, run.ExternalID, run.HeadCommit, tenantID).
		Scan(&run.ID, &run.PRID, &run.Name, &run.Status, &run.Conclusion, &run.DetailsURL, &run.ExternalID, &run.HeadCommit, &run.CreatedAt, &run.UpdatedAt)
}

func (p *PostgresDB) ListPRCheckRuns(ctx context.Context, prID int64) ([]models.PRCheckRun, error) {
	return p.ListPRCheckRunsPage(ctx, prID, 1<<30, 0)
}

func (p *PostgresDB) ListPRCheckRunsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRCheckRun, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, pr_id, name, status, conclusion, details_url, external_id, head_commit, created_at, updated_at
		 FROM pr_check_runs
		 WHERE pr_id = $1 AND tenant_id = $2
		 ORDER BY updated_at DESC, id DESC
		 LIMIT $3 OFFSET $4`, prID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []models.PRCheckRun
	for rows.Next() {
		var run models.PRCheckRun
		if err := rows.Scan(&run.ID, &run.PRID, &run.Name, &run.Status, &run.Conclusion, &run.DetailsURL, &run.ExternalID, &run.HeadCommit, &run.CreatedAt, &run.UpdatedAt); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (p *PostgresDB) CreateRepoWorkflow(ctx context.Context, workflow *models.RepoWorkflow) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO repo_workflows (
			 repo_id, name, slug, description, enabled, allow_manual_dispatch, default_ref, created_by_user_id, tenant_id
		 ) SELECT r.id, $2, $3, $4, $5, $6, $7, $8, $9
		   FROM repositories r
		  WHERE r.id = $1 AND r.tenant_id = $9
		 RETURNING id, created_at, updated_at`,
		workflow.RepoID, workflow.Name, workflow.Slug, workflow.Description, workflow.Enabled, workflow.AllowManualDispatch, workflow.DefaultRef, workflow.CreatedByUserID, tenantID).
		Scan(&workflow.ID, &workflow.CreatedAt, &workflow.UpdatedAt)
}

func (p *PostgresDB) ListRepoWorkflows(ctx context.Context, repoID int64) ([]models.RepoWorkflow, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, name, slug, description, enabled, allow_manual_dispatch, default_ref, created_by_user_id, created_at, updated_at
		 FROM repo_workflows
		 WHERE repo_id = $1 AND tenant_id = $2
		 ORDER BY created_at DESC, id DESC`,
		repoID, tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	workflows := make([]models.RepoWorkflow, 0)
	for rows.Next() {
		var workflow models.RepoWorkflow
		if err := rows.Scan(&workflow.ID, &workflow.RepoID, &workflow.Name, &workflow.Slug, &workflow.Description, &workflow.Enabled, &workflow.AllowManualDispatch, &workflow.DefaultRef, &workflow.CreatedByUserID, &workflow.CreatedAt, &workflow.UpdatedAt); err != nil {
			return nil, err
		}
		workflows = append(workflows, workflow)
	}
	return workflows, rows.Err()
}

func (p *PostgresDB) GetRepoWorkflow(ctx context.Context, repoID, workflowID int64) (*models.RepoWorkflow, error) {
	tenantID := tenantIDForContext(ctx)
	workflow := &models.RepoWorkflow{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, name, slug, description, enabled, allow_manual_dispatch, default_ref, created_by_user_id, created_at, updated_at
		 FROM repo_workflows
		 WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`,
		repoID, workflowID, tenantID).
		Scan(&workflow.ID, &workflow.RepoID, &workflow.Name, &workflow.Slug, &workflow.Description, &workflow.Enabled, &workflow.AllowManualDispatch, &workflow.DefaultRef, &workflow.CreatedByUserID, &workflow.CreatedAt, &workflow.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return workflow, nil
}

func (p *PostgresDB) CreateWorkflowRun(ctx context.Context, run *models.WorkflowRun) error {
	tenantID := tenantIDForContext(ctx)
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if run.RunNumber <= 0 {
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(run_number), 0) + 1 FROM workflow_runs WHERE repo_id = $1 AND tenant_id = $2`,
			run.RepoID, tenantID).Scan(&run.RunNumber); err != nil {
			return err
		}
	}
	if run.Attempt <= 0 {
		run.Attempt = 1
	}
	if strings.TrimSpace(run.SyncKey) == "" {
		run.SyncKey = workflowSyncKey(run.RepoID, run.WorkflowID, run.WorkflowName, run.Trigger, run.RunNumber, run.Attempt)
	}
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO workflow_runs (
			 repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
			 details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at, tenant_id
		 ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		 RETURNING id, created_at, updated_at`,
		run.RepoID, run.WorkflowID, run.WorkflowName, run.SyncKey, run.Trigger, run.Status, run.Conclusion, run.Ref, run.HeadCommit,
		run.DetailsURL, run.ExternalID, run.PRID, run.RequestedByUserID, run.RunNumber, run.Attempt, run.StartedAt, run.CompletedAt, tenantID).
		Scan(&run.ID, &run.CreatedAt, &run.UpdatedAt); err != nil {
		return err
	}

	return tx.Commit()
}

func (p *PostgresDB) GetWorkflowRun(ctx context.Context, repoID, runID int64) (*models.WorkflowRun, error) {
	tenantID := tenantIDForContext(ctx)
	run := &models.WorkflowRun{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
		        details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at, created_at, updated_at
		 FROM workflow_runs
		 WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`,
		repoID, runID, tenantID).
		Scan(&run.ID, &run.RepoID, &run.WorkflowID, &run.WorkflowName, &run.SyncKey, &run.Trigger, &run.Status, &run.Conclusion, &run.Ref, &run.HeadCommit,
			&run.DetailsURL, &run.ExternalID, &run.PRID, &run.RequestedByUserID, &run.RunNumber, &run.Attempt, &run.StartedAt, &run.CompletedAt, &run.CreatedAt, &run.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (p *PostgresDB) ListWorkflowRunsPage(ctx context.Context, repoID int64, limit, offset int) ([]models.WorkflowRun, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
		        details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at, created_at, updated_at
		 FROM workflow_runs
		 WHERE repo_id = $1 AND tenant_id = $2
		 ORDER BY created_at DESC, id DESC
		 LIMIT $3 OFFSET $4`, repoID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	runs := make([]models.WorkflowRun, 0)
	for rows.Next() {
		var run models.WorkflowRun
		if err := rows.Scan(&run.ID, &run.RepoID, &run.WorkflowID, &run.WorkflowName, &run.SyncKey, &run.Trigger, &run.Status, &run.Conclusion, &run.Ref, &run.HeadCommit,
			&run.DetailsURL, &run.ExternalID, &run.PRID, &run.RequestedByUserID, &run.RunNumber, &run.Attempt, &run.StartedAt, &run.CompletedAt, &run.CreatedAt, &run.UpdatedAt); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (p *PostgresDB) UpsertWorkflowRunFromPRCheck(ctx context.Context, run *models.WorkflowRun) error {
	tenantID := tenantIDForContext(ctx)
	if run.RunNumber <= 0 {
		run.RunNumber = 1
	}
	if run.Attempt <= 0 {
		run.Attempt = 1
	}
	if strings.TrimSpace(run.SyncKey) == "" {
		run.SyncKey = workflowSyncKey(run.RepoID, run.WorkflowID, run.WorkflowName, run.Trigger, run.RunNumber, run.Attempt)
	}
	return p.db.QueryRowContext(ctx,
		`INSERT INTO workflow_runs (
			 repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
			 details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at, tenant_id
		 ) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		 ON CONFLICT(sync_key) DO UPDATE SET
			 workflow_id = EXCLUDED.workflow_id,
			 workflow_name = EXCLUDED.workflow_name,
			 trigger = EXCLUDED.trigger,
			 status = EXCLUDED.status,
			 conclusion = EXCLUDED.conclusion,
			 ref = EXCLUDED.ref,
			 head_commit = EXCLUDED.head_commit,
			 details_url = EXCLUDED.details_url,
			 external_id = EXCLUDED.external_id,
			 pr_id = EXCLUDED.pr_id,
			 requested_by_user_id = EXCLUDED.requested_by_user_id,
			 run_number = EXCLUDED.run_number,
			 attempt = EXCLUDED.attempt,
			 started_at = EXCLUDED.started_at,
			 completed_at = EXCLUDED.completed_at,
			 updated_at = NOW()
		 RETURNING id, created_at, updated_at`,
		run.RepoID, run.WorkflowID, run.WorkflowName, run.SyncKey, run.Trigger, run.Status, run.Conclusion, run.Ref, run.HeadCommit,
		run.DetailsURL, run.ExternalID, run.PRID, run.RequestedByUserID, run.RunNumber, run.Attempt, run.StartedAt, run.CompletedAt, tenantID).
		Scan(&run.ID, &run.CreatedAt, &run.UpdatedAt)
}

func (p *PostgresDB) CreateRepoRunnerToken(ctx context.Context, token *models.RepoRunnerToken) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO repo_runner_tokens (
			repo_id, name, token_hash, token_prefix, created_by_user_id, expires_at, revoked_at, tenant_id
		)
		 SELECT r.id, $2, $3, $4, $5, $6, $7, $8
		 FROM repositories r
		 WHERE r.id = $1 AND r.tenant_id = $8
		 RETURNING id, created_at, last_used_at`,
		token.RepoID, token.Name, token.TokenHash, token.TokenPrefix, token.CreatedByUserID, token.ExpiresAt, token.RevokedAt, tenantID).
		Scan(&token.ID, &token.CreatedAt, &token.LastUsedAt)
}

func (p *PostgresDB) ListRepoRunnerTokens(ctx context.Context, repoID int64) ([]models.RepoRunnerToken, error) {
	tenantID := tenantIDForContext(ctx)
	rows, err := p.db.QueryContext(ctx,
		`SELECT id, repo_id, name, token_prefix, created_by_user_id, created_at, last_used_at, expires_at, revoked_at
		 FROM repo_runner_tokens
		 WHERE repo_id = $1 AND tenant_id = $2
		 ORDER BY created_at DESC, id DESC`,
		repoID, tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tokens := make([]models.RepoRunnerToken, 0)
	for rows.Next() {
		var token models.RepoRunnerToken
		if err := rows.Scan(
			&token.ID, &token.RepoID, &token.Name, &token.TokenPrefix, &token.CreatedByUserID,
			&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
		); err != nil {
			return nil, err
		}
		tokens = append(tokens, token)
	}
	return tokens, rows.Err()
}

func (p *PostgresDB) DeleteRepoRunnerToken(ctx context.Context, repoID, tokenID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE repo_runner_tokens
		 SET revoked_at = COALESCE(revoked_at, NOW())
		 WHERE repo_id = $1 AND id = $2 AND tenant_id = $3`,
		repoID, tokenID, tenantID,
	)
	return err
}

func (p *PostgresDB) GetRepoRunnerTokenByHash(ctx context.Context, tokenHash string) (*models.RepoRunnerToken, error) {
	tenantID := tenantIDForContext(ctx)
	token := &models.RepoRunnerToken{}
	err := p.db.QueryRowContext(ctx,
		`SELECT id, repo_id, name, token_hash, token_prefix, created_by_user_id, created_at, last_used_at, expires_at, revoked_at
		 FROM repo_runner_tokens
		 WHERE token_hash = $1 AND tenant_id = $2`,
		tokenHash, tenantID,
	).Scan(
		&token.ID, &token.RepoID, &token.Name, &token.TokenHash, &token.TokenPrefix, &token.CreatedByUserID,
		&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
	)
	if err != nil {
		return nil, err
	}
	return token, nil
}

func (p *PostgresDB) TouchRepoRunnerTokenUsed(ctx context.Context, tokenID int64, usedAt time.Time) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE repo_runner_tokens
		 SET last_used_at = $1
		 WHERE id = $2 AND tenant_id = $3`,
		usedAt, tokenID, tenantID,
	)
	return err
}
