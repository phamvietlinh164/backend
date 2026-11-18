// Package store is the PostgreSQL persistence layer. It uses GORM over a
// pgx-backed database/sql driver and exposes the queries the API needs: import,
// counts, root/children/ancestor traversal, subtree aggregation and search. The
// recursive-hierarchy queries (ancestors, subtree counts) are expressed as raw
// SQL because recursive CTEs are not representable in GORM's query builder.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"gridassets/internal/domain"
)

// ErrNotFound is returned when a requested asset does not exist.
var ErrNotFound = errors.New("asset not found")

// Store wraps a GORM database handle.
type Store struct {
	db *gorm.DB
}

// assetModel is the GORM persistence model for the assets table. It is kept
// separate from domain.Asset so the domain package stays free of persistence
// concerns. Enum columns (asset_type, operational_status) map to Go strings;
// GORM writes them as text and PostgreSQL validates against the enum type.
// created_at is intentionally omitted so the column's DEFAULT now() applies.
type assetModel struct {
	AssetID           string     `gorm:"column:asset_id;primaryKey"`
	ParentAssetID     *string    `gorm:"column:parent_asset_id"`
	AssetType         string     `gorm:"column:asset_type"`
	AssetName         string     `gorm:"column:asset_name"`
	OperationalStatus *string    `gorm:"column:operational_status"`
	VoltageKV         *float64   `gorm:"column:voltage_kv"`
	RatingKVA         *float64   `gorm:"column:rating_kva"`
	Manufacturer      *string    `gorm:"column:manufacturer"`
	Model             *string    `gorm:"column:model"`
	SerialNumber      *string    `gorm:"column:serial_number"`
	CommissionedDate  *time.Time `gorm:"column:commissioned_date"`
}

// TableName pins the GORM table name.
func (assetModel) TableName() string { return "assets" }

func toModel(a domain.Asset) assetModel {
	m := assetModel{
		AssetID:          a.AssetID,
		ParentAssetID:    a.ParentAssetID,
		AssetType:        string(a.AssetType),
		AssetName:        a.AssetName,
		VoltageKV:        a.VoltageKV,
		RatingKVA:        a.RatingKVA,
		Manufacturer:     a.Manufacturer,
		Model:            a.Model,
		SerialNumber:     a.SerialNumber,
		CommissionedDate: a.CommissionedDate,
	}
	if a.OperationalStatus != nil {
		s := string(*a.OperationalStatus)
		m.OperationalStatus = &s
	}
	return m
}

func (m assetModel) toDomain() domain.Asset {
	a := domain.Asset{
		AssetID:          m.AssetID,
		ParentAssetID:    m.ParentAssetID,
		AssetType:        domain.AssetType(m.AssetType),
		AssetName:        m.AssetName,
		VoltageKV:        m.VoltageKV,
		RatingKVA:        m.RatingKVA,
		Manufacturer:     m.Manufacturer,
		Model:            m.Model,
		SerialNumber:     m.SerialNumber,
		CommissionedDate: m.CommissionedDate,
	}
	if m.OperationalStatus != nil {
		st := domain.OperationalStatus(*m.OperationalStatus)
		a.OperationalStatus = &st
	}
	return a
}

func toDomainSlice(ms []assetModel) []domain.Asset {
	out := make([]domain.Asset, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.toDomain())
	}
	return out
}

// selectCols is the canonical projection used by every asset read. Enum columns
// are cast to text and the NUMERIC columns to double precision so they scan
// cleanly into Go string/float64 values; the cast preserves each column's name,
// so GORM maps the result back onto assetModel.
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

// New opens a GORM handle over the DSN and verifies connectivity. The GORM
// logger is silenced because errors are surfaced to the API layer and logged
// there; GORM's own logging would only duplicate them.
func New(ctx context.Context, dsn string) (*Store, error) {
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("pinging database: %w", err)
	}
	return &Store{db: db}, nil
}

// SQLDB returns the underlying *sql.DB, used by migrations and tests.
func (s *Store) SQLDB() (*sql.DB, error) { return s.db.DB() }

// Ping verifies database connectivity (used by the health endpoint).
func (s *Store) Ping(ctx context.Context) error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(ctx)
}

// Close releases the underlying connection pool.
func (s *Store) Close() error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// ExistingTypes returns every stored asset id mapped to its type. The importer
// uses this to resolve parents that already live in the database and to reject
// ids that would collide. The dataset is small; bulk-scale ingestion is out of
// scope per the assignment.
func (s *Store) ExistingTypes(ctx context.Context) (map[string]domain.AssetType, error) {
	var rows []struct {
		AssetID   string
		AssetType string
	}
	if err := s.db.WithContext(ctx).
		Model(&assetModel{}).
		Select("asset_id, asset_type::text AS asset_type").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]domain.AssetType, len(rows))
	for _, r := range rows {
		out[r.AssetID] = domain.AssetType(r.AssetType)
	}
	return out, nil
}

