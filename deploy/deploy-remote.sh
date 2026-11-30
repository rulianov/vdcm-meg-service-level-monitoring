#!/usr/bin/env bash
# Build the monitor for linux/amd64 and (re)deploy the lab stack to a remote
# Docker host over SSH.
#
#   deploy/deploy-remote.sh [options] user@host [remote_dir]
#   deploy/deploy-remote.sh --rollback TAG [--restore | --keep-database] user@host [remote_dir]
#
# The host is REQUIRED: pass user@host, or set VDCM_MON_DEPLOY_HOST=user@host in the environment (there is no default host).
# The remote directory defaults to /opt/vdcm-monitor.
# First run creates .env (random database password) and secrets/master.key
# (32 random bytes) on the remote host. Later runs keep them.
#
# Backup before every upgrade (the monitor applies database migrations itself at start, forward only):
#   Before the Compose files are copied or anything is started, the script dumps the database on the host (pg_dump -Fc, checked with
#   pg_restore --list) to backups/predeploy-TAG.dump and archives .env, secrets/ and tls/ to backups/predeploy-TAG.config.tgz
#   (secrets inside, never printed). If the dump fails, or the free disk of the host is smaller than the database plus a
#   margin, the deploy stops with nothing changed. A host without a database yet (first deploy) has nothing to dump.
#   --no-backup          skip it (loud warning; only when you know why)
#   --keep=N             keep the newest N pre-deploy dumps (default 7, or VDCM_MON_BACKUP_KEEP)
#   --min-free-mb=N      margin of free disk on top of the database size (default 2048, or VDCM_MON_BACKUP_MIN_FREE_MB)
#   --keep-images=N      keep the newest N images of earlier deploys for a rollback (default 5, or VDCM_MON_KEEP_IMAGES)
#   Restore: ssh HOST 'cd /opt/vdcm-monitor && ./restore.sh restore backups/predeploy-TAG.dump' (the script prints it).
#
# Roll back:
#   --rollback TAG       go back to the image vdcm-monitor:TAG that is still on the host. Refuses a tag with no image (it
#                        never builds one: the binary on the host is the new version). Database migrations only go
#                        forward: going back to an older build on a migrated database is only safe when the failed
#                        upgrade changed no schema; otherwise restore the dump taken before that deploy. Without one of
#                        the next two options it only prints this, the dump to use, and changes nothing (exit 2).
#   --restore            first restore the dump taken before the deploy that replaced TAG (a safety dump of the current
#                        database is taken first), then start TAG
#   --keep-database      start TAG on the database as it is now
#
# TLS (optional; without these options the deployment is exactly what it always was, and an existing choice in the
# remote .env is left alone):
#   --tls            same as --tls=auto, or set VDCM_MON_TLS=auto in the environment
#   --tls=auto       the monitor serves HTTPS with its own CA and a certificate for the host's addresses
#   --tls=file       the monitor serves HTTPS with a certificate you put on the host (see docs/OPERATIONS.md, section 12.1)
#   --tls=off        go back to plain HTTP
#   --public-url=... the address users type, for links in notifications (VDCM_MON_PUBLIC_BASE_URL), e.g. https://192.0.2.105:8080
#   --tls-hosts=...  every IP address and name browsers open the UI by (VDCM_MON_TLS_HOSTS). Default: the host part of
#                    user@host. The container cannot see the host's own IP, so say it here if users reach the host
#                    by another address than the one you deploy to (for example a name here, an IP for users).
# Example: VDCM_MON_TLS=auto deploy/deploy-remote.sh root@HOST      or      deploy/deploy-remote.sh --tls root@HOST
set -euo pipefail
export COPYFILE_DISABLE=1   # macOS tar: no AppleDouble (._*) files on the host

