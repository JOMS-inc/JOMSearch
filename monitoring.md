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

Fill this in during the semester (with dates and screenshots in
`docs/screenshots/`). These are what to bring up at the exam.

- _e.g. 2026-12-01: zero-result rate for `da` was 40%, the crawler only fetched English pages…_
