---
name: run-backend
description: Build, run and operate the Go backend API — env vars, local run, and the Dockerized full stack. Use when asked to start, run, or configure the backend server.
---

# Run the backend

The backend is a Go HTTP API (`cmd/server`) that migrates PostgreSQL on startup
and optionally seeds from a CSV.

## Environment variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | `postgres://postgres:postgres@localhost:5432/gridassets?sslmode=disable` | Postgres DSN |
| `PORT` | `8080` | HTTP listen port |
| `SEED_FILE` | *(unset)* | CSV to seed when the table is empty (e.g. `testdata/grid_assets.csv`) |

## Run locally

```bash
# 1. Postgres
docker run --rm -d --name gridpg -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=gridassets -p 5432:5432 postgres:16-alpine
# 2. API (migrates on startup)
DATABASE_URL="postgres://postgres:postgres@localhost:5432/gridassets?sslmode=disable" \
  SEED_FILE=testdata/grid_assets.csv \
  go run ./cmd/server          # http://localhost:8080
```

Smoke test: `curl http://localhost:8080/api/health` → `{"status":"ok","asset_count":N}`.

## db + backend (with the frontend run separately)

From the **root of this repo** (which holds `docker-compose.yml`):

```bash
docker compose up --build        # db + backend, api on :8080
# override host ports if taken:
BACKEND_PORT=8081 DB_PORT=5433 docker compose up --build
```

The frontend is not containerised — run it from the separate `frontend` repo with
`npm run dev` (Vite proxies `/api` to the backend on :8080).

## Build

```bash
CGO_ENABLED=0 go build -o server ./cmd/server   # the binary is gitignored
```
