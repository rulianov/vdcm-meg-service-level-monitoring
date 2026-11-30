#!/usr/bin/env bash
# Read-only capture of vDCM REST payloads and metrics, used as test fixtures
# and to answer the "verify on a device" items in docs/OPEN_QUESTIONS.md.
#
# It sends one login POST and then GET requests only. Nothing on the vDCM is changed.
#
# Usage:
#   VDCM_USER=guest tools/capture-vdcm.sh <ip> [rest_port] [out_dir]
# The password is read from VDCM_PASS, or prompted for if that is not set.
# Output goes to reference/captures/<ip>/ by default. Review it before sharing:
# it contains device configuration (addresses, names), but no token or password.

set -euo pipefail

host="${1:?usage: VDCM_USER=<user> $0 <ip> [rest_port] [out_dir]}"
port="${2:-8443}"
out="${3:-reference/captures/$host}"
: "${VDCM_USER:?set VDCM_USER to a read-only vDCM account}"
command -v jq >/dev/null || { echo "jq is required" >&2; exit 1; }

if [ -z "${VDCM_PASS:-}" ]; then
  read -r -s -p "Password for $VDCM_USER@$host: " VDCM_PASS
  echo
fi

base="https://$host:$port"
mkdir -p "$out"
: > "$out/_index.txt"

# Login. The body goes through stdin so the password is not in the process list.
token=$(jq -n --arg l "$VDCM_USER" --arg p "$VDCM_PASS" '{login:$l,password:$p}' |
  curl -sk -m 15 -H 'Content-Type: application/json' --data-binary @- "$base/api/authenticate" |
  jq -r '.token // empty')
[ -n "$token" ] || { echo "login failed for $VDCM_USER@$host" >&2; exit 1; }
case "$token" in
  "Bearer "*) auth="$token"; echo "token format: includes 'Bearer ' prefix" >> "$out/_index.txt" ;;
  *)          auth="Bearer $token"; echo "token format: bare (prefix added)" >> "$out/_index.txt" ;;
esac

# get <path>: save body, response headers and status for one GET request.
get() {
  local path="$1" name code
  name=$(printf '%s' "$path" | sed -e 's#^/##' -e 's#[/?&=]#_#g')
  code=$(curl -sk -m 60 -H "Authorization: $auth" -D "$out/$name.headers" \
    -o "$out/$name.json" -w '%{http_code}' "$base$path" || echo 000)
  printf '%s %s\n' "$code" "$path" | tee -a "$out/_index.txt"
}

# first_id <file> <list key>: id of the first element of a list response, or empty.
first_id() {
  jq -r --arg k "$2" '.[$k][0].id // empty' "$out/$1" 2>/dev/null || true
}

paths=(
  "/State"
  "/api/RestConfig"
  "/api/v2/AppSettings/Node/Configuration"
  "/api/v2/AppSettings/Node/Configuration/Backup"
  "/api/v2/AppSettings/Node/Configuration/Thumbnail"
  "/api/v2/AppSettings/Node/TimeSyncStatus"
  "/api/v2/AppSettings/Xgress/Configuration"
  "/api/v2/AppSettings/Xgress/Configuration/Aliases"
  "/api/v2/AppSettings/Xgress/Configuration/IpStreamCreationMode"
  "/api/v2/AppSettings/Xgress/vlan"
  "/api/v2/Node/Status?openAlarms=FromLevel"
  "/api/v2/Xgress/Status?openAlarms=FromLevel"
  "/api/v2/vMFP/Status?openAlarms=FromLevel"
  "/api/v2/Proxies/Status"
  "/api/v2/license/status"
  "/api/v2/AlarmSettings/Node"
  "/api/v2/AlarmSettings/Xgress"
  "/api/v2/AlarmSettings/vMFP"
  "/api/v2/AlarmHistory?type=open"
  "/api/v2/AlarmHistory?count=50&sort=newest_first"
  "/api/v2/AlarmHistory?count=2"
  "/api/v2/AlarmHistory?count=0"
  "/api/v2/Sources"
  "/api/v2/Sources?ids_only=true"
  "/api/v2/Sources/Backup?includeBackupTSs=true"
  "/api/v2/Sources/srtSource"
  "/api/v2/InputServices"
  "/api/v3/OutputServiceRoutings"
  "/api/v2/OutputServices/BulkAlternates"
  "/api/v2/OutputServices"
  "/api/v2/ProcessingServices/BulkAlternates"
  "/api/v2/OutputTSs"
  "/api/v2/OutputTSRoutings"
  "/api/v3/ABRServices"
  "/api/v3/ABREncodeServices"
  "/api/v2/LinearTranscodeServices"
  "/api/v2/LinearEncodeServices"
  "/api/v2/DecodeServices"
  "/api/v2/DescramblingRoutings"
  "/api/v2/Packagers"
  "/api/v2/Proxies/PackagerHA"
  "/api/v2/AppSettings/Xgress/Packager"
  "/api/v2/AppSettings/Node/LLOriginServer"
  "/api/v2/DecodeOutputs"
  "/api/v2/DecodeProcessing"
  "/api/v2/AppSettings/vMFP/Configuration"
  "/api/v2/Xgress/InputBitrates?includeTs=true"
  "/api/v2/Xgress/OutputBitrates?includeTs=true"
)
for p in "${paths[@]}"; do get "$p"; done

# One per-resource sample of each kind, to see status shapes and scoped alarms.
src=$(first_id "api_v2_Sources.json" Sources)
if [ -n "$src" ]; then
  get "/api/v2/Sources/$src?full=true"
  get "/api/v2/Sources/$src/Status?openAlarms=FromLevel&includeServices=true"
  get "/api/v2/Sources/$src/Bitrates?includeServices=true"
fi
ots=$(first_id "api_v2_OutputTSs.json" OutputTSs)
if [ -n "$ots" ]; then
  get "/api/v2/OutputTSs/$ots/Status?openAlarms=FromLevel&includeServices=true"
fi
abr=$(first_id "api_v3_ABRServices.json" ABRServices)
if [ -n "$abr" ]; then
  get "/api/v3/ABRServices/$abr/Status?openAlarms=FromLevel"
  get "/api/v3/ABRServices/$abr/Bitrates?includeProfiles=true"
fi
ltc=$(first_id "api_v2_LinearTranscodeServices.json" LinearTranscodeServices)
if [ -n "$ltc" ]; then
  get "/api/v2/LinearTranscodeServices/$ltc/Status?openAlarms=FromLevel"
fi
pkg=$(first_id "api_v2_Packagers.json" Packagers)
if [ -n "$pkg" ]; then
  get "/api/v2/Packagers/$pkg?full=true"
  get "/api/v2/Packagers/$pkg/Formats"
  get "/api/v2/Packagers/$pkg/Status?openAlarms=FromLevel"
fi
dec=$(first_id "api_v2_DecodeServices.json" DecodeServices)
if [ -n "$dec" ]; then
  get "/api/v2/DecodeServices/$dec?full=true"
  get "/api/v2/DecodeServices/$dec/Status?openAlarms=FromLevel"
  get "/api/v2/DecodeServices/$dec/Alternates"
fi

# Metrics endpoints (plain HTTP, no credentials).
curl -s -m 30 "http://$host:9123/" -o "$out/metrics-9123.prom" && echo "200 :9123/" >> "$out/_index.txt"
curl -s -m 30 "http://$host:9103/metrics" -o "$out/metrics-9103.prom" && echo "200 :9103/metrics" >> "$out/_index.txt"

echo "Saved $(wc -l < "$out/_index.txt") entries to $out (see $out/_index.txt)"
