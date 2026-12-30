package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type failingRequirementStore struct {
	RequirementStore
	fail atomic.Bool
}

func (s *failingRequirementStore) GetByID(ctx context.Context, id string) (RequirementRecord, *Error) {
	if s.fail.Load() {
		return RequirementRecord{}, ErrInternal()
	}
	return s.RequirementStore.GetByID(ctx, id)
}

type failingBaselineStore struct {
	BaselineStore
	fail atomic.Bool
}

func (s *failingBaselineStore) GetByID(ctx context.Context, id string) (BaselineRecord, *Error) {
	if s.fail.Load() {
		return BaselineRecord{}, ErrInternal()
	}
	return s.BaselineStore.GetByID(ctx, id)
}

type failingAttachmentStore struct {
	AttachmentStore
	fail atomic.Bool
}

func (s *failingAttachmentStore) GetMeta(ctx context.Context, id string) (AttachmentRecord, *Error) {
	if s.fail.Load() {
		return AttachmentRecord{}, ErrInternal()
	}
	return s.AttachmentStore.GetMeta(ctx, id)
}

type failingSolutionStore struct {
	SolutionStore
	failList       atomic.Bool
	failAfterWrite atomic.Bool
	wrote          atomic.Bool
	postWriteList  atomic.Bool
	activateCalls  atomic.Int64
}

func (s *failingSolutionStore) List(ctx context.Context, tenantID string, scope Scope, filter SolutionFilter) ([]SolutionRecord, *Error) {
	if s.failList.Load() {
		return nil, ErrInternal()
	}
	if s.failAfterWrite.Load() && s.wrote.Load() {
		s.postWriteList.Store(true)
		return nil, ErrInternal()
	}
	return s.SolutionStore.List(ctx, tenantID, scope, filter)
}

func (s *failingSolutionStore) Activate(ctx context.Context, in SolutionActivateInput) (SolutionActivateResult, *Error) {
	s.activateCalls.Add(1)
	res, err := s.SolutionStore.Activate(ctx, in)
	if err == nil {
		s.wrote.Store(true)
	}
	return res, err
}

type failingStoryStore struct {
	StoryStore
	failList       atomic.Bool
	failAfterWrite bool
	probe          *failingSolutionStore
	postWriteList  atomic.Bool
}

func (s *failingStoryStore) List(ctx context.Context, tenantID string, scope Scope, filter StoryFilter) ([]StoryRecord, *Error) {
	if s.failList.Load() {
		return nil, ErrInternal()
	}
	if s.failAfterWrite && s.probe != nil && s.probe.wrote.Load() {
		s.postWriteList.Store(true)
		return nil, ErrInternal()
	}
	return s.StoryStore.List(ctx, tenantID, scope, filter)
}

func reworkAuditText(records []AuditRecord) string {
	data, _ := json.Marshal(records)
	return string(data)
}

func reworkDeniedAudits(records []AuditRecord, action string) []AuditRecord {
	var out []AuditRecord
	for _, rec := range records {
		if rec.Action == action && rec.Result == "denied" {
			out = append(out, rec)
		}
	}
	return out
}

func reworkSuccessAudits(records []AuditRecord, action string) []AuditRecord {
	var out []AuditRecord
	for _, rec := range records {
		if rec.Action == action && rec.Result == "success" {
			out = append(out, rec)
		}
	}
	return out
}

func reworkStringSet(t *testing.T, raw any) map[string]bool {
	t.Helper()
	values, ok := raw.([]any)
	if !ok {
		t.Fatalf("value is not an array: %#v", raw)
	}
	out := make(map[string]bool, len(values))
	for _, value := range values {
		s, ok := value.(string)
		if !ok {
			t.Fatalf("array element is not a string: %#v", value)
		}
		out[s] = true
	}
	return out
}

func reworkMetadataStrings(raw any) map[string]bool {
	out := map[string]bool{}
	switch values := raw.(type) {
	case []string:
		for _, value := range values {
			out[value] = true
		}
	case []any:
		for _, value := range values {
			if s, ok := value.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

func TestEpicRelatedReadAuthorization(t *testing.T) {
	h := newEpicHarness(t)
	wsScope := h.ws1Scope()
	restrictedProj := testUUID(t, 91)
	h.dir.AddProject(ProjectRecord{ID: restrictedProj, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProjectMember(restrictedProj, h.adminA)
	restrictedScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, restrictedProj)
	restrictedTitle := "Restricted requirement title"
	restrictedReqID, restrictedBaselineID := h.seedRequirementBaseline(t, restrictedScope, restrictedTitle, "confirmed", false)
	wsReqID, wsBaselineID := h.seedRequirementBaseline(t, wsScope, "Workspace requirement", "confirmed", false)
	_ = wsReqID
	_ = wsBaselineID
	now := time.Date(2026, 12, 27, 11, 15, 0, 0, time.UTC)

	postEpic := func(user string, payload map[string]any) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/epics", user, jsonBody(payload), map[string]string{HeaderIdempotencyKey: h.nextKey("auth-epic")})
	}
	assertNoEpics := func(label string) {
		t.Helper()
		items := listItems(t, h.listEnvelope(t, h.adminA, "/epics?"+h.scopeQuery(wsScope)+"&include_archived=true", nil))
		if len(items) != 0 {
			t.Errorf("%s created epics: %#v", label, items)
		}
	}

	// Same-tenant restricted baseline is hidden from a workspace member with a
	// field-scoped 404 and a desensitized denial audit.
	h.audit.Reset()
	rec := postEpic(h.memberA, map[string]any{"scope": wsScope, "title": "Hidden restricted baseline", "baseline": restrictedBaselineID})
	e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "baseline" {
		t.Errorf("restricted baseline field = %q", e.Field)
	}
	audits := h.audit.Records()
	denials := reworkDeniedAudits(audits, string(PermBaselineRead))
	if len(denials) != 1 {
		t.Fatalf("restricted baseline denial audits = %#v", audits)
	}
	denial := denials[0]
	if denial.ReasonCode != CodeNotFound || denial.TargetID != "" || denial.TenantID != h.tenantA || denial.WorkspaceID != "" || denial.ProjectID != "" {
		t.Errorf("restricted baseline denial audit = %#v", denial)
	}
	if denial.Metadata["cross_tenant"] == true || denial.Metadata["scope_kind"] != string(ScopeKindTenant) {
		t.Errorf("restricted baseline denial metadata = %#v", denial.Metadata)
	}
	auditText := reworkAuditText(audits)
	for _, forbidden := range []string{restrictedBaselineID, restrictedReqID, restrictedProj, restrictedTitle} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("restricted baseline audit leaked %q: %s", forbidden, auditText)
		}
	}
	assertNoEpics("restricted baseline")

	// Cross-tenant requirement reachable through a same-tenant baseline record
	// is hidden as 404 with a cross-tenant denial audit.
	tenantBScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	tenantBTitle := "Tenant B secret requirement"
	tenantBReqID, tenantBBaselineID := h.seedRequirementBaseline(t, tenantBScope, tenantBTitle, "confirmed", false)
	mixedCrossReqBaselineID := uuid.NewString()
	h.baseStore.mu.Lock()
	h.baseStore.records[mixedCrossReqBaselineID] = BaselineRecord{
		ID: mixedCrossReqBaselineID, Scope: wsScope, RequirementID: tenantBReqID, No: 1, State: "confirmed",
		Title: "Mixed cross requirement baseline", Snapshot: map[string]any{"title": "Mixed cross requirement baseline"},
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now,
	}
	h.baseStore.mu.Unlock()
	h.audit.Reset()
	rec = postEpic(h.memberA, map[string]any{"scope": wsScope, "title": "Hidden cross requirement", "baseline": mixedCrossReqBaselineID})
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "baseline" {
		t.Errorf("cross requirement field = %q", e.Field)
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermRequirementRead))
	if len(denials) != 1 {
		t.Fatalf("cross requirement denial audits = %#v", audits)
	}
	denial = denials[0]
	if denial.ReasonCode != CodeNotFound || denial.TargetID != "" || denial.TenantID != h.tenantA || denial.Metadata["cross_tenant"] != true {
		t.Errorf("cross requirement denial audit = %#v", denial)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{tenantBReqID, tenantBBaselineID, h.tenantB, h.projB, tenantBTitle} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("cross requirement audit leaked %q: %s", forbidden, auditText)
		}
	}
	assertNoEpics("cross requirement")

	// Same-tenant restricted requirement reachable through a workspace-scoped
	// baseline is hidden as 404 without leaking the restricted scope.
	mixedRestrictedReqBaselineID := uuid.NewString()
	h.baseStore.mu.Lock()
	h.baseStore.records[mixedRestrictedReqBaselineID] = BaselineRecord{
		ID: mixedRestrictedReqBaselineID, Scope: wsScope, RequirementID: restrictedReqID, No: 1, State: "confirmed",
		Title: "Mixed restricted requirement baseline", Snapshot: map[string]any{"title": "Mixed restricted requirement baseline"},
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now,
	}
	h.baseStore.mu.Unlock()
	h.audit.Reset()
	rec = postEpic(h.memberA, map[string]any{"scope": wsScope, "title": "Hidden restricted requirement", "baseline": mixedRestrictedReqBaselineID})
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "baseline" {
		t.Errorf("restricted requirement field = %q", e.Field)
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermRequirementRead))
	if len(denials) != 1 {
		t.Fatalf("restricted requirement denial audits = %#v", audits)
	}
	denial = denials[0]
	if denial.ReasonCode != CodeNotFound || denial.TargetID != "" || denial.TenantID != h.tenantA || denial.WorkspaceID != "" || denial.ProjectID != "" {
		t.Errorf("restricted requirement denial audit = %#v", denial)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{restrictedReqID, restrictedProj, restrictedTitle} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("restricted requirement audit leaked %q: %s", forbidden, auditText)
		}
	}
	assertNoEpics("restricted requirement")

	// A caller who can read the restricted baseline and requirement may link
	// them from a covering workspace scope.
	body := decodeSuccess(t, postEpic(h.adminA, map[string]any{"scope": wsScope, "title": "Workspace epic with restricted baseline", "baseline": restrictedBaselineID}), http.StatusCreated)
	wsEpic := requirementData(t, body)
	wsEpicID := wsEpic["id"].(string)
	if wsEpic["requirement_title"] != restrictedTitle || wsEpic["scope"].(map[string]any)["kind"] != string(ScopeKindWorkspace) {
		t.Fatalf("admin workspace epic = %#v", wsEpic)
	}

	// Seed both restricted and visible children under the readable epic.
	seedSol := func(scope Scope, no, tag string, at time.Time) string {
		t.Helper()
		created, err := h.solStore.Create(context.Background(), SolutionRecord{
			Scope: scope, EpicID: wsEpicID, Type: "product", No: no, Tag: tag, Reason: "Seeded child",
		}, h.adminA, at)
		if err != nil {
			t.Fatalf("seed solution: %+v", err)
		}
		return created.ID
	}
	restrictedSolID := seedSol(restrictedScope, "v1", "Restricted child solution", now.Add(time.Second))
	visibleSolID := seedSol(wsScope, "v2", "Visible child solution", now.Add(2*time.Second))
	restrictedStoryID := h.seedStory(t, restrictedScope, wsEpicID, "Restricted child story", nil)
	visibleStoryID := h.seedStory(t, wsScope, wsEpicID, "Visible child story", nil)
	restrictedTitles := []string{restrictedTitle, restrictedBaselineID, restrictedReqID, restrictedProj, "Restricted child solution", restrictedSolID, "Restricted child story", restrictedStoryID}
	restrictedResponseValues := []string{restrictedTitle, restrictedProj, "Restricted child solution", restrictedSolID, "Restricted child story", restrictedStoryID}

	// Admin sees the requirement title and all related IDs.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+wsEpicID, h.adminA, "", nil)
	adminDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if adminDetail["requirement_title"] != restrictedTitle {
		t.Errorf("admin detail requirement_title = %#v", adminDetail["requirement_title"])
	}
	if sols := reworkStringSet(t, adminDetail["solutions"]); len(sols) != 2 || !sols[restrictedSolID] || !sols[visibleSolID] {
		t.Errorf("admin detail solutions = %#v", adminDetail["solutions"])
	}
	if stories := reworkStringSet(t, adminDetail["stories"]); len(stories) != 2 || !stories[restrictedStoryID] || !stories[visibleStoryID] {
		t.Errorf("admin detail stories = %#v", adminDetail["stories"])
	}

	// Member detail hides the restricted requirement title and restricted
	// child IDs, and audits each denial without restricted identifiers.
	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+wsEpicID, h.memberA, "", nil)
	memberBody := decodeSuccess(t, rec, http.StatusOK)
	memberDetail := requirementData(t, memberBody)
	if title, _ := memberDetail["requirement_title"].(string); title != "" {
		t.Errorf("member detail requirement_title = %#v", memberDetail["requirement_title"])
	}
	if sols := reworkStringSet(t, memberDetail["solutions"]); len(sols) != 1 || !sols[visibleSolID] {
		t.Errorf("member detail solutions = %#v", memberDetail["solutions"])
	}
	if stories := reworkStringSet(t, memberDetail["stories"]); len(stories) != 1 || !stories[visibleStoryID] {
		t.Errorf("member detail stories = %#v", memberDetail["stories"])
	}
	memberText, _ := json.Marshal(memberBody)
	for _, forbidden := range restrictedResponseValues {
		if strings.Contains(string(memberText), forbidden) {
			t.Errorf("member detail leaked %q: %s", forbidden, memberText)
		}
	}
	audits = h.audit.Records()
	for _, permission := range []Permission{PermRequirementRead, PermSolutionRead, PermStoryRead} {
		denials = reworkDeniedAudits(audits, string(permission))
		if len(denials) != 1 {
			t.Errorf("member detail %s denial audits = %#v", permission, audits)
			continue
		}
		if denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" || denials[0].TenantID != h.tenantA || denials[0].WorkspaceID != "" || denials[0].ProjectID != "" {
			t.Errorf("member detail %s denial audit = %#v", permission, denials[0])
		}
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range restrictedTitles {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("member detail audit leaked %q: %s", forbidden, auditText)
		}
	}

	// Member list likewise omits the restricted requirement title and carries
	// no restricted identifiers, while still returning the visible epic.
	h.audit.Reset()
	listBody := h.listEnvelope(t, h.memberA, "/epics?"+h.scopeQuery(wsScope), nil)
	items := listItems(t, listBody)
	if len(items) != 1 || items[0]["id"] != wsEpicID {
		t.Fatalf("member list items = %#v", items)
	}
	if title, _ := items[0]["requirement_title"].(string); title != "" {
		t.Errorf("member list requirement_title = %#v", items[0]["requirement_title"])
	}
	listText, _ := json.Marshal(listBody)
	for _, forbidden := range restrictedResponseValues {
		if strings.Contains(string(listText), forbidden) {
			t.Errorf("member list leaked %q: %s", forbidden, listText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermRequirementRead))
	if len(denials) != 1 || denials[0].TargetID != "" || denials[0].ReasonCode != CodeNotFound {
		t.Errorf("member list requirement denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range restrictedTitles {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("member list audit leaked %q: %s", forbidden, auditText)
		}
	}
}

