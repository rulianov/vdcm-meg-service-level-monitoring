# Design: pair name join

Owner's decision: *join services by name and same input, only if it is a pair, active/active or active/inactive (standby).*

Status: implemented in `internal/correlation/nametwin.go`, switched on by default, with a kill switch.
Spec text: `docs/ARCHITECTURE.md` §7.3 step 5. API: `docs/API_SPEC.md` (`/correlation/explain`, `/settings/redundancy-model`).

## 1. The problem

HA group `oci` of the lab (type `pair`, mode `active_active`) has the identical service chain on both devices: input service `TSX` (service id 1) fed by
the source `SRT listener :10000`, processing service `TSX`, two output services `TSX` on `HTTP :0` and `SRT :26000`. There is no `sync_id` and no
`channel_id`, and an SRT listener input has no stream key the two devices share, so none of the existing twin keys fires. The correlation engine kept two
services; the one on the backup device had a lone hop on leg `backup` and showed WARNING "running on backup" in a pair that is active/active, because the
path builder applies the pair mode only to a stage that holds two hops.

## 2. The criterion (exactly as built)

The unit is the *segment*, the single-device service the builder (`service.BuildWith`) makes. Two segments `a` (device A) and `b` (device B) are name twins when
all of this holds:

1. **Pair.** A and B are the two devices of one HA group with `ha_group.type = 'pair'` (either mode) and that group has exactly two devices. Never a pool,
   never two groups, never a device outside a group (a device declared main or backup without a group has no group), never a group whose type the snapshot
   does not state.
2. **Same name.** The set of the folded names (`strings.ToLower(strings.TrimSpace)`) of the carrying output services, decode outputs and processing services of
   the segment is non-empty and the same on both sides. Legs and receive-only members are not carrying and are not compared.
