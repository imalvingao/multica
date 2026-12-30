package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/tenantgov"
)

type agentAuthzRow struct {
	ID               string
	TenantID         string
	WorkspaceID      string
	ScopeType        string
	ScopeID          string
	LifecycleStatus  string
	ManagerUserID    string
	OwnerID          string
	LegacyPrivate    bool
	LegacyInvocation bool
}

func (a agentAuthzRow) scope() authz.AgentScope {
	scopeType, scopeID := a.ScopeType, a.ScopeID
	if scopeType == "" {
		scopeType = authz.ScopeWorkspace
		scopeID = a.WorkspaceID
	}
	manager := a.ManagerUserID
	if manager == "" {
		manager = a.OwnerID
	}
	return authz.AgentScope{
		AgentID: a.ID, TenantID: a.TenantID, WorkspaceID: a.WorkspaceID,
		ScopeType: scopeType, ScopeID: scopeID, LifecycleStatus: a.LifecycleStatus,
		ManagerUserID: manager, LegacyInvocation: a.LegacyInvocation,
		LegacyPrivate: a.LegacyPrivate, LegacyOwnerID: a.OwnerID,
	}
}

func (h *Handler) loadAgentAuthz(ctx context.Context, agentID string) (agentAuthzRow, error) {
	var a agentAuthzRow
	var tenantID *string
	err := h.DB.QueryRow(ctx, `
		SELECT id::text, tenant_id::text, workspace_id::text, COALESCE(scope_type,''), COALESCE(scope_id::text,''),
		       COALESCE(lifecycle_status,'active'), COALESCE(manager_user_id::text,''), COALESCE(owner_id::text,''),
		       COALESCE(permission_mode,'private') = 'private', COALESCE(legacy_invocation,true)
		FROM agent WHERE id=$1::uuid
	`, agentID).Scan(&a.ID, &tenantID, &a.WorkspaceID, &a.ScopeType, &a.ScopeID, &a.LifecycleStatus, &a.ManagerUserID, &a.OwnerID, &a.LegacyPrivate, &a.LegacyInvocation)
	if tenantID != nil {
		a.TenantID = *tenantID
	}
	return a, err
}

// actorAgentContext bundles the actor with their tenant/workspace scope for an agent.
type actorAgentContext struct {
	Actor     authz.Actor
	Tenant    authz.TenantScope
	Workspace authz.WorkspaceScope
	Agent     agentAuthzRow
}

func (h *Handler) loadActorAgentContext(ctx context.Context, r *http.Request, agentID string) (actorAgentContext, error) {
	var out actorAgentContext
	actor, err := h.actorFromRequest(r)
	if err != nil {
		return out, err
	}
	if actor.ActorType != authz.ActorUser {
		return out, authz.ErrForbidden
	}
	agent, err := h.loadAgentAuthz(ctx, agentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, authz.ErrNotFound
		}
		return out, err
	}
	tenantScope, wsScope, err := h.loadWorkspaceTenantScope(ctx, agent.WorkspaceID, actor.UserID)
	if err != nil {
		return out, err
	}
	// Agent's tenant is authoritative; fall back to workspace tenant.
	if agent.TenantID == "" {
		agent.TenantID = tenantScope.TenantID
	}
	out = actorAgentContext{Actor: actor, Tenant: tenantScope, Workspace: wsScope, Agent: agent}
	return out, nil
}

func (h *Handler) canManageAgentInContext(ctx context.Context, c actorAgentContext) bool {
	isProjectLead := false
	if c.Agent.ScopeType == authz.ScopeWorkspace {
		_, _ = c.Agent.WorkspaceID, templateNone
	}
	if c.Agent.ScopeType == authz.ScopeProject {
		var lead string
		_ = h.DB.QueryRow(ctx, `SELECT COALESCE(lead_id::text,'') FROM project WHERE id=$1::uuid`, c.Agent.ScopeID).Scan(&lead)
		isProjectLead = lead == c.Actor.UserID
	}
	return authz.CanManageAgent(c.Actor, c.Tenant, c.Workspace, isProjectLead, c.Agent.scope())
}

var templateNone = ""

