---
id: 12
title: Game day
summary: Everything is built. Now break it on purpose, in a controlled way, and measure how long detection and recovery really take. Write down what surprised you and fix it.
runs_on: amd1, amd2, cloudflare, github
asked_by: Dana, platform lead
minutes: 240
---

# Task 12: Game day

## 1. The ticket

> We have backups, a replica, alerts, a deploy pipeline and a locked-down edge. Every
> one of them was tested **alone, in calm weather**. The board wants a number: how long
> are we down when something breaks, and how long until we know? I don't want guesses.
> Run a game day. Break things on purpose, with a plan, and bring me measurements,
> a list of surprises and tickets for each of them.

Why this matters: a system's real behaviour under failure is not what the diagrams say.
Backups that were never restored, alerts that were never fired, failovers that were never
rehearsed all *feel* like safety and may be nothing. A **game day** is a scheduled,
supervised exercise where you inject failures and compare what you expected with what
happened. The goal is not to prove that the system is good: it is to **find out what you
did not know**, cheaply, while you are watching, instead of at 3 a.m.

Done means:
- A written **plan** for each experiment: steady state, hypothesis, what you break, how far it can spread, when you stop, how you undo it.
- A **scoreboard** kept *outside* the systems you break, with time to detect (TTD) and time to recover (TTR) for each experiment.
- At least seven experiments run: a killed process, a stopped tunnel, a killed database, a full disk, a cut private link, a dead alert path, and the loss of the whole primary.
- A **blameless post-mortem** with the surprises, and an action item on your board for each one, **and** at least two fixed and re-tested.
- Your answer to the board, as numbers, next to the targets.

