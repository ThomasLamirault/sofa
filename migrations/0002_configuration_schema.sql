CREATE TABLE IF NOT EXISTS skill_libraries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    label TEXT NOT NULL DEFAULT '',
    path TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS agent_profiles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    runner_type TEXT NOT NULL DEFAULT 'pi',
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    base_url TEXT NOT NULL DEFAULT '',
    api_key_secret_name TEXT NOT NULL DEFAULT '',
    thinking_level TEXT NOT NULL DEFAULT '',
    token_budget INT NOT NULL DEFAULT 0,
    system_prompt TEXT NOT NULL DEFAULT '',
    selected_skills JSONB NOT NULL DEFAULT '[]'::jsonb,
    allowed_secrets JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS deploy_targets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    target_type TEXT NOT NULL,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    instructions TEXT NOT NULL DEFAULT '',
    require_confirmation BOOLEAN NOT NULL DEFAULT true,
    allowed_secrets JSONB NOT NULL DEFAULT '[]'::jsonb,
    default_repository TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE columns
    ADD COLUMN IF NOT EXISTS agent_profile_id UUID REFERENCES agent_profiles(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS stage_prompt TEXT NOT NULL DEFAULT '';
