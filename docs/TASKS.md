# TASKS — Work breakdown for coding and test agents

Each task is sized for one agent and one pull request. An agent needs only this file, the documents it names under **Inputs**, and the repository.

## 1. How to use this file

1. Pick a task whose dependencies are merged. Tasks listed under "Parallel lanes" in each milestone do not touch the same paths and can run at the same time.
2. Read the **Inputs**. Do not rely on memory of vDCM: field names, endpoints and metric names come from `docs/API_SPEC.md`, the fixtures in `testdata/fixtures/`, and the files in `reference/`. Real REST payloads and metrics from the three lab vDCMs (captured 2026-11-05) are in `reference/captures/<ip>/`; use them until the sanitised fixtures of T0-01 exist.
3. Change only the paths the task owns (listed in §3). If another path must change, say so in the PR description.
4. Contract first: the OpenAPI file and the SQL migrations are the interfaces between tasks. Change them only in the task that owns the change, and regenerate code.
5. Finish when the acceptance criteria and the definition of done both hold.
6. Some tasks list `testdata/fixtures/FINDINGS.md` as an input. It is produced by T0-01, which needs a person to run the capture. If it does not exist yet, use the working assumptions in `docs/OPEN_QUESTIONS.md` §2, keep the behaviour behind the adapter, and note the assumption in the PR.

## 2. Definition of done

**Standard code DoD (coder agents)** — applies to every coder task in addition to its own criteria:

- `make lint test` passes; new code has unit tests for its logic (target: 80 % line coverage of new packages, excluding generated code).
- No mock data, random fallbacks or hard-coded sample values in production code paths. Missing data is shown as missing.
- Public behaviour matches `api/openapi.yaml`; generated code is regenerated and committed.
- Errors are wrapped with context; logs are structured and contain no secrets or payload bodies.
- Database changes come with a `goose` migration (up and down) and `sqlc` queries.
- UI work: strict TypeScript, no `any`, components have a Storybook story or a test, keyboard reachable, uses design tokens only (no literal colours).
- The PR description states what was verified and how, and lists anything left out.

**Standard test DoD (test agents):**

- Tests are deterministic (no sleeps longer than needed for a stated timeout, no dependence on wall-clock time: use the injected clock) and run in CI.
- Each test names the requirement or task it verifies.
- Failures found are filed as issues with a minimal reproduction; the test is committed marked as expected-fail with the issue reference, not deleted.
- A short section is added to `docs/TEST_REPORT.md` with what was covered and what was not.

## 3. Repository layout and ownership

```
cmd/vdcm-monitor/        binary entry point, role wiring
cmd/vdcm-sim/            simulator binary
cmd/vdcm-capture/        fixture capture tool
api/openapi.yaml         monitor API contract
internal/adapter/vdcm/   vDCM adapter (http, dto, mapping, metrics, keys)
internal/collector/      supervisors, loops, scheduling, leases
internal/discovery/      inventory sync, change events
internal/correlation/    keys, links, components, identity, overrides
internal/pathbuilder/    path model
internal/alarm/          ingest, bind, policy, soak, flap, impact, rollup, incidents, health
internal/rules/          threshold rule evaluator and catalogue
internal/sla/            state intervals, KPI roll-up
internal/notify/         rules, queue, channels
internal/audit/          alarm-settings profiles, audit, remediation
internal/thumb/          thumbnail service, blob store
internal/tsdb/           remote write, metrics query
internal/api/            HTTP handlers, WebSocket hub, read model
internal/auth/           users, sessions, RBAC, OIDC, tokens, audit log
internal/store/          migrations, sqlc queries
internal/bus/            in-process and Postgres outbox bus
internal/platform/       config, logging, clock, crypto, health
sim/                     simulator engine and scenarios
web/                     React application
testdata/fixtures/       recorded vDCM payloads and metric dumps
test/                    integration, scenario, e2e, load
deploy/compose/, deploy/helm/
docs/
```

## 4. Milestones

| Milestone | Outcome | Brief's ordering |
|---|---|---|
| **M0** Foundations | Repository, CI, contract, schema, fixtures | – |
| **M1** Register and discover | Add a vDCM, log in, discover its services | MVP |
| **M2** Alarms and overview | Alarms ingested, health per service, live overview page | MVP complete |
| **M3** Metrics and health | Metrics stored and charted; vDCM host and app health with history | later |
| **M4** Correlation and paths | HA groups, cross-vDCM correlation, end-to-end path diagram | later |
| **M5** Alarm intelligence | Soak, flap, impact, root-cause incidents, thresholds, ack, maintenance, SLA | later |
| **M6** Thumbnails, notifications, onboarding, audit | Remaining functional requirements | later |
| **M7** HA, security, deployment | Multi-replica operation, OIDC, Compose and Helm | later |
| **M8** Scale and validation | Load tests, real-instance validation, documentation | later |

```mermaid
flowchart LR
  M0 --> M1 --> M2
  M2 --> M3 & M4 & M5
  M3 --> M6
  M4 --> M5
  M5 --> M6
  M2 --> M7
  M6 & M7 --> M8
```

After M2, the lanes M3, M4 and (from M4-04 on) M5 can be staffed in parallel; M7 can start as soon as M2 is merged.

---

## 5. M0 — Foundations

Parallel lanes: {M0-01 → M0-02, M0-05}, {M0-03}, {M0-04}, {M0-06 → T0-01}, {M0-07}.

### M0-01 — Repository scaffold and tooling
- **Owner:** coder agent · **Depends on:** –
- **Inputs:** `docs/TECH_DECISIONS.md` §4, this file §3.
- **Description:** Create the Go module and the directory layout of §3 with a `doc.go` per package stating its responsibility. Add `Makefile` targets `lint`, `test`, `test-integration`, `generate`, `build`, `web`, `run`. Configure `golangci-lint`. Scaffold `web/` with Vite, React, strict TypeScript, Tailwind, ESLint, Vitest, Storybook.
- **Acceptance criteria:** `make build` produces `vdcm-monitor`, `vdcm-sim`, `vdcm-capture` (stubs printing version); `make lint test` passes on a clean checkout; `make web` builds an empty app shell.
- **DoD:** Standard code DoD; `README.md` documents the targets.

### M0-02 — Continuous integration
- **Owner:** coder agent · **Depends on:** M0-01
- **Inputs:** `docs/TECH_DECISIONS.md` §4.3.
- **Description:** CI workflow with jobs: lint, unit tests (Go and web), integration tests (testcontainers with PostgreSQL and VictoriaMetrics), build images, licence and vulnerability scan. Cache dependencies. Fail on generated-code drift (`make generate` then `git diff --exit-code`).
- **Acceptance criteria:** A PR that breaks lint, tests or generated code is red; a clean PR is green in under 10 minutes.
- **DoD:** Standard code DoD.

### M0-03 — OpenAPI contract and code generation
- **Owner:** coder agent · **Depends on:** M0-01
- **Inputs:** `docs/API_SPEC.md` §1–§5.
- **Description:** Write `api/openapi.yaml` (3.1) covering every endpoint and schema of Part A, with examples. Wire `oapi-codegen` (strict server interface in `internal/api/gen`) and `openapi-typescript` (types in `web/src/api/gen`). Every operation gets an `x-min-role` extension. Add a contract lint step.
- **Acceptance criteria:** Contract validates; generated Go compiles with handlers returning `501`; generated TypeScript compiles; every endpoint in `API_SPEC.md` §3 is present.
- **DoD:** Standard code DoD; a table in the PR maps `API_SPEC.md` sections to `operationId`s.

### M0-04 — Database schema baseline
- **Owner:** coder agent · **Depends on:** M0-01
- **Inputs:** `docs/ARCHITECTURE.md` §6, §10.2.
- **Description:** `goose` migrations for all tables of §6.2 with keys, indexes and monthly range partitions for `alarm_event`, `event`, `state_interval`, `notification_delivery`, `audit_log`. Add `sqlc` configuration and the first query files. Add a partition-maintenance SQL function (create next 3 months, drop beyond retention).
- **Acceptance criteria:** Migrations apply and roll back on an empty PostgreSQL 16; `sqlc generate` compiles; a test inserts and reads one row in every table.
- **DoD:** Standard code DoD; an ER diagram generated from the schema is committed to `docs/schema.md`.

### M0-05 — Binary skeleton: config, roles, logging, health
- **Owner:** coder agent · **Depends on:** M0-01
- **Inputs:** `docs/ARCHITECTURE.md` §3, §13; `docs/TECH_DECISIONS.md` §4.1.
- **Description:** `vdcm-monitor --roles=api,collector,engine,notifier` starts the selected roles with graceful shutdown. Configuration from environment and one YAML file. JSON logging with `slog`. An injectable clock (`internal/platform/clock`) used everywhere instead of `time.Now`. `/healthz`, `/readyz`, `/metrics`.
- **Acceptance criteria:** Each role combination starts and stops cleanly; `/readyz` is red until PostgreSQL is reachable and migrations are current.
- **DoD:** Standard code DoD.

### M0-06 — Fixture capture tool
- **Owner:** coder agent · **Depends on:** M0-01
- **Inputs:** `docs/API_SPEC.md` §7.3; `tools/capture-vdcm.sh` (reference behaviour); `docs/TEST_PLAN.md` §3.
- **Description:** `vdcm-capture --host <ip> --out testdata/fixtures/<version>/<name>` logs in with credentials from `VDCM_USER` / `VDCM_PASS` (never flags), then performs only the GET requests listed in `API_SPEC.md` §7.3 plus both metrics endpoints, saving each response body, status and selected headers (`Link`, `X-Total-Count`). A `--sanitize` mode replaces public IPs, host names and serial numbers consistently and removes tokens.
- **Acceptance criteria:** The tool refuses any non-GET request other than `/api/authenticate` (unit test enumerates requests); output layout is `<endpoint-path>.json`, `<endpoint-path>.meta.json`, `metrics-9123.prom`, `metrics-9103.prom`; run against the simulator it produces a complete fixture set.
- **DoD:** Standard code DoD; usage documented in `testdata/fixtures/README.md`.

### M0-07 — Design tokens and base components
- **Owner:** coder agent · **Depends on:** M0-01
- **Inputs:** `docs/UI_DESIGN.md` §3.
- **Description:** Implement the token set (dark and light), typography, density settings and the components `StateBadge`, `SeverityChip`, `CounterTile`, `FilterBar`, `Drawer`, `ConfirmDialog`, table primitives (TanStack Table + Virtual) with Storybook stories for every state.
- **Acceptance criteria:** Every health state and severity renders with colour, icon and label in both themes; contrast checks pass (AA); stories exist for compact, comfortable and wall density.
- **DoD:** Standard code DoD.

