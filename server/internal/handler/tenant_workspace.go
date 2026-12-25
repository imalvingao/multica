package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/tenantmigrate"
)

// ---------------------------------------------------------------------------
// Workspace join requests (closed-by-default workspaces)
// ---------------------------------------------------------------------------

func (h *Handler) loadWorkspaceTenantScope(ctx context.Context, workspaceID, userID string) (authz.TenantScope, authz.WorkspaceScope, error) {
	var tenantID, tenantStatus string
	var memberRole string
	err := h.DB.QueryRow(ctx, `
		SELECT w.tenant_id::text, t.status, COALESCE(m.role,'')
		FROM workspace w JOIN tenant t ON t.id=w.tenant_id
		LEFT JOIN member m ON m.workspace_id=w.id AND m.user_id=$2::uuid
		WHERE w.id=$1::uuid
	`, workspaceID, userID).Scan(&tenantID, &tenantStatus, &memberRole)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return authz.TenantScope{}, authz.WorkspaceScope{}, authz.ErrNotFound
		}
		return authz.TenantScope{}, authz.WorkspaceScope{}, err
	}
	var tRole, tStatus string
	if err := h.DB.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenantID, userID).Scan(&tRole, &tStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return authz.TenantScope{}, authz.WorkspaceScope{}, err
	}
	return authz.TenantScope{TenantID: tenantID, Status: tenantStatus, Role: tRole, MembershipStatus: tStatus},
		authz.WorkspaceScope{WorkspaceID: workspaceID, Role: memberRole}, nil
}

func (h *Handler) CreateWorkspaceJoinRequest(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if actor.ActorType != authz.ActorUser {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	wsID := chi.URLParam(r, "id")
	ctx := r.Context()
	scope, ws, err := h.loadWorkspaceTenantScope(ctx, wsID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if err := authz.RequireTenantActive(scope.Status); err != nil {
		writeSAASError(w, err)
		return
	}
	if scope.MembershipStatus != authz.MembershipActive {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	if ws.Role != "" {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	var req struct {
		Message string `json:"message"`
	}
	_ = decodeJSONBody(r, &req)
	var id string
	err = h.DB.QueryRow(ctx, `
		INSERT INTO workspace_join_request (tenant_id, workspace_id, user_id, message, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'pending')
		RETURNING id::text
	`, scope.TenantID, wsID, actor.UserID, strings.TrimSpace(req.Message)).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "uq_workspace_join_request_pending") {
			writeSAASError(w, authz.ErrConflict)
			return
		}
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, h.DB, r, audit.Event{TenantID: scope.TenantID, WorkspaceID: wsID, Category: audit.CategoryWorkspace, Action: "workspace.join_request.created", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "workspace_join_request", TargetID: id})
	writeJSON(w, http.StatusCreated, map[string]any{"request": map[string]any{"id": id, "workspace_id": wsID, "user_id": actor.UserID, "status": "pending", "message": req.Message}})
}

func (h *Handler) ListWorkspaceJoinRequests(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	wsID := chi.URLParam(r, "id")
	scope, ws, err := h.loadWorkspaceTenantScope(r.Context(), wsID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if !authz.CanManageWorkspace(actor, scope, ws) {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT jr.id::text, jr.user_id::text, u.name, jr.message, jr.status, jr.created_at
		FROM workspace_join_request jr JOIN "user" u ON u.id=jr.user_id
		WHERE jr.workspace_id=$1::uuid ORDER BY jr.created_at DESC
	`, wsID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, uid, name, msg, status string
		var created time.Time
		if err := rows.Scan(&id, &uid, &name, &msg, &status, &created); err != nil {
			writeSAASError(w, err)
			return
		}
		items = append(items, map[string]any{"id": id, "user_id": uid, "name": name, "message": msg, "status": status, "created_at": created.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) DecideWorkspaceJoinRequest(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, err := h.actorFromRequest(r)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		wsID, reqID := chi.URLParam(r, "id"), chi.URLParam(r, "reqId")
		ctx := r.Context()
		scope, ws, err := h.loadWorkspaceTenantScope(ctx, wsID, actor.UserID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		if !authz.CanManageWorkspace(actor, scope, ws) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		defer tx.Rollback(ctx)
		var userID, status string
		if err := tx.QueryRow(ctx, `
			SELECT user_id::text, status FROM workspace_join_request
			WHERE id=$1::uuid AND workspace_id=$2::uuid FOR UPDATE
		`, reqID, wsID).Scan(&userID, &status); err != nil {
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
		if approve {
			if err := authz.AssertNotSelfGrant(actor.UserID, userID); err != nil {
				auditSelfGrantDenied(ctx, tx, r, actor, scope.TenantID, "workspace_join_request.approve", "user", userID)
				_ = tx.Commit(ctx)
				writeSAASError(w, err)
				return
			}
			// Applicant must still be an active member of the same tenant.
			var tmStatus string
			if err := tx.QueryRow(ctx, `SELECT status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, scope.TenantID, userID).Scan(&tmStatus); err != nil || tmStatus != authz.MembershipActive {
				writeSAASError(w, authz.ErrValidation)
				return
			}
			if err := h.Queries.WithTx(tx).InsertWorkspaceMemberIfMissing(ctx, db.InsertWorkspaceMemberIfMissingParams{
				WorkspaceID: parseUUID(wsID), UserID: parseUUID(userID), Role: "member",
			}); err != nil {
				writeSAASError(w, err)
				return
			}
			if _, err := tx.Exec(ctx, `UPDATE workspace_join_request SET status='approved', decided_by=$2::uuid, decided_at=now(), updated_at=now() WHERE id=$1::uuid`, reqID, actor.UserID); err != nil {
				writeSAASError(w, err)
				return
			}
			if err := bumpUserAuthzEpoch(ctx, tx, userID); err != nil {
				writeSAASError(w, err)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: scope.TenantID, WorkspaceID: wsID, Category: audit.CategoryWorkspace, Action: "workspace.join_request.approved", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "workspace_join_request", TargetID: reqID, Metadata: map[string]any{"user_id": userID}})
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: scope.TenantID, WorkspaceID: wsID, Category: audit.CategoryWorkspace, Action: "workspace.member.added", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: userID, Metadata: map[string]any{"role": "member"}})
		} else {
			if _, err := tx.Exec(ctx, `UPDATE workspace_join_request SET status='rejected', decided_by=$2::uuid, decided_at=now(), updated_at=now() WHERE id=$1::uuid`, reqID, actor.UserID); err != nil {
				writeSAASError(w, err)
				return
			}
			_ = recordAudit(ctx, tx, r, audit.Event{TenantID: scope.TenantID, WorkspaceID: wsID, Category: audit.CategoryWorkspace, Action: "workspace.join_request.rejected", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "workspace_join_request", TargetID: reqID, Metadata: map[string]any{"user_id": userID}})
		}
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": map[bool]string{true: "approved", false: "rejected"}[approve]})
	}
}

