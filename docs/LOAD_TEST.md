# LOAD_TEST — scale validation runbook

How to build the S-LOAD dataset (200 vDCMs, 10,000 services, 50,000 alarms a day) in a local PostgreSQL, drive the API and the engine loops against it, read the results, and what the current numbers are. It covers `docs/TASKS.md` T8-01 (load test) and the outline of T8-02 (soak); targets are those of `docs/TEST_PLAN.md` §7.2.

What this is **not**: the simulator (`cmd/vdcm-sim`, M1-04…M6-11) is still a placeholder, so no scrape or REST traffic is generated, and nothing here talks to a device, the lab host or VictoriaMetrics. The collectors, the REST/metrics adapters and the WebSocket fan-out (there is none yet: the UI polls) are therefore **not** measured. What is measured is everything that touches PostgreSQL: the discovery and service-sync writers, the correlation and path engines, the alarm ingestor, the alarm/incident engine, the health refresh, the SLA roll-up, retention, and every read endpoint of the API, in-process through the real route table. Scrape cost and VictoriaMetrics sizing are derived from the five real captures in `reference/captures` (section 6).

## 1. What is in the repository

| Path | What |
|---|---|
| `test/load/topology.go` | The S-LOAD topology as vDCM inventories (pure, seeded). 40 gateways in 20 pairs, 130 transcoders (8+2 pool), 30 packagers; 10,000 channels, 30 % with a third (packager) stage; hop protocols 60 % multicast, 25 % SRT, 10 % RIST, 5 % Zixi; 4–6 ABR profiles per transcoder service; one channel in ten has a backup source TS; one channel in nine shares its channel ID with another. |
| `test/load/populate.go` | Registers the vDCMs and HA groups (SQL), then runs the **real** cold-start path: `discovery.Applier.Apply` and `service.Syncer.Sync` per vDCM (8 in parallel), `correlation.Engine.RunOnce`, `path.Store.Refresh`. |
| `test/load/alarms.go`, `history.go` | Seeded alarm stream (skewed subjects, log-normal durations, flapping runs, three 300-alarm storms a day) and the history back-fill. History alarms, events, incidents, health intervals, timeline events and audit rows are written with **COPY** (a million alarms through the ingestor would take hours); the 1,500 live alarms go through the real `Ingestor.ReconcileOpen`. |
| `test/load/live.go` | `IngestBench`: an hour of background alarms replayed through the real `Ingestor.ApplyHistory` in 5 s poll groups, then a 2,000-alarm storm on one vDCM. |
| `test/load/engines.go`, `cycles.go` | The periodic loops wired as `cmd/vdcm-monitor` wires them, measured one by one or beside the users, with a sampler on `pg_stat_activity` (longest transaction, lock waiters, active connections, CPU of the postgres processes). |
| `test/load/driver.go`, `sqlstats.go` | The HTTP virtual-user driver (per-endpoint p50/p95/p99/errors) and a pgx tracer that adds up time per statement and can `EXPLAIN (ANALYZE, BUFFERS)` the worst ones. |
| `cmd/vdcm-monitor/load_http_test.go` | `TestHTTPLoad`: serves the real routes (`mountAPI`) in-process against the database and runs the profiles. |

Everything carries the `load` build tag; `go test ./...` never builds it. `test/load` refuses to touch a database whose name does not start with `monitor_test_load`.

## 2. Running it

