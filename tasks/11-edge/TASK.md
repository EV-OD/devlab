---
id: 11
title: Let the world read it without letting the world take it down
summary: A public, read-only notes feed is wanted. A single scraper can already exhaust the API on amd1. Use Cloudflare's free tools (cache, WAF, rate limiting, one tiny Worker) so abuse never reaches the 954 MB origin.
runs_on: cloudflare, amd1, github
asked_by: Dana, platform lead
minutes: 150
---

# Task 11: Let the world read it without letting the world take it down

## 1. The ticket

> Marketing wants a public page that shows the latest notes, and a public status
> check. No login. We tried a test hostname last week and a scraper hit it with
> dozens of requests per second; the API on amd1 fell over and so did everything
> behind it. We cannot buy more servers or a bigger plan. Make it safe to publish.

Why this matters: everything so far was private, behind a login. The moment a URL is
public, **you no longer control how often it is called or by whom**. Your server's
capacity is then decided by strangers. The cheapest capacity is the one you never use:
a cache that answers from a Cloudflare data centre near the visitor costs your 954 MB
machine nothing.

Done means:
- `https://public.sevenx.com.np/notes` and `/health` answer without a login, for **GET only**; every other method and path is refused **before** it reaches amd1.
- A flood of requests (including ones with random query strings) causes **a handful** of requests at the origin, not thousands, and you can show the numbers.
- One client hammering the endpoint gets blocked while a normal visitor is not.
- If the origin is down, the page still shows the most recent notes, clearly marked as stale.
- You know the free-plan limits that apply to each tool, **from your own dashboard**, and what happens when one is used up.

Prerequisites: Tasks 02, 04 and 06 done (the tunnel to the API, the container, the release pipeline); Task 07 helps for measuring. On **your computer** (`local$`): `curl`, `hey` (`brew install hey`, a load generator) and Node.js 20+ for the Worker. You will generate load **only against your own hostname**, which is yours to test.

## 2. Before you touch anything

Look at what the API gives away and how it behaves under load, *before* it is public.

```bash
amd1$ curl -s localhost:8000/notes | head -c 300; echo
amd1$ curl -si localhost:8000/notes | sed -n '1,8p'
amd1$ sudo -u postgres psql -Atc "SHOW max_connections;" -c "SELECT count(*) FROM pg_stat_activity;"
amd1$ sudo docker inspect -f 'mem_limit={{.HostConfig.Memory}} restarts={{.RestartCount}}' "$(sudo docker compose -f /opt/notes-stack/compose.yaml ps -q api)"
amd1$ sudo journalctl -t notes-api --since "1 min ago" --no-pager | wc -l
local$ curl -si https://notes.sevenx.com.np/health | sed -n '1,6p'
```

| Command | What it tells you |
|---|---|
| `curl localhost:8000/notes` | What a public visitor would see: the **latest 50 notes**, in full, as JSON. Decide that you are happy with that being public. |
| `curl -si ... \| head` | The response **headers**. Look for `Cache-Control`: if the app sends none, nobody (browser, CDN) is allowed to assume the answer can be reused. |
| `SHOW max_connections`, `pg_stat_activity` | The database accepts 100 connections. The API opens **one connection per request** (the comment in `app.py` says so): 100 simultaneous requests is every connection the database has, shared with the worker, backups and monitoring. |
| `docker inspect` | The 96 MB memory limit from Task 04, and the restart counter to watch during the load test. |
| `journalctl -t notes-api ... \| wc -l` | **How many requests reached the origin** in the last minute. The app logs one line per request. This is your measuring stick for the whole task. |
| `curl https://notes...` | Today the notes host answers a stranger with a **redirect to a login** (Access): the origin is invisible. Publishing changes that, on purpose and for one hostname only. |

## 3. Attempt 1: publish it

Create a second public hostname for the same service. In the Cloudflare dashboard: Zero Trust → Networks → Tunnels → `notes-amd1` → *Public hostname* → *Add*: subdomain `public`, domain `sevenx.com.np`, service `HTTP`, URL `localhost:8000`. **Do not** add an Access application. Then:

```bash
local$ curl -s https://public.sevenx.com.np/health
local$ curl -s https://public.sevenx.com.np/notes | head -c 200; echo
```

It works. Now behave like the users you are afraid of. First, **write** to it:

