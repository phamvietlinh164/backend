# Known limitations — backend

Honest list of what the Go API deliberately does not do, what is simplified, and
what I would implement next. The frontend has its own list in
[`../frontend/KNOWN_LIMITATIONS.md`](../frontend/KNOWN_LIMITATIONS.md).

## Deliberately out of scope (per the assignment)

- Authentication, user accounts, role-based access control.
- Editing or deleting individual assets (import is insert-only).
- GIS maps, telemetry/time-series, power-flow calculations.
- Cloud deployment / Kubernetes (the service is cloud-ready; see "Next" below and
  the deployment note in [`ARCHITECTURE.md`](ARCHITECTURE.md#deployment)).

## Simplifications & trade-offs

- **Import is insert-only.** An `asset_id` already in the database is rejected
  rather than updated. Re-importing a corrected row for an *existing* id requires
  (a hypothetical) delete/upsert feature. Re-importing *new* rows works.
- **Whole-file, in-memory import.** The importer loads the file and the existing
  id→type map into memory. This is correct and fast for the assignment's scale
  (hundreds–thousands of rows) but is not streaming bulk ingestion. For very
  large files I'd switch to batched/streamed validation and `COPY`.
- **No pagination.** `GET /children`, `/search` (capped at 50) and `roots`
  return full result sets. A substation with thousands of panels would want
  server-side pagination.
- **Partial import is per-upload.** A row rejected because its parent was missing
  is not retroactively re-linked by a later upload that adds the parent; the
  operator re-uploads the corrected rows. Chosen for predictability.
- **Single migration, forward-only.** Migrations are embedded and applied in
  order with a `schema_migrations` ledger, but there are no down-migrations (not
  needed for this scope).
- **CORS is permissive (`*`) on the API.** Convenient for local development and
  harmless here (no auth, no cookies). A deployment would restrict the origin.
- **Date parsing assumes day/month/year.** The sample uses `D/M/YY`
  (e.g. `15/2/09`); ISO `YYYY-MM-DD` is also accepted. Two-digit years pivot at
  70 (00–69 → 2000s, 70–99 → 1900s). An ambiguous `MM/DD/YY` source would need a
  configured format.
- **Search ranking is simple.** Exact matches rank first, then alphabetical.
  No relevance scoring or fuzzy matching beyond trigram `ILIKE`.

## Testing gaps

- Unit tests concentrate on the import/validation and hierarchy logic (the
  highest-risk, highest-value code); the store and API are covered by integration
  tests gated on `TEST_DATABASE_URL`, so `go test ./...` stays green without infra.
- No load/performance testing.

## Operational notes

- The backend retries the DB connection for ~30s on startup so it can come up
  alongside Postgres under Compose; beyond that it exits non-zero.
- Seeding runs only when the table is empty, so `docker compose up` is
  idempotent. `docker compose down -v` resets everything.

## What I'd implement next (and why)

1. **Server-side pagination** — the only thing between this and large real
   datasets on the read path (pairs with a virtualized tree on the frontend).
2. **Streaming/batched ingestion with `COPY`** — the write-path equivalent for
   large files.
3. **Upsert import mode** — once edit semantics are defined, to support
   correcting existing records.
4. **Cloud deployment** — the image is small and stateless (except Postgres);
   a `fly.io`/Cloud Run + managed Postgres deploy is a short follow-up.
