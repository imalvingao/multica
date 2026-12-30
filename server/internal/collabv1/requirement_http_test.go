package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type reqHarness struct {
	*templateHarness
	reqStore      *MemoryRequirementStore
	noteStore     *MemoryNoteStore
	attStore      *MemoryAttachmentStore
	revStore      *MemoryReviewStore
	handoverStore *MemoryHandoverStore
	handoverSvc   *HandoverService
	reqSvc        *RequirementService
	events        *MemoryRequirementEventAppender
}

type failCreateNoteStore struct {
	NoteStore
	fail bool
}

func (s *failCreateNoteStore) Create(ctx context.Context, rec NoteRecord, actor string, now time.Time) (NoteRecord, *Error) {
	if s.fail {
		return NoteRecord{}, ErrInternal()
	}
	return s.NoteStore.Create(ctx, rec, actor, now)
}

type templateGetOverride struct {
	TemplateStore
	get func(ctx context.Context, id string) (TemplateRecord, *Error)
}

func (s templateGetOverride) GetByID(ctx context.Context, id string) (TemplateRecord, *Error) {
	if s.get != nil {
		return s.get(ctx, id)
	}
	return s.TemplateStore.GetByID(ctx, id)
}

func newReqHarness(t *testing.T) *reqHarness {
	t.Helper()
	h := &reqHarness{
		templateHarness: newTemplateHarness(t),
		reqStore:        NewMemoryRequirementStore(),
		noteStore:       NewMemoryNoteStore(),
		attStore:        NewMemoryAttachmentStore(),
		revStore:        NewMemoryReviewStore(),
		events:          NewMemoryRequirementEventAppender(),
	}
	h.handoverStore = NewMemoryHandoverStore(h.reqStore, h.noteStore)
	h.handoverSvc = RegisterHandoverRoutes(h.rt, HandoverDeps{
		Handovers:    h.handoverStore,
		Requirements: h.reqStore,
		Templates:    h.store,
		Notes:        h.noteStore,
		Events:       h.events,
	})
	h.reqSvc = RegisterRequirementRoutes(h.rt, RequirementDeps{
		Requirements: h.reqStore,
		Templates:    h.store,
		Notes:        h.noteStore,
		Attachments:  h.attStore,
		Reviews:      h.revStore,
		Handover:     h.handoverSvc,
		Events:       h.events,
	})
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	tick := 0
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	h.reqSvc.Now = clock
	h.handoverSvc.Now = clock
	return h
}

func (h *reqHarness) createActiveConfig(t *testing.T, user string, scope Scope, typ, name string, cfg TemplateConfig) map[string]any {
	t.Helper()
	created := h.templateHarness.createViaHTTP(t, user, scope, typ, name, cfg)
	id, _ := created["id"].(string)
	rev, _ := created["rev"].(float64)
	active := h.templateHarness.activateViaHTTP(t, user, id, int64(rev))
	if active["state"] != TemplateVersionActive {
		t.Fatalf("activated template state = %v", active["state"])
	}
	return active
}

func requirementData(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("response data is not an object: %#v", body)
	}
	return data
}

func listItems(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, ok := body["items"].([]any)
	if !ok {
		t.Fatalf("items is not an array: %#v", body["items"])
	}
	out := make([]map[string]any, 0, len(raw))
	for i, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("items[%d] is not an object: %#v", i, item)
		}
		out = append(out, m)
	}
	return out
}

func itemTitles(items []map[string]any) string {
	titles := make([]string, 0, len(items))
	for _, item := range items {
		title, _ := item["title"].(string)
		titles = append(titles, title)
	}
	return strings.Join(titles, ",")
}

func itemIDs(items []map[string]any) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		id, _ := item["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func requirementWorkflowConfig() TemplateConfig {
	return TemplateConfig{
		Fields: []FieldDef{},
		States: []StateDef{
			{
				Code: "draft", Name: "Draft", Initial: true,
				EditableFields: []string{"title", "goal", "owner", "priority", "scope", "expected_at"},
				VisibleFields:  []string{"title", "goal", "owner", "priority", "scope", "expected_at"},
			},
			{
				Code: "reviewing", Name: "Reviewing",
				EditableFields: []string{"title", "scope"},
				VisibleFields:  []string{"title", "goal", "scope", "expected_at"},
			},
			{
				Code: "approved", Name: "Approved",
				EditableFields: []string{"title"},
				VisibleFields:  []string{"title", "scope", "priority"},
			},
			{
				Code: "baselined", Name: "Baselined", BaselineConfirmed: true,
				EditableFields: []string{"title"},
				VisibleFields:  []string{"title"},
			},
			{
				Code: "closed", Name: "Closed", Terminal: true,
				EditableFields: []string{},
				VisibleFields:  []string{"title"},
			},
		},
		Edges: []EdgeDef{
			{
				From: "draft", To: "reviewing", Label: "Start review",
				RequiredFields: []string{"owner", "goal"},
				Defaults:       map[string]any{"scope": "default scope"},
				EditableFields: []string{"title", "owner", "goal", "priority", "scope", "expected_at"},
			},
			{
				From: "draft", To: "baselined", Label: "Attempt baseline",
				RequiredFields: []string{},
				Defaults:       map[string]any{},
				EditableFields: []string{"title"},
			},
			{
				From: "reviewing", To: "approved", Label: "Approve",
				RequiredFields:  []string{"scope"},
				Defaults:        map[string]any{},
				EditableFields:  []string{"title", "scope"},
				CommentRequired: true,
			},
			{
				From: "reviewing", To: "draft", Label: "Return to draft",
				RequiredFields: []string{},
				Defaults:       map[string]any{},
				EditableFields: []string{"title", "goal"},
			},
			{
				From: "approved", To: "closed", Label: "Close",
				RequiredFields:   []string{"title"},
				Defaults:         map[string]any{},
				EditableFields:   []string{"title"},
				CommentRequired:  true,
				HandoverRequired: true,
				ReceiverScope:    &ReceiverScope{Kinds: []string{"user", "agent"}, Roles: []string{"owner"}},
			},
			{
				From: "baselined", To: "closed", Label: "Finish baseline",
				RequiredFields: []string{},
				Defaults:       map[string]any{},
				EditableFields: []string{"title"},
			},
		},
		Gates:       []GateDef{},
		Acceptances: []AcceptanceDef{},
	}
}

func requirementRolesFieldConfig() TemplateConfig {
	cfg := requirementWorkflowConfig()
	cfg.Fields = []FieldDef{{Key: "roles", Label: "Custom roles text", Type: "text"}}
	for i := range cfg.States {
		if cfg.States[i].Code == "draft" {
			cfg.States[i].EditableFields = append(cfg.States[i].EditableFields, "roles")
			cfg.States[i].VisibleFields = append(cfg.States[i].VisibleFields, "roles")
		}
	}
	cfg.States = append(cfg.States, StateDef{
		Code: "handover", Name: "Handover",
		EditableFields: []string{"title"},
		VisibleFields:  []string{"title"},
	})
	cfg.Edges = append(cfg.Edges,
		EdgeDef{
			From: "draft", To: "handover", Label: "Handover",
			RequiredFields:   []string{},
			Defaults:         map[string]any{},
			EditableFields:   []string{"title"},
			HandoverRequired: true,
			ReceiverScope:    &ReceiverScope{Kinds: []string{"user"}, Roles: []string{"owner"}},
		},
		EdgeDef{
			From: "handover", To: "closed", Label: "Finish handover",
			RequiredFields: []string{},
			Defaults:       map[string]any{},
			EditableFields: []string{"title"},
		},
	)
	return cfg
}

