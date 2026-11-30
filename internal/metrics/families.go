package metrics

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"vdcm-monitor/internal/metrics/familygen"
)

//go:generate go run ../../tools/metric-inventory

// families.yaml is the family inventory: every family the Grafana dashboards chart, with the type, labels and
// retention the captures and the scrape reducer give it (generated, see familygen). It is not a second catalogue: it
// serves nothing by itself. The admin page offers its families when a custom metric is defined (custom.go), and a
// custom metric is checked against it: the family exists, its type is known, the labels belong to it.

//go:embed families.yaml
var familiesYAML []byte

// Family is a row of the inventory.
type Family = familygen.Family

// FamilySet is the parsed inventory.
type FamilySet struct {
	List []Family
	by   map[string]int
}

// Lookup finds a family by name.
func (fs *FamilySet) Lookup(name string) (*Family, bool) {
	i, ok := fs.by[name]
	if !ok {
		return nil, false
	}
	return &fs.List[i], true
}

var (
	familiesOnce sync.Once
	families     *FamilySet
)

// Families is the embedded inventory.
func Families() *FamilySet {
	familiesOnce.Do(func() {
		fs, err := ParseFamilies(familiesYAML)
		if err != nil {
			panic("families.yaml: " + err.Error()) // checked by the tests
		}
		families = fs
	})
	return families
}

var familyTypes = map[string]bool{"gauge": true, "counter": true, "summary": true, "histogram": true, "untyped": true, "unknown": true}

// ParseFamilies reads and checks an inventory.
func ParseFamilies(b []byte) (*FamilySet, error) {
	var f struct {
		Families []Family `yaml:"families"`
	}
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, err
	}
	fs := &FamilySet{List: f.Families, by: map[string]int{}}
	for i, x := range fs.List {
		switch {
		case !validFamily(x.Name):
			return nil, fmt.Errorf("family %q is not a name", x.Name)
		case !familyTypes[x.Type]:
			return nil, fmt.Errorf("%s: unknown type %q", x.Name, x.Type)
		case x.Retention != familygen.Stored && x.Retention != familygen.Dropped:
			return nil, fmt.Errorf("%s: retention must be stored or dropped", x.Name)
		case x.Retention == familygen.Dropped && x.Reason == "":
			return nil, fmt.Errorf("%s: a dropped family says why", x.Name)
		case (x.Type == "gauge" || x.Type == "counter") && len(x.Sources) == 0:
			return nil, fmt.Errorf("%s: a typed family comes from a capture and has a source", x.Name)
		case x.Type != "gauge" && x.Type != "counter" && x.Unavailable == "":
			return nil, fmt.Errorf("%s: a family of type %s says why it is not available", x.Name, x.Type)
		}
		if _, dup := fs.by[x.Name]; dup {
			return nil, fmt.Errorf("%s: twice", x.Name)
		}
		fs.by[x.Name] = i
		for _, s := range x.Sources {
			if s != "svc" && s != "host" {
				return nil, fmt.Errorf("%s: unknown source %q", x.Name, s)
			}
		}
		for _, l := range x.Labels {
			if !validIdent(l) {
				return nil, fmt.Errorf("%s: bad label %q", x.Name, l)
			}
		}
		if x.Join != "" && !slices.Contains([]string{"ts", "ts_service", "usertag", "group", "vdcm"}, x.Join) {
			return nil, fmt.Errorf("%s: unknown join %q", x.Name, x.Join)
		}
	}
	return fs, nil
}

// ---- scopes ----------------------------------------------------------------------------------------------------------

// scopeDef is where a custom metric is asked: a device, or one kind of block of a service. The join says which labels
// tie a series to the block.
type scopeDef struct {
	ID    string
	Title string
	Kinds []string
	Join  Join
	// Direction is the direction of the section a "Custom" chart of this scope sits in.
	Direction string
}

var scopeDefs = []scopeDef{
	{"device", "Device", nil, JoinVDCM, ""},
	{"input_ts", "Input TS", []string{"source"}, JoinTS, "in"},
	{"output_ts", "Output TS", []string{"output_ts", "output_ltts"}, JoinTS, "out"},
	{"input_service", "Input service", []string{"input_service"}, JoinTSService, "in"},
	{"output_service", "Output service", []string{"output_service"}, JoinTSService, "out"},
	{"processing_service", "Processing service", []string{"processing_service"}, JoinUsertag, "both"},
	{"packager", "Packager", []string{"packager"}, JoinGroup, "out"},
}

func scopeByID(id string) (scopeDef, bool) {
	for _, s := range scopeDefs {
		if s.ID == id {
			return s, true
		}
	}
	return scopeDef{}, false
}

