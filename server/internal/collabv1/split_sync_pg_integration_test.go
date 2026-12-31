package collabv1

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

func splitSyncPGPatchStory(t *testing.T, h *pgStoryHarness, storyID, state string, rev int64) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA,
		jsonBody(map[string]any{"state": state}),
		writeHeaders(h.nextKey("b6-story-"+state), formatInt64(rev)))
	return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
}

func formatInt64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func splitSyncPGProgress(t *testing.T, h *pgStoryHarness, tenantID, kind, subjectID, baselineID string) (string, int64, int64, string) {
	t.Helper()
	var value string
	var policyRev, rev int64
	var sourceEvent string
	if err := h.pool.QueryRow(h.ctx, `SELECT value, policy_rev, rev, COALESCE(source_event::text, '')
		FROM collab.split_progress
		WHERE tenant_id = $1::uuid AND kind = $2::text AND subject_id = $3::uuid AND baseline_id = $4::uuid`,
		tenantID, kind, subjectID, baselineID).Scan(&value, &policyRev, &rev, &sourceEvent); err != nil {
		t.Fatalf("read split_progress %s/%s: %v", kind, subjectID, err)
	}
	return value, policyRev, rev, sourceEvent
}

func splitSyncPGEventCount(t *testing.T, h *pgStoryHarness, tenantID, targetID string) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.event
		WHERE tenant_id = $1::uuid AND source = 'split' AND type = 'split.progress.changed'
		  AND refs->>'target_id' = $2`, tenantID, targetID).Scan(&n); err != nil {
		t.Fatalf("count split events: %v", err)
	}
	return n
}

type splitSyncPGRequirementSnapshot struct {
	Rev             int64
	State           string
	CurrentBaseline string
	UpdatedAt       time.Time
	ValuesJSON      string
	RolesJSON       string
	Title           string
}

func splitSyncPGRequirement(t *testing.T, h *pgStoryHarness, id string) splitSyncPGRequirementSnapshot {
	t.Helper()
	var s splitSyncPGRequirementSnapshot
	if err := h.pool.QueryRow(h.ctx, `SELECT rev, state, COALESCE(current_baseline::text, ''), updated_at, values_json::text, roles_json::text, title
		FROM collab.requirement WHERE id = $1::uuid`, id).Scan(&s.Rev, &s.State, &s.CurrentBaseline, &s.UpdatedAt, &s.ValuesJSON, &s.RolesJSON, &s.Title); err != nil {
		t.Fatalf("snapshot requirement: %v", err)
	}
	return s
}

func TestPGSplitSyncTwoHopProgressEventsAndPolicySwitchIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	now := time.Now().UTC()
	templateID := uuid.NewString()
	reqID, baselineID := h.seedPGRequirementBaseline(t, scope, "B6 PG sync requirement", templateID, "confirmed")
	requirementBefore := splitSyncPGRequirement(t, h, reqID)

	// Create the epic through the HTTP handler so the direct epic create feeds
	// the second hop through the unified entry point.
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "B6 PG sync epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("b6-pg-epic")})
	epic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	epicID := epic["id"].(string)

	createStory := func(title string) (string, int64) {
		rec := h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
			"scope": scope, "epic": epicID, "title": title,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("b6-pg-story")})
		story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		return story["id"].(string), int64(story["rev"].(float64))
	}
	storyA, revA := createStory("B6 PG story A")
	storyB, revB := createStory("B6 PG story B")

	// Mixed draft + active -> epic active, requirement in_progress.
	patchedA := splitSyncPGPatchStory(t, h, storyA, "in_progress", revA)
	revA = int64(patchedA["rev"].(float64))
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressActive {
		t.Fatalf("PG epic after mixed story states = %+v", got)
	}
	if value, policyRev, _, source := splitSyncPGProgress(t, h, scope.TenantID, SplitKindEpic, epicID, baselineID); value != SplitProgressActive || policyRev != 1 || source == "" {
		t.Fatalf("PG epic progress after mixed = %q policy=%d source=%q", value, policyRev, source)
	}
	if value, policyRev, _, source := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressInProgress || policyRev != 1 || source == "" {
		t.Fatalf("PG requirement progress after mixed = %q policy=%d source=%q", value, policyRev, source)
	}
	// Event payload carries the causal/rule/version/before/after fields.
	var schema, hop, rule, before, after, causal, actor string
	if err := h.pool.QueryRow(h.ctx, `SELECT payload->>'schema', payload->>'hop', payload->>'rule',
		COALESCE(payload->>'before',''), payload->>'after', payload->>'causal_event_id', actor->>'id'
		FROM collab.event WHERE tenant_id = $1::uuid AND source = 'split' AND type = 'split.progress.changed'
		  AND refs->>'target_id' = $2 ORDER BY created_at ASC, seq ASC LIMIT 1`,
		scope.TenantID, epicID).Scan(&schema, &hop, &rule, &before, &after, &causal, &actor); err != nil {
		t.Fatalf("read split event payload: %v", err)
	}
	if schema != SplitSyncSchemaVersion || hop != SplitSyncHopStoryToEpic || rule != "story_to_epic" || before != "draft" || after != "active" || causal == "" || actor != h.memberA {
		t.Fatalf("split event payload schema=%q hop=%q rule=%q before=%q after=%q causal=%q actor=%q", schema, hop, rule, before, after, causal, actor)
	}

	// All done -> requirement done; reopening rolls back to in_progress.
	patchedA = splitSyncPGPatchStory(t, h, storyA, "done", revA)
	revA = int64(patchedA["rev"].(float64))
	patchedB := splitSyncPGPatchStory(t, h, storyB, "done", revB)
	revB = int64(patchedB["rev"].(float64))
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressDone {
		t.Fatalf("PG epic after all done = %+v", got)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressDone {
		t.Fatalf("PG requirement progress after all done = %q", value)
	}
	patchedB = splitSyncPGPatchStory(t, h, storyB, "in_progress", revB)
	revB = int64(patchedB["rev"].(float64))
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressActive {
		t.Fatalf("PG epic after reopen = %+v", got)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressInProgress {
		t.Fatalf("PG requirement progress after reopen = %q", value)
	}

	// Out-of-order replay of a stale story record with an already-used causal
	// id re-reads the latest rows and emits no duplicate state or event.
	staleStory, serr := h.storyStore.GetByID(h.ctx, storyA)
	if serr != nil || staleStory.State != "done" {
		t.Fatalf("load stale story = %+v err=%+v", staleStory, serr)
	}
	epicBeforeReplay, _ := h.epicStore.GetByID(h.ctx, epicID)
	epicProgressValue, _, epicProgressRev, epicProgressSource := splitSyncPGProgress(t, h, scope.TenantID, SplitKindEpic, epicID, baselineID)
	reqProgressValue, _, reqProgressRev, reqProgressSource := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID)
	epicEventsBefore := splitSyncPGEventCount(t, h, scope.TenantID, epicID)
	reqEventsBefore := splitSyncPGEventCount(t, h, scope.TenantID, reqID)
	stateSync := NewPGSplitSync(h.pool)
	for i := 0; i < 2; i++ {
		if rerr := stateSync.StoryChanged(h.ctx, staleStory, "b6-replay-causal", h.memberA, now); rerr != nil {
			t.Fatalf("PG replay StoryChanged: %+v", rerr)
		}
	}
	epicAfterReplay, _ := h.epicStore.GetByID(h.ctx, epicID)
	if !reflect.DeepEqual(epicBeforeReplay, epicAfterReplay) {
		t.Fatalf("PG replay changed epic: before=%+v after=%+v", epicBeforeReplay, epicAfterReplay)
	}
	if v, _, r, s := splitSyncPGProgress(t, h, scope.TenantID, SplitKindEpic, epicID, baselineID); v != epicProgressValue || r != epicProgressRev || s != epicProgressSource {
		t.Fatalf("PG replay changed epic progress = %q rev=%d source=%q", v, r, s)
	}
	if v, _, r, s := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); v != reqProgressValue || r != reqProgressRev || s != reqProgressSource {
		t.Fatalf("PG replay changed requirement progress = %q rev=%d source=%q", v, r, s)
	}
	if got := splitSyncPGEventCount(t, h, scope.TenantID, epicID); got != epicEventsBefore {
		t.Fatalf("PG replay emitted epic events: before=%d after=%d", epicEventsBefore, got)
	}
	if got := splitSyncPGEventCount(t, h, scope.TenantID, reqID); got != reqEventsBefore {
		t.Fatalf("PG replay emitted requirement events: before=%d after=%d", reqEventsBefore, got)
	}

	// Disabling the policy stops both hops; history stays readable and untouched.
	policyStore := NewPGSplitPolicyStore(h.pool)
	disabled := DefaultSplitPolicyConfig()
	disabled.Enabled = false
	saved, perr := policyStore.SavePolicy(h.ctx, scope, templateID, 1, disabled, h.memberA, now)
	if perr != nil || saved.Rev != 2 || saved.Config.Enabled {
		t.Fatalf("PG disable policy = %+v err=%+v", saved, perr)
	}
	epicBeforeDisable, _ := h.epicStore.GetByID(h.ctx, epicID)
	splitSyncPGPatchStory(t, h, storyA, "blocked", revA)
	if got := splitSyncPGExpectedEpic(t, h, epicID); !reflect.DeepEqual(got, epicBeforeDisable) {
		t.Fatalf("PG disabled policy updated epic: before=%+v after=%+v", epicBeforeDisable, got)
	}
	if v, _, r, s := splitSyncPGProgress(t, h, scope.TenantID, SplitKindEpic, epicID, baselineID); v != epicProgressValue || r != epicProgressRev || s != epicProgressSource {
		t.Fatalf("PG disabled policy updated epic progress = %q rev=%d source=%q", v, r, s)
	}
	if v, _, r, s := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); v != reqProgressValue || r != reqProgressRev || s != reqProgressSource {
		t.Fatalf("PG disabled policy updated requirement progress = %q rev=%d source=%q", v, r, s)
	}
	if got := splitSyncPGEventCount(t, h, scope.TenantID, epicID); got != epicEventsBefore {
		t.Fatalf("PG disabled policy emitted epic events: %d", got)
	}

	// Re-enabling triggers a full recompute: story A is blocked, story B is
	// still in progress, so blocked wins on both hops.
	saved, perr = policyStore.SavePolicy(h.ctx, scope, templateID, saved.Rev, DefaultSplitPolicyConfig(), h.memberA, now)
	if perr != nil || saved.Rev != 3 || !saved.Config.Enabled {
		t.Fatalf("PG enable policy = %+v err=%+v", saved, perr)
	}
	if rerr := stateSync.RecomputeTemplate(h.ctx, scope.TenantID, templateID, h.memberA, now); rerr != nil {
		t.Fatalf("PG RecomputeTemplate: %+v", rerr)
	}
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressBlocked {
		t.Fatalf("PG epic after re-enable recompute = %+v", got)
	}
	if value, policyRev, _, source := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressBlocked || policyRev != 3 || source == "" {
		t.Fatalf("PG requirement progress after re-enable = %q policy=%d source=%q", value, policyRev, source)
	}

	// Direct epic state changes feed the requirement hop through the same path.
	epicRec, gerr := h.epicStore.GetByID(h.ctx, epicID)
	if gerr != nil {
		t.Fatalf("load epic: %+v", gerr)
	}
	epicUpdate := epicRec
	epicUpdate.State = "done"
	if _, uerr := h.epicStore.Update(h.ctx, scope.TenantID, epicID, epicRec.Rev, epicUpdate, h.memberA, now); uerr != nil {
		t.Fatalf("direct epic update: %+v", uerr)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressDone {
		t.Fatalf("PG requirement progress after direct epic update = %q", value)
	}

	// Event dedup is keyed by causal event + hop + target: replays return the
	// existing event id and insert a single row.
	dedupEvent := SplitSyncEventRecord{
		CausalEventID: "b6-event-dedup-cause", Scope: scope, Hop: SplitSyncHopEpicToReq,
		TargetKind: SplitSourceRequirement, TargetID: reqID, BaselineID: baselineID,
		Before: "in_progress", After: "done", PolicyRev: 3, Rule: "epic_to_requirement",
		Actor: h.memberA, At: now,
	}
	eventID1, e1 := stateSync.recordSyncEvent(h.ctx, dedupEvent)
	eventID2, e2 := stateSync.recordSyncEvent(h.ctx, dedupEvent)
	if e1 != nil || e2 != nil || eventID1 == "" || eventID1 != eventID2 {
		t.Fatalf("PG event dedup ids=%q/%q errs=%+v/%+v", eventID1, eventID2, e1, e2)
	}
	var dedupRows int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.event
		WHERE tenant_id = $1::uuid AND source = 'split' AND refs->>'causal_event_id' = $2`,
		scope.TenantID, dedupEvent.CausalEventID).Scan(&dedupRows); err != nil || dedupRows != 1 {
		t.Fatalf("PG event dedup rows = %d err=%v", dedupRows, err)
	}

	// The requirement workflow, baseline pointer and acceptance values remain
	// untouched by all synchronization.
	if requirementAfter := splitSyncPGRequirement(t, h, reqID); !reflect.DeepEqual(requirementBefore, requirementAfter) {
		t.Fatalf("PG requirement mutated by split sync:\nbefore=%+v\nafter=%+v", requirementBefore, requirementAfter)
	}
}

