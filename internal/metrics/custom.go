package metrics

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Custom metrics (docs/API_SPEC.md §8.3): metrics an administrator adds to the Explorer on top of the built-in
// catalogue. A custom metric is an ordinary catalogue row (the same fields as a row of metrics.yaml) and an ordinary
// panel, built from the fields of CustomMetric below and validated by the same Metric.validate and Panel.validate
// as the built-in ones. Nobody types a query: expr.go builds every expression from the row, and always applies the
// device scope and the join to the block.
//
// The administrator's setting is one app_setting row, "metrics". The effective catalogue is the built-in one plus the
// rows of that setting that are valid, rebuilt and swapped in one step when the setting is saved (Custom.Apply); a
// stored row that no longer validates is skipped with a log line and never breaks a tab. With no row the catalogue is
// exactly the built-in one.

// Limits of the setting.
const (
	MaxCustomMetrics    = 50
	MaxCustomMatchers   = 5
	MaxCustomLabels     = 6
	MaxSeriesPerSubject = 200 // the most series one block of a service (or one device) may get from a custom metric
	MaxCustomIDLength   = 40
)

// CustomGroup is the catalogue group of the custom metrics; a key is "custom.<id>".
const CustomGroup = "custom"

// CustomSection is the value of CustomMetric.Section that puts the chart in the section "Custom" of its scope.
const CustomSection = "custom"

// CustomMetric is what an administrator defines. Fields not named here follow from the family.
type CustomMetric struct {
	// ID is the identifier part of the key (custom.<id>) and of the chart id. It never changes once saved.
	ID    string `json:"id"`
	Title string `json:"title"`
	// Family is a family of the inventory (families.yaml) that is available.
	Family string `json:"family"`
	// Source is svc or host. It may be left out when the family is exported by one endpoint only.
	Source string `json:"source,omitempty"`
	// Kind is gauge, counter or ratio; it follows the type of the family (a gauge family is a gauge).
	Kind string `json:"kind"`
	// Mode (counters) is rate (a per-second line) or events (the number that happened in each step).
	Mode string `json:"mode,omitempty"`
	// Denominator (ratio) is the counter family the rate of Family is divided by.
	Denominator string `json:"denominator,omitempty"`
	Unit        string `json:"unit"`
	// Scale multiplies the served value (gauges, rates, ratios); 0 or 1 serves it as the device exports it.
	Scale float64 `json:"scale,omitempty"`
	// Agg (gauges) reduces a step: avg (the default), max or min.
	Agg string `json:"agg,omitempty"`
	// Scope is device, input_ts, output_ts, input_service, output_service, processing_service or packager.
	Scope string `json:"scope"`
	// Match are fixed label matches (label = value); Labels are the series labels returned and told apart in the chart.
	Match  map[string]string `json:"match,omitempty"`
	Labels []string          `json:"labels,omitempty"`
	// Chart is line, events or state (a 0/1 or enumerated gauge as a state bar).
	Chart string `json:"chart"`
	// Section is the id of an Explorer section the chart joins, or "custom".
	Section string `json:"section"`
	// Tier is key (shown at once) or more (behind "More charts").
	Tier string `json:"tier"`
}

// CustomSetting is the stored value of the setting "metrics".
type CustomSetting struct {
	Version int            `json:"version"`
	Metrics []CustomMetric `json:"metrics"`
	// DefaultHidden are the ids of the charts (built-in or custom, and the overview charts "overview:<family>") that
	// are hidden for a user who has not chosen for himself. It is the starting point; a user's own choice wins. An id
	// that matches no chart is ignored.
	DefaultHidden []string `json:"defaultHidden"`
}

// MaxDefaultHidden bounds DefaultHidden; an id is at most 100 characters of letters, digits and : _ . -.
const MaxDefaultHidden = 500

var hiddenIDRE = regexp.MustCompile(`^[A-Za-z0-9:_.-]{1,100}$`)

