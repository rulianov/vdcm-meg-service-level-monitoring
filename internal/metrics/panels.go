package metrics

import (
	_ "embed"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Panels say how the catalogue's metrics are drawn in the service and vDCM Metrics tabs: which metrics share one
// chart, in which section the chart sits, and how it is presented. They follow the Grafana dashboards in
// reference/grafana-dashboards (a section is a Grafana row, a panel a Grafana panel, in Grafana order), so the
// UI shows an operator the charts he knows. panels.yaml is the data; the checks here and in the tests keep it
// consistent with metrics.yaml (every part exists, applies to the section's blocks, has the unit and the kind
// its view needs). Nothing in a panel reaches an expression: queries still name catalogue keys only.

//go:embed panels.yaml
var panelsYAML []byte

// View is how a panel is drawn.
type View string

const (
	// ViewLine: lines of gauges and rates, one per series.
	ViewLine View = "line"
	// ViewEvents: dots, one per step that had events (events metrics only); every part is an events metric.
	ViewEvents View = "events"
	// ViewState: a 0/1 or enumerated state as a state bar or timeline (gauges).
	ViewState View = "state"
	// ViewBar: the latest value (or the value at the end of the range) per series as a bar, for durations and levels (gauges).
	ViewBar View = "bar"
	// ViewShare: a donut of each series' total over the range, derived by the client from the events series of
	// the panel named in Of (Grafana "X / TS" pies). The service serves no extra data for it.
	ViewShare View = "share"
)

// Tier says whether a panel is shown at once ("key") or behind "More charts" ("more").
const (
	TierKey  = "key"
	TierMore = "more"
)

// Section is a group of panels: a Grafana row for one protocol and direction (or a family of vDCM host charts).
type Section struct {
	ID    string `json:"id" yaml:"id"`
	Title string `json:"title" yaml:"title"`
	// Protocol is the chip the UI filters by: ts, fec, srt, rist, zixi, rtmp, abr2ts, packager, processing,
	// scramble, status, smpte2022, smpte2110, tsohttp, realignment, host, app.
	Protocol string `json:"protocol" yaml:"protocol"`
	// Direction is in, out or both for sections of a service block; absent for the vDCM sections.
	Direction string `json:"direction,omitempty" yaml:"direction"`
	// Scope is entity (blocks of a service: ask with a serviceId or entityId) or vdcm (ask with a vdcmId).
	Scope string `json:"scope" yaml:"scope"`
	// Kinds are the block kinds the section applies to (entity scope only): a hop whose kind is listed offers it.
	Kinds []string `json:"kinds,omitempty" yaml:"kinds"`
	// Requires lists the transports (relevance.go: srt, rist, zixi, rtmp, udp, abr2ts, ...) a block must have for
	// the section to make sense; absent means the section is generic. A hop's relevantPanelIds leaves the panels of
	// the sections that do not match out.
	Requires []string `json:"requires,omitempty" yaml:"requires"`
	Order    int      `json:"order" yaml:"order"`
	// Grafana lists the dashboards (file name without vn-linear- and -consul.json) the section is taken from;
	// absent for sections that are not in Grafana.
	Grafana []string `json:"grafana,omitempty" yaml:"grafana"`
}

// Panel is one chart.
type Panel struct {
	ID      string `json:"id" yaml:"id"`
	Section string `json:"section" yaml:"section"`
	// Title is the Grafana panel title (without "$instance"); panels that are not in Grafana carry Extra.
	Title string `json:"title" yaml:"title"`
	// Parts are the catalogue keys drawn in the panel, in legend order. A chart never mixes a kind: an events
	// panel holds only events metrics, a line panel only gauges and rates with one unit. The one exception is a
	// part declared in Overlays, which has a unit of its own on a second axis.
	Parts []string `json:"parts" yaml:"parts"`
	View  View     `json:"view" yaml:"view"`
	// Unit is the axis unit. For line, state and bar panels it is the unit of every part. For an events panel it
	// names what is counted in general ("packets"), each series carries its own unit.
	Unit string `json:"unit" yaml:"unit"`
	// Min is the lower bound of the axis; absent means automatic (Grafana's default).
	Min *float64 `json:"min,omitempty" yaml:"min"`
	// Max is the upper bound of the axis; absent means automatic. Together with Min it fixes the scale of a
	// percentage chart (Grafana: min 0, max 100) so that two charts of the same quantity read alike.
	Max *float64 `json:"max,omitempty" yaml:"max"`
	// Thresholds mark values on the axis, drawn as a quiet line or band from Value upwards in Colour (Grafana
	// threshold steps above the base step: [{value: 80, colour: red}]). They are a guide to the eye; they do not
	// change the data.
	Thresholds []Threshold `json:"thresholds,omitempty" yaml:"thresholds"`
	// Description is the Grafana panel description: what the quantity means, shown as the chart's help text.
	Description string `json:"description,omitempty" yaml:"description"`
	// AxisLabel titles the main axis (Grafana "Axis label"), for example "Encoding Load Limiter".
	AxisLabel string `json:"axisLabel,omitempty" yaml:"axisLabel"`
	// Overlays draw some parts in a different way from the rest of the chart, on a second axis with a unit of
	// its own (Grafana: an override of a series by name). Line panels only.
	Overlays []Overlay `json:"overlays,omitempty" yaml:"overlays"`
	// Stack lists parts drawn as stacked areas, one above the other in the order the series come (CPU cores in use
	// by mode: the top of the stack is the total). The numbers in the legend and the tooltip stay each series' own.
	// Line panels only; a stacked part is never an overlay or a reference.
	Stack []string `json:"stack,omitempty" yaml:"stack"`
	// Reference lists parts drawn as a thin dashed line in a neutral colour: a limit or a size to read the other lines
	// against (the number of CPU cores next to the cores in use, and next to the load average). Line panels only.
	Reference []string `json:"reference,omitempty" yaml:"reference"`
	Tier      string   `json:"tier" yaml:"tier"`
	// Order is the Grafana order (row, then top to bottom, left to right) within the section.
	Order int `json:"order" yaml:"order"`
	// Draw overrides the usual mark of the view where Grafana does: "points" for a line panel drawn as dots.
	Draw string `json:"draw,omitempty" yaml:"draw"`
	// Of (share panels only) is the id of the events panel the donut totals, By the way slices are named:
	// "entity" (the block of the service) and series label names ("srt_config", "pid", "type").
	Of string   `json:"of,omitempty" yaml:"of"`
	By []string `json:"by,omitempty" yaml:"by"`
	// Shares (events panels, derived) lists the share panels that belong to it, in order.
	Shares []string `json:"shares,omitempty" yaml:"-"`
	// Extra marks a panel that is not in the Grafana dashboards (the catalogue has the metric, Grafana does not draw it).
	Extra bool `json:"extra,omitempty" yaml:"extra"`
	// Note says where the presentation deviates from Grafana, and why.
	Note string `json:"note,omitempty" yaml:"note"`
	// Custom marks the chart of a custom metric (custom.go); the built-in panels have none.
	Custom bool `json:"custom,omitempty" yaml:"-"`
}

// Threshold is a marked value on a panel's axis.
type Threshold struct {
	Value  float64 `json:"value" yaml:"value"`
	Colour string  `json:"colour" yaml:"colour"` // red, amber or green
}

// Overlay says that one part of a line panel is drawn differently from the others: its own mark, on its own
// axis, in its own unit. The Grafana "Encoding Load Limiter" panels overlay the long-term delay (seconds, a line on
// a right-hand axis "Delay") on the throttle (percent, points). Auto bounds (no min, max) are the default for
// the overlay axis, as in Grafana.
type Overlay struct {
	// Part is a key of the panel's Parts.
	Part string `json:"part" yaml:"part"`
	// Draw is line or points.
	Draw string `json:"draw" yaml:"draw"`
	// Axis is right: the overlay has an axis of its own on the right.
	Axis string `json:"axis" yaml:"axis"`
	// AxisLabel titles that axis ("Delay").
	AxisLabel string `json:"axisLabel" yaml:"axisLabel"`
	// Unit is the unit of the part (the catalogue's); it differs from the panel's.
	Unit string `json:"unit" yaml:"unit"`
}

// Unlisted is a catalogue metric deliberately drawn in no panel.
type Unlisted struct {
	Metric string `yaml:"metric"`
	Reason string `yaml:"reason"`
}

// PanelSet is the parsed panels.yaml.
type PanelSet struct {
	Sections []Section // by order
	Panels   []Panel   // by section order, panel order
	Unlisted []Unlisted

	sec  map[string]*Section
	pnl  map[string]*Panel
	bySc map[string][]*Panel
}

// Section looks a section up.
func (p *PanelSet) Section(id string) (*Section, bool) { s, ok := p.sec[id]; return s, ok }

// Panel looks a panel up.
func (p *PanelSet) Panel(id string) (*Panel, bool) { q, ok := p.pnl[id]; return q, ok }

// SectionPanels returns the panels of a section in order.
func (p *PanelSet) SectionPanels(section string) []*Panel { return p.bySc[section] }

// ForKind returns, in section and panel order, the panels of the sections that apply to a block kind.
func (p *PanelSet) ForKind(kind string) []*Panel {
	var out []*Panel
	for i := range p.Sections {
		s := &p.Sections[i]
		if s.Scope == "entity" && slices.Contains(s.Kinds, kind) {
			out = append(out, p.bySc[s.ID]...)
		}
	}
	return out
}

var (
	sharedOnce sync.Once
	shared     *PanelSet
)

// panelSet returns the panels of this service: the built-in set, cut to the metrics of its catalogue (a service
// built on another catalogue never offers a panel it cannot draw).
func (s *Service) panelSet() *PanelSet {
	sharedOnce.Do(func() { shared = DefaultPanels() })
	if s.Custom != nil { // the built-in panels plus the custom ones, both already checked against the effective catalogue
		return s.Custom.Panels()
	}
	if s.Cat == nil {
		return shared
	}
	return shared.restrictTo(s.Cat)
}

// restrictTo drops the panels that draw a metric the catalogue does not have, with the share panels of a dropped panel.
func (p *PanelSet) restrictTo(cat *Catalogue) *PanelSet {
	keep := func(q *Panel) bool {
		for _, k := range q.Parts {
			if _, ok := cat.Lookup(k); !ok {
				return false
			}
		}
		return q.View != ViewShare || func() bool { _, ok := p.pnl[q.Of]; return ok }()
	}
	out := &PanelSet{Unlisted: p.Unlisted, sec: map[string]*Section{}, pnl: map[string]*Panel{}, bySc: map[string][]*Panel{}}
	out.Sections = slices.Clone(p.Sections)
	for i := range out.Sections {
		out.sec[out.Sections[i].ID] = &out.Sections[i]
	}
	for _, q := range p.Panels {
		if keep(&q) {
			out.Panels = append(out.Panels, q)
		}
	}
	for i := range out.Panels {
		q := &out.Panels[i]
		out.pnl[q.ID] = q
		out.bySc[q.Section] = append(out.bySc[q.Section], q)
	}
	return out
}

// pick returns the panels for which keep is true and the sections they sit in, both in order, as values for a
// response (never nil).
func (p *PanelSet) pick(keep func(*Panel) bool) ([]Section, []Panel) {
	secs, pans := []Section{}, []Panel{}
	has := map[string]bool{}
	for i := range p.Panels {
		if keep(&p.Panels[i]) {
			pans = append(pans, p.Panels[i])
			has[p.Panels[i].Section] = true
		}
	}
	for _, s := range p.Sections {
		if has[s.ID] {
			secs = append(secs, s)
		}
	}
	return secs, pans
}

// DefaultPanels is the built-in panel set (the embedded panels.yaml), validated against the default catalogue.
func DefaultPanels() *PanelSet {
	ps, err := ParsePanels(panelsYAML, Default())
	if err != nil {
		panic("panels.yaml: " + err.Error()) // checked by the tests
	}
	return ps
}

var (
	sectionScopes = map[string]bool{"entity": true, "vdcm": true}
	directions    = map[string]bool{"": true, "in": true, "out": true, "both": true}
	views         = map[View]bool{ViewLine: true, ViewEvents: true, ViewState: true, ViewBar: true, ViewShare: true}
	draws         = map[string]bool{"": true, "points": true, "line": true, "bars": true}
	overlayDraws  = map[string]bool{"points": true, "line": true}
	colours       = map[string]bool{"red": true, "amber": true, "green": true}
)

func validPanelID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' && i > 0) {
			return false
		}
	}
	return true
}

