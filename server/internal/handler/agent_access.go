package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Agent invocation permission model (MUL-3963).
//
// Two distinct questions, previously conflated in canAccessPrivateAgent:
//
//   - "can this actor SEE / open this agent in the UI"  -> canAccessPrivateAgent
//   - "can this actor TRIGGER a run for this agent"      -> canInvokeAgent
//
// The invoke gate is the security-critical one: a workspace admin must NOT be
// able to invoke someone's private agent (and thereby use that owner's
// Composio/OAuth connections) just because they are an admin. Admin retains
// management + inventory visibility, not the ability to run.
//
// permission_mode drives invoke:
//   - private   -> only the agent owner may invoke; NO admin bypass, NO A2A bypass.
//   - public_to -> the agent_invocation_target allow-list decides:
//       * workspace target -> any workspace member (and workspace-internal
//         agent/system principals) may invoke.
//       * member target    -> only the specific user may invoke.
//       * team target       -> reserved, inert in V1.
//
// A2A is judged by the top-of-chain human originator, never by the immediate
// agent actor: if user U triggers agent A and A @-mentions agent B, B is only
// invocable when U (the originator) is in B's allow-list. This prevents agents
// from forming a channel that bypasses the owner's white-list.

// canInvokeAgent reports whether a run may be enqueued for \`agent\` on behalf of
// the given actor. Judgement is by the *effective invoking user*:
//   - member actor -> the member themselves (actorID)
//   - agent actor  -> the top-of-chain human originator (originatorUserID)
//   - system actor -> the originator when one was resolved, else no user
//
// originatorUserID is the empty string when no human could be attributed. For
// private agents that means "deny" (unless the actor is the owner). For
// public_to agents, a workspace target still admits workspace-internal
// agent/system principals, but member/team targets fail closed without a
// matching human.
func (h *Handler) canInvokeAgent(ctx context.Context, agent db.Agent, actorType, actorID, originatorUserID, workspaceID string) bool {
	return h.invokeAgentError(ctx, agent, actorType, actorID, originatorUserID, workspaceID) == nil
}

// canInvokeAgentWithQueries is canInvokeAgent on q, for a caller that holds a
// transaction.
func canInvokeAgentWithQueries(ctx context.Context, q *db.Queries, agent db.Agent, actorType, actorID, originatorUserID, workspaceID string) bool {
	allowed, err := agentinvoke.Check(ctx, q, agent, actorType, actorID, originatorUserID, workspaceID)
	if err == nil && allowed {
		return true
	}
	if actorType != "member" && originatorUserID == "" {
		slog.WarnContext(ctx, "agent invoke denied: delegation chain carries no human originator",
			"agent_id", uuidToString(agent.ID),
			"agent_permission_mode", agent.PermissionMode,
			"actor_type", actorType,
			"actor_id", actorID,
			"workspace_id", workspaceID,
		)
	}
	return false
}

// invokeAgentError is the error-aware form of canInvokeAgent. Lifecycle
// refusals carry stable authz codes (409 agent_paused / agent_archived) while
// scope and invocation-permission denials stay deliberately generic.
func (h *Handler) invokeAgentError(ctx context.Context, agent db.Agent, actorType, actorID, originatorUserID, workspaceID string) *authz.Error {
	if err := agentLifecycleError(agent); err != nil {
		return err
	}
	allowed := h.invokeAgentDecision(ctx, agent, actorType, actorID, originatorUserID, workspaceID)
	if allowed {
		return nil
	}
	if actorType != "member" && originatorUserID == "" {
		// MUL-6490: the wire reason stays the deliberately generic
		// invocation_not_allowed (dispatch/reason.go — it must not reveal whether a
		// target exists), which leaves the one denial a workspace CAN fix looking
		// identical to a plain permission error. Name the root cause here, where
		// only operators read it: the chain reached this gate with no human at its
		// top, so member-scoped allow-lists could not match anyone. Without this
		// line the reported failure mode (a broken originator chain N hops back)
		// was only diagnosable by querying agent_task_queue directly.
		slog.WarnContext(ctx, "agent invoke denied: delegation chain carries no human originator",
			"agent_id", uuidToString(agent.ID),
			"agent_permission_mode", agent.PermissionMode,
			"actor_type", actorType,
			"actor_id", actorID,
			"workspace_id", workspaceID,
		)
	}
	return authz.ErrForbidden
}

func agentLifecycleError(agent db.Agent) *authz.Error {
	switch agent.LifecycleStatus {
	case "", authz.AgentLifecycleActive:
		return nil
	case authz.AgentLifecycleArchived:
		return authz.ErrAgentArchived
	default:
		return authz.ErrAgentPaused
	}
}

// writeAgentLifecycleFailure writes the stable 409 envelope for paused,
// suspended, pending-transfer or archived agents. It reports whether err was
// one of those lifecycle refusals so callers can keep their existing generic
// invocation-denied response for permission/scope failures.
func writeAgentLifecycleFailure(w http.ResponseWriter, err *authz.Error) bool {
	if err == nil || (err.Code != authz.ErrAgentPaused.Code && err.Code != authz.ErrAgentArchived.Code) {
		return false
	}
	writeJSON(w, err.Status, map[string]any{
		"code":        err.Code,
		"error":       err.Message,
		"reason_code": err.Code,
	})
	return true
}

// invokeAgentDecision is canInvokeAgent's pure verdict, without the denial log.
func (h *Handler) invokeAgentDecision(ctx context.Context, agent db.Agent, actorType, actorID, originatorUserID, workspaceID string) bool {
	allowed, err := agentinvoke.Check(ctx, h.Queries, agent, actorType, actorID, originatorUserID, workspaceID)
	return err == nil && allowed
}

