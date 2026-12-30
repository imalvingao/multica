package collabv1

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// PGPlanningStore persists planning master data, events and outbox rows in the
// collab schema. Every master mutation, its immutable planning event and its
// outbox delivery row are written in one transaction.
type PGPlanningStore struct {
	db PeopleDB
}

// NewPGPlanningStore creates a PostgreSQL-backed PlanningStore.
func NewPGPlanningStore(db PeopleDB) *PGPlanningStore { return &PGPlanningStore{db: bindTxDB(db)} }

const iterationSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, name, goal, start_at, end_at, state, source_version, sync_status, COALESCE(sync_event_id::text, ''), synced_at, archived_at`

const releaseSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, number, name, kind, COALESCE(parent_id::text, ''), main_branch, target_branch, must_merge, state, published_at, closed_at, merge_back_status, source_version, sync_status, COALESCE(sync_event_id::text, ''), synced_at, archived_at`

func nullableTimeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func timePtrFromPG(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func scanIterationRow(row rowScanner) (Iteration, error) {
	var (
		iter                                  Iteration
		id, tenantID, scopeKind, ws, proj, sk string
		createdBy, updatedBy, name, goal      string
		startAt, endAt                        time.Time
		state, syncStatus, syncEventID        string
		syncedAt, archivedAt                  pgtype.Timestamptz
	)
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &ws, &proj, &sk,
		&iter.Rev, &createdBy, &updatedBy, &iter.CreatedAt, &iter.UpdatedAt,
		&name, &goal, &startAt, &endAt, &state, &iter.SourceVersion, &syncStatus, &syncEventID, &syncedAt, &archivedAt,
	); err != nil {
		return Iteration{}, err
	}
	var err error
	if iter.ID, err = parseScannedUUID(id); err != nil {
		return Iteration{}, err
	}
	if iter.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return Iteration{}, err
	}
	if iter.WorkspaceID, err = optionalScannedUUID(ws); err != nil {
		return Iteration{}, err
	}
	if iter.ProjectID, err = optionalScannedUUID(proj); err != nil {
		return Iteration{}, err
	}
	if iter.ScopeKey, err = parseScannedUUID(sk); err != nil {
		return Iteration{}, err
	}
	if iter.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return Iteration{}, err
	}
	if iter.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return Iteration{}, err
	}
	if iter.SyncEventID, err = optionalScannedUUID(syncEventID); err != nil {
		return Iteration{}, err
	}
	iter.ScopeKind = shared.ScopeKind(scopeKind)
	iter.Name = name
	iter.Goal = goal
	iter.StartAt = startAt.UTC()
	iter.EndAt = endAt.UTC()
	iter.State = state
	iter.SyncStatus = syncStatus
	iter.SyncedAt = timePtrFromPG(syncedAt)
	iter.ArchivedAt = timePtrFromPG(archivedAt)
	iter.RequirementIDs = []uuid.UUID{}
	return iter, nil
}

func scanReleaseRow(row rowScanner) (Release, error) {
	var (
		rel                                                             Release
		id, tenantID, scopeKind, ws, proj, sk                           string
		createdBy, updatedBy, number, name, kind, parentID              string
		mainBranch, targetBranch, state, mergeBack, syncStatus, eventID string
		publishedAt, closedAt, syncedAt, archivedAt                     pgtype.Timestamptz
	)
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &ws, &proj, &sk,
		&rel.Rev, &createdBy, &updatedBy, &rel.CreatedAt, &rel.UpdatedAt,
		&number, &name, &kind, &parentID, &mainBranch, &targetBranch, &rel.MustMerge,
		&state, &publishedAt, &closedAt, &mergeBack, &rel.SourceVersion, &syncStatus, &eventID, &syncedAt, &archivedAt,
	); err != nil {
		return Release{}, err
	}
	var err error
	if rel.ID, err = parseScannedUUID(id); err != nil {
		return Release{}, err
	}
	if rel.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return Release{}, err
	}
	if rel.WorkspaceID, err = optionalScannedUUID(ws); err != nil {
		return Release{}, err
	}
	if rel.ProjectID, err = optionalScannedUUID(proj); err != nil {
		return Release{}, err
	}
	if rel.ScopeKey, err = parseScannedUUID(sk); err != nil {
		return Release{}, err
	}
	if rel.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return Release{}, err
	}
	if rel.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return Release{}, err
	}
	if rel.ParentID, err = optionalScannedUUID(parentID); err != nil {
		return Release{}, err
	}
	if rel.SyncEventID, err = optionalScannedUUID(eventID); err != nil {
		return Release{}, err
	}
	rel.ScopeKind = shared.ScopeKind(scopeKind)
	rel.Number = number
	rel.Name = name
	rel.Kind = kind
	rel.Main = mainBranch
	rel.Target = targetBranch
	rel.State = state
	rel.PublishedAt = timePtrFromPG(publishedAt)
	rel.ClosedAt = timePtrFromPG(closedAt)
	rel.MergeBackStatus = mergeBack
	rel.SyncStatus = syncStatus
	rel.SyncedAt = timePtrFromPG(syncedAt)
	rel.ArchivedAt = timePtrFromPG(archivedAt)
	rel.Content = []ReleaseContent{}
	return rel, nil
}

type planningTxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func (s *PGPlanningStore) withTx(ctx context.Context, fn func(pgx.Tx) *Error) *Error {
	beginner, ok := s.db.(planningTxBeginner)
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

func loadIterationRequirements(ctx context.Context, q PeopleDB, tenantID, iterationID uuid.UUID) ([]uuid.UUID, *Error) {
	rows, err := q.Query(ctx, `SELECT requirement_id::text FROM collab.iteration_requirement WHERE tenant_id = $1::uuid AND iteration_id = $2::uuid ORDER BY position ASC, id ASC`, uuidArg(tenantID), uuidArg(iterationID))
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]uuid.UUID, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, ErrInternal()
		}
		id, err := parseScannedUUID(raw)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func loadReleaseContent(ctx context.Context, q PeopleDB, tenantID, releaseID uuid.UUID) ([]ReleaseContent, *Error) {
	rows, err := q.Query(ctx, `SELECT kind, ref_id::text FROM collab.release_content WHERE tenant_id = $1::uuid AND release_id = $2::uuid ORDER BY position ASC, id ASC`, uuidArg(tenantID), uuidArg(releaseID))
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]ReleaseContent, 0)
	for rows.Next() {
		var kind, raw string
		if err := rows.Scan(&kind, &raw); err != nil {
			return nil, ErrInternal()
		}
		id, err := parseScannedUUID(raw)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, ReleaseContent{Kind: kind, ID: id})
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

