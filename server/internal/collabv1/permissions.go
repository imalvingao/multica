package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/authz"
)

// Permission is the stable operation key checked by the backend. Each key maps
// one-to-one to an operation in permission catalog v0.1. Resource keys follow
// resource.read/create/update/archive; named action keys cover lifecycle actions that are not plain CRUD.
type Permission string

const (
	PermTemplateRead    Permission = "template.read"
	PermTemplateCreate  Permission = "template.create"
	PermTemplateUpdate  Permission = "template.update"
	PermTemplateArchive Permission = "template.archive"

	PermRequirementRead       Permission = "requirement.read"
	PermRequirementCreate     Permission = "requirement.create"
	PermRequirementUpdate     Permission = "requirement.update"
	PermRequirementArchive    Permission = "requirement.archive"
	PermRequirementTransition Permission = "requirement.transition"

	PermNoteRead    Permission = "note.read"
	PermNoteCreate  Permission = "note.create"
	PermNoteUpdate  Permission = "note.update"
	PermNoteArchive Permission = "note.archive"

	PermAttachmentRead   Permission = "attachment.read"
	PermAttachmentCreate Permission = "attachment.create"

	PermReviewRead   Permission = "review.read"
	PermReviewCreate Permission = "review.create"

	PermBaselineRead    Permission = "baseline.read"
	PermBaselineCreate  Permission = "baseline.create"
	PermBaselineConfirm Permission = "baseline.confirm"

	PermChangeRead    Permission = "change.read"
	PermChangeCreate  Permission = "change.create"
	PermChangeUpdate  Permission = "change.update"
	PermChangeArchive Permission = "change.archive"
	PermChangeDecide  Permission = "change.decide"

	PermOrgRead         Permission = "org.read"
	PermOrgCreate       Permission = "org.create"
	PermOrgUpdate       Permission = "org.update"
	PermOrgArchive      Permission = "org.archive"
	PermOrgMemberManage Permission = "org.member_manage"

	PermBindingRead    Permission = "binding.read"
	PermBindingCreate  Permission = "binding.create"
	PermBindingUpdate  Permission = "binding.update"
	PermBindingArchive Permission = "binding.archive"

	PermPolicyRead   Permission = "policy.read"
	PermPolicyManage Permission = "policy.manage"

	PermIterationRead        Permission = "iteration.read"
	PermIterationCreate      Permission = "iteration.create"
	PermIterationUpdate      Permission = "iteration.update"
	PermIterationArchive     Permission = "iteration.archive"
	PermIterationReopen      Permission = "iteration.reopen"
	PermIterationScopeChange Permission = "iteration.scope_change"

	PermReleaseRead        Permission = "release.read"
	PermReleaseCreate      Permission = "release.create"
	PermReleaseUpdate      Permission = "release.update"
	PermReleaseArchive     Permission = "release.archive"
	PermReleaseMerge       Permission = "release.merge"
	PermReleaseScopeChange Permission = "release.scope_change"

	PermSyncRead  Permission = "sync.read"
	PermSyncRetry Permission = "sync.retry"

	PermEpicRead    Permission = "epic.read"
	PermEpicCreate  Permission = "epic.create"
	PermEpicUpdate  Permission = "epic.update"
	PermEpicArchive Permission = "epic.archive"

	PermSolutionRead    Permission = "solution.read"
	PermSolutionCreate  Permission = "solution.create"
	PermSolutionUpdate  Permission = "solution.update"
	PermSolutionArchive Permission = "solution.archive"

	PermStoryRead     Permission = "story.read"
	PermStoryCreate   Permission = "story.create"
	PermStoryUpdate   Permission = "story.update"
	PermStoryArchive  Permission = "story.archive"
	PermStoryDispatch Permission = "story.dispatch"

	PermHandoverRead   Permission = "handover.read"
	PermHandoverCreate Permission = "handover.create"
	PermHandoverDecide Permission = "handover.decide"

	PermGateRead   Permission = "gate.read"
	PermGateCreate Permission = "gate.create"
	PermGateVote   Permission = "gate.vote"

	PermAcceptanceRead        Permission = "acceptance.read"
	PermAcceptanceCreate      Permission = "acceptance.create"
	PermAcceptanceDecide      Permission = "acceptance.decide"
	PermAcceptanceUserConfirm Permission = "acceptance.user_confirm"

	PermEventRead   Permission = "event.read"
	PermContextRead Permission = "context.read"
	PermNoticeRead  Permission = "notice.read"

	PermAuditRead   Permission = "audit.read"
	PermAuditExport Permission = "audit.export"
)

// PermissionSpec documents one permission key. Key, Resource and Operation
// form a one-to-one mapping; Covers paraphrases the operation in product terms.
type PermissionSpec struct {
	Key         Permission `json:"key"`
	Resource    string     `json:"resource"`
	Operation   string     `json:"operation"`
	HumanOnly   bool       `json:"human_only"`
	Covers      string     `json:"covers"`
	DefaultRole string     `json:"default_role"` // admin | member | guest
}

func spec(key Permission, humanOnly bool, member, guest bool, covers string) PermissionSpec {
	resource, operation, _ := strings.Cut(string(key), ".")
	role := "admin"
	if member {
		role = "member"
	}
	if guest {
		role = "guest"
	}
	return PermissionSpec{
		Key:         key,
		Resource:    resource,
		Operation:   operation,
		HumanOnly:   humanOnly,
		Covers:      covers,
		DefaultRole: role,
	}
}

