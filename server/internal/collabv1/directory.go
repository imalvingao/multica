package collabv1

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// Identity is the resolved collaboration-domain principal. It is derived only
// from server-verified credentials, never from client-supplied actor headers.
type Identity struct {
	TenantID        string
	UserID          string
	EffectiveUserID string
	AgentID         string
	TaskID          string
	ActorType       string // user | agent | platform_admin
	Source          string // jwt | pat | mcp | task_token | platform
	CredentialType  string
	PlatformAdmin   bool
}

// IsAgent reports whether the principal is an agent task identity.
func (i Identity) IsAgent() bool { return i.ActorType == authz.ActorAgent && i.AgentID != "" }

// IsHuman reports whether the principal is a person (including platform
// administrators). Agents are never human.
func (i Identity) IsHuman() bool { return !i.IsAgent() }

// ActorID is the id recorded on audit events and ownership fields.
func (i Identity) ActorID() string {
	if i.IsAgent() {
		return i.AgentID
	}
	return i.UserID
}

// DelegationKey isolates idempotency and delegation-scoped data by tenant,
// agent, effective user, and task. Human and agent identities with the same
// effective user still have distinct keys; agents acting for different users
// or tasks never share replay state.
func (i Identity) DelegationKey(tenantID string) string {
	if tenantID == "" {
		tenantID = i.TenantID
	}
	return strings.Join([]string{tenantID, i.AgentID, effectiveUser(i), i.TaskID}, "\x00")
}

func (i Identity) authzActor() authz.Actor {
	a := authz.Actor{
		UserID:        i.EffectiveUserID,
		ActorType:     authz.ActorUser,
		Source:        i.Source,
		PlatformAdmin: i.PlatformAdmin,
	}
	if a.UserID == "" {
		a.UserID = i.UserID
	}
	if i.IsAgent() {
		a.ActorType = authz.ActorAgent
		a.AgentID = i.AgentID
		a.TaskID = i.TaskID
		a.Source = authz.SourceTaskToken
	} else if i.PlatformAdmin {
		a.ActorType = authz.ActorPlatformAdmin
		a.Source = authz.SourcePlatform
	} else if i.Source == authz.SourcePAT {
		a.Source = authz.SourcePAT
	} else {
		a.Source = authz.SourceJWT
	}
	return a
}

// Directory resolves credentials and loads the authorization facts for a
// scope. Production uses the existing tenant/workspace/project/agent tables;
// tests and the contract skeleton use MemoryDirectory.
type Directory interface {
	ResolveIdentity(ctx context.Context, p middleware.Principal, tenantHint string) (Identity, *Error)
	LoadAccess(ctx context.Context, id Identity, scope Scope) (Access, *Error)
}

// selectHumanTenant resolves a human caller tenant from active membership
// rows. A single membership resolves automatically; multiple memberships
// require a matching X-Tenant-ID hint. A unique caller that supplies a
// non-matching hint is a cross-tenant hint conflict (404). Ambiguous or
// unauthorized selections without trusted attribution return 400 and are
// recorded by the middleware in platform-level security audit. A caller with
// no membership is denied with 403.
func selectHumanTenant(tenantHint string, memberships []string) (string, *Error) {
	hint := strings.TrimSpace(tenantHint)
	ids := append([]string(nil), memberships...)
	sort.Strings(ids)
	switch len(ids) {
	case 0:
		info := resolutionAudit{security: true, reason: "tenant_unresolved"}
		if hint != "" {
			info.unverifiedSelection = true
			info.field = HeaderTenantID
		}
		return "", withResolutionAudit(ErrDenied("no active tenant membership"), info)
	case 1:
		only := ids[0]
		if hint != "" && hint != only {
			info := resolutionAudit{
				crossTenant:         true,
				unverifiedSelection: true,
				reason:              "tenant_hint_unverified",
				field:               HeaderTenantID,
			}
			return only, withResolutionAudit(ErrNotFound(), info)
		}
		return only, nil
	default:
		if hint == "" {
			info := resolutionAudit{security: true, reason: "tenant_ambiguous", field: HeaderTenantID}
			return "", withResolutionAudit(ErrInvalidField(HeaderTenantID, "X-Tenant-ID is required to select among active tenant memberships"), info)
		}
		for _, tenantID := range ids {
			if tenantID == hint {
				return tenantID, nil
			}
		}
		info := resolutionAudit{
			security:            true,
			unverifiedSelection: true,
			reason:              "tenant_hint_unverified",
			field:               HeaderTenantID,
		}
		return "", withResolutionAudit(ErrInvalidField(HeaderTenantID, "X-Tenant-ID does not match an active tenant membership"), info)
	}
}

