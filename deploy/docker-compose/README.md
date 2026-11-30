# Deploy with Docker Compose

This guide installs the Service Health Monitor on one Linux server with Docker Compose, from a ready-made image in a
registry. The server needs no source code and no build tools. Every setting is in one file, `.env`.

> **Status (2026-11-24): tested on a real server** (Rocky Linux 9.4, amd64, Docker 28.3, Compose v2.39, SELinux enforcing on the
> host, Docker without SELinux labels): install, changed settings, HTTPS `auto`, upgrade, a missing and a broken version, both kinds of
> rollback, backup, verify and restore, the two options, data directories, an image loaded with `docker load` (with
> `VDCM_MON_PULL_POLICY=never`), and moving to another directory. **Not tested:** a reboot, HTTPS with your own certificate,
> Docker with SELinux labels, a server with no internet at all, signing in to a private registry, and any device (none was added).
> The scripts have stub tests (`make test-deploy`).

| | This option | The deploy script (INSTALL.md, Part A) |
|---|---|---|
| The monitor image | pulled from a registry, or loaded from a file | built on the host from a binary you build |
| You need | a server with Docker | also a build machine with Go and Node, and SSH as root |
| Settings | everything in `.env` | `.env` for some, `compose.yaml` for the rest |
| Upgrade | `./monitor.sh upgrade 1.0.12` on the server | run the script again from the build machine |

Use **one** of them for a set of devices. Two monitors would both poll every device.

