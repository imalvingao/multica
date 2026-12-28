package collabv1

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const syncReasonMaxRunes = 500

// Normalized business actions returned by GET /sync. They are derived only
// from the immutable planning event snapshot for the record's event_id.
const (
	SyncActionCreate   = "create"
	SyncActionChange   = "change"
	SyncActionComplete = "complete"
	SyncActionCancel   = "cancel"
	SyncActionArchive  = "archive"
)

// SyncRecordView is the GET /sync list item.
type SyncRecordView struct {
	EventID       string  `json:"event_id"`
	Rev           int64   `json:"rev"`
	ObjectType    string  `json:"object_type"`
	ObjectID      string  `json:"object_id"`
	EventType     string  `json:"event_type"`
	Action        string  `json:"action,omitempty"`
	TargetState   string  `json:"target_state,omitempty"`
	SourceVersion int64   `json:"source_version"`
	Status        string  `json:"status"`
	Attempt       int     `json:"attempt"`
	LastError     *string `json:"last_error"`
	UpdatedAt     string  `json:"updated_at"`
}

// SyncRetryRequest is the POST /sync/{event}/retry body.
type SyncRetryRequest struct {
	Reason json.RawMessage `json:"reason"`
}

// SyncRetryView is the accepted retry response. EventID and OriginalEventID
// are always the same original event id.
type SyncRetryView struct {
	EventID         string `json:"event_id"`
	OriginalEventID string `json:"original_event_id"`
	Status          string `json:"status"`
	Attempt         int    `json:"attempt"`
	Reason          string `json:"reason"`
	ScheduledAt     string `json:"scheduled_at"`
}

// SyncListQuery holds optional GET /sync filters.
type SyncListQuery struct {
	Status     string
	ObjectType string
	ObjectID   *uuid.UUID
}

// ProgressView is the execution-side local progress counter.
type ProgressView struct {
	Total int `json:"total"`
	Done  int `json:"done"`
}

// IterationLocalView is execution-owned data that is never written back to the
// demand master.
type IterationLocalView struct {
	StoryIDs []string     `json:"story_ids"`
	Progress ProgressView `json:"progress"`
}

// IterationProjectionMaster is the read-only mirror of the applied demand
// master.
type IterationProjectionMaster struct {
	Name           string   `json:"name"`
	Goal           string   `json:"goal"`
	RequirementIDs []string `json:"requirement_ids"`
	StartAt        string   `json:"start_at"`
	EndAt          string   `json:"end_at"`
	State          string   `json:"state"`
	SourceVersion  int64    `json:"source_version"`
	UpdatedAt      string   `json:"updated_at"`
}

// ExecutionIterationItem is one read-only execution iteration projection.
type ExecutionIterationItem struct {
	ID          string                    `json:"id"`
	Scope       Scope                     `json:"scope"`
	Master      IterationProjectionMaster `json:"master"`
	Local       IterationLocalView        `json:"local"`
	Stale       bool                      `json:"stale"`
	StaleReason *string                   `json:"stale_reason"`
	SyncStatus  string                    `json:"sync_status"`
}

// ReleaseProjectionMaster is the read-only mirror of the applied release
// master.
type ReleaseProjectionMaster struct {
	Number        string               `json:"number"`
	Name          string               `json:"name"`
	Kind          string               `json:"kind"`
	Parent        *string              `json:"parent"`
	Main          string               `json:"main"`
	Target        string               `json:"target"`
	MustMerge     bool                 `json:"must_merge"`
	Content       []ReleaseContentView `json:"content"`
	State         string               `json:"state"`
	PublishedAt   *string              `json:"published_at"`
	ClosedAt      *string              `json:"closed_at"`
	SourceVersion int64                `json:"source_version"`
	UpdatedAt     string               `json:"updated_at"`
}

// AcceptanceSummaryView is the execution-side acceptance summary.
type AcceptanceSummaryView struct {
	Result    string `json:"result"`
	Round     int    `json:"round"`
	UpdatedAt string `json:"updated_at"`
}

// MergeBackView is the execution-side merge-back evidence.
type MergeBackView struct {
	Status    string  `json:"status"`
	Source    string  `json:"source"`
	Target    string  `json:"target"`
	Commit    *string `json:"commit"`
	PR        *string `json:"pr"`
	Proof     any     `json:"proof"`
	UpdatedAt *string `json:"updated_at"`
}

