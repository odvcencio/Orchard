package database

import (
	"context"
	"database/sql"

	"github.com/odvcencio/orchard/internal/migrate"
)

// runMigrations is a thin shim that translates the internal versionedMigration
// slice into migrate.Migration values and delegates to migrate.Run.
//
// Keeping this shim avoids touching every Migrate() call site while moving the
// advisory-lock and version-tracking logic into the shared migrate package.
func runMigrations(ctx context.Context, db *sql.DB, driver string, ms []versionedMigration) error {
	out := make([]migrate.Migration, len(ms))
	for i, m := range ms {
		out[i] = migrate.Migration{
			Version: m.Version,
			Name:    m.Name,
			Apply:   m.Apply,
		}
	}
	return migrate.Run(ctx, db, driver, out)
}

// versionedMigration is the internal representation used by SQLiteDB and
// PostgresDB.Migrate methods. The Apply callback receives an open transaction.
type versionedMigration struct {
	Version int
	Name    string
	Apply   func(context.Context, *sql.Tx) error
}
