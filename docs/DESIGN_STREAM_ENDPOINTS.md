# Design: the real network endpoint of SRT, RIST (and other) streams

Status: design, 2026-11-13; the backend is built (section 5.2.1 lists what it decided), the web side is built separately. No device was contacted and no lab database was read, by the design or by the backend work. Everything below comes from the repository, `reference/vdcm_api_doc.html`, `reference/dcm_user_guide.txt` and the stored captures in `reference/captures/`. What could not be verified without the lab is listed in section 9.

Mockups (`docs/mockups/`, made with the throwaway harness page `web/.design-harness/endpoint.tsx`, delete it with the rest of the harness; the markup copies the classes of the product components, the values are the real ones of the lab captures):

| File | Shows |
|---|---|
| `endpoint_tiles_dark.png`, `endpoint_tiles_light.png` | Signal-lanes (layout C) tiles, 128 px output and 146 px input, today and proposed, for RIST/SRT listener, SRT caller out and in, with a bit rate |
| `endpoint_flow_dark.png` | The 236 px node of the Flow view, today and proposed |
| `endpoint_panel_dark.png`, `endpoint_panel_light.png` | The Selected block panel with the new `Network` and `Metrics label` rows (RIST listener, SRT caller) |
| `endpoint_members_dark.png` | The Members tab with the new column |
| `endpoint_places_dark.png`, `endpoint_places_light.png` | The alarm "Where" line, the PID window header, the origin line ("Processed: ...") and Path as text |

## 0. The owner's request and the verdict

"For all SRT streams you are listing the internal port, e.g. `Processed: IN 233.31.1.11:50000 → Transcode → OUT RIST listener :26000`, which is correct when you pull data for metrics. But I also want to see everywhere additionally the real port used for SRT or RIST communication, or in case of caller the destination IP and port."

| Question | Answer |
|---|---|
| Is the real endpoint known to the platform? | **Yes, already stored.** The inventory writes `mode`, `receptionPort`, `destination`, `sourceIp`, `sourceUdp`, `interface`, `listenInterface` into `entity.attrs` of every SRT/RIST source and output (section 2). Nothing is asked of a device that is not asked today. |
| Is a new device call needed? | **No.** All values are in `Sources` and `OutputTSs`, which the 5-minute inventory already reads in full. |
| What is missing? | The *listener bind address* (needs the device interface table, which the adapter has at that moment), the *backup leg* of dual streaming / hitless merge, `sourceIpOverrule`, and the same data for Zixi. All additive, all from the same two lists. |
| Does the internal port change? | **No.** The `label` of an entity (`OUT RIST listener :26000`) stays byte for byte; the endpoint is a **separate additive field** shown next to it (section 5). |
| Recommended form | The word `net` and the address, muted, after the existing text: `OUT RIST listener :26000 · net :34004`, `OUT SRT caller :26000 · net → 203.0.113.12:5000`, `IN SRT caller :25005 · net ← 192.0.2.16:34001`. Where a line has no room (layout C tiles) it replaces the protocol word on the second line and the full sentence is in the tooltip and the Selected panel. |

## 1. How the labels are built today

**The internal port.** The adapter derives `attrs.metricTS` from REST: `:<targetUdp>` for every "local" type (`localSourceType`: ABR2TS, ZIXI, TSFILE, SRT, RIST, ISDB-T, ATSC1/3, DVB-T; `localOutputType`: SRT, RTMP, ZIXI, RIST), `ip:port` for UDP, `:0` for an HTTP output (`internal/adapter/vdcm/normalize.go:110-145`, `build_sources.go:248-300`, `build_outputs.go:100-112`). The device documents it: output `targetUdp` "Mandatory for SRT or RTMP or ZIXI or RIST, should be in the range [26000-26999]"; source `targetUdp` min 25000, "SW will assign a free targetUDP ... Identifies the source. Must be unique" (`vdcm_api_doc.html`). It is the Prometheus `TS` label (`TS=":26001"`), so it is the right key for metrics and must not move.

**Two kinds of label, and every place that shows them**