// nextStreamSeq allocates the next event sequence per (tenant, source,
// stream) while holding a transaction-scoped advisory lock. This matches the
// shared event store so demand and execution producers on the same stream each
// observe contiguous per-source sequences.
func nextStreamSeq(ctx context.Context, q PeopleDB, tenantID uuid.UUID, source, stream string) (int64, *Error) {
	lockKey := tenantID.String() + "|" + source + "|" + stream
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return 0, mapPeoplePGError(err, nil)
	}
	var seq int64
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event WHERE tenant_id = $1::uuid AND source = $2 AND stream = $3`, uuidArg(tenantID), source, stream).Scan(&seq); err != nil {
		return 0, mapPeoplePGError(err, nil)
	}
	return seq, nil
}

func insertPlanningEvent(ctx context.Context, q PeopleDB, record planningEventRecord) *Error {
	source := record.Source
	if source == "" {
		source = PlanningSourceDemand
	}
	_, err := q.Exec(ctx, `
		INSERT INTO collab.event (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, stream, seq, type, actor, source, refs, at, payload, trace_id)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $7::uuid, $8, $8, $9, $10, $11, $12::jsonb, $13, $14::jsonb, $8, $15::jsonb, $16)`,
		uuidArg(record.ID), uuidArg(record.TenantID), string(record.Scope.Kind), uuidPtrArg(record.Scope.WorkspaceID), uuidPtrArg(record.Scope.ProjectID), uuidArg(record.Scope.ScopeKey),
		uuidArg(record.CreatedBy), record.At, record.Stream, record.Seq, record.Type, string(record.Actor), source, string(record.Refs), string(record.Payload), record.TraceID)
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func insertPlanningOutbox(ctx context.Context, q PeopleDB, record planningEventRecord) *Error {
	_, err := q.Exec(ctx, `
		INSERT INTO collab.outbox (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, event_id, destination, attempt, next_at, lease, status)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8::uuid, $9, 0, $7, NULL, 'pending')`,
		uuidArg(record.TenantID), string(record.Scope.Kind), uuidPtrArg(record.Scope.WorkspaceID), uuidPtrArg(record.Scope.ProjectID), uuidArg(record.Scope.ScopeKey),
		uuidArg(record.CreatedBy), record.At, uuidArg(record.ID), PlanningOutboxDestination)
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func insertSyncRecordTx(ctx context.Context, q PeopleDB, record planningEventRecord) *Error {
	eventID := record.ID
	objectType := record.ObjectType
	if objectType == "" {
		if idx := strings.Index(record.Stream, ":"); idx > 0 {
			objectType = record.Stream[:idx]
		}
	}
	objectID := record.ObjectID
	if objectID == uuid.Nil {
		if idx := strings.Index(record.Stream, ":"); idx > 0 {
			if parsed, err := uuid.Parse(record.Stream[idx+1:]); err == nil {
				objectID = parsed
			}
		}
	}
	_, err := q.Exec(ctx, `
		INSERT INTO collab.sync_record (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, event_id, object_type, object_id, event_type, source_version, status, attempt, attempt_offset, scheduled_at)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8::uuid, $9, $10::uuid, $11, $12, 'pending', 0, 0, $7)
		ON CONFLICT (tenant_id, event_id) DO NOTHING`,
		uuidArg(record.TenantID), string(record.Scope.Kind), uuidPtrArg(record.Scope.WorkspaceID), uuidPtrArg(record.Scope.ProjectID), uuidArg(record.Scope.ScopeKey),
		uuidArg(record.CreatedBy), record.At, uuidArg(eventID), objectType, uuidArg(objectID), record.Type, record.SourceVersion)
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	// Any earlier pending delivery for the same object may now be unblocked
	// (for example a missing sequence just arrived), so pull its next attempt
	// forward in the same transaction.
	if objectID != uuid.Nil && objectType != "" {
		_, err = q.Exec(ctx, `
			UPDATE collab.outbox o
			SET status = 'pending', next_at = LEAST(o.next_at, $5), lease = NULL, updated_at = $5, rev = o.rev + 1
			FROM collab.sync_record sr
			WHERE o.tenant_id = sr.tenant_id AND o.event_id = sr.event_id AND o.destination = $6
			  AND sr.tenant_id = $1::uuid AND sr.object_type = $2 AND sr.object_id = $3::uuid
			  AND sr.status = 'pending' AND sr.event_id <> $4::uuid AND o.status = 'pending'`,
			uuidArg(record.TenantID), objectType, uuidArg(objectID), uuidArg(eventID), record.At, PlanningOutboxDestination)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
	}
	return nil
}

func appendPlanningEventTx(ctx context.Context, q PeopleDB, record planningEventRecord) *Error {
	if aerr := insertPlanningEvent(ctx, q, record); aerr != nil {
		return aerr
	}
	if aerr := insertPlanningOutbox(ctx, q, record); aerr != nil {
		return aerr
	}
	return insertSyncRecordTx(ctx, q, record)
}

// pgPlanningTx exposes transaction-scoped reads to write validators.
type pgPlanningTx struct {
	q PeopleDB
}

// QueryRow exposes the active transaction's read handle to transaction-aware
// reference readers so ownership and permission checks join the same snapshot
// and row-lock scope as the planning mutation.
func (t pgPlanningTx) QueryRow(ctx context.Context, sql string, args ...any) rowScanner {
	return t.q.QueryRow(ctx, sql, args...)
}

func (t pgPlanningTx) LoadIteration(ctx context.Context, id uuid.UUID) (Iteration, *Error) {
	row := t.q.QueryRow(ctx, `SELECT `+iterationSelectColumns+` FROM collab.iteration WHERE id = $1::uuid`, uuidArg(id))
	iter, err := scanIterationRow(row)
	if err != nil {
		return Iteration{}, mapPeoplePGError(err, nil)
	}
	reqs, aerr := loadIterationRequirements(ctx, t.q, iter.TenantID, iter.ID)
	if aerr != nil {
		return Iteration{}, aerr
	}
	iter.RequirementIDs = reqs
	return iter, nil
}

func (t pgPlanningTx) LockIterationForShare(ctx context.Context, id uuid.UUID) (Iteration, *Error) {
	row := t.q.QueryRow(ctx, `SELECT `+iterationSelectColumns+` FROM collab.iteration WHERE id = $1::uuid FOR SHARE`, uuidArg(id))
	iter, err := scanIterationRow(row)
	if err != nil {
		return Iteration{}, mapPeoplePGError(err, nil)
	}
	reqs, aerr := loadIterationRequirements(ctx, t.q, iter.TenantID, iter.ID)
	if aerr != nil {
		return Iteration{}, aerr
	}
	iter.RequirementIDs = reqs
	return iter, nil
}

func (t pgPlanningTx) loadReleaseRow(ctx context.Context, id uuid.UUID, lockClause string) (Release, *Error) {
	row := t.q.QueryRow(ctx, `SELECT `+releaseSelectColumns+` FROM collab.release WHERE id = $1::uuid`+lockClause, uuidArg(id))
	rel, err := scanReleaseRow(row)
	if err != nil {
		return Release{}, mapPeoplePGError(err, nil)
	}
	content, aerr := loadReleaseContent(ctx, t.q, rel.TenantID, rel.ID)
	if aerr != nil {
		return Release{}, aerr
	}
	rel.Content = content
	return rel, nil
}

func (t pgPlanningTx) LoadRelease(ctx context.Context, id uuid.UUID) (Release, *Error) {
	return t.loadReleaseRow(ctx, id, "")
}

func (t pgPlanningTx) LockReleaseForShare(ctx context.Context, id uuid.UUID) (Release, *Error) {
	return t.loadReleaseRow(ctx, id, " FOR SHARE")
}

func scanReleaseScopeRows(ctx context.Context, q PeopleDB, sqlText string, args ...any) ([]Release, *Error) {
	rows, err := q.Query(ctx, sqlText, args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]Release, 0)
	for rows.Next() {
		rel, scanErr := scanReleaseRow(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		rel.Content = []ReleaseContent{}
		out = append(out, rel)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func listReleasesReferencingPG(ctx context.Context, q PeopleDB, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error) {
	return scanReleaseScopeRows(ctx, q, `SELECT `+releaseSelectColumns+` FROM collab.release r WHERE r.tenant_id = $1::uuid AND EXISTS (SELECT 1 FROM collab.release_content rc WHERE rc.tenant_id = r.tenant_id AND rc.release_id = r.id AND rc.kind = $2 AND rc.ref_id = $3::uuid) ORDER BY r.id ASC`, uuidArg(tenantID), kind, uuidArg(refID))
}

func listChildReleasesPG(ctx context.Context, q PeopleDB, tenantID, parentID uuid.UUID) ([]Release, *Error) {
	return scanReleaseScopeRows(ctx, q, `SELECT `+releaseSelectColumns+` FROM collab.release WHERE tenant_id = $1::uuid AND parent_id = $2::uuid ORDER BY id ASC`, uuidArg(tenantID), uuidArg(parentID))
}

func (t pgPlanningTx) ListReleasesReferencing(ctx context.Context, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error) {
	return listReleasesReferencingPG(ctx, t.q, tenantID, kind, refID)
}

func (t pgPlanningTx) ListChildReleases(ctx context.Context, tenantID, parentID uuid.UUID) ([]Release, *Error) {
	return listChildReleasesPG(ctx, t.q, tenantID, parentID)
}

func (s *PGPlanningStore) ListReleasesReferencing(ctx context.Context, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error) {
	return listReleasesReferencingPG(ctx, s.db, tenantID, kind, refID)
}

func (s *PGPlanningStore) ListChildReleases(ctx context.Context, tenantID, parentID uuid.UUID) ([]Release, *Error) {
	return listChildReleasesPG(ctx, s.db, tenantID, parentID)
}

func replaceIterationRequirementsTx(ctx context.Context, q PeopleDB, iter Iteration) *Error {
	if _, err := q.Exec(ctx, `DELETE FROM collab.iteration_requirement WHERE tenant_id = $1::uuid AND iteration_id = $2::uuid`, uuidArg(iter.TenantID), uuidArg(iter.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	for pos, reqID := range iter.RequirementIDs {
		_, err := q.Exec(ctx, `
			INSERT INTO collab.iteration_requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, iteration_id, requirement_id, position)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8::uuid, $9::uuid, $10)`,
			uuidArg(iter.TenantID), string(iter.ScopeKind), uuidPtrArg(iter.WorkspaceID), uuidPtrArg(iter.ProjectID), uuidArg(iter.ScopeKey),
			uuidArg(iter.UpdatedBy), iter.UpdatedAt, uuidArg(iter.ID), uuidArg(reqID), pos)
		if err != nil {
			return mapPeoplePGError(err, map[string]*Error{"iteration_requirement_unique": ErrInvalidField("requirement_ids", "requirement_ids must not contain duplicates")})
		}
	}
	return nil
}

func replaceReleaseContentTx(ctx context.Context, q PeopleDB, rel Release) *Error {
	if _, err := q.Exec(ctx, `DELETE FROM collab.release_content WHERE tenant_id = $1::uuid AND release_id = $2::uuid`, uuidArg(rel.TenantID), uuidArg(rel.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	for pos, ref := range rel.Content {
		_, err := q.Exec(ctx, `
			INSERT INTO collab.release_content (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, release_id, kind, ref_id, position)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8::uuid, $9, $10::uuid, $11)`,
			uuidArg(rel.TenantID), string(rel.ScopeKind), uuidPtrArg(rel.WorkspaceID), uuidPtrArg(rel.ProjectID), uuidArg(rel.ScopeKey),
			uuidArg(rel.UpdatedBy), rel.UpdatedAt, uuidArg(rel.ID), ref.Kind, uuidArg(ref.ID), pos)
		if err != nil {
			return mapPeoplePGError(err, map[string]*Error{"release_content_unique": ErrInvalidField("content", "content must not contain duplicate (kind, id) items")})
		}
	}
	return nil
}

// ---- iterations ----

func (s *PGPlanningStore) CreateIteration(ctx context.Context, iter Iteration, event PlanningEventSpec, validate PlanningValidateFunc) (Iteration, *Error) {
	var created Iteration
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		if validate != nil {
			if aerr := validate(pgPlanningTx{q: q}); aerr != nil {
				return aerr
			}
		}
		iter.Rev = 1
		iter.SourceVersion = 1
		iter.State = IterationStatusPlan
		iter.SyncStatus = SyncStatusPending
		stream := "iteration:" + iter.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, iter.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newIterationEventRecord(iter, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		iter.SyncEventID = &eventID
		_, err := q.Exec(ctx, `
			INSERT INTO collab.iteration (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, name, goal, start_at, end_at, state, source_version, sync_status, sync_event_id, synced_at, archived_at)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $8::uuid, $9, $10, $11, $12, $13, $14, $15, 1, $16, $17::uuid, NULL, NULL)`,
			uuidArg(iter.ID), uuidArg(iter.TenantID), string(iter.ScopeKind), uuidPtrArg(iter.WorkspaceID), uuidPtrArg(iter.ProjectID), uuidArg(iter.ScopeKey),
			uuidArg(iter.CreatedBy), uuidArg(iter.UpdatedBy), iter.CreatedAt, iter.UpdatedAt,
			iter.Name, iter.Goal, iter.StartAt, iter.EndAt, iter.State, iter.SyncStatus, uuidArg(eventID))
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := replaceIterationRequirementsTx(ctx, q, iter); aerr != nil {
			return aerr
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		iter.RequirementIDs = append([]uuid.UUID(nil), iter.RequirementIDs...)
		created = cloneIteration(iter)
		return nil
	})
	if aerr != nil {
		return Iteration{}, aerr
	}
	return created, nil
}

func (s *PGPlanningStore) GetIteration(ctx context.Context, id uuid.UUID) (Iteration, *Error) {
	row := s.db.QueryRow(ctx, `SELECT `+iterationSelectColumns+` FROM collab.iteration WHERE id = $1::uuid`, uuidArg(id))
	iter, err := scanIterationRow(row)
	if err != nil {
		return Iteration{}, mapPeoplePGError(err, nil)
	}
	reqs, aerr := loadIterationRequirements(ctx, s.db, iter.TenantID, iter.ID)
	if aerr != nil {
		return Iteration{}, aerr
	}
	iter.RequirementIDs = reqs
	return iter, nil
}

func (s *PGPlanningStore) ListIterations(ctx context.Context, filter IterationFilter) ([]Iteration, *Error) {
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
	addQToBuilder(&q, "id", []string{"name"}, filter.Q)
	if len(filter.IDs) > 0 {
		q.add("id = ANY($%d::uuid[])", filter.IDs)
	}
	sqlText := `SELECT ` + iterationSelectColumns + ` FROM collab.iteration` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]Iteration, 0)
	for rows.Next() {
		iter, err := scanIterationRow(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, iter)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	for i := range out {
		reqs, aerr := loadIterationRequirements(ctx, s.db, out[i].TenantID, out[i].ID)
		if aerr != nil {
			return nil, aerr
		}
		out[i].RequirementIDs = reqs
	}
	return out, nil
}

func (s *PGPlanningStore) UpdateIteration(ctx context.Context, iter Iteration, event PlanningEventSpec, expectedRev int64, replaceRequirements, scopeRequested bool, validate PlanningValidateFunc) (Iteration, *Error) {
	var updated Iteration
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		if aerr := acquireIterationPlanningLock(ctx, q, iter.ID); aerr != nil {
			return aerr
		}
		row := q.QueryRow(ctx, `SELECT `+iterationSelectColumns+` FROM collab.iteration WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(iter.ID), uuidArg(iter.TenantID))
		existing, err := scanIterationRow(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if existing.ArchivedAt != nil {
			return ErrInvalidField("state", "iteration is archived")
		}
		scopeChanged := !sameRecordScope(existing.RecordMeta, iter.ScopeKind, iter.WorkspaceID, iter.ProjectID, iter.ScopeKey)
		if (scopeRequested || scopeChanged) && existing.SyncedAt != nil {
			return ErrInvalidField("scope", "scope change is locked after sync")
		}
		existingReqs, aerr := loadIterationRequirements(ctx, q, existing.TenantID, existing.ID)
		if aerr != nil {
			return aerr
		}
		existing.RequirementIDs = existingReqs
		if validate != nil {
			if aerr := validate(pgPlanningTx{q: q}); aerr != nil {
				return aerr
			}
		}
		next := cloneIteration(existing)
		next.Name = iter.Name
		next.Goal = iter.Goal
		next.StartAt = iter.StartAt
		next.EndAt = iter.EndAt
		next.ScopeKind = iter.ScopeKind
		next.WorkspaceID = cloneUUIDPtrValue(iter.WorkspaceID)
		next.ProjectID = cloneUUIDPtrValue(iter.ProjectID)
		next.ScopeKey = iter.ScopeKey
		if replaceRequirements {
			next.RequirementIDs = append([]uuid.UUID(nil), iter.RequirementIDs...)
		} else {
			next.RequirementIDs = existingReqs
		}
		next.Rev = existing.Rev + 1
		next.SourceVersion = existing.SourceVersion + 1
		next.UpdatedBy = iter.UpdatedBy
		next.UpdatedAt = iter.UpdatedAt
		next.SyncStatus = SyncStatusPending
		next.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
		next.SyncEventID = nil
		stream := "iteration:" + next.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, next.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newIterationEventRecord(next, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		next.SyncEventID = &eventID
		_, err = q.Exec(ctx, `
			UPDATE collab.iteration SET name = $1, goal = $2, start_at = $3, end_at = $4,
				scope_kind = $5, workspace_id = $6::uuid, project_id = $7::uuid, scope_key = $8::uuid,
				rev = rev + 1, updated_by = $9::uuid, updated_at = $10, source_version = source_version + 1,
				sync_status = $11, sync_event_id = $12::uuid
			WHERE id = $13::uuid AND tenant_id = $14::uuid`,
			next.Name, next.Goal, next.StartAt, next.EndAt,
			string(next.ScopeKind), uuidPtrArg(next.WorkspaceID), uuidPtrArg(next.ProjectID), uuidArg(next.ScopeKey),
			uuidArg(next.UpdatedBy), next.UpdatedAt, next.SyncStatus, uuidArg(eventID), uuidArg(next.ID), uuidArg(next.TenantID))
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if replaceRequirements {
			if aerr := replaceIterationRequirementsTx(ctx, q, next); aerr != nil {
				return aerr
			}
		} else if next.ScopeKind != existing.ScopeKind || !uuidPtrEqual(next.WorkspaceID, existing.WorkspaceID) || !uuidPtrEqual(next.ProjectID, existing.ProjectID) || next.ScopeKey != existing.ScopeKey {
			_, err = q.Exec(ctx, `
				UPDATE collab.iteration_requirement SET scope_kind = $1, workspace_id = $2::uuid, project_id = $3::uuid, scope_key = $4::uuid, updated_by = $5::uuid, updated_at = $6
				WHERE tenant_id = $7::uuid AND iteration_id = $8::uuid`,
				string(next.ScopeKind), uuidPtrArg(next.WorkspaceID), uuidPtrArg(next.ProjectID), uuidArg(next.ScopeKey),
				uuidArg(next.UpdatedBy), next.UpdatedAt, uuidArg(next.TenantID), uuidArg(next.ID))
			if err != nil {
				return mapPeoplePGError(err, nil)
			}
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		updated = cloneIteration(next)
		return nil
	})
	if aerr != nil {
		return Iteration{}, aerr
	}
	return updated, nil
}

