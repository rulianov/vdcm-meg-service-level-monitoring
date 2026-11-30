# Running the monitor on Kubernetes

Plain manifests with Kustomize (`kubectl apply -k`), no Helm. One namespace, three workloads, on the cluster's **default
StorageClass** unless you choose otherwise.

> **Status.** Installed and tested on a test cluster (2026-11-15: k3s v1.36 on Ubuntu 26.04, one real node, default
> StorageClass NFS 4.1, image in a private Amazon ECR, built inside the cluster with `scripts/build-in-cluster.sh`). The install
> reaches ready, `scripts/smoke-test.sh --expect-nfs --with-backup` passes, and the manual parts of `SMOKE_TEST.md` were run
> (pod restarts, backup and restore, upgrade and roll back, TLS, device reachability): results are in its table. That run found
> eight faults, all fixed here: the monitor pod could not start (its secrets volume clashed with the service account token
> mount), the helper scripts failed on the bash 3.2 of macOS, PostgreSQL could not signal its own processes under the node's
> AppArmor profile (`components/apparmor-unconfined`, 11.1), the optional components were created in the `default` namespace
> (the overlays now set `namespace:`), the backup job failed because a new pod could not reach PostgreSQL in its first seconds
> (it now waits), `components/tls-auto` silently replaced the hosts you set in your overlay, the smoke test read the NFS mount
> from a command that prints nothing in the PostgreSQL image, and the documented restore check could not run. **Not run:** a
> real node loss (one shared node), adding a device (the REST password is typed by a person), an Ingress, a build with a real
> new migration, a second cluster, and any AWS-managed Kubernetes (EKS). PostgreSQL commits took 46 ms on that NFS: see
> `SMOKE_TEST.md` section 4. The lab Compose stack remains the tested way to run the monitor (`INSTALL.md`, `docs/OPERATIONS.md`).

## 1. What you get

| Object | Kind | Notes |
|---|---|---|
| `vdcm-monitor` | Deployment, **1 replica**, strategy `Recreate` | web UI, API, collector, engine and notifier in one process, as in the lab |
| `postgres` | StatefulSet, 1 replica, `postgres:17-alpine` | volume `data`, 10 Gi by default |
| `victoriametrics` | StatefulSet, 1 replica, `v1.155.0` | volume `data`, 20 Gi by default, retention from `VM_RETENTION` |
| `vdcm-monitor-config` | ConfigMap (generated, hashed name) | all settings: `base/config.env` |
| `vdcm-monitor-secrets` | Secret (made by a script, **not** in the manifests) | master key, admin password, database password and URL |
| NetworkPolicies | | PostgreSQL and VictoriaMetrics accept connections from the monitor only |
| optional: `components/tls-auto`, `components/backup` | | HTTPS by the monitor itself; nightly `pg_dump` |
| optional: `components/upgrades` | | a 10 GiB volume for device software packages (the Upgrades page); without it uploads are off (docs/OPERATIONS.md 11.1) |

**Why one monitor replica.** Only one engine and one collector may run, and this code has no leader election or device
sharding for them (the architecture document describes both as the plan for scale-out; I found no implementation when I
looked). A second replica would poll every device twice and run two engines. The rate-limit and lockout counters are also per
process. `Recreate` makes sure the old pod is gone before the new one migrates the database. An upgrade is therefore a
short outage, as in Compose; the pod restarts in seconds and metrics have a small gap.

**Requirements.** Kubernetes 1.27 or later (`persistentVolumeClaimRetentionPolicy`), `kubectl` 1.27 or later (Kustomize is built
in), a default StorageClass with dynamic provisioning (or NFS, section 5), a container registry the nodes can pull from, and a
network path from the pods to the vDCM and MEG devices (section 6).

## 2. Build the image