func splitSyncPGExpectedEpic(t *testing.T, h *pgStoryHarness, epicID string) EpicRecord {
	t.Helper()
	rec, err := h.epicStore.GetByID(h.ctx, epicID)
	if err != nil {
		t.Fatalf("load PG epic: %+v", err)
	}
	return rec
}

func TestPGSplitSyncGuardsAndHandoverLockIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	now := time.Now().UTC()
	templateID := uuid.NewString()
	reqID, baselineID := h.seedPGRequirementBaseline(t, scope, "B6 PG guards requirement", templateID, "confirmed")

	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "B6 PG guards epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("b6-pg-guard-epic")})
	epic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	epicID := epic["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "title": "B6 PG guard story",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("b6-pg-guard-story")})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)
	rev := int64(story["rev"].(float64))

	// A story state_linkage target that is a legal slug but has no second-hop
	// mapping must be intercepted before rewriting the epic and record a reason.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{
		"state": "done", "state_linkage": map[string]string{"done": "closed"},
	}), writeHeaders(h.nextKey("b6-pg-guard-missing"), formatInt64(rev)))
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	rev = int64(patched["rev"].(float64))
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != EpicStateDraft {
		t.Fatalf("PG epic rewritten despite missing second-hop mapping = %+v", got)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitKindEpic, epicID, baselineID); value != SplitProgressDraft {
		t.Fatalf("PG epic progress rewritten despite missing second-hop mapping = %q", value)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressPending {
		t.Fatalf("PG requirement progress with missing second-hop mapping = %q", value)
	}
	if got := splitSyncPGReasonCount(t, h, scope.TenantID, SplitSyncReasonMissing); got != 1 {
		t.Fatalf("PG missing second-hop diagnostic count = %d, want 1", got)
	}

	// Update the linkage without changing state, then transition to active.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{
		"state_linkage": map[string]string{"done": "done"},
	}), writeHeaders(h.nextKey("b6-pg-guard-linkage"), formatInt64(rev)))
	patched = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	rev = int64(patched["rev"].(float64))
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"state": "in_progress"}),
		writeHeaders(h.nextKey("b6-pg-guard-active"), formatInt64(rev)))
	patched = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	rev = int64(patched["rev"].(float64))
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressActive {
		t.Fatalf("PG epic after mapped active = %+v", got)
	}

	// Handover lock blocks the automatic rewrite, preserving the old values and
	// recording HANDOVER_LOCKED; clearing the lock lets recompute catch up.
	lockID := uuid.NewString()
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.requirement SET handover_lock_id = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz WHERE id = $4::uuid`,
		lockID, h.memberA, now, reqID); err != nil {
		t.Fatalf("lock requirement: %v", err)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"state": "done"}),
		writeHeaders(h.nextKey("b6-pg-guard-locked"), formatInt64(rev)))
	patched = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	rev = int64(patched["rev"].(float64))
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressActive {
		t.Fatalf("locked requirement allowed PG epic rewrite = %+v", got)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitKindEpic, epicID, baselineID); value != SplitProgressActive {
		t.Fatalf("locked requirement updated PG epic progress = %q", value)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressInProgress {
		t.Fatalf("locked requirement updated PG requirement progress = %q", value)
	}
	if got := splitSyncPGReasonCount(t, h, scope.TenantID, SplitSyncReasonHandoverLocked); got != 1 {
		t.Fatalf("PG handover lock diagnostic count = %d, want 1", got)
	}

	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.requirement SET handover_lock_id = NULL, rev = rev + 1, updated_by = $1::uuid, updated_at = $2::timestamptz WHERE id = $3::uuid`,
		h.memberA, now, reqID); err != nil {
		t.Fatalf("unlock requirement: %v", err)
	}
	stateSync := NewPGSplitSync(h.pool)
	if rerr := stateSync.RecomputeTemplate(h.ctx, scope.TenantID, templateID, h.memberA, now); rerr != nil {
		t.Fatalf("PG recompute after unlock: %+v", rerr)
	}
	if got := splitSyncPGExpectedEpic(t, h, epicID); got.State != SplitProgressDone {
		t.Fatalf("PG epic after unlock recompute = %+v", got)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressDone {
		t.Fatalf("PG requirement progress after unlock recompute = %q", value)
	}
	_ = rev
}

