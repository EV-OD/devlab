---
id: 07
title: We found out from a user
summary: Customers noticed the stats worker had stopped before we did. Add metrics, alerts and logs to two 954 MB machines without the monitoring itself becoming the biggest thing running on them.
runs_on: amd1, amd2, cloudflare
asked_by: Dana, platform lead
minutes: 150
---

# Task 07: We found out from a user

## 1. The ticket

> A customer emailed to say the notes counters on their page had not moved for two
> days. We had no idea. The API was up, the machines were up, the database was up.
> Make sure that we hear about problems **before** customers do, and that we can
> find out what happened. We cannot afford a big monitoring stack: it must fit next
> to everything else on those two small machines.

Why this matters: "everything is running" is a statement about processes. The
customer cares about *outcomes* (new rows arrive, requests succeed). Monitoring that
only watches processes goes green while the outcome is broken.

Done means:
- Metrics from both machines and from PostgreSQL are collected, with the whole monitoring setup using under about 250 MB of RAM.
- A deliberate failure of the worker, one that leaves every process running, produces a phone message within five minutes.
- If the monitoring machine itself dies, someone still hears about it.
- You can answer "what happened at 14:07?" from logs, on either machine, with one command.
- Alerts are few and each one means *do something*.

Prerequisites: Tasks 01–05 done, with Task 06 optional. You need the Cloudflare Access service token from Task 02 (for the probe) and a Telegram account (to receive alerts). Open a console on amd1 and one on amd2.

## 2. Before you touch anything

```bash
amd2$ free -m; swapon --show
amd2$ ps -eo rss,comm --sort=-rss | head -8
amd2$ systemctl list-units --type=service --state=running --no-legend | awk '{print $1}'
amd2$ ss -tlnp | awk 'NR>1 {print $4, $6}'
amd2$ systemd-analyze cat-config systemd/journald.conf | grep -v '^#' | grep -v '^$'
amd2$ journalctl --disk-usage
```

| Command | What it tells you |
|---|---|
| `free -m`, `swapon --show` | The budget. About 950 MB of RAM, roughly 450 MB in use while idle, and **a lot of swap**: a 2 GB file, an 8 GB file and a compressed in-memory device (zram). Remember the swap: it decides how a memory shortage *feels*. |
| `ps -eo rss,comm --sort=-rss` | Resident memory per program, largest first. Nothing is big; the machine is full of small things. |
| `systemctl list-units ...` | What is running. You may notice `beszel` (a hub and agent on `127.0.0.1:8090`) from an earlier project: it shows how healthy a *machine* is. It does not know whether the notes pipeline produces rows. |
| `ss -tlnp` | What is listening, and on which address: `127.0.0.1` is private, `0.0.0.0` is every interface. |
| `systemd-analyze cat-config ...` | The effective journal settings after merging all drop-in files. You may find two files that both set `SystemMaxUse` (50 MB and 100 MB): the one that sorts last wins. Keep this in mind for the log section. |
| `journalctl --disk-usage` | How much the system log uses on disk today. |

## 3. Attempt 1: the popular stack

Every guide says the same thing: Prometheus, Grafana, Loki and cAdvisor in Docker Compose. On amd2:

```bash
amd2$ sudo mkdir -p /opt/naive-mon && cd /opt/naive-mon
amd2$ sudo tee compose.yaml >/dev/null <<'EOF'
services:
  prometheus:
    image: prom/prometheus
    ports: ["9090:9090"]
    volumes: ["./prometheus.yml:/etc/prometheus/prometheus.yml:ro"]
  grafana:
    image: grafana/grafana
    ports: ["3000:3000"]
  loki:
    image: grafana/loki
    ports: ["3100:3100"]
  cadvisor:
    image: gcr.io/cadvisor/cadvisor
    ports: ["8081:8080"]
    volumes: ["/:/rootfs:ro", "/var/run:/var/run:ro", "/sys:/sys:ro", "/var/lib/docker/:/var/lib/docker:ro"]
EOF
amd2$ sudo tee prometheus.yml >/dev/null <<'EOF'
global:
  scrape_interval: 15s
scrape_configs:
  - job_name: cadvisor
    static_configs: [{targets: ["cadvisor:8080"]}]
EOF
```

What each piece is: **Prometheus** stores numbers over time (*metrics*) by fetching them from programs every few seconds (*scraping*). **Grafana** draws graphs. **Loki** stores log text. **cAdvisor** reports per-container resource use. Before starting it, write down the lab site's response time so you can compare:

```bash
amd2$ for i in 1 2 3 4 5; do curl -s -o /dev/null -w '%{time_total}\n' http://127.0.0.1:8080/healthz; done
```

Start it, with a second console on amd2 running `vmstat 2` (leave it).

```bash
amd2$ sudo docker compose up -d
amd2$ sleep 60; sudo docker stats --no-stream
amd2$ free -m
```

## 4. What goes wrong

### Problem A: the monitoring is the biggest thing on the machine

Compare `docker stats` and `free -m` with before. Together the four containers take a large share of RAM that the machine did not have to spare (measure it: the numbers on your machine are what matter). In `vmstat`, look at the columns `si` and `so`: memory swapped in and out per second. Run the response-time loop again and compare.

