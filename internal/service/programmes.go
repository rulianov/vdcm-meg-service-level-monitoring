package service

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Programme-level services (docs/DESIGN_PROGRAMME_LEVEL.md sections 2 and 3).
//
// A device can feed one input service into several processing services (the lab: the file SPRT.trp, input service "Soccer", processed by
// the processing services "Soccer" and "OCI"). Each processing service delivers its own, differently named output services: they are two
// programmes the operator named differently, that share an input. The union of everything that is connected made them ONE component, so a
// link into one of them (OCI is fed by an SRT caller from another device) merged both, and a service the operator knew as "Soccer" was
// retired into "OCI".
//
// With Options.SplitProgrammes such a fan-out is one component per programme. The input service (and, through it, the source TS) is a
// member of every one of them and joins none to another. The rule is deliberately narrow, so that nothing that is one programme today is
// ever split: every one of the conditions below must hold, otherwise the fan-out stays one component, as before.

// fanout is one input service whose processing services form several programmes.
type fanout struct {
	input vdcm.Ref
	// groups are the processing services of each programme (sorted by native ID, the groups by their first).
	groups [][]vdcm.Ref
}

// programmeFanouts finds the input services that the split applies to. The conditions, all of them:
//
//   - the input service has two or more outgoing processes/routes edges and every one goes to a processing service;
//   - it has no alternate, backup or merge edge, in either direction (a redundancy group is not a fan-out of programmes);
//   - every one of those processing services has no other incoming edge of the carry or the redundancy kinds, so the input is its only upstream;
//   - every one of them is a plain chain: it routes to output services and to nothing else (no profile, no decode output, no packager), at
//     least one, none of them without a name, and no output TS of them is packaged;
//   - the processing services that share an output service are one programme; programmes that remain (two or more) have pairwise different
//     sets of folded output service names.
//
// A pass-through output of the same input (an `input routes output`), an ABR ladder, a decode, a packager, equal output names (a renamed
// processing service in front of the same output) and unnamed outputs are therefore never split.
func programmeFanouts(byRef map[vdcm.Ref]vdcm.Entity, edges []vdcm.Edge) []fanout {
	outOf := map[vdcm.Ref][]vdcm.Edge{}
	inOf := map[vdcm.Ref][]vdcm.Edge{}
	packaged := map[vdcm.Ref]bool{} // output TS read by a packager
	servicesOfTS := map[vdcm.Ref]vdcm.Ref{}
	for _, e := range edges {
		outOf[e.From] = append(outOf[e.From], e)
		inOf[e.To] = append(inOf[e.To], e)
		switch {
		case e.Kind == vdcm.EdgePackages:
			packaged[e.To] = true
		case e.Kind == vdcm.EdgeContains && e.From.Kind == vdcm.KindOutputTS && e.To.Kind == vdcm.KindOutputService:
			servicesOfTS[e.To] = e.From
		}
	}
	redundancy := func(k vdcm.EdgeKind) bool {
		return k == vdcm.EdgeAlternate || k == vdcm.EdgeBackup || k == vdcm.EdgeMerge || k == vdcm.EdgeTSBackup
	}
	var inputs []vdcm.Ref
	for r, e := range byRef {
		if e.Kind == vdcm.KindInputService {
			inputs = append(inputs, r)
		}
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].NativeID < inputs[j].NativeID })
	var out []fanout
	for _, in := range inputs {
		var procs []vdcm.Ref
		ok := true
		for _, e := range outOf[in] {
			switch {
			case e.Kind == vdcm.EdgeProcesses || e.Kind == vdcm.EdgeRoutes:
				if e.To.Kind != vdcm.KindProcessingService {
					ok = false
				} else if _, known := byRef[e.To]; known {
					procs = append(procs, e.To)
				}
			case redundancy(e.Kind):
				ok = false
			}
		}
		for _, e := range inOf[in] {
			if redundancy(e.Kind) {
				ok = false
			}
		}
		procs = uniqueRefs(procs)
		if !ok || len(procs) < 2 {
			continue
		}
		type chain struct {
			p     vdcm.Ref
			outs  []vdcm.Ref
			names map[string]bool
		}
		var chains []*chain
		for _, p := range procs {
			c := &chain{p: p, names: map[string]bool{}}
			for _, e := range inOf[p] {
				if e.From != in && (e.Kind == vdcm.EdgeProcesses || e.Kind == vdcm.EdgeRoutes || redundancy(e.Kind)) {
					ok = false
				}
			}
			for _, e := range outOf[p] {
				switch {
				case e.Kind == vdcm.EdgeRoutes && e.To.Kind == vdcm.KindOutputService:
					if _, known := byRef[e.To]; !known {
						ok = false
						continue
					}
					c.outs = append(c.outs, e.To)
					n := FoldName(byRef[e.To].Name)
					if n == "" {
						ok = false
					}
					c.names[n] = true
					if ts, has := servicesOfTS[e.To]; has && packaged[ts] {
						ok = false
					}
				case redundancy(e.Kind):
					ok = false
				default: // a profile, a decode output, anything else: not a plain chain
					ok = false
				}
			}
			if len(c.outs) == 0 {
				ok = false
			}
			chains = append(chains, c)
		}
		if !ok {
			continue
		}
		// Chains that share an output service are one programme.
		parent := make([]int, len(chains))
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			for parent[x] != x {
				parent[x] = parent[parent[x]]
				x = parent[x]
			}
			return x
		}
		owner := map[vdcm.Ref]int{}
		for i, c := range chains {
			for _, o := range c.outs {
				if j, seen := owner[o]; seen {
					if a, b := find(i), find(j); a != b {
						parent[b] = a
					}
				} else {
					owner[o] = i
				}
			}
		}
		byRoot := map[int][]int{}
		for i := range chains {
			byRoot[find(i)] = append(byRoot[find(i)], i)
		}
		// Programmes with the same set of output names are one programme (a renamed processing service in front of the same output).
		type prog struct {
			procs []vdcm.Ref
			key   string
		}
		merged := map[string]*prog{}
		var order []string
		for _, members := range byRoot {
			names := map[string]bool{}
			var ps []vdcm.Ref
			for _, i := range members {
				for n := range chains[i].names {
					names[n] = true
				}
				ps = append(ps, chains[i].p)
			}
			k := strings.Join(sortedKeys(names), "\x00")
			if m := merged[k]; m != nil {
				m.procs = append(m.procs, ps...)
			} else {
				merged[k] = &prog{procs: ps, key: k}
				order = append(order, k)
			}
		}
		if len(merged) < 2 {
			continue
		}
		// A name that two programmes share partly (a shared output name next to an own one) is not a distinct programme: be safe.
		seen := map[string]bool{}
		for _, k := range order {
			for _, n := range strings.Split(k, "\x00") {
				if seen[n] {
					ok = false
				}
				seen[n] = true
			}
		}
		if !ok {
			continue
		}
		f := fanout{input: in}
		sort.Strings(order)
		for _, k := range order {
			ps := uniqueRefs(merged[k].procs)
			f.groups = append(f.groups, ps)
		}
		sort.Slice(f.groups, func(i, j int) bool { return f.groups[i][0].NativeID < f.groups[j][0].NativeID })
		out = append(out, f)
	}
	return out
}

