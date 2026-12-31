package collabv1

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSplitPolicyConfigPublishValidation(t *testing.T) {
	if err := validateSplitPolicyConfig(DefaultSplitPolicyConfig()); err != nil {
		t.Fatalf("default policy invalid: %+v", err)
	}

	missingStory := DefaultSplitPolicyConfig()
	delete(missingStory.StoryToEpic, "done")
	if err := validateSplitPolicyConfig(missingStory); err == nil || err.Code != CodeInvalidField || err.Field != "config.story_to_epic" {
		t.Fatalf("missing story mapping validation = %+v", err)
	}

	missingEpic := DefaultSplitPolicyConfig()
	delete(missingEpic.EpicToRequirement, "active")
	if err := validateSplitPolicyConfig(missingEpic); err == nil || err.Code != CodeInvalidField || err.Field != "config.epic_to_requirement" {
		t.Fatalf("missing epic mapping validation = %+v", err)
	}

	customUnmapped := DefaultSplitPolicyConfig()
	customUnmapped.StoryToEpic["ready"] = "planned"
	if err := validateSplitPolicyConfig(customUnmapped); err == nil || err.Field != "config.epic_to_requirement" {
		t.Fatalf("custom target without epic mapping validation = %+v", err)
	}

	badTarget := DefaultSplitPolicyConfig()
	badTarget.EpicToRequirement["active"] = "active"
	if err := validateSplitPolicyConfig(badTarget); err == nil || err.Field != "config.epic_to_requirement" {
		t.Fatalf("invalid requirement target validation = %+v", err)
	}

	badAgent := DefaultSplitPolicyConfig()
	bad := "not-a-uuid"
	badAgent.Agents.Epic = &bad
	if err := validateSplitPolicyConfig(badAgent); err == nil || err.Field != "config.agents.epic" {
		t.Fatalf("invalid agent validation = %+v", err)
	}

	customMapped := DefaultSplitPolicyConfig()
	customMapped.StoryToEpic["ready"] = "planned"
	customMapped.EpicToRequirement["planned"] = "in_progress"
	if err := validateSplitPolicyConfig(customMapped); err != nil {
		t.Fatalf("mapped custom target invalid: %+v", err)
	}

	// Template-aware publishing must cover custom story sources and linked
	// epic targets declared by the template.
	customTemplate := &TemplateRecord{StoryStateLinkage: map[string]string{"ready": "planned"}}
	if err := validateSplitPolicyConfigForTemplate(DefaultSplitPolicyConfig(), customTemplate); err == nil || err.Field != "config.story_to_epic" {
		t.Fatalf("template custom source missing from policy = %+v", err)
	}
	missingSecondHop := DefaultSplitPolicyConfig()
	missingSecondHop.StoryToEpic["ready"] = "planned"
	if err := validateSplitPolicyConfigForTemplate(missingSecondHop, customTemplate); err == nil || err.Field != "config.epic_to_requirement" {
		t.Fatalf("template custom target without second hop = %+v", err)
	}
	if err := validateSplitPolicyConfigForTemplate(customMapped, customTemplate); err != nil {
		t.Fatalf("complete template policy rejected: %+v", err)
	}
	unlinkedTarget := &TemplateRecord{StoryStateLinkage: map[string]string{"done": "archived"}}
	if err := validateSplitPolicyConfigForTemplate(DefaultSplitPolicyConfig(), unlinkedTarget); err == nil || err.Field != "config.epic_to_requirement" {
		t.Fatalf("template linkage target without second hop = %+v", err)
	}
	if reason := splitEpicTargetReason("Bad!", DefaultSplitPolicyConfig()); reason != SplitSyncReasonInvalidTransition {
		t.Fatalf("invalid epic target reason = %q", reason)
	}
	if reason := splitEpicTargetReason("closed", DefaultSplitPolicyConfig()); reason != SplitSyncReasonMissing {
		t.Fatalf("unmapped epic target reason = %q", reason)
	}
}

func TestSplitAggregateMappedRules(t *testing.T) {
	cases := []struct {
		name   string
		values []string
		want   string
	}{
		{"empty", nil, ""},
		{"all initial", []string{"draft", "draft"}, "draft"},
		{"all done", []string{"done", "done"}, "done"},
		{"blocked wins over done", []string{"done", "blocked", "active"}, "blocked"},
		{"mixed is in progress", []string{"draft", "active"}, "active"},
		{"mixed done and active", []string{"done", "active"}, "active"},
		{"uniform custom target", []string{"closed", "closed"}, "closed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := splitAggregateMapped(tc.values, SplitProgressDraft, SplitProgressActive); got != tc.want {
				t.Fatalf("aggregate(%v) = %q, want %q", tc.values, got, tc.want)
			}
		})
	}
}