// PermissionCatalog is the authoritative permission key catalog for contract
// v0.1. Every backend operation must check exactly one key from this list.
var PermissionCatalog = []PermissionSpec{
	spec(PermTemplateRead, false, true, true, "View requirement types and workflow templates (field templates, stage gate config, acceptance config)"),
	spec(PermTemplateCreate, false, false, false, "Configure requirement types and workflow templates (create)"),
	spec(PermTemplateUpdate, false, false, false, "Configure requirement types and workflow templates (stage gates, acceptance stages, custom fields)"),
	spec(PermTemplateArchive, false, false, false, "Configure requirement types and workflow templates (archive)"),

	spec(PermRequirementRead, false, true, true, "View requirements (list, detail, linked attachments)"),
	spec(PermRequirementCreate, false, true, false, "Create requirements"),
	spec(PermRequirementUpdate, false, true, false, "Edit requirements"),
	spec(PermRequirementArchive, false, false, false, "Archive requirements (no hard delete)"),
	spec(PermRequirementTransition, false, true, false, "Transition requirement state"),

	spec(PermNoteRead, false, true, true, "View requirement comments/notes"),
	spec(PermNoteCreate, false, true, false, "Create requirement comments/notes"),
	spec(PermNoteUpdate, false, true, false, "Edit requirement comments/notes"),
	spec(PermNoteArchive, false, false, false, "Archive requirement comments/notes"),

	spec(PermAttachmentRead, false, true, true, "View and download attachments (list and detail checks)"),
	spec(PermAttachmentCreate, false, true, false, "Upload attachments (max 50 MB, SVG rejected)"),

	spec(PermReviewRead, false, true, true, "View requirement reviews"),
	spec(PermReviewCreate, false, true, false, "Submit requirement reviews"),

	spec(PermBaselineRead, false, true, true, "View baselines"),
	spec(PermBaselineCreate, false, true, false, "Generate baseline drafts"),
	spec(PermBaselineConfirm, true, true, false, "Confirm baselines (human only)"),

	spec(PermChangeRead, false, true, true, "View change requests"),
	spec(PermChangeCreate, false, true, false, "Create change requests"),
	spec(PermChangeUpdate, false, true, false, "Edit change requests"),
	spec(PermChangeArchive, false, false, false, "Archive change requests"),
	spec(PermChangeDecide, true, true, false, "Decide change requests (approve or reject)"),

	spec(PermOrgRead, false, true, false, "View organizations"),
	spec(PermOrgCreate, false, false, false, "Manage organizations (create)"),
	spec(PermOrgUpdate, false, false, false, "Manage organizations (update)"),
	spec(PermOrgArchive, false, false, false, "Manage organizations (archive)"),
	spec(PermOrgMemberManage, false, false, false, "Manage organization memberships"),

	spec(PermBindingRead, false, true, false, "View bindings and resolve role assignees"),
	spec(PermBindingCreate, false, false, false, "Manage bindings (create)"),
	spec(PermBindingUpdate, false, false, false, "Manage bindings (update)"),
	spec(PermBindingArchive, false, false, false, "Manage bindings (archive)"),

	spec(PermPolicyRead, false, false, false, "View authorization policies"),
	spec(PermPolicyManage, false, false, false, "Manage authorization policies (scope admin)"),

	spec(PermIterationRead, false, true, true, "View iterations"),
	spec(PermIterationCreate, false, false, false, "Create iterations (default: scope admin or project lead)"),
	spec(PermIterationUpdate, false, true, false, "Edit iteration fields and perform non-terminal transition state changes"),
	spec(PermIterationArchive, false, false, false, "Archive iterations"),
	spec(PermIterationReopen, false, false, false, "Reopen a completed or cancelled iteration (leaving a terminal state; replaces iteration.update, audited)"),
	spec(PermIterationScopeChange, false, false, false, "Change an iteration's scope before sync (secondary check on old and new scopes; locked after sync)"),

	spec(PermReleaseRead, false, true, true, "View releases"),
	spec(PermReleaseCreate, false, false, false, "Create releases (default: scope admin or project lead)"),
	spec(PermReleaseUpdate, false, true, false, "Edit release fields and transition release state"),
	spec(PermReleaseArchive, false, false, false, "Archive releases"),
	spec(PermReleaseMerge, false, true, false, "Record patch/temporary release merge-back to trunk"),
	spec(PermReleaseScopeChange, false, false, false, "Change a release's scope before sync (secondary check on old and new scopes; locked after sync)"),

	spec(PermSyncRead, false, true, false, "View sync status and records"),
	spec(PermSyncRetry, false, false, false, "Retry or resend sync events"),

	spec(PermEpicRead, false, true, true, "View epics"),
	spec(PermEpicCreate, false, true, false, "Create epics"),
	spec(PermEpicUpdate, false, true, false, "Edit epics"),
	spec(PermEpicArchive, false, false, false, "Archive epics"),

	spec(PermSolutionRead, false, true, true, "View solution versions"),
	spec(PermSolutionCreate, false, true, false, "Create solution versions"),
	spec(PermSolutionUpdate, false, true, false, "Edit solution versions and activate the current version"),
	spec(PermSolutionArchive, false, false, false, "Archive solution versions"),

	spec(PermStoryRead, false, true, true, "View stories"),
	spec(PermStoryCreate, false, true, false, "Create stories"),
	spec(PermStoryUpdate, false, true, false, "Edit stories and maintain links"),
	spec(PermStoryArchive, false, false, false, "Archive stories"),
	spec(PermStoryDispatch, false, true, false, "Dispatch stories (bind issues and runs)"),

	spec(PermHandoverRead, false, true, true, "View handovers"),
	spec(PermHandoverCreate, false, true, false, "Create handovers"),
	spec(PermHandoverDecide, false, true, false, "Decide handovers (accept, reject, revoke, remind)"),

	spec(PermGateRead, false, true, true, "View stage gate records"),
	spec(PermGateCreate, false, true, false, "Submit stage gate deliverables (agents may submit)"),
	spec(PermGateVote, true, true, false, "Vote on stage gates (human only)"),

	spec(PermAcceptanceRead, false, true, true, "View acceptance stages"),
	spec(PermAcceptanceCreate, false, true, false, "Create acceptance stages"),
	spec(PermAcceptanceDecide, true, true, false, "Decide acceptance stages (human only)"),
	spec(PermAcceptanceUserConfirm, true, true, false, "Record user final acceptance confirmation (human only, separate from internal completion)"),

	spec(PermEventRead, false, true, true, "View change history and process event timeline, and export"),
	spec(PermContextRead, false, true, true, "View task context and relation snapshots"),
	spec(PermNoticeRead, false, true, true, "View and mark in-app notices as read (own only)"),

	spec(PermAuditRead, false, false, false, "View audit log"),
	spec(PermAuditExport, false, false, false, "Export audit log"),
}

// DynamicPermissionBinding documents a catalog key that is checked in addition
// to, or instead of, an endpoint row's primary permission at runtime.
type DynamicPermissionBinding struct {
	Method  string
	Path    string
	Trigger string
}

// DynamicPermissionBindings lists keys that are not the primary Permission of
// any endpoint row. Every other catalog key is directly bound to at least one
// endpoint in EndpointCatalog.
var DynamicPermissionBindings = map[Permission]DynamicPermissionBinding{
	PermAcceptanceUserConfirm: {
		Method:  http.MethodPost,
		Path:    "/acceptances/{id}/decide",
		Trigger: "loaded acceptance has Subtype or Kind user_final; replaces acceptance.decide",
	},
	PermIterationReopen: {
		Method:  http.MethodPost,
		Path:    "/iterations/{id}/transition",
		Trigger: "source iteration state is completed or cancelled; replaces iteration.update",
	},
	PermIterationScopeChange: {
		Method:  http.MethodPatch,
		Path:    "/iterations/{id}",
		Trigger: "request changes the iteration scope; secondary check in addition to iteration.update",
	},
	PermReleaseScopeChange: {
		Method:  http.MethodPatch,
		Path:    "/releases/{id}",
		Trigger: "request changes the release scope; secondary check in addition to release.update",
	},
}

var (
	permissionByKey = func() map[Permission]PermissionSpec {
		m := make(map[Permission]PermissionSpec, len(PermissionCatalog))
		for _, s := range PermissionCatalog {
			m[s.Key] = s
		}
		return m
	}()
	memberDefaults = map[Permission]bool{}
	guestDefaults  = map[Permission]bool{}
)

func init() {
	for _, s := range PermissionCatalog {
		switch s.DefaultRole {
		case "member":
			memberDefaults[s.Key] = true
		case "guest":
			// "guest" is the widest default class: members inherit guest reads.
			guestDefaults[s.Key] = true
			memberDefaults[s.Key] = true
		}
	}
}

// LookupPermission returns the catalog entry for a key.
func LookupPermission(key Permission) (PermissionSpec, bool) {
	s, ok := permissionByKey[key]
	return s, ok
}