func uniqueRefs(in []vdcm.Ref) []vdcm.Ref {
	seen := map[vdcm.Ref]bool{}
	var out []vdcm.Ref
	for _, r := range in {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NativeID < out[j].NativeID })
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- fallback names ----------------------------------------------------------------------------------------------------------

var genericName = regexp.MustCompile(`(?i)^(program|programme|service|pgm)[ _#-]*\d*$`)

// IsGenericName reports whether a service name carries no information: empty, or a word such as "Program" or "Service" with an optional
// number ("Program 3847", "Service01"), which is what a device shows for a service nobody named.
func IsGenericName(n string) bool {
	n = strings.TrimSpace(n)
	return n == "" || genericName.MatchString(n)
}

// fallbackName is the name of a component whose picked name is generic or is the anchor: "<name> @ <source>" where the source is the name
// of the (smallest) source TS member, so that "Program 3847" of one file or multicast group is told from the one of another. A component
// without a source member keeps its name. Deterministic: the same inventory gives the same name; a real name replaces it at the next run
// without touching the service identity (the anchor does not depend on the name).
func fallbackName(c Component, byRef map[vdcm.Ref]vdcm.Entity) string {
	if !IsGenericName(c.Name) && c.Name != c.Anchor {
		return c.Name
	}
	var srcs []string
	for r, role := range c.Members {
		if role == RoleSource && r.Kind == vdcm.KindSource {
			if n := strings.TrimSpace(byRef[r].Name); n != "" {
				srcs = append(srcs, n)
			}
		}
	}
	if len(srcs) == 0 {
		return c.Name
	}
	sort.Strings(srcs)
	base := c.Name
	if c.Name == c.Anchor || strings.TrimSpace(c.Name) == "" {
		base = "Service"
		for _, d := range c.Delivery {
			if sid := intOf(byRef[d], "sid"); sid > 0 {
				base = "Service " + itoa(sid)
				break
			}
		}
	}
	return base + " @ " + srcs[0]
}

// GeneratedBase reports whether a name is a fallback name ("<generic name> @ <source>", fallbackName) and returns the part before the source.
// A real name that happens to contain " @ " ("News @ 6") is not one: only a generic base counts.
func GeneratedBase(n string) (string, bool) {
	i := strings.LastIndex(n, " @ ")
	if i <= 0 {
		return n, false
	}
	base := n[:i]
	if IsGenericName(base) {
		return base, true
	}
	return n, false
}

func intOf(e vdcm.Entity, key string) int {
	switch v := e.Attrs[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}

func itoa(i int) string { return strconv.Itoa(i) }
