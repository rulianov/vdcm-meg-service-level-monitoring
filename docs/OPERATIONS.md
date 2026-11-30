# Operations and reference guide

> **The step-by-step install is [INSTALL.md](../INSTALL.md)** (Docker Compose and Kubernetes). This guide is everything
> around it: where the monitor runs, prerequisites in detail, the configuration reference, upgrade and roll back, backup and
> restore, disk space, security and HTTPS, troubleshooting and uninstall. It was the install guide before the two were split;
> its sections 4 to 6 still describe the Compose install in full.

This guide says plainly what is tested and what is not. Read section 2 first: it tells you which operating system to pick.

Contents: 1 What you are installing · 2 Where it runs (Linux, macOS, Windows) · 3 Prerequisites · 4 Install on Linux with
Docker Compose · 5 First sign-in and first device · 6 Check that it works · 7 Configuration reference · 8 Install without
Docker · 9 Upgrade and roll back · 10 Backup and restore · 11 Disk space · 12 Security notes (12.1 HTTPS) · 13 Troubleshooting ·
14 Uninstall

---

## 1. What you are installing

Three processes, nothing else:

| Process | What it is | Listens on (default in the Compose file) |
|---|---|---|
| **monitor** | One Go program. It serves the web UI and the API, polls your devices, correlates services, raises alarms and sends notifications. Its roles (`api`, `collector`, `engine`, `notifier`) can run in one process or be split. | `8080` |
| **PostgreSQL 17** | Inventory, services, alarms, incidents, audit log, users, settings. | `5432` (published on `127.0.0.1:15432`) |
| **VictoriaMetrics** (single node, v1.155.0) | Metrics history. | `8428` (published on `127.0.0.1:18428`) |

The monitor only **reads** from your vDCM and MEG devices (REST API on `8443`, service metrics on `9123`, host metrics on
`9103`). Nothing is pushed to it, and the devices need no change except an account for the monitor.

The web UI is built into the monitor binary, so there is no separate web server.

## 2. Where it runs: Linux, macOS, Windows

| Platform | Status | Use it for |
|---|---|---|
| **Linux, Docker Compose** (amd64) | **Supported and tested.** This is how the lab runs it: Rocky Linux 9.6, Docker 29, Compose v5. | Production and lab |
| Linux, Docker Compose (arm64) | Builds, **not tested** | Trial |
| Linux, native (no Docker) | Builds, **not tested** as a whole; each part is portable (section 8) | If your site forbids Docker |
| macOS, Docker Desktop | **Not tested.** Works only if you build the monitor for the machine you run it on (section 4.3 note). | Trying it out |
| macOS, native | The monitor builds for `darwin/arm64`. **Not tested.** | Development |
| Windows, Docker Desktop (Linux containers) | **Not tested.** Same note as macOS. | Trying it out |
| Windows, native | The monitor builds for `windows/amd64`. **Not tested.** One feature is reduced (below). | Development |
| Kubernetes (Kustomize) | **Installed and smoke-tested on a k3s test cluster (2026-11-15): upgrade, roll back, restore, backup, TLS pass; real node loss, adding a device and an Ingress not run:** `deploy/kubernetes` ([guide](../deploy/kubernetes/README.md): image build and ECR, install, NFS, upgrade, backup). One monitor replica. | Trial on a test cluster first |
| Helm | **Not available.** There is no `deploy/helm` directory: the chart was designed (`docs/ARCHITECTURE.md` section 12.2) but never built. | — |

What "builds" means here: the checks for this guide cross-compiled the monitor for `linux/amd64`, `linux/arm64`,
`darwin/arm64` and `windows/amd64` without error. Nobody has run it as a service on macOS or Windows, so treat those as
unproven.

**Is there a dependency on Linux?** The monitor itself is plain Go with no operating-system libraries (`CGO_ENABLED=0`),
so it does not need Linux. The things that tie a deployment to Linux are around it:

* The deployment scripts (`deploy/deploy-remote.sh`) are bash and use `ssh`, `tar`, `openssl`, `curl`. On Windows you
  would run them in WSL or Git Bash.
* The Compose file and the container image are Linux containers.
* **Disk-space monitoring** (System health) measures the real disk with `statfs`, which exists on Linux and macOS but
  not on Windows. On a native Windows install the page still works, but it can only use VictoriaMetrics' own report of
  its disk and shows PostgreSQL's disk as "not monitored".

**Recommendation:** run production on Linux with Docker Compose. Use macOS or Windows for development or a quick look.

## 3. Prerequisites

### 3.1 The machine that runs the monitor (the "host")

* A 64-bit Linux server. Tested: 16 CPU, 23 GB RAM, but the lab load (9 devices) uses a small fraction of that.
  Size for your fleet, not for the lab: see section 11.
* **Docker Engine with Compose v2** (the `docker compose` command, not the old `docker-compose`). The Compose file uses
  the top-level `name:` key and `depends_on` with `condition: service_healthy`, so you need a recent Compose v2. Tested
  with Docker 29 / Compose v5.
* Internet access to pull three images on first start, or load them yourself on an offline host:
  `alpine:3.21`, `postgres:17-alpine`, `victoriametrics/victoria-metrics:v1.155.0`. Building the monitor image also runs
  `apk add ca-certificates tzdata` inside `alpine:3.21` (`deploy/compose/Dockerfile.prebuilt`), so the host needs access to an
  Alpine package mirror once; the layer is cached for later deploys. An offline host has no supported way to run the build as written.
* `curl`, `openssl`, `sed`, `tar` (the deploy script uses them on the host).
* **Disk:** the monitor's own data is small (the lab, with 9 devices after about 3 days, holds roughly 350 MB of
  PostgreSQL and 230 MB of VictoriaMetrics), but give it its own filesystem or a volume you watch. See section 11.
* **Clock:** the host and all devices should use NTP. Alarm times come from devices, and the monitor reports a device
  clock that has drifted.

### 3.2 The machine that builds it (the "build machine")

The repository does not ship a prebuilt image or binary, so someone has to build once. This can be the host itself or
your laptop.

* **Go 1.27.3** (the version in `go.mod`; a newer Go is fine, an older one will refuse to build).
* **Node.js and npm** to build the UI. The build here uses Node 26.13; older Node versions may work but are untested.
* `make`, `bash`, `ssh` (key-based, no password prompt: the script uses `BatchMode`), `tar`.
* Nothing else: no C compiler (the binary is built with `CGO_ENABLED=0`).

### 3.3 Network

| From | To | Port | Why |
|---|---|---|---|
| monitor | each vDCM / MEG device | `8443/tcp` | REST API (inventory, alarms, settings) |
| monitor | each device | `9123/tcp` | service metrics |
| monitor | each device | `9103/tcp` | host metrics |
| users | monitor | `8080/tcp` | the web UI and API (see section 12 before opening this) |
| monitor | your mail server, webhook targets | as configured | notifications |
| monitor | PostgreSQL, VictoriaMetrics | internal to Compose | no outside access needed |

Do not publish PostgreSQL or VictoriaMetrics beyond `127.0.0.1`: they have no user login.

### 3.4 A device account

The monitor signs in to each device with an account you create on the device.

* A **Rest guest** account is enough to monitor most things. A guest gets `403` on the decode endpoints, so a device that
  decodes to SDI/HDMI will show a limited inventory for decode services. The monitor knows this and does not raise an
  alarm for that `403` alone.
* A **Rest user** account sees the decode endpoints too.
* Device passwords are stored encrypted in the monitor's database and are never shown again after you enter them.

