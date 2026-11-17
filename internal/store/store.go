// Package store is the PostgreSQL persistence layer. It owns a pgx connection
// pool and exposes the queries the API needs: import, counts, root/children/
// ancestor traversal (recursive CTEs), subtree aggregation and search.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gridassets/internal/domain"
)

// ErrNotFound is returned when a requested asset does not exist.
var ErrNotFound = errors.New("asset not found")

// Store wraps a pgx connection pool.
type Store struct {
	pool *pgxpool.Pool
}

// New creates a Store and verifies connectivity.
func New(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parsing dsn: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("creating pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Pool exposes the underlying pool (used by migrations and health checks).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Close releases all pooled connections.
func (s *Store) Close() { s.pool.Close() }

// selectCols is the canonical projection used by every asset read. Enum and
// numeric columns are cast so they scan cleanly into Go string/float64 values.
const selectCols = `
	asset_id,
	parent_asset_id,
	asset_type::text,
	asset_name,
	operational_status::text,
	voltage_kv::double precision,
	rating_kva::double precision,
	manufacturer,
	model,
	serial_number,
	commissioned_date`

// scanner abstracts pgx.Row and pgx.Rows for the shared scan helper.
type scanner interface {
	Scan(dest ...any) error
}

func scanAsset(sc scanner) (domain.Asset, error) {
	var (
		a         domain.Asset
		typeStr   string
		statusStr *string
		dt        *time.Time
	)
	if err := sc.Scan(
		&a.AssetID,
		&a.ParentAssetID,
		&typeStr,
		&a.AssetName,
		&statusStr,
		&a.VoltageKV,
		&a.RatingKVA,
		&a.Manufacturer,
		&a.Model,
		&a.SerialNumber,
		&dt,
	); err != nil {
		return domain.Asset{}, err
	}
	a.AssetType = domain.AssetType(typeStr)
	if statusStr != nil {
		st := domain.OperationalStatus(*statusStr)
		a.OperationalStatus = &st
	}
	a.CommissionedDate = dt
	return a, nil
}

func collect(rows pgx.Rows) ([]domain.Asset, error) {
	defer rows.Close()
	out := []domain.Asset{}
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ExistingTypes returns every stored asset id mapped to its type. The importer
// uses this to resolve parents that already live in the database and to reject
// ids that would collide. The dataset is small; bulk-scale ingestion is out of
// scope per the assignment.
func (s *Store) ExistingTypes(ctx context.Context) (map[string]domain.AssetType, error) {
	rows, err := s.pool.Query(ctx, `SELECT asset_id, asset_type::text FROM assets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]domain.AssetType{}
	for rows.Next() {
		var id, t string
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = domain.AssetType(t)
	}
	return out, rows.Err()
}

// CountAssets returns the number of stored assets.
func (s *Store) CountAssets(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM assets`).Scan(&n)
	return n, err
}

// ImportAssets inserts the accepted assets inside a single transaction. The
// parent FK is DEFERRABLE INITIALLY DEFERRED, so rows may be inserted in any
// order and integrity is checked once at COMMIT. If anything fails the whole
// batch is rolled back, so the database is never left partially imported for a
// single upload.
func (s *Store) ImportAssets(ctx context.Context, assets []domain.Asset) error {
	if len(assets) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after a successful commit.

	batch := &pgx.Batch{}
	const q = `
		INSERT INTO assets (
			asset_id, parent_asset_id, asset_type, asset_name, operational_status,
			voltage_kv, rating_kva, manufacturer, model, serial_number, commissioned_date
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`
	for _, a := range assets {
		var status *string
		if a.OperationalStatus != nil {
			s := string(*a.OperationalStatus)
			status = &s
		}
		batch.Queue(q,
			a.AssetID, a.ParentAssetID, string(a.AssetType), a.AssetName, status,
			a.VoltageKV, a.RatingKVA, a.Manufacturer, a.Model, a.SerialNumber, a.CommissionedDate,
		)
	}

	br := tx.SendBatch(ctx, batch)
	for range assets {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("inserting assets: %w", err)
		}
	}
	if err := br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Roots returns all substations (the top of every tree).
func (s *Store) Roots(ctx context.Context) ([]domain.Asset, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT`+selectCols+` FROM assets WHERE parent_asset_id IS NULL ORDER BY asset_name`)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// GetAsset returns a single asset or ErrNotFound.
func (s *Store) GetAsset(ctx context.Context, id string) (*domain.Asset, error) {
	row := s.pool.QueryRow(ctx, `SELECT`+selectCols+` FROM assets WHERE asset_id = $1`, id)
	a, err := scanAsset(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Children returns the immediate children of an asset, ordered by type then name.
func (s *Store) Children(ctx context.Context, id string) ([]domain.Asset, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT`+selectCols+` FROM assets WHERE parent_asset_id = $1 ORDER BY asset_type, asset_name`, id)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// Ancestors returns the chain from the root down to (but excluding) the asset
// itself, root first. Used to expand the tree to reveal a selected node.
func (s *Store) Ancestors(ctx context.Context, id string) ([]domain.Asset, error) {
	const q = `
		WITH RECURSIVE anc AS (
			SELECT a.*, 0 AS depth FROM assets a WHERE a.asset_id = $1
			UNION ALL
			SELECT p.*, anc.depth + 1
			FROM assets p JOIN anc ON p.asset_id = anc.parent_asset_id
		)
		SELECT` + selectCols + `
		FROM anc WHERE asset_id <> $1 ORDER BY depth DESC`
	rows, err := s.pool.Query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

// SubtreeCounts returns, for the given asset, the number of descendants of each
// type beneath it (all levels).
func (s *Store) SubtreeCounts(ctx context.Context, id string) (map[domain.AssetType]int, error) {
	const q = `
		WITH RECURSIVE sub AS (
			SELECT asset_id, asset_type FROM assets WHERE parent_asset_id = $1
			UNION ALL
			SELECT a.asset_id, a.asset_type
			FROM assets a JOIN sub ON a.parent_asset_id = sub.asset_id
		)
		SELECT asset_type::text, count(*) FROM sub GROUP BY asset_type`
	rows, err := s.pool.Query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.AssetType]int{}
	for rows.Next() {
		var t string
		var n int
		if err := rows.Scan(&t, &n); err != nil {
			return nil, err
		}
		out[domain.AssetType(t)] = n
	}
	return out, rows.Err()
}

// Search finds assets by exact or partial match on id or name, optionally
// filtered by type. Exact matches rank first. limit caps the result size.
func (s *Store) Search(ctx context.Context, q, typ string, limit int) ([]domain.Asset, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	const query = `
		SELECT` + selectCols + `
		FROM assets
		WHERE ($1 = '' OR asset_id ILIKE '%' || $1 || '%' OR asset_name ILIKE '%' || $1 || '%')
		  AND ($2 = '' OR asset_type = $2::asset_type)
		ORDER BY (lower(asset_id) = lower($1) OR lower(asset_name) = lower($1)) DESC, asset_name
		LIMIT $3`
	rows, err := s.pool.Query(ctx, query, q, typ, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows)
}
