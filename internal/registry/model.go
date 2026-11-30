// Package registry manages the vDCMs the monitor watches: registration,
// credentials (encrypted), connection tests and the HTTP API for them.
package registry

import (
	"errors"
	"time"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already registered")
)

// TLS modes (docs/ARCHITECTURE.md §11).
const (
	TLSVerify   = "verify"
	TLSPinned   = "pinned"
	TLSInsecure = "insecure"
)

// Products a registered device can be. The monitor never switches on the product: it is a label chosen when the
// device is added (the REST API of a MEG is the vDCM's).
const (
	ProductVDCM = "vdcm"
	ProductMEG  = "meg"
)

// ValidProduct reports whether p is a known product.
func ValidProduct(p string) bool { return p == ProductVDCM || p == ProductMEG }

// HA roles a registered vDCM can have in the monitor.
var haRoles = map[string]bool{"standalone": true, "main": true, "backup": true, "member": true, "spare": true}

// VDCM is a registered device.
type VDCM struct {
	ID              string
	Name            string
	MgmtHost        string
	RESTPort        int
	MetricsSvcPort  int
	MetricsHostPort int
	TLSMode         string
	TLSFingerprint  string
	HAGroupID       *string
	HARole          string
	// HAGroupName and HAGroupType describe that group (read-only: filled by the store when it reads a device).
	HAGroupName      string
	HAGroupType      string
	Tags             []string
	DeviceName       string
	NodeUUID         string
	SWVersion        string
	Enabled          bool
	RESTState        string
	SvcMetricsState  string
	HostMetricsState string
	// Product is vdcm or meg. NodeType is what the device reports itself in discovery, kept raw and never interpreted.
	Product           string
	NodeType          string
	ReachabilitySince *time.Time
	NodeActive        *bool
	Health            string
	LastDiscoveryAt   *time.Time
	CreatedAt         time.Time
	// UpdatedAt changes whenever the definition (address, TLS, credentials,
	// enabled) is edited; collectors restart their loops when it moves.
	UpdatedAt time.Time

	ReadUser    string
	HasReadPass bool
	PrivUser    string
	HasPrivPass bool
}

// CredInput is a credential ready for storage: the secret is already encrypted.
type CredInput struct {
	Username  string
	SecretEnc string
}

// CredPatch updates a stored credential. A nil Secret keeps the existing one.
type CredPatch struct {
	Username  *string
	SecretEnc *string
}

// Patch changes selected fields; nil means unchanged.
type Patch struct {
	Name            *string
	MgmtHost        *string
	RESTPort        *int
	MetricsSvcPort  *int
	MetricsHostPort *int
	TLSMode         *string
	TLSFingerprint  *string
	HAGroupID       **string // pointer to pointer: set to a value or to null
	HARole          *string
	Tags            *[]string
	Enabled         *bool
	Product         *string
	Read            *CredPatch
	Priv            *CredPatch
	RemovePriv      bool
}

// Filter narrows List.
type Filter struct {
	Health    string
	HAGroupID string
	// Tags limits the list to devices that carry any of these tags (without regard to case and surrounding spaces).
	Tags  []string
	Query string
	// QueryPattern says that Query is a case-insensitive regular expression (a whole-word or regular-expression search:
	// internal/textmatch) and not a plain substring.
	QueryPattern   bool
	IncludeRemoved bool
	// Product limits the list to one product (vdcm or meg); empty means both.
	Product string
}

// StoredCred is a credential as stored.
type StoredCred struct {
	Username  string
	SecretEnc string
}
