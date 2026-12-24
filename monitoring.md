# Monitoring

Postman monitors whether the site is **up**. This setup answers a different
question: **how is JOMSearch used, and does it help the people using it?**

```
search-api ──:2112/metrics──> Prometheus ──> Grafana ──> nginx ──> https://jomsearch.dk/grafana/
 (Go, client_golang)          (scrapes every 15s,        (provisioned dashboard,
 app VM                        keeps 120 days / 1 GB)     login required)
                              └────── monitoring VM ──────┘
```

## Questions we asked, and the metric that answers each

We started from questions, not from "what can we measure", so every metric
has a reason to exist.

| Question | Metric | Dashboard panel |
|---|---|---|
| Is search used, and in which language? Browser or API (simulator)? | `jomsearch_searches_total{language, source, outcome}` | Searches per minute |
| How often do we fail the user? | same counter, `outcome="zero"` / all | Zero-result rate |
| Does the nightly crawler fix those failures? | zero-result rate over days | Zero-result rate (should drop after crawls) |
| Do results actually help? | `jomsearch_result_clicks_total{language, rank}` / searches with hits | Click-through rate |
| Is our ranking good? | clicks by `rank` (1, 2, 3, 4-10, 11+) | Clicks by result position |
| How many results do people get? | `jomsearch_search_results` (histogram) | Results per search |
| Is search fast enough? | `jomsearch_search_duration_seconds` (histogram) | Search latency p50 / p95 |
| Which features are used, and where do users hit errors? | `jomsearch_http_requests_total{route, method, status}` | Requests by page, Errors by route |
| Do people sign up and log in? Any brute force? | `jomsearch_logins_total{result}`, `jomsearch_registrations_total{result}` | Logins, Registrations |

### How clicks are counted

Search results used to link straight to Wikipedia, so the app never knew if
anyone opened a result. Now they link to `/go?url=...&rank=N`, which counts
the click and redirects. `/go` only redirects to URLs that are in our `pages`
table, so it can't be abused as an open redirect to a phishing site.

### Design choices

- **The search text is not a label.** Every distinct label value is a new
  time series in Prometheus. Free text from users would grow without limit
  and eat the server's memory. The actual queries are already in
  `logs/searches.log`, which the crawler reads.
- **Routes are labelled by pattern** (`GET /search`), not raw path. Requests
  that match no route (404s, bots probing `/wp-admin`) all share the label
  `unmatched` for the same reason.
- **`/metrics` is on its own port (2112)**, published only on the app VM's
  private IP (`10.0.0.4:2112`). Prometheus on the monitoring VM scrapes it
  over the private network; the Azure NSG has no internet rule for it.
- **Monitoring on its own VM** (since 2026-12-04, see
  [infrastructure.md](infrastructure.md)). It first shared the app VM, where
  Prometheus and Grafana needed `mem_limit`s so they could not push the app
  out of memory. On its own VM (created by Terraform) monitoring survives
  the app VM going down, so the graphs still show what happened before an
  outage, and the app VM got its memory back for Postgres. Its history and
  Grafana's data were copied over, so the semester's graphs are kept.

## Using it

- Production: <https://jomsearch.dk/grafana/>, user `admin`, password is
  `GF_SECURITY_ADMIN_PASSWORD` in the app VM's `.env` (the same value is in
  `/opt/jomsearch-monitoring.env` on the monitoring VM; only read on
  Grafana's first start).
- Config: `infra/monitoring/` on the monitoring VM (`ssh -J guts
  adminuser@10.0.1.20`). CD does not deploy it; after changing it,
  `cd /opt/jomsearch && git pull` and `docker compose -f
  infra/monitoring/docker-compose.yml --env-file /opt/jomsearch-monitoring.env up -d`.
- Locally: `docker compose -f docker-compose.dev.yml up --build`, then
  Grafana on <http://localhost:3000> (admin/admin) and Prometheus on
  <http://localhost:9090>.

The dashboard is provisioned from `monitoring/grafana/dashboards/jomsearch-usage.json`.
To change it, edit it in Grafana, export the JSON (Share → Export) and commit
it over that file.

## Findings