// ReadPermissionFor maps an action key back to the permission that guards
// reading the same resource. It is used to decide whether a denied object
// action may reveal the object's existence (403) or must hide it (404).
func ReadPermissionFor(key Permission) Permission {
	s, ok := permissionByKey[key]
	if !ok {
		return ""
	}
	if s.Operation == "read" {
		return key
	}
	read := Permission(s.Resource + ".read")
	if _, ok := permissionByKey[read]; ok {
		return read
	}
	switch key {
	case PermAcceptanceUserConfirm, PermAcceptanceDecide:
		return PermAcceptanceRead
	case PermGateVote:
		return PermGateRead
	case PermRequirementTransition:
		return PermRequirementRead
	case PermBaselineConfirm:
		return PermBaselineRead
	case PermChangeDecide:
		return PermChangeRead
	case PermHandoverDecide:
		return PermHandoverRead
	case PermStoryDispatch:
		return PermStoryRead
	case PermReleaseMerge:
		return PermReleaseRead
	case PermSyncRetry:
		return PermSyncRead
	case PermPolicyManage:
		return PermPolicyRead
	case PermAuditExport:
		return PermAuditRead
	case PermOrgMemberManage:
		return PermOrgRead
	}
	return ""
}

// ---- policy store ----

// SubjectKind names what a policy rule applies to.
type SubjectKind string

const (
	SubjectRole      SubjectKind = "role"
	SubjectUser      SubjectKind = "user"
	SubjectAgent     SubjectKind = "agent"
	SubjectWorkspace SubjectKind = "workspace"
)

// Effect is allow or deny. Deny always wins.
type Effect string

const (
	EffectAllow Effect = "allow"
	EffectDeny  Effect = "deny"
)

// Policy is one explicit grant or revocation on a scope.
type Policy struct {
	ID          string      `json:"id"`
	TenantID    string      `json:"tenant_id"`
	Scope       Scope       `json:"scope"`
	Action      Permission  `json:"action"`
	SubjectKind SubjectKind `json:"subject_kind"`
	SubjectID   string      `json:"subject_id"`
	Effect      Effect      `json:"effect"`
	Rev         int64       `json:"rev"`
	CreatedBy   string      `json:"-"`
	UpdatedBy   string      `json:"-"`
	CreatedAt   time.Time   `json:"-"`
	UpdatedAt   time.Time   `json:"-"`
}

// PolicyStore lists explicit policies for a tenant. Implementations for the
// durable collab schema arrive with the policy management slice; the shared
// foundation ships an in-memory implementation for tests and the contract
// skeleton.
type PolicyStore interface {
	ListByTenant(ctx context.Context, tenantID string) ([]Policy, error)
}

// MemoryPolicyStore is a concurrency-safe in-memory PolicyStore.
type MemoryPolicyStore struct {
	mu       sync.RWMutex
	policies []Policy
}

func NewMemoryPolicyStore(policies ...Policy) *MemoryPolicyStore {
	s := &MemoryPolicyStore{}
	for _, p := range policies {
		s.Add(p)
	}
	return s
}

func (s *MemoryPolicyStore) Add(policy Policy) {
	if policy.Scope.TenantID == "" {
		policy.Scope.TenantID = policy.TenantID
	}
	if policy.TenantID == "" {
		policy.TenantID = policy.Scope.TenantID
	}
	if policy.ID == "" {
		policy.ID = "policy-" + strings.TrimSpace(string(policy.SubjectKind)+":"+policy.SubjectID)
	}
	s.mu.Lock()
	s.policies = append(s.policies, policy)
	s.mu.Unlock()
}

// Replace swaps all stored policies atomically, used by tests and full reloads.
func (s *MemoryPolicyStore) Replace(policies []Policy) {
	cp := make([]Policy, len(policies))
	copy(cp, policies)
	s.mu.Lock()
	s.policies = cp
	s.mu.Unlock()
}

// ReplaceTenant swaps the policies of one tenant without affecting other
// tenants, matching tenant-scoped policy administration.
func (s *MemoryPolicyStore) ReplaceTenant(tenantID string, policies []Policy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]Policy, 0, len(s.policies)+len(policies))
	for _, p := range s.policies {
		if p.TenantID != tenantID {
			kept = append(kept, p)
		}
	}
	for _, p := range policies {
		if p.TenantID == "" {
			p.TenantID = tenantID
		}
		if p.Scope.TenantID == "" {
			p.Scope.TenantID = tenantID
		}
		kept = append(kept, p)
	}
	s.policies = kept
}

func (s *MemoryPolicyStore) ListByTenant(_ context.Context, tenantID string) ([]Policy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Policy, 0, len(s.policies))
	for _, p := range s.policies {
		if p.TenantID == tenantID {
			out = append(out, p)
		}
	}
	return out, nil
}

// ---- authorizer ----

// ResourceMeta is what an object route loader returns about the target
// resource. Scope drives authorization and If-Match compares Rev. Loaders must
// load by ID globally and must not pre-filter by caller visibility; object
// visibility, scope coverage, and audit are decided by the Authorizer.
type ResourceMeta struct {
	ID             string
	Kind           string
	Subtype        string
	Scope          Scope
	State          string
	Rev            int64
	AllowedActions []string
	// Synced reports whether the master record has already been synchronized
	// to the execution side. Scope changes are locked once Synced is true.
	Synced bool
	// RelatedScopes lists the scopes of associated edges that a scope change
	// must continue to cover. Loaders provide these for iteration and release
	// master records; the guard passes them to AuthorizeScopeChange.
	RelatedScopes []Scope
}

// Access is the caller's authorization view of a scope, aligned with the
// authz decision kernel types.
type Access struct {
	Tenant    authz.TenantScope
	Workspace authz.WorkspaceScope
	Project   *authz.ProjectScope
	Agent     *authz.AgentScope
}

// Authorizer is the single authorization entry point (ScopePort). It combines
// tenant membership, workspace/project visibility, agent delegation scope and
// operation permission; deny wins and no matching grant denies.
type Authorizer struct {
	Directory    Directory
	Policies     PolicyStore
	Audit        AuditSink
	TenantModeOn bool // when false, the new collab domain is closed
	Now          func() time.Time
}

func (a *Authorizer) tenantModeEnabled() bool {
	if a == nil {
		return false
	}
	return a.TenantModeOn
}

// AuthorizeScope authorizes a collection-level operation or a create in scope.
func (a *Authorizer) AuthorizeScope(ctx context.Context, id Identity, perm Permission, scope Scope) (Access, *Error) {
	return a.authorizeScope(ctx, id, perm, scope)
}

// SyncPermissions is the authenticated caller's effective sync decision
// snapshot for the exact request scope, returned as GET /sync metadata.
type SyncPermissions struct {
	Read  bool `json:"sync.read"`
	Retry bool `json:"sync.retry"`
}

// EffectiveScopePermission reports whether the authorizer would allow perm
// for id on scope right now, applying the same decision order as
// AuthorizeScope: scope validation, tenant mode, platform-admin default,
// tenant boundary, directory access, catalog human-only rule, deny-wins
// policies, agent delegation, and default role grants. It is a read-only
// decision evaluation: it writes no audit records and grants no access.
// Authorization denials return (false, nil); an internal dependency failure
// (for example an unavailable policy store) returns the internal error so
// callers fail closed.
func (a *Authorizer) EffectiveScopePermission(ctx context.Context, id Identity, perm Permission, scope Scope) (bool, *Error) {
	if a == nil {
		return false, ErrInternal()
	}
	if err := scope.Validate(); err != nil {
		return false, nil
	}
	if !a.tenantModeEnabled() {
		return false, nil
	}
	if id.PlatformAdmin {
		// Mirrors authorizePlatformAdmin: human platform administrators keep
		// only the read-only audit.read default.
		return perm == PermAuditRead && !id.IsAgent(), nil
	}
	if id.TenantID != "" && scope.TenantID != id.TenantID {
		return false, nil
	}
	if a.Directory == nil {
		return false, ErrInternal()
	}
	access, accessErr := a.Directory.LoadAccess(ctx, id, scope)
	if accessErr != nil {
		if accessErr.Status >= http.StatusInternalServerError {
			return false, accessErr
		}
		return false, nil
	}
	if err := a.checkAccess(id, scope, access, false); err != nil {
		return false, nil
	}
	return a.decidePermission(ctx, id, access, scope, perm)
}

