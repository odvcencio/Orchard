package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Issues ---

func (p *PostgresDB) CreateIssue(ctx context.Context, issue *models.Issue) error {
	tenantID := tenantIDForContext(ctx)
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var repoID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM repositories WHERE id = $1 AND tenant_id = $2 FOR UPDATE`, issue.RepoID, tenantID).Scan(&repoID); err != nil {
		return err
	}

	var maxNum int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(number), 0) FROM issues WHERE repo_id = $1 AND tenant_id = $2`, issue.RepoID, tenantID).Scan(&maxNum); err != nil {
		return err
	}
	issue.Number = maxNum + 1

	if err := tx.QueryRowContext(ctx,
		`INSERT INTO issues (repo_id, number, title, body, state, author_id, tenant_id)
		 SELECT $1, $2, $3, $4, $5, $6, $7
		 WHERE EXISTS (
			 SELECT 1
			 FROM users u
			 WHERE u.id = $6
			 	AND u.tenant_id = $7
		 )
		 RETURNING id, created_at`,
		issue.RepoID, issue.Number, issue.Title, issue.Body, issue.State, issue.AuthorID, tenantID).
		Scan(&issue.ID, &issue.CreatedAt); err != nil {
		return err
	}

	for _, label := range issue.Labels {
		if strings.TrimSpace(label.Name) == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO issue_labels (issue_id, name, color, tenant_id) VALUES ($1, $2, $3, $4)`,
			issue.ID, label.Name, label.Color, tenantID); err != nil {
			return err
		}
	}
	for _, assignee := range issue.Assignees {
		username := strings.TrimSpace(assignee.Username)
		if username == "" {
			continue
		}
		var userID int64
		if err := tx.QueryRowContext(ctx,
			`SELECT id FROM users WHERE username = $1 AND tenant_id = $2`,
			username, tenantID).Scan(&userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO issue_assignees (issue_id, user_id, tenant_id) VALUES ($1, $2, $3)`,
			issue.ID, userID, tenantID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (p *PostgresDB) GetIssue(ctx context.Context, repoID int64, number int) (*models.Issue, error) {
	tenantID := tenantIDForContext(ctx)
	issue := &models.Issue{}
	err := p.db.QueryRowContext(ctx,
		`SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id, u.username, i.created_at, i.closed_at
		 FROM issues i
		 JOIN users u ON u.id = i.author_id AND u.tenant_id = i.tenant_id
		 WHERE i.repo_id = $1 AND i.number = $2 AND i.tenant_id = $3`, repoID, number, tenantID).
		Scan(&issue.ID, &issue.RepoID, &issue.Number, &issue.Title, &issue.Body, &issue.State, &issue.AuthorID, &issue.AuthorName, &issue.CreatedAt, &issue.ClosedAt)
	if err != nil {
		return nil, err
	}
	return issue, nil
}

func (p *PostgresDB) ListIssues(ctx context.Context, repoID int64, state string) ([]models.Issue, error) {
	return p.ListIssuesPage(ctx, repoID, state, 1<<30, 0)
}

func (p *PostgresDB) ListIssuesPage(ctx context.Context, repoID int64, state string, limit, offset int) ([]models.Issue, error) {
	tenantID := tenantIDForContext(ctx)
	query := `SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id, u.username, i.created_at, i.closed_at
		 FROM issues i
		 JOIN users u ON u.id = i.author_id AND u.tenant_id = i.tenant_id
		 WHERE i.repo_id = $1 AND i.tenant_id = $2`
	args := []any{repoID, tenantID}
	argPos := 3
	if state != "" {
		query += fmt.Sprintf(" AND i.state = $%d", argPos)
		args = append(args, state)
		argPos++
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query += fmt.Sprintf(" ORDER BY i.number DESC LIMIT $%d OFFSET $%d", argPos, argPos+1)
	args = append(args, limit, offset)

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []models.Issue
	for rows.Next() {
		var issue models.Issue
		if err := rows.Scan(&issue.ID, &issue.RepoID, &issue.Number, &issue.Title, &issue.Body, &issue.State, &issue.AuthorID, &issue.AuthorName, &issue.CreatedAt, &issue.ClosedAt); err != nil {
			return nil, err
		}
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}

func (p *PostgresDB) UpdateIssue(ctx context.Context, issue *models.Issue) error {
	tenantID := tenantIDForContext(ctx)
	tx, err := p.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM issues WHERE id = $1 AND tenant_id = $2 FOR UPDATE`,
		issue.ID, tenantID).Scan(&issue.ID); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE issues SET title = $1, body = $2, state = $3, closed_at = $4 WHERE id = $5 AND tenant_id = $6`,
		issue.Title, issue.Body, issue.State, issue.ClosedAt, issue.ID, tenantID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_labels WHERE issue_id = $1 AND tenant_id = $2`, issue.ID, tenantID); err != nil {
		return err
	}
	for _, label := range issue.Labels {
		if strings.TrimSpace(label.Name) == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO issue_labels (issue_id, name, color, tenant_id) VALUES ($1, $2, $3, $4)`,
			issue.ID, label.Name, label.Color, tenantID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_assignees WHERE issue_id = $1 AND tenant_id = $2`, issue.ID, tenantID); err != nil {
		return err
	}
	for _, assignee := range issue.Assignees {
		username := strings.TrimSpace(assignee.Username)
		if username == "" {
			continue
		}
		var userID int64
		if err := tx.QueryRowContext(ctx,
			`SELECT id FROM users WHERE username = $1 AND tenant_id = $2`,
			username, tenantID).Scan(&userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO issue_assignees (issue_id, user_id, tenant_id) VALUES ($1, $2, $3)`,
			issue.ID, userID, tenantID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (p *PostgresDB) ListIssueLabelsForIssues(ctx context.Context, issueIDs []int64) (map[int64][]models.IssueLabel, error) {
	result := make(map[int64][]models.IssueLabel, len(issueIDs))
	if len(issueIDs) == 0 {
		return result, nil
	}
	tenantID := tenantIDForContext(ctx)
	placeholders := make([]string, len(issueIDs))
	args := make([]any, len(issueIDs)+1)
	args[0] = tenantID
	for i, id := range issueIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+2)
		args[i+1] = id
	}
	query := `SELECT issue_id, name, color FROM issue_labels WHERE tenant_id = $1 AND issue_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY issue_id, name`
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var issueID int64
		var label models.IssueLabel
		if err := rows.Scan(&issueID, &label.Name, &label.Color); err != nil {
			return nil, err
		}
		result[issueID] = append(result[issueID], label)
	}
	return result, rows.Err()
}

func (p *PostgresDB) ListIssueAssigneesForIssues(ctx context.Context, issueIDs []int64) (map[int64][]models.IssueAssignee, error) {
	result := make(map[int64][]models.IssueAssignee, len(issueIDs))
	if len(issueIDs) == 0 {
		return result, nil
	}
	tenantID := tenantIDForContext(ctx)
	placeholders := make([]string, len(issueIDs))
	args := make([]any, len(issueIDs)+1)
	args[0] = tenantID
	for i, id := range issueIDs {
		placeholders[i] = fmt.Sprintf("$%d", i+2)
		args[i+1] = id
	}
	query := `SELECT ia.issue_id, u.username
		FROM issue_assignees ia
		JOIN users u ON u.id = ia.user_id AND u.tenant_id = ia.tenant_id
		WHERE ia.tenant_id = $1 AND ia.issue_id IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY ia.issue_id, u.username`
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var issueID int64
		var assignee models.IssueAssignee
		if err := rows.Scan(&issueID, &assignee.Username); err != nil {
			return nil, err
		}
		result[issueID] = append(result[issueID], assignee)
	}
	return result, rows.Err()
}

