package path

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// item is a node or a block of the path, found by entity ID.
type item struct {
	id    string
	node  *Node
	block *Block
	hop   *hopDraft
	// input is set for the inputs of a hop; legActive is their activity at
	// leg level, before the activity of the hop is applied.
	input     bool
	legActive bool
	// loss is set when an open alarm of the loss family is bound to the item.
	loss bool
	// rolledRoot and rolledBy come from the alarm engine's roll-up: the item
	// carries the root-cause alarm of an incident, or an alarm that root
	// explains (rolledBy is the entity of that root). They win over the
	// provisional rule of rootcause.go.
	rolledRoot bool
	rolledBy   string
}

func (it *item) health() string {
	if it.node != nil {
		return it.node.Health
	}
	return it.block.Health
}

func (it *item) setHealth(h string) {
	if it.node != nil {
		it.node.Health = h
	} else {
		it.block.Health = h
	}
}

type itemSet struct{ byID map[string]*item }

// ---- inputs, outputs, blocks -------------------------------------------------

type leg struct {
	role   string
	active bool
}

var rolePrec = map[string]int{RoleMain: 0, RoleMerged: 1, RoleAlternate: 2, RoleBackup: 3}

func roleOfEdge(k vdcm.EdgeKind) string {
	switch k {
	case vdcm.EdgeAlternate:
		return RoleAlternate
	case vdcm.EdgeBackup:
		return RoleBackup
	case vdcm.EdgeMerge:
		return RoleMerged
	}
	return RoleMain
}

// parentOf returns the member that contains id (edge kind contains, parent to
// child) and has the given kind, or "".
func (b *builder) parentOf(id string, kind vdcm.Kind) string {
	for _, e := range b.into[id] {
		if e.Kind == vdcm.EdgeContains && b.members[e.From].Kind == kind {
			return e.From
		}
	}
	return ""
}

func (b *builder) childrenOf(id string, kind vdcm.Kind) []string {
	var out []string
	for _, e := range b.out[id] {
		if e.Kind == vdcm.EdgeContains && b.members[e.To].Kind == kind {
			out = append(out, e.To)
		}
	}
	return out
}

// inputLegs says, for each source of a hop, whether it is the main input, an
// alternate, a backup or a merged one, and which of them carries the service
// (docs/ARCHITECTURE.md §7.4: "Input TS backup" and "Service alternates and
// backups"). The device reports a leg's activeState; when it does not, the
// main leg is active unless another leg of the same owner is.
func (b *builder) inputLegs(h *hopDraft) map[string]leg {
	legs := map[string]leg{}
	add := func(src, role string, active bool) {
		if src == "" {
			return
		}
		cur, ok := legs[src]
		if !ok {
			legs[src] = leg{role, active}
			return
		}
		if rolePrec[role] < rolePrec[cur.role] {
			cur.role = role
		}
		cur.active = cur.active || active
		legs[src] = cur
	}
	type ownerLeg struct {
		src    string
		role   string
		active *bool
	}
	owners := map[string][]ownerLeg{}
	for _, id := range h.members {
		if b.members[id].Kind != vdcm.KindInputService {
			continue
		}
		src := b.parentOf(id, vdcm.KindSource)
		for _, e := range b.out[id] {
			switch e.Kind {
			case vdcm.EdgeProcesses, vdcm.EdgeRoutes, vdcm.EdgeAlternate, vdcm.EdgeBackup, vdcm.EdgeMerge:
				owners[e.To] = append(owners[e.To], ownerLeg{src, roleOfEdge(e.Kind), e.Active})
			}
		}
	}
	for _, ls := range owners {
		anyTrue := false
		for _, l := range ls {
			if l.active != nil && *l.active {
				anyTrue = true
			}
		}
		for _, l := range ls {
			var act bool
			switch {
			case l.active != nil:
				act = *l.active
			case l.role == RoleMain:
				act = !anyTrue
			case l.role == RoleMerged:
				act = true // hitless merge: no per-leg status exists, both legs run
			}
			add(l.src, l.role, act)
		}
	}
	for _, id := range h.members {
		if b.members[id].Kind == vdcm.KindSource {
			if _, ok := legs[id]; !ok {
				legs[id] = leg{RoleMain, true}
			}
		}
	}
	// TS backup: a main source and the backup TSs behind it.
	mains := map[string][]string{}
	for _, id := range h.members {
		if b.members[id].Kind != vdcm.KindSource {
			continue
		}
		for _, e := range b.out[id] {
			if e.Kind != vdcm.EdgeTSBackup {
				continue
			}
			bk := legs[e.To]
			bk.role, bk.active = RoleBackup, e.Active != nil && *e.Active
			legs[e.To] = bk
			mains[id] = append(mains[id], e.To)
			if bk.active {
				m := legs[id]
				m.active = false
				legs[id] = m
			}
		}
	}
	for main, bks := range mains {
		if b.in.Flags[main]["Input_InBackup"] != 1 {
			continue
		}
		// The gauge is fresher than the stored edge: the main TS is not
		// carrying; if no backup says it is, the first one is.
		m := legs[main]
		m.active = false
		legs[main] = m
		any := false
		for _, bk := range bks {
			any = any || legs[bk].active
		}
		if !any {
			sort.Slice(bks, func(i, j int) bool { return b.less(bks[i], bks[j]) })
			l := legs[bks[0]]
			l.active = true
			legs[bks[0]] = l
		}
	}
	return legs
}

