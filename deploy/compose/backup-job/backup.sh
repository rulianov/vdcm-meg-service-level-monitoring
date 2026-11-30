#!/bin/sh
# The `backup` service of compose.yaml: a daily pg_dump of the monitor database into /backups (a bind mount of
# ./backups on the host), newest N kept. POSIX sh (the postgres:17-alpine image has busybox ash).
#
#   backup.sh              run forever: a dump once a day at BACKUP_TIME (UTC), and at once when there is none from the last 24 h
#   backup.sh --once       take one dump now and exit (docker compose exec backup /bin/sh /job/backup.sh --once)
#   backup.sh --healthcheck exit 0 when a dump younger than 26 h exists
#
# Environment (compose.yaml fills these in; the connection comes from the standard PG* variables):
#   BACKUP_TIME=02:30            when the daily dump is due, HH:MM UTC (a dump missed because the container was down runs when it is back)
#   BACKUP_KEEP=7                how many daily dumps to keep
#   BACKUP_MIN_FREE_MB=2048      a dump is refused unless free disk >= database size + this margin
#   BACKUP_VM_SNAPSHOT=off|on    also ask VictoriaMetrics for a snapshot (hard links inside its own volume; see deploy/README.md)
#   BACKUP_VM_SNAPSHOT_KEEP=2    snapshots to keep
# A failed dump is retried after an hour. Nothing here prints a password or the content of the database.
set -eu
umask 077

BACKUP_DIR="${BACKUP_DIR:-/backups}"
TIME="${BACKUP_TIME:-02:30}"
KEEP="${BACKUP_KEEP:-7}"
MINFREE="${BACKUP_MIN_FREE_MB:-2048}"
VM_SNAP="${BACKUP_VM_SNAPSHOT:-off}"
VM_KEEP="${BACKUP_VM_SNAPSHOT_KEEP:-2}"
VM_URL="${VM_URL:-http://victoriametrics:8428}"
RETRY_SECONDS="${BACKUP_RETRY_SECONDS:-3600}"
POLL_SECONDS="${BACKUP_POLL_SECONDS:-60}"

log() { printf '%s backup: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }
fail_config() { log "ERROR: $*"; exit 2; }

recent_dump() { find "$BACKUP_DIR" -maxdepth 1 -name 'daily-*.dump' -mmin "-$1" 2>/dev/null | head -n 1; }

if [ "${1:-}" = "--healthcheck" ]; then
  [ -n "$(recent_dump 1560)" ]
  exit $?
fi

case "$KEEP" in ''|*[!0-9]*|0) fail_config "BACKUP_KEEP must be a whole number of at least 1, not '$KEEP'" ;; esac
case "$MINFREE" in ''|*[!0-9]*) fail_config "BACKUP_MIN_FREE_MB must be a whole number, not '$MINFREE'" ;; esac
case "$VM_KEEP" in ''|*[!0-9]*|0) fail_config "BACKUP_VM_SNAPSHOT_KEEP must be a whole number of at least 1" ;; esac
case "$VM_SNAP" in on|off) ;; *) fail_config "BACKUP_VM_SNAPSHOT must be on or off, not '$VM_SNAP'" ;; esac
case "$TIME" in [0-2][0-9]:[0-5][0-9]) ;; *) fail_config "BACKUP_TIME must be HH:MM, not '$TIME'" ;; esac
[ "${TIME%:*}" -le 23 ] || fail_config "BACKUP_TIME hour must be 00-23"
[ -d "$BACKUP_DIR" ] && [ -w "$BACKUP_DIR" ] || fail_config "$BACKUP_DIR is not a writable directory (on the host: chown 70:70 backups; chmod 700 backups)"
WANT="${TIME%:*}${TIME#*:}"

# Keep the newest $KEEP daily dumps (names carry the time stamp, so name order is age order).
prune() {
  i=0
  for f in $(ls -1 "$BACKUP_DIR"/daily-*.dump 2>/dev/null | sort -r); do
    i=$((i + 1))
    if [ "$i" -gt "$KEEP" ]; then rm -f "$f"; log "removed old $(basename "$f")"; fi
  done
}

