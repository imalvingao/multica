package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// findAssociationDenial returns the most recent denied audit record for an
// association operation, failing when none was written.
func findAssociationDenial(t *testing.T, sink *MemoryAuditSink, action Permission, reason, relation string) AuditRecord {
	t.Helper()
	records := sink.Records()
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if rec.Result != "denied" || rec.Action != string(action) || rec.ReasonCode != reason {
			continue
		}
		if relation != "" && fmt.Sprint(rec.Metadata["relation"]) != relation {
			continue
		}
		return rec
	}
	t.Fatalf("missing denied association audit action=%s reason=%s relation=%s; records=%+v", action, reason, relation, records)
	return AuditRecord{}
}

func assertAuditNoIdentifiers(t *testing.T, rec AuditRecord, forbidden ...string) {
	t.Helper()
	values := []string{
		rec.TenantID, rec.WorkspaceID, rec.ProjectID, rec.TargetID,
		rec.ActorID, rec.RequestID,
	}
	for _, v := range rec.Metadata {
		values = append(values, fmt.Sprint(v))
	}
	for _, id := range forbidden {
		if id == "" {
			continue
		}
		for _, value := range values {
			if strings.Contains(value, id) {
				t.Errorf("audit record leaks identifier %q in %q: %+v", id, value, rec)
			}
		}
	}
}

func TestAssociationAuditIterationRequirementRejections(t *testing.T) {
	h, store := newPlanningHTTPHarness(t)
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}

	createIteration := func(key string, scope Scope) map[string]any {
		rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
			"scope": scope, "name": "Audit sprint", "start_at": "2027-01-04T00:00:00Z",
		}), writeHeaders(key, ""))
		return decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	}
	projIter := createIteration("audit-iter-proj", projA)
	projIterID := projIter["id"].(string)
	tenantIter := createIteration("audit-iter-tenant", tenantScope)
	tenantIterID := tenantIter["id"].(string)
	wsIter := createIteration("audit-iter-ws", wsScope)
	wsIterID := wsIter["id"].(string)

	cases := []struct {
		name            string
		iterID          string
		requirementIDs  []string
		wantStatus      int
		wantCode        string
		forbidden       []string
		wantTenantScope bool
		wantTargetID    string
		wantWorkspaceID string
		wantProjectID   string
	}{
		{
			name:            "project iteration sibling project requirement",
			iterID:          projIterID,
			requirementIDs:  []string{h.reqA2},
			wantStatus:      http.StatusUnprocessableEntity,
			wantCode:        CodeScopeMismatch,
			forbidden:       []string{h.reqA2, h.projA2},
			wantTargetID:    projIterID,
			wantWorkspaceID: h.wsA1,
			wantProjectID:   h.projA,
		},
		{
			name:            "project iteration private project requirement",
			iterID:          projIterID,
			requirementIDs:  []string{h.reqPriv},
			wantStatus:      http.StatusUnprocessableEntity,
			wantCode:        CodeScopeMismatch,
			forbidden:       []string{h.reqPriv, h.projPriv},
			wantTargetID:    projIterID,
			wantWorkspaceID: h.wsA1,
			wantProjectID:   h.projA,
		},
		{
			name:            "project iteration mixed out-of-scope requirements",
			iterID:          projIterID,
			requirementIDs:  []string{h.reqA2, h.reqPriv},
			wantStatus:      http.StatusUnprocessableEntity,
			wantCode:        CodeScopeMismatch,
			forbidden:       []string{h.reqA2, h.projA2, h.reqPriv, h.projPriv},
			wantTargetID:    projIterID,
			wantWorkspaceID: h.wsA1,
			wantProjectID:   h.projA,
		},
		{
			name:            "tenant iteration cross-tenant requirement",
			iterID:          tenantIterID,
			requirementIDs:  []string{h.reqB},
			wantStatus:      http.StatusNotFound,
			wantCode:        CodeNotFound,
			forbidden:       []string{h.reqB, h.tenantB, h.wsB1, h.projB},
			wantTenantScope: true,
		},
		{
			name:            "workspace iteration cross-tenant requirement",
			iterID:          wsIterID,
			requirementIDs:  []string{h.reqB},
			wantStatus:      http.StatusNotFound,
			wantCode:        CodeNotFound,
			forbidden:       []string{h.reqB, h.tenantB, h.wsB1, h.projB},
			wantTenantScope: true,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeIter, aerr := store.GetIteration(t.Context(), mustUUID(t, tc.iterID))
			if aerr != nil {
				t.Fatalf("get iteration before: %+v", aerr)
			}
			beforeEvents := len(store.Events())
			beforeOutbox := len(store.Outbox())
			h.audit.Reset()

			rec := h.do(http.MethodPatch, APIPrefix+"/iterations/"+tc.iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
				"requirement_ids": tc.requirementIDs,
			}), writeHeaders(fmt.Sprintf("audit-iter-patch-%d", i), fmt.Sprint(beforeIter.Rev)))
			assertError(t, rec, tc.wantStatus, tc.wantCode)

			audit := findAssociationDenial(t, h.audit, PermIterationUpdate, tc.wantCode, "requirement")
			if audit.TenantID != h.tenantA || audit.Category != AuditCategoryCollab || audit.TargetType != "iteration" {
				t.Errorf("association audit core = %+v", audit)
			}
			if audit.Metadata["method"] != http.MethodPatch || audit.Metadata["path"] != APIPrefix+"/iterations/{id}" {
				t.Errorf("association audit route = %+v", audit.Metadata)
			}
			if audit.Metadata["relation"] != "requirement" || audit.Metadata["field"] != nil {
				t.Errorf("association audit relation metadata = %+v", audit.Metadata)
			}
			if tc.wantTenantScope {
				if audit.Metadata["cross_tenant"] != true || audit.Metadata["scope_kind"] != "tenant" {
					t.Errorf("cross-tenant association audit metadata = %+v", audit.Metadata)
				}
				if audit.WorkspaceID != "" || audit.ProjectID != "" || audit.TargetID != "" {
					t.Errorf("cross-tenant association audit must be desensitized: %+v", audit)
				}
			} else {
				if _, cross := audit.Metadata["cross_tenant"]; cross {
					t.Errorf("same-tenant association audit marked cross_tenant: %+v", audit)
				}
				if audit.Metadata["scope_kind"] != string(ScopeKindProject) {
					t.Errorf("same-tenant association audit scope_kind = %v", audit.Metadata["scope_kind"])
				}
				if audit.TenantID != h.tenantA || audit.WorkspaceID != tc.wantWorkspaceID || audit.ProjectID != tc.wantProjectID || audit.TargetID != tc.wantTargetID {
					t.Errorf("same-tenant association audit identifiers = %+v, want workspace=%s project=%s target=%s", audit, tc.wantWorkspaceID, tc.wantProjectID, tc.wantTargetID)
				}
			}
			assertAuditNoIdentifiers(t, audit, tc.forbidden...)

			// The rejection must not mutate the iteration, emit an event or
			// enqueue an outbox row.
			afterIter, aerr := store.GetIteration(t.Context(), mustUUID(t, tc.iterID))
			if aerr != nil {
				t.Fatalf("get iteration after: %+v", aerr)
			}
			if afterIter.Rev != beforeIter.Rev || len(afterIter.RequirementIDs) != len(beforeIter.RequirementIDs) {
				t.Errorf("rejected patch mutated iteration: before=%+v after=%+v", beforeIter, afterIter)
			}
			for i := range beforeIter.RequirementIDs {
				if afterIter.RequirementIDs[i] != beforeIter.RequirementIDs[i] {
					t.Errorf("rejected patch changed requirement ids: before=%v after=%v", beforeIter.RequirementIDs, afterIter.RequirementIDs)
					break
				}
			}
			if len(store.Events()) != beforeEvents {
				t.Errorf("rejected patch emitted %d events", len(store.Events())-beforeEvents)
			}
			if len(store.Outbox()) != beforeOutbox {
				t.Errorf("rejected patch emitted %d outbox rows", len(store.Outbox())-beforeOutbox)
			}
		})
	}
	_ = projA2
}

