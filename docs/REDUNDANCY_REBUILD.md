# Redundancy rebuild: contracts, work-package briefs, waves, collisions

**Status: built; every switch is off by default; not deployed.** All work packages are built and tested, WP9 (the wiring in `cmd/vdcm-monitor/redundancy.go`, the dry run `cmd/corrplan`, [`REDUNDANCY_ROLLOUT.md`](REDUNDANCY_ROLLOUT.md)) is the last one. The simulator scenarios of WP9 still wait for a simulator that does not exist yet (`docs/TEST_PLAN.md` §5.6b). The setting `redundancy_model` stays `legacy` until the owner approves the dry-run diff.

> **Superseded in part by `docs/REDUNDANCY_DELTAS.md`: read both; the DELTAS file wins.** Its section 2 changes the wave-0 contracts (A.1 to A.8) literally, its section 6.3 adds to the briefs of section C, and the rule text of A.3 below is the rule text of its section 2.2.

This note extends my earlier design note. Tags: [V] means I read it in code or data this session; [A] means assumed.

**Corrections to the earlier note, and how your decisions are applied**
- **Bitrate does not churn the hash.** [V] `path/input.go` says the loader leaves `Input.Bitrate` empty. What churns the hash is `health`, `alarmCount`, `rootCause`, `affectedBy` and `VDCM.reachable`. All of these are in `path.Hash`, which hashes the whole graph. `Hop.Active` and `Node.Active` also depend on reachability. They stay in the hash because they are topology (who carries) and drive `hop` rows and SLA failovers.
- **No `activeLeg` field on the stored group.** The active set is derived from `Leg.Active` (`*bool`), so a group has one source of truth.
- **The fast loop writes only `redundancy_leg`.** It does not write `entity_edge`. The legacy model is therefore untouched, and the groups model reads legs only from the group tables.
- **Q4.** No Syncer reduction now. WP8 does the Reconcile veto and the anchor change only. A single writer stays on the "later" list.
- **Q8.** The regression guard compares ALL live services before and after, in shadow mode and in the dry run (`cmd/corrplan`).
- **Q3.** Programme identity is by name and SID. A hook stays in the model: `redgroup.Leg.Programme` and the unused `correlation_override` type `backup_of` are reserved. Nothing declares destinations (Q9).

---

# A. Contracts

## A.0 Packages

| Package | Role | Imports |
|---|---|---|
| `internal/redgroup` (NEW, stdlib only) | shared value types, pure rules, shadow record type. No DB. | only the Go standard library |
| `internal/redstore` (NEW) | PostgreSQL store, discovery conversion, fast loop | `redgroup`, `adapter/vdcm`, pgx, collector |
| `internal/adapter/vdcm` | C1 types, built by the adapter | `redgroup` |

`internal/redgroup` must never import path, redundancy or service. That would create a cycle: `redundancy` already imports `path`. It is the shared leaf for the other packages.

## A.1 C1: adapter model (file `internal/adapter/vdcm/groups.go`, WP1)

```go
package vdcm

import "vdcm-monitor/internal/redgroup"

// GroupLeg is one leg of a Group as the device reports it.
type GroupLeg struct {
	// Entity is what the leg points at, resolved by the inventory's rules (resolveUpstream): a Source for TS
	// legs and merge/URL legs, an InputService, Profile or processing-service Ref for alternates (a descrambled
	// service is mapped to its InputService, as the edges do). The zero Ref means "not resolved" (fast loop, or an
	// ID the inventory does not know); such a leg is matched by RawID.
	Entity Ref
	// RawID is the identifier the device gave (sourceServiceId, backupServiceId, mergedServiceId, mergedBackupServiceId,
	// a Sources/Backup id). Never empty for a leg read from a device.
	RawID string
	// Sub is "" for an entity leg, "backup_socket" (input_merge/out_merge second socket),
	// "url:main" | "url:backup" | "url:secondary_main" | "url:secondary_backup" (input_url: only a URL that is set and not
	// a duplicate of an earlier one is a leg; Name is the masked URL).
	Sub  string
	Role redgroup.Role
	// Index: TS legs: 0 main, k = the device's backup index (1-based). Alternate legs (main|alternate): position i in
	// alternateSources[]. Backup legs: 1-based ordinal among the backups of their parent. Merged legs: position among mergedServices.
	Index int
	// Parent is the position in Group.Legs of the leg this one backs up or belongs to; -1 none.
	Parent int
	// AlternateID is alternateSourceId; -1 when the device gave none.
	AlternateID int
	Name        string // alternateSourceName, "" when none
	// Active is the device's statement (activeState Active/Inactive; for TS groups activeBackupTS == Index).
	// nil when the device says nothing.
	Active *bool
	State  string // the raw activeState text, "" when none
}

// Group is a redundancy group of one device.
type Group struct {
	Owner     Ref // the protected entity: Source (input_*), ProcessingService, OutputService, OutputTS (out_merge)
	Level     redgroup.Level
	Selection redgroup.Selection
	Policy    redgroup.Policy
	Legs      []GroupLeg // main first; at least 2 (a group with one leg is never emitted)
}
```

**Additions to existing types (same file, WP1):**
- `Inventory.Groups []Group`.
- `Inventory.GroupsComplete bool`. It is true only when `Sources`, `Sources/Backup`, both `BulkAlternates`, `OutputServiceRoutings` and `InputServices` were read in full this cycle. Otherwise it is false, and the store must not delete anything.
- `RedundancyState.Groups []Group` and `RedundancyState.GroupsComplete bool`. They are built by `Client.Redundancy` from its three bulk calls. Only `input_ts`, `svc_alternate` and `out_alternate` are produced there, with `Entity` zero and `RawID` set.
- Function `func (c *Client) RedundancyGroups(ctx) ([]Group, bool, error)` is not needed. Use `Redundancy`.

**Rules:**
1. Order is deterministic: Groups sorted by `(Level, Owner.String())`. Legs: pos 0 is main; then TS legs by backup index; for alternates, each `alternateSources[i]` leg is followed by its `backupServices`, then its `mergedServices` and their backups.
2. Zero values:
   - `Policy.Mode == ""` means the device did not say.
   - `Policy.Activation == ""` means unknown.
   - Nil delay pointers mean unknown.
   - `Leg.Active == nil` means unknown.
3. Main for a processing owner is `b.mainInput` or position 0. For an output owner it is the routed upstream or position 0. This is the existing logic of `linkAlternates` / `linkOutputAlternates`.
4. The existing edges and attrs stay exactly as they are today (the legacy model keeps working).
5. **One change to existing attrs.** In `addTSBackup`, delete `tsBackupMode` and `activeBackupTS` from the attrs of an entity that gets `backupOf`. They are that source's own unused default. [V: `a620446a` says `NonRevertive` while the edge says `Floating`.] This changes the content hash of those backup sources once, which gives one `config_change` event each. This is accepted and must be noted in the report.
6. `input_merge`:
   - Owner is a Source.
   - Emitted when `srtSettings.hitlessMerge == Enabled` (and the XGRESS `hitlessMerge.mode` form).
   - Legs: `main` with `Sub ""`; `backup` with `Sub "backup_socket"`.
   - Selection is `merge`.
   - `out_merge`:
     - Owner is an OutputTS.
     - Emitted when `dualStreaming == Enabled`.
     - Same legs.
     - Selection is `merge`.
7. `input_url`:
   - Owner is a Source whose HTTP `backupUrl`, `secondaryMainUrl` or `secondaryBackupUrl` is set (not RTMP).
   - Legs: one per distinct URL that is set, in the order `url:main` (`ABR_Url`), `url:backup`, `url:secondary_main`, `url:secondary_backup`. The first leg is the main, the others its backups (Parent 0, Index 1..). A URL that is empty, or the same URL as an earlier one (normalised: case, default port, user information, trailing slash, fragment; the query counts), is not a leg. Fewer than two legs is no group. At most four.
   - `GroupLeg.Name` is the URL as it may be shown (`displayURL`: no user information, no fragment, every query value masked, keys kept: `?token=***&sig=***`). The real URL is in no group field. (Name is part of `redstore.ContentHash`, so the first discovery after this change rewrites the stored `input_url` groups once.)
   - Selection is `select`, `Active` nil.
   - [A] There is no REST statement of which URL is active, and every leg points at the same Source entity, so the health of the legs is one health. The group is therefore **passive**: it is never evaluated (`redgroup.Level.Evaluated` is false: `Evaluate` returns no state, no consumer puts a state on it), raises no alarm (no `running_on_backup`, `redundancy_lost`, `redundancy_degraded`, `redundancy_exhausted` or `redundancy_state_unknown`; the reconcile of the engine clears any that an earlier version raised), is drawn with every leg `active: false`, and never feeds `service.protected`, the incident impact or the OnAir/status/backups of the protection view. The protection view only counts the configured URLs (`redundancy.urls {configured, of: 4}`): a service whose only layer is this group is `protected` (3 backups, no onAir) with four distinct URLs and `none` with fewer.
   - The `url` attribute of the source is masked the same way (a signed CDN URL keeps its token in the query).
8. Policy for `input_ts`: `Mode` from `tsBackupMode`, `Activation` from `backupActivationMode`, delays from `delayMainToBackup` / `delayBackupToMain`. Policy for `svc_alternate` / `out_alternate`: from `processing.serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}` (owner processing service) or, for `out_alternate`, the output service's own `serviceBackup` (same fields; read from `GET /api/v2/OutputServices`, a separate setting that is not the processing service's, only for a group with a backup service). Absent means unknown.
9. Lab expectation (VERIFIED data, used as the golden):

