# API_SPEC — Service Health Monitor

Two interfaces are specified here:

- **Part A (§1–§6):** the monitor's own REST and WebSocket API, used by the web UI and by integrations.
- **Part B (§7–§8):** the vDCM adapter layer that isolates the rest of the monitor from the vDCM REST API and metric formats.

This is an outline. The authoritative contract is `api/openapi.yaml` (OpenAPI 3.1), produced by task `M0-03` from this document. Terms are defined in `ARCHITECTURE.md` §4.

---

# Part A — Monitor API

## 1. Conventions

| Topic | Rule |
|---|---|
| Base path | `/api/v1` |
| Format | JSON, UTF-8. Field names in `camelCase`. Enum values in `lower_snake` except health states (`OK`, `WARNING`, `ALARM`, `UNKNOWN`, `MAINTENANCE`). |
| IDs | Opaque strings (UUIDv7). Never parse them. |
| Time | RFC 3339 UTC with milliseconds: `2026-11-05T21:04:12.000Z`. Durations in seconds. |
| Time windows | Every endpoint with a range takes `from` and `to` (RFC 3339 UTC, or unix seconds on `/metrics/query` and `/alarm-timeline`); `to` absent means now. Ranges are inclusive of `from`; `to` is inclusive everywhere except the audit log and the notification delivery log, where it is exclusive (§3.12.2). The UI keeps one shared window in its own URL (`from=now-6h` or instants, `to=now` or an instant; UI_DESIGN §3.5a) and converts it to these parameters per page; the API never sees `now-…`. Longest ranges: metrics 31 d, alarm timeline 366 d, history and reports 400 d. |
| Units | Bitrates in bit/s, sizes in bytes, ratios 0–1. The UI formats. |
| Auth | Session cookie `vm_session` (HTTP-only, secure, same-site lax) for browsers; `Authorization: Bearer <api token>` for automation. |
| CSRF | Mutating requests with cookie auth must send `X-CSRF-Token` (value from `GET /auth/session`). |
| Errors | `application/problem+json` (RFC 9457): `type`, `title`, `status`, `detail`, `instance`, plus `errors[]` (`field`, `code`, `message`) for validation. |
| Pagination | Cursor based: `?limit=` (default 50, max 500) and `?cursor=`. Response: `{ "items": [...], "nextCursor": "...", "total": 1248 }` (`total` only when cheap). |
| Filtering | Repeated query parameters are OR within a field, AND across fields: `?state=ALARM&state=WARNING&vdcmId=...`. Free text: `?q=`, matched as a case-insensitive substring unless `qWord=true` (whole words) or `qRegex=true` (a regular expression) is also sent; see *Text match modes* below. |
| Device tag filter | The list, count and report endpoints of the monitor views take a repeatable `deviceTag=<tag>` (`deviceTag=none`: devices without a tag). A view filter, not an access boundary; see §3.5a. |
| Sorting | `?sort=field` or `?sort=-field`. |
| Concurrency | Mutable resources return `ETag`; `PUT`/`PATCH` require `If-Match`. Conflict → `412`. |
| Idempotency | `POST` that creates accepts `Idempotency-Key`. |
| Secrets | Write-only. Responses return `"passwordSet": true` instead of values. |
| Roles | Each endpoint lists the minimum role: V viewer, O operator, E engineer, A admin. |
| Versioning | Additive changes within `v1`. Breaking changes mean `v2`. Clients must ignore unknown fields. |

Status codes: `200`, `201` (with `Location`), `202` (asynchronous job accepted), `204`, `400`, `401`, `403`, `404`, `409`, `412`, `422`, `429`, `503`.

## 2. Core schemas

Abbreviated; optional fields marked `?`.

```yaml
Health: { enum: [OK, WARNING, ALARM, UNKNOWN, MAINTENANCE] }
Severity: { enum: [critical, major, minor, warning, info] }

ServiceSummary:
  id: string
  name: string
  channelId?: string
  health: Health
  healthSince: datetime
  protected: boolean                  # running on a backup leg
  functions: [passthrough|protocol_conversion|descrambling|transcode|encode|abr|hls|dash|cmaf|decode]
  path: [{ stage: int, vdcms: [{ id, name, leg: main|backup|pool, active: boolean }] }]
  worstIssue?: { incidentId, title, severity: Severity, where: EntityRef, since: datetime, rootCause: boolean }
  redundancy: none|ok|degraded|lost|unknown
  inputBitrate?: number
  outputBitrate?: number
  tags: [string]
  ack?: { by: string, at: datetime, stale: boolean }

EntityRef:
  entityId: string
  vdcmId: string
  vdcmName: string
  kind: source|input_service|processing_service|profile|output_service|output_ts|output_ltts|packager|packager_format|decode_output|interface|vdcm
  label: string                       # e.g. "IN 233.31.1.11:50000", "OUT SRT listener :34003"
  protocol?: string
  endpoint?: NetEndpoint              # the real network endpoint of an SRT, RIST or Zixi input or output; see below

NetEndpoint:                          # internal/netendpoint; docs/DESIGN_STREAM_ENDPOINTS.md; additive, absent when unknown
  mode: listener|caller|rendezvous    # Zixi has no mode on the device: caller
  port: int                           # listener: the UDP port it waits on; caller: the destination (out) or source (in) port;
                                      # rendezvous: the shared port; a Zixi stream without a port: 0
  host?: string                       # the remote end (caller, rendezvous): an IP literal (IPv6 without brackets) or a host name
  bind?: string                       # listener on a specific address: that address
  iface?: string                      # listener on a named interface (Data1, Mgmt1): its name
  localPort?: int                     # caller with a fixed local port (receptionPort > 0)
  profile?: string                    # RIST only: Simple | Main
  text: string                        # the short form, e.g. ":34004", "→ 203.0.113.12:5000", "← 192.0.2.16:34001", "↔ host:port", "a + b"
  detail: string                      # the sentence, for a tooltip, the Selected panel, Path as text and a screen reader
  backup?: { mode, port, host?, bind?, iface?, localPort?, text, detail }   # the backup leg (dual streaming, hitless merge)

ServicePath:                          # see ARCHITECTURE.md §6.2 for the stored form
  serviceId: string
  version: int
  computedAt: datetime
  stages: [Stage]
  edges: [{ id, fromEntity, toEntity, protocol, label, active, health: Health, bitrate?, linkId?, ambiguous: boolean,
            origin?: OriginKind, lane?: string }]   # origin/lane (additive): edges inside a hop that has lanes
  unresolved: [Unresolved]            # additive: inputs whose upstream is not part of the path
  diagnostics: [Diagnostic]           # additive, absent when clean: findings of the path check (internal/path/check.go): {code, detail, devices}; code is link_same_group_label, link_into_origin, link_label_loop, pair_split, link_cycle, active_active_on_backup or stage_gap. `link_cycle` (two devices linked both ways, or a loop of three or more, `devices` lists them), `link_into_origin` and `link_label_loop` are shown on the Path tab only (no alarm). A link between two devices of one HA group that only a label supports is left out of the drawing (code link_same_group_label); so is a link into the TS file or tuner input of a device (link_into_origin: a file has no upstream) and a link that only a label supports and that sits inside a loop of devices (link_label_loop); an operator's pin is never left out. The monitor alarm path_inconsistent (warning, category redundancy, one per finding except link_cycle, link_into_origin and link_label_loop, on the first device named) follows the finding and clears with the next clean path
  receiversOmitted?: int              # additive: receive-only inputs the service has but the path does not list (cap of 16 receiving sources); absent when none
  loopbacks?: [Loopback]              # additive, absent when none (so every other path keeps its content hash): a device of the path takes one of its own outputs back in on one of its inputs (internal/path/loopback.go, an internal note that is not part of this repository)
Loopback: { id: "lb:<output entity>><input entity>", side: output|input|both, output: EntityRef, input: EntityRef, address: string, services?: [{ id, name }] }
  # An output and a source of one device that carry the same network key, where no link ends at the source, and the key proves it
  # (an internal note that is not part of this repository sections 4 and 9): udp (group:port; the source names no sender or the sender the
  # output states), srt and rist (one end listens and the other calls, the stream IDs do not disagree, no other device sends the same, and
  # the address is one that this device alone owns: an address of two devices or of none, such as a NAT address, proves nothing), http_ts
  # and abr_url (the device publishes to the very URL it pulls, no other device publishes there, the host is not the loopback or unspecified).
  # `output` is an output TS (or output LTTS), or for abr_url the packager whose format publishes the URL (a block of the picture).
  # `address` is the output's group:port for udp, and otherwise what both ends meet on: "SRT 10.0.0.5:34003", "RIST 10.0.0.5:5000",
  # "TS over HTTP http://origin.example.net/live/news24.stsp", "HTTP https://cdn.example.net/hls/news24" (a URL never carries its query:
  # "?(hidden)"; no stream ID is ever in it). The correlation makes no link of it (a link joins two devices; the input's class is `loopback`), so
  # it is not an edge and not a step: it changes no stage, no edge, no health and no membership, and raises no alarm. `side` says which end this
  # path holds; `services` are the services (not retired) that hold the other end, by name; absent when the path holds both ends or no service
  # holds the other one. When a service holds both ends, the input's segment is drawn at the stage of the output's (one card for the device).
  # The topology hash covers it: a loopback that appears or goes writes one new path version. Also carried by GET /services/{id}/shared-path.
Stage: { index: int, redundancy: none|pair|pool, hops: [Hop], haGroup?: { id, name, type: pair|pool, spares: int, spareTotal: int, mode?: "active_active", devices?: [vdcmId] }, receiveOnly?: boolean }
  # haGroup.devices (additive): the vDCM ids of the group's devices on this stage, present only when the stage also holds a device that is not in the group
  # (a sibling fed by the same output); then haGroup.mode and the pair badge apply to those hops alone. Absent when every hop of the stage is a member.
  # haGroup.mode (additive): present only as "active_active", on a stage whose HA group is a pair that runs Active / Active (§3.5): both devices
  # carry their services all the time. Also on a stage that holds one device of such a pair (redundancy: none; a service only that device carries,
  # an internal note that is not part of this repository): that device is no backup of anything, so the service is not on a backup; the UI draws
  # the pair (A/A marker) only on a stage with redundancy: pair. Absent for every other stage, so a path without such a pair keeps its content hash.
  # The HA group of a stage that holds devices of several groups is the one with the most hops there, then by name. In such a stage hop.active means "the device is reachable and carries", the backup leg is not a standby,
  # and neither the protected rule nor the failover figures treat an active backup leg as a switch-over.
  # receiveOnly (additive): the end stage of receive-only hops (every hop of it has hop.receiveOnly); always the last stage; absent otherwise.
  # Left out of redundancy and protection: a receiving pair switching over does not make the service protected, raises no running_on_backup/redundancy_lost.
  # redundancy: pair without haGroup (additive) = one main and one backup device declared in the registry but in no HA group;
  # the hops are leg main / leg backup and active follows what the devices report (ARCHITECTURE §7.4)
Unresolved:                           # the UI ends the path there with a dashed stub and a link to the review queue
  id: string
  side: upstream
  stage: int
  entity: string                      # entityId of the input that is fed by something not in the path
  reason: unmatched_service|ambiguous
  candidates: [{ linkId, entityId, vdcmId, vdcmName, label, confidence }]
Hop:
  vdcm: { id, name, reachable: boolean }
  leg: main|backup|pool
  active: boolean
  health: Health
  inputs:  [PathNode]
  blocks:  [{ id, type: passthrough|protocol_conversion|descrambling|transcode|encode|abr|packager|decode, label, health: Health, detail: object,
              rootCause: boolean, affectedBy?: string, alarmCount: int, lane?: string }]   # the last four are additive, as on PathNode
  outputs: [PathNode]
  lanes?: [Lane]                      # additive: where each output comes from; absent in paths stored before lanes and when no output could be traced
  receiveOnly?: boolean               # additive: the device receives the service's stream and forwards none of it ("received, not forwarded"):
                                      # inputs only (blocks: [], outputs: [], no lanes), health at most WARNING (UNKNOWN when unreachable). The UI draws the chip "Receive only".
                                      # active/standby, leg and the pair semantics are those of any hop. Absent otherwise
OriginKind: passthrough|processed|descrambled|decoded|mixed|unknown
Lane:                                 # pass-through first, then descrambled, then processing services by name, "Other" (unknown) last
  id: string                          # "lane:passthrough" (the only pass-through lane of the hop), "lane:passthrough:<entity id of its first input>"
                                      # (one per group of pass-through outputs that share inputs, when the hop has several), "lane:descrambled",
                                      # "lane:proc:<processing service id>", "lane:other". A pass-through lane's blocks carry the same suffix
                                      # ("blk:passthrough:<member>:<entity id>"), so every lane has blocks of its own.
  kind: OriginKind                    # a lane is never "mixed"
  label: string                       # "Pass-through", "ABR transcode ×2 · novax", "Other"
  summary: string                     # "2 outputs · 2 rungs · 1 unrouted rung"
  inputs: [entityId]                  # the sources that feed the lane (alternates and backups included). Pass-through outputs are grouped by the
                                      # inventory's routing (input service -> output service): outputs that share an input are one lane, and an input
                                      # that feeds other outputs only is another, so two files played to two outputs are two lanes of one input and one
                                      # output each. A path stored before this had one lane with every input and output (the pairing is not stored there)
  blocks: [blockId]                   # the lane's chain, in signal order
  outputs: [entityId]                 # listed in this lane, rungs tallest first; a mixed output only in its first lane
  packagers: [blockId]                # packagers that package an output of the lane
  unrouted?: [ProfileRef]             # rungs of the processing service that feed no output
ProfileRef: { id, name, label, width?, height?, frameRate?, kbps?, codec? }   # label "1080p29.97 @ 6 Mb/s"
Origin: { kind: OriginKind, lane: string, profile?: ProfileRef, converted?: boolean, alternates?: int,
          feeders?: [entityId] }      # feeders: additive, set only when two or more inputs carry services of this output on their main routes (an output TS
                                      # built from services of several inputs: a multiplex); absent for an output fed from one input. The UI draws a multiplexer only from it
SharedPath:                           # GET /services/{id}/shared-path: the path of a merged service, a ServicePath plus
  # everything of ServicePath (serviceId = the canonical id of the merged service, version/computedAt = the anchor's), and
  label: string                       # the input services the members share, as the vDCMs name them, each distinct name once, in the order of
                                      # their devices' names, " / " between, "+N more" past three ("ESPORT 1080 SDR S / ESPORT 1080 SDR N": each device
                                      # of a pair names its own input); "" for a service of one
  services: [{ id, name, functions: [string], health: Health }]   # in the picture: the anchor first, then the others by name (then by path content); health is the service's own
  branches: int                       # lanes of the picture (a hop without lanes counts one)
  omitted: int                        # member services left out by the cap (8 in all, the worst health stay)
  skipped: [{ id, name, reason }]     # member services that could not be placed without guessing, or have no path yet
  # In the picture, lanes/blocks/outputs/inputs/edges/hops carry `services?: [serviceId]` (additive on Hop, Lane, PathNode, blocks and edges):
  # the services that own the element. A stored ServicePath never has it.
PathNode:
  entity: EntityRef
  health: Health
  role: main|backup|alternate|merged
  active: boolean
  rootCause: boolean
  affectedBy?: string                 # entityId of the root cause
  bitrate?: number
  alarmCount: int
  origin?: Origin                     # additive: on the outputs of a hop that has lanes; follows the main route of the output's services
                                      # (a pass-through route, a profile of a processing service, or the processing service itself)

Alarm:
  id: string
  origin: vdcm|monitor
  name: string
  severity: Severity
  vdcmSeverity?: string
  category: string
  state: soaking|open|flapping|clearing|cleared
  impact: service|redundancy|receiver|none   # receiver (additive): on a receive-only input of a service, a warning at most for it
  role: root|consequential|standalone
  subject: EntityRef
  subjectText?: string                # vDCM's own subject string
  detail: object                      # parsed measureDetail and labels
  openedAt: datetime
  clearedAt?: datetime
  clearInferred?: boolean
  flapCount: int
  incidentId?: string
  rootCauseId?: string                # consequential alarms: the root-cause alarm that explains this one
  ack?: { by, at, comment?, stale: boolean }
  stateSince?: datetime               # when the alarm entered its state; the soak and hold-down timers run from it
  suppressed?: boolean                # an occurrence that ended inside its raise soak: it never became open
  raised: boolean                     # the raw condition; false while a cleared alarm is held (clearing) or a flapping alarm is between two raises
  pids: [string]                     # the PIDs the alarm is about, e.g. ["481"]: detail.measureDetail.PID, else the PID of the subject text; [] when it has none
  identityKey?: string               # additive: the vDCM identity, "APP|typeID|boardNr|portNr|tsRef|subID1|subID2"; a raise and its clear share it (the vDCM sends no id of its own)
  identityText?: string              # the identity in words, "type 933, board 1, port 0, TS ref 1" (not-applicable parts left out); absent for the monitor's own alarms
  durationSeconds?: int              # raise to clear in whole seconds, never negative; absent while the alarm is not cleared (an open alarm is "open since openedAt")
  clearedBy?: device|inferred|mask|merged|monitor   # only on a cleared alarm: the vDCM's Cleared message / inferred from the open set (clearInferred) / an operator's mask / a status alarm folded into the vDCM's own / a monitor alarm whose condition is gone
  raiseNumber?: int                  # the vDCM's own sequence number of the raise message; absent when unknown (first seen in the open set, or stored before the numbers were kept)
  clearNumber?: int                  # the same for the Cleared message; absent when the clear was inferred or made by the monitor

Incident:
  id: string
  title: string
  severity: Severity
  state: open|acknowledged|resolved
  root: { alarmId, subject: EntityRef }
  openedAt: datetime
  resolvedAt?: datetime
  ack?: { by, at, comment?, stale: boolean }
  affectedServices: { count: int, items?: [{ serviceId, name, impact: service|redundancy|receiver }] }
  alarmCount: int
  flapping: boolean
  kind: alarm|connectivity            # connectivity: many vDCMs unreachable at once, rolled up into one incident

Vdcm:
  id, name, mgmtHost, restPort, metricsServicePort, metricsHostPort: ...
  tls: { mode: verify|pinned|insecure, fingerprint?: string }
  credentials: { read: { username, passwordSet }, privileged?: { username, passwordSet } }
  ha?: { groupId, groupName, type: pair|pool, role: main|backup|member|spare }
  deviceName?: string                 # vDCM appName, equals host_id in metrics
  swVersion?: string
  health: Health
  reachability: { rest: up|down|auth_failed|tls_error, serviceMetrics: up|down, hostMetrics: up|down, since: datetime }
  nodeActiveState?: active|inactive
  counts: { services: int, openAlarms: int }
  lastDiscoveryAt?: datetime
  alarmSettings: { compliant: boolean, drifted: int }
  tags: [string]
  enabled: boolean
```

**`EntityRef.endpoint`** (implemented in `internal/netendpoint`; the form is built from `entity.attrs.netEndpoint` by `netendpoint.View`, one grammar in Go, so the web, notifications, reports and exports never re-implement it). It answers "which real port or address is this stream on", beside the `label`, which keeps the internal handover port (`:26000`, the Prometheus `TS` label) byte for byte. Rules:

- Only an SRT, RIST or Zixi **input** (`kind: source`) or **output** (`output_ts`, `output_ltts`) has one; every other entity, and an SRT/RIST/Zixi one whose settings do not give a right text, has none (the field is absent, never `null`, never empty text). A caller without a safe host or a port, a listener without a port, an unknown mode, RIST rendezvous give none.
- `text` by case (`{host}` an IP literal, IPv6 in brackets, or a name that passed `SafeHost`; the UI writes `net ` before it): listener on every address `:34004`; listener on an address `192.0.2.101:34004` (`[2001:db8::7]:5000`); caller out `→ 203.0.113.12:5000`; caller in `← 192.0.2.16:34001`; SRT rendezvous `↔ host:port`; Zixi out `→ host:port` (`→ host` when the port is 0), Zixi in `← host:port`; with a backup leg `main + backup` (`:5000 + :5001`). `backup.text` is the backup leg alone.
- `detail`: `SRT listener: waits for callers on UDP port 34004, on all addresses of the device.` (input: `waits for the sender`; with a bind `..., on 192.0.2.101 (Data2).`; on a named interface without a known address `..., on interface Data2.`); `SRT caller: sends to 203.0.113.12, UDP port 5000. The device chooses its own local port.` (or `Its local port is 40000.`; input: `pulls from`); `SRT rendezvous with host, UDP port 7000: both ends use the same port.`; `Zixi: sends to host, UDP port 56001.` (`pulls from` for an input); RIST `Simple` adds ` Also uses UDP port {port+1} for RTCP.` to a listener and a caller; a backup leg adds ` Backup stream: <its sentence>`.
- The bind of a listener is `sourceIpOverrule` when it is an address; else the primary address of the interface it is on (`source.interface` / `target.interface`; for an output whose target names none, the output TS's own interface, the same assumption as the correlation keys: docs/DESIGN_STREAM_ENDPOINTS.md section 9); `Any` or nothing is every address and gives no `bind`. Other addresses of an interface are not listed.
- The stream ID, passphrases, RIST authentication, Zixi user names, stream keys and the user information and query of a URL are never read, stored or shown by this field. A stored attribute is checked again on every read (`SafeHost`: a host with `@ / ? # :` outside an IPv6 literal, white space or more than 253 bytes is no host).
- Where it is carried: `ServicePath` nodes (`stages[].hops[].inputs[]` and `outputs[].entity`, stored with the graph and part of its topology hash), `Candidate` of an unresolved input and `ProtectionLeg` (`redundancy.devices[].legs[]`) beside the label, the alarm `subject`, the incident `root.subject`, the service `worstIssue.where`, the members of `GET /services/{id}`, the thumbnail `Position`, the PID `Structure`, and the metrics `Entity` (`hops[].entity`).

## 3. Endpoints

### 3.1 Authentication and session

| Method | Path | Role | Purpose |
|---|---|---|---|
| POST | `/auth/login` | – | Local login `{username, password}` → sets cookie |
| GET | `/auth/oidc/start`, `/auth/oidc/callback` | – | OIDC code flow |
| POST | `/auth/logout` | V | End session |
| GET | `/auth/session` | V | Current user, role, CSRF token, preferences |
| PATCH | `/auth/session/preferences` | V | Density, theme, time zone, column choices |

### 3.1a TLS trust pages (implemented in `internal/tlsserve`; only with `VDCM_MON_TLS=auto`)

Unauthenticated, outside `/api/v1`, and served on **both** the HTTPS and the plain-HTTP side of the port (a device that does not trust anything yet fetches the CA over plain HTTP and checks the fingerprint shown on `/tls` and in the startup log). `GET` and `HEAD` only; `Cache-Control: no-cache`. They exist only in `auto` mode; with `off` or `file` the paths are not routed (the web UI's catch-all answers). They never serve a private key.

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/tls` | – | HTML page: SHA-256 fingerprint of the CA, the names and validity of the server certificate, the downloads, and the steps to trust the CA on macOS, Windows, Linux, Firefox, iOS and Android. No script; its own CSP `default-src 'none'; style-src 'unsafe-inline'`. |
| GET | `/tls/ca.crt` | – | The CA certificate, PEM. `Content-Type: application/x-x509-ca-cert`, `Content-Disposition: attachment; filename="vdcm-monitor-ca.crt"`. |
| GET | `/tls/ca.cer` | – | The same certificate, DER (Windows, Android, macOS double-click). Same content type. |
| GET | `/tls/ca.mobileconfig` | – | iOS and macOS configuration profile (payload `com.apple.security.root`, unsigned, identifiers derived from the CA). `Content-Type: application/x-apple-aspen-config`. The user must still enable full trust under Settings, General, About, Certificate Trust Settings. |

With TLS on, every other plain-HTTP request on the port is answered `307` with `Location: https://<same host and port><same path and query>` for `GET` and `HEAD`, and `400` for any other method (so that a browser does not resend a body); only `/healthz` and `/readyz` (and the pages above in `auto` mode) are served over plain HTTP. The session cookie is `Secure` whenever the request arrived over TLS; `Strict-Transport-Security` is not sent with a generated certificate (`VDCM_MON_TLS_HSTS` overrides). The WebSocket of section 4 runs over `wss://` on the same port.

### 3.2 Overview

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/overview` | V | Counters and headline lists for the home page. Takes `deviceTag` (repeatable; §3.5a): every count and list is then about the devices that carry the tags |

```json
{
  "generatedAt": "2026-11-05T21:04:12.000Z",
  "services": { "total": 1248, "ALARM": 7, "WARNING": 23, "OK": 1209, "UNKNOWN": 9, "MAINTENANCE": 0,
                "protected": 11, "unacknowledged": 2 },
  "vdcms": { "total": 40, "up": 38, "down": 1, "degraded": 2 },
  "incidents": { "open": 9, "bySeverity": { "critical": 2, "major": 3, "minor": 2, "warning": 2 } },
  "unhealthy": { "items": [ { "...": "ServiceSummary, grouped" } ], "nextCursor": null },
  "activity": [ { "at": "...", "kind": "failover", "text": "ULTRA Champions League → backup input", "serviceId": "..." } ],
  "monitorHealth": { "state": "OK", "staleVdcms": 0 }
}
```

`unhealthy.items` are ordered as in `UI_DESIGN.md` §4.1. Services that share a root-cause incident are returned as one group: `{ "incident": Incident, "lead": ServiceSummary, "others": 13 }`. `GET /incidents/{id}/services` lists the rest.

**As built (`internal/query/overviewgroups.go`).** `unhealthy.items` stays the flat list of the 50 worst unhealthy services (`ServiceSummary`, ordered by state, then name) and `unhealthy.total` counts all unhealthy services (`ALARM`, `WARNING`, `UNKNOWN`), so a client that does not know the grouping keeps working. The grouped form is added next to it:

```json
"unhealthy": {
  "items": [ "...flat, as before..." ], "total": 17,
  "groups": [
    { "incident": { "id": "…", "title": "TS Loss", "kind": "alarm", "severity": "critical", "state": "open",
                    "root": { "alarmId": "…", "name": "TS Loss", "subject": { "label": "Source 233.1.1.1:50000", "vdcmName": "Alpha", "...": "…" } },
                    "openedAt": "…", "ack": null, "affectedServices": { "count": 14 }, "alarmCount": 14, "flapping": false },
      "lead": { "...ServiceSummary of the worst service...": "…" },
      "others": 13, "members": [ { "...ServiceSummary...": "…" } ], "membersTruncated": false },
    { "incident": null, "lead": { "...": "…" }, "others": 0, "members": [] } ],
  "groupTotal": 4, "groupedServices": 17
}
```

- **Grouping.** An unhealthy service is grouped under the open incident (`open` or `acknowledged`) that affects it now (`incident_service.until` is null). A service in several incidents takes the one that hits the service itself (impact `service`) before one that only touches its redundancy, then the more severe, then the one that affects more services (the root cause), then the older. A service no open incident explains (a protected service, one whose incident has resolved) is a group of its own with `incident: null`. `incident` has the shape of an item of `GET /incidents`; `affectedServices.count` there counts every affected service, healthy ones included, while `others` counts only unhealthy ones.
- **Lead and members.** `lead` is the worst service of the group (state, then severity of its worst alarm, then unacknowledged first, then the longest in that state). `members` are the other unhealthy services in the same order, at most 50 per group; when there are more, `membersTruncated` is true and `others` still gives the true number (`GET /incidents/{id}/services` lists them all).
- **Order of the groups** is that of `UI_DESIGN.md` §4.1: state of the lead (`ALARM`, `WARNING`, `UNKNOWN`), then highest severity (the incident's for a group with one, else the lead's worst alarm), then unacknowledged first (the incident not acknowledged, or not stale, for a group with one, else the lead's worst alarm), then the longest in that state (the earliest start among the members); ties by name and ID, so the order does not move between refreshes.
- **Counts add up.** Every unhealthy service is in exactly one group, so over all groups `Σ (1 + others) = unhealthy.total` and the number of groups is `groupTotal`. At most 50 groups are returned; `groupedServices` is the number of services they hold (lead plus others), so `groupedServices < total` means groups were left out.
- **Compatibility.** `groups`, `groupTotal` and `groupedServices` are absent when the grouping failed on the server (the flat list still answers) and from servers that predate it; the web client then shows the flat list.


#### Search: `GET /search` (implemented in `internal/search`)

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/search?q=&limit=` | V | The top-bar search: services, vDCMs, addresses and open alarms matching a text |

`deviceTag` (repeatable, §3.5a) leaves out the hits of devices that carry none of the tags; the answer then carries `"filtered": true` and `"deviceTags": [tags]` (the tags asked for, `none` included) so the UI can offer "search all devices"; unfiltered answers have `"filtered": false`. An unknown tag is not an error: it finds nothing (and so is the case when `q` is too short to search: the answer is still `filtered`). `q` is matched case-insensitively as a substring by default (the text is never a LIKE pattern: `%` and `_` are ordinary characters); `qWord=true` and `qRegex=true` change that for the whole text as one phrase (*Text match modes*); surrounding and repeated white space is collapsed. Fewer than 2 characters return `{"query": "…", "groups": []}`; more than 120 is a 400. `limit` is the number of hits per group (default 8, 1 to 20, otherwise 400). One query per group runs on a pooled connection, concurrently, with a 5 s timeout (answered `503` with `the search took too long`). With `qWord` or `qRegex` the answer carries `mode` (`word` or `regex`) and each hit carries `marks: {title?, subtitle?, matched?}`, lists of `[start, end)` offsets in UTF-16 code units of what matched in that text (the server decides: the database's pattern syntax is not the browser's; at most 10 per text, none empty); a plain search has neither. A regular expression that matches the empty text (`.*`, `a*`, `^`) is a `400`, since it would list everything. Entities are not pre-filtered by substring for a regular expression, so a large inventory costs more: the 5 s limit is the guard.

```json
{
  "query": "mux",
  "groups": [
    { "kind": "service", "total": 23, "items": [
      { "id": "…", "title": "MUX 1 Main", "subtitle": "CH-001", "matchedOn": "name", "matched": "MUX 1 Main",
        "health": "ALARM", "serviceId": "…" } ] },
    { "kind": "vdcm", "total": 1, "items": [
      { "id": "…", "title": "MUX-Rack-1", "subtitle": "10.1.1.5", "matchedOn": "tag", "matched": "mux-edge",
        "health": "OK", "vdcmId": "…" } ] },
    { "kind": "address", "total": 4, "items": [
      { "id": "<entity id>", "title": "233.5.5.5:50000", "subtitle": "source · MUX-Rack-1 · service MUX 1 Main",
        "matchedOn": "TS address", "matched": "233.5.5.5:50000", "entityId": "…", "vdcmId": "…", "serviceId": "…" } ] },
    { "kind": "alarm", "total": 1, "items": [
      { "id": "<alarm id>", "title": "Mux buffer underflow", "subtitle": "board 3 · MUX-Rack-1", "matchedOn": "name",
        "severity": "major", "vdcmId": "…", "entityId": "…" } ] }
  ]
}
```

- Groups are always in the order service, vDCM, address, alarm; a group without a hit is left out. `total` is the true number of hits, `items` the best `limit`. Within a group hits are ranked exact match, then prefix, then substring; ties are broken by health (worst first, services and vDCMs) and then by name.
- **Services** match on name, channel id, and on every member entity's name and address attributes (`metricTS`, `netAddress`, `sender`, `sourceIp`, `targetIp`, `destination`, `destinationUrl`, `url`, `interface`, `channelId`, `serviceUserName`, `serviceSystemName`, `streamName`, `altSourceIps`); retired services are left out. `matchedOn` names the field, and `subtitle` carries `via <entity name>` when a member entity matched. **vDCMs** match on name, device name, management host, tags and interface IP addresses (removed vDCMs are left out). **Addresses** are the entities (never profiles, packager formats or processing services) with a matching attribute above; the entity's name counts only when no service owns the entity, because services are already found by it. `serviceId` is set when a service owns the entity, `vdcmId` always. The real port or address of an SRT, RIST or Zixi stream is `netAddress` (matched on as `network address`): `34004`, `:34004` and `192.0.2.16:34001` find the stream, `:26000` still finds it by its internal port (`TS address`). **Alarms** are the open ones (open, flapping, clearing) matching on name, subject or a top-level value of `detail`.
- `matched` is the text of the matching field, shortened to about 100 characters around the match, for highlighting.
- Routing: a service hit opens `/services/{serviceId}`, a vDCM hit `/vdcms/{vdcmId}`, an address hit the service when `serviceId` is set and the vDCM otherwise, an alarm hit `/alarms?alarm={id}`; "see all" opens `/services?q=`.

**Text match modes** (the `q` filter of `GET /alarms`, `/incidents`, `/services`, `/vdcms` and its export, `POST …/ack-matching`, and `GET /search`). Case never matters. Without a switch `q` is a substring. `qWord=true` finds whole words: the text is delimited by anything that is not a letter, digit or `_` (`ts` is in `TS 233.31.1.8:50000`, not in `events`); the lists that take words (alarms, incidents) require every word, the others take the whole text as one phrase. `qRegex=true` reads the whole text (spaces included, 120 characters at most) as one regular expression and wins over `qWord`. A pattern is checked first in Go's RE2 syntax (no backreferences or lookaround), then written for PostgreSQL: `\b`, `\B` and `\z` are translated; inline flags, named groups, `\p{..}`, `\Q..\E`, `\x41`, repeat counts above 255 and the POSIX classes PostgreSQL lacks are refused with a sentence; a leading `(?i)` is dropped. `\d \s \w`, `[[:alpha:]]`, `(?:..)`, non-greedy and `^ $` work as expected; `.` also matches a line break in the database, and `\w` follows its locale. **Quoted names** (`GET /alarms`, `GET /incidents`, `ack-matching`; not with `qRegex`, which keeps its quotes): a name in double quotes, `q="Service Loss" esport`, is exactly that name, whatever the case and with blanks collapsed, and the rest of the text is words as before. For alarms the name is the alarm's `name`; for incidents the root-cause alarm's name or the incident title. Several quoted names must all be the name, so two different names match nothing. A part of a name (`"loss"`) is not the name; an empty pair is ignored; a quote that is never closed is an ordinary character. Names and words together count at most 8. A pattern that does not parse, or that the database refuses (SQLSTATE 2201B), is a `400` with the reason (`422` inside `ack-matching`); the same text without the switch is no problem. The pattern is bound as a parameter, never part of the SQL.
- Cost: the entity scan is a sequential scan with a cheap pre-filter on `name || attrs::text`; no index is required up to about 100k entities (measured ~50 ms for services and ~110 ms for addresses on a laptop with 10,000 services, 100,000 entities and 200 vDCMs, ~0.2 to 0.6 s for a query that matches most entities). A `pg_trgm` GIN index on that expression is the next step if the entity table grows well beyond that.

### 3.3 Services

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/services` | V | List. Filters: `state`, `function`, `vdcmId`, `haGroupId`, `protocol`, `tag`, `protected`, `q`, `address` (matches any endpoint address on the path), `deviceTag` (repeatable, §3.5a). **As built** (`internal/query`): `state`, `q`, `vdcmId`, `function`, `tag`, `deviceTag` and `identity=unreliable` (only the services whose identity confidence is below 0.70, a merged service when any member is; a service the engine has not assessed yet is not listed; any other value is `400`), and `group=channel`. Every service summary (list, group instance, detail) carries, additively, `identity: {basis: sync_id|channel_id|name|generic_name|anchor, confidence, reliable, reason, service?}`: what the correlation engine based the service's identity on and how far to trust it, as it stored them in `service.identity_basis`, `identity_confidence` and `identity_reason` (DESIGN_PROGRAMME_LEVEL.md section 8.3); absent until the engine has assessed the service; for a merged service the least reliable member speaks and `service` names it (among equals the first by name, devices and functions, never by id). The channel id of a merged service (`channelId`, and its channel key) is the one most members carry, the smallest among equals. `tag` is the **service** tag (the tags of the service itself): repeatable and case-insensitive, and a service matches when it carries any of the given tags; `deviceTag` is the tag of its **devices**. Every service summary (list, group, detail) carries `deviceTags: [string]` (the tags of its devices: the union, de-duplicated without regard to case, sorted without regard to case, `[]` when none has one) and each entry of `vdcms` carries its device's own `tags`; a channel group carries the union in `deviceTags`. Every row is a **merged service** (§3.3 "Merged service" below): services that read the same input service are one entry; `merge=off` returns one row per service (for API clients and scripts that want the real services one by one; the web UI no longer uses it, because its pickers attach to the merged service, §3.3 "Attached to a merged service"). A summary carries `memberCount`, `members` (`[{id, name, functions, health, alarmCount, devices}]`, worst first, `[]` for a single service, at most 20 with `membersTruncated`), `names` (the other distinct names) and `healthCounts`. Filters and paging work on merged services: `q` (the whole text as one phrase, with `qWord` and `qRegex`: *Text match modes*) matches the name, channel id or **id** of any member (and the entities' names and addresses), `state` looks at the worst health of the merged service, `function`, `vdcmId`, `tag` and `deviceTag` match when any member does. `group=channel` returns one entry per channel instead of per merged service: `{key, name, channelId, health, healthSince, functions, vdcms, worstIssue, alarmCount, count, services:[ServiceSummary]}` (an instance is a merged service; its channel key is the merged service's channel id, else its name). What counts as one channel follows the global setting `GET /settings/services` (default: the channel id, the name when there is none, with case, spaces and punctuation ignored; `channel_id_only`, `name` and `none` are the other modes), and `nameFrom: channel_id` calls a group by its channel id; the page also carries the `grouping` in force. A protected service that no alarm explains carries `notes` (which hop runs on its backup leg or backup input) in every summary; the entry takes the health and worst issue of its worst instance, `services` lists the instances that match the filters worst first, and `total`, `limit` and `cursor` count channels, so a channel is never split between pages (implemented in `internal/query`) Every item of the page carries `relations` (§3.3 "Backup service relations": `[]` when the service is neither a backup nor backed up); it is read for the items of the page only, so filters, order, `total` and paging are unchanged, and a channel group carries it in each of its `services` |
| GET | `/services/{id}` | V | `{service, members, deviceTags, requestedId}` as built: `id` may be the id of any service of a merged service, `service.id` is the canonical id and `requestedId` what was asked (a client replaces its URL when they differ); `members` are the entities of all its services, each once, with `serviceIds` (the services that own it; the shared input belongs to all) and, for an SRT, RIST or Zixi input or output, `endpoint` (`NetEndpoint`, §2) beside the full `attrs` (`attrs.netEndpoint` and the flat `attrs.netAddress` hold the stored form); a retired or unknown member id resolves to itself alone (`404` when it does not exist) and a retired one answers with `retiredAt` (RFC 3339, additive, absent for a live service: its health is the `UNKNOWN` it was reset to and its path is the last one it had, so a client says it is retired instead of showing a live service that lost contact; `successor` `{id, name}` is added with it when a live service holds at least half of the retired one's members, so a client can offer it), except a service that was **merged** into another (retired with `forwarded_to`): it answers with the service that carries it, `requestedId` is the old id and `forwardedFrom` is `{id, name}` of the retired one (the correlation sets `forwarded_to` for every service it merges, also into a survivor whose derived name is about to change; only a service that is vetoed as another programme, or whose members are gone, is retired without it); `ServiceSummary` plus `correlation` (keys and rules that built it), `redundancy` detail, `functions` detail, `maintenance` `service.relations` is the same array (§3.3 "Backup service relations") |
| PATCH | `/services/{id}` | E | **As built: tags only** (§3.5b). Body `{"tags": [string]}`, which replaces the whole list (`[]` clears it); a body without `tags` is `400`, and so is any other member (rename, `name`, sets `nameSource: operator`, is not built yet). Answers `200 {"id": <canonical id>, "tags": [string]}` |
| GET | `/service-tags` | V | The tags in use on live services: `{"tags": [{"tag": "Sports", "services": 3}, ...]}` (§3.5b) |
| GET | `/services/{id}/path` | V | `ServicePath`. `?version=` or `?at=<time>` returns a historical path (`at`: the newest version computed at or before that time; `404` when there is none; `version` and `at` together are `400`). The current path is recomputed on request when it was not verified in the last 10 s; a service without members answers version 0 with no stages. In the groups model the carrying legs of the current path (`groups[].legs[].active`, the input nodes' `active` and the edges that leave or enter them) are the ones the live state of the groups names, the same state `groups[].state` and the header show, and a stored version is written with them (a switch is a new version at the next run of the path engine, which a read of the device's redundancy state and a manual switch start at once); only where the state does not know the carrying leg (`state.activeKnown` false) do the REST flag stored with the group and the in-backup gauge decide. A leg of `groups[].state.legs` on the inactive node of a Main/Backup HA pair is `health: "n/a"`, `carrying: false`, `nodeStandby: true`, and the leg the device's own selector uses also has `selected: true` (only when the device said it; additive, 2026-11-22, an internal note that is not part of this repository) |
| GET | `/services/{id}/shared-path` | V | `SharedPath`: the path of the merged service the id belongs to, whichever member id is asked: the union of the current paths of its live services, on request, never stored. Each service stays a separate object: the picture is made from the services' own current paths (nothing is recomputed, so a hop, block or output keeps the health, alarm count and root cause of the service that owns it; the health of a merged card is the worst on it, and `services[].health` is each service's own). Hops of one device at one stage become one card; elements of one entity are one element, and branches that differ (two pass-through lanes that convert to different protocols) stay two lanes, each owned by its service. At most 8 services are drawn (the worst health first, `omitted` counts the rest); the **anchor** that keeps its place and stage numbers is the member with the longest path (among equals the first by name, then by what its path holds in the devices' words; an id decides only between members the devices do not tell apart), so a health change never moves the picture and two installations that watch the same devices draw the same picture. The others join by name, each as soon as it shares an input or output with the picture: a member that shares nothing with the members before it is tried again after every member that joins (two devices of a pair, one programme on each, linked by a third that runs on both); only a member that shares nothing in the end is `skipped` (an internal note that is not part of this repository). A service of one answers with its own path (`services` has one entry). It is the current state only (no `version`/`at`; `/services/{id}/path` keeps those, per service). `404` for a retired or unknown service |
| GET | `/services/{id}/issues` | V | Open incidents and alarms for the service, root cause first; for a merged service the open alarms of every member, once each |
| GET | `/services/{id}/timeline` | V | Merged timeline. Params: `from`, `to`, `kind` (`state`, `incident`, `alarm`, `failover`, `config_change`, `maintenance`, `notification`, `ack`), `severity`, `entityId`, `q` |
| GET | `/services/{id}/redundancy` | V | Per level: configured, mode, legs, active leg, since, standby health, recent switches |
| GET | `/services/{id}/metrics` | V | Metric catalogue for this service: which metrics exist at which hop, with availability, the panels each hop offers (`hops[].panelIds`) and the `sections` and `panels` they refer to (§3.8) |
| GET | `/services/{id}/alarm-timeline` | V | Every alarm correlated to the service, open or cleared, that overlaps `from..to`, as intervals; ETR 290 groups; required alarms that a vDCM does not send (§3.8, *Alarm timeline*) |
| GET | `/services/{id}/thumbnails` | V | Available thumbnail positions (entity, stage, supported or reason); see §3.7 |
| GET | `/services/{id}/thumbnails/{position}/image` | V | The picture of one position, through the backend; see §3.7 |
| GET | `/services/{id}/availability` | V | `?from&to&bucket=day` → KPI rows |
| GET | `/services/{id}/actions` | O | Redundancy actions the service offers now (switch output, input or processing backup by hand), computed from its current path; see *Redundancy actions* below |
| POST | `/services/{id}/actions/{actionId}` | E | Run one action: `{confirm: true, reason?, via?, dryRun?}`; writes `redundancy.switch` to the audit log |
| GET | `/services/export.csv` | V | Same filters as the list |

#### Service history: `/timeline` and `/availability` (implemented in `internal/timeline`, `internal/reports`, `internal/sla`)

Common parameters: `from` and `to` are RFC 3339 times or dates (a date is UTC midnight); `to` defaults to now and `from` to 24 h (timeline) or 30 days (availability) before it; the range is at most 400 days (`400` otherwise).

`GET /services/{id}/timeline` also takes `order=asc|desc` (default `desc`, newest first), `limit` (default 200, at most 1000) and `cursor` (an offset). `kind` and `severity` may be repeated or comma separated; an unknown `kind` is `400`. `q` is a case-insensitive substring of title, detail, entity, vDCM and actor. Answer:

```json
{ "from": "...", "to": "...", "total": 12, "nextCursor": "200",
  "items": [ { "id": "ae:42", "at": "...", "kind": "alarm", "sub": "raised", "title": "TS Loss", "detail": "from history",
               "severity": "critical", "alarmId": "...", "entityId": "...", "entity": "Output 1", "vdcmId": "...", "vdcmName": "edge-a",
               "source": "alarm_event" } ],
  "bands": [ { "state": "OK", "from": "...", "to": "..." }, { "state": "UNMONITORED", "from": "...", "to": "..." } ],
  "collectingSince": "2026-11-06T09:12:00Z", "notes": [] }
```

`items[].sub`: for `alarm` `raised`, `cleared`, `severity_changed`, `flap`; `incident` `opened`, `resolved`; `state` `service` (a change of the service's health, with `fromState`, `state`, `until` and the alarm that caused it in `detail`) or `vdcm` (a device on the path became WARNING, ALARM or UNKNOWN); `failover` `failover` or `switch_back`; `maintenance` `started`, `ended`; `config_change`, `ack`, `notification` as recorded in `event`. `source` is `state_interval`, `alarm_event`, `incident`, `event`, `path` (a failover derived from two stored versions of the service path) or `maintenance_window`. `bands` classify every second of the range as `OK`, `WARNING`, `ALARM`, `UNKNOWN`, `MAINTENANCE` or `UNMONITORED` (the monitor was not computing health, or the service had no recorded state), for the health strip. `collectingSince` is when the history of this service starts and is `null` when nothing is recorded. `notes` say which source could not be read.

`GET /services/{id}/availability?bucket=day` (only `day`) returns `{serviceId, from, to, bucket, days:[{day, availability, hasData, okSeconds, warningSeconds, alarmSeconds, unknownSeconds, maintenanceSeconds, unmonitoredSeconds, outages, longestOutageSeconds, mttrSeconds, failovers, erroredSeconds, rolled}], summary, collectingSince, notes}`. `days` come from `kpi_daily` when the row was written after the day ended (`rolled: true`) and from the state history otherwise; days cut at UTC midnight. `summary` is the report row of §3.11 for the whole range. `erroredSeconds` is always `null`: it is not computed.

#### Protection view (`redundancy` on every service summary; `internal/path/protection_view.go`, `internal/query/redundancy.go`)

Additive and optional: a service summary of `GET /services` (items, and the `services` of a channel group) and `GET /services/{id}` (`service`) may carry `redundancy`, built in **model groups only** from the live path the Path tab serves (`path.Store.Protections`: the live cache within `FreshFor`, else computed in chunks; no call to a device; the health, alarms and `protected` of the service are not touched). Absent in any other model, for a service without a path, or when the server has no path store: a client then renders as before. `protected` keeps its meaning (the service runs on a backup that the owner rules call abnormal: Revertive, Mixed on its fallback leg, or no healthy standby left; a switched alternate never).

```
redundancy: {
  status:  "protected" | "degraded" | "lost" | "unknown" | "none",
  backups: 2,                      // standby devices + backup legs of the deepest group (not counted twice per device)
  onAir:   "main" | "backup" | "alternate" | "unknown",   // absent when status is "none", and for a service whose only protection is its URL group
  by:      ["MUX 01: backup input 233.33.1.2:50000"],      // what carries, only on a backup
  mode:    "NonRevertive",         // switch mode of the group that is on a backup, as the device says
  urls:    { configured: 4, of: 4 },   // only when the service has an input_url group (alone or next to other layers)
  layers:  [{ kind: "device"|"group"|"merge", level?, backups, status, onAir, mode? }],
  devices: [{ id, name, role: "main"|"backup", carrying, input?: "main"|"backup"|"alternate"|"unknown", health, reachable,
              status?, legs?: [{ label?, role, index, health: "ok"|"degraded"|"lost"|"unknown"|"n/a", carrying }] }]
}
```

- *Three separate statements, never one word.* `status` is whether a backup can take over; `onAir` is which side carries now; `devices[]` is what each device says for itself. A device that holds a leg or sits in an HA stage has its own role (hop leg), `carrying` (the failover rule of `path.carryingHops`: a hot standby next to a carrying main is not carrying), the input it takes and its own hop health. MUX 01 can be main and on air on its backup input while MUX 02 is a standby that has a warning; neither moves the other.
- *status.* A layer is a standby device (an HA stage with a hop on the backup leg: usable when reachable, not ALARM and not having lost every input of its groups) or a group with at least one `backup` leg (a `merge` group with two legs counts its partner; a group of alternates only is program switching, not protection). `protected`: every layer has a backup that can take over (being on a backup does not change it); `degraded`: a standby leg is lost or degraded (`backupIssue`), the group is `redundancy_lost` or `carrying_lost`, or the standby device cannot be relied on; `lost`: `both_lost`; `unknown`: no state could be evaluated (never shown as protected); `none`: no layer (the server looked: `layers` and `devices` are `[]`). Only devices that carry speak for the service's `status` and `onAir`; a standby device's own group is on its own entry in `devices`.
- *HTTP URL redundancy (`input_url`) is passive.* An ABR2TS HTTP source with `backupUrl`, `secondaryMainUrl` or `secondaryBackupUrl` has an `input_url` group, but the device does not say which URL is in use and every URL leg is the same Source, so the monitor claims nothing about carrying, standby or on air for it and never raises a redundancy alarm for it (the group has no `state`, every leg has `active: false`, and the `redundancy_*` and `running_on_backup` alarms an earlier version raised for it resolve). Its legs only list the URLs that are configured (only a URL that is set and not a duplicate of an earlier one is a leg; at most four; none when fewer than two are distinct), each leg's `name` being the URL with user information dropped, the fragment cut and every query value masked (`?token=***&sig=***`); the `url` attribute of the source is masked the same way. `redundancy.urls` says how many distinct URLs the group holds, of four. The group never feeds `onAir`, `by`, `mode`, `status` or `backups` of a service that has any other layer (an HA standby device, an `input_ts`, merge, service-alternate or output-alternate group): those come from the other layers only. A service whose only layer is the URL group is `protected` with `backups: 3` when all four URLs are set and distinct, and `none` with `backups: 0` otherwise; it has no `onAir` (the chip is not shown) and no `by`. Its `layers` entry (`kind: "group"`, `level: "input_url"`, `backups: 0`, `status: "none"`, `onAir: "unknown"`) is passive: it means "no statement", not an unknown state.
- *Merged service.* `path.MergeProtection` folds the members: the worst status, `backup` when any member is on one (a member with no `onAir` takes the first `onAir` that a later member has), the devices of every member once, the first `urls` that a member has; members with status `none` are left out when another member has a backup.
- *Cost.* One `Protections` call per page of the list, only in model groups, one computation per cold service per 10 s.

#### Merged service (implemented in `internal/servicegroup`, `internal/query/merged.go`)

Services that read the **same input service** are one service to the operator (a decoder and a loop-through gateway of one program go through different processing stages), so lists and pages show one entry. The rule:

- **Group.** A connected component of live services (`retired_at IS NULL`) linked by a shared `input_service` entity (not removed, member role other than `receiver` and `leg`), transitive. A member with role `receiver` does not link, and neither does a member with role `leg` (a standby input of another service's redundancy group: an alternate programme whose carried input is a leg of the main stays a service of its own, related to the main by `relations`, and the merged name never comes from it); two services that merely share a source TS (kind `source`) do not link (a multiplex source carries different programs). Computed on request from `service_member`, `entity` and `service`: nothing is stored, nothing is migrated, and a discovery that changes the members joins or splits a group at once.
- **Group id.** The smallest member service id (text order). It is a real service id, so every `/services/{id}/...` endpoint accepts it, and every member id resolves to the same group. The canonical URL is `/services/<group id>`; the group id moves when its smallest member leaves or a smaller one joins, and the old ids stay valid (as members, or, after a split, as services of their own).
- **Name.** The identity of a merged service is its **main** service. Members that are the main service of redundancy groups (they carry, with a role other than `receiver` and `leg`, the owner entity of a stored `redundancy_group`; `servicegroup.HoldsGroupsSQL`) name it when there are any: among them the most frequent name (compared without regard to case and surrounding space), a tie to the smallest name in byte order, the spelling most of those members use (among equals one without surrounding space, then the smallest in byte order; never the spelling of the smallest id, which differs between installations). With no such member the same rule runs over all members (as before). The other names of all members are in `names`. A name an operator set is the stored name of its service and is never re-derived, so it wins as before. The SQL of the list (`nk`, used for ordering and the channel key) applies the same rule.
- **Name of a service with a backup (derived names).** A derived service name never follows the carrying leg. A device renames the output service to the name of the service on air when a backup input takes over (guide p.1003), so `service.Build` (groups model) does not name a service after an output service whose name only a leg input carries (`nameOf`, `legOnlyNames`): the processing service, else another output name, else the main input names it, whichever leg is on air. Nothing changes without legs (legacy model) or when the names are the same.
- **Health.** The worst of the members' own health (`ALARM`, `WARNING`, `UNKNOWN`, `MAINTENANCE`, `OK`), `healthSince` the earliest start among the members at that health, `alarmCount` the sum, `worstIssue` the most severe then oldest, `functions`, `vdcms`, `tags`, `deviceTags`, `notes` the unions, `protected` any member. The per-member health is in `members` / `healthCounts`.
- **Services stay separate in the data**: ids, alarms, incidents (correlation), tags (written on every member, §3.5b), history, SLA and reports remain per service. What is *attached* to a service (below) stays stored against one real service id.

**Attached to a merged service: "applies to all members".** A maintenance window, a silence, an alarm mask on a service, and a purge of services that name a service stand for the **whole merged service** of that service: they apply to every live member service, not to one. The pickers list the normal `GET /services` rows (merged services, with `memberCount`) and show them as `Halcyon Channel · 2 services`; picking one stores the id of the row (its canonical id).

- *Mechanism: expansion at evaluation time on the server, one rule for all consumers.* The stored value is not changed or multiplied: a window keeps `scope.serviceIds` as sent, a silence keeps `matcher.serviceId`, a mask keeps `scope.serviceId`; there is no migration, and a client never fans an id out into one object per member. Whenever the thing is evaluated the server reads the current groups (`servicegroup.Load`, one small query) and widens the id with `servicegroup.Groups.Expand` / `Members` / `Covers`. Where it happens: the notifier (`notify.Suppressors.Check`: `Scope.Expanded` for windows, `SilenceMatcher.MatchesIn` for silences; the groups are read with the windows and silences of each cycle), the health updater (`maintenance.Store.CoveredServices`, which sets MAINTENANCE), the SLA maintenance spans (`sla.PGMaintenance.Spans`), the mask cache and the mask preview/closure (`mask.PGGraph.ServiceMembers`, which returns the entities of all members), and the purge resolver (`retention.PurgeService.Resolve`).
- *Notification rules* have no per-service scope (they match on `serviceTags`, device, HA group, category, severity and name); nothing changes for them. A rule that matches a tag matches the services that carry it, merged or not.
- *The matching rules do not change otherwise.* A window still covers an alarm when its vDCM is covered or every service the alarm affects is covered (an alarm that also affects a service outside the group is not muted by a window on the group; a silence matches when the alarm affects any service of the group, as before for one service).
- *Membership changes after the object was saved.* The object follows the **current** group of the id it stores. A service that joined the group is covered from the next evaluation; a service that left the group is no longer covered, unless its own id is the stored one (an id always stands for itself); a stored id of a **retired** or unknown service resolves to itself alone (its former partners are not covered by it), exactly as a retired id opens its own page; a service retired by a **merge** (`forwarded_to`) forwards what names it: masks, silences and maintenance windows are re-pointed to the service it was merged into, in the transaction that retires it, with an audit entry `service.forward` (ARCHITECTURE §7.5). The group id is the smallest member id, so the stored id may be a former group id: it still resolves, as a member or, after a split, as a service of its own. The delay is the cache of the consumer: the notifier and the health updater read the groups at every cycle, the mask cache re-expands a scope every 30 seconds (`mask.DefaultExpandEvery`), a purge reads them at the preview and again when it is confirmed.
- *Names.* Wherever a stored service is shown (`labels` of windows and silences, `scopeRefs` of masks, `scope.requested` of a purge) the name is the **merged name** by the name rule above, with the member count (`memberCount`; 1 when the service stands alone). A retired service, or one that is no longer in a group, is shown by its own name with a count of 1.
- *Masks on a source (`scope.kind` `source`)* store the entity, not a service. An entity belongs to one member (a decoder's output) or to all (the shared input); the scope is that entity, everything correlated to it, and all live members of every service the entity or a correlated one belongs to. So a source mask on the shared input covers the entities of all members, and one on an entity of one member covers that member's entities (and what it is correlated to), not the other member's private entities. The mask dialog lists the sources of all members of the chosen merged service, each tagged with the service that owns it (`shared by all 2 services` for the shared input). The service scope is the right choice for "this whole merged service".

Endpoints that take a service id answer for the whole merged service when the id belongs to one (the same id of any member works): `/services/{id}` (above), `/issues`, `/shared-path`, `/thumbnails` (the positions of all members, each entity once; a picture of a position of any member), `/metrics` and `POST /metrics/query` with `subject.serviceId` (the blocks of all members, each once), `/timeline` (the items of all members, each once, health changes marked with `serviceId` and `service`; the band is the worst member at each moment), `/alarm-timeline`, `/actions` (the actions of all members, each action once, each with the `serviceId` of the member that owns it; run an action through that service's URL, or through any member id, the server finds the owner). `GET /alarms?serviceId=`, `GET /incidents?serviceId=` and the bulk acknowledge by the same filter widen the id to all members. `GET /services/{id}/availability` and the reports stay per service (an SLA is the service's own). `GET /overview` counts and lists merged services and groups them by incident under the incident of the worst member; `GET /search` shows one hit for the members of a group (with the group id and its worst health; `total` is then an upper bound).

#### Backup service relations (implemented in `internal/query/relations.go`, `internal/service/relations.go`; docs/PROPOSAL_BACKUP_SERVICE.md)

A backup does not have to carry the programme of its main: a device can take a different service as the TS backup of an input (`ts_backup` edge, one device; the lab shape is an xCoder that takes Jackpot as the backup of FIESTA). Both stay services of their own and two rows of the list (they never merge); the relation between them is **derived at read time from the edge and the service members and is never stored**. When the backup carries the same programme as the main it is part of the main's own path and there is **no relation** (`relations: []`).

`relations` is always an array, seen from the service the response is about (S). Each entry:

| Field | Type | Meaning |
|---|---|---|
| `kind` | string | `backed_up_by`: S is protected and the entry describes its **backup** service. `backup_of`: S is the backup and the entry describes the **main** (protected) service. The set of kinds is **generic**: a later relation between services (a slate, a regional variant) adds a value, so a client treats an unknown `kind` as a plain related service. |
| `serviceId`, `name` | string | The **other** service, as its own service (a merged service is not collapsed: the id is that service's own id, which opens its merged page like any member id). |
| `health` | string | The other service's own health (`OK`, `WARNING`, `ALARM`, `UNKNOWN`, `MAINTENANCE`). Informational: it never changes S's health. |
| `alarmCount` | integer | The other service's open alarms, counted as in the service summaries (`open`, `flapping`, `clearing`). |
| `worstIssue` | `{name, severity, category}`, optional | The other service's worst open alarm (most severe, then oldest); absent when it has none. |
| `active` | boolean | The device takes the backup input now (the edge's `active` flag). |
| `index` | integer | The backup index (1 is the first backup); several backups of one main are ordered by it. |
| `via` | `{entityId, vdcmId, vdcmName, label}` | The backup input the relation goes through: the entity (a `source`), its device and its display label. |

While the backup is **active** the alarms of the backup service's chain that the incident engine derived for the main (impact `service` without a `service_member`, ARCHITECTURE §5.5) are also the main's own: its summary `alarmCount` and `worstIssue`, its Issues and Alarms lists (`serviceId`), the free-text search of `GET /alarms` (`q` matches the names of the derived services too), `GET /alarm-timeline` for the service and the alarm items of `GET /services/{id}/timeline` include them, each alarm once. The `alarmCount` and `worstIssue` of an entry of `relations` stay member-based (the other service's own alarms).

Entries are ordered by `index`, then by name. One backup that serves two mains has one entry (`backup_of`) per main; a main with two backups has two (`backed_up_by`). Twin edges on both devices of an HA pair give one entry per (service, other service, index), the active one when only one is. A retired service has no relations and is no relation of another. For a merged service the relations are those of its member services, each other service shown as its own entry. Only one level is derived (no transitive closure), so a service that is both a backup and a main shows both directions.


#### Redundancy actions: `/actions` (implemented in `internal/actions`)

`GET /services/{id}/actions` (operator and up) answers `{serviceId, pathVersion, computedAt, liveAt?, canExecute, items, total}` (every item carries `serviceId`, the service whose plan it came from; for a merged service the items of all members, each action once); `canExecute` is true for engineers and admins, so the UI can show the list read-only to operators. An item:

```json
{ "id": "act_9f2c04a1b7d3e5c8", "kind": "activate_input", "level": "input",
  "title": "Use input 233.32.1.8:50000 on MUX 01",
  "description": "On MUX 01, input IN 233.32.1.8:50000 will carry the TS group of IN 233.32.1.8:50000 (main input) instead of IN 233.33.1.2:50000.",
  "vdcmId": "...", "vdcmName": "MUX 01", "entity": { "entityId": "...", "kind": "source", "label": "IN 233.32.1.8:50000" },
  "from": { "role": "backup", "label": "IN 233.33.1.2:50000", "entityId": "..." },
  "to":   { "role": "main",   "label": "IN 233.32.1.8:50000", "entityId": "..." },
  "currentlyActive": false, "hopLeg": "main", "hopActive": true,
  "available": true, "warnings": [] }
```

`kind` is `activate_input` (the active TS of a source with TS backup; `level: input`), `switch_leg` (the input that feeds an output service, `level: output`; or the hand-over to the other device of a main/backup pair, `level: device`) or `switch_processing` (the input that feeds a processing service, `level: processing`). `from` is the leg that carries the service now and `to` the leg the action activates, each with a `role` of `main`, `backup` or `alternate`. `id` is stable: it is derived from the device, the owner and the target, not from the current state, so it survives a switch. An action that cannot run has `available: false`, a machine-readable `reasonCode` and a `reason`: `device_unreachable` (the hop is not reachable or the REST API is not `up`), `device_disabled`, `no_privileged_credential` (switching needs the vDCM's privileged "Rest user" credential; the read account is read-only on the device), `already_active`, `ambiguous` (the same input is more than one leg of the service on the device), `active_active` (the device is one of an `active_active` pair: both devices carry the service, so there is no active leg to hand over; the device-level actions of such a pair carry it, and every action of a device of the pair has `haMode: "active_active"`) or `not_supported`. The device-level hand-over of a pair that is not `active_active` is always `not_supported`: the vDCM API documentation names `backup.currentActivation` but does not say what writing it does to the pair, and the monitor does not guess a payload that can take a service off air. `warnings` carry cautions, for example a TS backup mode other than `NonRevertive`, where the device may switch back by itself. **Which leg carries.** In the groups model `currentlyActive`, `from`, the `available` buttons and the `already_active` note come from the live state of the redundancy groups of the path, the same state the header of the Path tab reads (`path.LiveCarry`: the REST statement and the in-backup gauge, judged for freshness), not from the in-device edge of the last inventory, which can be up to 5 minutes old. After a switch the list therefore shows the new input ACTIVE and not clickable and the other one clickable ("Use input ... on ...") within the seconds the state takes to read. `activeBasis` on an item says where its answer came from: `rest` or `gauge` (the live state, consistent with the header), `edge` (the inventory's edge: the switch has no live group, or the live state does not name every leg of it; may lag by one inventory interval; a client may show it as unconfirmed). `liveAt` is the moment of the live state the list was planned from (the `liveAt` of the path; absent in the legacy model and when no live graph was available). Both fields are additive. The switch of a leg is followed by an immediate read of the device's redundancy state, a recomputation of the stored path of the service (a new version when the carrying leg changed) and a request for the other paths and for a new inventory, all before the `POST` answers, so the list requested right after it is current; the device is read again when an action is run.

`POST /services/{id}/actions/{actionId}` (engineer and up) takes `{confirm, reason, via, dryRun}`: `reason` is optional (at most 500 characters, an empty one is not recorded; the web UI asks for none), `via` is optional and says where the request came from (`path` for the switch on the path diagram, `panel` for the Redundancy actions panel; absent means a direct API call and is recorded as `api`; any other value is `422`), `confirm` must be `true` unless `dryRun` is set. A dry run needs neither reason nor `via`. Engineers, not operators: a switch changes what is on air and raises alarms of its own, so it is stricter than the operator's silences and maintenance windows, and looser than the admin-only remediation of alarm settings (§3.10), which rewrites device configuration. The request is re-validated against the current path; an action that is no longer offered is `404`, one that is offered but not available is `409` with the reason code in `errors[0].code`, an invalid body `422`, and a second action on the same service or on the same device while one is running `409`. Then the device is read with the privileged credential, the target is looked up in what the device reports now (nothing is sent when it is active already), the switch is sent and the device is read again, up to six times one second apart, because it answers `202 Accepted`. Answer `200`:

```json
{ "status": "done", "dryRun": false, "changed": true, "message": "The device now shows IN 233.32.1.8:50000 as the active input.",
  "action": { "...": "the item as listed" },
  "before": { "active": { "role": "backup", "label": "IN 233.33.1.2:50000" }, "legs": [ ... ], "detail": "activeBackupTS=1, mode=NonRevertive" },
  "after":  { "active": { "role": "main", "label": "IN 233.32.1.8:50000" }, "legs": [ ... ], "detail": "activeBackupTS=0, mode=NonRevertive" },
  "payload": "{\"sourcesBackupSettings\":[{...}]}", "warnings": [], "at": "..." }
```

`status` is `done` (the device shows the requested state, also when it was there already and nothing was sent: `changed: false`), `failed` (the device refused or could not be reached, or no longer lists the target; `message` says which) or `unverified` (the request was accepted but the device did not show the new state while it was read back; check the device). A dry run reads and plans but sends nothing, is not audited and does not need `confirm`. Every real execution, whatever its status, writes an audit entry `redundancy.switch` (target: the service ID) whose `before` holds the service, device, action, `from`, `to`, `via`, the reason (only when one was given) and the state read first, and whose `after` holds the status, the message, the payload and the state read last; credentials are never part of it. After a sent request the collector is asked to read the device's inventory again so that the stored path follows. The alarms the switch itself raises are normal and are not suppressed.

The device calls are listed in §7.3. Redundancy actions are available only for vDCMs that have a privileged credential stored; the bodies follow the vDCM API documentation and have been exercised against fakes only.


### 3.4 Incidents and alarms

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/incidents` | V | Every item carries `deviceTags: [string]` (as in the detail below; computed for the whole page in one query). Filters: `state`, `severity`, `vdcmId`, `serviceId`, `acknowledged`, `deviceTag` (repeatable, §3.5a), `from`, `to`, `q`. `from`/`to` (RFC 3339, either or both, inclusive): the incident was open at any time in the range (`opened_at <= to` and not resolved before `from`; an unresolved incident counts as still going); `from` after `to` is a 400. `q` (and `qWord`, `qRegex`: *Text match modes*): words separated by spaces, all of which must match (case-insensitive substring by default, `%` and `_` are ordinary characters) the title, the root-cause alarm (name, subject, identity key, PID, channel id, TS address), its entity (label, software reference), its vDCM (name, device name, host) or a service the incident affects (name, channel id); at most 120 characters, the first 8 words count |
| GET | `/incidents/{id}` | V | Incident with root alarm, consequential alarms grouped by hop, timeline, stored thumbnails, notifications sent, and `deviceTags: [string]` (the tags of the root alarm's device and of the devices of every service the incident affects: de-duplicated without regard to case and sorted; `[]` when none has a tag) |
| GET | `/incidents/{id}/services` | V | Affected services |
| POST | `/incidents/{id}/ack` | O | `{comment?}`; acknowledges the incident and its alarms |
| DELETE | `/incidents/{id}/ack` | O | Un-acknowledge |
| POST | `/incidents/{id}/comments` | O | Add a comment |
| POST | `/incidents/ack` | O | Bulk: `{ids: [...], comment?}` (1 to 200); one comment for all; answers what became of every id (see *Bulk acknowledge* below) |
| POST | `/incidents/ack-matching` | O | Acknowledge every open incident a filter matches now: `{filter, dryRun?, expectedCount?, confirm?, comment?}` (see *Bulk acknowledge*) |
| GET | `/alarms` | V | Raw and monitor alarms. Filters: `deviceTag` (repeatable, §3.5a; the alarm's device carries any of the tags), `state`, `origin`, `severity`, `category`, `vdcmId`, `serviceId`, `entityId`, `incidentId`, `role` (`root`, `consequential`, `standalone`), `impact` (`service`, `redundancy`, `receiver`, `none`), `acknowledged` (`true`/`false`), `suppressed=true`, `name`, `bound` (`true`/`false`), `from`, `to`, `q`. `from`/`to` (RFC 3339, either or both, inclusive): the alarm was open at any time in the range, that is `opened_at <= to` and (`cleared_at` is null or `cleared_at >= from`); an alarm that is still open is in every range that begins after it opened. This replaces the earlier meaning of `from` (opened at or after); `from` after `to` is a 400. `q` (and `qWord`, `qRegex`: *Text match modes*): words separated by spaces, all of which must match (case-insensitive substring by default; `%` and `_` are ordinary characters) the alarm name, subject, identity key, the PID, channel id, TS address, source IP or port IP of the measure detail, the vDCM (name, device name, host), the bound entity (label, software reference, channel id, TS address, network address) or a service of that entity (name, channel id); at most 120 characters, the first 8 words count, and a search that runs longer than 15 s is cancelled (500). The same filters are accepted by `POST /alarms/ack-matching` and `/incidents/ack-matching`. `state`: `open` (default: `open`, `flapping` and `clearing`, the alarms that count), `soaking` (raised on the vDCM, not confirmed yet), `flapping`, `clearing`, `cleared` (without the occurrences that ended inside their raise soak unless `suppressed=true`) or `all` |
| GET | `/alarms/{id}` | V | Alarm with event history, comments and raw payload; `subject.endpoint` (`NetEndpoint`, §2) in `alarm` and in every alarm of a list when the subject is an SRT, RIST or Zixi input or output (also `root.subject.endpoint` of an incident); `deviceTags: [string]` (the tags of the alarm's device, sorted, `[]` without any) is at the top level and in `alarm` (every alarm in a list carries it too) |
| POST | `/alarms/{id}/ack` | O | `{comment?}`; acknowledges one alarm (`409` when it has cleared) |
| DELETE | `/alarms/{id}/ack` | O | Un-acknowledge (`409` when it is not acknowledged) |
| DELETE | `/alarms/{id}` | E | Delete one alarm in any state, open or not: `?reraise=hold` (default) or `allow`. See *Deleting an alarm* below |
| GET | `/alarms/{id}/comments` | V | Comments, oldest first |
| POST | `/alarms/{id}/comments` | O | `{text}` (1 to 4000 characters); `201` with the comment |
| POST | `/alarms/ack` | O | Bulk: `{ids: [...], comment?}` (1 to 200); same answer as `/incidents/ack` (an ended alarm is `ended`) |
| POST | `/alarms/ack-matching` | O | As `/incidents/ack-matching`, for the alarms `GET /alarms` filters |
| POST | `/alarms/delete` | E | Bulk delete: `{ids: [...], reraise?: "hold"\|"allow"}` (1 to 200); each alarm exactly as `DELETE /alarms/{id}`, answer `{results, counts}`. See *Deleting several alarms* below |

`GET /incidents` answers `open` and `acknowledged` incidents by default (`state=open`); `state` can also be `acknowledged`, `resolved` or `all`. Sorted: unresolved first, then severity, then newest. Each item carries up to five affected services; `GET /incidents/{id}` carries all of them, plus `rootAlarm`, `consequential` (the other alarms, grouped by vDCM: `[{vdcmId, vdcmName, alarms}]`), `timeline` (incident events, alarm state changes without the individual flap cycles, comments) and `comments`. `POST /incidents/{id}/comments` takes `{text}`. Thumbnails and notifications are not part of the detail yet.

**Bulk acknowledge** (implemented in `internal/query/ackbulk.go`). `POST /incidents/ack` and `POST /alarms/ack` take `{ids, comment?}` with 1 to 200 ids (`422` otherwise; repeated ids are folded) and one comment (at most 4000 characters) that is applied to every item that gets acknowledged. The answer is `{results: [{id, status, message?}], counts: {requested, acknowledged, alreadyAcknowledged, ended, notFound}, acknowledged: [ids], alreadyAcknowledged: [ids], skipped: [ids]}` with one result per id. `status` is `acknowledged`; `already_acknowledged` (left as it was: the first acknowledger, time and comment stay, and no second comment is written; an acknowledgement that went stale because the incident escalated is not "already" and is renewed); `ended` (a resolved incident, a cleared alarm); or `not_found` (unknown or malformed id). `skipped` holds the `ended` and `not_found` ids (the first version of the endpoint answered only `acknowledged` and `skipped`). The request is one transaction: the things that cannot be acknowledged are reported, not errors, and never undo the others; a database error rolls the whole request back (`500`, nothing acknowledged) and the request can simply be repeated, because a replay only reports `already_acknowledged`. It writes **one** audit record, `incident.ack_bulk` or `alarm.ack_bulk`, whose `after` holds the comment, the counts and the ids by outcome; each acknowledged incident also gets its own `ack` event on its timeline, each alarm an `ack` event in its history. Acknowledging an incident acknowledges its active alarms, as for a single one.

`POST /incidents/ack-matching` and `POST /alarms/ack-matching` acknowledge what a filter matches *now*, evaluated by the server, never a list the browser holds. `filter` is an object of the query parameters of `GET /incidents` (`state`, `severity`, `vdcmId`, `serviceId`, `acknowledged`, `from`, `to`, `q`, `qWord`, `qRegex`, `deviceTag`) or `GET /alarms` (`state`, `suppressed`, `incidentId`, `role`, `impact`, `acknowledged`, `severity`, `category`, `vdcmId`, `entityId`, `name`, `serviceId`, `bound`, `deviceTag`, `from`, `to`, `q`, `qWord`, `qRegex`), each with a list of values (`{"severity": ["critical"], "vdcmId": ["..."]}`; the device tag filter is `"deviceTag": ["Lab", "none"]`, a JSON array of strings with the same meaning as the repeated query parameter, `none` being the untagged devices, an unknown tag matching nothing); an unknown key or an invalid value is `422`. Only what an acknowledge can still change matches: open incidents (and those whose acknowledgement went stale), alarms that count or soak and have no acknowledgement. Two steps: with `dryRun: true` the answer is `{matching, limit: 1000, tooMany, confirmPhrase: "ACK <matching>", sample: [{id, title}]}` (up to five) and nothing is written. The real call must send `expectedCount` (the preview's `matching`) and `confirm` (exactly `ACK <expectedCount>`, which the UI makes the operator type); a missing or wrong value is `422`. The server then evaluates the filter again inside the transaction that locks what it finds: if the count is not `expectedCount` the answer is `409` with `matching` (the set changed since the preview: look again), more than 1000 matches is refused with `422` (narrow the filters). On success the answer has the shape of the bulk answer plus `matching`, and one audit record `incident.ack_matching` or `alarm.ack_matching` with the filter, the typed phrase, the counts and the ids.

**Deleting an alarm** (`DELETE /alarms/{id}`, engineer; implemented in `internal/query/alarmdelete.go`). An engineer removes one alarm in any state, `open` and `soaking` included, with no reason asked. It is an operator's decision about one row, not the clean-up of history (which never touches an open alarm, §8.3 of the architecture document). It deletes, in one transaction, the alarm with its events, comments and acknowledgement, its impact on services, its place in an incident and the notifications still waiting for it; the delivery log of messages already sent stays, and so does the incident, which the alarm engine recomputes on its next pass (three seconds): an incident that loses its last alarm resolves, one that keeps others elects a new root. The answer is `200 {id, deleted: true, held, wasState, incidentId}`; `404` for an unknown or already deleted alarm, `422` for a `reraise` other than `hold` or `allow`, `403` below engineer. The audit log gets `alarm.delete` with a copy of the deleted alarm (name, device, identity, state, severity, opening time, incident, whether it was acknowledged) and `{reraise, held}`.

A device that still reports the condition would bring the alarm back at the next poll, as a new alarm with new notifications. `reraise=hold` (the default) prevents that for an alarm that is `soaking`, `open` or `flapping`: the delete leaves a *dismissal* (table `alarm_dismissal`, one row per device, origin and identity), and while it exists the ingestion raises nothing for that identity on that device (`ReconcileOpen`, `ApplyHistory` and the monitor's own conditions all honour it). The dismissal ends by itself when the condition ends: a clear message from the device, or the condition missing from two complete reads in a row (the rule that clears an alarm); the next occurrence is a new alarm as usual. While it holds, the condition is invisible: no alarm, no impact on the service, no incident. `reraise=allow` leaves nothing behind, and the alarm returns at the next poll if the condition holds. A `cleared` or `clearing` alarm needs no dismissal (`held` is `false`). Deleting the device deletes its dismissals.

**Deleting several alarms** (`POST /alarms/delete`, engineer; implemented in `internal/query/alarmdeletebulk.go`). Body `{ids, reraise?}`: 1 to 200 ids (`422` otherwise; repeated ids, also in a different letter case, are folded; the limit counts the ids as sent) and `reraise` `hold` (the default) or `allow` (`422` for anything else; `403` below engineer). Every id gets exactly the single delete above, by the same code (`deleteOneAlarm`): any state, the same cascades, the same dismissal for a `soaking`, `open` or `flapping` alarm when `reraise` is `hold`. The difference is the transaction: each alarm has one of its own, so an alarm that fails to delete is rolled back alone and never blocks or undoes the others, and a malformed id is treated as the bulk acknowledge treats it, per item (here `notFound`), not as a `422`. The answer is always `200 {results: [{id, status, wasState?, held?, message?}], counts: {requested, deleted, notFound, errors, held}}`, one result per distinct id in the order sent: `status` is `deleted` (with `wasState`, the state the alarm was in, and `held`, whether a dismissal was left), `notFound` (unknown, malformed, or deleted by someone else meanwhile) or `error` (a database error; the alarm is untouched, `message` is generic and the request can be repeated for it); `requested` is the number of distinct ids and `held` counts the deleted alarms that were held. A replay reports what is gone as `notFound` and changes nothing else. The audit log gets one `alarm.delete` per deleted alarm, identical to the one a single call writes (copy of the alarm, `{reraise, held}`), and one summary `alarm.delete_bulk` (target `batch`, `after`: `{counts, ids, deleted, reraise, actor}`, `ids` being the distinct ids requested and `deleted` those deleted), written even when nothing was deleted. As after a single delete, nothing recomputes at once: the alarm engine recomputes the incidents (an incident that loses its last alarm resolves) and the service health on its next pass, for the whole batch together.

**Alarm states** (docs/ARCHITECTURE.md §8.3). The vDCM reports a raw condition (raised or cleared); the monitor turns it into `soaking` (held back for the raise soak of its class), `open`, `flapping` (toggling: one alarm with `flapCount`, kept until it has been stable for the hold-down), `clearing` (cleared on the device, held for the clear soak) and `cleared`. Service health, open counts, incidents and outbound events use `open`, `flapping` and `clearing` only; a `soaking` alarm counts nowhere. A flapping alarm warns, and only a critical service-affecting one puts a service in `ALARM`. Soak and flap parameters per alarm category are in the tables `alarm_class_policy` (defaults: `loss` raises at once and clears after 10 s; P1, AV and equipment 5 s / 15 s; P2, P3 and the rest 15 s / 15 s; 5 changes in 10 minutes make an alarm flap, 5 quiet minutes end it) and `alarm_policy` (per alarm ID or name; empty columns inherit the class). The activity feed (`/overview`) has one `alarm.raised` when an alarm opens, one `alarm.flapping` when it starts to toggle and one `alarm.cleared` at the end; a raise and its clear are two lines by design, each marked by its `kind`, and each alarm line carries `alarmId`, `pids` and a `text` of the form `PTS Error (PID 481) — Board 1, Port 1, TS 1` (the PID is left out of the parentheses when the subject text already names it), a clear ends with `(lasted 3 min 13 s)`.

**One alarm, raise to clear.** The vDCM reports a raise and a clear as two history messages with their own `number`s and no shared id; the monitor pairs them by the identity (`identityKey`) and stores **one** alarm row from the raise to the clear. That row is the alarm: it counts once in every list, total, graph and report, and its length is `durationSeconds` (`clearedAt - openedAt`), also when the whole alarm lasted a second or ended inside its raise soak (`suppressed`, a "blip": still one alarm, listed with `state=cleared&suppressed=true`, and one interval on the alarm timeline). `openedAt` and `clearedAt` are on one clock and in whole seconds: the device's `generationTime` converted with the device's UTC offset for a history message, the monitor's observation time cut to the second for what the monitor saw itself (an alarm first seen in the open set, an inferred clear, a device without a known offset); a time in the future is cut to now, and a clear is never dated before its raise or before the last change of the alarm (it is moved up to it; migration 00021 also enforces this in the database). `GET /alarms/{id}` has the event history: each `alarm_event` has `kind` (`soaking` and `raised` are the raise, `cleared` and `blip` the clear, `flap_start`/`flap_end`/`flap` the toggling) and, for events caused by a vDCM history message, `payload.messageNumber`. The `raised` event of an alarm that had to soak is written when the soak passes (`payload.soaked`); the alarm's own `openedAt` is the time the vDCM raised it.

**Impact and roles.** `impact` is `service` for an alarm on the active path of a service, `redundancy` for one on a standby leg or a redundancy alarm (the service stays `WARNING` and `PROTECTED`), `receiver` (additive) for one on a receive-only input of a service (an input that gets the service's stream and forwards none of it, see below), `none` for an entity that is on no service. `role` is `root` (root cause of its incident), `consequential` (explained by an upstream root within the 10 s window; loss, AV and equipment alarms only: quality alarms are never roots of loss alarms) or `standalone` (no incident). Acknowledging an incident acknowledges its active alarms and does not change health; an acknowledgement becomes `stale` when the incident escalates (higher severity, more services).

**Redundancy alarms** (implemented in `internal/redundancy`; ARCHITECTURE §7.4, §8.3, §9). Two monitor alarms (origin `monitor`, category `redundancy`, identity prefix `red|`, `alarm_event.source` `rule`) make the protection of a service visible. They go through `alarm.Monitor` like every other monitor alarm: two evaluations in a row (15 s apart) raise or clear them, masks remove them from the wanted conditions, notification rules and silences match them by name, category or entity as usual, and they are listed by `GET /alarms` and in the class policy row `redundancy` of `GET /alarm-policy`. They are computed on the engine role every 15 s from the stored service paths (`service_path.graph`) and the alarms and status gauges of the entities on them; a service whose path has no redundancy point gets none.

| Alarm | Severity | When | Bound to | Clears when |
|---|---|---|---|---|
| `redundancy_lost` | `warning` | A service runs on its primary path (its main input, its main device) and a configured standby is not healthy: a backup or alternate input that is not receiving (an open service-affecting alarm on it, `Input_TSLoss` on it, `Input_BULoss` on the primary input, its vDCM unreachable), a backup device of an HA pair or pool that is unreachable, not ready or has an alarm on its entities, or a pool with `spareTotal > 0` and no spare left | The standby entity (the backup input; for a device, the first output of the service on the standby device), on the standby's vDCM | The standby is healthy again, the service stops being on its primary path, or the service no longer has the standby (path change, service retired) |
| `running_on_backup` | `info` | A backup leg or backup input is the active one: an active hop on a backup leg, or an active input of role `backup`; the same condition as `service.protected` | The active backup input, or for a device the first output of the service on the active backup device, on that vDCM | The service is back on its primary path |
| `redundancy_degraded` | `warning` | Groups model only. A standby backup leg that is fed by another device's service (`upstream` `external`) has a degraded chain: its own input is fine, but the chain behind its sender (that programme's input, blocks and the output that feeds the leg) is in `WARNING`; not raised for a carrying leg, a merge leg, or while the group is `carrying_lost` or `both_lost`. Subject: "Backup degraded: <input> on <device> (programme "<name>") has a degraded feed chain ... (feed chain: <node> alarm ...)" | The standby leg's input, on its vDCM (key `red|degraded|<groupId>|<leg>[|<sub>]`) | The chain is `OK` again (30 s hold-down, then the usual two evaluations) |

One alarm exists per standby (or active backup) entity, however many services it carries; `detail` lists them: `{level: input|device|pool, standby: {vdcm, vdcmId, input?, entityId, ...} | activeHop: {vdcm, vdcmId, leg, input?, entityId}, primary: [...], reasons: [...], services: [{id, name}] (at most 25), serviceCount}`. `subject` says it in words and follows the detail while the alarm stays open. In the groups model `redundancy_lost` is also raised for a standby whose feed chain is in `ALARM` (owner rule "backup chain health"): the subject then starts "Backup lost:", names the leg, the programme and the failing block, the reasons are `feed chain: <node> <alarm>`, and `detail.standby` has `programme` and `feed` (`{nodes[{kind, entityId, vdcmId, vdcmName, label, sub?, health}], health, reasons?}`). The notification of these two alarms is titled "Backup lost" / "Backup degraded" and its Where line carries the subject. Chat channels show the place and a short form of the subject (the cause and the programme) instead; the full subject is the `detail` of the alarm in the webhook and in the Alertmanager annotations (see the notification channels below).

**Receive-only inputs (additive).** A device that gets the stream of a service but forwards none of it (its input service feeds no output) is attached to that service by the correlation engine (ARCHITECTURE §7.3 step 6a). In the API this shows as:

- `GET /services/{id}` `members`: the source and the matched input services of the receiving device with `role: "receiver"`. The service's `vdcms`, `devices`, member counts and the Services list therefore include the receiving devices; its `stages`, name, functions, anchor and the sending devices are unchanged. A service with receivers still counts as the same service (same ID) as before the receivers were attached.
- `GET /services/{id}/path`: a final stage with `receiveOnly: true` whose hops have `receiveOnly: true` ("Receive only", text "received, not forwarded"); inputs only. `receiversOmitted` says how many receiving sources the cap (16 per service) left out.
- Health: an alarm bound to a receive-only input has `impact: receiver` for that service. The service becomes `WARNING` at most, with or without a row in `alarm_impact` (health does not count an alarm on a receiver in full while the alarm engine has not looked at it), is not counted as an outage by the SLA, and does not turn `UNKNOWN` when the receiving device cannot be reached. The sending hops take no health from a receiver.
- Incidents: an alarm on a receiver that follows a loss upstream within the window is `consequential` and joins that incident (the affected service keeps the root's impact; an affected service whose only impact is the receiver's has `impact: receiver`); with no cause upstream it is `standalone` (no incident): the alarm is on the service's Alarms tab and the service is `WARNING`.
- Not counted for receivers: `protected`, `running_on_backup`, `redundancy_lost`, remediation actions, the failover figures of the SLA, maintenance coverage by device (a window on the sending device covers the service without the receiving one), and the merged service (a receiver does not link two services: only a shared input service does; the picture of a merged service shows only the anchor's receive-only stage).
- A receiver is attached only through a link with status `auto` or `pinned`. An `ambiguous` link (several unrelated candidate senders, `candidates` > 1), provisional or not, and a `rejected` link attach nothing; the input stays in no service until the review queue settles the link.

How they relate to health and incidents (no double counting): a service whose active path is already on the backup is `WARNING` through `protected`; `running_on_backup` is `info`, so it adds nothing to health, and it never opens an incident of its own (the failure that caused the switch has its own incident; the alarm still gets `alarm_impact` rows with impact `redundancy`). `redundancy_lost` is a `warning` with impact `redundancy`, so the service becomes `WARNING` (§8.5: "any other alarm with impact `redundancy`"; test INC-06) and the alarm opens an incident of severity `warning` whose affected services have impact `redundancy`. While a service runs on its backup no `redundancy_lost` is raised for the failed primary: its own alarms and `running_on_backup` report it. Not covered: the `redundancy` summary field of `ServiceSummary` is not computed, and a pool whose spare took over is reported as `running_on_backup` of the spare and `redundancy_lost` (no spare left) of the members still on their own devices.
| POST | `/silences` | O | Silence by matcher (`alarmName`, `entityId`, `serviceId`, `vdcmId`) for a duration, with reason |
| GET, DELETE | `/silences`, `/silences/{id}` | O | List, end early |

### 3.5 vDCMs, HA groups, onboarding

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/vdcms` | V | Filters: `health`, `haGroupId`, `tag` (repeatable, one request parameter per tag, values ORed, case-insensitive and trimmed; the Devices page filters by it), `q` (with `qWord`, `qRegex`: *Text match modes*; matches name, device name and management host), `product` (`vdcm`\|`meg`). The global `deviceTag` filter does not apply here: the list always shows every device |
| GET | `/device-tags` | V | Tags in use and how many devices carry each: `{"tags": [{"tag": "Lab", "devices": 8}, ...], "untagged": 0}` (§3.5a) |
| POST | `/vdcms` | E | Register. Body: name?, `mgmtHost`, ports, `tls`, `credentials.read`, `credentials.privileged?`, `ha?` (`{groupId?, role?}`, judged as a membership change: *HA membership* below), `tags` (free-form device tags, normalised: §3.5a), `product?` (`vdcm` default, `meg`) |
| POST | `/vdcms/test` | E | Test connection for an unsaved definition. Returns REST login result, role of the account, both metrics endpoints, device name, version, certificate fingerprint. The body is a definition with the credentials typed with it (`credentials.read` required); it cannot name a stored device (`deviceId` is an unknown field, `400`), so a stored credential is never tested against an address the caller supplies. Testing the stored credential is `POST /vdcms/{id}/test`, which uses the stored host and ports only |
| GET, PATCH, DELETE | `/vdcms/{id}` | V / E / E | Read, update (credentials are replaced only when supplied, **except** when the update retargets the device: see *Retargeting a device* below; `ha` is judged as a membership change, *HA membership* below), remove (soft: services retire, history is kept; the device leaves its HA group in the same transaction, the group stays with a vacancy) |
| POST | `/vdcms/{id}/test` | E | Test the stored definition |
| POST | `/vdcms/{id}/discover` | E | Trigger discovery → `202` with job |
| GET | `/vdcms/{id}/health` | V | Host summary: CPU, memory, load, disks, temperatures, time sync, licences, app status |
| GET | `/vdcms/{id}/interfaces` | V | Interfaces with state and counters |
| GET | `/vdcms/{id}/processes` | V | Process table with restart detection |
| GET | `/vdcms/{id}/licences` | V | Licence status: state, expiry, licensed functions (see *vDCM health endpoints* below) |
| GET | `/vdcms/{id}/application` | V | The device's own status: node, Xgress and vMFP, data ports, CA proxies, packager flags, processing services and packagers |
| GET | `/vdcms/export.xlsx` | V | The registry as an Excel workbook (sheet `Devices` plus a `Read me` sheet). Takes the filters of `GET /vdcms` (`health`, `haGroupId`, `tag`, `q`, `product`). Never contains a password; see *Device list in Excel* below |
| GET | `/vdcms/import-template.xlsx` | V | The empty import file: header, one example row, drop-downs and port checks |
| POST | `/vdcms/import` | A | Import an `.xlsx` or `.csv` file (multipart field `file`): dry run by default, `dryRun=false&confirm=true` applies it in one transaction |
| GET | `/vdcms/{id}/entities` | V | Discovered entities, filter by `kind` |
| GET | `/vdcms/{id}/services` | V | Services with a hop on this vDCM |
| GET | `/vdcms/{id}/metrics` | V | Metric catalogue for host and application metrics, with the vDCM-level `sections` and `panels` (§3.8) |
| GET | `/vdcms/{id}/alarm-timeline` | V | The same for the alarms of one vDCM, including node alarms (§3.8, *Alarm timeline*) |
| GET | `/ha-groups` | V | Groups with members, roles, activation state, spare count, `mode`, the `modeHint` (see *HA group mode*) and `warnings` (see *HA membership*) |
| POST, PATCH, DELETE | `/ha-groups`, `/ha-groups/{id}` | E | Create pair or pool; set members, roles and, for a pair, the `mode` (see *HA group mode*, *HA membership*). The group dialog is the one place that edits membership |
| GET | `/ha-groups/suggestions` | E | **Detected, not confirmed**: pairs and pools the monitor proposes from what the devices themselves report (both must agree) or from declared roles without a group, each with its evidence (see *HA detection*). Overlapping outputs are evidence only, never a reason on their own. Dismissed suggestions are not listed |
| POST | `/ha-groups/suggestions/{id}/confirm` | E | One call turns a suggestion into a real group (`201`, the group; see *HA detection*) |
| POST | `/ha-groups/suggestions/{id}/dismiss` | E | "Not a pair": the suggestion is never proposed again until restored. Body `{note?}` (see *HA detection*) |
| GET | `/ha-groups/suggestions/dismissed` | E | The dismissed suggestions |
| DELETE | `/ha-groups/suggestions/dismissed/{id}` | E | Restore (undo) a dismissal: `204` |
| POST | `/imports` | E | Upload `.xlsx` (multipart) → `201` with import job |
| GET | `/imports/{id}` | E | Rows with validation result, test result, status |
| PATCH | `/imports/{id}/rows/{n}` | E | Fix a cell, include or exclude a row, set HA group |
| POST | `/imports/{id}/test` | E | Test connectivity of all included rows (asynchronous) |
| POST | `/imports/{id}/commit` | E | Create the vDCMs; returns created, skipped, failed |
| GET | `/imports/template.xlsx` | E | Template file |

**vDCM health endpoints** (`internal/health`; M3-03, M3-07). All five are viewer reads and answer `404` only for an unknown vDCM. A vDCM that has not been scraped yet answers `200` with `observedAt: null`, empty lists and `host: null`, never with invented figures. The collector builds the state and stores it in PostgreSQL (`vdcm_health_state`, `vdcm_health_event`, migration 00013), so any API replica serves it.

| Endpoint | Body (`camelCase`; times are RFC 3339) |
|---|---|
| `/health` | `{vdcmId, name, health, reasons[], host, clock?, hostStale, interfaces?, processes?, licence?, timeSyncDevice?, application?, events[], lastReboot?, observed{host, application, licence}}`. `health` is the vDCM's health state. `reasons[]` explains it as `{level: ALARM\|WARNING\|UNKNOWN, kind: reachability\|alarm, text, alarmId?, severity?, since?}` using the same inputs as the health updater (reachability of the three interfaces, monitor alarms of category `equipment` at major or critical, any other open alarm bound to the vDCM itself); it is empty when the state is `OK`. `host` is `{observedAt, bootTime, uptimeSeconds, os, kernel, hostname, cpu{cores, coresEstimated, busyPercent?, busyCores?, modes?}, load{load1, load5, load15, perCore?}, memory{totalBytes, availableBytes, usedPercent, swapTotalBytes?, swapFreeBytes?}, disks[]{mountpoint, device, fstype, sizeBytes, availBytes, usedPercent, readOnly?}, temperatures{sensors, hottest?, cpu?, top[]}, timeSync{synced?, estimatedErrorSeconds?, maxErrorSeconds?, chronyOffsetSeconds?, sources[]}, memoryErrors?{correctable, uncorrectable}}`. `temperatures.hottest` is the hottest of ALL hwmon sensors (a NIC or a power supply included; the overheat condition judges it) and `temperatures.cpu` the hottest sensor of the CPU chips only, a chip being a CPU chip when its id or its `chipName` (`node_hwmon_chip_names`) contains `coretemp`, `k10temp`, `zenpower` or `cpu_thermal`; both are `{chip, chipName?, sensor, label?, celsius, critCelsius?, maxCelsius?, critAlarm?}`, `cpu` is absent when the host reports no CPU sensor. `busyPercent` is 100 minus the idle share (iowait counts as busy, as in the Grafana CPU Load and the `host.cpu_util` chart), `busyCores` the cores that were busy (the summed rate of every mode but idle); `busyPercent`, `busyCores` and `modes` need two scrapes (rates) and are absent until then; `coresEstimated` is true while the core count comes from the CPU time since boot. `disks` lists data filesystems only (ext*, xfs, btrfs, zfs, nfs, cifs, vfat); `usedPercent` follows `df`. `clock` is `vdcm.clock_skew_ms` (device clock minus monitor clock, refreshed with the 5-minute full snapshot). `hostStale` is true when the host summary is older than 3 minutes. `licence` and `application` are one-line summaries of the endpoints below. |
| `/interfaces` | `{vdcmId, observedAt, stale, interfaces[], bonds[]}`. Interface: `{name, state: up\|down\|unknown, kind: physical\|bond\|virtual, role: master\|member\|standalone, bond?, speedMbps?, duplex?, mac?, mtu?, carrier?, carrierChanges, rxBytes, txBytes, rxErrors, txErrors, rxDrops, txDrops, rxBps?, txBps?, rxErrorsPerS?, txErrorsPerS?, rxDropsPerS?, txDropsPerS?, carrierChangesPerMin?}`. Counters are totals since boot; the `*PerS` and `*Bps` rates are measured between two scrapes and absent before the second scrape, after a counter reset, and for an interface that is not up. The loopback is not listed. Bond: `{name, activeMembers, configuredMembers, degraded, members[], membersDown[]}`. The host exposes which interfaces are enslaved (`IFF_SLAVE` in `node_network_flags`) but not to which bond, so `bond` and `members` are filled only when the host has exactly one bond. |
| `/processes` | `{vdcmId, observedAt, stale, bootTime?, processes[], events[], lastReboot?}`. Process group: `{name, count, threads, running, rssBytes, vmsBytes, cpuTime, cpuRate?, core, upSince?, upSinceExact, stoppedAt?, lastRestartAt?, restarts24h, restarts7d}`. `core` marks the groups named `DCM_*`, the only ones whose restarts raise alarms. `cpuTime` is user plus system time as `node_vn_processes_cpu_*time` exposes it; the unit is not documented and the values do not match seconds of CPU on the lab hosts, so `cpuRate` (its increase per second) is not a percentage. The host exposes no process start time, so `upSince` is when the monitor saw the current instance start (`upSinceExact: true`) or first saw it running (`false`: the process has run at least that long). Problems come first in the list: stopped groups, then the most restarted. `events[]` are the newest 50 `{id, at, kind: process_restart\|process_stopped\|reboot, subject?, detail}`; `detail.reason` of a restart is `reappeared` (with `downSeconds`) or `cpu_time_reset`. |
| `/licences` | `{vdcmId, observedAt, licence, warnings?}`. Licence: `{observedAt, mode, state, type, serverId, serverVersion, hostId, deployMode, expiresInSeconds?, expiresAt?, expiringSoon, evalSecondsLeft?, oocSecondsLeft?, functions[]{name, tag, count, entitlement, available}}`. `expiresInSeconds` and `expiresAt` are recomputed on every read from the time the licence was read; they are absent for a perpetual licence. `expiringSoon` is true within 30 days of the end of the file or past it. `count` is `functionCount`, `entitlement` is `entitlementCount` (the units the licences grant), `available` is `entitlementCountAvailable`; the device reports no capacity beyond that (`available` is 0 on every lab device), so there is no "used of total" figure. Read hourly with `SlowFacts`; the licence usage metric `vdcm_license_count` is dropped by the metrics reduction (`TECH_DECISIONS.md` §5), so there is no usage history. |
| `/application` | `{vdcmId, observedAt, application}`. Application: `{observedAt, node?{active, activeState, activeForSeconds, operationalFailure, operationalFailureNow}, xgress?{operationalFailure}, vmfp?{operationalFailure}, ports[]{interface, number, name, streaming, linkLoss}, proxies[]{kind, id, name, state?, connections[]{addr, state}, connected}, packagers[]{name, alarmed, entityId?}, processing[]{entityId, name, kind, family, inputPresent?, processingActive?, serviceLoss?, serviceInBackup?, serviceInAlarm?, publish[]{format, publish}, at, error?}, processingPolledAt?, warnings[]}`. Node, Xgress, vMFP, ports and proxies are read every 30 s (`Node/Status`, `Xgress/Status`, `vMFP/Status`, `Proxies/Status`); `packagers` are the `Pkg_Alarmed` flags of the service metrics (the `group_id` label is the channel, so a flag binds to a packager entity only when the names match); `processing` is the `Status` of each processing service and packager, read a few at a time (5 every 10 s), so a status is at most `ceil(n / 5) * 10` s old. A status the account may not read (`403` on the decode services for a guest account) or the device does not serve (`404`) is listed with `error` and raises no alarm. |

Monitor alarms raised from this state (origin `monitor`, identity prefix `host|`, `alarm_event.source` `rule`; a condition must hold for two evaluations (10 s each) to raise and be absent for two to clear; while the data is stale the alarms are left as they are): `bond_degraded` (warning, `redundancy`: fewer active than configured members), `interface_down` (major, `equipment`: a bond itself down; a down member is part of `bond_degraded` and a down port outside a bond is not an alarm), `interface_errors` (warning: 10 or more errors and drops per second on an up interface), `disk_full` (warning from 90 %, major from 95 %; read-only filesystems excluded), `memory_low` (warning below 5 % available), `temperature_high` (warning within 2 °C of the sensor's own critical limit, or at 95 °C without one), `memory_errors` (major: any uncorrectable EDAC error), `clock_skew` (warning from 5 s, major from 60 s, `timing`), `time_unsynced` (warning, 15 minutes after boot), `process_restart` (a `DCM_*` process restarted in the last 10 minutes; warning, major after 3 restarts in an hour), `process_down` (major, a `DCM_*` process is gone, for up to an hour), `licence_expiring` (warning within 30 days, major within 7, `licence`), `licence_state` (state other than `authorized`), `licence_lease` (warning when `evalPeriodLeft` falls below 2 days), `node_operational_failure` and `app_operational_failure` (major, `equipment`), `port_link_loss` (major, `equipment`), `ca_proxy_disconnected` (minor, `ca`), `packager_alarmed` (major, `packager`, bound to the packager entity when the name matches) and, per processing service or packager, `processing_input_missing`, `processing_service_loss`, `processing_inactive` and `packager_publish_off` (bound to the entity). Monitor alarms of category `equipment` at major or critical put the vDCM in `ALARM`; every other open alarm bound to the vDCM makes it `WARNING`. These fixed defaults are an interim: the configurable threshold rules of `TASKS.md` M5-04 supersede them.

Excel columns (header row required, order free, names case-insensitive): `name`, `ip` (required), `rest_port` (default 8443), `username` (required), `password` (required), `priv_username`, `priv_password`, `ha_group`, `ha_role` (`main`, `backup`, `member`, `spare`), `tags` (comma-separated). An import job is kept for 24 hours; passwords in it are encrypted and never returned.

#### Device list in Excel

`GET /vdcms/export.xlsx` writes one row per registered device on the sheet `Devices` (an import also accepts the former name `vDCMs`, or any first sheet); the second sheet `Read me` explains every column. Columns (header, then the id used in import plans): `Name` (`name`), `Management host` (`mgmt_host`), `REST port` (`rest_port`), `Enabled`, `Tags` (separated by `;`; free-form device tags, at most 20 of 40 characters, §3.5a), `Product` (`vdcm`|`meg`), `TLS mode`, `TLS fingerprint`, `Metrics service port`, `Metrics host port`, `HA group` (by name), `HA role` (see *HA membership* for how a file's HA cells are judged), `Username`, `Password (write only)`, `Privileged username`, `Privileged password (write only)`, and the read-only information columns `Device name`, `Software version`, `Health`, `REST reachability`, `Last discovery`. The password columns exist but are always empty: no secret is exported. Cells that would start a formula (`=`, `+`, `-`, `@`) are written with a leading apostrophe and as string cells; the import removes the apostrophe again.

`POST /vdcms/import` (administrator) takes `multipart/form-data` with the file in the field `file` (`.xlsx` or `.csv`, UTF-8, comma, semicolon or tab separated; at most 5 MB and 2000 device rows; formula cells are refused). Header names are matched without regard to case, spaces or punctuation (`Host`, `IP`, `port` are accepted aliases); unknown columns are ignored with a warning (so is the retired `Location` column, with a hint to use `Tags`), the read-only information columns silently. Rows are matched to registered devices by **management host + REST port**, the host without regard to case; the pair is therefore never changed by an import. A blank cell means "not given": the default on create (`REST port` 8443, `TLS mode` pinned, `Enabled` true, ports 9123 and 9103, `HA role` standalone unless the row names an HA group: then the free slot), unchanged on update. The exception is `Tags` when the column exists: a blank cell clears the tags. A new device needs `Username` and `Password`; with `TLS mode` pinned and no fingerprint the certificate is read from the device when the import is applied (never during a dry run). `Password` and `Privileged password` are write only: a value is encrypted like in `POST /vdcms`, a blank cell on update keeps the stored one, and they are never returned, logged or audited. An import never deletes, disables or otherwise touches a device that is not in the file and cannot remove a privileged credential. The HA cells are judged for the whole file (*HA membership* below); a device leaves its HA group only with the role `standalone` (a blank group cell alone keeps it). Every row goes through the validation of `POST /vdcms` / `PATCH /vdcms/{id}`; a file with a duplicate host and port is an error on the second row.

Query: `dryRun` (default `true`), `confirm=true` (required with `dryRun=false`), `planId` (optional: the `planId` of the dry run; if the registry changed since, the answer is `409` and nothing is stored). Answer (`200`; the same shape for the dry run and the result):

```
{ dryRun, applied, planId, canApply,
  file: { name, format: xlsx|csv, sizeBytes, sha256 },
  totals: { rows, create, update, unchanged, error },
  rows: [ { row, action: create|update|unchanged|error, matchedBy?: "mgmtHost+restPort", id?, name, mgmtHost, restPort,
            changes: [ { field, from, to, secret? } ],   # secret fields carry no values
            errors:  [ { field, message } ], warnings: [string] } ],
  warnings: [string], notice: string, columns: { recognized, ignored, unknown } }
```

`row` is the row number in the sheet. `field` is a column id. `canApply` is true when no row is an error and at least one row would change something. Applying stores **all rows or none**, in one transaction, writes one audit record `vdcm.import` (counts and a file digest only) and tells the collectors about the change. Errors: `400` (bad parameters, `confirm` missing), `409` (plan changed, another import running, or a row clashed while storing), `413` (file too large), `422` (not a usable file, or `dryRun=false` on a file with errors; the body is the plan with `title`/`status`/`detail`), `503` (the store cannot apply batches). Like the rest of the registry API, these routes are not mounted when no master key is configured.

**HA membership (one writer, one meaning).** A device's place in an HA group is `ha.groupId` (the group) and `ha.role` (its slot in it). They are one fact and the server writes both together, through one validated function, for every entry point: `POST` and `PATCH /vdcms` (`ha`), `POST`, `PATCH` and `DELETE /ha-groups`, the Excel import, the removal of a device and the confirmation of a detection. The HA groups dialog is the only editor; the device dialog shows the state read-only. The rules, the same everywhere:

- *Roles by type.* A pair has at most one `main` and one `backup` (at most two members; a vacancy, one member, is a valid state, for example while a unit is replaced). A pool has `member` and `spare`. A group is judged **as it will be after the change**, with the roles of its other members: the answer is `422` with a field error on `ha.role` carrying the group's own message, for example `HA group "Mux pair": a pair has one main and one backup (it would have MUX 01 as main, MUX 02 as main)`. `main` or `backup` in a pool is refused for the devices a request names (an older release stored them; such a pool stays readable and its other members are not judged). A change that moves a device between groups, or fills a group, is judged together with every other device the same request changes.
- *Defaults.* `ha.groupId` without a `role` takes the free slot: the role the device already declared when that fits, else the missing `main` or `backup` of a pair (`main` for an empty pair), `member` in a pool (`spare` for a device declared spare or backup); a pair that is full is `422`. `POST` without `ha.role` and without a group is `standalone`. (Until this release a group without a role was stored as `standalone`, which made the device a main leg whatever the group said.)
- *`standalone` means no group.* `role: "standalone"` on a grouped device takes it out of its group: both columns are cleared in one statement, the group stays (a vacancy). `role: "standalone"` **with** a `groupId` is `422` (`ha.role`: "role standalone cannot have a group"). `ha.clearGroup: true` (accepted since the field was added, undocumented until now) is the same "leave" and becomes `standalone` unless a `role` is sent with it, which makes the device a declaration (below); `clearGroup` together with `groupId` is `422`. A request cannot leave and join in one body.
- *Leaving.* The removal of a device (`DELETE /vdcms/{id}`) clears its membership in the same transaction (the audit entry `vdcm.delete` names the group and role it left). Deleting a group (`DELETE /ha-groups/{id}`) clears both columns of every device that pointed at it, removed ones included: there is one outcome, and the `ha_group.delete` audit entry lists the members.
- *A role without a group* (`ha.role` `main`, `backup`, `member` or `spare` and no group, the way scripts and the old device dialog set it) keeps working: the device is a **declared** pair member that no group confirms (an implicit pair: the path shows the pair, but without a group there is no name twin, no mode, no notification or maintenance scope). The answer of `POST` and `PATCH` carries `warnings: ["not in an HA group: the declared pair is not confirmed. ..."]`. The server never turns it into a group by itself: `GET /ha-groups/suggestions` lists it as `declared_roles` (below) and an operator confirms it.
- *Atomic and serialised.* One request is one transaction; two requests that change membership run one after the other, and the second is judged against the first, so two devices cannot both take the last slot (`422` for the loser). The correlation run never sees a role without its group.

Additive fields (every old field and request shape stays): on every device (`GET /vdcms`, `GET /vdcms/{id}`, and the answers of `POST` and `PATCH`) `ha` carries `groupName` and `groupType` (`pair` or `pool`; both absent without a group) and `state`: `standalone` (no group, no role), `member` (in a group) or `declared` (a role without a group). The answer of `POST` and `PATCH` (only) carries a top-level `warnings` array of strings, absent when empty. A group (`GET /ha-groups`, `GET /ha-groups/{id}`, and the answers of `POST`, `PATCH` and the confirmation) carries `warnings`, an array of sentences, always present and `[]` when there is nothing to say: where a device reports something else than its group says (the group says main and the device reports `backup.role` Backup or StandAlone; the device names a registered device that is not in the group as its redundancy peer). A warning is only shown: the monitor never changes a confirmed group by itself. The existing `warning` (singular: no spare left, no active member) is unchanged. The Excel import judges the same rules for the whole file: all rows are merged with the stored members of each group the file touches, and a group that breaks the rules of its type is an error on every row of that group naming the group (two mains is an error whichever rows say it; a swap of main and backup between two devices is valid as a whole), in the dry run and again when it is applied; the `HA role` `standalone` together with an `HA group` is a row error; an `HA role` without an `HA group` is accepted with a row warning; an `HA group` without a role takes the free slot (the plan shows the role chosen); `HA role` `standalone` with a blank group cell takes the device out of its group (the plan shows both changes and a warning). Groups are still never created by an import, and a blank cell is still "unchanged".

**HA detection ("Detected, not confirmed").** `GET /ha-groups/suggestions` lists the groups the monitor proposes. Nothing is stored: a suggestion is computed from the current state, its `id` is the hash of its device ids, and no group exists until an operator confirms it. Devices that are in a group are never proposed, and a confirmed group is never changed by the monitor. Each item: `id`, `type` (`pair` or `pool`), `members: [{vdcmId, name, role?}]` (the role proposed: the declared one, else the one the device's own configuration implies; absent when nothing says, for example two Live/Live devices), `reasons` (`backup_role`, `declared_roles`, and `shared_outputs` only next to one of them), `detail` (each reason in words), `sharedOutputs` and `ofOutputs` (when `shared_outputs` is among the reasons), and the additions `name` (proposed group name, "MUX 01 + MUX 02"), `mode` (`active_active` for two devices that both report Live/Live, else `active_standby`), `agreed` (true when the devices' own reports agree), `evidence` (`[{kind, vdcmId?, name?, fact}]`, `kind` is `declared_role`, `device_role`, `peer`, `node_active` or `shared_outputs`: which facts it rests on, per device), `warnings` (a declared role that disagrees with what the device reports; the declared role is the one proposed), `confirmable` (every member has a role and the group would be valid) and `needsRoles` (the roles must be chosen with the confirmation). The reasons:
- `backup_role` (detected from the devices): both devices report a redundancy `backup.role` that belongs together (`Main` with `Backup`, `LiveLive` with `LiveLive`, `Main_N_Over_1` with `Backup_N_Over_1`) and at least one names an address of the other as its heartbeat or settings-sync peer. Two devices that report the same role, or a role that does not fit (`StandAlone`, `Single`), are not proposed. A group of more than two, or of N-over-1 devices, is a pool (the mains are `member`, the backup is `spare`).
- `declared_roles` (the design's "Declared, not confirmed"): ungrouped devices with a declared `main` and `backup` (or `spare`), proposed when they are the only ones, or when the devices' own reports or their shared outputs tie that main to that backup; several declared mains and backups are never paired by guess. Ungrouped declared `member` and `spare` devices make a pool when there is no declared main. `members[].role` is prefilled from the declaration.
- `shared_outputs` (**supporting evidence only**): two devices that share at least 80 % of their output keys. It never makes a suggestion on its own: two independent setups (other sites, other operators) that are fed by the same sources emit the same output streams, so sharing outputs is poor evidence of redundancy, and confirming such a pair would join their services through the name twin. A suggestion needs a device-reported reason (`backup_role`) or an operator-declared one (`declared_roles`); `shared_outputs` is then listed next to it (with its `shared_outputs` evidence and `sharedOutputs`/`ofOutputs`), and it still ties a declared main to a declared backup when several candidates exist.

`POST /ha-groups/suggestions/{id}/confirm` (engineer) creates the group in one call. The body is optional: `{name?, mode?, members?: [{vdcmId, role}]}`: a `name` replaces the proposed one, a `mode` the proposed one, and `members` gives the roles the devices do not say (only devices of the suggestion; `422` for another device, and `422` when a device still has no role). The suggestion is computed again at the call: `404` when it is gone (confirmed already, or the devices changed), `409` when the name exists, `422` when the group would be invalid. The answer is `201` with the group, created with `detected: true` (the marker "created by confirming a detection"; an edit of the group by an operator clears it). The call is audited as `ha_group.confirm` with the suggestion and its evidence. Confirming a pair makes the name twin (§3.3) apply to it from the next correlation run.

`POST /ha-groups/suggestions/{id}/dismiss` (engineer, CSRF like the other writes) says "these devices are not an HA pair". The body is optional: `{note?}` (at most 500 characters after trimming, else `422`; unknown fields `400`). The suggestion must be proposed now (`404` otherwise). It is stored (table `ha_suggestion_dismissal`, migration 00032) keyed by the unordered set of devices, i.e. the suggestion `id` (the hash of the sorted device ids), so it is stable across restarts and does not depend on the evidence: a dismissed pair is never proposed again, whatever its evidence says, and cannot be confirmed (`404`), until it is restored. Dismissing again changes the note. The answer is `200` with the dismissed item `{id, members: [{vdcmId, name}], note, dismissedBy, dismissedAt}`. Nothing else changes: no group is made, no service joined or split, and the review queue stops offering it. Audited as `ha_suggestion.dismiss` (target the suggestion id; `after` has the devices and the note, nothing else). `GET /ha-groups/suggestions/dismissed` (engineer) answers `{items, total}` of those items, newest first, with the current device names. `DELETE /ha-groups/suggestions/dismissed/{id}` (engineer) restores the suggestion: `204`, `404` when there is none, audited as `ha_suggestion.restore`; the pair is proposed again when its evidence is still there. The note is shown scrubbed like its audit record (a token, password or key in a URL or query is replaced; the stored text is what was typed). **A dismissal belongs to the exact set of devices**: dismissing a suggestion of three devices (a pool) does not hide the pair that is proposed later when one of them drops out (another set, another id); dismiss that pair too. The table is additive: an older binary ignores it.

### 3.5a Device tags and product (implemented in `internal/devicetag`, `internal/registry`, `internal/query`)

A **device tag** is a free-form label on a device (`vdcm.tags`): a place, a role, a customer. A device carries several; the global view filter selects one or more tags. Tags replace the first-class locations of migration 00022 (`/locations`, `vdcm.location_id` and the `location` table are gone: migration 00023 appended each location's name to the tags of the devices that were in it). A tag is a **view filter, not an access boundary**: every role and every token sees every tag and every device; the filter only narrows what a view shows and counts. A device without tags is "untagged" (`none` in the filter). The `product` of a device is `vdcm` (default) or `meg`: a label chosen by hand, nothing in the monitor switches on it (the REST API is shared); `nodeType` is what the device itself reported in discovery, stored raw for a later auto-detection and never interpreted.

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/device-tags` | V | `{"tags": [{"tag": "Lab", "devices": 8}, ...], "untagged": 0}`. Tags in use on live (not removed) devices, grouped without regard to case and surrounding spaces; `tag` is the **most frequent spelling** (ties: alphabetically first), `devices` counts **distinct devices**; sorted by tag without regard to case; `untagged` is the number of live devices without a tag. There is no way to create, rename or delete a tag here: a tag exists while a device carries it (rename by editing the devices, or by an Excel import) |

**Retargeting a device (credentials never follow it).** The stored credentials are sent to whatever the device's definition points at, so a change of **`mgmtHost`, `restPort`, `metricsServicePort`, `metricsHostPort`, `tls.mode` or `tls.fingerprint`** (the fingerprint only while the mode is `pinned`) points them at a different endpoint. Such a `PATCH /vdcms/{id}` must carry fresh credentials in the same request: `credentials.read` with **both** `username` and `password`, and `credentials.privileged` with both when a privileged credential is stored (or `removePrivileged: true` instead, which drops it). Otherwise the answer is `422` with one error `{field: "credentials", code: "credentials_required", message}` naming what changed, and **nothing** is stored, audited or announced. When the credentials are there they replace the stored ones; the old password is never sent to the new target. Values are compared normalised: the host without regard to case, surrounding spaces, a final dot or the spelling of an IP literal, the fingerprint without colons and case; a value equal to the stored one is no change (writing the current host again needs nothing), and changes to `name`, `tags`, `product`, `enabled` or `ha` need no credentials. The audit record `vdcm.update` carries `retargeted: true|false` in `after` (no secret is ever part of it). The Edit dialog of the web UI detects such a change, explains it, marks the password fields required and does not save until they are typed (passwords are never prefilled).

**Retargeting in the Excel import.** Rows are matched by management host + REST port, so an import never changes those two. A row of an existing device that changes the **metrics ports, `TLS mode` or `TLS fingerprint`** is a row error on the `Username` column (`this row changes … which points the stored credentials at a different endpoint: fill in the user name and password columns …`) unless the row carries `Username` **and** `Password` (and `Privileged username` and `Privileged password` when the device has a privileged credential; an import cannot remove one). With them the stored credentials are replaced and the row plan carries `retargeted: true`; the audit record `vdcm.import` counts `retargeted` rows. Moving a device to another host is not an import: register the new address, or edit the device in the UI. No column was added.

**Writing tags.** `POST /vdcms`, `PATCH /vdcms/{id}`, the Excel import and the bulk operations normalise `tags` before storing: each tag is trimmed and its inner white space collapsed to one space, empty tags are dropped, repeats are removed **without regard to case keeping the first spelling** (order kept). At most **20 tags** per device and **40 characters** per tag (counted after the clean-up; no control characters): otherwise `400` (`422` row error in an import) naming the field `tags` with a message such as `a device carries at most 20 tags, got 21` or `tag "…" is too long: at most 40 characters`. In `PATCH`, `tags` replaces the whole list (`[]` clears it) and an absent member leaves it alone. A change that only touches `tags` or `product` does not make the collectors restart the device's loops. The audit records `vdcm.create` and `vdcm.update` carry the device's `product` and `tags`. Audit rows written before 00023 (`location.create`, `location.update`, `location.delete`, `location.from_tag`, and `location` inside `vdcm.create`/`vdcm.update`) stay as they were.

**Devices.** `GET /vdcms`, `GET /vdcms/{id}` and the create and update answers carry `"tags": [string]`, `"product": "vdcm"|"meg"` and, once discovery has run, `"nodeType"` (raw text); there is no `location` or `locationId` any more. `GET /vdcms?tag=lab` matches a device that carries the tag without regard to case or surrounding spaces; an unknown `product` is `400`. The repeatable `deviceTag` filter below is not read by `/vdcms`.

**The `deviceTag` query parameter** is repeatable (`deviceTag=Lab&deviceTag=Dallas`). Values are **ORed**, compared without regard to case and surrounding or repeated spaces (`Lab`, ` lab ` and `LAB` are one tag), `deviceTag=none` selects the devices without a tag (and ORs with named ones), an empty value is ignored (no filter). The tags are resolved once to the live devices that carry any of them (`internal/devicetag.Resolver`: `select id from vdcm where removed_at is null and exists (select 1 from unnest(tags) t where lower(btrim(t)) = any(...))`), and the endpoints then narrow by that device list. **An unknown tag is not an error**: it matches no device, so lists are empty and counts zero (a saved selection that has gone stale must not break a page). More than 50 values is `400` (`errors[0].field = "deviceTag"`). A device that really carries a tag spelled `none` cannot be selected by it, because the value means "untagged". The old `location` parameter is not read: it filters nothing. Where `deviceTag` applies:

| Endpoint | Meaning of `deviceTag` |
|---|---|
| `GET /overview` | Every number and list: `services` counts the services that have a device with the tags, `vdcms` those devices, `alarms` the alarms on them, `unhealthy` (flat list, `total` and `groups`) the unhealthy services among those, `activity` the alarm lines of those devices and the config changes on them |
| `GET /services` (also `group=channel`) | A service matches when **any** of its devices carries a selected tag (`EXISTS` over its members' devices). It is shown with its full health and all its devices, never only the part that carries the tag, so a service on devices with different tags is in both views and per-tag counts can add up to more than the whole. With `group=channel` only the matching instances are counted in a channel's `count` and `services` |
| `GET /alarms` | The alarm's own device carries a selected tag |
| `GET /incidents` | The device of the root alarm carries a selected tag, **or** any service the incident affects (`incident_service`, current or past) has a device that does |
| `GET /reports/*` | Services (or devices, for `kind=vdcm` and `groupBy=vdcm`) with a device that carries a selected tag; `groupBy=deviceTag` as above |
| `GET /search` | Services (any device), vDCMs, addresses and alarms of devices that carry a selected tag; the answer says `filtered: true` and `deviceTags` |
| `POST /alarms/ack-matching`, `POST /incidents/ack-matching` | `filter.deviceTag` is a filter like any other: the bulk acknowledge of a filtered list reaches only what the list shows |

Not filtered by tag: the device list (`GET /vdcms` and the Devices page, which has its own `tag` filter), device detail and its tabs (they pass an explicit `vdcmId`), `GET /vdcms/{id}/...`, notification channels, rules and the delivery log (a later phase may filter deliveries through their incident), maintenance windows, silences, the audit log, metrics, alarm masks, settings. `GET /services/{id}/issues`, `GET /services/{id}`, `GET /alarms/{id}` and `GET /incidents/{id}` ignore the parameter and answer for their object; they carry `deviceTags` so a client can tell that the object lies outside the filter in use.

**`deviceTags` in answers** (additive; present on every list item as well as on the details, computed with batched queries; strings, the union of the tags of the devices involved, de-duplicated without regard to case — when devices spell a tag differently the spelling most of them use wins, ties go to the alphabetically first — and sorted without regard to case, `[]` when none has a tag): service summaries and groups (`deviceTags`, and `vdcms[].tags` per device), service list items, `group=channel` groups, alarm list items, incident list items and `GET /alarms/{id}` (the alarm's device; the detail also has it at the top level), and at the top level of `GET /services/{id}` and `GET /incidents/{id}`.

**Excel.** The device list has the `Tags` column (separated by `;`, `,` or `|` on import, written with `; `; at most 20 tags of 40 characters, normalised as above; the one column where a blank cell clears the value) and `Product` (`vdcm`|`meg`; blank keeps it, `vdcm` on create). The former `Location` column is gone: a file that still has it is read, the column is ignored with a warning (`column "Location" is no longer used and is ignored: locations were replaced by device tags: put the place in the Tags column`, listed under `columns.ignored`) and nothing fails. Over-long or too many tags are a row error; an export read back is `unchanged`.

### 3.5b Service tags (implemented in `internal/servicetag`, `internal/service/tags.go`)

A **service tag** is a free-form label an operator puts on a service (`service.tags`): a customer, a tier, a team. It is a different thing from a device tag (§3.5a): a service tag belongs to the service itself, `GET /services?tag=` filters by it, a notification rule matches it (`match.serviceTags`, case-insensitive), a maintenance window scope can name it and `groupBy=tag` reports group by it. Nothing the monitor derives writes it: discovery, the Syncer and the correlation engine only **carry** it (below).

| Method | Path | Role | Purpose |
|---|---|---|---|
| PATCH | `/services/{id}` | E | Body `{"tags": [string]}`. Engineer and administrator; viewers and operators get `403`. `tags` **replaces** the whole list (`[]` clears it); an absent or `null` `tags`, and any other member, are `400` (renaming is not built yet). `{id}` may be the id of **any member** of a merged service (as for `GET /services/{id}`); a retired service that was merged away is followed through `forwarded_to` (also through a chain); a retired service nothing took over, an unknown id and a malformed id are `404`. Answers `200 {"id": <canonical id>, "tags": [string]}`: the canonical (group) id of the merged service and the tags as stored (normalised, in the order sent). There is no `ETag` on the services and no `If-Match` is needed (the whole list is replaced, last write wins) |
| GET | `/service-tags` | V | `{"tags": [{"tag": "Sports", "services": 3}, ...]}`. Tags in use on **live** services (retired rows are left out), grouped without regard to case and surrounding spaces; `tag` is the **most frequent spelling** (by number of distinct services, ties: alphabetically first in byte order), `services` counts **distinct merged services** (a merged service whose members all carry the tag counts once); sorted by tag without regard to case. As for device tags there is no way to create, rename or delete a tag on its own: a tag exists while a live service carries it |

**Writing tags.** The same rules as device tags (§3.5a "Writing tags"): each tag is trimmed and its inner white space collapsed to one space, empty tags are dropped, repeats are removed without regard to case keeping the first spelling (order kept); at most **20 tags** and **40 characters** per tag (counted after the clean-up, no control characters). Otherwise `400` naming the field `tags`, with the messages of device tags (`a device carries at most 20 tags, got 21`, `tag "…" is too long: at most 40 characters`, `tag "…" must not contain control characters`). The list is written on **every live member service** of the merged service the id belongs to, in one transaction and under the advisory lock of the service writers (so a discovery sync or a correlation run never sees half of the group written); a retired member and the services of other groups are not touched. A PATCH is audited once, `service.update`, target the canonical id, `before` and `after` `{serviceId, serviceIds, tags}` (the members written; `before.tags` is the union of the members' lists). No live event is published: the live feed (§4) derives its events from health, membership and path changes and has no service update event, so a page that is open picks the change up with its next refetch (the web client refetches after its own PATCH).

**What a list shows.** `GET /services` and `GET /services/{id}` carry `tags: [string]`; on a merged service it is the union of its members' tags, de-duplicated without regard to case and sorted (§3.3 "Health"). The `tag` filter matches a merged service when any member carries the tag.

**Tags survive the monitor's own writes** (`service.CarryTags`, used by `service.Syncer.Sync` and the correlation engine's `apply`, in the transaction that changes the rows; the audit log gets a `service.tags_carried` entry, actor `system`, with the tags before and after and the services they came from, whenever a carry changed a row). A row that stays with the same members is never written, so an unchanged inventory, a rediscovery or a backup switch (a device renaming its output service to the programme on air) keeps every tag where it is. When rows are rebuilt:

- **Merge.** A service that absorbs others (the engine retires them with `forwarded_to`; the Syncer retires the stored rows of components that are now one service) receives the **union** of their tags: its own first, then the others by age (`created_at`, then id), de-duplicated without regard to case (the first spelling stays) and cut to 20 tags. The retired rows keep their tags.
- **Split / replacement.** A service that is created out of members of another (a stored service split in two, or a new row that replaces one retired without a successor) starts with the union of the tags of the services it takes members from. The parent keeps its tags. Only members that identify a service count (input, processing, profile, output and decode services and packagers); a shared source or output transport stream, a leg and a receiver prove nothing, so a new service that merely shares a stream starts without tags.
- **Retired without a forward** (a vetoed programme, members gone): nothing is carried to a service that stays; the retired row keeps its tags.
- Nothing about the identity, redundancy or path of a service changes: only `service.tags` is written.

### 3.6 Correlation

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/correlation/rules` | E | Ordered rule list |
| PUT | `/correlation/rules` | E | Replace the ordered list (with `If-Match`) |
| POST | `/correlation/rules/dry-run` | E | Body: proposed rules. Returns counts and samples of services that would merge, split or change path |
| GET | `/correlation/links` | E | Filters: `status` (`auto`, `pinned`, `rejected`, `ambiguous`), `vdcmId`, `entityId` |
| POST | `/correlation/links/{id}/pin`, `/reject`, `/reset` | E | Decide a link |
| GET | `/correlation/review` | E | Queue of ambiguous inputs with candidates, scores, explanations, suggestion |
| GET | `/correlation/overrides` | V | The operator's overrides, oldest first: `{items: [{id, type, entities: [{entityId, kind, name, vdcmId, vdcmName, removed?}], createdBy, createdAt, result?, reason?, by?, sentence?}], total}`. `type` is `same_service`, `never_merge`, `different_programme` or `one_programme`. For the two programme kinds `result` says what the engine made of the override on the stored state (computed, nothing is written; absent outside the engine process): `applied` (it changed the automatic result), `already` (the automatic rule gives the same), `overridden` (a newer override says the opposite; `by` is the winner), `not_possible` (nothing to split at; nothing was changed) or `no_entities`; `sentence` is the same in words (`operator override: "Soccer" and "OCI" are separate services (different programmes): applied, ...`). A `one_programme` override may carry `serviceName` (the name it gives to the service that holds its entities; absent: the automatic name) and, with a `result`, `named` (true: that service has the name on the stored state) and `nameNote` (why the name is not used although the override is applied: `its entities are in different services`, `its entities are in several services at once`, `a newer override names the same service (override <id>)`); the sentence then ends `...; named "ESPORT".` or `...; the name "ESPORT" is not used: <why>.` An override that is not applied (`overridden`, `not_possible`, `no_entities`) names nothing |
| POST | `/correlation/overrides` | E | `{type, entityIds: [...], serviceName?}` (no other member: `400`). 2 to 20 different live entities (input, processing and output services, profiles, decode outputs, packagers, output TSs, sources; a `422` names the field). `different_programme` (the entities are separate services) and `one_programme` (they are one service) are about **one vDCM**: entities of two devices are `422`; `same_service` and `never_merge` may span vDCMs. An identical override (same type, same set) is not stored twice: `200 {override, existing: true, supersedes: []}`; otherwise `201 {override, existing: false, supersedes: [ids]}` where `supersedes` are the older overrides the new one contradicts and now hides (the newer wins; removing it brings them back). The engine is asked for a run; the services change at that run. Audit record `correlation.override.create` with the type and the entity ids; `409` above 500 overrides. **`serviceName`** (optional, `one_programme` only; a `422` for any other type unless it is `null`): the name of the service these entities make, 1 to 120 characters after trimming, no control character (line break, tab; `422` with the field `serviceName` otherwise); `null`, left out or blank means no name. The same override again with a different non-blank name sets that name on the stored override (`200 {existing: true}`, audit record `correlation.override.update`); with no name it changes nothing |
| PATCH | `/correlation/overrides/{id}` | E | `{serviceName: string \| null}` (the field is required, no other member: `400`). Sets, changes or clears the name that a `one_programme` override gives to its service: `null` or a blank string gives the automatic name back. `200 {override, changed}` (`override` as in the list, computed on the stored state; `changed: false` and nothing written, audited or run when the name was the stored one already); `404` for an unknown or removed override; `422` (field `serviceName`) for an override of another type, a name longer than 120 characters or with a control character. Audit record `correlation.override.update` (before and after: `{serviceName}`). The engine is asked for a run, and the service has the new name at that run (a few seconds); the next Syncer pass agrees with it, so nothing takes the name back. **How the name is applied**: both writers of services give the service that holds **all** the override's entities exactly that name, instead of the automatic one, whatever the automatic rule would call it: the Syncer for the services of one device, the correlation engine for the finished services (also those across vDCMs). It is read from the override row at every sync and every engine run, so it survives later syncs, restarts and the Admin Rebuild (which keeps the overrides). Two overrides that name the same service: the newer wins and the older says so in `nameNote`. An override whose entities are in different services, or that is not applied itself, renames nothing. The name does not change which services exist, their anchors or their joins, only what the service is called. A service whose `name_source` is `operator` keeps its stored name. The programme level switch (`programmeSplitOff`) switches the names off with the overrides (the rows stay) |
| DELETE | `/correlation/overrides/{id}` | E | Removes an override of any type: `200 {id, removed: true}`, `404` for an unknown id. A programme override is not dropped at once: it stays as its `..._released` kind (never listed) until the next engine run, which reads it as "an operator decision a moment ago" and deletes it in the transaction that applies the run; the services that merge back or split follow the operator (forwarded, tags carried, masks, silences and windows follow, a `merged` event is written), see DESIGN_PROGRAMME_LEVEL.md 8.2. Audit record `correlation.override.delete`. The name goes with the override: the service gets the automatic name back at that run |
| GET | `/correlation/unbound` | E | Non-identifying keys, oversized components, placeholder channel IDs found |
| GET | `/correlation/explain` | V | (No stream ID of an SRT or RIST stream, no URL query or token, no RTMP stream key and no Zixi stream name appears anywhere in the answer: the twin addresses say `stream (set)`, URLs end in `?(hidden)`, keys read `(stream key)`; the comparison uses the raw values.) Why an input was matched to its upstream or left without one (ARCHITECTURE §7.3a). With `entityId` (a source): `{input, class, trace: {keys, candidates, named, resolution}, links, tsBackup, candidates, summary}`: `keys` are the keys of the input (`skipped: non_identifying` with `holders`), `candidates` the outputs that share a key with `fate` (`kept`, `same_device`, `not_complementary`, `rejected`, `label_only`, `sender_other`, `below_min_confidence`, `other_group`, `loopback`, and since the path robustness work `same_group_label`, `label_symmetric`, `same_group_cycle`, `same_group_twin_key`, `not_owner`: see DESIGN_PATH_PAIR_ROBUST.md §5; `label_reverse`; and, since the Eunet investigation, `origin_input` (the input is a TS file or a tuner: it has no upstream, `trace.resolution` is `origin`) and `label_loop` (only a label matches and the input's own stream already reaches that output through wires: a link would make the programme feed itself): an internal note that is not part of this repository), the sender evaluation and the confidence, `links` the service step per link (`method` `direct`/`backup_group`, `result` `joined`/`receiver`/`not_joined`, `reason`, and since the safe pairing `unpaired`: `[{output, input, fate: generic_name|shared_name|duplicate_sid, value}]` the services of the two streams that were not paired and why, and `kept`: the same shape for a pair that the safe pairing would not make today and that stays because a stored service already holds both (fate says what is weak about it, or `stored_pair`), DESIGN_PROGRAMME_LEVEL.md section 8.1), `tsBackup` `{role, main, backups}` when the input is in a TS-backup group, `overrides` (`[{id, type, result, entities, reason, by?, sentence}]`) the operator's programme overrides over the entities of the services that hold the input, with what became of each (one sentence each in `summary`, starting `operator override:`), `hosts` (`[{host, kind: ip|name|invalid, via: ip|registered|alias|short|dns|self, devices, addrs, state, notes}]`) what the host identity makes of every host name and address in the keys of the input and its candidates (canonical form, the devices it belongs to and how, the addresses a name stands for, the state of its DNS entry: `ok`, `stale`, `negative`, `pending`; omitted when none), each `trace.keys[]` entry may carry `forms` (how its host was turned into other addresses) and `skipped: no_cross_device_form` (loopback, unspecified, port 0), the evidence of a link carries `via` (`registered vdcm-x.example`, `dns name`, `self localhost`) when a name matched, `twins` (only when the input's device is in an HA group of type `pair` and the pair name join is on) the verdict of the name twin for each service that holds the input: `{method: name_and_input, result, group, mode, keys, partner, notes, reason}` with `result` `twin` (joined), `ambiguous` (`notes` holds `ambiguous`: several services of that name on a device, nothing is joined), `no_match` (same name, different input), `dropped` (a `sync_id`, `channel_id` or another twin key says otherwise) or `none` (no service of that name on the other device); `keys` and `partner` are what was compared on each side (`device`, `name`, and the `inputs` as input service name, `protocol`, `address` such as `listener :10000`, `serviceId`). The summary then says `twin by name and input within HA pair <name>` with the keys. Without `entityId`: `{counts, items, total}`, the number of inputs per class (`resolved`, `resolved_weak`, `receive_only`, `ambiguous`, `unresolved_upstream`, `loopback`, `origin`) and the inputs of the classes given by `class` (repeatable; default `ambiguous` and `unresolved_upstream`), at most `limit` (default 100, max 1000). Computed on the stored state, nothing is written; `404` for an entity that is not a source, `503` outside the engine process |
| GET | `/correlation/identity` | V | The identity basis of every service (`docs/DESIGN_PROGRAMME_LEVEL.md` §6): `{counts, unreliable, services, total, items: [{serviceId?, anchor, name, basis: sync_id\|channel_id\|name\|generic_name\|anchor, confidence, reliable, generated, reasons, vdcms}]}`, the least reliable first; `unreliable=true` lists only the services whose confidence is below 0.70; `limit` (default 100, max 1000). Computed on the stored state, nothing is written; `503` outside the engine process |

### 3.7 Thumbnails

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/thumbnails/{entityId}` | V | Live JPEG through the backend. `?fresh=1` bypasses the 5 s cache. Headers: `X-Captured-At`. `404` with a problem body when unsupported or disabled |
| GET | `/incidents/{id}/thumbnails` | V | Stored evidence frames: `[{ entity, stage, capturedAt, url }]` |

Live thumbnails of a service (implemented in `internal/thumb`). `GET /services/{id}/thumbnails` answers `{serviceId, enabled, refreshSeconds, pathVersion, positions:[Position]}`; a `Position` is `{id, stage, side (input|output), leg, role, active, vdcmId, vdcmName, entityId, kind, label, protocol, endpoint?, health, scope (stream|service), supported, reason, reasonText, last?: {at, ok, reason}}`. The positions are the sources (inputs) and output TSs of every hop of the current path; `id` is the entity ID and addresses the image. `scope: service` means the picture is that of the one service of this service inside the TS (`sid`), `stream` the whole TS. `reason` (when `supported` is false) is one of `thumbnails_disabled` (global kill switch), `device_thumbnails_disabled` (generation is off on the vDCM), `device_unreachable`, `unsupported_kind` (loop-through TS, decode output, TS over HTTP, DVB-S2, undocumented types), `no_address`, `no_credential`; `last` is the outcome of the latest capture while it is recent. Listing never contacts a device for a picture; it reads each reachable device's thumbnail switch and IP stream mode (two small `GET`s, remembered 5 minutes). `GET /services/{id}/thumbnails/{position}/image` returns the JPEG or PNG bytes with `Cache-Control: private, max-age=<seconds the cached picture stays valid>`, `X-Captured-At` and, when the last capture failed and the previous picture is served instead, `X-Thumbnail-Stale: 1` (max-age 0). `?fresh=1` asks for a new capture (still bounded by a 1 s minimum between captures of a stream, coalescing and the per-device limits). Failures are problem documents with the reason in `errors[0].code`: `404` unknown service or position, `404` for `thumbnails_disabled`, `device_thumbnails_disabled`, `unsupported_kind`, `no_address`, `no_video` (the vDCM has no picture for the stream), `429` + `Retry-After` for `busy`, `504` for `timeout`, `502` for `device_unreachable`, `fetch_failed`, `no_credential`, `not_permitted`. Every request to a vDCM is a read-only `GET /Thumbnails?...&runtime=true` (§7.3); many viewers share one capture per stream (cache of `refreshSeconds` and request coalescing), a device gets at most `maxPerDevice` captures at a time and 4 per second, a device that just failed is left alone for 10 s, and the last good picture is served for up to 2 minutes when a capture fails. Nothing is stored in PostgreSQL; the browser never sees a device address or credential. The global kill switch and limits are the setting `thumbnails` (§ Settings): `GET /settings/thumbnails` (V) and `PUT /settings/thumbnails` (A) with `{enabled, refreshSeconds (2..300, default 5), maxPerDevice (1..8, default 4)}`, audit record `settings.thumbnails.update`. The incident-evidence frames and the `/thumbnails/{entityId}` route above are not implemented yet.

### 3.7a PID list (implemented in `internal/pids`; design in `docs/DESIGN_PID_LIST.md`)

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/entities/{entityId}/pids` | V | The PID structure of an input TS (`source`), input service, output TS or output service, read from the device now: programmes with PMT, PCR and elementary streams, unreferenced, EMM and custom PIDs, and the open alarms that name a PID. Params: `fresh=1` (skip the 30 s cache; bounded), `serviceId` (the monitor service the window was opened from: marks `ofThisService`) |
| GET | `/entities/{entityId}/pids/bitrates` | V | The bit rate of every PID of the same entity (current, average, minimum, maximum, Mbit/s, since the device's last reset). Params: `fresh=1` (skip the 5 s cache; bounded) |

Two routes so that a window can draw the structure first and fill the bit rates when they arrive; each has its own cache and its own device read. `entityId` is the monitor entity id the Path view carries on every row (`RowModel.id`). Nothing is stored; the browser never sees a device address or credential; the monitor only reads (the adapter has no method for the `PUT` of an output TS's PID list or for `Bitrates/Reset`).

`GET /entities/{entityId}/pids` answers (null where the device said nothing, never invented):

```json
{
  "entityId": "…", "kind": "source", "side": "input", "label": "…", "protocol": "UDP", "vdcmId": "…", "vdcmName": "…",
  "ts": {"onId": 1, "tsId": 1},
  "readAt": "2026-11-12T11:38:12Z", "cached": false, "stale": false,
  "programs": [{
    "sid": 1, "name": "ULTRA Champions League", "serviceEntityId": "…", "ofThisService": true,
    "pmt": {"pid": 480, "hex": "0x01E0", "pidProperty": null}, "pcr": {"pid": 481, "hex": "0x01E1", "pidProperty": null},
    "streams": [{
      "pid": 481, "hex": "0x01E1", "role": ["pcr", "video"],
      "streamType": 2, "streamTypeHex": "0x02", "typeText": "MPEG-2 video", "deviceType": "MPEG2_Video",
      "languages": [{"code": "eng", "audioType": 0, "audioTypeText": "undefined"}], "componentTag": 1,
      "scrambled": "clear", "ecm": [], "sourcePid": null, "missingAtInput": null, "pidProperty": null, "alarmIds": ["a-77"]
    }],
    "ecm": [{"pid": 188, "hex": "0x00BC", "role": ["ecm"], "caSystemId": 2305, "caSystemHex": "0x0901", "alarmIds": []}]
  }],
  "unreferenced": [{"pid": 117, "hex": "0x0075", "role": ["unreferenced"], "caSystemId": null, "alarmIds": []}],
  "emm": [{"pid": 109, "hex": "0x006D", "role": ["emm"], "caSystemId": 168, "caSystemHex": "0x00A8", "alarmIds": []}],
  "custom": [{"outputSid": 7, "pid": 700, "hex": "0x02BC", "role": ["custom"], "streamType": 134, "streamTypeHex": "0x86", "typeText": "SCTE-35", "alarmIds": []}],
  "alarms": [{"id": "a-77", "entityId": "…", "name": "CC Error", "severity": "major", "state": "open", "since": "…", "pids": ["481"]}],
  "warnings": []
}
```

* `endpoint` (`NetEndpoint`, §2) is present for an SRT, RIST or Zixi input or output, beside `label`, which keeps the internal port; it is omitted for every other entity (a UDP input has none, as in the example).
* `streams[]` of a programme lists the PMT (`role: ["pmt"]`, no type), then the elementary streams in the device's order, then a PCR-only row (`role: ["pcr"]`) when the PCR rides on a PID that carries no stream. A PCR PID that is also an elementary stream is one row with `role: ["pcr", "video"]`. `role` entries are `pmt`, `pcr`, `video`, `audio`, `data`; rows of the other lists carry `ecm`, `emm`, `unreferenced` or `custom`.
* `streamType` is the device's number, `streamTypeHex` its hex form; `deviceType` is the device's own `streamTypeDescr` as given; `typeText` is the monitor's wording (the device's description decides, the number is the fallback; an unknown description keeps its words). `languages[].code` is the ISO 639-2 code lower-cased; `audioType` is the raw value, `audioTypeText` its meaning (`undefined` for a value the standard does not define). `componentTag` is null for "not present" (0xFF).
* `scrambled` is `clear`, `scrambled`, `descrambled`, `descramble_failed` or `unknown` (an input stream's `scrambled` flag; an output stream's `pidProperty` bits: 1 scrambled, 2 descrambled, 3 not correctly descrambled, 4 scrambled at input; `unknown` for rows the device says nothing about, such as an input PMT). Output side only: `sourcePid` (the input PID), `pidProperty` (raw bit field) and `missingAtInput`, which reads bit 0 as "PID present in the input TS": the API document does not say which value means present, so treat `missingAtInput` as unverified until it is checked on a device (`docs/DESIGN_PID_LIST.md` §9). `emm`, `unreferenced` and `custom` rows of an output carry `source: {sourceId, url, pid}` (the input they are routed from; the URL has no user information and its query values are masked) and `pid: null` when the output does not use the PID.
* `programs[].serviceEntityId` is the monitor's input or output service entity of the programme (matched by the device's service id, else by SID); `ofThisService` is true for the programme of the `serviceId` given, and for the one programme of a service entity. `ts` is the entity's ON ID and TS ID when the inventory has them.
* `alarms[]` are the open, flapping and clearing alarms bound to the entity, to the services it contains and to the TS it belongs to (a database read, never a device call, joined on every request also when the structure is served from the cache); `pids` are the PIDs they name as `/alarms` writes them, and every row whose PID is in an alarm's `pids` carries its id in `alarmIds`. Alarms that name no PID stay in `alarms[]` only. Lab finding (output TS of vDCM-Source-01, with `includePids=true` alone): the device's top-level `pidBitrates` held only the system PIDs (PAT 0, CAT 1, SDTa 17), so the rates of the PMT, ES and PCR PIDs were missing; `payload` and `stuffing` were present. Rows for PIDs the structure has no row for (system PIDs) are served as they come; the page shows them in "Other PIDs in the TS". `warnings` may hold `ignored_entries` (the device sent entries that could not be used), `alarms_unavailable` and `services_unavailable` (a database read failed; the structure is still complete).
* `cached` is true when the answer was read earlier for another viewer; `stale` is true when the read just asked for failed and this is the last good answer (up to 2 minutes old; `readAt` says how old).

`GET /entities/{entityId}/pids/bitrates` answers:

```json
{
  "entityId": "…", "kind": "source", "vdcmId": "…", "vdcmName": "…",
  "observedAt": "2026-11-12T11:38:12Z", "cached": false, "stale": false,
  "unit": "Mbit/s", "since": "device reset",
  "pids": [
    {"pid": 481, "name": "PCR", "esType": "--", "current": 0, "avg": 0, "min": 0, "max": 0},
    {"pid": 481, "name": "ES", "esType": "MPEG-2 video", "current": 11.223, "avg": 10.644, "min": 7.912, "max": 12.371}
  ],
  "total": {"current": 12, "avg": 11.8, "min": 11, "max": 12.5}, "stuffing": {"current": 0.4, "avg": 0.4, "min": 0.3, "max": 0.9},
  "warnings": []
}
```

The device's rows are given as they come: a PID can appear twice (PCR and the video stream on the same PID), told apart by `name` and `esType` (a vocabulary of its own, not the `deviceType` of the structure; join by `pid`). A figure the device did not send is absent from the row, a zero is a zero. Values may arrive as numbers or strings; both are read. `total` (`totalBitrates` of an input TS, `bitrates` of a service), `payload` (`payloadBitrates` of an output TS) and `stuffing` appear when the device sends them. The figures run from the device's last bit rate reset, which the device does not date and the monitor never causes. For an input TS (`source`) and an output TS (`output_ts`) the monitor asks the device for `Bitrates?includePids=true&includeServices=true&includeServicePids=true` (the three flags the API document names for `Sources` and `OutputTSs`; the service kinds have only `includePids` and keep it) and reads the PID rows from both places such an answer may carry them, the top-level `pidBitrates` and `serviceBitrates[].pidBitrates` (top-level rows first; a row with the same pid, name and esType in both places is given once). `warnings` may hold `ignored_entries` (a row the monitor could not use was left out) and `no_pid_rates` (additive: the device answered 200 but sent no per-PID row at all, so `pids` is `[]` and only `total`/`stuffing`, if any, are given; the page says "This device sent only the TS total, no per-PID bit rates, for this input."). The service logs at debug level the names (never the values) of the top-level members of such an answer.

Errors are problem documents with the reason in `errors[0].code`: `404` `disabled` (the setting below is off), `no_entity`, `not_supported` (a kind without a list: processing service, profile, packager, decode or loop-through output; or the device answers 404, 410 or 405); `502` `not_permitted` (the device refuses the read, 403 or a 401 after re-login: the monitor's account may not read PID lists, a REST user account with read access is needed for this feature, see below), `device_conflict` (409, offer Retry), `device_unreachable` (also: the device is disabled in the registry or its REST state is down), `no_credential`, `bad_answer`, `fetch_failed`; `429` `busy` + `Retry-After: 2` (the per-device limits are reached, or the device answered 429 or 503); `504` `timeout` (8 s); `400` for `fresh` other than 1 or 0 and for a `serviceId` that is not a service id.

Limits and caching, per entity: structure 30 s, bit rates 5 s; one device read is shared by every viewer (request coalescing); `fresh=1` is still bounded by a 1 s minimum between two reads of the same entity; a device gets at most 2 PID reads at a time and 4 per second; a device that timed out or did not answer is left alone for 10 s (a busy device for 2 s); the last good answer is served, marked `stale`, for up to 2 minutes when a read fails. The same gate and coalescing code as the thumbnails (`internal/devgate`). The device reads are read-only `GET`s (§7.3).

Kill switch: the setting `pids` (§ Settings), `GET /settings/pids` (V) and `PUT /settings/pids` (A) with `{enabled}`, default on. Off, both routes answer `404 disabled` without any request to a device. The page reads `GET /settings/pids` to hide the icon.

**Account on the device.** The device may answer 403 to a guest REST account on `/Pids`; whether it does is not documented and is checked on a real device. The monitor stores a read credential per device (the one all read paths use; the privileged credential is for the three documented writes only and is never used to read). The feature needs that read credential to be a REST user account (group "Rest user") with read access; there is no separate account for it and no account management in the monitor. The reason text of `not_permitted` says so.

### 3.8 Metrics

The UI asks for metric **groups**; the backend resolves them to vDCM series.

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/metrics/catalogue` | V | All groups and metrics with unit, kind (`gauge`, `rate`, `events`, `ratio`), the series `labels` they return, the `sections` and `panels` that say how they are drawn (below), and `defaultHidden`: the ids of the charts an administrator hides for everyone who has not chosen for himself (§8.4). A custom metric or chart carries `custom: true` |
| POST | `/metrics/query` | V | Range query |

```json
// POST /metrics/query
{ "subject": { "serviceId": "s-42", "entityId": "e-201" },
  "metrics": ["input.ts_bitrate", "input.cc_errors", "srt.rtt", "srt.retransmit_rate"],
  "from": "2026-11-05T20:00:00Z", "to": "2026-11-05T21:00:00Z", "maxPoints": 600 }

// 200
{ "step": 6,
  "series": [
    { "metric": "input.ts_bitrate", "unit": "bit/s", "entity": { "...": "EntityRef" },
      "labels": { "leg": "A" }, "points": [[1793941200, 11000256], [1793941206, 10998752]] } ],
  "annotations": [ { "from": "...", "to": "...", "incidentId": "i-9", "severity": "major" } ],
  "partial": false }
```

`subject` is one of `{serviceId}` (all hops), `{serviceId, entityId}` (one block), `{vdcmId}` (host and application metrics), `{entityId}`. `partial: true` with a `warnings[]` list is returned when the metrics store is unavailable or a series is missing. Counter metrics are returned as per-second rates (`kind: "rate"`), or, for counters of discrete occurrences, as events per step (`kind: "events"`, below), unless `"raw": true` asks for the cumulative counter (`kind: "counter"`).

**Events** (`kind: "events"`, catalogue `mode: events`). A counter of things that happen is served as the number that happened in each step, not as a per-second rate: `points` are `[t, n]` with `n` a whole number, `0` meaning a step in which nothing happened, and `unit` names what is counted (`"CC errors"`, `"PCR resets"`), not a rate; `step` is the length of one step. The service reads the cumulative counter of every device series one step before `from` and differences it itself (`internal/metrics/events.go`): after a counter reset (the value fell) the new value is the number of events since the restart, believed up to 1000 and otherwise dropped for that step; a gap in the samples makes the next sample a new baseline, so the errors of an outage are not put on one step; a series that appears after `from` counts from zero (same limit). Nothing is negative. Per block, the answer holds at most 12 series by label with the most events plus one series with every label `"other"` that sums the rest, and series without any event in the range are left out; a block that has samples and no events gets one series of zeros, so `series` empty still means "no data". `input.cc_errors` uses `vdcm_cc_error_sum_total` (one series per PID, label `pid`) and falls back to `vdcm_cc_error_per_ts_sum_total` (no `pid`); events of the per-TS counter that the PIDs do not explain are added as a series with `pid: "unattributed"` (with no per-PID series at all, one series without `pid`). Which counters are events (the rule is what the Grafana dashboards in `reference/grafana-dashboards` draw with `clamp_min(x - x offset $__interval, 0)`; a test compares the catalogue with their PromQL): `input` `cc_errors`, `pcr_resets`, `pcr_discontinuities`, `errored_seconds`; every `fec` counter (`fixed`, `duplicate`, `reordered`, `out_of_range`, `missing_pre`, `missing_post`); `output.dropped_packets`; `srt` `lost`, `retransmitted`, `dropped`, `belated`, `dropped_err_secs`; `rist` `retransmitted`, `recovered`, `dropped`; every `zixi` counter (`lost`, `not_recovered`, `fec_recovered`, `arq_recovered`, `arq_packets`, `overflow`, `out_of_order`, `duplicate`); every `abr2ts` counter; `processing` `frame_injections`, `frame_drops`, `black_frames`, `pts_offset_changes`, `input_underflows`, `input_overflows`, `video_discontinuities`; `packager` `origin_tx_failures`, `origin_tx_retries`, `origin_drops`; `host` `net_rx_errors`, `net_tx_errors`, `net_rx_drops`, `net_tx_drops`, `nic_rx_discards`, `net_carrier_changes`, `edac_uncorrectable`, `tcp_retransmits`, `udp_in_errors`, `udp_rcvbuf_errors`, `udp_sndbuf_errors`; every `smpte2022` and `smpte2110` counter except `valid_packets`; `tsohttp` `drops`, `failures`, `retries`. Flows stay rates: `srt.packets`, `srt.fec`, `srt.fec_recovered`, `rist.packets`, `packager.frames`, `segment_bytes`, `origin_tx_successes`, `host` CPU time, network bit rates, log lines, `smpte*.valid_packets`, `tsohttp.bitrate` and `successes`. The rule of thumb is in `internal/metrics/metrics.yaml`: if "3 of them at 12:04" is the fact an operator wants it is events; if "400 packets/s" is, it is a rate.

Every series says where it comes from, so a chart can label its lines when a service passes through several vDCMs: a series of a service block carries `entity` (`entityId`, `vdcmId`, `vdcmName`, `kind`, `label`, `protocol`) and a series of a host or application metric carries `vdcm` (`vdcmId`, `vdcmName`). `GET /services/{id}/metrics` names the vDCM of every hop in `hops[].entity` the same way. (Implemented in `internal/metrics`; the fields were already served and are now covered by tests.)

**Scale and units.** A catalogue row may carry `scale`, a number the served value is multiplied by (gauges, rates and ratios that name a unit of their own; validated when the catalogue is read, never client input). It does what the Grafana queries do in PromQL: de-jitter statistics / 1000 (`input.dejitter_beta`, `_gamma`, `_driftadj`, `_minerr`, unit `ppm`), origin successes and TS-over-HTTP successes per minute (x60), network and TS-over-HTTP bit rates (x8), SRT uptime from milliseconds to seconds (x0.001, verified on the lab: +299 996 in 5 minutes), process CPU time from milliseconds to cores (x0.001). A series' `unit` is the unit after scaling. Events metrics name what they count (`"lost packets"`), rates are per second unless the unit says otherwise (`"transfers/min"`). `raw: true` serves a counter unscaled. Every entry of the catalogue lists `labels`, the series labels the metric returns besides the join labels: `direction`, `srt_config`, `client_id`, `client_ip` (SRT, the caller of an output), `rist_config`, `client_name` (RIST output), `pid`, `type`, `ref`, `id`/`SrcIP` (SMPTE) ... **Derived CPU rows.** Four optional row fields express what the Grafana "CPU Load (left) / # Cores in use (right)" panel computes, with no client input in the expression: `match_not` (`{mode: idle}`, fixed `label!="value"` exclusions; in a ratio they narrow the numerator only, the denominator keeps every series), and `scale` on a ratio when the row names a unit other than `ratio` (`%` for x 100; a ratio in the unit `ratio` still takes no scale). **The core count is not counted in the store.** The scrape reducer sums `node_cpu_seconds_total` over `cpu` before writing (one series per mode, no `cpu` label, `internal/scrape/reduce.go`), so the number of CPUs cannot be counted afterwards; the reducer therefore writes it as its own gauge `vdcm_host_cpu_count` (labels `vdcm_id`, `source=host`; one series per host; the number of distinct `cpu` labels of the scrape, counted before the sum; not written when the scrape has no `cpu` label). The same count also gives `/health` `host.cpu.cores` its exact value (`coresEstimated: false`); only without the gauge is it estimated from the CPU time. Data written before the gauge existed, and the first scrape after an upgrade, have no such series: the core count is then **unknown**, `host.cpu_cores` and `host.load_cores` return no series (and `available: false` while the last hour has none), and the clients leave out the dashed reference line, the "of N" text and the per-core load; they never show a count of 1. The `host` rows are `cpu_util` (unit `%`: busy CPU time divided by all CPU time, `rate(mode!="idle") / rate(all modes) * 100`, which is Grafana's `100 - idle`: iowait counts as busy), `cpu_busy` (`cores`: the summed rate of every mode but idle, the number of cores that were busy), `cpu_active` (`cores`, label `mode`: the same split by mode, the bands of the stacked chart), `cpu_cores` (`cores`, `max_over_time` of the stored count) and `load_cores` (unit `""`, the same count as the reference line of the load average chart: a chart never mixes units). The panels are `host-cpu-load` (`%`, axis 0..100, red from 80, as Grafana), `host-cpu-cores` (`cores`: `cpu_active` stacked, `cpu_busy` as the total line, `cpu_cores` as the dashed reference) and `host-load` (`load1`, `load5`, `load15` against `load_cores`). There is no per-core series in the store (a host has 64 cores or more), so no panel can grow with the core count. A device whose host metrics are not scraped (or a MEG without the node exporter) has none of the series: the entries are `available: false` and the clients show the empty state.

**Sections and panels** (`internal/metrics/panels.yaml`; the presentation of the Grafana dashboards). `GET /metrics/catalogue`, `GET /services/{id}/metrics` and `GET /vdcms/{id}/metrics` add, besides the existing members, `sections` and `panels` (definitions, each once, in display order; the catalogue lists all of them, the service answer those its hops refer to, the vDCM answer the vDCM-scope ones). A hop of the service answer lists `panelIds` (the panels of the sections whose `kinds` include the block's kind, in order); a panel is worth drawing when one of its `parts` has `available` in the hop's `metrics`. Shapes:

```json
// section
{ "id": "srt-in", "title": "SRT Input Stats", "protocol": "srt", "direction": "in", "scope": "entity",
  "kinds": ["source"], "requires": ["srt"], "order": 40, "grafana": ["srt"] }
// panels
{ "id": "srt-in-errors", "section": "srt-in", "title": "Transmission Errors", "parts": ["srt.lost", "srt.belated"],
  "view": "events", "unit": "packets", "min": 0, "tier": "key", "order": 10,
  "shares": ["srt-in-lost-ts", "srt-in-belated-ts"] }
{ "id": "srt-in-lost-ts", "section": "srt-in", "title": "Lost / TS", "parts": ["srt.lost"], "view": "share",
  "of": "srt-in-errors", "by": ["entity", "srt_config"], "unit": "lost packets", "tier": "key", "order": 11 }
{ "id": "dejitter-stats", "section": "dejitter", "title": "Input Dejittering", "view": "line", "draw": "points",
  "parts": ["input.dejitter_beta", "input.dejitter_gamma", "input.dejitter_driftadj", "input.dejitter_minerr"],
  "unit": "ppm", "min": -50, "tier": "more", "order": 10, "note": "..." }
// Grafana "Encoding Load Limiter Non-normalized": points 0..100 %, a red mark at 80, the delay as a line on a right axis
{ "id": "processing-limiter", "section": "processing", "title": "Encoding Load Limiter Non-normalized",
  "description": "Non-normalized throttle is codec-dependent and the same value can result a different throttling behavior depending on the codec.",
  "parts": ["processing.throttle", "processing.lt_delay"], "view": "line", "draw": "points", "unit": "%",
  "min": 0, "max": 100, "thresholds": [{ "value": 80, "colour": "red" }], "axisLabel": "Encoding Load Limiter",
  "overlays": [{ "part": "processing.lt_delay", "draw": "line", "axis": "right", "axisLabel": "Delay", "unit": "s" }],
  "tier": "key", "order": 20 }
```

**Relevance** (additive). Every vDCM exports the RTP/FEC families for every input TS (zeros on an ABR2TS, SRT or file input), so data cannot tell which sections fit a service. A section may carry `requires`, a list of transports (`srt`, `rist`, `zixi`, `rtmp`, `udp` (UDP and RTP, the transports that can carry RTP/FEC), `abr2ts`, `smpte2022`, `smpte2110`; `internal/metrics/relevance.go`); without it the section is generic (TS & CC, de-jitter, input services, outputs, status, packager ...). A hop of the service answer carries `transport` (what the block is on the wire, from its kind and protocol: an `HTTP` source is `abr2ts`; absent when unknown) and `relevantPanelIds`, the subset of `panelIds` whose section is generic or `requires` the hop's transport (a block of unknown transport gets the generic ones only). `panelIds` keeps listing every panel of the block's kind, so a reader can still ask for the others; the UI shows `relevantPanelIds` by default, orders the sections of the service's real input first, and keeps the rest behind "Hidden / not relevant". A client of a monitor that sends no `relevantPanelIds` treats every panel as relevant. The vDCM sections never carry `requires`. Hiding a chart or section by hand and the global "Metrics display preferences" are browser-side (localStorage per user, and per service for the hidden set); nothing is stored in the monitor and every metric is still collected.

`protocol` is the chip the UI filters by (`ts`, `fec`, `srt`, `rist`, `zixi`, `rtmp`, `abr2ts`, `packager`, `processing`, `scramble`, `status`, `smpte2022`, `smpte2110`, `tsohttp`, `realignment`, `host`, `app`); `direction` is `in`, `out` or `both` (absent for vDCM sections); `scope` is `entity` (ask with a `serviceId`/`entityId`) or `vdcm` (ask with a `vdcmId`). `view`: `line` (lines; `draw: "points"` where Grafana draws dots), `events` (dots for the steps that had events; every part is an events metric, `unit` names what is counted, `min` 0), `state` (a 0/1 or enumerated state bar/timeline), `bar` (the latest value per series as a bar: up time, latency), `share` (a donut of every series' total over the range, which the client derives from the events series of the panel in `of`, slices named by `by`: `entity` is the block, the others are series labels; no extra query). An events panel lists the share panels that belong to it in `shares`: these are the Grafana "X / TS" pies. `min` absent means the axis is automatic. `tier` is `key` (shown) or `more` (behind "More charts"). `order` is the Grafana order within a section; sections are ordered by `order`. `extra: true` marks a panel the Grafana dashboards do not have, `note` says where the presentation deviates from Grafana and why. A chart never mixes units or kinds: the `parts` of a `line`, `state` or `bar` panel share its `unit`, an `events` panel holds only events. Every catalogue metric is in a panel or listed as unlisted in `panels.yaml`; tests enforce it and the Grafana titles.

Optional presentation fields of a panel (all additive; a panel without them is drawn as before): `max` (upper bound of the axis, absent = automatic; with `min` 0 it gives the Grafana 0..100 % scale); `thresholds` (`[{value, colour}]`, `colour` red, amber or green: a quiet mark at `value` and above, Grafana's threshold steps above the base step; line panels only; it does not change the data); `description` (the Grafana panel description, the chart's help text); `axisLabel` (title of the main axis); `overlays` (line panels only): `[{part, draw, axis, axisLabel, unit}]` draws the named `part` (one of `parts`) as `line` or `points` on a second axis, `axis: "right"`, titled `axisLabel`, in its own `unit` (the part's catalogue unit, different from the panel's), with automatic bounds. This is the one documented exception to "a chart never mixes units": only a part declared in `overlays` may differ in unit from the panel, and at least one part stays on the main axis (the contract test enforces it). `stack` (line panels only): `[part]` draws the series of the named parts as stacked areas, one above the other, the first series on top (the client orders the bands by CPU mode, `user` at the bottom); the legend, tooltip and CSV keep each series' own value and the axis reaches the top of the stack (`host-cpu-cores`: the CPU cores in use by mode). `reference` (line panels only): `[part]` draws the named parts as a thin dashed line in a neutral colour, a size or limit to read the other lines against (the number of CPU cores next to the cores in use, and next to the load average); a reference is never an overlay or a stacked part, and a panel keeps at least one line that is not a reference.

**Encoding load limiter** (Grafana `eng-debug-stats`, row "Codec Statistics"). The device exports one gauge per processing service: `vdcm_mfp_throttle` (non-normalised, codec dependent), `vdcm_mfp_normallized_throttle` (a fraction of the codec's range) and `vdcm_mfp_ltdelay` (seconds, may be negative), label `usertag` (the service name, for example `ULTRA Champions League#1`), plus `host_id`, `vdcm_id`, `channel_id`. Panels "Encoding Load Limiter Normalized" (`processing-limiter-normalized`, `codec-limiter-normalized`) and "Encoding Load Limiter Non-normalized" (`processing-limiter`, `codec-limiter`) draw them as points 0..100 % with the delay overlaid as a line on a right axis "Delay", one series per processing service. On a service the section "Codec Statistics" (`processing`) uses the `processing.*` metrics (one block per processing service); on a vDCM the section `host-codec` uses the vDCM-level group `codec` (`codec.throttle`, `codec.normalised_throttle`, `codec.lt_delay`; same families, joined to the vDCM, `labels: [usertag]`), so `POST /metrics/query` with `{"subject": {"vdcmId": ...}, "metrics": ["codec.throttle", ...]}` returns every processing service of the vDCM, each series with `labels.usertag`. `vdcm_throttle_internal_usage` (`app.encoder_usage`, "Encoder usage (internal)") is a different quantity, not drawn by Grafana; it is not the throttle.

#### Alarm timeline: `GET /services/{id}/alarm-timeline` and `GET /vdcms/{id}/alarm-timeline` (implemented in `internal/alarmtimeline`)

For the swim-lane graphs of the Metrics tabs. Role viewer. Parameters: `from` and `to` (RFC 3339 or unix seconds; `to` defaults to now and `from` to one hour before it; at most 366 days, `400` otherwise) and `limit` (default 2000, at most 5000). The service form returns the alarms bound to any member of the service on any vDCM (the binding of `/services/{id}/issues`); the vDCM form returns every alarm of the vDCM, including node alarms bound to no block. An alarm is included when it started before `to` and had not ended at `from` (an alarm that ended exactly at `from` or started exactly at `to` is outside), whatever its state. `404` for an unknown or retired subject.

```json
{ "scope": { "kind": "service", "id": "…", "name": "Skiff Action HD" },
  "from": "...", "to": "...", "generatedAt": "...",
  "intervals": [ { "alarmId": "…", "identity": "…", "name": "CC Error", "severity": "major", "category": "etr290_p1",
                   "typeId": 3, "priority": "p1", "vdcmId": "…", "vdcmName": "edge-a", "entityId": "…", "entityKind": "source",
                   "entityLabel": "UDP 233.1.1.1:50000", "start": "...", "end": null, "state": "open", "flapCount": 0,
                   "clearInferred": false, "suppressed": false, "activeSeconds": 1380 } ],
  "total": 1, "truncated": false,
  "etr290": [ { "key": "p1", "title": "P1", "description": "...", "alarms": [ { "alarmId": 2, "name": "Sync Byte Error", "priority": "p1" } ] } ],
  "audit": { "available": true, "profileName": "ETR 290 baseline",
             "vdcms": [ { "vdcmId": "…", "vdcmName": "edge-a", "status": "ok", "checkedAt": "...",
                          "notes": [ { "alarmId": 55, "name": "TS Loss", "priority": "p1", "status": "northbound_off", "problems": ["northbound_off"] } ] } ] },
  "warnings": [] }
```

`intervals` are in start order. `start` and `end` are the alarm's own times, not clipped to the range; `end` is `null` while the alarm is not cleared. `state` is a string (`soaking`, `open`, `flapping`, `clearing`, `cleared`, and whatever the alarm engine adds). `identity` is the same for the occurrences of one alarm on one block, so a graph draws them on one lane. `activeSeconds` is the time inside the range (an open alarm counts up to `to` or now, whichever is earlier). `priority` (`p1`, `p2`, `p3`) is set for ETR 290 alarms: the stored category decides (`etr290_p1`..`etr290_p3`), otherwise the alarm type through the same table the alarm policy uses (`internal/alarm`, `ETR290Priority`); TS Loss (ID 55) is classified as `loss` but is a P1 (`OPEN_QUESTIONS.md` C-8). When more than `limit` alarms match, the open ones and then the newest are returned, `total` counts all of them and `truncated` is `true`.

`etr290` is the catalogue of the P1/P2/P3 graph: the ten alarms of the audit baseline in their groups (P1 Sync Byte Error 2, CC Error 3, PID Error 9, PAT Error 34, PMT Error 35, TS Loss 55; P2 Transport Error 929, PTS Error 933, CAT Error 934; P3 Unreferenced PID Error 32), derived from the alarm classification and the baseline so there is one mapping. `audit` says, for each vDCM of the subject, which of those alarms its latest alarm-settings audit found `disabled`, `northbound_off`, `missing` or `unknown` (not readable): such an alarm cannot reach the monitor, so its absence from the graph is not health. `status` is the outcome of the vDCM's last audit (`ok`, `partial`, `error` with the last good findings kept, `never`, or `unavailable` when the result could not be read); `available: false` means there is no default audit profile. The audit data is the stored result, read-only.

**PIDs, required flag and applicability (additive).** An interval has `pids` (array of PID strings such as `["481"]`, omitted when the alarm is not PID specific): `detail.measureDetail.PID` first, else the `PID <n>` of the subject text (VMFP alarms such as "Board 2, UserTag novax, Service 153, PID 503"); only decimal (or `0x` hex) values of at most five digits are kept, at most 16 per alarm. Each `etr290[].alarms[]` entry has `required` (true for the ten baseline alarms); PTS Discontinuity (800, P2) is listed with `required: false` so its chip exists even when it never occurred. `applicability` holds one entry per alarm that only some blocks of a service can raise: `{ "alarmId": 800, "name": "PTS Discontinuity", "priority": "p2", "rule": "processed_only", "applies": "applies | partial | none | unknown", "reason": "<one sentence>", "blocks": [ { "entityId", "label", "kind", "origin": "processed | pass_through", "vdcmId", "vdcmName" } ] }`. For a service the decision is made from its member entities, never from `functions`: `processing_service` and `profile` are always processed; any other entity (an output service) is classified by `attrs.origin` (`processed`, `passthrough`/`pass_through`) when present, else by `attrs.upstreamKind` of an output service (`processed`, or `input` = pass-through), and a loop-through output (`output_ltts`) is pass-through; anything else is not classified. `applies` is `applies` when every classified block is processed, `partial` when processed and pass-through blocks both exist (`blocks` names the processing services first, then the pass-through outputs, at most 12 each), `none` when no block is processed, `unknown` when the service has no members. A vDCM response carries a neutral `unknown` entry. The only rule is PTS Discontinuity: it is a vMFP alarm (in the `vMFP` alarm settings of every captured device and in none of the `Xgress` ones), raised by the processing application (board 2) and bound to a processing service.

**Counting on the P1/P2/P3 graph.** One interval is one alarm: the unit of every count the UI shows ("3 alarms (1 sustained, 2 brief)", the chip numbers, the lane label "CC Error · 3") is the interval, from `start` to `end`, whatever its `pids`. `pids` is an attribute: an XGRESS alarm identity has no PID and one alarm can carry a list of them (CC Error: 1 to 29), while a VMFP alarm such as PTS Discontinuity is one row per PID and so counts as one alarm per row. A PID is never a series, a layer or a multiplier, and the graph does not bucket intervals into time steps. `suppressed: true` (the occurrence ended inside its raise soak, typically a 1 s blip) is what the UI calls *brief*; every other interval is *sustained*. An interval whose `state` is `flapping` or whose `flapCount` is above 0 runs from its first raise to its last clear, flapping gaps included, so its length is by design longer than any single raise; the UI hatches it and names the number of flaps. An interval with `end: null` runs to now.

### 3.9 Notifications and maintenance

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET, POST | `/notifications/channels` | E | `type`: `email`, `teams`, `slack`, `telegram`, `webhook`; type-specific `config` (secrets write-only) |
| GET, PATCH, DELETE | `/notifications/channels/{id}` | E | |
| POST | `/notifications/channels/{id}/test` | E | Sends a sample message, returns the delivery result |
| GET, PUT | `/notifications/rules` | E | Ordered list |
| GET | `/notifications/deliveries` | E | Filters: `channelId`, `incidentId`, `status`, `from`, `to` |
| GET, POST | `/maintenance-windows` | O | Scope: `serviceIds`, `vdcmIds`, `haGroupIds`, `tags`; `from`, `to` or `rrule`; `reason` |
| GET, PATCH, DELETE | `/maintenance-windows/{id}` | O | |

Notification rule:

```json
{ "id": "r-1", "name": "Critical to NOC Teams", "enabled": true,
  "match": { "minSeverity": "major", "events": ["opened", "escalated", "resolved"],
             "impact": ["service"], "serviceTags": ["premium"], "vdcmIds": [], "alarmNamePattern": null,
             "schedule": { "tz": "Europe/Berlin", "days": [1,2,3,4,5,6,7], "from": "00:00", "to": "24:00" } },
  "channels": ["c-teams-noc"], "groupWaitSeconds": 30, "repeatSeconds": 3600,
  "stopOnMatch": false }
```

#### 3.9.1 As implemented (M6-03 to M6-05, M5-05)

The tables above are the outline. The notifier (`internal/notify`, `internal/maintenance`) implements the following under `/api/v1`. Differences from the outline: the collection paths are `/notification-channels` and `/notification-rules` (not `/notifications/channels`); the delivery log stays at `/notifications/deliveries`; silences have their own collection; notifications are per alarm event (open, flapping, cleared), grouped per rule and channel within the grouping window, because incidents are not an input of the notifier yet; the rule's `events` are `open`, `flapping` and `cleared` and "also notify on resolve" is `notifyOnResolve`, not an event name; rules carry `categories` (alarm category, `etr290_p1` to `etr290_p3` are P1 to P3), `haGroupIds` and `notifyOnResolve` instead of `impact`; a rule has `channelIds`, not `channels`.

**The endpoint in a message.** The `Where` line of an alarm message (text, HTML, Slack, Teams and the webhook's `where`) writes the real network endpoint of an SRT, RIST or Zixi input or output after the entity name: `vdcm-lab-1 › OUT SRT :26001 (net :34003)`, `... (net ← 192.0.2.16:34001)`. The alarm facts carry it as `entityNet` (the `text` of `EntityRef.endpoint`, §2); `entityName` and every rule match are unchanged.

Roles: operators read everything on this page and manage maintenance windows and silences; engineers manage channels and rules and send test messages. Every mutating request is written to the audit log (`notification_channel.*`, `notification_rule.*`, `maintenance_window.*`, `silence.*`); the audit entries of channels never contain secrets.

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET, POST | `/notification-channels` | O / E | List; create `{name, type, enabled?, config, secrets?}`. `type`: `email`, `slack`, `teams`, `telegram`, `webhook`. |
| GET, PATCH, DELETE | `/notification-channels/{id}` | O / E / E | PATCH merges: omitted fields keep their value, **omitted secrets are kept**. The type cannot change. DELETE also removes the channel from every rule; the delivery log keeps its history. |
| POST | `/notification-channels/{id}/test` | E | Sends a sample message and answers `{ok, error?, httpStatus?, durationMs, deliveryId, detail?}` (200 even when the send failed). The attempt appears in the delivery log as event `test`. `detail` (additive, absent when the sender reported nothing) is `{reply?, steps?, warnings?}`: `reply` is the server's final answer with every secret removed (for SMTP e.g. `250 2.6.0 ... Queued mail for delivery`), `steps` is `[{name, ok, ms, note?}]` (connect, starttls, auth, one per recipient, data), `warnings` lists what did not fail the send (a rejected recipient, a missing public address, a secret about to expire). Audit action `notification_channel.test`: `after` is `{ok, transport?}` (`transport` for an email channel only: `smtp` or `graph`). |
| GET, POST | `/notification-rules` | O / E | List in order; create. New rules go to the end. |
| PUT | `/notification-rules/order` | E | `{ids: [...]}`, every rule exactly once. |
| GET, PATCH, DELETE | `/notification-rules/{id}` | O / E / E | PATCH merges field by field. |
| POST | `/notification-rules/{id}/test` | E | Sample message through each channel of the rule, whether or not the rule is enabled. `{results: [...]}`. |
| GET | `/notifications/deliveries` | O | Filters: `channelId`, `ruleId`, `status` (repeatable), `event`, `q` (text in alarm or rule names), `from`, `to` (exclusive; default `from` is 7 days ago), `limit`, `cursor`. |
| GET | `/notifications/deliveries/{id}` | O | The delivery with every attempt `{at, ok, error?, httpStatus?, durationMs}` and its payload. |
| GET, POST | `/maintenance-windows` | O | List with `?from&to` (default: yesterday to 14 days ahead, at most 120 days): every item has `state` (`active`, `upcoming`, `ended`), `nextStart` and the `occurrences` in the range, and the list carries `labels` (ID to `{kind, name, memberCount?}`; for a service `name` is the **merged name** and `memberCount` the number of services in it, §3.3 "Attached to a merged service"). A service named in `scope.serviceIds` covers every member of its merged service, evaluated when the window is used (stored as sent). |
| GET, PATCH, DELETE | `/maintenance-windows/{id}` | O | PATCH merges. |
| GET, POST | `/silences` | O | List (`?include=expired` adds those that ended in the last 7 days; the list carries `labels` like the windows); create. A `matcher.serviceId` matches the alarms of every member of its merged service (stored as sent, expanded when evaluated). |
| GET, DELETE | `/silences/{id}` | O | DELETE ends an active silence now (it then reads as `expired`) and removes one that has not started or is over. |
| PATCH | `/silences/{id}` | O | Any of `{matcher, from, to, durationSeconds, reason}`; what is left out stays. A `matcher` replaces the whole matcher; `durationSeconds` counts from `from`. Validated like on create (the end must be in the future, at most 90 days). Giving an ended silence a future end brings it back. Audit action `silence.update`. |

Channel:

```json
{ "id": "...", "name": "NOC Slack", "type": "slack", "enabled": true,
  "config": { "rateLimitPerMinute": 30 },
  "secretsSet": { "password": false, "clientSecret": false, "webhookUrl": true, "botToken": false, "hmacSecret": false, "headers": false },
  "createdAt": "...", "updatedAt": "..." }
```

`config` by type (all validated; unknown keys are refused):

| Type | `config` | `secrets` (write-only) |
|---|---|---|
| `email` | `transport` (`smtp` (also when absent), `graph`), `from`, `to[]`, `cc[]`, `bcc[]`, `replyTo`, `subjectPrefix`, `layout` (`compact` (also when absent), `wide`), `subjectStyle` (`status` (default), `thread`), `importance` (`auto` (default), `normal`), `timeZone` (IANA name, UTC when absent), `secretExpiresAt` (`YYYY-MM-DD`); **smtp:** `host`, `port`, `security` (`none`, `starttls`, `tls`), `username`, `authMechanism` (`auto` (default), `plain`, `login`; `xoauth2` is refused: not supported yet), `heloName`, `tlsCaPem` (extra trusted CA certificates, PEM, at most 32 KB, certificates only, not a secret), `returnPath`, `tlsSkipVerify`; **graph:** `tenantId` (GUID or domain), `clientId` (GUID), `cloud` (`global` (default), `usgov`, `china`) | `password` (SMTP; sign-in needs `starttls` or `tls`), `clientSecret` (graph) |
| `slack` | | `webhookUrl` (incoming webhook; Block Kit message) |
| `teams` | | `webhookUrl` (Workflows webhook; Adaptive Card message) |
| `telegram` | `chatId` (numeric or `@name`) | `botToken` |
| `webhook` | `url`, `format` (`json`, `alertmanager`), `headerNames[]` (derived, read-only) | `hmacSecret`, `headers` (`{name: value}`) |

Every type also takes `rateLimitPerMinute` (0 or absent: 30). Messages over the limit wait, they are not dropped.

**Email transports and validation (`422` with `errors[]` per field).** Every key above is additive and optional: a channel stored before they existed has none of them and behaves exactly as before (SMTP, compact layout, status subjects). `to`, `cc` and `bcc` together hold at most 50 distinct addresses (compared without regard to case), each a single address without line breaks, and `to` has at least one; `replyTo` is one address. `layout`, `subjectStyle`, `importance`, `cloud` and `authMechanism` take only the values listed; `timeZone` must be a name the server's time zone database knows (`Europe/Berlin`, `UTC`; not `Local`); `secretExpiresAt` is a date at most five years ahead (a past date is allowed: the UI warns) and only applies to a channel with a password or client secret. The two transports use disjoint keys, and a key of the other transport is refused with "not used by the SMTP transport" / "not used by the Microsoft Graph transport": **smtp** takes `host`, `port`, `security`, `username`, `authMechanism`, `heloName`, `tlsCaPem`, `returnPath`, `tlsSkipVerify` and the secret `password`; **graph** (`transport: "graph"`) requires `tenantId`, `clientId`, the secret `clientSecret` and `from` (one mailbox address without `/ ? # % \`, spaces or control characters, because it becomes part of the request path) and takes `cloud`. The Graph hosts are fixed per `cloud` and are never configurable: `global` `login.microsoftonline.com` and `graph.microsoft.com`; `usgov` `login.microsoftonline.us` and `graph.microsoft.us`; `china` `login.chinacloudapi.cn` and `microsoftgraph.chinacloudapi.cn`. When `VDCM_MON_NOTIFY_ALLOW_HOSTS` is set both names of the cloud must be in it; otherwise the error on `config.transport` names them. Secrets are write-only for every key: `secretsSet` says which exist (`clientSecret` included), no response, log line or audit entry contains a value.

Audit of `PATCH /notification-channels/{id}`: action `notification_channel.update`; `before` and `after` hold `{name, type, enabled, config, secretsSet}` as always, and `after` adds `secretsChanged`, the **names** of the secrets the request carried (for example `["clientSecret"]`, `[]` when none), never a value, so a rotation is traceable. The audit redaction keeps `secretsChanged` (names of letters only) and `config.secretExpiresAt` (a date) although their keys contain the word "secret".

Webhook calls (`format: json`) are `POST` with `Content-Type: application/json`, the headers `X-VDCM-Delivery` (the delivery ID, the same on every retry: receivers can de-duplicate) and `X-VDCM-Event`, and, with a signing secret, `X-VDCM-Timestamp` (unix seconds) and `X-VDCM-Signature: sha256=<hex HMAC-SHA256 of "<timestamp>.<body>">`. Body: `{version: 1, deliveryId, event, title, severity, rule, sentAt, link, total, alarms: [{id, name, severity, category, vdcm, where, services[], since, clearedAt?, link}]}`; `alarms` lists at most 10 of the `total`. `format: alertmanager` sends the Alertmanager webhook v4 document instead.

Additive fields (2026-11-15; nothing that existed changed, so receivers that ignore unknown keys keep working): the top level has `headline` (the first line of a chat message without its icon, e.g. `Major · SRT input link lost`, `Resolved · SRT input link lost`, `Critical · 14 × Output bitrate zero`) and `subject` (the same short text the email subject uses, e.g. `MAJOR · SRT input link lost`); every alarm has `entity` (the entity with its network endpoint, e.g. `Output TS 3 (net :34004)`, or `""`), `detail` (the full text of the alarm's subject when `where` carries it as its last part, which is the case for backup alarms, otherwise `""`) and `ageSeconds` (seconds from `since` to `sentAt`, never negative). `title`, `where` and every other key keep their value. In the Alertmanager document each alert has one more annotation, `detail` (the same text); labels, `fingerprint`, `status`, `groupKey` and `summary` are unchanged. No field carries an SRT or RIST stream ID.

How the messages look. All times are UTC with a relative age ("11:53 UTC · 7 min ago"), computed from the time of sending. Email: the subject starts with the severity (`MAJOR · SRT input link lost`, `RESOLVED · … (6 min)`), the HTML part is a card with a coloured band. Telegram: a short message with a button that opens the alarm. Slack: the fallback text is the subject; a header block with the icon and the headline, then per alarm a section with the alarm's name in bold (a link to the alarm) and fields for where, services and since (opened, cleared and how long for a resolved alarm); a backup alarm adds the short form of its subject in italics; a group shows the counts per severity and one compact section per alarm; a context line has the rule and the sending time; the button "Open alarm" (or "Open all alarms") is `danger` (red) for a critical alarm and `primary` otherwise, and neither a button nor a link is sent when the monitor has no public address. Teams: an Adaptive Card 1.4, full width, whose header container is coloured by severity (red, amber, green for resolved, blue otherwise) and holds the headline and a line with the rule and the sending time; per alarm a fact list (Where, Services, Since or Opened, Cleared and Duration) and, for a backup alarm, the short subject in italics; a group lists one line per alarm; the action "Open alarm" / "Open all alarms" is only present when there is a link.

Rule (as stored and returned):

```json
{ "id": "...", "position": 0, "name": "Critical to NOC", "enabled": true,
  "match": { "minSeverity": "major", "events": ["open", "flapping"], "categories": ["etr290_p1"],
             "serviceTags": ["premium"], "vdcmIds": [], "haGroupIds": [], "alarmNamePattern": "^SRT",
             "schedule": { "tz": "Europe/Berlin", "days": [1,2,3,4,5], "from": "08:00", "to": "18:00" } },
  "channelIds": ["..."], "groupWaitSeconds": 30, "repeatSeconds": 3600, "stopOnMatch": false, "notifyOnResolve": true }
```

Every condition that is set must hold; within a list any entry may. `events` defaults to `["open"]`; `cleared` is also matched when `notifyOnResolve` is true, and only for alarms the rule announced. `alarmNamePattern` is a case-insensitive regular expression (RE2). A schedule whose `from` is later than `to` runs past midnight, and `days` then names the day it starts; `to` may be `24:00`. `repeatSeconds` is 0 (no reminders) or 60 to 604800: while the alarm is open and not acknowledged (an acknowledgement that went stale does not count) a reminder is sent at that interval. `groupWaitSeconds` (0 to 3600) is how long alarms for the same rule and channel are collected into one message, counted from the first.

Maintenance window and silence:

```json
{ "id": "...", "scope": { "serviceIds": [], "vdcmIds": [], "haGroupIds": [], "tags": ["lab"] },
  "from": "2026-11-10T21:00:00Z", "to": "2026-11-11T01:00:00Z", "tz": "Europe/Berlin",
  "recurrence": { "freq": "weekly", "days": [2, 4], "until": "2026-12-31T22:59:00Z" },
  "reason": "Core switch upgrade", "createdBy": "alice", "state": "active", "nextStart": "...", "occurrences": [ { "from": "...", "to": "..." } ] }

{ "id": "...", "matcher": { "alarmName": "SRT*", "vdcmId": "..." }, "from": "...", "to": "...", "reason": "...", "createdBy": "alice", "state": "active" }
```

A window repeats its first occurrence at the same wall-clock time of `tz` (`daily`, or `weekly` on `days`, default the start weekday), also across a daylight-saving change; it lasts at most 31 days (a daily one 24 hours). A service is covered when it is listed, carries one of the `tags`, or every vDCM it runs on is covered (listed, or in a listed HA group); an alarm is covered when its vDCM is or all the services it affects are, so a service outside the scope keeps alarming. While a window covers it a service reports `MAINTENANCE` (the health updater of the engine role, refreshed every 5 s). A silence's `matcher` fields (`alarmId`, `alarmName` with `*` as wildcard, `entityId`, `serviceId`, `vdcmId`) must all match; create it with `durationSeconds` or `to` (at most 90 days). **A silence only suppresses notifications; an alarm mask (Admin) stops the alarm from being stored.** Notifications suppressed by a window or a silence are logged with status `suppressed` and the reason in `note`.

Delivery log row: `{id, createdAt, channelId, channelName, ruleId?, ruleName?, event (open, flapping, cleared, repeat, test), status, attempts, nextAttemptAt?, lastError?, note?, sentAt?, alarmCount, title, alarms[]}`. `status`: `queued`, `sending`, `sent`, `failed` (will be retried: 30 s, 1 min, 2 min, 4 min, 8 min, then every 15 min), `dead` (gave up: a permanent error such as a rejected password or a 4xx answer, or one hour of failures), `suppressed`. Error text never contains a secret.

Server-side settings (environment or YAML): `VDCM_MON_PUBLIC_BASE_URL` (`public_base_url`) is the address the links in messages point at; without it messages carry no link. Channels are guarded against server-side request forgery when they connect: loopback, link-local (including the cloud metadata address), unspecified and multicast addresses are refused; private ranges are allowed unless `VDCM_MON_NOTIFY_BLOCK_PRIVATE=true`; `VDCM_MON_NOTIFY_ALLOW_LOOPBACK=true` (or `VDCM_MON_ALLOW_LOOPBACK_TARGETS`) opens 127.0.0.0/8 for development; `VDCM_MON_NOTIFY_ALLOW_HOSTS` is an optional comma-separated allow-list of host names (`*.example.com`) and addresses. Redirects are not followed.

### 3.10 Alarm-settings audit

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET, POST | `/alarm-settings/profiles` | E / A | Profiles of required alarms |
| GET, PUT, DELETE | `/alarm-settings/profiles/{id}` | E / A / A | |
| GET | `/alarm-settings/audit` | E | Per vDCM and alarm: expected vs actual, `compliant`. Filters: `vdcmId`, `compliant`, `scope` (`node`, `xgress`, `vmfp`, `thumbnail`) |
| POST | `/alarm-settings/audit/run` | E | Re-read settings now for selected vDCMs |
| POST | `/alarm-settings/remediations` | A | `{vdcmIds, profileId, items?: [...], confirm: "<device name>" }` → job; each change is audited with before and after |
| GET | `/alarm-settings/remediations/{id}` | A | Job result per vDCM and alarm |
| GET | `/alarm-settings/catalogue` | E | Union of alarm names and IDs seen across the fleet, with how the alarm policy classifies each |

### 3.10a Monitoring readiness (implemented in `internal/readiness`)

What a vDCM needs switched on for the monitor to see it, and a way to switch it on where the operator sees the problem (device detail page, the Thumbnails tab of a service, the device list). Three items:

| Item | Wanted state | Written resource | Stored fact it is judged from |
|---|---|---|---|
| `alarms` | every alarm of the default audit profile has `enable` and `enableNorthbound` (§3.10, C-6) | `PATCH /api/v2/AlarmSettings/{Node|Xgress|vMFP}` (§7.3) | last alarm-settings audit |
| `thumbnails` | `thumbnail.enable = true` | `PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail` (§7.3) | `facts.thumbnailEnabled` of the last audit |
| `metrics` | REST metrics exposed: `RestConfig.ApiMetricsMode` is not `Disabled`; the monitor sets `DataPreloadAndParse` | `PATCH /api/RestConfig` with `{"ApiMetricsMode":"DataPreloadAndParse"}` (§7.3) | last read of `GET /api/RestConfig` (table `vdcm_metrics_exposure`, refreshed with every audit and every check) |

"Metrics exposure" is `RestConfig.ApiMetricsMode`, the only metrics switch of the vDCM API that the documentation marks "Can be changed with PUT/PATCH" and that gates the metrics the monitor's REST transport reads (`/metrics/system[/info]`, `/metrics/application[/info]`, `409` while `Disabled`; see §7 and OPEN_QUESTIONS A-21). `AppSettings/Node/Diagnostics` is not used: its `prometheus` block (`enable`, `serverIP`, `serverPort`, `serverStatus` Registered/NotRegistered, `remoteWrite`) configures the device's push to a Prometheus server, `localPrometheus` is read-only, and `logMetrics` is an undocumented boolean. The lab devices are scraped on ports 9123 and 9103 while their `ApiMetricsMode` is `Disabled`, so those scrapes do not depend on the setting. A device in `SingleRequest` or `DataPreload` already counts as exposed and is never rewritten.

`GET /vdcms/{id}/readiness` (V) answers from stored facts only and never contacts the device: `{vdcm:{id,name,mgmtHost,enabled,hasPrivilegedCredential?}, overall, canEnable, canEnableCode?, canEnableReason?, checked, items:[{item, label, state, reasonCode?, reason?, current?, wanted?, change?, source, checkedAt}]}`. `state` is `ok`, `needs_enable`, `unknown` (not read yet or the read failed) or `not_supported` (no default profile, a required alarm the device lacks, a release before V22_02_00 without `ApiMetricsMode`). `source` is `audit`, `rest_config`, `live` or `none`. A viewer gets the summary (`item`, `label`, `state`, `source`, `checkedAt`); an engineer the full body, including `change` (the exact request that would be written) and whether a privileged credential exists.

`POST /vdcms/{id}/readiness/check` (E) reads the device now with the **read** credential (the alarm-settings audit, which also stores its result, and `GET /api/RestConfig`) and answers the same body with `checked: true` and `source: live`. It writes nothing to the device. Errors: `409` disabled vDCM (`errors[0].code = vdcm_disabled`) or an audit already running, `502`/`504` device unreachable, rejected account or slow.

`POST /vdcms/{id}/readiness/enable` (E; **A when `items` contains `alarms`**, except a dry run, which only reads) with `{items:["alarms","thumbnails","metrics"], confirm:true, reason, dryRun?}`: `reason` is 3..500 characters, `confirm` must be `true` unless `dryRun`. The run reads the device with the read credential, plans the writes from that fresh read, and performs them through the remediation machinery of §3.10 (privileged credential only, the read credential is never used to write, one write per setting, each re-read and compared, idempotent: nothing is sent for a setting the device already has). Only the chosen items are touched. Answer `200` (`207` when an item failed or could not be confirmed) with `{vdcm, dryRun, status, items:[{item,label,status,message,before?,after?,changes?:[{scope,name,before,after,error?}]}], readiness}`; item `status` is `done`, `unchanged`, `failed`, `unverified` (written, but the device did not show the value when read back) or, for a dry run, `planned`. `status` of the run is the most serious item status. Items fail independently. The run is refused with `409` before any write and with `errors[0].code`: `vdcm_disabled`, `rest_down` (the registry's REST state is not `up`), `no_privileged_credential` (not needed for a dry run), `no_master_key`, `busy` (another switch-on or audit of the vDCM runs: one at a time per vDCM); `502`/`504` (`read_failed`, `timeout`) when the device cannot be read; `404` unknown vDCM; `403` (`admin_required`) for `alarms` below administrator; `422` for a bad body. A real run writes one audit entry `vdcm.enable_monitoring` (`before`: `vdcmId, vdcmName, mgmtHost, items, reason`; `after`: `status`, `results[]` with item, status, before, after, message) plus the existing per-setting records (`alarm_settings.patch`, `rest_config.patch`), each carrying the reason; no credential or token is part of any. After a run in which something was switched, the API process drops its 5-minute memory of the device's thumbnail switch and asks for a new discovery.

`POST /vdcms/readiness/enable` (E; A with `alarms`) takes the same body plus `vdcmIds` (1..50, no duplicates, UUIDs) and answers `{dryRun, items, results:[RunResult], totals:{vdcms,done,unchanged,planned,failed,unverified,refused}}` with one result per vDCM (a refused vDCM has `status: "refused"` and `refused:{code,message}`; `not_found` and `timeout` are added). It carries on after a failure, handles six vDCMs at a time and stops starting new ones after 100 s (those are refused with `timeout`; run it again for them).

### 3.10b Device software upgrade (implemented in `internal/upgrade`)

Upgrades the vDCM application software from the monitor: packages uploaded in resumable chunks, a plan that orders the
devices by strategy, a dry run (pre-flight), and a job that runs device by device as a state machine stored in the
database (it resumes after a restart of the monitor). Design, device API findings and what must be confirmed on a real
device: `docs/DESIGN_VDCM_UPGRADE.md`. There is **no OS upgrade**: the device API documents none for VMs (the
appliance-only `os_update` flag is always sent `false`). Roles: **E** reads, **A** for everything that changes a
device, uses the privileged credential, uploads or deletes a package, or hands out a settings backup.

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/upgrade/storage` | E | `{dir, totalBytes, freeBytes, maxPackageBytes, minFreeBytes, maxChunkBytes, usedBytes, error?, warning?}` of the package directory |
| GET | `/upgrade/packages` | E | `{items:[Package]}`, newest first |
| POST | `/upgrade/packages` | A | `{fileName, sizeBytes, sha256?, version?}` → `201` Package (`state: uploading`) |
| GET | `/upgrade/packages/{id}` | E | Package with `receivedBytes` read from disk: the resume point |
| PUT | `/upgrade/packages/{id}/content?offset=N` | A | one chunk, raw body (≤ 32 MiB), optional header `X-Chunk-SHA256` → Package |
| DELETE | `/upgrade/packages/{id}` | A | `204`; `409` while an unfinished job uses it (a finished job keeps the row, the bytes go) |
| POST | `/upgrade/plan` | E | JobRequest → `{strategy, targets:[Target], waves, warnings[]}`; stored facts only, no device contact |
| GET | `/upgrade/jobs?vdcmId=` | E | `{items:[Job]}`, newest 50, optionally those that include a device |
| POST | `/upgrade/jobs` | A | JobRequest → `201` Job (`state: planned`); contacts no device |
| GET | `/upgrade/jobs/{id}` | E | Job |
| GET | `/upgrade/jobs/{id}/events` | E | `{items:[{at, vdcmId?, level: info|warning|error, message}]}` (newest 500, oldest first) |
| POST | `/upgrade/jobs/{id}/preflight` | A | the dry run: reads each device with its privileged credential, writes nothing → Job with `preflight` |
| POST | `/upgrade/jobs/{id}/start` | A | `{confirm:true, reason?, startAt?, maintenanceWindowId?, muteAlarms}` → `202` Job (`running` or `scheduled`) |
| POST | `/upgrade/jobs/{id}/continue` | A | after the switch-over gate: `{force, acknowledgeOnAir}` → `202` Job |
| POST | `/upgrade/jobs/{id}/cancel` | A | Job; a running job stops at the next safe point |
| GET | `/vdcms/{id}/backups` | E | `{items:[Backup]}` settings backups of the device, newest first |
| POST | `/vdcms/{id}/backups` | A | pull a settings backup now (a read of the device) → `201` Backup |
| GET | `/upgrade/backups/{id}/download` | A | the `.tgz` (`application/gzip`, `Content-Disposition: attachment`, `X-Content-SHA256`); audited |

**Package** `{id, fileName, sizeBytes, receivedBytes, state: uploading|ready|failed, expectedSha256?, sha256?, version?,
error?, createdBy, createdAt, completedAt?, inUse?[]}`. `fileName` must be a plain `.zip` name (the device accepts only
.zip). Creation is refused with `422` when the size is over `VDCM_MON_UPGRADE_MAX_BYTES` and with `507` when the disk
would keep less than `VDCM_MON_UPGRADE_MIN_FREE_BYTES`; `503` when no package directory is configured. A chunk must start
at `receivedBytes`: otherwise `409` with `errors[0] = {field: "offset", message: "<receivedBytes>"}`, so the client
resumes there. A chunk whose `X-Chunk-SHA256` differs is `422` and not kept; when the last byte is in, the SHA-256 of the
whole file is compared with `sha256` (`422`, `state: failed`, the file deleted, when it differs).

**JobRequest** `{name?, packageId, vdcmIds[1..50], reason (1..500), options}`; **options** `{strategy: single|ha_rolling|
rolling|bulk, maxUnavailable? (rolling, default 1), soakSeconds? (absent 300, 0 none), onFailure?: stop|continue,
switchover?: gate|rely_on_failover, allowOpenAlarms?, acknowledgeOnAir?, cleanupDevice? (default true),
rebootTimeoutSeconds? (default 1800)}`. `bulk` and `rely_on_failover` are `422` (`acknowledgeOnAir`) without
`acknowledgeOnAir: true`. The plan puts the device of each pair that is not active first (backup role first when the
state is unknown), never two devices of a pair in one batch, and with `ha_rolling` marks the active device
`needsSwitchover`.

**Job** `{id, name, packageId, package?, options, state: planned|scheduled|running|paused|succeeded|failed|cancelled,
message?, reason, createdBy, createdAt, startedBy?, startAt?, startedAt?, finishedAt?, maintenanceWindowId?,
currentWave, preflight?, targets:[Target]}`. **Target** `{vdcmId, name, mgmtHost, wave, haGroupId?, haGroupName?,
haRole, wasActive, needsSwitchover, phase: pending|preflight|backup|upload|install|restart|verify|soak|cleanup|done,
state: waiting|running|awaiting_switchover|succeeded|failed|skipped|cancelled, progress (0..100 in upload and install),
message?, versionBefore?, versionAfter?, backupId?, startedAt?, finishedAt?, phaseSince?, devicePackage?}`.
**preflight** `{at, ok, devices:[{vdcmId, name, ok, softwareVersion?, osVersion?, freeDiskBytes?, checks:[{id, label,
status: pass|warn|fail|unknown, message}]}]}`; check ids `enabled, credential, busy, package, package_device, reachable,
version, device_disk, alarms, services, maintenance, ha, partner`.

`start` is `422` without `confirm: true`, without a pre-flight, with one older than 30 minutes or with a failed one, and
when a device lost its privileged credential; `409` when the job is not `planned`. A job paused at the switch-over gate
continues with `continue`: without `force` the engine reads the gated devices again and pauses again if one is still
active; `force: true` needs `acknowledgeOnAir: true`. With `muteAlarms` the job opens a maintenance window over its
devices when it starts and ends it 5 minutes after the job.

Audit actions: `upgrade.package_upload`, `upgrade.package_delete`, `upgrade.job_create`, `upgrade.preflight`,
`upgrade.job_start`, `upgrade.job_continue`, `upgrade.job_cancel`, `upgrade.device` (per device: versions before and after,
state, message), `upgrade.job_finish`, `upgrade.backup`, `upgrade.backup_download`. No credential is part of any.

Device calls (adapter `vdcm.Upgrader`, privileged credential only, own allow-list): `GET /State`, `GET
/api/v2/AppSettings/Node/Configuration/Base`, `GET /api/v2/Node/Status`, `GET /api/v2/AppSettings/SettingsBackup`, `GET
/api/v2/AppSettings/Installers`, `POST /api/v2/Upload/Installers?file_name=` (raw octet-stream, streamed), `PUT` and
`DELETE /api/v2/AppSettings/Installers/{id}`, and `GET` of the install's `follow_url` (https, the device's own address,
path `/api/v1/status_update`, no credentials).

### 3.11 Reports

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/reports/availability` | V | `?from&to&groupBy=service|tag|haGroup|vdcm|deviceTag` |
| GET | `/reports/top-offenders` | V | By incident count and by downtime |
| GET | `/reports/failovers` | V | Failovers and switch-backs per service |
| GET | `/reports/{name}.csv` | V | CSV of the same data |

All reports take `from` and `to` as above (default last 30 days; a `to` in the future is cut at now), and the filters `tag` (case-insensitive), `vdcmId`, `haGroupId`, `serviceId`, `q` (name or channel ID contains) and `deviceTag` (repeatable, §3.5a: a service is in the report when any of its devices carries one of the tags; a vDCM row when the device does). Roles: viewer for all. **CSV:** `Accept: text/csv`, `?format=csv`, or the path `/reports/{name}.csv`; fields starting with `= + - @` are prefixed with `'` so that a spreadsheet does not run a device name. `Content-Disposition: attachment`.

How the figures are defined (`internal/sla`):

- **Availability** = (OK + WARNING seconds) / (OK + WARNING + ALARM seconds). `MAINTENANCE` (inside a maintenance window, evaluated with the recurrence rules of `internal/maintenance`) and `UNKNOWN` are left out of the ratio and reported on their own; `includeMaintenance=true` counts maintenance as available and `unknownAsDown=true` counts UNKNOWN as downtime. A fraction 0..1; `null` when no second of the period was monitored.
- **Not monitored.** The health history is the table `state_interval`, which stays open while the monitor is stopped, so the monitor also records when it was computing health (`sla_coverage`, a heartbeat of the health updater, gaps over 3 minutes split it). Time outside coverage and time before a subject's first recorded state is `unmonitoredSeconds`, never available time. **There is no backfill: availability starts at the first heartbeat after deployment** (`collectingSince`), and a subject with no history has `hasData: false` and no figure.
- **Outage** = an unbroken stretch of ALARM time after coverage and maintenance are applied. `outages` counts outages that **started** in the period; `mttrSeconds` is the mean full length of outages that were **restored** (went back to OK or WARNING) inside the period. An outage cut off by a monitor stop, a maintenance window or a change to UNKNOWN is not restored. Both attributions make a month equal the sum of its days (`kpi_daily`).
- Periods over 8 days use the daily roll-ups (`kpi_daily`, `kpi_vdcm_daily`) for whole UTC days and the state history for the partial days at the ends and for any day without a final roll-up. `erroredSeconds` (increase of `vdcm_svc_in_err_secs_total`) is **not computed**; the field is `null` and a note says so.

`GET /reports/availability?groupBy=service|tag|haGroup|vdcm|deviceTag` (default `service`; `tag` groups by the **service** tags; `deviceTag` groups the services by the tags of their devices: a device counts in the row of **every one of its tags**, so a service whose devices carry several tags is in several rows and the rows can add up to more than the total, which `totals` counts once per service, and a note says so; the row key is the tag in lower case (`tag:none` for a tag that is itself spelled none) and its name the most frequent spelling; services with a device that has no tag are also in the row with key `none` and name `Untagged`; with a `deviceTag` filter only the selected tags (and Untagged for `none`) are rows; `groupBy=location` no longer exists and is `400`; `vdcm` uses the health of the device itself; a service with several tags counts in each tag group, services in no HA group are left out of `haGroup` with a note) answers `{from, to, groupBy, policy, items, total, totals, collectingSince, notes}`, worst availability first, rows without a figure last. A row: `key, name, serviceId?, vdcmId?, count, availability, hasData, collectingSince, periodSeconds, monitoredSeconds, coverage, okSeconds, warningSeconds, alarmSeconds, unknownSeconds, maintenanceSeconds, unmonitoredSeconds, outages, outageSeconds, longestOutageSeconds, restored, mttrSeconds, failovers, incidents, worstIncidents[3] {id, title, severity, openedAt, resolvedAt?, durationSeconds}, erroredSeconds`. `worstIncidents` and `incidents` read the `incident` and `incident_service` tables (for a vDCM: incidents whose root entity is on it) and are empty until incidents exist.

`GET /reports/top-offenders?by=downtime|incidents&kind=service|vdcm&limit=10` (limit at most 200) answers `{from, to, by, items:[{kind, id, name, incidents, outages, downtimeSeconds, longestOutageSeconds, availability}], notes}`; subjects with neither an incident nor downtime are not listed.

`GET /reports/failovers` answers `{from, to, items:[{serviceId, name, failovers, switchBacks, last}], events:[{at, serviceId, name, kind, stage, from, to, source}], notes}` (`eventLimit`, default 500). A failover is a change of the active hop of a stage between consecutive stored versions of the service path (to a backup or pool leg; to the main leg it is a switch-back), plus any `failover` or `switch_back` rows in `event`. A stage that is an `active_active` pair (`hop.ha_mode`, §3.5 *HA group mode*) has no failover: neither a device dropping out and coming back nor the mode being turned on or off is counted. CSV: the per-service table, or the events with `view=events`.

### 3.12 Administration

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET, POST, PATCH, DELETE | `/users`, `/users/{id}` | A | Local users, role, disable |
| GET, POST, DELETE | `/api-tokens`, `/api-tokens/{id}` | A | Tokens with role and expiry; value shown once |
| GET, PUT | `/alarm-policy` | A | `{classes: [{category, raiseSoakS, clearSoakS, flapCount, flapWindowS, flapHoldS}], overrides: [...]}`. GET also lists the per-alarm overrides (`alarm_policy`: alarm ID or name, the timing columns that are set). PUT changes the listed categories (`*` is the fallback), validates ranges, is audited and is seen by the engine within 30 s. The mapping of an alarm to a category and severity can be overridden per alarm, see §3.12.7 |
| GET, PUT, DELETE | `/alarm-policy/alarms`, `/alarm-policy/alarms/{key}` | E | Per-alarm overrides of severity, category, soak and flap parameters with the effective values (§3.12.7) |
| GET, PUT | `/threshold-rules` | A | Rule catalogue and overrides |
| GET, PUT | `/settings` | A | Poll intervals, flap parameters, placeholder channel IDs, OIDC, SMTP (retention is `/admin/retention`, §3.12.5) |
| GET, POST, PATCH, DELETE | `/alarm-masks` | E | Alarm masks (§3.12.4) |
| GET, PUT, POST | `/admin/retention` | A | Retention periods, run now, effective metrics retention (§3.12.5) |
| POST, GET | `/admin/purge` | A | Purge history of services or everything (§3.12.6) |
| GET | `/system/health` | E | Roles, leases, lag, store status, versions |
| GET | `/audit-log` | A | Filters: `actor`, `action`, `target`, `from`, `to` |
| GET | `/jobs/{id}` | E | Status of asynchronous jobs (discovery, import test, remediation) |
| GET | `/healthz`, `/readyz`, `/metrics` | – | Probes and self-metrics (outside `/api/v1`) |

#### API tokens (`/api-tokens`, admin, signed-in session only)

| Method | Path | Body | Answer |
|---|---|---|---|
| GET | `/api-tokens` | | `{items: [{id, name, role, createdAt, createdBy, expiresAt, expired, lastUsed}]}`; never a value or a hash |
| POST | `/api-tokens` | `{name, role, expiresInDays?}` (name: 1 to 64 letters, digits, space, `.`, `_`, `-`; 1 to 365 days, default 90) | `201 {token: "vmt_…", item}`; **the value is only in this answer**; `409` name taken; `422` with `errors[]` |
| DELETE | `/api-tokens/{id}` | `{confirm: "<token name>"}` | `204`; `422` without the matching name |

A token is sent as `Authorization: Bearer vmt_…`, is not subject to CSRF checks, and has the role it was created with. A token cannot call `POST` or `DELETE` on this resource (403). Audit records: `token.create` (role, expiry), `token.revoke`.

#### Rate limits

Search, exports (`/vdcms/export.xlsx`, `/audit-log/export.csv`), `/vdcms/import`, `/reports/*`, `/metrics/query` and the `…/test` endpoints are limited per caller (session, token or address) and minute. Over the limit: `429` problem document with `Retry-After` (seconds). Normal use does not reach them.

#### 3.12.1 Users

All routes need the `admin` role. Passwords are write-only: no response contains one, and the audit log never stores one.

| Method | Path | Body | Result |
|---|---|---|---|
| GET | `/users` | | `{items: [User]}` |
| POST | `/users` | `{username, displayName?, email?, role, password}` | `201 User`; `409` name taken; `422` with `errors[]` per field |
| PATCH | `/users/{id}` | any of `{displayName, email, role, disabled}` (`password` is still accepted; prefer reset-password) | `200 User`; ends the user's sessions on a role change, disabling or password change |
| POST | `/users/{id}/reset-password` | `{password}` | `200 User`; ends the user's sessions (your own other sessions when you reset yourself) and lifts a login lock |
| DELETE | `/users/{id}` | `{confirm: "<username>"}` | `204`; `422` without the matching confirmation |

`User` is `{id, username, displayName, email, role, disabled, locked, createdAt, lastLoginAt, passwordChangedAt}`; the last two are `null` until the event has happened.

Rules, enforced by the server against the password policy in force (§ Settings, *Password policy*; the UI reads it and mirrors it): by default a password has 12 to 256 characters, does not contain the user name, is not on a short list of common passwords or one repeated character, and is either 20 characters or longer or mixes at least three of lower case, upper case, digits and symbols. An administrator can relax or tighten these rules; the policy applies only when a password is set. An administrator cannot change their own role, disable or delete themselves (`409`), and the last enabled administrator cannot be demoted, disabled or deleted (`409`). The last rule is serialised per process; two API replicas changing two different administrators at the same instant are not covered.

Audit actions: `user.create`, `user.role_change`, `user.disable`, `user.enable`, `user.password_reset`, `user.update` (display name, email), `user.delete`; also `auth.login`, `auth.login_failed`, `auth.account_locked`, `auth.logout`.

#### 3.12.2 Audit log

Administrators only. Entries are written by `auth.Service.Audit`, which masks the value of any field whose name looks like a secret (`password`, `token`, `secret`, `apiKey`, `credential`, `hash`, `webhook`, ...) before the row is stored; the writers also pass only fields they mean to record.

| Method | Path | Result |
|---|---|---|
| GET | `/audit-log` | `{items: [Entry], total, totalCapped, nextCursor?}`, newest first |
| GET | `/audit-log/{id}` | One entry with `before` and `after` |
| GET | `/audit-log/facets` | `{actors, actions, categories}` seen in the last 90 days, for the filter bar |
| GET | `/audit-log/export.csv` | Same filters; CSV (`id,time,actor,ip,action,target,before,after`), at most 50 000 rows (`X-Export-Truncated: true` when cut); cells starting with `= + - @` are prefixed with `'`; the export is itself audited as `audit_log.export` |

Filters: `actor` (exact), `action` (exact, or a prefix when it ends in `*`), `category` (the part of the action before the first dot: `vdcm`, `user`, `auth`, `alarm_settings`, ...; the table has no separate target type), `target` (substring), `q` (substring of actor, action or target), `from` (inclusive) and `to` (**exclusive**: an entry stamped exactly at `to` is not returned) as RFC 3339, `limit` (1 to 200, default 50), `cursor` (opaque, keyset pagination). `Entry` is `{id, at, actor, ip, action, category, target, hasBefore, hasAfter}` plus `before`, `after` on the detail. `total` stops at 10 000 (`totalCapped`).

The audit `to` is exclusive, unlike `to` on reports, history, availability, alarms and incidents (inclusive). The web UI, whose shared time window (UI_DESIGN §3.5a) is inclusive, converts in one function (`rangeForApi` with `exclusiveTo`, `web/src/lib/timeWindow/apiRange.ts`): it sends the window end plus 1 ms, for the list and for `/audit-log/export.csv`. The same applies to `GET /notifications/deliveries`, whose `to` is `created_at < to`.

#### 3.12.3 System health and self-metrics

Implemented in `internal/selfmon`. All figures describe the process that answers: a process that does not run the collector or engine role reports those roles under `absentRoles` and has no loops to show.

| Method | Path | Role | Result |
|---|---|---|---|
| GET | `/admin/system` (alias `/system/health`) | engineer | The full report below |
| GET | `/health-summary` | viewer | `{status, checkedAt, issues[]}` for the global banner |
| GET | `/metrics` (outside `/api/v1`) | loopback caller, or engineer with a session or API token | Prometheus text format |

`status` is `ok`, `degraded` (a warning) or `critical`. Critical: the database or the metrics store (when configured) does not answer, or a critical loop is stale. A loop is stale after three of its intervals without a finished run; for per-vDCM loops, three back-off periods (60 s) when their interval is shorter, because a loop that fails everywhere runs only that often. Critical loops: `liveness`, `inventory`, `alarm_cursor`, `alarm_open`, `svc_metrics`, `host_metrics`, `monitor_state`, `correlation`, `path`, `health_updater`; `alarm_audit` is informational. Warnings: a loop whose last run failed, the metrics writer failing three writes in a row or dropping samples in the last 10 minutes, half or more of at least three polled vDCMs failing, pending migrations, a notification older than 5 minutes in the queue.

Report members: `status`, `checkedAt`, `issues[{code, severity, message}]`, `version`, `buildTag`, `goVersion`, `startedAt`, `uptimeSeconds`, `roles`, `absentRoles`, `database{ok, latencyMs, error?, schemaVersion, migrationsPending}`, `tsdb{configured, ok, latencyMs, error?, writer{queuedBytes, queuedChunks, samplesQueued, samplesSent, samplesDropped, samplesRejected, failures, consecutiveFailures, lastSuccess, lastError?, targets}}`, `loops[{name, kind, critical, intervalSeconds, staleAfterSeconds, status, lastRunAt, lastSuccessAt, lastDurationMs, lagSeconds, runs, errors, lastError?, targets?, failingTargets?}]`, `vdcms[{id, name, errorRate, runs, breakerOpen, lastError?, lastActivity, polls{liveness, svc_metrics, host_metrics: {runs, errors, avgMs, p95Ms, lastMs, lastOk}}}]` (worst first; computed over the last 60 runs of each loop), `vdcmsPolled`, `vdcmsFailing`, `notifications{available, queue?{depth, oldestAgeSeconds, deadLast24h}}` (`available: false` when the queue table is absent), `alarms{<severity>: count}`. The report is cached for 5 seconds.

`/metrics` series (prefix `vdcm_monitor_`): `build_info`, `start_time_seconds`, `uptime_seconds`, `status`, `database_up`, `database_latency_seconds`, `tsdb_up`, `tsdb_latency_seconds`, `tsdb_buffer_bytes`, `tsdb_buffer_chunks`, `tsdb_samples_sent_total`, `tsdb_samples_dropped_total`, `tsdb_samples_rejected_total`, `tsdb_write_failures_total`, `tsdb_consecutive_failures`, `loop_runs_total`, `loop_errors_total`, `loop_last_run_timestamp_seconds`, `loop_last_success_timestamp_seconds`, `loop_last_duration_seconds`, `loop_lag_seconds`, `loop_stale` (label `loop`), `vdcm_poll_error_ratio`, `vdcm_poll_duration_seconds` (labels `vdcm_id`, `vdcm`, `loop`), `alarms_open{severity}`, `notification_queue_depth`, `notification_oldest_age_seconds`. A forwarded request (`X-Forwarded-For`) is never treated as loopback; a reverse proxy on the same host must not forward `/metrics`.

#### 3.12.4 Alarm masks

Implemented in `internal/mask`. A mask stops a known alarm from being **stored**: the alarm never reaches the `alarm` table, so it shows in no list, changes no service health, opens no incident and produces no notification. Engineers and above (the `engineer` role) manage masks; every write is audit-logged (`alarm_mask.create`, `alarm_mask.update`, `alarm_mask.delete`).

| Method | Path | Body | Result |
|---|---|---|---|
| GET | `/alarm-masks` | | `{items: [Mask], total}`, newest first |
| POST | `/alarm-masks` | `{selector, scope, reason, expiresAt?}` | `201 {mask, closedAlarms}`; `422` with `errors[]` per field (`selector`, `selector.alarmId`, `selector.name`, `selector.pid`, `selector.port`, `selector.detail`, `scope.kind`, `scope.entityId`, `scope.vdcmId`, `scope.serviceId`, `reason`, `expiresAt`); `422` when the vDCM, entity or service does not exist |
| POST | `/alarm-masks/dry-run` | `{selector, scope}` (no reason needed) | `200 {scope, openAlarms, alarms[≤50], entities[≤50]}`; nothing is written |
| PATCH | `/alarm-masks/{id}` | any of `{selector, scope, reason, enabled, expiresAt}` (`expiresAt: null` removes the expiry; a `selector` or `scope` replaces the whole one and is validated like on create; hit counters stay with the rule) | `200 {mask, closedAlarms}`; open alarms the edited rule now covers are closed |
| DELETE | `/alarm-masks/{id}` | | `204` |

`selector` is `{alarmId?, name?, pid?, port?, detail?}`: the vDCM alarm ID (`alarm.type_id`) and/or the alarm name (case-insensitive; the monitor's own alarms such as `ts_loss` have a name only), at least one of them; both given means both must match. It can be narrowed by `pid` (the `PID` of the alarm's measure detail, or the last field of the identity key when the device puts it there), `port` (the port of the detail key `TS`, `0.0.0.0:25007`, or the port number of the identity key) and `detail` (exact values of other measure-detail keys, for example `{"Source IP": "10.0.0.1"}`, at most 8). A status-derived `ts_loss` counts as the device's alarm 55 "TS Loss": a mask for either catches both.

`scope` is `{kind, vdcmId?, entityId?, serviceId?}` with `kind` one of:

* `vdcm`: alarms on one vDCM (`vdcmId`), optionally only those bound to one entity of it (`entityId`).
* `service`: alarms bound to any live member entity of the **merged service** the service (`serviceId`) belongs to: its own entities and those of every service that reads the same input service (§3.3 "Attached to a merged service"), on any vDCM they span. The stored `serviceId` stays the one id that was picked; the group is read when the cache expands the scope (every 30 seconds), so a service that joins or leaves is followed, and a retired service covers nothing.
* `source`: alarms bound to the entity (`entityId`, normally a source or an input) **and everything correlated to it**. The set is the entity, plus every entity reachable from it over correlation links with status `auto` or `pinned` (either direction, transitively: the chain of vDCMs the stream travels through), plus all live members of every service any of those entities belongs to (applied once, after the link walk). It is cut at 2 000 entities (`scope.truncated`). The services and links are read as they are when the cache refreshes, so a changed correlation moves the scope within seconds. An alarm that is not bound to an entity never matches a `source` or `service` scope.

`Mask` is `{id, selector, scope, reason, createdBy, createdAt, updatedAt, expiresAt, enabled, hits, lastHitAt, status, scopeRefs}`. `status` is `active`, `disabled` or `expired`. `hits` counts the observations that were dropped (a device that keeps reporting an open alarm is dropped once per poll), written in batches every 10 seconds, with a per-day history in `alarm_mask_hit_daily` (trimmed by retention `alarm_mask_hits`). `scopeRefs` is `{vdcmName?, entityName?, entityKind?, entityVdcmName?, serviceName?, serviceMemberCount?, gone?}`; for a service scope `serviceName` is the merged name and `serviceMemberCount` the number of services in it (absent for other scopes). The dry run of a service scope also lists `scope.services[{id, name}]`, every service the mask covers.

How it takes effect: the collector roles consult an in-memory cache (`mask.Cache`) that is refreshed every 5 seconds and at once when the same process changes a mask (a mask written through another API process reaches the collectors within 5 seconds). The hook sits in `Ingestor.raise` (device alarms, from the open set and the history) and in `Monitor.Reconcile` (status-derived and monitor alarms, which are removed from the wanted conditions). On create, enable or extension, the open alarms the mask covers are closed in the same request: `state = cleared`, `clear_reason = masked`, `masked_by` = the mask, the mask's id, reason and scope copied into the alarm's `detail.maskedBy`, and one `alarm_event` (`cleared`, source `rule`, payload `{reason: "masked", maskId}`), so the closure stays explainable after the mask is deleted. The engine role also sweeps every 30 seconds and closes alarms a collector stored in the seconds before it knew of the mask. An alarm masked while the mask exists is not remembered: when the mask is disabled, deleted or expires, the next poll raises it again if the device still reports it open.

#### 3.12.5 Retention

Implemented in `internal/retention`. Admin only. Retention is a period in days per kind of data; 0 keeps it forever. The engine role runs the job when no run started in the last 24 hours (checked every 10 minutes, first check a minute after start; a failed run is retried after an hour); `POST /admin/retention/run` starts one at once. A run takes a cross-process advisory lock, so two never overlap, and applies each policy in batches of 5 000 rows, each batch its own transaction with `lock_timeout` 3 s and `statement_timeout` 60 s and a 250 ms rest between batches; one policy gets at most 10 minutes per run (what is left follows in the next run). Old monthly partitions that are empty are dropped; the job also creates the partitions for the previous and the next three months of the partitioned tables.

| Method | Path | Body | Result |
|---|---|---|---|
| GET | `/admin/retention` | | `{items: [Setting], etag, lastRun, running, runs[≤5], victoriaMetrics, scheduleEveryHours}`; the `ETag` header repeats `etag` |
| PUT | `/admin/retention` | `{items: [{key, days}]}`, header `If-Match: <etag>` | `200` as GET; `428` without `If-Match`; `412` when the settings changed since; `422` with `errors[]` (`items[i].key` unknown or duplicate, `items[i].days` negative, above 36 500, or below the policy's `minDays` and not 0) |
| POST | `/admin/retention/run` | | `202 {runId}`; `409` when a run is in progress |

`Setting` is `{key, title, description, group, days, defaultDays, minDays, custom, updatedAt, updatedBy}`. Built-in policies (key, default days): `alarm_history` (395: cleared alarms and their events), `incidents` (395: resolved incidents), `service_path_versions` (180: superseded versions; per service the current one and the one valid at the cut-off are kept), `service_health_history` (395: closed `state_interval` rows; the open interval is kept), `timeline_events` (395: `event`), `kpi_daily` (1 825), `alarm_settings_audit` (90: audit runs and findings of vDCMs no longer audited), `alarm_mask_hits` (180). Packages that own time-bound data add their own through `retention.Register` (see the package comment) and they appear here without any other change. The ETag covers the periods in force.

`victoriaMetrics` is `{configured, reachable, retention?, days?, error?, flag, deployVariable, explanation}`: the effective `-retentionPeriod` read from VictoriaMetrics' `/flags`. The monitor cannot trim metrics by age or change this value; it is set with `VM_RETENTION` in `deploy/compose` (default `90d`, the value the lab ran with; a bare number means months) and needs a VictoriaMetrics restart.

Audit actions: `retention.update` (`before`/`after`: days by key), `retention.run`.

#### 3.12.6 Purge

Implemented in `internal/retention` (`purge*.go`). Admin only. Removes the **recorded history** of one service, a group of services or everything. It is a dry run unless `dryRun` is `false`, and applying needs `confirm` equal to the `confirmWith` of the dry run (the service's name for one service, `purge N services` for several, `purge all data` for everything). **A service named in `scope.serviceIds` stands for its whole merged service** (§3.3 "Attached to a merged service"): the server expands the ids when it resolves the scope, so the plan lists, counts and purges **every** live member, and `N` in the confirmation is the number of services listed, not the number picked. A purge of services or of a filter that is carried out must also send `scope.expectDigest`, the `digest` of the plan that was reviewed: the server resolves the scope again (reading the groups now) and refuses when the services are not exactly those of the plan, so a purge never deletes more or fewer services than its preview showed.

| Method | Path | Body | Result |
|---|---|---|---|
| POST | `/admin/purge` | `{scope, includeMetrics?, dryRun?, confirm?}` | dry run: `200 {dryRun: true, plan}`; applying: `202 {dryRun: false, jobId, state, scope}`; `422` for a scope that names nothing or unknown services, or a `confirm` that does not match; `422` with `scope.expectDigest` (`required`) when a purge of services or a filter carries no digest; `409` with `scope.expectDigest` (`stale`) when the services it covers now differ from the previewed ones (a member joined or left in between; nothing is removed, preview again); `409` while another purge runs |
| GET | `/admin/purge/{jobId}` | | `{jobId, state: running\|done\|failed, startedAt, finishedAt, by, scope, outcome?}` (jobs are kept in memory, the last 20) |

`scope` is `{kind: "services", serviceIds[], expectDigest?}`, `{kind: "filter", tags?[], nameContains?, expectDigest?}` (a service with any of the tags and whose name contains the text; at least one of them; a filter is exact: the services it matches are the ones purged, not widened to their merged services, and the plan lists them) or `{kind: "all"}`. `plan` is `{scope{kind, services[{id, name, retired?}], requested[{id, name, serviceCount}], serviceCount, digest}, confirmWith, tables[{key, title, rows, estimated?, error?}], totalRows, metrics{enabled, selectors[], series, seriesCapped?, warning?}}`. `scope.services` is every service whose data is removed (for kind `services`: all live members of each merged service that was named, each by name and id, `retired` for a retired one); `scope.requested` (kind `services`) is what was named, each as its merged name with `serviceCount`; `scope.digest` identifies the exact set of service ids and goes back in `scope.expectDigest`. The plan counts rows for all of those services, and the execution uses the same list. Lists are never `null`.

What is removed, per table (a scoped purge is limited to the services' member entities and incidents): `alarm` (open and cleared; open alarms that are still open on the device come back at the next poll) and `alarm_event`; `incident` that concern only purged services (an incident shared with a kept service stays and loses its link); `notification_delivery`, `notification_attempt`, `notification_item` and `notification_alarm_state` rows of those alarms and incidents; `service_path` versions except the current; `state_interval` closed intervals of the services (the open one stays); `event` rows of the services; `kpi_daily`. A purge of everything also clears `kpi_vdcm_daily`, `sla_coverage` and the alarm-settings audit results (`alarm_settings_audit_run`, `alarm_settings_audit`), and the `event` and `state_interval` rows of vDCMs. **Configuration is never purged**: vDCMs and credentials, entities, services and their members, users and tokens, correlation links, rules and overrides, HA groups, alarm masks and their counters, alarm policies, thresholds, notification channels and rules, silences and maintenance windows, alarm-settings profiles, retention settings.

Metrics: with `includeMetrics` (default true) and a configured `tsdb_url`, the series are removed with VictoriaMetrics' `POST /api/v1/admin/tsdb/delete_series` (on every instance in `tsdb_extra_urls` too). Everything the monitor writes goes through `tsdb.Writer.Samples`, fed by the scrapers, and `scrape.Reduce` stamps each sample with `vdcm_id` and `source`; so `all` deletes `{vdcm_id!=""}` and leaves series without a `vdcm_id` alone. For services, the selectors are built from the member entities as the metrics catalogue joins them (`internal/metrics`): `{vdcm_id, TS=~…, service_id=""}` for series per transport stream, `{vdcm_id, TS, service_id=~…}` for service level series, `usertag` for processing services and `group_id` for packagers. Series per transport stream are shared by all programmes of a multi-programme stream and go with the first purged service. Without `tsdb_url` the metrics step is skipped and the response carries a `warning`. The monitor keeps writing: new samples appear again from the next scrape.

Audit actions: `admin.purge.start` (scope, service count and ids (the first 100), the ids that were picked in `requestedIds`, the scope `digest`, `includeMetrics`) and `admin.purge.result` (rows deleted per table, metrics outcome).

#### 3.12.7 Alarm policy overrides

Implemented in `internal/alarmpolicy`, with the layering in `internal/alarm` (`overrides.go`); table `alarm_override` (migration 00017). Engineer and administrator. The policy of docs/ARCHITECTURE.md §8.2 (alarm ID to category, severity, service-affecting) and the class policy of §3.12 stay the defaults; an override lays a few columns over them for **one kind of alarm**, identified by its vDCM alarm ID or, for an alarm without one, by its name (case-insensitive; an alarm that has an ID but no override of its own also matches a name override).

| Method | Path | Role | Purpose |
|---|---|---|---|
| GET | `/alarm-policy/alarms` | E | The catalogue with the settings in force. Filters: `q` (name, ID, key), `source` (`override` or `default`), `mapped` (`true`/`false`), `category` (the effective one) |
| GET | `/alarm-policy/alarms/{key}` | E | One entry (any valid key has one); `ETag` header |
| PUT | `/alarm-policy/alarms/{key}` | E | Set the override (replaces it as a whole); header `If-Match: <etag>` |
| DELETE | `/alarm-policy/alarms/{key}` | E | Reset to the defaults (remove the override); header `If-Match` |

`{key}` is `id:<alarm ID>` or `name:<base64url of the name, no padding>`; entries carry their `key`. The catalogue is the union of the alarm IDs the built-in classification knows, the alarms in the devices' alarm settings (the audit's `alarm_settings_audit`), the alarms the fleet raised in the last 90 days (open ones always) and the overrides, at most 2000 (`truncated`). It answers `{items, total, truncated, bounds, categories, severities}`. An entry: `{key, typeId?, name, mapped, default: Values, override: {severity, category, raiseSoakS, clearSoakS, flapCount, flapWindowS, flapHoldS, enabled, note, updatedAt, updatedBy} | null, effective: Values, sources, seen?: {total, open, lastSeen}, etag}` with `Values` = `{category, severity, serviceAffecting, raiseSoakS, clearSoakS, flapCount, flapWindowS, flapHoldS}`. `mapped` is false for an alarm the built-in classification does not know: it is classified from the severity the vDCM reports, as category `other` and not service-affecting, until an engineer classifies it. `default` is what applies without the override (the built-in classification, with the timing of its category from `alarm_class_policy`), `effective` what applies now, and `sources` says per field (`category`, `severity`, `serviceAffecting`, `raiseSoakS`, `clearSoakS`, `flapCount`, `flapWindowS`, `flapHoldS`) `default` or `override`. A timing column that the override leaves out follows the *effective* category's class policy. `serviceAffecting` is not a separate setting: it follows the category (`loss`, `etr290_p1`, `av`, `equipment`, `packager` and `timing` put a service in `ALARM` when the alarm is major or critical; the others only warn), so re-categorising an alarm is how an engineer makes it service-affecting or not.

**PUT body**: `{severity?, category?, raiseSoakS?, clearSoakS?, flapCount?, flapWindowS?, flapHoldS?, enabled?, note?, name?}`; a field that is left out or `null` inherits. At least one of the seven value fields must be set (otherwise `422`: use DELETE). Unknown fields are `400`. `enabled` (default `true`) false keeps the row but makes the defaults apply, so an edit can be tried without being lost. `name` labels an override of an alarm ID. Bounds (`422` with `errors[]` outside them; also returned as `bounds`): `severity` one of `critical`, `major`, `minor`, `warning`, `info`; `category` one of `loss`, `etr290_p1`, `etr290_p2`, `etr290_p3`, `av`, `redundancy`, `equipment`, `ca`, `packager`, `timing`, `licence`, `other` (alarms the monitor raises itself also use `reachability`, `discovery` and `system`; overrides do not apply to them); `raiseSoakS` 0 to **600** (the class policy allows 3600; an override that makes the monitor wait ten minutes to believe an alarm hides outages); `clearSoakS` 0 to 3600; `flapCount` 2 to 100; `flapWindowS` and `flapHoldS` 10 to 86400; `note` at most 500 characters. Putting the values the override already has changes nothing, writes nothing and is not audited (`changed: false`).

**Concurrency.** Every entry has an `etag`: `"r0"` when there is no override, otherwise `"r<revision>"`, where the revision comes from a sequence and changes at every write (so it also differs after a reset and a re-create). PUT and DELETE need `If-Match`: `428` without it, `412` when it is not the entry's ETag now (someone else changed or created it; reload and decide again). The answer carries the new `ETag`. Resetting an entry with no override (`If-Match: "r0"`) is `200` with nothing changed.

**Effect.** `GET` after `PUT` shows the change at once; the engine and the collectors apply it as follows. Alarm ingestion (`internal/alarm` `Ingestor`) classifies every new alarm, and refreshes the severity and category of a live one at its next poll, through the override cache (`alarm.PGOverrides`, refreshed from the table every 5 s, at once in the process that wrote); the lifecycle timer uses the override's soak and flap columns the same way (`alarm.OverrideParams`). In addition the write itself rewrites the stored `severity` and `category` of the alarms of that kind that have not cleared, in the same transaction, and records a `severity_changed` event (source `rule`, payload with the previous and the new values) on each, so the health refresh (every 5 s) and the incident engine see the change within one cycle and the alarm's history says why it changed. `reclassified` in the answer counts these alarms. Overrides apply to alarms the vDCMs report (`origin: vdcm`); the alarms the monitor raises itself (reachability, host health, status gauges) have fixed conditions and are not covered (listed with `origin: monitor`).

**What an override cannot do.** It never stops an alarm from being recorded: the alarm is stored, listed, timelined and audited whatever its severity (even `info`, which counts nowhere in health, or the longest raise soak, which only delays when a raised alarm starts to count: an alarm that ends inside its soak is still stored, as suppressed). Hiding alarms is what masks do (§3.12.4), with their own audit and expiry. Overrides also leave the ETR 290 baseline, the alarm-settings audit and the devices alone.

**Audit.** `alarm_policy.override.set` and `alarm_policy.override.reset`, target `alarm_override/id:<n>` (or `name:<name>`); `before` is the override as it was (null when there was none), `after` has the override, the `default` and `effective` values and `reclassifiedAlarms` (null override for a reset).

#### 3.12.8 Disk space

Implemented in `internal/diskhealth` (design: ARCHITECTURE §13.4). All additive.

| Method | Path | Role | Result |
|---|---|---|---|
| GET | `/system/storage` | viewer | The storage report below |
| GET | `/admin/storage/settings` | engineer | `{settings, meta{updatedAt, updatedBy?, custom}, etag, defaults, bounds, stages[], sampleSeconds, clearMarginPercent}`; `ETag` header |
| PUT | `/admin/storage/settings` | admin | The `settings` object (below), `If-Match` required (`428` without, `412` when stale, `422` with `errors[]` per field). Audited as `disk.settings.update` with the before and after values |
| GET | `/admin/storage/cleanup` | engineer | `{enabled, dryRun, stages[{id, title, description, keeps, effect, defaultOn, enabled}], actions[]}`: the stages in the order they are tried and the latest 50 actions |
| POST | `/admin/storage/cleanup` | engineer for a preview, admin for a real run | Body `{stage, dryRun}`; `dryRun` is required (a missing value is `422`: a request that forgets it must not delete). A preview answers `200` with the action. A real run answers `202` with the action (`status: "running"`) and continues in the background; `409` when another cleanup holds the lock; `403` for an engineer |

`GET /system/storage` members: `checkedAt`, `source` (`sampler`: the monitor's own one-minute loop; `on-demand`: measured for this request, because the loop runs in another process), `level` (`ok`, `low`, `critical`: the worst disk), `disks[]`, `postgres`, `victoriametrics`, `unmeasured[{volume, configured, reason}]`, `thresholds`, `clearMarginPercent`, `alarms[{name, severity, subject, openedAt, state}]` (the open disk alarms from the alarm table), `issues[{code, severity, message}]`, `sampleSeconds`, `cleanup{enabled, dryRun, last}`, `notices[]`.

* A **disk** is one filesystem, `{id, volumes[], method, path?, totalBytes, freeBytes, usedBytes, percentFree, readOnly?, components[{component, bytes}], level, forecast?}`. `id` is the volume names joined with `+` (`postgres+victoriametrics` when both data directories are on one filesystem, which is then counted once). `freeBytes` is what a non-root process can still write (df "Avail"); `percentFree = avail / (used + avail)`. `method` is `statfs` (the data directory mounted into the monitor, `VDCM_MON_DISK_PATHS`) or `vm-metrics` (VictoriaMetrics' own report, the fallback for its volume). `components` are PostgreSQL, VictoriaMetrics and `other` (everything else), and add up to `usedBytes`. `assumed` (optional) lists the volumes that `VDCM_MON_DISK_SHARED` put on this disk: their place here comes from the setting, not from a measurement.
* `forecast`: `{windows[{window, consumedPerDay, points, daysUntilFull}], daysUntilFull, basis, components, note}`. The windows are the least-squares fits of the free space over 24 hours and 7 days (history from VictoriaMetrics `vdcm_monitor_disk_*`; 24 hours also from the monitor's own memory); `consumedPerDay` is negative when the space grows; `daysUntilFull` is null when the space is not shrinking, when there is too little history (fewer than 6 points or less than 30 % of the window), or beyond five years. The headline is the shorter window. It is an **estimate at the current rate** and the UI says so.
* `postgres`: `{reachable, databaseBytes, clusterBytes, walBytes, walKnown, topTables[{name, bytes, rows}], error?}`: `clusterBytes` sums every database of the server (scratch databases occupy the disk too), the WAL is added when the role may read it, tables are rolled up with their partitions, indexes and TOAST. `victoriametrics`: `{reachable, dataBytes, series, retention, retentionDays, freeLimitBytes, readOnly, oldestSample, error?}`; `oldestSample` is the first sample of the monitor's own disk gauge (how far back the trend can be fitted), not of all data.
* `settings`: `{thresholds{warnPercentFree, warnFreeGiB, criticalPercentFree, criticalFreeGiB}, unknownMinutes, cleanup{enabled, dryRun, minMinutesBetweenStages, stages{retention_now, path_versions, logs, history, vacuum}, pathKeepDays, pathKeepVersions, logsDays, historyDays, vacuumMaxTableMiB}}`, stored in `app_setting` under `disk_health`. Defaults: warning below 20 % or 10 GiB free, critical below 10 % or 5 GiB; `unknownMinutes` 10; the master switch on, dry run off, 30 minutes between stages, stages `retention_now`, `path_versions` and `logs` on and `history` and `vacuum` off; 14 days / 20 versions, 30 days, 60 days, 512 MiB. Bounds: percentages 1 to 90 with critical below warning, sizes 0.5 GiB and up with critical below warning, `unknownMinutes` 2 to 1440, `minMinutesBetweenStages` 5 to 1440, the day counts 7 to 3650, `pathKeepVersions` at least 5, `vacuumMaxTableMiB` 16 to 8192. A stored value that no longer validates is ignored in favour of the defaults.
* An **action** is `{id, startedAt, finishedAt, trigger (auto|manual), actor, stage, dryRun, status (running|ok|error|skipped), rows, reason, freeBeforeBytes, result{rows, bytes?, tables{name: rows}, notes[], unfinished?}, error?}`. The stage `-` with status `skipped` is the single note per episode saying every enabled stage has run and the disk is still critical. Every action is one row in `disk_cleanup_action` (the latest 1000 are kept), one `audit_log` entry (`disk.cleanup`, actor the user or `system`, target `disk_cleanup_action/<id>`) and one timeline `event` of kind `disk_cleanup`.

**Alarms** (origin `monitor`, identity prefix `sys|`, `alarm_event.source` `rule`, category **`system`**, raised on the reserved system vDCM row `00000000-0000-0000-0000-00000000d15c` named "Monitor (system)", which is soft-removed so that no vDCM list shows it): `disk_space_low` (warning), `disk_space_critical` (critical; also when VictoriaMetrics has put itself into read-only mode) and `disk_unknown` (warning; a volume that is configured, or VictoriaMetrics when a metrics store is configured, could not be read for `unknownMinutes`). At most one of low and critical holds. A level is believed after 3 (low) or 2 (critical) samples in a row, one sample a minute, and ends after 5 samples in a row that are 3 percentage points and 10 % of the byte threshold above it. The subject reads `Disk 12 % free (2.8 GiB of 23 GiB): PostgreSQL 0.4 GiB, VictoriaMetrics 9.1 GiB`; the detail carries every disk with its components, the thresholds, the PostgreSQL and VictoriaMetrics sizes and the top tables at the moment of the raise (the detail of a live alarm is not rewritten). A notification rule selects them by category `system` (the rule form lists it as "Monitor system (disk space)") or by name. The category is not in the alarm-policy override list: overrides apply to alarms the vDCMs report.

`/health-summary` and `/admin/system` gain the issues `disk_space_low` (warning), `disk_space_critical` (critical), `disk_unknown` (warning) and `disk_postgres_unmeasured` (warning: no data directory is configured for PostgreSQL, so its disk is not monitored). They are read from memory, so they still answer when the database is the problem. The history is stored in VictoriaMetrics as `vdcm_monitor_disk_total_bytes{disk}`, `vdcm_monitor_disk_free_bytes{disk}`, `vdcm_monitor_disk_level{disk}` (0 ok, 1 low, 2 critical) and `vdcm_monitor_disk_component_bytes{disk,component}`, once a minute.

#### 3.12.9 Rebuild of discovery, services and paths

Implemented in `internal/rebuild` (design and verdict: `docs/DESIGN_REBUILD_DISCOVERY.md`); table `rebuild_job` (migration 00036). **Admin only, the dry run too** (it holds the lock of the service writers for a few seconds). It is **not a wipe**: no service, entity, link, path version or setting is deleted; a service keeps its ID, and with it its history, wherever its members are the same. Devices are only read (the normal discovery, GET requests).

| Method | Path | Body | Result |
|---|---|---|---|
| POST | `/admin/rebuild/plan` | `{rediscover, regroup}` | `200` plan (below). Nothing is written, no device is read |
| POST | `/admin/rebuild` | `{rediscover, regroup, digest, confirm}` | `202` job. `409` with `errors[{field: "digest", code: "plan_changed"}]` when a new dry run (made by the server for this request) differs from the reviewed one in its service changes or options (nothing is written: review the new plan); `409` with `{field: "job", code: "busy"}` while another run is in progress (in any process); `422` with `{field: "confirm", code: "mismatch"}` when `confirm` is not the plan's `confirmWith`. Unknown fields `400` |
| GET | `/admin/rebuild/jobs` | | `{items[JobSummary]}`, newest first, the latest 20 |
| GET | `/admin/rebuild/jobs/{id}` | | Job; `404` for an unknown id |
| GET | `/admin/rebuild/jobs/{id}/snapshot` | | The snapshot point of the run as a JSON download (`Content-Disposition: attachment`); `404` when there is none |

Options: `rediscover` reads every enabled device again first (skipped with a note when the process does not run the collector role); `regroup` forms the services as a fresh installation would from the stored inventory (the engine's sticky rules do not see the stored services; the result is reconciled with them only to keep their IDs), instead of the regular round.

**Plan**: `{options, computedAt, model, digest, confirmWith, inventory{devices, devicesEnabled, entities, servicesLive, servicesRetired, pathVersions, oldestDiscovery, newestDiscovery}, services{live, after, unchanged, changed[{id, name, newName?, added, removed, devices[], cause}], created[{name, members, devices[], from[{id, name}], cause}], retired[{id, name, forwardTo{id, name}|null, cause}], forwardsMoved}, paths{services, unchanged, empty, new[{serviceId, name, version}]}, kept[{key, label, count}], history[{key, label, count}], notes[], running: JobSummary|null}`. It is computed by running the grouping step for real inside a transaction that is rolled back, and the paths on its result. `cause` is `pending` (the regular round would make this change too) or `history` (only the fresh grouping makes it: the stored grouping is held by a sticky rule). A created service has no ID yet (`from` names the services it takes members from; in `paths.new` its `serviceId` is `""`, as is a `forwardTo.id` that points at one). `kept` counts the user-made settings (operator names, tagged services, masks, silences, maintenance windows, notification rules, overrides, link decisions, dismissed HA suggestions), `history` what hangs off the service IDs (retired services, path versions, alarm and incident links, incident path snapshots, SLA days, state intervals): both are kept by a rebuild and listed so that the reader sees what a wipe would have cost. `confirmWith` is `rebuild` when no service changes, else `rebuild and change N services`. `digest` covers the options and the service changes, not the path changes (those follow the live state). Lists are never `null`.

**Job**: `JobSummary` = `{id, state: running|done|failed|interrupted, requestedBy, options, startedAt, finishedAt, error}`; a job adds `plan{digest, servicesLive, changed, created, retired, pathsNew, forwardsMoved}` (the confirmed dry run), `steps[{id, label, state: pending|running|done|skipped|failed, detail, startedAt, finishedAt}]`, `result{devices, discovered, discoverFailed, servicesCreated, servicesUpdated, servicesRetired, forwardsMoved, pathsNew, pathsUnchanged, remaining, settled}|null` and `hasSnapshot`. Steps, in order: `snapshot` (every live service with members, name, name source, anchor, channel ID, functions, tags, identity, creation time and latest path version, stored with the job), `discover` (a device that cannot be read is listed in `detail` and does not fail the run; its stored inventory is used), `sync` (the Syncer of every enabled device), `group` (the fresh or the regular round, then up to three rounds of Syncers and regular engine until nothing is written: `settled`), `paths` (every path; a new version only where the graph changed), `verify` (`remaining`: what the grouping step would still change now; 0 means the services are what a fresh computation gives). Each step commits on its own. A run whose process stopped is marked `interrupted` (with its running step `failed`) once its heartbeat is two minutes old; nothing is resumed: a new run starts from the beginning, which every step allows.

**Audit**: `rebuild.start` (before: inventory and plan summary; after: options and job id) and `rebuild.finish` (before: options and plan summary; after: state, error, result), target `rebuild/<job id>`. Services retired by the run write the usual `service.forward` entries for the masks, silences and windows that follow them.

## 4. WebSocket

`GET /api/v1/ws` (same authentication as REST). One connection per browser tab. Messages are JSON text frames.

Client → server:

```json
{ "op": "subscribe",   "id": 1, "topic": "overview" }
{ "op": "subscribe",   "id": 2, "topic": "service", "serviceId": "s-42" }
{ "op": "subscribe",   "id": 3, "topic": "services", "filter": { "state": ["ALARM", "WARNING"] } }
{ "op": "unsubscribe", "id": 2 }
{ "op": "resume",      "lastSeq": 918273 }
{ "op": "ping" }
```

Server → client:

```json
{ "op": "ack", "id": 1 }
{ "op": "event", "seq": 918274, "topic": "overview", "type": "counters",
  "data": { "services": { "ALARM": 8, "WARNING": 22, "OK": 1209, "UNKNOWN": 9, "MAINTENANCE": 0 } } }
{ "op": "event", "seq": 918275, "topic": "service", "type": "service.updated",
  "data": { "id": "s-42", "health": "WARNING", "protected": true, "worstIssue": { "...": "..." } } }
{ "op": "event", "seq": 918276, "topic": "service", "type": "path.updated", "data": { "serviceId": "s-42", "version": 18 } }
{ "op": "resync", "reason": "gap" }
{ "op": "pong" }
```

| Topic | Event types |
|---|---|
| `overview` | `counters`, `unhealthy.changed`, `activity.added`, `monitor.health` |
| `services` (with filter) | `service.updated`, `service.added`, `service.retired` |
| `service` (one ID) | `service.updated`, `path.updated`, `alarm.opened`, `alarm.updated`, `alarm.cleared`, `incident.updated`, `timeline.added` |
| `incidents` | `incident.opened`, `incident.updated`, `incident.resolved` |
| `vdcms` | `vdcm.updated` |
| `vdcm` (one ID) | `vdcm.updated`, `discovery.progress` |
| `jobs` (one ID) | `job.progress`, `job.done` |

Rules: `seq` is global and increasing. After a reconnect the client sends `resume`; the server replays from its buffer (last 5 minutes) or answers `resync`, upon which the client refetches by REST. Events carry enough data to patch list rows; detail views refetch the named resource (`path.updated` → `GET /services/{id}/path`). The server sends `ping` every 20 s and closes connections that miss two.

### 4.1 What is implemented (`internal/live`)

The spec above is the target; this is what the monitor does today. Where they differ, this section wins.

**Connection.** `GET /api/v1/ws` with the session cookie (or a bearer token for non-browser clients), minimum role `viewer`. The `Origin` header, when present, must equal the request `Host` (or the host of `public_base_url`, or an extra pattern in `live.Config.OriginPatterns`); otherwise `403` before anything else, so a page on another site cannot use a signed-in user's cookie (cross-site WebSocket hijacking). No session: `401`. Limits: 500 connections per process (`503` with `Retry-After`), 20 per user (the extra connection is closed with `1013`), 50 subscriptions per connection, 4 KiB per client frame, 20 client frames per second. The session and role are re-validated every minute; an ended session closes the connection with `1008`, a changed role applies to the next event. Compression is off.

**Frames.** Server → client: `hello {seq, pingInterval}` first (`seq` is the newest event seq at connect); `ack {id}` / `error {id?, code, message}` for client frames; `event {seq, topic, type, at, data}`; `resumed {seq}` after a `resume` that was replayed (zero or more `event` frames precede it); `resync {reason}` (`gap`: the requested seq is outside the buffer or ahead of the server, or the backlog would not fit; `slow`: the connection's queue overflowed and it is being closed with `1013`); `ping {seq}` every 20 s and `pong {}` for a client `ping`. `ping.seq` says that nothing the connection is subscribed to happened up to that seq, so a client may move its `lastSeq` forward. Besides this application ping the server sends a WebSocket protocol ping every 20 s (browsers answer it by themselves) and closes a connection that leaves two unanswered.

**Subscriptions.** A connection receives events only for what it subscribed to (none by default), and never an event above its role. `subscribe {id, topic, serviceId?, vdcmId?}` (the `id` is chosen by the client; subscribing again with the same `id` replaces it), `unsubscribe {id}`. Topics implemented: `overview` (every event except `path.updated`), `alarms`, `services` (every `service.*` and `path.updated`; the `filter` field of the spec is not implemented and is ignored), `service` (needs `serviceId`: events concerning that service, including its alarms and incidents), `incidents`, `vdcms`, `vdcm` (needs `vdcmId`). `activity.added`, `monitor.health`, `counters`, `timeline.added`, `discovery.progress`, `jobs` and `job.*` are not emitted yet. `feed.resync` (below) reaches every connection that has any subscription.

**Resume.** `resume {lastSeq}` replays the buffered events after `lastSeq` that match the connection's subscriptions, then answers `resumed`; a client sends its subscriptions first and `resume` last (on a first connection it resumes from the `hello.seq`, which closes the gap between `hello` and the subscriptions). The buffer holds the last 5 minutes (at most 20 000 events). Events are not contiguous per connection because they are filtered; do not treat gaps in `seq` as loss.

**Events.** `seq` is the `outbox` sequence, global across replicas. `data` is small: ids and the fields a list row needs; a client refetches the resource.

| `type` | `topic` | `data` |
|---|---|---|
| `alarm.opened`, `alarm.updated`, `alarm.cleared` | `alarms` | `{id, vdcmId, name, severity, state, category, kind, entityId?}`; `kind` is the `alarm_event` kind that caused it. Also delivered on `service` (for each service the alarm's entity belongs to) and `vdcm`. |
| `service.health_changed` | `service` | `{id, name, health, healthSince, protected}` |
| `service.added`, `service.retired` | `services` | as above |
| `path.updated` | `service` | `{serviceId, version}` (refetch `GET /services/{id}/path`) |
| `incident.opened`, `incident.updated`, `incident.resolved` | `incidents` | `{id, title, severity, state}`; also on `service` for the services it affects |
| `vdcm.health_changed` | `vdcms` | `{id, name, health, previous}`; also when a vDCM is added (`previous` empty) or removed (`health` empty); also on `vdcm` |
| `feed.resync` | `feed` | none: a feed started publishing, changes made while none ran were not announced; refetch everything shown |

The spec's `service.updated` and `vdcm.updated` are emitted as `service.health_changed` and `vdcm.health_changed`: a health change is the only update the monitor can observe today. `incident.updated` also covers acknowledgement and comments.

**Where events come from.** Writers do not publish; the `outbox` table had no producer. One `api` replica at a time (elected with the PostgreSQL advisory lock `0x7664636d6c697665`) watches the tables the engine and collectors write (`alarm_event` by id, `service.health_since/created_at/retired_at`, `incident.updated_at`, `service_path.computed_at`, a snapshot of `vdcm.health`) once a second (incidents every 2 s, paths every 5 s), and appends one `outbox` row per change with `NOTIFY vdcm_live` in the same transaction. Every `api` replica runs a bridge that `LISTEN`s, falls back to polling the outbox once a second, and feeds its in-process hub, loading the last 5 minutes at start so that a client may resume against any replica. The outbox keeps 10 minutes. Because events are derived from row changes, latency is about one second, a change that leaves no timestamp (a service renamed) is announced only when something else changes with it, and nothing is announced for what happened while no `api` replica was running (clients get `feed.resync` when one starts).

## 5. Asynchronous jobs

Discovery, import tests, import commit and remediation return `202` with `{ "jobId": "...", "statusUrl": "/api/v1/jobs/..." }`. A job has `state` (`queued`, `running`, `done`, `failed`), `progress` (0–1), `result`, `errors[]`. Progress is also published on the `jobs` topic.

## 6. Integration notes

- Outbound webhook payload for incidents is the `Incident` schema plus `event` (`opened`, `escalated`, `acknowledged`, `resolved`), `affectedServices.items` (up to 50) and `links.ui`. A signature header `X-VM-Signature: sha256=<hmac>` is added when a secret is configured.
- Read-only API tokens allow external dashboards to poll `/overview`, `/services` and `/incidents`.

---

# Part B — vDCM adapter layer

## 7. Purpose and shape

The adapter is the single place that knows vDCM's REST paths, payloads, metric names and quirks. Its consumers (collectors, discovery, audit, thumbnail service) depend only on the Go interfaces and normalised types below. When a vDCM release changes its API, the change is absorbed here and verified by contract tests against recorded fixtures.

```mermaid
flowchart LR
  subgraph consumers["Consumers"]
    c1["Collectors"]
    c2["Discovery"]
    c3["Alarm-settings audit"]
    c4["Thumbnail service"]
  end
  subgraph adapter["internal/adapter/vdcm"]
    iface["Reader / Writer interfaces + normalised types"]
    caps["Capability detection"]
    v26["Mapping: API 26.x"]
    vnext["Mapping: future versions"]
    http["HTTP session: auth, TLS, rate limit, retry"]
    prom["Metric parser and family mapping"]
  end
  consumers --> iface --> caps --> v26 & vnext --> http
  iface --> prom
  http --> dev["vDCM REST :8443"]
  prom --> met["vDCM metrics :9123 / :9103"]
```

### 7.1 Interfaces (illustrative Go)

```go
// Reader is the only way the monitor reads from a vDCM. It has no mutating methods.
type Reader interface {
    Probe(ctx context.Context) (Probe, error)                  // GET /State, no auth
    Login(ctx context.Context) (Session, error)                // POST /api/authenticate
    Capabilities(ctx context.Context) (Capabilities, error)

    DeviceInfo(ctx context.Context) (DeviceInfo, error)        // name, version, interfaces, HA config
    NodeStatus(ctx context.Context) (NodeStatus, error)
    AppStatus(ctx context.Context) (AppStatus, error)          // Xgress, vMFP, proxies

    Inventory(ctx context.Context) (Inventory, error)          // full topology snapshot
    Redundancy(ctx context.Context) (RedundancyState, error)   // active legs
    ProcessingStatus(ctx context.Context, ids []NativeID) ([]ProcessingStatus, error)

    AlarmsSince(ctx context.Context, cur AlarmCursor) (AlarmPage, error)
    OpenAlarms(ctx context.Context) ([]RawAlarm, error)
    AlarmSettings(ctx context.Context) (AlarmSettings, error)

    ScrapeService(ctx context.Context) (MetricSnapshot, error) // :9123
    ScrapeHost(ctx context.Context) (MetricSnapshot, error)    // :9103

    Thumbnail(ctx context.Context, ref ThumbnailRef) (Image, error)
    SlowFacts(ctx context.Context) (SlowFacts, error)          // licence, time sync, thumbnail config
}

// Writer needs the privileged credential and an audit context. Admin-only callers.
type Writer interface {
    PatchAlarmSettings(ctx context.Context, scope AlarmScope, changes []AlarmSettingChange) (ChangeResult, error)
    SetThumbnailEnabled(ctx context.Context, enabled bool) (ChangeResult, error)
}
```

### 7.2 Normalised types (summary)

| Type | Fields | Notes |
|---|---|---|
| `DeviceInfo` | `Name`, `NodeUUID`, `Version`, `OS`, `MgmtAddrs`, `Interfaces[] {Name, OSName, Addrs[], VLAN, Kind}`, `HA {Role, CurrentActivation, PeerAddrs[], Revertive, SettingsSync {Mode, Peer, Status}}`, `IPStreamMode`, `ComponentHandling` | |
| `NodeStatus` | `Active` (bool), `ActiveForSeconds`, `OperationalFailure`, `OperationalFailureNow` | |
| `AppStatus` | `Xgress {OperationalFailure, Ports[] {Interface, Name, Streaming, LinkLoss}}`, `VMFP {OperationalFailure}`, `Proxies[] {Kind, Name, Connections[] {Addr, State}}` | |
| `Inventory` | `Entities[]`, `Edges[]`, `Warnings[]` | `Entity {Kind, NativeID, SwRef, Name, Protocol, Keys[], Attrs, Raw}`; `Edge {From, To, Kind, Attrs}` |
| `RedundancyState` | `TSBackup[] {MainSource, Active (0 = main), Mode}`, `ServiceAlternates[] {Owner, Legs[] {Source, Role, Active}}`, `Node NodeStatus` | |
| `RawAlarm` | `App`, `TypeID`, `Board`, `Port`, `TSRef`, `SubID1`, `SubID2`, `SwRef` (derived: `board-port-tsRef-subID1-`), `Name` (text), `Subject`, `Severity`, `Status`, `Behaviour`, `Class`, `DeviceTime` (raw string), `Number`, `Detail map[string][]string` (parsed `measureDetail`), `MeasureValue`, `Source` (`history`, `open_set`, `metric`) | |
| `AlarmCursor` | `LatestNumber`, `LastDeviceTime` | Opaque to callers |
| `AlarmPage` | `Alarms[]`, `Next AlarmCursor`, `Gap` (bool: cursor fell out of the buffer) | |
| `AlarmSettings` | `Node[]`, `Xgress[]`, `VMFP[]` of `{ID, Name, Enabled, Northbound, Severity, DebounceBegin, DebounceEnd}`; `XgressOptions {GenerateAlarms, TSNotUsedAlarm, PATInterval, PMTInterval, ...}` | |
| `MetricSnapshot` | `ScrapedAt`, `Families map[string][]Sample`, `Observations[]` | `Observations` are typed facts extracted from status families (§8.2) |
| `ThumbnailRef` | `Stage` (`input`, `output`), `Interface`, `IP`, `UDP`, `SID?`, `VLAN?`, `SourceIP?`, `ChannelID?` | Built by the thumbnail service from entity attributes. There is no "cached" option: the adapter always adds `runtime=true` |
| `Capabilities` | `APIVersion`, `HasV3Routings`, `HasBulkAlternates`, `HasSourcesBackup`, `HasPidsBulk`, `HasStatusIncludeServices`, `RestMetrics` (`disabled`, `available`), `ThumbnailsEnabled`, `Role` (`rest_user`, `rest_guest`) | |

`Keys[]` on an entity are the normalised correlation keys of `ARCHITECTURE.md` §7.2, produced by the adapter so that key construction is versioned with the payload mapping.

### 7.3 Mapping to vDCM REST (API 26.x)

| Adapter method | vDCM calls | Notes |
|---|---|---|
| `Probe` | `GET /State` | `appState` → ready / not ready / unknown |
| `Login` | `POST /api/authenticate` `{login, password}` | Use the returned `token` verbatim as the `Authorization` header value. It already contains the `Bearer ` prefix (confirmed on all three lab devices); the adapter adds the prefix only if it is missing. Read `exp` from the JWT if present, else assume 10 minutes. `404` = authentication disabled on the device → proceed without a token |
| `Capabilities` | `GET /api/RestConfig`, `GET /api/v2/AppSettings/Node/Configuration`, one `OPTIONS` or cheap `GET` per optional endpoint | Cached for 1 hour and after every version change |
| `DeviceInfo` | `GET /api/v2/AppSettings/Node/Configuration`, `GET /api/v2/AppSettings/Xgress/Configuration`, `.../Xgress/Configuration/Aliases`, `.../Xgress/vlan`, `.../Xgress/Configuration/IpStreamCreationMode` | `videoPorts[].IP_Adress` (documented spelling) |
| `NodeStatus` | `GET /api/v2/Node/Status` | |
| `AppStatus` | `GET /api/v2/Xgress/Status`, `GET /api/v2/vMFP/Status`, `GET /api/v2/Proxies/Status` | |
| `Inventory` | `GET /api/v2/Sources`, `/api/v2/Sources/Backup?includeBackupTSs`, `/api/v2/Sources/srtSource`, `/api/v2/InputServices`, `/api/v3/OutputServiceRoutings`, `/api/v2/OutputTSs`, `/api/v2/OutputTSRoutings`, `/api/v3/ABRServices`, `/api/v3/ABREncodeServices`, `/api/v2/LinearTranscodeServices`, `/api/v2/LinearEncodeServices`, `/api/v2/DecodeServices`, `/api/v2/DescramblingRoutings`, `/api/v2/Packagers` | If `ComponentHandling` is `Managed`, use the v2 ABR and routing endpoints. List responses are complete on the lab devices, so no per-item calls are needed; if a list returns embedded objects as IDs only, fetch the item with `?full` (bounded concurrency). Each list is fetched independently: a failing list (`500` seen on `LinearTranscodeServices`, `403` on `DecodeServices` for a guest account) is reported in `Inventory.Warnings` and does not fail the snapshot. Processing services missing because of a failed list are reconstructed from `ProcessingServices/BulkAlternates` and `processedService.sourceId`. `GET /api/v2/OutputServices` is a conditional extra list: it is read once per snapshot, and only when an output service of `OutputServices/BulkAlternates` has a backup, alternate or merged service, for its `serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}`, the failover mode and delays of that output service's backups (the policy of the `out_alternate` group; the routing list and `BulkAlternates` do not carry it). A `403`, `404` or `410` leaves the mode unknown; any other failure makes the group list incomplete (no stored group is changed). For ABR, `processedService.sourceId` is a profile `serviceId` and `sourceUrl` is only the collection URL, so the owning ABR service is resolved through the ABR list. Decode endpoints answer `403` to a guest account. A decode service has no output service or output TS: its `outputs[]` are decode outputs (`interface`, `outputType`), which the adapter emits as entities of kind `decode_output` with a `processes` edge from the decode processing service For SRT, RIST and Zixi sources and outputs the same two lists give `attrs.netEndpoint` and `attrs.netAddress` (the real network endpoint; `internal/netendpoint`, written by `peerOutputKeys`, `mapSRTSource`, `mapRISTSource` and the Zixi cases; no further request, nothing of `security`, `streamId`, `authentication` or a URL's user information or query is read). They are derived attributes: `discovery.diffEntity` does not list them and an update that only adds or rewrites them writes no `config_change` event (`EntityUpdate.Quiet`). |
| `Redundancy` | `GET /api/v2/Sources/Backup`, `/api/v2/OutputServices/BulkAlternates`, `/api/v2/ProcessingServices/BulkAlternates`, `/api/v2/Node/Status` | |
| `ProcessingStatus` | `GET .../{id}/Status` for ABR, ABREncode, LinearTranscode, LinearEncode, Decode, Packagers | Spread over the interval |
| `AlarmsSince` | `GET /api/v2/AlarmHistory?count=0&latest=<n>`; when the `Link` header has a next relation, follow it until exhausted | Captured header form: `Link: <url>; rel="First",<url>; rel="Next",<url>; rel="Last"` with `X-Total-Count`. Relation names are capitalised; match them case-insensitively. A raise is `status: Open`; a clear is a separate message with `status: Closed`, `severity: Cleared` and the same `identification`. The buffer holds 30,000 messages and numbers wrap. First call: page from the newest backwards only as far as needed to seed the cursor; history is never replayed into alarm state |
| `OpenAlarms` | `GET /api/v2/AlarmHistory?type=open` | `number` is 0 and `generationTime` is the query time for every item; neither may be used as identity or raise time |
| `AlarmSettings` | `GET /api/v2/AlarmSettings/Node`, `/Xgress`, `/vMFP` | |
| `SlowFacts` | `GET /api/v2/license/status`, `/api/v2/AppSettings/Node/TimeSyncStatus`, `/api/v2/AppSettings/Node/Configuration/Thumbnail` | |
| `Thumbnail` | `GET /Thumbnails?stage=..&data-interface=..&ip=..&udp=..[&sid=][&vlanId=][&sourceIp=]&runtime=true` | **Always send `runtime`**: it makes vDCM capture the frame at request time instead of returning its cached thumbnail. vDCM allows 10 parallel `runtime` calls per device, so the adapter caps its own at 4. `data-interface` is `Local` for SRT, RIST, Zixi, RTMP, ABR2TS, TS file sources and non-IP outputs; `ip` is `0.0.0.0` for those and for unicast |
| `PIDs` | `GET /api/v2/{Sources|InputServices|OutputTSs|OutputServices}/{id}/Pids`, repeated with `?full=true` once for a source or output TS when the answer lists the services as bare references | Read on demand for the PID list (§3.7a). Never the `PUT` of `OutputTSs/{id}/Pids`, never the `.../Pids/Bulk` calls. The answer is read tolerantly: PIDs and numbers as numbers or strings, unknown fields ignored |
| `PIDBitrates` | `GET /api/v2/{Sources|InputServices|OutputTSs|OutputServices}/{id}/Bitrates?includePids=true` (a Source and an OutputTS: `?includePids=true&includeServices=true&includeServicePids=true`) | Per-PID current, average, minimum and maximum in Mbit/s since the device's last reset. The query string is exactly `includePids=true`, and for a Source or an OutputTS those three flags and nothing else; never `Bitrates/Reset` |
| `PatchAlarmSettings` | `PATCH /api/v2/AlarmSettings/{Node|Xgress|vMFP}` with only the changed `alarms[]` entries | Read-modify-verify: read before, patch, read after, return both |
| `SetThumbnailEnabled` | `PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail` | |
| `RestConfig` (read) | `GET /api/RestConfig` | `ComponentHandling`, `ApiMetricsMode` |
| `EnableRestMetrics` | `GET /api/RestConfig`, `PATCH /api/RestConfig` with exactly `{"ApiMetricsMode":"DataPreloadAndParse"}` (or `SingleRequest`, `DataPreload`), read again | Switches the REST metric calls `/metrics/system[/info]`, `/metrics/application[/info]` on (`Disabled` answers `409`). Source: model `RestConfig`, `ApiMetricsMode` "Can be changed with PUT/PATCH", added in V22_02_00, kept after cold reboot; "PUT behaves like PATCH. Only given values will be updated." Only that one member is sent, no query, so `ComponentHandling` (switching it blocks the API temporarily) and `IGMP_Mode` are never touched. Nothing is sent when the device already exposes metrics in any mode; a `RestConfig` without `ApiMetricsMode` (before V22_02_00) is refused; `Disabled` is never written. `202 Accepted`: the read-back is repeated (6 times, 1 s). Not verified on hardware |
| `SelectInputTS` | `GET /api/v2/Sources/Backup?includeBackupTSs=true`, `PATCH /api/v2/Sources/Backup` with `{"sourcesBackupSettings":[{"sourceId":"<main>","tsBackup":{"activeBackupTS":N}}]}` (0 = main TS, 1..7 = index in `backupTSs` plus one), read again | Resolves the index from the live `backupTSs` list. Nothing is sent when it is active already. Source: vDCM API 26.1.1, `SourcesBackup` model |
| `SwitchServiceLeg` (output service) | `GET /api/v2/OutputServices/BulkAlternates`, `PUT /api/v2/OutputServices/{id}/Activate` with `{"activeAlternateId":A,"activeBackupIndex":0}` for an alternate or `{"activeAlternateId":A,"activeBackupId":"<backup service uuid>"}` for a backup, read again | `activeAlternateId` is `alternateSourceId` (the list index `activeAlternateIndex` when the device gives none). `202 Accepted`: the read-back is repeated (6 times, 1 s). Source: `ActivateAlternateOutputServices` |
| `SwitchServiceLeg` (processing service) | `GET /api/v2/ProcessingServices/BulkAlternates`, `PUT /api/v2/ProcessingServices/BulkActivate` with `{"serviceAlternates":[{"processingServiceId":"<id>", ...same fields}]}`, read again | Source: `ActivateProcessingServicesBulk` |

The `Writer` allow-list is therefore `PATCH` on `/api/v2/AlarmSettings/{Node|Xgress|vMFP}`, `/api/v2/AppSettings/Node/Configuration/Thumbnail` and `/api/RestConfig` (exact paths, no query), plus the three redundancy resources below.

Calls the read-only client must never make, and the `Writer` makes only in the three redundancy actions above (`PUT .../OutputServices/{uuid}/Activate`, `PUT .../ProcessingServices/BulkActivate`, `PATCH .../Sources/Backup`): any `/Bitrates/Reset`, `POST`/`GET /api/v2/Logs`, any `/Activate` or `BulkActivate`, `PUT /api/v2/InputServices/ExternalServiceLoss`, `/Reboot`, `/Restart`, `ForcedSettingSync`, or any `POST`/`PUT`/`DELETE` on configuration resources. A unit test enumerates the adapter's request paths and fails on anything outside an allow-list.

HTTP behaviour: timeouts 5 s (status), 20 s (inventory); retries with jitter on `429`, `503` and connection errors (max 2 per call, honouring `Retry-After`); one re-login and retry on `401`; `403` on a v2/v3 endpoint flips the `ComponentHandling` capability and retries once on the other version; responses over 50 MB are rejected.

### 7.4 Error taxonomy

Callers receive typed errors and decide reachability from them:

| Error | Meaning | Collector reaction |
|---|---|---|
| `ErrUnreachable` | TCP or TLS connection failed, timeout | REST `down`; back off |
| `ErrTLS` | Certificate mismatch against pin or CA | REST `tls_error`; monitor alarm; stop REST polling |
| `ErrAuth` | `401` after re-login | REST `auth_failed`; monitor alarm; retry every 60 s |
| `ErrForbidden` | `403` with correct version | Capability off; log once |
| `ErrBusy` | `429` / `503` after retries | Skip this cycle, increase interval for this vDCM |
| `ErrNotSupported` | `404` on an optional endpoint | Capability off |
| `ErrDecode` | Payload not understood | Keep last good data; monitor alarm "adapter mismatch" with version and endpoint |

### 7.5 Version isolation

1. **Capabilities, not versions.** Consumers ask `caps.HasBulkAlternates`, never `if version >= 23.3`.
2. **Tolerant DTOs.** DTO structs live in `internal/adapter/vdcm/dto` (one package per API generation only when shapes diverge). Unknown fields are preserved in `Raw`; unknown enum values decode to `Unknown` with the original string kept.
3. **Fixtures as contract.** Every mapping is tested against recorded payloads in `testdata/fixtures/<version>/<instance>/`. A new vDCM release is onboarded by capturing fixtures with `vdcm-capture`, running the contract tests, and fixing mappings until they pass.
4. **The simulator serves the same DTOs**, so adapter and simulator cannot drift apart silently.
5. **Raw retention.** The raw JSON of each entity and alarm is stored, so a mapping bug can be fixed and replayed without re-polling.

## 8. Metrics mapping

### 8.1 Metric groups exposed to the UI

All names are from the reference dumps. Counters (`*_total`) are served as rates unless noted; counters of discrete occurrences (CC errors, PCR resets, discontinuities, drops) are served as events per step (§3.8).

| Group | Metric key | vDCM family | Join labels |
|---|---|---|---|
| `input` | `ts_bitrate` | `vdcm_ts_in_bitrate_gauge` | `TS`, `board`, `port` |
| | `svc_bitrate` | `vdcm_svc_in_bitrate_gauge` | `TS`, `service_id` |
| | `errored_seconds` | `vdcm_svc_in_err_secs_total` | `TS`, `service_id` |
| | `cc_errors` (events) | `vdcm_cc_error_sum_total` (per PID), fallback `vdcm_cc_error_per_ts_sum_total` (per TS) | `TS`, `pid` |
| | `pcr_resets`, `pcr_discontinuities` | `vdcm_pcr_reset_count_total`, `vdcm_pcr_discontinuity_count_total` | `TS` |
| | `dejitter_beta`, `dejitter_gamma`, `dejitter_driftadj`, `dejitter_minerr` (ppm, `scale` 0.001) | `vdcm_dejitter_stats` (`type`: `beta`, `gamma`, `driftadj`, `minerr` are served; the device also exports `avgerr`, `maxerr`, `pcrdisc`, `pcrreset`, `pcrpid`, which the Grafana panels do not use) | `TS` |
| `fec` (all events) | `fixed`, `duplicate`, `reordered`, `out_of_range`, `missing_pre`, `missing_post` | `vdcm_fec_fixed_packets_sum_total`, `vdcm_fec_duplicate_packets_sum_total`, `vdcm_fec_reordered_packets_sum_total`, `vdcm_fec_outofrange_packets_sum_total`, `vdcm_fec_missing_packets_pre_sum_total`, `vdcm_fec_missing_packets_post_sum_total` | `TS`, `type` |
| `output` | `ts_bitrate`, `ts_total_bitrate` | `vdcm_ts_out_bitrate_gauge`, `vdcm_ts_out_total_bitrate_gauge` | `TS`, `port` |
| | `svc_bitrate` | `vdcm_svc_out_bitrate_gauge` | `TS`, `service_id` |
| | `dropped_packets` | `vdcm_ts_out_dropped_packets_sum_total` | `TS` |
| | `scrambling` | `vdcm_output_service_scrambling_info_gauge` | `TS`, `service_id` |
| `status` (flags; two cards, not in Grafana) | `ts`, `svc` | `vdcm_ts_status_gauge`, `vdcm_service_status_gauge` (`type` names the flag) | `ts`: `type`, `direction`, `TS`; `svc`: `type`, `direction`, `TS`, `service_id`. One series per flag; **0/1 mean different things per flag**: loss flags (`Input_TSLoss`, `Output_TSLoss`, `Input_Svc_Loss`, `Output_Svc_Loss`) are 0 when all is well, `Input_Svc_Present` is 1 when all is well, `Input_InBackup`/`Output_InBackup` 0 main 1 backup, `Input_BULoss` 1 backup lost, `Output_Svc_Scrambled` 1 scrambled; `Input_TSStatus` is a code, 0 OK, 1 backup loss, 2 in backup, 3 TS loss, 4 TS loss in backup (Grafana *Channel state summary*). The web names each flag and its values (`web/src/features/metrics/states.ts`); a flag it does not know is shown as Off/On. |
| `srt` | `connected`, `clients`, `bitrate`, `rtt`, `loss_rate` (packets/s), `lost`, `retransmitted`, `dropped`, `belated`, `dropped_err_secs` (these five are events), `packets`, `fec`, `fec_recovered` (rates), `buffer_level` (ms), `packet_delay` (ms), `uptime` (s) | `vdcm_srt_connected_gauge`, `vdcm_srt_clients_connected_gauge`, `vdcm_srt_bitrate_gauge`, `vdcm_srt_rtt_gauge`, `vdcm_srt_packets_lost_rate_gauge`, `vdcm_srt_packets_lost_sum_total`, `vdcm_srt_packets_retransmitted_sum_total`, `vdcm_srt_packets_dropped_sum_total`, `vdcm_srt_packets_belated_sum_total`, `vdcm_srt_packets_dropped_err_secs_total`, `vdcm_srt_packets_sum_total`, `vdcm_srt_packets_fec_total`, `vdcm_srt_buffer_lvl_gauge`, `vdcm_srt_packet_delay_gauge`, `vdcm_srt_packets_fec_recovered_total`, `vdcm_srt_uptime_total` | `TS`, `direction`, `srt_config`, `client_id`, `client_ip` (output). `lost` and `retransmitted` exist per `srt_config` only |
| | `retransmit_rate` (derived) | `rate(retransmitted) / rate(vdcm_srt_packets_sum_total)` | |
| `rist` | `connected`, `clients`, `bitrate`, `rtt`, `packets` (rate), `retransmitted`, `recovered`, `dropped` (events) | `vdcm_rist_connected_gauge`, `vdcm_rist_clients_connected_gauge`, `vdcm_rist_bitrate_gauge`, `vdcm_rist_rtt_gauge`, `vdcm_rist_packets_sum_total`, `vdcm_rist_packets_retransmitted_sum_total`, `vdcm_rist_packets_recovered_sum_total`, `vdcm_rist_packets_dropped_sum_total` | `TS`, `direction`, `rist_config`, `client_id`, `client_name` (output). `recovered`, `dropped` and `packets` of an input are not in the lab data |
| `zixi` | `up`, `up_time` (unit not verified), `bitrate`, `rtt`, `jitter`, `latency`, `lost`, `arq_packets`, `not_recovered`, `fec_recovered`, `arq_recovered`, `overflow`, `out_of_order`, `duplicate`, `source_selection` | `vdcm_zixi_connection_up_status_gauge`, `vdcm_zixi_connection_up_time_sum_total`, `vdcm_zixi_arq_packets_sum_total`, `vdcm_zixi_bitrate_gauge`, `vdcm_zixi_rtt_gauge`, `vdcm_zixi_jitter_gauge`, `vdcm_zixi_latency_gauge`, `vdcm_zixi_lost_packets_sum_total`, `vdcm_zixi_not_recovered_packets_sum_total`, `vdcm_zixi_fec_recovered_packets_sum_total`, `vdcm_zixi_arq_recovered_packets_sum_total`, `vdcm_zixi_overflow_sum_total`, `vdcm_zixi_out_of_order_packets_sum_total`, `vdcm_zixi_duplicate_packets_sum_total`, `vdcm_zixi_source_selection_gauge` | `TS`, `direction` (`receiver`, `feeder`); every counter is an event |
| `rtmp` | `bitrate`, `realtime`, `up` | `vdcm_rtmp_bitrate_gauge`, `vdcm_rtmp_real_time_gauge`, `vdcm_rtmp_connection_up_gauge` | `TS` |
| `abr2ts` | `download_errors`, `download_retries`, `download_timeouts`, `download_rate_low`, `download_time_long`, `cc_errors`, `packet_send_errors`, `late_schedules`, `timeline_restarts`, `negative_pcr_skipped`, `injected_pcr`, `short_pcr_skipped`, `cdn_switches`, `alternate_downloads` (events), `rtt_min`, `rtt_max`, `rtt_avg` (us), `presentation_delay` (ms), `cdn_set_in_use` | `vdcm_abr2ts_*` (the 17 panels of the Grafana abr2ts dashboard; families as in the lab) | `TS` |
| `processing` | `throttle` (non-normalised), `normalised_throttle`, `lt_delay`, `frame_injections`, `frame_drops`, `black_frames`, `pts_offset_changes`, `input_underflows`, `input_overflows`, `video_discontinuities` | `vdcm_mfp_throttle`, `vdcm_mfp_normallized_throttle`, `vdcm_mfp_ltdelay`, `vdcm_mfp_continousframeinj_total`, `vdcm_mfp_continuousframedrop_total`, `vdcm_mfp_blackframeschange_total`, `vdcm_mfp_ptsinoffsetchange_total`, `vdcm_mfp_inputunderflowchange_total`, `vdcm_mfp_inputoverflowchange_total`, `vdcm_video_discontinuity_count_total` | `usertag` |
| `quality` | `psnr`, `pvmaf` | `vdcm_vqm_psnr_s`, `vdcm_vqm_pvmaf_s` | to be confirmed on a device with VQM enabled |
| `packager` | `alarmed`, `pcr_delta_min`, `pcr_delta_max`, `pcr_delta_avg` (ms, inferred), `frames` (per profile), `segment_bytes` (per format and destination), `origin_tx_successes` (per minute, x60), `origin_tx_failures`, `origin_tx_retries`, `origin_drops` (events). In group `app` (device-level): `packager_max_drift`, `packager_encryption_start_delay`, `packager_encryption_end_delay` (ms, maximum); in group `process`: `packager_rss`, `packager_vms` (the process `proc_DCM_PACKAGER`) | `vdcm_packager_status_gauge` (`type="Pkg_Alarmed"`), `vdcm_packager_pcr_delta_gauge` (`type`: `min_pcr_delta`, `max_pcr_delta`, `avg_pcr_delta`), `frame_count_total`, `segment_bytes_sum_total`, `origin_connect_count_total` (`type`: `txSuccesses`, `txFailures`, `txRetries`, `drops`), `vdcm_packager_maxdrift_gauge`, `vdcm_packager_max_encryption_start_delay_gauge`, `vdcm_packager_max_encryption_end_delay_gauge` | `group_id` (the packager name; `channel_id` carries the same value), `ref` (the packager input, `group\|stream`), `profile_id` (for example `1280x720p29.97…fps@3000kbps`), `format` (`DASH`, `CMAF`, …), `DestinationURL`. The encryption delay and drift gauges carry no `group_id`: they are device-level. Seen on the lab packagers |
| `tsohttp` (vDCM level) | `bitrate` (bit/s, bytesSent x8), `successes` (per minute, x60), `drops`, `failures`, `retries` (events) | `vdcm_tsohttp_total` (`type`: `bytesSent`, `successes`, `drops`, `failures`, `retries`) | `streamname`, `streamindex`, `connectionindex` (0 main, 1 backup); the family has no `TS` label, so it is not joined to a block |
| `smpte2022`, `smpte2110` (source blocks; not in the lab) | jitter and path-differential gauges (lines), every counter an event, `valid_packets` a rate | `vdcm_sdi_in_smpte_2022_6_counter_stats_total`, `vdcm_sdi_in_smpte_2022_6_gauge_stats`, `vdcm_sdi_in_frame_stats_total`, `vdcm_sdi_in_smpte_2110_counter_stats_total`, `vdcm_sdi_in_smpte_2110_gauge_stats`, `vdcm_sdi_in_smpte_2110_svc_stats`, `vdcm_sdi_in_smpte_2110_stc_reset_counter_total`, selected by `type` | `TS`, `id`, `SrcIP` (from the Grafana queries, unverified). Grafana's differencing of the 2110 gauges and its duplicate FCountErr panel are not copied |
| `realignment` (vDCM level; not in the lab) | `delay`, `pcr_offset`, `delta` (s) | `vdcm_realignment_gauge` (`type`: `Delay`, `PcrOffset`, `Delta`) | `TS`, `service_id` |
| `scramble` (vDCM level) | `ecmg_status`, `emmg_status` | `ecmg_connection_status` (`ECMGName`, `ipAddress`, `port`), `emmg_connection_status` (`EMMgName`), `type="ConnectionStatus"` | the output service flag is `output.scrambled` (`vdcm_service_status_gauge`, `type="Output_Svc_Scrambled"`) |
| `origin` | cache and file-store item counts, response durations | `vdcm_origin_cache_item_count`, `vdcm_origin_file_store_item_count`, `vdcm_origin_file_store_response_duration` | device-level |
| `decode_output` | buffers sent, received, dropped and in error, time errors, underflows, frame skips and repeats, genlock state and lock, buffer delay and fullness | `vdcm_bbo_video_in_gauge`, `vdcm_bbo_audio_in_gauge`, `vdcm_bbo_sdi_video_gauge`, `vdcm_bbo_sdi_audio_gauge`, `vdcm_bbo_sdi_data_gauge`, `vdcm_bbo_index_gauge` | `exported_instance`, `elementIdx`, `element_name`; the measurement name is in the label `field_type` or `dct`. Samples carry their own timestamps. Seen on the lab decoder 192.0.2.100. `exported_instance` is taken to be the index in the decode processing `sw_ref` (`2-65534-<n>-…`). These series have a differently escaped `host_id`, so they are joined on `vdcm_id` only |
| `rf` (when present) | DVB-S2 and ISDB-T lock, power, C/N, BER, MER | `vdcm_dvbs2_*`, `vdcm_isdbt_*` | |
| `host` | CPU by mode, CPU load in percent (`cpu_util`), cores in use (`cpu_busy`, `cpu_active` by mode), core count (`cpu_cores`, `load_cores`), load, memory (available, total, free, buffers, cached, slab), disk (avail, free, size, application folders), network bit rates (x8) and events (receive/transmit errors and drops, PHY discards `node_vn_nic_rx_discards_phy` (label `interface`, not in the lab), carrier changes, TCP retransmits, UDP errors), temperature, time sync, log rate | `node_cpu_seconds_total` (aggregated by mode), `vdcm_host_cpu_count` (the monitor's own gauge, written by the scrape reducer), `node_load1/5/15`, `node_memory_*_bytes`, `node_filesystem_{avail,free,size}_bytes`, `node_vn_folder_usage_bytes`, `node_network_{receive,transmit}_{bytes,errs,drop}_total`, `node_vn_nic_rx_discards_phy`, `node_netstat_Tcp_RetransSegs`, `node_netstat_Udp_{InErrors,RcvbufErrors,SndbufErrors}`, `node_network_up`, `node_network_carrier_changes_total`, `node_bonding_active`, `node_bonding_slaves`, `node_hwmon_temp_celsius`, `node_vn_chrony_offset_seconds`, `node_timex_sync_status`, `node_edac_uncorrectable_errors_total`, `node_vn_log_lines_total` | `device`, `mountpoint`, `folder_name`, `interface` |
| `process` | `count`, `rss`, `vms`, `cpu_user`, `cpu_system` (cores: the device counts milliseconds, scale 0.001), `packager_rss`, `packager_vms` | `node_vn_processes_num_processes`, `node_vn_processes_mem_rss`, `node_vn_processes_mem_vms`, `node_vn_processes_cpu_usertime`, `node_vn_processes_cpu_systemtime` | `process_name` |
| `codec` (vDCM level) | `throttle`, `normalised_throttle`, `lt_delay` (the `processing` families, one series per `usertag`) | `vdcm_mfp_throttle`, `vdcm_mfp_normallized_throttle`, `vdcm_mfp_ltdelay` | `usertag` |
| `app` | `encoder_usage` (internal usage, not the throttle), `licences`, `heartbeat`, `thread_pools` (all statistics, unlisted), `xgress_load_avg`, `xgress_load_max`, `xgress_load_min` (%), `xgress_drift` (ms), `packager_max_drift`, `packager_encryption_start_delay`, `packager_encryption_end_delay` (ms) | `vdcm_throttle_internal_usage`, `vdcm_license_count`, `vdcm_heartbeat`, `vdcm_thread_pool_stats` (`type`: `AvgLoad`, `MaxLoad`, `MinLoad`, `MaxDrift`; label `pooltype`), `vmfp_thread_pool_stats` | |

The mapping file (`internal/adapter/vdcm/metrics.yaml`) is data: a new family is exposed by adding a row.

Joining series to entities: the metric label `TS` has the form `<ip>:<port>` for IP streams and `:<port>` for local streams (the internal UDP port of SRT, RIST, Zixi, ABR2TS and file sources, and of SRT/RTMP/Zixi/RIST outputs). The adapter derives the same string for each entity from REST (`targetIp:targetUdp`, or `:targetUdp` for local types) and stores it as `attrs.metricTS`. For SRT, RIST and Zixi this is the **internal** port, not the one on the network: the real listening port, or the destination host and port of a caller, is `attrs.netEndpoint` (§2, `EntityRef.endpoint`), and the device's own statement of it is the label `srt_config` / `rist_config` of the `vdcm_srt_*` and `vdcm_rist_*` series (`listener :34004`, `caller 203.0.113.12:5000`), which a test compares with it on the captures. Service-level series add `service_id`; processing series use `usertag`, which is matched to the processing service's user name.

### 8.2 Observations extracted for the engine

These families are parsed into typed facts on every scrape and are not only stored as series:

| Family | Observation |
|---|---|
| `vdcm_ts_status_gauge` | Per input TS: `Input_TSLoss`, `Input_InBackup`, `Input_BULoss`, `Input_TSStatus`; per output TS: `Output_TSLoss` |
| `vdcm_service_status_gauge` | Per input service: `Input_Svc_Present`, `Input_Svc_Loss`; per output service: `Output_Svc_Loss`, `Output_InBackup`, `Output_Svc_Scrambled` |
| `alarms_active_gauge` | Alarm state (value 1 = active, 0 = cleared) with labels `alarm_name`, `severity`, `subject`, `TS`, `service_id`, `pid`, `usertag`, `profile_id`, `group_id`, `board`, `port`, `channel_id`, `clearance_type` |
| `alarm_history_total` | Recent raise and clear transitions with millisecond timestamps |
| `vdcm_heartbeat`, `vn_product_info` | Application running, management IP, product version |
| `vdcm_service_count_gauge` | Change trigger for discovery |
| `vdcm_srt_connected_gauge`, `vdcm_rist_connected_gauge`, `vdcm_zixi_connection_up_status_gauge`, `vdcm_rtmp_connection_up_gauge` | Link up or down per endpoint and client |
| `node_time_zone_offset_seconds`, `node_time_seconds`, `node_boot_time_seconds` | Device time-zone offset, clock skew against the monitor, reboot detection |
| `node_network_up`, `node_bonding_active`, `node_vn_processes_num_processes` | Interface, bond and process state |

### 8.3 Alternative metrics transport

vDCM can also serve the same metrics through the authenticated REST port (`/metrics/application`, `/metrics/system`), gated by `RestConfig.ApiMetricsMode` (default `Disabled`, which returns `409`). The adapter supports this as a per-vDCM option for sites where ports 9123 and 9103 are not reachable. It is not the default because it requires a configuration change on every vDCM and adds load to the REST agent.


### 8.4 Custom metrics and charts hidden by default

An administrator adds metrics to the Explorer (Admin, Metrics). A custom metric is an ordinary catalogue row (the fields of a row of `metrics.yaml`) and an ordinary chart, built by the monitor from a form; nobody types a query, and every expression keeps the device scope and the join to the block. Built-in metrics cannot be removed (a user hides a chart in the display preferences); a custom metric can.

**Setting.** One `app_setting` row named `metrics`: `{version: 1, metrics: [...], defaultHidden: [...]}`. With no row the catalogue is the built-in one. The effective catalogue (built-in plus the valid custom rows) is rebuilt and swapped atomically when the setting is saved, and every process re-reads the row every 30 s. A stored row that no longer validates is skipped with a log line and is listed in `skipped`; it never breaks a tab.

**A custom metric** (`id` is lower-case letters, digits and `_`, at most 40; the key is `custom.<id>` and the chart id `custom-<id with - for _>`): `{id, title, family, source?, kind, mode?, denominator?, unit, scale?, agg?, scope, match?, labels?, chart, section, tier}`.

| Field | Meaning |
|---|---|
| `family` | A family of the inventory that is available (see below), and not read in full by a built-in metric |
| `source` | `svc` or `host`; needed only for a family both endpoints export |
| `kind`, `mode` | `gauge` for a gauge family; `counter` (`mode` `rate` or `events`) or `ratio` (needs `denominator`, a counter family of the same endpoint and labels) for a counter family |
| `unit`, `scale`, `agg` | As in `metrics.yaml` (§8.1); a rate needs a unit, events name what they count |
| `scope` | `device`, `input_ts`, `output_ts`, `input_service`, `output_service`, `processing_service` or `packager`: only those the family's labels allow (`GET .../families` lists them per family) |
| `match`, `labels` | At most 5 fixed label matches (`label = value`) and at most 6 returned labels, all labels of the family; the labels that identify a device, TS or service (`host_id`, `channel_id`, `TS_filter`, `TS`, `service_id`, `usertag`, `group_id`) are never offered |
| `chart` | `line`, `events` (exactly for an events metric) or `state` (a 0/1 or enumerated gauge) |
| `section`, `tier` | An Explorer section id the chart joins (one whose scope and block kinds the metric covers), or `custom` for the section "Custom" of the scope; `key` or `more` |

At most 50 metrics. A new or changed metric is refused (`422`, field `labels`) when the metrics store says it returns more than 200 series for one block or device; with no store, nothing is refused on that ground. A custom metric that repeats a built-in one (same family, fixed matches, scope, kind) is refused.

**Inventory** (`internal/metrics/families.yaml`, generated by `go generate ./internal/metrics` from the Grafana dashboards and the two captures under `reference/`; a test regenerates it and compares). One row per family the dashboards chart: `type` (gauge or counter are usable; summary, histogram, untyped and unknown are listed as not available), `sources`, `labels`, Grafana `unit`, `draw` (how Grafana draws a counter), `dashboards`, `retention` and the suggested `join`. `GET /settings/metrics/families` returns each as `{name, type, sources, labels, unit, draw, dashboards, stored, scopes, selectable, reason, builtIn}`; a family a built-in metric reads in full has `reason: "already built in"`, alarm families and families of unknown type are not selectable.

**Dropped families.** The scrape reducer drops some families (`vdcm_performance_total`, `vdcm_diagnose_time_*`, `vdcm_local_origin_stats`, `vdcm_license_count`, `process_*` ...). One that a custom metric reads is stored from the next scrape after the setting is applied (within 30 s on the process that scrapes) and is dropped again once no custom metric reads it. Data stored meanwhile stays until retention removes it; removing a custom metric deletes no data.

**Charts hidden by default.** `defaultHidden` lists chart ids, the ones the per-user display preferences use (Explorer panel ids such as `srt-in-rtt`, and `overview:<family>` for the overview charts; at most 500, each 1 to 100 characters of letters, digits and `:_.-`). It is the starting point for every user: a user's own show or hide choice wins, and an id that matches no chart is ignored. Every signed-in user reads it in `GET /metrics/catalogue`; only an administrator writes it.

### Settings

Global settings an administrator changes at run time (`internal/appsettings`, table `app_setting`; a setting without a row uses its default).

| Method | Path | Role | Notes |
|---|---|---|---|
| GET | `/settings/services` | V | `{groupBy, nameFrom, custom, updatedAt, updatedBy, defaults}`. `groupBy`: `channel_id` (Channel ID first, then the service name; default), `channel_id_only`, `name`, `none`. `nameFrom`: `service` (default) or `channel_id` |
| PUT | `/settings/services` | A | Body `{groupBy, nameFrom}`; `422` for an unknown mode; audit record `settings.services.update` with before and after |
| GET | `/settings/thumbnails` | V | `{enabled, refreshSeconds, maxPerDevice, custom, updatedAt, updatedBy, defaults}`: the kill switch and limits of the live thumbnails (§3.7) |
| PUT | `/settings/thumbnails` | A | Body `{enabled, refreshSeconds, maxPerDevice}`; `422` outside 2..300 s and 1..8; audit record `settings.thumbnails.update` |
| GET | `/settings/pids` | V | `{enabled, custom, updatedAt, updatedBy, defaults}`: the kill switch of the PID list of an input or output (§3.7a); default `{enabled: true}` |
| PUT | `/settings/pids` | A | Body `{enabled}` (required, `422` without it); audit record `settings.pids.update` with before and after |
| GET | `/settings/protection` | V | `{mode, custom, updatedAt, updatedBy, defaults}`: the rule that says when a service counts as running on its backup (`service.protected`, the PROTECTED badge and its `notes`, the `running_on_backup` alarm) |
| PUT | `/settings/protection` | A | Body `{mode}`; `422` for an unknown mode; audit record `settings.protection.update` with before and after |
| GET | `/settings/redundancy-model` | E | `{model, fastLoopSeconds, statusAlarms, spliceMonitor, catalogueV2, pairNameJoinOff, hostFormsOff, programmeSplitOff, fallbackNamesOff, genericNameJoinOff, custom, updatedAt, updatedBy, defaults}`: which redundancy model runs, the period of the fast redundancy state loop, the three switches of the follow-up work (all `false` by default) and the kill switch of the pair name join (`pairNameJoinOff`, `false` = the join is on); see *Redundancy model* below. Viewers and operators get `403` |
| PUT | `/settings/redundancy-model` | A | Body `{model, fastLoopSeconds, statusAlarms?, spliceMonitor?, catalogueV2?, pairNameJoinOff?, hostFormsOff?, programmeSplitOff?, fallbackNamesOff?, genericNameJoinOff?}` (the setting is replaced as a whole and a switch left out is stored as `false`, **except** `pairNameJoinOff`, `hostFormsOff`, `programmeSplitOff`, `fallbackNamesOff` and `genericNameJoinOff`: left out, they keep the stored value, because `false` means the rule is on and an ordinary rollout body must not switch it back on); `422` for an unknown model or a period outside 0 and 10..300 (the switches are not validated); audit record `settings.redundancy_model.update` with before and after |
| GET | `/settings/password-policy` | E | The password policy in force, with its `ETag` (header and `etag`): see *Password policy* below. Viewers and operators get `403` |
| PUT | `/settings/password-policy` | A | Body: the whole policy. Needs `If-Match` (`428` without, `412` when the policy changed since it was read); `422` with `errors[]` per field; audit record `settings.password_policy.update` with before and after |
| GET | `/settings/metrics` | E | The custom metrics and the charts hidden by default (§8.4): `{version, metrics[], defaultHidden[], skipped[], etag, updatedAt, updatedBy, limits}`. Viewers and operators get `403` |
| PUT | `/settings/metrics` | A | Body `{metrics?, defaultHidden?}`; a part left out keeps its stored value. `If-Match` is optional (`412` when the setting changed since it was read). `422` with `errors[]` (`metrics[i].<field>`) for an invalid row or a metric that would return more than 200 series for one block; audit record `settings.metrics.update` with before and after |
| GET | `/settings/metrics/families` | E | The family inventory for the picker: `{families[], scopes[], limits}` (§8.4) |
| POST | `/settings/metrics/preview` | A | Body: one custom metric. `{series, known, limit, ok}`: the most series one block (or device) gets from it now; `422` when the row is invalid |

**Redundancy model (`redundancy_model`).** Which model the redundancy subsystem runs (`docs/REDUNDANCY_DESIGN.md`, `docs/REDUNDANCY_REBUILD.md` A.6). `model` is one of: `legacy` (flat per-hop input roles and edge-based service membership, exactly as before the rebuild), `shadow` (the redundancy-group model is computed next to the legacy one, nothing is shown and the difference is recorded in `redundancy_shadow`), `groups` (the group model is served; **the default since 2026-11-24**: an installation that never saved the setting runs `groups`, one that saved a value keeps it, an internal note that is not part of this repository). `fastLoopSeconds` is the period of the fast redundancy state loop: 0 is read as 30, otherwise 10 to 300. Discovery writes the stored groups in every model; the fast state loop (4 read-only requests per `fastLoopSeconds` and device) runs only in `shadow` and `groups`; only the readers differ. The setting is global, a value that does not validate (a hand-edited row) is ignored in favour of the default `groups`, a missing row means `groups`, and a change reaches every process within 5 s (the process that serves the PUT at once). Rollback is the setting back to `legacy` (saved explicitly). Admin > System health shows the model in force, read only.

Three independent booleans ride on the same setting (`docs/REDUNDANCY_DELTAS.md` 2.6), all `false` by default, none validated; a stored value without the keys reads `false`, and with all three `false` the behaviour is unchanged: `statusAlarms` (work package 11: the open-alarm reconcile also reads `Status?openAlarms=FromLevel` and merges it with the open set, so alarms that are disabled northbound become visible), `spliceMonitor` (work package 12: discover splice channels and poll `DpiStatus`), `catalogueV2` (work package 10: classify alarms by (app, id) with the new table). Each is turned on by an administrator after reading its effect; the switches are read within 5 s like `model`. The audit action stays `settings.redundancy_model.update`.

A fourth boolean is the kill switch of a rule that is **on** by default, so it reads inverted: `pairNameJoinOff` (`docs/DESIGN_PAIR_NAME_JOIN.md`). `false` (default, and a stored value without the key) leaves the pair name join on: two services of the two devices of one HA group of type `pair` that have the same name and the same input are one service. `true` switches it off at the next correlation run (within 5 s plus the engine interval); the joined services then split the way every twin split goes, and nothing else changes. It does not depend on `model`.

A fifth boolean is the kill switch of the host identity of the correlation keys (`docs/DESIGN_PATH_PAIR_ROBUST.md` §6), inverted the same way: `hostFormsOff`. `false` (default, and a stored value without the key) leaves it on: a host name in a key stands for the addresses of the devices it is registered under (registered host, device and node names) or that DNS resolved it to, a loopback or unspecified host and port 0 are no cross-device keys, and a stored link that rests on a DNS answer for a name not yet looked up is kept. `true` makes keys match as stored, text against text, at the next correlation run (the engine fingerprint carries the switch); it does not touch the same-group and label rules or the path check. `PUT` without the key keeps the stored value; `cmd/corrplan` reads it.

A sixth and a seventh, inverted the same way (`docs/DESIGN_PROGRAMME_LEVEL.md`): `programmeSplitOff` (`false` = on): one input service that fans out into processing services that deliver differently named output services is one service per programme (the input and its source TS are shared members and join none to another; a fan-out that is one programme today, with a pass-through output, a profile, a decode output, equal or missing output names, an alternate or a packager, stays one service), and `fallbackNamesOff` (`false` = on): a service whose name is empty or generic (`Program 3847`, `Service 1`) is called `<name> @ <source>`. `true` makes keys, fan-outs and names behave as before at the next run of the Syncers and the correlation engine, but it is **not a rollback of a deploy**: after the first run it retires the service that the split had kept (the lab's `Soccer`) without a forward and merges the programmes again; the rollback of the release is the previous image (`deploy/deploy-remote.sh --rollback <image> --keep-database`).

An eighth, inverted the same way: `genericNameJoinOff` (`false` = on, `docs/DESIGN_PROGRAMME_LEVEL.md` section 8.1): the services on the two sides of a linked stream are paired by a service id only when it is unique on both sides and by a name only when it is not generic (`Program`, `Service 3`, empty) and is borne by one service on each side; what is left stays unpaired and Explain says why (`links[].unpaired`). Two streams that carry one service each are still paired whatever the services are called. `true` restores the old pairing at the next correlation run; like the others it is not a rollback of a deploy. The programme level switch `programmeSplitOff` also switches the operator's programme overrides (section 3.6) off; their rows stay.

**Password policy (`password_policy`).** What a password must satisfy when it is **set**: `POST /users`, `PATCH /users/{id}` with `password`, `POST /users/{id}/reset-password`. (There is no self-service password change: only an administrator sets a password.) It is read from the database at every such request, so a `PUT` is effective at once in every process, and it is reversible with another `PUT`. It is **not retroactive** (no stored password is checked again, nobody is asked to change theirs) and a sign-in never applies it. The first administrator that the deployment creates from `VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD[_FILE]` is checked against the default policy (no setting can exist before the first user), and the file handling is unchanged.

`GET` answers `{minLength, maxLength, minClasses, skipClassesFrom, requireLowercase, requireUppercase, requireDigit, requireSymbol, rejectCommon, rejectUsernameInPassword, rejectRepeatedChar, defaults, simple, limits: {minLengthMax, maxLengthMax}, custom, updatedAt, updatedBy, etag}`; `defaults` is the policy before anybody changes it, `simple` the preset the UI offers. The fields:

| Field | Default | Meaning |
|---|---|---|
| `minLength` | 12 | Fewest characters (Unicode code points), 1 to 128 |
| `maxLength` | 256 | Most **bytes** (the hash input bound), `minLength` to 256 |
| `minClasses` | 3 | How many of lower case, upper case, digit and other a password must mix, 0 to 4 |
| `skipClassesFrom` | 20 | From this length `minClasses` no longer applies (a long passphrase); 0 means it always applies |
| `requireLowercase`, `requireUppercase`, `requireDigit`, `requireSymbol` | false | A class that must always be present (`skipClassesFrom` does not excuse it; a symbol is anything that is not a letter or digit, a space included) |
| `rejectCommon` | true | Refuse the short built-in list of common passwords, case-insensitive |
| `rejectUsernameInPassword` | true | Refuse a password that contains the user name (names of three characters or more), case-insensitive |
| `rejectRepeatedChar` | true | Refuse one character repeated; with `minLength` 1 this also refuses a single character |

The defaults are exactly the rules before the setting existed (12 to 256, three of four classes unless 20 characters or more, no common password, no user name, not one repeated character). An empty password is refused whatever the policy. The `simple` preset is `minLength` 1, `maxLength` 256, `minClasses` 0, `skipClassesFrom` 0, no required class, `rejectCommon` false, `rejectRepeatedChar` false, `rejectUsernameInPassword` true. A stored value that no longer validates (hand-edited) is ignored in favour of the default, and when the setting cannot be read the default applies: a fault never weakens the check. The refusal of a password is `422` with `errors[{field: "password", message}]`; the message names the rule and never contains the password. Nothing else changes with the policy: the hash stays Argon2id with the same parameters, the login throttling and the account lock are unchanged, no response contains a password and no audit entry does (the fields of an entry are numbers and booleans; no name in them looks like a secret to `Redact`).

**Backup rule (`protection`).** One definition, used by the three consumers (the alarm engine's `service.protected`, the `notes` of the Services list and detail, the `running_on_backup` alarm of `internal/redundancy`); it is `path.ProtectionReasons` in Go and `path.ProtectedJSONPath` in SQL, and an integration test runs both over generated graphs in every mode. `mode` is one of:

- `failover` (default): a service runs on its backup only when the path that actually carries it is on a backup. Per stage the carrying hops are the active hops that are not on a backup leg (`leg` main or pool); only when none of them is active do the active backup-leg hops carry the stage. The service is protected when a carrying hop is on the backup leg, or a carrying hop has an active backup input. A backup-leg hop that is active while a main-leg hop is also active is a hot standby (powered, receiving) and is ignored, with its inputs: a redundant pair keeps its inputs opposite on purpose. Example: MUX 01 (main leg) on its main input and MUX 02 (backup leg, hot standby) on its backup input is not protected; if MUX 01 takes its backup input it is; if MUX 01 stops and MUX 02 carries, it is.
- `any_backup`: the strict rule used before the setting existed: protected when any active hop is on a backup leg, or any active hop has an active backup input, whatever else carries the service.
- `off`: the path never protects a service (`protected` stays false, no PROTECTED badge, no notes, no `running_on_backup`). `redundancy_lost` and the redundancy actions are independent of the setting.

The setting is global; a pair can be taken out of it with its own mode (*HA group mode* below): in an `active_active` pair the backup leg is never a reason, in any of the three modes.

The alarm engine re-reads the setting at every refresh of `protected` (15 s; a 5 s in-process cache, the process that serves the `PUT` applies it at once), the health follows the flag within its own 5 s cycle, so a change reaches existing services within about 20 to 30 s; `running_on_backup` follows at its next evaluation and clears or raises after its usual debounce.

**HA group mode.** An HA group of `type` `pair` (1:1) has an operating mode, `mode`: `active_standby` (default, and the value of every group that existed before the field) or `active_active`. In `active_standby` the backup is idle until the main fails; running on the backup is the state the Backup rule (below) warns about. In `active_active` both devices carry the service all the time, so "the backup leg is active" is the normal state. A pool (`type: pool`) is always `active_standby`: `mode: active_active` on a pool is refused with `422`, and a `PATCH` that turns a pair into a pool without naming a mode resets it to `active_standby`. A group row (`GET /ha-groups`, `GET /ha-groups/{id}`, the answer of `POST` and `PATCH`) carries `mode`; `POST` takes `mode` (optional, default `active_standby`) and `PATCH` takes `mode` next to `name`, `type` and `members` (all optional; an unknown value, or an empty string, is `422`). The change is audited as `ha_group.create` (with the mode in the new value) and `ha_group.update` (the whole group before and after, so the mode change is in both). HA groups carry no ETag and no `If-Match` (the endpoints never had), so the last write wins. A change of `mode` reaches the service paths within the path engine's cycle (30 s) as one new path version of each service that has the pair as a hop, and the alarms and the protected flag follow within their own cycles (about 15 to 30 s); a group that stays `active_standby` writes no new path version. The mode is **never** changed by the monitor itself. What `active_active` changes:

- *Path.* `Stage.haGroup.mode: "active_active"` is stored on the pair's stage (never for `active_standby`, so the content hash of every other path is unchanged). Both hops are active while their device is reachable, whatever `node_active` says: the operator declared that both carry. A device that cannot be reached is the only one that is not active. Legs keep their names, `main` and `backup`.
- *Backup rule.* The backup leg of such a stage never counts: no `ReasonBackupLeg`, so no `protected` flag, no PROTECTED badge, no `notes` line "is the backup leg and it is active" and no device-level `running_on_backup`, in any mode of the Backup rule. Backup **inputs** of the carrying hops still count as everywhere else (an input-backup in use is `running_on_backup` at input level and is explained in `notes`). `ProtectedJSONPath` has the same clause, and the integration test over generated graphs covers it.
- *Alarms and health.* `redundancy_lost` at level `device` is raised for a device of the pair that does not carry the service (unreachable, disabled or not active) or is not healthy (the same facts as for a standby: its vDCM's alarms, its entities' alarms, no signal on an input), while the other device carries and is healthy. Its subject is worded for active/active, "Service X: one of the two active devices, B, is not carrying the service; the other one still is (reason)", its `detail.activeActive` is `true`, and its severity is `warning`, with the same impact rules as every redundancy alarm. It is not raised when both devices are healthy, nor when both fail (the devices' own alarms and the service health show that, and the service is `ALARM` or `UNKNOWN` as for any service without a working path). A service whose pair is `active_active` and healthy is `OK`. The alarms on a device keep their usual impact: an alarm on a device that is not active is capped at a warning (impact `redundancy`), an alarm on a device that is active and reachable counts in full.
- *Failovers.* A change of the active hop in such a stage, between two stored versions, is neither a `failover` nor a `switch_back` (§3.11 failover report, the timeline, the failover figures of the SLA, the `failovers` of the availability report and the day figures). The decision reads `hop.ha_mode` of the stored hop rows of either version, so the version in which the operator turns the mode on or off is not a failover either. A device dropping out raises the lost-partner warning instead.
- *Redundancy actions.* For a stage that is `active_active` every device of the pair is listed with its hand-over action (`level: device`), `available: false` and `reasonCode: active_active` ("Both devices are active in this pair: ..."). Each action of a device of such a pair has `haMode: "active_active"`, so that a client does not call a device that is down a "standby". The input and output switches inside a device are unaffected.

`modeHint`: on a pair whose `mode` is `active_standby`, with two members that are both reachable, the group carries `modeHint: "active_active"` and `modeHintReason` ("Both devices are configured as Live/Live." when both report `backup.role` `LiveLive`, "Both devices report themselves active." when both report `node_active: true`). It is a suggestion and nothing else: it can appear for a moment during a switch-over, it disappears when the mode is `active_active`, and nothing acts on it.
