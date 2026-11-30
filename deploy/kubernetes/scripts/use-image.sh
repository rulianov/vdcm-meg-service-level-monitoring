#!/usr/bin/env bash
# Points an overlay at a monitor image that ALREADY EXISTS in a registry (nothing is built or pushed), and optionally rolls it out.
# Use it instead of step B2 of INSTALL.md when someone already built the image, or to move a running install to another tag.
#
#   deploy/kubernetes/scripts/use-image.sh --image=REGISTRY/NAME --tag=TAG --overlay=my-site [--apply]
#
#   --image=REGISTRY/NAME   the repository to take the image from, for example 123456789012.dkr.ecr.us-east-1.amazonaws.com/vdcm-monitor
#   --tag=TAG               the image tag, for example 1.0.2
#   --overlay=NAME          the overlay under deploy/kubernetes/overlays/ to edit (the shipped templates "default" and "nfs" are
#                           refused: copy one first, INSTALL.md step B3)
#   --apply                 after editing, run `kubectl apply -k` on the overlay and wait for the monitor to roll out
#   --context=NAME          kubectl context (default: the current one)
#   --skip-check            do not look for the image in the registry first
#
# What it does: (1) for an Amazon ECR address it checks with the aws CLI that the tag exists (other registries are not checked;
# a wrong tag then shows up as ImagePullBackOff, see the end of this text); (2) rewrites newName and newTag of the `vdcm-monitor`
# entry under `images:` in the overlay's kustomization.yaml, keeping a copy as kustomization.yaml.bak; (3) renders the overlay to
# prove the file is still valid (if not, the original is put back); (4) with --apply, applies it and waits.
# The cluster's nodes must be able to pull from that registry: on EKS the node role does it for ECR in the same account, elsewhere
# add an image pull secret (deploy/kubernetes/README.md, section 2).
# If the pod stays in ImagePullBackOff: kubectl -n vdcm-monitor describe pod -l app.kubernetes.io/name=vdcm-monitor
set -euo pipefail

IMAGE="" TAG="" OVERLAY="" APPLY=0 CHECK=1 CTX=()
for arg in "$@"; do
  case "$arg" in
    --image=*) IMAGE="${arg#--image=}" ;;
    --tag=*) TAG="${arg#--tag=}" ;;
    --overlay=*) OVERLAY="${arg#--overlay=}" ;;
    --apply) APPLY=1 ;;
    --skip-check) CHECK=0 ;;
    --context=*) CTX=(--context "${arg#--context=}") ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $arg (see --help)" >&2; exit 2 ;;
  esac
