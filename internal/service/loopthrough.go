// Owner: WP13 (docs/REDUNDANCY_DELTAS.md section 5, rule 1). The loop-through MPTS split (Options.SplitLoopThrough).
package service

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// loopThroughWith is what buildComponents calls in place of loopThrough. With the zero Options it returns exactly what
// loopThrough returns (the legacy model). With Options.SplitLoopThrough a transparent loop-through of an MPTS (a
// ts_routes edge from a source S with N>1 input services to an output TS L) becomes N components, one per programme
// p of S:
//   - Anchor "ltts:<L native id>:<p native id>", members {L: output_ts, S: source, p: input}, Delivery [L] (the output
//     TS stays one delivery shared by the N components);
//   - Name is the programme's name, else "<L name>#<serviceId>"; ChannelID is the programme's, else L's, else S's;
//   - with Options.CarryOnly the TS backups of S are RoleLeg members of every one of the N components (without it they
//     are RoleSource members, as in the legacy model).
//
// An alarm on L or S reaches the N components, an alarm on a programme's input service reaches only its component.
// A source with 0 or 1 programmes keeps the legacy component and its anchor "ltts:<L native id>".
//
// In the groups model without the split (Options.CarryOnly alone) the lump of N>1 programmes is kept and carries a
// warning: it is a union of members with more than one programme identity.
func loopThroughWith(byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge, opt Options) []Component {
	legacy := loopThrough(byRef, edges, opt)
	if !opt.SplitLoopThrough && !opt.CarryOnly {
		return legacy
	}
	// loopThrough makes one component per qualifying edge, in edge order.
	var routes []vdcm.Edge
	for _, e := range edges {
		if e.Kind != vdcm.EdgeTSRoutes || e.To.Kind != vdcm.KindOutputLTTS {
			continue
		}
		if _, ok := byRef[e.To]; ok {
			routes = append(routes, e)
		}
	}
	if len(routes) != len(legacy) {
		return legacy
	}
	programmes := programmesOfSources(byRef, edges)
	backups := tsBackups(byRef, edges)
	var out []Component
	for i, e := range routes {
		ps := programmes[e.From]
		switch {
		case len(ps) <= 1:
			out = append(out, legacy[i])
		case !opt.SplitLoopThrough:
			c := legacy[i]
			if w := lumpWarning(byRef, e.To, ps); w != "" {
				c.Warnings = append(c.Warnings, w)
			}
			out = append(out, c)
		default:
			out = append(out, splitLoopThrough(byRef, e, ps, backups[e.From], opt)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Anchor < out[j].Anchor })
	return out
}

// programmesOfSources lists the input services of each source TS that are known entities, in native ID order.
func programmesOfSources(byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge) map[vdcm.Ref][]vdcm.Ref {
	out := map[vdcm.Ref][]vdcm.Ref{}
	for _, e := range edges {
		if e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindSource && e.To.Kind == vdcm.KindInputService {
			if _, ok := byRef[e.To]; ok {
				out[e.From] = append(out[e.From], e.To)
			}
		}
	}
	for s := range out {
		ps := out[s]
		sort.Slice(ps, func(i, j int) bool { return ps[i].NativeID < ps[j].NativeID })
		// An edge listed twice must not make two programmes.
		uniq := ps[:0]
		for k, p := range ps {
			if k == 0 || p != ps[k-1] {
				uniq = append(uniq, p)
			}
		}
		out[s] = uniq
	}
	return out
}

// splitLoopThrough makes the N components of one ts_routes edge (source e.From, loop-through TS e.To, programmes ps).
func splitLoopThrough(byRef map[vdcm.Ref]vdcm.Entity, e vdcm.Edge, ps, backups []vdcm.Ref, opt Options) []Component {
	o := byRef[e.To]
	src, haveSrc := byRef[e.From]
	functions := []string{"passthrough"}
	if haveSrc && src.Protocol != "" && o.Protocol != "" && src.Protocol != o.Protocol {
		functions = []string{"passthrough", "protocol_conversion"}
	}
	out := make([]Component, 0, len(ps))
	for _, p := range ps {
		pe := byRef[p]
		c := Component{
			Anchor:    "ltts:" + e.To.NativeID + ":" + p.NativeID,
			Members:   map[vdcm.Ref]string{e.To: RoleOutputTS, p: RoleInput},
			Delivery:  []vdcm.Ref{e.To},
			Functions: append([]string(nil), functions...),
		}
		if haveSrc {
			c.Members[e.From] = RoleSource
			for _, bk := range backups {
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
		}
		c.Name = strings.TrimSpace(pe.Name)
		if c.Name == "" {
			base := strings.TrimSpace(o.Name)
			if base == "" {
				base = "ltts:" + e.To.NativeID
			}
			if sid := intAttr(pe, "serviceId"); sid > 0 {
				c.Name = base + "#" + strconv.Itoa(sid)
			} else {
				c.Name = base + "#" + p.NativeID
			}
		}
		c.ChannelID = str(pe, "channelId")
		if c.ChannelID == "" {
			c.ChannelID = str(o, "channelId")
		}
		if c.ChannelID == "" && haveSrc {
			c.ChannelID = str(src, "channelId")
		}
		out = append(out, c)
	}
	return out
}

// lumpWarning describes a loop-through that stays one component although its source holds several programmes.
// It is "" when they are one programme identity.
func lumpWarning(byRef map[vdcm.Ref]vdcm.Entity, outTS vdcm.Ref, ps []vdcm.Ref) string {
	var all []Programme
	for _, p := range ps {
		all = append(all, ProgrammeOfInput(byRef[p], outTS))
	}
	distinct := DistinctProgrammes(all)
	if len(distinct) < 2 {
		return ""
	}
	names := make([]string, 0, len(distinct))
	for _, d := range distinct {
		n := d.Name
		if n == "" {
			n = "sid " + strconv.Itoa(d.SID)
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return fmt.Sprintf("loop-through unions %d programmes: %s", len(distinct), strings.Join(names, ", "))
}
