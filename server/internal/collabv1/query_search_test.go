package collabv1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func TestParseQ(t *testing.T) {
	cases := []struct {
		name        string
		target      string
		wantQ       string
		wantPresent bool
		wantErr     bool
	}{
		{name: "absent", target: "/requirements", wantPresent: false},
		{name: "empty present", target: "/requirements?q=", wantPresent: true},
		{name: "trimmed", target: "/requirements?q=%20%20Audit%20%20", wantQ: "Audit", wantPresent: true},
		{name: "128 unicode chars", target: "/requirements?q=" + url.QueryEscape(strings.Repeat("测", 128)), wantQ: strings.Repeat("测", 128), wantPresent: true},
		{name: "over 128 unicode chars", target: "/requirements?q=" + url.QueryEscape(strings.Repeat("测", 129)), wantErr: true},
		{name: "multiple values", target: "/requirements?q=a&q=b", wantErr: true},
	}
	for _, cfg := range cases {
		t.Run(cfg.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, cfg.target, nil)
			got, present, err := ParseQ(req)
			if cfg.wantErr {
				if err == nil || err.Code != CodeInvalidField || err.Field != "q" {
					t.Fatalf("ParseQ() error = %#v, want INVALID_FIELD q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseQ() unexpected error = %#v", err)
			}
			if got != cfg.wantQ || present != cfg.wantPresent {
				t.Fatalf("ParseQ() = (%q, %v), want (%q, %v)", got, present, cfg.wantQ, cfg.wantPresent)
			}
		})
	}
}

func TestMatchQueryText(t *testing.T) {
	id := "11111111-1111-4111-8111-111111111111"
	other := "22222222-2222-4222-8222-222222222222"
	if !MatchQueryText("", id, "Anything") {
		t.Fatal("empty q must match every record")
	}
	if !MatchQueryText("aUdIt", id, "Quarterly Audit Export") {
		t.Fatal("q must match display fields case-insensitively")
	}
	if !MatchQueryText("1111-4111", id, "Other") {
		t.Fatal("id fragment must match as substring")
	}
	if !MatchQueryText(strings.ToUpper(id), id, "Other") {
		t.Fatal("complete UUID must match id exactly regardless of case")
	}
	if MatchQueryText(other, id, "Title mentioning "+other) {
		t.Fatal("complete UUID must not match display fields")
	}
	if !MatchQueryText("100%_done", id, "100%_done literally") || MatchQueryText("100%", id, "100 percent") {
		t.Fatal("LIKE wildcards must be matched literally in memory")
	}
}

func TestEscapeLikeAndQPredicates(t *testing.T) {
	if got := escapeLikeText(`A%b_C\D`); got != `a\%b\_c\\d` {
		t.Fatalf("escapeLikeText() = %q", got)
	}
	var sb strings.Builder
	args := []any{"tenant"}
	next := 2
	appendQCondition(&sb, "id", []string{"title"}, "audit", &args, &next)
	if got := sb.String(); got != ` AND (id::text ILIKE $2 ESCAPE '\' OR title ILIKE $2 ESCAPE '\')` {
		t.Fatalf("appendQCondition() = %q", got)
	}
	if len(args) != 2 || args[1] != "%audit%" || next != 3 {
		t.Fatalf("appendQCondition args = %#v next=%d", args, next)
	}
	sb.Reset()
	args = []any{"tenant"}
	next = 2
	appendQCondition(&sb, "id", []string{"title"}, strings.ToUpper("11111111-1111-4111-8111-111111111111"), &args, &next)
	if got := sb.String(); got != " AND id = $2::uuid" {
		t.Fatalf("UUID appendQCondition() = %q", got)
	}
	if len(args) != 2 || args[1] != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("UUID appendQCondition args = %#v", args)
	}
	b := &queryBuilder{}
	addQToBuilder(b, "id", []string{"name", "number"}, "Rel_1%")
	if len(b.args) != 1 || b.args[0] != `%rel\_1\%%` || len(b.conds) != 1 {
		t.Fatalf("addQToBuilder = args %#v conds %#v", b.args, b.conds)
	}
}