```bash
local$ curl -s -X POST https://public.sevenx.com.np/notes -H 'Content-Type: application/json' -d '{"body":"hello from a stranger"}'
```

Then flood it, from your own computer, for fifteen seconds with 40 requests in flight at once, while watching amd1 in two consoles (`watch -n1 'sudo -u postgres psql -Atc "SELECT count(*) FROM pg_stat_activity"'` and `sudo docker stats`):

```bash
local$ hey -z 15s -c 40 https://public.sevenx.com.np/notes
```

(`hey -z 15s` runs for 15 seconds, `-c 40` uses 40 concurrent workers; it prints a latency histogram and a status-code distribution.)

## 4. What goes wrong

### Problem A: you published the whole API, including writing

The `POST` worked. The tunnel forwards **every path and every method** to the application, and the application has no idea who is calling: all it knows is how to insert a note. Anyone can fill the table with anything, forever. The same is true of any endpoint you add later: they become public the day they exist.

### Problem B: the origin took all of it

Compare the `hey` output with what you saw on amd1: the count of connections in `pg_stat_activity`, the memory of the API container, `RestartCount`, and the number of log lines:

```bash
amd1$ sudo journalctl -t notes-api --since "1 min ago" --no-pager | wc -l
```

Every one of those thousands of requests reached amd1, ran a database query and held a connection. Depending on how fast the machine is you will see slow responses, `503` answers from the database being out of connections, or a container restart because the 96 MB limit was exceeded. Whatever you saw, the shape is the lesson: **the origin's capacity is the attacker's capacity**. A bigger machine only moves the number.

### Problem C: the error messages leak

```bash
local$ grep -n 'detail' app/app.py
```

Read the code in your repository (`app/app.py`). When the database is unavailable the API returns `{"error": "database unavailable", "detail": "<the driver's message>"}`. That message can contain the socket path, the user name, the database name and the server's address. On a private service this is a convenience. On a public one it is **free reconnaissance** for whoever provoked the error, and a flood is a very good way to provoke it.

### Problem D: "just turn on caching"

The popular fix: Cloudflare → Caching → Cache Rules → "Cache everything" for the hostname. Do it (create the rule with *Eligible for cache*, edge TTL 30 seconds) and look at what happens:

```bash
local$ for i in 1 2 3; do curl -s -D - -o /dev/null https://public.sevenx.com.np/health | grep -iE '^(cf-cache-status|age|http)'; done
local$ for i in 1 2 3; do curl -s -D - -o /dev/null "https://public.sevenx.com.np/notes?cb=$RANDOM" | grep -iE '^(cf-cache-status|age|http)'; done
```

| Header | Meaning |
|---|---|
| `cf-cache-status: MISS` | Not in the cache: Cloudflare asked the origin. |
| `cf-cache-status: HIT`, `age: N` | Answered from the cache, N seconds old. The origin saw nothing. |
| `DYNAMIC` | Cloudflare decided the response is not cacheable at all (for example **JSON without a cache rule**: by default only static file types are cached). |
| `EXPIRED`, `BYPASS` | Was cached but is stale / deliberately skipped. |

Two new problems appear:

1. **`/health` is cached too.** A health check that returns the answer of 30 seconds ago is a liar: the database can be down for half a minute and the status page still says "ok". Caching must not be applied to everything on a hostname.
2. **A different query string is a different cache entry** (the cache key includes the query by default). `?cb=1`, `?cb=2`... each one is a **MISS** that goes to the origin. An attacker who appends a random number defeats your cache completely, and `hey` can do exactly that in one line (`-m GET` with a changing URL). A cache that is only effective against polite clients is not protection.

### Problem E: a rate limit that blocks the wrong people

Add a rate limit (Security → WAF → Rate limiting rules): if the URI path contains `/notes`, **more than 5 requests in 10 seconds** from one IP address, block for 10 seconds. Now check what your own browser does when it opens a page that loads `/notes`, `/health` and a few assets: it can exceed 5 requests in ten seconds just by loading. Also, an office or a mobile carrier puts **hundreds of people behind one IP address**; they share your limit and the first heavy user blocks the rest. And an attacker with a thousand addresses stays under the limit per address. A rate limit is a **blunt tool for one loud client**; it is not what protects you from a crowd. The cache is. Keep the limit, but set it from observation of real traffic and not from fear.

