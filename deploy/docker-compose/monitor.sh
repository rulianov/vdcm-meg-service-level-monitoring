#!/usr/bin/env bash
# Runs the Docker Compose install of the Service Health Monitor. It lives next to compose.yaml on the host and is run there
# as root (or with sudo). README.md in this directory is the guide.
#
#   ./monitor.sh init                 first time only: make .env, the secrets and the directories; starts nothing
#   ./monitor.sh check                check .env, the secrets and Docker; changes nothing
#   ./monitor.sh up                   check, then start (or apply changed settings) and wait until the monitor is ready
#   ./monitor.sh status               containers, readiness and the version that runs
#   ./monitor.sh down                 stop and remove the containers; the data stays
#   ./monitor.sh upgrade TAG [--keep=N] [--min-free-mb=N] [--no-backup]
#                                     pull the new image, dump the database, start the new version. Stops with nothing
#                                     changed when the image or the dump fails.
#   ./monitor.sh rollback TAG [--restore | --keep-database]
#                                     go back to an earlier version. Without an option it explains and changes nothing.
#                                     --restore: first restore the dump taken before the upgrade that replaced TAG
#                                     --keep-database: start TAG on the database as it is now
#
# Backup and restore of the database: ./restore.sh --help. No password or key is ever printed.
set -euo pipefail
umask 077
cd "$(dirname "$0")"

die() { echo "monitor.sh: ERROR: $*" >&2; exit 1; }
note() { echo "monitor.sh: $*"; }
warn() { echo "monitor.sh: WARNING: $*" >&2; }
dc() { docker compose "$@"; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; }

# Compose lets an exported variable win over .env. Here .env alone decides, for this script, restore.sh and Compose.
if [ -f .env.example ]; then
  for k in $(sed -n 's/^#\{0,1\}\([A-Z][A-Z0-9_]*\)=.*/\1/p' .env.example); do unset "$k"; done
fi

env_get() { [ -f .env ] || return 0; { grep "^$1=" .env || true; } | tail -n 1 | cut -d= -f2-; }
env_or() { local v; v="$(env_get "$1")"; printf '%s' "${v:-$2}"; }
# Set KEY=VALUE in .env (the line is added when it is missing). The file is replaced in one step.
set_env() {
  local tmp=.env.new
  awk -v k="$1" -v v="$2" 'index($0, k "=") == 1 {print k "=" v; f = 1; next} {print} END {if (!f) print k "=" v}' .env > "$tmp"
  chmod 600 "$tmp"; mv -- "$tmp" .env
}
project() { env_or COMPOSE_PROJECT_NAME service-health-monitor; }
image_ref() { printf '%s:%s' "$(env_get VDCM_MON_IMAGE)" "$1"; }
valid_tag() { case "$1" in ''|[.-]*|*[!A-Za-z0-9._-]*) return 1 ;; esac; }
running() { [ -n "$(dc ps --status running -q "$1" 2>/dev/null)" ]; }

# Is there a database of an earlier install? Then its master key and password must not be made anew.
data_exists() {
  local d; d="$(env_get POSTGRES_DATA)"
  if [ -n "$d" ]; then [ -d "$d" ] && [ -n "$(ls -A "$d" 2>/dev/null)" ]; return; fi
  docker volume inspect "$(project)_pgdata" >/dev/null 2>&1
}