### T0-01 — Capture and curate real fixtures
- **Owner:** test agent (needs a person to run the capture against the lab) · **Depends on:** M0-06
- **Inputs:** `docs/TEST_PLAN.md` §3; lab instances listed in `TASK.md`.
- **Description:** A first capture already exists in `reference/captures/` (made with `tools/capture-vdcm.sh`); its findings are summarised in `docs/OPEN_QUESTIONS.md` §2. Convert it into fixtures, and have the operator re-run with `vdcm-capture` for anything missing (retry the `LinearTranscodeServices` list that returned `500` on the transcoder; capture a thumbnail response; capture with a "Rest user" account to compare with the guest `403` on `DecodeServices`). Also capture the packager device 203.0.113.103 and the decoder 192.0.2.100 (the latter with a "Rest user" account). Sanitize, and commit under `testdata/fixtures/26.1/{source-01,xcoder-03,source,xcoder-01,xcoder-02}`. Record answers to the "verify on a device" items of `docs/OPEN_QUESTIONS.md` §2 in `testdata/fixtures/FINDINGS.md` (token format and lifetime, `Link` header syntax, raise/clear representation, `generationTime` format, depth of embedded objects in list responses, `processingServiceId` meaning, `InputService.inputType` for SRT sources).
- **Acceptance criteria:** Three fixture sets with all endpoints of `API_SPEC.md` §7.3 (or a recorded error status); `FINDINGS.md` answers every listed item or marks it "not observable in the lab".
- **DoD:** Standard test DoD; no credentials, tokens or public addresses in committed files (a scan script is included and passes).

### T0-02 — Test harness
- **Owner:** test agent · **Depends on:** M0-04, M0-05
- **Inputs:** `docs/TEST_PLAN.md` §2.
- **Description:** Helpers in `test/harness`: start PostgreSQL and VictoriaMetrics with testcontainers, apply migrations, start the monitor in-process with a fake clock, start N simulator instances, golden-file comparison with an update flag, and a `waitFor` helper driven by the fake clock.
- **Acceptance criteria:** A sample integration test boots everything and tears down in under 30 s; helpers are documented with one example each.
- **DoD:** Standard test DoD.

---

## 6. M1 — Register and discover (MVP, part 1)

Parallel lanes: {M1-01 → M1-02 → M1-03}, {M1-04 → M1-05}, {M1-06 → M1-07}, {M1-08}, {M1-12 → M1-13}. Then M1-09 → M1-10 → M1-11.

### M1-01 — Adapter: HTTP session
- **Owner:** coder agent · **Depends on:** M0-05
- **Inputs:** `docs/API_SPEC.md` §7.1, §7.3 (rows `Probe`, `Login`), §7.4; `docs/ARCHITECTURE.md` §5.1; `testdata/fixtures/FINDINGS.md`.
- **Description:** `internal/adapter/vdcm/http`: per-vDCM client with TLS modes (`verify`, `pinned`, `insecure`), login via `POST /api/authenticate` `{login, password}`, token cache with refresh at 80 % of lifetime, single re-login on `401`, retry with jitter on `429`/`503`/connection errors honouring `Retry-After`, token-bucket rate limit (5/s, burst 10), per-call timeouts, response size cap, typed errors of §7.4. `Probe` calls `GET /State` without auth.
- **Acceptance criteria:** Unit tests with an `httptest` server cover: successful login and reuse of the token across calls; `401` → one re-login → success; `404` on authenticate → unauthenticated mode; `429` with `Retry-After`; pin mismatch → `ErrTLS`; rate limit enforced; no request is ever sent with a method other than GET except the login POST (allow-list test).
- **DoD:** Standard code DoD.

### M1-02 — Adapter: device info, status and capabilities
- **Owner:** coder agent · **Depends on:** M1-01
- **Inputs:** `docs/API_SPEC.md` §7.2, §7.3 (rows `Capabilities`, `DeviceInfo`, `NodeStatus`, `AppStatus`, `SlowFacts`), §7.5; fixtures.
- **Description:** DTOs with tolerant decoding (unknown fields kept in `Raw`, unknown enums → `Unknown`). Map to `DeviceInfo`, `NodeStatus`, `AppStatus`, `SlowFacts`, `Capabilities`. Interfaces include data ports, aliases and VLAN addresses.
- **Acceptance criteria:** Golden tests against all three fixture sets; a fixture with an added unknown field and an unknown enum value still decodes; capabilities are derived without reading the version string in callers.
- **DoD:** Standard code DoD.

### M1-03 — Adapter: inventory mapping and correlation keys
- **Owner:** coder agent · **Depends on:** M1-02
- **Inputs:** `docs/API_SPEC.md` §7.2, §7.3 (row `Inventory`), §8.1 (join rule for `metricTS`); `docs/ARCHITECTURE.md` §5.3, §7.2; fixtures.
- **Description:** Read the inventory endpoints and produce `Inventory{Entities, Edges}`: sources (all `inputType`s, type-specific settings), TS-backup groups, input services, descrambling, processing services with profiles, output services and their source link from v3 routings, output TSs, loop-through TSs, packagers with formats. Derive `Protocol`, `attrs.metricTS`, functional-block hints and the normalised `Keys[]` of ARCHITECTURE §7.2 for every endpoint and service-level entity. Fall back to v2 endpoints when `ComponentHandling` is `Managed`. Fetch items with `?full` only when list responses lack embedded detail. Fetch each list independently and record failures in `Inventory.Warnings`; when a processing list fails, reconstruct processing services from `ProcessingServices/BulkAlternates` and the routings' `processedService.sourceId`.
- **Acceptance criteria:** Golden inventory for each fixture set; entity counts equal the counts in the raw payloads; for `xcoder-03` the graph contains the chain source → input service → processing → profile → output service → output TS; keys for SRT listener sources contain one key per interface IP; placeholder channel IDs produce no key; with the captured `500` on `LinearTranscodeServices` (transcoder capture) the three processing services are still present, built from `BulkAlternates`, and the snapshot carries a warning; XGRESS sources carry their `sourceIp` as the sender attribute; for the packager capture (203.0.113.103) the graph contains 4 ABR services with their profiles, each profile's output service and SPTS, and 5 packagers linked to those SPTSs through `ats[].outputTSId`.
- **DoD:** Standard code DoD; a table in the package README lists every vDCM field read.

### M1-04 — Simulator v1: REST surface
- **Owner:** coder agent · **Depends on:** M0-05
- **Inputs:** `docs/TEST_PLAN.md` §4; `docs/API_SPEC.md` §7.3; fixtures.
- **Description:** `vdcm-sim` loads a scenario file and serves, per simulated vDCM on its own port set: `/State`, `/api/authenticate` (token with 10-minute expiry, `401` afterwards), `/api/RestConfig`, and every GET endpoint of §7.3 with payloads generated from the scenario model using the adapter's DTO structs. A control API on a separate port lists instances. Self-signed TLS.
- **Acceptance criteria:** `vdcm-capture` against a simulated instance yields a complete fixture set; payload shapes match real fixtures (verified in T1-02); expired tokens are rejected.
- **DoD:** Standard code DoD.

### M1-05 — Simulator v1: metrics endpoints
- **Owner:** coder agent · **Depends on:** M1-04
- **Inputs:** `docs/TEST_PLAN.md` §4.3; `reference/service-metrics-9123.html`, `reference/vdcm-app-metrics-9103`; `docs/API_SPEC.md` §8.
- **Description:** Serve `:9123/` and `:9103/metrics` per simulated vDCM in Prometheus text format with the families, label sets and `HELP`/`TYPE` lines of the reference dumps, generated from the same scenario model as REST (same TS addresses, service IDs, names). Counters increase monotonically with simulated time.
- **Acceptance criteria:** Output parses with `expfmt`; family and label names are a subset of those in the reference dumps (test compares); values are consistent with REST (a source configured at 11 Mb/s reports that bitrate).
- **DoD:** Standard code DoD.

### M1-06 — Secret encryption and credential store
- **Owner:** coder agent · **Depends on:** M0-04
- **Inputs:** `docs/ARCHITECTURE.md` §11.
- **Description:** `internal/platform/crypto`: AES-256-GCM envelope encryption with a master key from file or environment, key ID stored with each record, re-wrap command for rotation. Store and load `vdcm_credential` rows; secrets are never logged or serialised to JSON (type with redacting `String()` and `MarshalJSON`).
- **Acceptance criteria:** Round-trip test; tampered ciphertext fails; rotating the master key keeps credentials readable; a test asserts the secret type prints as `***`.
- **DoD:** Standard code DoD.

### M1-07 — vDCM registry API and connection test
- **Owner:** coder agent · **Depends on:** M0-03, M1-01, M1-02, M1-06, M1-08
- **Inputs:** `docs/API_SPEC.md` §3.5 (vDCM rows); `docs/UI_DESIGN.md` §4.6.
- **Description:** Implement `/vdcms` CRUD, `/vdcms/test`, `/vdcms/{id}/test`, `/vdcms/{id}/discover`. The test endpoint returns REST login result and account group, both metrics endpoints, device name, version and certificate fingerprint. Duplicate detection on host and port and on `nodeUUID`. Soft delete.
- **Acceptance criteria:** API tests against the simulator: create, test, update without re-sending the password keeps it, password never appears in any response or log; duplicate is `409`; host validation rejects non-host input.
- **DoD:** Standard code DoD.

### M1-08 — Local authentication, sessions, RBAC, audit log
- **Owner:** coder agent · **Depends on:** M0-03, M0-04
- **Inputs:** `docs/API_SPEC.md` §1, §3.1; `docs/ARCHITECTURE.md` §11; `docs/UI_DESIGN.md` §2.2.
- **Description:** Local users with Argon2id, server-side sessions with secure cookies, CSRF token, middleware enforcing `x-min-role` from the contract, bootstrap admin from environment on first start, `audit_log` writer for every mutating request (actor, action, target, before, after with secrets masked).
- **Acceptance criteria:** A generated test walks every operation in the contract with each role and expects `403` below the minimum role; login throttling after 5 failures; audit rows exist for create, update and delete of a vDCM.
- **DoD:** Standard code DoD.

### M1-09 — Collector supervisor and scheduler
- **Owner:** coder agent · **Depends on:** M1-01, M0-05
- **Inputs:** `docs/ARCHITECTURE.md` §5.2, §10.1.
- **Description:** One supervisor per enabled vDCM running named loops with interval, jitter, timeout, exponential back-off to 60 s and a circuit breaker. Loops are registered by other tasks through an interface (`Loop{Name, Interval, Run}`). Reachability state per interface (REST, service metrics, host metrics) is tracked and published. Ownership uses a `Leaser` interface with a single-replica implementation (the Postgres one arrives in M7-02). Reacts to registry changes without restart.
- **Acceptance criteria:** With a fake clock: loops fire at their interval with jitter; a failing loop backs off and recovers; a vDCM that hangs does not delay others (test with 50 simulated devices, one black-holed); disabling a vDCM stops its loops.
- **DoD:** Standard code DoD; loop durations and errors are exported as self-metrics.

### M1-10 — Discovery sync
- **Owner:** coder agent · **Depends on:** M1-03, M1-09, M0-04
- **Inputs:** `docs/ARCHITECTURE.md` §5.3.
- **Description:** Inventory loop (5 min and on trigger). Upsert `entity`, `entity_edge`, `correlation_key`, `vdcm_interface` by `(vdcm_id, kind, native_id)`; soft-delete after two consecutive successful discoveries without the entity; never delete on failed or partial discovery; write `config_change` events with a field diff; store raw JSON. Implement the triggers (service count change, unknown reference, manual, return from unreachable) with a 30 s debounce. Update `vdcm` device fields.
- **Acceptance criteria:** Scenario test: add a service in the simulator → entity appears and a `config_change` event is written; remove it → soft-deleted after the second discovery; a discovery that fails half-way changes nothing; unchanged inventory writes no rows.
- **DoD:** Standard code DoD.

