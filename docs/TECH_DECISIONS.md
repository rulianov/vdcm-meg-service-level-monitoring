# TECH_DECISIONS — Service Health Monitor

Build-vs-reuse decisions and the recommended stack. Component names match `ARCHITECTURE.md`.

## 1. Decision drivers

These came from the task brief and the answers given on 2026-11-05.

| Driver | Value | Consequence |
|---|---|---|
| Target scale | **Medium**: up to ~200 vDCMs, ~10,000 services | Single-node stores are enough; design keeps a scale-out path but does not pay for it up front. |
| Reachability | **Single network**: every vDCM is directly reachable from the monitor | No edge collectors, no message bus needed to cross sites. Collectors live inside the backend binary. |
| Stack | **Go backend + React UI** | One static Go binary for all server roles; TypeScript only in the browser. |
| Role | **Read-mostly, plus alarm-settings actions** | The monitor must check that the alarms it relies on are enabled on each vDCM, and be able to enable them. Needs a second, privileged credential, RBAC and an audit trail. |
| Sources of truth on a vDCM | REST API (`https://<ip>:8443`, token auth), service metrics (`:9123/`), host metrics (`:9103/metrics`) | vDCM offers polling interfaces only. The monitor polls; nothing is pushed to it. |
| Operators | NOC staff, 24×7 wall screens and desks | UI must stay live without reloads and must still work when the metrics store is down. |

Two principles follow from these drivers and are used in every decision below:

1. **Few moving parts.** A NOC tool that needs five clusters to run becomes the thing that pages people. Every separate service has to earn its place.
2. **The domain logic is ours; the plumbing is not.** Storage engines, TSDBs and UI primitives are reused. Correlation, service paths, root-cause roll-up and broadcast-specific alarm handling are built, because no off-the-shelf product knows what a vDCM service path is.

## 2. Summary

| # | Component | Decision | Choice | Runs as |
|---|---|---|---|---|
| 1 | Metrics scraping | **Build** (thin) | Go collector using `prometheus/common/expfmt` | Embedded in backend (`collector` role) |
| 2 | Metrics store | **Reuse** | VictoriaMetrics single-node | Separate service |
| 3 | Inventory, alarms, events, config | **Reuse** | PostgreSQL 16+ with native partitioning | Separate service |
| 4 | Discovery | **Build** | Go, on top of the vDCM adapter | Embedded (`collector` role) |
| 5 | Correlation engine and path builder | **Build** | Go | Embedded (`engine` role) |
| 6 | Alarm engine (normalise, soak, flap, roll-up, incidents) | **Build** | Go | Embedded (`engine` role) |
| 7 | Notifications | **Build** on a library | Go notifier, channel adapters, Postgres-backed queue | Embedded (`notifier` role) |
| 8 | Alert routing product (Alertmanager) | **Do not adopt** as core | Offered as an optional outbound webhook target | — |
| 9 | Charts in the NOC UI | **Build** on a library | React + uPlot | In the web UI |
| 10 | Grafana | **Optional add-on** | Pre-provisioned data source for expert drill-down | Separate service, not on the critical path |
| 11 | Logs (Loki) | **Do not adopt** now | Structured JSON logs to stdout | — |
| 12 | Message bus (NATS, Kafka) | **Do not adopt** now | In-process bus + Postgres outbox and `LISTEN/NOTIFY` | Embedded |
| 13 | Cache and coordination (Redis) | **Do not adopt** | In-memory caches + Postgres leases | Embedded |
| 14 | Thumbnails | **Build** (thin) | Go proxy/cache; blobs on a volume or S3-compatible storage | Embedded (`api` role) |
| 15 | Authentication | **Build** on libraries | Local users + RBAC, OIDC-ready | Embedded (`api` role) |
| 16 | API | **Build** | REST (OpenAPI 3.1) + WebSocket | Embedded (`api` role) |
| 17 | Web UI | **Build** | React + TypeScript + Vite | Static files served by the backend |
| 18 | vDCM simulator | **Build** | Go, shares DTOs with the adapter | Separate binary, test and lab only |
| 19 | Packaging | **Reuse** | Docker Compose (lab), Helm chart (production; **not built as of 2026-11-13**: `deploy/kubernetes` has Kustomize manifests, applied to a k3s test cluster on 2026-11-15, smoke test, upgrade, roll back, restore and TLS pass, see `deploy/kubernetes/README.md`) | — |

