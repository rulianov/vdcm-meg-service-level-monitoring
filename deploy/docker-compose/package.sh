#!/usr/bin/env bash
# Makes the package that is copied to the Docker host: the Compose files, the scripts and the guide, in one .tar.gz. No source
# code, no binary, no secrets.
#
#   deploy/docker-compose/package.sh [--image=REGISTRY/NAME] [--tag=TAG] [--out=FILE]
#
#   --image, --tag   written into the package's .env.example, so that `./monitor.sh init` fills them in
#   --out            default: vdcm-monitor-compose.tar.gz in the current directory
#
# restore.sh and backup-job/backup.sh come from deploy/ (the same files as the lab stack: one copy to maintain).
set -euo pipefail
export COPYFILE_DISABLE=1   # macOS tar: no AppleDouble (._*) files

IMAGE="" TAG="" OUT="$PWD/vdcm-monitor-compose.tar.gz"
for arg in "$@"; do
  case "$arg" in
    --image=*) IMAGE="${arg#--image=}" ;;
    --tag=*) TAG="${arg#--tag=}" ;;
    --out=*) OUT="${arg#--out=}" ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $arg (see --help)" >&2; exit 2 ;;
  esac
done
case "${IMAGE##*/}" in *:*|*@*) echo "--image takes REGISTRY/NAME without a tag or digest (put the version in --tag)" >&2; exit 2 ;; esac
case "$IMAGE" in *[!A-Za-z0-9._/:-]*) echo "--image: not a valid image name" >&2; exit 2 ;; esac
case "$TAG" in [.-]*|*[!A-Za-z0-9._-]*) echo "--tag: not a valid tag" >&2; exit 2 ;; esac
case "$OUT" in /*) ;; *) OUT="$PWD/$OUT" ;; esac

HERE="$(cd "$(dirname "$0")" && pwd)"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
P="$STAGE/vdcm-monitor-compose"
mkdir -p "$P/options" "$P/backup-job"
cp "$HERE/compose.yaml" "$HERE/monitor.sh" "$HERE/README.md" "$P/"
cp "$HERE"/options/*.yaml "$P/options/"
cp "$HERE/../restore.sh" "$P/"
cp "$HERE/../compose/backup-job/backup.sh" "$P/backup-job/"
awk -v i="$IMAGE" -v t="$TAG" '$0 == "VDCM_MON_IMAGE=" {print $0 i; next} $0 == "VDCM_MON_TAG=" {print $0 t; next} {print}' "$HERE/.env.example" > "$P/.env.example"
chmod 755 "$P" "$P/options" "$P/backup-job" "$P/monitor.sh" "$P/restore.sh"
chmod 644 "$P"/compose.yaml "$P"/README.md "$P"/.env.example "$P"/options/*.yaml "$P/backup-job/backup.sh"
# Everything belongs to root on the host: unpacked as root, tar would keep the owner of this machine, and root runs these scripts.
if tar --version 2>/dev/null | grep -q 'GNU tar'; then OWNER=(--owner=0 --group=0 --numeric-owner); else OWNER=(--uid 0 --gid 0 --numeric-owner --no-xattrs); fi
tar -C "$STAGE" "${OWNER[@]}" -czf "$OUT" vdcm-monitor-compose
echo "wrote $OUT"