need_docker() {
  command -v docker >/dev/null || die "docker is not installed"
  docker info >/dev/null 2>&1 || die "cannot talk to Docker: is it running, and may this user use it (run as root)?"
  docker compose version >/dev/null 2>&1 || die "the Compose plugin is missing (\"docker compose\", version 2 or newer)"
}
need_files() {
  [ ! -f Dockerfile.prebuilt ] || die "$PWD is an install of deploy/deploy-remote.sh: use another directory"
  local f
  for f in compose.yaml .env.example restore.sh backup-job/backup.sh; do
    [ -f "$f" ] || die "$f is missing: unpack the whole package (made by deploy/docker-compose/package.sh) into this directory"
  done
}
# The same project name started from another directory would share its containers and volumes.
other_install() {
  local w
  w="$(docker ps -a --filter "label=com.docker.compose.project=$(project)" --format '{{.Label "com.docker.compose.project.working_dir"}}' | sort -u | grep -vxF -e "$PWD" -e "$(pwd -P)" | head -n 1 || true)"
  [ -z "$w" ] || die "the project \"$(project)\" already runs from $w on this host: use that directory, or set another COMPOSE_PROJECT_NAME in .env"
}
own() { # owner, mode, path...
  local o="$1" m="$2"; shift 2
  chown "$o" "$@" || die "cannot change the owner of $*: run as root (sudo)"
  chmod "$m" "$@"
}

cmd_init() {
  need_docker; need_files; other_install
  command -v openssl >/dev/null || die "openssl is needed to make the passwords"
  if data_exists && { [ ! -f .env ] || [ ! -f secrets/master.key ]; }; then
    die "a database of the project \"$(project)\" exists on this host, but .env or secrets/master.key is missing here. New ones would not fit it. Put the saved copies back (README.md, \"Move or rebuild the host\")."
  fi
  mkdir -p secrets tls backups upgrades
  if [ ! -f .env ]; then cp .env.example .env; chmod 600 .env; note "made .env"; else chmod 600 .env; note "kept .env"; fi
  if [ -z "$(env_get POSTGRES_PASSWORD)" ]; then set_env POSTGRES_PASSWORD "$(openssl rand -hex 24)"; note "made the database password (in .env)"; fi
  if [ ! -f secrets/master.key ]; then head -c 32 /dev/urandom > secrets/master.key; note "made secrets/master.key: copy it to a safe place"; fi
  # Letters and digits only, 24 of them: meets the default password policy.
  if [ ! -f secrets/admin_password ]; then
    openssl rand -hex 64 | openssl dgst -sha512 -binary | openssl base64 -A | tr -dc 'A-Za-z0-9' | cut -c 1-24 | tr -d '\n' > secrets/admin_password
    note "made secrets/admin_password (the first administrator's password)"
  fi
  own 10001:10001 600 secrets/master.key secrets/admin_password
  own 10001:10001 700 secrets tls upgrades
  own 70:70 700 backups
  chmod 755 backup-job && chmod 644 backup-job/backup.sh && chmod 755 restore.sh
  note "next: edit .env (part 1), then ./monitor.sh check and ./monitor.sh up"
}

