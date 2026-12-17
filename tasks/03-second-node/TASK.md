---
id: 03
title: A worker on amd2 needs the notes database
summary: A background job on amd2 has to read and write the Postgres database on amd1, without putting the database on the internet.
runs_on: amd1, amd2
asked_by: Dana, platform lead
minutes: 90
---

# Task 03: A worker on amd2 needs the notes database

## 1. The ticket

> We want a small background job that counts the notes every ten seconds and
> records the number, so we can chart growth later. It must run on **amd2**
> (amd1 is already crowded). The database lives on **amd1**. Make that work.
> The job should be able to read notes and write its own statistics, and
> nothing else.

Why this matters: Task 01 used a Unix socket and `peer` authentication, which
only works when the app and the database are on the same machine. The moment
two machines are involved you need a network path, passwords, and rules about
who may connect from where. This is where most databases first get exposed by accident.

Done means:
- A service on amd2 inserts a row into `note_stats` every 10 seconds.
- Postgres on amd1 is **not** reachable from the internet.
- The job's database role can read `notes`, insert into `note_stats`, and do nothing else.
- The other databases on amd1 (`demo`, `manhwa`) cannot be touched by that role.

Prerequisite: Task 01 is finished (the `notes` database and `notes` role exist).
Open a console on amd1 and another on amd2. The panel on the right can hold both.

## 2. Before you touch anything

On **amd1**:

```bash
amd1$ pg_lsclusters
amd1$ sudo ss -ltnp | grep 5432
amd1$ sudo -u postgres psql -c "SELECT name, setting, source FROM pg_settings WHERE name IN ('listen_addresses','port');"
amd1$ ip -4 -o addr show wg0
amd1$ systemctl is-enabled wg-quick@wg0
amd1$ sudo grep -vE '^\s*(#|$)' /etc/postgresql/16/main/pg_hba.conf
```

On **amd2**:

```bash
amd2$ ip -4 -o addr show wg0
amd2$ ping -c3 10.99.0.2
amd2$ command -v psql || echo "no psql here"
```

| Command | What it tells you |
|---|---|
| `pg_lsclusters` | Debian/Ubuntu run Postgres as named *clusters*: version `16`, name `main`, port `5432`, status `online`. Your systemd unit is therefore `postgresql@16-main`. |
| `ss -ltnp \| grep 5432` | Where Postgres listens. Expect `127.0.0.1:5432`: loopback only, invisible to every other machine. |
| `pg_settings` query | The *effective* value and where it came from. `source` can be `default` or `configuration file`. |
| `ip -4 -o addr show wg0` | The private WireGuard address on each machine: `10.99.0.2` on amd1, `10.99.0.1` on amd2. `-4` IPv4 only, `-o` one line per address. |
| `systemctl is-enabled wg-quick@wg0` | WireGuard starts at boot (`enabled`). |
| `grep -vE '^\s*(#|$)' pg_hba.conf` | The access rules with comments and blank lines removed. `-v` inverts the match, `-E` uses extended regex. |
| `ping -c3 10.99.0.2` | Three packets over the private link. Less than a millisecond means the machines are in the same region. |

WireGuard is already set up between the two machines. Think of it as a private
cable: anything sent to `10.99.0.x` is encrypted and delivered to the other
server, and nothing else on the internet can use it. Remember that. It is the
better answer later.

## 3. Attempt 1: the obvious way

The database only listens on loopback, and amd2 can't reach loopback on amd1.
So: make Postgres listen everywhere, create a login for the worker, open the port.

### 3.1 On amd1: a table, a role, and listen everywhere

```bash
amd1$ sudo -u notes psql -d notes <<'SQL'
CREATE TABLE note_stats (
  id         serial PRIMARY KEY,
  note_count integer NOT NULL,
  taken_at   timestamptz NOT NULL DEFAULT now()
);
SQL
amd1$ sudo -u postgres psql -d notes <<'SQL'
CREATE ROLE notes_worker LOGIN PASSWORD 'worker123';
GRANT CONNECT ON DATABASE notes TO notes_worker;
GRANT USAGE ON SCHEMA public TO notes_worker;
GRANT ALL ON ALL TABLES IN SCHEMA public TO notes_worker;
ALTER SYSTEM SET listen_addresses = '*';
SQL
amd1$ sudo systemctl reload postgresql
```