func TestAssociationAuditAttachmentRequirementRejections(t *testing.T) {
	h := newReqHarness(t)
	reqID := setupChildRequirement(t, h, h.proj1Scope())
	h.createActiveConfig(t, h.adminA, h.proj2Scope(), "workflow", "Workflow proj2", requirementWorkflowConfig())
	otherProjReq := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj2Scope(), "type": "workflow", "title": "Other project requirement",
	})["id"].(string)
	attachments := func() int {
		h.attStore.mu.Lock()
		defer h.attStore.mu.Unlock()
		return len(h.attStore.records)
	}

	t.Run("same-tenant scope mismatch", func(t *testing.T) {
		before := attachments()
		h.audit.Reset()
		rec := h.uploadAttachment(t, h.memberA, uploadFields(h.proj1Scope(), otherProjReq, ""), "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)

		audit := findAssociationDenial(t, h.audit, PermAttachmentCreate, CodeScopeMismatch, "requirement")
		if audit.TenantID != h.tenantA || audit.Category != AuditCategoryCollab || audit.TargetType != "attachment" {
			t.Errorf("same-tenant attachment audit core = %+v", audit)
		}
		if audit.WorkspaceID != h.wsA1 || audit.ProjectID != h.projA1 {
			t.Errorf("same-tenant attachment audit scope = %+v", audit)
		}
		if _, cross := audit.Metadata["cross_tenant"]; cross {
			t.Errorf("same-tenant attachment audit marked cross_tenant: %+v", audit)
		}
		if audit.Metadata["relation"] != "requirement" || audit.Metadata["method"] != http.MethodPost || audit.Metadata["path"] != APIPrefix+"/attachments" {
			t.Errorf("same-tenant attachment audit metadata = %+v", audit.Metadata)
		}
		assertAuditNoIdentifiers(t, audit, otherProjReq, h.projA2)
		if got := attachments(); got != before {
			t.Errorf("rejected upload stored %d attachments", got-before)
		}
	})

	t.Run("cross-tenant scope mismatch", func(t *testing.T) {
		before := attachments()
		h.audit.Reset()
		scope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantB}
		rec := h.uploadAttachment(t, h.adminB, uploadFields(scope, reqID, ""), "ok.txt", "text/plain", []byte("ok"))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)

		audit := findAssociationDenial(t, h.audit, PermAttachmentCreate, CodeNotFound, "requirement")
		if audit.TenantID != h.tenantB || audit.Category != AuditCategoryCollab || audit.TargetType != "attachment" {
			t.Errorf("cross-tenant attachment audit core = %+v", audit)
		}
		if audit.Metadata["cross_tenant"] != true || audit.Metadata["scope_kind"] != "tenant" {
			t.Errorf("cross-tenant attachment audit metadata = %+v", audit.Metadata)
		}
		if audit.WorkspaceID != "" || audit.ProjectID != "" || audit.TargetID != "" {
			t.Errorf("cross-tenant attachment audit must be desensitized: %+v", audit)
		}
		if audit.Metadata["relation"] != "requirement" || audit.Metadata["method"] != http.MethodPost || audit.Metadata["path"] != APIPrefix+"/attachments" {
			t.Errorf("cross-tenant attachment audit metadata = %+v", audit.Metadata)
		}
		assertAuditNoIdentifiers(t, audit, h.tenantA, h.wsA1, h.projA1, reqID)
		if got := attachments(); got != before {
			t.Errorf("rejected upload stored %d attachments", got-before)
		}
	})
}

