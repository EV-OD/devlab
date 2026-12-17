---
id: 08
title: The primary died
summary: amd1 holds the only copy of the database. Build a streaming replica on amd2, promote it when amd1 dies, avoid two machines both thinking they are the primary, and bring the old one back.
runs_on: amd1, amd2, cloudflare
asked_by: Dana, platform lead
minutes: 180
---

# Task 08: The primary died

## 1. The ticket

> amd1 was unreachable for forty minutes last night (the provider restarted the host).
> The notes API was down the whole time, and for a moment nobody knew whether the data
> was safe. Task 05 gave us backups, but restoring from them takes an hour. Keep a live
> copy of the database on amd2. If amd1 goes away, we should be serving again in
> minutes, and be able to bring amd1 back as the copy afterwards without losing anything.

Why this matters: a backup answers "can we get the data back?". A replica answers
"can we keep going?". They are different tools, and a replica is **not** a backup: if
someone drops a table, the drop is copied to the replica within milliseconds.

Done means:
- amd2 runs a read-only copy of the `notes` cluster, a few seconds behind at most, and you can see how far behind.
- You have run a **failover** (unplanned: amd1 "dies") using a written runbook, with a measured time to recovery.
- You have seen what **split-brain** is, and your runbook prevents it.
- The old primary rejoins as a replica without a full re-copy.
- You can state what data a failover can lose, and why.

Prerequisites: Tasks 01, 03 and 04 done (Task 05 and 06 recommended: you will use the backup tools and the release layout). Open a console on amd1 and on amd2.

## 2. Before you touch anything

```bash
amd1$ sudo -u postgres psql -Atc "SELECT name || ' = ' || setting FROM pg_settings WHERE name IN ('wal_level','max_wal_senders','max_replication_slots','wal_keep_size','max_slot_wal_keep_size','wal_log_hints','data_checksums','hot_standby','listen_addresses','synchronous_commit','shared_buffers') ORDER BY 1;"
amd1$ sudo grep -vE '^\s*(#|$)' /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo -u postgres psql -Atc "SELECT pg_size_pretty(sum(pg_database_size(datname))) FROM pg_database;"
amd1$ df -h /var/lib/postgresql | tail -1
amd2$ dpkg -l | awk '/^ii/ && /postgresql/ {print $2}'; free -m | sed -n 2p
```

| Setting | What it means for this task |
|---|---|
| `wal_level = replica` | Enough information is written to the write-ahead log (WAL) for another server to replay it. Already the default. |
| `max_wal_senders`, `max_replication_slots` | How many standby connections and "slots" the primary allows. 10 each: plenty. |
| `wal_keep_size = 0` | **The primary keeps no extra WAL for a standby.** Remember this: it is the first trap. |
| `max_slot_wal_keep_size` | `-1` means unlimited: the second trap. |
| `wal_log_hints = off`, `data_checksums = off` | Both off. A tool called `pg_rewind` (section 7.4) needs **one of them on**, and changing it needs a restart, so decide now. Notice what you cannot change on the day. |
| `shared_buffers` | Postgres's own cache. On a 954 MB machine the standby must be small. |
| `pg_hba.conf` | Who may connect from where. If you see an old rule like `host test_db app_admin 0.0.0.0/0 scram-sha-256` from an earlier project, it is harmless only while `listen_addresses` is private: delete rules you do not need before you widen anything. Rules for `replication` exist only for `127.0.0.1` and the local socket. |
| size and disk | The data is small (hundreds of MB) and the disk has plenty of room, so the copy is quick. |

## 3. Attempt 1: copy the data, start a second server

PostgreSQL's built-in streaming replication needs a **base copy** of the primary, then a continuous stream of WAL. The simplest approach:

```bash
amd2$ sudo apt install -y postgresql-16
amd2$ sudo pg_dropcluster --stop 16 main 2>/dev/null; sudo pg_createcluster 16 main --start-conf=manual
amd2$ sudo rm -rf /var/lib/postgresql/16/main/*
amd2$ sudo -u postgres pg_basebackup -h 10.99.0.2 -U postgres -D /var/lib/postgresql/16/main -R -P
```

