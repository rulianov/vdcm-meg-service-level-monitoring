package diskhealth

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"vdcm-monitor/internal/alarm"
)

// Evaluation rules. A sample is one measurement, taken every SampleInterval.
const (
	// SampleInterval is how often the disks are measured and evaluated.
	SampleInterval = time.Minute
	// RaiseLowSamples and RaiseCriticalSamples are how many samples in a row must be below a threshold before the
	// state changes; a critical disk is believed faster than a low one.
	RaiseLowSamples      = 3
	RaiseCriticalSamples = 2
	// ClearSamples is how many samples in a row must be clear of a level (including its margin) before it ends.
	ClearSamples = 5
	// ClearMarginPercent and ClearMarginFraction are the hysteresis: a level ends only when the free space is this
	// much above its threshold, so a disk hovering at the threshold does not flap.
	ClearMarginPercent  = 3.0
	ClearMarginFraction = 0.10
	// UnknownGoodSamples is how many readings in a row end disk_unknown.
	UnknownGoodSamples = 3
)

// Names, keys and the category of the alarms. They hang below alarm.SystemPrefix.
const (
	AlarmLow      = "disk_space_low"
	AlarmCritical = "disk_space_critical"
	AlarmUnknown  = "disk_unknown"

	// CategorySystem is the alarm category of the monitor's own resources.
	CategorySystem alarm.Category = "system"
)

// rawLevel is the level the numbers are at, without memory: critical when the free space is below either critical
// threshold (or the store has put itself read-only), low when below either warning threshold.
func rawLevel(d Disk, t Thresholds) Level {
	if d.TotalBytes == 0 {
		return LevelOK
	}
	free := float64(d.FreeBytes)
	switch {
	case d.ReadOnly, d.PercentFree < t.CriticalPercentFree, free < t.CriticalFreeGiB*gib:
		return LevelCritical
	case d.PercentFree < t.WarnPercentFree, free < t.WarnFreeGiB*gib:
		return LevelLow
	}
	return LevelOK
}

// clearOf reports whether the numbers are clear of a level by its margin.
func clearOf(d Disk, t Thresholds, l Level) bool {
	if d.TotalBytes == 0 || d.ReadOnly {
		return false
	}
	pct, gb := t.WarnPercentFree, t.WarnFreeGiB
	if l == LevelCritical {
		pct, gb = t.CriticalPercentFree, t.CriticalFreeGiB
	}
	return d.PercentFree >= pct+ClearMarginPercent && float64(d.FreeBytes) >= gb*gib*(1+ClearMarginFraction)
}

// Tracker is the state machine of one disk: a level that changes only after enough samples in a row.
type Tracker struct {
	level               Level
	critRun, lowRun     int
	clearCrit, clearLow int
}

// Level is the confirmed level.
func (tr *Tracker) Level() Level { return tr.level }

// Step takes one sample and returns the confirmed level.
func (tr *Tracker) Step(d Disk, t Thresholds) Level {
	raw := rawLevel(d, t)
	count := func(run *int, on bool) {
		if on {
			*run++
		} else {
			*run = 0
		}
	}
	count(&tr.critRun, raw >= LevelCritical)
	count(&tr.lowRun, raw >= LevelLow)
	count(&tr.clearCrit, clearOf(d, t, LevelCritical))
	count(&tr.clearLow, clearOf(d, t, LevelLow))

	switch {
	case tr.critRun >= RaiseCriticalSamples:
		tr.level = LevelCritical
	case tr.lowRun >= RaiseLowSamples && tr.level < LevelLow:
		tr.level = LevelLow
	}
	if tr.level == LevelCritical && tr.clearCrit >= ClearSamples {
		tr.level = LevelLow
	}
	if tr.level == LevelLow && tr.clearLow >= ClearSamples {
		tr.level = LevelOK
	}
	return tr.level
}

// UnknownTracker raises disk_unknown when a volume that should be measured has not been readable for too long.
type UnknownTracker struct {
	started  time.Time
	lastGood map[string]time.Time
	good     int
	raised   bool
}

// Step takes the result of one sample. expected are the volumes that should be readable, ok the ones that were. It returns
// whether disk_unknown is in force and the volumes that are unreadable past the limit.
func (u *UnknownTracker) Step(now time.Time, expected []string, ok map[string]bool, after time.Duration) (bool, []string) {
	if u.lastGood == nil {
		u.lastGood, u.started = map[string]time.Time{}, now
	}
	var bad []string
	allGood := true
	for _, v := range expected {
		if ok[v] {
			u.lastGood[v] = now
			continue
		}
		allGood = false
		since := u.lastGood[v]
		if since.IsZero() || since.Before(u.started) {
			since = u.started
		}
		if now.Sub(since) >= after {
			bad = append(bad, v)
		}
	}
	sort.Strings(bad)
	switch {
	case len(bad) > 0:
		u.raised, u.good = true, 0
	case allGood:
		if u.good++; u.raised && u.good >= UnknownGoodSamples {
			u.raised = false
		}
	}
	return u.raised, bad
}

// Evaluator holds the state machines of every disk and of the unknown condition. It is used by the one sampling
// loop; it is not safe for concurrent use.
type Evaluator struct {
	disks   map[string]*Tracker
	last    map[string]Disk // the last numbers seen of each disk, for a disk that stops being readable
	unknown UnknownTracker
}

// Verdict is the result of one evaluation.
type Verdict struct {
	Level Level
	// Worst is the disk the level comes from (the lowest percentage free among those at the level).
	Worst          *Disk
	Levels         map[string]Level
	Unknown        bool
	UnknownVolumes []string
}

