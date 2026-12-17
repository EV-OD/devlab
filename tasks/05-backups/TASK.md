---
id: 05
title: Someone dropped a table
summary: Make backups that survive losing amd1, that you have actually restored, and that can bring the database back to the minute before a mistake.
runs_on: amd1, amd2, cloudflare
asked_by: Dana, platform lead
minutes: 150
---

# Task 05: Someone dropped a table

## 1. The ticket

> Yesterday a teammate ran `DROP TABLE` on the wrong database. We got lucky: it was
> a copy. Next time it will not be. Set up backups for the notes database. They must
> survive us losing amd1 completely, and I want to know we can restore, not hope.
> If someone breaks something at 14:07, I want the data as it was at 14:06.

Why this matters: nearly everyone has backups until the day they try to restore.
The questions that matter are *how much can we lose* (the **RPO**, recovery point
objective) and *how long until we are back* (the **RTO**, recovery time objective),
and the only honest way to answer them is to run the restore.

Done means:
- Backups live **outside amd1**, in Cloudflare R2, and are encrypted.
- A restore has been done on a **different machine** (amd2) using only what is in R2 and a key.
- The database can be recovered to a chosen minute, proven with a table you deliberately drop.
- Old backups are removed automatically, and a broken backup job is noticeable.

Prerequisites: Tasks 01 and 03 are finished: PostgreSQL 16 runs natively on amd1 with
the `notes` database. (Task 04 does not change the database.) Open a console on amd1 and one on amd2.

## 2. Before you touch anything

```bash
amd1$ sudo -u postgres psql -Atc "SELECT name || ' = ' || setting FROM pg_settings WHERE name IN ('wal_level','archive_mode','archive_command','archive_timeout','max_wal_senders','data_directory') ORDER BY 1;"
amd1$ sudo -u postgres psql -c "SELECT datname, pg_size_pretty(pg_database_size(datname)) FROM pg_database ORDER BY pg_database_size(datname) DESC;"
amd1$ df -h / /var/lib/postgresql /var/backups
amd1$ ls /var/backups | head
amd1$ sudo ls /etc/cron.d; crontab -l 2>&1 | head -3
amd1$ command -v rclone age || echo "neither installed yet"
amd1$ date -u; timedatectl | grep 'Time zone'
```

| Command | What it tells you |
|---|---|
| `psql -Atc "..."` | `-A` unaligned output, `-t` rows only with no headers, `-c` one command. Good for scripts and short answers. |
| `pg_settings` query | `archive_mode = off`: the server keeps no continuous log of changes for outsiders. `wal_level = replica` is already enough for archiving. |
| `pg_database_size` | Sizes of every database in the cluster. A *physical* backup copies **all of them**, not just `notes`. Remember that. |
| `df -h / /var/lib/postgresql /var/backups` | All three paths show the same device. There is one disk. |
| `date -u`; `timedatectl` | The time in UTC, and the server time zone. Point-in-time recovery needs an unambiguous time, so you will use UTC with an explicit `+00`. |

## 3. Attempt 1: the obvious way

A nightly `pg_dump` from cron into a directory on the server.

### 3.1 The first version

```bash
amd1$ sudo mkdir -p /var/backups/notes
amd1$ echo '0 2 * * * pg_dump notes > /var/backups/notes/notes-$(date +%F).sql' | sudo tee /etc/cron.d/notes-backup
```

Reading it: `0 2 * * *` means minute 0, hour 2, every day (02:00 each night). `pg_dump notes`
writes the database as SQL text, `>` sends it to a file, `$(date +%F)` puts today's date
in the name (`%F` is `YYYY-MM-DD`). Files in `/etc/cron.d/` need a *user* field before the
command, and this line has none. Keep reading.

## 4. What goes wrong

### Problem A: cron does not run it

Run the exact command the way cron would, as root with a minimal environment:

```bash
amd1$ sudo env -i /bin/sh -c 'pg_dump notes > /tmp/test.sql'; echo "exit=$?"
```

Several things are wrong at once:

- `/etc/cron.d` lines must contain a user name between the schedule and the command. Without one, cron ignores or rejects the line (check `journalctl -u cron -n 10` or `sudo grep CRON /var/log/syslog`).
- Run as root, `pg_dump` asks Postgres for role `root`: `FATAL: role "root" does not exist`. The peer authentication from Task 01 means the OS user must match a role.
- `%` is special in a crontab: it ends the command and starts standard input. `date +%F` is cut off at `%`, and the file is named something like `notes-$(date +`. It must be written `\%F`.
- Cron's `PATH` is tiny, so a program not in `/usr/bin` is simply "not found".