The cluster needs an image of the monitor. `deploy/docker/Dockerfile` builds the web UI and the binary from source (the
Compose file's `Dockerfile.prebuilt` only wraps a binary made elsewhere, and is not what you want here). The build has been
run (2026-11-15; about 4 minutes, a 75 MB source context). From the repository root, **with Docker**:

```bash
docker build -f deploy/docker/Dockerfile --build-arg VERSION=1.0.0 -t registry.example.com/vdcm-monitor:1.0.0 .
docker push registry.example.com/vdcm-monitor:1.0.0
```

For a cluster of another CPU architecture add `--platform linux/arm64` (the build is pure Go). Put the same name and tag into
your overlay (`images:`). If the registry needs a login, create an image pull secret in the namespace and add it to the
Deployment with a patch (`imagePullSecrets`).

**Without Docker** (a laptop with only `kubectl`): `scripts/build-in-cluster.sh` builds the same Dockerfile inside the cluster
with Kaniko and pushes the result. It streams the source into a temporary Job, keeps the registry token in a Secret only while
the build runs, and deletes both afterwards.

```bash
deploy/kubernetes/scripts/build-in-cluster.sh --image=registry.example.com/vdcm-monitor --tag=1.0.0 [--docker-config=FILE]
```

**An image that already exists** (nothing is built): `scripts/use-image.sh` writes a registry, repository and tag into your
overlay's `images:` entry, checks that the tag exists when the registry is Amazon ECR, and with `--apply` rolls it out and waits
for the monitor. Use it to install from an image someone else pushed, or to move a running install to a new tag.

```bash
deploy/kubernetes/scripts/use-image.sh --image=registry.example.com/vdcm-monitor --tag=1.0.2 --overlay=my-site [--apply]
```

### 2.1 Amazon ECR

```bash
aws ecr create-repository --repository-name vdcm-monitor --image-scanning-configuration scanOnPush=true
# with Docker:
aws ecr get-login-password --region REGION | docker login --username AWS --password-stdin ACCOUNT.dkr.ecr.REGION.amazonaws.com
docker build -f deploy/docker/Dockerfile --build-arg VERSION=1.0.0 -t ACCOUNT.dkr.ecr.REGION.amazonaws.com/vdcm-monitor:1.0.0 .
docker push ACCOUNT.dkr.ecr.REGION.amazonaws.com/vdcm-monitor:1.0.0
# or without Docker (it logs in to ECR itself with the aws CLI):
deploy/kubernetes/scripts/build-in-cluster.sh --image=ACCOUNT.dkr.ecr.REGION.amazonaws.com/vdcm-monitor --tag=1.0.0
```

The nodes must be able to pull from the registry: on EKS the node role does it for a repository in the same account; on other
clusters the container runtime needs registry credentials (k3s: `registries.yaml`) or an image pull secret. `overlays/k3s-ecr`
is the overlay used for the first install (an ECR image, the AppArmor component of section 11.1, the default StorageClass);
copy it and change the image name.

## 3. Install

The overlays that ship are `overlays/default` (default StorageClass, a template with placeholders), `overlays/nfs` (PostgreSQL on
NFS, section 5.2) and `overlays/k3s-ecr` (k3s with a private ECR, section 2.1) and `overlays/example` (placeholders only). **`overlays/prod` does not exist until you make it**:
step 1 copies a shipped overlay to that name (use any name you like, and keep it in your own version control). To try the
install without copying, `overlays/default` renders and applies as it is, but its image is the placeholder
`registry.example.com/vdcm-monitor`, so the pods stay in `ImagePullBackOff` until you set a real image.

```bash
# 1. a copy of the overlay you want, edited: image name and tag, public address, sizes
cp -r deploy/kubernetes/overlays/default deploy/kubernetes/overlays/prod      # or overlays/nfs, section 5
$EDITOR deploy/kubernetes/overlays/prod/kustomization.yaml

# 2. the namespace and the Secret (random values, nothing printed; refuses to overwrite an existing Secret)
deploy/kubernetes/scripts/create-secrets.sh

# 3. everything else (your copy from step 1, not a shipped overlay)
kubectl apply -k deploy/kubernetes/overlays/prod
kubectl -n vdcm-monitor rollout status deploy/vdcm-monitor
```

The script applies `base/namespace.yaml`, so the namespace has its Pod Security labels and `kubectl apply -k` has nothing to
warn about. With `components/apparmor-unconfined` the apply prints a warning that the pod "would violate
PodSecurity restricted" (the namespace also has `warn: restricted`); it is expected and harmless.

**Keep `namespace: vdcm-monitor` in your overlay** (the shipped overlays have it). The `namespace:` of the base does not reach
the optional components: without the line in the overlay the backup CronJob and claim, or the TLS claim, are created in
whatever namespace your `kubectl` context uses (`default`) and the monitor never sees them.

Add `--context=NAME` to the script and `--context NAME` to `kubectl` when you do not work on the current context.
`--database-url=postgres://...` makes the Secret point at your own PostgreSQL; then remove `postgres.yaml` from the base
you use (copy the base and edit it), because the bundled one would sit unused.

**Back up the master key now.** It is the only thing that cannot be recreated: it encrypts the device passwords in the database.

```bash
kubectl -n vdcm-monitor get secret vdcm-monitor-secrets -o jsonpath='{.data.master\.key}' | base64 -d > master.key
```

Keep it in a password manager or vault, not on the cluster only. The first administrator's password:

```bash
kubectl -n vdcm-monitor get secret vdcm-monitor-secrets -o jsonpath='{.data.admin_password}' | base64 -d; echo
```

Sign in as `admin`, change the password under Admin > Users, and continue with `docs/OPERATIONS.md` section 5 (first device).

## 4. Reaching the UI

The Service `vdcm-monitor` is `ClusterIP` on port 8080. Pick one:

* **Try it:** `kubectl -n vdcm-monitor port-forward svc/vdcm-monitor 8080:8080`, then open http://127.0.0.1:8080.
* **Check the ingress controller first:** `kubectl get ingressclass`. The class in the Ingress (`ingressClassName`) must be one that
  exists. An Ingress that names a class with no controller (`nginx` on a k3s cluster, which ships Traefik) is accepted and
  then **ignored**: no ADDRESS, no certificate, nothing served. The host name then falls through to whatever else answers on the
  node: on the test cluster another team's catch-all route (a Gateway listener on port 80 with no host name) answered with
  *their* UI for any host name that pointed at the node. Use the example that fits your controller:
  `examples/ingress-traefik.yaml` (k3s) or `examples/ingress-nginx.yaml` (ingress-nginx).
* **Ingress with TLS (recommended):** `examples/ingress-nginx.yaml`. TLS ends at the Ingress, the monitor stays on plain
  HTTP inside the cluster. Set `VDCM_MON_PUBLIC_BASE_URL` to the address users type (`https://monitor.example.com`) so the links
  in notifications work. The Ingress must keep WebSocket connections open (the example sets one hour for ingress-nginx).
* **LoadBalancer or NodePort, by IP address, with the monitor's own certificate:** add `../../components/tls-auto` to your
  overlay and set `VDCM_MON_TLS_HOSTS` in the **overlay's** `configMapGenerator` (`behavior: merge`; the component does not set it, because
  a value in a component would win over yours) to every IP address and name people type (the load balancer's address, the
  node addresses for a NodePort). The monitor makes a private CA and a certificate for them and keeps both in a 64 Mi volume,
  so browsers keep trusting the CA across restarts. Each device installs the CA once from `https://ADDRESS:8080/tls`
  (`docs/OPERATIONS.md` section 12.1). Change the Service to `type: LoadBalancer` or `NodePort` with a patch. The probes use plain
  HTTP on the same port, which the monitor allows for `/healthz`, `/readyz` and `/tls*`.