### M1-11 — Service builder v1 (single-device services)
- **Owner:** coder agent · **Depends on:** M1-10
- **Inputs:** `docs/ARCHITECTURE.md` §7.3 (steps 6–8), §7.5, §5.3 (functional blocks).
- **Description:** Build logical services as connected components of the service-level graph using in-device edges only (cross-device edges are added in M4). Assign stable identity by anchor key, display name by the documented order, `functions[]`, and a single-hop `service_path`. Retire services whose members are all removed. This package is the home of the later correlation engine; keep the component and identity code independent of how edges are produced.
- **Acceptance criteria:** For fixture `xcoder-03`: one service per programme with function `transcode`; for the packager capture (`xcoder-01`): services with functions `transcode`, `abr` and the packaging formats present; for the decoder capture (`xcoder-02`), which has no output services at all: one service with function `decode` whose delivery point is the decode output `SDI1`; an MPTS with N routed services yields N services, not one; re-running with unchanged input changes nothing; renaming an output service keeps the service ID.
- **DoD:** Standard code DoD.

### M1-12 — UI shell
- **Owner:** coder agent · **Depends on:** M0-03, M0-07
- **Inputs:** `docs/UI_DESIGN.md` §2, §5.
- **Description:** Application frame: left rail, top bar with search placeholder and live indicator, routing (TanStack Router) for all top-level pages as placeholders, login page, session handling, generated API client with TanStack Query, error and empty states, role-aware navigation, user preferences (density, theme, time zone).
- **Acceptance criteria:** Login and logout work against the backend; unauthorised routes redirect; navigation reflects the role; preferences persist.
- **DoD:** Standard code DoD.

### M1-13 — UI: vDCM registry
- **Owner:** coder agent · **Depends on:** M1-12, M1-07
- **Inputs:** `docs/UI_DESIGN.md` §4.5 (list), §4.6 (Add vDCM).
- **Description:** vDCM list with reachability per interface, add and edit dialog with "Test connection" and fingerprint display, delete with confirmation, a basic vDCM detail page with discovered entities and a "Rediscover" button with progress.
- **Acceptance criteria:** A user can register a simulated vDCM, see the test result, save, and watch discovery complete; passwords are never pre-filled on edit.
- **DoD:** Standard code DoD.

### T1-01 — Adapter contract tests
- **Owner:** test agent · **Depends on:** M1-03, T0-01
- **Inputs:** `docs/TEST_PLAN.md` §5.1; fixtures.
- **Description:** Table-driven tests that replay every fixture set through the adapter with a fixture-serving HTTP stub and compare normalised output with reviewed golden files. Add mutation cases: missing optional blocks, unknown enum values, `Managed` component handling, lists with ID-only embedded objects.
- **Acceptance criteria:** All fixture sets pass; each mutation has a test; the request allow-list test covers every adapter method.
- **DoD:** Standard test DoD.

### T1-02 — Simulator conformance
- **Owner:** test agent · **Depends on:** M1-05, T0-01
- **Inputs:** `docs/TEST_PLAN.md` §4.6.
- **Description:** Compare simulator output with real fixtures structurally: same JSON key sets and types per endpoint (allowing value differences), same metric families, label names and types. Report differences as a diff.
- **Acceptance criteria:** No structural difference for the endpoints the adapter reads; a deliberate extra field in the simulator makes the test fail.
- **DoD:** Standard test DoD.

### T1-03 — Integration: register and discover
- **Owner:** test agent · **Depends on:** M1-11, M1-07, T0-02
- **Inputs:** `docs/TEST_PLAN.md` §5.2 (cases INT-01 to INT-06).
- **Description:** Boot the monitor with three simulated vDCMs. Cover registration, bad credentials, TLS pin mismatch, discovery, service add and remove, vDCM unreachable and back.
- **Acceptance criteria:** Cases INT-01 to INT-06 pass.
- **DoD:** Standard test DoD.

---

## 7. M2 — Alarms and overview (MVP complete)

Parallel lanes: {M2-01 → M2-03 → M2-04 → M2-05}, {M2-02}, {M2-07 → M2-08 → M2-09}, {M2-13}, UI {M2-10, M2-11, M2-12} after M2-08.

### M2-01 — Adapter: alarms and alarm settings
- **Owner:** coder agent · **Depends on:** M1-01
- **Inputs:** `docs/API_SPEC.md` §7.2 (`RawAlarm`, `AlarmCursor`, `AlarmPage`, `AlarmSettings`), §7.3; `testdata/fixtures/FINDINGS.md`; `docs/ARCHITECTURE.md` §1 (facts 5, 6, 12).
- **Description:** `AlarmsSince` (poll `?count=0&latest=n`, follow the `Link` header, detect number wrap at 32767 and cursor loss → `Gap`), `OpenAlarms` (`?type=open`), `AlarmSettings` (three scopes plus Xgress options). Parse `measureDetail` (`key=value=;` with repeated keys) into a multimap; parse `subject`; keep the raw device time string.
- **Acceptance criteria:** Golden tests on fixtures; parser handles repeated `Cause`, empty values and values containing `=`; wrap-around and gap are detected in unit tests; first call never returns history older than the seed point.
- **DoD:** Standard code DoD.

### M2-02 — Metric scraper and observation extraction
- **Owner:** coder agent · **Depends on:** M1-09
- **Inputs:** `docs/API_SPEC.md` §8.2; `reference/` dumps; `docs/ARCHITECTURE.md` §5.2.
- **Description:** `ScrapeService` and `ScrapeHost` with `expfmt` (gzip when offered). Extract the observations of §8.2 into typed structs. Register the two scrape loops. Emit observation *changes* against the previous snapshot plus a full snapshot every 5 minutes. Derive device time-zone offset and clock skew. Expose the parsed families to a `Sink` interface (the remote-write sink arrives in M3-01).
- **Acceptance criteria:** Parsing the three reference-style dumps yields the expected status observations (golden); label values containing spaces, quotes and `}` parse correctly; an unchanged scrape produces no change observations.
- **DoD:** Standard code DoD.

### M2-03 — Alarm ingestion, identity and reconciliation
- **Owner:** coder agent · **Depends on:** M2-01, M2-02, M0-04
- **Inputs:** `docs/ARCHITECTURE.md` §8.1, §10.3 (start-up rule).
- **Description:** Alarm loops (cursor 5 s, open set 60 s and after `Gap`). Merge the three sources into `alarm` rows keyed by identity key; write `alarm_event` rows with their source; convert device time with the derived offset; clear by explicit clear event, or by absence in two consecutive open sets (`clearInferred`); keep alarm state from the metric when REST is down. On start-up mark state unverified until one reconcile per reachable vDCM.
- **Acceptance criteria:** Unit tests: the same alarm seen through all three sources is one row; history replay after restart creates no events; number wrap is handled; gap → resync from open set without duplicate raises; REST down + metric shows a new alarm → alarm opens.
- **DoD:** Standard code DoD.

### M2-04 — Alarm binding
- **Owner:** coder agent · **Depends on:** M2-03, M1-10
- **Inputs:** `docs/ARCHITECTURE.md` §8.2 (binding order); fixtures (alarm samples in `reference/` dumps and in `docs/OPEN_QUESTIONS.md` appendix).
- **Description:** Resolve each alarm to an `entity_id`: first by `sw_ref` built from `identification` (`boardNr-portNr-tsRef-subID1-`, see ARCHITECTURE §8.2), then, for alarms without `identification` or without a match, by TS + service ID, TS only, `usertag`/profile/PID, board and port, in that order; direction from policy and from which side owns the address. Re-bind when inventory changes. Unbound alarms attach to the vDCM and are flagged.
- **Acceptance criteria:** Every alarm in the captured open sets and history pages (`reference/captures/*/api_v2_AlarmHistory_*.json`) binds by `sw_ref` to an entity of the same capture (for example PID Error with `portNr 65532, tsRef 6` → source `1-65532-6--`; Streaming Error with `tsRef 18` → loop-through output `1-0-18--`; PTS Discontinuity with `boardNr 2, portNr 65534` → a processing service). Table tests for the fallback path built from the metric-only samples: "Service loss at output … TS 233.31.1.8:50000, Service 1" binds to that output service; "PID Error … TS 0.0.0.0:25004" binds to the local source with `metricTS` `:25004`; "Audio Input Loss … UserTag Soccer, Service 1, PID 201" binds to the processing service named Soccer; "Licensing Warning, Board 0" binds to the vDCM.
- **DoD:** Standard code DoD.

### M2-05 — Alarm policy v1 and health state v1
- **Owner:** coder agent · **Depends on:** M2-04, M1-11
- **Inputs:** `docs/ARCHITECTURE.md` §8.2 (policy table), §8.5.
- **Description:** Seed `alarm_policy` with the default table. Compute effective severity and category per alarm. Compute service and vDCM health (`OK`, `WARNING`, `ALARM`, `UNKNOWN`) from open alarms bound to their members and from data freshness; write `state_interval` rows on change. Impact and roll-up arrive in M5; in this task every bound, service-affecting alarm counts with impact `service`.
- **Acceptance criteria:** Unit tests for the mapping table including unmapped names; a service with a `major` service-affecting alarm is `ALARM`, with only `minor` is `WARNING`; stale data → `UNKNOWN`; `state_interval` has no gaps or overlaps.
- **DoD:** Standard code DoD.

### M2-06 — Monitor alarms v1
- **Owner:** coder agent · **Depends on:** M2-05, M1-09
- **Inputs:** `docs/ARCHITECTURE.md` §9, §10.3; `docs/API_SPEC.md` §7.4.
- **Description:** Raise and clear status-derived alarms from the gauges (`Input_TSLoss`, `Input_Svc_Loss`, `Output_TSLoss`, `Output_Svc_Loss` → `ts_loss`, `service_loss`, `output_ts_loss`, `output_service_loss`), merged with a vDCM `loss` alarm on the same entity when one exists (ARCHITECTURE §8.2). Raise and clear monitor-origin alarms: `discovery_partial`, `vdcm_unreachable`, `vdcm_auth_failed`, `vdcm_tls_changed`, `vdcm_not_ready` (`/State`), `metrics_stale` (per endpoint), `node_operational_failure`, `app_operational_failure`, `adapter_mismatch`. When a vDCM is unreachable its services become `UNKNOWN`, not `ALARM`.
- **Acceptance criteria:** Scenario tests for each alarm with raise and clear; a partial outage (REST down, metrics up) yields vDCM `WARNING` and keeps service states; with `TS Loss` northbound-disabled in the simulator, an input loss still produces exactly one `ts_loss` alarm, and with it enabled still exactly one (merged).
- **DoD:** Standard code DoD.

### M2-07 — Outbox, in-process bus and API read model
- **Owner:** coder agent · **Depends on:** M0-04, M0-05
- **Inputs:** `docs/ARCHITECTURE.md` §10.2; `docs/TECH_DECISIONS.md` §3.7.
- **Description:** `internal/bus` interfaces `Publisher`/`Subscriber` with an in-process implementation and an outbox table writer used inside transactions. A read model in the `api` role (services, health, open alarms, counters) built at start from PostgreSQL and kept current from the bus.
- **Acceptance criteria:** Events published in a transaction are delivered exactly once in order within one process; the read model equals a fresh database query after 10,000 random events (property test).
- **DoD:** Standard code DoD.