func TestSolutionRelatedReadAuthorization(t *testing.T) {
	h := newEpicHarness(t)
	wsScope := h.ws1Scope()
	restrictedProj := testUUID(t, 92)
	h.dir.AddProject(ProjectRecord{ID: restrictedProj, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProjectMember(restrictedProj, h.adminA)
	restrictedScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, restrictedProj)
	restrictedReqTitle := "Restricted solution requirement"
	restrictedReqID, restrictedBaselineID := h.seedRequirementBaseline(t, restrictedScope, restrictedReqTitle, "confirmed", false)
	wsReqID, wsBaselineID := h.seedRequirementBaseline(t, wsScope, "Visible solution requirement", "confirmed", false)
	now := time.Date(2026, 12, 27, 11, 20, 0, 0, time.UTC)

	createEpic := func(user string, scope Scope, baselineID, title string) map[string]any {
		t.Helper()
		rec := h.do(http.MethodPost, APIPrefix+"/epics", user, jsonBody(map[string]any{"scope": scope, "title": title, "baseline": baselineID}), map[string]string{HeaderIdempotencyKey: h.nextKey("sol-auth-epic")})
		return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	}
	visibleEpic := createEpic(h.adminA, wsScope, wsBaselineID, "Visible workspace epic")
	visibleEpicID := visibleEpic["id"].(string)
	restrictedEpic := createEpic(h.adminA, restrictedScope, restrictedBaselineID, "Restricted project epic")
	restrictedEpicID := restrictedEpic["id"].(string)
	visibleFileID := h.seedAttachment(t, wsScope, wsReqID, "visible.pdf", "application/pdf", 2048)
	restrictedFileName := "restricted-roadmap.pdf"
	restrictedFileID := h.seedAttachment(t, restrictedScope, restrictedReqID, restrictedFileName, "application/pdf", 2048)

	restrictedIDs := []string{restrictedProj, restrictedReqID, restrictedBaselineID, restrictedEpicID, restrictedFileID, restrictedFileName, restrictedReqTitle}
	solutionCount := func(epicID string) int {
		t.Helper()
		records, err := h.solStore.List(context.Background(), h.tenantA, Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, SolutionFilter{EpicID: epicID, IncludeArchive: true})
		if err != nil {
			t.Fatalf("list solutions: %+v", err)
		}
		return len(records)
	}

	// Member create under a restricted parent epic is hidden with field epic.
	h.audit.Reset()
	rec := h.createSolution(t, h.memberA, map[string]any{
		"scope": wsScope, "epic": restrictedEpicID, "type": "product", "no": "v1",
		"tag": "Hidden parent", "reason": "Attempt against restricted parent",
	})
	e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "epic" {
		t.Errorf("restricted parent epic field = %q", e.Field)
	}
	audits := h.audit.Records()
	denials := reworkDeniedAudits(audits, string(PermEpicRead))
	if len(denials) != 1 || denials[0].TargetID != "" || denials[0].ReasonCode != CodeNotFound || denials[0].TenantID != h.tenantA {
		t.Errorf("restricted parent epic denial audits = %#v", audits)
	}
	auditText := reworkAuditText(audits)
	for _, forbidden := range restrictedIDs {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("restricted parent epic audit leaked %q: %s", forbidden, auditText)
		}
	}
	if count := solutionCount(restrictedEpicID); count != 0 {
		t.Errorf("restricted parent epic got %d solutions after denial", count)
	}

	// Admin with read access can create a solution under the restricted epic
	// and reference a restricted attachment on the same requirement.
	rec = h.createSolution(t, h.adminA, map[string]any{
		"scope": restrictedScope, "epic": restrictedEpicID, "type": "product", "no": "v1",
		"tag": "Admin restricted solution", "reason": "Allowed restricted solution", "file": restrictedFileID,
	})
	allowed := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if allowed["epic"] != restrictedEpicID || allowed["file_id"] != restrictedFileID || allowed["file_name"] != restrictedFileName {
		t.Errorf("admin restricted solution = %#v", allowed)
	}
	if count := solutionCount(restrictedEpicID); count != 1 {
		t.Errorf("restricted epic solution count = %d, want 1", count)
	}

	// Member create on a readable epic with a restricted attachment is hidden.
	h.audit.Reset()
	rec = h.createSolution(t, h.memberA, map[string]any{
		"scope": wsScope, "epic": visibleEpicID, "type": "product", "no": "v1",
		"tag": "Hidden attachment", "reason": "Attempt with restricted attachment", "file": restrictedFileID,
	})
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "" {
		t.Errorf("restricted attachment field = %q", e.Field)
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].TargetID != "" || denials[0].ReasonCode != CodeNotFound || denials[0].TenantID != h.tenantA {
		t.Errorf("restricted attachment denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range restrictedIDs {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("restricted attachment audit leaked %q: %s", forbidden, auditText)
		}
	}
	if count := solutionCount(visibleEpicID); count != 0 {
		t.Errorf("visible epic got %d solutions after attachment denial", count)
	}
	// Admin positive control: the visible attachment passes read authorization.
	rec = h.createSolution(t, h.adminA, map[string]any{
		"scope": wsScope, "epic": visibleEpicID, "type": "product", "no": "v1",
		"tag": "Visible attachment", "reason": "Allowed visible attachment", "file": visibleFileID,
	})
	visibleSolution := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	visibleSolID := visibleSolution["id"].(string)
	if visibleSolution["file_id"] != visibleFileID {
		t.Errorf("visible attachment solution = %#v", visibleSolution)
	}
	assertNoFileMetadata := func(label string, obj map[string]any) {
		t.Helper()
		for _, key := range []string{"file", "file_id", "file_name", "file_content_type", "file_size"} {
			if value, present := obj[key]; present && value != nil {
				t.Errorf("%s exposes %s = %#v", label, key, value)
			}
		}
	}

	// Seed a second draft under the same readable epic for the archive write
	// response check after attachment.read revocation.
	archiveSolRec := h.createSolution(t, h.adminA, map[string]any{
		"scope": wsScope, "epic": visibleEpicID, "type": "product", "no": "v2",
		"tag": "Archive after revocation", "reason": "Archive write response", "file": visibleFileID,
	})
	archiveSol := requirementData(t, decodeSuccess(t, archiveSolRec, http.StatusCreated))
	archiveSolID := archiveSol["id"].(string)
	if archiveSol["file_id"] != visibleFileID {
		t.Errorf("archive candidate solution = %#v", archiveSol)
	}

	// A solution in a readable workspace epic can reference a restricted
	// attachment belonging to the same requirement. The admin creator sees the
	// metadata; a member without attachment.read sees no attachment identity or
	// metadata and the denial is audited without leaking identifiers.
	visibleEpic2 := createEpic(h.adminA, wsScope, wsBaselineID, "Visible restricted attachment epic")
	visibleEpic2ID := visibleEpic2["id"].(string)
	restrictedVisibleFileName := "restricted-visible.pdf"
	restrictedVisibleFileID := h.seedAttachment(t, restrictedScope, wsReqID, restrictedVisibleFileName, "application/pdf", 2048)
	rec = h.createSolution(t, h.adminA, map[string]any{
		"scope": wsScope, "epic": visibleEpic2ID, "type": "product", "no": "v1",
		"tag": "Readable solution restricted attachment", "reason": "Admin creator reads attachment",
		"file": restrictedVisibleFileID,
	})
	restrictedVisibleSolution := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	restrictedVisibleSolID := restrictedVisibleSolution["id"].(string)
	if restrictedVisibleSolution["file_id"] != restrictedVisibleFileID || restrictedVisibleSolution["file_name"] != restrictedVisibleFileName {
		t.Errorf("admin restricted attachment solution = %#v", restrictedVisibleSolution)
	}

	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+restrictedVisibleSolID, h.memberA, "", nil)
	restrictedDetailBody := decodeSuccess(t, rec, http.StatusOK)
	restrictedDetail := requirementData(t, restrictedDetailBody)
	if restrictedDetail["id"] != restrictedVisibleSolID {
		t.Errorf("member restricted attachment detail = %#v", restrictedDetail)
	}
	assertNoFileMetadata("member restricted attachment detail", restrictedDetail)
	restrictedDetailText, _ := json.Marshal(restrictedDetailBody)
	for _, forbidden := range []string{restrictedVisibleFileID, restrictedVisibleFileName} {
		if strings.Contains(string(restrictedDetailText), forbidden) {
			t.Errorf("member restricted attachment detail leaked %q: %s", forbidden, restrictedDetailText)
		}
	}
	attachmentAudits := h.audit.Records()
	attachmentDenials := reworkDeniedAudits(attachmentAudits, string(PermAttachmentRead))
	if len(attachmentDenials) != 1 || attachmentDenials[0].ReasonCode != CodeNotFound || attachmentDenials[0].TargetID != "" ||
		attachmentDenials[0].TenantID != h.tenantA || attachmentDenials[0].WorkspaceID != "" || attachmentDenials[0].ProjectID != "" {
		t.Errorf("member restricted attachment detail denial audits = %#v", attachmentAudits)
	}
	attachmentAuditText := reworkAuditText(attachmentAudits)
	for _, forbidden := range []string{restrictedVisibleFileID, restrictedVisibleFileName} {
		if strings.Contains(attachmentAuditText, forbidden) {
			t.Errorf("member restricted attachment detail audit leaked %q: %s", forbidden, attachmentAuditText)
		}
	}

	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/solutions?"+h.scopeQuery(wsScope)+"&epic="+visibleEpic2ID, h.memberA, "", nil)
	restrictedListBody := decodeSuccess(t, rec, http.StatusOK)
	restrictedItems := listItems(t, restrictedListBody)
	if len(restrictedItems) != 1 || restrictedItems[0]["id"] != restrictedVisibleSolID {
		t.Fatalf("member restricted attachment list = %#v", restrictedListBody)
	}
	assertNoFileMetadata("member restricted attachment list", restrictedItems[0])
	restrictedListText, _ := json.Marshal(restrictedListBody)
	for _, forbidden := range []string{restrictedVisibleFileID, restrictedVisibleFileName} {
		if strings.Contains(string(restrictedListText), forbidden) {
			t.Errorf("member restricted attachment list leaked %q: %s", forbidden, restrictedListText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" ||
		denials[0].TenantID != h.tenantA || denials[0].WorkspaceID != "" || denials[0].ProjectID != "" {
		t.Errorf("member restricted attachment list denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{restrictedVisibleFileID, restrictedVisibleFileName} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("member restricted attachment list audit leaked %q: %s", forbidden, auditText)
		}
	}

	// A readable solution whose parent epic is restricted rejects file updates
	// because the handler must read the parent epic.
	hiddenParent, err := h.solStore.Create(context.Background(), SolutionRecord{
		Scope: wsScope, EpicID: restrictedEpicID, Type: "tech", No: "v1",
		Tag: "Hidden parent solution", Reason: "Seeded with hidden parent", FileID: visibleFileID,
	}, h.adminA, now)
	if err != nil {
		t.Fatalf("seed hidden parent solution: %+v", err)
	}
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+hiddenParent.ID, h.memberA, jsonBody(map[string]any{"file": visibleFileID}), writeHeaders(h.nextKey("sol-patch-parent"), "1"))
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "epic" {
		t.Errorf("update hidden parent field = %q", e.Field)
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermEpicRead))
	if len(denials) != 1 || denials[0].TargetID != "" || denials[0].ReasonCode != CodeNotFound || denials[0].TenantID != h.tenantA {
		t.Errorf("update hidden parent denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range restrictedIDs {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("update hidden parent audit leaked %q: %s", forbidden, auditText)
		}
	}
	afterHiddenParent, getErr := h.solStore.GetByID(context.Background(), hiddenParent.ID)
	if getErr != nil || afterHiddenParent.Rev != 1 || afterHiddenParent.FileID != visibleFileID || afterHiddenParent.Tag != "Hidden parent solution" {
		t.Errorf("hidden parent solution changed after denial = %#v err=%+v", afterHiddenParent, getErr)
	}

	// Every PATCH path requires parent epic read access, including tag-only
	// updates and clearing an existing attachment.
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{name: "tag only", payload: map[string]any{"tag": "Attempted hidden parent update"}},
		{name: "clear file", payload: map[string]any{"file": nil}},
	} {
		h.audit.Reset()
		rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+hiddenParent.ID, h.memberA, jsonBody(tc.payload), writeHeaders(h.nextKey("sol-patch-parent"), "1"))
		e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if e.Field != "epic" {
			t.Errorf("%s hidden parent field = %q", tc.name, e.Field)
		}
		audits = h.audit.Records()
		denials = reworkDeniedAudits(audits, string(PermEpicRead))
		if len(denials) != 1 || denials[0].TargetID != "" || denials[0].ReasonCode != CodeNotFound || denials[0].TenantID != h.tenantA {
			t.Errorf("%s hidden parent denial audits = %#v", tc.name, audits)
		}
		auditText = reworkAuditText(audits)
		for _, forbidden := range restrictedIDs {
			if strings.Contains(auditText, forbidden) {
				t.Errorf("%s hidden parent audit leaked %q: %s", tc.name, forbidden, auditText)
			}
		}
		afterAttempt, getErr := h.solStore.GetByID(context.Background(), hiddenParent.ID)
		if getErr != nil || afterAttempt.Rev != 1 || afterAttempt.FileID != visibleFileID || afterAttempt.Tag != "Hidden parent solution" {
			t.Errorf("%s hidden parent solution changed = %#v err=%+v", tc.name, afterAttempt, getErr)
		}
	}

	// A readable solution with a readable parent epic rejects a restricted
	// attachment on update without mutating the record.
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+visibleSolID, h.memberA, jsonBody(map[string]any{"file": restrictedFileID}), writeHeaders(h.nextKey("sol-patch-file"), "1"))
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "" {
		t.Errorf("update restricted attachment field = %q", e.Field)
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].TargetID != "" || denials[0].ReasonCode != CodeNotFound || denials[0].TenantID != h.tenantA {
		t.Errorf("update restricted attachment denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range restrictedIDs {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("update restricted attachment audit leaked %q: %s", forbidden, auditText)
		}
	}
	afterVisible, getErr := h.solStore.GetByID(context.Background(), visibleSolID)
	if getErr != nil || afterVisible.Rev != 1 || afterVisible.FileID != visibleFileID {
		t.Errorf("visible solution changed after restricted attachment denial = %#v err=%+v", afterVisible, getErr)
	}

	// Revoking attachment.read hides metadata from subsequent read and write
	// responses and records desensitized denials without exposing the file.
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+visibleSolID, h.memberA, "", nil)
	beforeRevoke := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if beforeRevoke["file_id"] != visibleFileID || beforeRevoke["file_name"] != "visible.pdf" {
		t.Errorf("member visible attachment before revocation = %#v", beforeRevoke)
	}
	h.policies.Add(Policy{
		TenantID:    h.tenantA,
		Scope:       Scope{Kind: ScopeKindTenant, TenantID: h.tenantA},
		Action:      PermAttachmentRead,
		SubjectKind: SubjectUser,
		SubjectID:   h.memberA,
		Effect:      EffectDeny,
	})

	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+visibleSolID, h.memberA, "", nil)
	revokedDetailBody := decodeSuccess(t, rec, http.StatusOK)
	revokedDetail := requirementData(t, revokedDetailBody)
	assertNoFileMetadata("revoked member detail", revokedDetail)
	revokedDetailText, _ := json.Marshal(revokedDetailBody)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(string(revokedDetailText), forbidden) {
			t.Errorf("revoked member detail leaked %q: %s", forbidden, revokedDetailText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" ||
		denials[0].TenantID != h.tenantA || denials[0].WorkspaceID != "" || denials[0].ProjectID != "" {
		t.Errorf("revoked member detail denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("revoked member detail audit leaked %q: %s", forbidden, auditText)
		}
	}

	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/solutions?"+h.scopeQuery(wsScope)+"&epic="+visibleEpicID, h.memberA, "", nil)
	revokedListBody := decodeSuccess(t, rec, http.StatusOK)
	revokedItems := listItems(t, revokedListBody)
	if len(revokedItems) != 2 {
		t.Fatalf("revoked member list items = %#v", revokedListBody)
	}
	for _, item := range revokedItems {
		assertNoFileMetadata("revoked member list", item)
	}
	revokedListText, _ := json.Marshal(revokedListBody)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(string(revokedListText), forbidden) {
			t.Errorf("revoked member list leaked %q: %s", forbidden, revokedListText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 2 || denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" || denials[0].TenantID != h.tenantA {
		t.Errorf("revoked member list denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("revoked member list audit leaked %q: %s", forbidden, auditText)
		}
	}

	// PATCH response after revocation hides the unchanged attachment and
	// records one denial while the update itself still succeeds.
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+visibleSolID, h.memberA, jsonBody(map[string]any{"tag": "Updated after revoke"}),
		writeHeaders(h.nextKey("sol-patch-revoked"), "1"))
	revokedPatchBody := decodeSuccess(t, rec, http.StatusOK)
	revokedPatch := requirementData(t, revokedPatchBody)
	if revokedPatch["tag"] != "Updated after revoke" || revokedPatch["rev"] != float64(2) {
		t.Errorf("revoked member patch = %#v", revokedPatch)
	}
	assertNoFileMetadata("revoked member patch", revokedPatch)
	revokedPatchText, _ := json.Marshal(revokedPatchBody)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(string(revokedPatchText), forbidden) {
			t.Errorf("revoked member patch leaked %q: %s", forbidden, revokedPatchText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" || denials[0].TenantID != h.tenantA {
		t.Errorf("revoked member patch denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("revoked member patch audit leaked %q: %s", forbidden, auditText)
		}
	}
	afterRevokedPatch, getErr := h.solStore.GetByID(context.Background(), visibleSolID)
	if getErr != nil || afterRevokedPatch.Rev != 2 || afterRevokedPatch.FileID != visibleFileID || afterRevokedPatch.Tag != "Updated after revoke" {
		t.Errorf("revoked member patch stored = %#v err=%+v", afterRevokedPatch, getErr)
	}

	// Activation response after revocation similarly hides the attachment.
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/solutions/"+visibleSolID+"/activate", h.memberA,
		jsonBody(map[string]any{"reason": "Activate after revoke"}), writeHeaders(h.nextKey("sol-activate-revoked"), "2"))
	revokedActivateBody := decodeSuccess(t, rec, http.StatusOK)
	revokedActivate := requirementData(t, revokedActivateBody)
	if revokedActivate["active"] != true || revokedActivate["rev"] != float64(3) {
		t.Errorf("revoked member activation = %#v", revokedActivate)
	}
	assertNoFileMetadata("revoked member activation", revokedActivate)
	revokedActivateText, _ := json.Marshal(revokedActivateBody)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(string(revokedActivateText), forbidden) {
			t.Errorf("revoked member activation leaked %q: %s", forbidden, revokedActivateText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" || denials[0].TenantID != h.tenantA {
		t.Errorf("revoked member activation denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("revoked member activation audit leaked %q: %s", forbidden, auditText)
		}
	}

	// Archive response after attachment.read revocation also hides metadata.
	h.policies.Add(Policy{
		TenantID:    h.tenantA,
		Scope:       Scope{Kind: ScopeKindTenant, TenantID: h.tenantA},
		Action:      PermAttachmentRead,
		SubjectKind: SubjectUser,
		SubjectID:   h.adminA,
		Effect:      EffectDeny,
	})
	h.audit.Reset()
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+archiveSolID, h.adminA, "",
		writeHeaders(h.nextKey("sol-archive-revoked"), "1"))
	revokedArchiveBody := decodeSuccess(t, rec, http.StatusOK)
	revokedArchive := requirementData(t, revokedArchiveBody)
	if revokedArchive["state"] != "archived" || revokedArchive["rev"] != float64(2) {
		t.Errorf("revoked admin archive = %#v", revokedArchive)
	}
	assertNoFileMetadata("revoked admin archive", revokedArchive)
	revokedArchiveText, _ := json.Marshal(revokedArchiveBody)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(string(revokedArchiveText), forbidden) {
			t.Errorf("revoked admin archive leaked %q: %s", forbidden, revokedArchiveText)
		}
	}
	audits = h.audit.Records()
	denials = reworkDeniedAudits(audits, string(PermAttachmentRead))
	if len(denials) != 1 || denials[0].ActorID != h.adminA || denials[0].ReasonCode != CodeNotFound || denials[0].TargetID != "" || denials[0].TenantID != h.tenantA {
		t.Errorf("revoked admin archive denial audits = %#v", audits)
	}
	auditText = reworkAuditText(audits)
	for _, forbidden := range []string{visibleFileID, "visible.pdf"} {
		if strings.Contains(auditText, forbidden) {
			t.Errorf("revoked admin archive audit leaked %q: %s", forbidden, auditText)
		}
	}
	afterRevokedArchive, getErr := h.solStore.GetByID(context.Background(), archiveSolID)
	if getErr != nil || afterRevokedArchive.Rev != 2 || !afterRevokedArchive.Archived() || afterRevokedArchive.FileID != visibleFileID {
		t.Errorf("revoked admin archive stored = %#v err=%+v", afterRevokedArchive, getErr)
	}
}

