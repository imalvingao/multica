package collabv1

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"testing"
)

func TestPermissionCatalogIntegrity(t *testing.T) {
	if len(PermissionCatalog) == 0 {
		t.Fatal("permission catalog is empty")
	}
	seen := map[Permission]bool{}
	for _, s := range PermissionCatalog {
		if seen[s.Key] {
			t.Errorf("duplicate permission key %q", s.Key)
		}
		seen[s.Key] = true
		resource, operation, ok := strings.Cut(string(s.Key), ".")
		if !ok || resource == "" || operation == "" {
			t.Errorf("permission key %q must be resource.operation", s.Key)
		}
		if s.Resource != resource || s.Operation != operation {
			t.Errorf("permission %q has mismatched resource/operation (%q/%q)", s.Key, s.Resource, s.Operation)
		}
		if s.Covers == "" {
			t.Errorf("permission %q has no coverage description", s.Key)
		}
		if s.DefaultRole != "admin" && s.DefaultRole != "member" && s.DefaultRole != "guest" {
			t.Errorf("permission %q has invalid default role %q", s.Key, s.DefaultRole)
		}
		got, found := LookupPermission(s.Key)
		if !found || got != s {
			t.Errorf("LookupPermission(%q) = %+v, %v; want catalog row", s.Key, got, found)
		}
	}
	sorted := SortedPermissionKeys()
	if len(sorted) != len(PermissionCatalog) {
		t.Fatalf("SortedPermissionKeys returned %d keys, want %d", len(sorted), len(PermissionCatalog))
	}
	if !sort.SliceIsSorted(sorted, func(i, j int) bool { return sorted[i] < sorted[j] }) {
		t.Error("SortedPermissionKeys is not sorted")
	}
	for _, key := range []Permission{
		// Explicit named action keys from the contract.
		PermTemplateRead, PermTemplateCreate, PermTemplateUpdate, PermTemplateArchive,
		PermRequirementRead, PermRequirementCreate, PermRequirementUpdate, PermRequirementArchive,
		PermRequirementTransition,
		PermBaselineRead, PermBaselineCreate, PermBaselineConfirm,
		PermChangeRead, PermChangeCreate, PermChangeUpdate, PermChangeArchive, PermChangeDecide,
		PermPolicyManage,
		PermHandoverDecide, PermStoryDispatch, PermGateVote, PermAcceptanceDecide,
		PermReleaseMerge, PermSyncRetry, PermAuditExport,
		// Keys added for organization, collaboration, iteration and scope-change coverage.
		PermOrgMemberManage, PermAcceptanceUserConfirm, PermAttachmentRead, PermAttachmentCreate,
		PermIterationReopen, PermIterationScopeChange, PermReleaseScopeChange,
	} {
		if _, ok := LookupPermission(key); !ok {
			t.Errorf("missing required permission key %q", key)
		}
	}
}

