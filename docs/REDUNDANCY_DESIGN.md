# REDUNDANCY_DESIGN: service path and alarms for redundant channels

**Status: built; every switch is off by default; not deployed (the setting `redundancy_model` is `legacy`; the procedure to switch it on is [`REDUNDANCY_ROLLOUT.md`](REDUNDANCY_ROLLOUT.md)).** Written 2026-11-11 from a design review (software architect agent) after the owner reported that the path of "The Gold Plaza" on xCoder 01 (vDCM 203.0.113.103, SRT input) is wrong for
redundancy channels. The exact contracts, work packages and build order are in [`REDUNDANCY_REBUILD.md`](REDUNDANCY_REBUILD.md). Earlier related work:
[`PROPOSAL_BACKUP_SERVICE.md`](PROPOSAL_BACKUP_SERVICE.md) (a TS backup that carries another programme), which this design generalises.
[V] means read in the code or the lab data, [A] means assumed.

## 1. Diagnosis: The Gold Plaza on xCoder 01

Lab facts [V]: the channel has two layers of redundancy. The main SRT source `SRT caller 198.51.100.102:55010` has a TS backup `SRT caller :55012` (Floating, activation Always, delays 0 and 10,
programme "Nova Tournament", on purpose). The processing service "The Gold Plaza" has an alternate input, the UDP input service "Jackpot" (`backup` edge). An output service on `:26007` is fed by Soccer
through an output-side alternate. The stored path showed stage 2 with redundancy "none", all four inputs flat, no roles, the TS backup unresolved, and in stage 1 three unrelated programmes
(GOOD.trp, GAME.trp, SPRT.trp). The service had 31 members.

| # | Cause | Where |
|---|---|---|
| D1 | **Over-broad membership.** One union-find joins `processes`, `routes`, `alternate`, `backup` and `merge` edges, so the programmes that are alternates or backups of each other end up in one service; the correlation then chains every upstream segment of that component. | `internal/service/build.go:112`, `internal/correlation/services.go:145-173` |
| D2 | One entity can be main in one group and backup in another (a backup shared by two mains), but the builder keeps one role per source. | `internal/path/hop.go` (`rolePrec`) |
| D3 | **The path has no redundancy-group concept**: only flat per-hop input roles; `Stage.Redundancy` is device level; output alternates are reduced to a count (`Origin.alternates`); `service.redundancy` is never written. | `internal/path/{hop,origin,build}.go` |
| D4 | **Most active-leg signals are unused.** `Client.Redundancy` (the 15 s state call) has no caller, so the active leg changes only at discovery (5 min). `Output_InBackup`, `Input_Svc_*`, the switch delays and the activation mode are stored or dropped but never read. | `adapter/vdcm/redundancy.go`, `path/hop.go` |
| D5 | Alarm logic is hop-flat: all inputs of a hop are one pool, so Soccer's main input counts as "primary active" for The Gold Plaza lane; there is no "both lost" state. | `internal/redundancy/eval.go`, `incident/compute.go` |
| D6 | **Identity churn.** 1095 path versions for this service (about 250 a day), 9 services named "The Gold Plaza", services created and retired seconds apart. The anchor moves with membership and `Reconcile` lets the widest service swallow narrow ones; the path hash includes state. | `correlation/identity.go`, `path/hash.go` |
| D7 | The adapter parses alternates, backups and merges correctly but flattens nesting and drops delays and modes. | `adapter/vdcm/build_services.go`, `build_outputs.go` |
| D8 | Sound and kept: strict programme identity of step 4a (`tsbackup.go sameProgramme`), the derived backup-service relation, lanes, receive-only, device HA with active/active. | |

Note on "output service alternates": the API's `OutputServices/BulkAlternates` lists alternate **feeders** of an output service (an input service, descrambled service, ABR profile or linear service). Delivery-side
redundancy is modelled differently: `srtSettings`/`ristSettings` with `dualStreaming` and `backupStream` on an output TS, two outputs of one programme, or the receiving side's input group. The design covers both. In the lab no
output has dual streaming and no source has hitless merge (all Disabled), so those cases have only synthetic or documentation evidence.

