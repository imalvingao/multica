package collabv1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func TestPeopleNominationsLifecycleValidationAndResolution(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Nomination Org")
	f.addMember(org.ID, 1, f.admin, "tech_manager", 0, false)
	f.createBinding(f.projScope, org.ID, "tech_manager", shared.BindingModeAll)
	reqID := f.h.reqA
	reqUUID := mustUUID(t, reqID)

	auditsForNomination := func() []AuditRecord {
		var out []AuditRecord
		for _, rec := range f.h.audit.Records() {
			if rec.Action == string(PermRequirementUpdate) && rec.TargetType == "requirement" && rec.TargetID == reqID {
				out = append(out, rec)
			}
		}
		return out
	}

	// Initial empty set reads back rev 0.
	initial, aerr := f.svc.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if initial.Role != "tech_manager" || len(initial.Users) != 0 || initial.Rev != 0 {
		t.Fatalf("initial nomination set = %+v", initial)
	}
	if len(auditsForNomination()) != 0 {
		t.Fatal("GET nomination produced an audit record")
	}

	// Ordered, deduplicated replacement: [lead, member, lead] -> [lead, member].
	users := []string{f.lead.UserID, f.member.UserID, f.lead.UserID}
	view, aerr := f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &users}, 0)
	requireNoServiceError(t, aerr)
	if view.Role != "tech_manager" || strings.Join(view.Users, ",") != strings.Join([]string{f.lead.UserID, f.member.UserID}, ",") || view.Rev != 1 {
		t.Fatalf("replaced nomination set = %+v", view)
	}
	rows, aerr := f.store.ListNominations(f.ctx, mustUUID(t, f.h.tenantA), reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(rows) != 2 || rows[0].UserID.String() != f.lead.UserID || rows[1].UserID.String() != f.member.UserID ||
		rows[0].Position != 0 || rows[1].Position != 1 || rows[0].State != shared.RecordStateActive {
		t.Fatalf("stored nomination rows = %+v", rows)
	}

	// Resolve prefers the stored nomination over the project binding, in order.
	resolved, aerr := f.resolveReq(reqID, "tech_manager")
	requireNoServiceError(t, aerr)
	if resolved.Source != "requirement" || strings.Join(resolved.Users, ",") != strings.Join([]string{f.lead.UserID, f.member.UserID}, ",") {
		t.Fatalf("nomination resolution = %+v", resolved)
	}
	audits := f.resolutionAudits(reqID)
	nomAudit := audits[len(audits)-1]
	if got, _ := nomAudit.Metadata["resolver"].(string); got != "nomination" {
		t.Errorf("nomination resolver audit = %v, want nomination", got)
	}
	if got, _ := nomAudit.Metadata["candidates"].(int); got != 2 {
		t.Errorf("nomination candidates audit = %v, want 2", got)
	}
	if got, _ := nomAudit.Metadata["users_count"].(int); got != 2 {
		t.Errorf("nomination users_count audit = %v, want 2", got)
	}
	if got, _ := nomAudit.Metadata["forbidden_count"].(int); got != 0 {
		t.Errorf("nomination forbidden_count audit = %v, want 0", got)
	}

	// Successful replacement audit carries role, revision, counts and basis.
	audits = auditsForNomination()
	if len(audits) != 1 {
		t.Fatalf("nomination update audits = %d, want 1", len(audits))
	}
	updateAudit := audits[0]
	if updateAudit.Result != "success" || updateAudit.ReasonCode != "nominations_replaced" {
		t.Errorf("nomination update audit result/reason = %q/%q", updateAudit.Result, updateAudit.ReasonCode)
	}
	for key, want := range map[string]any{
		"phase":           "nomination_update",
		"role":            "tech_manager",
		"rev":             int64(1),
		"users_count":     2,
		"cleared":         false,
		"requirement_rev": int64(3),
	} {
		if got := updateAudit.Metadata[key]; got != want {
			t.Errorf("nomination audit %s = %v (%T), want %v (%T)", key, got, got, want, want)
		}
	}

	// Reorder advances rev and persists order.
	reordered := []string{f.member.UserID, f.lead.UserID}
	view, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &reordered}, 1)
	requireNoServiceError(t, aerr)
	if strings.Join(view.Users, ",") != strings.Join(reordered, ",") || view.Rev != 2 {
		t.Fatalf("reordered set = %+v", view)
	}

	// Stale If-Match conflicts and leaves the set unchanged.
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &users}, 1)
	requireServiceError(t, aerr, 409, CodeRevConflict)
	got, aerr := f.svc.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 2 || strings.Join(got.Users, ",") != strings.Join(reordered, ",") {
		t.Fatalf("conflict mutated set: %+v", got)
	}

	// Input validation: missing users, malformed UUID, inactive tenant user.
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{}, 2)
	e := requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("missing users field = %q", e.Field)
	}
	bad := []string{"not-a-uuid"}
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &bad}, 2)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("bad user field = %q", e.Field)
	}
	missingUser := []string{uuid.NewString()}
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &missingUser}, 2)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("inactive user field = %q", e.Field)
	}
	got, aerr = f.svc.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 2 || len(got.Users) != 2 {
		t.Fatalf("validation failure mutated set: %+v", got)
	}

	// Permissions: guest may read but cannot replace; non-editable requirement
	// rejects replacement while reads still work.
	guestView, aerr := f.svc.GetNominations(f.ctx, f.guest, f.projScope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if guestView.Rev != 2 || len(guestView.Users) != 2 {
		t.Fatalf("guest read = %+v", guestView)
	}
	_, aerr = f.svc.PutNominations(f.ctx, f.guest, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &reordered}, 2)
	requireServiceError(t, aerr, 403, CodeDenied)
	f.reqs.set(RequirementInfo{ID: reqUUID, Scope: f.projScope, State: "draft", Rev: 3, Editable: false})
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &reordered}, 2)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("non-editable field = %q, want state", e.Field)
	}
	f.reqs.set(RequirementInfo{ID: reqUUID, Scope: f.projScope, State: "draft", Rev: 3, Editable: true})

	// Scope/isolation errors: target scope must exactly match requirement scope;
	// unauthorized, cross-tenant and missing requirements are hidden/not found.
	_, aerr = f.svc.GetNominations(f.ctx, f.member, f.wsScope, reqUUID, "tech_manager")
	requireServiceError(t, aerr, 422, CodeScopeMismatch)
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.wsScope, reqUUID, "tech_manager", NominationPutRequest{Users: &reordered}, 2)
	requireServiceError(t, aerr, 422, CodeScopeMismatch)
	projPrivScope := Scope{Kind: ScopeKindProject, TenantID: f.h.tenantA, WorkspaceID: f.h.wsA1, ProjectID: f.h.projPriv}
	_, aerr = f.svc.GetNominations(f.ctx, f.member, projPrivScope, mustUUID(t, f.h.reqPriv), "tech_manager")
	requireServiceError(t, aerr, 404, CodeNotFound)
	_, aerr = f.svc.PutNominations(f.ctx, f.member, projPrivScope, mustUUID(t, f.h.reqPriv), "tech_manager", NominationPutRequest{Users: &reordered}, 0)
	requireServiceError(t, aerr, 404, CodeNotFound)
	_, aerr = f.svc.GetNominations(f.ctx, f.member, f.projScope, mustUUID(t, f.h.reqB), "tech_manager")
	requireServiceError(t, aerr, 404, CodeNotFound)
	_, aerr = f.svc.GetNominations(f.ctx, f.member, f.projScope, uuid.New(), "tech_manager")
	requireServiceError(t, aerr, 404, CodeNotFound)

	// Missing requirement reader fails closed for both read and replace.
	noRequirements := NewPeopleService(f.h.rt.Authorizer(), f.store, f.gate, nil, func() time.Time { return f.now })
	_, aerr = noRequirements.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireServiceError(t, aerr, 500, CodeInternal)
	_, aerr = noRequirements.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &reordered}, 2)
	requireServiceError(t, aerr, 500, CodeInternal)
	f.reqs.err = ErrInternal()
	_, aerr = f.svc.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireServiceError(t, aerr, 500, CodeInternal)
	f.reqs.err = nil

	// Transaction-time revalidation: the requirement becoming non-editable
	// between initial authorization and the store callback rejects the write
	// without mutating rows or revision.
	baseCalls := f.reqs.callCount()
	f.reqs.setTransform(func(call int, info RequirementInfo) (RequirementInfo, *Error) {
		if call >= baseCalls+2 {
			info.Editable = false
		}
		return info, nil
	})
	newUsers := []string{f.admin.UserID}
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &newUsers}, 2)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("tx revalidation field = %q, want state", e.Field)
	}
	f.reqs.setTransform(nil)
	got, aerr = f.svc.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 2 || strings.Join(got.Users, ",") != strings.Join(reordered, ",") {
		t.Fatalf("failed tx validation mutated set: %+v", got)
	}

	// Empty array revokes and retains/advances the revision; resolution falls
	// back to the project binding.
	empty := []string{}
	view, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &empty}, 2)
	requireNoServiceError(t, aerr)
	if view.Rev != 3 || len(view.Users) != 0 {
		t.Fatalf("cleared set = %+v", view)
	}
	got, aerr = f.svc.GetNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 3 || len(got.Users) != 0 {
		t.Fatalf("read after clear = %+v", got)
	}
	fallback, aerr := f.resolveReq(reqID, "tech_manager")
	requireNoServiceError(t, aerr)
	if fallback.Source != "project" || len(fallback.Users) != 1 || fallback.Users[0] != f.admin.UserID {
		t.Fatalf("resolution after clear = %+v", fallback)
	}
	view, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &empty}, 3)
	requireNoServiceError(t, aerr)
	if view.Rev != 4 {
		t.Fatalf("second clear rev = %d, want 4", view.Rev)
	}
	view, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, "tech_manager", NominationPutRequest{Users: &newUsers}, 4)
	requireNoServiceError(t, aerr)
	if view.Rev != 5 || len(view.Users) != 1 || view.Users[0] != f.admin.UserID {
		t.Fatalf("replacement after clear = %+v", view)
	}

	// A fresh role accepts an initial empty replacement at rev 0, then creates
	// the first persisted set at rev 1.
	role := "fresh_role"
	view, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, role, NominationPutRequest{Users: &empty}, 0)
	requireNoServiceError(t, aerr)
	if view.Rev != 0 || len(view.Users) != 0 {
		t.Fatalf("initial empty set = %+v", view)
	}
	one := []string{f.member.UserID}
	view, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, reqUUID, role, NominationPutRequest{Users: &one}, 0)
	requireNoServiceError(t, aerr)
	if view.Rev != 1 || len(view.Users) != 1 || view.Users[0] != f.member.UserID {
		t.Fatalf("first persisted set = %+v", view)
	}
}

