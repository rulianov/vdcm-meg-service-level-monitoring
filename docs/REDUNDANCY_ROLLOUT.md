# REDUNDANCY_ROLLOUT: how to put the redundancy rebuild live

**Status: built; every switch is off by default; not deployed.** This is the procedure for the owner. The design is in
[`REDUNDANCY_DESIGN.md`](REDUNDANCY_DESIGN.md), the contracts in [`REDUNDANCY_REBUILD.md`](REDUNDANCY_REBUILD.md), the review decisions in
[`REDUNDANCY_DELTAS.md`](REDUNDANCY_DELTAS.md) (that file wins where they differ). Nothing here is done by the build itself: you switch each step on, in order, and you can
switch every step off again.

**The state of the model** is one stored setting, `redundancy_model`:

| Field | Values | Default |
|---|---|---|
| `model` | `legacy`, `shadow`, `groups` | `groups` (since 2026-11-24; it was `legacy`) |
| `fastLoopSeconds` | 0 (read as 30) or 10 to 300 | 30 |
| `statusAlarms` | true or false | false |
| `spliceMonitor` | true or false | false |
| `catalogueV2` | true or false | false |

**The default is `groups` since 2026-11-24** ([an internal note that is not part of this repository](an internal note that is not part of this repository)): a new installation runs
the model the lab runs without anyone saving it; an installation that saved a value keeps it. The steps below were written when the default was `legacy`;
on an installation that never saved the setting, save `legacy` first to follow them. Admin > System health shows the model in force (read only).

There is no screen to change it. Read and write it through the API (`GET` needs an engineer, `PUT` an administrator; `docs/API_SPEC.md`, *Redundancy model*). **A PUT replaces the whole
setting: a switch you leave out is stored as false, so always send all five fields.** The one exception is the kill switch of the pair name join, `pairNameJoinOff`
(a sixth, optional field, inverted: `false` means the join is **on**) and `hostFormsOff` (a seventh, optional, inverted: `false` means the host identity of the correlation
keys, FQDN and DNS matching, is **on**), `programmeSplitOff` and `fallbackNamesOff` (an eighth and a ninth, optional, inverted: `false` means one service per programme for a fan-out of one input into differently named programmes, and fallback names for generic service names, are **on**): left out, the stored value is kept, so these bodies never switch either back on. Send one explicitly to change it
(`"pairNameJoinOff": true` switches the join off, `"hostFormsOff": true` makes keys match as stored; `false` switches them on).

**`genericNameJoinOff`** (a tenth, optional, inverted: `false` means **on**) is the kill switch of the safe pairing of the services of a linked stream
(`docs/DESIGN_PROGRAMME_LEVEL.md` section 8.1): the services on the two sides of a linked MPTS are not paired by a generic name (`Program 3`, empty) or by a name
that several services of a side share, and by a service id only when it is unique on both sides; what is left stays unpaired and Explain says why. `true` restores
the old pairing at the next correlation run. Left out of a PUT, it keeps the stored value; `"genericNameJoinOff": true` switches it off, `false` on. On the lab it changes
no service (replay `-vs safe-pairing`: 0 services differ). It is not a rollback either.

**Programme overrides and the stored identity (migrations `00033` and `00034`, additive).** `00033` adds two types to the CHECK of `correlation_override`
(`different_programme`, `one_programme`; Admin > Programme overrides, `POST /correlation/overrides`); no override exists after the deploy, so nothing changes until an
engineer adds one. `programmeSplitOff: true` switches the overrides off together with the automatic split (the rows stay). `00034` adds three nullable columns to
`service` (`identity_basis`, `identity_confidence`, `identity_reason`): the first correlation run after the deploy writes them for every live service once (no event,
no path version; the lab: 108 services, 3 of them with a confidence below 0.70: `APBOT` and `Halcyon Channel` twice) and later runs write nothing. The previous image starts on the migrated database
(`schema ok`, proven on a copy of the lab database with both override kinds stored); roll back with the image, as above.
**If overrides were used, delete them in the UI (Admin > Programme overrides) before a rollback to the previous image, and let the correlation engine run once.** The previous
binary does not read them: it ignores the override rows, so the services it computes revert to the automatic result (the merged or split services change again, with the
vetoed retirements the old binary had), and it would do that without the forwards, tags and masks the new binary's removal brings along. Deleting an override first lets the
current binary take those steps while it still runs.