Result: production runs **three kinds of process** — the monitor binary (N replicas), PostgreSQL and VictoriaMetrics. Everything else is a library inside the binary or an optional add-on.

## 3. Evaluations

### 3.1 Metrics scraping: Prometheus server vs vmagent vs own collector

vDCM exposes Prometheus text format on `:9123/` (service metrics, about 160–600 KB per scrape on the reference instances) and `:9103/metrics` (node_exporter plus `node_vn_*` process metrics, about 150–290 KB).

| Option | For | Against |
|---|---|---|
| Prometheus server scrapes, monitor queries it | Standard; service discovery via `http_sd` | The alarm engine would learn state by querying a TSDB every cycle: slower, and a TSDB outage blinds alarm evaluation. Second copy of the target list to keep in sync. Local TSDB is not built for long retention. |
| `vmagent` scrapes, remote-writes to VictoriaMetrics | Efficient, relabeling, disk buffering | Same blind spot: the engine still has to read state back out of the TSDB. One more process. |
| **Own Go collector** parses the scrape once and fans out | State (`alarms_active_gauge`, `vdcm_service_status_gauge`, `vdcm_ts_status_gauge`) reaches the engine in the same cycle with no TSDB round-trip. One component owns all traffic to a vDCM (rate limits, back-off, credentials). Noisy families are dropped before storage. Parsing is a library call. | We own scrape scheduling, staleness handling and a remote-write client (about 300 lines; well-trodden). |

**Decision: own collector.** Each scrape is parsed with `expfmt`, then (a) status-bearing families go to the engine as typed observations, (b) the kept families are sent to VictoriaMetrics with the Prometheus remote-write protocol. If VictoriaMetrics is down, alarms, paths and the overview keep working; only charts lose data (the collector buffers up to a bounded window and then drops oldest).

Trade-off accepted: we do not get Prometheus' service-discovery ecosystem, which we do not need because targets come from our own vDCM registry.

Transport note: vDCM can also serve the same metrics through its authenticated REST port (`/metrics/application`, `/metrics/system`), but only after `RestConfig.ApiMetricsMode` is switched on (the default `Disabled` returns `409`). The collector supports this as a per-vDCM option for networks where ports 9123 and 9103 are closed. It is not the default, because it needs a configuration change on every vDCM and loads the REST agent.

### 3.2 Metrics store: Prometheus vs VictoriaMetrics vs TimescaleDB vs Mimir/Thanos

Sizing input (see §5): up to ~0.9 M active series, ~60 k samples/s at a 15 s interval.

| Option | Verdict |
|---|---|
| **Prometheus** (as a store, via remote-write receiver) | Works at this size, but one node holds everything in one block layout tuned for ~15 days, has no built-in replication, and long retention means adding Thanos or Mimir. Higher memory per series than VictoriaMetrics. |
| **VictoriaMetrics single-node** | One binary, Apache-2.0, PromQL-compatible (MetricsQL), accepts remote-write, roughly 1 byte per sample on disk, comfortable well beyond our sample rate on modest hardware. HA is two independent instances that both receive every write. **Chosen.** |
| **TimescaleDB** for metrics | Attractive because metrics could be joined to inventory in SQL, and continuous aggregates give downsampling. But ingest cost per sample and disk use are several times higher, label-set modelling of ~190 Prometheus families is awkward, and we would lose PromQL, which the simulator tests, Grafana and operators already speak. Rejected for metrics. |
| **Mimir / Thanos / VM cluster** | Built for millions of series per tenant and object storage. Unneeded at medium scale; listed as the scale-out step for the Large tier. |