A first fix: run as `postgres` and escape the percent sign.

```bash
amd1$ echo '0 2 * * * postgres pg_dump notes > /var/backups/notes/notes-$(date +\%F).sql' | sudo tee /etc/cron.d/notes-backup
amd1$ sudo chown postgres: /var/backups/notes
```

The field `postgres` is the user. Now run the command once by hand, as cron would:

```bash
amd1$ sudo -u postgres sh -c 'pg_dump notes > /var/backups/notes/notes-test.sql'; ls -l /var/backups/notes/
```

### Problem B: a failed backup looks like a backup

```bash
amd1$ sudo -u postgres sh -c 'pg_dump nosuchdb > /var/backups/notes/bad.sql'; echo "exit=$?"
amd1$ ls -l /var/backups/notes/bad.sql
```

`pg_dump` prints an error and exits non-zero, but the shell had *already* created
`bad.sql`, empty, before the program ran (`>` truncates first). Tomorrow
`ls` shows a file with last night's date. Nobody reads cron's local mail. You discover it on the day you need it.

### Problem C: the restore "works" but is broken

```bash
amd1$ sudo -u postgres createdb notes_check
amd1$ sudo -u postgres psql -d notes_check -f /var/backups/notes/notes-test.sql >/dev/null; echo "first restore exit=$?"
amd1$ sudo -u postgres psql -d notes_check -f /var/backups/notes/notes-test.sql 2>&1 | grep -c ERROR; echo "second restore exit=${PIPESTATUS[0]}"
```

The first restore into an empty database is fine. The second prints dozens of `ERROR:  relation "notes" already exists` lines, and **the exit code is still 0**. By default `psql` keeps going after an error and reports success. A script that checks the exit code concludes the restore worked.

Two more traps you can only see on a *different* machine. A plain SQL dump contains no roles, so restoring it elsewhere fails on `role "notes" does not exist`; roles are *global objects* and `pg_dump` skips them (`pg_dumpall --globals-only` saves them). And you only get to find that out at 3 a.m. during an incident.

### Problem D: what this actually protects against

```bash
amd1$ ls -l /var/backups/notes/
amd1$ df --output=source,target /var/backups/notes /var/lib/postgresql
```

Same device, same machine. Delete the VM, lose the disk, or get ransomware, and the database *and* its backups go together. And the timing: a drop at 14:07 can be repaired only back to **02:00**, so **12 hours of notes are gone** (RPO up to 24 hours). If the drop happens at 01:59 and the dump at 02:00 writes `notes-<date>.sql`, you have two bad files and yesterday's.

Clean up the test files:

```bash
amd1$ sudo rm -f /etc/cron.d/notes-backup /var/backups/notes/*.sql && sudo -u postgres dropdb notes_check
```

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Cron job silently does nothing | Cron's environment, user and `%` rules differ from a login shell | Test jobs in the environment they will run in, or use systemd timers and journal logs |
| Empty "backup" file | The shell opens the output file before the program runs | Write to a temporary name, check it, then rename |
| Half-restored database, exit 0 | Tools default to "keep going" | Make failures loud (`ON_ERROR_STOP`, `--exit-on-error`) |
| Restore fails on another machine | Roles are not in a database dump | A backup is only complete if you know what it leaves out |
| Lost together with the server | Same machine and disk | Backups must fail independently of the thing they protect |
| 12 hours lost | Once a day is the best a dump can do | A daily snapshot cannot give minute-level recovery |

Two different tools solve two different problems:

- **Logical backup** (`pg_dump`): SQL or a custom archive of one database. Easy to restore
  into any version or a single table, but only a snapshot.
- **Physical backup + WAL archive**: a copy of the data files plus every change since,
  shipped continuously. Larger, restores a whole cluster, but can stop at *any moment*.

You need both: a physical archive for "go back to 14:06", and logical dumps as an
independent safety net you can open on any machine.

## 6. Attempt 2: the better way

### 6.0 Cloudflare R2: a bucket and two keys

1. Cloudflare dashboard → **R2 Object Storage**. (R2 may ask for a payment method before it
   enables; its free allowance of 10 GB stored is far more than this lab needs. Set a billing alert anyway.)