func TestEpicSolutionPreCommitReadFailuresAndReplay(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementBaseline(t, scope, "Replay requirement", "confirmed", false)

	// Epic PATCH: requirement title read fails before the update; the key is
	// released and the retry commits exactly once with one success audit.
	epic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Epic before retry"}))
	epicID := epic["id"].(string)
	origRequirementStore := h.epicSvc.Requirements
	reqFail := &failingRequirementStore{RequirementStore: origRequirementStore}
	reqFail.fail.Store(true)
	h.epicSvc.Requirements = reqFail
	h.audit.Reset()
	epicPatchKey := h.nextKey("epic-patch-read-fail")
	epicPatchBody := jsonBody(map[string]any{"title": "Epic after retry"})
	rec := h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, epicPatchBody, writeHeaders(epicPatchKey, "1"))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	storedEpic, err := h.epicStore.GetByID(context.Background(), epicID)
	if err != nil || storedEpic.Rev != 1 || storedEpic.Title != "Epic before retry" {
		t.Fatalf("epic changed on pre-commit read failure: %#v err=%+v", storedEpic, err)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "epic.update"); len(got) != 0 {
		t.Errorf("epic update audited after pre-commit failure: %#v", got)
	}
	h.epicSvc.Requirements = origRequirementStore
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, epicPatchBody, writeHeaders(epicPatchKey, "1"))
	firstEpicBody := decodeSuccess(t, rec, http.StatusOK)
	firstEpic := requirementData(t, firstEpicBody)
	if firstEpic["title"] != "Epic after retry" || firstEpic["rev"] != float64(2) {
		t.Errorf("retried epic patch = %#v", firstEpic)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, epicPatchBody, writeHeaders(epicPatchKey, "1"))
	replayEpic := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if !reflect.DeepEqual(firstEpic, replayEpic) {
		t.Errorf("epic patch replay changed response: %#v vs %#v", firstEpic, replayEpic)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "epic.update"); len(got) != 1 {
		t.Errorf("epic update success audits = %#v", got)
	}

	// Epic archive: solution list read fails before archive; retry archives once.
	archiveEpic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Epic to archive"}))
	archiveEpicID := archiveEpic["id"].(string)
	origEpicSolutions := h.epicSvc.Solutions
	epicSolProbe := &failingSolutionStore{SolutionStore: origEpicSolutions}
	epicSolProbe.failList.Store(true)
	h.epicSvc.Solutions = epicSolProbe
	h.audit.Reset()
	epicArchiveKey := h.nextKey("epic-archive-read-fail")
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+archiveEpicID, h.adminA, "", writeHeaders(epicArchiveKey, "1"))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	storedEpic, err = h.epicStore.GetByID(context.Background(), archiveEpicID)
	if err != nil || storedEpic.Rev != 1 || storedEpic.ArchivedAt != nil {
		t.Fatalf("epic archived on pre-commit read failure: %#v err=%+v", storedEpic, err)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "epic.archive"); len(got) != 0 {
		t.Errorf("epic archive audited after pre-commit failure: %#v", got)
	}
	h.epicSvc.Solutions = origEpicSolutions
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+archiveEpicID, h.adminA, "", writeHeaders(epicArchiveKey, "1"))
	firstArchiveEpic := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if firstArchiveEpic["archived_at"] == nil || firstArchiveEpic["rev"] != float64(2) {
		t.Errorf("retried epic archive = %#v", firstArchiveEpic)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+archiveEpicID, h.adminA, "", writeHeaders(epicArchiveKey, "1"))
	replayArchiveEpic := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if !reflect.DeepEqual(firstArchiveEpic, replayArchiveEpic) {
		t.Errorf("epic archive replay changed response: %#v vs %#v", firstArchiveEpic, replayArchiveEpic)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "epic.archive"); len(got) != 1 {
		t.Errorf("epic archive success audits = %#v", got)
	}

	// Solution create/patch/archive and activation share an epic.
	solEpic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Solution replay epic"}))
	solEpicID := solEpic["id"].(string)
	rec = h.createSolution(t, h.memberA, map[string]any{
		"scope": scope, "epic": solEpicID, "type": "product", "no": "v1",
		"tag": "Before retry tag", "reason": "Initial reason",
	})
	sol1 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	sol1ID := sol1["id"].(string)

	// Solution PATCH: solution list read fails before update; retry updates once.
	origSolSolutions := h.solSvc.Solutions
	solPatchProbe := &failingSolutionStore{SolutionStore: origSolSolutions}
	solPatchProbe.failList.Store(true)
	h.solSvc.Solutions = solPatchProbe
	h.audit.Reset()
	solPatchKey := h.nextKey("sol-patch-read-fail")
	solPatchBody := jsonBody(map[string]any{"tag": "After retry tag"})
	rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+sol1ID, h.memberA, solPatchBody, writeHeaders(solPatchKey, "1"))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	storedSol, err := h.solStore.GetByID(context.Background(), sol1ID)
	if err != nil || storedSol.Rev != 1 || storedSol.Tag != "Before retry tag" {
		t.Fatalf("solution changed on pre-commit read failure: %#v err=%+v", storedSol, err)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "solution.update"); len(got) != 0 {
		t.Errorf("solution update audited after pre-commit failure: %#v", got)
	}
	h.solSvc.Solutions = origSolSolutions
	rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+sol1ID, h.memberA, solPatchBody, writeHeaders(solPatchKey, "1"))
	firstSolBody := decodeSuccess(t, rec, http.StatusOK)
	firstSol := requirementData(t, firstSolBody)
	if firstSol["tag"] != "After retry tag" || firstSol["rev"] != float64(2) {
		t.Errorf("retried solution patch = %#v", firstSol)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/solutions/"+sol1ID, h.memberA, solPatchBody, writeHeaders(solPatchKey, "1"))
	replaySol := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if !reflect.DeepEqual(firstSol, replaySol) {
		t.Errorf("solution patch replay changed response: %#v vs %#v", firstSol, replaySol)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "solution.update"); len(got) != 1 {
		t.Errorf("solution update success audits = %#v", got)
	}

	// Solution archive: story reference list read fails before archive; retry
	// archives the unreferenced draft once.
	rec = h.createSolution(t, h.memberA, map[string]any{
		"scope": scope, "epic": solEpicID, "type": "tech", "no": "v1",
		"tag": "Draft to archive", "reason": "Archive draft",
	})
	sol2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	sol2ID := sol2["id"].(string)
	origSolStories := h.solSvc.Stories
	archiveStoryProbe := &failingStoryStore{StoryStore: origSolStories}
	archiveStoryProbe.failList.Store(true)
	h.solSvc.Stories = archiveStoryProbe
	h.audit.Reset()
	solArchiveKey := h.nextKey("sol-archive-read-fail")
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+sol2ID, h.adminA, "", writeHeaders(solArchiveKey, "1"))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	storedSol, err = h.solStore.GetByID(context.Background(), sol2ID)
	if err != nil || storedSol.Rev != 1 || storedSol.ArchivedAt != nil {
		t.Fatalf("solution archived on pre-commit read failure: %#v err=%+v", storedSol, err)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "solution.archive"); len(got) != 0 {
		t.Errorf("solution archive audited after pre-commit failure: %#v", got)
	}
	h.solSvc.Stories = origSolStories
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+sol2ID, h.adminA, "", writeHeaders(solArchiveKey, "1"))
	firstArchiveSol := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if firstArchiveSol["state"] != "archived" || firstArchiveSol["rev"] != float64(2) {
		t.Errorf("retried solution archive = %#v", firstArchiveSol)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+sol2ID, h.adminA, "", writeHeaders(solArchiveKey, "1"))
	replayArchiveSol := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if !reflect.DeepEqual(firstArchiveSol, replayArchiveSol) {
		t.Errorf("solution archive replay changed response: %#v vs %#v", firstArchiveSol, replayArchiveSol)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "solution.archive"); len(got) != 1 {
		t.Errorf("solution archive success audits = %#v", got)
	}

	// Activation: once the write commits, no solution/story list read is made;
	// a failing post-write list probe still returns 200, audits once, and replays.
	activateProbe := &failingSolutionStore{SolutionStore: origSolSolutions}
	activateProbe.failAfterWrite.Store(true)
	activateStoryProbe := &failingStoryStore{StoryStore: origSolStories, failAfterWrite: true, probe: activateProbe}
	h.solSvc.Solutions = activateProbe
	h.solSvc.Stories = activateStoryProbe
	h.audit.Reset()
	activateKey := h.nextKey("activate-post-write-probe")
	activateBody := jsonBody(map[string]any{"reason": "Activate without post-commit reads"})
	rec = h.do(http.MethodPost, APIPrefix+"/solutions/"+sol1ID+"/activate", h.memberA, activateBody, writeHeaders(activateKey, "2"))
	firstActivate := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if firstActivate["active"] != true || firstActivate["rev"] != float64(3) || firstActivate["stale"] != false {
		t.Errorf("activated solution = %#v", firstActivate)
	}
	if activateProbe.postWriteList.Load() || activateStoryProbe.postWriteList.Load() {
		t.Errorf("activation performed post-commit store list reads")
	}
	if activateProbe.activateCalls.Load() != 1 {
		t.Errorf("activation store calls = %d, want 1", activateProbe.activateCalls.Load())
	}
	rec = h.do(http.MethodPost, APIPrefix+"/solutions/"+sol1ID+"/activate", h.memberA, activateBody, writeHeaders(activateKey, "2"))
	replayActivate := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if !reflect.DeepEqual(firstActivate, replayActivate) {
		t.Errorf("activation replay changed response: %#v vs %#v", firstActivate, replayActivate)
	}
	if activateProbe.activateCalls.Load() != 1 {
		t.Errorf("replayed activation called store again: %d", activateProbe.activateCalls.Load())
	}
	successAudits := reworkSuccessAudits(h.audit.Records(), "solution.activate")
	if len(successAudits) != 1 || successAudits[0].TargetID != sol1ID {
		t.Errorf("solution activation success audits = %#v", successAudits)
	}
	h.solSvc.Solutions = origSolSolutions
	h.solSvc.Stories = origSolStories
}