Remove both rules and the hostname so you start clean (keep the Cloudflare tunnel; delete the `public` hostname route for now).

## 5. Why these happened (the model to keep)

| Symptom | Root cause | Principle |
|---|---|---|
| Strangers can write | The tunnel forwards everything | **Allow-list** what is public: methods and paths, by default **deny** |
| Origin exhausted | One expensive operation per request, reachable by anyone | Put a cache (cheap, near the user) **in front** of the expensive thing |
| Error text leaks internals | Errors were written for developers | Public errors are generic; details go to the log |
| Health check lies | A cache applied to the wrong path | Cache **by rule, by path**, never "everything" |
| Cache bypassed | The cache key includes things the attacker controls | **Normalise the cache key** (ignore or reject query strings you do not use) |
| Rate limit hurts real users | The only attribute available was the IP address | A limit is for **one loud client**; size it from real traffic |
| Everything is a layer | Each tool covers one gap | **Defence in depth**: several cheap layers, each with a clear job |

The layers, in the order a request meets them:

```
visitor ─► Cloudflare edge:  (1) WAF custom rule: allow-list of methods/paths
                             (2) rate limit per IP
                             (3) cache: answers repeats, ignores random queries
                             (4) [Worker: stale copy if the origin fails]
        ─► tunnel route: only paths /notes and /health forwarded  (5)
        ─► amd1: API (6) generic errors, Cache-Control header
```

Each layer assumes the one before it **might be misconfigured** (Task 10's lesson). The **free plan** has hard limits for each tool: that is part of the design, not a footnote, and you will measure them in 6.6.

## 6. Attempt 2: the better way

### 6.1 Change the origin first: say what may be cached, and stop leaking

The origin should tell caches what they may do. In `app/app.py` (your release pipeline from Task 06 ships it):

1. In `_send`, add a `cache` argument, default `None`; when it is set, send `Cache-Control: public, max-age=<n>`; otherwise send `Cache-Control: no-store`.
2. For `GET /notes` call `_send(200, rows, cache=30)`; for `/health` and every error use `no-store`.
3. In the two `except psycopg2.Error` branches, **log** the error (`print(..., file=sys.stderr, flush=True)`) and return only `{"error": "database unavailable"}`.

```python
    def _send(self, code, payload, cache=None):
        data = json.dumps(payload, default=str).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", f"public, max-age={cache}" if cache else "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.end_headers()
        self.wfile.write(data)
```

Push it. Task 06's pipeline builds, releases, health-checks and (if needed) rolls back: this is the first release where the **response contract** changes. Confirm on amd1: `curl -si localhost:8000/notes | grep -i cache-control`.

| Header | Meaning |
|---|---|
| `Cache-Control: public, max-age=30` | Any cache, including a CDN, may keep this response for 30 seconds. |
| `Cache-Control: no-store` | Nobody may keep it. Correct for health and errors. |
| `X-Content-Type-Options: nosniff` | A browser must not guess a different content type. Cheap hardening for anything public. |

### 6.2 The tunnel route: only two paths are forwarded

Add the public hostname again, now with a **path**. In the tunnel's *Public hostname* form: subdomain `public`, service `HTTP`, URL `localhost:8000`, and under *Additional application settings* the **Path**: `^/(notes|health)$`. (Cloudflare stores this as the `path` field of an ingress rule; it is a **regular expression** matched against the URL path, without the query string. A request for any other path falls through to the tunnel's catch-all, which answers **404** without touching amd1.) If you manage the tunnel with Terraform (Task 09), put it in the config resource instead.

```bash
local$ curl -s -o /dev/null -w '%{http_code}\n' https://public.sevenx.com.np/notes https://public.sevenx.com.np/health https://public.sevenx.com.np/admin
```

Expect `200 200 404`. The route still forwards **any method** on those two paths (a `POST /notes` still arrives), which is what the next layer closes.

### 6.3 WAF custom rules: an allow-list at the edge

Security → WAF → **Custom rules** → *Create rule*. Write the rule as an **expression** (use the *Edit expression* link):

```
(http.host eq "public.sevenx.com.np" and not (http.request.method eq "GET" and http.request.uri.path in {"/notes" "/health"}))
```

Action: **Block**. Name it `public-allowlist`.

