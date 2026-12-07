package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/odvcencio/orchard/internal/models"
)

// --- Issues ---

func (s *SQLiteDB) CreateIssue(ctx context.Context, issue *models.Issue) error {
	const maxAttempts = 8
	for attempt := 0; attempt < maxAttempts; attempt++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			if isSQLiteBusyErr(err) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}

		var maxNum int
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(number), 0) FROM issues WHERE repo_id = ?`, issue.RepoID).Scan(&maxNum); err != nil {
			tx.Rollback()
			if isSQLiteBusyErr(err) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}
		issue.Number = maxNum + 1

		res, err := tx.ExecContext(ctx,
			`INSERT INTO issues (repo_id, number, title, body, state, author_id)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			issue.RepoID, issue.Number, issue.Title, issue.Body, issue.State, issue.AuthorID)
		if err != nil {
			tx.Rollback()
			if (isSQLiteBusyErr(err) || strings.Contains(err.Error(), "UNIQUE constraint failed: issues.repo_id, issues.number")) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}
		issue.ID, _ = res.LastInsertId()

		for _, label := range issue.Labels {
			if strings.TrimSpace(label.Name) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO issue_labels (issue_id, name, color) VALUES (?, ?, ?)`,
				issue.ID, label.Name, label.Color); err != nil {
				tx.Rollback()
				return err
			}
		}
		for _, assignee := range issue.Assignees {
			username := strings.TrimSpace(assignee.Username)
			if username == "" {
				continue
			}
			var userID int64
			if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&userID); err != nil {
				tx.Rollback()
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO issue_assignees (issue_id, user_id) VALUES (?, ?)`, issue.ID, userID); err != nil {
				tx.Rollback()
				return err
			}
		}

		if err := tx.Commit(); err != nil {
			if (isSQLiteBusyErr(err) || strings.Contains(err.Error(), "UNIQUE constraint failed: issues.repo_id, issues.number")) && attempt < maxAttempts-1 {
				time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
	return fmt.Errorf("create issue: retries exhausted")
}

func (s *SQLiteDB) GetIssue(ctx context.Context, repoID int64, number int) (*models.Issue, error) {
	issue := &models.Issue{}
	err := s.db.QueryRowContext(ctx,
		`SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id, u.username, i.created_at, i.closed_at
		 FROM issues i
		 JOIN users u ON u.id = i.author_id
		 WHERE i.repo_id = ? AND i.number = ?`, repoID, number).
		Scan(&issue.ID, &issue.RepoID, &issue.Number, &issue.Title, &issue.Body, &issue.State, &issue.AuthorID, &issue.AuthorName, &issue.CreatedAt, &issue.ClosedAt)
	if err != nil {
		return nil, err
	}
	return issue, nil
}

func (s *SQLiteDB) ListIssues(ctx context.Context, repoID int64, state string) ([]models.Issue, error) {
	return s.ListIssuesPage(ctx, repoID, state, 1<<30, 0)
}

func (s *SQLiteDB) ListIssuesPage(ctx context.Context, repoID int64, state string, limit, offset int) ([]models.Issue, error) {
	query := `SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id, u.username, i.created_at, i.closed_at
		 FROM issues i
		 JOIN users u ON u.id = i.author_id
		 WHERE i.repo_id = ?`
	args := []any{repoID}
	if state != "" {
		query += ` AND i.state = ?`
		args = append(args, state)
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query += ` ORDER BY i.number DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) UpdateIssue(ctx context.Context, issue *models.Issue) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx,
		`UPDATE issues SET title = ?, body = ?, state = ?, closed_at = ? WHERE id = ?`,
		issue.Title, issue.Body, issue.State, issue.ClosedAt, issue.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_labels WHERE issue_id = ?`, issue.ID); err != nil {
		return err
	}
	for _, label := range issue.Labels {
		if strings.TrimSpace(label.Name) == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO issue_labels (issue_id, name, color) VALUES (?, ?, ?)`,
			issue.ID, label.Name, label.Color); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM issue_assignees WHERE issue_id = ?`, issue.ID); err != nil {
		return err
	}
	for _, assignee := range issue.Assignees {
		username := strings.TrimSpace(assignee.Username)
		if username == "" {
			continue
		}
		var userID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_assignees (issue_id, user_id) VALUES (?, ?)`, issue.ID, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) ListIssueLabelsForIssues(ctx context.Context, issueIDs []int64) (map[int64][]models.IssueLabel, error) {
	result := make(map[int64][]models.IssueLabel, len(issueIDs))
	if len(issueIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(issueIDs))
	args := make([]any, len(issueIDs))
	for i, id := range issueIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT issue_id, name, color FROM issue_labels WHERE issue_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY issue_id, name`
	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) ListIssueAssigneesForIssues(ctx context.Context, issueIDs []int64) (map[int64][]models.IssueAssignee, error) {
	result := make(map[int64][]models.IssueAssignee, len(issueIDs))
	if len(issueIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(issueIDs))
	args := make([]any, len(issueIDs))
	for i, id := range issueIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT ia.issue_id, u.username
		FROM issue_assignees ia
		JOIN users u ON u.id = ia.user_id
		WHERE ia.issue_id IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY ia.issue_id, u.username`
	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) CreateIssueComment(ctx context.Context, c *models.IssueComment) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO issue_comments (issue_id, author_id, body) VALUES (?, ?, ?)`,
		c.IssueID, c.AuthorID, c.Body)
	if err != nil {
		return err
	}
	c.ID, _ = res.LastInsertId()
	return nil
}

func (s *SQLiteDB) ListIssueComments(ctx context.Context, issueID int64) ([]models.IssueComment, error) {
	return s.ListIssueCommentsPage(ctx, issueID, 1<<30, 0)
}

func (s *SQLiteDB) ListIssueCommentsPage(ctx context.Context, issueID int64, limit, offset int) ([]models.IssueComment, error) {
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.id, c.issue_id, c.author_id, u.username, c.body, c.created_at
		 FROM issue_comments c
		 JOIN users u ON u.id = c.author_id
		 WHERE c.issue_id = ?
		 ORDER BY c.created_at
		 LIMIT ? OFFSET ?`, issueID, limit, offset)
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

func (s *SQLiteDB) DeleteIssueComment(ctx context.Context, commentID, authorID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM issue_comments WHERE id = ? AND author_id = ?`, commentID, authorID)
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

func (s *SQLiteDB) CreateNotification(ctx context.Context, n *models.Notification) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO notifications (
			 user_id, actor_id, type, title, body, resource_path, repo_id, pr_id, issue_id, read_at
		 ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.UserID, n.ActorID, n.Type, n.Title, n.Body, n.ResourcePath, n.RepoID, n.PRID, n.IssueID, n.ReadAt)
	if err != nil {
		return err
	}
	n.ID, _ = res.LastInsertId()
	return s.db.QueryRowContext(ctx, `SELECT created_at FROM notifications WHERE id = ?`, n.ID).Scan(&n.CreatedAt)
}