- The first block runs as the OS user `notes`, so the `notes` role (the owner) creates the table.
- `CREATE ROLE ... LOGIN PASSWORD` makes a role that can log in with a password.
- `GRANT CONNECT` is needed because Task 01 removed the default connect right from `PUBLIC`.
- `GRANT USAGE ON SCHEMA` lets the role see inside `public`. `GRANT ALL ON ALL TABLES` is the quick
  way to give it rights on every table that exists now.
- `ALTER SYSTEM SET` writes `postgresql.auto.conf` in the data directory, which overrides `postgresql.conf`.
  `'*'` means every address, including the public one.
- `reload` asks Postgres to re-read its configuration without stopping. Check that it worked:

```bash
amd1$ sudo ss -ltnp | grep 5432
```

### 3.2 On amd2: install a client and try it

```bash
amd2$ sudo apt install -y postgresql-client python3-psycopg2
amd2$ psql "host=<amd1-ip> dbname=notes user=notes_worker connect_timeout=8" -c 'select 1'
```

`<amd1-ip>` is the public address from Task 02. `connect_timeout=8` stops psql
waiting forever. `python3-psycopg2` is the Python library packaged by Ubuntu:
installing it with `apt` is fine, unlike `pip` (Task 01's problem).

## 4. What goes wrong

### Problem A: nothing changed

`ss` still shows `127.0.0.1:5432`. A `reload` did not apply the new setting.

```bash
amd1$ sudo -u postgres psql -c "SELECT name, setting, pending_restart FROM pg_settings WHERE name='listen_addresses';"
```

`pending_restart` is `t`. Some settings are read once when Postgres starts
(a *postmaster* setting): the sockets are opened at startup, so only a full restart rebinds them.

```bash
amd1$ sudo systemctl restart postgresql@16-main
amd1$ sudo ss -ltnp | grep 5432
```

It now shows `0.0.0.0:5432`. But think about what you just did: a restart drops
**every connection to every database on this server**, including `demo` and
`manhwa`. This was a live outage that nobody agreed to. Config changes that
need a restart must be planned.

### Problem B: the connection hangs, then "No route to host"

From amd2, `psql` waits and says `connection to server ... failed: timeout expired`.
You know this one from Task 02: two filters stand between the internet and a
port. The Oracle security list drops it first, then the machine's own `iptables`
rejects it. To get through you would add an ingress rule for TCP 5432 from `0.0.0.0/0`
in the Oracle console, then insert an `iptables` rule above the REJECT:

```bash
amd1$ sudo iptables -L INPUT -n --line-numbers
amd1$ sudo iptables -I INPUT 6 -p tcp --dport 5432 -j ACCEPT
amd1$ sudo netfilter-persistent save
```

Use *your* REJECT line number instead of `6`. `-I` inserts before it (appending with
`-A` would land after the REJECT and do nothing), and `netfilter-persistent save`
keeps the rule across reboots. This is the point to stop and notice: you are about to
open the **database** port to **the entire internet**. Do it anyway, so you can see what follows.

### Problem C: "no pg_hba.conf entry"

```
psql: error: connection to server at "<amd1-ip>", port 5432 failed: FATAL:  no pg_hba.conf entry for host "<amd2-ip>", user "notes_worker", database "notes", no encryption
```

This error is Postgres being precise. Read it left to right: it saw a connection
from `<amd2-ip>` (amd2's public address) as role `notes_worker` to database `notes`.
`pg_hba.conf` (host-based authentication) is the list of who may connect from where. No
line matched, so nobody gets in. Listening is a separate question from being *allowed*.

The quick fix is one wide-open line:

```bash
amd1$ echo 'host all all 0.0.0.0/0 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo systemctl reload postgresql
```

- `tee -a` appends (without `-a` it overwrites the whole file).
- The line reads: connection type `host` (TCP), any database, any role, from any IPv4 address, authenticate with a SCRAM-SHA-256 password.
- `pg_hba.conf` changes need only a `reload`. Unlike the port, rules are re-read on the fly.

Retry from amd2: it asks for a password (`worker123`) and prints `1`. It works.

### Problem D: the worker is refused on its first insert

Run the worker in the foreground on amd2:

```bash
amd2$ git clone --depth 1 https://github.com/EV-OD/devlab /tmp/devlab
amd2$ DATABASE_DSN='host=<amd1-ip> dbname=notes user=notes_worker password=worker123' python3 /tmp/devlab/app/worker.py
```

(Press `Ctrl-C` to stop.) You get a repeating error:

```
error: permission denied for sequence note_stats_id_seq
```

`GRANT ALL ON ALL TABLES` covered the tables but not their *sequences*. The `serial`
column calls `nextval()` on a sequence, and sequences have their own privileges.

```bash
amd1$ sudo -u postgres psql -d notes -c 'GRANT USAGE ON SEQUENCE note_stats_id_seq TO notes_worker;'
```

Now `recorded N notes` appears. It works end to end. Leave it a few minutes, then look at what you built.

### Problem E: what you actually built

```bash
amd1$ sudo grep -c 'password authentication failed' /var/log/postgresql/postgresql-16-main.log
amd1$ sudo grep 'password authentication failed' /var/log/postgresql/postgresql-16-main.log | tail -5
amd1$ sudo -u postgres psql -c "SELECT usename, client_addr, state FROM pg_stat_activity WHERE client_addr IS NOT NULL;"
```

Within hours the log usually has lines like `FATAL: password authentication failed for user "postgres"` from addresses you have never heard of: bots guessing passwords. Your `0.0.0.0/0` line lets **any** role, including the `postgres` superuser, attempt a login on **any** database from **anywhere**. And the worker role can do more than it needs:

```bash
amd2$ psql "host=<amd1-ip> dbname=notes user=notes_worker password=worker123" -c "DELETE FROM notes WHERE false;"
```

It is allowed to delete notes, because of `GRANT ALL`. Plus `worker123` is in the command history of amd2 and visible in `ps` while the worker runs.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| `reload` did nothing | Listening sockets are opened at start | Know which settings need a restart, and plan the outage |
| Hang, then reject | Oracle's filter, then the host firewall | Each layer must be opened, and each opening is a risk |
| "no pg_hba.conf entry" | Network reachability and authorization are separate | Postgres decides *who from where*, not the network |
| `permission denied for sequence` | A table grant does not include its sequence | Privileges are per object |
| Bots try passwords | The database port faces the internet | Databases belong on private networks |
| Worker can delete | `GRANT ALL` was the shortcut | Give exactly the rights the job needs |

The fix to the main problem is not a better password. It is to **never put the
database on the internet at all**, since amd1 and amd2 already share a private,
encrypted network.

## 6. Attempt 2: the better way

### 6.0 Take the open door away

```bash
amd1$ sudo iptables -D INPUT -p tcp --dport 5432 -j ACCEPT
amd1$ sudo netfilter-persistent save
amd1$ sudo sed -i '/^host all all 0.0.0.0\/0 scram-sha-256$/d' /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo -u postgres psql -c "ALTER SYSTEM RESET listen_addresses;"
amd1$ sudo -u postgres psql -d notes -c 'DROP OWNED BY notes_worker; DROP ROLE notes_worker;'
```

Also delete the port-5432 ingress rule in the Oracle console. Stop the foreground
worker on amd2 (`Ctrl-C`). `sed -i '/PATTERN/d'` deletes matching lines in place;
the slash in `0.0.0.0/0` is escaped as `\/`. `DROP OWNED BY` removes the role's privileges;
`DROP ROLE` fails while any remain. Clean slate. (The `listen_addresses` reset takes effect at the next restart, which you do below.)

### 6.1 Look at the private network

```bash
amd1$ sudo wg show
amd1$ sudo grep -v PrivateKey /etc/wireguard/wg0.conf
```

- `wg show`: the interface, its peer, `allowed ips` (which addresses are routed through this peer), `latest handshake` (when the peers last proved they know each other's keys; a few minutes ago is normal) and `transfer` counters. A handshake only happens while traffic flows.
- `grep -v PrivateKey` prints the config **without** the private key line. Never `cat` that file in a place where output is recorded or shared.

Remember what WireGuard guarantees: a packet from `10.99.0.1` can only have come from the holder of amd2's private key. So an address on this network is a *verified identity*. That is what lets Postgres trust the source address.

### 6.2 Make Postgres listen on loopback and the private address only

```bash
amd1$ sudo -u postgres psql -c "ALTER SYSTEM SET listen_addresses = 'localhost,10.99.0.2';"
amd1$ sudo mkdir -p /etc/systemd/system/postgresql@16-main.service.d
amd1$ printf '[Unit]\nAfter=wg-quick@wg0.service\nWants=wg-quick@wg0.service\n' | sudo tee /etc/systemd/system/postgresql@16-main.service.d/wireguard.conf
amd1$ sudo systemctl daemon-reload
amd1$ sudo systemctl restart postgresql@16-main
amd1$ sudo ss -ltnp | grep 5432
```

- `localhost,10.99.0.2` means: loopback (so Task 01's app keeps working) plus the WireGuard address. Nothing else, so the public interface does not listen at all.
- The drop-in file adds a start-order rule. **This matters at boot:** Postgres tries to bind `10.99.0.2` the moment it starts. If WireGuard has not brought `wg0` up yet, that address does not exist, the bind fails, and **Postgres refuses to start, taking every database on the machine down**. `After=` orders the start, `Wants=` pulls WireGuard in when Postgres starts. A drop-in under `*.service.d/` extends a packaged unit without editing it, so package updates do not overwrite it.
- Don't test this by stopping `wg-quick@wg0`: the lab consoles reach amd1 over that link, and you would cut your own connection.
- `ss` should show two sockets: `127.0.0.1:5432` and `10.99.0.2:5432`.

You restarted once, on purpose, with a plan. Anyone using `demo` or `manhwa` saw a short blip. That is the cost of the first change.

### 6.3 A role that can do only the job

```bash
amd1$ openssl rand -hex 20
amd1$ sudo -u postgres psql -d notes
```

The first command prints a random 40-character password (hex, so it has no characters that need escaping later). Copy it. In `psql`:

```sql
CREATE ROLE notes_worker LOGIN;
\password notes_worker
GRANT CONNECT ON DATABASE notes TO notes_worker;
GRANT USAGE ON SCHEMA public TO notes_worker;
GRANT SELECT ON notes TO notes_worker;
GRANT INSERT ON note_stats TO notes_worker;
GRANT USAGE ON SEQUENCE note_stats_id_seq TO notes_worker;
\q
```

- `\password` asks for the password twice and sends only a *hash* to the server (client-side hashing), so the plaintext never appears in SQL text, query logs or `pg_stat_activity`.
- Each `GRANT` names one object and one right: read `notes`, insert into `note_stats`, use that table's sequence. Nothing else, so `DELETE`, `UPDATE`, other tables and other databases are all refused.

### 6.4 Tell Postgres who may connect, from where

```bash
amd1$ echo 'host notes notes_worker 10.99.0.1/32 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo -u postgres psql -c "SELECT pg_reload_conf();"
amd1$ sudo -u postgres psql -c "SELECT line_number, type, database, user_name, address, auth_method, error FROM pg_hba_file_rules;"
```

Read the new line as a sentence: *over TCP, for database `notes`, role `notes_worker`, from exactly `10.99.0.1` (`/32` is a single address), require a SCRAM-SHA-256 password.* Rules are checked top to bottom and the **first match wins**, so a broad rule above it would shadow it.

`pg_hba_file_rules` shows how Postgres actually parsed the file, with an `error` column. Always run it after editing: a typo in this file otherwise shows up only as a mysterious connection failure.

### 6.5 Let the private network, and only it, reach the port

```bash
amd1$ sudo iptables -L INPUT -n --line-numbers
amd1$ sudo iptables -I INPUT 6 -i wg0 -p tcp --dport 5432 -j ACCEPT
amd1$ sudo netfilter-persistent save
```

Again use your REJECT line number. `-i wg0` matches only packets that arrive on the WireGuard interface, so the rule cannot be used from the public interface. This time there is **no Oracle console change**: the WireGuard traffic travels over its own UDP port, which is already open, and Postgres' port is never exposed to the internet.

### 6.6 On amd2: a user, a password file, a virtualenv

```bash
amd2$ sudo useradd --system --home-dir /opt/notes-worker --create-home --shell /usr/sbin/nologin notes-worker
amd2$ sudo apt install -y python3-venv postgresql-client
amd2$ rm -rf /tmp/devlab && git clone --depth 1 https://github.com/EV-OD/devlab /tmp/devlab
amd2$ sudo -u notes-worker python3 -m venv /opt/notes-worker/venv
amd2$ sudo install -o notes-worker -g notes-worker -m 0644 /tmp/devlab/app/worker.py /tmp/devlab/app/requirements.txt /opt/notes-worker/
amd2$ sudo -u notes-worker /opt/notes-worker/venv/bin/pip install -r /opt/notes-worker/requirements.txt
```

Now the password, which must not appear in a unit file, in `ps`, or in history. libpq (Postgres's client library) can read it from a *password file*:

```bash
amd2$ sudo install -d -m 700 -o notes-worker -g notes-worker /etc/notes-worker
amd2$ sudo install -m 600 -o notes-worker -g notes-worker /dev/null /etc/notes-worker/pgpass
amd2$ read -rsp 'worker password: ' PW; echo
amd2$ printf '10.99.0.2:5432:notes:notes_worker:%s\n' "$PW" | sudo tee /etc/notes-worker/pgpass >/dev/null; unset PW
```

- The file format is `host:port:database:user:password`, one entry per line. A colon or backslash inside the password would have to be escaped with `\`, which is why the generated password is hex.
- libpq **ignores** the file and warns if group or others can read it (`password file ... has group or world access; permissions should be u=rw (0600) or less`), which is why the mode is set to 600 *before* the content is written.
- `read -rsp` reads silently (`-s`), raw (`-r`), with a prompt (`-p`). Paste the password from step 6.3.

Test the exact path the service will use, before writing any unit:

```bash
amd2$ sudo -u notes-worker env PGPASSFILE=/etc/notes-worker/pgpass psql "host=10.99.0.2 dbname=notes user=notes_worker" -c 'select count(*) from notes'
```

`env PGPASSFILE=...` sets the variable for just that command, and `sudo -u notes-worker` runs it as the service user so file permissions are tested too.

### 6.7 Run it as a service

Create `/etc/systemd/system/notes-worker.service` on amd2:

```ini
[Unit]
Description=Notes stats worker
After=network-online.target wg-quick@wg0.service
Wants=network-online.target wg-quick@wg0.service

[Service]
User=notes-worker
WorkingDirectory=/opt/notes-worker
Environment="DATABASE_DSN=host=10.99.0.2 dbname=notes user=notes_worker passfile=/etc/notes-worker/pgpass"
Environment=INTERVAL=10
ExecStart=/opt/notes-worker/venv/bin/python worker.py
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

The DSN names the password *file*, not the password, so `systemctl cat` shows nothing sensitive.
`After=`/`Wants=` `wg-quick@wg0` makes sure the private link exists before the first connection attempt.

```bash
amd2$ sudo systemctl daemon-reload
amd2$ sudo systemctl enable --now notes-worker
amd2$ journalctl -u notes-worker -n 10 --no-pager
```

## 7. Prove it works

```bash
amd1$ sudo -u notes psql -d notes -c "SELECT id, note_count, taken_at FROM note_stats ORDER BY id DESC LIMIT 3;"
amd1$ sudo ss -tnp | grep ':5432' | grep 10.99.0.1
```

A new row every ten seconds, and connections from `10.99.0.1`, not from a public address.

Now the tests that failed before. From amd2:

```bash
amd2$ P="sudo -u notes-worker env PGPASSFILE=/etc/notes-worker/pgpass psql"
amd2$ $P "host=10.99.0.2 dbname=notes user=notes_worker" -c "DELETE FROM notes WHERE false;"
amd2$ $P "host=10.99.0.2 dbname=manhwa user=notes_worker" -c "select 1"
amd2$ $P "host=10.99.0.2 dbname=notes user=postgres" -c "select 1"
```

Expected: the first prints `permission denied for table notes` (the role has no `DELETE`). The second and third print `FATAL: no pg_hba.conf entry ...`: that rule only matches database `notes` and role `notes_worker`, so the other databases and the superuser are unreachable over the network.

From your laptop:

```bash
local$ nmap -Pn -p 5432 <amd1-ip>
local$ curl -s https://notes.sevenx.com.np/health
```

`nmap` should report `5432` as `filtered` or `closed`. The API from Task 02 still works: it connects over the Unix socket.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The password was generated in a console and pasted | It sits in terminal scrollback and your clipboard; nothing rotates it | 10 |
| One database, one machine | If amd1 dies, both the API and the worker stop | 05, 08 |
| Postgres restarts are an outage for every database on the box | You just caused one on purpose | 08 |
| Worker and API are installed by hand with a `git clone` | Reproducing this on a third machine means repeating pages of steps | 04, 09 |
| `iptables` rules and the `pg_hba.conf` line were typed in | Nothing records them or notices when they drift | 09 |
| A new connection per sample | Fine at one per 10 s, a problem at a hundred per second | 04 |
| No alert if the worker stops | A silent failure | 07 |

## 9. Read more

- `listen_addresses` and connection settings: https://www.postgresql.org/docs/16/runtime-config-connection.html
- Which settings need a restart (`pg_settings.context`): https://www.postgresql.org/docs/16/view-pg-settings.html
- `pg_hba.conf` format: https://www.postgresql.org/docs/16/auth-pg-hba-conf.html
- `pg_hba_file_rules` view: https://www.postgresql.org/docs/16/view-pg-hba-file-rules.html
- Password authentication and SCRAM: https://www.postgresql.org/docs/16/auth-password.html
- `GRANT` (tables, sequences, schemas): https://www.postgresql.org/docs/16/sql-grant.html
- `DROP OWNED`: https://www.postgresql.org/docs/16/sql-drop-owned.html
- libpq password file and `passfile`: https://www.postgresql.org/docs/16/libpq-pgpass.html
- psql `\password`: https://www.postgresql.org/docs/16/app-psql.html
- WireGuard concepts (cryptokey routing, handshakes): https://www.wireguard.com/#cryptokey-routing
- `wg(8)` and `wg-quick(8)`: https://man7.org/linux/man-pages/man8/wg.8.html
- systemd unit ordering and drop-ins: https://www.freedesktop.org/software/systemd/man/latest/systemd.unit.html
- `iptables` rule matching (`-i`, `-I`): https://man7.org/linux/man-pages/man8/iptables.8.html

## 10. Undo (return both machines to the end of Task 02)

```bash
amd2$ sudo systemctl disable --now notes-worker
amd2$ sudo rm /etc/systemd/system/notes-worker.service && sudo systemctl daemon-reload
amd2$ sudo rm -rf /etc/notes-worker /opt/notes-worker /tmp/devlab && sudo userdel notes-worker
amd1$ sudo sed -i '/^host notes notes_worker 10.99.0.1\/32 scram-sha-256$/d' /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo iptables -D INPUT -i wg0 -p tcp --dport 5432 -j ACCEPT && sudo netfilter-persistent save
amd1$ sudo -u postgres psql -d notes -c 'DROP TABLE note_stats; DROP OWNED BY notes_worker; DROP ROLE notes_worker;'
amd1$ sudo -u postgres psql -c "ALTER SYSTEM RESET listen_addresses;"
amd1$ sudo rm -r /etc/systemd/system/postgresql@16-main.service.d && sudo systemctl daemon-reload
amd1$ sudo systemctl restart postgresql@16-main
```

The last restart is another short outage for every database on amd1. Do not run this if you plan to continue to Task 04: it builds on this setup.
