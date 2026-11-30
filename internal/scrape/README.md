# internal/scrape

Metric scraper and observation extraction (M2-02; `docs/ARCHITECTURE.md` §5.2,
`docs/API_SPEC.md` §8, `docs/TECH_DECISIONS.md` §3.1, §5).

```
Scraper.ScrapeService / ScrapeHost  ->  Snapshot
Snapshot -> Extract -> []Fact -> Differ.Diff -> []Observation -> Sink.Observations
Snapshot -> Reduce  -> []Sample (+vdcm_id, +source)           -> Sink.Samples
```

No database, VictoriaMetrics or `internal/collector` import. `Loop` returns
plain `func(ctx) error` closures; the collector wraps them:

```go
l := scrape.NewLoop(scrape.LoopConfig{VDCMID: id, Host: ip, Scraper: sc, Differ: differ, Sink: sink})
collector.Loop{Name: "svc_metrics",  Class: collector.ClassSvcMetrics,  Interval: scrape.ServiceInterval, Run: l.ServiceRun()}
collector.Loop{Name: "host_metrics", Class: collector.ClassHostMetrics, Interval: scrape.HostInterval,    Run: l.HostRun()}
```

One `Scraper` and one `Differ` serve every vDCM of the process; both are safe
for concurrent use.

## Fetching

`http://host:9123/` (service) and `http://host:9103/metrics` (host), no
credentials, no proxy. 10 s timeout for the whole scrape, `Accept-Encoding:
gzip` negotiated and decoded by the scraper, 32 MiB cap on the **decoded**
body. Parsing uses `expfmt` (text format) and tolerates untyped families,
sample timestamps, escaped label values, NaN and ±Inf. If the strict parser
rejects a line (for example an unknown escape), that line is blanked and
parsing is retried, up to 20 times (`Snapshot.SkippedLines`); HTML, empty
or mostly-garbage bodies fail. Summaries and histograms are flattened into
`name`, `name_sum`, `name_count`, `name_bucket` samples, so a snapshot has
exactly one `Sample` per exposition line.

`Snapshot.ScrapedAt` is the monitor-clock time at which the response headers
arrived.

### Errors (for the supervisor)

| Situation | Error |
|---|---|
| connect/DNS failure, timeout, reset while reading | `vdcm.ErrUnreachable` |
| body not Prometheus text, corrupt gzip, over the size cap (`ErrTooLarge` too), other 4xx | `vdcm.ErrDecode` |
| HTTP 5xx | `vdcm.ErrEndpointFailed` |
| HTTP 404, 405, 410 | `vdcm.ErrNotSupported` |
| HTTP 429 | `vdcm.ErrBusy`; 401 `ErrAuth`; 403 `ErrForbidden` |
| caller context cancelled | `ctx.Err()` unchanged |

HTTP-status errors are `*vdcm.StatusError`. A failed scrape never reaches the
Differ or the Sink, so an outage does not report every fact as removed.

## Observations and identity keys

