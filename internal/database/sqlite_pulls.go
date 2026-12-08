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

func (s *SQLiteDB) CreatePullRequest(ctx context.Context, pr *models.PullRequest) error {
	const maxAttempts = 20
	for attempt := 0; attempt < maxAttempts; attempt++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			if isSQLiteBusyErr(err) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				continue
			}
			return err
		}

		// Allocate number and insert atomically within one transaction.
		var maxNum int
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(number), 0) FROM pull_requests WHERE repo_id = ?`, pr.RepoID).Scan(&maxNum); err != nil {
			tx.Rollback()
			if isSQLiteBusyErr(err) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				continue
			}
			return err
		}
		pr.Number = maxNum + 1

		res, err := tx.ExecContext(ctx,
			`INSERT INTO pull_requests (repo_id, number, title, body, state, is_draft, author_id, source_branch, target_branch, source_commit, target_commit)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			pr.RepoID, pr.Number, pr.Title, pr.Body, pr.State, pr.IsDraft, pr.AuthorID, pr.SourceBranch, pr.TargetBranch, pr.SourceCommit, pr.TargetCommit)
		if err != nil {
			tx.Rollback()
			if (isSQLiteBusyErr(err) || isPRNumberUniqueConstraintErr(err)) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				continue
			}
			return err
		}
		pr.ID, _ = res.LastInsertId()

		if err := tx.Commit(); err != nil {
			if (isSQLiteBusyErr(err) || isPRNumberUniqueConstraintErr(err)) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
	return fmt.Errorf("create pull request: retries exhausted")
}

func isPRNumberUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed: pull_requests.repo_id, pull_requests.number")
}

func (s *SQLiteDB) GetPullRequest(ctx context.Context, repoID int64, number int) (*models.PullRequest, error) {
	pr := &models.PullRequest{}
	err := s.db.QueryRowContext(ctx,
		`SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.is_draft, pr.author_id, u.username,
		        pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit, pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
		 FROM pull_requests pr
		 JOIN users u ON u.id = pr.author_id
		 WHERE pr.repo_id = ? AND pr.number = ?`, repoID, number).
		Scan(&pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Body, &pr.State, &pr.IsDraft, &pr.AuthorID, &pr.AuthorName,
			&pr.SourceBranch, &pr.TargetBranch, &pr.SourceCommit, &pr.TargetCommit,
			&pr.MergeCommit, &pr.MergeMethod, &pr.CreatedAt, &pr.MergedAt)
	if err != nil {
		return nil, err
	}
	return pr, nil
}

func (s *SQLiteDB) GetPullRequestByID(ctx context.Context, id int64) (*models.PullRequest, error) {
	pr := &models.PullRequest{}
	err := s.db.QueryRowContext(ctx,
		`SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.is_draft, pr.author_id, u.username,
		        pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit, pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
		 FROM pull_requests pr
		 JOIN users u ON u.id = pr.author_id
		 WHERE pr.id = ?`, id).
		Scan(&pr.ID, &pr.RepoID, &pr.Number, &pr.Title, &pr.Body, &pr.State, &pr.IsDraft, &pr.AuthorID, &pr.AuthorName,
			&pr.SourceBranch, &pr.TargetBranch, &pr.SourceCommit, &pr.TargetCommit,
			&pr.MergeCommit, &pr.MergeMethod, &pr.CreatedAt, &pr.MergedAt)
	if err != nil {
		return nil, err
	}
	return pr, nil
}

func (s *SQLiteDB) ListPullRequests(ctx context.Context, repoID int64, state string) ([]models.PullRequest, error) {
	return s.ListPullRequestsPage(ctx, repoID, state, 1<<30, 0)
}

