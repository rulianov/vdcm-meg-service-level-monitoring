# Deployment

First time here? Follow [INSTALL.md](../INSTALL.md) (step-by-step install, Docker Compose or Kubernetes); upgrade, backup, configuration and supported platforms are in [docs/OPERATIONS.md](../docs/OPERATIONS.md). Docker Compose from a ready-made registry image is a separate option: [docker-compose/README.md](docker-compose/README.md).

## The deployment host

Any Linux host with Docker and Compose v2 that can reach the vDCMs (the examples use `HOST`; the documentation address
192.0.2.105 stands for it below). The stack lives in `/opt/vdcm-monitor` and runs as the Compose project
`vdcm-monitor`. Other containers on the host are not touched.

Deploy or update (builds linux/amd64 here, dumps the database on the host, copies, builds the image there, restarts). The
host is required, as an argument or in `VDCM_MON_DEPLOY_HOST`; the script has no default host:

```bash
deploy/deploy-remote.sh root@HOST            # or: VDCM_MON_DEPLOY_HOST=root@HOST deploy/deploy-remote.sh
```

An update takes a database dump first and stops without changing anything if it cannot (see "Upgrade" below).

| Service | Where | Notes |
|---|---|---|
| monitor | `${VDCM_MON_BIND}:8080` on the host (`0.0.0.0` to publish it on the network) | health at `/healthz`, readiness at `/readyz` |
| PostgreSQL 17 | `127.0.0.1:15432` | database `monitor` (the only one the Compose file creates; a `monitor_test` scratch database for the integration tests exists only if someone created it by hand) |
| VictoriaMetrics v1.155.0 | `127.0.0.1:18428` | 90 days retention by default; set `VM_RETENTION` in `.env` (see below) |
| backup | no port | daily `pg_dump` into `/opt/vdcm-monitor/backups` (see "Backup and restore" below) |

The monitor's address is set by `VDCM_MON_BIND` in `.env` (`127.0.0.1` by default; with `0.0.0.0` and 8080/tcp allowed on the host, the UI is reachable directly at `http://192.0.2.105:8080`, in plain HTTP). PostgreSQL and VictoriaMetrics stay on loopback because they have no user-facing login. The UI has a login
(first administrator: `secrets/admin_password`) but no TLS of its own unless you configure it (below); keep it behind a
TLS-terminating proxy, or reach everything through an SSH tunnel:

```bash
ssh -N -L 8080:127.0.0.1:8080 root@192.0.2.105
```

then open http://127.0.0.1:8080/readyz.

Secrets are created on first deploy and stay on the host: `/opt/vdcm-monitor/.env`
(database password), `/opt/vdcm-monitor/secrets/master.key` (32 random bytes, readable only by the container user) and
`/opt/vdcm-monitor/secrets/admin_password` (the first administrator's password; the monitor reads the file at every start, so
do not delete it). None is ever copied back. A deploy overwrites `compose.yaml`, `.env.example`, `restore.sh` and `backup-job/` on the host, never `.env`,
`secrets/`, `tls/` or `backups/`: change the Compose file in the repository, not on the host.

Useful commands on the host:

```bash
cd /opt/vdcm-monitor
docker compose ps
docker compose logs -f monitor
docker compose exec postgres psql -U monitor -d monitor
```

## Operations runbook (Compose, `/opt/vdcm-monitor`)

Run these on the host in `/opt/vdcm-monitor`. Every command below exists in this repository's files; the sections of
[docs/OPERATIONS.md](../docs/OPERATIONS.md) say more.

**Is it healthy?**

```bash
docker compose ps                                   # monitor and postgres show "healthy"; victoriametrics has no health check
curl -s http://127.0.0.1:8080/readyz                # {"status":"ok","checks":{"database":"ok","schema":"ok","tsdb":"ok"}}; cached 3 s
docker compose exec monitor /usr/local/bin/vdcm-monitor --version
docker compose exec monitor /usr/local/bin/vdcm-monitor migrate status    # pending=false
docker compose exec monitor wget -qO- http://127.0.0.1:8080/metrics | head   # the monitor's own metrics (loopback inside the container)
docker stats --no-stream                            # only the backup service has CPU and memory limits in compose.yaml
```

