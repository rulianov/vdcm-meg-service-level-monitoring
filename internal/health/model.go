// Package health keeps the current host and application health of every vDCM:
// CPU, memory, load, disks, temperatures, time sync, interfaces and bonds, the
// process table with restart and reboot detection, licences, and the device's
// own application status (docs/TASKS.md M3-03, M3-05, M3-07).
//
// The collector builds the state from the host scrape (the reduced samples of
// :9103, see HostFromSamples) and from three REST reads (Node/Status and the
// application status, the licence and time-sync "slow facts"), derives monitor
// alarms from it (Conditions) and stores a summary per vDCM in PostgreSQL, so
// that the API role serves it without sharing memory with the collector.
package health

import "time"

// HostView is the host part of the summary (GET /vdcms/{id}/health).
type HostView struct {
	ObservedAt    time.Time  `json:"observedAt"`
	BootTime      *time.Time `json:"bootTime,omitempty"`
	UptimeSeconds *int64     `json:"uptimeSeconds,omitempty"`
	OS            string     `json:"os,omitempty"`
	Kernel        string     `json:"kernel,omitempty"`
	Hostname      string     `json:"hostname,omitempty"`

	CPU          CPUView      `json:"cpu"`
	Load         LoadView     `json:"load"`
	Memory       MemoryView   `json:"memory"`
	Disks        []DiskView   `json:"disks"`
	Temperatures TempView     `json:"temperatures"`
	TimeSync     TimeSyncView `json:"timeSync"`
	// MemoryErrors is nil when the host exposes no EDAC counters.
	MemoryErrors *MemoryErrors `json:"memoryErrors,omitempty"`
}

// CPUView is the CPU usage over the last scrape interval. The percentages are
// nil until two scrapes have been seen.
type CPUView struct {
	// Cores is the number of logical CPUs: all modes of all CPUs add up to
	// one CPU-second per second, so total CPU time divided by uptime gives it.
	Cores int `json:"cores,omitempty"`
	// CoresEstimated is true while Cores comes from the CPU time since boot,
	// which is off by a CPU or so on a host that has been up for days.
	CoresEstimated bool `json:"coresEstimated,omitempty"`
	// BusyPercent is 100 minus idle (iowait counts as busy, as in the Grafana CPU Load and the CPU charts).
	BusyPercent *float64 `json:"busyPercent,omitempty"`
	// BusyCores is how many cores were busy over the last scrape interval: the CPU seconds per second of every mode but
	// idle, summed over all CPUs (BusyPercent of Cores, without the rounding of the core count).
	BusyCores *float64 `json:"busyCores,omitempty"`
	// Modes is the share of each mode in percent of all CPU time
	// (user, system, iowait, irq, softirq, steal, nice, idle).
	Modes map[string]float64 `json:"modes,omitempty"`
}

// LoadView is the load average.
type LoadView struct {
	Load1  float64 `json:"load1"`
	Load5  float64 `json:"load5"`
	Load15 float64 `json:"load15"`
	// PerCore is load1 divided by Cores; nil while Cores is unknown.
	PerCore *float64 `json:"perCore,omitempty"`
}

// MemoryView is memory and swap.
type MemoryView struct {
	TotalBytes     float64 `json:"totalBytes"`
	AvailableBytes float64 `json:"availableBytes"`
	// UsedPercent is 100 * (total - available) / total.
	UsedPercent    float64  `json:"usedPercent"`
	SwapTotalBytes *float64 `json:"swapTotalBytes,omitempty"`
	SwapFreeBytes  *float64 `json:"swapFreeBytes,omitempty"`
}

// DiskView is one mounted filesystem of a kind that holds data.
type DiskView struct {
	Mountpoint string  `json:"mountpoint"`
	Device     string  `json:"device"`
	Fstype     string  `json:"fstype"`
	SizeBytes  float64 `json:"sizeBytes"`
	AvailBytes float64 `json:"availBytes"`
	// UsedPercent follows df: used / (used + available), so the blocks
	// reserved for root do not count as free.
	UsedPercent float64 `json:"usedPercent"`
	ReadOnly    bool    `json:"readOnly,omitempty"`
}

// TempReading is one temperature sensor.
type TempReading struct {
	Chip string `json:"chip"`
	// ChipName is the human-readable chip name (node_hwmon_chip_names: coretemp, i350bb ...), when the host gives one.
	ChipName string   `json:"chipName,omitempty"`
	Sensor   string   `json:"sensor"`
	Label    string   `json:"label,omitempty"`
	Celsius  float64  `json:"celsius"`
	CritC    *float64 `json:"critCelsius,omitempty"`
	MaxC     *float64 `json:"maxCelsius,omitempty"`
	CritFlag bool     `json:"critAlarm,omitempty"`
}

