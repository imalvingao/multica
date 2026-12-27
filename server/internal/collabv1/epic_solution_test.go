package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type epicHarness struct {
	*reqHarness
	baseStore  *MemoryBaselineStore
	epicStore  *MemoryEpicStore
	solStore   *MemorySolutionStore
	storyStore *MemoryStoryStore
	epicSvc    *EpicService
	solSvc     *SolutionService
	storySvc   *StoryQueryService
	clock      atomic.Int64
}

func newEpicHarness(t *testing.T) *epicHarness {
	t.Helper()
	h := &epicHarness{
		reqHarness: newReqHarness(t),
		baseStore:  NewMemoryBaselineStore(nil, NewMemoryEventStore()),
		epicStore:  NewMemoryEpicStore(),
		solStore:   NewMemorySolutionStore(),
		storyStore: NewMemoryStoryStore(),
	}
	h.epicStore.SetChildren(h.solStore, h.storyStore)
	h.solStore.SetStories(h.storyStore)
	h.epicSvc = RegisterEpicRoutes(h.rt, EpicDeps{
		Epics:        h.epicStore,
		Baselines:    h.baseStore,
		Requirements: h.reqStore,
		Solutions:    h.solStore,
		Stories:      h.storyStore,
	})
	h.solSvc = RegisterSolutionRoutes(h.rt, SolutionDeps{
		Solutions:   h.solStore,
		Epics:       h.epicStore,
		Attachments: h.attStore,
		Stories:     h.storyStore,
	})
	h.storySvc = RegisterStoryQueryRoutes(h.rt, StoryQueryDeps{
		Stories:   h.storyStore,
		Solutions: h.solStore,
	})
	h.clock.Store(0)
	now := func() time.Time {
		base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		return base.Add(time.Duration(h.clock.Add(1)) * time.Second)
	}
	h.epicSvc.Now = now
	h.solSvc.Now = now
	h.storySvc.Now = now
	return h
}

func (h *epicHarness) seedRequirementBaseline(t *testing.T, scope Scope, title, baselineState string, archived bool) (string, string) {
	t.Helper()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	reqID := uuid.NewString()
	baselineID := uuid.NewString()
	req := RequirementRecord{
		ID: reqID, Scope: scope, Type: "requirement", Title: title, State: "baseline_confirmed",
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now,
	}
	if archived {
		at := now
		req.ArchivedAt = &at
		req.ArchivedBy = h.adminA
	}
	h.reqStore.mu.Lock()
	h.reqStore.records[reqID] = req
	h.reqStore.mu.Unlock()
	base := BaselineRecord{
		ID: baselineID, Scope: scope, RequirementID: reqID, No: 1, State: baselineState,
		Title: title + " baseline", Snapshot: map[string]any{"title": title + " baseline"},
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now,
	}
	h.baseStore.mu.Lock()
	h.baseStore.records[baselineID] = base
	h.baseStore.mu.Unlock()
	return reqID, baselineID
}

