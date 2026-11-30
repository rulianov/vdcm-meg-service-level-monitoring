#!/usr/bin/env bash
# Stub tests for the registry-image Docker Compose install (deploy/docker-compose): package.sh, monitor.sh and the settings
# template. No Docker and no network: a fake docker stands in, and "the host" is a temporary directory. Run by `make test-deploy`.
# When the real `docker compose` is installed, compose.yaml and its options are parsed with it too.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
DC="$REPO/deploy/docker-compose"
FILTER="${1:-}"
ROOT="$(cd "$(mktemp -d)" && pwd -P)"
trap 'rm -rf "$ROOT"' EXIT
PASS=0; FAIL=0; FAILED=(); CURRENT=""
ORIG_PATH="$PATH"

check() { local d="$1"; shift; if "$@" >/dev/null 2>&1; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); FAILED+=("$CURRENT: $d"); echo "  FAIL: $d"; fi; }
has() { grep -qF -- "$2" "$1"; }
hasnt() { ! grep -qF -- "$2" "$1"; }
mode_of() { stat -f %Lp "$1" 2>/dev/null || stat -c %a "$1"; }
size_of() { wc -c < "$1" | tr -d ' '; }
env_of() { grep "^$1=" "$H/.env" | tail -n 1 | cut -d= -f2-; }
env_set() { # replace or add a line of .env
  grep -v "^$1=" "$H/.env" > "$H/.env.t" || true; echo "$1=$2" >> "$H/.env.t"; mv "$H/.env.t" "$H/.env"
}
m() { ( cd / && "$H/monitor.sh" "$@" ) > "$SB/out.txt" 2>&1 < /dev/null; RC=$?; }
ok() { test "$RC" -eq 0; }
fails() { test "$RC" -ne 0; }
IMG=registry.example.com:5000/vdcm-monitor

new_host() { # unpacks the package
  SB="$ROOT/$1"; H="$SB/vdcm-monitor-compose"; mkdir -p "$SB/state"
  export FAKE_STATE="$SB/state"; : > "$FAKE_STATE/calls.log"; : > "$FAKE_STATE/images"; : > "$FAKE_STATE/events"
  printf '%s\n' "$IMG:1.0.0" "$IMG:1.0.1" > "$FAKE_STATE/registry"
  unset FAKE_NOT_READY FAKE_CONFIG_FAIL FAKE_UP_FAIL FAKE_NO_DOCKER FAKE_DB_BYTES FAKE_PGDUMP_FAIL FAKE_LIST_FAIL FAKE_RESTORE_FAIL
  export PATH="$HERE/fakes-compose:$HERE/fakes:$HERE/fakes-instant:$ORIG_PATH"
  "$DC/package.sh" --image="$IMG" --tag=1.0.0 --out="$SB/p.tar.gz" >/dev/null && tar -xzf "$SB/p.tar.gz" -C "$SB"
}
# The port check asks the real machine, where 8080 may be in use.
FREE_PORT=47913
installed() { new_host "$1"; m init; env_set VDCM_MON_PORT "$FREE_PORT"; m up; }

t_static() {
  check "bash -n monitor.sh" bash -n "$DC/monitor.sh"
  check "bash -n package.sh" bash -n "$DC/package.sh"
  if command -v shellcheck >/dev/null; then
    check "shellcheck monitor.sh" shellcheck -S warning "$DC/monitor.sh"; check "shellcheck package.sh" shellcheck -S warning "$DC/package.sh"
  else echo "  (shellcheck not installed: skipped)"; fi
  # Every setting compose.yaml and the options read is in .env.example, and the other way round (two are Compose's own).
  local used known
  used="$(grep -vhE '^ *#' "$DC/compose.yaml" "$DC"/options/*.yaml | grep -oE '\$\{[A-Z_]+' | tr -d '${' | sort -u)"
  known="$(sed -n 's/^#\{0,1\}\([A-Z][A-Z0-9_]*\)=.*/\1/p' "$DC/.env.example" | grep -vx -e COMPOSE_FILE -e COMPOSE_PROJECT_NAME | sort -u)"
  check "compose.yaml and .env.example have the same settings" test "$used" = "$known"
  # The default that .env.example names is the default compose.yaml uses.
  local l k v
  while IFS= read -r l; do
    k="${l%%=*}"; k="${k#\#}"; v="${l#*=}"
    case "$k" in COMPOSE_*|NETWORK_SUBNET|POSTGRES_DATA|VM_DATA|VDCM_MON_TLS_CERT_FILE|VDCM_MON_TLS_KEY_FILE|VDCM_MON_NOTIFY_ALLOW_HOSTS|VDCM_MON_TSDB_EXTRA_URLS) continue ;; esac
    check "default of $k" bash -c "cat '$DC/compose.yaml' '$DC'/options/*.yaml | grep -qF -e '\${$k:-$v}' -e '\${$k-$v}'"
  done < <(grep -E '^#[A-Z][A-Z0-9_]*=' "$DC/.env.example")
  if command -v ruby >/dev/null; then
    cat > "$ROOT/c.rb" <<'RUBY'