func TestPeopleNominationsHTTPAndFailClosedWiring(t *testing.T) {
	h := newHarness(t)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	base := APIPrefix + "/requirements/" + h.reqA + "/nominations/tech_manager"
	body := func(users any) string {
		return peopleJSON(t, map[string]any{"users": users})
	}

	// GET is read-only and starts at rev 0.
	rec := h.do(http.MethodGet, base, humanP(h.memberA), "", nil)
	resp := decodeSuccess(t, rec, http.StatusOK)
	data := resp["data"].(map[string]any)
	if data["role"] != "tech_manager" || data["rev"] != float64(0) {
		t.Fatalf("initial GET = %#v", data)
	}
	if users, ok := data["users"].([]any); !ok || len(users) != 0 {
		t.Fatalf("initial users = %#v, want empty array", data["users"])
	}

	// Write prerequisites and strict decoding.
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{h.leadA, h.memberA, h.leadA}), map[string]string{HeaderIfMatch: "0"})
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIdempotencyKey {
		t.Errorf("missing idempotency field = %q", e.Field)
	}
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{h.leadA}), writeHeaders("nom-no-match", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}
	rec = h.do(http.MethodPut, base, humanP(h.memberA), "{}", writeHeaders("nom-missing", "0"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("missing users field = %q", e.Field)
	}
	rec = h.do(http.MethodPut, base, humanP(h.memberA), `{"users":null}`, writeHeaders("nom-null", "0"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("null users field = %q", e.Field)
	}
	rec = h.do(http.MethodPut, base, humanP(h.memberA), `{"users":["not-a-uuid"]}`, writeHeaders("nom-bad", "0"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("bad users field = %q", e.Field)
	}
	rec = h.do(http.MethodPut, base, humanP(h.memberA), `{"users":[],"extra":true}`, writeHeaders("nom-extra", "0"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "extra" {
		t.Errorf("unknown field = %q, want extra", e.Field)
	}
	rec = h.do(http.MethodPut, base, humanP(h.guestA), body([]string{h.memberA}), writeHeaders("nom-guest", "0"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Successful write dedupes while preserving order.
	writeBody := body([]string{h.leadA, h.memberA, h.leadA})
	rec = h.do(http.MethodPut, base, humanP(h.memberA), writeBody, writeHeaders("nom-1", "0"))
	resp = decodeSuccess(t, rec, http.StatusOK)
	data = resp["data"].(map[string]any)
	users, _ := data["users"].([]any)
	if data["role"] != "tech_manager" || data["rev"] != float64(1) || len(users) != 2 || users[0] != h.leadA || users[1] != h.memberA {
		t.Fatalf("PUT response = %#v", data)
	}
	firstBody := rec.Body.String()
	rec = h.do(http.MethodPut, base, humanP(h.memberA), writeBody, writeHeaders("nom-1", "0"))
	if rec.Code != http.StatusOK || rec.Body.String() != firstBody || rec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("replay status=%d header=%q body=%s", rec.Code, rec.Header().Get(HeaderReplayed), rec.Body.String())
	}
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{h.memberA}), writeHeaders("nom-1", "0"))
	assertError(t, rec, http.StatusConflict, CodeKeyReused)

	rec = h.do(http.MethodGet, base, humanP(h.memberA), "", nil)
	resp = decodeSuccess(t, rec, http.StatusOK)
	if resp["data"].(map[string]any)["rev"] != float64(1) {
		t.Fatalf("GET after PUT = %#v", resp["data"])
	}

	// Stale If-Match returns REV_CONFLICT; hidden/missing requirements 404.
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{h.memberA}), writeHeaders("nom-stale", "0"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+uuid.NewString()+"/nominations/tech_manager", humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPut, APIPrefix+"/requirements/"+uuid.NewString()+"/nominations/tech_manager", humanP(h.memberA), body([]string{h.memberA}), writeHeaders("nom-missing-req", "0"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqPriv+"/nominations/tech_manager", humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPut, APIPrefix+"/requirements/"+h.reqPriv+"/nominations/tech_manager", humanP(h.memberA), body([]string{h.memberA}), writeHeaders("nom-priv", "0"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA+"/nominations/tech_manager", humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Requirement editing restriction rejects replacement, reads still work.
	h.reqs.set(RequirementInfo{ID: mustUUID(t, h.reqA), Scope: projScope, State: "draft", Rev: 3, Editable: false})
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{h.memberA}), writeHeaders("nom-locked", "1"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("non-editable field = %q, want state", e.Field)
	}
	rec = h.do(http.MethodGet, base, humanP(h.memberA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
	h.reqs.set(RequirementInfo{ID: mustUUID(t, h.reqA), Scope: projScope, State: "draft", Rev: 3, Editable: true})

	// Inactive user rejected.
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{uuid.NewString()}), writeHeaders("nom-inactive", "1"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("inactive user field = %q", e.Field)
	}

	// Empty array revokes and returns an empty array at the next revision.
	rec = h.do(http.MethodPut, base, humanP(h.memberA), body([]string{}), writeHeaders("nom-clear", "1"))
	resp = decodeSuccess(t, rec, http.StatusOK)
	data = resp["data"].(map[string]any)
	if data["rev"] != float64(2) {
		t.Fatalf("clear response = %#v", data)
	}
	if users, ok := data["users"].([]any); !ok || len(users) != 0 {
		t.Fatalf("clear users = %#v, want empty", data["users"])
	}
	rec = h.do(http.MethodGet, base, humanP(h.memberA), "", nil)
	resp = decodeSuccess(t, rec, http.StatusOK)
	data = resp["data"].(map[string]any)
	if data["rev"] != float64(2) || len(data["users"].([]any)) != 0 {
		t.Fatalf("GET after clear = %#v", data)
	}

	// Missing requirement reader fails closed on resolve and nominations.
	noReq := newHarnessWith(t, nil, false)
	noReq.rt.RegisterPeopleRoutes()
	resolveBody := peopleJSON(t, map[string]any{"scope": noReq.projAScope(), "req": noReq.reqA, "stage": "S2", "role": "tech_manager"})
	rec = noReq.do(http.MethodPost, APIPrefix+"/resolve", humanP(noReq.memberA), resolveBody, nil)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	rec = noReq.do(http.MethodGet, APIPrefix+"/requirements/"+noReq.reqA+"/nominations/tech_manager", humanP(noReq.memberA), "", nil)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	rec = noReq.do(http.MethodPut, APIPrefix+"/requirements/"+noReq.reqA+"/nominations/tech_manager", humanP(noReq.memberA), body([]string{noReq.memberA}), writeHeaders("no-req-put", "0"))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
}

func TestPeopleGateConfigWiringAndMissingConfigNeverExempts(t *testing.T) {
	// Registry validation and lookup.
	registry := NewGateConfigRegistry()
	scope := Scope{Kind: ScopeKindProject, TenantID: uuid.NewString(), WorkspaceID: uuid.NewString(), ProjectID: uuid.NewString()}
	reqID := uuid.NewString()
	requireServiceError(t, registry.SetGateConfig(scope, reqID, "S2", "role", GateConfig{Mode: "bogus"}), 400, CodeInvalidField)
	requireServiceError(t, registry.SetGateConfig(scope, reqID, "S2", "role", GateConfig{Action: PermRequirementRead}), 400, CodeInvalidField)
	requireServiceError(t, registry.SetGateConfig(scope, reqID, " ", "role", GateConfig{}), 400, CodeInvalidField)
	requireNoServiceError(t, registry.SetGateConfig(scope, reqID, "S2", "role", GateConfig{Exempt: true, Mode: shared.BindingModeSequential, Action: PermGateVote}))
	gotCfg, aerr := registry.ResolveGateConfig(context.Background(), scope, reqID, "S2", "role")
	requireNoServiceError(t, aerr)
	if !gotCfg.Exempt || gotCfg.Mode != shared.BindingModeSequential || gotCfg.Action != PermGateVote {
		t.Fatalf("registry config = %+v", gotCfg)
	}
	missingCfg, aerr := registry.ResolveGateConfig(context.Background(), scope, reqID, "S2", "other_role")
	requireNoServiceError(t, aerr)
	if missingCfg != (GateConfig{}) {
		t.Fatalf("missing registry config = %+v, want zero", missingCfg)
	}

	// Real Mount wiring reads trusted config from the registry.
	h := newHarnessWith(t, registry, true)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	requireNoServiceError(t, registry.SetGateConfig(projScope, h.reqA, "S2", "unmapped_role", GateConfig{Exempt: true, Mode: shared.BindingModeSequential, Action: PermGateVote}))
	resolveBody := peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqA, "stage": "S2", "role": "unmapped_role"})
	rec := h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), resolveBody, nil)
	resp := decodeSuccess(t, rec, http.StatusOK)
	data := resp["data"].(map[string]any)
	if data["exempt"] != true || data["source"] != "exempt" || data["allow_basis"] != "exempt" || data["mode"] != shared.BindingModeSequential {
		t.Fatalf("trusted exempt response = %#v", data)
	}
	if users, ok := data["users"].([]any); !ok || len(users) != 0 {
		t.Fatalf("trusted exempt users = %#v, want empty", data["users"])
	}
	var exemptAudit *AuditRecord
	for _, rec := range h.audit.Records() {
		if rec.Action == string(PermBindingRead) && rec.TargetID == h.reqA && rec.ReasonCode == "exempt" {
			cp := rec
			exemptAudit = &cp
		}
	}
	if exemptAudit == nil {
		t.Fatal("missing trusted exempt audit")
	}
	if got, _ := exemptAudit.Metadata["resolver"].(string); got != "gate_config" {
		t.Errorf("exempt audit resolver = %v", got)
	}

	// Trusted config can select acceptance.user_confirm for a bound role; the
	// audit records the effective permission from trusted config.
	createOrg := func(hh *testHarness) (string, string) {
		rec := hh.do(http.MethodPost, APIPrefix+"/orgs", humanP(hh.adminA),
			peopleJSON(t, map[string]any{"scope": hh.projAScope(), "name": "Gate Wiring Org"}), writeHeaders("gate-org", ""))
		body := decodeSuccess(t, rec, http.StatusCreated)
		orgID := body["data"].(map[string]any)["id"].(string)
		rec = hh.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(hh.adminA),
			peopleJSON(t, map[string]any{"user": hh.memberA, "role": "tech_manager"}), writeHeaders("gate-member", "1"))
		decodeSuccess(t, rec, http.StatusCreated)
		rec = hh.do(http.MethodPost, APIPrefix+"/bindings", humanP(hh.adminA),
			peopleJSON(t, map[string]any{"scope": hh.projAScope(), "org": orgID, "role": "tech_manager"}), writeHeaders("gate-binding", ""))
		decodeSuccess(t, rec, http.StatusCreated)
		return orgID, ""
	}
	createOrg(h)
	requireNoServiceError(t, registry.SetGateConfig(projScope, h.reqA, "S2", "tech_manager", GateConfig{Action: PermAcceptanceUserConfirm}))
	resolveBound := peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqA, "stage": "S2", "role": "tech_manager"})
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), resolveBound, nil)
	resp = decodeSuccess(t, rec, http.StatusOK)
	data = resp["data"].(map[string]any)
	if data["exempt"] != false || data["source"] != "project" || data["allow_basis"] != "resolved" {
		t.Fatalf("trusted action resolve = %#v", data)
	}
	var resolvedAudit *AuditRecord
	for _, rec := range h.audit.Records() {
		if rec.Action == string(PermBindingRead) && rec.TargetID == h.reqA && rec.ReasonCode == "resolved" {
			cp := rec
			resolvedAudit = &cp
		}
	}
	if resolvedAudit == nil {
		t.Fatal("missing resolved audit")
	}
	if got, _ := resolvedAudit.Metadata["permission"].(string); got != string(PermAcceptanceUserConfirm) {
		t.Errorf("trusted config permission audit = %v, want acceptance.user_confirm", got)
	}

	// Missing gate config (nil reader) never exempts and defaults to gate.vote.
	hNil := newHarness(t)
	hNil.rt.RegisterPeopleRoutes()
	createOrg(hNil)
	nilResolve := peopleJSON(t, map[string]any{"scope": hNil.projAScope(), "req": hNil.reqA, "stage": "S2", "role": "tech_manager"})
	rec = hNil.do(http.MethodPost, APIPrefix+"/resolve", humanP(hNil.memberA), nilResolve, nil)
	resp = decodeSuccess(t, rec, http.StatusOK)
	data = resp["data"].(map[string]any)
	if data["exempt"] != false || data["source"] != "project" || data["allow_basis"] != "resolved" {
		t.Fatalf("nil gate config resolve = %#v", data)
	}
	unmapped := peopleJSON(t, map[string]any{"scope": hNil.projAScope(), "req": hNil.reqA, "stage": "S2", "role": "unmapped_role"})
	rec = hNil.do(http.MethodPost, APIPrefix+"/resolve", humanP(hNil.memberA), unmapped, nil)
	e := assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
	if strings.Contains(e.Message, "exempt") || e.Code != CodeRoleUnmapped {
		t.Fatalf("missing config must not exempt: %+v", e)
	}
}

