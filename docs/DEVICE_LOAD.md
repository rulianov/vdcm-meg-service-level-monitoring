# DEVICE_LOAD: what the monitor asks of a vDCM

How often the monitor calls a device, what that costs the device, and how to measure it again. The database side of
scale is in [`LOAD_TEST.md`](LOAD_TEST.md). Measured on the lab on **2026-11-10**, release `20261110-210619`, 13 enabled devices.
Everything here is read-only: the monitor never calls a state-changing endpoint to poll.

## 1. Summary

| Question | Answer |
|---|---|
| REST requests per device | 0.4 to 1.1 per second, 0.7 on average (measured). 0.5 from the intervals alone, 0.5 more with processing services |
| REST traffic, whole fleet (13 devices) | about 6 KB/s |
| Metrics scrape traffic, whole fleet | about 28 KB/s on the wire (compressed), 50 to 160 KB per minute per device |
| Cost of one `GET /State` on the device | about 2 ms of service time, about 1 ms of CPU |
| Effect of 50 requests/s (70 times the normal rate) | no error, p95 7 ms, about +0.05 of one core |
| Effect of the monitor's own bursts (inventory) | at most 18 requests in a second, 120 KB; REST process CPU +20 % for about a minute; whole device unchanged |
| Fleet of 200 devices | about 140 REST requests/s on average, 220 at most |
| Redundancy rebuild (section 2a) | +0 by default (`redundancy_model` legacy); +0.13 requests/s per device (+19 %) in the models shadow and groups; at most +0.30 with splice polling on a device that has 5 or more DPI channels (computed, not yet measured) |

Conclusion: the polling is a small, steady load. Nothing measured suggests it disturbs a device. Not measured: the cost of
authenticated calls under a sustained synthetic load (see section 6).

## 2. What the monitor calls

One supervisor per device runs these loops with jittered starts (`internal/collector`). Intervals are the defaults in code.

| Loop | Calls | Interval | Rate | Code |
|---|---|---|---|---|
| Liveness | `GET /State` (no login) | 10 s | 0.10/s | `internal/monitor/loops.go` |
| Alarm cursor | `AlarmHistory?count=0&latest=n`, follows `Link` | 5 s | 0.20/s | `internal/monitor/alarms.go` |
| Open alarms | `AlarmHistory?type=open` | 60 s and after a gap | 0.02/s | same |
| Device and app status | `Node/Status`, `Xgress/Status`, `vMFP/Status`, `Proxies/Status` | 30 s | 0.13/s | `internal/health/loops.go` |
| Processing status | `/Status` of 5 processing services or packagers per tick, in turn | 10 s | 0.5/s on devices that have them | `internal/health/processing.go` |
| Inventory | about 16 lists and about 7 device-context calls, at most 4 at a time | 5 min, plus triggers | 0.08/s | `internal/adapter/vdcm/inventory_fetch.go` |
| Licence and time sync | few | 1 h | negligible | `internal/health/loops.go` |
| Thumbnails | on demand, cached 5 s, at most 4 at a time | only while someone looks | n/a | `internal/adapter/vdcm/thumbnail.go` |
| PID list and PID bit rates | on demand, structure cached 30 s and bit rates 5 s per entity, shared by all viewers, at most 2 at a time and 4 per second per device | only while someone looks | n/a | `internal/pids`, `internal/adapter/vdcm/pids.go` |

Besides REST: service metrics `:9123` every 15 s and host metrics `:9103` every 30 s (plain HTTP, gzip), one new connection per scrape.

### 2a. Added by the redundancy rebuild

Four features add calls to the loops above. They share the client limiter of section 2 (5 requests/s per device, burst 10), which none of them comes near. All are read-only `GET`s. The settings are in `docs/API_SPEC.md` (*Redundancy model*); the loops are wired in `cmd/vdcm-monitor/redundancy.go`. **With the defaults none of them sends a request**: the fast loop runs only while `model` is `shadow` or `groups`, the splice loops only while `spliceMonitor` is on, and the Status calls carry the extra parameter only while `statusAlarms` is on. Rollout: [`REDUNDANCY_ROLLOUT.md`](REDUNDANCY_ROLLOUT.md).