require 'yaml'
s = YAML.load_file(ARGV[0])['services']
errs = []
errs << "services" unless s.keys.sort == %w[backup monitor postgres victoriametrics]
s.each { |n, v| errs << "#{n}: no log rotation" unless v.dig('logging', 'options', 'max-size'); errs << "#{n}: no memory cap" unless v['mem_limit']; errs << "#{n}: has a build section" if v['build']; errs << "#{n}: restart" unless v['restart'] == 'unless-stopped' }
errs << "only the monitor publishes a port" unless s.select { |_, v| v['ports'] }.keys == ['monitor']
%w[monitor backup].each { |n| errs << "#{n} not hardened" unless s[n]['read_only'] && s[n]['cap_drop'] == ['ALL'] && s[n]['security_opt'] == ['no-new-privileges:true'] }
errs << "backup: the image's data volume is not covered (an unnamed volume per container)" unless s['backup']['tmpfs'].include?('/var/lib/postgresql/data')
puts errs; exit(errs.empty? ? 0 : 1)
RUBY
    check "compose.yaml keeps the rules (ports, hardening, logs, limits)" ruby "$ROOT/c.rb" "$DC/compose.yaml"
    check "loopback only in local-ports.yaml" bash -c "grep -E '^ +- ' '$DC/options/local-ports.yaml' | grep -vq '127.0.0.1:' && exit 1 || exit 0"
  fi
  if PATH="$ORIG_PATH" docker compose version >/dev/null 2>&1; then
    new_host real; m init
    check "the real Compose accepts it" bash -c "cd '$H' && PATH='$ORIG_PATH' docker compose config -q"
    check "and with the options" bash -c "cd '$H' && NETWORK_SUBNET=192.168.250.0/24 PATH='$ORIG_PATH' docker compose -f compose.yaml -f options/network.yaml -f options/local-ports.yaml config -q"
  else echo "  (docker compose not installed: the real parse is skipped)"; fi
}

t_package() {
  new_host package
  local f
  for f in compose.yaml .env.example README.md monitor.sh restore.sh backup-job/backup.sh options/network.yaml options/local-ports.yaml; do check "$f is in the package" test -s "$H/$f"; done
  check "nothing else" test "$(find "$H" -type f | wc -l | tr -d ' ')" = 8
  check "every file belongs to root" bash -c "! tar -tvzf '$SB/p.tar.gz' --numeric-owner | grep -vE ' 0 +0 | 0/0 '"
  check "the image is filled in" has "$H/.env.example" "VDCM_MON_IMAGE=$IMG"
  check "the tag is filled in" has "$H/.env.example" "VDCM_MON_TAG=1.0.0"
  "$DC/package.sh" --image=reg/x:1.0 --out="$SB/q.tar.gz" >/dev/null 2>&1
  check "a tag inside --image is refused" test ! -e "$SB/q.tar.gz"
}