BACKUP=1
BACKUP_KEEP="${VDCM_MON_BACKUP_KEEP:-7}"
MIN_FREE_MB="${VDCM_MON_BACKUP_MIN_FREE_MB:-2048}"
KEEP_IMAGES="${VDCM_MON_KEEP_IMAGES:-5}"
ROLLBACK=""
ROLLBACK_MODE=print
TLS_MODE="${VDCM_MON_TLS:-}"
TLS_HOSTS="${VDCM_MON_TLS_HOSTS:-}"
PUBLIC_URL="${VDCM_MON_PUBLIC_BASE_URL:-}"   # the address users type, for links in notifications (https://host:8080 with TLS)
POSITIONAL=()
while [ $# -gt 0 ]; do
  arg="$1"; shift
  case "$arg" in
    --no-backup) BACKUP=0 ;;
    --keep=*) BACKUP_KEEP="${arg#--keep=}" ;;
    --min-free-mb=*) MIN_FREE_MB="${arg#--min-free-mb=}" ;;
    --keep-images=*) KEEP_IMAGES="${arg#--keep-images=}" ;;
    --rollback=*) ROLLBACK="${arg#--rollback=}" ;;
    --rollback) [ $# -gt 0 ] || { echo "--rollback needs a tag (see --help)" >&2; exit 2; }; ROLLBACK="$1"; shift ;;
    --restore|--keep-database)
      [ "$ROLLBACK_MODE" = print ] || { echo "--restore and --keep-database exclude each other" >&2; exit 2; }
      if [ "$arg" = --restore ]; then ROLLBACK_MODE=restore_first; else ROLLBACK_MODE=keep; fi ;;
    --tls) TLS_MODE=auto ;;
    --tls=*) TLS_MODE="${arg#--tls=}" ;;
    --tls-hosts=*) TLS_HOSTS="${arg#--tls-hosts=}" ;;
    --public-url=*) PUBLIC_URL="${arg#--public-url=}" ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) echo "unknown option $arg (see --help)" >&2; exit 2 ;;
    *) POSITIONAL+=("$arg") ;;
  esac
done
P0="${POSITIONAL[0]:-}"; P1="${POSITIONAL[1]:-}"
if [ -n "${VDCM_MON_DEPLOY_HOST:-}" ] && [ "${P0#/}" != "$P0" ]; then   # host from the environment, a lone argument is the directory
  REMOTE="$VDCM_MON_DEPLOY_HOST"; DIR="$P0"
else
  REMOTE="${P0:-${VDCM_MON_DEPLOY_HOST:-}}"; DIR="${P1:-/opt/vdcm-monitor}"
fi
if [ -z "$REMOTE" ]; then
  echo "usage: deploy/deploy-remote.sh [options] user@host [remote_dir]   (or set VDCM_MON_DEPLOY_HOST=user@host; see --help)" >&2
  echo "the target host is required: this script has no default host" >&2
  exit 2
fi
for n in "BACKUP_KEEP:$BACKUP_KEEP" "MIN_FREE_MB:$MIN_FREE_MB" "KEEP_IMAGES:$KEEP_IMAGES"; do
  case "${n#*:}" in ''|*[!0-9]*|0) echo "--keep, --min-free-mb and --keep-images need a whole number (at least 1 for --keep and --keep-images), not '${n#*:}' (${n%%:*})" >&2; exit 2 ;; esac
