package diskhealth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SettingsKey is the row of app_setting that holds Settings.
const SettingsKey = "disk_health"

const gib = 1 << 30

// Thresholds say when a disk is low and when it is critical. A disk is at a
// level when its free space is below the percentage OR below the bytes: a
// large disk at 9 % free still has room, a small one at 30 % may not.
type Thresholds struct {
	WarnPercentFree     float64 `json:"warnPercentFree"`
	WarnFreeGiB         float64 `json:"warnFreeGiB"`
	CriticalPercentFree float64 `json:"criticalPercentFree"`
	CriticalFreeGiB     float64 `json:"criticalFreeGiB"`
}

// Cleanup are the settings of the preventive cleanup.
type Cleanup struct {
	// Enabled is the master switch: off, nothing is ever cleaned automatically.
	Enabled bool `json:"enabled"`
	// DryRun makes the automatic runs only report what they would delete.
	DryRun bool `json:"dryRun"`
	// MinMinutesBetweenStages is how long a stage that changed something is given to free space.
	MinMinutesBetweenStages int `json:"minMinutesBetweenStages"`
	// Stages are the switches per stage id (see Stages).
	Stages map[string]bool `json:"stages"`

	PathKeepDays     int `json:"pathKeepDays"`
	PathKeepVersions int `json:"pathKeepVersions"`
	LogsDays         int `json:"logsDays"`
	HistoryDays      int `json:"historyDays"`
	VacuumMaxTableMB int `json:"vacuumMaxTableMiB"`
}

// Settings are the administrator's settings of the disk health feature.
type Settings struct {
	Thresholds Thresholds `json:"thresholds"`
	// UnknownMinutes is how long a volume may be unreadable before disk_unknown is raised.
	UnknownMinutes int     `json:"unknownMinutes"`
	Cleanup        Cleanup `json:"cleanup"`
}

// Default settings.
func DefaultSettings() Settings {
	return Settings{
		Thresholds:     Thresholds{WarnPercentFree: 20, WarnFreeGiB: 10, CriticalPercentFree: 10, CriticalFreeGiB: 5},
		UnknownMinutes: 10,
		Cleanup: Cleanup{
			Enabled: true, MinMinutesBetweenStages: 30,
			Stages:           map[string]bool{StageRetentionNow: true, StagePathVersions: true, StageLogs: true, StageHistory: false, StageVacuum: false},
			PathKeepDays:     14,
			PathKeepVersions: 20,
			LogsDays:         30,
			HistoryDays:      60,
			VacuumMaxTableMB: 512,
		},
	}
}

// Bounds of the numeric settings, reported by the API so the form can show them.
type Bounds struct {
	MinPercent, MaxPercent         float64
	MinGiB, MaxGiB                 float64
	MinUnknownMin, MaxUnknownMin   int
	MinStageGapMin, MaxStageGapMin int
	MinKeepDays, MaxKeepDays       int
	MinKeepVersions                int
	MinVacuumMB, MaxVacuumMB       int
}

// SettingBounds are the limits Validate enforces.
var SettingBounds = Bounds{
	MinPercent: 1, MaxPercent: 90, MinGiB: 0.5, MaxGiB: 100000,
	MinUnknownMin: 2, MaxUnknownMin: 1440,
	MinStageGapMin: 5, MaxStageGapMin: 1440,
	MinKeepDays: 7, MaxKeepDays: 3650,
	MinKeepVersions: 5,
	MinVacuumMB:     16, MaxVacuumMB: 8192,
}

// FieldError is one invalid field.
type FieldError struct{ Field, Code, Message string }

// ValidationError lists what is wrong with a request.
type ValidationError struct{ Fields []FieldError }

func (e *ValidationError) Error() string {
	if len(e.Fields) == 0 {
		return "invalid settings"
	}
	return e.Fields[0].Field + ": " + e.Fields[0].Message
}

