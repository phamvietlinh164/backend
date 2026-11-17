---
name: db-migrations
description: Add or change the PostgreSQL schema via the embedded SQL migrations. Use when asked to alter the schema, add a table/column/index, or adjust constraints.
---

# Database migrations

Migrations are plain SQL files in `migrations/`, embedded into the binary
(`migrations/embed.go` → `//go:embed *.sql`) and applied on startup by
`internal/store/migrate.go`, tracked in a `schema_migrations` ledger. They run in
**lexicographic filename order**, each in its own transaction.

## Add a migration

1. Create `migrations/NNNN_short_description.sql` with the next zero-padded number
   (current highest is `0001_init.sql`).
2. Write forward-only SQL. Multiple statements per file are fine (the runner uses
   the simple protocol for argument-less SQL).
3. Keep invariants in the schema where possible — e.g. the existing
   `substation_has_no_parent` / `not_self_parent` CHECKs and the `DEFERRABLE
   INITIALLY DEFERRED` self-FK that makes order-independent import possible.
4. Apply by restarting the server (`go run ./cmd/server`) or `docker compose up`.

## Conventions

- Enum values (`asset_type`, `operational_status`) belong in the DB enums; adding
  a value also means updating `internal/domain` + importer tests.
- Index the hot paths: `parent_asset_id` (children/descent), `asset_type`
  (filtered search), and the `pg_trgm` GIN indexes for partial search.
- There are no down-migrations (out of scope); to reset locally use
  `docker compose down -v`.
- After a schema change, run `go test ./...` with `TEST_DATABASE_URL` set.
