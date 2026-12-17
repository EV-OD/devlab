#!/usr/bin/env bash
# Installed as /usr/local/sbin/notes-release (root). Switches one compose service
# to a new image, waits until it is healthy, and puts the old image back if not.
#   notes-release <api|worker> ghcr.io/ev-od/notes@sha256:<64 hex>
set -euo pipefail

svc=${1:-}
img=${2:-}
[[ $svc =~ ^(api|worker)$ ]] || { echo "usage: notes-release <api|worker> <image@sha256:digest>" >&2; exit 2; }
[[ $img =~ ^ghcr\.io/ev-od/notes@sha256:[0-9a-f]{64}$ ]] || { echo "refusing image reference: $img" >&2; exit 2; }

cd /opt/notes-stack

# One release at a time on this machine.
exec 9>/var/lock/notes-release.lock
flock -w 120 9 || { echo "another release is running" >&2; exit 1; }

current=$(sed -n 's/^IMAGE=//p' .env | head -1)
[[ -n $current ]] || { echo "no IMAGE= line in /opt/notes-stack/.env" >&2; exit 1; }

set_image() {
  local tmp
  tmp=$(mktemp .env.XXXXXX)
  grep -v '^IMAGE=' .env > "$tmp" || true
  echo "IMAGE=$1" >> "$tmp"
  chown --reference=.env "$tmp"
  chmod --reference=.env "$tmp"
  mv "$tmp" .env
}

# Ready = healthy (if the image has a health check) or still running, with no
# restarts, 20 seconds after start (if it has none, like the worker).
wait_ready() {
  local cid start=$SECONDS st rc hs has_hc
  cid=$(docker compose ps -q "$svc")
  [[ -n $cid ]] || return 1
  has_hc=$(docker inspect -f '{{if .State.Health}}yes{{end}}' "$cid")
  while ((SECONDS - start < 90)); do
    read -r st rc hs < <(docker inspect -f '{{.State.Status}} {{.RestartCount}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$cid")
    ((rc > 0)) && return 1
    if [[ $has_hc == yes ]]; then
      [[ $hs == healthy ]] && return 0
      [[ $hs == unhealthy ]] && return 1
    elif ((SECONDS - start >= 20)) && [[ $st == running ]]; then
      return 0
    fi
    sleep 2
  done
  return 1
}

echo "release: $svc  $current -> $img"
docker pull -q "$img" > /dev/null   # fail now, before anything is touched

set_image "$img"
if docker compose up -d --no-build --force-recreate "$svc" && wait_ready; then
  echo "release ok: $svc is running $img"
  docker image prune -af --filter "until=168h" > /dev/null || true
  exit 0
fi

echo "release FAILED: $svc did not become ready. Last log lines:" >&2
docker compose logs --tail 20 "$svc" >&2 || true
echo "rolling back to $current" >&2
set_image "$current"
docker compose up -d --no-build --force-recreate "$svc"
if wait_ready; then echo "rolled back: $svc is running $current" >&2; else echo "ROLLBACK ALSO NOT READY: look at the machine now" >&2; fi
exit 1