func requirementConfig(t *testing.T) TemplateConfig {
	t.Helper()
	cfg := validTemplateConfig(t)
	for i := range cfg.States {
		switch cfg.States[i].Code {
		case "draft":
			cfg.States[i].EditableFields = append(cfg.States[i].EditableFields, "owner", "priority")
			cfg.States[i].VisibleFields = append(cfg.States[i].VisibleFields, "owner", "priority")
		case "baselined":
			// Keep the ordinary transition path away from the baseline_confirmed
			// state; T-03a owns baseline confirmation.
			cfg.States[i].Code = "in_progress"
			cfg.States[i].Name = "In progress"
			cfg.States[i].BaselineConfirmed = false
			cfg.States[i].VisibleFields = append(cfg.States[i].VisibleFields, "tags")
		}
	}
	for i := range cfg.Edges {
		if cfg.Edges[i].From == "baselined" {
			cfg.Edges[i].From = "in_progress"
		}
		if cfg.Edges[i].To == "baselined" {
			cfg.Edges[i].To = "in_progress"
		}
	}
	cfg.States = append(cfg.States, StateDef{
		Code: "baseline_confirmed", Name: "Baseline confirmed", BaselineConfirmed: true,
		EditableFields: []string{"title"},
		VisibleFields:  []string{"title"},
	})
	cfg.Edges = append(cfg.Edges,
		EdgeDef{
			From: "draft", To: "baseline_confirmed", Label: "Confirm baseline",
			RequiredFields: []string{}, Defaults: map[string]any{},
			EditableFields: []string{"title"},
		},
		EdgeDef{
			From: "baseline_confirmed", To: "done", Label: "Finish baseline",
			RequiredFields: []string{}, Defaults: map[string]any{},
			EditableFields: []string{"title"},
		},
	)
	return cfg
}

func (h *reqHarness) postRequirement(t *testing.T, user, key string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers[HeaderIdempotencyKey] = key
	}
	return h.do(http.MethodPost, APIPrefix+"/requirements", user, jsonBody(payload), headers)
}

func (h *reqHarness) createRequirement(t *testing.T, user string, payload map[string]any) map[string]any {
	t.Helper()
	rec := h.postRequirement(t, user, h.nextKey("req-create"), payload)
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *reqHarness) mutatingDo(t *testing.T, method, path, user, body, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	headers := writeHeaders(h.nextKey("req-mut"), ifMatch)
	return h.do(method, path, user, body, headers)
}

func (h *reqHarness) getRequirement(t *testing.T, user, id string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+id, user, "", nil)
	return decodeSuccess(t, rec, http.StatusOK)
}

func (h *reqHarness) listRequirements(t *testing.T, user string, scope Scope, extra string) map[string]any {
	t.Helper()
	path := APIPrefix + "/requirements?" + h.scopeQuery(scope)
	if extra != "" {
		path += "&" + extra
	}
	rec := h.do(http.MethodGet, path, user, "", nil)
	return decodeSuccess(t, rec, http.StatusOK)
}

func TestRequirementHTTPCreateValidationAndVisibility(t *testing.T) {
	h := newReqHarness(t)
	active := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))
	templateID, _ := active["id"].(string)

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "  Add audit export  ",
		"owner":    h.memberA,
		"priority": " high ",
		"values":   map[string]any{"category": "feature"},
		"roles":    []any{},
	})
	if !ValidUUID(created["id"].(string)) {
		t.Fatalf("created id = %#v", created["id"])
	}
	if created["type"] != "requirement" || created["title"] != "Add audit export" || created["state"] != "draft" {
		t.Errorf("created identity = %#v", created)
	}
	if created["template_id"] != templateID || created["template_version"] != float64(1) {
		t.Errorf("template binding = %#v", created)
	}
	if rev, _ := created["template_rev"].(float64); rev < 1 {
		t.Errorf("template_rev = %v, want >= 1", created["template_rev"])
	}
	if created["owner"] != h.memberA || created["priority"] != "high" {
		t.Errorf("owner/priority = %#v / %#v", created["owner"], created["priority"])
	}
	if created["rev"] != float64(1) || created["handover_locked"] != false || created["archived"] != false {
		t.Errorf("rev/lock/archive = %#v", created)
	}
	if created["created_by"] != h.memberA || created["updated_by"] != h.memberA {
		t.Errorf("creator metadata = %#v", created)
	}
	if _, err := time.Parse(RFC3339, created["created_at"].(string)); err != nil {
		t.Errorf("created_at = %v: %v", created["created_at"], err)
	}
	values, _ := created["values"].(map[string]any)
	if values["category"] != "feature" || values["estimate"] != float64(3) || values["is_urgent"] != false || values["due"] != "2026-12-31" {
		t.Errorf("default values = %#v", values)
	}
	if roles, ok := created["roles"].([]any); !ok || len(roles) != 0 {
		t.Errorf("roles = %#v, want empty array", created["roles"])
	}
	scope, _ := created["scope"].(map[string]any)
	if scope["kind"] != "project" || scope["tenant_id"] != h.tenantA || scope["workspace_id"] != h.wsA1 || scope["project_id"] != h.projA1 {
		t.Errorf("created scope = %#v", scope)
	}

	// Create response actions for a member: update and transition, not archive.
	rec := h.postRequirement(t, h.memberA, h.nextKey("req-create-actions"), map[string]any{
		"scope":  h.proj1Scope(),
		"type":   "requirement",
		"title":  "Permission actions",
		"values": map[string]any{"category": "bug"},
	})
	body := decodeSuccess(t, rec, http.StatusCreated)
	if got := strings.Join(templateActions(t, body), ","); got != "update,transition" {
		t.Errorf("member allowed_actions = %q, want update,transition", got)
	}

	// Idempotent replay returns the original requirement.
	payload := map[string]any{
		"scope":  h.proj1Scope(),
		"type":   "requirement",
		"title":  "Idempotent requirement",
		"values": map[string]any{"category": "feature"},
	}
	key := h.nextKey("req-idem")
	first := decodeSuccess(t, h.postRequirement(t, h.memberA, key, payload), http.StatusCreated)
	secondRec := h.postRequirement(t, h.memberA, key, payload)
	second := decodeSuccess(t, secondRec, http.StatusCreated)
	if secondRec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("replay header = %q", secondRec.Header().Get(HeaderReplayed))
	}
	if requirementData(t, first)["id"] != requirementData(t, second)["id"] {
		t.Errorf("replayed id mismatch")
	}
	rec = h.postRequirement(t, h.memberA, key, map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "Other", "values": map[string]any{"category": "feature"}})
	assertError(t, rec, http.StatusConflict, CodeKeyReused)

	// Validation errors.
	validation := []struct {
		name     string
		payload  map[string]any
		status   int
		code     string
		field    string
		contains string
	}{
		{
			name:    "duplicate title case and whitespace",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": " add AUDIT export ", "values": map[string]any{"category": "feature"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "title", contains: "duplicate title",
		},
		{
			name:    "missing required custom field",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "Missing category"},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "values.category", contains: "required",
		},
		{
			name:    "unknown custom field",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "Unknown field", "values": map[string]any{"category": "feature", "bogus": "x"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "values.bogus",
		},
		{
			name:    "top level field inside values",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "Misplaced title", "values": map[string]any{"title": "x", "category": "feature"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "values.title",
		},
		{
			name:    "invalid type slug",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "Bad Type", "title": "Invalid type"},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "type",
		},
		{
			name:    "no active template",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "missing", "title": "No template"},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "type",
		},
		{
			name:    "blank title",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "   ", "values": map[string]any{"category": "feature"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "title",
		},
		{
			name:    "long title",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": strings.Repeat("x", maxRequirementTitleBytes+1), "values": map[string]any{"category": "feature"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "title",
		},
		{
			name:    "invalid owner",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "Bad owner", "owner": "not-a-uuid", "values": map[string]any{"category": "feature"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "owner",
		},
		{
			name:    "invalid select option",
			payload: map[string]any{"scope": h.proj1Scope(), "type": "requirement", "title": "Bad option", "values": map[string]any{"category": "ops"}},
			status:  http.StatusBadRequest, code: CodeInvalidField, field: "values.category",
		},
		{
			name: "invalid role code",
			payload: map[string]any{
				"scope": h.proj1Scope(), "type": "requirement", "title": "Bad role",
				"values": map[string]any{"category": "feature"},
				"roles":  []any{map[string]any{"role": "Owner", "users": []string{h.memberA}}},
			},
			status: http.StatusBadRequest, code: CodeInvalidField, field: "roles[0].role",
		},
		{
			name: "duplicate role code",
			payload: map[string]any{
				"scope": h.proj1Scope(), "type": "requirement", "title": "Dup role",
				"values": map[string]any{"category": "feature"},
				"roles": []any{
					map[string]any{"role": "owner", "users": []string{h.memberA}},
					map[string]any{"role": "owner", "users": []string{h.leadA}},
				},
			},
			status: http.StatusBadRequest, code: CodeInvalidField, field: "roles[1].role",
		},
		{
			name: "role without users",
			payload: map[string]any{
				"scope": h.proj1Scope(), "type": "requirement", "title": "Empty role",
				"values": map[string]any{"category": "feature"},
				"roles":  []any{map[string]any{"role": "owner", "users": []string{}}},
			},
			status: http.StatusBadRequest, code: CodeInvalidField, field: "roles[0].users",
		},
		{
			name: "role user not canonical uuid",
			payload: map[string]any{
				"scope": h.proj1Scope(), "type": "requirement", "title": "Bad role user",
				"values": map[string]any{"category": "feature"},
				"roles":  []any{map[string]any{"role": "owner", "users": []string{"not-a-uuid"}}},
			},
			status: http.StatusBadRequest, code: CodeInvalidField, field: "roles[0].users[0]",
		},
	}
	for _, tc := range validation {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.postRequirement(t, h.memberA, h.nextKey("req-invalid"), tc.payload)
			e := assertError(t, rec, tc.status, tc.code)
			if tc.field != "" && e.Field != tc.field {
				t.Errorf("field = %q, want %q; message=%q", e.Field, tc.field, e.Message)
			}
			if tc.contains != "" && !strings.Contains(e.Message, tc.contains) {
				t.Errorf("message = %q, want it to contain %q", e.Message, tc.contains)
			}
		})
	}

	// Guest cannot create; foreign tenant cannot see or write the project scope.
	guestRec := h.postRequirement(t, h.guestA, h.nextKey("req-guest"), map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Guest create", "values": map[string]any{"category": "feature"},
	})
	assertError(t, guestRec, http.StatusForbidden, CodeDenied)
	foreignRec := h.postRequirement(t, h.adminB, h.nextKey("req-foreign"), map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Foreign create", "values": map[string]any{"category": "feature"},
	})
	if foreignRec.Code != http.StatusNotFound {
		t.Errorf("foreign create status = %d body=%s, want 404", foreignRec.Code, foreignRec.Body.String())
	}

	id := created["id"].(string)
	// GET: guest reads but receives no write actions; foreign tenant sees 404.
	guestGet := h.getRequirement(t, h.guestA, id)
	if got := templateActions(t, guestGet); len(got) != 0 {
		t.Errorf("guest GET actions = %v, want empty", got)
	}
	if requirementData(t, guestGet)["title"] != "Add audit export" {
		t.Errorf("guest GET data = %#v", guestGet)
	}
	assertError(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id, h.adminB, "", nil), http.StatusNotFound, CodeNotFound)
	assertError(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+testUUID(t, 900), h.memberA, "", nil), http.StatusNotFound, CodeNotFound)

	// Write preconditions and permissions.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"No match"}`, writeHeaders(h.nextKey("req-patch"), ""))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+id, h.guestA, `{"title":"Guest patch"}`, writeHeaders(h.nextKey("req-patch"), "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.memberA, "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Same title in a different scope bucket is allowed.
	h.createActiveConfig(t, h.adminA, h.proj2Scope(), "requirement", "Second project workflow", validTemplateConfig(t))
	secondProject := h.createRequirement(t, h.memberA, map[string]any{
		"scope":  h.proj2Scope(),
		"type":   "requirement",
		"title":  "Add audit export",
		"values": map[string]any{"category": "feature"},
	})
	if secondProject["title"] != "Add audit export" {
		t.Errorf("different scope duplicate title = %#v", secondProject)
	}
}