func (s *PGPlanningStore) TransitionIteration(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Iteration, *Error) {
	var updated Iteration
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		row := q.QueryRow(ctx, `SELECT `+iterationSelectColumns+` FROM collab.iteration WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(id), uuidArg(tenantID))
		existing, err := scanIterationRow(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if existing.ArchivedAt != nil {
			return ErrInvalidField("state", "iteration is archived")
		}
		if existing.State == to || !validIterationTransition(existing.State, to) {
			return ErrInvalidEdge("invalid iteration state transition from " + existing.State + " to " + to)
		}
		reqs, aerr := loadIterationRequirements(ctx, q, existing.TenantID, existing.ID)
		if aerr != nil {
			return aerr
		}
		next := cloneIteration(existing)
		next.RequirementIDs = reqs
		next.State = to
		next.Rev = existing.Rev + 1
		next.SourceVersion = existing.SourceVersion + 1
		next.UpdatedBy = actor
		next.UpdatedAt = now
		next.SyncStatus = SyncStatusPending
		next.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
		next.SyncEventID = nil
		stream := "iteration:" + next.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, next.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newIterationEventRecord(next, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		next.SyncEventID = &eventID
		_, err = q.Exec(ctx, `
			UPDATE collab.iteration SET state = $1, rev = rev + 1, source_version = source_version + 1,
				updated_by = $2::uuid, updated_at = $3, sync_status = $4, sync_event_id = $5::uuid
			WHERE id = $6::uuid AND tenant_id = $7::uuid`,
			next.State, uuidArg(actor), now, next.SyncStatus, uuidArg(eventID), uuidArg(next.ID), uuidArg(next.TenantID))
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		updated = cloneIteration(next)
		return nil
	})
	if aerr != nil {
		return Iteration{}, aerr
	}
	return updated, nil
}

func (s *PGPlanningStore) ArchiveIteration(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Iteration, *Error) {
	var updated Iteration
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		row := q.QueryRow(ctx, `SELECT `+iterationSelectColumns+` FROM collab.iteration WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(id), uuidArg(tenantID))
		existing, err := scanIterationRow(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.ArchivedAt != nil {
			reqs, aerr := loadIterationRequirements(ctx, q, existing.TenantID, existing.ID)
			if aerr != nil {
				return aerr
			}
			existing.RequirementIDs = reqs
			updated = cloneIteration(existing)
			return nil
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		reqs, aerr := loadIterationRequirements(ctx, q, existing.TenantID, existing.ID)
		if aerr != nil {
			return aerr
		}
		next := cloneIteration(existing)
		next.RequirementIDs = reqs
		archivedAt := now
		next.ArchivedAt = &archivedAt
		next.Rev = existing.Rev + 1
		next.SourceVersion = existing.SourceVersion + 1
		next.UpdatedBy = actor
		next.UpdatedAt = now
		next.SyncStatus = SyncStatusPending
		next.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
		next.SyncEventID = nil
		stream := "iteration:" + next.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, next.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newIterationEventRecord(next, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		next.SyncEventID = &eventID
		_, err = q.Exec(ctx, `
			UPDATE collab.iteration SET archived_at = $1, rev = rev + 1, source_version = source_version + 1,
				updated_by = $2::uuid, updated_at = $3, sync_status = $4, sync_event_id = $5::uuid
			WHERE id = $6::uuid AND tenant_id = $7::uuid`,
			now, uuidArg(actor), now, next.SyncStatus, uuidArg(eventID), uuidArg(next.ID), uuidArg(next.TenantID))
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		updated = cloneIteration(next)
		return nil
	})
	if aerr != nil {
		return Iteration{}, aerr
	}
	return updated, nil
}

// ---- releases ----

func acquireReleaseParentLock(ctx context.Context, q PeopleDB, tenantID uuid.UUID) *Error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('collab.release.parent:' || $1::text, 0))`, uuidArg(tenantID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func acquireIterationPlanningLock(ctx context.Context, q PeopleDB, iterationID uuid.UUID) *Error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('collab.planning.iteration:' || $1::text, 0))`, uuidArg(iterationID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func acquireIterationPlanningLocks(ctx context.Context, q PeopleDB, ids []uuid.UUID) *Error {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[uuid.UUID]struct{}, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i].String() < unique[j].String() })
	for _, id := range unique {
		if aerr := acquireIterationPlanningLock(ctx, q, id); aerr != nil {
			return aerr
		}
	}
	return nil
}

