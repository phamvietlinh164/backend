// Package importer parses an uploaded grid-assets CSV and validates it against
// the domain rules. Validation is deliberately independent of CSV row order: a
// child may appear before its parent in the file. The output is a Result that
// lists the accepted assets (ready to persist) and a per-row rejection list
// with human-readable messages.
//
// Validation pipeline:
//  1. Field validation   - required fields, supported enums, numeric/date
//     parsing, rating_kva >= 0, substation-has-no-parent / others-need-parent,
//     no self-parenting.
//  2. Uniqueness         - asset_id must be unique within the file and must not
//     already exist in the database (import is insert-only).
//  3. Parent resolution  - each parent must resolve to a surviving file row or
//     an existing DB asset, with a type permitted by the hierarchy. Rows whose
//     parent is missing/invalid are rejected, which cascades to orphaned
//     descendants (fixpoint).
//  4. Cycle detection    - any remaining parent cycle is rejected, then the
//     cascade is re-run until the set is stable.
//
// Whatever survives is guaranteed to resolve to a SUBSTATION root through a
// chain of type-valid, acyclic parent relationships.
package importer

import (
	"encoding/csv"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"gridassets/internal/domain"
)

// Rejection describes why a single CSV row was not imported.
type Rejection struct {
	Row     int    `json:"row"`                // 1-based line number in the original file (header = line 1).
	AssetID string `json:"asset_id,omitempty"` // Asset ID where available.
	Message string `json:"message"`            // One or more reasons, joined with "; ".
}

// Result is the outcome of validating a file.
type Result struct {
	TotalRows  int            `json:"total_rows"` // Data rows (excludes header).
	Imported   int            `json:"imported"`   // Count of accepted rows.
	Rejected   int            `json:"rejected"`   // Count of rejected rows.
	Accepted   []domain.Asset `json:"-"`          // Assets ready to persist (not serialised directly).
	Rejections []Rejection    `json:"rejections"` // Ordered by original line number.
}

// rawRow is a parsed CSV line with its original line number and the optional
// fields already converted to typed values (so they are not parsed twice).
type rawRow struct {
	line     int
	assetID  string
	parentID string
	typ      domain.AssetType
	name     string

	status           *domain.OperationalStatus
	voltageKV        *float64
	ratingKVA        *float64
	manufacturer     *string
	model            *string
	serialNumber     *string
	commissionedDate *time.Time
}

func (r rawRow) toAsset() domain.Asset {
	var parent *string
	if r.parentID != "" {
		p := r.parentID
		parent = &p
	}
	return domain.Asset{
		AssetID:           r.assetID,
		ParentAssetID:     parent,
		AssetType:         r.typ,
		AssetName:         r.name,
		OperationalStatus: r.status,
		VoltageKV:         r.voltageKV,
		RatingKVA:         r.ratingKVA,
		Manufacturer:      r.manufacturer,
		Model:             r.model,
		SerialNumber:      r.serialNumber,
		CommissionedDate:  r.commissionedDate,
	}
}

// requiredHeaders must be present in the CSV header.
var requiredHeaders = []string{"asset_id", "asset_type", "asset_name"}

// knownHeaders are the columns the importer understands. Unknown columns are
// ignored; missing optional columns are treated as empty.
var knownHeaders = []string{
	"asset_id", "parent_asset_id", "asset_type", "asset_name", "operational_status",
	"voltage_kv", "rating_kva", "manufacturer", "model", "serial_number", "commissioned_date",
}

