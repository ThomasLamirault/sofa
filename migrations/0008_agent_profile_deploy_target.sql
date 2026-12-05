ALTER TABLE agent_profiles
    ADD COLUMN IF NOT EXISTS deploy_target_id UUID REFERENCES deploy_targets(id) ON DELETE SET NULL;
