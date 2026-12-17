---
id: 01
title: First deploy of the notes API
summary: Put a small API and its PostgreSQL database on amd1, keep it running after you log out, and stop it from running as a superuser.
runs_on: amd1
asked_by: Dana, platform lead
minutes: 60
---

# Task 01: First deploy of the notes API

## 1. The ticket

> We have a small notes API (`app/app.py`). Put it on **amd1**, with a
> PostgreSQL database behind it. Prove it works with `curl` from the server
> itself. It has to keep running after you log out. Public access comes later.

Why this matters: every later task (tunnels, containers, replicas, backups)
changes *how* something is deployed. To feel why they exist, you first need to
have deployed it the plain way yourself.

Done means:
- `curl http://127.0.0.1:8000/health` on amd1 returns `{"ok": true}`.
- You can `POST` a note and `GET` it back.
- The app survives you closing SSH.
- The app does not run as a database superuser.

## 2. Before you touch anything

Look first. These commands only read.

```bash
local$ ssh amd1
amd1$ uname -m
amd1$ . /etc/os-release && echo "$PRETTY_NAME"
amd1$ free -m
amd1$ systemctl is-active postgresql
amd1$ sudo ss -ltnp | grep -E ':(5432|8000)\b'
amd1$ sudo -u postgres psql -c '\l'
```

What each one tells you:

| Command | Meaning |
|---|---|
| `uname -m` | CPU architecture (`x86_64` or `aarch64`). Decides which binaries and wheels you can use. |
| `. /etc/os-release && echo "$PRETTY_NAME"` | `.` sources the file into your shell, which defines `PRETTY_NAME`. Ubuntu version decides Python and package behaviour (see PEP 668 below). |
| `free -m` | Memory in megabytes. Look at **available**, not "free". It is your real budget. |
| `systemctl is-active postgresql` | Prints `active` if the service is running. `is-active` is script-friendly: it also sets the exit code. |
| `sudo ss -ltnp` | Listening sockets. `-l` listening only, `-t` TCP only, `-n` numeric (no DNS or service-name lookups), `-p` show the owning process (needs root). Piped to `grep -E` (extended regex): `\b` is a word boundary so `:8000` doesn't also match `:80001`. |
| `sudo -u postgres psql -c '\l'` | `sudo -u postgres` runs the command as the OS user `postgres`. `psql -c` runs one command and exits. `\l` lists databases. |

Write down: architecture, RAM available, and which databases already exist.
Postgres being installed and shared with other databases is part of the problem
you are about to hit.

## 3. Attempt 1: the obvious way

Plan: use the existing Postgres as its admin user, copy the app over, install
its dependency, run it.

### 3.1 Create the database the quick way

```bash
amd1$ sudo -u postgres psql <<'SQL'
CREATE DATABASE notes;
\c notes
CREATE TABLE notes (
  id         serial PRIMARY KEY,
  body       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
ALTER USER postgres PASSWORD 'changeme';
SQL
```

- `<<'SQL' ... SQL` is a *here-document*. The quotes around `'SQL'` stop your
  shell from expanding `$variables` inside, so psql receives the text exactly.
- `\c notes` is a psql meta-command: connect to the new database, so the table
  is created inside it, not in the default `postgres` database.
- `serial` is shorthand for an integer column fed by an auto-incrementing sequence.
- `timestamptz` stores a point in time (always store time with its zone).
- `ALTER USER postgres PASSWORD ...` gives the superuser a password so the app
  can log in over TCP. This is the shortcut you will regret.

### 3.2 Copy the app over

```bash
local$ scp -r app amd1:~/notes-app
```

`scp -r` copies recursively over SSH. `amd1:~/notes-app` means "on host amd1,
under the login user's home".

### 3.3 Install the dependency

```bash
amd1$ cd ~/notes-app
amd1$ pip install -r requirements.txt
```

### 3.4 Run it

```bash
amd1$ export DATABASE_DSN='host=127.0.0.1 dbname=notes user=postgres password=changeme'
amd1$ python3 app.py &
amd1$ curl -s localhost:8000/health
amd1$ curl -s -X POST localhost:8000/notes -H 'Content-Type: application/json' -d '{"body":"first note"}'
amd1$ curl -s localhost:8000/notes
```

- `export` makes the variable visible to programs you start from this shell.
- The trailing `&` runs the program in the background of your shell.
- `curl -s` is silent (no progress bar). `-X POST` sets the method. `-H` adds a
  header. `-d` sends the body.