| Part | Meaning |
|---|---|
| `http.host eq "..."` | Only for this hostname, so the rule never affects your other sites. |
| `http.request.method eq "GET"` | Only GET is public. `POST`, `PUT`, `DELETE`, `OPTIONS` are refused (add `HEAD` if you want it). |
| `http.request.uri.path in {...}` | The exact path set, **not** a prefix. `/notes/../x`, `/notes.php` and `/NOTES` are not in the set. |
| `not (...)` | The rule describes what is **bad** as "everything except the allowed": a default-deny. |
| action `Block` | A `403` generated at the edge. The origin and the tunnel never see the request. |

A second rule to deal with Problem D(2) at its source: your service has **no query parameters at all**, so any query string is abnormal:

```
(http.host eq "public.sevenx.com.np" and http.request.uri.query ne "")
```

Action **Block**, name `public-no-query`. (If you later add a parameter such as `?limit=`, change the expression to allow exactly those.) Together with the cache rule below, this makes cache-busting by query string impossible rather than merely discouraged. The free plan allows only a **small number** of custom rules (about five at the time of writing): two used here. Check how many you have in the dashboard.

Test that each rule blocks what it should and **nothing else**; Cloudflare's free plan cannot "log only", so test deliberately (the table is your test plan):

```bash
local$ B=https://public.sevenx.com.np
local$ curl -s -o /dev/null -w 'GET /notes        %{http_code}\n' $B/notes
local$ curl -s -o /dev/null -w 'GET /health       %{http_code}\n' $B/health
local$ curl -s -o /dev/null -w 'POST /notes       %{http_code}\n' -X POST $B/notes -d '{"body":"x"}' -H 'Content-Type: application/json'
local$ curl -s -o /dev/null -w 'GET /notes?cb=1   %{http_code}\n' "$B/notes?cb=1"
local$ curl -s -o /dev/null -w 'GET /admin        %{http_code}\n' $B/admin
local$ curl -s -o /dev/null -w 'DELETE /notes     %{http_code}\n' -X DELETE $B/notes
```

Expected: 200, 200, 403, 403, 404 (from the tunnel; or 403 if your first rule catches it first: either is a refusal), 403. Then look at **Security → Events**: each blocked request is listed with the rule that stopped it.

### 6.4 Cache rule: cache one path, by rule, with a clean key

Caching → **Cache Rules** → *Create rule*:

- **If**: Hostname equals `public.sevenx.com.np` **and** URI Path equals `/notes`
- **Then**: *Eligible for cache*; **Edge TTL**: *Use cache-control header if present, otherwise cache for 30 seconds* (so the `max-age=30` the origin sends is honoured); **Cache key**: *Ignore query string* (defence in depth if the block rule is ever removed); and **Serve stale content while revalidating**: on, if offered.
- **Do not** create a rule for `/health`: no rule means `DYNAMIC`, never cached. Health must reach the origin every time.

```bash
local$ for i in 1 2 3; do curl -s -D - -o /dev/null https://public.sevenx.com.np/notes | grep -iE '^(cf-cache-status|age)'; done
amd1$ sudo journalctl -t notes-api --since "2 min ago" --no-pager | wc -l
```

First `MISS`, then `HIT` with a rising `age`. The origin's log shows the one miss. Three more things to know:

- **Per data centre.** Cloudflare caches **separately in each of its data centres**: visitors in Singapore and Frankfurt each cause one miss per 30 seconds. Under *Caching → Tiered Cache* turn on **Smart Tiered Cache** (free) so that the regional data centres ask one upper tier before asking your origin: it cuts origin traffic further.
- **TTL is a trade.** 30 seconds means a note shows up on the public page up to 30 seconds late. That is the price of a ~99 % smaller origin load. Choose a number the product can live with.
- **Hits still count for rate limiting.** Rate limiting and WAF run **before** the cache: a cached answer is still a request you can limit, so a flood of cache hits can be throttled too.

### 6.5 Rate limiting, sized from a measurement

Measure first: what does one real visitor do? Open the page, then check the *Analytics → Traffic* view or your own browser's network tab: say it makes 3 to 4 requests to `/notes` and `/health` at load, and one refresh every 30 seconds. A limit of **60 requests per 10 seconds per IP** is far above that, and far below a scraper's hundreds.