## 2. Catalogue of redundancy use cases

"Today": Y handled, P partly, N not handled.

| # | Case | Device model | Operator must see | States and impact | Today |
|---|---|---|---|---|---|
| 1 | Input TS backup: Revertive, NonRevertive, Floating, up to 7 backups, backupIndex | `Sources/Backup` (`tsBackupMode`, `activeBackupTS`, `backupTSs[]`, delays); gauges `Input_InBackup`, `Input_BULoss`, `Input_TSLoss`, `Input_TSStatus` | One group box, legs A (main) and B..n, active marked, mode label | `redundancy_lost` WARNING when standby unhealthy; `running_on_backup` INFO when on a backup; both lost is ALARM | P |
| 2 | Activation Always or Auto | `backupActivationMode` | Auto: "standby (activates on demand)" | Auto: no warning for a standby that is not receiving [A] | N |
| 3 | SRT caller/listener main plus TS backup | `srtSettings`, `tsBackup`, `receiveState` | as 1, sender per leg | as 1 | Y same programme, P other |
| 4 | SRT/RIST hitless merge, ST 2022-7 style | `srtSettings.hitlessMerge` + `backupStream`, xgress `hitlessMerge`; keys with leg `backup` | One merge group, both legs carrying | One leg lost: WARNING; both lost: ALARM; no "on backup" | P |
| 5 | Dual interfaces Data1/Data2 | `ts_backup` between sources of one group:port (lab: Pylon DGW) | Group of 2 legs, each linked to its sender | as 1 | Y |
| 6 | HTTP/URL legs | `ABR_Url`, `backupUrl`, `secondaryMain/BackupURL` | The distinct URLs as passive legs (masked), none carrying or standby | None: the device states no active URL and every leg is the same Source, so the group is never evaluated and raises nothing. The view counts the URLs: protected only with all four, else none | P |
| 7 | Processing-service alternates | `ProcessingServices/BulkAlternates` (`alternateSources[]`, `activeState`) | Group on the processing lane, active marked | An alternate may carry another programme | P |
| 8 | Processing backups under an alternate (lab: Jackpot) | `backupServices[]`, `serviceBackup{mode,delays}` | Backup leg of that alternate | `running_on_backup` when `activeState=Active` | P |
| 9 | Output-service alternates, backups, merges (lab: Soccer) | `OutputServices/BulkAlternates`, `Output_InBackup`, `mergedServices[]`; mode and delays: `OutputServices` `serviceBackup` | Group on the output: processed main, pass-through backup, backup chain dashed | Standby loss warns; on backup is its own state | N |
| 10 | Output TS dual streaming | output TS settings, two sockets (lab: none) | One output node with two legs | Leg loss WARNING | N |
| 11 | Same service delivered by two outputs (UDP + SRT, two destinations) | two output services or TSs; redundant only if the receiver groups them | Each delivery a node; downstream group shows both legs; one leg linked: "sender not found" stub | No redundancy claimed on the sender side | P |
| 12 | Same name versus a different programme as backup | `ts_backup` or alternates between differently named input services (lab: Nova, Jackpot) | Same name: another leg, stays simple. Different: backup-service box, dashed chain | The backup service's problem does not alarm the main service while the backup is off air; the backup input's loss and a degraded or dead backup chain are a group WARNING (section 3, backup chain health) | P |
| 13 | A backup shared by several mains | one backup source in 2+ groups | The entity appears in each group with its own role | Alarm per group | N |
| 14 | A backup that is also a main elsewhere | a standby source with its own service | Own service stays separate | Active-on-backup counts the chain for the main | P |
| 15 | Device HA pair or pool (Main/Backup/Single/LiveLive/N:1) | `Node/Status`, `backup.role`, HA groups | Existing pair/pool stage | lost, on backup, pool exhausted | Y |
| 16 | Cross-device chain with redundancy at each hop | groups per hop | Each hop its own group boxes, never a product of paths | per group | P |
| 17 | Fail-over and flapping | gauge/REST toggling | `failover`/`switch_back` events, one per stable change | 30 s hold-down | Y for backup chains |
| 18 | Configured but the standby is not receiving | `Input_TSLoss`/`Input_Svc_Loss` on the standby | Standby WARNING leg | `redundancy_lost` | Y per input |
| 19 | Alternate exists but disabled | `receiveMode` Off [A] | Leg greyed "disabled" | no warning | N |
| 20 | Field not exposed (older release, MEG) | missing keys | "state unknown (device does not report)", never invented | UNKNOWN, never OK | P |
| 21 | Reachability loss of one leg's device | `vdcm_unreachable` | Leg UNKNOWN; standby loss warns; active leg loss is ALARM | per group | P |
| 22 | Incomplete discovery | a list fails (`discovery_partial`) | "redundancy partially known"; groups never deleted by a failed cycle | | Y entities, N groups |
| 23 | Backup chain unresolved (no link) | missing link | stub "sender not found"; redundancy not claimed lost on that basis | | Y |
| 24 | Descrambled leg | `descrambledServiceId`, `routes` via `descrambled` (MEG) | counts as a leg owner | | P |
| 25 | ABR profile or packager HA | `highAvailability{synchronizationMode,Id}` | packager pair | per group | P |