## 4. Install on Linux with Docker Compose

To run a ready-made image from a registry instead of building one, with every setting in one `.env` file, follow
[deploy/docker-compose/README.md](../deploy/docker-compose/README.md) (its own directory, scripts and upgrade command). The rest of
this section is the install that builds its image.

There are two ways to the same result. Both create the same layout on the host:

```
/opt/vdcm-monitor/
  compose.yaml
  Dockerfile.prebuilt
  vdcm-monitor            the Linux binary
  .env                    database password, image tag, retention, TLS and bind settings (mode 600)
  .env.example            the template the script copies on the first run
  .dockerignore           keeps secrets/, tls/ and backups out of the image build context
  secrets/
    master.key            32 random bytes, encrypts device passwords (mode 600)
    admin_password        the first administrator's password (readable only by the container user)
  tls/                    the generated CA and certificate (TLS mode auto), or your own (mode file); mode 700, owner 10001
  restore.sh              dumps, verifies and restores the database (section 10)
  backup-job/backup.sh    the script of the `backup` service (daily dump)
  backups/                database dumps and configuration archives; mode 700, owner 70 (the postgres user the backup service runs as)
```

The two data volumes (`pgdata`, `vmdata`) are Docker named volumes, not folders under `/opt/vdcm-monitor`: they live in
`/var/lib/docker/volumes/vdcm-monitor_pgdata` and `..._vmdata`. `docker compose down -v` and `docker volume rm` delete them.

### 4.1 Way A: the deploy script (recommended)

The script builds on your machine and installs on a host over SSH. This is exactly how the lab is deployed.

```bash
git clone <this repository> && cd <repository>       # or unpack the source
deploy/deploy-remote.sh root@HOST_OR_IP              # default dir /opt/vdcm-monitor
deploy/deploy-remote.sh admin@HOST /srv/monitor      # another user and directory
```

What it does, in order:

1. `make web`: builds the UI and embeds it in the program.
2. Builds the monitor for **linux/amd64** (see the arm64 note below), stamping a version tag from the UTC time.
3. **Backs up before anything changes** (an existing install only): copies `restore.sh` to the host and runs it to take
   `backups/predeploy-TAG.dump` (`pg_dump -Fc`, then checked with `pg_restore --list`) and `backups/predeploy-TAG.config.tgz`
   (`.env`, `secrets/`, `tls/`; it contains secrets and is never printed). It keeps the newest 7 of each (`--keep=N`).
   **The deploy stops, with nothing copied, built, started or migrated, if the dump fails, if the dump cannot be read back,
   or if the host's free disk is smaller than the database plus a 2 GiB margin** (`--min-free-mb=N`). A first install has
   no database and nothing to dump. `--no-backup` skips the step with a warning; use it only when you know why.
4. Copies the binary and the Compose files to the host over `ssh` + `tar`.
5. On the host, on the **first run only**: creates `.env` with a random PostgreSQL password, `secrets/master.key`
   (32 random bytes), and `secrets/admin_password` (24 random characters). Later runs keep all three. Creates `backups/`.
6. Sets the image tag in `.env`, **builds the image on the host** (`docker build -f Dockerfile.prebuilt -t vdcm-monitor:TAG .`),
   runs `docker compose up -d`, restarts the `backup` service so that it reads its current script, and waits up to two
   minutes for `/readyz`.
7. Removes images of old deploys beyond the newest 5 (`--keep-images=N`; the running tag and the previous one stay).

At the end it prints the dump it took, the exact restore command, and the rollback command. To go back to an earlier build:
`deploy/deploy-remote.sh --rollback TAG` (section 9.3).

Options for the backup step: `--no-backup`, `--keep=N` (or `VDCM_MON_BACKUP_KEEP`), `--min-free-mb=N` (or `VDCM_MON_BACKUP_MIN_FREE_MB`),
`--keep-images=N` (or `VDCM_MON_KEEP_IMAGES`); `--help` lists them all.

The user you connect as must be able to run `docker`. The default is `root`. Add `--tls` (or set `VDCM_MON_TLS=auto`) to serve
HTTPS with a generated certificate for the host's address: section 12.1.

**The host is arm64?** The script has `GOARCH=amd64` written into it. Change that one line, or use Way B.

### 4.2 Way B: by hand, on the host itself

Use this if you cannot SSH from a build machine, or the host is not amd64.

```bash
# 1. Build the program (on any machine with Go and Node; target the host's architecture)
make web
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$(date -u +%Y%m%d-%H%M%S)" -o vdcm-monitor ./cmd/vdcm-monitor

# 2. Put the files on the host
sudo mkdir -p /opt/vdcm-monitor/secrets /opt/vdcm-monitor/tls /opt/vdcm-monitor/backups
sudo cp vdcm-monitor deploy/compose/compose.yaml deploy/compose/Dockerfile.prebuilt deploy/compose/.env.example deploy/compose/.dockerignore deploy/restore.sh /opt/vdcm-monitor/
sudo cp -R deploy/compose/backup-job /opt/vdcm-monitor/
cd /opt/vdcm-monitor

# 3. Secrets (first install only)
sudo sed "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(openssl rand -hex 24)/" .env.example | sudo tee .env >/dev/null
sudo chmod 600 .env
sudo head -c 32 /dev/urandom | sudo tee secrets/master.key >/dev/null
openssl rand -base64 24 | tr -d '=+/\n' | head -c 24 | sudo tee secrets/admin_password >/dev/null
sudo chown -R 10001:10001 secrets && sudo chmod 700 secrets && sudo chmod 600 secrets/master.key
sudo chown 10001:10001 tls && sudo chmod 700 tls        # for optional HTTPS (section 12.1); the mount needs the directory
sudo chown 70:70 backups && sudo chmod 700 backups      # the backup service runs as the postgres user (uid 70)
sudo chmod +x restore.sh

# 4. Start. The image is built by this command, not by Compose (compose.yaml has no build section on purpose, section 9.3)
TAG=$(date -u +%Y%m%d-%H%M%S)
sudo sed -i "s/^VDCM_MON_TAG=.*/VDCM_MON_TAG=$TAG/" .env
sudo docker build -q -f Dockerfile.prebuilt -t "vdcm-monitor:$TAG" .
sudo docker compose up -d
curl -s http://127.0.0.1:8080/readyz
```

`10001` is the user the monitor runs as inside its container. If `secrets/` is not owned by it, the monitor cannot read
the key and will not start.

### 4.3 macOS and Windows with Docker Desktop (trial only)

Follow Way B inside a shell (WSL on Windows). **Build the program for the machine the containers run on:** on Apple
silicon use `GOARCH=arm64`; the deploy script's `amd64` binary would run under emulation or not at all. Everything else
is the same. This path is untested.

### 4.4 SELinux

The Compose file mounts `secrets/`, `tls/`, `backups/` and `backup-job/` with `:z`, which relabels them on SELinux hosts. The disk-space mounts
(`pgdata` and `vmdata`, read-only) do not need it on the lab, whose Docker does not label containers. If your Docker
daemon does use SELinux labels and the System health page reports "disk unknown", add `:z` to those two mounts.

## 5. First sign-in and first device

By default the monitor listens on the host's loopback only, so reach it through a tunnel from your own computer:

```bash
ssh -N -L 8080:127.0.0.1:8080 root@HOST_OR_IP
```

Open <http://127.0.0.1:8080>. Sign in as **`admin`**. The password is in `secrets/admin_password` on the host:

```bash
ssh root@HOST_OR_IP cat /opt/vdcm-monitor/secrets/admin_password
```

