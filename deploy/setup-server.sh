#!/usr/bin/env bash
# One-time setup of the machine that runs the website (amd2). Run as root:
#   DEPLOY_PUBKEY="ssh-ed25519 AAAA... github-deploy" \
#   ACCESS_TEAM=myteam ACCESS_AUD=<application aud tag> \
#   bash setup-server.sh
# Sign-in is either Cloudflare Access (ACCESS_TEAM + ACCESS_AUD, no password) or a
# password (ADMIN_HASH='$2y$12$...' from `devlab hash-password`) when neither is set.
# It creates:
#   - user devlab:    runs the website, holds the console key
#   - user labdeploy: GitHub Actions logs in as this; its key can only run devlab-deploy
#   - /etc/devlab:    env file, console key, target list, pinned host keys
# It does not start the service (there is no binary yet): the first CI deploy does.
set -euo pipefail
: "${DEPLOY_PUBKEY:?}"
if [ -z "${ACCESS_AUD:-}" ] && [ -z "${ADMIN_HASH:-}" ]; then echo "set ACCESS_TEAM+ACCESS_AUD or ADMIN_HASH" >&2; exit 2; fi
here=$(cd "$(dirname "$0")" && pwd)

id devlab >/dev/null 2>&1 || useradd --system --home-dir /var/lib/devlab --create-home --shell /usr/sbin/nologin devlab
install -d -m 750 -o root -g devlab /etc/devlab

# the deploy script and the one command the CI key may run
install -m 755 "$here/devlab-deploy.sh" /usr/local/sbin/devlab-deploy
cat > /usr/local/sbin/devlab-deploy-ssh <<'SH'
#!/bin/sh
case "$SSH_ORIGINAL_COMMAND" in
  *[!0-9a-f]*|"") echo "send a commit sha" >&2; exit 2 ;;
esac
exec sudo -n /usr/local/sbin/devlab-deploy "$SSH_ORIGINAL_COMMAND"
SH
chmod 755 /usr/local/sbin/devlab-deploy-ssh

id labdeploy >/dev/null 2>&1 || useradd --system --create-home --home-dir /var/lib/labdeploy --shell /bin/sh labdeploy
echo "labdeploy ALL=(root) NOPASSWD: /usr/local/sbin/devlab-deploy" > /etc/sudoers.d/labdeploy
chmod 440 /etc/sudoers.d/labdeploy
visudo -cf /etc/sudoers.d/labdeploy >/dev/null
install -d -m 700 -o labdeploy -g labdeploy /var/lib/labdeploy/.ssh
echo "command=\"/usr/local/sbin/devlab-deploy-ssh\",restrict $DEPLOY_PUBKEY" > /var/lib/labdeploy/.ssh/authorized_keys
chown labdeploy:labdeploy /var/lib/labdeploy/.ssh/authorized_keys
chmod 600 /var/lib/labdeploy/.ssh/authorized_keys

# the key the website uses to open consoles on the machines in targets.json
if [ ! -f /etc/devlab/console_ed25519 ]; then
  ssh-keygen -q -t ed25519 -N '' -C devlab-console -f /etc/devlab/console_ed25519
  chown devlab:devlab /etc/devlab/console_ed25519 /etc/devlab/console_ed25519.pub
  chmod 600 /etc/devlab/console_ed25519
fi

[ -f /etc/devlab/targets.json ] || install -m 640 -o root -g devlab "$here/targets.example.json" /etc/devlab/targets.json
touch /etc/devlab/known_hosts && chown root:devlab /etc/devlab/known_hosts && chmod 640 /etc/devlab/known_hosts

if [ ! -f /etc/devlab/env ]; then
  umask 027
  if [ -n "${ACCESS_AUD:-}" ]; then
    auth="LAB_AUTH=access
LAB_ACCESS_TEAM=${ACCESS_TEAM:?}
LAB_ACCESS_AUD=$ACCESS_AUD"
  else
    auth="LAB_AUTH=password
LAB_ADMIN_HASH='$ADMIN_HASH'
LAB_SESSION_SECRET=$(openssl rand -hex 32)
LAB_COOKIE_SECURE=true"
  fi
  cat > /etc/devlab/env <<ENV
LAB_ADDR=127.0.0.1:8080
$auth
LAB_TARGETS=/etc/devlab/targets.json
LAB_SSH_KEY=/etc/devlab/console_ed25519
LAB_KNOWN_HOSTS=/etc/devlab/known_hosts
LAB_MAX_CONSOLES=6
ENV
  chown root:devlab /etc/devlab/env
fi

install -m 644 "$here/devlab.service" /etc/systemd/system/devlab.service
systemctl daemon-reload
systemctl enable devlab >/dev/null 2>&1
echo "setup-server: done. Console public key (install it on each target):"
cat /etc/devlab/console_ed25519.pub
