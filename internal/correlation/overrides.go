package correlation

import (
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// Programme overrides (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P4): the operator says that entities of one vDCM are separate services
// ("different_programme") or one service ("one_programme"). The single-device builder decides them before the automatic programme split
// (internal/service/overrides.go); this file carries them from the stored rows to the builder, and the verdicts back.
//
// Both writers of the single-device services, the correlation engine and the Syncer, read the same rows and pass the same options, so they
// agree on the result. The kinds are decided on one vDCM; same_service and never_merge keep joining and keeping apart services across
// vDCMs.

// OverrideTypeDifferent and OverrideTypeOne are the stored types (correlation_override.type).
const (
	OverrideTypeDifferent = service.OverrideDifferent
	OverrideTypeOne       = service.OverrideOne
)

// OverrideResult is what became of one programme override in a run.
type OverrideResult struct {
	// Result is service.VerdictApplied, VerdictAlready, VerdictOverridden, VerdictNotPossible or VerdictNoEntities.
	Result string
	Reason string
	// By is the override that wins over this one (Result overridden).
	By string
	// SplitAt is the native ID of the input service the component was split at.
	SplitAt string
	// VDCMID is the device the override was decided on.
	VDCMID string
	// Name is the service name the override asks for (one programme; "" for none). Named says that the service that holds the entities
	// got it; NameNote says, when it did not, why (nameServices).
	Name     string
	Named    bool
	NameNote string
}

// programmeOverridesOf lists, oldest first (the order of in), the programme overrides with the entities that lie on device dev.
func programmeOverridesOf(all []Override, dev string, byID map[string]*Entity) []service.ProgrammeOverride {
	var out []service.ProgrammeOverride
	for _, o := range all {
		if !service.IsProgrammeOverride(o.Type) {
			continue
		}
		po := service.ProgrammeOverride{ID: o.ID, Kind: o.Type, Name: o.ServiceName}
		for _, id := range o.EntityIDs {
			if e := byID[id]; e != nil && e.VDCMID == dev {
				po.Refs = append(po.Refs, vdcm.Ref{Kind: e.Kind, NativeID: e.NativeID})
			}
		}
		if len(po.Refs) > 0 {
			out = append(out, po)
		}
	}
	return out
}

// mergeOverrideVerdicts combines the verdicts of the devices into one result per override. An override has the entities of one device; if
// it has entities on several, the most informative verdict wins (applied, then not possible, overridden, already, none).
func mergeOverrideVerdicts(perDev map[string][]service.OverrideVerdict) map[string]OverrideResult {
	rank := map[string]int{service.VerdictApplied: 5, service.VerdictNotPossible: 4, service.VerdictOverridden: 3, service.VerdictAlready: 2, service.VerdictNoEntities: 1}
	var devs []string
	for d := range perDev {
		devs = append(devs, d)
	}
	sort.Strings(devs)
	var out map[string]OverrideResult
	for _, d := range devs {
		for _, v := range perDev[d] {
			if out == nil {
				out = map[string]OverrideResult{}
			}
			cur, ok := out[v.ID]
			if ok && rank[cur.Result] >= rank[v.Result] {
				continue
			}
			out[v.ID] = OverrideResult{Result: v.Result, Reason: v.Reason, By: v.By, SplitAt: v.SplitAt, VDCMID: d}
		}
	}
	return out
}

// OverrideNote is what Explain says about one programme override.
type OverrideNote struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Result is applied, already, overridden, not_possible or no_entities (service.Verdict*).
	Result string `json:"result"`
	// Entities are the names of the entities the override is about.
	Entities []string `json:"entities"`
	Reason   string   `json:"reason"`
	// By is the override that wins over this one (Result overridden).
	By       string `json:"by,omitempty"`
	Sentence string `json:"sentence"`
}