func TestEpicSolutionReadFailuresFailClosed(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementBaseline(t, scope, "Fail closed requirement", "confirmed", false)
	postEpic := func() *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
			"scope": scope, "title": "Fail closed epic", "baseline": baselineID,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("fail-closed-epic")})
	}
	epicCount := func() int {
		t.Helper()
		items := listItems(t, h.listEnvelope(t, h.adminA, "/epics?"+h.scopeQuery(scope)+"&include_archived=true", nil))
		return len(items)
	}

	origBaselines := h.epicSvc.Baselines
	baseFail := &failingBaselineStore{BaselineStore: origBaselines}
	baseFail.fail.Store(true)
	h.epicSvc.Baselines = baseFail
	assertError(t, postEpic(), http.StatusInternalServerError, CodeInternal)
	if count := epicCount(); count != 0 {
		t.Errorf("baseline read failure created %d epics", count)
	}
	h.epicSvc.Baselines = origBaselines

	origRequirements := h.epicSvc.Requirements
	reqFail := &failingRequirementStore{RequirementStore: origRequirements}
	reqFail.fail.Store(true)
	h.epicSvc.Requirements = reqFail
	assertError(t, postEpic(), http.StatusInternalServerError, CodeInternal)
	if count := epicCount(); count != 0 {
		t.Errorf("requirement read failure created %d epics", count)
	}
	h.epicSvc.Requirements = origRequirements

	epic := requirementData(t, decodeSuccess(t, postEpic(), http.StatusCreated))
	epicID := epic["id"].(string)
	fileID := h.seedAttachment(t, scope, reqID, "fail-closed.pdf", "application/pdf", 2048)
	origAttachments := h.solSvc.Attachments
	attFail := &failingAttachmentStore{AttachmentStore: origAttachments}
	attFail.fail.Store(true)
	h.solSvc.Attachments = attFail
	rec := h.createSolution(t, h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v1",
		"tag": "Fail closed solution", "reason": "Attachment read fails", "file": fileID,
	})
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	records, listErr := h.solStore.List(context.Background(), h.tenantA, Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, SolutionFilter{EpicID: epicID, IncludeArchive: true})
	if listErr != nil || len(records) != 0 {
		t.Errorf("attachment read failure created %d solutions err=%+v", len(records), listErr)
	}
	h.solSvc.Attachments = origAttachments
}