// blockRank orders the blocks of a hop along the signal.
var blockRank = map[string]int{
	BlockPassthrough: 0, BlockDescramble: 1, BlockProtoConv: 2, BlockDecode: 3,
	BlockTranscode: 4, BlockEncode: 5, BlockABR: 6, BlockPackager: 7,
}

// hintType maps the functional-block hints the adapter stores on entities
// (Attrs["blocks"]) to block types.
func hintType(h string) string {
	switch h {
	case "transcoding":
		return BlockTranscode
	case "encoding":
		return BlockEncode
	case "decoding":
		return BlockDecode
	case "packaging":
		return BlockPackager
	case BlockPassthrough, BlockProtoConv, BlockDescramble, BlockABR:
		return h
	}
	return ""
}

func processingType(m *Member) string {
	fam := attrStr(m.Attrs, "family")
	pt := strings.ToLower(attrStr(m.Attrs, "processingType"))
	switch {
	case fam == "abr" || fam == "abr_encode" || strings.Contains(pt, "multires"):
		return BlockABR
	case fam == "decode" || strings.Contains(pt, "decode"):
		return BlockDecode
	case fam == "linear_encode" || strings.Contains(pt, "encode"):
		return BlockEncode
	}
	return BlockTranscode
}

// fillHop creates the inputs, blocks and outputs of a hop.
func (b *builder) fillHop(h *hopDraft, items *itemSet) {
	d := b.dev[h.vdcm]
	h.hop.VDCM = VDCMRef{ID: h.vdcm, Name: b.vdcmName(h.vdcm), Reachable: d != nil && d.Reachable}
	h.hop.Leg, h.hop.Active, h.hop.Health = h.leg, h.active, HealthOK
	h.hop.ReceiveOnly = h.receiver
	h.hop.Inputs, h.hop.Outputs, h.hop.Blocks = []Node{}, []Node{}, []Block{}

	var legs map[string]leg
	if b.groupsMode() {
		legs = b.groupLegs(h)
	} else {
		legs = b.inputLegs(h)
	}
	for _, id := range h.members {
		m := b.members[id]
		switch m.Kind {
		case vdcm.KindSource:
			l := legs[id]
			h.legActive[id] = l.active
			h.hop.Inputs = append(h.hop.Inputs, Node{Entity: b.ref(m), Health: HealthOK, Role: l.role, Active: l.active && h.active,
				Groups: b.nodeGroups[id]})
		case vdcm.KindOutputTS, vdcm.KindOutputLTTS, vdcm.KindDecodeOutput:
			if h.receiver {
				continue // a receive-only hop shows inputs only
			}
			n := Node{Entity: b.ref(m), Health: HealthOK, Role: RoleMain, Active: h.active}
			if v, ok := b.in.Bitrate[id]; ok {
				n.Bitrate = &v
			}
			h.hop.Outputs = append(h.hop.Outputs, n)
		}
	}
	sort.SliceStable(h.hop.Inputs, func(i, j int) bool {
		a, c := h.hop.Inputs[i], h.hop.Inputs[j]
		if rolePrec[a.Role] != rolePrec[c.Role] {
			return rolePrec[a.Role] < rolePrec[c.Role]
		}
		return b.less(a.Entity.EntityID, c.Entity.EntityID)
	})
	if h.receiver {
		h.plan = nil // no outputs, no blocks, no lanes: the hop is its inputs
	} else if h.hop.Lanes = b.lanes(h); h.plan != nil {
		h.hop.Blocks = h.plan.blocks
		for i := range h.hop.Outputs {
			h.hop.Outputs[i].Origin = h.plan.origin[h.hop.Outputs[i].Entity.EntityID]
		}
	} else {
		h.hop.Blocks = b.blocks(h)
	}

	for i := range h.hop.Inputs {
		n := &h.hop.Inputs[i]
		items.byID[n.Entity.EntityID] = &item{id: n.Entity.EntityID, node: n, hop: h, input: true, legActive: h.legActive[n.Entity.EntityID]}
	}
	for i := range h.hop.Outputs {
		n := &h.hop.Outputs[i]
		items.byID[n.Entity.EntityID] = &item{id: n.Entity.EntityID, node: n, hop: h}
	}
	for i := range h.hop.Blocks {
		bl := &h.hop.Blocks[i]
		items.byID[bl.ID] = &item{id: bl.ID, block: bl, hop: h}
	}
}

