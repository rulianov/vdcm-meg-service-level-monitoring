# TEST_PLAN — Service Health Monitor

Test strategy, the vDCM simulator specification, the test-case catalogue referenced by the test tasks in `TASKS.md`, load-test targets and validation against real vDCM instances.

## 1. Strategy

| Level | Scope | Tools | Runs |
|---|---|---|---|
| Unit | One package, no I/O; table-driven; fake clock | Go `testing`, `testify`; Vitest + Testing Library | Every PR |
| Contract | Adapter against recorded vDCM payloads; monitor API against `openapi.yaml`; simulator against real fixtures | Golden files, schema validation | Every PR |
| Integration | Monitor in-process + PostgreSQL + VictoriaMetrics + simulator | `testcontainers-go`, `test/harness` | Every PR |
| Scenario | Multi-vDCM behaviour over simulated time (chains, pairs, pools, storms) | Simulator scenarios, fake clock | Every PR (short), nightly (long) |
| End-to-end | Browser against the Compose stack with the simulator | Playwright | Every PR (smoke), nightly (full) |
| Load and soak | Medium-scale topology | Simulator in load mode, `k6` for the API and WebSocket | Nightly / before release |
| Real-instance validation | The three lab vDCMs, read-only unless stated | Monitor + `vdcm-capture`, operator-assisted | Per milestone M2, M8 |

Principles:

1. **No test depends on a real vDCM in CI.** Real devices are used to capture fixtures and for scheduled validation runs.
2. **The simulator is validated against reality** (§4.6) so that passing tests mean something.
3. **Time is injected.** Soak, flap, lease and retention logic is tested by advancing a fake clock, never by sleeping.
4. **Golden files are reviewed artefacts.** A changed golden file must be explained in the PR.
5. **Lessons from the earlier attempts become regression tests:** no replay storms from alarm history (ALM-05), no mock or random data paths (SEC-11 scans for them), no silent contract drift between UI and API (contract tests), no polling loop blocked by one dead device (INT-06).

## 2. Harness

`test/harness` (task T0-02) provides:

- `StartStores(t)` — PostgreSQL and VictoriaMetrics containers, migrations applied.
- `StartMonitor(t, opts)` — the monitor in-process with selected roles, a fake clock and a captured log buffer.
- `StartSim(t, scenario)` — simulator instances from a scenario file or builder; returns a control client.
- `Advance(d)` — moves the fake clock for monitor and simulator together and waits until all loops are idle.
- `Golden(t, name, value)` — compare or update golden files.
- `API(t)` — typed client generated from the OpenAPI contract; `WS(t)` — WebSocket test client.
- `RequestLog(sim)` — every request the monitor made to a simulated vDCM (method, path), used by read-only assertions.

## 3. Fixtures from real vDCMs

Location: `testdata/fixtures/<api-version>/<instance>/`. A first, unsanitised capture of all three instances (2026-11-05) is in `reference/captures/<ip>/`; it is the source for the first fixture set.

| Instance | Role in the lab | Why it matters |
|---|---|---|
| `source-01` (192.0.2.103, vDCM 26.1.1-90) | Gateway/source, 39 output services | Emits the same 39 multicast groups as `source`, on a different data network; both are `StandAlone` |
| `source` (203.0.113.104, vDCM 26.1.1-90) | Gateway/source, 75 output services, vMFP services, Zixi, CA | Largest alarm variety: `Service Loss`, `Service loss at output`, `TS Out Loss`, `PID Error`, `PTS Discontinuity`, `Audio Input Loss`, `Connection with CA System lost`, `Licensing Warning` |
| `xcoder-03` (192.0.2.101, vDCM 26.1.2-93) | Transcoder with SRT and RIST outputs, ABR-to-TS input | Downstream of `source-01` (`233.31.1.11:50000`, `233.36.1.1:50000`, sender 203.0.113.109); SRT, RIST and processing metrics; `LinearTranscodeServices` list returns `500` |
| `xcoder-01` (203.0.113.103, vDCM 26.1.1-90) | Transcoder with packagers (DASH, CMAF), 16 output services, TS over HTTP, SRT | Packager metrics and alarms (`Packager Origin Server Not Connected`, `Packager Input Stream Config Mismatch`, `No PCR Present`); inputs on 233.30.1.x and 233.31.1.1 from `source` (sender 198.51.100.102); 4 ABR services and 5 packagers in REST |
| `xcoder-02` (192.0.2.100, vDCM 26.1.1-90) | Decoder (baseband/SDI output), no TS output services | `vdcm_bbo_*` decoder metrics; inputs on 233.30.1.x from `source-01` (sender 203.0.113.109); one decode service to SDI with no output service or output TS |

Capture procedure (task T0-01):

1. The operator runs the capture tool against each instance with a read-only account. Until `vdcm-capture` (M0-06) exists, `tools/capture-vdcm.sh` does the same with `curl`.
2. The tool performs only GET requests (plus the login POST), saves body, status and the `Link` and `X-Total-Count` headers per endpoint, and both metrics endpoints.
3. `--sanitize` rewrites public addresses, host names, serial numbers and removes tokens. A scan script fails the commit if a token, password or public address remains.
4. Findings that the documentation leaves open are written to `testdata/fixtures/FINDINGS.md` (list in `OPEN_QUESTIONS.md` §2).

Fixtures are refreshed whenever a new vDCM software version is to be supported; the contract tests then show exactly which mappings changed.

## 4. vDCM simulator

### 4.1 Goals

- Emulate, for any number of vDCM instances, the REST API surface the adapter uses, the service metrics endpoint (`:9123/`) and the host metrics endpoint (`:9103/metrics`), from **one scenario model** so that the three views always agree.
- Make streams flow between instances so that faults propagate along chains as they do in a real headend.
- Be scriptable: faults, failovers and configuration changes on a timeline or through a control API.
- Be fast: thousands of simulated services per process for load tests, and simulated time for scenario tests.
- Share the adapter's DTO types so that payload shapes cannot drift.

Non-goals: processing real video, emulating write endpoints other than the two the monitor may call, emulating the vDCM GUI.

### 4.2 Scenario model

A scenario is a YAML file (or a Go builder for generated topologies).

```yaml
name: lab-chain-pair
seed: 42
clock: { mode: real }            # or: simulated (driven by the harness)
defaults:
  apiVersion: "26.1.1-90"
  auth: { users: [{ login: guest, password: guest, group: "Rest guest" }], tokenTtl: 10m }
  alarmSettings: baseline        # which alarms are enabled

vdcms:
  - id: src-a
    appName: vDCM-Source-01
    mgmtIp: 127.0.1.1
    backup: { role: Main, peer: src-b, settingsSync: on }
    interfaces: [{ name: Data1, ip: 10.0.1.11 }, { name: Data2, ip: 10.0.2.11 }]
    sources:
      - id: s1
        type: SRT
        srt: { mode: Listener, receptionPort: 9000, interface: Data1 }
        channelId: ultra-cl
        feed: ext-ultra                         # an external feed defined below
        services: [{ sid: 1, name: "ULTRA Champions League", syncId: ultra-cl }]
    routings:
      - { from: s1/1, to: { ts: o1, sid: 1 } }
    outputs:
      - id: o1
        type: XGRESS
        ip: 233.31.1.11
        udp: 50000
        interface: Data2
        streaming: Auto
  - id: src-b
    like: src-a                                 # copy, then override
    appName: Source
    mgmtIp: 127.0.1.2
    backup: { role: Backup, peer: src-a }
    outputs: [{ id: o1, ip: 233.31.2.11 }]
  - id: xc
    appName: CX vDCM-xCoder-03
    mgmtIp: 127.0.1.3
    sources:
      - { id: in-a, type: XGRESS, ip: 233.31.1.11, udp: 50000, interface: Data1,
          tsBackup: { mode: NonRevertive, backups: [in-b] }, services: [{ sid: 1 }] }
      - { id: in-b, type: XGRESS, ip: 233.31.2.11, udp: 50000, interface: Data1, services: [{ sid: 1 }] }
    processing:
      - id: p1
        type: ABR
        userName: "ULTRA Champions League"
        input: in-a/1
        profiles:
          - { id: 1080p, codec: H.264, res: 1920x1080, rate: 6000k }
          - { id: 720p,  codec: H.264, res: 1280x720,  rate: 3500k }
        outputs:
          - { profile: 1080p, ts: { type: XGRESS, ip: 235.1.1.1, udp: 50000 } }
          - { profile: 720p,  ts: { type: SRT, mode: Listener, receptionPort: 34003 } }
    packagers:
      - { id: pk1, inputs: [p1/1080p, p1/720p], formats: [HLS, DASH_ISO] }

feeds:
  - { id: ext-ultra, bitrate: 11.6M, services: [{ sid: 1 }] }

timeline:
  - { at: 60s,  do: fault, target: src-a/s1, kind: input_loss }
  - { at: 180s, do: clear, target: src-a/s1 }
```