// agentReadPrincipal is one human behind a request. A member request has one
// principal (the member); an agent task token has every person behind its run
// (runtime owner, agent owner, originator and accountable user).
type agentReadPrincipal struct {
	userID string
	role   string
}

// agentReadViewer is the human identity (or set of identities) a read request
// acts as. Member requests act as the member alone. Agent task tokens act as
// the intersection of every principal behind the live task: each principal
// must satisfy the ownership scope and visibility rules, and the effective
// workspace role is the lowest role among them (capped at member when no human
// triggered the run).
type agentReadViewer struct {
	userID     string
	role       string
	principals []agentReadPrincipal
	agentActor bool
	agentID    string
}

// workspaceRoleRank orders workspace roles. Unknown roles rank below every
// known role so a role cap fails closed.
func workspaceRoleRank(role string) int {
	switch role {
	case "owner":
		return 4
	case "admin":
		return 3
	case "member":
		return 2
	case "guest":
		return 1
	default:
		return 0
	}
}

func isKnownWorkspaceRole(role string) bool {
	switch role {
	case "owner", "admin", "member", "guest":
		return true
	}
	return false
}

// lowerWorkspaceRole returns the lower of two workspace roles. Unknown roles
// rank below every known role so a role cap fails closed.
func lowerWorkspaceRole(a, b string) string {
	if workspaceRoleRank(a) <= workspaceRoleRank(b) {
		return a
	}
	return b
}

// agentTaskActorRun resolves the live task and agent behind an agent actor and
// returns the middleware TaskRun context that bounds the run. It verifies the
// task is bound to this agent and workspace and is not terminal; missing,
// mismatched or unverifiable context fails closed. TaskRun is the run's
// authoritative principal set: runtime owner, agent owner, originator and
// accountable user.
func (h *Handler) agentTaskActorRun(r *http.Request, actorID, workspaceID string) (db.AgentTaskQueue, db.Agent, middleware.TaskRun, bool) {
	ctx := r.Context()
	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
	}
	task, ok := h.taskFromRequestHeader(r)
	if !ok || task.AgentID != actorUUID || isTerminalTaskStatus(task.Status) {
		return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: actorUUID, WorkspaceID: wsUUID})
	if err != nil {
		return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
	}

	var run middleware.TaskRun
	if ctxRun, ok := middleware.TaskRunFromContext(ctx); ok {
		run = ctxRun
	} else if resolved, ok := h.taskRun(r); ok {
		run = resolved
	} else {
		runtimeOwnerID, err := util.ParseUUID(requestUserID(r))
		if err != nil {
			return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
		}
		run = middleware.NewTaskRun(runtimeOwnerID, agent.OwnerID, task.OriginatorUserID, task.AccountableUserID)
	}
	if !run.RuntimeOwnerID.Valid {
		return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
	}
	// A task token authenticates as its runtime owner, but recordForTrigger
	// moves RequireTrigger/PreferTrigger requests onto the run's trigger and
	// rewrites X-User-ID to them. The TaskRun context keeps the original
	// runtime owner, so accept either that owner or the trigger the run was
	// recorded for; any other identity disagreement fails closed.
	requestUser, err := util.ParseUUID(requestUserID(r))
	if err != nil || (run.RuntimeOwnerID != requestUser && !run.RecordsFor(requestUser)) {
		return db.AgentTaskQueue{}, db.Agent{}, middleware.TaskRun{}, false
	}
	return task, agent, run, true
}

// agentReadPrincipals resolves every principal behind an agent run and the
// effective workspace role. Principal membership must exist for all of them:
// any non-member or failed lookup fails closed. The effective role is the
// lowest among TaskRun.People (capped at member when the run has no human
// originator, matching TaskRun.CapRole) and all principals, so an admin agent
// owner or runtime owner cannot lend admin privileges to a lower-role caller.
func (h *Handler) agentReadPrincipals(ctx context.Context, workspaceID string, agent db.Agent, task db.AgentTaskQueue, run middleware.TaskRun) ([]agentReadPrincipal, string, bool) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return nil, "", false
	}
	seen := map[[16]byte]bool{}
	var ids []pgtype.UUID
	add := func(id pgtype.UUID) {
		if !id.Valid || seen[id.Bytes] {
			return
		}
		seen[id.Bytes] = true
		ids = append(ids, id)
	}
	add(run.RuntimeOwnerID)
	for _, person := range run.People() {
		add(person)
	}
	// projectaccess.RunPrincipals adds the run's human trigger (falling back to
	// accountable) and the current agent owner, matching the rest of the
	// codebase's two-principal data-access rule.
	for _, person := range projectaccess.RunPrincipals(task, agent.OwnerID) {
		add(person)
	}
	if len(ids) == 0 {
		return nil, "", false
	}

	members := make(map[[16]byte]db.Member, len(ids))
	principals := make([]agentReadPrincipal, 0, len(ids))
	for _, id := range ids {
		member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID:      id,
			WorkspaceID: wsUUID,
		})
		if err != nil || !isKnownWorkspaceRole(member.Role) {
			return nil, "", false
		}
		members[id.Bytes] = member
		principals = append(principals, agentReadPrincipal{userID: uuidToString(id), role: member.Role})
	}
	runtimeMember, ok := members[run.RuntimeOwnerID.Bytes]
	if !ok {
		return nil, "", false
	}
	capped, err := run.CapRole(ctx, h.Queries, runtimeMember)
	if err != nil || !isKnownWorkspaceRole(capped.Role) {
		return nil, "", false
	}
	effectiveRole := capped.Role
	for _, principal := range principals {
		effectiveRole = lowerWorkspaceRole(effectiveRole, principal.role)
	}
	return principals, effectiveRole, true
}

