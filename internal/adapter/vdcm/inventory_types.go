package vdcm

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Kind is the entity kind (docs/ARCHITECTURE.md section 6.2).
type Kind string

// Entity kinds.
const (
	KindSource            Kind = "source"
	KindInputService      Kind = "input_service"
	KindProcessingService Kind = "processing_service"
	KindProfile           Kind = "profile"
	KindOutputService     Kind = "output_service"
	KindOutputTS          Kind = "output_ts"
	KindOutputLTTS        Kind = "output_ltts"
	KindPackager          Kind = "packager"
	KindPackagerFormat    Kind = "packager_format"
	KindDecodeOutput      Kind = "decode_output"
)

// kindOrder fixes the order of entities in a snapshot.
func kindOrder() []Kind {
	return []Kind{
		KindSource, KindInputService, KindProcessingService, KindProfile, KindOutputService,
		KindOutputTS, KindOutputLTTS, KindPackager, KindPackagerFormat, KindDecodeOutput,
	}
}

// EdgeKind is the relation between two entities. Direction of each kind is
// documented in the package README.
type EdgeKind string

// Edge kinds.
const (
	// EdgeContains is structural, parent to child: source to input service,
	// processing service to profile, output TS to output service, packager to
	// format.
	EdgeContains EdgeKind = "contains"
	// EdgeRoutes carries a stream towards an output service: input service,
	// profile or processing service to output service.
	EdgeRoutes EdgeKind = "routes"
	// EdgeProcesses feeds a processing service from an input service, and
	// connects a decode processing service to its decode output.
	EdgeProcesses EdgeKind = "processes"
	// EdgeTSBackup connects a main source to one of its backup TSs.
	EdgeTSBackup EdgeKind = "ts_backup"
	// EdgeAlternate is an alternate input of a processing or output service.
	EdgeAlternate EdgeKind = "alternate"
	// EdgeBackup is a backup of an alternate or a merged service.
	EdgeBackup EdgeKind = "backup"
	// EdgeMerge is a service merged into an output service.
	EdgeMerge EdgeKind = "merge"
	// EdgePackages connects a packager to each output TS it reads (ats[].outputTSId).
	EdgePackages EdgeKind = "packages"
	// EdgeTSRoutes connects a source to a loop-through output TS.
	EdgeTSRoutes EdgeKind = "ts_routes"
)

// Direction says on which side of the device a key sits.
type Direction string

// Key directions. Service-level entities that sit inside the device
// (processing services, profiles) carry DirNone.
const (
	DirIn   Direction = "in"
	DirOut  Direction = "out"
	DirNone Direction = ""
)

// KeyType names a correlation key (docs/ARCHITECTURE.md section 7.2).
type KeyType string

// Correlation key types.
const (
	KeyChannelID KeyType = "channel_id"
	KeySyncID    KeyType = "sync_id"
	KeyUDP       KeyType = "udp"
	KeySRT       KeyType = "srt"
	KeyRIST      KeyType = "rist"
	KeyZixi      KeyType = "zixi"
	KeyRTMP      KeyType = "rtmp"
	KeyHTTPTS    KeyType = "http_ts"
	KeyABRURL    KeyType = "abr_url"
	KeyTSIdent   KeyType = "ts_ident"
	KeySvcIdent  KeyType = "svc_ident"
)

// Key is one normalised correlation key of an entity.
type Key struct {
	Type      KeyType
	Value     string
	Direction Direction
	// Attrs carries what is stored beside the key, for example "sender" on a
	// udp key, "streamId" and "mode" on an srt key, "leg" for a backup leg.
	Attrs map[string]string
}

// Ref identifies an entity within one device.
type Ref struct {
	Kind     Kind
	NativeID string
}

func (r Ref) String() string { return fmt.Sprintf("%s/%s", r.Kind, r.NativeID) }

// Entity is one discovered object of a vDCM.
type Entity struct {
	Kind     Kind
	NativeID string // the device resource id (UUID)
	SwRef    string // "1-65532-4--"; empty when the API does not give one
	Name     string
	// Protocol is the normalised transport: UDP, SRT, RIST, ZIXI, RTMP, HLS,
	// DASH, HTTP, TSFILE, ASI, SDI ... Empty for entities without one.
	Protocol string
	Keys     []Key
	Attrs    map[string]any
	// Raw is the payload item the entity was built from, kept so that a mapping
	// bug can be fixed and replayed without polling again.
	Raw json.RawMessage
}

// Ref returns the entity's identity.
func (e Entity) Ref() Ref { return Ref{Kind: e.Kind, NativeID: e.NativeID} }

// Edge is a relation between two entities of the same device.
type Edge struct {
	From Ref
	To   Ref
	Kind EdgeKind
	// Active is the activeState of the leg: nil when the API does not say.
	Active *bool
	Attrs  map[string]any
}

// EndpointFailure records one inventory call that failed on its own.
type EndpointFailure struct {
	Path string
	Err  error
}