t_init() {
  new_host init; m init
  check "exit 0" ok
  check ".env is mode 600" test "$(mode_of "$H/.env")" = 600
  check "a random database password" bash -c "grep -qE '^POSTGRES_PASSWORD=[0-9a-f]{48}\$' '$H/.env'"
  check "the master key has 32 bytes" test "$(size_of "$H/secrets/master.key")" = 32
  check "the administrator's password has 24 characters" bash -c "grep -qxE '[A-Za-z0-9]{24}' '$H/secrets/admin_password'"
  check "owners of the container users" bash -c "grep -q '10001:10001 .*secrets' '$FAKE_STATE/chown.log' && grep -q '70:70 backups' '$FAKE_STATE/chown.log'"
  check "secrets/ is mode 700" test "$(mode_of "$H/secrets")" = 700
  check "nothing was started" hasnt "$FAKE_STATE/calls.log" "compose up"
  local pw key; pw="$(env_of POSTGRES_PASSWORD)"; key="$(cksum < "$H/secrets/master.key")"
  check "no password in the output" bash -c "! grep -qF -e '$pw' -e '$(cat "$H/secrets/admin_password")' '$SB/out.txt'"
  m init
  check "a second run keeps the password" test "$(env_of POSTGRES_PASSWORD)" = "$pw"
  check "and the master key" test "$(cksum < "$H/secrets/master.key")" = "$key"
  touch "$FAKE_STATE/volume"; rm "$H/secrets/master.key"; m init
  check "a lost master key with a database is refused" fails
  check "and no new key is made" test ! -e "$H/secrets/master.key"
  new_host init2; touch "$FAKE_STATE/volume"; m init
  check "no .env but a database: refused" fails
  check "and no .env is made" test ! -e "$H/.env"
  new_host init3; echo /opt/elsewhere > "$FAKE_STATE/other_dir"; m init
  check "the project of another directory: refused" has "$SB/out.txt" /opt/elsewhere
  new_host init4; touch "$H/Dockerfile.prebuilt"; m init
  check "an install of the deploy script: refused" fails
}

t_check() {
  new_host chk; m init; m check
  check "the filled-in template passes" ok
  cp "$H/.env" "$SB/good"
  local c k v
  while IFS='|' read -r k v; do
    cp "$SB/good" "$H/.env"; env_set "$k" "$v"; m check
    check "$k=$v is refused" fails
    check "$k=$v: reported, nothing started" has "$SB/out.txt" "nothing was changed"
  done <<'BAD'
VDCM_MON_IMAGE|
VDCM_MON_IMAGE|reg/x:1.0
VDCM_MON_TAG|
VDCM_MON_TAG|a/b
POSTGRES_PASSWORD|
POSTGRES_PASSWORD|a@b
POSTGRES_PASSWORD|change-me
VDCM_MON_BIND|all
VDCM_MON_BIND|::
VDCM_MON_PORT|70000
VDCM_MON_PORT|web
VDCM_MON_PUBLIC_BASE_URL|monitor.example.com
VDCM_MON_TLS|on
VDCM_MON_TLS|auto
VDCM_MON_TLS|file
VDCM_MON_TLS_CERT_FILE|/var/lib/vdcm-monitor/tls/cert.pem
VM_RETENTION|forever
BACKUP_TIME|2:30
BACKUP_KEEP|0
VM_MEMORY|lots
POSTGRES_DATA|data
POSTGRES_DATA|/nonexistent/data
UPGRADES_PATH|uploads
VDCM_MON_LOG_LEVEL|info # chatty
VDCM_MON_LOG_LEVEL|"info"
VDCM_MON_PULL_POLICY|sometimes
BAD
  while IFS='|' read -r k v; do
    cp "$SB/good" "$H/.env"; env_set "$k" "$v"; m check
    check "$k=$v is accepted" ok
  done <<GOOD
VDCM_MON_BIND|0.0.0.0
VDCM_MON_BIND|[::]
VDCM_MON_PORT|9443
VM_RETENTION|12
VM_RETENTION|1.5y
POSTGRES_DATA|$SB/state
UPGRADES_PATH|$SB/state
VDCM_MON_UPGRADE_DIR|
VDCM_MON_PUBLIC_BASE_URL|https://monitor.example.com:8080
COMPOSE_FILE|compose.yaml:options/network.yaml
GOOD
  cp "$SB/good" "$H/.env"; env_set VDCM_MON_TLS auto; env_set VDCM_MON_TLS_HOSTS 10.0.0.1; m check
  check "TLS auto with hosts" ok
  cp "$SB/good" "$H/.env"; env_set VDCM_MON_TLS file; env_set VDCM_MON_TLS_CERT_FILE /var/lib/vdcm-monitor/tls/cert.pem; env_set VDCM_MON_TLS_KEY_FILE /var/lib/vdcm-monitor/tls/key.pem; m check
  check "TLS file without the files: refused" fails
  touch "$H/tls/cert.pem" "$H/tls/key.pem"; m check
  check "and with them: accepted" ok
  cp "$SB/good" "$H/.env"; env_set POSTGRES_PASSWORD 'hunter2 x'; m check
  check "a bad line is reported without its value" bash -c "grep -q 'line [0-9]' '$SB/out.txt' && ! grep -q hunter2 '$SB/out.txt'"
  cp "$SB/good" "$H/.env"; env_set VDCM_MON_PROT 1; m check
  check "a typo is a warning" bash -c "test $RC -eq 0 && grep -q 'VDCM_MON_PROT is not a known setting' '$SB/out.txt'"
  cp "$SB/good" "$H/.env"; env_set VDCM_MON_BIND 0.0.0.0; m check
  check "plain HTTP on every interface is a warning" has "$SB/out.txt" "plain HTTP"
  cp "$SB/good" "$H/.env"; FAKE_CONFIG_FAIL=1 m check
  check "Compose's own refusal counts" fails
  FAKE_NO_DOCKER=1 m check
  check "no Docker: refused" fails
}

