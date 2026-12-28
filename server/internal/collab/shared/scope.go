package shared

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrInvalidScope marks scope validation failures. Callers can use errors.Is
// to map them to a 400-class response while logging the detail.
var ErrInvalidScope = errors.New("invalid collab scope")

// ScopeKind is the tenant/workspace/project layer a collab object belongs to.
type ScopeKind string

const (
	ScopeTenant    ScopeKind = "tenant"
	ScopeWorkspace ScopeKind = "workspace"
	ScopeProject   ScopeKind = "project"
)

// Scope is the normalized tenant/workspace/project address of an object.
// ScopeKey always holds the finest-grained ID: tenant_id for tenant scope,
// workspace_id for workspace scope and project_id for project scope.
type Scope struct {
	Kind        ScopeKind
	TenantID    uuid.UUID
	WorkspaceID *uuid.UUID
	ProjectID   *uuid.UUID
	ScopeKey    uuid.UUID
}

// NewScope validates the scope shape and fills ScopeKey.
func NewScope(kind ScopeKind, tenantID uuid.UUID, workspaceID, projectID *uuid.UUID) (Scope, error) {
	scope := Scope{
		Kind:     kind,
		TenantID: tenantID,
	}
	if workspaceID != nil {
		value := *workspaceID
		scope.WorkspaceID = &value
	}
	if projectID != nil {
		value := *projectID
		scope.ProjectID = &value
	}
	scope.ScopeKey = scope.computedKey()
	if err := scope.Validate(); err != nil {
		return Scope{}, err
	}
	return scope, nil
}

// TenantScope builds a tenant-level scope.
func TenantScope(tenantID uuid.UUID) (Scope, error) {
	return NewScope(ScopeTenant, tenantID, nil, nil)
}

// WorkspaceScope builds a workspace-level scope.
func WorkspaceScope(tenantID, workspaceID uuid.UUID) (Scope, error) {
	return NewScope(ScopeWorkspace, tenantID, &workspaceID, nil)
}

// ProjectScope builds a project-level scope. A project must always belong to a
// workspace.
func ProjectScope(tenantID, workspaceID, projectID uuid.UUID) (Scope, error) {
	return NewScope(ScopeProject, tenantID, &workspaceID, &projectID)
}

func (s Scope) computedKey() uuid.UUID {
	switch s.Kind {
	case ScopeTenant:
		return s.TenantID
	case ScopeWorkspace:
		if s.WorkspaceID != nil {
			return *s.WorkspaceID
		}
	case ScopeProject:
		if s.ProjectID != nil {
			return *s.ProjectID
		}
	}
	return uuid.Nil
}

// Validate checks the exact shape required by the database scope CHECK:
// tenant has neither workspace nor project; workspace has only workspace;
// project has both workspace and project; ScopeKey equals the finest ID.
func (s Scope) Validate() error {
	if s.TenantID == uuid.Nil {
		return fmt.Errorf("%w: tenant_id is required", ErrInvalidScope)
	}
	if s.WorkspaceID != nil && *s.WorkspaceID == uuid.Nil {
		return fmt.Errorf("%w: workspace_id must not be nil UUID", ErrInvalidScope)
	}
	if s.ProjectID != nil && *s.ProjectID == uuid.Nil {
		return fmt.Errorf("%w: project_id must not be nil UUID", ErrInvalidScope)
	}
	switch s.Kind {
	case ScopeTenant:
		if s.WorkspaceID != nil || s.ProjectID != nil {
			return fmt.Errorf("%w: tenant scope must not carry workspace_id or project_id", ErrInvalidScope)
		}
	case ScopeWorkspace:
		if s.WorkspaceID == nil || s.ProjectID != nil {
			return fmt.Errorf("%w: workspace scope requires workspace_id and forbids project_id", ErrInvalidScope)
		}
	case ScopeProject:
		if s.WorkspaceID == nil || s.ProjectID == nil {
			return fmt.Errorf("%w: project scope requires workspace_id and project_id", ErrInvalidScope)
		}
	default:
		return fmt.Errorf("%w: unknown scope_kind %q", ErrInvalidScope, s.Kind)
	}
	if s.ScopeKey == uuid.Nil || s.ScopeKey != s.computedKey() {
		return fmt.Errorf("%w: scope_key must equal the finest scope ID", ErrInvalidScope)
	}
	return nil
}

// Equal reports whether two valid scopes address the same layer and IDs.
func (s Scope) Equal(other Scope) bool {
	if s.Kind != other.Kind || s.TenantID != other.TenantID || s.ScopeKey != other.ScopeKey {
		return false
	}
	return uuidPtrEqual(s.WorkspaceID, other.WorkspaceID) && uuidPtrEqual(s.ProjectID, other.ProjectID)
}

// Contains reports whether other lies inside s. Tenant contains any scope in
// the same tenant; workspace contains itself and projects in that workspace;
// project contains only itself. Cross-tenant and cross-workspace containment
// is always false.
func (s Scope) Contains(other Scope) bool {
	if s.Validate() != nil || other.Validate() != nil {
		return false
	}
	if s.TenantID != other.TenantID {
		return false
	}
	switch s.Kind {
	case ScopeTenant:
		return true
	case ScopeWorkspace:
		if other.Kind == ScopeTenant {
			return false
		}
		return s.WorkspaceID != nil && other.WorkspaceID != nil && *s.WorkspaceID == *other.WorkspaceID
	case ScopeProject:
		return other.Kind == ScopeProject &&
			s.WorkspaceID != nil && other.WorkspaceID != nil && *s.WorkspaceID == *other.WorkspaceID &&
			s.ProjectID != nil && other.ProjectID != nil && *s.ProjectID == *other.ProjectID
	default:
		return false
	}
}

func uuidPtrEqual(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
