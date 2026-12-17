---
id: 10
title: Lock it down
summary: A customer's security questionnaire asks what protects the servers and the secrets. Find out what is actually exposed, fix the things that matter, and learn which popular fixes only make noise.
runs_on: amd1, amd2, cloudflare, github
asked_by: Dana, platform lead
minutes: 180
---

# Task 10: Lock it down

## 1. The ticket

> A prospective customer sent a security questionnaire: how do you protect SSH, how
> are secrets stored, who can get root, how quickly do you patch, what is reachable
> from the internet? Our honest answer today is "we think it's fine". Find out what is
> true, fix what matters, and give me answers I can defend. Don't spend a week on
> things that look good but change nothing.

Why this matters: security work has an easy half (add a tool, see a dashboard) and a
hard half (decide what you are protecting, from whom, and what an attacker would
actually do). This ticket is about telling those halves apart. For each change ask:
*what attack does this stop, and how would I know it worked?*

Done means:
- You can list, for both servers, what is reachable from the internet, from the private WireGuard link, and from each other, and **every item is there on purpose**.
- SSH is key-only, limited to named accounts, with no root login, no forwarding you do not use, and you proved you can still log in (and that a stranger cannot).
- The private link between the machines no longer trusts everything: only the ports the lab needs are open on it.
- Secrets in git are encrypted, a leaked secret in a commit is **stopped before it is pushed**, and you rotated one on purpose.
- You wrote one page of honest answers: what is protected, what is accepted risk, what is not done.

Prerequisites: Tasks 01–09 done or their configuration present. Console on amd1 and on amd2, plus a **second, separate SSH session** to each (you will need it as a lifeline in 6.1). If you did Task 09, make the changes through your Ansible roles; if not, make them by hand as shown.

## 2. Before you touch anything

Measure first. Run these on **both** machines and keep the output; at the end you will run them again.

```bash
amd1$ sudo sshd -T | grep -Ei '^(port|permitrootlogin|passwordauthentication|kbdinteractiveauthentication|pubkeyauthentication|maxauthtries|logingracetime|x11forwarding|allowtcpforwarding|allowagentforwarding|allowusers|clientaliveinterval) '
amd1$ ls /etc/ssh/sshd_config.d/
amd1$ sudo journalctl -u ssh --since "24 hours ago" --no-pager | grep -c 'Invalid user'
amd1$ sudo journalctl -u ssh --since "24 hours ago" --no-pager | grep 'Invalid user' | awk '{print $8}' | sort | uniq -c | sort -rn | head
amd1$ last -a | head -12
amd1$ sudo iptables -S INPUT
amd1$ sudo ss -tlnp
amd1$ getent passwd | awk -F: '$3>=1000 && $3<60000 {print $1}'
amd1$ sudo cat /etc/sudoers /etc/sudoers.d/* | grep -vE '^\s*(#|$)'
amd1$ ls -l /var/run/reboot-required 2>&1; systemctl is-active unattended-upgrades
```

| Command | What it tells you |
|---|---|
| `sshd -T` | The **effective** SSH server settings after every file is merged. Look at the defaults you never chose: forwarding of X11, TCP and agents is usually **on**, `MaxAuthTries` is 6, the login grace time is 120 seconds, and `PermitRootLogin` is `without-password` (root may log in with a key). |
| `ls /etc/ssh/sshd_config.d/` | Drop-in files. sshd reads them in alphabetical order and **the first value wins**: a file named `10-...` beats `60-cloudimg-settings.conf`. Remember it for 6.1. |
| `grep -c 'Invalid user'` | How many login attempts for accounts that do not exist, in a day. On these servers expect **hundreds**: 344 on amd1 and 457 on amd2 when this ticket was written. These are internet-wide bots. |
| the username list | What the bots guess: `admin`, `user`, `lab`, `support`, `server`. Nobody targets you: they try everyone. |
| `last -a` | Who actually logs in, and from which address. This is the evidence for which accounts and which sources are legitimate. |
| `iptables -S INPUT` | The firewall. On these servers the default policy is `DROP`, which is good, followed by explicit accepts. Read every line: you will find a blanket `-i wg0 -j ACCEPT` and, depending on history, old accepts for ports 80, 443, 8080 (amd1) and 5432 (amd2) from earlier projects, even though nothing may be listening there now. |
| `ss -tlnp` | What is **listening**, and on which address. A firewall hole is only dangerous if something listens behind it; a listener is only exposed if a hole is open. You need both views. |
| accounts and sudoers | Who can log in, and who can become root without a password. |
| `reboot-required`, `unattended-upgrades` | Whether security updates are installed automatically, and whether some of them wait for a reboot you have not done. |

