package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type hiddenParityEndpoint struct {
	name   string
	path   string
	action string
	body   func(reqID string) map[string]any
}

type hiddenParityFixture struct {
	hiddenProjID string
	hiddenTplID  string
	marker       string
	hiddenReqID  string
	missingReqID string
	visibleReqID string
	visibleScope Scope
	otherScope   Scope
	hiddenScope  Scope
	memberA      string
	endpoints    []hiddenParityEndpoint
}

func hiddenParityEndpoints(f *hiddenParityFixture) []hiddenParityEndpoint {
	return []hiddenParityEndpoint{
		{
			name:   "acceptances",
			path:   APIPrefix + "/acceptances",
			action: "acceptance.create",
			body: func(reqID string) map[string]any {
				return map[string]any{
					"scope":   f.visibleScope,
					"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
					"key":     "final_check",
				}
			},
		},
		{
			name:   "gates",
			path:   APIPrefix + "/gates",
			action: "gate.create",
			body: func(reqID string) map[string]any {
				return map[string]any{
					"scope":   f.visibleScope,
					"subject": map[string]any{"kind": "requirement", "id": reqID},
					"stage":   "S1",
				}
			},
		},
		{
			name:   "handovers",
			path:   APIPrefix + "/handovers",
			action: "handover.create",
			body: func(reqID string) map[string]any {
				return map[string]any{
					"scope":    f.visibleScope,
					"subject":  map[string]any{"kind": "requirement", "id": reqID},
					"to_state": "approved",
					"receivers": []any{
						map[string]any{"kind": "user", "id": f.memberA},
					},
				}
			},
		},
	}
}

func decodeParityErrorBody(t *testing.T, rec *httptest.ResponseRecorder) (int, string, string) {
	t.Helper()
	var e Error
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, e.Code, e.Message
}

func deniedAuditsSince(records []AuditRecord, from int, action, actorID string) []AuditRecord {
	out := make([]AuditRecord, 0)
	for _, rec := range records[from:] {
		if rec.Action == action && rec.ActorID == actorID && rec.Result == "denied" {
			out = append(out, rec)
		}
	}
	return out
}

func assertHiddenParityResponseClean(t *testing.T, name string, rec *httptest.ResponseRecorder, hiddenProj, hiddenTpl, marker string) {
	t.Helper()
	body := rec.Body.String()
	if strings.Contains(body, hiddenProj) || strings.Contains(body, hiddenTpl) || strings.Contains(body, marker) {
		t.Errorf("%s hidden non-covering response leaked hidden metadata: %s", name, body)
	}
}

func assertHiddenParityDeniedAudits(t *testing.T, name string, audits []AuditRecord, hiddenProj, hiddenTpl, marker string) {
	t.Helper()
	if len(audits) == 0 {
		t.Fatalf("%s hidden non-covering attempt emitted no denied audit", name)
	}
	for _, rec := range audits {
		if rec.ReasonCode != CodeNotFound {
			t.Errorf("%s hidden non-covering denial audit reason = %v, want %s", name, rec.ReasonCode, CodeNotFound)
		}
		if rec.Metadata["code"] != CodeNotFound {
			t.Errorf("%s hidden non-covering denial audit metadata code = %v, want %s", name, rec.Metadata["code"], CodeNotFound)
		}
		if rec.TargetID != "" {
			t.Errorf("%s hidden non-covering denial audit retained target id %q", name, rec.TargetID)
		}
		md, _ := json.Marshal(rec.Metadata)
		if strings.Contains(string(md), hiddenProj) || strings.Contains(string(md), hiddenTpl) || strings.Contains(string(md), marker) {
			t.Errorf("%s hidden non-covering denial audit leaked hidden metadata: %s", name, md)
		}
	}
}