// Evaluate steps every disk of the snapshot and the unknown tracker.
func (e *Evaluator) Evaluate(now time.Time, snap Snapshot, expected []string, set Settings) Verdict {
	if e.disks == nil {
		e.disks, e.last = map[string]*Tracker{}, map[string]Disk{}
	}
	v := Verdict{Levels: map[string]Level{}}
	worse := func(l Level, d *Disk) bool {
		return l > v.Level || (l == v.Level && l > LevelOK && v.Worst != nil && d.PercentFree < v.Worst.PercentFree)
	}
	seen := map[string]bool{}
	for i := range snap.Disks {
		d := &snap.Disks[i]
		tr := e.disks[d.ID]
		if tr == nil {
			tr = &Tracker{}
			e.disks[d.ID] = tr
		}
		seen[d.ID] = true
		e.last[d.ID] = *d
		l := tr.Step(*d, set.Thresholds)
		v.Levels[d.ID] = l
		if worse(l, d) {
			v.Level, v.Worst = l, d
		}
	}
	// A disk that cannot be read this time keeps its state (a gap must neither clear an alarm nor reset a soak); the
	// numbers shown for it are the last ones seen, and disk_unknown speaks for the gap.
	for id, tr := range e.disks {
		if seen[id] {
			continue
		}
		v.Levels[id] = tr.level
		d := e.last[id]
		if worse(tr.level, &d) {
			v.Level, v.Worst = tr.level, &d
		}
	}
	ok := map[string]bool{}
	for _, r := range snap.Readings {
		if r.Err == "" {
			ok[r.Volume] = true
		}
	}
	v.Unknown, v.UnknownVolumes = e.unknown.Step(now, expected, ok, time.Duration(set.UnknownMinutes)*time.Minute)
	return v
}

// ---- formatting --------------------------------------------------------------------------

// Bytes formats a size the way the alarm subject and the page do: "2.8 GiB", "23 GiB", "512 MiB".
func Bytes(b uint64) string {
	const mib = 1 << 20
	f := float64(b)
	switch {
	case b >= 1024*gib:
		return fmt.Sprintf("%.1f TiB", f/(1024*gib))
	case b >= 10*gib:
		return fmt.Sprintf("%.0f GiB", f/gib)
	case b >= gib/20: // 51 MiB: shows as 0.0 GiB below this
		return fmt.Sprintf("%.1f GiB", f/gib)
	case b >= mib:
		return fmt.Sprintf("%.0f MiB", f/mib)
	}
	return fmt.Sprintf("%d B", b)
}

// Subject is the one-line reading of a disk: "Disk 12 % free (2.8 GiB of 23 GiB): PostgreSQL 0.4 GiB, VictoriaMetrics 9.1 GiB".
func Subject(d Disk) string {
	var parts []string
	for _, c := range []struct{ id, label string }{{CompPostgres, "PostgreSQL"}, {CompVM, "VictoriaMetrics"}} {
		if has(d.Volumes, c.id) {
			parts = append(parts, c.label+" "+Bytes(d.Component(c.id)))
		}
	}
	s := fmt.Sprintf("Disk %.0f %% free (%s of %s)", d.PercentFree, Bytes(d.FreeBytes), Bytes(d.TotalBytes))
	if d.ReadOnly {
		s = "Disk almost full, VictoriaMetrics has stopped accepting data (" + Bytes(d.FreeBytes) + " free of " + Bytes(d.TotalBytes) + ")"
	}
	if len(parts) > 0 {
		s += ": " + strings.Join(parts, ", ")
	}
	return s
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Conditions turns a verdict into the alarm conditions that hold now: at most one of low and critical, and
// disk_unknown when a volume cannot be read.
func Conditions(v Verdict, snap Snapshot, set Settings) []alarm.Condition {
	var out []alarm.Condition
	if v.Worst != nil && v.Level > LevelOK {
		detail := map[string]any{
			"level":           v.Level.String(),
			"worstDisk":       v.Worst.ID,
			"disks":           snap.Disks,
			"thresholds":      set.Thresholds,
			"postgres":        map[string]any{"databaseBytes": snap.Postgres.DatabaseBytes, "clusterBytes": snap.Postgres.ClusterBytes, "walBytes": snap.Postgres.WALBytes, "topTables": snap.Postgres.TopTables},
			"victoriametrics": map[string]any{"dataBytes": snap.VM.DataBytes, "series": snap.VM.Series, "readOnly": snap.VM.ReadOnly},
			"measuredAt":      snap.At,
		}
		c := alarm.Condition{Category: CategorySystem, Subject: Subject(*v.Worst), Detail: detail}
		if v.Level == LevelCritical {
			c.Key, c.Name, c.Severity = AlarmCritical, AlarmCritical, alarm.SevCritical
		} else {
			c.Key, c.Name, c.Severity = AlarmLow, AlarmLow, alarm.SevWarning
		}
		out = append(out, c)
	}
	if v.Unknown {
		out = append(out, alarm.Condition{Key: AlarmUnknown, Name: AlarmUnknown, Severity: alarm.SevWarning, Category: CategorySystem,
			Subject: fmt.Sprintf("Disk space of %s cannot be measured for %d minutes or more", strings.Join(v.UnknownVolumes, " and "), set.UnknownMinutes),
			Detail:  map[string]any{"volumes": v.UnknownVolumes, "readings": snap.Readings, "unmeasured": snap.Unmeasured}})
	}
	return out
}
