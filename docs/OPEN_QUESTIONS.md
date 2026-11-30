# OPEN_QUESTIONS — assumptions and items to confirm

What was decided, what was assumed, and what still has to be checked. Items are numbered so that answers can refer to them. Each assumption states what changes if it is wrong.

## 1. Already confirmed (2026-11-05)

| # | Question | Answer | Where it is applied |
|---|---|---|---|
| C-1 | Target scale | Medium: about 200 vDCMs and 10,000 services | Sizing, single-node stores, load-test targets |
| C-2 | Reachability | Single network; every vDCM is directly reachable from the monitor | Collectors inside the backend, no edge agents, no message bus |
| C-3 | Implementation stack | Go backend, React UI | `TECH_DECISIONS.md` §4 |
| C-4 | Observe only, or act on vDCMs | The monitor must check that specific alarms are enabled so that they appear in the REST API, so write actions are needed | Alarm-settings audit and remediation (`ARCHITECTURE.md` §5.12) |
| C-5 | Thumbnails | Use the `runtime` URL query parameter | Thumbnail service, adapter, task M6-01 |
| C-7 | Which alarms must be northbound-enabled | Only the alarms required for the P1/P2/P3 list. `SRT connection loss` is not required: an input has other alarms, and on an output it does not matter | Seeded audit profile (`ARCHITECTURE.md` §5.12); SRT listener-without-clients rule shipped disabled |
| C-8 | "TS Sync Loss" in the P1 list | It is vDCM's TS Loss (alarm ID 55) | Alarm policy and audit profile |
| C-6 | What "alarms enabled to be included in the REST API response" means | The `enableNorthbound` flag in the vDCM alarm settings. An alarm must have `enable` and `enableNorthbound` set to reach the monitor | Audit profile checks both flags; remediation switches northbound on (`ARCHITECTURE.md` §5.12, task M6-08) |

## 2. Verified on the lab vDCMs, and what is still open

You ran `tools/capture-vdcm.sh` against all three lab instances on 2026-11-05 (output in `reference/captures/`). I did not log in myself; everything below is read from those files. The documents have been corrected where the real payloads differed from the API documentation.

### 2.1 Answered by the captures