func TestPeopleResolveHTTPRequirementIsolation(t *testing.T) {
	registry := NewGateConfigRegistry()
	h := newHarnessWith(t, registry, true)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	projA2Scope := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	requireNoServiceError(t, registry.SetGateConfig(projA2Scope, h.reqA2, "S2", "unmapped_role", GateConfig{Exempt: true, Mode: shared.BindingModeSequential}))

	// The trusted exempt configuration for reqA2 must not leak into a project A
	// request targeting that requirement (same-tenant scope mixing).
	mixBody := peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqA2, "stage": "S2", "role": "unmapped_role"})
	rec := h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), mixBody, nil)
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA),
		peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqA2, "stage": "S2", "role": "unmapped_role", "exempt": true}), nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "exempt" {
		t.Errorf("client exempt field = %q", e.Field)
	}

	// Unauthorized same-tenant and cross-tenant requirements are hidden.
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA),
		peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqPriv, "stage": "S2", "role": "tech_manager"}), nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA),
		peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqB, "stage": "S2", "role": "tech_manager"}), nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA),
		peopleJSON(t, map[string]any{"scope": projScope, "req": uuid.NewString(), "stage": "S2", "role": "tech_manager"}), nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// With the matching scope the same trusted config is honored.
	match := projA2Scope
	matchBody := peopleJSON(t, map[string]any{"scope": match, "req": h.reqA2, "stage": "S2", "role": "unmapped_role"})
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), matchBody, nil)
	resp := decodeSuccess(t, rec, http.StatusOK)
	data := resp["data"].(map[string]any)
	if data["exempt"] != true || data["source"] != "exempt" || data["allow_basis"] != "exempt" {
		t.Fatalf("matching scope exempt = %#v", data)
	}
}

