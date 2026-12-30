package notice

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type noticeHTTPHarness struct {
	*noticeFixture
	router chi.Router
	idem   *collabv1.MemoryIdempotencyStore
	keySeq int
}

func newNoticeHTTPHarness(t *testing.T) *noticeHTTPHarness {
	t.Helper()
	f := newNoticeFixture(t)
	idem := collabv1.NewMemoryIdempotencyStore()
	router := chi.NewRouter()
	rt := collabv1.Mount(router, collabv1.Deps{
		Directory:   f.dir,
		Policies:    f.policies,
		Idempotency: idem,
		Audit:       f.audit,
	})
	svc := NewService(f.store, f.events, rt.Authorizer(), f.audit)
	svc.Now = func() time.Time { return f.now }
	RegisterHandlers(rt, svc)
	f.svc = svc
	return &noticeHTTPHarness{noticeFixture: f, router: router, idem: idem}
}

func (h *noticeHTTPHarness) nextKey(prefix string) string {
	h.keySeq++
	return fmt.Sprintf("%s-%d", prefix, h.keySeq)
}

func (h *noticeHTTPHarness) do(method, path, userID, body string, headers map[string]string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	var req *http.Request
	if reader == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{
		CredentialType: middleware.CredentialSessionBearer,
		UserID:         userID,
	}))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *noticeHTTPHarness) listURL(query string) string {
	return collabv1.APIPrefix + "/notices?" + h.scopeQuery(h.scopeTenantA()) + query
}

func (h *noticeHTTPHarness) scopeQuery(scope collabv1.Scope) string {
	q := fmt.Sprintf("scope_kind=%s&tenant_id=%s", scope.Kind, scope.TenantID)
	if scope.WorkspaceID != "" {
		q += "&workspace_id=" + scope.WorkspaceID
	}
	if scope.ProjectID != "" {
		q += "&project_id=" + scope.ProjectID
	}
	return q
}

type listResponse struct {
	Items      []NoticeView `json:"items"`
	NextCursor string       `json:"next_cursor"`
	TraceID    string       `json:"trace_id"`
}

type dataResponse struct {
	Data           NoticeView `json:"data"`
	AllowedActions []string   `json:"allowed_actions"`
	TraceID        string     `json:"trace_id"`
}

func decodeListResponse(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) listResponse {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var body listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("list body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if body.TraceID == "" || body.Items == nil {
		t.Fatalf("list body missing trace_id or items: %s", rec.Body.String())
	}
	return body
}

func decodeDataResponse(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) dataResponse {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var body dataResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("data body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if body.TraceID == "" || body.AllowedActions == nil {
		t.Fatalf("data body missing trace_id or allowed_actions: %s", rec.Body.String())
	}
	return body
}

func assertAPIError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) collabv1.Error {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var body collabv1.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("error body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if body.Code != wantCode {
		t.Fatalf("error code = %q, want %q; body=%s", body.Code, wantCode, rec.Body.String())
	}
	if body.TraceID == "" || rec.Header().Get(collabv1.HeaderTraceID) == "" {
		t.Errorf("error missing trace_id: body=%s headers=%v", rec.Body.String(), rec.Header())
	}
	return body
}

func (h *noticeHTTPHarness) publishHandover(handoverID string, recipient string) trace.EventEnvelope {
	h.t.Helper()
	ev := h.appendEvent("handover.created", h.scopeProjA(), trace.UserActor(h.memberA), map[string]any{
		"handover_id": handoverID,
	}, map[string]any{"recipient_id": recipient})
	if err := h.svc.HandleEvent(h.ctx, ev); err != nil {
		h.t.Fatalf("HandleEvent() error = %v", err)
	}
	return ev
}