| # | Item | Finding | Effect on the design |
|---|---|---|---|
| V-1 | Token format | The token already starts with `Bearer ` on all three devices. | Adapter sends it verbatim. |
| V-3 | Guest account rights | A "Rest guest" account read every endpoint the monitor needs, including alarm settings. Only `/api/v2/DecodeServices` returned `403`. | The read credential can be a guest account. |
| V-4 | `Link` header | `Link: <url>; rel="First",<url>; rel="Next",<url>; rel="Last"` plus `X-Total-Count`. Relation names are capitalised. | Cursor follows `Next`, matched case-insensitively. |
| V-5 | Raise and clear | A clear is a new message with `status: Closed`, `severity: Cleared` and the same `identification` as the raise (`status: Open`). | Raise and clear are paired by identity key. |
| V-6 | `generationTime` | `YYYY/MM/DD HH:mm:ss` in device local time; the lab devices report `node_time_zone_offset_seconds{time_zone="PST"} -28800`. In the open set every alarm carries the query time, not its raise time. | Converted with the metric offset; raise time never taken from the open set. |
| V-7 | Alarm to resource | `identification` maps onto `sw_ref`: `boardNr-portNr-tsRef-subID1-`. Example: PID Error `{boardNr 1, portNr 65532, tsRef 6}` is the source with `sw_ref` `1-65532-6--`. `typeID` equals `alarmID`. `portNr` is zero-based; the subject text is one-based. | Binding is exact; address and name matching is only a fallback. |
| V-8 | `openAlarms=FromLevel` | Returns an `alarms` array on the resource and on nested services when `includeServices` is set. | Used as an on-demand cross-check only. |
| V-9 | List payloads | List GETs return full objects; `ids_only` returns ID, URL, `sw_ref`, type and identity fields. | Discovery needs no per-item calls. |
| V-10 | `InputService.inputType` | `XGRESS` for services of XGRESS, SRT and file sources; `ABR2TS` for ABR-to-TS sources. | Mapping uses the source's type for the protocol. |
| V-11 | `processingServiceId` | The processing service ID, the same UUID as the routing's `processedService.sourceId` and the ID in `/LinearTranscodeServices/<id>`. For linear transcode, flow ID, `processing.id` and `videoSettings.serviceId` are identical. | Processing chain can be rebuilt from routings and `BulkAlternates` alone. |
| V-14 | `usertag` | The processing service's user name (for example "ULTRA Champions League#1"), which is also `processingService.name` in `BulkAlternates` and, for processing alarms, the `channel_id` label. | Join key for processing metrics and alarms. |
| V-15 | `content_name` | A metrics-side placeholder. REST returns `channelId: ""` for the same streams. | Placeholder list stays; REST empty string produces no key. |
| V-16 | Alarm names | The catalogue has 42 node, 151 Xgress and 120 vMFP alarms. The brief's names exist as: Sync Byte Error (2), CC Error (3), PAT Error (34), PMT Error (35), PID Error (9), Transport Error (929), PTS Error (933), CAT Error (934), Unreferenced Pid Error (32). There is no alarm named "TS Sync Loss"; it is TS Loss (55), confirmed in C-8. | Policy table uses these IDs (`ARCHITECTURE.md` §8.2). |
| V-17 | `generateAlarms` | `GroomedOnly` on the lab devices. | Unrouted inputs raise no alarms; they are not services anyway (A-2). |
| V-22 | Lab topology | All three devices are `StandAlone` with settings sync off. The two gateways emit the same 39 groups on different data networks (203.0.113.109 and 198.51.100.102). The transcoder's sources carry `sourceIp: 203.0.113.109`, so its upstream is 192.0.2.103. | Sender address is used to choose between candidates; the lab case is not ambiguous. |
| – | Buffer size and wrap | `X-Total-Count` is 30,000 on one device while `latestNumber` is 15,605, so numbers have wrapped. | Wrap handling is required, not theoretical. |
| – | Tolerant decoding | `RestConfig` contains a field (`AllowV2_ABR_XCode`) that the API documentation does not list. | Confirms the need to accept unknown fields. |
| – | Thumbnails | Enabled on both gateways, disabled on the transcoder. | The audit reports it; enabling is a remediation. |
| – | Audio and video alarms | vDCM has Video Input Freeze (924), Video Input Loss (558), Audio Input Loss (561), Embedded Audio Input Loss (110), Audio Level Clipped (94). There is no silence or black-frame alarm. | Category `av` in the policy. |

Packager device 203.0.113.103 (captured 2026-11-05):

| Item | Finding | Effect on the design |
|---|---|---|
| ABR services | 4 ABR services (`processingType: MultiRes`) with 2–3 video profiles each; every profile has its own `serviceId`, and `outputs[]` binds `videoProfileId` to an output service in its own SPTS. Matches the documentation. | ABR mapping confirmed. |
| Routings for ABR | `processedService.sourceId` is the profile's `serviceId`, but `sourceUrl` is only the collection URL (`/api/v3/ABRServices/`). | The owning ABR service is found by looking the profile `serviceId` up in the ABR list, not from the URL. |
| Packagers | 5 packagers; each `ats[]` entry points at an output SPTS through `outputTSId` (`outputTSName` may be empty); formats `DASH_ISO` and `CMAF` with `publish` `Enabled` or `Auto`; servers have `storageURL` and `publishingURL`. `sw_ref` is `1-0--<n>-`. | Packager chain confirmed: profile → output service → SPTS → packager → format → server. |
| Names across sources | Metric `group_id` is the packager `name`; metric `usertag` is the ABR service's `serviceSettings.userName`; `profile_id` in metrics is a resolution/frame-rate/bitrate string, not the REST `profileId`. | Join rules in `API_SPEC.md` §8.1. Profile metrics are matched on resolution, frame rate and bitrate. |
| Upstream | Its five XGRESS sources carry `sourceIp: 198.51.100.102`, the data address of gateway 203.0.113.104. | A second real chain: `source` → `xcoder-01` → packagers. |
| Deprecated endpoint | `/api/v2/AppSettings/Node/OriginServer` answers `410`; the replacement is `/api/v2/AppSettings/Node/LLOriginServer`. | Capture script and adapter use the new path. |
| Guest limits | `DecodeServices`, `DecodeOutputs` and `DecodeProcessing` answer `403` for a guest. | Decoder devices need a "Rest user" read account. |

