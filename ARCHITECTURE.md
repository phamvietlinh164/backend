# Backend architecture & trade-off note

Design and trade-offs for the Go API. The React frontend lives in a **separate
repository** (`../frontend`) and has its own architecture note; this document
covers the server, validation, persistence and data model only.

## Architecture

When deployed, the system is a simple three-tier chain: an **nginx** web server
acts as the gateway in front of the backend, the **Go API** runs as a stateless
service on **AWS ECS**, and all state lives in **PostgreSQL** behind it.

```
                  ┌──────────────┐        ┌─────────────────────┐        ┌───────────────┐
  Client ────────▶│    nginx     │───────▶│   Backend (Go API)  │───────▶│  PostgreSQL   │
  (browser)       │   gateway    │  /api  │   AWS ECS (Fargate) │  SQL   │   (managed)   │
                  │ reverse proxy│        │  stateless task(s)  │        │   (RDS)       │
                  └──────────────┘        └─────────────────────┘        └───────────────┘
```

- **nginx (gateway).** The single public entry point. It terminates TLS, serves
  the static frontend assets, and reverse-proxies `/api/*` to the backend — so the
  browser only ever calls the relative `/api` base and there is no CORS.
- **Backend — Go API on AWS ECS.** Runs as a small, **stateless** container task
  (ECS/Fargate), so it scales horizontally behind the gateway and any task can
  serve any request. It migrates the schema on startup (goose) and is a thin HTTP
  layer (gin) over two cohesive packages — `importer` (pure validation) and
  `store` (persistence) — sharing a dependency-free `domain` package that encodes
  the business rules. The `importer` has **no database or HTTP dependency**, which
  is what keeps the validation rules fast and exhaustive to unit-test.
- **PostgreSQL.** The only stateful component (managed, e.g. RDS). It holds the
  substation→equipment hierarchy and enforces integrity at the DB boundary (enum
  types, `CHECK` constraints, a deferrable self-referencing FK).

Separation of concerns is deliberate but not over-abstracted: there are no
repository interfaces or service layers beyond what the code actually needs.

## Trade-off

### Import strategy: partial import with cascade rejection

The assignment allows all-or-nothing or partial import. I chose **partial
import** because:

- The supplied dataset deliberately mixes ~205 valid rows with 17 crafted bad
  rows. All-or-nothing would import **zero** rows until the file is hand-cleaned,
  which is a poor operator experience for a data-onboarding tool.
- The results screen (total / imported / rejected, per-row reasons) is far more
  informative when good rows actually land.

To keep partial import **safe**, a rejection **cascades**: if a parent row is
rejected, its orphaned descendants are rejected too (iterated to a fixpoint), so
the persisted tree can never contain a dangling subtree. The accepted set is
written in **one transaction** — if persistence fails, nothing is committed
(`committed: false`, `imported: 0`), so a single upload is never left half-done.

**Trade-off:** a parent fixed in a later upload won't retroactively "adopt"
rows rejected earlier — the operator re-uploads the corrected rows. This keeps
each import self-contained and predictable.

### Insert-only imports; existing IDs are rejected

Editing/deleting assets is out of scope, so import is **insert-only**. An
`asset_id` already in the database is reported as a rejection
(`asset_id "…" already exists`) rather than silently updated. This makes
re-running the same file safe and its outcome obvious. (An upsert mode would be a
small, well-isolated change if requirements grew.)

### Order independence via a deferrable foreign key

CSV row order must not affect validity. Two mechanisms guarantee this:

1. **Validation** builds the full candidate set first, then resolves parents
   against *both* the file and the DB — so a child before its parent is fine.
2. **Persistence** uses a `DEFERRABLE INITIALLY DEFERRED` self-referencing FK, so
   parents and children can be inserted in any order within the transaction; the
   FK is checked once at `COMMIT`.

### Cycle detection runs before type checking

A real parent cycle is reported as a *cycle* (clearer) rather than as an
"invalid hierarchy" message. Because the permitted hierarchy is a strict DAG by
type, a type-valid cycle is actually impossible, so cycle detection is also a
defense-in-depth net. The candidate graph is *functional* (each node has ≤1
parent), so cycles are found by walking each chain — `O(n)`.

### Data model

- Enum types (`asset_type`, `operational_status`) reject bad values at the DB
  boundary, not just in application code.
- A single self-referencing `assets` table models the whole tree — the natural
  relational representation for an adjacency hierarchy of this size.
- `CHECK` constraints encode "substation has no parent / others must", and
  "no self-parent", so the invariants hold even outside the import path.
- Traversal uses **recursive CTEs** (`ancestors`, subtree counts) rather than
  application-side recursion — one round-trip, index-assisted.

### Indexing & search

- `idx_assets_parent` for children lookups and recursive descent.
- `idx_assets_type` for type-filtered search.
- `pg_trgm` GIN indexes on `asset_id` and `asset_name` so case-insensitive
  partial (`ILIKE '%q%'`) search stays index-friendly. Exact matches are ranked
  first. A full-text engine is explicitly out of scope.