done
# The tag goes into a sed expression and a shell word on the remote host.
case "$ROLLBACK" in *[!A-Za-z0-9._-]*) echo "--rollback: a tag has only letters, digits, . _ -" >&2; exit 2 ;; esac
if [ "$ROLLBACK_MODE" != print ] && [ -z "$ROLLBACK" ]; then echo "--restore and --keep-database belong to --rollback TAG" >&2; exit 2; fi
HOST="${REMOTE##*@}"   # what users of this deployment reach the host by, unless --tls-hosts says otherwise
case "$TLS_MODE" in ""|off|auto|file) ;; *) echo "VDCM_MON_TLS / --tls must be off, auto or file, not '$TLS_MODE'" >&2; exit 2 ;; esac
if [ "$TLS_MODE" = auto ] && [ -z "$TLS_HOSTS" ]; then TLS_HOSTS="$HOST"; fi
# The value goes into a sed expression and a shell word on the remote host: host names and addresses only.
case "$TLS_HOSTS" in *[!A-Za-z0-9.:,_*-]*) echo "--tls-hosts: only letters, digits, . : , _ * - are allowed" >&2; exit 2 ;; esac
case "$PUBLIC_URL" in ""|http://*|https://*) ;; *) echo "--public-url must start with http:// or https://" >&2; exit 2 ;; esac
case "$PUBLIC_URL" in *[!A-Za-z0-9.:/_-]*) echo "--public-url: only letters, digits, . : / _ - are allowed" >&2; exit 2 ;; esac
if [ "$TLS_MODE" = auto ]; then
  case "$HOST" in
    *[!0-9.]*) echo "note: $HOST is a name, not an IP address. The certificate covers: $TLS_HOSTS. Browsers that open the UI by IP need that IP in --tls-hosts (the host's own IPs are invisible inside the container)." >&2 ;;
  esac
fi
cd "$(dirname "$0")/.."

# Shell functions shared by the scripts that run on the host (sent first on stdin, before the script body).
read -r -d '' REMOTE_FUNCS <<'FUNCS_EOF' || true
# Set KEY=VALUE in .env, adding the line when it is missing (an .env from before TLS existed has none).
set_env() { if grep -q "^$1=" .env; then sed -i "s|^$1=.*|$1=$2|" .env; else echo "$1=$2" >> .env; fi; }
# Plain HTTP on the loopback works in every TLS mode: with TLS on, the HTTPS port answers /readyz over plain HTTP too.
wait_ready() {
  echo "==> waiting for readiness"
  READY=""
  for i in $(seq 1 60); do
    if curl -fsS http://127.0.0.1:8080/readyz >/dev/null 2>&1; then READY=1; echo "ready after ${i}x2s"; break; fi
    sleep 2
  done
  curl -sS http://127.0.0.1:8080/readyz || true; echo
  if [ -z "$READY" ]; then
    # Without this the script said "done" with a monitor that never became ready (curl -sS exits 0 on a 503).
    echo "ERROR: /readyz did not answer ok within two minutes: docker compose logs --tail 100 monitor" >&2
    docker compose ps >&2 || true
    return 1
  fi
}
FUNCS_EOF

# Run the script on stdin on the host, with the arguments as $1, $2, ... ssh joins its arguments into one command line,
# which drops empty ones: pass an empty value as "-". The body is wrapped in a function that is called with stdin on
# /dev/null: `bash -s` reads the script from stdin, and a command that also reads stdin (docker compose exec -T does) would
# swallow the rest of the script.
remote_bash() {
  { printf '%s\n' "$REMOTE_FUNCS"; echo 'remote_main() {'; cat; echo '}'; echo 'remote_main "$@" </dev/null'; } \
    | ssh -o BatchMode=yes "$REMOTE" bash -s -- "$@"
}

if [ -n "$ROLLBACK" ]; then
  echo "==> rollback to vdcm-monitor:$ROLLBACK on $REMOTE:$DIR (mode: $ROLLBACK_MODE)"
  # restore.sh travels with the rollback, so that --restore works on a host the last deploy of which predates it.
  ssh -o BatchMode=yes "$REMOTE" "[ -d '$DIR' ]" || { echo "ERROR: $DIR does not exist on $REMOTE: nothing is deployed there" >&2; exit 1; }
  tar -C deploy -cf - restore.sh | ssh -o BatchMode=yes "$REMOTE" "tar -C '$DIR' -xf -"
  remote_bash "$DIR" "$ROLLBACK" "$ROLLBACK_MODE" <<'ROLLBACK_SCRIPT'