func TestEpicSolutionOwnerContract(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementBaseline(t, scope, "Owner contract", "confirmed", false)
	post := func(extra map[string]any) *httptest.ResponseRecorder {
		payload := map[string]any{"scope": scope, "title": "Owner contract epic", "baseline": baselineID}
		for k, v := range extra {
			payload[k] = v
		}
		return h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(payload), map[string]string{HeaderIdempotencyKey: h.nextKey("owner-post")})
	}

	// Reject identity objects, noncanonical UUIDs, and non-strings.
	for _, badOwner := range []any{
		map[string]any{"type": "user", "id": h.memberA},
		"AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA",
		"not-a-uuid",
		float64(12),
	} {
		rec := post(map[string]any{"owner": badOwner})
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "owner" {
			t.Errorf("bad owner %#v field = %q", badOwner, e.Field)
		}
	}
	// Create without owner yields empty owner fields.
	rec := post(nil)
	unowned := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if value, ok := unowned["owner"]; !ok || value != nil {
		t.Errorf("omitted create owner = %#v present=%v", unowned["owner"], ok)
	}
	if value, ok := unowned["owner_id"]; !ok || value != nil {
		t.Errorf("omitted create owner_id = %#v present=%v", unowned["owner_id"], ok)
	}
	// Canonical UUID string is accepted and returned identically.
	rec = post(map[string]any{"owner": h.memberA})
	owned := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	ownedID := owned["id"].(string)
	if owned["owner"] != h.memberA || owned["owner_id"] != h.memberA {
		t.Errorf("canonical create owner = %#v / %#v", owned["owner"], owned["owner_id"])
	}
	if ownerStr, ok := owned["owner"].(string); !ok || ownerStr != h.memberA {
		t.Errorf("create owner type = %T value=%#v", owned["owner"], owned["owner"])
	}

	// Patch omitted owner retains it.
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+ownedID, h.memberA, jsonBody(map[string]any{"progress": 40}), writeHeaders(h.nextKey("owner-patch-progress"), "1"))
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["owner"] != h.memberA || patched["owner_id"] != h.memberA || patched["progress"] != float64(40) {
		t.Errorf("retained owner patch = %#v", patched)
	}
	// Wrong owner object on patch is rejected without mutation.
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+ownedID, h.memberA, jsonBody(map[string]any{"owner": map[string]any{"type": "user", "id": h.memberA}}), writeHeaders(h.nextKey("owner-patch-object"), "2"))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" {
		t.Errorf("patch object owner field = %q", e.Field)
	}
	stored, err := h.epicStore.GetByID(context.Background(), ownedID)
	if err != nil || stored.Rev != 2 || stored.OwnerID != h.memberA {
		t.Errorf("epic changed after invalid owner patch = %#v err=%+v", stored, err)
	}
	// Patch null clears owner and returns null for both fields.
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+ownedID, h.memberA, jsonBody(map[string]any{"owner": nil}), writeHeaders(h.nextKey("owner-patch-null"), "2"))
	cleared := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if value, ok := cleared["owner"]; !ok || value != nil {
		t.Errorf("cleared owner = %#v present=%v", cleared["owner"], ok)
	}
	if value, ok := cleared["owner_id"]; !ok || value != nil {
		t.Errorf("cleared owner_id = %#v present=%v", cleared["owner_id"], ok)
	}
	if cleared["rev"] != float64(3) {
		t.Errorf("cleared owner rev = %#v", cleared["rev"])
	}
	// Noncanonical UUID on patch is rejected without mutation.
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+ownedID, h.memberA, jsonBody(map[string]any{"owner": "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"}), writeHeaders(h.nextKey("owner-patch-upper"), "3"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" {
		t.Errorf("patch upper owner field = %q", e.Field)
	}
	stored, err = h.epicStore.GetByID(context.Background(), ownedID)
	if err != nil || stored.Rev != 3 || stored.OwnerID != "" {
		t.Errorf("epic changed after upper owner patch = %#v err=%+v", stored, err)
	}
}