2. *Create bucket*: name `devlab-pg-backups`.
3. R2 → *Manage API Tokens* → *Create API token*. Create **two**:
   - `pg-backup-write`: permission **Object Read & Write**, scoped to that bucket only. For amd1.
   - `pg-backup-read`: permission **Object Read only**, same bucket. For the restore machine (amd2).
4. Each shows an **Access Key ID** and **Secret Access Key** once. Also note your **Account ID** (the endpoint is
   `https://<account id>.r2.cloudflarestorage.com`). Copy them somewhere you can paste from for the next minutes, then discard.

Why two tokens: the machine that is being backed up should be able to *add* backups but a stolen restore key should never be able to delete or overwrite them. The restore machine only needs to read.

Back in the bucket → *Settings* → **Object lifecycle rules** → add three rules (prefix → delete after):
`logical/` 14 days, `base/` 8 days, `wal/` 9 days. Expiry is done by R2 itself, so it keeps working if amd1 is gone. (WAL must live a little longer than the oldest base backup you keep, otherwise the oldest base would have no WAL to replay.)

### 6.1 Tools and the credentials file (on amd1)

```bash
amd1$ sudo apt install -y rclone age
amd1$ sudo install -d -m 750 -o root -g postgres /etc/pg-backup
amd1$ sudo install -m 640 -o root -g postgres /dev/null /etc/pg-backup/env
amd1$ read -rp 'Account ID: ' ACC; read -rp 'Bucket: ' BKT; read -rp 'Access key ID: ' AK; read -rsp 'Secret access key: ' SK; echo
amd1$ sudo tee /etc/pg-backup/env >/dev/null <<EOF
export BUCKET=$BKT
export RCLONE_CONFIG_R2_TYPE=s3
export RCLONE_CONFIG_R2_PROVIDER=Cloudflare
export RCLONE_CONFIG_R2_ACCESS_KEY_ID=$AK
export RCLONE_CONFIG_R2_SECRET_ACCESS_KEY=$SK
export RCLONE_CONFIG_R2_ENDPOINT=https://$ACC.r2.cloudflarestorage.com
export RCLONE_CONFIG_R2_NO_CHECK_BUCKET=true
EOF
amd1$ unset ACC BKT AK SK
```

- `rclone` is a command-line tool that speaks to dozens of storage services; R2 is S3-compatible. `age` is a small file-encryption tool.
- The directory and file are readable by root and group `postgres` only (mode 750 / 640): the backup scripts run as `postgres` and the access key must not be world-readable. The file is created **empty with the final mode first**, then written, so it is never briefly readable by others.
- `read -rsp` reads the secret without echoing it, so it never reaches your shell history.
- Because the heredoc delimiter `EOF` is *unquoted*, the shell expands `$AK` and friends while writing. `unset` clears them afterwards.
- `RCLONE_CONFIG_R2_*` define an rclone "remote" named `r2` entirely from environment variables, so there is no separate rclone config file to protect.
- `NO_CHECK_BUCKET=true` matters: before uploading, rclone normally tries to *create* the bucket. A token scoped to one bucket may not create buckets, and R2 answers `AccessDenied` (HTTP 403), even though the upload itself would have been allowed. Remove the line later to see that error.

Test it:

```bash
amd1$ sudo -u postgres bash -c '. /etc/pg-backup/env; echo hello | rclone rcat "r2:$BUCKET/test/hello.txt" && rclone lsf "r2:$BUCKET/test/" && rclone deletefile "r2:$BUCKET/test/hello.txt"'
```

`sudo -u postgres bash -c '...'` runs the quoted script as the user that will run the real jobs. `. /etc/pg-backup/env` loads the variables. `rcat` uploads standard input as a file; `lsf` lists; `deletefile` removes the test object. (The write token may be refused delete if you scoped it more tightly: that is fine, ignore that last error.)

### 6.2 The encryption key (on amd2, not amd1)

Backups contain every note and password hash. Encrypt them before they leave the machine, **with a key that amd1 cannot use to read them back**: `age` is asymmetric, so amd1 only holds the *public* half.

```bash
amd2$ sudo apt install -y age
amd2$ age-keygen -o ~/pg-backup.key
```

It prints `Public key: age1...`. Copy that line (the *public* key is safe to paste anywhere). The file `~/pg-backup.key` is the *private* key. **Copy it into your password manager now.** If you lose it, every backup becomes unreadable noise. If amd2 is lost, the key goes with it unless you saved it somewhere else.

Put the public key on amd1:

```bash
amd1$ read -rp 'age public key: ' PK; echo "export AGE_RECIPIENT=$PK" | sudo tee -a /etc/pg-backup/env >/dev/null; unset PK
```