// agentReadViewerForRequest maps the resolved actor onto the effective human
// identity for read access. Members act as themselves. Agent actors act as the
// intersection of all principals behind the live task: every principal must be
// a workspace member and satisfy the target's scope/visibility rules, and the
// effective role is the lowest role among them (capped at member when no human
// triggered the run). Anything unresolvable fails closed.
func (h *Handler) agentReadViewerForRequest(r *http.Request, actorType, actorID, workspaceID, memberRole string) (agentReadViewer, bool) {
	ctx := r.Context()
	switch actorType {
	case "member":
		if actorID == "" {
			return agentReadViewer{}, false
		}
		role := memberRole
		if role == "" {
			if member, ok := ctxMember(ctx); ok && uuidToString(member.UserID) == actorID {
				role = member.Role
			}
		}
		if role == "" {
			if member, err := h.getWorkspaceMember(ctx, actorID, workspaceID); err == nil {
				role = member.Role
			}
		}
		return agentReadViewer{userID: actorID, role: role}, true
	case "agent":
		task, agent, run, ok := h.agentTaskActorRun(r, actorID, workspaceID)
		if !ok {
			return agentReadViewer{}, false
		}
		principals, role, ok := h.agentReadPrincipals(ctx, workspaceID, agent, task, run)
		if !ok {
			return agentReadViewer{}, false
		}
		primary := uuidToString(run.OriginatorID)
		if primary == "" {
			primary = uuidToString(run.AccountableID)
		}
		if primary == "" {
			primary = uuidToString(run.RuntimeOwnerID)
		}
		return agentReadViewer{
			userID:     primary,
			role:       role,
			principals: principals,
			agentActor: true,
			agentID:    actorID,
		}, true
	default:
		return agentReadViewer{}, false
	}
}

// agentViewerScopeAllows requires every principal behind the request to satisfy
// the agent's ownership scope. Personal binding, project membership and tenant
// membership are therefore an intersection, not a property of one caller.
func (h *Handler) agentViewerScopeAllows(ctx context.Context, agent db.Agent, viewer agentReadViewer, workspaceID string) bool {
	return h.agentViewerScopeAllowsAccess(ctx, agentAccessFromAgent(agent), viewer, workspaceID)
}

func (h *Handler) agentViewerScopeAllowsAccess(ctx context.Context, agent agentAccessProjection, viewer agentReadViewer, workspaceID string) bool {
	if !viewer.agentActor {
		if viewer.userID == "" {
			return false
		}
		return h.canAccessAgentScope(ctx, agent, viewer.userID, workspaceID)
	}
	if len(viewer.principals) == 0 {
		return false
	}
	for _, principal := range viewer.principals {
		if !h.canAccessAgentScope(ctx, agent, principal.userID, workspaceID) {
			return false
		}
	}
	return true
}

// canAccessPrivateAgent gates the VIEW surfaces (list/detail navigation, chat
// transcript read, task-cancel authorization). It is NOT the trigger gate —
// see canInvokeAgent for that.
//
// Rules:
//   - the agent owner always passes.
//   - workspace owner/admin pass (governance / inventory visibility retained),
//     except for personal-scope agents, which remain bound-user only.
//   - a regular member passes for a public_to agent only when they hit a
//     workspace or member target; private agents stay owner+admin only.
//   - agent actors are judged as the intersection of every principal behind the
//     live task (runtime owner, agent owner, originator, accountable user)
//     under these same rules, with the effective role capped at the lowest
//     principal (and member when no human triggered the run). Missing task
//     context fails closed. An agent may still read itself when all principals
//     pass the ownership-scope check.
func (h *Handler) canAccessPrivateAgent(r *http.Request, agent db.Agent, actorType, actorID, workspaceID string) bool {
	ctx := r.Context()
	view := agentAccessFromAgent(agent)
	viewer, ok := h.agentReadViewerForRequest(r, actorType, actorID, workspaceID, "")
	if !ok {
		return false
	}
	if viewer.agentActor {
		if !h.agentViewerScopeAllowsAccess(ctx, view, viewer, workspaceID) {
			return false
		}
		if viewer.agentID == uuidToString(agent.ID) {
			return true
		}
		// The effective role is the lowest of every run principal: an admin
		// agent owner or runtime owner cannot lend admin visibility to a
		// lower-role originator or accountable user.
		if roleAllowed(viewer.role, "owner", "admin") {
			return true
		}
		ownerID := uuidToString(agent.OwnerID)
		if agent.PermissionMode != "public_to" {
			for _, principal := range viewer.principals {
				if principal.userID != ownerID {
					return false
				}
			}
			return len(viewer.principals) > 0
		}
		targets, err := h.Queries.ListAgentInvocationTargets(ctx, agent.ID)
		if err != nil {
			return false
		}
		for _, principal := range viewer.principals {
			if principal.userID == ownerID {
				continue
			}
			if !memberHitsInvocationTargets(targets, principal.userID) {
				return false
			}
		}
		return true
	}
	// Ownership scope is enforced before the owner/admin shortcuts: a personal
	// agent is readable only by the user it is bound to, never by a workspace
	// admin, and project/tenant agents require the corresponding membership.
	if !h.canAccessAgentScope(ctx, view, viewer.userID, workspaceID) {
		return false
	}
	if uuidToString(agent.OwnerID) == viewer.userID {
		return true
	}
	role := viewer.role
	if role == "" {
		member, err := h.getWorkspaceMember(ctx, viewer.userID, workspaceID)
		if err != nil {
			return false
		}
		role = member.Role
	}
	if roleAllowed(role, "owner", "admin") {
		return true
	}
	if agent.PermissionMode != "public_to" {
		return false
	}
	targets, err := h.Queries.ListAgentInvocationTargets(ctx, agent.ID)
	if err != nil {
		return false
	}
	return memberHitsInvocationTargets(targets, viewer.userID)
}