## 4. What goes wrong

You will hit these in this order. Do not skip ahead: seeing each one yourself is the point.

### Problem A: pip refuses

```
error: externally-managed-environment

× This environment is externally managed
```

(If instead you get `pip: command not found`, Ubuntu doesn't ship pip by
default. `sudo apt install -y python3-pip` and retry. You will then get the
error above.)

**Why.** Ubuntu's own tools (like `apt` and `cloud-init`) are written in
Python and rely on specific package versions in the system Python. If `pip`
installs into that same place, it can overwrite those versions and break the
OS. PEP 668 added a marker file (`EXTERNALLY-MANAGED`) that makes pip refuse.

**The tempting fix**, which you should try so you can see it work:

```bash
amd1$ pip install --break-system-packages -r requirements.txt
```

The flag name is the warning. It works, and now `psycopg2` lives in the
system Python, mixed with packages `apt` owns. Every future project on this
box now shares that one pile of libraries, and an upgrade for one can break
another. Keep this in mind. Run the app (3.4 again) and it works.

### Problem B: it dies when you leave

```bash
amd1$ exit
local$ ssh amd1
amd1$ curl -s localhost:8000/health
curl: (7) Failed to connect to localhost port 8000
```

**Why.** When your terminal closes, the kernel sends `SIGHUP` ("hangup") to
the shell's jobs, and Python's default response is to exit.

**Naive fix: `nohup`.**

```bash
amd1$ cd ~/notes-app
amd1$ nohup python3 app.py > app.log 2>&1 &
```

- `nohup` makes the process ignore SIGHUP.
- `> app.log` redirects standard output to a file. `2>&1` points standard
  error (file descriptor 2) at the same place as standard output (fd 1).
  Order matters: the redirect to the file must come first.
- `&` backgrounds it.

Log out and back in: it survives. Now test what `nohup` does *not* give you:

```bash
amd1$ pgrep -f app.py           # prints the PID
amd1$ kill -9 "$(pgrep -f app.py)"
amd1$ sleep 5; curl -s localhost:8000/health
```

`kill -9` sends SIGKILL, which can't be caught: a stand-in for a crash or an
out-of-memory kill (this box has `earlyoom` and only 954 MB, so this will
happen). Nothing restarts it. It also won't start after a reboot, and its
log is an ever-growing file in a home directory.

### Problem C: the secret is everywhere

```bash
amd1$ history | grep changeme
amd1$ tr '\0' '\n' < /proc/"$(pgrep -f app.py)"/environ | grep DATABASE_DSN
```

The password is in your shell history file, and in the process environment
(`/proc/<pid>/environ` separates entries with NUL bytes, hence `tr '\0' '\n'`
to make them lines). If it had been a command-line argument it would also show up in `ps`.
Anyone who can read that, or your backups of `~`, has the database admin password.

### Problem D: the app is a superuser

```bash
amd1$ psql "host=127.0.0.1 dbname=postgres user=postgres password=changeme" -c '\l'
```

The same credentials the app holds can read, change or drop **every** database
on the server, including the ones that have nothing to do with notes. A
single SQL bug in this app puts all of them at risk.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| pip refuses | System Python is owned by the OS | Apps get their own isolated environment |
| Dies on logout / crash | Process is a child of your shell | A supervisor should own long-running processes |
| Secret in history/env | You typed it into a shell | Prefer mechanisms that need no secret at all |
| Superuser app | Easiest path was the admin account | Least privilege: each app gets one role that owns one database |

## 6. Attempt 2: the better way

Four fixes, one per root cause.

### 6.0 Undo attempt 1

```bash
amd1$ pkill -f app.py                       # stop the app
amd1$ rm -rf ~/notes-app
amd1$ pip uninstall -y --break-system-packages psycopg2-binary
amd1$ sudo -u postgres psql -c 'DROP DATABASE notes;'
amd1$ sudo -u postgres psql -c 'ALTER USER postgres PASSWORD NULL;'
amd1$ history -c; history -w                # clear this shell's history (it holds the password)
```

`pkill -f` matches the full command line. `ALTER USER ... PASSWORD NULL`
removes the password you set. `history -c` clears the in-memory list and
`history -w` writes that empty list over the history file.

### 6.1 A dedicated OS user and a dedicated database role

