package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EnqueueSplitLayer writes the layer request process event and its outbox
// delivery row inside the active batch transaction.
func (t *pgSplitTx) EnqueueSplitLayer(ctx context.Context, job SplitLayerJob) *Error {
	if t == nil || t.tx == nil {
		return ErrInternal()
	}
	if !ValidUUID(job.BatchID) || !ValidUUID(job.TenantID) || !validSplitKind(job.Step) || job.Attempt < 1 ||
		!ValidUUID(job.AttemptID) || !ValidUUID(job.AgentID) || !ValidUUID(job.Actor) {
		return ErrInternal()
	}
	if err := ValidateSplitLayerJobBinding(job); err != nil {
		return err
	}
	job.Executor = splitExecutorOrDefault(job.Executor)
	if job.ID == "" {
		job.ID = uuid.NewString()
	}
	if !ValidUUID(job.ID) {
		return ErrInternal()
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	at := job.CreatedAt.UTC()
	nextAt := at
	if job.NotBefore.After(nextAt) {
		nextAt = job.NotBefore.UTC()
	}
	stream := SplitLayerStreamPrefix + job.BatchID
	lockKey := job.TenantID + "|" + SplitLayerEventSource + "|" + stream
	if _, err := t.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return ErrInternal()
	}
	var seq int64
	if err := t.tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event
		WHERE tenant_id = $1::uuid AND source = $2::text AND stream = $3::text`,
		job.TenantID, SplitLayerEventSource, stream).Scan(&seq); err != nil {
		return ErrInternal()
	}
	payloadJSON, err := json.Marshal(job)
	if err != nil {
		return ErrInternal()
	}
	actorJSON, err := json.Marshal(map[string]any{"type": "user", "id": job.Actor})
	if err != nil {
		return ErrInternal()
	}
	refs := map[string]any{
		"batch_id":   job.BatchID,
		"step":       job.Step,
		"attempt":    job.Attempt,
		"attempt_id": job.AttemptID,
		"agent_id":   job.AgentID,
	}
	if job.Executor == SplitExecutorExternal {
		refs["executor"] = job.Executor
		refs["profile_id"] = job.ProfileID
		refs["generation"] = job.Generation
		refs["call_id"] = job.CallID
	}
	refsJSON, err := json.Marshal(refs)
	if err != nil {
		return ErrInternal()
	}
	_, err = t.tx.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload, trace_id
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, $11::text, $12::jsonb, $13::text, $14::jsonb, $8::timestamptz, $15::jsonb, $16::text
	)`,
		job.ID, job.TenantID, job.ScopeKind, nullableScopeUUID(job.WorkspaceID), nullableScopeUUID(job.ProjectID), job.ScopeKey,
		job.Actor, at, stream, seq, SplitLayerEventRequested, actorJSON, SplitLayerEventSource, refsJSON, payloadJSON, TraceIDFromContext(ctx))
	if err != nil {
		return splitMapPGError(err)
	}
	_, err = t.tx.Exec(ctx, `INSERT INTO collab.outbox (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		event_id, destination, attempt, next_at, lease, status
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::text, 0, $10::timestamptz, NULL, 'pending'
	)`,
		job.TenantID, job.ScopeKind, nullableScopeUUID(job.WorkspaceID), nullableScopeUUID(job.ProjectID), job.ScopeKey,
		job.Actor, at, job.ID, SplitLayerJobDestination(job.Executor), nextAt)
	if err != nil {
		return splitMapPGError(err)
	}
	return nil
}

// PGSplitLayerQueue delivers split layer jobs through collab.outbox using
// lease-based claiming with fencing through the outbox attempt counter. One
// queue instance owns exactly one destination so local daemon jobs and
// external worker jobs never claim each other's rows.
type PGSplitLayerQueue struct {
	db PGExecutor
}

func NewPGSplitLayerQueue(db PGExecutor) *PGSplitLayerQueue {
	return &PGSplitLayerQueue{db: bindTxDB(db)}
}

// NewPGSplitExternalLayerQueue returns the dedicated external outbox consumer
// queue bound to the split.external.generate destination.
func NewPGSplitExternalLayerQueue(db PGExecutor) *PGSplitLayerQueue {
	return &PGSplitLayerQueue{db: bindTxDB(db)}
}

// ClaimSplitLayers leases due split.generate outbox rows and returns their
// event payloads. Rows are leased with SKIP LOCKED so parallel consumers do
// not process one job twice.
func (q *PGSplitLayerQueue) ClaimSplitLayers(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]SplitLayerJob, *Error) {
	return q.claimForDestination(ctx, SplitGenerateOutboxDestination, now, lease, limit)
}