func newSplitSyncFixture(t *testing.T) (*splitFixture, *MemorySplitProgressStore, *MemorySplitSync) {
	t.Helper()
	var progress *MemorySplitProgressStore
	var stateSync *MemorySplitSync
	f := newSplitFixtureWith(t, func(deps *SplitDeps) {
		stories := deps.Stories.(*MemoryStoryStore)
		epics := deps.Epics.(*MemoryEpicStore)
		policies := deps.Policies.(*MemorySplitPolicyReader)
		progress = NewMemorySplitProgressStore()
		stateSync = NewMemorySplitSync(stories, epics, policies, progress)
		stateSync.Requirements = deps.Requirements
		stories.SetSplitSync(stateSync)
		deps.Progress = progress
		deps.StateSync = stateSync
	})
	return f, progress, stateSync
}

func splitSyncUpdateStory(t *testing.T, f *splitFixture, storyID string, mutate func(*StoryRecord)) StoryRecord {
	t.Helper()
	cur, err := f.stories.GetByID(f.ctx, storyID)
	if err != nil {
		t.Fatalf("load story: %+v", err)
	}
	mutate(&cur)
	updated, uerr := f.stories.Update(f.ctx, f.tenantA, cur.ID, cur.Rev, cur, f.adminA, f.nextNow())
	if uerr != nil {
		t.Fatalf("update story: %+v", uerr)
	}
	return updated
}

func splitSyncProgress(t *testing.T, f *splitFixture, store *MemorySplitProgressStore, tenantID, kind, subjectID, baselineID string) SplitProgressRecord {
	t.Helper()
	rec, ok, err := store.GetProgress(f.ctx, tenantID, kind, subjectID, baselineID)
	if err != nil {
		t.Fatalf("read progress: %+v", err)
	}
	if !ok {
		t.Fatalf("progress row %s/%s/%s missing", kind, subjectID, baselineID)
	}
	return rec
}