// OverrideSentence is the one sentence that says what an override did, for Explain and the list of overrides. names are the entity names.
func OverrideSentence(typ string, names []string, r OverrideResult) string {
	what := "are separate services (different programmes)"
	if typ == OverrideTypeOne {
		what = "are one service (one programme)"
	}
	subject := `"` + strings.Join(names, `" and "`) + `"`
	head := "operator override: " + subject + " " + what
	var body string
	switch r.Result {
	case service.VerdictApplied:
		body = head + ": applied, " + r.Reason
	case service.VerdictAlready:
		body = head + ": nothing to do, " + r.Reason
	case service.VerdictOverridden:
		body = head + ": not applied, " + r.Reason + " (override " + r.By + ")"
	case service.VerdictNotPossible:
		body = head + ": cannot be applied, " + r.Reason + "; the automatic result stays"
	default:
		body = head + ": not applied, " + r.Reason
	}
	switch {
	case r.Name == "":
	case r.Named:
		body += `; named "` + r.Name + `"`
	case r.NameNote != "":
		body += `; the name "` + r.Name + `" is not used: ` + r.NameNote
	default:
		body += `; the name "` + r.Name + `" is not used`
	}
	return body + "."
}

// nameServices gives the services the names of the one-programme overrides that name them (service.AssignOverrideNames), after the services
// are formed: the name of an override wins over the automatic name, whatever stage the automatic rule took it from. It is done on the finished
// services, not in the single-device builder, because the builder's names are what the twin and pairing rules compare; the Syncer applies the
// same rule to the single-device services (service.NameComponents) so that the two writers agree. It also tells each result whether the name
// was used.
func nameServices(overrides []Override, res *ServiceResult) {
	var cands []service.NameCandidate
	for _, o := range overrides {
		if o.Type != OverrideTypeOne || o.ServiceName == "" {
			continue
		}
		r := res.OverrideResults[o.ID]
		cands = append(cands, service.NameCandidate{ID: o.ID, Name: o.ServiceName, Keys: o.EntityIDs, Result: r.Result, By: r.By})
	}
	if len(cands) == 0 {
		return
	}
	targets := make([]map[string]bool, len(res.Services))
	for i, x := range res.Services {
		t := make(map[string]bool, len(x.Members))
		for id, role := range x.Members {
			if role != service.RoleLeg && role != service.RoleReceiver {
				t[id] = true
			}
		}
		targets[i] = t
	}
	names, outcomes := service.AssignOverrideNames(cands, targets)
	for i, n := range names {
		res.Services[i].Name = n
	}
	for id, oc := range outcomes {
		r, ok := res.OverrideResults[id]
		if !ok {
			continue
		}
		r.Name, r.Named, r.NameNote = oc.Name, oc.Named, oc.Reason
		if oc.Reason == "a newer override names the same service" {
			r.NameNote += " (override " + oc.By + ")"
		}
		res.OverrideResults[id] = r
	}
}

// overrideNotes lists the programme overrides over the entities of the services that hold the input (or its input services).
func overrideNotes(snap Snapshot, out Output, inputID string, children []string, byID map[string]*Entity) []OverrideNote {
	if len(snap.Overrides) == 0 {
		return nil
	}
	relevant := map[string]bool{inputID: true}
	for _, c := range children {
		relevant[c] = true
	}
	for _, x := range out.Services.Services {
		if _, ok := x.Members[inputID]; ok {
			for id := range x.Members {
				relevant[id] = true
			}
		} else {
			for _, c := range children {
				if _, ok := x.Members[c]; ok {
					for id := range x.Members {
						relevant[id] = true
					}
				}
			}
		}
	}
	var notes []OverrideNote
	for _, o := range snap.Overrides {
		if !service.IsProgrammeOverride(o.Type) {
			continue
		}
		touches := false
		var names []string
		for _, id := range o.EntityIDs {
			if relevant[id] {
				touches = true
			}
			if e := byID[id]; e != nil {
				names = append(names, e.Name)
			}
		}
		if !touches {
			continue
		}
		r, ok := out.Services.OverrideResults[o.ID]
		if !ok {
			r = OverrideResult{Result: service.VerdictNoEntities, Reason: "its entities no longer exist"}
		}
		notes = append(notes, OverrideNote{ID: o.ID, Type: o.Type, Result: r.Result, Entities: names, Reason: r.Reason, By: r.By, Sentence: OverrideSentence(o.Type, names, r)})
	}
	return notes
}
