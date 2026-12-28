package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

var mergeBackCommitSHARe = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// MergeBackRecord is the execution-owned merge-back state and evidence for a
// release. It is stored separately from the demand-side release master so
// local merge evidence never overwrites master fields.
type MergeBackRecord struct {
	ID        string
	Scope     Scope
	ReleaseID string
	Status    string
	Source    string
	Target    string
	Commit    *string
	PR        *string
	Proof     *Proof
	Actor     string
	Rev       int64
	UpdatedAt time.Time
}

// MergeBackWriteInput is the validated merge-back write handed to the store.
// The store rechecks release projection freshness and status monotonicity in
// its transaction before writing evidence, updating the local projection, and
// emitting the immutable delivery.merge.changed event.
type MergeBackWriteInput struct {
	TenantID             uuid.UUID
	Scope                Scope
	ReleaseID            uuid.UUID
	ReleaseSourceVersion int64
	Status               string
	Source               string
	Target               string
	Commit               *string
	PR                   *string
	Proof                *Proof
	Actor                uuid.UUID
	ActorType            string
	TaskID               string
	TraceID              string
	Now                  time.Time
}

// ReleaseMergeRequest is the POST /execution/releases/{id}/merge request body.
type ReleaseMergeRequest struct {
	Source json.RawMessage `json:"source"`
	Target json.RawMessage `json:"target"`
	Commit json.RawMessage `json:"commit"`
	PR     json.RawMessage `json:"pr"`
	Status json.RawMessage `json:"status"`
	Proof  json.RawMessage `json:"proof"`
}