### M2-08 — Overview, services and alarms endpoints
- **Owner:** coder agent · **Depends on:** M2-05, M2-07, M0-03
- **Inputs:** `docs/API_SPEC.md` §3.2, §3.3 (`/services`, `/services/{id}`, `/issues`), §3.4 (`/alarms`).
- **Description:** Implement the endpoints from the read model and PostgreSQL with filters, sorting and cursor pagination. Overview ordering per `UI_DESIGN.md` §4.1 (root-cause grouping is added in M5-03; until then each service is its own group).
- **Acceptance criteria:** Contract tests for every parameter; overview responds in under 50 ms with 10,000 services in the read model (benchmark test).
- **DoD:** Standard code DoD.

### M2-09 — WebSocket hub
- **Owner:** coder agent · **Depends on:** M2-07
- **Inputs:** `docs/API_SPEC.md` §4.
- **Description:** `/api/v1/ws` with subscribe, unsubscribe, resume by `seq`, ping, per-topic filtering, slow-client protection (drop and `resync`), authentication and role checks. Topics for M2: `overview`, `services`, `service`, `vdcms`, `vdcm`, `jobs`.
- **Acceptance criteria:** Tests: subscribe and receive deltas; reconnect with `resume` replays missed events; a client that stops reading is disconnected without affecting others.
- **DoD:** Standard code DoD.

### M2-10 — UI: Overview page
- **Owner:** coder agent · **Depends on:** M2-08, M2-09, M1-12
- **Inputs:** `docs/UI_DESIGN.md` §4.1, §5.
- **Description:** Counter tiles as filters, unhealthy list with the documented columns and ordering, activity feed, live updates patched from the WebSocket, stale and reconnect states, empty state, URL-synchronised filters, wall mode (`?wall=1`).
- **Acceptance criteria:** With the simulator: injecting an alarm changes counters and list within 2 s without reload; killing the socket shows the stale banner; clicking a row opens the service.
- **DoD:** Standard code DoD.

### M2-11 — UI: Services list and basic service detail
- **Owner:** coder agent · **Depends on:** M2-08, M1-12
- **Inputs:** `docs/UI_DESIGN.md` §4.2, §4.3 (header, Issues tab, Configuration tab).
- **Description:** Virtualised services table with filters, saved column choices and CSV export. Service detail with header, Issues tab and Configuration tab. Other tabs are placeholders filled by later tasks.
- **Acceptance criteria:** 10,000 rows scroll smoothly (measured: under 16 ms per frame on the reference laptop profile in Playwright trace); filters round-trip through the URL.
- **DoD:** Standard code DoD.

### M2-12 — UI: Alarms page (raw alarms)
- **Owner:** coder agent · **Depends on:** M2-08, M1-12
- **Inputs:** `docs/UI_DESIGN.md` §4.4.
- **Description:** Raw alarm table with filters, detail drawer showing parsed detail, raw payload and event history, link to the bound entity and service. The Incidents mode is added in M5-07.
- **Acceptance criteria:** Unbound alarms are filterable; the drawer shows all three sources of an alarm's events.
- **DoD:** Standard code DoD.

### M2-13 — Simulator v2: alarms and state changes
- **Owner:** coder agent · **Depends on:** M1-05
- **Inputs:** `docs/TEST_PLAN.md` §4.4, §4.5.
- **Description:** Control API and scenario timeline to raise and clear alarms (reflected consistently in AlarmHistory with numbering and wrap, the open set, `alarms_active_gauge`, `alarm_history_total`, status gauges and bitrates), to make an instance unreachable, slow, `NotReady`, or returning `429`/`503`, and to add or remove services. Fault primitives: `input_loss`, `service_loss`, `cc_errors`, `pid_error`, `output_loss`.
- **Acceptance criteria:** Each primitive produces mutually consistent REST and metric output (test compares the three alarm views); history numbering wraps at 32767 when fast-forwarded.
- **DoD:** Standard code DoD.

### T2-01 — Alarm ingestion test suite
- **Owner:** test agent · **Depends on:** M2-03, M2-04, M2-13
- **Inputs:** `docs/TEST_PLAN.md` §5.3 (cases ALM-01 to ALM-14).
- **Description:** Implement the listed cases, including the replay-storm regression (a 500-message history page polled repeatedly must create zero new alarms).
- **Acceptance criteria:** ALM-01 to ALM-14 pass.
- **DoD:** Standard test DoD.

### T2-02 — End-to-end MVP flow
- **Owner:** test agent · **Depends on:** M2-10, M2-11, M2-12, M1-13
- **Inputs:** `docs/TEST_PLAN.md` §6 (E2E-01 to E2E-04).
- **Description:** Playwright against Compose with the simulator: log in, register a vDCM, wait for discovery, inject `input_loss`, see the overview change live, open the service, see the issue, clear the fault, see it return to OK.
- **Acceptance criteria:** E2E-01 to E2E-04 pass in CI with video and trace kept on failure.
- **DoD:** Standard test DoD.

### T2-03 — MVP validation against real vDCMs
- **Owner:** test agent (needs lab access through an operator-supplied session) · **Depends on:** M2-06
- **Inputs:** `docs/TEST_PLAN.md` §8 (REAL-01 to REAL-06).
- **Description:** Run the monitor read-only against the three lab instances for one hour. Compare discovered entity counts with the vDCM GUI, open alarms with `?type=open`, and service counts with `vdcm_service_count_gauge`. Record request rate per vDCM.
- **Acceptance criteria:** REAL-01 to REAL-06 recorded as pass or as issues; zero non-GET requests other than login in the collector's request log.
- **DoD:** Standard test DoD.

---

## 8. M3 — Metrics and health

Parallel lanes: {M3-01 → M3-02 → M3-04}, {M3-03 → M3-05}, {M3-06}, {M3-07}, {M3-08}.

### M3-01 — Remote write, family filter and buffering
- **Owner:** coder agent · **Depends on:** M2-02
- **Inputs:** `docs/TECH_DECISIONS.md` §3.1, §3.2, §5; `docs/ARCHITECTURE.md` §5.2.
- **Description:** `internal/tsdb` sink: add labels `vdcm_id` and `source`, drop the families listed in TECH_DECISIONS §5, aggregate per-CPU families to per-mode totals, batch and send with Prometheus remote-write (snappy) to one or two VictoriaMetrics URLs, bounded in-memory buffer (10 minutes) with drop-oldest and a self-metric for drops.
- **Acceptance criteria:** Integration test: scraped samples are queryable in VictoriaMetrics with the added labels; with the store down, alarm processing continues and the buffer bound holds; kept series per simulated service is within the sizing estimate.
- **DoD:** Standard code DoD.

### M3-02 — Metrics mapping and query service
- **Owner:** coder agent · **Depends on:** M3-01, M1-10
- **Inputs:** `docs/API_SPEC.md` §3.8, §8.1.
- **Description:** `metrics.yaml` with the groups of §8.1. Query service that resolves a subject (service, entity, vDCM) to label matchers through the inventory (`metricTS`, `service_id`, `usertag`, `host_id`), runs range queries, converts counters to rates, down-samples to `maxPoints`, attaches incident annotations, and returns `partial` on store errors. Implement `/metrics/catalogue`, `/metrics/query`, `/services/{id}/metrics`, `/vdcms/{id}/metrics`.
- **Acceptance criteria:** For the simulated chain, querying `input.ts_bitrate` for a service returns one series per input endpoint with correct labels; a derived metric (`srt.retransmit_rate`) matches a hand-computed value; store down → `partial: true`, HTTP 200.
- **DoD:** Standard code DoD.

### M3-03 — vDCM health: host, interfaces, processes
- **Owner:** coder agent · **Depends on:** M2-02
- **Inputs:** `docs/API_SPEC.md` §3.5 (`/vdcms/{id}/health`, `/interfaces`, `/processes`), §8.2; `docs/ARCHITECTURE.md` §9 (host rows).
- **Description:** Maintain a current-state summary per vDCM from host observations: CPU by mode, memory, load, disks, temperatures, time sync, interface state and counters, bond state, process table with restart detection (count dropping to 0 or process start time changing), reboot detection, licences from `SlowFacts`. Implement the three endpoints.
- **Acceptance criteria:** Golden test on the reference host dump (bond0 with two active members, `enp1s0f1` down, 26 process groups); a simulated process restart is reported with its time.
- **DoD:** Standard code DoD.

### M3-04 — UI: charts and service Metrics tab
- **Owner:** coder agent · **Depends on:** M3-02, M2-11
- **Inputs:** `docs/UI_DESIGN.md` §3.5, §4.3 (Metrics tab).
- **Description:** `MetricChart` on uPlot with shared cursor, unit-aware axes, incident shading, range selector and zoom. Metrics tab grouped per hop in path order; protocol groups shown only where present; per-profile lines for ABR.
- **Acceptance criteria:** 20 charts with 10 series each over 24 h render in under 1 s after data arrives; hovering one chart moves the cursor on all; missing data shows gaps, never interpolated lines.
- **DoD:** Standard code DoD.

### M3-05 — UI: vDCM detail
- **Owner:** coder agent · **Depends on:** M3-03, M3-02, M1-13
- **Inputs:** `docs/UI_DESIGN.md` §4.5.
- **Description:** Tabs Health, Services, Alarms, Interfaces, Processes, Licences with history charts and "Jump to incident".
- **Acceptance criteria:** A past interval can be selected and all charts follow; interface and process tables update live.
- **DoD:** Standard code DoD.

### M3-06 — Redundancy loop and failover events
- **Owner:** coder agent · **Depends on:** M1-10, M2-02
- **Inputs:** `docs/API_SPEC.md` §7.3 (row `Redundancy`); `docs/ARCHITECTURE.md` §7.4.
- **Description:** Poll `Redundancy` every 15 s; update `entity_edge.active` for TS-backup, alternate and backup edges and the node activation state; cross-check with `Input_InBackup` and `Output_InBackup` observations; write `failover` and `switch_back` events with from-leg and to-leg; implement `/services/{id}/redundancy`.
- **Acceptance criteria:** Simulated TS-backup switch → edge activity flips, one `failover` event, endpoint shows the active leg and time; switch back → `switch_back`; disagreement between REST and metric is logged and resolved in favour of the newer observation.
- **DoD:** Standard code DoD.

### M3-07 — Application, processing and packager status
- **Owner:** coder agent · **Depends on:** M1-09, M2-05
- **Inputs:** `docs/API_SPEC.md` §7.3 (rows `AppStatus`, `ProcessingStatus`); `docs/ARCHITECTURE.md` §5.2.
- **Description:** Loops for app status and for per-processing-service and per-packager status (spread across the interval within the rate limit). Turn `inputPresent=false`, `serviceLoss`, `processingActive=false`, port `activeLinkLoss`, CA proxy disconnects, packager `publish` not enabled and `vdcm_packager_status_gauge{type="Pkg_Alarmed"}` = 1 (joined to the packager by `group_id`) into monitor alarms bound to the right entity.
- **Acceptance criteria:** Scenario tests for each condition with raise and clear; 200 processing services on one simulated vDCM stay under the request budget.
- **DoD:** Standard code DoD.

### M3-08 — Timeline API and UI
- **Owner:** coder agent · **Depends on:** M2-08, M3-06
- **Inputs:** `docs/API_SPEC.md` §3.3 (`/timeline`); `docs/UI_DESIGN.md` §4.3 (Timeline tab).
- **Description:** Merge `state_interval`, `alarm_event`, `event` for a service into one filterable timeline endpoint. `AlarmTimeline` component with swim lanes and click-to-set-cursor shared with the Metrics tab.
- **Acceptance criteria:** Filters by kind, severity, entity and text work; 10,000 timeline items in the range are paged without freezing the UI.
- **DoD:** Standard code DoD.

