---
id: 02
title: Give the notes API a real HTTPS address
summary: Put the notes API on a public hostname with TLS, without leaving a port open to the internet, and keep strangers out.
runs_on: amd1, cloudflare
asked_by: Dana, platform lead
minutes: 75
---

# Task 02: Give the notes API a real HTTPS address

## 1. The ticket

> The notes API from Task 01 only answers on amd1 itself. The front-end team
> needs to call it from their laptops and from a phone. Give it a proper
> `https://` address. We don't want to pay for a load balancer, and we don't
> want to hand out the server's IP address either.

Why this matters: the moment something is reachable from the internet it is also
reachable by everyone who scans the internet, and that happens within minutes.
This ticket is about getting access *and* controlling who gets it.

Done means:
- `https://notes.sevenx.com.np/health` works from your laptop, with a valid certificate.
- Port 8000 on amd1 is **not** reachable from outside.
- A browser with no login is turned away. Your own account, and a script holding a token, get in.
- It keeps working after `sudo reboot` of amd1 (don't actually reboot it unless you want to).

Prerequisite: Task 01 is finished, so `notes.service` is running on amd1 and
`curl -s localhost:8000/health` returns `{"ok": true}`.

Open a console on amd1 in the panel on the right. Command blocks below have a
**Paste into amd1** button; it types the text for you and waits for you to press Enter.

## 2. Before you touch anything

```bash
amd1$ systemctl is-active notes
amd1$ sudo ss -ltnp | grep ':8000'
amd1$ curl -4 -s https://icanhazip.com
amd1$ sudo iptables -L INPUT -n --line-numbers
amd1$ systemctl cat notes | grep -E 'HOST|PORT'
```

| Command | What it tells you |
|---|---|
| `systemctl is-active notes` | `active` if the unit is running. |
| `ss -ltnp \| grep ':8000'` | Who is listening on 8000 and on which address. You should see `127.0.0.1:8000`: loopback only, invisible from outside. (`-l` listening, `-t` TCP, `-n` numeric, `-p` process.) |
| `curl -4 -s https://icanhazip.com` | The public IPv4 address this machine appears to have from the internet. `-4` forces IPv4, `-s` hides the progress bar. Write it down as `<amd1-ip>`. |
| `iptables -L INPUT -n --line-numbers` | The firewall rules inside the machine. `-L INPUT` lists that chain, `-n` skips DNS lookups, `--line-numbers` numbers each rule. Rules are checked top to bottom and the first match wins. |
| `systemctl cat notes \| grep ...` | The environment values from Task 01: `HOST=127.0.0.1`, `PORT=8000`. |

Look at the `iptables` output. On Oracle Cloud's Ubuntu images it ends with a
rule like `REJECT all -- 0.0.0.0/0 0.0.0.0/0 reject-with icmp-host-prohibited`.
Note its line number. It becomes important in a few minutes.

## 3. Attempt 1: the obvious way

The app listens only on loopback. So: make it listen on every interface and
open port 8000.

### 3.1 Listen on all interfaces

```bash
amd1$ sudo sed -i 's/^Environment=HOST=.*/Environment=HOST=0.0.0.0/' /etc/systemd/system/notes.service
amd1$ sudo systemctl daemon-reload && sudo systemctl restart notes
amd1$ sudo ss -ltnp | grep ':8000'
```

- `sed -i 's/OLD/NEW/' FILE` edits the file in place. `^Environment=HOST=.*` matches that whole line.
- `0.0.0.0` means "all IPv4 interfaces", not just loopback.
- `daemon-reload` makes systemd re-read the unit file. `restart` applies it.
- `ss` should now show `0.0.0.0:8000`.

### 3.2 Try it from your laptop

On your **own computer** (not the console):

```bash
local$ curl -m 8 -v http://<amd1-ip>:8000/health
```

`-m 8` gives up after 8 seconds. `-v` prints the connection steps, so you can see
where it stops.

## 4. What goes wrong

### Problem A: it just hangs

The command runs until `-m 8` cuts it off: `Connection timed out after 8001 milliseconds`.
Nothing answered. No error, no refusal, just silence.

**Why.** Your machine sits inside Oracle's virtual network (a VCN). Oracle filters
traffic *before* it reaches the machine with a **security list**, and the default
only lets in SSH (port 22) and ICMP. The packet never arrives, so nothing replies.
Silence means a filter dropped it. A fast "connection refused" would mean the
machine itself answered that nothing is listening.

**Fix, in the Oracle Cloud console:** Networking → Virtual cloud networks → your VCN →
Security Lists → Default → *Add Ingress Rules*:

| Field | Value |
|---|---|
| Source CIDR | `0.0.0.0/0` (the whole internet) |
| IP Protocol | TCP |
| Destination Port Range | `8000` |

Try the `curl` again.

### Problem B: now it fails differently

```
curl: (7) Failed to connect to <amd1-ip> port 8000: No route to host
```

The message changed, so the first filter is now open and you are hitting a second one.
That "No route to host" comes from the REJECT rule you saw in `iptables`: the
machine itself replied `ICMP host prohibited`.

Look again:

```bash
amd1$ sudo iptables -L INPUT -n --line-numbers
```

The REJECT rule is the last one. Your port is not in the list. The tempting
command is:

```bash
amd1$ sudo iptables -A INPUT -p tcp --dport 8000 -j ACCEPT
```

`-A` **appends**, which puts the rule *after* the REJECT. Rules are checked top to
bottom and the first match wins, so the REJECT answers first and the ACCEPT is
never reached. Run it, then run `curl` again: still the same error. This trips up
most people the first time.

**Fix:** insert above the REJECT. If REJECT is line 6, then:

```bash
amd1$ sudo iptables -D INPUT -p tcp --dport 8000 -j ACCEPT
amd1$ sudo iptables -I INPUT 6 -p tcp --dport 8000 -j ACCEPT
```

- `-D` deletes the useless appended rule (same arguments as when it was added).
- `-I INPUT 6` inserts at position 6, pushing REJECT down. Use *your* REJECT line number.
- `-p tcp --dport 8000` matches TCP packets to port 8000. `-j ACCEPT` means let them in.

Now `curl http://<amd1-ip>:8000/health` works from your laptop. Done?

### Problem C: the rule disappears

`iptables` rules live in kernel memory. A reboot erases them. Make them stick:

```bash
amd1$ sudo apt install -y iptables-persistent
amd1$ sudo netfilter-persistent save
```

The package loads `/etc/iptables/rules.v4` at boot; `save` writes the current rules
there. (If the installer asks to save the current rules, say yes. It shows a
screen; `DEBIAN_FRONTEND=noninteractive` in front of `apt` skips it.)

### Problem D: what you actually built

Leave it open for ten minutes, then run:

```bash
amd1$ journalctl -u notes --since '10 min ago' --no-pager | grep -vE '127.0.0.1' | tail -20
```

`--since` limits the time range; `grep -v` hides loopback lines so only outside visitors remain.
You will probably see requests you never made: scanners trying `/.env`, `/admin`,
`/wp-login.php`. Also check what an outsider can do:

```bash
local$ curl -i http://<amd1-ip>:8000/notes
local$ curl -i -X POST http://<amd1-ip>:8000/notes -H 'Content-Type: application/json' -d '{"body":"anyone can write here"}'
```

Both succeed. Look at the first line of the response: `HTTP/1.0 200 OK` over
plain `http://`. Everything, including every note, crosses the internet unencrypted.
Anyone on the path can read it. Browsers will mark it "Not secure", and a page on
`https://` cannot call it at all (mixed content is blocked).

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Hangs, then "No route to host" | Two separate filters: Oracle's security list, then the machine's firewall | Every layer on the path can say no; find which one answered |
| Appended rule does nothing | Firewall rules are ordered, first match wins | Order is part of the rule |
| Rule gone after reboot | Kernel state is not saved by itself | Anything you type is temporary until persisted |
| Strangers read and write | The only access control was "can the packet arrive" | Reachability is not authorization |
| Plain `http://` | Nothing in this setup holds a certificate | TLS is a separate job someone must do |

The deeper problem: you **opened a door in your server's wall** so visitors
could come in. Each door needs its own lock, certificate and monitoring, and
every machine behind it is on the internet's radar.

A common next idea is nginx plus Let's Encrypt on the server. That fixes TLS,
but the server still needs ports 80 and 443 open to the world, its real IP is
published in DNS, a certificate renewal job has to keep working, and nginx adds
memory on a 954 MB machine. The door stays open. There is a way to have no door at all.

## 6. Attempt 2: the better way

Reverse the direction. Instead of the internet connecting *in* to your server,
your server connects *out* to Cloudflare and keeps that connection open.
Cloudflare terminates TLS at its edge and sends requests back down the connection.
This is a **Cloudflare Tunnel**, run by a small program called `cloudflared`.
The server needs no open inbound port at all.

### 6.0 Take the door out

```bash
amd1$ sudo sed -i 's/^Environment=HOST=.*/Environment=HOST=127.0.0.1/' /etc/systemd/system/notes.service
amd1$ sudo systemctl daemon-reload && sudo systemctl restart notes
amd1$ sudo iptables -D INPUT -p tcp --dport 8000 -j ACCEPT
amd1$ sudo netfilter-persistent save
```

Then remove the port-8000 ingress rule you added in the Oracle console.
From your laptop `curl -m 8 http://<amd1-ip>:8000/health` should time out again.
The attack surface is back to SSH only.

### 6.1 Install cloudflared

```bash
amd1$ sudo mkdir -p --mode=0755 /usr/share/keyrings
amd1$ curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg | sudo tee /usr/share/keyrings/cloudflare-main.gpg >/dev/null
amd1$ echo 'deb [signed-by=/usr/share/keyrings/cloudflare-main.gpg] https://pkg.cloudflare.com/cloudflared any main' | sudo tee /etc/apt/sources.list.d/cloudflared.list
amd1$ sudo apt-get update && sudo apt-get install -y cloudflared
amd1$ cloudflared --version
```

- `curl -fsSL`: `-f` fail on HTTP errors, `-s` silent, `-S` still show errors, `-L` follow redirects.
- The key goes in `/usr/share/keyrings`, and `signed-by=` ties it to *this* repository only. Without
  it, a key you added once would be trusted for every apt source.
- `tee` writes the file as root (plain `>` would run as you and fail). `>/dev/null` hides tee's echo.
- Installing from apt means updates come with the system. Later you will pass `--no-autoupdate` so the program doesn't update itself.

### 6.2 Create the tunnel (in the Cloudflare dashboard)

1. Open Cloudflare Zero Trust → Networks → Tunnels (newer dashboards call it *Connectors*).
2. *Create a tunnel* → type **Cloudflared** → name it `notes-amd1`.
3. On the install screen pick Debian, 64-bit. It shows a command ending in a long
   token: `sudo cloudflared service install eyJh...`. **Do not run that command.**
   Copy only the token (the part after `install`).

Why not run it? That command writes the token into the systemd unit file, and
`systemctl cat cloudflared` prints unit files to *any* user on the machine. A
tunnel token lets whoever holds it run your tunnel. Check later:

```bash
amd1$ systemctl cat cloudflared | head -20
```

Keep the token in a file only root can read instead.

### 6.3 Store the token safely

```bash
amd1$ sudo useradd --system --no-create-home --shell /usr/sbin/nologin cloudflared
amd1$ sudo install -d -m 700 /etc/cloudflared
amd1$ sudo install -m 600 /dev/null /etc/cloudflared/env
amd1$ read -rsp 'Tunnel token: ' TOK; echo
amd1$ printf 'TUNNEL_TOKEN=%s\n' "$TOK" | sudo tee /etc/cloudflared/env >/dev/null; unset TOK
```

- `install -d -m 700` creates the directory readable only by root. `install -m 600 /dev/null FILE` creates an empty file with mode 600 *first*, so it is never briefly world-readable.
- `read -rsp`: `-r` don't interpret backslashes, `-s` don't echo what you type, `-p` shows the prompt. Paste the token and press Enter. It never lands in your shell history.
- The token goes in as the variable `TUNNEL_TOKEN`, which `cloudflared tunnel run` reads on its own.
- `tee` keeps the mode 600 set in the step before. `unset TOK` clears it from the shell.

### 6.4 Run it as a service

Create `/etc/systemd/system/cloudflared.service`:

```ini
[Unit]
Description=Cloudflare Tunnel for the notes API
After=network-online.target
Wants=network-online.target

[Service]
User=cloudflared
EnvironmentFile=/etc/cloudflared/env
ExecStart=/usr/bin/cloudflared --no-autoupdate tunnel run
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

| Line | Meaning |
|---|---|
| `After=` / `Wants=network-online.target` | Wait until the network is up. The tunnel dials out, so without it the first start can fail at boot. |
| `User=cloudflared` | Run as the unprivileged user you just made. |
| `EnvironmentFile=` | systemd reads this file *as root* before it drops to `cloudflared`, so the service user does not need to read the file itself. |
| `--no-autoupdate` | apt owns updates. A self-updating binary fights the package manager. |
| `tunnel run` | Connect using `TUNNEL_TOKEN` from the environment. |
| `Restart=on-failure` / `RestartSec=5` | Reconnect if it dies, without a tight loop. |
| the `NoNewPrivileges` … `PrivateTmp` lines | Same hardening as `notes.service` in Task 01. |

```bash
amd1$ sudo systemctl daemon-reload
amd1$ sudo systemctl enable --now cloudflared
amd1$ journalctl -u cloudflared -n 20 --no-pager
amd1$ systemctl status cloudflared --no-pager | grep -E 'Active|Memory'
```

You want lines containing `Registered tunnel connection` (usually four, one per
edge connection) and a location code. Memory is around 25–40 MB. In the dashboard the tunnel should turn
**Healthy**.

### 6.5 Point a hostname at the app

In the tunnel's page: *Published application routes* (older name: *Public Hostname*) → *Add*:

| Field | Value |
|---|---|
| Subdomain / domain | `notes` / `sevenx.com.np` |
| Service type | `HTTP` |
| URL | `127.0.0.1:8000` |

Use `127.0.0.1`, not a public address. `cloudflared` runs on the same machine as
the app, so it connects over loopback. That is why the app can stay bound to loopback only.

Cloudflare also creates a DNS record `notes` → `<tunnel id>.cfargotunnel.com`, proxied (orange cloud).
That target can't be connected to directly; it only means "send this through that tunnel".

### 6.6 Look at what changed

```bash
local$ curl -i https://notes.sevenx.com.np/health
local$ dig +short notes.sevenx.com.np
```

The first returns `HTTP/2 200` with a valid certificate (Cloudflare's). `dig`
shows Cloudflare addresses, not your server's. Your IP is not published anywhere.

## 7. Prove it works

```bash
local$ curl -s https://notes.sevenx.com.np/health
local$ curl -m 8 -s -o /dev/null -w '%{http_code}\n' http://<amd1-ip>:8000/health
local$ nmap -Pn -p 22,80,443,8000 <amd1-ip>
```

Expected: the first prints `{"ok": true}`; the second fails (code `000`, timeout); `nmap`
(if installed) shows only 22 open. `-Pn` skips the "is the host up" ping, which Oracle blocks.

### Read the two errors you will meet

Break it on purpose and learn how each failure looks:

```bash
amd1$ sudo systemctl stop notes
local$ curl -i https://notes.sevenx.com.np/health
```

You get `502 Bad Gateway`: the tunnel is up but the app behind it isn't. In `journalctl -u cloudflared -n 5`
you will see `connection refused` to `127.0.0.1:8000`. Start it again:

```bash
amd1$ sudo systemctl start notes
amd1$ sudo systemctl stop cloudflared
local$ curl -i https://notes.sevenx.com.np/health
```

Now it is Cloudflare's error **1033**: the hostname is wired to a tunnel, but no
`cloudflared` is connected. A 502 means look at your app; a 1033 means look at the tunnel.
Start it again with `sudo systemctl start cloudflared`.

### Now keep strangers out

The URL is public: right now anyone can read and write notes. Add a login in front of it.

1. Zero Trust → Access → Applications → *Add an application* → **Self-hosted**.
2. Name `notes`, hostname `notes.sevenx.com.np`, session duration 24 hours.
3. Policy: name `me`, action **Allow**, include → *Emails* → your address.

```bash
local$ curl -i https://notes.sevenx.com.np/health
```

You now get `302 Found` with `location: https://<team>.cloudflareaccess.com/...`. A
browser sends you to a login page and emails a one-time code. Nobody without a
code reaches the app, and the request never touches amd1.

A script cannot read an email, so give it a **service token**: Access → Service Auth →
*Create service token* (copy the Client ID and Secret *now*, the secret is shown once), then add a
second policy on the application with action **Service Auth** that includes the token.

```bash
local$ curl -s https://notes.sevenx.com.np/health \
  -H "CF-Access-Client-Id: <client id>" \
  -H "CF-Access-Client-Secret: <client secret>"
```

The two headers prove the caller holds the token. Treat the secret like a password:
never commit it, and set an expiry when you create it.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The API and database still run on one 954 MB machine | A memory spike in either takes both down | 04, 07 |
| Only amd1 serves it | If amd1 or its tunnel connection drops, the site is down (error 1033) | 08 |
| `cloudflared` is installed by hand | Rebuilding the box means repeating all of this | 09 |
| The tunnel token and Access settings live in dashboards | There is no record of what you clicked | 09 |
| Python's built-in HTTP server answers the requests | Fine to learn with, but it handles one slow client badly | 04 |
| Nothing watches the tunnel or the app | You'd find out from a user | 07 |

## 9. Read more

- Cloudflare Tunnel overview: https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/
- Install cloudflared on Linux (apt repository): https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/
- Tunnel run parameters and `TUNNEL_TOKEN`: https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/configure-tunnels/cloudflared-parameters/run-parameters/
- Tunnel error codes (502, 1033 and others): https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/troubleshoot-tunnels/common-errors/
- Cloudflare Access, self-hosted applications: https://developers.cloudflare.com/cloudflare-one/applications/configure-apps/self-hosted-public-app/
- Access service tokens: https://developers.cloudflare.com/cloudflare-one/identity/service-tokens/
- `iptables` man page (rule order, `-A` vs `-I`): https://man7.org/linux/man-pages/man8/iptables.8.html
- Oracle Cloud security lists: https://docs.oracle.com/en-us/iaas/Content/Network/Concepts/securitylists.htm
- `systemd.exec` (`EnvironmentFile`, sandboxing options): https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html
- Why mixed content is blocked: https://developer.mozilla.org/en-US/docs/Web/Security/Mixed_content

## 10. Undo (return amd1 to the end of Task 01)

```bash
amd1$ sudo systemctl disable --now cloudflared
amd1$ sudo rm /etc/systemd/system/cloudflared.service && sudo systemctl daemon-reload
amd1$ sudo rm -rf /etc/cloudflared && sudo userdel cloudflared
amd1$ sudo apt-get remove -y cloudflared
```

Then in the Cloudflare dashboard delete the `notes` Access application, the service token,
the published route and the `notes-amd1` tunnel. Delete the DNS record only if it remains.
The Oracle security list and `iptables` rules were already removed in step 6.0.

Do not run this if you plan to continue to Task 03: it builds on the tunnel.