// CreateAgentScopeChangeRequest creates a pending request for any scope change
// (including shrink and same-type moves); nothing changes until target-scope
// management approves and nobody can approve their own request.
func (h *Handler) CreateAgentScopeChangeRequest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	agentID := chi.URLParam(r, "id")
	c, err := h.loadActorAgentContext(ctx, r, agentID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if !h.canManageAgentInContext(ctx, c) {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	var req struct {
		ToScopeType string `json:"to_scope_type"`
		ToScopeID   string `json:"to_scope_id"`
		Reason      string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if !authz.ValidScopeType(req.ToScopeType) || req.ToScopeID == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	cur := c.Agent.scope()
	if cur.ScopeType == req.ToScopeType && cur.ScopeID == req.ToScopeID {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if cur.ScopeType == authz.ScopePersonal && req.ToScopeType == authz.ScopePersonal && req.ToScopeID != cur.ScopeID {
		writeSAASError(w, authz.ErrUseTransferFlow)
		return
	}
	// Validate target scope belongs to the same tenant; cross-tenant is 422.
	if req.ToScopeType == authz.ScopeTenant {
		if req.ToScopeID != c.Agent.TenantID {
			writeSAASError(w, authz.ErrCrossTenantScope)
			return
		}
	} else if req.ToScopeType == authz.ScopeWorkspace {
		var tenantID string
		if err := h.DB.QueryRow(ctx, `SELECT tenant_id::text FROM workspace WHERE id=$1::uuid`, req.ToScopeID).Scan(&tenantID); err != nil {
			writeSAASError(w, authz.ErrValidation)
			return
		}
		if tenantID != c.Agent.TenantID {
			writeSAASError(w, authz.ErrCrossTenantScope)
			return
		}
	} else if req.ToScopeType == authz.ScopeProject {
		var tenantID string
		if err := h.DB.QueryRow(ctx, `SELECT w.tenant_id::text FROM project p JOIN workspace w ON w.id=p.workspace_id WHERE p.id=$1::uuid`, req.ToScopeID).Scan(&tenantID); err != nil {
			writeSAASError(w, authz.ErrValidation)
			return
		}
		if tenantID != c.Agent.TenantID {
			writeSAASError(w, authz.ErrCrossTenantScope)
			return
		}
	} else if req.ToScopeType == authz.ScopePersonal {
		// A personal-scope agent belongs to the requester themselves; ownership
		// changes between users use the transfer flow. The target user (or a
		// tenant admin, when the requester is the target) can decide the
		// request, so self-approval stays forbidden without deadlocking.
		if req.ToScopeID != c.Actor.UserID {
			writeSAASError(w, authz.ErrValidation)
			return
		}
		var active int
		_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND status='active'`, c.Agent.TenantID, req.ToScopeID).Scan(&active)
		if active == 0 {
			writeSAASError(w, authz.ErrValidation)
			return
		}
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var reqID string
	err = tx.QueryRow(ctx, `
		INSERT INTO agent_scope_change_request (tenant_id, agent_id, from_scope_type, from_scope_id, to_scope_type, to_scope_id, requested_by, reason, status)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6::uuid, $7::uuid, $8, 'pending')
		RETURNING id::text
	`, c.Agent.TenantID, agentID, cur.ScopeType, cur.ScopeID, req.ToScopeType, req.ToScopeID, c.Actor.UserID, strings.TrimSpace(req.Reason)).Scan(&reqID)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "uq_agent_scope_change_pending") {
			writeSAASError(w, authz.ErrScopeChangePending)
			return
		}
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: c.Agent.TenantID, WorkspaceID: c.Agent.WorkspaceID, Category: audit.CategoryAgent, Action: "agent.scope_change.requested", ActorType: audit.ActorUser, ActorID: c.Actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"request_id": reqID, "from": cur.ScopeType + ":" + cur.ScopeID, "to": req.ToScopeType + ":" + req.ToScopeID}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	created, _ := h.getScopeChangeRequest(ctx, reqID, c.Actor.UserID)
	if created == nil {
		created = map[string]any{
			"id": reqID, "tenant_id": c.Agent.TenantID, "agent_id": agentID, "from_scope_type": cur.ScopeType,
			"from_scope_id": cur.ScopeID, "to_scope_type": req.ToScopeType, "to_scope_id": req.ToScopeID,
			"requested_by": c.Actor.UserID, "status": "pending", "reason": req.Reason,
			"can_decide": false, "self_request": true,
		}
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) ListAgentScopeChangeRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	agentID := chi.URLParam(r, "id")
	c, err := h.loadActorAgentContext(ctx, r, agentID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if !h.canManageAgentInContext(ctx, c) {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	items, err := h.listScopeChangeRequests(ctx, c.Agent.TenantID, agentID, "", c.Actor, c.Tenant)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) DecideAgentScopeChange(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		agentID, reqID := chi.URLParam(r, "id"), chi.URLParam(r, "reqId")
		actor, err := h.actorFromRequest(r)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		if actor.ActorType != authz.ActorUser {
			writeSAASError(w, authz.ErrForbidden)
			return
		}
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		defer tx.Rollback(ctx)
		var tenantID, fromT, fromID, toT, toID, requestedBy, status string
		if err := tx.QueryRow(ctx, `
			SELECT tenant_id::text, from_scope_type, from_scope_id::text, to_scope_type, to_scope_id::text, requested_by::text, status
			FROM agent_scope_change_request WHERE id=$1::uuid AND agent_id=$2::uuid FOR UPDATE
		`, reqID, agentID).Scan(&tenantID, &fromT, &fromID, &toT, &toID, &requestedBy, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeSAASError(w, authz.ErrNotFound)
				return
			}
			writeSAASError(w, err)
			return
		}
		if status != "pending" {
			writeSAASError(w, authz.ErrConflict)
			return
		}
		// Resolve the actor's roles at the target scope.
		if err := authz.AssertNotSelfGrant(actor.UserID, requestedBy); err != nil {
			// only for self-approval check below; requester match is checked explicitly
		}
		if actor.UserID == requestedBy {
			auditSelfGrantDenied(ctx, tx, r, actor, tenantID, "agent.scope_change.approve", "agent", agentID)
			_ = tx.Commit(ctx)
			writeSAASError(w, authz.ErrSelfApproval)
			return
		}
		tenantScope, _, err := h.loadTenantScope(ctx, tenantID, actor.UserID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		targetWsRole := ""
		targetIsLead := false
		switch toT {
		case authz.ScopeWorkspace:
			_ = tx.QueryRow(ctx, `SELECT COALESCE(role,'') FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, toID, actor.UserID).Scan(&targetWsRole)
		case authz.ScopeProject:
			var wsID, leadID string
			_ = tx.QueryRow(ctx, `SELECT workspace_id::text, COALESCE(lead_id::text,'') FROM project WHERE id=$1::uuid`, toID).Scan(&wsID, &leadID)
			_ = tx.QueryRow(ctx, `SELECT COALESCE(role,'') FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, wsID, actor.UserID).Scan(&targetWsRole)
			targetIsLead = leadID == actor.UserID
		}
		if approve {
			if err := authz.CanApproveScopeChange(actor, tenantScope, requestedBy, toT, toID, targetWsRole, targetIsLead); err != nil {
				writeSAASError(w, err)
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE agent SET scope_type=$2, scope_id=$3::uuid, updated_at=now() WHERE id=$1::uuid AND tenant_id=$4::uuid`, agentID, toT, toID, tenantID); err != nil {
				writeSAASError(w, err)
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE agent_scope_change_request SET status='approved', decided_by=$2::uuid, decided_at=now() WHERE id=$1::uuid`, reqID, actor.UserID); err != nil {
				writeSAASError(w, err)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryAgent, Action: "agent.scope_change.approved", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"request_id": reqID, "from": fromT + ":" + fromID, "to": toT + ":" + toID}})
			if err := tx.Commit(ctx); err != nil {
				writeSAASError(w, err)
				return
			}
			updated, _ := h.getScopeChangeRequest(ctx, reqID, actor.UserID)
			if updated == nil {
				updated = map[string]any{"id": reqID, "tenant_id": tenantID, "agent_id": agentID, "status": "approved", "scope_type": toT, "scope_id": toID}
			}
			writeJSON(w, http.StatusOK, updated)
			return
		}
		// Reject: any target-scope manager may reject as well.
		if err := authz.CanApproveScopeChange(actor, tenantScope, requestedBy, toT, toID, targetWsRole, targetIsLead); err != nil {
			writeSAASError(w, err)
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_scope_change_request SET status='rejected', decided_by=$2::uuid, decided_at=now() WHERE id=$1::uuid`, reqID, actor.UserID); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryAgent, Action: "agent.scope_change.rejected", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"request_id": reqID}})
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		updated, _ := h.getScopeChangeRequest(ctx, reqID, actor.UserID)
		if updated == nil {
			updated = map[string]any{"id": reqID, "tenant_id": tenantID, "agent_id": agentID, "status": "rejected"}
		}
		writeJSON(w, http.StatusOK, updated)
	}
}