Then, in the web UI:

1. **Admin → Users:** change the administrator's password (and create named accounts for your team; the roles are viewer, operator,
   engineer and admin, each able to do more than the one before). The file stays as it was; it is only used to create the first account.
   The rules for a new password (12 characters, three kinds of character unless 20 or more, and so on) are the default of
   **Admin → Password policy**. In a lab an administrator can relax them, down to a one-character password (the **Simple preset**
   button); the change is effective at once, does not affect existing passwords or sign-in, and the page warns that weak passwords
   can be guessed quickly. Keep the UI off the public internet if you do.
2. **Devices → Add device:** give it a name, the management address, and the REST account (section 3.4). Choose the
   type (vDCM or MEG). Add tags such as `lab` or a site name: the tag switcher in the top bar filters every page by
   them. Leave the ports at their defaults (`8443`, `9123`, `9103`) unless the device uses others. Press **Test
   connection** before saving: in the default `pinned` certificate mode the form will not save until you have run the
   test and reviewed the device's certificate. (For many devices there is an Excel import on the same page.)
3. Wait about five minutes. The first discovery builds the inventory, correlation links the devices, and services appear
   under **Services**. Each device is read again every five minutes.
4. **Notifications** (top-level menu): add a channel (email, Slack, Teams, Telegram or webhook) and a rule if you want to be told about alarms. How to set it up and what to recommend (rules, grouping against alarm storms, email and Exchange): [GUIDE_NOTIFICATIONS.md](GUIDE_NOTIFICATIONS.md).
5. **Admin → System health:** check the disk figures (section 11). Admin sections need the engineer role or higher; Users
   and Data and retention need admin.

If a device uses a self-signed certificate, the monitor pins its fingerprint the first time you test the connection
(the default `pinned` mode) and warns you if it changes.

## 6. Check that it works

On the host:

```bash
cd /opt/vdcm-monitor
docker compose ps                         # all three: Up, monitor and postgres "healthy"
curl -s http://127.0.0.1:8080/healthz     # the process is alive
curl -s http://127.0.0.1:8080/readyz      # {"status":"ok","checks":{"database":"ok","schema":"ok","tsdb":"ok"}}
docker compose logs --tail 50 monitor     # JSON lines; look for level ERROR
```

`/readyz` returns `ok` only when the database, the schema and the metrics store all answer.

## 7. Configuration reference

All settings are environment variables (the Compose file sets them), or a YAML file given with `--config`. Environment
variables win over the file.