func splitSyncPGReasonCount(t *testing.T, h *pgStoryHarness, tenantID, reason string) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.event
		WHERE tenant_id = $1::uuid AND source = 'split' AND type = 'split.progress.changed'
		  AND refs->>'reason' = $2`, tenantID, reason).Scan(&n); err != nil {
		t.Fatalf("count split events by reason %q: %v", reason, err)
	}
	return n
}

func TestPGSplitSyncConcurrentEpicCompletionSerializesRequirementHop(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	now := time.Now().UTC()
	templateID := uuid.NewString()
	reqID, baselineID := h.seedPGRequirementBaseline(t, scope, "B6 PG concurrent requirement", templateID, "confirmed")

	createEpicStory := func(tag string) (string, string) {
		rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
			"scope": scope, "title": "B6 concurrent epic " + tag, "baseline": baselineID,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("b6-concurrent-epic-" + tag)})
		epic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		epicID := epic["id"].(string)
		rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
			"scope": scope, "epic": epicID, "title": "B6 concurrent story " + tag,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("b6-concurrent-story-" + tag)})
		story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		return epicID, story["id"].(string)
	}
	epicA, storyA := createEpicStory("A")
	epicB, storyB := createEpicStory("B")
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressPending {
		t.Fatalf("initial requirement progress = %q, want pending", value)
	}

	// Hold the requirement projection row so both transactions update their own
	// epic and reach the second hop before either can commit its projection.
	blockerTx, err := h.pool.Begin(h.ctx)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	defer func() { _ = blockerTx.Rollback(h.ctx) }()
	var lockedID string
	if err := blockerTx.QueryRow(h.ctx, `SELECT id::text FROM collab.split_progress
		WHERE tenant_id = $1::uuid AND kind = 'requirement' AND subject_id = $2::uuid AND baseline_id = $3::uuid FOR UPDATE`,
		scope.TenantID, reqID, baselineID).Scan(&lockedID); err != nil {
		t.Fatalf("lock requirement progress row: %v", err)
	}

	type concurrentResult struct {
		tag string
		err error
	}
	results := make(chan concurrentResult, 2)
	start := make(chan struct{})
	runTx := func(tag, storyID, causalID string) {
		staleStory, serr := h.storyStore.GetByID(h.ctx, storyID)
		if serr != nil {
			results <- concurrentResult{tag: tag, err: errors.New("load story: " + serr.Code)}
			return
		}
		tx, txErr := h.pool.Begin(h.ctx)
		if txErr != nil {
			results <- concurrentResult{tag: tag, err: txErr}
			return
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback(h.ctx)
			}
		}()
		if _, uerr := tx.Exec(h.ctx, `UPDATE collab.story SET state = 'done', rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
			WHERE id = $1::uuid AND tenant_id = $4::uuid`, storyID, h.memberA, now, scope.TenantID); uerr != nil {
			results <- concurrentResult{tag: tag, err: uerr}
			return
		}
		<-start
		stateSync := NewPGSplitSync(h.pool)
		if syncErr := stateSync.StoryChanged(withContextTx(h.ctx, tx), staleStory, causalID, h.memberA, now); syncErr != nil {
			results <- concurrentResult{tag: tag, err: errors.New("sync: " + syncErr.Code)}
			return
		}
		if cerr := tx.Commit(h.ctx); cerr != nil {
			results <- concurrentResult{tag: tag, err: cerr}
			return
		}
		committed = true
		results <- concurrentResult{tag: tag, err: nil}
	}
	go runTx("A", storyA, "b6-concurrent-a")
	go runTx("B", storyB, "b6-concurrent-b")
	close(start)

	// Wait until both transactions are blocked on the projection row or the
	// serialization lock, then release the blocker.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if qerr := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM pg_locks WHERE NOT granted`).Scan(&waiting); qerr == nil && waiting >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("concurrent transactions did not reach the projection lock in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := blockerTx.Rollback(h.ctx); err != nil {
		t.Fatalf("release blocker lock: %v", err)
	}
	for i := 0; i < 2; i++ {
		res := <-results
		if res.err != nil {
			t.Fatalf("concurrent transaction %s failed: %v", res.tag, res.err)
		}
	}

	if got := splitSyncPGExpectedEpic(t, h, epicA); got.State != SplitProgressDone {
		t.Fatalf("PG epic A after concurrent completion = %+v", got)
	}
	if got := splitSyncPGExpectedEpic(t, h, epicB); got.State != SplitProgressDone {
		t.Fatalf("PG epic B after concurrent completion = %+v", got)
	}
	if value, _, _, _ := splitSyncPGProgress(t, h, scope.TenantID, SplitSourceRequirement, reqID, baselineID); value != SplitProgressDone {
		t.Fatalf("PG requirement progress after concurrent completion = %q, want done", value)
	}

	// Replaying both causal events changes nothing and duplicates no events.
	eventsBefore := splitSyncPGEventCount(t, h, scope.TenantID, reqID) + splitSyncPGEventCount(t, h, scope.TenantID, epicA) + splitSyncPGEventCount(t, h, scope.TenantID, epicB)
	stateSync := NewPGSplitSync(h.pool)
	for _, tc := range []struct {
		storyID, causal string
	}{{storyA, "b6-concurrent-a"}, {storyB, "b6-concurrent-b"}} {
		stale, serr := h.storyStore.GetByID(h.ctx, tc.storyID)
		if serr != nil {
			t.Fatalf("load story for replay: %+v", serr)
		}
		if rerr := stateSync.StoryChanged(h.ctx, stale, tc.causal, h.memberA, now); rerr != nil {
			t.Fatalf("replay StoryChanged %s: %+v", tc.causal, rerr)
		}
	}
	eventsAfter := splitSyncPGEventCount(t, h, scope.TenantID, reqID) + splitSyncPGEventCount(t, h, scope.TenantID, epicA) + splitSyncPGEventCount(t, h, scope.TenantID, epicB)
	if eventsAfter != eventsBefore {
		t.Fatalf("PG replay emitted duplicate events: before=%d after=%d", eventsBefore, eventsAfter)
	}
	var duplicateGroups int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM (
		SELECT refs->>'causal_event_id', refs->>'hop', refs->>'target_kind', refs->>'target_id', COALESCE(refs->>'reason', '')
		FROM collab.event WHERE tenant_id = $1::uuid AND source = 'split' AND type = 'split.progress.changed'
		GROUP BY 1,2,3,4,5 HAVING count(*) > 1
	) d`, scope.TenantID).Scan(&duplicateGroups); err != nil {
		t.Fatalf("check duplicate split events: %v", err)
	}
	if duplicateGroups != 0 {
		t.Fatalf("PG duplicate split event groups = %d", duplicateGroups)
	}
}