func splitSyncTraceProgress(t *testing.T, f *splitFixture, kind, id string) SplitTraceProgress {
	t.Helper()
	rec := f.do(http.MethodGet, splitTracePath(kind, id, "", 0), humanP(f.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	raw, err := json.Marshal(body["data"])
	if err != nil {
		t.Fatalf("marshal trace: %v", err)
	}
	var trace SplitTraceResponse
	if err := json.Unmarshal(raw, &trace); err != nil {
		t.Fatalf("decode trace: %v body=%s", err, raw)
	}
	return trace.Progress
}

func TestSplitSyncAC6MixedDoneReopenAndRequirementReadOnly(t *testing.T) {
	f, progress, _ := newSplitSyncFixture(t)
	req, baseline := f.eligibleRequirement("AC6 sync requirement", nil)
	epic := f.seedEpic(req, baseline.ID, "AC6 sync epic", EpicStateDraft)
	storyA := f.seedStory(epic, baseline.ID, "Story A", "draft", nil)
	storyB := f.seedStory(epic, baseline.ID, "Story B", "draft", nil)
	requirementBefore, rerr := f.reqs.GetByID(f.ctx, req.ID)
	if rerr != nil {
		t.Fatalf("load requirement before: %+v", rerr)
	}

	// Mixed draft + active maps to epic active and requirement in_progress.
	splitSyncUpdateStory(t, f, storyA.ID, func(rec *StoryRecord) { rec.State = "in_progress" })
	epicRec, gerr := f.epics.GetByID(f.ctx, epic.ID)
	if gerr != nil || epicRec.State != SplitProgressActive {
		t.Fatalf("epic after mixed states = %+v err=%+v", epicRec, gerr)
	}
	epicProgress := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID)
	if epicProgress.Value != SplitProgressActive {
		t.Fatalf("epic progress = %+v", epicProgress)
	}
	reqProgress := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	if reqProgress.Value != SplitProgressInProgress {
		t.Fatalf("requirement progress after mixed = %+v", reqProgress)
	}
	if trace := splitSyncTraceProgress(t, f, SplitSourceRequirement, req.ID); trace.Value != SplitProgressInProgress || trace.SyncStatus != SyncStatusSuccess {
		t.Fatalf("trace progress after mixed = %+v", trace)
	}

	// All stories done maps to epic done and requirement done.
	splitSyncUpdateStory(t, f, storyA.ID, func(rec *StoryRecord) { rec.State = "done" })
	splitSyncUpdateStory(t, f, storyB.ID, func(rec *StoryRecord) { rec.State = "done" })
	epicRec, _ = f.epics.GetByID(f.ctx, epic.ID)
	if epicRec.State != SplitProgressDone {
		t.Fatalf("epic after all done = %+v", epicRec)
	}
	reqProgress = splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	if reqProgress.Value != SplitProgressDone {
		t.Fatalf("requirement progress after all done = %+v", reqProgress)
	}

	// Reopening one story rolls both projections back to in progress.
	splitSyncUpdateStory(t, f, storyB.ID, func(rec *StoryRecord) { rec.State = "in_progress" })
	epicRec, _ = f.epics.GetByID(f.ctx, epic.ID)
	if epicRec.State != SplitProgressActive {
		t.Fatalf("epic after reopen = %+v", epicRec)
	}
	reqProgress = splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	if reqProgress.Value != SplitProgressInProgress {
		t.Fatalf("requirement progress after reopen = %+v", reqProgress)
	}

	// Blocked wins over every other mapped state.
	splitSyncUpdateStory(t, f, storyA.ID, func(rec *StoryRecord) { rec.State = "blocked" })
	epicRec, _ = f.epics.GetByID(f.ctx, epic.ID)
	if epicRec.State != SplitProgressBlocked {
		t.Fatalf("epic after blocked = %+v", epicRec)
	}
	reqProgress = splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	if reqProgress.Value != SplitProgressBlocked {
		t.Fatalf("requirement progress after blocked = %+v", reqProgress)
	}

	// The requirement workflow, baseline pointer and acceptance values stay read-only.
	requirementAfter, rerr := f.reqs.GetByID(f.ctx, req.ID)
	if rerr != nil {
		t.Fatalf("load requirement after: %+v", rerr)
	}
	if !reflect.DeepEqual(requirementBefore, requirementAfter) {
		t.Fatalf("requirement mutated by split sync:\nbefore=%+v\nafter=%+v", requirementBefore, requirementAfter)
	}
}

func TestSplitSyncPolicySwitchStopAndRecompute(t *testing.T) {
	f, progress, _ := newSplitSyncFixture(t)
	req, baseline := f.eligibleRequirement("AC6 toggle requirement", nil)
	epic := f.seedEpic(req, baseline.ID, "AC6 toggle epic", EpicStateDraft)
	storyA := f.seedStory(epic, baseline.ID, "Toggle A", "draft", nil)
	storyB := f.seedStory(epic, baseline.ID, "Toggle B", "draft", nil)
	splitSyncUpdateStory(t, f, storyA.ID, func(rec *StoryRecord) { rec.State = "in_progress" })
	splitSyncUpdateStory(t, f, storyA.ID, func(rec *StoryRecord) { rec.State = "blocked" })

	waitReqTrace := splitSyncTraceProgress(t, f, SplitSourceRequirement, req.ID)
	waitEpicTrace := splitSyncTraceProgress(t, f, SplitKindEpic, epic.ID)
	if waitReqTrace.SyncStatus != SyncStatusSuccess || waitEpicTrace.SyncStatus != SyncStatusSuccess {
		t.Fatalf("trace before disable was not success: req=%+v epic=%+v", waitReqTrace, waitEpicTrace)
	}

	// Turn the mapping off: later story changes stop updating both hops and events.
	disabled := DefaultSplitPolicyConfig()
	disabled.Enabled = false
	saved, perr := f.svc.PutTemplatePolicy(f.ctx, f.human(f.adminA), f.template.ID, 1, disabled, Scope{})
	if perr != nil {
		t.Fatalf("disable policy: %+v", perr)
	}
	if saved.Rev != 2 || saved.Config.Enabled {
		t.Fatalf("disabled policy response = %+v", saved)
	}
	epicBefore, _ := f.epics.GetByID(f.ctx, epic.ID)
	epicProgressBefore := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID)
	reqProgressBefore := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	eventsBefore := len(progress.Events())

	splitSyncUpdateStory(t, f, storyA.ID, func(rec *StoryRecord) { rec.State = "done" })
	splitSyncUpdateStory(t, f, storyB.ID, func(rec *StoryRecord) { rec.State = "done" })
	// Trace keeps the historical value and timestamp but marks the projection
	// disabled instead of success while the mapping is off.
	for _, tc := range []struct {
		kind string
		id   string
		rec  SplitProgressRecord
	}{{SplitSourceRequirement, req.ID, reqProgressBefore}, {SplitKindEpic, epic.ID, epicProgressBefore}, {SplitSourceStory, storyA.ID, epicProgressBefore}} {
		trace := splitSyncTraceProgress(t, f, tc.kind, tc.id)
		if trace.Value != tc.rec.Value || trace.UpdatedAt != formatTime(tc.rec.UpdatedAt) || trace.SyncStatus != SplitSyncStatusDisabled {
			t.Fatalf("disabled trace %s = %+v, want historical value=%q updated=%s status=%s", tc.kind, trace, tc.rec.Value, formatTime(tc.rec.UpdatedAt), SplitSyncStatusDisabled)
		}
	}
	epicAfterDisable, _ := f.epics.GetByID(f.ctx, epic.ID)
	if !reflect.DeepEqual(epicBefore, epicAfterDisable) {
		t.Fatalf("disabled policy updated epic: before=%+v after=%+v", epicBefore, epicAfterDisable)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID); !reflect.DeepEqual(got, epicProgressBefore) {
		t.Fatalf("disabled policy updated epic progress: before=%+v after=%+v", epicProgressBefore, got)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); !reflect.DeepEqual(got, reqProgressBefore) {
		t.Fatalf("disabled policy updated requirement progress: before=%+v after=%+v", reqProgressBefore, got)
	}
	if got := len(progress.Events()); got != eventsBefore {
		t.Fatalf("disabled policy emitted events: before=%d after=%d", eventsBefore, got)
	}

	// Re-enable triggers a full recompute of the template projections.
	saved, perr = f.svc.PutTemplatePolicy(f.ctx, f.human(f.adminA), f.template.ID, saved.Rev, DefaultSplitPolicyConfig(), Scope{})
	if perr != nil {
		t.Fatalf("enable policy: %+v", perr)
	}
	if saved.Rev != 3 || !saved.Config.Enabled {
		t.Fatalf("enabled policy response = %+v", saved)
	}
	epicAfterEnable, _ := f.epics.GetByID(f.ctx, epic.ID)
	if epicAfterEnable.State != SplitProgressDone {
		t.Fatalf("epic after re-enable recompute = %+v", epicAfterEnable)
	}
	reqProgress := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	if reqProgress.Value != SplitProgressDone || reqProgress.PolicyRev != saved.Rev {
		t.Fatalf("requirement progress after re-enable = %+v", reqProgress)
	}
	for _, tc := range []struct {
		kind string
		id   string
	}{{SplitSourceRequirement, req.ID}, {SplitKindEpic, epic.ID}, {SplitSourceStory, storyA.ID}} {
		trace := splitSyncTraceProgress(t, f, tc.kind, tc.id)
		if trace.Value != SplitProgressDone || trace.SyncStatus != SyncStatusSuccess {
			t.Fatalf("trace after re-enable %s = %+v", tc.kind, trace)
		}
	}
	if len(progress.Events()) <= eventsBefore {
		t.Fatalf("re-enable recompute did not emit events")
	}
}