// ---------------------------------------------------------------------------
// Historical project access conversion (TA / platform proxy)
// ---------------------------------------------------------------------------

type projectConversionPlan struct {
	WorkspaceID  string   `json:"workspace_id"`
	ProjectID    string   `json:"project_id"`
	Visibility   string   `json:"visibility"`
	LegacyAccess bool     `json:"legacy_access"`
	ConflictID   string   `json:"conflict_id"`
	ConflictType string   `json:"conflict_type"`
	Current      []string `json:"current_effective_access"`
	WillAdd      []string `json:"will_add_members"`
	Already      []string `json:"already_members"`
	ExpectedHash string   `json:"expected_hash"`
	SelfBlocked  bool     `json:"self_grant_blocked,omitempty"`
}

func (h *Handler) computeProjectConversionPlan(ctx context.Context, workspaceID, projectID, actorUserID string) (projectConversionPlan, error) {
	plan := projectConversionPlan{WorkspaceID: workspaceID, ProjectID: projectID}
	var err error
	if err = h.DB.QueryRow(ctx, `SELECT visibility, legacy_access FROM project WHERE id=$1::uuid AND workspace_id=$2::uuid`, projectID, workspaceID).Scan(&plan.Visibility, &plan.LegacyAccess); err != nil {
		return plan, err
	}
	current, err := queryStringSlice(ctx, h.DB, `
		SELECT COALESCE(array_agg(DISTINCT uid::text ORDER BY uid::text), '{}') FROM (
			SELECT m.user_id AS uid FROM member m WHERE m.workspace_id=$1::uuid AND m.role <> 'guest' AND $2 = 'workspace'
			UNION
			SELECT pm.user_id FROM project_member pm WHERE pm.project_id=$3::uuid AND $2 = 'private'
			UNION
			SELECT m.user_id FROM member m WHERE m.workspace_id=$1::uuid AND m.role IN ('owner','admin') AND $2 = 'private'
		) q
	`, workspaceID, plan.Visibility, projectID)
	if err != nil {
		return plan, err
	}
	already, err := queryStringSlice(ctx, h.DB, `SELECT COALESCE(array_agg(user_id::text ORDER BY user_id::text), '{}') FROM project_member WHERE project_id=$1::uuid`, projectID)
	if err != nil {
		return plan, err
	}
	alreadySet := map[string]bool{}
	for _, id := range already {
		alreadySet[id] = true
	}
	willAdd := []string{}
	for _, id := range current {
		if !alreadySet[id] {
			willAdd = append(willAdd, id)
		}
	}
	plan.Current, plan.WillAdd, plan.Already = current, willAdd, already
	if plan.Visibility == authz.ProjectVisibilityWorkspace {
		plan.ConflictID = "project-workspace:" + projectID
		plan.ConflictType = "legacy_project_visibility"
	} else {
		plan.ConflictID = "project-private:" + projectID
		plan.ConflictType = "legacy_private_project_admin_access"
	}
	if actorUserID != "" && !alreadySet[actorUserID] {
		for _, id := range willAdd {
			if id == actorUserID {
				plan.SelfBlocked = true
			}
		}
	}
	plan.ExpectedHash = hashConversionPlan(plan)
	return plan, nil
}

