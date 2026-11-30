// Package discovery turns a vDCM inventory snapshot into database state:
// entities, edges and correlation keys, with change events. The planning code
// is pure so that its rules (docs/ARCHITECTURE.md §5.3) can be tested without
// a database.
package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/netendpoint"
)

// RemoveAfterMissing is the number of consecutive successful discoveries
// without an entity after which it is soft-deleted.
const RemoveAfterMissing = 2

// StoredEntity is an entity as it is in the database.
type StoredEntity struct {
	ID            string
	Ref           vdcm.Ref
	Name          string
	SwRef         string
	Protocol      string
	ContentHash   string
	MissingCycles int
	Removed       bool
	Attrs         map[string]any
}

// StoredEdge is an edge as it is in the database, identified by entity refs.
type StoredEdge struct {
	From, To  vdcm.Ref
	Kind      vdcm.EdgeKind
	Active    *bool
	AttrsHash string
}

// Change is one field that differs between two versions of an entity.
type Change struct {
	Field string `json:"field"`
	From  any    `json:"from,omitempty"`
	To    any    `json:"to,omitempty"`
}

// EntityUpdate is a changed entity.
type EntityUpdate struct {
	ID      string
	Entity  vdcm.Entity
	Hash    string
	Changes []Change
	Revived bool // it had been soft-deleted and has come back
	// Quiet marks an update whose only difference from the stored entity is a derived attribute (derivedAttrs): it is
	// stored and the topology is recomputed, but it is not a change somebody made, so it writes no config_change event.
	Quiet bool
}

// NewEntity is an entity not seen before.
type NewEntity struct {
	Entity vdcm.Entity
	Hash   string
}

// EntityPlan is what to do with the entities of one vDCM.
type EntityPlan struct {
	Add          []NewEntity
	Update       []EntityUpdate
	ResetMissing []string       // present again after being missing in an earlier cycle
	MarkMissing  []string       // absent in this cycle: increment missing_cycles
	Remove       []StoredEntity // absent for RemoveAfterMissing cycles: soft-delete
	Unchanged    int
}

// Empty reports whether the plan writes nothing.
func (p EntityPlan) Empty() bool {
	return len(p.Add) == 0 && len(p.Update) == 0 && len(p.ResetMissing) == 0 && len(p.MarkMissing) == 0 && len(p.Remove) == 0
}

// ContentHash fingerprints everything discovery stores for an entity except
// the raw payload.
func ContentHash(e vdcm.Entity) string {
	keys := append([]vdcm.Key(nil), e.Keys...)
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		if a.Value != b.Value {
			return a.Value < b.Value
		}
		return a.Direction < b.Direction
	})
	b, _ := json.Marshal(struct {
		SwRef, Name, Protocol string
		Keys                  []vdcm.Key
		Attrs                 map[string]any
	}{e.SwRef, e.Name, e.Protocol, keys, e.Attrs}) // map keys are sorted by encoding/json
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// PlanEntities compares the stored entities of a vDCM with a new snapshot.
// Entities of kinds in inv.FailedKinds are never touched: their list failed, so
// absence proves nothing. The one exception is a processing service of a census family (linear transcode, linear
// encode, ABR) that ProcessingServices/BulkAlternates, read in full, no longer lists: it follows the normal grace.
func PlanEntities(prev []StoredEntity, inv vdcm.Inventory) EntityPlan {
	var plan EntityPlan
	stored := make(map[vdcm.Ref]StoredEntity, len(prev))
	for _, s := range prev {
		stored[s.Ref] = s
	}
	seen := make(map[vdcm.Ref]bool, len(inv.Entities))

	for _, e := range inv.Entities {
		ref := e.Ref()
		if seen[ref] {
			continue // the adapter should not emit duplicates; keep the first
		}
		seen[ref] = true
		hash := ContentHash(e)
		s, ok := stored[ref]
		switch {
		case !ok:
			plan.Add = append(plan.Add, NewEntity{Entity: e, Hash: hash})
		case s.Removed:
			plan.Update = append(plan.Update, EntityUpdate{ID: s.ID, Entity: e, Hash: hash, Revived: true,
				Changes: diffEntity(s, e)})
		case s.ContentHash != hash:
			ch := diffEntity(s, e)
			plan.Update = append(plan.Update, EntityUpdate{ID: s.ID, Entity: e, Hash: hash, Changes: ch,
				Quiet: len(ch) == 0 && derivedDiffers(s, e)})
		default:
			plan.Unchanged++
			if s.MissingCycles > 0 {
				plan.ResetMissing = append(plan.ResetMissing, s.ID)
			}
		}
	}

	for _, s := range prev {
		if s.Removed || seen[s.Ref] {
			continue
		}
		if (inv.KindFailed(s.Ref.Kind) || familyFailed(s, inv)) && !absentFromCensus(s, inv) {
			continue
		}
		if s.MissingCycles+1 >= RemoveAfterMissing {
			plan.Remove = append(plan.Remove, s)
		} else {
			plan.MarkMissing = append(plan.MarkMissing, s.ID)
		}
	}
	return plan
}

// absentFromCensus reports that the device listed its processing services in full and this one, of a family the census
// may age out, is not among them: the failed list of its kind or family then does not hide the absence.
func absentFromCensus(s StoredEntity, inv vdcm.Inventory) bool {
	if s.Ref.Kind != vdcm.KindProcessingService || !inv.ProcessingAbsent(s.Ref.NativeID) {
		return false
	}
	fam, _ := s.Attrs["family"].(string)
	return vdcm.CensusFamily(fam)
}

