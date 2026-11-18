package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/pressly/goose/v3"

	"gridassets/migrations"
)

// Migrate applies the embedded SQL migrations using goose against the given
// database handle (the Store's underlying pgx-backed *sql.DB from SQLDB).
// Goose tracks applied versions in its own goose_db_version table and runs each
// migration inside a transaction, so a failure leaves the database at the last
// fully-applied version. Migrations live in the migrations package and follow
// goose's `NNNN_name.sql` + `-- +goose Up/Down` convention.
func Migrate(ctx context.Context, db *sql.DB) error {
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("setting goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		return fmt.Errorf("applying migrations: %w", err)
	}
	return nil
}