// ListTenantScopeChangeRequests returns scope-change requests for a tenant
// admin, enriched with the agent/requester names and whether the caller may
// decide each one (target-scope management, never their own request).
func (h *Handler) ListTenantScopeChangeRequests(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	tenantScope, _, err := h.loadTenantScope(r.Context(), tenant.ID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "all" {
		status = ""
	}
	if status != "" && status != "pending" && status != "approved" && status != "rejected" && status != "cancelled" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	items, err := h.listScopeChangeRequests(r.Context(), tenant.ID, "", status, actor, tenantScope)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// listScopeChangeRequests serializes scope-change requests and decorates each
// with agent_name, requester_name, self_request and can_decide. tenantScope is
// the viewer's tenant scope used for the target-scope capability decision.
func (h *Handler) listScopeChangeRequests(ctx context.Context, tenantID, agentID, status string, viewer authz.Actor, tenantScope authz.TenantScope) ([]map[string]any, error) {
	rows, err := h.DB.Query(ctx, `
		SELECT r.id::text, r.tenant_id::text, r.agent_id::text, COALESCE(a.name,''),
		       r.from_scope_type, r.from_scope_id::text, r.to_scope_type, r.to_scope_id::text,
		       r.requested_by::text, COALESCE(u.name,''), r.reason, r.status,
		       COALESCE(r.decided_by::text,''), r.decided_at, r.created_at
		FROM agent_scope_change_request r
		LEFT JOIN agent a ON a.id = r.agent_id
		LEFT JOIN "user" u ON u.id = r.requested_by
		WHERE r.tenant_id=$1::uuid
		  AND ($2::uuid IS NULL OR r.agent_id=$2::uuid)
		  AND ($3='' OR r.status=$3)
		ORDER BY r.created_at DESC
	`, tenantID, nullID(agentID), status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, tid, aid, agentName, fromT, fromID, toT, toID, by, requesterName, reason, st, decidedBy string
		var decidedAt *time.Time
		var created time.Time
		if err := rows.Scan(&id, &tid, &aid, &agentName, &fromT, &fromID, &toT, &toID, &by, &requesterName, &reason, &st, &decidedBy, &decidedAt, &created); err != nil {
			return nil, err
		}
		selfRequest := viewer.UserID != "" && by == viewer.UserID
		canDecide := false
		if !selfRequest && st == "pending" {
			wsRole, isLead := h.targetScopeRole(ctx, toT, toID, viewer.UserID)
			canDecide = authz.CanApproveScopeChange(viewer, tenantScope, by, toT, toID, wsRole, isLead) == nil
		}
		items = append(items, map[string]any{
			"id": id, "tenant_id": tid, "agent_id": aid, "agent_name": agentName,
			"from_scope_type": fromT, "from_scope_id": fromID, "to_scope_type": toT, "to_scope_id": toID,
			"requested_by": by, "requester_name": requesterName, "reason": reason, "status": st,
			"decided_by": decidedBy, "decided_at": tsStr(decidedAt), "created_at": created.UTC().Format(time.RFC3339),
			"can_decide": canDecide, "self_request": selfRequest,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// targetScopeRole resolves the actor's role at a scope-change target so
// CanApproveScopeChange can decide the request. Tenant and personal scopes need
// no lookup.
func (h *Handler) targetScopeRole(ctx context.Context, scopeType, scopeID, userID string) (string, bool) {
	switch scopeType {
	case authz.ScopeWorkspace:
		var role string
		_ = h.DB.QueryRow(ctx, `SELECT COALESCE(role,'') FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, scopeID, userID).Scan(&role)
		return role, false
	case authz.ScopeProject:
		var wsID, leadID string
		_ = h.DB.QueryRow(ctx, `SELECT workspace_id::text, COALESCE(lead_id::text,'') FROM project WHERE id=$1::uuid`, scopeID).Scan(&wsID, &leadID)
		var role string
		_ = h.DB.QueryRow(ctx, `SELECT COALESCE(role,'') FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, wsID, userID).Scan(&role)
		return role, leadID != "" && leadID == userID
	default:
		return "", false
	}
}

func (h *Handler) getScopeChangeRequest(ctx context.Context, reqID, viewerUserID string) (map[string]any, error) {
	return h.getScopeChangeRequestWithDB(ctx, h.DB, reqID, viewerUserID)
}

type scopeChangeQueryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (h *Handler) getScopeChangeRequestWithTx(ctx context.Context, tx pgx.Tx, reqID, viewerUserID string) (map[string]any, error) {
	return h.getScopeChangeRequestWithDB(ctx, tx, reqID, viewerUserID)
}

func (h *Handler) getScopeChangeRequestWithDB(ctx context.Context, q scopeChangeQueryer, reqID, viewerUserID string) (map[string]any, error) {
	var tid, aid, agentName, fromT, fromID, toT, toID, by, requesterName, reason, st, decidedBy string
	var decidedAt *time.Time
	var created time.Time
	err := q.QueryRow(ctx, `
		SELECT r.tenant_id::text, r.agent_id::text, COALESCE(a.name,''),
		       r.from_scope_type, r.from_scope_id::text, r.to_scope_type, r.to_scope_id::text,
		       r.requested_by::text, COALESCE(u.name,''), r.reason, r.status,
		       COALESCE(r.decided_by::text,''), r.decided_at, r.created_at
		FROM agent_scope_change_request r
		LEFT JOIN agent a ON a.id = r.agent_id
		LEFT JOIN "user" u ON u.id = r.requested_by
		WHERE r.id=$1::uuid
	`, reqID).Scan(&tid, &aid, &agentName, &fromT, &fromID, &toT, &toID, &by, &requesterName, &reason, &st, &decidedBy, &decidedAt, &created)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": reqID, "tenant_id": tid, "agent_id": aid, "agent_name": agentName,
		"from_scope_type": fromT, "from_scope_id": fromID, "to_scope_type": toT, "to_scope_id": toID,
		"requested_by": by, "requester_name": requesterName, "reason": reason, "status": st,
		"decided_by": decidedBy, "decided_at": tsStr(decidedAt), "created_at": created.UTC().Format(time.RFC3339),
		"can_decide": false, "self_request": by == viewerUserID,
	}, nil
}

// CreateAgentTransfer requests transferring an agent (and its management) to
// another active member of the target scope.
func (h *Handler) CreateAgentTransfer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	agentID := chi.URLParam(r, "id")
	c, err := h.loadActorAgentContext(ctx, r, agentID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if !h.canManageAgentInContext(ctx, c) {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	facts := tenantgov.TransferCreateFacts{
		Archived:         c.Agent.LifecycleStatus == authz.AgentLifecycleArchived,
		ActorUserID:      c.Actor.UserID,
		WorkspaceRole:    c.Workspace.Role,
		TenantStatus:     c.Tenant.Status,
		TenantRole:       c.Tenant.Role,
		MembershipStatus: c.Tenant.MembershipStatus,
		AgentScopeType:   c.Agent.ScopeType,
		RecipientOK:      true,
	}
	if facts.Archived {
		d := tenantgov.DecideTransferCreate(tenantgov.TransferCreateFacts{Archived: true})
		writeSAASError(w, tenantGovError(d))
		return
	}
	var req struct {
		ToUserID string `json:"to_user_id"`
		Reason   string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	facts.ToUserID = req.ToUserID
	_, parseErr := parseUUIDStrict(req.ToUserID)
	facts.ToUserValid = parseErr == nil
	if d := tenantgov.DecideTransferCreate(facts); !d.Allow {
		writeSAASError(w, tenantGovError(d))
		return
	}
	// The recipient must be an active non-guest member of both the agent's
	// workspace and its tenant, plus the agent's target scope where applicable.
	ok, err := h.checkTransferRecipient(ctx, h.DB, c.Agent, c.Agent.TenantID, req.ToUserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	facts.RecipientOK = ok
	if d := tenantgov.DecideTransferCreate(facts); !d.Allow {
		writeSAASError(w, tenantGovError(d))
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var transferID string
	// If an open proposal (created by offboarding) exists with no recipient,
	// assign the recipient to it instead of failing.
	err = tx.QueryRow(ctx, `
		UPDATE agent_transfer SET to_user_id=$2::uuid, requested_by=$3::uuid, reason=COALESCE(NULLIF($4,''), reason)
		WHERE agent_id=$1::uuid AND status='pending' AND to_user_id IS NULL
		RETURNING id::text
	`, agentID, req.ToUserID, c.Actor.UserID, strings.TrimSpace(req.Reason)).Scan(&transferID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `
			INSERT INTO agent_transfer (tenant_id, agent_id, from_user_id, to_user_id, requested_by, reason, status)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, 'pending')
			RETURNING id::text
		`, c.Agent.TenantID, agentID, nullID(c.Agent.OwnerID), req.ToUserID, c.Actor.UserID, strings.TrimSpace(req.Reason)).Scan(&transferID)
	}
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "uq_agent_transfer_pending") {
			writeSAASError(w, authz.ErrConflict)
			return
		}
		writeSAASError(w, err)
		return
	}
	// An agent with an open transfer proposal is paused until accepted.
	if _, err := tx.Exec(ctx, `
		UPDATE agent SET lifecycle_status='paused_pending_transfer',
			paused_at=COALESCE(paused_at, now()), pause_reason=COALESCE(NULLIF(pause_reason,''), 'pending_transfer'), updated_at=now()
		WHERE id=$1::uuid AND lifecycle_status <> 'archived'
	`, agentID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: c.Agent.TenantID, WorkspaceID: c.Agent.WorkspaceID, Category: audit.CategoryAgent, Action: "agent.transfer.requested", ActorType: audit.ActorUser, ActorID: c.Actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"transfer_id": transferID, "to_user_id": req.ToUserID}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	if item, _ := h.getAgentTransfer(ctx, c.Agent.TenantID, transferID, c.Actor.UserID); item != nil {
		writeJSON(w, http.StatusCreated, item)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": transferID, "agent_id": agentID, "to_user_id": req.ToUserID, "status": "pending"})
}

// ListAgentTransfers returns transfer records for one agent. Visible to the
// agent's managers, tenant admins, and the recipient of a pending transfer.
func (h *Handler) ListAgentTransfers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	agentID := chi.URLParam(r, "id")
	c, err := h.loadActorAgentContext(ctx, r, agentID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if err := authz.RequireTenantActive(c.Tenant.Status); err != nil {
		writeSAASError(w, err)
		return
	}
	if !isActiveTransferTenantMember(c.Tenant.Role, c.Tenant.MembershipStatus) {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	isTenantAdmin := c.Tenant.Role == authz.TenantRoleAdmin && c.Tenant.MembershipStatus == authz.MembershipActive
	if !isTenantAdmin && !isActiveTransferWorkspaceMember(c.Workspace.Role) {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	items, err := h.queryAgentTransfers(ctx, c.Agent.TenantID, agentID, "", c.Actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if !isTenantAdmin && !h.canManageAgentInContext(ctx, c) {
		allowed := false
		for _, it := range items {
			if v, ok := it["can_accept"].(bool); ok && v {
				allowed = true
				break
			}
		}
		if !allowed {
			writeSAASError(w, authz.ErrForbidden)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) getAgentTransfer(ctx context.Context, tenantID, transferID, viewerUserID string) (map[string]any, error) {
	items, err := h.queryAgentTransfers(ctx, tenantID, "", transferID, viewerUserID)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	return items[0], nil
}

// queryAgentTransfers serializes agent_transfer rows with display names and
// the viewer-specific can_accept flag.
func (h *Handler) queryAgentTransfers(ctx context.Context, tenantID, agentID, transferID, viewerUserID string) ([]map[string]any, error) {
	rows, err := h.DB.Query(ctx, `
		SELECT t.id::text, t.tenant_id::text, t.agent_id::text, COALESCE(a.name,''),
		       COALESCE(t.from_user_id::text,''), COALESCE(fu.name,''),
		       COALESCE(t.to_user_id::text,''), COALESCE(tu.name,''),
		       t.requested_by::text, COALESCE(t.reason,''), t.status,
		       COALESCE(t.decided_by::text,''), t.decided_at, t.created_at
		FROM agent_transfer t
		LEFT JOIN agent a ON a.id = t.agent_id
		LEFT JOIN "user" fu ON fu.id = t.from_user_id
		LEFT JOIN "user" tu ON tu.id = t.to_user_id
		WHERE t.tenant_id=$1::uuid
		  AND ($2::uuid IS NULL OR t.agent_id=$2::uuid)
		  AND ($3::uuid IS NULL OR t.id=$3::uuid)
		ORDER BY t.created_at DESC
	`, tenantID, nullID(agentID), nullID(transferID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, tid, aid, agentName, fromID, fromName, toID, toName, requestedBy, reason, status, decidedBy string
		var decidedAt *time.Time
		var created time.Time
		if err := rows.Scan(&id, &tid, &aid, &agentName, &fromID, &fromName, &toID, &toName, &requestedBy, &reason, &status, &decidedBy, &decidedAt, &created); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{
			"id": id, "tenant_id": tid, "agent_id": aid, "agent_name": agentName,
			"from_user_id": fromID, "from_user_name": fromName,
			"to_user_id": toID, "to_user_name": toName,
			"requested_by": requestedBy, "reason": reason, "status": status,
			"decided_by": decidedBy, "decided_at": tsStr(decidedAt), "created_at": created.UTC().Format(time.RFC3339),
			"can_accept": status == "pending" && toID != "" && toID == viewerUserID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

type transferMembershipQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func isActiveTransferWorkspaceMember(role string) bool {
	return tenantgov.ActiveTransferWorkspaceMember(role)
}

func isActiveTransferTenantMember(role, status string) bool {
	return tenantgov.ActiveTransferTenantMember(role, status)
}

// checkTransferRecipient reports whether userID is an active non-guest member
// of the agent's workspace and tenant, and of the agent's scope where that scope
// is narrower than the workspace (project/workspace scope).
func (h *Handler) checkTransferRecipient(ctx context.Context, q transferMembershipQuerier, agent agentAuthzRow, tenantID, userID string) (bool, error) {
	wsRole, tRole, tStatus, tmStatus, err := h.loadTransferWorkspaceTenantRoles(ctx, q, agent.WorkspaceID, tenantID, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if !isActiveTransferWorkspaceMember(wsRole) || tStatus != authz.TenantActive || !isActiveTransferTenantMember(tRole, tmStatus) {
		return false, nil
	}
	scopeType := tenantgov.TransferScopeType(agent.ScopeType)
	switch scopeType {
	case authz.ScopeProject:
		if agent.ScopeID == "" {
			return tenantgov.TransferRecipientScopeAllowed(scopeType, false), nil
		}
		var active int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM project_member WHERE project_id=$1::uuid AND user_id=$2::uuid`, agent.ScopeID, userID).Scan(&active); err != nil {
			return false, err
		}
		return tenantgov.TransferRecipientScopeAllowed(scopeType, active > 0), nil
	case authz.ScopeWorkspace:
		scopeWS := agent.ScopeID
		if scopeWS == "" {
			scopeWS = agent.WorkspaceID
		}
		if scopeWS == agent.WorkspaceID {
			return tenantgov.TransferRecipientScopeAllowed(scopeType, true), nil
		}
		var active int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid AND role IN ('owner','admin','member')`, scopeWS, userID).Scan(&active); err != nil {
			return false, err
		}
		return tenantgov.TransferRecipientScopeAllowed(scopeType, active > 0), nil
	case authz.ScopePersonal, authz.ScopeTenant:
		return tenantgov.TransferRecipientScopeAllowed(scopeType, true), nil
	default:
		return tenantgov.TransferRecipientScopeAllowed(scopeType, true), nil
	}
}

func (h *Handler) loadTransferWorkspaceTenantRoles(ctx context.Context, q transferMembershipQuerier, workspaceID, tenantID, userID string) (wsRole, tenantRole, tenantStatus, membershipStatus string, err error) {
	err = q.QueryRow(ctx, `
		SELECT COALESCE(wm.role,''), COALESCE(tm.role,''), COALESCE(t.status,''), COALESCE(tm.status,'')
		FROM workspace w
		JOIN tenant t ON t.id = COALESCE(NULLIF($3::text,'')::uuid, w.tenant_id)
		LEFT JOIN member wm ON wm.workspace_id=w.id AND wm.user_id=$2::uuid
		LEFT JOIN tenant_membership tm ON tm.tenant_id=t.id AND tm.user_id=$2::uuid
		WHERE w.id=$1::uuid
	`, workspaceID, userID, tenantID).Scan(&wsRole, &tenantRole, &tenantStatus, &membershipStatus)
	return
}

func (h *Handler) DecideAgentTransfer(accept bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		agentID, transferID := chi.URLParam(r, "id"), chi.URLParam(r, "transferId")
		actor, err := h.actorFromRequest(r)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		if actor.ActorType != authz.ActorUser {
			writeSAASError(w, authz.ErrForbidden)
			return
		}
		agent, err := h.loadAgentAuthz(ctx, agentID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeSAASError(w, authz.ErrNotFound)
				return
			}
			writeSAASError(w, err)
			return
		}
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		defer tx.Rollback(ctx)
		var tenantID, toUser, status string
		if err := tx.QueryRow(ctx, `
			SELECT tenant_id::text, COALESCE(to_user_id::text,''), status FROM agent_transfer
			WHERE id=$1::uuid AND agent_id=$2::uuid FOR UPDATE
		`, transferID, agentID).Scan(&tenantID, &toUser, &status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeSAASError(w, authz.ErrNotFound)
				return
			}
			writeSAASError(w, err)
			return
		}
		dfacts := tenantgov.TransferDecisionFacts{
			Status: status, ToUserID: toUser, ActorUserID: actor.UserID, RecipientOK: true,
		}
		if d := tenantgov.DecideTransferDecision(dfacts); !d.Allow {
			writeSAASError(w, tenantGovError(d))
			return
		}
		// The recipient must still be an active non-guest member of the agent's
		// workspace and tenant; a removed member can neither accept nor reject.
		ok, err := h.checkTransferRecipient(ctx, tx, agent, tenantID, actor.UserID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		dfacts.RecipientOK = ok
		if d := tenantgov.DecideTransferDecision(dfacts); !d.Allow {
			writeSAASError(w, tenantGovError(d))
			return
		}
		if accept {
			// Re-activate and hand over management; historical execution
			// namespaces are intentionally untouched.
			if _, err := tx.Exec(ctx, `
				UPDATE agent SET manager_user_id=$2::uuid, owner_id=$2::uuid,
					lifecycle_status='active', paused_at=NULL, pause_reason=NULL,
					scope_id = CASE WHEN scope_type='personal' THEN $2::uuid ELSE scope_id END,
					updated_at=now()
				WHERE id=$1::uuid
			`, agentID, actor.UserID); err != nil {
				writeSAASError(w, err)
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE agent_transfer SET status='accepted', decided_by=$2::uuid, decided_at=now() WHERE id=$1::uuid`, transferID, actor.UserID); err != nil {
				writeSAASError(w, err)
				return
			}
			if err := bumpUserAuthzEpoch(ctx, tx, actor.UserID); err != nil {
				writeSAASError(w, err)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryAgent, Action: "agent.transfer.accepted", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"transfer_id": transferID}})
			if err := tx.Commit(ctx); err != nil {
				writeSAASError(w, err)
				return
			}
			if item, _ := h.getAgentTransfer(ctx, tenantID, transferID, actor.UserID); item != nil {
				item["manager_user_id"] = actor.UserID
				writeJSON(w, http.StatusOK, item)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"id": transferID, "agent_id": agentID, "status": "accepted", "manager_user_id": actor.UserID})
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_transfer SET status='rejected', decided_by=$2::uuid, decided_at=now() WHERE id=$1::uuid`, transferID, actor.UserID); err != nil {
			writeSAASError(w, err)
			return
		}
		// Rejecting the only open proposal restores a paused agent to active.
		if _, err := tx.Exec(ctx, `
			UPDATE agent SET lifecycle_status='active', paused_at=NULL, pause_reason=NULL, updated_at=now()
			WHERE id=$1::uuid AND lifecycle_status='paused_pending_transfer'
		`, agentID); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryAgent, Action: "agent.transfer.rejected", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"transfer_id": transferID}})
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		if item, _ := h.getAgentTransfer(ctx, tenantID, transferID, actor.UserID); item != nil {
			writeJSON(w, http.StatusOK, item)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": transferID, "agent_id": agentID, "status": "rejected"})
	}
}

// PauseAgent / ResumeAgent let managers suspend and restore an agent.
func (h *Handler) SetAgentPaused(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		agentID := chi.URLParam(r, "id")
		c, err := h.loadActorAgentContext(ctx, r, agentID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		if !h.canManageAgentInContext(ctx, c) {
			writeSAASError(w, authz.ErrForbidden)
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		_ = decodeJSONBody(r, &req)
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "manager_paused"
		}
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		defer tx.Rollback(ctx)
		if paused {
			tag, err := tx.Exec(ctx, `UPDATE agent SET lifecycle_status='suspended', paused_at=now(), pause_reason=$2, updated_at=now() WHERE id=$1::uuid AND lifecycle_status <> 'archived'`, agentID, reason)
			if err != nil {
				writeSAASError(w, err)
				return
			}
			if tag.RowsAffected() == 0 {
				writeSAASError(w, authz.ErrAgentArchived)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: c.Agent.TenantID, WorkspaceID: c.Agent.WorkspaceID, Category: audit.CategoryAgent, Action: "agent.paused", ActorType: audit.ActorUser, ActorID: c.Actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"reason": reason}})
		} else {
			var lifecycle string
			if err := tx.QueryRow(ctx, `SELECT COALESCE(lifecycle_status,'active') FROM agent WHERE id=$1::uuid FOR UPDATE`, agentID).Scan(&lifecycle); err != nil {
				writeSAASError(w, err)
				return
			}
			if lifecycle == authz.AgentLifecyclePaused {
				writeSAASError(w, authz.ErrConflict)
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE agent SET lifecycle_status='active', paused_at=NULL, pause_reason=NULL, updated_at=now() WHERE id=$1::uuid AND lifecycle_status <> 'archived'`, agentID); err != nil {
				writeSAASError(w, err)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: c.Agent.TenantID, WorkspaceID: c.Agent.WorkspaceID, Category: audit.CategoryAgent, Action: "agent.resumed", ActorType: audit.ActorUser, ActorID: c.Actor.UserID, TargetType: "agent", TargetID: agentID})
		}
		var lifecycle, pauseReason string
		var pausedAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT COALESCE(lifecycle_status,'active'), paused_at, COALESCE(pause_reason,'') FROM agent WHERE id=$1::uuid`, agentID).Scan(&lifecycle, &pausedAt, &pauseReason); err != nil {
			writeSAASError(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": agentID, "lifecycle_status": lifecycle,
			"paused_at": tsPtr(pausedAt), "pause_reason": nullText(pauseReason),
			"ok": true, "paused": paused,
		})
	}
}