// selectPlatformAdminTenant returns the explicitly selected tenant membership
// for a platform administrator, or "" when the platform audit view applies.
// Only an X-Tenant-ID hint that matches an active membership switches the
// caller into a tenant-scoped identity; an absent or unmatched hint keeps the
// independent platform audit perspective.
func selectPlatformAdminTenant(tenantHint string, memberships []string) string {
	hint := strings.TrimSpace(tenantHint)
	if hint == "" {
		return ""
	}
	for _, tenantID := range memberships {
		if tenantID == hint {
			return tenantID
		}
	}
	return ""
}

// ---- in-memory directory ----

// TenantRecord seeds a tenant row.
type TenantRecord struct {
	ID     string
	Status string
	Epoch  int64
}

// MembershipRecord seeds a tenant membership row.
type MembershipRecord struct {
	TenantID string
	UserID   string
	Role     string
	Status   string
}

// WorkspaceRecord seeds a workspace row.
type WorkspaceRecord struct {
	ID       string
	TenantID string
}

// ProjectRecord seeds a project row.
type ProjectRecord struct {
	ID           string
	WorkspaceID  string
	TenantID     string
	Visibility   string
	LegacyAccess bool
	LeadUserID   string
}

// AgentRecord seeds an agent row.
type AgentRecord struct {
	ID              string
	TenantID        string
	WorkspaceID     string
	ScopeType       string
	ScopeID         string
	LifecycleStatus string
	ManagerUserID   string
}

// TaskBinding seeds a task token binding.
type TaskBinding struct {
	TaskID    string
	AgentID   string
	UserID    string
	TenantID  string
	Epoch     int64
	Revoked   bool
	ExpiresAt time.Time
}

type memProject struct {
	record  ProjectRecord
	members map[string]bool
}

// MemoryDirectory is an in-memory Directory for contract tests and the
// skeleton. It is safe for concurrent use.
type MemoryDirectory struct {
	mu               sync.RWMutex
	tenants          map[string]TenantRecord
	memberships      map[string]map[string]MembershipRecord // tenant -> user
	userEpochs       map[string]int64
	workspaces       map[string]WorkspaceRecord
	workspaceMembers map[string]map[string]string // workspace -> user -> role
	projects         map[string]*memProject
	agents           map[string]AgentRecord
	tasks            map[string]TaskBinding
	platformAdmins   map[string]bool
	now              func() time.Time
}

func NewMemoryDirectory() *MemoryDirectory {
	return &MemoryDirectory{
		tenants:          map[string]TenantRecord{},
		memberships:      map[string]map[string]MembershipRecord{},
		userEpochs:       map[string]int64{},
		workspaces:       map[string]WorkspaceRecord{},
		workspaceMembers: map[string]map[string]string{},
		projects:         map[string]*memProject{},
		agents:           map[string]AgentRecord{},
		tasks:            map[string]TaskBinding{},
		platformAdmins:   map[string]bool{},
		now:              time.Now,
	}
}

// SetClock overrides the clock used for task-token expiry checks.
func (d *MemoryDirectory) SetClock(now func() time.Time) { d.now = now }

