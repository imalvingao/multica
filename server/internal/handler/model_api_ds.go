package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/modelapi"
)

const (
	// modelAPIWorkspaceChoicesRouteScopePrefix scopes model_command by
	// workspace so two workspaces in one tenant never share an idempotency
	// key namespace.
	modelAPIWorkspaceChoicesRouteScopePrefix = "PUT /api/workspaces/"
	modelAPIWorkspaceChoicesRouteScopeSuffix = "/model-api/choices"

	modelAPIActionWSChoicesUpdated  = "workspace_model_config.choices_updated"
	modelAPIActionWSChoicesNoop     = "workspace_model_config.choices_noop"
	modelAPIActionWSChoicesRejected = "workspace_model_config.choices_rejected"
	modelAPIActionWSChoicesFailed   = "workspace_model_config.choices_failed"

	modelAPIOutboxKindWSChoiceUpdated = "workspace_model_choice.updated"
)

func modelAPIWorkspaceChoicesRouteScope(workspaceID string) string {
	return modelAPIWorkspaceChoicesRouteScopePrefix + workspaceID + modelAPIWorkspaceChoicesRouteScopeSuffix
}

func modelAPIChoicesRequestDigest(req modelapi.PutChoicesRequest, ifMatch string) string {
	payload := struct {
		Body    modelapi.PutChoicesRequest `json:"body"`
		IfMatch string                     `json:"if_match"`
	}{Body: req, IfMatch: ifMatch}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// normalizePutChoicesRequest returns a defensive copy with an initialized map
// so digests and comparisons are deterministic.
func normalizePutChoicesRequest(req modelapi.PutChoicesRequest) modelapi.PutChoicesRequest {
	if req.Choices == nil {
		req.Choices = map[string]string{}
		return req
	}
	req.Choices = cloneModelStringMap(req.Choices)
	return req
}

func (h *Handler) recordWorkspaceModelAPIChoicesRejection(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordModelAPIOutcome(r, requestID, res.Actor, res.TenantID, res.WorkspaceID, "workspace", modelAPITargetWorkspaceConfig, res.WorkspaceID, modelAPIActionWSChoicesRejected, audit.ResultDenied, beforeVersion, nil, nil, ce)
}

func (h *Handler) recordWorkspaceModelAPIChoicesFailure(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordModelAPIOutcome(r, requestID, res.Actor, res.TenantID, res.WorkspaceID, "workspace", modelAPITargetWorkspaceConfig, res.WorkspaceID, modelAPIActionWSChoicesFailed, audit.ResultFailure, beforeVersion, nil, nil, ce)
}

// lockModelAPIWorkspaceOwnerAdminForWrite serializes workspace choice writes
// in the documented lock order (tenant root → workspace choice header →
// profiles by id). The tenant root row is locked FOR UPDATE so choice changes
// serialize against the shared tenant send/write-back fences held by the split
// worker. and rechecks the caller's current tenant membership and
// workspace owner/admin role under the locks. A revocation, demotion or
// tenant guest role committed while the request waited is therefore rejected
// before any idempotency lookup or write.
func lockModelAPIWorkspaceOwnerAdminForWrite(ctx context.Context, tx pgx.Tx, tenantID, workspaceID, userID string) *modelapi.ContractError {
	var tenantStatus string
	err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&tenantStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return modelAPINotFound()
	}
	if err != nil {
		slog.Error("model api: lock tenant failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	if tenantStatus != authz.TenantActive {
		return modelAPIForbidden()
	}
	var role, status string
	err = tx.QueryRow(ctx, `
		SELECT role, status FROM tenant_membership
		WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		FOR SHARE
	`, tenantID, userID).Scan(&role, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return modelAPINotFound()
	}
	if err != nil {
		slog.Error("model api: recheck tenant membership failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	if status != authz.MembershipActive {
		return modelAPIForbidden()
	}
	if role == authz.TenantRoleGuest {
		return modelAPIForbidden()
	}
	var workspaceTenant string
	err = tx.QueryRow(ctx, `SELECT tenant_id::text FROM workspace WHERE id=$1::uuid`, workspaceID).Scan(&workspaceTenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return modelAPINotFound()
	}
	if err != nil {
		slog.Error("model api: load workspace failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	if workspaceTenant != tenantID {
		return modelAPINotFound()
	}
	// Serialize first-create and updates for this workspace even when the
	// choice header row does not exist yet.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "model_api_workspace_choice|"+workspaceID); err != nil {
		slog.Error("model api: lock workspace choices failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	var workspaceRole string
	err = tx.QueryRow(ctx, `
		SELECT role FROM member
		WHERE workspace_id=$1::uuid AND user_id=$2::uuid
		FOR SHARE
	`, workspaceID, userID).Scan(&workspaceRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return modelAPIForbidden()
	}
	if err != nil {
		slog.Error("model api: recheck workspace membership failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	if workspaceRole != authz.WorkspaceRoleOwner && workspaceRole != authz.WorkspaceRoleAdmin {
		return modelAPIForbidden()
	}
	return nil
}

func lockModelAPIWorkspaceChoiceHeader(ctx context.Context, tx pgx.Tx, tenantID, workspaceID string) (int64, bool, error) {
	var choiceRev int64
	err := tx.QueryRow(ctx, `
		SELECT choice_rev FROM workspace_model_choice
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
		FOR UPDATE
	`, tenantID, workspaceID).Scan(&choiceRev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return choiceRev, true, nil
}

func insertModelWorkspaceOutbox(ctx context.Context, tx pgx.Tx, tenantID, workspaceID string, rev int64, kind string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1::uuid, $2, $3, $4)
	`, tenantID, workspaceID, rev, kind)
	return err
}

func modelWorkspaceChoicesAuditEvent(tenantID, workspaceID, action string, actor authz.Actor, beforeRev, afterRev int64, changedFields []string) audit.Event {
	meta := modelAPIAuditMetadata("workspace", modelAPITargetWorkspaceConfig, beforeRev, afterRev, changedFields, nil)
	meta["policy_rev_before"] = modelapi.WorkspacePolicyRev(beforeRev)
	meta["policy_rev_after"] = modelapi.WorkspacePolicyRev(afterRev)
	return audit.Event{
		TenantID:    tenantID,
		WorkspaceID: workspaceID,
		Category:    audit.CategoryModelAPI,
		Action:      action,
		ActorType:   audit.ActorUser,
		ActorID:     actor.UserID,
		TargetType:  modelAPITargetWorkspaceConfig,
		TargetID:    workspaceID,
		Result:      audit.ResultSuccess,
		Metadata:    meta,
	}
}

func writeModelAPIWorkspacePutSuccess(w http.ResponseWriter, status int, resp modelapi.WorkspaceConfigResponse, resultVersion int64) {
	w.Header().Set(modelAPIIdempotencyResultVersionHeader, strconv.FormatInt(resultVersion, 10))
	writeModelAPISuccess(w, status, modelapi.WorkspaceETag(resp.Rev, resp.ChoiceRev), resp)
}

func modelAPIChoicesOnlySupportedSteps(choices map[string]string) []string {
	steps := make([]string, 0, len(choices))
	for _, step := range modelapi.SupportedSteps {
		if _, ok := choices[step]; ok {
			steps = append(steps, step)
		}
	}
	return steps
}

// validateModelAPIChoiceTenancy maps cross-tenant profile ids to 404 NOT_FOUND
// before same-tenant availability validation so another tenant's profiles
// cannot be probed. Soft-deleted same-tenant ids are rejected as invalid.
func validateModelAPIChoiceTenancy(ctx context.Context, q dbExecutor, tenantID string, choices map[string]string) *modelapi.ContractError {
	if len(choices) == 0 {
		return nil
	}
	ids := make([]string, 0, len(choices))
	for _, id := range choices {
		ids = append(ids, id)
	}
	var sameTenantDeleted int
	if err := q.QueryRow(ctx, `
		SELECT count(*) FROM tenant_model_profile
		WHERE tenant_id=$1::uuid AND deleted_at IS NOT NULL AND id = ANY($2::text[])
	`, tenantID, ids).Scan(&sameTenantDeleted); err != nil {
		return modelAPIDependencyUnavailable()
	}
	if sameTenantDeleted > 0 {
		return modelAPIError(modelapi.CodeInvalidProfile, modelapi.ReasonPtr(modelapi.ReasonInvalid), "choices", "deleted profiles cannot be selected")
	}
	var crossTenantExists bool
	if err := q.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM tenant_model_profile p
			WHERE p.tenant_id <> $1::uuid
			  AND p.id = ANY($2::text[])
			  AND NOT EXISTS (
				SELECT 1 FROM tenant_model_profile own
				WHERE own.tenant_id = $1::uuid AND own.id = p.id
			  )
		)
	`, tenantID, ids).Scan(&crossTenantExists); err != nil {
		return modelAPIDependencyUnavailable()
	}
	if crossTenantExists {
		return modelAPINotFound()
	}
	return nil
}

// PutWorkspaceModelAPIChoices serves PUT /api/workspaces/{wid}/model-api/choices.
// It is a full replace of the workspace's explicit profile choices; an empty
// object restores inheritance. Only an active workspace owner/admin who is a
// non-guest active member of the workspace tenant may call it; only enabled
// profiles of the same tenant that support the step are accepted. Every
// accepted change advances only this workspace's choice_rev (and therefore its
// workspace policy revision) in the same transaction as its audit row, outbox
// event and idempotency command. Tenant config rev/generation are untouched.
func (h *Handler) PutWorkspaceModelAPIChoices(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPIWorkspaceOwnerAdmin(r)
	if ce != nil {
		h.recordWorkspaceModelAPIChoicesRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()

	idemHeader := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	idemKey, idemErr := uuid.Parse(idemHeader)
	if idemHeader == "" || idemErr != nil {
		ce := modelAPIInvalidBody("", "Idempotency-Key must be a valid UUID")
		h.recordWorkspaceModelAPIChoicesRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))

	body, ce := readModelAPIBody(r)
	if ce != nil {
		h.recordWorkspaceModelAPIChoicesRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req, ce := modelapi.ParsePutChoicesRequest(body)
	if ce != nil {
		h.recordWorkspaceModelAPIChoicesRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req = normalizePutChoicesRequest(req)
	requestDigest := modelAPIChoicesRequestDigest(req, ifMatch)
	routeScope := modelAPIWorkspaceChoicesRouteScope(res.WorkspaceID)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin transaction failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordWorkspaceModelAPIChoicesFailure(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	done := false
	defer func() {
		if !done {
			_ = tx.Rollback(ctx)
		}
	}()
	reject := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordWorkspaceModelAPIChoicesRejection(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}
	fail := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordWorkspaceModelAPIChoicesFailure(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}

	if ce := lockModelAPIWorkspaceOwnerAdminForWrite(ctx, tx, res.TenantID, res.WorkspaceID, res.Actor.UserID); ce != nil {
		if ce.Code == modelapi.CodeDependencyUnavailable {
			fail(0, ce)
		} else {
			reject(0, ce)
		}
		return
	}

	cmdRecord, err := loadModelAPICommand(ctx, tx, res.TenantID, res.Actor.UserID, routeScope, idemKey)
	if err != nil {
		slog.Error("model api: load choice command failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	state, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load config failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	currentChoiceRev, headerExists, err := lockModelAPIWorkspaceChoiceHeader(ctx, tx, res.TenantID, res.WorkspaceID)
	if err != nil {
		slog.Error("model api: lock workspace choice header failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	currentChoices := map[string]string{}
	if headerExists {
		currentChoices, err = loadWorkspaceModelChoiceItems(ctx, tx, res.TenantID, res.WorkspaceID)
		if err != nil {
			slog.Error("model api: load workspace choices failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
	}
	currentRev := int64(0)
	if state.root != nil {
		currentRev = state.root.Rev
	}

	switch outcome, resultVersion, cmdCE := resolveModelAPICommand(cmdRecord, requestDigest); outcome {
	case modelAPICommandConflict:
		reject(currentChoiceRev, cmdCE)
		return
	case modelAPICommandUnavailable:
		fail(currentChoiceRev, cmdCE)
		return
	case modelAPICommandReplay:
		resp := state.workspaceResponse(currentChoiceRev, currentChoices)
		if state.root == nil {
			resp = modelapi.UnconfiguredWorkspaceResponse()
		}
		if verifyErr := modelapi.ValidateWorkspaceConfigResponse(resp); verifyErr != nil {
			slog.Error("model api: invalid replayed workspace projection", "error", verifyErr)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		_ = tx.Rollback(ctx)
		done = true
		writeModelAPIWorkspacePutSuccess(w, http.StatusOK, resp, resultVersion)
		return
	}

	expectedETag := modelapi.WorkspaceETag(currentRev, currentChoiceRev)
	if ifMatch == "" {
		reject(currentChoiceRev, modelAPIError(modelapi.CodePreconditionRequired, nil, "", "If-Match header is required"))
		return
	}
	if ifMatch != expectedETag {
		reject(currentChoiceRev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource version does not match If-Match"))
		return
	}

	if ce := validateModelAPIChoiceTenancy(ctx, tx, res.TenantID, req.Choices); ce != nil {
		if ce.Code == modelapi.CodeDependencyUnavailable {
			fail(currentChoiceRev, ce)
		} else {
			reject(currentChoiceRev, ce)
		}
		return
	}
	if len(req.Choices) > 0 {
		if ce := modelapi.ValidateChoiceTargets(req.Choices, state.enabledProfiles()); ce != nil {
			reject(currentChoiceRev, ce)
			return
		}
	}

	// Unconfigured tenant: only clearing (empty choices) is representable.
	// No error surface for an empty request, and no header row is created.
	if state.root == nil {
		if headerExists {
			if _, err := tx.Exec(ctx, `DELETE FROM workspace_model_choice_item WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid`, res.TenantID, res.WorkspaceID); err != nil {
				slog.Error("model api: clear orphan choice items failed", "error", err)
				fail(currentChoiceRev, modelAPIDependencyUnavailable())
				return
			}
			if _, err := tx.Exec(ctx, `DELETE FROM workspace_model_choice WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid`, res.TenantID, res.WorkspaceID); err != nil {
				slog.Error("model api: clear orphan choice header failed", "error", err)
				fail(currentChoiceRev, modelAPIDependencyUnavailable())
				return
			}
		}
		resultVersion := modelapi.WorkspacePolicyRev(0)
		if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, routeScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &resultVersion); err != nil {
			slog.Error("model api: record empty choice command failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		action := modelAPIActionWSChoicesNoop
		afterVersion := currentChoiceRev
		var changed []string
		if headerExists {
			action = modelAPIActionWSChoicesUpdated
			afterVersion = 0
			changed = []string{"choices"}
		}
		ev := modelWorkspaceChoicesAuditEvent(res.TenantID, res.WorkspaceID, action, res.Actor, currentChoiceRev, afterVersion, changed)
		ev.RequestID = requestID
		if err := recordAudit(ctx, tx, r, ev); err != nil {
			slog.Error("model api: audit empty choices failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		resp := modelapi.UnconfiguredWorkspaceResponse()
		if err := modelapi.ValidateWorkspaceConfigResponse(resp); err != nil {
			slog.Error("model api: invalid unconfigured workspace projection", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("model api: commit empty choices failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		done = true
		writeModelAPIWorkspacePutSuccess(w, http.StatusOK, resp, resultVersion)
		return
	}

	noop := headerExists && modelMapsEqual(currentChoices, req.Choices)
	if !headerExists && len(req.Choices) == 0 {
		noop = true
	}
	if noop {
		resultVersion := modelapi.WorkspacePolicyRev(currentChoiceRev)
		if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, routeScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &resultVersion); err != nil {
			slog.Error("model api: record noop choice command failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		ev := modelWorkspaceChoicesAuditEvent(res.TenantID, res.WorkspaceID, modelAPIActionWSChoicesNoop, res.Actor, currentChoiceRev, currentChoiceRev, []string{})
		ev.RequestID = requestID
		if err := recordAudit(ctx, tx, r, ev); err != nil {
			slog.Error("model api: audit noop choices failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		resp := state.workspaceResponse(currentChoiceRev, currentChoices)
		if err := modelapi.ValidateWorkspaceConfigResponse(resp); err != nil {
			slog.Error("model api: invalid noop workspace projection", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("model api: commit noop choices failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
		done = true
		writeModelAPIWorkspacePutSuccess(w, http.StatusOK, resp, resultVersion)
		return
	}

	newChoiceRev := int64(1)
	if headerExists {
		if currentChoiceRev >= modelapi.MaxSafeInteger {
			reject(currentChoiceRev, modelAPIError(modelapi.CodeUnavailable, nil, "", "choice revision limit reached"))
			return
		}
		newChoiceRev = currentChoiceRev + 1
		if _, err := tx.Exec(ctx, `
			UPDATE workspace_model_choice
			SET choice_rev=$3, updated_at=$4::timestamptz, updated_by=$5::uuid
			WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
		`, res.TenantID, res.WorkspaceID, newChoiceRev, h.modelAPIClock(), res.Actor.UserID); err != nil {
			slog.Error("model api: update choice header failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
	} else {
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_model_choice (tenant_id, workspace_id, choice_rev, updated_at, updated_by)
			VALUES ($1::uuid, $2::uuid, $3, $4::timestamptz, $5::uuid)
		`, res.TenantID, res.WorkspaceID, newChoiceRev, h.modelAPIClock(), res.Actor.UserID); err != nil {
			slog.Error("model api: insert choice header failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, res.TenantID, res.WorkspaceID); err != nil {
		slog.Error("model api: clear choice items failed", "error", err)
		fail(currentChoiceRev, modelAPIDependencyUnavailable())
		return
	}
	for _, step := range modelAPIChoicesOnlySupportedSteps(req.Choices) {
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
			VALUES ($1::uuid, $2::uuid, $3, $4)
		`, res.TenantID, res.WorkspaceID, step, req.Choices[step]); err != nil {
			slog.Error("model api: insert choice item failed", "error", err)
			fail(currentChoiceRev, modelAPIDependencyUnavailable())
			return
		}
	}
	if err := insertModelWorkspaceOutbox(ctx, tx, res.TenantID, res.WorkspaceID, newChoiceRev, modelAPIOutboxKindWSChoiceUpdated); err != nil {
		slog.Error("model api: insert choice outbox failed", "error", err)
		fail(currentChoiceRev, modelAPIDependencyUnavailable())
		return
	}
	resultVersion := modelapi.WorkspacePolicyRev(newChoiceRev)
	if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, routeScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &resultVersion); err != nil {
		slog.Error("model api: record choice command failed", "error", err)
		fail(currentChoiceRev, modelAPIDependencyUnavailable())
		return
	}
	ev := modelWorkspaceChoicesAuditEvent(res.TenantID, res.WorkspaceID, modelAPIActionWSChoicesUpdated, res.Actor, currentChoiceRev, newChoiceRev, []string{"choices"})
	ev.RequestID = requestID
	if err := recordAudit(ctx, tx, r, ev); err != nil {
		slog.Error("model api: audit choice update failed", "error", err)
		fail(currentChoiceRev, modelAPIDependencyUnavailable())
		return
	}
	resp := state.workspaceResponse(newChoiceRev, req.Choices)
	if err := modelapi.ValidateWorkspaceConfigResponse(resp); err != nil {
		slog.Error("model api: invalid saved workspace projection", "error", err)
		fail(currentChoiceRev, modelAPIDependencyUnavailable())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("model api: commit choices failed", "error", err)
		fail(currentChoiceRev, modelAPIDependencyUnavailable())
		return
	}
	done = true
	writeModelAPIWorkspacePutSuccess(w, http.StatusOK, resp, resultVersion)
}

// loadWorkspaceModelChoiceItems reads the step→profile detail rows of an
// existing choice header. The caller already holds the header lock.
func loadWorkspaceModelChoiceItems(ctx context.Context, q dbExecutor, tenantID, workspaceID string) (map[string]string, error) {
	choices := map[string]string{}
	rows, err := q.Query(ctx, `
		SELECT step, profile_id FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
		ORDER BY step
	`, tenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var step, profileID string
		if err := rows.Scan(&step, &profileID); err != nil {
			return nil, err
		}
		choices[step] = profileID
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return choices, nil
}
