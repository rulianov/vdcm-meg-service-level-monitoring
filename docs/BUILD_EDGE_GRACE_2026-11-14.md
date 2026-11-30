VERDICT: BUILT AND TESTED LOCALLY, NOT DEPLOYED (no lab access was used)
OPEN GAP: the 134 open `state_interval` rows of services already retired are not backfilled (owner's decision, see section 6)
ONE LINE: an entity that is only marked missing keeps its edges until it is removed, so a replaced or omitted output no longer becomes a transient one-member service; the Syncer now closes the open `state_interval` of a service it retires.

# Build: edge grace for marked-missing entities and the Syncer's state_interval close (2026-11-14)

Fixes the defect of an internal note that is not part of this repository (129 transient services on the lab since 12 November) as proposed there. Repo not under git, local work only: no deploy, no ssh, no lab SQL, no secret printed, no stream ID in any test or log. Scratch databases were named `edgegrace_<time>_<pid>`, created and dropped by me (none left).

## 1. Files changed

| File | What |
|---|---|
| `internal/discovery/plan.go` | `PlanEdges(prev, inv, known, held)`: new argument `held`, the refs of entities that are only marked missing; a stored edge with a held endpoint is not planned for removal. New `MarkedMissingRefs(prev, plan)` builds `held` from `EntityPlan.MarkMissing` (which holds ids). The contract of `PlanEdges` is documented in its comment. |
| `internal/discovery/apply.go` | `Apply` passes `MarkedMissingRefs(prev, plan)`; the delete of the edges of removed entities now counts its rows (`RowsAffected`) and `EdgesRemoved = len(ep.Remove) + edges deleted with removed entities`. Nothing else in `Apply` moved. |
| `internal/service/sync.go` | `Sync`, retirement loop: after `UPDATE service SET retired_at...` the open `state_interval` row of the service is closed (same statement as `correlation/store.go:519`, same transaction `tx`). |
| `internal/discovery/plan_test.go` | existing `PlanEdges` calls take `nil` for `held`; 5 new unit tests (section 4). |
| `internal/discovery/apply_integration_test.go` | `TestChangeAddAndRemove` updated (section 4). |
| `internal/correlation/edge_grace_integration_test.go` | new: the three end-to-end shapes. |
| `internal/service/sync_integration_test.go` | new `TestSyncerClosesTheStateIntervalOfARetiredService`. |
| `docs/ARCHITECTURE.md` | section 5.3 sync rules: new bullet on the grace of the edges (what is kept, what is still removed at once, the twins in one service during the grace cycle, the visible effects); data model row of `state_interval`: closed on retirement by both writers. |
| an internal note that is not part of this repository | section 10 "Fixed". |
| `docs/BUILD_EDGE_GRACE_2026-11-14.md` | this report. |

No migration, no schema change, no change in the engine, the builder, the API or the web.

## 2. The behaviour change, exactly

Chosen form: an argument to `PlanEdges` rather than a filter in `Apply`, because the rule is then in the pure planning code with the other edge rules, is unit tested without a database, and the contract (what is kept, what is not) sits in one comment.

* An entity that is absent from a successful inventory for the first time (`PlanEntities.MarkMissing`) is still live; its stored edges are now **kept**, whether or not the snapshot repeats them. They are deleted by the existing delete of the edges of removed entities (second consecutive absence), unchanged.
* Unchanged on purpose: an edge between two present entities that the snapshot no longer reports is removed at once; an edge the snapshot does report is added, updated or counted same whatever the state of its endpoints; the edges of a revived or reset entity follow the inventory as ever (a returned entity is in `ResetMissing`/`Update`, not in `MarkMissing`, so it is not held: an edge it lost while away is removed, one it still has stays); edges of entities already removed are not loaded at all (`loadEdges` filters `removed_at IS NULL`); edges with an endpoint of a failed kind were and are kept.
* `Result.EdgesRemoved`, the `edgesRemoved` field of the `discovery` event and the `edges_removed` log field:
  * first absence (grace cycle): **0** (was the number of the entity's edges);
  * second absence (removal): the number of edges that went with the removed entities (**was 0**, since they had been deleted the cycle before). An edge between two entities removed in the same cycle counts once.
  * Net: the same edges are reported, one cycle later, at the moment they are really deleted.
* `Result.Changed()` (unchanged code): a discovery whose only change is an entity marked missing is now `Changed() == false` (before: true, because of the edges). Consequences in `cmd/vdcm-monitor/main.go` `disc.After`: no peer refresh (`peers.Changed`), no `engine.Trigger()`, no `pathEngine.Trigger()` on that cycle; the periodic runs of the engine (15 s) and the path engine (30 s) still follow, and a pair partner learns of the change on its own 5-minute timer (corrected after the review, finding 5). This is right: topology, as every reader sees it, did not change. The Syncer still runs after every discovery. The removal cycle is `Changed() == true` (`Removed > 0`), as before, so the engine and the path engine run when the entity really goes. A grace cycle that also adds, updates or revives something is `Changed()` through those.
* Events: a discovery with only a marked-missing entity writes no `discovery` event any more (before: one, with `edgesRemoved N`, no `config_change`). `eventCount` and `writeEvents` were not edited; they follow the counters. The removal cycle writes the `removed` `config_change` and the summary, now with `edgesRemoved`.
* During the grace cycle the old and the new twin of a replaced output are both live with their edges and both belong to the programme's service (+2 members, the path shows two lanes), then the old one leaves (one `members_changed`). A deleted output stays in its service for the grace cycle (up to 5 minutes), then leaves; it never becomes a service of its own.

Second fix: `Sync` now ends the health history of a service it retires (`UPDATE state_interval SET to_at=$now WHERE subject_type='service' AND subject_id=$id AND to_at IS NULL`, in the same transaction, `now` being the Syncer's clock, as the engine's retirement uses its own). No other behaviour of the Syncer changed.

## 3. Readers of `entity_edge` and the verdict for each

Premise checked first: a marked-missing entity is already a live entity (`removed_at IS NULL`) for every reader today (entity loads, `service_member`, alarm binding). The change only gives it back the edges it had one poll earlier. So every reader below sees a state it already handles (the state before the omission) instead of a half state (live node, no edges). The only genuinely new situation is two same-named twins in one component for a cycle; it is covered by the end-to-end test.

| Reader | What it does with edges | Verdict |
|---|---|---|
| `internal/discovery/apply.go` `loadEdges`, `Apply` | the writer: loads edges of live entities, plans, deletes with removed entities | changed as described; verified by unit and integration tests |
| `internal/service/sync.go` `loadEdges` and `Build`/`buildDetailed` | components of one device (Syncer) | the point of the fix: the marked-missing output keeps its `routes` and `contains` edges, so it stays in its parent component; no isolated delivery node, no new service |
| `internal/correlation/store.go` snapshot (live entities and edges), `fingerprintSQL` | engine input; fingerprint hashes the edge rows | same fix on the engine side; the fingerprint no longer changes on a grace cycle (edges stay), and the engine is not triggered then either; verified end to end (0 created, 0 retired, identical live set) |
| `internal/correlation/dryrun.go` | dry-run snapshot and `redgroup.FromEdges` | same input as the engine; pure function of the edges; fine |
| `internal/redgroup/fromedges.go` | derives groups from edges (fallback) | pure; a held entity's `ts_backup`/`backup` edge stays for the grace cycle, so a derived group no longer flaps on a one-poll omission |
| `internal/redstore/loop.go` | comment only ("never writes entity_edge") | no read |
| `internal/service/relations.go` `BackupRelationSQL` (health, history, notify, query) | backup relations from `ts_backup` edges and `redundancy_group` joined to live entities and live services | relation stays through the grace cycle instead of vanishing for a poll; removal deletes the edge, so it ends as before |
| `internal/path/load.go` | in-device edges between members of one service, for the path | during the grace cycle an old twin keeps its edges, so its lane stays connected next to the new one (two lanes, documented) rather than a disconnected node |
| `internal/path/facts.go`, `internal/path/feed.go`, `internal/redundancy/facts.go` | `contains` parents of a leg endpoint (source of an input service, processing service of a profile) | a marked-missing leg endpoint keeps its parent for the cycle; consistent with `redundancy_leg`, which is dropped only when the entity is removed (`DropForEntities`, unchanged) |
| `internal/incident/store.go`, `internal/incident/groups.go` | upstream walk and leg impact for alarmed entities (flow kinds, `packages`, `contains`) | an alarm open on a marked-missing entity keeps its upstream chain for the cycle (before: lost at once, impact could jump between services); after removal it ends as before. Not reproduced with an open alarm; reasoned from the queries, which join only live entities |
| `internal/pids/store.go` | `contains` children of a TS and alarms of the TS and its contained entities | same: the edge stays for the cycle, identical to the state before the omission |
| `internal/thumb/store.go`, `internal/actions/store.go` | `contains` / all edges between members of one service | members of one service only; a twin keeps its edges for the cycle; no effect beyond that |
| `test/labexport`, `test/corpusdb`, `test/load/populate.go`, `cmd/corrfixture`, `test/corpusgen/redundancy_corpus.py` | fixtures and tooling that write or read the table directly | not touched; they never call `Apply` with a marked-missing entity |
| `internal/store/migrations/00001_baseline.sql` | table, index, truncate list | schema unchanged |

No reader was found that relies on "a live entity has exactly the edges the device last reported". The one rule of that kind in the system is the opposite one (`entity` is live while marked missing), which this change aligns the edges with. No stop condition was met.

## 4. Tests

Unit (`internal/discovery/plan_test.go`, no database):

* `TestMarkedMissingEntityKeepsItsEdges` (the lab swap: the old output pair keeps both edges, the new pair's two edges are added)
* `TestRemovedEntityLosesItsEdges` (second absence: nothing holds the edges)
* `TestVanishedEdgeOfPresentEntitiesIsRemovedAtOnce` (a marked-missing entity next to two present ones that lose their edge)
* `TestRevivedEntityEdgesFollowTheInventory` (reset entity: lost edge removed, kept edge unchanged)
* `TestEdgeOfAHeldEntityIsStillUpdatedWhenReported` (a reported edge of a held endpoint is updated, an unreported one kept; the vanished edge of present entities still removed)
* existing `TestEdgePlan`, `TestEdgesOfFailedKindsAreKept` call the new signature with `nil` and are otherwise unchanged.

Integration, `-tags integration`:

* `internal/discovery`: `TestChangeAddAndRemove` now asserts, first absence: `MarkedMissing 1, Removed 0, EdgesRemoved 0`, `Changed() == false`, `Events 0`, no event row written, 4 live entities, **all 3 edges still stored**; second absence: `Removed 1`, `EdgesRemoved 1`, `Changed()`, 2 edges stored, and the `discovery` event's `edgesRemoved == 1`; the revival now also asserts `EdgesAdded == 1`. Nothing was weakened; every earlier assertion stays.
* `internal/correlation/edge_grace_integration_test.go`, the repo's rig (Apply + Syncer + Engine, groups model), lab shape: a Source device sends the programme, xCoder 01 takes it (a cross-device service) and has two outputs, a stable SRT one and a UDP one; the parent carries a tag, a mask, a maintenance window and a silence. After every cycle the tests assert 0 created and 0 retired services, the same live service set, the parent's tags, and the mask, window and silence still on the parent:
  * `TestSwappedOutputCreatesNoTransientService`: the UDP output is replaced by new native ids. Grace cycle: members +2 (both twins in the parent), the old pair keeps its 2 edges; second cycle: members back to the original count, old pair removed with its edges, the new one in the parent; third cycle: stable; final live entity set of xCoder 01 is exactly `{OS, OU2, TS, TU2, XI, XS}`.
  * `TestOnePollOmissionOfAnOutputCreatesNoTransientService`: the output is absent for one poll, then back: members and its 2 edges unchanged throughout, the same entity rows (not removed and revived), no entity left counted missing.
  * `TestDeletedOutputLeavesItsServiceAfterTheGraceCycle`: the output is deleted: grace cycle unchanged; second cycle: members minus the pair, no service holds it, the other output stays, edges gone; final live set `{OS, TS, XI, XS}`.
* `internal/service`: `TestSyncerClosesTheStateIntervalOfARetiredService`: two services with open intervals, one leaves the inventory (two discoveries), the Syncer retires it: its interval is closed at the retirement time, the other service's stays open.

Mutation checks (each reverted afterwards, files byte-identical to before): without the fix (`held` nil in `Apply`) the three correlation tests fail at once on the grace cycle with `created 1` and `TestChangeAddAndRemove` fails on `EdgesRemoved:1`; without the `held` condition in `PlanEdges` three of the five unit tests fail; without the new statement in `Sync` the interval test fails (`open=1`).

Regression notes: in the convention of the neighbouring tests, as a `Regression (lab, 2026-11-14 ...)` comment above the test (`edge_grace_integration_test.go` header, `TestMarkedMissingEntityKeepsItsEdges`, `TestSyncerClosesTheStateIntervalOfARetiredService`), plus the architecture and investigation notes.

## 5. Gates (real output)

* `gofmt -s -l .`: prints nothing.
* `go vet ./...` and `go vet -tags integration ./...`: no output (clean).
* `go test -race -count=1 ./...`: exit 0, 60 packages `ok`, no FAIL line (the corrplan tests are integration-tagged, so they do not run here).
* Integration, one fresh database per package (`CREATE DATABASE edgegrace_...`, `go test -tags integration -p 1 -count=1`, `internal/store` and `internal/redstore` each alone, sequential), **all 41 packages with integration tests ok** (plus `cmd/corrplan`, below, which makes the 42 packages that have integration tests) (cmd/vdcm-monitor 47 s, internal/correlation 74 s, internal/store 18 s, internal/discovery 1.8 s, internal/service 4.3 s, all others 0.4 to 11 s). That is every package with integration tests except `cmd/corrplan`, which is below. This covers every package that reads `entity_edge` or services: actions, correlation, discovery, incident, pids, path, query, redundancy, redstore, service, store, thumb, plus the rest.
* `cmd/corrplan -tags integration`, baseline vs changed (baseline = a copy of the tree with exactly my changes reverted, built and vetted): **12 FAIL lines in both, the identical set**: `TestCorrplanCorpora` and its 10 sub-tests `gold_plaza_lab, loopthrough_mpts, out_alternate, pylon_backup_source, same_programme_alternate, shared_backup, svc_alternate_backup, switched_alternate_virtual, ts_backup_n3, whole_lab`, and `TestCorrplanBeforeTheDeploy`. 25 results in both (13 PASS). The whole `-v` output is identical after normalising timings and paths (809 lines, empty diff), i.e. the failures are the known golden noise and nothing moved. Reason there is no difference by construction: `corrplan` reads a database and never calls `Apply`, so the change cannot reach it; the proof that the pipeline output is unchanged is that the corpora replay through the engine and Syncer give the same text.
* Scratch databases: none left (`pg_database` has no `edgegrace_%`).

## 6. What a backfill of the 134 open rows would look like (not created)

A data-only goose migration (next number 00035), for the owner to decide:

```sql
-- +goose Up
UPDATE state_interval i SET to_at = GREATEST(s.retired_at, i.from_at)
  FROM service s
 WHERE i.subject_type = 'service' AND i.subject_id = s.id
   AND i.to_at IS NULL AND s.retired_at IS NOT NULL;
-- +goose Down
-- data only: nothing to undo
```

Points to decide: `GREATEST` keeps `to_at >= from_at` for an interval that a health refresh opened after the retirement; the table is partitioned by `from_at`, the update touches only the rows with `to_at IS NULL` (the partial index `state_interval_open_idx`); the SLA job recomputes the last three days of `kpi_daily` every 10 minutes, so the closed intervals can move availability slightly for those days (the open intervals of retired services currently count as still running, so closing them is the correct direction); count the rows first with the same predicate as a SELECT (expected 134 on the lab).

## 7. Residual risk

* One more cycle (up to 5 minutes) in which a truly deleted output, or the old twin of a replaced one, still shows in its service, path and timeline; and two same-named, same-destination outputs in one component for that cycle (the correlation keys of a marked-missing entity already stayed live before, so link behaviour did not change; the swap test covers a cross-device service with both twins keyed on the same destination, but not a downstream device that receives that destination).
* Anything that read `edgesRemoved` from the `discovery` event or the log as "the entity lost its edges at once" sees the count one cycle later; the repo has no other reader (checked: only the log line in `discovery/service.go` and the event payload).
* A marked-missing entity no longer makes a discovery a `Changed()` one: the HA peers' discovery is not refreshed and the engine and path engine are not triggered on that cycle; their 15 s and 30 s periodic runs and the next trigger (removal, or any change) follow. Intended, but it is a behaviour difference.
* Alarm, incident and notification behaviour with an alarm open on a swapped entity is by reading the queries (all of them join live entities), not by a test with an open alarm, as in the investigation.
* Not covered, as scoped: the optional second layer of the investigation (a headless delivery-only segment forming a service), the historic transient rows, the 134 open intervals, a timeline event for a retirement.
* Lab verification after a deploy is still to do (investigation section 6, item 5): change the interface of one UDP output on a lab device and expect 0 `service_created`, one `members_changed` on the parent at the first discovery and one at the second.

## 8. After review (an internal note that is not part of this repository, verdict SHIP)

The review found no blocker and no major issue. Changes made for its findings, nothing else touched:

| Finding | Action |
|---|---|
| 3 (a grace-only discovery leaves no trace) | `internal/discovery/service.go`: the finished-discovery line moved into `logFinished` and carries `marked_missing`; it is written at **info** level when anything changed **or** any entity was marked missing (one line per discovery, `vdcm` id as the log has always named it; no stream ID, no new data), debug level when nothing happened. `Changed()`, events and counters are unchanged. Test `TestMarkedMissingIsLoggedAtInfoLevel` (`service_test.go`). |
| 4 (`to_at < from_at` race) | Both closes use `to_at = GREATEST($2::timestamptz, from_at)`: `internal/service/sync.go` and `internal/correlation/store.go` (the engine's, otherwise identical). Tests: `TestSyncerStateIntervalCloseNeverEndsBeforeItStarts` (service) and `TestEngineStateIntervalCloseNeverEndsBeforeItStarts` (correlation): an open interval that starts an hour after the retirement time ends at its own start, not before. The earlier `TestSyncerClosesTheStateIntervalOfARetiredService` still asserts `to_at == retirement time` for the normal case. The backfill sketch of section 6 already used `GREATEST`. |
| 5 (docs: "no engine or path run") | Corrected in `ARCHITECTURE.md` 5.3 and in section 2 above: on a grace-only cycle the triggers (`engine.Trigger`, `pathEngine.Trigger`) and the HA peers' refresh are skipped, the 15 s engine and 30 s path periodic runs still happen, a pair partner learns on its own timer. |
| 2 and 6 (backup-TS twins, thumbnail and action loaders) | No code change. Known one-cycle artefacts, all clear at the removal cycle, now written down in `ARCHITECTURE.md` 5.3: replacing a backup TS and its input service with an `input_ts` group gives the main service's path an `Unresolved` stub (`unmatched_service`), `LoadBackupRelations` returns the backup relation twice (differing in `backup_entity`), and the path gets one extra version; a deleted output is still offered by the thumbnail and action loaders for the cycle (a fetch would fail). Not covered by a test, as the review noted (only a scratch scenario). |
| 1 (grace bypassed when the held entity's processing family fails on the next cycle) | **Left as is on purpose**, as decided: `PlanEntities` does not touch an entity of a failed family and `PlanEdges` knows failed kinds only, so that entity is live without edges for the cycle. Only an entity with a delivery member forms a service of its own; a processing service does not, so this costs a path block for a cycle, not a transient service, and it predates this change. Stated in `ARCHITECTURE.md` 5.3. No test pins the hole (the reviewer's scratch test only logged it). |

The reviewer's scratch tests became regression tests (renamed, tidied, in the repo's conventions):

* `internal/incident/edge_grace_integration_test.go`, `TestAlarmOnASwappedOutputStaysOnTheProgrammeThroughTheGraceCycle`: whole pipeline (Apply, Syncer, correlation engine, path store, incident engine, health updater; groups model; lab shape). A critical loss alarm is open on the UDP output service, which the device then replaces. Grace cycle: 0 created, 0 retired, one live service, the alarm stays in its incident, the incident is not resolved and affects the programme only (no second service), the programme is ALARM. Removal: 0 created, 0 retired, the incident resolves, the programme returns to OK, no incident row for a retired service.
* `internal/discovery/apply_integration_test.go`: `TestFailedKindBetweenGraceAndRemovalLeavesNoGhost` (grace, then three rounds with the kind's list failed: nothing touched, edge kept; the first successful absence removes the entity with its edge; no edge or live ghost left) and `TestRemovedEntitiesSharingAnEdgeCountItOnce` (two removed entities sharing an edge, `EdgesRemoved == 2` rows; the grace cycle reports 0, is not `Changed()`, edges still 3). Their helpers `edgeOf` and `(*rig).edges` are small additions to that file.

Mutation checks of everything new (each reverted, files compared byte for byte afterwards): without the fix (`held` nil) the new incident test fails at the grace cycle (`created 1`), and the two discovery tests fail along with `TestChangeAddAndRemove`; with the `RowsAffected` count zeroed the shared-edge test, `TestFailedKindBetween...` and `TestChangeAddAndRemove` fail; with `GREATEST` removed from the Syncer's close `TestSyncerStateIntervalCloseNeverEndsBeforeItStarts` fails (`to_at` before `from_at`), and from the engine's close `TestEngineStateIntervalCloseNeverEndsBeforeItStarts` fails (2 intervals); with the info-level condition removed `TestMarkedMissingIsLoggedAtInfoLevel` fails.

Gates after the review (real output):

* `gofmt -s -l .`: nothing. `go vet ./...` and `go vet -tags integration ./...`: clean.
* `go test -race -count=1 ./...`: exit 0, 60 packages ok, no FAIL.
* Integration, a fresh scratch database per package (`-p 1`, sequential, `internal/store` and `internal/redstore` alone): all 41 packages ok again (cmd/vdcm-monitor 45 s, internal/correlation 69 s, internal/store 19 s, internal/incident 4.2 s, internal/discovery 1.4 s, internal/service 5.3 s).
* `cmd/corrplan`: 12 FAIL, 25 results, the identical set as before the change and as after the first build (the 10 older corpora, `TestCorrplanCorpora`, `TestCorrplanBeforeTheDeploy`); the normalised `-v` output is identical to the baseline (empty diff).
* No scratch database left (`pg_database` has no `edgegrace_%`).