func TestRequirementHTTPPatchStateEditabilityAndVisibility(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "Original title",
		"owner":    h.memberA,
		"priority": "low",
		"values":   map[string]any{"category": "feature"},
		"roles":    []any{map[string]any{"role": "owner", "users": []string{h.memberA}}},
	})
	id := created["id"].(string)

	// Partial PATCH normalizes, clears nullable fields, updates values and roles.
	rec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA,
		`{"title":"  Renamed title  ","owner":null,"priority":" urgent ","values":{"estimate":8,"tags":["backend"]}}`, "1")
	body := decodeSuccess(t, rec, http.StatusOK)
	patched := requirementData(t, body)
	if patched["title"] != "Renamed title" || patched["owner"] != nil || patched["priority"] != "urgent" {
		t.Errorf("patched identity = %#v", patched)
	}
	if patched["rev"] != float64(2) || patched["updated_by"] != h.memberA {
		t.Errorf("patched metadata = %#v", patched)
	}
	pv, _ := patched["values"].(map[string]any)
	if pv["estimate"] != float64(8) || pv["category"] != "feature" || pv["due"] != "2026-12-31" {
		t.Errorf("patched values = %#v", pv)
	}
	if tags, ok := pv["tags"].([]any); !ok || len(tags) != 1 || tags[0] != "backend" {
		t.Errorf("patched tags = %#v", pv["tags"])
	}
	if got := strings.Join(templateActions(t, body), ","); got != "update,transition" {
		t.Errorf("patched actions = %q", got)
	}
	// Audit records only field paths, not values.
	audits := h.audit.Records()
	foundUpdate := false
	for _, a := range audits {
		if a.Action == "requirement.update" && a.TargetID == id {
			foundUpdate = true
			if a.Category != AuditCategoryCollab || a.TargetType != "requirement" || a.TenantID != h.tenantA || a.ProjectID != h.projA1 {
				t.Errorf("requirement update audit = %+v", a)
			}
			if a.Metadata["title"] != nil || a.Metadata["values"] != nil {
				t.Errorf("audit leaked field values: %#v", a.Metadata)
			}
			if fields, ok := a.Metadata["fields"].([]string); !ok || len(fields) == 0 {
				t.Errorf("audit fields = %#v", a.Metadata["fields"])
			}
		}
	}
	if !foundUpdate {
		t.Errorf("missing requirement.update audit")
	}

	// Stale If-Match is a rev conflict.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Stale"}`, "1")
	assertError(t, rec, http.StatusConflict, CodeRevConflict)

	// Strict validation and field errors.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{}`, "2")
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"bogus":true}`, "2")
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":null}`, "2")
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "title" {
		t.Errorf("title null field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"owner":"bad"}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" {
		t.Errorf("bad owner field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"values":{"category":"ops"}}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "values.category" {
		t.Errorf("bad select field = %q", e.Field)
	}
	// Required template field cannot be removed.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"values":{"category":null}}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "values.category" {
		t.Errorf("required removal field = %q, want values.category", e.Field)
	}
	// roles is not a declarable editable_fields field in this increment, so a
	// PATCH attempting to rewrite roles is rejected without changing roles or rev.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA,
		`{"roles":[{"role":"reviewer","users":["`+h.leadA+`"]}]}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "roles" {
		t.Errorf("roles patch field = %q, want roles", e.Field)
	}
	rolesBody := requirementData(t, h.getRequirement(t, h.memberA, id))
	roles, _ := rolesBody["roles"].([]any)
	if len(roles) != 1 || rolesBody["rev"] != float64(2) {
		t.Errorf("roles patch mutated requirement = %#v", rolesBody)
	}
	roleEntry, _ := roles[0].(map[string]any)
	roleUsers, _ := roleEntry["users"].([]any)
	if roleEntry["role"] != "owner" || len(roleUsers) != 1 || roleUsers[0] != h.memberA {
		t.Errorf("roles after rejected patch = %#v", roles)
	}

	// Ordinary transitions cannot enter the baseline_confirmed state.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"baseline_confirmed"}`, "2")
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "baseline") {
		t.Errorf("baseline transition rejection message = %q", e.Message)
	}
	rejectedBaseline := requirementData(t, h.getRequirement(t, h.memberA, id))
	if rejectedBaseline["state"] != "draft" || rejectedBaseline["rev"] != float64(2) {
		t.Errorf("rejected baseline transition mutated requirement: %#v", rejectedBaseline)
	}
	for _, a := range h.audit.Records() {
		if a.Action == "requirement.transition" && a.TargetID == id {
			t.Errorf("rejected baseline transition emitted audit: %+v", a)
		}
	}

	// Transition draft -> in_progress applies defaults and changes
	// visibility/editability.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"in_progress"}`, "2")
	body = decodeSuccess(t, rec, http.StatusOK)
	baselined := requirementData(t, body)
	if baselined["state"] != "in_progress" || baselined["rev"] != float64(3) {
		t.Errorf("in_progress = %#v", baselined)
	}
	bv, _ := baselined["values"].(map[string]any)
	if bv["estimate"] != float64(5) {
		t.Errorf("edge default estimate not applied: %#v", bv)
	}
	if tags, _ := bv["tags"].([]any); len(tags) != 1 || tags[0] != "frontend" {
		t.Errorf("edge default tags = %#v", bv["tags"])
	}
	if got := strings.Join(templateActions(t, body), ","); got != "update,transition" {
		t.Errorf("in_progress actions = %q", got)
	}

	// Non-editable fields in the current state are rejected.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"values":{"estimate":9}}`, "3")
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"owner":"`+h.memberA+`"}`, "3")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" {
		t.Errorf("non-editable owner field = %q", e.Field)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"priority":"p2"}`, "3")
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// In-progress visible_fields = title + estimate + tags; owner/priority/category are hidden.
	hb := h.getRequirement(t, h.memberA, id)
	hbData := requirementData(t, hb)
	if hbData["owner"] != nil || hbData["priority"] != nil {
		t.Errorf("baselined hidden fields exposed: %#v", hbData)
	}
	hValues, _ := hbData["values"].(map[string]any)
	if _, hasCategory := hValues["category"]; hasCategory {
		t.Errorf("baselined hidden values exposed: %#v", hValues)
	}
	if hValues["estimate"] != float64(5) {
		t.Errorf("baselined visible estimate = %#v", hValues["estimate"])
	}
	if roles, _ := hbData["roles"].([]any); len(roles) != 1 {
		t.Errorf("baselined roles = %#v, want one role", hbData["roles"])
	}
	gb := requirementData(t, h.getRequirement(t, h.guestA, id))
	if gb["title"] != "Renamed title" {
		t.Errorf("guest baselined title = %#v", gb["title"])
	}

	// Only title is editable in in_progress.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Title in development"}`, "3")
	updated := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if updated["title"] != "Title in development" || updated["rev"] != float64(4) || updated["state"] != "in_progress" {
		t.Errorf("in_progress title patch = %#v", updated)
	}

	// Archive requires admin; archived resources are immutable and hidden from lists.
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", "4")
	archivedBody := decodeSuccess(t, rec, http.StatusOK)
	archived := requirementData(t, archivedBody)
	if archived["archived"] != true || archived["rev"] != float64(5) {
		t.Errorf("archived = %#v", archived)
	}
	if got := templateActions(t, archivedBody); len(got) != 0 {
		t.Errorf("archived actions = %v, want empty", got)
	}
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"After archive"}`, "5")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"done"}`, "5")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", "5")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if items := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "")); len(items) != 0 {
		t.Errorf("archived requirement listed in all view: %#v", items)
	}
}