func (q *PGSplitLayerQueue) claimForDestination(ctx context.Context, destination string, now time.Time, lease time.Duration, limit int) ([]SplitLayerJob, *Error) {
	if q == nil || q.db == nil {
		return nil, ErrInternal()
	}
	if limit <= 0 {
		limit = 10
	}
	if lease <= 0 {
		lease = time.Minute
	}
	rows, err := q.db.Query(ctx, `
		WITH next AS (
			SELECT o.id
			FROM collab.outbox o
			WHERE o.destination = $1
			  AND ((o.status = 'pending' AND o.next_at <= $2)
			    OR (o.status = 'leased' AND o.lease IS NOT NULL AND o.lease <= $2))
			ORDER BY o.next_at ASC, o.id ASC
			LIMIT $3
			FOR UPDATE SKIP LOCKED
		)
		UPDATE collab.outbox o
		SET status = 'leased', lease = $4, attempt = o.attempt + 1, updated_at = $2, rev = o.rev + 1
		FROM next, collab.event e
		WHERE o.id = next.id AND e.id = o.event_id
		RETURNING o.id::text, o.attempt, e.payload
	`, destination, now.UTC(), limit, now.Add(lease).UTC())
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]SplitLayerJob, 0)
	for rows.Next() {
		var (
			jobID      string
			tries      int
			payloadRaw []byte
		)
		if serr := rows.Scan(&jobID, &tries, &payloadRaw); serr != nil {
			return nil, ErrInternal()
		}
		var job SplitLayerJob
		if uerr := json.Unmarshal(payloadRaw, &job); uerr != nil {
			return nil, ErrInternal()
		}
		job.ID = jobID
		job.QueueStatus = "leased"
		job.QueueTries = tries
		out = append(out, job)
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

// CompleteSplitLayer marks a claimed layer job delivered. The outbox attempt
// counter is the lease version: an update only succeeds while the row is still
// leased by the same claim, so a stalled consumer cannot overwrite a newer
// lease.
func (q *PGSplitLayerQueue) CompleteSplitLayer(ctx context.Context, jobID string, leaseVersion int) *Error {
	return q.completeForDestination(ctx, SplitGenerateOutboxDestination, jobID, leaseVersion)
}

func (q *PGSplitLayerQueue) completeForDestination(ctx context.Context, destination, jobID string, leaseVersion int) *Error {
	if q == nil || q.db == nil || !ValidUUID(jobID) {
		return ErrNotFound()
	}
	tag, err := q.db.Exec(ctx, `UPDATE collab.outbox
		SET status = 'sent', lease = NULL, updated_at = now(), rev = rev + 1
		WHERE id = $1::uuid AND destination = $2 AND status = 'leased' AND attempt = $3`,
		jobID, destination, leaseVersion)
	if err != nil {
		return ErrInternal()
	}
	if tag.RowsAffected() != 1 {
		return ErrRevConflict("split layer lease is stale")
	}
	return nil
}

// FailSplitLayer releases a claimed layer job for retry at retryAt, or marks it
// dead when retryAt is zero. The update is fenced by the outbox attempt
// counter so only the current lease holder can change the row.
func (q *PGSplitLayerQueue) FailSplitLayer(ctx context.Context, jobID, _ string, retryAt time.Time, leaseVersion int) *Error {
	return q.failForDestination(ctx, SplitGenerateOutboxDestination, jobID, retryAt, leaseVersion)
}

func (q *PGSplitLayerQueue) failForDestination(ctx context.Context, destination, jobID string, retryAt time.Time, leaseVersion int) *Error {
	if q == nil || q.db == nil || !ValidUUID(jobID) {
		return ErrNotFound()
	}
	var tag interface{ RowsAffected() int64 }
	var err error
	if retryAt.IsZero() {
		tag, err = q.db.Exec(ctx, `UPDATE collab.outbox
			SET status = 'dead', lease = NULL, updated_at = now(), rev = rev + 1
			WHERE id = $1::uuid AND destination = $2 AND status = 'leased' AND attempt = $3`,
			jobID, destination, leaseVersion)
	} else {
		tag, err = q.db.Exec(ctx, `UPDATE collab.outbox
			SET status = 'pending', lease = NULL, next_at = $4, updated_at = now(), rev = rev + 1
			WHERE id = $1::uuid AND destination = $2 AND status = 'leased' AND attempt = $3`,
			jobID, destination, leaseVersion, retryAt.UTC())
	}
	if err != nil {
		return ErrInternal()
	}
	if tag == nil || tag.RowsAffected() != 1 {
		return ErrRevConflict("split layer lease is stale")
	}
	return nil
}

// GetSplitLayerJob returns the latest durable job written for one layer
// attempt so transient failures can retry with the same restricted input.
func (q *PGSplitLayerQueue) GetSplitLayerJob(ctx context.Context, tenantID, batchID, step string, attempt int) (SplitLayerJob, bool, *Error) {
	return q.getForExecutor(ctx, SplitExecutorLocal, tenantID, batchID, step, attempt)
}

func (q *PGSplitLayerQueue) getForExecutor(ctx context.Context, executor, tenantID, batchID, step string, attempt int) (SplitLayerJob, bool, *Error) {
	if q == nil || q.db == nil || !ValidUUID(tenantID) || !ValidUUID(batchID) {
		return SplitLayerJob{}, false, ErrInternal()
	}
	var payloadRaw []byte
	err := q.db.QueryRow(ctx, `
		SELECT payload FROM collab.event
		WHERE tenant_id = $1::uuid AND source = $2 AND stream = $3 AND type = $4
		  AND payload->>'step' = $5 AND (payload->>'attempt')::int = $6
		  AND COALESCE(payload->>'executor', 'local') = $7
		ORDER BY seq DESC LIMIT 1
	`, tenantID, SplitLayerEventSource, SplitLayerStreamPrefix+batchID, SplitLayerEventRequested, step, attempt, executor).Scan(&payloadRaw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SplitLayerJob{}, false, nil
		}
		return SplitLayerJob{}, false, ErrInternal()
	}
	var job SplitLayerJob
	if uerr := json.Unmarshal(payloadRaw, &job); uerr != nil {
		return SplitLayerJob{}, false, ErrInternal()
	}
	return job, true, nil
}

