package health

import (
	"encoding/json"
	"math"
	"time"
)

// Detection tolerances.
const (
	// rebootTolerance is how far node_boot_time_seconds may move between
	// scrapes before the host counts as rebooted: the boot time is derived
	// from the uptime and jitters by a second or two.
	rebootTolerance = 30 * time.Second
	// cpuResetAbs and cpuResetRel are how far the cumulative CPU time of a
	// process group must fall to count as a reset (float noise is below).
	cpuResetAbs = 1.0
	cpuResetRel = 1e-6
)

// procMemory is what the tracker remembers of one process group.
type procMemory struct {
	Count        int        `json:"count"`
	CPU          float64    `json:"cpu"`
	UpSince      time.Time  `json:"upSince"`
	UpSinceExact bool       `json:"upSinceExact,omitempty"`
	StoppedAt    *time.Time `json:"stoppedAt,omitempty"`
	LastSeen     time.Time  `json:"lastSeen"`
}

// ProcObs is one process group as seen by one scrape.
type ProcObs struct {
	Name  string
	Count int
	CPU   float64 // cumulative user + system time as exposed
}

// Tracker detects process restarts and host reboots from successive scrapes
// of the process table and the boot time (docs/TASKS.md M3-03).
//
// The host exposes no process start time, so a restart is recognised by:
//
//   - the group disappearing (count 0, or the series vanishing) and coming
//     back: a stop is reported when it disappears and a restart when it
//     returns, with how long it was away;
//   - the cumulative CPU time of a group with an unchanged process count
//     falling: a replaced process starts counting from zero. This catches a
//     restart that happened between two scrapes.
//
// A changed boot time is a reboot; it resets every process without reporting
// a restart for each. The first observation of a host reports nothing.
//
// A Tracker is not safe for concurrent use; the Recorder serialises calls.
type Tracker struct {
	boot  time.Time
	procs map[string]*procMemory
	init  bool
}

// NewTracker returns a tracker with no memory.
func NewTracker() *Tracker { return &Tracker{procs: map[string]*procMemory{}} }

type trackerJSON struct {
	Boot  time.Time              `json:"boot"`
	Procs map[string]*procMemory `json:"procs"`
}

// MarshalJSON stores the tracker's memory.
func (t *Tracker) MarshalJSON() ([]byte, error) {
	return json.Marshal(trackerJSON{Boot: t.boot, Procs: t.procs})
}

// LoadTracker restores a tracker from MarshalJSON; unreadable input gives an
// empty tracker.
func LoadTracker(raw []byte) *Tracker {
	t := NewTracker()
	var j trackerJSON
	if len(raw) == 0 || json.Unmarshal(raw, &j) != nil || len(j.Procs) == 0 {
		return t
	}
	t.boot, t.procs, t.init = j.Boot, j.Procs, true
	return t
}

// Observe applies one scrape and returns what happened since the last. boot
// is the zero time when the host exposes no boot time.
func (t *Tracker) Observe(at, boot time.Time, obs []ProcObs) []Event {
	var events []Event
	rebooted := false
	if t.init && !boot.IsZero() && !t.boot.IsZero() && boot.Sub(t.boot) > rebootTolerance {
		rebooted = true
		events = append(events, Event{At: at, Kind: EventReboot, Detail: map[string]any{
			"previousBoot": t.boot, "boot": boot,
		}})
	}
	if !boot.IsZero() {
		t.boot = boot
	}

	seen := map[string]bool{}
	for _, o := range obs {
		seen[o.Name] = true
		m := t.procs[o.Name]
		switch {
		case m == nil:
			// First sight of the group. After a reboot, or on the very first
			// observation, there is nothing to compare with.
			t.procs[o.Name] = &procMemory{Count: o.Count, CPU: o.CPU, UpSince: at, LastSeen: at,
				UpSinceExact: t.init && !rebooted && o.Count > 0}
			if o.Count == 0 {
				t.procs[o.Name].StoppedAt = ptr(at)
			}
		case rebooted:
			*m = procMemory{Count: o.Count, CPU: o.CPU, UpSince: at, LastSeen: at}
			if o.Count == 0 {
				m.StoppedAt = ptr(at)
			}
		default:
			events = append(events, t.step(at, o, m)...)
		}
	}

	// Groups that were running and are gone from the table.
	for name, m := range t.procs {
		if seen[name] {
			continue
		}
		if rebooted {
			delete(t.procs, name)
			continue
		}
		if m.StoppedAt == nil && m.Count > 0 {
			m.StoppedAt, m.Count = ptr(at), 0
			events = append(events, Event{At: at, Kind: EventProcessStopped, Subject: name,
				Detail: map[string]any{"reason": "disappeared"}})
		}
	}
	t.init = true
	return events
}

// step compares one known group with its last observation.
func (t *Tracker) step(at time.Time, o ProcObs, m *procMemory) []Event {
	var events []Event
	prevCount, prevCPU := m.Count, m.CPU
	defer func() { m.Count, m.CPU, m.LastSeen = o.Count, o.CPU, at }()

	switch {
	case o.Count == 0 && prevCount > 0:
		m.StoppedAt = ptr(at)
		events = append(events, Event{At: at, Kind: EventProcessStopped, Subject: o.Name,
			Detail: map[string]any{"reason": "count_zero", "previousCount": prevCount}})
	case o.Count > 0 && m.StoppedAt != nil:
		down := at.Sub(*m.StoppedAt)
		events = append(events, Event{At: at, Kind: EventProcessRestart, Subject: o.Name,
			Detail: map[string]any{"reason": "reappeared", "downSeconds": int64(down.Seconds())}})
		m.UpSince, m.UpSinceExact, m.StoppedAt = at, true, nil
	case o.Count > 0 && o.Count == prevCount && prevCPU-o.CPU > math.Max(cpuResetAbs, cpuResetRel*prevCPU):
		events = append(events, Event{At: at, Kind: EventProcessRestart, Subject: o.Name,
			Detail: map[string]any{"reason": "cpu_time_reset", "count": o.Count}})
		m.UpSince, m.UpSinceExact = at, true
	}
	return events
}

// Rows adds what the tracker knows to the rows of the process table: the
// since-when, the stop time, and groups that were running and are now gone.
func (t *Tracker) Rows(rows []ProcessRow) []ProcessRow {
	present := map[string]bool{}
	for i := range rows {
		present[rows[i].Name] = true
		if m := t.procs[rows[i].Name]; m != nil {
			if rows[i].Running {
				rows[i].UpSince, rows[i].UpSinceExact = ptr(m.UpSince), m.UpSinceExact
			}
			rows[i].StoppedAt = m.StoppedAt
		}
	}
	for name, m := range t.procs {
		if present[name] || m.StoppedAt == nil {
			continue
		}
		rows = append(rows, ProcessRow{Name: name, Running: false, Core: CoreProcess(name), StoppedAt: m.StoppedAt})
	}
	sortRows(rows)
	return rows
}

// Forget drops the groups that have been stopped for longer than keep, so a
// process that was removed on purpose does not stay in the table for ever.
func (t *Tracker) Forget(now time.Time, keep time.Duration) {
	for name, m := range t.procs {
		if m.StoppedAt != nil && now.Sub(*m.StoppedAt) > keep {
			delete(t.procs, name)
		}
	}
}

// Boot is the last boot time seen; the zero time when unknown.
func (t *Tracker) Boot() time.Time { return t.boot }
