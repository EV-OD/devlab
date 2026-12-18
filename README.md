# devlab

A DevOps lab where you build one real system and let it hurt you.

There are no "break it, now fix it" chapters. Each task is a ticket, the kind a
teammate would hand you. You do it the obvious way, it mostly works, and then
something real goes wrong: sometimes immediately, sometimes only when you
test it, and sometimes the first fix you reach for fails too. You then move to
a better method, with every command explained.

## The website

Tickets are read in a web app, with browser consoles beside them. Each console is a
real shell on amd1 or amd2 (open as many as you like, as tabs or a grid, and they
survive a page reload). Every command block in a ticket has a **Paste into amd1**
style button: it puts the text on the prompt and waits for you to press Enter.

- `web/`: the UI (Preact, xterm.js). `internal/server/`: the Go server (login, tickets, consoles).
- `tasks/*/TASK.md`: the tickets. Each starts with a small header (`id`, `title`, `summary`, `runs_on`, `asked_by`, `minutes`).
- Run it on your laptop: put a bcrypt hash in `.dev-hash` (`go run ./cmd/devlab hash-password`), random text in `.dev-secret`, then `scripts/dev.sh`.
  Locally the only console target is a shell on your own machine.
- Deployment (push to `main` → GitHub Actions → amd2): see [deploy/README.md](deploy/README.md).

## The system

One tiny app (`app/`): a notes API backed by PostgreSQL. It stays small on
purpose. The infrastructure around it is what grows.

```
                          Cloudflare (free plan)
                  DNS · Tunnel · Access · R2 · Workers/Pages
                                  │
                    ┌─────────────┴─────────────┐
                    │ outbound-only tunnels      │
                    ▼                            ▼
          ┌──────────────────┐  wg0 10.99.0.x  ┌──────────────────┐
          │ amd1             │◄───────────────►│ amd2             │
          │ 954 MB, 1 vCPU   │  WireGuard      │ 954 MB, 1 vCPU   │
          │ app + Postgres   │                 │ worker, replica, │
          │ (primary)        │                 │ monitoring       │
          └──────────────────┘                 └──────────────────┘
```

Real constraints are part of the lesson: 954 MB RAM per box, no public IPs you
want to expose, Oracle Cloud's firewall layers, and Cloudflare's free-plan limits.
Many tools will not fit as-is, and finding that out is intended.

## How a task is laid out

Every `tasks/NN-name/TASK.md` has the same sections:

1. **The ticket**: what you are asked to deliver, in plain words, and why.
2. **Before you touch anything**: read-only commands to learn the machine.
3. **Attempt 1, the obvious way**: step by step, every command and flag explained.
4. **What goes wrong**: the failure you will actually see, with the real error text.
5. **Why it happens**: the mechanism underneath, not just the cure.
6. **Attempt 2, the better way**: step by step, with configs explained line by line.
7. **Prove it works**: commands whose output tells you pass or fail.
8. **What is still wrong**: the honest leftover problems. These become the next ticket.
9. **Read more**: official docs for everything used.
10. **Undo**: how to return the servers to a clean state.

Rule for yourself: run Attempt 1 for real before reading "What goes wrong".
If your result differs from what is written, that is a finding. Write it down.

## Roadmap

| # | Ticket | Where it runs | Pain you will hit |
|---|---|---|---|
| 01 | [First deploy of the notes API](tasks/01-first-deploy/TASK.md) | amd1 | pip refuses system installs, process dies on logout, shared superuser, plaintext secrets |
| 02 | [Give the notes API a real HTTPS address](tasks/02-real-url/TASK.md) | Cloudflare + amd1 | Oracle security list + iptables rule order, plain HTTP, scanners → tunnel, token handling, Access |
| 03 | [A worker on amd2 needs the notes database](tasks/03-second-node/TASK.md) | amd1 + amd2 | reload vs restart, `pg_hba.conf`, sequence grants, exposed port 5432 → WireGuard, least-privilege role, password file |
| 04 | [Package the API and the worker so they run the same anywhere](tasks/04-containers/TASK.md) | amd1 + amd2 | 1 GB image, `localhost` inside a container, peer auth and UIDs, published ports bypass the firewall, PID 1, unbounded logs, memory limits |
| 05 | [Someone dropped a table](tasks/05-backups/TASK.md) | amd1 + Cloudflare R2 | `pg_dump` is not a backup plan → WAL archiving, point-in-time restore drill |
| 06 | [Deploy on every push, and roll back when it breaks](tasks/06-deploy/TASK.md) | GitHub Actions + both | Host-key checking, build once, deploy by digest, forced-command key, health-gated release with rollback |
| 07 | [We found out from a user](tasks/07-observability/TASK.md) | amd2 | Swap hides memory pressure, exposed dashboards, symptom alerts, a worker that dies silently, dead-man switch, journald as the log store |
| 08 | [The primary died](tasks/08-failover/TASK.md) | amd1 + amd2 | Replication slots and their disk risk, split-brain and fencing, pg_rewind prerequisites, a whole-chain failover script, sync vs async |
| 09 | [Rebuild everything from git](tasks/09-rebuild/TASK.md) | Terraform + Ansible | Non-idempotent scripts, secrets in public git, Ansible roles with handlers and check mode, Terraform import, state in R2, plan/apply in CI |
| 10 | [Lock it down](tasks/10-lockdown/TASK.md) | all | Port-moving and fail2ban vs real exposure, evidence-based SSH hardening with a self-revert timer, wg0 blanket accept, SOPS/age and push protection, Access bypass probe |
| 11 | [Let the world read it without letting the world take it down](tasks/11-edge/TASK.md) | Cloudflare Workers/WAF | Publishing a write-capable API, origin exhaustion, caching the wrong things, query-string cache busting, per-IP limits, WAF allow-list, a stale-copy Worker and its quota |
| 12 | [Game day](tasks/12-gameday/TASK.md) | all | Chaos with a plan: SLOs, an outside observer, auto-revert timers, seven experiments, post-mortem and re-tests |

Kubernetes is deliberately not in the first pass: k3s plus monitoring does not
fit comfortably in 954 MB. It becomes a later optional task on a larger VM.

## Conventions

- Shell prompts: `local$` is your Mac, `amd1$` and `amd2$` are the servers.
- Never paste real secrets into a task file. Use the placeholders shown.
- Task 01 touches only what it creates (`notes` database, `notes` user, `/opt/notes`).
  Other databases on amd1 are left alone.