// ClaimSplitExternalLayers leases due split.external.generate outbox rows.
func (q *PGSplitLayerQueue) ClaimSplitExternalLayers(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]SplitLayerJob, *Error) {
	return q.claimForDestination(ctx, SplitExternalGenerateOutboxDestination, now, lease, limit)
}

// CompleteSplitExternalLayer marks a claimed external job delivered.
func (q *PGSplitLayerQueue) CompleteSplitExternalLayer(ctx context.Context, jobID string, leaseVersion int) *Error {
	return q.completeForDestination(ctx, SplitExternalGenerateOutboxDestination, jobID, leaseVersion)
}

// FailSplitExternalLayer marks an external job failed or schedules a retry.
func (q *PGSplitLayerQueue) FailSplitExternalLayer(ctx context.Context, jobID, _ string, retryAt time.Time, leaseVersion int) *Error {
	return q.failForDestination(ctx, SplitExternalGenerateOutboxDestination, jobID, retryAt, leaseVersion)
}

// GetSplitExternalLayerJob returns the latest durable external job written for
// one layer attempt.
func (q *PGSplitLayerQueue) GetSplitExternalLayerJob(ctx context.Context, tenantID, batchID, step string, attempt int) (SplitLayerJob, bool, *Error) {
	return q.getForExecutor(ctx, SplitExecutorExternal, tenantID, batchID, step, attempt)
}

// ListExpiredSplitAttempts lists active local attempts of generating batches
// whose deadline has passed.
func (s *PGSplitBatchStore) ListExpiredSplitAttempts(ctx context.Context, now time.Time, limit int) ([]SplitAttemptRef, *Error) {
	return s.listExpiredSplitAttemptsForExecutor(ctx, SplitExecutorLocal, now, limit)
}

// ListExpiredExternalSplitAttempts lists active external attempts of
// generating batches whose deadline has passed.
func (s *PGSplitBatchStore) ListExpiredExternalSplitAttempts(ctx context.Context, now time.Time, limit int) ([]SplitAttemptRef, *Error) {
	return s.listExpiredSplitAttemptsForExecutor(ctx, SplitExecutorExternal, now, limit)
}

func (s *PGSplitBatchStore) listExpiredSplitAttemptsForExecutor(ctx context.Context, executor string, now time.Time, limit int) ([]SplitAttemptRef, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `
		SELECT b.tenant_id::text, b.id::text, a.step, a.attempt, a.id::text,
		       COALESCE(a.task_id::text, ''), COALESCE(a.run_id::text, ''),
		       COALESCE(a.call_id::text, ''), COALESCE(a.profile_id, ''), a.generation, a.deadline
		FROM collab.split_attempt a
		JOIN collab.split_batch b ON b.tenant_id = a.tenant_id AND b.id = a.batch_id
		WHERE b.status = 'generating'
		  AND a.executor = $3::text
		  AND a.status IN ('pending', 'running')
		  AND a.deadline <= $1
		ORDER BY a.deadline ASC, b.id ASC, a.step ASC, a.attempt ASC
		LIMIT $2
	`, now.UTC(), limit, executor)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]SplitAttemptRef, 0)
	for rows.Next() {
		var ref SplitAttemptRef
		if serr := rows.Scan(&ref.TenantID, &ref.BatchID, &ref.Step, &ref.Attempt, &ref.AttemptID, &ref.TaskID, &ref.RunID,
			&ref.CallID, &ref.ProfileID, &ref.Generation, &ref.Deadline); serr != nil {
			return nil, ErrInternal()
		}
		out = append(out, ref)
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

var (
	_ SplitLayerQueue                   = (*PGSplitLayerQueue)(nil)
	_ SplitExternalLayerQueue           = (*PGSplitLayerQueue)(nil)
	_ SplitExpiredAttemptSource         = (*PGSplitBatchStore)(nil)
	_ SplitExpiredExternalAttemptSource = (*PGSplitBatchStore)(nil)
)