**Decision: VictoriaMetrics single-node**, one instance in the lab, two instances written in parallel in production.

Limits to be aware of: downsampling and per-series retention are Enterprise features in VictoriaMetrics. We do not depend on them: raw metrics keep one retention (default 90 days, configurable) and long-lived KPIs (availability, errored seconds, incident counts per service per day) are rolled up by the engine into PostgreSQL, where they are kept for years.

The UI never talks to VictoriaMetrics directly. The backend exposes a metrics API that turns "service X, hop Y, metric bitrate" into label matchers using the inventory. This keeps the store replaceable and keeps device-native labels (which change when correlation rules change) out of the UI.

### 3.3 Relational and event store: PostgreSQL vs TimescaleDB vs others

Data: vDCM registry, HA groups, discovered entities, service paths, correlation rules and overrides, raw alarms, incidents, state timelines, events, users, notification rules and deliveries, audit log, daily KPI roll-ups.

| Option | Verdict |
|---|---|
| **PostgreSQL** | Relational integrity for inventory and paths, JSONB for device-specific attributes, declarative range partitioning for the append-heavy tables (`alarm_event`, `event`, `state_interval`, `notification_delivery`, `audit_log`), `LISTEN/NOTIFY` and advisory locks for coordination. Operators and Helm charts for HA are mature (CloudNativePG, Patroni). **Chosen.** |
| **TimescaleDB extension** | Adds hypertables, compression and continuous aggregates. Useful, but alarm and event volume here is thousands to low millions of rows per month, which native partitioning handles. Adds a licence (TSL) and an extension dependency to every managed-Postgres choice. Not needed; can be enabled later without schema redesign because the partitioned tables are already time-keyed. |
| **MongoDB / document store** | Inventory is strongly relational (service → hops → entities → vDCM). Rejected. |
| **ClickHouse / Elasticsearch** for events | Overkill at this volume; another cluster to run. Rejected. |

**Decision: plain PostgreSQL 16 or newer.** Monthly partitions are created ahead of time by the backend's maintenance job; old partitions are detached and dropped according to retention settings.

### 3.4 Alerting and notifications: Alertmanager vs Grafana Alerting vs own notifier

Requirement: Email, MS Teams, Slack and Telegram, with routing rules, severity filters, deduplication and maintenance windows — all managed by NOC staff in our UI.

| Option | For | Against |
|---|---|---|
| **Alertmanager** | Mature grouping, inhibition, silences, HA gossip. Receivers exist for email, Slack, Teams and Telegram. | Routing lives in a YAML file: UI-managed rules would mean generating and hot-reloading config, with validation errors surfacing far from the user. Its inhibition is label matching; our root-cause roll-up needs the service path graph, so it has to live in our engine anyway. Maintenance windows must also be known to our engine (to show the state in the UI and to exclude time from SLA), so we would keep them twice. Messages would be Alertmanager templates detached from our incident model (no "root cause: input loss at vDCM-A, 14 services affected"). |
| **Grafana Alerting** | UI for rules and contact points | Evaluates TSDB queries; our alarms are mostly events and correlated state, not threshold queries. Makes Grafana a critical-path dependency. |
| **Own notifier** | Notifies on *incidents* (already de-duplicated, rolled up and flap-suppressed by the engine), with rules, windows and templates stored in PostgreSQL and edited in the UI. Delivery queue with retries and per-channel rate limits is small. | We write four channel adapters and own delivery reliability. |

**Decision: build the notifier.** Channel adapters are thin HTTP/SMTP clients: SMTP, Slack incoming webhook, Teams workflow webhook (Adaptive Card payload), Telegram Bot API. A fifth generic **webhook** channel emits a documented JSON payload and can optionally emit Alertmanager-compatible alerts (`POST /api/v2/alerts`), so sites that already run Alertmanager, PagerDuty or Opsgenie can plug in without us depending on them.

