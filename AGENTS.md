# Backend — Grid Asset Management API

Go HTTP API that imports/validates grid-asset CSVs into PostgreSQL and serves the
substation→equipment hierarchy. Part of the `test_eastgate` take-home; the React
frontend lives in a **separate repository** (`../frontend`).

## Architecture (where things live)

- `internal/domain` — dependency-free business rules (permitted hierarchy,
  supported enums, required-parent logic). Put new rules here, not in handlers/SQL.
- `internal/importer` — pure CSV parse + validation pipeline (field rules,
  uniqueness, parent resolution, cascade rejection, cycle detection). No DB/HTTP
  imports. Must stay exhaustively unit-testable.
- `internal/store` — persistence via **GORM** (`gorm.io/gorm` +
  `gorm.io/driver/postgres`). An `assetModel` maps the table; `domain.Asset` stays
  persistence-free. Recursive CTEs for ancestors/subtree counts are raw SQL
  (`db.Raw`); `DEFERRABLE` self-FK for order-independent inserts.
- `internal/api` — thin HTTP layer on **gin**: decode, validate input, map errors
  to status codes, serialize. `NewServer(...).Handler()` still returns an
  `http.Handler`, so routes and JSON shapes stay framework-agnostic to callers.
- `cmd/server` — config, migrate, optional seed, serve (graceful shutdown).
- `migrations/` — embedded SQL, applied on startup via **goose**
  (`goose_db_version` ledger; files carry `-- +goose Up/Down`).

## Commands

```bash
go run ./cmd/server      # needs DATABASE_URL; optional SEED_FILE
go test ./...            # unit tests (no infra)
go vet ./... && gofmt -l .
# integration tests (store + api) need a Postgres:
TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5433/postgres?sslmode=disable" go test ./...
```

The db + this API run from the root of this repo via `docker compose up --build`;
the frontend is run separately with `npm run dev` (see the `frontend` repo).

## Constraints / house rules

- **Order independence is sacred** — a child may appear before its parent in a
  CSV. Keep the unit test for it green.
- **Integrity over convenience** — never persist a row whose parent chain doesn't
  resolve to a SUBSTATION; rejections cascade to orphaned descendants.
- Accepted rows for one upload are committed **atomically**; a persistence failure
  commits nothing.
- Integration tests must stay **skippable** without a database (`TEST_DATABASE_URL`).
- Backend stack: **gin** (HTTP), **GORM** over PostgreSQL (pgx driver), **goose**
  (migrations). Keep dependencies minimal and justify any new module.

## Definition of done

1. `go test ./...` and `go vet ./...` pass; `gofmt` clean.
2. New behaviour covered at the lowest layer (prefer `importer`/`domain` unit tests).
3. New validation rules reflected in `domain` + importer tests.
4. API changes reflected in handlers and this repo's `README.md` (API table).

## GitNexus

This repo is indexed by GitNexus (managed section below). Run impact analysis
before editing a symbol; re-run `node .gitnexus/run.cjs analyze` after major
changes. See `.claude/skills/gitnexus-*` and the project skills in
`.claude/skills/` (`run-backend`, `backend-tests`, `db-migrations`).

<!-- gitnexus:start -->
# GitNexus — Code Intelligence

This project is indexed by GitNexus as **backend** (219 symbols, 701 relationships, 20 execution flows).

> Index stale? Run `node .gitnexus/run.cjs analyze --index-only` from the project root — it auto-selects an available runner. No `.gitnexus/run.cjs` yet? Bootstrap with `npx`, `bunx`, or `pnpm dlx` — e.g. `bunx gitnexus@latest analyze` (npm 11 npx crash; #1939).

## Always Do

- **MUST run impact before editing.** Use `impact({target: "symbolName", direction: "upstream"})` or `node .gitnexus/run.cjs impact "symbolName" --direction upstream --repo .`; report callers, processes, and risk. Never substitute grep for graph analysis.
- **MUST analyze graph changes before committing.** Use `detect_changes({scope: "all"})` (MCP) or `node .gitnexus/run.cjs detect-changes --scope all --repo .` (CLI fallback). `partial: true` or `truncated: true` is not a clean check — a zero means unseen, not unaffected; re-run it. For regression review: `detect_changes({scope: "compare", base_ref: "main"})` or `node .gitnexus/run.cjs detect-changes --scope compare --base-ref "main" --repo .`.
- MUST warn on HIGH/CRITICAL `risk` pre-edit; never use `riskSharedAxes` to waive a HIGH/CRITICAL `risk` warning. Compare File/symbol: MCP File omits axes; Graph-RAG expands File.
- **MUST treat `risk: UNKNOWN` as unresolved, not as low.** An empty caller set is not evidence the symbol is unused — it can also mean the callers are not resolvable by the index (plain-object property access, dynamic dispatch, cross-language calls). `impact` pairs `UNKNOWN` with a `riskNote` saying so. Confirm with a text search before treating the symbol as safe to change or delete; do not proceed on the strength of a zero.
- **MUST use `query({search_query: "concept"})` for concepts/flows, `context({name: "symbolName"})` for a named symbol, or `impact` for blast radius, on read-only callers, dependencies, imports, or execution flow.** Graph first; text search only for empty/`UNKNOWN`/literals.
- For security review, `explain({target: "fileOrSymbol"})` lists taint findings (source→sink flows; needs `analyze --pdg`).

## Never Do

- NEVER edit a function, class, or method before MCP/CLI impact analysis.
- NEVER ignore HIGH or CRITICAL risk warnings from impact analysis, and never read `UNKNOWN` as an all-clear — it means the walk could not answer, which is the one verdict that requires confirming by other means.
- NEVER rename symbols with find-and-replace — use `rename` which understands the call graph.
- NEVER commit before MCP/CLI graph change analysis.

## Resources

| Resource | Use for |
| --- | --- |
| `gitnexus://repo/backend/context` | Codebase overview, check index freshness |
| `gitnexus://repo/backend/clusters` | All functional areas |
| `gitnexus://repo/backend/processes` | All execution flows |
| `gitnexus://repo/backend/process/{name}` | Step-by-step execution trace |

## CLI

| Task | Read this skill file |
| --- | --- |
| Understand architecture / "How does X work?" | `.claude/skills/gitnexus-exploring/SKILL.md` |
| Blast radius / "What breaks if I change X?" | `.claude/skills/gitnexus-impact-analysis/SKILL.md` |
| Trace bugs / "Why is X failing?" | `.claude/skills/gitnexus-debugging/SKILL.md` |
| Rename / extract / split / refactor | `.claude/skills/gitnexus-refactoring/SKILL.md` |
| Tools, resources, schema reference | `.claude/skills/gitnexus-guide/SKILL.md` |
| Index, status, clean, wiki CLI commands | `.claude/skills/gitnexus-cli/SKILL.md` |

<!-- gitnexus:end -->