// ReleaseLocalView is execution-owned data that is never written back to the
// demand master.
type ReleaseLocalView struct {
	StoryIDs          []string              `json:"story_ids"`
	Progress          ProgressView          `json:"progress"`
	AcceptanceSummary AcceptanceSummaryView `json:"acceptance_summary"`
	MergeBack         MergeBackView         `json:"merge_back"`
}

// ExecutionReleaseItem is one read-only execution release projection.
type ExecutionReleaseItem struct {
	ID          string                  `json:"id"`
	Scope       Scope                   `json:"scope"`
	Master      ReleaseProjectionMaster `json:"master"`
	Local       ReleaseLocalView        `json:"local"`
	Stale       bool                    `json:"stale"`
	StaleReason *string                 `json:"stale_reason"`
	SyncStatus  string                  `json:"sync_status"`
}

// SyncService implements sync view, retry and read-only execution projection
// queries. Authorization is enforced by the HTTP guard; the service rechecks
// tenant, scope and reference visibility.
type SyncService struct {
	authz        *Authorizer
	store        SyncStore
	planning     *PlanningService
	releaseGates ReleaseGateReader
	now          func() time.Time
}

// NewSyncService creates a SyncService. A nil store defaults to an empty
// in-memory store.
func NewSyncService(authz *Authorizer, store SyncStore, planning *PlanningService, now func() time.Time) *SyncService {
	if store == nil {
		store = NewMemorySyncStore()
	}
	if now == nil {
		now = time.Now
	}
	return &SyncService{authz: authz, store: store, planning: planning, now: now}
}

func (s *SyncService) nowTime() time.Time { return s.now().UTC() }

func (s *SyncService) checkCallerTenant(id Identity, tenant uuid.UUID) *Error {
	if id.TenantID != "" && id.TenantID != tenant.String() {
		return ErrDenied("tenant mismatch")
	}
	return nil
}

func validSyncStatus(status string) bool {
	switch status {
	case SyncStatusPending, SyncStatusSuccess, SyncStatusFailed, SyncStatusSkipped:
		return true
	}
	return false
}

// ParseSyncListQuery parses optional GET /sync filters.
func ParseSyncListQuery(values url.Values) (SyncListQuery, *Error) {
	var q SyncListQuery
	status := strings.ToLower(strings.TrimSpace(values.Get("status")))
	if status != "" {
		if !validSyncStatus(status) {
			return SyncListQuery{}, ErrInvalidField("status", "status must be pending, success, failed or skipped_stale")
		}
		q.Status = status
	}
	objectType := strings.TrimSpace(values.Get("object_type"))
	if objectType != "" {
		if utf8.RuneCountInString(objectType) > 64 {
			return SyncListQuery{}, ErrInvalidField("object_type", "object_type is too long")
		}
		q.ObjectType = objectType
	}
	if raw := strings.TrimSpace(values.Get("object_id")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			return SyncListQuery{}, ErrInvalidField("object_id", "object_id must be a UUID")
		}
		q.ObjectID = &parsed
	}
	return q, nil
}

// normalizeSyncSnapshot maps the business action and resulting master state
// stored in the immutable event snapshot to the normalized GET /sync action.
// Legacy records whose snapshot is missing or unrecognized return empty
// strings so the response omits the action fields.
func normalizeSyncSnapshot(eventType, objectType, rawAction, targetState string) (string, string) {
	switch eventType {
	case PlanningEventIterationChanged:
		if objectType != "iteration" {
			return "", ""
		}
	case PlanningEventReleaseChanged:
		if objectType != "release" {
			return "", ""
		}
	default:
		return "", ""
	}
	switch rawAction {
	case PlanningActionCreated:
		return SyncActionCreate, targetState
	case PlanningActionUpdated, PlanningActionScopeChanged:
		return SyncActionChange, targetState
	case PlanningActionArchived:
		return SyncActionArchive, targetState
	case PlanningActionStateChanged:
		if targetState == "" {
			return "", ""
		}
		switch targetState {
		case IterationStatusCancelled: // "cancelled" is shared by iterations and releases
			return SyncActionCancel, targetState
		case IterationStatusCompleted, ReleaseStatusClosed:
			return SyncActionComplete, targetState
		default:
			return SyncActionChange, targetState
		}
	default:
		return "", ""
	}
}

func syncRecordView(rec SyncRecord) SyncRecordView {
	action, targetState := normalizeSyncSnapshot(rec.EventType, rec.ObjectType, rec.SnapshotAction, rec.SnapshotState)
	return SyncRecordView{
		EventID:       rec.EventID.String(),
		Rev:           rec.Rev,
		ObjectType:    rec.ObjectType,
		ObjectID:      rec.ObjectID.String(),
		EventType:     rec.EventType,
		Action:        action,
		TargetState:   targetState,
		SourceVersion: rec.SourceVersion,
		Status:        rec.Status,
		Attempt:       rec.Attempt,
		LastError:     cloneStringPtrValue(rec.LastError),
		UpdatedAt:     rec.UpdatedAt.UTC().Format(RFC3339),
	}
}

