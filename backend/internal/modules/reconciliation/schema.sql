CREATE TABLE IF NOT EXISTS reconciliation_settings (
    workspace_id text PRIMARY KEY REFERENCES admin_accounts(id) ON DELETE CASCADE,
    user_id text NOT NULL,
    settings jsonb NOT NULL,
    next_run_at timestamptz NOT NULL DEFAULT now(),
    last_run_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    requested boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS reconciliation_accounts (
    workspace_id text NOT NULL REFERENCES admin_accounts(id) ON DELETE CASCADE,
    account_id text NOT NULL,
    name text NOT NULL,
    endpoint text NOT NULL DEFAULT '',
    eligible boolean NOT NULL DEFAULT false,
    group_names text NOT NULL DEFAULT '',
    multiplier numeric(30,12) NOT NULL DEFAULT 1,
    site_id text NOT NULL DEFAULT '',
    key_id text NOT NULL DEFAULT '',
    key_name text NOT NULL DEFAULT '',
    binding_state text NOT NULL DEFAULT 'unbound',
    binding_note text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(workspace_id,account_id)
);
-- Transit-only preference, preserved across client inventory updates.
ALTER TABLE reconciliation_accounts ADD COLUMN IF NOT EXISTS summary_excluded boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS reconciliation_sources (
    workspace_id text NOT NULL REFERENCES admin_accounts(id) ON DELETE CASCADE,
    source_id text NOT NULL,
    side text NOT NULL CHECK(side IN ('client','upstream')),
    account_id text NOT NULL DEFAULT '',
    site_id text NOT NULL DEFAULT '',
    key_id text NOT NULL DEFAULT '',
    key_name text NOT NULL DEFAULT '',
    platform text NOT NULL,
    active boolean NOT NULL DEFAULT true,
    PRIMARY KEY(workspace_id,source_id)
);
CREATE TABLE IF NOT EXISTS reconciliation_progress (
    workspace_id text NOT NULL,
    source_id text NOT NULL,
    day date NOT NULL,
    next_page integer NOT NULL DEFAULT 1,
    page_size integer NOT NULL DEFAULT 100,
    window_start bigint NOT NULL DEFAULT 0,
    window_end bigint NOT NULL DEFAULT 0,
    completed_until timestamptz,
    complete boolean NOT NULL DEFAULT false,
    rows_read bigint NOT NULL DEFAULT 0,
    page_signature text NOT NULL DEFAULT '',
    last_attempt_at timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_full_scan_at timestamptz,
    error text NOT NULL DEFAULT '',
    PRIMARY KEY(workspace_id,source_id,day),
    FOREIGN KEY(workspace_id,source_id) REFERENCES reconciliation_sources(workspace_id,source_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS reconciliation_progress_due ON reconciliation_progress(workspace_id,next_attempt_at,day DESC);
CREATE TABLE IF NOT EXISTS reconciliation_records (
    workspace_id text NOT NULL,
    source_id text NOT NULL,
    record_id text NOT NULL,
    occurred_at timestamptz NOT NULL,
    day date NOT NULL,
    request_id text NOT NULL DEFAULT '',
    upstream_request_id text NOT NULL DEFAULT '',
    account_id text NOT NULL DEFAULT '',
    site_id text NOT NULL DEFAULT '',
    key_id text NOT NULL DEFAULT '',
    customer_id text NOT NULL DEFAULT '',
    customer_name text NOT NULL DEFAULT '',
    group_id text NOT NULL DEFAULT '',
    group_name text NOT NULL DEFAULT '',
    model text NOT NULL DEFAULT '',
    tier text NOT NULL DEFAULT 'standard',
    input_tokens bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    cache_tokens bigint NOT NULL DEFAULT 0,
    amount numeric(30,12),
    cost numeric(30,12),
    multiplier numeric(30,12),
    billing_type integer NOT NULL DEFAULT 0,
    event_type integer NOT NULL DEFAULT 2,
    PRIMARY KEY(workspace_id,source_id,record_id),
    FOREIGN KEY(workspace_id,source_id) REFERENCES reconciliation_sources(workspace_id,source_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS reconciliation_records_report ON reconciliation_records(workspace_id,day,account_id);
CREATE INDEX IF NOT EXISTS reconciliation_records_upstream ON reconciliation_records(workspace_id,site_id,key_id,request_id) WHERE request_id<>'';
CREATE TABLE IF NOT EXISTS reconciliation_runs (
    id bigserial PRIMARY KEY,
    workspace_id text NOT NULL REFERENCES admin_accounts(id) ON DELETE CASCADE,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    pages integer NOT NULL DEFAULT 0,
    rows_read bigint NOT NULL DEFAULT 0,
    status text NOT NULL DEFAULT 'running',
    error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS reconciliation_runs_workspace ON reconciliation_runs(workspace_id,started_at DESC);
CREATE TABLE IF NOT EXISTS reconciliation_daily_reports (
    workspace_id text NOT NULL REFERENCES admin_accounts(id) ON DELETE CASCADE,
    day date NOT NULL,
    report jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(workspace_id,day)
);

-- On-demand aggregate snapshots. No source usage logs are copied into these rows.
CREATE TABLE IF NOT EXISTS reconciliation_summary_queries (
 id bigserial PRIMARY KEY,
 workspace_id text NOT NULL REFERENCES admin_accounts(id) ON DELETE CASCADE,
 user_id text NOT NULL,
 start_day date NOT NULL,
 end_day date NOT NULL,
 account_id text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'queued',
 requested_at timestamptz NOT NULL DEFAULT now(),
 started_at timestamptz,
 finished_at timestamptz,
 completed integer NOT NULL DEFAULT 0,
 total integer NOT NULL DEFAULT 0,
 result jsonb NOT NULL DEFAULT '{"rows":[],"totals":{}}'::jsonb,
 error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS reconciliation_summary_workspace ON reconciliation_summary_queries(workspace_id,id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS reconciliation_summary_active ON reconciliation_summary_queries(workspace_id) WHERE status IN ('queued','running');