func TestMemoryStoreQueryParity(t *testing.T) {
	ctx := context.Background()
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	scopeA := Scope{Kind: ScopeKindProject, TenantID: tenantA, WorkspaceID: testUUID(t, 10), ProjectID: testUUID(t, 20)}
	scopeA2 := Scope{Kind: ScopeKindProject, TenantID: tenantA, WorkspaceID: testUUID(t, 10), ProjectID: testUUID(t, 21)}
	scopeB := Scope{Kind: ScopeKindProject, TenantID: tenantB, WorkspaceID: testUUID(t, 12), ProjectID: testUUID(t, 22)}
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	reqStore := NewMemoryRequirementStore()
	reqA := uuid.NewString()
	reqWild := uuid.NewString()
	reqOtherScope := uuid.NewString()
	reqStore.records[reqA] = RequirementRecord{ID: reqA, Scope: scopeA, Title: "Audit Export", Type: "requirement", State: "draft", UpdatedAt: t0}
	reqStore.records[reqWild] = RequirementRecord{ID: reqWild, Scope: scopeA, Title: "100% rollout", Type: "requirement", State: "draft", UpdatedAt: t0.Add(time.Second)}
	reqStore.records[reqOtherScope] = RequirementRecord{ID: reqOtherScope, Scope: scopeA2, Title: "Audit Export", Type: "requirement", State: "draft", UpdatedAt: t0}
	if got := memoryRequirementIDs(t, reqStore, tenantA, scopeA, RequirementFilter{Q: "AuDiT"}); strings.Join(got, ",") != reqA {
		t.Fatalf("requirement q title = %v", got)
	}
	if got := memoryRequirementIDs(t, reqStore, tenantA, scopeA, RequirementFilter{Q: "100%"}); strings.Join(got, ",") != reqWild {
		t.Fatalf("requirement q literal %% = %v", got)
	}
	if got := memoryRequirementIDs(t, reqStore, tenantA, scopeA, RequirementFilter{Q: strings.ToUpper(reqA)}); strings.Join(got, ",") != reqA {
		t.Fatalf("requirement q uuid = %v", got)
	}
	if got := memoryRequirementIDs(t, reqStore, tenantA, scopeA, RequirementFilter{Q: reqA[:13]}); strings.Join(got, ",") != reqA {
		t.Fatalf("requirement q id fragment = %v", got)
	}

	epicStore := NewMemoryEpicStore()
	epicA := uuid.NewString()
	epicStore.records[epicA] = EpicRecord{ID: epicA, Scope: scopeA, Code: "EPIC-07", Title: "Checkout revamp", State: "draft"}
	if got, _ := epicStore.List(ctx, tenantA, scopeA, EpicFilter{Q: "epic-07"}); len(got) != 1 || got[0].ID != epicA {
		t.Fatalf("epic q code = %#v", got)
	}

	solStore := NewMemorySolutionStore()
	solA := uuid.NewString()
	solStore.records[solA] = SolutionRecord{ID: solA, Scope: scopeA, No: "SOL-1", Tag: "性能优化", Type: "technical"}
	if got, _ := solStore.List(ctx, tenantA, scopeA, SolutionFilter{Q: "优化"}); len(got) != 1 || got[0].ID != solA {
		t.Fatalf("solution q tag = %#v", got)
	}

	storyStore := NewMemoryStoryStore()
	storyA := uuid.NewString()
	storyStore.records[storyA] = StoryRecord{ID: storyA, Scope: scopeA, Title: "Export audit CSV", Type: "story", State: "draft"}
	if got, _ := storyStore.List(ctx, tenantA, scopeA, StoryFilter{Q: "csv"}); len(got) != 1 || got[0].ID != storyA {
		t.Fatalf("story q title = %#v", got)
	}

	baseStore := NewMemoryBaselineStore(nil, NewMemoryEventStore())
	baseEarly := uuid.NewString()
	baseLate := uuid.NewString()
	baseStore.records[baseLate] = BaselineRecord{ID: baseLate, Scope: scopeA, No: 908173, Target: "Rollback plan", CreatedAt: t0.Add(time.Second)}
	baseStore.records[baseEarly] = BaselineRecord{ID: baseEarly, Scope: scopeA, No: 908172, Target: "Release baseline", CreatedAt: t0}
	baseStore.records[uuid.NewString()] = BaselineRecord{ID: uuid.NewString(), Scope: scopeB, No: 908172, Target: "Release baseline", CreatedAt: t0}
	gotBase, _ := baseStore.List(ctx, tenantA, scopeA, BaselineFilter{Q: "908172"})
	if len(gotBase) != 1 || gotBase[0].ID != baseEarly {
		t.Fatalf("baseline q no = %#v", gotBase)
	}
	allBase, _ := baseStore.List(ctx, tenantA, scopeA, BaselineFilter{})
	if len(allBase) != 2 || allBase[0].ID != baseEarly || allBase[1].ID != baseLate {
		t.Fatalf("baseline stable order = %#v", allBase)
	}

	changeStore := NewMemoryChangeStore()
	chgEarly := uuid.NewString()
	chgLate := uuid.NewString()
	changeStore.records[chgLate] = ChangeRecord{ID: chgLate, Scope: scopeA, Reason: "Second reason", State: "draft", CreatedAt: t0.Add(time.Second)}
	changeStore.records[chgEarly] = ChangeRecord{ID: chgEarly, Scope: scopeA, Reason: "Customer timeline change", State: "draft", CreatedAt: t0}
	changeStore.records[uuid.NewString()] = ChangeRecord{ID: uuid.NewString(), Scope: scopeB, Reason: "Customer timeline change", State: "draft", CreatedAt: t0}
	gotChg, _ := changeStore.List(ctx, tenantA, scopeA, ChangeFilter{Q: "TIMELINE"})
	if len(gotChg) != 1 || gotChg[0].ID != chgEarly {
		t.Fatalf("change q reason = %#v", gotChg)
	}
	allChg, _ := changeStore.List(ctx, tenantA, scopeA, ChangeFilter{})
	if len(allChg) != 2 || allChg[0].ID != chgEarly || allChg[1].ID != chgLate {
		t.Fatalf("change stable order = %#v", allChg)
	}

	planning := NewMemoryPlanningStore()
	tenantUUID := uuid.MustParse(tenantA)
	actorUUID := uuid.MustParse(testUUID(t, 30))
	sharedScope := shared.Scope{
		Kind:        shared.ScopeProject,
		TenantID:    tenantUUID,
		WorkspaceID: uuidPtr(t, testUUID(t, 10)),
		ProjectID:   uuidPtr(t, testUUID(t, 20)),
		ScopeKey:    uuid.MustParse(testUUID(t, 20)),
	}
	meta, err := shared.NewRecordMeta(tenantUUID, sharedScope, actorUUID, t0)
	if err != nil {
		t.Fatalf("NewRecordMeta: %v", err)
	}
	iterA := meta
	iterA.ID = uuid.MustParse(uuid.NewString())
	iterB := meta
	iterB.ID = uuid.MustParse(uuid.NewString())
	relA := meta
	relA.ID = uuid.MustParse(uuid.NewString())
	planning.iterations[iterA.ID] = Iteration{RecordMeta: iterA, Name: "Sprint Alpha", State: "planned"}
	planning.iterations[iterB.ID] = Iteration{RecordMeta: iterB, Name: "Sprint Beta", State: "planned"}
	planning.releases[relA.ID] = Release{RecordMeta: relA, Number: "REL-2027.1", Name: "January Release", State: "planned"}
	if got, _ := planning.ListIterations(ctx, IterationFilter{TenantID: tenantUUID, Scope: sharedScope, Q: "ALPHA"}); len(got) != 1 || got[0].ID != iterA.ID {
		t.Fatalf("iteration q name = %#v", got)
	}
	if got, _ := planning.ListReleases(ctx, ReleaseFilter{TenantID: tenantUUID, Scope: sharedScope, Q: "2027.1"}); len(got) != 1 || got[0].ID != relA.ID {
		t.Fatalf("release q number = %#v", got)
	}
	if got, _ := planning.ListReleases(ctx, ReleaseFilter{TenantID: tenantUUID, Scope: sharedScope, Q: "january"}); len(got) != 1 || got[0].ID != relA.ID {
		t.Fatalf("release q name = %#v", got)
	}
}