set -euo pipefail
cd "$1"; TAG="$2"; MODE="$3"
[ -f compose.yaml ] && [ -f .env ] || { echo "ERROR: $PWD has no compose.yaml and .env: nothing is deployed here" >&2; exit 1; }
CURRENT="$(grep '^VDCM_MON_TAG=' .env | tail -1 | cut -d= -f2 || true)"
if ! docker image inspect "vdcm-monitor:$TAG" >/dev/null 2>&1; then
  echo "ERROR: there is no image vdcm-monitor:$TAG on this host, so it cannot be rolled back to. Nothing was changed." >&2
  echo "       (An image is never rebuilt for an old tag: the binary on the host is the newest version.)" >&2
  echo "       Images on this host:" >&2
  docker images vdcm-monitor --format '         {{.Tag}}  {{.CreatedSince}}' >&2 || true
  exit 1
fi
if [ "$CURRENT" = "$TAG" ]; then echo "ERROR: vdcm-monitor:$TAG is the tag in .env already. Nothing was changed." >&2; exit 1; fi
# The dump taken before the most recent deploy that replaced TAG (backups/pre-deploy.log: time, file, new=, prev=).
DUMP=""
if [ -f backups/pre-deploy.log ]; then DUMP="$(awk -v t="prev=$TAG" '$4 == t {f = $2} END {print f}' backups/pre-deploy.log)"; fi
if [ -n "$DUMP" ] && [ ! -f "backups/$DUMP" ]; then DUMP=""; fi
cat <<MSG
WARNING: database migrations only go forward. The monitor that runs now ($CURRENT) may have changed the schema; the build
$TAG does not know those changes and may fail or misbehave on this database. Going back safely means restoring the database
from before that deploy, which loses everything recorded since.
MSG
if [ -n "$DUMP" ]; then
  echo "The dump taken before the deploy that replaced $TAG: $PWD/backups/$DUMP"
  echo "Restore it by hand: cd $PWD && ./restore.sh restore backups/$DUMP"
else
  echo "No dump is recorded for the deploy that replaced $TAG (or it was pruned, or the deploy ran with --no-backup)."
  echo "Dumps on this host: cd $PWD && ./restore.sh list"
fi
case "$MODE" in
  print)
    echo "Nothing was changed. Run again with --restore (restore that dump, then start $TAG) or --keep-database (start $TAG on the current database)." >&2
    exit 2 ;;
  restore_first)
    [ -n "$DUMP" ] || { echo "ERROR: --restore needs the recorded dump and there is none. Pick one from ./restore.sh list, restore it with restore.sh, then run this with --keep-database. Nothing was changed." >&2; exit 1; }
    ./restore.sh restore "backups/$DUMP" --yes ;;
  keep) ;;
esac
set_env VDCM_MON_TAG "$TAG"
# --no-build: compose.yaml has no build section; this only recreates the monitor from the image that exists.
docker compose up -d --no-build monitor backup
wait_ready || exit 1
docker compose ps
echo "Running: vdcm-monitor:$TAG (was $CURRENT). Check: docker compose exec monitor /usr/local/bin/vdcm-monitor --version"
ROLLBACK_SCRIPT
  exit $?
fi

TAG="$(date -u +%Y%m%d-%H%M%S)"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT

echo "==> building the web UI and embedding it"
make web >/dev/null

echo "==> building linux/amd64 binary ($TAG)"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$TAG" -o "$STAGE/vdcm-monitor" ./cmd/vdcm-monitor
cp deploy/compose/compose.yaml deploy/compose/Dockerfile.prebuilt deploy/compose/.env.example deploy/compose/.dockerignore "$STAGE/"
mkdir "$STAGE/backup-job" && cp deploy/compose/backup-job/backup.sh "$STAGE/backup-job/"
cp deploy/restore.sh "$STAGE/"

# restore.sh is the one tool that takes the dump, so it goes first; it changes nothing that is running.
ssh -o BatchMode=yes "$REMOTE" "mkdir -p '$DIR'"
tar -C deploy -cf - restore.sh | ssh -o BatchMode=yes "$REMOTE" "tar -C '$DIR' -xf -"

if [ "$BACKUP" = 1 ]; then
  echo "==> backing up the database before anything changes (keep $BACKUP_KEEP, margin ${MIN_FREE_MB} MiB)"
  if ! remote_bash "$DIR" "$TAG" "$BACKUP_KEEP" "$MIN_FREE_MB" <<'BACKUP_SCRIPT'