`tee -a` appends to the file without replacing it.

### 6.3 Dumps you can trust (on amd1)

Create `/usr/local/bin/pg-logical-backup.sh`:

```bash
amd1$ sudo tee /usr/local/bin/pg-logical-backup.sh >/dev/null <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
. /etc/pg-backup/env
stamp=$(date -u +%Y%m%dT%H%M%SZ)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
pg_dump -Fc --dbname=notes --file="$tmp/notes.dump"
pg_restore --list "$tmp/notes.dump" > /dev/null
pg_dumpall --globals-only > "$tmp/globals.sql"
tar -C "$tmp" -cf - notes.dump globals.sql \
  | age -r "$AGE_RECIPIENT" \
  | rclone rcat --s3-chunk-size 5M --s3-upload-concurrency 1 "r2:$BUCKET/logical/$stamp.tar.age"
echo "logical backup ok: $stamp"
EOF
amd1$ sudo chmod 755 /usr/local/bin/pg-logical-backup.sh
```

| Line | Why |
|---|---|
| `set -euo pipefail` | `-e` stop at the first failing command, `-u` unset variables are errors, `-o pipefail` a pipeline fails if **any** stage fails. Without `pipefail`, a failing `rclone` at the end of a pipe could be hidden by a succeeding `age`. |
| `mktemp -d` + `trap ... EXIT` | A private temp directory, deleted however the script ends (success, failure, Ctrl-C). |
| `pg_dump -Fc --file=...` | `-Fc` is the *custom* format: compressed, and `pg_restore` can restore selected tables. `--file` writes only on success of the connection, unlike `>`. |
| `pg_restore --list` | Reads the archive's table of contents. A truncated or corrupt dump fails here, **before** anything is uploaded. |
| `pg_dumpall --globals-only` | Roles and tablespaces, the part `pg_dump` leaves out (Problem C). |
| `tar ... \| age -r ... \| rclone rcat` | One streaming pipeline: bundle, encrypt for the public key, upload. The data is never stored unencrypted off the machine. |
| `--s3-chunk-size 5M --s3-upload-concurrency 1` | Caps rclone's upload buffers (4 × 5 MB by default is fine, but this keeps it to ~5 MB). On a 954 MB machine, memory use is a design input. |

Run it under systemd instead of cron. Both files below go in `/etc/systemd/system/`:

```bash
amd1$ sudo tee /etc/systemd/system/pg-logical-backup.service >/dev/null <<'EOF'
[Unit]
Description=Encrypted pg_dump of notes to R2
After=postgresql.service network-online.target
Wants=network-online.target

[Service]
Type=oneshot
User=postgres
ExecStart=/usr/local/bin/pg-logical-backup.sh
Nice=10
EOF
amd1$ sudo tee /etc/systemd/system/pg-logical-backup.timer >/dev/null <<'EOF'
[Unit]
Description=Nightly logical backup

[Timer]
OnCalendar=*-*-* 02:00:00 UTC
RandomizedDelaySec=10min
Persistent=true

[Install]
WantedBy=timers.target
EOF
amd1$ sudo systemctl daemon-reload && sudo systemctl enable --now pg-logical-backup.timer
amd1$ sudo systemctl start pg-logical-backup.service && journalctl -u pg-logical-backup -n 5 --no-pager
amd1$ systemctl list-timers pg-logical-backup --no-pager
```

- `Type=oneshot` means "run to completion"; systemd marks it **failed** if the script exits non-zero, which you can see with `systemctl --failed`, unlike cron.
- `Persistent=true` runs a missed job (the machine was off at 02:00) at the next boot.
- `RandomizedDelaySec` spreads start times. `%` is not special in unit files, and the output lands in the journal.
- Start it once by hand to test, since a backup you have never run is a rumour.

### 6.4 Continuous archive: WAL shipping (on amd1)

PostgreSQL records every change in the **write-ahead log (WAL)**, 16 MB files, before applying it.
If you keep every WAL file since a base copy of the data, you can replay changes up to any moment.

`/usr/local/bin/pg-wal-archive.sh`:

```bash
amd1$ sudo tee /usr/local/bin/pg-wal-archive.sh >/dev/null <<'EOF'
#!/usr/bin/env bash
# Called by PostgreSQL as: pg-wal-archive.sh %p %f   (full path, file name)
set -euo pipefail
. /etc/pg-backup/env
gzip -c "$1" \
  | age -r "$AGE_RECIPIENT" \
  | rclone rcat --s3-chunk-size 5M --s3-upload-concurrency 1 "r2:$BUCKET/wal/$2.gz.age"
EOF
amd1$ sudo chmod 755 /usr/local/bin/pg-wal-archive.sh
```