t_up() {
  new_host up; m up
  check "up before init: refused" fails
  m init; env_set VDCM_MON_PORT "$FREE_PORT"
  VDCM_MON_IMAGE=wrong m up
  check "exit 0" ok
  check "started the version in .env" has "$FAKE_STATE/up.log" "$IMG:1.0.0"
  check "an exported variable does not win over .env" has "$FAKE_STATE/up.log" "env_image=unset"
  check "prints the address" has "$SB/out.txt" "http://127.0.0.1:$FREE_PORT"
  check "the check runs before the start" bash -c "awk '/compose config/{a=NR} /compose up/{b=NR} END{exit !(a && b && a<b)}' '$FAKE_STATE/calls.log'"
  FAKE_NOT_READY=1 m up
  check "not ready is an error" fails
  # A port another program listens on (python3 stands in for it); our own running monitor on that port is fine.
  if command -v python3 >/dev/null; then
    python3 -c 'import socket,time
s=socket.socket(); s.bind(("127.0.0.1",0)); s.listen(5); print(s.getsockname()[1],flush=True); time.sleep(120)' > "$SB/port" & local lp=$! n=0 starts
    while [ ! -s "$SB/port" ] && [ "$n" -lt 40 ]; do /bin/sleep 0.1; n=$((n + 1)); done
    env_set VDCM_MON_PORT "$(cat "$SB/port")"; starts="$(grep -c 'compose up' "$FAKE_STATE/calls.log")"
    m up
    check "a port in use: refused, with the port" bash -c "test $RC -ne 0 && grep -q 'port $(cat "$SB/port") on this host is used' '$SB/out.txt'"
    check "a port in use: nothing is started" test "$(grep -c 'compose up' "$FAKE_STATE/calls.log")" = "$starts"
    FAKE_PUBLISHED="127.0.0.1:$(cat "$SB/port")" m up
    check "our own monitor on that port is fine" ok
    kill "$lp" 2>/dev/null; wait "$lp" 2>/dev/null; env_set VDCM_MON_PORT "$FREE_PORT"
  fi
  m status
  check "status" ok
  m down
  check "down never deletes volumes" bash -c "grep -q 'compose down' '$FAKE_STATE/calls.log' && ! grep -qE 'down.*(-v|--volumes)' '$FAKE_STATE/calls.log'"
  local pw; pw="$(env_of POSTGRES_PASSWORD)"
  check "no password in any call" hasnt "$FAKE_STATE/calls.log" "$pw"
}

