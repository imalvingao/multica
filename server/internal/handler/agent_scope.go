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
		       COALESCE(permission_mode,'private'), COALESCE(legacy_invocation,true)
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
	writeJSON(w, http.StatusCreated, map[string]any{"request": map[string]any{
		"id": reqID, "agent_id": agentID, "from_scope_type": cur.ScopeType, "from_scope_id": cur.ScopeID,
		"to_scope_type": req.ToScopeType, "to_scope_id": req.ToScopeID, "status": "pending", "reason": req.Reason,
	}})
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
	rows, err := h.DB.Query(ctx, `
		SELECT id::text, from_scope_type, from_scope_id::text, to_scope_type, to_scope_id::text, requested_by::text, reason, status, created_at
		FROM agent_scope_change_request WHERE agent_id=$1::uuid ORDER BY created_at DESC
	`, agentID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, fromT, fromID, toT, toID, by, reason, status string
		var created time.Time
		if err := rows.Scan(&id, &fromT, &fromID, &toT, &toID, &by, &reason, &status, &created); err != nil {
			writeSAASError(w, err)
			return
		}
		items = append(items, map[string]any{"id": id, "from_scope_type": fromT, "from_scope_id": fromID, "to_scope_type": toT, "to_scope_id": toID, "requested_by": by, "reason": reason, "status": status, "created_at": created.UTC().Format(time.RFC3339)})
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
			writeJSON(w, http.StatusOK, map[string]any{"status": "approved", "scope_type": toT, "scope_id": toID})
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
		writeJSON(w, http.StatusOK, map[string]any{"status": "rejected"})
	}
}

// ListTenantScopeChangeRequests returns pending scope-change requests for TA.
func (h *Handler) ListTenantScopeChangeRequests(w http.ResponseWriter, r *http.Request) {
	_, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT id::text, agent_id::text, from_scope_type, from_scope_id::text, to_scope_type, to_scope_id::text, requested_by::text, reason, status, created_at
		FROM agent_scope_change_request WHERE tenant_id=$1::uuid AND status='pending' ORDER BY created_at DESC
	`, tenant.ID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, aid, fromT, fromID, toT, toID, by, reason, status string
		var created time.Time
		if err := rows.Scan(&id, &aid, &fromT, &fromID, &toT, &toID, &by, &reason, &status, &created); err != nil {
			writeSAASError(w, err)
			return
		}
		items = append(items, map[string]any{"id": id, "agent_id": aid, "from_scope_type": fromT, "from_scope_id": fromID, "to_scope_type": toT, "to_scope_id": toID, "requested_by": by, "reason": reason, "status": status, "created_at": created.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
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
	var req struct {
		ToUserID string `json:"to_user_id"`
		Reason   string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.ToUserID == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if req.ToUserID == c.Actor.UserID {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	// Recipient must be an active member of the agent's scope.
	_ = req
	var active int
	if c.Agent.ScopeType == authz.ScopeProject {
		_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM project_member WHERE project_id=$1::uuid AND user_id=$2::uuid`, c.Agent.ScopeID, req.ToUserID).Scan(&active)
	} else if c.Agent.ScopeType == authz.ScopeWorkspace {
		_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, c.Agent.ScopeID, req.ToUserID).Scan(&active)
	} else {
		_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND status='active'`, c.Agent.TenantID, req.ToUserID).Scan(&active)
	}
	if active == 0 {
		writeSAASError(w, authz.ErrValidation)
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
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: c.Agent.TenantID, WorkspaceID: c.Agent.WorkspaceID, Category: audit.CategoryAgent, Action: "agent.transfer.requested", ActorType: audit.ActorUser, ActorID: c.Actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"transfer_id": transferID, "to_user_id": req.ToUserID}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"transfer": map[string]any{"id": transferID, "agent_id": agentID, "to_user_id": req.ToUserID, "status": "pending"}})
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
		if status != "pending" {
			writeSAASError(w, authz.ErrConflict)
			return
		}
		if toUser == "" || toUser != actor.UserID {
			writeSAASError(w, authz.ErrForbidden)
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
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryAgent, Action: "agent.transfer.accepted", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"transfer_id": transferID}})
			if err := tx.Commit(ctx); err != nil {
				writeSAASError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "accepted", "manager_user_id": actor.UserID})
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_transfer SET status='rejected', decided_by=$2::uuid, decided_at=now() WHERE id=$1::uuid`, transferID, actor.UserID); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryAgent, Action: "agent.transfer.rejected", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "agent", TargetID: agentID, Metadata: map[string]any{"transfer_id": transferID}})
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "rejected"})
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
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		defer tx.Rollback(ctx)
		if paused {
			tag, err := tx.Exec(ctx, `UPDATE agent SET lifecycle_status='suspended', paused_at=now(), pause_reason='manager_paused', updated_at=now() WHERE id=$1::uuid AND lifecycle_status <> 'archived'`, agentID)
			if err != nil {
				writeSAASError(w, err)
				return
			}
			if tag.RowsAffected() == 0 {
				writeSAASError(w, authz.ErrAgentArchived)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: c.Agent.TenantID, WorkspaceID: c.Agent.WorkspaceID, Category: audit.CategoryAgent, Action: "agent.paused", ActorType: audit.ActorUser, ActorID: c.Actor.UserID, TargetType: "agent", TargetID: agentID})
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
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "paused": paused})
	}
}