func validateReleaseParentTx(ctx context.Context, q PeopleDB, rel Release) *Error {
	if rel.ParentID == nil {
		return nil
	}
	if *rel.ParentID == rel.ID {
		return ErrInvalidField("parent", "parent release cannot be the release itself")
	}
	visited := map[uuid.UUID]bool{rel.ID: true}
	current := *rel.ParentID
	for steps := 0; steps < 10000; steps++ {
		if visited[current] {
			return ErrInvalidField("parent", "parent release cycle is not allowed")
		}
		var parentRaw, nextRaw string
		err := q.QueryRow(ctx, `SELECT id::text, COALESCE(parent_id::text, '') FROM collab.release WHERE id = $1::uuid AND tenant_id = $2::uuid`, uuidArg(current), uuidArg(rel.TenantID)).Scan(&parentRaw, &nextRaw)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound()
		}
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		visited[current] = true
		if nextRaw == "" {
			return nil
		}
		next, err := parseScannedUUID(nextRaw)
		if err != nil {
			return ErrInternal()
		}
		current = next
	}
	return ErrInvalidField("parent", "parent release cycle is not allowed")
}

func (s *PGPlanningStore) CreateRelease(ctx context.Context, rel Release, event PlanningEventSpec, validate PlanningValidateFunc) (Release, *Error) {
	var created Release
	uniqueErr := map[string]*Error{"release_number_uniq": ErrInvalidField("number", "release number already exists in tenant")}
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		if aerr := acquireReleaseParentLock(ctx, q, rel.TenantID); aerr != nil {
			return aerr
		}
		iterLocks := make([]uuid.UUID, 0, len(rel.Content))
		for _, ref := range rel.Content {
			if ref.Kind == "iteration" {
				iterLocks = append(iterLocks, ref.ID)
			}
		}
		if aerr := acquireIterationPlanningLocks(ctx, q, iterLocks); aerr != nil {
			return aerr
		}
		if validate != nil {
			if aerr := validate(pgPlanningTx{q: q}); aerr != nil {
				return aerr
			}
		}
		if aerr := validateReleaseParentTx(ctx, q, rel); aerr != nil {
			return aerr
		}
		rel.Rev = 1
		rel.SourceVersion = 1
		rel.State = ReleaseStatusPlan
		rel.SyncStatus = SyncStatusPending
		rel.MergeBackStatus = MergeBackStatusPending
		stream := "release:" + rel.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, rel.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newReleaseEventRecord(rel, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		rel.SyncEventID = &eventID
		_, err := q.Exec(ctx, `
			INSERT INTO collab.release (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, number, name, kind, parent_id, main_branch, target_branch, must_merge, state, published_at, closed_at, merge_back_status, source_version, sync_status, sync_event_id, synced_at, archived_at)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $8::uuid, $9, $10, $11, $12, $13, $14::uuid, $15, $16, $17, $18, NULL, NULL, $19, 1, $20, $21::uuid, NULL, NULL)`,
			uuidArg(rel.ID), uuidArg(rel.TenantID), string(rel.ScopeKind), uuidPtrArg(rel.WorkspaceID), uuidPtrArg(rel.ProjectID), uuidArg(rel.ScopeKey),
			uuidArg(rel.CreatedBy), uuidArg(rel.UpdatedBy), rel.CreatedAt, rel.UpdatedAt,
			rel.Number, rel.Name, rel.Kind, uuidPtrArg(rel.ParentID), rel.Main, rel.Target, rel.MustMerge, rel.State, rel.MergeBackStatus, rel.SyncStatus, uuidArg(eventID))
		if err != nil {
			return mapPeoplePGError(err, uniqueErr)
		}
		if aerr := replaceReleaseContentTx(ctx, q, rel); aerr != nil {
			return aerr
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		rel.Content = append([]ReleaseContent(nil), rel.Content...)
		created = cloneRelease(rel)
		return nil
	})
	if aerr != nil {
		return Release{}, aerr
	}
	return created, nil
}

