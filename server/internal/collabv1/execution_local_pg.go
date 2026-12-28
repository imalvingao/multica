package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const mergeBackSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, release_id::text, source_branch, target_branch, COALESCE(commit_sha, ''), COALESCE(pr_id::text, ''), status,
	COALESCE(proof_json::text, ''), COALESCE(updated_by::text, ''), updated_at`

const (
	executionEventSource              = "execution"
	localStoryProjectionObjectIter    = "iteration"
	localStoryProjectionObjectRel     = "release"
	localStoryProjectionLockNamespace = "collab.execution.story_bindings"
)

func lockExecutionAdvisoryXact(ctx context.Context, q PeopleDB, lockKey string) *Error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func executionStreamLockKey(tenantID, stream string) string {
	return tenantID + "|" + executionEventSource + "|" + stream
}

func localStoryProjectionLockKey(tenantID, objectType, targetID string) string {
	return tenantID + "|" + localStoryProjectionLockNamespace + "|" + objectType + "|" + targetID
}

// lockLocalStoryProjectionKey serializes first-projection creation and story
// link/progress mutations for one tenant object before either side attempts a
// projection row lock or insert. The lock is transaction-scoped and reentrant
// within the same transaction.
func lockLocalStoryProjectionKey(ctx context.Context, q PeopleDB, tenantID, objectType, targetID string) *Error {
	return lockExecutionAdvisoryXact(ctx, q, localStoryProjectionLockKey(tenantID, objectType, targetID))
}

func nullableStringArg(p *string) any {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil
	}
	return *p
}

func scanMergeBackRow(row rowScanner) (MergeBackRecord, error) {
	var (
		rec                                     MergeBackRecord
		id, tenant, scopeKind, ws, proj, sk     string
		releaseID, source, target, commit, prID string
		proofRaw, actor                         string
		status                                  string
		updatedAt                               time.Time
	)
	if err := row.Scan(&id, &tenant, &scopeKind, &ws, &proj, &sk, &rec.Rev, &releaseID, &source, &target,
		&commit, &prID, &status, &proofRaw, &actor, &updatedAt); err != nil {
		return MergeBackRecord{}, err
	}
	rec.ID = id
	rec.ReleaseID = releaseID
	rec.Status = status
	rec.Source = source
	rec.Target = target
	if commit != "" {
		rec.Commit = cloneStringPtrValue(&commit)
	}
	if prID != "" {
		rec.PR = cloneStringPtrValue(&prID)
	}
	if proofRaw != "" && proofRaw != "null" {
		var p Proof
		if err := json.Unmarshal([]byte(proofRaw), &p); err == nil && (p.Type != "" || p.Ref != "") {
			rec.Proof = &p
		}
	}
	rec.Actor = actor
	rec.UpdatedAt = updatedAt.UTC()
	scope, err := scannedSharedScope(tenant, scopeKind, ws, proj, sk)
	if err != nil {
		return MergeBackRecord{}, err
	}
	rec.Scope = contractScopeFromShared(scope)
	return rec, nil
}

func (s *PGSyncStore) GetExecutionIteration(ctx context.Context, tenantID, id uuid.UUID) (IterationProjection, *Error) {
	if s == nil || s.db == nil {
		return IterationProjection{}, ErrInternal()
	}
	row := s.db.QueryRow(ctx, `SELECT `+iterationProjectionSelectColumns+` FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, uuidArg(tenantID), uuidArg(id))
	proj, err := scanIterationProjection(row)
	if err != nil {
		return IterationProjection{}, mapPeoplePGError(err, nil)
	}
	return proj, nil
}

