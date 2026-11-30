package vdcm

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"vdcm-monitor/internal/redgroup"
)

// builder turns a snapshot of raw lists into entities and edges. It does no
// I/O; every method is a deterministic function of the snapshot, the device
// info and the options.
type builder struct {
	s    *snapshot
	dev  DeviceInfo
	ifs  InterfaceTable
	opts InventoryOptions
	ph   map[string]struct{}

	ents    []Entity
	entIdx  map[Ref]int
	edges   []Edge
	edgeIdx map[edgeID]int

	warnings       []string
	faults         []string // the warnings that are device faults, not an account or release that lacks a list
	failures       []EndpointFailure
	failedKinds    map[Kind]bool // every kind that may be incomplete (internal)
	reportedKinds  map[Kind]bool // the kinds Inventory.FailedKinds reports
	failedFamilies []string

	// Lookups filled while building.
	srtOverlay     map[string]srtSourceItemDTO // sourceId -> srtSource identity
	svcsOfSource   map[string]int              // source id -> number of input services
	svcsOfTS       map[string]int              // output TS id -> number of output services
	descrambled    map[string]Ref              // descrambledServiceId -> upstream
	profileOwner   map[string]Ref              // profile serviceId -> processing service
	pipOwner       map[string]Ref              // pip serviceId -> processing service
	upstreamOf     map[string]upstreamRef      // output service id -> its routing source
	procOutputs    []procOutput                // outputs[] of processing services, for fallbacks
	mainInput      map[string]string           // processing id -> configured input service id
	facts          map[string]srcFacts         // source id -> facts
	tsFacts        map[string]tsFacts          // output TS id -> facts
	procAlias      map[string]Ref              // every id that names a processing service
	profileByName  map[string]Ref              // "<owner>/<profileId>" -> profile
	outputTSByName map[string]string           // output TS name -> id
	packagedTS     map[string]bool             // output TS ids read by a packager
	svcPolicy      map[string]redgroup.Policy  // processing id -> processing.serviceBackup, for svc_alternate
	groups         []Group
	unresolved     int
}

type edgeID struct {
	from, to Ref
	kind     EdgeKind
}

// upstreamRef is what an output service is routed from.
type upstreamRef struct {
	ref  Ref
	kind string // input, processed, descrambled
}

// procOutput remembers one outputs[] entry of an ABR or linear service.
type procOutput struct {
	owner     Ref    // the processing service
	profileID string // ABR: videoProfileId (profileId string of the owner's profile)
	pipOrMain string // linear: processingServiceId
	os        *outputServiceDTO
}

func newBuilder(s *snapshot, dev DeviceInfo, opts InventoryOptions) *builder {
	return &builder{
		s: s, dev: dev, ifs: InterfaceTable(dev.Interfaces), opts: opts, ph: opts.placeholders(),
		entIdx: map[Ref]int{}, edgeIdx: map[edgeID]int{}, failedKinds: map[Kind]bool{}, reportedKinds: map[Kind]bool{},
		srtOverlay: map[string]srtSourceItemDTO{}, svcsOfSource: map[string]int{}, svcsOfTS: map[string]int{},
		descrambled: map[string]Ref{}, profileOwner: map[string]Ref{}, pipOwner: map[string]Ref{},
		upstreamOf: map[string]upstreamRef{}, mainInput: map[string]string{}, packagedTS: map[string]bool{},
		facts: map[string]srcFacts{}, tsFacts: map[string]tsFacts{}, procAlias: map[string]Ref{},
		profileByName: map[string]Ref{}, outputTSByName: map[string]string{}, svcPolicy: map[string]redgroup.Policy{},
	}
}

// buildInventory is the pure mapping from a snapshot to an Inventory.
func buildInventory(s *snapshot, dev DeviceInfo, opts InventoryOptions) Inventory {
	b := newBuilder(s, dev, opts)
	b.noteFailures()
	b.indexSRT()
	b.addSources()
	b.addTSBackup()
	b.countServices()
	b.addInputServices()
	b.addDescrambling()
	b.addProcessing()
	b.addProcessingAlternates()
	b.addOutputTSs()
	b.addRoutings()
	b.addProcessingOutputFallback()
	b.addOutputAlternates()
	b.addTSRoutings()
	b.addPackagers()
	b.addBlocks()
	b.groups = b.buildGroups()
	return b.finish()
}