set -euo pipefail
cd "$1"; TAG="$2"; KEEP="$3"; MINFREE="$4"
if [ ! -f compose.yaml ] || [ ! -f .env ]; then echo "first deploy to this directory: no database yet, nothing to back up"; exit 0; fi
if [ -z "$(docker compose ps --status running -q postgres 2>/dev/null)" ]; then
  if docker volume inspect vdcm-monitor_pgdata >/dev/null 2>&1; then
    echo "ERROR: the postgres service is not running but its data volume exists, so there is data that this deploy would not back up." >&2
    echo "       Start it (cd $PWD && docker compose up -d postgres) and deploy again, or pass --no-backup if the data does not matter." >&2
    exit 1
  fi
  echo "no database volume yet: nothing to back up"; exit 0
fi
PREV="$(grep '^VDCM_MON_TAG=' .env | tail -1 | cut -d= -f2 || true)"
./restore.sh dump --label predeploy --id "$TAG" --prev "${PREV:-unknown}" --keep "$KEEP" --min-free-mb "$MINFREE" --config
BACKUP_SCRIPT
  then
    echo "ERROR: the backup before the deploy failed (the message is above). Nothing was started, copied or migrated; the running version is untouched." >&2
    echo "       Fix the cause (disk space, postgres health) and run the deploy again. Only if you accept losing the data on a bad upgrade: --no-backup." >&2
    exit 1
  fi
else
  echo "WARNING: --no-backup: no dump is taken before this upgrade. Migrations only go forward; if this one goes wrong there is nothing to restore from (unless the backup service made a daily dump)." >&2
fi

echo "==> copying to $REMOTE:$DIR"
ssh -o BatchMode=yes "$REMOTE" "mkdir -p '$DIR/secrets' '$DIR/tls' && chmod 700 '$DIR/secrets'"
tar -C "$STAGE" -cf - . | ssh -o BatchMode=yes "$REMOTE" "tar -C '$DIR' -xf -"

echo "==> starting the stack"
remote_bash "$DIR" "$TAG" "${TLS_MODE:--}" "${TLS_HOSTS:--}" "$HOST" "${PUBLIC_URL:--}" "$KEEP_IMAGES" "$BACKUP" <<'REMOTE_SCRIPT'
set -euo pipefail
cd "$1"; TAG="$2"; TLS_MODE="$3"; TLS_HOSTS="$4"; HOST="$5"; PUBLIC_URL="$6"; KEEP_IMAGES="$7"; BACKUP="$8"
[ "$TLS_MODE" != - ] || TLS_MODE=""
[ "$TLS_HOSTS" != - ] || TLS_HOSTS=""
[ "$PUBLIC_URL" != - ] || PUBLIC_URL=""
[ -f .env ] || { sed "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$(openssl rand -hex 24)/" .env.example > .env; chmod 600 .env; }
PREV="$(grep '^VDCM_MON_TAG=' .env | tail -1 | cut -d= -f2 || true)"
sed -i "s/^VDCM_MON_TAG=.*/VDCM_MON_TAG=$TAG/" .env
[ -z "$TLS_MODE" ] || set_env VDCM_MON_TLS "$TLS_MODE"
[ -z "$TLS_HOSTS" ] || set_env VDCM_MON_TLS_HOSTS "$TLS_HOSTS"
[ -z "$PUBLIC_URL" ] || set_env VDCM_MON_PUBLIC_BASE_URL "$PUBLIC_URL"
[ -f secrets/master.key ] || head -c 32 /dev/urandom > secrets/master.key
# First administrator: random password, kept only in this file (never logged).
[ -f secrets/admin_password ] || openssl rand -base64 24 | tr -d '=+/\n' | head -c 24 > secrets/admin_password
# Readable only by the container user (uid 10001), not by other local users.
chown -R 10001:10001 secrets && chmod 700 secrets && chmod 600 secrets/master.key
# The generated CA and certificate (TLS mode auto) live here; the container user writes them. Created in every mode so
# that Docker does not create it as root when the bind mount is first used.
mkdir -p tls && chown 10001:10001 tls && chmod 700 tls
# Dumps: owned by uid 70 (the postgres user the backup service runs as) so that it can write and prune its own; the
# dumps this script and restore.sh write are root's, mode 600, in the same directory.
mkdir -p backups && chown 70:70 backups && chmod 700 backups
# Device software packages (2-3 GB each, the Upgrade page): written by the container user, on the host's disk and not in
# the database volume. Watch the free space: see docs/OPERATIONS.md, "Upgrade packages".
mkdir -p upgrades && chown 10001:10001 upgrades && chmod 700 upgrades
chmod +x restore.sh
# The image is built here, explicitly, under the new tag; compose.yaml has no build section, so Compose can never
# rebuild a pruned old tag from this binary.
echo "==> building the image vdcm-monitor:$TAG"
docker build -q -f Dockerfile.prebuilt -t "vdcm-monitor:$TAG" . >/dev/null
docker compose up -d
# A new backup.sh is read when the container starts; the container itself does not change when only the script does.
docker compose restart backup >/dev/null
if ! wait_ready; then
  echo "The previous version was vdcm-monitor:${PREV:-unknown}. Going back: deploy/deploy-remote.sh --rollback ${PREV:-TAG}   (read its warning: migrations only go forward)" >&2
  [ ! -f "backups/predeploy-$TAG.dump" ] || echo "The dump taken before this deploy: $PWD/backups/predeploy-$TAG.dump   restore: ./restore.sh restore backups/predeploy-$TAG.dump" >&2
  exit 1