```sh
# a scratch database on a local PostgreSQL 17 (not the lab one)
psql -h 127.0.0.1 -p 54329 -U postgres -c 'create database monitor_test_load'
export VDCM_LOAD_DATABASE_URL='postgres://postgres@127.0.0.1:54329/monitor_test_load?sslmode=disable'

make load-dataset     # ~5 min: reset, migrate, discovery, correlation, paths, 30 days of history, live alarms
                      # VDCM_LOAD_HISTORY_DAYS (30), VDCM_LOAD_CHANNELS (10000), VDCM_LOAD_ALARMS_PER_DAY (50000)
psql ... -c 'create database monitor_test_load_base template monitor_test_load'   # a restore point
make load-engines     # each loop 5 times (VDCM_LOAD_RUNS), VDCM_LOAD_ONLY=name,name to pick
make load-http        # profiles solo, realistic, stress, reports (VDCM_LOAD_PROFILES), 45 s each (VDCM_LOAD_SECONDS)
                      # VDCM_LOAD_ENGINE=1 runs the engine loops beside the users; VDCM_LOAD_POOL=n sets the pool size;
                      # VDCM_LOAD_OUT=dir keeps EXPLAIN (ANALYZE, BUFFERS) of the worst statements
go test -tags=load -run TestIngestBench -v ./test/load    # alarm ingestion and a storm (adds alarms)
go test -tags=load -run TestRetention  -v ./test/load     # retention over 30 days of history (deletes data)
go test -tags=load -run TestScrapeCost -v ./test/load     # parse/reduce cost of the real captures
```

Notes for reading the numbers:

* Restore from the template before each series (`drop database` + `create database ... template`), because the engines change the data (health, incidents, impact), and run `ANALYZE` after a restore: a plan chosen on statistics from before a storm is a measured failure mode (section 5).
* The profiles. **solo**: one user, each endpoint on its own, 4 s. **realistic**: 50 users, 1.5–3.5 s between requests (about 20 requests a second: the UI polls the overview and the open page every 5 s); fleet reports excluded. **stress**: 50 users with no pause. **reports**: three users on the three fleet reports.
* The driver, the API and PostgreSQL share one machine, and the machine of these runs was shared with other work (load average 15–100 on 8 cores during the runs; some tests of other people were running). Absolute concurrent latencies are therefore **pessimistic and noisy**; the *solo* column and the before/after ratios are the reliable part. Do the final acceptance run on a quiet host with PostgreSQL on its own CPUs.
* Pool size: `store.Open` uses pgx's default, `max(4, CPUs)` connections for the whole process. The runs here had 8.

## 3. The dataset

Built by `make load-dataset` (seed 20261106, 30 days of history), identical in two builds (same link, service and event counts).

| | |
|---|---|
| vDCMs | 200 (40 gateways in 20 HA pairs, 130 transcoders, 30 packagers) |
| Entities / edges / correlation keys | 160,751 / 176,590 / 36,978 |
| Services | 22,989 rows: 10,000 active end-to-end services, 12,989 device-level services retired and forwarded by correlation |
| Links / service paths | 12,989 / 10,000 |
| Alarms | 1,501,318 (30 days × 50,000 a day + 1,500 live), 3.0 million alarm events |
| Incidents | 28,683 (the generator opens one per 40 service-affecting alarms and per storm: pessimistic) |
| Health intervals / timeline events / audit rows | 160,771 / 100,000 / 9,000 |
| Database size | 2.1 GB (alarm 1.36 GB, alarm_event 0.5 GB, entity 83 MB) |

Written through the real code: discovery `Apply`, service `Sync`, correlation, paths, the first health refresh and the 1,500 live alarms (`ReconcileOpen`). Written by COPY: the alarm, event, incident and health history.

Cold start (everything from empty to a converged inventory), before and after the fixes of section 5:

| Step | Before | After |
|---|---|---|
| Discovery of 200 vDCMs (Apply + Sync, 8 in parallel; no REST time) | 23–28 s | 14–15 s |
| First correlation run (13,000 links, 10,000 services) | 86–89 s | 14.5 s |
| First path computation (10,000 paths) | 23 s | 17 s |
| First health refresh (10,000 services change state) | 65 s | 2.9 s |
| Whole dataset build | 301 s | 143 s |

## 4. Results

Test machine: 8-core Apple laptop, PostgreSQL 17.11 (Homebrew, default settings: 128 MB shared_buffers, random_page_cost 4), driver and API in one process. Shared with other work; read the ratios.

### 4.1 Engine loops (10,000 services, 1,318 alarms open; `make load-engines`)

"First" is the first pass after the alarms appeared (1,318 alarms to take in); "steady" is the median of the following ones. The sampler saw **no lock waiter** during any engine-loop run, before or after (with 50 users on top it saw at most 1 in the realistic profile and 6 in the stress profile).

