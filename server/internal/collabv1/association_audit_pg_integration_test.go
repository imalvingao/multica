package collabv1

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/audit"
)

func newPlanningPGAuditHarness(t *testing.T) (*testHarness, *pgxpool.Pool) {
	t.Helper()
	pool, _ := newPeoplePGPool(t)
	ensurePeoplePGAuditEventTable(t, pool)
	h := newHarness(t)
	ensurePlanningRequirementFixture(t, pool, h)
	policyStore := NewPGPolicyStore(pool)
	planningStore := NewPGPlanningStore(pool)
	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:      h.dir,
		Policies:       policyStore,
		PolicyAdmin:    policyStore,
		Idempotency:    h.idem,
		Audit:          NewDBAuditSink(pool),
		Requirements:   NewPGRequirementReader(pool),
		ReleaseContent: h.contents,
		Planning:       planningStore,
	})
	h.rt.RegisterPolicyRoutes()
	h.rt.RegisterPlanningRoutes()
	return h, pool
}

func TestAssociationAuditPGIterationRejectionsPersistAuditWithoutMutation(t *testing.T) {
	h, pool := newPlanningPGAuditHarness(t)
	ctx := context.Background()
	projA := h.projAScope()

	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Audit association iteration", "requirement_ids": []string{h.reqA},
		"start_at": "2027-03-01T00:00:00Z",
	}), writeHeaders("pg-assoc-iter-create", ""))
	iterID := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["id"].(string)
	stream := "iteration:" + iterID
	beforeEvents := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, stream)
	beforeOutbox := pgCount(t, pool, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id = o.event_id WHERE e.stream = $1`, stream)
	beforeAssoc := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid`, iterID)

	// Same-tenant out-of-scope requirement: 422, persisted denial audit, no write.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"requirement_ids": []string{h.reqA2},
	}), writeHeaders("pg-assoc-iter-scope", "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rows, err := audit.List(ctx, pool, audit.Filter{TenantID: h.tenantA, Action: string(PermIterationUpdate)})
	if err != nil {
		t.Fatalf("query same-tenant denial audit: %v", err)
	}
	var sameTenant *audit.Row
	for i := range rows {
		if rows[i].Result == "denied" && rows[i].ReasonCode == CodeScopeMismatch && rows[i].Metadata["relation"] == "requirement" {
			sameTenant = &rows[i]
			break
		}
	}
	if sameTenant == nil {
		t.Fatalf("missing persisted same-tenant association denial audit: %+v", rows)
	}
	if sameTenant.Category != AuditCategoryCollab || sameTenant.TargetType != "iteration" || sameTenant.TargetID != iterID ||
		sameTenant.WorkspaceID != h.wsA1 || sameTenant.ProjectID != h.projA || sameTenant.Metadata["scope_kind"] != string(ScopeKindProject) {
		t.Fatalf("same-tenant persisted audit = %+v", sameTenant)
	}
	if _, ok := sameTenant.Metadata["cross_tenant"]; ok {
		t.Fatalf("same-tenant audit unexpectedly cross_tenant: %#v", sameTenant.Metadata)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM public.audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'denied' AND (metadata::text LIKE $3 OR target_id::text = $4 OR metadata::text LIKE $5)`,
		h.tenantA, string(PermIterationUpdate), "%"+h.reqA2+"%", h.reqA2, "%"+h.projA2+"%"); n != 0 {
		t.Fatalf("same-tenant denial audit leaked related identifiers: count=%d", n)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1 AND scope_key = $2::uuid`, iterID, h.projA); got != 1 {
		t.Fatalf("rejected same-tenant patch mutated iteration")
	}

	// Cross-tenant requirement: 404, desensitized persisted denial audit, no write.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"requirement_ids": []string{h.reqB},
	}), writeHeaders("pg-assoc-iter-tenant", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rows, err = audit.List(ctx, pool, audit.Filter{TenantID: h.tenantA, Action: string(PermIterationUpdate)})
	if err != nil {
		t.Fatalf("query cross-tenant denial audit: %v", err)
	}
	var crossTenant *audit.Row
	for i := range rows {
		if rows[i].Result == "denied" && rows[i].ReasonCode == CodeNotFound && rows[i].Metadata["relation"] == "requirement" {
			crossTenant = &rows[i]
			break
		}
	}
	if crossTenant == nil {
		t.Fatalf("missing persisted cross-tenant association denial audit: %+v", rows)
	}
	if crossTenant.TargetID != "" || crossTenant.WorkspaceID != "" || crossTenant.ProjectID != "" ||
		crossTenant.Metadata["cross_tenant"] != true || crossTenant.Metadata["scope_kind"] != string(ScopeKindTenant) {
		t.Fatalf("cross-tenant persisted audit = %+v", crossTenant)
	}
	foreignForbidden := []string{h.reqB, h.tenantB, h.wsB1, h.projB}
	for _, s := range foreignForbidden {
		if n := pgCount(t, pool, `SELECT count(*) FROM public.audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'denied' AND (metadata::text LIKE $3 OR target_id::text = $4 OR workspace_id::text = $4 OR project_id::text = $4)`,
			h.tenantA, string(PermIterationUpdate), "%"+s+"%", s); n != 0 {
			t.Errorf("cross-tenant denial audit leaked %s (count=%d)", s, n)
		}
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1 AND scope_key = $2::uuid`, iterID, h.projA); got != 1 {
		t.Fatalf("rejected cross-tenant patch mutated iteration")
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, iterID, h.reqA); got != 1 {
		t.Fatalf("rejected patches mutated association rows")
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid`, iterID); got != beforeAssoc {
		t.Fatalf("association row count = %d, want %d", got, beforeAssoc)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, stream); got != beforeEvents {
		t.Fatalf("rejected patches emitted events = %d, want %d", got, beforeEvents)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id = o.event_id WHERE e.stream = $1`, stream); got != beforeOutbox {
		t.Fatalf("rejected patches emitted outbox rows = %d, want %d", got, beforeOutbox)
	}
}
