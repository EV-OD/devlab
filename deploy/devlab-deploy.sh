#!/usr/bin/env bash
# Installs a new devlab binary on the server and restarts it.
# Installed as /usr/local/sbin/devlab-deploy by setup-server.sh. GitHub Actions
# runs it over SSH as the labdeploy user (sudo, this script only):
#   ssh labdeploy@server <commit sha> < devlab
# Reads the binary from stdin, checks it runs on this machine, swaps it in,
# restarts the service and waits for /healthz. If that fails, the previous
# binary goes back.
set -euo pipefail
sha=${1:-}
[[ $sha =~ ^[0-9a-f]{7,40}$ ]] || { echo "usage: devlab-deploy <commit sha> < devlab" >&2; exit 2; }
BIN=/usr/local/bin/devlab
NEW=$(mktemp /var/tmp/devlab.XXXXXX)
trap 'rm -f "$NEW"' EXIT

head -c 100000000 > "$NEW" # 100 MB at most
chmod 755 "$NEW"
out=$("$NEW" version 2>&1 || true)
if [[ $out != devlab\ * ]]; then
  echo "deploy: the uploaded file is not a devlab binary for this machine" >&2
  exit 1
fi

addr=$(sed -n "s/^LAB_ADDR=//p" /etc/devlab/env | head -1 | tr -d "'\"")
addr=${addr:-127.0.0.1:8080}
up() {
  for _ in $(seq 1 30); do
    curl -fsS -o /dev/null "http://${addr}/healthz" && return 0
    sleep 1
  done
  return 1
}

cp -p $BIN $BIN.prev 2>/dev/null || true
install -m 755 "$NEW" $BIN
systemctl restart devlab
if up; then
  echo "deploy: devlab is running $sha"
  exit 0
fi
echo "deploy: devlab did not come up with $sha; putting the previous binary back" >&2
journalctl -u devlab -n 20 --no-pager >&2 || true
if [ -f $BIN.prev ]; then
  install -m 755 $BIN.prev $BIN
  systemctl restart devlab
  up && echo "deploy: rolled back" >&2
fi
exit 1
