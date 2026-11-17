package importer

import (
	"strings"
	"testing"

	"gridassets/internal/domain"
)

const header = "asset_id,parent_asset_id,asset_type,asset_name,operational_status,voltage_kv,rating_kva,manufacturer,model,serial_number,commissioned_date\n"

// run is a small helper that validates a CSV body (header prepended) against an
// optional set of pre-existing DB assets.
func run(t *testing.T, body string, existing map[string]domain.AssetType) *Result {
	t.Helper()
	res, err := Validate(strings.NewReader(header+body), existing)
	if err != nil {
		t.Fatalf("Validate returned error: %v", err)
	}
	return res
}

// acceptedIDs returns the set of asset IDs that were accepted.
func acceptedIDs(res *Result) map[string]bool {
	m := map[string]bool{}
	for _, a := range res.Accepted {
		m[a.AssetID] = true
	}
	return m
}

// rejectionFor returns the rejection message for an asset ID, or "".
func rejectionFor(res *Result, id string) string {
	for _, r := range res.Rejections {
		if r.AssetID == id {
			return r.Message
		}
	}
	return ""
}

func TestAcceptsValidHierarchy(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub 1,IN_SERVICE,22,,,,,15/2/09\n" +
		"TX-1,SS-1,TRANSFORMER,T1,IN_SERVICE,22,2000,Acme,TXR,SER1,12/3/10\n" +
		"SWB-1,SS-1,SWITCHBOARD,Board A,IN_SERVICE,22,,,,,10/9/10\n" +
		"PNL-1,SWB-1,SWITCHBOARD_PANEL,Panel 1,IN_SERVICE,22,,,,,11/9/10\n"
	res := run(t, body, nil)
	if res.Imported != 4 || res.Rejected != 0 {
		t.Fatalf("want 4 imported/0 rejected, got %d/%d (%v)", res.Imported, res.Rejected, res.Rejections)
	}
}

// Order independence: a child appears before its parent in the file.
func TestOrderIndependence(t *testing.T) {
	body := "" +
		"PNL-1,SWB-1,SWITCHBOARD_PANEL,Panel 1,IN_SERVICE,22,,,,,11/9/10\n" +
		"SWB-1,SS-1,SWITCHBOARD,Board A,IN_SERVICE,22,,,,,10/9/10\n" +
		"SS-1,,SUBSTATION,Sub 1,IN_SERVICE,22,,,,,15/2/09\n"
	res := run(t, body, nil)
	if res.Imported != 3 {
		t.Fatalf("want 3 imported regardless of order, got %d (%v)", res.Imported, res.Rejections)
	}
}

func TestRequiredFields(t *testing.T) {
	body := "" +
		",,SUBSTATION,No ID,IN_SERVICE,,,,,,\n" + // missing asset_id
		"A-1,,SUBSTATION,,IN_SERVICE,,,,,,\n" // missing name
	res := run(t, body, nil)
	if res.Imported != 0 || res.Rejected != 2 {
		t.Fatalf("want 0/2, got %d/%d", res.Imported, res.Rejected)
	}
	if msg := rejectionFor(res, "A-1"); !strings.Contains(msg, "asset_name is required") {
		t.Errorf("A-1: expected name-required message, got %q", msg)
	}
}

func TestUnsupportedEnums(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"G-1,SS-1,GENERATOR,Gen,IN_SERVICE,,,,,,\n" + // bad type
		"P-1,SS-1,SWITCHBOARD,Board,BROKEN,,,,,,\n" // bad status
	res := run(t, body, nil)
	if !acceptedIDs(res)["SS-1"] {
		t.Fatalf("SS-1 should be accepted")
	}
	if m := rejectionFor(res, "G-1"); !strings.Contains(m, "unsupported asset_type") {
		t.Errorf("G-1: got %q", m)
	}
	if m := rejectionFor(res, "P-1"); !strings.Contains(m, "unsupported operational_status") {
		t.Errorf("P-1: got %q", m)
	}
}

func TestNegativeRating(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"TX-1,SS-1,TRANSFORMER,T,IN_SERVICE,22,-500,,,,\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "TX-1"); !strings.Contains(m, "rating_kva cannot be negative") {
		t.Errorf("TX-1: got %q", m)
	}
}

func TestInvalidDate(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,31/02/2020\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "SS-1"); !strings.Contains(m, "not a valid date") {
		t.Errorf("SS-1: got %q", m)
	}
}

func TestSubstationCannotHaveParent(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"SS-2,SS-1,SUBSTATION,Sub with parent,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "SS-2"); !strings.Contains(m, "cannot have a parent") {
		t.Errorf("SS-2: got %q", m)
	}
}

func TestNonSubstationRequiresParent(t *testing.T) {
	body := "TX-1,,TRANSFORMER,Orphan,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "TX-1"); !strings.Contains(m, "requires a parent") {
		t.Errorf("TX-1: got %q", m)
	}
}