func (s *PGPlanningStore) GetRelease(ctx context.Context, id uuid.UUID) (Release, *Error) {
	row := s.db.QueryRow(ctx, `SELECT `+releaseSelectColumns+` FROM collab.release WHERE id = $1::uuid`, uuidArg(id))
	rel, err := scanReleaseRow(row)
	if err != nil {
		return Release{}, mapPeoplePGError(err, nil)
	}
	content, aerr := loadReleaseContent(ctx, s.db, rel.TenantID, rel.ID)
	if aerr != nil {
		return Release{}, aerr
	}
	rel.Content = content
	return rel, nil
}

func (s *PGPlanningStore) ListReleases(ctx context.Context, filter ReleaseFilter) ([]Release, *Error) {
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
	addQToBuilder(&q, "id", []string{"name", "number"}, filter.Q)
	if len(filter.IDs) > 0 {
		q.add("id = ANY($%d::uuid[])", filter.IDs)
	}
	sqlText := `SELECT ` + releaseSelectColumns + ` FROM collab.release` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]Release, 0)
	for rows.Next() {
		rel, err := scanReleaseRow(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, rel)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	for i := range out {
		content, aerr := loadReleaseContent(ctx, s.db, out[i].TenantID, out[i].ID)
		if aerr != nil {
			return nil, aerr
		}
		out[i].Content = content
	}
	return out, nil
}