// decidePermission applies the catalog constraints and policy/default decision
// for an already-resolved access view. It writes no audit records and grants no
// access; an internal policy-store failure is returned so callers fail closed.
func (a *Authorizer) decidePermission(ctx context.Context, id Identity, access Access, scope Scope, perm Permission) (bool, *Error) {
	ps, ok := LookupPermission(perm)
	if !ok {
		return false, nil
	}
	if ps.HumanOnly && !id.IsHuman() {
		return false, nil
	}
	allowed, allowErr := a.allowed(ctx, id, access, scope, perm)
	if allowErr != nil {
		return false, allowErr
	}
	return allowed, nil
}

// EffectiveSyncPermissions returns the effective sync.read and sync.retry
// decisions for id on the exact request scope. sync.retry is false whenever
// sync.read is not effective because retry enforcement requires read
// visibility first.
func (a *Authorizer) EffectiveSyncPermissions(ctx context.Context, id Identity, scope Scope) (SyncPermissions, *Error) {
	read, err := a.EffectiveScopePermission(ctx, id, PermSyncRead, scope)
	if err != nil {
		return SyncPermissions{}, err
	}
	retry, err := a.EffectiveScopePermission(ctx, id, PermSyncRetry, scope)
	if err != nil {
		return SyncPermissions{}, err
	}
	return SyncPermissions{Read: read, Retry: read && retry}, nil
}

// AuthorizeEffectiveSyncPermissions re-checks enforcing sync.read access for
// the exact request scope immediately before a sync list query and returns the
// caller's effective sync.read and sync.retry decisions. A denial or visibility
// change observed on this re-check follows the normal enforcement path: the
// original 403/404 error is returned and one denial audit record is written, so
// a request can never return records with sync.read reported false. When
// sync.read is allowed, sync.retry is evaluated read-only from the same
// resolved access and decision kernel; a successful call writes no audit
// records and grants no access.
func (a *Authorizer) AuthorizeEffectiveSyncPermissions(ctx context.Context, id Identity, scope Scope) (SyncPermissions, *Error) {
	access, err := a.authorizeScope(ctx, id, PermSyncRead, scope)
	if err != nil {
		return SyncPermissions{}, err
	}
	retry, err := a.decidePermission(ctx, id, access, scope, PermSyncRetry)
	if err != nil {
		return SyncPermissions{}, err
	}
	return SyncPermissions{Read: true, Retry: retry}, nil
}

// AuthorizeObject authorizes an item/action operation on a resource. The
// resource scope is authoritative for visibility and permission checks.
// requestedScope is the caller-supplied scope, if any; it is validated after
// visibility and action authorization so it can never reveal a hidden object.
func (a *Authorizer) AuthorizeObject(ctx context.Context, id Identity, perm Permission, requestedScope Scope, res *ResourceMeta) (Access, *Error) {
	if res == nil {
		return Access{}, ErrNotFound()
	}
	return a.authorizeObject(ctx, id, perm, requestedScope, res)
}

// AuthorizeRequestedScope validates the caller-supplied scope against a
// visible resource scope. It records a desensitized denial audit on failure.
func (a *Authorizer) AuthorizeRequestedScope(ctx context.Context, id Identity, perm Permission, requested Scope, res *ResourceMeta) *Error {
	if res == nil {
		return ErrNotFound()
	}
	if err := requested.Validate(); err != nil {
		a.audit(ctx, id, perm, res.Scope, res, "denied", err.Code, map[string]any{"field": err.Field})
		return err
	}
	if requested.TenantID != res.Scope.TenantID {
		a.audit(ctx, id, perm, requested, res, "denied", CodeNotFound)
		return ErrNotFound()
	}
	if !ScopeCovers(requested, res.Scope) {
		a.audit(ctx, id, perm, res.Scope, res, "denied", CodeScopeMismatch, map[string]any{"requested_scope_kind": string(requested.Kind)})
		return ErrScopeMismatch("requested scope does not cover the resource scope")
	}
	return nil
}

func (a *Authorizer) authorizePlatformAdmin(ctx context.Context, id Identity, perm Permission, scope Scope, res *ResourceMeta) (Access, *Error, bool) {
	if !id.PlatformAdmin {
		return Access{}, nil, false
	}
	if perm == PermAuditRead && !id.IsAgent() {
		access := Access{Tenant: authz.TenantScope{TenantID: scope.TenantID, Status: authz.TenantActive, Role: authz.TenantRoleAdmin, MembershipStatus: authz.MembershipActive}}
		a.audit(ctx, id, perm, scope, res, "success", "")
		return access, nil, true
	}
	a.audit(ctx, id, perm, scope, res, "denied", CodeDenied)
	return Access{}, ErrDenied("platform administrators have a read-only audit view by default"), true
}

func (a *Authorizer) authorizeScope(ctx context.Context, id Identity, perm Permission, scope Scope) (Access, *Error) {
	if err := scope.Validate(); err != nil {
		return Access{}, err
	}
	if !a.tenantModeEnabled() {
		return Access{}, ErrDenied("collaboration domain is unavailable in legacy tenant mode")
	}
	if access, err, done := a.authorizePlatformAdmin(ctx, id, perm, scope, nil); done {
		return access, err
	}
	if id.TenantID != "" && scope.TenantID != id.TenantID {
		a.audit(ctx, id, perm, scope, nil, "denied", CodeNotFound)
		return Access{}, ErrNotFound()
	}

	access, accessErr := a.Directory.LoadAccess(ctx, id, scope)
	if accessErr != nil {
		a.audit(ctx, id, perm, scope, nil, "denied", accessErr.Code)
		return Access{}, accessErr
	}
	if err := a.checkAccess(id, scope, access, false); err != nil {
		a.audit(ctx, id, perm, scope, nil, "denied", err.Code)
		return Access{}, err
	}
	ps, ok := LookupPermission(perm)
	if !ok {
		a.audit(ctx, id, perm, scope, nil, "denied", CodeDenied)
		return Access{}, ErrDenied("unknown permission key")
	}
	if ps.HumanOnly && !id.IsHuman() {
		a.audit(ctx, id, perm, scope, nil, "denied", CodeHumanRequired)
		return Access{}, ErrHumanRequired(ps.Covers + " requires a human principal")
	}
	allowed, allowErr := a.allowed(ctx, id, access, scope, perm)
	if allowErr != nil {
		a.audit(ctx, id, perm, scope, nil, "denied", CodeInternal)
		return Access{}, ErrInternal()
	}
	if !allowed {
		a.audit(ctx, id, perm, scope, nil, "denied", CodeDenied)
		return Access{}, ErrDenied("permission denied: " + string(perm))
	}
	return access, nil
}