| Group | Owner | Legs |
|---|---|---|
| input_ts | 3c67f8ad | main 3c67f8ad (Active=true); backup 2aa85af3, Index 1 (Active=false). Policy Floating, Always, 0 / 10. |
| svc_alternate | processing d2232363 | main input service `73f8b692` The Gold Plaza (Active=true); backup `1234f57e` Jackpot, Parent 0, Index 1 (Active=false). Policy NonRevertive, 0 / 10. |
| out_alternate | output service 478f53c0 | main processing service `31f3187a` (Active=true); backup `6703f434` Soccer input service (Active=false), Parent 0. |

## A.2 Shared value types (file `internal/redgroup/types.go`, frozen contract, WP9 wave 0)

```go
package redgroup

import (
	"strings"
	"time"
)

type Level string

const (
	LevelInputTS      Level = "input_ts"
	LevelInputMerge   Level = "input_merge"
	LevelInputURL     Level = "input_url"
	LevelSvcAlternate Level = "svc_alternate"
	LevelOutAlternate Level = "out_alternate"
	LevelOutMerge     Level = "out_merge"
	// LevelDevice appears only in served paths (HA stages); it is never stored in redundancy_group.
	LevelDevice Level = "device"
)

func (l Level) Valid() bool { /* the six stored levels */ }

// RelationKind is the kind of service relation this level can create: "ts_backup", "svc_alternate",
// "out_alternate"; "" for levels that never create one.
func (l Level) RelationKind() string

type Selection string

const (
	SelectionSelect Selection = "select" // the device picks one leg
	SelectionMerge  Selection = "merge"  // all legs carry (hitless merge, dual streaming)
)

type Role string

const (
	RoleMain      Role = "main"
	RoleBackup    Role = "backup"
	RoleAlternate Role = "alternate"
	RoleMerged    Role = "merged"
)

// IdleStandbyIsNormalWhenAuto is the Q2 switch. [A: verify against reference/vdcm_api_doc.html that
// backupActivationMode "Auto" means the backup is not received until needed.] false makes an idle standby
// count as lost whatever the activation mode says.
const IdleStandbyIsNormalWhenAuto = true

// Policy is how the device switches. Zero value: everything unknown.
type Policy struct {
	Mode               string `json:"mode,omitempty"`       // Revertive | NonRevertive | Floating | Mixed, as the device says
	Activation         string `json:"activation,omitempty"` // Always | Auto
	DelayMainToBackupS *int   `json:"delayMainToBackupS,omitempty"`
	DelayBackupToMainS *int   `json:"delayBackupToMainS,omitempty"`
}

// OnBackupIsAbnormal is the Q1 rule, in one place. Floating and NonRevertive stay on the leg they switched to, so
// "on the former backup" is normal there; every other mode, including "" and Mixed, reverts to main, so being on a
// backup is abnormal until it does.
func (p Policy) OnBackupIsAbnormal() bool {
	return !(strings.EqualFold(p.Mode, "Floating") || strings.EqualFold(p.Mode, "NonRevertive"))
}

// StandbyMayBeIdle is the Q2 rule: a standby that receives nothing is expected when activation is Auto.
func (p Policy) StandbyMayBeIdle() bool {
	return IdleStandbyIsNormalWhenAuto && strings.EqualFold(p.Activation, "Auto")
}

// Leg is a leg of a stored group. Entities are entity IDs (uuid), not device native IDs.
type Leg struct {
	EntityID    string `json:"entityId"`
	RawID       string `json:"rawId,omitempty"`
	Sub         string `json:"sub,omitempty"`
	Role        Role   `json:"role"`
	Index       int    `json:"index"`
	Parent      *int   `json:"parent,omitempty"` // position in Group.Legs
	AlternateID *int   `json:"alternateId,omitempty"`
	Name        string `json:"name,omitempty"`
	Active      *bool  `json:"active,omitempty"`
	State       string `json:"state,omitempty"`
	// Programme is a hook for an operator declaration (Q3): "", "same" or "other". Nothing sets it today.
	Programme string `json:"programme,omitempty"`
}

// Group is a stored redundancy group (table redundancy_group + redundancy_leg).
type Group struct {
	ID            string    `json:"id"` // GroupID(OwnerEntityID, Level)
	VDCMID        string    `json:"vdcmId"`
	OwnerEntityID string    `json:"ownerEntityId"`
	Level         Level     `json:"level"`
	Selection     Selection `json:"selection"`
	Policy        Policy    `json:"policy"`
	Legs          []Leg     `json:"legs"` // main first
	ObservedAt    time.Time `json:"observedAt"`
}

func GroupID(ownerEntityID string, l Level) string { return ownerEntityID + ":" + string(l) }

// ActiveSet returns the positions whose Active is true, and whether any leg stated its activity.
func (g Group) ActiveSet() (pos []int, known bool)
```

## A.3 C5: state types and pure rules (types in `types.go`, rules in `rules.go`, WP5 owns `rules.go`)

```go
type LegHealth string

const (
	LegOK       LegHealth = "ok"
	LegDegraded LegHealth = "degraded" // reserved: counts as not lost
	LegLost     LegHealth = "lost"
	LegUnknown  LegHealth = "unknown"
)

type State string

const (
	StateOK             State = "ok"
	StateOnBackup       State = "on_backup"
	StateRedundancyLost State = "redundancy_lost"
	StateCarryingLost   State = "carrying_lost" // the carrying leg is lost, a healthy standby exists (a switch is due)
	StateBothLost       State = "both_lost"     // no leg is healthy
	StateUnknown        State = "unknown"
)

type LegState struct {
	Pos      int       `json:"pos"`
	EntityID string    `json:"entityId"`
	Sub      string    `json:"sub,omitempty"`
	Role     Role      `json:"role"`
	Health   LegHealth `json:"health"`
	Carrying bool      `json:"carrying"`
	Idle     bool      `json:"idle,omitempty"` // standby legitimately idle (StandbyMayBeIdle)
	Reasons  []string  `json:"reasons,omitempty"`
}

type GroupState struct {
	GroupID     string     `json:"groupId"`
	State       State      `json:"state"`
	Active      []int      `json:"active"`      // carrying positions; empty with ActiveKnown=false when unknown
	ActiveKnown bool       `json:"activeKnown"`
	Basis       string     `json:"basis"`       // "rest" | "gauge" | "inferred" | "merge"
	Conflict    bool       `json:"conflict,omitempty"`
	OnBackup    bool       `json:"onBackup"`    // a non-main leg carries (also when that is normal)
	Redundancy  bool       `json:"redundancyLost"` // fewer than 2 legs that are not lost
	Protected   bool       `json:"protected"`   // OnBackup && (policy abnormal || Redundancy): what service.protected counts
	Health      string     `json:"health"`      // OK | WARNING | ALARM | UNKNOWN, the group's advisory contribution
	Note        string     `json:"note,omitempty"` // e.g. "Floating: on the former backup, all legs healthy"
	Legs        []LegState `json:"legs"`
}

func (s GroupState) Leg(pos int) (LegState, bool)

// Facts about one leg, filled by the loader (WP5 facts.go). All live, none from the stored path.
type LegFacts struct {
	Reachable bool      // the leg endpoint's device answers
	Alarms    []string  // texts of open loss-family/equipment alarms bound to the leg endpoint or its source/service parent
	Loss      *bool     // gauge verdict: Input_TSLoss==1 | Input_Svc_Loss==1 | Input_Svc_Present==0 -> true; all present and fine -> false; no gauge -> nil
	FlagsAt   time.Time // entity_status.observed_at; zero when no gauge
}

type GroupFacts struct {
	Now        time.Time
	Group      Group
	Legs       []LegFacts // len == len(Group.Legs)
	InBackup   *bool      // Input_InBackup of the main source (input_ts) / Output_InBackup of the owner (out_alternate); nil none
	InBackupAt time.Time
}

const (
	RESTFreshFor       = 90 * time.Second // Group.ObservedAt older than this says nothing about now
	GaugeFreshFor      = 45 * time.Second
	ConflictAlarmAfter = 5 * time.Minute
)

type Active struct {
	Pos      []int
	Known    bool
	Basis    string
	Conflict bool
}

func ActiveLegs(g Group, f GroupFacts) Active
func LegHealthOf(g Group, pos int, lf LegFacts, carrying bool) (h LegHealth, idle bool, reasons []string)
func Evaluate(f GroupFacts) GroupState

type Impact string

const (
	ImpactService    Impact = "service"
	ImpactRedundancy Impact = "redundancy"
)

// LegImpact is the impact of an alarm on the endpoint of leg pos. Pure; WP6 calls it.
func LegImpact(g Group, st GroupState, pos int) Impact
```

**Rule text. Tests encode it. The rules must be exactly these.** (Replaced by the rule text of `docs/REDUNDANCY_DELTAS.md` section 2.2, which also adds the types `RoleVirtual`, `LegNA`, `StateSwitched`, `ImpactNone`, the new fields and the policy methods of 2.1; where the type block above differs, 2.1 wins.)

**Definitions.** A *root* is a leg with `Parent == nil` and a role in {main, alternate, virtual, merged}. The *chain* of a root is the root plus every leg of role `backup` whose Parent path ends at it. A TS group (`input_ts`) is one chain: the main root with every backup's `Parent` = 0 (WP1 sets that); an `input_url` group has the same shape but is never evaluated. A `merge`-selection group (`input_merge`, `out_merge`) has no chains: all legs carry.