func (s *PGPlanningStore) UpdateRelease(ctx context.Context, rel Release, event PlanningEventSpec, expectedRev int64, replaceContent, scopeRequested bool, validate PlanningValidateFunc) (Release, *Error) {
	var updated Release
	uniqueErr := map[string]*Error{"release_number_uniq": ErrInvalidField("number", "release number already exists in tenant")}
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		if aerr := acquireReleaseParentLock(ctx, q, rel.TenantID); aerr != nil {
			return aerr
		}
		row := q.QueryRow(ctx, `SELECT `+releaseSelectColumns+` FROM collab.release WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(rel.ID), uuidArg(rel.TenantID))
		existing, err := scanReleaseRow(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if existing.ArchivedAt != nil {
			return ErrInvalidField("state", "release is archived")
		}
		scopeChanged := !sameRecordScope(existing.RecordMeta, rel.ScopeKind, rel.WorkspaceID, rel.ProjectID, rel.ScopeKey)
		if (scopeRequested || scopeChanged) && existing.SyncedAt != nil {
			return ErrInvalidField("scope", "scope change is locked after sync")
		}
		existingContent, aerr := loadReleaseContent(ctx, q, existing.TenantID, existing.ID)
		if aerr != nil {
			return aerr
		}
		existing.Content = existingContent
		iterLocks := make([]uuid.UUID, 0, len(existingContent)+len(rel.Content))
		for _, ref := range existingContent {
			if ref.Kind == "iteration" {
				iterLocks = append(iterLocks, ref.ID)
			}
		}
		if replaceContent {
			for _, ref := range rel.Content {
				if ref.Kind == "iteration" {
					iterLocks = append(iterLocks, ref.ID)
				}
			}
		}
		if aerr := acquireIterationPlanningLocks(ctx, q, iterLocks); aerr != nil {
			return aerr
		}
		if validate != nil {
			if aerr := validate(pgPlanningTx{q: q}); aerr != nil {
				return aerr
			}
		}
		if aerr := validateReleaseParentTx(ctx, q, rel); aerr != nil {
			return aerr
		}
		next := cloneRelease(existing)
		next.Number = rel.Number
		next.Name = rel.Name
		next.ParentID = cloneUUIDPtrValue(rel.ParentID)
		next.Main = rel.Main
		next.Target = rel.Target
		next.MustMerge = rel.MustMerge
		if replaceContent {
			next.Content = append([]ReleaseContent(nil), rel.Content...)
		} else {
			next.Content = existingContent
		}
		next.ScopeKind = rel.ScopeKind
		next.WorkspaceID = cloneUUIDPtrValue(rel.WorkspaceID)
		next.ProjectID = cloneUUIDPtrValue(rel.ProjectID)
		next.ScopeKey = rel.ScopeKey
		next.Rev = existing.Rev + 1
		next.SourceVersion = existing.SourceVersion + 1
		next.UpdatedBy = rel.UpdatedBy
		next.UpdatedAt = rel.UpdatedAt
		next.SyncStatus = SyncStatusPending
		next.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
		next.SyncEventID = nil
		stream := "release:" + next.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, next.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newReleaseEventRecord(next, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		next.SyncEventID = &eventID
		_, err = q.Exec(ctx, `
			UPDATE collab.release SET number = $1, name = $2, parent_id = $3::uuid, main_branch = $4, target_branch = $5, must_merge = $6,
				scope_kind = $7, workspace_id = $8::uuid, project_id = $9::uuid, scope_key = $10::uuid,
				rev = rev + 1, updated_by = $11::uuid, updated_at = $12, source_version = source_version + 1,
				sync_status = $13, sync_event_id = $14::uuid
			WHERE id = $15::uuid AND tenant_id = $16::uuid`,
			next.Number, next.Name, uuidPtrArg(next.ParentID), next.Main, next.Target, next.MustMerge,
			string(next.ScopeKind), uuidPtrArg(next.WorkspaceID), uuidPtrArg(next.ProjectID), uuidArg(next.ScopeKey),
			uuidArg(next.UpdatedBy), next.UpdatedAt, next.SyncStatus, uuidArg(eventID), uuidArg(next.ID), uuidArg(next.TenantID))
		if err != nil {
			return mapPeoplePGError(err, uniqueErr)
		}
		if replaceContent {
			if aerr := replaceReleaseContentTx(ctx, q, next); aerr != nil {
				return aerr
			}
		} else if next.ScopeKind != existing.ScopeKind || !uuidPtrEqual(next.WorkspaceID, existing.WorkspaceID) || !uuidPtrEqual(next.ProjectID, existing.ProjectID) || next.ScopeKey != existing.ScopeKey {
			_, err = q.Exec(ctx, `
				UPDATE collab.release_content SET scope_kind = $1, workspace_id = $2::uuid, project_id = $3::uuid, scope_key = $4::uuid, updated_by = $5::uuid, updated_at = $6
				WHERE tenant_id = $7::uuid AND release_id = $8::uuid`,
				string(next.ScopeKind), uuidPtrArg(next.WorkspaceID), uuidPtrArg(next.ProjectID), uuidArg(next.ScopeKey),
				uuidArg(next.UpdatedBy), next.UpdatedAt, uuidArg(next.TenantID), uuidArg(next.ID))
			if err != nil {
				return mapPeoplePGError(err, nil)
			}
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		updated = cloneRelease(next)
		return nil
	})
	if aerr != nil {
		return Release{}, aerr
	}
	return updated, nil
}

func (s *PGPlanningStore) TransitionRelease(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Release, *Error) {
	var updated Release
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		row := q.QueryRow(ctx, `SELECT `+releaseSelectColumns+` FROM collab.release WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(id), uuidArg(tenantID))
		existing, err := scanReleaseRow(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if existing.ArchivedAt != nil {
			return ErrInvalidField("state", "release is archived")
		}
		if existing.State == to || !validReleaseTransition(existing.State, to) {
			return ErrInvalidEdge("invalid release state transition from " + existing.State + " to " + to)
		}
		if to == ReleaseStatusClosed && existing.MustMerge {
			mb, found, aerr := getReleaseMergeBackWith(ctx, q, existing.TenantID, existing.ID)
			if aerr != nil {
				return aerr
			}
			if !found || !mergeBackComplete(mb, existing.Main) {
				return ErrMergeRequired("release must complete merge-back before closing")
			}
			fresh, ferr := releaseProjectionFreshTx(ctx, q, existing.TenantID, existing.ID, existing.SourceVersion)
			if ferr != nil {
				return ferr
			}
			if !fresh {
				return ErrMergeRequired("release merge-back projection is stale; retry after sync")
			}
		}
		content, aerr := loadReleaseContent(ctx, q, existing.TenantID, existing.ID)
		if aerr != nil {
			return aerr
		}
		next := cloneRelease(existing)
		next.Content = content
		next.State = to
		var publishedAt, closedAt *time.Time
		if to == ReleaseStatusPublished && existing.PublishedAt == nil {
			v := now
			publishedAt = &v
		}
		if to == ReleaseStatusClosed {
			v := now
			closedAt = &v
		}
		if publishedAt != nil {
			next.PublishedAt = publishedAt
		}
		if closedAt != nil {
			next.ClosedAt = closedAt
		}
		next.Rev = existing.Rev + 1
		next.SourceVersion = existing.SourceVersion + 1
		next.UpdatedBy = actor
		next.UpdatedAt = now
		next.SyncStatus = SyncStatusPending
		next.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
		next.SyncEventID = nil
		stream := "release:" + next.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, next.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newReleaseEventRecord(next, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		next.SyncEventID = &eventID
		_, err = q.Exec(ctx, `
			UPDATE collab.release SET state = $1, published_at = $2, closed_at = $3, rev = rev + 1, source_version = source_version + 1,
				updated_by = $4::uuid, updated_at = $5, sync_status = $6, sync_event_id = $7::uuid
			WHERE id = $8::uuid AND tenant_id = $9::uuid`,
			next.State, nullableTimeArg(next.PublishedAt), nullableTimeArg(next.ClosedAt), uuidArg(actor), now, next.SyncStatus, uuidArg(eventID), uuidArg(next.ID), uuidArg(next.TenantID))
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		updated = cloneRelease(next)
		return nil
	})
	if aerr != nil {
		return Release{}, aerr
	}
	return updated, nil
}

