package shared

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func mustUUID(t *testing.T, raw string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(raw)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", raw, err)
	}
	return id
}

func TestNewScopeBuildsValidScopes(t *testing.T) {
	tenant := mustUUID(t, "11111111-1111-4111-8111-111111111111")
	workspace := mustUUID(t, "22222222-2222-4222-8222-222222222222")
	project := mustUUID(t, "33333333-3333-4333-8333-333333333333")

	tenantScope, err := TenantScope(tenant)
	if err != nil {
		t.Fatalf("TenantScope() error = %v", err)
	}
	if tenantScope.Kind != ScopeTenant || tenantScope.ScopeKey != tenant || tenantScope.WorkspaceID != nil || tenantScope.ProjectID != nil {
		t.Errorf("unexpected tenant scope: %+v", tenantScope)
	}

	workspaceScope, err := WorkspaceScope(tenant, workspace)
	if err != nil {
		t.Fatalf("WorkspaceScope() error = %v", err)
	}
	if workspaceScope.Kind != ScopeWorkspace || workspaceScope.ScopeKey != workspace || workspaceScope.WorkspaceID == nil || *workspaceScope.WorkspaceID != workspace || workspaceScope.ProjectID != nil {
		t.Errorf("unexpected workspace scope: %+v", workspaceScope)
	}

	projectScope, err := ProjectScope(tenant, workspace, project)
	if err != nil {
		t.Fatalf("ProjectScope() error = %v", err)
	}
	if projectScope.Kind != ScopeProject || projectScope.ScopeKey != project || projectScope.WorkspaceID == nil || *projectScope.WorkspaceID != workspace || projectScope.ProjectID == nil || *projectScope.ProjectID != project {
		t.Errorf("unexpected project scope: %+v", projectScope)
	}

	// NewScope copies pointer inputs so later caller mutation cannot change the
	// normalized scope.
	wsCopy := workspace
	prjCopy := project
	scope, err := NewScope(ScopeProject, tenant, &wsCopy, &prjCopy)
	if err != nil {
		t.Fatalf("NewScope() error = %v", err)
	}
	wsCopy = uuid.New()
	prjCopy = uuid.New()
	if *scope.WorkspaceID != workspace || *scope.ProjectID != project {
		t.Error("NewScope must copy workspace/project IDs")
	}
	if err := scope.Validate(); err != nil {
		t.Errorf("Validate() after input mutation = %v", err)
	}

	// Passing pointers into the constructors does not leak aliasing.
	wsInput := workspace
	direct, err := NewScope(ScopeWorkspace, tenant, &wsInput, nil)
	if err != nil {
		t.Fatalf("NewScope() error = %v", err)
	}
	wsInput = uuid.New()
	if *direct.WorkspaceID != workspace {
		t.Error("NewScope must copy workspace pointer")
	}
}

func TestScopeValidateRejectsInvalidShapes(t *testing.T) {
	tenant := uuid.New()
	workspace := uuid.New()
	project := uuid.New()
	nilID := uuid.Nil
	other := uuid.New()

	tests := []struct {
		name string
		kind ScopeKind
		ws   *uuid.UUID
		prj  *uuid.UUID
		key  uuid.UUID
	}{
		{"unknown kind", ScopeKind("global"), nil, nil, tenant},
		{"empty kind", ScopeKind(""), nil, nil, tenant},
		{"tenant with workspace", ScopeTenant, &workspace, nil, tenant},
		{"tenant with project", ScopeTenant, nil, &project, tenant},
		{"tenant with both", ScopeTenant, &workspace, &project, tenant},
		{"workspace without workspace", ScopeWorkspace, nil, nil, workspace},
		{"workspace with project", ScopeWorkspace, &workspace, &project, workspace},
		{"project without workspace", ScopeProject, nil, &project, project},
		{"project without project", ScopeProject, &workspace, nil, workspace},
		{"tenant key is workspace", ScopeTenant, nil, nil, workspace},
		{"workspace key is tenant", ScopeWorkspace, &workspace, nil, tenant},
		{"project key is workspace", ScopeProject, &workspace, &project, workspace},
		{"nil key", ScopeTenant, nil, nil, uuid.Nil},
		{"nil workspace pointer", ScopeWorkspace, &nilID, nil, workspace},
		{"nil project pointer", ScopeProject, &workspace, &nilID, project},
		{"other key", ScopeProject, &workspace, &project, other},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scope := Scope{
				Kind:        tt.kind,
				TenantID:    tenant,
				WorkspaceID: tt.ws,
				ProjectID:   tt.prj,
				ScopeKey:    tt.key,
			}
			if err := scope.Validate(); !errors.Is(err, ErrInvalidScope) {
				t.Errorf("Validate() error = %v, want ErrInvalidScope", err)
			}
		})
	}

	// Nil tenant cannot be used through the constructors either.
	if _, err := NewScope(ScopeTenant, uuid.Nil, nil, nil); !errors.Is(err, ErrInvalidScope) {
		t.Errorf("NewScope(nil tenant) error = %v, want ErrInvalidScope", err)
	}
	if _, err := NewScope(ScopeWorkspace, tenant, &workspace, &project); !errors.Is(err, ErrInvalidScope) {
		t.Errorf("NewScope(workspace with project) error = %v, want ErrInvalidScope", err)
	}
}

