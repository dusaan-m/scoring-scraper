# Scoring.rs Scraper — Full Go Rewrite Implementation Plan

## Goal Description

This plan specifies a ground-up rewrite of `nina-scoring.rs-scrape` (currently a Python/FastAPI/pandas/Jinja2 app backed by flat JSON files) into a fast, secure, single-binary **Go web application** to be created in a **new repository** (`scoring-scraper`).

The rewrite preserves 100% of existing `scoring.rs` scraping knowledge and edge-case handling while fixing core architectural limitations (plaintext password storage, sequential scraping bottleneck, file-lock race conditions, crash-stuck jobs, hardcoded currency, text-only Excel cells) and adding high-impact research workflows:

- **Performance & Footprint**: Bounded concurrent scraping per job + parallel per-company endpoint fetches + zero-CGO SQLite cache + single static Go binary (~15–30 MB RAM vs. Python + pandas).
- **Security**: Zero passwords on disk or in browser `localStorage` — AES-256-GCM encrypted HTTP-only session cookies + strict per-session ownership enforcement across all endpoints.
- **Reliability**: Embedded SQLite (WAL mode) storing jobs, per-company progress, cached responses, and presets; per-user FIFO job queue; clean crash recovery (`interrupted` state with 1-click checkpoint resume).
- **Rich Research UX**: Type-safe `templ` + HTMX + Tailwind CSS + live Server-Sent Events (SSE), Light/Dark theme, Job History Dashboard with *Retry Failed Only* & *Clone*, In-Browser Results Explorer, Single-Company Quick Lookup, Custom Saved Presets, Multi-format Input (CSV + `.xlsx` + paste), Currency Selector (`EUR`/`RSD`/`USD`), Typed Excel Export with Enrich Mode & Derived Analytical Metrics (YoY, CAGR, averages), Deeper `scoring.rs` extraction, and HTML Email Notifications.
- **Ingress & Routing**: Exposed via **Cloudflare Tunnel (`cloudflared`)** routing `https://scoring.milivojevic.tech` directly to the Go app with zero open inbound ports on the host.

---

## User Review Required

> [!IMPORTANT]
> **New Repository Scope & Reference Codebase**: No files in `/home/dule/Projects/nina-scoring.rs-scrape` will be modified, **and it is explicitly okay to read and reference `/home/dule/Projects/nina-scoring.rs-scrape`** whenever needed to check how existing scraping, parsing, presets, or edge-case behaviors are implemented. This plan serves as the blueprint for initializing and building the new Go repository.

> [!WARNING]
> **Reverse-Engineered `scoring.rs` Endpoints — Discovery Needed for Deeper Extraction**:
> The existing Python codebase documents exact contracts for:
> 1. `POST /Pristup/UlogujSe` (login)
> 2. `POST /Korisnik/PretragaAjax` (company search)
> 3. `GET /Firma/FinansijskiPodaci/skraceni/{slug}?format=csv1ep&sifraKursa={code}` (60 core metrics)
> 4. `GET /Firma/FinansijskiPodaciKompletni2021/{slug}?format=csv1ep&sifraKursa={code}` (full 2021+ financial statements; currently only `"Neto dug / EBITDA"` is extracted)
> 5. `GET /Firma/PodaciZaPaukovuMrezuFirme?id={internal_id}` (JSON spider web; currently only `vlasnici[]` with `VlasnikOsoba.Ime` / `PravnoLice` / `Procenat` is read)
>
> When implementing **Phase 2 (Deeper `scoring.rs` Extraction)** in the new repo, we will capture one anonymized sample response from `FinansijskiPodaciKompletni2021` and `PodaciZaPaukovuMrezuFirme` (using a test command or live account) to lock in the exact JSON keys for directors/representatives (`zastupnici`/`direktori`), related/subsidiary companies (`povezanaLica`/`firme`), and the full list of `kompletni2021` line-item labels. The scraper will be architected to parse **all** rows from both CSV endpoints dynamically and preserve unknown JSON fields cleanly so adding new labels requires zero structural rewrites.

> [!NOTE]
> **Hosting, Persistent Volume & Cloudflare Tunnel (`scoring.milivojevic.tech`)**:
> - Because SQLite stores its database file (`data/scoring.db`) on disk, deploying on a **VPS / homelab / Docker host with Docker Compose + mounted volume** is required. Ephemeral PaaS containers without persistent storage would wipe SQLite on redeploy.
> - Traffic will be routed through a **Cloudflare Tunnel (`cloudflared`)** to **`https://scoring.milivojevic.tech`**. Cloudflare terminates TLS at the edge and forwards traffic over the outbound tunnel directly to the Go server (`http://app:8080`), so no public ports `80`/`443` or reverse proxy (like Caddy/Nginx) are required on the host.

---

## System Architecture

### High-Level Architecture

