#!/usr/bin/env bash
# Installed as /usr/local/sbin/notes-release-ssh. It is the forced command of the
# deploy key (see authorized_keys in setup-deploy-user.sh): whatever the client
# asked to run arrives in SSH_ORIGINAL_COMMAND and is treated as data, never run.
#   authorized_keys: command="/usr/local/sbin/notes-release-ssh api",restrict ssh-ed25519 AAAA...
set -euo pipefail
svc=${1:-}
read -r img extra <<< "${SSH_ORIGINAL_COMMAND:-}"
[[ -n ${img:-} && -z ${extra:-} ]] || { echo "send exactly one image reference" >&2; exit 2; }
exec sudo /usr/local/sbin/notes-release "$svc" "$img"