// agentVisibleToViewer is the list/aggregation equivalent of
// canAccessPrivateAgent. It applies the same ownership-scope, self-agent and
// visibility rules so agent actors cannot bypass personal/project/tenant
// boundaries through workspace-wide reads. Every principal behind an agent
// run must satisfy both the scope and visibility checks.
func (h *Handler) agentVisibleToViewer(ctx context.Context, agent db.Agent, targets []db.AgentInvocationTarget, viewer agentReadViewer, workspaceID string) bool {
	return h.agentVisibleToViewerAccess(ctx, agentAccessFromAgent(agent), targets, viewer, workspaceID)
}

// agentVisibleToViewerAccess is agentVisibleToViewer over the slim access
// projection.
func (h *Handler) agentVisibleToViewerAccess(ctx context.Context, agent agentAccessProjection, targets []db.AgentInvocationTarget, viewer agentReadViewer, workspaceID string) bool {
	if viewer.agentActor {
		if !h.agentViewerScopeAllowsAccess(ctx, agent, viewer, workspaceID) {
			return false
		}
		if viewer.agentID == uuidToString(agent.ID) {
			return true
		}
		for _, principal := range viewer.principals {
			if !memberAllowedToViewAgentAccess(agent, targets, principal.userID, viewer.role) {
				return false
			}
		}
		return len(viewer.principals) > 0
	}
	if !h.canAccessAgentScope(ctx, agent, viewer.userID, workspaceID) {
		return false
	}
	if uuidToString(agent.OwnerID) == viewer.userID {
		return true
	}
	role := viewer.role
	if role == "" {
		member, err := h.getWorkspaceMember(ctx, viewer.userID, workspaceID)
		if err != nil {
			return false
		}
		role = member.Role
	}
	return memberAllowedToViewAgentAccess(agent, targets, viewer.userID, role)
}

// requireAgentViewAccess writes the standard 403 when the request cannot view
// the agent and reports whether it may continue.
func (h *Handler) requireAgentViewAccess(w http.ResponseWriter, r *http.Request, agent db.Agent) bool {
	workspaceID := uuidToString(agent.WorkspaceID)
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if !h.canAccessPrivateAgent(r, agent, actorType, actorID, workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return false
	}
	return true
}

// canAccessAgentScope checks the caller's relationship to the agent's
// ownership scope. Workspace membership is already enforced by the route
// guard; this narrows personal/project/tenant agents to their authorized set.
func (h *Handler) canAccessAgentScope(ctx context.Context, agent agentAccessProjection, userID, workspaceID string) bool {
	scopeType := agent.ScopeType
	if scopeType == "" {
		scopeType = authz.ScopeWorkspace
	}
	uid, uidErr := util.ParseUUID(userID)
	switch scopeType {
	case authz.ScopePersonal:
		target := uuidToString(agent.ScopeID)
		if target == "" {
			target = uuidToString(agent.OwnerID)
		}
		return userID != "" && target == userID
	case authz.ScopeWorkspace:
		scopeID := uuidToString(agent.ScopeID)
		if scopeID == "" || scopeID == workspaceID {
			return true
		}
		if uidErr != nil {
			return false
		}
		wsID, err := util.ParseUUID(scopeID)
		if err != nil {
			return false
		}
		_, err = h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: uid, WorkspaceID: wsID})
		return err == nil
	case authz.ScopeProject:
		if uidErr != nil || !agent.ScopeID.Valid {
			return false
		}
		ids, err := h.Queries.ListProjectMemberUserIDs(ctx, db.ListProjectMemberUserIDsParams{ProjectID: agent.ScopeID, WorkspaceID: agent.WorkspaceID})
		if err != nil {
			return false
		}
		for _, id := range ids {
			if id.Valid && id.Bytes == uid.Bytes {
				return true
			}
		}
		return false
	case authz.ScopeTenant:
		if uidErr != nil {
			return false
		}
		tctx, err := h.Queries.GetWorkspaceTenantContext(ctx, db.GetWorkspaceTenantContextParams{ID: agent.WorkspaceID, UserID: uid})
		if err != nil {
			return false
		}
		if agent.TenantID.Valid && agent.TenantID.Bytes != tctx.TenantID.Bytes {
			return false
		}
		return tctx.TenantStatus == authz.TenantActive && tctx.MembershipStatus == authz.MembershipActive
	default:
		return false
	}
}

// memberHitsInvocationTargets is the pure predicate deciding whether a regular
// member is on a public_to agent's allow-list, used by both the single-agent
// view gate and the ListAgents batch filter. A workspace target admits any
// member; a member target admits the matching user; team targets are inert.
func memberHitsInvocationTargets(targets []db.AgentInvocationTarget, userID string) bool {
	for _, t := range targets {
		switch t.TargetType {
		case "workspace":
			return true
		case "member":
			if uuidToString(t.TargetID) == userID {
				return true
			}
		}
	}
	return false
}

