# Install guide: Docker Compose and Kubernetes

Step-by-step instructions to get the Service Health Monitor running. Pick **one** of the two parts, or the third option below the table:

| | Part A: Docker Compose | Part B: Kubernetes |
|---|---|---|
| Use it for | production and lab, one Linux server | a cluster you already run |
| Status | **tested**: this is how the lab runs it | tested on a k3s test cluster (2026-11-15); read the note in Part B |
| You need | a Linux server with Docker, and a build machine | a cluster, `kubectl`, a container registry |
| Time | about 10 minutes | about 30 minutes (the first image build takes about 4 minutes) |

**Third option: Docker Compose from a ready-made image.** When the image is already in a registry (or in a file), a server with
Docker needs no build machine, and every setting is in one `.env` file: follow
[deploy/docker-compose/README.md](deploy/docker-compose/README.md). It was tested on a real server on 2026-11-24 (the guide lists what was and was not).

This guide only installs. Everything after the install (settings, upgrade, roll back, backup, disk space, HTTPS, security,
troubleshooting, uninstall) is in [docs/OPERATIONS.md](docs/OPERATIONS.md). Kubernetes details (NFS, sizing, ECR, Ingress,
AppArmor) are in [deploy/kubernetes/README.md](deploy/kubernetes/README.md).

**What you are installing:** three processes. The **monitor** (one program: web UI, API, device polling, correlation, alarms,
notifications; port 8080), **PostgreSQL 17** (inventory, alarms, users) and **VictoriaMetrics** (metrics history). The monitor
only *reads* from your vDCM and MEG devices (REST on 8443, metrics on 9123 and 9103); the devices need no change except an
account for the monitor.

**All commands are run from the root of this repository** (the folder that contains `INSTALL.md`, `Makefile` and `deploy/`),
unless a step says otherwise.

---

## Before you start (both parts)

1. **A device account.** On each vDCM or MEG you will monitor, create a REST account for the monitor. A *Rest guest* account
   is enough for most things (decode services then show a limited inventory); a *Rest user* account sees everything. You enter
   the password in the monitor's web UI later; it is stored encrypted and never shown again.
2. **Network.** The machine that runs the monitor must reach every device on `8443/tcp`, `9123/tcp` and `9103/tcp`. Users reach
   the monitor on `8080/tcp`. Do not expose PostgreSQL or VictoriaMetrics: they have no login.
3. **Time.** The server and the devices should use NTP.

---

# Part A: Docker Compose on a Linux server

Two machines take part (they can be the same one):

* the **host**: the Linux server that will run the monitor (64-bit, amd64; tested on Rocky Linux 9.6 with Docker 29);
* the **build machine**: any computer with the repository. The repository ships no prebuilt binary, so you build once.

## A1. Prepare the host

Run on the host, as root (or a user that may run `docker`):

```bash
docker --version                     # Docker Engine, tested with 29
docker compose version               # must be Compose v2 or newer ("docker compose", not "docker-compose")
curl --version | head -1 && openssl version && tar --version | head -1
```

All must print a version. If Docker is missing, install Docker Engine and the Compose plugin from your distribution or from
docker.com first. The host also needs internet access once, to pull `alpine:3.21`, `postgres:17-alpine` and
`victoriametrics/victoria-metrics:v1.155.0` and to install two small Alpine packages while building the image.

Pick a disk with room: the data is small (about 600 MB after three days with 9 devices) but it grows with the number of devices
and the retention (default 90 days of metrics).

## A2. Prepare the build machine

Run on the build machine, in the repository root:

```bash
go version        # Go 1.27.3 or newer (the version in go.mod; an older Go refuses to build)
node --version    # Node.js; 26.x was used, older versions may work
npm --version
make --version | head -1
ssh -V
```

You also need **key-based SSH** from the build machine to the host, with no password prompt (the deploy script runs with
`BatchMode`). Test it:

```bash
ssh root@HOST 'echo ssh works'       # replace HOST with the host's name or IP; it must print: ssh works
```

