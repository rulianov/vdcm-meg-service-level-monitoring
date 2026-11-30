# internal/adapter/vdcm

The only code that knows vDCM's REST paths, payload shapes and quirks
(`docs/API_SPEC.md` part B). This README covers the device-context calls (M1-02)
and the inventory mapping with correlation keys (M1-03). The HTTP session is
`client.go`, errors are `errors.go`, alarms are `alarms.go`.

The read side never writes to a device: every request of `Client` is a `GET`
(plus the login `POST`), enforced by the client allow-list and checked by
`TestSynthRequestsStayOnTheAllowList`. The only writes the monitor knows are in
`writer.go` (see "Write path" below), in a separate type that is built from the
privileged credential.

## Public API

```go
// device context (device.go, redundancy.go)
func (c *Client) DeviceInfo(ctx) (DeviceInfo, error)
func (c *Client) NodeStatus(ctx) (NodeStatus, error)
func (c *Client) AppStatus(ctx) (AppStatus, error)
func (c *Client) SlowFacts(ctx) (SlowFacts, error)
func (c *Client) Capabilities(ctx) (Capabilities, error)   // cached by the caller
func (c *Client) Redundancy(ctx) (RedundancyState, error)

// topology (inventory.go)
func (c *Client) Inventory(ctx, opts ...InventoryOptions) (Inventory, error)

// alarm settings (alarmsettings.go)
func (c *Client) AlarmSettings(ctx) (AlarmSettings, error)

// thumbnails (thumbnail.go), read-only GETs; every request carries runtime=true
func (c *Client) Thumbnail(ctx, ThumbnailRef) (Image, error)
func (c *Client) ThumbnailSettings(ctx) (ThumbnailSettings, error)   // switch + IP stream mode

// PID list and per-PID bit rates (pids.go), read-only GETs, on demand
func (c *Client) PIDs(ctx, PIDRef) (PIDStructure, error)            // .../{id}/Pids
func (c *Client) PIDBitrates(ctx, PIDRef) (PIDBitrates, error)      // .../{id}/Bitrates?includePids=true

// write path (writer.go), privileged credential only
func NewWriter(cfg Config) (*Writer, error)
func (w *Writer) PatchAlarmSettings(ctx, scope AlarmScope, changes []AlarmSettingChange) (ChangeResult, error)
func (w *Writer) SetThumbnailEnabled(ctx, enabled bool) (ChangeResult, error)
func (w *Writer) SelectInputTS(ctx, InputSelectRequest) (InputSelect, error)      // actions.go
func (w *Writer) SwitchServiceLeg(ctx, LegSwitchRequest) (LegSwitch, error)     // actions.go
```

`Inventory` takes at most one `InventoryOptions`; the zero value is usable.
Errors that mean the device cannot be read at all (`ErrUnreachable`, `ErrTLS`,
`ErrAuth`, `ErrBusy`, a cancelled context) are returned. Everything that
concerns one endpoint (`ErrEndpointFailed`, `ErrForbidden`, `ErrNotSupported`,
`ErrDecode`) is softened: the call becomes a `Warning` and a `Failures` entry
and its entity kinds are reported (next section).

### PID list and per-PID bit rates

`pids.go` (docs/DESIGN_PID_LIST.md, API_SPEC §3.7a). `PIDs` reads
`GET /api/v2/Sources/{id}/Pids`, `/InputServices/{id}/Pids`, `/OutputTSs/{id}/Pids`
or `/OutputServices/{id}/Pids` for an entity of kind `source`, `input_service`,
`output_ts` or `output_service`; any other kind, or an id that could not be a
device resource id, is `ErrNotSupported` without a request. `PIDBitrates` reads
the `Bitrates?includePids=true` of the same four families; the query string is
exactly that and nothing else, except for an input TS (`source`) and an output TS
(`output_ts`), which ask for
`includePids=true&includeServices=true&includeServicePids=true` (the three flags
the API document names for `Sources` and `OutputTSs`) and are read in both
places those answers may put PID rates. The service families (`InputServices`,
`OutputServices`) have only `includePids` in the document and keep it. Lab
finding: the top-level `pidBitrates` of an output TS holds only the system PIDs
(PAT, CAT, SDT, ...); the PMT, ES and PCR rates are in
`serviceBitrates[].pidBitrates`. Both are single `GET`s without retries (the
caller decides when to try again); a `409` is a `*StatusError` with `Status` 409
(kind `ErrDecode`), a `403` is `ErrForbidden`, `404`/`410`/`405` are
`ErrNotSupported`. The `PUT` of `OutputTSs/{id}/Pids`, the `.../Pids/Bulk` calls
and every `Bitrates/Reset` are not reachable: the client allow-list refuses any
method but `GET` and the write allow-list does not name them
(`TestPIDPathsAreReadOnly`).

Fields read from `/Pids`, all decoded tolerantly (numbers or strings, `0x` hex
strings, unknown fields ignored, a wrong JSON type reads as absent): `services`
(entries that are bare references, `{"id": ...}`, make the call repeat once with
`?full=true` for a source or output TS), `services[].serviceUUID`, `inputSID`,
`outputSID`, `serviceName`, `pmt`, `pcr`, `pmtPid`, `pcrPid` (a number or
`{pid, pidProperty}`), `ecm`, `es`, `es[].pid`, `sourcePid`, `componentTag`
(0xFF reads as none), `streamType`, `streamTypeDescr`, `scrambled`,
`pidProperty`, `language`, `langCode`, `audioType`, `caSystem_id`, `emm_pids`,
`unref_pids`, `custom_service_pids`, `preferredOutputPid`, `source`, `sourceId`,
`sourceUrl` (shown without user information and with query values masked), the
whole answer may also be a bare list of services or, for an input service, the
service object itself. A stream with no PID in 0..8191 is dropped and counted
(`PIDStructure.Dropped`).

