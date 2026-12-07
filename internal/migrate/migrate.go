// Package migrate provides a versioned SQL migration runner with advisory
// locking support for PostgreSQL and graceful fallback for SQLite.
package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Migration describes a single versioned schema change.
//
// Either SQL or Apply must be set. If Apply is non-nil it is called inside a
// transaction and SQL is ignored. If only SQL is set, the SQL string is
// executed inside a transaction.
type Migration struct {
	Version int
	Name    string
	// SQL is a plain SQL string executed inside a transaction.
	// Ignored when Apply is non-nil.
	SQL   string
	Apply func(ctx context.Context, tx *sql.Tx) error
}

// migrationAdvisoryLockID is a fixed hash used for pg_advisory_lock to
// prevent concurrent migration runs across replicas.
const migrationAdvisoryLockID = 7_299_143_810 // arbitrary stable int

// Run applies pending migrations to db in version order.
//
// driver must be "postgres" or "sqlite" (or any non-postgres value). It
// selects the correct SQL placeholder style and schema_migrations DDL. The
// schema_migrations table is created automatically if absent. Advisory
// locking is attempted for PostgreSQL; SQLite ignores it gracefully.
func Run(ctx context.Context, db *sql.DB, driver string, migrations []Migration) error {
	ensureSQL, insertSQL := sqlForDriver(driver)

	// Pin a single database connection so the PostgreSQL session-level advisory
	// lock, schema_migrations creation, and migration transactions all execute
	// on the same session and pg_advisory_unlock always releases the right lock.
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Close()

	// Acquire session-level advisory lock BEFORE creating schema_migrations so
	// concurrent replicas cannot race on CREATE TABLE IF NOT EXISTS or DDL.
	if _, err := conn.ExecContext(ctx,
		`SELECT pg_advisory_lock($1)`, migrationAdvisoryLockID); err != nil {
		// Non-postgres backends (SQLite) don't support advisory locks — skip.
		if !isUnsupportedFunctionError(err) {
			return fmt.Errorf("acquire migration lock: %w", err)
		}
	} else {
		defer conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, migrationAdvisoryLockID) //nolint:errcheck
	}

	if _, err := conn.ExecContext(ctx, ensureSQL); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	applied, err := loadApplied(ctx, conn)
	if err != nil {
		return err
	}

	for _, m := range migrations {
		if _, ok := applied[m.Version]; ok {
			continue
		}

		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", m.Version, err)
		}

		if err := applyMigration(ctx, tx, m); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := tx.ExecContext(ctx, insertSQL, m.Version, m.Name); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d (%s): %w", m.Version, m.Name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d (%s): %w", m.Version, m.Name, err)
		}
	}

	return nil
}

func applyMigration(ctx context.Context, tx *sql.Tx, m Migration) error {
	if m.Apply != nil {
		return m.Apply(ctx, tx)
	}
	_, err := tx.ExecContext(ctx, m.SQL)
	return err
}

func loadApplied(ctx context.Context, conn *sql.Conn) (map[int]struct{}, error) {
	rows, err := conn.QueryContext(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("list applied migrations: %w", err)
	}
	defer rows.Close()

	applied := make(map[int]struct{})
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		applied[version] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate applied migrations: %w", err)
	}
	return applied, nil
}

func sqlForDriver(driver string) (ensureSQL, insertSQL string) {
	if driver == "postgres" {
		return postgresEnsureSQL, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`
	}
	return sqliteEnsureSQL, `INSERT INTO schema_migrations (version, name) VALUES (?, ?)`
}

const postgresEnsureSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version BIGINT PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
);`

const sqliteEnsureSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);`

// isUnsupportedFunctionError returns true if the error indicates the SQL
// function does not exist (e.g., pg_advisory_lock on SQLite).
func isUnsupportedFunctionError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such function") || // SQLite
		strings.Contains(msg, "unknown function") // fallback
}