| Variable | Default | Meaning |
|---|---|---|
| `VDCM_MON_DATABASE_URL` | none, **required** | PostgreSQL connection string |
| `VDCM_MON_TSDB_URL` | none | VictoriaMetrics base URL. Without it the monitor runs without metrics history. |
| `VDCM_MON_TSDB_EXTRA_URLS` | none | more VictoriaMetrics URLs to write to |
| `VDCM_MON_TSDB_BUFFER_MB`, `VDCM_MON_TSDB_BUFFER_AGE` | 256 MB, 10 min | how much unsent metric data is held in memory **per store** while it is down, and how old it may get before it is dropped. One device's scrapes are about 1.7 MB a minute, so 256 MB covers 10 minutes only for a few dozen devices; a larger fleet loses the oldest data sooner (measured by the 2026-11-13 audit, `docs/AUDIT_2026-11-13.md`). |
| `VDCM_MON_MASTER_KEY_FILE` | none, **required** | path to the 32-byte key that encrypts device passwords |
| `VDCM_MON_LISTEN_ADDR` | `:8080` | address of the web UI and API |
| `VDCM_MON_ROLES` or `--roles` | all four | `api`, `collector`, `engine`, `notifier`, comma separated |
| `VDCM_MON_AUTO_MIGRATE` | off (the Compose file sets it to `true`) | apply database changes at start-up |
| `VDCM_MON_BOOTSTRAP_ADMIN_USER` | none | first administrator's name, created only if no user exists |
| `VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE` | none | file with that password (`..._PASSWORD` takes it inline) |
| `VDCM_MON_TLS` | `off` (`file` if a certificate file is set) | `off`, `auto` (generated CA and certificate) or `file` (your certificate): section 12.1 |
| `VDCM_MON_TLS_HOSTS` | none | `auto`: the IP addresses and names to put in the certificate, comma separated (plus `localhost`, `127.0.0.1`, `::1`) |
| `VDCM_MON_TLS_DIR` | `/var/lib/vdcm-monitor/tls` | `auto`: where the CA and certificate are kept (keys mode 0600); must survive restarts |
| `VDCM_MON_TLS_DETECT` | `auto` | `auto`: also add this machine's host name and IPv4 addresses, except inside a container; `true`, `false` |
| `VDCM_MON_TLS_CERT_FILE`, `VDCM_MON_TLS_KEY_FILE` | none | `file`: your certificate (with chain) and key, PEM, both or neither; reloaded when replaced and on `SIGHUP` |
| `VDCM_MON_TLS_RELOAD_INTERVAL` | `1m` | `file`: how often the files are checked for a replacement |
| `VDCM_MON_TLS_HSTS` | `auto` | `Strict-Transport-Security`: `auto` (sent over TLS except with a generated certificate), `on`, `off` |
| `VDCM_MON_COOKIE_SECURE` | `auto` | `auto`, `always` or `never` |
| `VDCM_MON_PUBLIC_BASE_URL` | none | the address users type, for links in notifications |
| `VDCM_MON_BLOB_DIR` | none | reserved: the setting is read, but nothing in this release stores or reads blobs, so leave it unset |
| `VDCM_MON_DISK_PATHS` | none | the data folders to measure: `postgres=/mnt/pgdata,victoriametrics=/mnt/vmdata` (the Compose file sets it) |
| `VDCM_MON_DISK_SHARED` | none | for a deployment that cannot mount the data folders (Kubernetes): `postgres=victoriametrics` says PostgreSQL is on the same disk as the metrics store, so the Disk space page shows one disk with the metrics store's own free-space report and PostgreSQL is no longer "not monitored". The monitor cannot check it: set it only when the two folders are on one filesystem; leave it unset otherwise. A directory in `VDCM_MON_DISK_PATHS` always wins over it |
| `VDCM_MON_UPGRADE_DIR` | none | where uploaded device software packages are kept (the Upgrades page); empty: uploads are off. The Compose file sets `/var/lib/vdcm-monitor/upgrades` (host folder `./upgrades`); on Kubernetes use the `upgrades` component. See 11.1 |
| `VDCM_MON_UPGRADE_MAX_BYTES` | 4 GiB | largest package accepted |
| `VDCM_MON_UPGRADE_MIN_FREE_BYTES` | 2 GiB | free space that must stay on the package disk after an upload; a new upload and each chunk are refused below it |
| `VDCM_MON_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `VDCM_MON_SHUTDOWN_GRACE` | 15 s | time allowed to finish work on stop |
| `VDCM_MON_NOTIFY_ALLOW_LOOPBACK` | `false` | `true` lets notification channels (webhook, SMTP) reach `127.0.0.0/8`; for a local mail catcher in development |
| `VDCM_MON_NOTIFY_BLOCK_PRIVATE` | `false` | `true` also blocks private ranges (RFC 1918, unique-local, CGNAT) for channels. Loopback, link-local and cloud metadata addresses are always blocked; private ranges are allowed by default because mail relays and chat gateways usually live there. Note that this includes the other containers of the Compose network (`victoriametrics:8428`, `postgres:5432`): an engineer who can create a webhook channel can make the monitor send an HTTP POST to them. Set it, with `VDCM_MON_NOTIFY_ALLOW_HOSTS`, where that matters. |
| `VDCM_MON_NOTIFY_ALLOW_HOSTS` | none | comma separated host names (`smtp.example.com`, `*.example.com`) and addresses; when set, channels may reach only these |
| `VDCM_MON_ALLOW_LOOPBACK_TARGETS` | `false` | `true` lets vDCMs be registered on `127.0.0.0/8` (the simulator, development). Never in production. |
| `VDCM_MON_BUILD_TAG` | none | only labels the build in the self-monitoring output (System health) |

Settings in `/opt/vdcm-monitor/.env` (read by Compose):

| Variable | Default | Meaning |
|---|---|---|
| `POSTGRES_PASSWORD` | random on first install | the database password |
| `VDCM_MON_TAG` | set by the deploy script | the image version that runs |
| `VDCM_MON_LOG_LEVEL` | `info` | log level |
| `VDCM_MON_TLS`, `VDCM_MON_TLS_HOSTS`, `VDCM_MON_TLS_CERT_FILE`, `VDCM_MON_TLS_KEY_FILE`, `VDCM_MON_TLS_HSTS` | `off` | HTTPS, section 12.1. The deploy script sets the first two with `--tls`. Changing them needs `docker compose up -d monitor`. |
| `VDCM_MON_BIND` | `127.0.0.1` | where the web UI listens on the host: `127.0.0.1` (this host only, use an SSH tunnel) or `0.0.0.0` (every interface). Changing it needs `docker compose up -d monitor`. |
| `VM_RETENTION` | `90d` | how long metrics are kept (a bare number is months; `90d`, `26w`, `1y` also work). Changing it needs `docker compose up -d victoriametrics`. |
| `BACKUP_TIME`, `BACKUP_KEEP`, `BACKUP_MIN_FREE_MB` | `02:30` (UTC), `7`, `2048` | the `backup` service (Compose only, set in `.env`, section 10): when the daily dump runs, how many are kept, and the free disk it requires on top of the database size. Changing them needs `docker compose up -d backup`. |
| `BACKUP_VM_SNAPSHOT`, `BACKUP_VM_SNAPSHOT_KEEP` | `off`, `2` | `on` also takes a VictoriaMetrics snapshot after each dump (section 10). |

Retention of alarm history, incidents, path versions and so on is set in the UI under **Admin → Data and retention**.

## 8. Install without Docker

Only if you must. This path has **not been tested end to end**; each part is standard.

1. **PostgreSQL 17** (native packages exist for Linux, macOS and Windows). Create a database `monitor` and a role that
   owns it. The System health disk page reads the write-ahead-log size with `pg_ls_waldir()`, which needs a superuser
   or membership in the `pg_monitor` role: grant `pg_monitor` if you use a restricted role.
2. **VictoriaMetrics single node v1.155.0** (release binaries exist for Linux, macOS and Windows). Run it with a data
   path and a retention, for example:
   `victoria-metrics -storageDataPath=/var/lib/vm -retentionPeriod=90d -httpListenAddr=127.0.0.1:8428`
3. **The monitor:** build it (section 4.2, with your own `GOOS`/`GOARCH`), create a 32-byte key file, and start it:

```bash
export VDCM_MON_DATABASE_URL='postgres://monitor:SECRET@127.0.0.1:5432/monitor?sslmode=disable'
export VDCM_MON_TSDB_URL='http://127.0.0.1:8428'
export VDCM_MON_MASTER_KEY_FILE=/etc/vdcm-monitor/master.key
export VDCM_MON_AUTO_MIGRATE=true
export VDCM_MON_BOOTSTRAP_ADMIN_USER=admin
export VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE=/etc/vdcm-monitor/admin_password
export VDCM_MON_DISK_PATHS='postgres=/var/lib/postgresql,victoriametrics=/var/lib/vm'
./vdcm-monitor
```

On Windows PowerShell set the same names with `$env:NAME = 'value'` and run `.\vdcm-monitor.exe`. To run as a service use
your platform's service manager (systemd, launchd, a Windows service wrapper); the repository ships none. Keep the key
file readable only by the account that runs the monitor.

For HTTPS add `export VDCM_MON_TLS=auto` and `export VDCM_MON_TLS_DIR=/var/lib/vdcm-monitor/tls` (a directory the account can
write; keep it across upgrades), as in section 12.1. Outside a container the monitor puts the machine's host name and IPv4
addresses into the certificate by itself; add other names or IPv6 addresses with `VDCM_MON_TLS_HOSTS`.

## 9. Upgrade and roll back

### 9.1 Upgrade

The monitor applies database changes itself at start-up (`VDCM_MON_AUTO_MIGRATE=true`). PostgreSQL and VictoriaMetrics
are not touched by a normal upgrade, and `.env` and `secrets/` are kept.

1. **Back up first.** The deploy script does this itself (section 4.1, step 3): a checked database dump and a copy of `.env`,
   `secrets/` and `tls/`, taken before the new image is built or started, and it refuses to go on without them. By hand
   (Way B), on the host: `./restore.sh dump --label predeploy --config` (section 10).
2. Get the new source and run the deploy script again:

```bash
deploy/deploy-remote.sh root@HOST_OR_IP
```

   By hand (Way B): build the new binary, copy it over `/opt/vdcm-monitor/vdcm-monitor`, then on the host build the image under
   a new tag and start it:

```bash
TAG=$(date -u +%Y%m%d-%H%M%S)
sed -i "s/^VDCM_MON_TAG=.*/VDCM_MON_TAG=$TAG/" .env
docker build -q -f Dockerfile.prebuilt -t "vdcm-monitor:$TAG" .
docker compose up -d
```

3. Check it as in section 6. Also check the schema version:

```bash
docker compose exec monitor /usr/local/bin/vdcm-monitor migrate status    # version=30 pending=false (30 is this release's newest migration; it rises with releases)
docker compose exec monitor /usr/local/bin/vdcm-monitor --version         # the build tag that is running
```

**The deploy script overwrites `compose.yaml` and `.env.example` on the host** (it copies them from the repository on every
run). Make changes to the Compose file (an image tag, `:z` on a mount, resource limits) in `deploy/compose/compose.yaml` in the
repository, not on the host, or the next deploy undoes them. `.env` and `secrets/` are never overwritten. When a deploy
changes the definition of the PostgreSQL or VictoriaMetrics service in that file, Compose recreates that container once
(the data volume is kept; a few seconds of restart).

If the script ends with `ERROR: /readyz did not answer ok within two minutes`, the new monitor did not start: read
`docker compose logs --tail 100 monitor`. The previous image is still on the host, and the script printed the dump it took and
the rollback command (section 9.3).

What to expect: the monitor container restarts, which takes a few seconds. Collection pauses during that time and
metrics have a short gap; nothing else is lost. There is one monitor, so an upgrade is not zero-downtime.

### 9.2 Upgrading PostgreSQL or VictoriaMetrics themselves

* **VictoriaMetrics:** change the image tag in `deploy/compose/compose.yaml` in the repository (a change made only on the host
  is overwritten by the next deploy), copy it over, then `docker compose up -d victoriametrics`. Read its release
  notes first; stay within a version that can read the old data.
* **PostgreSQL major version** (17 to 18): not an in-place upgrade. Dump, start the new version on an empty volume, restore.
  Plan it as a separate maintenance task.

### 9.3 Roll back

There is **no single-step rollback** of the database. Database changes only move forward in normal use, and
`vdcm-monitor migrate down` is deliberately blunt: **it reverts every migration back to an empty schema.** It exists for
tests. Do not run it on a database you care about. An older build running on a database that a newer build has migrated
may fail or misbehave; going back safely means restoring the dump taken before that deploy, which loses what was recorded since.

The deploy script keeps the images of the newest 5 deploys (`--keep-images=N`) and `compose.yaml` has no `build:` section,
so an old tag can only ever mean the image that was built under it: Compose will not build one from the binary on the host
(which is the new version), it fails with "No such image". To go back, from the build machine:

```bash
deploy/deploy-remote.sh --rollback 20261105-093000 root@HOST_OR_IP          # prints what follows and changes nothing (exit 2)
deploy/deploy-remote.sh --rollback 20261105-093000 --restore root@HOST_OR_IP
deploy/deploy-remote.sh --rollback 20261105-093000 --keep-database root@HOST_OR_IP
```

* The tag must be an image that is on the host (`docker images vdcm-monitor`); an unknown tag is refused and the available tags are listed.
* Without `--restore` or `--keep-database` it only prints the warning, the dump taken before the deploy that replaced that
  tag (`backups/predeploy-<newer tag>.dump`, found through `backups/pre-deploy.log`) and the exact restore command.
* `--restore` takes a safety dump of the current database (`backups/prerestore-*.dump`), stops the monitor, restores that
  dump, and starts the old tag.
* `--keep-database` starts the old tag on the database as it is. That is only safe when the upgrade you are leaving changed no
  schema, or when you have checked that the old build accepts it (`docker compose exec monitor /usr/local/bin/vdcm-monitor migrate status`).
* The deploy script's own wait for `/readyz` applies; the rollback ends with an error if the old build does not become ready.

By hand: `docker compose stop monitor`; restore a dump (section 10); `docker images vdcm-monitor` and check that the tag you
want is in the list; set `VDCM_MON_TAG=<tag>` in `.env`; `docker compose up -d --no-build monitor`; then
`docker compose exec monitor /usr/local/bin/vdcm-monitor --version`.

Anything recorded after the upgrade (alarms, audit entries) is lost with the restore.

## 10. Backup and restore

What to keep:

| What | Where | How |
|---|---|---|
| PostgreSQL | the `pgdata` volume | the `backup` service (daily), the deploy script (before each upgrade), or `./restore.sh dump` |
| **`secrets/master.key`** | `/opt/vdcm-monitor/secrets/` | the deploy script archives it with `.env` and `tls/` (below); copy that archive somewhere other than the host |
| `.env` | `/opt/vdcm-monitor/` | the same archive (database password, tag, TLS and bind settings) |
| `tls/` | `/opt/vdcm-monitor/tls/` | the same archive: with `VDCM_MON_TLS=auto` it holds the CA that every browser trusts and `ca.key` |
| Metrics | the `vmdata` volume | optional: a VictoriaMetrics snapshot after each dump (below), or copy the volume while VictoriaMetrics is stopped |

**Do not lose `master.key`.** Device passwords are encrypted with it. A database restored without the matching key
cannot read them, and you would have to enter every device password again.

**What runs by itself.**

* **The `backup` service** (in `compose.yaml`) writes `backups/daily-YYYYMMDD-HHMMSS.dump` once a day at 02:30 UTC and keeps the
  newest 7. It also takes a dump at its first start and whenever the last one is older than a day (the container was down). It
  checks each dump with `pg_restore --list`, refuses to run when the free disk is smaller than the database plus 2 GiB, retries a
  failed dump after an hour, and shows `unhealthy` in `docker compose ps` when the newest dump is older than 26 hours. It publishes no port, runs as the
  `postgres` user without capabilities and with a read-only root filesystem, and has 0.5 CPU, 512 MiB and rotated logs.
  Settings in `.env` (all optional): `BACKUP_TIME` (HH:MM UTC), `BACKUP_KEEP`, `BACKUP_MIN_FREE_MB`; then `docker compose up -d backup`.
  A dump now: `docker compose exec backup /bin/sh /job/backup.sh --once`.
  It does not copy `.env`, `secrets/` or `tls/` (it cannot read them), and its dumps sit on the same host: **copy `backups/` to another machine.**
* **The deploy script** takes `backups/predeploy-TAG.dump` and `backups/predeploy-TAG.config.tgz` before each upgrade (section 4.1).
  The archive contains `master.key`, `.env` and the CA key: treat it like the key itself, and keep a copy off the host.
* **VictoriaMetrics snapshot (optional, off by default):** `BACKUP_VM_SNAPSHOT=on` in `.env` makes the backup service ask
  VictoriaMetrics for a snapshot after each dump and keep the newest `BACKUP_VM_SNAPSHOT_KEEP` (2). A snapshot is hard links inside the
  `vmdata` volume: cheap and consistent, good against a bad upgrade or delete, **no use against losing the disk**, and old snapshots hold
  disk space that VictoriaMetrics could otherwise reclaim, so keep few. Restoring one is not scripted: stop VictoriaMetrics and
  use its `vmrestore` tool with `-src=fs:///storage/snapshots/NAME` (VictoriaMetrics documentation). Metrics are history; losing them leaves charts empty.

