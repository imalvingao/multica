package collabv1

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// PGSyncStore persists sync records and execution-side projections in the
// collab schema and backs the execution sync worker.
type PGSyncStore struct {
	db PeopleDB
}

// NewPGSyncStore creates a PostgreSQL-backed sync store.
func NewPGSyncStore(db PeopleDB) *PGSyncStore { return &PGSyncStore{db: bindTxDB(db)} }

const syncRecordSelectColumns = `sr.id::text, sr.tenant_id::text, sr.scope_kind, COALESCE(sr.workspace_id::text, ''), COALESCE(sr.project_id::text, ''), sr.scope_key::text, sr.rev, sr.created_by::text, sr.created_at, sr.updated_at,
	sr.event_id::text, sr.object_type, sr.object_id::text, sr.event_type, sr.source_version, sr.status, sr.attempt, sr.attempt_offset,
	COALESCE(sr.last_error, ''), COALESCE(sr.blocked_on::text, ''), COALESCE(sr.retry_reason, ''), COALESCE(sr.retried_by::text, ''),
	sr.retried_at, sr.scheduled_at, sr.last_attempt_at, sr.synced_at,
	COALESCE(e.payload->>'action', ''), COALESCE(e.payload->'master'->>'state', '')`

// syncRecordFrom joins the immutable event snapshot for the record's stable
// event_id so GET /sync can expose the event-time business action without
// reading current master data. Missing events leave the snapshot empty.
const syncRecordFrom = ` FROM collab.sync_record sr LEFT JOIN collab.event e ON e.id = sr.event_id AND e.tenant_id = sr.tenant_id`

const iterationProjectionSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev,
	name, goal, requirement_ids::text, start_at, end_at, state, source_version, source_updated_at, archived_at, sync_status,
	applied_source_version, applied_seq, observed_source_version, COALESCE(stale_reason, ''), COALESCE(pending_event_id::text, ''), local::text, updated_at`

const releaseProjectionSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev,
	number, name, kind, COALESCE(parent_id::text, ''), main_branch, target_branch, must_merge, content::text, state, published_at, closed_at,
	source_version, source_updated_at, archived_at, sync_status, applied_source_version, applied_seq, observed_source_version,
	COALESCE(stale_reason, ''), COALESCE(pending_event_id::text, ''), local::text, updated_at`

func scannedSharedScope(tenantID, scopeKind, workspaceID, projectID, scopeKey string) (shared.Scope, error) {
	tenant, err := parseScannedUUID(tenantID)
	if err != nil {
		return shared.Scope{}, err
	}
	ws, err := optionalScannedUUID(workspaceID)
	if err != nil {
		return shared.Scope{}, err
	}
	proj, err := optionalScannedUUID(projectID)
	if err != nil {
		return shared.Scope{}, err
	}
	key, err := parseScannedUUID(scopeKey)
	if err != nil {
		return shared.Scope{}, err
	}
	return shared.Scope{Kind: shared.ScopeKind(scopeKind), TenantID: tenant, WorkspaceID: ws, ProjectID: proj, ScopeKey: key}, nil
}