The monitor takes the client address from the TCP connection and does not trust `X-Forwarded-For`. Behind an Ingress or load
balancer the audit log and the sign-in rate limit therefore see the proxy's address for every user (`docs/OPERATIONS.md` section 12).

## 5. Storage

### 5.1 The default StorageClass (the base)

Nothing to configure: both StatefulSets ask for a `ReadWriteOnce` volume without naming a class, and the default class
provisions it. Check that one exists: `kubectl get storageclass` shows `(default)` next to one of them.

Things worth knowing:

* **Sizes** (`10Gi` PostgreSQL, `20Gi` metrics) are starting values. The lab, with five devices, holds 375 MB of PostgreSQL
  and 338 MB of metrics at 90 days of retention, so these leave a lot of room; raise them with the number of devices and
  `VM_RETENTION`. Change them in the overlay with a patch (see the comment in `overlays/default`). A volume can grow only if
  its StorageClass has `allowVolumeExpansion: true`, and never shrinks.
* **Data survives** `kubectl delete -k`: the StatefulSets keep their claims (`whenDeleted: Retain`) and the claims are
  not part of the manifests. Delete the claims yourself to wipe the data.
* **PostgreSQL data directory** is a sub-directory of the volume (`PGDATA=.../data/pgdata`), so a `lost+found` or an odd
  owner at the volume root does not stop it from starting.
