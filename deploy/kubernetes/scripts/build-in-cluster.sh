#!/usr/bin/env bash
# Builds the monitor image from deploy/docker/Dockerfile INSIDE the cluster with Kaniko and pushes it to a registry, for a
# machine that has kubectl but no Docker. The build runs in a temporary Job; the source is streamed into it from this machine.
#
#   deploy/kubernetes/scripts/build-in-cluster.sh --image=REGISTRY/NAME --tag=TAG [options]
#
#   --image=REGISTRY/NAME   where to push, for example 123456789012.dkr.ecr.us-east-1.amazonaws.com/vdcm-monitor
#   --tag=TAG               image tag (default: 1.0.0); also becomes the version printed by the monitor
#   --namespace=NS          namespace of the build Job (default: vdcm-build; created if missing, left in place)
#   --context=NAME          kubectl context (default: the current one)
#   --docker-config=FILE    registry credentials as a Docker config.json. Without it, an Amazon ECR image name logs in with
#                           `aws ecr get-login-password` (a token that lasts 12 hours); any other registry is tried without
#                           credentials.
#   --registry-secret=NAME  push to Docker Hub with the username and password (or access token) held in this Secret of the
#                           build namespace (keys `username` and `password`). The Job reads them inside the cluster and writes
#                           the login itself: they never reach this machine. The Secret is yours and is not deleted.
#   --also-tag=TAG          push the same image under one more tag, for example latest (repeatable)
#   --kaniko-image=IMAGE    the builder (default: the osscontainertools fork, pinned by digest)
#   --timeout=DURATION      how long to wait for the build (default: 20m)
#
# What it needs: kubectl, tar, and a namespace where Pods may run with AppArmor "Unconfined" (Kaniko needs it on some nodes;
# the pod security level of the build namespace must allow it, so do not use the monitor's own namespace). The cluster's
# nodes must be able to pull the Kaniko image and the base images (node, golang, alpine), and the registry must accept the push.
# The registry password or token lives in a Secret of the build namespace only while the build runs; the Secret and the Job
# are deleted at the end (also when the build fails). Nothing is printed except the build log.
set -euo pipefail

IMAGE="" TAG=1.0.0 NS=vdcm-build CTX=() DOCKER_CONFIG_FILE="" TIMEOUT=20m REGISTRY_SECRET="" ALSO_TAGS=()
KANIKO=ghcr.io/osscontainertools/kaniko@sha256:0c0b6c02991bba44090fad918ae177d193e1bd3fd0ccc643e7cc1f9f1a5a373d
for arg in "$@"; do
  case "$arg" in
    --image=*) IMAGE="${arg#--image=}" ;;
    --tag=*) TAG="${arg#--tag=}" ;;
    --namespace=*) NS="${arg#--namespace=}" ;;
    --context=*) CTX=(--context "${arg#--context=}") ;;
    --docker-config=*) DOCKER_CONFIG_FILE="${arg#--docker-config=}" ;;
    --registry-secret=*) REGISTRY_SECRET="${arg#--registry-secret=}" ;;
    --also-tag=*) ALSO_TAGS+=("${arg#--also-tag=}") ;;
    --kaniko-image=*) KANIKO="${arg#--kaniko-image=}" ;;
    --timeout=*) TIMEOUT="${arg#--timeout=}" ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $arg (see --help)" >&2; exit 2 ;;
  esac
done
[ -n "$IMAGE" ] || { echo "--image=REGISTRY/NAME is required (see --help)" >&2; exit 2; }
k() { kubectl ${CTX[@]+"${CTX[@]}"} "$@"; }

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
[ -f "$ROOT/deploy/docker/Dockerfile" ] || { echo "cannot find deploy/docker/Dockerfile under $ROOT" >&2; exit 1; }
JOB="build-vdcm-monitor"
REGISTRY_HOST="${IMAGE%%/*}"