// Validate parses the CSV from r and validates it. existing maps asset IDs that
// already live in the database to their type, used for parent resolution and
// duplicate detection. A non-nil error means the file could not be read/parsed
// at all (e.g. malformed CSV or missing required header); row-level problems are
// returned as rejections, not errors.
func Validate(r io.Reader, existing map[string]domain.AssetType) (*Result, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1 // tolerate ragged rows; we validate fields ourselves.
	cr.TrimLeadingSpace = true

	header, err := cr.Read()
	if err != nil {
		if err == io.EOF {
			return nil, fmt.Errorf("file is empty")
		}
		return nil, fmt.Errorf("reading header: %w", err)
	}

	idx, err := mapHeader(header)
	if err != nil {
		return nil, err
	}

	rows := make([]rawRow, 0, 256)
	reasons := map[int][]string{} // line number -> reasons

	line := 1 // header consumed
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading row %d: %w", line+1, err)
		}
		line++
		row, errs := parseRow(line, rec, idx)
		if len(errs) > 0 {
			reasons[line] = append(reasons[line], errs...)
		}
		rows = append(rows, row)
	}

	// Phase 2: uniqueness (within file + against DB).
	counts := map[string]int{}
	for _, row := range rows {
		if row.assetID != "" {
			counts[row.assetID]++
		}
	}
	for _, row := range rows {
		if row.assetID == "" {
			continue
		}
		if counts[row.assetID] > 1 {
			reasons[row.line] = append(reasons[row.line],
				fmt.Sprintf("duplicate asset_id %q within the file", row.assetID))
		}
		if _, ok := existing[row.assetID]; ok {
			reasons[row.line] = append(reasons[row.line],
				fmt.Sprintf("asset_id %q already exists in the database", row.assetID))
		}
	}

	// Candidate set: rows with no problems so far, keyed by asset_id.
	valid := map[string]*rawRow{}
	for i := range rows {
		row := &rows[i]
		if len(reasons[row.line]) == 0 {
			valid[row.assetID] = row
		}
	}

	typeOf := func(id string) (domain.AssetType, bool) {
		if row, ok := valid[id]; ok {
			return row.typ, true
		}
		if t, ok := existing[id]; ok {
			return t, true
		}
		return "", false
	}

	// Phases 3 & 4 interleaved. Cycle detection runs first so that a genuine
	// loop is reported as a cycle (clearer than "invalid hierarchy"); then
	// parent existence/type resolution runs to a fixpoint, cascading rejections
	// to orphaned descendants. Repeat until the set is stable.
	for {
		cycle := findCycleMembers(valid)
		for _, id := range cycle {
			row := valid[id]
			reasons[row.line] = append(reasons[row.line],
				fmt.Sprintf("parent cycle detected involving %q", id))
			delete(valid, id)
		}
		removed := resolveParents(valid, typeOf, reasons)
		if len(cycle) == 0 && !removed {
			break
		}
	}

	// Assemble the result in original file order.
	res := &Result{TotalRows: len(rows)}
	for i := range rows {
		row := rows[i]
		if rs := reasons[row.line]; len(rs) > 0 {
			res.Rejections = append(res.Rejections, Rejection{
				Row:     row.line,
				AssetID: row.assetID,
				Message: strings.Join(dedupe(rs), "; "),
			})
		} else {
			res.Accepted = append(res.Accepted, row.toAsset())
		}
	}
	sort.Slice(res.Rejections, func(i, j int) bool { return res.Rejections[i].Row < res.Rejections[j].Row })
	res.Imported = len(res.Accepted)
	res.Rejected = len(res.Rejections)
	return res, nil
}

// resolveParents rejects rows whose parent cannot be resolved or whose parent
// type is not permitted, iterating to a fixpoint so that rejecting a parent
// cascades to its (now orphaned) descendants. It reports whether any row was
// removed.
func resolveParents(valid map[string]*rawRow, typeOf func(string) (domain.AssetType, bool), reasons map[int][]string) bool {
	removedAny := false
	for {
		changed := false
		for id, row := range valid {
			if row.parentID == "" {
				continue // a root; field validation guarantees it is a SUBSTATION.
			}
			ptype, ok := typeOf(row.parentID)
			if !ok {
				reasons[row.line] = append(reasons[row.line],
					fmt.Sprintf("parent %q not found in file or database", row.parentID))
				delete(valid, id)
				changed = true
				continue
			}
			if !domain.ParentTypeAllowed(row.typ, ptype) {
				reasons[row.line] = append(reasons[row.line],
					fmt.Sprintf("invalid hierarchy: %s cannot be a child of %s", row.typ, ptype))
				delete(valid, id)
				changed = true
			}
		}
		if changed {
			removedAny = true
		} else {
			return removedAny
		}
	}
}

// findCycleMembers returns the IDs of rows that participate in a parent cycle
// within the candidate set. Each node has at most one parent inside the set, so
// the candidate graph is functional and cycles are found by walking each chain.
func findCycleMembers(valid map[string]*rawRow) []string {
	const (
		unseen = 0
		done   = 2
	)
	state := map[string]int{}
	var members []string
	seen := map[string]bool{}

	for start := range valid {
		if state[start] == done {
			continue
		}
		pos := map[string]int{}
		var path []string
		cur := start
		for {
			row, inSet := valid[cur]
			if cur == "" || !inSet {
				break // reached a DB-rooted boundary: no cycle on this chain.
			}
			if state[cur] == done {
				break
			}
			if at, ok := pos[cur]; ok {
				for _, n := range path[at:] {
					if !seen[n] {
						seen[n] = true
						members = append(members, n)
					}
				}
				break
			}
			pos[cur] = len(path)
			path = append(path, cur)
			cur = row.parentID
		}
		for _, n := range path {
			state[n] = done
		}
	}
	sort.Strings(members)
	return members
}