**`restore.sh`** (next to `compose.yaml`; run on the host in `/opt/vdcm-monitor`):

```bash
./restore.sh list                                   # the dumps in backups/
./restore.sh dump --label manual                    # a dump now: checked, mode 600; add --config for the .env/secrets/tls archive
./restore.sh verify latest                          # prove a dump is usable: pg_restore --list, then a restore into a scratch database
./restore.sh verify --list-only backups/daily-20261113-023000.dump     # only pg_restore --list
./restore.sh restore --dry-run backups/predeploy-20261113-101500.dump  # check the file, print the plan, change nothing
./restore.sh restore backups/predeploy-20261113-101500.dump            # asks you to type "restore"; --yes skips the question
```

`verify` creates a scratch database named `restore_verify_*`, restores the dump into it, counts the tables and reads the schema
version, and drops it again; the real database is never touched. It needs free disk about the size of the database again, and
checks. **Do this once before you need it**, and again after a PostgreSQL upgrade.

`restore` takes a safety dump of the database it is about to replace (`backups/prerestore-*.dump`; `--no-safety-dump` skips it),
stops the monitor and backup services, drops and creates the database, loads the dump (`pg_restore --no-owner`), and leaves
the monitor stopped unless you add `--start`; then `docker compose up -d monitor backup`. Everything written to the
database after the dump was taken is lost. The monitor migrates forward at start, so a dump from an older version gets the new schema; for
an older build set the tag first (section 9.3).

A restore does not need the old `.env` password to match anything but the PostgreSQL container: the dump holds no role
passwords (`--no-owner`), the role `monitor` is created by the container from `POSTGRES_PASSWORD` in `.env`. On a new host,
run the first install (section 4) so that the volumes, `.env` and `secrets/` exist, put the saved `master.key` in `secrets/`
(owner 10001, mode 600) **before** the first start (the install creates a new one, which cannot read the restored device
passwords), copy the dump into `backups/`, then `./restore.sh restore backups/FILE`.

Without the script, the same by hand (this replaces the database content):

```bash
cd /opt/vdcm-monitor
docker compose exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -Fc "$POSTGRES_DB"' > backup-$(date -u +%Y%m%d-%H%M%S).dump
docker compose stop monitor backup
docker compose exec -T postgres sh -c 'dropdb -U "$POSTGRES_USER" --force "$POSTGRES_DB" && createdb -U "$POSTGRES_USER" "$POSTGRES_DB"'
docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --no-owner' < backup-YYYYMMDD-HHMMSS.dump
docker compose up -d monitor backup
```