func (d *MemoryDirectory) AddTenant(rec TenantRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if rec.Status == "" {
		rec.Status = authz.TenantActive
	}
	if rec.Epoch == 0 {
		rec.Epoch = authz.DefaultUserAuthzEpoch
	}
	d.tenants[rec.ID] = rec
}

func (d *MemoryDirectory) AddMembership(rec MembershipRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if rec.Status == "" {
		rec.Status = authz.MembershipActive
	}
	if d.memberships[rec.TenantID] == nil {
		d.memberships[rec.TenantID] = map[string]MembershipRecord{}
	}
	d.memberships[rec.TenantID][rec.UserID] = rec
}

func (d *MemoryDirectory) AddUserEpoch(userID string, epoch int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if epoch == 0 {
		epoch = authz.DefaultUserAuthzEpoch
	}
	d.userEpochs[userID] = epoch
}

func (d *MemoryDirectory) AddWorkspace(rec WorkspaceRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.workspaces[rec.ID] = rec
}

func (d *MemoryDirectory) AddWorkspaceMember(workspaceID, userID, role string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.workspaceMembers[workspaceID] == nil {
		d.workspaceMembers[workspaceID] = map[string]string{}
	}
	d.workspaceMembers[workspaceID][userID] = role
}

func (d *MemoryDirectory) AddProject(rec ProjectRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.projects[rec.ID] = &memProject{record: rec, members: map[string]bool{}}
}

func (d *MemoryDirectory) AddProjectMember(projectID, userID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.projects[projectID]; p != nil {
		p.members[userID] = true
	}
}

func (d *MemoryDirectory) AddAgent(rec AgentRecord) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if rec.LifecycleStatus == "" {
		rec.LifecycleStatus = authz.AgentLifecycleActive
	}
	d.agents[rec.ID] = rec
}

func (d *MemoryDirectory) AddTaskBinding(b TaskBinding) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.Epoch == 0 {
		b.Epoch = authz.DefaultUserAuthzEpoch
	}
	d.tasks[b.TaskID] = b
}

func (d *MemoryDirectory) AddPlatformAdmin(userID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.platformAdmins[userID] = true
}