// CanAccessScope reports whether the caller holds perm on scope without
// recording an audit record. List handlers use it to filter unauthorized items
// before pagination; it mirrors the collection authorization checks but is
// side-effect free. A policy store failure is returned as an internal error so
// callers never fall back to permissive defaults.
func (a *Authorizer) CanAccessScope(ctx context.Context, id Identity, perm Permission, scope Scope) (bool, *Error) {
	if a == nil || !a.tenantModeEnabled() {
		return false, nil
	}
	if err := scope.Validate(); err != nil {
		return false, nil
	}
	if id.PlatformAdmin {
		return perm == PermAuditRead && !id.IsAgent(), nil
	}
	if id.TenantID != "" && scope.TenantID != id.TenantID {
		return false, nil
	}
	access, accessErr := a.Directory.LoadAccess(ctx, id, scope)
	if accessErr != nil {
		if accessErr.Code == CodeInternal {
			return false, accessErr
		}
		return false, nil
	}
	if err := a.checkAccess(id, scope, access, true); err != nil {
		return false, nil
	}
	ps, ok := LookupPermission(perm)
	if !ok {
		return false, nil
	}
	if ps.HumanOnly && !id.IsHuman() {
		return false, nil
	}
	allowed, allowErr := a.allowed(ctx, id, access, scope, perm)
	if allowErr != nil {
		return false, ErrInternal()
	}
	return allowed, nil
}

func (a *Authorizer) authorizeObject(ctx context.Context, id Identity, perm Permission, requested Scope, res *ResourceMeta) (Access, *Error) {
	target := res.Scope
	if target.TenantID == "" || target.Validate() != nil {
		a.audit(ctx, id, perm, Scope{Kind: ScopeKindTenant, TenantID: id.TenantID}, res, "denied", CodeInternal)
		return Access{}, ErrInternal()
	}
	if !a.tenantModeEnabled() {
		return Access{}, ErrDenied("collaboration domain is unavailable in legacy tenant mode")
	}
	if access, err, done := a.authorizePlatformAdmin(ctx, id, perm, target, res); done {
		return access, err
	}
	if id.TenantID != "" && target.TenantID != id.TenantID {
		a.audit(ctx, id, perm, target, res, "denied", CodeNotFound)
		return Access{}, ErrNotFound()
	}

	access, accessErr := a.Directory.LoadAccess(ctx, id, target)
	if accessErr != nil {
		a.audit(ctx, id, perm, target, res, "denied", accessErr.Code)
		return Access{}, accessErr
	}
	if err := a.checkAccess(id, target, access, true); err != nil {
		a.audit(ctx, id, perm, target, res, "denied", err.Code)
		return Access{}, err
	}
	ps, ok := LookupPermission(perm)
	if !ok {
		a.audit(ctx, id, perm, target, res, "denied", CodeDenied)
		return Access{}, ErrDenied("unknown permission key")
	}
	readPerm := ReadPermissionFor(perm)
	if readPerm == "" {
		a.audit(ctx, id, perm, target, res, "denied", CodeDenied)
		return Access{}, ErrDenied("permission denied: " + string(perm))
	}

	// Visibility first: an object the caller cannot read is hidden with 404,
	// regardless of action permission, human-only status, or scope mismatch.
	readable, allowErr := a.allowed(ctx, id, access, target, readPerm)
	if allowErr != nil {
		a.audit(ctx, id, perm, target, res, "denied", CodeInternal)
		return Access{}, ErrInternal()
	}
	if !readable {
		a.audit(ctx, id, perm, target, res, "denied", CodeNotFound)
		return Access{}, ErrNotFound()
	}
	if ps.HumanOnly && !id.IsHuman() {
		a.audit(ctx, id, perm, target, res, "denied", CodeHumanRequired)
		return Access{}, ErrHumanRequired(ps.Covers + " requires a human principal")
	}
	allowed := true
	if perm != readPerm {
		var allowErr *Error
		allowed, allowErr = a.allowed(ctx, id, access, target, perm)
		if allowErr != nil {
			a.audit(ctx, id, perm, target, res, "denied", CodeInternal)
			return Access{}, ErrInternal()
		}
	}
	if !allowed {
		a.audit(ctx, id, perm, target, res, "denied", CodeDenied)
		return Access{}, ErrDenied("permission denied: " + string(perm))
	}

	if err := a.AuthorizeRequestedScope(ctx, id, perm, requested, res); err != nil {
		return Access{}, err
	}
	return access, nil
}

// IterationTransitionPermission maps an iteration state transition to its
// operation key. Leaving a completed or cancelled state requires
// iteration.reopen even when the caller holds iteration.update.
func IterationTransitionPermission(res *ResourceMeta, toState string) Permission {
	if res != nil && toState != "" && isTerminalIterationState(res.State) && toState != res.State {
		return PermIterationReopen
	}
	return PermIterationUpdate
}

// TransitionPermissionFor maps a resource transition to the effective action
// key used by the public guard. Iterations may map terminal-state exits to
// iteration.reopen; releases keep release.update.
func TransitionPermissionFor(res *ResourceMeta, toState string) Permission {
	if res == nil {
		return ""
	}
	name := strings.ToLower(res.Kind + "." + res.Subtype)
	switch {
	case strings.HasPrefix(name, "iteration"):
		return IterationTransitionPermission(res, toState)
	case strings.HasPrefix(name, "release"):
		return PermReleaseUpdate
	default:
		return ""
	}
}

func isTerminalIterationState(state string) bool {
	return state == IterationStatusCompleted || state == IterationStatusCancelled
}

// AuthorizeIterationTransition authorizes an iteration state transition with
// terminal-state reopen mapping. A reopen that passes authorization is audited
// with phase=authorized; the guard records phase=applied only after the handler
// succeeds, so a stale rev or handler failure is not recorded as a reopen.
func (a *Authorizer) AuthorizeIterationTransition(ctx context.Context, id Identity, scope Scope, res *ResourceMeta, toState string) (Access, *Error) {
	perm := IterationTransitionPermission(res, toState)
	access, err := a.AuthorizeObject(ctx, id, perm, scope, res)
	if err == nil && perm == PermIterationReopen && res != nil {
		a.audit(ctx, id, perm, res.Scope, res, "success", "", map[string]any{
			"phase":      "authorized",
			"from_state": res.State,
			"to_state":   toState,
		})
	}
	return access, err
}

// AuditIterationReopenApplied records the applied outcome of a reopen after
// the handler completed successfully.
func (a *Authorizer) AuditIterationReopenApplied(ctx context.Context, id Identity, res *ResourceMeta, fromState, toState string) {
	if res == nil {
		return
	}
	a.audit(ctx, id, PermIterationReopen, res.Scope, res, "success", "", map[string]any{
		"phase":      "applied",
		"from_state": fromState,
		"to_state":   toState,
		"reopen":     true,
	})
}

// ScopeChangePermissionFor returns the independent scope-change key for an
// iteration or release resource kind/subtype.
func ScopeChangePermissionFor(kind, subtype string) (Permission, bool) {
	name := strings.ToLower(kind + "." + subtype)
	switch {
	case strings.HasPrefix(name, "iteration"):
		return PermIterationScopeChange, true
	case strings.HasPrefix(name, "release"):
		return PermReleaseScopeChange, true
	default:
		return "", false
	}
}

// ScopeChangeRequest describes a request to change a synced-capable master
// record's scope. RelatedScopes lists the scopes of all associated edges that
// must remain covered by NewScope.
type ScopeChangeRequest struct {
	Target        *ResourceMeta
	NewScope      Scope
	RelatedScopes []Scope
}