The Kubernetes overlay has its own CronJob for this (`deploy/kubernetes`); the Compose service is its counterpart.

## 11. Disk space

**Admin → System health → Disk space** shows how much space is free, how much PostgreSQL and VictoriaMetrics hold, the
biggest tables, the growth per day and an estimate of when the disk fills (an estimate at the current rate, not a
promise). It raises `disk_space_low` (warning) and `disk_space_critical` (critical), and `disk_unknown` if it cannot
measure.

Defaults (change them on the page, as administrator):

* Warning below 20 % free or 10 GiB. Critical below 10 % free or 5 GiB.
* Preventive cleanup runs only while the disk is critical, in stages, and **starts in the safe stages only**. A dry-run
  mode and a per-stage switch exist. It never deletes data of an open alarm or incident.

What a cleanup does and does not free is explained on the page: deleting rows makes space reusable inside PostgreSQL;
only dropping data files or a vacuum of a small table gives space back to the disk. It cannot shorten VictoriaMetrics
retention, which is a start-up setting (`VM_RETENTION`); lowering it is the real lever when the disk fills.

How big to plan: measured on the lab, with 9 devices after about three days, PostgreSQL held about 350 MB (alarm
history is its biggest table) and VictoriaMetrics about 230 MB at the default 90-day retention setting. Metrics grow
with the number of devices and services, so scale from your own figures after a week of running: read the growth per
day on the System health page, multiply by your retention, and add headroom. Do not rely on the lab numbers for a
200-device site.

The measurement needs the two data folders mounted read-only into the monitor, which the Compose file already does
(`pgdata:/mnt/pgdata:ro`, `vmdata:/mnt/vmdata:ro`, and `VDCM_MON_DISK_PATHS`). If you use your own volumes, mount them
the same way and set the variable.

### 11.1 Upgrade packages

The **Upgrades** page (administrators upload, start and cancel; engineers follow) keeps each uploaded vDCM installer
(2-3 GB) as a file in `VDCM_MON_UPGRADE_DIR`, not in the database. Compose: the host folder `./upgrades` next to
`compose.yaml` (the deploy script creates it for uid 10001). Kubernetes: add `../../components/upgrades` to the overlay
(a 10 GiB volume; the root filesystem of the container is read-only, so without it uploads are off).

* The page shows the free space of that disk and refuses a package that would leave less than
  `VDCM_MON_UPGRADE_MIN_FREE_BYTES` free. **On the lab host (about 15 GB free) one package fits: delete it after the
  upgrade** (trash icon on the page; devices are not touched). It shares the disk with PostgreSQL and VictoriaMetrics,
  so a full package disk is a full database disk.
* An interrupted upload resumes: choose the same file again and the page continues where it stopped.
* The settings backups pulled before each upgrade are small and stay in the database (newest 20 per device), so the
  nightly database backup has them.
* The monitor's own predeploy archive does not include `./upgrades`; packages can be uploaded again.

## 12. Security notes