**`ActiveLegs`:**
1. `merge`: all positions, Known, basis "merge".
2. Otherwise compute the REST active set `S` (`g.ActiveSet()`), freshness as before (`RESTFreshFor`), and the gauge boolean `InBackup` with freshness `InBackupFreshFor` (default `GaugeFreshFor`).
3. The *program root* P is the root of the highest-position leg in `S` among roots of role main, alternate or virtual. If both a root and one of its backups are marked Active, the deepest leg carries. If `S` is empty or stale: P = the main root, Known=false, basis "inferred".
4. Merged roots are always on air.
5. The gauge decides only whether chain(P) is in backup, with the conflict rule of A.3 applied inside chain(P): the boolean comes from the newer sample; REST names the leg; if the boolean is true and chain(P) has exactly one backup, that backup; otherwise Known=false.
6. `Active.Pos` = the carrying leg of chain(P) plus the carrying leg of every merged chain. The carrying leg of a chain is its deepest Active leg, else its root.

**`LegHealthOf(g, pos, lf, carrying)`:**
- Virtual leg, or an alternate chain not on air: `LegNA`.
- `lf.NodeInactive`: `LegNA` ("device is an inactive HA node").
- Not reachable: `lost`.
- Any `lf.Alarms`: `lost`.
- `lf.Loss == true`:
  - If the leg is not carrying, reachable, has no alarms, and **either** `lf.ReceiveState=="Inactive"` and (`g.Policy.Activation=="Auto"` or `lf.ReceiveMode=="Auto"`) **or** (`g.Policy.StandbyMayBeIdle(lf.Protocol)` and `lf.ReceiveState==""`): health `ok`, `idle=true`, reason "standby idle (activation Auto)". The switch `IdleStandbyIsNormalWhenAuto` governs both clauses.
  - Otherwise `lost`.
- `lf.Loss == false` and no alarms: `ok`.
- No gauge, no alarms: `unknown` when `FlagsAt` is zero, else `ok`.

**`Evaluate`:**
1. Compute Active and the chain set E = chain(P) plus the merged chains. Chains of non-program alternates are not evaluated (all legs `LegNA`).
2. For each chain in E with at least 2 legs run the select rules: let `notLost` = legs with health ok, degraded or unknown.
   - `both_lost`: every leg lost.
   - `carrying_lost`: the carrying leg is lost and not both_lost.
   - `on_backup`: the carrying leg is not the chain root.
   - `redundancy_lost`: `notLost < 2` and at least one lost.
   - else `ok`.
   - `unknown` if every leg is unknown.
3. A chain with a single leg is not a redundancy statement: it contributes `ok` and is never part of `both_lost` or `redundancy_exhausted`. A loss on it is the service's own loss and is raised by the leg's own alarm.
4. Group state = the worst of the chain states by precedence `both_lost > carrying_lost > redundancy_lost > on_backup > switched > unknown > ok`. `switched` applies when P is not the main root.
5. `OnBackup` = chain(P) carries a non-root leg (or Known=false in backup). `Fallback` = the carrying leg is `FallbackPos`. `Redundancy` = any evaluated chain with at least 2 legs has `notLost < 2`.
6. `Protected = OnBackup && (policy.OnBackupIsAbnormal(Fallback) || Redundancy)`. `Switched` is never protected.
7. `Health`:
   - `both_lost` → ALARM.
   - `carrying_lost`, `redundancy_lost` → WARNING.
   - `on_backup` → WARNING iff `Protected`, else OK with `Note`.
   - `switched` → OK with `Note` "program switched to alternate #n; a deliberate switch".
   - `unknown` → UNKNOWN.
8. **`Note` texts (exact):**
   - Floating: "Floating: running on backup #<i>; that is how this mode works."
   - NonRevertive: "NonRevertive: running on backup #<i>; it returns to the main only by a manual 'Revert to Main' (the DCM itself marks this state with an exclamation mark)."
   - Mixed regular: "Mixed: running on regular backup #<i>."
   - Mode not reported: "Redundancy mode not reported by the device: running on backup #<i>."
   - `carrying_lost`: "The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup."

**`LegImpact(g, st, pos)`:**
1. `ImpactNone` if the leg is `LegNA` and not carrying (idle alternate, virtual, inactive node).
2. `ImpactService` if the leg carries.
3. `ImpactService` if the leg is in a merged chain and has no other healthy leg in the chain.
4. Select: `ImpactService` if no other leg of its chain is `ok`, else `ImpactRedundancy`. Merge selection: the same test over all legs.
5. A leg not found: `ImpactService`.

## A.4 Shadow record (`internal/redgroup/shadow.go`, WP5 owns; WP9 stubs)

```go
type ShadowRecord struct {
	RunAt     time.Time      `json:"runAt"`
	Scope     string         `json:"scope"`   // membership | path | state | alarm | relation
	ServiceID string         `json:"service,omitempty"` // the stored (legacy) service id, "" for a service only the new model has
	Subject   string         `json:"subject"` // service name, group id, relation key
	Change    string         `json:"change"`  // see below
	Detail    map[string]any `json:"detail,omitempty"`
}
```
`Change` values per scope:
- membership: `same` | `keep` (id kept, members changed) | `create` | `retire` | `forward`.
- path: `same` | `topology`.
- state: `same` | `differs`.
- alarm: `same` | `raise` | `clear`.
- relation: `same` | `add` | `remove`.

Detail keys:
- membership: `membersBefore`, `membersAfter`, `devices` (names), `forwardTo`.
- path: `hashBefore`, `hashAfter`, `groups` (count), `diff` ([]string: stage/hop/input lines).
- state: `state`, `legs`.
- alarm: `name`, `key`, `entity`.
- relation: `kind`, `main`, `backup`.

JSON-lines output is one record per line. Table `redundancy_shadow` (A.5) stores the same fields. Records older than 7 days are pruned by `redstore.PruneShadow`.

## A.5 C2: migration `internal/store/migrations/00029_redundancy_groups.sql` (WP2 owns the file; WP9 stubs it in wave 0 with this exact content)

```sql
-- +goose Up
-- Redundancy groups (docs: redundancy rebuild). A group is the set of legs a device chooses between or merges for one
-- protected owner entity. Written by discovery (and the fast state loop), read by the correlation, path, redundancy and incident
-- engines. Nothing here changes the legacy model: the legacy code never reads these tables.
CREATE TABLE redundancy_group (
  id           text PRIMARY KEY,                       -- '<owner entity uuid>:<level>'
  vdcm_id      uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  owner_entity uuid NOT NULL REFERENCES entity(id) ON DELETE CASCADE,
  level        text NOT NULL CHECK (level IN ('input_ts','input_merge','input_url','svc_alternate','out_alternate','out_merge')),
  selection    text NOT NULL CHECK (selection IN ('select','merge')),
  policy       jsonb NOT NULL DEFAULT '{}'::jsonb,
  observed_at  timestamptz NOT NULL DEFAULT now(),     -- when the legs' active flags were last read from the device
  content_hash text NOT NULL DEFAULT '',               -- hash of everything but the active flags and observed_at
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (owner_entity, level)
);
CREATE INDEX redundancy_group_vdcm_idx ON redundancy_group (vdcm_id);

CREATE TABLE redundancy_leg (
  group_id     text NOT NULL REFERENCES redundancy_group(id) ON DELETE CASCADE,
  pos          int  NOT NULL CHECK (pos >= 0),
  entity_id    uuid NOT NULL REFERENCES entity(id) ON DELETE CASCADE,
  raw_id       text NOT NULL DEFAULT '',
  sub          text NOT NULL DEFAULT '',
  role         text NOT NULL CHECK (role IN ('main','backup','alternate','merged')),
  idx          int  NOT NULL DEFAULT 0,
  parent       int,
  alternate_id int,
  name         text NOT NULL DEFAULT '',
  active       boolean,                                -- NULL: the device does not say
  state        text NOT NULL DEFAULT '',
  programme    text NOT NULL DEFAULT '' CHECK (programme IN ('','same','other')),
  PRIMARY KEY (group_id, pos)
);
CREATE INDEX redundancy_leg_entity_idx ON redundancy_leg (entity_id);

-- The state of a service's path when an incident opened and when it resolved, so that the incident shows the
-- picture it had even though health is no longer part of the stored path version.
CREATE TABLE incident_path_state (
  incident_id  uuid NOT NULL REFERENCES incident(id) ON DELETE CASCADE,
  service_id   uuid NOT NULL REFERENCES service(id) ON DELETE CASCADE,
  kind         text NOT NULL CHECK (kind IN ('open','resolved')),
  path_version int  NOT NULL,
  taken_at     timestamptz NOT NULL DEFAULT now(),
  state        jsonb NOT NULL,                         -- a path.StateSnapshot
  PRIMARY KEY (incident_id, service_id, kind)
);

-- Shadow mode: what the new model would do, next to what the legacy one did (redgroup.ShadowRecord).
CREATE TABLE redundancy_shadow (
  id         bigserial PRIMARY KEY,
  run_at     timestamptz NOT NULL DEFAULT now(),
  scope      text NOT NULL CHECK (scope IN ('membership','path','state','alarm','relation')),
  service_id uuid,
  subject    text NOT NULL DEFAULT '',
  change     text NOT NULL,
  detail     jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX redundancy_shadow_run_idx ON redundancy_shadow (run_at DESC, scope);

-- +goose Down
DROP TABLE IF EXISTS redundancy_shadow;
DROP TABLE IF EXISTS incident_path_state;
DROP TABLE IF EXISTS redundancy_leg;
DROP TABLE IF EXISTS redundancy_group;
```
`TestMigrationsHaveUpAndDown` and `TestEveryTableIsDroppedByDown` pass with this. Additive only. Rollback is `DROP`.

**Go store API (`internal/redstore`, WP2). Exact signatures:**