func TestPeopleResolveHTTPProjectRequirementExactScope(t *testing.T) {
	registry := NewGateConfigRegistry()
	h := newHarnessWith(t, registry, true)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}

	// Parent workspace and tenant scopes carry trusted exempt configs for reqA,
	// but must be rejected against the requirement's project scope before config.
	for _, scope := range []Scope{wsScope, tenantScope} {
		requireNoServiceError(t, registry.SetGateConfig(scope, h.reqA, "S2", "tech_manager",
			GateConfig{Exempt: true, Mode: shared.BindingModeSequential}))
	}
	resolve := func(scope Scope, role string) *httptest.ResponseRecorder {
		t.Helper()
		body := peopleJSON(t, map[string]any{"scope": scope, "req": h.reqA, "stage": "S2", "role": role})
		return h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), body, nil)
	}
	for _, scope := range []Scope{wsScope, tenantScope} {
		assertError(t, resolve(scope, "tech_manager"), http.StatusUnprocessableEntity, CodeScopeMismatch)
	}

	// A workspace-only member (no project membership) is the only member of a
	// workspace-scoped org binding for tech_manager.
	workspaceOnly := testUUID(t, 710)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: workspaceOnly, Role: "member"})
	h.dir.AddWorkspaceMember(h.wsA1, workspaceOnly, "member")
	rec := h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": wsScope, "name": "Resolve Workspace Org"}),
		writeHeaders("resolve-ws-org", ""))
	wsOrgID := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+wsOrgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": workspaceOnly, "role": "tech_manager"}),
		writeHeaders("resolve-ws-member", "1"))
	decodeSuccess(t, rec, http.StatusCreated)
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": wsScope, "org": wsOrgID, "role": "tech_manager"}),
		writeHeaders("resolve-ws-binding", ""))
	decodeSuccess(t, rec, http.StatusCreated)

	// With no project binding, project resolution falls back to the workspace
	// binding but evaluates the candidate at the project scope, where the
	// workspace-only member has no access.
	e := assertError(t, resolve(projScope, "tech_manager"), http.StatusUnprocessableEntity, CodeRoleForbidden)
	if e.Message != "候选人员无权限" {
		t.Errorf("workspace-only candidate message = %q", e.Message)
	}

	// Without any exemption, a workspace-scope request cannot select the
	// workspace-only candidate from another workspace binding for this project
	// requirement; parent scope is rejected rather than resolved.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+wsOrgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": workspaceOnly, "role": "workspace_role"}),
		writeHeaders("resolve-ws-member-2", "2"))
	decodeSuccess(t, rec, http.StatusCreated)
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": wsScope, "org": wsOrgID, "role": "workspace_role"}),
		writeHeaders("resolve-ws-binding-2", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	assertError(t, resolve(wsScope, "workspace_role"), http.StatusUnprocessableEntity, CodeScopeMismatch)

	// Project-level disallow-upward config is authoritative for the exact scope.
	requireNoServiceError(t, registry.SetGateConfig(projScope, h.reqA, "S2", "tech_manager",
		GateConfig{DisallowUpwardFallback: true}))
	assertError(t, resolve(projScope, "tech_manager"), http.StatusUnprocessableEntity, CodeRoleUnmapped)

	// A project-scoped binding resolves normally when the request scope matches.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": projScope, "name": "Resolve Project Org"}),
		writeHeaders("resolve-proj-org", ""))
	projOrgID := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+projOrgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": h.memberA, "role": "project_role"}),
		writeHeaders("resolve-proj-member", "1"))
	decodeSuccess(t, rec, http.StatusCreated)
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": projScope, "org": projOrgID, "role": "project_role"}),
		writeHeaders("resolve-proj-binding", ""))
	decodeSuccess(t, rec, http.StatusCreated)

	for _, scope := range []Scope{wsScope, tenantScope} {
		requireNoServiceError(t, registry.SetGateConfig(scope, h.reqA, "S2", "project_role",
			GateConfig{Exempt: true}))
		assertError(t, resolve(scope, "project_role"), http.StatusUnprocessableEntity, CodeScopeMismatch)
	}
	rec = resolve(projScope, "project_role")
	resp := decodeSuccess(t, rec, http.StatusOK)
	data := resp["data"].(map[string]any)
	users, ok := data["users"].([]any)
	if !ok || len(users) != 1 || users[0] != h.memberA || data["source"] != "project" || data["allow_basis"] != "resolved" {
		t.Fatalf("exact project resolve = %#v", data)
	}
}