// agentAccessProjection is the slim projection visibility checks read. The
// full agent row carries instructions, mcp_config and custom_env in TOAST,
// which these request paths never use.
type agentAccessProjection struct {
	ID              pgtype.UUID
	OwnerID         pgtype.UUID
	WorkspaceID     pgtype.UUID
	TenantID        pgtype.UUID
	ScopeID         pgtype.UUID
	ScopeType       string
	LifecycleStatus string
	PermissionMode  string
	Kind            string
	ArchivedAt      pgtype.Timestamptz
}

func agentAccessFromAgent(agent db.Agent) agentAccessProjection {
	return agentAccessProjection{
		ID:              agent.ID,
		OwnerID:         agent.OwnerID,
		WorkspaceID:     agent.WorkspaceID,
		TenantID:        agent.TenantID,
		ScopeID:         agent.ScopeID,
		ScopeType:       agent.ScopeType,
		LifecycleStatus: agent.LifecycleStatus,
		PermissionMode:  agent.PermissionMode,
		Kind:            agent.Kind,
		ArchivedAt:      agent.ArchivedAt,
	}
}

func agentAccessFromUserRows(rows []db.ListAgentAccessRowsRow) []agentAccessProjection {
	agents := make([]agentAccessProjection, len(rows))
	for i, row := range rows {
		agents[i] = agentAccessProjection{
			ID:              row.ID,
			OwnerID:         row.OwnerID,
			WorkspaceID:     row.WorkspaceID,
			TenantID:        row.TenantID,
			ScopeID:         row.ScopeID,
			ScopeType:       row.ScopeType,
			LifecycleStatus: row.LifecycleStatus,
			PermissionMode:  row.PermissionMode,
			Kind:            row.Kind,
			ArchivedAt:      row.ArchivedAt,
		}
	}
	return agents
}

func agentAccessFromAnyKindRows(rows []db.ListAgentAccessRowsAnyKindRow) []agentAccessProjection {
	agents := make([]agentAccessProjection, len(rows))
	for i, row := range rows {
		agents[i] = agentAccessProjection{
			ID:              row.ID,
			OwnerID:         row.OwnerID,
			WorkspaceID:     row.WorkspaceID,
			TenantID:        row.TenantID,
			ScopeID:         row.ScopeID,
			ScopeType:       row.ScopeType,
			LifecycleStatus: row.LifecycleStatus,
			PermissionMode:  row.PermissionMode,
			Kind:            row.Kind,
			ArchivedAt:      row.ArchivedAt,
		}
	}
	return agents
}

// memberAllowedToViewAgentAccess is the ListAgents / aggregation filter
// predicate over the slim access projection. Workspace owner/admin and the
// agent owner see everything; a regular member sees a public_to agent only
// when on its allow-list, and never sees other members' private agents.
func memberAllowedToViewAgentAccess(agent agentAccessProjection, targets []db.AgentInvocationTarget, userID, role string) bool {
	// A personal-scope agent is visible only to the user it is bound to, even
	// when its invocation mode is public_to and even to workspace admins.
	if agent.ScopeType == authz.ScopePersonal {
		target := uuidToString(agent.ScopeID)
		if target == "" {
			target = uuidToString(agent.OwnerID)
		}
		return userID != "" && target == userID
	}
	if roleAllowed(role, "owner", "admin") {
		return true
	}
	if uuidToString(agent.OwnerID) == userID {
		return true
	}
	if agent.PermissionMode != "public_to" {
		return false
	}
	return memberHitsInvocationTargets(targets, userID)
}

// memberAllowedToViewAgent is the full-row wrapper used by callers that
// already hold full agent rows (for example the ListAgents response builder).
func memberAllowedToViewAgent(agent db.Agent, targets []db.AgentInvocationTarget, userID, role string) bool {
	return memberAllowedToViewAgentAccess(agentAccessFromAgent(agent), targets, userID, role)
}

// invokeOriginatorFromRequest resolves the top-of-chain human user id for an
// invocation initiated over HTTP. Members are their own originator; agent
// actors inherit the originator from the task named by the X-Task-ID header
// (set by the CLI on every request), matching
// TaskService.resolveOriginatorFromTriggerComment. Returns "" when no human
// can be attributed — canInvokeAgent then fails closed for member/team targets.
//
// A TERMINAL task lends nothing (MUL-6951, Elon review). A run represents its
// human only while it is live: once the task is completed / failed / cancelled,
// the work that human authorized is over. Task-token revocation at the terminal
// transition is the primary guard, but it is best-effort and explicitly non-fatal
// on failure (TaskService, MUL-2600) with a 24h token expiry behind it, so a
// revocation that fails would otherwise leave a window in which a finished run
// keeps spending a member's invoke rights. This check closes that window at the
// authorization boundary rather than the auth boundary, so a terminal task can
// still complete ordinary API work (posting its final comment) without being able
// to start new work as its human.
func (h *Handler) invokeOriginatorFromRequest(r *http.Request, actorType, actorID string) string {
	return invokeOriginatorWithQueries(r, h.Queries, actorType, actorID)
}

// invokeOriginatorWithQueries is invokeOriginatorFromRequest on q, for a caller
// that holds a transaction.
func invokeOriginatorWithQueries(r *http.Request, q *db.Queries, actorType, actorID string) string {
	if actorType == "member" {
		return actorID
	}
	if actorType == "agent" {
		if task, ok := taskFromRequestHeader(r, q); ok {
			return uuidToString(lentOriginator(task))
		}
	}
	return ""
}