Library note: `containrrr/shoutrrr` or `nikoksr/notify` could supply the adapters. They are acceptable accelerators, but each adapter is under 150 lines and we need rich formatting (cards with path, root cause and deep link), so adapters are written directly against the channel APIs behind one `Channel` interface.

### 3.5 Charts and dashboards: Grafana vs own charts

| Option | Verdict |
|---|---|
| **Embed Grafana panels** in the service detail view | Fast to start, but iframes break the single-page feel, need a second auth domain (auth proxy or anonymous access), cannot react to our incident timeline, and tie UI quality to Grafana versions. Rejected for the NOC UI. |
| **Own charts** | Charts share the time range, hover cursor and incident markers with the path diagram and the alarm timeline. **Chosen**, using uPlot (tiny, very fast with many series) wrapped in a React component. |
| **Grafana as an add-on** | Kept as a decision, **not implemented as of 2026-11-13** (neither the Compose file nor the Kubernetes manifests deploy Grafana): the Helm chart and Compose file can deploy Grafana with a provisioned VictoriaMetrics data source and two starter dashboards, for engineers who want ad-hoc PromQL. Nothing in the product depends on it. |

### 3.6 Logs: Loki

vDCM logs are not part of the requirements; "alarm and message history" is served from our own event store. The monitor's own logs are structured JSON on stdout and are collected by whatever the platform already uses. **Loki is not adopted.** Revisit if vDCM log ingestion (`/api/v2/Logs`) becomes a requirement.

### 3.7 Message bus: NATS vs Kafka vs none

What needs to flow between roles: observations from collectors to the engine (state changes, not raw samples), domain events from the engine to API replicas (for WebSocket fan-out) and to the notifier.

| Option | Verdict |
|---|---|
| **Kafka** | Durable log at a scale we do not have; heavy to operate. Rejected. |
| **NATS JetStream** | Light, Go-native, gives work queues, replay and a KV store for leases. The right answer for multi-site edge collectors or the Large tier. Today it would be a third stateful cluster used for a few hundred messages per second. Deferred. |
| **Redis Streams / pub-sub** | Similar reasoning; also a third stateful service. Rejected. |
| **PostgreSQL outbox + `LISTEN/NOTIFY`, in-process channels** | No new infrastructure. Observations and domain events are written to an outbox table in the same transaction as the state they describe, so nothing is lost on a crash. `NOTIFY` wakes consumers; they read the outbox by sequence number. **Chosen.** |

**Decision: no bus now.** All cross-role communication goes through one Go interface (`bus.Publisher` / `bus.Subscriber`) with two implementations: in-process (single replica, tests) and Postgres outbox (multi-replica). A NATS implementation can be added without touching producers or consumers. Trigger to revisit: multi-site collectors, more than ~1,000 vDCMs, or outbox lag above one second in load tests.

### 3.8 Cache and coordination: Redis vs Postgres + memory

Needs: vDCM REST tokens (10-minute lifetime), latest state snapshot for the overview, thumbnail cache, collector shard ownership, engine leadership.

- Tokens and thumbnails are cached in memory per replica; a cold cache costs one login or one fetch.
- The latest state snapshot is held in memory by the engine and persisted to PostgreSQL; API replicas keep a read model fed by the outbox.
- Shard ownership and leadership use lease rows in PostgreSQL (`SELECT … FOR UPDATE SKIP LOCKED` plus heartbeat timestamps).

**Decision: no Redis.**

### 3.9 Thumbnails

vDCM serves thumbnails at `https://<ip>:8443/Thumbnails` with query parameters identifying the stage (`input`/`output`), interface, IP, UDP port, service ID or `channelId`. The monitor proxies them so that browsers never need vDCM credentials or network access.

- **Live view:** fetched on demand through the backend, cached in memory for a few seconds, refreshed while a service detail page is open. Requests always carry the `runtime` query parameter so that vDCM returns a frame captured at request time and not its own cached thumbnail.
- **Evidence:** when an incident opens or changes severity, the thumbnail service stores the input and output frames with the incident. Blobs go to a `BlobStore` interface with two implementations: local directory (Compose, small installs) and S3-compatible storage (Kubernetes). MinIO is not bundled; any S3 endpoint works.

