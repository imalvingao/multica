package tenantgov

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// SuspendConvergence cancels queued work and revokes live task tokens for every
// agent in the tenant. Running tasks observe revoked tokens on their next
// protected call and stop. It returns the number of tasks cancelled or marked
// with stopped_reason tenant_suspended. The caller owns the transaction and
// must already hold the tenant row lock.
func SuspendConvergence(ctx context.Context, tx pgx.Tx, tenantID string) (int, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE agent_task_queue q SET status='cancelled', stopped_reason='tenant_suspended',
			completed_at=COALESCE(completed_at, now()), error=COALESCE(error, 'stopped: tenant suspended'),
			failure_reason=COALESCE(failure_reason, 'tenant_suspended'),
			cancelled_by_type=COALESCE(cancelled_by_type, 'system'),
			prepare_lease_expires_at=NULL
		WHERE q.status IN ('queued','dispatched','deferred','waiting_local_directory')
		  AND q.agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
	`, tenantID)
	if err != nil {
		return 0, err
	}
	stopped := int(tag.RowsAffected())
	running, err := tx.Exec(ctx, `
		UPDATE agent_task_queue q SET stopped_reason='tenant_suspended'
		WHERE q.status IN ('running','claimed')
		  AND q.agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
	`, tenantID)
	if err == nil {
		stopped += int(running.RowsAffected())
	}
	if _, err := tx.Exec(ctx, `
		UPDATE task_token SET revoked_at=now()
		WHERE revoked_at IS NULL AND (tenant_id=$1::uuid OR agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid))
	`, tenantID); err != nil {
		return 0, err
	}
	return stopped, nil
}
