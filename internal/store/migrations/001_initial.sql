CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    owner_username TEXT NOT NULL,
    delivery_emails_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL,
    source_filename TEXT NOT NULL DEFAULT '',
    source_type TEXT NOT NULL DEFAULT '',
    currency TEXT NOT NULL DEFAULT 'EUR',
    selected_years_json TEXT NOT NULL DEFAULT '[]',
    selected_categories_json TEXT NOT NULL DEFAULT '[]',
    enrich_original BOOLEAN NOT NULL DEFAULT 0,
    include_derived BOOLEAN NOT NULL DEFAULT 0,
    force_fresh BOOLEAN NOT NULL DEFAULT 0,
    email_settings_json TEXT NOT NULL DEFAULT '{}',
    original_headers_json TEXT NOT NULL DEFAULT '[]',
    total_rows INTEGER NOT NULL DEFAULT 0,
    unique_companies INTEGER NOT NULL DEFAULT 0,
    processed_count INTEGER NOT NULL DEFAULT 0,
    success_count INTEGER NOT NULL DEFAULT 0,
    failed_count INTEGER NOT NULL DEFAULT 0,
    no_data_count INTEGER NOT NULL DEFAULT 0,
    cache_hit_count INTEGER NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    result_xlsx_path TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    started_at DATETIME,
    completed_at DATETIME,
    updated_at DATETIME NOT NULL
);

CREATE TABLE job_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    row_index INTEGER NOT NULL,
    mb TEXT NOT NULL DEFAULT '',
    naziv TEXT NOT NULL DEFAULT '',
    primary_identifier TEXT NOT NULL DEFAULT '',
    identifier_type TEXT NOT NULL DEFAULT '',
    original_row_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL,
    company_url TEXT NOT NULL DEFAULT '',
    internal_id TEXT NOT NULL DEFAULT '',
    resolved_name TEXT NOT NULL DEFAULT '',
    financials_json TEXT NOT NULL DEFAULT '',
    ownership_json TEXT NOT NULL DEFAULT '',
    network_json TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    warnings_json TEXT NOT NULL DEFAULT '[]',
    from_cache BOOLEAN NOT NULL DEFAULT 0,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    processed_at DATETIME
);

CREATE TABLE company_cache (
    mb TEXT NOT NULL,
    currency TEXT NOT NULL,
    internal_id TEXT NOT NULL DEFAULT '',
    company_url TEXT NOT NULL DEFAULT '',
    resolved_name TEXT NOT NULL DEFAULT '',
    skraceni_json TEXT NOT NULL DEFAULT '',
    kompletni_json TEXT NOT NULL DEFAULT '',
    ownership_json TEXT NOT NULL DEFAULT '',
    network_json TEXT NOT NULL DEFAULT '',
    financials_fetched_at DATETIME,
    ownership_fetched_at DATETIME,
    updated_at DATETIME NOT NULL,
    PRIMARY KEY (mb, currency)
);

CREATE TABLE user_presets (
    id TEXT PRIMARY KEY,
    owner_username TEXT NOT NULL,
    name TEXT NOT NULL,
    currency TEXT NOT NULL DEFAULT 'EUR',
    years_json TEXT NOT NULL DEFAULT '[]',
    categories_json TEXT NOT NULL DEFAULT '[]',
    enrich_original BOOLEAN NOT NULL DEFAULT 0,
    include_derived BOOLEAN NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE INDEX idx_jobs_owner_created ON jobs(owner_username, created_at DESC);
CREATE INDEX idx_jobs_status ON jobs(status);
CREATE INDEX idx_job_items_job_row ON job_items(job_id, row_index);
CREATE INDEX idx_job_items_job_status ON job_items(job_id, status);
CREATE INDEX idx_user_presets_owner ON user_presets(owner_username);