```go
package redstore

type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type Filter struct{ VDCMIDs, GroupIDs, OwnerEntityIDs, LegEntityIDs []string } // empty field = no condition

// Load returns the groups, ordered by ID, legs by pos.
func Load(ctx context.Context, q Queryer, f Filter) ([]redgroup.Group, error)

// ReplaceDevice makes the stored groups of one device equal to groups, inside the caller's transaction (discovery
// apply). complete=false (inv.GroupsComplete false) keeps every stored group and writes nothing: a failed list never
// deletes. A group whose content_hash is unchanged only gets its legs' active/state and observed_at refreshed.
func ReplaceDevice(ctx context.Context, tx pgx.Tx, vdcmID string, groups []redgroup.Group, complete bool, now time.Time) (changed bool, err error)

// FromInventory converts C1 groups to stored ones. ids maps a device Ref to the entity uuid (the map apply.go
// already has). A group whose owner, or any leg other than a merge/url leg, has no id is skipped; the count is returned.
func FromInventory(vdcmID string, groups []vdcm.Group, ids map[vdcm.Ref]string, now time.Time) (out []redgroup.Group, skipped int)

type StateResult struct {
	Updated    int
	Mismatched []string // group IDs whose structure differs from the stored one: the caller triggers a discovery
}

// ApplyState writes the active flags and observed_at read by the fast loop. groups come from vdcm.RedundancyState
// (Entity zero, RawID set). Groups are matched by (owner native id, level); legs by (RawID, class(Role), parent RawID)
// where class(main)==class(alternate); a differing leg set is a mismatch. A group missing from groups is untouched.
func ApplyState(ctx context.Context, q Queryer, vdcmID string, groups []vdcm.Group, complete bool, now time.Time) (StateResult, error)

func WriteShadow(ctx context.Context, q Queryer, recs []redgroup.ShadowRecord) error
func PruneShadow(ctx context.Context, q Queryer, olderThan time.Duration) (int, error)
```
Fast loop (`internal/redstore/loop.go`):
```go
type Loops struct {
	Store  *Store                                    // Store{Pool *pgxpool.Pool; Clock clock.Clock}
	Reader func(ctx context.Context, vdcmID string) (Reader, error)
	Every  func(ctx context.Context) time.Duration   // from appsettings (default 30 s); nil = 30 s
	Trigger func(vdcmID string)                      // discovery.Service.Trigger with delay 0; nil = none
	Log    *slog.Logger
}
type Reader interface{ Redundancy(ctx context.Context) (vdcm.RedundancyState, error) }
func (l *Loops) Factory() collector.LoopFactory      // one loop "redundancy_state": Interval 5s, runs only when >= Every() since its last run
```
The loop skips a device whose reader is missing, keeps the last state on an error, and never deletes. A mismatch triggers a discovery at most once per 2 minutes per device. [Load: +4 REST calls per 30 s per device. Against the measured 0.7/s that is +0.13/s per device, about +19 %. 200 devices: +27/s. DEVICE_LOAD.md gets a section.]

## A.6 The setting `redundancy_model` (`internal/appsettings/redundancy_model.go`, WP9 wave 0, final code)

```go
const (
	ModelLegacy = "legacy"; ModelShadow = "shadow"; ModelGroups = "groups"
	redundancyModelKey = "redundancy_model"
)
type RedundancyModel struct {
	Model           string `json:"model"`           // legacy | shadow | groups
	FastLoopSeconds int    `json:"fastLoopSeconds"` // 10..300; 0 is read as 30
}
func DefaultRedundancyModel() RedundancyModel          // {legacy, 30}
func (m RedundancyModel) Validate() error
func (m RedundancyModel) FastEvery() time.Duration     // 0 -> 30 s
func (s *Store) RedundancyModel(ctx) (RedundancyModel, Meta, error)   // a value that does not validate -> default
func (s *Store) SetRedundancyModel(ctx, v RedundancyModel, by string) error
type RedundancyModelCache struct{ Store *Store; TTL time.Duration; Now func() time.Time /* unexported state */ }
func (c *RedundancyModelCache) Get(ctx) RedundancyModel   // nil receiver or nil Store -> default; keeps last good on error
func (c *RedundancyModelCache) Model(ctx) string
func (c *RedundancyModelCache) Invalidate()
const RedundancyModelCacheTTL = 5 * time.Second
```
- HTTP: `GET /api/v1/settings/redundancy-model` (engineer), `PUT` (admin), audit action `settings.redundancy_model.update`. The `Handlers` gets a `RedundancyModelCache` field next to `ProtectionCache`.
- Wiring is in `cmd/vdcm-monitor/main.go` (WP9 only), next to the two `ProtectionCache` construction sites (lines 246 and 368).
- **Who reads it, where:**

| Reader | When | Legacy | Shadow | Groups |
|---|---|---|---|---|
| `discovery.Applier` | every apply | writes groups | writes groups | writes groups |
| `redstore.Loops` | every tick | writes legs | writes legs | writes legs |
| `service.Syncer` | every Sync | `Build` | `Build` | `BuildWith{CarryOnly:true}` |
| `correlation` run | every run | legacy apply | legacy apply + new plan in memory, writes shadow records | new apply |
| `path.Store` | every refresh | old graph, old hash | old stored + shadow record per service | v3 graph + `TopologyHash` + live merge |
| `redundancy.Engine` | every cycle | old `Evaluate` | old + new evaluated, new only recorded as shadow | new only |
| `incident.Engine` | every cycle | current | current + shadow compare | group impact, generalised relations |
| path/query HTTP | every request | old | old | live merge |

A change reaches every process within 5 s. A single flip converges within one engine cycle (30 s). Before the flip, the dry run (`cmd/corrplan`) must be reviewed.

## A.7 C3: roles, relation kinds, signatures (WP3a / WP3b / WP6)

**`service_member.role` strings.** The column is free text with no CHECK. [V: `00001_baseline.sql`: `role text NOT NULL DEFAULT ''`.]
- Unchanged: `input`, `processing`, `profile`, `output`, `packager`, `decode_output`, `source`, `output_ts`, `receiver`.
- NEW: `leg`. In `service.Options{CarryOnly:true}` mode `Build` gives the owner service the members:
  - Each leg input service and the source TS it sits on, with role `leg`.
  - Backup TS sources of a main source, with role `leg` (instead of `source`).
  - A profile or processing service that is an alternate, with role `leg`.
- `leg` is a normal member for the path hop and Syncer logic. It is not `receiver`.
- Existing receiver logic is untouched. One entity may be `leg` in service X and `receiver` or `input` in service Y.

**`service` package (WP3a), exact:**

```go
const RoleLeg = "leg"
type Options struct{ CarryOnly bool }
func BuildWith(entities []vdcm.Entity, edges []vdcm.Edge, opt Options) []Component
func Build(entities []vdcm.Entity, edges []vdcm.Edge) []Component { return BuildWith(entities, edges, Options{}) } // unchanged behaviour
```
CarryOnly rules:
1. DSU unions only: `processes`, `routes`, `contains` (processing service → profile), `packages` (as today).
2. `alternate`, `backup`, `merge` and `ts_backup` never union.
3. For each such edge (leg entity → owner), the component that holds the owner gets leg members as listed above.
4. `Anchor`, `Delivery`, `Name` and `Functions` are computed from non-leg members only.
5. `Component.Legs map[vdcm.Ref]string` (new field) maps each leg member to its owner-edge kind, for diagnostics.

**Relation kinds.**
- Strings: `ts_backup`, `svc_alternate`, `out_alternate` (`redgroup.Level.RelationKind()`).
- Constants in `internal/service/relations.go`: `RelKindTSBackup`, `RelKindSvcAlternate`, `RelKindOutAlternate`.
- The existing `backed_up_by` / `backup_of` in `query/relations.go` stay unchanged: they say the direction. The kind goes in a new optional JSON field `level`.

**`service.BackupRelation`**: all existing fields stay. Two fields are appended: `Kind string` (zero value "" means `ts_backup`) and `GroupID string` ("" for legacy rows with no group). `LoadBackupRelations(ctx, q Queryer, serviceIDs ...string) ([]BackupRelation, error)` keeps its signature; its SELECT gains the two columns.

**`BackupRelationSQL`**: the first seven columns, in this order, are unchanged: `main_id, backup_id, main_entity, backup_entity, vdcm_id, idx, active`. Two columns are appended: `kind, group_id`. Every consumer selects by name or uses the first columns, so nothing breaks. [V: consumers `LoadBackupRelations`, `BackupNotes` (`r.main_id, r.idx, r.active, r.backup_id, r.vdcm_id`), `query/relations.go` use names.] The exact text:

