-- name: GetMaxIssueNumber :one
SELECT COALESCE(MAX(number), 0)
FROM issues
WHERE repo_id = $1 AND tenant_id = $2;

-- name: CreateIssue :one
INSERT INTO issues (repo_id, number, title, body, state, author_id, tenant_id)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, created_at;

-- name: GetIssue :one
SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id,
       u.username AS author_name, i.created_at, i.closed_at
FROM issues i
JOIN users u ON u.id = i.author_id AND u.tenant_id = i.tenant_id
WHERE i.repo_id = $1 AND i.number = $2 AND i.tenant_id = $3;

-- name: ListIssuesPage :many
SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id,
       u.username AS author_name, i.created_at, i.closed_at
FROM issues i
JOIN users u ON u.id = i.author_id AND u.tenant_id = i.tenant_id
WHERE i.repo_id = $1 AND i.tenant_id = $2
ORDER BY i.number DESC
LIMIT $3 OFFSET $4;

-- name: ListIssuesByStatePage :many
SELECT i.id, i.repo_id, i.number, i.title, i.body, i.state, i.author_id,
       u.username AS author_name, i.created_at, i.closed_at
FROM issues i
JOIN users u ON u.id = i.author_id AND u.tenant_id = i.tenant_id
WHERE i.repo_id = $1 AND i.tenant_id = $2 AND i.state = $3
ORDER BY i.number DESC
LIMIT $4 OFFSET $5;

-- name: UpdateIssue :exec
UPDATE issues
SET title = $1, body = $2, state = $3, closed_at = $4
WHERE id = $5 AND tenant_id = $6;

-- name: CreateIssueComment :one
INSERT INTO issue_comments (issue_id, author_id, body, tenant_id)
VALUES ($1, $2, $3, $4)
RETURNING id, created_at;

-- name: ListIssueCommentsPage :many
SELECT c.id, c.issue_id, c.author_id, u.username AS author_name, c.body, c.created_at
FROM issue_comments c
JOIN users u ON u.id = c.author_id AND u.tenant_id = c.tenant_id
WHERE c.issue_id = $1 AND c.tenant_id = $2
ORDER BY c.created_at
LIMIT $3 OFFSET $4;

-- name: DeleteIssueComment :execrows
DELETE FROM issue_comments
WHERE id = $1 AND author_id = $2 AND tenant_id = $3;

-- name: CreateNotification :one
INSERT INTO notifications (
    user_id, actor_id, type, title, body, resource_path, repo_id, pr_id, issue_id, read_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING id, created_at;

-- name: ListNotificationsPage :many
SELECT n.id, n.user_id, n.actor_id, a.username AS actor_name, n.type, n.title, n.body,
       n.resource_path, n.repo_id, n.pr_id, n.issue_id, n.read_at, n.created_at
FROM notifications n
JOIN users a ON a.id = n.actor_id
WHERE n.user_id = $1
ORDER BY n.created_at DESC, n.id DESC
LIMIT $2 OFFSET $3;

-- name: ListUnreadNotificationsPage :many
SELECT n.id, n.user_id, n.actor_id, a.username AS actor_name, n.type, n.title, n.body,
       n.resource_path, n.repo_id, n.pr_id, n.issue_id, n.read_at, n.created_at
FROM notifications n
JOIN users a ON a.id = n.actor_id
WHERE n.user_id = $1 AND n.read_at IS NULL
ORDER BY n.created_at DESC, n.id DESC
LIMIT $2 OFFSET $3;

-- name: CountUnreadNotifications :one
SELECT COUNT(*) FROM notifications
WHERE user_id = $1 AND read_at IS NULL;

-- name: MarkNotificationRead :exec
UPDATE notifications
SET read_at = NOW()
WHERE id = $1 AND user_id = $2 AND read_at IS NULL;

-- name: MarkAllNotificationsRead :exec
UPDATE notifications
SET read_at = NOW()
WHERE user_id = $1 AND read_at IS NULL;
