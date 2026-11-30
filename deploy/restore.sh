#!/usr/bin/env bash
# Dump, verify and restore the monitor database of a Docker Compose install. It lives next to compose.yaml on the host
# (deploy/deploy-remote.sh copies it to /opt/vdcm-monitor) and is run there, as a user that can run docker.
#
#   ./restore.sh list                          the dumps in backups/ (newest first)
#   ./restore.sh dump [options]                take a dump now, check it, keep the newest N
#   ./restore.sh verify [--list-only] FILE     prove a dump is usable, touching nothing that matters
#   ./restore.sh restore [options] FILE        replace the database with the dump
#
# FILE is a path, a name inside backups/, or "latest" (the newest dump of any kind).
#
# dump options:    --label NAME (predeploy, daily, manual; default manual)   --id ID (default: UTC time stamp)
#                  --keep N (default 7; dumps with the same label)   --min-free-mb N (default 2048)
#                  --config (also archive .env, secrets/ and tls/ as backups/LABEL-ID.config.tgz; contains secrets, never printed)
#                  --prev TAG (note the image tag that was running, in backups/pre-deploy.log; the deploy script uses it)
# verify:          checks the file with pg_restore --list, then (unless --list-only) restores it into a scratch database
#                  named restore_verify_*, counts what came back, and drops it again. The real database is never touched.
# restore options: --dry-run (check the file, print what would happen, change nothing)
#                  --yes (no question; required when there is no terminal)
#                  --no-safety-dump (do not first dump the database that is about to be replaced; not recommended)
#                  --start (start the monitor and backup service afterwards; default: print the command)
#
# restore stops the monitor and backup services, drops and re-creates the database, loads the dump (pg_restore
# --no-owner), and leaves the monitor stopped unless --start. Everything is lost that was written after the dump was
# taken. The master key is not in the dump: keep secrets/master.key (docs/OPERATIONS.md section 10).
set -euo pipefail
umask 077
cd "$(dirname "$0")"
BACKUPS=backups
TMPFILE=""
SCRATCH=""

die() { echo "restore.sh: $*" >&2; exit 1; }
note() { echo "restore.sh: $*"; }
dc() { docker compose "$@"; }
# Run a shell command line inside the postgres container; stdin passes through. POSTGRES_USER and POSTGRES_DB are
# set there by the image, so no credential is handled here.
pg_sh() { dc exec -T postgres sh -c "$1"; }
cleanup() {
  [ -z "$TMPFILE" ] || rm -f -- "$TMPFILE"
  if [ -n "$SCRATCH" ]; then
    case "$SCRATCH" in restore_verify_*) dc exec -T -e SCRATCH="$SCRATCH" postgres sh -c 'dropdb -U "$POSTGRES_USER" --force --if-exists "$SCRATCH"' >/dev/null 2>&1 || echo "restore.sh: could not drop the scratch database $SCRATCH: drop it by hand" >&2 ;; esac
  fi
}
trap cleanup EXIT

usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; }
case "${1:-}" in ""|-h|--help|help) usage; [ -n "${1:-}" ] && exit 0 || exit 2 ;; esac
[ -f compose.yaml ] && [ -f .env ] || die "run this from the install directory (compose.yaml and .env are expected next to the script)"

need_postgres() {
  [ -n "$(dc ps --status running -q postgres 2>/dev/null)" ] || die "the postgres service is not running (docker compose up -d postgres)"
}
free_kb() { df -Pk "$1" | awk 'NR==2 {print $4}'; }
db_bytes() { pg_sh 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "select pg_database_size(current_database())"' | tr -dc '0-9'; }
int_arg() { case "$2" in ''|*[!0-9]*) die "$1 needs a whole number, not '$2'" ;; esac; }

resolve_file() {
  local f="${1:-}"
  [ -n "$f" ] || die "no dump file given (see ./restore.sh list)"
  if [ "$f" = latest ]; then
    f="$(ls -1t "$BACKUPS"/*.dump 2>/dev/null | head -n 1 || true)"
    [ -n "$f" ] || die "there is no dump in $BACKUPS/"
  elif [ ! -e "$f" ] && [ -e "$BACKUPS/$f" ]; then
    f="$BACKUPS/$f"
  fi
  [ -f "$f" ] || die "no such file: $1"
  [ -s "$f" ] || die "$f is empty"
  [ -r "$f" ] || die "$f is not readable by this user"
  printf '%s\n' "$f"
}

# pg_restore --list must read the whole table of contents; the entry count is printed. Needs postgres running.
list_check() {
  local out n
  out="$(pg_sh 'pg_restore --list' < "$1")" || die "pg_restore --list rejects $1: it is not a usable custom-format dump"
  n="$(printf '%s\n' "$out" | grep -c '^[0-9][0-9]*;' || true)"
  [ "$n" -gt 0 ] || die "$1 has no entries: it is not a usable dump"
  note "pg_restore --list: $n entries in $1"
}

