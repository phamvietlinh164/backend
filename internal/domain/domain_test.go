package domain

import "testing"

func TestIsValidAssetType(t *testing.T) {
	valid := []AssetType{Substation, Transformer, LVBoard, Switchboard, SwitchboardPanel}
	for _, tp := range valid {
		if !IsValidAssetType(tp) {
			t.Errorf("IsValidAssetType(%q) = false, want true", tp)
		}
	}
	invalid := []AssetType{"", "GENERATOR", "substation", "FEEDER"}
	for _, tp := range invalid {
		if IsValidAssetType(tp) {
			t.Errorf("IsValidAssetType(%q) = true, want false", tp)
		}
	}
}

func TestIsValidStatus(t *testing.T) {
	valid := []OperationalStatus{InService, Maintenance, OutOfService}
	for _, s := range valid {
		if !IsValidStatus(s) {
			t.Errorf("IsValidStatus(%q) = false, want true", s)
		}
	}
	invalid := []OperationalStatus{"", "BROKEN", "in_service", "RETIRED"}
	for _, s := range invalid {
		if IsValidStatus(s) {
			t.Errorf("IsValidStatus(%q) = true, want false", s)
		}
	}
}

func TestRequiresParent(t *testing.T) {
	if RequiresParent(Substation) {
		t.Error("RequiresParent(SUBSTATION) = true, want false (substation is a root)")
	}
	for _, tp := range []AssetType{Transformer, LVBoard, Switchboard, SwitchboardPanel} {
		if !RequiresParent(tp) {
			t.Errorf("RequiresParent(%q) = false, want true", tp)
		}
	}
}

func TestPermittedParent(t *testing.T) {
	tests := []struct {
		child  AssetType
		want   AssetType
		wantOK bool
	}{
		{Substation, "", true},
		{Transformer, Substation, true},
		{LVBoard, Substation, true},
		{Switchboard, Substation, true},
		{SwitchboardPanel, Switchboard, true},
		{"GENERATOR", "", false},
	}
	for _, tc := range tests {
		got, ok := PermittedParent(tc.child)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("PermittedParent(%q) = (%q, %v), want (%q, %v)", tc.child, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestParentTypeAllowed(t *testing.T) {
	tests := []struct {
		name   string
		child  AssetType
		parent AssetType
		want   bool
	}{
		{"transformer under substation", Transformer, Substation, true},
		{"lv_board under substation", LVBoard, Substation, true},
		{"switchboard under substation", Switchboard, Substation, true},
		{"panel under switchboard", SwitchboardPanel, Switchboard, true},
		{"panel under substation (wrong parent type)", SwitchboardPanel, Substation, false},
		{"transformer under switchboard (wrong parent type)", Transformer, Switchboard, false},
		{"substation under substation (root cannot have a parent)", Substation, Substation, false},
		{"unknown child type", "GENERATOR", Substation, false},
		{"known child, unknown parent type", Transformer, "GENERATOR", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParentTypeAllowed(tc.child, tc.parent); got != tc.want {
				t.Errorf("ParentTypeAllowed(%q, %q) = %v, want %v", tc.child, tc.parent, got, tc.want)
			}
		})
	}
}