k get namespace "$NS" >/dev/null 2>&1 || k create namespace "$NS" >/dev/null
cleanup() {
  k -n "$NS" delete job "$JOB" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  k -n "$NS" delete secret registry-push --ignore-not-found >/dev/null 2>&1 || true
}
trap cleanup EXIT
cleanup

# 1. Credentials: a Docker config.json in a Secret, kept only for the build.
k -n "$NS" create secret generic registry-push --from-literal=placeholder=none >/dev/null
if [ -n "$DOCKER_CONFIG_FILE" ]; then
  k -n "$NS" create secret generic registry-push --from-file=config.json="$DOCKER_CONFIG_FILE" --dry-run=client -o yaml | k -n "$NS" replace -f - >/dev/null
elif [[ "$REGISTRY_HOST" =~ ^[0-9]+\.dkr\.ecr\.([a-z0-9-]+)\.amazonaws\.com$ ]]; then
  command -v aws >/dev/null || { echo "aws CLI is required to log in to ECR (or pass --docker-config)" >&2; exit 1; }
  REGION="${BASH_REMATCH[1]}"
  AUTH="$(printf 'AWS:%s' "$(aws ecr get-login-password --region "$REGION")" | base64 | tr -d '\n')"
  printf '{"auths":{"%s":{"auth":"%s"}}}' "$REGISTRY_HOST" "$AUTH" \
    | k -n "$NS" create secret generic registry-push --from-file=config.json=/dev/stdin --dry-run=client -o yaml | k -n "$NS" replace -f - >/dev/null
  unset AUTH
else
  printf '{"auths":{}}' | k -n "$NS" create secret generic registry-push --from-file=config.json=/dev/stdin --dry-run=client -o yaml | k -n "$NS" replace -f - >/dev/null
fi

# 1b. Docker Hub from a Secret of the build namespace: an init container of the Job turns its username and password into
# the Docker login (an in-memory volume shared with Kaniko). The values are never read on this machine.
LOGIN_INIT=""
CONFIG_VOLUME="        - {name: docker-config, secret: {secretName: registry-push}}"
if [ -n "$REGISTRY_SECRET" ]; then
  k -n "$NS" get secret "$REGISTRY_SECRET" >/dev/null 2>&1 || { echo "no Secret $REGISTRY_SECRET in namespace $NS" >&2; exit 1; }
  LOGIN_INIT="$(sed "s/__SECRET__/$REGISTRY_SECRET/" <<'BLOCK'
        - name: registry-login
          image: busybox:1.37.0
          env:
            - {name: REG_USER, valueFrom: {secretKeyRef: {name: __SECRET__, key: username}}}
            - {name: REG_PASS, valueFrom: {secretKeyRef: {name: __SECRET__, key: password}}}
          command: [/bin/sh, -c]
          args:
            - |
              AUTH="$(printf '%s:%s' "$REG_USER" "$REG_PASS" | base64 | tr -d '\n')"
              printf '{"auths":{"https://index.docker.io/v1/":{"auth":"%s"}}}' "$AUTH" > /docker-config/config.json
          volumeMounts: [{name: docker-config, mountPath: /docker-config}]
BLOCK
)"
  CONFIG_VOLUME="        - {name: docker-config, emptyDir: {medium: Memory}}"
fi
DESTINATIONS="            - --destination=$IMAGE:$TAG"
for t in ${ALSO_TAGS[@]+"${ALSO_TAGS[@]}"}; do DESTINATIONS="$DESTINATIONS
            - --destination=$IMAGE:$t"; done

# 2. The Job: an init container waits for the source, Kaniko builds and pushes.
k -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: batch/v1
kind: Job
metadata: {name: $JOB}
spec:
  backoffLimit: 0
  ttlSecondsAfterFinished: 3600
  template:
    metadata: {labels: {app: $JOB}}
    spec:
      restartPolicy: Never
      initContainers:
        - name: context-receiver
          image: busybox:1.37.0
          command: [/bin/sh, -c, "mkdir -p /workspace; until [ -f /workspace/.context-done ]; do sleep 1; done"]
          volumeMounts: [{name: workspace, mountPath: /workspace}]