func TestScopeEqual(t *testing.T) {
	tenant := uuid.New()
	workspace := uuid.New()
	project := uuid.New()

	base, _ := ProjectScope(tenant, workspace, project)
	same, _ := ProjectScope(tenant, workspace, project)
	if !base.Equal(same) {
		t.Error("identical project scopes must be equal")
	}
	differentProject, _ := ProjectScope(tenant, workspace, uuid.New())
	if base.Equal(differentProject) {
		t.Error("different project IDs must not be equal")
	}
	workspaceScope, _ := WorkspaceScope(tenant, workspace)
	if base.Equal(workspaceScope) {
		t.Error("project and workspace scopes must not be equal")
	}
	tenantScope, _ := TenantScope(tenant)
	if tenantScope.Equal(workspaceScope) {
		t.Error("tenant and workspace scopes must not be equal")
	}
}

func TestScopeContainsTruthTable(t *testing.T) {
	tenantA := uuid.New()
	tenantB := uuid.New()
	workspaceA1 := uuid.New()
	workspaceA2 := uuid.New()
	projectA1 := uuid.New()
	projectA2 := uuid.New()

	tenantScopeA, _ := TenantScope(tenantA)
	workspaceScopeA1, _ := WorkspaceScope(tenantA, workspaceA1)
	workspaceScopeA2, _ := WorkspaceScope(tenantA, workspaceA2)
	projectScopeA1, _ := ProjectScope(tenantA, workspaceA1, projectA1)
	projectScopeA2, _ := ProjectScope(tenantA, workspaceA1, projectA2)
	projectScopeOtherWS, _ := ProjectScope(tenantA, workspaceA2, projectA1)
	tenantScopeB, _ := TenantScope(tenantB)
	workspaceScopeB, _ := WorkspaceScope(tenantB, workspaceA1)
	projectScopeB, _ := ProjectScope(tenantB, workspaceA1, projectA1)

	tests := []struct {
		name  string
		outer Scope
		inner Scope
		want  bool
	}{
		{"tenant contains self", tenantScopeA, tenantScopeA, true},
		{"tenant contains workspace", tenantScopeA, workspaceScopeA1, true},
		{"tenant contains project", tenantScopeA, projectScopeA1, true},
		{"tenant does not contain other tenant", tenantScopeA, tenantScopeB, false},
		{"tenant does not contain other tenant project", tenantScopeA, projectScopeB, false},
		{"workspace contains self", workspaceScopeA1, workspaceScopeA1, true},
		{"workspace contains project", workspaceScopeA1, projectScopeA1, true},
		{"workspace contains sibling project", workspaceScopeA1, projectScopeA2, true},
		{"workspace does not contain tenant", workspaceScopeA1, tenantScopeA, false},
		{"workspace does not contain other workspace", workspaceScopeA1, workspaceScopeA2, false},
		{"workspace does not contain other workspace project", workspaceScopeA1, projectScopeOtherWS, false},
		{"workspace does not contain other tenant workspace with same id", workspaceScopeA1, workspaceScopeB, false},
		{"project contains self", projectScopeA1, projectScopeA1, true},
		{"project does not contain sibling project", projectScopeA1, projectScopeA2, false},
		{"project does not contain workspace", projectScopeA1, workspaceScopeA1, false},
		{"project does not contain tenant", projectScopeA1, tenantScopeA, false},
		{"invalid outer contains nothing", Scope{}, tenantScopeA, false},
		{"invalid inner is not contained", tenantScopeA, Scope{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.outer.Contains(tt.inner); got != tt.want {
				t.Errorf("Contains() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewRecordMeta(t *testing.T) {
	tenant := uuid.New()
	workspace := uuid.New()
	project := uuid.New()
	actor := uuid.New()
	scope, err := ProjectScope(tenant, workspace, project)
	if err != nil {
		t.Fatalf("ProjectScope() error = %v", err)
	}
	meta, err := NewRecordMeta(tenant, scope, actor, timeZero())
	if err != nil {
		t.Fatalf("NewRecordMeta() error = %v", err)
	}
	if meta.ID == uuid.Nil {
		t.Error("ID must be allocated")
	}
	if meta.TenantID != tenant || meta.ScopeKind != ScopeProject || meta.ScopeKey != project {
		t.Errorf("scope fields not populated: %+v", meta)
	}
	if meta.WorkspaceID == nil || *meta.WorkspaceID != workspace || meta.ProjectID == nil || *meta.ProjectID != project {
		t.Errorf("workspace/project IDs not populated: %+v", meta)
	}
	if meta.Rev != 1 || meta.CreatedBy != actor || meta.UpdatedBy != actor {
		t.Errorf("version/actor fields not initialized: %+v", meta)
	}
	if !meta.CreatedAt.Equal(meta.UpdatedAt) {
		t.Error("created_at and updated_at must match on creation")
	}
	if err := meta.Validate(); err != nil {
		t.Errorf("Validate() = %v", err)
	}
	rebuilt, err := meta.Scope()
	if err != nil {
		t.Fatalf("Scope() error = %v", err)
	}
	if !rebuilt.Equal(scope) {
		t.Errorf("Scope() = %+v, want %+v", rebuilt, scope)
	}

	// A workspace scope leaves project_id unset.
	wsScope, _ := WorkspaceScope(tenant, workspace)
	wsMeta, err := NewRecordMeta(tenant, wsScope, actor, timeZero())
	if err != nil {
		t.Fatalf("NewRecordMeta(workspace) error = %v", err)
	}
	if wsMeta.WorkspaceID == nil || *wsMeta.WorkspaceID != workspace || wsMeta.ProjectID != nil {
		t.Errorf("workspace meta shape wrong: %+v", wsMeta)
	}

	// Tenant mismatch is rejected.
	if _, err := NewRecordMeta(uuid.New(), scope, actor, timeZero()); !errors.Is(err, ErrInvalidScope) {
		t.Errorf("tenant mismatch error = %v, want ErrInvalidScope", err)
	}
	// Nil actor is rejected.
	if _, err := NewRecordMeta(tenant, scope, uuid.Nil, timeZero()); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil actor error = %v, want ErrInvalidRecord", err)
	}
	// Zero time falls back to now; use a non-zero path above and validate the
	// zero-time fallback is usable.
	if zeroMeta, err := NewRecordMeta(tenant, scope, actor, timeZero()); err != nil || zeroMeta.CreatedAt.IsZero() {
		t.Errorf("zero-time fallback error = %v, meta = %+v", err, zeroMeta)
	}
}

func TestRecordMetaValidate(t *testing.T) {
	tenant := uuid.New()
	workspace := uuid.New()
	actor := uuid.New()
	scope, _ := WorkspaceScope(tenant, workspace)
	base, err := NewRecordMeta(tenant, scope, actor, timeZero())
	if err != nil {
		t.Fatalf("NewRecordMeta() error = %v", err)
	}

	invalidID := base
	invalidID.ID = uuid.Nil
	if err := invalidID.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil ID error = %v, want ErrInvalidRecord", err)
	}

	wrongKey := base
	wrongKey.ScopeKey = uuid.New()
	if err := wrongKey.Validate(); !errors.Is(err, ErrInvalidScope) {
		t.Errorf("scope key mismatch error = %v, want ErrInvalidScope", err)
	}

	zeroRev := base
	zeroRev.Rev = 0
	if err := zeroRev.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("zero rev error = %v, want ErrInvalidRecord", err)
	}

	nilActor := base
	nilActor.CreatedBy = uuid.Nil
	if err := nilActor.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil created_by error = %v, want ErrInvalidRecord", err)
	}

	nilUpdatedBy := base
	nilUpdatedBy.UpdatedBy = uuid.Nil
	if err := nilUpdatedBy.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("nil updated_by error = %v, want ErrInvalidRecord", err)
	}

	zeroTime := base
	zeroTime.CreatedAt = timeZero()
	if err := zeroTime.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("zero created_at error = %v, want ErrInvalidRecord", err)
	}

	backwards := base
	backwards.UpdatedAt = backwards.CreatedAt.Add(-timeSecond)
	if err := backwards.Validate(); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("updated_at before created_at error = %v, want ErrInvalidRecord", err)
	}

	// Scope reconstruction validates tenant scope shape as well.
	tenantMeta, _ := NewRecordMeta(tenant, mustTenantScope(t, tenant), actor, timeZero())
	if _, err := tenantMeta.Scope(); err != nil {
		t.Errorf("tenant Scope() error = %v", err)
	}
	badTenantMeta := tenantMeta
	badTenantMeta.WorkspaceID = &workspace
	if _, err := badTenantMeta.Scope(); !errors.Is(err, ErrInvalidScope) {
		t.Errorf("tenant meta with workspace error = %v, want ErrInvalidScope", err)
	}
}