func TestHTTPNoticesListDetailAndMarkReadFlow(t *testing.T) {
	h := newNoticeHTTPHarness(t)
	handoverID := testUUID(200)
	ev := h.publishHandover(handoverID, h.memberA)

	// List returns the own unread notice with a reachable jump link.
	rec := h.do(http.MethodGet, h.listURL(""), h.memberA, "", nil)
	list := decodeListResponse(t, rec, http.StatusOK)
	if len(list.Items) != 1 {
		t.Fatalf("list items = %d, want 1; body=%s", len(list.Items), rec.Body.String())
	}
	item := list.Items[0]
	if item.State != NoticeStateUnread || item.Rev != 1 || item.Type != TypeHandoverPending || item.JumpLink != "/collab/handovers/"+handoverID || item.EventID != ev.EventID {
		t.Fatalf("listed notice = %+v", item)
	}
	noticeID := item.ID

	// Read-only list detail must not mutate read state.
	rec = h.do(http.MethodGet, h.listURL("&id="+noticeID), h.memberA, "", nil)
	detail := decodeListResponse(t, rec, http.StatusOK)
	if len(detail.Items) != 1 || detail.Items[0].State != NoticeStateUnread || detail.Items[0].Rev != 1 {
		t.Fatalf("detail view = %+v", detail.Items)
	}
	rec = h.do(http.MethodGet, h.listURL(""), h.memberA, "", nil)
	if afterReadOnly := decodeListResponse(t, rec, http.StatusOK); afterReadOnly.Items[0].State != NoticeStateUnread || afterReadOnly.Items[0].Rev != 1 {
		t.Fatalf("GET mutated notice: %+v", afterReadOnly.Items[0])
	}

	// Other users cannot list or fetch the notice; denials are audited.
	rec = h.do(http.MethodGet, h.listURL(""), h.memberB, "", nil)
	if other := decodeListResponse(t, rec, http.StatusOK); len(other.Items) != 0 {
		t.Fatalf("memberB list leaked notices: %+v", other.Items)
	}
	h.audit.Reset()
	rec = h.do(http.MethodGet, h.listURL("&id="+noticeID), h.memberB, "", nil)
	if other := decodeListResponse(t, rec, http.StatusOK); len(other.Items) != 0 {
		t.Fatalf("memberB detail leaked notice: %+v", other.Items)
	}
	if denials := findAudit(h.audit.Records(), "notice.read", "denied", "not_found_or_denied"); len(denials) != 1 {
		t.Fatalf("cross-user detail denial audits = %+v", h.audit.Records())
	}

	readPath := collabv1.APIPrefix + "/notices/" + noticeID + "/read"
	h.audit.Reset()
	rec = h.do(http.MethodPost, readPath, h.memberB, "{}", map[string]string{
		collabv1.HeaderIdempotencyKey: h.nextKey("b-read"),
		collabv1.HeaderIfMatch:        "1",
	})
	assertAPIError(t, rec, http.StatusNotFound, collabv1.CodeNotFound)
	if denials := findAudit(h.audit.Records(), "notice.read", "denied", ""); len(denials) == 0 {
		t.Fatalf("other-user mark-read must be audited as denial")
	}
	for _, d := range findAudit(h.audit.Records(), "notice.read", "denied", "") {
		if d.TargetID != "" {
			t.Errorf("hidden notice denial must clear target id, got %q", d.TargetID)
		}
	}

	// Write preconditions: Idempotency-Key and If-Match are required.
	rec = h.do(http.MethodPost, readPath, h.memberA, "{}", map[string]string{collabv1.HeaderIfMatch: "1"})
	if e := assertAPIError(t, rec, http.StatusBadRequest, collabv1.CodeInvalidField); e.Field != collabv1.HeaderIdempotencyKey {
		t.Errorf("missing idempotency field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, readPath, h.memberA, "{}", map[string]string{collabv1.HeaderIdempotencyKey: h.nextKey("no-if-match")})
	if e := assertAPIError(t, rec, http.StatusBadRequest, collabv1.CodeInvalidField); e.Field != collabv1.HeaderIfMatch {
		t.Errorf("missing if-match field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, readPath, h.memberA, "{}", map[string]string{
		collabv1.HeaderIdempotencyKey: h.nextKey("stale"),
		collabv1.HeaderIfMatch:        "99",
	})
	assertAPIError(t, rec, http.StatusConflict, collabv1.CodeRevConflict)

	// Unknown body fields are rejected strictly.
	rec = h.do(http.MethodPost, readPath, h.memberA, `{"unexpected":true}`, map[string]string{
		collabv1.HeaderIdempotencyKey: h.nextKey("bad-body"),
		collabv1.HeaderIfMatch:        "1",
	})
	assertAPIError(t, rec, http.StatusBadRequest, collabv1.CodeInvalidField)

	// Mark read transitions rev 1 -> 2 and records the read timestamp.
	h.advance(time.Minute)
	readKey := h.nextKey("read")
	headers := map[string]string{
		collabv1.HeaderIdempotencyKey: readKey,
		collabv1.HeaderIfMatch:        "1",
	}
	h.audit.Reset()
	rec = h.do(http.MethodPost, readPath, h.memberA, "{}", headers)
	first := decodeDataResponse(t, rec, http.StatusOK)
	if first.Data.ID != noticeID || first.Data.State != NoticeStateRead || first.Data.Rev != 2 || first.Data.ReadAt == nil {
		t.Fatalf("mark-read view = %+v", first.Data)
	}
	if len(first.AllowedActions) != 0 {
		t.Errorf("mark-read allowed_actions = %v, want empty", first.AllowedActions)
	}
	if got := len(findAudit(h.audit.Records(), "notice.read", "success", "")); got != 1 {
		t.Fatalf("read success audits = %d, want 1", got)
	}

	// Same Idempotency-Key replays the stored response even though rev moved.
	replayHeaders := map[string]string{
		collabv1.HeaderIdempotencyKey: readKey,
		collabv1.HeaderIfMatch:        "1",
	}
	rec = h.do(http.MethodPost, readPath, h.memberA, "{}", replayHeaders)
	if rec.Code != http.StatusOK || rec.Header().Get(collabv1.HeaderReplayed) != "true" {
		t.Fatalf("replay status=%d replayed=%q body=%s", rec.Code, rec.Header().Get(collabv1.HeaderReplayed), rec.Body.String())
	}
	replayed := decodeDataResponse(t, rec, http.StatusOK)
	if replayed.Data.Rev != 2 || replayed.Data.State != NoticeStateRead || *replayed.Data.ReadAt != *first.Data.ReadAt {
		t.Fatalf("replayed view = %+v, want stored response", replayed.Data)
	}

	// Empty request body is accepted; a fresh key with current rev is an
	// idempotent no-op and emits no duplicate read audit.
	h.audit.Reset()
	rec = h.do(http.MethodPost, readPath, h.memberA, "", map[string]string{
		collabv1.HeaderIdempotencyKey: h.nextKey("read-again"),
		collabv1.HeaderIfMatch:        "2",
	})
	again := decodeDataResponse(t, rec, http.StatusOK)
	if again.Data.Rev != 2 || again.Data.State != NoticeStateRead || again.Data.ReadAt == nil || *again.Data.ReadAt != *first.Data.ReadAt {
		t.Fatalf("repeat mark-read view = %+v, want unchanged", again.Data)
	}
	if got := len(findAudit(h.audit.Records(), "notice.read", "success", "")); got != 0 {
		t.Errorf("idempotent repeat emitted audit: %d", got)
	}

	// A stale If-Match on a new key conflicts.
	rec = h.do(http.MethodPost, readPath, h.memberA, "{}", map[string]string{
		collabv1.HeaderIdempotencyKey: h.nextKey("stale-again"),
		collabv1.HeaderIfMatch:        "1",
	})
	assertAPIError(t, rec, http.StatusConflict, collabv1.CodeRevConflict)

	// State and type filters observe the read transition.
	if got := decodeListResponse(t, h.do(http.MethodGet, h.listURL("&state=read"), h.memberA, "", nil), http.StatusOK); len(got.Items) != 1 || got.Items[0].State != NoticeStateRead {
		t.Fatalf("state=read list = %+v", got.Items)
	}
	if got := decodeListResponse(t, h.do(http.MethodGet, h.listURL("&state=unread"), h.memberA, "", nil), http.StatusOK); len(got.Items) != 0 {
		t.Fatalf("state=unread list = %+v, want empty", got.Items)
	}
	if got := decodeListResponse(t, h.do(http.MethodGet, h.listURL("&type=handover_pending"), h.memberA, "", nil), http.StatusOK); len(got.Items) != 1 {
		t.Fatalf("type=handover_pending list = %+v", got.Items)
	}
	if got := decodeListResponse(t, h.do(http.MethodGet, h.listURL("&type=review_pending"), h.memberA, "", nil), http.StatusOK); len(got.Items) != 0 {
		t.Fatalf("type=review_pending list = %+v, want empty", got.Items)
	}
	for _, badQuery := range []string{"&type=bogus", "&state=bogus", "&id=not-a-uuid"} {
		rec = h.do(http.MethodGet, h.listURL(badQuery), h.memberA, "", nil)
		assertAPIError(t, rec, http.StatusBadRequest, collabv1.CodeInvalidField)
	}
}

func TestHTTPNoticePaginationCursorAndTargetPermissionRecheck(t *testing.T) {
	h := newNoticeHTTPHarness(t)
	ids := []string{testUUID(301), testUUID(302), testUUID(303)}
	for _, handoverID := range ids {
		h.advance(time.Second)
		h.publishHandover(handoverID, h.memberA)
	}
	base := h.listURL("") + "&limit=1"
	page1 := decodeListResponse(t, h.do(http.MethodGet, base, h.memberA, "", nil), http.StatusOK)
	if len(page1.Items) != 1 || page1.NextCursor == "" {
		t.Fatalf("page1 = %+v", page1)
	}
	if page1.Items[0].JumpLink != "/collab/handovers/"+ids[2] {
		t.Fatalf("page1 item = %+v, want newest handover %s", page1.Items[0], ids[2])
	}
	cursor1 := page1.NextCursor

	page2Rec := h.do(http.MethodGet, base+"&cursor="+url.QueryEscape(cursor1), h.memberA, "", nil)
	page2 := decodeListResponse(t, page2Rec, http.StatusOK)
	if len(page2.Items) != 1 || page2.NextCursor == "" || page2.Items[0].JumpLink != "/collab/handovers/"+ids[1] {
		t.Fatalf("page2 = %+v", page2)
	}
	page3Rec := h.do(http.MethodGet, base+"&cursor="+url.QueryEscape(page2.NextCursor), h.memberA, "", nil)
	page3 := decodeListResponse(t, page3Rec, http.StatusOK)
	if len(page3.Items) != 1 || page3.NextCursor != "" || page3.Items[0].JumpLink != "/collab/handovers/"+ids[0] {
		t.Fatalf("page3 = %+v", page3)
	}
	// Cursor is bound to filters.
	rec := h.do(http.MethodGet, base+"&state=unread&cursor="+url.QueryEscape(cursor1), h.memberA, "", nil)
	if e := assertAPIError(t, rec, http.StatusBadRequest, collabv1.CodeInvalidField); e.Field != "cursor" {
		t.Errorf("cursor mismatch field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, base+"&cursor="+url.QueryEscape("not-base64!"), h.memberA, "", nil)
	assertAPIError(t, rec, http.StatusBadRequest, collabv1.CodeInvalidField)

	// Cross-tenant scope queries are hidden.
	rec = h.do(http.MethodGet, collabv1.APIPrefix+"/notices?"+h.scopeQuery(collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: h.tenantB}), h.outsiderB, "", nil)
	body := decodeListResponse(t, rec, http.StatusOK)
	if len(body.Items) != 0 {
		t.Fatalf("tenant B outsider saw tenant A notices: %+v", body.Items)
	}

	// Losing the target object permission rechecks direct links and hides the
	// notice from list, detail and mark-read.
	noticeID := page1.Items[0].ID
	h.policies.Add(collabv1.Policy{
		TenantID:    h.tenantA,
		Scope:       h.scopeProjA(),
		Action:      collabv1.PermHandoverRead,
		SubjectKind: collabv1.SubjectUser,
		SubjectID:   h.memberA,
		Effect:      collabv1.EffectDeny,
	})
	if got := decodeListResponse(t, h.do(http.MethodGet, h.listURL(""), h.memberA, "", nil), http.StatusOK); len(got.Items) != 0 {
		t.Fatalf("target-denied list = %+v, want empty", got.Items)
	}
	h.audit.Reset()
	if got := decodeListResponse(t, h.do(http.MethodGet, h.listURL("&id="+noticeID), h.memberA, "", nil), http.StatusOK); len(got.Items) != 0 {
		t.Fatalf("target-denied detail = %+v, want empty", got.Items)
	}
	if denials := findAudit(h.audit.Records(), "notice.read", "denied", "permission_denied"); len(denials) != 1 {
		t.Fatalf("target-denied detail audits = %+v", h.audit.Records())
	}
	h.audit.Reset()
	rec = h.do(http.MethodPost, collabv1.APIPrefix+"/notices/"+noticeID+"/read", h.memberA, "{}", map[string]string{
		collabv1.HeaderIdempotencyKey: h.nextKey("denied-read"),
		collabv1.HeaderIfMatch:        fmt.Sprintf("%d", page1.Items[0].Rev),
	})
	assertAPIError(t, rec, http.StatusNotFound, collabv1.CodeNotFound)
	if denials := findAudit(h.audit.Records(), "notice.read", "denied", ""); len(denials) == 0 {
		t.Fatalf("target-denied mark-read must be audited")
	}
	if got := len(findAudit(h.audit.Records(), "notice.read", "success", "")); got != 0 {
		t.Errorf("target-denied mark-read recorded success audit")
	}
}

func TestHTTPNoticeListRequiresAuthenticationAndValidScope(t *testing.T) {
	h := newNoticeHTTPHarness(t)
	// Missing principal is rejected by unified identity middleware.
	req := httptest.NewRequest(http.MethodGet, h.listURL(""), nil)
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	assertAPIError(t, rec, http.StatusUnauthorized, collabv1.CodeUnauthenticated)

	// Missing project access on the queried scope is denied.
	projectList := collabv1.APIPrefix + "/notices?" + h.scopeQuery(h.scopeProjA())
	req = httptest.NewRequest(http.MethodGet, projectList, nil)
	req = req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{
		CredentialType: middleware.CredentialSessionBearer,
		UserID:         h.noAccessA,
	}))
	rec = httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized scope list status = %d, want denied/not found; body=%s", rec.Code, rec.Body.String())
	}
}