| Label | Built in | Text | Shown by |
|---|---|---|---|
| A. Path `EntityRef.label` | `internal/path/build.go:681-740` (`address()` prefers `metricTS`, `endpointLabel()` adds protocol and lower-cased mode) | `IN SRT caller :25005`, `OUT SRT listener :26001`, `OUT RIST listener :26000` | Path rows (`PathDiagram.tsx:259,375`), Flow node (`FlowNode.tsx`, title and `paramOf` in `flowModel.ts:340`), signal-lanes tiles (`redundancy/parts.tsx:315`), Selected block panel (`PathPanel.tsx:274`) and its origin line `Processed: <chain>` (`model.ts:366`, `PathPanel.tsx:309`, `PathDiagram.tsx:172`), tooltips and `aria-label`s (`nodeSentence`), Path as text (`model.ts:963-1010`, `PathText.tsx`), backup/group legs (`groups.ts:396`, `GroupBox.tsx:85`), candidate lists of an unresolved input (`PathDiagram.tsx:556`, `DeviceFlow.tsx:328`), Thumbnails tiles (`internal/thumb/plan.go:66` copies `n.Entity.Label`), "Affected by upstream" lines, the PID button label (`PidButton` receives `row.label`), the metrics explorer (`series.ts:217`, `overview.ts:369`, `explorer/model.ts:232` parses a `:port` out of it) |
| B. Entity `name` (the device's own name, else generated) | `build_outputs.go:135` `joinLabel(protocol, firstNonEmpty(metricTS, interface))` for an unnamed output, `build_sources.go:266,320` for sources | output `SRT :26001`; source `SRT listener :55012` or `SRT caller 192.0.2.16:34001` (these two already hold the **real** endpoint, because `srtPeerLabel` uses `receptionPort` / `sourceIp:sourceUdp`) | Members tab "Label" column (`ServiceDetailPage.tsx:149-190`, from `query/http.go:580` `coalesce(nullif(e.name,''), e.sw_ref)`), alarm table and drawer through the shared `components/ui/Where.tsx` (also incidents, overview, service lists), alarm timeline (`EntityLabel`), notifications (`EntityName`), PID window header (`pids/store.go:21`, `PidDrawer.tsx:150-161`), global search results |

**Where the real endpoint is already visible** (so the owner's request is about the rest): the label of a *link* between two devices (`path/edges.go:78-85`, the wire pill, `SRT :55010` in the lab fixtures) comes from the correlation key, which is the network address; the Metrics tab connection roster shows the far end and the device's own config text (`features/metrics/connections.ts:33-70`, labels `srt_config`, `rist_config`); search finds `destination` (caller output) and `sourceIp` (caller input, host only).

**Where it is searched but not found:** a listener's real port. `internal/search/http.go:176-190`, `internal/query/http.go:364` and `internal/query/listfilter.go:115` look at `metricTS`, `sender`, `sourceIp`, `targetIp`, `destination`, ... but not `receptionPort`. Typing `34004` finds nothing today.

**Constraints this puts on the design.** (1) Several consumers parse the label (`addressOfLabel` regex in `explorer/model.ts:232`, `replace(/^(IN|OUT)\s+/, '')` in `flowModel.ts:437` and `actions/switchModel.ts:70`), and the path content hash (`internal/path/hash_topology.go`) is over the stored graph: **do not edit the label text or the generated entity name**; add a field. (2) The stored path (`ARCHITECTURE.md` §6.2) holds the `EntityRef`, so the new field becomes part of the stored graph: additive and `omitempty`.

## 2. Where the real endpoint lives in the REST API

All names are exact JSON keys. "Captured" means a file in `reference/captures/<ip>/`; "documented" means only `vdcm_api_doc.html` (models `Source_srtSettings_source`, `OutputTS_srtSettings_target`, `Source_ristSettings_source`, `OutputTS_ristSettings_target`) and the user guide.

**SRT input** (`Sources[].srtSettings`, also `Sources/srtSource[].srtSettings`, the overlay the adapter uses when the list lacks `source`)

| Meaning | Key | Notes |
|---|---|---|
| Internal port the platform shows | `srtSettings.targetUdp` (25005) | Not on the network. Captured: `192.0.2.101/api_v2_Sources.json` |
| Mode | `srtSettings.mode`: `Listener`, `Caller`, `Rendezvous` | Captured: `Caller` (two sources of 192.0.2.101). Listener and Rendezvous documented only |
| Remote host (caller, rendezvous) | `srtSettings.source.sourceIP` | "valid for Caller and Rendezvous mode", FQDN supported. Captured `192.0.2.16` |
| Remote port | `srtSettings.source.sourceUdp` | Captured 34001, 34002 |
| Local / listening port | `srtSettings.source.receptionPort` | "0 means receiver will auto allocate for caller mode. Mandatory for Listener mode. Same as `sourceUdp` for rendezvous mode". Captured 0 (caller) |
| Bind interface | `source.interface` (`Any`, `Data1`, `Mgmt1`), `source.vlanId` | Captured `Any`, 0 |
| Bind address | `source.sourceIpOverrule` (`Interface` or an IPv4 of that interface) | New in V25.01.00. Captured `Interface` |
| Stream ID | `srtSettings.streamId` | Captured `""`. Sensitive, never shown (section 4) |
| Latency | `srtSettings.latency` (ms) | Captured 500. Not needed for the endpoint |
| Backup leg | `srtSettings.backupStream` (`mode`, `source{...}`, `streamId`, `security`) with `hitlessMerge` | Captured, all `null` (hitless merge disabled) |

**SRT output** (`OutputTSs[].srtSettings`; a loop-through TS has the same block under `OutputTSRoutings`, with `interface` and `targetUdp` inside it)

| Meaning | Key | Notes |
|---|---|---|
| Internal port | top-level `targetUdp` (26001) | Captured in all four captures with SRT outputs |
| Mode | `srtSettings.mode` | Captured `Listener` (all but one) and `Caller` (`203.0.113.103`, the output to a public address) |
| Listening port | `srtSettings.target.receptionPort` | Listener: "local listening port". Captured 34003 (192.0.2.101), 55001..55013 (192.0.2.103, 203.0.113.104), 7800/7900/8100 (203.0.113.103). Caller: `0` or the fixed local port |
| Destination (caller, rendezvous) | `target.destinationIP`, `target.destinationUdp` | "Omit or 0 for Listener". Captured `203.0.113.12` : 5000 (203.0.113.103) |
| Bind interface / address | `target.interface` (`Any`), `target.vlanId`, `target.sourceIpOverrule`; top-level `interface` (`Data1`) is the Ethernet port the TS belongs to | Captured `Any`/`Interface` on a TS whose own `interface` is `Data1`: the listener is on every data address (the adapter's keys already rely on this, `build_outputs.go:216-223`) |
| Latency, clients | `latency`, `maxClients`, `connectedClients` | `connectedClients` is a live counter (see 3) |
| Dual streaming | `dualStreaming` (`Enabled`/`Disabled`), `backupStream.{mode,streamId,target{...}}` | Captured `Disabled` |

**RIST input and output** (`ristSettings`). Mode enum is `Listener`, `Caller` only (no Rendezvous). Input `source.sourceIP`, `source.sourceUdp`, `source.receptionPort`, `source.interface`; output `target.destinationIP`, `target.destinationUdp`, `target.receptionPort`; the output `target` has **no** interface (the TS's top-level `interface`, `Data2` in the capture, is the port). `profile` is `Simple` or `Main`; for `Simple` "`receptionPort` must be an even number" and `destinationUdp` too (so RTCP uses the next port, RIST specification, not a vDCM statement). Captured: one RIST output, `192.0.2.101/api_v2_OutputTSs.json`: `mode Listener`, `target.receptionPort 34004`, top-level `targetUdp 26000`, `interface Data2`, `profile Main`. **No RIST input is captured.** The user guide: listener "Reception Port ... UDP port to listen on", caller "Host and Source UDP: ... the UDP port the partner is listening on" (`dcm_user_guide.txt` lines 8116-8130, 8253-8265, 9091-9120).

**Second, independent source: the metrics.** Every SRT/RIST series carries the device's own words for the endpoint next to the internal port. Captured in `*/metrics-9123.prom`: `vdcm_rist_connected_gauge{Port="34004",TS=":26000",direction="output",rist_config="listener :34004"}` (the owner's example: internal `:26000`, real `34004`), `vdcm_srt_connected_gauge{DstPort="55007",TS=":26000",srt_config="listener :55007"}`, `{Addr="203.0.113.12",DstPort="5000",TS=":26000",srt_config="caller 203.0.113.12:5000"}`, input `{Addr="192.0.2.16",DstPort="34001",TS=":25005",direction="input",srt_config="caller 192.0.2.16:34001"}`. It confirms the mapping, is what `scrape/facts.go:219` already reads (`LinkState.Config`), and is used below as a test oracle. It is not needed at runtime.

**Other transports with the same confusion** (label is `:<targetUdp>` for all of them): Zixi output (`zixiSettings.target.destination`, `destinationUdp`, `streamName`; captured on `203.0.113.104`: `203.0.113.100` : 56001), Zixi source (`zixiSettings.source.sourceIP`, `sourceUdp`, `altSourceIPs`), RTMP output (`rtmpSettings.destinationUrl`, `streamKey`), RTMP_PULL source and the HLS/DASH/TS-over-HTTP pulls (`abr2tsSettings.ABR_Url` and the backup URLs), HTTP output (`httpSettings.servers[].url`), RTMP_ACCEPT source (the device listens; the REST API does not say on which address and port: not determinable here). UDP/XGRESS has no confusion (the label already is the multicast or unicast address); TSFILE has no network endpoint.

**MEG.** The repo treats MEG as the same REST API (`docs/UI_DESIGN.md:486`) and holds no MEG capture. Same model, not verified. The design degrades by itself: a missing or unreadable block gives no `netEndpoint`, and the UI shows nothing extra.

## 3. Is it stored, does it change?

* **Stored.** `entity.attrs` is the JSON the adapter builds (`discovery/apply.go:121-141`), read whole by the path loader (`path/load.go:70`), the members query (`query/http.go:580`) and search. Today it holds, for an SRT/RIST **output**: `mode` (defaults to `Caller` when absent), `receptionPort`, `destination` (`host:port`, absent for a listener), `listenInterface` (`target.interface`), `interface`, `dualStreaming`, `maxClients`, `connectedClients`; for a **source**: `mode` (default `Listener`), `targetUdp`, `sourceIp`, `sourceUdp`, `receptionPort`, `interface`, `vlanId`, `streamId`, `receiveMode`, `receiveState`, `hitlessMerge`, `profile` (RIST). **Not stored:** `sourceIpOverrule`, `target.vlanId`, the backup leg's endpoint (only in the correlation keys), the RIST output `profile`, the Zixi destination port (only in the keys), `latency`.
* **No extra REST call.** The two lists are read every inventory (`DEVICE_LOAD.md` §2: about 16 lists every 5 minutes, plus triggers). Nothing here adds a request, a query parameter or a device-context call.
* **It can change at runtime**: ports, mode and the destination are "Can be changed with PUT/PATCH" in the API document, and an operator does it in the GUI. The platform sees it at the next inventory (at most 5 minutes, sooner after a Rediscover or a service-count change), then at the next path recompute. A caller's *local* port stays unknown while it is 0 (the device allocates it and does not report it). `connectedClients` is live state that the adapter already stores in the attrs; it is not part of the endpoint and the design does not touch it (side finding in section 8: it makes the entity hash change with every client that comes or goes).

## 4. Secrets

Never shown, never stored, never copied into a label, a key, a log or an API answer by this feature:

| Value | Where | Rule |
|---|---|---|
| SRT `security.passphrase` (input, output, backup leg) | write-only per the API document; every capture answers `""` | Not read. The new code never touches `security`. |
| RIST `security.passphrase`, `authentication.passphrase` and `authentication.username` | documented, the example shows `"**********"`; the capture has `authentication: {username: ""}` | Not read. |
| SRT `streamId` | may carry an access token or resource name (SRT access control) | Not part of the endpoint and not shown. The existing attr `streamId` of sources and the stream id in the correlation keys are unchanged by this work. |
| Zixi `security.userName`, password | captured keys `userName`, `encrypt` | Not read. |
| RTMP `streamKey`, `destinationUrl` userinfo and query, HTTP `servers[].url` query, ABR URLs | | Only **host[:port]** of a URL is used. For a URL string the rule of `displayURL` (`normalize.go:187-258`) applies: no userinfo, no fragment, query values `***`. Path and query are not part of the short text at all. |
| Host strings that are not a host | a caller's `destinationIP`/`sourceIP` is "IP address or FQDN" typed by an operator | `netendpoint.SafeHost`: accept an IP literal (IPv6 in brackets) or a name of letters, digits, `.`, `-`, `_`; anything with `@ / ? # : whitespace` or longer than 253 bytes gives no host (the stream then has no endpoint at all, section 5.2.1 point 3), so a pasted URL with a token can never reach a screen. |

A guard test (section 7) puts a sentinel into every secret field of a synthetic fixture and fails if the sentinel appears anywhere in the attrs, the path JSON or any API answer.

## 5. Options and the recommended form

| Option | For | Against |
|---|---|---|
| A. Change the label (`OUT RIST listener :34004`) | one place | **Rejected.** The owner wants the internal port kept; labels are parsed and hashed (section 1) |
| B. A second line or muted suffix on every label | always visible | Layout C tiles are 108-146 px wide, the title is already cut ("OUT SRT liste…", see `endpoint_tiles_*`) |
| C. Tooltip only | no layout change | hidden; the owner asked to *see* it |
| D. A chip | scannable | 20 px row of the node is taken by health and origin chips; duplicates the second line in the 236 px node |
| E. A details row in the Selected panel | room for the sentence, next to the "Why?"/PID window style | needs a click |
| F. A Members column | a table has room | only there |

**Recommendation: one text, `net` plus the address, and one rule for where it goes** (mockups in `docs/mockups/endpoint_*`):

1. **Where there is a second line** (layout C tiles, Flow nodes, Members, alarm "Where", PID header, Path as text, origin line): the muted text. In a node the **second line** `param` today repeats the protocol the title already says (`SRT`, `SRT · 6.0 Mbit/s`); for an endpoint that has a `netEndpoint` it becomes `net :34004 · 6.0 Mbit/s` (net text first, bit rate after it, the bit rate is the part that is cut). In a 128 px tile a long address is cut **in the middle** so that the port stays (`→ 203.…12:5000`; the helper `middleTruncate` of `features/metrics/context.ts:85` does this already).
2. **Everywhere**, the tooltip gets the sentence (`detail`), and the screen-reader name too.
3. **The Selected block panel** gets two rows after Protocol: `Network` (short text, the sentence below it) and `Metrics label` (`:26000` with one sentence saying it is the device's internal handover port and the label of this stream in charts and alarms). This is the "details row in the path-details panel" and answers "why two ports" in the place where the operator looks.
4. **The label is untouched.**

### 5.1 Label grammar (exact)

Notation: `{port}` decimal, `{host}` an IP literal (IPv6 as `[..]`) or a host name that passed `SafeHost`, in lower case as the adapter's `canonHost` writes it. `text` is the short form; the UI puts `net ` before it, except in a column or a field already named for it, and except in a cut compact tile where an arrow replaces the word.

| Protocol | Mode | Side | Fields used | `text` | Example (capture) |
|---|---|---|---|---|---|
| SRT, RIST | listener, any address | in, out | `receptionPort` | `:{port}` | `:34004` (RIST out, 192.0.2.101), `:7900` (203.0.113.103) |
| SRT, RIST | listener on a specific address | in, out | bind + `receptionPort` | `{bind}:{port}` | `192.0.2.101:34004` |
| SRT, RIST | caller | out | `destinationIP`, `destinationUdp` | `→ {host}:{port}` | `→ 203.0.113.12:5000` |
| SRT, RIST | caller | in | `sourceIP`, `sourceUdp` | `← {host}:{port}` | `← 192.0.2.16:34001` |
| SRT | rendezvous | in, out | host and the one shared port | `↔ {host}:{port}` | (not captured) |
| Zixi (v1.1) | out | out | `destination`, `destinationUdp` | `→ {host}:{port}`, or `→ {host}` when the port is 0 | `→ 203.0.113.100:56001` |
| Zixi | in | in | `sourceIP`, `sourceUdp` | `← {host}:{port}` | (not captured) |
| RTMP out, RTMP_PULL, HLS, DASH, TS over HTTP in (v2) | | out / in | host and port of the URL, nothing else | `→ {host}` / `← {host}` (`:{port}` only when it is not the scheme default) | `→ live.example.com` |
| UDP, TSFILE, RTMP_ACCEPT, HTTP out, ASI, SDI, DEPI | | | | no endpoint, the field is absent | |

Listener bind rule (the same as the adapter uses for the correlation keys, `build_outputs.go:216-223`, `keys.go:241-255`): `sourceIpOverrule` when it is an IP literal; else the interface the listener is on (`source.interface` / `target.interface`, and for a RIST output the TS's own `interface`); `Any` or empty means every data address and shows no bind. A named interface shows its primary address from the device's interface table when the table is known (the adapter builds with `b.ifs`), else the interface name goes in `iface` and the text keeps `:{port}`. An interface with several addresses shows the primary one; the sentence lists the others. A caller never shows a bind. A fixed caller local port (`receptionPort > 0` in caller mode) goes in `localPort` and the sentence, not in `text`.

Sentence (`detail`, tooltip, panel, Path as text, screen readers), `{P}` the protocol:

* listener: `{P} listener: waits for callers on UDP port {port}, on all addresses of the device.` (input: `waits for the sender`); with a bind: `..., on {bind} ({iface}).` RIST `Simple`: `... Also uses UDP port {port+1} for RTCP.`
* caller out: `{P} caller: sends to {host}, UDP port {port}.` plus `Its local port is {localPort}.` or `The device chooses its own local port.`
* caller in: `{P} caller: pulls from {host}, UDP port {port}.`
* rendezvous: `SRT rendezvous with {host}, UDP port {port}: both ends use the same port.`
* backup leg (dual streaming output, hitless-merge input): second sentence `Backup stream: ...` and `text` `a + b`: the composed short form is `{text} + {backup.text}` (shown in full except in compact tiles, where only the main leg's text is drawn).

Missing data never gives a wrong text: a caller without host or port, a listener without port, an unknown mode → no `netEndpoint`, no text.

### 5.2 Data model (additive)

**Entity attrs** (adapter, `internal/adapter/vdcm`; one shared type in a new tiny package `internal/netendpoint` so that the adapter, path, query and pids use one definition):

```json
"netEndpoint": { "mode": "listener", "port": 34004, "bind": "192.0.2.101", "iface": "Data2", "profile": "Main" },
"netEndpoint": { "mode": "caller", "host": "203.0.113.12", "port": 5000, "localPort": 40000,
                 "backup": { "mode": "caller", "host": "203.0.113.13", "port": 5000 } },
"netAddress": ":34004"
```

`mode` is lower case `listener|caller|rendezvous`; `port` is the listen port (listener), the destination or source port (caller), the shared port (rendezvous); `host` is remote (caller, rendezvous); `bind`/`iface` only for a listener on a specific interface; `localPort` only for a fixed caller port; `profile` RIST only; `backup` the same shape without `backup`. Only scalars. **`netAddress`** is the flat address part of `text` (`[bind]:port` or `host:port`, no arrow), so that search and filters need one column. No secret field exists in the type. `metricTS`, `mode`, `receptionPort`, `destination`, `sourceIp` and the rest stay as they are (search and other consumers depend on them).

Written by: `peerOutputKeys` (`build_outputs.go:199`; outputs and loop-through TSs; the backup leg from `p.BackupStream`), `mapSRTSource` (`build_sources.go:248`) and `mapRISTSource` (`build_sources.go:313`; backup from `x.BackupStream`), v1.1 `mapZixiSource` and the `ZIXI` case of `outputKeys` (which must also store `destinationUdp`), v2 the URL types. The `peerEndpoint` struct already collects the inputs (`RemoteHost`, `RemotePort`, `LocalPort`, `Interface`, `VLAN`, `IPOverrule`, `Mode`), so the builder is one function over it.

**Read side**: `netendpoint.View(kind, protocol, attrs) *Endpoint` decodes the attr and adds the two strings. Direction comes from the kind (`source` is in, `output_ts`/`output_ltts` out). One grammar, in Go, so that the web, the notifications and any export never re-implement it.

**API (additive, `omitempty`; changes in `docs/API_SPEC.md`):**

```
EntityRef (§2, line 63):  endpoint?: NetEndpoint
NetEndpoint: { mode: listener|caller|rendezvous, port: int, host?: string, bind?: string, iface?: string,
               localPort?: int, profile?: string, text: string, detail: string,
               backup?: { mode, port, host?, bind?, iface?, localPort?, text, detail } }
```

`EntityRef` is the type of the path nodes (`path.EntityRef`, stored in the graph), of `query.entityRef` (alarm `entity` and `subject`, incident `root`, service `where`, members) and of the metrics series entity, so one field serves them. The places in API_SPEC: §2 `EntityRef`; §3.2 Search (entity fields list, line 311: `netAddress`); §3.3 `GET /services/{id}` members (they carry `endpoint` besides the full `attrs`); §3.4 alarms (the reuse of `EntityRef`); §3.7 thumbnails (position); §3.7a PID `Structure` gets `endpoint?`; §8.1 (the paragraph on the `TS` label: add that the real endpoint is `netEndpoint`, and that `srt_config` is the device's own statement of it); §7.3 (the `Inventory` row note). `docs/ARCHITECTURE.md` §6.2 (`entity.attrs`, one sentence) and `docs/UI_DESIGN.md` (line 139 says "SRT shown as `srt://host:port?streamid=…`": replaced by this form; the examples at lines 283-289 and 374 show `:34003` as the label, which is no longer what the product prints and can say `:26001 · net :34003`).

### 5.2.1 Details decided while building the backend (2026-11-13)

The shape above is unchanged. Where this document left a detail open, the code (`internal/netendpoint`, tests in the package) decides it as follows; the web side reads `text` and `detail` and needs none of this except the first three points.

1. **`host` has no brackets**, an IPv6 literal is `2001:db8::1`; `text`, `detail` and `netAddress` write it as `[2001:db8::1]:5000`. A host name is lower-cased, a trailing dot is dropped.
2. **`netAddress` of a stream with a backup leg is `a + b`** (`:5000 + :5001`, `198.51.100.9:9000 + 198.51.100.10:9001`, no arrows), so that one column finds either leg. `text` is `main + backup` with the arrows of each leg (`→ a:1 + → b:2`); `backup.text` is the backup leg alone.
3. **The field is absent, never partial.** A caller or rendezvous whose host is not a host (`SafeHost`: not an IP literal and not ASCII letters, digits, `.`, `-`, `_` with labels of 1 to 63 bytes not starting or ending with `-`, at most 253 bytes; `0.0.0.0` and `::` are "none"), or without a port, a listener without a port, an unknown mode, RIST rendezvous, a port outside 1..65535, give **no `netEndpoint`** (this replaces "the endpoint is then built without the host and `text` is omitted" of section 4: an endpoint without its host would be a wrong text). A backup leg that is not valid is left out and the main leg stays. The check runs again on every read of the stored attribute (`View`), so a value that reached the database some other way is not shown.
4. **Zixi** has no mode on the device: it is stored as `caller`; its sentence does not say "caller" (`Zixi: sends to host, UDP port 56001.`, `Zixi: pulls from host, UDP port 2088.`); a Zixi stream with `destinationUdp` 0 is `→ host` (the only case of `port: 0`). A Zixi destination port is not stored as a separate attribute: `netEndpoint.port` is it.
5. **Bind.** A named interface whose primary address is link-local or unknown (the device's interface table is empty or lacks it) gives no `bind`, only `iface`, and the sentence says `..., on interface Data2.`; `text` is then `:34004`. Further addresses of an interface are not listed in the sentence (the shape has no field for them; the first address is the one shown). The same assumption as section 9 covers every listener whose target names no interface, which includes the **loop-through SRT output of 192.0.2.101** (`:26010`, port 3700, shown as `198.51.100.12:3700`): `listenerFollowsTSInterface` in `internal/adapter/vdcm/netendpoint.go` is the one switch (set it to false and a listener with no `target.interface` shows no bind).
6. **RIST `Simple`** adds ` Also uses UDP port {port+1} for RTCP.` to the sentence of a listener **and of a caller** (the guide says the destination port must be even too). `profile` is stored for RIST only and only as `Simple` or `Main`.
7. **Caller local port**: `localPort` is stored for inputs and outputs when `receptionPort > 0`; the output sentence then says `Its local port is N.` and otherwise `The device chooses its own local port.`; the input sentence says only the former. Rendezvous takes `sourceUdp`/`destinationUdp` as its port and `receptionPort` when that is 0.
8. **Where it is carried beyond the list of section 5.2**: `path.Candidate.endpoint` (the unresolved-input candidates), `ProtectionLeg.endpoint` (`redundancy.devices[].legs[]` of the protection view) and the metrics `Entity` (`hops[].entity.endpoint`). Not carried: the backup-chain feed (`redgroup.LegFeedNode`, a frozen contract), redundancy actions and the alarm timeline.
9. **Topology hash.** `text` and `detail` are in the stored graph, so a change of the wording moves the hash of every service that has an endpoint (one new path version each); a change of the stored values does the same, as intended. Scenarios without an SRT, RIST or Zixi end keep their hash (a test pins the set).
10. **Discovery.** `EntityUpdate.Quiet` marks an update whose only difference is `netEndpoint`/`netAddress`: it counts in `Result.Updated` (so the topology and the paths are recomputed) but writes no `config_change` event and is not counted in the `modified` figure or the event limit of the discovery summary; with nothing else changed, no event is written at all. An update that also changes a name, another attribute, or a key is as loud as before.
11. **Notifications (second step, done).** `notify.AlarmFacts.EntityNet` is the `text` of the entity's endpoint (read in the same query as the facts; `kind`, `protocol` and `attrs->'netEndpoint'` of the bound entity); `Where()` writes `entity (net <text>)`. `EntityName` is unchanged. **Reports: nothing to change.** The availability and top-offender reports list services and vDCMs and, for an incident, only its title (the alarm name) and times: no entity name appears in them, so there is no place for the endpoint.

### 5.3 Places that change

Backend:

1. new `internal/netendpoint/` (type, `FromDevice` helpers for the adapter, `SafeHost`, `View`, tests);
2. `internal/adapter/vdcm/build_outputs.go`, `build_sources.go` (SRT, RIST; v1.1 Zixi); `dto.go` only if a field is missing (`profile` of the RIST output is already in `srtOutputDTO`);
3. `internal/discovery/plan.go` and `apply.go`: see section 6 (no event for the backfill);
4. `internal/path/model.go` (`EntityRef.Endpoint`), `internal/path/build.go:731-740` (`ref()` fills it from `m.Attrs`), goldens in `internal/path/testdata`;
5. `internal/query/http.go` (`entityRef`, members, the SQL that fills an `entityRef` adds the column `e.attrs->'netEndpoint'`), `internal/alarmtimeline` (optional `entityEndpoint`);
6. `internal/pids/store.go`, `model.go` (`Structure.Endpoint`); `internal/thumb/plan.go:66` (`Position.Endpoint`);
7. search: `internal/search/http.go:176-190` (add `{"network address", "e.attrs->>'netAddress'"}`), `internal/query/http.go:364` and `internal/query/listfilter.go:115` (add the same attr to the `q` filters of services and alarms);
8. phase 2: `internal/notify` (the entity name in a message gets ` (net :34004)`), `internal/reports` (root entity of an incident).

Web:

1. `web/src/api/readApi.ts` (`EntityRef.endpoint`, type `NetEndpoint`), `api/pids.ts`, the path types in `features/path/model.ts`;
2. new `web/src/domain/netEndpoint.ts`: `netText(ep, {prefix})`, `compactNet(ep, maxChars)` (the arrow form and the middle ellipsis), `netTitle(ep)`;
3. `features/path/model.ts`: `RowModel.net`, the `chain` of `originOf` (line 366: the final output and any SRT/RIST input get ` (net :34004)`), `pathText` lines (963-1010);
4. `features/path/flowModel.ts` `paramOf` (line 340) and the node tooltips (`FlowNode.tsx:127,~118`, `redundancy/parts.tsx:245`, `nodeSentence`);
5. `features/path/PathPanel.tsx` Selected block (two rows after Protocol, line ~298; the origin line at 309), `PathDiagram.tsx` rows (259, 375) and their `aria-label`/`title` (165-172);
6. `components/ui/Where.tsx` (muted suffix `net :34004`; tooltip always; covers alarm table and drawer, incidents, overview, service lists, device health);
7. `features/services/ServiceDetailPage.tsx` `MembersPanel`: column "Network endpoint" after Protocol (`m.endpoint?.text`, `–` when none);
8. `features/pids/PidDrawer.tsx` `describe()` (line 150): the last segment `RIST listener · net :34004` (today `ts?.address` is never set);
9. `features/thumbnails/ThumbnailTile.tsx`: tooltip and `alt` text (a caption line is optional);
10. the harness README line for `endpoint.html`.

The Metrics tab needs no change: it already shows the far end of each connection and the device's config text.

## 6. Migration and backfill

* **Nothing to migrate.** The next inventory of each device (at most 5 minutes after the deploy; or a Rediscover) rewrites the attrs of the SRT/RIST entities with the two new keys. The path engine then rebuilds each affected service: its stored graph changes (the new field is in the hash), so **one new path version per affected service**, no event (`path.updated` live message only). Services without SRT/RIST are untouched.
* **One thing to prevent: noise in the event list.** `ContentHash` includes the attrs, so the first inventory marks every SRT/RIST entity as changed and `writeEvents` (`discovery/apply.go:350-372`) writes one `config_change` "modified" event per entity (a single summary when more than 50 changed, `perEntityEventLimit`). The Overview "recent events" and the history would show a burst of "Configuration" entries that look like someone changed the devices. Recommendation: `diffEntity` ignores `attrs.netEndpoint` and `attrs.netAddress` (they are derived from the attributes that do report a change: `mode`, `receptionPort`, `destination`, `sourceIp`, `listenInterface`) and `writeEvents` writes no per-entity event for an update whose change list is empty *only because of that rule* (a test with a before/after pair pins it). The alternative, accepting the burst, costs nothing in code and one confusing hour for the operators.
* **Rollback** is removing the field from the UI; the attrs are inert.

## 7. Test plan

Fixtures are the real captures, replayed by the existing harness of `inventory_real_test.go` (`newReplay(t, ip)`), and the synthetic inventory of `inventory_synth_test.go` for what no capture has.

1. **Adapter, real captures** (`internal/adapter/vdcm/netendpoint_real_test.go`): `192.0.2.101` RIST output → `{listener, port 34004, bind 192.0.2.101, iface Data2}`, text `192.0.2.101:34004` *if* the lab check of section 9 confirms the bind, else `:34004`; SRT output → `{listener, 34003}` (target.interface `Any`: no bind); `203.0.113.103` SRT caller output → `{caller, host 203.0.113.12, port 5000}`; the two `192.0.2.101` SRT sources → `{caller, host 192.0.2.16, port 34001/34002}`; `203.0.113.104` all 14 SRT listener outputs → `receptionPort`; `192.0.2.103`, `203.0.113.103` listeners; `203.0.113.104` Zixi output (v1.1). Every `metricTS` and `label` is asserted unchanged.
2. **Oracle test against the metrics** (same file): for each capture with `metrics-9123.prom`, find the series whose `TS` equals the entity's `metricTS` and whose direction matches, and require `netEndpoint` and its `srt_config`/`rist_config` text to agree (`listener :34004` ↔ listener port 34004; `caller 203.0.113.12:5000` ↔ caller host and port). Real values on both sides, no hand-typed expectation.
3. **Grammar table** (`internal/netendpoint`): every row of 5.1, both directions, IPv6, FQDN, `Any` vs named interface with and without an interface table, `sourceIpOverrule` as an IP, port 0, missing host, caller with fixed local port, dual-streaming backup, RIST Simple port+1 sentence, unknown mode → none, a hostile host (`user:pw@x`, `http://h/?token=1`, spaces, 300 bytes) → no host, no text.
4. **Secrets guard**: a synthetic SRT, RIST, Zixi and RTMP inventory with the sentinel `SENTINEL-DO-NOT-SHOW` in `security.passphrase`, `authentication.passphrase`, `streamId`, `userName`, `streamKey`, URL userinfo and query; the test marshals all attrs, the path `EntityRef`s and the three API answers and fails when it finds the sentinel (the existing `streamId` attr and keys are excluded by name and documented).
5. **Discovery**: before/after entity pair differing only in `netEndpoint` → one update, empty change list, no event; a change of `receptionPort` → event with `attrs.receptionPort` and `attrs.netEndpoint` not listed.
6. **Path** (`internal/path`): `ref()` fills `endpoint` for an SRT/RIST/UDP member; `label` unchanged in every golden; `TopologyHash` differs only for services with an endpoint (a test pins the set); the origin chain input of a processed output.
7. **Query, pids, thumb**: members, alarm `entity`, `where`, PID `Structure`, thumbnail position carry the field; absent for UDP and TSFILE.
8. **Search**: `34004` and `:34004` find the RIST output; `192.0.2.16:34001` finds the caller input; `:26000` still finds by the internal port.
9. **Web** (vitest, the existing fixtures `pathFixtures.ts`, `flowFixtures.ts`, `groupFixtures.ts`): `netText`/`compactNet` table (arrow forms, middle ellipsis keeps the port at 12, 15, 19 characters); `paramOf` for input and output with and without bit rate; Selected panel rows; `Where` suffix and tooltip; Members column; PID header; Path as text; the `addressOfLabel` regex test still gets the internal port from the label. Visual check with the harness page (`endpoint.html`) at 1028 px and 375 px, dark and light.

## 8. Findings outside the request (found while reading; not part of this design's scope, each is a small separate fix)

1. **Possible secret in a link label.** `internal/path/edges.go:77-85` (`edgeLabel`) prints the correlation key for the types `udp`, `srt`, `rist`, `zixi`, **`rtmp`, `http_ts`, `abr_url`**. An RTMP key can be `rtmp:<streamKey>` (`keys.go:369-375`) and `http_ts`/`abr_url` keys hold the normalised URL **with its query** (`normalizeURL` strips userinfo but not the query), so a link over those protocols could show a stream key or a signed-URL token in the wire pill and the Links table. SRT/RIST/UDP/Zixi keys are addresses and safe. Fix: build those three labels with `displayURL`, or print only the host.
2. **Stored attrs with an unmasked query.** `destinationUrl` (RTMP output) and `serverUrls` (HTTP output) are written with `stripUserinfo`, which keeps the query (`build_outputs.go:172,249`), unlike `url` of ABR2TS sources, which uses `displayURL`. Search and the Members API return the attrs. Fix: `displayURL`.
3. **`connectedClients` in the attrs** changes the entity content hash whenever a client connects or leaves, so every change is an entity update and a `config_change` event (`build_outputs.go:217`). Not verified on the lab database. If it happens, it is the biggest source of noise in the same event list that section 6 protects.

## 9. What could not be determined without lab access

* **Whether a RIST listener whose target has no interface binds only to the output's own interface (`Data2`) or to every address.** The API gives no field; the adapter's correlation keys already assume the interface address (`TestRealSRTListenerKeysPerInterfaceIP`: `rist:192.0.2.101:34004`), the device's metric says only `listener :34004`. The same holds for the loop-through SRT output of `192.0.2.101` (port 3700). The design follows the keys, so the bind shown for those cases is an assumption (one constant, `listenerFollowsTSInterface`, see 5.2.1) until someone runs, on the device, `ss -lun | grep 34004` (read-only). If it answers `0.0.0.0:34004`, the rule changes to "a RIST output shows no bind unless `iface` is explicit", one line in the builder and the test.
* **Captures that do not exist:** an SRT or RIST *input* in listener mode, a RIST input at all, rendezvous mode, a dual-streaming output, hitless merge with a backup stream that is on, `sourceIpOverrule` with an IP, a host name instead of an IP, IPv6, a loop-through TS with SRT. The shapes are in the API document and the DTOs, the grammar tests use synthetic fixtures for them. The owner can list what the lab database has with one read-only query: `SELECT protocol, attrs->>'mode', (attrs ? 'receptionPort'), count(*) FROM entity WHERE protocol IN ('SRT','RIST') AND removed_at IS NULL GROUP BY 1,2,3;` (not run by this design).
* **MEG**: no capture, no document that differs from vDCM; behaviour unverified.
* **Whether a device ever returns a non-empty `passphrase`**: the API document says write-only and the captures answer `""`; the design does not depend on it because it never reads the field.
* **RTMP_ACCEPT and the HTTP output**: the address a device listens or serves on is not in the REST data this repository has.

## 10. Open questions for the owner

1. **The word.** `net` before the address, and the arrows `→` (to a destination), `←` (from a source), `↔` (rendezvous) as the module `connections.ts` already uses for the far end of a connection. Alternatives: `network`, `wire`. *Recommendation: `net`; it is short enough for a 128 px tile and says "not the internal port".*
2. **Scope of the first release.** SRT and RIST now (the request); Zixi in the same release because the data is the same kind and one attr more; RTMP, HLS/DASH, TS over HTTP afterwards, host only, because they need URL handling and the masking rule. *Recommendation: SRT + RIST + Zixi in v1; the URL types in v2.*
3. **Where else.** Alarm notifications (e-mail, webhook) and reports would carry `(net :34004)` after the entity name. *Recommendation: yes, but as a second step after the screens, so the text can be checked first.*
4. **Stream ID.** `docs/UI_DESIGN.md:139` once said the stream ID is shown (cut in the middle, full on hover). A stream ID can hold an access token. *Recommendation: never show it in this feature; if operators need to see it, a separate "reveal" on the Selected panel for an administrator.*