func TestRequirementHTTPTransitionMatrixReceiversAndLock(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    "Workflow item",
		"priority": "p1",
		"roles":    []any{map[string]any{"role": "owner", "users": []string{h.memberA}}},
	})
	id := created["id"].(string)
	rev := "1"
	transition := func(body string) *httptest.ResponseRecorder {
		return h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, body, rev)
	}
	advanceRev := func(body string, wantStatus int) map[string]any {
		t.Helper()
		rec := transition(body)
		data := requirementData(t, decodeSuccess(t, rec, wantStatus))
		if r, ok := data["rev"].(float64); ok {
			rev = fmt.Sprintf("%d", int64(r))
		}
		return data
	}

	// Missing target and illegal target.
	e := assertError(t, transition(`{}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "to" {
		t.Errorf("missing to field = %q", e.Field)
	}
	e = assertError(t, transition(`{"to":"approved"}`), http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "not allowed") {
		t.Errorf("illegal transition message = %q", e.Message)
	}
	// PATCH cannot rewrite roles; the original role assignment must keep
	// determining receiver scope eligibility.
	recRoles := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA,
		`{"roles":[{"role":"owner","users":["`+h.leadA+`"]}]}`, rev)
	e = assertError(t, recRoles, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "roles" {
		t.Errorf("roles patch field = %q, want roles", e.Field)
	}
	rolesAfter := requirementData(t, h.getRequirement(t, h.memberA, id))
	if rolesAfter["rev"] != float64(1) {
		t.Errorf("rejected roles patch bumped rev: %#v", rolesAfter)
	}
	rolesRaw, _ := rolesAfter["roles"].([]any)
	if len(rolesRaw) != 1 {
		t.Fatalf("roles after rejected patch = %#v", rolesRaw)
	}
	roleMap, _ := rolesRaw[0].(map[string]any)
	roleUsers, _ := roleMap["users"].([]any)
	if roleMap["role"] != "owner" || len(roleUsers) != 1 || roleUsers[0] != h.memberA {
		t.Errorf("roles changed by rejected patch = %#v", rolesRaw)
	}

	// Ordinary transitions cannot enter the baseline_confirmed state and must
	// not mutate state, rev, notes, or audit.
	e = assertError(t, transition(`{"to":"baselined","comment":"attempt baseline"}`), http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "baseline") {
		t.Errorf("baseline rejection message = %q", e.Message)
	}
	afterBaseline := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterBaseline["state"] != "draft" || afterBaseline["rev"] != float64(1) {
		t.Errorf("baseline reject mutated requirement: %#v", afterBaseline)
	}
	if notesBaseline := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK)); len(notesBaseline) != 0 {
		t.Errorf("baseline reject created notes: %#v", notesBaseline)
	}
	for _, a := range h.audit.Records() {
		if a.Action == "requirement.transition" && a.TargetID == id {
			t.Errorf("baseline reject emitted transition audit: %+v", a)
		}
	}

	// Unknown transition value field.
	e = assertError(t, transition(`{"to":"reviewing","values":{"bogus":"x"}}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "values.bogus" {
		t.Errorf("unknown value field = %q", e.Field)
	}
	// Required fields missing: owner top-level and goal in values.
	e = assertError(t, transition(`{"to":"reviewing","values":{"goal":"Ship it"}}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "owner" || !strings.Contains(e.Message, "required for this transition") {
		t.Errorf("missing owner error = %+v", e)
	}
	e = assertError(t, transition(`{"to":"reviewing","values":{"owner":"`+h.memberA+`"}}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "values.goal" || !strings.Contains(e.Message, "required for this transition") {
		t.Errorf("missing goal error = %+v", e)
	}
	// Receivers are only allowed on handover edges.
	e = assertError(t, transition(`{"to":"reviewing","values":{"owner":"`+h.memberA+`","goal":"Ship it"},"receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("non-handover receivers field = %q", e.Field)
	}

	// Valid transition applies defaults, sets owner/goal, and enters reviewing.
	reviewing := advanceRev(`{"to":"reviewing","values":{"owner":"`+h.memberA+`","goal":"Ship it"}}`, http.StatusOK)
	if reviewing["state"] != "reviewing" {
		t.Errorf("reviewing = %#v", reviewing)
	}
	rv, _ := reviewing["values"].(map[string]any)
	if rv["goal"] != "Ship it" || rv["scope"] != "default scope" {
		t.Errorf("reviewing values = %#v", rv)
	}
	// Reviewing visibility hides owner and priority.
	if reviewing["owner"] != nil || reviewing["priority"] != nil {
		t.Errorf("reviewing visible fields leaked owner/priority: %#v", reviewing)
	}

	// Non-editable field on this transition.
	e = assertError(t, transition(`{"to":"approved","comment":"ok","values":{"goal":"changed"}}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "values.goal" {
		t.Errorf("non-editable transition field = %q", e.Field)
	}
	// Comment required.
	e = assertError(t, transition(`{"to":"approved"}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "comment" {
		t.Errorf("comment required field = %q", e.Field)
	}
	// Overlong comment.
	e = assertError(t, transition(`{"to":"approved","comment":"`+strings.Repeat("c", maxTransitionComment+1)+`"}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "comment" {
		t.Errorf("comment length field = %q", e.Field)
	}

	// Approve with comment; creates a transition note and keeps requirement rev
	// independent of the note.
	approved := advanceRev(`{"to":"approved","comment":"  Looks good  "}`, http.StatusOK)
	if approved["state"] != "approved" || approved["rev"] != float64(3) {
		t.Errorf("approved = %#v", approved)
	}
	notesRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil)
	notes := listItems(t, decodeSuccess(t, notesRec, http.StatusOK))
	if len(notes) != 1 || notes[0]["kind"] != NoteKindTransition || notes[0]["body"] != "Looks good" {
		t.Errorf("transition notes = %#v", notes)
	}
	transitionNoteID, _ := notes[0]["id"].(string)
	// Transition notes are immutable trace records: PATCH/DELETE are rejected
	// and no update/archive action is offered.
	noteRec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/notes/"+transitionNoteID, h.memberA, `{"body":"Rewrite transition"}`, "1")
	e = assertError(t, noteRec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "immutable") {
		t.Errorf("transition note patch message = %q", e.Message)
	}
	noteRec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/notes/"+transitionNoteID, h.adminA, "", "1")
	e = assertError(t, noteRec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "immutable") {
		t.Errorf("transition note delete message = %q", e.Message)
	}
	_, storeErr := h.noteStore.Update(context.Background(), h.tenantA, transitionNoteID, 1, "store rewrite", nil, h.memberA, time.Now().UTC())
	requireStoreError(t, storeErr, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	_, storeErr = h.noteStore.Archive(context.Background(), h.tenantA, transitionNoteID, 1, h.adminA, time.Now().UTC())
	requireStoreError(t, storeErr, http.StatusUnprocessableEntity, CodeInvalidEdge, "")
	transitionNoteGet := h.do(http.MethodGet, APIPrefix+"/notes/"+transitionNoteID, h.memberA, "", nil)
	transitionNoteResp := decodeSuccess(t, transitionNoteGet, http.StatusOK)
	transitionNoteData := requirementData(t, transitionNoteResp)
	if transitionNoteData["body"] != "Looks good" || transitionNoteData["rev"] != float64(1) || transitionNoteData["archived"] != false {
		t.Errorf("transition note after rejected writes = %#v", transitionNoteData)
	}
	if got := templateActions(t, transitionNoteResp); len(got) != 0 {
		t.Errorf("transition note actions = %v, want empty", got)
	}
	if h.getRequirement(t, h.memberA, id)["data"].(map[string]any)["rev"] != float64(3) {
		t.Errorf("transition note changed requirement rev")
	}

	// Handover edge validation. No receivers, invalid kind, and out-of-scope
	// receiver are rejected before the handover boundary.
	e = assertError(t, transition(`{"to":"closed","comment":"done"}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" || !strings.Contains(e.Message, "at least one receiver") {
		t.Errorf("missing receivers error = %+v", e)
	}
	e = assertError(t, transition(`{"to":"closed","comment":"done","receivers":[{"kind":"team","id":"`+h.memberA+`"}]}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("bad receiver kind error = %+v", e)
	}
	e = assertError(t, transition(`{"to":"closed","comment":"done","receivers":[{"kind":"user","id":"`+h.leadA+`"}]}`), http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" || !strings.Contains(e.Message, "allowed role") {
		t.Errorf("out-of-role receiver error = %+v", e)
	}
	// A handover transition creates an in-flight handover, locks the
	// requirement, and does not advance the state until all receivers accept.
	handoverResp := decodeSuccess(t, transition(`{"to":"closed","comment":"done","receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`), http.StatusOK)
	afterHandover := requirementData(t, handoverResp)
	handoverID, _ := afterHandover["handover_id"].(string)
	if afterHandover["state"] != "approved" || afterHandover["handover_locked"] != true || !ValidUUID(handoverID) {
		t.Errorf("handover transition response = %#v", afterHandover)
	}
	if notesAfter := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK)); len(notesAfter) != 1 {
		t.Errorf("handover creation created an eager note: %#v", notesAfter)
	}
	// Revoke the preparation handover so the rest of this test can exercise
	// the explicit lock primitive independently.
	revokeRec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/handovers/"+handoverID+"/decide", h.memberA, `{"action":"revoke","reason":"reset test handover"}`, "1")
	decodeSuccess(t, revokeRec, http.StatusOK)
	releasedView := requirementData(t, h.getRequirement(t, h.memberA, id))
	if releasedView["state"] != "approved" || releasedView["handover_locked"] != false {
		t.Errorf("requirement after handover revoke = %#v", releasedView)
	}

	// A requirement without any role assignments cannot satisfy a role-limited
	// receiver scope even though the receiver is the owner.
	unroled := h.createRequirement(t, h.leadA, map[string]any{
		"scope": h.proj1Scope(), "type": "workflow", "title": "No roles item",
	})
	uid := unroled["id"].(string)
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+uid+"/transition", h.leadA, `{"to":"reviewing","values":{"owner":"`+h.leadA+`","goal":"g"}}`, "1")
	if rec.Code != http.StatusOK {
		t.Fatalf("unroled transition to reviewing: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+uid+"/transition", h.leadA, `{"to":"approved","comment":"ok"}`, "2")
	if rec.Code != http.StatusOK {
		t.Fatalf("unroled transition to approved: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+uid+"/transition", h.leadA,
		`{"to":"closed","comment":"done","receivers":[{"kind":"user","id":"`+h.leadA+`"}]}`, "3")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" {
		t.Errorf("unroled receiver scope field = %q", e.Field)
	}

	// In-flight handover lock blocks edits, transitions, and archive.
	fresh := requirementData(t, h.getRequirement(t, h.memberA, id))
	lockedRev := fmt.Sprintf("%d", int64(fresh["rev"].(float64)))
	lockID := testUUID(t, 800)
	if _, lockErr := h.reqStore.AcquireHandoverLock(context.Background(), h.tenantA, id, lockID, h.adminA, time.Now().UTC()); lockErr != nil {
		t.Fatalf("acquire handover lock: %+v", lockErr)
	}
	lockedData := requirementData(t, h.getRequirement(t, h.memberA, id))
	if lockedData["handover_locked"] != true {
		t.Errorf("handover_locked = %v", lockedData["handover_locked"])
	}
	if len(templateActions(t, h.getRequirement(t, h.memberA, id))) != 0 {
		t.Errorf("locked requirement still exposes actions")
	}
	lockedView := h.getRequirement(t, h.memberA, id)
	rev = fmt.Sprintf("%d", int64(requirementData(t, lockedView)["rev"].(float64)))
	_ = lockedRev
	_ = lockID

	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Locked edit"}`, rev)
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"reviewing"}`, rev)
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+id, h.adminA, "", rev)
	assertError(t, rec, http.StatusConflict, CodeHandoverLocked)
	// Notes and reviews remain blocked on an archived requirement, not a locked
	// one; verify note creation still works while locked (comments remain open
	// during handover review).
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/notes", h.memberA, `{"body":"Comment during handover"}`, rev)
	if rec.Code != http.StatusCreated {
		t.Errorf("note during handover lock = %d %s", rec.Code, rec.Body.String())
	}

	// The list handover_pending basic query reflects the lock.
	pending := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "handover_pending=true"))
	if len(pending) != 1 || pending[0]["id"] != id {
		t.Errorf("handover_pending=true items = %#v", pending)
	}
	notPending := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "handover_pending=false"))
	for _, it := range notPending {
		if it["id"] == id {
			t.Errorf("locked requirement in handover_pending=false")
		}
	}

	// Releasing the lock restores write access.
	if _, relErr := h.reqStore.ReleaseHandoverLock(context.Background(), h.tenantA, id, lockID, h.adminA, time.Now().UTC()); relErr != nil {
		t.Fatalf("release handover lock: %+v", relErr)
	}
	unlocked := requirementData(t, h.getRequirement(t, h.memberA, id))
	if unlocked["handover_locked"] != false {
		t.Errorf("lock release failed: %#v", unlocked)
	}
	unlockedRev := fmt.Sprintf("%d", int64(unlocked["rev"].(float64)))
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Unlocked edit"}`, unlockedRev)
	if rec.Code != http.StatusOK {
		t.Errorf("edit after unlock: %d %s", rec.Code, rec.Body.String())
	}

	// Stale If-Match on a transition is a rev conflict and does not change state.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"reviewing"}`, "1")
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
}

func TestRequirementHTTPAllowedActionsOmitBaselineOnlyTransition(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "baseline_only", "Baseline only template", TemplateConfig{
		Fields: []FieldDef{},
		States: []StateDef{
			{Code: "draft", Name: "Draft", Initial: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}},
			{Code: "baselined", Name: "Baselined", BaselineConfirmed: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}},
			{Code: "closed", Name: "Closed", Terminal: true, EditableFields: []string{}, VisibleFields: []string{"title"}},
		},
		Edges: []EdgeDef{
			{From: "draft", To: "baselined", Label: "Baseline", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
			{From: "baselined", To: "closed", Label: "Finish", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
		},
		Gates:       []GateDef{},
		Acceptances: []AcceptanceDef{},
	})
	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "baseline_only", "title": "Baseline-only actions",
	})
	id := created["id"].(string)
	body := h.getRequirement(t, h.memberA, id)
	for _, action := range templateActions(t, body) {
		if action == "transition" {
			t.Errorf("allowed_actions offered transition for a baseline-only edge: %v", templateActions(t, body))
		}
	}
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"baselined"}`, "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
}

func verifyRolesFieldPatchIsolation(t *testing.T, h *reqHarness, reqType, title string) {
	t.Helper()
	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     reqType,
		"title":    title,
		"owner":    h.memberA,
		"priority": "p1",
		"roles":    []any{map[string]any{"role": "owner", "users": []string{h.memberA}}},
		"values":   map[string]any{"roles": "custom initial"},
	})
	id := created["id"].(string)
	updateAuditCount := func() int {
		n := 0
		for _, a := range h.audit.Records() {
			if a.Action == "requirement.update" && a.TargetID == id {
				n++
			}
		}
		return n
	}
	checkUnchanged := func(stage string) {
		t.Helper()
		data := requirementData(t, h.getRequirement(t, h.memberA, id))
		if data["title"] != title || data["rev"] != float64(1) || data["priority"] != "p1" || data["owner"] != h.memberA {
			t.Errorf("%s changed requirement fields: %#v", stage, data)
		}
		roles, _ := data["roles"].([]any)
		if len(roles) != 1 {
			t.Fatalf("%s top-level roles = %#v", stage, data["roles"])
		}
		role, _ := roles[0].(map[string]any)
		users, _ := role["users"].([]any)
		if role["role"] != "owner" || len(users) != 1 || users[0] != h.memberA {
			t.Errorf("%s top-level roles = %#v", stage, roles)
		}
		values, _ := data["values"].(map[string]any)
		if values["roles"] != "custom initial" {
			t.Errorf("%s custom values.roles = %#v", stage, values["roles"])
		}
		if got := updateAuditCount(); got != 0 {
			t.Errorf("%s emitted %d requirement.update audits", stage, got)
		}
	}

	// Top-level roles is rejected whenever the key appears, independent of the
	// template's custom field named roles.
	rejectedBodies := []string{
		`{"roles":[]}`,
		`{"roles":[{"role":"owner","users":["` + h.leadA + `"]}]}`,
		`{"roles":null}`,
		`{"roles":[],"title":"Changed title","values":{"roles":"changed custom"}}`,
		`{"roles":"not-an-array"}`,
	}
	for _, body := range rejectedBodies {
		rec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, body, "1")
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "roles" {
			t.Errorf("top-level roles patch %s field = %q, want roles", body, e.Field)
		}
		checkUnchanged("rejected roles patch " + body)
	}

	// values.roles is still validated as the template's custom text field.
	rec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"values":{"roles":123}}`, "1")
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "values.roles" {
		t.Errorf("invalid values.roles field = %q, want values.roles", e.Field)
	}
	checkUnchanged("invalid values.roles patch")

	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"values":{"roles":"updated custom"}}`, "1")
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["rev"] != float64(2) {
		t.Fatalf("values.roles patch rev = %v", patched["rev"])
	}
	patchedValues, _ := patched["values"].(map[string]any)
	if patchedValues["roles"] != "updated custom" {
		t.Errorf("patched values.roles = %#v", patchedValues["roles"])
	}
	patchedRoles, _ := patched["roles"].([]any)
	if len(patchedRoles) != 1 {
		t.Fatalf("values.roles patch changed top-level roles: %#v", patched["roles"])
	}
	role, _ := patchedRoles[0].(map[string]any)
	users, _ := role["users"].([]any)
	if role["role"] != "owner" || len(users) != 1 || users[0] != h.memberA {
		t.Errorf("values.roles patch changed top-level roles = %#v", patchedRoles)
	}
	if got := updateAuditCount(); got != 1 {
		t.Errorf("values.roles patch update audits = %d, want 1", got)
	}

	// Receiver eligibility still follows the original owner role assignment.
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"handover","receivers":[{"kind":"user","id":"`+h.leadA+`"}]}`, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "receivers" || !strings.Contains(e.Message, "allowed role") {
		t.Errorf("out-of-role receiver error = %+v", e)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"handover","receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`, "2")
	decodedHandover := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if decodedHandover["state"] != "draft" || decodedHandover["handover_locked"] != true || !ValidUUID(decodedHandover["handover_id"].(string)) {
		t.Errorf("handover transition response = %#v", decodedHandover)
	}
	afterHandover := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterHandover["state"] != "draft" || afterHandover["handover_locked"] != true || afterHandover["title"] != title || afterHandover["rev"] != float64(3) {
		t.Errorf("handover transition mutated requirement unexpectedly: %#v", afterHandover)
	}
	afterRoles, _ := afterHandover["roles"].([]any)
	if len(afterRoles) != 1 {
		t.Errorf("handover attempt changed roles: %#v", afterHandover["roles"])
	}
	if got := updateAuditCount(); got != 1 {
		t.Errorf("handover attempts changed update audit count: %d", got)
	}
	for _, a := range h.audit.Records() {
		if a.Action == "requirement.transition" && a.TargetID == id {
			t.Errorf("rejected handover emitted transition audit: %+v", a)
		}
	}
}