// MissingGateItem is one unfinished required execution gate blocking a release.
type MissingGateItem struct {
	GateID string `json:"gate_id"`
	Stage  string `json:"stage"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// ReleaseGateReader reports unfinished required execution gates for a release.
// The gate slice (T-11a) supplies it; nil means no gates are configured.
type ReleaseGateReader interface {
	MissingReleaseGateItems(ctx context.Context, tenantID, releaseID string) ([]MissingGateItem, *Error)
}

// ReleaseMergeView is the POST /execution/releases/{id}/merge response data.
type ReleaseMergeView struct {
	ReleaseID              string            `json:"release_id"`
	MergeBack              MergeBackView     `json:"merge_back"`
	MissingGateItems       []MissingGateItem `json:"missing_gate_items"`
	RequiredMergeSatisfied bool              `json:"required_merge_satisfied"`
}

// ReleaseAcceptanceGateView is the acceptance pre-check result for a release.
// Acceptance slices call CheckReleaseAcceptanceGate before creating or
// deciding a release-related acceptance.
type ReleaseAcceptanceGateView struct {
	ReleaseID              string            `json:"release_id"`
	MustMerge              bool              `json:"must_merge"`
	RequiredMergeSatisfied bool              `json:"required_merge_satisfied"`
	MergeBack              MergeBackView     `json:"merge_back"`
	MissingGateItems       []MissingGateItem `json:"missing_gate_items"`
	ProjectionStale        bool              `json:"projection_stale"`
	Allowed                bool              `json:"allowed"`
	BlockedReason          string            `json:"blocked_reason,omitempty"`
}

func optionalNullableRawString(raw json.RawMessage, field string) (*string, *Error) {
	if !rawPresent(raw) || rawIsNull(raw) {
		return nil, nil
	}
	value, aerr := parseRawString(raw, field)
	if aerr != nil {
		return nil, aerr
	}
	return &value, nil
}

func validateReleaseMergeRequest(req ReleaseMergeRequest) (MergeBackWriteInput, *Error) {
	var out MergeBackWriteInput
	sourceRaw, aerr := requiredRawString(req.Source, "source")
	if aerr != nil {
		return out, aerr
	}
	source, aerr := normalizeBranch(sourceRaw, "source")
	if aerr != nil {
		return out, aerr
	}
	targetRaw, aerr := requiredRawString(req.Target, "target")
	if aerr != nil {
		return out, aerr
	}
	target, aerr := normalizeBranch(targetRaw, "target")
	if aerr != nil {
		return out, aerr
	}
	statusRaw, aerr := requiredRawString(req.Status, "status")
	if aerr != nil {
		return out, aerr
	}
	status := strings.ToLower(strings.TrimSpace(statusRaw))
	if !validMergeBackStatus(status) {
		return out, ErrInvalidField("status", "status must be pending, merged or verified")
	}
	commitPtr, aerr := optionalNullableRawString(req.Commit, "commit")
	if aerr != nil {
		return out, aerr
	}
	var commit *string
	if commitPtr != nil {
		trimmed := strings.TrimSpace(*commitPtr)
		if trimmed != "" {
			if !mergeBackCommitSHARe.MatchString(trimmed) {
				return out, ErrInvalidField("commit", "commit must be a 7-64 character hex SHA")
			}
			commit = &trimmed
		}
	}
	prPtr, aerr := optionalNullableRawString(req.PR, "pr")
	if aerr != nil {
		return out, aerr
	}
	var pr *string
	if prPtr != nil {
		trimmed := strings.TrimSpace(*prPtr)
		if trimmed != "" {
			if !ValidUUID(trimmed) || trimmed != strings.ToLower(trimmed) {
				return out, ErrInvalidField("pr", "pr must be a canonical UUID")
			}
			pr = &trimmed
		}
	}
	var proof *Proof
	if rawPresent(req.Proof) && !rawIsNull(req.Proof) {
		var p Proof
		dec := json.NewDecoder(bytes.NewReader(req.Proof))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return out, ErrInvalidField("proof", "proof must be an object with type, ref, optional note")
		}
		if aerr := validateProof(&p); aerr != nil {
			return out, aerr
		}
		proof = &p
	}
	if status == MergeBackStatusMerged || status == MergeBackStatusVerified {
		if commit == nil {
			return out, ErrInvalidField("commit", "commit is required when status is merged or verified")
		}
		if pr == nil {
			return out, ErrInvalidField("pr", "pr is required when status is merged or verified")
		}
		if proof == nil {
			return out, ErrInvalidField("proof", "proof is required when status is merged or verified")
		}
	}
	out.Status = status
	out.Source = source
	out.Target = target
	out.Commit = commit
	out.PR = pr
	out.Proof = proof
	return out, nil
}

func cloneProofPtr(p *Proof) *Proof {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func formatTimePtrString(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(RFC3339)
	return &s
}

func mergeBackViewFromRecord(rec MergeBackRecord) MergeBackView {
	var proof any
	if rec.Proof != nil {
		proof = cloneProofPtr(rec.Proof)
	}
	updated := rec.UpdatedAt.UTC().Format(RFC3339)
	return MergeBackView{
		Status:    rec.Status,
		Source:    rec.Source,
		Target:    rec.Target,
		Commit:    cloneStringPtrValue(rec.Commit),
		PR:        cloneStringPtrValue(rec.PR),
		Proof:     proof,
		UpdatedAt: &updated,
	}
}

func defaultMergeBackView(releaseTarget, releaseMain string) MergeBackView {
	return MergeBackView{
		Status: MergeBackStatusPending,
		Source: releaseTarget,
		Target: releaseMain,
	}
}

func mergeBackStatusSatisfied(rec MergeBackRecord) bool {
	return rec.Status == MergeBackStatusMerged || rec.Status == MergeBackStatusVerified
}

// mergeBackComplete reports whether recorded merge-back evidence is complete
// and matches the release trunk branch for close/acceptance gates. It rejects
// unverifiable evidence (missing commit/PR/proof or wrong target trunk).
func mergeBackComplete(rec MergeBackRecord, releaseMain string) bool {
	if !mergeBackStatusSatisfied(rec) {
		return false
	}
	if rec.Commit == nil || strings.TrimSpace(*rec.Commit) == "" || !mergeBackCommitSHARe.MatchString(*rec.Commit) {
		return false
	}
	if rec.PR == nil || !ValidUUID(*rec.PR) {
		return false
	}
	if rec.Proof == nil || validateProof(rec.Proof) != nil {
		return false
	}
	if strings.TrimSpace(rec.Target) != strings.TrimSpace(releaseMain) {
		return false
	}
	return true
}

func mergeBackStatusRank(status string) int {
	switch status {
	case MergeBackStatusPending:
		return 0
	case MergeBackStatusMerged:
		return 1
	case MergeBackStatusVerified:
		return 2
	}
	return -1
}

// releaseProjectionFresh reports whether the execution release projection
// matches the current demand master version with no pending gap.
func releaseProjectionFresh(proj ReleaseProjection, releaseSourceVersion int64) bool {
	if syncProjectionStale(proj.StaleReason, proj.AppliedSourceVersion, proj.ObservedSourceVersion) {
		return false
	}
	return proj.SourceVersion == releaseSourceVersion &&
		proj.AppliedSourceVersion == releaseSourceVersion &&
		proj.ObservedSourceVersion == releaseSourceVersion
}

func (s *SyncService) missingReleaseGateItems(ctx context.Context, tenantID, releaseID string) ([]MissingGateItem, *Error) {
	if s.releaseGates == nil {
		return []MissingGateItem{}, nil
	}
	items, aerr := s.releaseGates.MissingReleaseGateItems(ctx, tenantID, releaseID)
	if aerr != nil {
		return nil, aerr
	}
	if items == nil {
		items = []MissingGateItem{}
	}
	return items, nil
}

// MergeReleaseBack records execution-side merge-back evidence for a release.
// It requires a fresh execution projection at the current release master
// version, enforces monotonic status progression, updates only execution-owned
// local state, and emits delivery.merge.changed.
func (s *SyncService) MergeReleaseBack(ctx context.Context, id Identity, scope Scope, releaseID uuid.UUID, expectedRev int64, req ReleaseMergeRequest) (ReleaseMergeView, *Error) {
	if s == nil || s.planning == nil || s.store == nil {
		return ReleaseMergeView{}, ErrInternal()
	}
	rel, aerr := s.planning.store.GetRelease(ctx, releaseID)
	if aerr != nil {
		return ReleaseMergeView{}, aerr
	}
	if rel.TenantID.String() != scope.TenantID {
		return ReleaseMergeView{}, ErrNotFound()
	}
	if aerr := s.checkCallerTenant(id, rel.TenantID); aerr != nil {
		return ReleaseMergeView{}, aerr
	}
	relScope := eventScope(rel.RecordMeta)
	if !ScopeCovers(scope, relScope) {
		return ReleaseMergeView{}, ErrScopeMismatch("requested scope does not cover the release scope")
	}
	if rel.ArchivedAt != nil {
		return ReleaseMergeView{}, ErrInvalidEdge("release is archived")
	}
	if rel.Rev != expectedRev {
		return ReleaseMergeView{}, ErrRevConflict("")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return ReleaseMergeView{}, aerr
	}
	input, aerr := validateReleaseMergeRequest(req)
	if aerr != nil {
		return ReleaseMergeView{}, aerr
	}
	actorType := id.ActorType
	if actorType == "" {
		actorType = "user"
	}
	input.TenantID = rel.TenantID
	input.Scope = relScope
	input.ReleaseID = rel.ID
	input.ReleaseSourceVersion = rel.SourceVersion
	input.Actor = actor
	input.ActorType = actorType
	input.TaskID = id.TaskID
	input.TraceID = traceFromContext(ctx)
	input.Now = s.nowTime()

	// Gate evaluation can fail; run it before the merge-back write so a failed
	// request leaves no merge row, local projection change, or event behind and
	// can be retried with the same idempotency key.
	missingGates, aerr := s.missingReleaseGateItems(ctx, rel.TenantID.String(), rel.ID.String())
	if aerr != nil {
		return ReleaseMergeView{}, aerr
	}
	rec, aerr := s.store.RecordReleaseMergeBack(ctx, input)
	if aerr != nil {
		return ReleaseMergeView{}, aerr
	}
	view := ReleaseMergeView{
		ReleaseID:              rel.ID.String(),
		MergeBack:              mergeBackViewFromRecord(rec),
		MissingGateItems:       missingGates,
		RequiredMergeSatisfied: !rel.MustMerge || mergeBackStatusSatisfied(rec),
	}
	if s.authz != nil {
		if meta, metaErr := releaseMetaFor(rel); metaErr == nil {
			s.authz.AuditSuccess(ctx, id, PermReleaseMerge, meta, map[string]any{
				"merge_status":             rec.Status,
				"source":                   rec.Source,
				"target":                   rec.Target,
				"commit":                   stringPtrOrEmpty(rec.Commit),
				"pr":                       stringPtrOrEmpty(rec.PR),
				"required_merge_satisfied": view.RequiredMergeSatisfied,
				"missing_gate_item_count":  len(missingGates),
			})
		}
	}
	return view, nil
}

func stringPtrOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// CheckReleaseAcceptanceGate evaluates the merge-back and release gate
// preconditions an acceptance slice must check before accepting a release.
func (s *SyncService) CheckReleaseAcceptanceGate(ctx context.Context, id Identity, scope Scope, releaseID uuid.UUID) (ReleaseAcceptanceGateView, *Error) {
	if s == nil || s.planning == nil || s.store == nil || s.authz == nil {
		return ReleaseAcceptanceGateView{}, ErrInternal()
	}
	rel, aerr := s.planning.store.GetRelease(ctx, releaseID)
	if aerr != nil {
		return ReleaseAcceptanceGateView{}, aerr
	}
	meta, metaErr := releaseMetaFor(rel)
	if metaErr != nil {
		return ReleaseAcceptanceGateView{}, ErrInternal()
	}
	if _, aerr := s.authz.AuthorizeObject(ctx, id, PermReleaseRead, scope, meta); aerr != nil {
		return ReleaseAcceptanceGateView{}, aerr
	}
	view := ReleaseAcceptanceGateView{
		ReleaseID:        rel.ID.String(),
		MustMerge:        rel.MustMerge,
		MergeBack:        defaultMergeBackView(rel.Target, rel.Main),
		MissingGateItems: []MissingGateItem{},
	}
	rec, recFound, aerr := s.store.GetReleaseMergeBack(ctx, rel.TenantID, rel.ID)
	if aerr != nil {
		return ReleaseAcceptanceGateView{}, aerr
	}
	if recFound {
		view.MergeBack = mergeBackViewFromRecord(rec)
	}
	if view.MustMerge {
		proj, projErr := s.store.GetExecutionRelease(ctx, rel.TenantID, rel.ID)
		if projErr != nil {
			if projErr.Code != CodeNotFound {
				return ReleaseAcceptanceGateView{}, projErr
			}
			view.ProjectionStale = true
		} else if !releaseProjectionFresh(proj, rel.SourceVersion) {
			view.ProjectionStale = true
		}
		if recFound {
			view.RequiredMergeSatisfied = mergeBackStatusSatisfied(rec)
		}
	}
	missingGates, aerr := s.missingReleaseGateItems(ctx, rel.TenantID.String(), rel.ID.String())
	if aerr != nil {
		return ReleaseAcceptanceGateView{}, aerr
	}
	view.MissingGateItems = missingGates
	switch {
	case view.MustMerge && (!recFound || !mergeBackComplete(rec, rel.Main)):
		if recFound && mergeBackStatusSatisfied(rec) {
			view.BlockedReason = "merge_back_mismatch"
		} else {
			view.BlockedReason = "merge_required"
		}
	case view.MustMerge && view.ProjectionStale:
		view.BlockedReason = "projection_stale"
	case len(missingGates) > 0:
		view.BlockedReason = "gates_pending"
	}
	view.Allowed = view.BlockedReason == ""
	return view, nil
}

// RecordReleaseAcceptanceSummary stores the execution-side acceptance summary
// on the read-only release projection local view. Acceptance slices (T-12a)
// call it after accepting/returning a release-level acceptance round.
func (s *SyncService) RecordReleaseAcceptanceSummary(ctx context.Context, tenantID, releaseID, result string, round int, at time.Time) (AcceptanceSummaryView, *Error) {
	if s == nil || s.planning == nil || s.store == nil {
		return AcceptanceSummaryView{}, ErrInternal()
	}
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return AcceptanceSummaryView{}, ErrInvalidField("tenant_id", "tenant_id must be a UUID")
	}
	rid, err := uuid.Parse(strings.TrimSpace(releaseID))
	if err != nil {
		return AcceptanceSummaryView{}, ErrInvalidField("release_id", "release_id must be a UUID")
	}
	normalizedResult := strings.ToLower(strings.TrimSpace(result))
	if !validAcceptanceResult(normalizedResult) {
		return AcceptanceSummaryView{}, ErrInvalidField("result", "result must be a valid acceptance result")
	}
	if round < 1 {
		return AcceptanceSummaryView{}, ErrInvalidField("round", "round must be at least 1")
	}
	rel, aerr := s.planning.store.GetRelease(ctx, rid)
	if aerr != nil {
		return AcceptanceSummaryView{}, aerr
	}
	if rel.TenantID != tid {
		return AcceptanceSummaryView{}, ErrNotFound()
	}
	if rel.ArchivedAt != nil {
		return AcceptanceSummaryView{}, ErrInvalidEdge("release is archived")
	}
	if at.IsZero() {
		at = s.nowTime()
	}
	summary := AcceptanceSummaryView{
		Result:    normalizedResult,
		Round:     round,
		UpdatedAt: at.UTC().Format(RFC3339),
	}
	return s.store.SetReleaseAcceptanceSummary(ctx, tid, rid, summary)
}

// CheckReleaseAcceptanceGate exposes the release merge/gate pre-check to
// acceptance slices wired against the same Router.
func (rt *Router) CheckReleaseAcceptanceGate(ctx context.Context, id Identity, scope Scope, releaseID uuid.UUID) (ReleaseAcceptanceGateView, *Error) {
	if rt == nil || rt.sync == nil {
		return ReleaseAcceptanceGateView{}, ErrInternal()
	}
	return rt.sync.CheckReleaseAcceptanceGate(ctx, id, scope, releaseID)
}

// RecordReleaseAcceptanceSummary exposes the execution-local acceptance
// summary writer to acceptance slices wired against the same Router.
func (rt *Router) RecordReleaseAcceptanceSummary(ctx context.Context, tenantID, releaseID, result string, round int, at time.Time) (AcceptanceSummaryView, *Error) {
	if rt == nil || rt.sync == nil {
		return AcceptanceSummaryView{}, ErrInternal()
	}
	return rt.sync.RecordReleaseAcceptanceSummary(ctx, tenantID, releaseID, result, round, at)
}

// ---- HTTP handler ----

func (rt *Router) handleReleaseMerge(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	relID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req ReleaseMergeRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.sync.MergeReleaseBack(r.Context(), id, scope, relID, rev, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, []string{})
}