func (s *PGPlanningStore) ArchiveRelease(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Release, *Error) {
	var updated Release
	aerr := s.withTx(ctx, func(q pgx.Tx) *Error {
		row := q.QueryRow(ctx, `SELECT `+releaseSelectColumns+` FROM collab.release WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(id), uuidArg(tenantID))
		existing, err := scanReleaseRow(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		content, aerr := loadReleaseContent(ctx, q, existing.TenantID, existing.ID)
		if aerr != nil {
			return aerr
		}
		existing.Content = content
		if existing.ArchivedAt != nil {
			updated = cloneRelease(existing)
			return nil
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		next := cloneRelease(existing)
		archivedAt := now
		next.ArchivedAt = &archivedAt
		next.Rev = existing.Rev + 1
		next.SourceVersion = existing.SourceVersion + 1
		next.UpdatedBy = actor
		next.UpdatedAt = now
		next.SyncStatus = SyncStatusPending
		next.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
		next.SyncEventID = nil
		stream := "release:" + next.ID.String()
		seq, aerr := nextStreamSeq(ctx, q, next.TenantID, PlanningSourceDemand, stream)
		if aerr != nil {
			return aerr
		}
		record, aerr := newReleaseEventRecord(next, event, seq)
		if aerr != nil {
			return aerr
		}
		eventID := record.ID
		next.SyncEventID = &eventID
		_, err = q.Exec(ctx, `
			UPDATE collab.release SET archived_at = $1, rev = rev + 1, source_version = source_version + 1,
				updated_by = $2::uuid, updated_at = $3, sync_status = $4, sync_event_id = $5::uuid
			WHERE id = $6::uuid AND tenant_id = $7::uuid`,
			now, uuidArg(actor), now, next.SyncStatus, uuidArg(eventID), uuidArg(next.ID), uuidArg(next.TenantID))
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := appendPlanningEventTx(ctx, q, record); aerr != nil {
			return aerr
		}
		updated = cloneRelease(next)
		return nil
	})
	if aerr != nil {
		return Release{}, aerr
	}
	return updated, nil
}
