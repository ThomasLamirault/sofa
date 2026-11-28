ALTER TABLE tickets
    ADD COLUMN IF NOT EXISTS deploy_target_id UUID REFERENCES deploy_targets(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS branch_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS pr_url TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS test_metrics JSONB;

CREATE TABLE IF NOT EXISTS ticket_artifacts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket_id UUID NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
    stage_run_id UUID NOT NULL REFERENCES stage_runs(id) ON DELETE CASCADE,
    stage_key TEXT NOT NULL,
    kind TEXT NOT NULL,
    file_path TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_ticket_artifacts_ticket ON ticket_artifacts (ticket_id, created_at DESC);