Stream propagation: the simulator resolves which output feeds which input by the same transport parameters a real network would use (multicast group and port, unicast address and port, SRT caller/listener pairs, Zixi stream names, HTTP URLs). An input's presence and bitrate follow its upstream output after a configurable delay (default 200 ms). Inputs without an upstream are fed by a named external `feed`.

### 4.3 Emulated interfaces

**REST** (TLS, self-signed, per instance):

| Area | Endpoints | Behaviour |
|---|---|---|
| Readiness and auth | `GET /State`; `POST`/`DELETE /api/authenticate` | Token with configurable lifetime; `401` when missing or expired; `404` when auth is disabled in the scenario; guest vs user group |
| Config | `GET /api/RestConfig`; `GET /api/v2/AppSettings/Node/Configuration` (+ `/Base`, `/Backup`, `/Thumbnail`, `/TimeSyncStatus`); `GET /api/v2/AppSettings/Xgress/Configuration` (+ `/Aliases`, `/IpStreamCreationMode`), `/Xgress/vlan` | From the scenario |
| Inventory | `GET /api/v2/Sources` (+ `/{id}`, `/Backup`, `/srtSource`), `/InputServices`, `/OutputTSs`, `/OutputTSRoutings`, `/api/v3/OutputServiceRoutings`, `/api/v3/ABRServices`, `/api/v3/ABREncodeServices`, `/api/v2/LinearTranscodeServices`, `/LinearEncodeServices`, `/DecodeServices`, `/DescramblingRoutings`, `/Packagers`; v2 routings and ABR when `ComponentHandling: Managed` | `ids_only` and `full` honoured; `403` on the wrong API version |
| Status | `GET /api/v2/Node/Status`, `/Xgress/Status`, `/vMFP/Status`, `/Proxies/Status`; per-resource `/Status` with `openAlarms` and `includeServices`; `/OutputServices/BulkAlternates`, `/ProcessingServices/BulkAlternates`; `/license/status` | Reflects simulated state |
| Alarms | `GET /api/v2/AlarmHistory` with `count`, `start`, `latest`, `sort`, `type=open`, `Link` and `X-Total-Count` headers, rotating buffer with numbers wrapping at 32767; `GET /api/v2/AlarmSettings/{Node|Xgress|vMFP}` | Format taken from real fixtures (`FINDINGS.md`) |
| Writes (only these) | `PATCH /api/v2/AlarmSettings/{...}`, `PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail` | Require a "Rest user" account; change simulator behaviour |
| Thumbnails | `GET /Thumbnails?...` | Generated JPEG showing instance, entity, time and a moving element; black or frozen picture on request; error when disabled or unsupported. With `runtime` the frame is current; without it the simulator returns a frame up to 30 s old, and at most 10 parallel `runtime` calls are accepted, as on a real device |
| Everything else | Any other path or method | `404`/`405`, and recorded as a **violation** that fails the test using the instance |

**Service metrics** (`:9123/`): the families of `API_SPEC.md` §8 with the label sets of the reference dump, including `vdcm_ts_status_gauge`, `vdcm_service_status_gauge`, `alarms_active_gauge` (value 0 lingering after clear), `alarm_history_total` with timestamps, bitrates, CC, PCR, dejitter, FEC, SRT, RIST, Zixi, RTMP, ABR-to-TS, processing counters, `vdcm_heartbeat`, `vn_product_info`, `vdcm_service_count_gauge`, licence counts. `channel_id` is `content_name` unless the scenario sets one. Optional noise families (`vdcm_performance_total`, `python_*`) are included to exercise the drop list.

**Host metrics** (`:9103/metrics`): node_exporter families used by the monitor (`node_cpu_seconds_total` for a configurable core count, load, memory, filesystems, network devices with counters and state, bonding, temperatures, time and time-zone offset, `node_timex_sync_status`, EDAC) plus `node_vn_processes_*`, `node_vn_chrony_offset_seconds`, `node_vn_folder_usage_bytes`.

### 4.4 Control API and fault primitives

Control API on a separate port: `GET /instances`, `POST /instances/{id}/faults`, `DELETE /instances/{id}/faults/{faultId}`, `POST /instances/{id}/config` (add or remove services, change settings), `POST /clock/advance`, `GET /instances/{id}/requests` (request log), `GET /violations`.

| Primitive | Target | Effect across REST, metrics and downstream |
|---|---|---|
| `input_loss` | Source | TS loss and service loss alarms, status gauges, bitrate 0; outputs fed by it lose service (`Service loss at output`, `TS Out Loss`); downstream inputs lose signal after the propagation delay; TS backup switches if configured |
| `service_loss` | Input service | Service-level loss only; other services in the TS unaffected |
| `etr290` | Source or input service | Raises a named alarm (`CC Error`, `PAT Error`, `PMT Error`, `PID Error`, `Sync Byte Error`, `Transport Error`, `PTS Error`, `CAT Error`, `Unreferenced PID Error`) with matching counters (`vdcm_cc_error_per_ts_sum_total`, errored seconds) |
| `link_degraded` | SRT, RIST or Zixi endpoint | Loss, retransmits, RTT and jitter rise; optional disconnects at an interval (for flap tests) |
| `output_loss` | Output TS | Output stops; downstream inputs lose signal |
| `processing_fault` | Processing service | `processingActive` false or service loss, throttle rise, black-frame insertions, `Audio Input Loss` |
| `packager_fault` | Packager | `publish` paused, drift, origin errors |
| `node_failure` | vDCM | App not ready or operational failure; in a pair or pool the peer activates after the configured delay |
| `unreachable` | vDCM | Scope: `rest`, `svc_metrics`, `host_metrics`, or `all`; modes: refuse, black-hole, slow (latency), `429`, `503` |
| `host_stress` | vDCM | CPU, memory, disk, temperature, NIC down, bond degraded, process restart, clock offset |
| `failover` / `switch_back` | TS backup, service backup, node | Manual switch of the active leg |
| `switch_backup_ts` | Source with a TS backup group | Sets `activeBackupTS` (0 = main, 1..7) in `Sources/Backup` and `Sources` and moves `Input_InBackup` with it; `Input_TSLoss` of the leg that was left follows the scenario |
| `switch_alternate` | Processing or output service | Sets `activeState` per entry of `ProcessingServices/BulkAlternates` or `OutputServices/BulkAlternates` (Active on one entry and its backups, Inactive on the others), moves `Output_InBackup` and the processing `serviceInBackup`; a virtual alternate (zero source service id) can be made Active |
| `standby_state` | Source (a backup TS or an HA backup node) | `receiveState` Active or Inactive and `receiveMode` On, Auto or Off on the source, `Input_TSLoss` and `Input_Svc_Loss` of the standby, so that an idle Auto standby and a lost standby look as on the lab (MUX 02, MEG Gridcast) |
| `flap` | Any switch above | A scripted sequence of switches at fixed offsets (for example main to backup at 10 s, back at 25 s, again at 40 s) to test the 30 s hold-down and one event per stable change |
| `hitless_leg_loss` | Source with `hitlessMerge` | One of the two merge legs stops: alarm 795 (and 1026, 1028 per port pair), the per-leg counters; the other leg keeps the bitrate |
| `dpi_state` | Output service with DPI | `Processing/DpiStatus` `source` Primary, Insertion or Alternate in a scripted sequence, with `error`, `nextSpliceInterval` and `adServers`; 404 for a service without DPI |
| `status_alarm` | vDCM | Open alarms on `Xgress/Status?openAlarms=FromLevel` (and vMFP, Node), including alarms the scenario has disabled northbound (`alarm_setting`): they are on the Status pages and absent from `AlarmHistory?type=open`; without the query parameter the Status answer carries no alarms (the default is `None`) |
| `config_change` | vDCM | Add, remove or modify entities |
| `alarm_setting` | vDCM | Disable or change severity of a named alarm; disabled alarms are not emitted anywhere |
| `history_wrap` | vDCM | Fast-forward alarm numbering past 32767 |
| `cert_change` | vDCM | New TLS certificate |