If that asks for a password, install your public key on the host first (`ssh-copy-id root@HOST`). The user you connect as must
be able to run `docker`; `root` is the default.

## A3. Install with the deploy script (recommended)

On the build machine, in the repository root:

```bash
deploy/deploy-remote.sh root@HOST
```

This installs into `/opt/vdcm-monitor` on the host. To use another user or directory:
`deploy/deploy-remote.sh admin@HOST /srv/monitor`. For HTTPS with a generated certificate (so people see `https://`), add
`--tls`: `deploy/deploy-remote.sh --tls root@HOST` (see docs/OPERATIONS.md section 12.1 before choosing).

What the script does, so you can follow its output:

1. Builds the web UI (`make web`) and the Go program for `linux/amd64`. This takes a few minutes the first time.
2. On an existing install only: takes a database dump first (`backups/predeploy-TAG.dump`). A first install has nothing to dump.
3. Copies the program and the Compose files to the host.
4. On the host, on the **first run only**, creates the settings and secrets: `.env` (a random database password),
   `secrets/master.key` (32 random bytes, encrypts the device passwords) and `secrets/admin_password` (the first administrator's
   password). Later runs keep all three.
5. Builds the container image on the host, starts the three containers with `docker compose up -d` and waits up to two minutes
   until the monitor answers.

It ends with lines like:

```
==> waiting for readiness
ready after 3x2s
{"status":"ok","checks":{"database":"ok","schema":"ok","tsdb":"ok"}}
==> done: vdcm-monitor:20261115-034222 (previous: none)
```

**If the host is arm64** (not amd64), the script's `GOARCH=amd64` line does not fit: use A3b instead.

## A3b. Install by hand on the host (instead of A3)

Use this when you cannot SSH from a build machine, or the host is not amd64. The first command runs on the **build machine**
(in the repository root); the rest run on the **host**, so first copy the files over (or do all of it on one machine).

Build machine (use `GOARCH=arm64` for an arm64 host):

```bash
make web
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$(date -u +%Y%m%d-%H%M%S)" -o vdcm-monitor ./cmd/vdcm-monitor
```

Put the files on the host (from the repository root; change `HOST`):

```bash
ssh root@HOST 'mkdir -p /opt/vdcm-monitor/secrets /opt/vdcm-monitor/tls /opt/vdcm-monitor/backups'
scp vdcm-monitor deploy/compose/compose.yaml deploy/compose/Dockerfile.prebuilt deploy/compose/.env.example \
    deploy/compose/.dockerignore deploy/restore.sh root@HOST:/opt/vdcm-monitor/
scp -r deploy/compose/backup-job root@HOST:/opt/vdcm-monitor/
```

Then on the host:

```bash
cd /opt/vdcm-monitor

# 1. the settings file, with a random database password
sed "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(openssl rand -hex 24)/" .env.example > .env
chmod 600 .env

# 2. the master key (32 random bytes) and the first administrator's password
head -c 32 /dev/urandom > secrets/master.key
openssl rand -base64 24 | tr -d '=+/\n' | head -c 24 > secrets/admin_password

# 3. ownership: the monitor runs as user 10001 inside its container, the backup service as 70 (postgres)
chown -R 10001:10001 secrets && chmod 700 secrets && chmod 600 secrets/master.key
chown 10001:10001 tls && chmod 700 tls
chown 70:70 backups && chmod 700 backups
chmod +x restore.sh

# 4. build the image and start (Compose does not build: the image is built by this command)
TAG=$(date -u +%Y%m%d-%H%M%S)
sed -i "s/^VDCM_MON_TAG=.*/VDCM_MON_TAG=$TAG/" .env
docker build -q -f Dockerfile.prebuilt -t "vdcm-monitor:$TAG" .
docker compose up -d
curl -s http://127.0.0.1:8080/readyz
```

If `secrets/` is not owned by `10001` the monitor cannot read its key and will not start. On macOS or Windows with Docker
Desktop (trial only, not tested) build with the architecture of the machine that runs the containers, and read
docs/OPERATIONS.md section 4.3.

