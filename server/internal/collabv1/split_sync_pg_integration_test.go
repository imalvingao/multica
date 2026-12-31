package collabv1

import (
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