Fields read from `Bitrates?includePids=true`: `totalBitrates`,
`payloadBitrates`, `stuffingBitrates`, `bitrates` (of a service), `pidBitrates`,
`pid`, `name`, `esType`, and `serviceBitrates[].pidBitrates` (same row shape).
Top-level rows come first; a nested row with the same PID, name and esType (an
empty esType matches) is not repeated. `bitrates` is `[current, average, minimum, maximum]` in
Mbit/s since the device's last reset; the elements may be numbers, numeric
strings, or (as the API document's examples show) a string that holds a whole
array, and a figure that is missing stays nil. A PID that appears twice (PCR and
the video stream) keeps both rows in the device's order.

### Alarm settings and the write path

`AlarmSettings` reads `AlarmSettings/Node`, `/Xgress` and `/vMFP` and the
thumbnail configuration. Like the inventory it is partial-tolerant: a family
that answers 403, 404, 410, 5xx or something unreadable is listed in
`Missing` and `Failures` (never shown as an empty list) and the other families
are still returned; unreachable, TLS, authentication and busy errors are
returned. `AlarmSettings.Family(scope)` says whether a family was read. The
same alarm ID can exist in several families (Link Loss is in all three), so an
alarm is addressed by scope and ID. `XgressOptions.GenerateAlarms` is
`alarmSettings.generateAlarms` of the Xgress payload (`GroomedOnly` on the lab
devices); `NodeOptions.SendNorthbound` is `alarmSettings.sendNorthbound` of the
Node payload; `Thumbnail` is the thumbnail configuration (`enable`).

`Writer` is the monitor's only write path (`docs/API_SPEC.md` §7.3). Its
allow-list (`writePermitted`, `WritePathPatterns`) is `PATCH` on
`/api/v2/AlarmSettings/{Node|Xgress|vMFP}`,
`/api/v2/AppSettings/Node/Configuration/Thumbnail` and `/api/RestConfig`,
without a query string;
any other method or path is refused with `ErrMethodNotAllowed` before a request
is built. `Client` itself has no mutating method and its own allow-list is
unchanged. Both calls are read-modify-verify: read the current value, send only
the entries that differ (`{"alarms":[{"alarmID":34,"enableNorthbound":true}]}`,
or `{"thumbnail":{"enable":true}}`), read again and compare; a difference is
`ErrVerifyFailed` returned together with the result, so the caller can record
what the device holds. A write is never retried after a transport or status
error (only once after a 401, which changes nothing). `NewWriter` returns
`ErrNoPrivilegedCredential` for an empty credential. The PATCH body shapes
follow `docs/API_SPEC.md` §7.3 and are exercised against fakes only; they are
not verified on a real device.

`EnableRestMetrics` (`restconfig.go`) is the third: it sets
`RestConfig.ApiMetricsMode` from `Disabled` to `DataPreloadAndParse` (or
`SingleRequest` / `DataPreload`) with `{"ApiMetricsMode":"<mode>"}` and nothing
else. The API documentation says of that member "Can be changed with
PUT/PATCH" (since V22_02_00, kept after a cold reboot) and of the resource "PUT
behaves like PATCH. Only given values will be updated", so the other members
(`ComponentHandling`, whose switch blocks the API temporarily, `IGMP_Mode`,
`GetCallsLogging`) are never sent. A device that exposes metrics in any mode is
not written to; a `RestConfig` without the member is refused with
`ErrNotSupported`; `Disabled` is never written. The device answers `202
Accepted`, so the read-back is repeated (`VerifyAttempts`, `VerifyDelay`).
`Client.RestConfig` is the matching read.

#### Redundancy actions (`actions.go`)

The `Writer` also sends the three manual switch-overs of the vDCM API 26.1.1,
and nothing else beyond the three PATCH resources above (`ActionWritePatterns`):

| Call | Request | Source in `reference/vdcm_api_doc.html` |
|---|---|---|
| `SelectInputTS` | `PATCH /api/v2/Sources/Backup` `{"sourcesBackupSettings":[{"sourceId":"<main>","tsBackup":{"activeBackupTS":N}}]}` | `SourcesBackup` (0 = main TS, 1..7 = backup TS index) |
| `SwitchServiceLeg`, output service | `PUT /api/v2/OutputServices/{uuid}/Activate` `{"activeAlternateId":A,"activeBackupIndex":0}` or `{"activeAlternateId":A,"activeBackupId":"<uuid>"}` | `ActivateAlternateOutputServices` |
| `SwitchServiceLeg`, processing service | `PUT /api/v2/ProcessingServices/BulkActivate` `{"serviceAlternates":[{"processingServiceId":"<uuid>", ...}]}` | `ActivateProcessingServicesBulk` |

`writePermitted` matches the output-service path with a UUID in it and nothing
else (no query, no further segments). Both calls read first and look the
target up in what the device reports now (never in a copy of the caller), send
nothing when the target is active already, and read the device again after the
write. The device answers `202 Accepted`, so the read-back is repeated
(`Writer.VerifyAttempts`, `VerifyDelay`; 6 times, 1 s); a state that does not
appear is `ErrVerifyFailed` returned with the result (`Sent: true`), which the
caller reports as unverified. `DryRun` stops before the write. `ErrLegNotFound`
and `ErrLegAmbiguous` refuse a target the device does not list, or lists more
than once, before anything is sent. Not covered: switching a whole device of a
main/backup pair (`AppSettings/Node/Configuration/Backup`,
`backup.currentActivation`): the documentation names the field and nothing
about its effect on the pair. The bodies follow the documentation and are
exercised against fakes only (`actions_test.go`); they have never been sent to
a real device.

### Partial snapshots

Each list is fetched on its own (at most 4 in flight). Inventory carries:

* `Warnings []string` - human-readable notes.
* `Failures []EndpointFailure` - the failed calls with their typed error.
* `FailedKinds []Kind` - kinds that may be incomplete. **The caller must not
  soft-delete entities of these kinds after this snapshot.**
* `FailedFamilies []string` - processing families (`Attrs["family"]`: `abr`,
  `abr_encode`, `linear_transcode`, `linear_encode`, `decode`) whose list could
  not be read. `processing_service` is shared by five lists. When the only
  failures are `403/404/410` (the account or the release does not offer the
  list; for example `DecodeServices` for a guest, which is every lab device but
  the decoder) the kind is *not* in `FailedKinds`, because a permanently
  forbidden list would otherwise block soft-delete of every processing service.
  The caller then must skip the families listed here. A `500` or an unreadable
  payload puts `processing_service` in `FailedKinds`.
* An element of a list that is not a JSON object is skipped, counted in a
  warning, and puts its kind in `FailedKinds`.
* Entities rebuilt from a secondary source (an embedded copy in another payload,
  `BulkAlternates`, a routing) carry `Attrs["detailUnavailable"]=true` and a
  `detailUnavailableReason`. For processing services that is the case seen on
  192.0.2.101: `LinearTranscodeServices` answers `500`, and the three
  processing services are rebuilt from `ProcessingServices/BulkAlternates`
  (id, user name, type, input) plus the routings' `processedService.sourceId`.
  Their `sw_ref` is unknown, so alarm binding by `sw_ref` does not reach them.
* An edge never refers to an entity that is neither in the snapshot nor of a
  failed kind; other dangling relations are dropped with a warning.

`Warnings` also carry a note when `DeviceInfo` could not be read: the inventory
is still built, but unicast and listener keys that need interface addresses are
missing. Pass `InventoryOptions.Device` to reuse a `DeviceInfo` the caller
already has (and to save six calls per snapshot).

## Redundancy groups

`Inventory.Groups` (with `GroupsComplete`) and `RedundancyState.Groups` (with `GroupsComplete`) carry the redundancy
groups of one device (`docs/REDUNDANCY_REBUILD.md` A.1, `docs/REDUNDANCY_DELTAS.md` 2.3). The adapter only reads: no call
changes how a backup is configured. A group is `Group{Owner, Level, Selection, Policy, Legs}` and has at least two legs;
a leg is `GroupLeg{Entity, RawID, Sub, Role, Index, Parent, AlternateID, Name, Active, State}`.

| Level | Owner | Legs | From |
|---|---|---|---|
| `input_ts` | main source | leg 0 the main (`Active` = `activeBackupTS == 0`), then the backups with `Index` = the device's 1-based backup index and `Parent` 0 | `Sources/Backup?includeBackupTSs=true`; policy = `tsBackupMode`, `backupActivationMode`, `delayMainToBackup`, `delayBackupToMain` |
| `svc_alternate` | processing service | per `alternateSources[]` entry: the leg (main for the configured input, else alternate, `virtual` when `sourceServiceId` is empty or all zero), then its `backupServices[]` (`Parent` = the entry), then its `mergedServices[]` (root, `Parent` -1) each with its backups | `ProcessingServices/BulkAlternates`; policy = `processing.serviceBackup` (mode and delays), no activation |
| `out_alternate` | output service | the same shape; the main is the entry that is the routed upstream, else the first entry that has an input | `OutputServices/BulkAlternates`; policy = the output service's own `serviceBackup` (`serviceBackupMode`, `delayMainToBackup`, `delayBackupToMain`) from `GET /api/v2/OutputServices` (a separate setting from `processing.serviceBackup`; no activation), only for a group that has a backup service; `Policy{}` for alternates alone and when the device did not say |
| `input_merge` | source | `main` (`Sub ""`) and `backup` (`Sub backup_socket`), selection `merge` | `hitlessMerge == Enabled` (SRT, RIST); XGRESS `hitlessMerge.mode` other than `Disabled` |
| `out_merge` | output TS (not loop-through) | the same two legs | `dualStreaming == Enabled` (SRT, RIST) |
| `input_url` | ABR2TS source (not RTMP) | One leg per distinct URL that is set, in the order `url:main`, `url:backup`, `url:secondary_main`, `url:secondary_backup` (first = main, the others `Parent` 0), `Name` = the URL masked (`displayURL`), `Active` nil; no group below two URLs. Passive: never evaluated | `backupUrl`, `secondaryMainUrl`, `secondaryBackupUrl` |

* Order: groups by `(Level, Owner.String())`; legs main first, then each entry followed by its backups and merged legs.
* `Entity` is resolved like the edges (a descrambled service maps to its input service). A leg the inventory does not
  know keeps a zero `Entity` and its `RawID`. A virtual leg has a zero `Entity`, `RawID` = the zero UUID and
  `AlternateID` set. A merge or URL leg points at its owner (`Sub` tells the socket or URL).
* Unknown or missing fields give a zero value: `Policy.Mode == ""` means the device did not say; nil delays and a nil
  `Active` mean unknown. An empty virtual entry is not an `unresolved` source any more.
* `GroupsComplete` is true only when `Sources`, `Sources/Backup`, both `BulkAlternates`, `OutputServiceRoutings` and
  `InputServices` were read in full, and `OutputServices`, `OutputTSs`, `DescramblingRoutings` and the processing lists were read or
  are not offered by the release (`403`, `404`, `410`). The store must not delete a group otherwise.
* `OutputServices` (the full list; `GET /api/v2/OutputServices`, `serviceBackup` since V14_00_03) is read once per snapshot, and only when an
  output service of `OutputServices/BulkAlternates` has a backup, alternate or merged service; a device without any is not asked. A read that
  failed with a fault (`500`, undecodable item) makes `GroupsComplete` false, so the stored policy is never replaced by "unknown"; a list the
  release or account does not offer leaves the mode unknown. A `serviceBackup` embedded in a routing item (the v2 routing list is documented
  with it; the v3 lists of the lab devices carry none) is used when the list has nothing for the service. The mode is also set as the
  `serviceBackupMode` attribute of the output service, for `redgroup.FromEdges`.
* `Client.Redundancy` fills `RedundancyState.Groups` from its own three calls (`Sources/Backup`, both `BulkAlternates`)
  and never calls the inventory builder. It produces only `input_ts`, `svc_alternate` and `out_alternate`, with `Entity`
  zero and `RawID` set; the main of an alternate group is entry 0 there (the configured input is not known). Its
  `GroupsComplete` means all three calls were read.
* A source that is the backup of a main (`Attrs["backupOf"]`) no longer carries `tsBackupMode` and `activeBackupTS`: that
  was its own unused default and contradicted the main's mode. The content hash of such sources changed once.
* `redgroup.FromEdges` derives the same groups (without policy delays, virtual legs, merged legs of a processing
  service (no `merge` edge exists there), `input_url`, and the exact order of sibling backups) from stored entities
  and edges. An entity that is a backup in two entries of one owner collapses to one `backup` edge, so it is one leg there.

## Entity model

`Entity{Kind, NativeID, SwRef, Name, Protocol, Keys, Attrs, Raw}`. `Raw` is the
payload item the entity was built from (for an output service, the routing
item; for a profile, the profile; for a loop-through TS, `outputLTTS`).
`Attrs` values are `string`, `int`, `bool` or `[]string`; empty values are left
out. Entities are ordered by kind, then in list order; edges by kind, from, to.

| Kind | NativeID | Name | Protocol | Notable Attrs |
|---|---|---|---|---|
| `source` | `id` | device name where there is one (TS file name, Zixi stream name, SDI user name), otherwise a generated label (`nameSource=generated`) | `UDP`, `SRT`, `RIST`, `ZIXI`, `TSFILE`, `ASI`, `SDI`, ABR2TS: `HLS`, `DASH`, `HTTP`, `RTMP`; unknown types keep their own name upper-cased | `inputType`, `interface`, `vlanId`, `targetIp`, `targetUdp`, `metricTS`, `sender`, `channelId`, `tags`, `TSID`, `ONID`, `mode`, `streamId`, `sourceIp`, `sourceUdp`, `receptionPort`, `receiveState`, `tsBackupMode`, `activeBackupTS`, `backupCount`, `backupOf`, `hitlessMerge`, `netEndpoint`, `netAddress` |
| `input_service` | `id` | service user name, or the announced name when the user name is vDCM's default `Program <n>` | protocol of the parent source (`inputType` is `XGRESS` even for SRT and file sources) | `serviceId`, `serviceUserName`, `serviceSystemName`, `syncId`, `sourceId`, parent `metricTS`, `interface`, `sender` |
| `processing_service` | processing `id` (== flow id == `videoSettings.serviceId` for linear) | `serviceSettings.userName` (the metrics `usertag`), else the flow name | - | `family`, `processingType`, `flowName`, `userName`, `usertag`, `channelId`, `serviceBackupMode`, `profileCount`, `blocks`, `detailUnavailable` |
| `profile` | profile `serviceId` | `profileId` | - | `ownerId`, `codec`, `hResolution`, `vResolution`, `frameRate`, `esRateKbps`, `ladder` (`1920x1080p29.97 @ 6000 kbps`), `rateMode`, `audioProfiles`, `metricProfileIds` |
| `output_service` | `id` | `name` | protocol of its output TS | `sid`, `outputTsId`, `outputType`, `metricTS`, `interface`, `channelId`, `upstreamKind` (`input`, `processed`, `descrambled`, `virtual`), `origin` (`passthrough`, `processed`, `descrambled`, `decoded`, `unknown`: the stable form of `upstreamKind`), `upstreamId`, `upstreamEntityKind`, `blocks` |
| `output_ts` | `id` | `name`, else generated | `UDP`, `SRT`, `RIST`, `ZIXI`, `RTMP`, `HTTP`, `ASI`, `DEPI` | `outputType`, `interface`, `vlanId`, `targetIp`, `targetUdp`, `metricTS`, `sender`, `channelId`, `TSID`, `ONID`, `serviceCount`, `spts`, `mode`, `receptionPort`, `destination`, `connectedClients`, `streamName`, `destinationUrl`, `serverUrls`, `netEndpoint`, `netAddress` |
| `output_ltts` | `outputLTTS.id` | generated | as `output_ts` | as `output_ts`, `sourceId` |
| `packager` | `id` | `name` | - | `groupId` (== metrics `group_id`), `inputStreamCount`, `formatCount`, `haMode`, `synchronizationId` |
| `packager_format` | format `id` | `<packager> <protocol>` | `HLS` (`HLS`, `HLS_MP4`), `DASH` (`DASH_ISO`), `CMAF`, `HSS`, `CIF` | `packagerId`, `formatType`, `publish` (raw), `publishState` (lower-cased: `enabled`, `auto`, `auto_paused`, ...), `presentations`, `publishingUrls`, `storageUrls` |
| `decode_output` | decode output `id` | `userName`, else `interface` | `SDI`, `ST2110` (`SDI_2110`), `ST2022-6`, `HDMI` | `processingId`, `interface`, `outputType`, `streaming`, `channelId`, `nmosUUID` |

URLs kept as attributes have their credentials removed.

### Names the join rules use

* `usertag` of processing metrics = processing `userName` (`Attrs["usertag"]`).
* `profile_id` of packager metrics = `Attrs["metricProfileIds"]` of a profile:
  `<h>x<v>p<exact fps>fps@<kbps>kbps` and the same with the frame rate
  truncated, for example `1280x720p29.97002997002997fps@3000kbps` and
  `1280x720p29fps@3000kbps`. Only progressive rates were observed.
* `group_id` of packager metrics = packager `name` (`Attrs["groupId"]`).

### metricTS (the Prometheus `TS` label)

| Entity | Rule |
|---|---|
| XGRESS source, XGRESS output TS and loop-through TS | `<targetIp>:<targetUdp>` (`0.0.0.0` when the input is unicast) |
| SRT, RIST, ZIXI, ABR2TS, TSFILE, ISDB-T, ATSC, DVB-T sources | `:<targetUdp>` (internal port 25000-65535) |
| SRT, RIST, ZIXI, RTMP output TS | `:<targetUdp>` (internal port 26000-26999) |
| HTTP (TS over HTTP) output TS | `:0` (seen on 203.0.113.103; the only HTTP output and the only `:0` series) |

`TestRealMetricTSMatchesExporterLabels` checks every `metricTS` of the five
captures against the `TS` labels in the captured `:9123` exporter output. The
unicast `0.0.0.0:<port>` form and the output types not listed are unverified.

### netEndpoint (the real network endpoint of SRT, RIST and Zixi)

`metricTS` of an SRT, RIST or Zixi stream is the internal handover port, not a port on the network. The real one is
`Attrs["netEndpoint"]` (`{mode, port, host?, bind?, iface?, localPort?, profile?, backup?}`, scalars only) and the flat
`Attrs["netAddress"]` (`:34004`, `192.0.2.101:34004`, `203.0.113.12:5000`), built by `internal/netendpoint` in
`netendpoint.go` from the keys the correlation keys already read: `srtSettings.mode`, `source.sourceIP`, `.sourceUdp`,
`.receptionPort`, `.interface`, `.sourceIpOverrule` (the same under `target` and `destinationIP`/`destinationUdp` for an
output), `ristSettings` likewise, the dual streaming and hitless merge backup leg, and for Zixi `target.destination` and
`.destinationUdp` or `source.sourceIP` and `.sourceUdp`. Nothing is added to the requests. `security`, `streamId`,
`authentication` and user names are never read for it. A listener that names no interface takes the interface of its
output TS (`listenerFollowsTSInterface`, the assumption of docs/DESIGN_STREAM_ENDPOINTS.md section 9). Tests:
`netendpoint_real_test.go` (the captures, and the device's own `srt_config` / `rist_config` as an oracle),
`netendpoint_synth_test.go` (what no capture has, and the secrets guard).

## Edges

`Edge{From, To, Kind, Active, Attrs}`; `Active` is `*bool` from `activeState`
(`Active` true, `Inactive` false, anything else nil).

| Kind | Direction | From the payload |
|---|---|---|
| `contains` | parent to child | `InputService.source` (source to input service); `profiles[]` (processing service to profile); `OutputService.outputTS` (output TS to output service); `Packager.formats[]` (packager to format) |
| `routes` | upstream to output service | `OutputServiceRoutings`: `inputService` (input service), `descrambledService` (the input service behind it), `processedService.sourceId` (profile, or processing service for linear; a PIP service id resolves to its linear service). Active from `OutputServices/BulkAlternates` for the leg that is routed |
| `processes` | input service to processing service; decode processing service to decode output | the processing item's `inputService` (main leg, `Attrs.role=main`) and `ProcessingServices/BulkAlternates` `alternateSources[]` |
| `alternate` | other input to processing or output service | `alternateSources[]` that are not the main leg |
| `backup` | backup input to the processing or output service | `backupServices[]`; `Attrs.of` names the leg it backs up; merged services' backups carry `merged=true` |
| `merge` | merged service to output service | `mergedServices[]` |
| `ts_backup` | main source to backup source | `Sources/Backup?includeBackupTSs`: `backupTSs[]`; `Active` is `activeBackupTS == index`; `Attrs.index` is 1-based |
| `packages` | **packager to output TS** | `ats[].outputTSId` (all-zero id: `outputTSName` is looked up) |
| `ts_routes` | source to loop-through TS | `OutputTSRoutings` |

A chain reads: source `contains` input service, input service `processes`
processing service, processing service `contains` profile, profile `routes`
output service, output TS `contains` output service. A decode chain ends at a
`decode_output` and has no output service or output TS.

`Attrs["blocks"]` on output services, processing services and decode outputs
holds the functional-block hints of ARCHITECTURE 5.3: `passthrough`,
`protocol_conversion`, `descrambling`, `transcoding`, `encoding`, `abr`,
`decoding`, `packaging`.

## Correlation keys

`Entity.Keys []Key{Type, Value, Direction, Attrs}`; all in `keys.go`, pure
functions with table tests in `keys_test.go`. Direction is `in` for sources and
input services, `out` for output TSs, loop-through TSs, output services, packager
formats and decode outputs, and empty for processing services.

| Type | Value | On | Notes |
|---|---|---|---|
| `channel_id` | trimmed, lower-cased `channelId`; `<id>#<sid>` on a service of a stream with several services | sources, output TS, LTTS, processing, decode output; services of MPTS | empty and placeholder values (default `content_name`, `InventoryOptions.PlaceholderChannelIDs`) give no key. Attr `scope` = `stream` or `service` |
| `sync_id` | trimmed `syncId` | input services | empty gives no key |
| `udp` | `udp:<group>:<port>[%<vlan>]`; a unicast input (`targetIp` 0.0.0.0) gets one key per address of its interface (primary, aliases, VLAN addresses; link-local IPv6 left out) | XGRESS source, output TS, LTTS | attr `sender`: input `sourceIp` when set, else the sorted `sourceIps` joined by `,`; output: `sourceIPAddress`, else the primary address of its interface. Attr `unicast=true` on per-interface keys. A hitless-merge `OtherIP_UDP` backup socket adds a key with `leg=backup` |
| `srt`, `rist` | `<type>:<ip>:<port>`. Listener: one key per address of the interface (`Any` or an empty interface: all data addresses; `sourceIpOverrule` pins one; an output with target interface `Any` is keyed on every data address, like a source, because a caller may dial any of them; an output with no target interface uses the output's own interface). Caller: the address it calls. Rendezvous: both | SRT/RIST sources and outputs | attrs `mode`, `streamId` (caller keys only), `leg=backup` for the hitless-merge or dual-streaming second stream. Host names are keyed as written; `InventoryOptions.Resolve` adds keys for resolved addresses (the adapter never resolves names itself) |
| `zixi` | `zixi:<streamName>` and `zixi:<host>:<port>/<streamName>` | Zixi sources (also each alternate broadcaster) and outputs | |
| `rtmp` | `rtmp:<host>/<app>/<key>` (output: `destinationUrl` + `streamKey`; pull source: its URL) and `rtmp:<streamKey>` | RTMP outputs, RTMP_PULL and RTMP_ACCEPT sources | attr `form=stream_key` on the bare form. The stream key is part of the value, as ARCHITECTURE 7.2 asks, and is therefore a credential: do not log keys |
| `http_ts` | normalised URL | TS_OVER_HTTP sources (`ABR_Url`, `backupUrl`, secondary URLs); outputs (`servers[].url` + `/` + `streamName`, with and without `.stsp`) | |
| `abr_url` | normalised URL, with and without the file extension | HLS/DASH pull sources; packager formats (`publishingURL` + presentation name + `.mpd` or `.m3u8`) | a format without `publishingURL` gets no key |
| `ts_ident` | `<ONID>:<TSID>` | sources, output TS, LTTS | not produced when either is missing or `4294967295` (undetected) |
| `svc_ident` | `sid:<n>` and `name:<lower-cased name>` | input and output services | |

URL normalisation: lower-case scheme and host, no credentials, no default port
(80, 443, 1935), no fragment, no trailing slash, redundant slashes removed.

## Failure and tolerance rules

* Every scalar is read through a tolerant type (`flex.go`): `null`, a number
  where a string is expected (and the reverse), a string where a block is
  expected, an object where a scalar is expected: none of these fails a list.
  Unknown fields are ignored; unknown enum values are kept as strings
  (`Protocol` of an unknown input type is its name upper-cased; an unknown
  `activeState` leaves `Edge.Active` nil).
* `ComponentHandling` `Managed` selects the v2 ABR, ABREncode and
  OutputServiceRoutings endpoints. A `403`/`404` on one generation is retried
  once on the other.
* `Capabilities` come from `RestConfig`, the node configuration and one probe;
  version thresholds are internal: Sources/Backup since V22.00.01,
  OutputServices/BulkAlternates V23.03.00, ProcessingServices/BulkAlternates
  V14.00.00, `Status?includeServices` V24.01.00, `Pids/Bulk` V25.01.00. An
  unparsable version counts as new enough. `Role` is `rest_user` when
  `DecodeServices?ids_only` answers 200 and `rest_guest` on 403.

## Facts the code relies on (proven on the lab captures)

* ABR routing: `processedService.sourceId` is a profile `serviceId`; `sourceUrl`
  is only the collection URL. The owner is found through the ABR list. Profiles
  that no routing names have no output service (two on 203.0.113.103).
* Linear transcode: flow id, `processing.id` and `videoSettings.serviceId` are
  one UUID; `outputs[]` of the list items are empty, so output services come
  from the routings.
* `InputService.inputType` is `XGRESS` for SRT and file sources.
* A decode chain has no output service or output TS.
* A paused output has no bitrate series but has status series.
* `IP_Adress` is the API's spelling (`videoPorts[]`, `mgtPorts[]`).

## Not verified on a real device

No lab device has TS backup, device HA, descrambling, service backup/merge,
RTMP, RIST caller or Zixi sources, VLAN interfaces, unicast inputs, or an ABR
sync group. Those mappings follow `docs/API_SPEC.md` and the API documentation
and are covered by synthetic payloads only: `ts_backup`, `alternate`, `backup`,
`merge` edges and their `Active` states, `HA.Peers`, descrambled routing,
unicast and VLAN keys, `rtmp`, `http_ts` and `abr_url` key forms, v2
(`Managed`) payload shapes, hitless-merge backup keys, and the `:0` / unicast
`metricTS` forms noted above.

## Fields read

Every `json` tag of `dto.go` and `device.go` is listed here;
`TestReadmeListsEveryFieldRead` fails when a tag is read but not listed.
Paths are relative to the item of the list.

### Device context

| Endpoint | Fields |
|---|---|
| `GET /api/RestConfig`, `PATCH /api/RestConfig` | `ComponentHandling`, `ApiMetricsMode` (the PATCH sends `ApiMetricsMode` alone) |
| `GET /api/v2/AppSettings/Node/Configuration` | `appName`, `nodeUUID`, `nodeType`, `versions.packageVersion`, `versions.sourceVersion`, `versions.OSName`, `versions.OSVersion`, `mgtPorts[].interfaceName`, `mgtPorts[].IP_Adress`, `backup.role`, `backup.currentActivation`, `backup.powerUpActivation`, `backup.revertiveMode`, `backup.heartbeat.peerIP`, `backup.heartbeat.heartbeatUDP`, `backup.heartbeatConnections[].peerIP`, `.heartbeatUDP`, `.isMainPeer`, `settingsSync.syncMode`, `.peerIP`, `.syncStatus`, `.statusDetail`, `thumbnail.enable` |
| `GET /api/v2/AppSettings/Xgress/Configuration` | `videoPorts[].interface`, `.interfaceName`, `.IP_Adress`, `.aliases` (deprecated; used only when `/Aliases` fails), `serviceBackupSync` |
| `GET .../Xgress/Configuration/Aliases` | `Aliases[].interface`, `.vlanId`, `.ipAddress` |
| `GET .../Xgress/vlan` | `vlan[].interface`, `.interfaceName`, `.vlanId`, `.ipAddress` |
| `GET .../Xgress/Configuration/IpStreamCreationMode` | `ipStreamCreationMode` |
| `GET /api/v2/Node/Status` | `nodeActiveState`, `nodeOperationalFailure`, `nodeOperationalFailureCurrentStatus`, `activeStateTime` |
| `GET /api/v2/Xgress/Status` | `appOperationalFailure`, `portState[].interface`, `.portNumber`, `.portName`, `.streaming`, `.activeLinkLoss` |
| `GET /api/v2/vMFP/Status` | `appOperationalFailure` |
| `GET /api/v2/Proxies/Status` | `CWG`, `ECMg`, `EMMg`, `EIS`, `PSIG`, each with `id`, `name`, `type`, `port`, `status`, `connections[].ipAddress`, `.port`, `.status` |
| `GET /api/v2/license/status` | `functions[].functionName`, `.functionCount`, `.entitlementTag`, `.entitlementCount`, `.entitlementCountAvailable`, `licenseServerID`, `licenseServerVersion`, `mode`, `state.state`, `state.evalPeriodLeft`, `state.oocTimeLeft`, `hostData.hostId`, `hostData.deployMode`, `licenseType`, `licenseExpireTime` |
| `GET .../Node/TimeSyncStatus` | `type`, `statistics[][].name`, `statistics[][].value` |
| `GET .../Node/Configuration/Thumbnail` | `thumbnail.enable`, `thumbnail.gopSize`, `thumbnail.pictureSize` |
| `GET /api/v2/DecodeServices?ids_only=true` | status only (account role probe) |

### Alarm settings

| Endpoint | Fields |
|---|---|
| `GET /api/v2/AlarmSettings/Node`, `/Xgress`, `/vMFP` | `alarms[].alarmID`, `.alarmName`, `.enable`, `.enableNorthbound`, `.debouncingBegin`, `.debouncingEnd`, `.severity`; `alarmSettings.sendNorthbound` (Node), `alarmSettings.generateAlarms`, `.tsNotUsedAlarm`, `.tsNotUsedDebounceTime`, `.patErrorInterval`, `.pmtErrorInterval`, `.videoAndAudioPidErrorInterval`, `.dataPidErrorInterval` (Xgress) |
| `PATCH` of the same paths | `alarms[].alarmID`, `.enable`, `.enableNorthbound` (only the changed entries and fields) |
| `GET`/`PATCH .../Node/Configuration/Thumbnail` | `thumbnail.enable` (also `gopSize`, `pictureSize` on read) |

### Inventory lists

| Endpoint | Fields |
|---|---|
| `GET /api/v2/Sources` | `id`, `sw_ref`, `inputType`, and the settings block of the type: `xgressSettings`, `abr2tsSettings`, `zixiSettings`, `srtSettings`, `ristSettings`, `tsfileSettings`, `asiSettings`, `sdiSettings`, `st20226Settings`, `st2110Settings`, `ndiSettings`, `isdbtSettings`, `atsc1Settings`, `atsc3Settings`, `dvbtSettings`, `dvbs2Settings` |
| XGRESS | `interface`, `vlanId`, `sourceIp`, `targetIp`, `targetUdp`, `TSID`, `ONID`, `tsStandard`, `sptsRoutingMode`, `sourceIps`, `tags`, `channelId`, `hitlessMerge.mode`, `hitlessMerge.backupSocket.sourceIp`, `.targetIp`, `tsBackup` |
| SRT | `targetUdp`, `mode`, `TSID`, `ONID`, `source.sourceIP`, `.sourceUdp`, `.receptionPort`, `.interface`, `.vlanId`, `.sourceIpOverrule`, `streamId`, `receiveMode`, `receiveState`, `hitlessMerge`, `backupStream.mode`, `.source`, `.streamId`, `tags`, `channelId`, `tsBackup` |
| RIST | `targetUdp`, `mode`, `profile`, `TSID`, `ONID`, `source.sourceIP`, `.sourceUdp`, `.receptionPort`, `.interface`, `receiveMode`, `receiveState`, `hitlessMerge`, `backupStream.mode`, `.source`, `tags`, `channelId`, `tsBackup` |
| ZIXI | `targetUdp`, `streamType`, `source.streamName`, `.sourceIP`, `.sourceUdp`, `.altSourceIPs`, `.interface`, `TSID`, `ONID`, `tags`, `channelId`, `tsBackup` |
| ABR2TS | `protocol`, `ABR_Url`, `backupUrl`, `secondaryMainUrl`, `secondaryBackupUrl`, `streamKey`, `targetUdp`, `TSID`, `ONID`, `receiveMode`, `receiveState`, `interface`, `tags`, `channelId`, `tsBackup` |
| TSFILE | `targetUdp`, `TSID`, `ONID`, `source.fileName`, `source.streaming`, `tags`, `channelId` |
| other source types | `interface`, `userName`, `streamName`, `frequency`, `targetIp`, `targetUdp`, `TSID`, `ONID`, `tags`, `channelId`, `tsBackup` |
| `tsBackup` | `tsBackupMode`, `activeBackupTS`, `backupActivationMode`, `delayMainToBackup`, `delayBackupToMain`, `backupTSs[]` (sources) |
| `GET /api/v2/Sources/Backup?includeBackupTSs=true` | `sourceId`, `tsBackup` |
| `GET /api/v2/Sources/srtSource` | `sourceId`, `srtSettings.mode`, `.streamId`, `.source` (fills SRT identity that a source lacks) |
| `GET /api/v2/InputServices` | `id`, `sw_ref`, `inputType`, `source.id` and its settings, and per type (`xgressSettings`, `abr2tsSettings`, `asiSettings`, `sdiSettings`, `isdbtSettings`, `atsc1Settings`, `dvbtSettings`, `dvbs2Settings`): `serviceId`, `serviceSystemName`, `serviceUserName`, `syncId` |
| `GET /api/v3/OutputServiceRoutings` (v2 when Managed) | `id`, `inputService`, `descrambledService.descrambledServiceId`, `processedService.sourceId`, `processedService.sourceUrl`, `outputService.id`, `.sw_ref`, `.name`, `.externalIdentifier`, `.sid`, `.outputTS` |
| `GET /api/v2/OutputTSs` | `id`, `sw_ref`, `name`, `outputType`, `interface`, `targetIp`, `targetUdp`, `TSID`, `ONID`, `tags`, `channelId`, `sourceIPAddress`, `outputProtocol`, `rateMode`, `rate`, `streaming`, `vlan.vlanId`, and by type: `srtSettings` / `ristSettings` (`mode`, `profile`, `maxClients`, `connectedClients`, `streamId`, `dualStreaming`, `backupStream.mode`, `.streamId`, `.target`, `target.destinationIP`, `.destinationUdp`, `.receptionPort`, `.interface`, `.vlanId`, `.sourceIpOverrule`), `zixiSettings.target.streamName`, `.destination`, `.destinationUdp`, `rtmpSettings.destinationUrl`, `.streamKey`, `httpSettings.streamName`, `.servers[].url` |
| `GET /api/v2/OutputTSRoutings` | `id`, `source`, `outputLTTS` (same fields as an output TS plus `xgressSettings.interface`, `.targetIp`, `.targetUdp`, `.vlanId` and, in the SRT/RIST/Zixi blocks, `interface` and `targetUdp`) |
| `GET /api/v3/ABRServices`, `ABREncodeServices`, `GET /api/v2/LinearTranscodeServices`, `LinearEncodeServices`, `DecodeServices` | `id`, `sw_ref`, `name`, `externalIdentifier`, `inputService`, `descrambledService`, `processing.id`, `.sw_ref`, `.processingType`, `.serviceId`, `.channelId`, `.serviceSettings.userName`, `.serviceBackup.serviceBackupMode`, `.serviceBackup.delayMainToBackup`, `.serviceBackup.delayBackupToMain`, `.videoSettings.serviceId`, `.videoSettings.codec`, `.videoSettings.profiles[]`, `.pipSettings.serviceId`; `outputs[].videoProfileId`, `.processingServiceId`, `.outputService` (ABR, linear), and `.id`, `.sw_ref`, `.interface`, `.outputType`, `.userName`, `.streaming`, `.channelId`, `.nmosUUID` (decode outputs) |
| profile (`videoSettings.profiles[]`) | `sw_ref`, `profileId`, `serviceId`, `audioProfiles`, `codec`, `hResolution`, `vResolution`, `frameRate`, `profile`, `level`, `rateMode`, `esRate` |
| `GET /api/v2/ProcessingServices/BulkAlternates` | `processingServiceId`, `processingType`, `processingService.name`, `.sid`, `alternateSources[]` |
| `GET /api/v2/OutputServices/BulkAlternates` | `outputServiceId`, `outputService.name`, `.sid`, `.outputTsId`, `alternateSources[]` |
| `alternateSources[]` | `sourceServiceId`, `alternateSourceId`, `activeState`, `alternateSourceName`, `backupServices[].backupServiceId`, `.activeState`, `mergedServices[].mergedServiceId`, `.backupServices[].mergedBackupServiceId`, `.activeState` |
| `GET /api/v2/DescramblingRoutings` | `id`, `inputService`, `source`, `outputs[].descrambledServiceId`, `.outputService` |
| `GET /api/v2/Packagers` | `id`, `sw_ref`, `name`, `interface`, `type`, `processingMode`, `segmentationBoundaries`, `ats[].id`, `.outputTSId`, `.outputTSName`, `.name`, `highAvailability.synchronizationMode`, `.synchronizationId`, `formats[].id`, `.publish`, `.type`, and in `hls`, `hls_mp4`, `dash_iso`, `hss`, `cif`, `cmaf`: `servers[].storageURL`, `.publishingURL`, `presentations[].name`, `dash_presentations[].name`, `hls_presentations[].name` |

Calls the adapter never makes: any `Bitrates/Reset`, `Logs`, `Activate`,
`BulkActivate`, `ExternalServiceLoss`, `Reboot`, `Restart`, `ForcedSettingSync`,
or any `POST`/`PUT`/`DELETE` other than the login.

## Tests

* `keys_test.go`: table tests of every key rule and of URL normalisation.
* `device_test.go`: device, status, slow-fact, capability and redundancy calls
  against the five captures and against synthetic payloads (HA, VLAN, proxies).
* `inventory_real_test.go`, `chains_real_test.go`: counts equal the raw
  payloads, no dangling edges, deterministic output, `metricTS` against the
  exporter, the chains of 192.0.2.101, 203.0.113.103, 192.0.2.100 and the
  gateways, keys (sender, SRT listener per interface address, placeholders).
* `inventory_synth_test.go`: hand-written payloads: partial failures
  (500/403/404/410), hard errors, `Managed` and v3-to-v2 retry, redundancy
  edges, unicast keys, packager name fallback, allow-list.
* `tolerance_test.go`: unknown fields, unknown enum values, missing optional
  blocks, nulls, numbers as strings, blocks replaced by scalars, malformed items.
* `alarmsettings_test.go`: the five captures decode field for field; one
  family failing (500, 403, 404, 410, unreadable payload) leaves the others
  intact; tolerant decoding; the read path sends only GET and the login.
* `writer_test.go`: against a stateful fake with writable settings: change,
  already-correct (nothing sent), device ignoring the write (`ErrVerifyFailed`),
  failure statuses without retry, one re-login after 401, invalid requests,
  thumbnail switch, empty credential, and the write allow-list (every method
  against every path, and the wire log of a full session).
* The tests that read `reference/captures/<ip>` skip when it is missing (the
  captures are not committed). They replay the files through an `httptest`
  server (`replay_test.go`), so no device is contacted.
