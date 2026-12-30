package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/authz"
)

func addDualRoleAdmin(t *testing.T, h *testHarness) string {
	t.Helper()
	userID := testUUID(t, 300)
	h.dir.AddPlatformAdmin(userID)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: userID, Role: "admin"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantB, UserID: userID, Role: "member"})
	h.dir.AddWorkspaceMember(h.wsA1, userID, "owner")
	h.dir.AddWorkspaceMember(h.wsA2, userID, "admin")
	h.dir.AddWorkspaceMember(h.wsB1, userID, "member")
	h.dir.AddProjectMember(h.projA, userID)
	h.dir.AddProjectMember(h.projA2, userID)
	h.dir.AddProjectMember(h.projB, userID)
	return userID
}

func addDualRoleWorkspaceOwner(t *testing.T, h *testHarness) string {
	t.Helper()
	userID := testUUID(t, 301)
	h.dir.AddPlatformAdmin(userID)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: userID, Role: "member"})
	h.dir.AddWorkspaceMember(h.wsA1, userID, "owner")
	h.dir.AddProjectMember(h.projA, userID)
	return userID
}

func addDualRoleGuest(t *testing.T, h *testHarness) string {
	t.Helper()
	userID := testUUID(t, 302)
	h.dir.AddPlatformAdmin(userID)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: userID, Role: "guest"})
	h.dir.AddWorkspaceMember(h.wsA1, userID, "guest")
	h.dir.AddProjectMember(h.projA, userID)
	return userID
}

func tenantWriteHeaders(tenantID, idem, ifMatch string) map[string]string {
	headers := writeHeaders(idem, ifMatch)
	if tenantID != "" {
		headers[HeaderTenantID] = tenantID
	}
	return headers
}