Storing blobs in PostgreSQL was rejected: it bloats backups and replication for data that is disposable.

### 3.10 Authentication and authorisation

| Option | Verdict |
|---|---|
| Bundle Keycloak or Dex | A heavy dependency for a lab install; most sites already have an IdP or want none. Rejected as mandatory. |
| **Built-in local users + RBAC, with OIDC as an optional login method** | Local accounts (Argon2id hashes) cover lab and air-gapped sites. OIDC via `coreos/go-oidc` covers Entra ID, Okta and Keycloak, with group-to-role mapping. **Chosen.** |

Roles: `viewer`, `operator` (acknowledge, silence, maintenance windows), `engineer` (vDCM registry, correlation rules, notification rules), `admin` (users, credentials, alarm-settings remediation). Sessions are server-side, referenced by an HTTP-only secure cookie; API tokens exist for automation.

vDCM credentials are encrypted at rest with AES-256-GCM using a data key wrapped by a master key from a file, environment variable or Kubernetes Secret (KMS/Vault provider behind the same interface later).

### 3.11 API style: REST + WebSocket vs GraphQL vs gRPC-web

- **REST with an OpenAPI 3.1 contract** is the easiest for independent coding agents to implement and test against, generates both the Go server stubs and the TypeScript client, and is friendly to scripts and third-party integration.
- **WebSocket** carries live updates (overview counters, service state changes, alarm events). Server-Sent Events would also work; WebSocket was chosen because the client needs to change subscriptions (which services it is watching) without reconnecting.
- GraphQL was rejected: the service-detail view is one aggregate that a purpose-built REST resource returns in a single call, and GraphQL adds resolver and caching complexity. gRPC-web was rejected because of browser tooling friction.

### 3.12 vDCM simulator

No existing mock knows the vDCM REST surface or its metric families, so this is **built**. It is written in Go so that it reuses the adapter's DTO structs (one definition of each vDCM payload), and it is seeded from fixtures captured from real instances. See `TEST_PLAN.md`.

## 4. Recommended stack

### 4.1 Backend (one Go module, one binary: `vdcm-monitor`)

| Concern | Choice | Reason |
|---|---|---|
| Language | Go (current stable, 1.25 or newer) | Chosen stack; cheap concurrency for thousands of poll loops; static binary. |
| HTTP router | `go-chi/chi` v5 | Small, idiomatic `net/http`, good middleware story. |
| API contract | OpenAPI 3.1, `oapi-codegen` (strict server) | Contract-first; agents implement generated interfaces. |
| WebSocket | `coder/websocket` | Context-aware, maintained, small. |
| Database access | `jackc/pgx` v5 + `sqlc` | Type-safe SQL without an ORM; queries are reviewable. |
| Migrations | `pressly/goose` | Plain SQL migrations embedded in the binary. |
| Prometheus parsing | `prometheus/common/expfmt` | Reference parser for the exposition format. |
| Remote write | `prometheus/prometheus/prompb` + `golang/snappy` | Standard protocol accepted by VictoriaMetrics. |
| Excel import | `xuri/excelize` v2 | Reads `.xlsx` without external tools. |
| Auth | `coreos/go-oidc` v3, `golang.org/x/crypto/argon2` | OIDC login and password hashing. |
| Config | Environment variables + one YAML file (`knadh/koanf`) | Twelve-factor friendly, readable defaults. |
| Logging | `log/slog` (JSON) | Standard library. |
| Self-metrics and tracing | `prometheus/client_golang`, OpenTelemetry SDK | The monitor exposes its own `/metrics`. |
| Testing | `testing`, `stretchr/testify`, `testcontainers-go` | Integration tests against real PostgreSQL and VictoriaMetrics. |
| Lint | `golangci-lint` | One linter config for all agents. |

