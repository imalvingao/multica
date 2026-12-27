package collabv1

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

const (
	peopleNameMaxRunes = 200
	peopleRoleMaxRunes = 200
)

// ---- request DTOs ----

// OrgCreateRequest creates a people organization in the target scope.
type OrgCreateRequest struct {
	Scope *Scope `json:"scope"`
	Name  string `json:"name"`
}

func (b *OrgCreateRequest) RequestScope() *Scope { return b.Scope }

// OrgPatchRequest updates the mutable fields of an organization.
type OrgPatchRequest struct {
	Name *string `json:"name"`
}

// OrgListQuery is the parsed query of GET /orgs.
type OrgListQuery struct {
	State string
}

// MemberCreateRequest adds a human user to an organization with a role.
type MemberCreateRequest struct {
	User    string `json:"user"`
	Role    string `json:"role"`
	Rank    *int   `json:"rank"`
	Primary *bool  `json:"primary"`
}

// MemberPatchRequest updates one membership row. When the user holds several
// roles, the existing role is selected with the ?role= query parameter.
type MemberPatchRequest struct {
	Role    *string `json:"role"`
	Rank    *int    `json:"rank"`
	Primary *bool   `json:"primary"`
}

// BindingCreateRequest binds a role at a scope to an organization.
type BindingCreateRequest struct {
	Scope *Scope `json:"scope"`
	Org   string `json:"org"`
	Role  string `json:"role"`
	Mode  string `json:"mode"`
}

func (b *BindingCreateRequest) RequestScope() *Scope { return b.Scope }

// BindingPatchRequest updates a binding's organization, role, or mode.
type BindingPatchRequest struct {
	Org  *string `json:"org"`
	Role *string `json:"role"`
	Mode *string `json:"mode"`
}

// BindingListQuery is the parsed query of GET /bindings.
type BindingListQuery struct {
	Role  string
	Org   string
	State string
}

// NominationPutRequest replaces the ordered nominee set for a requirement
// role. An omitted or null users field is rejected; an empty array revokes the
// set while retaining the nomination revision history.
type NominationPutRequest struct {
	Users *[]string `json:"users"`
}

// ResolveRequest resolves the humans assigned to a role for a requirement
// stage. Executors carries requirement/task explicit assignees and takes
// precedence over nominations and scope bindings. Executors are a preview
// only; execution paths must re-resolve from trusted stored data.
type ResolveRequest struct {
	Scope     *Scope   `json:"scope"`
	Req       string   `json:"req"`
	Stage     string   `json:"stage"`
	Role      string   `json:"role"`
	Executors []string `json:"executors"`
}

func (b *ResolveRequest) RequestScope() *Scope { return b.Scope }

// ---- response DTOs ----