```mermaid
flowchart LR
    Browser["Browser (HTMX + Tailwind + SSE)"]
    CF["Cloudflare Edge (TLS + DNS: scoring.milivojevic.tech)"]
    Tunnel["cloudflared (Outbound Tunnel Sidecar)"]
    
    subgraph GoBinary["Single Go Binary (scoring-scraper)"]
        Router["chi Router + CF-Aware RealIP & Auth/Session Middleware"]
        Handlers["HTTP & SSE Handlers + templ Views"]
        Queue["Per-User FIFO Job Queue & Scheduler"]
        Engine["Concurrent Scraper Engine (Worker Pool)"]
        Parser["Input Parser (CSV / XLSX / Paste)"]
        Analytics["Derived Analytics Engine (YoY / CAGR / Avg)"]
        Exporter["Excel Exporter (excelize)"]
        Mailer["SMTP HTML Emailer"]
        Repo["SQLite Repository (WAL Mode)"]
    end
    
    SQLite[("data/scoring.db + data/files")]
    ScoringRS["scoring.rs (HTTP/HTTPS)"]
    SMTP["SMTP Server (Gmail / Custom)"]

    Browser <-->|"HTTPS + SSE"| CF
    CF <-->|"Encrypted Tunnel"| Tunnel
    Tunnel <-->|"HTTP + SSE (:8080)"| Router
    Router --> Handlers
    Handlers --> Parser
    Handlers --> Queue
    Handlers --> Repo
    Handlers --> Exporter
    Queue --> Engine
    Engine <-->|"Keep-Alive + Rate Limiter + Auto Re-Login"| ScoringRS
    Engine --> Repo
    Engine --> Analytics
    Analytics --> Exporter
    Queue --> Mailer
    Mailer --> SMTP
    Repo <--> SQLite
```

### Job Lifecycle State Machine

```mermaid
stateDiagram-v2
    [*] --> queued: Job submitted (added to user FIFO queue)
    queued --> running: User slot free & worker picks up
    queued --> cancelled: User cancels before start
    running --> paused: User pauses (in-flight items finish)
    paused --> running: User resumes
    running --> cancelled: User cancels (partial results saved)
    paused --> cancelled: User cancels while paused
    running --> interrupted: Server shutdown/crash detected on startup
    paused --> interrupted: Server shutdown/crash detected on startup
    interrupted --> queued: User clicks Resume from Checkpoint
    running --> completed: All companies processed + Excel built + Email sent
    running --> failed: Fatal error (e.g. invalid credentials / unrecoverable)
    completed --> queued: User clicks Retry Failed Only (new linked pass or in-place retry)
```

### Per-Company Parallel Scraping Pipeline

```mermaid
sequenceDiagram
    participant W as Worker Goroutine
    participant C as SQLite Cache
    participant RL as Rate Limiter
    participant S as scoring.rs Client

    W->>C: Lookup(MB, currency)
    alt Cache Hit & Not Expired & !ForceFresh
        C-->>W: Return cached financials + ownership
    else Cache Miss or ForceFresh
        W->>RL: Wait()
        W->>S: POST /Korisnik/PretragaAjax (MB or Naziv)
        Note over S: Auto re-login if redirected to /Pristup/UlogujSe
        S-->>W: Company Link + Internal ID
        par Parallel Endpoint Fetches (errgroup)
            W->>S: GET /FinansijskiPodaci/skraceni/{slug}?format=csv1ep&sifraKursa={code}
        and If Kompletni Metrics Selected
            W->>S: GET /FinansijskiPodaciKompletni2021/{slug}?format=csv1ep&sifraKursa={code}
        and If Ownership / Network Selected
            W->>S: GET /Firma/PodaciZaPaukovuMrezuFirme?id={internal_id}
        end
        S-->>W: Merged Financial Table + Ownership/Network JSON
        W->>C: Upsert(MB, currency, financials, ownership, timestamps)
    end
    W-->>W: Persist job_item result + publish SSE progress event
```

---

## Technology Stack & Go Dependencies

| Concern | Choice | Rationale |
|---|---|---|
| **Language** | Go 1.24+ | Fast compilation, native goroutines, `go:embed`, stdlib `log/slog`, enhanced `net/http` routing |
| **HTTP Router & Middleware** | `github.com/go-chi/chi/v5` | Idiomatic, lightweight, composable middlewares (recovery, request ID, logging, compression, timeouts) |
| **HTML Templating** | `github.com/a-h/templ` | Compile-time type-safe Go HTML components, zero runtime reflection overhead, great HTMX ergonomics |
| **Frontend Interactivity** | HTMX 2.x + Alpine.js (lightweight local state for metric search/tags/theme) + Tailwind CSS v4 (standalone CLI build) | Zero Node runtime in prod; all static CSS/JS embedded via `go:embed` |
| **Real-time Updates** | Native Server-Sent Events (`text/event-stream`) + HTMX `hx-ext="sse"` | Push-based live progress, ETA, activity log, and live partial table rows (replaces 2s polling) |
| **Database** | `modernc.org/sqlite` (pure Go, zero CGO) + `database/sql` | Single binary cross-compilation, WAL mode + `busy_timeout=5000`, transactional state & cache |
| **Migrations** | Embedded SQL migrations (`github.com/pressly/goose/v3` or lightweight custom versioned migrator) | Automatic schema upgrades on binary startup |
| **Excel Read/Write** | `github.com/xuri/excelize/v2` | Industry-standard pure-Go `.xlsx` reader & styled writer (typed numbers, formulas, frozen panes, auto-filters) |
| **HTML Parsing** | `golang.org/x/net/html` or `github.com/PuerkitoBio/goquery` | Clean, fast extraction of company links & search results from `PretragaAjax` HTML |
| **Charset Decoding** | `golang.org/x/text/encoding` (`charmap`, `unicode`) | Native decoding of UTF-8 (with BOM strip), Windows-1252, Windows-1250 (Serbian Latin!), ISO-8859-1, UTF-16 |
| **Rate Limiting & Concurrency** | `golang.org/x/time/rate` + `golang.org/x/sync/errgroup` | Polite per-job/per-user token-bucket rate limiting + structured parallel fetches |
| **Email (SMTP)** | `github.com/wneessen/go-mail` | Modern Go SMTP client supporting STARTTLS, TLS, HTML+plain multipart, and Excel attachments |
| **Security / Crypto** | Go stdlib `crypto/aes`, `crypto/cipher` (AES-256-GCM), `crypto/rand`, `crypto/sha256` | Encrypted HTTP-only session cookies; credentials never persisted to SQLite |
| **Ingress / Tunneling** | Cloudflare Tunnel (`cloudflare/cloudflared`) | Exposes `scoring.milivojevic.tech` over encrypted outbound tunnel with zero open host ports |
| **Testing** | Go `testing`, `net/http/httptest`, `github.com/stretchr/testify` | Fast deterministic tests against a fake `scoring.rs` HTTP server |