t_upgrade() {
  installed upg; m upgrade 1.0.1
  check "exit 0" ok
  check "the new tag is in .env" test "$(env_of VDCM_MON_TAG)" = 1.0.1
  check ".env keeps mode 600" test "$(mode_of "$H/.env")" = 600
  check "the dump exists" bash -c "ls '$H'/backups/predeploy-1.0.1-*.dump"
  check "with the configuration" bash -c "tar -tzf '$H'/backups/predeploy-1.0.1-*.config.tgz | grep -q secrets/master.key"
  check "the log records the version before" has "$H/backups/pre-deploy.log" "prev=1.0.0"
  check "pull, then dump, then start" bash -c "awk '/docker pull/{a=NR} /pg_dump/{b=NR} /compose up/{c=NR} END{exit !(a<b && b<c)}' '$FAKE_STATE/calls.log'"
  check "prints the way back" has "$SB/out.txt" "rollback 1.0.0"
  m upgrade 1.0.1
  check "the same version: refused" fails
  m upgrade ../x
  check "a bad tag: refused" fails

  installed upg_missing; m upgrade 9.9.9
  check "an unknown tag: refused" fails
  check "the old tag stays" test "$(env_of VDCM_MON_TAG)" = 1.0.0
  check "no dump was taken" bash -c "! ls '$H'/backups/*.dump"
  check "started once only" test "$(wc -l < "$FAKE_STATE/up.log" | tr -d ' ')" = 1

  installed upg_dump; FAKE_PGDUMP_FAIL=1 m upgrade 1.0.1
  check "a failed dump stops it" fails
  check "the old tag stays after a failed dump" test "$(env_of VDCM_MON_TAG)" = 1.0.0
  check "nothing was started after a failed dump" test "$(wc -l < "$FAKE_STATE/up.log" | tr -d ' ')" = 1
  FAKE_DB_BYTES=9000000000000000 m upgrade 1.0.1
  check "a full disk stops it" bash -c "test $RC -ne 0 && grep -q 'not enough free disk' '$SB/out.txt'"
  rm "$FAKE_STATE/pg_running"; m upgrade 1.0.1
  check "PostgreSQL down with data: refused" fails
  check "the old tag stays with PostgreSQL down" test "$(env_of VDCM_MON_TAG)" = 1.0.0
  m upgrade 1.0.1 --no-backup
  check "--no-backup goes on, with a warning" bash -c "test $RC -eq 0 && grep -q WARNING '$SB/out.txt'"

  installed upg_nr; FAKE_NOT_READY=1 m upgrade 1.0.1
  check "not ready: an error and the way back" bash -c "test $RC -ne 0 && grep -q 'rollback 1.0.0' '$SB/out.txt'"

  installed upg_never; env_set VDCM_MON_PULL_POLICY never; m upgrade 1.0.1
  check "never: an image that is not loaded is refused" fails
  check "never: nothing is pulled" hasnt "$FAKE_STATE/calls.log" "docker pull"
  echo "$IMG:1.0.1" >> "$FAKE_STATE/images"; m upgrade 1.0.1
  check "never: a loaded image is used" ok
}

t_rollback() {
  installed rb; m upgrade 1.0.1; m rollback 1.0.0
  check "without an option it explains and changes nothing (exit 2)" test "$RC" -eq 2
  check "it names the dump" has "$SB/out.txt" "backups/predeploy-1.0.1-"
  check "the tag stays" test "$(env_of VDCM_MON_TAG)" = 1.0.1
  m rollback 1.0.0 --restore --keep-database
  check "both options: refused" fails
  m rollback 1.0.0 --restore
  check "--restore: exit 0" ok
  check "the dump was restored" has "$FAKE_STATE/events" "pg_restore monitor"
  check "after a safety dump" bash -c "ls '$H'/backups/prerestore-*.dump"
  check "the old version runs" bash -c "test '$(env_of VDCM_MON_TAG)' = 1.0.0 && tail -1 '$FAKE_STATE/up.log' | grep -q ':1.0.0 '"
  installed rb2; m upgrade 1.0.1; : > "$FAKE_STATE/events"; m rollback 1.0.0 --keep-database
  check "--keep-database: exit 0" ok
  check "nothing is restored" hasnt "$FAKE_STATE/events" pg_restore
  installed rb3; m rollback 1.0.1 --restore
  check "--restore without a recorded dump: refused" bash -c "test $RC -ne 0 && test '$(env_of VDCM_MON_TAG)' = 1.0.0"
  installed rb4; m upgrade 1.0.1; FAKE_RESTORE_FAIL=1 m rollback 1.0.0 --restore
  check "a failed restore keeps the version" bash -c "test $RC -ne 0 && test '$(env_of VDCM_MON_TAG)' = 1.0.1"
}

for t in t_static t_package t_init t_check t_up t_upgrade t_rollback; do
  CURRENT="$t"; if [ -n "$FILTER" ] && [[ "$t" != *"$FILTER"* ]]; then continue; fi; echo "- $t"; "$t"
done
echo
echo "passed: $PASS  failed: $FAIL"
if [ "$FAIL" -gt 0 ]; then printf 'FAILED: %s\n' "${FAILED[@]}"; exit 1; fi