Postgres treats **exit code 0 as "this file is safely stored"** and then recycles it. Exit non-zero and it keeps the file and retries. That is why `pipefail` is not optional here: a silent failure would let Postgres delete WAL you do not actually have.
`gzip` first: a segment closed early by a timeout is still 16 MB, mostly zeros, and compresses to a few KB.

Turn it on:

```bash
amd1$ sudo -u postgres psql <<'SQL'
ALTER SYSTEM SET archive_mode = 'on';
ALTER SYSTEM SET archive_command = '/usr/local/bin/pg-wal-archive.sh %p %f';
ALTER SYSTEM SET archive_timeout = '300';
SQL
amd1$ sudo -u postgres psql -Atc "SELECT name, setting, pending_restart FROM pg_settings WHERE name IN ('archive_mode','archive_command','archive_timeout');"
```

`archive_mode` is read at start-up only: `pending_restart` is `t` for it. Like Task 03, it needs a **restart**, a short outage for every database on amd1 (`demo`, `manhwa` too). Do it when you have agreed a moment:

```bash
amd1$ sudo systemctl restart postgresql@16-main
amd1$ sudo -u postgres psql -c "SELECT pg_switch_wal();" -c "SELECT * FROM pg_stat_archiver;"
```

- `archive_timeout = 300`: if anything changed in the last 5 minutes, close the current segment so it gets archived. That caps the data you can lose at about 5 minutes, even on a quiet database.
- `pg_switch_wal()` closes the current segment now so you can watch it ship.
- `pg_stat_archiver` shows `archived_count`, `last_archived_wal`, and `failed_count`. If `failed_count` climbs, read `journalctl -u postgresql@16-main` or `/var/log/postgresql/postgresql-16-main.log`.

**What if archiving breaks?** Try it deliberately for one minute. Edit the bucket name in `/etc/pg-backup/env` to a wrong one, run `SELECT pg_switch_wal();` a few times, and watch:

```bash
amd1$ sudo -u postgres psql -Atc "SELECT failed_count, last_failed_wal FROM pg_stat_archiver;"
amd1$ sudo du -sh /var/lib/postgresql/16/main/pg_wal
```

Postgres refuses to delete WAL that failed to archive, so `pg_wal` grows until the disk is full, and then **the database stops**. A broken backup becomes an outage. Fix the bucket name and it uploads the backlog. Two lessons: monitor `pg_stat_archiver.failed_count` (Task 07), and know that archiving is a promise.

### 6.5 Base backups (on amd1)

A base backup is the starting copy that WAL is replayed onto:

```bash
amd1$ sudo tee /usr/local/bin/pg-base-backup.sh >/dev/null <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
. /etc/pg-backup/env
stamp=$(date -u +%Y%m%dT%H%M%SZ)
pg_basebackup -D - -F tar -X none -c fast \
  | gzip \
  | age -r "$AGE_RECIPIENT" \
  | rclone rcat --s3-chunk-size 5M --s3-upload-concurrency 1 "r2:$BUCKET/base/$stamp.tar.gz.age"
psql -qAt -c "SELECT pg_switch_wal();" > /dev/null
echo "base backup ok: $stamp"
EOF
amd1$ sudo chmod 755 /usr/local/bin/pg-base-backup.sh
```

| Piece | Meaning |
|---|---|
| `pg_basebackup -D - -F tar` | Take a physical copy of the running cluster, as a tar stream on standard output (`-D -`). It runs while the database is in use. It uses a *replication* connection; the Debian default `local replication all peer` rule allows `postgres` over the socket. |
| `-X none` | Do not include WAL in the backup: the archive provides it. |
| `-c fast` | Start immediately with a fast checkpoint instead of waiting up to a few minutes for a spread-out one. |
| `psql ... pg_switch_wal()` | The backup is only usable once the WAL up to its *end* point is archived. Forcing a switch ships that last segment now, not in 5 minutes. |

A systemd service and timer like the logical one (`pg-base-backup.service` / `.timer`, `OnCalendar=*-*-* 03:00:00 UTC`, `User=postgres`). Create them by copying the two unit files from 6.3 and changing the description, script path and time, then:

```bash
amd1$ sudo systemctl daemon-reload && sudo systemctl enable --now pg-base-backup.timer
amd1$ sudo systemctl start pg-base-backup.service && journalctl -u pg-base-backup -n 5 --no-pager
amd1$ sudo -u postgres bash -c '. /etc/pg-backup/env; rclone lsf -R --format "sp" "r2:$BUCKET/"'
```

`lsf -R --format "sp"` lists every object recursively with size and path. You should see `base/`, `logical/` and a growing `wal/`.

## 7. Prove it works

The only proof of a backup is a restore. Recovery replays WAL on top of a base backup taken *before* your target time, so first make sure one exists that is older than the experiment (the one from 6.5 is fine). Then create a fire to put out. On **amd1**:

```bash
amd1$ sudo -u notes psql -d notes <<'SQL'
CREATE TABLE ledger (id serial PRIMARY KEY, entry text NOT NULL, at timestamptz DEFAULT now());
INSERT INTO ledger (entry) SELECT 'row ' || g FROM generate_series(1, 500) g;
SQL
amd1$ sleep 20; sudo -u postgres psql -Atc "SELECT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || '+00';"
```

Write down that timestamp: it is your **good moment** (`T_GOOD`). Wait a few seconds, then the accident:

```bash
amd1$ sleep 10; sudo -u notes psql -d notes -c "DROP TABLE ledger;"
amd1$ sudo -u postgres psql -c "SELECT pg_switch_wal();"
```

Pretend you only now notice. Try the easy route first, the nightly dump: the table is not in last night's file, or only in the logical backup taken *before* you created it. That is Problem D, live. Use point-in-time recovery.

### Restore on amd2, from nothing but R2 and the key

```bash
amd2$ sudo apt install -y rclone age postgresql-16
amd2$ sudo pg_dropcluster --stop 16 main
amd2$ sudo pg_createcluster 16 restore -p 5433 --start-conf=manual
amd2$ sudo rm -rf /var/lib/postgresql/16/restore && sudo install -d -m 700 -o postgres -g postgres /var/lib/postgresql/16/restore
```

`apt` installs and starts a default cluster; `pg_dropcluster` removes it so the machine has no stale database. `pg_createcluster 16 restore -p 5433` creates a new, empty cluster named `restore` on port 5433 with Debian's config under `/etc/postgresql/16/restore/`. Its data directory is then emptied (mode 700, owner postgres are mandatory: Postgres refuses to start otherwise).

Give amd2 the **read-only** token and the private key, the same way as 6.1, but with the `pg-backup-read` credentials, and put the key where the `postgres` user can read it:

```bash
amd2$ sudo install -d -m 750 -o root -g postgres /etc/pg-backup
amd2$ sudo install -m 640 -o root -g postgres /dev/null /etc/pg-backup/env
amd2$ read -rp 'Account ID: ' ACC; read -rp 'Bucket: ' BKT; read -rp 'READ-ONLY access key ID: ' AK; read -rsp 'Secret access key: ' SK; echo
amd2$ sudo tee /etc/pg-backup/env >/dev/null <<EOF
export BUCKET=$BKT
export RCLONE_CONFIG_R2_TYPE=s3
export RCLONE_CONFIG_R2_PROVIDER=Cloudflare
export RCLONE_CONFIG_R2_ACCESS_KEY_ID=$AK
export RCLONE_CONFIG_R2_SECRET_ACCESS_KEY=$SK
export RCLONE_CONFIG_R2_ENDPOINT=https://$ACC.r2.cloudflarestorage.com
export RCLONE_CONFIG_R2_NO_CHECK_BUCKET=true
EOF
amd2$ unset ACC BKT AK SK
amd2$ sudo install -m 640 -o root -g postgres ~/pg-backup.key /etc/pg-backup/age.key
```

The script PostgreSQL will call to fetch WAL during recovery:

```bash
amd2$ sudo tee /usr/local/bin/pg-wal-fetch.sh >/dev/null <<'EOF'
#!/usr/bin/env bash
# Called by PostgreSQL as: pg-wal-fetch.sh %f %p   (file name, destination path)
set -uo pipefail
. /etc/pg-backup/env
if rclone cat "r2:$BUCKET/wal/$1.gz.age" | age -d -i /etc/pg-backup/age.key | gunzip > "$2"; then
  exit 0
fi
rm -f "$2"
exit 1
EOF
amd2$ sudo chmod 755 /usr/local/bin/pg-wal-fetch.sh
```