func (s *SQLiteDB) ListPullRequestsPage(ctx context.Context, repoID int64, state string, limit, offset int) ([]models.PullRequest, error) {
	query := `SELECT pr.id, pr.repo_id, pr.number, pr.title, pr.body, pr.state, pr.is_draft, pr.author_id, u.username,
	         pr.source_branch, pr.target_branch, pr.source_commit, pr.target_commit, pr.merge_commit, pr.merge_method, pr.created_at, pr.merged_at
		 FROM pull_requests pr
		 JOIN users u ON u.id = pr.author_id
		 WHERE pr.repo_id = ?`
	args := []any{repoID}
	if state != "" {
		query += ` AND pr.state = ?`
		args = append(args, state)
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query += ` ORDER BY pr.number DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) UpdatePullRequest(ctx context.Context, pr *models.PullRequest) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE pull_requests SET title=?, body=?, state=?, is_draft=?, source_commit=?, target_commit=?, merge_commit=?, merge_method=?, merged_at=?
		 WHERE id = ? AND state != 'merged'`,
		pr.Title, pr.Body, pr.State, pr.IsDraft, pr.SourceCommit, pr.TargetCommit, pr.MergeCommit, pr.MergeMethod, pr.MergedAt, pr.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// --- PR Comments ---

func (s *SQLiteDB) GetPRComment(ctx context.Context, commentID int64) (*models.PRComment, error) {
	c := &models.PRComment{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, pr_id, author_id, body, file_path, entity_key, entity_stable_id, line_number, commit_hash, parent_comment_id, created_at
		 FROM pr_comments WHERE id = ?`, commentID).
		Scan(&c.ID, &c.PRID, &c.AuthorID, &c.Body, &c.FilePath, &c.EntityKey, &c.EntityStableID, &c.LineNumber, &c.CommitHash, &c.ParentCommentID, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *SQLiteDB) CreatePRComment(ctx context.Context, c *models.PRComment) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_comments (pr_id, author_id, body, file_path, entity_key, entity_stable_id, line_number, commit_hash, parent_comment_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.PRID, c.AuthorID, c.Body, c.FilePath, c.EntityKey, c.EntityStableID, c.LineNumber, c.CommitHash, c.ParentCommentID)
	if err != nil {
		return err
	}
	c.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) ListPRComments(ctx context.Context, prID int64) ([]models.PRComment, error) {
	return s.ListPRCommentsPage(ctx, prID, 1<<30, 0)
}

func (s *SQLiteDB) ListPRCommentsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRComment, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.id, c.pr_id, c.author_id, u.username, c.body, c.file_path, c.entity_key, c.entity_stable_id, c.line_number, c.commit_hash, c.parent_comment_id, c.created_at
		 FROM pr_comments c
		 JOIN users u ON u.id = c.author_id
		 WHERE c.pr_id = ?
		 ORDER BY c.created_at
		 LIMIT ? OFFSET ?`, prID, limit, offset)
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

func (s *SQLiteDB) DeletePRComment(ctx context.Context, commentID, authorID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM pr_comments WHERE id = ? AND author_id = ?`, commentID, authorID)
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

func (s *SQLiteDB) CreatePRReview(ctx context.Context, r *models.PRReview) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_reviews (pr_id, author_id, state, body, commit_hash) VALUES (?, ?, ?, ?, ?)`,
		r.PRID, r.AuthorID, r.State, r.Body, r.CommitHash)
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) ListPRReviews(ctx context.Context, prID int64) ([]models.PRReview, error) {
	return s.ListPRReviewsPage(ctx, prID, 1<<30, 0)
}

func (s *SQLiteDB) ListPRReviewsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRReview, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT r.id, r.pr_id, r.author_id, u.username, r.state, r.body, r.commit_hash, r.dismissed_at, r.dismissed_by_user_id, COALESCE(du.username, ''), r.dismissal_reason, r.created_at
		 FROM pr_reviews r
		 JOIN users u ON u.id = r.author_id
		 LEFT JOIN users du ON du.id = r.dismissed_by_user_id
		 WHERE r.pr_id = ?
		 ORDER BY r.created_at
		 LIMIT ? OFFSET ?`, prID, limit, offset)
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

func (s *SQLiteDB) DismissPRReview(ctx context.Context, prID, reviewID, dismissedByUserID int64, reason string, dismissedAt time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE pr_reviews
		 SET dismissed_at = ?, dismissed_by_user_id = ?, dismissal_reason = ?
		 WHERE id = ? AND pr_id = ? AND dismissed_at IS NULL`,
		dismissedAt,
		dismissedByUserID,
		reason,
		reviewID,
		prID,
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

func (s *SQLiteDB) DismissApprovedReviewsByPRID(ctx context.Context, prID int64, reason string, dismissedAt time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE pr_reviews
		 SET dismissed_at = ?, dismissal_reason = ?
		 WHERE pr_id = ? AND state = 'approved' AND dismissed_at IS NULL`,
		dismissedAt, reason, prID,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// --- Branch Protection ---

func (s *SQLiteDB) UpsertBranchProtectionRule(ctx context.Context, rule *models.BranchProtectionRule) error {
	if rule.RequiredApprovals <= 0 {
		rule.RequiredApprovals = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO branch_protection_rules (
			 repo_id, branch, enabled, require_approvals, required_approvals, require_status_checks, require_entity_owner_approval, require_lint_pass, require_no_new_dead_code, require_signed_commits, required_checks_csv
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(repo_id, branch) DO UPDATE SET
			 enabled = excluded.enabled,
			 require_approvals = excluded.require_approvals,
			 required_approvals = excluded.required_approvals,
			 require_status_checks = excluded.require_status_checks,
			 require_entity_owner_approval = excluded.require_entity_owner_approval,
			 require_lint_pass = excluded.require_lint_pass,
			 require_no_new_dead_code = excluded.require_no_new_dead_code,
			 require_signed_commits = excluded.require_signed_commits,
			 required_checks_csv = excluded.required_checks_csv,
			 updated_at = CURRENT_TIMESTAMP`,
		rule.RepoID, rule.Branch, rule.Enabled, rule.RequireApprovals, rule.RequiredApprovals, rule.RequireStatusChecks, rule.RequireEntityOwnerApproval, rule.RequireLintPass, rule.RequireNoNewDeadCode, rule.RequireSignedCommits, rule.RequiredChecksCSV)
	if err != nil {
		return err
	}
	stored, err := s.GetBranchProtectionRule(ctx, rule.RepoID, rule.Branch)
	if err != nil {
		return err
	}
	*rule = *stored
	return nil
}

func (s *SQLiteDB) GetBranchProtectionRule(ctx context.Context, repoID int64, branch string) (*models.BranchProtectionRule, error) {
	rule := &models.BranchProtectionRule{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, branch, enabled, require_approvals, required_approvals, require_status_checks, require_entity_owner_approval, require_lint_pass, require_no_new_dead_code, require_signed_commits, required_checks_csv, created_at, updated_at
		 FROM branch_protection_rules
		 WHERE repo_id = ? AND branch = ?`,
		repoID, branch).
		Scan(&rule.ID, &rule.RepoID, &rule.Branch, &rule.Enabled, &rule.RequireApprovals, &rule.RequiredApprovals,
			&rule.RequireStatusChecks, &rule.RequireEntityOwnerApproval, &rule.RequireLintPass, &rule.RequireNoNewDeadCode, &rule.RequireSignedCommits, &rule.RequiredChecksCSV, &rule.CreatedAt, &rule.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return rule, nil
}

func (s *SQLiteDB) DeleteBranchProtectionRule(ctx context.Context, repoID int64, branch string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM branch_protection_rules WHERE repo_id = ? AND branch = ?`, repoID, branch)
	return err
}

// --- PR Check Runs ---

func (s *SQLiteDB) UpsertPRCheckRun(ctx context.Context, run *models.PRCheckRun) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pr_check_runs (
			 pr_id, name, status, conclusion, details_url, external_id, head_commit
		 ) VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(pr_id, name) DO UPDATE SET
			 status = excluded.status,
			 conclusion = excluded.conclusion,
			 details_url = excluded.details_url,
			 external_id = excluded.external_id,
			 head_commit = excluded.head_commit,
			 updated_at = CURRENT_TIMESTAMP`,
		run.PRID, run.Name, run.Status, run.Conclusion, run.DetailsURL, run.ExternalID, run.HeadCommit)
	if err != nil {
		return err
	}
	return s.db.QueryRowContext(ctx,
		`SELECT id, pr_id, name, status, conclusion, details_url, external_id, head_commit, created_at, updated_at
		 FROM pr_check_runs
		 WHERE pr_id = ? AND name = ?`,
		run.PRID, run.Name).
		Scan(&run.ID, &run.PRID, &run.Name, &run.Status, &run.Conclusion, &run.DetailsURL, &run.ExternalID, &run.HeadCommit, &run.CreatedAt, &run.UpdatedAt)
}

func (s *SQLiteDB) ListPRCheckRuns(ctx context.Context, prID int64) ([]models.PRCheckRun, error) {
	return s.ListPRCheckRunsPage(ctx, prID, 1<<30, 0)
}

func (s *SQLiteDB) ListPRCheckRunsPage(ctx context.Context, prID int64, limit, offset int) ([]models.PRCheckRun, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, pr_id, name, status, conclusion, details_url, external_id, head_commit, created_at, updated_at
		 FROM pr_check_runs
		 WHERE pr_id = ?
		 ORDER BY updated_at DESC, id DESC
		 LIMIT ? OFFSET ?`, prID, limit, offset)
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

