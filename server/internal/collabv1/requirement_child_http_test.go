package collabv1

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/middleware"
)

func (h *reqHarness) doBytes(method, path, user string, principal *middleware.Principal, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	if principal == nil {
		principal = humanP(user)
	}
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, bytes.NewReader(body))
	}
	req = req.WithContext(middleware.WithPrincipal(req.Context(), *principal))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func setupChildRequirement(t *testing.T, h *reqHarness, scope Scope) string {
	t.Helper()
	h.createActiveConfig(t, h.adminA, scope, "workflow", "Workflow "+scope.ProjectID, requirementWorkflowConfig())
	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    scope,
		"type":     "workflow",
		"title":    "Child resource requirement",
		"owner":    h.memberA,
		"priority": "p1",
		"roles":    []any{map[string]any{"role": "owner", "users": []string{h.memberA}}},
	})
	return created["id"].(string)
}

func multipartBody(t *testing.T, fields map[string]string, filename, declared string, content []byte, skipFile bool) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := mw.WriteField(k, fields[k]); err != nil {
			t.Fatalf("write multipart field %s: %v", k, err)
		}
	}
	if !skipFile {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
		if declared != "" {
			h.Set("Content-Type", declared)
		}
		part, err := mw.CreatePart(h)
		if err != nil {
			t.Fatalf("create file part: %v", err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatalf("write file part: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return buf.Bytes(), mw.FormDataContentType()
}

func uploadFields(scope Scope, requirementID, noteID string) map[string]string {
	fields := map[string]string{
		"scope_kind":     string(scope.Kind),
		"tenant_id":      scope.TenantID,
		"requirement_id": requirementID,
	}
	if scope.WorkspaceID != "" {
		fields["workspace_id"] = scope.WorkspaceID
	}
	if scope.ProjectID != "" {
		fields["project_id"] = scope.ProjectID
	}
	if noteID != "" {
		fields["note_id"] = noteID
	}
	return fields
}

func (h *reqHarness) uploadAttachment(t *testing.T, user string, fields map[string]string, filename, declared string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	body, contentType := multipartBody(t, fields, filename, declared, content, false)
	headers := writeHeaders(h.nextKey("att-upload"), "")
	headers["Content-Type"] = contentType
	return h.doBytes(http.MethodPost, APIPrefix+"/attachments", user, nil, body, headers)
}

func (h *reqHarness) uploadAttachmentWithHeaders(t *testing.T, user string, principal *middleware.Principal, headers map[string]string, body []byte, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	hdrs := map[string]string{}
	for k, v := range headers {
		hdrs[k] = v
	}
	hdrs["Content-Type"] = contentType
	return h.doBytes(http.MethodPost, APIPrefix+"/attachments", user, principal, body, hdrs)
}

func TestRequirementChildHTTPNotes(t *testing.T) {
	h := newReqHarness(t)
	reqID := setupChildRequirement(t, h, h.proj1Scope())

	// Empty note list is an empty array; the requirement rev is unchanged.
	rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes", h.guestA, "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	if items := listItems(t, body); len(items) != 0 {
		t.Fatalf("initial notes = %#v", items)
	}
	if got := h.getRequirement(t, h.memberA, reqID)["data"].(map[string]any)["rev"]; got != float64(1) {
		t.Fatalf("requirement rev before notes = %v", got)
	}

	// If-Match is required on note creation under the requirement.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"No preconditions"}`, writeHeaders(h.nextKey("note"), ""))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}

	// Create a comment with trimmed body and default kind.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"  First comment  "}`, "1")
	createdBody := decodeSuccess(t, rec, http.StatusCreated)
	note1 := requirementData(t, createdBody)
	if note1["kind"] != NoteKindComment || note1["body"] != "First comment" || note1["rev"] != float64(1) {
		t.Errorf("created note = %#v", note1)
	}
	if note1["requirement_id"] != reqID || note1["created_by"] != h.memberA || note1["updated_by"] != h.memberA || note1["archived"] != false {
		t.Errorf("created note metadata = %#v", note1)
	}
	if refs, ok := note1["file_refs"].([]any); !ok || len(refs) != 0 {
		t.Errorf("created note file_refs = %#v, want empty array", note1["file_refs"])
	}
	if got := strings.Join(templateActions(t, createdBody), ","); got != "update" {
		t.Errorf("member note actions = %q, want update", got)
	}
	note1ID := note1["id"].(string)
	if !ValidUUID(note1ID) {
		t.Fatalf("note id = %#v", note1ID)
	}

	// Clarification kind is allowed; transition kind is not user-creatable.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"kind":"clarification","body":"Clarify scope"}`, "1")
	note2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if note2["kind"] != NoteKindClarification || note2["body"] != "Clarify scope" {
		t.Errorf("clarification note = %#v", note2)
	}
	note2ID := note2["id"].(string)
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"transition kind", `{"kind":"transition","body":"Nope"}`, "kind"},
		{"unknown kind", `{"kind":"other","body":"Nope"}`, "kind"},
		{"blank body", `{"body":"   "}`, "body"},
		{"long body", `{"body":"` + strings.Repeat("n", maxNoteBodyBytes+1) + `"}`, "body"},
		{"unknown field", `{"body":"ok","extra":true}`, ""},
	} {
		rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, tc.body, "1")
		errObj := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if tc.field != "" && errObj.Field != tc.field {
			t.Errorf("%s field = %q, want %q", tc.name, errObj.Field, tc.field)
		}
	}

	// Guest can read notes but cannot create them.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.guestA, `{"body":"Guest note"}`, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/notes/"+note1ID, h.guestA, "", nil)
	note1Fetched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if note1Fetched["body"] != "First comment" {
		t.Errorf("guest note get = %#v", note1Fetched)
	}

	// Get and partial patch; note updates require If-Match of the note rev and
	// never bump the requirement rev.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"body":"  Edited comment  "}`, "1")
	note1 = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if note1["body"] != "Edited comment" || note1["rev"] != float64(2) || note1["updated_by"] != h.memberA || note1["created_at"] != note1Fetched["created_at"] {
		t.Errorf("patched note = %#v", note1)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"body":"No precondition"}`, writeHeaders(h.nextKey("note"), ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("note patch missing If-Match field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"body":"Stale"}`, "1")
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "" {
		t.Errorf("empty note patch field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"file_ref":"`+testUUID(t, 900)+`","file_refs":[]}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "file_refs" {
		t.Errorf("combined file_refs field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"file_refs":["not-a-uuid"]}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "file_refs" {
		t.Errorf("invalid file ref field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"file_refs":["`+testUUID(t, 901)+`"]}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "file_refs" || !strings.Contains(e.Message, "does not belong") {
		t.Errorf("foreign file ref error = %+v", e)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"file_refs":[]}`, "2")
	note1 = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if refs, ok := note1["file_refs"].([]any); !ok || len(refs) != 0 || note1["rev"] != float64(3) {
		t.Errorf("cleared file_refs patch = %#v", note1)
	}

	// Notes list is ascending and paginated.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes?limit=1", h.memberA, "", nil)
	page1 := decodeSuccess(t, rec, http.StatusOK)
	if items := listItems(t, page1); len(items) != 1 || items[0]["id"] != note1ID {
		t.Errorf("note page 1 = %#v", items)
	}
	nextCursor, _ := page1["next_cursor"].(string)
	if nextCursor == "" {
		t.Fatalf("note page 1 next_cursor is empty")
	}
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes?limit=1&cursor="+nextCursor, h.memberA, "", nil)
	page2 := decodeSuccess(t, rec, http.StatusOK)
	if items := listItems(t, page2); len(items) != 1 || items[0]["id"] != note2ID || page2["next_cursor"] != "" {
		t.Errorf("note page 2 = %#v cursor=%v", items, page2["next_cursor"])
	}
	// Cursor is bound to its filters/scope.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes?limit=1&cursor="+nextCursor+"&scope_kind=tenant&tenant_id="+h.tenantA, h.memberA, "", nil)
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// Archive requires admin and If-Match; archived notes are immutable and
	// excluded from lists but still readable.
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+note2ID, h.memberA, "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+note2ID, h.adminA, "", "1")
	archivedBody := decodeSuccess(t, rec, http.StatusOK)
	archived := requirementData(t, archivedBody)
	if archived["archived"] != true || archived["rev"] != float64(2) {
		t.Errorf("archived note = %#v", archived)
	}
	if got := templateActions(t, archivedBody); len(got) != 0 {
		t.Errorf("archived note actions = %v", got)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note2ID, h.memberA, `{"body":"After archive"}`, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+note2ID, h.adminA, "", "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, "", nil)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 1 || items[0]["id"] != note1ID {
		t.Errorf("notes after archive = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/notes/"+note2ID, h.memberA, "", nil)
	if got := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); got["archived"] != true {
		t.Errorf("archived note get = %#v", got)
	}

	// Notes do not change requirement rev; auditing is desensitized.
	if got := h.getRequirement(t, h.memberA, reqID)["data"].(map[string]any)["rev"]; got != float64(1) {
		t.Errorf("requirement rev after notes = %v, want 1", got)
	}
	foundCreate := false
	for _, a := range h.audit.Records() {
		if a.Action == "note.create" && a.TargetID == note1ID {
			foundCreate = true
			if a.TargetType != "note" || a.Category != AuditCategoryCollab || a.Metadata["requirement_id"] != reqID || a.Metadata["kind"] != NoteKindComment {
				t.Errorf("note create audit = %+v", a)
			}
			if a.Metadata["body"] != nil || a.Metadata["file_refs"] != nil {
				t.Errorf("note create audit leaked content: %#v", a.Metadata)
			}
		}
	}
	if !foundCreate {
		t.Errorf("missing note.create audit")
	}

	// Archived requirements reject new notes.
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"Too late"}`, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Existing unarchived notes on an archived requirement are immutable.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+note1ID, h.memberA, `{"body":"After parent archive"}`, "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+note1ID, h.adminA, "", "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	note1Get := h.do(http.MethodGet, APIPrefix+"/notes/"+note1ID, h.memberA, "", nil)
	note1After := decodeSuccess(t, note1Get, http.StatusOK)
	note1Data := requirementData(t, note1After)
	if note1Data["body"] != "Edited comment" || note1Data["rev"] != float64(3) || note1Data["archived"] != false {
		t.Errorf("note after parent archive = %#v", note1Data)
	}
	if refs, ok := note1Data["file_refs"].([]any); !ok || len(refs) != 0 {
		t.Errorf("note file_refs after parent archive = %#v", note1Data["file_refs"])
	}
	if got := templateActions(t, note1After); len(got) != 0 {
		t.Errorf("note actions under archived requirement = %v, want empty", got)
	}
}

func TestRequirementChildHTTPReviews(t *testing.T) {
	h := newReqHarness(t)
	reqID := setupChildRequirement(t, h, h.proj1Scope())

	// If-Match is required; invalid payloads are rejected with field paths.
	rec := h.do(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.memberA, `{"result":"passed","opinion":"ok"}`, writeHeaders(h.nextKey("review"), ""))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"invalid result", `{"result":"maybe","opinion":"ok"}`, "result"},
		{"blank opinion", `{"result":"passed","opinion":"   "}`, "opinion"},
		{"long opinion", `{"result":"passed","opinion":"` + strings.Repeat("r", maxReviewOpinionBytes+1) + `"}`, "opinion"},
		{"unknown field", `{"result":"passed","opinion":"ok","extra":1}`, ""},
	} {
		rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.memberA, tc.body, "1")
		errObj := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if tc.field != "" && errObj.Field != tc.field {
			t.Errorf("%s field = %q, want %q", tc.name, errObj.Field, tc.field)
		}
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.guestA, `{"result":"passed","opinion":"ok"}`, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Review records are immutable conclusions attributed to the reviewer.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.memberA, `{"result":"passed","opinion":"  Looks good  "}`, "1")
	createdBody := decodeSuccess(t, rec, http.StatusCreated)
	review1 := requirementData(t, createdBody)
	if review1["result"] != ReviewResultPassed || review1["opinion"] != "Looks good" || review1["rev"] != float64(1) {
		t.Errorf("review1 = %#v", review1)
	}
	if review1["requirement_id"] != reqID || review1["reviewer_id"] != h.memberA || review1["reviewer_type"] != "user" || review1["created_by"] != h.memberA {
		t.Errorf("review1 attribution = %#v", review1)
	}
	if got := templateActions(t, createdBody); len(got) != 0 {
		t.Errorf("review actions = %v, want empty", got)
	}
	review1ID := review1["id"].(string)
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		rec = h.mutatingDo(t, method, APIPrefix+"/reviews/"+review1ID, h.memberA, `{}`, "1")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s review status = %d, want 405", method, rec.Code)
		}
	}

	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.leadA, `{"result":"returned","opinion":"Needs detail"}`, "1")
	review2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.adminA, `{"result":"rejected","opinion":"Out of scope"}`, "1")
	review3 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))

	// Agent principal review is attributed with reviewer_type=agent.
	agentID := testUUID(t, 41)
	taskID := testUUID(t, 51)
	h.dir.AddAgent(AgentRecord{ID: agentID, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA1, ManagerUserID: h.memberA})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskID, AgentID: agentID, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: time.Now().Add(time.Hour)})
	h.policies.Add(Policy{ID: testUUID(t, 610), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: agentID, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 611), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermReviewCreate, SubjectKind: SubjectAgent, SubjectID: agentID, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 612), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermReviewRead, SubjectKind: SubjectAgent, SubjectID: agentID, Effect: EffectAllow})
	headers := writeHeaders(h.nextKey("review-agent"), "1")
	body := []byte(jsonBody(map[string]any{"result": "passed", "opinion": "Agent verification"}))
	rec = h.doBytes(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", "", taskP(agentID, taskID, h.memberA), body, headers)
	reviewAgent := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if reviewAgent["reviewer_id"] != agentID || reviewAgent["reviewer_type"] != "agent" {
		t.Errorf("agent review = %#v", reviewAgent)
	}

	// List is ascending and paginated; individual reads work for guests.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/reviews?limit=2", h.guestA, "", nil)
	page1 := decodeSuccess(t, rec, http.StatusOK)
	items := listItems(t, page1)
	if len(items) != 2 || items[0]["id"] != review1ID || items[1]["id"] != review2["id"] {
		t.Errorf("review page 1 = %#v", items)
	}
	nextCursor, _ := page1["next_cursor"].(string)
	if nextCursor == "" {
		t.Fatalf("review page 1 next_cursor empty")
	}
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID+"/reviews?limit=2&cursor="+nextCursor, h.guestA, "", nil)
	page2 := decodeSuccess(t, rec, http.StatusOK)
	items = listItems(t, page2)
	if len(items) != 2 || items[0]["id"] != review3["id"] || items[1]["id"] != reviewAgent["id"] || page2["next_cursor"] != "" {
		t.Errorf("review page 2 = %#v cursor=%v", items, page2["next_cursor"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/reviews/"+review1ID, h.guestA, "", nil)
	if got := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); got["opinion"] != "Looks good" {
		t.Errorf("review get = %#v", got)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/reviews/"+testUUID(t, 999), h.memberA, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Reviews do not change requirement rev; audit is desensitized.
	if got := h.getRequirement(t, h.memberA, reqID)["data"].(map[string]any)["rev"]; got != float64(1) {
		t.Errorf("requirement rev after reviews = %v, want 1", got)
	}
	foundAudit := false
	for _, a := range h.audit.Records() {
		if a.Action == "review.create" && a.TargetID == review1ID {
			foundAudit = true
			if a.Metadata["opinion"] != nil || a.Metadata["requirement_id"] != reqID || a.Metadata["result"] != ReviewResultPassed {
				t.Errorf("review create audit = %#v", a.Metadata)
			}
		}
	}
	if !foundAudit {
		t.Errorf("missing review.create audit")
	}

	// Archived requirements reject new reviews.
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.memberA, `{"result":"passed","opinion":"Late"}`, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
}

func TestRequirementChildHTTPAttachmentsAndReferences(t *testing.T) {
	h := newReqHarness(t)
	reqID := setupChildRequirement(t, h, h.proj1Scope())

	// Text attachment upload with project scope; uploaded scope is inherited
	// from the requirement and metadata is verified.
	textContent := []byte("hello attachment")
	fields := uploadFields(h.proj1Scope(), reqID, "")
	rec := h.uploadAttachment(t, h.memberA, fields, " dir/sub/report.txt ", "text/plain", textContent)
	createdBody := decodeSuccess(t, rec, http.StatusCreated)
	att1 := requirementData(t, createdBody)
	if att1["filename"] != "report.txt" || att1["content_type"] != "text/plain" || att1["size_bytes"] != float64(len(textContent)) {
		t.Errorf("text attachment = %#v", att1)
	}
	digest := sha256.Sum256(textContent)
	if att1["sha256"] != hex.EncodeToString(digest[:]) {
		t.Errorf("text attachment sha256 = %v", att1["sha256"])
	}
	if att1["requirement_id"] != reqID || att1["note_id"] != nil || att1["rev"] != float64(1) || att1["created_by"] != h.memberA {
		t.Errorf("text attachment metadata = %#v", att1)
	}
	scope, _ := att1["scope"].(map[string]any)
	if scope["kind"] != "project" || scope["project_id"] != h.projA1 {
		t.Errorf("attachment scope = %#v", scope)
	}
	if got := strings.Join(templateActions(t, createdBody), ","); got != "download" {
		t.Errorf("attachment actions = %q, want download", got)
	}
	att1ID := att1["id"].(string)
	if cleaned, ferr := cleanAttachmentFilename(`..\evil\name.txt`); ferr != nil || cleaned != "name.txt" {
		t.Errorf("cleanAttachmentFilename backslash path = %q, %+v", cleaned, ferr)
	}

	// Workspace and tenant upload scopes cover the project requirement; the
	// stored attachment still inherits the requirement's project scope.
	wsFields := uploadFields(h.ws1Scope(), reqID, "")
	rec = h.uploadAttachment(t, h.memberA, wsFields, "ws.txt", "text/plain", []byte("workspace upload"))
	attWS := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if wsScope, _ := attWS["scope"].(map[string]any); wsScope["kind"] != "project" {
		t.Errorf("workspace-scoped upload scope = %#v", wsScope)
	}
	tenantFields := uploadFields(h.tenantScope(), reqID, "")
	rec = h.uploadAttachment(t, h.memberA, tenantFields, "tenant.txt", "text/plain", []byte("tenant upload"))
	attTenant := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if tenantScope, _ := attTenant["scope"].(map[string]any); tenantScope["kind"] != "project" {
		t.Errorf("tenant-scoped upload scope = %#v", tenantScope)
	}

	// JSON and binary content types are accepted when they match.
	jsonContent := []byte(`{"ok":true}`)
	rec = h.uploadAttachment(t, h.memberA, fields, "data.json", "application/json", jsonContent)
	attJSON := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if attJSON["content_type"] != "application/json" {
		t.Errorf("json content type = %#v", attJSON["content_type"])
	}
	binaryContent := []byte{0x00, 0x01, 0x02, 0xff, 0xfe}
	rec = h.uploadAttachment(t, h.memberA, fields, "blob.bin", "application/octet-stream", binaryContent)
	attBin := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if attBin["content_type"] != "application/octet-stream" || attBin["size_bytes"] != float64(len(binaryContent)) {
		t.Errorf("binary attachment = %#v", attBin)
	}
	pngContent := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01")
	rec = h.uploadAttachment(t, h.memberA, fields, "pixel.png", "image/png", pngContent)
	attPNG := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if attPNG["content_type"] != "image/png" || attPNG["size_bytes"] != float64(len(pngContent)) {
		t.Errorf("png attachment = %#v", attPNG)
	}
	// Declared empty falls back to the detected type.
	rec = h.uploadAttachment(t, h.memberA, fields, "detected.txt", "", []byte("plain text content"))
	attDetected := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if attDetected["content_type"] != "text/plain" {
		t.Errorf("detected content type = %#v", attDetected["content_type"])
	}

	// Create a note, then associate an attachment with it and reference
	// attachments from a note (file_ref + file_refs merge and dedupe).
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"With attachments"}`, "1")
	note := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	noteID := note["id"].(string)
	noteFields := uploadFields(h.proj1Scope(), reqID, noteID)
	rec = h.uploadAttachment(t, h.memberA, noteFields, "note.txt", "text/plain", []byte("note attachment"))
	attNote := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if attNote["note_id"] != noteID {
		t.Errorf("note attachment note_id = %#v", attNote["note_id"])
	}
	attNoteID := attNote["id"].(string)

	payload := map[string]any{
		"body":      "References two attachments",
		"file_ref":  attNoteID,
		"file_refs": []string{att1ID, attNoteID},
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, jsonBody(payload), "1")
	refNoteBody := decodeSuccess(t, rec, http.StatusCreated)
	refNote := requirementData(t, refNoteBody)
	refs, _ := refNote["file_refs"].([]any)
	if len(refs) != 2 || refs[0] != att1ID || refs[1] != attNoteID {
		t.Errorf("note file_refs = %#v, want [%s %s]", refs, att1ID, attNoteID)
	}
	// Patching file_refs replaces the set; patching file_ref replaces too.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+refNote["id"].(string), h.memberA, `{"file_ref":"`+att1ID+`"}`, "1")
	patchedNote := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if refs, _ := patchedNote["file_refs"].([]any); len(refs) != 1 || refs[0] != att1ID {
		t.Errorf("patched note file_refs = %#v", patchedNote["file_refs"])
	}

	// Auditing records metadata and hashes, never filename or bytes.
	foundAudit := false
	for _, a := range h.audit.Records() {
		if a.Action == "attachment.create" && a.TargetID == att1ID {
			foundAudit = true
			if a.TenantID != h.tenantA || a.ProjectID != h.projA1 || a.TargetType != "attachment" || a.Category != AuditCategoryCollab {
				t.Errorf("attachment audit = %+v", a)
			}
			if a.Metadata["requirement_id"] != reqID || a.Metadata["size_bytes"] != int64(len(textContent)) || a.Metadata["content_type"] != "text/plain" || a.Metadata["sha256"] != att1["sha256"] {
				t.Errorf("attachment audit metadata = %#v", a.Metadata)
			}
			for _, forbidden := range []string{"filename", "content", "body", "file"} {
				if _, exists := a.Metadata[forbidden]; exists {
					t.Errorf("attachment audit leaked %s: %#v", forbidden, a.Metadata)
				}
			}
		}
	}
	if !foundAudit {
		t.Errorf("missing attachment.create audit")
	}
}

func TestRequirementChildHTTPAttachmentUploadValidation(t *testing.T) {
	h := newReqHarness(t)
	reqID := setupChildRequirement(t, h, h.proj1Scope())
	h.createActiveConfig(t, h.adminA, h.proj2Scope(), "workflow", "Workflow proj2", requirementWorkflowConfig())
	fields := uploadFields(h.proj1Scope(), reqID, "")

	decodeSuccess(t, h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"A note"}`, "1"), http.StatusCreated)

	// Requirement-specific invalid uploads: missing, duplicate or empty files
	// and unknown/duplicate form fields.
	t.Run("missing file", func(t *testing.T) {
		body, ct := multipartBody(t, fields, "", "", nil, true)
		headers := writeHeaders(h.nextKey("att"), "")
		rec := h.uploadAttachmentWithHeaders(t, h.memberA, nil, headers, body, ct)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" {
			t.Errorf("missing file field = %q", e.Field)
		}
	})
	t.Run("duplicate file", func(t *testing.T) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("scope_kind", "project")
		_ = mw.WriteField("tenant_id", h.tenantA)
		_ = mw.WriteField("workspace_id", h.wsA1)
		_ = mw.WriteField("project_id", h.projA1)
		_ = mw.WriteField("requirement_id", reqID)
		for i := 0; i < 2; i++ {
			part, _ := mw.CreateFormFile("file", fmt.Sprintf("f%d.txt", i))
			_, _ = part.Write([]byte("duplicate"))
		}
		_ = mw.Close()
		headers := writeHeaders(h.nextKey("att"), "")
		rec := h.uploadAttachmentWithHeaders(t, h.memberA, nil, headers, buf.Bytes(), mw.FormDataContentType())
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" {
			t.Errorf("duplicate file field = %q", e.Field)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "empty.txt", "text/plain", []byte{})
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "empty") {
			t.Errorf("empty file error = %+v", e)
		}
	})
	t.Run("unknown field", func(t *testing.T) {
		bad := map[string]string{}
		for k, v := range fields {
			bad[k] = v
		}
		bad["other"] = "x"
		rec := h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "other" {
			t.Errorf("unknown field = %q", e.Field)
		}
	})
	t.Run("bad requirement id", func(t *testing.T) {
		bad := uploadFields(h.proj1Scope(), "not-a-uuid", "")
		rec := h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "requirement_id" {
			t.Errorf("bad requirement id field = %q", e.Field)
		}
	})
	t.Run("missing requirement", func(t *testing.T) {
		bad := uploadFields(h.proj1Scope(), testUUID(t, 998), "")
		rec := h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
	})
	t.Run("no preconditions", func(t *testing.T) {
		body, ct := multipartBody(t, fields, "ok.txt", "text/plain", []byte("ok"), false)
		rec := h.uploadAttachmentWithHeaders(t, h.memberA, nil, map[string]string{}, body, ct)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderIdempotencyKey {
			t.Errorf("missing idempotency field = %q", e.Field)
		}
	})
	t.Run("guest denied", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.guestA, fields, "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusForbidden, CodeDenied)
	})
	t.Run("note from another requirement", func(t *testing.T) {
		otherReqID := h.createRequirement(t, h.memberA, map[string]any{
			"scope": h.proj1Scope(), "type": "workflow", "title": "Other requirement",
		})["id"].(string)
		rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+otherReqID+"/notes", h.memberA, `{"body":"Other note"}`, "1")
		otherNote := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		bad := uploadFields(h.proj1Scope(), reqID, otherNote["id"].(string))
		rec = h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "note_id" {
			t.Errorf("foreign note field = %q", e.Field)
		}
	})
	t.Run("archived note", func(t *testing.T) {
		rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/notes", h.memberA, `{"body":"Soon archived"}`, "1")
		note := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		noteID := note["id"].(string)
		decodeSuccess(t, h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+noteID, h.adminA, "", "1"), http.StatusOK)
		bad := uploadFields(h.proj1Scope(), reqID, noteID)
		rec = h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	})
	t.Run("scope mismatch", func(t *testing.T) {
		otherProjReq := h.createRequirement(t, h.memberA, map[string]any{
			"scope": h.proj2Scope(), "type": "workflow", "title": "Other project requirement",
		})["id"].(string)
		bad := uploadFields(h.proj1Scope(), otherProjReq, "")
		rec := h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	})
	t.Run("archived requirement", func(t *testing.T) {
		archReqID := h.createRequirement(t, h.memberA, map[string]any{
			"scope": h.proj2Scope(), "type": "workflow", "title": "Archived requirement",
		})["id"].(string)
		decodeSuccess(t, h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+archReqID, h.adminA, "", "1"), http.StatusOK)
		bad := uploadFields(h.proj2Scope(), archReqID, "")
		rec := h.uploadAttachment(t, h.memberA, bad, "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	})
	t.Run("svg filename", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "icon.svg", "image/svg+xml", []byte("<svg></svg>"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "SVG") {
			t.Errorf("svg filename error = %+v", e)
		}
	})
	t.Run("svg content", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "looks-like.txt", "text/plain", []byte("<?xml version=\"1.0\"?><svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "SVG") {
			t.Errorf("svg content error = %+v", e)
		}
	})
	t.Run("svg declared", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "icon.txt", "image/svg+xml", []byte("not really svg"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "SVG") {
			t.Errorf("svg declared error = %+v", e)
		}
	})
	t.Run("image mismatch", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "fake.png", "image/png", []byte("not an image at all"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "does not match") {
			t.Errorf("image mismatch error = %+v", e)
		}
	})
	t.Run("pdf mismatch", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "fake.pdf", "application/pdf", []byte("not a pdf"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "does not match") {
			t.Errorf("pdf mismatch error = %+v", e)
		}
	})
	t.Run("invalid json", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "bad.json", "application/json", []byte("{not-json"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "JSON") {
			t.Errorf("invalid json error = %+v", e)
		}
	})
	t.Run("text with binary content", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, "fake.txt", "text/plain", []byte("\x89PNG\r\n\x1a\ncontent"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" {
			t.Errorf("text mismatch field = %q", e.Field)
		}
	})
	t.Run("long filename", func(t *testing.T) {
		rec := h.uploadAttachment(t, h.memberA, fields, strings.Repeat("a", 256)+".txt", "text/plain", []byte("ok"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "filename") {
			t.Errorf("long filename error = %+v", e)
		}
	})
	t.Run("file larger than 50 MB", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), MaxAttachmentBytes+1)
		rec := h.uploadAttachment(t, h.memberA, fields, "big.txt", "text/plain", big)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "file" || !strings.Contains(e.Message, "50 MB") {
			t.Errorf("oversize error = %+v", e)
		}
	})
}