```sql
SELECT DISTINCT main_id, backup_id, main_entity, backup_entity, vdcm_id, idx, active, kind, group_id FROM (
  SELECT mx.service_id::text AS main_id, my.service_id::text AS backup_id,
         ed.from_entity::text AS main_entity, ed.to_entity::text AS backup_entity, eb.vdcm_id::text AS vdcm_id,
         COALESCE((ed.attrs->>'index')::int, 1) AS idx, COALESCE(ed.active, false) AS active,
         'ts_backup'::text AS kind,
         (SELECT g.id FROM redundancy_group g WHERE g.owner_entity = ed.from_entity AND g.level = 'input_ts') AS group_id
    FROM entity_edge ed
    JOIN entity eb ON eb.id = ed.to_entity AND eb.removed_at IS NULL
    JOIN service_member mx ON mx.entity_id = ed.from_entity AND mx.role NOT IN ('receiver','leg')
    JOIN service_member my ON my.entity_id = ed.to_entity AND my.role = 'receiver'
    JOIN service sx ON sx.id = mx.service_id AND sx.retired_at IS NULL
    JOIN service sy ON sy.id = my.service_id AND sy.retired_at IS NULL
   WHERE ed.kind = 'ts_backup' AND mx.service_id <> my.service_id
  UNION ALL
  SELECT mx.service_id::text, my.service_id::text, g.owner_entity::text,
         COALESCE(src.from_entity, l.entity_id)::text, g.vdcm_id::text,
         GREATEST(l.idx, 1), COALESCE(l.active, false), g.level, g.id
    FROM redundancy_group g
    JOIN redundancy_leg l ON l.group_id = g.id AND l.role <> 'main' AND l.sub = ''
    JOIN entity el ON el.id = l.entity_id AND el.removed_at IS NULL
    LEFT JOIN entity_edge src ON src.to_entity = l.entity_id AND src.kind = 'contains'
                             AND EXISTS (SELECT 1 FROM entity s WHERE s.id = src.from_entity AND s.kind = 'source')
    JOIN service_member mx ON mx.entity_id = g.owner_entity AND mx.role NOT IN ('receiver','leg')
    JOIN service_member my ON my.entity_id = COALESCE(src.from_entity, l.entity_id) AND my.role <> 'leg'
    JOIN service sx ON sx.id = mx.service_id AND sx.retired_at IS NULL
    JOIN service sy ON sy.id = my.service_id AND sy.retired_at IS NULL
   WHERE g.level IN ('svc_alternate','out_alternate') AND mx.service_id <> my.service_id
     AND NOT EXISTS (SELECT 1 FROM service_member x2 WHERE x2.service_id = mx.service_id
                      AND x2.entity_id = COALESCE(src.from_entity, l.entity_id) AND x2.role <> 'leg')
) r
```
- `g.level` is returned as the kind text, which equals `svc_alternate` or `out_alternate`.
- The last `NOT EXISTS` is what keeps the legacy model clean. In the legacy model service X holds the Jackpot source itself as `source`, so no row appears.
- Exception for the old ts_backup branch (legacy): the main source role filter now also excludes `leg`.

**Derived impact.** `DerivedImpactSQL` keeps its exact text and its three columns `alarm_id, entity_id, service_id`. All current consumers keep working: `health.go`, `history.go`, `notify/pgstore.go`, `query/listfilter.go`, `query/http.go`, `live/feed.go`, `alarmtimeline/store.go`, `timeline/timeline.go`, `query/protection.go` through `BackupNotes`. No consumer text changes. With role `leg` the standby leg's own input service and source are members of the owner, so their alarms are direct member alarms (impact from `LegImpact`). Only the upstream backup-chain entities are "derived", as today.

**Other exact changes:**
- `service.BackupActiveNoteKind(kind, backupName, device string) string` is added. `BackupActiveNote(backupName, device)` stays and means `ts_backup`. `BackupNotes` picks the text by `kind`: for `svc_alternate` and `out_alternate`, "Running on an alternate programme: on air with %s (%s)".
- `incident/backup.go`: `relKey` becomes `{main, backup, entity, group string}`; `keyOf` fills `group` from `GroupID`.
- `path/backup_chain.go`: `MaxBackupChains = 5`.
- `query/relations.go`: `serviceRelation` gets `Level string json:"level,omitempty"` (from `p.Kind`).
- `web/src/api/relations.ts`: add optional `level?: string`.

## A.8 C4: path schema v3 (additive; `internal/path/model.go`, WP4)

```go
// Added to Graph:
Schema int `json:"schema,omitempty"` // 3 when the graph was built in model "groups" and holds at least one RGroup; absent otherwise
// Added to Hop:
Groups []RGroup `json:"groups,omitempty"`
// Added to Lane:
Groups []string `json:"groups,omitempty"` // RGroup.ID shown in this lane
// Added to Node:
Groups []string `json:"groups,omitempty"` // RGroup.ID this node is a leg of

type RGroup struct {
	ID        string          `json:"id"`        // redgroup.Group.ID
	Level     redgroup.Level  `json:"level"`
	Selection redgroup.Selection `json:"selection"`
	Policy    redgroup.Policy `json:"policy"`
	Owner     string          `json:"owner"`     // entity id of the node/block the group protects
	Lane      string          `json:"lane,omitempty"`
	Legs      []RLeg          `json:"legs"`
	// State is the live state; set by the serving store, never stored in a hash. Omitted in a stored version.
	State *redgroup.GroupState `json:"state,omitempty"`
}

type RLeg struct {
	Entity   string `json:"entity"`            // the node (a Source for input services) that draws the leg
	Via      string `json:"via,omitempty"`     // the leg endpoint entity when it differs from Entity (an input service)
	Sub      string `json:"sub,omitempty"`
	Role     string `json:"role"`              // main|backup|alternate|merged
	Index    int    `json:"index"`
	Parent   *int   `json:"parent,omitempty"`  // position in RGroup.Legs
	Active   bool   `json:"active"`            // the device says it carries, with Hop.Active applied; part of topology
	Upstream string `json:"upstream"`          // "in_service" | "external" | "none"
	Name     string `json:"name,omitempty"`
	Candidates []Candidate `json:"candidates,omitempty"` // the sender when Upstream is "external"
}
```
Rules:
- All new fields are `omitempty`. A graph built in the legacy model has none of them, so its old-rule hash is unchanged. Test: all 22 existing goldens in `internal/path/testdata` stay byte-identical in model legacy.
- In model groups the builder does not set `Origin.Alternates`, and it does not produce `Unresolved` for an input whose role is `leg` and whose sender is outside the service. That input gets `Upstream:"external"` and `Candidates` instead.
- A leg that has a link from a member is `in_service`. A leg with a link from a non-member is `external`. A leg with no link is `none`.
- `Node.Role` and `Node.Active` are still filled (the first group of the node) so that old UI code and `ProtectionReasons` keep working.

**Protection options (WP4, in `protection.go`):**
```go
type ProtectionOpts struct{ SkipInputs bool } // ignore backup-input reasons; the groups decide them
func ProtectionReasonsOpts(g Graph, mode string, o ProtectionOpts) []ProtectionReason
func ProtectedJSONPathOpts(mode string, o ProtectionOpts) string
```
The existing two functions call the Opts forms with the zero value and keep their behaviour. In groups mode, `service.protected` = `ProtectionReasonsOpts{SkipInputs:true}` non-empty OR any `GroupState.Protected`. The same-input-level jsonpath test must run both over generated graphs, as `protection_integration_test.go` does today.

**Hash rules.**
- `Hash(g)` (legacy, unchanged) hashes the whole canonical graph.
- NEW `TopologyHash(g Graph) (string, error)` returns `"t2:" + hex(sha256(json.Marshal(projection(g))))`. The projection is a deep copy with these zeroed (all IN the stored JSON, OUT of the hash):
  - `Hop.Health` = "", `Hop.VDCM.Reachable` = false.
  - `Node.Health` = "", `Node.AlarmCount` = 0, `Node.RootCause` = false, `Node.AffectedBy` = "", `Node.Bitrate` = nil (inputs and outputs).
  - `Block.Health` = "", `Block.AlarmCount` = 0, `Block.RootCause` = false, `Block.AffectedBy` = "".
  - `Edge.Health` = "", `Edge.Bitrate` = nil.
  - `RGroup.State` = nil.
- IN the hash:
  - Stage index and redundancy, `haGroup`.
  - Hop vdcm id and name, leg, `active`, lanes, blocks (id, type, label, detail), input/output entity refs, role, `active`, origin.
  - Edge id, from, to, protocol, label, `active`, `linkId`, `ambiguous`, origin, lane.
  - `Unresolved`, `receiversOmitted`, `schema`, `groups` (without `state`).
- The model decides which hash is used: legacy uses `Hash`, shadow stays legacy, groups uses `TopologyHash`.
- **Migration of the stored hash.** When the latest stored `content_hash` was written with the other rule, `save` decodes the stored graph, computes the current model's hash of it, and compares. Equal means only `content_hash` is updated (no new version). Different means a new version is written. This makes the first refresh after the flip create versions only for services that actually changed, and the flip back likewise.

**Live-state merge (served path).**
- In model groups `Store.Current` (and the list/shared paths that call it) computes the graph fresh from live inputs (alarms, reachability, gauges, `redstore` legs), caches it per service for `FreshFor` (10 s), and writes a version only when `TopologyHash` differs from the latest stored.
- The response is `Stored{Version: latest topology version, ComputedAt: that row's time, Graph: fresh graph with RGroup.State filled}`, with two new fields:
  - `LiveAt time.Time json:"liveAt,omitempty"`: the computation time.
  - `StateFrozen bool json:"stateFrozen,omitempty"`: true when a historic `?version=N` is served; its health is as of the write.
- Cost: one pure `Build` per service per 10 s per observed service. No new tables, no recompute of other services. The UI never gets health from a stored row.
- Historic overlay: `GET /services/{id}/path?version=N&incident=<id>` overlays the snapshot from `incident_path_state` (WP4 reads it; WP6 writes it).

```go
type StateSnapshot struct {
	Version int                              `json:"version"`
	Hops    []HopState                       `json:"hops"`
	Nodes   map[string]NodeState             `json:"nodes"`  // entity id (inputs/outputs)
	Blocks  map[string]NodeState             `json:"blocks"`
	Edges   map[string]string                `json:"edges"`  // edge id -> health
	Groups  map[string]redgroup.GroupState   `json:"groups"`
}
type HopState struct{ VDCMID string `json:"vdcmId"`; Stage int `json:"stage"`; Health string `json:"health"`; Reachable bool `json:"reachable"` }
type NodeState struct{ Health string `json:"health"`; AlarmCount int `json:"alarmCount"`; RootCause bool `json:"rootCause"`; AffectedBy string `json:"affectedBy,omitempty"` }
func SnapshotState(g Graph) StateSnapshot
func OverlayState(g Graph, s StateSnapshot) Graph
```