func TestPermissionDefaultRoles(t *testing.T) {
	wantGuest := map[Permission]bool{
		PermTemplateRead: true, PermRequirementRead: true, PermNoteRead: true,
		PermAttachmentRead: true, PermReviewRead: true, PermBaselineRead: true,
		PermChangeRead: true, PermIterationRead: true, PermReleaseRead: true,
		PermEpicRead: true, PermSolutionRead: true, PermStoryRead: true,
		PermHandoverRead: true, PermGateRead: true, PermAcceptanceRead: true,
		PermEventRead: true, PermContextRead: true, PermNoticeRead: true,
	}
	wantMember := map[Permission]bool{
		PermTemplateRead: true, PermRequirementRead: true, PermRequirementCreate: true,
		PermRequirementUpdate: true, PermRequirementTransition: true,
		PermNoteRead: true, PermNoteCreate: true, PermNoteUpdate: true,
		PermAttachmentRead: true, PermAttachmentCreate: true,
		PermReviewRead: true, PermReviewCreate: true,
		PermBaselineRead: true, PermBaselineCreate: true, PermBaselineConfirm: true,
		PermChangeRead: true, PermChangeCreate: true, PermChangeUpdate: true, PermChangeDecide: true,
		PermOrgRead: true, PermBindingRead: true,
		PermIterationRead: true, PermIterationUpdate: true,
		PermReleaseRead: true, PermReleaseUpdate: true, PermReleaseMerge: true,
		PermSyncRead: true,
		PermEpicRead: true, PermEpicCreate: true, PermEpicUpdate: true,
		PermSolutionRead: true, PermSolutionCreate: true, PermSolutionUpdate: true,
		PermStoryRead: true, PermStoryCreate: true, PermStoryUpdate: true, PermStoryDispatch: true,
		PermHandoverRead: true, PermHandoverCreate: true, PermHandoverDecide: true,
		PermGateRead: true, PermGateCreate: true, PermGateVote: true,
		PermAcceptanceRead: true, PermAcceptanceCreate: true, PermAcceptanceDecide: true,
		PermAcceptanceUserConfirm: true,
		PermEventRead:             true, PermContextRead: true, PermNoticeRead: true,
	}
	for _, s := range PermissionCatalog {
		if guest := s.DefaultRole == "guest" || s.DefaultRole == "member" || s.DefaultRole == "admin"; !guest {
			t.Errorf("unexpected default class for %s", s.Key)
		}
		if wantGuest[s.Key] && (s.DefaultRole != "guest" && s.DefaultRole != "member") {
			// guest defaults are also available to members; the catalog labels
			// the widest default role only.
			t.Errorf("%s should be readable by guests", s.Key)
		}
		if !wantGuest[s.Key] && s.DefaultRole == "guest" {
			t.Errorf("%s is guest-readable but not in the expected guest read set", s.Key)
		}
		if wantMember[s.Key] && s.DefaultRole == "admin" {
			t.Errorf("%s should be in member defaults", s.Key)
		}
		if !wantMember[s.Key] && s.DefaultRole != "admin" {
			t.Errorf("%s unexpectedly in default role set %s", s.Key, s.DefaultRole)
		}
	}
}

func TestHumanOnlyPermissionSet(t *testing.T) {
	want := map[Permission]bool{
		PermBaselineConfirm:       true,
		PermChangeDecide:          true,
		PermGateVote:              true,
		PermAcceptanceDecide:      true,
		PermAcceptanceUserConfirm: true,
	}
	for _, s := range PermissionCatalog {
		if s.HumanOnly != want[s.Key] {
			t.Errorf("%s human_only = %v, want %v", s.Key, s.HumanOnly, want[s.Key])
		}
		if s.HumanOnly && ReadPermissionFor(s.Key) == "" {
			t.Errorf("human-only permission %s has no read permission mapping", s.Key)
		}
	}
}

func TestReadPermissionFor(t *testing.T) {
	for _, s := range PermissionCatalog {
		read := ReadPermissionFor(s.Key)
		if read == "" {
			t.Errorf("ReadPermissionFor(%s) is empty", s.Key)
			continue
		}
		if s.Operation == "read" && read != s.Key {
			t.Errorf("ReadPermissionFor(%s) = %s, want itself", s.Key, read)
		}
		if _, ok := LookupPermission(read); !ok {
			t.Errorf("ReadPermissionFor(%s) = %s which is not in the catalog", s.Key, read)
		}
	}
	if got := ReadPermissionFor(PermRequirementTransition); got != PermRequirementRead {
		t.Errorf("transition read mapping = %s", got)
	}
	if got := ReadPermissionFor(PermAcceptanceUserConfirm); got != PermAcceptanceRead {
		t.Errorf("user confirm read mapping = %s", got)
	}
	if got := ReadPermissionFor(PermPolicyManage); got != PermPolicyRead {
		t.Errorf("policy manage read mapping = %s", got)
	}
}

