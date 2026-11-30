# Smoke test for the Kubernetes deployment

Run this once on a **test cluster** after the first install, and again after any change to the manifests, the storage
class or the image. It proves what the Compose lab already proves (the stack starts, the data survives, upgrade and restore
work) plus what is specific to Kubernetes and NFS. First run 2026-11-15 on a k3s cluster (NFS default StorageClass, ECR
image): `scripts/smoke-test.sh` passes (section 2 to 5) and a pod restart is clean; sections 6 to 10 were **not** run. The run
found six faults that are fixed (README.md, status); a later run with `--expect-nfs --with-backup` passes too, and `migrate
status`, `pg_dump` by hand and `--version` of the image work as written in README.md. Record what you see and fix the manifests, not the test.

`scripts/smoke-test.sh` does the checks that change nothing (sections 2 to 5, and the backup dump of section 7 with
`--with-backup`). Sections 6, 8, 9 and 10 and the restore half of 7 are manual, because they delete pods, need a person or
need your addresses.

```bash
deploy/kubernetes/scripts/smoke-test.sh [--namespace=vdcm-monitor] [--context=NAME] [--expect-nfs] [--with-backup]
```

## 1. Before the install

| Check | Command | Pass |
|---|---|---|
| A default StorageClass exists (default overlay) | `kubectl get storageclass` | one line says `(default)` |
| NFS client on every node (NFS overlay) | `ssh NODE 'mount.nfs -V \|\| rpm -q nfs-utils \|\| dpkg -s nfs-common'` | present |
| The NFS export is reachable from a node | `ssh NODE 'showmount -e NFS_SERVER'` | lists the export |
| NFS server exports with `sync` | `exportfs -v` on the server | `sync`, not `async` |
| The image is pullable | `kubectl run t --rm -it --restart=Never --image=REGISTRY/vdcm-monitor:TAG -- --version` | prints a version |
| NetworkPolicy is enforced by the CNI | your CNI's documentation (Calico, Cilium and others enforce it; flannel alone does not) | known |

## 2. Install reaches ready

```bash
deploy/kubernetes/scripts/create-secrets.sh
kubectl apply -k deploy/kubernetes/overlays/prod      # your copy of a shipped overlay (README.md section 3, step 1)
kubectl -n vdcm-monitor rollout status deploy/vdcm-monitor --timeout=10m
kubectl -n vdcm-monitor get pods,pvc
```

Pass: `postgres-0`, `victoriametrics-0` and the monitor pod are `Running` and `Ready`, every claim is `Bound`, no pod has
restarted more than once (the monitor may restart once if it starts before PostgreSQL is ready; the init container is there to
prevent that, so note it if it happens).

## 3. The application answers

```bash
kubectl -n vdcm-monitor port-forward svc/vdcm-monitor 8080:8080 &
curl -fsS http://127.0.0.1:8080/readyz          # {"db":"ok", ...}
curl -fsS http://127.0.0.1:8080/healthz
kubectl -n vdcm-monitor exec deploy/vdcm-monitor -- /usr/local/bin/vdcm-monitor migrate status   # pending=false
```

Pass: ready, healthy, schema current. In a browser: sign in as `admin` with the password from the Secret
(`create-secrets.sh` prints the command), change it, and open Admin > System health. Pass: the page loads. Known: the
disk-space rows for the two volumes read as not monitored (README section 5.1); anything else in red is a finding.

## 4. Storage is what you think it is

```bash
kubectl -n vdcm-monitor exec postgres-0 -- sh -c 'id; grep /var/lib/postgresql/data /proc/mounts; ls -ld /var/lib/postgresql/data/pgdata'
kubectl -n vdcm-monitor get pvc -o custom-columns=NAME:.metadata.name,CLASS:.spec.storageClassName,SIZE:.status.capacity.storage
```

Pass: `uid=70(postgres)`; `pgdata` is `drwx------` owned by `postgres`. **NFS overlay:** the mount line shows `nfs4`, `vers=4.1`
or `4.2`, and `hard`, and does **not** show `soft`; the class of the PostgreSQL claim is `vdcm-nfs`.

**NFS commit latency** (every commit waits for the network). 500 single-row commits, timed:

```bash
kubectl -n vdcm-monitor exec postgres-0 -- psql -U monitor -d monitor -qc 'create table if not exists smoke_latency(x int)'
time (yes 'insert into smoke_latency values (1);' | head -500 | kubectl -n vdcm-monitor exec -i postgres-0 -- psql -U monitor -d monitor -q)
kubectl -n vdcm-monitor exec postgres-0 -- psql -U monitor -d monitor -qc 'drop table smoke_latency'
```