**Input additions (`path.Input`):** `RGroups []redgroup.Group` and `Model string`. The loader fills `RGroups` from `redstore.Load` and, for owners with none, from `redgroup.FromEdges` (WP1 pure function, signature below). With an empty `RGroups` and model legacy, the builder behaves exactly as today.

```go
// internal/redgroup/fromedges.go (WP1)
type EntityRow struct{ ID, VDCMID, Kind, NativeID string; Attrs map[string]any }
type EdgeRow struct{ From, To, Kind string; Active *bool; Attrs map[string]any }
func FromEdges(ents []EntityRow, edges []EdgeRow, now time.Time) []Group // derived from entity_edge alone; policy delays unknown
```
This is the fallback for the first minutes after a deploy, for the dry run, and for a device with no stored groups.

---

# B. Waves

| Wave | Content | Rule |
|---|---|---|
| 0 (WP9, under 1 day, one commit) | the stubs below, then handover of ownership | compile only; `go build ./... && go vet ./...` must pass |
| 1 (parallel, start together) | WP1, WP2, WP3a, WP4, WP5, WP7, WP8, WP9-rest | each compiles against wave-0 stubs |
| 2 | WP3b (needs WP3a merged), WP6 (needs WP2, WP3b SQL, WP5 types) | |
| 3 | WP9 wiring, shadow on the lab, `corrplan` dry run, owner approval of the diff, then flip | |

**Wave-0 stubs (WP9 creates; ownership passes to the named WP as soon as it is committed):**
- `internal/redgroup/types.go` (full A.2 and the A.3 types; frozen; WP9 keeps ownership, changes only through the coordinator).
- `internal/redgroup/rules.go` (WP5): the A.3 functions with trivial bodies (`Evaluate` returns `State: StateUnknown`; `LegImpact` returns `ImpactService`).
- `internal/redgroup/shadow.go` (WP5): A.4 type.
- `internal/redgroup/fromedges.go` (WP1): returns nil.
- `internal/redstore/store.go` (WP2): the A.5 signatures returning zero values and nil.
- `internal/adapter/vdcm/groups.go` (WP1): C1 types, with `Inventory.Groups` and `RedundancyState.Groups` fields added to `inventory_types.go` / `redundancy.go` (two lines each; WP1 owns them afterwards).
- `internal/appsettings/redundancy_model.go` and its HTTP routes (WP9, final code).
- `internal/store/migrations/00029_redundancy_groups.sql` (WP2, final text from A.5).
- `internal/service/options.go` (WP3a): `RoleLeg`, `Options`, `BuildWith` calling `Build`; `internal/service/relations.go` (WP3b): the two struct fields and the `Kind` constants only.
- `internal/path/model_v3.go` (WP4): `RGroup`, `RLeg`, `StateSnapshot`, `HopState`, `NodeState`, `ProtectionOpts` types and the `Graph/Hop/Lane/Node` field additions in `model.go`; `internal/path/hash_topology.go` (WP4): `TopologyHash` returning `"t2:" + Hash`.
- `internal/correlation/anchor.go` (WP8): `func anchorOf(segs []*segment, order []int, stage map[int]int) string { return "xd:" + segs[order[0]].key }`, and the one-line call in `services.go` (WP3b keeps that line).

Commands for every WP unless stated:
```
gofmt -s -l $(find . -name '*.go' -not -path './web/*' -not -path './reference/*')   # must print nothing
go vet ./...
go test -race -count=1 ./internal/<owned packages>/...
psql -h 127.0.0.1 -p 54329 -U postgres -c 'create database bk_<wp>'
export VDCM_TEST_DATABASE_URL='postgres://postgres@127.0.0.1:54329/bk_<wp>?sslmode=disable'
go test -race -count=1 -tags=integration ./internal/<owned packages>/...
psql -h 127.0.0.1 -p 54329 -U postgres -c 'drop database bk_<wp>'   # at the end
```
Web (WP7 only): `cd web && npm run typecheck && npm run lint && npm test`. Never touch the lab DB with a write. Nothing deploys.

---

# C. Briefs

Common to all briefs: **the monitor is read-only towards backup configuration: add no write call, no remediation and no setting that changes a device's redundancy mode, activation, delays, alternates or backups; the configured mode drives the evaluation (Floating and NonRevertive on a former backup with all legs healthy: OK with an INFO note, never a warning; Revertive: WARNING until it returns); never assume a mode the device did not report** (owner rule, docs/REDUNDANCY_DESIGN.md section 6); do not edit files you do not own; if a contract is wrong, stop and tell the coordinator rather than changing it; report what you built, test output, anything [ASSUMED] you had to decide, and the exact list of files changed.

Per-WP additions to the briefs below are in section 6.3 of `docs/REDUNDANCY_DELTAS.md` (read it with your brief; where the two differ, the DELTAS file wins).

## WP1: adapter groups (size M)
- **Goal:** emit C1 groups and `FromEdges`.
- **Read first:** `docs/ARCHITECTURE.md` §5.3 and §7.4; `internal/adapter/vdcm/{build_sources,build_services,build_outputs,redundancy,dto}.go`; `reference/vdcm_api_doc.html` sections on `Alternates` and `Sources/Backup`; the captures under `reference/captures/*BulkAlternates.json`.
- **Owns:** `internal/adapter/vdcm/**` (including tests and README field list), `internal/redgroup/fromedges.go` and its test.
- **Forbidden:** everything else.
- **Provides:** C1 (A.1), `Inventory.Groups`, `GroupsComplete`, `RedundancyState.Groups`, `FromEdges`.
- **Rules:** A.1 rules 1 to 9, exactly. The lab golden (rule 9) must come out from a synthetic fixture built from the lab's raw JSON (processing, output and TS backup shapes). A group with one leg is never emitted. `GroupsComplete` is false when any feeding list failed. `Client.Redundancy` must fill the groups from its own three calls and must not call the inventory builder.
- **Tests:** table tests for each level (TS mode × activation × 1, 3 and 7 backups; alternates with 0, 1, 2 backups; merged with backups; descrambled mapping; output merge; URL legs); the lab golden; `GroupsComplete=false` on a 500; the attrs change of rule 5 and the content-hash effect; `FromEdges` equal to the adapter's groups on the same synthetic inventory (except policy delays); `go test ./internal/adapter/vdcm` with `-race`; README test (`readme_test.go`) still passes (new JSON tags must be listed).
- **Fail safe:** unknown or missing fields give a zero value, never an error; a leg that cannot be resolved keeps `Entity` zero and `RawID`.

## WP2: storage and fast loop (size M)
- **Goal:** migration 00029, `redstore`, discovery integration, fast loop.
- **Read first:** `internal/discovery/{apply,service}.go`, `internal/store/migrations/00027*`, `00028*`, `internal/collector/README.md`, `internal/health/loops.go`, `docs/DEVICE_LOAD.md` §2.
- **Owns:** `internal/store/migrations/00029_redundancy_groups.sql`, `internal/redstore/**`, `internal/discovery/apply.go` (only to call `FromInventory` and `ReplaceDevice` after the edge step, in the same transaction).
- **Forbidden:** `cmd/vdcm-monitor/main.go` (WP9 wires the loop), `internal/adapter/**`, `redgroup/**` except reading.
- **Provides:** A.5 API.
- **Rules:**
  - `ReplaceDevice` runs inside the apply transaction. A failure aborts the apply as an edge failure does today.
  - It deletes the device's groups that are absent from a complete list, and nothing when incomplete.
  - Legs must reference live entities only.
  - `content_hash` excludes `active`, `state` and `observed_at`.
  - `ApplyState` never creates or deletes a row. It only updates `active`, `state` and `observed_at`.
  - A mismatch is reported, never repaired.
  - The loop runs for every enabled device; an unreachable device leaves the stored state alone.
- **Tests:** unit (conversion, matching key, mismatch detection); integration on `bk_wp2`: migrate up and down, apply with groups, rewrite with a changed leg, incomplete keeps rows, entity removal cascades, `ApplyState` updates flags, shadow write and prune. `TestMigrationsHaveUpAndDown` and `TestEveryTableIsDroppedByDown` must pass.
- **Fail safe:** any error in the loop is logged and the cycle skipped; the apply path writes groups only for `GroupsComplete`.

## WP3a: carry-only membership (size S)
- **Goal:** `service.BuildWith` and Syncer use.
- **Read first:** `internal/service/build.go`, `sync.go`, `build_test.go`; this note A.7.
- **Owns:** `internal/service/{build,build_test,options,sync}.go` and `sync_integration_test.go`.
- **Forbidden:** `relations.go`, `health.go`, `history.go`.
- **Provides:** `RoleLeg`, `Options`, `BuildWith`, `Component.Legs` (A.7).
- **Rules:** A.7 CarryOnly rules 1 to 5. `Build` is byte-for-byte unchanged in behaviour (a test asserts it over the whole-lab corpus entities). The Syncer reads the model through a new optional field `Model func(ctx) string` (nil means legacy) and calls `BuildWith{CarryOnly: model == "groups"}`. The Syncer keeps ignoring `receiver` members and treats `leg` as a normal local member.
- **Tests:** new cases in `build_test.go`: (a) Jackpot and Soccer lab shape gives three components (The Gold Plaza with Jackpot IS and its source as `leg`, Soccer pass-through separate with Soccer IS also `leg` in The Gold Plaza); (b) ts_backup sources become `leg` members and do not union; (c) merge/alternate on an output service; (d) legacy `Build` unchanged; (e) an alternate that is a profile; (f) idempotence and order independence. `sync_integration_test.go`: groups mode keeps ids when a leg is added.
- **Fail safe:** `Model` nil or an error gives legacy.