// Inventory is a topology snapshot of one vDCM.
type Inventory struct {
	Entities []Entity
	Edges    []Edge
	// Groups are the redundancy groups of the device (WP1 fills them; docs/REDUNDANCY_REBUILD.md A.1).
	Groups []Group
	// GroupsComplete is true only when Sources, Sources/Backup, both BulkAlternates, OutputServiceRoutings and
	// InputServices were read in full this cycle. Otherwise the store must not delete any group.
	GroupsComplete bool
	// Warnings are human-readable notes about failed calls and skipped items.
	Warnings []string
	// Faults are the Warnings that point at a fault of the device or of a payload (HTTP 500, an undecodable item). A list
	// that this account or release does not offer (403, 404, 410: DecodeServices for a guest) is a Warning only.
	Faults []string
	// FailedKinds lists the entity kinds whose list failed or was only
	// partially read. The caller must not soft-delete entities of these kinds
	// after this snapshot.
	FailedKinds []Kind
	// FailedFamilies lists the processing families (Attrs["family"]: abr,
	// abr_encode, linear_transcode, linear_encode, decode) whose list could not
	// be read. processing_service is a shared kind, so when the only failures
	// are 403/404/410 (the account or release does not offer the list, for
	// example DecodeServices for a guest) it is not in FailedKinds; the caller
	// must still not soft-delete processing services of these families.
	FailedFamilies []string
	// ProcessingCensus is the set of processingServiceId that ProcessingServices/BulkAlternates listed in this snapshot. It is nil unless
	// that list was read in full (no failure, no skipped item) and was not empty: nil means "no census, conclude nothing".
	ProcessingCensus map[string]bool
	// Failures are the failed calls behind Warnings and FailedKinds.
	Failures []EndpointFailure
}

// ProcessingAbsent reports that the device listed its processing services and this one is not among them.
func (inv Inventory) ProcessingAbsent(nativeID string) bool {
	return inv.ProcessingCensus != nil && !inv.ProcessingCensus[nativeID]
}

// CensusFamily reports whether absence from the processing census may age out a processing service of this family
// (Attrs["family"]). The first release restricts it to the families that the captures prove BulkAlternates lists:
// linear transcode, linear encode and ABR. Decode, ABR encode and an unknown family keep never being soft-deleted
// while their list failed.
func CensusFamily(family string) bool {
	return family == famLinearTr || family == famLinearEn || family == famABR
}

// Partial reports whether any list failed or was only partly read.
func (inv Inventory) Partial() bool { return len(inv.Failures) > 0 }

// Degraded reports whether a list failed for a reason other than the account or release not offering it.
func (inv Inventory) Degraded() bool { return len(inv.Faults) > 0 }

// KindFailed reports whether k is in FailedKinds.
func (inv Inventory) KindFailed(k Kind) bool {
	for _, f := range inv.FailedKinds {
		if f == k {
			return true
		}
	}
	return false
}

// Find returns the entity with the given identity.
func (inv Inventory) Find(kind Kind, nativeID string) (Entity, bool) {
	for _, e := range inv.Entities {
		if e.Kind == kind && e.NativeID == nativeID {
			return e, true
		}
	}
	return Entity{}, false
}

// ByKind returns the entities of one kind in snapshot order.
func (inv Inventory) ByKind(kind Kind) []Entity {
	var out []Entity
	for _, e := range inv.Entities {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// EdgesOf returns the edges of one kind.
func (inv Inventory) EdgesOf(kind EdgeKind) []Edge {
	var out []Edge
	for _, e := range inv.Edges {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// HasEdge reports whether an edge of the kind exists between the entities.
func (inv Inventory) HasEdge(kind EdgeKind, from, to Ref) bool {
	for _, e := range inv.Edges {
		if e.Kind == kind && e.From == from && e.To == to {
			return true
		}
	}
	return false
}

// DefaultPlaceholderChannelIDs are channel IDs that carry no identity.
// "content_name" is what the metrics report for streams whose REST channelId
// is empty.
func DefaultPlaceholderChannelIDs() []string { return []string{"content_name"} }

// InventoryOptions tunes one Inventory call. The zero value is usable.
type InventoryOptions struct {
	// PlaceholderChannelIDs lists channel IDs that produce no channel_id key,
	// compared case-insensitively. nil means DefaultPlaceholderChannelIDs; an
	// empty non-nil slice disables the filter.
	PlaceholderChannelIDs []string
	// Device supplies an already read DeviceInfo (interfaces for unicast and
	// listener keys, ComponentHandling). When nil, Inventory reads it.
	Device *DeviceInfo
	// ComponentHandling overrides the value from Device. "Managed" selects the
	// v2 ABR and routing endpoints.
	ComponentHandling string
	// Resolve maps a host name to IP addresses for srt/rist/zixi keys. The
	// adapter never resolves names itself; when nil, a key is emitted for the
	// name only.
	Resolve func(host string) []string
	// Concurrency bounds parallel list requests; default 4.
	Concurrency int
}

func (o InventoryOptions) placeholders() map[string]struct{} {
	list := o.PlaceholderChannelIDs
	if list == nil {
		list = DefaultPlaceholderChannelIDs()
	}
	m := make(map[string]struct{}, len(list))
	for _, p := range list {
		m[foldChannelID(p)] = struct{}{}
	}
	return m
}

// sortEntities orders entities by kind, then by their position in the lists
// they were read from (the order they were appended in).
func sortEntities(es []Entity) {
	rank := map[Kind]int{}
	for i, k := range kindOrder() {
		rank[k] = i
	}
	sort.SliceStable(es, func(i, j int) bool { return rank[es[i].Kind] < rank[es[j].Kind] })
}

// sortEdges makes edge order deterministic.
func sortEdges(es []Edge) {
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.From != b.From {
			return a.From.String() < b.From.String()
		}
		return a.To.String() < b.To.String()
	})
}