func (h *epicHarness) seedAttachment(t *testing.T, scope Scope, reqID, filename, contentType string, size int64) string {
	t.Helper()
	ctx := context.Background()
	rec, err := h.attStore.Create(ctx, AttachmentRecord{
		Scope: scope, RequirementID: reqID, Filename: filename, ContentType: contentType,
		SizeBytes: size, SHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Content: []byte("attachment-content"),
	}, h.memberA, time.Date(2026, 12, 27, 11, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seed attachment: %v", err)
	}
	return rec.ID
}

func (h *epicHarness) createEpic(t *testing.T, user, baselineID string, extra map[string]any) map[string]any {
	t.Helper()
	payload := map[string]any{"scope": h.proj1Scope(), "title": "Audit export epic", "baseline": baselineID}
	for k, v := range extra {
		payload[k] = v
	}
	rec := h.do(http.MethodPost, APIPrefix+"/epics", user, jsonBody(payload), map[string]string{HeaderIdempotencyKey: h.nextKey("epic-create")})
	return decodeSuccess(t, rec, http.StatusCreated)
}

func (h *epicHarness) createSolution(t *testing.T, user string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/solutions", user, jsonBody(payload), map[string]string{HeaderIdempotencyKey: h.nextKey("sol-create")})
}

func (h *epicHarness) seedStory(t *testing.T, scope Scope, epicID, title string, refs []string) string {
	t.Helper()
	rec, err := h.storyStore.Create(context.Background(), StoryRecord{
		Scope: scope, EpicID: epicID, Type: StoryTypeUser, Title: title, State: "draft",
		OwnerType: "user", OwnerID: h.memberA, SolutionRefs: refs, Followers: []string{h.leadA},
	}, h.memberA, time.Date(2026, 12, 27, 11, 45, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seed story: %v", err)
	}
	return rec.ID
}

func TestEpicCreateBaselineGateAndCRUD(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementBaseline(t, scope, "Audit export", "confirmed", false)
	_, draftBaselineID := h.seedRequirementBaseline(t, scope, "Draft requirement", "draft", false)
	_, otherProjectBaseline := h.seedRequirementBaseline(t, h.proj2Scope(), "Other project", "confirmed", false)
	_, archivedReqBaseline := h.seedRequirementBaseline(t, scope, "Archived requirement", "confirmed", true)
	tenantBScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	_, crossTenantBaseline := h.seedRequirementBaseline(t, tenantBScope, "Cross tenant", "confirmed", false)

	post := func(payload map[string]any) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(payload), map[string]string{HeaderIdempotencyKey: h.nextKey("epic-bad")})
	}

	// Missing and malformed baseline references.
	e := assertError(t, post(map[string]any{"scope": scope, "title": "No baseline"}), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "baseline" {
		t.Errorf("missing baseline field = %q", e.Field)
	}
	e = assertError(t, post(map[string]any{"scope": scope, "title": "Bad baseline", "baseline": "not-a-uuid"}), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "baseline" {
		t.Errorf("malformed baseline field = %q", e.Field)
	}
	e = assertError(t, post(map[string]any{"scope": scope, "title": "  "}), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "title" {
		t.Errorf("empty title field = %q", e.Field)
	}

	// Unconfirmed and unknown baselines are rejected as baseline-required.
	for _, tc := range []struct {
		name       string
		baselineID string
	}{
		{"draft", draftBaselineID},
		{"unknown", uuid.NewString()},
	} {
		rec := post(map[string]any{"scope": scope, "title": "Epic " + tc.name, "baseline": tc.baselineID})
		err := assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
		if err.Field != "baseline" || err.Message == "" {
			t.Errorf("%s: error = %#v", tc.name, err)
		}
	}
	// Cross-tenant baselines are hidden as not found and audited without the
	// foreign baseline identifier.
	h.audit.Reset()
	rec := post(map[string]any{"scope": scope, "title": "Epic cross tenant", "baseline": crossTenantBaseline})
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "baseline" {
		t.Errorf("cross tenant baseline field = %q", e.Field)
	}
	denials := 0
	for _, a := range h.audit.Records() {
		if a.Action == string(PermBaselineRead) && a.Result == "denied" {
			denials++
			if a.ReasonCode != CodeNotFound || a.TargetID != "" || a.TenantID != h.tenantA || a.Metadata["cross_tenant"] != true {
				t.Errorf("cross tenant baseline denial audit = %#v", a)
			}
		}
	}
	if denials != 1 {
		t.Errorf("cross tenant baseline denial audits = %d, records = %#v", denials, h.audit.Records())
	}
	if items := listItems(t, h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope), nil)); len(items) != 0 {
		t.Errorf("failed baseline gates created epics: %#v", items)
	}
	rec = post(map[string]any{"scope": scope, "title": "Scope mismatch", "baseline": otherProjectBaseline})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = post(map[string]any{"scope": scope, "title": "Archived requirement", "baseline": archivedReqBaseline})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Owner, followers and progress validation.
	rec = post(map[string]any{"scope": scope, "title": "Bad followers", "baseline": baselineID, "followers": "not-an-array"})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "followers" {
		t.Errorf("followers field = %q", e.Field)
	}
	rec = post(map[string]any{"scope": scope, "title": "Bad progress", "baseline": baselineID, "progress": 101})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "progress" {
		t.Errorf("progress field = %q", e.Field)
	}
	rec = post(map[string]any{"scope": scope, "title": "Bad owner", "baseline": baselineID, "owner": 12})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" {
		t.Errorf("owner field = %q", e.Field)
	}
	rec = post(map[string]any{"scope": scope, "title": "Bad baseline type", "baseline": 12})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "baseline" {
		t.Errorf("non-string baseline field = %q", e.Field)
	}

	// Successful creation links the confirmed baseline, deduplicates followers
	// and returns detail lists plus permission-based actions.
	createdBody := h.createEpic(t, h.memberA, baselineID, map[string]any{
		"title":     "  Audit export epic  ",
		"owner":     h.memberA,
		"followers": []string{h.leadA, h.memberA, h.leadA},
		"progress":  25,
	})
	created := requirementData(t, createdBody)
	epicID := created["id"].(string)
	if created["title"] != "Audit export epic" || created["state"] != "draft" || created["progress"] != float64(25) {
		t.Errorf("created epic = %#v", created)
	}
	if created["baseline_id"] != baselineID || created["baseline"] != baselineID || created["requirement_id"] != reqID {
		t.Errorf("created baseline refs = %#v", created)
	}
	if created["requirement_title"] != "Audit export" {
		t.Errorf("requirement_title = %#v", created["requirement_title"])
	}
	if created["owner"] != h.memberA || created["owner_id"] != h.memberA {
		t.Errorf("owner = %#v / %#v", created["owner"], created["owner_id"])
	}
	followers, _ := created["followers"].([]any)
	if len(followers) != 2 || followers[0] != h.leadA || followers[1] != h.memberA {
		t.Errorf("followers = %#v", created["followers"])
	}
	if sols, ok := created["solutions"].([]any); !ok || len(sols) != 0 {
		t.Errorf("solutions = %#v", created["solutions"])
	}
	if stories, ok := created["stories"].([]any); !ok || len(stories) != 0 {
		t.Errorf("stories = %#v", created["stories"])
	}
	code, _ := created["code"].(string)
	if len(code) != 11 || code[:3] != "EP-" {
		t.Errorf("code = %q", code)
	}
	if got := templateActions(t, createdBody); fmt.Sprint(got) != "[update]" {
		t.Errorf("member create actions = %v", got)
	}

	// GET returns the same detail view; guest can read but not write.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+epicID, h.guestA, "", nil)
	got := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if got["id"] != epicID || got["baseline_id"] != baselineID {
		t.Errorf("get epic = %#v", got)
	}
	if _, ok := got["solutions"].([]any); !ok {
		t.Errorf("get detail solutions = %#v", got["solutions"])
	}

	// PATCH requires If-Match and bumps the revision.
	patch := func(user, ifMatch, body string) *httptest.ResponseRecorder {
		return h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, user, body, writeHeaders(h.nextKey("epic-patch"), ifMatch))
	}
	assertError(t, patch(h.memberA, "", `{"title":"No rev"}`), http.StatusBadRequest, CodeInvalidField)
	assertError(t, patch(h.memberA, "99", `{"title":"Stale"}`), http.StatusConflict, CodeRevConflict)
	assertError(t, patch(h.memberA, "1", `{}`), http.StatusBadRequest, CodeInvalidField)
	rec = patch(h.memberA, "1", jsonBody(map[string]any{
		"title": "Renamed epic", "owner": nil, "followers": []string{h.adminA}, "progress": 100,
	}))
	patchedBody := decodeSuccess(t, rec, http.StatusOK)
	patched := requirementData(t, patchedBody)
	if patched["title"] != "Renamed epic" || patched["owner"] != nil || patched["progress"] != float64(100) || patched["rev"] != float64(2) {
		t.Errorf("patched epic = %#v", patched)
	}
	if f, _ := patched["followers"].([]any); len(f) != 1 || f[0] != h.adminA {
		t.Errorf("patched followers = %#v", patched["followers"])
	}
	// Every write requires an idempotency key and replays the stored response.
	noKey := h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, `{"title":"No key"}`, map[string]string{HeaderIfMatch: "2"})
	if noKey.Code == http.StatusOK {
		t.Errorf("patch without idempotency key succeeded")
	}
	replayKey := h.nextKey("epic-replay")
	body := `{"title":"Replayed title"}`
	first := h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, body, writeHeaders(replayKey, "2"))
	firstData := requirementData(t, decodeSuccess(t, first, http.StatusOK))
	second := h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, body, writeHeaders(replayKey, "2"))
	secondData := requirementData(t, decodeSuccess(t, second, http.StatusOK))
	if firstData["rev"] != secondData["rev"] || firstData["title"] != "Replayed title" {
		t.Errorf("idempotent replay changed response: %#v vs %#v", firstData, secondData)
	}
	rev := int64(secondData["rev"].(float64))

	// Archived epics reject further edits and expose no actions.
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.memberA, "", writeHeaders(h.nextKey("epic-del"), fmt.Sprint(rev)))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.adminA, "", writeHeaders(h.nextKey("epic-del"), fmt.Sprint(rev)))
	archivedBody := decodeSuccess(t, rec, http.StatusOK)
	archived := requirementData(t, archivedBody)
	if archived["archived_at"] == nil || archived["rev"] != float64(rev+1) {
		t.Errorf("archived epic = %#v", archived)
	}
	if actions := templateActions(t, archivedBody); len(actions) != 0 {
		t.Errorf("archived actions = %v", actions)
	}
	rec = patch(h.memberA, fmt.Sprint(rev+1), `{"title":"After archive"}`)
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.adminA, "", writeHeaders(h.nextKey("epic-del"), fmt.Sprint(rev+1)))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	// Default list hides archived epics; include_archived shows them.
	list := h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope), nil)
	if items := listItems(t, list); len(items) != 0 {
		t.Errorf("archived epic listed by default: %#v", items)
	}
	list = h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&include_archived=true", nil)
	if items := listItems(t, list); len(items) != 1 || items[0]["id"] != epicID {
		t.Errorf("include_archived list = %#v", items)
	}
}

