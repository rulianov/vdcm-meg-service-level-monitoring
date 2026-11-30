package alarmtimeline

import (
	"fmt"
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

/*
 * Some alarms of the P1/P2/P3 graph can only be raised by part of the things a service is made of. An empty
 * series of such an alarm must not read as "checked and healthy" where the alarm cannot occur. The decision is
 * made here, from the entities of the service, so the UI only prints the answer.
 *
 * Only rules the repository's own evidence supports are listed in conditionalRules.
 */

// Origin of a block of a service: where its stream comes from.
const (
	OriginProcessed   = "processed"
	OriginPassThrough = "pass_through"
)

// Answers of Applicability.Applies.
const (
	// AppliesYes: every classified block of the service can raise the alarm.
	AppliesYes = "applies"
	// AppliesPartial: some blocks can raise it and some cannot.
	AppliesPartial = "partial"
	// AppliesNone: no block of the service can raise it.
	AppliesNone = "none"
	// AppliesUnknown: nothing is known about the blocks, or the subject spans many services.
	AppliesUnknown = "unknown"
)

// conditionalRule says that an alarm can only be raised by blocks of one origin.
type conditionalRule struct {
	AlarmID int
	Name    string
	// Rule is the machine name of the condition.
	Rule string
	// Evidence is where the repository says so; it documents the rule and is not sent to clients.
	Evidence string
}

// conditionalRules is the whole list of alarms with a condition, and the evidence for each.
//
// PTS Discontinuity (800) is in the vMFP alarm settings of every captured device and in none of the XGRESS
// ones (reference/captures/*/api_v2_AlarmSettings_{vMFP,Xgress}.json); board 2 is the processing
// application (docs/ARCHITECTURE.md §8.2); its real samples carry "Board 2, UserTag <processing service>"
// and bind to a processing service (docs/OPEN_QUESTIONS.md Appendix A, internal/alarm/bind_test.go).
// A service that is only passed through is never handled by the vMFP, so the alarm cannot occur on it.
//
// Not listed, because the repository does not say they are conditional: User Selected PCR PID Error (75, its
// name suggests a PCR PID has to be selected, unverified), CC Error and the other P1 alarms on a TS without
// the relevant PIDs, and the audio/video or SRT alarms (they are not ETR 290 alarms).
var conditionalRules = []conditionalRule{
	{AlarmID: 800, Name: "PTS Discontinuity", Rule: "processed_only", Evidence: "vMFP-only alarm setting; board 2 is the processing application"},
}

// EntityFact is what the decision needs to know about one member of a service.
type EntityFact struct {
	ID       string
	Kind     string
	Label    string
	VDCMID   string
	VDCMName string
	// Origin is attrs.origin as stored ("processed", "passthrough", ...), empty when the entity has none.
	Origin string
	// UpstreamKind is attrs.upstreamKind of an output service: input, descrambled, processed, virtual, unknown.
	UpstreamKind string
}

// Block is a member of the service that was classified.
type Block struct {
	EntityID string `json:"entityId"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	// Origin is processed or pass_through.
	Origin   string `json:"origin"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
}

// Applicability tells where one conditional alarm can occur in the subject of a response.
type Applicability struct {
	AlarmID  int    `json:"alarmId"`
	Name     string `json:"name"`
	Priority string `json:"priority"`
	Rule     string `json:"rule"`
	// Applies is applies, partial, none or unknown.
	Applies string `json:"applies"`
	// Reason is one sentence for operators.
	Reason string `json:"reason"`
	// Blocks are the classified blocks: the processed ones the alarm can come from, and the pass-through
	// ones it cannot. Both lists are shortened to MaxBlocks entries each.
	Blocks []Block `json:"blocks"`
}

// MaxBlocks bounds the blocks of one Applicability.
const MaxBlocks = 12

// OriginOf classifies a block: processed, pass_through, or "" when it cannot be told.
// attrs.origin is read first (a stable flag the inventory is gaining), then the facts the inventory has
// today: processing services and profiles are always processed, the upstream of an output service says
// where its stream comes from, and a loop-through output passes a whole TS on without splitting it.
func OriginOf(f EntityFact) string {
	switch vdcm.Kind(f.Kind) {
	case vdcm.KindProcessingService, vdcm.KindProfile:
		return OriginProcessed
	}
	if o := parseOrigin(f.Origin); o != "" {
		return o
	}
	switch vdcm.Kind(f.Kind) {
	case vdcm.KindOutputService:
		switch strings.ToLower(strings.TrimSpace(f.UpstreamKind)) {
		case "processed":
			return OriginProcessed
		case "input":
			return OriginPassThrough
		}
	case vdcm.KindOutputLTTS:
		return OriginPassThrough
	}
	return ""
}

func parseOrigin(s string) string {
	s = strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(s)))
	switch s {
	case "processed", "transcoded":
		return OriginProcessed
	case "passthrough", "pass_through":
		return OriginPassThrough
	}
	return ""
}