func (s *SQLiteDB) ListNotifications(ctx context.Context, userID int64, unreadOnly bool) ([]models.Notification, error) {
	return s.ListNotificationsPage(ctx, userID, unreadOnly, 1<<30, 0)
}

func (s *SQLiteDB) ListNotificationsPage(ctx context.Context, userID int64, unreadOnly bool, limit, offset int) ([]models.Notification, error) {
	query := `SELECT n.id, n.user_id, n.actor_id, a.username, n.type, n.title, n.body, n.resource_path, n.repo_id, n.pr_id, n.issue_id, n.read_at, n.created_at
		 FROM notifications n
		 JOIN users a ON a.id = n.actor_id
		 WHERE n.user_id = ?`
	args := []any{userID}
	if unreadOnly {
		query += ` AND n.read_at IS NULL`
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query += ` ORDER BY n.created_at DESC, n.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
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

func (s *SQLiteDB) CountUnreadNotifications(ctx context.Context, userID int64) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND read_at IS NULL`,
		userID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLiteDB) MarkNotificationRead(ctx context.Context, id, userID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE notifications SET read_at = CURRENT_TIMESTAMP WHERE id = ? AND user_id = ? AND read_at IS NULL`,
		id, userID)
	return err
}

func (s *SQLiteDB) MarkAllNotificationsRead(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE notifications SET read_at = CURRENT_TIMESTAMP WHERE user_id = ? AND read_at IS NULL`,
		userID)
	return err
}