// ListSyncRecords lists sync records for the authorized exact scope.
func (s *SyncService) ListSyncRecords(ctx context.Context, id Identity, scope Scope, query SyncListQuery, page Page) ([]SyncRecordView, string, *Error) {
	if page.AfterID != "" && !ValidUUID(page.AfterID) {
		return nil, "", ErrInvalidField("cursor", "cursor is malformed")
	}
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListSyncRecords(ctx, SyncRecordFilter{
		TenantID:   sharedScope.TenantID,
		Scope:      sharedScope,
		Status:     query.Status,
		ObjectType: query.ObjectType,
		ObjectID:   query.ObjectID,
		AfterID:    page.AfterID,
		Limit:      limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	views := make([]SyncRecordView, 0, len(rows))
	for _, row := range rows {
		views = append(views, syncRecordView(row))
	}
	return views, next, nil
}

// RetrySyncEvent queues a resend of the original event ID after an explicit
// authorized retry with a required reason. The attempt counter advances and
// the outbox item is reset without creating a new event (or object).
func (s *SyncService) RetrySyncEvent(ctx context.Context, id Identity, scope Scope, eventID uuid.UUID, expectedRev int64, req SyncRetryRequest) (SyncRetryView, *Error) {
	reasonRaw, aerr := requiredRawString(req.Reason, "reason")
	if aerr != nil {
		return SyncRetryView{}, aerr
	}
	if strings.TrimSpace(reasonRaw) == "" || utf8.RuneCountInString(reasonRaw) > syncReasonMaxRunes {
		return SyncRetryView{}, ErrInvalidField("reason", "reason must be 1-500 characters")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return SyncRetryView{}, aerr
	}
	rec, aerr := s.store.GetSyncRecordByEvent(ctx, eventID)
	if aerr != nil {
		return SyncRetryView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, rec.TenantID); aerr != nil {
		return SyncRetryView{}, ErrNotFound()
	}
	recScope := contractScopeFromShared(rec.Scope)
	if recScope != scope {
		return SyncRetryView{}, ErrNotFound()
	}
	updated, aerr := s.store.RetrySyncEvent(ctx, SyncRetryInput{
		TenantID:    rec.TenantID,
		EventID:     eventID,
		Actor:       actor,
		Reason:      reasonRaw,
		Now:         s.nowTime(),
		ExpectedRev: expectedRev,
	})
	if aerr != nil {
		return SyncRetryView{}, aerr
	}
	return SyncRetryView{
		EventID:         updated.EventID.String(),
		OriginalEventID: updated.EventID.String(),
		Status:          SyncStatusPending,
		Attempt:         updated.Attempt,
		Reason:          reasonRaw,
		ScheduledAt:     updated.ScheduledAt.UTC().Format(RFC3339),
	}, nil
}

func parseNonNegativeInt(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v >= 0
	case int64:
		return int(v), v >= 0
	case float64:
		if v != float64(int(v)) || v < 0 {
			return 0, false
		}
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil || n < 0 {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func parseLocalUUIDStrings(value any) []string {
	out := []string{}
	items, ok := value.([]any)
	if !ok {
		return out
	}
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			continue
		}
		parsed, err := uuid.Parse(strings.TrimSpace(text))
		if err != nil {
			continue
		}
		out = append(out, parsed.String())
	}
	return out
}

func parseLocalProgress(value any) ProgressView {
	out := ProgressView{}
	progress, ok := value.(map[string]any)
	if !ok {
		return out
	}
	total, totalOK := parseNonNegativeInt(progress["total"])
	done, doneOK := parseNonNegativeInt(progress["done"])
	if !totalOK || !doneOK || done > total {
		return out
	}
	out.Total = total
	out.Done = done
	return out
}

func buildIterationLocal(raw map[string]any) IterationLocalView {
	out := IterationLocalView{StoryIDs: []string{}, Progress: ProgressView{}}
	if raw == nil {
		return out
	}
	out.StoryIDs = parseLocalUUIDStrings(raw["story_ids"])
	out.Progress = parseLocalProgress(raw["progress"])
	return out
}

func validAcceptanceResult(result string) bool {
	switch result {
	case AcceptanceResultPending, AcceptanceResultPassed, AcceptanceResultReturned,
		AcceptanceResultExempt, AcceptanceResultRejected:
		return true
	}
	return false
}

func validMergeBackStatus(status string) bool {
	switch status {
	case MergeBackStatusPending, MergeBackStatusMerged, MergeBackStatusVerified:
		return true
	}
	return false
}

func parseRFC3339Ptr(value any) *string {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return nil
	}
	formatted := parsed.UTC().Format(RFC3339)
	return &formatted
}

func parseLocalStringPtr(value any) *string {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return nil
	}
	return &text
}

