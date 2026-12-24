# Deployment strategy and scaling

This describes how a deploy works today, where it falls short, and what we would do next. None of the "next steps" are implemented; the course only asks that we have discussed them.

## Today: recreate on a single VM

```
push to main → CD builds ghcr.io/joms-inc/jomsearch:{latest,<sha>}
             → scp compose/nginx/monitoring config to the VM
             → docker compose pull && docker compose up -d
             → smoke test (cURL) → read-only E2E tests against https://jomsearch.dk
```

- The app VM runs nginx (TLS, ports 80/443), one `search-api` container and Postgres. Prometheus and Grafana run on a separate monitoring VM, which also pulls the nightly DB backup (see infrastructure.md).
- `docker compose up -d` stops the old `search-api` container and then starts the new one (**recreate** strategy). nginx is restarted too, to load new config.

**Downtime:** between the old container stopping and the new one listening, nginx answers 502. With a Go binary that is a few seconds per deploy. The SLA allows this, but it shows up as failed requests.

**Rollback:** every image is also tagged with the commit SHA, so a bad deploy can be undone by revert-and-merge (CD redeploys), or by hand on the VM by running the previous `:<sha>` image. Migrations make rollback harder: a new migration has already run when the old code starts again. That is why breaking schema changes are split across two deploys (see README, "Changing the database schema"): the old code always works against the new schema.

**Single points of failure:** the app VM itself (one region, one machine, now also running Postgres), and the nginx container. Monitoring and the backups are on a second VM, so they survive it.

## Certificate renewal

The Let's Encrypt certificate lasts 90 days. The `certbot` service in `docker-compose.prod.yml` renews it when less than a third of that is left, and does nothing otherwise. It runs every night from `adminuser`'s crontab on the app VM:

```
0 5 * * * cd $HOME/JOMSearch && docker compose -f docker-compose.prod.yml run --rm certbot >> $HOME/certbot.log 2>&1 && docker compose -f docker-compose.prod.yml exec -T nginx nginx -s reload
```

- **Why webroot:** the first certificate was made with certbot's `standalone` mode, which needs port 80 for itself, so nginx would have to stop for every renewal. With `webroot`, certbot writes a file that nginx serves under `/.well-known/acme-challenge/`, and the site stays up.
- **Why the reload:** nginx keeps the certificate in memory, so it would go on serving the old one until it was restarted.
- **Test it** without changing the certificate (this uses Let's Encrypt's test server): `docker compose -f docker-compose.prod.yml run --rm certbot renew --webroot --webroot-path /var/www/certbot --dry-run`

## Strategies we considered

| Strategy | How it would work for us | Pros | Cons |
|---|---|---|---|
| **Recreate** (current) | Stop old, start new | Simplest, no extra resources | Seconds of downtime per deploy |
| **Rolling / blue-green on one VM** | Start the new container next to the old one (`app-blue`/`app-green`), wait for `/health`, switch nginx `upstream`, then stop the old one | Zero downtime, instant rollback (switch back), no extra VM | Deploy script gets more complex, needs RAM for two app containers for a short time |
| **Blue-green with two VMs** | Two identical VMs behind a load balancer, deploy to the idle one, switch traffic | Also survives a broken VM, tests the full stack before switching | Doubles cost (student credit), needs a load balancer |
| **Canary** | Send e.g. 10 % of traffic to the new version, compare error rate in Grafana, then roll out fully | Limits the damage of a bad release | Needs weighted routing and enough traffic to compare. Ours is too small to tell |

**Our choice if we had more time:** blue-green on the single VM. It removes the downtime, which is the only problem we actually see, at almost no cost. The smoke test we already run in CD would become the health gate before nginx switches over.

## Scaling

What already makes the app easy to scale out:

- **Stateless app.** Sessions are signed cookies (`SESSION_SECRET`), so any instance can serve any request and no sticky sessions are needed.
- **One shared database.** All app instances talk to the same Postgres over `DATABASE_URL`, and migrations run behind a Postgres session lock, so several instances starting at once is safe. Scaling past one VM means moving Postgres to its own VM first (only `DATABASE_URL` changes).
- **Search uses a GIN index**, so search time grows slowly with the number of pages (see database.md).

What would have to change first:

- **The search log is a file on the VM** that the crawler reads. With several app instances on several machines, each would write its own file. We would ship logs to one place (e.g. a `search_log` table, or Loki) before scaling out.
- **The weather API** calls Open-Meteo on every request. More traffic means more upstream calls. A short in-memory cache (the weather changes slowly) would fix this.
- **Postgres is a single point of failure** on the app VM. A standby replica on a second VM (streaming replication) would be the next step for high availability.

Order we would scale in: (1) a bigger VM (vertical, a single setting); (2) several `search-api` replicas on the same VM behind nginx (`deploy.replicas` in compose); (3) several VMs behind an Azure Load Balancer, or a managed orchestrator (Kubernetes / Azure Container Apps) once one machine is no longer enough.
