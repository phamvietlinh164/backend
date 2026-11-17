package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
	"github.com/pressly/goose/v3"

	"gridassets/migrations"
)

// Migrate applies the embedded SQL migrations using goose. Goose tracks applied
// versions in its own goose_db_version table and runs each migration inside a
// transaction, so a failure leaves the database at the last fully-applied
// version. Migrations live in the migrations package and follow goose's
// `NNNN_name.sql` + `-- +goose Up/Down` convention.
//
// The signature keeps a *pgxpool.Pool for callers, but goose needs a
// database/sql handle: we open a short-lived *sql.DB over the same DSN (via the
// pgx stdlib driver) and close it when done, leaving the pool untouched.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	dsn := pool.Config().ConnString()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("opening migration connection: %w", err)
	}
	defer db.Close()

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("setting goose dialect: %w", err)
	}

	if err := goose.UpContext(ctx, db, "."); err != nil {
		return fmt.Errorf("applying migrations: %w", err)
	}
	return nil
}