// cleanHidden checks the list of default-hidden ids and returns it without duplicates.
func cleanHidden(ids []string) ([]string, *CustomError) {
	if len(ids) > MaxDefaultHidden {
		return nil, &CustomError{Index: -1, Field: "defaultHidden", Message: fmt.Sprintf("at most %d charts", MaxDefaultHidden)}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		if !hiddenIDRE.MatchString(id) {
			return nil, &CustomError{Index: -1, Field: "defaultHidden", Message: fmt.Sprintf("%q is not a chart id", id)}
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// CustomError is what is wrong with one row.
type CustomError struct {
	Index   int    `json:"index"`
	ID      string `json:"id,omitempty"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e CustomError) Error() string {
	return fmt.Sprintf("metrics[%d].%s: %s", e.Index, e.Field, e.Message)
}

// customIDRE is the identifier of a custom metric: lower case, so that the chart id (custom-<id>) is a slug and two ids
// never give the same one.
var customIDRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// PanelID is the id of the chart of a custom metric.
func customPanelID(id string) string { return "custom-" + strings.ReplaceAll(id, "_", "-") }

// customSectionID is the section "Custom" of a scope.
func customSectionID(scope string) string { return "custom-" + strings.ReplaceAll(scope, "_", "-") }

// customSections are the sections "Custom": one per scope, after the built-in sections.
func customSections() []Section {
	out := make([]Section, 0, len(scopeDefs))
	for i, sc := range scopeDefs {
		s := Section{ID: customSectionID(sc.ID), Title: "Custom · " + sc.Title, Protocol: "custom", Order: 900 + i}
		if sc.Join == JoinVDCM {
			s.Scope = "vdcm"
		} else {
			s.Scope, s.Direction, s.Kinds = "entity", sc.Direction, sc.Kinds
		}
		out = append(out, s)
	}
	return out
}

// customEnv is what a row is checked against: the inventory and the built-in catalogue and panels.
type customEnv struct {
	fams  *FamilySet
	base  *Catalogue
	panel *PanelSet // the built-in panels
	// sections are the built-in sections and the sections "Custom", for checking a chart's section.
	sections *PanelSet
	// whole are the families a built-in metric reads in full (no fixed label match): a custom metric cannot use them.
	whole map[string]bool
}

func newCustomEnv(base *Catalogue, panels *PanelSet, fams *FamilySet) customEnv {
	sp := &PanelSet{sec: map[string]*Section{}}
	sp.Sections = append(slices.Clone(panels.Sections), customSections()...)
	for i := range sp.Sections {
		sp.sec[sp.Sections[i].ID] = &sp.Sections[i]
	}
	_, whole := builtInUse(base)
	return customEnv{fams: fams, base: base, panel: panels, sections: sp, whole: whole}
}

func (c CustomMetric) fail(field, msg string) *CustomError {
	return &CustomError{ID: c.ID, Field: field, Message: msg}
}

var chartViews = map[string]View{"line": ViewLine, "events": ViewEvents, "state": ViewState}

// build checks a row and returns the catalogue row and the panel it makes. The Index of a returned error is left to
// the caller.
func (e customEnv) build(c CustomMetric, order int) (*Metric, *Panel, *CustomError) {
	if !customIDRE.MatchString(c.ID) || len(c.ID) > MaxCustomIDLength {
		return nil, nil, c.fail("id", fmt.Sprintf("an id is lower-case letters, digits and underscores, starting with a letter, at most %d characters", MaxCustomIDLength))
	}
	title := strings.TrimSpace(c.Title)
	if title == "" || utf8.RuneCountInString(title) > 80 {
		return nil, nil, c.fail("title", "give the metric a title of at most 80 characters")
	}
	fam, ok := e.fams.Lookup(c.Family)
	switch {
	case !ok:
		return nil, nil, c.fail("family", "this family is not in the inventory")
	case fam.Unavailable != "":
		return nil, nil, c.fail("family", "this family cannot be used: "+fam.Unavailable)
	case e.whole[c.Family]:
		return nil, nil, c.fail("family", "already built in")
	}
	m := &Metric{
		Key: CustomGroup + "." + c.ID, Group: CustomGroup, Title: title, Unit: strings.TrimSpace(c.Unit), Family: c.Family,
		Kind: Kind(c.Kind), Agg: c.Agg, Scale: c.Scale, Custom: true,
	}
	// Kind follows the type of the family.
	switch fam.Type {
	case "gauge":
		if m.Kind != KindGauge {
			return nil, nil, c.fail("kind", "a gauge family is shown as a gauge")
		}
	case "counter":
		if m.Kind != KindCounter && m.Kind != KindRatio {
			return nil, nil, c.fail("kind", "a counter family is shown as a counter (rate or events) or as a ratio")
		}
	}
	switch c.Mode {
	case "", "rate":
	case "events":
		m.Mode = ModeEvents
	default:
		return nil, nil, c.fail("mode", "mode is rate or events")
	}
	if m.Kind != KindCounter && c.Mode != "" {
		return nil, nil, c.fail("mode", "only a counter has a mode")
	}
	if m.Kind != KindGauge && c.Agg != "" {
		return nil, nil, c.fail("agg", "only a gauge is reduced by avg, max or min")
	}
	if utf8.RuneCountInString(m.Unit) > 24 {
		return nil, nil, c.fail("unit", "a unit is at most 24 characters")
	}

	// Source.
	switch {
	case c.Source != "" && !slices.Contains(fam.Sources, c.Source):
		return nil, nil, c.fail("source", "this family is exported by: "+strings.Join(fam.Sources, ", "))
	case c.Source != "":
		m.Source = c.Source
	case len(fam.Sources) == 1:
		m.Source = fam.Sources[0]
	default:
		return nil, nil, c.fail("source", "this family is exported by the application and the host endpoint: say which")
	}

	// Scope: one the family's labels allow.
	sc, ok := scopeByID(c.Scope)
	if !ok {
		return nil, nil, c.fail("scope", "unknown scope")
	}
	if !slices.ContainsFunc(scopesOf(fam), func(s scopeDef) bool { return s.ID == sc.ID }) {
		var names []string
		for _, s := range scopesOf(fam) {
			names = append(names, s.Title)
		}
		return nil, nil, c.fail("scope", "this family can be asked of: "+strings.Join(names, ", "))
	}
	m.Join, m.Kinds = sc.Join, sc.Kinds
	if sc.Join != JoinVDCM && m.Source != "svc" {
		return nil, nil, c.fail("scope", "only the application endpoint has series per TS and service: this family is device level")
	}

	// A ratio's denominator.
	if m.Kind == KindRatio {
		d, ok := e.fams.Lookup(c.Denominator)
		switch {
		case c.Denominator == "":
			return nil, nil, c.fail("denominator", "a ratio needs a denominator family")
		case !ok || d.Unavailable != "":
			return nil, nil, c.fail("denominator", "this family is not available")
		case d.Type != "counter":
			return nil, nil, c.fail("denominator", "the denominator must be a counter")
		case c.Denominator == c.Family:
			return nil, nil, c.fail("denominator", "the denominator is another family than the numerator")
		case joinOf(d) != sc.Join || !slices.Contains(d.Sources, m.Source):
			return nil, nil, c.fail("denominator", "the denominator must be exported by the same endpoint with the same labels (TS, service)")
		}
		m.Denominator = c.Denominator
	} else if c.Denominator != "" {
		return nil, nil, c.fail("denominator", "only a ratio has a denominator")
	}

	// Fixed matches and returned labels belong to the family.
	allowed := pickable(fam)
	if len(c.Match) > MaxCustomMatchers {
		return nil, nil, c.fail("match", fmt.Sprintf("at most %d fixed label matches", MaxCustomMatchers))
	}
	if len(c.Match) > 0 {
		m.Match = map[string]string{}
	}
	for k, v := range c.Match {
		switch {
		case !slices.Contains(allowed, k):
			return nil, nil, c.fail("match", fmt.Sprintf("%q is not a label of this family", k))
		case v == "" || utf8.RuneCountInString(v) > 200:
			return nil, nil, c.fail("match", fmt.Sprintf("the value of %q is 1 to 200 characters", k))
		}
		m.Match[k] = v
	}
	if len(c.Labels) > MaxCustomLabels {
		return nil, nil, c.fail("labels", fmt.Sprintf("at most %d returned labels", MaxCustomLabels))
	}
	for _, l := range c.Labels {
		switch {
		case !slices.Contains(allowed, l):
			return nil, nil, c.fail("labels", fmt.Sprintf("%q is not a label of this family", l))
		case slices.Contains(m.Labels, l):
			return nil, nil, c.fail("labels", fmt.Sprintf("%q twice", l))
		case m.Kind == KindRatio && !slices.Contains(pickableOf(e.fams, c.Denominator), l):
			return nil, nil, c.fail("labels", fmt.Sprintf("%q is not a label of the denominator family", l))
		}
		m.Labels = append(m.Labels, l)
	}
	if err := m.validate(); err != nil {
		return nil, nil, c.fail(fieldOf(err), err.Error())
	}
	if dup := e.sameAsBuiltIn(m); dup != nil {
		return nil, nil, c.fail("family", "already built in as "+dup.Key+" ("+dup.Title+")")
	}

	// The chart.
	view, ok := chartViews[c.Chart]
	if !ok {
		return nil, nil, c.fail("chart", "chart is line, events or state")
	}
	section := c.Section
	if section == "" || section == CustomSection {
		section = customSectionID(sc.ID)
	}
	p := &Panel{ID: customPanelID(c.ID), Section: section, Title: title, Parts: []string{m.Key}, View: view, Unit: m.Unit,
		Tier: c.Tier, Order: 1000 + order, Custom: true}
	if p.Tier == "" {
		p.Tier = TierMore
	}
	if view == ViewEvents && !m.Events() || view != ViewEvents && m.Events() {
		return nil, nil, c.fail("chart", "an events metric is drawn as events, any other metric as a line or a state bar")
	}
	if s, ok := e.sections.sec[section]; !ok {
		return nil, nil, c.fail("section", "no such section")
	} else if strings.HasPrefix(s.ID, "custom-") && s.ID != customSectionID(sc.ID) {
		return nil, nil, c.fail("section", "this section is for another scope")
	}
	// Panel.validate looks the metric up in the catalogue: a throwaway one that holds only it.
	one := &Catalogue{byKey: map[string]*Metric{m.Key: m}}
	if err := p.validate(e.sections, one); err != nil {
		return nil, nil, c.fail("section", err.Error())
	}
	return m, p, nil
}

func pickableOf(fs *FamilySet, name string) []string {
	if f, ok := fs.Lookup(name); ok {
		return pickable(f)
	}
	return nil
}

// fieldOf names the form field a Metric.validate message is about.
func fieldOf(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "scale"):
		return "scale"
	case strings.Contains(s, "unit"):
		return "unit"
	case strings.Contains(s, "agg"):
		return "agg"
	case strings.Contains(s, "denominator"):
		return "denominator"
	}
	return "kind"
}

// sameAsBuiltIn finds a built-in metric that reads the same series the same way: another custom metric of it would
// only repeat a chart.
func (e customEnv) sameAsBuiltIn(m *Metric) *Metric {
	for _, b := range e.base.Metrics() {
		if b.Family == m.Family && b.Kind == m.Kind && b.Mode == m.Mode && b.Denominator == m.Denominator && b.Join == m.Join &&
			slices.Equal(b.Kinds, m.Kinds) && mapsEqual(b.Match, m.Match) && mapsEqual(b.MatchNot, m.MatchNot) {
			return b
		}
	}
	return nil
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// Validate checks every row of a setting that is about to be saved and returns what is wrong with them, row by row.
func (e customEnv) validate(s CustomSetting) []CustomError {
	var errs []CustomError
	if s.Version != 0 && s.Version != 1 {
		errs = append(errs, CustomError{Index: -1, Field: "version", Message: "unknown version"})
	}
	if _, err := cleanHidden(s.DefaultHidden); err != nil {
		errs = append(errs, *err)
	}
	if len(s.Metrics) > MaxCustomMetrics {
		errs = append(errs, CustomError{Index: -1, Field: "metrics", Message: fmt.Sprintf("at most %d custom metrics", MaxCustomMetrics)})
		return errs
	}
	seen := map[string]bool{}
	for i, c := range s.Metrics {
		if seen[c.ID] {
			errs = append(errs, CustomError{Index: i, ID: c.ID, Field: "id", Message: "this id is used twice"})
			continue
		}
		seen[c.ID] = true
		if _, _, err := e.build(c, i); err != nil {
			err.Index = i
			errs = append(errs, *err)
		}
	}
	return errs
}

// ---- the effective catalogue --------------------------------------------------------------------------------------

type customCompiled struct {
	cat      *Catalogue
	panels   *PanelSet
	families map[string]bool // every family a custom metric reads
	metrics  []*Metric
	hidden   []string // the default-hidden chart ids
}

// Custom holds the effective catalogue and panel set: the built-in ones plus the valid rows of the administrator's
// setting. It is swapped atomically; readers never see a half-built one. A nil *Custom is "no custom metrics".
type Custom struct {
	env customEnv
	log *slog.Logger
	cur atomic.Pointer[customCompiled]
}

// NewCustom starts with no custom metrics: the effective catalogue is the base one.
func NewCustom(base *Catalogue, panels *PanelSet, fams *FamilySet, log *slog.Logger) *Custom {
	if log == nil {
		log = slog.Default()
	}
	c := &Custom{env: newCustomEnv(base, panels, fams), log: log}
	c.cur.Store(&customCompiled{cat: base, panels: panels, families: map[string]bool{}, hidden: []string{}})
	return c
}

// CustomRefresh is how often a process reads the setting again, so that a save on another process reaches it.
const CustomRefresh = 30 * time.Second

// NewDefaultCustom is NewCustom on the built-in catalogue, panels and inventory.
func NewDefaultCustom(log *slog.Logger) *Custom {
	return NewCustom(Default(), DefaultPanels(), Families(), log)
}

// Apply builds the effective catalogue from a setting and swaps it in. A row that does not validate is skipped and
// logged; the others are kept. It returns the rows it skipped.
func (c *Custom) Apply(s CustomSetting) (skipped []CustomError) {
	cat := &Catalogue{byKey: map[string]*Metric{}}
	cat.Groups = slices.Clone(c.env.base.Groups)
	for k, m := range c.env.base.byKey {
		cat.byKey[k] = m
	}
	group := &Group{Key: CustomGroup, Title: "Custom metrics"}
	var panels []Panel
	used := map[string]bool{}
	seen := map[string]bool{}
	var metrics []*Metric
	for i, row := range s.Metrics {
		if i >= MaxCustomMetrics {
			skipped = append(skipped, CustomError{Index: i, ID: row.ID, Field: "metrics", Message: "over the limit of custom metrics"})
			continue
		}
		if seen[row.ID] {
			skipped = append(skipped, CustomError{Index: i, ID: row.ID, Field: "id", Message: "this id is used twice"})
			continue
		}
		seen[row.ID] = true
		m, p, err := c.env.build(row, i)
		if err != nil {
			err.Index = i
			skipped = append(skipped, *err)
			continue
		}
		cat.byKey[m.Key] = m
		group.Metrics = append(group.Metrics, m)
		metrics = append(metrics, m)
		panels = append(panels, *p)
		for _, f := range []string{m.Family, m.Denominator} {
			if f != "" {
				used[f] = true
			}
		}
	}
	for _, e := range skipped {
		c.log.Warn("custom metric skipped", "id", e.ID, "field", e.Field, "reason", e.Message)
	}
	if len(group.Metrics) > 0 {
		cat.Groups = append(cat.Groups, group)
	}
	hidden, herr := cleanHidden(s.DefaultHidden)
	if herr != nil {
		c.log.Warn("default hidden charts ignored", "reason", herr.Message)
		hidden = []string{}
	}
	next := &customCompiled{cat: cat, panels: c.env.panel.withCustom(panels), families: used, metrics: metrics, hidden: hidden}
	c.cur.Store(next)
	return skipped
}

// Catalogue is the effective catalogue.
func (c *Custom) Catalogue() *Catalogue { return c.cur.Load().cat }

// Panels is the effective panel set.
func (c *Custom) Panels() *PanelSet { return c.cur.Load().panels }

// DefaultHidden returns the ids of the charts hidden by default for users who have not chosen for themselves.
func (c *Custom) DefaultHidden() []string {
	if c == nil {
		return []string{}
	}
	return c.cur.Load().hidden
}

// Metrics returns the custom metrics in force, in setting order.
func (c *Custom) Metrics() []*Metric { return c.cur.Load().metrics }

// UsesFamily reports whether a custom metric reads the family.
func (c *Custom) UsesFamily(name string) bool {
	if c == nil {
		return false
	}
	return c.cur.Load().families[name]
}

// Families lists the families the custom metrics read, sorted.
func (c *Custom) Families() []string {
	var out []string
	for f := range c.cur.Load().families {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// KeepFamily is the hook of the scrape reducer: a family that the reducer would drop is kept while a custom metric
// reads it.
func (c *Custom) KeepFamily(name string) bool { return c.UsesFamily(name) }

// withCustom returns the panel set with the sections "Custom" and the given custom panels added. The receiver is not
// changed.
func (p *PanelSet) withCustom(extra []Panel) *PanelSet {
	out := &PanelSet{Unlisted: p.Unlisted, sec: map[string]*Section{}, pnl: map[string]*Panel{}, bySc: map[string][]*Panel{}}
	out.Sections = append(slices.Clone(p.Sections), customSections()...)
	sort.SliceStable(out.Sections, func(a, b int) bool { return out.Sections[a].Order < out.Sections[b].Order })
	for i := range out.Sections {
		out.sec[out.Sections[i].ID] = &out.Sections[i]
	}
	out.Panels = append(slices.Clone(p.Panels), extra...)
	sort.SliceStable(out.Panels, func(a, b int) bool {
		pa, pb := out.Panels[a], out.Panels[b]
		if sa, sb := out.sec[pa.Section].Order, out.sec[pb.Section].Order; sa != sb {
			return sa < sb
		}
		return pa.Order < pb.Order
	})
	for i := range out.Panels {
		q := &out.Panels[i]
		q.Shares = slices.Clone(q.Shares)
		out.pnl[q.ID] = q
		out.bySc[q.Section] = append(out.bySc[q.Section], q)
	}
	return out
}

// eligibleSections lists, per scope, the built-in sections a chart of that scope can join.
func (e customEnv) eligibleSections() map[string][]SectionRef {
	out := map[string][]SectionRef{}
	for _, sc := range scopeDefs {
		out[sc.ID] = []SectionRef{}
		for _, s := range e.panel.Sections {
			switch {
			case sc.Join == JoinVDCM && s.Scope == "vdcm":
			case sc.Join != JoinVDCM && s.Scope == "entity" && len(s.Kinds) > 0 && subset(s.Kinds, sc.Kinds):
			default:
				continue
			}
			out[sc.ID] = append(out[sc.ID], SectionRef{ID: s.ID, Title: s.Title, Protocol: s.Protocol})
		}
	}
	return out
}

// SectionRef names a section for the form.
type SectionRef struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Protocol string `json:"protocol"`
}

func subset(a, b []string) bool {
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// SeriesLimitMessage is what the form says when a metric would return too many series for one block.
func SeriesLimitMessage(n int) string {
	return fmt.Sprintf("this metric would return %d series for one block; the limit is %d. Return fewer labels or fix a label to one value.", n, MaxSeriesPerSubject)
}