* **Disk-space page.** The monitor measures the free space of the two data volumes by reading them (`VDCM_MON_DISK_PATHS`).
  In Compose it mounts both read-only. This deployment does **not** mount them into the monitor pod, so that page cannot see the
  volumes' free space here. The reason: to share a block volume the monitor pod would have to run on the PostgreSQL node, and
  a pod-level `fsGroup` can make the kubelet change ownership of every file on a volume it mounts, which could make
  PostgreSQL refuse to start. I have not tested it, so I left it out. Use your storage system's alarms, or the kubelet's
  `kubelet_volume_stats_available_bytes`, for the free space of the volumes. **When both volumes are on one disk** (for
  example two folders of one node-local disk), set `VDCM_MON_DISK_SHARED=postgres=victoriametrics` in the overlay's
  `configMapGenerator` literals (see `overlays/example`) and restart the monitor: the page then shows that disk once, with the
  free space VictoriaMetrics reports for it, and the "disk of PostgreSQL is not monitored" warning goes away. The monitor
  cannot check the setting, so leave it unset when the volumes are on different disks (NFS, two separate disks): the warning
  then stays, which is right. The size of the database and of the metrics is still
  read from PostgreSQL and VictoriaMetrics themselves; I did not test that page on Kubernetes.

### 5.2 NFS

**Short answer:** yes, a database on NFS needs specific settings, listed below, and the monitor's *configuration* needs no
volume at all.

**The configuration is not on a volume.** Settings are in a ConfigMap, the keys and passwords in a Secret; both live in
Kubernetes' own store. The only file that behaves like configuration is the generated CA of `components/tls-auto`, which is
optional (and which an Ingress with TLS makes unnecessary). If you use it, its 64 Mi claim follows the same ownership rules
as below (the monitor runs as uid 10001).

**What the database needs from NFS.** PostgreSQL's own documentation allows NFS if it is mounted `hard` and the server
exports `sync`; it is still the weakest place for a database (every commit waits for a network round trip, and a wrong
option corrupts data silently). At the size of this deployment the load is small, but if you have block storage, prefer it
for PostgreSQL and use NFS for the backups (`components/backup`).

| Where | Setting | Why |
|---|---|---|
| NFS server, `/etc/exports` | **`sync`**, never `async` | with `async` the server acknowledges a write before it is on disk; a server crash then loses committed transactions or corrupts the database |
| NFS server | `no_subtree_check`; `root_squash` is fine if you follow the ownership row | |
| Client mount options | **`hard`**, never `soft` | `soft` returns I/O errors after a timeout, and PostgreSQL treats a failed write as fatal at best |
| Client mount options | **`nfsvers=4.1`** (or 4.2) | lock state survives a server restart; with v3 you would need a working lockd |
| Client mount options | `noatime,timeo=600,retrans=2` | `timeo` is in tenths of a second (60 s) |
| Ownership | the data directory must belong to the container user: **uid/gid 70** (`postgres:17-alpine`; 999 on the Debian image) | PostgreSQL refuses to start if it does not own its directory, and requires it to be `0700` or `0750` |
| Ownership | `fsGroup` does **not** fix it | Kubernetes does not apply `fsGroup` to most NFS volumes (in-tree NFS and csi-driver-nfs by default), so set the owner on the server |
| One writer | one PostgreSQL per directory | NFS does not enforce `ReadWriteOnce`; two PostgreSQL servers on the same directory destroy it. The StatefulSet has `replicas: 1`; never scale it or point a second database at the same export |
| Outage behaviour | `hard` means a pod waits, it does not fail | if the NFS server is down, PostgreSQL stalls and the monitor goes not-ready; both continue when the server returns |