Reading it: divide the elapsed time by 500. A local SSD gives well under 2 ms, a healthy NFS server on a good network a few
milliseconds. **Above about 20 ms per commit** the monitor will still run at lab scale, but write-heavy moments (many alarms
at once) will be slow: move PostgreSQL to block storage. Record the number.

## 5. Isolation

From a throwaway pod (not labelled as the monitor) the databases must refuse connections when the CNI enforces policies:

```bash
kubectl -n vdcm-monitor run probe --rm -it --restart=Never --image=busybox:1.36 -- sh -c \
  'wget -q -O /dev/null -T 5 http://victoriametrics:8428/health && echo REACHABLE || echo BLOCKED'
```

Pass: `BLOCKED` (if your CNI does not enforce NetworkPolicy, `REACHABLE` is expected and means only that the objects are
decoration there). The monitor itself must still reach both: the `/readyz` check of section 3 shows the database, and the
metrics page shows data after the first device is added.

## 6. Data survives (manual, changes state)

1. Add a harmless marker: in the UI create a tag or a user, note its name.
2. `kubectl -n vdcm-monitor delete pod postgres-0`. Wait for `Ready`. The monitor goes not-ready for a moment and recovers
   by itself. Pass: the marker is still there; the monitor pod did not need a restart (a restart is acceptable, record it).
3. `kubectl -n vdcm-monitor delete pod victoriametrics-0`. Pass: charts keep their history after it returns; the gap is the
   time it was down (the monitor buffers writes in memory for up to 10 minutes).
4. `kubectl -n vdcm-monitor delete pod -l app.kubernetes.io/name=vdcm-monitor`. Pass: back to `Ready` in under a minute; sign-in
   works again (sessions are in the database).
5. **Node loss (the test that matters on block storage and on NFS):** cordon and drain the node that runs `postgres-0`
   (`kubectl drain NODE --ignore-daemonsets --delete-emptydir-data`). Pass: the pod comes up on another node and the data is
   intact. On a block StorageClass this takes minutes (the volume must detach first); on NFS it is as fast as a reschedule.
   Record the time. Uncordon afterwards. **On a cluster with one real node, or one shared with other teams, do not drain.** A
   stand-in for the PostgreSQL side is `kubectl -n vdcm-monitor exec postgres-0 -- kill -9 1` (the container dies, the pod
   restarts, crash recovery runs). **Do not use `kubectl delete pod --force --grace-period=0`** as the stand-in: it does not wait
   for the old container to stop, so on NFS (which does not enforce `ReadWriteOnce`) a second PostgreSQL can start on the same
   directory; on the test cluster the new one found its `postmaster.pid` gone, shut itself down and restarted (no data lost,
   but that is the two-servers situation README section 5.2 warns about).

## 7. Backup and restore into a scratch database (never into the live one)

Needs `components/backup`.

```bash
kubectl -n vdcm-monitor create job --from=cronjob/postgres-backup smoke-backup
kubectl -n vdcm-monitor wait --for=condition=complete job/smoke-backup --timeout=5m
kubectl -n vdcm-monitor logs job/smoke-backup | tail -3          # lists a monitor-YYYYMMDD-HHMMSS.dump with a size
kubectl -n vdcm-monitor delete job smoke-backup
```

Restore the newest dump into a throwaway database and look at it, with the Job in `examples/restore-check-job.yaml` (it
carries the backup label the NetworkPolicy needs, waits for PostgreSQL, restores into `smoke_restore`, prints the row count of
`audit_log` and drops the database again, also when the restore fails):

```bash
kubectl apply -f deploy/kubernetes/examples/restore-check-job.yaml
kubectl -n vdcm-monitor wait --for=condition=complete job/restore-check --timeout=3m
kubectl -n vdcm-monitor logs job/restore-check      # restored /backup/monitor-....dump; audit_log rows: N
kubectl -n vdcm-monitor delete job restore-check
```

Pass: `audit_log rows` is greater than zero and no error. (A `kubectl run -i` one-liner is not used: `kubectl` times out while
attaching to a pod that starts slowly, and the pod needs the label and a wait for the database, see README.md 11.)

## 8. Upgrade with a migration (manual)

1. Take a dump (section 7).
2. Change `newTag` in the overlay to a build that carries a new migration (or the same tag rebuilt, to test only the rollout)
   and `kubectl apply -k`.