func assertHiddenParityCases(
	t *testing.T,
	f *hiddenParityFixture,
	do func(path string, body map[string]any, key string) *httptest.ResponseRecorder,
	auditRecords func() []AuditRecord,
	rowCounts func(reqID string) (acceptances, gates, handovers int),
) {
	t.Helper()
	for _, tc := range f.endpoints {
		beforeAcc, beforeGate, beforeHandover := rowCounts(f.hiddenReqID)

		recordsBefore := len(auditRecords())
		hiddenRec := do(tc.path, tc.body(f.hiddenReqID), "parity-hidden-"+tc.name)
		hiddenStatus, hiddenCode, hiddenMsg := decodeParityErrorBody(t, hiddenRec)
		if hiddenStatus != http.StatusNotFound || hiddenCode != CodeNotFound {
			t.Errorf("%s hidden object with non-covering requested scope = %d %s (%q), want 404 NOT_FOUND",
				tc.name, hiddenStatus, hiddenCode, hiddenMsg)
		}
		assertHiddenParityResponseClean(t, tc.name, hiddenRec, f.hiddenProjID, f.hiddenTplID, f.marker)
		denied := deniedAuditsSince(auditRecords(), recordsBefore, tc.action, f.memberA)
		assertHiddenParityDeniedAudits(t, tc.name, denied, f.hiddenProjID, f.hiddenTplID, f.marker)

		afterAcc, afterGate, afterHandover := rowCounts(f.hiddenReqID)
		if afterAcc != beforeAcc || afterGate != beforeGate || afterHandover != beforeHandover {
			t.Errorf("%s hidden rows changed on non-covering create: acc %d->%d gate %d->%d handover %d->%d",
				tc.name, beforeAcc, afterAcc, beforeGate, afterGate, beforeHandover, afterHandover)
		}

		// Control: a missing requirement returns the exact same 404 shape.
		missingRec := do(tc.path, tc.body(f.missingReqID), "parity-missing-"+tc.name)
		missingStatus, missingCode, missingMsg := decodeParityErrorBody(t, missingRec)
		if missingStatus != hiddenStatus || missingCode != hiddenCode || missingMsg != hiddenMsg {
			t.Errorf("%s hidden/missing parity mismatch: hidden=%d/%s/%q missing=%d/%s/%q",
				tc.name, hiddenStatus, hiddenCode, hiddenMsg, missingStatus, missingCode, missingMsg)
		}

		// A readable object whose scope is not covered by the requested scope
		// is still evaluated by AuthorizeObject and returns 422 SCOPE_MISMATCH.
		beforeVisAcc, beforeVisGate, beforeVisHandover := rowCounts(f.visibleReqID)
		visibleBody := tc.body(f.visibleReqID)
		visibleBody["scope"] = f.otherScope
		recordsBefore = len(auditRecords())
		visibleRec := do(tc.path, visibleBody, "parity-visible-"+tc.name)
		visibleStatus, visibleCode, visibleMsg := decodeParityErrorBody(t, visibleRec)
		if visibleStatus != http.StatusUnprocessableEntity || visibleCode != CodeScopeMismatch {
			t.Errorf("%s readable object with non-covering requested scope = %d %s (%q), want 422 SCOPE_MISMATCH",
				tc.name, visibleStatus, visibleCode, visibleMsg)
		}
		visibleDenied := deniedAuditsSince(auditRecords(), recordsBefore, tc.action, f.memberA)
		sawScopeMismatch := false
		for _, rec := range visibleDenied {
			if rec.ReasonCode == CodeScopeMismatch && rec.Metadata["code"] == CodeScopeMismatch {
				sawScopeMismatch = true
			}
		}
		if !sawScopeMismatch {
			t.Errorf("%s readable non-covering scope emitted no SCOPE_MISMATCH denied audit", tc.name)
		}
		afterVisAcc, afterVisGate, afterVisHandover := rowCounts(f.visibleReqID)
		if afterVisAcc != beforeVisAcc || afterVisGate != beforeVisGate || afterVisHandover != beforeVisHandover {
			t.Errorf("%s readable rows changed on SCOPE_MISMATCH create: acc %d->%d gate %d->%d handover %d->%d",
				tc.name, beforeVisAcc, afterVisAcc, beforeVisGate, afterVisGate, beforeVisHandover, afterVisHandover)
		}
	}
}

func memoryHiddenParityRowCounts(t *testing.T, h *acceptanceHarness, scope Scope, reqID string) (int, int, int) {
	t.Helper()
	acceptances, err := h.acceptances.List(context.Background(), h.tenantA, scope, AcceptanceFilter{
		SubjectKind: AcceptanceSubjectRequirement,
		SubjectID:   reqID,
	})
	if err != nil {
		t.Fatalf("list acceptance rows: %+v", err)
	}
	gates, err := h.gates.List(context.Background(), h.tenantA, scope, GateFilter{
		SubjectKind: GateSubjectRequirement,
		SubjectID:   reqID,
	})
	if err != nil {
		t.Fatalf("list gate rows: %+v", err)
	}
	handovers, err := h.handoverStore.List(context.Background(), h.tenantA, scope, HandoverFilter{
		SubjectKind: "requirement",
		SubjectID:   reqID,
	})
	if err != nil {
		t.Fatalf("list handover rows: %+v", err)
	}
	return len(acceptances), len(gates), len(handovers)
}