func TestAssociationAuditPlanningCallSites(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	createIterationReq := func(t *testing.T, h *testHarness, scope Scope) IterationCreateRequest {
		t.Helper()
		return IterationCreateRequest{
			Scope:   &scope,
			Name:    planningRawJSON(t, "Sprint"),
			StartAt: planningRawJSON(t, start.Format(time.RFC3339)),
		}
	}
	majorReq := func(t *testing.T, scope Scope, content any) ReleaseCreateRequest {
		t.Helper()
		raw := json.RawMessage(`[]`)
		if content != nil {
			raw = planningRawJSON(t, content)
		}
		return ReleaseCreateRequest{
			Scope: &scope, Number: planningRawJSON(t, "1.0.0"), Kind: planningRawJSON(t, "major"),
			Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/1.0.0"), Content: raw,
		}
	}

	t.Run("iteration create reference rejection", func(t *testing.T) {
		h, svc, _, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()

		h.audit.Reset()
		req := createIterationReq(t, h, projA)
		req.RequirementIDs = planningRawJSON(t, []string{h.reqA2})
		if _, aerr := svc.CreateIteration(ctx, admin, projA, req); aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("create with out-of-scope requirement = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermIterationCreate, CodeScopeMismatch, "requirement")
		if audit.TenantID != h.tenantA || audit.TargetType != "iteration" {
			t.Errorf("iteration create audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqA2, h.projA2)

		h.audit.Reset()
		req = createIterationReq(t, h, projA)
		req.RequirementIDs = planningRawJSON(t, []string{h.reqB})
		if _, aerr := svc.CreateIteration(ctx, admin, projA, req); aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("create with cross-tenant requirement = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermIterationCreate, CodeNotFound, "requirement")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("cross-tenant iteration create audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqB, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("iteration scope change stored requirement coverage", func(t *testing.T) {
		h, svc, store, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
		wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
		req := createIterationReq(t, h, wsA1)
		req.RequirementIDs = planningRawJSON(t, []string{h.reqA})
		iter, aerr := svc.CreateIteration(ctx, admin, wsA1, req)
		if aerr != nil {
			t.Fatalf("create iteration: %+v", aerr)
		}
		iterID := mustUUID(t, iter.ID)
		beforeEvents, beforeOutbox := len(store.Events()), len(store.Outbox())
		h.audit.Reset()
		_, aerr = svc.PatchIteration(ctx, admin, wsA1, iterID, IterationPatchRequest{
			Scope: planningRawJSON(t, wsA2), RequirementIDs: json.RawMessage(`[]`),
		}, 1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("scope change with out-of-scope stored requirement = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermIterationScopeChange, CodeScopeMismatch, "requirement")
		if audit.TenantID != h.tenantA || audit.TargetID != iterID.String() {
			t.Errorf("iteration coverage audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqA, h.projA)
		if len(store.Events()) != beforeEvents || len(store.Outbox()) != beforeOutbox {
			t.Errorf("rejected coverage change emitted events/outbox")
		}
	})

	t.Run("iteration update existing requirement readability rejection", func(t *testing.T) {
		h, svc, store, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		iter, aerr := svc.CreateIteration(ctx, admin, projA, createIterationReq(t, h, projA))
		if aerr != nil {
			t.Fatalf("create iteration: %+v", aerr)
		}
		iterID := mustUUID(t, iter.ID)
		stored, aerr := store.GetIteration(ctx, iterID)
		if aerr != nil {
			t.Fatalf("get iteration: %+v", aerr)
		}
		stored.RequirementIDs = []uuid.UUID{mustUUID(t, h.reqPriv)}
		store.mu.Lock()
		store.iterations[iterID] = cloneIteration(stored)
		store.mu.Unlock()
		h.reqs.setTransform(func(_ int, info RequirementInfo) (RequirementInfo, *Error) {
			if info.ID.String() == h.reqPriv {
				return RequirementInfo{}, ErrNotFound()
			}
			return info, nil
		})
		h.audit.Reset()
		member := planningUser(h.tenantA, h.memberA)
		_, aerr = svc.PatchIteration(ctx, member, projA, iterID, IterationPatchRequest{
			RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		}, 1)
		if aerr == nil || aerr.Code != CodeDenied {
			t.Fatalf("patch with unreadable existing requirement = %+v, want 403 DENIED", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermIterationUpdate, CodeDenied, "requirement")
		if audit.TenantID != h.tenantA || audit.TargetID != iterID.String() {
			t.Errorf("existing requirement readability audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqPriv, h.projPriv)
	})

	t.Run("iteration read filters out-of-scope requirement without rejection audit", func(t *testing.T) {
		h, store := newPlanningHTTPHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		iter, aerr := store.CreateIteration(ctx, Iteration{
			RecordMeta: shared.RecordMeta{
				ID: uuid.New(), TenantID: mustUUID(t, h.tenantA), ScopeKind: shared.ScopeKind(ScopeKindProject),
				WorkspaceID: ptrUUID(h.wsA1), ProjectID: ptrUUID(h.projA), ScopeKey: mustUUID(t, h.projA),
				Rev: 1, CreatedBy: mustUUID(t, h.adminA), UpdatedBy: mustUUID(t, h.adminA),
			},
			Name: "Sprint", StartAt: start, State: IterationStatusPlan,
		}, PlanningEventSpec{Action: PlanningActionCreated, Actor: eventActorFromIdentity(admin, mustUUID(t, h.adminA))}, nil)
		if aerr != nil {
			t.Fatalf("seed iteration: %+v", aerr)
		}
		iterID := iter.ID
		stored, _ := store.GetIteration(ctx, iterID)
		stored.RequirementIDs = []uuid.UUID{mustUUID(t, h.reqA), mustUUID(t, h.reqA2)}
		store.mu.Lock()
		store.iterations[iterID] = cloneIteration(stored)
		store.mu.Unlock()
		h.audit.Reset()
		rec := h.do(http.MethodGet, APIPrefix+"/iterations/"+iterID.String(), humanP(h.memberA), "", nil)
		data := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
		ids := data["requirement_ids"].([]any)
		if len(ids) != 1 || ids[0] != h.reqA {
			t.Errorf("filtered requirement_ids = %#v", ids)
		}
		for _, a := range h.audit.Records() {
			if a.Result == "denied" {
				t.Errorf("read filtering must not write denial audit: %+v", a)
			}
		}
	})

	t.Run("iteration scope change reverse release edge", func(t *testing.T) {
		h, svc, store, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
		iter, aerr := svc.CreateIteration(ctx, admin, projA, createIterationReq(t, h, projA))
		if aerr != nil {
			t.Fatalf("create iteration: %+v", aerr)
		}
		rel, aerr := svc.CreateRelease(ctx, admin, projA, majorReq(t, projA, []map[string]any{{"kind": "iteration", "id": iter.ID}}))
		if aerr != nil {
			t.Fatalf("create release referencing iteration: %+v", aerr)
		}
		beforeEvents := len(store.Events())
		h.audit.Reset()
		_, aerr = svc.PatchIteration(ctx, admin, projA, mustUUID(t, iter.ID), IterationPatchRequest{
			Scope: planningRawJSON(t, projA2),
		}, 1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("iteration scope change with reverse release edge = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermIterationScopeChange, CodeScopeMismatch, "edge")
		if audit.TenantID != h.tenantA || audit.TargetID != iter.ID {
			t.Errorf("reverse release edge audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, rel.ID)
		if len(store.Events()) != beforeEvents {
			t.Errorf("rejected reverse edge change emitted event")
		}
	})

	t.Run("release parent cross-scope and cross-tenant", func(t *testing.T) {
		h, svc, _, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
		parent, aerr := svc.CreateRelease(ctx, admin, projA2, majorReq(t, projA2, nil))
		if aerr != nil {
			t.Fatalf("create parent release: %+v", aerr)
		}
		h.audit.Reset()
		req := majorReq(t, projA, nil)
		req.Parent = planningRawJSON(t, parent.ID)
		if _, aerr := svc.CreateRelease(ctx, admin, projA, req); aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("create release with out-of-scope parent = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermReleaseCreate, CodeScopeMismatch, "parent")
		if audit.TenantID != h.tenantA {
			t.Errorf("release parent audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, parent.ID, h.projA2)

		// Seed a cross-tenant parent directly in the planning store; the
		// service rejects it with 404 and a desensitized cross-tenant audit.
		parentUUID := uuid.NewString()
		parsed := mustUUID(t, parentUUID)
		wsB := mustUUID(t, h.wsB1)
		pb := mustUUID(t, h.projB)
		foreign := Release{
			RecordMeta: shared.RecordMeta{
				ID: parsed, TenantID: mustUUID(t, h.tenantB), ScopeKind: shared.ScopeKind(ScopeKindProject),
				WorkspaceID: &wsB, ProjectID: &pb, ScopeKey: pb, Rev: 1,
			},
			Number: "9.0.0", Kind: "major", Main: "main", Target: "release/9.0.0", State: ReleaseStatusPlan, SourceVersion: 1,
		}
		storeRef := svc.store.(*MemoryPlanningStore)
		storeRef.mu.Lock()
		storeRef.releases[parsed] = foreign
		storeRef.mu.Unlock()
		h.audit.Reset()
		crossReq := majorReq(t, projA, nil)
		crossReq.Parent = planningRawJSON(t, parentUUID)
		if _, aerr := svc.CreateRelease(ctx, admin, projA, crossReq); aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("create release with cross-tenant parent = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermReleaseCreate, CodeNotFound, "parent")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("cross-tenant release parent audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, parentUUID, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("release content scope and tenant rejections", func(t *testing.T) {
		h, svc, _, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		h.audit.Reset()
		if _, aerr := svc.CreateRelease(ctx, admin, projA, majorReq(t, projA, []map[string]any{{"kind": "change", "id": h.reqA2}})); aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("release content out of scope = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermReleaseCreate, CodeScopeMismatch, "content")
		if audit.TenantID != h.tenantA {
			t.Errorf("same-tenant content audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqA2, h.projA2)

		h.audit.Reset()
		if _, aerr := svc.CreateRelease(ctx, admin, projA, majorReq(t, projA, []map[string]any{{"kind": "change", "id": h.reqB}})); aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("release content cross tenant = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermReleaseCreate, CodeNotFound, "content")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("cross-tenant content audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqB, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("release scope change old parent and child content edges", func(t *testing.T) {
		h, svc, _, _ := newPlanningServiceForTest(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
		wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
		wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}

		// Stored content outside the new scope.
		contentRel, aerr := svc.CreateRelease(ctx, admin, wsA1, majorReq(t, wsA1, []map[string]any{{"kind": "change", "id": h.reqA}}))
		if aerr != nil {
			t.Fatalf("create content release: %+v", aerr)
		}
		h.audit.Reset()
		_, aerr = svc.PatchRelease(ctx, admin, wsA1, mustUUID(t, contentRel.ID), ReleasePatchRequest{
			Scope: planningRawJSON(t, wsA2), Content: json.RawMessage(`[]`),
		}, 1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("scope change with out-of-scope stored content = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermReleaseScopeChange, CodeScopeMismatch, "content")
		if audit.TenantID != h.tenantA || audit.TargetID != contentRel.ID {
			t.Errorf("release content coverage audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, h.reqA, h.projA)

		// Old parent edge outside the new scope.
		oldParent, aerr := svc.CreateRelease(ctx, admin, wsA1, ReleaseCreateRequest{
			Scope: &wsA1, Number: planningRawJSON(t, "3.0.0"), Kind: planningRawJSON(t, "major"),
			Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/3.0.0"), Content: json.RawMessage(`[]`),
		})
		if aerr != nil {
			t.Fatalf("create old parent: %+v", aerr)
		}
		newParent, aerr := svc.CreateRelease(ctx, admin, wsA2, ReleaseCreateRequest{
			Scope: &wsA2, Number: planningRawJSON(t, "3.1.0"), Kind: planningRawJSON(t, "major"),
			Main:   planningRawJSON(t, "main"),
			Target: planningRawJSON(t, "release/3.1.0"), Content: json.RawMessage(`[]`),
		})
		if aerr != nil {
			t.Fatalf("create new parent: %+v", aerr)
		}
		childReq := ReleaseCreateRequest{
			Scope: &wsA1, Number: planningRawJSON(t, "3.1.1"), Kind: planningRawJSON(t, "patch"),
			Parent: planningRawJSON(t, oldParent.ID), Main: planningRawJSON(t, "main"),
			Target: planningRawJSON(t, "release/3.1.1"), Content: json.RawMessage(`[]`),
		}
		child, aerr := svc.CreateRelease(ctx, admin, wsA1, childReq)
		if aerr != nil {
			t.Fatalf("create child: %+v", aerr)
		}
		h.audit.Reset()
		_, aerr = svc.PatchRelease(ctx, admin, wsA1, mustUUID(t, child.ID), ReleasePatchRequest{
			Scope: planningRawJSON(t, wsA2), Parent: planningRawJSON(t, newParent.ID), Content: json.RawMessage(`[]`),
		}, 1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("scope change with out-of-scope old parent = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermReleaseScopeChange, CodeScopeMismatch, "edge")
		if audit.TenantID != h.tenantA || audit.TargetID != child.ID {
			t.Errorf("release old parent edge audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, oldParent.ID, newParent.ID)

		// Child release edge outside the new scope.
		parentOfChild, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
			Scope: &projA, Number: planningRawJSON(t, "4.0.0"), Kind: planningRawJSON(t, "major"),
			Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/4.0.0"), Content: json.RawMessage(`[]`),
		})
		if aerr != nil {
			t.Fatalf("create parent of child: %+v", aerr)
		}
		grandchild, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
			Scope: &projA, Number: planningRawJSON(t, "4.0.1"), Kind: planningRawJSON(t, "patch"),
			Parent: planningRawJSON(t, parentOfChild.ID), Main: planningRawJSON(t, "main"),
			Target: planningRawJSON(t, "release/4.0.1"), Content: json.RawMessage(`[]`),
		})
		if aerr != nil {
			t.Fatalf("create grandchild: %+v", aerr)
		}
		h.audit.Reset()
		_, aerr = svc.PatchRelease(ctx, admin, projA, mustUUID(t, parentOfChild.ID), ReleasePatchRequest{
			Scope: planningRawJSON(t, projA2),
		}, 1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("scope change with out-of-scope child = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermReleaseScopeChange, CodeScopeMismatch, "edge")
		if audit.TenantID != h.tenantA || audit.TargetID != parentOfChild.ID {
			t.Errorf("release child edge audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, grandchild.ID)
	})
}

func ptrUUID(s string) *uuid.UUID {
	id, err := uuid.Parse(s)
	if err != nil {
		return nil
	}
	return &id
}

func TestAssociationAuditEpicAndSolutionFallback(t *testing.T) {
	ctx := context.Background()
	tenantBScope := func(h *epicHarness) Scope {
		return Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	}

	t.Run("epic baseline cross-scope and cross-tenant fallback", func(t *testing.T) {
		h := newEpicHarness(t)
		proj1 := h.proj1Scope()
		proj2 := h.proj2Scope()
		_, baseline2 := h.seedRequirementBaseline(t, proj2, "Other project req", "confirmed", false)
		reqB, baselineB := h.seedRequirementBaseline(t, tenantBScope(h), "Tenant B req", "confirmed", false)
		h.epicSvc.authz = nil
		h.epicSvc.Audit = h.audit
		ident := planningUser(h.tenantA, h.adminA)

		h.audit.Reset()
		_, _, aerr := h.epicSvc.loadConfirmedBaseline(ctx, ident, baseline2, proj1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("cross-scope baseline = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermEpicCreate, CodeScopeMismatch, "baseline")
		if audit.TenantID != h.tenantA || audit.TargetType != "epic" {
			t.Errorf("epic baseline audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, baseline2, h.projA2)

		h.audit.Reset()
		_, _, aerr = h.epicSvc.loadConfirmedBaseline(ctx, ident, baselineB, proj1)
		if aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("cross-tenant baseline = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermBaselineRead, CodeNotFound, "baseline")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("cross-tenant epic baseline audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, baselineB, reqB, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("epic baseline requirement mismatch fallback", func(t *testing.T) {
		h := newEpicHarness(t)
		proj1 := h.proj1Scope()
		proj2 := h.proj2Scope()
		reqID, baselineID := h.seedRequirementBaseline(t, proj1, "Mismatched requirement", "confirmed", false)
		h.reqStore.mu.Lock()
		rec := h.reqStore.records[reqID]
		rec.Scope = proj2
		h.reqStore.records[reqID] = rec
		h.reqStore.mu.Unlock()
		h.epicSvc.authz = nil
		h.epicSvc.Audit = h.audit
		ident := planningUser(h.tenantA, h.memberA)

		h.audit.Reset()
		_, _, aerr := h.epicSvc.loadConfirmedBaseline(ctx, ident, baselineID, proj1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("mismatched baseline/requirement = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermEpicCreate, CodeScopeMismatch, "baseline")
		if audit.TenantID != h.tenantA {
			t.Errorf("epic requirement mismatch audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, reqID, h.projA2)

		// Requirement in another tenant while the baseline itself is local.
		reqB, baselineB := h.seedRequirementBaseline(t, proj1, "Foreign requirement", "confirmed", false)
		foreignScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
		h.reqStore.mu.Lock()
		rec = h.reqStore.records[reqB]
		rec.Scope = foreignScope
		h.reqStore.records[reqB] = rec
		h.reqStore.mu.Unlock()
		h.audit.Reset()
		_, _, aerr = h.epicSvc.loadConfirmedBaseline(ctx, ident, baselineB, proj1)
		if aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("foreign requirement = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermRequirementRead, CodeNotFound, "requirement")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("foreign requirement audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, reqB, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("solution parent epic cross-scope and cross-tenant fallback", func(t *testing.T) {
		h := newEpicHarness(t)
		proj1 := h.proj1Scope()
		proj2 := h.proj2Scope()
		_, baseline1 := h.seedRequirementBaseline(t, proj1, "Local requirement", "confirmed", false)
		epicData := h.createEpic(t, h.adminA, baseline1, nil)
		epicID := epicData["data"].(map[string]any)["id"].(string)

		reqB, baselineB := h.seedRequirementBaseline(t, tenantBScope(h), "Tenant B req", "confirmed", false)
		_ = reqB
		foreignEpicID := uuid.NewString()
		now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
		h.epicStore.mu.Lock()
		h.epicStore.records[foreignEpicID] = EpicRecord{
			ID: foreignEpicID, Scope: tenantBScope(h), Code: "EP-BBBBBBBB", Title: "Tenant B epic",
			State: EpicStateDraft, BaselineID: baselineB, RequirementID: reqB, Followers: []string{},
			Rev: 1, CreatedBy: h.adminB, UpdatedBy: h.adminB, CreatedAt: now, UpdatedAt: now,
		}
		h.epicStore.mu.Unlock()
		h.solSvc.authz = nil
		h.solSvc.Audit = h.audit

		h.audit.Reset()
		rec := h.createSolution(t, h.adminA, map[string]any{
			"scope": proj2, "epic": epicID, "type": "product", "no": "v1",
			"tag": "Cross scope", "reason": "Parent is in another project",
		})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
		audit := findAssociationDenial(t, h.audit, PermSolutionCreate, CodeScopeMismatch, "epic")
		if audit.TenantID != h.tenantA {
			t.Errorf("solution parent audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, epicID, h.projA1)

		h.audit.Reset()
		rec = h.createSolution(t, h.adminA, map[string]any{
			"scope": proj1, "epic": foreignEpicID, "type": "product", "no": "v2",
			"tag": "Cross tenant", "reason": "Parent is in another tenant",
		})
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		audit = findAssociationDenial(t, h.audit, PermEpicRead, CodeNotFound, "epic")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("cross-tenant solution parent audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, foreignEpicID, h.tenantB, h.wsB1, h.projB)
		foreignCount := len(h.solStore.records)
		if foreignCount != 0 {
			t.Errorf("rejected solution creates mutated store: %d", foreignCount)
		}
	})
}

func TestAssociationAuditStoryFallback(t *testing.T) {
	ctx := context.Background()
	tenantBScope := func(h *storyHarness) Scope {
		return Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	}

	t.Run("story create epic cross-scope fallback", func(t *testing.T) {
		h := newStoryHarness(t)
		_, baselineID := h.seedReqBaseline(t, h.proj1Scope(), "Local requirement", "", "confirmed", false)
		epic := h.createEpic(t, h.adminA, baselineID)
		epicID := epic["id"].(string)
		h.storySvc.authz = nil
		h.storySvc.Audit = h.audit

		h.audit.Reset()
		rec := h.createStory(h.adminA, map[string]any{
			"scope": h.proj2Scope(), "epic": epicID, "type": "user_story", "title": "Wrong project story",
		})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
		audit := findAssociationDenial(t, h.audit, PermStoryCreate, CodeScopeMismatch, "epic")
		if audit.TenantID != h.tenantA || audit.TargetType != "story" {
			t.Errorf("story create epic audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, epicID, h.projA1)
		if len(h.storyStore.records) != 0 {
			t.Errorf("rejected story create persisted %d rows", len(h.storyStore.records))
		}
	})

	t.Run("story pinned baseline fallback rejections", func(t *testing.T) {
		h := newStoryHarness(t)
		proj1 := h.proj1Scope()
		proj2 := h.proj2Scope()
		_, baseline2 := h.seedReqBaseline(t, proj2, "Other project requirement", "", "confirmed", false)
		reqB, baselineB := h.seedReqBaseline(t, tenantBScope(h), "Tenant B requirement", "", "confirmed", false)
		h.storySvc.authz = nil
		h.storySvc.Audit = h.audit
		ident := planningUser(h.tenantA, h.adminA)

		h.audit.Reset()
		_, _, aerr := h.storySvc.loadPinnedBaseline(ctx, ident, PermStoryCreate, baseline2, proj1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("cross-scope pinned baseline = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermStoryCreate, CodeScopeMismatch, "baseline")
		if audit.TenantID != h.tenantA || audit.TargetType != "story" {
			t.Errorf("pinned baseline audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, baseline2, h.projA2)

		h.audit.Reset()
		_, _, aerr = h.storySvc.loadPinnedBaseline(ctx, ident, PermStoryCreate, baselineB, proj1)
		if aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("cross-tenant pinned baseline = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermBaselineRead, CodeNotFound, "baseline")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("cross-tenant pinned baseline audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, baselineB, reqB, h.tenantB, h.wsB1, h.projB)

		// Baseline and requirement disagree on scope.
		reqMismatch, baselineMismatch := h.seedReqBaseline(t, proj1, "Mismatched requirement", "", "confirmed", false)
		h.reqStore.mu.Lock()
		rec := h.reqStore.records[reqMismatch]
		rec.Scope = proj2
		h.reqStore.records[reqMismatch] = rec
		h.reqStore.mu.Unlock()
		h.audit.Reset()
		_, _, aerr = h.storySvc.loadPinnedBaseline(ctx, ident, PermStoryCreate, baselineMismatch, proj1)
		if aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("mismatched pinned baseline = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermStoryCreate, CodeScopeMismatch, "baseline")
		if audit.TenantID != h.tenantA {
			t.Errorf("pinned mismatch audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, reqMismatch, h.projA2)

		// Requirement in a foreign tenant behind a local baseline.
		reqForeign, baselineForeign := h.seedReqBaseline(t, proj1, "Foreign requirement", "", "confirmed", false)
		foreignScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
		h.reqStore.mu.Lock()
		rec = h.reqStore.records[reqForeign]
		rec.Scope = foreignScope
		h.reqStore.records[reqForeign] = rec
		h.reqStore.mu.Unlock()
		h.audit.Reset()
		_, _, aerr = h.storySvc.loadPinnedBaseline(ctx, ident, PermStoryCreate, baselineForeign, proj1)
		if aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("foreign pinned baseline requirement = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermRequirementRead, CodeNotFound, "requirement")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" {
			t.Errorf("foreign pinned baseline requirement audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, reqForeign, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("story iteration and release link rejection fallback", func(t *testing.T) {
		h := newStoryHarness(t)
		proj1 := h.proj1Scope()
		proj2 := h.proj2Scope()
		otherIter := h.seedPlanningIteration(proj2, "Other project iteration", false)
		otherRelease := h.seedPlanningRelease(proj2, "8.0.0", "Other project release", false)
		foreignIter := h.seedPlanningIteration(tenantBScope(h), "Tenant B iteration", false)
		foreignRelease := h.seedPlanningRelease(tenantBScope(h), "9.0.0", "Tenant B release", false)
		h.storySvc.authz = nil
		h.storySvc.Audit = h.audit
		ident := planningUser(h.tenantA, h.adminA)

		h.audit.Reset()
		if _, aerr := h.storySvc.validateIterationForStory(ctx, ident, proj1, proj1, otherIter); aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("cross-scope story iteration = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit := findAssociationDenial(t, h.audit, PermStoryUpdate, CodeScopeMismatch, "iteration")
		if audit.TenantID != h.tenantA || audit.Metadata["field"] != "iteration" {
			t.Errorf("story iteration audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, otherIter, h.projA2)

		h.audit.Reset()
		if _, aerr := h.storySvc.validateIterationForStory(ctx, ident, proj1, proj1, foreignIter); aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("cross-tenant story iteration = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermStoryUpdate, CodeNotFound, "iteration")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" || audit.Metadata["field"] != "iteration" {
			t.Errorf("cross-tenant story iteration audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, foreignIter, h.tenantB, h.wsB1, h.projB)

		h.audit.Reset()
		if _, aerr := h.storySvc.validateReleaseForStory(ctx, ident, proj1, proj1, otherRelease); aerr == nil || aerr.Code != CodeScopeMismatch {
			t.Fatalf("cross-scope story release = %+v, want 422 SCOPE_MISMATCH", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermStoryUpdate, CodeScopeMismatch, "release")
		if audit.TenantID != h.tenantA || audit.Metadata["field"] != "release" {
			t.Errorf("story release audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, otherRelease, h.projA2)

		h.audit.Reset()
		if _, aerr := h.storySvc.validateReleaseForStory(ctx, ident, proj1, proj1, foreignRelease); aerr == nil || aerr.Code != CodeNotFound {
			t.Fatalf("cross-tenant story release = %+v, want 404 NOT_FOUND", aerr)
		}
		audit = findAssociationDenial(t, h.audit, PermStoryUpdate, CodeNotFound, "release")
		if audit.TenantID != h.tenantA || audit.Metadata["cross_tenant"] != true || audit.TargetID != "" || audit.Metadata["field"] != "release" {
			t.Errorf("cross-tenant story release audit = %+v", audit)
		}
		assertAuditNoIdentifiers(t, audit, foreignRelease, h.tenantB, h.wsB1, h.projB)
	})
}
