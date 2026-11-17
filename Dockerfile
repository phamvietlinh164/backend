# --- build stage ---
FROM golang:1.27-alpine AS build
WORKDIR /src

# Cache dependencies first.
COPY go.mod go.sum ./
RUN go mod download

# Build the static binary.
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/server ./cmd/server

# --- runtime stage ---
FROM alpine:3.20
RUN adduser -D -u 10001 appuser
WORKDIR /app
COPY --from=build /out/server /app/server
# Ship the sample CSV so the container can seed itself when SEED_FILE is set.
COPY testdata/grid_assets.csv /app/seed/grid_assets.csv
USER appuser
EXPOSE 8080
ENTRYPOINT ["/app/server"]
