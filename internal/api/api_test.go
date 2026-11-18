package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"gridassets/internal/store"
)

// newTestServer wires a real Server against the test database. Tests are skipped
// when TEST_DATABASE_URL is not set so the default `go test ./...` stays green.
func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run API integration tests")
	}
	ctx := context.Background()
	st, err := store.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	sqlDB, err := st.SQLDB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	if err := store.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "TRUNCATE assets"); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewServer(st, logger).Handler()
}

// uploadCSV builds a multipart request body with the CSV under field "file".
func uploadCSV(t *testing.T, csv string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "assets.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(csv)); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	return &buf, mw.FormDataContentType()
}

const csvHeader = "asset_id,parent_asset_id,asset_type,asset_name,operational_status,voltage_kv,rating_kva,manufacturer,model,serial_number,commissioned_date\n"

func doImport(t *testing.T, h http.Handler, csv string) importResponse {
	t.Helper()
	body, ct := uploadCSV(t, csv)
	req := httptest.NewRequest(http.MethodPost, "/api/imports", body)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("import status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp importResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode import response: %v", err)
	}
	return resp
}

func getJSON(t *testing.T, h http.Handler, path string, want int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("GET %s status = %d (want %d), body=%s", path, rec.Code, want, rec.Body.String())
	}
	if want != http.StatusOK {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return out
}

func TestImportAndExplore(t *testing.T) {
	h := newTestServer(t)

	// Child appears before parent: exercises order independence end-to-end.
	csv := csvHeader +
		"PNL-1,SWB-1,SWITCHBOARD_PANEL,Panel 1,IN_SERVICE,22,,,,,11/9/10\n" +
		"SWB-1,SS-1,SWITCHBOARD,Board A,IN_SERVICE,22,,,,,10/9/10\n" +
		"SS-1,,SUBSTATION,Sub 1,IN_SERVICE,22,,,,,15/2/09\n" +
		"G-1,SS-1,GENERATOR,Bad,IN_SERVICE,,,,,,\n" // rejected: unsupported type

	resp := doImport(t, h, csv)
	if resp.Imported != 3 || resp.Rejected != 1 || !resp.Committed {
		t.Fatalf("unexpected import result: %+v", resp)
	}
	if resp.TotalRows != 4 {
		t.Fatalf("total rows = %d, want 4", resp.TotalRows)
	}

	// Roots.
	roots := getJSON(t, h, "/api/assets/roots", http.StatusOK)
	if assets, _ := roots["assets"].([]any); len(assets) != 1 {
		t.Fatalf("want 1 root, got %v", roots["assets"])
	}

	// Detail + descendant counts.
	detail := getJSON(t, h, "/api/assets/SS-1", http.StatusOK)
	if detail["total_descendants"].(float64) != 2 {
		t.Fatalf("want 2 descendants, got %v", detail["total_descendants"])
	}

	// Ancestors of the panel: root first.
	anc := getJSON(t, h, "/api/assets/PNL-1/ancestors", http.StatusOK)
	ids := idList(anc["assets"])
	if len(ids) != 2 || ids[0] != "SS-1" || ids[1] != "SWB-1" {
		t.Fatalf("ancestors = %v, want [SS-1 SWB-1]", ids)
	}

	// Search by partial name.
	s := getJSON(t, h, "/api/assets/search?q=board", http.StatusOK)
	if ids := idList(s["assets"]); len(ids) != 1 || ids[0] != "SWB-1" {
		t.Fatalf("search = %v, want [SWB-1]", ids)
	}

	// Unknown asset -> 404.
	getJSON(t, h, "/api/assets/NOPE", http.StatusNotFound)

	// Invalid type filter -> 400.
	getJSON(t, h, "/api/assets/search?type=BOGUS", http.StatusBadRequest)
}

func TestImportMissingFile(t *testing.T) {
	h := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/imports", bytes.NewReader(nil))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=zzz")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rec.Code)
	}
}

func idList(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		m, _ := item.(map[string]any)
		if id, ok := m["asset_id"].(string); ok {
			out = append(out, id)
		}
	}
	return out
}