$LOGIN_INIT
      containers:
        - name: kaniko
          image: $KANIKO
          imagePullPolicy: IfNotPresent
          args:
            - --context=dir:///workspace
            - --dockerfile=/workspace/deploy/docker/Dockerfile
$DESTINATIONS
            - --build-arg=VERSION=$TAG
            - --cache=false
            - --snapshot-mode=redo
            - --use-new-run
            - --log-format=text
          resources:
            requests: {cpu: "2", memory: 4Gi, ephemeral-storage: 4Gi}
            limits: {memory: 10Gi, ephemeral-storage: 20Gi}
          securityContext: {appArmorProfile: {type: Unconfined}}
          volumeMounts:
            - {name: workspace, mountPath: /workspace}
            - {name: docker-config, mountPath: /kaniko/.docker}
      volumes:
        - {name: workspace, emptyDir: {}}
$CONFIG_VOLUME
EOF

echo "waiting for the build pod ..."
POD=""
for _ in $(seq 1 120); do
  POD="$(k -n "$NS" get pod -l app=$JOB -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [ -n "$POD" ] && [ -n "$(k -n "$NS" get pod "$POD" -o jsonpath='{.status.initContainerStatuses[0].state.running.startedAt}' 2>/dev/null)" ] && break
  sleep 3
done
[ -n "$POD" ] || { echo "the build pod did not start (kubectl -n $NS describe job $JOB)" >&2; exit 1; }

# 3. The source: the repository without what .dockerignore lists (and without the stray files a checkout can carry).
EXCLUDES=()
while IFS= read -r line; do
  case "$line" in ''|'#'*) continue ;; esac
  EXCLUDES+=("--exclude=$line")
done < "$ROOT/.dockerignore"
echo "sending the source ..."
COPYFILE_DISABLE=1 tar -C "$ROOT" ${EXCLUDES[@]+"${EXCLUDES[@]}"} --exclude=backups --exclude=secrets --exclude=tls -czf - . \
  | k -n "$NS" exec -i "$POD" -c context-receiver -- tar xzf - -C /workspace
k -n "$NS" exec "$POD" -c context-receiver -- touch /workspace/.context-done

# 4. Wait for the result.
echo "building $IMAGE:$TAG (a first build takes about 4 minutes) ..."
k -n "$NS" wait --for=condition=ready pod/"$POD" --timeout=120s >/dev/null 2>&1 || true
k -n "$NS" logs -f "$POD" -c kaniko 2>&1 | grep -E 'level=(error|warning)|Pushed|error' || true
# `kubectl wait --for=condition=complete` alone would sit out the whole timeout after a failed build: poll for either end.
case "$TIMEOUT" in
  *h) SECS=$(( ${TIMEOUT%h} * 3600 )) ;;
  *m) SECS=$(( ${TIMEOUT%m} * 60 )) ;;
  *s) SECS=${TIMEOUT%s} ;;
  *) SECS=1200 ;;
esac
DEADLINE=$(( $(date +%s) + SECS ))
while :; do
  k -n "$NS" get job "$JOB" >/dev/null 2>&1 || { echo "the build Job disappeared (another run of this script in the same namespace deletes it): run one build at a time" >&2; exit 1; }
  OK="$(k -n "$NS" get job "$JOB" -o jsonpath='{.status.succeeded}' 2>/dev/null || true)"
  BAD="$(k -n "$NS" get job "$JOB" -o jsonpath='{.status.failed}' 2>/dev/null || true)"
  if [ "${OK:-0}" -ge 1 ] 2>/dev/null; then echo "pushed $IMAGE:$TAG"; exit 0; fi
  if [ "${BAD:-0}" -ge 1 ] 2>/dev/null; then
    echo "the build failed; last lines of the log:" >&2
    k -n "$NS" logs "$POD" -c kaniko --tail=30 >&2 || true
    exit 1
  fi
  if [ "$(date +%s)" -ge "$DEADLINE" ]; then echo "the build did not finish within $TIMEOUT" >&2; exit 1; fi
  sleep 5
done