// ---- failures -----------------------------------------------------------------

func listState[T any](l *listing[T]) (string, *EndpointFailure, int) {
	return l.path, l.fail, l.skipped
}

// listKinds says which entity kinds a list feeds. exclusive kinds come only
// from that list; shared kinds (processing_service) also come from others.
type listKinds struct {
	exclusive []Kind
	shared    []Kind
	family    string // processing family of the list, "" when not a processing list
}

// capabilityOff reports whether a failure only says that this account or
// release does not offer the list (403, 404, 410), as opposed to a device
// fault (500) or an unreadable payload.
func capabilityOff(err error) bool {
	return errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotSupported)
}

// note records a failed or partially read list. failedKinds (internal) holds
// every kind that may be incomplete; reportedKinds is what Inventory.FailedKinds
// carries: a shared kind is reported unless the only failures touching it are
// capability-off, in which case the family is reported instead.
func (b *builder) note(path string, fail *EndpointFailure, skipped int, lk listKinds) {
	if fail == nil && skipped == 0 {
		return
	}
	if fail != nil {
		w := fmt.Sprintf("inventory list %s failed: %v", fail.Path, fail.Err)
		b.warnings = append(b.warnings, w)
		if !capabilityOff(fail.Err) {
			b.faults = append(b.faults, w)
		}
		b.failures = append(b.failures, *fail)
	}
	if skipped > 0 {
		w := fmt.Sprintf("inventory list %s: %d item(s) could not be decoded and were skipped", path, skipped)
		b.warnings = append(b.warnings, w)
		b.faults = append(b.faults, w)
	}
	for _, k := range lk.exclusive {
		b.failedKinds[k], b.reportedKinds[k] = true, true
	}
	for _, k := range lk.shared {
		b.failedKinds[k] = true
		if skipped > 0 || (fail != nil && !capabilityOff(fail.Err)) {
			b.reportedKinds[k] = true
		}
	}
	if lk.family != "" {
		b.failedFamilies = appendUnique(b.failedFamilies, lk.family)
	}
}

// noteFailures records failed lists and the entity kinds they leave incomplete.
func (b *builder) noteFailures() {
	s := b.s
	b.warnings = append(b.warnings, s.recovered...)
	only := func(k ...Kind) listKinds { return listKinds{exclusive: k} }
	proc := func(family string, excl ...Kind) listKinds {
		return listKinds{exclusive: excl, shared: []Kind{KindProcessingService}, family: family}
	}
	p, f, n := listState(&s.sources)
	b.note(p, f, n, only(KindSource))
	p, f, n = listState(&s.backup)
	b.note(p, f, n, listKinds{})
	p, f, n = listState(&s.srt)
	b.note(p, f, n, listKinds{})
	p, f, n = listState(&s.inputs)
	b.note(p, f, n, only(KindInputService))
	p, f, n = listState(&s.routings)
	b.note(p, f, n, only(KindOutputService))
	p, f, n = listState(&s.outputTSs)
	b.note(p, f, n, only(KindOutputTS))
	p, f, n = listState(&s.tsRoutings)
	b.note(p, f, n, only(KindOutputLTTS))
	p, f, n = listState(&s.abr)
	b.note(p, f, n, proc(famABR, KindProfile))
	p, f, n = listState(&s.abrEncode)
	b.note(p, f, n, proc(famABREnc, KindProfile))
	p, f, n = listState(&s.linearTrans)
	b.note(p, f, n, proc(famLinearTr))
	p, f, n = listState(&s.linearEncode)
	b.note(p, f, n, proc(famLinearEn))
	p, f, n = listState(&s.decode)
	b.note(p, f, n, proc(famDecode, KindDecodeOutput))
	p, f, n = listState(&s.descrambling)
	b.note(p, f, n, listKinds{})
	p, f, n = listState(&s.packagers)
	b.note(p, f, n, only(KindPackager, KindPackagerFormat))
	p, f, n = listState(&s.procAlts)
	b.note(p, f, n, listKinds{})
	p, f, n = listState(&s.outAlts)
	b.note(p, f, n, listKinds{})
	p, f, n = listState(&s.outSvcs)
	b.note(p, f, n, listKinds{})
}

// processingListsFailed reports whether any list that carries processing
// service detail failed, which is when processing services are rebuilt from
// ProcessingServices/BulkAlternates.
func (b *builder) processingListsFailed() bool {
	s := b.s
	return !s.abr.ok() || !s.abrEncode.ok() || !s.linearTrans.ok() || !s.linearEncode.ok() || !s.decode.ok()
}