func hashConversionPlan(plan projectConversionPlan) string {
	h := sha256.New()
	h.Write([]byte(plan.ConflictType + "|" + plan.WorkspaceID + "|" + plan.ProjectID + "|" + strings.Join(plan.Current, ",") + "|" + strings.Join(plan.Already, ",")))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func queryStringSlice(ctx context.Context, db dbExecutor, sql string, args ...any) ([]string, error) {
	var out []string
	if err := db.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

// applyProjectConversion writes explicit project_member rows for every current
// effective accessor, switches visibility to members and clears legacy_access.
// It rejects adding the actor themselves when they were not already a member.
func applyProjectConversion(ctx context.Context, tx pgx.Tx, r *http.Request, actor authz.Actor, tenantID, actorWorkspaceRole string, plan projectConversionPlan) error {
	if actor.UserID != "" && plan.SelfBlocked {
		auditSelfGrantDenied(ctx, tx, r, actor, tenantID, "project.access.converted", "project", plan.ProjectID)
		return authz.ErrSelfGrantForbidden
	}
	for _, uid := range plan.WillAdd {
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
			ON CONFLICT (project_id, user_id) DO NOTHING
		`, plan.WorkspaceID, plan.ProjectID, uid, nullID(actor.UserID)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE project SET visibility='members', legacy_access=false, updated_at=now()
		WHERE id=$1::uuid AND workspace_id=$2::uuid
	`, plan.ProjectID, plan.WorkspaceID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO migration_conflict_resolution (conflict_id, conflict_type, workspace_id, object_type, object_id, decision, resolved_by, metadata)
		VALUES ($1, $2, $3::uuid, 'project', $4::uuid, 'convert_project', $5::uuid, $6::jsonb)
		ON CONFLICT (conflict_id) DO UPDATE SET decision='convert_project', resolved_by=EXCLUDED.resolved_by, resolved_at=now(), metadata=EXCLUDED.metadata
	`, plan.ConflictID, plan.ConflictType, plan.WorkspaceID, plan.ProjectID, nullID(actor.UserID), mustJSONMap(map[string]any{"added_members": plan.WillAdd, "expected_hash": plan.ExpectedHash})); err != nil {
		return err
	}
	return nil
}

func mustJSONMap(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// AccessConversion handles preview/apply for one project (TA only).
func (h *Handler) AccessConversion(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if actor.ActorType != authz.ActorUser {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	wsID, pid := chi.URLParam(r, "id"), chi.URLParam(r, "pid")
	var req struct {
		Mode         string `json:"mode"`
		ExpectedHash string `json:"expected_hash"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.Mode != "preview" && req.Mode != "apply" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	scope, ws, err := h.loadWorkspaceTenantScope(ctx, wsID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if scope.Role != authz.TenantRoleAdmin || scope.MembershipStatus != authz.MembershipActive || scope.Status != authz.TenantActive {
		// Only tenant admins confirm conversions (O2); WO no longer has this right.
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	plan, err := h.computeProjectConversionPlan(ctx, wsID, pid, actor.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if !plan.LegacyAccess {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	if req.Mode == "preview" {
		writeJSON(w, http.StatusOK, map[string]any{
			"mode": "preview", "plan": plan,
			"project_id": plan.ProjectID, "expected_hash": plan.ExpectedHash,
			"will_add":           h.accessConversionMembers(ctx, plan.WillAdd),
			"will_remove":        []any{},
			"self_grant_blocked": plan.SelfBlocked,
		})
		return
	}
	if req.ExpectedHash == "" || req.ExpectedHash != plan.ExpectedHash {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err := applyProjectConversion(ctx, tx, r, actor, scope.TenantID, ws.Role, plan); err != nil {
		_ = tx.Commit(ctx) // persist the authz.self_grant_denied audit
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: scope.TenantID, WorkspaceID: wsID, ProjectID: pid, Category: audit.CategoryProject, Action: "project.access.converted", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "project", TargetID: pid, Metadata: map[string]any{"added_members": plan.WillAdd, "visibility": "members"}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"applied": true, "project_id": pid, "expected_hash": plan.ExpectedHash,
		"mode": "apply", "plan": plan, "visibility": "members", "legacy_access": false,
	})
}

// accessConversionMembers expands member ids for the preview JSON shape
// ({user_id,name,email}) with masked emails.
func (h *Handler) accessConversionMembers(ctx context.Context, ids []string) []map[string]any {
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		name, email := "", ""
		_ = h.DB.QueryRow(ctx, `SELECT name, COALESCE(email,'') FROM "user" WHERE id=$1::uuid`, id).Scan(&name, &email)
		out = append(out, map[string]any{"user_id": id, "name": name, "email": maskEmail(email)})
	}
	return out
}

// BatchAccessConversion confirms multiple previewed conversions (TA only).
func (h *Handler) BatchAccessConversion(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Items []struct {
			WorkspaceID  string `json:"workspace_id"`
			ProjectID    string `json:"project_id"`
			ExpectedHash string `json:"expected_hash"`
		} `json:"items"`
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if len(req.Items) == 0 {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	// Validate all items before mutating any of them.
	type prepared struct {
		plan projectConversionPlan
		err  *authz.Error
	}
	plans := make([]prepared, len(req.Items))
	for i, it := range req.Items {
		var belongs bool
		_ = h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM project p JOIN workspace w ON w.id=p.workspace_id WHERE p.id=$1::uuid AND p.workspace_id=$2::uuid AND w.tenant_id=$3::uuid)`, it.ProjectID, it.WorkspaceID, tenant.ID).Scan(&belongs)
		if !belongs {
			plans[i] = prepared{err: authz.ErrNotFound}
			continue
		}
		plan, err := h.computeProjectConversionPlan(ctx, it.WorkspaceID, it.ProjectID, actor.UserID)
		if err != nil {
			plans[i] = prepared{err: authz.ErrNotFound}
			continue
		}
		if !plan.LegacyAccess {
			plans[i] = prepared{err: authz.ErrConflict}
			continue
		}
		if plan.ExpectedHash != it.ExpectedHash {
			plans[i] = prepared{err: authz.ErrConflict}
			continue
		}
		if plan.SelfBlocked {
			plans[i] = prepared{err: authz.ErrSelfGrantForbidden}
			continue
		}
		plans[i] = prepared{plan: plan}
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	results := []map[string]any{}
	converted := 0
	for i, it := range req.Items {
		p := plans[i]
		if p.err != nil {
			results = append(results, map[string]any{"workspace_id": it.WorkspaceID, "project_id": it.ProjectID, "status": "skipped", "code": p.err.Code})
			if p.err == authz.ErrSelfGrantForbidden {
				auditSelfGrantDenied(ctx, tx, r, actor, tenant.ID, "project.access.batch_converted", "project", it.ProjectID)
			}
			continue
		}
		if err := applyProjectConversion(ctx, tx, r, actor, tenant.ID, "", p.plan); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, WorkspaceID: it.WorkspaceID, ProjectID: it.ProjectID, Category: audit.CategoryProject, Action: "project.access.batch_converted", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "project", TargetID: it.ProjectID, Metadata: map[string]any{"added_members": p.plan.WillAdd}})
		converted++
		results = append(results, map[string]any{"workspace_id": it.WorkspaceID, "project_id": it.ProjectID, "status": "converted"})
	}
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"converted": converted, "results": results})
}

// ---------------------------------------------------------------------------
// Migration conflict resolution (shared by TA and platform proxy)
// ---------------------------------------------------------------------------

func (h *Handler) TenantResolveConflicts(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	h.resolveMigrationConflicts(w, r, actor, tenant.ID, false)
}

type conflictResolveItem struct {
	ConflictID   string `json:"conflict_id"`
	Decision     string `json:"decision"`
	ExpectedHash string `json:"expected_hash"`
}

func (h *Handler) resolveMigrationConflicts(w http.ResponseWriter, r *http.Request, actor authz.Actor, tenantID string, asPlatform bool) {
	var req struct {
		Items []conflictResolveItem `json:"items"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if len(req.Items) == 0 {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	// Inventory is scoped to the target tenant, so a conflict id that belongs
	// to another tenant never enters byID and resolves as not_found.
	_, conf, err := tenantmigrate.Inventory(ctx, h.pool(), tenantmigrate.Options{TenantID: tenantID})
	if err != nil {
		writeSAASError(w, err)
		return
	}
	byID := map[string]tenantmigrate.ConflictItem{}
	for _, it := range conf.Items {
		byID[it.ID] = it
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	results := []map[string]any{}
	httpStatus := http.StatusOK
	for _, item := range req.Items {
		res := map[string]any{"conflict_id": item.ConflictID, "decision": item.Decision, "status": "resolved"}
		c, ok := byID[item.ConflictID]
		if !ok {
			res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "not_found"}
			results = append(results, res)
			if httpStatus == http.StatusOK {
				httpStatus = http.StatusConflict
			}
			continue
		}
		if item.ExpectedHash != "" && c.ExpectedHash != "" && item.ExpectedHash != c.ExpectedHash {
			res = map[string]any{"conflict_id": item.ConflictID, "status": "skipped", "code": "conflict"}
			results = append(results, res)
			if httpStatus == http.StatusOK {
				httpStatus = http.StatusConflict
			}
			continue
		}
		switch c.Type {
		case "guest_membership":
			if item.Decision != "promote_member" && item.Decision != "keep_guest" {
				res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "validation_failed"}
				results = append(results, res)
				httpStatus = http.StatusUnprocessableEntity
				continue
			}
			if item.Decision == "promote_member" {
				if err := authz.AssertNotSelfGrant(actor.UserID, c.UserID); err != nil && !asPlatform {
					auditSelfGrantDenied(ctx, tx, r, actor, tenantID, "tenant.member.guest_promoted", "user", c.UserID)
					res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "self_grant_forbidden"}
					results = append(results, res)
					httpStatus = http.StatusUnprocessableEntity
					continue
				}
				if err := authz.AssertNotSelfGrant(actor.UserID, c.UserID); err != nil && asPlatform {
					// Even a platform admin who is somehow the guest cannot promote themselves.
					res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "self_grant_forbidden"}
					results = append(results, res)
					httpStatus = http.StatusUnprocessableEntity
					continue
				}
				tag, err := tx.Exec(ctx, `
					UPDATE tenant_membership
					SET role = CASE WHEN role = 'admin' THEN 'admin' ELSE 'member' END,
						status='active', joined_at=COALESCE(joined_at, now()), left_at=NULL, updated_at=now()
					WHERE tenant_id=$1::uuid AND user_id=$2::uuid
				`, tenantID, c.UserID)
				if err != nil {
					writeSAASError(w, err)
					return
				}
				if tag.RowsAffected() == 0 {
					// No membership row yet: create an active member. Never
					// downgrade an existing admin if a concurrent insert lands
					// first.
					if _, err := tx.Exec(ctx, `
						INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
						VALUES ($1::uuid, $2::uuid, 'member', 'active', now())
						ON CONFLICT (tenant_id, user_id) DO UPDATE
						SET role = CASE WHEN tenant_membership.role = 'admin' THEN 'admin' ELSE 'member' END,
							status='active', joined_at=COALESCE(tenant_membership.joined_at, now()), left_at=NULL, updated_at=now()
					`, tenantID, c.UserID); err != nil {
						writeSAASError(w, err)
						return
					}
				}
				if err := bumpUserAuthzEpoch(ctx, tx, c.UserID); err != nil {
					writeSAASError(w, err)
					return
				}
				_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.member.guest_promoted", ActorType: actorTypeForActor(actor), ActorID: actor.UserID, TargetType: "user", TargetID: c.UserID, Metadata: map[string]any{"workspace_id": c.WorkspaceID, "decision": "promote_member"}})
			}
			if err := recordConflictResolution(ctx, tx, c, item.Decision, actor); err != nil {
				writeSAASError(w, err)
				return
			}
		case "legacy_project_visibility", "legacy_private_project_admin_access":
			if item.Decision != "convert_project" && item.Decision != "keep_legacy" {
				res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "validation_failed"}
				results = append(results, res)
				httpStatus = http.StatusUnprocessableEntity
				continue
			}
			if item.Decision == "convert_project" {
				plan, err := h.computeProjectConversionPlan(ctx, c.WorkspaceID, c.ObjectID, actor.UserID)
				if err != nil {
					res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "not_found"}
					results = append(results, res)
					httpStatus = http.StatusConflict
					continue
				}
				if err := applyProjectConversion(ctx, tx, r, actor, tenantID, "", plan); err != nil {
					if err == authz.ErrSelfGrantForbidden {
						res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "self_grant_forbidden"}
						results = append(results, res)
						httpStatus = http.StatusUnprocessableEntity
						continue
					}
					writeSAASError(w, err)
					return
				}
				_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, WorkspaceID: c.WorkspaceID, ProjectID: c.ObjectID, Category: audit.CategoryProject, Action: "project.access.converted", ActorType: actorTypeForActor(actor), ActorID: actor.UserID, TargetType: "project", TargetID: c.ObjectID, Metadata: map[string]any{"added_members": plan.WillAdd}})
			} else {
				if err := recordConflictResolution(ctx, tx, c, item.Decision, actor); err != nil {
					writeSAASError(w, err)
					return
				}
			}
		default:
			if item.Decision != "keep_legacy" {
				res = map[string]any{"conflict_id": item.ConflictID, "status": "error", "code": "validation_failed"}
				results = append(results, res)
				httpStatus = http.StatusUnprocessableEntity
				continue
			}
			if err := recordConflictResolution(ctx, tx, c, item.Decision, actor); err != nil {
				writeSAASError(w, err)
				return
			}
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, WorkspaceID: c.WorkspaceID, ProjectID: projectIDForConflict(c), Category: audit.CategoryTenant, Action: "tenant.conflict.resolved", ActorType: actorTypeForActor(actor), ActorID: actor.UserID, TargetType: c.ObjectType, TargetID: c.ObjectID, Metadata: map[string]any{"conflict_id": c.ID, "conflict_type": c.Type, "decision": item.Decision}})
		results = append(results, res)
	}
	// Commit even on per-item errors so audit/partial resolutions persist.
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, httpStatus, map[string]any{"items": results, "results": results})
}

func actorTypeForActor(actor authz.Actor) string {
	if actor.PlatformAdmin {
		return audit.ActorPlatformAdmin
	}
	return audit.ActorUser
}

func projectIDForConflict(c tenantmigrate.ConflictItem) string {
	if c.ObjectType == "project" {
		return c.ObjectID
	}
	return ""
}

func recordConflictResolution(ctx context.Context, tx pgx.Tx, c tenantmigrate.ConflictItem, decision string, actor authz.Actor) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO migration_conflict_resolution (conflict_id, conflict_type, workspace_id, object_type, object_id, decision, resolved_by, metadata)
		VALUES ($1, $2, $3, $4, NULLIF($5,'')::uuid, $6, $7, '{}'::jsonb)
		ON CONFLICT (conflict_id) DO UPDATE SET decision=EXCLUDED.decision, resolved_by=EXCLUDED.resolved_by, resolved_at=now()
	`, c.ID, c.Type, nullText(c.WorkspaceID), c.ObjectType, c.ObjectID, decision, nullID(actor.UserID))
	return err
}