**`programmeSplitOff` (and the other switches) are not a rollback.** After the first run with the new binary, `programmeSplitOff: true` retires `Soccer` of the lab without a forward and `OCI` grows from 21 to 30 members (the old failure mode); turning it on again later gives the programme a new id. Roll back a release with the previous image: `deploy/deploy-remote.sh --rollback 20261114-054619 --keep-database` (the previous binary opens the migrated database).

```bash
BASE=https://<monitor>            # TOKEN: an API token of an administrator
curl -sk -H "Authorization: Bearer $TOKEN" $BASE/api/v1/settings/redundancy-model
curl -sk -X PUT -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"model":"shadow","fastLoopSeconds":30,"statusAlarms":false,"spliceMonitor":false,"catalogueV2":false}' \
  $BASE/api/v1/settings/redundancy-model
```

A change reaches every process within 5 seconds (the process that serves the PUT at once). Every PUT is in the audit log (`settings.redundancy_model.update`, with before and
after). The three switches are independent of `model`: you can turn one on while the model stays `legacy`.

## 1. Deploy with the defaults

What changes even with every default (`legacy`, three switches off):

* **Migrations 00029 and 00030 are applied at start** (the lab compose file sets `VDCM_MON_AUTO_MIGRATE=true`; without it run `vdcm-monitor migrate up` first): the tables `redundancy_group`, `redundancy_leg`, `redundancy_shadow`, `incident_path_state` and
  `splice_channel`. They are additive; `vdcm-monitor migrate down` drops them. Check: `SELECT max(version_id) FROM goose_db_version WHERE is_applied;` says 30 (or `vdcm-monitor migrate status`, which uses `VDCM_MON_DATABASE_URL`).
* **Discovery writes the redundancy groups** (`redundancy_group`, `redundancy_leg`) in every model, from the same lists it read before (no new request to a device). Nothing
  reads them while the model is `legacy`. Check after the first discovery of each device: `SELECT level, count(*) FROM redundancy_group GROUP BY 1;`
* **The adapter drops two attributes of a backup source** (`tsBackupMode` and `activeBackupTS`: they were that source's own unused default and contradicted the edge, lab data:
  one backup said NonRevertive while the edge said Floating). The content hash of every backup source changes once, so the **first discovery after the deploy writes ONE
  `config_change` event per backup source** (`change: modified`; at most 50 per discovery, above that only the summary event of the discovery). It is harmless and happens once.
* **The 30 s redundancy state loop does not run.** It is registered for every enabled device but does nothing while the model is `legacy`: it runs only in `shadow` and `groups`
  (4 requests per 30 s per device then, see section 2). The splice loops are registered and idle (they send nothing while `spliceMonitor` is false), the Status alarms are not
  read (`statusAlarms` false), the alarm catalogue is the old one (`catalogueV2` false).
* An hourly job prunes `redundancy_shadow` (records older than 7 days); on an empty table it deletes nothing.
* The system health page lists three new collector loops per device (`redundancy_state`, `splice_discover`, `splice_poll`). They are not critical.

What must **not** change, and how to see it: the number of services, the path versions (`SELECT count(*) FROM service_path;` grows only as before), the open alarms. The
test `TestDefaultsChangeNothing` (`cmd/vdcm-monitor`) runs one round of every engine over the whole-lab corpus with the defaults and checks that not one row of `service`,
`service_member`, `service_path`, `hop`, `link`, `alarm`, `incident`, `event` or the new tables changes.

## 2. Shadow: `redundancy_model = shadow`

```bash
curl -sk -X PUT ... -d '{"model":"shadow","fastLoopSeconds":30,"statusAlarms":false,"spliceMonitor":false,"catalogueV2":false}'
```

**What happens.** The legacy model keeps doing everything the owner sees. Next to it:

* the 30 s state loop starts on every enabled device (4 read-only calls per 30 s: `Sources/Backup`, both `BulkAlternates`, `Node/Status`; **+0.13 requests/s per device, +19 %**
  on the measured 0.7/s, `docs/DEVICE_LOAD.md` 2a). It writes only `redundancy_leg.active/state`;