## A4. Check that it runs

On the host:

```bash
cd /opt/vdcm-monitor
docker compose ps                            # monitor, postgres and victoriametrics: "Up"; monitor and postgres "healthy"
curl -s http://127.0.0.1:8080/readyz         # {"status":"ok","checks":{"database":"ok","schema":"ok","tsdb":"ok"}}
docker compose logs --tail 20 monitor        # JSON lines; there should be no "level":"ERROR"
```

`/readyz` says `ok` only when the database, the schema and the metrics store all answer. If something fails, see
docs/OPERATIONS.md section 13 (troubleshooting).

## A5. First sign-in

By default the monitor listens on the host's loopback only. Reach it through an SSH tunnel from your own computer:

```bash
ssh -N -L 8080:127.0.0.1:8080 root@HOST        # leave this running
```

Open <http://127.0.0.1:8080> in a browser. Sign in as **`admin`**; the password is in a file on the host. In a second terminal:

```bash
ssh root@HOST cat /opt/vdcm-monitor/secrets/admin_password
```

Then in the web UI: **Admin → Users**, change the administrator's password, and create named accounts for your team.

## A6. Back up the master key now

`/opt/vdcm-monitor/secrets/master.key` is the only thing that cannot be recreated: it encrypts the device passwords in the
database. Copy it somewhere safe (a password manager or vault), not only onto the host:

```bash
scp root@HOST:/opt/vdcm-monitor/secrets/master.key ./master.key     # then move it into your vault and delete the copy
```

The install is complete. To add your first device, see "First sign-in and first device" in docs/OPERATIONS.md (section 5):
**Devices → Add device**, the device's address and the REST account from "Before you start"; the services appear within about
five minutes.

---

# Part B: Kubernetes

> **Status.** The manifests are Kustomize (not Helm). They were installed and smoke-tested on a k3s test cluster on 2026-11-15
> (install, pod restarts, backup and restore, upgrade and roll back, TLS). Not yet tested: a real node loss, an Ingress, any
> AWS-managed Kubernetes (EKS). Try it on a test cluster first. **Run exactly one monitor replica**: the monitor has no leader
> election, so a second copy would poll every device twice.

You need: a Kubernetes cluster 1.27 or newer, `kubectl` 1.27 or newer (Kustomize is built in), `openssl`, a container registry the
cluster's nodes can pull from, a default StorageClass (check below) and a network path from the pods to your devices.

## B1. Check the cluster

```bash
kubectl version --client                 # 1.27 or newer
kubectl get nodes                        # every node Ready
kubectl get storageclass                 # one line must say "(default)"
```

If no StorageClass is marked `(default)`, the database volumes cannot be created: set one in your overlay (step B4) or mark one
as default. **Test that the cluster can reach a device** before anything else (replace the address):

```bash
kubectl run nettest --rm -i --restart=Never --image=busybox:1.36 -- nc -z -w 5 DEVICE_IP 8443 && echo reachable
```

## B2. Get the monitor image into a registry the cluster can pull from

The cluster needs an image of the monitor in a registry. Pick **one** of three ways. Replace `REGISTRY/NAME` with your registry
path, for example `123456789012.dkr.ecr.us-east-1.amazonaws.com/vdcm-monitor`, and keep the version number (the tag) you will
use again in step B4.

| You have | Use |
|---|---|
| Docker on your machine | Way 1 |
| only `kubectl` (no Docker) | Way 2 |
| an image that someone already built and pushed | Way 3 (no build at all) |

Ways 1 and 2 both build from `deploy/docker/Dockerfile` (the web UI, then the Go program with the UI embedded, then a small
runtime image) and push the result. They differ only in where the build runs.

**Way 1: build with Docker on your machine**

```bash
docker build -f deploy/docker/Dockerfile --build-arg VERSION=1.0.0 -t REGISTRY/NAME:1.0.0 .
docker push REGISTRY/NAME:1.0.0
```