3. Pass: the old pod terminates before the new one starts (strategy `Recreate`), `migrate status` shows `pending=false`,
   `/readyz` is ok, the marker from section 6 is still there. Record the downtime (usually under a minute).
4. Roll back as README section 8 describes, with the restore from the dump of step 1. Pass: the previous version runs and
   the data is the state of the dump (a user created after the dump is gone).

## 9. Devices (manual, needs a person)

1. From the monitor pod, check that a device answers (README section 6).
2. In the UI add one device. **The REST password is typed by you**, nobody else enters it.
3. Pass: discovery completes, the device shows its services, metrics appear after two scrape intervals, an alarm raised on
   the device appears in the monitor. If the device allow-lists the monitor's address, allow the **node** addresses
   (the pod's traffic leaves from them).

## 10. TLS and the Ingress (only the options you use)

* **Ingress:** `curl -I https://monitor.example.com/readyz` returns 200; sign-in works and sets a `Secure` cookie; the live
  page stays connected for 5 minutes without reconnecting (the idle WebSocket check).
* **tls-auto:** `https://ADDRESS:8080/readyz` answers (the probes use plain HTTP on the same port, which the monitor allows for
  `/healthz`, `/readyz` and `/tls*`); the certificate carries every address you listed in `VDCM_MON_TLS_HOSTS` in **your
  overlay** (`openssl s_client -connect ADDRESS:8080 </dev/null | openssl x509 -noout -text | grep -A1 'Subject Alternative'`;
  `-ext subjectAltName` does not exist in the LibreSSL that macOS ships); delete the monitor pod and check that the CA
  fingerprint on `/tls` is **unchanged** (the CA volume survived), also after changing the list of hosts (a new certificate,
  the same CA). Run on the test cluster 2026-11-15 (NFS volume for the CA): HTTPS and plain probes answer, the CA is the same
  after a pod delete and after a change of hosts.

## 11. Clean up the test cluster

```bash
kubectl delete -k deploy/kubernetes/overlays/prod      # the same overlay you installed with
kubectl -n vdcm-monitor delete pvc --all      # wipes the data: only on a test cluster
kubectl delete namespace vdcm-monitor
```

With the NFS class (`reclaimPolicy: Retain`) the directories stay on the server: remove them there.

## Results

First full run: 2026-11-15, k3s v1.36.5 (Ubuntu 26.04, one real node, shared), NFS 4.1 default StorageClass, image from a
private ECR, overlay `overlays/k3s-ecr` (tls-auto, backup, apparmor-unconfined). Copy the table for your own run.

| Section | Result | Notes (numbers: commit latency, node-loss time, upgrade downtime) |
|---|---|---|
| 1 Before the install | partly run | default StorageClass present, image pullable (`--version` prints 1.0.0), NetworkPolicy enforced (kube-router: programs a new pod's rules after a few seconds, README 11); NFS client and export options not checked on the node |
| 2 Install reaches ready | pass | needed `components/apparmor-unconfined` (README 11.1); first start without it: two restarts, about 12 min |
| 3 Application answers | pass | `/readyz`, `/healthz`, `migrate status` (version 34, pending=false), sign-in as admin; Admin > System health page not opened |
| 4 Storage (and NFS latency) | pass | uid 70, pgdata private, NFS 4.1 hard; **46 ms per commit** (500 commits in 23 s): above the 20 ms line, fine at test scale, move PostgreSQL to block storage for a write-heavy fleet |
| 5 Isolation | pass | a pod without the label cannot reach VictoriaMetrics (after the plugin has programmed the pod) |
| 6 Data survives | pass | postgres pod: stop 3 s, ready 6 s; victoriametrics 7 s; monitor 6 s; sign-in works after each; marker user kept. Node loss: **not run** (see 6.5); `kill`-style stand-in 9 s |
| 7 Backup and restore | pass | backup job writes a dump; restore into `smoke_restore` gives the audit rows and is dropped again (Job in `examples/`) |
| 8 Upgrade and roll back | pass | rollout of the same code under a new tag: 14 s from `kubectl apply` to ready (strategy `Recreate`), schema unchanged, marker kept. Roll back with `pg_restore`: 82 s from scale-down to ready; a user created after the dump is gone, the one before it is there. A build with a real new migration was not available |
| 9 Devices | partly run | the monitor pod reaches the metrics port (9123) and the REST port (8443) of lab devices; adding a device needs the REST password, typed by a person: **not run** |
| 10 TLS and Ingress | tls-auto pass, Ingress not run | HTTPS and the plain probe path answer, certificate names the node IP, CA fingerprint unchanged after a pod delete and after a change of hosts |