Prerequisites: Tasks 01–11 are in place (skip an experiment whose task you did not do). **The standby from Task 08 must be streaming and a recent base backup from Task 05 must exist** before you start: experiments that kill the primary without a standby are not game days, they are accidents. Open a console on amd1 and on amd2 **over public SSH** (not through the lab website: two of the experiments cut the link that the website's consoles use). Have your phone ready for alerts.

## 2. Before you touch anything

Decide what "working" means, as numbers, before you break anything. Otherwise any result can be explained away.

**Service level objectives (SLOs).** Pick two for the notes service and write them down:

| SLO | Example target | What it allows |
|---|---|---|
| Availability: the public notes URL answers correctly | 99.5 % per 30 days | 3 h 36 min of downtime per month |
| Freshness: the worker writes a row at least every minute | 99 % of minutes | about 7 hours of lateness per month |
| Data loss on failover (RPO) | at most a few seconds | Async replication, Task 08 |
| Time to restore service after losing amd1 (RTO) | 15 minutes | A scripted failover with a human decision |

The gap between 100 % and your target is the **error budget**: the amount of failure you can afford. A game day *spends* some of it on purpose.

Then record the current state of everything, so you can tell "back to normal" from "looks fine":

```bash
amd2$ q() { curl -s --data-urlencode "query=$1" http://127.0.0.1:9090/api/v1/query | python3 -c 'import sys,json; r=json.load(sys.stdin)["data"]["result"]; print(r[0]["value"][1] if r else "n/a")'; }
amd2$ echo "probe:    $(q 'probe_success{job="probe_notes"}')"
amd2$ echo "worker age (s): $(q 'notes_stats_last_row_age_seconds')"
amd2$ echo "standbys streaming: $(q 'pg_standbys_streaming')"
amd2$ echo "disk free % amd1: $(q '100 * node_filesystem_avail_bytes{host="amd1",mountpoint="/"} / node_filesystem_size_bytes{host="amd1",mountpoint="/"}')"
amd2$ echo "alerts firing: $(curl -s http://127.0.0.1:9090/api/v1/alerts | python3 -c 'import sys,json; print(len([a for a in json.load(sys.stdin)["data"]["alerts"] if a["state"]=="firing" and a["labels"]["alertname"]!="Watchdog"]))')"
amd1$ sudo -u postgres psql -Atc "SELECT client_addr, state, sync_state FROM pg_stat_replication;"
amd1$ sudo -u postgres bash -c '. /etc/pg-backup/env; rclone lsf --format "tp" "r2:$BUCKET/base/" | sort | tail -2'
```

| Command | What it tells you |
|---|---|
| `q()` | A tiny helper that asks Prometheus (Task 07) a question and prints one number. |
| the five `echo` lines | The **steady state**: one probe passes, the worker is fresh, one standby is streaming, there is plenty of disk, and **no alerts are firing**. Write them down. If any of them is already wrong, **stop and fix it first**: you cannot see what an experiment breaks if the baseline is broken. |
| `pg_stat_replication` | The standby from Task 08 is streaming. This is the safety net for the experiments that touch the primary. |
| the base backup listing | A backup less than a day old exists (Task 05). This is the safety net for the experiments that touch data. |

## 3. Attempt 1: chaos by hand

The obvious way to "test resilience": break things and see what happens. Try three, quickly, with no plan.

```bash
amd2$ sudo fallocate -l "$(df --output=avail -B1 / | tail -1)" /fill.img 2>&1 | tail -1     # fill amd2's disk
amd1$ sudo docker kill "$(sudo docker compose -f /opt/notes-stack/compose.yaml ps -q api)"
amd2$ sudo reboot
```

(`fallocate -l N file` reserves N bytes of disk instantly, without writing them. The first command asks for **all** the free space; it may fail or stop short because of the filesystem's reserved blocks: look at what `df -h /` says afterwards.) Then go and look at your phone and your dashboards.

## 4. What goes wrong

### Problem A: you learned nothing you can write down

Answer, from memory: how long was the API down after the `docker kill`? How long until you were told? Did the disk fill produce an alert, and when? Was the reboot visible to users? You do not know: you looked at a graph afterwards and it "seemed fine". Without a hypothesis you cannot be surprised, and without timestamps you cannot compare. The experiment produced a story, not a measurement.

### Problem B: the tools died with the target

```bash
amd2$ df -h /
amd2$ sudo systemctl status prometheus --no-pager | head -5
amd2$ sudo journalctl -u prometheus -n 5 --no-pager
```

Amd2 **hosts the monitoring** (Task 07). With its disk full, Prometheus cannot write its data and the alerting stops with it: during the disk-fill experiment you were blind to the very thing you were testing. The lab website's consoles also run on amd2 and reach amd1 over WireGuard: cut that link and you lose your hands too. A game day needs an **observer that does not share fate** with what you are breaking.

Clean up: `amd2$ sudo rm -f /fill.img`, restart what complained (`sudo systemctl restart prometheus`, `sudo docker compose -f /opt/notes-stack/compose.yaml up -d`).

### Problem C: nothing undoes the damage by itself

If your SSH connection had dropped just after the `fallocate`, how would you have removed the file? On a machine with a full disk, logins can fail or hang (the system cannot write its login record or open a temporary file), and the cloud provider's **serial console** may be your only way in. An experiment whose undo depends on the thing you broke is a one-way door.

### Problem D: nobody was told, nothing could stop it

The reboot took the worker and the monitoring down for minutes; the tunnel for the lab website was down too. There was no announcement, no abort condition ("stop if the database is unavailable for more than 5 minutes"), no limit to how far it could spread, and nobody watching. In a team this is how a game day becomes an outage and a bad week. **Chaos is a discipline of control**, not of randomness.

### Problem E: fixing what you found is not the same as knowing it is fixed

Suppose you change something after an experiment. How do you know the change works? The only proof is to **run the same experiment again** and see a different number. Without the before-and-after, improvements are beliefs.

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Nothing learned | No hypothesis, no numbers | Define **steady state** and a **hypothesis**; record times |
| Blind during the test | Monitoring shares fate with the target | Observe from **outside** the blast radius |
| No way back | The undo depends on the broken thing | Arm a **timed automatic revert before** injecting |
| Surprise for the team | No plan, no abort | Announce, limit the **blast radius**, write an **abort condition** |
| Unverified fix | No re-run | **Re-test** after every fix |

The method (the discipline behind "chaos engineering"), in five lines:

1. Define the **steady state**: measurable signs that the system is working.
2. State a **hypothesis**: "if we do X, the steady state will return within T and alert Y will fire."
3. Inject **one** failure at a time, as small as will teach you something (the *blast radius*).
4. **Observe** from outside and record times: TTD (time to detect: from the failure to the first alert or human notice), TTM (time to mitigate: from the failure to users being served again) and TTR (time to recover: to full normal, including redundancy).
5. **Learn and fix**: compare with the hypothesis, write down every difference, and turn each into a ticket.

## 6. Attempt 2: the better way

### 6.1 The observer: outside the blast zone, on your computer

The scoreboard must not run on amd1 or amd2. On your computer, `observe.sh` probes a public URL every two seconds and writes a time-stamped line each time:

```bash
local$ cat > observe.sh <<'EOF'
#!/usr/bin/env bash
# usage: observe.sh <url> [seconds-between-probes] [extra curl args...]
url=${1:?url}; every=${2:-2}; shift $(( $# < 2 ? $# : 2 ))
while true; do
  now=$(date -u +%FT%TZ)
  out=$(curl -s -o /dev/null -m 5 -w '%{http_code} %{time_total}' "$@" "$url") || out="000 5"
  echo "$now,${out// /,}" | tee -a observe.csv
  sleep "$every"
done
EOF
local$ chmod +x observe.sh
local$ cat > outages.sh <<'EOF'
#!/usr/bin/env bash
# Prints every outage in observe.csv: start, end, seconds. A probe is "bad" unless it is HTTP 200.
awk -F, '
  function ts(s,  t) { gsub(/[-:TZ]/, " ", s); return mktime(s) }
  $2 != 200 && !bad { bad = 1; start = $1 }
  $2 == 200 && bad  { bad = 0; printf "outage %s -> %s  %d s\n", start, $1, ts($1) - ts(start) }
' observe.csv
EOF
local$ chmod +x outages.sh
```

(`outages.sh` uses `mktime`, which exists in GNU `awk`; on macOS install it with `brew install gawk` and run it with `gawk`.) Start it in a terminal that you keep open for the whole day, against the URL users use (the public feed of Task 11, or the notes URL with the Access service-token headers from Task 02 as the extra `curl` arguments):

```bash
local$ ./observe.sh https://public.sevenx.com.np/notes 2
local$ ./observe.sh https://notes.sevenx.com.np/health 2 -H "CF-Access-Client-Id: $CID" -H "CF-Access-Client-Secret: $CSEC"
```

| Piece | Meaning |
|---|---|
| `-m 5` | Give up after 5 seconds: a hang counts as a failure, as it would for a user. |
| `-w '%{http_code} %{time_total}'` | Print the status and the total time, so you see slowness as well as failure. |
| `tee -a observe.csv` | Show the line **and** append it to a file: the record. |
| `outages.sh` | Turns "a pile of lines" into outages with durations: the number you will report. |

**The record of what you did.** Also keep a manual log (a text file, one line per action with the time: the *scribe's* job; if you are alone, you are the scribe). Write the time of every message that arrives on your phone: that is your TTD.

### 6.2 The guard: arm the undo before every injection

On **both** servers, install a small helper that schedules the revert first and logs both steps:

```bash
amd1$ sudo tee /usr/local/sbin/chaos >/dev/null <<'EOF'
#!/usr/bin/env bash
# usage: chaos <minutes> '<revert command>' -- <inject command...>
# Arms a timer that runs the revert command after <minutes>, THEN injects.
set -euo pipefail
mins=${1:?minutes}; revert=${2:?revert command}; [[ ${3:-} == -- ]] || { echo "usage: chaos <minutes> '<revert>' -- <inject...>" >&2; exit 2; }
shift 3
unit="chaos-revert-$(date +%s)"
systemd-run --quiet --on-active="${mins}m" --unit="$unit" /bin/sh -c "$revert"
log=/var/log/gameday.log
echo "$(date -u +%FT%TZ) ARMED  revert in ${mins}m ($unit): $revert" | tee -a "$log"
echo "$(date -u +%FT%TZ) INJECT $*" | tee -a "$log"
"$@" || echo "inject command exited non-zero"
echo "undo now:  systemctl stop $unit.timer; $revert" | tee -a "$log"
EOF
amd1$ sudo chmod 755 /usr/local/sbin/chaos
```

Paste the same script on amd2 too (same `tee` and `chmod`). The idea: **the revert runs from the timer, not from you**. It still works if your session dies, if the disk is full, if you forget. `systemd-run --on-active=5m` creates a one-off timer `chaos-revert-<n>.timer`. To undo early, stop the timer and run the revert yourself, as the last line says.

### 6.3 The experiment card

Each experiment gets a card. Fill the *expected* columns **before** running; the *actual* ones during.

| Field | |
|---|---|
| Name | |
| Steady state (what you check first) | |
| Hypothesis | "After X, the service recovers by itself in ≤ T; alert A fires in ≤ D." |
| Injection | the exact command |
| Blast radius | which users, which machines, which data |
| Abort condition | "stop and revert if ..." |
| Revert | the exact command, and the armed timer |
| Expected TTD / TTM | |
| **Actual** TTD / TTM / TTR | |
| Surprise | |
| Action | |

### 6.4 Pre-flight checklist (every time)

1. The observer and the log are running; your phone is on.
2. The steady-state block from section 2 is **green**: one standby streaming, no alerts firing, a base backup under 24 h old.
3. A **test alert** reaches your phone (Task 07, 6.6): the alert path works *now*.
4. The revert is armed (the `chaos` helper does it). You know where the **Oracle console** (serial console and instance restart) is, in case SSH is gone.
5. You told whoever depends on this lab that it will be flaky for the next hour.
6. A time limit: **stop injecting after 15 minutes**, regardless of results.

### 6.5 The experiments

Run them **one at a time**, in this order (from small to large). After each: restore the steady state, wait until all five numbers of section 2 are green again, and only then go on.

#### E1: a process dies and comes back (small)

*Hypothesis:* Docker restarts the API (Task 04's `restart: unless-stopped`) within about 5 seconds; users see a short burst of errors; **no alert fires** (it should not: this is not worth waking someone).

```bash
amd1$ sudo chaos 3 'docker compose -f /opt/notes-stack/compose.yaml up -d api' -- docker kill "$(docker compose -f /opt/notes-stack/compose.yaml ps -q api)"
amd1$ sudo docker inspect -f 'restarts={{.RestartCount}} started={{.State.StartedAt}}' "$(sudo docker compose -f /opt/notes-stack/compose.yaml ps -q api)"
local$ ./outages.sh | tail -3
```

Look at: the outage length in `outages.sh`, whether the health check had to pass first, and whether any alert reached your phone. Compare with the `for: 2m` in your rules: *this is the point of a `for:` clause*. A failure that heals itself in 10 seconds is not an incident; one that lasts 2 minutes is.

#### E2: the tunnel stops (the edge disappears)

Two variants, because they behave differently:

```bash
amd1$ sudo chaos 3 'systemctl start cloudflared' -- systemctl kill -s KILL cloudflared     # variant 1: crash
amd1$ sudo chaos 6 'systemctl start cloudflared' -- systemctl stop cloudflared             # variant 2: stopped on purpose
```

*Hypothesis:* a crash is restarted by systemd in about 5 seconds (`Restart=on-failure`, Task 02) and nothing alerts; a **clean stop** stays stopped (`on-failure` does not restart a service you stopped cleanly), so users get Cloudflare's **error 1033** until the revert, and `NotesUnreachable` pages you after about 2 minutes plus the group wait.

Note for each: what users saw (`curl -si https://notes.sevenx.com.np/health`), the time you got the message, and the outage length. The difference between a failure that **heals** and one that needs a human is the most useful thing a game day shows. Also check what the lab website did: it runs through a *different* tunnel on amd2, so it should be unaffected: is it?

#### E3: the database is killed

*Hypothesis:* ask yourself first. Does systemd restart PostgreSQL after `SIGKILL`? Does the standby reconnect? How long is crash recovery? How many requests fail? Write your guess; then:

```bash
amd1$ sudo chaos 5 'systemctl start postgresql@16-main' -- systemctl kill -s KILL postgresql@16-main
amd1$ sleep 20; systemctl is-active postgresql@16-main
amd1$ sudo journalctl -u postgresql@16-main --since "2 min ago" --no-pager | tail -15
amd1$ sudo -u postgres psql -Atc "SELECT client_addr, state FROM pg_stat_replication;"
local$ ./outages.sh | tail -3
```

Read the journal for `database system was interrupted`, `redo starts at`, `database system is ready to accept connections`: the gap between the first and last timestamps is **crash recovery time**. If the service is `inactive` and nobody restarted it, you have found a finding: the Debian unit does not restart a killed cluster by default. Be careful with the fix: an automatic restart is exactly what Task 08 warned about. If you ever fail over to the standby while systemd is still trying to restart the old primary, you build a split-brain by yourself. Your `promote-notes` runbook **fences by masking** the unit (`systemctl mask`), which blocks a restart: any fix must keep that property.

#### E4: the disk fills

*Hypothesis:* the `DiskWillFill` rule from Task 07 uses `predict_linear` over six hours with `for: 30m`. A sudden jump (a big file appearing at once) looks like an extreme slope, so you expect it to fire after about 30 minutes: **too slow for something that can stop the database in seconds**. Test:

```bash
amd1$ df --output=avail -B1G / | tail -1
amd1$ sudo chaos 15 'rm -f /var/tmp/ballast' -- bash -c 'fallocate -l $(( $(df --output=avail -B1G / | tail -1) - 6 ))G /var/tmp/ballast'
amd1$ df -h /
amd1$ sudo -u postgres psql -d notes -c "CREATE TABLE game_fill AS SELECT g, md5(g::text) FROM generate_series(1, 2000000) g;" -c "DROP TABLE game_fill;"
```

| Piece | Meaning |
|---|---|
| `fallocate -l N file` | Reserve N bytes instantly. Here: everything free except **6 GB**: a **bounded** fill, with room for PostgreSQL to survive. |
| `$(( ... - 6 ))G` | Free space in GB, minus 6. You never ask for the last gigabytes. |
| `chaos 15 'rm -f ...'` | If anything goes wrong, the file is deleted by the timer in 15 minutes. |
| the `CREATE TABLE ... DROP TABLE` | Write some real data while the disk is nearly full; it should still work with 6 GB free. |

Now watch (5 minutes) whether **any** alert fires. It will not, in time, and that is the **finding**: you have no alert for "the disk is *almost full*" as a plain threshold. (Run the same with 2 GB left only if you have proof that the disk cannot reach 0 % for PostgreSQL: the filesystem keeps a **reserved** slice for root, typically 5 %, which `df` does not show as free for ordinary users and which `fallocate` as root *can* consume. Be careful: **never** let PostgreSQL meet a full disk during a game day on the only copy of the data.)

Revert at once when you have the finding: `sudo systemctl stop chaos-revert-*.timer; sudo rm -f /var/tmp/ballast; df -h /`.

#### E5: the private link is cut

*Hypothesis:* the worker cannot reach the database (it runs against a primary across the link), `HostDown` and `StandbyNotStreaming` fire in 2 to 3 minutes, the API on amd1 is **unaffected** (it uses the local socket), and once the link is back the standby **catches up by itself**.

Cut it **on amd2**, from a **public** SSH session (the lab website's consoles use this link):

```bash
amd2$ sudo chaos 6 'iptables -D INPUT -i wg0 -j DROP' -- iptables -I INPUT 1 -i wg0 -j DROP
amd2$ ping -c 2 -W 1 10.99.0.2; echo "exit=$?"
amd2$ sudo docker compose -f /opt/notes-stack/compose.yaml logs --tail 5 worker
local$ ./outages.sh | tail -3
```

`-I INPUT 1 -i wg0 -j DROP` drops everything arriving from WireGuard, which also kills the replies to amd2's own requests: the link is dead in both directions. Wait for the alerts. Look at:

- How long until the worker's `WorkerStalled` fires (you built it for exactly this)?
- What did the **worker** do while the link was down? Open `app/worker.py` and look at how it connects: is there a **connect timeout**? A connection attempt with no timeout can hang for minutes and hide the failure from your logs. If it does, that is a finding.
- On amd1: `sudo -u postgres psql -c "SELECT slot_name, active, wal_status FROM pg_replication_slots;"`: the slot is inactive, retaining WAL for amd2 (the cap from Task 08 protects the disk).

After the revert (or `iptables -D ...` yourself) watch for **the standby to catch up** and the alerts to clear, with timestamps. Optional, if your kernel supports it (`sudo modprobe sch_netem` succeeds): instead of cutting the link, make it **bad**: `sudo chaos 6 'tc qdisc del dev wg0 root' -- tc qdisc add dev wg0 root netem delay 300ms 100ms loss 10%` (`netem` adds delay with jitter and random packet loss). A half-broken network is harder to handle than a dead one: timeouts that are too long and retries that pile up show up here and not in the clean cut.

#### E6: the alert path itself fails

All the alerts in the world are useless if the message never arrives. *Hypothesis:* you will **not** notice that Telegram delivery is broken, until the day it matters. Test it safely:

1. In `@BotFather`, **revoke** the bot's token (`/revoke`). Do not put the new one in place yet.
2. Fire a test alert (Task 07, 6.6) and wait a minute: no message arrives.
3. Check whether the system noticed: `curl -s http://127.0.0.1:9093/metrics | grep notifications_failed`. The counter rises, but **nothing is watching it**. The Watchdog (healthchecks.io) is still green because Alertmanager itself is alive. You have found a hole: monitoring can fail silently.
4. Restore: put the new token in `/etc/alertmanager/telegram_token`, restart Alertmanager, send a test alert.

The finding becomes a rule (6.6 below): alert on `increase(alertmanager_notifications_failed_total[10m]) > 0`, but **it cannot notify through the broken path**. Add a **second receiver** (email, or a second Telegram chat) for exactly this alert.

#### E7: lose the primary (the capstone)

The full drill of Task 08, **under the stopwatch**, with the observer running. The hypothesis is your RTO: write it down (it was 15 minutes in the SLO table). Then:

1. Note the time. **Fence**: `amd1$ sudo systemctl mask --now postgresql@16-main` (amd1 is "dead").
2. `amd2$ sudo promote-notes --amd1-is-fenced`
3. Check the public URL, the worker, `SELECT pg_is_in_recovery()`; compare the last note id with the writer you left running on amd1 (Task 08, 7.1): that is your **RPO**.
4. Record: time of failure, of **detection** (the alert), of **decision** (you said "go"), of **fencing**, of **promotion**, of **public recovery**. The sum is the TTM; notice how much of it is *human* time and how much is script time.
5. **Failback** (Task 08, 7.4): unmask, `pg_rewind`, rejoin as standby. Record how long until redundancy is back (TTR). Until then you have **no spare**.

If E7 runs in your own time, add a variant: *restore from backup instead* (Task 05, section 7): build a clone from R2 on a scratch cluster on amd2, with `time`. The difference between the two numbers is the value of the replica.

### 6.6 Turn findings into fixes, and prove them

A game day ends only when each finding has an owner and a re-test. The likely findings (yours may differ: **list what you actually saw**):

| Finding | Fix | Re-test |
|---|---|---|
| No alert for a nearly full disk | A plain threshold rule: `node_filesystem_avail_bytes{mountpoint="/"} / node_filesystem_size_bytes < 0.12` for 10 minutes, severity page (keep `DiskWillFill` for slow leaks) | Repeat E4 with a ballast that leaves ~10 % free: the alert fires |
| Alertmanager delivery failures go unseen | Rule on `increase(alertmanager_notifications_failed_total[10m]) > 0`, routed to a **second receiver** | Repeat E6: you get the message through the other receiver |
| PostgreSQL stays down after `SIGKILL` (if E3 showed it) | A systemd drop-in `Restart=on-failure` **and** keep the mask-based fencing in `promote-notes` | Repeat E3: back in seconds; then repeat the fence step of E7 and confirm the unit **stays** down |
| The worker hangs on a dead link (if E5 showed it) | `connect_timeout=5` in its connection string and a log line per failure | Repeat E5: failures appear in the log within seconds |
| A runbook step took long because the command was not at hand | Put it in the repository (Ansible or `promote-notes`), with the check | Time it again |

Make each of these a ticket on your board, label it with the experiment that found it, fix it through the same pipeline you built (a pull request, CI, review, release with a rollback), and **re-run the experiment** after it ships. Write the new number next to the old one.

### 6.7 The blameless post-mortem

One page per game day (or per surprising experiment). Blameless means: you describe **what the system and the process allowed**, not who is at fault. Template:

```
# Game day <date>: summary

## Scope and plan
Experiments run, blast radius, who was involved.

## Timeline (UTC)
hh:mm:ss  action / observation  (from the observer, the log, the alerts)

## Results against targets
| Experiment | Expected TTD | Actual | Expected TTM | Actual | Hypothesis held? |

## What went well
## What surprised us   (each item: what we expected, what happened, why)
## Action items        (ticket, owner, date; re-test planned)

## Open questions
```

A short rule for the "surprises": a surprise is *not* "we made a mistake". It is a gap between your **model of the system** and the system. Fixing the model (the docs, the runbook, the alerts, the code) is the point.

### 6.8 The answer to the board

Fill the table with **your** numbers:

| Question | Target | Measured | Notes |
|---|---|---|---|
| Time to be told of an outage (TTD) | 5 min | | per experiment |
| Time to restore service after process failure | seconds | | E1, E2, E3 |
| Time to restore service after losing amd1 (RTO) | 15 min | | E7, with its human steps |
| Data lost on failover (RPO) | seconds | | E7: rows lost |
| Time to full redundancy after failover | 1 h | | E7 failback |
| Time to restore from backup alone | 1 h | | E7 variant |
| Alerts that did not fire when they should | 0 | | E4, E6 |

## 7. Prove it works

You are done when:

1. `observe.csv` covers the whole session and `outages.sh` lists every outage with a duration that matches your log.
2. Every experiment card has both the expected and the actual numbers.
3. Every revert was executed (check `ls /var/tmp/ballast` does not exist, `sudo iptables -S INPUT | grep -c 'wg0 -j DROP'` is 0, `systemctl list-timers 'chaos-*'` is empty on both machines) and the steady-state block of section 2 is green again, **including** a streaming standby and no alerts firing.
4. The post-mortem is written, and each action item is on your board.
5. At least two fixes **shipped** and the experiment that found each was **repeated** with a better result.

## 8. What is still wrong (and what to do next)

| Leftover problem | Why it hurts | Next step |
|---|---|---|
| The game day was run by one person | Real incidents have several people, a handover, and a night | Run it with a colleague, with roles (commander, operator, scribe) and a surprise (someone else chooses the failure) |
| Everything is on one cloud provider and one region | A regional outage or a billing problem takes both servers | Move the standby or the backups to a different provider; test restoring there |
| The experiments were manual | They will not be repeated unless someone remembers | Script the safe ones and run them on a schedule against a staging copy |
| The lab has no staging environment | The first place anything is tried is production | Build a scratch copy with Task 09's code and run the destructive experiments there |
| A single observer on your laptop | It dies with your laptop | Add an external uptime check (healthchecks.io or similar) that you do not run yourself |
| The error budget was never written into the process | Reliability is argued, not managed | Track the SLO monthly; when the budget is spent, stop feature releases and fix reliability |
| You only tried failures you could think of | The ones that hurt are the ones nobody imagined | Ask each new colleague "what scares you?" and turn the answer into an experiment |

Where the series ends is where real operations begin: monitoring, rehearsal and repair are never "done". Repeat the game day every quarter, and every time you change something important.

## 9. Read more

- Principles of Chaos Engineering: https://principlesofchaos.org/
- Google SRE book: service level objectives and error budgets: https://sre.google/sre-book/service-level-objectives/ and https://sre.google/workbook/error-budget-policy/
- Google SRE workbook: postmortem culture and template: https://sre.google/sre-book/postmortem-culture/ and https://sre.google/workbook/postmortem-culture/
- Game days (AWS Well-Architected, reliability pillar): https://docs.aws.amazon.com/wellarchitected/latest/reliability-pillar/rel_testing_resiliency_failure_injection_resiliency.html
- Chaos Toolkit and Litmus (tools that automate experiments): https://chaostoolkit.org/ and https://litmuschaos.io/
- `tc netem` (delay, loss, duplication): https://man7.org/linux/man-pages/man8/tc-netem.8.html
- `fallocate`: https://man7.org/linux/man-pages/man1/fallocate.1.html and ext4 reserved blocks (`tune2fs -m`): https://man7.org/linux/man-pages/man8/tune2fs.8.html
- `systemd-run` transient timers: https://www.freedesktop.org/software/systemd/man/latest/systemd-run.html
- PostgreSQL crash recovery (WAL replay) and what a full disk does: https://www.postgresql.org/docs/16/wal-intro.html and https://www.postgresql.org/docs/16/disk-full.html
- Alertmanager metrics, including notification failures: https://prometheus.io/docs/alerting/latest/alertmanager/
- Time to detect, mitigate, recover (the DORA metrics): https://dora.dev/guides/dora-metrics-four-keys/
- Oracle Cloud serial console connections: https://docs.oracle.com/iaas/Content/Compute/Tasks/serialconsole.htm

## 10. Undo (return to the end of Task 11)

Nothing from the game day should stay broken. Verify:

```bash
amd1$ ls /var/tmp/ballast 2>&1; sudo systemctl list-timers 'chaos-*' --no-pager; sudo iptables -S INPUT | grep -c 'wg0 -j DROP'
amd2$ ls /fill.img 2>&1; sudo systemctl list-timers 'chaos-*' --no-pager; sudo iptables -S INPUT | grep -c 'wg0 -j DROP'
amd1$ sudo systemctl is-enabled postgresql@16-main
```

If E7 left amd2 as the primary, either keep it that way (and update Task 05's backups, Task 06's release target and Task 07's exporters, see the leftover tables) or switch back with a planned switchover. If `postgresql@16-main` says `masked`, `sudo systemctl unmask postgresql@16-main` first. Remove the helper with `sudo rm /usr/local/sbin/chaos` if you do not want it, and the Telegram bot token you rotated stays rotated. **Keep** the post-mortem, the scoreboard and the tickets: they are the only lasting output of a game day.