func newContractReplayHarness(t *testing.T) *epicHarness {
	t.Helper()
	const (
		tenant    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		workspace = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		project   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		owner     = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		follower  = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	)
	base := newTemplateHarness(t)
	base.dir.AddTenant(TenantRecord{ID: tenant})
	base.dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: owner, Role: "member"})
	base.dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: follower, Role: "member"})
	base.dir.AddUserEpoch(owner, 1)
	base.dir.AddUserEpoch(follower, 1)
	base.dir.AddWorkspace(WorkspaceRecord{ID: workspace, TenantID: tenant})
	base.dir.AddWorkspaceMember(workspace, owner, "member")
	base.dir.AddWorkspaceMember(workspace, follower, "member")
	base.dir.AddProject(ProjectRecord{ID: project, WorkspaceID: workspace, TenantID: tenant, Visibility: "members", LeadUserID: base.leadA})
	base.dir.AddProjectMember(project, owner)
	base.dir.AddProjectMember(project, follower)

	h := &epicHarness{
		reqHarness: &reqHarness{
			templateHarness: base,
			reqStore:        NewMemoryRequirementStore(),
			noteStore:       NewMemoryNoteStore(),
			attStore:        NewMemoryAttachmentStore(),
			revStore:        NewMemoryReviewStore(),
		},
		baseStore:  NewMemoryBaselineStore(nil, NewMemoryEventStore()),
		epicStore:  NewMemoryEpicStore(),
		solStore:   NewMemorySolutionStore(),
		storyStore: NewMemoryStoryStore(),
	}
	h.epicStore.SetChildren(h.solStore, h.storyStore)
	h.solStore.SetStories(h.storyStore)
	h.epicSvc = RegisterEpicRoutes(base.rt, EpicDeps{
		Epics: h.epicStore, Baselines: h.baseStore, Requirements: h.reqStore,
		Solutions: h.solStore, Stories: h.storyStore,
	})
	h.solSvc = RegisterSolutionRoutes(base.rt, SolutionDeps{
		Solutions: h.solStore, Epics: h.epicStore, Attachments: h.attStore, Stories: h.storyStore,
	})
	h.storySvc = RegisterStoryQueryRoutes(base.rt, StoryQueryDeps{Stories: h.storyStore, Solutions: h.solStore})
	now := time.Date(2026, 12, 27, 12, 0, 1, 0, time.UTC)
	h.epicSvc.Now = func() time.Time { return now }
	h.solSvc.Now = func() time.Time { return now }
	h.storySvc.Now = func() time.Time { return now }
	return h
}