3. **Same input.** Every carrying input service of `a` has its own counterpart in `b` (and the other way round, so the number is equal) with
   - the same input service name (folded),
   - the same input protocol (the source's protocol, upper case),
   - the same configured **address key including the port**: UDP the group and port (`233.1.1.1:5000`, `unicast :5000` without a group); SRT and RIST
     listener the local reception port (`listener :10000`); SRT and RIST caller the remote host and port (`caller 10.0.0.5:9000`); Zixi, RTMP, HTTP and ABR the
     stored stream keys. An input whose address is not configured (a listener without a reception port) cannot be compared: no join,
   - the same service ID, **when both have one** (a service id on one side only does not block).
4. **Unique.** The folded name set occurs exactly once among the segments of A and exactly once among those of B. Two services of one name on a device,
   whatever their inputs, are `ambiguous`: nothing is joined and Explain carries the note `ambiguous`.
5. **The other keys win.** If the pair is already joined by `sync_id`, `channel_id` or the input key and service id, nothing is added (the verdict is "also
   twins by ..."). If one of the two services is already joined by those keys to a *different* service, the name twin is dropped. If both hold `sync_id`
   values that share none, or both hold `channel_id` values that share none, the name twin is dropped. A `sync_id` or `channel_id` on one side only is no
   contradiction. A `never_merge` override still holds (the union refuses).

The edge is an ordinary twin edge of weight 0.85 (below the others, so in an oversized component it breaks first), kind `twin`: the two segments share a
stage, `XService.Twins` counts it, the component is one service.

It is computed from stored configuration only: names, inputs, groups. It reads no health, no `node_active`, no reachability and no alarm, so a failover or a
dropping device never joins or splits anything.

## 3. What it deliberately does not join

- Pools, unrelated devices, devices of two groups, devices outside a group, groups of three or more devices.
- Two services of the same device. Several services of one name on a device (ambiguous).
- Same name with a different input (another port, protocol, caller host, UDP group, input service name, or a service id that both have and that differs).
- Same input with a different name (output, decode output or processing service name).
- Services whose input cannot be compared (no known source, no configured address, no input service: loop-through streams, packagers).
- Anything the other twin keys or an override decided differently.
- Any service in a device without the pair type in the stored `ha_group` (the corpus files that predate the rule carry no type; they are never joined).

## 4. Failure modes

| Mode | Cause | What the rule does | Mitigation |
|---|---|---|---|
| Wrong join | Two different programmes with the same name and the same input on the two devices of a declared pair (say, the operator uses the pair as two independent regions) | They are one service | The group is the operator's statement that the two devices are twins; `never_merge` on the two entities; kill switch; change the group type to pool |
| Flapping join and split | A name or input edit on one device, a partial discovery that drops a service of one device for a cycle | Joins and splits follow the configuration, one run later. The criterion has no health input, so health never flaps it | Same property as every other twin key. A split-off part gets a new service id once; a later re-join retires it again with forwarded_to |
| Ambiguity | Several services of one name on a device | No join, note `ambiguous` in Explain | Rename one; or give them a `sync_id` |
| Missed join | A renamed output on one device, a listener on another port | No join (conservative) | Fix the configuration or declare `same_service` in an override |
| Group edit | Group deleted, member removed, type changed to pool | Split (section 6) | Intended |
| Wrong group type in the snapshot | `HAType` missing | Rule does nothing | None needed: it fails closed |

## 5. What happens to the retired row

The merge goes through the existing machinery (`Reconcile`, `apply`), unchanged. Findings, each proved by a test:

| Thing | What happens | Test |
|---|---|---|
| Service id | The **oldest** stored row (`created_at`, then id) among those that hold members of the merged service keeps its id; the other is retired with `forwarded_to` = keeper. Not the smallest member id. | `TestPairNameJoinMergesRetiresAndSplits` |
| Name | Derived names follow the computed name (`TSX`); an operator name stays. A delivery-member row of another name is retired without a forward (veto); here both are `TSX` | same |
| Tags | The keeper gets the union (`service.CarryTags`: own first, no repeats without case, cut at the limit), audited as `service.tags_carried`, once; the retired row keeps its own | same |
| Masks, silences, maintenance windows naming the retired row | Moved to the keeper in the same transaction (`FollowForwards`, audited as `service.forward`); a window that names both is deduplicated | same |
| Notification rules | They match by service tags, which are united, not by service id. The notifier lists live services only | tags test above |
| Alarms | An open alarm on an entity of the retired row has `alarm_impact` to the keeper after the next incident cycle and none to the retired row; the health of the keeper shows it | `TestPairNameJoinMovesAlarmsAndIncidentsToTheKeeper` |
| Incidents | The open incident's `incident_service` row moves to the keeper in that cycle; resolved incidents keep the retired id as history | same |
| SLA and KPI history | `kpi_daily` rows and closed `state_interval` rows stay on the retired id; the open interval of the retired row is closed at the retirement; the keeper's rows are untouched. The keeper's figures are its own history plus, from the join, both devices. Retired rows are listed with `includeRetired`; `GET /services/{id}` follows forwarded_to | `TestPairNameJoinMergesRetiresAndSplits` |
| Path | The keeper has a path with one stage per level and both hops; the retired row's old versions stay | `TestPairNameJoinPathAndRedundancy` |
| Events | `merged` events on both rows (`correlation_change`) | `TestPairNameJoinMergesRetiresAndSplits` |
| Alarm history of closed alarms | Stays bound to the retired row | design; no row is rewritten |

Not moved, by design: closed alarms' impact rows, resolved incidents, `kpi_daily` and `state_interval` of the retired row. They are history of a service that
existed on its own.

Stage and protection need no change (checked in `TestPairNameJoinPathAndRedundancy`, legacy and groups model): the merged service has one stage with
redundancy `pair`, both hops, `haGroup.mode = active_active` for that mode, no `running_on_backup`, no `redundancy_lost`, not `protected`, health OK; for
`active_standby` the backup hop is inactive and quiet, and when the main fails and the backup carries the usual backup rules apply (`protected`,
`running_on_backup` in the legacy model).

## 6. Switching off and rollback

**Kill switch.** `pairNameJoinOff` on the setting `redundancy_model` (`PUT /api/v1/settings/redundancy-model`, administrator; the body replaces the whole
setting, so repeat `model` and `fastLoopSeconds`, except this key: a body without it keeps the stored value, REVIEW M2). Default `false` = the join is **on**; a stored value without the key leaves it on. `true` switches it off at the next
correlation run (cache 5 s plus the engine interval; the engine fingerprint includes the switch so the run is not skipped). The audit action is
`settings.redundancy_model.update`. It does not depend on `model` and applies in the legacy, shadow and groups models.

**Turned off, or group deleted, member removed, type changed to pool, names or inputs diverge.** The component splits again, the way every twin split goes:
the keeper keeps the part that holds most of its delivery members (the tie goes to the anchor), the other part is a **new** service id (a retired row is
never revived), starting with the union of the tags, with `split` events on both. What was forwarded to the keeper (masks, silences, windows) stays on the
keeper and does not return to the split-off row; an operator re-creates a scoped one if needed. The history of the joined period stays with the keeper.
A run after the split changes nothing (tested), and turning the rule back on joins again and retires the new row into the keeper.

**Binary rollback.** The stored services are ordinary rows; an older binary computes two services again and reconciles to the split above. Nothing in the
schema changed.

## 7. Stability

- No churn: a run on unchanged inventory writes nothing; a rediscovery with the same inventory writes nothing and keeps the ids (tested, both models).
- Sticky like the other joins: the join is held by the keeper's members through `Reconcile`; one extra stored row never changes the verdict.
- Order independence: tested with shuffled snapshots; the result is a function of the snapshot.
- Mode changes of the group (active_standby to active_active) do not touch the join (tested).

## 8. Proof that nothing else changes

- `TestNameTwinChangesNoExistingCorpus` (pure): every corpus, in the legacy and in the groups model, with its HA groups typed as a database types them (two
  devices = pair, more = pool), gives identical links, services (name, devices, stages, twins, members), classes, anchors and the service plan (ids kept,
  created, retired) with the rule off and on. Only `pair_name_twin_tsx` differs.
- `TestNameTwinOnlyAgreesWithTheExistingPairs`: in `pylon_backup_source` and `whole_lab` (the Pylon DGW and Encoders pairs) the name twin looks at 16 segments
  of pair devices and every verdict is "twin: also joined by another key"; it adds no edge.
- `TestPairNameJoinChangesNoExistingCorpusInTheDatabase` (integration): each corpus is loaded into two scratch databases, settled with the rule off and on, and
  the live services (by member set, with name and roles), the number of retired rows, and the stored path of every live service (stages, redundancy, group
  and mode, hops, legs, activity) are equal. Only `pair_name_twin_tsx` differs: two services, each a single hop on its own device, become one service with a pair
  stage of both hops.
- The goldens of the existing corpora are untouched; `pair_name_twin_tsx` has its own golden pair.

The differences listed: **one**, the synthetic fixture of the lab TSX chains.


## 9. After the review (an internal note that is not part of this repository, docs/DESIGN_PATH_PAIR_ROBUST.md section 14)

- **Forward (M1).** The veto of `reconcile` that keeps two programmes apart compares the names folded and does not apply to a merge that comes from a
  name twin (`XService.NameTwins`) when either name is an operator's. A name twin is the same programme by construction.
- **Kill switch (M2).** A PUT without `pairNameJoinOff` keeps the stored value. `DryRun` and `cmd/corrplan` read the stored switch (the report shows the
  plan the engine would make now).
- **Address key (S1).** SRT and RIST: the stream ID; UDP: the SSM source addresses (`listener :10000 stream chan-1`, `233.1.1.1:5000 from 10.9.0.1`).
- **Overrides (S2).** A `same_service` override counts as a decided join: the name twin is dropped for a segment an override already joined elsewhere.
- **Stickiness (S3).** When a stored service already holds both segments, the join is kept while the name is ambiguous (a clone service appeared on one
  device; the held pair is the twin, the clone is not joined) or while the input cannot be read for a cycle (partial attributes). A different name or a
  different input still splits it. Without a stored join nothing changes.
- **History (S5).** The retired row's `kpi_daily` and closed intervals stay on it and are not merged into the keeper: the SLA curve of the service steps at
  the join (the keeper's figure is its own history plus, from the join, both devices).
- **What the join does not do.** It joins services, not stages: a chain link between the two devices survives it. The link between the two devices of a pair
  is now prevented where it arises (DESIGN_PATH_PAIR_ROBUST.md), so the join and the pair stage agree.