func (s *SQLiteDB) CreateRepoWorkflow(ctx context.Context, workflow *models.RepoWorkflow) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO repo_workflows (repo_id, name, slug, description, enabled, allow_manual_dispatch, default_ref, created_by_user_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		workflow.RepoID, workflow.Name, workflow.Slug, workflow.Description, workflow.Enabled, workflow.AllowManualDispatch, workflow.DefaultRef, workflow.CreatedByUserID)
	if err != nil {
		return err
	}
	workflow.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM repo_workflows WHERE id = ?`,
		workflow.ID,
	).Scan(&workflow.CreatedAt, &workflow.UpdatedAt)
}

func (s *SQLiteDB) ListRepoWorkflows(ctx context.Context, repoID int64) ([]models.RepoWorkflow, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, name, slug, description, enabled, allow_manual_dispatch, default_ref, created_by_user_id, created_at, updated_at
		 FROM repo_workflows
		 WHERE repo_id = ?
		 ORDER BY created_at DESC, id DESC`,
		repoID,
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

func (s *SQLiteDB) GetRepoWorkflow(ctx context.Context, repoID, workflowID int64) (*models.RepoWorkflow, error) {
	workflow := &models.RepoWorkflow{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, name, slug, description, enabled, allow_manual_dispatch, default_ref, created_by_user_id, created_at, updated_at
		 FROM repo_workflows
		 WHERE repo_id = ? AND id = ?`,
		repoID, workflowID,
	).Scan(&workflow.ID, &workflow.RepoID, &workflow.Name, &workflow.Slug, &workflow.Description, &workflow.Enabled, &workflow.AllowManualDispatch, &workflow.DefaultRef, &workflow.CreatedByUserID, &workflow.CreatedAt, &workflow.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return workflow, nil
}

func (s *SQLiteDB) CreateWorkflowRun(ctx context.Context, run *models.WorkflowRun) error {
	if run.RunNumber <= 0 {
		if err := s.db.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(run_number), 0) + 1 FROM workflow_runs WHERE repo_id = ?`,
			run.RepoID,
		).Scan(&run.RunNumber); err != nil {
			return err
		}
	}
	if run.Attempt <= 0 {
		run.Attempt = 1
	}
	if strings.TrimSpace(run.SyncKey) == "" {
		run.SyncKey = workflowSyncKey(run.RepoID, run.WorkflowID, run.WorkflowName, run.Trigger, run.RunNumber, run.Attempt)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO workflow_runs (
			 repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
			 details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.RepoID, run.WorkflowID, run.WorkflowName, run.SyncKey, run.Trigger, run.Status, run.Conclusion, run.Ref, run.HeadCommit,
		run.DetailsURL, run.ExternalID, run.PRID, run.RequestedByUserID, run.RunNumber, run.Attempt, run.StartedAt, run.CompletedAt)
	if err != nil {
		return err
	}
	run.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM workflow_runs WHERE id = ?`,
		run.ID,
	).Scan(&run.CreatedAt, &run.UpdatedAt)
}

func (s *SQLiteDB) GetWorkflowRun(ctx context.Context, repoID, runID int64) (*models.WorkflowRun, error) {
	run := &models.WorkflowRun{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
		        details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at, created_at, updated_at
		 FROM workflow_runs
		 WHERE repo_id = ? AND id = ?`,
		repoID, runID,
	).Scan(&run.ID, &run.RepoID, &run.WorkflowID, &run.WorkflowName, &run.SyncKey, &run.Trigger, &run.Status, &run.Conclusion, &run.Ref, &run.HeadCommit,
		&run.DetailsURL, &run.ExternalID, &run.PRID, &run.RequestedByUserID, &run.RunNumber, &run.Attempt, &run.StartedAt, &run.CompletedAt, &run.CreatedAt, &run.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return run, nil
}