func TestHTTPPlatformAdminTenantContextFlow(t *testing.T) {
	t.Run("dual tenant admin and workspace owner uses tenant permissions", func(t *testing.T) {
		h := newHarness(t)
		dual := addDualRoleAdmin(t, h)
		tenantHeader := map[string]string{HeaderTenantID: h.tenantA}

		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(dual), "", tenantHeader)
		body := decodeSuccess(t, rec, http.StatusOK)
		data := body["data"].(map[string]any)
		if data["id"] != h.reqA || h.callsFor("getRequirement") != 1 {
			t.Errorf("dual role GET data=%#v calls=%d", data, h.callsFor("getRequirement"))
		}

		rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(dual),
			jsonBody(map[string]any{"scope": h.projAScope(), "title": "dual create"}),
			tenantWriteHeaders(h.tenantA, "dual-create", ""))
		body = decodeSuccess(t, rec, http.StatusCreated)
		data = body["data"].(map[string]any)
		if data["actor"] != dual || data["title"] != "dual create" {
			t.Errorf("dual role create data = %#v", data)
		}

		rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(dual), `{"title":"dual update"}`, tenantWriteHeaders(h.tenantA, "dual-update", "3"))
		body = decodeSuccess(t, rec, http.StatusOK)
		data = body["data"].(map[string]any)
		if data["title"] != "dual update" || data["rev"] != float64(4) || h.callsFor("patchRequirement") != 1 {
			t.Errorf("dual role patch data=%#v calls=%d", data, h.callsFor("patchRequirement"))
		}

		rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(h.projAScope()), humanP(dual), "", tenantHeader)
		body = decodeSuccess(t, rec, http.StatusOK)
		items := body["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["actor"] != dual || h.callsFor("listTemplates") != 1 {
			t.Errorf("dual role template list = %#v calls=%d", body["items"], h.callsFor("listTemplates"))
		}

		// PAT credentials preserve the tenant-scoped identity.
		rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, patP(dual), "", tenantHeader)
		decodeSuccess(t, rec, http.StatusOK)
		if h.callsFor("getRequirement") != 2 {
			t.Errorf("dual role PAT get calls = %d, want 2", h.callsFor("getRequirement"))
		}

		// Without X-Tenant-ID the independent audit identity wins over
		// memberships, so tenant content stays denied and no handler runs.
		gets := h.callsFor("getRequirement")
		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(dual), "", nil)
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if h.callsFor("getRequirement") != gets {
			t.Errorf("platform audit identity ran requirement handler: calls = %d, want %d", h.callsFor("getRequirement"), gets)
		}
		last := lastAudit(t, h.audit)
		if last.Category != AuditCategoryCollab || last.ActorType != authz.ActorPlatformAdmin ||
			last.ActorID != dual || last.Action != string(PermRequirementRead) ||
			last.Result != "denied" || last.ReasonCode != CodeDenied {
			t.Errorf("dual role no-hint platform denial audit = %+v", last)
		}
	})

	t.Run("workspace owner role drives dual-role permissions", func(t *testing.T) {
		h := newHarness(t)
		dualOwner := addDualRoleWorkspaceOwner(t, h)
		tenantHeader := map[string]string{HeaderTenantID: h.tenantA}

		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(dualOwner), "", tenantHeader)
		decodeSuccess(t, rec, http.StatusOK)

		rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(dualOwner),
			jsonBody(map[string]any{"scope": h.projAScope(), "title": "owner create"}),
			tenantWriteHeaders(h.tenantA, "dual-owner-create", ""))
		body := decodeSuccess(t, rec, http.StatusCreated)
		if body["data"].(map[string]any)["actor"] != dualOwner {
			t.Errorf("dual workspace owner create data = %#v", body["data"])
		}
	})

	t.Run("role-limited dual-role guest does not gain admin permissions", func(t *testing.T) {
		h := newHarness(t)
		dualGuest := addDualRoleGuest(t, h)
		tenantHeader := map[string]string{HeaderTenantID: h.tenantA}

		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(dualGuest), "", tenantHeader)
		decodeSuccess(t, rec, http.StatusOK)

		h.audit.Reset()
		rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(dualGuest),
			jsonBody(map[string]any{"scope": h.projAScope(), "title": "guest create"}),
			tenantWriteHeaders(h.tenantA, "dual-guest-create", ""))
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if h.callsFor("createRequirement") != 0 {
			t.Errorf("dual guest create ran handler: calls = %d", h.callsFor("createRequirement"))
		}
		last := lastAudit(t, h.audit)
		if last.Category != AuditCategoryCollab || last.ActorType != authz.ActorUser ||
			last.ActorID != dualGuest || last.TenantID != h.tenantA ||
			last.Action != string(PermRequirementCreate) || last.Result != "denied" || last.ReasonCode != CodeDenied {
			t.Errorf("dual guest denial audit = %+v", last)
		}
	})

	t.Run("unmatched hint on a dual-role user keeps platform audit view", func(t *testing.T) {
		h := newHarness(t)
		dual := testUUID(t, 303)
		h.dir.AddPlatformAdmin(dual)
		h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: dual, Role: "admin"})
		h.dir.AddWorkspaceMember(h.wsA1, dual, "owner")
		h.dir.AddProjectMember(h.projA, dual)

		h.audit.Reset()
		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(dual), "", map[string]string{HeaderTenantID: h.tenantB})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("unmatched hint ran requirement handler: calls = %d", h.callsFor("getRequirement"))
		}
		last := lastAudit(t, h.audit)
		if last.ActorType != authz.ActorPlatformAdmin || last.ActorID != dual ||
			last.Result != "denied" || last.ReasonCode != CodeDenied {
			t.Errorf("unmatched hint platform audit = %+v", last)
		}
	})

	t.Run("dual role cross tenant hidden and missing stay isolated", func(t *testing.T) {
		h := newHarness(t)
		dual := addDualRoleAdmin(t, h)
		tenantAHeader := map[string]string{HeaderTenantID: h.tenantA}
		missing := testUUID(t, 399)

		// Dual-role user can operate in tenant B when that membership is the
		// explicitly selected context.
		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqB, humanP(dual), "", map[string]string{HeaderTenantID: h.tenantB})
		decodeSuccess(t, rec, http.StatusOK)
		if h.callsFor("getRequirement") != 1 {
			t.Errorf("tenant B get calls = %d, want 1", h.callsFor("getRequirement"))
		}

		// Selecting tenant B does not grant access to tenant A objects.
		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(dual), "", map[string]string{HeaderTenantID: h.tenantB})
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantB, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.ActorType != authz.ActorUser || last.ActorID != dual || last.Metadata["cross_tenant"] != true {
			t.Errorf("tenant B cross-tenant audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantA, h.wsA1, h.projA, h.reqA)

		// Selecting tenant A hides tenant B objects, same-tenant unreadable
		// objects, and missing ids behind identical 404 responses.
		h.audit.Reset()
		crossRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqB, humanP(dual), "", tenantAHeader)
		crossAudit := lastAudit(t, h.audit)
		h.audit.Reset()
		hiddenRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqPriv, humanP(dual), "", tenantAHeader)
		hiddenAudit := lastAudit(t, h.audit)
		h.audit.Reset()
		missingRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+missing, humanP(dual), "", tenantAHeader)
		missingAudit := lastAudit(t, h.audit)

		for _, rec := range []*httptest.ResponseRecorder{crossRec, hiddenRec, missingRec} {
			assertError(t, rec, http.StatusNotFound, CodeNotFound)
		}
		if h.callsFor("getRequirement") != 1 {
			t.Errorf("cross/hidden/missing GET ran handler: calls = %d, want 1", h.callsFor("getRequirement"))
		}
		sameErrorShape(t, crossRec, missingRec)
		sameErrorShape(t, hiddenRec, missingRec)

		assertDesensitizedAudit(t, crossAudit, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		assertDesensitizedAudit(t, hiddenAudit, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		assertDesensitizedAudit(t, missingAudit, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if crossAudit.ActorType != authz.ActorUser || crossAudit.ActorID != dual || crossAudit.Metadata["cross_tenant"] != true {
			t.Errorf("cross-tenant audit = %+v", crossAudit)
		}
		if hiddenAudit.Metadata["cross_tenant"] == true {
			t.Errorf("same-tenant hidden audit must not set cross_tenant: %+v", hiddenAudit)
		}
		if crossAudit.TargetID != "" || hiddenAudit.TargetID != "" || missingAudit.TargetID != "" {
			t.Errorf("hidden/missing target ids must be empty: cross=%q hidden=%q missing=%q", crossAudit.TargetID, hiddenAudit.TargetID, missingAudit.TargetID)
		}
		sameAuditShapeExceptTarget(t, hiddenAudit, missingAudit)
		assertAuditHasNoIdentifiers(t, crossAudit, h.tenantB, h.wsB1, h.projB, h.reqB)
		assertAuditHasNoIdentifiers(t, hiddenAudit, h.reqPriv, missing)
		assertAuditHasNoIdentifiers(t, missingAudit, h.reqPriv, missing)

		// Cross-tenant writes are hidden before the handler or idempotency key
		// are evaluated, with the same desensitized audit attribution.
		patches := h.callsFor("patchRequirement")
		h.audit.Reset()
		rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqB, humanP(dual),
			`{"title":"cross update"}`, tenantWriteHeaders(h.tenantA, "dual-cross-patch", "1"))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("patchRequirement") != patches {
			t.Errorf("cross-tenant PATCH ran handler: calls = %d, want %d", h.callsFor("patchRequirement"), patches)
		}
		last = lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementUpdate), CodeNotFound, http.MethodPatch, APIPrefix+"/requirements/{id}")
		if last.ActorType != authz.ActorUser || last.ActorID != dual || last.Metadata["cross_tenant"] != true {
			t.Errorf("cross-tenant PATCH audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantB, h.wsB1, h.projB, h.reqB)

		creates := h.callsFor("createRequirement")
		h.audit.Reset()
		rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(dual),
			jsonBody(map[string]any{"scope": Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}, "title": "cross create"}),
			tenantWriteHeaders(h.tenantA, "dual-cross-create", ""))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("createRequirement") != creates {
			t.Errorf("cross-tenant POST ran handler: calls = %d, want %d", h.callsFor("createRequirement"), creates)
		}
		last = lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementCreate), CodeNotFound, http.MethodPost, APIPrefix+"/requirements")
		if last.ActorType != authz.ActorUser || last.ActorID != dual || last.Metadata["cross_tenant"] != true {
			t.Errorf("cross-tenant POST audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantB, h.wsB1, h.projB)
	})

	t.Run("pure platform administrator keeps read-only audit view", func(t *testing.T) {
		h := newHarness(t)
		path := APIPrefix + "/requirements/" + h.reqA

		for _, headers := range []map[string]string{nil, {HeaderTenantID: h.tenantA}} {
			h.audit.Reset()
			rec := h.do(http.MethodGet, path, humanP(h.platformAdmin), "", headers)
			assertError(t, rec, http.StatusForbidden, CodeDenied)
			if h.callsFor("getRequirement") != 0 {
				t.Errorf("pure platform admin GET ran handler: calls = %d", h.callsFor("getRequirement"))
			}
			last := lastAudit(t, h.audit)
			if last.Category != AuditCategoryCollab || last.ActorType != authz.ActorPlatformAdmin ||
				last.ActorID != h.platformAdmin || last.Action != string(PermRequirementRead) ||
				last.Result != "denied" || last.ReasonCode != CodeDenied {
				t.Errorf("pure platform admin denial audit = %+v", last)
			}
		}

		h.audit.Reset()
		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqB, humanP(h.platformAdmin), "", map[string]string{HeaderTenantID: h.tenantB})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("pure platform admin cross-tenant GET ran handler: calls = %d", h.callsFor("getRequirement"))
		}

		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}), humanP(h.platformAdmin), "", map[string]string{HeaderTenantID: h.tenantA})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if h.callsFor("listTemplates") != 0 {
			t.Errorf("pure platform admin template list ran handler: calls = %d", h.callsFor("listTemplates"))
		}

		// The resolved pure platform identity can read audit metadata but no
		// collaboration content.
		resolved, resolveErr := h.dir.ResolveIdentity(context.Background(), *humanP(h.platformAdmin), h.tenantA)
		if resolveErr != nil || !resolved.PlatformAdmin || resolved.TenantID != "" || resolved.ActorType != authz.ActorPlatformAdmin {
			t.Fatalf("pure platform admin resolution = %+v, %+v", resolved, resolveErr)
		}
		a := h.rt.Authorizer()
		tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
		if allowed, err := a.CanAccessScope(context.Background(), resolved, PermAuditRead, tenantScope); err != nil || !allowed {
			t.Errorf("platform admin audit.read CanAccessScope = %v, %+v; want allowed", allowed, err)
		}
		if allowed, err := a.CanAccessScope(context.Background(), resolved, PermRequirementRead, h.projAScope()); err != nil || allowed {
			t.Errorf("platform admin requirement.read CanAccessScope = %v, %+v; want denied", allowed, err)
		}
		h.audit.Reset()
		if _, err := a.AuthorizeScope(context.Background(), resolved, PermAuditRead, tenantScope); err != nil {
			t.Errorf("platform admin audit.read AuthorizeScope error = %+v", err)
		}
		last := lastAudit(t, h.audit)
		if last.Action != string(PermAuditRead) || last.Result != "success" || last.ActorType != authz.ActorPlatformAdmin || last.ActorID != h.platformAdmin {
			t.Errorf("platform admin audit.read success audit = %+v", last)
		}
	})

	t.Run("ordinary tenant member behavior is unchanged", func(t *testing.T) {
		h := newHarness(t)
		tenantHeader := map[string]string{HeaderTenantID: h.tenantA}

		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), "", tenantHeader)
		decodeSuccess(t, rec, http.StatusOK)
		if h.callsFor("getRequirement") != 1 {
			t.Errorf("member GET calls = %d, want 1", h.callsFor("getRequirement"))
		}

		rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA),
			jsonBody(map[string]any{"scope": h.projAScope(), "title": "member create"}),
			tenantWriteHeaders(h.tenantA, "member-create", ""))
		body := decodeSuccess(t, rec, http.StatusCreated)
		if body["data"].(map[string]any)["actor"] != h.memberA {
			t.Errorf("member create data = %#v", body["data"])
		}

		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqPriv, humanP(h.memberA), "", tenantHeader)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.ActorType != authz.ActorUser || last.ActorID != h.memberA || last.Metadata["cross_tenant"] == true {
			t.Errorf("member hidden audit = %+v", last)
		}

		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqB, humanP(h.memberA), "", tenantHeader)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last = lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["cross_tenant"] != true {
			t.Errorf("member cross-tenant audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantB, h.wsB1, h.projB, h.reqB)
	})
}