## WP3b: cross-device join and relations (size L; starts when WP3a is merged)
- **Goal:** cross-device membership by programme identity, relations C3, shadow plan.
- **Read first:** `docs/ARCHITECTURE.md` §7.3, §7.3a, §7.5; `internal/correlation/{services,tsbackup,receivers,run,store,explain}.go`; `docs/PROPOSAL_BACKUP_SERVICE.md`; `internal/service/relations.go`.
- **Owns:** `internal/correlation/{services,tsbackup,receivers,run,store,explain,forward}.go` and their tests, `internal/correlation/testdata/corpus/*.golden.txt` (regeneration), `internal/service/relations.go` and its tests, the relation-related integration tests `internal/service/derived_*_integration_test.go`, `internal/incident/*_test.go` fixtures that build `BackupRelation` (only to add `Kind`).
- **Forbidden:** `identity.go` and `anchor.go` (WP8), `service/build.go` (WP3a), `cmd/**`.
- **Provides:** relations A.7; `correlation.DryRun(ctx, pool, model string) (DryRunResult, error)` read-only, with `DryRunResult{Services []XService; Plan ServicePlan; Records []redgroup.ShadowRecord}` for `corrplan` and shadow mode.
- **Rules:**
  - `buildSegments` calls `service.BuildWith` with `CarryOnly` in groups mode.
  - A leg segment is a pseudo-segment: the leg's input service is a node a link can reach.
  - Step 4a is generalised: for each link into a leg source, the upstream output services are matched against the programme of the OWNER, using `sameProgramme` on the owner's identity names (main input service names, processing and output service names) and SID.
  - Same programme: the upstream segments join the owner service, parallel to the main upstream.
  - Other programme: they stay a separate service, no union, and the relation is derived by A.7's SQL.
  - `attachReceivers` is unchanged and may attach the leg endpoints as `receiver` of the other service.
  - Membership never unions across `alternate`, `backup` or `merge`.
  - Overrides `same_service` and `never_merge` keep working.
  - In shadow mode the legacy result is applied, the new plan is computed in memory with `Reconcile`, and `membership` / `relation` records are written to `redstore.WriteShadow`.
  - A cycle with unchanged input writes nothing.