func (s *SQLiteDB) ListWorkflowRunsPage(ctx context.Context, repoID int64, limit, offset int) ([]models.WorkflowRun, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
		        details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at, created_at, updated_at
		 FROM workflow_runs
		 WHERE repo_id = ?
		 ORDER BY created_at DESC, id DESC
		 LIMIT ? OFFSET ?`, repoID, limit, offset)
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

func (s *SQLiteDB) UpsertWorkflowRunFromPRCheck(ctx context.Context, run *models.WorkflowRun) error {
	if run.RunNumber <= 0 {
		run.RunNumber = 1
	}
	if run.Attempt <= 0 {
		run.Attempt = 1
	}
	if strings.TrimSpace(run.SyncKey) == "" {
		run.SyncKey = workflowSyncKey(run.RepoID, run.WorkflowID, run.WorkflowName, run.Trigger, run.RunNumber, run.Attempt)
	}
	return s.db.QueryRowContext(ctx,
		`INSERT INTO workflow_runs (
			 repo_id, workflow_id, workflow_name, sync_key, trigger, status, conclusion, ref, head_commit,
			 details_url, external_id, pr_id, requested_by_user_id, run_number, attempt, started_at, completed_at
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(sync_key) DO UPDATE SET
			 workflow_id = excluded.workflow_id,
			 workflow_name = excluded.workflow_name,
			 trigger = excluded.trigger,
			 status = excluded.status,
			 conclusion = excluded.conclusion,
			 ref = excluded.ref,
			 head_commit = excluded.head_commit,
			 details_url = excluded.details_url,
			 external_id = excluded.external_id,
			 pr_id = excluded.pr_id,
			 requested_by_user_id = excluded.requested_by_user_id,
			 run_number = excluded.run_number,
			 attempt = excluded.attempt,
			 started_at = excluded.started_at,
			 completed_at = excluded.completed_at,
			 updated_at = CURRENT_TIMESTAMP
		 RETURNING id, created_at, updated_at`,
		run.RepoID, run.WorkflowID, run.WorkflowName, run.SyncKey, run.Trigger, run.Status, run.Conclusion, run.Ref, run.HeadCommit,
		run.DetailsURL, run.ExternalID, run.PRID, run.RequestedByUserID, run.RunNumber, run.Attempt, run.StartedAt, run.CompletedAt).
		Scan(&run.ID, &run.CreatedAt, &run.UpdatedAt)
}

func (s *SQLiteDB) CreateRepoRunnerToken(ctx context.Context, token *models.RepoRunnerToken) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO repo_runner_tokens (
			repo_id, name, token_hash, token_prefix, created_by_user_id, expires_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		token.RepoID, token.Name, token.TokenHash, token.TokenPrefix, token.CreatedByUserID, token.ExpiresAt, token.RevokedAt)
	if err != nil {
		return err
	}
	token.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx,
		`SELECT created_at, last_used_at FROM repo_runner_tokens WHERE id = ?`,
		token.ID,
	).Scan(&token.CreatedAt, &token.LastUsedAt)
}

func (s *SQLiteDB) ListRepoRunnerTokens(ctx context.Context, repoID int64) ([]models.RepoRunnerToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, repo_id, name, token_prefix, created_by_user_id, created_at, last_used_at, expires_at, revoked_at
		 FROM repo_runner_tokens
		 WHERE repo_id = ?
		 ORDER BY created_at DESC, id DESC`,
		repoID,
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

func (s *SQLiteDB) DeleteRepoRunnerToken(ctx context.Context, repoID, tokenID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE repo_runner_tokens
		 SET revoked_at = COALESCE(revoked_at, CURRENT_TIMESTAMP)
		 WHERE repo_id = ? AND id = ?`,
		repoID, tokenID,
	)
	return err
}

func (s *SQLiteDB) GetRepoRunnerTokenByHash(ctx context.Context, tokenHash string) (*models.RepoRunnerToken, error) {
	token := &models.RepoRunnerToken{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, repo_id, name, token_hash, token_prefix, created_by_user_id, created_at, last_used_at, expires_at, revoked_at
		 FROM repo_runner_tokens
		 WHERE token_hash = ?`,
		tokenHash,
	).Scan(
		&token.ID, &token.RepoID, &token.Name, &token.TokenHash, &token.TokenPrefix, &token.CreatedByUserID,
		&token.CreatedAt, &token.LastUsedAt, &token.ExpiresAt, &token.RevokedAt,
	)
	if err != nil {
		return nil, err
	}
	return token, nil
}

func (s *SQLiteDB) TouchRepoRunnerTokenUsed(ctx context.Context, tokenID int64, usedAt time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE repo_runner_tokens SET last_used_at = ? WHERE id = ?`,
		usedAt, tokenID,
	)
	return err
}