* the correlation engine computes the groups membership in memory and records the difference with the stored services (scopes `membership` and `relation`);
* the path store builds the v3 graph of each service at most once per 10 minutes and records whether its topology differs from the stored legacy path (scope `path`);
* the redundancy engine evaluates the group model beside the legacy one and records which alarms it would raise or clear (scopes `alarm` and `state`).

Nothing is shown in the UI and no alarm is raised from the group model. A record is written only when it differs from the last one, so a quiet lab writes nothing.

**Where to read it.** There is no screen for the shadow records. Use SQL (`docker compose exec postgres psql -U monitor -d monitor`):

```sql
-- how many records of each kind in the last hour
SELECT scope, change, count(*) FROM redundancy_shadow WHERE run_at > now() - interval '1 hour' GROUP BY 1, 2 ORDER BY 1, 2;

-- membership: the services the groups model would create, retire or forward (latest record per subject)
SELECT DISTINCT ON (subject, change) run_at, subject, change, detail
  FROM redundancy_shadow WHERE scope = 'membership' AND change IN ('create','retire','forward','keep')
  ORDER BY subject, change, run_at DESC;

-- relations (backup services) that appear or disappear
SELECT DISTINCT ON (subject) run_at, subject, change, detail
  FROM redundancy_shadow WHERE scope = 'relation' AND change <> 'same' ORDER BY subject, run_at DESC;

-- path topology that differs, with the lines that differ
SELECT DISTINCT ON (service_id) subject, detail->>'groups' AS groups, detail->'diff' AS diff
  FROM redundancy_shadow WHERE scope = 'path' AND change = 'topology' ORDER BY service_id, run_at DESC;

-- alarms the new model would raise (raise) or not raise any more (clear), and group states that disagree
SELECT run_at, scope, subject, change, detail FROM redundancy_shadow
  WHERE (scope = 'alarm' AND change <> 'same') OR (scope = 'state' AND change = 'differs') ORDER BY run_at DESC LIMIT 100;
```

**How to read the diff.** `membership` `create`/`keep`/`forward` is the split of the wide services (section 3 says what is expected). `path` `topology` is expected for every
service that has a redundancy group (the groups appear) and must not happen for a service without one. `alarm` `raise` are the new keys (`red|lost|...`), `clear` the old ones: at
the flip each open redundancy alarm is cleared once and reopened under its new key. `state` `differs` says that the old and the new model disagree about the alarms of one group:
read each one before the flip. Leave it in shadow for at least a day, so that a switch of a backup, a restart of a device and a night are in it.

**Rollback:** `model` back to `legacy`. The shadow records stay for 7 days.

## 3. The dry run: `corrplan`

`corrplan` answers, for **every** live service of the database, what the groups model would do to it. It is read-only: every session is read-only (`default_transaction_read_only`),
every statement is a `SELECT`, it never contacts a device and never writes (the test `TestCorrplanNeverWrites` checksums every table before and after). Run it from your
computer against the lab database through the loopback port the compose file publishes (`127.0.0.1:15432` on the lab host):

```bash
ssh -N -L 15432:127.0.0.1:15432 root@192.0.2.105 &
corrplan -dsn 'postgres://monitor:<POSTGRES_PASSWORD>@127.0.0.1:15432/monitor?sslmode=disable'          # the report
corrplan -dsn '...' -json > lab-dry-run.jsonl 2> lab-summary.txt                                        # redgroup.ShadowRecord lines
make corrplan DSN='postgres://...'                                                                       # the same, with go run
```

(`VDCM_DATABASE_URL` can hold the URL instead of `-dsn`, so the password stays out of the process list.) It needs the schema of migration 00029; before the discovery of this
release has run, the groups are rebuilt in memory from the stored edges (`redgroup.FromEdges`), which is why the tool also works on a lab that was only just deployed.

**The report.** A summary table first (services before and after; kept, changed, created, retired, forwarded; members gained and lost; backup relations before and after; groups
by level; group states from the live flags; paths same, changed, new, not built), then one block per service that has a change, a group or a relation (membership gained and lost,
why a created service exists, the backup services before and after, the v3 path lines that differ, every group with its legs, which leg carries, and its state), then one line for
each service that stays as it is.