func TestRequirementHTTPCustomRolesFieldPatchIsolation(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "roles_field", "Roles field template", requirementRolesFieldConfig())
	verifyRolesFieldPatchIsolation(t, h, "roles_field", "Custom roles field item")
}

func TestRequirementHTTPTransitionAtomicityAndIdempotency(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow template", requirementWorkflowConfig())

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    "Atomic transition",
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "before"},
	})
	id := created["id"].(string)

	failing := &failCreateNoteStore{NoteStore: h.noteStore, fail: true}
	h.reqSvc.Notes = failing
	body := jsonBody(map[string]any{
		"to":      "reviewing",
		"comment": "  Atomic comment  ",
		"values":  map[string]any{"owner": h.memberA, "goal": "after", "scope": "Server"},
	})
	key := h.nextKey("req-transition-atomic")
	transition := func(ifMatch string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, body, writeHeaders(key, ifMatch))
	}
	transitionAudits := func() []AuditRecord {
		var out []AuditRecord
		for _, a := range h.audit.Records() {
			if a.Action == "requirement.transition" && a.TargetID == id {
				out = append(out, a)
			}
		}
		return out
	}

	// Injected note write failure must leave the requirement, rev, notes, and
	// success audit untouched, and release the idempotency key.
	rec := transition("1")
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	afterFail := requirementData(t, h.getRequirement(t, h.memberA, id))
	if afterFail["state"] != "draft" || afterFail["rev"] != float64(1) {
		t.Errorf("failed transition mutated requirement = %#v", afterFail)
	}
	failValues, _ := afterFail["values"].(map[string]any)
	if failValues["goal"] != "before" || failValues["scope"] != nil {
		t.Errorf("failed transition mutated values = %#v", failValues)
	}
	if notes := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK)); len(notes) != 0 {
		t.Errorf("failed transition created notes = %#v", notes)
	}
	if audits := transitionAudits(); len(audits) != 0 {
		t.Errorf("failed transition emitted audit = %#v", audits)
	}

	// The same key now succeeds once and writes one rev, one note, one audit.
	failing.fail = false
	retry := transition("1")
	retriedBody := decodeSuccess(t, retry, http.StatusOK)
	if retry.Header().Get(HeaderReplayed) == "true" {
		t.Errorf("retry after failed attempt unexpectedly replayed")
	}
	retried := requirementData(t, retriedBody)
	if retried["state"] != "reviewing" || retried["rev"] != float64(2) {
		t.Errorf("retried transition = %#v", retried)
	}
	retryValues, _ := retried["values"].(map[string]any)
	if retryValues["goal"] != "after" || retryValues["scope"] != "Server" {
		t.Errorf("retried transition values = %#v", retryValues)
	}
	notes := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK))
	if len(notes) != 1 || notes[0]["kind"] != NoteKindTransition || notes[0]["body"] != "Atomic comment" {
		t.Errorf("retried transition notes = %#v", notes)
	}
	if audits := transitionAudits(); len(audits) != 1 {
		t.Errorf("retried transition audit count = %d, want 1", len(audits))
	}

	// Replaying the successful key returns the stored response without a second
	// rev, note, or success audit.
	replay := transition("1")
	replayBody := decodeSuccess(t, replay, http.StatusOK)
	if replay.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("successful replay header = %q, want true", replay.Header().Get(HeaderReplayed))
	}
	replayed := requirementData(t, replayBody)
	if replayed["state"] != "reviewing" || replayed["rev"] != float64(2) {
		t.Errorf("replayed transition = %#v", replayed)
	}
	if got := h.getRequirement(t, h.memberA, id)["data"].(map[string]any)["rev"]; got != float64(2) {
		t.Errorf("requirement rev after replay = %v, want 2", got)
	}
	if notesAfter := listItems(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+id+"/notes", h.memberA, "", nil), http.StatusOK)); len(notesAfter) != 1 {
		t.Errorf("replay created notes = %#v", notesAfter)
	}
	if audits := transitionAudits(); len(audits) != 1 {
		t.Errorf("replay transition audit count = %d, want 1", len(audits))
	}
}