During recovery Postgres asks for one segment after another. A non-zero exit means "that file does not exist": that is how it learns it reached the end of the archive. So the script must exit non-zero for a missing file *and* remove any half-written output.

Fetch and unpack the newest base backup (`rclone lsf` lists names in order, `tail -1` takes the last):

```bash
amd2$ sudo -u postgres bash -c '. /etc/pg-backup/env; rclone lsf "r2:$BUCKET/base/" | sort | tail -3'
amd2$ time sudo -u postgres bash -c '. /etc/pg-backup/env; set -o pipefail; f=$(rclone lsf "r2:$BUCKET/base/" | sort | tail -1); echo "using $f"; rclone cat "r2:$BUCKET/base/$f" | age -d -i /etc/pg-backup/age.key | gunzip | tar -xf - -C /var/lib/postgresql/16/restore'
```

`set -o pipefail` again: without it a failed download would still end in a "successful" empty unpack.

Now the part that has hurt people the most. The extracted `postgresql.auto.conf` is a copy of **amd1's** settings from Task 03 and 6.4: it says `archive_mode = on`, the same `archive_command`, and `listen_addresses = 'localhost,10.99.0.2'`. If you started this clone as it is, it would (a) fail to start, because `10.99.0.2` is not an address on amd2, and (b) once running, **ship its own WAL into the production archive**, under the same file names, mixing two timelines in the bucket you rely on. Replace the file entirely:

```bash
amd2$ sudo -u postgres tee /var/lib/postgresql/16/restore/postgresql.auto.conf >/dev/null <<'EOF'
archive_mode = off
listen_addresses = 'localhost'
shared_buffers = 32MB
restore_command = '/usr/local/bin/pg-wal-fetch.sh %f %p'
recovery_target_time = '<T_GOOD>'
recovery_target_action = 'pause'
EOF
amd2$ sudo -u postgres touch /var/lib/postgresql/16/restore/recovery.signal
```

Replace `<T_GOOD>` with your timestamp, for example `2026-12-17 14:06:30+00`.

| Setting | Meaning |
|---|---|
| `archive_mode = off` | The clone must never write to the production archive. |
| `shared_buffers = 32MB` | Postgres' own cache, kept small on a 954 MB machine for the drill. |
| `restore_command` | How to get a WAL file by name. `%f` file name, `%p` where to put it. |
| `recovery_target_time` | Stop replaying at the last commit **at or before** this time. Always give an explicit offset (`+00`). |
| `recovery_target_action = 'pause'` | At the target, stop and wait so you can look before making it permanent. The default is also `pause`, but writing it down makes the intent visible. |
| `recovery.signal` | An empty file whose existence tells Postgres "start in recovery mode, then replay WAL". |

Start it and read the log:

```bash
amd2$ sudo pg_ctlcluster 16 restore start
amd2$ sudo tail -n 30 /var/log/postgresql/postgresql-16-restore.log
```

You want `starting point-in-time recovery to 2026-...`, a series of `restored log file "..." from archive`, and finally `recovery stopping before commit of transaction ...` and `pausing at the end of recovery`. Then look:

```bash
amd2$ sudo -u postgres psql -p 5433 -d notes -Atc "SELECT pg_is_in_recovery(), count(*), min(at), max(at) FROM ledger;"
```

`t|500|...`: the instance is still in recovery (read-only), and all 500 rows of the table you dropped are back. If `ledger` does not exist, you stopped too early (the target is before the table was created); if you had picked a time after the `DROP`, it would again be missing: move `recovery_target_time`, then restart the cluster. Once satisfied:

```bash
amd2$ sudo -u postgres psql -p 5433 -c "SELECT pg_wal_replay_resume();"
```

That promotes the clone to a normal read-write server on a new *timeline*, so it can never be confused with the old history. In a real incident you would now `pg_dump -t ledger` from this clone and load that table into production, rather than switching production to it.

Finally clean up the clone, and check the independent safety net too:

```bash
amd2$ sudo pg_dropcluster --stop 16 restore
amd1$ sudo -u postgres createdb notes_check
amd1$ sudo -u postgres bash -c '. /etc/pg-backup/env; set -o pipefail; f=$(rclone lsf "r2:$BUCKET/logical/" | sort | tail -1); rclone cat "r2:$BUCKET/logical/$f" | age -d -i /etc/pg-backup/age.key | tar -xOf - notes.dump | pg_restore --dbname=notes_check --exit-on-error && echo "logical restore ok"'
amd1$ sudo -u postgres dropdb notes_check
```