// Applicabilities decides, for each conditional alarm, where it can occur in the subject. A service is judged
// by its member entities; a vDCM spans many services, so the answer there is a neutral "unknown" note.
func Applicabilities(kind ScopeKind, facts []EntityFact) []Applicability {
	out := make([]Applicability, 0, len(conditionalRules))
	for _, r := range conditionalRules {
		p, _ := priorityOfType(r.AlarmID)
		a := Applicability{AlarmID: r.AlarmID, Name: r.Name, Priority: p, Rule: r.Rule, Blocks: []Block{}}
		if kind != ScopeService {
			a.Applies = AppliesUnknown
			a.Reason = fmt.Sprintf("%s applies to transcoded services only. This graph covers every service of the device, so an empty series says nothing about a pass-through service.", r.Name)
			out = append(out, a)
			continue
		}
		decide(&a, r, facts)
		out = append(out, a)
	}
	return out
}

func decide(a *Applicability, r conditionalRule, facts []EntityFact) {
	var processed, passed []Block
	var processing []Block // the processing services themselves, the block an operator knows
	for _, f := range facts {
		o := OriginOf(f)
		if o == "" {
			continue
		}
		b := Block{EntityID: f.ID, Label: f.Label, Kind: f.Kind, Origin: o, VDCMID: f.VDCMID, VDCMName: f.VDCMName}
		switch o {
		case OriginProcessed:
			processed = append(processed, b)
			if vdcm.Kind(f.Kind) == vdcm.KindProcessingService {
				processing = append(processing, b)
			}
		case OriginPassThrough:
			passed = append(passed, b)
		}
	}
	// Name the processing services when there are any; otherwise whatever else is processed.
	named := processing
	if len(named) == 0 {
		named = processed
	}
	sortBlocks(named)
	sortBlocks(passed)
	a.Blocks = append(append(a.Blocks, capBlocks(named)...), capBlocks(passed)...)
	switch {
	case len(facts) == 0:
		a.Applies = AppliesUnknown
		a.Reason = fmt.Sprintf("%s applies to transcoded services only. This service has no known blocks, so it is not known whether it can raise it and an empty series proves nothing.", r.Name)
	case len(processed) == 0:
		a.Applies = AppliesNone
		if len(passed) > 0 {
			a.Reason = fmt.Sprintf("%s applies to transcoded services only: this service is pass-through, so none is expected.", r.Name)
		} else {
			a.Reason = fmt.Sprintf("%s applies to transcoded services only: this service has no processing block, so none is expected.", r.Name)
		}
	case len(passed) == 0:
		a.Applies = AppliesYes
		a.Reason = fmt.Sprintf("%s applies to this service: it is transcoded in %s.", r.Name, blockList(named))
	default:
		a.Applies = AppliesPartial
		a.Reason = fmt.Sprintf("%s can only be raised where the service is transcoded (%s). Pass-through %s cannot raise it, so a quiet series says nothing about %s.",
			r.Name, blockList(named), outputsOf(passed), pronoun(passed))
	}
}

func sortBlocks(b []Block) {
	sort.SliceStable(b, func(i, j int) bool {
		if b[i].Label != b[j].Label {
			return b[i].Label < b[j].Label
		}
		return b[i].EntityID < b[j].EntityID
	})
}

func capBlocks(b []Block) []Block {
	if len(b) > MaxBlocks {
		return b[:MaxBlocks]
	}
	return b
}

func labelOf(b Block) string {
	if b.Label == "" {
		return b.Kind
	}
	return b.Label
}

// blockList is "block X" or "blocks X, Y and 3 more" (names are not quoted: they are shown as text).
func blockList(b []Block) string {
	return listNames("block", "blocks", b)
}

func outputsOf(b []Block) string {
	return listNames("output", "outputs", b)
}

func pronoun(b []Block) string {
	if len(b) == 1 {
		return "it"
	}
	return "them"
}

func listNames(one, many string, b []Block) string {
	const shown = 3
	names := make([]string, 0, shown)
	seen := map[string]bool{}
	for _, x := range b {
		n := labelOf(x)
		if seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	noun := one
	if len(names) > 1 {
		noun = many
	}
	if len(names) <= shown {
		return noun + " " + joinAnd(names)
	}
	return fmt.Sprintf("%s %s and %d more", many, strings.Join(names[:shown], ", "), len(names)-shown)
}

func joinAnd(n []string) string {
	switch len(n) {
	case 0:
		return ""
	case 1:
		return n[0]
	}
	return strings.Join(n[:len(n)-1], ", ") + " and " + n[len(n)-1]
}