---

## SQLite Database Schema

Enabled pragmas on every connection:
- `PRAGMA journal_mode = WAL;`
- `PRAGMA synchronous = NORMAL;`
- `PRAGMA foreign_keys = ON;`
- `PRAGMA busy_timeout = 5000;`

```mermaid
erDiagram
    jobs ||--o{ job_items : contains
    jobs {
        text id PK
        text owner_username
        text delivery_emails_json
        text status
        text source_filename
        text source_type
        text currency
        text selected_years_json
        text selected_categories_json
        boolean enrich_original
        boolean include_derived
        boolean force_fresh
        text email_settings_json
        text original_headers_json
        int total_rows
        int unique_companies
        int processed_count
        int success_count
        int failed_count
        int no_data_count
        int cache_hit_count
        text error_message
        text result_xlsx_path
        datetime created_at
        datetime started_at
        datetime completed_at
        datetime updated_at
    }
    job_items {
        int id PK
        text job_id FK
        int row_index
        text mb
        text naziv
        text primary_identifier
        text identifier_type
        text original_row_json
        text status
        text company_url
        text internal_id
        text resolved_name
        text financials_json
        text ownership_json
        text network_json
        text error_message
        text warnings_json
        boolean from_cache
        int duration_ms
        datetime processed_at
    }
    company_cache {
        text mb PK
        text currency PK
        text internal_id
        text company_url
        text resolved_name
        text skraceni_json
        text kompletni_json
        text ownership_json
        text network_json
        datetime financials_fetched_at
        datetime ownership_fetched_at
        datetime updated_at
    }
    user_presets {
        text id PK
        text owner_username
        text name
        text currency
        text years_json
        text categories_json
        boolean enrich_original
        boolean include_derived
        datetime created_at
        datetime updated_at
    }
```

