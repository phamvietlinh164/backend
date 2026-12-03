# Grid Asset Management — Backend API

A Go HTTP API that ingests master grid-asset CSV files, validates them against the
domain rules, stores accepted records in PostgreSQL, and serves the resulting
substation → equipment hierarchy for search and traversal.

- **Backend:** Go — gin (HTTP), GORM over PostgreSQL (pgx driver), goose (migrations)
- **Database:** PostgreSQL 16
- **Frontend:** React + TypeScript in a **separate repository** (`../frontend`)

> See [`ARCHITECTURE.md`](ARCHITECTURE.md) for the design & trade-off note,
> [`AI_JOURNAL.md`](AI_JOURNAL.md) for the agentic-development log, and
> [`KNOWN_LIMITATIONS.md`](KNOWN_LIMITATIONS.md) for what is deliberately left out.

---

## Quick start

### db + backend (Docker — recommended)

This repo ships a `docker-compose.yml` that runs the database and this API (the
frontend is run separately with `npm run dev`). From the root of this repo:

```bash
docker compose up --build         # db + backend; API on http://localhost:8080/api
# in another terminal, for the UI (in the separate frontend repo):
npm run dev                       # SPA on http://localhost:5173
```

On first start the backend applies its migrations and comes up with an **empty
database**. Load the supplied data through the app: open the UI and **upload
`grid_assets.csv`** (or `POST /api/imports`). The import validates before it
persists — of the 222 sample rows in `testdata/grid_assets.csv`, 205 are valid and
the 17 crafted bad rows are rejected with reasons. To import without the UI:

```bash
curl -F file=@testdata/grid_assets.csv http://localhost:8080/api/imports
```

Optional: to auto-seed on startup instead, set `SEED_FILE` (see
[Backend only](#backend-only-no-full-stack) and the env table); it runs only when
the table is empty, so restarts stay idempotent.

> **Port already in use?** If you see a `port is already allocated` / `address
> already in use` error, the host's `8080` (API) or `5432` (db) is taken. Remap
> them with `BACKEND_PORT` / `DB_PORT`:
>
> ```bash
> BACKEND_PORT=8081 DB_PORT=5433 docker compose up --build
> ```
>
> If you change `BACKEND_PORT`, start the frontend with a matching proxy target —
> `VITE_API_TARGET=http://localhost:8081 npm run dev` (see the frontend repo's
> README), otherwise its `/api` calls won't reach the API.

### Backend only (no full stack)

```bash
# 1. PostgreSQL
docker run --rm -d --name gridpg -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=gridassets -p 5432:5432 postgres:16-alpine

# 2. Backend (migrates on startup; optional SEED_FILE)
DATABASE_URL="postgres://postgres:postgres@localhost:5432/gridassets?sslmode=disable" \
  SEED_FILE=testdata/grid_assets.csv \
  go run ./cmd/server          # listens on :8080
```

**Prerequisites for local runs:** Go 1.27+ and a reachable PostgreSQL.

---

## Validation rules

A row is **accepted** only if all of the following hold (order in the file is
irrelevant — a child may appear before its parent):

| Rule | Example rejection message |
| --- | --- |
| `asset_id`, `asset_type`, `asset_name` are required | `asset_name is required` |
| `asset_id` is unique within the file and absent from the DB | `duplicate asset_id "SS-1" within the file` / `asset_id "SS-1" already exists in the database` |
| `asset_type` is supported | `unsupported asset_type "GENERATOR"` |
| `operational_status` is supported when present | `unsupported operational_status "BROKEN"` |
| numeric/date fields parse; `rating_kva >= 0` | `rating_kva cannot be negative` / `commissioned_date "2026-13-41" is not a valid date` |
| a `SUBSTATION` has no parent; every other type requires one | `a SUBSTATION cannot have a parent` |
| the parent exists in the file or the DB | `parent "SWB-404" not found in file or database` |
| no self-parenting and no cycles | `an asset cannot be its own parent` / `parent cycle detected involving "SWB-CY-A"` |
| the parent type is permitted and the chain resolves to a substation | `invalid hierarchy: SWITCHBOARD_PANEL cannot be a child of SUBSTATION` |

**Import strategy — partial import.** Valid rows are committed in a single
transaction; invalid rows are reported and skipped. Rejecting a parent
**cascades** to its orphaned descendants so the stored tree is never broken. See
[`ARCHITECTURE.md`](ARCHITECTURE.md#import-strategy-partial-import-with-cascade-rejection).

### Permitted hierarchy

```
SUBSTATION  (root)
├── TRANSFORMER
├── LV_BOARD
└── SWITCHBOARD
    └── SWITCHBOARD_PANEL
```

Supported statuses: `IN_SERVICE`, `MAINTENANCE`, `OUT_OF_SERVICE`.

---

## API

Base path `/api`. All responses are JSON; errors are `{"error": "..."}`.

| Method & path | Purpose |
| --- | --- |
| `GET  /api/health` | Liveness + stored asset count |
| `POST /api/imports` | Upload & import a CSV (multipart field `file`) |
| `GET  /api/assets/roots` | All substations (tree roots) |
| `GET  /api/assets/search?q=&type=` | Exact/partial search by id or name, optional type |
| `GET  /api/assets/{id}` | Asset details + descendant counts by type |
| `GET  /api/assets/{id}/children` | Immediate children |
| `GET  /api/assets/{id}/ancestors` | Ancestor chain, root first |

```bash
curl -F "file=@testdata/grid_assets.csv" http://localhost:8080/api/imports
curl "http://localhost:8080/api/assets/search?q=panel&type=SWITCHBOARD_PANEL"
curl http://localhost:8080/api/assets/SS-001
curl http://localhost:8080/api/assets/PNL-001-1-01/ancestors
```

---

## Running tests

Unit tests (no infrastructure) cover the import/validation and hierarchy logic —
the most important behaviours:

```bash
go test ./...
go vet ./... && gofmt -l .
```

Store and API **integration** tests run against a real PostgreSQL. They are
skipped unless `TEST_DATABASE_URL` is set, so `go test ./...` is always green
without infra:

```bash
docker run --rm -d --name pg-test -e POSTGRES_PASSWORD=postgres -p 5433:5432 postgres:16-alpine
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5433/postgres?sslmode=disable" go test ./...
```

This repo's `Makefile` wraps these: `make backend-test`, `make itest`.

---

## Configuration (environment variables)

| Variable | Default | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | `postgres://postgres:postgres@localhost:5432/gridassets?sslmode=disable` | PostgreSQL connection |
| `PORT` | `8080` | HTTP listen port |
| `SEED_FILE` | *(unset — no seeding)* | CSV to seed from when the table is empty |

---

## Project layout

```
.
├── cmd/server/            # main: config, migrate, seed, serve
├── internal/
│   ├── domain/            # types, enums, permitted-hierarchy rules
│   ├── importer/          # CSV parse + validation pipeline (+ unit tests)
│   ├── store/             # GORM store, recursive-CTE traversal (+ tests)
│   └── api/               # HTTP handlers, routing, middleware (+ tests)
├── migrations/            # embedded SQL migrations
└── testdata/              # sample CSV used by the golden test & seed
```

See [`CLAUDE.md`](CLAUDE.md) for repository conventions and the definition of done.