func TestSplitSyncStateLinkagePrecedenceAndMissingMapping(t *testing.T) {
	f, progress, _ := newSplitSyncFixture(t)
	req, baseline := f.eligibleRequirement("Linkage sync requirement", nil)
	epic := f.seedEpic(req, baseline.ID, "Linkage sync epic", EpicStateDraft)
	story := f.seedStory(epic, baseline.ID, "Linkage story", "draft", nil)

	// state_linkage overrides the template mapping for the same source state.
	splitSyncUpdateStory(t, f, story.ID, func(rec *StoryRecord) {
		rec.State = "done"
		rec.StateLinkage = map[string]string{"done": "closed"}
	})
	epicRec, _ := f.epics.GetByID(f.ctx, epic.ID)
	if epicRec.State != EpicStateDraft {
		t.Fatalf("epic rewritten despite missing second-hop mapping = %+v", epicRec)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID); got.Value != SplitProgressDraft {
		t.Fatalf("epic progress rewritten despite missing second-hop mapping = %+v", got)
	}
	// "closed" has no epic_to_requirement mapping: keep both old values and
	// record a MISSING_MAPPING diagnostic before rewriting the epic.
	reqProgress := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	if reqProgress.Value != SplitProgressPending {
		t.Fatalf("requirement progress with missing mapping = %+v", reqProgress)
	}
	foundMissing := false
	for _, ev := range progress.Events() {
		if ev.Hop == SplitSyncHopEpicToReq && ev.Reason == SplitSyncReasonMissing && ev.TargetID == req.ID {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("missing mapping diagnostic event not recorded: %+v", progress.Events())
	}

	// Explicit custom slug mapping (state_linkage -> planned, planned -> in_progress)
	// projects the requirement progress.
	epic2 := f.seedEpic(req, baseline.ID, "Custom mapping epic", EpicStateDraft)
	story2 := f.seedStory(epic2, baseline.ID, "Custom mapping story", "draft", nil)
	custom := DefaultSplitPolicyConfig()
	custom.StoryToEpic["ready"] = "planned"
	custom.EpicToRequirement["planned"] = "in_progress"
	f.splitPolicies.SetPolicy(f.tenantA, f.template.ID, 2, custom)
	splitSyncUpdateStory(t, f, story2.ID, func(rec *StoryRecord) {
		rec.State = "ready"
		rec.StateLinkage = map[string]string{"ready": "planned"}
	})
	epic2Rec, _ := f.epics.GetByID(f.ctx, epic2.ID)
	if epic2Rec.State != "planned" {
		t.Fatalf("epic with mapped custom slug = %+v", epic2Rec)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic2.ID, baseline.ID); got.Value != SplitProgressInProgress {
		t.Fatalf("custom epic progress = %+v", got)
	}
}

func TestSplitSyncHandoverLockBlocksAndRecomputeUnlocks(t *testing.T) {
	f, progress, stateSync := newSplitSyncFixture(t)
	req, baseline := f.eligibleRequirement("Locked sync requirement", nil)
	epic := f.seedEpic(req, baseline.ID, "Locked sync epic", EpicStateDraft)
	story := f.seedStory(epic, baseline.ID, "Locked sync story", "draft", nil)
	splitSyncUpdateStory(t, f, story.ID, func(rec *StoryRecord) { rec.State = "in_progress" })
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); got.Value != SplitProgressInProgress {
		t.Fatalf("requirement progress before lock = %+v", got)
	}

	lockID := testUUID(t, 99001)
	f.updateRequirement(req.ID, func(rec *RequirementRecord) { rec.HandoverLockID = lockID })
	splitSyncUpdateStory(t, f, story.ID, func(rec *StoryRecord) { rec.State = "done" })
	if got, _ := f.epics.GetByID(f.ctx, epic.ID); got.State != SplitProgressActive {
		t.Fatalf("locked requirement allowed epic rewrite = %+v", got)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID); got.Value != SplitProgressActive {
		t.Fatalf("locked requirement updated epic progress = %+v", got)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); got.Value != SplitProgressInProgress {
		t.Fatalf("locked requirement updated requirement progress = %+v", got)
	}
	foundLocked := false
	for _, ev := range progress.Events() {
		if ev.Reason == SplitSyncReasonHandoverLocked && ev.TargetID == epic.ID {
			foundLocked = true
		}
	}
	if !foundLocked {
		t.Fatalf("handover lock diagnostic not recorded: %+v", progress.Events())
	}

	f.updateRequirement(req.ID, func(rec *RequirementRecord) { rec.HandoverLockID = "" })
	if err := stateSync.RecomputeTemplate(f.ctx, f.tenantA, f.template.ID, f.adminA, f.nextNow()); err != nil {
		t.Fatalf("recompute after unlock: %+v", err)
	}
	if got, _ := f.epics.GetByID(f.ctx, epic.ID); got.State != SplitProgressDone {
		t.Fatalf("epic after unlock recompute = %+v", got)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); got.Value != SplitProgressDone {
		t.Fatalf("requirement progress after unlock recompute = %+v", got)
	}
}