func TestEndpointCatalogIntegrity(t *testing.T) {
	seen := map[string]bool{}
	writeMethods := map[string]bool{
		http.MethodPost: true, http.MethodPatch: true, http.MethodPut: true, http.MethodDelete: true,
	}
	for _, e := range EndpointCatalog {
		key := EndpointKey(e.Method, e.Path)
		if seen[key] {
			t.Errorf("duplicate endpoint %s", key)
		}
		seen[key] = true
		spec, ok := LookupPermission(e.Permission)
		if !ok {
			t.Errorf("endpoint %s uses unknown permission %q", key, e.Permission)
		}
		if e.HumanOnly != spec.HumanOnly {
			t.Errorf("endpoint %s human_only=%v but permission %s human_only=%v", key, e.HumanOnly, e.Permission, spec.HumanOnly)
		}
		wantWrite := writeMethods[e.Method] && e.Path != "/resolve"
		if e.Write != wantWrite {
			t.Errorf("endpoint %s write=%v, want %v", key, e.Write, wantWrite)
		}
		if e.ScopeFrom == ScopeFromResource {
			if !strings.Contains(e.Path, "{"+e.EffectiveIDParam()+"}") {
				t.Errorf("object endpoint %s has no {%s} path param (param=%q)", key, e.EffectiveIDParam(), e.EffectiveIDParam())
			}
			if e.IfMatch != e.Write {
				t.Errorf("object endpoint %s if_match=%v, want match write=%v", key, e.IfMatch, e.Write)
			}
		}
		if e.ScopeFrom != ScopeFromResource && strings.Contains(e.Path, "{") {
			t.Errorf("non-resource endpoint %s must not contain path params", key)
		}
		if e.Write && e.ScopeFrom == ScopeFromBody {
			// Scope consistency is enforced by the guard for body-scoped creates.
			if !strings.HasPrefix(e.Path, "/") {
				t.Errorf("endpoint %s has invalid path", key)
			}
		}
	}
	required := []string{
		"GET /templates", "POST /templates", "GET /templates/{id}", "PATCH /templates/{id}", "DELETE /templates/{id}",
		"GET /requirements", "POST /requirements", "GET /requirements/{id}", "PATCH /requirements/{id}",
		"DELETE /requirements/{id}", "POST /requirements/{id}/transition",
		"GET /requirements/{id}/notes", "POST /requirements/{id}/notes", "PATCH /notes/{id}", "DELETE /notes/{id}",
		"GET /attachments", "POST /attachments", "GET /attachments/{id}", "GET /attachments/{id}/download",
		"GET /requirements/{id}/reviews", "POST /requirements/{id}/reviews", "GET /reviews/{id}",
		"GET /baselines", "POST /baselines", "GET /baselines/{id}", "POST /baselines/{id}/confirm",
		"GET /changes", "POST /changes", "GET /changes/{id}", "PATCH /changes/{id}", "POST /changes/{id}/decide",
		"GET /orgs", "POST /orgs", "PATCH /orgs/{id}", "DELETE /orgs/{id}", "GET /orgs/{id}/members", "POST /orgs/{id}/members", "PATCH /orgs/{id}/members/{user_id}", "DELETE /orgs/{id}/members/{user_id}",
		"GET /bindings", "POST /bindings", "PATCH /bindings/{id}", "DELETE /bindings/{id}", "POST /resolve",
		"GET /policies", "POST /policies", "PATCH /policies/{id}", "DELETE /policies/{id}",
		"GET /iterations", "POST /iterations", "GET /iterations/{id}", "PATCH /iterations/{id}", "POST /iterations/{id}/transition",
		"GET /releases", "POST /releases", "GET /releases/{id}", "PATCH /releases/{id}", "POST /releases/{id}/transition",
		"GET /sync", "POST /sync/{event}/retry",
		"GET /execution/iterations", "GET /execution/releases", "POST /execution/releases/{id}/merge",
		"GET /execution/epics", "GET /execution/stories",
		"GET /epics", "POST /epics", "GET /epics/{id}", "PATCH /epics/{id}", "DELETE /epics/{id}",
		"GET /solutions", "POST /solutions", "GET /solutions/{id}", "PATCH /solutions/{id}", "POST /solutions/{id}/activate",
		"GET /stories", "POST /stories", "GET /stories/{id}", "PATCH /stories/{id}", "POST /stories/{id}/links", "POST /stories/{id}/dispatch",
		"GET /handovers", "POST /handovers", "GET /handovers/{id}", "POST /handovers/{id}/decide",
		"GET /gates", "POST /gates", "GET /gates/{id}", "POST /gates/{id}/vote", "POST /gates/{id}/reopen",
		"GET /acceptances", "POST /acceptances", "GET /acceptances/{id}", "POST /acceptances/{id}/decide",
		"GET /events", "GET /context", "GET /notices", "POST /notices/{id}/read",
		"GET /audit", "GET /audit/export",
	}
	for _, r := range required {
		if !seen[r] {
			t.Errorf("missing required phase-1 endpoint %s", r)
		}
	}
	// Every catalog key must be referenced directly by at least one endpoint
	// or listed in the explicit dynamic-mapping whitelist, and the two sets
	// must stay disjoint.
	directlyBound := map[Permission]bool{}
	for _, e := range EndpointCatalog {
		directlyBound[e.Permission] = true
	}
	for _, s := range PermissionCatalog {
		if directlyBound[s.Key] {
			if _, dynamic := DynamicPermissionBindings[s.Key]; dynamic {
				t.Errorf("permission %s is both directly bound and dynamically mapped", s.Key)
			}
			continue
		}
		binding, ok := DynamicPermissionBindings[s.Key]
		if !ok {
			t.Errorf("permission %s is neither directly referenced by an endpoint nor listed in DynamicPermissionBindings", s.Key)
			continue
		}
		if _, ok := LookupEndpoint(binding.Method, binding.Path); !ok {
			t.Errorf("dynamic mapping for %s references unknown endpoint %s %s", s.Key, binding.Method, binding.Path)
		}
	}
	sync, ok := LookupEndpoint("POST", "/sync/{event}/retry")
	if !ok {
		t.Fatal("sync retry endpoint missing")
	}
	if sync.EffectiveIDParam() != "event" {
		t.Errorf("sync retry ID param = %q, want event", sync.EffectiveIDParam())
	}
	if sync.Permission != PermSyncRetry || !sync.Write || !sync.IfMatch {
		t.Errorf("sync retry endpoint metadata = %+v", sync)
	}
}