// lentOriginator is the human a run may still act for: its originator while it
// is live, nobody once it is terminal.
func lentOriginator(task db.AgentTaskQueue) pgtype.UUID {
	if isTerminalTaskStatus(task.Status) {
		return pgtype.UUID{}
	}
	return task.OriginatorUserID
}

// issueRunActor names who an issue write starts a run for: the member, or the
// run an agent wrote from. Resolve it once per write and pass it to the decision,
// the enqueue and the response: the run can end in between, and they must all
// judge the same human. An agent whose run cannot be read lends nobody.
func (h *Handler) issueRunActor(r *http.Request, actorType, actorID string) service.RunActor {
	if actorType != "agent" {
		return service.RunActor{UserID: memberActorUserID(actorType, actorID)}
	}
	run := &service.ActingRun{}
	if task, ok := taskFromRequestHeader(r, h.Queries); ok {
		run.TaskID = task.ID
		run.OriginatorUserID = lentOriginator(task)
		run.AccountableUserID = task.AccountableUserID
	}
	return service.RunActor{Run: run}
}

// requestRepresentsUser reports whether a request may reach data private to
// userID. Human credentials (JWT, mul_ PAT) carry no X-Actor-Source and always
// do. A task token carries its runtime owner's user id whoever triggered the
// run, so it qualifies only for a live task that this same user started, with
// an agent they own, on a runtime they still own.
//
// A missing task or runtime is a plain (false, nil); any other lookup error is
// returned so the caller can tell an outage from a denial.
func (h *Handler) requestRepresentsUser(r *http.Request, userID string, workspaceID pgtype.UUID) (bool, error) {
	switch r.Header.Get("X-Actor-Source") {
	case "":
		return true, nil
	case "task_token":
	default:
		return false, nil
	}
	notFound := func(err error) (bool, error) {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	taskID, err := util.ParseUUID(r.Header.Get("X-Task-ID"))
	if err != nil {
		return false, nil
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil {
		return notFound(err)
	}
	if isTerminalTaskStatus(task.Status) ||
		!task.OriginatorUserID.Valid || uuidToString(task.OriginatorUserID) != userID ||
		uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") {
		return false, nil
	}
	if run, ok := h.taskRun(r); !ok || !run.ActsAs(task.OriginatorUserID) {
		return false, nil
	}
	runtime, err := h.Queries.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
		ID: task.RuntimeID, WorkspaceID: workspaceID,
	})
	if err != nil {
		return notFound(err)
	}
	return runtime.OwnerID.Valid && uuidToString(runtime.OwnerID) == userID, nil
}

// isTerminalTaskStatus reports whether a task has finished, in any of the three
// ways it can. Mirrors the agent_task_queue status CHECK constraint; a status the
// constraint does not know is treated as NOT terminal so an added in-flight state
// keeps working (an added terminal state would need adding here, which the invoke
// gate's fail-closed default makes visible rather than silent).
func isTerminalTaskStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled":
		return true
	}
	return false
}

// commentSourceTaskID returns the agent's currently-executing task (from the
// server-trusted X-Task-ID header), else an invalid UUID. This is the exact
// lineage CreateComment stamps onto source_task_id, so an edit re-stamps what a
// fresh authoring of the same content would have stamped and the two resolvers
// can never disagree (MUL-6490).
//
// The task is NOT required to be running on the edited comment's issue: the
// stamp records "which run wrote this", and a run may legitimately write on
// another issue. That is safe for the invoke gate because the gate keys on the
// task's own originator (MUL-6951) — a human who already holds those rights —
// rather than on a same-issue binding standing in for one.
func (h *Handler) commentSourceTaskID(r *http.Request) pgtype.UUID {
	task, ok := taskFromRequestHeader(r, h.Queries)
	if !ok {
		return pgtype.UUID{}
	}
	return task.ID
}

// taskFromRequestHeader resolves the agent's currently-executing task from the
// X-Task-ID header using the handler's queries.
func (h *Handler) taskFromRequestHeader(r *http.Request) (db.AgentTaskQueue, bool) {
	return taskFromRequestHeader(r, h.Queries)
}

// taskFromRequestHeader resolves the agent's currently-executing task from the
// X-Task-ID header (set by the CLI on every request). Returns ok=false when the
// header is absent, malformed, or names no existing task.
func taskFromRequestHeader(r *http.Request, q *db.Queries) (db.AgentTaskQueue, bool) {
	taskIDHeader := r.Header.Get("X-Task-ID")
	if taskIDHeader == "" {
		return db.AgentTaskQueue{}, false
	}
	taskUUID, err := util.ParseUUID(taskIDHeader)
	if err != nil {
		return db.AgentTaskQueue{}, false
	}
	task, err := q.GetAgentTask(r.Context(), taskUUID)
	if err != nil {
		return db.AgentTaskQueue{}, false
	}
	return task, true
}

