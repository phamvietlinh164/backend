# Backend architecture & trade-off note

Design and trade-offs for the Go API. The React frontend lives in a **separate
repository** (`../frontend`) and has its own architecture note; this document
covers the server, validation, persistence and data model only.

## Overview

```
cmd/server ─▶ api ─▶ store ─▶ PostgreSQL
                └──▶ importer ─▶ domain ◀── store, api
```

The Go service is a thin HTTP layer over two cohesive packages — `importer`
(pure validation) and `store` (persistence) — sharing a dependency-free `domain`
package that encodes the business rules. The browser never talks to the service
directly: it calls the relative `/api` base, which Vite's dev proxy (local) or
CloudFront (S3 deploy) routes to this service — see the frontend's architecture
note.

Separation of concerns is deliberate but not over-abstracted: there are no
repository interfaces or service layers beyond what the code actually needs. The
`importer` has **no database or HTTP dependency**, which is what makes the
validation rules fast and exhaustive to unit-test.

## Key decisions & trade-offs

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

## Deployment

The service runs as a small, stateless container (the only state is PostgreSQL).

- **Docker Compose (local / demo).** It runs as one of two services (db + this
  API). It migrates on startup; the database starts empty and is populated via the
  upload endpoint (an optional `SEED_FILE` auto-seeds from a CSV when empty). The frontend is
  run separately with `npm run dev`, and Vite's dev server proxies `/api` to this
  API on `localhost:8080`.
- **Production.** The same image runs behind an ALB or API Gateway with a managed
  Postgres. When the frontend is hosted statically on S3 + CloudFront, a
  CloudFront `/api/*` behavior targets this backend origin, so the browser keeps
  calling the relative `/api` base with no CORS — see
  [`../frontend/ARCHITECTURE.md`](../frontend/ARCHITECTURE.md#deployment-topology).

## What I'd do next

See [`KNOWN_LIMITATIONS.md`](KNOWN_LIMITATIONS.md). The highest-value backend
steps are streaming/batched ingestion with `COPY` for very large files and
server-side pagination of children for wide substations.