func (p *PostgresDB) CreateIssueComment(ctx context.Context, c *models.IssueComment) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO issue_comments (issue_id, author_id, body, tenant_id)
		 SELECT i.id, $2, $3, $4
		 FROM issues i
		 JOIN users u ON u.id = $2 AND u.tenant_id = $4
		 WHERE i.id = $1 AND i.tenant_id = $4
		 RETURNING id, created_at`,
		c.IssueID, c.AuthorID, c.Body, tenantID).Scan(&c.ID, &c.CreatedAt)
}

func (p *PostgresDB) ListIssueComments(ctx context.Context, issueID int64) ([]models.IssueComment, error) {
	return p.ListIssueCommentsPage(ctx, issueID, 1<<30, 0)
}

func (p *PostgresDB) ListIssueCommentsPage(ctx context.Context, issueID int64, limit, offset int) ([]models.IssueComment, error) {
	tenantID := tenantIDForContext(ctx)
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := p.db.QueryContext(ctx,
		`SELECT c.id, c.issue_id, c.author_id, u.username, c.body, c.created_at
		 FROM issue_comments c
		 JOIN users u ON u.id = c.author_id AND u.tenant_id = c.tenant_id
		 WHERE c.issue_id = $1 AND c.tenant_id = $2
		 ORDER BY c.created_at
		 LIMIT $3 OFFSET $4`, issueID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var comments []models.IssueComment
	for rows.Next() {
		var c models.IssueComment
		if err := rows.Scan(&c.ID, &c.IssueID, &c.AuthorID, &c.AuthorName, &c.Body, &c.CreatedAt); err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

func (p *PostgresDB) DeleteIssueComment(ctx context.Context, commentID, authorID int64) error {
	tenantID := tenantIDForContext(ctx)
	res, err := p.db.ExecContext(ctx, `DELETE FROM issue_comments WHERE id = $1 AND author_id = $2 AND tenant_id = $3`, commentID, authorID, tenantID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("comment not found or not owned by user")
	}
	return nil
}

// --- Notifications ---

func (p *PostgresDB) CreateNotification(ctx context.Context, n *models.Notification) error {
	tenantID := tenantIDForContext(ctx)
	return p.db.QueryRowContext(ctx,
		`INSERT INTO notifications (
			 user_id, actor_id, type, title, body, resource_path, repo_id, pr_id, issue_id, read_at, tenant_id
		 ) SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
		 WHERE EXISTS (
			 SELECT 1 FROM users recipient WHERE recipient.id = $1 AND recipient.tenant_id = $11
		 )
		 AND EXISTS (
			 SELECT 1 FROM users actor WHERE actor.id = $2 AND actor.tenant_id = $11
		 )
		 RETURNING id, created_at`,
		n.UserID, n.ActorID, n.Type, n.Title, n.Body, n.ResourcePath, n.RepoID, n.PRID, n.IssueID, n.ReadAt, tenantID).
		Scan(&n.ID, &n.CreatedAt)
}

func (p *PostgresDB) ListNotifications(ctx context.Context, userID int64, unreadOnly bool) ([]models.Notification, error) {
	return p.ListNotificationsPage(ctx, userID, unreadOnly, 1<<30, 0)
}

func (p *PostgresDB) ListNotificationsPage(ctx context.Context, userID int64, unreadOnly bool, limit, offset int) ([]models.Notification, error) {
	tenantID := tenantIDForContext(ctx)
	query := `SELECT n.id, n.user_id, n.actor_id, a.username, n.type, n.title, n.body, n.resource_path, n.repo_id, n.pr_id, n.issue_id, n.read_at, n.created_at
		 FROM notifications n
		 JOIN users a ON a.id = n.actor_id AND a.tenant_id = n.tenant_id
		 WHERE n.user_id = $1 AND n.tenant_id = $2`
	args := []any{userID, tenantID}
	argPos := 3
	if unreadOnly {
		query += ` AND n.read_at IS NULL`
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query += fmt.Sprintf(" ORDER BY n.created_at DESC, n.id DESC LIMIT $%d OFFSET $%d", argPos, argPos+1)
	args = append(args, limit, offset)

	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var notifications []models.Notification
	for rows.Next() {
		var n models.Notification
		var repoID, prID, issueID sql.NullInt64
		var readAt sql.NullTime
		if err := rows.Scan(&n.ID, &n.UserID, &n.ActorID, &n.ActorName, &n.Type, &n.Title, &n.Body, &n.ResourcePath, &repoID, &prID, &issueID, &readAt, &n.CreatedAt); err != nil {
			return nil, err
		}
		if repoID.Valid {
			v := repoID.Int64
			n.RepoID = &v
		}
		if prID.Valid {
			v := prID.Int64
			n.PRID = &v
		}
		if issueID.Valid {
			v := issueID.Int64
			n.IssueID = &v
		}
		if readAt.Valid {
			t := readAt.Time
			n.ReadAt = &t
		}
		notifications = append(notifications, n)
	}
	return notifications, rows.Err()
}

func (p *PostgresDB) CountUnreadNotifications(ctx context.Context, userID int64) (int, error) {
	tenantID := tenantIDForContext(ctx)
	var count int
	if err := p.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notifications WHERE user_id = $1 AND tenant_id = $2 AND read_at IS NULL`,
		userID, tenantID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (p *PostgresDB) MarkNotificationRead(ctx context.Context, id, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE notifications SET read_at = CURRENT_TIMESTAMP WHERE id = $1 AND user_id = $2 AND tenant_id = $3 AND read_at IS NULL`,
		id, userID, tenantID)
	return err
}

func (p *PostgresDB) MarkAllNotificationsRead(ctx context.Context, userID int64) error {
	tenantID := tenantIDForContext(ctx)
	_, err := p.db.ExecContext(ctx,
		`UPDATE notifications SET read_at = CURRENT_TIMESTAMP WHERE user_id = $1 AND tenant_id = $2 AND read_at IS NULL`,
		userID, tenantID)
	return err
}