func TestRequirementHTTPTemplateLookupFailuresHideFields(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))

	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "Template failure requirement",
		"owner":    h.memberA,
		"priority": "secret-priority",
		"values":   map[string]any{"category": "bug"},
	})
	id := created["id"].(string)
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA, `{"to":"in_progress"}`, "1")
	decoded := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if decoded["state"] != "in_progress" || decoded["rev"] != float64(2) {
		t.Fatalf("transitioned for failure test = %#v", decoded)
	}
	stored, storeErr := h.reqStore.GetByID(context.Background(), id)
	if storeErr != nil || stored.Owner != h.memberA || stored.Priority != "secret-priority" || stored.Values["category"] != "bug" {
		t.Fatalf("stored hidden fields = %+v, err=%+v", stored, storeErr)
	}
	assertNoHidden := func(context string, body []byte) {
		t.Helper()
		text := string(body)
		for _, needle := range []string{h.memberA, "secret-priority", `"category"`, `"owner"`, `"priority"`} {
			if strings.Contains(text, needle) {
				t.Errorf("%s leaked hidden field %q: %s", context, needle, text)
			}
		}
	}

	original := h.reqSvc.Templates
	h.reqSvc.Templates = templateGetOverride{
		TemplateStore: original,
		get: func(context.Context, string) (TemplateRecord, *Error) {
			return TemplateRecord{}, ErrInternal()
		},
	}
	detail := h.do(http.MethodGet, APIPrefix+"/requirements/"+id, h.memberA, "", nil)
	assertError(t, detail, http.StatusInternalServerError, CodeInternal)
	assertNoHidden("detail template read failure", detail.Body.Bytes())
	listBody := h.listRequirements(t, h.memberA, h.proj1Scope(), "")
	if items := listItems(t, listBody); len(items) != 0 {
		t.Errorf("list with template read failure exposed items: %#v", items)
	}
	assertNoHidden("list template read failure", []byte(jsonBody(listBody)))
	h.reqSvc.Templates = original

	h.reqSvc.Templates = templateGetOverride{
		TemplateStore: original,
		get: func(ctx context.Context, templateID string) (TemplateRecord, *Error) {
			tpl, getErr := original.GetByID(ctx, templateID)
			if getErr != nil {
				return TemplateRecord{}, getErr
			}
			states := make([]StateDef, 0, len(tpl.States))
			for _, state := range tpl.States {
				if state.Code != "in_progress" {
					states = append(states, state)
				}
			}
			tpl.States = states
			return tpl, nil
		},
	}
	detail = h.do(http.MethodGet, APIPrefix+"/requirements/"+id, h.memberA, "", nil)
	assertError(t, detail, http.StatusInternalServerError, CodeInternal)
	assertNoHidden("detail missing state", detail.Body.Bytes())
	listBody = h.listRequirements(t, h.memberA, h.proj1Scope(), "")
	if items := listItems(t, listBody); len(items) != 0 {
		t.Errorf("list with missing state exposed items: %#v", items)
	}
	assertNoHidden("list missing state", []byte(jsonBody(listBody)))
	patchRec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+id, h.memberA, `{"title":"Should fail"}`, "2")
	assertError(t, patchRec, http.StatusInternalServerError, CodeInternal)
	h.reqSvc.Templates = original
	after := requirementData(t, h.getRequirement(t, h.memberA, id))
	if after["title"] != "Template failure requirement" || after["rev"] != float64(2) {
		t.Errorf("missing state patch mutated requirement: %#v", after)
	}
}