### T3-01 — Metrics pipeline tests
- **Owner:** test agent · **Depends on:** M3-02, M3-03
- **Inputs:** `docs/TEST_PLAN.md` §5.4 (MET-01 to MET-08).
- **Description:** Implement the listed cases as integration tests with the harness: simulator → collector → VictoriaMetrics → metrics query API, plus the host-health golden test and the catalogue check against the reference dumps.
- **Acceptance criteria:** MET-01 to MET-08 pass, including the check that every family named in `API_SPEC.md` §8.1 exists in the reference dumps or is marked "not in lab data".
- **DoD:** Standard test DoD.

---

## 9. M4 — Correlation and paths

Parallel lanes: {M4-01}, {M4-02 → M4-03 → M4-04}, {M4-07}; then M4-05, M4-06 → M4-08.

### M4-01 — HA groups
- **Owner:** coder agent · **Depends on:** M1-07
- **Inputs:** `docs/API_SPEC.md` §3.5 (HA rows); `docs/ARCHITECTURE.md` §7.4, §7.6.
- **Description:** `ha_group` CRUD (pair, pool), member roles, activation state from `NodeStatus`, spare count for pools, and suggestions: pairs detected from `backup.role` with `heartbeat` or `settingsSync` peer IP matching another registered vDCM, and pairs suggested when two vDCMs share at least 80 % of their output keys.
- **Acceptance criteria:** Fixtures `source-01` and `source` produce a suggestion (39 of 39 shared outputs); a pool reports spares correctly as members go inactive or unreachable. (Superseded 2026-11-14: shared outputs alone no longer produce a suggestion, see DESIGN_HA_SINGLE_PLACE.md section 10; with a declared or reported pair they are evidence.)
- **DoD:** Standard code DoD.

### M4-02 — Correlation rules and key normalisation
- **Owner:** coder agent · **Depends on:** M1-10
- **Inputs:** `docs/ARCHITECTURE.md` §7.1, §7.2; `docs/API_SPEC.md` §3.6 (rules).
- **Description:** `correlation_rule` storage with defaults (Channel ID, Sync ID, protocol keys in that order), per-rule normalisation (case, trim, regex extract), placeholder list, non-identifying key detection (key on more than 8 endpoints), FQDN resolution cache. Recompute `correlation_key` rows when rules change.
- **Acceptance criteria:** Unit tests per key type using fixture entities; `content_name` is ignored; a regex rule extracts a channel code from a name; changing a rule re-keys only affected entities.
- **DoD:** Standard code DoD.

### M4-03 — Correlation engine: links
- **Owner:** coder agent · **Depends on:** M4-02, M4-01
- **Inputs:** `docs/ARCHITECTURE.md` §7.3 (steps 1–3).
- **Description:** Incremental link computation: match input endpoints to output endpoints on other vDCMs by key in rule order, score, resolve candidates (single → `auto`; same HA group → all as legs; unrelated → `ambiguous` with a provisional best), honour `pinned` and `rejected`. Persist to `link`, emit `correlation_change` events.
- **Acceptance criteria:** Table tests: multicast chain; SRT caller→listener and listener←caller; unicast UDP via interface alias; two candidates in one HA pair → two leg links; two unrelated candidates → ambiguous; conflicting Channel IDs lower the score below a protocol-only match; a full run over 200 vDCMs / 10,000 services completes in under 1 s (benchmark).
- **DoD:** Standard code DoD.

### M4-04 — Correlation engine: services across devices
- **Owner:** coder agent · **Depends on:** M4-03, M1-11
- **Inputs:** `docs/ARCHITECTURE.md` §7.3 (steps 4–7), §7.5, guard rails.
- **Description:** Extend the service builder: service matching inside linked streams (SID, then name), twin edges within HA groups (Sync ID, Channel ID, shared input key + SID), connected components, stable identity with merge and split handling, guard rails for oversized components, overrides `same_service` and `never_merge`.
- **Acceptance criteria:** Tests for the three examples of ARCHITECTURE §7.6; an MPTS link with 10 services yields 10 services; adding the downstream vDCM later merges into the existing service ID (history kept); a split logs events on both services.
- **DoD:** Standard code DoD.

### M4-05 — Correlation API: review queue, overrides, dry run
- **Owner:** coder agent · **Depends on:** M4-04
- **Inputs:** `docs/API_SPEC.md` §3.6.
- **Description:** Endpoints for rules, links (pin, reject, reset), review queue with explanations and suggestions, overrides, non-identifying keys list, and dry run (compute the effect of proposed rules on a copy of the graph, return merge, split and path-change counts with samples).
- **Acceptance criteria:** Pinning a candidate rebuilds the affected path within one engine cycle; dry run never changes stored state (verified by row checksums).
- **DoD:** Standard code DoD.

### M4-06 — Path builder and path API
- **Owner:** coder agent · **Depends on:** M4-04, M3-06
- **Inputs:** `docs/ARCHITECTURE.md` §5.5, §6.2 (path example), §7.3 (step 8); `docs/API_SPEC.md` §2 (`ServicePath`), §3.3 (`/path`).
- **Description:** Pure function from members, links, edge activity and health to the path model: stages, hops per vDCM, legs, active markers, inputs, blocks and outputs per hop, edges with protocol, label and bitrate, root-cause and affected markers (filled by M5-03; until then from alarm presence). Store versions; serve current and historical paths; publish `path.updated`.
- **Acceptance criteria:** Golden paths for the scenarios chain, pair, pool take-over, ambiguous and partial; identical input produces an identical version (no churn); `?at=` returns the version valid at that time.
- **DoD:** Standard code DoD.

### M4-07 — Simulator v3: multi-device scenarios
- **Owner:** coder agent · **Depends on:** M2-13
- **Inputs:** `docs/TEST_PLAN.md` §4.2, §4.5 (scenarios S-CHAIN, S-PAIR, S-POOL, S-AMBIG, S-MPTS, S-ABR).
- **Description:** Scenario language for several vDCMs with streams flowing between them: an output's state and bitrate propagate to the linked input of the next instance, including loss propagation and downstream alarms with realistic delays; 1:1 pair behaviour (activation state, `streaming: Auto`, Sync IDs); N:1 take-over (`isMainPeer`, configuration appearing on the backup); TS-backup and service-backup switching with revert modes.
- **Acceptance criteria:** In S-CHAIN, `input_loss` at the first device produces consequential alarms at the second and third within the configured delays; in S-PAIR a main failure flips activation and outputs; fixtures captured from the simulator pass T1-02.
- **DoD:** Standard code DoD; each scenario documented in `sim/scenarios/README.md`.

### M4-08 — UI: path diagram, redundancy, functions, correlation admin
- **Owner:** coder agent · **Depends on:** M4-06, M4-05, M4-01
- **Inputs:** `docs/UI_DESIGN.md` §4.3 (path rules, Redundancy, Functions tabs), §4.5 (HA groups), §4.7.
- **Description:** `PathDiagram` with React Flow and ELK layout following the diagram rules (hop cards, stacked legs, active vs standby styling, root-cause and affected styling, edge labels, selection filtering the tabs, "Path as text"). Redundancy and Functions tabs. HA groups page with suggestions. Correlation review queue and rule editor with dry run.
- **Acceptance criteria:** The five golden paths render without overlap at 1920×1080; selecting a block filters Issues and Metrics; the text alternative lists the same hops in order; accepting an HA suggestion resolves the related ambiguous items.
- **DoD:** Standard code DoD.

### T4-01 — Correlation test suite
- **Owner:** test agent · **Depends on:** M4-04
- **Inputs:** `docs/TEST_PLAN.md` §5.5 (COR-01 to COR-20).
- **Description:** Implement the listed cases as table-driven tests on inventories built with the scenario builder (no network), plus the property tests named in that section. Each case asserts links (status, confidence), services (membership, identity) and review-queue content.
- **Acceptance criteria:** COR-01 to COR-20 pass; a property test shows correlation is order-independent (shuffled discovery order gives the same services).
- **DoD:** Standard test DoD.

### T4-02 — Path scenario and end-to-end tests
- **Owner:** test agent · **Depends on:** M4-08, M4-07
- **Inputs:** `docs/TEST_PLAN.md` §5.6 (PATH-01 to PATH-08), §6 (E2E-05, E2E-06).
- **Description:** Scenario tests that run S-CHAIN, S-PAIR, S-ABR and S-AMBIG through the full monitor and compare `GET /services/{id}/path` with golden paths; Playwright tests for the two UI flows, with visual snapshots of the five golden path diagrams.
- **Acceptance criteria:** Listed cases pass, including "follow a service path" and "fix an ambiguous path" flows.
- **DoD:** Standard test DoD.

---

## 10. M5 — Alarm intelligence

Parallel lanes: {M5-01}, {M5-02 → M5-03}, {M5-04}, {M5-05}, {M5-06}; then UI {M5-07, M5-08}.

### M5-01 — Soak and flap state machine
- **Owner:** coder agent · **Depends on:** M2-05
- **Inputs:** `docs/ARCHITECTURE.md` §8.3.
- **Description:** Per-alarm state machine `soaking → open → clearing → cleared` with `flapping`, driven by the injected clock, with per-policy raise and clear soak and global flap parameters. Health and outbound events use only `open`, `flapping` and `clearing` alarms.
- **Acceptance criteria:** Table tests for timing edges; an alarm toggling every 40 s enters `flapping` after the fifth transition, stays open, and leaves after 5 quiet minutes; a blip shorter than the raise soak produces no open alarm but is recorded in `alarm_event`.
- **DoD:** Standard code DoD.

### M5-02 — Impact evaluation and protected state
- **Owner:** coder agent · **Depends on:** M4-06, M5-01
- **Inputs:** `docs/ARCHITECTURE.md` §8.3 (impact), §8.5.
- **Description:** Classify each alarm per service as `service`, `redundancy` or `none` from the entity's position on the path and leg activity. Compute `protected`, `redundancy` summary (`none`, `ok`, `degraded`, `lost`), monitor alarm `redundancy_lost` when a configured standby leg is unhealthy, and the final health table of §8.5.
- **Acceptance criteria:** Scenario S-PAIR: main fails → service `WARNING` + `PROTECTED`; backup also fails → `ALARM`; alarm on an unrouted input → impact `none`.
- **DoD:** Standard code DoD.

### M5-03 — Root-cause roll-up and incidents
- **Owner:** coder agent · **Depends on:** M5-02
- **Inputs:** `docs/ARCHITECTURE.md` §8.4; `docs/API_SPEC.md` §2 (`Incident`), §3.4.
- **Description:** Implement the roll-up rules, incident lifecycle (open, escalate, resolve, promotion of leftovers when the root clears), affected-service computation, root-cause and affected markers in the path, overview grouping by incident, and the incidents endpoints. Many vDCMs unreachable at once roll up into one incident on the monitor's connectivity.
- **Acceptance criteria:** S-CHAIN with loss at stage 1: one incident, root at stage 1, downstream alarms consequential, all three hops' services listed once; S-MPTS source loss with 10 services: one incident, 10 affected; root clears but a downstream alarm stays → new incident; quality alarms are never roots of loss alarms.
- **DoD:** Standard code DoD.