func (s *PGSyncStore) GetExecutionRelease(ctx context.Context, tenantID, id uuid.UUID) (ReleaseProjection, *Error) {
	if s == nil || s.db == nil {
		return ReleaseProjection{}, ErrInternal()
	}
	row := s.db.QueryRow(ctx, `SELECT `+releaseProjectionSelectColumns+` FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, uuidArg(tenantID), uuidArg(id))
	proj, err := scanReleaseProjection(row)
	if err != nil {
		return ReleaseProjection{}, mapPeoplePGError(err, nil)
	}
	return proj, nil
}

func getReleaseMergeBackWith(ctx context.Context, q PeopleDB, tenantID, releaseID uuid.UUID) (MergeBackRecord, bool, *Error) {
	row := q.QueryRow(ctx, `SELECT `+mergeBackSelectColumns+` FROM collab.merge_back WHERE tenant_id = $1::uuid AND release_id = $2::uuid`, uuidArg(tenantID), uuidArg(releaseID))
	rec, err := scanMergeBackRow(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return MergeBackRecord{}, false, nil
		}
		return MergeBackRecord{}, false, mapPeoplePGError(err, nil)
	}
	return rec, true, nil
}

func (s *PGSyncStore) GetReleaseMergeBack(ctx context.Context, tenantID, releaseID uuid.UUID) (MergeBackRecord, bool, *Error) {
	if s == nil || s.db == nil {
		return MergeBackRecord{}, false, ErrInternal()
	}
	return getReleaseMergeBackWith(ctx, s.db, tenantID, releaseID)
}

func (s *PGSyncStore) RecordReleaseMergeBack(ctx context.Context, in MergeBackWriteInput) (MergeBackRecord, *Error) {
	if s == nil || s.db == nil {
		return MergeBackRecord{}, ErrInternal()
	}
	if in.Now.IsZero() {
		in.Now = time.Now().UTC()
	}
	now := in.Now.UTC()
	var out MergeBackRecord
	aerr := pgSyncWithTx(ctx, s.db, func(tx pgx.Tx) *Error {
		// Match the sync worker lock order: per-stream advisory lock first, then
		// the per-target story-binding advisory lock, then projection/master rows.
		if aerr := lockExecutionAdvisoryXact(ctx, tx, executionStreamLockKey(in.TenantID.String(), "release:"+in.ReleaseID.String())); aerr != nil {
			return aerr
		}
		if aerr := lockLocalStoryProjectionKey(ctx, tx, in.TenantID.String(), localStoryProjectionObjectRel, in.ReleaseID.String()); aerr != nil {
			return aerr
		}
		proj, err := scanReleaseProjection(tx.QueryRow(ctx, `SELECT `+releaseProjectionSelectColumns+` FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, uuidArg(in.TenantID), uuidArg(in.ReleaseID)))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrSyncUnavailable("release projection is unavailable; retry after sync")
			}
			return ErrInternal()
		}
		if proj.ArchivedAt != nil {
			return ErrInvalidEdge("release projection is archived")
		}
		var masterSource int64
		var archivedAt pgtype.Timestamptz
		err = tx.QueryRow(ctx, `SELECT source_version, archived_at FROM collab.release WHERE tenant_id = $1::uuid AND id = $2::uuid FOR SHARE`, uuidArg(in.TenantID), uuidArg(in.ReleaseID)).Scan(&masterSource, &archivedAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound()
			}
			return ErrInternal()
		}
		if archivedAt.Valid {
			return ErrInvalidEdge("release is archived")
		}
		if masterSource != in.ReleaseSourceVersion {
			return ErrRevConflict("release changed; reload and retry")
		}
		if !releaseProjectionFresh(proj, masterSource) {
			return ErrSyncUnavailable("release projection is stale; retry after sync")
		}
		rec := MergeBackRecord{
			Scope:     in.Scope,
			ReleaseID: in.ReleaseID.String(),
			Status:    in.Status,
			Source:    in.Source,
			Target:    in.Target,
			Commit:    cloneStringPtrValue(in.Commit),
			PR:        cloneStringPtrValue(in.PR),
			Proof:     cloneProofPtr(in.Proof),
			Actor:     in.Actor.String(),
			UpdatedAt: now,
		}
		var existingID, existingStatus string
		var existingRev int64
		err = tx.QueryRow(ctx, `SELECT id::text, status, rev FROM collab.merge_back WHERE tenant_id = $1::uuid AND release_id = $2::uuid FOR UPDATE`, uuidArg(in.TenantID), uuidArg(in.ReleaseID)).Scan(&existingID, &existingStatus, &existingRev)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ErrInternal()
		}
		var proofJSON any
		if rec.Proof != nil {
			raw, mErr := json.Marshal(rec.Proof)
			if mErr != nil {
				return ErrInternal()
			}
			proofJSON = string(raw)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			rec.ID = uuid.NewString()
			rec.Rev = 1
			if _, err := tx.Exec(ctx, `INSERT INTO collab.merge_back (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
				created_by, updated_by, created_at, updated_at,
				release_id, source_branch, target_branch, commit_sha, pr_id, status, proof_json
			) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
				$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
				$9::uuid, $10::text, $11::text, $12::text, $13::uuid, $14::text, $15::jsonb)`,
				rec.ID, in.TenantID, string(in.Scope.Kind), nullableScopeUUID(in.Scope.WorkspaceID), nullableScopeUUID(in.Scope.ProjectID), in.Scope.ScopeKey(),
				nullableScopeUUID(in.Actor.String()), now, in.ReleaseID, rec.Source, rec.Target,
				nullableStringArg(rec.Commit), nullableStringArg(rec.PR), rec.Status, proofJSON); err != nil {
				return mapPeoplePGError(err, nil)
			}
		} else {
			if mergeBackStatusRank(rec.Status) < mergeBackStatusRank(existingStatus) {
				return ErrInvalidEdge("merge-back status cannot move backwards")
			}
			rec.ID = existingID
			rec.Rev = existingRev + 1
			if _, err := tx.Exec(ctx, `UPDATE collab.merge_back SET
				source_branch = $3::text, target_branch = $4::text, commit_sha = $5::text, pr_id = $6::uuid,
				status = $7::text, proof_json = $8::jsonb, rev = rev + 1, updated_by = $9::uuid, updated_at = $10::timestamptz
				WHERE tenant_id = $1::uuid AND release_id = $2::uuid`,
				in.TenantID, in.ReleaseID, rec.Source, rec.Target, nullableStringArg(rec.Commit), nullableStringArg(rec.PR),
				rec.Status, proofJSON, nullableScopeUUID(in.Actor.String()), now); err != nil {
				return mapPeoplePGError(err, nil)
			}
		}
		// Update only execution-owned local fields on the projection.
		mbJSON, mErr := json.Marshal(mergeBackViewFromRecord(rec))
		if mErr != nil {
			return ErrInternal()
		}
		if _, err := tx.Exec(ctx, `UPDATE collab.execution_release_projection
			SET local = jsonb_set(COALESCE(local, '{}'::jsonb), '{merge_back}', $3::jsonb, true)
			WHERE tenant_id = $1::uuid AND id = $2::uuid`, uuidArg(in.TenantID), uuidArg(in.ReleaseID), string(mbJSON)); err != nil {
			return ErrInternal()
		}
		if aerr := insertMergeBackEventTx(ctx, tx, in, rec, proj, now); aerr != nil {
			return aerr
		}
		out = rec
		return nil
	})
	if aerr != nil {
		return MergeBackRecord{}, aerr
	}
	return out, nil
}