done
[ -n "$IMAGE" ] || { echo "--image=REGISTRY/NAME is required (see --help)" >&2; exit 2; }
[ -n "$TAG" ] || { echo "--tag=TAG is required (see --help)" >&2; exit 2; }
[ -n "$OVERLAY" ] || { echo "--overlay=NAME is required (see --help)" >&2; exit 2; }
if [[ "$IMAGE" == *" "* || "$IMAGE" == *@* || "$IMAGE" == *'"'* ]]; then echo "--image takes REGISTRY/NAME without a tag or digest" >&2; exit 2; fi
if [[ "${IMAGE##*/}" == *:* ]]; then echo "--image must not contain a tag (put it in --tag): $IMAGE" >&2; exit 2; fi
if [[ ! "$TAG" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]]; then echo "not a valid image tag: $TAG" >&2; exit 2; fi
case "$OVERLAY" in
  default|nfs) echo "the overlay \"$OVERLAY\" is a shipped template: copy it first (INSTALL.md step B3) and pass your copy" >&2; exit 2 ;;
  */*|""|.*) echo "--overlay takes a name under deploy/kubernetes/overlays/, not a path: $OVERLAY" >&2; exit 2 ;;
esac
k() { kubectl ${CTX[@]+"${CTX[@]}"} "$@"; }

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
DIR="$ROOT/deploy/kubernetes/overlays/$OVERLAY"
FILE="$DIR/kustomization.yaml"
[ -f "$FILE" ] || { echo "no overlay at $FILE" >&2; exit 1; }
grep -q '^images:' "$FILE" || { echo "$FILE has no top-level images: block; add the one from INSTALL.md step B4 first" >&2; exit 1; }

# 1. Does the tag exist? Only ECR can be asked without credentials this script does not have.
if [ "$CHECK" = 1 ] && [[ "${IMAGE%%/*}" =~ ^[0-9]+\.dkr\.ecr\.([a-z0-9-]+)\.amazonaws\.com$ ]]; then
  REGION="${BASH_REMATCH[1]}"; REPO="${IMAGE#*/}"
  if command -v aws >/dev/null; then
    if aws ecr describe-images --region "$REGION" --repository-name "$REPO" --image-ids imageTag="$TAG" >/dev/null 2>&1; then
      echo "found $IMAGE:$TAG in ECR"
    else
      echo "$IMAGE:$TAG is not in ECR (wrong tag, wrong repository, or this aws profile cannot read it). Nothing changed." >&2
      echo "Tags there: $(aws ecr describe-images --region "$REGION" --repository-name "$REPO" --query 'imageDetails[].imageTags[]' --output text 2>/dev/null | tr '\t' ' ')" >&2
      exit 1
    fi
  else
    echo "aws CLI not found: not checking that the tag exists" >&2
  fi
elif [ "$CHECK" = 1 ]; then
  echo "not an Amazon ECR address: not checking that the tag exists (a wrong tag shows up as ImagePullBackOff)"
fi

# 2. Rewrite newName/newTag of the vdcm-monitor entry only.
cp "$FILE" "$FILE.bak"
TMP="$(mktemp)"
awk -v img="$IMAGE" -v tag="$TAG" '
  /^[^ #]/ { inimages = ($0 ~ /^images:/); entry = 0 }
  inimages && /^[ ]*-[ ]+name:/ { entry = ($0 ~ /name:[ ]*"?vdcm-monitor"?[ ]*(#.*)?$/); if (entry) found = 1 }
  inimages && entry && /^[ ]+newName:/ { sub(/newName:.*/, "newName: " img); sawName = 1 }
  inimages && entry && /^[ ]+newTag:/   { sub(/newTag:.*/, "newTag: \"" tag "\""); sawTag = 1 }
  { print }
  END { if (!found || !sawName || !sawTag) exit 3 }
' "$FILE" > "$TMP" || { rm -f "$TMP" "$FILE.bak"; echo "the images: entry for vdcm-monitor in $FILE needs both newName: and newTag: lines (INSTALL.md step B4); nothing changed" >&2; exit 1; }
cat "$TMP" > "$FILE"; rm -f "$TMP"

# 3. It must still render; if not, put the original back.
if ! k kustomize "$DIR" >/dev/null 2>"$DIR/.render.err"; then
  cat "$DIR/.render.err" >&2; rm -f "$DIR/.render.err"
  cat "$FILE.bak" > "$FILE"
  echo "the overlay no longer renders; the original file is back" >&2; exit 1
fi
rm -f "$DIR/.render.err"
echo "overlay $OVERLAY now uses $IMAGE:$TAG (previous file kept as $FILE.bak)"

# 4. Roll it out.
[ "$APPLY" = 1 ] || { echo "not applied. To roll it out:  kubectl apply -k deploy/kubernetes/overlays/$OVERLAY   (or run again with --apply)"; exit 0; }
k apply -k "$DIR"
k -n vdcm-monitor rollout status deploy/vdcm-monitor --timeout=300s || {
  echo "the monitor did not become ready in 5 minutes: kubectl -n vdcm-monitor describe pod -l app.kubernetes.io/name=vdcm-monitor" >&2; exit 1; }
echo "running image: $(k -n vdcm-monitor get deploy vdcm-monitor -o jsonpath='{.spec.template.spec.containers[0].image}')"
