# ARCHITECTURE — Service Health Monitor

Architecture of a monitoring platform for TV and radio services processed by vDCM instances. Companion documents: `TECH_DECISIONS.md` (why each technology), `UI_DESIGN.md`, `API_SPEC.md`, `TASKS.md`, `TEST_PLAN.md`, `OPEN_QUESTIONS.md`.

Decisions that shape this design (confirmed 2026-11-05): medium scale (about 200 vDCMs, 10,000 services), all vDCMs on one reachable network, Go backend with a React UI, and a read-mostly monitor that may also check and enable alarm settings on vDCMs, in particular the `enableNorthbound` flag that decides whether an alarm is reported over REST.

## 1. What vDCM gives us

Everything below was read from the reference material (`reference/vdcm_api_doc.html`, version 26.1.1.90; the two metrics dumps), measured on the three lab instances, or taken from the REST captures in `reference/captures/` (2026-11-05). Items still open are tracked in `OPEN_QUESTIONS.md`.

| Interface | Address | Auth | What it is good for |
|---|---|---|---|
| Readiness | `GET https://<ip>:8443/State` | none | `appState`: `Ready`, `NotReady`, `Unknown` |
| REST API | `https://<ip>:8443/api/...` | `POST /api/authenticate` with `{login, password}` returns `token` (10-minute life, sent in the `Authorization` header) | Configuration, topology, alarm history, open alarms, redundancy state, alarm settings |
| Service metrics | `http://<ip>:9123/` | none | `vdcm_*` families: bitrates, status gauges, active alarms, SRT/RIST/Zixi/RTMP statistics, CC, PCR, FEC, processing counters |
| Host metrics | `http://<ip>:9103/metrics` | none | node_exporter (`node_*`) plus `node_vn_*` process, folder, chrony metrics |
| Thumbnails | `GET https://<ip>:8443/Thumbnails?...` | token (not yet confirmed) | Frame of an input or output, addressed by interface, IP, UDP port, service ID or `channelId` |

Facts that drive the design:

1. **Polling only.** The REST API has no change notification, ETag, WebSocket or event stream. The only push path is northbound SNMP, which is out of scope. The monitor polls.
2. **REST and metrics complement each other.** REST knows topology and alarms but exposes no transport statistics (no loss, RTT, retransmits, CC counters) and no host health. Metrics know measurements and status but not how entities are wired. Both are needed.
3. **Topology is cheap to read.** `GET /api/v3/OutputServiceRoutings` returns every output service with its output TS and its source (input service, descrambled service or processed service). `BulkAlternates` and `Sources/Backup` return redundancy state for the whole device in one call each.
4. **Status is expensive over REST, cheap over metrics.** There is no collection-level `/Status`; it is one call per resource. The same booleans arrive for the whole device in one scrape as `vdcm_ts_status_gauge` (`Input_TSLoss`, `Input_InBackup`, `Input_BULoss`, `Input_TSStatus`, `Output_TSLoss`) and `vdcm_service_status_gauge` (`Input_Svc_Present`, `Input_Svc_Loss`, `Output_Svc_Loss`, `Output_InBackup`, `Output_Svc_Scrambled`).
5. **Alarms come from three places.** `GET /api/v2/AlarmHistory` (rotating buffer, message numbers wrap at 32767), `GET /api/v2/AlarmHistory?type=open` (current open set, no message numbers) and the metric `alarms_active_gauge` (value 1 active, 0 recently cleared) with `alarm_history_total` (timestamped).
6. **Alarms carry no resource UUID, but they can be bound exactly.** An alarm's `identification {typeID, boardNr, portNr, tsRef, subID1, subID2}` lines up with the `sw_ref` of the resource it concerns: `sw_ref` is `board-port-tsIndex-serviceId-`, so a PID Error with `boardNr 1, portNr 65532, tsRef 6` belongs to the source whose `sw_ref` is `1-65532-6--` (verified in the captures for sources, loop-through outputs and processing services). `typeID` equals the `alarmID` in the alarm settings. The `subject` string, `measureDetail` pairs (`TS=`, `channel_id=`, `Input Service=`, `Cause=`) and the metric labels (`TS`, `service_id`, `usertag`, `pid`) are secondary evidence.
7. **The alarm catalogue is per device, and two flags decide what the monitor sees.** Names, IDs and severities come from `GET /api/v2/AlarmSettings/{Node|Xgress|vMFP}` (42, 151 and 120 alarms on the lab transcoder). Each alarm has `enable` and `enableNorthbound`. On all three lab devices `TS Loss`, `Transport Error`, `PTS Error`, `CAT Error` and `Unreferenced Pid Error` have `enableNorthbound: false`; on two of them `PAT Error` and `PMT Error` do as well; and one has `PID Error` and `PTS Error` disabled outright (table in `OPEN_QUESTIONS.md` §2.2). One lab source is in TS loss according to its status gauge, yet no `TS Loss` alarm appears in the REST open set or in `alarms_active_gauge`. An alarm that is not enabled for northbound does not reach the monitor (confirmed by the operator on 2026-11-05), which is why the alarm-settings audit exists and why status gauges are evaluated independently of alarms.
8. **Channel ID is a stream-level label.** `channelId` exists on sources, output TSs and processing services, not on input or output services. In the lab metrics most series carry the placeholder `channel_id="content_name"`, and one MPTS carries one value for all its services.
9. **Sync ID is a peer-matching key.** `syncId` exists only on XGRESS and ABR2TS input services and is documented as "used to find matching service on peer vDcm". It links the same service on redundant devices, not an output to the next device's input.
10. **Device redundancy is 1:1 or N:1 natively.** `backup.role` is one of `StandAlone`, `Main`, `Backup`, `Single`, `LiveLive`, `Main_N_Over_1`, `Backup_N_Over_1`. `Node/Status.nodeActiveState` says which device is active. N:M is modelled by the monitor as a pool (§7.6).
11. **The lab already contains the hard cases.** `192.0.2.103` and `203.0.113.104` emit the same 39 multicast groups, but all three devices have `backup.role: StandAlone` and the two gateways sit on different data networks (203.0.113.109 and 198.51.100.102). `192.0.2.101` receives `233.31.1.11:50000` and `233.36.1.1:50000`, and its source configuration carries `sourceIp: 203.0.113.109`, the data address of `192.0.2.103`. The sender address therefore resolves what the group address alone leaves ambiguous.
12. **Alarm timestamps have no time zone.** `generationTime` is a device-local string (`2026/11/05 21:41:23`; the lab devices run on PST). The host metric `node_time_zone_offset_seconds` gives the offset, so the monitor can convert without per-device configuration. In the open set (`type=open`) every alarm carries the time of the query, not the time it was raised.
13. **A clear is a new history message** with `status: Closed`, `severity: Cleared` and the same `identification` as the raise (`status: Open`). The history buffer holds 30,000 messages; on one lab device `latestNumber` (15605) is already below the total, so number wrap-around occurs in practice.
14. **List responses are complete.** `GET /api/v2/Sources`, `/InputServices`, `/OutputTSs`, `/v3/OutputServiceRoutings` and the processing lists return full objects, so discovery needs no per-item calls. A list can fail on its own: `GET /api/v2/LinearTranscodeServices` returned `500` on the lab transcoder while routings and `ProcessingServices/BulkAlternates` still described the same processing services.
15. **REST and metrics name things differently.** REST returns `channelId: ""` where the metric label says `content_name`. The metric labels `usertag` and (for processing alarms) `channel_id` are the processing service's user name. Input service metrics use the stream's service name (`serviceSystemName`), while `serviceUserName` is often a generic "Program 1".

## 2. Context

```mermaid
flowchart LR
  noc["NOC operator"]
  eng["Engineer / admin"]
  subgraph mon["Service Health Monitor"]
    core["Monitor"]
  end
  subgraph plant["Video headend"]
    v1["vDCM (gateway)"]
    v2["vDCM (transcoder)"]
    v3["vDCM (packager)"]
  end
  idp["OIDC provider (optional)"]
  ch["Email, MS Teams, Slack, Telegram, webhook"]
  xl["Excel file with device list"]

  noc -- "browser: overview, triage, acknowledge" --> core
  eng -- "browser: onboarding, rules, audit" --> core
  xl -- "upload" --> core
  core -- "REST 8443, metrics 9123 and 9103, thumbnails" --> v1 & v2 & v3
  core -- "PATCH alarm settings (admin only)" --> v1
  core -- "notifications" --> ch
  core -. "login" .-> idp
  v1 -- "service" --> v2 -- "service" --> v3
```

## 3. Containers

One Go binary (`vdcm-monitor`) runs four roles. In the lab all roles run in one process; in production each role is its own deployment of the same image.

```mermaid
flowchart TB
  browser["Web UI (React SPA)"]

  subgraph api["role: api"]
    rest["REST API + WebSocket hub"]
    authn["Auth and RBAC"]
    mq["Metrics query service"]
    thumb["Thumbnail service"]
  end

  subgraph col["role: collector (sharded)"]
    adapter["vDCM adapter"]
    poll["REST pollers"]
    scrape["Metric scrapers"]
    disc["Discovery"]
    audit["Alarm-settings audit"]
  end

  subgraph eng["role: engine (one leader)"]
    corr["Correlation engine"]
    path["Path builder"]
    alarm["Alarm engine"]
    rules["Threshold rule evaluator"]
    sla["SLA and KPI roll-up"]
  end

  subgraph ntf["role: notifier"]
    route["Routing and dedup"]
    chans["Channel adapters"]
  end

  pg[("PostgreSQL: inventory, alarms, events, config, outbox")]
  vm[("VictoriaMetrics: time series")]
  blob[("Blob store: thumbnails")]
  vdcm["vDCM instances"]

  browser <--> rest
  rest --- authn
  rest --> mq --> vm
  rest --> thumb --> adapter
  thumb --> blob
  adapter <--> vdcm
  poll --> adapter
  scrape --> vdcm
  disc --> adapter
  audit --> adapter
  scrape -- "remote write" --> vm
  poll & scrape & disc -- "observations" --> pg
  pg -- "outbox" --> corr & alarm
  corr --> path --> pg
  alarm --> pg
  rules --> alarm
  sla --> pg
  pg -- "outbox" --> route --> chans
  pg -- "outbox" --> rest
```

| Container | Runs as | State |
|---|---|---|
| `api` | 2+ replicas | Stateless; keeps an in-memory read model fed by the outbox |
| `collector` | 2+ replicas; each owns a shard of vDCMs through leases | Token cache, scrape buffers, last observation per vDCM (rebuilt on restart) |
| `engine` | 1 active + 1 standby (leader lease) | In-memory graph and alarm state, rebuilt from PostgreSQL on take-over |
| `notifier` | 1+ replicas | Delivery queue in PostgreSQL |
| PostgreSQL | Primary + replica | System of record |
| VictoriaMetrics | 1 (lab) or 2 written in parallel | Time series, 90 days by default |
| Blob store | Volume or S3-compatible bucket | Incident thumbnails |

## 4. Glossary

| Term | Meaning |
|---|---|
| **vDCM** | One registered vDCM instance (device). |
| **Entity** | Anything discovered on a vDCM: source (input TS), input service, processing service, profile, output service, output TS, loop-through TS, packager, interface. Identified by `(vdcm, kind, native UUID)`. |
| **Endpoint** | An entity that sends or receives a stream on the network: source, output TS, loop-through TS, packager publishing point. Carries correlation keys. |
| **Link** | A correlated connection between an output endpoint on one vDCM and an input endpoint on another. |
| **Service** | The logical, end-to-end service the NOC cares about. It groups all service-level entities on all vDCMs that carry the same programme. |
| **Hop** | The part of a service on one vDCM: its inputs, processing and outputs there. |
| **Stage** | Position of a hop in the chain (1 = closest to the source). Hops of redundant devices share a stage. |
| **Leg** | One of several redundant alternatives at any level (device, input TS, service). Exactly one leg per redundancy group is active. |
| **HA group** | A set of vDCMs declared redundant: a `pair` (1:1) or a `pool` (N:M). |
| **Raw alarm** | An alarm as reported by one vDCM. |
| **Monitor alarm** | An alarm the monitor raises itself (unreachable, threshold breached, redundancy lost). |
| **Incident** | A problem the NOC works on: one root-cause alarm, its consequential alarms and the services it affects. |
| **Health state** | `OK`, `WARNING`, `ALARM`, `UNKNOWN`, `MAINTENANCE`, per service and per vDCM. |

## 5. Components

### 5.1 vDCM adapter

The only code that knows vDCM's REST paths, payload shapes and metric names. Everything else works with normalised types. Specified in `API_SPEC.md` §7.

Responsibilities:

- Session: log in, cache the token per vDCM, refresh at 80 % of its life, re-login once on `401`, back off on `429` and `503`.
- TLS: per-vDCM mode (`verify`, `pinned` fingerprint, `insecure`). vDCMs usually present self-signed certificates, so `pinned` is the default offered at onboarding.
- Rate limiting: a token bucket per vDCM (default 5 requests/s, burst 10) shared by all callers including thumbnails.
- Capability detection: reads the software version and `RestConfig.ComponentHandling`, probes optional endpoints once, and exposes a capability set so callers never branch on version numbers.
- Tolerant decoding: unknown fields are kept in a raw JSON bag, unknown enum values map to `unknown` and are logged once. The vDCM documentation states that enums and fields may be added without a version change.
- Read-only by construction: the read interface has no mutating methods. Writes (alarm-settings remediation, enabling thumbnails) live in a separate interface that requires a privileged credential and an audit context.
- Never calls `/Bitrates/Reset`, `/Logs`, `/Activate`, `ExternalServiceLoss`, or any other state-changing endpoint outside the write interface.

### 5.2 Collectors

One supervisor per owned vDCM runs independent loops with jittered start times, so that 200 devices are never polled in the same instant.

| Loop | Source | Default interval | Purpose |
|---|---|---|---|
| Liveness | `GET /State` | 10 s | Reachability and readiness without auth |
| Alarm cursor | `GET /api/v2/AlarmHistory?count=0&latest=<n>`, then follow `Link` | 5 s | New alarm messages in order |
| Open alarms | `GET /api/v2/AlarmHistory?type=open` | 60 s, and after any cursor gap | Reconcile the open set |
| Service metrics | `:9123/` | 15 s | Status gauges, active alarms, measurements |
| Host metrics | `:9103/metrics` | 30 s | Host and process health |
| Redundancy | no REST loop of its own: the alternates (`Sources/Backup`, `OutputServices/BulkAlternates`, `ProcessingServices/BulkAlternates`) come with the inventory, the active legs from the status gauges of the service scrape, the device activation from `Node/Status` in the app-status loop; the engine that evaluates them runs every 15 s on stored data | 15 s (no calls) | Active legs, device activation |
| App status | `Node/Status`, `Xgress/Status`, `vMFP/Status`, `Proxies/Status` (4 calls) | 30 s | Device activation, port link state, app failures, CA connections |
| Processing status | `/Status` of each processing service and packager, 5 per tick in turn | every 10 s (0.5 requests/s whatever the number; each service is revisited after ceil(n/5) ticks), plus one list per minute from the database | Booleans not present in metrics |
| Inventory | see §5.3 | 5 min, and on trigger | Topology |
| Slow facts | licence status, time sync, alarm settings, thumbnail config | 1 h | Audit and expiry warnings |

Rules:

- Every loop has its own timeout (5 s for small calls, 20 s for inventory) and exponential back-off (to 60 s) with a circuit breaker. A dead vDCM costs one probe per back-off period, not a blocked worker.
- A scrape is parsed once. Status-bearing families become typed observations for the engine. Kept families go to VictoriaMetrics with the labels `vdcm_id` and `source` (`svc` or `host`) added. Dropped families and per-CPU aggregation are listed in `TECH_DECISIONS.md` §5.
- Observations are written as *changes*: the collector compares with its last snapshot and emits only differences, plus a full snapshot every 5 minutes as a safety net. This keeps PostgreSQL write volume proportional to what happens, not to fleet size.
- Each observation carries `observed_at` (monitor clock) and, where available, the device timestamp.

**Polling vs push.** vDCM cannot push to us, so all ingestion is polling. Inside the monitor everything is push: observations wake the engine through the outbox, and the engine's results reach browsers over WebSocket. Worst-case detection latency is one poll interval (5 s for alarms, 15 s for status) plus under one second of processing.

### 5.3 Discovery and inventory

Reads each vDCM's configuration and keeps the `entity` and `entity_edge` tables in sync as services are added or removed.

Calls per full discovery (about 20, independent of service count):

1. Device context: `AppSettings/Node/Configuration` (name, version, management ports, `backup`, `settingsSync`), `Node/Status`, `AppSettings/Xgress/Configuration` (data interfaces and their IPs, hitless-merge port pairs, `serviceBackupSync`), `.../Xgress/Configuration/Aliases`, `.../Xgress/vlan`, `.../IpStreamCreationMode`, `RestConfig`.
2. Inputs: `Sources`, `Sources/Backup?includeBackupTSs`, `Sources/srtSource`, `InputServices`.
3. Processing: `v3/ABRServices`, `v3/ABREncodeServices`, `v2/LinearTranscodeServices`, `v2/LinearEncodeServices`, `v2/DecodeServices`, `ProcessingServices/BulkAlternates`, `DescramblingRoutings`.
4. Outputs: `v3/OutputServiceRoutings`, `OutputServices/BulkAlternates`, `OutputTSs`, `OutputTSRoutings`, `Packagers`.

The result is a per-device graph:

```mermaid
flowchart LR
  src["Source (input TS)"] --> isvc["Input service"]
  bsrc["Backup source"] -. "TS backup" .-> src
  isvc --> proc["Processing service"]
  isvc -- "pass-through routing" --> osvc
  proc --> prof["Profile"] --> osvc["Output service"]
  alt["Alternate / backup input service"] -. "alternates" .-> proc
  osvc --> ots["Output TS"]
  ots --> pkg["Packager"] --> fmt["Format: HLS, DASH, CMAF"]
  src -- "TS routing" --> ltts["Loop-through TS"]
  isvc --> dec["Decode processing"] --> dout["Decode output (SDI, ST 2110)"]
```

A decode chain ends in a decode output and has no output service or output TS (confirmed on the lab decoder), so decode outputs count as delivery points when services are built.

Sync rules:

- Each inventory call succeeds or fails on its own. If a processing list fails (seen: `500` on `LinearTranscodeServices`), the processing services are rebuilt from `ProcessingServices/BulkAlternates` (ID, name, type, input service) and the routings' `processedService.sourceId`, marked "detail unavailable", and a monitor alarm `discovery_partial` is raised on the vDCM. A list that the account or release does not offer (`403`, `404`, `410`: `DecodeServices` for a Rest guest) is not a fault of the device: the discovery notes it, still does not soft-delete the entities of that family, but raises no alarm (`Inventory.Faults` and `discovery.Result.Degraded` carry the real faults). Entities of a kind whose list failed are never soft-deleted in that cycle. The exception is a processing service of the linear transcode, linear encode or ABR family that `ProcessingServices/BulkAlternates`, read in full and not empty, no longer lists: it then follows the normal two-cycle grace (`Inventory.ProcessingCensus`, `ProcessingAbsent`; `discovery.PlanEntities`). Without it, a service the owner re-created on a device whose processing list fails (a new GUID) left the old GUID and its `processes` and `routes` edges live for ever, and the service builder made them members of the one service (extra lanes; an internal note that is not part of this repository).
- Upsert by `(vdcm_id, kind, native_id)`. Entities missing from two consecutive successful discoveries are marked `removed_at` (soft delete), so history and alarms keep their references. A failed or partial discovery never removes anything.
- **The grace period covers the edges.** An entity that is absent from a successful discovery is only marked missing (`missing_cycles`); it stays live and **keeps its edges** until it is removed on the second absence, and the removal deletes them with it (`discovery.PlanEdges`, argument `held`; `Apply`). An edge between two present entities that the device no longer reports is still deleted at once, and an edge the device does report is added or updated whatever the state of its endpoints. Without this a still-live entity was an isolated node for one cycle, and an isolated output service is a component of its own to the service builder: the engine created a one-member service that the Syncer retired a discovery later (129 such services on the lab, 12 to 14 November 2026; an internal note that is not part of this repository). The cost is that during the grace cycle the old and the new twin of a replaced output (new native IDs, same name and destination) both belong to the programme's service, and a deleted output stays in its service and path for one more discovery (up to 5 minutes). Visible effects: a discovery whose only change is an entity marked missing is no change of the topology (`Result.Changed()` false, no `discovery` event). It does not trigger the correlation or the path engine and does not refresh the HA peers' discovery; the periodic runs of the engine (15 s) and of the path engine (30 s) still follow, and a pair partner learns of the change on its own timer. The discovery log line is written at info level with `marked_missing`, so a flapping inventory stays visible. The removal reports the edges it deletes in `edgesRemoved` (the grace cycle reported them before); an edge shared by two removed entities counts once.

  *Known one-cycle artefacts* (all clear at the removal cycle): replacing a backup TS together with its input service, with an `input_ts` group in the inventory, gives the main service's path an `Unresolved` stub (`unmatched_service`), `LoadBackupRelations` returns the backup relation twice (old and new backup TS, same services, different `backup_entity`) and the path gets one extra version. A deleted output is still offered by the thumbnail and action loaders for the cycle (the device no longer reports it, so a fetch fails). **Left as it is on purpose:** the grace is bypassed when the processing family of the held entity fails (403/404/410 on its list) in the cycle after the first absence: `PlanEntities` does not touch an entity of a failed family and `PlanEdges` only knows failed kinds, so that entity is live without edges for the cycle. Only an entity with a delivery member forms a service of its own, a processing service does not, so this costs a path block for a cycle, not a transient service; it was so before this change.