Decoder device 192.0.2.100 (captured 2026-11-05; all 55 requests answered `200` with the account used):

| Item | Finding | Effect on the design |
|---|---|---|
| Decode service | One decode service: input service → decode processing (`processingType: Decode`; flow ID, `processing.id` and `serviceId` are the same UUID; `sw_ref` `2-65534-0-1-`) → one decode output (`interface: SDI1`, `outputType: SDI`, `sw_ref` `2-0-1--`). Matches the documentation. | Decode mapping confirmed. |
| No output service | A decode chain has no output service and no output TS: `OutputServiceRoutings` and `OutputTSs` are empty and `vdcm_service_count_gauge{type="output"}` is 0. | A decode output is a delivery point in its own right. Services are built from decode chains as well as from routings, otherwise a decoder would show zero services. |
| Status and redundancy | `/DecodeServices/{id}/Status` and `/Alternates` have the same shape as other processing services; the service also appears in `ProcessingServices/BulkAlternates` with `processingType: Decoding`. | No special handling. |
| Decoder metrics | `vdcm_bbo_*` series are keyed by `exported_instance` (0 here) and carry their own timestamps. Their `host_id` label is escaped differently from other families (`CS\\ vDCM-xCoder-02`). | Series are joined on the `vdcm_id` label the collector adds, never on `host_id`. The link from `exported_instance` to a decode service (assumed: the index in its `sw_ref`) needs a device with two decoders to confirm. |
| Upstream | Its four XGRESS sources carry `sourceIp: 203.0.113.109`, the data address of gateway 192.0.2.103. | A third real chain: `source-01` → decoder. |

### 2.2 New findings that need your attention

| # | Finding | Why it matters | What the design does |
|---|---|---|---|
| F-1 | **Resolved 2026-11-23 (UTC).** The default-profile audit of all 17 lab devices (checked 03:48 to 04:34 UTC) shows all ten required alarms enabled and northbound on every device (10 of 10 compliant, none drifted or unknown) and `nodeSendNorthbound` on. The table below is the state found on 2026-11-05 and is kept for history. Adding a device only audits; a device that drifts shows it in the audit and is fixed with Readiness, Enable (privileged credential, admin). **Original finding:** **Northbound flags.** Most P1/P2/P3 alarms are not northbound-enabled on the lab devices (table below). One gateway source is in TS loss according to its status gauge, yet no `TS Loss` alarm appears in REST or in `alarms_active_gauge`. | You confirmed on 2026-11-05 that this is the behaviour you meant (C-6): an alarm must be enabled for northbound to appear in the REST API. Several of the P1/P2/P3 alarms in your brief are currently invisible to any monitor. | The audit checks both `enable` and `enableNorthbound`. Loss is also detected from status gauges, independent of alarm settings. |
| F-2 | **Resolved 2026-11-18.** **`GET /api/v2/LinearTranscodeServices` returned `500`** on the transcoder (192.0.2.101); it worked on 203.0.113.104. | Without it, codec and profile details of the three transcode services are unavailable. | Discovery continues, rebuilds the services from routings and `BulkAlternates`, and raises `discovery_partial`. Please retry the call; if it fails every time it is a device issue worth reporting. **Follow-up 2026-11-17:** with `LinearTranscodeServices` failing on the transcoder (192.0.2.101), a processing service the owner had replaced stayed in the monitor for ever and the service showed extra lanes and a false "Alt 0" alternate (WXYZ NET50). Processing services of a device whose list fails are now aged out by the `BulkAlternates` census (normal two-cycle grace), and a contradictory alternate is no longer derived from edges (an internal note that is not part of this repository). The `500` itself is still a device issue. **Follow-up 2026-11-17 (discovery_partial):** the request matches the vendor spec and the capture script gets the same `500`; the alarm stays because the fallback lacks `sw_ref`, codec, profiles and backup policy and freezes the device's redundancy groups; the open alarm now follows its current faults instead of showing the first raise (an internal note that is not part of this repository, which also lists the `ids_only` and per-item checks to run on the device). **Resolved 2026-11-18:** the owner fixed the vDCM-side serialiser bug; the list answers `200` again and `discovery_partial` on CX vDCM-xCoder-03 cleared at 14:55 UTC. The per-item fallback (`internal/adapter/vdcm/inventory_recover.go`) stays for a device that fails again. |
| F-3 | **`GET /api/v2/DecodeServices` returned `403`** on four of the five lab devices (192.0.2.103, 192.0.2.101, 203.0.113.104, 203.0.113.103); 192.0.2.100 answers `200`. | Decode services would be missing from discovery. | **Owner decision 2026-11-18:** a `403` on `DecodeServices` means the decode feature is not enabled on that device (a read-only account on 192.0.2.16 lists decoders, so the account role is not the cause). Treated as "capability off": a warning, never a fault, never an alarm, and decode entries are never aged out while the list is unreadable. Earlier text blaming the guest account role was an unproven assumption. |