func buildReleaseLocal(raw map[string]any, target, main string, masterUpdatedAt time.Time) ReleaseLocalView {
	out := ReleaseLocalView{
		StoryIDs: []string{},
		Progress: ProgressView{},
		AcceptanceSummary: AcceptanceSummaryView{
			Result:    AcceptanceResultPending,
			Round:     1,
			UpdatedAt: masterUpdatedAt.UTC().Format(RFC3339),
		},
		MergeBack: MergeBackView{
			Status: MergeBackStatusPending,
			Source: target,
			Target: main,
		},
	}
	if raw == nil {
		return out
	}
	out.StoryIDs = parseLocalUUIDStrings(raw["story_ids"])
	out.Progress = parseLocalProgress(raw["progress"])
	if summary, ok := raw["acceptance_summary"].(map[string]any); ok {
		if result, ok := summary["result"].(string); ok && validAcceptanceResult(result) {
			out.AcceptanceSummary.Result = result
		}
		if round, ok := parseNonNegativeInt(summary["round"]); ok && round >= 1 {
			out.AcceptanceSummary.Round = round
		}
		if updated := parseRFC3339Ptr(summary["updated_at"]); updated != nil {
			out.AcceptanceSummary.UpdatedAt = *updated
		}
	}
	if mb, ok := raw["merge_back"].(map[string]any); ok {
		if status, ok := mb["status"].(string); ok && validMergeBackStatus(status) {
			out.MergeBack.Status = status
		}
		if source, ok := mb["source"].(string); ok && strings.TrimSpace(source) != "" {
			out.MergeBack.Source = source
		}
		if targetBranch, ok := mb["target"].(string); ok && strings.TrimSpace(targetBranch) != "" {
			out.MergeBack.Target = targetBranch
		}
		if commit := parseLocalStringPtr(mb["commit"]); commit != nil {
			out.MergeBack.Commit = commit
		}
		if prText, ok := mb["pr"].(string); ok {
			if prID, err := uuid.Parse(strings.TrimSpace(prText)); err == nil {
				pr := prID.String()
				out.MergeBack.PR = &pr
			}
		}
		if proof, exists := mb["proof"]; exists && proof != nil {
			out.MergeBack.Proof = proof
		}
		if updated := parseRFC3339Ptr(mb["updated_at"]); updated != nil {
			out.MergeBack.UpdatedAt = updated
		}
	}
	return out
}

func clonedStaleReason(reason *string) *string {
	if reason == nil {
		return nil
	}
	return cloneStringPtrValue(reason)
}

func (s *SyncService) iterationExecutionView(ctx context.Context, id Identity, scope Scope, row IterationProjection) (ExecutionIterationItem, *Error) {
	filtered := []uuid.UUID{}
	if s.planning != nil {
		var aerr *Error
		filtered, aerr = s.planning.filterReadableRequirementIDs(ctx, id, scope, row.RequirementIDs)
		if aerr != nil {
			return ExecutionIterationItem{}, aerr
		}
	} else if len(row.RequirementIDs) > 0 {
		return ExecutionIterationItem{}, ErrInternal()
	}
	reqIDs := make([]string, 0, len(filtered))
	for _, reqID := range filtered {
		reqIDs = append(reqIDs, reqID.String())
	}
	return ExecutionIterationItem{
		ID:    row.ID.String(),
		Scope: contractScopeFromShared(row.Scope),
		Master: IterationProjectionMaster{
			Name:           row.Name,
			Goal:           row.Goal,
			RequirementIDs: reqIDs,
			StartAt:        row.StartAt.UTC().Format(RFC3339),
			EndAt:          row.EndAt.UTC().Format(RFC3339),
			State:          row.State,
			SourceVersion:  row.SourceVersion,
			UpdatedAt:      row.SourceUpdatedAt.UTC().Format(RFC3339),
		},
		Local:       buildIterationLocal(row.Local),
		Stale:       syncProjectionStale(row.StaleReason, row.AppliedSourceVersion, row.ObservedSourceVersion),
		StaleReason: clonedStaleReason(row.StaleReason),
		SyncStatus:  row.SyncStatus,
	}, nil
}