**Contents:** [1 What you get](#1-what-you-get) · [2 Before you start](#2-before-you-start) · [3 Make the package](#3-make-the-package) ·
[4 Install](#4-install) · [5 Settings](#5-settings) · [6 HTTPS](#6-https) · [7 Data disk](#7-data-on-its-own-disk) ·
[8 No internet](#8-a-server-without-internet) · [9 Day to day](#9-day-to-day) · [10 Upgrade and roll back](#10-upgrade-and-roll-back) ·
[11 Backup and restore](#11-backup-and-restore) · [12 Move or rebuild the host](#12-move-or-rebuild-the-host) ·
[13 Problems](#13-problems) · [14 Uninstall](#14-uninstall)

---

## 1. What you get

Four containers on one private network:

| Service | What it does | Reachable from |
|---|---|---|
| `monitor` | web UI, API, device polling, alarms, notifications | `VDCM_MON_BIND:VDCM_MON_PORT` (default `127.0.0.1:8080`) |
| `postgres` | PostgreSQL 17: inventory, alarms, users | the other containers only |
| `victoriametrics` | metrics history | the other containers only |
| `backup` | a database dump every day into `./backups` | nothing |

The install directory on the server:

```
/opt/service-health-monitor/
  compose.yaml          the containers (do not edit: everything is in .env)
  .env                  your settings and the database password (mode 600)
  .env.example          every setting, explained
  monitor.sh            init, check, up, status, down, upgrade, rollback
  restore.sh            dump, verify and restore the database
  options/              extra Compose files you can switch on
  backup-job/           the script of the backup service
  secrets/master.key    encrypts the device passwords: KEEP A COPY
  secrets/admin_password
  tls/  upgrades/  backups/
```

## 2. Before you start

1. **A Linux server** (64-bit; the published images are for amd64) with Docker Engine and the Compose plugin:

   ```bash
   docker --version && docker compose version && openssl version
   ```

   Compose must be version 2 or newer (`docker compose`, not `docker-compose`). Run the commands of this guide **as root** (or
   with `sudo`): some files belong to the users inside the containers.

2. **Memory and disk.** Plan 4 GB of memory for a handful of devices and more for a larger site. The containers are capped at
   2 GB each by default (section 5). The data grows with the number of devices and the retention: on the lab, 9 devices made
   about 600 MB in three days.

3. **Network.** The server must reach every device on `8443/tcp`, `9123/tcp` and `9103/tcp`. Test one (replace the address):

   ```bash
   timeout 5 bash -c '</dev/tcp/DEVICE_IP/8443' && echo reachable
   ```

   Users reach the server on the port you choose (default `8080/tcp`). **Docker publishes ports past most host firewalls
   (ufw, firewalld)**, so limit access with `VDCM_MON_BIND`, or with a firewall in front of the server.

4. **The image.** You need the repository and a version, for example `1.0.11`. Only an administrator of the registry can give
   you access. To build and push one yourself: [INSTALL.md](../../INSTALL.md), step B2.

5. **A device account.** A REST account on each vDCM or MEG, entered later in the web UI.

6. **Time.** The server and the devices should use NTP.

## 3. Make the package

On a computer with this repository (macOS or Linux), in the repository root. Replace the image and the version:

```bash
deploy/docker-compose/package.sh --image=REGISTRY/vdcm-monitor --tag=1.0.11
```

It writes `vdcm-monitor-compose.tar.gz` (the Compose files, the scripts and this guide; no source code, no secrets). Copy it
to the server:

```bash
scp vdcm-monitor-compose.tar.gz root@HOST:/root/
```

## 4. Install

Everything from here runs **on the server, as root**.

**Step 1. Unpack.** Use a new, empty directory:

```bash
mkdir -p /opt/service-health-monitor
tar -xzf /root/vdcm-monitor-compose.tar.gz -C /opt/service-health-monitor --strip-components=1
cd /opt/service-health-monitor
```

**Step 2. Make the settings and the secrets.** This starts nothing:

```bash
./monitor.sh init
```

It creates `.env`, a random database password, the master key, the first administrator's password and the directories.
You can run it again: it never replaces what exists.

**Step 3. Edit `.env`.** Part 1 of the file is what you must look at:

```bash
vi .env
```

A typical server that people open from the network, with HTTPS:

```
VDCM_MON_IMAGE=REGISTRY/vdcm-monitor
VDCM_MON_TAG=1.0.11
VDCM_MON_BIND=0.0.0.0
VDCM_MON_PORT=8080
VDCM_MON_PUBLIC_BASE_URL=https://10.0.0.20:8080
VDCM_MON_TLS=auto
VDCM_MON_TLS_HOSTS=10.0.0.20,monitor.example.com
```

Leave `POSTGRES_PASSWORD` as `init` made it. Two things cannot be changed easily after the first start, so decide them now: the data
directories (section 7) and the database password.

**Step 4. Sign in to the registry** (skip it for a public registry). The sign-in is kept by Docker for this user.

```bash
docker login REGISTRY
```

For Amazon ECR (a sign-in lasts 12 hours; it is needed again only to pull a new version):

```bash
aws ecr get-login-password --region REGION | docker login --username AWS --password-stdin ACCOUNT.dkr.ecr.REGION.amazonaws.com
```

**Step 5. Check the settings.** This changes nothing and names every problem it finds:

```bash
./monitor.sh check
```

**Step 6. Start:**

```bash
./monitor.sh up
```

The first start pulls the images and takes a minute or two. It ends with the readiness answer, the containers and the address:

```
{"status":"ok","checks":{"database":"ok","schema":"ok","tsdb":"ok"}}
monitor.sh: ready
```

**Step 7. Save the master key now.** It encrypts the device passwords in the database and cannot be made again. Put
`secrets/master.key` **and** `.env` into a password manager or vault, not only onto this server.

**Step 8. Sign in.** Open the address. The user is `admin`; the password is in a file:

```bash
cat secrets/admin_password; echo
```

With `VDCM_MON_BIND=127.0.0.1`, open a tunnel from your own computer first and browse to <http://127.0.0.1:8080>:

```bash
ssh -N -L 8080:127.0.0.1:8080 root@HOST
```

Then in the web UI: **Admin → Users** (change the password, create named accounts), **Devices → Add device** (the device's
address and its REST account, then **Test connection**). The services appear within about five minutes.

## 5. Settings

Edit `.env`, then run `./monitor.sh up`: it checks the file and recreates only the containers whose settings changed.

Rules of the file: `KEY=value`, one per line; no spaces, quotes or comments after a value. A line that starts with `#` shows
the default; remove the `#` to change it. `.env` alone decides: variables exported in your shell are ignored by `monitor.sh`.

**Required**

| Setting | Default | Meaning |
|---|---|---|
| `VDCM_MON_IMAGE` | none | the image repository, without a tag |
| `VDCM_MON_TAG` | none | the version to run; `upgrade` and `rollback` change it |
| `POSTGRES_PASSWORD` | made by `init` | the database password (letters, digits and `. _ ~ -`) |

**Address and HTTPS**

| Setting | Default | Meaning |
|---|---|---|
| `VDCM_MON_BIND` | `127.0.0.1` | where the web UI listens: `127.0.0.1` (this server only), `0.0.0.0` (every interface), or one address of the server; IPv6 in brackets (`[::]`) |
| `VDCM_MON_PORT` | `8080` | the port on the server |
| `VDCM_MON_PUBLIC_BASE_URL` | none | the address people type; the link in alarm messages |
| `VDCM_MON_TLS` | `off` | `off`, `auto` or `file` (section 6) |
| `VDCM_MON_TLS_HOSTS` | none | `auto`: every address and name people use, comma separated |
| `VDCM_MON_TLS_CERT_FILE`, `VDCM_MON_TLS_KEY_FILE` | none | `file`: your certificate and key |
| `VDCM_MON_TLS_HSTS`, `VDCM_MON_COOKIE_SECURE` | `auto` | leave them, unless you know why |

**Data, retention and backup**

| Setting | Default | Meaning |
|---|---|---|
| `POSTGRES_DATA`, `VM_DATA` | Docker volumes | absolute directories for the database and the metrics (section 7) |
| `UPGRADES_PATH` | `./upgrades` | where uploaded vDCM software packages (2-3 GB each) are kept |
| `VDCM_MON_UPGRADE_DIR` | a path inside the container | only to switch uploads off: `VDCM_MON_UPGRADE_DIR=` |
| `VDCM_MON_UPGRADE_MAX_BYTES`, `VDCM_MON_UPGRADE_MIN_FREE_BYTES` | 4 GiB, 2 GiB | largest package; free space that must stay |
| `VM_RETENTION` | `90d` | how long metrics are kept (a bare number is months; `26w`, `1y`) |
| `BACKUP_TIME`, `BACKUP_KEEP` | `02:30` UTC, `7` | the daily dump and how many are kept |
| `BACKUP_MIN_FREE_MB` | `2048` | free disk required on top of the database size |
| `BACKUP_VM_SNAPSHOT`, `BACKUP_VM_SNAPSHOT_KEEP` | `off`, `2` | also a metrics snapshot (on the same disk) |

**Size**

| Setting | Default | Meaning |
|---|---|---|
| `MONITOR_MEMORY`, `POSTGRES_MEMORY`, `VM_MEMORY` | `2g` | memory caps |
| `MONITOR_CPUS`, `POSTGRES_CPUS`, `VM_CPUS` | `0` | CPU limits, for example `1.5`; `0` is no limit |
| `POSTGRES_SHARED_BUFFERS` | `128MB` | about a quarter of `POSTGRES_MEMORY` on a large site |
| `POSTGRES_MAX_CONNECTIONS`, `POSTGRES_SHM` | `100`, `256m` | PostgreSQL limits |
| `VDCM_MON_TSDB_BUFFER_MB`, `VDCM_MON_TSDB_BUFFER_AGE` | `256`, `10m` | metrics held in memory while the metrics store is down; keep it well below `MONITOR_MEMORY` |

**Rarely changed**

| Setting | Default | Meaning |
|---|---|---|
| `VDCM_MON_PULL_POLICY` | `missing` | `missing`, `never` (section 8) or `always` |
| `POSTGRES_IMAGE`, `VM_IMAGE` | `postgres:17-alpine`, `victoriametrics/victoria-metrics:v1.155.0` | for a private mirror; PostgreSQL must stay 17, Alpine |
| `VDCM_MON_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `LOG_MAX_SIZE`, `LOG_MAX_FILES` | `10m`, `5` | log files Docker keeps per container |
| `VDCM_MON_ADMIN_USER` | `admin` | the first administrator's name, before the first start only |
| `VDCM_MON_NOTIFY_BLOCK_PRIVATE`, `VDCM_MON_NOTIFY_ALLOW_HOSTS` | `false`, none | limit where notification channels may connect |
| `VDCM_MON_TSDB_EXTRA_URLS` | none | more VictoriaMetrics servers that receive every metric |

**Optional parts** (`COMPOSE_FILE` lists the extra files, separated by `:`)

| Setting | Meaning |
|---|---|
| `COMPOSE_FILE=compose.yaml:options/network.yaml`, with `NETWORK_SUBNET`, `NETWORK_MTU` | your own address range for the containers' network. **Use it when Docker's range (172.17.0.0/16 and up) overlaps a network your devices or users are on**: the overlapping addresses would be unreachable |
| `COMPOSE_FILE=compose.yaml:options/local-ports.yaml`, with `POSTGRES_PORT`, `VM_PORT` | database and metrics ports on `127.0.0.1` of the server |
| `COMPOSE_PROJECT_NAME` | the name of the install (default `service-health-monitor`); a second install on one server needs its own name, directory and port. Never change it on an existing install: Docker's volumes carry the name, so the data would seem to be gone |

To switch the network option on for an install that already runs: edit `.env`, then `./monitor.sh down` and `./monitor.sh up`. The
data stays.

What every monitor variable means in detail: `docs/OPERATIONS.md`, section 7, in the repository.

### Change the database password

Changing `POSTGRES_PASSWORD` in `.env` alone locks the monitor out, because PostgreSQL keeps the old one. Do both. The first
command asks for the new password twice:

```bash
docker compose exec postgres psql -U monitor -d monitor -c '\password monitor'
```

Then put the same value into `.env` and run `./monitor.sh up`. The monitor cannot reach the database in between.

## 6. HTTPS

| `VDCM_MON_TLS` | What happens |
|---|---|
| `off` | plain HTTP. Fine on `127.0.0.1` (tunnel, or a reverse proxy on the same server); not on a network you do not trust |
| `auto` | the monitor makes its own certificate authority and certificate. Browsers warn until you install that authority once per device: open `http://HOST:8080/tls` and follow the steps |
| `file` | your own certificate; browsers trust it at once |

The port stays the same, and plain HTTP on it is redirected to HTTPS. For `auto`, list **every** address people use in
`VDCM_MON_TLS_HOSTS`: a container cannot see the server's own address. Compare the fingerprint on the `/tls` page with the log:

```bash
docker compose logs monitor | grep ca_sha256 | tail -1
```

For `file`, put the certificate (with its chain) and the key into `tls/`:

```bash
cp fullchain.pem tls/cert.pem
cp privkey.pem tls/key.pem
chown 10001:10001 tls/cert.pem tls/key.pem && chmod 600 tls/key.pem
```

```
VDCM_MON_TLS=file
VDCM_MON_TLS_CERT_FILE=/var/lib/vdcm-monitor/tls/cert.pem
VDCM_MON_TLS_KEY_FILE=/var/lib/vdcm-monitor/tls/key.pem
```

Renewed files are picked up within a minute. With a reverse proxy instead: keep `off` and `127.0.0.1`, and let the proxy pass the
WebSocket upgrade for `/api/v1/ws`, keep the `Host` header and send `X-Forwarded-Proto: https`. More: `docs/OPERATIONS.md`, section 12.1.

## 7. Data on its own disk

By default the data is in Docker's volumes (`/var/lib/docker/volumes`). To use a data disk, do this **before the first start**. With
the disk mounted on `/data`:

```bash
mkdir -p /data/monitor/postgres /data/monitor/metrics
```

```
POSTGRES_DATA=/data/monitor/postgres
VM_DATA=/data/monitor/metrics
```

* Use directories **below** the mount point, not the mount point itself. `./monitor.sh check` refuses a directory that does not
  exist, so an unmounted disk is noticed instead of an empty database being started on the system disk.
* Docker can start before the disk is mounted after a reboot. Make it wait:

  ```bash
  mkdir -p /etc/systemd/system/docker.service.d
  printf '[Unit]\nRequiresMountsFor=/data\n' > /etc/systemd/system/docker.service.d/data-disk.conf
  systemctl daemon-reload
  ```

* Use a local disk (or a block device) for PostgreSQL, not NFS.
* If Docker runs with SELinux labels (`docker info` lists `selinux`), label the directories once:
  `chcon -Rt container_file_t /data/monitor`.
* `./backups` is in the install directory. To put the dumps on another disk, mount that disk (or a directory of it) on `backups/`
  before `./monitor.sh init`; a backup on the same disk does not survive the loss of that disk.

Moving an install that already has data: section 12.

## 8. A server without internet

On a computer with internet and Docker (add `--platform linux/amd64` to each pull on an ARM computer, such as an Apple silicon Mac):

```bash
docker pull REGISTRY/vdcm-monitor:1.0.11
docker pull postgres:17-alpine
docker pull victoriametrics/victoria-metrics:v1.155.0
docker save REGISTRY/vdcm-monitor:1.0.11 postgres:17-alpine victoriametrics/victoria-metrics:v1.155.0 | gzip > images.tar.gz
```

Copy `images.tar.gz` to the server and load it:

```bash
gunzip -c images.tar.gz | docker load
```

Set `VDCM_MON_PULL_POLICY=never` in `.env` and continue with section 4, step 5. For an upgrade, load the new image the same way and then run
`./monitor.sh upgrade`.

## 9. Day to day

```bash
./monitor.sh status                      # containers, readiness, version
docker compose logs --tail 100 -f monitor
docker compose restart monitor
./monitor.sh down                        # stop everything; the data stays
./monitor.sh up
```

The containers start again by themselves after a reboot (enable Docker: `systemctl enable docker`).

**Never run `docker compose down -v` or `docker volume prune -a`:** they delete the database and the metrics.

## 10. Upgrade and roll back

```bash
./monitor.sh upgrade 1.0.12
```

In this order: it checks the settings, pulls the new image, dumps the database and the configuration into `backups/`, and only then
starts the new version and waits until it is ready. If the image does not exist, the dump fails or the disk is too full, **nothing
changes** and the old version keeps running. The monitor is away for a few seconds and changes the database by itself when the
version needs it. To keep more or fewer pre-upgrade dumps: `--keep=N` (default 7).

To go back, ask first; this explains and changes nothing:

```bash
./monitor.sh rollback 1.0.11
```

Then choose one:

* `./monitor.sh rollback 1.0.11 --restore` restores the dump taken before the upgrade. **Everything recorded since is lost.** This is
  the safe way when the new version changed the database. A dump of the current state is taken first.
* `./monitor.sh rollback 1.0.11 --keep-database` starts the old version on the current database. Only when the new version
  changed no schema (`docker compose exec monitor /usr/local/bin/vdcm-monitor migrate status`, before and after).

Metrics are not affected by either.

**New versions of these files** (`compose.yaml`, the scripts, this guide): unpack the new package over the directory (section 4, step 1) and
run `./monitor.sh check`, then `./monitor.sh up`. `.env`, `secrets/`, `tls/`, `backups/` and `upgrades/` are not in the package and stay.
Compare `.env.example` for new settings.

**PostgreSQL 17 to 18** is not a change of `POSTGRES_IMAGE`: it needs a dump and a restore into an empty database.

## 11. Backup and restore

The `backup` service makes one database dump a day. Make one now, list them, and prove that the newest one can be restored (into
a scratch database that is dropped again):

```bash
./restore.sh dump --config
./restore.sh list
./restore.sh verify latest
```

Restore (it asks, takes a safety dump, stops the monitor and replaces the database):

```bash
./restore.sh restore latest --start
```

What to copy **off this server**, regularly: `backups/`, and once after the install `.env`, `secrets/` and `tls/` (or a
`*.config.tgz` made with `--config`, which holds these three; it contains the secrets). A dump without `secrets/master.key` restores
everything except the device passwords. Metrics history is not in the dump.

## 12. Move or rebuild the host

1. On the old server: `./restore.sh dump --config`, then `./monitor.sh down`. Copy the newest `backups/manual-*.dump` and
   `backups/manual-*.config.tgz` to the new one.
2. On the new server: section 4, step 1, then put the saved configuration back **before** `init`:

   ```bash
   tar -xzf manual-YYYYMMDD-HHMMSS.config.tgz -C /opt/service-health-monitor
   cd /opt/service-health-monitor && ./monitor.sh init
   ```

   `init` keeps the restored `.env` and keys and only creates what is missing. Change the addresses in `.env`.
3. `./monitor.sh up`, copy the dump into `backups/`, and `./restore.sh restore backups/manual-YYYYMMDD-HHMMSS.dump --start`.

The metrics history does not move this way; it starts anew. To take it along, copy the directory of `VM_DATA` (or the volume
`service-health-monitor_vmdata`) while the containers are down on both servers.

## 13. Problems

| What you see | What to do |
|---|---|
| `check` names a line of `.env` | fix that line: no spaces, quotes or comments after a value, Unix line ends |
| `cannot pull ...` / `pull access denied` | sign in to the registry again (section 4, step 4); check the repository and the tag |
| `exec format error` in the monitor's log | the image is for another CPU type than the server |
| `port ... on this host is used by another program` (or Docker's `port is already allocated`) | change `VDCM_MON_PORT` |
| `could not find an available ... address pool` or devices unreachable only from the containers | address ranges overlap or are used up: `options/network.yaml` (section 5) |
| the monitor does not become ready | `docker compose logs --tail 100 monitor` and `docker compose ps` |
| `password authentication failed for user "monitor"` | `POSTGRES_PASSWORD` is not the one the database was created with: put the old one back |
| the monitor cannot read `master.key` | run `./monitor.sh init` as root: it sets the owners again and replaces nothing |
| `the project ... already runs from ...` | another directory on this server has this install: work there |
| `a database ... exists ..., but .env or secrets/master.key is missing` | put the saved copies back (section 12); new ones would not fit the database |
| `backup` is `unhealthy` | `docker compose logs backup`: usually too little free disk |
| a container restarts again and again (`OOMKilled` in `docker inspect`) | raise its memory cap (section 5) |
| the Disk space page says "disk unknown" | SELinux labels on the data directories (section 7) |

More: `docs/OPERATIONS.md`, section 13, in the repository.

## 14. Uninstall

Stop and remove the containers; the data stays:

```bash
./monitor.sh down
```

To delete the data as well, **for good**: first copy the backups and `secrets/` away, then `docker compose down -v` (it deletes Docker's
volumes), delete `POSTGRES_DATA` and `VM_DATA` if you set them, and delete the install directory.