(That last restore needs the private key on amd1; for a rehearsal copy it there temporarily and remove it, or run the same pipeline on amd2 against a scratch database. Production should never hold the key.) `--exit-on-error` stops at the first SQL error, the opposite of Problem C.

Write down the numbers you measured: how long the base download and unpack took (`time`), how long WAL replay took, and what the **RPO** (about 5 minutes: `archive_timeout`) and **RTO** (the total time from "go" to "data visible") were. Those are the answers to the ticket's questions.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| Nobody is told when a backup fails | `systemctl --failed` is only useful if you look; a stuck archive fills the disk | 07 |
| The private key lives in one place you have to remember | Lose it and every backup is useless; no procedure covers who has it | 10 |
| Everything was typed by hand on two machines | Rebuilding amd1 means redoing sections 6.1–6.5 | 09 |
| The base backup includes every database on the server | `demo` and `manhwa` are in your notes backup, and you can't restore only `notes` physically | 08 |
| Restore is a long manual procedure | At 3 a.m. under stress, a script you tested beats a page of commands | 12 |
| Restoring needs amd2 and an hour | If amd1 dies, there is no ready standby; downtime equals restore time | 08 |
| Home-made archive scripts | They work, but tools like `pgBackRest` and `WAL-G` add retries, parallelism, checksums and integrity checks | later |
| R2 is a single provider | A fresh account problem takes backups and production's data with it | 12 |

## 9. Read more

- Continuous archiving and point-in-time recovery: https://www.postgresql.org/docs/16/continuous-archiving.html
- `archive_command` and archive settings: https://www.postgresql.org/docs/16/runtime-config-wal.html#RUNTIME-CONFIG-WAL-ARCHIVING
- Recovery target settings: https://www.postgresql.org/docs/16/runtime-config-wal.html#RUNTIME-CONFIG-WAL-RECOVERY-TARGET
- `pg_basebackup`: https://www.postgresql.org/docs/16/app-pgbasebackup.html
- `pg_dump`, `pg_restore`, `pg_dumpall`: https://www.postgresql.org/docs/16/app-pgdump.html, https://www.postgresql.org/docs/16/app-pgrestore.html, https://www.postgresql.org/docs/16/app-pg-dumpall.html
- `pg_stat_archiver`: https://www.postgresql.org/docs/16/monitoring-stats.html#MONITORING-PG-STAT-ARCHIVER-VIEW
- Debian/Ubuntu cluster tools (`pg_createcluster`, `pg_ctlcluster`): https://manpages.debian.org/pg_createcluster
- Cloudflare R2 overview and S3 compatibility: https://developers.cloudflare.com/r2/
- R2 API tokens and permissions: https://developers.cloudflare.com/r2/api/tokens/
- R2 object lifecycle rules: https://developers.cloudflare.com/r2/buckets/object-lifecycles/
- rclone with R2 and the S3 backend: https://rclone.org/s3/#cloudflare-r2
- age encryption: https://github.com/FiloSottile/age
- `systemd.timer` and `systemd.service`: https://www.freedesktop.org/software/systemd/man/latest/systemd.timer.html
- cron and the `%` character: https://man7.org/linux/man-pages/man5/crontab.5.html
- pgBackRest (the standard tool this task approximates): https://pgbackrest.org/

## 10. Undo (return to the end of Task 04)

```bash
amd1$ sudo systemctl disable --now pg-logical-backup.timer pg-base-backup.timer
amd1$ sudo rm /etc/systemd/system/pg-*.service /etc/systemd/system/pg-*.timer && sudo systemctl daemon-reload
amd1$ sudo -u postgres psql -c "ALTER SYSTEM RESET archive_mode;" -c "ALTER SYSTEM RESET archive_command;" -c "ALTER SYSTEM RESET archive_timeout;"
amd1$ sudo systemctl restart postgresql@16-main
amd1$ sudo rm -rf /usr/local/bin/pg-*backup.sh /usr/local/bin/pg-wal-archive.sh /etc/pg-backup /var/backups/notes
amd1$ sudo -u notes psql -d notes -c "DROP TABLE IF EXISTS ledger;"
amd2$ sudo pg_dropcluster --stop 16 restore; sudo rm -rf /usr/local/bin/pg-wal-fetch.sh /etc/pg-backup ~/pg-backup.key
```

Delete the bucket's contents and the two API tokens in the Cloudflare dashboard when you finish.
Another restart of Postgres on amd1 is a short outage for every database there. Do not undo if you plan to continue to Task 06: it uses these backups.