func TestRequirementHTTPListViewsFiltersScopeAndPagination(t *testing.T) {
	h := newReqHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Workflow proj1", requirementWorkflowConfig())
	h.createActiveConfig(t, h.adminA, h.proj2Scope(), "workflow", "Workflow proj2", requirementWorkflowConfig())

	// memberC has workspace access but only project 1 membership.
	memberC := testUUID(t, 35)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: memberC, Role: "member"})
	h.dir.AddUserEpoch(memberC, 1)
	h.dir.AddWorkspaceMember(h.wsA1, memberC, "member")
	h.dir.AddProjectMember(h.projA1, memberC)

	create := func(user string, scope Scope, title string, extra map[string]any) map[string]any {
		payload := map[string]any{
			"scope": scope,
			"type":  "workflow",
			"title": title,
		}
		for k, v := range extra {
			payload[k] = v
		}
		return h.createRequirement(t, user, payload)
	}
	r1 := create(h.memberA, h.proj1Scope(), "A stale member", map[string]any{
		"owner": h.memberA, "priority": "high", "values": map[string]any{"expected_at": "2026-12-20"},
	})
	r2 := create(h.leadA, h.proj1Scope(), "B lead owned", map[string]any{
		"owner": h.leadA, "priority": "low", "values": map[string]any{"expected_at": "2026-12-30"},
	})
	r3 := create(h.memberA, h.proj1Scope(), "C unowned", map[string]any{
		"priority": "high", "values": map[string]any{"expected_at": "2026-12-01"},
	})
	r4 := create(h.leadA, h.proj2Scope(), "D other project", map[string]any{
		"owner": h.memberA, "priority": "high", "values": map[string]any{"expected_at": "2026-12-01"},
	})
	r5 := create(h.leadA, h.proj1Scope(), "E lead stale", map[string]any{
		"owner": h.leadA, "priority": "medium", "values": map[string]any{"expected_at": "2026-12-25"},
	})
	_ = r4

	// Member A participates in r5 via a note and in r2 via a review.
	noteRec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+r5["id"].(string)+"/notes", h.memberA, `{"body":"I commented here"}`, "1")
	if noteRec.Code != http.StatusCreated {
		t.Fatalf("note create for participating view: %d %s", noteRec.Code, noteRec.Body.String())
	}
	reviewRec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+r2["id"].(string)+"/reviews", h.memberA, `{"result":"passed","opinion":"Reviewed"}`, "1")
	if reviewRec.Code != http.StatusCreated {
		t.Fatalf("review create for participating view: %d %s", reviewRec.Code, reviewRec.Body.String())
	}

	// all: project 1 only, updated_at descending (r5, r2, r3, r1).
	items := listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), ""))
	if got := itemTitles(items); got != "E lead stale,C unowned,B lead owned,A stale member" {
		t.Errorf("all view titles = %q", got)
	}
	// participating includes direct ownership, creation, role membership and
	// contribution through notes/reviews.
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "view=participating"))); got != "E lead stale,C unowned,B lead owned,A stale member" {
		t.Errorf("participating view titles = %q", got)
	}
	// created only includes requirements created by the caller.
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "view=created"))); got != "C unowned,A stale member" {
		t.Errorf("created view titles = %q", got)
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.leadA, h.proj1Scope(), "view=created"))); got != "E lead stale,B lead owned" {
		t.Errorf("lead created view titles = %q", got)
	}
	// pending: owner when present, creator when owner is empty.
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "view=pending"))); got != "C unowned,A stale member" {
		t.Errorf("member pending titles = %q", got)
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.leadA, h.proj1Scope(), "view=pending"))); got != "E lead stale,B lead owned" {
		t.Errorf("lead pending titles = %q", got)
	}
	// stale: expected_at before today (2026-12-27), regardless of owner.
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "view=stale"))); got != "E lead stale,C unowned,A stale member" {
		t.Errorf("stale titles = %q", got)
	}
	// Guest has read access; pending/stale are not personalized except ownership.
	if got := itemTitles(listItems(t, h.listRequirements(t, h.guestA, h.proj1Scope(), "view=all"))); got != "E lead stale,C unowned,B lead owned,A stale member" {
		t.Errorf("guest all titles = %q", got)
	}
	if empty := listItems(t, h.listRequirements(t, h.guestA, h.proj1Scope(), "view=pending")); len(empty) != 0 {
		t.Errorf("guest pending = %#v, want empty", empty)
	}

	// Filters narrow the list; invalid values are rejected with the field path.
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "owner="+h.memberA))); got != "A stale member" {
		t.Errorf("owner filter titles = %q", got)
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "priority=high"))); got != "C unowned,A stale member" {
		t.Errorf("priority filter titles = %q", got)
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "state=draft&type=workflow"))); got != "E lead stale,C unowned,B lead owned,A stale member" {
		t.Errorf("state/type filter titles = %q", got)
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "state=reviewing"))); got != "" {
		t.Errorf("non-matching state filter titles = %q", got)
	}
	for query, field := range map[string]string{
		"view=unknown":                          "view",
		"state=Bad%20State":                     "state",
		"type=Bad%20Type":                       "type",
		"owner=not-a-uuid":                      "owner",
		"handover_pending=yes":                  "handover_pending",
		"priority=" + strings.Repeat("p", 4001): "priority",
	} {
		rec := h.do(http.MethodGet, APIPrefix+"/requirements?"+h.scopeQuery(h.proj1Scope())+"&"+query, h.memberA, "", nil)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != field {
			t.Errorf("query %q field = %q, want %q", query, e.Field, field)
		}
	}

	// Handover pending filter.
	r2ID := r2["id"].(string)
	if _, lockErr := h.reqStore.AcquireHandoverLock(context.Background(), h.tenantA, r2ID, testUUID(t, 801), h.adminA, time.Now().UTC()); lockErr != nil {
		t.Fatalf("lock r2: %+v", lockErr)
	}
	pendingLock := listItems(t, h.listRequirements(t, h.leadA, h.proj1Scope(), "handover_pending=true"))
	if got := itemTitles(pendingLock); got != "B lead owned" {
		t.Errorf("handover_pending=true titles = %q", got)
	}
	notLocked := listItems(t, h.listRequirements(t, h.leadA, h.proj1Scope(), "handover_pending=false"))
	for _, it := range notLocked {
		if it["id"] == r2ID {
			t.Errorf("locked r2 listed under handover_pending=false")
		}
	}

	// Query scope containment: workspace sees project 1 and 2; per-item
	// authorization hides project 2 from memberC.
	wsItems := listItems(t, h.listRequirements(t, h.leadA, h.ws1Scope(), "view=all"))
	if len(wsItems) != 5 {
		t.Errorf("workspace all count = %d, want 5", len(wsItems))
	}
	memberCItems := listItems(t, h.listRequirements(t, memberC, h.ws1Scope(), "view=all"))
	for _, it := range memberCItems {
		if it["title"] == "D other project" {
			t.Errorf("memberC saw unauthorized project requirement: %#v", it)
		}
	}
	if len(memberCItems) != 4 {
		t.Errorf("memberC workspace count = %d, want 4", len(memberCItems))
	}
	proj2Items := listItems(t, h.listRequirements(t, h.leadA, h.proj2Scope(), "view=all"))
	if got := itemTitles(proj2Items); got != "D other project" {
		t.Errorf("project2 titles = %q", got)
	}

	// Cursor pagination: limit=2 walks all four project 1 requirements once.
	page1 := h.listRequirements(t, h.memberA, h.proj1Scope(), "limit=2")
	first := listItems(t, page1)
	cursor, _ := page1["next_cursor"].(string)
	if len(first) != 2 || cursor == "" {
		t.Fatalf("page1 items=%d cursor=%q", len(first), cursor)
	}
	page2 := h.listRequirements(t, h.memberA, h.proj1Scope(), "limit=2&cursor="+url.QueryEscape(cursor))
	second := listItems(t, page2)
	secondCursor, _ := page2["next_cursor"].(string)
	if len(second) != 2 || secondCursor != "" {
		t.Fatalf("page2 items=%d cursor=%q", len(second), secondCursor)
	}
	seen := map[string]bool{}
	for _, it := range append(first, second...) {
		seen[it["id"].(string)] = true
	}
	if len(seen) != 4 {
		t.Errorf("paginated ids = %d unique, want 4", len(seen))
	}

	// Archived requirements disappear from all and stale views.
	rec := h.mutatingDo(t, http.MethodDelete, APIPrefix+"/requirements/"+r3["id"].(string), h.adminA, "", "1")
	if rec.Code != http.StatusOK {
		t.Fatalf("archive r3: %d %s", rec.Code, rec.Body.String())
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "view=all"))); strings.Contains(got, "C unowned") {
		t.Errorf("archived requirement still in all view: %q", got)
	}
	if got := itemTitles(listItems(t, h.listRequirements(t, h.memberA, h.proj1Scope(), "view=stale"))); strings.Contains(got, "C unowned") {
		t.Errorf("archived requirement still in stale view: %q", got)
	}
	_ = r1
	_ = r3
	_ = r5
}