// OrgView is the API view of a people organization.
type OrgView struct {
	ID        string `json:"id"`
	Scope     Scope  `json:"scope"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Rev       int64  `json:"rev"`
	CreatedBy string `json:"created_by"`
	UpdatedBy string `json:"updated_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// MemberView is the API view of an organization membership row.
type MemberView struct {
	ID        string `json:"id"`
	Org       string `json:"org"`
	User      string `json:"user"`
	Role      string `json:"role"`
	Rank      int    `json:"rank"`
	Primary   bool   `json:"primary"`
	Scope     Scope  `json:"scope"`
	Rev       int64  `json:"rev"`
	CreatedBy string `json:"created_by"`
	UpdatedBy string `json:"updated_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// BindingView is the API view of a role binding.
type BindingView struct {
	ID        string `json:"id"`
	Scope     Scope  `json:"scope"`
	Org       string `json:"org"`
	Role      string `json:"role"`
	Mode      string `json:"mode"`
	State     string `json:"state"`
	Rev       int64  `json:"rev"`
	CreatedBy string `json:"created_by"`
	UpdatedBy string `json:"updated_by"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// NominationSetView is the API view of a requirement-level nomination set.
type NominationSetView struct {
	Role  string   `json:"role"`
	Users []string `json:"users"`
	Rev   int64    `json:"rev"`
}

// ResolveView is the API view of a role resolution result.
type ResolveView struct {
	Users         []string `json:"users"`
	Source        string   `json:"source"`
	Mode          string   `json:"mode"`
	BlockedReason *string  `json:"blocked_reason"`
	PolicyRev     int64    `json:"policy_rev"`
	Exempt        bool     `json:"exempt"`
	AllowBasis    string   `json:"allow_basis"`
}

// ---- conversions & normalization ----

func contractScopeFromShared(s shared.Scope) Scope {
	out := Scope{
		Kind:     ScopeKind(s.Kind),
		TenantID: s.TenantID.String(),
	}
	if s.WorkspaceID != nil {
		out.WorkspaceID = s.WorkspaceID.String()
	}
	if s.ProjectID != nil {
		out.ProjectID = s.ProjectID.String()
	}
	return out
}

func sharedScopeFromContract(s Scope) (shared.Scope, *Error) {
	if err := s.Validate(); err != nil {
		return shared.Scope{}, err
	}
	tenantID, err := uuid.Parse(s.TenantID)
	if err != nil {
		return shared.Scope{}, ErrInvalidField("scope.tenant_id", "tenant_id must be a UUID")
	}
	workspaceID := (*uuid.UUID)(nil)
	if s.WorkspaceID != "" {
		parsed, err := uuid.Parse(s.WorkspaceID)
		if err != nil {
			return shared.Scope{}, ErrInvalidField("scope.workspace_id", "workspace_id must be a UUID")
		}
		workspaceID = &parsed
	}
	projectID := (*uuid.UUID)(nil)
	if s.ProjectID != "" {
		parsed, err := uuid.Parse(s.ProjectID)
		if err != nil {
			return shared.Scope{}, ErrInvalidField("scope.project_id", "project_id must be a UUID")
		}
		projectID = &parsed
	}
	switch s.Kind {
	case ScopeKindTenant:
		out, err := shared.TenantScope(tenantID)
		if err != nil {
			return shared.Scope{}, ErrInvalidField("scope", "invalid tenant scope")
		}
		return out, nil
	case ScopeKindWorkspace:
		out, err := shared.WorkspaceScope(tenantID, *workspaceID)
		if err != nil {
			return shared.Scope{}, ErrInvalidField("scope", "invalid workspace scope")
		}
		return out, nil
	case ScopeKindProject:
		out, err := shared.ProjectScope(tenantID, *workspaceID, *projectID)
		if err != nil {
			return shared.Scope{}, ErrInvalidField("scope", "invalid project scope")
		}
		return out, nil
	default:
		return shared.Scope{}, ErrInvalidField("scope.kind", "scope kind must be tenant, workspace or project")
	}
}

func parseUUIDField(field, raw string) (uuid.UUID, *Error) {
	if !validUUID(raw) {
		return uuid.Nil, ErrInvalidField(field, field+" must be a UUID")
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, ErrInvalidField(field, field+" must be a UUID")
	}
	return id, nil
}

func normalizeName(raw string) (string, *Error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > peopleNameMaxRunes {
		return "", ErrInvalidField("name", "name must be 1-200 characters")
	}
	return name, nil
}

func normalizeRole(raw string) (string, *Error) {
	role := strings.TrimSpace(raw)
	if role == "" || utf8.RuneCountInString(role) > peopleRoleMaxRunes {
		return "", ErrInvalidField("role", "role must be 1-200 characters")
	}
	return role, nil
}

func normalizeBindingMode(raw string, allowDefault bool) (string, *Error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		if allowDefault {
			return shared.BindingModeAll, nil
		}
		return "", ErrInvalidField("mode", "mode must be primary, all, any or sequential")
	}
	if !shared.ValidBindingMode(mode) {
		return "", ErrInvalidField("mode", "mode must be primary, all, any or sequential")
	}
	return mode, nil
}

func orgView(o shared.Org) OrgView {
	return OrgView{
		ID:        o.ID.String(),
		Scope:     contractScopeFromShared(shared.Scope{Kind: o.ScopeKind, TenantID: o.TenantID, WorkspaceID: o.WorkspaceID, ProjectID: o.ProjectID, ScopeKey: o.ScopeKey}),
		Name:      o.Name,
		State:     o.State,
		Rev:       o.Rev,
		CreatedBy: o.CreatedBy.String(),
		UpdatedBy: o.UpdatedBy.String(),
		CreatedAt: formatTime(o.CreatedAt),
		UpdatedAt: formatTime(o.UpdatedAt),
	}
}

func memberView(m shared.OrgMember, orgRev int64) MemberView {
	return MemberView{
		ID:        m.ID.String(),
		Org:       m.OrgID.String(),
		User:      m.UserID.String(),
		Role:      m.Role,
		Rank:      m.Rank,
		Primary:   m.IsPrimary,
		Scope:     contractScopeFromShared(shared.Scope{Kind: m.ScopeKind, TenantID: m.TenantID, WorkspaceID: m.WorkspaceID, ProjectID: m.ProjectID, ScopeKey: m.ScopeKey}),
		Rev:       orgRev,
		CreatedBy: m.CreatedBy.String(),
		UpdatedBy: m.UpdatedBy.String(),
		CreatedAt: formatTime(m.CreatedAt),
		UpdatedAt: formatTime(m.UpdatedAt),
	}
}

func bindingView(b shared.Binding) BindingView {
	return BindingView{
		ID:        b.ID.String(),
		Scope:     contractScopeFromShared(shared.Scope{Kind: b.ScopeKind, TenantID: b.TenantID, WorkspaceID: b.WorkspaceID, ProjectID: b.ProjectID, ScopeKey: b.ScopeKey}),
		Org:       b.OrgID.String(),
		Role:      b.Role,
		Mode:      b.Mode,
		State:     b.State,
		Rev:       b.Rev,
		CreatedBy: b.CreatedBy.String(),
		UpdatedBy: b.UpdatedBy.String(),
		CreatedAt: formatTime(b.CreatedAt),
		UpdatedAt: formatTime(b.UpdatedAt),
	}
}
