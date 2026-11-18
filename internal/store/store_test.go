package store

import (
	"context"
	"os"
	"testing"
	"time"

	"gridassets/internal/domain"
)

// setupStore connects to the test database named by TEST_DATABASE_URL, applies
// migrations and truncates the table so each test starts clean. Tests are
// skipped when no test database is configured, so `go test ./...` stays green
// without infrastructure.
func setupStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run store integration tests")
	}
	ctx := context.Background()
	st, err := New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	sqlDB, err := st.SQLDB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	if err := Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "TRUNCATE assets"); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ptr[T any](v T) *T { return &v }

// seedTree inserts a small valid tree:
//
//	SS -> SWB -> PNL, SS -> TX
func seedTree(t *testing.T, st *Store) {
	t.Helper()
	status := domain.InService
	date := time.Date(2010, 3, 12, 0, 0, 0, 0, time.UTC)
	assets := []domain.Asset{
		{AssetID: "SS", AssetType: domain.Substation, AssetName: "Sub", OperationalStatus: &status},
		{AssetID: "TX", ParentAssetID: ptr("SS"), AssetType: domain.Transformer, AssetName: "T1", OperationalStatus: &status, RatingKVA: ptr(2000.0), CommissionedDate: &date},
		{AssetID: "SWB", ParentAssetID: ptr("SS"), AssetType: domain.Switchboard, AssetName: "Board", OperationalStatus: &status},
		{AssetID: "PNL", ParentAssetID: ptr("SWB"), AssetType: domain.SwitchboardPanel, AssetName: "Panel", OperationalStatus: &status},
	}
	if err := st.ImportAssets(context.Background(), assets); err != nil {
		t.Fatalf("import: %v", err)
	}
}

// Insert order should not matter thanks to the deferred FK: insert a child
// before its parent in the same transaction.
func TestImportDeferredForeignKey(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	assets := []domain.Asset{
		{AssetID: "PNL", ParentAssetID: ptr("SWB"), AssetType: domain.SwitchboardPanel, AssetName: "Panel"},
		{AssetID: "SWB", ParentAssetID: ptr("SS"), AssetType: domain.Switchboard, AssetName: "Board"},
		{AssetID: "SS", AssetType: domain.Substation, AssetName: "Sub"},
	}
	if err := st.ImportAssets(ctx, assets); err != nil {
		t.Fatalf("out-of-order insert should succeed with deferred FK: %v", err)
	}
	n, _ := st.CountAssets(ctx)
	if n != 3 {
		t.Fatalf("want 3 assets, got %d", n)
	}
}

func TestRootsChildrenAncestors(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	seedTree(t, st)

	roots, err := st.Roots(ctx)
	if err != nil || len(roots) != 1 || roots[0].AssetID != "SS" {
		t.Fatalf("roots: %v %+v", err, roots)
	}

	kids, err := st.Children(ctx, "SS")
	if err != nil || len(kids) != 2 {
		t.Fatalf("children of SS: %v len=%d", err, len(kids))
	}

	anc, err := st.Ancestors(ctx, "PNL")
	if err != nil {
		t.Fatalf("ancestors: %v", err)
	}
	// Root first: SS, SWB.
	if len(anc) != 2 || anc[0].AssetID != "SS" || anc[1].AssetID != "SWB" {
		t.Fatalf("want [SS SWB], got %+v", anc)
	}
}

func TestSubtreeCounts(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	seedTree(t, st)

	counts, err := st.SubtreeCounts(ctx, "SS")
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	if counts[domain.Transformer] != 1 || counts[domain.Switchboard] != 1 || counts[domain.SwitchboardPanel] != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}
}

func TestSearch(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	seedTree(t, st)

	// Partial, case-insensitive match on name.
	res, err := st.Search(ctx, "pan", "", 10)
	if err != nil || len(res) != 1 || res[0].AssetID != "PNL" {
		t.Fatalf("search 'pan': %v %+v", err, res)
	}
	// Type filter.
	res, err = st.Search(ctx, "", "SUBSTATION", 10)
	if err != nil || len(res) != 1 || res[0].AssetID != "SS" {
		t.Fatalf("search type=SUBSTATION: %v %+v", err, res)
	}
}

func TestGetAssetNotFound(t *testing.T) {
	st := setupStore(t)
	_, err := st.GetAsset(context.Background(), "nope")
	if err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}
