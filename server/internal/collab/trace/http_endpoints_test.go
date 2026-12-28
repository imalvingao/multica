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

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func TestHTTPContextPackEndpoint(t *testing.T) {
	h := newHTTPHarness(t)
	ctx := t.Context()
	taskActor := UserActor(h.memberA)
	taskActor.TaskID = h.taskA
	h.appendEvent(EventInput{
		EventID: traceUUID(3001), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: taskActor, OccurredAt: traceBaseTime,
		Refs: map[string]any{
			"task_id": h.taskA, "requirement_id": h.reqA, "solution_id": h.solutionA,
			"evidence": []any{h.evidenceA},
		},
		Payload: map[string]any{},
	})
	hiddenActor := SystemActor()
	hiddenActor.TaskID = h.taskA
	h.appendEvent(EventInput{
		EventID: traceUUID(3002), TenantID: h.tenantA, Scope: h.scopeProjectPriv(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqPriv, Type: "demand.requirement.updated",
		Actor: hiddenActor, OccurredAt: traceBaseTime.Add(time.Minute),
		Refs:    map[string]any{"task_id": h.taskA, "requirement_id": h.reqPriv},
		Payload: map[string]any{},
	})
	h.svc.ContextSource = &staticContextSource{refs: []ContextRef{
		{Kind: ContextKindRequirementBackground, ID: h.reqA, Scope: h.scopeProjectA(), Title: "Requirement A", Version: "v1"},
	}}
	rel, err := h.relations.Add(ctx, RelationInput{
		TenantID: h.tenantA, Scope: h.scopeProjectA(), ActorID: h.adminA,
		SrcKind: "requirement", SrcID: h.reqA, DstKind: "solution", DstID: h.solutionA,
		Kind: "implemented_by", ValidFrom: traceBaseTime.Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("add relation: %v", err)
	}
	base := "/api/collab/v1/context"

	decodePack := func(rec *httptest.ResponseRecorder) (dataEnvelope, ContextPack) {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var env dataEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("context body not JSON: %v body=%s", err, rec.Body.String())
		}
		if env.TraceID == "" || env.AllowedActions == nil || len(env.AllowedActions) != 0 {
			t.Errorf("envelope = %+v", env)
		}
		if strings.Contains(string(env.Data), `"permission"`) || strings.Contains(string(env.Data), `"Permission"`) {
			t.Errorf("context response leaked internal permission field: %s", env.Data)
		}
		var pack ContextPack
		if err := json.Unmarshal(env.Data, &pack); err != nil {
			t.Fatalf("context data not JSON: %v data=%s", err, env.Data)
		}
		return env, pack
	}

	rec := h.do(http.MethodGet, base+"?task_id="+h.taskA+"&as_of="+url.QueryEscape(formatTime(traceBaseTime)), httpHuman(h.memberA), nil)
	_, pack := decodePack(rec)
	if pack.Principal.ActorType != "user" || pack.Principal.ActorID != h.memberA ||
		pack.Principal.UserID != h.memberA || pack.Principal.TenantID != h.tenantA {
		t.Errorf("principal = %+v", pack.Principal)
	}
	if pack.ValidAt != formatTime(traceBaseTime) {
		t.Errorf("valid_at = %q", pack.ValidAt)
	}
	refIDs := map[string]ContextRef{}
	for _, ref := range pack.Refs {
		refIDs[ref.ID+"|"+ref.Kind] = ref
		if ref.ID == h.reqPriv {
			t.Errorf("context leaked hidden project ref: %+v", ref)
		}
	}
	if _, ok := refIDs[h.reqA+"|"+ContextKindRequirementBackground]; !ok {
		t.Errorf("missing requirement ref: %+v", pack.Refs)
	}
	requirementRef := refIDs[h.reqA+"|"+ContextKindRequirementBackground]
	if requirementRef.Title != "Requirement A" || requirementRef.Version != "v1" {
		t.Errorf("context source metadata lost: %+v", requirementRef)
	}
	if _, ok := refIDs[h.solutionA+"|"+ContextKindSolutionVersion]; !ok {
		t.Errorf("missing solution ref: %+v", pack.Refs)
	}
	if _, ok := refIDs[h.evidenceA+"|"+ContextKindEvidence]; !ok {
		t.Errorf("missing evidence ref: %+v", pack.Refs)
	}
	if len(pack.Relations) != 1 || pack.Relations[0].ID != rel.ID {
		t.Errorf("relations = %+v, want %s", pack.Relations, rel.ID)
	}

	// Guest default context.read is allowed and hidden refs remain filtered.
	_, guestPack := decodePack(h.do(http.MethodGet, base+"?task_id="+h.taskA, httpHuman(h.guestA), nil))
	for _, ref := range guestPack.Refs {
		if ref.ID == h.reqPriv {
			t.Errorf("guest context leaked hidden ref: %+v", ref)
		}
	}
	if guestPack.ValidAt != formatTime(h.now) {
		t.Errorf("default as_of valid_at = %q, want service now %q", guestPack.ValidAt, formatTime(h.now))
	}

	// as_of before relation validity excludes the relation.
	_, earlyPack := decodePack(h.do(http.MethodGet, base+"?task_id="+h.taskA+"&as_of="+url.QueryEscape(formatTime(traceBaseTime.Add(-2*time.Hour))), httpHuman(h.memberA), nil))
	if len(earlyPack.Relations) != 0 {
		t.Errorf("relations before valid_from = %+v, want none", earlyPack.Relations)
	}

	// Task-bound agent with project scope gets its principal and context.
	h.policies.Add(collabv1.Policy{
		ID: "agent-allow-all", TenantID: h.tenantA, Scope: h.scopeProjectA(), Action: "*",
		SubjectKind: collabv1.SubjectAgent, SubjectID: h.agentA, Effect: collabv1.EffectAllow, Rev: 1,
	})
	agentPath := base + "?task_id=" + h.taskA + "&scope_kind=project&workspace_id=" + h.wsA1 + "&project_id=" + h.projA
	_, agentPack := decodePack(h.do(http.MethodGet, agentPath, httpTask(h.agentA, h.taskA, h.memberA), nil))
	if agentPack.Principal.ActorType != "agent" || agentPack.Principal.AgentID != h.agentA ||
		agentPack.Principal.ActorID != h.agentA || agentPack.Principal.EffectiveUserID != h.memberA ||
		agentPack.Principal.TaskID != h.taskA {
		t.Errorf("agent principal = %+v", agentPack.Principal)
	}
	// Agent delegation scope does not cover tenant scope.
	assertHTTPError(t, h.do(http.MethodGet, base+"?task_id="+h.taskA, httpTask(h.agentA, h.taskA, h.memberA), nil), http.StatusForbidden, collabv1.CodeDenied)

	// Invalid parameters.
	body := assertHTTPError(t, h.do(http.MethodGet, base, httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	if body.Field != "task_id" {
		t.Errorf("missing task_id field = %q", body.Field)
	}
	body = assertHTTPError(t, h.do(http.MethodGet, base+"?task_id=bad", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	if body.Field != "task_id" {
		t.Errorf("bad task_id field = %q", body.Field)
	}
	body = assertHTTPError(t, h.do(http.MethodGet, base+"?task_id="+h.taskA+"&as_of=bad", httpHuman(h.memberA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
	if body.Field != "as_of" {
		t.Errorf("bad as_of field = %q", body.Field)
	}
	// Guard denies unauthorized scope; platform admin default lacks context.read.
	assertHTTPError(t, h.do(http.MethodGet, base+"?task_id="+h.taskA+"&scope_kind=project&workspace_id="+h.wsA1+"&project_id="+h.projPriv, httpHuman(h.memberA), nil), http.StatusNotFound, collabv1.CodeNotFound)
	assertHTTPError(t, h.do(http.MethodGet, base+"?task_id="+h.taskA+"&tenant_id="+h.tenantA, httpHuman(h.platformUser), nil), http.StatusForbidden, collabv1.CodeDenied)
	assertHTTPError(t, h.do(http.MethodGet, base+"?task_id="+h.taskA, httpHuman(h.restrictedA), nil), http.StatusForbidden, collabv1.CodeDenied)
}

func TestHTTPAuditQueryAndExportEndpoints(t *testing.T) {
	h := newHTTPHarness(t)
	base := "/api/collab/v1"
	h.recordAudit(traceBaseTime.Add(1*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projA, Action: "requirement.transition", ActorID: h.memberA,
		TargetType: "requirement", TargetID: h.reqA, Metadata: map[string]any{"from": "draft", "to": "review"},
	})
	h.recordAudit(traceBaseTime.Add(2*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projA, Action: "template.update", ActorID: h.adminA,
		TargetType: "template", TargetID: h.gateA,
	})
	h.recordAudit(traceBaseTime.Add(3*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projPriv, Action: "policy.manage", ActorID: h.adminA,
		TargetType: "policy", TargetID: traceUUID(702),
	})
	h.recordAudit(traceBaseTime.Add(4*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projA, Action: "sync.failed", ActorType: "system",
		TargetType: "sync_event", TargetID: h.reqA, Result: "failure", ReasonCode: "SYNC_UNAVAILABLE",
	})
	h.recordAudit(traceBaseTime.Add(6*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projA, Action: "requirement.transition", ActorID: h.memberA,
		TargetType: "requirement", TargetID: h.reqA,
	})
	h.recordAudit(traceBaseTime.Add(7*time.Minute), collabv1.AuditRecord{
		TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB, Action: "requirement.transition",
		ActorID: h.outsiderB, TargetType: "requirement", TargetID: h.reqB,
	})
	h.recordAudit(traceBaseTime.Add(8*time.Minute), collabv1.AuditRecord{
		WorkspaceID: h.wsA1, ProjectID: h.projA, Action: "requirement.transition", ActorID: h.adminA,
		TargetType: "requirement", TargetID: h.reqA,
	})
	h.audit.Record(t.Context(), collabv1.AuditRecord{
		OccurredAt: traceBaseTime.Add(9 * time.Minute), Category: collabv1.AuditCategoryCollabSecurity,
		Action: "collab.identity.resolve", Result: "denied", ReasonCode: "tenant_unresolved",
	})
	h.appendEvent(EventInput{
		EventID: traceUUID(4001), TenantID: h.tenantA, Scope: h.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: h.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(h.memberA), OccurredAt: traceBaseTime,
		Refs: map[string]any{"requirement_id": h.reqA}, Payload: map[string]any{"secret": "event-secret-marker"},
	})

	// audit.read is an admin default; members and guests are denied and the
	// denial is recorded as desensitized audit.
	assertHTTPError(t, h.do(http.MethodGet, base+"/audit", httpHuman(h.memberA), nil), http.StatusForbidden, collabv1.CodeDenied)
	assertHTTPError(t, h.do(http.MethodGet, base+"/audit", httpHuman(h.guestA), nil), http.StatusForbidden, collabv1.CodeDenied)
	foundDenial := false
	for _, entry := range h.audit.Entries() {
		if entry.Action == string(collabv1.PermAuditRead) && entry.Result == "denied" && entry.ActorID == h.memberA || entry.Action == string(collabv1.PermAuditRead) && entry.Result == "denied" && entry.ActorID == h.guestA {
			foundDenial = true
		}
	}
	if !foundDenial {
		t.Error("audit.read denial was not recorded")
	}

	// Admin query: filter by action, tenant isolation, pagination, metadata.
	rec := h.do(http.MethodGet, base+"/audit?action=requirement.transition", httpHuman(h.adminA), nil)
	env, entries := h.decodeAuditList(rec)
	if env.TraceID == "" || len(entries) != 3 {
		t.Fatalf("admin requirement.transition audit len=%d trace=%q, want 3 tenant A rows", len(entries), env.TraceID)
	}
	for _, entry := range entries {
		if entry.TenantID != h.tenantA || entry.Action != "requirement.transition" {
			t.Errorf("audit query leaked entry %+v", entry)
		}
	}
	rec = h.do(http.MethodGet, base+"/audit?action=requirement.transition&limit=2", httpHuman(h.adminA), nil)
	page, pageEntries := h.decodeAuditList(rec)
	if len(pageEntries) != 2 || pageEntries[0].ActorID != h.adminA || pageEntries[1].ActorID != h.memberA || page.NextCursor == "" {
		t.Fatalf("audit page1 = %+v cursor=%q", pageEntries, page.NextCursor)
	}
	rec = h.do(http.MethodGet, base+"/audit?action=requirement.transition&limit=2&cursor="+url.QueryEscape(page.NextCursor), httpHuman(h.adminA), nil)
	_, pageEntries = h.decodeAuditList(rec)
	if len(pageEntries) != 1 || pageEntries[0].ActorID != h.memberA || pageEntries[0].OccurredAt != formatTime(traceBaseTime.Add(time.Minute)) {
		t.Fatalf("audit page2 = %+v", pageEntries)
	}
	if pageEntries[0].Metadata["from"] != "draft" || pageEntries[0].Metadata["to"] != "review" {
		t.Errorf("audit metadata = %+v", pageEntries[0].Metadata)
	}

	// Scope containment and additional filters.
	_, projectEntries := h.decodeAuditList(h.do(http.MethodGet, base+"/audit?scope_kind=project&workspace_id="+h.wsA1+"&project_id="+h.projA+"&action=requirement.transition", httpHuman(h.adminA), nil))
	if len(projectEntries) != 3 {
		t.Errorf("project A transition audit len = %d, want 3", len(projectEntries))
	}
	_, privEntries := h.decodeAuditList(h.do(http.MethodGet, base+"/audit?scope_kind=project&workspace_id="+h.wsA1+"&project_id="+h.projPriv, httpHuman(h.adminA), nil))
	for _, entry := range privEntries {
		if entry.Action == "policy.manage" {
			if entry.ProjectID != h.projPriv {
				t.Errorf("projPriv audit entry = %+v", entry)
			}
		} else if entry.Action != string(collabv1.PermAuditRead) {
			t.Errorf("projPriv scope leaked entry %+v", entry)
		}
	}
	_, failEntries := h.decodeAuditList(h.do(http.MethodGet, base+"/audit?result=failure&actor_type=system", httpHuman(h.adminA), nil))
	if len(failEntries) != 1 || failEntries[0].Action != "sync.failed" || failEntries[0].ReasonCode != "SYNC_UNAVAILABLE" {
		t.Errorf("failure audit entries = %+v", failEntries)
	}
	_, prefixEntries := h.decodeAuditList(h.do(http.MethodGet, base+"/audit?action_prefix=template.", httpHuman(h.adminA), nil))
	if len(prefixEntries) != 1 || prefixEntries[0].Action != "template.update" {
		t.Errorf("prefix audit entries = %+v", prefixEntries)
	}
	_, windowEntries := h.decodeAuditList(h.do(http.MethodGet, base+"/audit?from="+url.QueryEscape(formatTime(traceBaseTime.Add(4*time.Minute)))+"&to="+url.QueryEscape(formatTime(traceBaseTime.Add(6*time.Minute))), httpHuman(h.adminA), nil))
	actions := map[string]int{}
	for _, entry := range windowEntries {
		actions[entry.Action]++
	}
	if actions["sync.failed"] != 1 || actions["requirement.transition"] != 1 || actions["template.update"] != 0 || actions["policy.manage"] != 0 {
		t.Errorf("window audit actions = %v", actions)
	}

	// Invalid audit query parameters.
	invalidAudit := []struct {
		query string
		field string
	}{
		{"actor_id=bad", "actor_id"},
		{"target_id=bad", "target_id"},
		{"from=bad", "from"},
		{"to=bad", "to"},
		{"limit=0", "limit"},
		{"cursor=bad", "cursor"},
	}
	for _, tc := range invalidAudit {
		t.Run("invalid audit "+tc.query, func(t *testing.T) {
			body := assertHTTPError(t, h.do(http.MethodGet, base+"/audit?"+tc.query, httpHuman(h.adminA), nil), http.StatusBadRequest, collabv1.CodeInvalidField)
			if body.Field != tc.field {
				t.Errorf("field = %q, want %q", body.Field, tc.field)
			}
		})
	}

	// Platform administrator has only the read-only audit default: GET /audit
	// works with an explicit tenant, GET /audit/export is denied.
	rec = h.do(http.MethodGet, base+"/audit?tenant_id="+h.tenantA+"&action=template.update", httpHuman(h.platformUser), nil)
	_, platformEntries := h.decodeAuditList(rec)
	if len(platformEntries) != 1 || platformEntries[0].Action != "template.update" {
		t.Errorf("platform admin audit entries = %+v", platformEntries)
	}
	assertHTTPError(t, h.do(http.MethodGet, base+"/audit/export?tenant_id="+h.tenantA, httpHuman(h.platformUser), nil), http.StatusForbidden, collabv1.CodeDenied)

	// Audit export requires audit.export (not audit.read); member is denied.
	assertHTTPError(t, h.do(http.MethodGet, base+"/audit/export", httpHuman(h.memberA), nil), http.StatusForbidden, collabv1.CodeDenied)
	assertHTTPError(t, h.do(http.MethodGet, base+"/audit/export", httpHuman(h.guestA), nil), http.StatusForbidden, collabv1.CodeDenied)

	// Admin export returns CSV for the authorized scope, records completion
	// audit, and never exposes event payload content.
	rec = h.do(http.MethodGet, base+"/audit/export?scope_kind=project&workspace_id="+h.wsA1+"&project_id="+h.projA+"&action=requirement.transition", httpHuman(h.adminA), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit export status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("export content-type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="audit.csv"` {
		t.Errorf("export content-disposition = %q", got)
	}
	traceHeader := rec.Header().Get(collabv1.HeaderTraceID)
	if traceHeader == "" {
		t.Error("audit export missing trace header")
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse audit csv: %v body=%s", err, rec.Body.String())
	}
	if len(rows) != 4 {
		t.Fatalf("audit csv rows = %d, want header + 3 transitions", len(rows))
	}
	wantHeader := "id,occurred_at,tenant_id,workspace_id,project_id,category,action,actor_type,actor_id,target_type,target_id,result,reason_code,metadata,request_id,ip"
	if strings.Join(rows[0], ",") != wantHeader {
		t.Errorf("audit csv header = %v", rows[0])
	}
	for _, row := range rows[1:] {
		if row[1] == "" || row[2] != h.tenantA || row[4] != h.projA || row[6] != "requirement.transition" {
			t.Errorf("audit csv row = %v", row)
		}
	}
	if strings.Contains(rec.Body.String(), "event-secret-marker") {
		t.Error("audit export leaked event payload content")
	}
	completed := 0
	for _, entry := range h.audit.Entries() {
		if entry.Action == string(collabv1.PermAuditExport) && entry.Result == "success" && entry.Metadata["phase"] == "completed" {
			completed++
			if entry.ActorID != h.adminA || entry.TenantID != h.tenantA || entry.ProjectID != h.projA ||
				entry.RequestID != traceHeader || entry.Metadata["path"] != collabv1.APIPrefix+"/audit/export" {
				t.Errorf("export completion audit = %+v", entry)
			}
		}
	}
	if completed != 1 {
		t.Errorf("completed export audit records = %d, want 1", completed)
	}
	// Audit responses never contain process-event payloads.
	rawAudit := h.do(http.MethodGet, base+"/audit?action=requirement.transition", httpHuman(h.adminA), nil).Body.String()
	if strings.Contains(rawAudit, "event-secret-marker") || strings.Contains(rawAudit, `"payload"`) {
		t.Error("audit query leaked event content")
	}
}