(For nodes with another CPU type add `--platform linux/arm64`.)

**Way 2: build inside the cluster, without Docker** (needs only `kubectl`; run one build at a time)

This one command does the whole job: it builds the image **and** pushes it. There is no separate Docker step.

```bash
deploy/kubernetes/scripts/build-in-cluster.sh --image=REGISTRY/NAME --tag=1.0.0
```

For example, for Amazon ECR (replace the account number and region with yours):

```bash
deploy/kubernetes/scripts/build-in-cluster.sh --image=123456789012.dkr.ecr.us-east-1.amazonaws.com/vdcm-monitor --tag=1.0.0
```

The script streams the source into a temporary Job in the namespace `vdcm-build`, builds with Kaniko, pushes, and deletes the
Job and its registry credentials. A first build takes about 4 minutes. It needs the `aws` CLI for an Amazon ECR address (it logs
in itself); for another registry pass `--docker-config=FILE` (a Docker `config.json` with the login). `--help` lists the options.

**Way 3: use an image that already exists** (nothing is built or pushed)

Use this when a colleague or a build pipeline already pushed the image, or to move an installed monitor to another version. Point
the script at the repository and the tag; it checks that the tag exists (Amazon ECR only), writes the image into your overlay,
and with `--apply` rolls it out. Run it **after** step B3, because it edits your overlay:

```bash
deploy/kubernetes/scripts/use-image.sh --image=REGISTRY/NAME --tag=1.0.2 --overlay=my-site
```

It prints what it changed and keeps the old file as `kustomization.yaml.bak`. Step B4, point 1 (the image) is then already done.
The nodes must be able to pull from that registry (the paragraph after the ECR box below).

**Amazon ECR, in short:** create the repository first, then use Way 1 or Way 2 above.

```bash
aws ecr create-repository --repository-name vdcm-monitor
aws ecr get-login-password --region REGION | docker login --username AWS --password-stdin ACCOUNT.dkr.ecr.REGION.amazonaws.com   # Way 1 only
```

On EKS the node role pulls from ECR in the same account. On other clusters the nodes need registry credentials, or you add an
image pull secret (deploy/kubernetes/README.md, section 2).

## B3. Make your own overlay

The shipped overlays are `deploy/kubernetes/overlays/default` (a template), `.../nfs` (PostgreSQL on NFS) and
`.../k3s-ecr` (an example for k3s with a private Amazon ECR registry) and `.../example` (a larger example with node-local volumes; every value is a placeholder). **Make a copy to edit; do not edit the shipped ones.** The name is up to
you; this guide uses `my-site`:

```bash
cp -r deploy/kubernetes/overlays/default deploy/kubernetes/overlays/my-site
```

(Keep the copy inside `deploy/kubernetes/overlays/`: it refers to `../../base`.)

## B4. Edit the overlay

Open `deploy/kubernetes/overlays/my-site/kustomization.yaml` and change:

1. **The image**, to what you pushed in step B2 (skip this point if you used Way 3: the script already wrote it):

   ```yaml
   images:
     - name: vdcm-monitor
       newName: REGISTRY/NAME        # for example 123456789012.dkr.ecr.us-east-1.amazonaws.com/vdcm-monitor
       newTag: "1.0.0"
   ```

2. **The address people type**, under `configMapGenerator`, `literals` (used for links in notification messages; leave it as is
   if you have no notifications yet):

   ```yaml
   - VDCM_MON_PUBLIC_BASE_URL=https://monitor.example.com
   ```

3. **Optional, remove the `#` to turn on** (under `components:`):
   * `../../components/backup`: a nightly database dump into its own volume (recommended);
   * `../../components/tls-auto`: the monitor serves HTTPS itself with a generated CA. If you use it, also set
     `VDCM_MON_TLS_HOSTS` (the commented line under `literals`) to every IP address and name people type to open the UI;
   * `../../components/apparmor-unconfined`: **only** if PostgreSQL later fails with `Permission denied` on signals
     (deploy/kubernetes/README.md, section 11.1).