**Exit code.** 0 when nothing stops the switch. 1 when a service is **retired without a forward** (its history would have no successor), a service is **created without a clear
reason** (no stored service can be named as its origin), or a groups path **cannot be built**. 2 for a usage or connection error.

**What the lab should show** (the whole-lab corpus gives exactly this, `cmd/corrplan/testdata/whole_lab.txt.golden`):

* **The Gold Plaza keeps its service** (same id, same name, history stays on it). Its members drop (31 to 17 in the whole-lab corpus): Jackpot and Soccer leave it.
* **Jackpot and Soccer are created**, each with the reason "split off The Gold Plaza: N of its members are now a service of their own; the legacy model joined them through backup
  edges". Their history starts new; the old rows stay with The Gold Plaza.
* **Backup sources become legs**: every standby source TS (and the standby input services of Jackpot and Soccer) changes role from `source` or `input` to `leg` in its owner service.
* **Seven loop-through services are split per programme** (a transparent loop-through of an MPTS with N programmes becomes N services, the first keeps the id, the others are
  created with the reason "loop-through transport stream split per programme"). The whole-lab corpus has no MPTS with more than one programme, so its golden shows none; the corpus
  `loopthrough_mpts` shows the split (1 service becomes 4). **The real count comes from your run: if it is not 7, look why.**
* The **backup-service relations grow**: Gold Plaza to Jackpot (`svc_backup`), to Soccer (`out_alternate`), next to the existing `ts_backup`.
* Redundancy groups: one `input_ts` per main source that has a TS backup, one `svc_alternate` and one `out_alternate` for The Gold Plaza. **Nothing else.**

**What must stop the flip.** Any exit code other than 0. A service that is retired (even with a forward) and that you do not recognise. A created service whose reason names a
service you did not expect to split. Members lost by a service that has no group (the groups model must only move redundancy members). A path that is "changed" for a service with no
group. More groups than redundancy you configured. A group state other than what the devices show (read `state` against the device). If in doubt, stay in shadow.

## 4. Approve and flip: `redundancy_model = groups`

After you have read the dry run and a day of shadow records, and the owner approves:

```bash
curl -sk -X PUT ... -d '{"model":"groups","fastLoopSeconds":30,"statusAlarms":false,"spliceMonitor":false,"catalogueV2":false}'
```

**What happens, within 5 s to 1 minute** (each engine reads the setting at its next cycle: correlation 15 s, redundancy 15 s, incident 3 s, path 30 s, the Syncer at its next
sync):

* **Services.** The Syncer and the correlation engine form services from the carry graph only. `alternate`, `backup`, `merge` and `ts_backup` edges no longer join services.
  The wide service keeps its id by delivery (The Gold Plaza), the split-off services are **created** (Jackpot, Soccer, the loop-through programmes). Nothing is retired without a
  forward. **History stays on the old rows**: events, incidents, SLA and path versions of the wide service stay with it; the new services start empty. The leg verdicts
  (`programme` same or other) are stored in `redundancy_leg`.
* **Alarms.** The group model raises `redundancy_lost`, `running_on_backup`, `redundancy_exhausted` and `redundancy_state_unknown` under new keys (`red|lost|<group>|<leg>`,
  `red|backup|<group>`, `red|exhausted|<group>`, `red|unknown|<group>`). **Open redundancy alarms with the old keys are cleared once and reopened under the new key**: expect a
  burst of clears and raises in the first minute and notifications for them if a rule matches. Maintenance windows and masks apply as always.
* **Paths.** The stored path switches to schema v3 with `Stage.groups`. The path hash becomes the topology hash (health, alarm counts and state leave it). On the first refresh the
  stored hash is converted without writing a version where the topology is unchanged; **a new version is written only for a service whose topology really changed**. The served
  path is computed fresh (10 s cache) with the live state of every group.
* **Impact and protection.** An alarm on a leg endpoint has impact `service` if that leg carries or no other leg is healthy, otherwise `redundancy`; `service.protected` counts the
  groups. The legacy goldens: in the legacy model the 22 v1/v2 path goldens and the legacy correlation goldens are byte-identical (tests); in `groups` the entities that are in no group keep the old rule, and a service with no group builds the structure it had (the dry run prints `path: same` for each: 99 of the 106 services of the whole-lab corpus).
