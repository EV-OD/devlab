#!/usr/bin/env bash
# Run as root on each server:  setup-deploy-user.sh <api|worker> "<ssh public key line>"
# Creates the notes-deploy account that can do one thing: run notes-release.
set -euo pipefail
svc=${1:-}; key=${2:-}
[[ $svc =~ ^(api|worker)$ && $key == ssh-ed25519\ * ]] || { echo "usage: $0 <api|worker> \"ssh-ed25519 AAAA...\"" >&2; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)

install -m 755 -o root -g root "$here/notes-release.sh"     /usr/local/sbin/notes-release
install -m 755 -o root -g root "$here/notes-release-ssh.sh" /usr/local/sbin/notes-release-ssh

id notes-deploy >/dev/null 2>&1 || adduser --system --group --shell /bin/bash --home /home/notes-deploy notes-deploy
install -d -m 700 -o notes-deploy -g notes-deploy /home/notes-deploy/.ssh
printf 'command="/usr/local/sbin/notes-release-ssh %s",restrict %s\n' "$svc" "$key" > /home/notes-deploy/.ssh/authorized_keys
chown notes-deploy:notes-deploy /home/notes-deploy/.ssh/authorized_keys
chmod 600 /home/notes-deploy/.ssh/authorized_keys

echo 'notes-deploy ALL=(root) NOPASSWD: /usr/local/sbin/notes-release' > /etc/sudoers.d/notes-deploy
chmod 440 /etc/sudoers.d/notes-deploy
visudo -cf /etc/sudoers.d/notes-deploy
echo "deploy user ready for service: $svc"