func insertMergeBackEventTx(ctx context.Context, tx pgx.Tx, in MergeBackWriteInput, rec MergeBackRecord, proj ReleaseProjection, now time.Time) *Error {
	actor := map[string]any{"type": in.ActorType, "id": in.Actor.String()}
	if actor["type"] == "" || actor["type"] == nil {
		actor["type"] = "user"
	}
	if in.ActorType == "agent" && strings.TrimSpace(in.TaskID) != "" {
		if _, err := uuid.Parse(in.TaskID); err == nil {
			actor["task_id"] = strings.TrimSpace(in.TaskID)
		}
	}
	baselineIDs := []string{}
	for _, ref := range proj.Content {
		if ref.Kind == "baseline" {
			baselineIDs = append(baselineIDs, ref.ID.String())
		}
	}
	sort.Strings(baselineIDs)
	var storyID any
	var issueID any
	var linkedStory, linkedIssue string
	// Resolve the effective release link from active (non-archived) stories so
	// historical archived links never attach stale story/issue IDs to the event.
	err := tx.QueryRow(ctx, `SELECT wl.story_id::text,
		COALESCE((SELECT i.issue_id::text FROM collab.work_link i
			JOIN collab.story si ON si.id = i.story_id AND si.tenant_id = i.tenant_id
			WHERE i.tenant_id = wl.tenant_id AND i.story_id = wl.story_id
			  AND i.issue_id IS NOT NULL AND i.is_primary AND si.archived_at IS NULL
			ORDER BY i.updated_at DESC, i.id ASC LIMIT 1), '')
		FROM collab.work_link wl
		JOIN collab.story s ON s.id = wl.story_id AND s.tenant_id = wl.tenant_id
		WHERE wl.tenant_id = $1::uuid AND wl.release_id = $2::uuid AND s.archived_at IS NULL
		ORDER BY wl.story_id ASC, wl.id ASC LIMIT 1`, uuidArg(in.TenantID), uuidArg(in.ReleaseID)).Scan(&linkedStory, &linkedIssue)
	if err == nil && linkedStory != "" {
		storyID = linkedStory
		if linkedIssue != "" {
			issueID = linkedIssue
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ErrInternal()
	}
	var prID any
	if rec.PR != nil {
		prID = *rec.PR
	}
	var commit any
	if rec.Commit != nil {
		commit = *rec.Commit
	}
	var proof any
	if rec.Proof != nil {
		proof = cloneProofPtr(rec.Proof)
	}
	payload := map[string]any{
		"release_id":     rec.ReleaseID,
		"baseline_ids":   baselineIDs,
		"story_id":       storyID,
		"issue_id":       issueID,
		"pr_id":          prID,
		"source":         rec.Source,
		"target":         rec.Target,
		"commit":         commit,
		"status":         rec.Status,
		"proof":          proof,
		"source_version": rec.Rev,
	}
	refs := map[string]any{"release_id": rec.ReleaseID}
	if prID != nil {
		refs["pr_id"] = prID
	}
	if issueID != nil {
		refs["issue_id"] = issueID
	}
	actorJSON, _ := json.Marshal(actor)
	refsJSON, _ := json.Marshal(refs)
	payloadJSON, _ := json.Marshal(payload)
	stream := "release:" + rec.ReleaseID
	// RecordReleaseMergeBack holds the per-(tenant, source, stream) advisory
	// lock for the whole merge transaction, matching sync worker stream locking.
	var seq int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event WHERE tenant_id = $1::uuid AND source = $2 AND stream = $3`, uuidArg(in.TenantID), executionEventSource, stream).Scan(&seq); err != nil {
		return ErrInternal()
	}
	_, err = tx.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload, trace_id
	) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, 'delivery.merge.changed', $11::jsonb, $12::text, $13::jsonb, $8::timestamptz, $14::jsonb, $15::text)`,
		uuid.NewString(), in.TenantID, string(in.Scope.Kind), nullableScopeUUID(in.Scope.WorkspaceID), nullableScopeUUID(in.Scope.ProjectID), in.Scope.ScopeKey(),
		nullableScopeUUID(in.Actor.String()), now, stream, seq, string(actorJSON), executionEventSource, string(refsJSON), string(payloadJSON), in.TraceID)
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func (s *PGSyncStore) SetReleaseAcceptanceSummary(ctx context.Context, tenantID, releaseID uuid.UUID, summary AcceptanceSummaryView) (AcceptanceSummaryView, *Error) {
	if s == nil || s.db == nil {
		return AcceptanceSummaryView{}, ErrInternal()
	}
	raw, err := json.Marshal(map[string]any{
		"result":     summary.Result,
		"round":      summary.Round,
		"updated_at": summary.UpdatedAt,
	})
	if err != nil {
		return AcceptanceSummaryView{}, ErrInternal()
	}
	tag, err := s.db.Exec(ctx, `UPDATE collab.execution_release_projection
		SET local = jsonb_set(COALESCE(local, '{}'::jsonb), '{acceptance_summary}', $3::jsonb, true)
		WHERE tenant_id = $1::uuid AND id = $2::uuid AND archived_at IS NULL`, uuidArg(tenantID), uuidArg(releaseID), string(raw))
	if err != nil {
		return AcceptanceSummaryView{}, mapPeoplePGError(err, nil)
	}
	if tag.RowsAffected() == 0 {
		return AcceptanceSummaryView{}, ErrNotFound()
	}
	return summary, nil
}

// ---- story binding local projection helpers ----

const localStoryBindingsManagedKey = "_story_bindings_managed"

func lockLocalStoryProjection(ctx context.Context, q PeopleDB, table, tenantID, targetID string) (bool, bool, *Error) {
	tenantUUID, err := uuid.Parse(tenantID)
	if err != nil {
		return false, false, ErrInternal()
	}
	var managed bool
	err = q.QueryRow(ctx, `SELECT COALESCE(local->>'`+localStoryBindingsManagedKey+`', '') = 'true'
		FROM collab.`+table+` WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, uuidArg(tenantUUID), targetID).Scan(&managed)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, nil
		}
		return false, false, mapPeoplePGError(err, nil)
	}
	return true, managed, nil
}

func storyLocalBindingsForTarget(ctx context.Context, q PeopleDB, tenantID, column, targetID string) ([]string, int, int, *Error) {
	tenantUUID, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, 0, 0, ErrInternal()
	}
	rows, err := q.Query(ctx, `SELECT wl.story_id::text, s.progress
		FROM collab.work_link wl
		JOIN collab.story s ON s.id = wl.story_id AND s.tenant_id = wl.tenant_id
		WHERE wl.tenant_id = $1::uuid AND wl.`+column+` = $2::uuid AND s.archived_at IS NULL
		ORDER BY wl.story_id ASC`, uuidArg(tenantUUID), targetID)
	if err != nil {
		return nil, 0, 0, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	ids := []string{}
	total := 0
	done := 0
	for rows.Next() {
		var storyID string
		var progress int
		if err := rows.Scan(&storyID, &progress); err != nil {
			return nil, 0, 0, ErrInternal()
		}
		ids = append(ids, storyID)
		total++
		if progress >= 100 {
			done++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, mapPeoplePGError(err, nil)
	}
	return ids, total, done, nil
}

func storyTargetHasAnyLinks(ctx context.Context, q PeopleDB, tenantID, column, targetID string) (bool, *Error) {
	tenantUUID, err := uuid.Parse(tenantID)
	if err != nil {
		return false, ErrInternal()
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collab.work_link
		WHERE tenant_id = $1::uuid AND `+column+` = $2::uuid)`, uuidArg(tenantUUID), targetID).Scan(&exists); err != nil {
		return false, mapPeoplePGError(err, nil)
	}
	return exists, nil
}

func writeIterationLocalStoryData(ctx context.Context, q PeopleDB, tenantID, iterationID string, ids []string, total, done int) *Error {
	tenantUUID, err := uuid.Parse(tenantID)
	if err != nil {
		return ErrInternal()
	}
	if ids == nil {
		ids = []string{}
	}
	idsJSON, _ := json.Marshal(ids)
	progressJSON, _ := json.Marshal(map[string]any{"total": total, "done": done})
	if _, err := q.Exec(ctx, `UPDATE collab.execution_iteration_projection
		SET local = jsonb_set(jsonb_set(jsonb_set(COALESCE(local, '{}'::jsonb), '{story_ids}', $3::jsonb, true), '{progress}', $4::jsonb, true), '{`+localStoryBindingsManagedKey+`}', 'true'::jsonb, true)
		WHERE tenant_id = $1::uuid AND id = $2::uuid`, uuidArg(tenantUUID), iterationID, string(idsJSON), string(progressJSON)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func writeReleaseLocalStoryData(ctx context.Context, q PeopleDB, tenantID, releaseID string, ids []string, total, done int) *Error {
	tenantUUID, err := uuid.Parse(tenantID)
	if err != nil {
		return ErrInternal()
	}
	if ids == nil {
		ids = []string{}
	}
	idsJSON, _ := json.Marshal(ids)
	progressJSON, _ := json.Marshal(map[string]any{"total": total, "done": done})
	if _, err := q.Exec(ctx, `UPDATE collab.execution_release_projection
		SET local = jsonb_set(jsonb_set(jsonb_set(COALESCE(local, '{}'::jsonb), '{story_ids}', $3::jsonb, true), '{progress}', $4::jsonb, true), '{`+localStoryBindingsManagedKey+`}', 'true'::jsonb, true)
		WHERE tenant_id = $1::uuid AND id = $2::uuid`, uuidArg(tenantUUID), releaseID, string(idsJSON), string(progressJSON)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

// refreshIterationLocalStoryDataLocked locks the target projection row before
// aggregating links so concurrent story updates, archives, and link changes
// serialize on the projection instead of overwriting each other's aggregate.
func refreshIterationLocalStoryDataLocked(ctx context.Context, q PeopleDB, tenantID, iterationID string, preserveUnmanagedEmpty bool) *Error {
	exists, managed, aerr := lockLocalStoryProjection(ctx, q, "execution_iteration_projection", tenantID, iterationID)
	if aerr != nil {
		return aerr
	}
	if !exists {
		return nil
	}
	ids, total, done, aerr := storyLocalBindingsForTarget(ctx, q, tenantID, "iteration_id", iterationID)
	if aerr != nil {
		return aerr
	}
	if preserveUnmanagedEmpty && total == 0 && !managed {
		hasLinks, aerr := storyTargetHasAnyLinks(ctx, q, tenantID, "iteration_id", iterationID)
		if aerr != nil {
			return aerr
		}
		if !hasLinks {
			return nil
		}
	}
	return writeIterationLocalStoryData(ctx, q, tenantID, iterationID, ids, total, done)
}

func refreshReleaseLocalStoryDataLocked(ctx context.Context, q PeopleDB, tenantID, releaseID string, preserveUnmanagedEmpty bool) *Error {
	exists, managed, aerr := lockLocalStoryProjection(ctx, q, "execution_release_projection", tenantID, releaseID)
	if aerr != nil {
		return aerr
	}
	if !exists {
		return nil
	}
	ids, total, done, aerr := storyLocalBindingsForTarget(ctx, q, tenantID, "release_id", releaseID)
	if aerr != nil {
		return aerr
	}
	if preserveUnmanagedEmpty && total == 0 && !managed {
		hasLinks, aerr := storyTargetHasAnyLinks(ctx, q, tenantID, "release_id", releaseID)
		if aerr != nil {
			return aerr
		}
		if !hasLinks {
			return nil
		}
	}
	return writeReleaseLocalStoryData(ctx, q, tenantID, releaseID, ids, total, done)
}

func refreshIterationLocalStoryData(ctx context.Context, q PeopleDB, tenantID, iterationID string) *Error {
	return refreshIterationLocalStoryDataLocked(ctx, q, tenantID, iterationID, false)
}

func refreshReleaseLocalStoryData(ctx context.Context, q PeopleDB, tenantID, releaseID string) *Error {
	return refreshReleaseLocalStoryDataLocked(ctx, q, tenantID, releaseID, false)
}

// refreshLocalStoryDataIfLinked refreshes local story bindings while preserving
// pre-existing local data for targets never managed by story links. Once local
// story data has been managed (or has historical link rows), clearing the last
// linked story resets story_ids/progress to empty/zero.
func refreshIterationLocalStoryDataIfLinked(ctx context.Context, q PeopleDB, tenantID, iterationID string) *Error {
	return refreshIterationLocalStoryDataLocked(ctx, q, tenantID, iterationID, true)
}

func refreshReleaseLocalStoryDataIfLinked(ctx context.Context, q PeopleDB, tenantID, releaseID string) *Error {
	return refreshReleaseLocalStoryDataLocked(ctx, q, tenantID, releaseID, true)
}

// lockStoryTargetProjectionsTx acquires per-target advisory locks in a single
// deterministic order (sorted iteration IDs, then sorted release IDs), then
// the matching projection row locks. Sync workers and merge writes take the
// same advisory lock before creating or locking a projection, so a first
// projection insert and a concurrent story binding serialize even when no
// projection row exists yet. All target projection locks use
// projection-before-master order.
func lockStoryTargetProjectionsTx(ctx context.Context, q PeopleDB, tenantID string, iterationIDs, releaseIDs []string) *Error {
	iters := uniqueSortedStrings(iterationIDs)
	rels := uniqueSortedStrings(releaseIDs)
	for _, id := range iters {
		if aerr := lockLocalStoryProjectionKey(ctx, q, tenantID, localStoryProjectionObjectIter, id); aerr != nil {
			return aerr
		}
	}
	for _, id := range rels {
		if aerr := lockLocalStoryProjectionKey(ctx, q, tenantID, localStoryProjectionObjectRel, id); aerr != nil {
			return aerr
		}
	}
	for _, id := range iters {
		if _, _, aerr := lockLocalStoryProjection(ctx, q, "execution_iteration_projection", tenantID, id); aerr != nil {
			return aerr
		}
	}
	for _, id := range rels {
		if _, _, aerr := lockLocalStoryProjection(ctx, q, "execution_release_projection", tenantID, id); aerr != nil {
			return aerr
		}
	}
	return nil
}

func uniqueSortedStrings(values []string) []string {
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		if v != "" {
			set[v] = struct{}{}
		}
	}
	return sortedStringKeys(set)
}

func storyLinkedTargetIDsTx(ctx context.Context, q PeopleDB, tenantID, storyID string) ([]string, []string, *Error) {
	tenantUUID, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, nil, ErrInternal()
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT COALESCE(iteration_id::text, ''), COALESCE(release_id::text, '')
		FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid`, uuidArg(tenantUUID), storyID)
	if err != nil {
		return nil, nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	iterSet := map[string]struct{}{}
	relSet := map[string]struct{}{}
	for rows.Next() {
		var iterID, relID string
		if err := rows.Scan(&iterID, &relID); err != nil {
			return nil, nil, ErrInternal()
		}
		if iterID != "" {
			iterSet[iterID] = struct{}{}
		}
		if relID != "" {
			relSet[relID] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, mapPeoplePGError(err, nil)
	}
	return sortedStringKeys(iterSet), sortedStringKeys(relSet), nil
}

func sortedStringKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func refreshStoryLocalTargets(ctx context.Context, q PeopleDB, tenantID string, iterationIDs, releaseIDs []string) *Error {
	for _, id := range iterationIDs {
		if aerr := refreshIterationLocalStoryData(ctx, q, tenantID, id); aerr != nil {
			return aerr
		}
	}
	for _, id := range releaseIDs {
		if aerr := refreshReleaseLocalStoryData(ctx, q, tenantID, id); aerr != nil {
			return aerr
		}
	}
	return nil
}

// releaseProjectionFreshTx reports whether the execution projection for a
// release is current at the supplied demand master source version.
func releaseProjectionFreshTx(ctx context.Context, q PeopleDB, tenantID, releaseID uuid.UUID, sourceVersion int64) (bool, *Error) {
	proj, err := scanReleaseProjection(q.QueryRow(ctx, `SELECT `+releaseProjectionSelectColumns+` FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, uuidArg(tenantID), uuidArg(releaseID)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, ErrInternal()
	}
	return releaseProjectionFresh(proj, sourceVersion), nil
}