* **The state loop** keeps running (every `fastLoopSeconds`).

**Check after the flip:** `SELECT count(*) FROM service WHERE retired_at IS NULL;` equals the `after` of the dry run; `SELECT scope, count(*) FROM redundancy_shadow WHERE run_at > now() - interval '5 minutes' GROUP BY 1` is empty (shadow is over); the service pages of The Gold Plaza, Jackpot and Soccer; the Alarms list shows no
unexpected alarm after the first minutes; `docker compose logs monitor | grep -i "groups model"` shows no fallback warning ("the groups model failed, the legacy model runs for this cycle").

**Safety nets built in.** An error or a panic of the groups model in a cycle falls back to the legacy result for that cycle, logs it, and never retires a service. A failed list of a
discovery never deletes a group. A path that cannot be built in groups mode is served from the legacy builder.

## 5. Rollback: `redundancy_model = legacy`

```bash
curl -sk -X PUT ... -d '{"model":"legacy","fastLoopSeconds":30,"statusAlarms":false,"spliceMonitor":false,"catalogueV2":false}'
```

* `entity_edge` was never touched, so the legacy model re-forms the wide service by itself: the services are **re-unioned**. Of the stored services that fall into the wide one,
  **the oldest keeps its id** (The Gold Plaza, which is the oldest); the others (Jackpot, Soccer, the loop-through programmes created in `groups`) are **retired with a forward to
  the survivor**, so old links still land. Their history stays on their (now retired) rows. Expect The Gold Plaza to be one wide service again, with the path versions of both
  models readable (the legacy hash rule converts back without writing a version where the topology is the same).
* **Alarms.** The legacy engine raises its own keys again; the open `red|...` alarms clear once, the legacy ones reopen once. Expect one more burst.
* The state loop stops sending requests within 5 s. Discovery keeps writing the groups; the tables stay.
* The switches `statusAlarms`, `spliceMonitor`, `catalogueV2` are not affected by `model`. To undo everything: all four to their defaults, as in the PUT above.

## 6. The three switches

Each is independent and each is off. Turn one on only after reading its effect, one at a time, and look at the system for a day before the next.

### `statusAlarms`: alarms disabled northbound become visible

* **Effect.** The open-alarm reconcile (every 60 s) also reads the alarms in the answers of the three Status pages and merges them with the open set. **New alarms appear**: those the
  device keeps on its Status pages but does not send northbound. On 203.0.113.103 at least `TS Loss` and 8 "Destination IP Not Reachable Through ICMP" (the capture lists 21 on
  that Status page against 12 in `AlarmHistory?type=open`). Expect a handful of alarms per device that were never there; they are real alarms of the device.
* **Load: zero extra calls.** The three Status calls the 30 s status loop already makes (`Xgress`, `vMFP`, `Node`) carry `?openAlarms=FromLevel`; about 8 KB more per answer on a device
  with many open alarms.
* **Safety.** A failed or stale Status read never clears an alarm (`NoInfer`); an alarm absent for two clean reads clears as inferred, as today. The release or account that does
  not offer the parameter (403, 404, 410) is skipped silently. Off again: the Status calls lose the parameter within 5 s and the status-only alarms clear after two clean reads.

### `spliceMonitor`: splice channels (DPI and LSS)

* **Effect.** Discovery of splice channels (once per live output service per hour) and a poll of their state (`Processing/DpiStatus`). A splice channel shows a pill on its output
  node and in the service detail; an insertion never changes health, never counts as `running_on_backup`, never as `protected`. A state change writes one `splice_state` event.
  A backup transition while a splice is in insertion adds the INFO note "A backup transition happened during a splice; the splice may have been interrupted."
* **Load** (`docs/DEVICE_LOAD.md` 2a, computed, not measured): discovery 1 request per output service per hour (about 0.003/s at 12 output services, two at a time); the poll reads at
  most **5 channels per 30 s per device** (the code default of 20 is set to 5 in the wiring). The lab has no DPI-configured output service, so the poll costs **0** there. Worst case
  (at least 5 DPI channels on a device with the redundancy loop on): about +0.30 requests/s, +43 % on the measured 0.7/s. A device that answers 404, 409 or 410 is left alone for an hour.

### `catalogueV2`: the new alarm classification

