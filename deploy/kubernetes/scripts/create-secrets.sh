#!/usr/bin/env bash
# Creates the namespace and the Secret the monitor needs. Run it once, before the first `kubectl apply -k`.
#
#   deploy/kubernetes/scripts/create-secrets.sh [--namespace=vdcm-monitor] [--context=NAME] [--database-url=postgres://...]
#
# Makes, with random values, in the Secret `vdcm-monitor-secrets`:
#   master.key         32 random bytes: encrypts the device passwords stored in the database. KEEP A COPY OF IT, in a
#                      password manager or vault: without it every stored device password is lost (README.md, "Backup").
#   admin_password     the first administrator's password (user `admin`), used only if no user exists yet.
#   postgres-password  the password of the database user `monitor` (not needed with --database-url).
#   database-url       what the monitor connects to. Default: the PostgreSQL in this namespace. With --database-url=...,
#                      your own PostgreSQL (the base's postgres.yaml is then not needed).
# Nothing is printed. It refuses to touch an existing Secret: replacing the master key would make the stored device
# passwords unreadable. To read a value afterwards:
#   kubectl -n vdcm-monitor get secret vdcm-monitor-secrets -o jsonpath='{.data.admin_password}' | base64 -d; echo
set -euo pipefail

NS=vdcm-monitor
CTX=()
DB_URL=""
for arg in "$@"; do
  case "$arg" in
    --namespace=*) NS="${arg#--namespace=}" ;;
    --context=*) CTX=(--context "${arg#--context=}") ;;
    --database-url=*) DB_URL="${arg#--database-url=}" ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $arg (see --help)" >&2; exit 2 ;;
  esac
done
k() { kubectl ${CTX[@]+"${CTX[@]}"} "$@"; }
command -v openssl >/dev/null || { echo "openssl is required" >&2; exit 1; }

if k -n "$NS" get secret vdcm-monitor-secrets >/dev/null 2>&1; then
  echo "Secret vdcm-monitor-secrets already exists in namespace $NS: leaving it alone." >&2
  exit 0
fi
# The namespace comes from the base manifest (its Pod Security labels), applied rather than created, so that the later
# `kubectl apply -k` finds the annotation it needs and does not warn. Another name: a plain namespace.
BASE_NS="$(cd "$(dirname "$0")/.." && pwd)/base/namespace.yaml"
if ! k get namespace "$NS" >/dev/null 2>&1; then
  if [ -f "$BASE_NS" ] && grep -q "^  name: $NS\$" "$BASE_NS"; then k apply -f "$BASE_NS" >/dev/null; else k create namespace "$NS" >/dev/null; fi
fi

umask 077
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
head -c 32 /dev/urandom > "$TMP/master.key"
# 24 characters from a-zA-Z0-9: meets the default password policy and survives any shell or URL.
openssl rand -base64 48 | tr -dc 'A-Za-z0-9' | head -c 24 > "$TMP/admin_password"
if [ -z "$DB_URL" ]; then
  openssl rand -hex 24 | tr -d '\n' > "$TMP/postgres-password"
  printf 'postgres://monitor:%s@postgres:5432/monitor?sslmode=disable' "$(cat "$TMP/postgres-password")" > "$TMP/database-url"
else
  printf '%s' "$DB_URL" > "$TMP/database-url"
  printf 'unused' > "$TMP/postgres-password"
fi

k -n "$NS" create secret generic vdcm-monitor-secrets \
  --from-file=master.key="$TMP/master.key" \
  --from-file=admin_password="$TMP/admin_password" \
  --from-file=postgres-password="$TMP/postgres-password" \
  --from-file=database-url="$TMP/database-url" >/dev/null
echo "Created Secret vdcm-monitor-secrets in namespace $NS."
echo "Back up master.key now:"
echo "  kubectl -n $NS get secret vdcm-monitor-secrets -o jsonpath='{.data.master\.key}' | base64 -d > master.key"
echo "First sign-in: user admin, password:"
echo "  kubectl -n $NS get secret vdcm-monitor-secrets -o jsonpath='{.data.admin_password}' | base64 -d; echo"
