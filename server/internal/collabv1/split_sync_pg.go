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
)

// PGSplitSync implements the two-hop state synchronization against the
// isolated collab schema. Methods join the active transaction when ctx carries
// one so story/epic writes and the derived state, progress row and process
// event commit or roll back atomically.
type PGSplitSync struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGSplitSync(db PGExecutor) *PGSplitSync {
	tx, _ := db.(PGTxBeginner)
	return &PGSplitSync{db: bindTxDB(db), tx: tx}
}

// withSyncTx joins the active transaction carried by ctx, or opens a local
// transaction when called outside a request transaction.
func (s *PGSplitSync) withSyncTx(ctx context.Context, fn func(context.Context) *Error) *Error {
	if contextTxFrom(ctx) != nil || s == nil || s.tx == nil {
		return fn(ctx)
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil || tx == nil {
		return ErrInternal()
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()
	if aerr := fn(withContextTx(ctx, tx)); aerr != nil {
		return aerr
	}
	if err := tx.Commit(ctx); err != nil {
		return ErrInternal()
	}
	committed = true
	return nil
}

var _ SplitStateSync = (*PGSplitSync)(nil)

// PGSplitProgressReader reads projected split progress for trace responses.
type PGSplitProgressReader struct {
	db PGExecutor
}

func NewPGSplitProgressReader(db PGExecutor) *PGSplitProgressReader {
	return &PGSplitProgressReader{db: bindTxDB(db)}
}

func (r *PGSplitProgressReader) GetProgress(ctx context.Context, tenantID, kind, subjectID, baselineID string) (SplitProgressRecord, bool, *Error) {
	if r == nil || r.db == nil || !ValidUUID(tenantID) || !ValidUUID(subjectID) || !ValidUUID(baselineID) {
		return SplitProgressRecord{}, false, nil
	}
	var rec SplitProgressRecord
	var scopeKey string
	err := r.db.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
		rev, kind, subject_id::text, baseline_id::text, value, COALESCE(source_event::text, ''), policy_rev, updated_at
		FROM collab.split_progress
		WHERE tenant_id = $1::uuid AND kind = $2::text AND subject_id = $3::uuid AND baseline_id = $4::uuid
		ORDER BY updated_at DESC, rev DESC LIMIT 1`,
		tenantID, kind, subjectID, baselineID).Scan(
		&rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.Kind, &rec.SubjectID, &rec.BaselineID, &rec.Value, &rec.SourceEvent, &rec.PolicyRev, &rec.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitProgressRecord{}, false, nil
	}
	if err != nil {
		return SplitProgressRecord{}, false, ErrInternal()
	}
	return rec, true, nil
}

var _ SplitProgressReader = (*PGSplitProgressReader)(nil)

func (s *PGSplitSync) policyFor(ctx context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error) {
	if !ValidUUID(templateID) {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	reader := NewPGSplitPolicyReader(s.db)
	rev, cfg, err := reader.LatestPolicy(ctx, tenantID, templateID)
	if err != nil {
		return 0, SplitPolicyConfig{}, err
	}
	if rev < 1 {
		rev = SplitDefaultPolicyRev
	}
	return rev, splitResolvePolicy(cfg), nil
}

type pgSplitEpicRow struct {
	ID            string
	Scope         Scope
	RequirementID string
	BaselineID    string
	State         string
	Archived      bool
}

func (s *PGSplitSync) loadEpicForSync(ctx context.Context, tenantID, epicID string) (pgSplitEpicRow, bool, *Error) {
	var row pgSplitEpicRow
	var scopeKey string
	err := s.db.QueryRow(ctx, `SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
		requirement_id::text, COALESCE(baseline_id::text, ''), state, archived_at IS NOT NULL
		FROM collab.epic WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, epicID, tenantID).Scan(
		&row.ID, &row.Scope.TenantID, &row.Scope.Kind, &row.Scope.WorkspaceID, &row.Scope.ProjectID, &scopeKey,
		&row.RequirementID, &row.BaselineID, &row.State, &row.Archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return pgSplitEpicRow{}, false, nil
	}
	if err != nil {
		return pgSplitEpicRow{}, false, ErrInternal()
	}
	return row, true, nil
}

func (s *PGSplitSync) loadRequirementForSync(ctx context.Context, tenantID, requirementID string) (RequirementRecord, bool, *Error) {
	var rec RequirementRecord
	var scopeKey string
	err := s.db.QueryRow(ctx, `SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
		template_id::text, COALESCE(current_baseline::text, ''), state, COALESCE(handover_lock_id::text, '')
		FROM collab.requirement WHERE id = $1::uuid AND tenant_id = $2::uuid`, requirementID, tenantID).Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.TemplateID, &rec.CurrentBaseline, &rec.State, &rec.HandoverLockID)
	if errors.Is(err, pgx.ErrNoRows) {
		return RequirementRecord{}, false, nil
	}
	if err != nil {
		return RequirementRecord{}, false, ErrInternal()
	}
	return rec, true, nil
}

