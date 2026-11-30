# PROPOSAL: a service that is the backup of another service

**Status: built (phases 1 to 5), not deployed.** Written as a proposal; the implementation follows it, with the deviations listed at the end. Written 2026-11-10 from a design review (software architect agent, code read-only) and the owner's decisions in
section 2. Facts about the lab were read from the lab database; claims about the code are marked **V** (read in the code) or **A** (assumed, to verify
before building).

## 1. Problem

A backup does not have to be the same programme as the main. On the lab, device *Source* sends FIESTA on `233.30.1.3:50000` and Jackpot on
`233.30.1.4:50000`; device *xCoder 01* takes FIESTA as the main input and Jackpot as the TS backup of that main (`ts_backup` edge, the owner says it is
intentional). Today:

* the correlation links Source `OUT 233.30.1.4` to the xCoder backup input (0.99, automatic), but step 4a refuses to join Jackpot into FIESTA on purpose
  (`internal/correlation/tsbackup.go sameProgramme`: joining would put Jackpot's encoder inside FIESTA, mix the SLAs and merge the two list rows);
* `internal/path/edges.go unresolved()` therefore shows "Unresolved upstream: a stream feeds this input, but its service could not be matched" on the xCoder card,
  the backup row has no wire, the candidate is named only "Source", and the toolbar says "Links (1)";
* the xCoder backup input is a member of FIESTA (role `source`, through the backup group) and of Jackpot (role `receiver`).

The same-name case (main and backup carry one programme) is simple and works; it must stay exactly as it is.

## 2. Decisions (owner)

1. Both services stay in the list. Choosing Jackpot shows that it is used as backup for FIESTA; choosing FIESTA shows that Jackpot is its backup.
2. FIESTA's list entry carries the backup's health as a separate, informational indicator.
3. While the backup is active, Jackpot's entry says it is on air as backup for FIESTA.
4. The path of FIESTA shows the **whole** path of the backup service (Source included).
5. A backup that is on **standby** does not change FIESTA's health or alarms, except what already happens today: the loss of the backup *input* turns the main to
   WARNING (redundancy lost). That rule is kept unchanged.
6. An issue elsewhere in the backup chain, while on standby, is visible (path, list, details) but never changes FIESTA's health and never creates an alarm.
7. When the backup is **active**, FIESTA is on air with it: problems in the backup chain count for FIESTA, and an alarm in the chain notifies under **both**
   Jackpot's and FIESTA's notification rules.
8. At most 3 backup chains are drawn per service.
9. "Workflows" (a named group of related services) are **not** built now (section 9).

## 3. Model: a derived relation, nothing stored

For every `ts_backup` edge (main source M to backup source B, same device), let X be the live service that holds M (role not `receiver`) and Y the live
service that holds B or B's input service as `receiver`. When X and Y differ, the relation is **"Y is the backup service of X"**, with:

* `via`: the backup input entity, its device and label;
* `index`: the backup index, ordered, so N:1 backups are listed in order;
* `active`: `entity_edge.active` (**V**: `activeBackupTS == index`, adapter README), confirmed by the xCoder carrying (`ActiveInGraph` of X's graph, **A**);
* the backup service's own `health`, alarm count and worst issue (read from the same query).

When the backup has the same programme name, B joins X itself (step 4a), X equals Y, and **no relation exists**: the same-name case is untouched.

Why derived (**V**): the same reason a stored group was rejected for merged services (it races the syncer and goes stale at every rediscovery); it follows
rename, retire and forward for free; it needs no migration and no new path version; the stored path keeps its rule of having no UI-inferred fields.
Correlation (step 4a), the alarm engine and the merge of services stay as they are. `servicegroup` skips role `receiver`, so the two rows never merge (**V**).

API: `relations: [{kind: "backup_of" | "backed_up_by", serviceId, name, health, alarmCount, worstIssue, active, index, via: {entityId, vdcmId, vdcmName, label}}]`
on `GET /services/{id}` and, for the page only, on list summaries. `kind` is generic so a later kind (slate, regional variant) needs no new model.

## 4. What the owner sees

| Situation | FIESTA health | List | Details | Path of FIESTA |
|---|---|---|---|---|
| Backup standby, healthy | FIESTA's own | FIESTA: chip `Backup: Jackpot` (OK). Jackpot: chip `Backup for FIESTA` | Backup named | Jackpot's chain drawn dashed (standby) |
| Backup standby, backup *input* lost | WARNING (today's rule) | as above | existing redundancy note | as above, input marked |
| Backup standby, issue elsewhere in the backup chain | **unchanged** | chip `Backup: Jackpot ▲ ALARM`, separate shape and word, never merged into the health badge | Banner "Backup service Jackpot has an issue: ... FIESTA is not affected while it is on standby", with an Issues section | failing blocks and edges red or amber, even though dashed |
| Backup active | FIESTA includes the chain's problems | FIESTA: `Backup active`. Jackpot: `On air as backup for FIESTA` | Banner "FIESTA is on air with Jackpot"; a note in FIESTA's protection notes | Chain drawn live, not dashed |

List chips use the same truncating behaviour as the merged-service chip. Several: `Backup for 2 services`, names in the tooltip and for screen readers.
State filter and sort stay on FIESTA's own health; an optional filter `backupIssue=true` can come later. The list adds one query over the rare `ts_backup`
rows for the page ids only: paging and counts stay in SQL.

### Path of FIESTA (the whole path of the backup service)

* **Server, read time, no stored change.** New composition next to `Union` in `internal/path/shared.go`, wired in `shared_store.go`. It loads the latest stored
  path of each backup service (up to 3), **cuts** it to the ancestors of the backup input B (`path.AncestorsOf(graph, entityID)`, a reverse walk over
  `Graph.Edges`; the same helper is used by the engine in section 5), aligns it **explicitly** (the two Source branches share no entity, so `align()` cannot do
  it: the chain's last stage is placed one stage before B's hop; `unionBuilder.add` gets an optional forced shift), merges hops of one device and stage
  through `mergeHop`, and stamps every drawn element with the backup service id (`stamp`, **V**). The envelope gets `Shared.Backups:
  [{serviceId, name, health, active, viaEntityId}]`. Nothing is added to the stored graph.
* **Standby** sets `Active=false` on the drawn elements, so the existing dashed `STANDBY` treatment applies **while their health marks stay** (the UI must not
  hide them). When active, the chain keeps Jackpot's own activity.
* **UI.** A ribbon `BACKUP SERVICE · Jackpot` with an Open link on every owned element, a dashed outline, and owner chips on the shared Source card, like the owner
  chips of merged services. If a chain cannot be drawn (no lanes, over the cap) the UI falls back to one small dashed **Backup service** box:
  `Jackpot · from Source OUT 233.30.1.4 · OK`, with Open and Why? links, and the wording of the old Unresolved stub changes to say a different programme is on the
  backup input.
* The Jackpot side: its receive-only end card says "Used as backup input for FIESTA" (standby or ACTIVE) instead of "Received, not forwarded".
* **Check before building (A):** FIESTA's stored path may colour the backup input or the xCoder hop with the alarm's health. A standby problem must read as the
  backup's issue, not as a fault of FIESTA.

## 5. Engine: when the backup is active, FIESTA counts the chain

Verified problem (**V**): an alarm on Source's Jackpot output reaches FIESTA only if that entity is a `service_member` of FIESTA. `incident/store.go loadTopology`
builds `Positions` from `service_member`; `compute.go` derives `alarm_impact` from them; the health SQL (`service/health.go servicesSQL`) and the notifier
(`notify/pgstore.go loadServices`) both read `service_member` only. Adding the chain as members of FIESTA would leak a new role into `servicegroup`, the path
loader, the syncer, masks and explain: rejected.

**One mechanism: derived positions.**

1. `loadTopology` gets one small query for active relations (edge kind `ts_backup`, `active = true`, X, Y, B). For an alarmed entity that is a non-receiver
   member of Y and lies in `AncestorsOf(graphs[Y], B)`, and is not already a member of X, it adds `Position{ServiceID: X, Active: true}`, only when the edge
   flag **and** `ActiveInGraph(graphs[X], B, ...)` agree (the xCoder itself carries). While on **standby no position is emitted**, so the real membership of B
   in FIESTA is untouched and a lost backup input still gives `redundancy` impact and WARNING exactly as today (**V**: `compute.go`, `!p.Active`).
2. `compute.go` needs no change (a pure function of `Positions`): an `Active` position gives impact `service` for X. `apply` already writes
   `alarm_impact(alarm, X, 'service')` and `incident_service(incident, X, 'service', since)`. **No migration**: the existing impact value is reused (a new value
   would relax three CHECK constraints, precedent migration 00024).
3. **One incident, one root cause** (**V**: grouping by root). FIESTA is added to the same incident; because the number of affected services grows, the incident
   escalates (`incident_escalated`, `ack_stale`): an acknowledgement does not cover FIESTA being hit. That is intended.
4. **Health.** `servicesSQL`'s `alarms` CTE gets one branch: `alarm_impact` rows with impact `service` and no matching `service_member`, joined to the open
   alarm, reusing the existing `alarmed`/`warned` expressions. Fail-safe: if the engine has not written the row yet, FIESTA is not affected; health is a boolean
   "any", so nothing is counted twice. `causeAlarmSQL` (`service/history.go`) uses the same fragment so FIESTA's state interval gets a cause alarm; the SLA, which
   reads `state_interval` (**V**), includes the time FIESTA is on air with a failing chain (intended).

**Notifications need a change in `internal/notify` (verified; a correction to the docs).** `ARCHITECTURE.md` (§8.5, "notifications are about incidents") does
not match the code: `notify/engine.go plan` works per alarm event (`EventFor` maps `raised`, `cleared`, `flap_start` only), the services a rule sees come from
`loadServices` (reads `service_member` only), the rule matches `AlarmFacts.Services`, and the dedupe key is `event:alarm:rule:channel`. So:

* `loadServices` also returns the derived services (`alarm_impact` with impact `service` and no `service_member` for the alarm's entity), through the shared SQL
  fragment. A rule scoped to both services matches once; a FIESTA-only and a Jackpot-only rule each send one message; nothing is sent twice.
* **Timing gap.** The notifier plans on `alarm_event` rows and the incident engine writes `alarm_impact` up to 3 s later (and an alarm can be raised before
  the backup became active). Fix: when `apply` adds a service to an open alarm it writes an `alarm_event` of kind `bound` (**V**: the kind is allowed by the
  CHECK in migration 00001 and 00008), `EventFor` maps `bound` with a `serviceAdded` payload to `EventOpen`, and the dedupe key equals the original open key, so
  rules that already notified do not repeat and only the new rule sends.
* The alarm lists per service (`query/listfilter.go`, `live/feed.go`) also read `service_member`; they read the shared fragment so FIESTA's Alarms tab lists the
  chain's alarms while active.

**Transitions** (the derivation is recomputed every engine cycle, 3 s; the existing diff logic in `apply` does the rest, **V**):

| Event | Effect |
|---|---|
| Backup becomes active during an incident | FIESTA joins `incident_service` and `alarm_impact`, one escalation, health follows within the 5 s refresh |
| Back to standby, edge removed, backup service retired | FIESTA leaves; `until` set, row deleted, health drops back (`loadTopology` filters `retired_at IS NULL`) |
| Failover flapping | an in-memory hold-down in `Engine` (like `lastProtected`): a relation counts as active while the edge is active or was in the last ~30 s (tunable, **A**), so rows do not churn and escalate on every flip |
| Rename | nothing stored depends on names |

Maintenance and silences: `CoversAlarm` needs every affected service in scope (**V**), so a window on Jackpot alone does not mute an active-chain alarm
(FIESTA is on air); a silence on either service silences the alarm. A window on FIESTA puts FIESTA in MAINTENANCE. Alarm masks are unchanged. Device-level alarms (a
Jackpot-only device that is unreachable) were left out of the first build; they are covered now, from the ancestors' devices (section 11).

## 6. Edge cases

One backup shared by several mains: one relation per main, Jackpot says `Backup for 2 services`, one annotated receive-only card per device. N:1 backups:
`Backed up by 2`, ordered by `index`, the active one marked. A backup that is also a main elsewhere: both directions, one level only. Chains and cycles: one
level only, no transitive closure, so cycles are harmless. A backup with its own downstream consumers: they stay in its own path and are not drawn in FIESTA's.
A backup of another device pair: the relation comes from membership, not from the device; twin edges on both HA devices give two `via` entries, de-duplicated
per (X, Y). Delete, retire, rename: nothing is stored, nothing dangles.

## 7. Phases

| Phase | Content | Size | Migration / stored path / engine |
|---|---|---|---|
| 1 | Relation SQL, `relations` in detail and list, chips and banner, receive-only wording, `explain.go notJoinedReason` wording | small to medium | none / none / none |
| 2 | Backup chain in the shared path (`AncestorsOf`, cut, forced-shift compose, cap 3, `Shared.Backups`), ribbon, dashed standby with health marks, fallback box | medium to large | none / none / none |
| 3 | Derived positions in `loadTopology`, hold-down, health SQL branch, `causeAlarmSQL` | medium | none / none / incident engine and health SQL |
| 4 | `loadServices` with derived services, `bound` late event, alarm lists per service | medium | none / none / notify |
| 5 | Docs: `ARCHITECTURE.md` (§7.3 step 4a, a "Backup service" paragraph, §8.3, §8.5 with the correction of "notifications are about incidents"), `API_SPEC.md`, `UI_DESIGN.md`, `TEST_PLAN.md` | small | none |

Order: 1, then 2 (both read-only: no engine, no migration, safe to deploy alone), then 3 and 4 **together** (phase 3 alone gives health and incidents but no
FIESTA notification). Phases 3 and 4 are the only ones that touch engines. Verify before building: that `alarm_event` kind `bound` is accepted by the current
constraint (**A**), and the path colouring of a standby problem (section 4).

## 8. Risks and tests

* Double incidents: none (**V**, grouping by root); test the same alarm set with and without the position gives the same incident ids.
* Notification fan-out: at most one message per rule and channel, late `bound` dedupes by key; test rules scoped to both, to FIESTA only, to Jackpot only.
* Merged-service groups (**A**): X is a real member id, the group health is the worst of its members; test with a merged FIESTA.
* Performance: one extra small query per cycle on rare rows, one extra graph only when an active relation exists.
* Regression: the five lab services must be byte-identical when no relation is active (no derived rows); golden tests for the same-name backup (stored path
  hash and shared path hash unchanged); SQL integration tests for relation counts, paging and the health branch; `compute_test` cases with derived positions;
  integration for active, standby, hold-down, retired backup and removed edge; `causeAlarmSQL`; notify with derived services and the late event; UI tests
  for the ribbon, chips and banner (375 px list), and a test that Jackpot and FIESTA stay two rows.

## 9. Not proposed: workflows

A named group of services (main, backup, slate, regional variants) would be a third grouping next to the merged service and the channel group, with heavy
list semantics (roll-up, paging, counts, filters, maintenance expansion); a standby backup's alarm would colour the whole workflow, which contradicts
decision 5; an operator-defined group goes stale when services retire or split; it solves no need stated so far. If slates or regional variants become real,
add a derived **Related services** panel on the detail page, and optionally a `relatedTo=<id>` list filter, on the same relation primitive. Never as the
default list.

## 10. Open items

1. Maximum backup chains per service is 3; the hold-down of about 30 s is a starting value.
2. Wording to confirm in the UI: `Backup: Jackpot`, `Backup for FIESTA`, `On air as backup for FIESTA`, "Backup service".
3. (Closed) A device-level alarm of a Jackpot-only device now affects FIESTA while the backup is active (section 11).

## 11. As built: deviations from this proposal

* An alarm on the backup service's own **standby leg** (`ActiveInGraph` of the backup service's graph is false for the entity) gets no derived position, so the main is not raised to ALARM by a part that does not hit the backup service itself.
* `GET /services/{id}/shared-path` also has `backupsOmitted` (chains left out by the cap of 3); a backup that cannot be drawn is in `skipped` as `{id, name, reason}`; after a chain is drawn the server removes the `unmatched_service` marker on the backup input from the picture.
* **Device-level alarms (added after the first build).** An alarm on a device itself (the monitor's `vdcm_unreachable` and `vdcm_not_ready`: no entity, impact through `VDCMServices`) reaches the main while the relation counts as active, for the devices that carry an active part of the backup service's chain: the devices of the hops that hold an active input, output or block among `path.AncestorsOf(graphs[Y], backupInput)` (`incident/backup.go chainDevices`, `derivedDevices`). A device counts only if the backup service has a live member on it (so the alarm hits the backup service itself) and the main has no member on it (a main that has one is hit already, or only warned as a receiver, and keeps that: this excludes the xCoder). The main is added to `Input.VDCMServices` of that device, so `Compute` is unchanged and the impact is `service` (the device-level rule never gives `redundancy`). Same hold-down, same incident join and escalation, same `bound` event (`serviceAdded`) when the main is newly added to an open alarm; on standby nothing. `service.DerivedImpactSQL` returns these rows too: its condition for an alarm with a NULL `entity_id` is "the service has no member on the alarm's device"; the column `entity_id` may be NULL, `alarm_id` and `service_id` keep their meaning, so health, `causeAlarmSQL`, the alarm lists and the notifier read them unchanged (the notifier's `loadServices` was changed to include device-level alarms).
* **Protection notes.** A main whose relation is active gets the note "Carrying a different programme: on air with Jackpot (xCoder 01)" (`service.BackupNotes`, `BackupActiveNote`; the device is the one that takes the backup input), next to the existing "takes its backup input" note: the main is protected and WARNING while on air with the backup, and the notes are the explanation of that WARNING (`query/protection.go withNotes` fills them for protected services only). A backup service with an issue on standby gets **no** note on the main: the notes are tied to health (they explain a WARNING that no alarm gives, and only for protected services), the standby never touches the main's health, and the issue is already shown by the list chip, the detail banner and the path marks.
* **Read-side views (added after the first build).** The alarm timeline (`alarmtimeline.Intervals`), the service timeline, the open alarm count and worst issue of the service summaries (`openServiceAlarmsSQL`) and the free-text alarm search (`alarmTermSQL`) read `service.DerivedImpactSQL` next to `service_member`, each alarm once. The notifier's `loadServices` also gives a device-level alarm its derived services. Deliberately unchanged: alarm masks, retention purge scoping (safe direction), the metrics charts, maintenance window membership, and the `alarmCount`/`worstIssue` of a relation entry (member-based). Known: a derived alarm's events show on the main's timeline for the whole requested window, including before the backup went on air.
* Not covered: host alarms that are not the monitor's vDCM-level ones (`vdcm_unreachable`, `vdcm_not_ready`) have no impact on any service today, so they are not derived either.
* The protection notes are not extended on the UI side (they come from the server); the on-air banner carries "FIESTA is on air with Jackpot".