Roles are selected at start-up: `vdcm-monitor --roles=api,collector,engine,notifier` (default: all). The lab runs one process with all roles; production runs the same image with roles split across deployments.

### 4.2 Frontend

| Concern | Choice | Reason |
|---|---|---|
| Framework | React 19 + TypeScript (strict) + Vite | Chosen stack; both earlier attempts used React, so components and habits carry over. |
| Routing | TanStack Router | Type-safe routes and search params (filters live in the URL so NOC views can be shared). |
| Server state | TanStack Query + generated client (`openapi-typescript`, `openapi-fetch`) | Cache, retries, and types straight from the contract. |
| Live updates | One WebSocket client that patches the TanStack Query cache | Screens stay live without polling. |
| Styling | Tailwind CSS v4 + CSS variables for design tokens | Dark NOC theme and light theme from one token set. |
| Primitives | Radix UI primitives (shadcn/ui pattern, components copied into the repo) | Accessible dialogs, menus and tooltips without a heavy component library. |
| Tables | TanStack Table + TanStack Virtual | Thousands of service rows stay smooth. |
| Service path diagram | Flow view (default): plain React and SVG with a small pure layout (`features/path/flowLayout.ts`). Table view: React Flow (`@xyflow/react`) + ELK layout (`elkjs`) | The flow graph has tens of nodes per device, so a deterministic synchronous layout that is unit-tested beats a library; the table keeps React Flow and ELK for its cross-device lines. |
| Charts | uPlot | Fast with many series and long ranges. |
| Tests | Vitest + Testing Library, Playwright for end-to-end | Standard, scriptable by test agents. |

The built UI is embedded in the Go binary (`embed.FS`) and served by the `api` role, so there is no separate web server.

### 4.3 Data and infrastructure

| Concern | Choice |
|---|---|
| Relational store | PostgreSQL 16+ |
| Metrics store | VictoriaMetrics single-node (latest stable) |
| Blob store | Local volume or S3-compatible bucket |
| Optional | Grafana (drill-down), SMTP relay, OIDC provider |
| Lab packaging | Docker Compose: `monitor`, `postgres`, `victoriametrics`, optional `simulator`, `grafana`, `mailpit` |
| Production packaging | Helm chart (planned, not built; see `deploy/kubernetes` for what exists): `api`, `collector`, `engine`, `notifier` deployments from one image; PostgreSQL through CloudNativePG or an external instance; VictoriaMetrics through its Helm chart or the VM operator |
| CI | GitHub Actions (or equivalent): lint, unit, integration (testcontainers), end-to-end (Compose + simulator + Playwright), image build |

### 4.4 Embedded vs separate

```mermaid
flowchart LR
  subgraph bin["vdcm-monitor binary (roles)"]
    api["api: REST, WebSocket, UI, auth, thumbnails"]
    col["collector: adapter, discovery, scrapers, alarm-settings audit"]
    eng["engine: correlation, paths, alarm engine, SLA"]
    notif["notifier: routing, channels"]
  end
  pg[("PostgreSQL")]
  vm[("VictoriaMetrics")]
  blob[("Blob store: volume or S3")]
  graf["Grafana (optional)"]
  api --- pg
  col --- pg
  eng --- pg
  notif --- pg
  col --> vm
  api --> vm
  api --- blob
  graf -.-> vm
```

## 5. Sizing (medium tier)

Measured on the three reference instances on 2026-11-05:

| Instance | Output services | `:9123` series (all / kept) | `:9123` payload | `:9103` series (all / kept) | `:9103` payload |
|---|---|---|---|---|---|
| 192.0.2.101 (transcoder) | 3 | 1,146 / 521 | 177 KB | 4,292 / 1,106 | 286 KB |
| 192.0.2.103 (gateway/source) | 39 | 1,805 / 1,451 | 311 KB | 2,004 / 750 | 156 KB |
| 203.0.113.104 (gateway/source) | 75 | 3,696 / 3,230 | 599 KB | 3,286 / 940 | 229 KB |