- **Tests:**
  - Corpus: re-run `whole_lab` (golden update reviewed line by line; the expected change is the three-way split of the lab's The Gold Plaza cluster, and only that).
  - New corpus JSON `svc_alternate_backup` (a different programme as alternate), `out_alternate` (Soccer shape), `shared_backup` (one backup in two groups), `same_programme_alternate` (joins).
  - A unit test that Jackpot and Soccer upstream segments do not join The Gold Plaza.
  - Relation SQL integration (bk_wp3b): legacy ts_backup row unchanged; new svc and out rows appear only in groups-mode membership; the legacy-pollution guard row (FIESTA holds the Jackpot source) is absent.
  - `TestCorpusIsOrderIndependent` and `TestCorpusIsSanitised` stay green.
- **Fail safe:** any error falls back to the legacy plan for this cycle, logs, and never retires a service.

## WP4: path v3 (size L)
- **Goal:** groups in the builder, topology hash, live merge, protection options.
- **Read first:** `docs/ARCHITECTURE.md` §5.5, §7.4, UI_DESIGN §4.3; `internal/path/{build,hop,origin,protection,hash,store,load,input,shared*,backup_chain}.go`; A.8.
- **Owns:** `internal/path/**` (including `http.go`, `engine.go` and all tests and `testdata/*.golden.json`).
- **Forbidden:** `web/**`, `internal/query/**`, `internal/redundancy/**`.
- **Provides:** A.8 (`RGroup`, `RLeg`, `Schema`, `TopologyHash`, `StateSnapshot`/`SnapshotState`/`OverlayState`, `ProtectionOpts` forms, `Stored.LiveAt/StateFrozen`, `MaxBackupChains = 5`).
- **Consumes:** `redstore.Load`, `redgroup.FromEdges`, `redgroup.Evaluate` (for `RGroup.State`).
- **Rules:**
  - In model groups the builder replaces `inputLegs` and `sourceBackupLegs` with group legs. One entity can be a leg of two groups with different roles.
  - Each group is attached to the hop and lane of its owner. Input and output groups never multiply.
  - `Node.Role` / `Node.Active` are kept from the first group.
  - Leg `Upstream` comes from the links.
  - `Origin.Alternates` is unset.
  - In the legacy model nothing changes (all 22 goldens byte-identical).
  - Shadow: legacy is stored, a v3 graph is computed in memory once per service per 10 min, and a `path` shadow record is written with `same` or `topology` and the diff lines.
  - Groups mode: `save` follows the hash-migration rule of A.8, and `Current` serves the fresh live graph with state merged.
  - `ActiveInGraph` consumers keep working: node `Active` stays correct.
- **Tests:**
  - v3 goldens for: the lab The Gold Plaza after the fix (three groups, legs, active flags); same-name TS backup (stays simple); N=3 backups; Floating; svc and out alternates; hitless merge; shared backup; a pair stage with input groups (no product).
  - Hash tests: `TopologyHash` ignores health, alarmCount, rootCause, affectedBy, bitrate, reachable and `State`; changes when the active leg changes.
  - Migration test: a stored legacy-hash version plus an unchanged topology writes no new version; a flip back too.
  - Protection: `ProtectionReasonsOpts{SkipInputs:true}` against `ProtectedJSONPathOpts` over generated graphs (extend `protection_integration_test.go`).
  - `backup_chain_test.go` with the new cap.
  - HTTP: `?version=N` frozen flag; `?incident=` overlay; `Current` cache within 10 s.
- **Fail safe:** a builder error in groups mode serves the legacy graph for that service and logs; no stored version is deleted.

## WP5: state rules, alarms, shadow (size M)
- **Goal:** pure rules, the group alarm engine, shadow comparison.
- **Read first:** A.3, `internal/redundancy/{eval,engine}.go`, `internal/alarm/policy.go`, `docs/ARCHITECTURE.md` §7.4 and §8.3.
- **Owns:** `internal/redgroup/{rules,shadow}.go` and tests, `internal/redundancy/**`.
- **Forbidden:** `redgroup/types.go` (frozen), `incident/**`, `path/**`.
- **Provides:** the A.3 functions exactly as specified; `redundancy.EvaluateGroups(svcs []Service, st map[string]redgroup.GroupState, f Facts) []Finding`; facts loader `facts.go`.
- **Alarm contract:**

| Name | Key | Severity | Category | Raised when |
|---|---|---|---|---|
| `redundancy_lost` | `red\|lost\|<groupID>\|<legEntity>[\|<sub>]` | warning | redundancy | `RedundancyLost` or a non-carrying leg lost while another is healthy |
| `running_on_backup` | `red\|backup\|<groupID>` | info | redundancy | `Protected` (Q1) |
| `redundancy_exhausted` | `red\|exhausted\|<groupID>` | critical | loss | `StateBothLost` and no loss-family alarm is open on any leg entity; entity = group owner |

  - `Detail` carries `level, groupId, mode, activation, legs[], standby{...}, activeHop{...}, services`.
  - The legacy keys `standby`, `activeHop`, `primary` stay, so existing consumers read them.
  - Device-level `evalStage` for HA pairs and pools is KEPT unchanged.
  - Findings are by group, not by hop. There is no shared "primaryActive" across lanes.
  - Auto activation: an idle standby gives no `redundancy_lost` (Q2 switch `IdleStandbyIsNormalWhenAuto`).
  - A state conflict beyond `ConflictAlarmAfter` raises an INFO monitor alarm `redundancy_state_unknown` (key `red|unknown|<groupID>`).
  - Facts come from live data only: `entity_status.flags` (age at most 5 min as today), open alarms, `vdcm.rest_state`, the group row. The stored path's `health` and `reachable` are never read.
- **Tests:** every rule row of A.3 as a table (including each conflict branch, Auto idle, Floating vs Revertive on backup, N backups, merge); the alarm table of §4 of my earlier note (standby lost; main lost and standby carries; both lost; backup chain issue on standby gives nothing; flap; device unreachable; shared backup in two groups); shadow comparison of old vs new findings; property test: `Evaluate` is deterministic and `LegImpact` never returns `redundancy` when no other leg is healthy.
- **Fail safe:** an unreadable fact gives `LegUnknown`, which never raises `both_lost`; a read error skips the cycle without clearing alarms.

## WP6: impact, health, incident snapshots (size M; wave 2)
- **Goal:** group-based impact, protected flag, generalised derived impacts, incident path snapshots.
- **Read first:** `internal/incident/{compute,store,backup,engine}.go`, `internal/service/{health,history}.go`, A.7.
- **Owns:** `internal/incident/**`, `internal/service/{health,history}.go` and tests.
- **Forbidden:** `service/relations.go`, `service/build.go`, `path/**`.
- **Consumes:** `redgroup.LegImpact`, `GroupState`, `redstore.Load`, relations (A.7), `path.ProtectionReasonsOpts`.
- **Rules:**
  - Groups mode: `Position` gets the leg impact: for an entity that is a leg endpoint of a group the service holds, impact = `LegImpact` (not `ActiveInGraph`).
  - Entities not in a group keep today's rule.
  - `refreshProtected` in groups mode = `ProtectionReasonsOpts{SkipInputs:true}` OR any `GroupState.Protected`.
  - Derived impacts (`derivedPositions`) generalise over the relation kinds, with `relKey` including `group`.
  - Hold-down stays 30 s.
  - At incident open and resolve, `incident_path_state` rows are written from `path.SnapshotState` (taken from the path store's current graph); a failure to write never blocks the incident.
  - Health SQL (`servicesSQL`) is not changed; `redundancy_exhausted` is category loss and counts as today.
- **Tests:** compute tests for each impact case (carrying leg, standby leg with healthy other, both lost, merge); integration on `bk_wp6`: health, history and derived impact for all three relation kinds; the existing `derived_*`, `backup_*` integration tests stay green; `incident_path_state` round trip; a flap does not churn rows.
- **Fail safe:** no `redundancy_group` rows means today's behaviour exactly.

## WP7: API merge and UI (size M)
- **Goal:** draw groups, relations, state; keep the same-name case simple.
- **Read first:** `docs/UI_DESIGN.md` §4.3, `web/src/features/path/{flowModel,flowLayout,DeviceFlow,BackupParts,backup}.ts*`, `web/src/api/{path,relations}.ts`, `web/src/test/{backupFixtures,relationFixtures}.ts`, A.8.
- **Owns:** `web/src/**`, `internal/query/relations.go`, `internal/query/protection.go`.
- **Forbidden:** `internal/path/**`, anything under `internal/` except the two named files.
- **Consumes:** the JSON of A.8 and A.3 (use hand-written fixtures from the lab golden; no backend needed).
- **Rules:**
  - A group with one real leg draws as today. The same-name main/backup case adds only an input letter and the pills `MAIN · ACTIVE` / `BACKUP · STANDBY`.
  - A group with an `external` leg draws the standby input with the chip "Backup service: <name>" and the dashed chain, from relations (`level` field).
  - Group header: level label, mode, state (OK, ON BACKUP, REDUNDANCY LOST, BOTH LOST), note.
  - Standby problems are shown on the leg and never colour the main.
  - Up to 5 chains.
  - Types in `web/src/api/path.ts` and `relations.ts` get the new optional fields.
  - Old paths without `groups` render unchanged (existing tests).
- **Tests:** vitest for the model (`flowModel`, `model`) over fixtures: lab The Gold Plaza, same-name backup, N=3, Floating note, both lost, conflict; a11y names; `web` typecheck, lint and tests green; `internal/query` tests for the `level` field; the existing `listfilter` and `relations` tests stay green.
- **Fail safe:** a missing `state` renders neutral (no colour), never OK.

## WP8: identity (size M)
- **Goal:** Reconcile veto and anchor, behind the model.
- **Read first:** `docs/ARCHITECTURE.md` §7.5, `internal/correlation/{identity,identity_test}.go`, the churn evidence in my earlier note D6.
- **Owns:** `internal/correlation/{identity,anchor}.go` and tests.
- **Forbidden:** `services.go` (WP3b), `service/sync.go` (WP3a).
- **Provides:**
  - `anchorOf` as stubbed.
  - `XService.LegacyAnchor` (the old formula) is set by the caller; `Reconcile` matches either anchor.
  - A stored service's votes: first by the number of its DELIVERY members (roles `output`, `decode_output`, loop-through `output_ts`) held by each computed service; ties by `have.Name == want.Name`; then by anchor equality; then by anchor order. Only when it has no delivery member does it fall back to overlap as today.
  - No stored service is retired and forwarded into another service that holds delivery members of a different stored service.
- **Rules:** new anchor in groups mode = `"xd:" + key of the first segment (by key) of the last stage`; legacy anchor in other models. A model nil means legacy. A stored service with the same anchor and no votes is still taken over.
- **Tests:** unit tests for the lab shape (stored 4a56567f with 31 members against computed three services: it keeps The Gold Plaza, Jackpot and Soccer are created); the existing identity tests; a churn replay (members flapping between two shapes) gives no create/retire pairs; order independence.
- **Fail safe:** with no delivery information the old overlap voting applies.

## WP9: contracts, fixtures, dry run, wiring (size M; wave 0 then last)
- **Goal:** stubs, setting, corpus and simulator fixtures, `corrplan`, final wiring, docs.
- **Read first:** `internal/appsettings/protection.go`, `cmd/vdcm-monitor/main.go`, `cmd/corrfixture/main.go`, `docs/LOAD_TEST.md`, `sim/`, `cmd/vdcm-sim`.
- **Owns:** wave-0 stubs until handed over, `internal/appsettings/redundancy_model.go` (+ http routes + tests), `cmd/vdcm-monitor/main.go`, `cmd/corrplan/**`, `cmd/corrfixture/**`, `internal/correlation/testdata/corpus/*.json` (new corpora only; goldens are WP3b's), `sim/**`, `cmd/vdcm-sim/**`, `docs/**`, `Makefile`, `test/**`.
- **Rules:**
  - `corrplan` reads a DSN read-only (SELECT only, like `corrfixture`; never a device).
  - It loads a scratch database `bk_dry`, runs correlation, path and redundancy once in groups mode over the scratch copy, and prints `redgroup.ShadowRecord` JSON lines comparing every live service before and after: membership, path topology, group states, relations (Q8).
  - Exit code is non-zero if any service has `retire` without a `forward`, or `create` without a clear reason.
  - New corpus files: `svc_alternate_backup`, `out_alternate`, `shared_backup`, `same_programme_alternate`, exported from the lab with `corrfixture` and a hand-made variant for N=3 backups.
  - Simulator scenarios: switch `activeBackupTS`, per-alternate `activeState`, `Input_InBackup`, `Output_InBackup`, `Input_TSLoss`, and a scripted flap.
  - Wiring: construct `RedundancyModelCache`; pass it to the Syncer, correlation, path store, redundancy and incident engines, query handlers and `redstore.Loops`; register `Loops.Factory()` next to the health loops.
  - Default setting stays `legacy`; with it, behaviour must be unchanged (a wiring test asserts no new alarms and no new versions on the lab corpus).
  - `docs/DEVICE_LOAD.md` gets the fast-loop load; `docs/ARCHITECTURE.md` §5.5 and §7.4 get the model; `docs/API_SPEC.md` gets the setting and the path fields.
- **Tests:** appsettings unit and integration (default, invalid value ignored, cache TTL and invalidate, audit); `corrplan` on the lab corpus (golden of its output); wiring test; `go build ./...`.
- **Fail safe:** a missing setting row means `legacy`.

---

# D. Collision list

| # | Where two WPs could collide | Rule |
|---|---|---|
| 1 | `internal/redgroup/*`: types vs rules vs fromedges vs shadow | One owner per file: `types.go` WP9 (frozen, change only via the coordinator), `rules.go` and `shadow.go` WP5, `fromedges.go` WP1. A type change request goes to the coordinator, who updates all briefs. |
| 2 | `internal/service/` has three owners | `build.go`, `options.go`, `sync.go` WP3a; `relations.go` WP3b; `health.go`, `history.go` WP6. WP3b's relation SQL changes the shape only by the two appended columns of A.7. |
| 3 | `internal/correlation/services.go` calls `anchorOf` (WP8) | WP3b owns `services.go` and keeps the one-line call; WP8 owns `anchor.go` and `identity.go`. Neither edits the other's file. |
| 4 | corpus goldens | WP3b regenerates `*.golden.txt` with `-update` and reviews the diff; WP9 only adds new corpus `.json`. If WP9's new JSON arrives later, WP3b adds its golden then. |
| 5 | migration number | One migration, `00029`, written once by WP2 (WP9's wave-0 stub is that same text). Any later schema need is a new number requested from the coordinator. |
| 6 | `cmd/vdcm-monitor/main.go` | WP9 only, in wave 3. Other WPs expose constructors and fields; they never wire. |
| 7 | `path.Input` / `path/load.go` vs `redstore.Load` | WP4 owns loading; it calls `redstore.Load` and `redgroup.FromEdges`. WP2 does not read path types. |
| 8 | `incident` reads the stored path (`ActiveInGraph`, `AncestorsOf`) | These keep working because node `Active` and entity refs stay in the hash. WP4 must not change their semantics; WP6 reads only. A path field rename needs coordinator approval. |
| 9 | `service.protected` computation | The rule is `path.ProtectionReasonsOpts` (WP4) plus `GroupState.Protected` (WP5 types); the SQL/jsonpath stays in WP4's `protection.go`; WP6 only calls them. |
| 10 | `redundancy_group` writers | Only `redstore` (WP2) writes it: discovery through `ReplaceDevice`, the loop through `ApplyState`. No other package executes INSERT/UPDATE/DELETE on it. |
| 11 | Shadow records | Only `redstore.WriteShadow`. WP3b, WP4, WP5, WP6 call it and never create their own table. |
| 12 | Alarm keys | `red\|…` keys belong to WP5. Open alarms with the old keys clear on their own and reopen once with the new keys at the flip; WP6 must not match on key text. |
| 13 | Web types vs Go JSON | WP7 follows the Go JSON tags in A.8 and A.7 literally; a mismatch is fixed on the Go side only if it is a bug in the contract, via the coordinator. |
| 14 | Scratch databases | One per WP (`bk_wp1` ... `bk_wp9`); never the lab DB; drop at the end. |

### Critical Files for Implementation
- <repo>/internal/service/build.go
- <repo>/internal/path/hop.go
- <repo>/internal/redundancy/eval.go
- <repo>/internal/correlation/services.go
- <repo>/internal/adapter/vdcm/build_services.go