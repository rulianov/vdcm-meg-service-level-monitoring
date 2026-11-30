package alarm

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// Operator overrides of the alarm policy (docs/ARCHITECTURE.md §8.2, docs/API_SPEC.md "Alarm policy overrides").
//
// An override changes how the monitor classifies one kind of alarm (by vDCM alarm ID, or by name) and
// the soak and flap parameters of that kind. It never changes whether the alarm is recorded: the alarm
// is stored, shown and audited like any other (hiding alarms is what masks are for, internal/mask).
// Only columns that are set override; the others keep the built-in classification and the class policy.

// OverrideBounds are the limits the API enforces on an override. They are also what the UI shows.
// The raise soak is capped well below the class policy's maximum (3600 s): an override that makes the
// monitor wait ten minutes before it believes an alarm is a way of hiding a real outage.
var OverrideBounds = struct {
	MaxRaiseSoakS, MaxClearSoakS      int
	MinFlapCount, MaxFlapCount        int
	MinFlapWindowS, MaxFlapWindowS    int
	MinFlapHoldS, MaxFlapHoldS        int
	MaxNameLen, MaxNoteLen, MaxTypeID int
}{
	MaxRaiseSoakS: 600, MaxClearSoakS: 3600,
	MinFlapCount: 2, MaxFlapCount: 100,
	MinFlapWindowS: 10, MaxFlapWindowS: 86400,
	MinFlapHoldS: 10, MaxFlapHoldS: 86400,
	MaxNameLen: 200, MaxNoteLen: 500, MaxTypeID: 1 << 30,
}

// Categories lists the alarm categories an override may assign, in display order.
var Categories = []Category{CatLoss, CatETR290P1, CatETR290P2, CatETR290P3, CatAV, CatRedundancy, CatEquipment,
	CatCA, CatPackager, CatTiming, CatLicence, CatOther}

// Severities lists the severities an override may assign, worst first.
var Severities = []Severity{SevCritical, SevMajor, SevMinor, SevWarning, SevInfo}

// ValidCategory and ValidSeverity say whether a word is one of the allowed values.
func ValidCategory(c string) bool {
	for _, v := range Categories {
		if string(v) == c {
			return true
		}
	}
	return false
}

// ValidSeverity reports whether s is a severity of the monitor's scale.
func ValidSeverity(s string) bool {
	for _, v := range Severities {
		if string(v) == s {
			return true
		}
	}
	return false
}

// Override is one row of alarm_override: nil columns inherit.
type Override struct {
	ID     string
	TypeID *int
	// Name is the alarm name as typed; it is the key when TypeID is nil and a label otherwise.
	Name string

	Severity *Severity
	Category *Category

	RaiseSoakS, ClearSoakS, FlapCount, FlapWindowS, FlapHoldS *int

	// Enabled false keeps the row but ignores it, so the defaults apply (a way to try the defaults
	// without losing the edit). It never stops the alarm from being recorded.
	Enabled bool
	Note    string

	// Revision changes at every write and never repeats; it is the ETag of the override.
	Revision  int64
	UpdatedAt time.Time
	UpdatedBy string
}

// Apply returns cl with the classification columns of the override laid over it.
func (o Override) Apply(cl Classification) Classification {
	if !o.Enabled {
		return cl
	}
	if o.Severity != nil {
		cl.Severity = *o.Severity
	}
	if o.Category != nil {
		cl.Category = *o.Category
	}
	return cl
}

// ApplyParams returns p with the timing columns of the override laid over it.
func (o Override) ApplyParams(p Params) Params {
	if !o.Enabled {
		return p
	}
	return partial{o.RaiseSoakS, o.ClearSoakS, o.FlapCount, o.FlapWindowS, o.FlapHoldS}.apply(p)
}

// OverrideSource finds the override of an alarm kind. It must be cheap: it is asked for every alarm
// that is raised and for every alarm the lifecycle timer moves.
type OverrideSource interface {
	// Lookup matches the alarm ID first (when it is not 0) and the name, case-insensitively, second.
	// Only enabled overrides are returned.
	Lookup(ctx context.Context, typeID int, name string) (Override, bool)
}

// OverrideSet is a snapshot of all overrides.
type OverrideSet struct {
	byType map[int]Override
	byName map[string]Override
}

// NewOverrideSet indexes the overrides (disabled ones included; Lookup skips them).
func NewOverrideSet(list []Override) *OverrideSet {
	s := &OverrideSet{byType: map[int]Override{}, byName: map[string]Override{}}
	for _, o := range list {
		if o.TypeID != nil {
			s.byType[*o.TypeID] = o
		} else {
			s.byName[strings.ToLower(o.Name)] = o
		}
	}
	return s
}

// Lookup implements OverrideSource.
func (s *OverrideSet) Lookup(_ context.Context, typeID int, name string) (Override, bool) {
	if s == nil {
		return Override{}, false
	}
	if typeID != 0 {
		if o, ok := s.byType[typeID]; ok {
			return o, o.Enabled
		}
	}
	if o, ok := s.byName[strings.ToLower(name)]; ok {
		return o, o.Enabled
	}
	return Override{}, false
}

const overrideColumns = `id::text, type_id, name, severity, category, raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s,
	enabled, note, revision, updated_at, updated_by`

// ScanOverride reads one row selected with OverrideColumns.
func ScanOverride(row pgx.Row) (Override, error) {
	var o Override
	var sev, cat *string
	if err := row.Scan(&o.ID, &o.TypeID, &o.Name, &sev, &cat, &o.RaiseSoakS, &o.ClearSoakS, &o.FlapCount, &o.FlapWindowS, &o.FlapHoldS,
		&o.Enabled, &o.Note, &o.Revision, &o.UpdatedAt, &o.UpdatedBy); err != nil {
		return o, err
	}
	if sev != nil {
		s := Severity(*sev)
		o.Severity = &s
	}
	if cat != nil {
		c := Category(*cat)
		o.Category = &c
	}
	return o, nil
}

