---
id: 06
title: Deploy on every push, and roll back when it breaks
summary: Today a release means typing commands on two servers. Build the image once in CI, push it to a registry, and have each server install exactly that image, check it is healthy and undo the release if not.
runs_on: amd1, amd2, github
asked_by: Dana, platform lead
minutes: 150
---

# Task 06: Deploy on every push, and roll back when it breaks

## 1. The ticket

> Releasing the notes API means someone logs in to amd1, then amd2, copies files and
> runs `docker compose`. Last Friday the person doing it was in a hurry and one server
> got the new version while the other did not. Make a push to `main` release both
> servers, and if a release is broken, put the old one back without anyone getting out of bed.

Why this matters: the question is never "can we deploy?" but "what happens when the
deploy is bad?". A pipeline that is green while the service is down is worse than no pipeline.

Done means:
- A push that changes `app/` builds **one** image in GitHub Actions and releases it to amd1 (API) and amd2 (worker).
- Both servers run the **same, identified** image: you can say which commit is live.
- A release that does not become healthy is **rolled back automatically** and the workflow run is red.
- The deploy key can do one thing: release the notes image. It cannot get a shell.
- You have rolled back by hand once, and know how.

Prerequisites: Task 04 is done (both containers running with compose in `/opt/notes-stack`). Open a console on amd1 and on amd2. You also need a GitHub repository you can push to (this lab's own repository works) and its Settings page.

## 2. Before you touch anything

```bash
amd1$ cd /opt/notes-stack && docker compose ps && cat .env
amd1$ sudo docker image ls --digests
amd1$ sudo ss -tlnp | grep ':22 '
amd1$ sudo sshd -T | grep -Ei '^(passwordauthentication|permitrootlogin|pubkeyauthentication)'
amd1$ curl -4 -s https://ifconfig.me; echo
amd2$ curl -4 -s https://ifconfig.me; echo
```

| Command | What it tells you |
|---|---|
| `docker compose ps` / `cat .env` | What is running, and the UID/GID variables from Task 04. There is no record of *which version* of the code that is. |
| `docker image ls --digests` | The `DIGEST` column is the SHA-256 of an image's content. Your hand-built images show `<none>`: they were never in a registry. |
| `ss -tlnp \| grep ':22 '` | SSH listens on all addresses: GitHub's servers can reach it from the internet. That is necessary for push-based deploys, and also why the key must be locked down. |
| `sshd -T` | Effective SSH server settings. You want `passwordauthentication no`. |
| `curl -4 -s https://ifconfig.me` | The machine's public IPv4 address, to put in GitHub secrets. Write down both. |

## 3. Attempt 1: SSH from the pipeline and build on the server

The obvious pipeline: when someone pushes, connect to each server, copy the code, rebuild.

### 3.1 The first workflow

In your repository, create `.github/workflows/naive.yml`:

```yaml
name: Naive deploy
on:
  push:
    branches: [main]
    paths: ["app/**"]
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Deploy
        env:
          KEY: ${{ secrets.SSH_KEY }}
        run: |
          echo "$KEY" > key && chmod 600 key
          rsync -az -e "ssh -i key" app/ ubuntu@${{ secrets.AMD1_HOST }}:/opt/notes-stack/app/
          ssh -i key ubuntu@${{ secrets.AMD1_HOST }} "cd /opt/notes-stack && sudo docker compose up -d --build"
```

| Piece | Meaning |
|---|---|
| `on.push.branches` / `paths` | Run on pushes to `main` that touch `app/`. |
| `runs-on: ubuntu-latest` | A fresh GitHub-hosted virtual machine for this one run. |
| `secrets.SSH_KEY` | An encrypted value stored in the repository settings. GitHub masks it in logs. |
| `rsync -az` | Copy files (`-a` keep permissions and times, `-z` compress). Only differences are sent. |
| `ssh ... "command"` | Run one command on the server. |
| `up -d --build` | Rebuild the image from the copied sources and replace the container. |

You need a key for it. The quick way: use the one you already log in with (`cat ~/.ssh/id_ed25519` on your computer, paste it into the secret `SSH_KEY`), and set `AMD1_HOST` to amd1's public IP. For this task the Dockerfile is the one from Task 04: copy `Dockerfile` and `.dockerignore` from `tasks/04-containers/solution/` into `app/`, and the compose file there should still have `build: ./app`.

### 3.2 Run it

Change one comment line in `app/app.py` and push. Watch the **Actions** tab.

## 4. What goes wrong

### Problem A: "Host key verification failed"

```
No ECDSA host key is known for 203.0.113.10 and you have requested strict checking.
Host key verification failed.
```

On your laptop the first `ssh` to a new server asks "Are you sure you want to continue connecting?" and you type `yes`; the answer is stored in `~/.ssh/known_hosts`. The runner is a brand-new machine each time, with an empty `known_hosts` and nobody to answer. The popular "fix" is:

```
ssh -o StrictHostKeyChecking=no -i key ...
```

It works, and it switches off the one thing that tells you that you are talking to *your* server and not to something that intercepted the connection. The other popular fix, running `ssh-keyscan` in the workflow, is the same trap: it asks the network what the key is and then trusts the answer. A secret that the attacker could not have changed is what is needed.

### Problem B: the key is your whole account

The key you pasted into GitHub opens `ubuntu@` on both servers, with sudo, from anywhere. Anyone who can edit that repository's workflows (a collaborator, a compromised dependency, a malicious pull request on a misconfigured repo) can print it or use it. Rotating it means changing your own key everywhere.

### Problem C: the build runs where the database lives

```bash
amd1$ watch -n1 free -m
amd1$ sudo journalctl -fu earlyoom
```

Keep those open in two consoles and push again. The server downloads base layers, compiles nothing but still unpacks and installs on a one-CPU machine with 954 MB shared with Postgres. Memory use climbs, the API is slow while the build runs, and on a bad day the out-of-memory killer picks a victim. (If your run was fine, add `RUN pip install numpy` to the Dockerfile and try again to see what a heavier build does.) And it only works if the server can reach Docker Hub and PyPI at that moment.

### Problem D: green pipeline, dead service

Break the release on purpose. In `app/app.py` change the health query to `query("SELECT 1 FROM no_such_table")`, push, and look at the result:

```bash
amd1$ curl -s -o /dev/null -w '%{http_code}\n' localhost:8000/health
```

The workflow is **green**. `docker compose up -d --build` succeeded: it built an image and started a container, and that is all it promises. The API now answers 503 to every health check. Nothing told anyone. (`docker compose up --wait` would notice the unhealthy container and make the command fail. That is better, but the old container is already gone.)

### Problem E: you cannot go back

Revert the commit and the pipeline rebuilds from scratch while the site is down. There is nothing to roll back *to*: the old image on the server was a local build that the new build **replaced under the same name** (`notes:local`). Ask which commit is running now: `docker image ls` cannot tell you.

### Problem F: two pushes at once

Push twice within a minute. Both runs `rsync` into the same directory and both run `docker compose up --build`: the second can start while the first is half-way, and the server ends up with a mixture of two versions.

Revert the break and clean up the experiment, so that you start fresh:

```bash
amd1$ cd /opt/notes-stack && sudo docker compose up -d --build
```

Then delete `.github/workflows/naive.yml` and the secret `SSH_KEY` in GitHub (Settings → Secrets and variables → Actions) and remove the key you pasted: if it was your personal key it is worth rotating anyway.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Host key failure, then `StrictHostKeyChecking=no` | A new machine has no memory of your servers | Pin the host key you read **from the server** (not from the network) into a secret |
| Pipeline key opens everything | The key is a general login | Give automation its own key, restricted to one command |
| Build starves Postgres | Build and run on the same small machine | Build once in CI, ship the **artifact** |
| Green but down | "Command exit code 0" is not "service healthy" | The deploy must check the thing users depend on |
| Cannot roll back | Mutable names (`notes:local`, `:latest`) point to whatever was built last | Deploy **immutable identifiers**: a digest |
| Mixed versions | No mutual exclusion | Serialize releases (workflow `concurrency`, plus a lock on the server) |

## 6. Attempt 2: the better way

The shape:

```
push to main ──► GitHub Actions: check, build image, push to ghcr.io (get a digest)
                         │
                         ├─► ssh amd1 (forced command) ─► notes-release api    <digest>
                         └─► ssh amd2 (forced command) ─► notes-release worker <digest>
                                                  each: pull, switch, wait for healthy, else roll back
```

### 6.1 Move the image definition into the repository

```bash
local$ cp tasks/04-containers/solution/Dockerfile tasks/04-containers/solution/.dockerignore app/   # skip if you copied them for attempt 1
local$ cp tasks/06-deploy/solution/notes-release.yml .github/workflows/notes-release.yml
```

This is the reference file `tasks/06-deploy/solution/notes-release.yml`. Read it before you commit. The key points:

| Piece | Why |
|---|---|
| `concurrency: group: notes-release, cancel-in-progress: false` | One release at a time; a second push **waits**, it does not cancel a release in the middle of its work. |
| `permissions: contents: read, packages: write` | The run's built-in token can read code and push packages and **nothing else**. Least privilege is a one-line habit. |
| `py_compile` step | A syntax error is caught in seconds, before any image is built. It cannot catch a *runtime* error (we will do one on purpose). |
| `docker/build-push-action` with `context: app`, `platforms: linux/amd64` | Builds the image on the runner. Both servers are x86_64 (check with `uname -m`). `cache-from/to: type=gha` reuses layers between runs. |
| `tags: ...:${{ github.sha }}` | A tag you can map back to a commit. But tags can be moved: for the release we use the **digest**. |
| `outputs.digest` | The SHA-256 of the pushed image, for example `sha256:4f1c...`. Content-addressed: it can never refer to anything else. |
| Secrets passed through `env:` and used as `"$VAR"` | Never paste `${{ secrets.X }}` straight into a shell script: the text is substituted *before* the shell sees it, so a value with quotes breaks (or exploits) the command. |
| `StrictHostKeyChecking=yes`, `BatchMode=yes` | Fail instead of asking questions or trusting unknown hosts. |

### 6.2 A key that can only release

On amd1, generate a key pair for GitHub:

```bash
amd1$ ssh-keygen -t ed25519 -N '' -C 'github-notes-deploy' -f ~/notes-deploy-key
amd1$ cat ~/notes-deploy-key.pub
amd1$ cat ~/notes-deploy-key
```

- `-t ed25519` modern, short keys. `-N ''` no passphrase: a CI key cannot type one, so protecting it falls to restricting what it can do. `-C` a label. `-f` where to write the pair (`-key` private, `-key.pub` public).
- Copy the **whole private key** (including the `-----BEGIN` and `-----END` lines) into a GitHub secret named `NOTES_SSH_KEY`. Then destroy the file on amd1: `shred -u ~/notes-deploy-key`.

Now put the **host keys** in a secret, read from the machines themselves through the console you already trust:

```bash
amd1$ echo "$(curl -4 -s https://ifconfig.me) $(cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)"
amd2$ echo "$(curl -4 -s https://ifconfig.me) $(cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)"
```

Each prints one `known_hosts` line: `<ip> ssh-ed25519 AAAA...`. `cut -d' ' -f1,2` keeps the type and the key and drops the comment. Put both lines in the secret `NOTES_KNOWN_HOSTS`. Also create secrets `AMD1_HOST` and `AMD2_HOST` with the two IPs.

That is how the problem in A is solved without turning checking off: the runner will refuse any server whose key is not one of these two.

### 6.3 The release script on each server

Copy `tasks/06-deploy/solution/` to both servers (`git clone`, as in Task 04). Read `notes-release.sh`:

| Part | What it does and why |
|---|---|
| `[[ $img =~ ^ghcr\.io/ev-od/notes@sha256:[0-9a-f]{64}$ ]]` | The only input is an image reference of exactly this shape. Not a command, not a different registry. |
| `exec 9>/var/lock/... ; flock -w 120 9` | Take a lock on file descriptor 9; wait up to two minutes if another release is running. The server-side twin of the workflow's `concurrency`. |
| `docker pull -q "$img"` before anything changes | If the image cannot be fetched, nothing is touched. |
| `set_image` | Rewrites the `IMAGE=` line in `.env` through a temp file and `mv`: an atomic replace, so a crash never leaves a half-written file. |
| `up -d --no-build --force-recreate "$svc"` | Start the service from the image that is already local. `--no-build` makes sure nothing is built here. |
| `wait_ready` | Up to 90 seconds: **healthy** for the API (the image's `HEALTHCHECK` hits `/health`, which touches the database); for the worker, which has none, "still running with no restarts after 20 seconds". A restart counter above zero means a crash loop: fail at once. |
| the `else` branch | Logs the last 20 lines, writes the **previous** image back into `.env`, recreates the container, and exits non-zero, so the workflow turns red. |
| `image prune -af --filter until=168h` | Delete images unused for a week so the disk does not fill up. The previous release is still there for a week of fast rollbacks. |

`notes-release-ssh.sh` is the **forced command**: in `authorized_keys` the key is written as

```
command="/usr/local/sbin/notes-release-ssh api",restrict ssh-ed25519 AAAA...
```

- `command="..."`: whatever the client asks for, SSH runs this instead. The client's request arrives in `$SSH_ORIGINAL_COMMAND` as text, and the wrapper only accepts one word shaped like an image reference.
- `restrict`: turns off every extra: terminals, port forwarding, agent forwarding, X11.
- The `sudoers` line allows the deploy account to run exactly one program as root, because talking to Docker is root-equivalent: so that program must stay small and strict.

`setup-deploy-user.sh` creates all of this. First put `compose.yaml` in place, and tell it which image is running right now (the rollback target for the very first release):

```bash
amd1$ cd /opt/notes-stack && cp /tmp/devlab/tasks/06-deploy/solution/compose.api.yaml compose.yaml
amd1$ echo 'IMAGE=notes:local' | sudo tee -a .env >/dev/null
amd1$ sudo docker compose config --quiet && echo valid
amd1$ sudo docker compose up -d --no-build
amd1$ sudo bash /tmp/devlab/tasks/06-deploy/solution/setup-deploy-user.sh api "$(cat ~/notes-deploy-key.pub)"
amd2$ cd /opt/notes-stack && cp /tmp/devlab/tasks/06-deploy/solution/compose.worker.yaml compose.yaml
amd2$ echo 'IMAGE=notes:local' | sudo tee -a .env >/dev/null
amd2$ sudo docker compose config --quiet && echo valid
amd2$ sudo docker compose up -d --no-build
```

(For amd2, copy `notes-deploy-key.pub` over first, or paste its one line into the command as a quoted string, and run `setup-deploy-user.sh worker "<that line>"`.) `compose.api.yaml` differs from Task 04 in two places: `image: ${IMAGE:-notes:local}` replaces `build:` (the server no longer builds), and the health check runs every 5 seconds. Docker's default is **every 30 seconds with the first check after 30 s**, which would make every release wait half a minute for nothing.

Test the restrictions yourself from amd1, with the private key before you destroy it:

```bash
amd1$ ssh -i ~/notes-deploy-key -o IdentitiesOnly=yes notes-deploy@localhost 'bash -c "id"'; echo "exit=$?"
amd1$ ssh -i ~/notes-deploy-key -o IdentitiesOnly=yes notes-deploy@localhost 'ghcr.io/other/evil@sha256:00'; echo "exit=$?"
```

Both are refused with a message from the wrapper. (If SSH asks about the host key, answer `yes` once: this is your own machine.) Now `shred -u ~/notes-deploy-key`.

### 6.4 First release, and the failure you should expect

Commit the Dockerfile and the workflow and push to `main`. The `build` job succeeds. The `deploy` job probably fails on amd1:

```
Error response from daemon: ... unauthorized
(or: denied: ...)
```

Why: a package created through GitHub Actions starts **private**, even in a public repository, and the server has no credentials. Two ways to fix it. One is to hand the server a registry login (a personal access token with `read:packages`, stored on each machine: one more secret to guard and rotate). The other is to make the package public: it only holds code that is already public. Go to your profile or organization → **Packages** → `notes` → *Package settings* → *Change visibility* → Public. Then re-run the failed workflow (Actions → the run → *Re-run failed jobs*).

(If you would rather keep the image private, use a read-only token and `docker login ghcr.io` on both servers as root; the trade-off is that credential.)

## 7. Prove it works

### 7.1 A good release

```bash
amd1$ cd /opt/notes-stack && cat .env | grep IMAGE && sudo docker compose ps
amd2$ cd /opt/notes-stack && cat .env | grep IMAGE && sudo docker compose ps
```

Both show the **same** `ghcr.io/ev-od/notes@sha256:...` and the API is `healthy`. Match that digest to the one in the Actions run (the build job's summary).
Which commit is that? The image is also tagged with the commit SHA:

```bash
amd1$ sudo docker image ls --digests ghcr.io/ev-od/notes
```

### 7.2 A bad release that is caught

Change the health query in `app/app.py` again to `query("SELECT 1 FROM no_such_table")` and push. Then:

- On amd1, in a second console: `watch -n1 'sudo docker compose -f /opt/notes-stack/compose.yaml ps'` and watch it go `starting`, then `unhealthy`, then recreate.
- In Actions the **deploy job is red**, with the log of the failed container and the line `rolled back: api is running ghcr.io/ev-od/notes@sha256:...`.
- Check the service never stayed down for long: `curl -s localhost:8000/health` answers `{"ok": true}` again within seconds of the failure, and `.env` holds the *previous* digest.
- The worker was not touched: the job stops at the first failing step. Check `amd2$ grep IMAGE /opt/notes-stack/.env` shows the old digest.

### 7.3 A bad release that CI cannot see

A failure that is only visible when the program runs: in `app/app.py` change `os.environ["DATABASE_DSN"]` to `os.environ["DATABASE_URL"]` and push. The syntax check passes and the image builds fine. The container starts, raises `KeyError` and exits, and Docker restarts it again and again.

```bash
amd1$ sudo docker compose -f /opt/notes-stack/compose.yaml ps
amd1$ sudo docker compose -f /opt/notes-stack/compose.yaml logs --tail 5 api
```

The release script sees a restart count above zero, gives up immediately (it does not wait for the 90 seconds) and rolls back. Restore both lines in `app.py` afterwards and push a good release.

### 7.4 Roll back by hand

Pretend the release is bad in a way no check can see (the wrong colour of button, say). Find the previous digest in the Actions history, or from the image list, and release it with the same tool that CI uses:

```bash
amd1$ sudo docker image ls --digests ghcr.io/ev-od/notes
amd1$ sudo /usr/local/sbin/notes-release api ghcr.io/ev-od/notes@sha256:<previous digest>
```

(Seconds, with no build. Do the same on amd2 for `worker`.) A rollback is just a release of an older digest, and it goes through the same health check.

### 7.5 Two pushes at once

Push two commits to `app/` quickly. In Actions the second run shows as **Queued** (waiting on the concurrency group) and starts after the first one finishes.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| Nobody is told that a release failed or was rolled back | The only signal is a red run you might not look at | 07 |
| The API and the worker are released one after the other | For a short window they run different versions; a release that changes the database would break one of them | 08 |
| Database changes are manual | A new column needs a migration step with the same safety as a release | 08 |
| SSH is open to the whole internet | The key is restricted, but every scanner can still try | 10 |
| Base image `python:3.12-slim` is not pinned or scanned | The same Dockerfile can build different images next month | 10 |
| The servers' own setup (compose files, `.env`, the deploy user) was typed by hand | Losing a server means redoing 6.2 and 6.3 | 09 |
| No staging environment | The first place a release runs for real is production | later |
| Workflow permissions and secrets are in one repository | Anyone who can edit workflows can change what gets deployed | 10 |

## 9. Read more

- GitHub Actions workflow syntax (`on`, `concurrency`, `permissions`, `env`): https://docs.github.com/actions/reference/workflow-syntax-for-github-actions
- Security hardening for Actions (script injection, secrets, least privilege): https://docs.github.com/actions/security-for-github-actions/security-guides/security-hardening-for-github-actions
- `GITHUB_TOKEN` permissions: https://docs.github.com/actions/security-for-github-actions/security-guides/automatic-token-authentication
- GitHub Container Registry, visibility and access: https://docs.github.com/packages/working-with-a-github-packages-registry/working-with-the-container-registry
- `docker/build-push-action` and its outputs: https://github.com/docker/build-push-action
- Image digests (content-addressable references): https://docs.docker.com/dhi/core-concepts/digests/
- Compose `up --wait`, `--no-build`, `--force-recreate`: https://docs.docker.com/reference/cli/docker/compose/up/
- Dockerfile `HEALTHCHECK` and its timing options: https://docs.docker.com/reference/dockerfile/#healthcheck
- `authorized_keys` options `command=` and `restrict`: https://man.openbsd.org/sshd.8#AUTHORIZED_KEYS_FILE_FORMAT
- Host key checking (`known_hosts`, `StrictHostKeyChecking`): https://man.openbsd.org/ssh_config#StrictHostKeyChecking
- `flock(1)`: https://man7.org/linux/man-pages/man1/flock.1.html
- `sudoers` and `visudo`: https://www.sudo.ws/docs/man/sudoers.man/

## 10. Undo (return to the end of Task 05)

```bash
amd1$ cd /opt/notes-stack && sudo sed -i '/^IMAGE=/d' .env
amd1$ sudo cp /tmp/devlab/tasks/04-containers/solution/compose.api.yaml compose.yaml && sudo docker compose up -d --build
amd2$ cd /opt/notes-stack && sudo sed -i '/^IMAGE=/d' .env
amd2$ sudo cp /tmp/devlab/tasks/04-containers/solution/compose.worker.yaml compose.yaml && sudo docker compose up -d --build
amd1$ sudo deluser --remove-home notes-deploy; sudo rm -f /etc/sudoers.d/notes-deploy /usr/local/sbin/notes-release /usr/local/sbin/notes-release-ssh
amd2$ sudo deluser --remove-home notes-deploy; sudo rm -f /etc/sudoers.d/notes-deploy /usr/local/sbin/notes-release /usr/local/sbin/notes-release-ssh
```

In GitHub: delete the secrets (`NOTES_SSH_KEY`, `NOTES_KNOWN_HOSTS`, `AMD1_HOST`, `AMD2_HOST`), the workflow file, and the `notes` package if you want it gone. For the Task 04 compose files to build again, the `app/` directory on the servers must still hold the Dockerfile and the sources.