func TestSplitTemplatePolicyValidationAndActivationCustomSource(t *testing.T) {
	f, _, _ := newSplitSyncFixture(t)
	tplSvc := RegisterTemplateRoutes(f.rt, f.templates)
	tplSvc.Policies = f.splitPolicies
	tplSvc.Now = func() time.Time { return f.now }

	cfg := splitTestTemplateConfig()
	cfg.StoryStateLinkage = map[string]string{"ready": "planned"}
	cfg.Normalize()
	rec, terr := f.templates.Create(f.ctx, TemplateRecord{
		Scope: f.projAScope(), Type: "requirement", Name: "Custom source draft", State: TemplateVersionDraft,
	}, f.adminA, f.nextNow())
	if terr != nil {
		t.Fatalf("create draft template: %+v", terr)
	}
	// Store a template with the custom linkage while keeping rev 1 for PUT tests.
	created, uerr := f.templates.UpdateConfig(f.ctx, f.tenantA, rec.ID, rec.Rev, rec.Name, cfg, f.adminA, f.nextNow())
	if uerr != nil {
		t.Fatalf("configure custom source template: %+v", uerr)
	}
	path := APIPrefix + "/templates/" + created.ID + "/split-policy"

	put := func(cfg SplitPolicyConfig, rev string) *httptest.ResponseRecorder {
		return f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": cfg}), map[string]string{HeaderIfMatch: rev})
	}
	// Missing custom source ready is rejected by PUT.
	if e := assertError(t, put(DefaultSplitPolicyConfig(), "1"), http.StatusBadRequest, CodeInvalidField); e.Field != "config.story_to_epic" {
		t.Fatalf("missing template source field = %q", e.Field)
	}
	readyOnly := DefaultSplitPolicyConfig()
	readyOnly.StoryToEpic["ready"] = "planned"
	if e := assertError(t, put(readyOnly, "1"), http.StatusBadRequest, CodeInvalidField); e.Field != "config.epic_to_requirement" {
		t.Fatalf("missing second hop field = %q", e.Field)
	}
	// Activation without a complete stored policy is rejected against the
	// template's actual custom source domain.
	activate := func(id string, rev int64) *httptest.ResponseRecorder {
		return f.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", humanP(f.adminA), "",
			writeHeaders(uuid.NewString(), formatInt64(rev)))
	}
	activateFail := activate(created.ID, created.Rev)
	if e := assertError(t, activateFail, http.StatusBadRequest, CodeInvalidField); e.Field != "config.story_to_epic" {
		t.Fatalf("activation custom source field = %q", e.Field)
	}
	complete := DefaultSplitPolicyConfig()
	complete.StoryToEpic["ready"] = "planned"
	complete.EpicToRequirement["planned"] = "in_progress"
	if rec := put(complete, "1"); rec.Code != http.StatusOK {
		t.Fatalf("complete custom policy PUT status = %d body=%s", rec.Code, rec.Body.String())
	}
	activated := templateData(t, decodeSuccess(t, activate(created.ID, created.Rev), http.StatusOK))
	if activated["state"] != TemplateVersionActive {
		t.Fatalf("activated template = %+v", activated)
	}

	// Activation also rejects a stored policy that predates a template linkage
	// change, and passes after the policy is completed.
	rec2, terr := f.templates.Create(f.ctx, TemplateRecord{
		Scope: f.projAScope(), Type: "requirement", Name: "Stale policy draft", State: TemplateVersionDraft,
	}, f.adminA, f.nextNow())
	if terr != nil {
		t.Fatalf("create second draft template: %+v", terr)
	}
	path2 := APIPrefix + "/templates/" + rec2.ID + "/split-policy"
	if r := f.do(http.MethodPut, path2, humanP(f.adminA), jsonBody(map[string]any{"config": DefaultSplitPolicyConfig()}), map[string]string{HeaderIfMatch: "1"}); r.Code != http.StatusOK {
		t.Fatalf("base policy PUT status = %d body=%s", r.Code, r.Body.String())
	}
	cfg2 := splitTestTemplateConfig()
	cfg2.StoryStateLinkage = map[string]string{"ready": "planned"}
	cfg2.Normalize()
	updated, uerr := f.templates.UpdateConfig(f.ctx, f.tenantA, rec2.ID, rec2.Rev, rec2.Name, cfg2, f.adminA, f.nextNow())
	if uerr != nil {
		t.Fatalf("link custom source into template: %+v", uerr)
	}
	staleActivate := activate(updated.ID, updated.Rev)
	if e := assertError(t, staleActivate, http.StatusBadRequest, CodeInvalidField); e.Field != "config.story_to_epic" {
		t.Fatalf("stale policy activation field = %q", e.Field)
	}
	if r := f.do(http.MethodPut, path2, humanP(f.adminA), jsonBody(map[string]any{"config": complete}), map[string]string{HeaderIfMatch: "2"}); r.Code != http.StatusOK {
		t.Fatalf("updated custom policy PUT status = %d body=%s", r.Code, r.Body.String())
	}
	if r := activate(updated.ID, updated.Rev); r.Code != http.StatusOK {
		t.Fatalf("activation after policy update status = %d body=%s", r.Code, r.Body.String())
	}
}