// accessibleAgentIDs returns the set of agent IDs in the workspace the actor
// is allowed to see, for use by workspace-wide aggregation endpoints
// (run counts, activity histograms, task snapshots) that need to filter out
// private / non-allow-listed agents the member can't access. Returns nil and
// false on error.
//
// Visibility checks only need identity, ownership and permission mode, so this
// reads the slim access projection and skips the invocation-target lookup for
// privileged actors and private agents.
func (h *Handler) accessibleAgentIDs(ctx context.Context, workspaceID, actorType, actorID, role string) (map[string]struct{}, bool) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return nil, false
	}
	rows, err := h.Queries.ListAgentAccessRows(ctx, wsUUID)
	if err != nil {
		return nil, false
	}
	agents := agentAccessFromUserRows(rows)
	var targetsByAgent map[string][]db.AgentInvocationTarget
	if actorType == "member" {
		var ok bool
		if targetsByAgent, ok = h.loadVisibilityTargets(ctx, agents, actorID, role); !ok {
			return nil, false
		}
	}
	allowed := make(map[string]struct{}, len(agents))
	for _, a := range agents {
		if actorType == "member" {
			if !h.canAccessAgentScope(ctx, a, actorID, workspaceID) ||
				!memberAllowedToViewAgentAccess(a, targetsByAgent[uuidToString(a.ID)], actorID, role) {
				continue
			}
		}
		allowed[uuidToString(a.ID)] = struct{}{}
	}
	return allowed, true
}

// accessibleAgentIDsForRequest is the request-aware production entry point. It
// resolves the effective viewer (including an agent actor's live task
// principals) before reading the workspace agent set. Agent actors whose task
// context cannot be resolved fail closed to an empty set.
func (h *Handler) accessibleAgentIDsForRequest(r *http.Request, workspaceID, actorType, actorID, role string) (map[string]struct{}, bool) {
	ctx := r.Context()
	if _, err := util.ParseUUID(workspaceID); err != nil {
		return nil, false
	}
	viewer, ok := h.agentReadViewerForRequest(r, actorType, actorID, workspaceID, role)
	if !ok {
		if actorType == "agent" {
			return map[string]struct{}{}, true
		}
		return nil, false
	}
	return h.accessibleAgentIDsForViewer(ctx, workspaceID, viewer)
}

// accessibleAgentIDsForViewer applies the already-resolved effective viewer to
// the workspace's visible agent set. Aggregation handlers preflight the viewer
// before querying and reuse this so no workspace-wide read runs ahead of the
// effective-user check.
func (h *Handler) accessibleAgentIDsForViewer(ctx context.Context, workspaceID string, viewer agentReadViewer) (map[string]struct{}, bool) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return nil, false
	}
	agents, err := h.listAllAgentsForWorkspaceIn(ctx, wsUUID)
	if err != nil {
		return nil, false
	}
	targetsByAgent, ok := h.loadInvocationTargetsByAgent(ctx, agents)
	if !ok {
		return nil, false
	}
	allowed := make(map[string]struct{}, len(agents))
	for _, a := range agents {
		if !h.agentVisibleToViewer(ctx, a, targetsByAgent[uuidToString(a.ID)], viewer, workspaceID) {
			continue
		}
		allowed[uuidToString(a.ID)] = struct{}{}
	}
	return allowed, true
}

// preflightWorkspaceAgentAggregate validates the effective user, workspace
// membership and project access, and resolves the visible agent set before any
// workspace-wide aggregation query runs. Any unresolvable identity or project
// access fails closed instead of returning data through a fallback path.
func (h *Handler) preflightWorkspaceAgentAggregate(w http.ResponseWriter, r *http.Request, workspaceID string, member db.Member) (map[string]struct{}, projectaccess.Hidden, bool) {
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	viewer, ok := h.agentReadViewerForRequest(r, actorType, actorID, workspaceID, member.Role)
	if !ok {
		writeError(w, http.StatusForbidden, "you do not have access to this agent list")
		return nil, projectaccess.Hidden{}, false
	}
	hidden, ok := h.requestHiddenProjects(w, r, workspaceID)
	if !ok {
		return nil, projectaccess.Hidden{}, false
	}
	allowed, ok := h.accessibleAgentIDsForViewer(r.Context(), workspaceID, viewer)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		return nil, projectaccess.Hidden{}, false
	}
	return allowed, hidden, true
}

// restrictedAgentIDs returns the ids of agents that EXIST in the workspace but
// must not be named to this actor. Aggregation endpoints that cannot simply drop
// a row (the dashboard rollups, whose per-agent totals have to keep reconciling
// with the workspace-level series rendered beside them) use it to fold those
// agents onto a single sentinel instead.
//
// Two populations land in the set, for two different reasons:
//
//  1. Every `kind != "user"` agent — the hidden execution carriers behind agent
//     builder sessions. These are restricted for EVERYONE, owner and admin
//     included: no list endpoint returns them (ListAgents / ListAllAgents filter
//     on kind), so no client can ever resolve one to a name, yet they run real
//     tasks and book real usage that the rollups aggregate all the same. Left
//     alone they surface as a bare UUID whose spend and failure profile belong
//     to whoever opened that builder session.
//  2. Every user agent the actor may not view, including agents outside the
//     actor's ownership scope. Workspace owners/admins keep workspace-scope
//     inventory visibility, but personal/project/tenant scope still restricts
//     them, so this check runs for every actor instead of trusting a role
//     shortcut.
//
// Hard-deleted agents are deliberately NOT in the set: they are already absent
// from the agent table, have no visibility left to protect, and the dashboard
// renders them as their own "deleted agents" bucket — folding them in here
// would relabel a real deletion as a permission boundary.
//
// Because of (1) this always reads the agent table. An actor with unresolvable
// viewer context (including an agent actor without a valid live task) has
// every user agent restricted.
// restrictedAgentIDs uses the slim any-kind access projection. A member sees a
// user agent unless ownership/scope/visibility excludes it; privileged roles
// still skip the invocation-target lookup. Non-user agents are always
// restricted so their hidden execution carriers are never named.
func (h *Handler) restrictedAgentIDs(ctx context.Context, workspaceID, actorType, actorID, role string) (map[string]struct{}, bool) {
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return nil, false
	}
	rows, err := h.Queries.ListAgentAccessRowsAnyKind(ctx, wsUUID)
	if err != nil {
		return nil, false
	}
	agents := agentAccessFromAnyKindRows(rows)

	judgeUserAgents := actorType == "member"
	var targetsByAgent map[string][]db.AgentInvocationTarget
	if judgeUserAgents {
		var ok bool
		if targetsByAgent, ok = h.loadVisibilityTargets(ctx, agents, actorID, role); !ok {
			return nil, false
		}
	}

	restricted := make(map[string]struct{})
	for _, a := range agents {
		if a.Kind == "user" {
			if !judgeUserAgents ||
				(h.canAccessAgentScope(ctx, a, actorID, workspaceID) &&
					memberAllowedToViewAgentAccess(a, targetsByAgent[uuidToString(a.ID)], actorID, role)) {
				continue
			}
		}
		restricted[uuidToString(a.ID)] = struct{}{}
	}
	return restricted, true
}

