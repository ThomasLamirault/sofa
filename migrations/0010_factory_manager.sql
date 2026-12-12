CREATE TABLE IF NOT EXISTS factory_manager_config (
    id TEXT PRIMARY KEY,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    agent_profile_id UUID REFERENCES agent_profiles(id) ON DELETE SET NULL,
    interval_seconds INT NOT NULL DEFAULT 1800,
    check_on_done BOOLEAN NOT NULL DEFAULT TRUE,
    system_prompt TEXT NOT NULL DEFAULT '',
    last_state_hash TEXT NOT NULL DEFAULT '',
    last_checked_at TIMESTAMPTZ,
    next_check_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO factory_manager_config (id, enabled, interval_seconds, check_on_done)
VALUES ('default', FALSE, 1800, TRUE)
ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS manager_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trigger TEXT NOT NULL,
    trigger_ticket_id UUID REFERENCES tickets(id) ON DELETE SET NULL,
    status TEXT NOT NULL DEFAULT 'running',
    state_hash TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    audit_report TEXT NOT NULL DEFAULT '',
    tokens_in INT NOT NULL DEFAULT 0,
    tokens_out INT NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_manager_runs_started_at ON manager_runs (started_at DESC);

CREATE TABLE IF NOT EXISTS manager_proposals (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    manager_run_id UUID REFERENCES manager_runs(id) ON DELETE SET NULL,
    kind TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    fingerprint TEXT NOT NULL,
    title TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    ticket_id UUID REFERENCES tickets(id) ON DELETE SET NULL,
    project_id UUID REFERENCES projects(id) ON DELETE SET NULL,
    repository TEXT NOT NULL DEFAULT '',
    branch_name TEXT NOT NULL DEFAULT '',
    worktree_path TEXT NOT NULL DEFAULT '',
    workflow_id TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_manager_proposals_status_created ON manager_proposals (status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_manager_proposals_fingerprint ON manager_proposals (fingerprint);