| Loop (interval) | Before: first / steady | After: first / steady | Longest transaction before → after |
|---|---|---|---|
| Alarm and incident engine cycle (3 s) | **6 min 45 s** / 7.4 s | 0.78 s / 137 ms | 6 min 45 s → 0.65 s |
| …with the protected-flag refresh (15 s) | 6.4 s | 189 ms | 11.7 s → 0.11 s |
| Health refresh (5 s) | 6.3 s / 86 ms | 1.06 s / 88 ms | 6.2 s → 1.05 s |
| Correlation, unchanged input (15 s) | 4.4 s / 513 ms | 2.1 s / 197 ms | 4.0 s → 1.9 s |
| Correlation, full forced run | 9.7 s | 1.9 s (compute 1.6 s) | 9.8 s → 1.8 s |
| Pure `correlation.Run` (CPU, no database) | 3.2 s | 0.97 s (wall 0.77 s) | – |
| Path refresh of all 10,000 services (30 s) | 3.3 s | 3.3–3.8 s | 0.5 s → 0.06 s per chunk |
| SLA roll-up (10 min) | 3.7 s | 1.7 s | 1.5 s → 0.6 s |
| SLA heartbeat | ≈ 0 | ≈ 0 | – |
| Discovery `Apply`, nothing changed (per vDCM, 5 min) | 51 ms | 28 ms | – |
| Service `Sync`, nothing changed (per vDCM, 5 min) | 148 ms | 66 ms | – |
| Retention, 7-day policy over 30 days of history | – | 41 s for 3.66 million rows (230 + 45 batches of ≤ 5,000), longest transaction 1.3 s, no lock waits (+ 250 ms pause per batch in production = about 110 s) | – |

Two loops hold the advisory lock `service.AdvisoryLockKey`, which every vDCM's `Syncer` also needs: the correlation run (1.8 s forced, was 9.8 s) and the path snapshot. A discovery that lands during a full correlation run waits for it.

### 4.2 Alarm ingestion and a storm

`go test -tags=load -run TestIngestBench`: an hour of the background rate (3,778 raise and clear messages in 3,683 five-second poll groups) through the real `Ingestor.ApplyHistory`, then 2,000 alarms on one vDCM in one page (TEST_PLAN profile 2).

| | Before (0.05 h, 300-alarm storm) | After (1 h, 2,000-alarm storm) |
|---|---|---|
| Per poll group p50 / p95 / p99 | 23.6 / 259 / 385 ms | **2.0 / 6.2 / 14.2 ms** |
| Sustained, one writer | 10 messages/s | 389 messages/s (the offered load is 1.2/s) |
| Storm page | 209 ms (300 alarms) | 516 ms (2,000 alarms) |
| Alarm engine cycle that takes the storm in | 18 s, then **2 min 46 s** in one transaction | 1.25 s, then 157–182 ms |
| Health refresh after the storm | 0.9 s | 0.45 s |

### 4.3 HTTP API, 10,000 services, 1.5 million alarms (`make load-http`)

Real route table, session-cookie authentication (one session query per request), pool of 8 connections. **Solo** (one user, p50 in ms):

| Endpoint | Before | After: code | After: code + the indexes of section 7 |
|---|---|---|---|
| `GET /overview` | 180 | 125 | **37** |
| `GET /services` first page | 58 | 15 | 17 |
| `GET /services` page 0–90 (offset) | 330 | 64 | 55 |
| `GET /services?state=` / `?vdcmId=` / `?function=` | 17 / 65 / 124 | 13 / 43 / 23 | 13 / 40 / 21 |
| `GET /services?group=channel` | 90 | 95 | 91 |
| `GET /services?group=channel&q=` (p95) | 143 (484) | 130 (396) | 112 (348) |
| `GET /services?q=` | 135 | 124 | 114 |
| `GET /services/{id}` | 23 | 0.8 | 0.7 |
| `GET /services/{id}/path` | 12 | 5 | 3 |
| `GET /services/{id}/timeline` (24 h) | 706 | 469 | **22** |
| `GET /services/{id}/availability` (30 d) | 609 | 712 | **5** |
| `GET /alarms` (open) / filtered | 393 / 373 | 4.6 / 1.3 | 5 / 1.6 |
| `GET /alarms?state=cleared` (24 h, 50,000 rows) | 1,039 | 62 | 60 |
| `GET /incidents` (open) / `?state=resolved` (28,000) | 76 / 379 | 4 / 28 | 4 / 26 |
| `GET /incidents/{id}` | 54 | 1.8 | 1.7 |
| `GET /search?q=` | 103 | 114 | 105 |
| `GET /vdcms/{id}/entities` | 20 | 5 | 5 |
| `GET /reports/availability?groupBy=service` (10,000 rows, 30 d) | 6,730 | 6,870 | 6,400 |
| `GET /reports/availability?groupBy=vdcm` / `top-offenders` | 239 / 1,884 | 205 / 2,413 | 209 / 1,782 |

