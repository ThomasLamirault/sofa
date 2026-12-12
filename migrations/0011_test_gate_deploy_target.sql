-- Move legacy project defaults into the Test → Deploy transition gate. Preserve
-- any explicit target already configured on that gate and leave other gates intact.
UPDATE projects p
SET transition_gates = jsonb_set(
    COALESCE(p.transition_gates, '{}'::jsonb),
    '{test}',
    (
        CASE
            WHEN jsonb_typeof(p.transition_gates->'test') = 'object' THEN p.transition_gates->'test'
            ELSE '{}'::jsonb
        END
    ) || jsonb_build_object('deploy_target_id', p.default_deploy_target_id::text),
    true
)
WHERE p.default_deploy_target_id IS NOT NULL
  AND NULLIF(BTRIM(p.transition_gates #>> '{test,deploy_target_id}'), '') IS NULL;
