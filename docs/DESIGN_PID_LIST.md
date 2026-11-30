# Design: PID list (and per-PID bit rate) for inputs and outputs

Status: owner decisions of 2026-11-12 applied; the backend is implemented (`internal/pids`, `internal/adapter/vdcm/pids.go`, `internal/devgate`, setting `pids`, API_SPEC §3.7a), tested against fixtures and fake devices only. The design and feasibility sections below were written before any code; no device was contacted and no lab database was read, neither for the design nor for the backend tests. Everything below comes from the repository, `reference/vdcm_api_doc.html`, `reference/dcm_user_guide.txt`, `reference/vDCM.postman_collection.json` and the stored captures in `reference/captures/`. What could not be verified without touching a device is listed in section 9 so that the owner can run those reads himself.

Mockups (`docs/mockups/`, made with the throwaway harness `web/.design-harness/pid.html`, delete it with the rest of the harness):

| File | Shows |
|---|---|
| `pid_icon_states_dark.png`, `pid_icon_states_light.png` | The icon on an input tile and an output tile of the Path lanes view (default, hover with tooltip, keyboard focus, open alarm names a PID, unavailable, no icon for kinds that cannot have a list), in the Members table, and in the Selected block panel |
| `pid_window_dark.png`, `pid_window_light.png` | The PID window in the "Why?" shell, the owner's example (programme with PMT 480, PCR 481, ES 201 eng and 202 spa Dolby Digital, ES 481 MPEG-2 video, unreferenced and EMM none) |
| `pid_window_alarm_dark.png` | The same with PID 481 flagged by an open alarm (CC Error) |
| `pid_window_mpts_dark.png` | An MPTS with six programmes, two expanded, four collapsed, filter, unreferenced and EMM PIDs, an alarm on one programme |
| `pid_window_states_dark.png` | Loading, device did not answer, device has no list, no programmes, frozen time window, stale read |
| `pid_window_bitrate_dark.png` | The table with current, average, minimum and maximum columns and a tiny bar (bit rate is exposed by the REST API, section 3) |