# Optional second step: a VictoriaMetrics snapshot. It is made of hard links inside the vmdata volume, so it is cheap and
# consistent, protects against a bad delete or upgrade, and does NOT protect against losing the disk. Never fatal.
vm_snapshot() {
  [ "$VM_SNAP" = on ] || return 0
  resp="$(wget -q -T 60 -O - "$VM_URL/snapshot/create" 2>/dev/null)" || { log "WARNING: VictoriaMetrics snapshot failed (is it up?)"; return 0; }
  name="$(printf '%s' "$resp" | sed -n 's/.*"snapshot":"\([^"]*\)".*/\1/p')"
  if [ -z "$name" ]; then log "WARNING: unexpected answer from the VictoriaMetrics snapshot API"; return 0; fi
  log "VictoriaMetrics snapshot $name created"
  list="$(wget -q -T 60 -O - "$VM_URL/snapshot/list" 2>/dev/null || true)"
  i=0
  for s in $(printf '%s' "$list" | grep -o '"[0-9]\{14\}-[0-9A-Fa-f]\{1,\}"' | tr -d '"' | sort -r); do
    i=$((i + 1))
    if [ "$i" -gt "$VM_KEEP" ]; then
      if wget -q -T 60 -O /dev/null "$VM_URL/snapshot/delete?snapshot=$s" 2>/dev/null; then log "VictoriaMetrics snapshot $s deleted"; else log "WARNING: could not delete VictoriaMetrics snapshot $s"; fi
    fi
  done
}

run_backup() {
  find "$BACKUP_DIR" -maxdepth 1 -name 'daily-*.partial' -mmin +60 -exec rm -f {} + 2>/dev/null || true
  size="$(psql -Atc 'select pg_database_size(current_database())' 2>/dev/null | tr -dc '0-9')" || size=""
  if [ -z "$size" ]; then log "ERROR: cannot read the database size (is postgres up, is the password right?)"; return 1; fi
  need_kb=$((size / 1024 + MINFREE * 1024))
  avail_kb="$(df -Pk "$BACKUP_DIR" | awk 'NR==2 {print $4}')"
  if [ "$avail_kb" -lt "$need_kb" ]; then
    log "ERROR: not enough free disk: $((avail_kb / 1024)) MiB free, $((need_kb / 1024)) MiB needed (database $((size / 1048576)) MiB + $MINFREE MiB margin). No dump taken."
    return 1
  fi
  out="$BACKUP_DIR/daily-$(date -u +%Y%m%d-%H%M%S).dump"
  tmp="$out.partial"
  if ! pg_dump -Fc -f "$tmp"; then rm -f "$tmp"; log "ERROR: pg_dump failed"; return 1; fi
  if [ ! -s "$tmp" ] || ! pg_restore --list "$tmp" >/dev/null 2>&1; then rm -f "$tmp"; log "ERROR: the dump is empty or unreadable and was discarded"; return 1; fi
  mv "$tmp" "$out"
  log "ok: $(basename "$out") ($(wc -c < "$out" | tr -d ' ') bytes)"
  prune
  vm_snapshot
  return 0
}

# Due when no daily dump is younger than 24 h (first start, or the container was down), or when today's slot has passed
# and there is no dump with today's date yet.
due() {
  [ -n "$(recent_dump 1440)" ] || return 0
  now="$(date -u +%H%M)"
  today="$(date -u +%Y%m%d)"
  if [ "$now" -ge "$WANT" ] && ! ls "$BACKUP_DIR"/daily-"$today"-*.dump >/dev/null 2>&1; then return 0; fi
  return 1
}

# A database the monitor has not set up yet (a first start): a dump of it would be empty and would stand in for the
# day's real one. Only a clear "no" counts; with any other answer the dump is tried as always.
not_set_up() { [ "$(psql -Atc "select to_regclass('goose_db_version') is not null" 2>/dev/null)" = f ]; }

if [ "${1:-}" = "--once" ]; then run_backup; exit $?; fi

# A stop request ends the loop at once instead of after the current sleep.
trap 'log "stopping"; exit 0' TERM INT
nap() { sleep "$1" & wait $!; }

log "started: a dump daily at $TIME UTC, newest $KEEP kept in $BACKUP_DIR, VictoriaMetrics snapshot $VM_SNAP"
# A dump cut short by a restart leaves its .partial behind; nothing else is writing here when the job starts.
find "$BACKUP_DIR" -maxdepth 1 -name 'daily-*.partial' -exec rm -f {} + 2>/dev/null || true
WAITING=""
while :; do
  if due; then
    if not_set_up; then
      [ -n "$WAITING" ] || log "the database has no tables yet (the monitor makes them at its first start): waiting"
      WAITING=1
      nap 5
      continue
    fi
    if ! run_backup; then
      log "retrying in $RETRY_SECONDS s"
      nap "$RETRY_SECONDS"
      continue
    fi
  fi
  nap "$POLL_SECONDS"
done
