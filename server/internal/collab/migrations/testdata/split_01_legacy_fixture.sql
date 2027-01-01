-- Legacy-data fixture for the split_01 incremental migration acceptance.
-- Synthetic English data at the collab v01.0107 schema version. No split_*
-- rows are present: this fixture models existing manual requirement, epic,
-- solution, story, work_link and evidence data that the split_01 migration
-- must leave untouched across up/down/up.
BEGIN;

INSERT INTO collab.template (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    type, name, version, state,
    fields_json, states_json, edges_json, gates_json, acceptances_json
) VALUES (
    '11000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-01T08:00:00Z', '2026-12-01T08:00:00Z',
    'requirement', 'Default Requirement Template', 1, 'active',
    '[{"key":"title","type":"text","required":true},{"key":"description","type":"textarea"}]'::jsonb,
    '[{"code":"draft","name":"Draft"},{"code":"in_development","name":"In development"},{"code":"done","name":"Done"}]'::jsonb,
    '[{"from":"draft","to":"in_development","event":"start"}]'::jsonb,
    '[]'::jsonb,
    '[{"code":"AC-1","title":"Filtering works on every list view"}]'::jsonb
);

INSERT INTO collab.requirement (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    type, template_id, template_version, template_rev,
    title, owner, priority, values_json, roles_json, state
) VALUES (
    '20000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    5, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-01T08:05:00Z', '2026-12-02T09:30:00Z',
    'requirement', '11000000-0000-4000-8000-000000000001', 1, 1,
    'Project filtering requirement', '50000000-0000-4000-8000-000000000001', 'high',
    '{"description":"Let users narrow lists to one project","criteria":["Filtering works on every list view"],"custom":{"source":"manual"}}'::jsonb,
    '[{"role":"owner","user_id":"50000000-0000-4000-8000-000000000001"}]'::jsonb,
    'in_development'
);

INSERT INTO collab.baseline (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    requirement_id, no, state, title, snapshot, target, proof,
    acceptance_refs_json, confirmed_by, confirmed_at
) VALUES (
    '21000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-02T10:00:00Z', '2026-12-02T10:00:00Z',
    '20000000-0000-4000-8000-000000000001', 1, 'confirmed',
    'Project filtering baseline',
    '{"requirement_id":"20000000-0000-4000-8000-000000000001","title":"Project filtering requirement"}'::jsonb,
    'release', '{"reviewed_by":"50000000-0000-4000-8000-000000000001"}'::jsonb,
    '["AC-1"]'::jsonb,
    '50000000-0000-4000-8000-000000000001', '2026-12-02T10:05:00Z'
);

UPDATE collab.requirement
SET current_baseline = '21000000-0000-4000-8000-000000000001'
WHERE id = '20000000-0000-4000-8000-000000000001';

INSERT INTO collab.epic (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    code, title, state, baseline_id, requirement_id,
    owner_id, followers_json, progress
) VALUES
(
    '81000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-03T08:00:00Z', '2026-12-03T08:00:00Z',
    'EP-1', 'Project filtering', 'active',
    '21000000-0000-4000-8000-000000000001', '20000000-0000-4000-8000-000000000001',
    '50000000-0000-4000-8000-000000000001', '["50000000-0000-4000-8000-000000000002"]'::jsonb, 40
),
(
    '81000000-0000-4000-8000-000000000002',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-03T08:10:00Z', '2026-12-03T08:10:00Z',
    'EP-2', 'Saved project views', 'draft',
    '21000000-0000-4000-8000-000000000001', '20000000-0000-4000-8000-000000000001',
    '50000000-0000-4000-8000-000000000001', '[]'::jsonb, 0
);