`Fact.Key()` is the identity inside one (vDCM, source, kind); parts are joined
with `|` and any `|` or `\` inside a part is backslash-escaped. `Fact.State()`
is what the Differ compares. An empty value from the device (a single space)
is normalised to `""` in alarm facts.

| Kind | Source family | Key parts | State (a change if it differs) |
|---|---|---|---|
| `ts_status` | `vdcm_ts_status_gauge` | `TS`, `direction`, `port`, `channel_id`, `type` | value |
| `service_status` | `vdcm_service_status_gauge` | `TS`, `service_id`, `SvcName`, `direction`, `type` | value |
| `active_alarm` | `alarms_active_gauge` | all 13 labels: `alarm_name`, `severity`, `subject`, `TS`, `service_id`, `pid`, `usertag`, `profile_id`, `group_id`, `board`, `port`, `channel_id`, `clearance_type` | active (1) or listed-as-cleared (0) |
| `alarm_history` (event) | `alarm_history_total` | the 13 alarm labels + timestamp (ms) | raise (1) / clear (0) |
| `link_state` | `vdcm_srt_connected_gauge`, `vdcm_rist_connected_gauge`, `vdcm_zixi_connection_up_status_gauge`, `vdcm_rtmp_connection_up_gauge` | protocol, `TS`, `direction`, the `*_config` label, `client_id` | up/down, peer (`client_ip`/`client_name`/`Addr`) |
| `heartbeat` | `vdcm_heartbeat{type="running"}` | constant | running, `mgmtip` |
| `product` | `vn_product_info` | constant | product, version |
| `service_count` | `vdcm_service_count_gauge` | `type` | count |
| `packager` | `vdcm_packager_status_gauge{type="Pkg_Alarmed"}` | `group_id`, `channel_id`, `board`, `port` | alarmed |
| `host_time` | `node_time_seconds`, `node_time_zone_offset_seconds{time_zone}`, `node_boot_time_seconds` | constant | zone name and offset, boot time (**not** the device clock or skew, which change every scrape) |
| `interface` | `node_network_up` | `device` | up |
| `bond` | `node_bonding_active` + `node_bonding_slaves` | `master` | active, slaves (`Degraded` = active < slaves) |
| `process` | `node_vn_processes_num_processes` | `process_name` | count |

`TSStatus.Value` is 0/1 for the loss, backup and BULoss types and an
enumeration for `Input_TSStatus` (0 normal, 3 seen on a stream in loss); use
`Set()` for "raised". `HostTime.Skew` is device clock minus `ScrapedAt`
(positive = device ahead); `HostTime.ZoneOffset` converts the device-local
`generationTime` of REST alarms.

The 13-label alarm key means a severity change shows as one removal plus one
addition. The merge key of `ARCHITECTURE.md` §8.1 (`alarm_name | board | port |
TS | service_id | pid | usertag`) is a projection of these fields and is built
by M2-03.

## Differ

`Differ.Diff(vdcmID, source, facts)` keeps the previous fact set per
(vDCM, source) pair, since the service and host loops run on different
cadences. It returns `Observation{Change, Source, ObservedAt, DeviceTime,
Fact}` sorted by (kind, key):

* `added`, `changed`, `removed` (the removal carries the last known fact);
* the first call for a pair, and then every `FullEvery` (default 5 min, by the
  injected clock), is `full=true` and also lists unchanged facts as
  `unchanged`, so a consumer can rebuild state from that one call;
* events (`alarm_history`) are reported when they appear and never as
  removed when they roll out of the device's buffer. Consumers must dedupe
  them against REST history (M2-03);
* duplicate identities within one scrape collapse to the last one.

`Differ.Forget(vdcmID)` drops state so the next scrape is full.

## Reduce (what is stored)

`Reduce(snapshot, vdcmID)` returns the samples for the time-series store with
`vdcm_id` and `source` (`svc`|`host`) added (a device label of the same name is
overwritten); sample timestamps are kept. `node_cpu_seconds_total` is summed
over `cpu` into one series per `mode`.

Dropped (by name prefix): `python_*`, `process_*`, `go_*`, `promhttp_*`,
`vdcm_performance_total`, `vdcm_diagnose_time*`, `vdcm_local_origin_stats`,
`vdcm_license_count`, `vdcm_throttle_internal_*` **except**
`vdcm_throttle_internal_usage`, `node_cooling_*`, `node_softnet_*`,
`node_schedstat_*`, `node_cpu_scaling_*`, `node_cpu_frequency_*`,
`node_cpu_guest_*`, `node_nfs_*`, `node_fibrechannel_*`, `node_hwmon_power_*`.
Everything else is kept, including the decoder's `vdcm_bbo_*` gauges with
their own timestamps and `alarm_history_total`.

Series counts on the lab captures (`go test -v -run TestReduceKeptVersusRaw`):

| device | endpoint | raw | kept |
|---|---|---:|---:|
| 192.0.2.103 | svc | 1845 | 1451 |
| 192.0.2.103 | host | 2004 | 762 |
| 203.0.113.104 | svc | 3745 | 3214 |
| 203.0.113.104 | host | 3286 | 942 |
| 192.0.2.101 | svc | 1351 | 522 |
| 192.0.2.101 | host | 4292 | 1111 |
| 203.0.113.103 | svc | 1945 | 1205 |
| 203.0.113.103 | host | 3403 | 1059 |
| 192.0.2.100 | svc | 1241 | 626 |
| 192.0.2.100 | host | 4274 | 1093 |

## Sink

```go
type Sink interface {
    Observations(vdcmID string, obs []Observation, full bool) // not called when nothing changed
    Samples(vdcmID string, s []Sample)                          // every successful scrape
}
```

Both are called from the scrape goroutines, so implementations must be
concurrency-safe and should buffer rather than block. They cannot report
failure: durability (outbox, retry) belongs to the implementation, because the
Differ has already advanced when the sink is called. `RecordingSink` is the
test fake.

## Wired into the monitor

`cmd/vdcm-monitor` registers both loops for every enabled vDCM through
`monitor.ScrapeLoops` (`internal/monitor/scrape.go`), with one `Scraper` and
one `Differ` for the process. The sink is `monitor.ScrapeSink`
(`internal/monitor/scrape_sink.go`):

* `Observations` keeps the latest status gauges per entity in
  `entity_status` (written when an entity's flags change, confirmed on the
  5-minute full snapshot), stores the device UTC offset (`vdcm.tz_offset_s`,
  same helper as the alarm loop) and clock skew (`vdcm.clock_skew_ms`) from
  the host scrape, and remembers the raised loss gauges;
* after every successful service scrape `ScrapeSink.Evaluate` turns those
  gauges into the status-derived alarms `ts_loss`, `service_loss`,
  `output_ts_loss` and `output_service_loss` (`internal/alarm/status.go`);
* `Samples` hands the series to `ScrapeSink.Series`, which `cmd/vdcm-monitor`
  sets to a `tsdb.Writer` when `tsdb_url` is configured (M3-01): text import
  into VictoriaMetrics, bounded queue, retry with backoff, oldest dropped
  first. Without a URL the series are dropped.