// familyFailed reports whether the entity belongs to a processing family whose
// list could not be read (for example DecodeServices answering 403 to a guest
// account): its absence proves nothing.
func familyFailed(s StoredEntity, inv vdcm.Inventory) bool {
	if len(inv.FailedFamilies) == 0 {
		return false
	}
	fam, _ := s.Attrs["family"].(string)
	for _, f := range inv.FailedFamilies {
		if f == fam && fam != "" {
			return true
		}
	}
	return false
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// derivedAttrs are attributes that are computed from other attributes of the same entity (the real network endpoint
// of an SRT or RIST stream, from mode, receptionPort, destination, sourceIp and the interface). A change of what they
// derive from is listed under its own name; the derived value is not listed again, and an update that only adds or
// rewrites them (the first inventory after a release that introduces one) is not a configuration change.
var derivedAttrs = map[string]bool{netendpoint.AttrEndpoint: true, netendpoint.AttrAddress: true}

// derivedDiffers reports whether a derived attribute differs between the stored entity and the new one.
func derivedDiffers(old StoredEntity, e vdcm.Entity) bool {
	for k := range derivedAttrs {
		if jsonString(old.Attrs[k]) != jsonString(e.Attrs[k]) {
			return true
		}
	}
	return false
}

// diffEntity lists the fields that differ, to one level of attributes. Derived attributes are not listed.
func diffEntity(old StoredEntity, e vdcm.Entity) []Change {
	var out []Change
	if old.Name != e.Name {
		out = append(out, Change{"name", old.Name, e.Name})
	}
	if old.SwRef != e.SwRef {
		out = append(out, Change{"sw_ref", old.SwRef, e.SwRef})
	}
	if old.Protocol != e.Protocol {
		out = append(out, Change{"protocol", old.Protocol, e.Protocol})
	}
	names := map[string]bool{}
	for k := range old.Attrs {
		if !derivedAttrs[k] {
			names[k] = true
		}
	}
	for k := range e.Attrs {
		if !derivedAttrs[k] {
			names[k] = true
		}
	}
	sorted := make([]string, 0, len(names))
	for k := range names {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		if jsonString(old.Attrs[k]) != jsonString(e.Attrs[k]) {
			out = append(out, Change{"attrs." + k, old.Attrs[k], e.Attrs[k]})
		}
	}
	return out
}

// EdgePlan is what to do with the edges of one vDCM.
type EdgePlan struct {
	Add    []vdcm.Edge
	Update []vdcm.Edge
	Remove []StoredEdge
	Same   int
}

func edgeKey(kind vdcm.EdgeKind, from, to vdcm.Ref) string {
	return fmt.Sprintf("%s|%s|%s", kind, from, to)
}

// EdgeAttrsHash fingerprints an edge's attributes.
func EdgeAttrsHash(attrs map[string]any) string {
	if len(attrs) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(jsonString(attrs)))
	return hex.EncodeToString(sum[:8])
}

func sameBool(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// MarkedMissingRefs returns the refs of the stored entities that the plan only marks missing (the first absence): they
// stay live for one more discovery, so their edges must stay too (PlanEdges, held).
func MarkedMissingRefs(prev []StoredEntity, plan EntityPlan) map[vdcm.Ref]bool {
	if len(plan.MarkMissing) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(plan.MarkMissing))
	for _, id := range plan.MarkMissing {
		ids[id] = true
	}
	held := make(map[vdcm.Ref]bool, len(ids))
	for _, s := range prev {
		if ids[s.ID] {
			held[s.Ref] = true
		}
	}
	return held
}

// PlanEdges compares stored edges with the snapshot's. Edges with an endpoint
// of a failed kind are left alone. knownRefs are the entities that exist after
// the entity plan is applied; an edge to an unknown entity is dropped.
//
// held are the entities that are only marked missing (MarkedMissingRefs): the
// grace period of RemoveAfterMissing applies to their edges as well, so a
// stored edge with a held endpoint is kept even when the snapshot does not
// repeat it. It goes with the entity when that is removed (Apply deletes the
// edges of a removed entity), or stays when the entity comes back. Without the
// grace the still-live entity would be an isolated node for one cycle, and an
// isolated output service is a service of its own to the engine. Everything
// else is unchanged: an edge between two present entities that vanishes is
// removed at once, and an edge the snapshot does report is added or updated
// whatever the state of its endpoints. held may be nil.
func PlanEdges(prev []StoredEdge, inv vdcm.Inventory, known, held map[vdcm.Ref]bool) EdgePlan {
	var plan EdgePlan
	old := make(map[string]StoredEdge, len(prev))
	for _, e := range prev {
		old[edgeKey(e.Kind, e.From, e.To)] = e
	}
	seen := map[string]bool{}
	for _, e := range inv.Edges {
		if !known[e.From] || !known[e.To] {
			continue
		}
		k := edgeKey(e.Kind, e.From, e.To)
		if seen[k] {
			continue
		}
		seen[k] = true
		o, ok := old[k]
		switch {
		case !ok:
			plan.Add = append(plan.Add, e)
		case !sameBool(o.Active, e.Active) || o.AttrsHash != EdgeAttrsHash(e.Attrs):
			plan.Update = append(plan.Update, e)
		default:
			plan.Same++
		}
	}
	for _, o := range prev {
		k := edgeKey(o.Kind, o.From, o.To)
		if seen[k] || inv.KindFailed(o.From.Kind) || inv.KindFailed(o.To.Kind) || held[o.From] || held[o.To] {
			continue
		}
		plan.Remove = append(plan.Remove, o)
	}
	return plan
}