func scanSyncRecord(row rowScanner) (SyncRecord, error) {
	var (
		rec                                              SyncRecord
		id, tenant, scopeKind, ws, proj, sk, createdBy   string
		eventID, objectID, objectType, eventType, status string
		lastError, blockedOn, retryReason, retriedBy     string
		retriedAt, lastAttemptAt, syncedAt               pgtype.Timestamptz
		snapshotAction, snapshotState                    string
	)
	if err := row.Scan(
		&id, &tenant, &scopeKind, &ws, &proj, &sk, &rec.Rev, &createdBy, &rec.CreatedAt, &rec.UpdatedAt,
		&eventID, &objectType, &objectID, &eventType, &rec.SourceVersion, &status, &rec.Attempt, &rec.AttemptOffset,
		&lastError, &blockedOn, &retryReason, &retriedBy, &retriedAt, &rec.ScheduledAt, &lastAttemptAt, &syncedAt,
		&snapshotAction, &snapshotState,
	); err != nil {
		return SyncRecord{}, err
	}
	var err error
	if rec.ID, err = parseScannedUUID(id); err != nil {
		return SyncRecord{}, err
	}
	if rec.TenantID, err = parseScannedUUID(tenant); err != nil {
		return SyncRecord{}, err
	}
	if rec.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return SyncRecord{}, err
	}
	if rec.Scope, err = scannedSharedScope(tenant, scopeKind, ws, proj, sk); err != nil {
		return SyncRecord{}, err
	}
	if rec.EventID, err = parseScannedUUID(eventID); err != nil {
		return SyncRecord{}, err
	}
	if rec.ObjectID, err = parseScannedUUID(objectID); err != nil {
		return SyncRecord{}, err
	}
	if rec.BlockedOn, err = optionalScannedUUID(blockedOn); err != nil {
		return SyncRecord{}, err
	}
	if rec.RetriedBy, err = optionalScannedUUID(retriedBy); err != nil {
		return SyncRecord{}, err
	}
	rec.CreatedAt = rec.CreatedAt.UTC()
	rec.UpdatedAt = rec.UpdatedAt.UTC()
	rec.ScheduledAt = rec.ScheduledAt.UTC()
	rec.ObjectType = objectType
	rec.EventType = eventType
	rec.Status = status
	if lastError != "" {
		rec.LastError = cloneStringPtrValue(&lastError)
	}
	if retryReason != "" {
		rec.RetryReason = cloneStringPtrValue(&retryReason)
	}
	rec.RetriedAt = timePtrFromPG(retriedAt)
	rec.LastAttemptAt = timePtrFromPG(lastAttemptAt)
	rec.SyncedAt = timePtrFromPG(syncedAt)
	rec.SnapshotAction = snapshotAction
	rec.SnapshotState = snapshotState
	return rec, nil
}

func (s *PGSyncStore) GetSyncRecordByEvent(ctx context.Context, eventID uuid.UUID) (SyncRecord, *Error) {
	row := s.db.QueryRow(ctx, `SELECT `+syncRecordSelectColumns+syncRecordFrom+` WHERE sr.event_id = $1::uuid LIMIT 1`, uuidArg(eventID))
	rec, err := scanSyncRecord(row)
	if err != nil {
		return SyncRecord{}, mapPeoplePGError(err, nil)
	}
	return rec, nil
}

