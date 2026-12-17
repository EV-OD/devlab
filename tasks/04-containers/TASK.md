---
id: 04
title: Package the API and the worker so they run the same anywhere
summary: Deploying by copying files and building a virtualenv by hand is slow and fragile. Put the API and the worker in containers, on 954 MB machines.
runs_on: amd1, amd2
asked_by: Dana, platform lead
minutes: 120
---

# Task 04: Package the API and the worker so they run the same anywhere

## 1. The ticket

> A new teammate lost half a day getting the worker running on a fresh machine:
> `apt` packages, a virtualenv, file permissions, a systemd unit. Package both
> programs so that "install it" means "run one command". Keep the same behaviour
> as today, the same security, and don't blow our memory budget.

Why this matters: Tasks 01 and 03 each ended with pages of steps that only work
on a machine that looks like the first one. A **container image** bundles the
program and everything it needs, so it runs the same way everywhere. But
containers have their own rules about networking, users and the firewall, and
those are where this ticket gets interesting.

Done means:
- The API runs in a container on amd1 and the worker in a container on amd2, both started with `docker compose up -d`.
- Both come back by themselves after a crash or a reboot.
- The API is reachable only on `127.0.0.1:8000`, so the Cloudflare tunnel from Task 02 still works and nothing else can reach it.
- Neither container uses more than its memory limit, and logs cannot fill the disk.
- `notes.service` (amd1) and `notes-worker.service` (amd2) are stopped.

Prerequisites: Tasks 01, 02 and 03 are done and running. Open a console on amd1
and one on amd2 (and, for the memory experiment, a second one on amd1).

## 2. Before you touch anything

```bash
amd1$ dpkg -l | awk '/^ii/ && /docker|containerd/ {print $2, $3}'
amd1$ sudo docker info --format 'driver={{.Driver}} logging={{.LoggingDriver}} cgroup={{.CgroupVersion}} images={{.Images}}'
amd1$ docker compose version
amd1$ id notes
amd1$ free -m
amd1$ df -h /
```

| Command | What it tells you |
|---|---|
| `dpkg -l \| awk ...` | Which Docker packages are installed. Ubuntu's `docker.io` is the engine only. |
| `docker info --format ...` | `--format` takes a Go template to pick fields. `logging=json-file` is the default log driver (note it, you will meet it again), `cgroup=2` means memory limits work as documented. |
| `docker compose version` | Probably `docker: 'compose' is not a docker command`. Compose is a separate plugin that you have to install. |
| `id notes` | The numeric user and group ID (UID/GID) of the Task 01 service account, for example `uid=997(notes) gid=987(notes)`. Write the numbers down. They matter in a minute. |
| `free -m` | Your memory budget. Docker's engine already uses about 40 MB before any container runs. |
| `df -h /` | Free disk. Images and logs both live under `/var/lib/docker`. |

You will need `sudo` for every `docker` command. By default only root can talk
to the Docker engine. Adding yourself to the `docker` group avoids typing
`sudo`, but that group is **equivalent to root** (a container can mount the whole host disk), so don't.

## 3. Attempt 1: the obvious way

Write a Dockerfile in the simplest way, run it, point it at the database.

### 3.1 Get the source and write a Dockerfile

```bash
amd1$ rm -rf /tmp/devlab && git clone --depth 1 https://github.com/EV-OD/devlab /tmp/devlab
amd1$ mkdir -p ~/naive && cp /tmp/devlab/app/app.py /tmp/devlab/app/requirements.txt ~/naive/ && cd ~/naive
amd1$ cat > Dockerfile <<'EOF'
FROM python:3.12
COPY . /app
WORKDIR /app
RUN pip install -r requirements.txt
CMD python app.py
EOF
```

| Line | Meaning |
|---|---|
| `FROM python:3.12` | Start from an image that already has Python 3.12 installed. |
| `COPY . /app` | Copy everything from the current directory into the image at `/app`. |
| `WORKDIR /app` | Run later instructions from `/app`. |
| `RUN pip install ...` | Run a command while *building*. The result is saved as a layer in the image. There is no PEP 668 problem here: the image has its own Python. |
| `CMD python app.py` | The command to run when a container *starts*. |

### 3.2 Build it and watch the machine

