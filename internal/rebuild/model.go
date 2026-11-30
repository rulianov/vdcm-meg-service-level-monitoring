// Package rebuild is the Admin action "rebuild discovery, services and paths" (docs/DESIGN_REBUILD_DISCOVERY.md).
//
// It is NOT a wipe. A wipe would give every service a new ID and with it lose what hangs off the old IDs (alarm impact, incident
// links and path snapshots, SLA days, path history, service masks, bookmarks) while gaining nothing: paths are a pure function of the
// stored inventory and are recomputed every 30 s anyway, and the correlation engine matches the services it computes to the stored
// ones by their members. What a running installation has that a fresh one does not is (1) an inventory as old as the last discovery
// of each device and (2) groupings that the engine's sticky rules keep because the stored services already hold them (the sticky
// pairing of a linked stream, the sticky name twin, the sticky same-programme leg join). The rebuild therefore:
//
//  1. saves a snapshot point (every live service with its members, name, anchor, identity and latest path version);
//  2. optionally reads every enabled device again (the normal discovery: GET requests only, nothing is written to a device);
//  3. runs the service Syncer of every device;
//  4. forms the services again, optionally as a fresh installation would (correlation.FreshRun: the sticky rules forgotten,
//     IDs kept where members overlap), then lets the Syncers and the engine settle;
//  5. recomputes every path (a new version only where the graph changed);
//  6. verifies that nothing is left that a fresh computation would do differently.
//
// User-made settings (operator names, tags, masks, silences, maintenance windows, notification rules, programme overrides, link
// decisions) are never deleted; a service that is retired by step 4 forwards its masks, silences and windows and carries its tags,
// as every retirement of the engine does. Every run is preceded by a dry run that computes the same steps inside a transaction that
// is rolled back, and must be confirmed with the digest of that dry run and the exact confirmation text.
package rebuild

import "time"

// Options of a rebuild.
type Options struct {
	// Rediscover reads every enabled device again before anything is computed (read-only on the devices).
	Rediscover bool `json:"rediscover"`
	// Regroup forms the services as a fresh installation would from the same inventory (correlation.FreshRun) instead of the
	// regular round, which keeps the groupings its sticky rules hold.
	Regroup bool `json:"regroup"`
}

// Plan is the dry run: what a rebuild with the options would change, computed on the stored inventory and written nowhere.
type Plan struct {
	Options    Options   `json:"options"`
	ComputedAt time.Time `json:"computedAt"`
	// Model is the redundancy model in force.
	Model string `json:"model"`
	// Digest identifies the service changes of this plan; a run sends it back and is refused when the plan changed since.
	Digest string `json:"digest"`
	// ConfirmWith is the exact text a run must send as confirm.
	ConfirmWith string       `json:"confirmWith"`
	Inventory   Inventory    `json:"inventory"`
	Services    ServicesPlan `json:"services"`
	Paths       PathsPlan    `json:"paths"`
	// Kept are the user-made settings: none is deleted by a rebuild.
	Kept []Count `json:"kept"`
	// History is what hangs off the service IDs: kept by a rebuild (the IDs stay), lost by a wipe (the reason none is offered).
	History []Count `json:"history"`
	// Notes say what the dry run cannot know (a rediscovery reads the devices only when it runs).
	Notes []string `json:"notes"`
	// Running is the run in progress, if any: a new one cannot start until it ends.
	Running *JobSummary `json:"running"`
}

// Inventory is the stored state the plan was computed on.
type Inventory struct {
	Devices         int        `json:"devices"`
	DevicesEnabled  int        `json:"devicesEnabled"`
	Entities        int        `json:"entities"`
	ServicesLive    int        `json:"servicesLive"`
	ServicesRetired int        `json:"servicesRetired"`
	PathVersions    int        `json:"pathVersions"`
	OldestDiscovery *time.Time `json:"oldestDiscovery"` // the least recent discovery of an enabled device (nil: one never was)
	NewestDiscovery *time.Time `json:"newestDiscovery"`
}

// Causes of a service change.
const (
	// CausePending: the regular round of the engine would make this change too (it has not run since the inventory changed).
	CausePending = "pending"
	// CauseHistory: only a fresh computation makes it: the stored grouping is kept by a sticky rule of the engine.
	CauseHistory = "history"
)

// ServicesPlan is what the plan does to the services.
type ServicesPlan struct {
	Live      int             `json:"live"`      // live services now
	After     int             `json:"after"`     // live services after the rebuild
	Unchanged int             `json:"unchanged"` // live services that keep their ID, members and name
	Changed   []ServiceChange `json:"changed"`   // keep their ID; members or name change
	Created   []NewService    `json:"created"`   // a new ID
	Retired   []RetiredRef    `json:"retired"`   // retired; their history stays under their ID
	// ForwardsMoved counts the masks, silences and maintenance windows that follow a retired service to its successor.
	ForwardsMoved int `json:"forwardsMoved"`
}