func (s *PGSyncStore) ListSyncRecords(ctx context.Context, filter SyncRecordFilter) ([]SyncRecord, *Error) {
	var q queryBuilder
	q.add("sr.tenant_id = $%d::uuid", uuidArg(filter.TenantID))
	q.add("sr.scope_kind = $%d", string(filter.Scope.Kind))
	q.add("sr.workspace_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.WorkspaceID))
	q.add("sr.project_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.ProjectID))
	q.add("sr.scope_key = $%d::uuid", uuidArg(filter.Scope.ScopeKey))
	if filter.Status != "" {
		q.add("sr.status = $%d", filter.Status)
	}
	if filter.ObjectType != "" {
		q.add("sr.object_type = $%d", filter.ObjectType)
	}
	if filter.ObjectID != nil {
		q.add("sr.object_id = $%d::uuid", uuidArg(*filter.ObjectID))
	}
	if filter.AfterID != "" {
		q.add("sr.id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + syncRecordSelectColumns + syncRecordFrom + q.where() + ` ORDER BY sr.id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]SyncRecord, 0)
	for rows.Next() {
		rec, scanErr := scanSyncRecord(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGSyncStore) RetrySyncEvent(ctx context.Context, input SyncRetryInput) (SyncRecord, *Error) {
	now := input.Now.UTC()
	var updated SyncRecord
	aerr := pgSyncWithTx(ctx, s.db, func(tx pgx.Tx) *Error {
		row := tx.QueryRow(ctx, `SELECT `+syncRecordSelectColumns+syncRecordFrom+` WHERE sr.tenant_id = $1::uuid AND sr.event_id = $2::uuid FOR UPDATE OF sr`, uuidArg(input.TenantID), uuidArg(input.EventID))
		rec, err := scanSyncRecord(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if input.ExpectedRev > 0 && rec.Rev != input.ExpectedRev {
			return ErrRevConflict("")
		}
		newAttempt := rec.Attempt + 1
		offset := newAttempt - 1
		// Manual retry resets the retry-cycle attempt counter but increments the
		// outbox rev fencing token; earlier claim tokens can never match again.
		if _, err := tx.Exec(ctx, `
			INSERT INTO collab.outbox (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, event_id, destination, attempt, next_at, lease, status)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8::uuid, $9, 0, $7, NULL, 'pending')
			ON CONFLICT (tenant_id, event_id, destination) DO UPDATE
			SET status = 'pending', attempt = 0, next_at = $7, lease = NULL, updated_by = $6::uuid, updated_at = $7, rev = collab.outbox.rev + 1`,
			uuidArg(input.TenantID), string(rec.Scope.Kind), uuidPtrArg(rec.Scope.WorkspaceID), uuidPtrArg(rec.Scope.ProjectID), uuidArg(rec.Scope.ScopeKey),
			uuidArg(input.Actor), now, uuidArg(input.EventID), PlanningOutboxDestination); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.sync_record
			SET status = 'pending', attempt = $1, attempt_offset = $2, blocked_on = NULL,
				retry_reason = $3, retried_by = $4::uuid, retried_at = $5, scheduled_at = $5,
				updated_by = $4::uuid, updated_at = $5, rev = rev + 1
			WHERE tenant_id = $6::uuid AND event_id = $7::uuid`,
			newAttempt, offset, input.Reason, uuidArg(input.Actor), now, uuidArg(input.TenantID), uuidArg(input.EventID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		rec.Attempt = newAttempt
		rec.AttemptOffset = offset
		rec.Status = SyncStatusPending
		rec.BlockedOn = nil
		rec.ScheduledAt = now
		rec.RetryReason = cloneStringPtrValue(&input.Reason)
		rec.RetriedBy = cloneUUIDPtrValue(&input.Actor)
		rec.RetriedAt = timePtrValue(now)
		rec.UpdatedAt = now
		rec.Rev++
		updated = rec
		return nil
	})
	if aerr != nil {
		return SyncRecord{}, aerr
	}
	return updated, nil
}

func pgSyncWithTx(ctx context.Context, db PeopleDB, fn func(pgx.Tx) *Error) *Error {
	beginner, ok := db.(planningTxBeginner)
	if !ok || beginner == nil {
		return ErrInternal()
	}
	tx, err := beginner.Begin(ctx)
	if err != nil || tx == nil {
		return ErrInternal()
	}
	if aerr := fn(tx); aerr != nil {
		_ = tx.Rollback(ctx)
		return aerr
	}
	if err := tx.Commit(ctx); err != nil {
		return ErrInternal()
	}
	return nil
}

func scanIterationProjection(row rowScanner) (IterationProjection, error) {
	var (
		p                                         IterationProjection
		id, tenant, scopeKind, ws, proj, sk       string
		reqsRaw, localRaw, staleReason, pendingID string
		archivedAt                                pgtype.Timestamptz
	)
	if err := row.Scan(
		&id, &tenant, &scopeKind, &ws, &proj, &sk, &p.Rev,
		&p.Name, &p.Goal, &reqsRaw, &p.StartAt, &p.EndAt, &p.State, &p.SourceVersion, &p.SourceUpdatedAt, &archivedAt, &p.SyncStatus,
		&p.AppliedSourceVersion, &p.AppliedSeq, &p.ObservedSourceVersion, &staleReason, &pendingID, &localRaw, &p.UpdatedAt,
	); err != nil {
		return IterationProjection{}, err
	}
	var err error
	if p.ID, err = parseScannedUUID(id); err != nil {
		return IterationProjection{}, err
	}
	if p.TenantID, err = parseScannedUUID(tenant); err != nil {
		return IterationProjection{}, err
	}
	if p.Scope, err = scannedSharedScope(tenant, scopeKind, ws, proj, sk); err != nil {
		return IterationProjection{}, err
	}
	if p.PendingEventID, err = optionalScannedUUID(pendingID); err != nil {
		return IterationProjection{}, err
	}
	p.StartAt = p.StartAt.UTC()
	p.EndAt = p.EndAt.UTC()
	p.SourceUpdatedAt = p.SourceUpdatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	p.ArchivedAt = timePtrFromPG(archivedAt)
	if staleReason != "" {
		p.StaleReason = cloneStringPtrValue(&staleReason)
	}
	var reqIDs []string
	if reqsRaw != "" {
		if err := json.Unmarshal([]byte(reqsRaw), &reqIDs); err != nil {
			return IterationProjection{}, err
		}
	}
	p.RequirementIDs = make([]uuid.UUID, 0, len(reqIDs))
	for _, raw := range reqIDs {
		parsed, err := parseScannedUUID(raw)
		if err != nil {
			return IterationProjection{}, err
		}
		p.RequirementIDs = append(p.RequirementIDs, parsed)
	}
	p.Local = decodeLocalJSON(localRaw)
	return p, nil
}

func decodeLocalJSON(raw string) map[string]any {
	out := map[string]any{}
	if raw == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func scanReleaseProjection(row rowScanner) (ReleaseProjection, error) {
	var (
		p                                         ReleaseProjection
		id, tenant, scopeKind, ws, proj, sk       string
		parentID, contentRaw, staleReason, pendID string
		publishedAt, closedAt, archivedAt         pgtype.Timestamptz
		localRaw                                  string
	)
	if err := row.Scan(
		&id, &tenant, &scopeKind, &ws, &proj, &sk, &p.Rev,
		&p.Number, &p.Name, &p.Kind, &parentID, &p.Main, &p.Target, &p.MustMerge, &contentRaw, &p.State, &publishedAt, &closedAt,
		&p.SourceVersion, &p.SourceUpdatedAt, &archivedAt, &p.SyncStatus, &p.AppliedSourceVersion, &p.AppliedSeq, &p.ObservedSourceVersion,
		&staleReason, &pendID, &localRaw, &p.UpdatedAt,
	); err != nil {
		return ReleaseProjection{}, err
	}
	var err error
	if p.ID, err = parseScannedUUID(id); err != nil {
		return ReleaseProjection{}, err
	}
	if p.TenantID, err = parseScannedUUID(tenant); err != nil {
		return ReleaseProjection{}, err
	}
	if p.Scope, err = scannedSharedScope(tenant, scopeKind, ws, proj, sk); err != nil {
		return ReleaseProjection{}, err
	}
	if p.ParentID, err = optionalScannedUUID(parentID); err != nil {
		return ReleaseProjection{}, err
	}
	if p.PendingEventID, err = optionalScannedUUID(pendID); err != nil {
		return ReleaseProjection{}, err
	}
	p.SourceUpdatedAt = p.SourceUpdatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	p.PublishedAt = timePtrFromPG(publishedAt)
	p.ClosedAt = timePtrFromPG(closedAt)
	p.ArchivedAt = timePtrFromPG(archivedAt)
	if staleReason != "" {
		p.StaleReason = cloneStringPtrValue(&staleReason)
	}
	if contentRaw != "" {
		var refs []ReleaseContentView
		if err := json.Unmarshal([]byte(contentRaw), &refs); err != nil {
			return ReleaseProjection{}, err
		}
		p.Content = make([]ReleaseContent, 0, len(refs))
		for _, ref := range refs {
			parsed, err := parseScannedUUID(ref.ID)
			if err != nil {
				return ReleaseProjection{}, err
			}
			p.Content = append(p.Content, ReleaseContent{Kind: ref.Kind, ID: parsed})
		}
	}
	p.Local = decodeLocalJSON(localRaw)
	return p, nil
}

func (s *PGSyncStore) ListExecutionIterations(ctx context.Context, filter ExecutionProjectionFilter) ([]IterationProjection, *Error) {
	var q queryBuilder
	q.add("tenant_id = $%d::uuid", uuidArg(filter.TenantID))
	q.add("scope_kind = $%d", string(filter.Scope.Kind))
	q.add("workspace_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.WorkspaceID))
	q.add("project_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.ProjectID))
	q.add("scope_key = $%d::uuid", uuidArg(filter.Scope.ScopeKey))
	if !filter.IncludeArchived {
		q.conds = append(q.conds, "archived_at IS NULL")
	}
	if filter.State != "" && filter.State != "all" {
		q.add("state = $%d", filter.State)
	}
	if filter.AfterID != "" {
		q.add("id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + iterationProjectionSelectColumns + ` FROM collab.execution_iteration_projection` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]IterationProjection, 0)
	for rows.Next() {
		row, scanErr := scanIterationProjection(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGSyncStore) ListExecutionReleases(ctx context.Context, filter ExecutionProjectionFilter) ([]ReleaseProjection, *Error) {
	var q queryBuilder
	q.add("tenant_id = $%d::uuid", uuidArg(filter.TenantID))
	q.add("scope_kind = $%d", string(filter.Scope.Kind))
	q.add("workspace_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.WorkspaceID))
	q.add("project_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.ProjectID))
	q.add("scope_key = $%d::uuid", uuidArg(filter.Scope.ScopeKey))
	if !filter.IncludeArchived {
		q.conds = append(q.conds, "archived_at IS NULL")
	}
	if filter.State != "" && filter.State != "all" {
		q.add("state = $%d", filter.State)
	}
	if filter.AfterID != "" {
		q.add("id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + releaseProjectionSelectColumns + ` FROM collab.execution_release_projection` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]ReleaseProjection, 0)
	for rows.Next() {
		row, scanErr := scanReleaseProjection(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}