func (d *MemoryDirectory) ResolveIdentity(_ context.Context, p middleware.Principal, tenantHint string) (Identity, *Error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	if p.CredentialType == middleware.CredentialTaskToken {
		if p.UserID == "" || p.AgentID == "" || p.TaskID == "" {
			return Identity{}, ErrUnauthenticated("task credential is missing its binding")
		}
		binding, ok := d.tasks[p.TaskID]
		if !ok || binding.Revoked || binding.UserID != p.UserID || binding.AgentID != p.AgentID {
			return Identity{}, ErrUnauthenticated("task credential binding is invalid or revoked")
		}
		if !binding.ExpiresAt.IsZero() && !d.now().Before(binding.ExpiresAt) {
			return Identity{}, ErrUnauthenticated("task credential has expired")
		}
		latest := d.userEpochs[binding.UserID]
		if latest == 0 {
			latest = authz.DefaultUserAuthzEpoch
		}
		if binding.Epoch != latest {
			return Identity{}, ErrUnauthenticated("task credential authorization epoch is stale")
		}
		agent, ok := d.agents[binding.AgentID]
		if !ok || agent.TenantID != binding.TenantID {
			return Identity{}, ErrUnauthenticated("agent is not bound to this tenant")
		}
		id := Identity{
			TenantID:        binding.TenantID,
			UserID:          binding.UserID,
			EffectiveUserID: binding.UserID,
			AgentID:         binding.AgentID,
			TaskID:          binding.TaskID,
			ActorType:       authz.ActorAgent,
			Source:          authz.SourceTaskToken,
			CredentialType:  string(middleware.CredentialTaskToken),
		}
		if hint := strings.TrimSpace(tenantHint); hint != "" && hint != binding.TenantID {
			info := resolutionAudit{
				crossTenant:         true,
				unverifiedSelection: true,
				reason:              "tenant_hint_conflicts_binding",
				field:               HeaderTenantID,
			}
			return id, withResolutionAudit(ErrNotFound(), info)
		}
		return id, nil
	}

	switch p.CredentialType {
	case middleware.CredentialSessionBearer, middleware.CredentialSessionCookie,
		middleware.CredentialPAT, middleware.CredentialMCPOAuth:
	default:
		return Identity{}, ErrUnauthenticated("unsupported credential")
	}
	if p.UserID == "" {
		return Identity{}, ErrUnauthenticated("credential has no user")
	}
	source := authz.SourceJWT
	if p.CredentialType == middleware.CredentialPAT {
		source = authz.SourcePAT
	}
	if d.platformAdmins[p.UserID] {
		if tenantID := selectPlatformAdminTenant(tenantHint, d.humanTenantsLocked(p.UserID)); tenantID != "" {
			return Identity{
				TenantID:        tenantID,
				UserID:          p.UserID,
				EffectiveUserID: p.UserID,
				ActorType:       authz.ActorUser,
				Source:          source,
				CredentialType:  string(p.CredentialType),
			}, nil
		}
		// Without a matching tenant context platform administrators keep their
		// independent global audit view and never bypass tenant isolation.
		return Identity{
			UserID:          p.UserID,
			EffectiveUserID: p.UserID,
			ActorType:       authz.ActorPlatformAdmin,
			Source:          authz.SourcePlatform,
			CredentialType:  string(p.CredentialType),
			PlatformAdmin:   true,
		}, nil
	}
	tenantID, tenantErr := selectHumanTenant(tenantHint, d.humanTenantsLocked(p.UserID))
	id := Identity{
		TenantID:        tenantID,
		UserID:          p.UserID,
		EffectiveUserID: p.UserID,
		ActorType:       authz.ActorUser,
		Source:          source,
		CredentialType:  string(p.CredentialType),
	}
	if tenantErr != nil {
		return id, tenantErr
	}
	return id, nil
}

// humanTenantsLocked lists the caller's non-removed, non-left memberships.
func (d *MemoryDirectory) humanTenantsLocked(userID string) []string {
	tenants := make([]string, 0, 2)
	for tenantID, users := range d.memberships {
		if mem, ok := users[userID]; ok && mem.Status != "removed" && mem.Status != "left" {
			tenants = append(tenants, tenantID)
		}
	}
	sort.Strings(tenants)
	return tenants
}

func (d *MemoryDirectory) LoadAccess(_ context.Context, id Identity, scope Scope) (Access, *Error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	tenantRec, ok := d.tenants[scope.TenantID]
	if !ok {
		return Access{}, ErrNotFound()
	}
	effUser := effectiveUser(id)
	mem := d.memberships[scope.TenantID][effUser]
	access := Access{
		Tenant: authz.TenantScope{
			TenantID:         scope.TenantID,
			Status:           tenantRec.Status,
			Role:             mem.Role,
			MembershipStatus: mem.Status,
		},
	}
	if scope.Kind != ScopeKindTenant {
		ws, ok := d.workspaces[scope.WorkspaceID]
		if !ok || ws.TenantID != scope.TenantID {
			return Access{}, ErrNotFound()
		}
		access.Workspace = authz.WorkspaceScope{
			WorkspaceID: scope.WorkspaceID,
			Role:        d.workspaceMembers[scope.WorkspaceID][effUser],
		}
		if scope.Kind == ScopeKindProject {
			p, ok := d.projects[scope.ProjectID]
			if !ok || p.record.WorkspaceID != scope.WorkspaceID {
				return Access{}, ErrNotFound()
			}
			access.Project = &authz.ProjectScope{
				ProjectID:    scope.ProjectID,
				WorkspaceID:  scope.WorkspaceID,
				Visibility:   p.record.Visibility,
				LegacyAccess: p.record.LegacyAccess,
				IsMember:     p.members[effUser],
				LeadUserID:   p.record.LeadUserID,
			}
		}
	}
	if id.IsAgent() {
		if agent, ok := d.agents[id.AgentID]; ok {
			access.Agent = &authz.AgentScope{
				AgentID:         agent.ID,
				TenantID:        agent.TenantID,
				WorkspaceID:     agent.WorkspaceID,
				ScopeType:       agent.ScopeType,
				ScopeID:         agent.ScopeID,
				LifecycleStatus: agent.LifecycleStatus,
				ManagerUserID:   agent.ManagerUserID,
			}
		}
	}
	return access, nil
}