| Feature | Setting | Calls | Rate per device | Payload |
|---|---|---|---|---|
| Fast redundancy state loop (only in `shadow` and `groups`) | `redundancy_model.fastLoopSeconds` (0 reads as 30, otherwise 10 to 300) | 4 per tick: `Sources/Backup`, `OutputServices/BulkAlternates`, `ProcessingServices/BulkAlternates`, `Node/Status` | 4 per 30 s = 0.13/s at the default (0.4/s at 10 s) | small bulk answers; it writes only `redundancy_leg` |
| Northbound alarms on the Status pages | `redundancy_model.statusAlarms` (default off) | **0 extra**: the three Status calls of the 30 s status loop (`Xgress`, `vMFP`, `Node`) carry `?openAlarms=FromLevel` | +0 | about 8 KB more on a device with many open alarms (the Xgress answer of the capture of 203.0.113.103 lists 21 alarms) |
| Output-service backup policy (discovery, every 5 minutes and on a trigger) | always on | `GET OutputServices` (the full list, one call), **only** when an output service has a backup, alternate or merged service in `OutputServices/BulkAlternates`; none otherwise | at most 1 per discovery | one full output-service list (comparable to `OutputTSs`) |
| Splice discovery | `redundancy_model.spliceMonitor` (default off) | `GET OutputServices/{id}/Processing` once per live output service per hour, two at a time | about 0.003/s at 12 output services | small |
| Splice poll | same | `GET OutputServices/{id}/Processing/DpiStatus` for the channels that have DPI configured: min(channels, PerTick) per 30 s; PerTick is 20 in the code and 5 in the wiring, so at most 10 per minute | 0 in the lab (no output service has DPI configured); at most 5 per 30 s = 0.17/s | small; a device that answers 404, 409 or 410 is left alone for an hour |

Total, per device, on top of the 0.7/s measured:

| Case | Added | Share of 0.7/s |
|---|---|---|
| Default (`legacy`; the three switches off) | +0 | 0 % |
| `shadow` or `groups` (the fast loop runs; the switches off) | +0.13/s | +19 % |
| and `statusAlarms` on | +0.13/s (no change) | +19 % |
| and `spliceMonitor` on, no DPI channel (the lab) | +0.14/s | +19 % |
| Worst case: `spliceMonitor` on and at least 5 DPI channels on the device | +0.30/s | +43 % |
| Fleet of 200 devices, shadow or groups / worst case (default: +0) | +27 / +61 requests/s | |

The planning figure of about +0.19/s (+27 %) in `docs/REDUNDANCY_DELTAS.md` 6.3 counted the first design of the status alarms (3 extra calls per 60 s, +0.05/s) and no splice polls (0.13 + 0.003 + 0.05); the status alarms now reuse the 30 s calls, so the table above supersedes it. These are computed from the intervals, not measured: the loops are wired but have never run against a device, so the measurement of section 5 has to be repeated with them on (section 7) before the numbers are final.

**Triggered discoveries.** A manual Rediscover, a metric that names an unknown entity, or a device coming back start a
discovery, debounced to one per 30 s per device. When a discovery changes something, the redundancy partners are discovered
again 15 s and 75 s later, at most once per 2 minutes per partner (`internal/monitor/peerrefresh.go`).

**Limits in the client** (`internal/adapter/vdcm/client.go`): 5 requests/s with a burst of 10 per device, shared by all
callers; at most 2 retries with back-off; back-off on `429` and `503`; the token is cached and renewed at 80 % of its 10 minute life,
so a device sees about one login per 8 minutes. A dead device costs one probe per back-off period (up to 60 s). The device
allows 10 parallel `runtime` requests in total, shared with its other clients; the inventory uses at most 4 at a time and the thumbnails at most 4, and the rate limit above caps both together.

There is no REST request counter in the monitor yet; the numbers below were taken from the network.

## 3. Measured: normal traffic (13 devices, 90 s, headers only)

| | Outgoing requests per device | Bytes in per device (90 s) |
|---|---|---|
| Lowest | 37 (0.41/s) | 15 KB |
| Highest | 99 (1.1/s) | 97 KB |
| Whole fleet | 834 (9.3/s) | 561 KB (6.2 KB/s) |

An outgoing data packet is one request (average 370 to 440 bytes, one HTTP request with headers), minus about 2 to 3 packets
per new TLS connection. Metrics scrapes: 9123 about 15 KB/s and 9103 about 12 KB/s for the whole fleet, so about 28 KB/s;
one service-metrics body is about 310 KB uncompressed on the device used.

## 4. Measured: ramp of `GET /State` on one device (203.0.113.101)

Unauthenticated, read-only, from the lab host, 90 s per level, 2 minutes of baseline first. The script stopped the ramp on
2 % errors or a 95th percentile over 500 ms; it never did.