Nothing outside the monitor tells you when the host or the monitor is gone: the "dead-man heartbeat" in `docs/ARCHITECTURE.md`
section 13 is not built. Point an external check (your own Prometheus blackbox, an uptime service) at `/readyz`. Inside, the
notification rule for `System` (category `system`) covers disk and monitor-health alarms.

**Upgrade.** From the build machine: `deploy/deploy-remote.sh [--keep=N] [--min-free-mb=N] [--keep-images=N] [--no-backup] root@HOST`. In order:

1. Builds the web UI and the linux/amd64 binary locally. Nothing on the host has changed yet except that `restore.sh` is copied there.
2. **Backs up** (existing install only): `./restore.sh dump --label predeploy --config` on the host writes `backups/predeploy-TAG.dump`
   (`pg_dump -Fc`, mode 600, then `pg_restore --list` must read it back) and `backups/predeploy-TAG.config.tgz` (`.env`, `secrets/`,
   `tls/`: it holds `master.key` and the CA key, never printed; copy it off the host). It keeps the newest 7 of each (`--keep`), and logs
   the previous tag in `backups/pre-deploy.log`. It **stops the deploy** (exit 1, "the backup before the deploy failed",
   nothing started, copied or migrated) when `pg_dump` fails, the dump does not read back, or the free disk of `backups/` is below the database size plus 2 GiB
   (`--min-free-mb`; the database size over-estimates the dump). It also stops when the data volume exists but the postgres service is not running. A first install has
   nothing to dump. `--no-backup` skips it with a warning.
3. Copies the binary and Compose files, creates `backups/` (owner 70, mode 700) and builds `vdcm-monitor:TAG` on the host with `docker build`,
   `docker compose up -d` (the monitor applies database migrations itself at start-up, `VDCM_MON_AUTO_MIGRATE=true`, forward only), restarts the `backup` service, waits for `/readyz`.
   Exit code 1 and the rollback and restore commands when `/readyz` does not answer within two minutes.
4. Keeps the newest 5 images of earlier deploys (`--keep-images`, timestamp tags only; the running and the previous tag are never removed).

It ends by printing the dump, the exact restore command and the rollback command. The dump is taken while the old monitor still
runs: what it records between the dump and the migration is not in it.

**Roll back.** There is no migration rollback (`migrate down` empties the schema). From the build machine:

```bash
deploy/deploy-remote.sh --rollback TAG root@HOST            # warning, the dump to use, the restore command; changes nothing; exit 2
deploy/deploy-remote.sh --rollback TAG --restore root@HOST  # safety dump, restore the pre-deploy dump, start TAG
deploy/deploy-remote.sh --rollback TAG --keep-database root@HOST   # start TAG on the database as it is
```

`TAG` must be an image on the host (`docker images vdcm-monitor`); an unknown tag is refused (exit 1) with the list of tags. The script
never builds an image for an old tag, and `compose.yaml` has no `build:` section any more (with one, an old tag whose image had been
pruned was silently rebuilt from the binary now in the directory, i.e. the new version under the old name; now Compose answers
"No such image"). Migrations only go forward: `--keep-database` is safe only when the upgrade you leave added no schema change.
The dump that matches TAG is the one taken before the deploy that replaced it (`backups/pre-deploy.log` says which). By hand: `docker compose stop monitor`,
`./restore.sh restore backups/FILE`, set `VDCM_MON_TAG` in `.env`, `docker compose up -d --no-build monitor`, then
`docker compose exec monitor /usr/local/bin/vdcm-monitor --version`.

**Backup and restore.** Three sources of dumps in `/opt/vdcm-monitor/backups`, all `pg_dump -Fc`, all checked with `pg_restore --list`
before they count, mode 600:

| File | Made by | Kept |
|---|---|---|
| `daily-YYYYMMDD-HHMMSS.dump` | the `backup` service, daily 02:30 UTC and at its first start | newest `BACKUP_KEEP` (7) |
| `predeploy-TAG.dump`, `predeploy-TAG.config.tgz` | `deploy-remote.sh`, before each upgrade | newest `--keep` (7) each |
| `prerestore-*.dump` | `restore.sh restore` and `--rollback --restore`, of the database they replace | newest 7 |

*Why a Compose service and not a host cron job or systemd timer:* it needs nothing installed or scheduled on the host, so the deploy
script is still the whole installation; it ships with the Compose file and is restarted with it; it uses the `pg_dump` of the same image as the
database (a host `pg_dump` must match PostgreSQL's major version); it reaches PostgreSQL by name on the Compose network with no
published port; and `docker compose ps` shows whether it works (healthy while a dump younger than 26 h exists). What it costs: a
container that sleeps (0.5 CPU / 512 MiB ceiling, log rotation as the others), and it cannot read `secrets/` or `tls/` (unreadable
by it on purpose), which the deploy script archives instead. If your own backup agent wants to drive the schedule, `docker compose exec -T backup /bin/sh /job/backup.sh --once` is the command to put in its cron or systemd timer.

The service runs as uid 70 with all capabilities dropped, a read-only root filesystem, `no-new-privileges`, `./backups` and `./backup-job` (read-only) as its only
mounts, and `PGPASSWORD` from `.env` in its environment (as the monitor has the same password in its DSN). Settings in `.env`, all optional:
`BACKUP_TIME`, `BACKUP_KEEP`, `BACKUP_MIN_FREE_MB`, `BACKUP_VM_SNAPSHOT`, `BACKUP_VM_SNAPSHOT_KEEP` (then `docker compose up -d backup`). It retries a failed dump hourly and
logs `ERROR` lines: `docker compose logs --tail 50 backup`. A dump now: `docker compose exec backup /bin/sh /job/backup.sh --once`.

*VictoriaMetrics snapshot (optional second step, off).* `BACKUP_VM_SNAPSHOT=on` calls `/snapshot/create` after each dump and deletes all but the newest
`BACKUP_VM_SNAPSHOT_KEEP` through `/snapshot/delete`. Snapshots are hard links in the `vmdata` volume (cheap, consistent), so they guard against a bad
change, not against disk loss, and they pin disk space of merged-away data. Failure is logged and never fails the dump. Restoring one is not scripted
(stop VictoriaMetrics; its `vmrestore` tool reads `/storage/snapshots/NAME`). The dump does not contain metrics; losing them leaves charts empty.

**`restore.sh`** (in `/opt/vdcm-monitor`, copied by every deploy and rollback):

| Command | Does |
|---|---|
| `./restore.sh list` | the files in `backups/` |
| `./restore.sh dump [--label L] [--keep N] [--min-free-mb N] [--config]` | a checked dump now, retention applied, disk guard as above |
| `./restore.sh verify [--list-only] FILE` | `pg_restore --list`; then, unless `--list-only`, restores into a scratch database `restore_verify_*`, counts tables, reads the goose schema version, drops it. The real database is not touched. Needs free disk about the database size on Docker's data directory (checked). |
| `./restore.sh restore [--dry-run] [--yes] [--no-safety-dump] [--start] FILE` | `--dry-run` prints the plan only. Otherwise asks you to type `restore` (`--yes` for scripts; no terminal and no `--yes` refuses), takes a safety dump, stops `monitor` and `backup`, `dropdb --force` + `createdb`, `pg_restore --no-owner --exit-on-error`. The monitor stays stopped unless `--start`. |

`FILE` is a path, a name in `backups/`, or `latest`. A restore that fails halfway leaves the monitor stopped and says so; the safety dump is the way back.
**Restore drill, once:** `./restore.sh verify latest` and keep the output; the dump is useless without `secrets/master.key` (it is in the config archive: keep a copy off the host).
Everything is lost that was written after the dump. Metrics are not in it. The dumps sit on the same host as the database: copy `backups/` to another machine
(for example `rsync -a root@192.0.2.105:/opt/vdcm-monitor/backups/ ./vdcm-backups/` from a machine that is not the deployment host).

**What only a real host can verify** (the repository's tests use fake `docker`, `ssh` and `curl`; `make test-deploy`): run on the host, in `/opt/vdcm-monitor`, after the first deploy with this version:

```bash
ls -l backups/                                                  # predeploy-*.dump and .config.tgz, mode -rw-------
docker compose ps                                               # backup: Up; "healthy" within a few minutes (first dump at start)
docker compose logs --tail 20 backup                            # "backup: ok: daily-...dump (N bytes)"
./restore.sh verify latest                                      # OK: N tables, schema version 30
docker compose exec backup id && docker compose exec backup wget -qO- http://victoriametrics:8428/health
docker inspect vdcm-monitor-backup-1 --format '{{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.HostConfig.ReadonlyRootfs}} {{.NetworkSettings.Ports}}'   # 536870912 500000000 true map[]
deploy/deploy-remote.sh --rollback 20250101-000000 root@HOST    # refused: no such image (exit 1), nothing changed
```

and, with `BACKUP_VM_SNAPSHOT=on`, `docker compose exec backup wget -qO- http://victoriametrics:8428/snapshot/list`.

**Disk.** `docker system df` and the System health page (above). The data volumes are in `/var/lib/docker/volumes/vdcm-monitor_*`.
Database history is bounded by the retention periods in the UI, except two tables that have no age limit today: `audit_log` and
`notification_delivery` grow until you purge them (`POST /api/v1/admin/purge`, administrator) or drop their old monthly partitions by hand.

**Logs.** `docker compose logs -f monitor` (JSON lines). The Compose file rotates each container's log (5 files of 10 MB); a host
whose Docker daemon already rotates logs is unaffected. For more detail set `VDCM_MON_LOG_LEVEL=debug` in `.env`, then
`docker compose up -d monitor`, and set it back (debug logs are large).

**TLS.** `auto`: nothing to do, the server certificate renews itself 30 days before it expires (checked every 6 hours) and the CA
lasts 10 years; back up `tls/`. `file`: replace `tls/cert.pem` and `tls/key.pem` (owner 10001, key mode 600); they are re-read every
minute, or at once with `docker compose kill -s HUP monitor`. Details and the per-device trust steps: docs/OPERATIONS.md section 12.1.

**Changing a password or key.**
* *Database password:* changing `POSTGRES_PASSWORD` in `.env` does not change the role inside an existing volume (the PostgreSQL
  image sets it only on an empty one). Run `ALTER ROLE monitor PASSWORD '...'` inside `docker compose exec postgres psql -U monitor -d monitor`,
  put the same value in `.env`, then `docker compose up -d monitor`.
* *`master.key`:* cannot be rotated in this release (a single key file, no re-encryption command). Keep a safe copy of it.
* *The administrator's password:* Admin > Users.

**Time.** The host clock must be synchronised (chrony or systemd-timesyncd); the container shares the host clock and the monitor
raises clock-skew alarms for devices, not for itself.

## Database tests against the host

```bash
PW=$(ssh root@192.0.2.105 "grep '^POSTGRES_PASSWORD=' /opt/vdcm-monitor/.env | cut -d= -f2")
ssh -f -N -L 127.0.0.1:25432:127.0.0.1:15432 root@192.0.2.105
VDCM_TEST_DATABASE_URL="postgres://monitor:$PW@127.0.0.1:25432/monitor_test?sslmode=disable" \
  go test -tags=integration ./internal/store
```

The integration tests wipe the database they are pointed at: never use `monitor`.

## Live checks against a real vDCM (no credentials needed)

```bash
VDCM_LIVE_HOST=192.0.2.103 go test -tags=live -run Live -v ./internal/adapter/vdcm
```

## What is deployed today

The full application: sign-in and users, the device registry, discovery and correlation, alarms and incidents, services
and paths, metrics, notifications, reports, device tags, disk-space monitoring and the web UI, all served from one
binary. For installing on a new machine, upgrading and backing up, see [INSTALL.md](../INSTALL.md) and [docs/OPERATIONS.md](../docs/OPERATIONS.md). Kubernetes manifests
(Kustomize, with an NFS overlay) are in [`deploy/kubernetes`](kubernetes/README.md); they were applied to a k3s test cluster
(2026-11-15; smoke test, upgrade, roll back, restore and TLS pass; real node loss, adding a device and an Ingress not run). The Helm chart (`deploy/helm`) was designed but not built.

## Data retention

* **Metrics** (VictoriaMetrics): `VM_RETENTION` in `/opt/vdcm-monitor/.env` becomes `-retentionPeriod`. A bare number is months
  (`12` is a year), `90d`, `26w` and `1y` also work; unset means `90d`, so
  deploying without it changes nothing. A change needs `docker compose up -d victoriametrics`. The monitor cannot trim metrics by
  age: Admin > Data and retention shows the effective value it reads from VictoriaMetrics' `/flags`.
* **Database** (alarm history, incidents, path versions, health history, KPIs, audit results, mask hits, notification logs): periods are
  set in the UI (Admin > Data and retention) or with `PUT /api/v1/admin/retention`, and applied daily by the engine role.

## Disk space

Admin > System health > Disk space shows how much of the disk is free, how much PostgreSQL and VictoriaMetrics take, the
largest tables, how fast the free space is shrinking and an estimate of the time until it is full (labelled as an
estimate). The monitor raises `disk_space_low` (warning) and `disk_space_critical` (critical), and `disk_unknown`
(warning) when it cannot measure for 10 minutes. Thresholds and the cleanup switches are in the same place (administrator);
the defaults are warning below 20 % free or 10 GiB, critical below 10 % free or 5 GiB, cleared 3 points / 10 % above.
To be told by mail or chat, add `System` (category `system`) to a notification rule.

**How the free space is measured.** A container sees only its own filesystem, so the monitor is given the two data
volumes read-only and runs `statfs` on them. `VDCM_MON_DISK_PATHS=postgres=/mnt/pgdata,victoriametrics=/mnt/vmdata`
(set in `compose.yaml`, with the two `:ro` mounts). Volumes on the same filesystem are one disk and counted once. A
volume without a path falls back to what VictoriaMetrics reports about its own disk (`vm_free_disk_space_bytes`); PostgreSQL has
no such report, so without the mount its disk is shown as "not monitored" (a warning on the page, no alarm).

* **Compose (deploy-remote.sh):** nothing to do beyond `deploy/deploy-remote.sh root@HOST`; the compose file carries the mounts, the monitor
  container is recreated, PostgreSQL and VictoriaMetrics are not. On a host whose Docker daemon runs with SELinux labelling
  (`docker info` lists `selinux`), add `:z` to the two mounts if the page says a volume cannot be read; a daemon without labelling needs nothing.
* **Kubernetes:** [`deploy/kubernetes`](kubernetes/README.md) does not do this (its section 5.1 says why). To do it yourself, in the monitor pod mount the two PersistentVolumeClaims read-only
  at `/mnt/pgdata` and `/mnt/vmdata` (`readOnly: true`; a ReadWriteOnce claim can be shared by pods on the same node, so add a
  `podAffinity` toward the PostgreSQL and VictoriaMetrics pods) and set the same variable. Where that is impossible,
  VictoriaMetrics is still measured through its own report and PostgreSQL is reported as not monitored. For a managed
  PostgreSQL (RDS and the like) the provider's own storage alarm is the one to use.
* The sizes come from SQL (`pg_database_size` of every database of the server, plus the write-ahead log when the role may
  read it) and from VictoriaMetrics' `/metrics`. The history is stored in VictoriaMetrics as `vdcm_monitor_disk_*`; the alarms do not
  depend on it, so a full metrics store cannot silence them.

**What to do when it alarms.**

| Alarm | Meaning | Do |
|---|---|---|
| `disk_space_low` | the worst disk is below the warning threshold | Open the page: the split bar says whether PostgreSQL, VictoriaMetrics or something else holds the space. "Other" is the OS, logs, images and build cache (`docker system df`, `docker builder prune`). Plan growth: more disk, shorter retention. |
| `disk_space_critical` | below the critical threshold, or VictoriaMetrics went read-only | Act now. The monitor starts its own cleanup (below). Free space by hand: `docker builder prune`, `docker image prune`, old logs; shorten `VM_RETENTION` in `.env` and `docker compose up -d victoriametrics` (whole months of old metrics disappear within the hour); only then extend the disk. |
| `disk_unknown` | a disk could not be measured for 10 minutes | The mount or the metrics store is gone: check `VDCM_MON_DISK_PATHS`, `docker compose ps`, the mounts. A disk nobody can see can fill unnoticed. |

**Preventive cleanup** (only while the state is critical; Admin > System health > Disk space settings). One stage per cycle, at
least 30 minutes between stages that changed something, every action in the history, the audit log and the timeline. Default
on: apply the retention periods now; trim superseded service path versions (keeps the newest 20 per service and the last 14
days); trim finished notification deliveries and mask counters older than 30 days. Default off: trim old alarm and incident
history older than 60 days; vacuum full of small tables. Open alarms, unresolved incidents and the current state of anything are never touched, and
neither is the audit log. "Dry run" makes the automatic runs only report. Deleting rows makes space reusable inside PostgreSQL (it stops the
growth); only dropped partitions and the vacuum stage give disk space back to the filesystem. Metrics cannot be trimmed from the monitor: shortening the
retention needs a VictoriaMetrics restart, which is yours to do (`VM_RETENTION`). To see what a stage would do without
changing anything, press Preview on the page (engineer); Clean now needs an administrator.

**Adding disk.** Grow the volume or the logical volume and the filesystem (`lvextend -r`, or the PVC), then watch the free
percentage rise on the page: the alarm clears 5 minutes after the free space passes the threshold plus its margin.

## Serving the UI over TLS

Optional, off by default (`VDCM_MON_TLS=off`: plain HTTP, today's behaviour). The full guide, with the per-OS steps to trust the
certificate, is [docs/OPERATIONS.md section 12.1](../docs/OPERATIONS.md); in short:

* **`VDCM_MON_TLS=auto`**: the monitor makes a small private CA and a server certificate (ECDSA P-256, 365 days, renewed
  automatically) whose SubjectAltName lists every address in `VDCM_MON_TLS_HOSTS` plus `localhost`, `127.0.0.1` and `::1`.
  Both live in `/opt/vdcm-monitor/tls` (a bind mount of `./tls` at `/var/lib/vdcm-monitor/tls`, owned by uid 10001, keys 0600).
  Each device installs the CA once from `http://HOST:8080/tls`; the CA survives renewals, IP changes and upgrades.
  A self-signed setup cannot avoid the browser warning before that; there is no `Strict-Transport-Security` header with it.
* **`VDCM_MON_TLS=file`**: your own certificate and key (`VDCM_MON_TLS_CERT_FILE`, `VDCM_MON_TLS_KEY_FILE`), reloaded when
  replaced and on `SIGHUP`.
* **Reverse proxy** that terminates TLS: leave `VDCM_MON_TLS=off`, send `X-Forwarded-Proto: https`.

Deploy with it (the container cannot see the host's IP, so the script passes the one you deploy to; override with `--tls-hosts`):

```bash
VDCM_MON_TLS=auto deploy/deploy-remote.sh root@HOST           # or: deploy/deploy-remote.sh --tls root@HOST
deploy/deploy-remote.sh --tls --tls-hosts=192.0.2.105,monitor.example.net root@HOST
deploy/deploy-remote.sh --tls=off root@HOST                    # back to plain HTTP
```

The port stays 8080: with TLS on it speaks HTTPS, and plain HTTP on it is redirected (307) to HTTPS, except `/healthz`,
`/readyz` (so the container health check and the script's readiness wait, both plain HTTP to `127.0.0.1:8080`, keep working) and,
with `auto`, `/tls` and `/tls/ca.*` (the CA download). The monitor takes the client address from the TCP connection and does
not trust forwarding headers, so behind a proxy (or Docker's port mapping) every user shares one address in the audit log and in the
sign-in rate limit.