func TestContractEpicCreateRequestExampleReplay(t *testing.T) {
	h := newContractReplayHarness(t)
	const (
		tenantID      = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		workspaceID   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		projectID     = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
		requirementID = "11111111-1111-4111-8111-111111111111"
		baselineID    = "12121212-1212-4121-8121-121212121212"
		ownerID       = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
		followerID    = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	)
	scope := Scope{Kind: ScopeKindProject, TenantID: tenantID, WorkspaceID: workspaceID, ProjectID: projectID}
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	h.reqStore.mu.Lock()
	h.reqStore.records[requirementID] = RequirementRecord{
		ID: requirementID, Scope: scope, Type: "requirement", Title: "Audit export requirement",
		State: "baseline_confirmed", Rev: 2, CreatedBy: ownerID, UpdatedBy: ownerID, CreatedAt: now, UpdatedAt: now,
	}
	h.reqStore.mu.Unlock()
	h.baseStore.mu.Lock()
	h.baseStore.records[baselineID] = BaselineRecord{
		ID: baselineID, Scope: scope, RequirementID: requirementID, No: 1, State: "confirmed",
		Title: "Audit export requirement baseline", Snapshot: map[string]any{"title": "Audit export requirement baseline"},
		Rev: 2, CreatedBy: ownerID, UpdatedBy: ownerID, CreatedAt: now, UpdatedAt: now,
	}
	h.baseStore.mu.Unlock()

	doc := readContract(t)
	marker := "Epic create request:"
	idx := strings.Index(doc, marker)
	if idx < 0 {
		t.Fatal("contract missing Epic create request example")
	}
	match := jsonFence.FindStringSubmatch(doc[idx+len(marker):])
	if match == nil {
		t.Fatal("contract Epic create request example is not a JSON fence")
	}
	payloadText := strings.TrimSpace(match[1])
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
		t.Fatalf("parse contract example: %v", err)
	}
	if got, ok := payload["owner"].(string); !ok || got != ownerID {
		t.Fatalf("contract example owner = %#v, want canonical UUID string %q", payload["owner"], ownerID)
	}

	h.audit.Reset()
	key := h.nextKey("contract-replay")
	rec := h.do(http.MethodPost, APIPrefix+"/epics", ownerID, payloadText, map[string]string{HeaderIdempotencyKey: key})
	body := decodeSuccess(t, rec, http.StatusCreated)
	data := requirementData(t, body)
	if data["title"] != "Audit export epic" || data["state"] != "draft" || data["rev"] != float64(1) {
		t.Errorf("replayed contract epic = %#v", data)
	}
	if data["baseline_id"] != baselineID || data["baseline"] != baselineID || data["requirement_id"] != requirementID {
		t.Errorf("replayed contract refs = %#v", data)
	}
	if data["requirement_title"] != "Audit export requirement" {
		t.Errorf("replayed contract requirement_title = %#v", data["requirement_title"])
	}
	ownerValue, ok := data["owner"].(string)
	if !ok || ownerValue != ownerID || data["owner_id"] != ownerID {
		t.Errorf("replayed contract owner = %#v owner_id=%#v", data["owner"], data["owner_id"])
	}
	if data["progress"] != float64(10) {
		t.Errorf("replayed contract progress = %#v", data["progress"])
	}
	if followers := reworkStringSet(t, data["followers"]); len(followers) != 1 || !followers[followerID] {
		t.Errorf("replayed contract followers = %#v", data["followers"])
	}
	if actions := templateActions(t, body); fmt.Sprint(actions) != "[update]" {
		t.Errorf("replayed contract actions = %v", actions)
	}
	epicID := data["id"].(string)
	if !ValidUUID(epicID) {
		t.Errorf("replayed contract epic id = %q", epicID)
	}
	audits := h.audit.Records()
	creates := reworkSuccessAudits(audits, "epic.create")
	if len(creates) != 1 || creates[0].TargetID != epicID || creates[0].ActorID != ownerID || creates[0].RequestID != body["trace_id"] {
		t.Errorf("replayed contract creation audits = %#v", audits)
	}

	// Replaying the same key and body returns the stored response without
	// creating another epic or another success audit.
	rec = h.do(http.MethodPost, APIPrefix+"/epics", ownerID, payloadText, map[string]string{HeaderIdempotencyKey: key})
	replayBody := decodeSuccess(t, rec, http.StatusCreated)
	replayData := requirementData(t, replayBody)
	if !reflect.DeepEqual(data, replayData) {
		t.Errorf("contract replay changed response: %#v vs %#v", data, replayData)
	}
	items := listItems(t, h.listEnvelope(t, ownerID, "/epics?"+h.scopeQuery(scope), nil))
	if len(items) != 1 || items[0]["id"] != epicID {
		t.Errorf("contract replay epics = %#v", items)
	}
	if got := reworkSuccessAudits(h.audit.Records(), "epic.create"); len(got) != 1 {
		t.Errorf("contract replay success audits = %#v", got)
	}

	// The same contract example with an owner object is rejected as a field error.
	badPayload := strings.Replace(payloadText, `"owner": "`+ownerID+`"`, `"owner": {"type": "user", "id": "`+ownerID+`"}`, 1)
	if badPayload == payloadText {
		t.Fatal("failed to construct owner object payload from contract example")
	}
	rec = h.do(http.MethodPost, APIPrefix+"/epics", ownerID, badPayload, map[string]string{HeaderIdempotencyKey: h.nextKey("contract-object-owner")})
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" {
		t.Errorf("contract object owner field = %q", e.Field)
	}
	if items := listItems(t, h.listEnvelope(t, ownerID, "/epics?"+h.scopeQuery(scope), nil)); len(items) != 1 {
		t.Errorf("object owner request created epics: %#v", items)
	}
}

func TestMemoryArchiveStoreGuards(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementBaseline(t, scope, "Store guards", "confirmed", false)
	epic := requirementData(t, h.createEpic(t, h.memberA, baselineID, map[string]any{"title": "Store guard epic"}))
	epicID := epic["id"].(string)
	now := time.Date(2026, 12, 27, 13, 30, 0, 0, time.UTC)
	ctx := context.Background()
	createSol := func(no string) SolutionRecord {
		t.Helper()
		rec, err := h.solStore.Create(ctx, SolutionRecord{
			Scope: scope, EpicID: epicID, Type: "product", No: no, Tag: "Tag " + no, Reason: "Reason " + no,
		}, h.memberA, now)
		if err != nil {
			t.Fatalf("create solution %s: %+v", no, err)
		}
		return rec
	}
	v1 := createSol("v1")
	storyID := h.seedStory(t, scope, epicID, "Referenced draft story", []string{v1.ID})

	// Direct store archive rejects a draft referenced by an unarchived story.
	if _, err := h.solStore.Archive(ctx, h.tenantA, v1.ID, 1, h.adminA, now); err == nil || err.Code != CodeInvalidEdge {
		t.Errorf("referenced draft archive error = %+v, want INVALID_EDGE", err)
	}
	stored, err := h.solStore.GetByID(ctx, v1.ID)
	if err != nil || stored.Rev != 1 || stored.ArchivedAt != nil || stored.Active {
		t.Errorf("referenced draft changed after direct archive rejection = %#v err=%+v", stored, err)
	}

	// Direct store archive rejects an active version (and a version that was
	// activated before becoming inactive), preserving active/rev state.
	v2 := createSol("v2")
	activeResult, actErr := h.solStore.Activate(ctx, SolutionActivateInput{
		TenantID: h.tenantA, SolutionID: v2.ID, ExpectedRev: 1, Reason: "Make active", ActorID: h.memberA, Now: now,
	})
	if actErr != nil || !activeResult.Solution.Active || activeResult.Solution.Rev != 2 {
		t.Fatalf("direct activate v2 = %#v err=%+v", activeResult, actErr)
	}
	if _, err := h.solStore.Archive(ctx, h.tenantA, v2.ID, 2, h.adminA, now); err == nil || err.Code != CodeInvalidEdge {
		t.Errorf("active archive error = %+v, want INVALID_EDGE", err)
	}
	stored, err = h.solStore.GetByID(ctx, v2.ID)
	if err != nil || stored.Rev != 2 || !stored.Active || stored.ArchivedAt != nil {
		t.Errorf("active version changed after direct archive rejection = %#v err=%+v", stored, err)
	}
	v3 := createSol("v3")
	if _, err := h.solStore.Activate(ctx, SolutionActivateInput{
		TenantID: h.tenantA, SolutionID: v3.ID, ExpectedRev: 1, Reason: "Activate v3", ActorID: h.memberA, Now: now,
	}); err != nil {
		t.Fatalf("direct activate v3: %+v", err)
	}
	// v2 is now inactive but retains activation metadata.
	stored, err = h.solStore.GetByID(ctx, v2.ID)
	if err != nil || stored.Active || stored.ActivatedAt == nil || stored.Rev != 3 {
		t.Fatalf("deactivated v2 = %#v err=%+v", stored, err)
	}
	if _, err := h.solStore.Archive(ctx, h.tenantA, v2.ID, 3, h.adminA, now); err == nil || err.Code != CodeInvalidEdge {
		t.Errorf("previously activated archive error = %+v, want INVALID_EDGE", err)
	}
	stored, err = h.solStore.GetByID(ctx, v2.ID)
	if err != nil || stored.Rev != 3 || stored.Active || stored.ArchivedAt != nil {
		t.Errorf("previously activated version changed after direct archive rejection = %#v err=%+v", stored, err)
	}

	// An unreferenced unactivated draft archives successfully.
	v4 := createSol("v4")
	archived, archiveErr := h.solStore.Archive(ctx, h.tenantA, v4.ID, 1, h.adminA, now)
	if archiveErr != nil || archived.Rev != 2 || archived.ArchivedAt == nil || archived.Active {
		t.Errorf("direct draft archive = %#v err=%+v", archived, archiveErr)
	}

	// Direct epic archive rejects an epic with any unarchived child and leaves
	// the epic and children unchanged.
	if _, err := h.epicStore.Archive(ctx, h.tenantA, epicID, 1, h.adminA, now); err == nil || err.Code != CodeInvalidEdge {
		t.Errorf("epic with children archive error = %+v, want INVALID_EDGE", err)
	}
	storedEpic, err := h.epicStore.GetByID(ctx, epicID)
	if err != nil || storedEpic.Rev != 1 || storedEpic.ArchivedAt != nil {
		t.Errorf("epic changed after direct archive rejection = %#v err=%+v", storedEpic, err)
	}
	storedStory, err := h.storyStore.GetByID(ctx, storyID)
	if err != nil || storedStory.ArchivedAt != nil {
		t.Errorf("story changed after direct epic archive rejection = %#v err=%+v", storedStory, err)
	}

	// An empty epic still archives directly.
	emptyEpic, err := h.epicStore.Create(ctx, EpicRecord{
		Scope: scope, Title: "Empty epic", State: EpicStateDraft, BaselineID: baselineID, RequirementID: reqID,
		Followers: []string{},
	}, h.memberA, now)
	if err != nil {
		t.Fatalf("create empty epic: %+v", err)
	}
	archivedEpic, archiveErr := h.epicStore.Archive(ctx, h.tenantA, emptyEpic.ID, 1, h.adminA, now)
	if archiveErr != nil || archivedEpic.Rev != 2 || archivedEpic.ArchivedAt == nil {
		t.Errorf("direct empty epic archive = %#v err=%+v", archivedEpic, archiveErr)
	}
}

