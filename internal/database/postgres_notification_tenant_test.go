package database

import (
	"context"
	"database/sql"
	"testing"

	"github.com/odvcencio/orchard/internal/models"
)

func setupPostgresNotificationTenantTestDB(t *testing.T) *PostgresDB {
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
			email TEXT NOT NULL DEFAULT '',
			password_hash TEXT NOT NULL DEFAULT '',
			is_admin BOOLEAN NOT NULL DEFAULT FALSE,
			email_verified BOOLEAN NOT NULL DEFAULT FALSE,
			email_verified_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			tenant_id TEXT NOT NULL
		)`,
		`CREATE TABLE notifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			actor_id INTEGER NOT NULL,
			type TEXT NOT NULL,
			title TEXT NOT NULL,
			body TEXT NOT NULL DEFAULT '',
			resource_path TEXT NOT NULL DEFAULT '',
			repo_id INTEGER,
			pr_id INTEGER,
			issue_id INTEGER,
			read_at DATETIME,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			tenant_id TEXT NOT NULL
		)`,
	}
	for _, stmt := range schema {
		if _, err := sqlDB.Exec(stmt); err != nil {
			t.Fatalf("exec schema statement: %v", err)
		}
	}

	return &PostgresDB{db: sqlDB}
}

func TestPostgresNotificationTenantIsolation(t *testing.T) {
	db := setupPostgresNotificationTenantTestDB(t)

	if _, err := db.db.Exec(`
		INSERT INTO users (id, username, tenant_id)
		VALUES (1, 'alice', 'tenant-a'),
		       (2, 'bob', 'tenant-a')
	`); err != nil {
		t.Fatalf("seed users: %v", err)
	}
	if _, err := db.db.Exec(`
		INSERT INTO notifications (id, user_id, actor_id, type, title, tenant_id)
		VALUES (11, 1, 2, 'pull_request.opened', 'Cross-tenant', 'tenant-b')
	`); err != nil {
		t.Fatalf("seed inconsistent notifications row: %v", err)
	}

	notifications, err := db.ListNotifications(WithTenantID(context.Background(), "tenant-a"), 1, false)
	if err != nil {
		t.Fatalf("ListNotifications: %v", err)
	}
	if len(notifications) != 0 {
		t.Fatalf("ListNotifications() length = %d, want 0", len(notifications))
	}

	count, err := db.CountUnreadNotifications(WithTenantID(context.Background(), "tenant-a"), 1)
	if err != nil {
		t.Fatalf("CountUnreadNotifications: %v", err)
	}
	if count != 0 {
		t.Fatalf("CountUnreadNotifications() = %d, want 0", count)
	}

	if err := db.MarkNotificationRead(WithTenantID(context.Background(), "tenant-a"), 11, 1); err != nil {
		t.Fatalf("MarkNotificationRead: %v", err)
	}

	var readAt sql.NullTime
	if err := db.db.QueryRow(`SELECT read_at FROM notifications WHERE id = $1`, 11).Scan(&readAt); err != nil {
		t.Fatalf("query notifications.read_at: %v", err)
	}
	if readAt.Valid {
		t.Fatal("read_at was updated for a cross-tenant notification row")
	}

	n := &models.Notification{
		UserID:       1,
		ActorID:      2,
		Type:         "pull_request.opened",
		Title:        "Opened",
		Body:         "body",
		ResourcePath: "/alice/repo/pulls/1",
	}
	if err := db.CreateNotification(WithTenantID(context.Background(), "tenant-a"), n); err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}

	var tenantID string
	if err := db.db.QueryRow(`SELECT tenant_id FROM notifications WHERE id = $1`, n.ID).Scan(&tenantID); err != nil {
		t.Fatalf("query notifications tenant_id: %v", err)
	}
	if tenantID != "tenant-a" {
		t.Fatalf("tenant_id = %q, want %q", tenantID, "tenant-a")
	}
}