func TestHTTPRequirementDualRoleSuccessAudit(t *testing.T) {
	h := newReqHarness(t)
	active := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Default requirement workflow", requirementConfig(t))
	templateID, _ := active["id"].(string)

	dualAdmin := testUUID(t, 310)
	h.dir.AddPlatformAdmin(dualAdmin)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: dualAdmin, Role: "admin"})
	h.dir.AddWorkspaceMember(h.wsA1, dualAdmin, "owner")
	h.dir.AddProjectMember(h.projA1, dualAdmin)

	dualOwner := testUUID(t, 311)
	h.dir.AddPlatformAdmin(dualOwner)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: dualOwner, Role: "member"})
	h.dir.AddWorkspaceMember(h.wsA1, dualOwner, "owner")
	h.dir.AddProjectMember(h.projA1, dualOwner)

	tenantHeader := map[string]string{HeaderTenantID: h.tenantA}
	h.audit.Reset()
	rec := h.do(http.MethodPost, APIPrefix+"/requirements", dualAdmin,
		jsonBody(map[string]any{
			"scope":  h.proj1Scope(),
			"type":   "requirement",
			"title":  "Dual role requirement",
			"values": map[string]any{"category": "feature"},
		}),
		map[string]string{HeaderIdempotencyKey: h.nextKey("dual-req-create"), HeaderTenantID: h.tenantA})
	body := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, body)
	requirementID, _ := created["id"].(string)
	if !ValidUUID(requirementID) || created["created_by"] != dualAdmin || created["updated_by"] != dualAdmin {
		t.Errorf("dual admin created requirement = %#v", created)
	}
	if created["template_id"] != templateID {
		t.Errorf("dual admin template id = %#v, want %q", created["template_id"], templateID)
	}
	actions := strings.Join(templateActions(t, body), ",")
	if !strings.Contains(actions, "update") || !strings.Contains(actions, "transition") || !strings.Contains(actions, "archive") {
		t.Errorf("dual admin allowed_actions = %q, want update,transition,archive", actions)
	}
	records := h.audit.Records()
	if len(records) != 1 {
		t.Fatalf("dual admin create audit records = %d, want 1: %+v", len(records), records)
	}
	last := records[0]
	if last.Category != AuditCategoryCollab || last.Action != "requirement.create" ||
		last.ActorType != authz.ActorUser || last.ActorID != dualAdmin ||
		last.TenantID != h.tenantA || last.WorkspaceID != h.wsA1 || last.ProjectID != h.projA1 ||
		last.TargetType != "requirement" || last.TargetID != requirementID ||
		last.Result != "success" || last.ReasonCode != "" {
		t.Errorf("dual admin create success audit = %+v", last)
	}
	if last.Metadata["template_id"] != templateID || last.Metadata["state"] != "draft" || fmt.Sprint(last.Metadata["rev"]) != "1" {
		t.Errorf("dual admin create audit metadata = %+v", last.Metadata)
	}

	// GET returns the created requirement and allowed actions to the dual-role
	// user in tenant context.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+requirementID, dualAdmin, "", tenantHeader)
	body = decodeSuccess(t, rec, http.StatusOK)
	if requirementData(t, body)["created_by"] != dualAdmin {
		t.Errorf("dual admin GET requirement = %#v", body["data"])
	}
	if got := strings.Join(templateActions(t, body), ","); !strings.Contains(got, "update") {
		t.Errorf("dual admin GET allowed_actions = %q, want update", got)
	}

	// Without tenant context the same account is the platform audit identity
	// and cannot read the requirement.
	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+requirementID, dualAdmin, "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	last = lastAudit(t, h.audit)
	if last.ActorType != authz.ActorPlatformAdmin || last.ActorID != dualAdmin ||
		last.Action != string(PermRequirementRead) || last.Result != "denied" || last.ReasonCode != CodeDenied {
		t.Errorf("dual admin no-context denial audit = %+v", last)
	}

	// A platform admin whose tenant role is member but whose workspace role
	// is owner gets workspace-scope admin permissions.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", dualOwner,
		jsonBody(map[string]any{
			"scope":  h.proj1Scope(),
			"type":   "requirement",
			"title":  "Dual workspace owner requirement",
			"values": map[string]any{"category": "feature"},
		}),
		map[string]string{HeaderIdempotencyKey: h.nextKey("dual-owner-req-create"), HeaderTenantID: h.tenantA})
	body = decodeSuccess(t, rec, http.StatusCreated)
	ownerCreated := requirementData(t, body)
	if ownerCreated["created_by"] != dualOwner {
		t.Errorf("dual workspace owner created requirement = %#v", ownerCreated)
	}
	if got := strings.Join(templateActions(t, body), ","); !strings.Contains(got, "archive") {
		t.Errorf("dual workspace owner allowed_actions = %q, want archive", got)
	}

	rec = h.do(http.MethodPost, APIPrefix+"/templates", dualOwner,
		h.createBody(h.proj1Scope(), "workflow", "Dual owner template", validTemplateConfig(t)),
		map[string]string{HeaderIdempotencyKey: h.nextKey("dual-owner-tpl"), HeaderTenantID: h.tenantA})
	body = decodeSuccess(t, rec, http.StatusCreated)
	if templateData(t, body)["created_by"] != dualOwner {
		t.Errorf("dual workspace owner created template = %#v", body["data"])
	}

	// An ordinary tenant member keeps the member role: requirement create
	// succeeds, template configuration is denied and audited.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", h.memberA,
		jsonBody(map[string]any{
			"scope":  h.proj1Scope(),
			"type":   "requirement",
			"title":  "Ordinary member requirement",
			"values": map[string]any{"category": "feature"},
		}),
		map[string]string{HeaderIdempotencyKey: h.nextKey("member-req-create"), HeaderTenantID: h.tenantA})
	body = decodeSuccess(t, rec, http.StatusCreated)
	if got := strings.Join(templateActions(t, body), ","); got != "update,transition" {
		t.Errorf("ordinary member allowed_actions = %q, want update,transition", got)
	}

	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.memberA,
		h.createBody(h.proj1Scope(), "workflow", "Member template", validTemplateConfig(t)),
		map[string]string{HeaderIdempotencyKey: h.nextKey("member-tpl"), HeaderTenantID: h.tenantA})
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	last = lastAudit(t, h.audit)
	if last.Action != string(PermTemplateCreate) || last.Result != "denied" || last.ReasonCode != CodeDenied ||
		last.ActorType != authz.ActorUser || last.ActorID != h.memberA || last.TenantID != h.tenantA {
		t.Errorf("ordinary member template denial audit = %+v", last)
	}
}