// AuthorizeScopeChange authorizes an iteration or release scope change before
// sync. It validates the new scope, requires the independent scope-change
// permission on both old and new scopes, checks that every associated edge is
// covered by the new scope, and locks the operation once the record has been
// synced. Success and denials are audited.
func (a *Authorizer) AuthorizeScopeChange(ctx context.Context, id Identity, req ScopeChangeRequest) (Access, *Error) {
	if req.Target == nil {
		return Access{}, ErrNotFound()
	}
	oldScope := req.Target.Scope
	perm, ok := ScopeChangePermissionFor(req.Target.Kind, req.Target.Subtype)
	if !ok {
		a.audit(ctx, id, Permission("scope.change"), oldScope, req.Target, "denied", CodeDenied)
		return Access{}, ErrDenied("scope change is not supported for this resource kind")
	}

	// Visibility and old-scope authorization run before business-rule checks so
	// a hidden or unauthorized target never reveals its new scope, sync, or
	// lock state. The chain is old-scope auth -> new-scope validation ->
	// same-tenant -> sync lock -> new-scope auth -> associated-edge coverage.
	oldAccess, err := a.AuthorizeObject(ctx, id, perm, oldScope, req.Target)
	if err != nil {
		return Access{}, err
	}
	if err := req.NewScope.Validate(); err != nil {
		a.audit(ctx, id, perm, oldScope, req.Target, "denied", err.Code, map[string]any{"field": err.Field})
		return Access{}, err
	}
	if req.NewScope.TenantID != oldScope.TenantID {
		a.audit(ctx, id, perm, oldScope, req.Target, "denied", CodeNotFound, map[string]any{
			"cross_tenant":         true,
			"requested_scope_kind": string(req.NewScope.Kind),
		})
		return Access{}, ErrNotFound()
	}
	if req.Target.Synced {
		a.audit(ctx, id, perm, oldScope, req.Target, "denied", CodeInvalidField, map[string]any{
			"new_scope": req.NewScope.ScopeKey(),
			"synced":    true,
			"locked":    true,
		})
		return Access{}, ErrInvalidField("scope", "scope change is locked after sync")
	}

	newAccess, err := a.AuthorizeScope(ctx, id, perm, req.NewScope)
	if err != nil {
		return Access{}, err
	}
	for _, related := range req.RelatedScopes {
		if assocErr := ValidateAssociationScopes(req.NewScope, related); assocErr != nil {
			extras := map[string]any{
				"old_scope": oldScope.ScopeKey(),
				"new_scope": req.NewScope.ScopeKey(),
				"relation":  "edge",
			}
			if related.TenantID != "" && related.TenantID != oldScope.TenantID {
				extras["cross_tenant"] = true
			}
			a.audit(ctx, id, perm, req.NewScope, req.Target, "denied", assocErr.Code, extras)
			return Access{}, assocErr
		}
	}
	a.audit(ctx, id, perm, req.NewScope, req.Target, "success", "", map[string]any{
		"phase":         "authorized",
		"old_scope":     oldScope.ScopeKey(),
		"new_scope":     req.NewScope.ScopeKey(),
		"related_count": len(req.RelatedScopes),
	})
	if newAccess.Tenant.TenantID != "" {
		return newAccess, nil
	}
	return oldAccess, nil
}

// AuditScopeChangeApplied records the applied outcome of a scope change after
// the handler completed successfully.
func (a *Authorizer) AuditScopeChangeApplied(ctx context.Context, id Identity, perm Permission, oldScope, newScope Scope, target *ResourceMeta, relatedCount int) {
	if target == nil {
		return
	}
	a.audit(ctx, id, perm, newScope, target, "success", "", map[string]any{
		"phase":         "applied",
		"old_scope":     oldScope.ScopeKey(),
		"new_scope":     newScope.ScopeKey(),
		"related_count": relatedCount,
	})
}

func (a *Authorizer) checkAccess(id Identity, scope Scope, access Access, object bool) *Error {
	tenant := access.Tenant
	if tenant.TenantID != scope.TenantID || tenant.Role == "" {
		return ErrNotFound()
	}
	if tenant.Status != authz.TenantActive {
		switch tenant.Status {
		case authz.TenantSuspended:
			return ErrDenied("tenant is suspended")
		default:
			return ErrDenied("tenant is not active")
		}
	}
	restrictedGuest := authz.IsRestrictedGuest(tenant.Role, tenant.MembershipStatus)
	if tenant.MembershipStatus != authz.MembershipActive && !restrictedGuest {
		if tenant.MembershipStatus == "" {
			return ErrNotFound()
		}
		return ErrDenied("tenant membership is not active")
	}
	actor := id.authzActor()
	if scope.Kind == ScopeKindTenant {
		if restrictedGuest {
			if object {
				return ErrNotFound()
			}
			return ErrDenied("restricted guest cannot access tenant-scope data")
		}
	} else {
		if access.Workspace.WorkspaceID != scope.WorkspaceID || access.Workspace.Role == "" {
			return ErrNotFound()
		}
		if !authz.CanReadWorkspaceContent(actor, tenant, access.Workspace) {
			return ErrNotFound()
		}
		if scope.Kind == ScopeKindProject {
			if access.Project == nil || access.Project.ProjectID != scope.ProjectID || access.Project.WorkspaceID != scope.WorkspaceID {
				return ErrNotFound()
			}
			if !authz.CanAccessProject(actor, tenant, access.Workspace, *access.Project) {
				return ErrNotFound()
			}
		}
	}
	if id.IsAgent() {
		agent := access.Agent
		if agent == nil || agent.AgentID != id.AgentID {
			return ErrDenied("agent identity could not be resolved")
		}
		if agent.TenantID != scope.TenantID {
			return ErrNotFound()
		}
		if agent.LifecycleStatus != authz.AgentLifecycleActive {
			return ErrDenied("agent is not active")
		}
		if !agentScopeCovers(*agent, scope) {
			if object {
				return ErrNotFound()
			}
			return ErrDenied("scope is outside the agent delegation scope")
		}
	}
	return nil
}

// agentScopeCovers checks that the agent's configured scope includes the
// target collab scope. Personal agents have no collaboration-domain scope.
func agentScopeCovers(agent authz.AgentScope, scope Scope) bool {
	switch agent.ScopeType {
	case authz.ScopeTenant:
		return agent.ScopeID == "" || agent.ScopeID == scope.TenantID
	case authz.ScopeWorkspace:
		return agent.ScopeID == scope.WorkspaceID
	case authz.ScopeProject:
		return scope.Kind == ScopeKindProject && agent.ScopeID == scope.ProjectID
	default:
		return false
	}
}

func (a *Authorizer) allowed(ctx context.Context, id Identity, access Access, scope Scope, perm Permission) (bool, *Error) {
	var policies []Policy
	if a.Policies != nil {
		var err error
		policies, err = a.Policies.ListByTenant(ctx, scope.TenantID)
		if err != nil {
			// Policy load failures stop authorization; never fall back to
			// role defaults when the policy store is unavailable.
			return false, ErrInternal()
		}
	}
	userAllows, agentAllows, denied := matchPolicies(policies, id, access, scope, perm)
	if denied {
		return false, nil
	}
	effUser := effectiveUser(id)
	if id.IsAgent() {
		// An agent acts only when explicitly authorized as an agent AND its
		// effective user would be allowed the same operation.
		if !agentAllows {
			return false, nil
		}
		userAllowed := userAllows || defaultAllowed(access, effUser, scope, perm)
		return userAllowed, nil
	}
	if userAllows {
		return true, nil
	}
	return defaultAllowed(access, effUser, scope, perm), nil
}