fi
MODE="$(grep '^VDCM_MON_TLS=' .env | tail -1 | cut -d= -f2 || true)"
if [ "${MODE:-off}" != off ]; then
  echo "==> TLS ($MODE)"
  if curl -fsSk https://127.0.0.1:8080/readyz >/dev/null 2>&1; then echo "HTTPS answers on port 8080"; else echo "WARNING: HTTPS did not answer on port 8080: docker compose logs monitor" >&2; fi
  if [ "$MODE" = auto ]; then
    docker compose logs --no-log-prefix monitor 2>/dev/null | grep -o '"ca_sha256":"[^"]*"' | tail -1 | sed 's/"ca_sha256":/CA SHA-256 fingerprint (compare it with the one on the trust page): /; s/"//g' || true
    echo "Each device installs the CA once: open http://${HOST}:8080/tls (or the address you use) and follow the steps."
  fi
fi
docker compose ps
# Old builds of this image pile up (one tag per deploy): keep the newest $KEEP_IMAGES for a rollback (tags that look like
# a build time stamp only). Images that a container uses are never removed, and nothing else on the host (other
# projects' images, build cache, volumes) is touched. The tag in .env and the previous one are never removed.
for old in $(docker images vdcm-monitor --format '{{.Tag}}' | grep -E '^[0-9]{8}(-[0-9]{6})?$' | sort -r | tail -n +$((KEEP_IMAGES + 1))); do
  [ "$old" != "$TAG" ] && [ "$old" != "$PREV" ] || continue
  docker rmi "vdcm-monitor:$old" >/dev/null 2>&1 || true
done
echo "==> done: vdcm-monitor:$TAG (previous: ${PREV:-none})"
if [ "$BACKUP" = 1 ] && [ -f "backups/predeploy-$TAG.dump" ]; then
  echo "Dump from before this deploy: $PWD/backups/predeploy-$TAG.dump (and predeploy-$TAG.config.tgz: secrets, copy it off the host)"
  echo "Restore it:  ssh <host> 'cd $PWD && ./restore.sh restore backups/predeploy-$TAG.dump'"
fi
echo "Go back to the previous build:  deploy/deploy-remote.sh --rollback ${PREV:-TAG}   (migrations only go forward: it tells you what to restore)"
REMOTE_SCRIPT
