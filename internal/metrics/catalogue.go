// Package metrics is the metrics query service (docs/TASKS.md M3-02,
// docs/API_SPEC.md §3.8, §8.1). The UI names a subject (service, entity or
// vDCM) and catalogue keys; the package resolves the subject to label
// matchers through the inventory, builds the expression itself and runs it
// against the time-series store. A client never supplies an expression, a
// family name or a label name, and every label value that reaches an
// expression is escaped.
package metrics

import (
	_ "embed"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed metrics.yaml
var catalogueYAML []byte

// Kind of a metric as served.
type Kind string

const (
	KindGauge   Kind = "gauge"
	KindCounter Kind = "counter" // served as a per-second rate (or as events per step, see Mode); raw=true serves the counter
	KindRatio   Kind = "ratio"   // rate(family) / rate(denominator)
)

// Mode says how a counter is served.
type Mode string

const (
	// ModeRate (the default) serves rate(counter), a smooth per-second line: for flows such as bytes or packets.
	ModeRate Mode = ""
	// ModeEvents serves the number of events per step: the cumulative counter minus its previous value, with
	// resets handled (events.go). For counters of discrete occurrences, where "3 errors at 12:04" is the fact
	// and "0.2 errors/s" is not.
	ModeEvents Mode = "events"
)

// Join says how a series is tied to an entity.
type Join string

const (
	JoinTS        Join = "ts"
	JoinTSService Join = "ts_service"
	JoinUsertag   Join = "usertag"
	JoinGroup     Join = "group"
	JoinVDCM      Join = "vdcm"
)

// Metric is one row of the catalogue.
type Metric struct {
	Key         string // full key, "<group>.<key>"
	Group       string
	Title       string
	Unit        string
	Kind        Kind
	Mode        Mode // counters only
	Family      string
	Fallback    string // events only: a coarser family used where Family has no series (per TS instead of per PID)
	Denominator string
	Kinds       []string // entity kinds the metric applies to; empty for vDCM-level metrics
	Join        Join
	Labels      []string
	Match       map[string]string
	// MatchNot are fixed label exclusions (`label!="value"`), e.g. {mode: idle} for "all CPU time that is not idle".
	// For a ratio they narrow the numerator only: the denominator keeps every series (so busy / all).
	MatchNot map[string]string
	Agg      string // gauge reduction inside a step: avg (default), max, min
	// Scale multiplies the served value (rates and gauges only; 0 or 1 = as the device exports it). It turns a
	// device value into the unit the catalogue names, as the Grafana panels do: de-jitter statistics / 1000 (0.001),
	// a per-second rate into per minute (60), bytes into bits (8), milliseconds into seconds (0.001).
	Scale  float64
	Source string // svc or host: the scrape interval decides the windows
	// Custom marks a metric an administrator defined (custom.go); the built-in catalogue has none.
	Custom bool
}

// Scope is "vdcm" for host and application metrics, else "entity".
func (m *Metric) Scope() string {
	if m.Join == JoinVDCM {
		return "vdcm"
	}
	return "entity"
}

// Factor is the multiplier applied to the served value: Scale, or 1 when none is set.
func (m *Metric) Factor() float64 {
	if m.Scale == 0 {
		return 1
	}
	return m.Scale
}

// Events reports whether the metric is served as events per step.
func (m *Metric) Events() bool { return m.Kind == KindCounter && m.Mode == ModeEvents }

// AppliesTo reports whether the metric can be asked of an entity of this kind.
func (m *Metric) AppliesTo(kind string) bool {
	for _, k := range m.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// Group is a catalogue group in file order.
type Group struct {
	Key     string
	Title   string
	Metrics []*Metric
}

// Catalogue is the parsed metrics.yaml.
type Catalogue struct {
	Groups []*Group
	byKey  map[string]*Metric
}

// Lookup finds a metric by full key.
func (c *Catalogue) Lookup(key string) (*Metric, bool) {
	m, ok := c.byKey[key]
	return m, ok
}

// Metrics returns all metrics in file order.
func (c *Catalogue) Metrics() []*Metric {
	var out []*Metric
	for _, g := range c.Groups {
		out = append(out, g.Metrics...)
	}
	return out
}

type fileRow struct {
	Key         string            `yaml:"key"`
	Title       string            `yaml:"title"`
	Family      string            `yaml:"family"`
	Denominator string            `yaml:"denominator"`
	Fallback    string            `yaml:"fallback"`
	Mode        string            `yaml:"mode"`
	Kind        string            `yaml:"kind"`
	Unit        string            `yaml:"unit"`
	Agg         string            `yaml:"agg"`
	Scale       float64           `yaml:"scale"`
	Kinds       []string          `yaml:"kinds"`
	Join        string            `yaml:"join"`
	Source      string            `yaml:"source"`
	Labels      []string          `yaml:"labels"`
	Match       map[string]string `yaml:"match"`
	MatchNot    map[string]string `yaml:"match_not"`
}

type fileGroup struct {
	Key     string    `yaml:"key"`
	Title   string    `yaml:"title"`
	Kinds   []string  `yaml:"kinds"`
	Join    string    `yaml:"join"`
	Source  string    `yaml:"source"`
	Labels  []string  `yaml:"labels"`
	Metrics []fileRow `yaml:"metrics"`
}

var entityKinds = map[string]bool{
	"source": true, "input_service": true, "processing_service": true, "profile": true, "output_service": true,
	"output_ts": true, "output_ltts": true, "packager": true, "packager_format": true, "decode_output": true,
}

// Default is the built-in catalogue (the embedded metrics.yaml).
func Default() *Catalogue {
	c, err := Parse(catalogueYAML)
	if err != nil {
		panic("metrics.yaml: " + err.Error()) // checked by the tests
	}
	return c
}

// Parse reads a catalogue and validates it.
func Parse(b []byte) (*Catalogue, error) {
	var f struct {
		Groups []fileGroup `yaml:"groups"`
	}
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	c := &Catalogue{byKey: map[string]*Metric{}}
	for _, fg := range f.Groups {
		if !validIdent(fg.Key) {
			return nil, fmt.Errorf("group key %q is not an identifier", fg.Key)
		}
		g := &Group{Key: fg.Key, Title: fg.Title}
		for _, r := range fg.Metrics {
			m := &Metric{
				Group: fg.Key, Title: r.Title, Unit: r.Unit, Family: r.Family, Denominator: r.Denominator,
				Kind: Kind(r.Kind), Mode: Mode(r.Mode), Fallback: r.Fallback, Agg: r.Agg, Scale: r.Scale, Match: r.Match, MatchNot: r.MatchNot,
				Kinds: pick(r.Kinds, fg.Kinds), Labels: pick(r.Labels, fg.Labels),
				Join: Join(first(r.Join, fg.Join)), Source: first(r.Source, fg.Source),
			}
			if !validIdent(r.Key) {
				return nil, fmt.Errorf("%s: metric key %q is not an identifier", fg.Key, r.Key)
			}
			m.Key = fg.Key + "." + r.Key
			if err := m.validate(); err != nil {
				return nil, fmt.Errorf("%s: %w", m.Key, err)
			}
			if _, dup := c.byKey[m.Key]; dup {
				return nil, fmt.Errorf("%s: duplicate key", m.Key)
			}
			c.byKey[m.Key] = m
			g.Metrics = append(g.Metrics, m)
		}
		c.Groups = append(c.Groups, g)
	}
	return c, nil
}

func (m *Metric) validate() error {
	switch m.Kind {
	case KindGauge, KindCounter:
	case KindRatio:
		if !validFamily(m.Denominator) {
			return fmt.Errorf("a ratio needs a denominator family")
		}
	default:
		return fmt.Errorf("unknown kind %q", m.Kind)
	}
	if !validFamily(m.Family) {
		return fmt.Errorf("bad family %q", m.Family)
	}
	switch m.Mode {
	case ModeRate:
	case ModeEvents:
		if m.Kind != KindCounter {
			return fmt.Errorf("mode events needs kind counter")
		}
	default:
		return fmt.Errorf("unknown mode %q", m.Mode)
	}
	if m.Fallback != "" {
		if m.Mode != ModeEvents || !validFamily(m.Fallback) {
			return fmt.Errorf("fallback %q needs mode events and a family name", m.Fallback)
		}
		if !slices.Contains(m.Labels, labelPID) {
			return fmt.Errorf("a fallback family stands in for the per-%s one: the metric must return the label %s", labelPID, labelPID)
		}
	}
	switch m.Agg {
	case "", "avg", "max", "min":
	default:
		return fmt.Errorf("unknown agg %q", m.Agg)
	}
	if m.Scale != 0 {
		if math.IsNaN(m.Scale) || math.IsInf(m.Scale, 0) || m.Scale < 0 {
			return fmt.Errorf("scale must be a positive number")
		}
		if m.Events() {
			return fmt.Errorf("scale applies to gauges, rates and ratios, not to events (events are counted in whole units)")
		}
		if m.Kind == KindRatio && m.Unit == "ratio" {
			return fmt.Errorf("a ratio in the unit ratio has no scale: name the unit it is scaled to (%% for x 100)")
		}
		if m.Unit == "" {
			return fmt.Errorf("a scaled metric names the unit it is scaled to")
		}
	}
	switch {
	case m.Events() && (m.Unit == "" || strings.HasSuffix(m.Unit, "/s")):
		return fmt.Errorf("an events metric names what it counts, not a rate: unit %q", m.Unit)
	case m.Kind == KindCounter && !m.Events() && m.Unit == "":
		return fmt.Errorf("a rate needs a unit")
	}
	switch m.Source {
	case "svc", "host":
	default:
		return fmt.Errorf("source must be svc or host")
	}
	switch m.Join {
	case JoinTS, JoinTSService, JoinUsertag, JoinGroup:
		if len(m.Kinds) == 0 {
			return fmt.Errorf("an entity metric needs kinds")
		}
		for _, k := range m.Kinds {
			if !entityKinds[k] {
				return fmt.Errorf("unknown entity kind %q", k)
			}
		}
	case JoinVDCM:
		if len(m.Kinds) > 0 {
			return fmt.Errorf("a vDCM metric has no entity kinds")
		}
	default:
		return fmt.Errorf("unknown join %q", m.Join)
	}
	for _, l := range m.Labels {
		if !validIdent(l) {
			return fmt.Errorf("bad label %q", l)
		}
	}
	for k := range m.Match {
		if !validIdent(k) {
			return fmt.Errorf("bad match label %q", k)
		}
	}
	for k := range m.MatchNot {
		if !validIdent(k) {
			return fmt.Errorf("bad match_not label %q", k)
		}
		if _, both := m.Match[k]; both {
			return fmt.Errorf("label %q is both in match and in match_not", k)
		}
	}
	return nil
}

func pick[T any](own, def []T) []T {
	if len(own) > 0 {
		return own
	}
	return def
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func validIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func validFamily(s string) bool { return validIdent(s) && !strings.HasPrefix(s, "__") }

// Keys returns all metric keys, sorted (for messages and tests).
func (c *Catalogue) Keys() []string {
	out := make([]string, 0, len(c.byKey))
	for k := range c.byKey {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