func pgHiddenParityRowCounts(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, reqID string) (int, int, int) {
	t.Helper()
	var handovers int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.handover WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid`, tenantID, reqID).Scan(&handovers); err != nil {
		t.Fatalf("count handover rows: %v", err)
	}
	return pgAcceptanceCount(t, pool, ctx, tenantID, reqID),
		pgGateCount(t, pool, ctx, tenantID, reqID),
		handovers
}

func TestCreateHiddenObjectNonCoveringScopeParityMemory(t *testing.T) {
	h := newAcceptanceHarness(t)
	const marker = "HIDDEN-NONCOVER-PARITY-MARKER"
	cfg := acceptanceWorkflowConfig(AcceptanceDef{
		Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: marker,
	})
	cfg.Gates = []GateDef{{
		Stage: "S1", Name: "Product gate", Enabled: boolRef(true),
		Roles: []string{DefaultRoleProductManager}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent,
	}}

	hiddenProj := testUUID(t, 990)
	hiddenScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, hiddenProj)
	h.dir.AddProject(ProjectRecord{ID: hiddenProj, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProjectMember(hiddenProj, h.adminA)
	hiddenTpl := h.createActiveConfig(t, h.adminA, hiddenScope, "workflow", "Hidden parity workflow", cfg)
	hiddenTplID := hiddenTpl["id"].(string)
	hiddenReq := h.createRequirement(t, h.adminA, map[string]any{
		"scope":    hiddenScope,
		"type":     "workflow",
		"title":    "Hidden parity requirement",
		"owner":    h.adminA,
		"priority": "p1",
		"roles":    []any{map[string]any{"role": DefaultRoleProductManager, "users": []string{h.adminA}}},
	})

	// Visible project with its own template and readable requirement.
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Visible parity workflow", cfg)
	visibleReq := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    "Visible parity requirement",
		"owner":    h.leadA,
		"priority": "p1",
	})

	f := &hiddenParityFixture{
		hiddenProjID: hiddenProj,
		hiddenTplID:  hiddenTplID,
		marker:       marker,
		hiddenReqID:  hiddenReq["id"].(string),
		missingReqID: testUUID(t, 991),
		visibleReqID: visibleReq["id"].(string),
		visibleScope: h.proj1Scope(),
		otherScope:   h.proj2Scope(),
		hiddenScope:  hiddenScope,
		memberA:      h.memberA,
	}
	f.endpoints = hiddenParityEndpoints(f)

	if rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+f.hiddenReqID, h.memberA, "", nil); rec.Code == http.StatusOK {
		t.Fatalf("control failed: memberA read hidden requirement: %s", rec.Body.String())
	}

	rowCounts := func(reqID string) (int, int, int) {
		scope := f.visibleScope
		if reqID == f.hiddenReqID {
			scope = f.hiddenScope
		}
		return memoryHiddenParityRowCounts(t, h, scope, reqID)
	}
	do := func(path string, body map[string]any, key string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, path, h.memberA, jsonBody(body), writeHeaders(h.nextKey(key), ""))
	}
	assertHiddenParityCases(t, f, do, h.audit.Records, rowCounts)
}

func TestCreateHiddenObjectNonCoveringScopeParityPostgres(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	const marker = "HIDDEN-NONCOVER-PARITY-PG-MARKER"
	cfg := acceptanceWorkflowConfig(AcceptanceDef{
		Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: marker,
	})
	cfg.Gates = []GateDef{{
		Stage: "S1", Name: "Product gate", Enabled: boolRef(true),
		Roles: []string{DefaultRoleProductManager}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent,
	}}
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)

	hiddenProj := testUUID(t, 992)
	hiddenScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, hiddenProj)
	h.dir.AddProject(ProjectRecord{ID: hiddenProj, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProjectMember(hiddenProj, h.adminA)
	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	hiddenRec := TemplateRecord{Scope: hiddenScope, Type: "workflow", Name: "Hidden parity PG workflow"}
	hiddenRec.ApplyTemplateConfig(cfg)
	hiddenCreated, cerr := h.pgTemplates.Create(ctx, hiddenRec, h.adminA, seedTime)
	if cerr != nil {
		t.Fatalf("create hidden PG template: %+v", cerr)
	}
	hiddenActive, cerr := h.pgTemplates.UpdateState(ctx, h.tenantA, hiddenCreated.ID, hiddenCreated.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, seedTime.Add(time.Second))
	if cerr != nil {
		t.Fatalf("activate hidden PG template: %+v", cerr)
	}
	hiddenReq := h.createRequirement(t, h.adminA, map[string]any{
		"scope":    hiddenScope,
		"type":     "workflow",
		"title":    "Hidden parity PG requirement",
		"owner":    h.adminA,
		"priority": "p1",
		"roles":    []any{map[string]any{"role": DefaultRoleProductManager, "users": []string{h.adminA}}},
	})
	visibleReqID := h.newReq(t, h.memberA, h.leadA, "Visible parity PG requirement", nil)

	f := &hiddenParityFixture{
		hiddenProjID: hiddenProj,
		hiddenTplID:  hiddenActive.ID,
		marker:       marker,
		hiddenReqID:  hiddenReq["id"].(string),
		missingReqID: testUUID(t, 993),
		visibleReqID: visibleReqID,
		visibleScope: h.proj1Scope(),
		otherScope:   h.proj2Scope(),
		hiddenScope:  hiddenScope,
		memberA:      h.memberA,
	}
	f.endpoints = hiddenParityEndpoints(f)

	if rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+f.hiddenReqID, h.memberA, "", nil); rec.Code == http.StatusOK {
		t.Fatalf("control failed: PG memberA read hidden requirement: %s", rec.Body.String())
	}

	rowCounts := func(reqID string) (int, int, int) {
		return pgHiddenParityRowCounts(t, pool, ctx, h.tenantA, reqID)
	}
	do := func(path string, body map[string]any, key string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, path, h.memberA, jsonBody(body), writeHeaders(h.nextKey(key), ""))
	}
	assertHiddenParityCases(t, f, do, h.audit.Records, rowCounts)
}