func TestEndpointCatalogCoversEveryPermissionKey(t *testing.T) {
	directlyBound := map[Permission]bool{}
	for _, e := range EndpointCatalog {
		directlyBound[e.Permission] = true
	}
	for _, s := range PermissionCatalog {
		if directlyBound[s.Key] {
			if _, duplicate := DynamicPermissionBindings[s.Key]; duplicate {
				t.Errorf("permission %s has both a direct endpoint binding and a dynamic binding", s.Key)
			}
			continue
		}
		binding, ok := DynamicPermissionBindings[s.Key]
		if !ok {
			t.Errorf("permission %s is neither directly referenced by an endpoint nor listed in DynamicPermissionBindings", s.Key)
			continue
		}
		if _, ok := LookupEndpoint(binding.Method, binding.Path); !ok {
			t.Errorf("dynamic binding for %s references unknown endpoint %s %s", s.Key, binding.Method, binding.Path)
		}
		if binding.Trigger == "" {
			t.Errorf("dynamic binding for %s has no trigger description", s.Key)
		}
	}
	for key, binding := range DynamicPermissionBindings {
		if _, ok := LookupPermission(key); !ok {
			t.Errorf("dynamic binding references unknown permission %s", key)
		}
		if _, ok := LookupEndpoint(binding.Method, binding.Path); !ok {
			t.Errorf("dynamic binding for %s references unknown endpoint %s %s", key, binding.Method, binding.Path)
		}
	}
	for _, key := range []Permission{PermAcceptanceUserConfirm, PermIterationReopen, PermIterationScopeChange, PermReleaseScopeChange} {
		if _, ok := DynamicPermissionBindings[key]; !ok {
			t.Errorf("expected dynamic binding whitelist entry for %s", key)
		}
	}
	for _, key := range []Permission{PermIterationReopen, PermIterationScopeChange, PermReleaseScopeChange} {
		spec, ok := LookupPermission(key)
		if !ok {
			t.Errorf("missing permission %s", key)
			continue
		}
		if spec.DefaultRole != "admin" || spec.HumanOnly {
			t.Errorf("%s default_role=%s human_only=%v, want admin/non-human-only", key, spec.DefaultRole, spec.HumanOnly)
		}
	}
}