// TempView summarises the temperature sensors.
type TempView struct {
	Sensors int `json:"sensors"`
	// Hottest is nil when the host reports no temperature. It is the hottest of ALL sensors (a NIC or a power supply
	// included): the overheat condition judges those too.
	Hottest *TempReading `json:"hottest,omitempty"`
	// CPU is the hottest sensor of the CPU chips (coretemp, k10temp, zenpower, cpu_thermal); nil when the host reports
	// none. It is what an operator means by "the CPU temperature"; it does not replace Hottest.
	CPU *TempReading `json:"cpu,omitempty"`
	// Top lists the hottest sensors, at most TopTemps.
	Top []TempReading `json:"top,omitempty"`
}

// TopTemps is how many sensors TempView.Top lists.
const TopTemps = 6

// TimeSyncView is the clock state of the host. The clock skew against the
// monitor is stored on the vDCM row and added by the API.
type TimeSyncView struct {
	// Synced is the kernel's synchronisation flag (node_timex_sync_status);
	// nil when the host does not expose it.
	Synced                *bool    `json:"synced,omitempty"`
	EstimatedErrorSeconds *float64 `json:"estimatedErrorSeconds,omitempty"`
	MaxErrorSeconds       *float64 `json:"maxErrorSeconds,omitempty"`
	// ChronyOffsetSeconds is the offset of the time source with the largest
	// absolute offset; nil when the host exposes no chrony metrics.
	ChronyOffsetSeconds *float64     `json:"chronyOffsetSeconds,omitempty"`
	Sources             []TimeSource `json:"sources,omitempty"`
}

// TimeSource is the chrony offset per remote time source.
type TimeSource struct {
	RemoteIP      string  `json:"remoteIp"`
	OffsetSeconds float64 `json:"offsetSeconds"`
}

// MemoryErrors are the EDAC counters since boot, summed over controllers.
type MemoryErrors struct {
	Correctable   float64 `json:"correctable"`
	Uncorrectable float64 `json:"uncorrectable"`
}

// InterfaceView is one network interface (GET /vdcms/{id}/interfaces).
type InterfaceView struct {
	Name string `json:"name"`
	// State is up, down or unknown (operstate of the kernel).
	State string `json:"state"`
	// Kind is physical, bond or virtual.
	Kind string `json:"kind"`
	// Role is master (a bond), member (enslaved to a bond) or standalone.
	Role string `json:"role"`
	// Bond names the bond a member belongs to; empty for others, and for a
	// member of a host with several bonds (the membership is not exposed).
	Bond      string `json:"bond,omitempty"`
	SpeedMbps *int   `json:"speedMbps,omitempty"`
	Duplex    string `json:"duplex,omitempty"`
	MAC       string `json:"mac,omitempty"`
	MTU       *int   `json:"mtu,omitempty"`
	Carrier   *bool  `json:"carrier,omitempty"`

	CarrierChanges float64 `json:"carrierChanges"`
	RxBytes        float64 `json:"rxBytes"`
	TxBytes        float64 `json:"txBytes"`
	RxErrors       float64 `json:"rxErrors"`
	TxErrors       float64 `json:"txErrors"`
	RxDrops        float64 `json:"rxDrops"`
	TxDrops        float64 `json:"txDrops"`

	// Rates are per second over the last scrape interval; nil until two
	// scrapes have been seen or after a counter reset.
	RxBps         *float64 `json:"rxBps,omitempty"`
	TxBps         *float64 `json:"txBps,omitempty"`
	RxErrorsPerS  *float64 `json:"rxErrorsPerS,omitempty"`
	TxErrorsPerS  *float64 `json:"txErrorsPerS,omitempty"`
	RxDropsPerS   *float64 `json:"rxDropsPerS,omitempty"`
	TxDropsPerS   *float64 `json:"txDropsPerS,omitempty"`
	CarrierPerMin *float64 `json:"carrierChangesPerMin,omitempty"`
}

// BondView is one bonding interface.
type BondView struct {
	Name       string   `json:"name"`
	Active     int      `json:"activeMembers"`
	Configured int      `json:"configuredMembers"`
	Degraded   bool     `json:"degraded"`
	Members    []string `json:"members,omitempty"`
	// MembersDown lists the members whose interface is not up.
	MembersDown []string `json:"membersDown,omitempty"`
}

// InterfacesView is the interface part of the summary.
type InterfacesView struct {
	ObservedAt time.Time       `json:"observedAt"`
	Interfaces []InterfaceView `json:"interfaces"`
	Bonds      []BondView      `json:"bonds"`
}