(The "code" column was measured before the per-service report fix, which is why `availability` reads 712 there.)

**Fifty users, realistic** (1.5–3.5 s between requests, about 20 requests a second, fleet reports excluded), all endpoints together:

| | p50 | p95 | p99 | requests/s | PG CPU for the run |
|---|---|---|---|---|---|
| Before | 467 ms | 3,713 ms | 6,121 ms | 13.0 | 138 s |
| After: code | 48 ms | 411 ms | 933 ms | 17.9 | 51 s |
| After: code + indexes, engine loops running beside the users | **27 ms** | **138 ms** | 267 ms | 18.6 | 38 s |

Per endpoint with the indexes and the engines running (p95): overview 147 ms, services 57, services?q= 144, services?vdcmId= 163, group=channel 107, group=channel&q= 380, service detail 7, path 81, timeline 52, availability 15, alarms 20 (cleared 93), incidents 13 (resolved 52), search 171. One slow outlier: a `services?vdcmId=` request took 2.3 s while the correlation engine was loading its full snapshot. No request failed in any run.

Beside those 50 users the engine loops ran at: health refresh p50 99 ms, alarm engine cycle 165 ms (p95 555 ms), correlation check 302 ms, path refresh 2.8 s, SLA heartbeat 2 ms.

**Stress** (50 users, no pause): 14 requests/s before, 49 after the code fixes, 89 with the indexes (p95 1.3 s: saturation, the offered load is far above the 20/s of real use). **Pool size**: 4 connections 75 requests/s, 8 connections 92, 25 connections 92 (the 8 cores are the limit). With the default `max(4, CPUs)` a 2-vCPU container gets 4: set `pool_max_conns` in the DSN.

**Fleet reports** (three users, solo equals concurrent): `availability?groupBy=service` 6.4–7.8 s, `top-offenders` 1.8–2.4 s, `availability?groupBy=vdcm` 0.2 s.

### 4.4 Against TEST_PLAN §7.2

| Target | Measured | |
|---|---|---|
| Engine cycle, steady / storm (p99) ≤ 100 ms / ≤ 1 s | alarm engine 137 ms steady **with 1,318 alarms open** (about 100 ms with the JIT off), 1.25 s for the first cycle of a 2,000-alarm storm | close; the steady target is for the background rate, not 1,300 open alarms |
| Full correlation run ≤ 1 s | pure computation 0.77 s; with the load of 160,000 entities and the apply 1.9 s | computation met, end to end not |
| `GET /overview` p99 ≤ 100 ms at 50 users | p99 233 ms (p95 147 ms, p50 39 ms) with the indexes; p99 638 ms without | not met on this machine, met on the median |
| `GET /services` first page ≤ 200 ms | p95 57 ms under 50 users | met |
| `GET /services/{id}/path` ≤ 100 ms | p95 81 ms under 50 users, 8 ms solo | met |
| List, detail and search p95 < 300 ms at 50 users (brief) | all except `group=channel&q=` (380 ms) and the fleet reports | met except two |
| Full discovery after a cold start ≤ 5 min | 15 s of database work for 200 vDCMs; the REST time is not measured | database part met |
| Samples ≥ 60,000/s without drops; `POST /metrics/query` ≤ 1 s; WebSocket; REST rate; collector CPU; outbox lag | not measured here (no simulator, no VictoriaMetrics, no WebSocket yet); the estimate is in section 6 | open |