// StoryChanged recomputes the epic from all active stories and the requirement
// from all active epics of the epic's fixed baseline.
func (s *PGSplitSync) StoryChanged(ctx context.Context, story StoryRecord, causeEventID, actor string, now time.Time) *Error {
	return s.withSyncTx(ctx, func(txctx context.Context) *Error {
		return s.storyChanged(txctx, story, causeEventID, actor, now)
	})
}

func (s *PGSplitSync) storyChanged(ctx context.Context, story StoryRecord, causeEventID, actor string, now time.Time) *Error {
	if s == nil || s.db == nil || !ValidUUID(story.EpicID) {
		return nil
	}
	if causeEventID == "" {
		causeEventID = uuid.NewString()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return s.recomputeEpic(ctx, story.Scope.TenantID, story.EpicID, causeEventID, actor, now)
}

// EpicChanged feeds a direct epic state change into the requirement hop.
func (s *PGSplitSync) EpicChanged(ctx context.Context, epic EpicRecord, causeEventID, actor string, now time.Time) *Error {
	return s.withSyncTx(ctx, func(txctx context.Context) *Error {
		return s.epicChanged(txctx, epic, causeEventID, actor, now)
	})
}

func (s *PGSplitSync) epicChanged(ctx context.Context, epic EpicRecord, causeEventID, actor string, now time.Time) *Error {
	if s == nil || s.db == nil || !ValidUUID(epic.ID) {
		return nil
	}
	if causeEventID == "" {
		causeEventID = uuid.NewString()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	row, ok, err := s.loadEpicForSync(ctx, epic.Scope.TenantID, epic.ID)
	if err != nil || !ok {
		return err
	}
	req, hasReq, rerr := s.loadRequirementForSync(ctx, epic.Scope.TenantID, row.RequirementID)
	if rerr != nil {
		return rerr
	}
	if hasReq && req.HandoverLockID != "" {
		return s.recordRequirementBlocked(ctx, epic.Scope.TenantID, row, req, SplitDefaultPolicyRev, causeEventID, actor, SplitSyncReasonHandoverLocked, now)
	}
	if row.Archived {
		// Archived epics are excluded from aggregation; refresh downstream.
		return s.requirementHop(ctx, epic.Scope.TenantID, row, row.RequirementID, causeEventID, actor, now, SplitDefaultPolicyRev, nil)
	}
	rev, cfg, perr := s.policyFor(ctx, epic.Scope.TenantID, req.TemplateID)
	if perr != nil {
		return perr
	}
	if !cfg.Enabled {
		return nil
	}
	if _, uerr := s.upsertProgress(ctx, pgSplitEpicRow{Scope: row.Scope, ID: row.ID, BaselineID: row.BaselineID},
		SplitKindEpic, row.ID, row.BaselineID, splitProgressValue(row.State, &cfg), causeEventID, rev, actor, now); uerr != nil {
		return uerr
	}
	return s.requirementHop(ctx, epic.Scope.TenantID, row, row.RequirementID, causeEventID, actor, now, rev, &cfg)
}

func (s *PGSplitSync) policyForForEpic(ctx context.Context, tenantID, requirementID string) (int64, SplitPolicyConfig, *Error) {
	req, ok, err := s.loadRequirementForSync(ctx, tenantID, requirementID)
	if err != nil {
		return 0, SplitPolicyConfig{}, err
	}
	if !ok {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	return s.policyFor(ctx, tenantID, req.TemplateID)
}

func (s *PGSplitSync) recomputeEpic(ctx context.Context, tenantID, epicID, causeEventID, actor string, now time.Time) *Error {
	row, ok, err := s.loadEpicForSync(ctx, tenantID, epicID)
	if err != nil || !ok || row.Archived {
		return err
	}
	req, hasReq, rerr := s.loadRequirementForSync(ctx, tenantID, row.RequirementID)
	if rerr != nil {
		return rerr
	}
	rev, cfg, perr := s.policyFor(ctx, tenantID, req.TemplateID)
	if perr != nil {
		return perr
	}
	if !cfg.Enabled {
		return nil
	}
	if hasReq && req.HandoverLockID != "" {
		return s.recordEpicBlocked(ctx, row, rev, causeEventID, actor, SplitSyncReasonHandoverLocked, now)
	}
	rows, qerr := s.db.Query(ctx, `SELECT id::text, state, COALESCE(state_linkage_json::text, '{}')
		FROM collab.story WHERE tenant_id = $1::uuid AND epic_id = $2::uuid AND archived_at IS NULL ORDER BY id ASC`,
		tenantID, row.ID)
	if qerr != nil {
		return ErrInternal()
	}
	defer rows.Close()
	stories := []StoryRecord{}
	for rows.Next() {
		var rec StoryRecord
		var linkageRaw string
		if serr := rows.Scan(&rec.ID, &rec.State, &linkageRaw); serr != nil {
			return ErrInternal()
		}
		if strings.TrimSpace(linkageRaw) != "" && linkageRaw != "null" {
			if jerr := json.Unmarshal([]byte(linkageRaw), &rec.StateLinkage); jerr != nil {
				return ErrInternal()
			}
		}
		stories = append(stories, rec)
	}
	if rerr := rows.Err(); rerr != nil {
		return ErrInternal()
	}
	rows.Close()
	if len(stories) == 0 {
		// Empty active set: clear derived display and keep the manual flow.
		if _, uerr := s.upsertProgress(ctx, pgSplitEpicRow{Scope: row.Scope, ID: row.ID, BaselineID: row.BaselineID},
			SplitKindEpic, row.ID, row.BaselineID, "", causeEventID, rev, actor, now); uerr != nil {
			return uerr
		}
		return s.requirementHop(ctx, tenantID, row, row.RequirementID, causeEventID, actor, now, rev, &cfg)
	}
	mapped := make([]string, 0, len(stories))
	for _, story := range stories {
		value, reason := splitMapStoryState(cfg, story)
		if reason != "" {
			_, _ = s.recordSyncEvent(ctx, SplitSyncEventRecord{
				CausalEventID: causeEventID, Scope: row.Scope, Hop: SplitSyncHopStoryToEpic,
				TargetKind: SplitKindEpic, TargetID: row.ID, BaselineID: row.BaselineID,
				Before: row.State, After: row.State, PolicyRev: rev, Rule: "story_to_epic",
				Reason: reason, Actor: actor, At: now.UTC(),
			})
			return nil
		}
		mapped = append(mapped, value)
	}
	for _, value := range mapped {
		if reason := splitEpicTargetReason(value, cfg); reason != "" {
			if hasReq {
				return s.recordRequirementBlocked(ctx, tenantID, row, req, rev, causeEventID, actor, reason, now)
			}
			return s.recordEpicBlocked(ctx, row, rev, causeEventID, actor, reason, now)
		}
	}
	target := splitAggregateMapped(mapped, SplitProgressDraft, SplitProgressActive)
	if reason := splitEpicTargetReason(target, cfg); reason != "" {
		if hasReq {
			return s.recordRequirementBlocked(ctx, tenantID, row, req, rev, causeEventID, actor, reason, now)
		}
		return s.recordEpicBlocked(ctx, row, rev, causeEventID, actor, reason, now)
	}
	epicEventID := causeEventID
	if target != "" && target != row.State {
		if _, execErr := s.db.Exec(ctx, `UPDATE collab.epic SET state = $3::text, rev = rev + 1,
			updated_by = $4::uuid, updated_at = $5::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND state <> $3::text`,
			row.ID, tenantID, target, nullableScopeUUID(actor), now.UTC()); execErr != nil {
			return ErrInternal()
		}
		eventID, rerr := s.recordSyncEvent(ctx, SplitSyncEventRecord{
			CausalEventID: causeEventID, Scope: row.Scope, Hop: SplitSyncHopStoryToEpic,
			TargetKind: SplitKindEpic, TargetID: row.ID, BaselineID: row.BaselineID,
			Before: row.State, After: target, PolicyRev: rev, Rule: "story_to_epic", Actor: actor, At: now.UTC(),
		})
		if rerr != nil {
			return rerr
		}
		if eventID != "" {
			epicEventID = eventID
		}
		if _, uerr := s.upsertProgress(ctx, pgSplitEpicRow{Scope: row.Scope, ID: row.ID, BaselineID: row.BaselineID},
			SplitKindEpic, row.ID, row.BaselineID, splitProgressValue(target, &cfg), epicEventID, rev, actor, now); uerr != nil {
			return uerr
		}
		return s.requirementHop(ctx, tenantID, row, row.RequirementID, epicEventID, actor, now, rev, &cfg)
	}
	if target != "" {
		if _, uerr := s.upsertProgress(ctx, pgSplitEpicRow{Scope: row.Scope, ID: row.ID, BaselineID: row.BaselineID},
			SplitKindEpic, row.ID, row.BaselineID, splitProgressValue(target, &cfg), causeEventID, rev, actor, now); uerr != nil {
			return uerr
		}
	}
	// The requirement hop checks the previously projected value before
	// emitting an event, so an unchanged epic can still seed the projection.
	return s.requirementHop(ctx, tenantID, row, row.RequirementID, epicEventID, actor, now, rev, &cfg)
}

func (s *PGSplitSync) requirementHop(ctx context.Context, tenantID string, epic pgSplitEpicRow, requirementID, causeEventID, actor string, now time.Time, rev int64, cfg *SplitPolicyConfig) *Error {
	if requirementID == "" {
		return nil
	}
	if cfg == nil {
		r, loaded, err := s.policyForForEpic(ctx, tenantID, requirementID)
		if err != nil {
			return err
		}
		rev = r
		cfg = &loaded
	}
	if !cfg.Enabled {
		return nil
	}
	// Serialize the second hop per requirement and baseline so concurrent
	// epic changes re-read siblings committed by earlier transactions before
	// writing the requirement projection.
	hopLockKey := tenantID + "|split_requirement_hop|" + requirementID + "|" + epic.BaselineID
	if _, lerr := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, hopLockKey); lerr != nil {
		return ErrInternal()
	}
	req, ok, err := s.loadRequirementForSync(ctx, tenantID, requirementID)
	if err != nil || !ok {
		return err
	}
	if req.HandoverLockID != "" {
		return s.recordRequirementBlocked(ctx, tenantID, epic, req, rev, causeEventID, actor, SplitSyncReasonHandoverLocked, now)
	}
	rows, qerr := s.db.Query(ctx, `SELECT id::text, state FROM collab.epic
		WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid AND baseline_id = $3::uuid AND archived_at IS NULL ORDER BY id ASC`,
		tenantID, req.ID, epic.BaselineID)
	if qerr != nil {
		return ErrInternal()
	}
	defer rows.Close()
	mapped := []string{}
	for rows.Next() {
		var id, state string
		if serr := rows.Scan(&id, &state); serr != nil {
			return ErrInternal()
		}
		target, ok := cfg.EpicToRequirement[state]
		if !ok || !SplitRequirementProgressTargets[target] {
			rows.Close()
			return s.recordRequirementBlocked(ctx, tenantID, epic, req, rev, causeEventID, actor, SplitSyncReasonMissing, now)
		}
		mapped = append(mapped, target)
	}
	if rerr := rows.Err(); rerr != nil {
		return ErrInternal()
	}
	rows.Close()
	target := ""
	if len(mapped) > 0 {
		target = splitAggregateMapped(mapped, SplitProgressPending, SplitProgressInProgress)
		if !SplitRequirementProgressTargets[target] {
			return s.recordRequirementBlocked(ctx, tenantID, epic, req, rev, causeEventID, actor, SplitSyncReasonMissing, now)
		}
	}
	prev, hasPrev, perr := NewPGSplitProgressReader(s.db).GetProgress(ctx, tenantID, SplitSourceRequirement, req.ID, epic.BaselineID)
	if perr != nil {
		return perr
	}
	if len(mapped) == 0 {
		if hasPrev && prev.Value != "" {
			// Clear derived display for the empty set.
			if _, uerr := s.upsertProgress(ctx, pgSplitEpicRow{Scope: req.Scope, ID: req.ID, BaselineID: epic.BaselineID},
				SplitSourceRequirement, req.ID, epic.BaselineID, "", causeEventID, rev, actor, now); uerr != nil {
				return uerr
			}
		}
		return nil
	}
	if hasPrev && prev.Value == target {
		return nil
	}
	eventID, rerr := s.recordSyncEvent(ctx, SplitSyncEventRecord{
		CausalEventID: causeEventID, Scope: req.Scope, Hop: SplitSyncHopEpicToReq,
		TargetKind: SplitSourceRequirement, TargetID: req.ID, BaselineID: epic.BaselineID,
		Before: prev.Value, After: target, PolicyRev: rev, Rule: "epic_to_requirement", Actor: actor, At: now.UTC(),
	})
	if rerr != nil {
		return rerr
	}
	if _, uerr := s.upsertProgress(ctx, pgSplitEpicRow{Scope: req.Scope, ID: req.ID, BaselineID: epic.BaselineID},
		SplitSourceRequirement, req.ID, epic.BaselineID, target, eventID, rev, actor, now); uerr != nil {
		return uerr
	}
	return nil
}

func (s *PGSplitSync) recordEpicBlocked(ctx context.Context, row pgSplitEpicRow, rev int64, causeEventID, actor, reason string, now time.Time) *Error {
	_, err := s.recordSyncEvent(ctx, SplitSyncEventRecord{
		CausalEventID: causeEventID, Scope: row.Scope, Hop: SplitSyncHopStoryToEpic,
		TargetKind: SplitKindEpic, TargetID: row.ID, BaselineID: row.BaselineID,
		Before: row.State, After: row.State, PolicyRev: rev, Rule: "story_to_epic",
		Reason: reason, Actor: actor, At: now.UTC(),
	})
	return err
}

func (s *PGSplitSync) recordRequirementBlocked(ctx context.Context, tenantID string, epic pgSplitEpicRow, req RequirementRecord, rev int64, causeEventID, actor, reason string, now time.Time) *Error {
	before := ""
	if prev, ok, perr := NewPGSplitProgressReader(s.db).GetProgress(ctx, tenantID, SplitSourceRequirement, req.ID, epic.BaselineID); perr != nil {
		return perr
	} else if ok {
		before = prev.Value
	}
	_, err := s.recordSyncEvent(ctx, SplitSyncEventRecord{
		CausalEventID: causeEventID, Scope: req.Scope, Hop: SplitSyncHopEpicToReq,
		TargetKind: SplitSourceRequirement, TargetID: req.ID, BaselineID: epic.BaselineID,
		Before: before, After: before, PolicyRev: rev, Rule: "epic_to_requirement",
		Reason: reason, Actor: actor, At: now.UTC(),
	})
	return err
}

func (s *PGSplitSync) upsertProgress(ctx context.Context, row pgSplitEpicRow, kind, subjectID, baselineID, value, sourceEvent string, policyRev int64, actor string, now time.Time) (bool, *Error) {
	if !ValidUUID(subjectID) || !ValidUUID(baselineID) {
		return false, nil
	}
	sourceArg := nullableScopeUUID(sourceEvent)
	if !ValidUUID(sourceEvent) {
		sourceArg = nil
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO collab.split_progress (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		kind, subject_id, baseline_id, value, source_event, policy_rev
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::text, $9::uuid, $10::uuid, $11::text, $12::uuid, $13
	)
	ON CONFLICT (tenant_id, scope_kind, scope_key, kind, subject_id, baseline_id) DO UPDATE SET
		value = EXCLUDED.value, source_event = EXCLUDED.source_event, policy_rev = EXCLUDED.policy_rev,
		rev = collab.split_progress.rev + 1, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
	WHERE collab.split_progress.value <> EXCLUDED.value`,
		row.Scope.TenantID, string(row.Scope.Kind), nullableScopeUUID(row.Scope.WorkspaceID), nullableScopeUUID(row.Scope.ProjectID), row.Scope.ScopeKey(),
		syncActorUUID(actor), now.UTC(), kind, subjectID, baselineID, value, sourceArg, policyRev)
	if err != nil {
		return false, ErrInternal()
	}
	return tag.RowsAffected() > 0, nil
}

func (s *PGSplitSync) recordSyncEvent(ctx context.Context, ev SplitSyncEventRecord) (string, *Error) {
	if ev.CausalEventID == "" {
		ev.CausalEventID = uuid.NewString()
	}
	lockKey := strings.Join([]string{ev.Scope.TenantID, SplitSyncSource, ev.CausalEventID, ev.Hop, ev.TargetKind, ev.TargetID, ev.Reason}, "|")
	if _, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return "", ErrInternal()
	}
	var existing string
	err := s.db.QueryRow(ctx, `SELECT id::text FROM collab.event
		WHERE tenant_id = $1::uuid AND source = $2::text AND type = $3::text
		  AND refs->>'causal_event_id' = $4 AND refs->>'hop' = $5
		  AND refs->>'target_kind' = $6 AND refs->>'target_id' = $7
		  AND COALESCE(refs->>'reason', '') = $8
		ORDER BY created_at ASC LIMIT 1`,
		ev.Scope.TenantID, SplitSyncSource, SplitSyncEventProgress, ev.CausalEventID, ev.Hop, ev.TargetKind, ev.TargetID, ev.Reason).Scan(&existing)
	if err == nil && existing != "" {
		return existing, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInternal()
	}
	eventID := ev.ID
	if !ValidUUID(eventID) {
		eventID = uuid.NewString()
	}
	stream := "split:" + ev.TargetKind + ":" + ev.TargetID
	seqLock := ev.Scope.TenantID + "|" + SplitSyncSource + "|" + stream
	if _, lerr := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, seqLock); lerr != nil {
		return "", ErrInternal()
	}
	var seq int64
	if serr := s.db.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event
		WHERE tenant_id = $1::uuid AND source = $2::text AND stream = $3::text`,
		ev.Scope.TenantID, SplitSyncSource, stream).Scan(&seq); serr != nil {
		return "", ErrInternal()
	}
	actorJSON, _ := json.Marshal(map[string]any{"type": "user", "id": ev.Actor})
	refsJSON, _ := json.Marshal(map[string]any{
		"causal_event_id": ev.CausalEventID,
		"hop":             ev.Hop,
		"target_kind":     ev.TargetKind,
		"target_id":       ev.TargetID,
		"baseline_id":     ev.BaselineID,
		"reason":          ev.Reason,
	})
	payloadJSON, _ := json.Marshal(ev.payload())
	if _, ierr := s.db.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload, trace_id
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, $11::text, $12::jsonb, $13::text, $14::jsonb, $8::timestamptz, $15::jsonb, $16::text
	)`,
		eventID, ev.Scope.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		syncActorUUID(ev.Actor), ev.At.UTC(), stream, seq, SplitSyncEventProgress, actorJSON, SplitSyncSource, refsJSON, payloadJSON,
		TraceIDFromContext(ctx)); ierr != nil {
		return "", ErrInternal()
	}
	return eventID, nil
}

// RecomputeTemplate recalculates every epic of the template's requirements.
func (s *PGSplitSync) RecomputeTemplate(ctx context.Context, tenantID, templateID, actor string, now time.Time) *Error {
	return s.withSyncTx(ctx, func(txctx context.Context) *Error {
		return s.recomputeTemplate(txctx, tenantID, templateID, actor, now)
	})
}

func (s *PGSplitSync) recomputeTemplate(ctx context.Context, tenantID, templateID, actor string, now time.Time) *Error {
	if s == nil || s.db == nil || !ValidUUID(tenantID) || !ValidUUID(templateID) {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rows, err := s.db.Query(ctx, `SELECT e.id::text FROM collab.epic e
		JOIN collab.requirement r ON r.id = e.requirement_id AND r.tenant_id = e.tenant_id
		WHERE e.tenant_id = $1::uuid AND r.template_id = $2::uuid AND e.archived_at IS NULL
		ORDER BY e.id ASC`, tenantID, templateID)
	if err != nil {
		return ErrInternal()
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if serr := rows.Scan(&id); serr != nil {
			rows.Close()
			return ErrInternal()
		}
		ids = append(ids, id)
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return ErrInternal()
	}
	rows.Close()
	sort.Strings(ids)
	cause := "policy-recompute:" + uuid.NewString()
	for _, id := range ids {
		if aerr := s.recomputeEpic(ctx, tenantID, id, cause, actor, now); aerr != nil {
			return aerr
		}
	}
	return nil
}

func syncActorUUID(actor string) string {
	if ValidUUID(actor) {
		return actor
	}
	return uuid.Nil.String()
}