### 4.5 Scenario catalogue

| ID | Topology | Used for |
|---|---|---|
| S-SINGLE | One gateway vDCM, 5 SPTS pass-through services | MVP tests, alarms, binding |
| S-MPTS | One vDCM, one MPTS input with 10 services, 6 routed to two output TSs | Service granularity, shared-stream roll-up |
| S-ABR | One transcoder: 3 services, 5 profiles each, packager with HLS and DASH | Functions, profiles, processing alarms |
| S-CHAIN | Gateway → transcoder → packager on three vDCMs (multicast, then SRT) | Chaining, path, roll-up |
| S-PAIR | 1:1 gateway pair with Sync IDs feeding one transcoder with TS backup | Twinning, protected state, failover |
| S-POOL | 4 main encoders + 2 backups (N:1 roles), downstream multiplexer | Pool take-over, spare tracking |
| S-AMBIG | Two unrelated vDCMs emitting the same multicast group to one receiver | Ambiguity, review queue, pinning |
| S-KEYS | Mixed: Channel ID provisioned on some streams, placeholder on others, conflicting Channel IDs, SID remap, unicast via alias, Zixi by stream name, TS over HTTP | Rule priority and normalisation |
| S-LAB | Model of the three lab instances built from the real fixtures | Regression against reality |
| S-RED-N3 | One receiver with a TS backup group of 3 backups, mode Mixed, two senders, the last backup another programme | Mixed fallback, backup index 2 of 3, Floating swap |
| S-RED-ALT | Processing service with an alternate of another programme, a virtual alternate, and a backup under the alternate; an output service with a pass-through alternate (the lab Jackpot and Soccer shape) | `activeState` switches, `Input_InBackup`, `Output_InBackup`, shared backup in two groups |
| S-RED-HM | A hitless-merge source with two legs, one lost | Merge group, alarm 795, no "on backup" |
| S-RED-SPLICE | Three output services with DPI, one without, one with only LSS | Discovery, `DpiStatus` Primary and Insertion sequence, 404 handling |
| S-RED-NB | A vDCM with alarms disabled northbound that are still open | `statusAlarms` union, no extra calls |
| S-LOAD | Generated: 200 vDCMs, 10,000 services (§7.1) | Load and soak |

### 4.6 Conformance of the simulator

Task T1-02 compares simulator output with real fixtures: same JSON key paths and value types for every endpoint the adapter reads; same metric family names, types and label names. Differences fail the build. S-LAB replays the real instances' structure and must produce the same normalised inventory as the real fixtures (golden comparison of entity kinds, counts and keys).

### 4.7 Supporting mocks

Recording mock servers started by the harness: SMTP (Mailpit), Slack webhook, Teams webhook, Telegram Bot API, generic webhook, OIDC provider (containerised), S3 (MinIO, tests only). Each exposes received requests for assertions.

## 5. Test-case catalogue

Each case states the expected result. IDs are referenced from `TASKS.md`.

### 5.1 Adapter contract (T1-01)

Per fixture set and per adapter method: decode, normalise, compare with golden output. Mutations: optional blocks removed; unknown enum value; unknown extra field; `ComponentHandling: Managed`; list responses with ID-only embedded objects; empty collections; 10,000-entity payload (performance). Allow-list test: the set of method + path patterns the adapter can issue equals the list in `API_SPEC.md` §7.3.

### 5.2 Registration and discovery (T1-03)

| ID | Case | Expected |
|---|---|---|
| INT-01 | Register a reachable vDCM | Test reports login, both metrics endpoints, name, version, fingerprint; vDCM saved; discovery starts |
| INT-02 | Wrong password | Test reports `auth_failed`; after save, monitor alarm `vdcm_auth_failed`; no lockout loop (retry every 60 s) |
| INT-03 | Certificate differs from pin | `tls_error`; REST polling stopped; metrics still scraped |
| INT-04 | Discovery of S-ABR | Entity counts and edges match the scenario; services have functions `transcode`, `abr`, `hls`, `dash` |
| INT-05 | Add then remove a service | Appears after trigger within 30 s; soft-deleted after two discoveries; `config_change` events written |
| INT-06 | One of 50 vDCMs black-holed | Other 49 keep their intervals (max delay under 1 s); the dead one backs off to 60 s |

### 5.3 Alarm ingestion (T2-01)

