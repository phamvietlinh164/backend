package importer

import (
	"os"
	"testing"
)

// TestRealDataset runs the importer over the supplied grid_assets.csv and
// asserts that the deliberately-broken "test" rows are rejected while the
// surrounding valid assets (including an out-of-order chain) are accepted.
func TestRealDataset(t *testing.T) {
	f, err := os.Open("../../testdata/grid_assets.csv")
	if err != nil {
		t.Skipf("sample dataset not available: %v", err)
	}
	defer f.Close()

	res, err := Validate(f, nil)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	if res.TotalRows != res.Imported+res.Rejected {
		t.Fatalf("totals mismatch: %d != %d + %d", res.TotalRows, res.Imported, res.Rejected)
	}

	accepted := acceptedIDs(res)

	// These are the injected bad rows and must all be rejected.
	wantRejected := []string{
		"GEN-001",              // unsupported type GENERATOR
		"TX-NR",                // negative rating_kva
		"PNL-BS",               // unsupported status BROKEN
		"PNL-N",                // missing asset_name
		"SS-H-P",               // substation with a parent
		"PNL-M",                // parent missing
		"SWB-S",                // parent missing
		"SWB-CY-A", "SWB-CY-B", // 2-node cycle
		"SWB-CY-C", "PNL-CY-C", "PNL-CY-D", // 3-node cycle
		"PNL-BP", // panel parented to a substation
	}
	for _, id := range wantRejected {
		if accepted[id] {
			t.Errorf("expected %s to be rejected, but it was accepted", id)
		}
		if rejectionFor(res, id) == "" {
			t.Errorf("expected a rejection message for %s", id)
		}
	}

	// These valid rows must be accepted, including PNL-T01 whose parent SWB-T01
	// appears *after* it in the file (order independence).
	wantAccepted := []string{"SS-001", "TX-001-1", "PNL-001-1-01", "SS-T01", "SWB-T01", "PNL-T01"}
	for _, id := range wantAccepted {
		if !accepted[id] {
			t.Errorf("expected %s to be accepted, but it was rejected: %q", id, rejectionFor(res, id))
		}
	}

	t.Logf("dataset: total=%d imported=%d rejected=%d", res.TotalRows, res.Imported, res.Rejected)
}
