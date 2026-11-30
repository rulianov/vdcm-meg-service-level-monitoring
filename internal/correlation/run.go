package correlation

import (
	"sort"

	"vdcm-monitor/internal/hostid"
)

// StoredLink is a row of table link.
type StoredLink struct {
	ID          string
	From, To    string
	Rule        string
	Confidence  float64
	Status      string
	DecidedBy   string
	Explanation Explanation
}

// Snapshot is the stored state one run reads.
type Snapshot struct {
	Devices   []Device
	Entities  []Entity
	Edges     []Edge
	Rules     []Rule // nil: DefaultRules
	Links     []StoredLink
	Overrides []Override
	Services  []ExistingService
	Limits    Limits
	// Model is the redundancy_model setting for this run: "groups" selects the groups model (carry-only membership,
	// the generalised step 4a, the new anchor); anything else, including "", is the legacy model, whose result is
	// byte-identical to what the run produced before the setting existed.
	Model string
	// NoNameTwin switches the name twin (nametwin.go) off; the zero value leaves it on. The engine sets it from the
	// kill switch (appsettings.RedundancyModel.PairNameJoinOff).
	NoNameTwin bool
	// NoHostForms switches the host identity of the keys off (the kill switch redundancy_model.hostFormsOff): keys match as stored.
	NoHostForms bool
	// NoProgrammeSplit and NoFallbackNames switch the programme split and the fallback names of service formation off (the kill switches
	// redundancy_model.programmeSplitOff / fallbackNamesOff).
	NoProgrammeSplit, NoFallbackNames bool
	// NoSafePairing restores the old pairing by shared or generic names and duplicated service ids (the kill switch genericNameJoinOff).
	NoSafePairing bool
	// Hosts is the resolution table: the DNS answers (and their state) of the host names the keys and the registry use,
	// as the asynchronous resolver (internal/hostid) holds them when the snapshot is taken. nil: no names resolved. The run never
	// asks DNS; it reads this table, so the same snapshot gives the same links (docs/DESIGN_PATH_PAIR_ROBUST.md section 6).
	Hosts map[string]hostid.Resolution
}

// Output is what one run computes.
type Output struct {
	// Derived are the correlation_key rows that rules write (a subset of the
	// effective keys); a run replaces the stored ones with these.
	Derived  []DerivedRow
	Links    []Link
	Services ServiceResult
	Plan     ServicePlan
	// NonIdentifying lists key values excluded from matching.
	NonIdentifying []NonIdentifying
	// Eff are the effective keys by entity (for the review queue).
	Eff map[string][]EKey
}

// Decisions extracts the operator decisions from stored links.
func Decisions(links []StoredLink) map[Pair]Decision {
	out := map[Pair]Decision{}
	for _, l := range links {
		if l.Status == StatusPinned || l.Status == StatusRejected {
			out[Pair{l.From, l.To}] = Decision{Status: l.Status, By: l.DecidedBy}
		}
	}
	return out
}

// Run computes keys, links and services from the stored state. It is a pure
// function: the same snapshot gives the same output, whatever the order of
// its slices.
func Run(snap Snapshot) Output {
	out, _ := RunTraced(snap, "")
	return out
}

// RunTraced is Run that also returns how the link decision of the input entity traceInput was made (nil when
// traceInput is empty or names no input). The output is identical to Run's.
func RunTraced(snap Snapshot, traceInput string) (Output, *InputTrace) {
	rules := NewRuleSet(snap.Rules)
	ents := append([]Entity(nil), snap.Entities...)
	sort.Slice(ents, func(i, j int) bool { return ents[i].ID < ents[j].ID })
	edges := append([]Edge(nil), snap.Edges...)
	sort.Slice(edges, func(i, j int) bool {
		a, b := edges[i], edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.Kind < b.Kind
	})
	devs := append([]Device(nil), snap.Devices...)
	sort.Slice(devs, func(i, j int) bool { return devs[i].ID < devs[j].ID })

	decisions := Decisions(snap.Links)
	lr := ComputeLinks(LinkInput{Entities: ents, Devices: devs, Rules: rules, Decisions: decisions, SIDs: SIDsOf(ents, edges), Edges: edges, TraceInput: traceInput,
		Hosts: hostid.Build(HostDevices(devs), snap.Hosts), NoHostForms: snap.NoHostForms})

	out := Output{NonIdentifying: lr.NonIdentifying, Eff: lr.Eff}
	for _, e := range ents {
		stored := map[string]bool{}
		for _, k := range e.Keys {
			stored[k.Type+"\x00"+k.Value] = true
		}
		for _, k := range lr.Eff[e.ID] {
			// The primary key of correlation_key has no direction: a derived
			// key that differs from a stored one only there is not written.
			if k.FromRule && !stored[k.Type+"\x00"+k.Value] {
				out.Derived = append(out.Derived, DerivedRow{EntityID: e.ID, Key: Key{Type: k.Type, Value: k.Value, Direction: k.Direction, Attrs: withRule(k.Key, k.RuleID)}})
			}
		}
	}
	out.Links = lr.Links

	// A pinned link stays even when its keys no longer match.
	have := map[Pair]bool{}
	for _, l := range lr.Links {
		have[Pair{l.From, l.To}] = true
	}
	present := map[string]bool{}
	for _, e := range ents {
		present[e.ID] = true
	}
	for _, s := range snap.Links {
		p := Pair{s.From, s.To}
		if s.Status == StatusPinned && !have[p] && present[s.From] && present[s.To] {
			out.Links = append(out.Links, Link{From: s.From, To: s.To, Rule: s.Rule, Confidence: s.Confidence, Status: StatusPinned, Explanation: s.Explanation})
		}
	}
	// A link that only a DNS answer supported stays while that name has not been looked up yet: right after a restart every name is
	// "pending", and "not yet known" is not "no match" (an internal note that is not part of this repository S1). It goes when the name is answered and no
	// longer leads there, or does not resolve, or no key names it any more.
	names := map[string]bool{}
	for _, n := range HostNames(snap) {
		names[n] = true
	}
	for _, sl := range snap.Links {
		p := Pair{sl.From, sl.To}
		if snap.NoHostForms || sl.Status != StatusAuto || have[p] || !present[sl.From] || !present[sl.To] {
			continue
		}
		if waitsForDNS(sl.Explanation, snap.Hosts, names) {
			l := Link{From: sl.From, To: sl.To, Rule: sl.Rule, Confidence: sl.Confidence, Status: StatusAuto, Explanation: sl.Explanation}
			out.Links = append(out.Links, l)
			have[p] = true
		}
	}
	sort.Slice(out.Links, func(i, j int) bool {
		if out.Links[i].To != out.Links[j].To {
			return out.Links[i].To < out.Links[j].To
		}
		return out.Links[i].From < out.Links[j].From
	})

	out.Services = ComputeServices(ServiceInput{Devices: devs, Entities: ents, Edges: edges, Links: out.Links, Eff: lr.Eff,
		Overrides: snap.Overrides, Limits: snap.Limits, Model: snap.Model, Stored: snap.Services, NoNameTwin: snap.NoNameTwin,
		NoProgrammeSplit: snap.NoProgrammeSplit, NoFallbackNames: snap.NoFallbackNames, NoSafePairing: snap.NoSafePairing})
	out.Plan = ReconcileModelWith(snap.Model, out.Services.Services, snap.Services, operatorJoins(snap.Overrides))
	return out, lr.Trace
}
