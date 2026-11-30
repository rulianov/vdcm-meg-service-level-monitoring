// Package diskhealth watches the disk space the monitor's two stores live on:
// how much is free, how much PostgreSQL and VictoriaMetrics take, how fast it
// is shrinking, an alarm when it runs out, and a staged, safe cleanup of the
// PostgreSQL data the monitor itself can spare while the disk is critical.
//
// The design and the reasons for each choice are in docs/ARCHITECTURE.md §13.4.
// In short: the free space comes from statfs on read-only mounts of the two data
// volumes (VDCM_MON_DISK_PATHS), with VictoriaMetrics' own report as the
// fallback for its volume; volumes with the same filesystem id are one disk and
// are never counted twice; the alarm engine works from the in-memory sample
// only, so a full or unreachable store cannot silence it.
package diskhealth

import "time"

// Component names. They are label values in VictoriaMetrics and keys in the API.
const (
	CompPostgres = "postgres"
	CompVM       = "victoriametrics"
	CompOther    = "other"
)

// Volume names are the same as the components that live on them.
var volumeNames = []string{CompPostgres, CompVM}

// Level is the state of a disk against the thresholds.
type Level int

// Levels, worst last, so that max() picks the worst.
const (
	LevelOK Level = iota
	LevelLow
	LevelCritical
)

// String is the name used in the API.
func (l Level) String() string {
	switch l {
	case LevelLow:
		return "low"
	case LevelCritical:
		return "critical"
	}
	return "ok"
}

// Reading is what one probe saw of one volume.
type Reading struct {
	Volume string `json:"volume"`
	// Method is "statfs" (a mounted data directory) or "vm-metrics" (the report of VictoriaMetrics).
	Method string `json:"method"`
	// Path is the directory that was measured, or the path label VictoriaMetrics reported.
	Path       string `json:"path"`
	TotalBytes uint64 `json:"totalBytes"`
	// FreeBytes is what a non-root process can still write (df "Avail").
	FreeBytes uint64 `json:"freeBytes"`
	UsedBytes uint64 `json:"usedBytes"`
	// FSID identifies the filesystem; readings with the same id are on the same disk. Empty: unknown.
	FSID string `json:"-"`
	// ReadOnly is set when the volume reports itself read-only (VictoriaMetrics below its free-space limit).
	ReadOnly bool `json:"readOnly,omitempty"`
	// Assumed is set when the volume's place on this disk comes from VDCM_MON_DISK_SHARED, not from a measurement.
	Assumed bool `json:"assumed,omitempty"`
	// Err is why the volume could not be read; the other fields are then zero.
	Err string `json:"error,omitempty"`
}

// Slice is one component's share of a disk.
type Slice struct {
	Component string `json:"component"`
	Bytes     uint64 `json:"bytes"`
}

// Disk is one filesystem, possibly shared by several volumes.
type Disk struct {
	// ID is stable between restarts: the volume names on it, joined with "+".
	ID      string   `json:"id"`
	Volumes []string `json:"volumes"`
	Method  string   `json:"method"`
	Path    string   `json:"path,omitempty"`

	TotalBytes  uint64  `json:"totalBytes"`
	FreeBytes   uint64  `json:"freeBytes"`
	UsedBytes   uint64  `json:"usedBytes"`
	PercentFree float64 `json:"percentFree"`
	ReadOnly    bool    `json:"readOnly,omitempty"`
	// Assumed lists the volumes put on this disk by the setting VDCM_MON_DISK_SHARED (not measured on their own).
	Assumed []string `json:"assumed,omitempty"`

	// Components splits the used space: PostgreSQL, VictoriaMetrics, everything else.
	Components []Slice `json:"components"`

	Level string `json:"level"`
	// Growth and the estimate are filled in by the service from the history.
	Forecast *Forecast `json:"forecast,omitempty"`
}

