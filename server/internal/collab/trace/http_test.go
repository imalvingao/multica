package trace

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type httpHarness struct {
	*traceFixture
	router chi.Router
	rt     *collabv1.Router
}

func newHTTPHarness(t *testing.T) *httpHarness {
	t.Helper()
	f := newTraceFixture(t)
	router := chi.NewRouter()
	rt := collabv1.Mount(router, collabv1.Deps{
		Directory: f.dir,
		Policies:  f.policies,
		Audit:     f.audit,
		Now:       func() time.Time { return f.now },
	})
	f.svc.Authorizer = rt.Authorizer()
	RegisterHandlers(rt, f.svc)
	return &httpHarness{traceFixture: f, router: router, rt: rt}
}

func (h *httpHarness) do(method, path string, p *middleware.Principal, headers map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if p != nil {
		req = req.WithContext(middleware.WithPrincipal(req.Context(), *p))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func httpHuman(userID string) *middleware.Principal {
	return &middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: userID}
}

func httpTask(agentID, taskID, userID string) *middleware.Principal {
	return &middleware.Principal{
		CredentialType: middleware.CredentialTaskToken,
		CredentialRef:  taskID,
		UserID:         userID,
		AgentID:        agentID,
		TaskID:         taskID,
	}
}

type listEnvelope struct {
	Items      []json.RawMessage `json:"items"`
	NextCursor string            `json:"next_cursor"`
	TraceID    string            `json:"trace_id"`
}

type dataEnvelope struct {
	Data           json.RawMessage `json:"data"`
	AllowedActions []string        `json:"allowed_actions"`
	TraceID        string          `json:"trace_id"`
}

type apiErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Field     string `json:"field"`
	TraceID   string `json:"trace_id"`
	Retryable bool   `json:"retryable"`
}

func decodeAPIError(t *testing.T, rec *httptest.ResponseRecorder) apiErrorBody {
	t.Helper()
	var body apiErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body is not JSON: %v body=%s", err, rec.Body.String())
	}
	return body
}

func assertHTTPError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) apiErrorBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, status, rec.Body.String())
	}
	body := decodeAPIError(t, rec)
	if body.Code != code {
		t.Fatalf("code = %q, want %q; body=%s", body.Code, code, rec.Body.String())
	}
	if body.TraceID == "" {
		t.Errorf("error envelope missing trace_id: %s", rec.Body.String())
	}
	return body
}

func (h *httpHarness) decodeEventList(rec *httptest.ResponseRecorder) (listEnvelope, []EventEnvelope) {
	h.t.Helper()
	if rec.Code != http.StatusOK {
		h.t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		h.t.Errorf("content-type = %q, want application/json", ct)
	}
	var env listEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		h.t.Fatalf("list body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if env.TraceID == "" {
		h.t.Errorf("list envelope missing trace_id: %s", rec.Body.String())
	}
	events := make([]EventEnvelope, 0, len(env.Items))
	for _, raw := range env.Items {
		var ev EventEnvelope
		if err := json.Unmarshal(raw, &ev); err != nil {
			h.t.Fatalf("event item is not an envelope: %v raw=%s", err, raw)
		}
		events = append(events, ev)
	}
	return env, events
}

func (h *httpHarness) decodeAuditList(rec *httptest.ResponseRecorder) (listEnvelope, []AuditEntry) {
	h.t.Helper()
	if rec.Code != http.StatusOK {
		h.t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env listEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		h.t.Fatalf("audit list body is not JSON: %v body=%s", err, rec.Body.String())
	}
	entries := make([]AuditEntry, 0, len(env.Items))
	for _, raw := range env.Items {
		var entry AuditEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			h.t.Fatalf("audit item is not an entry: %v raw=%s", err, raw)
		}
		entries = append(entries, entry)
	}
	return env, entries
}