## 5. What was fixed (all in our code, none needs a migration)

1. **Index-defeating comparisons.** About 210 queries compared `id::text = $1` (or `= ANY($1)`) instead of the uuid column, which PostgreSQL cannot serve from the primary key: every one read its whole table (1.5 million rows for `alarm`). Rewritten to `id = $1::uuid` / `= ANY($1::uuid[])` in the hot paths: discovery `Apply`, service `Sync`, correlation apply, health refresh and history, the alarm ingestor, lifecycle tick and monitor alarms, the incident engine and store, the monitor sinks, the path store, the read API (`query`), SLA and the vDCM health pages. A value from a URL or a query string is checked with `httpx.IsUUID` first and answers 404 (or an empty list, as before) without reaching the database; a test proves it without a database. Left as they were (small tables, rare calls, or ids that may not be UUIDs): the notification, mask, retention, registry, auth, audit-config, metrics inventory, action and maintenance stores — about 90 sites, to be done in the same way.
2. **Alarm engine snapshot.** The `WHERE state IN (…) OR (state = 'cleared' AND …)` read the whole alarm table every 3 s. Two branches now (live alarms from the partial index, recently cleared ones from `cleared_at`, bounded to 24 h before the grace window: see `ghostLookback`).
3. **Correlation.** `twinEdges` compared every pair of the 23,000 segments (a map lookup per pair); it compares the segments of one HA group. `Reconcile` looked every stored service up in every computed one; it looks at the computed services that hold one of its members. Both give the same result, proved against a copy of the old code on random inputs (`twin_equiv_test.go`, `reconcile_equiv_test.go`).
4. **Overview.** The unhealthy-service rows are computed set-wise instead of by two lateral subqueries per service, whose plan depended on statistics (845 ms → 34 ms after an ANALYZE, seconds before one; identical rows).
5. **Paged lists.** Services, incidents and alarms cut the page first and compute the per-row subqueries and joins for it only (the alarm list joined vDCM, entity and incident for every cleared alarm before sorting).
6. **Path snapshot.** `$1 IS NULL OR col = ANY($1)` gave one plan for both cases and read the whole membership table per chunk of 200 services: minutes after a cold start before statistics existed. Written per case.
7. **Reports.** The availability of one service loaded all 10,000 services to keep one (700 ms → 5 ms).
8. **Cold-start behaviour** follows from 1 to 7 (table in section 3).

Behaviour is unchanged: unit tests (`go test -race ./...`, 44 packages), the integration tests of every package touched (discovery, service, correlation, alarm, incident, monitor, path, sla, health, reports, timeline, search, query, cmd) on a scratch database, the two equivalence tests, the UUID guard test.

## 6. Not measured here, and the estimates

**Scrape cost** (`TestScrapeCost` on the five captures in `reference/captures`, parse + reduce + extract per scrape, on the busy machine): `:9123` 5–22 ms (mean 14.7 ms), `:9103` 6–14 ms (mean 10.8 ms). 200 vDCMs: 13.3 service scrapes a second and 6.7 host scrapes a second = **about 0.27 core** of parsing, plus the remote-write encoding and the differ: well inside the "≤ 2 vCPU per 100 vDCMs" target.

**Samples per second** (kept series after the drop list: 522–3,214 on `:9123` with 43 per output service, 762–1,111 on `:9103`):

| Reading | Service series | Host series | Samples/s | Disk per 90 days (≈1 byte/sample) |
|---|---|---|---|---|
| `TECH_DECISIONS.md` §5: 10,000 services × 60 | 600,000 | 150,000 | ~45,000 | ~360 GB |
| S-LOAD as built here: 23,000 device-level output services × 43 | ~990,000 | 150,000 | **~71,000** | ~550 GB |