// ParsePanels reads and validates a panel set against a catalogue.
func ParsePanels(b []byte, cat *Catalogue) (*PanelSet, error) {
	var f struct {
		Sections []Section  `yaml:"sections"`
		Panels   []Panel    `yaml:"panels"`
		Unlisted []Unlisted `yaml:"unlisted"`
	}
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, err
	}
	ps := &PanelSet{Sections: f.Sections, Panels: f.Panels, Unlisted: f.Unlisted,
		sec: map[string]*Section{}, pnl: map[string]*Panel{}, bySc: map[string][]*Panel{}}

	orders := map[int]string{}
	for i := range ps.Sections {
		s := &ps.Sections[i]
		switch {
		case !validPanelID(s.ID):
			return nil, fmt.Errorf("section id %q is not a slug", s.ID)
		case ps.sec[s.ID] != nil:
			return nil, fmt.Errorf("section %s: duplicate id", s.ID)
		case strings.TrimSpace(s.Title) == "":
			return nil, fmt.Errorf("section %s: no title", s.ID)
		case !validPanelID(s.Protocol):
			return nil, fmt.Errorf("section %s: protocol %q is not a slug", s.ID, s.Protocol)
		case !sectionScopes[s.Scope]:
			return nil, fmt.Errorf("section %s: scope must be entity or vdcm", s.ID)
		case !directions[s.Direction]:
			return nil, fmt.Errorf("section %s: direction must be in, out or both", s.ID)
		case s.Scope == "entity" && s.Direction == "":
			return nil, fmt.Errorf("section %s: a block section needs a direction", s.ID)
		case s.Scope == "vdcm" && (s.Direction != "" || len(s.Kinds) > 0):
			return nil, fmt.Errorf("section %s: a vDCM section has neither direction nor kinds", s.ID)
		case s.Scope == "entity" && len(s.Kinds) == 0:
			return nil, fmt.Errorf("section %s: a block section needs kinds", s.ID)
		case s.Order <= 0:
			return nil, fmt.Errorf("section %s: order must be positive", s.ID)
		case s.Scope == "vdcm" && len(s.Requires) > 0:
			return nil, fmt.Errorf("section %s: a vDCM section has no transport requirement", s.ID)
		}
		for _, t := range s.Requires {
			if !transportTags[t] {
				return nil, fmt.Errorf("section %s: unknown transport %q in requires", s.ID, t)
			}
		}
		if other, dup := orders[s.Order]; dup {
			return nil, fmt.Errorf("section %s: order %d is also used by %s (the order must be total)", s.ID, s.Order, other)
		}
		orders[s.Order] = s.ID
		for _, k := range s.Kinds {
			if !entityKinds[k] {
				return nil, fmt.Errorf("section %s: unknown block kind %q", s.ID, k)
			}
		}
		ps.sec[s.ID] = s
	}
	sort.SliceStable(ps.Sections, func(a, b int) bool { return ps.Sections[a].Order < ps.Sections[b].Order })
	for i := range ps.Sections { // sorting moved the structs the map points to
		ps.sec[ps.Sections[i].ID] = &ps.Sections[i]
	}

	porder := map[string]map[int]string{}
	for i := range ps.Panels {
		p := &ps.Panels[i]
		if err := p.validate(ps, cat); err != nil {
			return nil, fmt.Errorf("panel %s: %w", p.ID, err)
		}
		if ps.pnl[p.ID] != nil {
			return nil, fmt.Errorf("panel %s: duplicate id", p.ID)
		}
		if porder[p.Section] == nil {
			porder[p.Section] = map[int]string{}
		}
		if other, dup := porder[p.Section][p.Order]; dup {
			return nil, fmt.Errorf("panel %s: order %d in section %s is also used by %s (the order must be total)", p.ID, p.Order, p.Section, other)
		}
		porder[p.Section][p.Order] = p.ID
		ps.pnl[p.ID] = p
	}
	// Share panels: they point at an events panel of the same section that draws their metric.
	for i := range ps.Panels {
		p := &ps.Panels[i]
		if p.View != ViewShare {
			continue
		}
		parent := ps.pnl[p.Of]
		switch {
		case parent == nil:
			return nil, fmt.Errorf("panel %s: of %q is not a panel", p.ID, p.Of)
		case parent.View != ViewEvents || parent.Section != p.Section:
			return nil, fmt.Errorf("panel %s: of %s must be an events panel of the same section", p.ID, p.Of)
		case !slices.Contains(parent.Parts, p.Parts[0]):
			return nil, fmt.Errorf("panel %s: %s is not drawn in %s", p.ID, p.Parts[0], p.Of)
		}
	}
	sort.SliceStable(ps.Panels, func(a, b int) bool {
		pa, pb := ps.Panels[a], ps.Panels[b]
		if sa, sb := ps.sec[pa.Section].Order, ps.sec[pb.Section].Order; sa != sb {
			return sa < sb
		}
		return pa.Order < pb.Order
	})
	for i := range ps.Panels { // again: sorting moved the structs
		p := &ps.Panels[i]
		ps.pnl[p.ID] = p
	}
	for i := range ps.Panels {
		p := &ps.Panels[i]
		ps.bySc[p.Section] = append(ps.bySc[p.Section], p)
		if p.View == ViewShare {
			parent := ps.pnl[p.Of]
			parent.Shares = append(parent.Shares, p.ID)
		}
	}

	listed := map[string]bool{}
	for _, p := range ps.Panels {
		for _, k := range p.Parts {
			listed[k] = true
		}
	}
	for _, u := range ps.Unlisted {
		if _, ok := cat.Lookup(u.Metric); !ok {
			return nil, fmt.Errorf("unlisted %s: not a catalogue metric", u.Metric)
		}
		if strings.TrimSpace(u.Reason) == "" {
			return nil, fmt.Errorf("unlisted %s: say why", u.Metric)
		}
		if listed[u.Metric] {
			return nil, fmt.Errorf("unlisted %s is drawn in a panel", u.Metric)
		}
		listed[u.Metric] = true
	}
	for _, m := range cat.Metrics() {
		if !listed[m.Key] {
			return nil, fmt.Errorf("catalogue metric %s is in no panel and not listed as unlisted", m.Key)
		}
	}
	return ps, nil
}