// CountAssets returns the number of stored assets.
func (s *Store) CountAssets(ctx context.Context) (int, error) {
	var n int64
	if err := s.db.WithContext(ctx).Model(&assetModel{}).Count(&n).Error; err != nil {
		return 0, err
	}
	return int(n), nil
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
	models := make([]assetModel, 0, len(assets))
	for _, a := range assets {
		models = append(models, toModel(a))
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.CreateInBatches(models, 1000).Error; err != nil {
			return fmt.Errorf("inserting assets: %w", err)
		}
		return nil
	})
}

// Roots returns all substations (the top of every tree).
func (s *Store) Roots(ctx context.Context) ([]domain.Asset, error) {
	var models []assetModel
	if err := s.db.WithContext(ctx).
		Select(selectCols).
		Where("parent_asset_id IS NULL").
		Order("asset_name").
		Find(&models).Error; err != nil {
		return nil, err
	}
	return toDomainSlice(models), nil
}

// GetAsset returns a single asset or ErrNotFound.
func (s *Store) GetAsset(ctx context.Context, id string) (*domain.Asset, error) {
	var m assetModel
	err := s.db.WithContext(ctx).
		Select(selectCols).
		Where("asset_id = ?", id).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a := m.toDomain()
	return &a, nil
}

// Children returns the immediate children of an asset, ordered by type then name.
func (s *Store) Children(ctx context.Context, id string) ([]domain.Asset, error) {
	var models []assetModel
	if err := s.db.WithContext(ctx).
		Select(selectCols).
		Where("parent_asset_id = ?", id).
		Order("asset_type, asset_name").
		Find(&models).Error; err != nil {
		return nil, err
	}
	return toDomainSlice(models), nil
}

// Ancestors returns the chain from the root down to (but excluding) the asset
// itself, root first. Used to expand the tree to reveal a selected node. The
// recursive CTE is raw SQL (not expressible in GORM's query builder).
func (s *Store) Ancestors(ctx context.Context, id string) ([]domain.Asset, error) {
	const q = `
		WITH RECURSIVE anc AS (
			SELECT a.*, 0 AS depth FROM assets a WHERE a.asset_id = ?
			UNION ALL
			SELECT p.*, anc.depth + 1
			FROM assets p JOIN anc ON p.asset_id = anc.parent_asset_id
		)
		SELECT` + selectCols + `
		FROM anc WHERE asset_id <> ? ORDER BY depth DESC`
	var models []assetModel
	if err := s.db.WithContext(ctx).Raw(q, id, id).Scan(&models).Error; err != nil {
		return nil, err
	}
	return toDomainSlice(models), nil
}

// SubtreeCounts returns, for the given asset, the number of descendants of each
// type beneath it (all levels). The recursive CTE is raw SQL.
func (s *Store) SubtreeCounts(ctx context.Context, id string) (map[domain.AssetType]int, error) {
	const q = `
		WITH RECURSIVE sub AS (
			SELECT asset_id, asset_type FROM assets WHERE parent_asset_id = ?
			UNION ALL
			SELECT a.asset_id, a.asset_type
			FROM assets a JOIN sub ON a.parent_asset_id = sub.asset_id
		)
		SELECT asset_type::text AS asset_type, count(*) AS count FROM sub GROUP BY asset_type`
	var rows []struct {
		AssetType string
		Count     int
	}
	if err := s.db.WithContext(ctx).Raw(q, id).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := map[domain.AssetType]int{}
	for _, r := range rows {
		out[domain.AssetType(r.AssetType)] = r.Count
	}
	return out, nil
}

// Search finds assets by exact or partial match on id or name, optionally
// filtered by type. Exact matches rank first. limit caps the result size.
func (s *Store) Search(ctx context.Context, q, typ string, limit int) ([]domain.Asset, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	tx := s.db.WithContext(ctx).Select(selectCols)
	if q != "" {
		like := "%" + q + "%"
		tx = tx.Where("asset_id ILIKE ? OR asset_name ILIKE ?", like, like)
	}
	if typ != "" {
		tx = tx.Where("asset_type = ?::asset_type", typ)
	}
	// Exact id/name matches rank first, then alphabetical by name.
	tx = tx.Order(clause.Expr{
		SQL:                "(lower(asset_id) = lower(?) OR lower(asset_name) = lower(?)) DESC",
		Vars:               []any{q, q},
		WithoutParentheses: true,
	}).Order("asset_name").Limit(limit)

	var models []assetModel
	if err := tx.Find(&models).Error; err != nil {
		return nil, err
	}
	return toDomainSlice(models), nil
}
