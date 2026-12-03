ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS transition_gates JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE tickets
    ADD COLUMN IF NOT EXISTS gate_needs_review BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS auto_reject_count INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS transition_decisions (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket_id    UUID NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
    stage_run_id UUID REFERENCES stage_runs(id) ON DELETE SET NULL,
    from_stage   TEXT NOT NULL,
    to_stage     TEXT NOT NULL,
    engine       TEXT NOT NULL,
    verdict      TEXT NOT NULL,
    confidence   DOUBLE PRECISION NOT NULL DEFAULT 0,
    reason       TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_transition_decisions_ticket
    ON transition_decisions(ticket_id, created_at DESC);
