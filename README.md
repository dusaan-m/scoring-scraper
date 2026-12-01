# scoring-scraper

A self-hosted web app that collects company financial and ownership data from
scoring.rs, tracks scraping jobs, and exports the results.

## Overview & key features

- **Concurrent scraping:** bounded company workers per job and across all jobs,
  with rate-limit backoff, pause/resume, cancellation, and live progress.
- **SQLite cache:** SQLite in WAL mode stores job state and cached financial
  and ownership responses. Cache lifetimes are configurable.
- **Credential handling:** scoring.rs credentials are kept in process memory
  for scraping and carried in an AES-256-GCM encrypted, HTTP-only session
  cookie. The application does not persist scoring passwords in SQLite or
  application logs. In production, use a stable `SESSION_SECRET` of at least
  32 bytes.
- **Live web UI:** server-rendered `templ` pages with HTMX, Tailwind CSS v4,
  and Server-Sent Events (SSE) for job updates.
- **Quick Lookup:** look up an individual company and download its results.
- **Job History:** inspect prior jobs, retry failed companies, and resume
  interrupted jobs from their persisted checkpoints.
- **Flexible input:** upload CSV or XLSX files, or paste identifiers or
  tabular data. Preview, validate, and map input columns before starting a job.
- **Excel exports:** typed, multi-sheet XLSX workbooks with a summary/errors
  sheet and selected-year sheets. Enrich Mode retains source columns; optional
  derived analytics are included when at least two years are selected.
- **Email notifications:** optional SMTP delivery of HTML notifications, with
  plain-text alternatives and the result workbook attached when available.

## Architecture & security model

The Go HTTP server serves the UI and API. A worker manager maintains a FIFO
queue for each user while enforcing per-job and global scraping limits. Job
records, checkpoints, and response cache entries are stored in SQLite with WAL
enabled. An in-process retention janitor runs at startup and every six hours;
it removes old inactive jobs, expired cache entries, old exports, and stale
temporary files according to `RETENTION_DAYS`.

Sessions are encrypted with AES-256-GCM using a key derived from
`SESSION_SECRET`. The cookie is HTTP-only, SameSite=Lax, and Secure in
production. CSRF protection is enabled, and forwarded client/protocol headers
are trusted only when `TRUST_PROXY=true`. Scoring credentials are not stored in
SQLite or logs.

In the Compose deployment, `cloudflared` runs as a sidecar and connects to
Cloudflare Tunnel. Cloudflare routes the public hostname to `http://app:8080`
over the Compose network; the app container does not publish a host port.

## Local development

### Prerequisites