## 3. Target design

**One concept: a redundancy group** `{owner, level, selection, policy, legs[], parent}`. Levels: `input_ts`, `input_merge`, `input_url`, `svc_alternate`, `out_alternate`, `out_merge`, `device`. Selection:
`select` (the device picks one leg), `merge` (all legs carry), `none`. Policy: mode, activation, the two switch delays. A leg: `{entity, role main|backup|alternate|merged, index, parentLeg, programme same|other, upstream}`.
Each level is its own group box in the stage, so input and output redundancy never multiply into paths, and roles are per group (one entity can be a leg of two groups).

**Where the failover mode lives (per level).** The configured mode (Floating, NonRevertive, Revertive, Mixed) and the two delays (main to backup, backup to main) are a property of the *service whose backups they govern*, and each level has its own, separate setting:

| Level | Setting | Resource the monitor reads | Activation |
|---|---|---|---|
| `input_ts` | `tsBackup{tsBackupMode, delayMainToBackup, delayBackupToMain, backupActivationMode}` | `Sources/Backup` | `backupActivationMode` (Always, Auto) |
| `svc_alternate` | `processing.serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}` of the processing service | the processing lists (`LinearTranscodeServices` and so on) | none |
| `out_alternate` | `serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}` of the **output service** (API doc `OutputService_serviceBackup`, since V14_00_03; guide p.1003-1004, the "Output Service Backup" page, Service Backup Settings: Mode, Main - Backup Delay, Backup - Main Delay) | `GET /api/v2/OutputServices` | none |

The output service's setting governs the backup services assigned to its main, alternate and merged services (the `backupServices[]` of `OutputServices/BulkAlternates`); it is **not** the processing service's setting and not a copy of it (lab: the Transcode of The Gold Plaza has its own `serviceBackup`, the output service has another one, both default to NonRevertive 0 s / 10 s so they can look alike). It is not in the routing list (the v3 `outputService` of a routing item is a summary: id, name, sid, outputTS) and not in `BulkAlternates`, which is why it was unknown until `OutputServices` was read. An alternate (`alternateSources[>0]`) is program switching and has no failover mode; a group of alternates without any backup service therefore keeps no policy (the view says PROGRAM SWITCH), and so does a group whose device does not answer `OutputServices` (older release, guest account). `backupSwitching` ("Don't Switch to Backup Source in Service Loss") exists in REST only as the app default (`AppSettings` `creationDefaults.serviceBackupSettings`), so no activation is shown for service backups. The monitor only reads this: it never sets a mode.

