package importer

import (
	"testing"
	"time"
)

// Directly exercises the small parsing helpers, including the error branches
// that are hard to reach through the public Validate API.

func TestField(t *testing.T) {
	idx := map[string]int{"asset_id": 0, "asset_name": 2}
	rec := []string{" SS-1 ", "ignored", "Sub 1"}

	if got := field(rec, idx, "asset_id"); got != "SS-1" {
		t.Errorf("field(asset_id) = %q, want %q (should trim)", got, "SS-1")
	}
	// Unknown column name -> "".
	if got := field(rec, idx, "voltage_kv"); got != "" {
		t.Errorf("field(unknown column) = %q, want empty", got)
	}
	// Known column whose index is beyond a short record -> "".
	short := []string{"SS-1"} // shorter than idx["asset_name"] == 2
	if got := field(short, idx, "asset_name"); got != "" {
		t.Errorf("field(short record) = %q, want empty", got)
	}
}

func TestParseFlexibleDate(t *testing.T) {
	mustDate := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	tests := []struct {
		name    string
		in      string
		want    time.Time
		wantErr bool
	}{
		{"ISO", "2009-02-15", mustDate(2009, time.February, 15), false},
		{"day/month/4-digit-year", "10/9/2010", mustDate(2010, time.September, 10), false},
		{"two-digit year < 70 -> 2000s", "15/2/09", mustDate(2009, time.February, 15), false},
		{"two-digit year boundary 69 -> 2069", "1/1/69", mustDate(2069, time.January, 1), false},
		{"two-digit year 70 -> 1970", "1/1/70", mustDate(1970, time.January, 1), false},
		{"not three parts", "15-2", time.Time{}, true},
		{"non-numeric parts", "a/b/c", time.Time{}, true},
		{"month out of range", "10/13/2010", time.Time{}, true},
		{"day out of range", "32/1/2010", time.Time{}, true},
		{"non-existent day (Feb 31 rollover)", "31/2/2010", time.Time{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseFlexibleDate(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Errorf("parseFlexibleDate(%q) = %v, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseFlexibleDate(%q) unexpected error: %v", tc.in, err)
			}
			if !got.Equal(tc.want) {
				t.Errorf("parseFlexibleDate(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