* **Effect.** Alarms are classified by (app, id) with the new table instead of the old one: category, severity and "service-affecting". **322 distinct (app, id) pairs in the lab
  settings, 79 differ, service-affecting 54 becomes 92** (45 newly, 7 no longer). The full table is the golden `internal/alarm/testdata/catalogue_v1_v2.golden` (every pair, v1 and
  v2 side by side, `*` marks a difference, the last column says where the v2 value comes from). Open alarms are reclassified at their next update; health of services that have
  such an alarm changes accordingly: **more services will show ALARM**.
* **Decisions you must confirm** (they are choices, not facts):
  1. **The service-affecting list.** A Major alarm is service-affecting only if it is on the explicit list; the blanket rule "every Major in `other`" is rejected (it would make
     about 100 SCTE, VideoGuard, watermark and statmux alarms service ALARMs; the switch `OtherMajorIsServiceAffecting` stays false). The newly service-affecting ids (all Major):
     Node 114, 898, 969; vMFP 1, 92, 95, 564, 816, 843, 857, 888, 996, 997, 998, 1004, 1023, 1024; Xgress 6, 19, 38, 48, 78, **115** (selected alternate not present, decided as loss;
     marked assumed), 524, 544, 545, 893, 897, 913, 918, 937, 969, 984, 990, 991, 992, 1007, 1017, 1019, 1021, 1022, 1023, 1024, 1025, 1027. No longer service-affecting: Xgress 890,
     912, 962, 970, 995, 1015 (packager alarms: the name-prefix rule no longer overrides the device severity, so a Warning stays a Warning) and 960 (URC statmux). Id 994 is two
     different alarms (Node "No EMMG Connection Available", Xgress "ECT Timeout"): both now take the device severity.
  2. **Authorization Expired is major, not critical** (the device keeps streaming; it only blocks configuration, guide p.94-95). **Evaluation Period Expired is critical** (it stops
     output streaming) but does not derive a service ALARM by itself.
  3. **Out Of Compliance is a warning** (the device is fully functional), escalating to major when the compliance countdown is under 2 days.
  Spellings of licence states other than `authorized` are matched by tokens and are assumed (only the lowercase `authorized` is seen in the lab). Containers raise no licence alarm.
* Off again: the old table applies at the next alarm update (the switch follows the setting within 5 s).

## 7. Known limits, open assumptions and the backlog

**Known limits**

* **The Table view of the path draws no group boxes**: group boxes, leg tags, the state in words and the backup-service chip are in the **Flow** view only. The Table view still shows
  the flat inputs with `Node.role`/`Node.active`, so a group-less reading remains possible there.
* **There is no simulator** (`cmd/vdcm-sim` is a placeholder; M1-04, M1-05, M4-07). The failover scenarios (switch of `activeBackupTS`, per-alternate `activeState`, `Input_InBackup`,
  a scripted flap, three backups, a Floating swap, a hitless merge with one leg lost, DPI states, a Status-only alarm) are specified in `docs/TEST_PLAN.md` 4.4, 4.5 and 5.6b and
  cannot run until the simulator exists. What is tested instead: the pure rules (`redgroup`), the engines on a database, the corpora and the whole-lab dry run. **Watch the first real
  failover in shadow before the flip.**
* **The hold-down of the leg impact is not applied**: the 30 s hold-down of the derived backup-chain impacts is, but the impact of an alarm on a group leg follows the state of the group
  at once; a flapping carrying leg can flip an alarm between `service` and `redundancy`.
* The shadow records have no screen; the dry run has no screen either (a report in the terminal).
* The setting has no screen (API only).
* The load numbers (`docs/DEVICE_LOAD.md` 2a) are computed from the intervals, not measured: the loops were never run against a device with the wiring on. Measure again with the
  method of section 7 of that file before the numbers are final.
* Packager warnings (`Component.Warnings`: "packager unions N programmes") are report-only: the whole-lab corpus has two (a packager that takes the output services of several
  programmes). A name veto at the packager union would split ABR ladders falsely (rejected).
* Not covered at all: statmux pools, ST 2110 and SDI-over-IP alternates, anycast, the synced service backup of two devices, Zixi backup IP, the effective "don't switch to backup in
  loss" per group (it has no REST field), the effective mode of an output-service alternate (the policy is then unknown and gets no judgement).
