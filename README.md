# scoring-scraper

A self-hosted web app for pulling company financial and ownership data from [scoring.rs](http://www.scoring.rs) and exporting it to Excel.

Built with Go, `templ`, HTMX, Tailwind CSS, and SQLite.

## What it does

- **Flexible input:** Upload a CSV/XLSX file or paste company IDs or table rows directly. Preview the data and map columns before starting a job.
- **Background scraping with live progress:** Runs concurrent workers per job with rate-limit backoff and live SSE updates in the browser. Jobs can be paused, resumed, or canceled anytime.
- **Caching and job history:** Keeps jobs, checkpoints, and cached responses in SQLite (WAL mode). You can check past runs, retry failed companies, or resume jobs interrupted by a restart.
- **Excel exports:** Generates multi-sheet `.xlsx` workbooks with a summary/errors tab and one sheet per selected year. Supports keeping your original columns (Enrich Mode) and adds derived analytics when two or more years are selected.
- **Optional email notifications:** Sends an email with the finished workbook attached once a job wraps up.

## How credentials are handled

Your `scoring.rs` username and password are never written to SQLite or logs. They stay in memory while jobs run and are stored in an AES-256-GCM encrypted, HTTP-only session cookie.

In development, an ephemeral `SESSION_SECRET` is generated on startup if you leave it empty. In production, set a fixed secret of at least 32 bytes so sessions survive restarts.

## Running locally

Prerequisites:

- Go 1.26+
- `templ` CLI (`mise.toml` pins both Go and `templ`)
- Tailwind CSS v4 standalone CLI (`tailwindcss` on `PATH`, or placed at `./bin/tailwindcss`)

Copy the example config, load it into your shell, build the assets, and start the server:

```sh
cp .env.example .env
set -a && . ./.env && set +a
make assets
make dev
```

The app runs on `http://localhost:8080` by default (`.env` is not loaded automatically by `make dev`).

To build a standalone binary:

```sh
make build        # current OS/arch -> bin/scoring-scraper
make build-linux  # linux/amd64     -> bin/scoring-scraper
```

## Deploying with Docker & Cloudflare Tunnel

The Compose setup runs the app next to `cloudflared`, so you don't need to expose any host ports.

1. Create `.env` from `.env.example`:

   ```sh
   cp .env.example .env
   ```

2. Set your production values in `.env`:
   - `BASE_URL`: your public HTTPS URL
   - `SESSION_SECRET`: generate one with `openssl rand -hex 32`
   - `CLOUDFLARE_TUNNEL_TOKEN`: tunnel token from Cloudflare Zero Trust

3. In Cloudflare Zero Trust, point your tunnel's public hostname to `http://app:8080` (HTTP).

4. Start the stack:

   ```sh
   make docker-up
   ```

   To stop it:

   ```sh
   make docker-down
   ```

Compose sets `APP_ENV=production` and `TRUST_PROXY=true` by default, stores the SQLite database in the `scoring_data` volume, and uses `/healthz` for health checks. On shutdown (`SIGINT`/`SIGTERM`), active jobs get a short grace period to finish up and anything still running is marked interrupted so you can resume it later.

## Configuration

All settings are configured via environment variables (see [`.env.example`](.env.example)):

| Variable | Default | Notes |
| --- | --- | --- |
| `APP_ENV` | `development` | Set to `production` for secure cookies and strict `SESSION_SECRET` checks. |
| `PORT` | `8080` | HTTP listen port. |
| `BASE_URL` | `https://scoring.milivojevic.tech` | Public origin used for links and CSRF checks (must include scheme). |
| `TRUST_PROXY` | `false` | Trust proxy headers (`true` by default in Docker Compose). |
| `SESSION_SECRET` | empty | Session encryption key (32+ bytes required in production). |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error`. |
| `LOG_FORMAT` | `text` (dev) / `json` (prod) | `text` or `json`. |
| `DATA_DIR` | `data` | Directory for app data and temp files (`/app/data` in Compose). |
| `DB_PATH` | `data/scoring.db` | SQLite file path (`/app/data/scoring.db` in Compose). |
| `SCORING_BASE_URL` | `http://www.scoring.rs` | Base URL for scoring.rs. |
| `SCORING_INSECURE_TLS` | `false` | Skip TLS verification for scoring.rs (debugging only). |
| `SCRAPER_WORKERS_PER_JOB` | `3` | Max concurrent workers per job. |
| `SCRAPER_MAX_GLOBAL_WORKERS` | `12` | Max concurrent workers across all jobs. |
| `CACHE_FINANCIALS_TTL_HOURS` | `168` | Cache TTL for financial data (hours). |
| `CACHE_OWNERSHIP_TTL_HOURS` | `168` | Cache TTL for ownership data (hours). |
| `RETENTION_DAYS` | `30` | Days before old inactive jobs, cache, and exports are cleaned up (`<= 0` disables cleanup). |
| `SMTP_HOST` | empty | SMTP server host. Leave empty to disable emails. |
| `SMTP_PORT` | `587` | SMTP server port. |
| `SMTP_USER` | empty | SMTP username (also used as sender if `SMTP_FROM` is empty). |
| `SMTP_PASS` | empty | SMTP password. |
| `SMTP_FROM` | empty | Sender email address. |
| `SMTP_TLS` | `true` | Use TLS/STARTTLS for SMTP. |
| `CLOUDFLARE_TUNNEL_TOKEN` | empty | Required for `cloudflared` in Docker Compose. |

## Tests

```sh
make test
make test-race
make vet
```

The default test suite runs against local mock servers and doesn't need a `scoring.rs` account.

To run the live smoke test against `scoring.rs` directly:

```sh
SCORING_USERNAME='your-username' \
SCORING_PASSWORD='your-password' \
SCORING_LIVE_TEST=1 \
go test ./internal/scraper -run '^TestLiveScoringRSSmoke$' -v
```

If those env vars aren't set, the test also checks for `username=` and `password=` in `.env`, and skips if neither is found.