`pg_basebackup` copies the data directory from a running primary over the network; `-h` host, `-U` user, `-D` destination, `-R` write the settings that make the copy start as a standby, `-P` progress. (`pg_createcluster` creates Debian's wrapper config under `/etc/postgresql/16/main/`; its data directory must be empty.)

## 4. What goes wrong

### Problem A: "no pg_hba.conf entry for replication connection"

```
pg_basebackup: error: connection to server at "10.99.0.2", port 5432 failed:
FATAL:  no pg_hba.conf entry for replication connection from host "10.99.0.1", user "postgres", no encryption
```

Replication connections are matched by **their own** line type: a rule for database `all` does **not** cover `replication`; the word `replication` in the database column is a keyword. And the config says nothing about amd2 at all. The quick fix: give the superuser a password and allow it:

```bash
amd1$ sudo -u postgres psql -c "ALTER ROLE postgres PASSWORD 'secret1';"
amd1$ echo 'host replication postgres 10.99.0.1/32 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo -u postgres psql -c "SELECT pg_reload_conf();"
amd2$ sudo -u postgres PGPASSWORD=secret1 pg_basebackup -h 10.99.0.2 -U postgres -D /var/lib/postgresql/16/main -R -P
```

It works. Now look at what you built:

```bash
amd2$ sudo grep -E 'primary_conninfo' /var/lib/postgresql/16/main/postgresql.auto.conf
```

The **superuser** password of the production database is now saved in a file on a second machine, and the standby's network login is allowed to do anything (a superuser can read every table, run programs on the server with `COPY ... PROGRAM`, and so on). Replication needs only the `REPLICATION` attribute.

Start the standby and look at it:

```bash
amd2$ sudo pg_ctlcluster 16 main start
amd2$ sudo -u postgres psql -Atc "SELECT pg_is_in_recovery();"
amd1$ sudo -u postgres psql -x -c "SELECT client_addr, state, sent_lsn, replay_lsn FROM pg_stat_replication;"
amd2$ sudo -u postgres psql -d notes -c "INSERT INTO notes (body) VALUES ('on the standby');"
```

`pg_is_in_recovery()` is `t`: the standby is continuously replaying WAL and refusing writes (`cannot execute INSERT in a read-only transaction`). It answers `SELECT`s ("hot standby"). That is the good news.

Also check the standby's own configuration: `pg_basebackup` copies the **data directory**, but on Debian the configuration lives in `/etc/postgresql/16/main/`, which is **not** copied. So amd2 runs with defaults, such as `shared_buffers = 128MB` (a large part of this machine). Anything you tuned on amd1 does not exist here.

### Problem B: the standby falls behind and cannot come back

Stop the standby for a while, as if amd2 had been rebooted, and keep writing to the primary:

```bash
amd2$ sudo pg_ctlcluster 16 main stop
amd1$ sudo -u postgres psql -d notes -c "CREATE TABLE bulk AS SELECT g AS id, md5(g::text) AS pad FROM generate_series(1, 3000000) g;"
amd1$ sudo -u postgres psql -c "CHECKPOINT;" -c "CHECKPOINT;"
amd2$ sudo pg_ctlcluster 16 main start; sleep 5; sudo tail -n 5 /var/log/postgresql/postgresql-16-main.log
```

```
FATAL:  could not receive data from WAL stream: ERROR:  requested WAL segment 00000001000000000000002A has already been removed
```

The primary keeps WAL only while it needs it for itself. After a checkpoint, segments are recycled. `wal_keep_size = 0` means it keeps nothing extra for a standby that is not there, so when the standby returns it asks for history that no longer exists. The copy is useless: **you must re-copy everything**. That is minutes on 430 MB, and hours on a terabyte. Clean it up: `sudo pg_ctlcluster 16 main stop` and keep reading.

### Problem C: the cure fills the disk

The standard cure is a **replication slot**: the primary remembers how far each standby has read and keeps everything after that.

```bash
amd1$ sudo -u postgres psql -c "SELECT pg_create_physical_replication_slot('standby_amd2');"
```

Re-copy the standby (as in Problem A, with the superuser rule still in place, or skip ahead to the better method), start it, then stop amd2 again and write, as in Problem B, and look at the primary:

```bash
amd1$ sudo -u postgres psql -c "SELECT slot_name, active, wal_status, pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)) AS retained, safe_wal_size FROM pg_replication_slots;"
amd1$ sudo du -sh /var/lib/postgresql/16/main/pg_wal
```

The primary now keeps every byte of WAL that the dead standby has not read, **with no limit**. That is the same trap as Task 05's archiving: a standby that stays down for a day on a busy database fills the disk, and the primary itself stops. Your safety net has become the outage. The setting that prevents it is `max_slot_wal_keep_size`: past that limit, the primary drops the slot's claim, the standby has to be re-copied, and the primary lives. Better to lose the replica than the primary.

Drop the slot for now: `amd1$ sudo -u postgres psql -c "SELECT pg_drop_replication_slot('standby_amd2');"` (it fails if the slot is in use; stop the standby first), and `DROP TABLE bulk;`.

### Problem D: promoting while the old primary is still alive (split-brain)

Now the real event. Pretend amd1 is *unreachable* (the network between the machines dropped, amd1 itself is fine). Someone promotes the standby, which takes one command:

```bash
amd2$ sudo pg_ctlcluster 16 main promote
amd2$ sudo -u postgres psql -Atc "SELECT pg_is_in_recovery();"
```

`f`: amd2 is now a normal writable primary. But amd1 never stopped. Both accept writes. Put a different row on each:

```bash
amd1$ sudo -u notes psql -d notes -c "INSERT INTO notes (body) VALUES ('written on amd1 after the split');"
amd2$ sudo -u notes psql -d notes -c "INSERT INTO notes (body) VALUES ('written on amd2 after the split');"
amd1$ sudo -u notes psql -d notes -Atc "SELECT id, body FROM notes ORDER BY id DESC LIMIT 3;"
amd2$ sudo -u notes psql -d notes -Atc "SELECT id, body FROM notes ORDER BY id DESC LIMIT 3;"
```

The two databases now disagree: both gave **the same `id`** to **different rows**. That is **split-brain**: two servers each believe they are the only primary. Clients that reach one or the other see different truths. There is no merge: PostgreSQL cannot reconcile two histories, you can only keep one and throw away or hand-copy the other. The longer it lasts, the more you lose.

### Problem E: the old primary cannot just come back as a standby

Make amd1 a standby of amd2:

```bash
amd1$ sudo systemctl stop postgresql@16-main
amd1$ sudo -u postgres touch /var/lib/postgresql/16/main/standby.signal
amd1$ echo "primary_conninfo = 'host=10.99.0.1 user=postgres password=secret1'" | sudo tee /etc/postgresql/16/main/conf.d/standby.conf
amd1$ sudo systemctl start postgresql@16-main; sleep 3; sudo tail -n 6 /var/log/postgresql/postgresql-16-main.log
```

```
FATAL:  highest timeline 1 of the primary is not in the history of the standby / requested timeline 2 is not a child of this server's history
```

Promotion started a **new timeline** (2) on amd2; amd1's history branched off at the split, and its extra row sits on timeline 1. It cannot follow a history it does not belong to. The documented tool is `pg_rewind`: it finds the point where the histories diverged and copies back only the blocks that changed since. Try it (amd1 stopped):

```bash
amd1$ sudo systemctl stop postgresql@16-main
amd1$ sudo -u postgres /usr/lib/postgresql/16/bin/pg_rewind --target-pgdata=/var/lib/postgresql/16/main --source-server='host=10.99.0.1 user=postgres password=secret1 dbname=postgres'
```

```
pg_rewind: error: target server must use either data checksums or "wal_log_hints" to be enabled
```

You looked at both settings in section 2: both **off**, and they cannot be turned on after the divergence. The only option is a **full re-copy** with `pg_basebackup`, and **before** you wipe amd1's directory, whatever was written on it after the split is gone for good (the row you inserted on amd1). That decision, *whose writes do we throw away*, has to be made by a person, with the data in hand.

### Problem F: the database was moved, nobody else was

Even a perfect promotion does nothing for users: the API (a container on amd1) and the Cloudflare Tunnel connector (a process on amd1) are **on the dead machine**. The notes URL still ends at amd1. A failover is a procedure over the database *and* everything that points at it:

| Thing | Where it lives now | After the failover |
|---|---|---|
| The database | amd1 | amd2, promoted |
| The API container | amd1 (Unix socket to the local database) | must run on amd2, next to the promoted database |
| The tunnel connector | amd1 | a second connector for the same tunnel must run on amd2 |
| The worker | amd2, connects to `10.99.0.2` | must connect to its own machine instead |

You will script all four. First clean up the mess:

```bash
amd2$ sudo pg_ctlcluster 16 main stop; sudo pg_dropcluster 16 main
amd1$ sudo -u postgres psql -c "ALTER ROLE postgres PASSWORD NULL;" && sudo rm -f /etc/postgresql/16/main/conf.d/standby.conf /var/lib/postgresql/16/main/standby.signal
amd1$ sudo sed -i '/^host replication postgres 10.99.0.1/d' /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo systemctl restart postgresql@16-main
amd1$ sudo -u notes psql -d notes -c "DELETE FROM notes WHERE body LIKE '%after the split%' OR body = 'on the standby';"
```

(The first `ALTER ROLE postgres PASSWORD NULL` removes the quick-fix password again. The restart is a short outage for every database on amd1.)

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| "no pg_hba entry" then a superuser password | Replication has its own rule type, and the easy credential is the strongest one | A replica needs `REPLICATION`, not `SUPERUSER`: one purpose, one role |
| Standby cannot catch up | The primary recycled the WAL the standby needed | A standby needs a **slot**, or archive access, to survive being away |
| Disk fills | A slot with no limit retains WAL forever | Every promise to keep data needs a ceiling (`max_slot_wal_keep_size`) |
| Two primaries | A machine is *unreachable*, which does not mean *dead* | Before promoting, **fence** the old primary so it provably cannot write |
| `pg_rewind` refuses | The prerequisite had to be on **before** the incident | Failback options are decided in calm weather |
| Users still down | Failover is one part of a chain | Write the **whole** procedure and rehearse it |

The core idea, once: **you cannot tell a dead machine from a machine you cannot reach.** With two nodes, the standby sees silence and has to guess. If it guesses "dead" and is wrong, you get split-brain; if it never guesses, you never fail over. Real automatic-failover tools (Patroni, repmgr and others) solve this with a **third vote** (a *witness*, a *quorum*) so that the majority decides. With two machines and no witness, the safe design is: **a human (or a script that needs a human's "yes") decides, and fences first**.

Second idea: **asynchronous replication loses data on failover.** The primary reports a commit as done as soon as it is on its own disk; the standby receives it a moment later. If the primary dies in between, that commit never reached the standby. You will measure that moment and see what the alternative costs.

## 6. Attempt 2: the better way

### 6.0 Work out what you want, then change the primary

The plan:

```
amd1 (primary) ──WAL stream over WireGuard──► amd2 (hot standby, read-only)
                  slot "standby_amd2", capped retention, role "replicator" (REPLICATION only)
config is NOT replicated: amd2 gets its own copy of the settings, a mirror pg_hba rule,
                          and a pre-staged API, tunnel connector and promote script
```

On amd1, create the role, allow it from amd2 only, and set the safety limits:

```bash
amd1$ sudo -u postgres psql <<'SQL'
CREATE ROLE replicator LOGIN REPLICATION;
\password replicator
SQL
amd1$ sudo tee /etc/postgresql/16/main/conf.d/replication.conf >/dev/null <<'EOF'
wal_log_hints = on
max_slot_wal_keep_size = 5GB
EOF
amd1$ echo 'host replication replicator 10.99.0.1/32 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo -u postgres psql -Atc "SELECT line_number, type, database, user_name, address, error FROM pg_hba_file_rules WHERE database = '{replication}';"
amd1$ sudo sh -c "grep -q '^include_dir' /etc/postgresql/16/main/postgresql.conf && echo conf.d is included"
amd1$ sudo systemctl restart postgresql@16-main
amd1$ sudo -u postgres psql -Atc "SELECT name, setting, pending_restart FROM pg_settings WHERE name IN ('wal_log_hints','max_slot_wal_keep_size');"
```

| Piece | Why |
|---|---|
| `CREATE ROLE ... LOGIN REPLICATION` | A role that can open a replication connection and nothing else. `\password` reads the password interactively, so it is never in a file or in history. |
| `wal_log_hints = on` | Makes `pg_rewind` possible later (7.4). It needs a **restart** (check `pending_restart`): a short outage for every database on amd1. Do it now, while it is calm. |
| `max_slot_wal_keep_size = 5GB` | The ceiling for Problem C. |
| the `host replication replicator 10.99.0.1/32` line | A `replication` rule for exactly one role and one address. |
| `pg_hba_file_rules` | Postgres's own view of the parsed file; `error` must be empty. (`pg_reload_conf()` is enough for `hba` changes, but you needed the restart anyway.) |

### 6.1 Build the standby, properly

```bash
amd2$ sudo install -m 600 -o postgres -g postgres /dev/null /var/lib/postgresql/.pgpass
amd2$ read -rsp 'replicator password: ' P; echo
amd2$ printf '10.99.0.2:5432:*:replicator:%s\n' "$P" | sudo -u postgres tee /var/lib/postgresql/.pgpass >/dev/null; unset P
amd2$ sudo apt install -y postgresql-16
amd2$ sudo pg_dropcluster --stop 16 main; sudo pg_createcluster 16 main --start-conf=manual
amd2$ sudo rm -rf /var/lib/postgresql/16/main/*
amd2$ sudo -u postgres pg_basebackup -h 10.99.0.2 -U replicator -D /var/lib/postgresql/16/main \
  -X stream -C -S standby_amd2 -R -c fast -P -v
amd2$ sudo grep -E 'primary_conninfo|primary_slot_name' /var/lib/postgresql/16/main/postgresql.auto.conf
amd2$ ls /var/lib/postgresql/16/main/standby.signal
```

| Piece | Meaning |
|---|---|
| `~postgres/.pgpass`, mode 600 | A password file libpq reads (format `host:port:database:user:password`; `*` is a wildcard and also matches the `replication` pseudo-database). The password never appears on a command line or in `postgresql.auto.conf`. libpq ignores the file if it is group/world readable. |
| `-X stream` | Stream the WAL that is produced *during* the copy over a second connection, so the copy is consistent when it ends. |
| `-C -S standby_amd2` | **C**reate the replication **S**lot called `standby_amd2` as part of the copy, so there is no gap between "copy" and "slot". |
| `-R` | Write `standby.signal` (the empty file that means "start as a standby") and `primary_conninfo`/`primary_slot_name` into `postgresql.auto.conf`. |
| `-c fast` | Fast checkpoint at the beginning instead of waiting for a spread one. |

The `grep` should show the connection **without** a password. Now the configuration that was not copied. On Debian files in `conf.d/` are included automatically:

```bash
amd2$ sudo tee /etc/postgresql/16/main/conf.d/standby.conf >/dev/null <<'EOF'
listen_addresses = 'localhost,10.99.0.1'
shared_buffers = 32MB
hot_standby = on
wal_log_hints = on
max_slot_wal_keep_size = 5GB
EOF
amd2$ echo 'host replication replicator 10.99.0.2/32 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
amd2$ sudo mkdir -p /etc/systemd/system/postgresql@16-main.service.d
amd2$ printf '[Unit]\nAfter=wg-quick@wg0.service\nWants=wg-quick@wg0.service\n' | sudo tee /etc/systemd/system/postgresql@16-main.service.d/wg.conf >/dev/null
amd2$ sudo iptables -I INPUT 6 -i wg0 -s 10.99.0.2 -p tcp --dport 5432 -j ACCEPT
amd2$ sudo systemctl daemon-reload && sudo pg_ctlcluster 16 main start && sudo systemctl enable postgresql@16-main
```

- `shared_buffers = 32MB` keeps the standby to a few tens of MB resident. (A hot standby needs `max_connections`, `max_worker_processes`, `max_wal_senders` and `max_prepared_transactions` **at least as high as the primary's**: the defaults match, so it starts. If you ever raise one on the primary, raise the standby first.)
- The mirror `pg_hba` rule, the listen address and the firewall line (the same shape as Task 03, mirrored: amd2 will be the one *serving* port 5432 to amd1 after a failover) are what make failback possible. **Config files are not replicated.** Everything outside the data directory has to be prepared on both sides.

### 6.2 Is it replicating?

```bash
amd1$ sudo -u postgres psql -x -c "SELECT client_addr, state, sync_state, sent_lsn, replay_lsn, pg_wal_lsn_diff(sent_lsn, replay_lsn) AS bytes_behind, replay_lag FROM pg_stat_replication;"
amd1$ sudo -u postgres psql -c "SELECT slot_name, active, wal_status, pg_size_pretty(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)) AS retained, safe_wal_size FROM pg_replication_slots;"
amd2$ sudo -u postgres psql -x -c "SELECT pg_is_in_recovery() AS standby, pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn(), now() - pg_last_xact_replay_timestamp() AS behind;"
amd1$ sudo -u notes psql -d notes -c "INSERT INTO notes (body) VALUES ('replicated?');"
amd2$ sudo -u postgres psql -d notes -Atc "SELECT id, body FROM notes ORDER BY id DESC LIMIT 1;"
```

| Column | Meaning |
|---|---|
| `state = streaming` | The standby is connected and receiving live. (`catchup` right after a start; anything else needs a look.) |
| `sync_state = async` | The primary does **not** wait for the standby. Keep this in mind for 6.5. |
| `sent_lsn` / `replay_lsn`, `bytes_behind` | An LSN is a position in the WAL. `sent` is what the primary sent, `replay` is what the standby has applied. The difference is the replication **lag** in bytes; `replay_lag` is the lag as a time. |
| `wal_status = reserved`, `safe_wal_size` | The slot is healthy, and how much more WAL the primary can retain for it before the cap stops it. |
| `pg_last_xact_replay_timestamp()` | When the last replayed transaction *committed on the primary*. On an idle database this grows although nothing is wrong, so interpret it with `bytes_behind`. |

### 6.3 Tell Task 07's monitoring

A standby you do not monitor is a standby you do not have. Add two metrics for the textfile collector on amd1:

```bash
amd1$ sudo tee /usr/local/bin/repl-metrics.sh >/dev/null <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
dir=/var/lib/node-textfile
tmp=$(mktemp "$dir/.repl.XXXXXX"); trap 'rm -f "$tmp"' EXIT
row=$(psql -d postgres -Atc "SELECT count(*) FILTER (WHERE state = 'streaming'), coalesce(max(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn)), 0)::bigint FROM pg_stat_replication")
streaming=${row%%|*}; behind=${row##*|}
cat > "$tmp" <<M
# TYPE pg_standbys_streaming gauge
pg_standbys_streaming $streaming
# TYPE pg_standby_replay_lag_bytes gauge
pg_standby_replay_lag_bytes $behind
M
chmod 644 "$tmp"; mv "$tmp" "$dir/repl.prom"; trap - EXIT
EOF
amd1$ sudo chmod 755 /usr/local/bin/repl-metrics.sh
amd1$ sudo sed -i 's#^ExecStart=.*#ExecStart=/bin/sh -c "/usr/local/bin/notes-metrics.sh; /usr/local/bin/repl-metrics.sh"#' /etc/systemd/system/notes-metrics.service
amd1$ sudo systemctl daemon-reload && sudo systemctl start notes-metrics.service && cat /var/lib/node-textfile/repl.prom
```

(If you skipped Task 07, just run the script by hand: the point is the two numbers.) Then add to `/etc/prometheus/rules/notes.yml` on amd2, inside the `heading-for-trouble` group:

```yaml
      - alert: StandbyNotStreaming
        expr: pg_standbys_streaming < 1
        for: 3m
        labels: {severity: page}
        annotations:
          summary: "amd1 has no streaming standby: a failover now would lose data or be impossible"
      - alert: StandbyFarBehind
        expr: pg_standby_replay_lag_bytes > 256 * 1024 * 1024
        for: 10m
        labels: {severity: ticket}
        annotations:
          summary: "The standby is more than 256 MB behind"
```

Check with `promtool check rules` and reload Prometheus (`sudo systemctl reload prometheus`). The first alert pays for itself the first time the standby quietly breaks. Fire it for real (`sudo pg_ctlcluster 16 main stop` on amd2 for 4 minutes), then start it again and check that the standby catches up from the slot.

### 6.4 Stage the rest of the chain on amd2 (but do not start it)

On amd2 you need what the failover starts. Prepare all of it now, while nothing is on fire.

**The API.** It uses the Unix socket as OS user `notes`; amd2 needs that user and the role is already replicated:

```bash
amd2$ sudo adduser --system --group --no-create-home notes
amd2$ id notes
amd2$ sudo mkdir -p /opt/notes-api-standby && cd /opt/notes-api-standby
amd2$ sudo cp /tmp/devlab/tasks/06-deploy/solution/compose.api.yaml compose.yaml   # git clone it first if /tmp/devlab is gone
amd2$ printf 'NOTES_UID=%s\nNOTES_GID=%s\nIMAGE=%s\n' "$(id -u notes)" "$(id -g notes)" "<the IMAGE= value from amd1's /opt/notes-stack/.env>" | sudo tee .env >/dev/null
amd2$ sudo docker compose config --quiet && sudo docker pull "<that IMAGE value>"
```

Pull the image now: on the day of the failover you do not want to depend on a registry. (This does mean a copy that will go stale as releases continue: a leftover, see section 8.)

**The tunnel connector.** A Cloudflare tunnel can have several *connectors* (running copies) that share one configuration; Cloudflare sends requests to any that are connected. That is why this one is **installed but not started**: a connector on amd2 while the API is not running would answer half the requests with errors. Take the same tunnel token as in Task 02 (Zero Trust → Networks → Tunnels → `notes-amd1` → Configure shows it again) and set up a second unit:

```bash
amd2$ sudo install -d -m 700 /etc/cloudflared-notes
amd2$ sudo install -m 600 /dev/null /etc/cloudflared-notes/env
amd2$ read -rsp 'Tunnel token: ' TOK; echo
amd2$ printf 'TUNNEL_TOKEN=%s\n' "$TOK" | sudo tee /etc/cloudflared-notes/env >/dev/null; unset TOK
amd2$ sudo tee /etc/systemd/system/cloudflared-notes.service >/dev/null <<'EOF'
[Unit]
Description=Cloudflare Tunnel connector for the notes API (standby)
After=network-online.target docker.service
Wants=network-online.target

[Service]
DynamicUser=yes
EnvironmentFile=/etc/cloudflared-notes/env
ExecStart=/usr/bin/cloudflared --no-autoupdate tunnel run
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
EOF
amd2$ sudo systemctl daemon-reload; command -v cloudflared || echo "install cloudflared as in Task 02"
```

(`DynamicUser=yes` makes systemd create a throw-away unprivileged user at start, replacing the account Task 02 created by hand. It can still read `EnvironmentFile`, which systemd reads as root before starting the program. There is **no** `[Install]` section on purpose: it will never start at boot by accident.)

**The promote script.** One script that does the whole sequence, and which refuses to run unless you say that you fenced the old primary:

```bash
amd2$ sudo tee /usr/local/sbin/promote-notes >/dev/null <<'EOF'
#!/usr/bin/env bash
# Failover: make this machine the primary and serve the notes API from it.
# Run ONLY after amd1 is fenced: its PostgreSQL stopped and masked, or the VM stopped in the Oracle console.
set -euo pipefail
[[ ${1:-} == --amd1-is-fenced ]] || { echo "Refusing: fence amd1 first, then run: promote-notes --amd1-is-fenced" >&2; exit 2; }
start=$SECONDS

# This catches the obvious mistake (amd1 is up and reachable). It cannot detect a network
# split where amd1 is alive but unreachable: that is why the flag above exists.
if timeout 3 bash -c '</dev/tcp/10.99.0.2/5432' 2>/dev/null; then
  echo "amd1 still answers on 5432: it is NOT fenced. Stop it first." >&2; exit 1
fi
[[ $(sudo -u postgres psql -Atc "SELECT pg_is_in_recovery()") == t ]] || { echo "already a primary" >&2; exit 1; }

echo "last replayed: $(sudo -u postgres psql -Atc "SELECT pg_last_wal_replay_lsn(), pg_last_xact_replay_timestamp()")"
pg_ctlcluster 16 main promote
for _ in $(seq 1 30); do
  [[ $(sudo -u postgres psql -Atc "SELECT pg_is_in_recovery()") == f ]] && break
  sleep 1
done
[[ $(sudo -u postgres psql -Atc "SELECT pg_is_in_recovery()") == f ]] || { echo "promotion did not finish" >&2; exit 1; }
echo "promoted: timeline $(sudo -u postgres psql -Atc "SELECT timeline_id FROM pg_control_checkpoint()")"

echo "pointing the worker at the local database"
sed -i 's/host=10\.99\.0\.2/host=127.0.0.1/' /opt/notes-stack/compose.yaml
( cd /opt/notes-stack && docker compose up -d --no-build worker )

echo "starting the API"
( cd /opt/notes-api-standby && docker compose up -d --no-build api )
for _ in $(seq 1 30); do curl -fsS -o /dev/null http://127.0.0.1:8000/health && break; sleep 1; done
curl -fsS http://127.0.0.1:8000/health; echo

echo "starting the tunnel connector"
systemctl start cloudflared-notes
echo "done in $((SECONDS - start)) s. Now: check the public URL, then plan the failback (7.4)."
EOF
amd2$ sudo chmod 750 /usr/local/sbin/promote-notes
```

Read it as a checklist: refuse without the fence flag; refuse if amd1 still answers; print the last replayed position (to compare with what amd1 had, see 7.1); promote; **wait** until the promotion finishes (it is not instant); repoint the worker (`host=127.0.0.1` uses the default `host all all 127.0.0.1/32 scram-sha-256` rule, and `notes_worker` has its password in the worker's `pgpass` already); start the API and check `/health`; only then start the tunnel connector so that traffic arrives when there is an API to receive it. Everything is in one place and ends in a number: seconds taken.

Staging is done. Test the pieces that you *can* test without failing over: `sudo docker compose config --quiet` in both directories, `sudo systemctl cat cloudflared-notes | head`, `bash -n /usr/local/sbin/promote-notes`.

### 6.5 The price of "no data loss" (an experiment)

Asynchronous replication means the primary can acknowledge a commit that the standby has not received yet. You can pay to close that window:

```bash
amd1$ sudo -u postgres psql -c "ALTER SYSTEM SET synchronous_standby_names = 'FIRST 1 (standby_amd2)'" -c "SELECT pg_reload_conf();"
```

(The name to use is the standby's `application_name`; with `-R` it defaults to the **walreceiver**, so check `SELECT application_name FROM pg_stat_replication;` and use that.) Now commits wait until the standby confirms. Insert a row: it works and is slightly slower. Then:

```bash
amd2$ sudo pg_ctlcluster 16 main stop
amd1$ time sudo -u notes psql -d notes -c "INSERT INTO notes (body) VALUES ('does this hang?');"
```

It **hangs**. With synchronous replication and a single standby, losing the standby stops the primary from committing anything. You bought "no loss on failover" and paid with "the primary also stops when the standby is down". With two machines you cannot have both automatically. Press `Ctrl-C` (the row is already committed *locally* and waiting), start amd2 again and watch the insert complete, then go back to asynchronous:

```bash
amd2$ sudo pg_ctlcluster 16 main start
amd1$ sudo -u postgres psql -c "ALTER SYSTEM RESET synchronous_standby_names;" -c "SELECT pg_reload_conf();"
```

We stay asynchronous. The consequence is a stated fact for the ticket: **a failover can lose the commits of the last moments** (normally well under a second of writes; more if the link is slow). Measure it: in 7.1 you compare the last row on each side.

## 7. Prove it works

### 7.1 An unplanned failover

First note the facts to compare. Start a writer on amd1 in a second console, so there is something to lose:

```bash
amd1$ for i in $(seq 1 100000); do sudo -u notes psql -d notes -Atqc "INSERT INTO notes (body) VALUES ('tick $i') RETURNING id" ; sleep 0.2; done
```

Let it run for a minute, then **kill amd1's database hard** while it is writing (and leave the container, which is now useless):

```bash
amd1$ sudo systemctl kill -s SIGKILL postgresql@16-main   # run this from a third console
```

(systemd may restart the crashed database by itself within seconds; for this drill treat the machine as dead anyway, and the fence step below stops it again.) Watch the writer fail, the probe from Task 07 start failing (`curl -s -o /dev/null -w '%{http_code}\n' https://notes.sevenx.com.np/health -H "CF-Access-Client-Id: <id>" -H "CF-Access-Client-Secret: <secret>"`), and start the clock. Then the runbook:

1. **Decide it is dead**, not slow. Can you reach amd1 at all (`ping 10.99.0.2` from amd2, the Oracle console)? Here you know. Write down the time.
2. **Fence amd1.** Stop it from coming back as a primary on its own. If you can reach it: `sudo systemctl mask --now postgresql@16-main` (mask makes systemd refuse to start it, even at boot). If you cannot, stop the VM in the Oracle Cloud console; that is the reliable fence.
3. **Run the script on amd2:** `sudo promote-notes --amd1-is-fenced`.
4. **Verify from outside:** the same `curl` as above, then POST a note.
5. **Compare the loss.** The last tick that **amd1** acknowledged is the last line your writer printed (it prints the `id`). The standby has what it replayed:

```bash
amd2$ sudo -u notes psql -d notes -Atc "SELECT max(id), (SELECT body FROM notes ORDER BY id DESC LIMIT 1) FROM notes;"
```

If your writer's last printed id is higher than the new primary's, the difference is the data lost in this failover: usually zero or one or two rows here, because the stream is nearly instant on a quiet database. (You can read amd1's copy after you start it again in 7.4 and decide what to do with those rows.)

Record the **RTO**, the time from "amd1 died" to "the public URL answers again" (mostly human time: noticing, deciding and fencing), and the **RPO**, the rows lost. Those are the numbers the ticket asked for.

### 7.2 A split that does not happen

Repeat the Problem D experiment with the runbook: leave amd1's PostgreSQL running and run the script without fencing:

```bash
amd2$ sudo promote-notes
amd2$ sudo promote-notes --amd1-is-fenced
```

The first is refused (no flag); the second is refused because amd1 **still answers on 5432**. The script blocks the mistake of "the machine is up". It does not claim to catch a network partition: that is the reason for the explicit flag and the Oracle console. Recognising its limit is part of the design.

### 7.3 Is the public service really on amd2?

```bash
amd2$ sudo docker compose -f /opt/notes-api-standby/compose.yaml ps
amd2$ sudo systemctl status cloudflared-notes --no-pager | head -5
amd2$ sudo journalctl -u cloudflared-notes -n 5 --no-pager
amd2$ sudo -u postgres psql -Atc "SELECT pg_is_in_recovery(), timeline_id FROM pg_control_checkpoint();"
```

Read `f` and a `timeline_id` of 2 or higher. The worker on amd2 keeps writing `note_stats`, now to the local primary.

### 7.4 Bring amd1 back as the standby (failback)

amd1 is repaired (start the VM or `sudo systemctl unmask postgresql@16-main`, but **do not start PostgreSQL**). It diverged from the new history, or it simply stopped: `pg_rewind` brings it back **without a full copy**, and it works now because `wal_log_hints` was on.

`pg_rewind` connects to the *source* (amd2) to read the changed blocks; it needs a role for that, with limited rights instead of a superuser:

```bash
amd2$ sudo -u postgres psql <<'SQL'
CREATE ROLE rewinder LOGIN;
\password rewinder
GRANT EXECUTE ON FUNCTION pg_ls_dir(text, boolean, boolean) TO rewinder;
GRANT EXECUTE ON FUNCTION pg_stat_file(text, boolean) TO rewinder;
GRANT EXECUTE ON FUNCTION pg_read_binary_file(text) TO rewinder;
GRANT EXECUTE ON FUNCTION pg_read_binary_file(text, bigint, bigint, boolean) TO rewinder;
SQL
amd2$ echo 'host postgres rewinder 10.99.0.2/32 scram-sha-256' | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
amd2$ sudo -u postgres psql -c "SELECT pg_reload_conf();"
```

On amd1 (PostgreSQL stopped), with a pgpass for both roles from amd2's address (`10.99.0.1:5432:*:replicator:...` and `...:rewinder:...`, mode 600, owner `postgres`):

```bash
amd1$ sudo systemctl is-active postgresql@16-main    # must say: inactive
amd1$ sudo -u postgres /usr/lib/postgresql/16/bin/pg_rewind --target-pgdata=/var/lib/postgresql/16/main \
  --source-server='host=10.99.0.1 user=rewinder dbname=postgres' --progress
```

| Piece | Meaning |
|---|---|
| `--target-pgdata` | The directory to repair: amd1's data directory. |
| `--source-server` | The *new* primary to copy from. |
| `--progress` | Print how much is being copied. |
| What it does | Reads amd1's WAL back to the point where the timelines forked, works out which blocks changed on the old side since then, and fetches those blocks (and any new files) from the source. A 430 MB cluster is little, but on a terabyte this is the difference between seconds and hours. |

Then make it a standby of amd2 (`standby.signal`, a `primary_conninfo` without a password, using pgpass; the slot on amd2 that amd1 will use, created first):

```bash
amd2$ sudo -u postgres psql -c "SELECT pg_create_physical_replication_slot('standby_amd1');"
amd1$ sudo -u postgres touch /var/lib/postgresql/16/main/standby.signal
amd1$ printf "primary_conninfo = 'host=10.99.0.1 user=replicator'\nprimary_slot_name = 'standby_amd1'\n" | sudo tee /etc/postgresql/16/main/conf.d/standby.conf >/dev/null
amd1$ sudo systemctl start postgresql@16-main
amd2$ sudo -u postgres psql -x -c "SELECT client_addr, state, replay_lag FROM pg_stat_replication;"
```

Now the roles are swapped: **amd2 is the primary and amd1 is its replica**. For this lab that is a perfectly good place to stay. (Moving back is a *planned switchover*: stop writes, wait for `replay_lsn` to equal `pg_current_wal_lsn()` so nothing is lost, stop the primary **cleanly**, promote the standby, move the API and the connector. Because it is planned and clean, no data is lost and no fence is needed. Practise it once if you have time; it uses the same script with the roles reversed.)

The things that are different now and that you must not forget: the old `amd1` config says `primary` in its `conf.d/` files and other tools (Task 05's backups, Task 06's release target for the API, the Task 07 exporters) still assume amd1 is the primary. That is the subject of section 8.

### 7.5 What does the standby cost?

```bash
amd2$ sudo systemctl status postgresql@16-main --no-pager | grep -E 'Memory|Tasks'
amd2$ free -m | sed -n 2,3p
```

Compare with the 250 MB monitoring budget of Task 07 and the 954 MB total.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The failover is a human with a script | Correct for two machines; with a third vote (even a small witness VM) it could be automatic, safely | 12 |
| The API image and the `.env` on amd2 go stale | The staged copy runs whatever was current when you prepared it | 09 |
| Backups, WAL archive, exporters and the release script assume amd1 is the primary | After a failover they back up an empty archive or fail | 09 |
| The WAL archive of Task 05 forks at a timeline switch | The new primary must archive too, to a place where timelines do not collide | 12 |
| Replica reads are not used | The standby is idle capacity; the API could read from it | later |
| There is no connection pooler or single endpoint | Clients are told the new address by editing files | later |
| All of this is typed by hand on both machines | Two machines drift; rebuilding is slow and error prone | 09 |
| A replica is not a backup | An accidental `DROP TABLE` replicates in milliseconds | 05 (keep it) |
| Both machines are in one provider and one region | A regional outage takes both | 12 |

## 9. Read more

- High availability, load balancing and replication (the overview): https://www.postgresql.org/docs/16/high-availability.html
- Log-shipping standby servers and streaming replication: https://www.postgresql.org/docs/16/warm-standby.html
- Hot standby and its restrictions: https://www.postgresql.org/docs/16/hot-standby.html
- Replication slots and `max_slot_wal_keep_size`: https://www.postgresql.org/docs/16/warm-standby.html#STREAMING-REPLICATION-SLOTS and https://www.postgresql.org/docs/16/runtime-config-replication.html
- `pg_basebackup`: https://www.postgresql.org/docs/16/app-pgbasebackup.html
- `pg_rewind` and its requirements: https://www.postgresql.org/docs/16/app-pgrewind.html
- `pg_hba.conf` and the `replication` keyword: https://www.postgresql.org/docs/16/auth-pg-hba-conf.html
- `.pgpass`: https://www.postgresql.org/docs/16/libpq-pgpass.html
- Synchronous replication and its trade-offs: https://www.postgresql.org/docs/16/warm-standby.html#SYNCHRONOUS-REPLICATION
- Failover and timelines: https://www.postgresql.org/docs/16/continuous-archiving.html#BACKUP-TIMELINES
- `pg_stat_replication` and `pg_replication_slots`: https://www.postgresql.org/docs/16/monitoring-stats.html#MONITORING-PG-STAT-REPLICATION-VIEW and https://www.postgresql.org/docs/16/view-pg-replication-slots.html
- Debian/Ubuntu `pg_ctlcluster` (`promote`): https://manpages.debian.org/pg_ctlcluster
- Cloudflare Tunnel replicas (several connectors, one tunnel): https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/configure-tunnels/tunnel-availability/
- Patroni (automatic failover with a distributed consensus store): https://patroni.readthedocs.io/ and repmgr: https://repmgr.org/
- Split-brain and fencing (concept): https://en.wikipedia.org/wiki/Split-brain_(computing) and https://en.wikipedia.org/wiki/STONITH

## 10. Undo (return to the end of Task 07)

Choose which machine should be the primary again. If amd2 is the primary now, do the planned switchover of section 7.4 first, or accept a re-copy of amd2 from amd1 (stop everything, then):

```bash
amd2$ sudo systemctl stop cloudflared-notes; cd /opt/notes-api-standby && sudo docker compose down
amd2$ sudo sed -i 's/host=127\.0\.0\.1 dbname=notes user=notes_worker/host=10.99.0.2 dbname=notes user=notes_worker/' /opt/notes-stack/compose.yaml && (cd /opt/notes-stack && sudo docker compose up -d --no-build worker)
amd2$ sudo systemctl disable --now postgresql@16-main; sudo pg_dropcluster 16 main
amd2$ sudo rm -rf /opt/notes-api-standby /etc/cloudflared-notes /etc/systemd/system/cloudflared-notes.service /etc/systemd/system/postgresql@16-main.service.d /usr/local/sbin/promote-notes /var/lib/postgresql/.pgpass
amd2$ sudo iptables -D INPUT -i wg0 -s 10.99.0.2 -p tcp --dport 5432 -j ACCEPT; sudo userdel notes
amd1$ sudo rm -f /etc/postgresql/16/main/conf.d/standby.conf /var/lib/postgresql/16/main/standby.signal /usr/local/bin/repl-metrics.sh /var/lib/postgresql/.pgpass
amd1$ sudo -u postgres psql -c "SELECT pg_drop_replication_slot('standby_amd2');" -c "DROP ROLE replicator;"
amd1$ sudo sed -i '/^host replication replicator/d' /etc/postgresql/16/main/pg_hba.conf
amd1$ sudo systemctl restart postgresql@16-main
```

(That last restart is another short outage for every database on amd1. `DROP ROLE rewinder` on amd2 before you drop its cluster if you keep it.) In Cloudflare, nothing needs changing: the tunnel keeps its one connector on amd1. Remove the `StandbyNotStreaming` and `StandbyFarBehind` rules if you want Task 07's alert list back, and put back the original `ExecStart` in `notes-metrics.service`.