func TestSplitSyncReplayNoDuplicateAndReadsLatestData(t *testing.T) {
	f, progress, stateSync := newSplitSyncFixture(t)
	req, baseline := f.eligibleRequirement("Replay sync requirement", nil)
	epic := f.seedEpic(req, baseline.ID, "Replay sync epic", EpicStateDraft)
	story := f.seedStory(epic, baseline.ID, "Replay story", "draft", nil)
	doneStory := splitSyncUpdateStory(t, f, story.ID, func(rec *StoryRecord) { rec.State = "done" })
	reopened := splitSyncUpdateStory(t, f, story.ID, func(rec *StoryRecord) { rec.State = "in_progress" })

	epicBefore, _ := f.epics.GetByID(f.ctx, epic.ID)
	epicProgressBefore := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID)
	reqProgressBefore := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID)
	eventsBefore := len(progress.Events())

	// An out-of-order replay carrying the stale done record and the same causal
	// id reads the latest story row and leaves both projections untouched.
	for i := 0; i < 2; i++ {
		if err := stateSync.StoryChanged(f.ctx, doneStory, "replay-causal-event", f.adminA, f.nextNow()); err != nil {
			t.Fatalf("replay StoryChanged: %+v", err)
		}
	}
	epicAfter, _ := f.epics.GetByID(f.ctx, epic.ID)
	if !reflect.DeepEqual(epicBefore, epicAfter) {
		t.Fatalf("replay changed epic: before=%+v after=%+v", epicBefore, epicAfter)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitKindEpic, epic.ID, baseline.ID); !reflect.DeepEqual(got, epicProgressBefore) {
		t.Fatalf("replay changed epic progress: before=%+v after=%+v", epicProgressBefore, got)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); !reflect.DeepEqual(got, reqProgressBefore) {
		t.Fatalf("replay changed requirement progress: before=%+v after=%+v", reqProgressBefore, got)
	}
	if got := len(progress.Events()); got != eventsBefore {
		t.Fatalf("replay emitted events: before=%d after=%d", eventsBefore, got)
	}
	if reopened.State != "in_progress" {
		t.Fatalf("current story state = %q", reopened.State)
	}

	// Event dedup is keyed by causal event + hop + target.
	ev := SplitSyncEventRecord{
		CausalEventID: "dedup-cause", Scope: req.Scope, Hop: SplitSyncHopEpicToReq,
		TargetKind: SplitSourceRequirement, TargetID: req.ID, BaselineID: baseline.ID,
		Before: "draft", After: "in_progress", PolicyRev: 1, Rule: "epic_to_requirement",
		Actor: f.adminA, At: f.nextNow(),
	}
	id1, ok1 := progress.appendEvent(ev)
	id2, ok2 := progress.appendEvent(ev)
	if !ok1 || id1 == "" || ok2 || id2 != "" {
		t.Fatalf("event dedup id1=%q ok1=%v id2=%q ok2=%v", id1, ok1, id2, ok2)
	}
}