func matchPolicies(policies []Policy, id Identity, access Access, scope Scope, perm Permission) (userAllow, agentAllow, denied bool) {
	effUser := effectiveUser(id)
	for _, p := range policies {
		if p.Action != perm && p.Action != "*" {
			continue
		}
		if p.TenantID != "" && p.TenantID != scope.TenantID {
			continue
		}
		if !ScopeCovers(p.Scope, scope) {
			continue
		}
		if !subjectMatches(p, id, access, scope, effUser) {
			continue
		}
		if p.Effect == EffectDeny {
			denied = true
			return
		}
		if p.Effect != EffectAllow {
			continue
		}
		if (p.SubjectKind == SubjectAgent && id.IsAgent() && p.SubjectID == id.AgentID) ||
			(p.SubjectKind == SubjectRole && p.SubjectID == "agent" && id.IsAgent()) {
			agentAllow = true
		} else {
			userAllow = true
		}
	}
	return
}

func subjectMatches(p Policy, id Identity, access Access, scope Scope, effUser string) bool {
	switch p.SubjectKind {
	case SubjectUser:
		return p.SubjectID != "" && p.SubjectID == effUser
	case SubjectAgent:
		return id.IsAgent() && p.SubjectID == id.AgentID
	case SubjectWorkspace:
		return scope.WorkspaceID != "" && p.SubjectID == scope.WorkspaceID
	case SubjectRole:
		return roleMatches(p.SubjectID, id, access, scope, effUser)
	default:
		return false
	}
}

func roleMatches(role string, id Identity, access Access, scope Scope, effUser string) bool {
	switch role {
	case "scope_admin":
		return isScopeAdmin(access, effUser, scope)
	case "tenant_admin":
		return access.Tenant.Role == authz.TenantRoleAdmin && access.Tenant.MembershipStatus == authz.MembershipActive
	case "workspace_admin":
		return access.Workspace.Role == authz.WorkspaceRoleOwner || access.Workspace.Role == authz.WorkspaceRoleAdmin
	case "project_lead":
		return access.Project != nil && access.Project.LeadUserID != "" && access.Project.LeadUserID == effUser
	case "agent":
		return id.IsAgent()
	case "owner", "admin", "member", "guest":
		if scope.Kind == ScopeKindTenant {
			return access.Tenant.Role == role
		}
		return access.Workspace.Role == role
	case "tenant_member":
		return access.Tenant.Role == authz.TenantRoleMember && access.Tenant.MembershipStatus == authz.MembershipActive
	default:
		return false
	}
}

func isScopeAdmin(access Access, effUser string, scope Scope) bool {
	if access.Tenant.Role == authz.TenantRoleAdmin && access.Tenant.MembershipStatus == authz.MembershipActive {
		return true
	}
	if scope.Kind == ScopeKindTenant {
		return false
	}
	if access.Workspace.Role == authz.WorkspaceRoleOwner || access.Workspace.Role == authz.WorkspaceRoleAdmin {
		return true
	}
	if scope.Kind == ScopeKindProject && access.Project != nil && access.Project.LeadUserID != "" && access.Project.LeadUserID == effUser {
		return true
	}
	return false
}

// defaultAllowed implements the default role grants. Scope admins receive every
// permission; members and guests receive the catalog default_role sets.
// Agents never receive defaults and are handled in allowed before this call.
func defaultAllowed(access Access, effUser string, scope Scope, perm Permission) bool {
	if !isScopeAdmin(access, effUser, scope) {
		switch roleClass(access, scope) {
		case "member":
			return memberDefaults[perm]
		case "guest":
			return guestDefaults[perm]
		default:
			return false
		}
	}
	return true
}

func roleClass(access Access, scope Scope) string {
	if scope.Kind == ScopeKindTenant {
		switch access.Tenant.Role {
		case authz.TenantRoleAdmin:
			return "admin"
		case authz.TenantRoleMember:
			return "member"
		case authz.TenantRoleGuest:
			return "guest"
		default:
			return ""
		}
	}
	switch access.Workspace.Role {
	case authz.WorkspaceRoleOwner, authz.WorkspaceRoleAdmin:
		return "admin"
	case authz.WorkspaceRoleMember:
		return "member"
	case authz.WorkspaceRoleGuest:
		return "guest"
	default:
		return ""
	}
}

func effectiveUser(id Identity) string {
	if id.EffectiveUserID != "" {
		return id.EffectiveUserID
	}
	return id.UserID
}

// AuditSuccess records an applied mutation outcome for a resource. It is used
// by domain handlers for create/update/archive/configuration writes whose
// successful execution must be auditable.
func (a *Authorizer) AuditSuccess(ctx context.Context, id Identity, perm Permission, res *ResourceMeta, extras ...map[string]any) {
	if res == nil {
		return
	}
	a.audit(ctx, id, perm, res.Scope, res, "success", "", extras...)
}

// AuditAssociationDenied records a denied association validation under the
// caller's tenant. Cross-tenant relations are normalized and desensitized like
// other cross-tenant denials: caller tenant attribution, cross_tenant=true,
// cleared target/scope/workspace/project identifiers, and foreign-bearing
// metadata removed. Same-tenant scope mismatches keep only desensitized
// relation metadata and never include the related object id or scope key.
func (a *Authorizer) AuditAssociationDenied(ctx context.Context, id Identity, perm Permission, requestedScope, relatedScope Scope, target *ResourceMeta, assocErr *Error, extras ...map[string]any) {
	if a == nil || assocErr == nil {
		return
	}
	auditScope := requestedScope
	if id.TenantID != "" && relatedScope.TenantID != "" && relatedScope.TenantID != id.TenantID {
		auditScope = relatedScope
	} else if assocErr.Code == CodeNotFound && relatedScope.Validate() == nil {
		auditScope = relatedScope
	}
	if target != nil && id.TenantID != "" && target.Scope.TenantID != "" && target.Scope.TenantID != id.TenantID {
		target = nil
	}
	meta := map[string]any{}
	for _, extra := range extras {
		for k, v := range extra {
			meta[k] = v
		}
	}
	if assocErr.Field != "" {
		if _, ok := meta["field"]; !ok {
			meta["field"] = assocErr.Field
		}
	}
	if len(meta) > 0 {
		a.audit(ctx, id, perm, auditScope, target, "denied", assocErr.Code, meta)
		return
	}
	a.audit(ctx, id, perm, auditScope, target, "denied", assocErr.Code)
}

// auditAssociationDenied routes association rejection audits through the
// service Authorizer, or a sink-only Authorizer for service instances mounted
// without one. The sink-only fallback preserves the same desensitization rules.
func auditAssociationDenied(ctx context.Context, authz *Authorizer, sink AuditSink, id Identity, perm Permission, requestedScope, relatedScope Scope, target *ResourceMeta, assocErr *Error, extras ...map[string]any) {
	if assocErr == nil {
		return
	}
	if authz == nil {
		if sink == nil {
			return
		}
		authz = &Authorizer{Audit: sink}
	}
	authz.AuditAssociationDenied(ctx, id, perm, requestedScope, relatedScope, target, assocErr, extras...)
}

// AuditLoaderMiss records a desensitized denial when an object route loader
// finds no resource, so missing and hidden ids leave equivalent audit records.
func (a *Authorizer) AuditLoaderMiss(ctx context.Context, id Identity, perm Permission, targetID string) {
	targetType := "object"
	if spec, ok := LookupPermission(perm); ok && spec.Resource != "" {
		targetType = spec.Resource
	}
	scope := Scope{Kind: ScopeKindTenant, TenantID: id.TenantID}
	a.audit(ctx, id, perm, scope, &ResourceMeta{ID: targetID, Kind: targetType}, "denied", CodeNotFound)
}