* **Loopback by default.** The Compose file publishes every port on `127.0.0.1` only (the UI's address can be changed, below). The UI has a login, but
  PostgreSQL and VictoriaMetrics do not. Reach the UI through an SSH tunnel, or put a reverse proxy with TLS in front of
  port `8080`.
* **TLS.** Optional, off by default; section 12.1 has the details. `VDCM_MON_TLS=auto` makes the monitor serve HTTPS with a
  generated private CA and a certificate for your host's addresses (install the CA once per device); `VDCM_MON_TLS=file`
  serves your own certificate; behind a proxy that terminates TLS, send `X-Forwarded-Proto: https` and the session cookie
  becomes `Secure`. The monitor takes the client address from the TCP connection and does not trust forwarding
  headers, so behind a proxy every user shares one address in the audit log and the sign-in rate limit.
* **To open the UI to your network**, set `VDCM_MON_BIND=0.0.0.0` (or one interface's address) in `.env`, run
  `docker compose up -d monitor`, and allow port `8080/tcp` in the host firewall. The UI then speaks plain HTTP, so
  sign-in passwords cross the network unencrypted: add TLS first (section 12.1: one setting, `VDCM_MON_TLS=auto`) unless the network is trusted. Never do this for
  the database ports. The lab runs with `VDCM_MON_BIND=0.0.0.0` and `8080/tcp` allowed.
* **Secrets.** `.env` and `secrets/` are created with restrictive permissions on the host and are never copied back by
  the deploy script. Keep it that way, and do not commit them.
* The container runs as a non-root user, with a read-only filesystem, no Linux capabilities and `no-new-privileges`.
* **`secrets/admin_password` must stay** (or the two `VDCM_MON_BOOTSTRAP_ADMIN_*` lines must be removed from `compose.yaml`
  first): the monitor reads the file at every start and refuses to start when it is named but missing. It is used only to
  create the first account, so after you have changed that password it holds a stale password in clear text: make it
  readable by nobody else (it is mode 600 for the container user) or replace its content.
* **`/metrics`** (the monitor's own Prometheus metrics) answers callers on the loopback interface of the process and signed-in
  engineers and administrators (a session or an API token, `Authorization: Bearer ...`). Through Docker's port mapping a
  request from the host does not arrive from the loopback address, so `curl http://127.0.0.1:8080/metrics` on the host
  gets `403`; either use a token, or ask from inside the container:
  `docker compose exec monitor wget -qO- http://127.0.0.1:8080/metrics`.
* **Sign-in throttling is per client address**, and behind Docker's port mapping, an SSH tunnel or a proxy every user has the
  same address: more than 20 sign-in attempts a minute from that address (any attempt counts, not only failed ones) make every user
  wait for the next minute (HTTP 429). It clears by itself.

### 12.1 HTTPS (TLS)

TLS is **optional and off by default**: nothing below changes a deployment that does not ask for it. There are three ways
to get HTTPS, and one setting, `VDCM_MON_TLS`, chooses:

| `VDCM_MON_TLS` | What happens | Use it when |
|---|---|---|
| `off` (default) | Plain HTTP on port 8080, as always. | An SSH tunnel, a trusted network, or a reverse proxy in front (below). |
| `auto` | The monitor makes a small private certificate authority (CA) once, signs a server certificate for the IP addresses and names you list, keeps both on disk, renews the certificate and re-issues it when the addresses change. | A lab or an internal network with no certificate authority of its own. |
| `file` | The monitor serves the certificate and key **you** supply (from a real CA or your own PKI) and reloads them when you replace the files. | You already have a certificate. Browsers trust it with no steps. |

**The honest part first.** No self-signed certificate can avoid the browser warning. A browser trusts a certificate
because a CA in its own list vouches for it, and nobody in that list has heard of this monitor. With `auto`, every device
shows "Not secure" or "Your connection is not private" until you install the monitor's CA on it, **once** (steps below).
After that the lock is green in Chrome, Edge, Safari and Firefox, and stays green through yearly renewals and address
changes, because those keep the same CA. A certificate from a public CA (Let's Encrypt and the like) needs a public
name, which an IP-only lab host does not have; with a real name, use `file`.

**What `auto` generates**, and why it works in every browser:

* **A private CA plus a server certificate, not a lone self-signed certificate.** Browsers, and Apple's above all, cap how
  long a server certificate may live (397 days), so a lone certificate would have to be trusted again every year and
  after every IP change. The CA (ECDSA P-256, 10 years, `CA:TRUE, pathlen:0`, key usage `keyCertSign`) is installed once;
  the server certificate (ECDSA P-256 with SHA-256, 365 days, `CA:FALSE`, key usage `digitalSignature`, extended key
  usage `serverAuth`) is renewed 30 days before it expires without anyone touching a client. The CA has a random name
  suffix and every certificate a random 127-bit serial number, so two installations never clash in a browser or keychain.
* **A SubjectAltName with every IP address and name you list**, plus `localhost`, `127.0.0.1` and `::1`. Browsers ignore
  the common name; without an IP entry an address in the address bar always fails.
* **TLS 1.2 or 1.3 only**, ECDHE with AES-GCM or ChaCha20 only (no CBC, no RSA key exchange), HTTP/2 offered by ALPN.
* **No `Strict-Transport-Security` header** with a generated certificate. HSTS tells a browser to refuse any
  certificate error for a year; with a certificate the browser may not trust (a CA that was never installed, was removed or
  was replaced) that would lock the person out with no "continue anyway" button. A trusted `file` certificate keeps
  the header, as before. `VDCM_MON_TLS_HSTS=on` or `off` overrides either.
* The **CA's private key never leaves the host**: files are written with mode 0600 in a directory with mode 0700 and never
  logged. Whoever obtains `ca.key` can impersonate any site to a device that trusts this CA, so install this CA only on
  the machines that need it, back `tls/` up like `secrets/`, and remove the CA from devices when the monitor is retired.
  The CA is not name-constrained: that would make an IP change mean a new CA.

**The port stays 8080.** With TLS on, port 8080 speaks HTTPS, and a plain `http://host:8080/...` request on the same port is
answered with a redirect (307) to the `https://` address, so old bookmarks keep working and the firewall, the Compose port
mapping and the container health check need no change. Three things are still answered over plain HTTP, on purpose:
`/healthz` and `/readyz` (the health check and the deploy script's readiness wait; they carry no secrets), and, with `auto`,
`/tls` and `/tls/ca.*` (the CA download, so a device that trusts nothing yet can fetch the CA). A plain request that is
not a GET (a sign-in over plain HTTP) is refused, not redirected. The session cookie is `Secure` whenever the request
arrived over TLS, and the live (WebSocket) connection runs over `wss://`.

#### Turn it on (Docker Compose)

With the deploy script, which knows the host and puts its address into the certificate:

```bash
VDCM_MON_TLS=auto deploy/deploy-remote.sh root@192.0.2.105        # or:  deploy/deploy-remote.sh --tls root@192.0.2.105
deploy/deploy-remote.sh --tls --tls-hosts=192.0.2.105,monitor.example.net root@192.0.2.105   # also a name
```

The script writes `VDCM_MON_TLS` and `VDCM_MON_TLS_HOSTS` into the host's `.env` (the host defaults to the part after
`@`), creates `/opt/vdcm-monitor/tls` for the container user, and prints the CA fingerprint at the end. Without these
options it leaves the TLS settings in `.env` alone, so later plain deploys keep whatever you chose. `--tls=off` goes back.

By hand, in `.env`, then `docker compose up -d monitor`:

```
VDCM_MON_TLS=auto
VDCM_MON_TLS_HOSTS=192.0.2.105,monitor.example.net
```

and once: `sudo mkdir -p tls && sudo chown 10001:10001 tls && sudo chmod 700 tls` next to `compose.yaml`.
**List every address people use**: a container cannot see the host's own IP, so the monitor cannot guess it. Outside a
container (section 8) it also adds the host name and the IPv4 addresses of the machine itself (`VDCM_MON_TLS_DETECT`).
IPv6 addresses are never detected (hosts rotate temporary ones daily); list them in `VDCM_MON_TLS_HOSTS`.
Then check:

```bash
docker compose logs monitor | grep -E 'tls:|ca_sha256'      # the CA fingerprint and the names in the certificate
curl -s http://127.0.0.1:8080/readyz                          # still answers over plain HTTP (the health check)
curl -sk https://127.0.0.1:8080/readyz                        # and over HTTPS (-k: this machine does not trust the CA yet)
```

#### Trust the CA, once per device

Open `http://HOST:8080/tls` (plain HTTP works before anything is trusted; HTTPS works too after you click through the
warning). The page has the downloads, the **SHA-256 fingerprint** of the CA, and the steps below. Because the file
may travel over plain HTTP, compare the fingerprint with the `ca_sha256=` line in the monitor's log, which you read
over SSH, before installing it (`openssl x509 -in ca.crt -noout -fingerprint -sha256` prints the same form).
Downloads: `/tls/ca.crt` (PEM), `/tls/ca.cer` (DER), `/tls/ca.mobileconfig` (iPhone and iPad profile). Or take it from the
host: `/opt/vdcm-monitor/tls/ca.crt`.

| Device | Steps |
|---|---|
| **macOS** (Safari, Chrome, Edge) | `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain ca.crt`, or double-click `ca.cer` and set the certificate to **Always Trust** in Keychain Access. Restart the browser. |
| **Windows** (Edge, Chrome) | Administrator prompt: `certutil -addstore -f Root ca.cer` (current user only: `certutil -user -addstore Root ca.cer`). Or `certmgr.msc`, Trusted Root Certification Authorities, Import. Restart the browser. |
| **Linux** (curl, wget, system tools) | Debian and Ubuntu: copy to `/usr/local/share/ca-certificates/vdcm-monitor-ca.crt`, then `sudo update-ca-certificates`. RHEL, Rocky and Fedora: copy to `/etc/pki/ca-trust/source/anchors/`, then `sudo update-ca-trust`. |
| **Chrome or Chromium on Linux** | They read the personal NSS database, not the system one: `certutil -d sql:$HOME/.pki/nssdb -A -t "C,," -n "vDCM Monitor CA" -i ca.crt` (package `libnss3-tools` or `nss-tools`), or `chrome://settings/certificates`, Authorities, Import. |
| **Firefox** (all desktop systems) | Firefox has its own list. Settings, Privacy & Security, View Certificates, Authorities, Import `ca.crt`, tick "Trust this CA to identify websites". Or set `security.enterprise_roots.enabled` to `true` in `about:config` so that it follows the operating system's store (Windows, macOS, Linux). |
| **iPhone, iPad** (Safari and all other browsers: they share the system trust) | Open `http://HOST:8080/tls` in Safari, tap the iPhone / iPad profile, Allow. Settings, Profile Downloaded (newer iOS: General, VPN & Device Management), Install. **Then** Settings, General, About, **Certificate Trust Settings**, switch on full trust for the CA. Without that second step the profile is installed but not trusted. iOS says "Not Signed": the profile is not signed, which is expected. |
| **Android** (Chrome, Edge) | Download `ca.cer`. Settings, Security (or Security & privacy, More security settings), Encryption & credentials, Install a certificate, CA certificate, Install anyway. Menu names vary by vendor. Android 11 and later cannot do it by tapping the download. Android shows a permanent "network may be monitored" notice for any user CA. |

Known limits, stated plainly: Chrome and Edge trust the **operating system's** store on macOS, Windows, Android and iOS, but on
Linux Chrome uses its own database (above). Firefox uses its own store everywhere except when `enterprise_roots` is on and
on iOS. On Android, **apps** (including a browser that is not Chrome or Edge) ignore user-installed CAs unless the app opted
in; Firefox for Android has its own behaviour that varies by release. Not every one of these paths was exercised on real
devices when this was written; the certificate itself was verified with `openssl` and `curl`.

#### Change the IP address, rename the host, renew

* **The address changed** (new IP, new name): edit `VDCM_MON_TLS_HOSTS` in `.env` (or run `deploy/deploy-remote.sh --tls-hosts=...`)
  and `docker compose up -d monitor`. The log says `issued the server certificate (names changed: +192.0.2.106 -192.0.2.105)`.
  The **CA stays**, so no device needs the steps above again. An address that is not in the list gives "name mismatch"
  even though the CA is trusted: that is the sign to add it.
* **Renewal** is automatic: the certificate lasts 365 days and is replaced 30 days before it expires (checked at start and
  every 6 hours); no restart. `kill -HUP` on the monitor checks at once.
* **Upgrades** keep `tls/` (it is a host directory, not part of the image), so the CA is the same after an upgrade.
* **The CA itself** lasts 10 years. About 180 days before it expires the log warns; 30 days before, a new CA is made, and
  every device must trust the new one (the log says so as a warning). If `tls/` is lost, the same happens at once. Back
  `tls/` up, and keep `ca.key` out of any shared location.
* **To start over** (for example the CA key leaked): stop the monitor, delete `tls/ca.*` and `tls/server.*`, start it, and
  have every device remove the old CA and trust the new one.
* **Switch back to plain HTTP**: `VDCM_MON_TLS=off` (or `deploy-remote.sh --tls=off`) and `docker compose up -d monitor`.
  Redirects are temporary (307), so browsers do not remember them.

#### Your own certificate (`file`)

Put the PEM certificate (the server certificate first, then any intermediates) and its key on the host, readable by uid
`10001`, and set (paths are **inside** the container; `./tls` is mounted at `/var/lib/vdcm-monitor/tls`):

```
VDCM_MON_TLS=file
VDCM_MON_TLS_CERT_FILE=/var/lib/vdcm-monitor/tls/cert.pem
VDCM_MON_TLS_KEY_FILE=/var/lib/vdcm-monitor/tls/key.pem
```

```bash
sudo cp fullchain.pem tls/cert.pem && sudo cp privkey.pem tls/key.pem
sudo chown 10001:10001 tls/cert.pem tls/key.pem && sudo chmod 600 tls/key.pem
docker compose up -d monitor
```

The files are checked every minute (`VDCM_MON_TLS_RELOAD_INTERVAL`) and on `SIGHUP`; a renewed pair is picked up with no restart,
and a half-written or mismatching pair is ignored (the old one keeps serving, and the log says why). RSA and ECDSA keys
both work. The monitor starts only if the pair loads, and warns in the log when it is about to expire. Nothing from `auto`
(the CA, `/tls`) is offered in this mode. The certificate must contain the names people use; the monitor does not check.

#### The alternative: TLS in a reverse proxy

Leave `VDCM_MON_TLS=off`, bind the monitor to `127.0.0.1`, and terminate TLS in nginx, Caddy, Traefik or an ingress. The proxy
must send `X-Forwarded-Proto: https` (the session cookie then becomes `Secure` and `Strict-Transport-Security` is sent),
pass the WebSocket upgrade for `/api/v1/ws`, and keep the browser's `Host` header (or set
`VDCM_MON_PUBLIC_BASE_URL=https://monitor.example.com` so the live connection accepts that origin). The monitor does not
trust forwarding headers for the client address, so every user shares the proxy's address in the audit log and the sign-in
rate limit. Set `VDCM_MON_PUBLIC_BASE_URL` in either case: it is the address that notification links use. Do not
combine a proxy and `VDCM_MON_TLS=auto` on the same hop unless the proxy speaks HTTPS to the monitor.

## 13. Troubleshooting

| Symptom | Likely cause and what to do |
|---|---|
| `docker compose up` fails pulling images | The host has no internet access. Load the three images with `docker load`, or use a registry mirror. |
| Monitor restarts in a loop, log says it cannot read the key | `secrets/` must be owned by `10001:10001`, mode 700, and `master.key` mode 600 (section 4.2 step 3). |
| `/readyz` says `tsdb` is not ok | VictoriaMetrics is down or unreachable. `docker compose logs victoriametrics`. The monitor keeps working without history and buffers data for a while. |
| `/readyz` says `schema` is not ok | A migration did not apply. Read the monitor log; check `migrate status`. |
| Nobody can sign in | The first administrator is created only when there are no users. Read `secrets/admin_password`. If you changed the password and lost it, an administrator can reset it in **Admin → Users**. |
| Device shows "unreachable" | From the host, `curl -k https://DEVICE:8443/State`. Check the firewall for `8443`, `9123`, `9103`. |
| Device shows warning "inventory could only be read in part" | The device answered an error to one list. A `500` is a device fault worth checking on the device. A `403` on decode services is only the account type and does not raise this alarm. |
| Certificate warning on a device | The device's certificate changed since it was pinned. Check why, then accept the new fingerprint in the device settings. |
| System health says disk "not monitored" or "unknown" | The data folders are not mounted, or on an SELinux-labelled host need `:z` (section 4.4); native Windows cannot measure the disk at all (section 2). |
| Browser says "connection is not private" with TLS on | Expected until the CA is installed on that device (section 12.1). If it still says so after: the address in the address bar is not in `VDCM_MON_TLS_HOSTS` (the error mentions a name mismatch), the CA was not set to "trusted" (iOS: Certificate Trust Settings), or the browser uses its own store (Firefox, Chrome on Linux). |
| Sign-in answers 429 "locked" for everybody | The per-address sign-in limit (20 attempts a minute) was reached, because all users share one address behind the port mapping or a tunnel (section 12). Wait a minute or two. |
| `/readyz` answers 503 | The body says which check failed (`database`, `schema`, `tsdb`). `tsdb` alone is not an outage of the monitor: it works without history. The answer is cached for 3 seconds. |
| The deploy script ends with `ERROR: /readyz did not answer ok within two minutes` | The new monitor did not start or is not ready. `docker compose logs --tail 100 monitor`; the old images are still there (section 9.3). |
| Monitor refuses to start: `VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE: open ...: no such file` | `secrets/admin_password` was deleted. Put a file there again (mode 600, owner 10001; once an account exists its content is not used) or remove the two bootstrap lines from `compose.yaml`. |
| The deploy stops with `the backup before the deploy failed` | Read the line above it. `not enough free disk`: free space or move `backups/`, lower `--min-free-mb` only knowingly. `pg_dump failed`: `docker compose ps`, `docker compose logs postgres`. Nothing was changed on the host; `--no-backup` skips the step. |
| `docker compose up` says `No such image: vdcm-monitor:TAG` | The tag in `.env` has no image (it was pruned, or a deploy stopped before the build). This is on purpose: Compose no longer rebuilds it from the current binary. Use `deploy/deploy-remote.sh --rollback TAG` with a tag from `docker images vdcm-monitor`, or deploy again. |
| `docker compose ps` shows `backup` unhealthy | No dump younger than 26 hours: `docker compose logs --tail 50 backup` (disk space, database password, `backups/` not owned by uid 70: `chown 70:70 backups`). |
| Clock skew warnings | Fix NTP on the device or on the host. |
| Build fails: "go.mod requires go >= 1.27.3" | Install a newer Go. |

## 14. Uninstall

```bash
cd /opt/vdcm-monitor
docker compose down            # stops and removes the containers, keeps the data volumes
docker compose down -v         # also deletes the databases and metrics: this cannot be undone
```

Remove `/opt/vdcm-monitor` last: it holds `backups/` (the dumps and the archives of `master.key`, `.env` and `tls/`), which go with it. Keep
`secrets/master.key` and the dumps if you may want to restore a backup later.