Security → WAF → **Rate limiting rules** → *Create*:

- If: Hostname equals `public.sevenx.com.np`
- Characteristics: **IP** (on the free plan this is the only one offered)
- Requests: **60**, period: **10 seconds**
- Action: **Block**, duration: as short as the plan allows (it is **10 seconds on the free plan**; check the dropdown)

The free plan has **one** such rule and a limited choice of period; your page shows what you may use. If it offers only a short period, that is fine: a 10-second block is enough to slow a single scraper to a trickle, because it blocks again as soon as the block ends.

Test with `hey` (this is your own hostname):

```bash
local$ hey -z 10s -c 20 https://public.sevenx.com.np/notes | sed -n '/Status code distribution/,$p'
amd1$ sudo journalctl -t notes-api --since "1 min ago" --no-pager | wc -l
```

Expect a mix of `200` (served from the cache) and `429` (the rate-limit response), and an origin log with **a handful of lines**, not thousands. Compare it with Problem B: the same flood, the same server, and now the numbers are two orders of magnitude lower. Open the page in a browser while `hey` is running **from another network** (your phone's hotspot): the normal visitor still gets the page, because the limit is per IP.

### 6.6 What the free plan is, in numbers: measure your own

Make a table and fill it from **your dashboard**, not from this page: plans change.

| Tool | Where to look | The number on your account | What happens at the limit |
|---|---|---|---|
| WAF custom rules | Security → WAF → Custom rules | ? rules | You cannot add the next rule: **plan your rule budget** |
| Rate limiting rules | Security → WAF → Rate limiting | ? rule(s), allowed periods | Same |
| Cache rules | Caching → Cache Rules | ? rules | Same |
| Workers requests | Workers & Pages → your Worker → Metrics (usage) | ? requests per day | **Requests to the Worker fail or bypass it** (see below) |
| Workers CPU time | Workers & Pages → Limits | ? ms per request | The request is aborted with an error |
| Access seats | Zero Trust → Settings → Plan | ? users | Unrelated to this task, but it is the same kind of limit |

Every tool is generous for normal use and **a target for an attacker**: the cheapest way to hurt you is to *use up a free quota*. The Worker below is the most exposed.

### 6.7 One small Worker: show the last good copy when the origin is down

The cache holds an entry for 30 seconds. If the origin is down after that, the next request is a miss that fails, and the visitor sees an error. A **Worker** (a JavaScript function that runs in Cloudflare's data centres) can keep a second, longer-lived copy and serve it, marked stale. This is the one piece that justifies code: do not use a Worker where a rule would do.

```bash
local$ mkdir public-feed && cd public-feed
local$ npm init -y >/dev/null && npm install --save-dev wrangler
```

`wrangler.toml`:

```toml
name = "public-feed"
main = "src/index.js"
compatibility_date = "2025-01-01"

routes = [
  { pattern = "public.sevenx.com.np/notes", zone_name = "sevenx.com.np" }
]
```

`src/index.js`:

```js
const FRESH_TTL = 30;        // seconds: served without asking the origin
const STALE_TTL = 24 * 3600; // seconds: kept in case the origin is down

export default {
  async fetch(request, env, ctx) {
    if (request.method !== "GET") {
      return new Response("Method not allowed", { status: 405, headers: { Allow: "GET" } });
    }
    const url = new URL(request.url);
    url.search = "";                                    // one cache entry, whatever the query
    const freshKey = new Request(url.toString());
    const staleKey = new Request(url.toString() + "?stale=1");
    const cache = caches.default;

    const fresh = await cache.match(freshKey);
    if (fresh) return fresh;

    try {
      const origin = await fetch(freshKey, { signal: AbortSignal.timeout(3000), cf: { cacheTtl: 0 } });
      if (origin.ok) {
        const body = await origin.text();
        const headers = { "Content-Type": "application/json", "X-Content-Type-Options": "nosniff" };
        ctx.waitUntil(Promise.all([
          cache.put(freshKey, new Response(body, { headers: { ...headers, "Cache-Control": `public, max-age=${FRESH_TTL}` } })),
          cache.put(staleKey, new Response(body, { headers: { ...headers, "Cache-Control": `public, max-age=${STALE_TTL}` } })),
        ]));
        return new Response(body, { headers: { ...headers, "Cache-Control": `public, max-age=${FRESH_TTL}`, "X-Feed": "fresh" } });
      }
    } catch (_) { /* fall through to the stale copy */ }

    const stale = await cache.match(staleKey);
    if (stale) {
      return new Response(stale.body, { status: 200, headers: { "Content-Type": "application/json", "Cache-Control": "no-store", "X-Feed": "stale" } });
    }
    return new Response(JSON.stringify({ error: "temporarily unavailable" }), { status: 503, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } });
  },
};
```

| Part | Why |
|---|---|
| `if (request.method !== "GET")` | Defence in depth: the WAF already stopped it, the Worker refuses too. A layer must not rely on the previous one. |
| `url.search = ""` | The cache key ignores any query string: the same protection as the cache rule, in code. |
| two keys, `freshKey` and `staleKey` | The same body is stored twice: one for 30 seconds, one for a day. `stale=1` only exists inside the cache; visitors never use it. |
| `AbortSignal.timeout(3000)` | Do not wait forever on a dead origin; a Worker that hangs wastes its CPU/time limits. |
| `ctx.waitUntil(...)` | Write to the cache **after** the response has been sent, so the visitor does not wait for it. |
| `Cache-Control: no-store` on the stale answer | The stale copy must never be re-cached as if it were fresh. `X-Feed: stale` tells any client (and your monitoring) what it got. |
| `cf: { cacheTtl: 0 }` | For the fetch to the origin do not use Cloudflare's own cache: the Worker is the cache here. |

Test it locally (`npx wrangler dev`, then `curl localhost:8787/notes`), then deploy: create an API token for Wrangler (Cloudflare API tokens: the template **Edit Cloudflare Workers**, restricted to your account and zone) and:

```bash
local$ export CLOUDFLARE_API_TOKEN='...'
local$ npx wrangler deploy
```

(A Worker is code, so the same rules as Task 06 apply: do not paste the token into a file; deploy it from CI with a secret when you are happy.) Order of evaluation matters for your quota: the WAF and rate limit rules run **before** the Worker, so requests they block **never start the Worker** and do not use its daily allowance. Confirm it in the Worker's metrics while `hey` runs: the request count must be far lower than `hey`'s total.

**Failure mode.** When the daily Worker quota is exhausted, Cloudflare must decide what to do with a request that matches the route. Look at the route's setting (*Workers & Pages → the Worker → Settings → Domains & Routes*): a route can *fail closed* (the visitor gets an error) or *fail open* (the request skips the Worker and goes on to the cache and the origin). For this feed, **fail open** is the right choice: losing the stale-copy feature is better than losing the page. Your origin is protected by the layers before it either way.

### 6.8 Watch it, from outside

Add the public host to Task 07's probing, with **two modules**: one that checks the public page works, and one that checks that the allow-list holds (so that Task 10's lesson is applied here too).

```yaml
# blackbox.yml, under modules:
  public_ok:
    prober: http
    timeout: 10s
    http: {method: GET, valid_status_codes: [200], fail_if_body_not_matches_regexp: ['\[']}
  public_no_write:
    prober: http
    timeout: 10s
    http: {method: POST, valid_status_codes: [403, 405], no_follow_redirects: true}
```

and two jobs in `prometheus.yml` (as for `probe_notes`) with targets `https://public.sevenx.com.np/notes` for `public_ok` and the same URL for `public_no_write`. A rule: `probe_success{job="probe_public_no_write"} == 0` pages you: it means **a POST reached a path that should refuse writes**. Also alert (as a ticket, not a page) when the `X-Feed: stale` header shows up: the origin is failing even though visitors are not noticing.

Finally, put the rules in code (Task 09): Cloudflare's rulesets for the WAF, rate limiting and cache are the Terraform resource `cloudflare_ruleset`; the expressions above go in unchanged. Import the ones you created by hand, as in Task 09.

## 7. Prove it works

```bash
local$ B=https://public.sevenx.com.np
local$ curl -s -o /dev/null -w '%{http_code}\n' $B/notes $B/health
local$ curl -s -o /dev/null -w '%{http_code}\n' -X POST $B/notes -d '{}'
local$ curl -s -o /dev/null -w '%{http_code}\n' "$B/notes?cb=$RANDOM"
amd1$ date; sudo journalctl -t notes-api --since "10 sec ago" --no-pager | wc -l
local$ hey -z 20s -c 50 "$B/notes" | sed -n '/Status code distribution/,$p'
amd1$ sudo journalctl -t notes-api --since "1 min ago" --no-pager | wc -l
amd1$ sudo -u postgres psql -Atc "SELECT count(*) FROM pg_stat_activity"
```

Check, and write the numbers down:

1. Two `200`s, then `403`, `403`.
2. During the flood: mostly `200` and `429`, and **the origin saw a handful of requests** (compare with Problem B).
3. The origin's database connections stayed low; the API container did not restart.
4. **Stop the origin**: `sudo docker compose -f /opt/notes-stack/compose.yaml stop api`. Wait 40 seconds (past the fresh TTL), then `curl -si $B/notes | grep -iE '^(HTTP|x-feed)'`: you get `200` with `X-Feed: stale`. Start it again: after the next miss the header says `fresh`. Meanwhile `/health` honestly returns an error, because it is never cached.
5. Your Task 07 alerts fired for the stopped API (the notes URL probe and the stale feed alert).

## 8. What is still wrong (the next tickets)

| Leftover problem | Why it hurts | Ticket |
|---|---|---|
| The API opens a database connection for every request | Authenticated traffic and cache misses can still exhaust the database; pooling (`psycopg2.pool`, or PgBouncer) is the fix | later |
| Per-IP limits do not stop a distributed flood | The cache is the real defence; beyond a certain size you need Cloudflare's paid DDoS/bot tools or a different design | later |
| The cache TTL is a product decision made by an engineer | The public page lags by up to 30 s: write down that it is intentional | 12 |
| A Worker has a daily free quota | A determined attacker could still spend it before the rate limit blocks them; the fail-open setting is the safety net | 12 |
| Bot Fight Mode and other zone-wide features are not used | On the free plan they cannot be skipped per path and would also challenge your own monitoring: test before enabling | later |
| No test of the whole chain under failure | Each layer was tested alone | 12 |

## 9. Read more

- How Cloudflare caches by default (and what a Cache Rule changes): https://developers.cloudflare.com/cache/concepts/default-cache-behavior/
- Cache Rules and the cache key: https://developers.cloudflare.com/cache/how-to/cache-rules/ and https://developers.cloudflare.com/cache/how-to/cache-keys/
- `cf-cache-status` values: https://developers.cloudflare.com/cache/concepts/cache-responses/
- Tiered Cache: https://developers.cloudflare.com/cache/how-to/tiered-cache/
- WAF custom rules and the rules language (`http.request.uri.path`, `in {...}`): https://developers.cloudflare.com/waf/custom-rules/ and https://developers.cloudflare.com/ruleset-engine/rules-language/
- Rate limiting rules and the plan limits: https://developers.cloudflare.com/waf/rate-limiting-rules/
- Order of execution of Cloudflare features: https://developers.cloudflare.com/rules/reference/phases-list/
- Tunnel public hostnames and the `path` field: https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/configure-tunnels/cloudflared-parameters/ and https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/routing-to-tunnel/
- Workers: routes, limits and pricing: https://developers.cloudflare.com/workers/configuration/routing/routes/ and https://developers.cloudflare.com/workers/platform/limits/
- The Cache API in Workers: https://developers.cloudflare.com/workers/runtime-apis/cache/
- Wrangler: https://developers.cloudflare.com/workers/wrangler/
- HTTP caching (`Cache-Control`, `stale-while-revalidate`, `stale-if-error`): https://developer.mozilla.org/docs/Web/HTTP/Caching and https://www.rfc-editor.org/rfc/rfc5861
- `hey` load generator: https://github.com/rakyll/hey
- Terraform `cloudflare_ruleset`: https://registry.terraform.io/providers/cloudflare/cloudflare/latest/docs/resources/ruleset

## 10. Undo (return to the end of Task 10)

```bash
local$ cd public-feed && npx wrangler delete
```

In Cloudflare: delete the `public` hostname route from the tunnel, the two WAF custom rules, the rate limiting rule, the cache rule, and (optionally) turn Smart Tiered Cache off. Remove the Wrangler API token. In the repository, you can keep the app change (cache headers and generic errors): it is correct for the private API as well. Remove the two blackbox modules and probe jobs from Prometheus if you added them.