func uuidPtr(t *testing.T, raw string) *uuid.UUID {
	t.Helper()
	parsed, err := uuid.Parse(raw)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", raw, err)
	}
	return &parsed
}

func memoryRequirementIDs(t *testing.T, store *MemoryRequirementStore, tenantID string, scope Scope, filter RequirementFilter) []string {
	t.Helper()
	records, err := store.List(context.Background(), tenantID, scope, filter)
	if err != nil {
		t.Fatalf("List() error = %#v", err)
	}
	out := make([]string, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.ID)
	}
	return out
}

func TestRequirementHTTPQuerySearchAndPagination(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))
	create := func(title string) string {
		rec := h.createRequirement(t, h.memberA, map[string]any{
			"scope": h.proj1Scope(), "type": "requirement", "title": title,
			"values": map[string]any{"category": "feature"},
		})
		return rec["id"].(string)
	}
	firstID := create("Audit Export")
	create("Billing Export")
	wildID := create("100% rollout")

	query := h.scopeQuery(h.proj1Scope())
	path := APIPrefix + "/requirements?" + query

	// Case-insensitive search returns all matches without a cursor.
	body := decodeSuccess(t, h.do(http.MethodGet, path+"&q=EXPORT", h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, body)) != 2 || body["next_cursor"] != "" {
		t.Fatalf("q=EXPORT body = %#v", body)
	}
	// Literal wildcard matching.
	body = decodeSuccess(t, h.do(http.MethodGet, path+"&q="+url.QueryEscape("100%"), h.memberA, "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, body)); len(ids) != 1 || ids[0] != wildID {
		t.Fatalf("q=100%% ids = %v", ids)
	}
	// Complete UUID exact match.
	body = decodeSuccess(t, h.do(http.MethodGet, path+"&q="+strings.ToUpper(firstID), h.memberA, "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, body)); len(ids) != 1 || ids[0] != firstID {
		t.Fatalf("q=UUID ids = %v", ids)
	}
	body = decodeSuccess(t, h.do(http.MethodGet, path+"&q="+uuid.NewString(), h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, body)) != 0 {
		t.Fatalf("unknown UUID should return no items: %#v", body)
	}

	// Pagination with q: cursor round-trip and fingerprint binding.
	page1 := decodeSuccess(t, h.do(http.MethodGet, path+"&q=export&limit=1", h.memberA, "", nil), http.StatusOK)
	next, _ := page1["next_cursor"].(string)
	if next == "" || len(listItems(t, page1)) != 1 {
		t.Fatalf("page1 = %#v", page1)
	}
	page2 := decodeSuccess(t, h.do(http.MethodGet, path+"&q=export&limit=1&cursor="+url.QueryEscape(next), h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, page2)) != 1 || page2["next_cursor"] != "" {
		t.Fatalf("page2 = %#v", page2)
	}
	if itemIDs(listItems(t, page1))[0] == itemIDs(listItems(t, page2))[0] {
		t.Fatal("pages returned the same item")
	}
	rec := h.do(http.MethodGet, path+"&q=audit&limit=1&cursor="+url.QueryEscape(next), h.memberA, "", nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "cursor" {
		t.Fatalf("cursor mismatch field = %q", e.Field)
	}

	// Legacy filters keep working together with q.
	body = decodeSuccess(t, h.do(http.MethodGet, path+"&q=export&state=draft&type=requirement", h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, body)) != 2 {
		t.Fatalf("legacy filters with q = %#v", body)
	}

	// Invalid q/limit/cursor.
	badQ := h.do(http.MethodGet, path+"&q="+url.QueryEscape(strings.Repeat("x", 129)), h.memberA, "", nil)
	if e := assertError(t, badQ, http.StatusBadRequest, CodeInvalidField); e.Field != "q" {
		t.Fatalf("invalid q field = %q", e.Field)
	}
	badLimit := h.do(http.MethodGet, path+"&q=export&limit=0", h.memberA, "", nil)
	if e := assertError(t, badLimit, http.StatusBadRequest, CodeInvalidField); e.Field != "limit" {
		t.Fatalf("invalid limit field = %q", e.Field)
	}
	badCursor := h.do(http.MethodGet, path+"&q=export&cursor=not-base64", h.memberA, "", nil)
	if e := assertError(t, badCursor, http.StatusBadRequest, CodeInvalidField); e.Field != "cursor" {
		t.Fatalf("invalid cursor field = %q", e.Field)
	}

	// Authentication and scope isolation.
	unauth := httptest.NewRequest(http.MethodGet, path, nil)
	rec = httptest.NewRecorder()
	h.router.ServeHTTP(rec, unauth)
	assertError(t, rec, http.StatusUnauthorized, CodeUnauthenticated)
	foreign := h.do(http.MethodGet, path+"&q=export", h.adminB, "", nil)
	if foreign.Code != http.StatusNotFound && foreign.Code != http.StatusForbidden {
		t.Fatalf("foreign q list status = %d body=%s", foreign.Code, foreign.Body.String())
	}
}

func TestBaselineChangeHTTPQueryLegacyAndPagination(t *testing.T) {
	h := newBaselineHarness(t)
	scope := h.proj1Scope()
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	h.baseStore.mu.Lock()
	for i, target := range []string{"Release baseline", "Rollback baseline", "Release baseline"} {
		id := uuid.NewString()
		h.baseStore.records[id] = BaselineRecord{
			ID: id, Scope: scope, RequirementID: uuid.NewString(), No: int64(10 + i), State: "confirmed",
			Title: "Baseline " + target, Target: target, Snapshot: map[string]any{},
			Rev: 1, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: t0.Add(time.Duration(i) * time.Second), UpdatedAt: t0,
		}
	}
	h.baseStore.mu.Unlock()
	h.changeStore.mu.Lock()
	for i, reason := range []string{"Customer request", "Scope reduction", "Customer request"} {
		id := uuid.NewString()
		h.changeStore.records[id] = ChangeRecord{
			ID: id, Scope: scope, RequirementID: uuid.NewString(), FromID: uuid.NewString(), Kind: "standard",
			Reason: reason, State: "draft", Rev: 1, CreatedBy: h.memberA, UpdatedBy: h.memberA,
			CreatedAt: t0.Add(time.Duration(i) * time.Second), UpdatedAt: t0,
		}
	}
	h.changeStore.mu.Unlock()

	q := h.scopeQuery(scope)
	// Legacy behavior without q: unpaginated and no cursor.
	legacy := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines?"+q, h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, legacy)) != 3 || legacy["next_cursor"] != "" {
		t.Fatalf("baseline legacy = %#v", legacy)
	}
	// Explicit q enables filtering and pagination.
	page1 := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines?"+q+"&q=release&limit=1", h.memberA, "", nil), http.StatusOK)
	next, _ := page1["next_cursor"].(string)
	if len(listItems(t, page1)) != 1 || next == "" {
		t.Fatalf("baseline q page1 = %#v", page1)
	}
	page2 := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines?"+q+"&q=release&limit=1&cursor="+url.QueryEscape(next), h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, page2)) != 1 || page2["next_cursor"] != "" {
		t.Fatalf("baseline q page2 = %#v", page2)
	}
	// Explicit empty q also enables pagination over all candidates.
	emptyQ := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines?"+q+"&q=&limit=2", h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, emptyQ)) != 2 || emptyQ["next_cursor"] == "" {
		t.Fatalf("baseline empty q = %#v", emptyQ)
	}

	legacyChange := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/changes?"+q, h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, legacyChange)) != 3 || legacyChange["next_cursor"] != "" {
		t.Fatalf("change legacy = %#v", legacyChange)
	}
	chgPage := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/changes?"+q+"&q=CUSTOMER&limit=1", h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, chgPage)) != 1 || chgPage["next_cursor"] == "" {
		t.Fatalf("change q page = %#v", chgPage)
	}
	badQ := h.do(http.MethodGet, APIPrefix+"/changes?"+q+"&q="+url.QueryEscape(strings.Repeat("y", 129)), h.memberA, "", nil)
	if e := assertError(t, badQ, http.StatusBadRequest, CodeInvalidField); e.Field != "q" {
		t.Fatalf("change invalid q field = %q", e.Field)
	}
}

