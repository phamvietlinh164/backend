# Convenience wrapper around the common commands. Run from the root of this repo.
# See README.md for details. The frontend lives in a separate repo.

.PHONY: up down logs build backend-test itest fmt vet

# --- Docker stack (db + api) ---
up:            ## Build and run the backend stack (db + api); run the web separately with `npm run dev`
	docker compose up --build

down:          ## Stop the stack and remove the database volume
	docker compose down -v

logs:
	docker compose logs -f

build:
	docker compose build

# --- Tests ---
backend-test:  ## Unit tests (no infra)
	go vet ./... && go test ./...

# Integration tests against a disposable Postgres on :5433.
itest:
	docker run --rm -d --name gridpg-itest -e POSTGRES_PASSWORD=postgres -p 5433:5432 postgres:16-alpine
	sleep 3
	TEST_DATABASE_URL="postgres://postgres:postgres@localhost:5433/postgres?sslmode=disable" go test ./... ; \
		status=$$? ; docker rm -f gridpg-itest >/dev/null ; exit $$status

# --- Housekeeping ---
fmt:
	gofmt -w .

vet:
	go vet ./...
