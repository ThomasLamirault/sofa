ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS deployment_config JSONB;

-- Preserve the existing project default as the project's new deployment source of truth.
UPDATE projects p
SET deployment_config = jsonb_build_object(
    'target_type', dt.target_type,
    'config', dt.config,
    'instructions', dt.instructions,
    'require_confirmation', dt.require_confirmation,
    'allowed_secrets', dt.allowed_secrets
)
FROM deploy_targets dt
WHERE p.default_deploy_target_id = dt.id
  AND p.deployment_config IS NULL;

-- Historical ticket-specific overrides can disagree with the project default. Keep the
-- rows intact and report these cases so an operator can review them during migration.
DO $$
DECLARE
    conflicting_projects INTEGER;
BEGIN
    SELECT count(*) INTO conflicting_projects
    FROM projects p
    WHERE EXISTS (
        SELECT 1
        FROM tickets t
        WHERE t.project_id = p.id
          AND t.deploy_target_id IS NOT NULL
          AND t.deploy_target_id IS DISTINCT FROM p.default_deploy_target_id
    );
    IF conflicting_projects > 0 THEN
        RAISE NOTICE 'SoFA migration: % project(s) have ticket deploy-target overrides that differ from their project default; legacy rows were preserved and not copied.', conflicting_projects;
    END IF;
END $$;