* The URL legs of an HTTP input (`input_url`) have no REST statement of which URL is active. The group is passive: never evaluated, no alarm, no carrying or standby, only a count of the distinct configured URLs in the protection view (REDUNDANCY_REBUILD A.1 item 7). The alarms an earlier build raised for these groups clear on the first engine cycle after the deploy.

**Open assumptions the engineers flagged** (what changes if each is wrong; the owner confirms or corrects)

| Assumption | If wrong |
|---|---|
| An idle standby with activation Auto is normal; the device's own `receiveState` Inactive is the primary signal, the activation text only a fallback for SRT, RIST and ABR2TS (lab: MEG Gridcast backup, MUX 02 HA node). The switch is `redgroup.IdleStandbyIsNormalWhenAuto`. | A lost Auto standby would be shown as healthy-idle; set the constant false |
| The service-affecting rows of section 6 and the category of ids not in the guide's text are readings of the alarm names (owner question Q4); 115 as loss is assumed. | Change the table or the `alarm_override` rows |
| Licence state spellings other than `authorized`; containers (`hostData.deployMode` not bare metal) raise no licence alarm. | A wrong or missing licence alarm |
| Programme identity is name plus service id; SID alone never joins (the lab has SID 1 everywhere), and a leg whose upstream is already a member stays "same" while the SID is equal (sticky). | A leg wrongly joined to, or wrongly kept apart from, the owner's service; the verdicts are in `redundancy_leg.programme` |
| A merged leg always carries, so an alarm on it has impact `service`; an alternate that is not on air has impact `none`. | A wrong impact on merge groups |
| Live-Live `node_active` depends on Output Streaming Auto; an inactive node of a Main/Backup pair is `n/a`, never lost. | A standby node shown lost or idle wrongly |
| The `splice_state` event kind is ignored by the timeline and SLA queries; the label sets of the `vdcm_dpi_*` metric families are unknown (only HELP lines in the reference dump). | A splice event shown in a timeline, or a metric not found |
| The switch from `legacy` waits for your approval of the dry run (design section 6); Evaluation Period Expired does not derive service ALARMs (Q7). | A different default |
| The dry run reads two snapshots a few milliseconds apart on a live database (the correlation transaction and the path inputs). | A service that changes between the two shows as an inconsistency; run it again |
| The corpus fixtures carry no edge attributes; the test loader (`test/corpusdb`) gives them the alternate ids and the activity the adapter stores, so the goldens show the full Gold Plaza shape. | The corpus golden differs from the real lab, which is why you run `corrplan` on the real database |

**The ranked backlog** (`docs/REDUNDANCY_DELTAS.md` section 7; none of it is in this build): 1 HA split-brain state (both nodes of a pair Active, guide p.1015); 2 output-stopped awareness and stale alarms on stopped streams; 3 reuse the Status calls (done for `statusAlarms`:
zero extra calls); 4 synced service backup coupling (alarms 941, 1008); 5 SRT/RIST/Zixi connection alarms by caller or listener; 6 per-leg hitless-merge counters; 7 mirror port,
probe TS, UDP overrule keys; 8 UI for licence state, VSM control, streaming Active/Paused/Stopped/Blocked, receive modes, connected clients, Forced SID; 9 Live-Live `node_active` in
active/active stages; 10 statmux pools; 11 ST 2110, 2022-6, NDI keys; then ABR `syncUUID`, name-follows-leg beyond the sticky rule, `behaviour` of transient alarms, packager
publish Auto and Paused, FQDN on UDP outputs, anycast, a `scte` category, a Sources/Statistics collector, scrambling and CAS, SDI-over-IP alternates, PTP awareness, log access,
tenancy.

## 8. Order, in one list

1. Deploy with the defaults. Check migrations, `redundancy_group` rows, one `config_change` per backup source, no new alarm.
2. `shadow`. Wait a day. Read the SQL of section 2.
3. `corrplan` on the lab. Exit 0, and the lab shape of section 3. Anything else: stop.
4. You approve. `groups`. Check section 4.
5. If anything is wrong: `legacy` (section 5).
6. Later and one at a time: `catalogueV2` (after confirming the list), `statusAlarms`, `spliceMonitor`.