**Two ways to provide the volume**, both with `hard` and NFS 4.1. `overlays/nfs` implements the first; the second is in
`overlays/nfs/static-pv.example.yaml`.

1. **Dynamic, with the NFS CSI driver** (simplest). Install the driver once, then use `overlays/nfs`. The nodes need the NFS
   client package (`nfs-common` on Debian and Ubuntu, `nfs-utils` on RHEL and Rocky).

   ```bash
   helm repo add csi-driver-nfs https://raw.githubusercontent.com/kubernetes-csi/csi-driver-nfs/master/charts
   helm install csi-driver-nfs csi-driver-nfs/csi-driver-nfs --namespace kube-system   # pin a current --version
   ```

   Edit `server` and `share` in `overlays/nfs/storageclass-nfs.yaml`. The driver makes one sub-directory per claim. The
   StorageClass sets `mountPermissions: "0777"` on it, so the database user (uid 70) can write there whatever the
   export's squash setting; PostgreSQL's own `pgdata` directory inside is `0700`. The class has `reclaimPolicy: Retain`, so
   deleting a claim never deletes the database.
2. **Static volumes, on directories you prepared** (strictest, nothing world-writable): on the server
   `mkdir -p /exports/vdcm-monitor/postgres && chown 70:70 ... && chmod 0700 ...`, export with `root_squash`, and create the
   PersistentVolume from the example, with `claimRef` pointing at `data-postgres-0` so no other claim can take it.

**Verify after installing**, from the PostgreSQL pod:

```bash
kubectl -n vdcm-monitor exec postgres-0 -- sh -c 'id; grep /var/lib/postgresql/data /proc/mounts; ls -ld /var/lib/postgresql/data/pgdata'
```

The mount line must show `nfs4`, `vers=4.1` (or 4.2) and `hard`, not `soft`; `pgdata` must be owned by `postgres` with mode `drwx------`.

**VictoriaMetrics on NFS: not recommended.** As I remember its documentation, it asks for local or block storage and advises
against network file systems; I did not re-check that while writing this. The overlay keeps the metrics volume on the default
StorageClass. Metrics are history, not the system of record (losing them leaves empty charts and breaks nothing), which is
why NFS for them is a risk you can accept if you have no other storage: uncomment the second patch in `overlays/nfs`, use
the same mount options and the same ownership rules (the metrics pod runs as uid 10001), and keep an eye on I/O errors in its log.

## 6. The devices

The collector and the engine run in the monitor pod, so the **pod** must reach every vDCM and MEG on the addresses you
register (REST and the metrics port), and nothing inside the cluster has to reach out. A pod's traffic leaves the cluster from
a node address (SNAT) unless your network plugin routes pod addresses: if a device allow-lists the monitor's address, allow the
node addresses, or give the monitor an egress gateway address. Test it before anything else:

```bash
kubectl -n vdcm-monitor exec deploy/vdcm-monitor -- wget -q -O /dev/null -T 5 http://DEVICE_IP:PORT/ && echo reachable
```