// blocks derives the functional blocks of a hop from the processing members,
// the packagers and the hints on the output services, falling back to the
// service's functions when the entities carry no hints.
func (b *builder) blocks(h *hopDraft) []Block {
	var out []Block
	have := map[string]bool{} // block types present
	hints := map[string]bool{}
	hinted := false
	var procs, packs []string
	var inProto, outProto []string
	for _, id := range h.members {
		m := b.members[id]
		switch m.Kind {
		case vdcm.KindProcessingService:
			procs = append(procs, id)
		case vdcm.KindPackager:
			packs = append(packs, id)
		case vdcm.KindSource:
			inProto = appendUnique(inProto, m.Protocol)
		case vdcm.KindOutputTS, vdcm.KindOutputLTTS:
			outProto = appendUnique(outProto, m.Protocol)
		}
		switch m.Kind {
		case vdcm.KindOutputService, vdcm.KindProcessingService, vdcm.KindDecodeOutput:
			for _, s := range attrStrings(m.Attrs, "blocks") {
				if t := hintType(s); t != "" {
					hints[t], hinted = true, true
				}
			}
		}
	}
	derived := func(t, label string, detail map[string]any) {
		out = append(out, Block{ID: "blk:" + t + ":" + h.handle(), Type: t, Label: label, Health: HealthOK, Detail: detail})
		have[t] = true
	}
	for _, id := range procs {
		m := b.members[id]
		t := processingType(m)
		out = append(out, b.processingBlock(m, t))
		have[t] = true
	}
	hasProcessing := len(procs) > 0
	for _, id := range h.members {
		if b.members[id].Kind == vdcm.KindDecodeOutput && !have[BlockDecode] {
			derived(BlockDecode, typeLabel(BlockDecode), map[string]any{})
			hasProcessing = true
		}
	}
	if hints[BlockDescramble] {
		derived(BlockDescramble, typeLabel(BlockDescramble), map[string]any{})
	}
	if !hasProcessing { // hints with no processing service behind them
		for _, t := range []string{BlockDecode, BlockTranscode, BlockEncode, BlockABR} {
			if hints[t] && !have[t] {
				derived(t, typeLabel(t), map[string]any{})
				hasProcessing = true
			}
		}
	}
	if hints[BlockPassthrough] || (!hinted && !hasProcessing) {
		if len(h.hop.Inputs) > 0 || len(h.hop.Outputs) > 0 {
			derived(BlockPassthrough, "Passthrough", map[string]any{})
		}
	}
	conv := hints[BlockProtoConv]
	if !hinted && have[BlockPassthrough] {
		// No hints on the entities (an older inventory): compare transports.
		conv = len(inProto) > 0 && len(outProto) > 0 && !sameSet(inProto, outProto)
	}
	if conv {
		detail := map[string]any{"from": inProto, "to": outProto}
		label := "Protocol conversion"
		if len(inProto) > 0 && len(outProto) > 0 {
			label += " " + strings.Join(inProto, "+") + " → " + strings.Join(outProto, "+")
		}
		derived(BlockProtoConv, label, detail)
	}
	for _, id := range packs {
		out = append(out, b.packagerBlock(h, b.members[id]))
		have[BlockPackager] = true
	}
	if len(out) == 0 && (len(h.hop.Inputs) > 0 || len(h.hop.Outputs) > 0) {
		derived(BlockPassthrough, "Passthrough", map[string]any{})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if blockRank[out[i].Type] != blockRank[out[j].Type] {
			return blockRank[out[i].Type] < blockRank[out[j].Type]
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func appendUnique(list []string, s string) []string {
	if s == "" {
		return list
	}
	for _, v := range list {
		if v == s {
			return list
		}
	}
	list = append(list, s)
	sort.Strings(list)
	return list
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func typeLabel(t string) string {
	switch t {
	case BlockPassthrough:
		return "Passthrough"
	case BlockProtoConv:
		return "Protocol conversion"
	case BlockDescramble:
		return "Descrambling"
	case BlockTranscode:
		return "Transcode"
	case BlockEncode:
		return "Encode"
	case BlockABR:
		return "ABR"
	case BlockPackager:
		return "Packager"
	case BlockDecode:
		return "Decode"
	}
	return t
}

func (b *builder) processingBlock(m *Member, t string) Block {
	fam := attrStr(m.Attrs, "family")
	var ladder []string
	for _, p := range b.childrenOf(m.ID, vdcm.KindProfile) {
		if l := attrStr(b.members[p].Attrs, "ladder"); l != "" {
			ladder = append(ladder, l)
		}
	}
	sort.Strings(ladder)
	n := len(ladder)
	if c := attrInt(m.Attrs, "profileCount"); c > n {
		n = c
	}
	detail := map[string]any{"family": fam, "name": m.Name, "profiles": n}
	if len(ladder) > 0 {
		detail["ladder"] = ladder
	}
	if pt := attrStr(m.Attrs, "processingType"); pt != "" {
		detail["processingType"] = pt
	}
	label := typeLabel(t)
	if t == BlockABR {
		if fam == "abr_encode" {
			label = "ABR encode"
		} else {
			label = "ABR transcode"
		}
		if n > 0 {
			label += " ×" + itoa(n)
		}
	}
	return Block{ID: m.ID, Type: t, Label: label, Health: HealthOK, Detail: detail}
}

func (b *builder) packagerBlock(h *hopDraft, m *Member) Block {
	var formats []string
	for _, f := range b.childrenOf(m.ID, vdcm.KindPackagerFormat) {
		formats = appendUnique(formats, packagerFormatName(b.members[f]))
	}
	if len(formats) == 0 {
		for _, fn := range b.in.Functions {
			switch fn {
			case "hls":
				formats = appendUnique(formats, "HLS")
			case "dash":
				formats = appendUnique(formats, "DASH")
			case "cmaf":
				formats = appendUnique(formats, "CMAF")
			}
		}
	}
	label := "Packager"
	if len(formats) > 0 {
		label += " " + strings.Join(formats, " + ")
	}
	return Block{ID: m.ID, Type: BlockPackager, Label: label, Health: HealthOK,
		Detail: map[string]any{"name": m.Name, "formats": formats}}
}

func packagerFormatName(m *Member) string {
	switch strings.ToUpper(attrStr(m.Attrs, "formatType")) {
	case "HLS", "HLS_MP4":
		return "HLS"
	case "DASH_ISO", "DASH":
		return "DASH"
	}
	if m.Protocol != "" {
		return m.Protocol
	}
	return strings.ToUpper(attrStr(m.Attrs, "formatType"))
}

// ---- alarms -----------------------------------------------------------------

// carrier returns the entity ID of the node or block that shows the state of
// member id: an alarm on an input service is shown on its source, one on an
// output service on its output TS, one on a profile on its processing service.
func (b *builder) carrier(id string, items *itemSet) string {
	m := b.members[id]
	if m == nil {
		return "" // the root of a consequential alarm can sit in another service (or no longer exist)
	}
	var c string
	switch m.Kind {
	case vdcm.KindInputService:
		c = b.parentOf(id, vdcm.KindSource)
	case vdcm.KindOutputService:
		c = b.parentOf(id, vdcm.KindOutputTS)
	case vdcm.KindProfile:
		c = b.parentOf(id, vdcm.KindProcessingService)
	case vdcm.KindPackagerFormat:
		c = b.parentOf(id, vdcm.KindPackager)
	default:
		c = id
	}
	if _, ok := items.byID[c]; ok {
		return c
	}
	return ""
}

// applyAlarms gives every node and block the health of the open alarms bound
// to it. A vDCM that does not answer makes its items UNKNOWN, as it does for
// the service (service.HealthUpdater). The derived blocks (passthrough,
// protocol conversion, descrambling) carry no alarms of their own: they show
// the state of the signal reaching them, the worst of the active inputs of
// their lane capped at WARNING (an affected block, not the owner of the
// alarm). An alarm on one output stays on that output.
func (b *builder) applyAlarms(hops []*hopDraft, items *itemSet) {
	for _, h := range hops {
		perItem := map[string][]Alarm{}
		extra := HealthOK
		for _, id := range h.members {
			as := b.alarms[id]
			if len(as) == 0 {
				continue
			}
			if c := b.carrier(id, items); c != "" {
				perItem[c] = append(perItem[c], as...)
			} else {
				hh, _, _ := alarmHealth(as)
				extra = worse(extra, hh)
			}
		}
		h.extra = extra
		for id, as := range perItem {
			it := items.byID[id]
			hh, n, _ := alarmHealth(as)
			loss := false
			for _, a := range as {
				if lossFamily(a.Category) && a.Severity != "info" {
					loss = true
				}
			}
			it.loss = loss
			for _, a := range as {
				switch {
				case a.Role == "root" && lossFamily(a.Category):
					it.rolledRoot = true
				case a.Role == "consequential" && a.RootEntityID != "" && it.rolledBy == "":
					by := a.RootEntityID
					c := b.carrier(by, items)
					if c == id || by == id {
						continue // the root is this very item: not upstream of itself
					}
					if c != "" && b.members[by] != nil {
						by = c // the root sits in this service: name the item that shows it
					}
					it.rolledBy = by
				}
			}
			if it.node != nil {
				it.node.Health, it.node.AlarmCount = hh, n
			} else {
				it.block.Health, it.block.AlarmCount = hh, n
			}
		}
		// Derived blocks.
		for i := range h.hop.Blocks {
			bl := &h.hop.Blocks[i]
			if !strings.HasPrefix(bl.ID, "blk:") {
				continue
			}
			bl.Health = conduitHealth(h, bl.Lane)
		}
		if !h.hop.VDCM.Reachable {
			for i := range h.hop.Inputs {
				h.hop.Inputs[i].Health = HealthUnknown
			}
			for i := range h.hop.Outputs {
				h.hop.Outputs[i].Health = HealthUnknown
			}
			for i := range h.hop.Blocks {
				h.hop.Blocks[i].Health = HealthUnknown
			}
		}
	}
}

// finishHop sets the health of the hop: the worst of what it holds.
func finishHop(h *hopDraft, items *itemSet) {
	hh := h.extra
	for i := range h.hop.Inputs {
		hh = worse(hh, h.hop.Inputs[i].Health)
	}
	for i := range h.hop.Outputs {
		hh = worse(hh, h.hop.Outputs[i].Health)
	}
	for i := range h.hop.Blocks {
		hh = worse(hh, h.hop.Blocks[i].Health)
	}
	if !h.hop.VDCM.Reachable {
		hh = HealthUnknown
	}
	h.hop.Health = hh
}

// conduitHealth is what a derived block of a lane shows: the worst health of
// the inputs the lane connects (all hop inputs without a lane plan), counting
// the active legs only, or every leg when none is active. A failing input
// makes the block WARNING; ALARM stays on the entity that owns the alarm.
func conduitHealth(h *hopDraft, laneID string) string {
	var ids map[string]bool
	if h.plan != nil && laneID != "" {
		ids = map[string]bool{}
		for _, l := range h.plan.lanes {
			if l.ID == laneID {
				for _, id := range l.Inputs {
					ids[id] = true
				}
			}
		}
	}
	worst := func(activeOnly bool) (string, bool) {
		out, seen := HealthOK, false
		for _, n := range h.hop.Inputs {
			id := n.Entity.EntityID
			if (ids != nil && !ids[id]) || (activeOnly && !h.legActive[id]) {
				continue
			}
			seen = true
			out = worse(out, n.Health)
		}
		return out, seen
	}
	out, seen := worst(true)
	if !seen {
		out, _ = worst(false)
	}
	if out == HealthAlarm {
		out = HealthWarning
	}
	return out
}