### M5-04 — Threshold rule evaluator and default catalogue
- **Owner:** coder agent · **Depends on:** M2-02, M2-05
- **Inputs:** `docs/ARCHITECTURE.md` §5.7, §9; `docs/API_SPEC.md` §8.1, §3.12 (`/threshold-rules`).
- **Description:** In-memory windows for the series rules need; rule model (scope, family, matchers, function, comparison, threshold, `for`, severity, category, message); evaluator producing monitor alarms bound to entities; default catalogue covering the rows of ARCHITECTURE §9 (output bitrate zero or low, CC error rate, PCR, FEC uncorrected, SRT/RIST/Zixi input link quality, listener without clients (shipped disabled), dropped packets, encoder throttle, black-frame insertions, profile bitrate deviation, CPU, memory, disk, temperature, NIC, bond, process restart, clock offset, licence expiry). Admin endpoints for rules and overrides.
- **Acceptance criteria:** Each default rule has a test with simulator data that raises and clears it; rules keep evaluating with VictoriaMetrics stopped; memory for windows at 10,000 services stays under 500 MB (benchmark).
- **DoD:** Standard code DoD; the catalogue is documented in `docs/RULES.md` with default thresholds.

### M5-05 — Acknowledge, comments, silences, maintenance windows
- **Owner:** coder agent · **Depends on:** M5-03
- **Inputs:** `docs/API_SPEC.md` §3.4, §3.9 (maintenance); `docs/UI_DESIGN.md` §6.4, §6.5; `docs/ARCHITECTURE.md` §8.5.
- **Description:** Incident acknowledge and un-acknowledge with stale detection on escalation, comments, silences by matcher with expiry, maintenance windows with scopes and recurrence, `MAINTENANCE` health, exclusion from notifications and SLA, timeline events and audit entries.
- **Acceptance criteria:** Acknowledge does not change health; escalation marks the acknowledgement stale; a service outside the window scope still alarms; recurring windows expand correctly across a daylight-saving change.
- **DoD:** Standard code DoD.

### M5-06 — SLA and KPI roll-up
- **Owner:** coder agent · **Depends on:** M2-05, M5-05
- **Inputs:** `docs/ARCHITECTURE.md` §5.13; `docs/API_SPEC.md` §3.3 (`/availability`), §3.11.
- **Description:** Daily roll-up job from `state_interval` into `kpi_daily`; availability, outages, MTTR, failovers, errored seconds; re-computation for late data; availability and report endpoints with CSV.
- **Acceptance criteria:** A synthetic month with known outages yields exact expected numbers; maintenance time is excluded; an outage crossing midnight is split correctly.
- **DoD:** Standard code DoD.

### M5-07 — UI: incidents, acknowledge, maintenance
- **Owner:** coder agent · **Depends on:** M5-03, M5-05, M2-12
- **Inputs:** `docs/UI_DESIGN.md` §4.1 (grouping), §4.4, §6.1, §6.4, §6.5, §4.8 (maintenance tab).
- **Description:** Overview root-cause grouping, Alarms page Incidents mode with drawer, acknowledge popover and bulk actions with keyboard shortcut, silence dialog, maintenance window editor with calendar strip, `PROTECTED` and flapping markers everywhere.
- **Acceptance criteria:** The triage flow of §6.1 completes in two clicks from the overview to the root-cause hop; acknowledging from any of the three entry points updates the others live.
- **DoD:** Standard code DoD.

### M5-08 — UI: alarm policy and threshold rules
- **Owner:** coder agent · **Depends on:** M5-04, M2-05
- **Inputs:** `docs/API_SPEC.md` §3.12; `docs/ARCHITECTURE.md` §8.2.
- **Description:** Admin pages for the alarm policy table (including the list of unmapped alarm names seen in the fleet) and for threshold rules with scoped overrides and a "test against the last hour" preview.
- **Acceptance criteria:** Reclassifying an alarm name changes the health of affected services within one engine cycle; changes are audited.
- **DoD:** Standard code DoD.

### T5-01 — Alarm intelligence test suite
- **Owner:** test agent · **Depends on:** M5-03, M5-04, M5-05
- **Inputs:** `docs/TEST_PLAN.md` §5.7 (INC-01 to INC-18), §6 (E2E-07, E2E-08).
- **Description:** Scenario tests driven by the fake clock for soak, flapping, impact, roll-up, incident lifecycle, acknowledge, maintenance, threshold rules and SLA arithmetic; Playwright tests for the triage and acknowledge flows.
- **Acceptance criteria:** Listed cases pass, including the flood test (one source loss affecting 300 services across 3 stages → one incident, at most one notification event) and the triage and acknowledge flows.
- **DoD:** Standard test DoD.

---

## 11. M6 — Thumbnails, notifications, onboarding, audit, reports

Parallel lanes: {M6-01 → M6-02}, {M6-03 → M6-04 → M6-05}, {M6-06 → M6-07}, {M6-08 → M6-09}, {M6-10}, {M6-11}.