In a **second console on amd1**, start `watch -n1 free -m` (stop it with `Ctrl-C`). In the first:

```bash
amd1$ time sudo docker build -t notes:naive .
amd1$ sudo docker image ls
```

- `-t notes:naive` names and tags the image (`name:tag`). `.` is the *build context*: the directory sent to the engine.
- `time` prints how long the command took.

### 3.3 Run it

```bash
amd1$ sudo docker run -d --name notes-api -p 8000:8000 \
  -e DATABASE_DSN='dbname=notes user=notes host=/var/run/postgresql' notes:naive
```

- `-d` detached (in the background). `--name` gives the container a name to refer to.
- `-p 8000:8000` publishes container port 8000 on host port 8000 (`host:container`).
- `-e NAME=value` sets an environment variable inside the container.

## 4. What goes wrong

### Problem A: the image is huge and the build is slow

`docker image ls` shows `notes:naive` at roughly **1 GB**. The pull and build can take a minute or two on this one-CPU machine. The `watch` window showed memory dropping while it ran.

**Why.** `python:3.12` is the "full" image: it includes compilers, headers and
developer tools so that people can build C extensions. Your program needs
none of that at runtime, but it is now part of every pull, every backup and every disk.
Also `COPY . /app` comes *before* `pip install`, so changing one line of `app.py`
invalidates the layer cache and reinstalls every dependency each build.

### Problem B: the port is already taken

```
docker: Error response from daemon: ... listen tcp4 0.0.0.0:8000: bind: address already in use
```

`notes.service` from Task 01 is still holding port 8000. A port can have only one owner. Stop the old service so the container can take over (this is the cutover):

```bash
amd1$ sudo docker rm notes-api
amd1$ sudo systemctl disable --now notes
```

Then re-run the `docker run` from 3.3. (`docker rm` removes the container that failed to start; the name must be free.) `disable --now` stops it *and* stops it from coming back at boot.

### Problem C: connection reset

```bash
amd1$ curl -sv localhost:8000/health
```

`curl: (56) Recv failure: Connection reset by peer`, or an empty reply. The container is running, the port is published, and yet nothing answers.

**Why.** The app's default is `HOST=127.0.0.1`, meaning "listen on loopback". Inside a container, loopback means *the container's own loopback*. Docker forwards traffic from the host to the container's network interface (`172.17.x.x`), where nothing is listening. The app must listen on `0.0.0.0` *inside* the container. Fix it by re-creating the container with `-e HOST=0.0.0.0`:

```bash
amd1$ sudo docker rm -f notes-api
amd1$ sudo docker run -d --name notes-api -p 8000:8000 -e HOST=0.0.0.0 \
  -e DATABASE_DSN='dbname=notes user=notes host=/var/run/postgresql' notes:naive
amd1$ curl -s localhost:8000/health
```

(`rm -f` force-removes a running container.)

### Problem D: the database socket does not exist

```
{"error": "database unavailable", "detail": "connection to server on socket \"/var/run/postgresql/.s.PGSQL.5432\" failed: No such file or directory ..."}
```

**Why.** The Unix socket is a file on the *host*. A container has its own filesystem; it cannot see host files unless you share them. The tempting move is to change the address:

```bash
amd1$ sudo docker rm -f notes-api
amd1$ sudo docker run -d --name notes-api -p 8000:8000 -e HOST=0.0.0.0 \
  -e DATABASE_DSN='dbname=notes user=notes host=127.0.0.1' notes:naive
amd1$ curl -s localhost:8000/health
```

