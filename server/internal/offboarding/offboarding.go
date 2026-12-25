// Package offboarding implements the immediate-revocation convergence workflow:
// removing a tenant member revokes their access, cancels their work, pauses
// their personal agents and puts their shared agents into pending-transfer.
package offboarding

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Stats summarizes the convergence actions taken.
type Stats struct {
	WorkspacesRemoved     int `json:"workspaces_removed"`
	ProjectMembersRemoved int `json:"project_members_removed"`
	TasksStopped          int `json:"tasks_stopped"`
	TokensRevoked         int `json:"tokens_revoked"`
	PersonalAgentsPaused  int `json:"personal_agents_paused"`
	SharedAgentsPaused    int `json:"shared_agents_paused"`
	TransfersCreated      int `json:"transfers_created"`
	// WorkspaceIDs are the tenant workspaces the member belonged to; handlers
	// use them to close realtime connections after commit.
	WorkspaceIDs []string `json:"-"`
}

// RemoveTenantMember revokes all access the user has within tenantID. The
// caller must have locked the tenant row and verified the last-admin invariant.
// All state changes run inside tx; the caller bumps epochs/realtime separately.
func RemoveTenantMember(ctx context.Context, tx pgx.Tx, tenantID, userID string) (Stats, error) {
	var st Stats
	// 1. Mark membership left/removed (caller passes status via UpdateMembership
	// separately); here revoke workspace access.
	wsRows, wsErr := tx.Query(ctx, `
		SELECT w.id::text FROM member m JOIN workspace w ON w.id=m.workspace_id
		WHERE w.tenant_id=$1::uuid AND m.user_id=$2::uuid
	`, tenantID, userID)
	if wsErr == nil {
		for wsRows.Next() {
			var id string
			if wsRows.Scan(&id) == nil {
				st.WorkspaceIDs = append(st.WorkspaceIDs, id)
			}
		}
		wsRows.Close()
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM member m USING workspace w
		WHERE m.workspace_id = w.id AND w.tenant_id=$1::uuid AND m.user_id=$2::uuid
	`, tenantID, userID)
	if err != nil {
		return st, err
	}
	st.WorkspacesRemoved = int(tag.RowsAffected())

	// 2. Cascade project membership in this tenant's workspaces.
	tag, err = tx.Exec(ctx, `
		DELETE FROM project_member pm USING workspace w
		WHERE pm.workspace_id = w.id AND w.tenant_id=$1::uuid AND pm.user_id=$2::uuid
	`, tenantID, userID)
	if err != nil {
		return st, err
	}
	st.ProjectMembersRemoved = int(tag.RowsAffected())

	// 3. Cancel all not-yet-running tasks initiated by the user in this tenant,
	// including scheduled/deferred rows and those parked waiting for a local
	// directory. Recording failure_reason/stopped_reason makes the stop
	// auditable and prevents a later daemon claim from silently cancelling it.
	tag, err = tx.Exec(ctx, `
		UPDATE agent_task_queue q SET status='cancelled', stopped_reason='member_removed',
			completed_at=COALESCE(completed_at, now()), error=COALESCE(error, 'stopped: member removed'),
			failure_reason=COALESCE(failure_reason, 'member_removed'),
			cancelled_by_type=COALESCE(cancelled_by_type, 'system'),
			prepare_lease_expires_at=NULL
		WHERE q.status IN ('queued','dispatched','deferred','waiting_local_directory')
		  AND q.agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
		  AND (q.initiator_user_id=$2::uuid OR q.originator_user_id=$2::uuid OR q.accountable_user_id=$2::uuid)
	`, tenantID, userID)
	if err != nil {
		return st, err
	}
	st.TasksStopped = int(tag.RowsAffected())
	// Mark running tasks touched by this user so the next protected call stops.
	tag, err = tx.Exec(ctx, `
		UPDATE agent_task_queue q SET stopped_reason='member_removed'
		WHERE q.status IN ('running','claimed')
		  AND q.agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
		  AND (q.initiator_user_id=$2::uuid OR q.originator_user_id=$2::uuid OR q.accountable_user_id=$2::uuid)
	`, tenantID, userID)
	if err == nil {
		st.TasksStopped += int(tag.RowsAffected())
	}

	// 4. Revoke task tokens bound to this user or their tasks in the tenant.
	tag, err = tx.Exec(ctx, `
		UPDATE task_token SET revoked_at=now()
		WHERE revoked_at IS NULL AND (
			tenant_id=$1::uuid
			OR agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
		) AND user_id=$2::uuid
	`, tenantID, userID)
	if err != nil {
		return st, err
	}
	st.TokensRevoked = int(tag.RowsAffected())

	// 5. Personal agents of the user in this tenant are suspended (not archived).
	tag, err = tx.Exec(ctx, `
		UPDATE agent SET lifecycle_status='suspended', paused_at=now(), pause_reason='member_removed', updated_at=now()
		WHERE tenant_id=$1::uuid AND scope_type='personal' AND (scope_id=$2::uuid OR manager_user_id=$2::uuid)
		  AND lifecycle_status <> 'archived'
	`, tenantID, userID)
	if err != nil {
		return st, err
	}
	st.PersonalAgentsPaused = int(tag.RowsAffected())

	// 6. Shared agents managed by the user pause pending transfer and get an
	// open transfer proposal for the scope manager to assign.
	rows, err := tx.Query(ctx, `
		UPDATE agent SET lifecycle_status='paused_pending_transfer', paused_at=now(), pause_reason='manager_left', updated_at=now()
		WHERE tenant_id=$1::uuid AND scope_type IN ('tenant','workspace','project') AND manager_user_id=$2::uuid
		  AND lifecycle_status NOT IN ('archived','paused_pending_transfer')
		RETURNING id::text, scope_type, scope_id::text
	`, tenantID, userID)
	if err != nil {
		return st, err
	}
	type pausedAgent struct{ id, scopeType, scopeID string }
	var paused []pausedAgent
	for rows.Next() {
		var a pausedAgent
		if err := rows.Scan(&a.id, &a.scopeType, &a.scopeID); err != nil {
			rows.Close()
			return st, err
		}
		paused = append(paused, a)
	}
	rows.Close()
	st.SharedAgentsPaused = len(paused)
	for _, a := range paused {
		_, err := tx.Exec(ctx, `
			INSERT INTO agent_transfer (tenant_id, agent_id, from_user_id, to_user_id, requested_by, reason, status)
			VALUES ($1::uuid, $2::uuid, $3::uuid, NULL, $3::uuid, 'manager_left', 'pending')
			ON CONFLICT DO NOTHING
		`, tenantID, a.id, userID)
		if err == nil {
			st.TransfersCreated++
		}
	}

	// 7. Invalidate cached memberships in Redis happens after commit via the
	// caller; the epoch bump makes every token request re-check.
	return st, nil
}