INSERT INTO collab.solution (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    epic_id, type, no, tag, reason, active, activated_by, activated_at
) VALUES
(
    '60000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-03T09:00:00Z', '2026-12-04T09:00:00Z',
    '81000000-0000-4000-8000-000000000001', 'product', 'S1', 'approved',
    'Filter from the active project header', true,
    '50000000-0000-4000-8000-000000000001', '2026-12-04T09:00:00Z'
),
(
    '60000000-0000-4000-8000-000000000002',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-03T09:15:00Z', '2026-12-04T09:15:00Z',
    '81000000-0000-4000-8000-000000000001', 'tech', 'T1', 'approved',
    'Reuse the existing list query filter', true,
    '50000000-0000-4000-8000-000000000001', '2026-12-04T09:15:00Z'
),
(
    '60000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-03T09:30:00Z', '2026-12-03T09:30:00Z',
    '81000000-0000-4000-8000-000000000002', 'product', 'S1', 'draft',
    'Keep the current view in local preferences', false, NULL, NULL
);

INSERT INTO collab.story (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    epic_id, type, title, state, owner_type, owner_id,
    followers_json, solution_refs_json, baseline_id, progress,
    description, criteria_json, custom_json, state_linkage_json
) VALUES
(
    '82000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    2, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-04T10:00:00Z', '2026-12-05T10:00:00Z',
    '81000000-0000-4000-8000-000000000001', 'user_story', 'Filter by project', 'active',
    'user', '50000000-0000-4000-8000-000000000001',
    '["50000000-0000-4000-8000-000000000002"]'::jsonb,
    '["60000000-0000-4000-8000-000000000001","60000000-0000-4000-8000-000000000002"]'::jsonb,
    '21000000-0000-4000-8000-000000000001', 50,
    'Limit the list to the active project',
    '["Only records from the active project are returned"]'::jsonb,
    '{"source":"manual"}'::jsonb, '{}'::jsonb
),
(
    '82000000-0000-4000-8000-000000000002',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-04T10:20:00Z', '2026-12-04T10:20:00Z',
    '81000000-0000-4000-8000-000000000002', 'enabler_story', 'Cache the project list', 'draft',
    'agent', '30000000-0000-4000-8000-000000000001',
    '[]'::jsonb, '[]'::jsonb,
    '21000000-0000-4000-8000-000000000001', 0,
    'Reuse cached project membership between requests',
    '["Repeated requests reuse the cached project membership"]'::jsonb,
    '{}'::jsonb, '{}'::jsonb
);

INSERT INTO collab.work_link (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    story_id, issue_id, iteration_id, release_id, is_primary
) VALUES
(
    '83000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-05T11:00:00Z', '2026-12-05T11:00:00Z',
    '82000000-0000-4000-8000-000000000001', '84000000-0000-4000-8000-000000000001', NULL, NULL, true
),
(
    '83000000-0000-4000-8000-000000000002',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-05T11:10:00Z', '2026-12-05T11:10:00Z',
    '82000000-0000-4000-8000-000000000001', '84000000-0000-4000-8000-000000000002', NULL, NULL, false
),
(
    '83000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-05T11:20:00Z', '2026-12-05T11:20:00Z',
    '82000000-0000-4000-8000-000000000002', NULL, '85000000-0000-4000-8000-000000000001', NULL, false
);

INSERT INTO collab.evidence (
    id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
    rev, created_by, updated_by, created_at, updated_at,
    story_id, link_id, issue_id, run_id, pr_id, test_ref, delivery_note, dedupe_key
) VALUES
(
    '86000000-0000-4000-8000-000000000001',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-05T12:00:00Z', '2026-12-05T12:00:00Z',
    '82000000-0000-4000-8000-000000000001', '83000000-0000-4000-8000-000000000001',
    '84000000-0000-4000-8000-000000000001', NULL, NULL,
    'go test ./internal/collabv1', 'Manual link verified', 'manual-link-1'
),
(
    '86000000-0000-4000-8000-000000000002',
    '10000000-0000-4000-8000-000000000001', 'project',
    '10000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000003',
    '10000000-0000-4000-8000-000000000003',
    1, '50000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001',
    '2026-12-05T12:10:00Z', '2026-12-05T12:10:00Z',
    '82000000-0000-4000-8000-000000000002', '83000000-0000-4000-8000-000000000003',
    NULL, '70000000-0000-4000-8000-000000000002', NULL,
    'go test ./internal/collab', 'Run evidence recorded', 'run-evidence-2'
);

COMMIT;