// OverrideColumns is the column list ScanOverride reads.
const OverrideColumns = overrideColumns

// LoadOverrides reads every override.
func LoadOverrides(ctx context.Context, q Querier) ([]Override, error) {
	rows, err := q.Query(ctx, `SELECT `+overrideColumns+` FROM alarm_override ORDER BY type_id NULLS LAST, lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Override
	for rows.Next() {
		o, err := ScanOverride(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// PGOverrides is the OverrideSource over the database, cached for TTL (default 5 s) so that a change
// made by another process is seen quickly and a change made by this one at once (Invalidate). If the
// table cannot be read the last snapshot stays in force (none: no overrides), and the read is retried
// soon: a database hiccup must not change how alarms are classified.
type PGOverrides struct {
	Pool  Querier
	Clock clock.Clock
	TTL   time.Duration

	mu     sync.Mutex
	loaded time.Time
	set    *OverrideSet
}

// Invalidate drops the snapshot; the next lookup reads the table.
func (s *PGOverrides) Invalidate() {
	s.mu.Lock()
	s.loaded = time.Time{}
	s.mu.Unlock()
}

func (s *PGOverrides) snapshot(ctx context.Context) *OverrideSet {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Clock.Now()
	ttl := s.TTL
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	if s.set != nil && now.Sub(s.loaded) < ttl {
		return s.set
	}
	list, err := LoadOverrides(ctx, s.Pool)
	if err != nil {
		if s.set == nil {
			s.set = NewOverrideSet(nil)
		}
		s.loaded = now.Add(-ttl + time.Second) // retry in a second
		return s.set
	}
	s.set, s.loaded = NewOverrideSet(list), now
	return s.set
}

// Lookup implements OverrideSource.
func (s *PGOverrides) Lookup(ctx context.Context, typeID int, name string) (Override, bool) {
	return s.snapshot(ctx).Lookup(ctx, typeID, name)
}

// OverrideParams lays the timing columns of the overrides over another ParamSource.
type OverrideParams struct {
	Inner     ParamSource
	Overrides OverrideSource
}

// For implements ParamSource.
func (p OverrideParams) For(ctx context.Context, c Category, typeID int, name string) Params {
	var base Params
	if p.Inner != nil {
		base = p.Inner.For(ctx, c, typeID, name)
	} else {
		base = DefaultParams(c)
	}
	if p.Overrides != nil {
		if o, ok := p.Overrides.Lookup(ctx, typeID, name); ok {
			return o.ApplyParams(base)
		}
	}
	return base
}

// ClassifyWith is Classify with the override of the alarm kind applied.
func ClassifyWith(ctx context.Context, src OverrideSource, a vdcm.RawAlarm) Classification {
	cl := Classify(a)
	if src != nil {
		if o, ok := src.Lookup(ctx, a.TypeID, a.Text); ok {
			cl = o.Apply(cl)
		}
	}
	return cl
}

// CatalogueEntry is a kind of alarm the built-in classification knows by ID.
type CatalogueEntry struct {
	TypeID int
	Name   string
}

// defaultNames are the names of the alarm IDs in byTypeID (docs/ARCHITECTURE.md §8.2), for display.
var defaultNames = map[int]string{
	55: "TS Loss", 7: "UDP Stream Loss", 28: "Service Loss", 899: "Input Loss", 73: "Service loss at output", 131: "TS Out Loss",
	844: "Streaming Error", 945: "SRT connection loss", 946: "RIST Connection loss",
	2: "Sync Byte Error", 3: "CC Error", 34: "PAT Error", 35: "PMT Error", 9: "PID Error",
	929: "Transport Error", 933: "PTS Error", 934: "CAT Error", 800: "PTS Discontinuity", 75: "User Selected PCR PID Error",
	32:  "Unreferenced Pid Error",
	558: "Video Input Loss", 924: "Video Input Freeze", 561: "Audio Input Loss", 110: "Embedded Audio Input Loss",
	94: "Audio Level Clipped", 37: "Invalid Video Format",
	74: "Service in Backup (Service Loss)", 77: "Service in Backup (TS Loss)", 117: "Service Redundancy Loss",
	135: "TS Redundancy Loss", 971: "Redundancy Lost Warning", 972: "Redundancy Lost Error",
	84: "Not Receiving Heartbeat Messages From Peer", 993: "Bond Degraded",
	4: "Link Loss", 938: "Throughput mode problem", 39: "App Not Operational", 40: "Device Operational Failure", 32777: "Time Offset",
	26: "Connection with CA System lost", 17: "No ECMG Connection Available", 994: "No EMMG Connection Available", 822: "Service Not Scrambled",
	871: "Packager Input Data Loss", 866: "Packager Communication Error To Origin Server", 889: "Packager HA sync problem",
	864: "Packager Input Stream Config Mismatch",
	858: "Packager Input PCR Not Received In Time", 859: "Packager Input PTS Not Received In Time", 779: "Audio PTS Too Far Off",
	847: "Licensing Warning", 846: "Licensing Error",
}

// DefaultCatalogue lists the alarm IDs the built-in classification knows, by ID.
func DefaultCatalogue() []CatalogueEntry {
	out := make([]CatalogueEntry, 0, len(byTypeID))
	for id := range byTypeID {
		out = append(out, CatalogueEntry{TypeID: id, Name: defaultNames[id]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TypeID < out[j].TypeID })
	return out
}

// KnownType reports whether the built-in classification has an entry for the alarm ID.
func KnownType(typeID int) bool {
	_, ok := byTypeID[typeID]
	return ok
}