> [!TIP]
> Notice how **no password column exists anywhere in SQLite**. `owner_username` (the user's `scoring.rs` username, normalized lowercase) scopes job history, presets, and ownership checks. Active/queued jobs receive credentials via an in-memory credential broker tied to the request's decrypted session cookie and drop them from memory as soon as the job finishes or is cancelled.

---

## Proposed Repository Structure & Component Design

```text
scoring-scraper/
├── cmd/
│   └── server/
│       └── main.go                  # Entrypoint, config loading, graceful shutdown, crash recovery
├── internal/
│   ├── config/
│   │   └── config.go                # Typed env config (port, secrets, SMTP, TTLs, concurrency, BASE_URL)
│   ├── crypto/
│   │   └── session.go               # AES-256-GCM cookie sealing/unsealing, CSRF token helper
│   ├── domain/
│   │   ├── catalog.go               # 60+ scoring.rs metrics metadata (Serbian key, EN tooltip, group, source)
│   │   ├── company.go               # CompanyInput, FinancialTable, Ownership, NetworkData, DerivedMetrics
│   │   ├── job.go                   # Job, JobItem, JobStatus, JobConfig, EmailSettings, ProgressEvent
│   │   └── preset.go                # Built-in & user-saved presets
│   ├── store/
│   │   ├── sqlite.go                # DB init, WAL pragmas, embedded SQL migration runner
│   │   ├── migrations/
│   │   │   └── 001_initial.sql
│   │   ├── jobs_repo.go             # CRUD, pagination, interrupt recovery, retry-failed selection
│   │   ├── cache_repo.go            # Shared company cache (independent financial/ownership TTLs)
│   │   ├── presets_repo.go          # Per-user custom presets CRUD
│   │   └── cleanup.go               # Background retention janitor (jobs, exports, stale temp uploads)
│   ├── input/
│   │   ├── cleaner.go               # Excel-quoted value cleaner (="00006666" -> 00006666), MB normalizer
│   │   ├── decoder.go               # Encoding auto-detection (UTF-8 BOM, UTF-8, Win1250, Win1252, UTF-16)
│   │   ├── csv_parser.go            # sep= hint support, delimiter detection (, ; \t), header detection
│   │   ├── xlsx_parser.go           # Multi-sheet .xlsx parsing via excelize
│   │   ├── paste_parser.go          # Direct paste parser (newlines, commas, semicolons, tabs)
│   │   └── validator.go             # Unified preview (first 5 rows), dedup stats, column overrides
│   ├── scraper/
│   │   ├── client.go                # Per-session HTTP client, cookie jar, keep-alive, login & auto re-login
│   │   ├── search.go                # /Korisnik/PretragaAjax HTML parsing + smart MB/Naziv matching
│   │   ├── financials.go            # skraceni & kompletni2021 CSV parsing + Serbian number parser
│   │   ├── network.go               # /Firma/PodaciZaPaukovuMrezuFirme JSON parsing (owners/directors/related)
│   │   └── scraper_test.go          # Full httptest mock server tests
│   ├── analytics/
│   │   └── derived.go               # YoY Growth %, Revenue/EBITDA CAGR, Multi-Year Averages, Anomaly flags
│   ├── export/
│   │   ├── excel.go                 # Styled multi-sheet excelize builder (typed numbers, enrich, summary)
│   │   └── number_format.go         # Serbian numeric string ("160.536,00", "-5,4%") -> float64 + format hint
│   ├── email/
│   │   ├── mailer.go                # go-mail SMTP sender with HTML + plain text fallback + attachment
│   │   └── templates.go             # Clean HTML email templates (success, failure, cancellation)
│   ├── worker/
│   │   ├── hub.go                   # SSE event broker (pub/sub per job_id for live dashboards)
│   │   ├── manager.go               # Per-user FIFO queue, pause/resume/cancel channels, worker pool
│   │   └── runner.go                # Executes single job: dedup, parallel company workers, checkpointing
│   └── web/
│       ├── router.go                # chi router, static embed, middleware chain, route registration
│       ├── middleware.go            # Session extraction, AuthRequired, CSRF, CF-Connecting-IP / RealIP, logging
│       ├── handlers_auth.go         # Login (live scoring.rs verify), Logout, Session check
│       ├── handlers_upload.go       # Upload CSV/XLSX/Paste, preview, column remap, ETA calc, start job
│       ├── handlers_jobs.go         # Job dashboard, SSE stream, pause/resume/cancel/retry-failed/clone
│       ├── handlers_explorer.go     # In-browser results explorer (search/sort/filter/year switcher)
│       ├── handlers_lookup.go       # Single-Company Quick Lookup
│       ├── handlers_presets.go      # Save/load/delete custom presets
│       ├── handlers_download.go     # Excel download (full & partial), example CSV download
│       ├── assets/                  # Embedded static assets (htmx, alpine, compiled tailwind.css)
│       └── views/                   # templ components (.templ -> _templ.go)
│           ├── layout.templ         # Base shell, navbar, Light/Dark toggle, toast container
│           ├── login.templ
│           ├── workspace.templ      # Upload / Paste / Quick Lookup tabs
│           ├── configure.templ      # Validation preview, column map, years, categories+tooltips, presets, ETA
│           ├── job_dashboard.templ  # Live SSE progress, controls, activity feed, inline explorer
│           ├── job_history.templ    # All jobs list, filters, actions (download, clone, retry failed)
│           ├── explorer.templ       # Searchable/sortable results table partial
│           └── lookup.templ         # Single-company instant financial & ownership card
├── deploy/
│   ├── Dockerfile                   # Multi-stage: Tailwind + templ + Go build -> minimal alpine/distroless
│   └── docker-compose.yml           # App + cloudflared tunnel sidecar + named persistent volume
├── Makefile                         # dev (air/watch), templ, tailwind, test, lint, build, docker
├── .env.example
└── go.mod
```

---

## Detailed Component Specifications

### 1. Security, Session Management & Cloudflare Tunnel Ingress (`internal/crypto`, `internal/web/middleware.go`)

- **Session Payload**: JSON struct `{Username, Password, Email, IssuedAt, ExpiresAt}` encrypted with **AES-256-GCM** using a 32-byte key derived from `SESSION_SECRET` (validated on startup; refuses to start in production if missing/weak).
- **Cookie Flags**: `HttpOnly: true`, `Secure: true` (when `APP_ENV=production`, including behind Cloudflare Tunnel since `scoring.milivojevic.tech` serves HTTPS at the edge), `SameSite: Lax`, `Path: /`.
  - "Remember me" unchecked → session cookie (expires when browser closes, max 24h).
  - "Remember me" checked → 30-day persistent encrypted cookie.
- **Cloudflare Tunnel Proxy Awareness**:
  - `BASE_URL=https://scoring.milivojevic.tech` used for links in HTML notification emails and absolute URL references.
  - Middleware extracts client IP from `CF-Connecting-IP` (falling back to `X-Forwarded-For` / `RemoteAddr`) and respects `X-Forwarded-Proto: https` when `TRUST_PROXY=true`.
  - `chi` `middleware.Compress` explicitly skips `text/event-stream` (or SSE handler flushes directly) and sets `Cache-Control: no-cache`, `X-Accel-Buffering: no`, plus a 15–20s SSE heartbeat comment (`: keepalive\n\n`) so Cloudflare edge connections never time out during slow scrapes.
- **Zero-Disk Credential Guarantee**:
  - Passwords are **never** written to SQLite, logs (`slog` redaction), or browser `localStorage`/`sessionStorage`.
  - When a user submits a job (or resumes an `interrupted` job), the handler passes decrypted credentials directly into the `worker.Manager` in-memory credential store keyed by `job_id`.
  - As soon as a job reaches a terminal state (`completed`, `failed`, `cancelled`), its credentials are wiped from memory immediately.
- **Authorization**: Every `/jobs/{id}`, `/api/jobs/{id}/*`, `/presets/*`, and `/download/{id}` route verifies `job.OwnerUsername == session.Username`, returning `403 Forbidden` otherwise.
- **CSRF Protection**: Double-submit or synchronizer token middleware on all state-changing `POST`/`DELETE` routes (HTMX automatically attaches `X-CSRF-Token` via `<meta>` tag), with `TrustedOrigins` configured for `https://scoring.milivojevic.tech`.

---

### 2. Scraping Engine & `scoring.rs` Protocol Contract (`internal/scraper`)

Every quirk discovered in the existing codebase is preserved and hardened:

| Quirk / Endpoint | Existing Python Behavior | Rewritten Go Behavior |
|---|---|---|
| **Base URL** | Hardcoded `http://www.scoring.rs` (comment noted SSL issues) | Configurable `SCORING_BASE_URL` (defaults to `http://www.scoring.rs`), custom `http.Transport` with keep-alive pooling & optional `SCORING_INSECURE_TLS` if HTTPS is tested |
| **Login** | `GET /Pristup/UlogujSe` then `POST` (`UserName`, `Password`, `RememberMe=false`); checks redirect & `"Logovanje je bilo neuspešno"` / `"kraj rada"` | Same exact handshake with per-client `cookiejar.Jar`; exposes `IsSessionExpired(resp)` detector to trigger **automatic transparent re-login** (mutex-protected per job so 3 workers don't stampede login) |
| **Search** | `POST /Korisnik/PretragaAjax` (`query`, `page=1`, `sort=0`, `modal=false`); blindly picks first `<a href>` | Parses all result links via `goquery`; when searching by MB or Naziv, validates href points to `/Firma/...` (ignoring navigation/pagination links), extracts `internal_id` via trailing `_{digits}`, and records resolved company name |
| **Financials (`skraceni`)** | `GET /Firma/FinansijskiPodaci/skraceni/{slug}?format=csv1ep&sifraKursa=978` (EUR hardcoded) | Dynamic `sifraKursa` (`EUR=978`, `RSD=941`, `USD=840`); strips quotes, splits `\r\n`/`\n`, reads years from row index 3 (with defensive fallback scan if header shifts), parses **all** metric rows into `map[metric]map[year]RawAndNumericValue` |
| **Financials (`kompletni2021`)** | Only fetched when `"Neto dug / EBITDA"` selected; only reads that single row | Fetched in **parallel** with `skraceni` whenever `"Neto dug / EBITDA"` OR any `kompletni2021`-exclusive metric is selected; parses **all** rows dynamically and overrides `"Neto dug / EBITDA"` with the accurate `kompletni2021` value |
| **Ownership & Network** | `GET /Firma/PodaciZaPaukovuMrezuFirme?id={internal_id}` with `X-Requested-With: XMLHttpRequest` + `Referer`; reads `vlasnici[]` (`VlasnikOsoba.Ime` or `PravnoLice`, `Procenat`) | Fetched in **parallel** with financials; extracts structured owners (`Name`, `EntityType: Person|Company`, `Percent`), plus **directors/representatives** and **related/subsidiary companies** from the same JSON payload (zero extra HTTP calls!) |
| **Resilience** | None (single attempt, sequential) | Per-request timeout (20s), exponential backoff retry (up to 3 attempts on network/5xx/429), adaptive token-bucket rate limiter (slows down automatically on HTTP 429/503), clean `context.Context` cancellation |

#### Metric Catalog (`internal/domain/catalog.go`)
- Centralized Go registry of all 60 `skraceni` metrics + `Neto dug / EBITDA` (sourced from `kompletni2021`) + `Ownership` + newly exposed `kompletni2021` lines + `Directors / Representatives` + `Related Entities`.
- Each metric entry carries:
  - `Key` (exact Serbian label from `scoring.rs`, e.g., `"Poslovni prihodi"`)
  - `EnglishName` & `Tooltip` (e.g., `"Operating Revenue — Total revenue from core business operations"`)
  - `Group` (`Balance Sheet`, `Income Statement`, `Cash Flow`, `Ratios & Credit`, `Ownership & Governance`, `Kompletni 2021`)
  - `Source` (`skraceni`, `kompletni2021`, `network`)
  - `ValueFormat` (`currency`, `percent`, `ratio`, `integer`, `text`) — drives exact Excel number formatting!

---

### 3. Worker Pool, Per-User FIFO Queue & Crash Recovery (`internal/worker`)

- **Per-User FIFO Queue**:
  - `Manager` tracks active job per `owner_username`.
  - When a user submits job #2 while job #1 is `running`, job #2 is persisted as `queued` in SQLite (with its in-memory credentials held safely in `Manager`).
  - As soon as job #1 finishes/cancels/fails, `Manager` automatically dequeues the oldest `queued` job for that user.
- **Within-Job Execution**:
  - **Deduplication**: Before dispatching workers, rows sharing the same normalized `MB` (or `Naziv` if no MB) are grouped so each unique company is scraped **once**, and results map back to all matching input rows.
  - **Worker Pool**: Default `3` concurrent workers per job (configurable via `SCRAPER_WORKERS_PER_JOB`, capped globally by `SCRAPER_MAX_GLOBAL_WORKERS` to protect server resources).
  - **Pause / Resume / Cancel**: Handled via `sync.Cond` / channel gate + `context.CancelFunc` — zero `sleep(1)` polling loops and zero file locks!
  - **Checkpointing**: Every completed `job_item` is committed to SQLite immediately. On pause, cancel, or crash, zero finished work is ever lost.
- **Startup Crash Recovery**:
  - On server boot, `store.MarkInterruptedJobs()` transitions any jobs left in `running`, `paused`, or `queued` to `interrupted`.
  - On the Job History or Job Dashboard page, `interrupted` jobs show a **"Resume from Checkpoint (X/Y done)"** button that re-queues only the remaining `pending` `job_items` using the user's active encrypted session cookie.
- **Retry Failed Only**:
  - On any `completed` or `cancelled` job with `failed_count > 0`, a **"Retry Failed (N companies)"** button resets only failed `job_items` back to `pending`, re-runs them with `force_fresh=true`, regenerates the Excel workbook with all merged results, and sends an updated notification if enabled.
- **Live SSE Streaming (`internal/worker/hub.go`)**:
  - Emits typed SSE events (`progress`, `item_done`, `log`, `status`) to any connected browser tabs watching `/jobs/{id}/events`.
  - Tracks true rolling speed (excluding paused time) and accurate live ETA on the server so refreshing the page never resets speed/ETA calculations!

---

### 4. Multi-Format Input Pipeline (`internal/input`)

1. **Supported Input Modes** (tabs on the main workspace):
   - **File Upload (`.csv`, `.xlsx`)**: Drag-and-drop or file picker (configurable max size, e.g., 25 MB).
   - **Direct Paste**: Textarea where users paste MB numbers (or `MB, Naziv` pairs) separated by newlines, commas, semicolons, or tabs.
   - **Single-Company Quick Lookup**: Instant search input (MB or company name + currency selector) that queries cache/live `scoring.rs` and renders an immediate financial summary + ownership + network card with a 1-click "Export Single Company Excel" button.
2. **CSV / Excel Handling**:
   - Charset auto-detection: strips UTF-8 BOM, tries strict UTF-8 → Windows-1250 (Serbian Latin `čćžšđ`) → Windows-1252 → ISO-8859-1 → UTF-16.
   - Respects `sep=,` / `sep=;` Excel hint line (as found in `Pretraga_8.7.2025._12_09.csv`).
   - Cleans Excel-quoted numbers (`="00006666"`, `="""00006666"""`) preserving leading zeros on 8-digit Serbian MB numbers!
   - For `.xlsx`: lists sheet names (defaults to first non-empty sheet, lets user switch sheet if needed).
3. **Interactive Validation Preview**:
   - Displays total rows, valid rows, invalid rows, **duplicate count** (and how many unique companies will actually be scraped), detected encoding/separator, and a **first-5-rows preview table**.
   - Auto-detects `MB` (`mb`, `matični`, `maticni`) and `Naziv` (`naziv`, `ime`, `name`) columns, AND lets the user override the column mapping via dropdowns if their file uses custom headers.
   - Preserves all original columns in `original_row_json` so **Enrich Original File** mode can append scraped data right next to PIB, Opština, Sifra delatnosti, etc.

---

### 5. Derived Analytical Metrics & Rich Excel Export (`internal/analytics`, `internal/export`)

#### Derived Analytical Metrics (Optional Toggle, On by Default When 2+ Years Selected)
Computed cleanly in Go from parsed numeric series across selected years (sorted ascending):
- **YoY Growth %** for key volume metrics (`Poslovni prihodi`, `EBITDA`, `Neto rezultat`, `Broj zaposlenih`) for each consecutive selected year pair.
- **Multi-Year CAGR %** (Compound Annual Growth Rate: $(\text{End} / \text{Start})^{1/n} - 1$) across the selected span when start & end values are positive.
- **Multi-Year Averages** (Average Revenue, Average EBITDA, Average EBITDA Margin %, Average Employees).
- **Financial Health / Anomaly Flags** (e.g., `Negative Equity`, `Loss Making (Latest Year)`, `Zero Employees`, `Revenue Drop >30% YoY`).

#### Excel Workbook Structure (`excelize`)
1. **`Summary & Errors` Sheet (First Tab)**:
   - Job metadata block (Job ID, Currency, Years, Generated At, Cache Hits vs Live Fetches).
   - Counts: Total Rows, Unique Companies, Succeeded, No Financial Data, Failed.
   - Dedicated **Failed / No-Data Companies** table (MB, Naziv, Error Reason) for easy auditing.
2. **`Analytics` Sheet (When Derived Metrics Enabled & 2+ Years Selected)**:
   - One row per company: `MB`, `Naziv`, optional enriched original columns, Revenue CAGR %, EBITDA CAGR %, Avg Revenue, Avg EBITDA, Avg EBITDA Margin %, Latest YoY Growth %, Anomaly Flags, Ownership summary.
3. **Per-Year Sheets (`2024`, `2023`, ... — One Sheet per Selected Year)**:
   - Columns: `MB` (formatted as text so leading zeros like `00006666` never disappear!), `Naziv`, *(optional Enriched Original Columns)*, Selected Financial Categories (ordered logically by statement group, not arbitrary alphabetical!), `Ownership`, `Directors`, `Related Entities`, `Status`, `Errors/Warnings`.
   - **True Typed Cells**: Serbian-formatted numbers (`160.536,00` or `53457,00` or `12,4%`) are parsed into real Excel `float64`/`int64` values with appropriate number formats (`#,##0.00`, `0.0%`, `#,##0`) so users can immediately run `SUM`, `AVERAGE`, sorting, and charts in Excel!
   - **Polish**: Styled header row, **frozen top row + MB/Naziv columns**, **AutoFilter enabled** on every data sheet, smart auto-fitted column widths (capped sensibly, text-wrapped for Ownership/Notes).
4. **On-Demand Generation**:
   - Final `.xlsx` is written on job completion (and partial `.xlsx` on cancellation) AND can be regenerated at any time from SQLite `job_items` (e.g., after *Retry Failed Only*).

---

### 6. UI Pages & User Flows (`internal/web/views`)

All pages share a cohesive Tailwind CSS design system with **Light & Dark theme toggle** (persisted in cookie/preference, respects `prefers-color-scheme`) and a top navigation bar: **New Scrape** | **Quick Lookup** | **Job History** | **User Badge + Logout**.

1. **Login Page (`/login`)**:
   - `scoring.rs` Username, Password, Delivery Email, Remember Me checkbox.
   - Live credential validation against `scoring.rs` with clear inline error feedback (no browser `alert()` popups).
2. **New Scrape Workspace (`/`)**:
   - Step 1: Upload CSV / Upload `.xlsx` / Paste MBs (tabs) + Download Example CSV link.
   - Step 2 (HTMX swap on upload/paste):
     - Validation summary card + 5-row preview + column mapping dropdowns.
     - **Preset Bar**: Built-in presets (`Key Metrics`, `M&A Screening`, `Basic`, `Financial Statements`, `Performance Ratios`, `All`) + **User's Saved Presets** + **"Save Current as Preset"** modal.
     - **Year Picker**: Dynamic `2005`–`currentYear-1`, Last 3/5/10/20 presets.
     - **Currency Selector**: `EUR` / `RSD` / `USD`.
     - **Categorized Metric Picker**: Grouped accordion/tabs with instant search, selected removable tags, and **English hover tooltips** on every Serbian metric name.
     - **Options Panel**: Enrich Original File toggle, Derived Analytical Metrics toggle, Force Fresh (bypass cache) toggle.
     - **Email Notification Panel** (finally exposed in UI!): Enable/disable checkbox, editable recipient email(s) (comma-separated, pre-filled from session), checkboxes for Success / Failure / Cancellation.
     - **Dynamic ETA Banner**: Accounts for unique companies, selected endpoints (`skraceni`, `kompletni2021`, `network`), estimated cache hits (queried live against SQLite!), and worker concurrency!
3. **Live Job Dashboard (`/jobs/{id}`)**:
   - Connected to `/jobs/{id}/events` via SSE: zero-flicker live progress bar, live speed (`companies/min` & `sec/co`), server-computed ETA, cache-hit badge, currently processing companies (shows all active workers!), live activity feed.
   - Controls: Pause / Resume / Cancel / Download Excel (Full or Partial) / Retry Failed Only / Clone Job.
   - **Embedded In-Browser Results Explorer Tab**: Switch between *Live Activity* and *Results Table* (searchable by MB/Naziv, filterable by Status `All | Success | No Data | Failed`, year selector dropdown, sortable columns — works both while scraping and after completion!).
4. **Job History Dashboard (`/history`)**:
   - Table of all jobs for the authenticated user (queued, running, paused, interrupted, completed, failed, cancelled).
   - Quick actions per row: Open Dashboard, Download Excel, Retry Failed, Clone Config, Resume (if interrupted), Delete.
5. **Single-Company Quick Lookup (`/lookup`)**:
   - Search by MB or company name + pick currency → displays company overview, multi-year financial table (toggle between `skraceni` & `kompletni2021`), Ownership breakdown, Directors, Related Entities, and 1-click `.xlsx` download.

---

## Phased Implementation Roadmap

### Phase 1: Repository Bootstrap, Config, SQLite & Security Foundation
- Initialize Go module (`go mod init`), `Makefile`, `.env.example`, `internal/config` (with `slog` JSON/text logging and `BASE_URL=https://scoring.milivojevic.tech`).
- Implement SQLite setup (`modernc.org/sqlite`, WAL mode) + `001_initial.sql` migrations + `jobs_repo`, `cache_repo`, `presets_repo`.
- Implement AES-256-GCM encrypted HTTP-only session cookie manager (`internal/crypto`) and `chi` router + auth/CSRF/Cloudflare-RealIP middleware.
- Verify: `go test ./internal/crypto/... ./internal/store/...`

### Phase 2: `scoring.rs` Scraper Client & Deeper Data Extraction
- Port & harden `ScoringClient` (`login`, auto re-login, `search`, `skraceni`, `kompletni2021`, `network/ownership`) with `errgroup` parallel fetches, rate limiting, and retries.
- Capture/validate exact `kompletni2021` & `PodaciZaPaukovuMrezuFirme` schemas to complete `internal/domain/catalog.go` (Serbian keys + English tooltips + formats).
- Build comprehensive `httptest` mock `scoring.rs` server covering login failures, expired sessions mid-scrape, missing financial data, `PravnoLice` vs `VlasnikOsoba`, and 429 backoff.
- Verify: `go test -race ./internal/scraper/...`

### Phase 3: Multi-Format Input Pipeline, Analytics & Rich Excel Exporter
- Implement encoding detector, `="00006666"` cleaner, CSV parser (`sep=` hint, multi-delimiter), `.xlsx` parser, direct paste parser, deduplicator, and validator.
- Implement Serbian number parser (`internal/export/number_format.go`) and derived metrics engine (`internal/analytics`: YoY, CAGR, averages, anomaly flags).
- Implement styled multi-sheet `excelize` exporter (`Summary & Errors`, `Analytics`, per-year sheets, Enrich Original File mode, typed cells, frozen panes, auto-filters).
- Verify: `go test ./internal/input/... ./internal/analytics/... ./internal/export/...` (including fixture test with `Pretraga_8.7.2025._12_09.csv`).

### Phase 4: Worker Manager, Per-User FIFO Queue, SSE Hub & SMTP Mailer
- Implement `worker.Manager` (per-user FIFO queue, bounded worker pool, pause/resume/cancel, in-memory credential lifecycle, checkpointing, startup `interrupted` recovery, *Retry Failed Only*).
- Implement `worker.Hub` (SSE pub/sub broker + server-side rolling ETA + keepalive heartbeats for Cloudflare Tunnel).
- Implement `email.Mailer` (`go-mail`) with clean HTML + plain-text templates, multi-recipient support, and Excel attachments.
- Verify: `go test -race ./internal/worker/... ./internal/email/...`

### Phase 5: Frontend (`templ` + HTMX + Tailwind CSS v4 + SSE)
- Set up Tailwind v4 build + `templ generate` + `go:embed` static asset pipeline.
- Build Base Layout (Light/Dark theme), Login, New Scrape Workspace (CSV/XLSX/Paste + Preview + Column Remap + Presets + Tooltips + Email Options + Cache-Aware ETA), Live Job Dashboard (SSE), In-Browser Results Explorer, Job History Dashboard, and Single-Company Quick Lookup.

### Phase 6: Deployment Packaging, Cloudflare Tunnel, Cleanup Janitor & End-to-End Polish
- Add background retention janitor (`internal/store/cleanup.go`, configurable `RETENTION_DAYS=30`).
- Add `/healthz` endpoint and graceful `SIGINT`/`SIGTERM` shutdown (cleanly marks active jobs `interrupted` before exiting).
- Author multi-stage `Dockerfile`, `docker-compose.yml` (Go app + `cloudflared` tunnel sidecar configured via `CLOUDFLARE_TUNNEL_TOKEN` routing `scoring.milivojevic.tech` → `http://app:8080` + persistent volume), `.env.example`, and comprehensive `README.md`.

---

## Verification Plan

### Automated Tests
Every component will be verified with Go's standard test runner and race detector:
```bash
# Run all unit & integration tests with race detector enabled
go test -race -v ./...

# Verify templ generation & static compilation
templ generate && go build -o bin/scoring-scraper ./cmd/server

# Verify zero-CGO static Linux binary builds cleanly
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/server
```
Key automated test suites to include:
1. **Mock `scoring.rs` Integration Suite (`internal/scraper`)**: Tests login success/failure, mid-job session expiry & transparent re-login, parallel endpoint fetches, `Neto dug / EBITDA` override from `kompletni2021`, ownership/directors/related JSON parsing, and HTTP 429 retry/backoff.
2. **Input Parsing Suite (`internal/input`)**: Tests real `Pretraga_8.7.2025._12_09.csv` fixture (`sep=,`, `="00006666"`), Windows-1250 Serbian characters (`čćžšđ`), `.xlsx` upload, direct paste, deduplication, and column remapping.
3. **Excel & Analytics Suite (`internal/export`, `internal/analytics`)**: Opens generated `.xlsx` back with `excelize` to assert true numeric cell types (not strings), preserved leading zeros on `MB`, YoY/CAGR math accuracy, Enrich Original columns, and Summary sheet counts.
4. **Queue & Crash Recovery Suite (`internal/worker`, `internal/store`)**: Tests per-user FIFO queueing, pause/resume/cancel with partial results, simulated restart marking `running` → `interrupted` → checkpoint resume, and *Retry Failed Only* merging.
5. **Security Suite (`internal/crypto`, `internal/web`)**: Verifies AES-256-GCM tampering rejection, cross-user 403 isolation on job/download/preset routes, CSRF enforcement (`TrustedOrigins` for `scoring.milivojevic.tech`), and verifies zero passwords appear in SQLite tables or HTTP responses.

### Manual Verification
1. **Auth & Session Flow**: Log in via `https://scoring.milivojevic.tech` with valid `scoring.rs` credentials, inspect browser DevTools (`localStorage`/`sessionStorage` empty, `HttpOnly` + `Secure` encrypted session cookie set), inspect `scoring.db` to confirm no plaintext passwords exist.
2. **Full Scrape E2E**: Upload `Pretraga_8.7.2025._12_09.csv` (and an `.xlsx` copy + pasted MBs), test EUR/RSD/USD selection, toggle Enrich + Derived Metrics + custom preset save, watch live SSE progress over Cloudflare Tunnel & live In-Browser Results Explorer, test Pause → Resume → Cancel (partial download) → Retry Failed Only.
3. **Cache & Speed Test**: Re-run an overlapping company list and verify instant cache hits (and verify "Force fresh" bypasses cache).
4. **Excel Inspection**: Open exported `.xlsx` in Excel / LibreOffice Calc to verify numeric sorting/SUM formulas work out-of-the-box, `MB` leading zeros are intact, headers are frozen with AutoFilter, and HTML notification email arrives with the attachment.
5. **Docker + Cloudflare Tunnel Smoke Test**: Run `docker compose up --build`, confirm `cloudflared` connects and routes `https://scoring.milivojevic.tech/healthz` (`200 OK`), and restart the app container mid-job to verify `interrupted` recovery + 1-click resume.