// --- parsing helpers ---

func mapHeader(header []string) (map[string]int, error) {
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(strings.ToLower(h))] = i
	}
	var missing []string
	for _, h := range requiredHeaders {
		if _, ok := idx[h]; !ok {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required column(s): %s", strings.Join(missing, ", "))
	}
	return idx, nil
}

// field returns the trimmed value for a known column, or "" if absent.
func field(rec []string, idx map[string]int, name string) string {
	i, ok := idx[name]
	if !ok || i >= len(rec) {
		return ""
	}
	return strings.TrimSpace(rec[i])
}

func parseRow(line int, rec []string, idx map[string]int) (rawRow, []string) {
	var errs []string
	row := rawRow{line: line}

	row.assetID = field(rec, idx, "asset_id")
	row.parentID = field(rec, idx, "parent_asset_id")
	row.typ = domain.AssetType(field(rec, idx, "asset_type"))
	row.name = field(rec, idx, "asset_name")

	// Required fields.
	if row.assetID == "" {
		errs = append(errs, "asset_id is required")
	}
	if string(row.typ) == "" {
		errs = append(errs, "asset_type is required")
	} else if !domain.IsValidAssetType(row.typ) {
		errs = append(errs, fmt.Sprintf("unsupported asset_type %q", row.typ))
	}
	if row.name == "" {
		errs = append(errs, "asset_name is required")
	}

	// Operational status (optional, but must be supported when present).
	if s := field(rec, idx, "operational_status"); s != "" {
		st := domain.OperationalStatus(s)
		if !domain.IsValidStatus(st) {
			errs = append(errs, fmt.Sprintf("unsupported operational_status %q", s))
		} else {
			row.status = &st
		}
	}

	// Numeric fields.
	if v := field(rec, idx, "voltage_kv"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("voltage_kv %q is not a valid number", v))
		} else {
			row.voltageKV = &f
		}
	}
	if v := field(rec, idx, "rating_kva"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("rating_kva %q is not a valid number", v))
		} else if f < 0 {
			errs = append(errs, "rating_kva cannot be negative")
		} else {
			row.ratingKVA = &f
		}
	}

	// Optional free-text fields.
	row.manufacturer = optStr(field(rec, idx, "manufacturer"))
	row.model = optStr(field(rec, idx, "model"))
	row.serialNumber = optStr(field(rec, idx, "serial_number"))

	// Date.
	if d := field(rec, idx, "commissioned_date"); d != "" {
		t, err := parseFlexibleDate(d)
		if err != nil {
			errs = append(errs, fmt.Sprintf("commissioned_date %q is not a valid date", d))
		} else {
			row.commissionedDate = &t
		}
	}

	// Parent/hierarchy field rules (only meaningful when the type is known).
	if domain.IsValidAssetType(row.typ) {
		if row.typ == domain.Substation {
			if row.parentID != "" {
				errs = append(errs, "a SUBSTATION cannot have a parent")
			}
		} else if row.parentID == "" {
			errs = append(errs, fmt.Sprintf("%s requires a parent_asset_id", row.typ))
		}
	}
	if row.assetID != "" && row.parentID == row.assetID {
		errs = append(errs, "an asset cannot be its own parent")
	}

	return row, errs
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// parseFlexibleDate accepts the day/month/year formats found in the supplied
// data ("15/2/09", "10/9/2010") as well as ISO "2009-02-15". Two-digit years
// pivot at 70: 00-69 -> 2000-2069, 70-99 -> 1970-1999.
func parseFlexibleDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	parts := strings.Split(s, "/")
	if len(parts) != 3 {
		return time.Time{}, fmt.Errorf("unrecognised date format")
	}
	day, err1 := strconv.Atoi(parts[0])
	month, err2 := strconv.Atoi(parts[1])
	year, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return time.Time{}, fmt.Errorf("date contains non-numeric parts")
	}
	if len(parts[2]) <= 2 {
		if year < 70 {
			year += 2000
		} else {
			year += 1900
		}
	}
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, fmt.Errorf("date out of range")
	}
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	// Reject rollovers such as 31/02 that time.Date would normalise.
	if t.Day() != day || int(t.Month()) != month || t.Year() != year {
		return time.Time{}, fmt.Errorf("date does not exist")
	}
	return t, nil
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