### M6-01 — Thumbnail service
- **Owner:** coder agent · **Depends on:** M1-03, M5-03
- **Inputs:** `docs/ARCHITECTURE.md` §5.10; `docs/API_SPEC.md` §3.7, §7.3 (row `Thumbnail`).
- **Description:** Build `ThumbnailRef` from entity attributes for every supported source and output type; fetch through the adapter. **Implementation note: every `/Thumbnails` request must include the URL query parameter `runtime` (`&runtime=true`)** so that vDCM returns a frame captured at request time and not its cached thumbnail; add a code comment at the URL builder stating this and the reason. 5 s cache in the monitor; per-vDCM concurrency limit of 4; typed reasons when unavailable (disabled on device, unsupported type, fetch failed); evidence capture on incident open and escalation to the `BlobStore` (local directory and S3 implementations) with retention.
- **Acceptance criteria:** URL builder table tests for XGRESS multicast, unicast, SRT, RIST, Zixi, ABR2TS, service-level (`sid`) and VLAN cases; every built URL contains `runtime=true` (asserted in each case and against the simulator's request log); the endpoint accepts only entity IDs; evidence images are linked to the incident and removed after retention.
- **DoD:** Standard code DoD.

### M6-02 — UI: thumbnails
- **Owner:** coder agent · **Depends on:** M6-01, M4-08
- **Inputs:** `docs/UI_DESIGN.md` §4.3 (Thumbnails tab, Issues tab frames).
- **Description:** `ThumbnailPair` with age, manual and automatic refresh (paused when the tab is hidden), per-hop frames on the Thumbnails tab, incident evidence frames in the incident drawer, clear messages for unavailable cases.
- **Acceptance criteria:** Frames refresh while visible and stop when hidden; an unavailable thumbnail shows its reason and never a broken image.
- **DoD:** Standard code DoD.

### M6-03 — Notifier core
- **Owner:** coder agent · **Depends on:** M5-03, M5-05, M2-07
- **Inputs:** `docs/ARCHITECTURE.md` §5.11; `docs/API_SPEC.md` §3.9.
- **Description:** Consume incident events; evaluate ordered rules (severity, event types, impact, tags, vDCM, alarm name pattern, schedule); apply maintenance windows and silences; group per rule and channel within `groupWaitSeconds`; repeat while unacknowledged every `repeatSeconds`; enqueue deliveries in PostgreSQL; workers with retry, back-off, per-channel rate limit and dead-letter after 1 hour; delivery log endpoint. `Channel` interface for adapters.
- **Acceptance criteria:** With a fake channel: one incident with 300 affected services sends one message per matching rule; acknowledge stops repeats; a failing channel retries and never blocks other channels; restart does not lose or duplicate queued deliveries.
- **DoD:** Standard code DoD.

### M6-04 — Notification channels
- **Owner:** coder agent · **Depends on:** M6-03
- **Inputs:** `docs/TECH_DECISIONS.md` §3.4; `docs/API_SPEC.md` §3.9, §6.
- **Description:** Adapters: SMTP email (HTML and plain text), Slack incoming webhook (Block Kit), MS Teams workflow webhook (Adaptive Card), Telegram Bot API, generic webhook (documented JSON, HMAC signature, optional Alertmanager-compatible form). Shared templates with service, root cause, where, since, affected count, protection state and a deep link. Test-send endpoint.
- **Acceptance criteria:** Each adapter is tested against a local mock server asserting the payload shape; secrets are write-only; message text for opened, escalated, acknowledged and resolved is reviewed in golden files.
- **DoD:** Standard code DoD.

### M6-05 — UI: notifications
- **Owner:** coder agent · **Depends on:** M6-03, M6-04
- **Inputs:** `docs/UI_DESIGN.md` §4.8.
- **Description:** Rules list with ordering and editor, channels with type-specific forms and test button, delivery log with filters.
- **Acceptance criteria:** A rule can be created, tested and seen firing in the delivery log end to end against the mock channels.
- **DoD:** Standard code DoD.

### M6-06 — Excel import backend
- **Owner:** coder agent · **Depends on:** M1-07
- **Inputs:** `docs/API_SPEC.md` §3.5 (import rows, column definition); `docs/UI_DESIGN.md` §4.6.
- **Description:** Parse `.xlsx` in memory with `excelize` (size and row limits, first sheet, header mapping), validate rows (format, duplicates in file and registry), store the job with encrypted passwords for 24 hours, edit rows, parallel connection tests as an asynchronous job, commit creating vDCMs and HA groups, template download.
- **Acceptance criteria:** Tests with valid, malformed, oversized and formula-containing files; 200 rows are tested in under 60 s against the simulator; passwords never appear in responses; the uploaded file is not written to disk.
- **DoD:** Standard code DoD.

### M6-07 — UI: Excel import wizard
- **Owner:** coder agent · **Depends on:** M6-06, M1-13
- **Inputs:** `docs/UI_DESIGN.md` §4.6, §6.2.
- **Description:** Four-step wizard with inline row fixing, bulk HA assignment, per-row test results, retry, commit, and discovery progress.
- **Acceptance criteria:** The onboarding flow of §6.2 completes for a 40-row file with two invalid rows.
- **DoD:** Standard code DoD.

### M6-08 — Alarm-settings audit and remediation
- **Owner:** coder agent · **Depends on:** M2-01, M1-06, M1-08
- **Inputs:** `docs/ARCHITECTURE.md` §5.12; `docs/API_SPEC.md` §3.10, §7.1 (`Writer`), §7.3 (write rows).
- **Description:** Profiles of required alarms (seed "ETR 290 baseline" with exactly the ten alarms listed in ARCHITECTURE §5.12: the P1/P2/P3 alarms of the brief and nothing else; `SRT connection loss` is not required. Matched by alarm ID and name, with expected `enable: true`, `enableNorthbound: true` and minimum severity); hourly audit comparing device settings, `generateAlarms` and thumbnail enable; drift monitor alarm; fleet alarm catalogue endpoint. Implement the adapter `Writer` (privileged credential, read-modify-verify) and remediation jobs with typed confirmation, per-change audit records and a dry-run mode.
- **Acceptance criteria:** Run against the captured settings, the baseline profile reports exactly the drift listed in `docs/OPEN_QUESTIONS.md` §2.2 (F-1 table): 8 of 10 alarms on 192.0.2.103, 7 on 192.0.2.101 and 5 on 203.0.113.104, and it does not report `SRT connection loss`; simulator test: switching off `enableNorthbound` for "PAT Error" on a device is detected and, after remediation, switched on again with an audit row holding before and after; without a privileged credential the action is refused; the write allow-list contains only the two documented `PATCH` paths.
- **DoD:** Standard code DoD.

### M6-09 — UI: alarm-settings audit
- **Owner:** coder agent · **Depends on:** M6-08
- **Inputs:** `docs/UI_DESIGN.md` §4.9.
- **Description:** Audit table with filters, profile editor, remediation dialog showing the exact change and requiring the device name, bulk apply, job results; compliance badge on vDCM list and detail.
- **Acceptance criteria:** A non-admin cannot see remediation controls; the confirmation dialog lists every change before applying.
- **DoD:** Standard code DoD.

### M6-10 — Reports
- **Owner:** coder agent · **Depends on:** M5-06
- **Inputs:** `docs/API_SPEC.md` §3.11; `docs/UI_DESIGN.md` §4.10.
- **Description:** Availability, top offenders and failover reports with grouping, CSV export and a print stylesheet.
- **Acceptance criteria:** Numbers equal `kpi_daily` sums for the period; print preview fits A4 landscape in the light theme.
- **DoD:** Standard code DoD.

### M6-11 — Simulator v4: thumbnails, writable alarm settings, channel mocks
- **Owner:** coder agent · **Depends on:** M2-13
- **Inputs:** `docs/TEST_PLAN.md` §4.4, §4.7.
- **Description:** `/Thumbnails` returning generated JPEGs that encode instance, entity and time in the picture (and black or frozen frames on request); thumbnail enable setting; `PATCH` on alarm settings affecting which alarms the simulator emits; mock servers for SMTP, Slack, Teams, Telegram and webhook that record requests for assertions.
- **Acceptance criteria:** An alarm disabled in simulator settings is no longer emitted in any of the three alarm views; mock servers expose received messages over a query API.
- **DoD:** Standard code DoD.

### T6-01 — Feature test suite for M6
- **Owner:** test agent · **Depends on:** M6-02, M6-05, M6-07, M6-09, M6-10, M6-11
- **Inputs:** `docs/TEST_PLAN.md` §5.8 (NTF-01 to NTF-10, IMP-01 to IMP-06, AUD-01 to AUD-06, THB-01 to THB-05), §6 (E2E-09 to E2E-12).
- **Description:** Integration tests for notifications (against the recording channel mocks), Excel import, alarm-settings audit and remediation (asserting the simulator's write log), and thumbnails; Playwright tests for the four UI flows.
- **Acceptance criteria:** Listed cases pass.
- **DoD:** Standard test DoD.

---

## 12. M7 — HA, security, deployment

Parallel lanes: {M7-01}, {M7-02}, {M7-03}, {M7-04}, {M7-05}, {M7-06 → M7-07}, {M7-08}, {M7-09}.

### M7-01 — Postgres outbox bus for multi-replica operation
- **Owner:** coder agent · **Depends on:** M2-07, M2-09
- **Inputs:** `docs/ARCHITECTURE.md` §10.2.
- **Description:** Postgres implementation of the bus: consumers with stored sequence numbers, `LISTEN/NOTIFY` wake-up with 1 s polling fallback, idempotent handlers, outbox pruning. WebSocket `seq` derived from the outbox so that any `api` replica can serve `resume`.
- **Acceptance criteria:** Two `api` replicas deliver the same event stream; killing a consumer mid-batch loses nothing and duplicates nothing visible; outbox lag is exported as a metric.
- **DoD:** Standard code DoD.

### M7-02 — Collector leases and sharding
- **Owner:** coder agent · **Depends on:** M1-09
- **Inputs:** `docs/ARCHITECTURE.md` §10.1.
- **Description:** Postgres `Leaser`: heartbeat rows for collector instances, rendezvous hashing over live instances, lease renewal every 5 s, expiry at 15 s, graceful hand-over on shutdown, per-vDCM state hand-off (alarm cursor stored in PostgreSQL).
- **Acceptance criteria:** With 3 collectors and 200 simulated vDCMs every vDCM has exactly one owner; killing one collector re-assigns its share within 20 s and no alarm is lost or duplicated; adding a collector moves about one quarter of the vDCMs.
- **DoD:** Standard code DoD.

### M7-03 — Engine leader election and start-up reconcile
- **Owner:** coder agent · **Depends on:** M5-03, M7-01
- **Inputs:** `docs/ARCHITECTURE.md` §10.2, §10.3.
- **Description:** Leader lease with fencing token on engine writes, warm standby loading state, take-over within 15 s, start-up rule (state unverified until reconcile) so that a take-over emits no false clears or raises.
- **Acceptance criteria:** Kill the leader during an alarm storm: the standby takes over, final state equals a single-engine run of the same scenario, and no duplicate incident or notification is produced.
- **DoD:** Standard code DoD.

### M7-04 — OIDC login and API tokens
- **Owner:** coder agent · **Depends on:** M1-08
- **Inputs:** `docs/TECH_DECISIONS.md` §3.10; `docs/API_SPEC.md` §3.1, §3.12.
- **Description:** OIDC code flow with PKCE, group-to-role mapping, just-in-time user creation, optional disabling of local login except a break-glass admin; API tokens with role, expiry and hashed storage.
- **Acceptance criteria:** Tested against a containerised identity provider; a user removed from the mapped group loses access at next session refresh; token values are shown once.
- **DoD:** Standard code DoD.

### M7-05 — Security hardening
- **Owner:** coder agent · **Depends on:** M1-07, M6-01, M6-04
- **Inputs:** `docs/ARCHITECTURE.md` §11.
- **Description:** Security headers and CSP, CSRF enforcement, TLS serving options, fingerprint-change handling for pinned vDCMs, host validation for connection tests, optional allow-list for webhook hosts, master-key rotation command, log scrubbing tests, non-root read-only container settings.
- **Acceptance criteria:** An automated header check passes; a changed vDCM certificate stops REST polling and raises `vdcm_tls_changed`; log scan after the full test suite finds no credential or token.
- **DoD:** Standard code DoD.

### M7-06 — Container images and Docker Compose
- **Owner:** coder agent · **Depends on:** M0-05
- **Inputs:** `docs/ARCHITECTURE.md` §12.1.
- **Description:** Multi-stage image build (UI embedded), `deploy/compose/compose.yaml` with profiles `sim`, `dev` (Mailpit), `grafana`, example environment file, seeded simulator scenario, optional Grafana provisioning with two dashboards.
- **Acceptance criteria:** `docker compose --profile sim up` on a clean machine gives a working UI with simulated services in under 2 minutes; images run as non-root.
- **DoD:** Standard code DoD; quick-start in `README.md`.

### M7-07 — Helm chart
- **Owner:** coder agent · **Depends on:** M7-06, M7-01, M7-02, M7-03
- **Inputs:** `docs/ARCHITECTURE.md` §12.2.
- **Description:** Chart with role deployments, migration job, probes, disruption budgets, anti-affinity, network policies, secrets, service monitor, values for external PostgreSQL, VictoriaMetrics, S3 and OIDC, optional secondary network for collectors.
- **Acceptance criteria:** `helm lint` and template tests pass; install on a local cluster with bundled PostgreSQL and VictoriaMetrics reaches ready; rolling upgrade keeps the API available.
- **DoD:** Standard code DoD; `deploy/helm/README.md` documents every value.

### M7-08 — Self-observability
- **Owner:** coder agent · **Depends on:** M2-07
- **Inputs:** `docs/ARCHITECTURE.md` §13; `docs/API_SPEC.md` §3.12 (`/system/health`); `docs/UI_DESIGN.md` §4.11.
- **Description:** Self-metrics listed in §13, `/system/health`, System health page, global degraded banner, dead-man heartbeat webhook.
- **Acceptance criteria:** Stopping the engine shows the banner within 30 s and stops the heartbeat; metrics appear on `/metrics` of each role.
- **DoD:** Standard code DoD.

### M7-09 — Retention and maintenance jobs
- **Owner:** coder agent · **Depends on:** M0-04
- **Inputs:** `docs/ARCHITECTURE.md` §5.9, §12.2 (backups).
- **Description:** Scheduled jobs: partition creation and dropping per retention settings, outbox pruning, import job expiry, evidence thumbnail expiry, path version pruning (keep versions referenced by incidents). Retention is driven only by configured periods, never by host disk usage. Backup and restore runbook.
- **Acceptance criteria:** Fast-forwarding the clock by 13 months leaves only configured retention; a restore from backup into an empty environment passes the smoke test.
- **DoD:** Standard code DoD.

### M7-10 — Disk space health and preventive cleanup
- **Owner:** coder agent · **Depends on:** M7-09, M2-06
- **Inputs:** `docs/ARCHITECTURE.md` §13.4, `docs/API_SPEC.md` §3.12.8, `docs/UI_DESIGN.md` §4.11.1, `deploy/README.md` (Disk space).
- **Description:** Measure the free space of the disks under PostgreSQL and VictoriaMetrics (statfs on read-only mounts, the metrics store's own report as the fallback), what each store holds, the growth and an estimate of the time until full; raise `disk_space_low`, `disk_space_critical` and `disk_unknown` through the shared monitor-alarm machinery; show it on the System health page and in the banner; when the disk is critical run a staged, safe, audited cleanup (dry run available), and offer the same stages as a preview and "Clean now" to engineers and administrators.
- **Acceptance criteria:** the state machine, growth and estimate, measurement parsing, stage ordering and the "never delete open data" rules pass their unit and scratch-database integration tests; the page and the banner pass their web tests; the compose file carries the mounts. Not done: a run under real disk pressure on the lab host.
- **DoD:** Standard code DoD.

### T7-01 — Resilience and security tests
- **Owner:** test agent · **Depends on:** M7-01, M7-02, M7-03, M7-05
- **Inputs:** `docs/TEST_PLAN.md` §5.9 (HA-01 to HA-08, SEC-01 to SEC-12).
- **Description:** Multi-replica tests that kill and stall roles and stores while a scenario runs, comparing the final state with a single-replica run; security tests generated from the OpenAPI contract (role matrix), secret scans of responses, logs and database dumps, request-forgery probes, and the read-only assertion on the simulator's violation log.
- **Acceptance criteria:** Listed cases pass, including the RBAC matrix, secret-leak scans and the failure table of ARCHITECTURE §10.3.
- **DoD:** Standard test DoD.

### T7-02 — Deployment smoke tests
- **Owner:** test agent · **Depends on:** M7-06, M7-07
- **Inputs:** `docs/TEST_PLAN.md` §5.10 (DEP-01 to DEP-05).
- **Description:** CI jobs that bring up the Compose stack and a local Kubernetes cluster with the Helm chart, run the smoke end-to-end test, perform a rolling upgrade with a migration, and exercise backup and restore.
- **Acceptance criteria:** Compose and Helm installs pass the smoke suite in CI.
- **DoD:** Standard test DoD.

---

## 13. M8 — Scale and validation

### T8-01 — Load test
- **Owner:** test agent · **Depends on:** M7-02, M7-03, M4-07
- **Inputs:** `docs/TEST_PLAN.md` §7.
- **Description:** Generate the medium-scale topology (200 vDCMs, 10,000 services, chains and pairs) in the simulator; run steady state, alarm storm and discovery storm profiles; record the metrics and compare with the targets.
- **Acceptance criteria:** A report with measured values against every target of TEST_PLAN §7.2; each miss filed as an issue with a profile attached.
- **DoD:** Standard test DoD.

### T8-02 — Soak test
- **Owner:** test agent · **Depends on:** T8-01
- **Inputs:** `docs/TEST_PLAN.md` §7.4.
- **Description:** Run the S-LOAD topology for 24 hours at steady state with an alarm storm every hour, recording memory, lease ownership, outbox lag and open-alarm counts; advance the clock across a month boundary at the end to check partition rotation.
- **Acceptance criteria:** 24 hours at steady state with periodic faults: no memory growth beyond 10 %, no lease flapping, no stuck alarms, outbox lag under 1 s at the 99th percentile.
- **DoD:** Standard test DoD.

### T8-03 — Real-instance validation
- **Owner:** test agent (operator-assisted) · **Depends on:** M6-08, M4-08
- **Inputs:** `docs/TEST_PLAN.md` §8.
- **Description:** Run the full monitor against the three lab vDCMs: verify the chain from the source vDCMs to the transcoder, the pair suggestion, alarm parity, metric parity with vDCM's own dashboards, thumbnails, and (with a privileged credential and explicit approval) one alarm-settings remediation and its reversal.
- **Acceptance criteria:** REAL-01 to REAL-16 recorded; every open item of `docs/OPEN_QUESTIONS.md` §2 is closed or re-stated with evidence.
- **DoD:** Standard test DoD.

### M8-01 — Performance and correctness fixes from validation
- **Owner:** coder agent · **Depends on:** T8-01, T8-03
- **Inputs:** Issues filed by T8-01 to T8-03.
- **Description:** Fix issues labelled `m8-blocker`. Each fix carries a regression test.
- **Acceptance criteria:** T8-01 targets met on re-run; no open `m8-blocker`.
- **DoD:** Standard code DoD.

### M8-02 — Wall mode, on-call view, accessibility pass
- **Owner:** coder agent · **Depends on:** M5-07
- **Inputs:** `docs/UI_DESIGN.md` §2.1 (wall mode), §7.
- **Description:** Wall-mode paging of unhealthy services, single-column on-call layout below 900 px, screen-reader pass (landmarks, live regions, path as text), optional sound on critical incidents.
- **Acceptance criteria:** Automated accessibility checks pass on all pages; wall mode is readable at 4 m on a 55-inch 1080p screen (type sizes per the design system).
- **DoD:** Standard code DoD.

### M8-03 — Operator and administrator documentation
- **Owner:** coder agent · **Depends on:** M7-07
- **Inputs:** All `docs/`.
- **Description:** `docs/OPERATIONS.md` (install, upgrade, backup, scaling, troubleshooting), `docs/USER_GUIDE.md` (the flows of UI_DESIGN §6 with screenshots from the simulator), `docs/ONBOARDING_VDCM.md` (required vDCM settings: accounts, alarm settings profile, thumbnails, firewall ports).
- **Acceptance criteria:** A person following `OPERATIONS.md` installs the lab stack without other help.
- **DoD:** Reviewed against the running system; every command in the documents was executed.

---

## 14. Traceability

Every requirement of the brief maps to components (`ARCHITECTURE.md` section) and tasks.

| # | Requirement | Components | Tasks |
|---|---|---|---|
| R1 | Collect from many vDCM instances | Collectors §5.2, scaling §10.1 | M1-09, M7-02, T8-01 |
| R2 | REST API with credentials: alarms, configuration, discovery | vDCM adapter §5.1 | M1-01, M1-02, M1-03, M2-01, T1-01 |
| R3 | Prometheus system metrics (`:9103`) and service metrics (`:9123`) | Metric scrapers §5.2, metrics store §5.8 | M2-02, M3-01, M3-02, M3-03, T3-01 |
| R4 | Chained vDCMs, rebuild the end-to-end service path | Correlation §7, path builder §5.5 | M4-03, M4-04, M4-06, T4-01, T4-02 |
| R5 | 1:1 HA, pairs marked at registration | HA groups, twinning §7.6 | M4-01, M4-04, M1-07, M5-02 |
| R6 | N:M pools | HA groups, pool take-over §7.6 | M4-01, M4-04, M4-07, T4-01 |
| R7 | Alarms for the same service on different vDCMs merged into one logical service | Correlation §7, alarm engine §8 | M4-04, M5-02, M5-03 |
| R8 | Match keys in priority order: Channel ID, Sync ID, protocol parameters | Correlation keys §7.2 | M1-03, M4-02, M4-03 |
| R9 | Matching rules configurable; ambiguous matches handled | Rules, review queue §7.3 | M4-02, M4-05, M4-08, T4-02 |
| R10 | Add vDCMs manually (IP, port, credentials, HA role or pair) | Registry, auth | M1-06, M1-07, M1-13 |
| R11 | Bulk import from Excel | Import | M6-06, M6-07, T6-01 |
| R12 | Discover services automatically and keep in sync | Discovery §5.3 | M1-10, M1-11, T1-03 |
| R13 | Overview: totals, alarm, warning, OK; unhealthy list by severity; click to detail | API, WebSocket, UI | M2-05, M2-08, M2-09, M2-10, T2-02 |
| R14 | Service detail for any service | API, UI | M2-11, M4-08 |
| R15 | Service path diagram with each vDCM labelled | Path builder, UI | M4-06, M4-08 |
| R16 | Redundancy: enabled, active leg, failover events | Redundancy loop §7.4 | M3-06, M5-02, M4-08 |
| R17 | Enabled functional blocks | Discovery §5.3 | M1-03, M1-11, M4-08 |
| R18 | Current issues: what and where in the path | Alarm binding, roll-up | M2-04, M5-03, M2-11, M4-08 |
| R19 | Alarm and message history, filterable timeline | Event and alarm store §5.9 | M2-03, M3-08 |
| R20 | All service metrics including protocol-specific and per-profile ABR | Metrics mapping (`API_SPEC.md` §8.1) | M3-01, M3-02, M3-04 |
| R21 | Thumbnails from input and output | Thumbnail service §5.10 | M6-01, M6-02, M6-11 |
| R22 | Application and host health per vDCM with history | Host scraper, rules | M3-03, M3-05, M3-07, M5-04 |
| R23 | Notifications: Email, Teams, Slack, Telegram | Notification service §5.11 | M6-03, M6-04, M6-05 |
| R24 | Routing rules, severity filters, de-duplication, maintenance windows | Notifier, incidents, maintenance | M6-03, M5-03, M5-05 |
| R25 | ETR 290 P1/P2/P3 alarms and severity mapping | Alarm policy §8.2 | M2-05, M5-08, M6-08 |
| R26 | Flapping suppression | Soak and flap §8.3 | M5-01 |
| R27 | Root-cause roll-up | Roll-up §8.4 | M5-03, T5-01 |
| R28 | SLA and availability per service | SLA roll-up §5.13 | M5-06, M6-10 |
| R29 | Audio silence, video freeze, black detection where vDCM exposes them | Alarm policy `av`, processing counters §9 | M2-05, M5-04, M6-08 |
| R30 | Acknowledge and silence alarms | Engine, UI | M5-05, M5-07 |
| R31 | Check that required alarms are enabled and switched on for northbound on vDCM, and enable them (confirmed 2026-11-05) | Alarm-settings audit §5.12 | M6-08, M6-09, T6-01 |
| R32 | Adapter layer isolating vDCM API versions | Adapter (`API_SPEC.md` §7) | M1-01 to M1-03, M2-01, T1-01 |
| R33 | HA and resilience of the monitor | §10 | M7-01, M7-02, M7-03, M7-08, T7-01 |
| R34 | Security: credential storage, RBAC, TLS | §11 | M1-06, M1-08, M7-04, M7-05, T7-01 |
| R35 | Deployment: Docker Compose and Kubernetes/Helm | §12 | M7-06, M7-07, T7-02 |
| R36 | vDCM simulator: REST, both metrics endpoints, alarms, failovers, chains, HA pairs | Simulator (`TEST_PLAN.md` §4) | M1-04, M1-05, M2-13, M4-07, M6-11, T1-02 |
| R37 | Unit, integration and end-to-end tests | `TEST_PLAN.md` §5, §6 | T0-02, T1-01 to T7-02 |
| R38 | Load tests | `TEST_PLAN.md` §7 | T8-01, T8-02 |
| R39 | Validation against real vDCM instances | `TEST_PLAN.md` §8 | T0-01, T2-03, T8-03 |
| R40 | Scales to many vDCMs and thousands of services | §10.1, `TECH_DECISIONS.md` §5 | M7-02, M3-01, T8-01 |

## 15. Task index

| Milestone | Coder tasks | Test tasks |
|---|---|---|
| M0 | M0-01 to M0-07 | T0-01, T0-02 |
| M1 | M1-01 to M1-13 | T1-01, T1-02, T1-03 |
| M2 | M2-01 to M2-13 | T2-01, T2-02, T2-03 |
| M3 | M3-01 to M3-08 | T3-01 |
| M4 | M4-01 to M4-08 | T4-01, T4-02 |
| M5 | M5-01 to M5-08 | T5-01 |
| M6 | M6-01 to M6-11 | T6-01 |
| M7 | M7-01 to M7-10 | T7-01, T7-02 |
| M8 | M8-01 to M8-03 | T8-01, T8-02, T8-03 |

Total: 80 coder tasks and 18 test tasks.

## 16. Follow-up tasks (after the redundancy rebuild)

### ID-01 — Service identity and protection visibility (done 2026-11-12, not deployed)

Owner report: after a switch to the backup input the service was renamed to the backup programme and the protected icon was gone. Cause and design: `docs/UI_DESIGN.md` §4.2 "Service identity and protection", `docs/API_SPEC.md` "Protection view" and "Merged service", mockups `docs/mockups/identity_*.png`. Done: stable main name (`service.nameOf`, `servicegroup.PickName`), `redundancy` on the service summary (`path.Protection`, `path.Store.Protections`), protection chip, on-air chip and per-device chips in the list, the header and the Overview, backup service names in the popover of the protection chip. Open for the owner: what `protected` means when the only backup is in use or has an issue (the report lists the proposal); the RECENT bar shows no state marker; the search dropdown and notification texts carry the stable name but no marker.

### PS-01 — Stale processing services and false output alternates (implemented 2026-11-17, deploy pending)

Owner report: the Flow view of service "WXYZ NET50" on CX vDCM-xCoder-03 showed an "Alt 0" lane, ALTERNATE ON AIR / PROGRAM SWITCH and two more lanes ("Another path through this device"); expected one input, one transcode, one output. Cause and design: an internal note that is not part of this repository (the processing list fails on the device, so replaced processing services were never forgotten, and `redgroup.FromEdges` read their edges as alternates). Work packages: WP1 adapter `Inventory.ProcessingCensus` from `ProcessingServices/BulkAlternates`; WP2 discovery ages out a processing service the census no longer lists (normal two-cycle grace); WP3 `redgroup.FromEdges` ignores a `routes` edge that contradicts the output service's `upstreamId` and gives no group for roots that share an `alternateSourceId`; WP4 web tests only (`web/src/test/labWxyzNet50.json`, `web/src/features/path/StalePathFix.test.tsx`: the corrected path draws one transcode and no alternate text, a real `out_alternate` group is still drawn); WP5 docs (ARCHITECTURE sync rules, OPEN_QUESTIONS F-2). No schema change, no migration; the stale rows go away in two discovery cycles after the deploy and the path engine writes a new version. Open: verification on the lab after the deploy (investigation (f)).