All values in the mockups are illustrative (the PID structure is the owner's example; the bit rates are invented but consistent with the lab scrape of that service, about 11.6 Mbit/s).

## 0. Owner decisions (2026-11-12) and what changed in this document

1. On demand, nothing stored; PID data is live only (as proposed).
2. **The bit rate is shown by default**, not behind a toggle (this replaces §6's "off by default" and §8 item 12), with a refresh button that updates only the bit rate. To keep the window fast the backend has **two routes** instead of the single `GET .../pids?bitrate=1`: `GET /api/v1/entities/{entityId}/pids` (structure only; device `.../Pids`; `fresh=1` bypasses the 30 s cache) and `GET /api/v1/entities/{entityId}/pids/bitrates` (device `.../Bitrates?includePids=true`; 5 s cache; `fresh=1` bypasses it). The window draws the structure when the first arrives and fills the bit rate when the second does; the refresh button calls only the second. §4.2, §4.3, §4.5 and §6 below are edited accordingly; the `bitrate=1` parameter and the `bitrate` blocks of §4.3 no longer exist.
3. The icon places of v1 are a web matter (§5.2); the backend only serves the routes. Thumbnails and the alarm drawer come later.
4. Kill switch: the setting `pids` (`{enabled}`, default on, `GET /settings/pids` for viewers and `PUT` for administrators, in the style of `thumbnails.enabled`). Off, both routes answer `404 disabled` and the page hides the icon (it reads `GET /settings/pids`).
5. A device that refuses the read with 403 (a guest REST account) is answered `502 not_permitted` with a message that a REST user account with read access is needed. No account management is built. The read-only rule is enforced by a guard test: the adapter exposes the two reads only, the `PUT` of `OutputTSs/{id}/Pids` and every `Bitrates/Reset` are in no allow-list (`TestPIDPathsAreReadOnly`, `TestOnlyReadsReachTheDevice`).

## 1. Verdict

| Question | Answer |
|---|---|
| Is a PID list available over REST? | **Yes**, on vDCM, for input TSs, input services, output TSs and output services. One `GET` per entity. |
| MEG? | The repo treats MEG as the same REST API (`docs/API_SPEC.md:594`, `docs/UI_DESIGN.md:486`, `docs/REDUNDANCY_DESIGN.md:55`); the API document is a single "Device Platform API" for both (`reference/vdcm_api_doc.html` names MEG only in version notes, for example lines 420-471). **No MEG capture exists** (all five stored captures are vDCM 26.01), so MEG support is "same API, not verified". |
| Is it live or configured? | Input side: live, read-only, as the device parses PAT/PMT. Output side: the device's computed output composition (with source PID and a PID property bit field), plus configured unreferenced, EMM and custom PIDs. |
| Is per-PID bit rate exposed? | **Yes, over REST** (not in the Prometheus scrape): `Bitrates?includePids=true`, four numbers per PID: current, average, minimum, maximum, in Mbit/s, "since reset". Mockup c) is therefore drawn. |
| Recommended backend | On-demand, read-only, cached for seconds, nothing stored (like the thumbnails). |
| Recommended UI | An icon on the tiles/rows plus a right-hand window that reuses the `Drawer` of the "Why?" link; a grouped table, not a tree. |

## 2. Feasibility: the endpoints

All calls are `GET`, with the same login token the monitor already uses (`Authorization` header, `reference/vdcm_api_doc.html` "Request headers"); no body. The monitor's client allows any `GET` path (`internal/adapter/vdcm/client.go:294-300`), so no new permission machinery is needed on the adapter side, only new typed methods.

| Entity kind in the monitor | Device endpoint (method, path) | Query | Doc "Resource since" | Doc line (`vdcm_api_doc.html`) |
|---|---|---|---|---|
| `source` (input TS: UDP/RTP `XGRESS`, SRT, RIST, Zixi, RTMP, ABR2TS, TSFILE, ASI, ...) | `GET /api/v2/Sources/{id}/Pids` | `full` (Boolean, default false) | V13.00.00 | 100106 |
| `source`, all at once | `GET /api/v2/Sources/Pids/Bulk` | `full` | V25.01.00 | 99652 |
| `input_service` | `GET /api/v2/InputServices/{id}/Pids` | none | V13.00.00 | 99152 |
| `output_ts` (SRT, UDP, RIST, Zixi, HTTP outputs are all `OutputTSs`) | `GET /api/v2/OutputTSs/{id}/Pids` | `full` | V20.00.00 | 167079 |
| `output_ts`, all at once | `GET /api/v2/OutputTSs/Pids/Bulk` | `full` | V25.01.00 | 166467 |
| `output_service` | `GET /api/v2/OutputServices/{id}/Pids` | none | V20.00.00 (`pidProperty` V21.01.00) | 158364 |
| `output_service`, all at once | `GET /api/v2/OutputServices/Pids/Bulk` | `full` | V21.01.00 | 158092 |

Path ids are the device resource UUIDs the monitor already stores as `Entity.NativeID` (`internal/adapter/vdcm/inventory_types.go:94-104`). Responses to errors, as documented for every one of these calls: 401, 403, 409, 410, 500, 503, 508 (the doc lists 409 "Conflict" and 410 "Gone" on all of them).

**Not available** (no `/Pids` endpoint exists in the document): `processing_service`, `profile`, `packager`, `packager_format`, `decode_output`, `output_ltts` (loop-through TS output), SDI/essence inputs (they are not TS sources), and ABR/transcode services. For ABR and linear encode/transcode services the device offers only per-PID *bit rates* (`pidBitrates` of `ABRServices/{id}/Bitrates?includeProfiles`, see the real capture in section 3), not a PID structure. Those get no icon.

There is **no stored capture of a `/Pids` response** (the capture script `tools/capture-vdcm.sh` never asked for them: `grep -il pids reference/captures/*/_index.txt` is empty). The only evidence of the shapes is the API document's examples and models and two request URLs in `reference/vDCM.postman_collection.json` (lines 1552 and 1935). Section 9 lists the reads that settle this.

### 2.1 Response shapes (from the API document models, lines 202719-203122 of the text conversion; examples at html 99151-99312, 100105-100340, 158364-158480, 167079ff)

Input TS, `GET /api/v2/Sources/{id}/Pids` (model `InputTsPids`):

```json
{
  "services": [ {
    "serviceUUID": "00010000-0000-0001-0000-000000000001", "inputSID": 1, "serviceName": "Service",
    "pmt": 110, "pcr": 111,
    "ecm": [ { "pid": 188, "caSystem_id": 143 } ],
    "es": [ { "pid": 159, "componentTag": 1, "streamType": 8, "streamTypeDescr": "MPEG2_Layer2Audio",
              "scrambled": false,
              "language": [ { "langCode": "ENG", "audioType": 4 } ],
              "ecm": [ { "pid": 178, "caSystem_id": 143 } ] } ] } ],
  "emm_pids":   [ { "pid": 109, "caSystem_id": 168 } ],
  "unref_pids": [ { "pid": 117 } ]
}
```

Input service, `GET /api/v2/InputServices/{id}/Pids`: the single `services[]` element above (no `emm_pids`/`unref_pids`). `componentTag` is "the component tag value if present, else 0xFF"; `serviceName` and `serviceUUID` are "New in V24.01.00".

Output TS, `GET /api/v2/OutputTSs/{id}/Pids` (model `OutputTsPids`): `services[]` like the input but each service has `pmtPid {pid, pidProperty}`, `pcrPid {pid, pidProperty}` (the older flat `pmt` and `pcr` are deprecated from V21.01.00), and each `es[]` carries `pid` (output PID), `sourcePid` (input PID it came from), `streamType`, `streamTypeDescr`, `language[]`, `ecm[]`, `pidProperty`; `emm_pids[]` and `unref_pids[]` carry `source {sourceId, sourceUrl, pid}` and an output `pid` that is `null` when not used (V21.03.01); `custom_service_pids[]` is configuration (`outputSID`, `streamType`, `source` or `preferredOutputPid`). **The same URL accepts `PUT` (html 167488): the monitor must never send it** (rule below).

`pidProperty` (a bit field, text of `OutputServicePids_pmtPid` at html near 232572 of the conversion): "Bit 0: PID present in input TS or not; Bit 1: PID scrambled; Bit 2: PID descrambled; Bit 3: PID is not correctly descrambled; Bit 4: PID is scrambled at input". This is the data behind the GUI icons "elementary stream at the output for which the PID is missing at the input" and scrambled/descrambled (`dcm_user_guide.txt:4195-4210`). The polarity of bit 0 is not stated unambiguously: verify (section 9).

`streamTypeDescr` is an enum of 65 names (`MPEG2_Video`, `MPEG_H264_Video`, `DVB_DolbyDigitalAudio`, `ATSC_DolbyDigitalAudio`, `MPEG_PES_PrivateData`, `DVB_Subtitles`, `DVB_EBU_TXT`, `SCTE35`, `MPEG_H265_Video`, `UserPrivate`, `InvalidEsType`, `AV1_Video`, ...). The input-side enum in the document is shorter than the output-side one (it stops at `MPEG_MetadataIn_PES_Packets`), which looks like a documentation gap, not a different vocabulary; the normaliser must accept unknown names.

### 2.2 How it maps to the GUI tree of the owner's screenshot

| GUI node | Field |
|---|---|
| `ULTRA Champions League (1) ON ID:1, TS ID:1 (RTP)(233.31.1.11:50000)` | the `source` entity (address, ON ID/TS ID are in the inventory: `xgressSettings.ONID`, `TSID`, `targetIp`, `targetUdp`, lab capture `192.0.2.101/api_v2_Sources_00010000-0000-0009-0000-000000000001_full_true.json`); programme name and SID from `services[].serviceName`, `inputSID` |
| `Unreferenced PIDs (None available)` | `unref_pids` empty |
| `EMM PIDs (None available)` | `emm_pids` empty |
| `PMT: 480`, `PCR: 481` | `services[].pmt`, `services[].pcr` |
| `ES: 201 (0x81 -- DolbyDigital audio) (eng)` | `es[].pid`, `streamType` (hex shown), `streamTypeDescr`, `language[].langCode` |

### 2.3 Cost, scope, permissions

* **Per entity, not per device.** The bulk endpoints exist but return every source or output of the device (hundreds of entries on a loaded device); do not use them for a click-driven window. They are V25.01.00 and later for sources and output TSs (`HasPidsBulk` in `internal/adapter/vdcm/device.go:643-648` is only that version gate and nothing calls it yet).
* A single-entity call returns a few KB (an MPTS with 100 PIDs is about 20 KB of JSON). It is a read of device state; the device's own limits are in `docs/DEVICE_LOAD.md` (the REST layer allows 10 parallel `runtime` requests in total, shared with other clients: line 72; the client is rate limited to 5/s, burst 10: `client.go:50-51`). Cost class: same as one `Sources/{id}` read. Not verified under load.
* Permission on the device: the doc lists 403 "Not authorized" on all calls. The monitor's read account may be `rest_user` or `rest_guest` (`internal/adapter/vdcm/device_types.go:207-216`); a guest gets 403 on the decode endpoints. Whether a guest may read `/Pids` is **not documented**: unverified.
* Version: do not gate by version string for MEG (its numbering is different: "vDCM 15.0 and MEG 1.0", html lines 445-471). The single-entity endpoints are old enough everywhere; try the call and treat `404`, `410`, `405` as "not supported" (the client already does: `errors.go:49-50`, `ErrNotSupported`).

## 3. Per-PID bit rate: verdict, EXPOSED over REST (not in the scrape)

**Scrape (Prometheus on `:9123`)**: not exposed per PID. The scrape has `vdcm_ts_in_bitrate_gauge`, `vdcm_svc_in_bitrate_gauge`, `vdcm_ts_out_bitrate_gauge`, `vdcm_svc_out_bitrate_gauge` (labels `TS`, `SvcName`, `service_id`, ...; `internal/metrics/metrics.yaml:55,65,88-91`; captured in `reference/captures/*/metrics-9123.prom`) and one per-PID series, `vdcm_cc_error_sum_total{pid=...}` (continuity errors, `metrics.yaml:56`). No per-PID bit rate series exists in any capture.

**REST**: exposed. Endpoints (all `GET`, "Resource since V22.00.00"):

| Entity | Endpoint | Query | Doc |
|---|---|---|---|
| input TS | `/api/v2/Sources/{id}/Bitrates` | `includePids=true` (PIDs of the TS, including PAT/PMT/SDT-type components), `includeServices=true`, `includeServicePids=true` (PIDs per service) | html 66008 |
| input service | `/api/v2/InputServices/{id}/Bitrates` | `includePids=true` | html 65097 |
| output TS | `/api/v2/OutputTSs/{id}/Bitrates` | `includePids`, `includeServices`, `includeServicePids` | html 65539 |
| output service | `/api/v2/OutputServices/{id}/Bitrates` | `includePids` | html 65318 |

Shape (models `BitratesSources_pidBitrates`, `BitratesInputServices_pidBitrates`): `pidBitrates: [{ "pid": 1440, "name": "ES", "esType": "AAC audio (ADTS)", "bitrates": [current, average, minimum, maximum] }]` in Mbit/s. The description reads "first is current bitRate, second is average bitRate, third is minimum bitRate, fourth is peak bitRate" (the TS level of the same endpoint says "All the bitrates are in mbps").

**Real device evidence** (the lab capture `reference/captures/203.0.113.103/api_v3_ABRServices_aecda312-be0a-4716-85f7-cd4e8a3d1785_Bitrates_includeProfiles_true.json`, line 1; same `pidBitrates` model on ABR services):

```json
{"pid": 1440, "name": "ES", "esType": "AAC audio (ADTS)", "bitrates": [0.136864, 0.13429, 0.0, 0.14288]},
{"pid": 1424, "name": "PCR", "esType": "--", "bitrates": [0.0, 0.0, 0.0, 0.0]},
{"pid": 1424, "name": "ES",  "esType": "H264 video", "bitrates": [0.0, 0.0, 0.0, 0.0]}
```

Findings from it: the four values are numbers (the document's examples show strings; do not trust them); the same PID can appear twice (PCR and the video ES on PID 1424), so rows must be merged by PID; `esType` here is GUI-style text (`H264 video`, `User Private`, `Subtitles`), a different vocabulary from the `streamTypeDescr` enum of `/Pids`, so join the two by PID and show the PID list's type. The device does return the 4-value arrays for `Sources/{id}/Bitrates?includeServices=true` too (`reference/captures/*/api_v2_Sources_*_Bitrates_includeServices_true.json`: `totalBitrates [20.000192, 19.999991, 19.998688, 20.000192]` = current, average, minimum, maximum); `includePids` itself was never captured on a Sources endpoint.

**Lab finding (2026-11-12, TSFILE input of vDCM-Source-01):** with `includePids=true` alone the page showed the TS total and stuffing but a dash in every per-PID cell, so the device answered with totals and no usable per-PID rows. The API document (`get /api/v2/Sources/{id}/Bitrates`; models `BitratesSources`, `BitratesSources_pidBitrates`, `BitratesSources_serviceBitrates`, `BitratesSources_serviceBitrates_pidBitrates`) defines three flags for a Source: `includePids` (top-level `pidBitrates`: `pid`, `name`, `bitrates`; the model has no `esType`), `includeServices` (`serviceBitrates`: `inputServiceUuid`, `serviceName`, `bitrates`) and `includeServicePids` (`pidBitrates` inside `serviceBitrates[]`: `pid`, `name`, `esType`, `bitrates`; needs `includeServices`). It is not known whether the device sends the top-level list for a Source or only the nested one, so for kind `source` (and `output_ts`, see the next paragraph) the adapter now asks `Bitrates?includePids=true&includeServices=true&includeServicePids=true` and decodes both places, top-level rows first, a row with the same (pid, name, esType) in both given once (an empty `esType` matches). Other kinds keep `includePids=true`. When the answer holds no per-PID row at all the bit rate response carries the warning `no_pid_rates` (API_SPEC §3.7a), the service logs the names of the answer's top-level members at debug level, and the window says "This device sent only the TS total, no per-PID bit rates, for this input." under the table (the dashes stay, the TS total line stays).

**Lab finding 2 (2026-11-12, output TS, ULTRA Champions League, structure PIDs 480 PMT, 201, 202, 481 PCR+video):** with `includePids=true` alone the device's top-level `pidBitrates` held only the system PIDs (PAT 0, CAT 1, SDTa 17; none of the programme PIDs), `payloadBitrates [12.823104, 10.378213, 0.006016, 16.244704]` and `stuffingBitrates [7.176896, 9.621787, 3.755296, 19.993984]`. The document (`get /api/v2/OutputTSs/{id}/Bitrates`; models `BitratesOutputTSs`, `BitratesOutputTSs_pidBitrates` (pid, name, bitrates), `BitratesOutputTSs_serviceBitrates` (outputServiceUuid, serviceName, bitrates, pidBitrates), `BitratesOutputTSs_serviceBitrates_pidBitrates` (pid, name, esType, bitrates)) names the same three flags as for Sources, and the ES rates are documented under `serviceBitrates[].pidBitrates` (`includeServices` + `includeServicePids`). So `output_ts` now asks the same three-flag query as `source`, with the same decode and merge. `InputServices` and `OutputServices` have only `includePids` in the document (no service split) and are unchanged. The window shows per-PID rates the structure has no row for in a group "Other PIDs in the TS", a TS payload line for an output TS (it has `payload`, not `total`), and, if after the merge no programme PID has a rate, one quiet line saying the device sent per-PID rates only for system PIDs.

**Window of min, max, average**: not a rolling window. The user guide says "Avg, Min, Peak ... since reset" for services, components and TSs (`dcm_user_guide.txt:39114-39119`, `39168-39171`, `39190-39193`). The device keeps these counters until someone calls `PUT /api/v2/Sources/{id}/Bitrates/Reset` or `OutputTSs/{id}/Bitrates/Reset` (html 66358; also `AppSettings/Xgress/Bitrates/Reset`, V24.01.00). The reset time is **not exposed**, so the UI must say "since the device's last reset" and cannot give a date. The monitor never calls any `Reset` (read-only rule); a GUI operator may, which silently restarts the statistics.

Because the reset is shared and unseen, a monitor-side "min/max over the last N minutes" per PID is not possible from this endpoint; it would need polling and storing every PID, which the design rejects (data volume). The scrape-side TS and service bit rate time series remain the history; the PID window shows the device's figures as they are.

## 4. Backend design

### 4.1 Decision: on demand, nothing stored

Poll-and-store was rejected: the PID structure changes rarely and is looked at rarely; polling every entity of every device would multiply device reads (hundreds of `Pids` calls per cycle on a loaded device, against the 10-parallel REST budget in `docs/DEVICE_LOAD.md:72`) for data nobody views; per-PID bit rates stored as series would be the high-cardinality cost the metrics layer already works to avoid (`internal/metrics/events.go:23-24` caps PID series at all). On demand costs the device nothing while nobody looks, and the existing thumbnail service is a proven template (`internal/thumb`: viewer role, per-device gate, coalescing, stale-on-error, down-device back-off).

### 4.2 Endpoints

Two routes, both role `viewer` like thumbnails (`internal/thumb/http.go:34-35`), both `GET`, both for an `entityId`, the monitor entity id the UI already has on every path row (`RowModel.id`, `web/src/features/path/model.ts:142`):

| Route | Device read | Cache | Query |
|---|---|---|---|
| `/api/v1/entities/{entityId}/pids` | `.../{id}/Pids` | 30 s | `fresh=1` (skip the cache, still bounded, like `thumb` `?fresh=1`); `serviceId` (optional: the monitor service the window was opened from, so that the programme of that service is marked `ofThisService`, `scope: service` as in the thumbnail positions, `docs/API_SPEC.md:635`) |
| `/api/v1/entities/{entityId}/pids/bitrates` | `.../{id}/Bitrates?includePids=true` | 5 s | `fresh=1` |

Resolution: entity id to (device, kind, native id) from the stored entities; kind selects the device call (table in section 2). Kinds without one answer `404` `not_supported`. Switched off by the setting: `404` `disabled`.

Why two: the structure changes rarely and is wanted at once; the bit rate is a second device read with its own rhythm (5 s) and its own refresh button. A window that waited for both would be as slow as the slower; with two routes it draws the structure, then fills the bit rate. A viewer that refreshes the bit rate every 10 s never re-reads the structure.

### 4.3 Responses (additive; new routes, no existing shape changes)

The implemented shapes are in `docs/API_SPEC.md` §3.7a; this is the design record. `GET /entities/{entityId}/pids` (structure only):

```json
{
  "entityId": "e-1234", "kind": "source", "side": "input", "label": "IN RTP 233.31.1.11:50000", "protocol": "UDP",
  "vdcmId": "v-…", "vdcmName": "xCoder 03",
  "ts": { "onId": 1, "tsId": 1 },
  "readAt": "2026-11-12T11:38:12Z", "cached": false, "stale": false,
  "programs": [{
    "sid": 1, "name": "ULTRA Champions League", "serviceEntityId": "e-…", "ofThisService": true,
    "pmt": { "pid": 480, "hex": "0x01E0", "pidProperty": null },
    "pcr": { "pid": 481, "hex": "0x01E1", "pidProperty": null },
    "streams": [{
      "pid": 481, "hex": "0x01E1", "role": ["pcr", "video"],
      "streamType": 2, "streamTypeHex": "0x02", "typeText": "MPEG-2 video", "deviceType": "MPEG2_Video",
      "languages": [], "componentTag": null,
      "scrambled": "clear",
      "ecm": [], "sourcePid": null, "missingAtInput": null, "pidProperty": null,
      "alarmIds": ["a-77"]
    }],
    "ecm": []
  }],
  "unreferenced": [], "emm": [], "custom": [],
  "alarms": [{ "id": "a-77", "entityId": "e-…", "name": "CC Error", "severity": "major", "state": "open", "since": "…", "pids": ["481"] }],
  "warnings": []
}
```

`GET /entities/{entityId}/pids/bitrates` (per-PID bit rate; the figures the device keeps since its last reset):

```json
{
  "entityId": "e-1234", "kind": "source", "vdcmId": "v-…", "vdcmName": "xCoder 03",
  "observedAt": "2026-11-12T11:38:12Z", "cached": false, "stale": false,
  "unit": "Mbit/s", "since": "device reset",
  "pids": [
    { "pid": 481, "name": "PCR", "esType": "--", "current": 0, "avg": 0, "min": 0, "max": 0 },
    { "pid": 481, "name": "ES", "esType": "MPEG-2 video", "current": 11.223, "avg": 10.644, "min": 7.912, "max": 12.371 }
  ],
  "total": { "current": 12, "avg": 11.8, "min": 11, "max": 12.5 }, "stuffing": { "current": 0.4, "avg": 0.4, "min": 0.3, "max": 0.9 },
  "warnings": []
}
```

Rules: `scrambled` is one of `clear`, `scrambled`, `descrambled`, `descramble_failed`, `unknown` (from `scrambled` on inputs, from `pidProperty` bits on outputs); the PMT is a `pmt` row with no type, and a PCR on a PID that carries no stream is a `pcr` row; a PCR PID that is also an ES PID gives one stream with roles `pcr`, `video`; roles are `pmt`, `pcr`, `video`, `audio`, `data` (rows of ECM, EMM, unreferenced and custom PIDs carry `ecm`, `emm`, `unreferenced`, `custom`); `typeText` comes from the normaliser table (section 7), `deviceType` is the raw enum text, kept so a table mistake is visible and replayable; bit rate numbers are exactly the device's (Mbit/s, three decimals shown by the UI); a figure the device did not send is absent, not zero; the bit rate rows are the device's rows in its order, so a PID that appears twice (PCR and the video ES) appears twice, told apart by `name` and `esType`, and the page merges them by PID; `languages` are ISO 639-2 codes lower-cased with `audioType` kept (and `audioTypeText`); PIDs are numbers with a `hex` (the UI shows decimal and `0x%04X`). `missingAtInput` reads bit 0 of `pidProperty` as "PID present in input", which the document does not state (section 9, item 3): unverified.

### 4.4 Errors (problem documents, reason in `errors[0].code`, as thumbnails do; the same table for both routes)

| Case | Status, code | Icon afterwards |
|---|---|---|
| unknown entity | 404 `no_entity` | none |
| switched off by the setting `pids` | 404 `disabled` | no icon |
| kind has no list (processing, profile, packager, decode, loop-through) | 404 `not_supported` (implemented as the same code as the device's 404, the problem text says no list for the kind) | no icon (decided by kind in the UI, never requested) |
| device says 404, 410 or 405 | 404 `not_supported` | disabled, tooltip says so, remembered 10 min in the browser cache |
| device registered but disabled, or REST down per registry, or the device does not answer | 502 `device_unreachable` | normal, window shows the error |
| no usable read credential stored (or no master key) | 502 `no_credential` | normal |
| timeout (8 s like thumbnails) | 504 `timeout` | normal |
| 401 after re-login, 403 | 502 `not_permitted`; the message says a REST user account with read access is needed for this feature | disabled with the reason |
| 409 Conflict from the device (documented on every call; today `classifyStatus` maps it to `ErrDecode`, `errors.go:53-60`) | 502 `device_conflict`, window offers Retry | normal |
| device busy (429/503) or the per-device gate full | 429 `busy` + `Retry-After: 2` | normal |
| the device failed on the request (5xx other than 503) | 502 `fetch_failed` | normal |
| device answers 200 with no services and no PIDs | 200, `programs: []` | normal, "No programmes found" |
| unparsable body, or a 4xx the monitor does not know | 502 `bad_answer` | normal |

### 4.5 Caching, rate limits, read-only rule

* One in-memory entry per (device, endpoint, entity) and per route: structure TTL **30 s** (the PID set changes on the order of minutes), bit rate TTL **5 s** (the GUI refreshes at 10, 30 or 60 s: `dcm_user_guide.txt:39098-39104`). Request coalescing (one device call shared by every viewer, also one who left) and a per-device gate (at most 2 in flight, 4 per second, a device that timed out or did not answer left alone for 10 s, a busy one for 2 s, the last good answer served stale for up to 2 minutes with `stale: true`). The gate and the coalescing were moved out of `internal/thumb` into `internal/devgate`, which both services use.
* A viewer who presses Refresh in a loop costs the device at most one call per second per entity (`fresh=1` is bounded by a 1 s minimum between reads, like `thumb` `MinFresh`).
* Read-only: the adapter gets typed `GET` methods only (`PIDs`, `PIDBitrates`, covering the four entity kinds) on the read `Client`; the `Reset` and the `OutputTSs/{id}/Pids` `PUT` are not in any allow-list. `TestPIDPathsAreReadOnly` asserts that the write allow-list does not name them and that the read client refuses every method but `GET`; `TestOnlyReadsReachTheDevice` asserts that the paths the fake device sees across the whole battery are `GET` and nothing else, and that the `Reader` the service holds has exactly the two read methods. The bit rate query string is exactly `includePids=true` (for an input TS and an output TS: `includePids=true&includeServices=true&includeServicePids=true`, the three flags the document names for Sources and OutputTSs); the only other query ever sent is `full=true`, once, when a TS answer lists its services as bare references (risk 2).
* Kill switch: the setting `pids` (`{enabled}`, default on), see section 0, item 4. Read with a 10 s memory like `thumbnails`; off, no device request is made.
* Audit: none (reads are not audited; thumbnails are not either). The setting change is audited (`settings.pids.update`).
* Logs: failures are logged at debug level with the device id, the entity kind, the HTTP status and the reason code; never a credential, a token or a source URL (`TestLogsHoldNoSecrets`).

### 4.6 Joining the monitor's own knowledge (flagging problem PIDs)

The monitor already attaches PIDs to alarms: `GET /alarms` returns `pids: ["481"]` taken from `detail.measureDetail.PID`, else from the subject (`internal/alarmtimeline/pid.go:25-80`, `docs/API_SPEC.md:174`; the lab shows `PTS Discontinuity ... PID 202` and `CC Error` series per PID: `reference/captures/192.0.2.100/api_v2_AlarmHistory_count_50_sort_newest_first.json`). The catalogue has no monitor-own PID alarms ("PCR missing", "PID lost" are device alarms mirrored under their device names): the device types that name PIDs are CC Error (3), PID Error (9), Unreferenced Pid Error (32), PAT Error (34), PMT Error (35), PMT section exceeds 1K (36), User Selected PCR PID Error (75), No PCR Present (90, vMFP) and the VMFP PID alarms (`internal/alarm/catalogue_table.go:72,142`, the lab `AlarmSettings_Xgress` capture).

The handler adds `alarms[]`: the open and flapping alarms bound to the entity and to the services it contains (same filter as `GET /alarms?entityId=` plus `state=open`, one query, `internal/query`), each with its `pids`; every stream whose PID is in an alarm's `pids` gets `alarmIds`. Alarms with no PID (PMT Error, UDP stream loss) stay in `alarms[]` and are shown in the banner, not on a row. The join is a database read made on every request, also when the structure comes from the cache, so a new alarm shows at once (implemented in `internal/pids/store.go`: the open, flapping and clearing alarms bound to the entity, to the services it contains and to the TS it belongs to; any alarm whose detail or subject names a PID flags the rows, which includes the PID-naming kinds of the catalogue). This is free (no device call) and also feeds the icon's alarm dot (the icon can show "an open alarm names a PID" from data the Path view already holds, without reading the device).

## 5. UI design

### 5.1 How "Why?" works today (what the window must reuse)

`WhyButton` (`web/src/features/path/ExplainDrawer.tsx:14-31`) is a plain text button ("Why?" or "Why is this unresolved?") that stops propagation and mounts `ExplainDrawer`, which runs `useQuery(explainQuery(entityId))` (`web/src/api/correlation.ts:70-75`, `staleTime` 30 s) inside the product `Drawer` (`web/src/components/ui/Drawer.tsx`): a Radix Dialog on the right edge (`w-[min(32rem,100vw)]`, scrim, `border-l`, `bg-raised`, slide-in), title, optional description and `titleExtra`, Esc and the X close, focus trapped and restored, body scrolls, optional footer. Loading is `SkeletonRows` with a label, failure is `QueryError` with Retry. It is wired into the Path tab: the unresolved stub (`PathDiagram.tsx:554`, `DeviceFlow.tsx:326`), a backup lane header (`redundancy/lanes.tsx:351-354`) and the backup box (`BackupParts.tsx:81`).

The PID window is a second user of the same `Drawer`. One change to the shell: `Drawer` has a fixed `w-[min(32rem,100vw)]` class and `cn` is plain `clsx` (`web/src/lib/cn.ts`), so a width passed in `className` would not reliably win; add a small `width` prop (default unchanged) used as `style={{ width: 'min(<w>, 100vw)' }}`. The mockups use 44 rem (one programme), 54 rem (MPTS) and 72 rem (with bit rate).

### 5.2 Where the icon goes

The product has **no "device Inputs/Outputs table"** and no entity "Explorer": the device page tabs are Overview, Health, Services, Alarms, Metrics, Interfaces, Processes, Licences (`web/src/features/vdcms/search.ts:37-46`), and "explorer" in the docs is the Metrics explorer. The places that show an input or output entity are:

| Place | File | v1? | How |
|---|---|---|---|
| Path tab, lanes (redundancy) view: input tiles and output tiles | `features/path/redundancy/parts.tsx` `CompactNode` / `NodeShell` (has an unused `aside` slot, `parts.tsx:187-277`) | **yes** | icon in the top-right corner, health shape stays bottom-right; title row gets right padding |
| Path tab, Selected block panel (right of the diagram; also the only place for the classic Flow view and the Table view rows) | `features/path/PathPanel.tsx` `Selected` (`:266-`) | **yes** | a "PID list" button next to Clear selection, and a one-line summary ("1 programme, 4 PIDs, none scrambled" from the last read, if any) |
| Service Members tab (table of entities) | `features/services/ServiceDetailPage.tsx` `MembersPanel` (`:146-`) | **yes** | a trailing "PIDs" column, icon button; empty cell for kinds without a list |
| Classic Flow node, Table-view rows | `FlowNode.tsx`, `PathDiagram.tsx` | no, later | no room on the row; the Selected panel covers them (click the row, then the button) |
| Thumbnails tab positions | `features/thumbnails` | later | positions are exactly the inputs and output TSs; a natural second home |
| Alarm drawer (alarm names PID 481 on entity X) | `features/alarms/AlarmDrawer` | later | "Show PIDs" link would open the same window, highlighting PID 481 |

Icon: lucide `ListTree` (the project's set is `lucide-react`, 1.x; the glyph exists), 14 px in a 24 px square button (the tile is 46 px tall; 24 px meets the target size rule). Accessible name "PID list of input IN RTP 233.31.1.11" (or "output"), `title` and the visible tooltip text "PID list: programmes, PMT, PCR and streams, read from the device now". It is a real `button` outside the tile button (like the `aside` link and `SwitchButton`: not nested interactive content), `nodrag nopan`, `stopPropagation`, always in the tab order directly after its tile.

When shown (decided without any device call):

* **Shown** for `source` and `output_ts` rows in the path (input and output tiles), `source`, `output_ts`, `input_service`, `output_service` in tables.
* **No icon** (absence is the statement) for processing blocks, profiles, packagers, decode outputs, loop-through TS (`output_ltts`), and for devices that are disabled in the registry.
* **Disabled** (`aria-disabled`, muted, tooltip with the reason, never `disabled` so it stays reachable and explains itself) after a read answered `not_supported` or `not_permitted`; the answer is remembered in the browser for 10 minutes so a click does not repeat a known 404.
* **Alarm dot** (small red dot plus screen-reader text "an open alarm names a PID") only when the data already loaded for the page says so; optional.

### 5.3 The window: a grouped table, not the GUI's tree

Recommendation: **a table grouped by programme** (a `<table>` with one `<tbody>` per programme and a header row per programme with a disclosure button), columns PID (decimal and hex), Role (chips PMT, PCR, VIDEO, AUDIO, DATA...), Type (`0x81 DolbyDigital audio`), Lang, Scrambled (lock glyph plus word), Notes (ECM, CA system, alarm chip). Why not the tree:

1. The tree is only two levels deep (TS, programme, stream); a tree adds indentation and toggles but no information. The device GUI already has the tree for people who want it.
2. The questions asked in operations are "which PID is 481", "what is on 0x1E1", "which streams are scrambled", "which PID has the alarm": a flat, aligned column of PIDs answers them; the alarm text carries a PID number (`pids: ["481"]`), so a PID-keyed table is the natural place to land.
3. Columns allow the bit rate figures (current, average, min, max, bar) to sit beside the same row; a tree has no columns.
4. MPTS: hundreds of PIDs need filtering and "problems only", which is a table feature. Programmes fold and unfold; a programme with an alarm shows the count while collapsed, and a collapsed header never hides a problem.
5. Accessibility: a real table with `scope` headers and `aria-expanded` programme buttons is simpler and more reliably announced than a `role="tree"`.

Content of the window (mockups):

* Title "PIDs of this input" or "PIDs of this output", a `LIVE` chip, description in mono: `device · programme (SID) · ON ID, TS ID · protocol address` (the same way `ExplainDrawer` puts the device and input name in the description).
* Toolbar: "Read from xCoder 03 at 11:38:12 (4 s ago). Live from the device, not stored." and a Refresh button (`?fresh=1`). Filter box, "Problems only", "Scrambled" and "Expand all" appear when the list has more than one programme.
* Banner when open alarms name a PID or concern the input: "1 open alarm names a PID: CC Error on PID 481 since 11:21. Open the alarm". A flagged row has the severity colour strip at its left edge, a tinted background and the alarm chip in Notes (shape, name, severity word: never colour alone). A programme header shows "N alarm" while collapsed.
* Below the table, a small block "Unreferenced PIDs" and "EMM PIDs" with "None available" or the PIDs (CA system id in decimal and hex), as in the GUI.
* States (`pid_window_states_dark.png`): loading (`SkeletonRows`, label "Reading the PIDs from xCoder 03"), error with Retry (`QueryError`/`EmptyState`), "No PID list for this input" (neutral), "No programmes found" (with the alarms still shown), stale read (amber strip, the previous table below), frozen window.
* Keyboard and focus: the `Drawer` gives Esc, focus trap and focus return to the icon button; the table is reachable by Tab through the programme buttons and rows' interactive parts; `/` is not captured.
* Responsive: below 768 px the window is full width and the Notes column folds under the Type cell (same card pattern as the connection roster).

### 5.4 The "Frozen" history mode

PID data is live only. In a frozen window the icon still works (the data is what the device reports now), and the window says so in a strip: "The page is frozen at 07 Nov 08:00 to 09:00 UTC. This list is what the device reports now, not what it carried then." Recommendation: **store nothing** in v1 (no snapshots): a stored PID history needs a retention and change-detection design of its own (what changed, when), which is a separate feature. Cheap and useful later: keep the last good read per entity in memory only (already the stale cache), and, in a second phase, record "PID set changed" as a monitor event when a viewer sees two different reads (not a poll). Alarms that name a PID in the frozen window are already in the alarm history with their `pids`.

## 6. Bit rate in the window (mockup c)

Same table, extra columns Current, Avg, Min, Max (right-aligned mono, Mbit/s with three decimals) and a 120 px bar (filled = current, shaded = min to max, tick = average, scaled to the largest peak in the list; `aria-hidden`, the numbers carry the meaning). A caption says "Mbps since the device's last bit rate reset", the footer says the monitor never resets them. The TS total and stuffing (`total` and `stuffing` of the bit rate answer) are one line under the table. The PCR and the video that share a PID are one row: the answer keeps the device's two rows, the page merges them by PID.

**Owner decision: the bit rate is shown by default.** The window asks for the structure (`GET .../pids`) and, in parallel, for the bit rates (`GET .../pids/bitrates`): it draws the structure when the first arrives and fills the bit rate columns when the second does (the columns show a skeleton until then, and a short note if the second fails while the first succeeded). A Refresh button next to the bit rate caption calls only `.../pids/bitrates?fresh=1`; the window may also refresh it every 10 s while it is open and the tab visible (the GUI minimum), stopping on close. Cost: one extra device call (`Bitrates?includePids=true`; `includeServices&includeServicePids` for an MPTS is not needed: `includePids` already lists all PIDs of the TS) per refresh, cached 5 s and shared by every viewer.

## 7. Normalisation (vDCM vs MEG, stream types)

* One adapter DTO per device shape (`InputTsPids`, `InputServicePids`, `OutputTsPids`, `OutputServicePids`) decoded tolerantly (unknown fields ignored, numbers or strings accepted for PIDs because the document's own examples show strings in places), one normaliser to the response of 4.3. A MEG device returns the same shapes by the repo's assumption; any field a MEG device omits becomes `unknown`, never invented (`docs/REDUNDANCY_DESIGN.md:55`).
* Stream type text: the numeric `streamType` is authoritative; `streamTypeDescr` (the device's enum) selects the label and the role; the table below is the fallback when the device sends a number with no or an unknown description, and it always shows the hex. The GUI writes `0x81 -- DolbyDigital audio`, `0x02 -- MPEG-2 video`: the window writes the same two facts in one cell (`0x81 DolbyDigital audio`).

| Type | Text | Role |
|---|---|---|
| 0x01, 0x02 | MPEG-1 video, MPEG-2 video | video |
| 0x03, 0x04 | MPEG-1 audio, MPEG-2 (Layer 2) audio | audio |
| 0x05, 0x0B-0x0D | private sections, DSM-CC | data |
| 0x06 | private PES (device text decides: DVB subtitles, EBU teletext, AAC LATM, AC-3 by descriptor, else "private data") | by device text |
| 0x0F, 0x11 | AAC (ADTS), AAC (LATM) | audio |
| 0x10, 0x1B, 0x24, 0x33 | MPEG-4 part 2, H.264, HEVC, VVC | video |
| 0x15 | metadata in PES | data |
| 0x81, 0x87 | Dolby Digital (AC-3), Dolby Digital Plus | audio |
| 0x86 | SCTE-35 | data |
| other, 0x80-0xFF | "user private" or the device's text | data |

  The `0x06` and `0x81` cases are why the device text wins: only the device saw the descriptors, and `0x81` is "ATSC Dolby Digital" in an ATSC standard TS (`ATSC_DolbyDigitalAudio` versus `DVB_DolbyDigitalAudio` in the enum).
* Language: `langCode` upper case `ENG`; lower-cased in the response; `audioType` kept (0 undefined, 1 clean effects, 2 hearing impaired, 3 visual impaired commentary, per ISO 13818-1; the doc's example "4" is not a valid value, treat unknown as undefined).
* Scrambled and CA: input `scrambled` boolean, output `pidProperty` bits; ECM per stream and per programme with the CA system id (decimal and hex); EMM at TS level. The window shows the lock glyph plus the word; it never shows or stores keys (there are none in the response).

## 8. Risks and owner decisions

| # | Topic | Risk or question | Recommendation |
|---|---|---|---|
| 1 | Large MPTS | hundreds of PIDs, 20-100 KB, wide table | programmes collapsed except the one of the opened service (`ofThisService`), filter, "problems only", the table virtualised past about 300 rows (`@tanstack/react-virtual` is already a dependency) |
| 2 | `full` query | `Sources/{id}/Pids` and `OutputTSs/{id}/Pids` have `full` default false ("only key data for embedded resources"); the `services[]` of the TS may then be references only (`Values may also be: {"id": ...}`) | verify with a read (section 9); call with `full=true` if the plain call returns bare ids; the adapter must handle both |
| 3 | Output PIDs are partly configuration | `custom_service_pids`, `emm_pids`, `unref_pids` carry routing, `pid` null when unused; the same URL has a `PUT` | show them in a separate "Passed through" section, never offer editing, never send `PUT` |
| 4 | `pidProperty` polarity | bit 0 "PID present in input TS or not" does not say which value means present | verify on a stream with a missing PID before labelling "missing at input" |
| 5 | Bit rate statistics are shared and "since reset" | a GUI reset silently restarts min, max, average; the reset time is not exposed | label "since the device's last reset"; never call `Reset` |
| 6 | MEG | same API by the repo's assumption, no capture, different version numbers | no version gating; treat 404/410/405 as not supported; add a MEG capture to `reference/captures` before declaring support |
| 7 | Guest account | `/Pids` may answer 403 to `rest_guest` | implemented: `502 not_permitted` with a message that a REST user account with read access is needed; the registry already stores one read credential per device (and a separate privileged one for the three documented writes only, never used to read), so the remedy is to store a Rest user account as the device's read credential; no new account concept and no account management |
| 8 | Alarm join | an alarm's entity binding may be the TS, the service or the device; PID alarms of an input may be bound to the input service | join over the entity and its contained services; show unmatched alarms in the banner |
| 9 | Kill switch and limits | thumbnails have `thumbnails.enabled`, `maxPerDevice` | decided: the setting `pids` (`enabled`, default on) and the shared per-device gate |
| 10 | Product label | window title says "input"/"output", never "vDCM"/"MEG" (`docs/UI_DESIGN.md:437`: those words appear only as the product type) | keep it |
| 11 | Icon on both inputs and outputs of a path | tiles are dense (176 x 46 px) | icon only on the lanes tile and in the panel/table in v1; no icon on classic Flow rows |
| 12 | Bit rate on by default? | extra device call, wide table | decided by the owner: on by default, filled in after the structure by a second route, with a refresh button for the bit rate only |

Decisions of the owner, 2026-11-12 (section 0): (a) accepted, (b) bit rate on by default with a refresh for it alone, and "since the device's last reset" without a date, (c) v1 icon places are a web matter, thumbnails and the alarm drawer later, (d) a kill switch, (e) a REST user read account when a guest is refused, no account management. The questions as asked: (a) accept on-demand with nothing stored and the live-only frozen behaviour; (b) bit rate toggle off by default, and whether to say "since reset" without a date; (c) icon placement for v1 (lanes tile, Selected panel, Members column) and whether Thumbnails and the alarm drawer follow in the same release; (d) a kill switch setting or not; (e) require a "Rest user" read account for this feature if a guest is refused.

## 9. What could not be verified without touching a device

Please run these read-only `GET`s (with the existing read token; nothing writes) on one vDCM and, if possible, on a MEG device, and save the responses to `reference/captures/<ip>/` (`tools/capture-vdcm.sh` can be extended with the same paths). The lab input of the owner's example is source `00010000-0000-0009-0000-000000000001` on `192.0.2.101` (233.31.1.11:50000, ON ID 1, TS ID 1, `reference/captures/192.0.2.101/api_v2_Sources_00010000-0000-0009-0000-000000000001_full_true.json`).

1. `/api/v2/Sources/{id}/Pids` and `/api/v2/Sources/{id}/Pids?full=true`: are `services[]` complete without `full`?
2. `/api/v2/InputServices/{id}/Pids` of one service of it.
3. `/api/v2/OutputTSs/{id}/Pids` for an output TS made of several services, with a descrambled or remapped PID, and a stream whose PID is missing at the input (confirms `pidProperty` polarity); also for an SRT output and an HTTP output, to see which output types answer.
4. `/api/v2/OutputServices/{id}/Pids`.
5. `/api/v2/Sources/{id}/Bitrates?includePids=true&includeServices=true&includeServicePids=true`, and `/api/v2/OutputTSs/{id}/Bitrates?includePids=true&includeServices=true&includeServicePids=true` (both now sent; the lab output TS answered with system PIDs only under `includePids` alone, see section 3): are the four values numbers, is the PID list the same set as `/Pids`, how large is the answer for an MPTS, how long does the call take.
6. The same calls with a `rest_guest` account (403?), on an input that has no signal (empty list, 409 or 410?), on an SRT input, an ASI input, and on a loop-through output (expected 404).
7. Wall-clock time of 1, 5 and 20 consecutive `Pids` calls on a loaded device, to confirm the cost class.
8. On the MEG device: `/api/RestConfig` and `/api/v2/AppSettings/Node/Configuration` (`packageVersion`, `nodeType`), then the calls above.

## 10. Implementation plan (ordered, with tests and effort)

| # | Part | Work | Tests | Effort |
|---|---|---|---|---|
| 0 | Verification | the reads of section 9, add the captures; fix the DTOs to what the device really sends | captures replayed by the adapter tests like `inventory_real_test.go` | S (owner) |
| 1 | Adapter (done) | typed `GET` methods `PIDs` and `PIDBitrates` and their DTOs in `internal/adapter/vdcm/pids.go`; the 409 is read from `StatusError.Status` (no change to `classifyStatus`) | decode tests on the owner's example, an MPTS, the output shape, odd payloads and the bit rate shapes; `TestPIDPathsAreReadOnly` (only `GET`, no `Reset`, no `PUT`, the write allow-list does not name them); tolerance (strings, hex, unknown enum); the captures of section 9 still to be replayed once they exist | S |
| 2 | Normaliser (done, `internal/pids/normalise.go`) | stream type table, roles, `pidProperty` bits, scrambled state, language (the merge by PID is the page's); vDCM and MEG fixtures | table-driven unit tests, golden JSON of the owner's example and of an MPTS with 300 PIDs, fuzz on odd PIDs | M |
| 3 | Service and HTTP (done) | entity resolution, gate and coalescing (extracted from `internal/thumb` into `internal/devgate`), cache TTLs, stale on error, error mapping of 4.4, alarm join, `viewer` role, the two routes of 4.2, the setting `pids`, API_SPEC §3.7a | handler tests for every row of 4.4 against a fake device, cache and coalescing tests (N viewers, one device call), the `fresh=1` bound, role test (anonymous 401), integration test with the sim | M |
| 4 | UI shell | `Drawer` `width` prop; `api/pids.ts` query options (staleTime 30 s); `PidDrawer`, `PidTable`, states | component tests (loading, error, empty, stale, frozen strip, MPTS fold, filter, flagged row), jsx-a11y lint, focus return to the icon, axe-style checks used elsewhere | M |
| 5 | UI icon | `PidButton` in `NodeShell` aside (lanes tile), `Selected` panel, `MembersPanel` column; kind gating; disabled state memory | tests: shown only for the listed kinds, absent for blocks and loop-through, stopPropagation does not select the tile, keyboard Tab/Enter, disabled reason | S |
| 6 | Bit rate | `GET .../pids/bitrates` in parallel with the structure, columns and bar, refresh button, 10 s refresh while open and visible, merge by PID | unit tests for the merge and the bar scale, refresh stops on close (fake timers) | S |
| 7 | Later | Thumbnails positions, alarm drawer link, PID-set change event | | S each |

Order: 0, then 1 and 2 in parallel, 3, 4, 5, 6. Rough total: M-L, about 6 to 9 working days of one developer plus the owner's reads; parts 1, 5, 6 are small, 2, 3, 4 medium.

## 11. Evidence index

* PID endpoints and models: `reference/vdcm_api_doc.html` lines 99152, 99652, 100106 (inputs), 158092, 158364 (output services), 166467, 167079, 167488 (output TS, `PUT`).
* Bit rate endpoints and models: same file, lines 65097, 65318, 65539, 66008, 66358 (Reset).
* Real per-PID bit rates: `reference/captures/203.0.113.103/api_v3_ABRServices_aecda312-be0a-4716-85f7-cd4e8a3d1785_Bitrates_includeProfiles_true.json`.
* Real TS and service bit rates (four values): `reference/captures/*/api_v2_Sources_*_Bitrates_includeServices_true.json`, `api_v2_Xgress_InputBitrates_includeTs_true.json`.
* Scrape: `reference/captures/*/metrics-9123.prom`; `internal/metrics/metrics.yaml:55-91` (bit rate per TS and service only), `:56` (CC errors per `pid`).
* GUI tree, EMM and unreferenced nodes, icons: `reference/dcm_user_guide.txt:4180-4210`; "since reset": `:39114-39119`; refresh rates `:39098-39104`.
* Read-only client and allow-list: `internal/adapter/vdcm/client.go:294-300`, README "The read side never writes"; error classes `errors.go:40-66`; capability gate `device.go:643-648`.
* Thumbnails as the on-demand template: `internal/thumb/{service,gate,cache,http}.go`, `docs/API_SPEC.md:628-635`, `docs/DEVICE_LOAD.md:36,72`.
* Alarm PIDs: `internal/alarmtimeline/pid.go`, `docs/API_SPEC.md:174,724`, `internal/alarm/catalogue_table.go`.
* UI: `web/src/features/path/ExplainDrawer.tsx`, `web/src/components/ui/Drawer.tsx`, `web/src/features/path/redundancy/{parts,lanes}.tsx`, `web/src/features/path/PathPanel.tsx`, `web/src/features/services/ServiceDetailPage.tsx`, `web/src/features/vdcms/search.ts`.