func TestEpicSolutionWriteAuditEvents(t *testing.T) {
	h := newEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementBaseline(t, scope, "Audit event requirement", "confirmed", false)
	fileID := h.seedAttachment(t, scope, reqID, "audit-event.pdf", "application/pdf", 2048)
	h.audit.Reset()

	assertSuccessAudit := func(label, action, targetType, targetID string, traceID string, metadata map[string]any) AuditRecord {
		t.Helper()
		records := reworkSuccessAudits(h.audit.Records(), action)
		var found *AuditRecord
		for i := range records {
			if records[i].TargetID == targetID {
				rec := records[i]
				found = &rec
				break
			}
		}
		if found == nil {
			t.Fatalf("%s missing success audit %s/%s; records=%#v", label, action, targetID, h.audit.Records())
		}
		rec := *found
		if rec.Category != AuditCategoryCollab || rec.ActorType != "user" || rec.ActorID != h.memberA && rec.ActorID != h.adminA {
			t.Errorf("%s audit identity = %#v", label, rec)
		}
		if rec.TenantID != scope.TenantID || rec.WorkspaceID != scope.WorkspaceID || rec.ProjectID != scope.ProjectID {
			t.Errorf("%s audit scope = %#v", label, rec)
		}
		if rec.TargetType != targetType || rec.TargetID != targetID {
			t.Errorf("%s audit target = %#v", label, rec)
		}
		if traceID != "" && rec.RequestID != traceID {
			t.Errorf("%s audit request_id = %q, want trace %q", label, rec.RequestID, traceID)
		}
		for key, want := range metadata {
			got, ok := rec.Metadata[key]
			if !ok || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("%s audit metadata[%s] = %#v (present=%v), want %#v; full=%#v", label, key, got, ok, want, rec.Metadata)
			}
		}
		return rec
	}

	// Epic create audit.
	epicRec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "Audited epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("audit-epic")})
	epicBody := decodeSuccess(t, epicRec, http.StatusCreated)
	epic := requirementData(t, epicBody)
	epicID := epic["id"].(string)
	createEpicAudit := assertSuccessAudit("epic create", "epic.create", "epic", epicID, epicBody["trace_id"].(string), map[string]any{
		"baseline_id": baselineID, "requirement_id": reqID,
	})
	if createEpicAudit.ActorID != h.memberA {
		t.Errorf("epic create audit actor = %q", createEpicAudit.ActorID)
	}

	// Epic update audit records changed fields and actor.
	patchEpicRec := h.do(http.MethodPatch, APIPrefix+"/epics/"+epicID, h.memberA, jsonBody(map[string]any{"title": "Audited epic renamed", "progress": 30}), writeHeaders(h.nextKey("audit-epic-patch"), "1"))
	patchEpicBody := decodeSuccess(t, patchEpicRec, http.StatusOK)
	updateEpicAudit := assertSuccessAudit("epic update", "epic.update", "epic", epicID, patchEpicBody["trace_id"].(string), nil)
	if fields := reworkMetadataStrings(updateEpicAudit.Metadata["fields"]); !fields["title"] || !fields["progress"] || len(fields) != 2 {
		t.Errorf("epic update audit fields = %#v", updateEpicAudit.Metadata["fields"])
	}
	if updateEpicAudit.ActorID != h.memberA {
		t.Errorf("epic update audit actor = %q", updateEpicAudit.ActorID)
	}

	// Epic archive audit (separate empty epic archived by admin).
	emptyEpicRec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "Audited empty epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("audit-empty-epic")})
	emptyEpic := requirementData(t, decodeSuccess(t, emptyEpicRec, http.StatusCreated))
	emptyEpicID := emptyEpic["id"].(string)
	archiveEpicRec := h.do(http.MethodDelete, APIPrefix+"/epics/"+emptyEpicID, h.adminA, "", writeHeaders(h.nextKey("audit-epic-archive"), "1"))
	archiveEpicBody := decodeSuccess(t, archiveEpicRec, http.StatusOK)
	archiveEpicAudit := assertSuccessAudit("epic archive", "epic.archive", "epic", emptyEpicID, archiveEpicBody["trace_id"].(string), nil)
	if archiveEpicAudit.ActorID != h.adminA {
		t.Errorf("epic archive audit actor = %q", archiveEpicAudit.ActorID)
	}

	// Solution create audit.
	solCreateRec := h.createSolution(t, h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v1",
		"tag": "Audited v1", "reason": "Audited creation", "file": fileID,
	})
	solCreateBody := decodeSuccess(t, solCreateRec, http.StatusCreated)
	sol1 := requirementData(t, solCreateBody)
	sol1ID := sol1["id"].(string)
	createSolAudit := assertSuccessAudit("solution create", "solution.create", "solution", sol1ID, solCreateBody["trace_id"].(string), nil)
	if createSolAudit.Metadata["epic_id"] != epicID || createSolAudit.Metadata["type"] != "product" || createSolAudit.Metadata["no"] != "v1" {
		t.Errorf("solution create audit metadata = %#v", createSolAudit.Metadata)
	}
	if createSolAudit.ActorID != h.memberA {
		t.Errorf("solution create audit actor = %q", createSolAudit.ActorID)
	}

	// Solution update audit.
	patchSolRec := h.do(http.MethodPatch, APIPrefix+"/solutions/"+sol1ID, h.memberA, jsonBody(map[string]any{"tag": "Audited v1 renamed"}), writeHeaders(h.nextKey("audit-sol-patch"), "1"))
	patchSolBody := decodeSuccess(t, patchSolRec, http.StatusOK)
	updateSolAudit := assertSuccessAudit("solution update", "solution.update", "solution", sol1ID, patchSolBody["trace_id"].(string), nil)
	if fields := reworkMetadataStrings(updateSolAudit.Metadata["fields"]); !fields["tag"] || len(fields) != 1 {
		t.Errorf("solution update audit fields = %#v", updateSolAudit.Metadata["fields"])
	}
	if updateSolAudit.ActorID != h.memberA {
		t.Errorf("solution update audit actor = %q", updateSolAudit.ActorID)
	}

	// Solution activation audit records deactivated siblings.
	act1Rec := h.do(http.MethodPost, APIPrefix+"/solutions/"+sol1ID+"/activate", h.memberA, jsonBody(map[string]any{"reason": "Activate audited v1"}), writeHeaders(h.nextKey("audit-act1"), "2"))
	act1Body := decodeSuccess(t, act1Rec, http.StatusOK)
	act1Audit := assertSuccessAudit("solution activate v1", "solution.activate", "solution", sol1ID, act1Body["trace_id"].(string), nil)
	if act1Audit.Metadata["epic_id"] != epicID || act1Audit.Metadata["type"] != "product" || fmt.Sprint(act1Audit.Metadata["deactivated_count"]) != "0" {
		t.Errorf("solution activate v1 audit metadata = %#v", act1Audit.Metadata)
	}
	if ids := reworkMetadataStrings(act1Audit.Metadata["deactivated_ids"]); len(ids) != 0 {
		t.Errorf("solution activate v1 deactivated_ids = %#v", act1Audit.Metadata["deactivated_ids"])
	}
	sol2Rec := h.createSolution(t, h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v2",
		"tag": "Audited v2", "reason": "Audited second version",
	})
	sol2ID := requirementData(t, decodeSuccess(t, sol2Rec, http.StatusCreated))["id"].(string)
	act2Rec := h.do(http.MethodPost, APIPrefix+"/solutions/"+sol2ID+"/activate", h.memberA, jsonBody(map[string]any{"reason": "Activate audited v2"}), writeHeaders(h.nextKey("audit-act2"), "1"))
	act2Body := decodeSuccess(t, act2Rec, http.StatusOK)
	act2Audit := assertSuccessAudit("solution activate v2", "solution.activate", "solution", sol2ID, act2Body["trace_id"].(string), nil)
	if fmt.Sprint(act2Audit.Metadata["deactivated_count"]) != "1" {
		t.Errorf("solution activate v2 deactivated_count = %#v", act2Audit.Metadata["deactivated_count"])
	}
	if ids := reworkMetadataStrings(act2Audit.Metadata["deactivated_ids"]); len(ids) != 1 || !ids[sol1ID] {
		t.Errorf("solution activate v2 deactivated_ids = %#v", act2Audit.Metadata["deactivated_ids"])
	}
	if act2Audit.ActorID != h.memberA {
		t.Errorf("solution activate v2 audit actor = %q", act2Audit.ActorID)
	}

	// Solution archive audit for an unreferenced draft.
	sol3Rec := h.createSolution(t, h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "tech", "no": "v1",
		"tag": "Audited draft", "reason": "Audited archive draft",
	})
	sol3ID := requirementData(t, decodeSuccess(t, sol3Rec, http.StatusCreated))["id"].(string)
	archiveSolRec := h.do(http.MethodDelete, APIPrefix+"/solutions/"+sol3ID, h.adminA, "", writeHeaders(h.nextKey("audit-sol-archive"), "1"))
	archiveSolBody := decodeSuccess(t, archiveSolRec, http.StatusOK)
	archiveSolAudit := assertSuccessAudit("solution archive", "solution.archive", "solution", sol3ID, archiveSolBody["trace_id"].(string), nil)
	if archiveSolAudit.ActorID != h.adminA {
		t.Errorf("solution archive audit actor = %q", archiveSolAudit.ActorID)
	}
}
