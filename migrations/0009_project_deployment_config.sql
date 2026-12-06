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
-- rows intact and report each affected project so an operator can review the migration.
DO $$
DECLARE
    conflicting_project RECORD;
BEGIN
    FOR conflicting_project IN
        SELECT DISTINCT p.id, p.name
        FROM projects p
        JOIN tickets t ON t.project_id = p.id
        WHERE t.deploy_target_id IS NOT NULL
          AND t.deploy_target_id IS DISTINCT FROM p.default_deploy_target_id
        ORDER BY p.name, p.id
    LOOP
        RAISE NOTICE 'SoFA migration: project % (%) has ticket deploy-target overrides that differ from its project default; legacy rows were preserved and not copied.',
            conflicting_project.name, conflicting_project.id;
    END LOOP;
END $$;