What the data showed us, with the date we looked. Numbers come from
Prometheus (PromQL in parentheses) and `~/crawler.log` on the app VM.

![Dashboard from 2026-11-20 to 2026-12-09](docs/screenshots/2026-12-09-dashboard-semester.png)

- **2026-12-09: about a third of searches find nothing, and the crawler is
  not closing the gap.** The zero-result rate was 0.29–0.34 every day from
  2026-11-21 to 2026-12-01, then 0.43–0.50 from 2026-12-02 to 2026-12-05
  (`sum(increase(jomsearch_searches_total{outcome="zero"}[1d])) /
  sum(increase(jomsearch_searches_total[1d]))`). It never dropped after the
  nightly crawls, which is what the "Zero-result rate" panel was meant to show.
  The search log keeps growing (235 distinct searches on 2026-11-20, 9,267 on
  2026-12-09), while the database holds 737 pages.

- **2026-12-09: Wikipedia rate-limits the crawler every night.** In all 20
  runs from 2026-11-20 to 2026-12-09, the first 10 terms succeeded and the
  next 10 failed with `429 Too Many Requests` (`grep msg=done
  ~/crawler.log`). A failed term counts against `-max-terms` (20), so the
  crawler spends half its budget on requests that cannot succeed, and only
  adds 8–49 pages a night. Fix: stop the run (or honour `Retry-After`) on the
  first 429 instead of carrying on, and spread requests out more.

- **2026-12-24: the crawler repeated the same searches.** Of 9,268 distinct
  searches, only 160 had ever been crawled (`SELECT count(*) FROM
  crawled_terms`), and all 68 terms from the last 7 days were repeats. Terms
  older than 7 days went back to the front of the queue, so new pages fell from
  about 40 a night in November to 1–3. The 429s had a second cause: the crawler
  sent no contact details, and Wikipedia allows such clients 10 requests a
  minute instead of 200. Fixed: new searches go first, the User-Agent has a
  contact URL, and the crawler waits for `Retry-After`.

- **2026-12-09: the click-through rate has no data.** `/go` counts clicks
  correctly (one test click showed up as
  `jomsearch_result_clicks_total{rank="1"}`), but before that the metric did
  not exist at all: the simulator only calls the search endpoints and never
  opens a result, and there are no real users. So the "Do results actually
  help?" and "Is our ranking good?" questions can't be answered yet. A metric
  is only useful if something produces the behaviour it measures.

- **2026-12-09: nobody searches in Danish.** All searches since metrics
  started are `language="en"`, and the database has no Danish pages. Danish
  support costs code and tests but has had no users.

- **2026-12-09: the simulation stopped on 2026-12-05.** Searches went from
  1,000–2,000 a day (peak 1,972 on 2026-12-03) to 0–3 a day from 2026-12-06
  (the course took the simulation down in week 13). Because of this, any
  graph after 2026-12-05 shows almost no traffic.

- **2026-12-09: a quarter of all requests hit routes that don't exist.**
  Unmatched routes returned 33,659 × 404 out of 142,792 requests in 30 days
  (`sum by (status) (increase(jomsearch_http_requests_total{route="unmatched"}[30d]))`),
  1,000–6,500 a day, and they continued after the simulation stopped. The
  nginx log for the last 3 days shows scanners looking for secrets
  (`/.env`, `/.env.bak`, `/.git/config`, `/info.php`) and browsers asking for
  `/favicon.ico` and `/robots.txt`, which we don't serve. Labelling them all
  `unmatched` kept them from creating new time series.

- **2026-12-09: search is fast, the only 5xx errors come from the weather
  API.** Search latency over 30 days: p50 70 ms, p95 97 ms
  (`histogram_quantile(0.95, sum by (le) (rate(jomsearch_search_duration_seconds_bucket[30d])))`),
  well inside the SLA. The only server errors in 30 days were 5 × 502 on
  `GET /api/weather`, which returns 502 when the third-party weather service
  doesn't answer.

- **2026-12-09: logins: 6,411 successful and 958 failed in 30 days**
  (`jomsearch_logins_total`), plus 3,864 registrations, almost all from the
  simulator while it ran. 13% of logins failed.