func (h *epicHarness) listEnvelope(t *testing.T, user, path string, headers map[string]string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+path, user, "", headers)
	return decodeSuccess(t, rec, http.StatusOK)
}

func TestEpicPermissionsCrossTenantAndListFilters(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementBaseline(t, scope, "Audit export", "confirmed", false)

	// Guest cannot create.
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.guestA, jsonBody(map[string]any{
		"scope": scope, "title": "Guest epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("guest-epic")})
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	first := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Epic one", "owner": h.memberA}))
	second := requirementData(t, h.createEpic(t, h.adminA, baselineID, map[string]any{"title": "Epic two"}))
	firstID := first["id"].(string)
	secondID := second["id"].(string)

	// Admin actions include archive; member actions only update.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+firstID, h.adminA, "", nil)
	if actions := templateActions(t, decodeSuccess(t, rec, http.StatusOK)); fmt.Sprint(actions) != "[update archive]" {
		t.Errorf("admin actions = %v", actions)
	}
	// Cross-tenant resources are indistinguishable from missing ones.
	assertError(t, h.do(http.MethodGet, APIPrefix+"/epics/"+firstID, h.adminB, "", nil), http.StatusNotFound, CodeNotFound)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/epics/"+uuid.NewString(), h.memberA, "", nil), http.StatusNotFound, CodeNotFound)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/epics/not-a-uuid", h.memberA, "", nil), http.StatusNotFound, CodeNotFound)

	// List filters and deterministic descending pagination.
	list := h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope), nil)
	items := listItems(t, list)
	if len(items) != 2 || items[0]["id"] != secondID || items[1]["id"] != firstID {
		t.Errorf("ordered list = %#v", items)
	}
	if items[0]["solutions"] != nil || items[0]["stories"] != nil {
		t.Errorf("list items must not include detail arrays: %#v", items[0])
	}
	if items := listItems(t, h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&requirement_id="+reqID, nil)); len(items) != 2 {
		t.Errorf("requirement_id filter = %d items", len(items))
	}
	if items := listItems(t, h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&baseline_id="+baselineID, nil)); len(items) != 2 {
		t.Errorf("baseline_id filter = %d items", len(items))
	}
	if items := listItems(t, h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&owner="+h.memberA, nil)); len(items) != 1 || items[0]["id"] != firstID {
		t.Errorf("owner filter = %#v", items)
	}
	if items := listItems(t, h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&state=draft", nil)); len(items) != 2 {
		t.Errorf("state filter = %d items", len(items))
	}
	if items := listItems(t, h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&state=bogus", nil)); len(items) != 0 {
		t.Errorf("unknown state filter = %#v", items)
	}
	assertError(t, h.do(http.MethodGet, APIPrefix+"/epics?"+h.scopeQuery(scope)+"&owner=bad", h.memberA, "", nil), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/epics?"+h.scopeQuery(scope)+"&include_archived=maybe", h.memberA, "", nil), http.StatusBadRequest, CodeInvalidField)

	page1 := h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&limit=1", nil)
	page1Items := listItems(t, page1)
	cursor, _ := page1["next_cursor"].(string)
	if len(page1Items) != 1 || page1Items[0]["id"] != secondID || cursor == "" {
		t.Fatalf("page1 = %#v cursor=%q", page1Items, cursor)
	}
	page2 := h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(scope)+"&limit=1&cursor="+url.QueryEscape(cursor), nil)
	page2Items := listItems(t, page2)
	if len(page2Items) != 1 || page2Items[0]["id"] != firstID || page2["next_cursor"] != "" {
		t.Errorf("page2 = %#v next=%#v", page2Items, page2["next_cursor"])
	}
}