```bash
amd1$ sudo useradd --system --home-dir /opt/notes --create-home --shell /usr/sbin/nologin notes
amd1$ sudo -u postgres createuser notes
amd1$ sudo -u postgres createdb --owner=notes notes
amd1$ sudo -u postgres psql -d notes -c 'REVOKE CONNECT ON DATABASE notes FROM PUBLIC;'
```

- `useradd --system`: low UID range, no password aging, no mail spool.
  `--home-dir /opt/notes --create-home`: the app lives under `/opt`.
  `--shell /usr/sbin/nologin`: nobody can log in as this user interactively.
- `createuser notes`: creates a database *role*. Without flags it is
  `NOSUPERUSER NOCREATEDB NOCREATEROLE` and can log in, which is what we want.
- `createdb --owner=notes notes`: a database named `notes` owned by that role.
- By default every role has `CONNECT` on every database, via the pseudo-role
  `PUBLIC`. Revoking it means only the owner (and superusers) can connect to `notes`.

**No password anywhere.** The OS user `notes` and the database role `notes`
have the same name. Over a local Unix socket, Postgres's default
`pg_hba.conf` line `local all all peer` trusts the operating system to say who
the caller is. You can check it: `sudo grep -v '^#' /etc/postgresql/16/main/pg_hba.conf | grep -v '^$'`
(the path version number may differ).

Create the table as the new role:

```bash
amd1$ sudo -u notes psql -d notes <<'SQL'
CREATE TABLE notes (
  id         serial PRIMARY KEY,
  body       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
SQL
```

### 6.2 Isolated Python environment

```bash
amd1$ sudo apt install -y python3-venv
amd1$ sudo install -d -o notes -g notes /opt/notes/app
amd1$ sudo -u notes python3 -m venv /opt/notes/venv
```

- `install -d -o notes -g notes DIR` creates the directory with that owner and group.
- `python3 -m venv /opt/notes/venv` makes a private Python with its own `site-packages`.
  Nothing it installs can touch the system's Python.

Copy the app and install the dependency:

```bash
local$ scp -r app/. amd1:/tmp/notes-app/
amd1$ sudo install -o notes -g notes -m 0644 /tmp/notes-app/app.py /tmp/notes-app/requirements.txt /opt/notes/app/
amd1$ sudo -u notes /opt/notes/venv/bin/pip install -r /opt/notes/app/requirements.txt
amd1$ rm -rf /tmp/notes-app
```

`install -m 0644` sets file mode: owner read/write, everyone else read-only.
Calling `/opt/notes/venv/bin/pip` directly uses the venv without having to
"activate" it. The `==2.9.10` pin in `requirements.txt` means a rebuild next
month installs the same version.

### 6.3 Let systemd supervise it

Create `/etc/systemd/system/notes.service` (for example
`sudo nano /etc/systemd/system/notes.service`):

```ini
[Unit]
Description=Notes API
After=network.target postgresql.service
Wants=postgresql.service

[Service]
User=notes
Group=notes
WorkingDirectory=/opt/notes/app
Environment=HOST=127.0.0.1
Environment=PORT=8000
Environment="DATABASE_DSN=dbname=notes user=notes host=/var/run/postgresql"
ExecStart=/opt/notes/venv/bin/python app.py
Restart=on-failure
RestartSec=2
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

Line by line:

| Line | Meaning |
|---|---|
| `After=` / `Wants=` | Start order, and a soft dependency: starting `notes` also tries to start Postgres, but doesn't fail if Postgres is down (that would be `Requires=`). |
| `User=` / `Group=` | Run as the unprivileged `notes` account. |
| `WorkingDirectory=` | The current directory for the process. |
| `Environment=` | Config as environment variables. There is **no secret** here: the DSN names a Unix socket and uses peer auth. Quote the whole `"NAME=value"` when the value has spaces. |
| `ExecStart=` | The command. It must be an absolute path. Systemd doesn't run it through a shell. |
| `Restart=on-failure` | Restart if it exits with an error or is killed by a signal; stay stopped if you run `systemctl stop`. |
| `RestartSec=2` | Wait 2 s between restarts. Without it, a crash loop hammers the box. |
| `NoNewPrivileges=yes` | The process can't gain privileges through setuid binaries. |
| `ProtectSystem=strict` | The whole filesystem is read-only for this service, except `/dev`, `/proc`, `/sys` and paths you list in `ReadWritePaths=`. Python will quietly skip writing `.pyc` files; that is fine. Connecting to the Postgres socket still works. |
| `ProtectHome=yes` | `/home`, `/root` and `/run/user` look empty. |
| `PrivateTmp=yes` | The service gets its own private `/tmp`. |
| `WantedBy=multi-user.target` | "Start this at normal boot." Used by `enable`. |

Start it:

```bash
amd1$ sudo systemctl daemon-reload
amd1$ sudo systemctl enable --now notes
amd1$ systemctl status notes --no-pager
amd1$ journalctl -u notes -n 20 --no-pager
```

- `daemon-reload`: make systemd re-read unit files (needed after every edit).
- `enable --now`: `enable` creates the boot-time symlink; `--now` also starts it immediately.
- `status --no-pager`: print and exit instead of opening `less`.
- `journalctl -u notes -n 20`: last 20 log lines of that unit. Add `-f` to follow live.
  Output from `print()` goes to the journal automatically, with no log file to manage.

## 7. Prove it works

```bash
amd1$ curl -s localhost:8000/health
amd1$ curl -s -X POST localhost:8000/notes -H 'Content-Type: application/json' -d '{"body":"hello from attempt 2"}'
amd1$ curl -s localhost:8000/notes
```

Now the three tests that failed before:

```bash
# 1. Crash recovery: kill it hard, then check again.
amd1$ sudo kill -9 "$(systemctl show -p MainPID --value notes)"
amd1$ sleep 3; systemctl is-active notes ; curl -s localhost:8000/health