| ID | Case | Expected |
|---|---|---|
| ALM-01 | Alarm raised and cleared, all sources healthy | One alarm row; events from history, open set and metric; device time converted to UTC with the device offset |
| ALM-02 | REST down, metrics up | Alarm opens from `alarms_active_gauge`; merged with the REST alarm when REST returns |
| ALM-03 | Metrics down, REST up | Alarm state correct from REST alone |
| ALM-04 | Monitor restart with open alarms | No duplicate raises, no false clears; state verified after one reconcile |
| ALM-05 | History page of 500 old messages returned on every poll | Zero alarms created from replay (regression for the earlier attempt's storm) |
| ALM-06 | Message numbers wrap past 32767 | Cursor continues; no gap reported |
| ALM-07 | Cursor rotated out of the buffer | `Gap` → resync from open set; no duplicates |
| ALM-08 | Alarm disappears without a clear event | Cleared after two open-set polls with `clearInferred` |
| ALM-09 | Binding of every alarm in the captured open sets and history pages | Bound by `sw_ref` to the right entity; metric-only samples bind through the fallback rules |
| ALM-10 | Alarm referring to an unknown TS | Triggers discovery; binds after it; until then attached to the vDCM and flagged |
| ALM-11 | Unmapped alarm name | Severity from vDCM severity; listed as unmapped |
| ALM-12 | 2,000 alarms raised within 5 s on one vDCM | All ingested within two poll cycles; request budget respected |
| ALM-13 | Input loss while `TS Loss` is northbound-disabled (as on the lab devices) | No vDCM alarm arrives; the status gauge raises one `ts_loss` monitor alarm; health follows |
| ALM-14 | Open-set timestamps | Raise time comes from history or first sight, never from the open set's `generationTime` |

### 5.4 Metrics (T3-01)

| ID | Case | Expected |
|---|---|---|
| MET-01 | Scrape → store → query round trip | Values equal within float tolerance; labels `vdcm_id`, `source` present |
| MET-02 | Drop list and CPU aggregation | Dropped families absent; per-mode CPU totals equal the sum of per-CPU series |
| MET-03 | Service metric resolution on S-CHAIN | Each metric group resolves to the right hop and entity |
| MET-04 | Derived rates | `srt.retransmit_rate` equals the hand-computed value |
| MET-05 | Metrics store down for 5 min | Alarms and health unaffected; buffer bounded; data resumes; charts show a gap, not a line |
| MET-06 | Counter reset (process restart) | Rate does not spike negative or huge |
| MET-07 | Catalogue check | Every family in `API_SPEC.md` §8.1 exists in a reference dump or is listed as "not in lab data" |
| MET-08 | Host health golden | Interfaces, bond, processes, temperatures match the reference dump |

### 5.5 Correlation (T4-01)

| ID | Case | Expected |
|---|---|---|
| COR-01 | Multicast chain | One link, `auto`, confidence ≥ 0.9 |
| COR-02 | SSM: same group, different source IPs | Two distinct streams, not merged |
| COR-03 | Unicast UDP to an interface alias | Link through the alias address |
| COR-04 | SRT upstream caller → downstream listener | Link on listener IP and port |
| COR-05 | SRT upstream listener ← downstream caller, stream ID set on the caller | Link; stream ID stored, not required |
| COR-06 | RIST and Zixi (by stream name) | Links created; Zixi-by-name has lower confidence |
| COR-07 | TS over HTTP and ABR re-ingest by URL | Links created after URL normalisation |
| COR-08 | Channel ID equal on both sides, protocol also matches | One link, confidence raised |
| COR-09 | Channel IDs present and different, protocol matches | Confidence lowered; reported for review |
| COR-10 | Placeholder Channel ID `content_name` everywhere | Ignored; no giant component |
| COR-11 | MPTS with 10 services linked to a downstream device | 10 services; each matched by SID |
| COR-12 | SID remapped downstream | Matched by service name |
| COR-13 | 1:1 pair with Sync IDs | One service, two legs at stage 1 |
| COR-14 | 1:1 pair without Sync ID or Channel ID | Twinned by shared input key and SID |
| COR-15 | Two candidates in one HA group for one input | Both links as legs |
| COR-16 | Two unrelated candidates (S-AMBIG) | `ambiguous`; provisional path; review item with suggestion |
| COR-17 | Pin, reject and reset a link | Path follows the decision; decision survives rediscovery |
| COR-18 | Pool take-over (S-POOL) | Backup's entities join existing services; identity and history kept |
| COR-19 | Downstream vDCM registered later | Existing service extended, same ID |
| COR-20 | Non-identifying key on 20 endpoints | Excluded from matching and listed in the admin page |

Property tests: shuffled discovery order gives identical services and paths; correlation is idempotent; removing and re-adding a vDCM restores the same service IDs.

### 5.6 Paths (T4-02)

| ID | Case | Expected |
|---|---|---|
| PATH-01 | S-CHAIN | Three stages in order; edges labelled with protocol and address |
| PATH-02 | S-PAIR, main active | Two hops at stage 1; main active; standby dimmed |
| PATH-03 | S-PAIR after failover | Active marker moves; `failover` event; service `PROTECTED` |
| PATH-04 | TS backup inside one vDCM | Input rows A and B with active marker |
| PATH-05 | S-ABR | Processing block lists profiles; packager block lists formats |
| PATH-06 | Unresolved upstream | Path ends in an origin; no stub. Ambiguous upstream shows the marker |
| PATH-07 | Historical path | `?at=` before a configuration change returns the old version |
| PATH-08 | No churn | Unchanged inputs produce no new path version over 100 engine cycles |

### 5.6a Backup services (docs/PROPOSAL_BACKUP_SERVICE.md)

| ID | Case | Expected |
|---|---|---|
| BKS-01 | Same-programme backup (both inputs in one service) | no relation, `relations: []`, shared and stored paths byte-identical to before |
| BKS-02 | Main FIESTA, backup input held by service Jackpot as receiver | one relation each way, with index, via, health, alarm count; both rows stay separate in list and groups |
| BKS-03 | One backup for two mains; two backups of one main; twin edges on HA devices | one relation per main; ordered by index; de-duplicated per pair |
| BKS-04 | Retired backup, retired main, removed backup input or edge | no relation, nothing dangling |
| BKS-05 | Shared path of a service with a relation but no merged group | the chain is drawn (cut to the ancestors of the backup input, forced shift), dashed on standby with health marks kept, live when active, at most 3 chains, the rest counted |
| BKS-06 | Standby: backup input lost | main WARNING (impact `redundancy`) as today |
| BKS-07 | Standby: another alarm in the backup chain | main unchanged; only the backup indicator (chip, banner, path marks) shows it; no alarm or notification is created for the main |
| BKS-08 | Active: alarm in the backup chain | impact `service` for the main, the main joins the same incident (same incident id, one escalation), health and state-interval cause include it |
| BKS-09 | Notification rules scoped to the main, to the backup, to both | one message per rule and channel; a late `bound` event sends only for newly matching rules, no resend |
| BKS-10 | Failover flap, backup becomes standby, edge removed, backup retired | hold-down of 30 s; rows undone without churn or repeated escalation |
| BKS-11 | Maintenance window or silence on one service only | existing rule: every affected service must be in scope, so a window on the backup alone does not mute an active-chain alarm |
| BKS-12 | UI: list chip (all cases, 375 px), detail banner, Backup service issues, path ribbon, fallback box, receive-only wording, link count | as UI_DESIGN §4.2 and §4.3 |

### 5.6b Redundancy rebuild (docs/REDUNDANCY_DESIGN.md, docs/REDUNDANCY_DELTAS.md)

Status: in progress. The corpus files exist; the goldens and most of the tests below belong to the work packages named in the last column (WP numbers of `docs/REDUNDANCY_REBUILD.md`). The vDCM simulator of §4 is not built (`cmd/vdcm-sim` is a placeholder, M1-04, M1-05, M4-07), so the **SIM** cases are specified here and cannot run until it exists; the primitives and scenarios are in §4.4 and §4.5.

**Corpus (`internal/correlation/testdata/corpus`, replayed by `TestCorpusGoldens`, `TestCorpusIsOrderIndependent`, `TestCorpusIsSanitised`).** The legacy goldens show the old membership; the new goldens are reviewed for the splits named below.

| ID | Case | Expected in the groups model | WP |
|---|---|---|---|
| RED-C01 | `svc_alternate_backup`: a processing service with a backup input service of another programme (lab Jackpot) | the owner's service has only its carry chain; the other programme is its own service; the relation is derived (`svc_backup`) and no `Unresolved` stub | 3a, 3b |
| RED-C02 | `out_alternate`: an output service fed by a pass-through backup (lab Soccer) | the pass-through input keeps its own service (with its own output); the output service's group references it; relation `out_alternate` | 3a, 3b |
| RED-C03 | `shared_backup`: source 233.30.1.4 is FIESTA's TS backup and the input of Jackpot, backup service of The Gold Plaza | FIESTA and The Gold Plaza are not joined; the entity is a leg of two groups with its own role in each; one relation per group | 3b, 4 |
| RED-C04 | `same_programme_alternate`: an alternate of the same programme | the alternate's upstream joins the owner's service in parallel; no relation | 3b |
| RED-C05 | `ts_backup_n3`: 3 backups, Mixed, the last one another programme | one group of 4 legs; backups 1 and 2 join the service, backup 3 stays a separate service (fallback with a derived relation) | 3b, 5 |
| RED-C06 | `loopthrough_mpts`: a transparent loop-through of an MPTS with 3 programmes, a TS backup of the loop-through source, a downstream SPTS tap of one programme and a tap that matches nothing | with `SplitLoopThrough`: 3 services (one per programme), the backup TS is a leg of each; tap-a is a member of Beta's service only (for Alpha and Gamma it is a receive-only receiver, through its unrouted input services); tap-b stays in a service of its own, unlinked, with the warning "no service of the stream could be matched" | 13, 3b |
| RED-C07 | `switched_alternate_virtual`: an alternate of another programme (the virtual leg and the switched state are not in the corpus: they are in RED-R14 and RED-A04) | the alternate does not union the two programmes | 3a, 3b |
| RED-C08 | `gold_plaza_lab`: The Gold Plaza with all three layers | three services: The Gold Plaza (SRT main, its TS backup Nova as a leg or relation), Jackpot and Soccer recreated or kept; stage 1 holds only the TSFILE source, never GAME.trp or SPRT.trp | 3a, 3b, 8 |
| RED-C09 | `whole_lab` re-exported from the lab (the file in the repository predates the alternate and backup edges of xCoder 01) | the diff shows the Gold Plaza cluster splitting into three and nothing else moving | 3b |

**Adding goldens for new corpus files.** `TestCorpusGoldens` (legacy model, `<name>.golden.txt`) and `TestCorpusGoldensGroups` (groups model, `<name>.groups.golden.txt`) both fail for a corpus file that has no golden ("run with -update to create it"); `TestCorpusIsOrderIndependent`, `TestCorpusIsOrderIndependentGroups` and `TestCorpusIsSanitised` need none. The owner of the goldens (WP3b) runs `go test ./internal/correlation -run 'TestCorpusGoldens|TestCorpusGoldensGroups' -update`, reviews each new golden against the table above (the legacy golden shows today's merged services, the groups golden the split) and keeps them. The eight new files have both goldens at the time of writing. `whole_lab` is re-exported with `corrfixture` from a read-only export of the lab (command in the header of `test/corpusgen/redundancy_corpus.py`); the file in the repository predates the alternate and backup edges of the Gold Plaza cluster.

**State rules (`redgroup.Evaluate`, `LegHealthOf`, `LegImpact`; pure unit tests, WP5).**

| ID | Case | Expected |
|---|---|---|
| RED-R01 | Main carries, one healthy standby | `ok`, no alarm |
| RED-R02 | Main carries, standby lost (`Input_TSLoss` on the standby) | `redundancy_lost`, WARNING, leg impact `redundancy`, main's health unchanged |
| RED-R03 | On backup, per mode: Floating, NonRevertive, Mixed regular leg, mode not reported | OK with the exact INFO note, never protected; NonRevertive note mentions the manual "Revert to Main" |
| RED-R04 | On backup, Revertive; Mixed on its fallback | WARNING, protected |
| RED-R05 | Main lost, standby carries healthy | `on_backup` as R03/R04; the lost main is a `redundancy_lost` while no standby is left |
| RED-R06 | Both lost, northbound alarms disabled | `both_lost`, service ALARM (`redundancy_exhausted`), from the gauges alone |
| RED-R07 | Auto activation, standby `receiveState` Inactive (lab MUX 02, MEG Gridcast) | leg `ok` idle, no `redundancy_lost`; Revertive or Mixed with Auto: not idle |
| RED-R08 | Standby's device unreachable | standby leg UNKNOWN, `redundancy_lost`; the active leg's device unreachable is ALARM |
| RED-R09 | Backup index 2 of 3 carries | `on_backup`, "backup #2" in the note; chain of 4 legs evaluated as one chain |
| RED-R10 | Stale REST (older than 30 s) against a fresh gauge | the gauge decides in backup or not; the leg is "unknown" when REST cannot name it; a conflict over 5 minutes raises INFO `redundancy_state_unknown` |
| RED-R11 | Flap: three switches inside 30 s | one stable change, one `failover` or `switch_back` event, no alarm churn |
| RED-R12 | Backup chain issue while on standby (owner rule "backup chain health", 2026-11-11; it replaces "indicator only") | the group is WARNING (`backupIssue` `lost` or `degraded`); the main service's own alarms and health are untouched; see RED-R18 to RED-R25 |
| RED-R13 | One backup in two groups | an alarm per group (`red\|lost\|<groupId>\|<leg>`), each with its own impact |
| RED-R14 | Alternate not on air; alternate on air; virtual alternate | `n/a` with impact `none`; `switched` OK with a note, never protected; virtual never lost |
| RED-R15 | Merge group, one leg not received (alarm 795, 1026 or 1028); both legs lost | `redundancy_lost` with the reason "at least one stream not received (alarm 795)"; `both_lost`; never "on backup"; an alarm on a merged leg has impact `service` |
| RED-R16 | Inactive HA node as a leg owner | `n/a`, never lost |
| RED-R17 | The monitor never writes a backup setting | no code path calls a writer for mode, activation, delays, alternates or backups (a test over the adapter's write surface) |
| RED-R18 | Backup chain health, standby leg: chain OK, WARNING, ALARM, UNKNOWN, no chain, x Floating, Revertive, NonRevertive, Mixed, mode not reported (`TestFeedStandby`) | OK: nothing changes. WARNING: leg `degraded` (counts as not lost), group WARNING, `backupIssue` `degraded`, state kind unchanged. ALARM: leg `lost`, reason `feed chain: <node> <alarm>`, `redundancy_lost`, `backupIssue` `lost`. UNKNOWN: leg unchanged, reason says unknown, no issue. The group is never ALARM from a standby alone |
| RED-R19 | Backup chain health, own input and chain together: own loss + chain WARNING; own input unknown + chain ALARM or WARNING; idle standby (activation Auto) + chain WARNING or ALARM | own loss stays `lost` with the feed reasons added; unknown + ALARM is `lost`, unknown + WARNING is `degraded`; an idle standby is still judged by its chain (`idle` stays for degraded, goes for lost) |
| RED-R20 | Backup chain health, carrying leg (`TestFeedCarryingLeg`): the backup carries, its chain WARNING or ALARM | the leg is `degraded` when its own gauge says the signal is there (a note "The carrying leg #n is degraded: ..." and nothing else); with no gauge a chain ALARM is `lost` and the existing `carrying_lost` or `both_lost` rules apply unchanged. A carrying leg never turns `lost` on the word of another device's chain while its gauge is good |
| RED-R21 | Three backups, one standby lost or degraded by its chain, redundancy remains (`TestFeedThreeBackups`); main lost + standby degraded; main lost + standby lost by chain | state `ok`, health WARNING, `backupIssue` `lost` (wins over `degraded`) or `degraded`, note "Backup #n lost\|degraded: ..."; with the main lost: `carrying_lost` (no issue on top) or `both_lost` ALARM |
| RED-R22 | Merge group, a leg whose chain is WARNING or ALARM (`TestFeedMergeGroups`) | keeps the merge rules: WARNING is `degraded` (not lost) with a note; ALARM is `degraded` when the leg's gauge is good, `lost` otherwise (`redundancy_lost`, both legs: `both_lost`); `backupIssue` is never set for a merge group; never "on backup" |
| RED-R23 | Service alternate: the backup service (Jackpot) chain ALARM; a non-program alternate's chain | `redundancy_lost`, `backupIssue` `lost`; the alternate chain not on air is `n/a`, its feed shown, no issue |
| RED-R24 | Property: any combination of chain health and own facts on both legs of a 2-leg group (`TestFeedNeverAlarmsOnItsOwn`) | health ALARM only with `both_lost`; `backupIssue` implies WARNING and never together with `carrying_lost` or `both_lost` |
| RED-R25 | JSON contract (`TestFeedJSONContract`) | a leg with a feed serialises `feed: {nodes: [{kind, entityId, vdcmId, vdcmName, label, sub, health}], health, reasons}` exactly as `web/src/api/path.ts` `LegFeed`; `backupIssue` omitted when empty; no `service` field |

**Adapter, store, path, UI.**

| ID | Case | Expected | WP |
|---|---|---|---|
| RED-A01 | Groups from the lab's raw JSON: TS group (Floating, Always, delays 0 and 10), `serviceBackup`, `out_alternate` (empty policy in the 2026-11 lab capture, the output service's `serviceBackup` once `OutputServices` is read) | the golden of A.1 rule 9 with the Parent values of DELTAS 2.3 | 1 |
| RED-A02 | A zero-UUID `sourceServiceId` | a virtual leg, no `unresolved` increment | 1 |
| RED-A03 | `redundancy_leg` round trip with a virtual leg, `SetProgramme` after `ReplaceDevice` of unchanged content | NULL entity only for role `virtual`; the programme survives | 2 |
| RED-A04 | Path v3 goldens: alternate with backups, virtual alternate, merged leg with a backup, Mixed with 3 backups, a switched program | `TopologyHash` ignores `Node.Splice`, health and state; v1 and v2 goldens unchanged | 4 |
| RED-A05 | Fast loop, groups model | the active leg moves within one fast period, no new path version when only state changed | 2, 4 |
| RED-A06 | Same service, same inputs, 100 engine cycles | no new path version (PATH-08) | 4 |
| RED-A07 | `LegRole` chips: "Backup service: X" for backup and merged, "Alternate programme: X" for alternate; `BackupNotes` only for backup and merged | as UI_DESIGN | 3b, 7 |
| RED-A08 | Feed chain cut (`TestFeedChainIsTheProgrammeInSignalOrder`, `TestFeedChainSkipsWhatDoesNotCarry`): the backup service's path (Encoder, Source gateway) and the output that feeds the leg | nodes in signal order (stage, input, blocks, output), ending at the sender output; the other outputs of the device, the receive-only end and the standby input or standby device of a pair are not in it |
| RED-A09 | Feed health and reasons (`TestFeedChainHealthAndReasons`): alarm on the output, warning on the input, two alarms on a node, an unreachable device, alarm and unreachable together, an alarm on another output | worst health ALARM > WARNING > UNKNOWN > OK; one reason line per unhealthy node: `<node> on <device> alarm <name> (<severity>)`, `... unknown: the device does not answer`, `... state WARNING`; an alarm of another branch does not count |
| RED-A10 | Hold-down of the feed (`TestFeedHoldDown`; integration `TestFeedOfAnExternalLegInTheServedPath`) | a worse chain at once, a better one only after 30 s without a worse sample; a flap restarts the hold; legs are independent |
| RED-A11 | Served path on a scratch database (FIESTA with the Jackpot backup, `internal/path/feed_integration_test.go`): chain OK; TS Loss on the backup's output; a minor alarm; the Source device down; the backup carries; no or an ambiguous link | OK: the leg shows `feed` OK. ALARM: leg `lost`, reason `feed chain: ... alarm TS Loss (critical)`, `redundancy_lost`, `backupIssue` `lost`, health WARNING, FIESTA's own inputs not alarmed. WARNING: `degraded` with the note. Device down: leg unchanged, feed UNKNOWN with the reason. Carrying leg with a good gauge: `degraded`, no `carrying_lost`. No resolved sender: no `feed`, judged as before. After the alarm clears the issue stays 30 s |
| RED-A12 | Alarms from the engine (`internal/redundancy/feed_integration_test.go`, `groups_feed_test.go`) | a chain WARNING raises `redundancy_degraded` (key `red\|degraded\|<groupId>\|<leg>`, WARNING, category redundancy) after two evaluations, the subject says "Backup degraded", names the leg, the programme and the failing block; a chain ALARM raises `redundancy_lost` with the feed reasons ("Backup lost"); both clear by themselves after the chain is OK (30 s hold-down); a carrying degraded leg, a merge leg, a chain UNKNOWN and a group that is `carrying_lost` or `both_lost` raise no degraded alarm |
| RED-A13 | Notification text (`internal/notify/backup_text_test.go`) | the title and the alarm line say "Backup lost" or "Backup degraded", the Where line has the subject (leg, programme, failing block); rules still match the alarm's own name; other alarms are worded as before |
| RED-U01 | UI: group boxes, `MAIN · ACTIVE`, `BACKUP · STANDBY`, switched pill, `n/a` legs, virtual alternate, Mixed fallback marker, NonRevertive note, idle standby tag, splice pills; a missing `state` renders neutral, never OK | fixtures: the lab MUX 02, MEG Gridcast, a switched alternate, a splice in insertion | 7 |

**Alarms, northbound recovery, splice, cutover.**

| ID | Case | Expected | WP |
|---|---|---|---|
| RED-N01 | `statusAlarms` on, capture of 203.0.113.103 | the union has the 9 alarms that `AlarmHistory?type=open` lacks (`TS Loss`, 8 "Destination IP Not Reachable Through ICMP"); a second identical reconcile writes nothing | 11 |
| RED-N02 | A failed Status read; two clean reads without an alarm | `NoInfer` keeps the alarms across the failed read; two clean reads clear it as inferred | 11 |
| RED-N03 | `statusAlarms` off | no request carries `?openAlarms`; the three Status calls are unchanged | 11 |
| RED-N04 | `catalogueV2`: key by (app, id); id 994 | `Node` and `XGRESS` 994 classify differently; every v1 id unchanged (snapshot); the coverage test over the AlarmSettings captures: all 180 Major or Critical pairs explicit | 10 |
| RED-N05 | Licence state table | Evaluation Period Expired critical, Authorization Expired major, Out Of Compliance warning escalating under 2 days, `authorized` none | 10 |
| RED-S01 | Splice discovery and poll (SIM S-RED-SPLICE) | rows for DPI or LSS channels, deleted when Disabled; Primary to Insertion writes one `splice_state` event; 404, 409 or 410 leaves the service alone for an hour; the timeline and SLA queries ignore the new event kind | 12 |
| RED-S02 | A backup transition while a splice is in insertion | finding detail `duringSplice: true` and the INFO note; health unchanged; an insertion never counts as `running_on_backup` | 12, 5 |
| RED-X01 | `legacy` (default) on the lab corpus | no new alarm, no new path version, no new service; the wiring test asserts it | 9 |
| RED-X02 | `shadow` | `redundancy_shadow` records the diff; nothing shown; an error in the new model serves the old path and retires nothing | 9 |
| RED-X03 | `corrplan` dry run on the lab | creates, retires and forwards listed; non-zero exit if a service is retired without a forward or created without a reason; The Gold Plaza splits into three | 9 |
| RED-X04 | Rollback to `legacy` | old paths still readable, `entity_edge` untouched, the setting reaches every process within 5 s | 9 |

**Where the cutover cases RED-X01 to RED-X04 run (WP9, `go test -tags integration`, each on a scratch database it creates and drops).** RED-X01: `TestDefaultsChangeNothing` (`cmd/vdcm-monitor/wiring_integration_test.go`) loads the whole-lab corpus with `test/corpusdb`, runs one round of the engines built without and then through the wiring, and compares a digest of every table the rebuild could touch; `TestWiringAnswersLegacyByDefault` (no database) asserts that every wired reader answers legacy or false. RED-X02 and RED-X04: `TestSettingsRoutesAndSwitches` (GET engineer, PUT admin, the cache dropped at once, the state loop off in legacy and on in shadow, the three switches, rollback) plus the shadow and fallback tests of the packages (`correlation`, `path`, `redundancy`). RED-X03: `cmd/corrplan` (`TestCorrplanCorpora` goldens for every corpus, `TestCorrplanWholeLabExpectedResult`, `TestCorrplanNeverWrites`, `TestCorrplanExitCode`, `TestCorrplanGroupStatesFromLiveFlags`). `internal/store` and `internal/redstore` have an integration test that rolls the whole schema back (`TestMigrateUpDown*`): it fails on a database that holds the rows other packages leave behind (`alarm_event_source_check`), so run each of those two on a fresh database of its own and everything else on a second one (`make test-integration-all`).

**SIM (needs the simulator, §4.4).** `switch_backup_ts` moves `activeBackupTS` and `Input_InBackup` and the monitor shows the new leg within one fast period; `switch_alternate` per entry; `standby_state` (idle Auto standby, lost standby); `flap` (hold-down); three backups (S-RED-N3) and a Floating swap; `hitless_leg_loss` (alarm 795, `redundancy_lost`, both lost); `dpi_state` Primary, Insertion, Primary; `status_alarm` with alarms disabled northbound, visible only with `statusAlarms`; the request log shows 4 extra calls per 30 s and no extra Status call (DEVICE_LOAD §2a). The simulator's conformance test (§4.6) compares these payloads with the captures (`Sources/Backup`, both `BulkAlternates`, `Xgress/Status?openAlarms=FromLevel`, `DpiStatus`).

### 5.7 Alarm intelligence (T5-01)

| ID | Case | Expected |
|---|---|---|
| INC-01 | S-CHAIN, `input_loss` at stage 1 | One incident; root at stage 1; downstream alarms consequential |
| INC-02 | Root clears, downstream alarm persists | Leftover promoted to its own incident after the clear soak |
| INC-03 | S-MPTS source loss | One incident, 10 affected services |
| INC-04 | S-PAIR main input loss, backup healthy | Service `WARNING` + `PROTECTED`; incident severity capped for that service |
| INC-05 | S-PAIR both legs lost | `ALARM`, critical |
| INC-06 | Standby leg fails while main is fine | `redundancy_lost` warning; service `WARNING` |
| INC-07 | Quality alarm (PTS error) upstream, loss downstream | Not rolled up together |
| INC-08 | Flapping SRT link (every 40 s) | `flapping` after 5 transitions; one notification event; exits after 5 quiet minutes |
| INC-09 | Blip shorter than raise soak | No open alarm; recorded in history |
| INC-10 | vDCM unreachable | Services on it `UNKNOWN` unless another hop proves output healthy; one incident |
| INC-11 | 50 vDCMs unreachable at once | One incident on monitor connectivity |
| INC-12 | Flood: source loss affecting 300 services over 3 stages | One incident; engine cycle under 1 s; one notification event |
| INC-13 | Acknowledge, then escalation | Acknowledgement marked stale; notifications resume |
| INC-14 | Maintenance window on a vDCM | Services `MAINTENANCE`; alarms recorded; no notifications; SLA excluded |
| INC-15 | Service outside the window affected by the work | Alarms normally |
| INC-16 | Threshold rules | Each default rule raises and clears with simulator data |
| INC-17 | Rules with metrics store down | Still evaluated |
| INC-18 | SLA arithmetic | Known month of outages gives exact availability, MTTR and counts |

### 5.8 Notifications, import, audit, thumbnails (T6-01)

| ID | Case | Expected |
|---|---|---|
| NTF-01 | Rule by minimum severity | Only matching incidents notify |
| NTF-02 | Grouping window | Events within 30 s are one message |
| NTF-03 | Repeat until acknowledged | Repeats stop after acknowledge |
| NTF-04 | Resolve notification | Sent when enabled |
| NTF-05 | Channel failure | Retried with back-off; other channels unaffected; dead-letter after 1 h |
| NTF-06 | Restart with queued deliveries | No loss, no duplicate |
| NTF-07 | Each channel payload | Matches golden shape at the mock server |
| NTF-08 | Schedule and tag filters | Honoured across a daylight-saving change |
| NTF-09 | Silence | Matching alarms do not notify; health unchanged |
| NTF-10 | Webhook signature | HMAC verifies |
| IMP-01 | Valid file of 40 rows | All imported; HA groups created |
| IMP-02 | Invalid IPs, duplicates, missing columns | Row-level errors; nothing imported until fixed or excluded |
| IMP-03 | Oversized file, formulas, extra sheets | Rejected or ignored safely |
| IMP-04 | Mixed reachability | Per-row results; retry works |
| IMP-05 | Passwords | Never returned; job expires after 24 h |
| IMP-06 | 200 rows | Tests complete in under 60 s |
| AUD-01 | Required alarm disabled, or not enabled for northbound, on a device | Drift detected for both flags; monitor alarm raised |
| AUD-02 | Remediation with privileged credential | Setting changed; before and after audited; alarm now emitted |
| AUD-03 | Remediation without privileged credential or as non-admin | Refused |
| AUD-04 | Write allow-list | Only the two documented `PATCH` paths are ever requested |
| AUD-05 | Thumbnails disabled | Reported; enabling works |
| AUD-06 | Device rejects the change | Reported per item; no partial audit record |
| THB-01 | URL builder cases | Correct query for each source and output type; `runtime=true` present on every request |
| THB-02 | Cache and concurrency | At most 4 concurrent fetches per vDCM; 5 s cache |
| THB-03 | Unsupported or disabled | Typed reason, no broken image |
| THB-04 | Evidence on incident | Frames stored and linked |
| THB-05 | Entity-ID-only input | Free URLs are rejected |

### 5.9 Resilience and security (T7-01)

| ID | Case | Expected |
|---|---|---|
| HA-01 | Kill one of two `api` replicas | Clients reconnect and resume; no missed event |
| HA-02 | Kill one of three collectors | Shard re-assigned within 20 s; no lost or duplicate alarm |
| HA-03 | Kill the engine leader in a storm | Standby takes over within 15 s; same final state as a single-engine run |
| HA-04 | Stalled former leader resumes | Its writes are rejected by the fencing token |
| HA-05 | PostgreSQL fail-over | Services reconnect; no corrupted state; stale banner shown meanwhile |
| HA-06 | Metrics store outage | As MET-05 |
| HA-07 | Notifier outage | Deliveries sent after restart |
| HA-08 | Full restart | No false clear or raise notifications |
| SEC-01 | RBAC matrix | Every operation × role returns the expected status |
| SEC-02 | Secrets in responses | No credential, token or webhook secret in any API response |
| SEC-03 | Secrets in logs | Log scan after the full suite is clean |
| SEC-04 | Encryption at rest | Database dump contains no plain-text secret; tampered ciphertext is rejected |
| SEC-05 | Session security | Cookie flags, CSRF enforcement, session expiry, login throttling |
| SEC-06 | Request forgery guards | Connection test and thumbnails cannot reach arbitrary URLs or internal metadata addresses |
| SEC-07 | Read-only guarantee | Across the whole suite, simulator violation log is empty except for audited remediation |
| SEC-08 | TLS pin change | Polling stops; alarm raised; engineer can accept the new fingerprint |
| SEC-09 | Audit log | Every mutating request has a row with actor and before/after |
| SEC-10 | OIDC | Role mapping, group removal, break-glass admin |
| SEC-11 | No mock data in production code | Static scan for random or sample-data fallbacks outside test and simulator packages |
| SEC-12 | Dependency and image scan | No critical vulnerabilities; licences within policy |

#### 5.9.1 Security checks implemented (M7-05)

| Case | Test |
|---|---|
| SEC-01 RBAC matrix, every route | `cmd/vdcm-monitor/routes_test.go`: `TestEveryRouteHasAnExplicitMinimumRole` (source scan: no route without a guard or an explicit exemption), `TestRegisteredRoutesAreTheListedOnes`, `TestUnauthenticatedRequestsGet401OnEveryRoute`, `TestRoleGuardOnEveryRoute` (lowest role passes, every role below gets 403, unknown role gets 403) |
| SEC-05 CSRF on every mutating route, upload included | `TestEveryMutatingRouteEnforcesCSRFForSessions` (missing and wrong token, foreign Origin, cross-site `Sec-Fetch-Site`); `TestWebSocketHandshakeIsGuardedWhenMounted` |
| SEC-05 cookie flags, fixation, timeouts, logout, throttling | `internal/auth/security_test.go`: `TestSessionCookieFlags`, `TestSessionFixationIsNotPossible`, `TestSessionTimeouts`, `TestLogoutInvalidatesTheSessionOnTheServer`, `TestUnknownUserLocksLikeARealOne`, `TestLoginDoesNotLockOutANormalUser`, `TestLoginRefusesCrossOriginRequests`; older: `internal/auth/auth_test.go` |
| SEC-02/03 secrets in audit and logs | `TestTypedUserNamesThatAreNotAccountsStayOutOfTheAuditLog`, `TestRedactScrubsSecretsInsideValues`, `internal/registry/audit_leak_test.go`, `internal/notify` secret tests, token tests in `internal/auth/tokens_test.go` |
| SEC-06 request forgery | `internal/registry/ssrf_test.go`, `internal/notify` guard tests, `internal/adapter/vdcm/redirect_test.go`, `internal/scrape/redirect_test.go` |
| Headers, limits, rate limits | `internal/api/secure/secure_test.go`, `internal/webui/webui_test.go` (CSP, no inline script in the page), `TestResponsesCarrySecurityHeaders` |
| SQL injection | `cmd/vdcm-monitor/injection_integration_test.go` (tag `integration`, about 35 s): hostile text in every query parameter of every read route, no 5xx |
| `/metrics` exposure | `TestMetricsEndpointRefusesRemoteAnonymousCallers` |
| API tokens | `internal/auth/tokens_test.go`, `TestPGTokens` (integration) |

Run: `go test -race ./...`; with a scratch database `VDCM_TEST_DATABASE_URL=... go test -tags=integration -p 1 ./internal/auth ./cmd/vdcm-monitor`. Dependency scan: `govulncheck ./...` and `npm audit --omit=dev` (SEC-12) are run by hand until CI exists.

### 5.10 Deployment (T7-02)

| ID | Case | Expected |
|---|---|---|
| DEP-01 | `docker compose --profile sim up` on a clean runner | UI reachable; simulated services visible; smoke E2E passes |
| DEP-02 | Helm install on a local cluster | All pods ready; smoke E2E passes |
| DEP-03 | Rolling upgrade with a schema migration | API stays available; no data loss |
| DEP-04 | Backup and restore | Restored environment passes the smoke suite |
| DEP-05 | Network policy | Only collector and `api` pods can reach the simulated vDCM network |

## 6. End-to-end UI tests (Playwright)

| ID | Flow | Checks |
|---|---|---|
| E2E-01 | Login and navigation | Role-aware menu; deep link survives login |
| E2E-02 | Register a vDCM | Test connection, save, discovery progress, services listed |
| E2E-03 | Live overview | Fault injected → counters and list update within 2 s; clear → back to OK |
| E2E-04 | Stale feed | Socket cut → banner and greyed counters; restored → resumes without reload |
| E2E-05 | Follow a service path | Search by address; diagram shows three vDCMs; selecting a block filters tabs; text alternative matches |
| E2E-06 | Fix an ambiguous path | Review queue → accept HA suggestion → marker disappears |
| E2E-07 | Triage an alarm | From the red row to the root-cause hop in two clicks; consequential alarms folded |
| E2E-08 | Acknowledge | From overview, incident drawer and service page; state consistent everywhere; keyboard shortcut works |
| E2E-09 | Excel onboarding | Upload 40 rows with two errors → fix → test → import → discovery |
| E2E-10 | Thumbnails | Input and output frames refresh; disabled case explained |
| E2E-11 | Notification rule | Create, test, see delivery in the log and at the mock channel |
| E2E-12 | Alarm-settings remediation | Admin applies a profile with typed confirmation; viewer cannot see the action |

Also: visual regression snapshots of the overview, service detail (five golden paths) and device detail in dark and light themes; automated accessibility checks on every page; performance traces for the services table (10,000 rows) and the Metrics tab.

## 7. Load and soak tests

### 7.1 Topology (S-LOAD)

Target scale agreed on 2026-11-05: **200 vDCMs, 10,000 services**.

| Element | Quantity |
|---|---|
| Gateway vDCMs in 1:1 pairs | 40 (20 pairs), about 125 services per pair |
| Transcoder vDCMs | 120, about 60 services each with 4–6 ABR profiles, 10 % with TS backup |
| Packager vDCMs | 30 |
| Pool | 8 mains + 2 backups |
| Chains | 70 % two stages, 30 % three stages |
| Protocol mix between stages | 60 % multicast, 25 % SRT, 10 % RIST, 5 % Zixi |
| Background fault rate | 1 alarm transition per second across the fleet |

### 7.2 Targets

| Measure | Target |
|---|---|
| Alarm raised on a vDCM → visible in the overview (95th percentile) | ≤ 10 s (5 s poll + soak 0 for loss) |
| Status change via metrics → health change | ≤ 20 s |
| Engine cycle at steady state / in a storm (99th percentile) | ≤ 100 ms / ≤ 1 s |
| Full correlation run | ≤ 1 s |
| `GET /overview` (99th percentile, 50 concurrent users) | ≤ 100 ms |
| `GET /services` first page | ≤ 200 ms |
| `GET /services/{id}/path` | ≤ 100 ms |
| `POST /metrics/query`, 10 series over 24 h | ≤ 1 s |
| WebSocket clients | 200 concurrent, event fan-out ≤ 1 s |
| REST requests per vDCM | ≤ 1 per second on average, ≤ 5 per second peak |
| Collector resources | ≤ 2 vCPU and 2 GB per 100 vDCMs |
| Engine memory | ≤ 4 GB |
| Samples ingested | ≥ 60,000 per second sustained without buffer drops |
| Outbox lag (99th percentile) | ≤ 1 s |
| Full discovery of all vDCMs after a cold start | ≤ 5 min |

### 7.3 Profiles

1. **Steady state** (30 min): background fault rate only.
2. **Alarm storm:** loss of a contribution source feeding 300 services across three stages; then 20 such events in 5 minutes; then 2,000 alarms on one vDCM.
3. **Discovery storm:** all vDCMs rediscover at once (cold start); then 10 % of services reconfigured within 1 minute.
4. **Degraded devices:** 20 vDCMs slow (5 s latency), 10 returning `429`, 10 black-holed.
5. **Fail-over under load:** kill one collector and the engine leader during profile 2.
6. **UI load:** 200 WebSocket clients and 50 users browsing lists and charts (`k6`).

### 7.4 Soak

24 hours of profile 1 with profile 2 every hour. Pass criteria: memory growth under 10 % after warm-up, no lease flapping, no alarm stuck open or soaking, outbox lag within target, partitions rotated correctly when the clock is advanced across a month boundary at the end.

The database-side part of §7 (dataset generator, API and engine-loop measurements at the S-LOAD scale, current numbers, recommended indexes and settings) is in [`LOAD_TEST.md`](LOAD_TEST.md).

## 8. Validation against real vDCM instances

Performed with the lab instances from the brief. All runs are read-only except REAL-15, which needs explicit approval and a privileged account. The operator supplies credentials through the UI or environment; they are not stored in the repository.

| ID | Check | Method | Pass when |
|---|---|---|---|
| REAL-01 | Login and token handling | Run for 1 hour | No `401` storms; one login per token lifetime per vDCM |
| REAL-02 | Read-only behaviour | Collector request log | Only GET requests and the login POST |
| REAL-03 | Request rate | Self-metrics | Within §7.2 per vDCM; no `429` or `503` attributable to the monitor |
| REAL-04 | Inventory parity | Compare with vDCM GUI and `vdcm_service_count_gauge` | Output service counts equal (39, 75, 3 at capture time); spot-check 10 services per device |
| REAL-05 | Open alarm parity | Compare with `AlarmHistory?type=open` and the GUI | Same set, same severities |
| REAL-06 | Alarm timing | Trigger a harmless alarm if the operator can (for example stop a test source) | Raise and clear times within 10 s of the device's |
| REAL-07 | Alarm binding | Sample of real alarms | Each bound to the entity the GUI shows |
| REAL-08 | Metric parity | Compare charts with vDCM's embedded Grafana | Bitrates, SRT RTT and loss agree |
| REAL-09 | Chain detection | `source-01` → `xcoder-03` on `233.31.1.11:50000` and `233.36.1.1:50000` | Links found with status `auto`; the transcoder's `sourceIp` (203.0.113.109) selects `source-01`, not `source` |
| REAL-10 | Duplicate outputs without HA | `source-01` and `source` emit the same 39 groups on different data networks; both are `StandAlone` | No services are merged across the two; an HA suggestion is offered (shared output keys) but nothing is ambiguous, because the sender address decides |
| REAL-11 | Redundancy state | Compare active legs with the GUI | Equal |
| REAL-12 | Thumbnails | Input and output frames for 5 services | Displayed; or reported as disabled with the audit entry |
| REAL-13 | Host health | Compare with the node exporter view | CPU, memory, NIC and process tables agree |
| REAL-14 | Alarm-settings audit | Run the baseline profile | Result matches the device settings read by hand |
| REAL-15 | Remediation (approval required) | Enable one disabled alarm on one lab device, then revert | Change applied, audited, reverted |
| REAL-16 | Open questions | `OPEN_QUESTIONS.md` §2 | Each item answered with evidence in `FINDINGS.md` |

## 9. Entry and exit criteria per milestone

| Milestone | Exit criteria |
|---|---|
| M0 | CI green; fixtures committed; `FINDINGS.md` answers the adapter-critical questions |
| M1 | T1-01 to T1-03 pass |
| M2 (MVP) | T2-01, T2-02 pass; T2-03 run with no open blocker |
| M3 | T3-01 passes |
| M4 | T4-01, T4-02 pass |
| M5 | T5-01 passes |
| M6 | T6-01 passes |
| M7 | T7-01, T7-02 pass |
| M8 | T8-01 targets met; T8-02 passes; T8-03 recorded with no open blocker |
