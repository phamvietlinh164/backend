---
name: backend-tests
description: Run and write the Go backend tests — unit tests (no infra) and DB-gated store/API integration tests. Use when asked to test the backend, add coverage, or diagnose a failing test.
---

# Backend tests

## Run

```bash
# Unit tests — no infrastructure. Covers the importer/validation + hierarchy logic.
go test ./...
go vet ./... && gofmt -l .        # must be clean

# Integration tests (store + api) — need a Postgres. Skipped unless the env var is set.
docker run --rm -d --name pg-test -e POSTGRES_PASSWORD=postgres -p 5433:5432 postgres:16-alpine
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5433/postgres?sslmode=disable" go test ./...
```

## Layout

- `internal/importer/importer_test.go` — one test per validation rule, plus
  order-independence and cascade rejection.
- `internal/importer/golden_test.go` — runs the real `testdata/grid_assets.csv`
  and asserts exactly which rows are rejected (17) vs accepted (205).
- `internal/store/store_test.go`, `internal/api/api_test.go` — DB-gated
  (`TEST_DATABASE_URL`); they `TRUNCATE assets` and seed their own fixtures.

## Rules when adding tests

- Prefer the lowest layer: new validation behaviour → `domain`/`importer` unit test.
- Keep integration tests **skippable** without `TEST_DATABASE_URL` so `go test ./...`
  is always green in CI without infrastructure.
- Never weaken the order-independence or cascade tests.