F-1 detail (2026-11-05, superseded by the 2026-11-23 audit above): state of the ten required alarms on each lab device (`on` = enabled and northbound; `nb off` = enabled but not northbound; `off` = disabled).

| Alarm (ID) | 192.0.2.103 | 192.0.2.101 | 203.0.113.104 |
|---|---|---|---|
| Sync Byte Error (2) | on | on | on |
| CC Error (3) | on | on | on |
| PID Error (9) | off | on | on |
| PAT Error (34) | nb off | nb off | on |
| PMT Error (35) | nb off | nb off | on |
| TS Loss (55) | nb off | nb off | nb off |
| Transport Error (929) | nb off | nb off | nb off |
| PTS Error (933) | off | nb off | nb off |
| CAT Error (934) | nb off | nb off | nb off |
| Unreferenced Pid Error (32) | off | nb off | off |
| **Not compliant** | **8 of 10** | **7 of 10** | **5 of 10** |

### 2.3 Still open

| # | Item | Working assumption | Affects |
|---|---|---|---|
| V-2 | Token lifetime (10 minutes in the documentation, 30 minutes in an old Postman token); sliding or absolute | 10 minutes, absolute; refresh at 80 %; read `exp` when the token is a JWT. The capture script deliberately does not save the token. | Adapter login |
| V-12 | Does `Sources/Backup.activeBackupTS` follow automatic switches immediately? No TS backup is configured in the lab. | Yes; cross-checked with `Input_InBackup`. | Active leg |
| V-13 | `/Thumbnails`: token required, content type, error codes, speed of a `runtime` request | Token required; JPEG; under 2 s. Not captured (binary). | Thumbnail service |
| V-18 | Refresh interval of the `:9123` exporter; how long a cleared alarm stays in `alarms_active_gauge` with value 0 | At most 15 s; minutes. | Scrape interval |
| V-19 | Are ports 9123 and 9103 always open, or do they depend on the Diagnostics settings? | Open by default (true on the lab devices). | Onboarding guidance |
| V-20 | `vdcm_tc_svc_status_gauge` has no samples on any lab device. (`vdcm_packager_status_gauge` is now seen on 203.0.113.103: one series per packager with `type="Pkg_Alarmed"`, `group_id` and `channel_id`.) | `vdcm_tc_svc_status_gauge` not used until seen. | Processing status |
| V-21 | N:1 take-over behaviour (`isMainPeer`, configuration on the backup) and whether UUIDs survive settings sync. No HA is configured in the lab. | As described in `ARCHITECTURE.md` §7.6; UUIDs not relied on. | Pool and pair twinning |
| V-23 | Are `vdcm_vqm_*` populated when VQM is enabled? | Yes. | Metrics catalogue |
| V-25 | TS backup, service backup, descrambling and device HA are not configured on any of the five lab devices, so those payloads are known only from the documentation. | As documented. | Inventory mapping for those kinds; simulator scenario S-PAIR |
| V-26 | How `exported_instance` in the `vdcm_bbo_*` decoder metrics maps to a decode service when a device has several. | It is the index in the decode processing `sw_ref`. | Decoder metric charts |

## 3. Assumptions to confirm

### Scope and product behaviour