// ServiceRef names a service.
type ServiceRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ServiceChange is a service that keeps its ID and changes.
type ServiceChange struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	NewName string   `json:"newName,omitempty"`
	Added   int      `json:"added"`
	Removed int      `json:"removed"`
	Devices []string `json:"devices"`
	Cause   string   `json:"cause"`
}

// NewService is a service the rebuild creates.
type NewService struct {
	Name    string       `json:"name"`
	Members int          `json:"members"`
	Devices []string     `json:"devices"`
	From    []ServiceRef `json:"from"` // the live services it takes members from
	Cause   string       `json:"cause"`
}

// RetiredRef is a service the rebuild retires.
type RetiredRef struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	ForwardTo *ServiceRef `json:"forwardTo"`
	Cause     string      `json:"cause"`
}

// PathsPlan is what the plan does to the stored paths.
type PathsPlan struct {
	Services  int       `json:"services"`  // live services after the grouping step
	Unchanged int       `json:"unchanged"` // their latest version stays
	Empty     int       `json:"empty"`     // no stage: nothing is stored
	New       []PathRef `json:"new"`       // get a new version
}

// PathRef is a service whose path gets a new version.
type PathRef struct {
	ServiceID string `json:"serviceId"` // "" for a service the rebuild creates
	Name      string `json:"name"`
	Version   int    `json:"version"` // the latest stored version (0: none)
}

// Count is one line of the kept and history lists.
type Count struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// Job states.
const (
	StateRunning     = "running"
	StateDone        = "done"
	StateFailed      = "failed"
	StateInterrupted = "interrupted"
)

// Step states.
const (
	StepPending = "pending"
	StepRunning = "running"
	StepDone    = "done"
	StepSkipped = "skipped"
	StepFailed  = "failed"
)

// Step ids, in the order they run.
const (
	StepSnapshot = "snapshot"
	StepDiscover = "discover"
	StepSync     = "sync"
	StepGroup    = "group"
	StepPaths    = "paths"
	StepVerify   = "verify"
)

// Step is one step of a run as the UI shows it.
type Step struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	State      string     `json:"state"`
	Detail     string     `json:"detail"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
}

// JobSummary is a run as the list shows it.
type JobSummary struct {
	ID          string     `json:"id"`
	State       string     `json:"state"`
	RequestedBy string     `json:"requestedBy"`
	Options     Options    `json:"options"`
	StartedAt   time.Time  `json:"startedAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
	Error       string     `json:"error"`
}

// Job is one run with its steps and result.
type Job struct {
	JobSummary
	// Plan is the summary of the dry run that was confirmed.
	Plan PlanSummary `json:"plan"`
	// Steps are the steps of the run.
	Steps []Step `json:"steps"`
	// Result is what the run did (nil until it ended).
	Result *Result `json:"result"`
	// HasSnapshot says whether the snapshot point was saved (GET .../snapshot downloads it).
	HasSnapshot bool `json:"hasSnapshot"`
}

// PlanSummary is the part of the confirmed dry run kept with the run.
type PlanSummary struct {
	Digest        string `json:"digest"`
	ServicesLive  int    `json:"servicesLive"`
	Changed       int    `json:"changed"`
	Created       int    `json:"created"`
	Retired       int    `json:"retired"`
	PathsNew      int    `json:"pathsNew"`
	ForwardsMoved int    `json:"forwardsMoved"`
}

// Result is what a run did.
type Result struct {
	Devices        int `json:"devices"`        // enabled devices
	Discovered     int `json:"discovered"`     // read again
	DiscoverFailed int `json:"discoverFailed"` // could not be read (the stored inventory was used)
	// ServicesCreated, Updated and Retired count the writes of the Syncers and the engine.
	ServicesCreated int `json:"servicesCreated"`
	ServicesUpdated int `json:"servicesUpdated"`
	ServicesRetired int `json:"servicesRetired"`
	ForwardsMoved   int `json:"forwardsMoved"`
	PathsNew        int `json:"pathsNew"`
	PathsUnchanged  int `json:"pathsUnchanged"`
	// Remaining is what a fresh computation would still change after the run (0: the installation is what a fresh one computes).
	Remaining int `json:"remaining"`
	// Settled is false when a further round of the engines still wrote something (a fight between two writers).
	Settled bool `json:"settled"`
}

// Snapshot is the snapshot point of a run.
type Snapshot struct {
	TakenAt  time.Time         `json:"takenAt"`
	Model    string            `json:"model"`
	Services []SnapshotService `json:"services"`
}

// SnapshotService is one live service as it was before the run.
type SnapshotService struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	NameSource         string            `json:"nameSource"`
	Anchor             string            `json:"anchor"`
	ChannelID          string            `json:"channelId"`
	Functions          []string          `json:"functions"`
	Tags               []string          `json:"tags"`
	IdentityBasis      *string           `json:"identityBasis"`
	IdentityConfidence *float32          `json:"identityConfidence"`
	IdentityReason     *string           `json:"identityReason"`
	CreatedAt          time.Time         `json:"createdAt"`
	Members            map[string]string `json:"members"` // entity id -> role
	PathVersion        int               `json:"pathVersion"`
}