// checkOverlays validates the overlay declarations of a panel and returns them by part.
func (p *Panel) checkOverlays() (map[string]Overlay, error) {
	out := map[string]Overlay{}
	if len(p.Overlays) > 0 && p.View != ViewLine {
		return nil, fmt.Errorf("overlays belong to line panels")
	}
	for i, o := range p.Overlays {
		switch {
		case !slices.Contains(p.Parts, o.Part):
			return nil, fmt.Errorf("overlay %d: %q is not a part of the panel", i, o.Part)
		case out[o.Part].Part != "":
			return nil, fmt.Errorf("overlay %d: part %s twice", i, o.Part)
		case !overlayDraws[o.Draw]:
			return nil, fmt.Errorf("overlay %s: draw must be line or points", o.Part)
		case o.Axis != "right":
			return nil, fmt.Errorf("overlay %s: axis must be right", o.Part)
		case strings.TrimSpace(o.AxisLabel) == "":
			return nil, fmt.Errorf("overlay %s: the second axis needs a label", o.Part)
		case o.Unit == "" || o.Unit == p.Unit:
			return nil, fmt.Errorf("overlay %s: an overlay has a unit other than the panel's (%q), otherwise it is an ordinary part", o.Part, p.Unit)
		}
		for _, other := range out {
			if other.Unit != o.Unit || other.AxisLabel != o.AxisLabel {
				return nil, fmt.Errorf("overlay %s: the overlays of a panel share one right-hand axis: same unit and label as %s", o.Part, other.Part)
			}
		}
		out[o.Part] = o
	}
	return out, nil
}