func TestEpicSolutionStoryHTTPQuerySearch(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	h.epicStore.mu.Lock()
	epicID := uuid.NewString()
	h.epicStore.records[epicID] = EpicRecord{ID: epicID, Scope: scope, Code: "EPIC-11", Title: "Checkout revamp", State: "draft", Rev: 1}
	h.epicStore.mu.Unlock()
	h.solStore.mu.Lock()
	solID := uuid.NewString()
	h.solStore.records[solID] = SolutionRecord{ID: solID, Scope: scope, EpicID: epicID, Type: "technical", No: "SOL-2", Tag: "Cache layer", Rev: 1}
	h.solStore.mu.Unlock()
	h.storyStore.mu.Lock()
	storyID := uuid.NewString()
	h.storyStore.records[storyID] = StoryRecord{ID: storyID, Scope: scope, EpicID: epicID, Type: "story", Title: "Export audit report", State: "draft", Rev: 1}
	h.storyStore.mu.Unlock()

	q := h.scopeQuery(scope)
	epics := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/epics?"+q+"&q=epic-11", h.memberA, "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, epics)); len(ids) != 1 || ids[0] != epicID {
		t.Fatalf("epic q = %v", ids)
	}
	solutions := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/solutions?"+q+"&q=SOL-2", h.memberA, "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, solutions)); len(ids) != 1 || ids[0] != solID {
		t.Fatalf("solution q = %v", ids)
	}
	stories := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/stories?"+q+"&q=AUDIT", h.memberA, "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, stories)); len(ids) != 1 || ids[0] != storyID {
		t.Fatalf("story q = %v", ids)
	}
	none := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/epics?"+q+"&q=missing-term", h.memberA, "", nil), http.StatusOK)
	if len(listItems(t, none)) != 0 {
		t.Fatalf("epic empty result = %#v", none)
	}
	badQ := h.do(http.MethodGet, APIPrefix+"/solutions?"+q+"&q="+url.QueryEscape(strings.Repeat("z", 129)), h.memberA, "", nil)
	if e := assertError(t, badQ, http.StatusBadRequest, CodeInvalidField); e.Field != "q" {
		t.Fatalf("solution invalid q field = %q", e.Field)
	}
}