- Every change produces a `config_change` event (added, removed, modified with a field diff). These appear on service timelines.
- Triggers for an immediate discovery (debounced to one per 30 s per vDCM): the output-service count metric changes, a metric series or alarm refers to an unknown TS or service, a manual "Rediscover" in the UI, or a vDCM coming back after being unreachable.
- **Lanes pair pass-through outputs with their inputs** (`internal/path/origin.go`). The inventory says which input service is routed to which output service (edge `routes`, one per output service; alternate, backup and merge legs are other edges), so the builder does not put every pass-through output in one lane with every input. It groups the pass-through outputs by the inputs they share (union of their sources, a main TS and its `ts_backup` TSs counting as one input): one group is `lane:passthrough` as before, several are `lane:passthrough:<entity id of the group's smallest input>` with blocks of their own (`blk:<type>:<member>:<entity id>`), each with its own inputs, protocol conversion, edges, summary and health (a derived block shows the worst of its own lane's inputs). An output TS whose output services are routed from two or more inputs is one lane with those inputs, and its `Origin.feeders` lists them; that is the stored fact the UI's multiplexer is drawn from. Everything else about lanes is unchanged (descrambled, processing, "Other"; the lane of an output is its main route). The pairing is a deterministic function of the inventory, so an unchanged inventory writes no new path version; at deploy, a service whose hop has two or more pass-through groups, or an output with feeders, gets one new version, the others none. In the whole-input path (`Union`) pass-through lanes are one branch only when they share an input, whatever their IDs.
- Functional blocks per service are derived here: pass-through (routing from input service), protocol conversion (source type differs from output type), descrambling, transcoding or encoding (`processingType`), ABR (number of profiles), packaging (packager formats), decoding (decode service). A derived block owns no alarms: it shows the state of the signal reaching it (the worst active input of its lane, capped at WARNING), so an alarm on one output stays on that output and does not colour the blocks or sibling outputs of its lane.

### 5.4 Correlation engine

Decides which entities on different vDCMs belong to the same service and which outputs feed which inputs. Algorithm in §7.

### 5.5 Path builder

Turns a correlated service into the diagram model used by the UI: stages, hops, legs, edges, active markers and functional blocks. It is a pure function of the inventory, links and redundancy state, and its output is stored per service with a version number so that the UI can fetch it in one call and old incidents can show the path as it was.

**Two views of one stored path.** The UI draws the stored path two ways (docs/UI_DESIGN.md §4.3): the **Table** (a card of rows per device, cross-device lines routed by `features/path/routing.ts`) and the default **Flow** (the blocks of each device as a left-to-right graph, the devices as cards in one column per stage and the stored links between them as curves from an output block to an input block, `features/path/flowModel.ts`, `flowLayout.ts` (`layoutFlow` for the blocks of a device, `layoutPath` for the cards and links: columns, median ordering, routing, pills), `DeviceFlow.tsx` and `FlowWires.tsx`). Both are pure functions of the same document and of `buildModel`, so they cannot disagree about devices, blocks, health, owners or standby legs; a test reads every golden path and asserts that every row of the table is a node of the flow or a pass-through wire. The flow derives a few labels in the browser and marks them as inferred (ABR2TS from an HTTP, HLS or DASH transport, the lock on the wires around a descrambler, a multiplexer from several main inputs into one pass-through block, `AFFECTED` downstream of a failure inside one service); **the stored path has no field for them and none was added**, so the flow needs no new path version. What the flow cannot show without the backend (codec, in-device bit rate, the scrambled flag, a CA alarm on a descrambler, a decoder fed from the descrambler, a stored multiplexer) is listed in UI_DESIGN "Flow view".

**Receive-only end stage.** Members with role `receiver` (§7.3 step 6a) form hops of their own: a segment all of whose members are receivers is a *receive-only hop*. Such hops take no part in the numbering of stages (they are never the origin of a chain, and force nothing downstream) and all sit in one final stage after the last stage of the others (`Stage.receiveOnly`, `Hop.receiveOnly`). A hop is its inputs (the sources): no blocks, no lanes, no outputs, no passthrough block. The link from the sender's output ends at the receiving input as for any hop, so the pair semantics are unchanged: two receiving devices declared main and backup, or in an HA group, are a pair at that stage, the standby one is inactive, and the legs are judged by the usual device facts. Health: an alarm bound to a receiver (member role, so also an idle input service in a hop that has live members too) is capped at `WARNING` on its node and hop (`ALARM` is shown as `WARNING`); `UNKNOWN` for an unreachable device stays. The sender's hop and output never take a receiver's health (edges run from the sender to the receiver, and the root-cause marking only looks upstream), but the link edge between them shows the worse of its two ends. A loss on a receiver with a loss upstream is `affectedBy` it, otherwise it is its own root. The stage is skipped by `ProtectionReasons` and its jsonpath (a receiving pair switching over does not make the service `protected`), by the redundancy evaluation (no `redundancy_lost`/`running_on_backup`), by the remediation planner, and its hops are not written to table `hop` (the SLA failover figures read it). `Graph.receiversOmitted` carries `service.receivers_omitted`. The whole-input view (`Union`) draws only the viewed service's receive-only stage, as its end stage; the receivers of the other services are left out, and receivers never make two services share an input. A path with no receivers is byte-for-byte what it was before (all new fields are omitted when empty), so a deploy creates no new path versions.

**Merged service.** Services that read the same input service are one service to the operator (a decoder and a loop-through gateway of one program), but separate rows in the database: each has its own id, alarms, incidents, notification rules, history and SLA, and the correlation, alarm and incident engines are unchanged. `internal/servicegroup` derives the groups on request: the connected components of live services linked by a shared `input_service` entity that they carry (role other than `receiver` and `leg`: a leg is a standby input of another service's redundancy group, so an alternate programme such as Soccer, whose carried input is a leg of The Gold Plaza, is never merged into the service it is the alternate of; `servicegroup.LinkingMemberSQL`), from `service_member`, `entity` and `service` (one small query, a union-find in Go; nothing stored, so no migration and a discovery that changes the members joins or splits a group at once). The group id is the smallest member id, a real service id, so every per-service endpoint accepts any member id and answers for the group: the query layer builds one row per group in SQL (group CTE, `HAVING bool_or(...)` per filter, worst health, paging and counting on groups; the member summaries are read for the page only), the path builder draws the union of the members' stored paths (`internal/path/shared.go`, capped at 8 services, worst first), and the thumbnail, metrics, timeline, alarm-timeline and action endpoints fan out over the members (each entity or action once). Name, health and aggregation rules are in API_SPEC §3.3 "Merged service". **Service name and the carrying leg.** The name of a service is the name of its main and must not change when the signal is carried by a backup: the device renames the output service after the input that is on air (guide p.1003), and a derived name is re-derived at every sync and correlation, so `service.nameOf` ignores an output-service name that only a leg input carries (groups model), and a merged service is named by the member that owns the redundancy groups (`servicegroup.PickName`, `Named.Main`) before the most frequent name decides; an operator-set name is never re-derived. The same holds for a TS backup: the programmes on a backup TS are its backup's (`legOnlyNames` reads the input services of the leg sources), so an output service that the device renames to "Jackpot" once the backup TS of FIESTA carries does not name FIESTA, and the leg join of the correlation never takes such a programme for the owner's (`legjoin.go legOnly`, stronger than the stickiness of a stored membership), so the backup's own chain stays a service of its own. **Switch flow.** After a manual switch (`internal/actions`) the monitor reads the redundancy state of the device at once (`redstore.Loops.RunNow`, otherwise every 30 s), recomputes and stores the path of the service (`path.Store.Forget`, `Refresh`) and starts the path engine, then asks for an inventory; a state loop run that moves a carrying leg starts the path engine too (`Loops.OnChange`). In the groups model the path store reads the live state of the groups before it hashes and stores a graph (`reconcileCarry`), so the stored version, the legs, nodes and edges the Path tab draws, the header and the list of actions (`path.LiveCarry`, `actions.PlanInput.Carry`) say the same, and the in-device edge of the last inventory decides only where the live state is silent. **Service protection view.** Whether a service is protected, whether it is on its main or on a backup, and what each device says are three separate statements (`redundancy` of the service summary, API_SPEC "Protection view"), computed by `path.Protection` from the live served path (so the list, the header and the Path tab cannot disagree), never stored, with no effect on health, alarms or `service.protected`; an `input_url` group (HTTP source with backup URLs; the device states no active URL and every URL leg is the same Source) is passive in it: it is never evaluated (`redgroup.Level.Evaluated`: no state, no alarm, every leg `active: false`, legs named by the masked URL), never feeds onAir, status or backups of a service that has another layer, and only counts the distinct URLs (`redundancy.urls`; a service whose only layer it is is `protected` with 3 backups at four URLs, else `none`, and has no onAir); the old PROTECTED chip (= running on an abnormal backup) is shown only where the server sends no `redundancy`. Rejected: a stored group table (rebuilt on every discovery, races with the syncer), client-side grouping of a page (breaks paging, counts and ordering), merging by source TS (a multiplex carries different programs), synthetic group ids (a second id space for every endpoint).

**Redundancy groups (behind `redundancy_model`, default `groups` since 2026-11-24, `legacy` before).** The legacy model keeps one flat role per input of a hop and lets one union-find join the `processes`, `routes`, `alternate`, `backup` and `merge` edges, so programmes that are alternates or backups of one another end up in one service and the correlation chains every upstream segment of that component (the xCoder 01 service "The Gold Plaza" had 31 members and three unrelated programmes in its first stage; `docs/REDUNDANCY_DESIGN.md` §1). The rebuilt model has one concept, a **redundancy group** `{owner, level, selection, policy, legs[], parent}`: levels `input_ts`, `input_merge`, `input_url`, `svc_alternate`, `out_alternate`, `out_merge`, `device`; selection `select` (the device picks one leg), `merge` (all legs carry) or `none`; policy is the mode, the activation and the two switch delays as the device reports them (`input_ts`: `tsBackup`; `svc_alternate`: `processing.serviceBackup`; `out_alternate`: the output service's own `serviceBackup`, read from `GET /api/v2/OutputServices`, and only for a group that has a backup service); a leg is `{entity, role main|backup|alternate|merged|virtual, index, parent, programme same|other, upstream}`, so one entity can be a leg of two groups with different roles (the lab source 233.30.1.4 is the TS backup of FIESTA's group and the input of Jackpot, the backup service of The Gold Plaza). Each level is its own group box in the stage, so input and output redundancy never multiply into paths. **Stored versus derived:** the topology (groups, legs, roles, policy) is stored (`redundancy_group`, `redundancy_leg`, migration 00029; `entity_edge` stays for the legacy model and is untouched); leg state, group state, the active set and the basis of the decision are derived live from `entity_status`, alarms, the REST selection and reachability and are not versioned. **Membership:** in `groups` mode `service.BuildWith{CarryOnly}` unions only the carry graph (`processes` and `routes` of role main, `contains`, profile and package links); an `alternate`, `backup`, `merge` or `ts_backup` edge never joins two services. A leg input service without a carry route of its own becomes a `leg` member of the owner; one with its own route (Soccer's pass-through) stays its own service and the group references it. For each link into a leg, the upstream output services are matched to the owner's programme by name and service id (`sameProgramme`, SID alone is never enough: the lab has SID 1 everywhere): the same programme joins the owner in parallel, another programme stays a separate service and the relation is derived (`ts_backup`, `svc_alternate`, `svc_backup`, `out_alternate`) and drawn dashed. A transparent loop-through of an MPTS is split into one service per programme (WP13, `Options.SplitLoopThrough`). **Path v3 (additive):** `Stage.groups[]` and `Hop.lanes[].groups[]`, each `{id, level, selection, policy, owner, legs[]}`, with `Node.role` and `Node.active` kept for compatibility; the stored hash (`TopologyHash`) covers topology and the active legs only, and health, alarm count, root cause, reachability, group state and `Node.Splice` are merged live when the path is served, so an unchanged service keeps its hash and gets no new version. **Cutover:** the setting `redundancy_model` (`legacy`, the default until 2026-11-24, `shadow` computes the new membership and path next to the old one, shows nothing and records the difference in `redundancy_shadow`, `groups` serves the new model); `cmd/corrplan` lists the creates, retires and forwards for the whole lab; the switch needs the owner's approval of that diff; the rollback is the setting back to `legacy`, and if the new model errors the old path is served and no service is retired. Separate from redundancy and behind their own switches: splice and program-switching monitoring (`spliceMonitor`, `docs/REDUNDANCY_DELTAS.md` §3), northbound alarm recovery (`statusAlarms`, `docs/REDUNDANCY_DELTAS.md` §4.2) and the alarm catalogue by (app, id) (`catalogueV2`, §4.1). Test cases: `docs/TEST_PLAN.md` §5.6b.

**Groups from edges: contradictory legs are refused.** A device with no stored groups gets its groups from `redgroup.FromEdges`, which reads the `routes` and `processes` edges. Two guards keep stale edges (they live through the grace window of two discovery cycles, and for good where the census above is unavailable) from drawing a false alternate: a `routes` edge into an output service that contradicts the output service's own routing (`attrs.upstreamId` is set and differs from the edge's source) is ignored; and roots of one owner that share an `alternateSourceId` give no group (the device gives every alternate its own id, so equal ids are contradicting edges, and "no redundancy picture" is shown rather than a false one). A genuine alternate pair (distinct ids, routing that matches) is unchanged. The web has no rule of its own: it draws the groups and lanes it is given (`web/src/features/path/StalePathFix.test.tsx`).
**Backup service.** A TS backup may carry a different programme on purpose (the backup of FIESTA is Jackpot). Step 4a of the correlation keeps refusing to join that programme into the main service (strict programme identity, `tsbackup.go sameProgramme`), so the two stay separate services with their own health, alarms, incidents, SLA and rules. What ties them is a derived relation "B is the backup service of A", never stored: for each `ts_backup` edge (main source M to backup source B on one device), A is the live service that holds M with a role other than `receiver` and B's service holds B as `receiver` (`internal/service/relations.go`, `BackupRelationSQL`, `LoadBackupRelations`; when the programme is the same, B joins A itself and there is no relation). The relation carries the backup index and `active` (the edge flag). Everything below reads that one derivation: `relations` on the service detail and list (API_SPEC §3.3 "Backup service relations"); the chain of the backup service drawn inside A's path at read time (`GET /services/{id}/shared-path`, `internal/path/backup_chain.go`: the stored path of the backup service is cut to `AncestorsOf` the backup input, placed one stage before it with a forced shift, stamped with the backup service id, dashed while on standby; at most 3 chains per service, nothing is stored and no path version changes); and, while the backup is **active**, the derived positions of the incident engine (`internal/incident/backup.go`): an alarm in the chain gets impact `service` for A (impact value reused, no migration), A joins the same incident and escalates it once, A's health and the cause of its state interval include the alarm (`service.DerivedImpactSQL` in `servicesSQL` and `causeAlarmSQL`), the notifier matches A's rules too (a late `bound` alarm event with payload `serviceAdded` makes only the newly matching rules send), and the per-service alarm lists show it. A 30 s hold-down keeps a failover flap from churning rows. While the backup is on **standby** nothing is derived: a lost backup input still gives impact `redundancy` and WARNING to A exactly as for a same-programme backup, and other problems in the backup chain show only as the backup service's own indicator (list chip, detail banner, path marks) and never change A's health. An alarm on the chain's own standby leg gives A nothing. An alarm on a **device** itself (the monitor's `vdcm_unreachable` and `vdcm_not_ready`, no entity) reaches A the same way when the device carries an active part of the chain (the Source device in the example) and A has no member on it: the engine adds A to the services of that device (`incident.derivedDevices`, `chainDevices` of the backup service's stored path), the impact is `service`, and the same hold-down, incident join and `bound` event apply; `service.DerivedImpactSQL` returns these rows with a NULL `entity_id` (its condition for them is "no member of A on the alarm's device"). The xCoder that takes the backup input hosts a member of A, so its own alarms are A's already. While A is on air a protection note says so (`service.BackupNotes`, "Carrying a different programme: on air with <backup service> (<device>)"); a backup service that has an issue on standby gets no note, because the protection notes explain a WARNING and the standby never touches A's health. The alarm timeline, the timeline, the alarm counts and worst issue of the service summaries, and the free-text alarm search of A read the derived rows too (each alarm once; a derived alarm's events show for the whole requested window, because `alarm_impact` holds only the current state). Deliberately unchanged: alarm masks, retention purge scoping (a purge scoped to A does not delete the chain's alarms, the safe direction), the metrics charts of A, and maintenance window membership. Not covered: host alarms that are not the monitor's vDCM-level ones (they have no impact on any service today). Design, edge cases and rejected options (a stored group, joining the chain into A, workflows): `docs/PROPOSAL_BACKUP_SERVICE.md`.

**Things attached to a merged service apply to all of its services.** Maintenance windows, silences, alarm masks (service scope) and purges name a service by id; the id stands for the whole merged service. One mechanism serves all of them: the stored value stays a single real service id (no migration, no fan-out into N objects) and `servicegroup.Groups.Expand`/`Members`/`Covers` widen it at **evaluation time**, from the groups read at that moment, so a change of the membership is followed and an older stored id still works (an id always resolves to itself; a retired id resolves to itself alone). Consumers: the notifier's `Suppressors` (windows through `maintenance.Scope.Expanded`, silences through `SilenceMatcher.MatchesIn`; groups loaded with the windows and silences each cycle), `maintenance.Store.CoveredServices` (the health state MAINTENANCE), `sla.PGMaintenance.Spans` (SLA exclusions), the mask cache (`mask.PGGraph.ServiceMembers` returns the entities of all members; scopes are re-expanded every 30 s), and `retention.PurgeService.Resolve`. Client fan-out was rejected for windows, silences and masks because it freezes the membership at save time (a service that joins later would be unprotected, one that leaves would stay muted) and multiplies objects an operator must later edit or delete one by one. Display of a stored scope (`labels`, `scopeRefs`, the purge plan) goes through `servicegroup.Labels`, which applies the name rule and counts the members. A mask on a **source** stores an entity, which belongs to one member or to all (the shared input); its expansion is the existing source expansion (correlation links plus all services the entity belongs to), unchanged. Notification rules have no per-service scope (tags, device, HA group, category, severity, name), so they are not affected.

**Purge safety on merged services.** A purge is destructive, so it is bound to its preview. `Resolve` expands the named ids to every live member (a failed groups lookup aborts: it must never delete less or more than it shows), lists them by name and id, counts rows for all of them and derives the confirmation text from the list (`purge N services`). The plan carries `digest`, a hash of the kind and the sorted service ids; a purge that is carried out (services and filter kinds) must send it back as `scope.expectDigest`, the handler resolves the scope **again** with the groups as they are at that moment, and refuses with 422 (missing) or 409 (differs: a member joined or left in between), removing nothing. The audit entry records the digest and the ids that were named and expanded.

### 5.6 Alarm engine

Pipeline (details in §8):

```mermaid
flowchart LR
  a["Raw alarms: REST history, REST open set, alarms_active_gauge"] --> n["Normalise and de-duplicate"]
  m["Status gauges and rule results"] --> syn["Monitor alarms"]
  n --> b["Bind to entity"]
  syn --> b
  b --> p["Apply policy: category, severity, soak"]
  p --> f["Flap detection"]
  f --> i["Impact: active leg or standby, protected or not"]
  i --> r["Root-cause roll-up along the path"]
  r --> inc["Incidents"]
  inc --> hs["Service and vDCM health state"]
  inc --> out["Outbox: UI, notifier, SLA"]
```

### 5.7 Threshold rule evaluator

Evaluates rules on measurements (bitrate too low, SRT retransmit rate high, CPU high) and feeds monitor alarms into the alarm engine. Rules are evaluated on a short in-memory window of the series each rule needs (10 minutes of samples), fed directly by the collectors. They are not evaluated by querying VictoriaMetrics, so alarm evaluation does not depend on the metrics store being up.

A rule has: scope (all, tag, vDCM, service), metric family and label matchers, function (`last`, `rate`, `increase`, `avg`), comparison, threshold, `for` duration, severity, category and a message template. A default catalogue ships with the product (§9); overrides are per scope.

### 5.8 Metrics store and metrics query service

VictoriaMetrics stores what the collectors remote-write. Series keep vDCM's native labels plus `vdcm_id`. The metrics query service in the `api` role translates UI requests ("service S, hop H, metric group `srt`") into label matchers using the inventory, runs the range query, and returns unit-annotated series. The UI never sends PromQL and never sees device-native label conventions.

### 5.9 Event and alarm store

PostgreSQL tables partitioned by month: `alarm_event` (every raise, change and clear), `event` (everything else that belongs on a timeline: failovers, config changes, acknowledgements, notifications, vDCM up/down), `state_interval` (health state history per service and vDCM), `audit_log`. Open alarms and incidents live in unpartitioned tables that stay small.

### 5.10 Thumbnail service

Builds the vDCM thumbnail URL from an entity's transport coordinates (`stage`, `data-interface`, `ip`, `udp`, `sid`, `vlanId`, `sourceIp`, or `channelId`), fetches it through the adapter with the vDCM token, and serves it to the browser from our own origin.

- **Every request carries the `runtime` query parameter** (`...&runtime=true`). With it vDCM returns a frame captured at request time; without it vDCM serves its cached thumbnail, which can be seconds old and would make a frozen or lost picture look healthy. This applies to live views and to incident evidence.
- Live: cached 5 s per entity in the monitor; at most 4 concurrent fetches per vDCM, because vDCM allows only 10 parallel `runtime` requests in total and the limit is shared with other clients of the device.
- Evidence: when an incident opens or escalates, input and output thumbnails of the root-cause hop and of the last hop are stored in the blob store and linked to the incident.
- Thumbnail generation is off by default on vDCM (`thumbnail.enable`). The alarm-settings audit reports this and can enable it.
- Not available for DVB-S2 inputs and TS-over-HTTP outputs; the UI shows the reason.
- The service accepts entity IDs only, never URLs, so it cannot be used to make the backend fetch arbitrary addresses.

### 5.10a PID list service

`internal/pids` (design: `docs/DESIGN_PID_LIST.md`, API: API_SPEC §3.7a). Reads the PID structure (programmes, PMT, PCR, elementary streams, unreferenced, EMM and custom PIDs) and, as a second read, the per-PID bit rates of an input TS, input service, output TS or output service from the device **on demand**, never stored and never polled: `GET /entities/{id}/pids` and `GET /entities/{id}/pids/bitrates`, so that a window draws the structure first and fills the bit rates when they arrive.

- Same pattern as the thumbnails and the same code for the limits (`internal/devgate`): one in-memory answer per (device, entity, kind of answer), structure 30 s and bit rates 5 s; request coalescing, so every viewer of an entity shares one device read, also a viewer who left; a per-device gate (at most 2 reads at a time, 4 per second); a device that timed out or did not answer is left alone for 10 s (busy: 2 s); `fresh=1` is bounded by a 1 s minimum between reads of an entity; the last good answer is served as `stale` for up to 2 minutes when a read fails.
- Read-only by construction: the service holds a `Reader` with two methods (`PIDs`, `PIDBitrates`) on the adapter's read client; the adapter has no method for the `PUT` of an output TS's PID list or for `Bitrates/Reset`, and the client allow-list refuses any method but `GET`.
- The adapter decodes the device's four shapes tolerantly; `internal/pids` normalises them: stream types (the device's own `streamTypeDescr` kept as `deviceType`, the monitor's wording and role by the device text first and the number as fallback), roles (`pmt`, `pcr`, `video`, `audio`, `data`), scrambled state from the flag or the `pidProperty` bits, languages, and the link from each programme to the monitor's service entity.
- The alarm join is a database read made on every request (also for a cached structure) and never a device call: the open alarms of the entity, of the services it contains and of the TS it belongs to, with the PIDs they name (the same extraction as `GET /alarms`); rows carry the ids of the alarms that name their PID.
- Kill switch: the setting `pids` (`GET/PUT /settings/pids`), default on; off, the routes answer `404 disabled` without a device request and the page hides the icon.
- The device may refuse the read (403) for a guest REST account: the answer is `502 not_permitted`, and the feature then needs the device's read credential to be a REST user account. The monitor offers no account management for it.

### 5.11 Notification service

Consumes alarm events (raised, cleared, flapping started, and `bound` when a service is added to an open alarm) and the incident events built from them (opened, escalated, acknowledged, resolved). For each event it evaluates routing rules in order, applies maintenance windows and silences, groups events for the same rule and channel within a grouping window (default 30 s), and enqueues deliveries. Delivery workers send with retries (exponential, up to 1 hour) and per-channel rate limits. Channels: SMTP email, MS Teams, Slack, Telegram, generic webhook. Every delivery attempt is recorded.

De-duplication is structural: one incident exists per root cause regardless of how many raw alarms or services it involves. Note how the code works: the notifier plans per **alarm event** (`internal/notify/engine.go plan`; `EventFor` maps `raised`, `cleared`, `flap_start` and `bound`), not per incident event, and rules match the alarm's services as `loadServices` finds them: the `service_member` services plus the services that are on air with a backup service ("Backup service" in §5.5, `service.DerivedImpactSQL`). The dedupe key is `event:alarm:rule:channel`.

**Message format.** `BuildMessage` (`internal/notify/render.go`) builds one presentation model per delivery from the payload and the time of sending: the subject and headline, an icon, the counts per severity, and per alarm the place, entity, detail, short detail and the age and duration texts. The channels only lay it out and escape it (`ch_email.go`/`email_html.go`, `ch_telegram.go`, `ch_slack.go` Block Kit, `ch_teams.go` Adaptive Card 1.4, `ch_webhook.go`). `Title` is unchanged and stays the webhook `title` and the Alertmanager `summary`; the webhook and Alertmanager documents only gained fields (`headline`, `subject`, `entity`, `detail`, `ageSeconds`, annotation `detail`). A button or link is sent only when a public base URL is configured, and no message ever names an SRT or RIST stream ID. The design and the limits it respects (Slack 50 blocks, 3000/2000 characters, Teams 28 KB) are in `DESIGN_NOTIFICATIONS.md`; the channel test button sends the same sample message through the real channel.

### 5.12 Alarm-settings audit

Compares each vDCM's `AlarmSettings/{Node|Xgress|vMFP}` (and the thumbnail and `generateAlarms` settings) with a named **profile** of required alarms: alarm ID and name, expected `enable: true` and `enableNorthbound: true`, minimum severity, optional debounce limits. `enableNorthbound` is the flag that most often differs in practice: on the lab transcoder 22 of 151 Xgress alarms have it off, including `TS Loss`, `PAT Error`, `PMT Error`, `Transport Error`, `PTS Error` and `CAT Error`.

The seeded profile, **"ETR 290 baseline"**, requires exactly the alarms behind the P1/P2/P3 list of the brief (decided 2026-11-05) and nothing else:

| Priority | Required alarm (alarm ID) |
|---|---|
| P1 | Sync Byte Error (2), TS Loss (55; the brief's "TS Sync Loss", confirmed), CC Error (3), PAT Error (34), PMT Error (35), PID Error (9) |
| P2 | Transport Error (929), PTS Error (933), CAT Error (934) |
| P3 | Unreferenced Pid Error (32) |

Other alarms are not required. In particular `SRT connection loss` (945) stays as the device has it: an input that loses its SRT link raises the P1 alarms anyway, and on an output the connection state does not matter. Engineers can add further profiles for sites that want more. Results are stored per vDCM and shown in the UI. Drift raises a monitor alarm of severity `warning` on the vDCM ("3 required alarms disabled").

Remediation (`PATCH` of the specific alarm entries) is offered to admins only, uses the privileged credential, shows the exact change before applying, and writes an audit record with before and after values. It is the monitor's only write path to vDCM besides enabling thumbnails. The monitoring-readiness panel (`internal/readiness`, API_SPEC §3.10a) reuses this machinery to switch on, in one confirmed step, the alarms, the thumbnail service and the REST metrics exposure (`RestConfig.ApiMetricsMode`, the third PATCH resource); thumbnails and metrics exposure need an engineer, alarms an administrator.

### 5.13 SLA and KPI roll-up

From `state_interval` the engine computes per service and day: seconds in each state, availability (time not in `ALARM`, excluding `MAINTENANCE`), outage count, longest outage, mean time to restore, failover count, and input errored seconds (increase of `vdcm_svc_in_err_secs_total`). Results go to `kpi_daily` and are kept for years.

Implementation notes (M5-06, `internal/sla`): `state_interval` stays open while the monitor is stopped, so the engine also records *coverage* (`sla_coverage`, extended by a heartbeat after every successful health refresh; a silence over 3 minutes starts a new span). Availability is only computed over covered time; the rest is `unmonitored`, never available. There is no backfill, so availability starts at the first heartbeat after the deployment of migration 00011. Maintenance windows (`internal/maintenance`, with recurrence) turn covered time into MAINTENANCE and are excluded from the ratio by default; UNKNOWN is reported separately. An outage is counted on the day it starts and its restore (for the mean time to restore) on the day it ends, so a period equals the sum of its days. The engine job writes `kpi_daily` and `kpi_vdcm_daily` (UTC days; the last three days are recomputed every 10 minutes and a gap is healed from the last written day); reports over more than 8 days read the roll-ups for whole days and the state history for the partial days. Errored seconds are not rolled up yet (`errored_seconds` stays 0 and the API answers `null`). Failovers are derived from changes of the active leg between stored versions of the service path, because nothing writes `failover` events yet.

### 5.14 API backend, WebSocket hub, web UI, auth

- **API backend:** REST resources for the UI and for integration, generated from the OpenAPI contract (`API_SPEC.md`).
- **WebSocket hub:** per-connection topic subscriptions; messages are deltas produced from outbox events. A client that reconnects passes its last sequence number and receives what it missed or a "resync" instruction.
- **Web UI:** see `UI_DESIGN.md`. Built files are embedded in the binary.
- **Auth:** local users (Argon2id) and optional OIDC; roles `viewer`, `operator`, `engineer`, `admin`; server-side sessions; API tokens for automation. Every mutating request is authorised by role and written to `audit_log`.

### 5.15 End-to-end flow: from a fault to the operator's screen

```mermaid
sequenceDiagram
  autonumber
  participant V as vDCM
  participant C as Collector
  participant PG as PostgreSQL (state + outbox)
  participant E as Engine
  participant VM as VictoriaMetrics
  participant N as Notifier
  participant A as API + WebSocket
  participant U as Browser

  Note over V: Input TS is lost
  C->>V: GET AlarmHistory cursor poll (every 5 s)
  V-->>C: latestNumber changed, Link: next
  C->>V: GET next page
  V-->>C: "TS Loss", "Service Loss" messages
  C->>V: scrape :9123 (every 15 s)
  V-->>C: Input_TSLoss=1, bitrate 0, alarms_active_gauge=1
  C->>VM: remote write (samples)
  C->>PG: observations (alarm raised, status changed)
  PG-->>E: outbox wake-up
  E->>E: bind, policy, soak, impact, roll-up
  E->>PG: alarm, incident, health, state_interval, outbox events
  PG-->>A: outbox wake-up
  A-->>U: WebSocket: counters, service.updated, incident.opened
  PG-->>N: outbox wake-up
  N->>N: rules, maintenance windows, grouping (30 s)
  N-->>U: Teams / Slack / Email / Telegram message
  U->>A: GET /services/{id}/path, POST /metrics/query
  A->>VM: range query
  A-->>U: path with root cause, charts with incident shading
```

Typical latency from the fault to the red row on the overview: up to 5 s for the alarm poll, plus the raise soak (0 s for loss alarms), plus under 1 s of processing.

## 6. Data model

### 6.1 Entity-relationship overview

```mermaid
erDiagram
  VDCM ||--o{ ENTITY : has
  VDCM ||--o{ VDCM_INTERFACE : has
  VDCM }o--o| HA_GROUP : "member of"
  ENTITY ||--o{ ENTITY_EDGE : from
  ENTITY ||--o{ CORRELATION_KEY : exposes
  ENTITY ||--o{ LINK : "output side"
  ENTITY ||--o{ LINK : "input side"
  SERVICE ||--o{ SERVICE_MEMBER : groups
  ENTITY ||--o{ SERVICE_MEMBER : "belongs to"
  SERVICE ||--|| SERVICE_PATH : "current path"
  SERVICE_PATH ||--o{ HOP : contains
  HOP }o--|| VDCM : on
  ENTITY ||--o{ ALARM : subject
  VDCM ||--o{ ALARM : reports
  ALARM ||--o{ ALARM_EVENT : history
  INCIDENT ||--o{ ALARM : "root and consequential"
  INCIDENT ||--o{ INCIDENT_SERVICE : affects
  SERVICE ||--o{ INCIDENT_SERVICE : "affected by"
  SERVICE ||--o{ STATE_INTERVAL : timeline
  SERVICE ||--o{ EVENT : timeline
  INCIDENT ||--o{ NOTIFICATION_DELIVERY : notified
```

### 6.2 Core tables

Types are indicative; the migration task owns the final DDL.

| Table | Key columns | Notes |
|---|---|---|
| `vdcm` | `id`, `name`, `mgmt_host`, `rest_port`, `metrics_svc_port`, `metrics_host_port`, `tls_mode`, `tls_fingerprint`, `ha_group_id`, `ha_role`, `tags[]`, `device_name`, `node_uuid`, `sw_version`, `tz_offset_s`, `enabled`, `reachability`, `last_discovery_at`, `product`, `node_type` | `device_name` is vDCM's `appName`; it equals the `host_id` label in metrics. `tags` is a free-form `text[]` (normalised on write: trimmed, inner white space collapsed, case-insensitive de-duplication, at most 20 tags of 40 characters); `product` is `vdcm` or `meg` (a label, nothing switches on it); `node_type` is the raw `nodeType` of the last discovery, never interpreted. |
| `vdcm_credential` | `vdcm_id`, `kind` (`read`, `privileged`), `username`, `secret_enc`, `key_id` | Secret encrypted with AES-256-GCM. |
| `ha_group` | `id`, `name`, `type` (`pair`, `pool`), `mode` (`active_standby`, `active_active`), `detected` | `detected` = the group was created by confirming a detected suggestion (§7.4 *HA membership*); the monitor never creates a group by itself, so no group waits for confirmation, and an operator edit clears the flag. `mode` is the operating mode of a pair (§7.4 *Pair mode*); default `active_standby`, `active_active` only for a pair (CHECK constraint); the monitor never sets it by itself. |
| `vdcm_interface` | `vdcm_id`, `name` (`Data1`), `os_name`, `ip_addresses[]`, `vlan_id`, `kind` | Includes aliases and VLAN addresses; needed for unicast matching. |
| `entity` | `id`, `vdcm_id`, `kind`, `native_id`, `sw_ref`, `name`, `protocol`, `attrs` (JSONB), `first_seen`, `last_seen`, `removed_at` | `kind`: `source`, `input_service`, `processing_service`, `profile`, `output_service`, `output_ts`, `output_ltts`, `packager`, `packager_format`, `decode_output`. For SRT, RIST and Zixi sources and outputs `attrs` also holds `netEndpoint` (`{mode, port, host?, bind?, iface?, localPort?, profile?, backup?}`, scalars only) and the flat `netAddress` (`:34004`, `host:port`): the real network endpoint, next to `metricTS`, which stays the internal port; derived from other attributes, so discovery neither lists a change of them nor writes an event for an update that only touches them (docs/DESIGN_STREAM_ENDPOINTS.md, `internal/netendpoint`); the stored path graph carries it as `EntityRef.endpoint`. |
| `entity_edge` | `from_entity`, `to_entity`, `kind`, `active`, `attrs` | `kind`: `contains`, `routes`, `processes`, `ts_backup`, `alternate`, `backup`, `merge`, `packages`, `ts_routes`. `active` is updated by the redundancy loop. |
| `correlation_key` | `entity_id`, `key_type`, `key_value`, `scope` | Normalised keys (§7.2). Indexed on `(key_type, key_value)`. |
| `link` | `id`, `from_entity`, `to_entity`, `rule`, `confidence`, `status` (`auto`, `pinned`, `rejected`, `ambiguous`), `decided_by`, `decided_at` | Cross-vDCM connections. |
| `service` | `id`, `name`, `name_source`, `anchor_key`, `channel_id`, `tags[]`, `health`, `health_since`, `protected`, `functions[]`, `created_at`, `retired_at` | `anchor_key` keeps identity stable across re-correlation (§7.5). `tags[]` are the operator's service tags (`PATCH /services/{id}`, written on every live member of a merged service; `API_SPEC.md` §3.5b): the Syncer and the correlation engine never derive them, they carry them to the successor rows (§7.5). |
| `service_member` | `service_id`, `entity_id`, `role` | Which entities make up the service. `role` is the single-device role (`input`, `processing`, `output`, …) or `receiver` for a receive-only input added by the correlation engine (§7.3 step 6a; `service.receivers_omitted` counts the receivers a service has but does not list). |
| `service_path` | `service_id`, `version`, `graph` (JSONB), `computed_at` | The path model: stages, hops, legs, edges. Old versions are kept for incident replay. |
| `hop` | `service_id`, `path_version`, `vdcm_id`, `stage`, `leg` (`main`, `backup`, `pool`), `active`, `health`, `ha_mode` | Denormalised from `graph` for filtering and joins. `ha_mode` is `active_active` for the hops of an Active / Active pair stage and `''` otherwise (and for versions older than migration 00027); the failover figures read it. |
| `alarm` | `id`, `vdcm_id`, `origin` (`vdcm`, `monitor`), `identity_key`, `name`, `type_id`, `app`, `vdcm_severity`, `severity`, `category`, `entity_id`, `subject`, `detail` (JSONB), `opened_at`, `cleared_at`, `state` (`soaking`, `open`, `flapping`, `clearing`, `cleared`), `flap_count`, `impact` (`service`, `redundancy`, `none`), `incident_id`, `role` (`root`, `consequential`, `standalone`) | One row per alarm occurrence. |
| `alarm_event` | `alarm_id`, `at`, `kind` (`raised`, `cleared`, `severity_changed`, `bound`, `flap`), `source` (`history`, `open_set`, `metric`, `rule`), `payload` | Partitioned monthly. |
| `incident` | `id`, `title`, `root_alarm_id`, `root_entity_id`, `severity`, `state` (`open`, `acknowledged`, `resolved`), `opened_at`, `resolved_at`, `ack_by`, `ack_at`, `ack_stale` | |
| `incident_service` | `incident_id`, `service_id`, `impact`, `from`, `to` | |
| `event` | `id`, `at`, `kind`, `service_id`, `vdcm_id`, `entity_id`, `incident_id`, `actor`, `payload` | `kind`: `failover`, `switch_back`, `config_change`, `ack`, `comment`, `silence`, `notification`, `vdcm_up`, `vdcm_down`, `discovery`, `correlation_change`. |
| `state_interval` | `subject_type`, `subject_id`, `state`, `from`, `to`, `cause_incident_id` | Health timeline; basis for SLA. The open row of a service is closed when the service is retired, by the correlation engine and by the Syncer alike, at the later of the retirement time and the row's own `from`. |
| `correlation_rule` | `id`, `priority`, `key_type`, `enabled`, `normalisation`, `params` | Ordered and editable. |
| `alarm_policy` | `match` (name or `type_id`, app), `category`, `severity_map`, `service_affecting`, `raise_soak_s`, `clear_soak_s` | Defaults in §8.2. |
| `threshold_rule` | see §5.7 | |
| `maintenance_window`, `silence` | scope, `from`, `to`, recurrence, reason, creator | |
| `notification_channel`, `notification_rule`, `notification_delivery` | | |
| `alarm_settings_profile`, `alarm_settings_audit` | | |
| `kpi_daily` | `service_id`, `day`, seconds per state, `availability`, `outages`, `mttr_s`, `failovers`, `errored_seconds` | |
| `app_user`, `session`, `api_token`, `audit_log` | | |
| `outbox`, `lease` | | Coordination (§10). |

**Device tags.** A device carries any number of free-form tags (`vdcm.tags`, normalised on write), and a service has no device tags of its own: it carries the tags of the devices its member entities live on, so a service can span several. (The first-class `location` table and `vdcm.location_id` of migration 00022 were folded into the tags by migration 00023: each location's name became a tag of its devices.) Device tags are a **view filter, not an access boundary**: every role and every API token sees every tag and every device, nothing is hidden or denied by tag, and RBAC is unchanged (a tag is set by editing a device, which needs the engineer role). The filter narrows what a list, a count or a report shows. The API resolves the `deviceTag` values of a request once, in one shared helper (`internal/devicetag`, `Resolver`), to the ids of the live devices that carry any of them (matching is `lower(btrim(tag))`, so case and surrounding spaces do not matter; an unknown tag simply matches no device), and every endpoint then filters by that device list: alarms by `alarm.vdcm_id`, services by "any member entity's `vdcm_id` is in the list" (`EXISTS` over `service_member` and `entity`), incidents by the root alarm's device or an affected service (`incident_service`) that has one, reports by the devices loaded with each subject. A filtered service keeps its full health (it is not recomputed from the devices that carry the tag), which is why per-tag counts can add up to more than the total; `groupBy=deviceTag` in reports counts a device in each of its tags' groups for the same reason. `GET /device-tags` lists the tags in use with their device counts (the filter's options). There is no index on `tags`: the resolver scans the `vdcm` table (a few hundred rows at most) once per request. Notification routing, maintenance, silences, the audit log and metrics do not filter by tag. Endpoint by endpoint: `API_SPEC.md` §3.5a.

Example of a stored path (`service_path.graph`), abbreviated:

```json
{
  "stages": [
    { "index": 1, "redundancy": "pair", "hops": [
      { "vdcm": "vDCM-Source-01", "leg": "main", "active": false, "health": "ALARM",
        "inputs":  [{ "entity": "e-101", "protocol": "SRT", "label": ":25004", "health": "ALARM", "rootCause": true }],
        "blocks":  [{ "type": "passthrough" }],
        "outputs": [{ "entity": "e-140", "protocol": "UDP", "label": "233.31.1.11:50000", "health": "ALARM", "affectedBy": "e-101" }] },
      { "vdcm": "Source", "leg": "backup", "active": true, "health": "OK", "inputs": ["..."], "blocks": ["..."], "outputs": ["..."] } ] },
    { "index": 2, "redundancy": "none", "hops": [ { "vdcm": "CX vDCM-xCoder-03", "leg": "main", "active": true, "health": "WARNING" } ] }
  ],
  "edges": [
    { "from": "e-140", "to": "e-201", "link": "l-17", "active": false },
    { "from": "e-141", "to": "e-202", "link": "l-18", "active": true }
  ]
}
```

## 7. Correlation and aggregation

### 7.1 Two questions, three keys

Correlation answers two different questions:

- **Chaining:** which output of vDCM A feeds which input of vDCM B? (GW → transcoder → packager.)
- **Twinning:** which entities on redundant vDCMs are the same service? (1:1 pairs, pool members.)

The required key priority is Channel ID, then Sync ID, then protocol parameters. The reference material shows what each key can and cannot do, so each is used where it is valid:

| Priority | Key | Where vDCM has it | Chaining | Twinning |
|---|---|---|---|---|
| 1 | Channel ID (`channelId`) | Sources, output TSs, loop-through TSs, processing services | Yes, when provisioned identically on both sides | Yes |
| 2 | Sync ID (`syncId`) | XGRESS and ABR2TS input services only | No (outputs have none) | Yes (its documented purpose) |
| 3 | Protocol parameters | Every endpoint | Yes | Yes (same input address on both devices) |

A higher-priority key wins when keys disagree. A lower-priority key that agrees raises confidence.

### 7.2 Correlation keys and normalisation

Discovery writes normalised keys to `correlation_key` for every endpoint and service-level entity.

| `key_type` | Built from | Normalisation |
|---|---|---|
| `channel_id` | `channelId` | Trim; case-fold; **ignored** if empty or in the placeholder list (default: `content_name`). Scope: the stream. If the stream carries more than one service, the key is combined with the service ID (`channel_id#sid`). |
| `sync_id` | `syncId` | Trim; ignored if empty. |
| `udp` | XGRESS source or output: `targetIp`, `targetUdp`, `vlanId` when non-zero. The sender address is stored beside the key: for an output it is the IP of its interface (or `sourceIPAddress` when set); for an input it is `sourceIp` when not `0.0.0.0` (vDCM fills it even in `IP_UDP` mode) or the `sourceIps` list | Multicast: `udp:<group>:<port>[%<vlan>]` with attribute `sender`. Unicast input (`targetIp` = `0.0.0.0`): one key per IP address of the receiving interface (interface IP, aliases, VLAN IPs): `udp:<ifaceIp>:<port>`. |
| `srt` | Output `srtSettings.target`, source `srtSettings.source`, `mode`, `streamId` | Listener side: `srt:<listenerIp>:<port>` for each IP of the listening interface; a listener bound to **Any** (`listenInterface` Any) is keyed on every data and VLAN address of the device (a caller may dial any of them), not only on the address of the output's own interface. Caller side: `srt:<destinationIp>:<port>`. `streamId` is stored and compared only when both sides have one (listeners have none). A host name is kept as the device wrote it; the addresses it stands for are computed at every correlation run from the registered hosts and aliases of the devices and the resolution table of the asynchronous resolver (`internal/hostid`, §7.3 step 1, `docs/DESIGN_PATH_PAIR_ROBUST.md` §6). |
| `rist` | Same pattern as SRT with `ristSettings` | `rist:<listenerIp>:<port>` |
| `zixi` | `streamName` plus broadcaster address | `zixi:<streamName>`, plus `zixi:<host>:<port>/<streamName>` when the address is known |
| `rtmp` | Output `destinationUrl` + `streamKey`; source `ABR_Url` or `streamKey` | `rtmp:<host>/<app>/<key>` |
| `http_ts` | Output `httpSettings.servers[].url` + `streamName`; source `ABR_Url`, `backupUrl`, secondary URLs | URL with scheme, default port and trailing slash normalised |
| `abr_url` | Packager `publishingURL` + presentation name; source `ABR_Url` | Same URL normalisation |
| `st2110` | NMOS `senderUUID`, or essence IP and port | |
| `ts_ident` | `TSID`, `ONID` | Confirmation only; never creates a link alone |
| `svc_ident` | Service ID (`sid` / `serviceId`), service name | Used to match services *inside* an already linked stream |

Rules are data: each `correlation_rule` row names a key type, a priority, normalisation options (case-folding, regular-expression extract for sites that encode the channel in a naming scheme), and tolerances. Engineers can add, reorder and disable rules, and try them with a dry run before saving.

### 7.3 Algorithm

Runs on the engine leader whenever inventory, redundancy state, HA membership, rules or overrides change. It is incremental: only vDCMs with changes and their neighbours are re-evaluated. A full run over 200 vDCMs and 10,000 services is a hash join over at most a few hundred thousand keys and completes in well under a second.

```mermaid
flowchart TD
  a["1. Build stream links: match output endpoints to input endpoints by key"] --> b["2. Score candidates"]
  b --> c{"3. One clear candidate?"}
  c -- "yes" --> d["Link: auto"]
  c -- "several, same HA group" --> e["Links to each: redundant legs"]
  c -- "several, unrelated" --> f["Links: ambiguous, review queue"]
  d & e & f --> g["4. Match services inside linked streams by SID, then name"]
  g --> h["5. Add twin edges: same sync_id, or same channel_id, or same input key, or same name and input in a pair, on vDCMs of one HA group"]
  h --> i["6. Connected components of the service graph = logical services"]
  i --> j["7. Assign stable identity by anchor key"]
  j --> k["8. Path builder: stages, legs, active markers"]
```

1. **Stream links.** For every input endpoint, look up output endpoints on *other* vDCMs with an equal key, in rule priority order. Self-matches (a device looping to itself) are allowed only for explicit loopback keys.
   **Evidence classes and host identity** (`internal/correlation/hosts.go`, `internal/hostid`, `docs/DESIGN_PATH_PAIR_ROBUST.md`). A *wire* is a protocol key (udp, srt, rist, zixi, rtmp, http_ts, abr_url); a *label* is a channel ID or a name; ts_ident, service IDs and bitrate only confirm. Matching runs on the **match forms** of a key: a key whose host is a name stands also for every address of the device(s) that the name is registered or aliased to (`vdcm.mgmt_host`, device and node names, the first label of a registered FQDN when unique) or that DNS resolved it to (the table the resolver keeps; the run never asks DNS and an unresolved name matches nothing); a loopback or unspecified host, or port 0, is never a cross-device key (on an output it stands for the device's own addresses). A name restricts the match to the devices it belongs to (the same private address at two sites is not a match for the other site); an address that two devices of different groups own gives an `ambiguous` link. Between the two devices of **one HA group** a label is twin evidence and never a link (`same_group_label`); a wire is a relay and is kept (note `group_internal`) unless the two are wired both ways or the receiver sends the very key it would receive (`same_group_cycle`, `same_group_twin_key`); an operator's pin always stays. A label that matches both ways between two devices names no direction and is no link (`label_symmetric`). The channel ID that every hop of a chain carries also matches the input of an EARLIER hop by label alone, so two more rules keep a label from pointing back up a chain (an internal note that is not part of this repository): an input that plays a **TS file or reads a tuner** (`TSFILE`, `ISDB-T`, `ATSC1`, `ATSC3`, `DVB-T`; `vdcm.OriginOnlySource`) is always an origin and gets no link at all (`origin_input`; ASI and SDI inputs are not in the list, a cable can join them to another device), and a label-only candidate whose output the input's own stream already reaches is no link, because the programme would feed itself (`label_loop`: the stream is followed from the input through its device's main routes (`routes`, `processes`, `ts_routes`, the rungs of a processing service) and over every `auto` or `pinned` wire link, so a different programme on the same two devices is not touched; an operator's pin stays). The input is then resolved again without that candidate. Explain says which fate every candidate met and how every host name was resolved.
2. **Scoring.** Base confidence by rule: `channel_id` 0.95, protocol key 0.90, `zixi` by name only 0.70. When the input names a sender address, candidates whose sender differs are discarded if at least one candidate's sender matches, and the match adds 0.05. Add 0.03 each for agreeing `ts_ident`, agreeing service ID set, and measured bitrate within 5 % on both ends (when both are streaming). Subtract 0.30 when a higher-priority key is present on both sides and disagrees. Links below 0.60 are not created.
3. **Candidate resolution.**
   - One candidate: status `auto`.
   - Several candidates that are members of one HA group: all are linked; they are redundant legs feeding the same input.
   - Several candidates on unrelated vDCMs: all are stored with status `ambiguous`, the best-scoring one is used provisionally, and the case enters the review queue. The path is shown with an "ambiguous" marker until an engineer pins a candidate, rejects candidates, or declares the devices an HA group.
   - No candidate: the input is an **origin** (the service enters the monitored domain here) and the output is a **delivery point** (it leaves here). Both are normal ends of a path.
4. **Service matching inside a stream.** A link connects streams, and a stream may be an MPTS. For each linked pair, upstream output services are matched to downstream input services by service ID; if SIDs are remapped, by service name (`OutputService.name` against `serviceSystemName`); a single service on each side matches regardless.
4a. **Backup source (TS-backup group).** A device can name a backup TS for a main source (`ts_backup` edge, attributes `backupOf`, `backupIndex`, `tsBackupMode`): the main and its backups are one logical input. Two encoders often feed them, one the main and one the backup, sending the **same multicast group and port**; what tells them apart is the sender address (SSM `sourceIp`) that each input names and each output carries, which step 2 already uses (lab: gateway input A names the main encoder's interface address, input B the backup encoder's, so every link is exact, `auto`, 0.99). The input services of the two TSs, however, sit in different segments of the device (a loop-through service holds one, a service routed to an HTTP output may hold the other, and a service may route from either), so step 4 alone joined the upstream device to one segment and left the backup encoder as a service of its own (an "unmatched upstream" in the path, "backup leg and it is active" from its device role). `correlation.tsGroups` (`internal/correlation/tsbackup.go`) therefore pairs, for a link into a source of a TS-backup group, each upstream output service with the input services of **every source of the group** (the source itself included) and joins every segment those input services sit in. The identity is strict: a case-folded name in common (input service name, `serviceSystemName`, `serviceUserName` against the output service name), or the same service ID when neither side has any name; the single-service shortcut of step 4 is never used for the group, and a backup TS that carries another programme (same SID, different name) does not join. The link must be `auto` or `pinned` (never ambiguous). Receive-only inputs (6a) use the same pairing, so the backup input is no receiver any more. The result is one service whose stage 1 holds the main and the backup encoder, wired to input A and input B of stage 2. `service.Build` is not changed, so no single-device service changes its anchor.
5. **Twin edges.** Between vDCMs of the same HA group, service-level entities are twins when they share a `sync_id`, or a `channel_id` key, or their streams share an input protocol key and the same service ID. Twin edges never cross HA groups unless a pinned override says so.
   - **Name twin (pair name join, `internal/correlation/nametwin.go`, `docs/DESIGN_PAIR_NAME_JOIN.md`).** Added for services whose input has no key that two devices share (an SRT or RIST listener, a service the operator never gave a `sync_id` or a `channel_id`): two services of the two devices of **one HA group of type `pair`** (mode `active_standby` or `active_active`; never a pool, never two groups, never a device outside a group, whatever its declared main/backup role) are twins when **both** hold: (1) the same name (the folded names of the output, decode-output and processing services of the two segments are the same set; trimmed, case-insensitive), and (2) the same input: every carrying input service has a counterpart on the other device with the same input service name, the same input protocol, the same configured address key including the port (UDP: group and port, `:port` when unicast; SRT and RIST listener: the local reception port, both devices listen on `:10000`; caller: the remote host and port; Zixi, RTMP, HTTP and ABR: the stored stream keys) and, when both have one, the same service ID. It is conservative: the name must be unique on each device (two services of one name on a device, whatever their inputs, are `ambiguous`: nothing is joined, Explain says so); two services of one device are never joined; the other keys win (a pair they join stays, a service they joined to another one is not joined again by name, and a `sync_id` or `channel_id` that both services hold and that disagree drop the name twin). A joined pair is an ordinary twin edge (weight 0.85, below the others), so the two chains become one service with a pair stage of both hops, the oldest stored row keeps its id (Reconcile) and the other is retired with `forwarded_to`, tags are united (`service.CarryTags`), the stored masks, silences and maintenance windows follow, and the pieces split again when the group is deleted, a member leaves, the names or inputs diverge, or the kill switch (`redundancy_model.pairNameJoinOff`) is turned on. Stage, mode and protection need no change: a stage of two hops of one `pair` group is a pair, an `active_active` pair shows `haGroup.mode` and raises no `running_on_backup` nor `protected`, an `active_standby` pair follows the usual backup rules. `GET /correlation/explain` says `twin by name and input within HA pair <name>` with the keys compared.
6. **Logical services.** Build a graph whose nodes are service-level entities (input services, processing services, profiles, output services, packagers) and whose edges are: in-device edges from discovery (routing, processing, alternates, backups, merges, packaging), cross-device service matches from step 4, and twin edges from step 5. Each connected component is one logical service. Streams are attributes of hops, not connectors, so two programmes sharing an MPTS do not merge.
6a. **Receive-only inputs.** A service is built from its outputs outward, so a device that gets the stream of a service but forwards none of it (the input service feeds no output, hence is in no single-device service) would never be pulled in by step 6: the link is stored, yet the path stops at the sender and an alarm on the receiving input belongs to no service. `correlation.attachReceivers` (`internal/correlation/receivers.go`) closes the gap from stored facts only, after the components are built:
   - it uses a `link` of status `auto` or `pinned` (resolution `single`, `legs` or `pinned`). A `rejected` link is never used, and neither is an `ambiguous` one, **provisional or not** (step 6 may follow the provisional candidate of an ambiguous link; an extra member must not hang on a guess), so an input with several unrelated candidate senders attaches to none until the review queue settles it;
   - from an output endpoint that carries a service of the logical service, into a `source` of **another** device;
   - the receiver is the source plus those of its input services that sit in no segment (they feed no output of their device) and match an output service of the stream that step 4 did not pair with a segment of that source, by the rule of step 4 (a single service on each side matches; otherwise by service ID, then by name). A source with no input service at all (the device has not listed the programmes) is a receiver on its own when the stream carries exactly one service of the logical service. Nothing is matched by name beyond that;
   - the entities become members with role `receiver` (`service.RoleReceiver`) of the logical service, in `service_member`. An entity the service already holds keeps its role. The logical service keeps its anchor, name, stages and device list: receivers add members only. A receiver is dropped on the next run when its link goes (keys changed, link rejected, device removed) or when it gets an output: its input service then has a segment, step 4 merges it as a normal stage and the role changes to the normal ones in the same reconcile;
   - at most 16 receiving sources per logical service (`Limits.MaxReceivers`), lowest entity ID first; `service.receivers_omitted` counts the rest and the path says so;
   - it runs inside the correlation cycle, adds no query, and its work is proportional to the number of links (a pass over the links that already exist). Nothing is manual: the next cycle after a deploy attaches the receivers that were always there, and a cycle with unchanged input writes nothing.

   The Syncer of each vDCM (`internal/service/sync.go`) ignores members with role `receiver`: it neither matches on them, nor deletes them, nor counts a receiver on another vDCM as making the service "foreign". Health, maintenance coverage, the "same input" marker and the whole-input view ignore them too, as described in §8.3 and §8.5.
7. **Stable identity.** §7.5.
8. **Path.** Stage index = longest distance from an origin along chaining edges. Twins share a stage. The active leg at each redundancy point comes from the redundancy loop (§7.4).

**Programme-level services** (`internal/service/programmes.go`, `docs/DESIGN_PROGRAMME_LEVEL.md`). The single-device builder (used by the Syncer and by this engine alike) forms one component per programme where one input service fans out into processing services that deliver differently named output services (every one of: plain chains, no pass-through branch, ABR profile, decode, alternate or packager, the input their only upstream, distinct non-empty output-name sets); the input service and its source TS are members of every programme and join none to another, so a link joins only the programme whose output it carries (the link into the shared input reaches all programmes that read it). The anchor, name and channel ID are the programme's. `redundancy_model.programmeSplitOff` switches it off. **Fallback names**: a generic or missing service name becomes `<name> @ <source>` (`fallbackNamesOff`). **Identity basis**: `GET /correlation/identity` and the Admin tab *Service identity* list the services without a reliable identity (basis and confidence from sync id, channel ID on the programme or on a whole TS, name uniqueness).

**Safe pairing of the services of a linked stream** (step 4, `matchServicesSafe`, `docs/DESIGN_PROGRAMME_LEVEL.md` section 8.1; switch `genericNameJoinOff`, on by default). One service on each side pairs as it always did; several are paired by a service id only when it is unique on both sides, then by a name only when it is not generic and not shared by several services of a side. What is left stays unpaired, and Explain says why (`links[].unpaired`). **Operator overrides of the programme split** (`different_programme`, `one_programme`, section 8.2): decided by the single-device builder before the automatic fan-out rule (`service.BuildDetailed`, `Options.Overrides`), by both the Syncer and the engine from the same `correlation_override` rows; a newer override wins over a contradicting older one, an override that cannot be honoured changes nothing and says why, and `programmeSplitOff` switches them off with the automatic split. **Stored identity** (section 8.3): `apply` writes `service.identity_basis`, `identity_confidence` and `identity_reason` for a created service and, for a kept one, only when they are missing or differ; no event, no path version.

**Path check** (`internal/path/check.go`). Every graph the path builder makes (legacy and groups model) is checked: a link between two devices of one HA group that only a label supports is left out of the drawing, so the pair is drawn as one stage with both devices side by side; two devices of one pair at different stages without a wire, a link cycle between devices, an active/active pair drawn as running on backup and a stage numbering with gaps are reported. The findings are stored in the graph (`diagnostics`, absent when clean), shown in the Path tab ("Path check") and raise the monitor alarm `path_inconsistent` (`internal/pathcheck`, warning, cleared when the next stored path is clean).

Guard rails:

- A component larger than a configurable size (default 200 entities or more than 12 stages) is not accepted silently: it is split at its weakest link and flagged for review, because it almost always means a placeholder key slipped through.
- Keys that match more than a configurable number of endpoints (default 8) are treated as non-identifying, logged, and listed on the correlation admin page.
- Overrides always win: `pinned` links are kept even if keys change, `rejected` links are never recreated, and manual "these two entities are the same service" or "never merge" statements are stored and applied in step 6.

### 7.3a Learning from real topologies: classes, explain, corpus

Every source (input) entity ends in exactly one **class** (`correlation.Classify`): `resolved` (auto/pinned, confidence >= 0.80), `resolved_weak` (weak key or below 0.80), `receive_only`, `ambiguous` (several unrelated senders), `unresolved_upstream` (linked, but the sender's service is not part of the service that holds the input), `loopback` (names its own device as the sender), `origin` (no sender among the monitored devices: a file, an external source, ASI/SDI). The lab today: 179 inputs, 29 resolved, 13 receive-only, 3 loopback, 1 unresolved (a backup TS that carries another programme), 133 origins, 0 ambiguous.

**Explain** (`correlation.Explain`, `GET /correlation/explain?entityId=`) answers "why was this input matched to X, or not": the keys it looked at (and which were left out as non-identifying), every output that shares a key and the fate of each (linked, or dropped because it is on the same device, SRT/RIST modes do not pair, an operator rejected it, only the channel ID matches, the input names another sender, below 0.60, an operator pinned another group), the sender addresses the input names, the TS-backup group, and what the service step did with each link (`direct`, `backup_group` or nothing; joined, receive-only or not joined, with the reason). It is computed on the stored state by the same code as the engine (a by-product trace, never an input), writes nothing and is also the audit: without `entityId` it returns the counts per class and the inputs of the classes asked for. The path's Unresolved stub opens it ("Why is this unresolved?").

**Corpus.** `cmd/corrfixture` writes `internal/correlation/testdata/corpus/*.json` from an installation: devices, entities (a whitelist of attributes, the keys) and in-device edges, with unicast addresses, programme and content names, URLs and device names replaced consistently (equal stays equal, so every match and every miss is the same as on the original; credentials, raw payloads, tags and URLs never enter). `TestCorpusGoldens` replays every file through `Run` and compares links, services and the class of every input with `*.golden.txt` (`go test ./internal/correlation -update` after reviewing a diff). The files: `whole_lab` (every topology of the lab: 1:1 chains, an HA pair of gateways, fan-out, receive-only taps, SRT caller/listener, loopbacks, a backup TS with another programme), `pylon_backup_source` (this case) and `srt_listener_any`; the redundancy rebuild adds `gold_plaza_lab`, `svc_alternate_backup`, `out_alternate`, `shared_backup` (lab slices, same sanitiser) and the hand-built `same_programme_alternate`, `ts_backup_n3`, `loopthrough_mpts` and `switched_alternate_virtual` (`test/corpusgen/redundancy_corpus.py` writes them through `corrfixture -json`; each file carries its description in its `note` field; the goldens are added by `go test ./internal/correlation -update` after a review). Synthetic scenarios (`scenario_test.go`, `tsbackup_test.go`) cover what the lab has not: pools, ASM ambiguity, an HA twin. When a topology is mis-correlated in the field: export it with `corrfixture`, add the golden, fix the rule, review the diff.

### 7.4 Which leg is active

| Level | Source of truth |
|---|---|
| Device (pair or pool) | `Node/Status.nodeActiveState`, `backup.currentActivation`; on an N:1 backup, `heartbeatConnections[].isMainPeer` names the main it replaced |
| Device declared main/backup without an HA group | The same device facts. When one stage holds exactly one `main` and one `backup` (or `spare`) device that the operator declared (`vdcm.ha_role`) but never put in an HA group, they are judged as a pair: the one that reports itself active carries, the other is a standby leg; with no report the main carries. Any other declared device outside a group is standby only when it reports itself inactive. A device that declared no role is its own main leg and active. The stage is `redundancy: pair` without an `haGroup`. Nothing is written to `ha_group`: that stays the operator's decision (the suggestions page proposes it) |
| Input TS backup | `Sources/Backup.activeBackupTS` (0 = main), `vdcm_ts_status_gauge{type="Input_InBackup"}`. The sender behind the backup input is the **backup source** of the service (step 4a): stage 1 holds the main and the backup sender. A hop whose outputs reach only backup-role inputs while another hop of its stage reaches a main-role input is shown as the `backup` leg when its device says nothing about itself (no HA group, no declared role); declared roles and groups keep precedence. The backup source is a hot standby while the gateway takes input A: it makes the service `protected` only when the gateway takes input B (backup input) or when it carries alone |
| Service alternates and backups | `activeState` in `OutputServices/BulkAlternates` and `ProcessingServices/BulkAlternates`; `vdcm_service_status_gauge{type="Output_InBackup"}` |
| Between devices | The upstream endpoint linked to the downstream device's *active* source |
| Hitless merge | All legs carry, so there is no active leg to find. A merge leg that is not received has a status of its own: the hitless-merge alarms 795 (both apps), 1026 and 1028 are bound to the owner (northbound reporting is on for them in the lab) and say that at least one stream is not received (`GroupFacts.MergeLost`, REDUNDANCY_DELTAS 2.1); the device also keeps per-leg packet counters (Missing Packets on Main and on the HM Backup, guide p.985 and p.1049), which the monitor does not read yet (backlog). A leg is judged by those alarms, its own `Input_TSLoss` and its bitrate; both legs lost is `both_lost` |

**A backup that is slow to appear.** Every device is discovered on its own 5-minute timer, so a stream added to a main and mirrored to its backup by settings sync shows up on the backup up to 5 minutes later; until then the path shows the main alone, which is true to the stored inventory (the backup has no such service yet) and nothing is invented. To shorten the window, a discovery that changed anything sends the device's redundancy partners (an HA group, or devices whose `backup.role` configuration names each other, `correlation.PeersOf`) to be discovered again 15 s and 75 s later (`monitor.PeerRefresher`; at most one burst per partner in 2 minutes, which also ends ping-pong). The regular timers are unchanged. The correlation does not need an HA group to join a backup: any input whose key equals the sender's output (same group *and* port) is linked, so a multicast with two receivers gives two links and both devices become members of the service at the same stage; an HA group only adds twin edges for entities that no link joins.

**Redundancy-group model (setting `redundancy_model`, default `groups` since 2026-11-24).** The rows above are the evidence the rebuilt model reads, per redundancy group and not per hop (§5.5 *Redundancy groups*). The order is: the REST selection (`activeBackupTS` of `Sources/Backup`, `activeState` of each entry of `OutputServices/BulkAlternates` and `ProcessingServices/BulkAlternates`); then the gauge (`Input_InBackup`, `Output_InBackup`; the processing status `serviceInBackup` for a service alternate, which is polled in turn and so counts as fresh for 5 minutes); then the health of each leg (`Input_TSLoss`, `Input_Svc_Loss`, the alarms bound to the leg, and for an idle standby the device's own `receiveState` and `receiveMode`); then the role and reachability of the leg's device (an inactive node of a Main/Backup pair is `n/a`, never lost). The gauge decides whether a group is in backup when it is fresher than the REST answer, REST decides which leg when it is at most 30 s old; if only the boolean is known the group is "on backup (leg unknown)"; a disagreement that lasts more than 5 minutes raises the INFO monitor alarm `redundancy_state_unknown`; with no signal at all the main carries, marked inferred. The state is read by a fast loop per device (`redstore.Loops`, which runs only while the model is `shadow` or `groups`, every `fastLoopSeconds`, default 30, four calls: `Sources/Backup`, the two `BulkAlternates` lists and `Node/Status`; load in [`DEVICE_LOAD.md`](DEVICE_LOAD.md) §2a) that writes only `redundancy_leg`; discovery (5 minutes) writes the topology. An alternate (`alternateSources[>0]`) is program switching, not redundancy (guide p.841-845): it is `n/a` while it is not on air and `switched` (INFO, never a warning, never protected) while it is; a virtual alternate has no input and no entity and is only ever on air or not. Mixed has a fallback leg, the last-priority backup, and behaves like Floating on its regular legs. The monitor never writes a backup setting: the configured mode is read and respected (Floating and NonRevertive on a former backup with all legs healthy are OK with an INFO note, Revertive and the Mixed fallback warn, a mode the device did not report is no judgement). **Backup chain health (owner rule).** A leg that is fed by another device's service (`upstream` `external`) is also judged by the chain that makes its stream on the sender device: `path.FillLegFeeds` (called by both facts loaders, `path.loadGroupFacts` and `redundancy.LoadGroupFacts`) finds the sender output the correlation linked to the leg's source (link `auto` or `pinned` only), the live service that carries it (the one that holds the leg's source as a receiver when several do), builds that service's live path (the builder gives the nodes the health of the open alarms, gauges and device reachability, no device call) and cuts what leads to the output (`AncestorsOf`: input, blocks, output, in signal order, without a standby input or the standby device of a pair). `LegFacts.Feed` carries it into `redgroup.Evaluate`: a chain in ALARM makes the leg `lost` ("feed chain: <node> <alarm>"), in WARNING `degraded` (still counts as not lost), UNKNOWN only adds a reason; a standby that is lost or degraded makes the group WARNING (`backupIssue`), and the chain's worst health of the last 30 s is used so that a flap does not flap the group. The leg state carries the chain for the UI (`LegState.feed`). Alarms: `redundancy_lost` ("Backup lost") with the feed reasons, and `redundancy_degraded` (WARNING, `red|degraded|<groupId>|<leg>`, "Backup degraded"); both clear when the chain is OK. See `REDUNDANCY_DESIGN.md` section 3.

A change of active leg produces a `failover` or `switch_back` event on the service timeline and, by default, an `info` monitor alarm. A service whose active leg is not its main leg is `protected` and its health is at least `WARNING`. What counts as "running on the backup" is the global setting `protection` (`docs/API_SPEC.md` §Settings): `failover` (default) looks only at the path that carries the service, per stage the active hops that are not on a backup leg, else the active backup-leg hops, and ignores a backup leg that is merely active next to an active main leg (a hot standby; a redundant pair keeps its inputs opposite on purpose); `any_backup` is the strict rule (any active backup-leg hop or any active backup input); `off` never sets the flag from the path. The condition is written once (`path.ProtectionReasons`, mirrored by the jsonpath `path.ProtectedJSONPath` that `refreshProtected` runs) and shared by `service.protected`, the Services `notes` and `running_on_backup`.

**HA membership (one place, one writer).** A device's place in an HA group is two columns of its row, `vdcm.ha_group_id` and `vdcm.ha_role`; they are one fact. The **group is the single place that edits membership** (the HA groups dialog, `POST/PATCH/DELETE /ha-groups`); the device dialog only shows it. The columns stay as the readers' interface (path, redundancy, correlation, notify, maintenance, sla, reports all read them), but they are **server-owned**: exactly one function writes them, `correlation.ApplyMembershipTx`, and every writer calls it inside its own transaction: the groups store, `POST/PATCH /vdcms`, the Excel import (all rows of a file together) and the soft delete of a device (`internal/registry/pgstore.go`). It takes the lock on the groups first (so two changes run one after the other and cannot deadlock on row order), reads the state, resolves the requested changes (`ResolveMembership`, pure and shared with the registry's pre-validation and the import's dry run) and validates every group the change touches **as it will be afterwards** with `ValidateGroup` (a pair: at most one main and one backup, no member or spare; a pool: member and spare for what is written now), then writes both columns of each changed device in one statement. Meanings, the same on every path: `standalone` means no group (role `standalone` leaves the group; a group with role `standalone` is refused); a group without a role is the free slot; a device that leaves (or is removed) leaves a vacancy in its group, which stays; deleting a group clears both columns of every device that pointed at it (removed ones included), audited with the members. The correlation fingerprint covers both columns, so one transaction per change means a run never sees a role without its group.

*Declared, not confirmed.* A role without a group (the old device dialog, scripts, an import row) is still accepted and still drives the implicit pair of `assignLegs` (the table row above and `path/build.go`, unchanged), with a warning. It is the state `declared` of the device (`ha.state`), never turned into a group by the monitor: the name twin (`nametwin.go`, group type `pair`), the pair mode, notification and maintenance scopes and "availability by HA group" need a group, and an operator creates it, with the preview of `cmd/corrplan` first.

*Detection (`internal/correlation/hadetect.go`).* The monitor reads what the devices themselves report (`backup.role`, the heartbeat and settings-sync peers, `node_active`) and proposes pairs and pools as suggestions (`GET /ha-groups/suggestions`, "Detected, not confirmed"), each with its evidence (which facts, per device). Two devices are proposed together only when both agree (a `backup.role` that belongs together and a peer link from at least one of them), or when the operator declared their roles; a suggestion needs one of these two reasons. Shared output keys are supporting evidence only and never propose on their own, because two independent setups that use the same sources emit the same outputs (the lab's `Source` and `vDCM-Source-01` are such a case). An engineer can dismiss a suggestion ("Not a pair", `POST /ha-groups/suggestions/{id}/dismiss`, audited `ha_suggestion.dismiss`): the dismissal is stored in `ha_suggestion_dismissal` (migration 00032, additive) per set of devices and the pair is never proposed again, whatever its evidence, until it is restored (`DELETE /ha-groups/suggestions/dismissed/{id}`). A suggestion is computed, not stored; `POST /ha-groups/suggestions/{id}/confirm` creates the group (`ha_group.detected = true`) in one call, and that call is the only way a detection becomes a group. A confirmed group is never changed by the monitor: where a device reports another peer or role than its group says, `HAGroupState.warnings` says so (`GroupWarnings`) and nothing else happens. Migration 00031 is data-only: it clears the membership of removed devices and fixes the pair and pool members with role `standalone` that have exactly one right answer; it creates no group and writes no row that is consistent already, so group ids and path content hashes do not move.

**Pair mode (Active / Standby and Active / Active).** An HA group of type `pair` has an operating mode, `ha_group.mode`. `active_standby` (the default, and every group that existed before migration 00027) is everything above: the backup waits, and a service on the backup is `protected`, `running_on_backup`, and a failover. `active_active` is a 1:1 pair whose two devices both carry the service all the time (hitless pairs, Live/Live, two gateways that both transmit); the operator says so, the monitor does not guess. Only a pair has the choice: a pool is always `active_standby` (the group CHECK refuses anything else), and the mode is applied per hop pair, so a service can pass an `active_active` pair at one stage and an `active_standby` pool or pair at another. The mode lives on `ha_group`, not on the device, because it is a property of the two together, and is carried into the path as `Stage.haGroup.mode` (`GroupRef.Mode`, written only for `active_active` on a stage that holds two or more hops of the group: a stage with a lone device of the group is judged as before). It is part of the graph and so of the content hash, which is why turning the mode on writes exactly one new version of each service that has the pair as a hop and nothing else does; the hop rows carry it as `hop.ha_mode`.

In an `active_active` stage (`path.Stage.ActiveActive`):

- `assignLegs` marks a hop active when its device is reachable and ignores `node_active` (the device may report anything or nothing): both devices carry or the device is down. The legs keep their names, `main` and `backup`.
- `ProtectionReasons` never counts the backup leg of the stage (a `ReasonBackupLeg`), in any mode of the global Backup rule, and treats every active hop as carrying, so only an active backup **input** of a hop makes the service protected. `ProtectedJSONPath` has the same clause (`haGroup.mode`), and the integration test that runs both over generated graphs includes such stages. The Backup rule (`protection` setting) still decides everything outside such stages.
- `redundancy.evalActiveActive` raises `redundancy_lost` (level `device`, warning, `detail.activeActive`) for the device that does not carry or is not healthy while its partner carries and is healthy, with the wording "one of the two active devices ... is not carrying the service". With both healthy there is nothing; with both failing nothing is raised there (their own alarms and the service health show it). `running_on_backup` is never raised at device level for the pair. Impact keeps the rules of §8.3: an alarm on a device that is not active (down) is capped at `redundancy`, one on a reachable device counts in full.
- `sla.DeriveFailovers` skips a stage that either of two consecutive versions marks `active_active` (`hop.ha_mode`): a partner dropping out and returning, and the version that turns the mode on or off, are no failover or switch-back in the timeline, the SLA figures and the failover report.
- `actions.Plan` lists the device hand-overs of such a pair with reason code `active_active` ("Both devices are active in this pair") and tells each action of the pair's devices `haMode`; the input and output switches inside a device are unchanged.
- `HAGroupState.modeHint` (`ModeHintOf`) suggests `active_active` for an `active_standby` pair of two reachable devices when both report `backup.role` `LiveLive` or both report `node_active`; it only appears in the HA group list and nothing acts on it.

### 7.5 Stable service identity

Re-correlation must not create a new service every time a key changes, or acknowledgements, history and SLA would be lost. Each service stores an `anchor_key`: the highest-priority key among its members (`channel_id`, else `sync_id`, else the protocol key and service ID of its earliest origin). After each run, components are matched to existing services by anchor key, then by the largest overlap of members. A split creates one new service and logs a `correlation_change` event on both; a merge keeps the older service and retires the other with a forward reference (`service.forwarded_to`). What an operator attached to a retired service by id follows the forward in the transaction that retires it (`correlation.FollowForwards`, one code path for every retirement): masks (`alarm_mask.service_id`), silences (`matcher.serviceId`) and maintenance windows (`scope.serviceIds`, de-duplicated) are re-pointed to the live service the retired one was forwarded to (through a chain, at most eight steps), one audit entry each (`service.forward`, with the old and the new service). It is idempotent, and it is stored rather than resolved at read time because the masks reference the service with `ON DELETE CASCADE`: a purge of the retired row would otherwise delete them. An old link to a retired service opens the service that carries it (`forwardedFrom` in `GET /services/{id}`); its alarms, incidents and history stay readable by its id. A merge puts several single-output services of one programme into one: it has one health and one SLA.

Display name, in order: operator override, name of the service at the last stage's output, input service name at the origin, Channel ID.

**Service tags survive re-correlation.** `service.tags` is written by the operator only (`internal/servicetag`); the two writers of the service rows, `service.Syncer.Sync` and the correlation engine's `apply`, carry it with `service.CarryTags` in the transaction that changes the rows: a service that absorbs others (retired with `forwarded_to`, or by the Syncer when their components became one) receives the union of their tags (its own first, then by age, case-insensitive de-duplication, at most 20), a service created out of members of another (a split, a replacement of a row retired without a forward) starts with the tags of the services it takes members from (shared service-identifying members only: `service.ReplacedBy`; a shared transport stream, a leg or a receiver proves nothing), a retired row keeps its tags, and a row that is not changed is never touched. Each carry that changed a row is audited as `service.tags_carried`. The identity rules above are unchanged. `API_SPEC.md` §3.5b.

### 7.6 Examples

**Chained (gateway → transcoder → packager).**

- vDCM G outputs `OutputTS` 233.31.1.11:50000 with service SID 1. vDCM X has an XGRESS `Source` with `targetIp` 233.31.1.11, `targetUdp` 50000 and input service SID 1. Key `udp:233.31.1.11:50000` matches; SID 1 matches. Stage 1 = G, stage 2 = X.
- X transcodes into five ABR profiles, each an output service in its own SPTS, and X's packager references those SPTSs by `outputTSId`. These are in-device edges, so all five profiles and the packager are in the same service.
- If packaging runs on a third vDCM P that ingests the profiles as SRT, X's five SRT caller outputs (`destinationIP:destinationUdp`) match P's five SRT listener sources (`interface IP:receptionPort`). Stage 3 = P.

```mermaid
flowchart LR
  subgraph G["vDCM G — stage 1"]
    gi["IN SRT listener :9000"] --> go["OUT 233.31.1.11:50000"]
  end
  subgraph X["vDCM X — stage 2"]
    xi["IN 233.31.1.11:50000"] --> xp["ABR ×5"] --> xo["OUT SRT caller ×5"]
  end
  subgraph P["vDCM P — stage 3"]
    pi["IN SRT listener ×5"] --> pp["Packager HLS + DASH"]
  end
  go -- "udp:233.31.1.11:50000 + SID 1" --> xi
  xo -- "srt:10.0.3.20:7001..7005" --> pi
```

**1:1 pair.** A and B are registered as a pair. Both receive the contribution feed and both are configured with the output 233.31.1.11:50000 (often with `streaming: Auto`, so only the active device transmits).

- Twinning: A's and B's input services share `syncId` "ultra-cl" (or the same `channelId`, or the same input key and SID). Their entities form one service with two hops at stage 1, legs `main` and `backup`.
- Chaining: downstream X's input key matches outputs on both A and B. Because A and B are one HA group, both links are created as legs. The active one follows `nodeActiveState`.
- Alarm aggregation: "TS Loss" on A and on B for this service are two raw alarms in one service. If only A fails and B is active and healthy, the service is `WARNING` + `PROTECTED`, not `ALARM`.

**N:M pool.** Mains M1…Mn and backups B1…Bm are registered as a pool. vDCM implements N:1 (`Main_N_Over_1`, `Backup_N_Over_1`); a pool with several backups is declared in the monitor.

- Normal operation: each service has one hop on its main. The path shows the hop with a "pool: m spares available" marker; spare capacity is derived from the backups' `nodeActiveState` and reachability.
- Take-over: backup Bk becomes `Active` and reports `isMainPeer` for the failed main Mi (or, if that is unavailable, its newly discovered entities carry the same keys as Mi's). Twinning attaches Bk's entities to the existing services as a second leg at the same stage and marks it active. Mi's leg stays in the path as inactive and failed. The service keeps its identity, history and acknowledgements.
- Alarms from Mi (unreachable, node failure) and the take-over itself roll up into one incident per failed main, with all moved services listed as affected and `PROTECTED`.
- If the pool has no spare left, a `warning` monitor alarm "pool has no backup available" is raised on the HA group.

**Ambiguous match.** X's input 233.36.1.1:50000 matches outputs on two vDCMs that are not declared as an HA group.

- If X's source names a sender (`sourceIp`), the candidate with that data address wins and the link is `auto`. This is the lab case: both gateways emit the group, the transcoder's source says `sourceIp: 203.0.113.109`, and only `192.0.2.103` owns that address.
- If no sender is known, both links are stored as `ambiguous`; the UI shows the path with the better-scoring candidate and a marker; the review queue suggests "declare these as an HA pair" when an HA suggestion (device-reported or declared roles; shared outputs alone never make one, §7.4) covers the two candidates.

## 8. Alarm handling

### 8.1 Ingestion and identity

- **Identity key** of a vDCM alarm: `vdcm_id | app | typeID | boardNr | portNr | tsRef | subID1 | subID2`, with `pid` appended when present. Alarms seen only through the metric use `vdcm_id | alarm_name | board | port | TS | service_id | pid | usertag` and are merged with the REST alarm when both describe the same subject.
- **Three sources, one state.** The history cursor provides ordered raise (`status: Open`) and clear (`status: Closed`, `severity: Cleared`) messages with device timestamps; raise and clear are paired by identity key. Raise time is always taken from history or, failing that, from first sight; the open set's `generationTime` is the query time and is ignored. An alarm has one clock for `opened_at` and `cleared_at`, in whole seconds: the device's `generationTime` converted with the device's offset for history messages, the monitor's observation time cut to the second for what it saw itself (open set, inferred clear, unknown offset); a clear is never dated before its raise (the ingestion moves it up, migration 00021 guards it in the database). The vDCM message numbers of the raise and the clear are stored on the alarm (`raise_number`, `clear_number`) and in the events' `messageNumber`. The open set (`type=open`) is the authority for "what is open now" and repairs anything the cursor missed, including after a buffer wrap or a monitor restart. `alarms_active_gauge` keeps alarm state flowing when REST is unreachable but metrics still answer, and supplies labels that help binding.
- **No replay storms.** History messages are only applied when newer than the stored cursor; the cursor is `(latestNumber, generationTime of the last message)` so that number wrap-around is detected. If the cursor is no longer in the device buffer, the engine resynchronises from the open set instead of replaying history. An alarm absent from two consecutive open-set polls is cleared with a clear time marked as inferred.
- **Time.** `generationTime` is converted with the device's time-zone offset from `node_time_zone_offset_seconds`; if host metrics are unavailable the vDCM's configured offset is used. Both the raw string and the UTC instant are stored.

### 8.2 Binding and policy

**Binding** resolves the alarm's subject to an entity, in this order:

1. `identification` → `sw_ref`. Build `boardNr-portNr-tsRef-subID1-` (omitting `subID1` when it is 65535) and look up the entity with that `sw_ref` on the vDCM. This is exact and covers sources, input services, output TSs, loop-through TSs, output services and processing services (`2-65534-<ts>-<service>-`). `subID2` is the PID for PID-level alarms. Note that `portNr` is zero-based while the `subject` text is one-based ("Port 1" is `portNr 0`; the local port is 65532).
2. If no entity has that `sw_ref` (metric-only alarms have no `identification`): `TS` + service ID → input service or output service. Direction comes from the alarm policy (names such as "Service loss at output" and "TS Out Loss" are output-side) and from which side owns that TS address.
3. `TS` only → source, output TS or loop-through TS.
4. `usertag` (+ `profile_id`, `pid`) → processing service or profile, matched on the processing service's user name.
5. Board and port only → interface. Board only → application (board 0 node, 1 Xgress, 2 vMFP) → the vDCM.
6. Anything else → the vDCM, flagged "unbound" for the admin page.

**Policy** maps each alarm name to a category, a monitor severity and soak times. Defaults:

| Category | vDCM alarms (alarm ID) | Default severity | Service-affecting |
|---|---|---|---|
| `loss` | TS Loss (55), UDP Stream Loss (7), Service Loss (28), Input Loss (899), Service loss at output (73), TS Out Loss (131), Streaming Error (844), SRT connection loss (945), RIST Connection loss (946) | critical | yes |
| `etr290_p1` | Sync Byte Error (2), CC Error (3), PAT Error (34), PMT Error (35), PID Error (9). "TS Sync Loss" in the brief is TS Loss (55), which is therefore listed under P1 as well | major | yes |
| `etr290_p2` | Transport Error (929), PTS Error (933), CAT Error (934), PTS Discontinuity (800), User Selected PCR PID Error (75) | minor | no (quality) |
| `etr290_p3` | Unreferenced Pid Error (32) | warning | no |
| `av` | Video Input Loss (558), Video Input Freeze (924), Audio Input Loss (561), Embedded Audio Input Loss (110), Audio Level Clipped (94), Invalid Video Format (37) | major | yes |
| `redundancy` | Service in Backup (Service Loss) (74), Service in Backup (TS Loss) (77), Service Redundancy Loss (117), TS Redundancy Loss (135), Redundancy Lost Warning (971), Redundancy Lost Error (972), Not Receiving Heartbeat Messages From Peer (84), Bond Degraded (993) | warning | no (risk) |
| `equipment` | Link Loss (4), Throughput mode problem (938), App Not Operational (39), Device Operational Failure (40), Time Offset (32777) | major | depends on binding |
| `ca` | Connection with CA System lost (26), No ECMG Connection Available (17), No EMMG Connection Available (994), Service Not Scrambled (822) | minor | no |
| `packager` | Packager Input Data Loss (871), Packager Communication Error To Origin Server (866), Packager HA sync problem (889), Packager Input Stream Config Mismatch (864), Packager Origin Server Not Connected, and the other Packager alarms | major | yes |
| `timing` | No PCR Present, Packager Input PCR Not Received In Time (858), Packager Input PTS Not Received In Time (859), Audio PTS Too Far Off (779) | major | yes |
| `licence` | Licensing Warning (847), Licensing Error (846) | warning | no |
| other | Any alarm not in the policy table | from vDCM severity: Critical→critical, Major→major, Minor→minor, Warning→warning, Indeterminate→warning, Information→info | no |

Alarm names and IDs are from the lab devices' alarm settings (313 alarms across the three scopes). Policy rows match on alarm ID first and name second, because names can change between releases.

**As built (M5-08).** The table above is the built-in default (`internal/alarm/policy.go`). Engineers change it per alarm with *overrides* (`alarm_override`, API in docs/API_SPEC.md §3.12.7): severity, category (which also decides whether the alarm can put a service in `ALARM`), raise and clear soak, flap count, window and hold-down. The layering is built-in classification, then the class policy (`alarm_class_policy`), then the override; the ingestion reads overrides through a cache of a few seconds and the write also rewrites the open alarms of that kind, so health follows within one engine cycle. An override never decides whether an alarm is recorded (its raise soak is bounded to 600 s and a lowered severity still stores the alarm); that is the job of masks. Every change is audited with before and after, and the UI shows default, override and effective value side by side.

**Status-derived alarms.** Because northbound-disabled alarms never arrive (§1, fact 7), the engine also raises its own monitor alarms from the status gauges: `Input_TSLoss`, `Input_Svc_Loss`, `Output_TSLoss` and `Output_Svc_Loss` equal to 1 become `ts_loss`, `service_loss`, `output_ts_loss` and `output_service_loss` on the matching entity. If a vDCM alarm of category `loss` is open on the same entity, the two are merged into one alarm with both sources recorded. The same applies to failovers: vDCM's own "Service in Backup" alarms are northbound-disabled by default, so failover detection relies on the redundancy loop, not on those alarms.

**Redundancy alarms.** Two more monitor alarms of category `redundancy` come from the stored service paths (`internal/redundancy`, M5-02): `redundancy_lost` (warning) while a service runs on its primary path and a configured standby (backup or alternate input, backup device, pool spare) is not healthy, and `running_on_backup` (info) while a backup leg or backup input carries the service, the same condition as `service.protected`. For a pair that runs Active / Active (§7.4 *Pair mode*) `running_on_backup` is never raised for the backup leg and `redundancy_lost` names the one of the two active devices that is not carrying. They are alarms of the standby entity on the standby's vDCM, one per entity with the services listed in the detail, debounced like the other monitor alarms and subject to masks, silences and notification rules. `running_on_backup` is information on top of the `WARNING` that `protected` already gives, so it does not change health and does not open an incident; `redundancy_lost` makes the service `WARNING` (impact `redundancy`, §8.5). Details and the exact conditions: `docs/API_SPEC.md` §3.4, *Redundancy alarms*.

P1/P2/P3 follow the priority table in the brief. Unmapped names are listed in the UI so that an engineer can classify them; nothing is dropped.

### 8.3 Soak, flapping, impact

- **Soak.** A raise is held for `raise_soak_s` before it becomes `open` (default 0 s for `loss`, 5 s for `etr290_p1`, 15 s for P2 and P3). A clear is held for `clear_soak_s` (default 15 s). vDCM applies its own `debouncingBegin`/`debouncingEnd` first; ours works across polls.
- **Flapping.** If an alarm identity changes state 5 times within 10 minutes (configurable), it enters `flapping`: it stays open, counts transitions, sends one notification, and leaves the state after 5 quiet minutes. This protects the NOC from an SRT link that drops every 40 seconds.
- **Impact.** For each alarm the engine asks where its entity sits in each service path:
  - on the active leg, service-affecting → impact `service`;
  - on an inactive leg, or the alarm is a redundancy alarm → impact `redundancy` (effective severity capped at `warning` for the service);
  - on a receive-only input of the service (`service_member.role = 'receiver'`, §7.3 step 6a) → impact `receiver` for that service, whatever the leg: effective severity capped at `warning`, like `redundancy`. The service shows the alarm (Alarms, Issues, Path) and is at most `WARNING`; it is never put in `ALARM` and the time is not an outage. A device-level alarm (`vdcm_unreachable`, `vdcm_not_ready`) on a device that holds only receive-only inputs of a service has impact `receiver` there;
  - not on any path (an input that is not routed) → impact `none`, shown only on the vDCM.

- **Deleting an alarm.** `DELETE /alarms/{id}` (engineer, API_SPEC §3.4) removes one alarm in any state. The row goes with its events (the partitioned `alarm_event` has no foreign key, so by hand), comments, impact rows and incident membership; the alarm engine recomputes the incident on its next pass. Because the device keeps reporting an active condition, the delete by default leaves a **dismissal** (`alarm_dismissal`, migration 00028): `Ingestor.raise` (device origin) and `Monitor.Reconcile` (monitor origin) skip an identity that has one. It is released by the device's clear message or by `MissedPollsToClear` complete reads without the condition, counted in the table like the `missed_polls` of an alarm; `Monitor` stays out of its idle shortcut while any is held, or the release would never be counted. `POST /alarms/delete` (API_SPEC §3.4) deletes up to 200 alarms by the same function (`deleteOneAlarm`), one transaction per alarm so that a failure is isolated to its alarm, with one `alarm.delete` audit record per alarm and an `alarm.delete_bulk` summary. The disk clean-up (`internal/diskhealth`) still never deletes an open alarm: that rule is about unattended deletion.

**As built (M5-01 to M5-03).** The state machine is `internal/alarm/lifecycle.go`, a plain value driven by raw observations (raise, clear, with their device time) and by the passing of time; `Ingestor` applies the observations, `Lifecycle.Tick` (run by the alarm engine every 3 s) the timers. Decisions that the text above leaves open:

- A raise soak longer than zero is lengthened by 6 s (`ObservationLag`): the monitor learns of a clear up to one history poll after it happened, and an alarm that lasted 2 s must not be promoted just because its clear is still on the way.
- Every raw transition counts for flap detection, including those of occurrences that never left the soak (a 2 s blip is two transitions). The transitions of an occurrence are inherited by the next occurrence of the same identity that starts within the flap window, which is how an alarm that clears for good between two raises (40 s apart, clear hold 15 s) is still recognised as flapping at the fifth transition. The fifth transition makes the new occurrence `flapping` from the start; the earlier occurrences stay as they were (suppressed blips, or normal cleared alarms).
- A flapping alarm is one row: raw raises and clears only change `cond_active` and `flap_count`; the timeline gets `flap_start` and, when it has been stable for the hold-down, `flap_end`. If the condition is on then it becomes `open`, if it is off `clearing` and, after the clear soak, `cleared` with the time of the last raw clear.
- `clearing` counts like `open` for health and incidents (that is the point of the hold), `soaking` counts nowhere. An alarm that ends inside its raise soak is stored `cleared` with `suppressed = true` and an `alarm_event` of kind `blip`; lists leave it out unless asked.
- The activity feed shows `raised` (written when the alarm opens, not when it starts to soak), `flap_start` and `cleared`.
- Impact is computed per service from the stored service path (`service_path.graph`): the entity's node on a standby input or in an inactive hop is `redundancy`, a redundancy alarm is always `redundancy`, anything else `service`; the result is in `alarm_impact` (per alarm and service) and `alarm.impact` (the strongest). Health reads `alarm_impact` and falls back to `service` when no row exists yet. `service.protected` is set from the same paths under the `protection` mode (by default the carrying hop is on a backup leg or takes a backup input; the rule is described with the active-leg markers in §7 and in `docs/API_SPEC.md` §Settings).
- **Backup services.** While a backup relation is active (§5.5 "Backup service"), an alarm on an entity of the backup service's chain that is not a member of the protected service gets impact `service` for the protected service too, through a derived position (`internal/incident/backup.go`, 30 s hold-down), and so does an alarm on a device itself (unreachable, not ready) that carries a part of the chain and hosts no member of the protected service (the protected service is added to the device's services); on standby no position is derived, so a lost backup input is `redundancy` as today and the rest of the chain does not touch the protected service. An alarm on the chain's own standby leg gives the protected service nothing. The derived `alarm_impact` row is the single mechanism: health, the cause of the state interval, notifications and the alarm lists read it (`service.DerivedImpactSQL`).
- **Receive-only inputs.** The impact of an entity that is a member of a service with role `receiver` is `receiver` (`incident.Position.Receiver`, read from `service_member.role`, not from the stored path: it holds before the path has been recomputed). An entity that is a receiver in one service and a live member of another has impact `service` overall and `receiver` for the first. The rest of the rules are unchanged: the roll-up walks upstream from the receiving source over its link to the sender's output, so a loss on the receiver that follows a loss upstream within the window is **consequential** to it and joins its incident (the incident's service entry for that service stays `service`); a loss on the receiver alone has no cause upstream and is **standalone**: it opens no incident (the roll-up skips groups whose only impact is `receiver`), it warns the service through `alarm_impact`, and when a root appears later it is picked up like any other alarm. `service.HealthUpdater` reads `alarm_impact` as before (`receiver` is neither `service` nor `none`, so the service becomes `WARNING`) and, for the time before the engine has looked at a new alarm, does not count an alarm on a `receiver` member in full either. A receiver device that cannot be reached does not make the service `UNKNOWN` (the reachability roll-up skips `receiver` members), and a maintenance window on a device that holds only receivers of a service does not stop the window of the sender covering it. Redundancy evaluation, the `protected` flag and the SLA failover figures skip the receive-only stage of the path (§5.5).
- Roll-up walks upstream over `entity_edge` (kinds `contains`, `routes`, `processes`, `ts_routes`, and `packages` in reverse) and non-rejected `link` rows, at most 16 steps; it ignores standby alternates. A parent must be a loss, AV or equipment alarm (or `vdcm_unreachable`), and must have opened no later than the window after the child. Three or more unreachable vDCMs at once are one incident of kind `connectivity`. A root that clears keeps its place in the incident for 10 s (a "ghost") so that the alarms it explained can follow; what is left after that becomes the root of a new incident.
- Alarms the monitor raises itself (origin `monitor`) keep their own debounce (two observations to raise, two to clear) and are not flap-detected.


### 8.4 Root-cause roll-up

Goal: an upstream input loss must not flood the NOC with alarms from every downstream vDCM.

1. Collect open alarms of category `loss`, `av`, `equipment` and vDCM-unreachable, with their bound entities.
2. For each, walk **upstream** along the active path (in-device edges and links). If an upstream entity has an open alarm of one of these categories that opened no later than `window` (default 10 s) after this one, this alarm is **consequential** and attaches to the furthest-upstream such alarm, which is the **root**.
3. Stream-level and device-level roots absorb service-level alarms beneath them: a TS loss on a source explains the service loss of every service in that TS; a vDCM that is unreachable explains every alarm state on it becoming unknown; a link-loss on an interface explains TS losses on that interface.
4. Each root with its consequential alarms is one **incident**. Affected services are all services whose active path passes through the root entity. The incident's severity is the highest effective severity among affected services.
5. Alarms with no upstream explanation are roots of their own incidents. Quality alarms (P2, P3) are never used as roots for loss alarms.
6. When the root clears, consequential alarms get `clear_soak_s` to follow. Any that remain open are promoted to their own incident, because something else is wrong.
7. If redundancy masks the failure downstream (the downstream device switched to its backup input), the downstream alarms clear on their own; the root incident stays open with the affected services marked `PROTECTED`.

### 8.5 Health state

Per service, evaluated on every change:

| State | Condition |
|---|---|
| `MAINTENANCE` | An active maintenance window covers the service or every vDCM on its active path |
| `UNKNOWN` | No fresh observation (older than 3 poll intervals) from any hop on the active path, and no hop proves the output healthy |
| `ALARM` | An open incident affects the service with impact `service` and effective severity `major` or `critical`; or the last stage's output is lost |
| `WARNING` | Any other open incident or alarm with impact `service`, `redundancy` or `receiver` (an alarm on a receive-only input, §8.3); or the service is `protected` (the `protection` setting, §8.3: by default only when the path that carries the service is on a backup, not when a backup leg is merely a hot standby); or a path link is ambiguous |
| `OK` | None of the above |

vDCM health uses the same scale: `ALARM` when unreachable, not `Ready`, or reporting node/app operational failure; `WARNING` for host threshold breaches, alarm-settings drift, or partial reachability (REST up, metrics down).

Acknowledging an incident does not change health; it stops repeat notifications. An acknowledgement becomes stale, and notifications resume, if the incident escalates or gains affected services.

## 9. What else a broadcast NOC needs

Additions beyond the brief, each with its reason. All are implemented as alarm policy, threshold rules or engine behaviour already described.

| Addition | Reason | Data source |
|---|---|---|
| Severity mapping from P1/P2/P3 and vDCM severities, editable | Different operators weight ETR 290 priorities differently; contribution feeds tolerate less than distribution | Alarm policy table |
| Flap suppression | Marginal links toggle alarms every few seconds; without suppression operators mute the channel and miss real outages | Alarm engine |
| Root-cause roll-up | One contribution loss can produce dozens of downstream alarms; the NOC needs one line with the cause and the affected list | Path graph |
| Protected vs impacted | "Failed over and on air" needs a different response than "off air"; both must be visible | Redundancy loop, impact rules |
| Redundancy-lost alarm when the standby leg is unhealthy | A dead backup is invisible until the main fails; it must be fixed while the service is still on air | Standby-leg alarms, `Input_BULoss`, pool spare count |
| Failover and switch-back events | Unexplained failovers point at an unstable main path; counting them per service finds chronic problems | `activeBackupTS`, `activeState`, `nodeActiveState` |
| Acknowledge, comment, silence, maintenance windows | Standard NOC workflow; planned work must not page anyone or count against SLA | Engine, UI |
| Availability and SLA per service | Contracts and internal KPIs are per channel | `state_interval`, `kpi_daily` |
| Errored seconds per service | The natural ETR 290 KPI, already counted by vDCM | `vdcm_svc_in_err_secs_total` |
| Output bitrate zero or low, input bitrate collapse | A stream can stop without a vDCM alarm being enabled; bitrate is the last line of defence | `vdcm_svc_out_bitrate_gauge`, `vdcm_ts_out_bitrate_gauge`, `vdcm_ts_in_bitrate_gauge` |
| CC error rate, PCR resets and discontinuities | Early signs of packet loss and source restarts before P1 alarms fire | `vdcm_cc_error_per_ts_sum_total`, `vdcm_pcr_reset_count_total`, `vdcm_pcr_discontinuity_count_total` |
| FEC health: uncorrected packets after FEC | Shows when protection is no longer keeping up | `vdcm_fec_missing_packets_post_sum_total` vs `..._pre_...` |
| SRT, RIST, Zixi input link quality: RTT, loss and retransmit rate, dropped, belated, buffer level | These links degrade before they drop; retransmit rate is the leading indicator. A dropped input link needs no rule of its own: the P1 alarms and the status gauges report it | `vdcm_srt_*`, `vdcm_rist_*`, `vdcm_zixi_*` |
| Listener outputs with no clients (shipped disabled) | A healthy SRT listener with zero clients means the downstream is not receiving. Disabled by default, because connection state on an output was judged not to matter (2026-11-05); the client count is still charted | `vdcm_srt_clients_connected_gauge`, `connectedClients` |
| Output dropped packets | Output congestion on the vDCM NIC | `vdcm_ts_out_dropped_packets_sum_total` |
| Encoder overload | Throttling degrades picture quality before anything fails | `vdcm_mfp_throttle`, `vdcm_throttle_internal_*` |
| Black frame insertions, frame injections and drops, video discontinuities | vDCM exposes no black or freeze *measurement*, but these counters show the processing chain concealing input problems | `vdcm_mfp_blackframeschange_total`, `vdcm_mfp_continousframeinj_total`, `vdcm_mfp_continuousframedrop_total`, `vdcm_video_discontinuity_count_total` |
| Audio loss, video loss and video freeze | vDCM reports these as alarms: Video Input Freeze, Video Input Loss, Audio Input Loss, Embedded Audio Input Loss, Audio Level Clipped. There is no silence or black-frame alarm and no measurement; the audit checks these alarms are enabled and northbound | Alarms, alarm-settings audit |
| ABR profile bitrate vs target | A profile stuck far from its target breaks adaptive playback | Profile `esRate`, per-profile output bitrate |
| Packager state | Packager in alarm, `publish` paused or disabled, drift, failed or retried pushes to each origin destination, segments not growing | `vdcm_packager_status_gauge{type="Pkg_Alarmed"}`, packager `/Status`, `origin_connect_count_total` (`txFailures`, `txRetries`, `drops` per `DestinationURL`), `segment_bytes_sum_total`, `frame_count_total` per profile |
| Decoder (baseband) output health | A decoder feeding SDI can drop or repeat frames or lose genlock without any TS alarm | `vdcm_bbo_*` gauges (buffer errors and drops, frame skips and repeats, `genlock_state`, `locked`) |
| ABR-to-TS input health | Download errors, CDN switches | `vdcm_abr2ts_*` |
| CA system connectivity | Scrambled services fail when ECMG/EMMG links drop | `Proxies/Status`, `ecmg_connection_status`, `emmg_connection_status` |
| Host health: CPU, memory, load, disk, temperature, memory errors | Hardware trouble precedes service trouble | `node_*`, `node_hwmon_temp_celsius`, `node_edac_*` |
| NIC state, errors, drops, carrier changes, bond degradation | A bond running on one member has lost its redundancy | `node_network_*`, `node_bonding_active` vs `node_bonding_slaves` |
| Process state and restarts | A restarting `DCM_MFP` explains a transcoder glitch | `node_vn_processes_num_processes`, process CPU and memory |
| Clock sync | Drifting clocks break ABR alignment, packager HA and alarm timestamps | `node_vn_chrony_offset_seconds`, `node_timex_sync_status` |
| Licence expiry and out-of-compliance | A lapsed licence stops services at a known date | `license/status`, `vdcm_license_count` |
| Alarm-settings audit | The monitor is blind to alarms that are disabled or not enabled for northbound (TS Loss is one of them on the lab devices); this was a stated requirement | `AlarmSettings/*` |
| Status-derived loss alarms | Loss must be detected even when the vDCM alarm for it is switched off | `vdcm_ts_status_gauge`, `vdcm_service_status_gauge` |
| Configuration change events | "What changed just before this started?" is the first triage question | Inventory diffs |
| Monitor self-health and dead-man signal | Silence must mean "all good", not "the monitor is down" | Self-metrics, heartbeat webhook |

## 10. Scaling, HA and resilience of the monitor

### 10.1 Scaling

- **Collectors** scale horizontally. Ownership of each vDCM is a row in `lease` renewed every 5 s. Collectors rank themselves for each vDCM by rendezvous hashing over the live collector set and claim the vDCMs for which they rank first; when a collector disappears its leases expire in 15 s and others take over. Adding a collector moves only its share.
- **Per-vDCM cost** is bounded: about 0.5 REST requests/s from the intervals alone (liveness 0.10, alarm cursor 0.20, status 0.13, inventory 0.08, open set 0.02), and 0.5 more on a device with processing services (the processing-status poll). Measured on the lab on 2026-11-10 (13 devices): 0.4 to 1.1 requests/s per device, 0.7 on average, about 6 KB/s of REST traffic for the whole fleet; plus two scrapes per 15–30 s (about 28 KB/s compressed for the fleet). 200 vDCMs are therefore about 140 REST requests/s on average and 220 at most, and need two modest collector replicas (`TECH_DECISIONS.md` §5). Method, tables and what was not measured: [`DEVICE_LOAD.md`](DEVICE_LOAD.md).
- **Engine** work is proportional to change rate. Normal operation is tens of observations per second; an outage of a shared source is a burst of a few thousand, processed in memory in milliseconds.
- **API** replicas hold a read model (services, health, open incidents) of a few megabytes and serve the overview without touching PostgreSQL. Lists are paginated and virtualised.
- **Beyond medium scale:** see the revisit triggers in `TECH_DECISIONS.md` §6.

### 10.2 Coordination without a bus

- **Outbox.** Writers insert domain events into `outbox` in the same transaction as the state change. Consumers track a sequence number, are woken by `NOTIFY`, and poll every second as a fallback. Delivery is at-least-once; consumers are idempotent.
- **Leader lease.** One engine holds the `engine` lease. The standby loads state from PostgreSQL continuously and takes over within 15 s of a missed renewal. A fencing token (lease generation) is attached to every engine write so that a stalled former leader cannot overwrite newer state.

### 10.3 Failure behaviour

| Failure | Effect | Recovery |
|---|---|---|
| One `api` replica | None for users behind the load balancer; WebSocket clients reconnect and resume by sequence number | Automatic |
| One `collector` | Its vDCMs are unpolled for up to 15 s | Lease take-over; open-alarm reconcile fills any gap |
| `engine` leader | No new correlation or incidents for up to 15 s; observations queue in the outbox | Standby takes over and drains the queue in order |
| `notifier` | Deliveries queue | Retried on restart; nothing lost |
| VictoriaMetrics | Charts show "history unavailable"; alarms, states, paths unaffected | Collectors buffer 10 minutes, then drop oldest; second instance (production) keeps charts working |
| PostgreSQL primary | Monitor read-only from the API read model; a banner states data is stale; collectors buffer observations in memory (bounded) | Replica promotion; services reconnect |
| Whole monitor | No monitoring | An external check on `/healthz` and the dead-man heartbeat webhook alert an independent channel |
| A vDCM stops answering REST but metrics work | Alarm state continues from `alarms_active_gauge`; vDCM health `WARNING` | Automatic when REST returns |
| Network partition to many vDCMs | One incident "N vDCMs unreachable" rooted on the monitor's own connectivity, not N×services alarms | Automatic |

On start-up the engine does not trust stale state: it marks all alarm state as "unverified", waits for one open-set reconcile per reachable vDCM (or 60 s), and only then emits clears. This prevents a restart from generating a wave of false clear and raise notifications.

## 11. Security

- **vDCM credentials** are stored encrypted (AES-256-GCM, per-record nonce, data key wrapped by a master key from a mounted secret; key rotation by re-wrapping). They are write-only in the API: never returned, never logged, masked in audit entries. Excel uploads are parsed in memory and not stored.
- **Two credential kinds per vDCM:** `read` (a "Rest guest" account is enough) used for all polling, and optional `privileged` used only by remediation actions.
- **TLS to vDCM:** verify against a CA bundle, or pin the certificate fingerprint captured at onboarding (trust on first use, shown to the user), or explicitly insecure. A fingerprint change raises a `warning` monitor alarm and stops polling of that vDCM over REST until an engineer accepts it.
- **Metrics endpoints** are plain HTTP without auth on vDCM. They carry no secrets, but the collector must sit on a trusted network segment. `OPEN_QUESTIONS.md` lists the alternative of reading metrics through the authenticated REST port.
- **TLS for users:** the `api` role serves HTTPS itself or sits behind an ingress that terminates TLS. HSTS, secure HTTP-only same-site cookies, CSRF tokens on mutating requests, a strict Content-Security-Policy. How it serves HTTPS is §11.2.
- **RBAC** as in `UI_DESIGN.md` §2.2, enforced in the API, not only hidden in the UI. Other write actions against vDCMs are confirmed as described in API_SPEC (§3.10, §3.12). Redundancy switches (`internal/actions`) do not: they need the engineer role, an explicit `confirm`, and one deliberate click on a popover that names the device and the target after the device has been read (a dry run); no reason is asked, the audit entry records who, what, when and where from (`via`: `path`, `panel` or `api`), and the switch can be undone with one click.
- **Audit log** records who did what, when, from where, with before and after values, for every mutating request and every vDCM write. It is append-only for application roles.
- **No server-side request forgery:** the thumbnail and "test connection" endpoints accept registered vDCM IDs or validated host and port fields, never free URLs. Notification webhooks may be restricted to an allow-list of hosts.
- **Least privilege in deployment:** non-root container, read-only root file system, no shell in the image, separate database roles for migration and runtime.
- **Supply chain:** pinned dependencies, vulnerability and licence scan in CI, signed images, SBOM published with each release.

### 11.1 Security controls as built (M7-05)

What the code enforces today, and where. Each item has an automated test (`TEST_PLAN.md` §5.9.1).

- **Sessions.** The cookie is `HttpOnly`, `SameSite=Lax`, `Path=/`, `Secure` over TLS (or `X-Forwarded-Proto: https`; `cookie_secure` forces it on or off). The value is 256 random bits chosen by the server; only its SHA-256 is stored. A sign-in never adopts a presented cookie and deletes the old session (no fixation). A session ends after 2 h without a request or 12 h in all, at logout (deleted on the server), when the user is disabled or deleted, and when the password or role changes. Roles are read from the user row on every request, so a demotion applies at once.
- **Passwords.** Argon2id (64 MiB, t=2, p=2, per-hash parameters). The login path hashes a dummy value for unknown users, so response time does not tell.
- **Password policy.** What a password must satisfy when it is set is an administrator setting (`app_setting` key `password_policy`, `auth.PasswordPolicy`, served by `internal/appsettings` at `/settings/password-policy`, If-Match, admin-only write, audited). The default is the former fixed rule: at least 12 characters, at most 256 bytes, three of four character classes unless 20 or more, not the user name, not a common password, not one repeated character; an administrator can lower the minimum to one character and switch each rule, with a "simple" preset for a lab. `auth.Service` reads the policy from the database at every password that is set (create user, set or reset a password), through the `auth.PolicySource` interface, so a change is effective at once in every process and needs no restart. It is not retroactive: no stored password is re-checked, nobody is forced to change theirs, and the login path never calls it. If the setting cannot be read or no longer validates, the default policy applies, never a weaker one. The policy changes nothing else in this list: the hash and its cost, the login throttling and lock, the audit redaction and the bootstrap administrator (checked against the default policy, since no setting can exist before the first user) are as before. A weak policy is the administrator's decision; the Admin page warns ("Weak passwords can be guessed quickly; keep the UI off the public internet") but does not block the save.
- **Login throttling.** An account locks for 15 minutes after 5 failures (the counter is not reset by time, only by a successful sign-in or an administrator's password reset); unknown names are counted the same way in memory, so "too many attempts" does not reveal which accounts exist. 20 attempts per minute per address. Counters for real accounts are in the database; the per-address window and the counters for unknown names are per process. What is typed as a user name is written to the audit log only when it names an account (people type passwords there).
- **CSRF.** Every mutating route behind a cookie session needs the `X-CSRF-Token` of the session and, when the browser sends them, a same-origin `Origin` and a `Sec-Fetch-Site` of `same-origin` or `none`. Sign-in applies the same origin test (login CSRF). Bearer tokens skip CSRF because a browser never adds them on its own. The WebSocket handshake checks `Origin` before it authenticates.
- **Authorization.** Every route is registered through `Require(minRole, ...)`; the exceptions are listed with a reason in `cmd/vdcm-monitor/routes_test.go`, which also asserts the role of every route and fails when a route is added without one.
- **API tokens** (`/api-tokens`, admin, session only): `vmt_` plus 256 random bits, stored as SHA-256, shown once, always with an expiry (default 90 days, at most 365), role chosen at creation, revoked by name. A token cannot create or revoke tokens.
- **Headers.** Every response: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, `Cross-Origin-Opener-Policy` and `-Resource-Policy: same-origin`, a `Permissions-Policy` that turns the powerful features off. `/api`, `/metrics` and the probes: `Cache-Control: no-store` and `Content-Security-Policy: default-src 'none'; frame-ancestors 'none'`. The UI: `script-src 'self'`, no inline script, `object-src 'none'`, `base-uri` and `form-action` `'self'`, `frame-ancestors 'none'`. `Strict-Transport-Security` only on TLS (own or `X-Forwarded-Proto: https`).
- **TLS serving.** Optional (`VDCM_MON_TLS`: `off` by default, `auto`, `file`); design in §11.2. With `off` the process serves HTTP for use behind an ingress or an SSH tunnel, as before.
- **Limits.** Header timeout 10 s, request 2 min, response 2 min, idle 2 min, headers 64 KiB; JSON bodies 1 MiB; the import file 5 MB (zip expansion capped at 64 MiB). Per caller and minute: search 600, exports 12, imports 12, reports 120, metric queries 900, requests that connect out to a device or channel 60. Over the limit: `429` with `Retry-After`.
- **SQL.** Values are always bound parameters. The few statements that assemble text (`services`, `alarms`, `incidents`, `audit-log`, `search`, `retention`, `metrics`) take every fragment from constants, a fixed whitelist or an integer; the filter strings only fill `$n` placeholders. `TestQueryParametersNeverBreakTheSQL` sends hostile text to every query parameter of every read route.
- **Requests to other hosts.** vDCM targets: host syntax (no URL, path, credentials), resolved addresses checked (loopback unless allowed; link-local, unspecified, multicast and cloud metadata addresses always blocked; IPv4-mapped forms judged as IPv4); notification channels: the `notify.Guard` check on the address that is actually dialled, optional host allow-list, no redirects, no proxy. The device clients follow redirects only within the same host and port, so a login (password included) is never replayed elsewhere.
- **Secrets.** Credentials: AES-256-GCM with the key ID authenticated, write-only in the API. Audit entries pass through `Redact` (field names such as password, token, secret, key, hash, webhook, bearer, signature, dsn, and secrets inside values: URL credentials, `Bearer` values, `sig=`/`token=` query parameters). Webhook errors are scrubbed before they are stored.

Known limits and open decisions are listed in the M7-05 report and in `OPEN_QUESTIONS.md`: no trusted-proxy option (the client address is the TCP peer, so behind a proxy or Docker's port mapping all users share one address for the login limit and the audit log), no OIDC yet, rate-limit and lockout counters are per process (two `api` replicas each count), the account lock can be triggered by anyone who knows a user name.


### 11.2 Serving HTTPS (`internal/tlsserve`)

**Modes.** `VDCM_MON_TLS=off` (default) is plain HTTP, byte for byte the earlier behaviour. `auto` generates and keeps a certificate. `file` serves an operator-supplied pair and reloads it when the files change (a stat of both every `VDCM_MON_TLS_RELOAD_INTERVAL`, default 1 minute) or on `SIGHUP`; a pair that does not load is ignored and the old one keeps serving. Setting only the two file variables still means `file`, as it did before the mode existed. The certificate is looked up per handshake (`GetCertificate` over an atomic pointer), so a renewal needs no restart.

**Why a CA and a leaf, not one self-signed certificate (`auto`).** Browsers limit how long a server certificate may live (Apple: 397 days) and require every address in a SubjectAltName. A lone self-signed leaf would have to be trusted again every year and after every IP change, on every device. A small private CA (ECDSA P-256, 10 years, random name suffix, `basicConstraints CA:TRUE pathlen:0`, `keyCertSign`) is trusted once; the leaf (ECDSA P-256 with SHA-256, 365 days backdated one day, `CA:FALSE`, `digitalSignature`, EKU `serverAuth`, random 127-bit serial, SAN with DNS and IP entries, key id and authority key id) is replaced when its SAN set differs from the wanted set, when it is within 30 days of expiry, when the CA that signed it changed, or when the pair does not load. Cost: the CA key sits on the host (0600, directory 0700, never logged); whoever holds it can issue certificates any device trusting the CA would accept. The CA is not name-constrained, because constraining it to the addresses would turn every IP change into a new CA; the unconstrained CA is the trade-off for "trust once". A CA within 30 days of expiry, or one that does not load, is replaced and the log says clients must trust the new one.

**Names.** `localhost`, `127.0.0.1`, `::1`; `VDCM_MON_TLS_HOSTS` (validated: IP or DNS name, no port, scheme or path); and, outside a container, the host name and the IPv4 addresses of the machine (`VDCM_MON_TLS_DETECT`). A container cannot see the host's address, so the deploy script passes it. IPv6 is never auto-detected: temporary privacy addresses rotate and would renew the certificate daily.

**Protocol.** TLS 1.2 minimum (TLS 1.3 preferred by Go), TLS 1.2 limited to ECDHE with AES-GCM or ChaCha20 (ECDSA and RSA variants; no CBC, no static RSA key exchange), HTTP/2 and HTTP/1.1 by ALPN. WebSockets use the HTTP/1.1 upgrade (the server does not advertise extended CONNECT for HTTP/2, so browsers fall back to it) and run over `wss://`.

**One port.** The configured port stays; with TLS on, a `SniffListener` reads the first byte of each connection (0x16 is a TLS handshake) and hands TLS connections to `crypto/tls` and anything else to the plain side, where `Gate` answers `307` to the `https://` address (GET and HEAD; `400` for other methods; a Host header with anything but host characters is refused) and serves only `/healthz`, `/readyz` and, in `auto` mode, `/tls` and `/tls/ca.*`. Keeping 8080 rather than adding 8443 leaves the Compose port mapping, the firewall rule, the container health check (plain HTTP to `127.0.0.1:8080`), the deploy script's readiness wait and old bookmarks as they were. A silent connection is dropped after 10 s and cannot block others.

**Cookies, origins, headers.** `cookie_secure=auto` already makes the session cookie `Secure` when `r.TLS != nil`, which now holds on the direct listener; the `X-Forwarded-Proto` rule for a proxy is unchanged. CSRF and sign-in origin checks and the WebSocket origin check compare the `Origin` host with the request `Host` and ignore the scheme, so the https origin passes and another site is still refused (tested end to end over TLS in `cmd/vdcm-monitor/tls_integration_test.go`). `Strict-Transport-Security` is sent over TLS except with a generated certificate (`secure.Options.NoHSTS`): a browser that stored HSTS for an untrusted self-signed certificate cannot offer the click-through, so a missing, removed or replaced CA would lock the user out for a year. Never `preload`, never `includeSubDomains`. `VDCM_MON_TLS_HSTS=on|off` overrides. A browser that rejects the certificate closes the handshake with an alert; net/http's resulting "TLS handshake error" lines are logged at debug level.

**Trust pages.** `/tls`, `/tls/ca.crt` (PEM), `/tls/ca.cer` (DER) and `/tls/ca.mobileconfig` (iOS profile) are unauthenticated and on the plain side too, because a device that trusts nothing yet needs them; the fingerprint on the page and in the startup log (`ca_sha256`) is the out-of-band check. Per-OS steps are on the page and in docs/OPERATIONS.md §12.1. No self-signed arrangement can avoid the browser warning before the CA is trusted, and Firefox, Chrome on Linux and Android apps keep their own stores.

**Alternative.** TLS terminated by a reverse proxy: `VDCM_MON_TLS=off`, the proxy sends `X-Forwarded-Proto: https` and the WebSocket upgrade.
## 12. Deployment

### 12.1 Lab: Docker Compose

> **Design sketch, not the deployed file.** The real stack is `deploy/compose/compose.yaml` (read it, and `deploy/README.md`): it uses
> `postgres:17-alpine` with a generated password, VictoriaMetrics pinned to `v1.155.0` with its data in `/storage`, secrets from
> `./secrets`, no blob volume, and no `simulator`, `mailpit` or `grafana` services. The sketch below is the original design.

```yaml
services:
  monitor:
    image: vdcm-monitor:dev
    command: ["--roles=api,collector,engine,notifier"]
    environment:
      VDCM_MON_DATABASE_URL: postgres://monitor:monitor@postgres:5432/monitor
      VDCM_MON_TSDB_URL: http://victoriametrics:8428
      VDCM_MON_MASTER_KEY_FILE: /run/secrets/master_key
      VDCM_MON_BLOB_DIR: /var/lib/vdcm-monitor/blobs
    ports: ["8080:8080"]
    volumes: ["blobs:/var/lib/vdcm-monitor/blobs"]
    secrets: [master_key]
    depends_on: [postgres, victoriametrics]
  postgres:
    image: postgres:17
    volumes: ["pg:/var/lib/postgresql/data"]
  victoriametrics:
    image: victoriametrics/victoria-metrics:stable
    command: ["-retentionPeriod=90d"]
    volumes: ["vm:/victoria-metrics-data"]
  simulator:            # profile: sim
    image: vdcm-sim:dev
    command: ["--scenario=/scenarios/lab-chain-pair.yaml"]
  mailpit:              # profile: dev, catches notification email
    image: axllent/mailpit
  grafana:              # profile: grafana, optional drill-down
    image: grafana/grafana
```

`docker compose --profile sim up` gives a complete system with simulated vDCMs and no access to real devices.

### 12.2 Production: Kubernetes with Helm

> **Status 2026-11-15:** the chart below was designed and is not built (there is no `deploy/helm`). What exists is Kustomize in `deploy/kubernetes` (one monitor replica, `Recreate`, migrations run by the monitor at start-up, not by a pre-upgrade job), applied to a k3s test cluster (install, smoke test, upgrade, roll back, restore and TLS pass; real node loss, adding a device and an Ingress not run).

```mermaid
flowchart TB
  ing["Ingress (TLS)"] --> apiD["Deployment api ×2"]
  colD["Deployment collector ×2"]
  engD["Deployment engine ×2 (leader lease)"]
  ntfD["Deployment notifier ×1-2"]
  pgC[("PostgreSQL: CloudNativePG cluster or external")]
  vmS[("VictoriaMetrics ×2: StatefulSets")]
  s3[("S3-compatible bucket")]
  apiD & colD & engD & ntfD --> pgC
  colD --> vmS
  apiD --> vmS
  apiD --> s3
  colD -- "egress to vDCM network" --> vd["vDCMs"]
```

The chart provides: one image with role-specific deployments; a pre-upgrade migration job; pod disruption budgets and anti-affinity; liveness (`/healthz`) and readiness (`/readyz`) probes; `NetworkPolicy` that allows only collectors and `api` (for thumbnails and connection tests) to reach vDCM networks; secrets for the master key, database and SMTP; a `ServiceMonitor` for the monitor's own metrics; values for external PostgreSQL, external S3 and OIDC; optional Grafana with provisioned data source and dashboards.

Collectors need a network path to the vDCM management and metrics addresses. If those are on a separate VLAN, the collector pods use a secondary network attachment (Multus) or run with host networking on dedicated nodes.

Backups: PostgreSQL continuous archiving plus daily base backup; VictoriaMetrics snapshots daily (losing metric history is tolerable, losing inventory and incident history is not). Upgrades are rolling; schema migrations are backward compatible for one version so that old and new pods can overlap.

## 13. Observability of the monitor itself

- `/metrics` on every role: poll duration and errors per vDCM and loop, lease ownership, observation and outbox lag, engine cycle time, correlation counts (links by status), open alarms and incidents, notification queue depth and failures, WebSocket clients.
- Structured logs with `vdcm_id`, `loop`, `request_id`; no secrets, no payload bodies above debug level.
- A built-in "System health" page (`UI_DESIGN.md` §4.11) and a banner in the UI whenever collectors, engine or stores are degraded, or the disk under them is running low (§13.4).
- Dead-man heartbeat: the notifier calls a configurable URL every minute while the whole pipeline is healthy, so that an external service can alert when the calls stop. **Not implemented as of 2026-11-13** (no code sends it); until it is, monitor `/readyz` from outside.

### 13.4 Disk space

`internal/diskhealth`. The question is "how long until the disk under PostgreSQL and VictoriaMetrics is full, and who holds it", answered before it is too late, by the monitor itself.

**Measurement.** A container sees its own filesystem, not the volumes. The monitor is given the two data volumes read-only (`VDCM_MON_DISK_PATHS=postgres=/mnt/pgdata,victoriametrics=/mnt/vmdata`; Compose named volumes with `:ro`, in Kubernetes the PVCs mounted read-only) and runs `statfs` on them; `statfs` needs search permission on the parents only, so the 0700 PostgreSQL directory is fine. Volumes on one filesystem (same `f_fsid`) are one disk and counted once; free space is never added up, the alarm takes the worst disk. A volume without a path falls back to what VictoriaMetrics reports about its own disk (`vm_free_disk_space_bytes`, `vm_total_disk_space_bytes`, `vm_storage_is_read_only`); PostgreSQL has no equivalent and is reported as not monitored. Rejected: `COPY ... TO PROGRAM 'df'` (shell as the database user), the Docker socket (root on the host), node_exporter or kubelet stats as the core path (a dependency the stack does not otherwise have; fine as an operator's extra). What the stores hold comes from SQL (`pg_database_size` of every database + `pg_ls_waldir`, largest tables with partitions rolled up) and VictoriaMetrics' `/metrics`, `/flags` and `/api/v1/status/tsdb`. On the lab one filesystem of 87 GiB holds both stores (0.6 GB) and 64 GB of images, build cache and the OS: "other" is the biggest slice, which is why the alarm names the top consumers and judges the filesystem, not the sum of our files.

**Sampling.** The engine role samples every minute, keeps the latest sample in memory, a 24-hour ring, and writes `vdcm_monitor_disk_*` gauges through a writer of its own. The alarm engine reads only the memory, so a full or unreachable metrics store cannot silence it. A process without the loop (API only) measures on demand for a request. Growth and the estimate come from the history (VictoriaMetrics, ring as fallback) and are always labelled as an estimate.

**Alarms** go through `alarm.Monitor` like every other monitor alarm (scope `sys|`, category `system`) on a reserved, soft-removed vDCM row, because an alarm needs a vDCM and the 25 read paths that join it show the alarm while every vDCM list skips removed rows. The state machine (`Tracker`) has a soak (3 samples to warn, 2 to critical), hysteresis (3 percentage points and 10 % of the byte threshold above a level to end it, 5 samples) and keeps its state through a gap in the readings; `disk_unknown` covers the gap. When PostgreSQL cannot be written the alarm row cannot either: the state is still in the health summary and the banner (memory), and in the log at ERROR. The thresholds are early on purpose.

**Preventive cleanup** (`cleanup.go`) runs only while the confirmed state is critical, one stage per cycle, at least 30 minutes after a stage that changed something, from cheap plain deletes to the rewrite that needs room: `retention_now` (the approved retention periods now, partitions dropped), `path_versions` (superseded service paths beyond the newest 20 and 14 days), `logs` (finished deliveries, attempts, mask counters older than 30 days), `history` (cleared alarms and events, resolved incidents, closed intervals, timeline events older than 60 days; off by default) and `vacuum` (`VACUUM FULL` of tables up to 512 MiB that were emptied by a third, with room for a copy plus 1 GiB; off by default). What returns disk space: dropped partitions at once, `VACUUM FULL` (a copy first, an exclusive lock for a moment); plain `DELETE` only makes space reusable, which stops growth. Hard rules in the conditions, proved on real rows by the integration test: never an alarm that is not cleared, never an alarm or event of an unresolved incident, never an unresolved incident, never an open health interval, never current state, never the audit log. Bounded: 5000 rows per batch picked by `ctid`, lock timeout 3 s, statement timeout 60 s, 2-minute budget per stage, an advisory lock. A dry run is a count with the same condition (`retention_now` previews one rolled-back batch of each policy). Every action is a row in `disk_cleanup_action`, an audit entry and a timeline event. Not built, with the reasons: automatic VictoriaMetrics series deletion (marks only, space returns after merges that need free space), automatic retention change (`-retentionPeriod` is a flag; the monitor cannot restart containers), thumbnail cleanup (thumbnails live in memory only), rewrite of large tables.

## 14. Requirement coverage

The full traceability table (requirement → component → tasks) is in `TASKS.md` §14. Summary by component:

| Requirement area | Components |
|---|---|
| Many vDCMs, manual add, Excel import | API backend, auth, vDCM adapter (connection test), collectors (leases) |
| Automatic discovery, kept in sync | Discovery and inventory |
| Chained vDCMs, end-to-end path | Correlation engine, path builder |
| 1:1 and N:M | HA groups, correlation (twinning), redundancy loop |
| Configurable match keys, ambiguity | Correlation rules, review queue, overrides |
| Overview and service detail | API backend, WebSocket hub, web UI, metrics query service |
| Alarm and message history | Alarm engine, event and alarm store |
| All service metrics | Metric scrapers, VictoriaMetrics, metrics query service |
| Thumbnails | Thumbnail service |
| vDCM application and host health with history | Host metric scraper, threshold rules, metrics query service |
| Notifications with routing, filters, dedup, maintenance | Notification service, alarm engine (incidents) |
| Monitoring expertise | Alarm policy, soak and flap, roll-up, threshold rules, SLA roll-up, alarm-settings audit |
| Monitor HA, security, deployment | §10, §11, §12 |