// ProcessRow is one process group of the host's process table.
type ProcessRow struct {
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Threads int    `json:"threads"`
	// Running is false for a group that was seen before and is missing now.
	Running  bool    `json:"running"`
	RSSBytes float64 `json:"rssBytes"`
	VMSBytes float64 `json:"vmsBytes"`
	// CPUSeconds is user plus system CPU time as the host exposes it
	// (cumulative; the unit of the exposed counter is not documented, and the
	// values are not seconds of one CPU, see docs/API_SPEC.md).
	CPUSeconds float64 `json:"cpuTime"`
	// CPURate is the increase of CPUSeconds per second over the last scrape
	// interval; nil until two scrapes have been seen or after a reset.
	CPURate *float64 `json:"cpuRate,omitempty"`
	// Core marks the processes of the vDCM application itself (DCM_*); only
	// their restarts and absence raise alarms.
	Core bool `json:"core"`
	// UpSince is when the monitor saw this instance start, or, if it never
	// did, when it first saw it running (UpSinceExact is then false). The
	// host exposes no process start time.
	UpSince      *time.Time `json:"upSince,omitempty"`
	UpSinceExact bool       `json:"upSinceExact"`
	StoppedAt    *time.Time `json:"stoppedAt,omitempty"`
	// LastRestartAt, Restarts24h and Restarts7d are filled by the API from
	// the event table.
	LastRestartAt *time.Time `json:"lastRestartAt,omitempty"`
	Restarts24h   int        `json:"restarts24h"`
	Restarts7d    int        `json:"restarts7d"`
}

// ProcessesView is the process part of the summary.
type ProcessesView struct {
	ObservedAt time.Time    `json:"observedAt"`
	Processes  []ProcessRow `json:"processes"`
}

// Event is something that happened on the host.
type Event struct {
	ID      int64          `json:"id,omitempty"`
	At      time.Time      `json:"at"`
	Kind    string         `json:"kind"`
	Subject string         `json:"subject,omitempty"`
	Detail  map[string]any `json:"detail,omitempty"`
}

// Event kinds.
const (
	EventProcessRestart = "process_restart"
	EventProcessStopped = "process_stopped"
	EventReboot         = "reboot"
)

// Snapshot is everything one host scrape yields before the process tracker
// has been applied; it is what the Recorder keeps and stores.
type Snapshot struct {
	Host       HostView       `json:"host"`
	Interfaces InterfacesView `json:"interfaces"`
	Processes  ProcessesView  `json:"processes"`
}

// ---- REST side ----------------------------------------------------------------

// PortView is the runtime state of one data port (Xgress/Status).
type PortView struct {
	Interface string `json:"interface"`
	Number    int    `json:"number"`
	Name      string `json:"name"`
	Streaming string `json:"streaming"`
	LinkLoss  bool   `json:"linkLoss"`
}

// ProxyView is one conditional-access proxy and the state of its connections.
type ProxyView struct {
	Kind        string           `json:"kind"`
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Type        string           `json:"type,omitempty"`
	State       string           `json:"state,omitempty"`
	Connections []ProxyConnected `json:"connections,omitempty"`
	// Connected is true when no connection is down. A proxy without any
	// connection reports its own State.
	Connected bool `json:"connected"`
}

// ProxyConnected is one connection of a proxy.
type ProxyConnected struct {
	Addr  string `json:"addr"`
	State string `json:"state"`
}

// PackagerAlarm is a packager flagged by vdcm_packager_status_gauge
// (Pkg_Alarmed): the label is a channel, so it is shown as reported.
type PackagerAlarm struct {
	Name      string `json:"name"`
	Alarmed   bool   `json:"alarmed"`
	EntityID  string `json:"entityId,omitempty"`
	EntityRef string `json:"entityName,omitempty"`
}

// ProcessingStatus is the status of one processing service or packager
// (GET .../{id}/Status).
type ProcessingStatus struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	// Family is abr, linear_transcode, linear_encode, decode or packager.
	Family           string `json:"family"`
	InputPresent     *bool  `json:"inputPresent,omitempty"`
	ProcessingActive *bool  `json:"processingActive,omitempty"`
	ServiceLoss      *bool  `json:"serviceLoss,omitempty"`
	InBackup         *bool  `json:"serviceInBackup,omitempty"`
	InAlarm          *bool  `json:"serviceInAlarm,omitempty"`
	// Publish is the state of each packager format ("Enabled", "Disabled").
	Publish []FormatPublish `json:"publish,omitempty"`
	// At is when the status was read.
	At time.Time `json:"at"`
	// Error is why the status could not be read.
	Error string `json:"error,omitempty"`
}

// FormatPublish is the publish state of one packager format.
type FormatPublish struct {
	Format  string `json:"format"`
	Publish string `json:"publish"`
}