func TestErrorCodeCatalogConsistency(t *testing.T) {
	if len(ErrorCodeCatalog) < 19 {
		t.Fatalf("error catalog has %d entries", len(ErrorCodeCatalog))
	}
	seen := map[string]bool{}
	for _, s := range ErrorCodeCatalog {
		if seen[s.Code] {
			t.Errorf("duplicate error code %s", s.Code)
		}
		seen[s.Code] = true
		if s.Status < 400 {
			t.Errorf("error code %s has non-error status %d", s.Code, s.Status)
		}
	}
	checks := []struct {
		err  *Error
		code string
		st   int
	}{
		{ErrInvalidField("x", "bad"), CodeInvalidField, 400},
		{ErrUnauthenticated("no"), CodeUnauthenticated, 401},
		{ErrDenied("no"), CodeDenied, 403},
		{ErrHumanRequired("no"), CodeHumanRequired, 403},
		{ErrNotFound(), CodeNotFound, 404},
		{ErrRevConflict(""), CodeRevConflict, 409},
		{ErrKeyReused(), CodeKeyReused, 409},
		{ErrHandoverLocked("x"), CodeHandoverLocked, 409},
		{ErrBaselineRequired("x"), CodeBaselineRequired, 409},
		{ErrMergeRequired("x"), CodeMergeRequired, 409},
		{ErrGatePending("x"), CodeGatePending, 409},
		{ErrInvalidEdge("x"), CodeInvalidEdge, 422},
		{ErrScopeMismatch("x"), CodeScopeMismatch, 422},
		{ErrRoleUnmapped("x"), CodeRoleUnmapped, 422},
		{ErrRoleForbidden("x"), CodeRoleForbidden, 422},
		{ErrEvidenceRequired("x"), CodeEvidenceRequired, 422},
		{ErrRateLimit(), CodeRateLimit, 429},
		{ErrSyncUnavailable("x"), CodeSyncUnavailable, 503},
		{ErrInternal(), CodeInternal, 500},
	}
	for _, c := range checks {
		if c.err.Status != c.st || c.err.Code != c.code {
			t.Errorf("%s status=%d code=%s, want %d/%s", c.code, c.err.Status, c.err.Code, c.st, c.code)
		}
		wantRetry := c.st == 429 || c.st == 503 || c.st >= 500
		if c.err.Retryable != wantRetry {
			t.Errorf("%s retryable=%v, want %v", c.code, c.err.Retryable, wantRetry)
		}
		if !seen[c.code] {
			t.Errorf("constructed code %s missing from catalog", c.code)
		}
	}
}

func TestMemoryPolicyStore(t *testing.T) {
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	wsA := testUUID(t, 3)
	store := NewMemoryPolicyStore()
	ctx := context.Background()

	p1 := Policy{ID: testUUID(t, 10), TenantID: tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: tenantA}, Action: "*", SubjectKind: SubjectRole, SubjectID: "member", Effect: EffectDeny}
	p2 := Policy{ID: testUUID(t, 11), TenantID: tenantA, Scope: Scope{Kind: ScopeKindWorkspace, TenantID: tenantA, WorkspaceID: wsA}, Action: PermRequirementCreate, SubjectKind: SubjectUser, SubjectID: testUUID(t, 12), Effect: EffectAllow}
	pOther := Policy{ID: testUUID(t, 13), TenantID: tenantB, Scope: Scope{Kind: ScopeKindTenant, TenantID: tenantB}, Action: "*", SubjectKind: SubjectRole, SubjectID: "member", Effect: EffectAllow}
	store.Add(pOther)
	store.Add(p1)
	store.Add(p2)

	got, err := store.ListByTenant(ctx, tenantA)
	if err != nil {
		t.Fatalf("ListByTenant: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListByTenant(A) returned %d policies, want 2", len(got))
	}
	store.ReplaceTenant(tenantA, []Policy{p2})
	got, _ = store.ListByTenant(ctx, tenantA)
	if len(got) != 1 || got[0].ID != p2.ID {
		t.Fatalf("ReplaceTenant did not replace tenant A policies: %+v", got)
	}
	gotB, _ := store.ListByTenant(ctx, tenantB)
	if len(gotB) != 1 || gotB[0].ID != pOther.ID {
		t.Fatalf("ReplaceTenant affected tenant B: %+v", gotB)
	}
	store.Replace(nil)
	gotB, _ = store.ListByTenant(ctx, tenantB)
	if len(gotB) != 0 {
		t.Fatalf("Replace(nil) did not clear all policies: %+v", gotB)
	}
	if _, err := NewMemoryPolicyStore().ListByTenant(ctx, tenantA); err != nil || len(got) == 0 {
		t.Fatalf("unexpected empty store error: %v", err)
	}
}
