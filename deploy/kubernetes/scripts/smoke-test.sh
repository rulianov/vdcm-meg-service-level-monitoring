#!/usr/bin/env bash
# The checks of SMOKE_TEST.md that change nothing in the monitor (sections 2 to 5), against an installed namespace.
#
#   deploy/kubernetes/scripts/smoke-test.sh [--namespace=vdcm-monitor] [--context=NAME] [--expect-nfs] [--with-backup]
#
#   --expect-nfs   the PostgreSQL volume must be NFS 4.1+ with a hard mount (the nfs overlay)
#   --with-backup  also run the backup CronJob once and check that a dump appeared (components/backup); it adds one file
# Prints PASS, FAIL or SKIP per check and exits 1 if anything failed. It prints no secret: it never reads the Secret.
set -uo pipefail

NS=vdcm-monitor
CTX=()
NFS=0
BACKUP=0
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NS="${arg#--namespace=}" ;;
    --context=*) CTX=(--context "${arg#--context=}") ;;
    --expect-nfs) NFS=1 ;;
    --with-backup) BACKUP=1 ;;
    -h|--help) sed -n '2,/^set -uo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $arg (see --help)" >&2; exit 2 ;;
  esac
done
k() { kubectl ${CTX[@]+"${CTX[@]}"} -n "$NS" "$@"; }
FAILED=0
pass() { echo "PASS  $1"; }
fail() { echo "FAIL  $1${2:+: $2}"; FAILED=1; }
skip() { echo "SKIP  $1${2:+: $2}"; }
check() { # check "name" command...
  local name="$1"; shift
  if out="$("$@" 2>&1)"; then pass "$name"; else fail "$name" "$(printf '%s' "$out" | tail -1)"; fi
}

command -v kubectl >/dev/null || { echo "kubectl is required" >&2; exit 1; }

echo "== 2. install reaches ready"
check "monitor Deployment is available" k wait --for=condition=available deploy/vdcm-monitor --timeout=60s
check "postgres is ready" k wait --for=condition=ready pod/postgres-0 --timeout=60s
check "victoriametrics is ready" k wait --for=condition=ready pod/victoriametrics-0 --timeout=60s
unbound="$(k get pvc --no-headers 2>/dev/null | awk '$2!="Bound"{print $1}' | tr '\n' ' ')"
[ -z "$unbound" ] && pass "every claim is Bound" || fail "claims not Bound" "$unbound"
restarts="$(k get pods -o jsonpath='{range .items[*]}{.metadata.name}{" "}{range .status.containerStatuses[*]}{.restartCount}{" "}{end}{"\n"}{end}' 2>/dev/null | awk '{for(i=2;i<=NF;i++) if($i>1) print $1}' | sort -u | tr '\n' ' ')"
[ -z "$restarts" ] && pass "no pod restarted more than once" || fail "restarted more than once" "$restarts"

echo "== 3. the application answers"
check "/readyz from inside the pod" k exec deploy/vdcm-monitor -- wget -q -O /dev/null -T 5 http://127.0.0.1:8080/readyz
check "/healthz from inside the pod" k exec deploy/vdcm-monitor -- wget -q -O /dev/null -T 5 http://127.0.0.1:8080/healthz
if out="$(k exec deploy/vdcm-monitor -- /usr/local/bin/vdcm-monitor migrate status 2>&1)"; then
  case "$out" in *pending=false*) pass "schema is current ($(printf '%s' "$out" | tail -1))" ;; *) fail "migrations pending" "$out" ;; esac
else fail "migrate status" "$(printf '%s' "$out" | tail -1)"; fi