## 3. Attempt 1: the popular advice

Ask a search engine "how to secure SSH" and you get three tips: move SSH to another port, install fail2ban, and turn on a firewall. Try them in that order.

### 3.1 Move SSH to port 2222

```bash
amd2$ echo 'Port 2222' | sudo tee /etc/ssh/sshd_config.d/00-port.conf
amd2$ sudo systemctl restart ssh
amd2$ sudo ss -tlnp | grep -E ':(22|2222) '
```

### 3.2 Install fail2ban

```bash
amd2$ sudo apt install -y fail2ban
amd2$ sudo systemctl enable --now fail2ban
amd2$ sudo fail2ban-client status sshd
```

`fail2ban` watches the log and, after a few failed logins from one address, adds a firewall rule that blocks that address for a while.

### 3.3 Tighten who may log in

```bash
amd2$ echo 'AllowUsers ubuntu' | sudo tee /etc/ssh/sshd_config.d/10-allow.conf
amd2$ sudo systemctl restart ssh
```

## 4. What goes wrong

### Problem A: the port change locks you out, or does nothing

From your **other** terminal, try to log in on 2222:

```bash
local$ ssh -p 2222 -o ConnectTimeout=8 ubuntu@amd2
```

It times out. Two independent reasons, and you may meet either or both:

- **The cloud firewall.** Oracle's security list allows port 22 and nothing on 2222. The packet never reaches the machine. The host's own `iptables` has the same problem: `-A INPUT -p tcp --dport 22 -j ACCEPT` does not mention 2222, and the default policy is `DROP`.
- **Socket activation.** On recent Ubuntu releases SSH can be started by `ssh.socket`, which owns the listening port and ignores `Port` in `sshd_config`. Check with `systemctl is-active ssh.socket`. If it is active, `ss -tlnp` still shows port 22 after your restart, and the port is changed by a drop-in of the **socket** unit, not by the SSH config.