// ---- PostgreSQL directory ----

// PGQueryer is satisfied by *pgxpool.Pool and by the handler DB executor.
type PGQueryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PGDirectory reads the existing tenant, workspace, project, member, agent and
// task_token tables. It never writes and never depends on the new collab
// domain schema.
type PGDirectory struct {
	q PGQueryer
}

func NewPGDirectory(q PGQueryer) *PGDirectory { return &PGDirectory{q: q} }

func (d *PGDirectory) ResolveIdentity(ctx context.Context, p middleware.Principal, tenantHint string) (Identity, *Error) {
	if p.CredentialType == middleware.CredentialTaskToken {
		if p.UserID == "" || p.AgentID == "" || p.TaskID == "" || !validUUID(p.TaskID) {
			return Identity{}, ErrUnauthenticated("task credential is missing its binding")
		}
		var agentID, userID, tenantID string
		var epoch int64
		var revoked bool
		var expiresAt time.Time
		err := d.q.QueryRow(ctx, `
			SELECT agent_id::text, user_id::text, COALESCE(tenant_id::text, ''),
			       authz_epoch, revoked_at IS NOT NULL, expires_at
			FROM task_token
			WHERE task_id = $1::uuid
			ORDER BY created_at DESC
			LIMIT 1
		`, p.TaskID).Scan(&agentID, &userID, &tenantID, &epoch, &revoked, &expiresAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Identity{}, ErrUnauthenticated("task credential binding is invalid or revoked")
			}
			return Identity{}, ErrInternal()
		}
		if revoked || agentID != p.AgentID || userID != p.UserID || tenantID == "" || !expiresAt.After(time.Now()) {
			return Identity{}, ErrUnauthenticated("task credential binding is invalid or revoked")
		}
		var latestEpoch int64
		err = d.q.QueryRow(ctx, `
			SELECT COALESCE((SELECT epoch FROM user_authz_epoch WHERE user_id = $1::uuid), $2)
		`, userID, authz.DefaultUserAuthzEpoch).Scan(&latestEpoch)
		if err != nil {
			return Identity{}, ErrInternal()
		}
		if epoch != latestEpoch {
			return Identity{}, ErrUnauthenticated("task credential authorization epoch is stale")
		}
		var agentTenant string
		err = d.q.QueryRow(ctx, `SELECT COALESCE(tenant_id::text, '') FROM agent WHERE id = $1::uuid`, agentID).Scan(&agentTenant)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Identity{}, ErrUnauthenticated("agent is not bound to this tenant")
			}
			return Identity{}, ErrInternal()
		}
		if agentTenant != tenantID {
			return Identity{}, ErrUnauthenticated("agent is not bound to this tenant")
		}
		id := Identity{
			TenantID:        tenantID,
			UserID:          userID,
			EffectiveUserID: userID,
			AgentID:         agentID,
			TaskID:          p.TaskID,
			ActorType:       authz.ActorAgent,
			Source:          authz.SourceTaskToken,
			CredentialType:  string(middleware.CredentialTaskToken),
		}
		if hint := strings.TrimSpace(tenantHint); hint != "" && hint != tenantID {
			info := resolutionAudit{
				crossTenant:         true,
				unverifiedSelection: true,
				reason:              "tenant_hint_conflicts_binding",
				field:               HeaderTenantID,
			}
			return id, withResolutionAudit(ErrNotFound(), info)
		}
		return id, nil
	}

	switch p.CredentialType {
	case middleware.CredentialSessionBearer, middleware.CredentialSessionCookie,
		middleware.CredentialPAT, middleware.CredentialMCPOAuth:
	default:
		return Identity{}, ErrUnauthenticated("unsupported credential")
	}
	if p.UserID == "" || !validUUID(p.UserID) {
		return Identity{}, ErrUnauthenticated("credential has no user")
	}
	source := authz.SourceJWT
	if p.CredentialType == middleware.CredentialPAT {
		source = authz.SourcePAT
	}
	id := Identity{
		UserID:          p.UserID,
		EffectiveUserID: p.UserID,
		ActorType:       authz.ActorUser,
		Source:          source,
		CredentialType:  string(p.CredentialType),
	}
	var isPlatformAdmin bool
	if err := d.q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM platform_admin WHERE user_id = $1::uuid AND revoked_at IS NULL)`, p.UserID).Scan(&isPlatformAdmin); err != nil {
		return id, withResolutionAudit(ErrInternal(), resolutionAudit{security: true, reason: "platform_admin_lookup_failed"})
	}
	if isPlatformAdmin {
		if strings.TrimSpace(tenantHint) != "" {
			memberships, membershipsErr := d.humanTenants(ctx, p.UserID)
			if membershipsErr != nil {
				return id, withResolutionAudit(ErrInternal(), resolutionAudit{security: true, reason: "tenant_lookup_failed"})
			}
			if tenantID := selectPlatformAdminTenant(tenantHint, memberships); tenantID != "" {
				id.TenantID = tenantID
				return id, nil
			}
		}
		// Without a matching tenant context platform administrators keep their
		// independent global audit view and never bypass tenant isolation.
		return Identity{
			UserID:          p.UserID,
			EffectiveUserID: p.UserID,
			ActorType:       authz.ActorPlatformAdmin,
			Source:          authz.SourcePlatform,
			CredentialType:  string(p.CredentialType),
			PlatformAdmin:   true,
		}, nil
	}
	memberships, membershipsErr := d.humanTenants(ctx, p.UserID)
	if membershipsErr != nil {
		return id, withResolutionAudit(ErrInternal(), resolutionAudit{security: true, reason: "tenant_lookup_failed"})
	}
	tenantID, tenantErr := selectHumanTenant(tenantHint, memberships)
	id.TenantID = tenantID
	if tenantErr != nil {
		return id, tenantErr
	}
	return id, nil
}

// humanTenants reads the caller's active membership tenant ids for selection.
func (d *PGDirectory) humanTenants(ctx context.Context, userID string) ([]string, *Error) {
	var joined string
	err := d.q.QueryRow(ctx, `
		SELECT COALESCE(string_agg(tenant_id::text, ',' ORDER BY tenant_id::text), '')
		FROM tenant_membership
		WHERE user_id = $1::uuid AND status NOT IN ('removed', 'left')
	`, userID).Scan(&joined)
	if err != nil {
		return nil, ErrInternal()
	}
	if joined == "" {
		return nil, nil
	}
	return strings.Split(joined, ","), nil
}

func (d *PGDirectory) LoadAccess(ctx context.Context, id Identity, scope Scope) (Access, *Error) {
	effUser := effectiveUser(id)
	if effUser == "" || !validUUID(effUser) || !validUUID(scope.TenantID) {
		return Access{}, ErrNotFound()
	}
	access := Access{}
	if scope.Kind == ScopeKindTenant {
		var status, role, memStatus string
		err := d.q.QueryRow(ctx, `
			SELECT t.status, COALESCE(tm.role, ''), COALESCE(tm.status, '')
			FROM tenant t
			LEFT JOIN tenant_membership tm ON tm.tenant_id = t.id AND tm.user_id = $2::uuid
			WHERE t.id = $1::uuid
		`, scope.TenantID, effUser).Scan(&status, &role, &memStatus)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Access{}, ErrNotFound()
			}
			return Access{}, ErrInternal()
		}
		access.Tenant = authz.TenantScope{
			TenantID:         scope.TenantID,
			Status:           status,
			Role:             role,
			MembershipStatus: memStatus,
		}
	} else {
		if !validUUID(scope.WorkspaceID) {
			return Access{}, ErrNotFound()
		}
		var tenantID, status, role, memStatus, wsRole string
		err := d.q.QueryRow(ctx, `
			SELECT w.tenant_id::text, t.status, COALESCE(tm.role, ''), COALESCE(tm.status, ''),
			       COALESCE((SELECT m.role FROM member m WHERE m.workspace_id = w.id AND m.user_id = $2::uuid), '')
			FROM workspace w
			JOIN tenant t ON t.id = w.tenant_id
			LEFT JOIN tenant_membership tm ON tm.tenant_id = w.tenant_id AND tm.user_id = $2::uuid
			WHERE w.id = $1::uuid
		`, scope.WorkspaceID, effUser).Scan(&tenantID, &status, &role, &memStatus, &wsRole)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Access{}, ErrNotFound()
			}
			return Access{}, ErrInternal()
		}
		if tenantID != scope.TenantID {
			return Access{}, ErrNotFound()
		}
		access.Tenant = authz.TenantScope{
			TenantID:         tenantID,
			Status:           status,
			Role:             role,
			MembershipStatus: memStatus,
		}
		access.Workspace = authz.WorkspaceScope{WorkspaceID: scope.WorkspaceID, Role: wsRole}
		if scope.Kind == ScopeKindProject {
			if !validUUID(scope.ProjectID) {
				return Access{}, ErrNotFound()
			}
			var wsID, visibility, leadID string
			var legacyAccess, isMember bool
			err := d.q.QueryRow(ctx, `
				SELECT p.workspace_id::text, COALESCE(p.visibility, ''), p.legacy_access,
				       COALESCE(p.lead_id::text, ''),
				       EXISTS(SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = $2::uuid)
				FROM project p
				WHERE p.id = $1::uuid
			`, scope.ProjectID, effUser).Scan(&wsID, &visibility, &legacyAccess, &leadID, &isMember)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return Access{}, ErrNotFound()
				}
				return Access{}, ErrInternal()
			}
			if wsID != scope.WorkspaceID {
				return Access{}, ErrNotFound()
			}
			access.Project = &authz.ProjectScope{
				ProjectID:    scope.ProjectID,
				WorkspaceID:  scope.WorkspaceID,
				Visibility:   visibility,
				LegacyAccess: legacyAccess,
				IsMember:     isMember,
				LeadUserID:   leadID,
			}
		}
	}
	if id.IsAgent() && validUUID(id.AgentID) {
		var agentTenant, workspaceID, scopeType, scopeID, lifecycle, managerID string
		err := d.q.QueryRow(ctx, `
			SELECT COALESCE(tenant_id::text, ''), COALESCE(workspace_id::text, ''),
			       COALESCE(scope_type, ''), COALESCE(scope_id::text, ''),
			       COALESCE(lifecycle_status, ''), COALESCE(manager_user_id::text, '')
			FROM agent
			WHERE id = $1::uuid
		`, id.AgentID).Scan(&agentTenant, &workspaceID, &scopeType, &scopeID, &lifecycle, &managerID)
		if err == nil {
			access.Agent = &authz.AgentScope{
				AgentID:         id.AgentID,
				TenantID:        agentTenant,
				WorkspaceID:     workspaceID,
				ScopeType:       scopeType,
				ScopeID:         scopeID,
				LifecycleStatus: lifecycle,
				ManagerUserID:   managerID,
			}
		}
	}
	return access, nil
}

// compile-time checks
var (
	_ Directory = (*MemoryDirectory)(nil)
	_ Directory = (*PGDirectory)(nil)
)