func TestInvalidParentType(t *testing.T) {
	// A panel parented directly to a substation is not permitted.
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"PNL-1,SS-1,SWITCHBOARD_PANEL,Panel,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "PNL-1"); !strings.Contains(m, "invalid hierarchy") {
		t.Errorf("PNL-1: got %q", m)
	}
}

func TestMissingParent(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"SWB-1,NO-SUCH,SWITCHBOARD,Board,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "SWB-1"); !strings.Contains(m, "not found") {
		t.Errorf("SWB-1: got %q", m)
	}
}

func TestSelfParent(t *testing.T) {
	body := "SWB-1,SWB-1,SWITCHBOARD,Board,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if m := rejectionFor(res, "SWB-1"); !strings.Contains(m, "its own parent") {
		t.Errorf("SWB-1: got %q", m)
	}
}

func TestTwoNodeCycle(t *testing.T) {
	body := "" +
		"A,B,SWITCHBOARD,A,IN_SERVICE,,,,,,\n" +
		"B,A,SWITCHBOARD,B,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if res.Imported != 0 {
		t.Fatalf("cycle rows must not import, got %d", res.Imported)
	}
	if m := rejectionFor(res, "A"); !strings.Contains(m, "cycle") {
		t.Errorf("A: got %q", m)
	}
}

func TestThreeNodeCycle(t *testing.T) {
	body := "" +
		"X,Y,SWITCHBOARD,X,IN_SERVICE,,,,,,\n" +
		"Y,Z,SWITCHBOARD_PANEL,Y,IN_SERVICE,,,,,,\n" +
		"Z,X,SWITCHBOARD_PANEL,Z,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if res.Imported != 0 {
		t.Fatalf("3-node cycle must not import, got %d", res.Imported)
	}
}

func TestDuplicateIDInFile(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub A,IN_SERVICE,,,,,,\n" +
		"SS-1,,SUBSTATION,Sub B,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if res.Imported != 0 || res.Rejected != 2 {
		t.Fatalf("both duplicates must be rejected, got %d/%d", res.Imported, res.Rejected)
	}
	if m := rejectionFor(res, "SS-1"); !strings.Contains(m, "duplicate") {
		t.Errorf("SS-1: got %q", m)
	}
}

func TestExistingIDRejected(t *testing.T) {
	existing := map[string]domain.AssetType{"SS-1": domain.Substation}
	body := "SS-1,,SUBSTATION,Dup,IN_SERVICE,,,,,,\n"
	res := run(t, body, existing)
	if m := rejectionFor(res, "SS-1"); !strings.Contains(m, "already exists") {
		t.Errorf("SS-1: got %q", m)
	}
}

// A parent that already lives in the database should satisfy parent resolution.
func TestParentFromDatabase(t *testing.T) {
	existing := map[string]domain.AssetType{"SS-1": domain.Substation}
	body := "SWB-1,SS-1,SWITCHBOARD,Board,IN_SERVICE,,,,,,\n"
	res := run(t, body, existing)
	if res.Imported != 1 {
		t.Fatalf("want 1 imported (parent in DB), got %d (%v)", res.Imported, res.Rejections)
	}
}

// Rejecting a parent must cascade to its descendants.
func TestCascadeRejection(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"SWB-BAD,SS-1,SWITCHBOARD,Bad,BROKEN,,,,,,\n" + // rejected: bad status
		"PNL-1,SWB-BAD,SWITCHBOARD_PANEL,Orphaned,IN_SERVICE,,,,,,\n" // orphaned by parent rejection
	res := run(t, body, nil)
	if !acceptedIDs(res)["SS-1"] {
		t.Fatalf("SS-1 should be accepted")
	}
	if acceptedIDs(res)["PNL-1"] {
		t.Fatalf("PNL-1 should cascade-reject when its parent is rejected")
	}
	if m := rejectionFor(res, "PNL-1"); !strings.Contains(m, "not found") {
		t.Errorf("PNL-1: expected parent-not-found after cascade, got %q", m)
	}
}

func TestTotalsAddUp(t *testing.T) {
	body := "" +
		"SS-1,,SUBSTATION,Sub,IN_SERVICE,,,,,,\n" +
		"G-1,SS-1,GENERATOR,Bad,IN_SERVICE,,,,,,\n"
	res := run(t, body, nil)
	if res.TotalRows != res.Imported+res.Rejected {
		t.Fatalf("totals mismatch: total=%d imported=%d rejected=%d", res.TotalRows, res.Imported, res.Rejected)
	}
}

func TestMissingRequiredHeader(t *testing.T) {
	_, err := Validate(strings.NewReader("asset_id,asset_name\nX,Y\n"), nil)
	if err == nil {
		t.Fatalf("expected error for missing asset_type header")
	}
}