// seedHTTPEvents creates five process events: three authorized for a project A
// member, one in a private project visible only to scope admins, and one in
// another tenant.
func (h *httpHarness) seedHTTPEvents() map[string]EventEnvelope {
	f := h.traceFixture
	out := map[string]EventEnvelope{}
	out["e1"] = f.appendEvent(EventInput{
		EventID: traceUUID(2001), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(f.memberA), OccurredAt: traceBaseTime.Add(1 * time.Minute),
		Refs:    map[string]any{"requirement_id": f.reqA, "before": []any{}, "after": []any{}, "evidence": []any{}},
		Payload: map[string]any{"source_version": 1},
	})
	out["e2"] = f.appendEvent(EventInput{
		EventID: traceUUID(2002), TenantID: f.tenantA, Scope: f.scopeProjectPriv(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqPriv, Type: "demand.requirement.updated",
		Actor: UserActor(f.adminA), OccurredAt: traceBaseTime.Add(2 * time.Minute),
		Refs: map[string]any{"requirement_id": f.reqPriv}, Payload: map[string]any{},
	})
	out["e3"] = f.appendEvent(EventInput{
		EventID: traceUUID(2003), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceExecution,
		EntityType: "story", EntityID: f.storyA, Type: "delivery.progress.changed",
		Actor: AgentActor(f.agentA, f.taskA), OccurredAt: traceBaseTime.Add(3 * time.Minute),
		Refs:    map[string]any{"requirement_id": f.reqA, "story_id": f.storyA, "task_id": f.taskA},
		Payload: map[string]any{"task_id": f.taskA},
	})
	out["e4"] = f.appendEvent(EventInput{
		EventID: traceUUID(2004), TenantID: f.tenantB, Scope: f.scopeProjectB(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqB, Type: "demand.requirement.updated",
		Actor: UserActor(f.outsiderB), OccurredAt: traceBaseTime.Add(4 * time.Minute),
		Refs: map[string]any{"requirement_id": f.reqB}, Payload: map[string]any{},
	})
	out["e5"] = f.appendEvent(EventInput{
		EventID: traceUUID(2005), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: EventTypeSyncFailed,
		Actor: SystemActor(), OccurredAt: traceBaseTime.Add(5 * time.Minute),
		Refs:    map[string]any{"requirement_id": f.reqA},
		Payload: map[string]any{"failure_kind": FailureSyncFailed, "reason": "upstream timeout", "retryable": true},
	})
	return out
}

func eventIDs(events []EventEnvelope) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.EventID)
	}
	return out
}

func assertEventIDSet(t *testing.T, got []EventEnvelope, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("event ids = %v, want %v", eventIDs(got), want)
	}
	set := map[string]bool{}
	for _, ev := range got {
		set[ev.EventID] = true
	}
	for _, id := range want {
		if !set[id] {
			t.Fatalf("event ids = %v, missing %s", eventIDs(got), id)
		}
	}
}