func TestSolutionCreateValidationAndAttachmentRules(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementBaseline(t, scope, "Audit export", "confirmed", false)
	epic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Solution epic"}))
	epicID := epic["id"].(string)
	otherReqID, _ := h.seedRequirementBaseline(t, scope, "Other requirement", "confirmed", false)

	validFile := h.seedAttachment(t, scope, reqID, "solution-v1.pdf", "application/pdf", 2048)
	wrongReqFile := h.seedAttachment(t, scope, otherReqID, "wrong.pdf", "application/pdf", 2048)
	svgNameFile := h.seedAttachment(t, scope, reqID, "diagram.svg", "application/pdf", 2048)
	svgTypeFile := h.seedAttachment(t, scope, reqID, "diagram.bin", "image/svg+xml", 2048)
	emptyFile := h.seedAttachment(t, scope, reqID, "empty.pdf", "application/pdf", 0)
	hugeFile := h.seedAttachment(t, scope, reqID, "huge.pdf", "application/pdf", MaxAttachmentBytes+1)
	tenantBScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	crossTenantFile := h.seedAttachment(t, tenantBScope, uuid.NewString(), "other.pdf", "application/pdf", 2048)

	basePayload := func() map[string]any {
		return map[string]any{
			"scope": scope, "epic": epicID, "type": "product", "no": "v1",
			"tag": "Initial draft", "reason": "First product solution", "file": validFile,
		}
	}
	create := func(payload map[string]any) *httptest.ResponseRecorder {
		return h.createSolution(t, h.memberA, payload)
	}

	// Epic reference checks.
	payload := basePayload()
	delete(payload, "epic")
	assertError(t, create(payload), http.StatusNotFound, CodeNotFound)
	for _, badEpic := range []string{"not-a-uuid", uuid.NewString()} {
		payload = basePayload()
		payload["epic"] = badEpic
		e := assertError(t, create(payload), http.StatusNotFound, CodeNotFound)
		if e.Field != "epic" {
			t.Errorf("epic error field = %q", e.Field)
		}
	}
	// Cross-tenant epic is hidden as not found.
	tenantBReq, tenantBBaseline := h.seedRequirementBaseline(t, tenantBScope, "Tenant B req", "confirmed", false)
	tenantBEpic := h.epicStore.records
	_ = tenantBReq
	tenantBEpicID := uuid.NewString()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	h.epicStore.mu.Lock()
	tenantBEpic[tenantBEpicID] = EpicRecord{
		ID: tenantBEpicID, Scope: tenantBScope, Code: "EP-BBBBBBBB", Title: "Tenant B epic", State: EpicStateDraft,
		BaselineID: tenantBBaseline, RequirementID: tenantBReq, Followers: []string{}, Rev: 1,
		CreatedBy: h.adminB, UpdatedBy: h.adminB, CreatedAt: now, UpdatedAt: now,
	}
	h.epicStore.mu.Unlock()
	payload = basePayload()
	payload["epic"] = tenantBEpicID
	assertError(t, create(payload), http.StatusNotFound, CodeNotFound)

	// Field validation.
	payload = basePayload()
	payload["type"] = "marketing"
	e := assertError(t, create(payload), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "type" {
		t.Errorf("type field = %q", e.Field)
	}
	for _, field := range []string{"no", "tag", "reason"} {
		payload = basePayload()
		payload[field] = "   "
		e = assertError(t, create(payload), http.StatusBadRequest, CodeInvalidField)
		if e.Field != field {
			t.Errorf("%s field = %q", field, e.Field)
		}
	}
	// Attachment constraints.
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"non-string", 12},
		{"malformed", "not-a-uuid"},
		{"missing attachment", uuid.NewString()},
		{"wrong requirement", wrongReqFile},
		{"svg filename", svgNameFile},
		{"svg content type", svgTypeFile},
		{"zero bytes", emptyFile},
		{"over 50mb", hugeFile},
	} {
		payload = basePayload()
		payload["file"] = tc.value
		e := assertError(t, create(payload), http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" {
			t.Errorf("%s: file error field = %q", tc.name, e.Field)
		}
	}
	payload = basePayload()
	payload["file"] = crossTenantFile
	assertError(t, create(payload), http.StatusNotFound, CodeNotFound)

	// File is optional: null or absent creates an inactive version with no file.
	payload = basePayload()
	payload["no"] = "v0"
	delete(payload, "file")
	rec := create(payload)
	noFileBody := decodeSuccess(t, rec, http.StatusCreated)
	noFile := requirementData(t, noFileBody)
	if noFile["file"] != nil || noFile["file_id"] != nil || noFile["active"] != false || noFile["state"] != "inactive" {
		t.Errorf("solution without file = %#v", noFile)
	}

	// Valid creation reports file metadata and member actions.
	rec = create(basePayload())
	createdBody := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, createdBody)
	if created["epic_id"] != epicID || created["type"] != "product" || created["no"] != "v1" || created["active"] != false || created["stale"] != false {
		t.Errorf("created solution = %#v", created)
	}
	if created["file_id"] != validFile || created["file"] != validFile || created["file_name"] != "solution-v1.pdf" || created["file_size"] != float64(2048) {
		t.Errorf("created file metadata = %#v", created)
	}
	if got := templateActions(t, createdBody); fmt.Sprint(got) != "[update activate]" {
		t.Errorf("member solution actions = %v", got)
	}
	// Duplicate version number within epic+type is rejected.
	payload = basePayload()
	payload["tag"] = "Duplicate number"
	assertError(t, create(payload), http.StatusBadRequest, CodeInvalidField)

	// Epic detail lists related solution IDs in creation order.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+epicID, h.memberA, "", nil)
	epicDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	sols, _ := epicDetail["solutions"].([]any)
	if len(sols) != 2 || sols[0] != noFile["id"] || sols[1] != created["id"] {
		t.Errorf("epic detail solutions = %#v", epicDetail["solutions"])
	}

	// PATCH edits editable fields and clears the file with null.
	solID := created["id"].(string)
	patch := func(user, ifMatch, body string) *httptest.ResponseRecorder {
		return h.do(http.MethodPatch, APIPrefix+"/solutions/"+solID, user, body, writeHeaders(h.nextKey("sol-patch"), ifMatch))
	}
	assertError(t, patch(h.memberA, "99", `{"tag":"Stale"}`), http.StatusConflict, CodeRevConflict)
	assertError(t, patch(h.memberA, "1", `{"type":"tech"}`), http.StatusBadRequest, CodeInvalidField)
	assertError(t, patch(h.memberA, "1", `{"tag":" "}`), http.StatusBadRequest, CodeInvalidField)
	rec = patch(h.memberA, "1", jsonBody(map[string]any{"tag": "Reviewed", "reason": "Updated reason", "file": nil}))
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["tag"] != "Reviewed" || patched["reason"] != "Updated reason" || patched["file"] != nil || patched["file_id"] != nil || patched["rev"] != float64(2) {
		t.Errorf("patched solution = %#v", patched)
	}
	// Re-attaching through PATCH enforces the same constraints.
	assertError(t, patch(h.memberA, "2", jsonBody(map[string]any{"file": svgNameFile})), http.StatusBadRequest, CodeInvalidField)
	rec = patch(h.memberA, "2", jsonBody(map[string]any{"file": validFile}))
	reattached := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if reattached["file_id"] != validFile || reattached["file_name"] != "solution-v1.pdf" {
		t.Errorf("reattached solution = %#v", reattached)
	}

	// An epic with unarchived solution versions cannot be archived; rejection
	// preserves the epic revision and child versions.
	epicRev := int64(epicDetail["rev"].(float64))
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.adminA, "", writeHeaders(h.nextKey("epic-arch"), fmt.Sprint(epicRev)))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+epicID, h.memberA, "", nil)
	afterBlocked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if afterBlocked["rev"] != float64(epicRev) || afterBlocked["state"] != "draft" || afterBlocked["archived_at"] != nil {
		t.Errorf("epic changed after blocked archive = %#v", afterBlocked)
	}
	if gotSols, _ := afterBlocked["solutions"].([]any); len(gotSols) != 2 {
		t.Errorf("epic children changed after blocked archive = %#v", afterBlocked["solutions"])
	}
	// Archived epic rejects new solution versions.
	archivedEpic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Archived solution epic"}))
	archivedEpicID := archivedEpic["id"].(string)
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+archivedEpicID, h.adminA, "", writeHeaders(h.nextKey("epic-arch"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	payload = basePayload()
	payload["epic"] = archivedEpicID
	payload["no"] = "v9"
	assertError(t, create(payload), http.StatusUnprocessableEntity, CodeInvalidEdge)
}

func TestSolutionActivationStaleAndArchive(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementBaseline(t, scope, "Audit export", "confirmed", false)
	epic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Activation epic"}))
	epicID := epic["id"].(string)

	post := func(user string, payload map[string]any) map[string]any {
		rec := h.createSolution(t, user, payload)
		return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	}
	productV1 := post(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v1", "tag": "Product v1", "reason": "Initial product",
	})
	productV2 := post(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v2", "tag": "Product v2", "reason": "Revised product",
	})
	techV1 := post(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "tech", "no": "v1", "tag": "Tech v1", "reason": "Initial tech",
	})
	storyID := h.seedStory(t, scope, epicID, "Story using product v1", []string{productV1["id"].(string)})

	activate := func(user, solID, reason string, ifMatch string) *httptest.ResponseRecorder {
		body := jsonBody(map[string]any{"reason": reason})
		return h.do(http.MethodPost, APIPrefix+"/solutions/"+solID+"/activate", user, body, writeHeaders(h.nextKey("activate"), ifMatch))
	}

	// Reason and If-Match are mandatory.
	assertError(t, activate(h.memberA, productV1["id"].(string), "  ", "1"), http.StatusBadRequest, CodeInvalidField)
	e := assertError(t, activate(h.memberA, productV1["id"].(string), "", "1"), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "reason" {
		t.Errorf("reason field = %q", e.Field)
	}
	assertError(t, activate(h.memberA, productV1["id"].(string), "Activate", "99"), http.StatusConflict, CodeRevConflict)

	// First activation marks product v1 active and leaves tech v1 untouched.
	rec := activate(h.memberA, productV1["id"].(string), "Baseline product version", "1")
	v1Active := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if v1Active["active"] != true || v1Active["state"] != "active" || v1Active["rev"] != float64(2) || v1Active["activation_reason"] != "Baseline product version" {
		t.Errorf("activated product v1 = %#v", v1Active)
	}
	if v1Active["activated_by"] != h.memberA || v1Active["activated_at"] == nil {
		t.Errorf("activation metadata = %#v", v1Active)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+techV1["id"].(string), h.memberA, "", nil)
	if tech := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); tech["active"] != false {
		t.Errorf("tech v1 should remain inactive: %#v", tech)
	}

	// Activating product v2 atomically deactivates product v1 in the same type.
	rec = activate(h.memberA, productV2["id"].(string), "Switch to revised product", "1")
	v2Active := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if v2Active["active"] != true || v2Active["rev"] != float64(2) {
		t.Errorf("activated product v2 = %#v", v2Active)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+productV1["id"].(string), h.memberA, "", nil)
	v1View := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if v1View["active"] != false || v1View["rev"] != float64(3) {
		t.Errorf("deactivated product v1 = %#v", v1View)
	}
	if v1View["stale"] != true || v1View["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("referenced superseded version stale = %#v", v1View)
	}
	// Active (non-referenced) versions are never stale.
	if v2Active["stale"] != false || v2Active["stale_reason"] != nil {
		t.Errorf("active product v2 stale = %#v", v2Active)
	}
	// Separate type can have its own active version.
	rec = activate(h.memberA, techV1["id"].(string), "Activate tech v1", "1")
	if tech := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); tech["active"] != true {
		t.Errorf("activated tech v1 = %#v", tech)
	}
	// Reactivating the already active version is idempotent in state but bumps rev.
	rec = activate(h.memberA, techV1["id"].(string), "Keep tech v1 active", "2")
	if tech := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); tech["active"] != true || tech["rev"] != float64(3) {
		t.Errorf("reactivated tech v1 = %#v", tech)
	}

	// Story query reports stale reference with machine reason and keeps the
	// original fixed reference (no automatic rewrite).
	rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID, h.memberA, "", nil)
	list := decodeSuccess(t, rec, http.StatusOK)
	items := listItems(t, list)
	if len(items) != 1 {
		t.Fatalf("stories = %#v", items)
	}
	story := items[0]
	if story["id"] != storyID || story["stale"] != true || story["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("stale story = %#v", story)
	}
	refs, _ := story["solution_refs"].([]any)
	if len(refs) != 1 || refs[0] != productV1["id"] {
		t.Errorf("story solution_refs rewritten: %#v", story["solution_refs"])
	}
	// Epic detail exposes the story ID.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+epicID, h.memberA, "", nil)
	epicDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	stories, _ := epicDetail["stories"].([]any)
	if len(stories) != 1 || stories[0] != storyID {
		t.Errorf("epic detail stories = %#v", epicDetail["stories"])
	}

	// Solutions list filters and stale flag.
	rec = h.do(http.MethodGet, APIPrefix+"/solutions?"+h.scopeQuery(scope)+"&epic="+epicID, h.memberA, "", nil)
	solItems := listItems(t, decodeSuccess(t, rec, http.StatusOK))
	if len(solItems) != 3 {
		t.Fatalf("solutions list = %#v", solItems)
	}
	byID := map[string]map[string]any{}
	for _, item := range solItems {
		byID[item["id"].(string)] = item
	}
	if byID[productV1["id"].(string)]["stale"] != true || byID[productV2["id"].(string)]["stale"] != false || byID[techV1["id"].(string)]["stale"] != false {
		t.Errorf("solution list stale flags = %#v", solItems)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/solutions?"+h.scopeQuery(scope)+"&epic="+epicID+"&type=tech", h.memberA, "", nil)
	if techItems := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(techItems) != 1 || techItems[0]["id"] != techV1["id"] {
		t.Errorf("type filter = %#v", techItems)
	}

	// Archive boundary: only unreferenced unactivated drafts may be archived.
	// Active, previously activated, and referenced drafts are rejected without
	// changing active state, revision, or references.
	productV3 := post(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v3", "tag": "Product v3", "reason": "Draft product",
	})
	productV4 := post(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v4", "tag": "Product v4", "reason": "Referenced draft product",
	})
	referencedDraftStory := h.seedStory(t, scope, epicID, "Story using draft v4", []string{productV4["id"].(string)})
	_ = referencedDraftStory

	// Stale judgment requires an unarchived story reference: an unreferenced
	// older draft with an active sibling stays fresh, while a referenced draft
	// is reported stale without rewriting the story reference.
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+productV3["id"].(string), h.memberA, "", nil)
	unreferencedDraft := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if unreferencedDraft["active"] != false || unreferencedDraft["stale"] != false || unreferencedDraft["stale_reason"] != nil {
		t.Errorf("unreferenced draft stale flag = %#v", unreferencedDraft)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+productV4["id"].(string), h.memberA, "", nil)
	referencedDraft := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if referencedDraft["active"] != false || referencedDraft["stale"] != true || referencedDraft["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("referenced draft stale flag = %#v", referencedDraft)
	}

	// Active and ever-activated versions are rejected even without story refs.
	archive := func(user, solID, ifMatch string) *httptest.ResponseRecorder {
		return h.do(http.MethodDelete, APIPrefix+"/solutions/"+solID, user, "", writeHeaders(h.nextKey("sol-del"), ifMatch))
	}
	rec = archive(h.adminA, productV1["id"].(string), "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = archive(h.adminA, productV2["id"].(string), "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+productV2["id"].(string), h.memberA, "", nil)
	v2AfterBlocked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if v2AfterBlocked["active"] != true || v2AfterBlocked["rev"] != float64(2) || v2AfterBlocked["archived_at"] != nil {
		t.Errorf("active v2 changed after rejected archive = %#v", v2AfterBlocked)
	}
	// tech v1 was activated previously and is still active.
	rec = archive(h.adminA, techV1["id"].(string), "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+techV1["id"].(string), h.memberA, "", nil)
	techAfterBlocked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if techAfterBlocked["active"] != true || techAfterBlocked["rev"] != float64(3) || techAfterBlocked["archived_at"] != nil {
		t.Errorf("active tech v1 changed after rejected archive = %#v", techAfterBlocked)
	}
	// A draft referenced by an unarchived story cannot be archived.
	rec = archive(h.adminA, productV4["id"].(string), "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+productV4["id"].(string), h.memberA, "", nil)
	v4AfterBlocked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if v4AfterBlocked["active"] != false || v4AfterBlocked["rev"] != float64(1) || v4AfterBlocked["archived_at"] != nil {
		t.Errorf("referenced draft changed after rejected archive = %#v", v4AfterBlocked)
	}
	// Member cannot archive even an unreferenced draft.
	rec = archive(h.memberA, productV3["id"].(string), "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// An unreferenced unactivated draft archives successfully.
	rec = archive(h.adminA, productV3["id"].(string), "1")
	archivedBody := decodeSuccess(t, rec, http.StatusOK)
	archived := requirementData(t, archivedBody)
	if archived["state"] != "archived" || archived["active"] != false || archived["archived_at"] == nil || archived["rev"] != float64(2) {
		t.Errorf("archived solution = %#v", archived)
	}
	if actions := templateActions(t, archivedBody); len(actions) != 0 {
		t.Errorf("archived solution actions = %v", actions)
	}
	// Archived versions reject activate and patch; default list hides them.
	assertError(t, activate(h.memberA, productV3["id"].(string), "Reactivate", "2"), http.StatusUnprocessableEntity, CodeInvalidEdge)
	assertError(t, h.do(http.MethodPatch, APIPrefix+"/solutions/"+productV3["id"].(string), h.memberA, `{"tag":"x"}`, writeHeaders(h.nextKey("sol-patch"), "2")), http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodGet, APIPrefix+"/solutions?"+h.scopeQuery(scope)+"&epic="+epicID, h.memberA, "", nil)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 4 {
		t.Errorf("archived solution listed by default: %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/solutions?"+h.scopeQuery(scope)+"&epic="+epicID+"&include_archived=true", h.memberA, "", nil)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 5 {
		t.Errorf("include_archived solutions = %#v", items)
	}
	// Admin actions on an active version still reflect permission-level write
	// actions; the archive request is rejected by the draft boundary above.
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+techV1["id"].(string), h.adminA, "", nil)
	if actions := templateActions(t, decodeSuccess(t, rec, http.StatusOK)); fmt.Sprint(actions) != "[update archive]" {
		t.Errorf("admin active solution actions = %v", actions)
	}
}

func TestStoryQueryStaleRulesAndFilters(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementBaseline(t, scope, "Audit export", "confirmed", false)
	epic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Story epic"}))
	epicID := epic["id"].(string)

	post := func(no string) map[string]any {
		rec := h.createSolution(t, h.memberA, map[string]any{
			"scope": scope, "epic": epicID, "type": "product", "no": no, "tag": "Tag " + no, "reason": "Reason " + no,
		})
		return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	}
	v1 := post("v1")
	v2 := post("v2")

	// Before any active version exists, referencing an inactive version is not
	// stale because there is no current active version to supersede it.
	noActiveStory := h.seedStory(t, scope, epicID, "Story before activation", []string{v1["id"].(string)})
	// A reference to a missing solution is always stale.
	missingRefStory := h.seedStory(t, scope, epicID, "Story with missing ref", []string{uuid.NewString()})
	// A story with no references is never stale.
	cleanStory := h.seedStory(t, scope, epicID, "Story without refs", nil)
	// An archived story reference is ignored; seed an archived story too.
	archivedStory, err := h.storyStore.Create(context.Background(), StoryRecord{
		Scope: scope, EpicID: epicID, Type: StoryTypeEnabler, Title: "Archived story", State: "done",
		SolutionRefs: []string{v1["id"].(string)},
	}, h.memberA, time.Date(2026, 12, 27, 11, 50, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seed archived story: %v", err)
	}
	at := time.Date(2026, 12, 27, 11, 55, 0, 0, time.UTC)
	h.storyStore.mu.Lock()
	storyRec := h.storyStore.records[archivedStory.ID]
	storyRec.ArchivedAt = &at
	storyRec.ArchivedBy = h.adminA
	h.storyStore.records[archivedStory.ID] = storyRec
	h.storyStore.mu.Unlock()

	// Before activation: only the missing reference is stale.
	recList := h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID, h.memberA, "", nil)
	items := listItems(t, decodeSuccess(t, recList, http.StatusOK))
	byID := map[string]map[string]any{}
	for _, item := range items {
		byID[item["id"].(string)] = item
	}
	if len(items) != 3 {
		t.Fatalf("stale rule stories = %#v", items)
	}
	if _, present := byID[archivedStory.ID]; present {
		t.Errorf("archived story listed by default")
	}
	if byID[noActiveStory]["stale"] != false || byID[noActiveStory]["stale_reason"] != nil {
		t.Errorf("no active version stale = %#v", byID[noActiveStory])
	}
	if byID[missingRefStory]["stale"] != true || byID[missingRefStory]["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("missing ref stale = %#v", byID[missingRefStory])
	}
	if byID[cleanStory]["stale"] != false {
		t.Errorf("clean story stale = %#v", byID[cleanStory])
	}
	// Archived story appears with include_archived and is not stale itself.
	recList = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID+"&include_archived=true", h.memberA, "", nil)
	if all := listItems(t, decodeSuccess(t, recList, http.StatusOK)); len(all) != 4 {
		t.Errorf("include_archived stories = %d", len(all))
	}

	// Activate v2: v1 becomes non-current, so the noActiveStory is now stale.
	activateRec := h.do(http.MethodPost, APIPrefix+"/solutions/"+v2["id"].(string)+"/activate", h.memberA,
		jsonBody(map[string]any{"reason": "Switch to v2"}), writeHeaders(h.nextKey("activate"), "1"))
	decodeSuccess(t, activateRec, http.StatusOK)
	// The archived story does not keep v1 referenced; noActiveStory still does.
	rec := h.do(http.MethodGet, APIPrefix+"/solutions/"+v1["id"].(string), h.memberA, "", nil)
	if v1View := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); v1View["stale"] != true || v1View["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("v1 stale after v2 activation = %#v", v1View)
	}

	recList = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID+"&solution_ref="+v1["id"].(string), h.memberA, "", nil)
	filtered := listItems(t, decodeSuccess(t, recList, http.StatusOK))
	if len(filtered) != 1 || filtered[0]["id"] != noActiveStory || filtered[0]["stale"] != true {
		t.Errorf("solution_ref filter = %#v", filtered)
	}
	if refs, _ := filtered[0]["solution_refs"].([]any); len(refs) != 1 || refs[0] != v1["id"] {
		t.Errorf("solution refs were rewritten: %#v", filtered[0]["solution_refs"])
	}
	// Type and state filters plus validation.
	recList = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID+"&type=user_story", h.memberA, "", nil)
	if typed := listItems(t, decodeSuccess(t, recList, http.StatusOK)); len(typed) != 3 {
		t.Errorf("user_story filter = %#v", typed)
	}
	recList = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID+"&type=enabler_story&include_archived=true", h.memberA, "", nil)
	if enablers := listItems(t, decodeSuccess(t, recList, http.StatusOK)); len(enablers) != 1 || enablers[0]["id"] != archivedStory.ID {
		t.Errorf("enabler_story filter = %#v", enablers)
	}
	recList = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&state=draft", h.memberA, "", nil)
	if stateItems := listItems(t, decodeSuccess(t, recList, http.StatusOK)); len(stateItems) != 3 {
		t.Errorf("state filter = %d", len(stateItems))
	}
	assertError(t, h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&type=epic", h.memberA, "", nil), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic=bad", h.memberA, "", nil), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&solution_ref=bad", h.memberA, "", nil), http.StatusBadRequest, CodeInvalidField)

	// Guest can read stories.
	recList = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID, h.guestA, "", nil)
	decodeSuccess(t, recList, http.StatusOK)
	// Cross-tenant list is empty and cross-tenant resources are not readable.
	recList = h.do(http.MethodGet, APIPrefix+"/stories?scope_kind=project&tenant_id="+h.tenantB+"&workspace_id="+h.wsB1+"&project_id="+h.projB+"&epic="+epicID, h.adminB, "", nil)
	if cross := listItems(t, decodeSuccess(t, recList, http.StatusOK)); len(cross) != 0 {
		t.Errorf("cross tenant stories = %#v", cross)
	}
	assertError(t, h.do(http.MethodGet, APIPrefix+"/solutions/"+v1["id"].(string), h.adminB, "", nil), http.StatusNotFound, CodeNotFound)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/solutions/not-a-uuid", h.memberA, "", nil), http.StatusNotFound, CodeNotFound)
}
