# Database

whoknows moved from SQLite to **PostgreSQL**. It ran on **Neon's free tier** first, and since 2026-12-04 it runs **in a container on our own VM**, because the course allows no managed services. Schema changes are versioned with **goose**, and we use **no ORM**. This file explains why, and how both moves were done with (almost) no downtime.

## Why PostgreSQL

The choice follows from whoknows' data model:

| Data | What it needs | Fits |
|---|---|---|
| `users` | unique username/email, safe password updates | relational: constraints and transactions |
| `pages` | fixed columns; the main workload is **full-text search in English and Danish** | Postgres `tsvector` + GIN index with the built-in `english` and `danish` configs |
| `crawled_terms` | small key → value lookups | anything |
| search log | append-only lines | stays a file (`logs/searches.log`) |

- **Not MongoDB:** documents would suit pages, but users need unique fields and transactions, and Mongo's full-text search is tied to its hosted service (Atlas).
- **Not Elasticsearch/OpenSearch:** the best search engines, but they need gigabytes of RAM, which is the same problem as ELK.
- **Not MySQL:** Postgres has the stronger full-text search (stemming per language, ranking), generated columns that can hold a search index, and a wider ecosystem of managed hosts.

What we gain over SQLite:

- **Stemming:** "programs" finds "program", and "hovedstaden" finds "hovedstad". FTS5 only matched exact words.
- **No single-writer lock:** the crawler and the app write at the same time.
- **Room to grow:** the database can live on its own server, apart from the app.

## Where it runs

| Option | Cost/month | Trade-off |
|---|---|---|
| Postgres in Docker on our VM | $0 extra | competes with the app for RAM, and we do backups ourselves |
| **Neon free tier** | **$0** | managed, autoscaling, 1 GB per project (we use a few MB); scales to zero after 5 min idle, so the first query after a pause takes longer |
| Azure Flexible Server B1ms | ~$12 + storage | same region as the VM, managed backups |

We first chose Neon because the requirement was no cost. Then the course made clear that managed services are not allowed, so on 2026-12-04 we moved to the first row: **Postgres in Docker on the app VM** (`db` in `docker-compose.prod.yml`). The trade-offs in that row turned out small:

- **RAM:** the database is ~15 MB, and moving Prometheus and Grafana to their own VM ([infrastructure.md](infrastructure.md)) freed more memory than Postgres uses (~60 MB, capped at 256 MB).
- **Backups:** now our job, see [Backups](#backups).
- **Bonus:** no cold starts. Neon's free tier slept after 5 minutes idle.

Because the app only reads `DATABASE_URL`, the move needed no code change.

Neon setup, kept for reference:

1. Create a Neon project in the region closest to the Azure VM, with a database named `jomsearch`.
2. Copy the **direct** connection string, not the "pooled" one, into `DATABASE_URL` in `.env` on the server. Add `connect_timeout=15` so the app waits while Neon wakes up.
   - The pooled endpoint goes through PgBouncer in transaction mode, which breaks the advisory lock goose uses during migrations.
   - With one app container we don't need a pooler. Go's `database/sql` already keeps a connection pool.

## Indexes

| Index | Used by |
|---|---|
| `users_pkey` (id) | change password, password upgrade |
| `users_username_key` (UNIQUE) | login |
| `users_email_key` (UNIQUE) | looking up the logged-in user on every request |
| `pages_pkey` (title), `pages_url_key` (UNIQUE) | the crawler's `ON CONFLICT DO NOTHING` |
| **`pages_search_idx` (GIN on `search`)** | **every search** |
| `crawled_terms_pkey` (query, language) | the crawler's "already crawled?" check |

`pages.search` is a generated column, so Postgres updates it on every INSERT and UPDATE. That replaces the FTS5 table and its three triggers.

We added no index on `language`, because it has only two values and filters out almost nothing.

## ORM: researched, not used

| | Style | Pros | Cons |
|---|---|---|---|
| GORM | classic ORM (reflection) | most popular, fast to prototype | runtime errors, hides SQL, slower |
| ent | generated from a Go schema | type-safe, good for complex graphs | code generation and its own schema language |
| Bun | thin query builder | fast, close to SQL | still a layer on top of SQL |
| sqlc | generates Go from SQL you write | type-safe, no runtime layer | needs a code-generation step |
| `database/sql` + pgx | plain SQL | nothing to learn, full control | type mistakes only show at runtime (tests catch them) |

whoknows has 3 tables, no relations between them, and fewer than 15 queries. Its most important query (`to_tsquery`, `@@`, `ts_rank`) is Postgres-specific and would be raw SQL in any ORM anyway. An ORM would add a dependency and a layer to learn without saving any code. **We use `database/sql` with the pgx driver.** If type-safety becomes a problem, sqlc is the next step, because it keeps our SQL.

The numbers behind this are in the benchmark repo (`jomsearch-db-bench`).

## Migrations: goose

| Tool | Style | Verdict |
|---|---|---|
| **goose** | versioned `.sql` files (or Go functions), library + CLI | chosen: plain SQL, embeds in our binary, Postgres advisory lock |
| golang-migrate | versioned up/down `.sql` files, CLI + library | very similar; separate up/down files, no Go migrations |
| Atlas | declarative: describe the schema, it writes the migration | strongest (linting of destructive changes), but more than we need |
| Flyway / Liquibase | Java, versioned SQL / XML | industry standard, but needs a JVM next to a Go app |

How it works here:

- **Where migrations live:** `go-services/internal/db/migrations/NNNNN_name.sql`, compiled into the binary.
- **When they run:** the app and the crawler call `db.Migrate` on startup, which applies pending files and records them in `goose_db_version`.
- **Concurrent starts:** an advisory lock lets only one process migrate at a time.
- **Changing the schema:** add a new file, e.g. `00002_add_page_views.sql` with `-- +goose Up` / `-- +goose Down` sections. Never edit a file that has already run.
- **Avoiding downtime on schema changes:** split breaking changes in two (expand, then contract). For example, add the new column, deploy code that uses it, and only drop the old column in a later migration. That way the old and new app versions both work during a deploy.

Data from SQLite is moved by `cmd/sqlite2pg`, described next.

## Moving production from Neon to Postgres on the VM (done 2026-12-04)

Simpler than the SQLite move, because it is Postgres to Postgres: `pg_dump` and `pg_restore` copy everything, including goose's version table, so the app starts with nothing to migrate.

1. Start the `db` container next to the running app (`up -d --no-deps db`), with a new `POSTGRES_PASSWORD` in `.env`.
2. Stop the app, so nobody can register while the copy runs and get lost.
3. Copy the data and compare counts:
   ```sh
   docker run --rm -e NEON_URL postgres:18-alpine sh -c 'pg_dump -Fc "$NEON_URL"' > backups/neon-cutover.dump
   docker compose -f docker-compose.prod.yml exec -T db pg_restore --no-owner --no-acl --exit-on-error -U jomsearch -d jomsearch < backups/neon-cutover.dump
   ```
   Users, pages, crawled terms and the highest user id matched (6,388 / 645 / 138 / 6,391).
4. Point `DATABASE_URL` in `.env` at `db:5432` and start the app.

Downtime was under a minute. **Rollback:** the Neon URL is saved in `.env.bak-2026-12-04` on the server, and the Neon project still exists. Put that URL back in `.env` and restart the app. Anything written after the switch would have to be copied back by hand.

## Moving production from SQLite to Neon (done 2026-11-19)

`sqlite2pg` copies users, pages and crawled terms in one transaction. It keeps user ids, so existing session cookies keep working, and it can safely run more than once (existing rows are updated, not duplicated). That is what made a short switch possible: copy everything while the old app keeps serving, then copy once more right before the new version goes live.

What we did:

1. **Neon project:** in `eu-central-1`, Frankfurt. Its direct connection string went into `.env` on the server and on a laptop. The old app ignores `DATABASE_URL`, so adding it early was safe.
2. **Test run:** migrations, copy and searches against Neon from the laptop. Afterwards the test rows were removed (`TRUNCATE users, pages, crawled_terms RESTART IDENTITY`).
3. **First real copy:** from a copy of the production file, run from the laptop:
   ```sh
   scp guts:JOMSearch/db/whoknows.db ~/whoknows-prod.db
   cd go-services && set -a && . ../.env && set +a
   go run ./cmd/sqlite2pg -sqlite ~/whoknows-prod.db -pg "$DATABASE_URL"
   ```
   It copied 2,379 users and 51 pages in 54 s. Each row is one round trip to Frankfurt; the same copy into a local Postgres took 0.3 s. Counts, the highest user id and the number of flagged users were compared between SQLite and Neon.
4. **Final copy:** the same command again with a fresh copy of the file, once CI was green.
5. **Switch:** merged the PR right after the final copy. CD deployed the new image, which reads `DATABASE_URL`. We checked the live site: search for "programs" finds "program" (stemming, so it really is Postgres), and the SQLite file was no longer modified.

Downtime was only the container restart during the deploy, a few seconds. A user who registered between the final copy and the deploy (a few minutes) would have been lost. We watched the user count beforehand and nobody registered in that time.

**Don't run `sqlite2pg` again now that production writes to Postgres.** It would overwrite newer rows, such as changed passwords, with the old values from SQLite.

For reference, to run `sqlite2pg` on the server instead of a laptop, go through compose so `.env` is read correctly:

```sh
docker compose -f docker-compose.prod.yml run --rm -v ./db:/data app \
  sh -c './sqlite2pg -sqlite /data/whoknows.db -pg "$DATABASE_URL"'
```

Don't use `docker run --env-file .env`: unlike compose, it keeps the quotes around `DATABASE_URL` as part of the value.

**Rollback:** `sqlite2pg` only reads the SQLite file (`mode=ro`), and it is still on the server at `db/whoknows.db`. To go back, revert the merge commit on `main`. CD then redeploys the SQLite version, including the old compose file with the `./db` mount. Users who registered or changed their password on Postgres after the switch would have to be copied back by hand. Once we trust the new setup, the SQLite file can be deleted.

## Backups

Without Neon there is no point-in-time restore, so we keep two nightly dumps:

- **On another VM (02:30):** the monitoring VM pulls a `pg_dump` over the private network, as a `backup` role that can only read (`pg_read_all_data`). It keeps 14 days in `/var/backups/jomsearch` (root only). Pulling instead of pushing means the app VM has no credentials for the backup VM, so someone who breaks into the app VM can't delete the backups. Set up by Terraform, see [infrastructure.md](infrastructure.md).
- **On the app VM (04:00):** a quick local copy for fast restores, in `adminuser`'s crontab (`crontab -e`):
  ```sh
  0 4 * * * cd $HOME/JOMSearch && umask 077 && docker compose -f docker-compose.prod.yml exec -T db pg_dump -U jomsearch jomsearch | gzip > backups/jomsearch-$(date +\%F).sql.gz
  ```
  `umask 077` makes the dump readable only by `adminuser`, because it contains the password hashes.

Restore a pulled dump: copy it to the app VM, then `docker compose -f docker-compose.prod.yml exec -T db pg_restore --clean --no-owner -U jomsearch -d jomsearch < jomsearch-<date>.dump`. Stop the app before the restore and start it again afterwards: a dump from before migration 3 contains the leaked password hashes, and they are only locked again when the app starts and migrates.

Both copies live in the same Azure region. A copy outside Azure would be the next step.

## Recovering a locked account

Migration `00003_lock_flagged_users.sql` locks every account that was still flagged with `must_change_password`. Its password hash is replaced with `!locked`, which no password matches. Without this, anyone who cracked a leaked hash could log in with the old password and choose the new one before the owner did.

The owner sees "Invalid username or password." and has to contact us, for example through a GitHub issue. Issues are public, so ask them not to write their username or email there.

**Before you recover any account,** the fix that logs out all other sessions on a password change must be live. Without it, a session an attacker opened before the lock works again as soon as the owner has chosen a new password.

**1. Verify the owner.** Usernames, emails and old passwords have all leaked, so knowing them proves nothing.

- Look up the account and send a random one-time code to the email **stored in the database**, never to an address the person gives you. They must send the code back.
- If they can't read that mailbox, a team member who knows them personally can confirm it is their account, in person or on a video call.
- If neither works, don't unlock the account. They can register a new one.

**2. Make a temporary password and its bcrypt hash** on your own machine. `htpasswd` asks for the password, so it doesn't end up in the shell history:

```sh
openssl rand -base64 15
docker run --rm -it httpd:2.4-alpine htpasswd -nBC 10 temp   # the hash is the part after "temp:"
```

**3. Store the hash and keep the flag on.** Fill in the user id and the hash in the block below, then run it on the app VM:

```sh
cd ~/JOMSearch && docker compose -f docker-compose.prod.yml exec db psql -U jomsearch -d jomsearch
```

```sql
\set id 0
\set hash 'paste the hash here'
BEGIN;
UPDATE users SET password = :'hash', must_change_password = TRUE
WHERE id = :'id' AND password = '!locked';
```

It must say `UPDATE 1`. Then run `COMMIT;`, otherwise `ROLLBACK;`.

`UPDATE 0` means the id is wrong or the account isn't locked. If it isn't locked, someone has already chosen a new password with the leaked one, and that may not have been the owner. With the owner verified, lock the account yourself and run the block above again:

```sql
UPDATE users SET password = '!locked', must_change_password = TRUE WHERE id = :'id';
```

**4. Hand it over.** Send the temporary password through the channel you verified in step 1. When the owner logs in, they can only reach the change-password page until they have chosen a new password.

**5. Check that it was used.** After 24 hours, lock the account again if it is still flagged (fill in the id first). `UPDATE 0` means the owner has chosen a new password:

```sql
\set id 0
UPDATE users SET password = '!locked' WHERE id = :'id' AND must_change_password;
```

Write down the user id, the date, who did it and how the owner was verified. Leave out usernames, emails, passwords and hashes.