| Load | Requests | Errors | p50 / p95 / p99 / max (ms) | Device busy cores (baseline 1.13) | `DCM_REST` CPU, units/s (baseline 21) |
|---|---|---|---|---|---|
| 5/s, reused connections | 452 | 0 | 2.6 / 3.8 / 9.1 / 103 | 1.13 | 24 |
| 20/s | 1805 | 0 | 3.6 / 6.5 / 9.8 / 20.5 | 1.19 | 44 |
| 50/s | 4512 | 0 | 5.0 / 7.2 / 10.2 / 24.6 | 1.18 | 63 |
| 5/s, new connection each time | 452 | 0 | 7.0 / 9.8 / 12 / 14 | 1.17 | 38 |

Reading it: 50 requests/s added about 0.05 of one core, so about 1 ms of CPU per call; a new TLS connection costs about 4 ms
more than a reused one. The device load average did not rise. The device reports CPU every 30 s, so each window holds three
or four samples: 0.05 is within the noise and means "very small", not a precise figure. The CPU counter units are not
documented; only differences between windows are used.

## 5. Measured: the monitor's own authenticated polling of that device (6.5 minutes)

| | |
|---|---|
| Steady rate | 0.57 requests/s (224 packets, 87 KB out, 186 KB in) |
| Quiet 10 s | about 5 requests, almost no data back |
| Bursts | two: 33 requests and 32 KB in 10 s; 17 requests and 88 KB in 10 s. Busiest second: 18 requests, 27 KB |
| `DCM_REST` CPU, 60 s windows | 19.3 units/s, rising to 23.8 after the first burst, back within about 2 minutes |
| Whole device | 1.09 to 1.14 busy cores throughout |

A discovery of this device takes 3.0 to 3.4 s in the monitor log. The two bursts were 3 minutes apart, so one of them was a
triggered discovery; unchanged discoveries log at debug level, so which was which is not known.

On the idle devices the processes that serve REST, the web server and the metrics exporter make up 10 to 16 % of process
CPU; on busy transcoders under 1 %. That share includes other users of those processes, so it is an upper bound for the
monitor.

## 6. Not measured, and how to measure it

* **Sustained authenticated load.** `/State` needs no login; the alarm, status and inventory calls do, and cost more per
  request. The REST password is typed only by the person who owns the device, so this was not run. Method: sign in, press
  Rediscover on one device 5 times a minute apart, and read the device CPU for that window (section 7).
* **Several devices at once, and the 200-device fleet.** Extrapolated from per-device numbers, not measured.
* **Thumbnails** under real use (at most 4 concurrent requests per device by construction).
* **Per-endpoint breakdown.** Needs a request counter by device, loop and result (not built).

## 7. How to measure again

All commands run on the lab host, as root. They capture TCP headers only, never payloads, and change nothing.

New connections per device and port over 60 s:

```bash
IF=$(ip -o route get 192.0.2.103 | sed -n 's/.* dev \([^ ]*\).*/\1/p')
timeout 60 tcpdump -nn -q -i $IF -s 96 'tcp[tcpflags] & (tcp-syn) != 0 and tcp[tcpflags] & (tcp-ack) == 0 and (dst port 8443 or dst port 9123 or dst port 9103)' | wc -l
```

Requests per device over 90 s (outgoing data packets to port 8443; read it as requests minus 2 to 3 per new connection):

```bash
timeout 90 tcpdump -nn -q -i $IF -s 96 'tcp and dst port 8443' | awk '$NF+0>0{split($5,d,"."); c[d[1]"."d[2]"."d[3]"."d[4]]++} END{for(k in c) print k, c[k]}'
```

Device CPU for a window (VictoriaMetrics on the host; `START` and `END` are epoch seconds, `ID` the `vdcm_id`):

```bash
curl -s -G http://127.0.0.1:18428/api/v1/query --data-urlencode "time=$END" --data-urlencode \
 "query=sum(increase(node_vn_processes_cpu_usertime{vdcm_id=\"$ID\",process_name=\"DCM_REST\"}[$((END-START))s]) + increase(node_vn_processes_cpu_systemtime{vdcm_id=\"$ID\",process_name=\"DCM_REST\"}[$((END-START))s]))"
```

Use `node_cpu_seconds_total{mode!="idle"}` for the whole device. Keep a ramp to 50 requests/s or less on a lab device, use
reused connections (the monitor does), stop on the first error or slow answer, and leave a gap of at least 30 s between levels
so the 30 s host scrape separates the windows. Do not run a ramp against a production device.

## 8. Related documents

* [`ARCHITECTURE.md`](ARCHITECTURE.md) §5.2 (collectors) and §10.1 (scaling), [`TECH_DECISIONS.md`](TECH_DECISIONS.md) §5 (sizing)
* [`LOAD_TEST.md`](LOAD_TEST.md): database and API load
* [`../deploy/README.md`](../deploy/README.md): the lab host