And even if you fix both, what did you gain? Look at the logs after an hour on 2222: the bots find it, because a port scan takes minutes. Moving the port reduces log noise for a few days. It stops nothing: an attacker with a scanner and a stolen key walks in all the same, and the key was never the thing the port protected. Meanwhile the cost is real: every tool (CI, Ansible, the lab website's consoles, `scp`, your own muscle memory) now needs the non-standard port, and a mistake locks you out of a machine you can only reach over SSH.

Put it back:

```bash
amd2$ sudo rm /etc/ssh/sshd_config.d/00-port.conf && sudo systemctl restart ssh
amd2$ sudo ss -tlnp | grep ':22 '
```

### Problem B: fail2ban solves a problem you do not have, and creates a new one

First the numbers:

```bash
amd2$ sudo fail2ban-client status sshd
amd2$ sudo journalctl -u ssh --since "24 hours ago" --no-pager | grep -c 'Accepted'
```

Compare with section 2: hundreds of attempts a day. Now ask what they could achieve. `PasswordAuthentication` is already `no`; the server never even checks a password. Each bot's guess fails without any chance of success, whether you ban it or not. fail2ban here reduces log noise and a little CPU. It does **not** raise your security.

Its costs:

- **It bans you.** Three typos from the same address (or an automated job with an old key) get *your* address blocked. Test it: from a machine you can afford to lose access from, fail three logins deliberately. Your CI runner's address is a random GitHub datacenter address: a deploy with a wrong key bans GitHub's runner, and the next deploy fails with "connection refused", which looks like an outage.
- **It runs a Python process** and keeps its ban list in memory: tens of MB that you budgeted carefully in Task 07.
- **It adds rules to the firewall at runtime**, a second thing that changes `iptables` behind your configuration management's back.
- **It is something to keep patched.**

The fix for the noise is not a ban list; it is making each attempt cheap: shorter login window, fewer attempts, and `MaxStartups` (6.1). Remove it: `sudo apt purge -y fail2ban`.

### Problem C: `AllowUsers ubuntu` breaks everything else

```bash
local$ ssh labadmin@amd2     # or open a console from the lab website
```

`labadmin`, the account behind the lab website's consoles, is refused: `AllowUsers` is a **whitelist**, and you listed one name. So are `notes-deploy` (Task 06), and any account used by management tooling. Which accounts and sources are legitimate? You do not know by guessing: you know from `last -a` and the journal (`Accepted publickey for ...`). A whitelist written from memory breaks something at 3 a.m.; one written from evidence doesn't.

Remove the file (`sudo rm /etc/ssh/sshd_config.d/10-allow.conf; sudo systemctl restart ssh`).

### Problem D: the firewall is open where you did not intend

```bash
amd1$ sudo iptables -S INPUT | nl | head -20
amd1$ sudo ss -tlnp
```

Three things:

1. **`-A INPUT -i wg0 -j ACCEPT`.** Everything arriving from the WireGuard link is accepted on every port. Tasks 03, 07 and 08 added rules such as "accept port 9100 on `wg0` from amd2", and they were redundant: this blanket rule is earlier in the chain and already accepts everything. The private link is a **trust boundary** with no inside: if amd2 is compromised, or its WireGuard key leaks, the attacker reaches *every* service on amd1, including ones bound to `0.0.0.0` by mistake.
2. **Stale accepts** for ports that nothing uses any more (80, 443, 8080 on amd1; 5432 on amd2). They are harmless right now only because nothing listens behind them. The day something does (a test container with `-p 8080:8080`, or a database listening on all addresses), it is exposed twice over, by the firewall's old yes and by the Oracle security list if that also has an old yes.
3. Docker adds its own rules (Task 04) and is not shown by `-S INPUT`: also check `sudo iptables -t nat -S DOCKER` and `sudo ss -tlnp` for anything on `0.0.0.0`.

### Problem E: secrets are everywhere, and one is in public git

Look for secrets on the machines and in the repository. On a server (never print the values; list the files):

```bash
amd1$ sudo grep -rIlE '(PASSWORD|SECRET|TOKEN|PRIVATE KEY)' /etc /opt /var/lib/postgresql /home 2>/dev/null | head -30
amd1$ sudo find /etc /opt /home /var/lib/postgresql -type f \( -name '.pgpass' -o -name '*.env' -o -name env -o -name '*.key' \) -printf '%m %u:%g %p\n' 2>/dev/null
```

The second command prints the **mode and owner** of each secret file. You want `600` or `640` with a deliberate group, never `644`. Now your own repository, in a clone on your computer:

```bash
local$ git log --all --oneline | wc -l
local$ git log --all -p | grep -nE '(BEGIN [A-Z ]*PRIVATE KEY|AKIA[0-9A-Z]{16}|ghp_[A-Za-z0-9]{36}|xox[bap]-)' | head
local$ git ls-files | grep -E '\.(env|pem|key)$|tfstate|vault'
```

Fresh output means **a secret is already published**, and removing it from the latest commit does not un-publish it (Task 09 Problem B). Whatever you find, the rule is the same: **rotate it, then clean up**. Nothing here suggests you have a leaked secret; the point is that if you had, `git log -p` is how an attacker would find it in seconds, using tools that scan every public repository continuously.

### Problem F: a single route can bypass the login

Cloudflare Access protects `notes.sevenx.com.np` and the lab website. Imagine a well-meaning change, in the dashboard, adding a second route for the same service:

```
notes-test.sevenx.com.np  ->  http://127.0.0.1:8000
```

and forgetting that Access applications are **per hostname**: the new hostname has no Access application, so it serves the notes API to the whole internet. It's a ten-second mistake, it is silent, and nothing in the lab detects it. Also look at what you left behind in Cloudflare: **service tokens** created for testing (they last until they expire, 30 days by default) and Access policies broader than needed.

```bash
local$ curl -s -o /dev/null -w '%{http_code}\n' https://notes.sevenx.com.np/health
```

You expect **302** (redirect to the login) or 403. A `200` would mean no gate at all.

### Problem G: how much is "root"?

```bash
amd1$ sudo cat /etc/sudoers.d/* | grep -vE '^\s*(#|$)'
amd1$ getent group docker sudo
```

`labadmin` has passwordless sudo for everything (it is the account behind the browser consoles, so that every command in these tickets works). That makes the **lab website a root-level door** into both servers: its key sits in `/etc/devlab/console_ed25519`. Three things stand between an attacker and it: Cloudflare Access in front of the site, the `from=` restriction on the key (it only works from amd2/amd1's private addresses), and the fact that the site binds to loopback. It is a deliberate trade-off of a lab with browser terminals, not a bug, and the honest answer to a customer is to **say so**, not to hide it. Membership of the `docker` group is also root, as in Task 04.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Port change locks you out, no gain | Obscurity is not a control, and changes touch several layers (cloud firewall, host firewall, socket) | Ask *what attack does this stop?* |
| fail2ban catches nothing that mattered | Password login was already impossible | Fix the **exposure** (what can succeed), not the **noise** (what fails) |
| Whitelist locks out the lab | Written from memory | Decide from evidence: logs and `last` |
| Blanket `wg0` accept | "Private network" was read as "trusted network" | Private is not trusted: allow **specific ports**, from specific peers |
| Stale accepts | Rules are added in a hurry and never removed | Every rule has an owner and a reason; review the list |
| Secrets in many places | Each task added one | One **inventory** of secrets: what, where, who can read it, how to rotate |
| Bypass by a new hostname | Access is attached to hostnames, not to the service | Test from outside, on a schedule: **expect a denial** |
| Root through the console | A convenience was given maximum power | Write the threat model down; accept it knowingly or reduce it |

A short threat model for this lab, to guide the work: the realistic attackers are (1) **internet scanners**, who try default accounts and known bugs on every address; (2) **someone who steals a credential** (a leaked key or token in git, a laptop, a CI secret); (3) **a compromised service** that tries to reach everything next to it. Almost everything below is about (2) and (3): it is where "key-only SSH" already won the fight about (1).

## 6. Attempt 2: the better way

### 6.1 SSH: stronger and still reachable

**The method.** Always change SSH with a **second session open**, a **syntax check**, and a **timer that undoes the change** if you do not cancel it. A broken `sshd` config cannot take effect if you never reload it; one that is valid but wrong (a whitelist missing an account) is what the timer is for.

First build the account list from evidence (this is the part you cannot skip):

```bash
amd1$ sudo journalctl -u ssh --since "14 days ago" --no-pager | grep 'Accepted publickey' | awk '{print $9}' | sort | uniq -c
amd1$ sudo journalctl -u ssh --since "14 days ago" --no-pager | grep 'Accepted publickey' | awk '{print $9, $11}' | sort | uniq -c | sort -rn | head
```

(`$9` is the user and `$11` the address in the journal's `Accepted publickey for USER from ADDRESS` line; check the columns on your output.) That gives you the real set. Now write the drop-in. Name it `10-` so it is read **before** `60-cloudimg-settings.conf` (first value wins):

```bash
amd1$ sudo tee /etc/ssh/sshd_config.d/10-lab-hardening.conf >/dev/null <<'EOF'
# Managed by hand (or by the ansible role "ssh"): see Task 10.
PermitRootLogin no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
AuthenticationMethods publickey
MaxAuthTries 3
LoginGraceTime 20
MaxStartups 10:30:60
X11Forwarding no
AllowAgentForwarding no
AllowTcpForwarding no
ClientAliveInterval 30
ClientAliveCountMax 4
LogLevel VERBOSE
# AllowUsers: the accounts you found above, e.g.:
AllowUsers ubuntu opc labadmin notes-deploy
EOF
```

**Do not copy the `AllowUsers` line**: use the accounts your own evidence shows, including any account that tools such as management software use to log in.

| Setting | What it does and why |
|---|---|
| `PermitRootLogin no` | Even with a key, no direct root login. A person logs in as themselves and uses `sudo`: you get a record of **who**. |
| `PasswordAuthentication no`, `KbdInteractiveAuthentication no`, `AuthenticationMethods publickey` | The server never asks for a password in any form (keyboard-interactive is a second route to one). Key-only. |
| `MaxAuthTries 3` | Disconnect after three failed attempts per connection. |
| `LoginGraceTime 20` | An unauthenticated connection is dropped after 20 seconds, not 120. Bots tie up less. |
| `MaxStartups 10:30:60` | Start refusing **30 %** of new unauthenticated connections once 10 are open at once, rising to all of them at 60. A flood is cut back before it uses memory: this is the cheap, built-in version of what fail2ban does. |
| `X11Forwarding no`, `AllowAgentForwarding no`, `AllowTcpForwarding no` | Disable three features you do not use. Agent forwarding is the dangerous one: a compromised server could use your forwarded agent to log in elsewhere while you are connected. TCP forwarding lets any logged-in account use the server as a tunnel into the private network. |
| `ClientAliveInterval 30` / `CountMax 4` | Drop dead connections after about 2 minutes. |
| `LogLevel VERBOSE` | Log the **key fingerprint** used for each login: with several keys in `authorized_keys`, now you can see *which key* was used. |
| `AllowUsers` | A whitelist of accounts. |

Apply it with the safety net:

```bash
amd1$ sudo sshd -t && echo "syntax ok"
amd1$ sudo sshd -T -C user=ubuntu,host=x,addr=203.0.113.9 | grep -Ei '^(permitrootlogin|allowusers|maxauthtries|allowtcpforwarding)'
amd1$ sudo systemd-run --on-active=5min --unit=revert-sshd /bin/sh -c 'rm -f /etc/ssh/sshd_config.d/10-lab-hardening.conf; systemctl reload ssh'
amd1$ sudo systemctl reload ssh
```

- `sshd -t` checks syntax and **refuses** a broken file before you reload.
- `sshd -T -C ...` prints the effective settings **for a given connection** (`-C` gives user, host and address, which matters for `Match` blocks). Confirm the user you rely on is allowed.
- `systemd-run --on-active=5min` schedules a transient job in five minutes that deletes the file and reloads: your **dead man's switch**.
- `reload` applies the new settings to new connections without cutting the existing sessions.

Now, from a **new** terminal, prove that every legitimate way in still works: your own login, the lab website's console on both machines, `ssh notes-deploy@... <image ref>` shape (or just a CI re-run), and your management tooling. Then:

```bash
amd1$ sudo systemctl stop revert-sshd.timer
```

Cancel the timer **only after** the checks pass. If one fails, do nothing: in five minutes the change undoes itself. Prove the negative as well:

```bash
local$ ssh -o PreferredAuthentications=password -o PubkeyAuthentication=no ubuntu@amd1
local$ ssh root@amd1
```

Both must end with `Permission denied (publickey)`. Repeat for amd2. (With Task 09, put the file in an Ansible role with `validate: /usr/sbin/sshd -t -f %s` on the template: the same check, built in.)

### 6.2 The private link: from trusting to allowing

Replace the one blanket rule with the specific ones. Work out the list **from the architecture** first, not from the firewall:

| From | To | Port | Why |
|---|---|---|---|
| amd2 | amd1 | 5432/tcp | The worker (Task 03) and the standby (Task 08) |
| amd2 | amd1 | 9100/tcp, 9187/tcp | Prometheus scrapes (Task 07) |
| amd2 | amd1 | 22/tcp | The lab consoles reach amd1 over this link |
| amd1 | amd2 | 5432/tcp | Only needed after a failover (Task 08): replication from the promoted amd2 |
| amd1 | amd2 | 22/tcp | Only if you use SSH in that direction |
| both | both | 51820/udp (WireGuard's own port, on the public side) | The tunnel itself |
| both | both | ICMP | `ping` for diagnosis |

Keep `-i lo -j ACCEPT` and the `RELATED,ESTABLISHED` rule. Then replace the blanket rule. Do **not** do it at your keyboard alone: a mistake can cut the link that the consoles use. Use the same safety idea as SSH:

```bash
amd1$ sudo iptables-save | sudo tee /root/iptables.before >/dev/null
amd1$ sudo systemd-run --on-active=5min --unit=revert-fw /bin/sh -c 'iptables-restore < /root/iptables.before'
amd1$ sudo iptables -I INPUT 5 -i wg0 -s 10.99.0.1 -p tcp -m multiport --dports 22,5432,9100,9187 -j ACCEPT
amd1$ sudo iptables -I INPUT 6 -i wg0 -p icmp -j ACCEPT
amd1$ sudo iptables -D INPUT -i wg0 -j ACCEPT
```

| Command | Meaning |
|---|---|
| `iptables-save > file` | A complete snapshot of the current rules: the way back. |
| `systemd-run --on-active=5min ... iptables-restore < file` | If something breaks the link and you can no longer reach the machine, **it restores itself in five minutes**. |
| `-I INPUT 5 ...` | Insert at position 5 (check with `iptables -S INPUT | nl` that this is before the rules you want to be shadowed). |
| `-m multiport --dports 22,5432,...` | Several destination ports in one rule. `-s 10.99.0.1` limits the source to the peer. |
| `-D INPUT -i wg0 -j ACCEPT` | Delete the blanket rule by repeating its specification. |

Also delete the stale accepts: `sudo iptables -D INPUT -p tcp --dport 80 -m conntrack --ctstate NEW -j ACCEPT` and the same for 443 and 8080 on amd1; on amd2, the old `5432` accept **from anywhere**. (Add them back later, deliberately, when you have a service that needs them.) Check that Oracle's security list says the same: **the host firewall and the cloud firewall are two places that must agree**.

Prove it from the **other** machine, with the tool attackers use:

```bash
amd2$ sudo apt install -y nmap
amd2$ nmap -Pn -p 22,80,443,5432,8000,8080,9100,9187,9090 10.99.0.2
amd2$ nmap -Pn -p 5432,9090 10.99.0.2 --reason
```

Open: 22, 5432, 9100, 9187. Everything else must say `filtered` (dropped, no answer). If you see `open` on a port you did not list, a service listens where you did not expect: the work is done when you can explain every open port. Cancel the safety timer, and persist the rules, because `iptables` rules vanish at reboot:

```bash
amd1$ sudo systemctl stop revert-fw.timer
amd1$ sudo apt install -y iptables-persistent
amd1$ sudo netfilter-persistent save
amd1$ sudo cat /etc/iptables/rules.v4 | head -30
```

(`iptables-persistent` reloads `/etc/iptables/rules.v4` at boot. During the install it may ask to save the current rules: say yes after you have checked them. If you use Ansible, put the rules in the role and save through it; if a **second** tool also writes rules, as Docker does, remember that restoring a saved ruleset at boot can wipe Docker's own chains until Docker restarts.) Reboot amd2 once and run `nmap` again: the result must be the same.

### 6.3 Secrets: encrypted values in git, and a guard on the door

Ansible Vault (Task 09) encrypts a **whole file**: a change shows up in git as an unreadable blob, so reviews tell you nothing. **SOPS** encrypts only the **values** of a YAML, JSON or `.env` file, leaving the keys readable, so a pull request shows *which* secret changed. It uses `age` keys (you used `age` in Task 05).

```bash
local$ brew install sops age        # or download from the project's releases page
local$ age-keygen -o ~/.config/sops/age/keys.txt
local$ grep 'public key' ~/.config/sops/age/keys.txt
```

The file `keys.txt` is your **private** key (keep a copy in the password manager). The line printed is the **public** key: safe to share and to commit. In the repository root, `.sops.yaml` says which key encrypts which files:

```yaml
creation_rules:
  - path_regex: secrets/.*\.yaml$
    age: age1yourpublickeyhere...
```

```bash
local$ mkdir -p secrets
local$ cat > secrets/app.yaml <<'EOF'
replicator_password: change-me-then-rotate
telegram_token: not-a-real-token
EOF
local$ sops --encrypt --in-place secrets/app.yaml
local$ cat secrets/app.yaml
local$ sops secrets/app.yaml          # opens your editor on the decrypted data; saving re-encrypts
local$ sops --decrypt secrets/app.yaml | grep -c replicator
```

| Piece | Meaning |
|---|---|
| `.sops.yaml` rules | Which public keys can decrypt which paths. Add **one key per person and one per machine** that needs the secret: removing a person later is "remove their key and re-encrypt". |
| `--encrypt --in-place` | Replace the file by its encrypted form. Key names stay visible; values become `ENC[AES256_GCM,data:...]`; a MAC protects the whole file from tampering. |
| `sops file` | Decrypt to a temp buffer in your editor and re-encrypt when you save: no plaintext file on disk. |
| `--decrypt` | Print plaintext: pipe it to something, never to a file in the repository. |

Use it on a server without ever writing plaintext to git: generate an age key **for that machine** (`age-keygen -o /etc/sops/age.key`, mode 600, root), add its public key to `.sops.yaml`, re-encrypt (`sops updatekeys secrets/app.yaml`), and at deploy time decrypt on the machine into the root-only file that the service reads (for example `sops --decrypt --extract '["replicator_password"]' ...`). Ansible has a `community.sops` collection that does this for you.

Now the guard: stop secrets *before* they are pushed. Two layers:

1. **GitHub**: repository → *Settings → Code security* → enable **Secret scanning** and **Push protection**. Both are free for public repositories. A push that contains a recognised token (GitHub, AWS, Cloudflare and many others) is **rejected** with the file and line.
2. **Your computer**: a hook that scans your own commits first:

```bash
local$ brew install gitleaks pre-commit
local$ cat > .pre-commit-config.yaml <<'EOF'
repos:
  - repo: https://github.com/gitleaks/gitleaks
    rev: v8.21.2
    hooks:
      - id: gitleaks
EOF
local$ pre-commit install
local$ echo 'AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY' > leak-test.txt && git add leak-test.txt && git commit -m "test"
local$ git restore --staged leak-test.txt && rm leak-test.txt
```

The commit is **refused** and `gitleaks` names the rule and the line. (`rev` pins a version; check the project for the current one.) Neither layer is perfect, which is why the rule "if it leaked, rotate" stays.

**Rotate one for real**, to know the procedure before you need it. Pick the Telegram bot token (Task 07):

1. In `@BotFather` use `/revoke` for the bot: the old token stops working immediately.
2. Put the new token in the secrets file (`sops secrets/app.yaml`), commit the encrypted change.
3. Write it on amd2: `read -rsp 'token: ' T; printf '%s' "$T" | sudo tee /etc/alertmanager/telegram_token >/dev/null; unset T; sudo systemctl restart prometheus-alertmanager`.
4. Send a test alert (Task 07, 6.6): proof it works. Time yourself: this is your **time to rotate**, and the questionnaire will ask.

Also write the **secret inventory** as a table in the repository (names only, never values): what it is, where it lives, who can read it, how to rotate, how it expires. Many of them were created in earlier tasks: the Access service token (it expires), the R2 read/write tokens, the vault or age key, the deploy SSH key, the tunnel token, the database roles.

### 6.4 Cloudflare Access, reviewed and tested from outside

Review, with your eyes, the three things Access depends on:

- **Applications:** every hostname that reaches a service has an application, and the list matches the tunnel routes (Zero Trust → Access → Applications, against Networks → Tunnels → *Public hostname*). If you did Task 09 these are in Terraform: `terraform plan` shows a route someone added by hand.
- **Policies:** *Include* only the identities you intend (your email, the service token). **Never** a `Bypass` or `Everyone` policy unless the page is meant to be public; read each one.
- **Service tokens:** delete every token you are not using, and set expiries. The token created for testing this lab should go:

Rotation of a token you keep: create the new one first, update the consumers (the Task 07 probe, CI), then delete the old one.

The check that catches the Problem F mistake belongs in monitoring: add a second blackbox module that **expects a denial**, and alert if it does not get one.

```yaml
# add to /etc/prometheus/blackbox.yml on amd2, under modules:
  notes_must_be_gated:
    prober: http
    timeout: 10s
    http:
      method: GET
      no_follow_redirects: true
      valid_status_codes: [302, 401, 403]
```

and in `prometheus.yml` a second job, like `probe_notes` but with `module: [notes_must_be_gated]` and a list of **every public hostname** (`notes.`, `lab.`, any you add). Then a rule:

```yaml
      - alert: GateMissing
        expr: probe_success{job="probe_gated"} == 0
        for: 2m
        labels: {severity: page}
        annotations:
          summary: "{{ $labels.instance }} answers without a login: the Access gate is missing"
```

No credentials in this module: **if it ever gets a 200, the page is public**. Verify by adding a route without an application (do it deliberately, for five minutes, then remove it): the alert fires. A security control you have not seen fail is a hope.

Defence in depth: the lab website you are reading verifies the Access token itself, so a mistaken route would not open it. Your notes API does not. Decide whether to add the same check to the API (the JWT verification is about 60 lines): the cost is code in the application, the benefit is that **no single misconfiguration in Cloudflare exposes it**.

### 6.5 Who can become root

Write the answer as a table, and reduce what you can:

| Account | Where | Can do | Reason | Change? |
|---|---|---|---|---|
| `ubuntu` | both | sudo (cloud image default) | Your administration | Keep; key-only |
| `labadmin` | both | passwordless sudo, all | Browser consoles | Accepted risk (6.4, Problem G); the key is restricted by `from=` |
| `notes-deploy` | both | `sudo notes-release` only | CI deploys | Keep: this is the model to copy |
| members of `docker` | check | root-equivalent | Convenience | Remove everyone except where needed: `sudo gpasswd -d USER docker` |

For any account that needs a smaller power than "all", copy the Task 06 pattern: a **forced command** plus a **one-line sudoers rule**. The `notes-deploy` account is the example of least privilege that works.

### 6.6 Patching and the reboot you keep postponing

```bash
amd1$ sudo unattended-upgrade --dry-run -d 2>&1 | grep -E 'Allowed origins|Packages that will be upgraded|No packages' | head
amd1$ ls /var/run/reboot-required /var/run/reboot-required.pkgs 2>&1
amd1$ grep -E 'Automatic-Reboot' /etc/apt/apt.conf.d/50unattended-upgrades
```

`unattended-upgrades` installs **security** updates daily, but a new kernel only takes effect after a reboot, and `Automatic-Reboot` is off by default: the file `/var/run/reboot-required` is the machine telling you it is waiting. A reboot of the **only** database server is an outage, and this is where Task 08 pays off: **patch the standby first, then do a planned switchover** (stop writes, wait for the standby to catch up, promote it), patch the old primary, bring it back as the standby. Write down your patch routine in those terms, and add a Task 07 alert for "reboot required for more than 7 days" using the textfile collector (`test -e /var/run/reboot-required && echo 1 || echo 0`).

### 6.7 One page for the questionnaire

Write `SECURITY.md` in the repository, in plain words, with three headings. *In place*: what you verified, with the command that proves it. *Accepted risks*: each one, why, and what would change your mind (the root-level console key, the single provider). *Not done yet*: for example intrusion detection, centralised audit logs, encryption of the database volume, regular restore tests of the **secrets** as well as the data. A page that says "not done" next to a date earns more trust than one that claims everything.

## 7. Prove it works

Run the section 2 commands again on both machines, and compare. Then the outside view, from a machine that is not yours:

```bash
local$ ssh -o PreferredAuthentications=password -o PubkeyAuthentication=no ubuntu@amd1; ssh root@amd1
local$ nmap -Pn -p 1-1024,5432,8000,8080,9090,9100 amd1 amd2
amd2$ nmap -Pn -p 22,80,443,5432,8000,8080,9090,9100,9187 10.99.0.2
local$ curl -s -o /dev/null -w '%{http_code}\n' https://notes.sevenx.com.np/health https://lab.sevenx.com.np/
```

Check:

1. Password and root logins are refused; key logins from the accounts you listed work.
2. From the internet, the only open port on each server is **22** (and 51820/udp for WireGuard, which `nmap` over TCP does not show). Everything else is `filtered`.
3. From the private side, only the ports in the 6.2 table are open.
4. Both URLs answer **302/403**, not 200, without credentials.
5. A deliberate commit of a fake secret is **refused**.
6. A reboot of amd2 leaves the firewall as it was.
7. Your `SECURITY.md` has an answer to each question in the ticket.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The cloud (Oracle) security lists and network are still clicked | The host firewall is code, the layer above it is not | later |
| No intrusion detection or central audit log | If someone gets in, you may not know | later |
| SSH is open to the whole internet (22) | Key-only makes it safe, not invisible. Alternatives: only allow Cloudflare's SSH access (a tunnel with Access), or a VPN-only SSH | later |
| The WireGuard private keys are plain files | A stolen machine yields network access: protect them with filesystem permissions and rotate on rebuild | later |
| The notes API trusts anything that reaches it | The gate is Access alone (6.4) | 11 |
| Abusive traffic still reaches the origin through the tunnel | Rate limits and a WAF belong at Cloudflare's edge, where they cost you no memory | 11 |
| A breach drill has not been done | Everything above is design; only an exercise shows what you miss | 12 |

## 9. Read more

- `sshd_config` (every option above): https://man.openbsd.org/sshd_config
- OpenSSH hardening guidance (Mozilla): https://infosec.mozilla.org/guidelines/openssh
- `sshd -T` with `-C` (connection spec) and `Match`: https://man.openbsd.org/sshd#TEST_MODE and https://man.openbsd.org/sshd_config#Match
- Ubuntu's socket-activated SSH: https://documentation.ubuntu.com/server/how-to/security/openssh-server/
- `iptables` and `iptables-persistent`: https://www.netfilter.org/documentation/ and https://manpages.ubuntu.com/manpages/noble/man8/netfilter-persistent.8.html
- `nmap` port states (`open`, `closed`, `filtered`): https://nmap.org/book/man-port-scanning-basics.html
- WireGuard and firewalling: https://www.wireguard.com/quickstart/
- fail2ban (and why it fits some situations): https://github.com/fail2ban/fail2ban
- SOPS: https://github.com/getsops/sops and age: https://github.com/FiloSottile/age
- GitHub secret scanning and push protection: https://docs.github.com/code-security/secret-scanning/introduction/about-push-protection
- gitleaks and pre-commit: https://github.com/gitleaks/gitleaks and https://pre-commit.com/
- Cloudflare Access policies and service tokens: https://developers.cloudflare.com/cloudflare-one/policies/access/ and https://developers.cloudflare.com/cloudflare-one/identity/service-tokens/
- Validating the Access JWT at the origin: https://developers.cloudflare.com/cloudflare-one/identity/authorization-cookie/validating-json/
- `unattended-upgrades`: https://documentation.ubuntu.com/server/how-to/software/automatic-updates/
- `systemd-run` transient timers: https://www.freedesktop.org/software/systemd/man/latest/systemd-run.html
- Threat modelling in one page (OWASP): https://owasp.org/www-community/Threat_Modeling

## 10. Undo (return to the end of Task 09)

```bash
amd1$ sudo rm -f /etc/ssh/sshd_config.d/10-lab-hardening.conf && sudo sshd -t && sudo systemctl reload ssh
amd2$ sudo rm -f /etc/ssh/sshd_config.d/10-lab-hardening.conf && sudo sshd -t && sudo systemctl reload ssh
amd1$ sudo iptables -I INPUT 5 -i wg0 -j ACCEPT && sudo netfilter-persistent save
amd2$ sudo iptables -I INPUT 5 -i wg0 -j ACCEPT && sudo netfilter-persistent save
```

That puts SSH and the private link back to where they were (the blanket accept returns: this is **less** secure, and you should only do it if you need the old behaviour for another task). The stale accepts for 80/443/8080 and 5432 are not worth restoring. Disable the GitHub push-protection setting and remove `.pre-commit-config.yaml` only if you do not want them; both are free and harmless to keep. The Cloudflare tokens and the Telegram token you rotated stay rotated.
