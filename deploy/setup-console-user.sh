#!/usr/bin/env bash
# Run as root on every machine the website should open consoles on (amd1, amd2).
#   CONSOLE_PUBKEY="ssh-ed25519 AAAA... devlab-console" ALLOW_FROM="10.99.0.1" bash setup-console-user.sh
# Creates the user labadmin with full sudo (the consoles are for administering
# the machine) and lets only the website's key in, only from ALLOW_FROM.
# That key plus the website password are the whole security boundary: keep the
# website behind Cloudflare Access as well.
set -euo pipefail
: "${CONSOLE_PUBKEY:?}" "${ALLOW_FROM:?}"
id labadmin >/dev/null 2>&1 || useradd --create-home --shell /bin/bash labadmin
echo "labadmin ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/labadmin
chmod 440 /etc/sudoers.d/labadmin
visudo -cf /etc/sudoers.d/labadmin >/dev/null
install -d -m 700 -o labadmin -g labadmin /home/labadmin/.ssh
echo "from=\"$ALLOW_FROM\",no-agent-forwarding,no-port-forwarding,no-X11-forwarding $CONSOLE_PUBKEY" > /home/labadmin/.ssh/authorized_keys
chown labadmin:labadmin /home/labadmin/.ssh/authorized_keys
chmod 600 /home/labadmin/.ssh/authorized_keys
echo "setup-console-user: labadmin ready, key accepted only from $ALLOW_FROM"