**Stored versus derived.** The topology (groups, legs, roles, policy) is stored (a new table `redundancy_group`, additive migration 00029; `entity_edge` stays for the legacy model). The leg state, group state, active set and
the basis of the decision are derived live from `entity_status`, alarms, REST selection and reachability, and are not versioned.

**Membership (fixes D1, D2).** `service.Build` runs on the carry graph only (`processes`/`routes` role main, `contains`, profile and package links): no `alternate`, `backup`, `merge` or `ts_backup` edge unions services. A
leg input service with no carry route of its own becomes a `leg` member; a leg with its own route (Soccer pass-through) stays in its own service and the group references it. For each link into a leg source, the upstream
output services are matched to the owner's programme by name and service id (`sameProgramme`): same programme joins the owner service in parallel; another programme stays a separate service and the relation is derived
(kinds `ts_backup`, `svc_alternate`, `svc_backup`, `out_alternate`) with the chain drawn dashed. `same_service` and `never_merge` overrides keep working.

**Path v3 (additive).** `Stage.groups[]` and `Hop.lanes[].groups[]`, each `{id, level, selection, policy, owner, legs[]}`; `Node.role`/`Node.active` stay for compatibility. The stored hash covers topology and the
active legs only; health, alarm count, root cause, reachability and state are merged live when the path is served. Unchanged services keep their hash and get no new version.

**Active leg and conflict rule.** Evidence in order: REST selection (`activeBackupTS`, per-alternate `activeState`); the gauge (`Input_InBackup`, `Output_InBackup`); leg health (`Input_TSLoss`, `Input_Svc_Loss`, alarms); device
role and reachability. `merge` groups: all reachable legs carry. The gauge decides whether the group is in backup when fresher than REST; REST decides which leg when at most 30 s old; if only the boolean is known the group
shows "on backup (leg unknown)"; a conflict longer than 5 minutes raises an INFO monitor alarm `redundancy_state_unknown`. No signal at all means "main carries (inferred)". The state call runs every 30 s per device (setting),
adding 4 calls per 30 s ([`DEVICE_LOAD.md`](DEVICE_LOAD.md)).

**Alarms, impact, health.**

