// Command server is the grid asset-management HTTP API. On startup it connects
// to PostgreSQL (retrying so it can start alongside the database in Compose),
// applies migrations, optionally seeds from a CSV, then serves the API until
// interrupted.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gridassets/internal/api"
	"gridassets/internal/importer"
	"gridassets/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg := loadConfig()
	ctx := context.Background()

	st, err := connectWithRetry(ctx, cfg.databaseURL, logger)
	if err != nil {
		logger.Error("could not connect to database", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	sqlDB, err := st.SQLDB()
	if err != nil {
		logger.Error("could not access database handle", "err", err)
		os.Exit(1)
	}
	if err := store.Migrate(ctx, sqlDB); err != nil {
		logger.Error("migrations failed", "err", err)
		os.Exit(1)
	}
	logger.Info("migrations applied")

	if cfg.seedFile != "" {
		if err := seedIfEmpty(ctx, st, cfg.seedFile, logger); err != nil {
			logger.Error("seeding failed", "err", err)
			// Non-fatal: the app is still usable via the upload endpoint.
		}
	}

	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           api.NewServer(st, logger).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	// Graceful shutdown.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "err", err)
	}
}

type config struct {
	databaseURL string
	port        string
	seedFile    string
}

func loadConfig() config {
	return config{
		databaseURL: envOr("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/gridassets?sslmode=disable"),
		port:        envOr("PORT", "8080"),
		seedFile:    os.Getenv("SEED_FILE"), // empty => no seeding.
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// connectWithRetry attempts to connect for up to ~30s so the server can start
// before PostgreSQL is ready (e.g. under docker-compose).
func connectWithRetry(ctx context.Context, dsn string, logger *slog.Logger) (*store.Store, error) {
	var lastErr error
	for attempt := 1; attempt <= 30; attempt++ {
		st, err := store.New(ctx, dsn)
		if err == nil {
			return st, nil
		}
		lastErr = err
		logger.Info("waiting for database", "attempt", attempt, "err", err.Error())
		time.Sleep(time.Second)
	}
	return nil, lastErr
}

// seedIfEmpty imports the seed CSV only when the assets table is empty, so
// restarts are idempotent and never duplicate or error on existing data.
func seedIfEmpty(ctx context.Context, st *store.Store, path string, logger *slog.Logger) error {
	count, err := st.CountAssets(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		logger.Info("seed skipped: assets already present", "count", count)
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	existing, err := st.ExistingTypes(ctx)
	if err != nil {
		return err
	}
	res, err := importer.Validate(f, existing)
	if err != nil {
		return err
	}
	if err := st.ImportAssets(ctx, res.Accepted); err != nil {
		return err
	}
	logger.Info("seeded from csv", "file", path, "imported", res.Imported, "rejected", res.Rejected)
	return nil
}