// Component returns the bytes of one component on the disk.
func (d Disk) Component(name string) uint64 {
	for _, s := range d.Components {
		if s.Component == name {
			return s.Bytes
		}
	}
	return 0
}

// TableSize is one table (partitions rolled up into their parent) and its indexes and TOAST data.
type TableSize struct {
	Name  string `json:"name"`
	Bytes uint64 `json:"bytes"`
	Rows  int64  `json:"rows"`
}

// PGSizes is what PostgreSQL holds, from SQL.
type PGSizes struct {
	Reachable bool `json:"reachable"`
	// DatabaseBytes is the monitor's database; ClusterBytes all databases of the server (scratch ones included).
	DatabaseBytes uint64 `json:"databaseBytes"`
	ClusterBytes  uint64 `json:"clusterBytes"`
	// WALBytes is the write-ahead log; WALKnown is false when the role may not read it.
	WALBytes  uint64      `json:"walBytes"`
	WALKnown  bool        `json:"walKnown"`
	TopTables []TableSize `json:"topTables"`
	Error     string      `json:"error,omitempty"`
}

// TotalBytes is what PostgreSQL occupies on its disk: every database plus the WAL.
func (p PGSizes) TotalBytes() uint64 { return p.ClusterBytes + p.WALBytes }

// VMSizes is what VictoriaMetrics reports about itself.
type VMSizes struct {
	Reachable  bool    `json:"reachable"`
	DataBytes  uint64  `json:"dataBytes"`
	Series     int64   `json:"series"`
	Retention  string  `json:"retention,omitempty"`
	RetentionD float64 `json:"retentionDays,omitempty"`
	// FreeLimitBytes is the free space below which VictoriaMetrics refuses writes (-storage.minFreeDiskSpaceBytes).
	FreeLimitBytes uint64 `json:"freeLimitBytes"`
	ReadOnly       bool   `json:"readOnly"`
	// OldestSample is the first sample of the monitor's own disk gauge: how far back the history we keep reaches.
	OldestSample *time.Time `json:"oldestSample"`
	Error        string     `json:"error,omitempty"`
}

// Snapshot is one complete measurement.
type Snapshot struct {
	At       time.Time `json:"at"`
	Readings []Reading `json:"readings"`
	Disks    []Disk    `json:"disks"`
	Postgres PGSizes   `json:"postgres"`
	VM       VMSizes   `json:"victoriametrics"`
	// Unmeasured lists configured or expected volumes with no reading, with the reason.
	Unmeasured []Unmeasured `json:"unmeasured"`
}

// Unmeasured is a volume nothing could be read for.
type Unmeasured struct {
	Volume string `json:"volume"`
	// Configured is false when no path was set and no fallback exists: the volume is not monitored, which is not an error.
	Configured bool   `json:"configured"`
	Reason     string `json:"reason"`
}

// Forecast is the growth and the estimated time until the disk is full.
type Forecast struct {
	// Windows are the fits over 24 hours and 7 days; an absent one had too little history.
	Windows []Growth `json:"windows"`
	// DaysUntilFull is the shortest estimate of the windows that show consumption; nil when none does.
	DaysUntilFull *float64 `json:"daysUntilFull"`
	// Basis names the window the headline estimate comes from.
	Basis string `json:"basis,omitempty"`
	// Components is the growth per component in bytes per day (24 h window), negative when it shrinks.
	Components map[string]float64 `json:"components,omitempty"`
	// Note is a plain-words reading: "not shrinking", "not enough history yet", ...
	Note string `json:"note"`
}

// Growth is one fit of the free space over a window.
type Growth struct {
	Window string `json:"window"`
	// ConsumedPerDay is how many bytes per day the free space shrinks; negative when it grows.
	ConsumedPerDay float64 `json:"consumedPerDay"`
	Points         int     `json:"points"`
	// DaysUntilFull is free / consumed per day; nil when the free space is not shrinking.
	DaysUntilFull *float64 `json:"daysUntilFull"`
}