func TestRequirementChildHTTPAttachmentDownloadListAndAuth(t *testing.T) {
	h := newReqHarness(t)
	reqID := setupChildRequirement(t, h, h.proj1Scope())
	fields := uploadFields(h.proj1Scope(), reqID, "")

	content1 := []byte("first download text")
	rec := h.uploadAttachment(t, h.memberA, fields, "first file.txt", "text/plain", content1)
	att1 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	att1ID := att1["id"].(string)
	content2 := []byte("second content")
	rec = h.uploadAttachment(t, h.memberA, fields, "second.txt", "text/plain", content2)
	att2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	att2ID := att2["id"].(string)
	content3 := []byte("third content")
	rec = h.uploadAttachment(t, h.memberA, fields, "third.txt", "text/plain", content3)
	att3 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))

	// Metadata get for guest; unknown id is 404; cross-tenant object read is
	// hidden as 404.
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+att1ID, h.guestA, "", nil)
	metaBody := decodeSuccess(t, rec, http.StatusOK)
	meta := requirementData(t, metaBody)
	if meta["filename"] != "first file.txt" || meta["size_bytes"] != float64(len(content1)) || meta["sha256"] != att1["sha256"] {
		t.Errorf("attachment metadata = %#v", meta)
	}
	if _, hasContent := meta["content"]; hasContent {
		t.Errorf("attachment metadata exposes content")
	}
	if got := strings.Join(templateActions(t, metaBody), ","); got != "download" {
		t.Errorf("guest attachment actions = %q", got)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+testUUID(t, 997), h.memberA, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+att1ID, h.adminB, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Download returns raw bytes and safe headers; audit records no payload.
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+att1ID+"/download", h.guestA, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), content1) {
		t.Errorf("download bytes = %q, want %q", rec.Body.String(), string(content1))
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain" {
		t.Errorf("download content-type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "first file.txt") {
		t.Errorf("download content-disposition = %q", cd)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("download nosniff = %q", rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("Content-Length") != fmt.Sprintf("%d", len(content1)) {
		t.Errorf("download content-length = %q", rec.Header().Get("Content-Length"))
	}
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+att1ID+"/download", h.adminB, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	foundDownloadAudit := false
	for _, a := range h.audit.Records() {
		if a.Action == "attachment.download" && a.TargetID == att1ID {
			foundDownloadAudit = true
			if a.Metadata["requirement_id"] != reqID || a.Metadata["sha256"] != att1["sha256"] || a.Metadata["content"] != nil || a.Metadata["filename"] != nil {
				t.Errorf("download audit = %#v", a.Metadata)
			}
		}
	}
	if !foundDownloadAudit {
		t.Errorf("missing attachment.download audit")
	}

	// Attachment list is descending and paginated; cursor is scope/filter bound.
	urlBase := APIPrefix + "/attachments?" + h.scopeQuery(h.proj1Scope())
	rec = h.do(http.MethodGet, urlBase+"&limit=2", h.memberA, "", nil)
	page1 := decodeSuccess(t, rec, http.StatusOK)
	items := listItems(t, page1)
	if len(items) != 2 || items[0]["id"] != att3["id"] || items[1]["id"] != att2ID {
		t.Errorf("attachment page 1 = %#v", items)
	}
	nextCursor, _ := page1["next_cursor"].(string)
	if nextCursor == "" {
		t.Fatalf("attachment page 1 next_cursor empty")
	}
	rec = h.do(http.MethodGet, urlBase+"&limit=2&cursor="+nextCursor, h.memberA, "", nil)
	page2 := decodeSuccess(t, rec, http.StatusOK)
	items = listItems(t, page2)
	if len(items) != 1 || items[0]["id"] != att1ID || page2["next_cursor"] != "" {
		t.Errorf("attachment page 2 = %#v cursor=%v", items, page2["next_cursor"])
	}
	rec = h.do(http.MethodGet, urlBase+"&limit=2&cursor="+nextCursor+"&requirement_id="+reqID, h.memberA, "", nil)
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// Requirement filter and invalid filter fields.
	rec = h.do(http.MethodGet, urlBase+"&requirement_id="+reqID, h.memberA, "", nil)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 3 {
		t.Errorf("requirement filter count = %d, want 3", len(items))
	}
	rec = h.do(http.MethodGet, urlBase+"&note_id="+reqID, h.memberA, "", nil)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 0 {
		t.Errorf("note filter items = %#v", items)
	}
	rec = h.do(http.MethodGet, urlBase+"&requirement_id=bad", h.memberA, "", nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "requirement_id" {
		t.Errorf("invalid requirement filter field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, urlBase+"&note_id=bad", h.memberA, "", nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "note_id" {
		t.Errorf("invalid note filter field = %q", e.Field)
	}

	// Per-item authorization on a workspace-scoped list hides attachments in
	// projects the caller cannot read.
	memberC := testUUID(t, 35)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: memberC, Role: "member"})
	h.dir.AddUserEpoch(memberC, 1)
	h.dir.AddWorkspaceMember(h.wsA1, memberC, "member")
	h.dir.AddProjectMember(h.projA1, memberC)
	h.createActiveConfig(t, h.adminA, h.proj2Scope(), "workflow", "Workflow proj2", requirementWorkflowConfig())
	req2ID := h.createRequirement(t, h.leadA, map[string]any{
		"scope": h.proj2Scope(), "type": "workflow", "title": "Project 2 requirement",
	})["id"].(string)
	rec = h.uploadAttachment(t, h.leadA, uploadFields(h.proj2Scope(), req2ID, ""), "p2.txt", "text/plain", []byte("project two"))
	attP2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	wsBase := APIPrefix + "/attachments?" + h.scopeQuery(h.ws1Scope())
	allWS := listItems(t, decodeSuccess(t, h.do(http.MethodGet, wsBase, h.leadA, "", nil), http.StatusOK))
	if len(allWS) != 4 {
		t.Errorf("workspace attachment count = %d, want 4", len(allWS))
	}
	memberCWS := listItems(t, decodeSuccess(t, h.do(http.MethodGet, wsBase, memberC, "", nil), http.StatusOK))
	for _, it := range memberCWS {
		if it["id"] == attP2["id"] {
			t.Errorf("memberC saw unauthorized attachment: %#v", it)
		}
	}
	if len(memberCWS) != 3 {
		t.Errorf("memberC attachment count = %d, want 3", len(memberCWS))
	}
	// Direct metadata/download on the hidden attachment is also 404.
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+attP2["id"].(string), memberC, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+attP2["id"].(string)+"/download", memberC, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
}