| # | Assumption | If wrong |
|---|---|---|
| A-1 | Write actions against vDCMs are limited to enabling or changing **alarm settings** and enabling **thumbnail generation**. The monitor never forces a failover, switches inputs, resets counters or changes service configuration. | Control actions need more RBAC, confirmation flows, a larger write allow-list and tests. The adapter's `Writer` interface is where they would go. |
| A-2 | A **service** is one programme end to end. All ABR profiles and packaged formats of a programme belong to one service. Input services that are discovered but not routed anywhere are not counted as services. | Counting per profile or per device changes overview numbers and the SLA basis. |
| A-3 | **N:M** means a pool the operator declares in the monitor (N mains, M backups). vDCM itself offers N:1 roles (`Main_N_Over_1`, `Backup_N_Over_1`); there is no N:M role in the API. | If another mechanism (an external controller, for example) performs N:M switching, its API would be an additional data source. |
| A-4 | "Sync ID" in the brief is `InputService.xgressSettings.syncId` (and `abr2tsSettings.syncId`). It matches the same service on redundant devices, not an output to the next device's input. | If another identifier was meant, a correlation rule for it is added. |
| A-5 | Channel ID can be relied on only where it is provisioned consistently. The recommended convention is: set the same `channelId` on the source, processing service and output TS of a programme on every vDCM it crosses. The monitor works without it, using protocol parameters. | – |
| A-6 | Health semantics: `ALARM` = on-air impact now; `WARNING` = degraded, at risk or running on backup; a protected service counts as `WARNING`. | Some NOCs prefer protected services to stay green with a marker; this is one policy switch. |
| A-7 | Default severity mapping: loss → critical, ETR 290 P1 → major, P2 → minor, P3 → warning, editable per alarm name. | Change the seeded policy. |
| A-8 | Availability = time not in `ALARM`, excluding maintenance windows. | SLA arithmetic changes. |
| A-9 | Any operator may acknowledge and silence; engineers manage devices and rules; admins manage users, credentials and remediation. | Adjust the role matrix. |
| A-10 | UI language is English only. Times are shown in local time or UTC by user choice. | Add localisation tasks. |
| A-11 | No multi-tenancy: all users see all services (subject to role). | Tenant scoping touches every query. |
| A-12 | vDCM logs (`/api/v2/Logs` is a support-bundle download, not a log reader) and SNMP traps are out of scope. | Add a log or trap receiver component. |
| A-13 | Only vDCM instances are monitored. The API documentation also mentions MEG devices; they are out of scope unless they expose the same interfaces. | Adapter capability work. |

### Operations and platform

| # | Assumption | If wrong |
|---|---|---|
| A-14 | Supported vDCM software: 26.1 and later (the lab runs 26.1.1 and 26.1.2). Older releases work as far as capability detection allows. | Older releases need fixtures and possibly v2 endpoint paths. |
| A-15 | Retention: raw metrics 90 days; alarms, events and audit log 13 months; daily KPIs 5 years; incident thumbnails 30 days. All configurable. | Storage sizing. |
| A-16 | Poll intervals: alarms 5 s, status and service metrics 15 s, host metrics 30 s, inventory 5 minutes. | Detection latency and vDCM load. |
| A-17 | Production runs on Kubernetes with at least two nodes; PostgreSQL through an operator or a managed service. The lab runs on Docker Compose. | Packaging for another platform. |
| A-18 | The monitor itself must be highly available in production (two replicas of each role, standby engine). | A single-replica production install is simpler and still supported. |
| A-19 | Authentication: local users always available; OIDC optional (Entra ID, Okta, Keycloak). No LDAP bind. | Add an LDAP provider. |
| A-20 | The monitor's servers can reach every vDCM on TCP 8443, 9123 and 9103, and can send to SMTP and to the internet for Teams, Slack and Telegram (or through a proxy). | Proxy support or on-premises relays for notifications. |
| A-21 | Metrics on 9123 and 9103 are read without authentication over HTTP on a trusted network. The authenticated alternative (`/metrics/application` through port 8443) is supported per vDCM but needs `ApiMetricsMode` enabled on the device. | Make the REST transport the default and add that setting to the audit. |
| A-22 | MS Teams notifications use a Workflows (Power Automate) webhook with an Adaptive Card, since classic Office 365 connectors are retired. Telegram uses a bot token and chat ID. | Different Teams integration (Graph API) needs an app registration. |
| A-23 | Browsers: current Chrome, Edge and Firefox on desktop; wall screens run Chrome in kiosk mode. | Extra testing. |
| A-24 | Excel import columns are those in `API_SPEC.md` §3.5 (`ip`, `username`, `password` mandatory; `name`, `rest_port`, `ha_group`, `ha_role`, `tags`, privileged credential optional). | Adjust the template. |