The machine did **not** crash. It has 10 GB of swap, and the kernel quietly moves things there. The out-of-memory killer (earlyoom) doesn't fire because swap still has room. What you get is something worse for a monitoring system: *everything gets slower*. The lab website you are reading, the tunnel, the worker: each page-in from disk takes a thousand times longer than from RAM. A memory shortage with a big swap shows up as latency, not as a crash, and nothing alerts on it.

### Problem B: a public Grafana with a known password

```bash
amd2$ ss -tlnp | grep -E ':(3000|9090|3100|8081) '
```

All four listen on `0.0.0.0`. Remember Task 04: `ports: ["3000:3000"]` is published on **every** interface, and Docker's NAT rules skip the host firewall. Only Oracle's security list is between these and the internet. Grafana's first login is `admin` / `admin`. Prometheus has no login at all and shows every label of everything it monitors; cAdvisor too.

### Problem C: alerts nobody trusts

Add a classic rule. Write this rule in a `rules.yml` and load it (or just follow the reasoning): `100 - avg(rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100 > 80`, "high CPU". Then provoke it the way real life does, with a build or an upgrade:

```bash
amd2$ timeout 180 sh -c 'while :; do :; done'
```

On a one-vCPU machine, a three-minute `docker build`, an `apt upgrade`, or a backup compression pass keeps the CPU near 100 %. The alert fires every night and means nothing. After a week it is muted, and the day it matters nobody looks. CPU at 100 % for a few minutes is a *cause candidate*, not a *symptom*: no user is affected by it.

### Problem D: everything is green and the worker is dead

Break the worker in a way that leaves every process alive. On amd1:

```bash
amd1$ sudo -u postgres psql -c "ALTER ROLE notes_worker NOLOGIN;"
```

The worker (amd2) prints `password authentication failed` or `role is not permitted to log in`, sleeps and tries again. Check what each tool tells you:

```bash
amd2$ sudo docker compose -f /opt/notes-stack/compose.yaml ps
amd1$ curl -s localhost:8000/health
amd2$ sudo docker stats --no-stream
amd1$ sudo -u postgres psql -d notes -c "SELECT max(taken_at), now() - max(taken_at) AS silent_for FROM note_stats;"
```

The container is `running`, the API is `ok`, the machine is calm, and every dashboard stays green. Only the last query knows that no row has arrived for minutes. **This is the ticket**: no process is down, so nothing that watches processes can notice. (Leave the worker broken for now. You will use it to test the alert you build.)

### Problem E: logs are in four places

```bash
amd2$ sudo docker compose -f /opt/notes-stack/compose.yaml logs --tail 3 worker
amd2$ sudo journalctl -u devlab --since "10 min ago" | tail -3
amd2$ sudo journalctl -u cloudflared --since "10 min ago" | tail -3
```

Containers log through Docker's own files (Task 04), services through the journal, and each machine has its own. The popular answer, Loki, is one more server plus an agent on every machine and a database for log text, which is exactly the memory you just saw disappear. You need a cheaper way to get one place and one command.

Tear the stack down:

```bash
amd2$ cd /opt/naive-mon && sudo docker compose down -v && cd / && sudo rm -rf /opt/naive-mon
amd2$ sudo docker image prune -af
```

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Slow machine, no crash | Big swap converts a memory shortage into latency | Budget memory first. Alert on swap activity and *available* memory, not "used" |
| Dashboards open to the internet | `ports:` on every interface, Docker bypasses the firewall | Bind to `127.0.0.1` or a private address, then add a proxy with a login |
| Alerts nobody reads | Alerting on causes (CPU, memory) that need no action | Page on **symptoms** users feel; keep causes on dashboards, or on tickets |
| All green, worker dead | Nothing measured the *result* | Measure outcomes (rows produced, requests that succeeded), not just processes |
| Four log places | Each component logs its own way | Send everything to the system journal, and learn its query language |

Two ideas to keep in mind from here on:

- **Metrics vs logs.** A metric is a number sampled over time ("requests per second"): cheap, good for alerts and trends. A log line is an event with detail ("this request failed because..."): expensive, good for explaining.
- **The four golden signals** (from Google's SRE book): *latency*, *traffic*, *errors*, *saturation*. If you can only watch four things for a service, watch these.

## 6. Attempt 2: the better way

Design, with a memory budget as a rule of the game: native packages instead of containers (no daemon, no image, no layers in RAM), loopback or private-address listeners, a handful of alerts that map to user-visible harm.

```
amd1: node_exporter :9100(wg0)   postgres_exporter :9187(wg0)   textfile metrics (worker freshness, archiver)
amd2: node_exporter :9100(lo)    blackbox_exporter :9115(lo) -> https://notes.sevenx.com.np/health
      prometheus :9090(lo)  ── rules ──► alertmanager :9093(lo) ──► Telegram
                                           └─ Watchdog (always firing) ──► healthchecks.io: silence = monitoring is dead
Logs: journald on each machine, bounded, one command to search
```

### 6.1 node_exporter on both machines

```bash
amd1$ sudo apt install -y prometheus-node-exporter
amd2$ sudo apt install -y prometheus-node-exporter
amd1$ sudo install -d -m 750 -o postgres -g prometheus /var/lib/node-textfile
amd2$ sudo install -d -m 750 -o root -g prometheus /var/lib/node-textfile
```

`node_exporter` serves the machine's metrics (CPU, memory, disk, network, swap, and so on) as plain text on a port. The Ubuntu package starts it listening on **all** interfaces by default: configure it before anyone scrapes. Its options live in `/etc/default/prometheus-node-exporter`:

```bash
amd2$ sudo tee /etc/default/prometheus-node-exporter >/dev/null <<'EOF'
ARGS="--web.listen-address=127.0.0.1:9100 \
 --collector.textfile.directory=/var/lib/node-textfile \
 --collector.systemd --collector.systemd.unit-include=(pg-.*|notes.*|devlab|cloudflared)\.service"
EOF
amd1$ sudo tee /etc/default/prometheus-node-exporter >/dev/null <<'EOF'
ARGS="--web.listen-address=10.99.0.2:9100 \
 --collector.textfile.directory=/var/lib/node-textfile \
 --collector.systemd --collector.systemd.unit-include=(pg-.*|notes.*|postgresql@16-main)\.service"
EOF
amd1$ sudo mkdir -p /etc/systemd/system/prometheus-node-exporter.service.d
amd1$ printf '[Unit]\nAfter=wg-quick@wg0.service\nWants=wg-quick@wg0.service\n' | sudo tee /etc/systemd/system/prometheus-node-exporter.service.d/wg.conf >/dev/null
amd1$ sudo iptables -I INPUT 6 -i wg0 -s 10.99.0.1 -p tcp --dport 9100 -j ACCEPT
amd1$ sudo systemctl daemon-reload && sudo systemctl restart prometheus-node-exporter
amd2$ sudo systemctl restart prometheus-node-exporter
```

| Option | Meaning |
|---|---|
| `--web.listen-address=ADDR:PORT` | Where to listen. amd2's copy is only for itself. amd1's copy listens on the WireGuard address so amd2 can scrape it across the private link (like Task 03). |
| `--collector.textfile.directory` | Also publish any `*.prom` file in this directory. This is the way to export your own numbers from a shell script. |
| `--collector.systemd` + `unit-include` | Report the state of systemd units, but **only** the ones matching the regular expression: unlimited units cost memory and series. This is how a failed backup job becomes a metric. |
| the drop-in with `After=wg-quick@wg0` | The address `10.99.0.2` exists only after WireGuard is up; without ordering the exporter fails at boot, exactly like Postgres in Task 03. |
| `iptables -I INPUT 6 -i wg0 -s 10.99.0.1 ...` | Accept port 9100 only on the WireGuard interface and only from amd2. Check the right line number with `iptables -L INPUT -n --line-numbers`: it must sit above the final REJECT. |

Check from the right places:

```bash
amd2$ curl -s http://127.0.0.1:9100/metrics | grep -E '^node_memory_MemAvailable_bytes|^node_systemd_unit_state' | head -5
amd2$ curl -s -m 5 http://10.99.0.2:9100/metrics | head -2
amd2$ ss -tlnp | grep 9100
```

### 6.2 PostgreSQL metrics, and a number for the thing that broke

```bash
amd1$ sudo apt install -y prometheus-postgres-exporter
amd1$ sudo -u postgres psql -c "CREATE ROLE prometheus LOGIN;" -c "GRANT pg_monitor TO prometheus;"
amd1$ sudo tee /etc/default/prometheus-postgres-exporter >/dev/null <<'EOF'
DATA_SOURCE_NAME='user=prometheus host=/var/run/postgresql dbname=postgres'
ARGS="--web.listen-address=10.99.0.2:9187"
EOF
amd1$ sudo mkdir -p /etc/systemd/system/prometheus-postgres-exporter.service.d
amd1$ printf '[Unit]\nAfter=wg-quick@wg0.service postgresql@16-main.service\n' | sudo tee /etc/systemd/system/prometheus-postgres-exporter.service.d/order.conf >/dev/null
amd1$ sudo iptables -I INPUT 6 -i wg0 -s 10.99.0.1 -p tcp --dport 9187 -j ACCEPT
amd1$ sudo systemctl daemon-reload && sudo systemctl restart prometheus-postgres-exporter
amd2$ curl -s -m 5 http://10.99.0.2:9187/metrics | grep -E '^pg_up|^pg_stat_activity_count' | head
```

- `pg_monitor` is a built-in role that can read the statistics views and nothing that changes data. The exporter logs in over the Unix socket as the **OS user** `prometheus` (the package runs it as that user), which matches the new role by peer authentication from Task 01: no password anywhere.
- Look at what the exporter provides: `pg_up` (can it connect), connections per state, cache hit counters, and so on. Metric names depend on the exporter version, so check with `curl | grep` before writing rules on them.

The exporter does not know about **your** business. For that, a script that writes a `*.prom` file. On amd1:

```bash
amd1$ sudo tee /usr/local/bin/notes-metrics.sh >/dev/null <<'EOF'
#!/usr/bin/env bash
# Runs as postgres every minute. Writes metrics for node_exporter's textfile collector.
set -euo pipefail
dir=/var/lib/node-textfile
tmp=$(mktemp "$dir/.notes.XXXXXX")
trap 'rm -f "$tmp"' EXIT
age=$(psql -d notes -Atc "SELECT coalesce(extract(epoch FROM now() - max(taken_at)), 1e9)::bigint FROM note_stats")
failed=$(psql -d postgres -Atc "SELECT failed_count FROM pg_stat_archiver")
cat > "$tmp" <<M
# HELP notes_stats_last_row_age_seconds Seconds since the worker last inserted a row into note_stats.
# TYPE notes_stats_last_row_age_seconds gauge
notes_stats_last_row_age_seconds $age
# HELP pg_wal_archive_failed_total Failed WAL archive attempts since the statistics were reset.
# TYPE pg_wal_archive_failed_total counter
pg_wal_archive_failed_total $failed
M
chmod 644 "$tmp"
mv "$tmp" "$dir/notes.prom"
trap - EXIT
EOF
amd1$ sudo chmod 755 /usr/local/bin/notes-metrics.sh
amd1$ sudo tee /etc/systemd/system/notes-metrics.service >/dev/null <<'EOF'
[Unit]
Description=Business metrics for node_exporter
After=postgresql@16-main.service
[Service]
Type=oneshot
User=postgres
ExecStart=/usr/local/bin/notes-metrics.sh
EOF
amd1$ sudo tee /etc/systemd/system/notes-metrics.timer >/dev/null <<'EOF'
[Unit]
Description=Every minute
[Timer]
OnCalendar=minutely
AccuracySec=5s
[Install]
WantedBy=timers.target
EOF
amd1$ sudo systemctl daemon-reload && sudo systemctl enable --now notes-metrics.timer
amd1$ sleep 70; cat /var/lib/node-textfile/notes.prom; curl -s 10.99.0.2:9100/metrics | grep notes_stats
```

| Detail | Why |
|---|---|
| `coalesce(..., 1e9)` | An empty table has no `max()`: report a huge age instead of nothing, so the alert fires instead of the metric silently vanishing. |
| `mktemp` in the same directory, then `mv` | The exporter reads the file at any moment. Moving a finished file into place is atomic: it never reads half a file. The leading dot and `.XXXXXX` keep the temp file out of `*.prom`. |
| `trap ... EXIT`, then `trap -` | Remove the temp file if the script dies before the `mv`. |
| `# HELP` / `# TYPE` lines | The Prometheus text format: `gauge` (can go up and down), `counter` (only goes up). The type changes which functions make sense. |
| `postgres` user, `User=` in the unit | Peer auth to the superuser for these two reads. The file is in a directory the `prometheus` user can read (group `prometheus`, mode 750). |

If the worker is still broken from Problem D, `notes_stats_last_row_age_seconds` is already climbing.

### 6.3 Probe the thing users use, from outside

On amd2, the blackbox exporter makes an HTTP request and reports the result as metrics: did it answer, with which code, how long did each phase take, when does the certificate expire.

```bash
amd2$ sudo apt install -y prometheus-blackbox-exporter prometheus prometheus-alertmanager
amd2$ read -rp 'Access client id: ' CID; read -rsp 'Access client secret: ' CSEC; echo
amd2$ sudo install -m 640 -o root -g prometheus /dev/null /etc/prometheus/blackbox.yml
amd2$ sudo tee /etc/prometheus/blackbox.yml >/dev/null <<EOF
modules:
  notes_https:
    prober: http
    timeout: 10s
    http:
      method: GET
      valid_status_codes: [200]
      fail_if_body_not_matches_regexp: ['"ok": ?true']
      headers:
        CF-Access-Client-Id: $CID
        CF-Access-Client-Secret: $CSEC
EOF
amd2$ unset CID CSEC
amd2$ echo 'ARGS="--web.listen-address=127.0.0.1:9115 --config.file=/etc/prometheus/blackbox.yml"' | sudo tee /etc/default/prometheus-blackbox-exporter >/dev/null
amd2$ sudo systemctl restart prometheus-blackbox-exporter
amd2$ curl -s 'http://127.0.0.1:9115/probe?module=notes_https&target=https://notes.sevenx.com.np/health' | grep -E '^probe_(success|http_status_code|duration_seconds) '
```

Why probe the **public** URL from amd2 rather than `localhost:8000`: it exercises the DNS name, the Cloudflare edge, the tunnel, Access and the API in one request, the same path a customer's browser takes. `fail_if_body_not_matches_regexp` checks the **content**: a 200 that says `{"ok": false}` is still a failure. The credentials sit in a file readable only by root and the `prometheus` group, because the heredoc `EOF` is unquoted, so `$CID` is expanded while writing.

### 6.4 Prometheus: what to collect, and how much to keep

```bash
amd2$ sudo tee /etc/prometheus/prometheus.yml >/dev/null <<'EOF'
global:
  scrape_interval: 30s
  evaluation_interval: 30s

rule_files:
  - /etc/prometheus/rules/*.yml

alerting:
  alertmanagers:
    - static_configs:
        - targets: ['127.0.0.1:9093']

scrape_configs:
  - job_name: node
    static_configs:
      - targets: ['127.0.0.1:9100']
        labels: {host: amd2}
      - targets: ['10.99.0.2:9100']
        labels: {host: amd1}
  - job_name: postgres
    static_configs:
      - targets: ['10.99.0.2:9187']
        labels: {host: amd1}
  - job_name: self
    static_configs:
      - targets: ['127.0.0.1:9090', '127.0.0.1:9093']
  - job_name: probe_notes
    metrics_path: /probe
    params:
      module: [notes_https]
    static_configs:
      - targets: ['https://notes.sevenx.com.np/health']
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: 127.0.0.1:9115
EOF
amd2$ sudo tee /etc/default/prometheus >/dev/null <<'EOF'
ARGS="--web.listen-address=127.0.0.1:9090 --storage.tsdb.retention.time=15d --storage.tsdb.retention.size=1GB"
EOF
amd2$ sudo mkdir -p /etc/systemd/system/prometheus.service.d
amd2$ printf '[Service]\nMemoryHigh=160M\nMemoryMax=220M\n' | sudo tee /etc/systemd/system/prometheus.service.d/memory.conf >/dev/null
```

| Setting | Meaning |
|---|---|
| `scrape_interval: 30s` | Fetch every 30 seconds instead of the tutorial 15: half the samples, and nothing here changes faster. |
| `relabel_configs` in `probe_notes` | The standard blackbox recipe: the "target" becomes the URL to probe (`__param_target`), while the request is actually sent to the exporter at `127.0.0.1:9115`. Prometheus doesn't scrape the website, it scrapes the exporter and tells it what to probe. |
| `retention.time=15d` and `retention.size=1GB` | Bound the history by time and by disk, whichever is hit first. Unbounded history is a disk-filling bug waiting for a date. |
| `MemoryHigh` / `MemoryMax` | Kernel-enforced limits for this service. Above `MemoryHigh` it is throttled and reclaimed; at `MemoryMax` it is killed and restarted by systemd, and the rest of the machine stays healthy. |
| `127.0.0.1:9090` | The Ubuntu package listens on all addresses by default: this is the same mistake as Problem B. |

### 6.5 A few alerts that matter

```bash
amd2$ sudo mkdir -p /etc/prometheus/rules
amd2$ sudo tee /etc/prometheus/rules/notes.yml >/dev/null <<'EOF'
groups:
  - name: symptoms
    rules:
      - alert: NotesUnreachable
        expr: probe_success{job="probe_notes"} == 0
        for: 2m
        labels: {severity: page}
        annotations:
          summary: "The notes API is failing for users"
          detail: "The public probe has failed for 2 minutes."
      - alert: WorkerStalled
        expr: notes_stats_last_row_age_seconds > 120
        for: 2m
        labels: {severity: page}
        annotations:
          summary: "The stats worker has not written a row for {{ $value | humanizeDuration }}"
      - alert: HostDown
        expr: up{job=~"node|postgres"} == 0
        for: 2m
        labels: {severity: page}
        annotations:
          summary: "{{ $labels.job }} on {{ $labels.host }} cannot be scraped"
      - alert: PostgresDown
        expr: pg_up == 0
        for: 1m
        labels: {severity: page}
        annotations:
          summary: "PostgreSQL does not answer on amd1"
  - name: heading-for-trouble
    rules:
      - alert: DiskWillFill
        expr: predict_linear(node_filesystem_avail_bytes{mountpoint="/"}[6h], 24 * 3600) < 0
        for: 30m
        labels: {severity: page}
        annotations:
          summary: "{{ $labels.host }}: / will be full within 24 hours at the current rate"
      - alert: WalArchiveFailing
        expr: increase(pg_wal_archive_failed_total[15m]) > 0
        labels: {severity: page}
        annotations:
          summary: "WAL archiving is failing: pg_wal on amd1 is growing"
      - alert: BackupJobFailed
        expr: node_systemd_unit_state{name=~"pg-(logical|base)-backup.service", state="failed"} == 1
        labels: {severity: page}
        annotations:
          summary: "{{ $labels.name }} failed on {{ $labels.host }}"
      - alert: MemoryPressure
        expr: node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes < 0.10 and rate(node_vmstat_pswpin[5m]) > 50
        for: 10m
        labels: {severity: ticket}
        annotations:
          summary: "{{ $labels.host }} is short of memory and swapping in"
      - alert: CertificateExpiresSoon
        expr: probe_ssl_earliest_cert_expiry{job="probe_notes"} - time() < 14 * 24 * 3600
        for: 1h
        labels: {severity: ticket}
        annotations:
          summary: "The TLS certificate for the notes URL expires in under 14 days"
  - name: meta
    rules:
      - alert: Watchdog
        expr: vector(1)
        labels: {severity: none}
        annotations:
          summary: "Always firing: proves Prometheus and Alertmanager are alive"
EOF
amd2$ sudo promtool check config /etc/prometheus/prometheus.yml
amd2$ sudo promtool check rules /etc/prometheus/rules/notes.yml
```

How to read these:

| Piece | Why |
|---|---|
| `expr` | A PromQL expression. The alert is *active* for every time series for which the expression returns a result. |
| `for: 2m` | The condition must hold continuously for two minutes before the alert fires. This rejects blips (a restart, one failed scrape). Longer `for` means fewer false alarms and slower detection: the knob you tune. |
| Symptoms vs causes | The first group (`NotesUnreachable`, `WorkerStalled`) page you because users are hurt **now**. The second group warns about a path that ends in harm: a disk that *will* fill, archiving that *is* failing (the disk fill of Task 05, found in time). No alert on CPU. |
| `predict_linear(x[6h], 86400) < 0` | Fit a straight line to the last 6 hours and project 24 hours ahead: "full tomorrow" is a different message from "full now". |
| `increase(counter[15m]) > 0` | A counter alone is meaningless; how fast it moved is what counts. There's no `for` because one failed archive is already a warning. |
| `severity` | A label that decides routing in Alertmanager below. |
| `Watchdog` | An alert that is **always** firing. If it ever stops arriving somewhere, the monitoring itself is broken (6.7). |
| `promtool check` | Validate configs and rules before reloading. A typo in a rule file otherwise stops Prometheus from loading *any* of them. |

### 6.6 Alertmanager and a message on your phone

**Prometheus decides that something is wrong. Alertmanager decides who is told, and how often.** It groups similar alerts into one message, waits a few seconds for related ones, repeats until resolved, and silences on request.

Create the Telegram bot (this part you do in your own Telegram app): open a chat with `@BotFather`, send `/newbot`, follow the prompts, and keep the **token**. Then send any message to your new bot, and on amd2 find the chat id:

```bash
amd2$ read -rsp 'Bot token: ' T; echo
amd2$ curl -s "https://api.telegram.org/bot$T/getUpdates" | grep -o '"chat":{"id":[-0-9]*'
amd2$ sudo install -m 640 -o root -g prometheus /dev/null /etc/alertmanager/telegram_token
amd2$ printf '%s' "$T" | sudo tee /etc/alertmanager/telegram_token >/dev/null; unset T
```

`getUpdates` shows what the bot received: take the number after `"id":`. (The token is a credential: the URL appears in `curl` arguments only for a moment, and it never goes in a file in git.) Configure Alertmanager, replacing `123456789` with your chat id:

```bash
amd2$ sudo tee /etc/alertmanager/alertmanager.yml >/dev/null <<'EOF'
route:
  receiver: phone
  group_by: [alertname, host]
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
  routes:
    - matchers: [alertname="Watchdog"]
      receiver: deadman
      group_wait: 0s
      group_interval: 1m
      repeat_interval: 1m
    - matchers: [severity="ticket"]
      receiver: phone
      repeat_interval: 24h

receivers:
  - name: phone
    telegram_configs:
      - bot_token_file: /etc/alertmanager/telegram_token
        chat_id: 123456789
        send_resolved: true
        message: |-
          {{ range .Alerts }}{{ if eq .Status "firing" }}FIRING{{ else }}RESOLVED{{ end }}: {{ .Annotations.summary }}
          {{ end }}
  - name: deadman
    webhook_configs:
      - url_file: /etc/alertmanager/deadman_url
        send_resolved: false

inhibit_rules:
  - source_matchers: [alertname="HostDown"]
    target_matchers: [severity=~"page|ticket"]
    equal: [host]
EOF
amd2$ sudo amtool check-config /etc/alertmanager/alertmanager.yml
```

| Setting | Meaning |
|---|---|
| `group_by`, `group_wait: 30s` | If ten alerts for one host start together, wait 30 s and send **one** message. Without this a single crash makes your phone buzz ten times. |
| `group_interval`, `repeat_interval: 4h` | New alerts in an existing group go out after at most 5 minutes; an unresolved alert is repeated every 4 hours (every 24 for tickets). |
| `send_resolved: true` | You are told when it is over, so you don't have to guess. |
| `inhibit_rules` | If a host is down, suppress every other alert for that host: the disk and the probe will naturally fail too. The root cause pages once. |
| `route` with `matchers` | `Watchdog` takes its own path; low-priority alerts go to the same phone but are repeated daily. |

Two files remain. The dead man's switch (6.7) will fill `deadman_url`, so for now put in a harmless placeholder so that the configuration is valid:

```bash
amd2$ echo 'http://127.0.0.1:9/' | sudo tee /etc/alertmanager/deadman_url >/dev/null
amd2$ sudo chown root:prometheus /etc/alertmanager/deadman_url && sudo chmod 640 /etc/alertmanager/deadman_url
amd2$ echo 'ARGS="--web.listen-address=127.0.0.1:9093"' | sudo tee /etc/default/prometheus-alertmanager >/dev/null
amd2$ sudo systemctl daemon-reload && sudo systemctl enable --now prometheus-alertmanager && sudo systemctl restart prometheus prometheus-alertmanager
amd2$ systemctl status prometheus prometheus-alertmanager --no-pager | grep -E 'Active|Memory'
```

Test the route to your phone without waiting for a failure:

```bash
amd2$ curl -s -XPOST http://127.0.0.1:9093/api/v2/alerts -H 'Content-Type: application/json' \
  -d '[{"labels":{"alertname":"TestAlert","severity":"page","host":"amd2"},"annotations":{"summary":"This is a test from the lab"}}]'
```

After about 30 seconds (`group_wait`) the message arrives. If it doesn't: `journalctl -u prometheus-alertmanager -n 20 --no-pager`. A common cause is a wrong chat id (Telegram answers `chat not found`).

### 6.7 Who watches the watcher?

Everything above lives on amd2. If amd2 dies, Prometheus, Alertmanager and the phone messages die with it, and the silence feels exactly like "all is well". The answer is the **dead man's switch**: the `Watchdog` alert fires constantly, Alertmanager posts it to an *outside* service every minute, and the outside service alerts you when the pings *stop*.

1. Create a free account at [healthchecks.io](https://healthchecks.io), add a check named `lab-alertmanager`, with period **2 minutes** and grace **3 minutes**, and add your email or Telegram as the notification channel.
2. Copy the check's ping URL (`https://hc-ping.com/<uuid>`). The UUID is the secret: anyone with it can fake "all well".
3. Put it in the file:

```bash
amd2$ read -rsp 'Ping URL: ' U; echo
amd2$ printf '%s' "$U" | sudo tee /etc/alertmanager/deadman_url >/dev/null; unset U
amd2$ sudo systemctl restart prometheus-alertmanager
```

Within a few minutes the check turns green on the website. (Alertmanager sends a JSON body; the service accepts any POST to the URL as a ping.) The service sits outside both machines, both Oracle and Cloudflare, so when it stops hearing from you, it is not subject to any failure you can have. Its own hole is that it needs an internet path to see you from outside the server.

### 6.8 Look at the data (optional, 15 minutes)

Without Grafana you still have the Prometheus UI. Publish it through the tunnel with Access in front, as you did in Task 02: a published route `prom.sevenx.com.np` → `http://127.0.0.1:9090`, an Access application for that hostname with the same "owner only" policy. Then in the UI, **Status → Targets** shows all scrape targets, and the graph tab takes PromQL:

```
notes_stats_last_row_age_seconds
probe_duration_seconds
1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes
rate(node_vmstat_pswpin[5m])
count({__name__=~".+"})
```

The last one is the number of series: the memory cost of Prometheus is roughly proportional to it. It should be a few thousand, not tens of thousands.

### 6.9 Logs without a logging stack

The journal already collects logs of services on each machine, with timestamps, units and priorities, and it is already bounded. Make it the one place by sending container logs there too. In `/opt/notes-stack/compose.yaml` on both machines replace the `logging:` block of the service with:

```yaml
    logging:
      driver: journald
      options:
        tag: notes-api      # notes-worker on amd2
```

and re-create it (`sudo docker compose up -d`). Then check the journal limits you saw in section 2. Pick one effective value and delete the conflicting file so nobody has to guess:

```bash
amd2$ sudo rm /etc/systemd/journald.conf.d/arena.conf
amd2$ printf '[Journal]\nSystemMaxUse=200M\nMaxRetentionSec=30day\nRateLimitBurst=2000\n' | sudo tee /etc/systemd/journald.conf.d/size.conf >/dev/null
amd2$ sudo systemctl restart systemd-journald && journalctl --disk-usage
```

(`SystemMaxUse` caps disk use; `MaxRetentionSec` caps age; `RateLimitBurst` allows more messages per interval before the journal starts dropping them. Dropped messages are a nasty surprise during an incident: it logs `Suppressed N messages`.) Do the same check on amd1 with `systemd-analyze cat-config systemd/journald.conf` first: it may have different files.

Questions you can now answer with one command each:

```bash
amd2$ sudo journalctl -t notes-worker --since "20 min ago" | tail
amd2$ sudo journalctl -u devlab -p warning --since today
amd1$ sudo journalctl -u postgresql@16-main --since "14:00" --until "14:15"
amd1$ sudo journalctl -t notes-api -o json --since "10 min ago" | python3 -c 'import sys,json;[print(json.loads(l)["__REALTIME_TIMESTAMP"], json.loads(l)["MESSAGE"]) for l in sys.stdin]'
amd1$ sudo journalctl -g 'ERROR|FATAL' --since yesterday -u postgresql@16-main
```

`-u` unit, `-t` the syslog tag (our `tag:` option), `-p warning` priority and worse, `--since`/`--until` times, `-o json` machine-readable fields, `-g` regular expression filter. That is Loki's job for two machines, with no extra daemon.

## 7. Prove it works

### 7.1 The ticket: the silent worker

The worker is still broken from Problem D (otherwise run `ALTER ROLE notes_worker NOLOGIN;` again). Check:

```bash
amd1$ cat /var/lib/node-textfile/notes.prom | grep stats_last
amd2$ curl -s 'http://127.0.0.1:9090/api/v1/alerts' | python3 -m json.tool | grep -E '"alertname"|"state"'
```

`WorkerStalled` becomes *pending* once the age is above 120 s, and *firing* after another two minutes. About 5 minutes after the first missed row, your phone shows `FIRING: The stats worker has not written a row for ...`. Fix it and watch the all-clear:

```bash
amd1$ sudo -u postgres psql -c "ALTER ROLE notes_worker LOGIN;"
```

The worker's next tick inserts a row; one minute later the metric file shows a small age and, within a minute or two, `RESOLVED` arrives.

### 7.2 The public URL fails

```bash
amd1$ cd /opt/notes-stack && sudo docker compose stop api
```

After two minutes of failed probes: `NotesUnreachable`. Bring it back with `docker compose start api`. Compare with the first minute: while the container is stopped Cloudflare returns 502, the probe fails, and **nothing** you ran in Task 04 would have told you.

### 7.3 The monitoring machine dies

Simulate it by stopping the thing that sends the heartbeat:

```bash
amd2$ sudo systemctl stop prometheus-alertmanager
```

The Watchdog pings stop. After the grace period (about 5 minutes) healthchecks.io messages you that `lab-alertmanager` is down. Start Alertmanager again; the check recovers. (This is also why monitoring a cluster *from inside the cluster* is never enough.)

### 7.4 A failed backup job and a failing archive

If you finished Task 05: `sudo systemctl start pg-logical-backup.service` with the bucket name deliberately wrong gives `BackupJobFailed` after the next scrape. Setting the same wrong name for the WAL archive and calling `pg_switch_wal()` a few times gives `WalArchiveFailing` within 15 minutes, **before** `pg_wal` has grown large, which is what you lacked in Task 05.

### 7.5 What does it cost?

```bash
amd2$ systemctl status prometheus prometheus-alertmanager prometheus-blackbox-exporter prometheus-node-exporter --no-pager | grep -E '^●|Memory'
amd1$ systemctl status prometheus-node-exporter prometheus-postgres-exporter --no-pager | grep -E '^●|Memory'
amd2$ free -m
amd2$ for i in 1 2 3 4 5; do curl -s -o /dev/null -w '%{time_total}\n' http://127.0.0.1:8080/healthz; done
```

Add the `Memory:` lines on amd2 and compare with the ticket's 250 MB budget, and with what Grafana+Loki+cAdvisor cost in Problem A. The response time of the lab website should be as it was in section 3. Record the numbers you measured.

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| Prometheus and Alertmanager run on one machine, one copy | The dead man's switch tells you it died, but you are blind until it is back | 12 |
| History is 15 days on one disk, not backed up | A reinstall loses the record of how normal looked | 09 |
| Everything was installed by hand, including firewall lines | amd1 rebuilt means redoing 6.1 and 6.2 | 09 |
| No dashboards | You can ask questions, but nobody sees trends day to day | later |
| Logs are per machine and unstructured | Following one request across API, database and worker needs a request id in every line | later |
| The notes app has no `/metrics` of its own | Latency and error rates per endpoint come only from the outside probe | later |
| There is only one person who receives alerts | The phone of one person is a single point of failure, as is the bot token file | 12 |
| Thresholds were chosen by reasoning, not by observation | After a few weeks, look at real values and tune `for:` and the limits | 12 |
| PostgreSQL is a single copy | `PostgresDown` tells you; it cannot keep the service up | 08 |

## 9. Read more

- Prometheus overview and data model: https://prometheus.io/docs/introduction/overview/ and https://prometheus.io/docs/concepts/data_model/
- Configuration (`scrape_configs`, `relabel_configs`): https://prometheus.io/docs/prometheus/latest/configuration/configuration/
- Storage and retention flags, and sizing memory: https://prometheus.io/docs/prometheus/latest/storage/
- Alerting rules and `for`: https://prometheus.io/docs/prometheus/latest/configuration/alerting_rules/
- PromQL basics, `rate`, `increase`, `predict_linear`: https://prometheus.io/docs/prometheus/latest/querying/basics/ and https://prometheus.io/docs/prometheus/latest/querying/functions/
- Alertmanager (routing, grouping, inhibition) and the Telegram receiver: https://prometheus.io/docs/alerting/latest/configuration/
- Practical alerting philosophy ("My Philosophy on Alerting"): https://docs.google.com/document/d/199PqyG3UsyXlwieHaqbGiWVa8eMWi8zzAn0YfcApr8Q
- The four golden signals: https://sre.google/sre-book/monitoring-distributed-systems/
- node_exporter, textfile collector, systemd collector: https://github.com/prometheus/node_exporter
- blackbox_exporter: https://github.com/prometheus/blackbox_exporter
- postgres_exporter and `pg_monitor`: https://github.com/prometheus-community/postgres_exporter and https://www.postgresql.org/docs/16/predefined-roles.html
- Dead man's switch pattern and healthchecks.io: https://healthchecks.io/docs/
- `systemd.resource-control` (`MemoryHigh`, `MemoryMax`): https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html
- `journald.conf` and `journalctl`: https://www.freedesktop.org/software/systemd/man/latest/journald.conf.html and https://www.freedesktop.org/software/systemd/man/latest/journalctl.html
- Docker `journald` logging driver: https://docs.docker.com/engine/logging/drivers/journald/
- Telegram Bot API (`getUpdates`): https://core.telegram.org/bots/api#getupdates

## 10. Undo (return to the end of Task 06)

```bash
amd1$ sudo systemctl disable --now notes-metrics.timer prometheus-postgres-exporter prometheus-node-exporter
amd1$ sudo rm -rf /etc/systemd/system/notes-metrics.* /etc/systemd/system/prometheus-*.service.d /usr/local/bin/notes-metrics.sh /var/lib/node-textfile
amd1$ sudo apt purge -y prometheus-postgres-exporter prometheus-node-exporter
amd1$ sudo iptables -D INPUT -i wg0 -s 10.99.0.1 -p tcp --dport 9100 -j ACCEPT; sudo iptables -D INPUT -i wg0 -s 10.99.0.1 -p tcp --dport 9187 -j ACCEPT
amd1$ sudo -u postgres psql -c "DROP ROLE prometheus;"
amd2$ sudo systemctl disable --now prometheus prometheus-alertmanager prometheus-blackbox-exporter prometheus-node-exporter
amd2$ sudo apt purge -y prometheus prometheus-alertmanager prometheus-blackbox-exporter prometheus-node-exporter
amd2$ sudo rm -rf /etc/systemd/system/prometheus.service.d /var/lib/node-textfile /etc/prometheus /etc/alertmanager
```

Delete the bot in `@BotFather` (`/deletebot`), the healthchecks.io check, and the Cloudflare `prom` route and Access app if you made them. Switching the container logging back to `driver: local` is optional. `iptables` rules were never saved, so a reboot also removes them; `systemctl daemon-reload` after deleting the drop-in files.