func (s *SyncService) releaseExecutionView(ctx context.Context, id Identity, scope Scope, row ReleaseProjection) (ExecutionReleaseItem, *Error) {
	var parent *string
	if row.ParentID != nil && s.planning != nil {
		parentRow, aerr := s.planning.store.GetRelease(ctx, *row.ParentID)
		if aerr != nil {
			if aerr.Code == CodeInternal {
				return ExecutionReleaseItem{}, aerr
			}
		} else if parentRow.TenantID == row.TenantID && s.planning.canReadReleaseParent(ctx, id, parentRow) {
			value := parentRow.ID.String()
			parent = &value
		}
	}
	content := row.Content
	if s.planning != nil {
		filtered, aerr := s.planning.filterReadableReleaseContent(ctx, id, row.TenantID, scope, row.Content)
		if aerr != nil {
			return ExecutionReleaseItem{}, aerr
		}
		content = filtered
	}
	contentViews := make([]ReleaseContentView, 0, len(content))
	for _, ref := range content {
		contentViews = append(contentViews, ReleaseContentView{Kind: ref.Kind, ID: ref.ID.String()})
	}
	return ExecutionReleaseItem{
		ID:    row.ID.String(),
		Scope: contractScopeFromShared(row.Scope),
		Master: ReleaseProjectionMaster{
			Number:        row.Number,
			Name:          row.Name,
			Kind:          row.Kind,
			Parent:        parent,
			Main:          row.Main,
			Target:        row.Target,
			MustMerge:     row.MustMerge,
			Content:       contentViews,
			State:         row.State,
			PublishedAt:   formatTimePtr(row.PublishedAt),
			ClosedAt:      formatTimePtr(row.ClosedAt),
			SourceVersion: row.SourceVersion,
			UpdatedAt:     row.SourceUpdatedAt.UTC().Format(RFC3339),
		},
		Local:       buildReleaseLocal(row.Local, row.Target, row.Main, row.SourceUpdatedAt),
		Stale:       syncProjectionStale(row.StaleReason, row.AppliedSourceVersion, row.ObservedSourceVersion),
		StaleReason: clonedStaleReason(row.StaleReason),
		SyncStatus:  row.SyncStatus,
	}, nil
}

// ListExecutionIterations lists read-only execution-side iteration projections
// for the authorized exact scope.
func (s *SyncService) ListExecutionIterations(ctx context.Context, id Identity, scope Scope, query PlanningListQuery, page Page) ([]ExecutionIterationItem, string, *Error) {
	if page.AfterID != "" && !ValidUUID(page.AfterID) {
		return nil, "", ErrInvalidField("cursor", "cursor is malformed")
	}
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	state, aerr := normalizeIterationStateFilter(query.State)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListExecutionIterations(ctx, ExecutionProjectionFilter{
		TenantID:        sharedScope.TenantID,
		Scope:           sharedScope,
		State:           state,
		IncludeArchived: query.IncludeArchived,
		AfterID:         page.AfterID,
		Limit:           limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	items := make([]ExecutionIterationItem, 0, len(rows))
	for _, row := range rows {
		item, aerr := s.iterationExecutionView(ctx, id, scope, row)
		if aerr != nil {
			return nil, "", aerr
		}
		items = append(items, item)
	}
	return items, next, nil
}

// ListExecutionReleases lists read-only execution-side release projections for
// the authorized exact scope.
func (s *SyncService) ListExecutionReleases(ctx context.Context, id Identity, scope Scope, query PlanningListQuery, page Page) ([]ExecutionReleaseItem, string, *Error) {
	if page.AfterID != "" && !ValidUUID(page.AfterID) {
		return nil, "", ErrInvalidField("cursor", "cursor is malformed")
	}
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	state, aerr := normalizeReleaseStateFilter(query.State)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListExecutionReleases(ctx, ExecutionProjectionFilter{
		TenantID:        sharedScope.TenantID,
		Scope:           sharedScope,
		State:           state,
		IncludeArchived: query.IncludeArchived,
		AfterID:         page.AfterID,
		Limit:           limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	items := make([]ExecutionReleaseItem, 0, len(rows))
	for _, row := range rows {
		item, aerr := s.releaseExecutionView(ctx, id, scope, row)
		if aerr != nil {
			return nil, "", aerr
		}
		items = append(items, item)
	}
	return items, next, nil
}