The second row is the honest one for a 2.3-stage chain: every stage is an output service on its own vDCM and is scraped. It is above the ≥ 60,000 samples/s target of TEST_PLAN §7.2, about 1.1 million active series, and needs a VictoriaMetrics with 4 vCPU, 16 GB and ~600 GB SSD for 90 days (the single-node limit is far above this). Keeping the 600,000-series estimate requires the drop list to go further (about 26 series per output service).

**Not covered**: collectors and device-facing REST (no simulator), `POST /metrics/query`, the WebSocket hub (not built), outbox lag, a 24 h soak (T8-02). The soak outline: run `TestBuildDataset`, then in a loop for 24 h `IngestBench` at the background rate with one storm an hour, `RunConcurrent` of the engine loops at production intervals (`test/load/cycles.go` already does this), record every hour the table sizes, the longest transaction, `pg_stat_activity` lock waiters, the dead tuples of `alarm`, `service` and `incident*`, and the memory of the test process; move the clock across a month boundary with `ensure_month_partitions` and the retention job at the end.

## 7. Recommendations

### Indexes (for the next migration; the numbers above under "code + indexes" were measured with exactly these)

```sql
-- the activity feed of GET /overview: the newest raised/cleared/flap events (123 ms → 0.4 ms)
CREATE INDEX alarm_event_feed_idx ON alarm_event (at DESC) WHERE kind IN ('raised','cleared','flap_start');
-- every look at the alarms of one entity that is not live: service timelines and issues, entity history
-- (499 ms → 6 ms; without it each such request reads the whole alarm table)
CREATE INDEX alarm_entity_opened_idx ON alarm (entity_id, opened_at DESC);
```

Not measured but indicated by the plans: `CREATE EXTENSION pg_trgm` and GIN trigram indexes on `lower(entity.name || ' ' || entity.attrs::text)`, `lower(service.name)` and `lower(service.channel_id)` for search, `?q=` and the channel search (they read all 160,000 entities twice per search, 100–200 ms at this size, linear in it); an expression index on the channel key of `GET /services?group=channel` (90 ms of regular-expression work per request).

### PostgreSQL

* `random_page_cost = 1.1` (SSD), `effective_io_concurrency = 200`, `shared_buffers` 25 % of RAM (4 GB on the 16 GB host), `effective_cache_size` 12 GB, `work_mem = 32MB` (the alarm and event sorts), `maintenance_work_mem = 1GB`, `max_wal_size = 8GB`, `checkpoint_completion_target = 0.9`.
* `jit = off`: the alarm engine cycle was up to a third faster (103 against 125–150 ms p50) and the 1.4–1.8 s spikes of the first runs with JIT did not appear.
* Statistics: a plan chosen on statistics from before a storm or a bulk load was the cause of three seconds-long queries here. Autovacuum analyses a table after 10 % of its rows change, which for `incident`, `incident_service`, `alarm` and `service_path` is too late. `ALTER TABLE incident SET (autovacuum_analyze_scale_factor = 0.02)` and the same for `incident_service`, `incident_alarm`, `alarm_impact`, `service`, `service_path` and `alarm`; `autovacuum_vacuum_scale_factor = 0.05` for `alarm`.
* Connections: the process opens `max(4, CPUs)`. Put `pool_max_conns=16` (API) in the DSN; `max_connections = 100` is enough for two API replicas, two collectors and the engine.
* Retention (default 395 days of alarm history) is the capacity driver: 50,000 alarms a day are 20 million alarm rows and 40 million events at the limit, about 25 GB, with `alarm` scans that must not exist (item 1 of section 5). Plan 100 GB of SSD, or shorten `alarm_history`.

### Code, not yet done

* `GET /reports/availability?groupBy=service` (6.4 s) and `top-offenders` (1.8 s) compute the whole fleet from the history on every request; cache for a minute or serve from `kpi_daily`.
* The path engine recomputes all 10,000 paths every 30 s (about 3.3 s of 30); skip services whose inputs did not change.
* `GET /services?group=channel&q=` p95 380 ms.
* The 90 remaining `::text` comparisons (item 1 of section 5).
* `GET /alarms?state=cleared` without a time range sorts the whole history by severity before opening time; the UI should always send `from`.
* A discovery that arrives during a full correlation run waits for the advisory lock for up to 2 s.