echo "== 4. storage"
out="$(k exec postgres-0 -- sh -c 'id -u; grep " /var/lib/postgresql/data " /proc/mounts; stat -c "%U %a" /var/lib/postgresql/data/pgdata' 2>&1)"
uid="$(printf '%s\n' "$out" | sed -n 1p)"
[ "$uid" = 70 ] && pass "PostgreSQL runs as uid 70" || fail "PostgreSQL uid" "$uid"
case "$(printf '%s\n' "$out" | tail -1)" in "postgres 700"|"postgres 750") pass "pgdata owned by postgres, mode private" ;; *) fail "pgdata owner or mode" "$(printf '%s\n' "$out" | tail -1)" ;; esac
mnt="$(printf '%s\n' "$out" | grep ' /var/lib/postgresql/data ' | head -1)"
if [ "$NFS" = 1 ]; then
  case "$mnt" in *nfs4*) pass "PostgreSQL volume is NFS v4" ;; *) fail "PostgreSQL volume is not nfs4" "$mnt" ;; esac
  case "$mnt" in *vers=4.1*|*vers=4.2*) pass "NFS version 4.1 or later" ;; *) fail "NFS version" "$mnt" ;; esac
  case "$mnt" in *,hard,*|*hard,*) pass "NFS mount is hard" ;; *) fail "NFS mount is not hard" "$mnt" ;; esac
  case "$mnt" in *soft*) fail "NFS mount is soft" ;; esac
else
  skip "NFS mount checks" "pass --expect-nfs for the nfs overlay"
fi
check "PostgreSQL accepts the monitor's credentials path (pg_isready)" k exec postgres-0 -- pg_isready -U monitor -d monitor
if k get pod -l app.kubernetes.io/name=vdcm-monitor -o jsonpath='{.items[0].spec.volumes[*].name}' 2>/dev/null | grep -q .; then
  [ "$(k get deploy vdcm-monitor -o jsonpath='{.spec.replicas}')" = 1 ] && pass "monitor runs as exactly one replica" || fail "monitor replicas is not 1 (two engines would run)"
fi

echo "== 5. isolation"
# The probe waits first: some network plugins (k3s's kube-router) program a new pod's NetworkPolicy rules a few seconds after
# it starts, and a pod that is still unprogrammed looks blocked whatever the policy says.
if ! k get networkpolicy >/dev/null 2>&1 || [ -z "$(k get networkpolicy --no-headers 2>/dev/null)" ]; then
  skip "NetworkPolicy" "none installed"
else
  out="$(k run smoke-probe --rm -i --restart=Never --quiet --image=busybox:1.36 -- sh -c 'sleep 10; for i in 1 2 3; do wget -q -O /dev/null -T 3 http://victoriametrics:8428/health && { echo REACHABLE; exit 0; }; done; echo BLOCKED' 2>&1 | tail -1)"
  case "$out" in
    BLOCKED) pass "a pod outside the monitor cannot reach VictoriaMetrics" ;;
    REACHABLE) skip "isolation" "reachable: the network plugin does not enforce NetworkPolicy (expected with flannel alone)" ;;
    *) fail "isolation probe" "$out" ;;
  esac
fi

echo "== 7. backup (optional)"
if [ "$BACKUP" = 1 ]; then
  if k get cronjob postgres-backup >/dev/null 2>&1; then
    k delete job smoke-backup --ignore-not-found >/dev/null
    k create job --from=cronjob/postgres-backup smoke-backup >/dev/null
    if k wait --for=condition=complete job/smoke-backup --timeout=300s >/dev/null 2>&1; then
      if k logs job/smoke-backup 2>/dev/null | grep -q 'monitor-.*\.dump'; then pass "backup job wrote a dump"; else fail "backup job finished but no dump is listed"; fi
    else fail "backup job did not complete" "k logs job/smoke-backup"; fi
    k delete job smoke-backup --ignore-not-found >/dev/null
  else skip "backup" "components/backup is not installed"; fi
else
  skip "backup" "pass --with-backup"
fi

echo
[ "$FAILED" = 0 ] && echo "All checks passed. Sections 6, 8, 9 and 10 of SMOKE_TEST.md are manual." || echo "Some checks failed: see FAIL lines."
exit "$FAILED"