// checkStack validates the stack and reference declarations of a panel.
func (p *Panel) checkStack(overlay map[string]Overlay) error {
	if (len(p.Stack) > 0 || len(p.Reference) > 0) && p.View != ViewLine {
		return fmt.Errorf("stack and reference belong to line panels")
	}
	if len(p.Stack) > 0 && p.Draw == "points" {
		return fmt.Errorf("a stacked panel is drawn as areas, not as points")
	}
	seen := map[string]string{}
	for what, list := range map[string][]string{"stack": p.Stack, "reference": p.Reference} {
		for _, k := range list {
			switch {
			case !slices.Contains(p.Parts, k):
				return fmt.Errorf("%s: %q is not a part of the panel", what, k)
			case overlay[k].Part != "":
				return fmt.Errorf("%s: %s is an overlay on its own axis", what, k)
			case seen[k] != "":
				return fmt.Errorf("%s: %s is already in %s (a part is stacked, a reference or neither, and listed once)", what, k, seen[k])
			}
			seen[k] = what
		}
	}
	if len(p.Reference) >= len(p.Parts) {
		return fmt.Errorf("every part is a reference: a chart needs a line to read against it")
	}
	return nil
}

func (p *Panel) validate(ps *PanelSet, cat *Catalogue) error {
	if !validPanelID(p.ID) {
		return fmt.Errorf("id %q is not a slug", p.ID)
	}
	sec := ps.sec[p.Section]
	switch {
	case sec == nil:
		return fmt.Errorf("unknown section %q", p.Section)
	case strings.TrimSpace(p.Title) == "":
		return fmt.Errorf("no title")
	case !views[p.View]:
		return fmt.Errorf("unknown view %q", p.View)
	case p.Tier != TierKey && p.Tier != TierMore:
		return fmt.Errorf("tier must be key or more")
	case p.Order <= 0:
		return fmt.Errorf("order must be positive")
	case !draws[p.Draw]:
		return fmt.Errorf("unknown draw %q", p.Draw)
	case p.Draw != "" && p.View != ViewLine:
		return fmt.Errorf("draw applies to line panels")
	case len(p.Parts) == 0:
		return fmt.Errorf("no parts")
	case p.Min != nil && (math.IsNaN(*p.Min) || math.IsInf(*p.Min, 0)):
		return fmt.Errorf("min is not a number")
	case p.Max != nil && (math.IsNaN(*p.Max) || math.IsInf(*p.Max, 0)):
		return fmt.Errorf("max is not a number")
	case p.Max != nil && p.View == ViewShare:
		return fmt.Errorf("a share panel has no axis: no max")
	case p.Max != nil && p.Min != nil && *p.Max <= *p.Min:
		return fmt.Errorf("max must be above min")
	case len(p.Thresholds) > 0 && p.View != ViewLine:
		return fmt.Errorf("thresholds belong to line panels")
	case p.AxisLabel != "" && p.View == ViewShare:
		return fmt.Errorf("a share panel has no axis: no axisLabel")
	case len(p.Description) > 600:
		return fmt.Errorf("description is longer than 600 characters")
	case p.View != ViewShare && (p.Of != "" || len(p.By) > 0):
		return fmt.Errorf("of and by belong to share panels")
	case p.View == ViewShare && (p.Of == "" || len(p.Parts) != 1 || len(p.By) == 0):
		return fmt.Errorf("a share panel names one part, the events panel it totals (of) and how slices are named (by)")
	}
	for i, t := range p.Thresholds {
		switch {
		case math.IsNaN(t.Value) || math.IsInf(t.Value, 0):
			return fmt.Errorf("threshold %d: value is not a number", i)
		case !colours[t.Colour]:
			return fmt.Errorf("threshold %d: colour must be red, amber or green", i)
		}
	}
	overlay, err := p.checkOverlays()
	if err != nil {
		return err
	}
	if err := p.checkStack(overlay); err != nil {
		return err
	}
	seen := map[string]bool{}
	var units []string
	for _, k := range p.Parts {
		if seen[k] {
			return fmt.Errorf("part %s twice", k)
		}
		seen[k] = true
		m, ok := cat.Lookup(k)
		if !ok {
			return fmt.Errorf("part %s is not a catalogue metric", k)
		}
		if sec.Scope != m.Scope() {
			return fmt.Errorf("part %s has scope %s, the section %s is %s", k, m.Scope(), sec.ID, sec.Scope)
		}
		if sec.Scope == "entity" {
			for _, kind := range sec.Kinds {
				if !m.AppliesTo(kind) {
					return fmt.Errorf("part %s does not apply to %s, a block kind of section %s", k, kind, sec.ID)
				}
			}
		}
		switch p.View {
		case ViewEvents, ViewShare:
			if !m.Events() {
				return fmt.Errorf("part %s is not an events metric: an events panel draws only events", k)
			}
		default:
			if m.Events() {
				return fmt.Errorf("part %s is an events metric: draw it in an events panel", k)
			}
		}
		if (p.View == ViewState || p.View == ViewBar) && m.Kind != KindGauge {
			return fmt.Errorf("part %s is not a gauge: a %s panel draws gauges", k, p.View)
		}
		if ov, ok := overlay[k]; ok {
			// The documented exception to "a chart never mixes units": a declared overlay has its own axis and unit.
			if m.Unit != ov.Unit {
				return fmt.Errorf("overlay %s says unit %q, the catalogue has %q", k, ov.Unit, m.Unit)
			}
			continue
		}
		units = append(units, m.Unit)
	}
	if len(units) == 0 {
		return fmt.Errorf("every part is an overlay: a chart needs a part on the main axis")
	}
	switch p.View {
	case ViewEvents:
		if strings.TrimSpace(p.Unit) == "" || strings.HasSuffix(p.Unit, "/s") {
			return fmt.Errorf("an events panel names what it counts, not a rate: unit %q", p.Unit)
		}
		same := true
		for _, u := range units {
			same = same && u == units[0]
		}
		if same && p.Unit != units[0] {
			return fmt.Errorf("every part counts %q: the panel unit must say so, not %q", units[0], p.Unit)
		}
	case ViewShare:
		// A donut has no axis: it takes the unit of its part.
		if p.Unit != units[0] {
			return fmt.Errorf("a share panel has the unit of its part (%q)", units[0])
		}
	default:
		for _, u := range units {
			if u != p.Unit {
				return fmt.Errorf("a chart never mixes units: the panel is %q, a part is %q", p.Unit, u)
			}
		}
	}
	return nil
}