(any HTTP answer, including an error page, proves the path; the image has no shell tools beyond what BusyBox provides). The
REST port of a vDCM is HTTPS (8443) with a private certificate: BusyBox `wget` answers `certificate verify failed`, which
still proves the path, and `nc -z -w 5 DEVICE_IP 8443 && echo open` says it plainly. Checked from the test cluster's monitor
pod (2026-11-15): the metrics port 9123 and the REST port 8443 of lab devices answer.
The NetworkPolicies restrict only what reaches PostgreSQL and VictoriaMetrics; the monitor's own egress is open on purpose. If
your cluster has a default-deny egress policy, add one that allows the monitor pod to reach the device networks, DNS and your
webhook targets.

## 7. Settings

Every setting is an environment variable, described in `docs/OPERATIONS.md` section 7. The ones you are likely to change are in
`base/config.env`; change them in your overlay with `behavior: merge` (see `overlays/default`), and `kubectl apply -k` again.
The ConfigMap name carries a hash of its content, so changing a value restarts the pods that use it.

| Variable | In this deployment |
|---|---|
| `VDCM_MON_PUBLIC_BASE_URL` | the address users type (`https://monitor.example.com`); empty means no links in notifications |
| `VM_RETENTION` | metrics retention; the VictoriaMetrics pod restarts on change |
| `VDCM_MON_LOG_LEVEL` | `info` by default |
| `VDCM_MON_TLS`, `VDCM_MON_TLS_HOSTS` | `off`; `components/tls-auto` sets `auto` and the hosts |
| `VDCM_MON_NOTIFY_*` | webhook target rules, add to `config.env` when needed |
| `VDCM_MON_DATABASE_URL`, master key, admin password | from the Secret, never the ConfigMap |

## 8. Upgrade and roll back

1. **Back up** (section 9): at least a database dump. A rollback means restoring it; the schema only moves forward
   (`docs/OPERATIONS.md` section 9.3).
2. Build and push the new image (section 2), change `newTag` in your overlay, `kubectl apply -k`. The monitor pod is replaced
   and applies the database changes at start-up.
3. Check: `kubectl -n vdcm-monitor rollout status deploy/vdcm-monitor`, then the schema version:
   `kubectl -n vdcm-monitor exec deploy/vdcm-monitor -- /usr/local/bin/vdcm-monitor migrate status`.
4. Roll back: scale the monitor to zero (`kubectl -n vdcm-monitor scale deploy/vdcm-monitor --replicas=0`), restore the dump
   (section 9), put the old tag back in the overlay, `kubectl apply -k`, and check that it is back to one replica (the apply did
   it on the test cluster; `scale --replicas=1` is harmless). Tested 2026-11-15: 14 s for the upgrade, 82 s for the roll back
   including the restore of a small database.

PostgreSQL and VictoriaMetrics are upgraded by changing their image in a patch; read `docs/OPERATIONS.md` section 9.2 first (a PostgreSQL
major version is a dump and restore, not an in-place change).

## 9. Backup and restore

| What | How |
|---|---|
| **Master key** | copy it out once (section 3). It never changes. |
| PostgreSQL | `components/backup`: nightly `pg_dump -Fc` into the claim `vdcm-monitor-backup`, newest 7 kept. A dump on the same disk as the database does not survive losing the disk: put that claim on another StorageClass (NFS is a good fit) or copy the dumps off the cluster. |
| Metrics | optional. VictoriaMetrics' snapshot API (`/snapshot/create` on port 8428) makes a consistent copy on the same volume; copy it from there. |
| Configuration | your overlay directory, in version control. The Secret is not in it: the master key is in your vault, the other values can be recreated. |

A dump by hand, any time:

```bash
kubectl -n vdcm-monitor exec postgres-0 -- sh -c 'pg_dump -U monitor -Fc monitor' > backup-$(date -u +%Y%m%d-%H%M%S).dump
```

Restore (replaces the database content; the monitor is stopped meanwhile):

```bash
kubectl -n vdcm-monitor scale deploy/vdcm-monitor --replicas=0
kubectl -n vdcm-monitor exec postgres-0 -- sh -c 'dropdb -U monitor monitor && createdb -U monitor monitor'
kubectl -n vdcm-monitor exec -i postgres-0 -- sh -c 'pg_restore -U monitor -d monitor --no-owner' < backup-YYYYMMDD-HHMMSS.dump
kubectl -n vdcm-monitor scale deploy/vdcm-monitor --replicas=1
```