"Kept" applies the drop list described below. The largest instance carries about 43 kept series per output service.

Working assumptions for 200 vDCMs and 10,000 services:

| Quantity | Estimate | Basis |
|---|---|---|
| Service series kept | ~600,000 | ~50–60 series per service after dropping `vdcm_performance_total`, `vdcm_diagnose_time*`, `vdcm_local_origin_stats` Go internals and `python_*` |
| Host series kept | ~150,000 | ~750 per vDCM after aggregating per-CPU families (`node_cpu_seconds_total` is 704 series on an 88-thread host) to per-mode totals and dropping `node_cpu_scaling_*`, `node_softnet_*`, `node_schedstat_*`, `go_*` |
| Sample rate | ~45,000 samples/s | service metrics every 15 s, host metrics every 30 s |
| Metrics disk | ~4 GB/day, ~360 GB for 90 days | ~1 byte per sample in VictoriaMetrics |
| VictoriaMetrics | 4 vCPU, 16 GB RAM, SSD | well inside single-node capacity |
| Scrape traffic | ~200 × (0.4 MB / 15 s + 0.25 MB / 30 s) ≈ 7 MB/s inbound | text is highly compressible; request gzip where the exporter supports it |
| REST calls | liveness 10 s, alarm cursor 5 s, open set 60 s, status 30 s (4 calls), processing status 0.5/s on devices that have processing services, inventory (about 25 calls) every 5 min ≈ 0.4 to 1.1 requests per vDCM per second (measured on the lab, 2026-11-10), ≈ 140 requests/s on average for 200 vDCMs, 220 at most (`DEVICE_LOAD.md`) | respects vDCM's `429`/`503` back-pressure |
| PostgreSQL | 4 vCPU, 16 GB RAM, 100 GB SSD | inventory is small; alarm and event tables are partitioned monthly |
| Monitor | 2 replicas × (2 vCPU, 2 GB) for `api`; 2 × (4 vCPU, 4 GB) for `collector`; 1 active + 1 standby `engine` (2 vCPU, 4 GB) | to be confirmed by the load test in `TEST_PLAN.md` |

These numbers are estimates and are an explicit load-test target, not a promise.

## 6. Trade-offs accepted and when to revisit

| Decision | What we give up | Revisit when |
|---|---|---|
| Own collector instead of Prometheus/vmagent | Off-the-shelf scrape tooling | Never, unless vDCM starts offering remote-write itself |
| VictoriaMetrics OSS, one retention | Downsampling of old raw data | Retention beyond ~6 months of raw data is requested → add stream aggregation to a second, long-retention instance, or license Enterprise |
| No message bus | Replay and fan-out primitives | Multi-site collectors, >1,000 vDCMs, or outbox lag >1 s under load → add the NATS implementation of the bus interface |
| No Redis | Shared cache across replicas | Token logins or thumbnail fetches become a measurable load on vDCMs |
| Own notifier | Alertmanager's ecosystem of receivers | A needed channel is missing → use the webhook channel, or add an adapter |
| Own charts | Grafana's panel library | Never for the NOC UI; Grafana remains available as an add-on |
| Plain PostgreSQL partitions | Automatic compression and continuous aggregates | Event volume exceeds ~50 M rows/month → enable TimescaleDB on the already time-keyed tables |
| Single engine leader | Horizontal scaling of correlation | Engine CPU saturates in load tests → partition the engine by correlation domain (HA group / site) |

## 7. Licences

| Component | Licence | Note |
|---|---|---|
| PostgreSQL | PostgreSQL Licence | Permissive |
| VictoriaMetrics (single-node, OSS) | Apache-2.0 | Enterprise features not used |
| Grafana (optional) | AGPL-3.0 | Used unmodified as a separate service |
| Go libraries listed above | MIT / BSD / Apache-2.0 | To be verified by a licence scan task in CI |
| React, TanStack, Radix, React Flow, uPlot, elkjs | MIT / EPL-2.0 (elkjs) | elkjs is used as an unmodified dependency |
