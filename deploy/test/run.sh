#!/usr/bin/env bash
# Stub tests for the deploy tooling: deploy/deploy-remote.sh, deploy/restore.sh and deploy/compose/backup-job/backup.sh.
# No Docker, no network, no ssh: fake docker/ssh/curl/make/go binaries on PATH (deploy/test/fakes) stand in, and "the host" is a
# temporary directory on this machine. Run with `make test-deploy` (or bash deploy/test/run.sh [name-filter]).
# What this cannot show is in deploy/README.md ("What only the lab can verify").
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
FAKES="$HERE/fakes"
DEPLOY="$REPO/deploy/deploy-remote.sh"
BACKUP_SH="$REPO/deploy/compose/backup-job/backup.sh"
FILTER="${1:-}"
ROOT="$(mktemp -d)"
trap 'rm -rf "$ROOT"' EXIT
PASS=0; FAIL=0; FAILED=()
SECRET_PW="pw-SECRET-db-password-0001"
SECRET_ADMIN="admin-SECRET-pass-0002"
SECRET_KEY="master-SECRET-key-0003"

check() { # description, then a command; passes when it succeeds
  local d="$1"; shift
  if "$@" >/dev/null 2>&1; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); FAILED+=("$CURRENT: $d"); echo "  FAIL: $d"; fi
}
has() { grep -qF -- "$2" "$1"; }
hasnt() { ! grep -qF -- "$2" "$1"; }
has_re() { grep -qE -- "$2" "$1"; }
line_of() { grep -nF -- "$2" "$1" | head -n 1 | cut -d: -f1; }
before() { # file, first, second: both appear and first comes earlier
  local a b; a="$(line_of "$1" "$2")"; b="$(line_of "$1" "$3")"
  [ -n "$a" ] && [ -n "$b" ] && [ "$a" -lt "$b" ]
}
count_files() { ls -1 $1 2>/dev/null | wc -l | tr -d ' '; }
mode_of() { stat -f %Lp "$1" 2>/dev/null || stat -c %a "$1"; }

# A sandbox: its own fake docker state and "remote host" directory.
new_sandbox() {
  SB="$ROOT/$1"; rm -rf "$SB"; mkdir -p "$SB/state"
  export FAKE_STATE="$SB/state"
  RDIR="$SB/host/vdcm-monitor"
  : > "$FAKE_STATE/calls.log"; : > "$FAKE_STATE/images"; : > "$FAKE_STATE/events"
  unset FAKE_DB_BYTES FAKE_PGDUMP_FAIL FAKE_LIST_FAIL FAKE_RESTORE_FAIL FAKE_BUILD_FAIL FAKE_NOT_READY
  export PATH="$FAKES:$HERE/fakes-instant:$ORIG_PATH"
}
# An existing deployment on the "host", running tag $2 (default 20260101-000008) with images 000001..000008 and dev.
existing_host() {
  local prev="${1:-20260101-000008}" i
  mkdir -p "$RDIR/secrets" "$RDIR/tls"
  printf 'POSTGRES_PASSWORD=%s\nVDCM_MON_TAG=%s\nVM_RETENTION=90d\n' "$SECRET_PW" "$prev" > "$RDIR/.env"
  printf 'OLD-COMPOSE-MARKER\n' > "$RDIR/compose.yaml"
  printf '%s' "$SECRET_KEY" > "$RDIR/secrets/master.key"; printf '%s' "$SECRET_ADMIN" > "$RDIR/secrets/admin_password"
  printf 'ca-cert\n' > "$RDIR/tls/ca.pem"
  for i in 1 2 3 4 5 6 7 8; do echo "20260101-00000$i" >> "$FAKE_STATE/images"; done
  echo dev >> "$FAKE_STATE/images"
  touch "$FAKE_STATE/pg_running" "$FAKE_STATE/volume"
}
deploy() { "$DEPLOY" "$@" > "$SB/out.txt" 2>&1; RC=$?; }
tag_in_env() { grep '^VDCM_MON_TAG=' "$RDIR/.env" | cut -d= -f2; }
new_tag() { sed -n 's/^==> building linux\/amd64 binary (\(.*\))$/\1/p' "$SB/out.txt" | head -n 1; }
# Run restore.sh from a copy next to a fake install.
restore() { ( cd "$RDIR" && ./restore.sh "$@" ) > "$SB/rout.txt" 2>&1 < /dev/null; RC=$?; }
install_restore() { mkdir -p "$RDIR/backups"; cp "$REPO/deploy/restore.sh" "$RDIR/"; chmod +x "$RDIR/restore.sh"; [ -f "$RDIR/compose.yaml" ] || { echo x > "$RDIR/compose.yaml"; echo "VDCM_MON_TAG=x" > "$RDIR/.env"; }; }

ORIG_PATH="$PATH"
CURRENT=""
run_test() { CURRENT="$1"; if [ -n "$FILTER" ] && [[ "$1" != *"$FILTER"* ]]; then return; fi; echo "- $1"; "$1"; }

