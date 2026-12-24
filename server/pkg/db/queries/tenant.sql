-- name: GetUserAuthzEpoch :one
SELECT epoch FROM user_authz_epoch WHERE user_id = $1;

-- name: BumpUserAuthzEpoch :exec
INSERT INTO user_authz_epoch (user_id, epoch, updated_at) VALUES ($1, 2, now())
ON CONFLICT (user_id) DO UPDATE SET epoch = user_authz_epoch.epoch + 1, updated_at = now();

-- name: GetWorkspaceTenantContext :one
SELECT w.tenant_id,
       t.status AS tenant_status,
       COALESCE(tm.role, '') AS tenant_role,
       COALESCE(tm.status, '') AS membership_status,
       (COALESCE(tm.role, '') = 'guest' AND COALESCE(tm.status, '') = 'restricted')::bool AS restricted_guest
FROM workspace w
JOIN tenant t ON t.id = w.tenant_id
LEFT JOIN tenant_membership tm ON tm.tenant_id = w.tenant_id AND tm.user_id = $2
WHERE w.id = $1;

-- name: GetTenantByID :one
SELECT * FROM tenant WHERE id = $1;

-- name: ListWorkspacesForTenantMember :many
SELECT w.id, w.name, w.slug, w.description, w.settings,
       w.created_at, w.updated_at, w.context, w.repos,
       w.issue_prefix, w.issue_counter, w.avatar_url, w.attribution_fail_closed, m.pinned_at,
       m.role
FROM member m
JOIN workspace w ON w.id = m.workspace_id
WHERE m.user_id = $1 AND w.tenant_id = $2
  AND m.role IN ('owner', 'admin', 'member', 'guest')
ORDER BY m.pinned_at DESC NULLS LAST, w.created_at ASC;

-- name: ListTenantMembershipWorkspaceIDs :many
SELECT w.id
FROM workspace w
JOIN member m ON m.workspace_id = w.id AND m.user_id = $2
WHERE w.tenant_id = $1;

-- name: ListTenantProjectMemberUserIDs :many
SELECT user_id FROM project_member WHERE project_id = $1;

-- name: GetTenantProjectAccessInfo :one
SELECT id, workspace_id, visibility, legacy_access, COALESCE(lead_id::text, '') AS lead_id
FROM project WHERE id = $1;


-- name: InsertWorkspaceMemberIfMissing :exec
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO member (workspace_id, user_id, role)
SELECT sqlc.arg(workspace_id), sqlc.arg(user_id), sqlc.arg(role)
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = sqlc.arg(workspace_id) FOR KEY SHARE)
ON CONFLICT (workspace_id, user_id) DO NOTHING;

-- name: GetTenantStatusForWorkspace :one
SELECT COALESCE(t.status, '')::text
FROM workspace w
LEFT JOIN tenant t ON t.id = w.tenant_id
WHERE w.id = $1;

-- name: IsTenantMembershipActive :one
SELECT EXISTS(
  SELECT 1 FROM tenant_membership tm
  JOIN workspace w ON w.tenant_id = tm.tenant_id
  WHERE w.id = $1 AND tm.user_id = $2 AND tm.status = 'active'
);