## 4. What I need from you

| # | Item | Why |
|---|---|---|
| N-1 | Done for all five lab devices on 2026-11-05. Also useful: a device with TS backup or HA configured. | Completes the fixtures for packagers and decoders. |
| N-2 | Decided (C-7, C-8). | – |
| N-3 | A vDCM account with write permission on one lab device, when remediation is to be tested (REAL-15). **2026-11-23:** the owner chose CX vDCM-xCoder-02 and stores its privileged credential in the device's Edit form. That device is already compliant (10 of 10), so a run writes nothing unless the owner first turns one alarm's northbound flag off on the device; then Check only (dry run), review, Enable now. | Alarm-settings remediation. |
| N-4 | Decided (C-7): the P1/P2/P3 alarms only. | – |
| N-5 | A sample of the Excel sheet you would import, if one already exists. | Import template. |
| N-6 | Target platform details for production (Kubernetes distribution, PostgreSQL offering, object storage, identity provider). | Helm values, deployment tests. |
| N-7 | Test endpoints for notifications (SMTP relay, a Teams channel workflow URL, a Slack webhook, a Telegram bot). **Email done 2026-11-23:** the lab's email channel sends through Gmail (`smtp.gmail.com:587`, STARTTLS, a Google app password; first successful test 05:04 UTC; the account password is refused with `535 5.7.8`, see `GUIDE_NOTIFICATIONS.md` section 2). Still open: Teams, Slack, Telegram. | Channel validation. |
| N-8 | Confirmation of the chained set-ups you run in production (which protocols between gateway, transcoder and packager). | Prioritising correlation key types and simulator scenarios. |

## 5. vDCM limits that constrain the product

These are properties of vDCM found in the reference material. They are not open questions, but they shape what the monitor can show.

1. **No audio-silence or black-frame detection, and no audio or video measurements.** vDCM reports video freeze, video loss and audio loss as alarms (Video Input Freeze, Video Input Loss, Audio Input Loss), plus counters of concealment actions (`vdcm_mfp_blackframeschange_total`, frame injections and drops). The monitor shows those and checks through the audit that the alarms are enabled.
2. **No per-leg status for hitless merge.** Both legs are shown and judged by their own alarms and bitrates.
3. **Alarms carry no resource UUID.** Binding uses the `sw_ref` correspondence found in the captures; alarms seen only through metrics fall back to addresses, service IDs and names.
4. **No push interface.** Detection latency is bounded by poll intervals.
5. **Status over REST is per resource.** The monitor takes status booleans from metrics and uses REST status only for processing services and packagers.
6. **Alarm history is a rotating buffer (30,000 messages on the lab devices, numbers wrapping at 32,767).** After a long outage of the monitor, history older than the buffer is not recoverable; the open set always is.
7. **Bitrate minimum, maximum and average on vDCM are shared accumulators** that any client can reset. The monitor never resets them and computes its own statistics from samples.
8. **Thumbnails are off by default** and not available for DVB-S2 inputs and TS-over-HTTP outputs.
9. **Channel ID is "non-identifying" by vDCM's own definition** and sits on streams and processing services, not on services.

## 6. Running the capture

Already done for the three lab instances. To repeat it, or to capture another device (the script prompts for the password; it sends one login request and GET requests only):

```bash
VDCM_USER=guest tools/capture-vdcm.sh 192.0.2.103
```

```bash
VDCM_USER=guest tools/capture-vdcm.sh 192.0.2.101
```

```bash
VDCM_USER=guest tools/capture-vdcm.sh 203.0.113.104
```

For the packager and the decoder (the script now also reads packager formats, packager HA, decode outputs and decode services):

```bash
VDCM_USER=guest tools/capture-vdcm.sh 203.0.113.103
```

```bash
VDCM_USER=<rest-user-account> tools/capture-vdcm.sh 192.0.2.100
```

Output goes to `reference/captures/<ip>/` with an `_index.txt` listing each request and its HTTP status. The files contain device configuration but no password or token.

## Appendix A — Real alarm samples