- Go 1.26 or newer (the repository's `mise.toml` pins Go 1.26.11).
- The `templ` CLI (version 0.3.1118 is pinned in `mise.toml`).
- The Tailwind CSS v4 standalone CLI. `make` looks for `tailwindcss` on
  `PATH`, or falls back to `./bin/tailwindcss`. The Docker build uses v4.3.5.

Copy the example configuration, then load it into the current shell before
running the app. `.env` is not automatically loaded by `make dev`.

```sh
cp .env.example .env
set -a
. ./.env
set +a
make assets
make dev
```

The server listens on `PORT` (default `8080`). In development, if
`SESSION_SECRET` is empty, the app generates an ephemeral secret; sessions
will be invalidated when the process restarts. Set a stable secret if you need
sessions to survive local restarts.

Build commands:

```sh
make build        # bin/scoring-scraper for the current platform
make build-linux  # bin/scoring-scraper for linux/amd64
```

`make assets` runs `templ generate` and builds the minified Tailwind stylesheet.
`make dev` runs `go run ./cmd/server`.

## Configuration reference

All settings below are read from environment variables. Defaults are the
application defaults; Compose overrides `APP_ENV`, `TRUST_PROXY`, `DATA_DIR`,
and `DB_PATH` as noted.

| Variable | Default | Description |
| --- | --- | --- |
| `APP_ENV` | `development` | Set to `production` to enable production cookie behavior and require `SESSION_SECRET` with at least 32 bytes. |
| `PORT` | `8080` | HTTP listen port. |
| `BASE_URL` | `https://scoring.milivojevic.tech` | Absolute public origin used for links and CSRF trusted-origin checks. |
| `TRUST_PROXY` | `false` | Trust forwarded client/protocol headers. Enable only behind a trusted proxy such as Cloudflare. Compose defaults this to `true`. |
| `SESSION_SECRET` | Empty | Encryption key material for sessions. Required in production; keep it private and stable across restarts. In development, an empty value generates an ephemeral secret. |
| `LOG_LEVEL` | `info` | Minimum log severity: `debug`, `info`, `warn`, or `error`. |
| `LOG_FORMAT` | `text` in development; `json` in production | Log output format: `text` or `json`. |
| `DATA_DIR` | `data` | Application data and temporary-file directory. Compose sets this to `/app/data`. |
| `DB_PATH` | `data/scoring.db` | SQLite database path. Compose sets this to `/app/data/scoring.db`. |
| `SCORING_BASE_URL` | `http://www.scoring.rs` | Base URL for the scoring.rs service. |
| `SCORING_INSECURE_TLS` | `false` | Disable certificate verification for scoring.rs connections. Troubleshooting only; do not enable in production. |
| `SCRAPER_WORKERS_PER_JOB` | `3` | Maximum concurrent company workers for each job. |
| `SCRAPER_MAX_GLOBAL_WORKERS` | `12` | Maximum concurrent company workers across all jobs. |
| `CACHE_FINANCIALS_TTL_HOURS` | `168` | Cache lifetime for financial responses, in hours. |
| `CACHE_OWNERSHIP_TTL_HOURS` | `168` | Cache lifetime for ownership responses, in hours. |
| `RETENTION_DAYS` | `30` | Age in days after which completed/inactive job records and related data are eligible for cleanup. Set to `0` or less to disable the janitor. |
| `SMTP_HOST` | Empty | SMTP server hostname. Leave empty to disable email notifications. |
| `SMTP_PORT` | `587` | SMTP server port. |
| `SMTP_USER` | Empty | Optional SMTP authentication username; can also supply the sender address when `SMTP_FROM` is empty. |
| `SMTP_PASS` | Empty | Optional SMTP authentication password. |
| `SMTP_FROM` | Empty | Sender address for notifications. If empty, a valid email address in `SMTP_USER` is used. |
| `SMTP_TLS` | `true` | Use TLS/STARTTLS for SMTP. |
| `CLOUDFLARE_TUNNEL_TOKEN` | Empty | Cloudflare Tunnel token. Required by the Compose `cloudflared` service. |

`BASE_URL` and `SCORING_BASE_URL` must be absolute URLs. In `.env.example`,
`LOG_FORMAT` is intentionally blank so the application selects the default
based on `APP_ENV`.

## Deployment with Docker Compose & Cloudflare Tunnel

1. Copy the example environment file and configure production values:

   ```sh
   cp .env.example .env
   ```

   Set `APP_ENV=production`, `TRUST_PROXY=true`, and `BASE_URL` to your public
   HTTPS origin. Generate a secret with at least 32 bytes of entropy (for
   example, `openssl rand -hex 32`), then put the result in `SESSION_SECRET`.
   Keep this secret private and unchanged across restarts.

2. In Cloudflare Zero Trust, create a Cloudflare Tunnel and copy its tunnel
   token into `CLOUDFLARE_TUNNEL_TOKEN` in `.env`. Configure a Public Hostname
   route for `scoring.milivojevic.tech` with service type HTTP and URL
   `http://app:8080`. The hostname should match `BASE_URL` (or update both to
   your hostname).

3. From the repository root, build and start the services:

   ```sh
   make docker-up
   # Equivalent:
   docker compose --env-file .env -f deploy/docker-compose.yml up -d --build
   ```

   Compose starts the Go app and the `cloudflared` sidecar. The SQLite database
   and other application data are persisted in the named volume `scoring_data`,
   mounted at `/app/data` in the app container. Compose checks app readiness
   through `/healthz`; the endpoint returns healthy only when SQLite responds.

4. To stop the deployment:

   ```sh
   make docker-down
   # Equivalent:
   docker compose --env-file .env -f deploy/docker-compose.yml down
   ```

The server handles `SIGINT` and `SIGTERM` with a graceful shutdown: it allows
HTTP shutdown and workers up to 15 seconds, then marks remaining active jobs
interrupted. At startup, any jobs left non-terminal are also marked
interrupted. Their completed work is checkpointed in SQLite and can be resumed
from Job History after signing in again; the session cookie requires the same
`SESSION_SECRET` to remain valid. The Compose services use
`restart: unless-stopped`.

## Testing & verification

Run the project checks from the repository root:

```sh
make test
make test-race
make vet
```

The default test suite uses local test servers and does not require scoring.rs
credentials. An opt-in live smoke test logs in to scoring.rs and checks a
company's financial and network data. Set credentials in the environment and
run:

```sh
SCORING_USERNAME='your-username' \
SCORING_PASSWORD='your-password' \
SCORING_LIVE_TEST=1 \
go test ./internal/scraper -run '^TestLiveScoringRSSmoke$' -v
```

If `SCORING_USERNAME` or `SCORING_PASSWORD` is missing, the test also looks for
`username=` and `password=` entries in the repository's `.env`; if credentials
are unavailable, it skips. The live test makes real requests to scoring.rs.