# 2. Survives logout: exit, reconnect, curl again.

# 3. Not a superuser.
amd1$ sudo -u notes psql -d notes -c "SELECT current_user, current_setting('is_superuser');"
```

Expected: step 1 prints `active` and `{"ok": true}` (systemd restarted it);
step 3 prints `notes | off`. (`systemctl show -p MainPID --value` prints just
the PID, with no `MainPID=` prefix.)

Also look at how the secret problem changed: `systemctl show notes -p Environment`
now contains a socket path, not a password. There is nothing to leak.

An honest check, which may surprise you:

```bash
amd1$ sudo -u notes psql -d postgres -c 'SELECT 1;'
```

Does it connect to a database you didn't give it? The pseudo-role `PUBLIC`
has `CONNECT` on every *other* database by default (you only revoked it on
`notes`). Table data is still protected by table privileges, but the door is
unlocked. Fixing it for other databases is out of scope here, but you now know
the exact `REVOKE` to use.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| Only reachable from amd1 itself | No users, no other server | 02, 03 |
| `peer` auth only works on the same machine | amd2 can't use a Unix socket, so now you need real passwords, `pg_hba.conf` and a private network | 03 |
| Deploy = `scp` + manual `install` + restart | Mistakes, no history, no rollback | 04, 06 |
| App is tied to this box's Python and OS | The pip problem will come back on any other server | 04 |
| App and database share 954 MB | A memory spike in one kills the other | 04, 07 |
| No backup of the database | One `DROP TABLE` and the data is gone | 05 |
| No metrics | You find out about problems from users | 07 |

## 9. Read more

- `psql` reference: https://www.postgresql.org/docs/16/app-psql.html
- `createuser` / `createdb`: https://www.postgresql.org/docs/16/app-createuser.html and https://www.postgresql.org/docs/16/app-createdb.html
- Client authentication, `pg_hba.conf` and `peer`: https://www.postgresql.org/docs/16/auth-pg-hba-conf.html and https://www.postgresql.org/docs/16/auth-peer.html
- `GRANT`/`REVOKE` and the `PUBLIC` role: https://www.postgresql.org/docs/16/sql-grant.html
- PEP 668 (externally managed environments): https://peps.python.org/pep-0668/
- Python `venv`: https://docs.python.org/3/library/venv.html
- systemd service units: https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html
- systemd sandboxing options (`ProtectSystem`, etc.): https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html
- `journalctl`: https://www.freedesktop.org/software/systemd/man/latest/journalctl.html
- Signals (`SIGHUP`, `SIGKILL`): https://man7.org/linux/man-pages/man7/signal.7.html

## 10. Undo (return amd1 to clean)

```bash
amd1$ sudo systemctl disable --now notes
amd1$ sudo rm /etc/systemd/system/notes.service && sudo systemctl daemon-reload
amd1$ sudo -u postgres dropdb notes
amd1$ sudo -u postgres dropuser notes
amd1$ sudo userdel notes && sudo rm -rf /opt/notes
```

Do not run this if you plan to continue to Task 02: it builds on this deploy.