// joinOf is the way a family's series are tied to a block: from its labels (the inventory suggests it; a family
// whose labels are not known is a device-level one).
func joinOf(f *Family) Join {
	switch Join(f.Join) {
	case JoinTS, JoinTSService, JoinUsertag, JoinGroup:
		return Join(f.Join)
	}
	return JoinVDCM
}

// scopesOf lists the scopes a family allows: those whose join labels its series carry.
func scopesOf(f *Family) []scopeDef {
	var out []scopeDef
	for _, s := range scopeDefs {
		if s.Join == joinOf(f) {
			out = append(out, s)
		}
	}
	return out
}

// pickable returns the labels of a family a custom metric may return or match on: those that describe a series, not
// the ones that identify a device, a TS or a service.
func pickable(f *Family) []string {
	var out []string
	for _, l := range f.Labels {
		if !familygen.DeviceLabel(l) {
			out = append(out, l)
		}
	}
	return out
}

// grafanaUnits turns a Grafana unit into the unit text of the catalogue.
var grafanaUnits = map[string]string{
	"bps": "bit/s", "Bps": "bytes/s", "bits": "bits", "bytes": "bytes", "decbytes": "bytes", "kbytes": "kB", "mbytes": "MB",
	"Mbits": "Mbit", "percent": "%", "percentunit": "ratio", "s": "s", "ms": "ms", "µs": "µs", "ns": "ns", "pps": "packets/s",
	"hertz": "Hz", "celsius": "°C", "watt": "W", "volt": "V", "dB": "dB", "ppm": "ppm", "ops": "ops/s", "rps": "req/s",
	"binBps": "bytes/s", "binbps": "bit/s", "decbits": "bits", "m": "min", "h": "h", "d": "d", "rpm": "rpm", "dBm": "dBm",
}

// unitFor is the unit text the form offers for a family.
func unitFor(f *Family) string { return grafanaUnits[f.Unit] }

// ---- the inventory as the admin page sees it ------------------------------------------------------------------------

// FamilyEntry is a family as offered by the picker.
type FamilyEntry struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Sources    []string `json:"sources,omitempty"`
	Labels     []string `json:"labels,omitempty"` // those a metric may return or match on
	Unit       string   `json:"unit,omitempty"`   // the unit the form offers
	Draw       string   `json:"draw,omitempty"`   // counters: events or rate, as Grafana draws it
	Dashboards []string `json:"dashboards"`
	// Join is how its series are tied to a block (ts, ts_service, usertag, group or vdcm): a ratio's denominator has the
	// numerator's.
	Join string `json:"join"`
	// Stored says the monitor stores the family today; false for one the scrape reducer drops (it is stored as long as
	// a custom metric uses it).
	Stored bool `json:"stored"`
	// Scopes are the scope ids a metric of this family can have (empty for a family that is not selectable).
	Scopes []string `json:"scopes"`
	// Selectable is false for a family a metric cannot use; Reason says why. BuiltIn lists the built-in metrics that
	// already draw it: with no fixed label match among them the family is not selectable ("already built in").
	Selectable bool     `json:"selectable"`
	Reason     string   `json:"reason,omitempty"`
	BuiltIn    []string `json:"builtIn,omitempty"`
}

// builtInUse maps a family to the built-in metrics that read it and to whether one of them reads all of it (no fixed
// label match narrows it).
func builtInUse(cat *Catalogue) (users map[string][]*Metric, whole map[string]bool) {
	users, whole = map[string][]*Metric{}, map[string]bool{}
	for _, m := range cat.Metrics() {
		if m.Custom {
			continue
		}
		for _, f := range []string{m.Family, m.Denominator, m.Fallback} {
			if f == "" {
				continue
			}
			users[f] = append(users[f], m)
			if len(m.Match) == 0 {
				whole[f] = true
			}
		}
	}
	return users, whole
}

// Entries lists the inventory for the picker, judged against the built-in catalogue.
func (fs *FamilySet) Entries(builtin *Catalogue) []FamilyEntry {
	users, whole := builtInUse(builtin)
	out := make([]FamilyEntry, 0, len(fs.List))
	for i := range fs.List {
		f := &fs.List[i]
		e := FamilyEntry{Name: f.Name, Type: f.Type, Sources: f.Sources, Labels: pickable(f), Unit: unitFor(f), Draw: f.Draw,
			Dashboards: f.Dashboards, Join: string(joinOf(f)), Stored: f.Retention == familygen.Stored, Scopes: []string{}}
		for _, m := range users[f.Name] {
			e.BuiltIn = append(e.BuiltIn, m.Key)
		}
		switch {
		case f.Unavailable != "":
			e.Reason = f.Unavailable
		case whole[f.Name]:
			e.Reason = "already built in"
		default:
			e.Selectable = true
			for _, s := range scopesOf(f) {
				e.Scopes = append(e.Scopes, s.ID)
			}
		}
		out = append(out, e)
	}
	return out
}