Used by task M2-04 (binding) and the alarm tests. Taken from the lab metrics on 2026-11-05 and from the earlier attempt's database.

From `alarms_active_gauge` (labels abbreviated; `host_id` and `clearance_type` omitted):

| `alarm_name` | `severity` | `subject` | `TS` | `service_id` | `usertag` | `pid` | `board` | `port` | `channel_id` |
|---|---|---|---|---|---|---|---|---|---|
| PID Error | Major | Board 1, Port 65533, TS 0.0.0.0:25004 | `:25004` | – | – | – | 1 | local | content_name |
| Streaming Error | Major | Board 1, Port 1, TS 203.0.113.108:34001 | `203.0.113.108:34001` | – | – | – | 1 | 1 | content_name |
| Throughput mode problem | Major | Board 1, Port 1 | – | – | – | – | 1 | 1 | content_name |
| Licensing Warning | Warning | Board 0 | – | – | – | – | 0 | – | content_name |
| Service Loss | Major | Board 2, UserTag Soccer, Service 1 | – | 1 | Soccer | – | 2 | – | Soccer |
| Audio Input Loss | Major | Board 2, UserTag Soccer, Service 1, PID 201 | – | 1 | Soccer | 201 | 2 | – | Soccer |
| PTS Discontinuity | Warning | Board 2, UserTag Jackpot, Service 1, PID 201 | – | 1 | Jackpot | 201 | 2 | – | Jackpot |
| Service loss at output | Major | Board 1, Port 1, TS 233.31.1.8:50000, Service 1 | `233.31.1.8:50000` | 1 | – | – | 1 | 1 | content_name |
| Service loss at output | Major | Board 1, Port 1, TS 127.0.0.1:26006, Service 1 | `:26006` | 1 | – | – | 1 | 1 | content_name |
| TS Out Loss | Major | Board 1, Port 1, TS 233.31.1.8:50000 | `233.31.1.8:50000` | – | – | – | 1 | 1 | content_name |
| Connection with CA System lost | Minor | EMMG: test | – | – | – | – | – | – | content_name |

Observations: board 0 is the node, board 1 the I/O application (Xgress), board 2 the processing application (vMFP). Local streams appear as `0.0.0.0:<port>` or `127.0.0.1:<port>` in `subject` and as `:<port>` in the `TS` label. A gauge value of 0 means the alarm has cleared and is still listed.

From REST `AlarmHistory?type=open` (earlier attempt's database, another device):

```
text="Service Loss"  subject="Board 1, Port 1, TS 232.2.1.1:49410, Service 6"  severity=Major  class=Quality
  measureDetail="TS=232.2.1.1:49410=;Port IP=198.51.100.104=;Source IP=198.51.100.101=;channel_id=RCN-2=;Cause=UDP Stream Loss=;"
  identification={"typeID":28,"boardNr":1,"portNr":0,"tsRef":1,"subID1":6,"subID2":65535}

text="TS Loss"  subject="Board 1, Port 1, TS 232.2.1.2:49410"
  measureDetail="TS=232.2.1.2:49410=;Port IP=...=;Source IP=...=;channel_id=RCN-3=;Cause=UDP Stream Loss=;Cause=Service Loss=;"
  identification={"typeID":55,"boardNr":1,"portNr":0,"tsRef":2,"subID1":65535,"subID2":65535}

text="Service loss at output"  subject="Board 1, Port 1, TS 225.1.1.100:50100, Service 6"
  measureDetail="Input Service=Board 1, Port 1, TS 232.2.1.1:49410, Service 6=;Reason=UDP Stream Loss=;TS=225.1.1.100:50100=;Port IP=198.51.100.104=;channel_id=RCN=;"
  identification={"typeID":73,"boardNr":1,"portNr":0,"tsRef":0,"subID1":6,"subID2":65535}

text="Not Receiving Heartbeat Messages From Peer"  app=Node  class=Communication  measureDetail="Peer=203.0.113.102=;"
text="Redundancy Lost Warning"  app=Node  severity=Warning  subject="Board 1"
```

Observations: `measureDetail` is a list of `key=value=;` pairs and keys may repeat. "Service loss at output" names its input service in `measureDetail`, which gives a ready-made upstream reference for roll-up inside one device. `number` is 0 for every message when `type=open` is used.