4. **Optional, storage:** the database asks for 10 Gi and the metrics for 20 Gi on the default StorageClass. A commented
   `patches:` example at the end of the file shows how to change the size or the StorageClass.

Check that it renders (this prints the manifests; an error means a typo):

```bash
kubectl kustomize deploy/kubernetes/overlays/my-site | head -20
```

Keep `namespace: vdcm-monitor` in the file: without it the optional components land in the wrong namespace.

## B5. Create the namespace and the secrets

```bash
deploy/kubernetes/scripts/create-secrets.sh
```

This creates the namespace `vdcm-monitor` and a Secret with random values: the master key (encrypts device passwords), the
first administrator's password and the database password. It prints no secret, and it refuses to overwrite an existing Secret.
If you do not want your current kubectl context, pass `--context=NAME` to this script, and `--context NAME` to every `kubectl` command below.

## B6. Install

```bash
kubectl apply -k deploy/kubernetes/overlays/my-site
kubectl -n vdcm-monitor rollout status deploy/vdcm-monitor --timeout=10m
kubectl -n vdcm-monitor get pods,pvc
```

Wait until `postgres-0`, `victoriametrics-0` and the `vdcm-monitor-...` pod are all `1/1 Running` and every claim is `Bound`.
The first start takes a minute or two (the database is created and migrated). If a pod stays `Pending`, run
`kubectl -n vdcm-monitor describe pod POD` and `kubectl -n vdcm-monitor describe pvc data-postgres-0`: the usual causes are no
default StorageClass or a registry the nodes cannot reach (`ImagePullBackOff`).

## B7. Check that it runs

```bash
deploy/kubernetes/scripts/smoke-test.sh                       # PASS lines; add --with-backup if you turned on the backup component
kubectl -n vdcm-monitor exec deploy/vdcm-monitor -- /usr/local/bin/vdcm-monitor migrate status    # version=34 pending=false
```

(`version` may be higher in a later release; `pending=false` is what matters.)

## B8. Open the web UI and sign in

```bash
kubectl -n vdcm-monitor port-forward svc/vdcm-monitor 8080:8080
```

Open <http://127.0.0.1:8080> (with the `tls-auto` component: <https://127.0.0.1:8080>, and install the generated CA from
`/tls` on that page). For a permanent address put an Ingress or a load balancer in front
(deploy/kubernetes/README.md, section 4). Sign in as **`admin`**; the password is in the Secret:

```bash
kubectl -n vdcm-monitor get secret vdcm-monitor-secrets -o jsonpath='{.data.admin_password}' | base64 -d; echo
```

Then in the web UI: **Admin → Users**, change the administrator's password.

## B9. Back up the master key now

The master key is the only thing that cannot be recreated: it encrypts the device passwords in the database.

```bash
kubectl -n vdcm-monitor get secret vdcm-monitor-secrets -o jsonpath='{.data.master\.key}' | base64 -d > master.key
```

Move `master.key` into a password manager or vault and delete the local copy.

The install is complete. To add your first device, see "First sign-in and first device" in docs/OPERATIONS.md (section 5):
**Devices → Add device**, the device's address and the REST account from "Before you start". The monitor's traffic to the devices
leaves the cluster from a node address: if a device allow-lists the monitor's address, allow the **node** addresses.

---

## Where to go next

* Settings, upgrade, roll back, backup and restore, disk space, HTTPS, security, troubleshooting, uninstall:
  [docs/OPERATIONS.md](docs/OPERATIONS.md).
* Kubernetes in depth (NFS storage, sizing, upgrade, backup, AppArmor, what is and is not tested):
  [deploy/kubernetes/README.md](deploy/kubernetes/README.md) and [deploy/kubernetes/SMOKE_TEST.md](deploy/kubernetes/SMOKE_TEST.md).
* The Compose files and the deploy script in detail: [deploy/README.md](deploy/README.md).
* Docker Compose from a ready-made image: [deploy/docker-compose/README.md](deploy/docker-compose/README.md).