func TestHTTPEventsTimelineFilteringAndPagination(t *testing.T) {
	h := newHTTPHarness(t)
	seeded := h.seedHTTPEvents()
	base := "/api/collab/v1/events"

	// Unauthenticated requests are rejected by the unified guard.
	assertHTTPError(t, h.do(http.MethodGet, base, nil, nil), http.StatusUnauthorized, collabv1.CodeUnauthenticated)

	// Member sees only authorized project events; private project and other
	// tenant events are filtered before response/pagination.
	rec := h.do(http.MethodGet, base, httpHuman(h.memberA), nil)
	_, events := h.decodeEventList(rec)
	assertEventIDSet(t, events, seeded["e1"].EventID, seeded["e3"].EventID, seeded["e5"].EventID)
	for _, ev := range events {
		if ev.TenantID != h.tenantA {
			t.Errorf("member timeline leaked tenant %q", ev.TenantID)
		}
		if ev.Scope.ProjectID == h.projPriv {
			t.Errorf("member timeline leaked private project event %+v", ev)
		}
	}

	// Guest default grants event.read; same authorized scope as member.
	_, guestEvents := h.decodeEventList(h.do(http.MethodGet, base, httpHuman(h.guestA), nil))
	assertEventIDSet(t, guestEvents, seeded["e1"].EventID, seeded["e3"].EventID, seeded["e5"].EventID)

	// Tenant admin sees all tenant A events including the private project.
	_, adminEvents := h.decodeEventList(h.do(http.MethodGet, base, httpHuman(h.adminA), nil))
	assertEventIDSet(t, adminEvents, seeded["e1"].EventID, seeded["e2"].EventID, seeded["e3"].EventID, seeded["e5"].EventID)

	// Restricted guest is denied at tenant scope.
	assertHTTPError(t, h.do(http.MethodGet, base, httpHuman(h.restrictedA), nil), http.StatusForbidden, collabv1.CodeDenied)

	// Cross-tenant scope is hidden as not found.
	assertHTTPError(t, h.do(http.MethodGet, base+"?tenant_id="+h.tenantB, httpHuman(h.memberA), nil), http.StatusNotFound, collabv1.CodeNotFound)
	// Platform admin read-only audit default does not grant event.read.
	assertHTTPError(t, h.do(http.MethodGet, base+"?tenant_id="+h.tenantA, httpHuman(h.platformUser), nil), http.StatusForbidden, collabv1.CodeDenied)

	filterCases := []struct {
		name  string
		query string
		want  []string
	}{
		{"entity stream", "entity=story:" + h.storyA, []string{seeded["e3"].EventID}},
		{"entity requirement", "entity=requirement:" + h.reqA, []string{seeded["e1"].EventID, seeded["e3"].EventID, seeded["e5"].EventID}},
		{"entity hidden", "entity=requirement:" + h.reqPriv, nil},
		{"multiple types", "type=demand.requirement.updated,delivery.progress.changed", []string{seeded["e1"].EventID, seeded["e3"].EventID}},
		{"repeated type", "type=sync.failed&type=delivery.progress.changed", []string{seeded["e3"].EventID, seeded["e5"].EventID}},
		{"source", "source=execution", []string{seeded["e3"].EventID}},
		{"actor type", "actor_type=agent", []string{seeded["e3"].EventID}},
		{"actor type system", "actor_type=system", []string{seeded["e5"].EventID}},
		{"actor id", "actor_id=" + h.memberA, []string{seeded["e1"].EventID}},
		{"task id", "task_id=" + h.taskA, []string{seeded["e3"].EventID}},
		{"failure kind", "failure_kind=sync_failed", []string{seeded["e5"].EventID}},
		{"since inclusive", "since=" + url.QueryEscape(formatTime(traceBaseTime.Add(3*time.Minute))), []string{seeded["e3"].EventID, seeded["e5"].EventID}},
		{"until inclusive", "until=" + url.QueryEscape(formatTime(traceBaseTime.Add(3*time.Minute))), []string{seeded["e1"].EventID, seeded["e3"].EventID}},
		{"window", "since=" + url.QueryEscape(formatTime(traceBaseTime.Add(2*time.Minute))) + "&until=" + url.QueryEscape(formatTime(traceBaseTime.Add(4*time.Minute))), []string{seeded["e3"].EventID}},
		{"project scope", "scope_kind=project&workspace_id=" + h.wsA1 + "&project_id=" + h.projA, []string{seeded["e1"].EventID, seeded["e3"].EventID, seeded["e5"].EventID}},
	}
	for _, tc := range filterCases {
		t.Run(tc.name, func(t *testing.T) {
			_, got := h.decodeEventList(h.do(http.MethodGet, base+"?"+tc.query, httpHuman(h.memberA), nil))
			assertEventIDSet(t, got, tc.want...)
		})
	}

	// Querying an unauthorized project scope is denied before event lookup.
	assertHTTPError(t, h.do(http.MethodGet, base+"?scope_kind=project&workspace_id="+h.wsA1+"&project_id="+h.projPriv, httpHuman(h.memberA), nil), http.StatusNotFound, collabv1.CodeNotFound)

	// Pagination: unauthorized events must not consume limit or emit an empty
	// first page.
	rec = h.do(http.MethodGet, base+"?limit=1", httpHuman(h.memberA), nil)
	page, pageEvents := h.decodeEventList(rec)
	if len(pageEvents) != 1 || pageEvents[0].EventID != seeded["e1"].EventID || page.NextCursor == "" {
		t.Fatalf("page1 = %v cursor=%q", eventIDs(pageEvents), page.NextCursor)
	}
	rec = h.do(http.MethodGet, base+"?limit=1&cursor="+url.QueryEscape(page.NextCursor), httpHuman(h.memberA), nil)
	page, pageEvents = h.decodeEventList(rec)
	if len(pageEvents) != 1 || pageEvents[0].EventID != seeded["e3"].EventID || page.NextCursor == "" {
		t.Fatalf("page2 = %v cursor=%q", eventIDs(pageEvents), page.NextCursor)
	}
	rec = h.do(http.MethodGet, base+"?limit=1&cursor="+url.QueryEscape(page.NextCursor), httpHuman(h.memberA), nil)
	page, pageEvents = h.decodeEventList(rec)
	if len(pageEvents) != 1 || pageEvents[0].EventID != seeded["e5"].EventID || page.NextCursor != "" {
		t.Fatalf("page3 = %v cursor=%q", eventIDs(pageEvents), page.NextCursor)
	}
	// A cursor bound to one filter set cannot be replayed with different filters.
	boundCursor := url.QueryEscape(func() string {
		rec := h.do(http.MethodGet, base+"?limit=2", httpHuman(h.memberA), nil)
		env, _ := h.decodeEventList(rec)
		if env.NextCursor == "" {
			t.Fatal("expected cursor for limit=2")
		}
		return env.NextCursor
	}())
	errRec := h.do(http.MethodGet, base+"?limit=2&cursor="+boundCursor+"&source=execution", httpHuman(h.memberA), nil)
	body := assertHTTPError(t, errRec, http.StatusBadRequest, collabv1.CodeInvalidField)
	if body.Field != "cursor" {
		t.Errorf("cursor error field = %q, want cursor", body.Field)
	}

	invalid := []struct {
		name  string
		query string
		field string
	}{
		{"format", "format=xml", "format"},
		{"entity", "entity=bad", "entity"},
		{"entity type missing id", "entity_type=requirement", "entity"},
		{"entity id missing type", "entity_id=not-uuid", "entity"},
		{"entity bad id", "entity_type=requirement&entity_id=not-uuid", "entity_id"},
		{"source", "source=other", "source"},
		{"actor type", "actor_type=other", "actor_type"},
		{"actor id", "actor_id=bad", "actor_id"},
		{"task id", "task_id=bad", "task_id"},
		{"failure kind", "failure_kind=other", "failure_kind"},
		{"since", "since=bad", "since"},
		{"until", "until=bad", "until"},
		{"limit", "limit=0", "limit"},
		{"cursor", "cursor=bad", "cursor"},
	}
	for _, tc := range invalid {
		t.Run("invalid "+tc.name, func(t *testing.T) {
			body := assertHTTPError(t, h.do(http.MethodGet, base+"?"+tc.query, httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
			if body.Field != tc.field {
				t.Errorf("field = %q, want %q", body.Field, tc.field)
			}
		})
	}
}

func TestHTTPEventsCSVExportAndImmutabilityRoutes(t *testing.T) {
	h := newHTTPHarness(t)
	seeded := h.seedHTTPEvents()
	base := "/api/collab/v1/events"

	// Member CSV export excludes hidden private-project and other-tenant events.
	rec := h.do(http.MethodGet, base+"?format=csv", httpHuman(h.memberA), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("content-type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="events.csv"` {
		t.Errorf("content-disposition = %q", got)
	}
	if got := rec.Header().Get("X-Export-Truncated"); got != "" {
		t.Errorf("unexpected truncation header %q", got)
	}
	if rec.Header().Get(collabv1.HeaderTraceID) == "" {
		t.Error("csv export missing trace id header")
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v body=%s", err, rec.Body.String())
	}
	if len(rows) != 4 {
		t.Fatalf("csv rows = %d, want header + 3 events", len(rows))
	}
	wantHeader := []string{
		"event_id", "tenant_id", "scope_kind", "workspace_id", "project_id",
		"source", "stream_id", "seq", "schema_version", "type",
		"actor_type", "actor_id", "actor_task_id", "occurred_at", "trace_id",
		"refs", "payload",
	}
	if strings.Join(rows[0], ",") != strings.Join(wantHeader, ",") {
		t.Errorf("csv header = %v", rows[0])
	}
	exported := map[string]bool{}
	for _, row := range rows[1:] {
		exported[row[0]] = true
		if row[1] != h.tenantA {
			t.Errorf("csv leaked tenant %q", row[1])
		}
		if row[0] == seeded["e2"].EventID || row[0] == seeded["e4"].EventID {
			t.Errorf("csv leaked unauthorized event %s", row[0])
		}
	}
	for _, key := range []string{"e1", "e3", "e5"} {
		if !exported[seeded[key].EventID] {
			t.Errorf("csv missing %s", key)
		}
	}
	// Audit records must never appear in event exports.
	h.recordAudit(traceBaseTime.Add(10*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projA, Action: "audit-only-marker", TargetType: "scope", TargetID: h.projA,
	})
	rec = h.do(http.MethodGet, base+"?format=csv", httpHuman(h.memberA), nil)
	if strings.Contains(rec.Body.String(), "audit-only-marker") {
		t.Error("event CSV export leaked audit content")
	}

	// Admin CSV includes all tenant A events including the private project.
	rec = h.do(http.MethodGet, base+"?format=csv", httpHuman(h.adminA), nil)
	rows, err = csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse admin csv: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("admin csv rows = %d, want header + 4 events", len(rows))
	}
	// CSV supports the same filters and rejects invalid format/limit.
	rec = h.do(http.MethodGet, base+"?format=csv&failure_kind=sync_failed", httpHuman(h.adminA), nil)
	rows, _ = csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if len(rows) != 2 || rows[1][0] != seeded["e5"].EventID {
		t.Fatalf("filtered csv rows = %v", rows)
	}
	assertHTTPError(t, h.do(http.MethodGet, base+"?format=xml", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	assertHTTPError(t, h.do(http.MethodGet, base+"?format=csv&limit=0", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)

	// No mutation route exists for events; events are immutable.
	before := h.events.testCount()
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, path := range []string{base, base + "/" + seeded["e1"].EventID} {
			rec := h.do(method, path, httpHuman(h.adminA), nil)
			if rec.Code < 400 {
				t.Errorf("%s %s returned %d, want no mutation route", method, path, rec.Code)
			}
		}
	}
	after := h.events.testCount()
	if before != after {
		t.Fatalf("events changed after mutation attempts: before=%d after=%d", before, after)
	}
	_, events := h.decodeEventList(h.do(http.MethodGet, base, httpHuman(h.adminA), nil))
	for _, ev := range events {
		if ev.EventID == seeded["e1"].EventID && ev.Payload["source_version"] != float64(1) {
			t.Errorf("event payload mutated: %+v", ev)
		}
	}
}