ERRORS=0
bad() { echo "  ERROR: $*" >&2; ERRORS=$((ERRORS + 1)); }
one_of() { # name default allowed...
  local n="$1" v a; v="$(env_or "$1" "$2")"; shift 2
  for a in "$@"; do [ "$v" != "$a" ] || return 0; done
  bad "$n must be one of: $*"
}
whole() { # name default minimum
  local v; v="$(env_or "$1" "$2")"
  case "$v" in *[!0-9]*) bad "$1 must be a whole number"; return 0 ;; esac
  [ "${#v}" -le 15 ] && [ "$v" -ge "$3" ] || bad "$1 must be at least $3"
}
size() { # memory size such as 512m or 2g
  local v; v="$(env_or "$1" 2g)"
  [[ "$v" =~ ^[0-9]+[bkmgBKMG]?$ ]] || bad "$1 must be a size such as 512m or 2g"
}
tls_file() { # setting, what: a path inside the container that must be a file in ./tls
  local v; v="$(env_get "$1")"
  if [ -z "$v" ]; then bad "VDCM_MON_TLS=file needs $1 (the $2)"; return 0; fi
  case "$v" in
    /var/lib/vdcm-monitor/tls/*) [ -f "tls/${v#/var/lib/vdcm-monitor/tls/}" ] || bad "the $2 is not there: tls/${v#/var/lib/vdcm-monitor/tls/}" ;;
    *) bad "$1 must start with /var/lib/vdcm-monitor/tls/ (the folder ./tls inside the container)" ;;
  esac
}

cmd_check() {
  need_docker; need_files
  [ -f .env ] || die "there is no .env yet: ./monitor.sh init"
  other_install
  local v n bind tls line=0 l
  # Only the line number is printed: the value may be a password.
  while IFS= read -r l || [ -n "$l" ]; do
    line=$((line + 1))
    case "$l" in
      ''|'#'*) ;;
      *$'\r'*) bad ".env line $line ends with a Windows line end (save the file with Unix line ends)" ;;
      *' '*|*$'\t'*|*\"*|*\'*|*\$*|*\`*) bad ".env line $line: no spaces, quotes, \$ or comments after a value" ;;
      [A-Z]*=*) n="${l%%=*}"; grep -q "^#\{0,1\}$n=" .env.example || warn ".env line $line: $n is not a known setting (a typo?)" ;;
      *) bad ".env line $line is not KEY=value" ;;
    esac
  done < .env

  v="$(env_get VDCM_MON_IMAGE)"
  if [ -z "$v" ]; then bad "VDCM_MON_IMAGE is empty: set the image repository"
  else
    case "${v##*/}" in *:*|*@*) bad "VDCM_MON_IMAGE must not contain a tag or digest: the version goes into VDCM_MON_TAG" ;; esac
  fi
  v="$(env_get VDCM_MON_TAG)"
  if [ -z "$v" ]; then bad "VDCM_MON_TAG is empty: set the version to run"
  elif ! valid_tag "$v"; then bad "VDCM_MON_TAG is not a valid tag"
  elif [ "$v" = latest ]; then warn "VDCM_MON_TAG=latest: use a version number, or a rollback has nothing to go back to"; fi
  v="$(env_get POSTGRES_PASSWORD)"
  case "$v" in
    '') bad "POSTGRES_PASSWORD is empty: ./monitor.sh init makes one" ;;
    change-me) bad "POSTGRES_PASSWORD is still a placeholder" ;;
    *[!A-Za-z0-9._~-]*) bad "POSTGRES_PASSWORD may contain only letters, digits and . _ ~ - (it is part of an address)" ;;
  esac
  bind="$(env_or VDCM_MON_BIND 127.0.0.1)"
  case "$bind" in *[!0-9a-fA-F.:[\]]*) bad "VDCM_MON_BIND must be an IP address of this host, 127.0.0.1 or 0.0.0.0" ;; esac
  case "$bind" in *:*) case "$bind" in \[*\]) ;; *) bad "VDCM_MON_BIND: write an IPv6 address in brackets, for example [::]" ;; esac ;; esac
  whole VDCM_MON_PORT 8080 1
  v="$(env_or VDCM_MON_PORT 8080)"; case "$v" in *[!0-9]*) ;; *) [ "$v" -le 65535 ] || bad "VDCM_MON_PORT must be at most 65535" ;; esac
  v="$(env_get VDCM_MON_PUBLIC_BASE_URL)"
  case "$v" in
    '') warn "VDCM_MON_PUBLIC_BASE_URL is empty: notification messages will carry no link" ;;
    http://?*|https://?*) ;;
    *) bad "VDCM_MON_PUBLIC_BASE_URL must start with http:// or https://" ;;
  esac

  one_of VDCM_MON_TLS off off auto file
  tls="$(env_or VDCM_MON_TLS off)"
  case "$tls" in
    auto)
      [ -n "$(env_get VDCM_MON_TLS_HOSTS)" ] || bad "VDCM_MON_TLS=auto needs VDCM_MON_TLS_HOSTS: every address and name people use" ;;
    file)
      tls_file VDCM_MON_TLS_CERT_FILE certificate
      tls_file VDCM_MON_TLS_KEY_FILE "private key" ;;
    off)
      case "$bind" in 127.*|\[::1\]) ;; *) warn "the web UI listens on $bind in plain HTTP: passwords cross the network unencrypted. Set VDCM_MON_TLS." ;; esac ;;
  esac
  if [ "$tls" != file ] && [ -n "$(env_get VDCM_MON_TLS_CERT_FILE)$(env_get VDCM_MON_TLS_KEY_FILE)" ]; then
    bad "a certificate file is set but VDCM_MON_TLS is $tls: use VDCM_MON_TLS=file or remove the two lines"
  fi
  one_of VDCM_MON_TLS_HSTS auto auto on off
  one_of VDCM_MON_COOKIE_SECURE auto auto always never
  one_of VDCM_MON_LOG_LEVEL info debug info warn error
  one_of VDCM_MON_PULL_POLICY missing missing never always
  one_of VDCM_MON_NOTIFY_BLOCK_PRIVATE false true false
  one_of BACKUP_VM_SNAPSHOT off on off
  [[ "$(env_or BACKUP_TIME 02:30)" =~ ^([01][0-9]|2[0-3]):[0-5][0-9]$ ]] || bad "BACKUP_TIME must be HH:MM (UTC)"
  [[ "$(env_or VM_RETENTION 90d)" =~ ^[0-9]+(\.[0-9]+)?[hdwy]?$ ]] || bad "VM_RETENTION must be a number of months, or for example 90d, 26w, 1y"
  whole BACKUP_KEEP 7 1; whole BACKUP_MIN_FREE_MB 2048 0; whole BACKUP_VM_SNAPSHOT_KEEP 2 1
  whole POSTGRES_MAX_CONNECTIONS 100 20
  whole VDCM_MON_UPGRADE_MAX_BYTES 4294967296 1; whole VDCM_MON_UPGRADE_MIN_FREE_BYTES 2147483648 1
  for n in MONITOR_MEMORY POSTGRES_MEMORY VM_MEMORY POSTGRES_SHM; do size "$n"; done

  # A host directory must exist: Docker would make a missing one, and a data disk that is not mounted would then get an
  # empty database on the system disk.
  for n in POSTGRES_DATA VM_DATA; do
    v="$(env_get "$n")"
    case "$v" in
      '') ;;
      /*) [ -d "$v" ] || bad "$n: $v does not exist (make it: mkdir -p $v; is the disk mounted?)" ;;
      *) bad "$n must be an absolute directory, or empty for Docker's own volume" ;;
    esac
  done
  v="$(env_get POSTGRES_DATA)"
  if [ -n "$v" ] && [ "$v" = "$(env_get VM_DATA)" ]; then bad "POSTGRES_DATA and VM_DATA must be two different directories"; fi
  if [ -n "$v" ] && [ -e "$v/lost+found" ]; then bad "POSTGRES_DATA is the top of a disk (it has lost+found): use a directory below it"; fi
  v="$(env_or UPGRADES_PATH ./upgrades)"
  case "$v" in
    /*|./*) [ -d "$v" ] || bad "UPGRADES_PATH: $v does not exist (mkdir -p $v && chown 10001:10001 $v && chmod 700 $v)" ;;
    *) bad "UPGRADES_PATH must start with / or ./" ;;
  esac

  for n in secrets tls backups; do [ -d "$n" ] || bad "the directory $n is missing: ./monitor.sh init"; done
  if [ ! -f secrets/master.key ]; then bad "secrets/master.key is missing: ./monitor.sh init (or put your saved copy back)"
  elif [ ! -s secrets/master.key ]; then bad "secrets/master.key is empty"; fi
  [ -s secrets/admin_password ] || bad "secrets/admin_password is missing or empty: ./monitor.sh init"

  if [ "$ERRORS" = 0 ]; then dc config --quiet || bad "Compose rejects the settings (the message is above)"; fi
  [ "$ERRORS" = 0 ] || die "$ERRORS problem(s) found; nothing was changed"
  note "the settings are fine: $(image_ref "$(env_get VDCM_MON_TAG)"), project $(project), web UI on $bind:$(env_or VDCM_MON_PORT 8080), TLS $tls"
}

# Another program on the port would leave a half-started install: the database up and no monitor. A monitor of this install
# that already publishes the port is fine.
check_port() {
  local host port
  host="$(env_or VDCM_MON_BIND 127.0.0.1)"; port="$(env_or VDCM_MON_PORT 8080)"
  case "$(dc port monitor 8080 2>/dev/null || true)" in *":$port") return 0 ;; esac
  case "$host" in 0.0.0.0) host=127.0.0.1 ;; \[::\]) host=::1 ;; \[*\]) host="${host#[}"; host="${host%]}" ;; esac
  if (exec 3<>"/dev/tcp/$host/$port") 2>/dev/null; then
    die "port $port on this host is used by another program: set another VDCM_MON_PORT in .env (what uses it: ss -ltnp | grep ':$port '). Nothing was started."
  fi
}

# Asked inside the container, so it does not depend on the published address, the port or TLS.
readyz() { dc exec -T monitor wget -q -T 5 -O - http://127.0.0.1:8080/readyz </dev/null 2>/dev/null; }
wait_ready() {
  local i
  note "waiting until the monitor is ready (up to 3 minutes)"
  for i in $(seq 1 90); do
    if readyz; then echo; note "ready"; return 0; fi
    sleep 2
  done
  dc ps >&2 || true
  echo "monitor.sh: ERROR: the monitor is not ready. Look at: docker compose logs --tail 100 monitor" >&2
  return 1
}
url_hint() {
  local scheme=http host; [ "$(env_or VDCM_MON_TLS off)" = off ] || scheme=https
  host="$(env_or VDCM_MON_BIND 127.0.0.1)"; case "$host" in 0.0.0.0|\[::\]) host="THIS-HOST" ;; esac
  note "web UI: $(env_or VDCM_MON_PUBLIC_BASE_URL "$scheme://$host:$(env_or VDCM_MON_PORT 8080)")"
}

cmd_up() {
  cmd_check
  check_port
  dc up -d --remove-orphans
  wait_ready || exit 1
  dc ps
  url_hint
}

cmd_status() {
  need_docker; need_files; [ -f .env ] || die "there is no .env yet: ./monitor.sh init"
  dc ps
  if readyz; then echo; else echo "the monitor is not ready"; fi
  note "version in .env: $(env_get VDCM_MON_TAG); running: $(dc exec -T monitor /usr/local/bin/vdcm-monitor --version </dev/null 2>/dev/null || echo none)"
}

# The image must be on the host before anything else happens.
get_image() {
  local ref; ref="$(image_ref "$1")"
  if [ "$(env_or VDCM_MON_PULL_POLICY missing)" = never ]; then
    docker image inspect "$ref" >/dev/null 2>&1 || die "$ref is not on this host and VDCM_MON_PULL_POLICY=never: load it first (docker load). Nothing was changed."
  elif ! docker pull "$ref"; then
    docker image inspect "$ref" >/dev/null 2>&1 || die "cannot pull $ref: does the tag exist, and is this host signed in to the registry (docker login)? Nothing was changed."
    warn "cannot reach the registry; using the copy of $ref that is on this host"
  fi
}

cmd_upgrade() {
  local tag="" keep=7 minfree=2048 backup=1 cur a
  for a in "$@"; do
    case "$a" in
      --keep=*) keep="${a#--keep=}" ;;
      --min-free-mb=*) minfree="${a#--min-free-mb=}" ;;
      --no-backup) backup=0 ;;
      -*) die "upgrade: unknown option $a" ;;
      *) [ -z "$tag" ] || die "upgrade: one TAG only"; tag="$a" ;;
    esac
  done
  valid_tag "$tag" || die "upgrade: give the new version, for example: ./monitor.sh upgrade 1.0.12"
  cmd_check
  cur="$(env_get VDCM_MON_TAG)"
  [ "$cur" != "$tag" ] || die "version $tag is already in .env (to start it: ./monitor.sh up). Nothing was changed."
  get_image "$tag"
  if [ "$backup" = 0 ]; then
    warn "--no-backup: no dump is taken. Database changes only go forward; if this upgrade goes wrong there is nothing to restore from."
  elif running postgres; then
    ./restore.sh dump --label predeploy --id "$tag-$(date -u +%Y%m%d-%H%M%S)" --prev "$cur" --keep "$keep" --min-free-mb "$minfree" --config </dev/null \
      || die "the dump before the upgrade failed (the message is above). Nothing was changed; version $cur still runs."
  elif data_exists; then
    die "PostgreSQL is not running but its data exists, so it cannot be dumped first. Start it (docker compose up -d postgres) or pass --no-backup. Nothing was changed."
  fi
  set_env VDCM_MON_TAG "$tag"
  if ! { dc up -d --remove-orphans && wait_ready; }; then
    echo "monitor.sh: the version before was $cur. To go back: ./monitor.sh rollback $cur   (read its warning first)" >&2
    exit 1
  fi
  dc ps
  note "upgraded from $cur to $tag. To go back: ./monitor.sh rollback $cur"
}

cmd_rollback() {
  local tag="" mode=print cur dump="" a
  for a in "$@"; do
    case "$a" in
      --restore|--keep-database) [ "$mode" = print ] || die "--restore and --keep-database exclude each other"; mode="${a#--}" ;;
      -*) die "rollback: unknown option $a" ;;
      *) [ -z "$tag" ] || die "rollback: one TAG only"; tag="$a" ;;
    esac
  done
  valid_tag "$tag" || die "rollback: give the version to go back to, for example: ./monitor.sh rollback 1.0.11"
  cmd_check
  cur="$(env_get VDCM_MON_TAG)"
  [ "$cur" != "$tag" ] || die "version $tag is the one in .env already. Nothing was changed."
  if [ -f backups/pre-deploy.log ]; then dump="$(awk -v t="prev=$tag" '$4 == t {f = $2} END {print f}' backups/pre-deploy.log)"; fi
  if [ -n "$dump" ] && [ ! -f "backups/$dump" ]; then dump=""; fi
  echo "WARNING: database changes only go forward. Version $cur may have changed the schema, and $tag may fail or misbehave on it."
  echo "Going back safely means restoring the database from before that upgrade, which loses everything recorded since."
  if [ -n "$dump" ]; then echo "The dump taken before the upgrade that replaced $tag: backups/$dump"
  else echo "No dump is recorded for the upgrade that replaced $tag. Dumps on this host: ./restore.sh list"; fi
  case "$mode" in
    print)
      echo "Nothing was changed. Run again with --restore (restore that dump, then start $tag) or --keep-database (start $tag on the current database)." >&2
      exit 2 ;;
    restore) [ -n "$dump" ] || die "--restore needs the recorded dump and there is none. Pick one from ./restore.sh list, restore it, then run this with --keep-database. Nothing was changed." ;;
  esac
  get_image "$tag"
  if [ "$mode" = restore ]; then ./restore.sh restore --yes "backups/$dump" </dev/null || die "the restore failed (the message is above); the version in .env is still $cur"; fi
  set_env VDCM_MON_TAG "$tag"
  dc up -d --remove-orphans
  wait_ready || exit 1
  dc ps
  note "running $tag (was $cur)"
}

cmd_down() {
  need_docker; need_files; [ -f .env ] || die "there is no .env here"
  other_install
  dc down
  note "stopped. The data, .env and secrets/ are kept; start again with ./monitor.sh up"
}

sub="${1:-}"; [ $# -eq 0 ] || shift
case "$sub" in
  init) cmd_init ;;
  check) cmd_check ;;
  up) cmd_up ;;
  status) cmd_status ;;
  down) cmd_down ;;
  upgrade) cmd_upgrade "$@" ;;
  rollback) cmd_rollback "$@" ;;
  -h|--help|help) usage ;;
  '') usage; exit 2 ;;
  *) die "unknown command $sub (see ./monitor.sh --help)" ;;
esac
