# vdcm-meg-service-level-monitoring

Service-level monitoring for fleets of vDCM / MEG video processing devices. It polls each device's REST API and metrics,
follows every stream across the chain (gateway, transcoder, packager), and shows health, alarms and metrics per service
instead of per device.

- **Backend:** Go (`cmd/`, `internal/`), one program: web UI, API, device polling, correlation, alarms, reports.
- **Web UI:** React + TypeScript (`web/`), embedded in the binary.
- **Storage:** PostgreSQL (state, alarms, history) and VictoriaMetrics (metrics).
- **Deployment:** Docker Compose or Kubernetes (`deploy/`).

## Where to start

| You want to | Read |
|---|---|
| Install it | [INSTALL.md](INSTALL.md) |
| Operate it (settings, upgrade, backup, disk space, HTTPS) | [docs/OPERATIONS.md](docs/OPERATIONS.md) |
| Understand the design | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |
| Use the HTTP API | [docs/API_SPEC.md](docs/API_SPEC.md) |

## Build and test

```bash
make build     # Go binaries (the web bundle is prebuilt in internal/webui/dist)
make test      # unit tests
make vet
```

Integration tests need a PostgreSQL (`make test-integration`). Names, addresses and identifiers in this repository are
synthetic placeholders.