# ------------------------------------------------------------------------------------------------------ syntax / static
t_static_syntax() {
  new_sandbox static
  check "bash -n deploy-remote.sh" bash -n "$DEPLOY"
  check "bash -n restore.sh" bash -n "$REPO/deploy/restore.sh"
  check "bash -n run.sh" bash -n "$HERE/run.sh"
  check "sh -n backup.sh" sh -n "$BACKUP_SH"
  if command -v dash >/dev/null; then check "dash -n backup.sh" dash -n "$BACKUP_SH"; fi
  if command -v shellcheck >/dev/null; then
    check "shellcheck deploy-remote.sh" shellcheck -S warning "$DEPLOY"
    check "shellcheck restore.sh" shellcheck -S warning "$REPO/deploy/restore.sh"
    check "shellcheck backup.sh" shellcheck -S warning -s sh "$BACKUP_SH"
  else echo "  (shellcheck not installed: skipped)"; fi
}

t_static_compose() {
  new_sandbox compose
  if ! command -v ruby >/dev/null; then echo "  (ruby not installed: compose checks skipped)"; return; fi
  cat > "$SB/check.rb" <<'RUBY'
require 'yaml'
y = YAML.load_file(ARGV[0])
s = y['services']
errs = []
errs << "no backup service" unless s['backup']
b = s['backup'] || {}
errs << "backup publishes ports" if b.key?('ports') || b.key?('expose')
%w[mem_limit cpus pids_limit logging read_only cap_drop security_opt healthcheck user].each { |k| errs << "backup lacks #{k}" unless b.key?(k) }
errs << "backup log rotation missing" unless b['logging'] && b['logging']['options'] && b['logging']['options']['max-size']
errs << "backup bind mount of ./backups missing" unless (b['volumes'] || []).any? { |v| v.start_with?('./backups:/backups') }
errs << "backup scripts mount is not read-only" unless (b['volumes'] || []).any? { |v| v =~ %r{^\./backup-job:/job:ro} }
errs << "backup: the image's data volume is not covered (an unnamed volume per container)" unless (b['tmpfs'] || []).include?('/var/lib/postgresql/data')
m = s['monitor']
errs << "monitor still has a build section" if m.key?('build')
errs << "monitor lacks pull_policy: never" unless m['pull_policy'] == 'never'
s.each do |name, svc|
  (svc['ports'] || []).each { |p| errs << "#{name} publishes #{p} beyond loopback/VDCM_MON_BIND" unless p =~ /^"?(127\.0\.0\.1|\$\{VDCM_MON_BIND:-127\.0\.0\.1\}):/ || p =~ /^(127\.0\.0\.1|\$\{VDCM_MON_BIND:-127\.0\.0\.1\}):/ }
end
puts errs
exit(errs.empty? ? 0 : 1)
RUBY
  check "compose.yaml parses and the backup service and image rules hold" ruby "$SB/check.rb" "$REPO/deploy/compose/compose.yaml"
  check ".env.example documents the backup variables" has "$REPO/deploy/compose/.env.example" "BACKUP_KEEP"
}

# ------------------------------------------------------------------------------------------------------ deploy: success
t_deploy_success() {
  new_sandbox success; existing_host
  deploy "root@testhost" "$RDIR"
  local tag; tag="$(new_tag)"
  check "exit 0" test "$RC" -eq 0
  check "a tag was built" test -n "$tag"
  check "dump exists" test -s "$RDIR/backups/predeploy-$tag.dump"
  check "dump is mode 600" test "$(mode_of "$RDIR/backups/predeploy-$tag.dump")" = 600
  check "dump is a custom-format archive" has "$RDIR/backups/predeploy-$tag.dump" PGDMP
  check "no partial file left" test "$(count_files "$RDIR/backups/*.partial")" = 0
  check "config archive exists, mode 600" test "$(mode_of "$RDIR/backups/predeploy-$tag.config.tgz")" = 600
  check "config archive holds .env, secrets and tls" bash -c "tar -tzf '$RDIR/backups/predeploy-$tag.config.tgz' | grep -q '^.env\$' && tar -tzf '$RDIR/backups/predeploy-$tag.config.tgz' | grep -q 'secrets/master.key' && tar -tzf '$RDIR/backups/predeploy-$tag.config.tgz' | grep -q 'tls/ca.pem'"
  check "pre-deploy.log records the previous tag" has_re "$RDIR/backups/pre-deploy.log" "predeploy-$tag.dump new=$tag prev=20260101-000008"
  check "dump comes before the image build" before "$FAKE_STATE/calls.log" "pg_dump" "docker build"
  check "dump (events) happened, and the build call is after the dump call" before "$FAKE_STATE/calls.log" "pg_dump" "docker compose up"
  check "image built under the new tag" has "$FAKE_STATE/calls.log" "docker build -q -f Dockerfile.prebuilt -t vdcm-monitor:$tag ."
  check ".env now has the new tag" test "$(tag_in_env)" = "$tag"
  check "compose up ran with the new tag" has "$FAKE_STATE/up.log" "monitor_tag=$tag"
  check "compose.yaml was replaced after the dump" hasnt "$RDIR/compose.yaml" OLD-COMPOSE-MARKER
  check "backup-job/backup.sh and restore.sh are on the host" test -s "$RDIR/backup-job/backup.sh" -a -x "$RDIR/restore.sh"
  check "backups dir is mode 700" test "$(mode_of "$RDIR/backups")" = 700
  check "backups dir is chowned to 70:70" has "$FAKE_STATE/chown.log" "70:70"
  check "output prints the exact restore command" has "$SB/out.txt" "./restore.sh restore backups/predeploy-$tag.dump"
  check "output prints the rollback command" has "$SB/out.txt" "deploy/deploy-remote.sh --rollback 20260101-000008"
  check "output never shows the database password" hasnt "$SB/out.txt" "$SECRET_PW"
  check "output never shows the admin password" hasnt "$SB/out.txt" "$SECRET_ADMIN"
  check "output never shows the master key" hasnt "$SB/out.txt" "$SECRET_KEY"
  check "ssh log never carries a secret" hasnt "$FAKE_STATE/ssh.log" "$SECRET_PW"
  check "the backup service was restarted to read a new script" has "$FAKE_STATE/calls.log" "docker compose restart backup"
}

t_deploy_retention_default_and_custom() {
  new_sandbox retention; existing_host; mkdir -p "$RDIR/backups"
  local i
  for i in 01 02 03 04 05 06 07 08 09; do echo PGDMP > "$RDIR/backups/predeploy-20260201-0000$i.dump"; echo x > "$RDIR/backups/predeploy-20260201-0000$i.config.tgz"; done
  echo PGDMP > "$RDIR/backups/daily-20260201-020000.dump"   # another label: never touched by a predeploy prune
  deploy "root@testhost" "$RDIR"
  check "exit 0" test "$RC" -eq 0
  check "default keeps 7 pre-deploy dumps" test "$(count_files "$RDIR/backups/predeploy-*.dump")" = 7
  check "default keeps 7 config archives" test "$(count_files "$RDIR/backups/predeploy-*.config.tgz")" = 7
  check "the oldest are the ones removed" test ! -e "$RDIR/backups/predeploy-20260201-000001.dump"
  check "the new dump is kept" test -e "$RDIR/backups/predeploy-$(new_tag).dump"
  check "another label's dump is untouched" test -e "$RDIR/backups/daily-20260201-020000.dump"
  # The tag has one-second resolution and a fake deploy takes milliseconds: without a pause two deploys can share a tag
  # (and so a dump name), which makes the counts below depend on the clock. A real deploy takes minutes.
  /bin/sleep 1.1
  deploy "root@testhost" "$RDIR" --keep=3
  check "--keep=3 keeps 3" test "$(count_files "$RDIR/backups/predeploy-*.dump")" = 3
  /bin/sleep 1.1
  VDCM_MON_BACKUP_KEEP=2 deploy "root@testhost" "$RDIR"
  check "VDCM_MON_BACKUP_KEEP=2 keeps 2" test "$(count_files "$RDIR/backups/predeploy-*.dump")" = 2
  deploy "root@testhost" "$RDIR" --keep=0
  check "--keep=0 is refused" test "$RC" -eq 2
  deploy "root@testhost" "$RDIR" --keep=abc
  check "--keep=abc is refused" test "$RC" -eq 2
}

# ------------------------------------------------------------------------------------------------------ deploy: refusals
t_deploy_dump_failure() {
  new_sandbox dumpfail; existing_host
  : > "$FAKE_STATE/calls.log"
  FAKE_PGDUMP_FAIL=1 deploy "root@testhost" "$RDIR"
  check "exit non-zero" test "$RC" -ne 0
  check "clear message" has "$SB/out.txt" "the backup before the deploy failed"
  check "says nothing was started" has "$SB/out.txt" "Nothing was started, copied or migrated"
  check "names the way out" has "$SB/out.txt" "--no-backup"
  check "no image was built" hasnt "$FAKE_STATE/calls.log" "docker build"
  check "compose up never ran" hasnt "$FAKE_STATE/calls.log" "docker compose up"
  check "no dump or partial file kept" test "$(count_files "$RDIR/backups/predeploy-*")" = 0
  check "no partial file at all" test "$(count_files "$RDIR/backups/*.partial")" = 0
  check "the host's compose.yaml is untouched" has "$RDIR/compose.yaml" OLD-COMPOSE-MARKER
  check "the tag in .env is unchanged" test "$(tag_in_env)" = 20260101-000008
  check "pre-deploy.log has no entry" test ! -e "$RDIR/backups/pre-deploy.log"
}

t_deploy_unreadable_dump() {
  new_sandbox badlist; existing_host
  FAKE_LIST_FAIL=1 deploy "root@testhost" "$RDIR"
  check "a dump that pg_restore --list rejects aborts the deploy" test "$RC" -ne 0
  check "no dump kept" test "$(count_files "$RDIR/backups/predeploy-*")" = 0
  check "nothing built" hasnt "$FAKE_STATE/calls.log" "docker build"
}

t_deploy_low_disk() {
  new_sandbox lowdisk; existing_host
  FAKE_DB_BYTES=1152921504606846976 deploy "root@testhost" "$RDIR"
  check "exit non-zero" test "$RC" -ne 0
  check "message says not enough free disk" has "$SB/out.txt" "not enough free disk"
  check "message gives the numbers" has_re "$SB/out.txt" "MiB free, [0-9]+ MiB needed"
  check "no dump taken" test "$(count_files "$RDIR/backups/predeploy-*")" = 0
  check "no pg_dump ran" hasnt "$FAKE_STATE/events" pg_dump
  check "nothing built or started" hasnt "$FAKE_STATE/calls.log" "docker build"
  check "compose.yaml untouched" has "$RDIR/compose.yaml" OLD-COMPOSE-MARKER
  # the margin option
  new_sandbox lowdisk2; existing_host
  deploy "root@testhost" "$RDIR" --min-free-mb=999999999999
  check "--min-free-mb above the free disk refuses" test "$RC" -ne 0
  check "and says why" has "$SB/out.txt" "not enough free disk"
}

t_deploy_no_backup() {
  new_sandbox nobackup; existing_host
  deploy "root@testhost" "$RDIR" --no-backup
  check "exit 0" test "$RC" -eq 0
  check "loud warning" has "$SB/out.txt" "WARNING: --no-backup"
  check "no dump" test "$(count_files "$RDIR/backups/predeploy-*")" = 0
  check "pg_dump never ran" hasnt "$FAKE_STATE/events" pg_dump
  check "the deploy happened" test "$(tag_in_env)" = "$(new_tag)"
  new_sandbox nobackup_fail; existing_host
  FAKE_PGDUMP_FAIL=1 deploy "root@testhost" "$RDIR" --no-backup
  check "--no-backup deploys even when pg_dump would fail" test "$RC" -eq 0
}

t_deploy_first_deploy() {
  new_sandbox first
  deploy "root@testhost" "$RDIR"
  check "exit 0" test "$RC" -eq 0
  check "says there is nothing to back up" has "$SB/out.txt" "nothing to back up"
  check "no dump" test "$(count_files "$RDIR/backups/predeploy-*")" = 0
  check ".env created with a random password" has_re "$RDIR/.env" "^POSTGRES_PASSWORD=[0-9a-f]{48}$"
  check "master key and admin password created" test -s "$RDIR/secrets/master.key" -a -s "$RDIR/secrets/admin_password"
  check "backups directory exists, mode 700" test "$(mode_of "$RDIR/backups")" = 700
  check "image built and stack up" has "$FAKE_STATE/calls.log" "docker compose up -d"
  check "output does not show the generated password" bash -c "! grep -qF \"\$(grep '^POSTGRES_PASSWORD=' '$RDIR/.env' | cut -d= -f2)\" '$SB/out.txt'"
}

t_deploy_postgres_down_with_data() {
  new_sandbox pgdown; existing_host; rm -f "$FAKE_STATE/pg_running"
  deploy "root@testhost" "$RDIR"
  check "refuses: data exists but postgres is not running" test "$RC" -ne 0
  check "explains" has "$SB/out.txt" "postgres service is not running but its data volume exists"
  check "nothing built" hasnt "$FAKE_STATE/calls.log" "docker build"
}

t_deploy_not_ready() {
  new_sandbox notready; existing_host
  FAKE_NOT_READY=1 deploy "root@testhost" "$RDIR"
  check "exit 1 when /readyz never answers" test "$RC" -eq 1
  check "ERROR line" has "$SB/out.txt" "ERROR: /readyz did not answer ok"
  check "points to the rollback command" has "$SB/out.txt" "--rollback 20260101-000008"
  check "points to the dump" has_re "$SB/out.txt" "restore: ./restore.sh restore backups/predeploy-"
}

t_deploy_image_pruning() {
  new_sandbox prune; existing_host
  deploy "root@testhost" "$RDIR" --keep-images=3
  local tag; tag="$(new_tag)"
  check "exit 0" test "$RC" -eq 0
  check "new tag kept" grep -qx "$tag" "$FAKE_STATE/images"
  check "previous tag kept" grep -qx 20260101-000008 "$FAKE_STATE/images"
  check "third newest kept" grep -qx 20260101-000007 "$FAKE_STATE/images"
  check "older tags removed" bash -c "! grep -qx 20260101-000006 '$FAKE_STATE/images' && ! grep -qx 20260101-000001 '$FAKE_STATE/images'"
  check "non-timestamp tag 'dev' is never pruned" grep -qx dev "$FAKE_STATE/images"
  new_sandbox prune2; existing_host
  deploy "root@testhost" "$RDIR"
  check "default keeps 5: 000004 is removed, 000005 is kept" bash -c "grep -qx 20260101-000005 '$FAKE_STATE/images' && ! grep -qx 20260101-000004 '$FAKE_STATE/images'"
}

# ------------------------------------------------------------------------------------------------------ rollback
rolled_back_setup() { new_sandbox "$1"; existing_host; deploy "root@testhost" "$RDIR"; NEWTAG="$(new_tag)"; : > "$FAKE_STATE/calls.log"; : > "$FAKE_STATE/events"; }

t_rollback_unknown_tag() {
  rolled_back_setup rb_unknown
  deploy --rollback 20250101-000000 "root@testhost" "$RDIR"
  check "refuses with exit 1" test "$RC" -eq 1
  check "says there is no such image" has "$SB/out.txt" "there is no image vdcm-monitor:20250101-000000"
  check "says it never rebuilds" has "$SB/out.txt" "never rebuilt"
  check "lists what exists" has "$SB/out.txt" "20260101-000008"
  check "no build" hasnt "$FAKE_STATE/calls.log" "docker build"
  check "no compose up" hasnt "$FAKE_STATE/calls.log" "docker compose up"
  check ".env unchanged" test "$(tag_in_env)" = "$NEWTAG"
  deploy --rollback 20250101-000000 --keep-database "root@testhost" "$RDIR"
  check "--keep-database does not bypass the tag check" test "$RC" -eq 1
  deploy --rollback 20260101-000001 "root@testhost" "$RDIR"
  check "an image that was pruned by the deploy is refused" test "$RC" -eq 1
  check "even then no build" hasnt "$FAKE_STATE/calls.log" "docker build"
}

t_rollback_bad_arguments() {
  rolled_back_setup rb_args
  deploy --rollback '../x' "root@testhost" "$RDIR"
  check "a tag with a slash is refused (exit 2)" test "$RC" -eq 2
  deploy --rollback 'a;b' "root@testhost" "$RDIR"
  check "a tag with a semicolon is refused" test "$RC" -eq 2
  deploy --rollback
  check "--rollback without a tag is refused" test "$RC" -eq 2
  deploy --restore "root@testhost" "$RDIR"
  check "--restore without --rollback is refused" test "$RC" -eq 2
  deploy --rollback 20260101-000008 --restore --keep-database "root@testhost" "$RDIR"
  check "--restore with --keep-database is refused" test "$RC" -eq 2
  deploy --rollback 20260101-000008 "root@nowhere" "$SB/host/missing"
  check "a missing install directory is refused" test "$RC" -eq 1
  deploy --rollback "$NEWTAG" --keep-database "root@testhost" "$RDIR"
  check "rolling back to the tag that already runs is refused" test "$RC" -eq 1
}

t_rollback_warns_and_prints() {
  rolled_back_setup rb_print
  deploy --rollback 20260101-000008 "root@testhost" "$RDIR"
  check "exit 2: nothing done without a choice" test "$RC" -eq 2
  check "warns that migrations only go forward" has "$SB/out.txt" "migrations only go forward"
  check "names the dump taken before that deploy" has "$SB/out.txt" "backups/predeploy-$NEWTAG.dump"
  check "prints the exact restore command" has "$SB/out.txt" "./restore.sh restore backups/predeploy-$NEWTAG.dump"
  check "says nothing was changed" has "$SB/out.txt" "Nothing was changed"
  check ".env unchanged" test "$(tag_in_env)" = "$NEWTAG"
  check "no compose up" hasnt "$FAKE_STATE/calls.log" "docker compose up"
  check "no stop" hasnt "$FAKE_STATE/events" stopped
}

t_rollback_keep_database() {
  rolled_back_setup rb_keep
  deploy --rollback 20260101-000008 --keep-database "root@testhost" "$RDIR"
  check "exit 0" test "$RC" -eq 0
  check "warning still printed" has "$SB/out.txt" "migrations only go forward"
  check ".env has the old tag" test "$(tag_in_env)" = 20260101-000008
  check "compose up --no-build" has "$FAKE_STATE/calls.log" "docker compose up -d --no-build monitor backup"
  check "the old tag is what compose started" has "$FAKE_STATE/up.log" "monitor_tag=20260101-000008"
  check "no image build" hasnt "$FAKE_STATE/calls.log" "docker build"
  check "no database restore" hasnt "$FAKE_STATE/events" "pg_restore monitor"
  check "no drop" hasnt "$FAKE_STATE/events" "dropdb monitor"
}

t_rollback_restore() {
  rolled_back_setup rb_restore
  deploy --rollback 20260101-000008 --restore "root@testhost" "$RDIR"
  check "exit 0" test "$RC" -eq 0
  check ".env has the old tag" test "$(tag_in_env)" = 20260101-000008
  check "a safety dump of the current database was taken first" test "$(count_files "$RDIR/backups/prerestore-*.dump")" = 1
  check "order: safety dump, stop, drop, restore" bash -c "ev='$FAKE_STATE/events'; a=\$(grep -n pg_dump \$ev | head -1 | cut -d: -f1); b=\$(grep -n stopped \$ev | head -1 | cut -d: -f1); c=\$(grep -n 'dropdb monitor' \$ev | head -1 | cut -d: -f1); d=\$(grep -n 'pg_restore monitor' \$ev | head -1 | cut -d: -f1); [ \$a -lt \$b ] && [ \$b -lt \$c ] && [ \$c -lt \$d ]"
  check "the restored content is the pre-deploy dump" cmp -s "$FAKE_STATE/restored.bin" "$RDIR/backups/predeploy-$NEWTAG.dump"
  check "restore comes before compose up" before "$FAKE_STATE/calls.log" "docker compose stop" "docker compose up -d --no-build"
  check "the monitor starts with the old tag" has "$FAKE_STATE/up.log" "monitor_tag=20260101-000008"
  check "no image build" hasnt "$FAKE_STATE/calls.log" "docker build"
  check "output never shows secrets" bash -c "! grep -qF '$SECRET_PW' '$SB/out.txt' && ! grep -qF '$SECRET_KEY' '$SB/out.txt'"
}

t_rollback_restore_without_dump() {
  new_sandbox rb_nodump; existing_host
  deploy "root@testhost" "$RDIR" --no-backup
  deploy --rollback 20260101-000008 --restore "root@testhost" "$RDIR"
  check "--restore with no recorded dump refuses" test "$RC" -eq 1
  check "explains" has "$SB/out.txt" "needs the recorded dump"
  check "nothing restored" hasnt "$FAKE_STATE/events" "pg_restore monitor"
  check ".env unchanged" test "$(tag_in_env)" != 20260101-000008
}

# ------------------------------------------------------------------------------------------------------ restore.sh
t_restore_tool() {
  new_sandbox restore; existing_host; install_restore
  restore dump --label manual --id t1
  check "dump works" test "$RC" -eq 0
  check "dump file written" test -s "$RDIR/backups/manual-t1.dump"
  check "dump prints the restore command" has "$SB/rout.txt" "./restore.sh restore"
  restore dump --label manual --id t1
  check "dump refuses to overwrite" test "$RC" -ne 0
  restore verify --list-only manual-t1.dump
  check "verify --list-only passes" test "$RC" -eq 0
  check "list-only reports the entry count" has "$SB/rout.txt" "2 entries"
  check "list-only makes no scratch database" hasnt "$FAKE_STATE/events" "createdb restore_verify_"
  restore verify manual-t1.dump
  check "verify passes" test "$RC" -eq 0
  check "verify restored into a scratch database" has_re "$FAKE_STATE/events" "createdb restore_verify_"
  check "and dropped it" has_re "$FAKE_STATE/events" "dropdb restore_verify_"
  check "scratch marker is gone" test "$(count_files "$FAKE_STATE/scratch.*")" = 0
  check "verify never touched the real database" bash -c "! grep -qE '^(dropdb|createdb) monitor' '$FAKE_STATE/events'"
  check "verify reports tables and schema version" has "$SB/rout.txt" "12 tables, schema version 30"
  echo "this is not a dump" > "$RDIR/backups/garbage.dump"
  restore verify garbage.dump
  check "verify rejects a file that is not a dump" test "$RC" -ne 0
  restore verify --list-only garbage.dump
  check "list-only rejects it too" test "$RC" -ne 0
  : > "$RDIR/backups/empty.dump"
  restore verify empty.dump
  check "verify rejects an empty file" test "$RC" -ne 0
  restore verify missing.dump
  check "verify rejects a missing file" test "$RC" -ne 0
  FAKE_RESTORE_FAIL=1 restore verify manual-t1.dump
  check "verify fails when the scratch restore fails" test "$RC" -ne 0
  check "and still drops the scratch database" has_re "$FAKE_STATE/events" "dropdb restore_verify_"
  rm -f "$RDIR/backups/garbage.dump" "$RDIR/backups/empty.dump"
  restore list
  check "list shows the dump" has "$SB/rout.txt" "manual-t1.dump"
}

t_restore_modes() {
  new_sandbox restore2; existing_host; install_restore
  restore dump --label manual --id t1
  : > "$FAKE_STATE/events"
  restore restore --dry-run manual-t1.dump
  check "restore --dry-run exits 0" test "$RC" -eq 0
  check "dry run prints the plan" has "$SB/rout.txt" "Plan:"
  check "dry run changes nothing" bash -c "! grep -qE 'dropdb|createdb|stopped|pg_restore' '$FAKE_STATE/events'"
  restore restore manual-t1.dump
  check "restore without --yes and without a terminal refuses" test "$RC" -ne 0
  check "and changes nothing" bash -c "! grep -qE 'dropdb|stopped' '$FAKE_STATE/events'"
  restore restore --yes manual-t1.dump
  check "restore --yes succeeds" test "$RC" -eq 0
  check "monitor and backup stopped before the drop" before "$FAKE_STATE/events" stopped "dropdb monitor"
  check "safety dump came first" before "$FAKE_STATE/events" pg_dump "dropdb monitor"
  check "a prerestore dump exists" test "$(count_files "$RDIR/backups/prerestore-*.dump")" = 1
  check "content restored" cmp -s "$FAKE_STATE/restored.bin" "$RDIR/backups/manual-t1.dump"
  check "the monitor is not started by default" hasnt "$FAKE_STATE/calls.log" "docker compose up"
  check "it prints the start command" has "$SB/rout.txt" "docker compose up -d monitor backup"
  : > "$FAKE_STATE/events"
  FAKE_PGDUMP_FAIL=1 restore restore --yes manual-t1.dump
  check "a failing safety dump aborts the restore" test "$RC" -ne 0
  check "before anything was dropped or stopped" bash -c "! grep -qE 'dropdb|stopped' '$FAKE_STATE/events'"
  check "says so" has "$SB/rout.txt" "safety dump failed"
  FAKE_PGDUMP_FAIL=1 restore restore --yes --no-safety-dump manual-t1.dump
  check "--no-safety-dump restores anyway" test "$RC" -eq 0
  FAKE_RESTORE_FAIL=1 restore restore --yes --no-safety-dump manual-t1.dump
  check "a failing pg_restore is an error" test "$RC" -ne 0
  check "and says the monitor stays stopped" has "$SB/rout.txt" "monitor stays stopped"
  restore restore --yes --start latest
  check "latest + --start works" test "$RC" -eq 0
  check "--start brings the services up" has "$FAKE_STATE/calls.log" "docker compose up -d monitor backup"
  restore restore --yes
  check "restore without a file is refused" test "$RC" -ne 0
  rm "$RDIR/compose.yaml"
  restore list
  check "restore.sh refuses to run outside an install directory" test "$RC" -ne 0
}

t_restore_low_disk() {
  new_sandbox restore3; existing_host; install_restore
  FAKE_DB_BYTES=1152921504606846976 restore dump --label manual --id big
  check "dump refuses on low disk" test "$RC" -ne 0
  check "with the numbers" has "$SB/rout.txt" "not enough free disk"
  check "no file" test ! -e "$RDIR/backups/manual-big.dump"
  restore dump --label manual --id okk --min-free-mb 999999999999
  check "--min-free-mb is honoured" test "$RC" -ne 0
}

# ------------------------------------------------------------------------------------------------------ backup.sh
run_backup_sh() { # shell, args...; env from the caller
  local sh="$1"; shift
  BACKUP_DIR="$SB/backups" PGHOST=x "$sh" "$BACKUP_SH" "$@" > "$SB/bout.txt" 2>&1; RC=$?
}
t_backup_service_script() {
  local sh
  for sh in sh dash; do
    command -v "$sh" >/dev/null || continue
    new_sandbox "backupsh_$sh"; mkdir -p "$SB/backups"
    run_backup_sh "$sh" --once
    check "[$sh] --once exits 0" test "$RC" -eq 0
    check "[$sh] a daily dump exists" test "$(count_files "$SB/backups/daily-*.dump")" = 1
    check "[$sh] mode 600" test "$(mode_of "$(ls "$SB"/backups/daily-*.dump | head -1)")" = 600
    check "[$sh] no partial left" test "$(count_files "$SB/backups/*.partial")" = 0
    check "[$sh] logged" has "$SB/bout.txt" "backup: ok: daily-"
    check "[$sh] healthcheck passes with a fresh dump" bash -c "BACKUP_DIR='$SB/backups' $sh '$BACKUP_SH' --healthcheck"
    # retention
    local i
    for i in 01 02 03 04 05 06 07 08 09; do echo PGDMP > "$SB/backups/daily-20260101-0000$i.dump"; done
    BACKUP_KEEP=3 run_backup_sh "$sh" --once
    check "[$sh] BACKUP_KEEP=3 keeps 3" test "$(count_files "$SB/backups/daily-*.dump")" = 3
    check "[$sh] the newest are kept" bash -c "ls '$SB'/backups | grep -q daily-2026[1-9]"
    check "[$sh] other files in the directory are not touched" bash -c "echo keep > '$SB/backups/predeploy-x.dump'; BACKUP_KEEP=1 BACKUP_DIR='$SB/backups' PGHOST=x $sh '$BACKUP_SH' --once >/dev/null 2>&1; test -e '$SB/backups/predeploy-x.dump'"
    # failures
    new_sandbox "backupsh_fail_$sh"; mkdir -p "$SB/backups"
    FAKE_PGDUMP_FAIL=1 run_backup_sh "$sh" --once
    check "[$sh] a failing pg_dump exits non-zero" test "$RC" -ne 0
    check "[$sh] and leaves no dump or partial" test "$(count_files "$SB/backups/*")" = 0
    check "[$sh] and logs an ERROR" has "$SB/bout.txt" "ERROR: pg_dump failed"
    : > "$FAKE_STATE/events"
    FAKE_DB_BYTES=1152921504606846976 run_backup_sh "$sh" --once
    check "[$sh] low disk: refuses" test "$RC" -ne 0
    check "[$sh] low disk: message" has "$SB/bout.txt" "not enough free disk"
    check "[$sh] low disk: no pg_dump ran" hasnt "$FAKE_STATE/events" pg_dump
    FAKE_PSQL_FAIL=1 run_backup_sh "$sh" --once
    check "[$sh] an unreachable database fails cleanly" test "$RC" -ne 0
    check "[$sh] healthcheck fails with no dump" bash -c "! BACKUP_DIR='$SB/backups' $sh '$BACKUP_SH' --healthcheck"
    check "[$sh] output never shows PGPASSWORD" bash -c "PGPASSWORD=$SECRET_PW BACKUP_DIR='$SB/backups' $sh '$BACKUP_SH' --once 2>&1 | grep -qF '$SECRET_PW' && exit 1 || exit 0"
    # configuration
    BACKUP_TIME=25:99 run_backup_sh "$sh" --once
    check "[$sh] a bad BACKUP_TIME is refused (exit 2)" test "$RC" -eq 2
    BACKUP_KEEP=0 run_backup_sh "$sh" --once
    check "[$sh] BACKUP_KEEP=0 is refused" test "$RC" -eq 2
    BACKUP_VM_SNAPSHOT=maybe run_backup_sh "$sh" --once
    check "[$sh] a bad BACKUP_VM_SNAPSHOT is refused" test "$RC" -eq 2
    BACKUP_DIR="$SB/nonexistent" PGHOST=x "$sh" "$BACKUP_SH" --once >/dev/null 2>&1
    check "[$sh] a missing backup directory is refused" test "$?" -eq 2
  done
}

t_backup_service_snapshots() {
  local sh=sh; command -v dash >/dev/null && sh=dash
  new_sandbox backupsnap; mkdir -p "$SB/backups"
  BACKUP_VM_SNAPSHOT=off run_backup_sh "$sh" --once
  check "snapshots are off by default: no wget call" hasnt "$FAKE_STATE/events" wget
  BACKUP_VM_SNAPSHOT=on BACKUP_VM_SNAPSHOT_KEEP=2 run_backup_sh "$sh" --once
  BACKUP_VM_SNAPSHOT=on BACKUP_VM_SNAPSHOT_KEEP=2 run_backup_sh "$sh" --once
  BACKUP_VM_SNAPSHOT=on BACKUP_VM_SNAPSHOT_KEEP=2 run_backup_sh "$sh" --once
  check "three runs with keep=2 leave 2 snapshots" test "$(wc -l < "$FAKE_STATE/snaps" | tr -d ' ')" = 2
  check "the oldest one was deleted through the API" has "$FAKE_STATE/events" "deleted "
  check "the exit status stays 0" test "$RC" -eq 0
  FAKE_VM_DOWN=1 BACKUP_VM_SNAPSHOT=on run_backup_sh "$sh" --once
  check "a VictoriaMetrics failure is not fatal for the dump" test "$RC" -eq 0
  check "but it is logged" has "$SB/bout.txt" "WARNING: VictoriaMetrics snapshot failed"
}

t_backup_service_loop() {
  local sh=sh; command -v dash >/dev/null && sh=dash
  new_sandbox backuploop; mkdir -p "$SB/backups"
  # real sleep here (the instant one would spin)
  export PATH="$FAKES:$ORIG_PATH"
  BACKUP_DIR="$SB/backups" PGHOST=x BACKUP_POLL_SECONDS=1 "$sh" "$BACKUP_SH" > "$SB/bout.txt" 2>&1 &
  local pid=$! n=0
  while [ "$n" -lt 40 ] && [ "$(count_files "$SB/backups/daily-*.dump")" = 0 ]; do sleep 0.25; n=$((n + 1)); done
  check "the loop takes a first dump at start" test "$(count_files "$SB/backups/daily-*.dump")" = 1
  sleep 2.5
  check "and not a second one while the first is fresh" test "$(count_files "$SB/backups/daily-*.dump")" = 1
  kill -TERM "$pid" 2>/dev/null
  n=0; while kill -0 "$pid" 2>/dev/null && [ "$n" -lt 20 ]; do sleep 0.25; n=$((n + 1)); done
  check "SIGTERM stops it within 5 seconds" bash -c "! kill -0 $pid 2>/dev/null"
  check "it logged the start and the stop" bash -c "grep -q 'started: a dump daily at 02:30 UTC' '$SB/bout.txt' && grep -q 'stopping' '$SB/bout.txt'"
  # first start: no dump of a database without tables, then one as soon as the monitor has made them
  new_sandbox backuploop3; mkdir -p "$SB/backups"; export PATH="$FAKES:$ORIG_PATH"; touch "$SB/empty"
  FAKE_DB_EMPTY="$SB/empty" BACKUP_DIR="$SB/backups" PGHOST=x BACKUP_POLL_SECONDS=1 "$sh" "$BACKUP_SH" > "$SB/bout.txt" 2>&1 &
  pid=$!; sleep 2.5
  check "no dump of a database without tables" test "$(count_files "$SB/backups/daily-*.dump")" = 0
  rm "$SB/empty"; n=0; while [ "$n" -lt 40 ] && [ "$(count_files "$SB/backups/daily-*.dump")" = 0 ]; do sleep 0.25; n=$((n + 1)); done
  kill -TERM "$pid" 2>/dev/null; wait "$pid" 2>/dev/null
  check "and one when the tables are there" test "$(count_files "$SB/backups/daily-*.dump")" = 1
  check "the wait is logged once" test "$(grep -c 'no tables yet' "$SB/bout.txt")" = 1
  # failure: retried after BACKUP_RETRY_SECONDS, not in a tight loop
  new_sandbox backuploop2; mkdir -p "$SB/backups"; export PATH="$FAKES:$ORIG_PATH"
  FAKE_PGDUMP_FAIL=1 BACKUP_DIR="$SB/backups" PGHOST=x BACKUP_POLL_SECONDS=1 BACKUP_RETRY_SECONDS=30 "$sh" "$BACKUP_SH" > "$SB/bout.txt" 2>&1 &
  pid=$!; sleep 2.5; kill -TERM "$pid" 2>/dev/null; wait "$pid" 2>/dev/null
  check "a failed dump is logged with the retry delay" has "$SB/bout.txt" "retrying in 30 s"
  check "and attempted once in that time, not repeatedly" test "$(grep -c '^pg_dump' "$FAKE_STATE/events")" = 1
}

# ------------------------------------------------------------------------------------------------------ run
for t in t_static_syntax t_static_compose \
         t_deploy_success t_deploy_retention_default_and_custom t_deploy_dump_failure t_deploy_unreadable_dump \
         t_deploy_low_disk t_deploy_no_backup t_deploy_first_deploy t_deploy_postgres_down_with_data t_deploy_not_ready \
         t_deploy_image_pruning \
         t_rollback_unknown_tag t_rollback_bad_arguments t_rollback_warns_and_prints t_rollback_keep_database \
         t_rollback_restore t_rollback_restore_without_dump \
         t_restore_tool t_restore_modes t_restore_low_disk \
         t_backup_service_script t_backup_service_snapshots t_backup_service_loop; do
  run_test "$t"
done
echo
echo "passed: $PASS  failed: $FAIL"
if [ "$FAIL" -gt 0 ]; then printf 'FAILED: %s\n' "${FAILED[@]}"; exit 1; fi
