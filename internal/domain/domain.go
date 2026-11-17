// Package domain holds the core asset-management types and the business rules
// (permitted hierarchy, supported enums) that are shared across the importer,
// store and API layers. It has no external dependencies on purpose so the rules
// stay easy to unit-test and reason about.
package domain

import "time"

// AssetType enumerates the supported asset types.
type AssetType string

const (
	Substation       AssetType = "SUBSTATION"
	Transformer      AssetType = "TRANSFORMER"
	LVBoard          AssetType = "LV_BOARD"
	Switchboard      AssetType = "SWITCHBOARD"
	SwitchboardPanel AssetType = "SWITCHBOARD_PANEL"
)

// OperationalStatus enumerates the supported operational statuses.
type OperationalStatus string

const (
	InService    OperationalStatus = "IN_SERVICE"
	Maintenance  OperationalStatus = "MAINTENANCE"
	OutOfService OperationalStatus = "OUT_OF_SERVICE"
)

// permittedParent maps every asset type to the single asset type that is
// allowed to be its parent. SUBSTATION is the root and maps to the empty type.
var permittedParent = map[AssetType]AssetType{
	Substation:       "",
	Transformer:      Substation,
	LVBoard:          Substation,
	Switchboard:      Substation,
	SwitchboardPanel: Switchboard,
}

// IsValidAssetType reports whether t is a supported asset type.
func IsValidAssetType(t AssetType) bool {
	_, ok := permittedParent[t]
	return ok
}

// IsValidStatus reports whether s is a supported operational status.
func IsValidStatus(s OperationalStatus) bool {
	switch s {
	case InService, Maintenance, OutOfService:
		return true
	default:
		return false
	}
}

// RequiresParent reports whether an asset of the given type must have a parent.
// Only SUBSTATION is a root; every other (valid) type requires a parent.
func RequiresParent(t AssetType) bool {
	return t != Substation
}

// PermittedParent returns the asset type allowed to parent the given type and
// whether the type is known. For SUBSTATION the parent type is "" (no parent).
func PermittedParent(t AssetType) (AssetType, bool) {
	p, ok := permittedParent[t]
	return p, ok
}

// ParentTypeAllowed reports whether a child of type childType may be attached to
// a parent of type parentType.
func ParentTypeAllowed(childType, parentType AssetType) bool {
	want, ok := permittedParent[childType]
	if !ok {
		return false
	}
	return want == parentType
}

// Asset is the canonical representation of a stored asset. Optional columns use
// pointers so that NULL is distinguishable from a zero value.
type Asset struct {
	AssetID           string             `json:"asset_id"`
	ParentAssetID     *string            `json:"parent_asset_id"`
	AssetType         AssetType          `json:"asset_type"`
	AssetName         string             `json:"asset_name"`
	OperationalStatus *OperationalStatus `json:"operational_status"`
	VoltageKV         *float64           `json:"voltage_kv"`
	RatingKVA         *float64           `json:"rating_kva"`
	Manufacturer      *string            `json:"manufacturer"`
	Model             *string            `json:"model"`
	SerialNumber      *string            `json:"serial_number"`
	CommissionedDate  *time.Time         `json:"commissioned_date"`
}
