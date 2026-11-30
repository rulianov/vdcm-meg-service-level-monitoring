// Package service groups discovered entities into logical services
// (docs/ARCHITECTURE.md §7.3 steps 6-7, single-device part) and keeps their
// identity stable across discoveries.
package service

import (
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Member roles within a service.
const (
	RoleInput      = "input"
	RoleProcessing = "processing"
	RoleProfile    = "profile"
	RoleOutput     = "output"
	RolePackager   = "packager"
	RoleDecodeOut  = "decode_output"
	RoleSource     = "source"
	RoleOutputTS   = "output_ts"
	// RoleReceiver marks an input that receives a service's stream and forwards none of it (the correlation
	// engine adds such inputs to the upstream service, docs/ARCHITECTURE.md §7.3 step 6a). Build never
	// produces it.
	RoleReceiver = "receiver"
)

// Component is one service found in an inventory.
type Component struct {
	// Anchor identifies the service across discoveries: the smallest native ID
	// of its delivery entities (output services and decode outputs).
	Anchor string
	Name   string
	// Members maps entity ref -> role.
	Members   map[vdcm.Ref]string
	Functions []string
	Delivery  []vdcm.Ref
	// ChannelID is the first non-empty channelId among the members, preferring
	// the processing service, then the output TS, then the source.
	ChannelID string
	// Warnings are one-line remarks about the shape of the component, for the operator and the correlation report (a
	// packager that unions several programmes). Always empty until WP13 fills them (docs/REDUNDANCY_DELTAS.md 2.8).
	Warnings []string
	// Legs maps each member with the role RoleLeg to the kind of edge that made it a leg of this service ("alternate",
	// "backup", "merge", "ts_backup"), for diagnostics. Nil unless Options.CarryOnly (docs/REDUNDANCY_REBUILD.md A.7 rule 5).
	Legs map[vdcm.Ref]string
}

// graph nodes are the service-level entities: a source TS or an output TS can
// carry several services, so they are members of services, not connectors.
func isNode(k vdcm.Kind) bool {
	switch k {
	case vdcm.KindInputService, vdcm.KindProcessingService, vdcm.KindProfile, vdcm.KindOutputService,
		vdcm.KindDecodeOutput, vdcm.KindPackager:
		return true
	}
	return false
}

func isDelivery(k vdcm.Kind) bool { return k == vdcm.KindOutputService || k == vdcm.KindDecodeOutput }

type dsu struct{ parent map[vdcm.Ref]vdcm.Ref }

func (d *dsu) find(x vdcm.Ref) vdcm.Ref {
	for d.parent[x] != x {
		d.parent[x] = d.parent[d.parent[x]]
		x = d.parent[x]
	}
	return x
}

func (d *dsu) union(a, b vdcm.Ref) {
	ra, rb := d.find(a), d.find(b)
	if ra != rb {
		d.parent[ra] = rb
	}
}

// Build finds the services of one vDCM inventory. Input services that feed no
// output are not services (docs/OPEN_QUESTIONS.md A-2). It is the legacy model: BuildWith with no options.
func Build(entities []vdcm.Entity, edges []vdcm.Edge) []Component {
	return BuildWith(entities, edges, Options{})
}

// buildComponents is the body of BuildWith. With the zero Options it behaves exactly as Build always did.
func buildComponents(entities []vdcm.Entity, edges []vdcm.Edge, opt Options) []Component {
	comps, _ := buildDetailed(entities, edges, opt)
	return comps
}

// BuildDetailed is BuildWith that also says what became of each of opt.Overrides.
func BuildDetailed(entities []vdcm.Entity, edges []vdcm.Edge, opt Options) ([]Component, []OverrideVerdict) {
	return buildDetailed(entities, edges, opt)
}

func buildDetailed(entities []vdcm.Entity, edges []vdcm.Edge, opt Options) ([]Component, []OverrideVerdict) {
	byRef := make(map[vdcm.Ref]vdcm.Entity, len(entities))
	for _, e := range entities {
		byRef[e.Ref()] = e
	}

	// Output services of each output TS and formats of each packager.
	servicesOfTS := map[vdcm.Ref][]vdcm.Ref{}
	formatsOf := map[vdcm.Ref][]vdcm.Ref{}
	inputsOfSource := map[vdcm.Ref][]vdcm.Ref{}
	packagerOf := map[vdcm.Ref]vdcm.Ref{}
	var packages []vdcm.Edge
	for _, e := range edges {
		switch {
		case e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindOutputTS && e.To.Kind == vdcm.KindOutputService:
			servicesOfTS[e.From] = append(servicesOfTS[e.From], e.To)
		case e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindPackager && e.To.Kind == vdcm.KindPackagerFormat:
			formatsOf[e.From] = append(formatsOf[e.From], e.To)
			packagerOf[e.To] = e.From
		case e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindSource && e.To.Kind == vdcm.KindInputService:
			inputsOfSource[e.From] = append(inputsOfSource[e.From], e.To)
		case e.Kind == vdcm.EdgePackages:
			packages = append(packages, e)
		}
	}

	// connect forms the connected components of the service-level entities: processing chains, profiles, packagers, the processing services
	// of one programme of a fan-out (fos), the input service of a fan-out joining none of them (skip), and the operator's one-programme joins.
	connect := func(fos []fanout, skip map[[2]vdcm.Ref]bool, joins [][]vdcm.Ref) *dsu {
		d := &dsu{parent: map[vdcm.Ref]vdcm.Ref{}}
		for _, e := range entities {
			if isNode(e.Kind) {
				d.parent[e.Ref()] = e.Ref()
			}
		}
		for _, f := range fos {
			for _, g := range f.groups {
				for _, p := range g[1:] {
					d.union(g[0], p) // processing services of one programme stay one component
				}
			}
		}
		for _, e := range edges {
			if _, ok := d.parent[e.From]; !ok {
				continue
			}
			if _, ok := d.parent[e.To]; !ok {
				continue
			}
			switch e.Kind {
			case vdcm.EdgeProcesses, vdcm.EdgeRoutes:
				if skip[[2]vdcm.Ref{e.From, e.To}] {
					continue
				}
				d.union(e.From, e.To)
			case vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge:
				// Legs of a redundancy group. In the carry-only model they never join services: a programme that is
				// the alternate or the backup of another one is a different service.
				if !opt.CarryOnly {
					d.union(e.From, e.To)
				}
			case vdcm.EdgeContains:
				if e.From.Kind == vdcm.KindProcessingService && e.To.Kind == vdcm.KindProfile {
					d.union(e.From, e.To)
				}
			}
		}
		// A packager reads the output TS of the service it packages.
		for _, e := range packages {
			for _, svc := range servicesOfTS[e.To] {
				if _, ok := d.parent[svc]; ok {
					d.union(e.From, svc)
				}
			}
		}
		for _, j := range joins {
			for _, r := range j[1:] {
				if _, ok := d.parent[j[0]]; !ok {
					break
				}
				if _, ok := d.parent[r]; ok {
					d.union(j[0], r)
				}
			}
		}
		return d
	}

	// A fan-out of one input into differently named programmes: the input service does not join them (programmes.go).
	var fanouts []fanout
	if opt.SplitProgrammes {
		fanouts = programmeFanouts(byRef, edges)
	}
	d := connect(fanouts, fanoutSkips(fanouts), nil)
	var verdicts []OverrideVerdict
	if opt.SplitProgrammes && len(opt.Overrides) > 0 {
		d, fanouts, verdicts = applyOverrides(opt.Overrides, byRef, edges, fanouts, d, connect, func(r vdcm.Ref) []vdcm.Ref {
			e, ok := byRef[r]
			if !ok {
				return nil
			}
			switch {
			case isNode(e.Kind):
				return []vdcm.Ref{r}
			case e.Kind == vdcm.KindOutputTS:
				return servicesOfTS[r]
			case e.Kind == vdcm.KindSource:
				return inputsOfSource[r]
			case e.Kind == vdcm.KindPackagerFormat:
				if p, ok := packagerOf[r]; ok {
					return []vdcm.Ref{p}
				}
			}
			return nil
		})
	}

	groups := map[vdcm.Ref][]vdcm.Ref{}
	for r := range d.parent {
		root := d.find(r)
		groups[root] = append(groups[root], r)
	}

	// Context members: the source TS of each input service and the output TS of
	// each output service.
	sourceOf := map[vdcm.Ref]vdcm.Ref{}
	outTSOf := map[vdcm.Ref]vdcm.Ref{}
	backups := tsBackups(byRef, edges)
	for _, e := range edges {
		if e.Kind != vdcm.EdgeContains {
			continue
		}
		switch {
		case e.From.Kind == vdcm.KindSource && e.To.Kind == vdcm.KindInputService:
			sourceOf[e.To] = e.From
		case e.From.Kind == vdcm.KindOutputTS && e.To.Kind == vdcm.KindOutputService:
			outTSOf[e.To] = e.From
		}
	}

	// The shared input service of a fan-out is a member of the component of every programme (its source TS comes with it below).
	for _, f := range fanouts {
		for _, g := range f.groups {
			root := d.find(g[0])
			if !containsRef(groups[root], f.input) {
				groups[root] = append(groups[root], f.input)
			}
		}
	}

	var legsOf map[vdcm.Ref][]legEdge
	var programmes map[vdcm.Ref][]vdcm.Ref
	if opt.CarryOnly {
		legsOf = legEdgesByOwner(byRef, d, edges)
		programmes = programmesOfSources(byRef, edges)
	}

	var out []Component
	for _, refs := range groups {
		var delivery []vdcm.Ref
		for _, r := range refs {
			if isDelivery(r.Kind) {
				delivery = append(delivery, r)
			}
		}
		if len(delivery) == 0 {
			continue // an unrouted input, or a packager without a service
		}
		sort.Slice(delivery, func(i, j int) bool { return delivery[i].NativeID < delivery[j].NativeID })
		c := Component{Anchor: delivery[0].NativeID, Members: map[vdcm.Ref]string{}, Delivery: delivery}
		for _, r := range refs {
			c.Members[r] = roleOf(r.Kind)
			if s, ok := sourceOf[r]; ok {
				c.Members[s] = RoleSource
				if !opt.CarryOnly {
					for _, bk := range backups[s] { // the backup TSs behind the main one are inputs of the service too
						c.Members[bk] = RoleSource
					}
				}
			}
			if o, ok := outTSOf[r]; ok {
				c.Members[o] = RoleOutputTS
			}
			for _, f := range formatsOf[r] {
				c.Members[f] = RolePackager
			}
		}
		if opt.CarryOnly {
			// Legs are added after every carry member is known, so a carry role is never replaced by RoleLeg.
			c.Legs = map[vdcm.Ref]string{}
			addLegs(&c, refs, legsOf, sourceOf, backups)
			if len(c.Legs) == 0 {
				c.Legs = nil
			}
		}
		c.Name = nameOf(c, byRef, programmes)
		if opt.FallbackNames {
			c.Name = fallbackName(c, byRef)
		}
		c.ChannelID = channelOf(c, byRef)
		c.Functions = functionsOf(c, byRef, sourceOf, outTSOf)
		out = append(out, c)
	}
	out = append(out, loopThroughWith(byRef, edges, opt)...)
	annotatePackagers(out, byRef, edges, opt)
	sort.Slice(out, func(i, j int) bool { return out[i].Anchor < out[j].Anchor })
	return out, verdicts
}

func containsRef(rs []vdcm.Ref, r vdcm.Ref) bool {
	for _, x := range rs {
		if x == r {
			return true
		}
	}
	return false
}

// legEdge is an alternate, backup or merge edge seen from its owner: leg is the entity that stands behind the owner
// (an input service, a profile or a processing service), kind is the edge kind.
type legEdge struct {
	leg  vdcm.Ref
	kind string
}

// legEdgesByOwner indexes the alternate, backup and merge edges (leg to owner) of the inventory by owner. Both ends
// must be known entities, the owner a service-level node.
func legEdgesByOwner(byRef map[vdcm.Ref]vdcm.Entity, d *dsu, edges []vdcm.Edge) map[vdcm.Ref][]legEdge {
	out := map[vdcm.Ref][]legEdge{}
	for _, e := range edges {
		switch e.Kind {
		case vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge:
		default:
			continue
		}
		if _, ok := d.parent[e.To]; !ok {
			continue
		}
		if _, ok := byRef[e.From]; !ok {
			continue
		}
		out[e.To] = append(out[e.To], legEdge{leg: e.From, kind: string(e.Kind)})
	}
	return out
}

// addLegs gives component c its RoleLeg members (docs/REDUNDANCY_REBUILD.md A.7):
//   - every leg of an alternate, backup or merge edge whose owner is a member of c, with the source TS it sits on and
//     the TS backups of that source;
//   - the backup TSs (ts_backup) behind the source of each input service of c.
//
// An entity that already has a carry role in c keeps it. Legs of one entity from several edges keep the smallest kind,
// so the result does not depend on the order of the edges.
func addLegs(c *Component, refs []vdcm.Ref, legsOf map[vdcm.Ref][]legEdge, sourceOf map[vdcm.Ref]vdcm.Ref, backups map[vdcm.Ref][]vdcm.Ref) {
	add := func(r vdcm.Ref, kind string) {
		if role, ok := c.Members[r]; ok && role != RoleLeg {
			return
		}
		c.Members[r] = RoleLeg
		if cur, ok := c.Legs[r]; !ok || kind < cur {
			c.Legs[r] = kind
		}
	}
	tsBackupKind := string(vdcm.EdgeTSBackup)
	for _, r := range refs {
		if s, ok := sourceOf[r]; ok {
			for _, bk := range backups[s] {
				add(bk, tsBackupKind)
			}
		}
		for _, le := range legsOf[r] {
			add(le.leg, le.kind)
			if s, ok := sourceOf[le.leg]; ok {
				add(s, le.kind)
				for _, bk := range backups[s] {
					add(bk, tsBackupKind)
				}
			}
		}
	}
}

// tsBackups lists, for each main source TS, the backup TSs behind it (ts_backup edges). A backup TS routes to
// nothing itself, so it reaches a service only through its main one.
func tsBackups(byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge) map[vdcm.Ref][]vdcm.Ref {
	out := map[vdcm.Ref][]vdcm.Ref{}
	for _, e := range edges {
		if e.Kind != vdcm.EdgeTSBackup || e.From.Kind != vdcm.KindSource || e.To.Kind != vdcm.KindSource {
			continue
		}
		if _, ok := byRef[e.To]; ok {
			out[e.From] = append(out[e.From], e.To)
		}
	}
	return out
}

// loopThrough makes a service of each loop-through output TS: a whole source TS
// passed to an output TS without being split into services. There are no input
// or output services to anchor on, so the output TS is the delivery entity.
//
// The source TS usually carries named programs (its input services). The service is then the channel they
// carry, not an address: it takes their name (unless an operator named the output) and channel ID, and the
// input services join it as members, so alarms on the program reach the service.
func loopThrough(byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge, opt Options) []Component {
	backups := tsBackups(byRef, edges)
	programs := map[vdcm.Ref][]vdcm.Ref{}
	for _, e := range edges {
		if e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindSource && e.To.Kind == vdcm.KindInputService {
			programs[e.From] = append(programs[e.From], e.To)
		}
	}
	var out []Component
	for _, e := range edges {
		if e.Kind != vdcm.EdgeTSRoutes || e.To.Kind != vdcm.KindOutputLTTS {
			continue
		}
		o, ok := byRef[e.To]
		if !ok {
			continue
		}
		c := Component{
			Anchor:   "ltts:" + e.To.NativeID,
			Members:  map[vdcm.Ref]string{e.To: RoleOutputTS},
			Delivery: []vdcm.Ref{e.To},
		}
		functions := []string{"passthrough"}
		if src, ok := byRef[e.From]; ok {
			c.Members[e.From] = RoleSource
			for _, bk := range backups[e.From] {
				if opt.CarryOnly {
					c.Members[bk] = RoleLeg
					if c.Legs == nil {
						c.Legs = map[vdcm.Ref]string{}
					}
					c.Legs[bk] = string(vdcm.EdgeTSBackup)
					continue
				}
				c.Members[bk] = RoleSource
			}
			if src.Protocol != "" && o.Protocol != "" && src.Protocol != o.Protocol {
				functions = []string{"passthrough", "protocol_conversion"}
			}
			c.ChannelID = str(o, "channelId")
			if c.ChannelID == "" {
				c.ChannelID = str(src, "channelId")
			}
		}
		c.Functions = functions
		c.Name = strings.TrimSpace(o.Name)
		var names []string
		for _, p := range programs[e.From] {
			if _, ok := byRef[p]; !ok {
				continue
			}
			c.Members[p] = RoleInput
			if n := strings.TrimSpace(byRef[p].Name); n != "" {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		if len(names) > 0 && (str(o, "nameSource") == "" || str(o, "nameSource") == "generated") {
			c.Name = names[0]
			if len(names) > 1 {
				c.Name += " +" + strconv.Itoa(len(names)-1)
			}
		}
		if c.ChannelID == "" && len(programs[e.From]) == 1 {
			c.ChannelID = str(byRef[programs[e.From][0]], "channelId")
		}
		if c.Name == "" {
			c.Name = c.Anchor
		}
		out = append(out, c)
	}
	return out
}

func roleOf(k vdcm.Kind) string {
	switch k {
	case vdcm.KindInputService:
		return RoleInput
	case vdcm.KindProcessingService:
		return RoleProcessing
	case vdcm.KindProfile:
		return RoleProfile
	case vdcm.KindOutputService:
		return RoleOutput
	case vdcm.KindPackager:
		return RolePackager
	case vdcm.KindDecodeOutput:
		return RoleDecodeOut
	}
	return ""
}

// nameOf picks the display name: the processing service's name (which is what
// operators call the channel), else the output service, else the input service.
//
// A service is never named after one of its own backup legs (docs/ARCHITECTURE.md "Service name and the carrying leg").
// A device renames the output service to the name of the service that is on air when a backup takes over (guide
// p.1003, an internal note that is not part of this repository G5), so the output service's name follows the carrying leg: "HD MPEG4 02"
// on the main input, "Wickmart" once the backup input carries; on a TS backup the output service of FIESTA reads
// "Jackpot" once the backup TS, which carries Jackpot, is on air. A name of an output service that only a leg
// carries (legOnlyNames) is therefore not a candidate while another name is: the service keeps the name of its main
// side (the processing service, else the main input) whichever leg is on air. If no other name exists the old rule
// applies unchanged. Legs exist only in the groups model (Options.CarryOnly), so the legacy model is untouched.
// programmes lists the input services of each source TS (programmesOfSources); nil outside the groups model.
func nameOf(c Component, byRef map[vdcm.Ref]vdcm.Entity, programmes map[vdcm.Ref][]vdcm.Ref) string {
	legOnly := legOnlyNames(c, byRef, programmes)
	pick := func(kind vdcm.Kind, skipLegNames bool) string {
		var names []string
		for r, role := range c.Members {
			if r.Kind == kind && role != RoleLeg { // a leg is not what names the service
				n := strings.TrimSpace(byRef[r].Name)
				// Only the output service follows the carrying leg; the operator's name of a processing service is its own.
				if n == "" || (skipLegNames && kind == vdcm.KindOutputService && legOnly[FoldName(n)]) {
					continue
				}
				names = append(names, n)
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			return names[0]
		}
		return ""
	}
	kinds := []vdcm.Kind{vdcm.KindProcessingService, vdcm.KindOutputService, vdcm.KindDecodeOutput, vdcm.KindInputService}
	for _, skip := range []bool{true, false} { // first without the names only a leg carries, then as before
		if !skip || len(legOnly) > 0 {
			for _, k := range kinds {
				if n := pick(k, skip); n != "" {
					return n
				}
			}
		}
	}
	return c.Anchor
}

// legOnlyNames are the folded names that a leg member of c carries and no carry member of c does: the names of the
// service's backups. A leg that is an input service carries its own name; a leg that is a source TS (a TS backup, the
// source of a backup input service) carries the names of the programmes on it (programmes). Nil for a component
// without legs.
func legOnlyNames(c Component, byRef map[vdcm.Ref]vdcm.Entity, programmes map[vdcm.Ref][]vdcm.Ref) map[string]bool {
	if len(c.Legs) == 0 {
		return nil
	}
	carried := map[string]bool{}
	for r, role := range c.Members {
		if role != RoleLeg && r.Kind == vdcm.KindInputService {
			if n := FoldName(byRef[r].Name); n != "" {
				carried[n] = true
			}
		}
	}
	var out map[string]bool
	add := func(r vdcm.Ref) {
		if n := FoldName(byRef[r].Name); n != "" && !carried[n] {
			if out == nil {
				out = map[string]bool{}
			}
			out[n] = true
		}
	}
	for r, role := range c.Members {
		if role != RoleLeg {
			continue
		}
		switch r.Kind {
		case vdcm.KindInputService:
			add(r)
		case vdcm.KindSource:
			for _, p := range programmes[r] {
				add(p)
			}
		}
	}
	return out
}

func str(e vdcm.Entity, key string) string {
	s, _ := e.Attrs[key].(string)
	return s
}

// functionsOf lists the functional blocks the service uses.
func functionsOf(c Component, byRef map[vdcm.Ref]vdcm.Entity, sourceOf, outTSOf map[vdcm.Ref]vdcm.Ref) []string {
	set := map[string]bool{}
	hasProcessing := false
	for r, role := range c.Members {
		if role == RoleLeg {
			continue // a leg is protection, not part of what the service does
		}
		e := byRef[r]
		switch r.Kind {
		case vdcm.KindProcessingService:
			hasProcessing = true
			pt := strings.ToLower(str(e, "processingType"))
			fam := str(e, "family")
			switch {
			case strings.Contains(pt, "decode") || fam == "decode":
				set["decode"] = true
			case strings.Contains(pt, "encode") || fam == "abr_encode" || fam == "linear_encode":
				set["encode"] = true
			default:
				set["transcode"] = true
			}
			if fam == "abr" || fam == "abr_encode" || strings.Contains(pt, "multires") {
				set["abr"] = true
			}
		case vdcm.KindDecodeOutput:
			set["decode"] = true
		case vdcm.KindPackagerFormat:
			switch strings.ToUpper(str(e, "formatType")) {
			case "HLS", "HLS_MP4":
				set["hls"] = true
			case "DASH_ISO", "DASH":
				set["dash"] = true
			case "CMAF":
				set["cmaf"] = true
			}
		}
	}
	if !hasProcessing && !set["decode"] {
		set["passthrough"] = true
	}
	// A service can have a pass-through output next to a transcoded ladder.
	for r, role := range c.Members {
		if role != RoleLeg && r.Kind == vdcm.KindOutputService && str(byRef[r], "upstreamKind") == "input" {
			set["passthrough"] = true
		}
	}
	// Protocol conversion: the input transport differs from the output transport.
	inProto, outProto := map[string]bool{}, map[string]bool{}
	for r, role := range c.Members {
		if role == RoleLeg {
			continue
		}
		switch r.Kind {
		case vdcm.KindSource:
			if p := byRef[r].Protocol; p != "" {
				inProto[p] = true
			}
		case vdcm.KindOutputTS:
			if p := byRef[r].Protocol; p != "" {
				outProto[p] = true
			}
		}
	}
	if len(outProto) > 0 {
		for p := range inProto {
			if !outProto[p] {
				set["protocol_conversion"] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// channelOf returns the service's channel ID.
func channelOf(c Component, byRef map[vdcm.Ref]vdcm.Entity) string {
	for _, role := range []string{RoleProcessing, RoleOutputTS, RoleSource, RoleDecodeOut} {
		var ids []string
		for r, rl := range c.Members {
			if rl == role {
				if id := strings.TrimSpace(str(byRef[r], "channelId")); id != "" {
					ids = append(ids, id)
				}
			}
		}
		sort.Strings(ids)
		if len(ids) > 0 {
			return ids[0]
		}
	}
	return ""
}