func TestPlanningHTTPQuerySearch(t *testing.T) {
	h, store := newPlanningHTTPHarness(t)
	scope := h.projAScope()
	tenantUUID := uuid.MustParse(scope.TenantID)
	sharedScope := shared.Scope{
		Kind:        shared.ScopeProject,
		TenantID:    tenantUUID,
		WorkspaceID: uuidPtr(t, scope.WorkspaceID),
		ProjectID:   uuidPtr(t, scope.ProjectID),
		ScopeKey:    uuid.MustParse(scope.ProjectID),
	}
	meta, err := shared.NewRecordMeta(tenantUUID, sharedScope, uuid.MustParse(h.adminA), time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("NewRecordMeta: %v", err)
	}
	iterMeta := meta
	iterMeta.ID = uuid.MustParse(uuid.NewString())
	iterID := iterMeta.ID.String()
	store.mu.Lock()
	store.iterations[iterMeta.ID] = Iteration{RecordMeta: iterMeta, Name: "Sprint Alpha", Goal: "Ship search", State: "planned"}
	relMeta := meta
	relMeta.ID = uuid.MustParse(uuid.NewString())
	relID := relMeta.ID.String()
	store.releases[relMeta.ID] = Release{RecordMeta: relMeta, Number: "REL-2027.1", Name: "January Release", State: "planned"}
	store.mu.Unlock()

	q := h.scopeQuery(scope)
	iters := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/iterations?"+q+"&q=alpha", humanP(h.memberA), "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, iters)); len(ids) != 1 || ids[0] != iterID {
		t.Fatalf("iteration q = %v", ids)
	}
	rels := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/releases?"+q+"&q=2027.1", humanP(h.memberA), "", nil), http.StatusOK)
	if ids := itemIDs(listItems(t, rels)); len(ids) != 1 || ids[0] != relID {
		t.Fatalf("release q = %v", ids)
	}
	badQ := h.do(http.MethodGet, APIPrefix+"/iterations?"+q+"&q="+url.QueryEscape(strings.Repeat("w", 129)), humanP(h.memberA), "", nil)
	if e := assertError(t, badQ, http.StatusBadRequest, CodeInvalidField); e.Field != "q" {
		t.Fatalf("iteration invalid q field = %q", e.Field)
	}
}