// restrictedAgentIDsForRequest is the request-aware production entry point. It
// resolves the effective viewer first: an agent actor without a valid live task
// has every user agent restricted instead of leaking aggregation buckets.
func (h *Handler) restrictedAgentIDsForRequest(r *http.Request, workspaceID, actorType, actorID, role string) (map[string]struct{}, bool) {
	ctx := r.Context()
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return nil, false
	}
	agents, err := h.listAllAgentsAnyKindForWorkspaceIn(ctx, wsUUID)
	if err != nil {
		return nil, false
	}

	viewer, viewerOK := h.agentReadViewerForRequest(r, actorType, actorID, workspaceID, role)
	var targetsByAgent map[string][]db.AgentInvocationTarget
	if viewerOK {
		var ok bool
		if targetsByAgent, ok = h.loadInvocationTargetsByAgent(ctx, agents); !ok {
			return nil, false
		}
	}

	restricted := make(map[string]struct{})
	for _, a := range agents {
		if a.Kind == "user" {
			if viewerOK &&
				h.agentVisibleToViewer(ctx, a, targetsByAgent[uuidToString(a.ID)], viewer, workspaceID) {
				continue
			}
		}
		restricted[uuidToString(a.ID)] = struct{}{}
	}
	return restricted, true
}

// loadVisibilityTargets loads invocation targets only for agents whose
// visibility actually depends on them: a plain member (not owner/admin) and a
// public_to agent they do not own. Everything else is decided by role,
// ownership or permission_mode alone, so privileged callers and private agents
// skip the target query entirely.
func (h *Handler) loadVisibilityTargets(ctx context.Context, agents []agentAccessProjection, actorID, role string) (map[string][]db.AgentInvocationTarget, bool) {
	if roleAllowed(role, "owner", "admin") {
		return map[string][]db.AgentInvocationTarget{}, true
	}
	ids := make([]pgtype.UUID, 0, len(agents))
	for _, a := range agents {
		if a.Kind != "user" || uuidToString(a.OwnerID) == actorID || a.PermissionMode != "public_to" {
			continue
		}
		ids = append(ids, a.ID)
	}
	return h.loadInvocationTargetsByIDs(ctx, ids)
}

// loadInvocationTargetsByIDs batch-loads invocation targets for agent ids and
// buckets them by agent id string. Avoids the per-agent query the list /
// aggregation paths would otherwise incur.
func (h *Handler) loadInvocationTargetsByIDs(ctx context.Context, ids []pgtype.UUID) (map[string][]db.AgentInvocationTarget, bool) {
	out := make(map[string][]db.AgentInvocationTarget, len(ids))
	if len(ids) == 0 {
		return out, true
	}
	rows, err := h.Queries.ListAgentInvocationTargetsByAgentIDs(ctx, ids)
	if err != nil {
		return nil, false
	}
	for _, row := range rows {
		aid := uuidToString(row.AgentID)
		out[aid] = append(out[aid], row)
	}
	return out, true
}

// loadInvocationTargetsByAccess batch-loads invocation targets for a set of
// slim access projections.
func (h *Handler) loadInvocationTargetsByAccess(ctx context.Context, agents []agentAccessProjection) (map[string][]db.AgentInvocationTarget, bool) {
	ids := make([]pgtype.UUID, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	return h.loadInvocationTargetsByIDs(ctx, ids)
}

// loadInvocationTargetsByAgent batch-loads invocation targets for a set of
// full agent rows.
func (h *Handler) loadInvocationTargetsByAgent(ctx context.Context, agents []db.Agent) (map[string][]db.AgentInvocationTarget, bool) {
	ids := make([]pgtype.UUID, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
	}
	return h.loadInvocationTargetsByIDs(ctx, ids)
}

// canEnqueueSquadLeader returns true when the given actor is allowed to
// trigger the squad's private leader. It loads the leader agent and delegates
// to canInvokeAgent so the leader-trigger path honours invocation permission
// exactly like a direct assignment/mention. Non-public leaders require owner /
// allow-list; system-initiated triggers (e.g. github webhooks) are judged as
// system principals (workspace target only).
func (h *Handler) canEnqueueSquadLeader(ctx context.Context, leaderID pgtype.UUID, actorType, actorID, originatorUserID, workspaceID string) bool {
	agent, err := h.Queries.GetAgent(ctx, leaderID)
	if err != nil {
		return false
	}
	return h.canInvokeAgent(ctx, agent, actorType, actorID, originatorUserID, workspaceID)
}