func (a *Authorizer) audit(ctx context.Context, id Identity, perm Permission, scope Scope, res *ResourceMeta, result, reason string, extras ...map[string]any) {
	if a == nil || a.Audit == nil {
		return
	}
	// A human with no trusted tenant attribution is never written into a
	// target tenant; record a platform-level security audit instead.
	if !id.PlatformAdmin && id.IsHuman() && id.TenantID == "" {
		a.AuditPlatformSecurity(ctx, id, string(perm), reason, resolutionAudit{
			security: true,
			reason:   "tenant_unresolved",
		})
		return
	}

	// Collect identifiers from a foreign scope/target before normalization so
	// extras carrying them can be dropped from the caller-tenant audit record.
	var foreignIDs []string
	if id.TenantID != "" {
		if scope.TenantID != "" && scope.TenantID != id.TenantID {
			foreignIDs = appendNonEmpty(foreignIDs, scope.TenantID, scope.WorkspaceID, scope.ProjectID)
		}
		if res != nil && res.Scope.TenantID != "" && res.Scope.TenantID != id.TenantID {
			foreignIDs = appendNonEmpty(foreignIDs, res.Scope.TenantID, res.Scope.WorkspaceID, res.Scope.ProjectID, res.ID)
		}
	}
	// Never write another tenant's identifiers into the caller's audit
	// record. Cross-tenant and hidden/missing denials use the trusted caller
	// tenant scope only; target ids and scope keys are cleared.
	crossTenant := !id.PlatformAdmin && id.TenantID != "" &&
		((scope.TenantID != "" && scope.TenantID != id.TenantID) ||
			(res != nil && res.Scope.TenantID != "" && res.Scope.TenantID != id.TenantID))
	notFound := reason == CodeNotFound
	if (crossTenant || notFound) && id.TenantID != "" && !id.PlatformAdmin {
		scope = Scope{Kind: ScopeKindTenant, TenantID: id.TenantID}
	}
	metadata := map[string]any{"scope_kind": string(scope.Kind)}
	if result == "denied" && reason != "" {
		metadata["code"] = reason
	}
	if crossTenant {
		metadata["cross_tenant"] = true
	}
	if id.AgentID != "" {
		metadata["agent_id"] = id.AgentID
	}
	if eff := effectiveUser(id); eff != "" {
		metadata["effective_user_id"] = eff
	}
	if id.TaskID != "" {
		metadata["task_id"] = id.TaskID
	}
	for _, extra := range extras {
		for k, v := range extra {
			if crossTenant && valueContainsAnyIdentifier(v, foreignIDs) {
				continue
			}
			metadata[k] = v
		}
	}
	rec := AuditRecord{
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      string(perm),
		ActorType:   id.ActorType,
		ActorID:     id.ActorID(),
		Result:      result,
		ReasonCode:  reason,
		RequestID:   traceFromContext(ctx),
		Metadata:    metadata,
	}
	if crossTenant || notFound {
		rec.TargetID = ""
	}
	if res != nil {
		rec.TargetType = res.Kind
		if !(crossTenant || notFound) {
			rec.TargetID = res.ID
		}
	} else {
		rec.TargetType = "scope"
		if !(crossTenant || notFound) {
			rec.TargetID = scope.ScopeKey()
		}
	}
	if method, path, ok := routeFromContext(ctx); ok {
		rec.Metadata["method"] = method
		rec.Metadata["path"] = path
	}
	a.Audit.Record(ctx, rec)
}

func appendNonEmpty(dst []string, values ...string) []string {
	for _, value := range values {
		if value != "" {
			dst = append(dst, value)
		}
	}
	return dst
}

func valueContainsAnyIdentifier(value any, identifiers []string) bool {
	if len(identifiers) == 0 || value == nil {
		return false
	}
	text := fmt.Sprint(value)
	for _, identifier := range identifiers {
		if identifier != "" && strings.Contains(text, identifier) {
			return true
		}
	}
	return false
}

func (a *Authorizer) resolutionMetadata(id Identity, meta resolutionAudit) map[string]any {
	md := map[string]any{}
	if id.AgentID != "" {
		md["agent_id"] = id.AgentID
	}
	if eff := effectiveUser(id); eff != "" {
		md["effective_user_id"] = eff
	}
	if id.TaskID != "" {
		md["task_id"] = id.TaskID
	}
	if meta.reason != "" {
		md["reason"] = meta.reason
	}
	if meta.unverifiedSelection {
		md["unverified_selection"] = true
		md["selection_reason"] = meta.reason
	}
	if meta.field != "" {
		md["field"] = meta.field
	}
	return md
}

// AuditResolutionCrossTenant records a denied tenant selection under the
// caller's known tenant when an unverified X-Tenant-ID hint conflicts with the
// caller (or task binding). It never records the hinted foreign identifiers.
func (a *Authorizer) AuditResolutionCrossTenant(ctx context.Context, id Identity, action, errCode string, meta resolutionAudit) {
	if a == nil || a.Audit == nil {
		return
	}
	md := a.resolutionMetadata(id, meta)
	md["scope_kind"] = "tenant"
	md["cross_tenant"] = true
	if method, path, ok := routeFromContext(ctx); ok {
		md["method"] = method
		md["path"] = path
	}
	a.Audit.Record(ctx, AuditRecord{
		TenantID:   id.TenantID,
		Category:   AuditCategoryCollab,
		Action:     action,
		ActorType:  id.ActorType,
		ActorID:    id.ActorID(),
		TargetType: "tenant_context",
		TargetID:   "",
		Result:     "denied",
		ReasonCode: errCode,
		RequestID:  traceFromContext(ctx),
		Metadata:   md,
	})
}

// AuditPlatformSecurity records caller-tenant resolution failures that have no
// trusted tenant attribution. The record has an empty TenantID, no target or
// scope identifiers, and a dedicated platform security category.
func (a *Authorizer) AuditPlatformSecurity(ctx context.Context, id Identity, action, errCode string, meta resolutionAudit) {
	if a == nil || a.Audit == nil {
		return
	}
	md := a.resolutionMetadata(id, meta)
	md["scope_kind"] = "platform"
	md["error_code"] = errCode
	actorType := id.ActorType
	if actorType == "" {
		actorType = authz.ActorUser
	}
	if method, path, ok := routeFromContext(ctx); ok {
		md["method"] = method
		md["path"] = path
	}
	a.Audit.Record(ctx, AuditRecord{
		TenantID:   "",
		Category:   AuditCategoryCollabSecurity,
		Action:     action,
		ActorType:  actorType,
		ActorID:    id.ActorID(),
		TargetType: "tenant_context",
		TargetID:   "",
		Result:     "denied",
		ReasonCode: meta.reason,
		RequestID:  traceFromContext(ctx),
		Metadata:   md,
	})
}

// SortedPermissionKeys returns the catalog keys in stable order.
func SortedPermissionKeys() []Permission {
	keys := make([]Permission, 0, len(PermissionCatalog))
	for _, s := range PermissionCatalog {
		keys = append(keys, s.Key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// isWriteMethod reports whether the HTTP method mutates state and therefore
// requires an Idempotency-Key.
func isWriteMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}