| State | Condition | Alarm / health |
|---|---|---|
| OK | main carries, at least one healthy standby | none |
| Redundancy lost | carrying leg healthy, no healthy standby | `redundancy_lost` WARNING, service WARNING |
| On backup | carrying leg has index > 0 | `running_on_backup` INFO, service at least WARNING (protection rule); Floating and NonRevertive with all legs healthy: OK with a note; Revertive: WARNING until it returns |
| Backup unhealthy | the standby leg's own input lost | leg WARNING plus `redundancy_lost`; the main's health otherwise unchanged |
| Backup lost by its chain | an external standby leg (the backup is another device's service): the chain behind its sender (that programme's input, blocks and the output that feeds the leg) is in ALARM | leg `lost`, reason `feed chain: <node> <alarm>`; `redundancy_lost` WARNING (subject "Backup lost", names the leg, the programme and the failing block); `backupIssue` `lost`; the main service's own health is not touched |
| Backup degraded | the same chain is in WARNING | leg `degraded` (counts as not lost, never switches); group WARNING, `backupIssue` `degraded`; `redundancy_degraded` WARNING ("Backup degraded"); clears when the chain is OK |
| Backup chain UNKNOWN | a device of the chain does not answer | leg unchanged, the feed is shown and the reason says unknown; no alarm of this rule (the monitor's `vdcm_unreachable` covers the device) |
| Both lost | no healthy leg | `redundancy_exhausted` critical, service ALARM, even when northbound alarms are disabled |

**Backup chain health (owner rule, 2026-11-11; it replaces the former "Backup chain issue: indicator only").** "If the backup's chain is degraded the group should be in WARNING: backup lost." A leg whose input is fed by another device's service (`RLeg.upstream` `external`, the sender in `candidates`) is judged by its own input on this device **and** by the chain that makes the stream on the sender device: that programme's input, blocks and the output that feeds the leg, in signal order, each with its live health (`LegState.feed`, `LegFeed`). The chain is read from what is already loaded (the correlation link into the leg's source, the live path of the backup service, `path.AncestorsOf`, its open alarms and the reachability of its devices); nothing is asked of a device. Only the chain of that programme is taken, never the rest of the sender device, and only what carries (an input of the backup service that is not carrying, the standby device of a pair, the receive-only end are left out). The rule (`redgroup.applyFeed`): chain ALARM makes the leg `lost` with the reason `feed chain: <node> <alarm>`, chain WARNING makes it `degraded` (counts as not lost for the state selection and for switching), chain UNKNOWN changes nothing but the reason. A standby that is lost or degraded makes the group at least WARNING (`GroupState.backupIssue` `lost` or `degraded`, never ALARM from this alone, state kind unchanged except the existing `redundancy_lost` rule); a degraded or lost carrying leg changes the group only through the existing rules, a degraded carrying leg is a note. A carrying leg whose own gauge says the signal is there is `degraded`, not `lost`, on a chain ALARM: a leg that carries must never turn `lost` (and a group `both_lost`, an ALARM) on the word of another device's chain; the service's own alarms say a real loss. Merge groups keep their merge rules (a degraded leg is not lost; `backupIssue` is not set). The chain may flap, so the worst health of the last 30 s is the health of the chain (`path.FeedHoldDown`); the alarms add the usual two-evaluation debounce. The monitor still never changes how a backup is configured; Floating and NonRevertive on the former backup stay OK with an INFO note; a backup service's problem does not alarm the main service unless the backup is on air (the chain alarms are not bound to the main's members), but the redundancy WARNING on the group is wanted. Alarms: a lost backup is the existing `redundancy_lost` (key `red|lost|<groupId>|<leg>`) with the feed reasons; one new kind, `redundancy_degraded` (key `red|degraded|<groupId>|<leg>[|<sub>]`, WARNING, category `redundancy`), clears by itself.

Impact rule: an alarm on leg L has impact `service` if L carries or no healthy alternative exists, else `redundancy`. The derived impacts while a backup service is on air (built for the TS backup) generalise to all relation
kinds with the same 30 s hold-down. Alarm keys become `red|lost|<groupId>|<legEntity>`; open redundancy alarms with the old keys clear and reopen once at the switch.

**Identity.** Membership no longer widens through redundancy, which removes most churn. `Reconcile` gets a veto (a stored service is not merged into another when each holds delivery entities of different programmes), and
the anchor comes from the main-flow members. The Syncer is not reduced now (single writer is a later step).

**UI.** A plain group draws as today. The same-name main/backup case stays simple: another input letter in the same box with `MAIN · ACTIVE` and `BACKUP · STANDBY`. A group with another-programme backup shows the standby leg
with the chip "Backup service: <name>" and the dashed chain (up to 5 chains). The group header shows level, mode and state (OK, ON BACKUP, REDUNDANCY LOST, BOTH LOST). `Unresolved` stays for real failures only.

**Kept, replaced, deleted.** Kept: adapter fetch, DTOs, keys, `entity`/`entity_edge`, links, rules, `tsbackup.go` identity, lanes, receive-only, merged-service groups, HA/active-active, `alarm.Monitor` and the incident
engines, UI flow rendering, the backup-service decisions. Replaced: the `service.Build` edge set, `inputLegs`, `sourceBackupLegs`, the input level of `redundancy.Evaluate`, the relation SQL (generalised),
`Origin.alternates`. Deleted: the unused `service.redundancy` write path (the column stays, derived at read), the single-role map. Only the redundancy and leg subsystem is rewritten; correlation, the alarm engines and the UI
foundations stay.

**Cutover.** A setting `redundancy_model` (`legacy` default, `shadow`, `groups`). Shadow computes the new membership and path next to the old, shows nothing and records a diff. A dry-run tool (`corrplan`) lists the
creates, retires and forwards for the whole lab. The switch needs the owner's approval of that diff (The Gold Plaza splits into three services: it keeps The Gold Plaza, Jackpot and Soccer are recreated, history stays on
the old rows). Rollback is the setting back to `legacy`; old paths stay readable and `entity_edge` is untouched. If the new model errors, the old path is served and no service is retired.

## 4. Expected result for The Gold Plaza after the fix

* Stage 1, device Source: `IN TSFILE :25050 (GOOD.trp)`, Transcode "The Gold Plaza", `OUT SRT :26013`; Jackpot and Soccer are not in it.
* Stage 2, device xCoder 01, lane "Transcode · The Gold Plaza", three group boxes: **input TS group** (Floating, Always, delays 0 and 10): leg A `SRT caller :25011` carrying, leg B `SRT caller :55012` standby with the chip
  "Backup service: Nova Tournament" and its dashed chain from Source `OUT :26010`; **service alternate group**: main input service The Gold Plaza carrying, backup Jackpot (UDP 233.30.1.4:50000) standby with the chip "Backup
  service: Jackpot"; **output alternate group** on `:26007`: processed carrying, backup Soccer pass-through standby with the chip "Backup service: Soccer".
* No Unresolved stub; all group states OK; the service is not protected; Soccer, Jackpot and Nova Tournament stay their own services.

## 5. Verification

Golden tests from the corpus (`cmd/corrfixture`, `internal/correlation/testdata`): re-export `whole_lab` and review the diff (the Gold Plaza cluster splits into three), new corpora `svc_alternate_backup`, `out_alternate`,
`shared_backup`, `same_programme_alternate`; v3 goldens per case, v1 and v2 goldens unchanged; `service/build_test.go`: alternate and backup edges do not union. Regression guard: every live lab service before and after, in
shadow mode and in the dry run, byte-identical except the additive fields. Simulator scenarios move `activeBackupTS`, per-alternate `activeState`, `Input_InBackup`, `Output_InBackup`, `Input_TSLoss` and `receiveState`, with a
scripted flap, three backups, a Floating swap and a hitless merge with one leg lost. Alarm tests: standby lost, main lost and standby carries, both lost with northbound disabled, backup chain issue on standby is a group WARNING (lost or degraded, owner rule of 2026-11-11) and changes nothing for the main service, flap, Auto idle standby, standby device unreachable, backup index 2 of 3, stale REST versus fresh gauge, shared backup in two groups.

## 6. Decisions taken (defaults; the owner can change them)

**Rule (owner, 2026-11-11): the monitor never changes how a backup is configured.** The redundancy mode (Revertive, NonRevertive, Floating), the activation, the delays, the alternates and the backups are read as configured and respected: the monitor adds no write call for them, offers no remediation, and does not
treat the configured behaviour as a fault. A Floating or NonRevertive channel that has switched to its backup and stays there is working as configured: it is OK with an INFO note, never a warning, and the monitor does not ask for a revert. Only a Revertive channel warns
while it runs on its backup, because by its own configuration it should return. The state evaluation reads the mode from the device and never assumes one.

Floating and NonRevertive on the former backup: OK with a note, Revertive: WARNING. Activation Auto: an idle standby is normal (to verify against the API reference). Programme identity by name and service id, with a
reserved hook for an operator declaration. Single writer for service rows: not now. State leaves the path hash and is merged live. Backup chains per service: 5. State call every 30 s, configurable. Regression guard: all live
lab services. No operator-declared output destinations now. The switch from `legacy` waits for the owner's approval of the dry-run diff.