It fails with `connection refused`. `127.0.0.1` inside the container is the container itself, where no Postgres is running. `localhost` is not a shared place. (Switching the container to the host's network with `--network host` would work for TCP, but then it needs a password and gives up isolation. Not the answer here.)

The answer is to *share the socket file*, with a bind mount (`-v host_path:container_path`):

```bash
amd1$ sudo docker rm -f notes-api
amd1$ sudo docker run -d --name notes-api -p 8000:8000 -e HOST=0.0.0.0 \
  -v /var/run/postgresql:/var/run/postgresql \
  -e DATABASE_DSN='dbname=notes user=notes host=/var/run/postgresql' notes:naive
amd1$ curl -s localhost:8000/health
```

### Problem E: "Peer authentication failed"

```
FATAL:  Peer authentication failed for user "notes"
```

The socket is there now, and the server is rejecting you. Remember how Task 01 worked: over the Unix socket, Postgres asks the *kernel* who is on the other end (a numeric UID) and compares the matching OS name to the role you asked for. Your container process is running as **root** (UID 0), because that is the default in a container, and root is not `notes`.

The container shares the host's kernel, so UIDs are the same numbers inside and outside. Run the container as the host's `notes` UID:

```bash
amd1$ sudo docker rm -f notes-api
amd1$ sudo docker run -d --name notes-api -p 8000:8000 -e HOST=0.0.0.0 \
  --user "$(id -u notes):$(id -g notes)" \
  -v /var/run/postgresql:/var/run/postgresql \
  -e DATABASE_DSN='dbname=notes user=notes host=/var/run/postgresql' notes:naive
amd1$ curl -s localhost:8000/health
```

`{"ok": true}`. It works, and the user inside the container never has to exist in the image: only the number matters.

### Problem F: the firewall did not protect the container

You blocked everything except SSH on amd1 and left port 5432 for WireGuard only. Now test the API port from **amd2**, across the private link:

```bash
amd2$ curl -m 5 -s http://10.99.0.2:8000/health
```

It answers. No `iptables` rule allows 8000 on `wg0`, the final rule is REJECT, and it still answers.

```bash
amd1$ sudo iptables -t nat -L DOCKER -n
amd1$ sudo iptables -L DOCKER -n
```

**Why.** Docker writes its own firewall rules. `-p 8000:8000` adds a NAT rule that redirects packets *before* the host's `INPUT` chain, the place where your REJECT rule sits, ever sees them (they are forwarded to the container instead). `-p` with no address means "all interfaces", so any network that can reach amd1 can reach this port. The Oracle security list still blocks the public internet, but you are one console click from exposing it. Publish on loopback only:

```
-p 127.0.0.1:8000:8000
```

The format is `host_ip:host_port:container_port`. The Cloudflare tunnel (Task 02) runs on the host and connects to `127.0.0.1:8000`, so it still works.

### Problem G: stopping takes ten seconds

```bash
amd1$ time sudo docker stop notes-api
```

It takes about 10 seconds. `docker stop` sends `SIGTERM`, waits 10 s, then sends `SIGKILL`. The process ignored the polite request. In a container the program is **PID 1**, and the Linux kernel gives PID 1 special treatment: signals with no explicit handler are *ignored* (init must not die by accident). The app never installed a SIGTERM handler, so it never noticed. Add an init process.

### Problem H: logs have no limit

```bash
amd1$ sudo docker start notes-api
amd1$ for i in $(seq 1 2000); do curl -s localhost:8000/nope >/dev/null; done
amd1$ sudo ls -lh "$(sudo docker inspect -f '{{.LogPath}}' notes-api)"
```

The app prints a line per request. Docker's default `json-file` driver stores all of it in one file per container, forever. `docker inspect -f` pulls one field using a template. A noisy bug or a health checker hitting once a second will, over weeks, fill the disk this machine shares with Postgres.

### Problem I: nothing restarts it, nothing limits it

```bash
amd1$ sudo docker stats --no-stream
amd1$ sudo kill -9 "$(sudo docker inspect -f '{{.State.Pid}}' notes-api)"
amd1$ sleep 3; sudo docker ps -a --filter name=notes-api --format '{{.Status}}'
```

`docker stats` shows memory usage against the *whole machine* as its limit (look at `MEM USAGE / LIMIT`), so a leak in this container would eat everything. After the `kill -9` the container shows `Exited (137)` (128 + signal 9) and stays dead: there is no restart policy. After a reboot it would not come back either.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| 1 GB image, slow rebuilds | Full base image, copy before install | Slim base, dependencies before code |
| Reset / refused | Loopback is per network namespace | Inside a container, `localhost` is the container |
| Socket missing | A container has its own filesystem | Share host files explicitly, and only those |
| Peer authentication failed | Containers share the host's kernel and UIDs | The number is the identity, not the name |
| Firewall bypassed | Docker inserts NAT rules ahead of your rules | Never publish a port you did not mean to expose |
| 10 s stop | PID 1 ignores unhandled signals | Run a tiny init (`--init`) in front of your program |
| Unbounded logs, no limits | Defaults favour convenience | Set limits: log size, memory, restart policy |

## 6. Attempt 2: the better way

Clean up first, then do it properly with Docker Compose, which turns that long
`docker run` into a file you can read, review and keep in git.

### 6.0 Clean up and install the tools

```bash
amd1$ sudo docker rm -f notes-api
amd1$ sudo docker image rm notes:naive
amd1$ sudo apt install -y docker-compose-v2 docker-buildx
amd1$ docker compose version
```

`docker-compose-v2` provides `docker compose` (Compose is a plugin). `docker-buildx` is the modern build engine (BuildKit): the old builder prints a deprecation notice. The old container is removed, and the old `notes.service` stays disabled.

### 6.1 A small, correct image

```bash
amd1$ sudo mkdir -p /opt/notes-stack/app && sudo chown -R "$USER": /opt/notes-stack && cd /opt/notes-stack
amd1$ cp /tmp/devlab/app/app.py /tmp/devlab/app/worker.py /tmp/devlab/app/requirements.txt app/
amd1$ cat > app/Dockerfile <<'EOF'
FROM python:3.12-slim

ENV PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1

WORKDIR /app

COPY requirements.txt .
RUN pip install -r requirements.txt

COPY app.py worker.py ./

USER 10001:10001

CMD ["python", "app.py"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD ["python", "-c", "import urllib.request; urllib.request.urlopen('http://127.0.0.1:8000/health', timeout=3)"]
EOF
amd1$ printf '.git\n__pycache__\n*.pyc\n.env\nDockerfile\n.dockerignore\n' > app/.dockerignore
```

| Line | Why |
|---|---|
| `python:3.12-slim` | The same Python without compilers and docs (about 150 MB instead of 1 GB). `psycopg2-binary` ships a precompiled wheel, so no compiler is needed. |
| `ENV PYTHONUNBUFFERED=1` | Output reaches `docker logs` immediately instead of waiting in a buffer. |
| `PIP_NO_CACHE_DIR=1` | pip's download cache would be stored in the image and never used again. |
| `COPY requirements.txt` then `RUN pip install` then `COPY app.py ...` | Layer order. Layers are cached top-down, and a layer is reused if nothing above it changed. Dependencies change rarely, code often, so code goes last. |
| `USER 10001:10001` | A default that is *not root*, even if someone runs the image without `--user`. Compose overrides it below. |
| `CMD [...]` (exec form, a JSON list) | Runs `python` directly as PID 1. The shell form from attempt 1 wraps it in `/bin/sh -c`, which swallows signals. |
| `HEALTHCHECK` | Docker runs this command on a timer and marks the container `healthy` or `unhealthy`. The slim image has no `curl`, so Python itself makes the request. |
| `.dockerignore` | What is **not** sent as build context: keeps secrets (`.env`) and junk out of the image and makes the context upload tiny. |

### 6.2 The compose file for amd1

The container's user must be the host's `notes` account, so give compose its numbers in a `.env` file (Compose reads `.env` in the project directory automatically):

```bash
amd1$ printf 'NOTES_UID=%s\nNOTES_GID=%s\n' "$(id -u notes)" "$(id -g notes)" > .env
amd1$ cat > compose.yaml <<'EOF'
services:
  api:
    image: notes:local
    build: ./app
    init: true
    user: "${NOTES_UID}:${NOTES_GID}"
    environment:
      HOST: 0.0.0.0
      PORT: "8000"
      DATABASE_DSN: dbname=notes user=notes host=/var/run/postgresql
    volumes:
      - /var/run/postgresql:/var/run/postgresql
    ports:
      - "127.0.0.1:8000:8000"
    restart: unless-stopped
    mem_limit: 96m
    memswap_limit: 96m
    read_only: true
    tmpfs:
      - /tmp
    cap_drop: [ALL]
    security_opt:
      - no-new-privileges:true
    logging:
      driver: local
      options:
        max-size: "10m"
        max-file: "3"
EOF
```

Each setting answers one of the problems above:

| Setting | What it does |
|---|---|
| `image` + `build` | Build from `./app` and tag the result `notes:local`. |
| `init: true` | Docker starts a tiny init process (`tini`) as PID 1, which forwards signals and reaps zombies. Fixes the 10 s stop. |
| `user: "${NOTES_UID}:${NOTES_GID}"` | Run as the host's `notes` account, so peer authentication works. The values come from `.env`. |
| `environment` | `HOST: 0.0.0.0` is listening inside the container (Problem C). The DSN is the same socket string as Task 01. |
| `volumes` | Bind-mount only the socket directory (Problem D). |
| `ports: "127.0.0.1:8000:8000"` | Publish on the host's loopback only (Problem F). |
| `restart: unless-stopped` | Restart after crashes and after a reboot, unless *you* stopped it. |
| `mem_limit` / `memswap_limit` | At most 96 MB of RAM, and no extra swap. Without `memswap_limit` the container could spill into the machine's large swap area, hiding a leak and making everything slow. Over the limit, the kernel kills the container and restart policy brings it back. |
| `read_only: true` + `tmpfs: /tmp` | The container's filesystem cannot be written, apart from a memory-backed `/tmp`. Malware that gets in can't drop files. |
| `cap_drop: [ALL]` | Remove all Linux capabilities (special root powers). A web app needs none. |
| `no-new-privileges` | A process can't gain privileges through setuid programs. |
| `logging: local` + options | Rotating log driver: 3 files of up to 10 MB, 30 MB per container at most (Problem H). |

### 6.3 Start it

```bash
amd1$ sudo docker compose config --quiet && echo "compose file is valid"
amd1$ time sudo docker compose up -d --build
amd1$ sudo docker compose ps
amd1$ sudo docker image ls
```

- `config --quiet` parses the file and prints nothing unless something is wrong. Run it after every edit.
- `up -d --build` builds the image if needed and starts the service in the background. Compose names things after the directory: the project is `notes-stack`.
- `ps` should show the service `running (healthy)` once the health check has passed (about 10 seconds).
- The image is a fraction of the first one.

## 7. Prove it works

```bash
amd1$ curl -s localhost:8000/health
amd1$ curl -s -X POST localhost:8000/notes -H 'Content-Type: application/json' -d '{"body":"from a container"}'
local$ curl -s https://notes.sevenx.com.np/health -H "CF-Access-Client-Id: <id>" -H "CF-Access-Client-Secret: <secret>"
amd2$ curl -m 5 -s -o /dev/null -w '%{http_code}\n' http://10.99.0.2:8000/health
```

The first three answer (the third goes through the tunnel and Access from Task 02). The fourth prints `000`: amd2 can no longer reach the port.

The tests that failed in attempt 1:

```bash
amd1$ time sudo docker compose stop api
amd1$ sudo docker compose start api
amd1$ sudo kill -9 "$(sudo docker inspect -f '{{.State.Pid}}' "$(sudo docker compose ps -q api)")"
amd1$ sleep 5; sudo docker compose ps; sudo docker inspect -f 'restarts={{.RestartCount}} oom={{.State.OOMKilled}}' "$(sudo docker compose ps -q api)"
amd1$ sudo docker stats --no-stream
amd1$ sudo docker inspect -f '{{.HostConfig.LogConfig.Type}} {{.HostConfig.LogConfig.Config}}' "$(sudo docker compose ps -q api)"
```

Expected: the stop takes under a second; after `kill -9` the container is back within a few seconds with `restarts=1`;
`docker stats` shows memory against a limit of 96 MiB, not against the whole machine (`MEM USAGE / LIMIT`); the log driver is `local` with the size options.

### The worker on amd2

Do the same on **amd2**, with the worker's own compose file. The image is identical: only the command, the user and the secrets differ.

```bash
amd2$ sudo apt install -y docker-compose-v2 docker-buildx
amd2$ rm -rf /tmp/devlab && git clone --depth 1 https://github.com/EV-OD/devlab /tmp/devlab
amd2$ sudo mkdir -p /opt/notes-stack/app && sudo chown -R "$USER": /opt/notes-stack && cd /opt/notes-stack
amd2$ cp /tmp/devlab/app/app.py /tmp/devlab/app/worker.py /tmp/devlab/app/requirements.txt /tmp/devlab/tasks/04-containers/solution/Dockerfile /tmp/devlab/tasks/04-containers/solution/.dockerignore app/
amd2$ cp /tmp/devlab/tasks/04-containers/solution/compose.worker.yaml compose.yaml
amd2$ printf 'WORKER_UID=%s\nWORKER_GID=%s\n' "$(id -u notes-worker)" "$(id -g notes-worker)" > .env
amd2$ sudo docker compose config --quiet && echo valid
amd2$ sudo systemctl disable --now notes-worker
amd2$ sudo docker compose up -d --build
amd2$ sudo docker compose logs --tail 5 worker
```

Read [`compose.worker.yaml`](https://github.com/EV-OD/devlab/blob/main/tasks/04-containers/solution/compose.worker.yaml) and compare it with the API's. What differs, and why?

- `command: ["python", "worker.py"]` overrides the image's default command.
- `host=10.99.0.2` reaches Postgres over WireGuard. From inside the container the packets leave through Docker's network and are *masqueraded*: rewritten to look like they come from amd2's own `10.99.0.1`, the only address `pg_hba.conf` allows from Task 03. This is why you need no database changes.
- The password file is mounted read-only at `/run/pgpass`. It keeps its mode 600 and owner `notes-worker`, and the container runs as that same UID, so libpq accepts it.
- `healthcheck: disable: true`: the image's health check probes the web port, which the worker does not have.

Check on amd1 that new rows keep arriving in `note_stats` (the query from Task 03), then:

```bash
amd2$ sudo docker stats --no-stream
amd2$ free -m
```

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The image is built **on the server** | A build needs memory the app is using, and it only works if the server has network access and the source | 06 |
| Source files are copied with `git clone` and `cp` | Nothing says which commit is running; there is no rollback to a known image | 06 |
| No registry | Both servers build separately; they can drift apart | 06 |
| The `docker` engine has default settings | No daemon-wide log limits, no live-restore (containers stop when the engine restarts) | 09 |
| Compose files and `.env` were typed by hand | A rebuilt server has none of this | 09 |
| Containers and the host disk are not monitored | You will not notice a restart loop or a full disk | 07 |
| The container can still write to the database as `notes` | A compromised API process owns its data | 10 |
| Base image is pinned by a floating tag | `python:3.12-slim` changes under you; nothing scans it for known vulnerabilities | 10 |

## 9. Read more

- Dockerfile reference: https://docs.docker.com/reference/dockerfile/
- Build best practices (layer cache, slim images, `.dockerignore`): https://docs.docker.com/build/building/best-practices/
- Compose file reference: https://docs.docker.com/reference/compose-file/
- Networking overview (bridge, host, published ports): https://docs.docker.com/engine/network/
- Docker and iptables (why published ports bypass `INPUT`): https://docs.docker.com/engine/network/packet-filtering-firewalls/
- Run options: `--user`, `--init`, `--restart`, memory limits: https://docs.docker.com/reference/cli/docker/container/run/
- Resource constraints (memory, swap): https://docs.docker.com/engine/containers/resource_constraints/
- Logging drivers and the `local` driver: https://docs.docker.com/engine/logging/drivers/local/
- Security: capabilities, `no-new-privileges`, rootless: https://docs.docker.com/engine/security/
- Why the `docker` group is root-equivalent: https://docs.docker.com/engine/security/#docker-daemon-attack-surface
- PID 1 and signals in containers: https://docs.docker.com/engine/containers/multi-service_container/
- PostgreSQL peer authentication: https://www.postgresql.org/docs/16/auth-peer.html

## 10. Undo (return both machines to the end of Task 03)

```bash
amd1$ cd /opt/notes-stack && sudo docker compose down --rmi local
amd1$ sudo systemctl enable --now notes
amd1$ sudo rm -rf /opt/notes-stack ~/naive
amd2$ cd /opt/notes-stack && sudo docker compose down --rmi local
amd2$ sudo systemctl enable --now notes-worker
amd2$ sudo rm -rf /opt/notes-stack
```

`compose down` stops and removes the containers and their network; `--rmi local` also removes images built by the project.
Re-enabling the old systemd units returns you to the state before the cutover. Leave the Docker packages
installed if you plan to continue: Task 06 uses them.