func TestSplitPolicyHTTPGetPutValidationPermissionsAndRecompute(t *testing.T) {
	f, progress, _ := newSplitSyncFixture(t)
	path := APIPrefix + "/templates/" + f.template.ID + "/split-policy"

	getRec := f.do(http.MethodGet, path, humanP(f.memberA), "", nil)
	getBody := decodeSuccess(t, getRec, http.StatusOK)
	getRaw, _ := json.Marshal(getBody["data"])
	var defaultPolicy SplitPolicy
	if err := json.Unmarshal(getRaw, &defaultPolicy); err != nil {
		t.Fatalf("decode default policy: %v", err)
	}
	if defaultPolicy.Rev != 1 || !defaultPolicy.Config.Enabled || !reflect.DeepEqual(defaultPolicy.Config, DefaultSplitPolicyConfig()) {
		t.Fatalf("default policy response = %+v", defaultPolicy)
	}

	// Guests can read the policy, members cannot publish it.
	guestRec := f.do(http.MethodGet, path, humanP(f.guestA), "", nil)
	decodeSuccess(t, guestRec, http.StatusOK)

	memberPut := f.do(http.MethodPut, path, humanP(f.memberA), jsonBody(map[string]any{"config": DefaultSplitPolicyConfig()}), map[string]string{HeaderIfMatch: "1"})
	assertError(t, memberPut, http.StatusForbidden, CodeDenied)

	missingIfMatch := f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": DefaultSplitPolicyConfig()}), nil)
	if e := assertError(t, missingIfMatch, http.StatusBadRequest, CodeInvalidField); e.Field != HeaderIfMatch {
		t.Fatalf("missing If-Match field = %q", e.Field)
	}

	invalidCoverage := DefaultSplitPolicyConfig()
	delete(invalidCoverage.StoryToEpic, "done")
	rec := f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": invalidCoverage}), map[string]string{HeaderIfMatch: "1"})
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "config.story_to_epic" {
		t.Fatalf("missing coverage field = %q", e.Field)
	}
	customUnmapped := DefaultSplitPolicyConfig()
	customUnmapped.StoryToEpic["ready"] = "planned"
	rec = f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": customUnmapped}), map[string]string{HeaderIfMatch: "1"})
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "config.epic_to_requirement" {
		t.Fatalf("custom slug field = %q", e.Field)
	}
	badEnum := DefaultSplitPolicyConfig()
	badEnum.EpicToRequirement["active"] = "active"
	rec = f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": badEnum}), map[string]string{HeaderIfMatch: "1"})
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "config.epic_to_requirement" {
		t.Fatalf("target enum field = %q", e.Field)
	}

	// Disable the policy. Story changes under a disabled policy do not project.
	disabled := DefaultSplitPolicyConfig()
	disabled.Enabled = false
	rec = f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": disabled}), map[string]string{HeaderIfMatch: "1"})
	disabledSaved := SplitPolicy{}
	rawDisabled, _ := json.Marshal(decodeSuccess(t, rec, http.StatusOK)["data"])
	if err := json.Unmarshal(rawDisabled, &disabledSaved); err != nil || disabledSaved.Rev != 2 || disabledSaved.Config.Enabled {
		t.Fatalf("disable response = %+v err=%v", disabledSaved, err)
	}

	req, baseline := f.eligibleRequirement("HTTP recompute requirement", nil)
	epic := f.seedEpic(req, baseline.ID, "HTTP recompute epic", EpicStateDraft)
	story := f.seedStory(epic, baseline.ID, "HTTP recompute story", "draft", nil)
	splitSyncUpdateStory(t, f, story.ID, func(r *StoryRecord) { r.State = "blocked" })
	if _, ok, _ := progress.GetProgress(f.ctx, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); ok {
		t.Fatalf("disabled policy still wrote requirement progress")
	}
	if epicRec, _ := f.epics.GetByID(f.ctx, epic.ID); epicRec.State != EpicStateDraft {
		t.Fatalf("disabled policy updated epic = %+v", epicRec)
	}

	// Stale If-Match conflicts without side effects.
	stale := f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": DefaultSplitPolicyConfig()}), map[string]string{HeaderIfMatch: "1"})
	assertError(t, stale, http.StatusConflict, CodeRevConflict)

	// Re-enable triggers full recompute over the template's epics/stories.
	rec = f.do(http.MethodPut, path, humanP(f.adminA), jsonBody(map[string]any{"config": DefaultSplitPolicyConfig()}), map[string]string{HeaderIfMatch: "2"})
	enabledSaved := SplitPolicy{}
	rawEnabled, _ := json.Marshal(decodeSuccess(t, rec, http.StatusOK)["data"])
	if err := json.Unmarshal(rawEnabled, &enabledSaved); err != nil || enabledSaved.Rev != 3 || !enabledSaved.Config.Enabled {
		t.Fatalf("enable response = %+v err=%v", enabledSaved, err)
	}
	if epicRec, _ := f.epics.GetByID(f.ctx, epic.ID); epicRec.State != SplitProgressBlocked {
		t.Fatalf("epic after HTTP re-enable recompute = %+v", epicRec)
	}
	if got := splitSyncProgress(t, f, progress, f.tenantA, SplitSourceRequirement, req.ID, baseline.ID); got.Value != SplitProgressBlocked || got.PolicyRev != 3 {
		t.Fatalf("requirement progress after HTTP re-enable = %+v", got)
	}
	getRec = f.do(http.MethodGet, path, humanP(f.memberA), "", nil)
	getBody = decodeSuccess(t, getRec, http.StatusOK)
	getRaw, _ = json.Marshal(getBody["data"])
	var latest SplitPolicy
	if err := json.Unmarshal(getRaw, &latest); err != nil || latest.Rev != 3 || !latest.Config.Enabled {
		t.Fatalf("latest policy GET = %+v err=%v", latest, err)
	}
}