The restored database only works with the **same master key**; with another one every stored device password is unreadable
and has to be entered again.

## 10. Sizing

Measured on the lab (five devices, all roles in one process): monitor about 115 MiB and 7% of a core, PostgreSQL about
330 MiB, VictoriaMetrics about 620 MiB. The requests and limits in the manifests are starting values from those numbers with
headroom (monitor 256 Mi request, 1 Gi limit; PostgreSQL 512 Mi, 1 Gi; VictoriaMetrics 512 Mi, 2 Gi), not a sizing for your
fleet. `docs/LOAD_TEST.md` has the load-test results for larger device counts. A memory limit is a kill line: if a pod is
`OOMKilled` (`kubectl describe pod`), raise its limit.

## 11. Troubleshooting

| Symptom | Look at |
|---|---|
| the backup CronJob or claim is in the wrong namespace (`kubectl get cronjob -A`) | your overlay has no `namespace: vdcm-monitor`; add it, apply, and delete the strays |
| a Job or a new pod cannot reach PostgreSQL in its first seconds (`Connection refused`, `no response`) while the policy allows it | the network plugin (k3s's kube-router) programs a pod's NetworkPolicy rules a few seconds after it starts; retry or wait for the database first, as the backup job does |
| `postgres-0` stays `Pending` | `kubectl -n vdcm-monitor describe pvc data-postgres-0`: no default StorageClass, or the NFS class cannot reach the server |
| `postgres-0` crash-loops with `data directory ... has wrong ownership` or `invalid permissions` | the volume's owner is not uid 70, or the directory is not `0700`/`0750`: section 5.2 |
| `postgres-0` restarts two or three times at first start, logs `could not send stop signal ... Permission denied` or `could not signal for checkpoint: Permission denied`, or takes the full 60 s to stop | the node's AppArmor profile: section 11.1 |
| monitor pod: `RunContainerError`, `read-only file system` when mounting `/var/run/secrets/kubernetes.io/serviceaccount` | an older manifest mounted the Secret at `/run/secrets`; use the current `base/monitor.yaml` (`/etc/vdcm-monitor/secrets`) |
| `postgres-0` logs `could not resize shared memory segment` | the `/dev/shm` volume is missing from the pod (the manifest has it) |
| monitor pod waits in `Init:0/1` | PostgreSQL is not ready yet, or the NetworkPolicy blocks it (check that your network plugin's policy labels match) |
| monitor pod restarts with a database error | wrong `database-url` in the Secret: `kubectl -n vdcm-monitor logs deploy/vdcm-monitor` |
| `ImagePullBackOff` | the image name and tag in the overlay, and the pull secret |
| sign-in loops back to the login page | with TLS at an Ingress the cookie is `Secure`: the Ingress must send `X-Forwarded-Proto: https` |
| the live view reconnects every minute | the Ingress closes idle WebSockets: raise its read timeout (section 4) |
| device shows unreachable from the monitor | section 6: test from inside the pod |

### 11.1 PostgreSQL and the node's AppArmor profile

**Cause (found on the node, 2026-11-15).** On k3s v1.36.5 (containerd 2.3.4) with Ubuntu 26.04 (kernel 7.0, AppArmor 5.0.2) the
processes of every container run with the AppArmor label `cri-containerd.apparmor.d//&unconfined`: the runtime's default
profile *stacked* on `unconfined`. The default profile that containerd generates only allows signals and ptrace to a peer whose
label is exactly `cri-containerd.apparmor.d`, so a signal between two processes of the same container (the same label,
the stacked one) is denied. The kernel log says it (`journalctl -k | grep 'apparmor="DENIED"'`):

```
apparmor="DENIED" operation="signal" class="signal" profile="cri-containerd.apparmor.d" comm="postgres" requested_mask="send"
denied_mask="send" signal=int peer="cri-containerd.apparmor.d//&unconfined"
```

In 8 hours the node logged 849 such denials: PostgreSQL (SIGINT, SIGUSR1, SIGQUIT, SIGKILL), the Go programs (the monitor and
VictoriaMetrics: SIGURG, which the Go runtime uses to preempt its own threads; harmless to them, and only noise), NATS and
`tini`. **Every container on that node with the default profile is affected**, not only ours; PostgreSQL is the one that breaks,
because it manages its processes with signals. Whether the stack comes from the runtime (runc and containerd generating the
label) or from AppArmor 5 on this kernel was not established.

**Symptoms.** `kill` returns `Permission denied` (`sh: can't kill pid N: Permission denied` inside the pod). The first start of
PostgreSQL dies after initdb (`pg_ctl: could not send stop signal`), a start after an unclean stop sits in crash recovery for
minutes and fails with `could not signal for checkpoint`, and a pod stop takes the whole 60 s of the grace period and ends in
SIGKILL, so the next start is a crash recovery. The pod becomes ready after two or three restarts and about 12 minutes. It is not
NFS (it also happens on node-local storage). The other PostgreSQL on that cluster (CloudNativePG) uses
`appArmorProfile: Unconfined` for the same reason.

**What this repository does.** `components/apparmor-unconfined` (`overlays/k3s-ecr` has it): PostgreSQL's pod runs unconfined,
and the namespace enforces the `privileged` Pod Security level because `baseline` forbids that. With it the same cluster stops
the pod in 3 s, shuts down cleanly and is ready 11 s after a restart. The pod is still non-root with no capabilities and the
default seccomp profile, but it loses AppArmor confinement, and any pod in that namespace may now ask for privileged settings.
Do not add the component where PostgreSQL starts cleanly. A StatefulSet does not replace a pod that is not ready when you change
its template: delete `postgres-0` yourself after `kubectl apply`.

**The fix on the node side (not done, not tested here; for whoever runs the cluster):**

1. A custom AppArmor profile, loaded on every node, that is the default one plus
   `signal (send, receive) peer=cri-containerd.apparmor.d//&unconfined,` and the same for `ptrace`; the workloads then use
   `appArmorProfile: {type: Localhost, localhostProfile: NAME}`. Confinement stays, signals work.
2. Check the release notes of runc, containerd and k3s for the stacked `//&unconfined` label, and of AppArmor for the signal
   mediation of stacked labels, and move to a version that fixes it (the node runs containerd 2.3.4 and AppArmor 5.0.2).
3. Switch the default profile off for the whole cluster (`disable_apparmor` in the k3s containerd template): every pod then runs
   unconfined. Simple and broad; it removes a protection for all workloads.

An external PostgreSQL (`--database-url`) avoids the question for this application.

## 12. Testing the install

`SMOKE_TEST.md` is the checklist for the first run on a test cluster (install, storage and NFS latency, isolation, data
survival, node loss, backup and restore, upgrade, devices, TLS), and `scripts/smoke-test.sh` runs its read-only part.

## 13. What is not here

* **No Helm chart.** `deploy/helm` is still empty. Kustomize needs nothing but `kubectl`, and a chart's main benefit, one
  Deployment per role (`api`, `collector`, `engine`, `notifier`) with leader election, has nothing to template yet: the monitor
  runs all roles in one process, and there is no leader election or device sharding (section 1). A chart for what exists
  (values for image, storage, TLS, ingress, `helm upgrade` and `helm rollback`) is task M7-07 in `docs/TASKS.md`.
* **No high availability.** One monitor, one PostgreSQL, one VictoriaMetrics, each a single pod (section 1). A node loss means the
  pod restarts elsewhere once its volume can be attached there (immediately with NFS, after the detach with block volumes).
  A replicated PostgreSQL (CloudNativePG, a managed service) can be used through `--database-url`.
* **No OIDC, no trusted-proxy option**, as in Compose (`docs/OPEN_QUESTIONS.md`).