// AppView is the device's own application status (GET /vdcms/{id}/application).
type AppView struct {
	ObservedAt time.Time `json:"observedAt"`
	// Node is the activation state of the node.
	Node *NodeView `json:"node,omitempty"`
	// Xgress is the I/O application; nil when the call failed.
	Xgress *AppPart `json:"xgress,omitempty"`
	// VMFP is the processing application.
	VMFP    *AppPart    `json:"vmfp,omitempty"`
	Ports   []PortView  `json:"ports,omitempty"`
	Proxies []ProxyView `json:"proxies,omitempty"`
	// Packagers are the packager flags of the service metrics.
	Packagers []PackagerAlarm `json:"packagers,omitempty"`
	// Processing is the status of the processing services and packagers
	// (docs/TASKS.md M3-07); ProcessingPolled says when it was last read.
	Processing       []ProcessingStatus `json:"processing,omitempty"`
	ProcessingPolled *time.Time         `json:"processingPolledAt,omitempty"`
	Warnings         []string           `json:"warnings,omitempty"`
}

// NodeView is Node/Status.
type NodeView struct {
	Active                bool   `json:"active"`
	ActiveState           string `json:"activeState"`
	ActiveForSeconds      int64  `json:"activeForSeconds"`
	OperationalFailure    bool   `json:"operationalFailure"`
	OperationalFailureNow bool   `json:"operationalFailureNow"`
}

// AppPart is the status of one application of the device.
type AppPart struct {
	OperationalFailure bool `json:"operationalFailure"`
}

// LicenceView is the licence status (GET /vdcms/{id}/licences).
type LicenceView struct {
	ObservedAt    time.Time `json:"observedAt"`
	Mode          string    `json:"mode,omitempty"`
	State         string    `json:"state,omitempty"`
	Type          string    `json:"type,omitempty"`
	ServerID      string    `json:"serverId,omitempty"`
	ServerVersion string    `json:"serverVersion,omitempty"`
	HostID        string    `json:"hostId,omitempty"`
	DeployMode    string    `json:"deployMode,omitempty"`
	// ExpiresInSeconds is the time to the end of the licence file (negative
	// after expiry); nil when it does not apply (perpetual).
	ExpiresInSeconds *int64 `json:"expiresInSeconds,omitempty"`
	// ExpiresAt is ObservedAt plus ExpiresInSeconds.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// ExpiringSoon is true within ExpiryWarning of the end, or past it.
	ExpiringSoon bool `json:"expiringSoon"`
	// EvalSecondsLeft is state.evalPeriodLeft (seconds; for a managed licence
	// the meaning in the authorized state is not documented).
	EvalSecondsLeft *int64 `json:"evalSecondsLeft,omitempty"`
	OOCSecondsLeft  *int64 `json:"oocSecondsLeft,omitempty"`
	// Functions are the licensed functions: Count is the number of licences
	// of the function, Entitlement the units they grant. The device reports
	// no capacity beyond that (entitlementCountAvailable is 0 on every lab
	// device), so there is no "used of total" figure.
	Functions []LicenceFunction `json:"functions"`
	Warnings  []string          `json:"warnings,omitempty"`
}

// LicenceFunction is one licensed function.
type LicenceFunction struct {
	Name        string `json:"name"`
	Tag         string `json:"tag"`
	Count       int64  `json:"count"`
	Entitlement int64  `json:"entitlement"`
	Available   int64  `json:"available"`
}

// Reason is one thing that makes a vDCM WARNING or ALARM.
type Reason struct {
	// Level is ALARM, WARNING or UNKNOWN: the health state the reason causes.
	Level string `json:"level"`
	// Kind is reachability, alarm or state.
	Kind string `json:"kind"`
	Text string `json:"text"`
	// AlarmID is set for kind alarm.
	AlarmID  string     `json:"alarmId,omitempty"`
	Severity string     `json:"severity,omitempty"`
	Since    *time.Time `json:"since,omitempty"`
}

// SlowView holds the facts that are read once an hour: the licence and the
// time synchronisation of the device (SlowFacts).
type SlowView struct {
	ObservedAt time.Time     `json:"observedAt"`
	Licence    *LicenceView  `json:"licence,omitempty"`
	TimeSync   *RestTimeSync `json:"timeSync,omitempty"`
	Warnings   []string      `json:"warnings,omitempty"`
}

// RestTimeSync is the device's own time-synchronisation report
// (AppSettings/Node/TimeSyncStatus).
type RestTimeSync struct {
	Type    string           `json:"type"`
	Servers []RestTimeServer `json:"servers"`
}

// RestTimeServer is one time source of the chrony table.
type RestTimeServer struct {
	Server        string   `json:"server"`
	Selected      bool     `json:"selected"`
	Stratum       string   `json:"stratum,omitempty"`
	Reach         string   `json:"reach,omitempty"`
	Offset        string   `json:"offset,omitempty"`
	OffsetSeconds *float64 `json:"offsetSeconds,omitempty"`
}