// ---- entity and edge storage ---------------------------------------------------

func (b *builder) has(r Ref) bool { _, ok := b.entIdx[r]; return ok }

// add stores an entity; a second entity with the same identity is ignored.
func (b *builder) add(e Entity) bool {
	if e.NativeID == "" {
		return false
	}
	if e.Attrs == nil {
		e.Attrs = map[string]any{}
	}
	r := e.Ref()
	if _, dup := b.entIdx[r]; dup {
		return false
	}
	b.entIdx[r] = len(b.ents)
	b.ents = append(b.ents, e)
	return true
}

func (b *builder) entity(r Ref) *Entity {
	if i, ok := b.entIdx[r]; ok {
		return &b.ents[i]
	}
	return nil
}

// edge adds a relation; an existing one with the same ends and kind is
// enriched (Active and attributes the first lacked).
func (b *builder) edge(from, to Ref, kind EdgeKind, active *bool, attrs map[string]any) {
	if from.NativeID == "" || to.NativeID == "" {
		return
	}
	id := edgeID{from, to, kind}
	if i, ok := b.edgeIdx[id]; ok {
		e := &b.edges[i]
		if e.Active == nil {
			e.Active = active
		}
		for k, v := range attrs {
			if _, has := e.Attrs[k]; !has {
				if e.Attrs == nil {
					e.Attrs = map[string]any{}
				}
				e.Attrs[k] = v
			}
		}
		return
	}
	b.edgeIdx[id] = len(b.edges)
	b.edges = append(b.edges, Edge{From: from, To: to, Kind: kind, Active: active, Attrs: attrs})
}

// ---- finishing -------------------------------------------------------------------

// finish drops edges whose ends are neither in the snapshot nor in a kind that
// failed to load, then orders everything deterministically.
func (b *builder) finish() Inventory {
	var edges []Edge
	dropped := 0
	for _, e := range b.edges {
		if b.endpointOK(e.From) && b.endpointOK(e.To) {
			edges = append(edges, e)
			continue
		}
		dropped++
	}
	if dropped > 0 {
		b.warnings = append(b.warnings, fmt.Sprintf("%d relation(s) refer to entities that do not exist in the device lists and were left out", dropped))
	}
	if b.unresolved > 0 {
		b.warnings = append(b.warnings, fmt.Sprintf("%d alternate or routing source(s) could not be resolved to a known service", b.unresolved))
	}
	sortEntities(b.ents)
	sortEdges(edges)
	kinds := make([]Kind, 0, len(b.reportedKinds))
	for k := range b.reportedKinds {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool { return kindRank(kinds[i]) < kindRank(kinds[j]) })
	sort.Strings(b.failedFamilies)
	return Inventory{Entities: b.ents, Edges: edges, Groups: b.groups, GroupsComplete: b.groupsComplete(),
		Warnings: b.warnings, Faults: b.faults, FailedKinds: kinds, FailedFamilies: b.failedFamilies,
		ProcessingCensus: b.processingCensus(), Failures: b.failures}
}

// processingCensus returns the processingServiceId of ProcessingServices/BulkAlternates when that list was read in
// full and listed at least one service; otherwise nil, because an unread, partly read or empty list proves no absence.
func (b *builder) processingCensus() map[string]bool {
	if !b.s.procAlts.ok() {
		return nil
	}
	var census map[string]bool
	for _, it := range b.s.procAlts.items {
		id := it.v.ProcessingServiceID.trimmed()
		if id == "" {
			continue
		}
		if census == nil {
			census = map[string]bool{}
		}
		census[id] = true
	}
	return census
}

func kindRank(k Kind) int {
	for i, o := range kindOrder() {
		if o == k {
			return i
		}
	}
	return len(kindOrder())
}

func (b *builder) endpointOK(r Ref) bool {
	return b.has(r) || b.failedKinds[r.Kind]
}

// ---- small shared helpers ----------------------------------------------------------

// joinLabel joins non-empty parts with a space.
func joinLabel(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

func (b *builder) markDetailUnavailable(e *Entity, why string) {
	e.Attrs["detailUnavailable"] = true
	if why != "" {
		e.Attrs["detailUnavailableReason"] = why
	}
}