# Keep the newest $2 files matching the glob $1 (names carry a time stamp, so name order is age order).
prune() {
  local i=0 f
  for f in $(ls -1 $1 2>/dev/null | sort -r || true); do
    i=$((i + 1))
    [ "$i" -le "$2" ] || { rm -f -- "$f"; note "removed old $f"; }
  done
}

cmd_list() {
  [ -d "$BACKUPS" ] || die "no $BACKUPS/ directory yet"
  ls -1 "$BACKUPS" | sort -r | while read -r f; do
    printf '%s  %s\n' "$(du -h "$BACKUPS/$f" 2>/dev/null | cut -f1)" "$BACKUPS/$f"
  done
}

cmd_dump() {
  local label=manual id keep=7 minfree=2048 config=0 prev="" idgiven=0
  id="$(date -u +%Y%m%d-%H%M%S)"
  while [ $# -gt 0 ]; do
    case "$1" in
      --label) label="${2:-}"; shift 2 ;;
      --id) id="${2:-}"; idgiven=1; shift 2 ;;
      --keep) int_arg --keep "${2:-}"; keep="$2"; shift 2 ;;
      --min-free-mb) int_arg --min-free-mb "${2:-}"; minfree="$2"; shift 2 ;;
      --config) config=1; shift ;;
      --prev) prev="${2:-}"; shift 2 ;;
      *) die "dump: unknown option $1" ;;
    esac
  done
  case "$label" in ''|*[!a-z0-9]*) die "--label: lower-case letters and digits only" ;; esac
  case "$id" in ''|*[!A-Za-z0-9._-]*) die "--id: letters, digits, . _ - only" ;; esac
  case "$prev" in *[!A-Za-z0-9._-]*) die "--prev: letters, digits, . _ - only" ;; esac
  [ "$keep" -ge 1 ] || die "--keep must be at least 1"
  need_postgres
  mkdir -p "$BACKUPS"; chmod 700 "$BACKUPS"

  local size need_kb avail_kb out
  size="$(db_bytes)"
  [ -n "$size" ] || die "could not read the database size"
  # A dump is smaller than the database (indexes are not in it), so the database size is a safe upper bound; the margin
  # keeps the host from filling up right after the dump (the new image, logs, the next dump).
  need_kb=$((size / 1024 + minfree * 1024))
  avail_kb="$(free_kb "$BACKUPS")"
  if [ "$avail_kb" -lt "$need_kb" ]; then
    die "not enough free disk for a backup in $PWD/$BACKUPS: $((avail_kb / 1024)) MiB free, $((need_kb / 1024)) MiB needed (database $((size / 1048576)) MiB + $minfree MiB margin). Free space, lower --min-free-mb knowingly, or move backups/ to a larger disk."
  fi

  out="$BACKUPS/$label-$id.dump"
  if [ "$idgiven" = 0 ]; then   # two dumps in one second (a restore right after a dump): number the second
    local n=1; while [ -e "$out" ]; do n=$((n + 1)); out="$BACKUPS/$label-$id-$n.dump"; done
    [ "$n" = 1 ] || id="$id-$n"
  fi
  [ ! -e "$out" ] || die "$out exists already"
  TMPFILE="$out.partial"
  pg_sh 'exec pg_dump -U "$POSTGRES_USER" -Fc "$POSTGRES_DB"' > "$TMPFILE" || die "pg_dump failed; nothing was kept"
  [ -s "$TMPFILE" ] || die "pg_dump wrote an empty file; nothing was kept"
  list_check "$TMPFILE"
  mv -- "$TMPFILE" "$out"; TMPFILE=""
  note "dump written: $PWD/$out ($(wc -c < "$out" | tr -d ' ') bytes)"

  if [ "$config" = 1 ]; then
    local items="" p
    for p in .env secrets tls; do [ ! -e "$p" ] || items="$items $p"; done
    # shellcheck disable=SC2086  # a short list of fixed names
    tar -czf "$BACKUPS/$label-$id.config.tgz" $items
    note "configuration archive written (secrets inside, not shown): $PWD/$BACKUPS/$label-$id.config.tgz"
  fi
  if [ -n "$prev" ]; then
    printf '%s %s new=%s prev=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$(basename "$out")" "$id" "$prev" >> "$BACKUPS/pre-deploy.log"
  fi
  prune "$BACKUPS/$label-*.dump" "$keep"
  prune "$BACKUPS/$label-*.config.tgz" "$keep"
  note "restore with: cd $PWD && ./restore.sh restore $out"
}