// Validate checks the settings against the bounds. It does not change them.
func (s Settings) Validate() *ValidationError {
	ve := &ValidationError{}
	bad := func(field, msg string) { ve.Fields = append(ve.Fields, FieldError{field, "range", msg}) }
	b := SettingBounds
	t := s.Thresholds
	pct := func(f string, v float64) {
		if v < b.MinPercent || v > b.MaxPercent {
			bad(f, fmt.Sprintf("between %g and %g percent", b.MinPercent, b.MaxPercent))
		}
	}
	gb := func(f string, v float64) {
		if v < b.MinGiB || v > b.MaxGiB {
			bad(f, fmt.Sprintf("between %g and %g GiB", b.MinGiB, b.MaxGiB))
		}
	}
	pct("thresholds.warnPercentFree", t.WarnPercentFree)
	pct("thresholds.criticalPercentFree", t.CriticalPercentFree)
	gb("thresholds.warnFreeGiB", t.WarnFreeGiB)
	gb("thresholds.criticalFreeGiB", t.CriticalFreeGiB)
	if t.CriticalPercentFree >= t.WarnPercentFree {
		bad("thresholds.criticalPercentFree", "must be lower than the warning percentage")
	}
	if t.CriticalFreeGiB >= t.WarnFreeGiB {
		bad("thresholds.criticalFreeGiB", "must be lower than the warning size")
	}
	if s.UnknownMinutes < b.MinUnknownMin || s.UnknownMinutes > b.MaxUnknownMin {
		bad("unknownMinutes", fmt.Sprintf("between %d and %d minutes", b.MinUnknownMin, b.MaxUnknownMin))
	}
	c := s.Cleanup
	if c.MinMinutesBetweenStages < b.MinStageGapMin || c.MinMinutesBetweenStages > b.MaxStageGapMin {
		bad("cleanup.minMinutesBetweenStages", fmt.Sprintf("between %d and %d minutes", b.MinStageGapMin, b.MaxStageGapMin))
	}
	for id := range c.Stages {
		if _, ok := stageByID(id); !ok {
			ve.Fields = append(ve.Fields, FieldError{"cleanup.stages." + id, "unknown", "no such cleanup stage"})
		}
	}
	days := func(f string, v int) {
		if v < b.MinKeepDays || v > b.MaxKeepDays {
			bad(f, fmt.Sprintf("between %d and %d days", b.MinKeepDays, b.MaxKeepDays))
		}
	}
	days("cleanup.pathKeepDays", c.PathKeepDays)
	days("cleanup.logsDays", c.LogsDays)
	days("cleanup.historyDays", c.HistoryDays)
	if c.PathKeepVersions < b.MinKeepVersions {
		bad("cleanup.pathKeepVersions", fmt.Sprintf("at least %d versions", b.MinKeepVersions))
	}
	if c.VacuumMaxTableMB < b.MinVacuumMB || c.VacuumMaxTableMB > b.MaxVacuumMB {
		bad("cleanup.vacuumMaxTableMiB", fmt.Sprintf("between %d and %d MiB", b.MinVacuumMB, b.MaxVacuumMB))
	}
	if len(ve.Fields) == 0 {
		return nil
	}
	return ve
}

// normalized fills the stage switches that are missing with their defaults, so that a stored value written before a
// stage existed behaves like the default for it.
func (s Settings) normalized() Settings {
	d := DefaultSettings()
	stages := map[string]bool{}
	for id, on := range d.Cleanup.Stages {
		stages[id] = on
	}
	for id, on := range s.Cleanup.Stages {
		stages[id] = on
	}
	s.Cleanup.Stages = stages
	return s
}

// ETag identifies a settings value.
func ETag(s Settings) string {
	b, _ := json.Marshal(s.normalized())
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:])[:16] + `"`
}

// ErrPrecondition means the settings changed since the caller read them.
var ErrPrecondition = errors.New("the disk settings changed since you read them")

// SettingsStore reads and writes the settings in app_setting.
type SettingsStore struct{ Pool *pgxpool.Pool }

// Meta says who changed the settings and when.
type Meta struct {
	UpdatedAt *time.Time `json:"updatedAt"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
	Custom    bool       `json:"custom"`
}

// Get returns the settings in force. A stored value that no longer validates falls back to the defaults, so a
// hand-edited row cannot switch the monitoring off.
func (st *SettingsStore) Get(ctx context.Context) (Settings, Meta, error) {
	if st == nil || st.Pool == nil {
		return DefaultSettings(), Meta{}, nil
	}
	var raw []byte
	var at time.Time
	var by string
	err := st.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, SettingsKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultSettings(), Meta{}, nil
	}
	if err != nil {
		return DefaultSettings(), Meta{}, err
	}
	v := DefaultSettings()
	if json.Unmarshal(raw, &v) != nil {
		return DefaultSettings(), Meta{}, nil
	}
	v = v.normalized()
	if v.Validate() != nil {
		return DefaultSettings(), Meta{}, nil
	}
	return v, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// Put stores the settings if ifMatch is the ETag of the current ones. It returns the settings before and after.
func (st *SettingsStore) Put(ctx context.Context, ifMatch string, next Settings, by string) (before, after Settings, err error) {
	next = next.normalized()
	if ve := next.Validate(); ve != nil {
		return Settings{}, Settings{}, ve
	}
	tx, err := st.Pool.Begin(ctx)
	if err != nil {
		return Settings{}, Settings{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE app_setting IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return Settings{}, Settings{}, err
	}
	before = DefaultSettings()
	var raw []byte
	switch err := tx.QueryRow(ctx, `SELECT value FROM app_setting WHERE key = $1`, SettingsKey).Scan(&raw); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return Settings{}, Settings{}, err
	default:
		if json.Unmarshal(raw, &before) != nil {
			before = DefaultSettings()
		}
	}
	before = before.normalized()
	if ETag(before) != ifMatch {
		return before, Settings{}, ErrPrecondition
	}
	b, _ := json.Marshal(next)
	if _, err := tx.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`,
		SettingsKey, b, by); err != nil {
		return Settings{}, Settings{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Settings{}, Settings{}, err
	}
	return before, next, nil
}