cmd_verify() {
  local list_only=0 file=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --list-only) list_only=1; shift ;;
      -*) die "verify: unknown option $1" ;;
      *) file="$1"; shift ;;
    esac
  done
  file="$(resolve_file "$file")"
  need_postgres
  list_check "$file"
  if [ "$list_only" = 1 ]; then note "OK (list only; no scratch restore was done)"; return 0; fi

  # The scratch restore needs about the size of the database again, on the disk that holds the PostgreSQL volume.
  local root size need_kb avail_kb
  size="$(db_bytes)"
  root="$(docker info -f '{{.DockerRootDir}}' 2>/dev/null || true)"
  if [ -n "$root" ] && [ -d "$root" ] && [ -n "$size" ]; then
    need_kb=$((size / 1024 + 1048576)); avail_kb="$(free_kb "$root")"
    [ "$avail_kb" -ge "$need_kb" ] || die "not enough free disk on $root for a scratch restore: $((avail_kb / 1024)) MiB free, $((need_kb / 1024)) MiB needed. Use --list-only, or free space."
  else
    note "warning: could not check the free disk of the Docker data directory; the scratch restore needs about the size of the database"
  fi

  SCRATCH="restore_verify_$(date -u +%Y%m%d%H%M%S)_$$"
  case "$SCRATCH" in restore_verify_*) ;; *) die "internal: bad scratch name" ;; esac
  note "restoring into scratch database $SCRATCH (the real database is not touched)"
  dc exec -T -e SCRATCH="$SCRATCH" postgres sh -c 'createdb -U "$POSTGRES_USER" "$SCRATCH"' || die "could not create the scratch database"
  dc exec -T -e SCRATCH="$SCRATCH" postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$SCRATCH" --no-owner --exit-on-error' < "$file" \
    || die "restoring $file into the scratch database failed: the dump is not usable"
  local tables ver
  tables="$(dc exec -T -e SCRATCH="$SCRATCH" postgres sh -c 'psql -U "$POSTGRES_USER" -d "$SCRATCH" -Atc "select count(*) from information_schema.tables where table_schema = current_schema()"' | tr -dc '0-9')"
  ver="$(dc exec -T -e SCRATCH="$SCRATCH" postgres sh -c 'psql -U "$POSTGRES_USER" -d "$SCRATCH" -Atc "select coalesce(max(version_id), 0) from goose_db_version where is_applied"' 2>/dev/null | tr -dc '0-9' || true)"
  [ -n "$tables" ] && [ "$tables" -gt 0 ] || die "the scratch restore has no tables: the dump is not usable"
  [ -n "$ver" ] || die "the scratch restore has no migration history (goose_db_version): this is not a monitor dump"
  note "OK: $tables tables, schema version $ver. The scratch database is dropped now."
}

cmd_restore() {
  local dry=0 yes=0 safety=1 start=0 file=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --dry-run) dry=1; shift ;;
      --yes) yes=1; shift ;;
      --no-safety-dump) safety=0; shift ;;
      --start) start=1; shift ;;
      -*) die "restore: unknown option $1" ;;
      *) file="$1"; shift ;;
    esac
  done
  file="$(resolve_file "$file")"
  need_postgres
  list_check "$file"
  cat <<EOF
Plan:
  1. $([ "$safety" = 1 ] && echo "dump the current database to $BACKUPS/prerestore-<time>.dump (a way back from this restore)" || echo "NO safety dump of the current database (--no-safety-dump)")
  2. docker compose stop monitor backup
  3. drop the database and create it empty, then load $file (pg_restore --no-owner)
  4. $([ "$start" = 1 ] && echo "docker compose up -d monitor backup" || echo "leave the monitor stopped; start it with: docker compose up -d monitor backup")
Everything written to the database after that dump was taken is lost.
EOF
  if [ "$dry" = 1 ]; then note "dry run: nothing was changed"; return 0; fi
  if [ "$yes" != 1 ]; then
    [ -t 0 ] || die "no terminal to ask on: pass --yes to confirm"
    printf 'Type "restore" to replace the database: '
    read -r answer
    [ "$answer" = restore ] || die "not confirmed; nothing was changed"
  fi
  if [ "$safety" = 1 ]; then
    ( trap cleanup EXIT; cmd_dump --label prerestore ) || die "the safety dump failed, so nothing was changed. Fix that, or pass --no-safety-dump knowing that the current database will be gone."
  fi
  dc stop monitor backup
  pg_sh 'dropdb -U "$POSTGRES_USER" --force --if-exists "$POSTGRES_DB" && createdb -U "$POSTGRES_USER" "$POSTGRES_DB"' \
    || die "could not re-create the database. The monitor stays stopped."
  if ! pg_sh 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --no-owner --exit-on-error' < "$file"; then
    die "pg_restore failed: the database is only partly restored and the monitor stays stopped. Run this again, or restore the safety dump (./restore.sh restore latest)."
  fi
  note "restored from $file"
  if [ "$start" = 1 ]; then
    dc up -d monitor backup
    note "started. Check: curl -s http://127.0.0.1:8080/readyz"
  else
    note "next: docker compose up -d monitor backup   (the monitor migrates forward on start; for an older version set VDCM_MON_TAG in .env first)"
  fi
}

sub="$1"; shift
case "$sub" in
  list) cmd_list ;;
  dump) cmd_dump "$@" ;;
  verify) cmd_verify "$@" ;;
  restore) cmd_restore "$@" ;;
  *) die "unknown command $sub (list, dump, verify, restore)" ;;
esac
