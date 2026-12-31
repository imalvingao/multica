package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/modelapi"
)

const (
	modelAPITenantRouteScope      = "PUT /api/tenants/{tid}/model-api"
	modelAPITenantStateRouteScope = "PUT /api/tenants/{tid}/model-api/state"
	modelAPICommandTTL            = 24 * time.Hour
	modelAPIMaxBodyBytes          = 1 << 20

	// modelAPIIdempotencyResultVersionHeader reports the revision produced by
	// the idempotent PUT command that owns the request's Idempotency-Key. It is
	// additive to the frozen response DTO and ETag: on first execution it
	// equals the response rev, while on a replay after later revisions it keeps
	// the original result_version and the DTO/ETag carry the current projection.
	modelAPIIdempotencyResultVersionHeader = "Idempotency-Result-Version"

	modelAPIOutboxKindCreated = "tenant_model_config.created"
	modelAPIOutboxKindUpdated = "tenant_model_config.updated"

	modelAPITargetTenantConfig    = "tenant_model_config"
	modelAPITargetWorkspaceConfig = "workspace_model_config"

	modelAPIActionCreated        = "tenant_model_config.created"
	modelAPIActionUpdated        = "tenant_model_config.updated"
	modelAPIActionStateUpdated   = "tenant_model_config.state_updated"
	modelAPIActionNoop           = "tenant_model_config.noop"
	modelAPIActionPutRejected    = "tenant_model_config.put_rejected"
	modelAPIActionPutFailed      = "tenant_model_config.put_failed"
	modelAPIActionStateRejected  = "tenant_model_config.state_rejected"
	modelAPIActionStateFailed    = "tenant_model_config.state_failed"
	modelAPIActionTenantReadDeny = "tenant_model_config.read_rejected"
	modelAPIActionTenantReadFail = "tenant_model_config.read_failed"
	modelAPIActionWSReadDenied   = "workspace_model_config.read_rejected"
	modelAPIActionWSReadFailed   = "workspace_model_config.read_failed"
)

func modelAPIError(code modelapi.ErrorCode, reason *modelapi.Reason, field, message string) *modelapi.ContractError {
	return &modelapi.ContractError{Code: code, Reason: reason, Field: field, Message: message}
}

func modelAPIInvalidBody(field, message string) *modelapi.ContractError {
	return modelAPIError(modelapi.CodeInvalidBody, modelapi.ReasonPtr(modelapi.ReasonInvalid), field, message)
}

func modelAPIForbidden() *modelapi.ContractError {
	return modelAPIError(modelapi.CodeForbidden, nil, "", "forbidden")
}

func modelAPINotFound() *modelapi.ContractError {
	return modelAPIError(modelapi.CodeNotFound, nil, "", "not found")
}

func modelAPIUnauthenticated() *modelapi.ContractError {
	return modelAPIError(modelapi.CodeUnauthenticated, nil, "", "unauthenticated")
}

func modelAPIDependencyUnavailable() *modelapi.ContractError {
	return modelAPIError(modelapi.CodeDependencyUnavailable, nil, "", "dependency unavailable")
}

// writeModelAPIError writes the frozen model-api error envelope and always
// disables caching.
func writeModelAPIError(w http.ResponseWriter, requestID string, ce *modelapi.ContractError) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, ce.Status(), ce.ToResponse(requestID))
}

func writeModelAPISuccess(w http.ResponseWriter, status int, etag string, payload any) {
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, payload)
}

// writeModelAPITenantPutSuccess writes a successful idempotent tenant write
// response (PUT T, PUT T/state and later PUT T/secret). The body and ETag
// always describe the current authorized projection, while
// Idempotency-Result-Version preserves the result version of the original
// idempotent command even when later revisions have advanced the projection.
func writeModelAPITenantPutSuccess(w http.ResponseWriter, status int, resp modelapi.TenantConfigResponse, resultVersion int64) {
	w.Header().Set(modelAPIIdempotencyResultVersionHeader, strconv.FormatInt(resultVersion, 10))
	writeModelAPISuccess(w, status, modelapi.TenantETag(resp.Rev), resp)
}

// modelAPIAuthResult carries the caller facts gathered during authorization so
// rejection audit rows can name the known scope and actor.
type modelAPIAuthResult struct {
	Actor            authz.Actor
	TenantID         string
	TenantStatus     string
	TenantRole       string
	MembershipStatus string
	WorkspaceID      string
	WorkspaceRole    string
}

func (h *Handler) modelAPIUserActor(r *http.Request) (authz.Actor, *modelapi.ContractError) {
	actor, err := h.actorFromRequest(r)
	if err != nil {
		return authz.Actor{}, modelAPIUnauthenticated()
	}
	if _, parseErr := uuid.Parse(actor.UserID); parseErr != nil {
		return authz.Actor{}, modelAPIUnauthenticated()
	}
	if actor.ActorType != authz.ActorUser {
		return actor, modelAPIForbidden()
	}
	return actor, nil
}

// authorizeModelAPITenantAdmin enforces the T endpoint permission: an active
// authenticated user who is an active admin of the target tenant. Workspace
// membership is deliberately not required. Agent actors, platform admins
// without tenant membership, plain members and guests are rejected.
func (h *Handler) authorizeModelAPITenantAdmin(r *http.Request) (modelAPIAuthResult, *modelapi.ContractError) {
	ctx := r.Context()
	var res modelAPIAuthResult
	tid := chi.URLParam(r, "tid")
	validTenant := false
	if _, err := uuid.Parse(tid); err == nil {
		validTenant = true
		res.TenantID = tid
	}
	actor, ce := h.modelAPIUserActor(r)
	res.Actor = actor
	if ce != nil {
		return res, ce
	}
	if !validTenant {
		return res, modelAPINotFound()
	}
	if hint := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); hint != "" && hint != tid {
		return res, modelAPIForbidden()
	}
	var tenantStatus string
	err := h.DB.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid`, tid).Scan(&tenantStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, modelAPINotFound()
	}
	if err != nil {
		return res, modelAPIDependencyUnavailable()
	}
	res.TenantID = tid
	res.TenantStatus = tenantStatus
	var role, status string
	err = h.DB.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tid, actor.UserID).Scan(&role, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, modelAPINotFound()
	}
	if err != nil {
		return res, modelAPIDependencyUnavailable()
	}
	res.TenantRole = role
	res.MembershipStatus = status
	if status != authz.MembershipActive {
		return res, modelAPIForbidden()
	}
	if tenantStatus != authz.TenantActive {
		return res, modelAPIForbidden()
	}
	if role != authz.TenantRoleAdmin {
		return res, modelAPIForbidden()
	}
	return res, nil
}

// authorizeModelAPIWorkspaceOwnerAdmin enforces the W endpoint permission: an
// active tenant member who is an active owner or admin of the target
// workspace. Tenant guests and non-members are excluded; platform-admin-only
// accounts have no tenant membership and are rejected as not found.
func (h *Handler) authorizeModelAPIWorkspaceOwnerAdmin(r *http.Request) (modelAPIAuthResult, *modelapi.ContractError) {
	ctx := r.Context()
	var res modelAPIAuthResult
	wid := chi.URLParam(r, "id")
	validWorkspace := false
	if _, err := uuid.Parse(wid); err == nil {
		validWorkspace = true
		res.WorkspaceID = wid
	}
	actor, ce := h.modelAPIUserActor(r)
	res.Actor = actor
	if ce != nil {
		return res, ce
	}
	if !validWorkspace {
		return res, modelAPINotFound()
	}
	var tenantID, tenantStatus, workspaceRole string
	err := h.DB.QueryRow(ctx, `
		SELECT COALESCE(w.tenant_id::text,''), COALESCE(t.status,''), COALESCE(m.role,'')
		FROM workspace w
		LEFT JOIN tenant t ON t.id = w.tenant_id
		LEFT JOIN member m ON m.workspace_id = w.id AND m.user_id = $2::uuid
		WHERE w.id = $1::uuid
	`, wid, actor.UserID).Scan(&tenantID, &tenantStatus, &workspaceRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, modelAPINotFound()
	}
	if err != nil {
		return res, modelAPIDependencyUnavailable()
	}
	if tenantID == "" || tenantStatus == "" {
		return res, modelAPINotFound()
	}
	res.TenantID = tenantID
	res.TenantStatus = tenantStatus
	res.WorkspaceRole = workspaceRole
	if hint := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); hint != "" && hint != tenantID {
		return res, modelAPIForbidden()
	}
	var role, status string
	err = h.DB.QueryRow(ctx, `
		SELECT role, status FROM tenant_membership
		WHERE tenant_id=$1::uuid AND user_id=$2::uuid
	`, tenantID, actor.UserID).Scan(&role, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, modelAPINotFound()
	}
	if err != nil {
		return res, modelAPIDependencyUnavailable()
	}
	res.TenantRole = role
	res.MembershipStatus = status
	if status != authz.MembershipActive {
		return res, modelAPIForbidden()
	}
	if role == authz.TenantRoleGuest {
		return res, modelAPIForbidden()
	}
	if tenantStatus != authz.TenantActive {
		return res, modelAPIForbidden()
	}
	if workspaceRole != authz.WorkspaceRoleOwner && workspaceRole != authz.WorkspaceRoleAdmin {
		return res, modelAPIForbidden()
	}
	return res, nil
}

func modelAPIAuditMetadata(scope, target string, beforeVersion int64, afterVersion any, changedFields []string, ce *modelapi.ContractError) map[string]any {
	if changedFields == nil {
		changedFields = []string{}
	}
	meta := map[string]any{
		"scope":          scope,
		"target":         target,
		"before_version": beforeVersion,
		"after_version":  afterVersion,
		"changed_fields": changedFields,
		"changed_count":  len(changedFields),
	}
	if ce != nil {
		meta["error_code"] = string(ce.Code)
		if ce.Field != "" {
			meta["field"] = ce.Field
		}
	}
	return meta
}

func (h *Handler) recordModelAPIOutcome(r *http.Request, requestID string, actor authz.Actor, tenantID, workspaceID, scope, targetType, targetID, action, result string, beforeVersion int64, afterVersion any, changedFields []string, ce *modelapi.ContractError) {
	actorType := actor.ActorType
	if actorType == "" {
		actorType = audit.ActorUser
	}
	actorID := ""
	if _, err := uuid.Parse(actor.UserID); err == nil {
		actorID = actor.UserID
	}
	ev := audit.Event{
		TenantID:    tenantID,
		WorkspaceID: workspaceID,
		Category:    audit.CategoryModelAPI,
		Action:      action,
		ActorType:   actorType,
		ActorID:     actorID,
		TargetType:  targetType,
		TargetID:    targetID,
		Result:      result,
		Metadata:    modelAPIAuditMetadata(scope, targetType, beforeVersion, afterVersion, changedFields, ce),
		RequestID:   requestID,
	}
	if ce != nil {
		ev.ReasonCode = string(ce.Code)
	}
	_ = recordAudit(r.Context(), h.DB, r, ev)
}

func (h *Handler) recordTenantModelAPIRejection(r *http.Request, requestID string, res modelAPIAuthResult, action string, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordModelAPIOutcome(r, requestID, res.Actor, res.TenantID, "", "tenant", modelAPITargetTenantConfig, res.TenantID, action, audit.ResultDenied, beforeVersion, nil, nil, ce)
}

func (h *Handler) recordTenantModelAPIFailure(r *http.Request, requestID string, res modelAPIAuthResult, action string, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordModelAPIOutcome(r, requestID, res.Actor, res.TenantID, "", "tenant", modelAPITargetTenantConfig, res.TenantID, action, audit.ResultFailure, beforeVersion, nil, nil, ce)
}

func (h *Handler) recordTenantModelAPIStateRejection(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionStateRejected, beforeVersion, ce)
}

func (h *Handler) recordTenantModelAPIStateFailure(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordTenantModelAPIFailure(r, requestID, res, modelAPIActionStateFailed, beforeVersion, ce)
}

func (h *Handler) recordWorkspaceModelAPIRejection(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordModelAPIOutcome(r, requestID, res.Actor, res.TenantID, res.WorkspaceID, "workspace", modelAPITargetWorkspaceConfig, res.WorkspaceID, modelAPIActionWSReadDenied, audit.ResultDenied, beforeVersion, nil, nil, ce)
}

func (h *Handler) recordWorkspaceModelAPIFailure(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordModelAPIOutcome(r, requestID, res.Actor, res.TenantID, res.WorkspaceID, "workspace", modelAPITargetWorkspaceConfig, res.WorkspaceID, modelAPIActionWSReadFailed, audit.ResultFailure, beforeVersion, nil, nil, ce)
}

type modelConfigRoot struct {
	BaseURL          string
	Environment      string
	EgressPermit     bool
	Enabled          bool
	Limits           modelapi.Limits
	DefaultProfiles  map[string]string
	SecretVersion    string
	SecretConfigured bool
	Rev              int64
	Generation       int64
	PolicyDigest     string
	RotationPending  bool
}

// modelConfigRootMinimal holds only scalar root fields (plus raw JSONB) so a
// disable can proceed without parsing or validating an older corrupted
// projection.
type modelConfigRootMinimal struct {
	BaseURL         string
	Environment     string
	EgressPermit    bool
	Enabled         bool
	LimitsRaw       []byte
	DefaultsRaw     []byte
	SecretVersion   string
	Rev             int64
	Generation      int64
	PolicyDigest    string
	RotationPending bool
}

type modelConfigState struct {
	root     *modelConfigRoot
	profiles []modelapi.Profile
}

func loadModelConfigRootMinimal(ctx context.Context, q dbExecutor, tenantID string) (*modelConfigRootMinimal, error) {
	var root modelConfigRootMinimal
	err := q.QueryRow(ctx, `
		SELECT base_url, environment, egress_permit, enabled, limits, default_profiles,
		       COALESCE(secret_version::text,''), rev, generation, policy_digest, rotation_pending
		FROM tenant_model_config
		WHERE tenant_id=$1::uuid
	`, tenantID).Scan(
		&root.BaseURL, &root.Environment, &root.EgressPermit, &root.Enabled,
		&root.LimitsRaw, &root.DefaultsRaw, &root.SecretVersion, &root.Rev,
		&root.Generation, &root.PolicyDigest, &root.RotationPending,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &root, nil
}

func loadModelConfigState(ctx context.Context, q dbExecutor, tenantID string) (*modelConfigState, error) {
	state := &modelConfigState{}
	var root modelConfigRoot
	var limitsRaw, defaultsRaw []byte
	var secretVersion string
	err := q.QueryRow(ctx, `
		SELECT base_url, environment, egress_permit, enabled, limits, default_profiles,
		       COALESCE(secret_version::text,''), rev, generation, policy_digest, rotation_pending
		FROM tenant_model_config
		WHERE tenant_id=$1::uuid
	`, tenantID).Scan(
		&root.BaseURL, &root.Environment, &root.EgressPermit, &root.Enabled,
		&limitsRaw, &defaultsRaw, &secretVersion, &root.Rev, &root.Generation, &root.PolicyDigest,
		&root.RotationPending,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		state.profiles = []modelapi.Profile{}
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(limitsRaw, &root.Limits); err != nil {
		return nil, err
	}
	root.DefaultProfiles = map[string]string{}
	if len(defaultsRaw) > 0 {
		if err := json.Unmarshal(defaultsRaw, &root.DefaultProfiles); err != nil {
			return nil, err
		}
		if root.DefaultProfiles == nil {
			root.DefaultProfiles = map[string]string{}
		}
	}
	root.SecretVersion = secretVersion
	root.SecretConfigured = secretVersion != ""
	state.root = &root

	rows, err := q.Query(ctx, `
		SELECT id, label, model, steps, enabled,
		       max_input_bytes, max_output_tokens, max_cost_per_call_micros
		FROM tenant_model_profile
		WHERE tenant_id=$1::uuid AND deleted_at IS NULL
		ORDER BY id
	`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	state.profiles = []modelapi.Profile{}
	for rows.Next() {
		var p modelapi.Profile
		if err := rows.Scan(&p.ID, &p.Label, &p.Model, &p.Steps, &p.Enabled,
			&p.MaxInputBytes, &p.MaxOutputTokens, &p.MaxCostPerCallMicros); err != nil {
			return nil, err
		}
		if p.Steps == nil {
			p.Steps = []string{}
		}
		state.profiles = append(state.profiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return state, nil
}

func modelProfileSupportsStep(profile modelapi.Profile, step string) bool {
	for _, s := range profile.Steps {
		if s == step {
			return true
		}
	}
	return false
}

func modelDefaultsComplete(defaults map[string]string, profiles []modelapi.Profile) bool {
	byID := make(map[string]modelapi.Profile, len(profiles))
	for _, p := range profiles {
		byID[p.ID] = p
	}
	for step, profileID := range defaults {
		if !modelapi.IsSupportedStep(step) {
			return false
		}
		profile, ok := byID[profileID]
		if !ok || !profile.Enabled || !modelProfileSupportsStep(profile, step) {
			return false
		}
	}
	for _, step := range modelapi.SupportedSteps {
		if _, ok := defaults[step]; !ok {
			return false
		}
	}
	return true
}

func (s *modelConfigState) availability() (bool, *modelapi.Reason) {
	if s.root == nil {
		return false, modelapi.ReasonPtr(modelapi.ReasonMissing)
	}
	if !s.root.Enabled {
		return false, modelapi.ReasonPtr(modelapi.ReasonDisabled)
	}
	if s.root.RotationPending {
		return false, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied)
	}
	if !s.root.EgressPermit {
		return false, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied)
	}
	if !s.root.SecretConfigured {
		return false, modelapi.ReasonPtr(modelapi.ReasonNoSecret)
	}
	if !modelDefaultsComplete(s.root.DefaultProfiles, s.profiles) {
		return false, modelapi.ReasonPtr(modelapi.ReasonInvalid)
	}
	return true, nil
}

func cloneModelProfiles(in []modelapi.Profile) []modelapi.Profile {
	out := make([]modelapi.Profile, 0, len(in))
	for _, p := range in {
		cp := p
		cp.Steps = append([]string{}, p.Steps...)
		out = append(out, cp)
	}
	return out
}

func cloneModelStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *modelConfigState) tenantResponse() modelapi.TenantConfigResponse {
	if s.root == nil {
		return modelapi.UnconfiguredTenantResponse()
	}
	available, reason := s.availability()
	limits := s.root.Limits
	return modelapi.TenantConfigResponse{
		Configured:       true,
		Rev:              s.root.Rev,
		Generation:       s.root.Generation,
		Enabled:          s.root.Enabled,
		BaseURL:          s.root.BaseURL,
		Environment:      s.root.Environment,
		EgressPermit:     s.root.EgressPermit,
		Limits:           &limits,
		DefaultProfiles:  cloneModelStringMap(s.root.DefaultProfiles),
		Profiles:         cloneModelProfiles(s.profiles),
		SecretConfigured: s.root.SecretConfigured,
		Available:        available,
		Reason:           reason,
	}
}

func (s *modelConfigState) enabledProfiles() []modelapi.Profile {
	enabled := make([]modelapi.Profile, 0, len(s.profiles))
	for _, p := range s.profiles {
		if p.Enabled {
			cp := p
			cp.Steps = append([]string{}, p.Steps...)
			enabled = append(enabled, cp)
		}
	}
	return enabled
}

func (s *modelConfigState) workspaceResponse(choiceRev int64, choices map[string]string) modelapi.WorkspaceConfigResponse {
	if s.root == nil {
		return modelapi.UnconfiguredWorkspaceResponse()
	}
	available, reason := s.availability()
	limits := s.root.Limits
	enabledProfiles := s.enabledProfiles()
	if choices == nil {
		choices = map[string]string{}
	} else {
		choices = cloneModelStringMap(choices)
	}
	return modelapi.WorkspaceConfigResponse{
		Configured:      true,
		Rev:             s.root.Rev,
		Generation:      s.root.Generation,
		Enabled:         s.root.Enabled,
		BaseURL:         s.root.BaseURL,
		Environment:     s.root.Environment,
		Limits:          &limits,
		DefaultProfiles: cloneModelStringMap(s.root.DefaultProfiles),
		Profiles:        enabledProfiles,
		Available:       available,
		Reason:          reason,
		ChoiceRev:       choiceRev,
		Choices:         choices,
		InvalidSteps:    modelapi.InvalidSteps(choices, enabledProfiles),
	}
}

func loadWorkspaceModelChoices(ctx context.Context, q dbExecutor, tenantID, workspaceID string) (int64, map[string]string, error) {
	choices := map[string]string{}
	var choiceRev int64
	err := q.QueryRow(ctx, `
		SELECT choice_rev FROM workspace_model_choice
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, tenantID, workspaceID).Scan(&choiceRev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, choices, nil
	}
	if err != nil {
		return 0, nil, err
	}
	rows, err := q.Query(ctx, `
		SELECT step, profile_id FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
		ORDER BY step
	`, tenantID, workspaceID)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var step, profileID string
		if err := rows.Scan(&step, &profileID); err != nil {
			return 0, nil, err
		}
		choices[step] = profileID
	}
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	return choiceRev, choices, nil
}

// runModelAPIRead runs a model API read on one read-only REPEATABLE READ
// snapshot so every row in one GET response describes the same committed
// revision and generation.
func (h *Handler) runModelAPIRead(ctx context.Context, fn func(q dbExecutor) error) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GetTenantModelAPI serves GET /api/tenants/{tid}/model-api.
func (h *Handler) GetTenantModelAPI(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPITenantAdmin(r)
	if ce != nil {
		h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionTenantReadDeny, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()
	var resp modelapi.TenantConfigResponse
	readRev := int64(0)
	err := h.runModelAPIRead(ctx, func(q dbExecutor) error {
		state, err := loadModelConfigState(ctx, q, res.TenantID)
		if err != nil {
			return err
		}
		resp = state.tenantResponse()
		readRev = resp.Rev
		return modelapi.ValidateTenantConfigResponse(resp)
	})
	if err != nil {
		slog.Error("model api: load tenant config failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPIFailure(r, requestID, res, modelAPIActionTenantReadFail, readRev, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	writeModelAPISuccess(w, http.StatusOK, modelapi.TenantETag(resp.Rev), resp)
}

// GetWorkspaceModelAPI serves GET /api/workspaces/{wid}/model-api.
func (h *Handler) GetWorkspaceModelAPI(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPIWorkspaceOwnerAdmin(r)
	if ce != nil {
		h.recordWorkspaceModelAPIRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()
	var resp modelapi.WorkspaceConfigResponse
	readRev := int64(0)
	err := h.runModelAPIRead(ctx, func(q dbExecutor) error {
		state, err := loadModelConfigState(ctx, q, res.TenantID)
		if err != nil {
			return err
		}
		var choiceRev int64
		choices := map[string]string{}
		if state.root != nil {
			choiceRev, choices, err = loadWorkspaceModelChoices(ctx, q, res.TenantID, res.WorkspaceID)
			if err != nil {
				return err
			}
		}
		resp = state.workspaceResponse(choiceRev, choices)
		readRev = resp.Rev
		return modelapi.ValidateWorkspaceConfigResponse(resp)
	})
	if err != nil {
		slog.Error("model api: load workspace config failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordWorkspaceModelAPIFailure(r, requestID, res, readRev, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	writeModelAPISuccess(w, http.StatusOK, modelapi.WorkspaceETag(resp.Rev, resp.ChoiceRev), resp)
}

func readModelAPIBody(r *http.Request) ([]byte, *modelapi.ContractError) {
	if r.Body == nil {
		return nil, modelAPIInvalidBody("", "request body is required")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, modelAPIMaxBodyBytes+1))
	if err != nil {
		return nil, modelAPIInvalidBody("", "request body could not be read")
	}
	if len(body) > modelAPIMaxBodyBytes {
		return nil, modelAPIInvalidBody("", "request body is too large")
	}
	return body, nil
}

func modelStepRank(step string) int {
	for i, s := range modelapi.SupportedSteps {
		if step == s {
			return i
		}
	}
	return len(modelapi.SupportedSteps)
}

// normalizePutTenantRequest canonicalizes profile order and step order so
// request digests and stored projections are stable. It preserves duplicates
// and unknown values so validation still rejects them.
func normalizePutTenantRequest(req modelapi.PutTenantRequest) modelapi.PutTenantRequest {
	if req.DefaultProfiles == nil {
		req.DefaultProfiles = map[string]string{}
	} else {
		req.DefaultProfiles = cloneModelStringMap(req.DefaultProfiles)
	}
	profiles := make([]modelapi.Profile, len(req.Profiles))
	for i, p := range req.Profiles {
		cp := p
		steps := append([]string{}, p.Steps...)
		sort.SliceStable(steps, func(a, b int) bool {
			return modelStepRank(steps[a]) < modelStepRank(steps[b])
		})
		cp.Steps = steps
		if cp.Steps == nil {
			cp.Steps = []string{}
		}
		profiles[i] = cp
	}
	sort.SliceStable(profiles, func(a, b int) bool {
		return profiles[a].ID < profiles[b].ID
	})
	req.Profiles = profiles
	return req
}

func modelAPIStateRequestDigest(req modelapi.PutStateRequest, ifMatch string) string {
	payload := struct {
		Body    modelapi.PutStateRequest `json:"body"`
		IfMatch string                   `json:"if_match"`
	}{Body: req, IfMatch: ifMatch}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type modelAPICommandRecord struct {
	Digest        string
	Status        string
	ResultVersion *int64
	ResultPayload []byte
	Active        bool
}

// loadModelAPICommand reads the 24h idempotency record for one actor and
// route scope. A missing record returns (nil, nil); an expired record is still
// returned with Active false so the caller can replace it.
func loadModelAPICommand(ctx context.Context, tx pgx.Tx, tenantID, actorID, routeScope string, key uuid.UUID) (*modelAPICommandRecord, error) {
	var rec modelAPICommandRecord
	err := tx.QueryRow(ctx, `
		SELECT request_digest, status, result_version, result_payload, expires_at > now()
		FROM model_command
		WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid
	`, tenantID, actorID, routeScope, key.String()).Scan(&rec.Digest, &rec.Status, &rec.ResultVersion, &rec.ResultPayload, &rec.Active)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

type modelAPICommandOutcome int

const (
	modelAPICommandProceed modelAPICommandOutcome = iota
	modelAPICommandReplay
	modelAPICommandConflict
	modelAPICommandUnavailable
)

// resolveModelAPICommand classifies an existing idempotency record: an active
// (unexpired) record either replays the original result version, reports a
// conflict (reused key, in-progress or previously failed command) or fails
// closed when a succeeded record lost its result version.
func resolveModelAPICommand(rec *modelAPICommandRecord, digest string) (modelAPICommandOutcome, int64, *modelapi.ContractError) {
	if rec == nil || !rec.Active {
		return modelAPICommandProceed, 0, nil
	}
	if rec.Digest != digest {
		return modelAPICommandConflict, 0, modelAPIError(modelapi.CodeKeyReused, nil, "", "idempotency key was reused with a different request")
	}
	switch rec.Status {
	case modelapi.CommandStatusSucceeded:
		if rec.ResultVersion == nil {
			return modelAPICommandUnavailable, 0, modelAPIDependencyUnavailable()
		}
		return modelAPICommandReplay, *rec.ResultVersion, nil
	case modelapi.CommandStatusInProgress:
		return modelAPICommandConflict, 0, modelAPIError(modelapi.CodeInProgress, nil, "", "request is still in progress")
	default:
		return modelAPICommandConflict, 0, modelAPIError(modelapi.CodeUnavailable, nil, "", "previous request failed")
	}
}

// lockModelAPITenantAdminForWrite serializes model API writes for one tenant on
// the tenant row and rechecks the tenant status and the caller's current active
// admin membership under lock. A revocation committed while the request waited
// for the lock is therefore rejected before any idempotency lookup or write.
func lockModelAPITenantAdminForWrite(ctx context.Context, tx pgx.Tx, tenantID, userID string) *modelapi.ContractError {
	return lockModelAPITenantAdmin(ctx, tx, tenantID, userID, true)
}

// lockModelAPITenantAdminForSend takes the shared side of the same tenant
// row fence used by writers (FOR SHARE conflicts with the writers' FOR UPDATE)
// and rechecks authorization under it. A write that started after this lock
// was granted waits until the caller releases; a write already in progress
// completes first so the caller observes the committed state.
func lockModelAPITenantAdminForSend(ctx context.Context, tx pgx.Tx, tenantID, userID string) *modelapi.ContractError {
	return lockModelAPITenantAdmin(ctx, tx, tenantID, userID, false)
}

func lockModelAPITenantAdmin(ctx context.Context, tx pgx.Tx, tenantID, userID string, forUpdate bool) *modelapi.ContractError {
	lockClause := "FOR SHARE"
	if forUpdate {
		lockClause = "FOR UPDATE"
	}
	var lockedTenantID, lockedTenantStatus string
	err := tx.QueryRow(ctx, `SELECT id::text, status FROM tenant WHERE id=$1::uuid `+lockClause, tenantID).Scan(&lockedTenantID, &lockedTenantStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return modelAPINotFound()
	}
	if err != nil {
		slog.Error("model api: lock tenant failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	if lockedTenantStatus != authz.TenantActive {
		return modelAPIForbidden()
	}
	var lockedMemberRole, lockedMembershipStatus string
	err = tx.QueryRow(ctx, `
		SELECT role, status FROM tenant_membership
		WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		FOR SHARE
	`, tenantID, userID).Scan(&lockedMemberRole, &lockedMembershipStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return modelAPINotFound()
	}
	if err != nil {
		slog.Error("model api: recheck tenant membership failed", "error", err)
		return modelAPIDependencyUnavailable()
	}
	if lockedMembershipStatus != authz.MembershipActive || lockedMemberRole != authz.TenantRoleAdmin {
		return modelAPIForbidden()
	}
	return nil
}

func modelAPIRequestDigest(req modelapi.PutTenantRequest, ifMatch string) string {
	payload := struct {
		Body    modelapi.PutTenantRequest `json:"body"`
		IfMatch string                    `json:"if_match"`
	}{Body: req, IfMatch: ifMatch}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func modelConfigDigest(baseURL, environment string, egressPermit, enabled bool, limits modelapi.Limits, defaults map[string]string, profiles []modelapi.Profile, secretVersion, policyDigest string) string {
	payload := struct {
		BaseURL         string             `json:"base_url"`
		Environment     string             `json:"environment"`
		EgressPermit    bool               `json:"egress_permit"`
		Enabled         bool               `json:"enabled"`
		Limits          modelapi.Limits    `json:"limits"`
		DefaultProfiles map[string]string  `json:"default_profiles"`
		Profiles        []modelapi.Profile `json:"profiles"`
		SecretVersion   string             `json:"secret_version"`
		PolicyDigest    string             `json:"policy_digest"`
	}{
		BaseURL:         baseURL,
		Environment:     environment,
		EgressPermit:    egressPermit,
		Enabled:         enabled,
		Limits:          limits,
		DefaultProfiles: defaults,
		Profiles:        profiles,
		SecretVersion:   secretVersion,
		PolicyDigest:    policyDigest,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func modelConfigRawDigest(baseURL, environment string, egressPermit, enabled bool, limitsRaw, defaultsRaw []byte, secretVersion, policyDigest string) string {
	if len(limitsRaw) == 0 {
		limitsRaw = []byte("null")
	}
	if len(defaultsRaw) == 0 {
		defaultsRaw = []byte("null")
	}
	payload := struct {
		BaseURL         string          `json:"base_url"`
		Environment     string          `json:"environment"`
		EgressPermit    bool            `json:"egress_permit"`
		Enabled         bool            `json:"enabled"`
		Limits          json.RawMessage `json:"limits"`
		DefaultProfiles json.RawMessage `json:"default_profiles"`
		SecretVersion   string          `json:"secret_version"`
		PolicyDigest    string          `json:"policy_digest"`
	}{
		BaseURL:         baseURL,
		Environment:     environment,
		EgressPermit:    egressPermit,
		Enabled:         enabled,
		Limits:          json.RawMessage(limitsRaw),
		DefaultProfiles: json.RawMessage(defaultsRaw),
		SecretVersion:   secretVersion,
		PolicyDigest:    policyDigest,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func modelMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func modelProfilesEqual(a, b []modelapi.Profile) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Label != b[i].Label ||
			a[i].Model != b[i].Model ||
			a[i].Enabled != b[i].Enabled ||
			a[i].MaxInputBytes != b[i].MaxInputBytes ||
			a[i].MaxOutputTokens != b[i].MaxOutputTokens ||
			a[i].MaxCostPerCallMicros != b[i].MaxCostPerCallMicros ||
			len(a[i].Steps) != len(b[i].Steps) {
			return false
		}
		for j := range a[i].Steps {
			if a[i].Steps[j] != b[i].Steps[j] {
				return false
			}
		}
	}
	return true
}

func modelConfigChangedFields(state *modelConfigState, req modelapi.PutTenantRequest, effectiveEnabled bool) []string {
	fields := make([]string, 0, 7)
	if state.root.BaseURL != req.BaseURL {
		fields = append(fields, "base_url")
	}
	if state.root.Environment != req.Environment {
		fields = append(fields, "environment")
	}
	if state.root.EgressPermit != req.EgressPermit {
		fields = append(fields, "egress_permit")
	}
	if state.root.Limits != req.Limits {
		fields = append(fields, "limits")
	}
	if !modelMapsEqual(state.root.DefaultProfiles, req.DefaultProfiles) {
		fields = append(fields, "default_profiles")
	}
	if !modelProfilesEqual(state.profiles, req.Profiles) {
		fields = append(fields, "profiles")
	}
	if state.root.Enabled != effectiveEnabled {
		fields = append(fields, "enabled")
	}
	return fields
}

func marshalModelJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}

func updateModelProfile(ctx context.Context, tx pgx.Tx, tenantID string, p modelapi.Profile) error {
	_, err := tx.Exec(ctx, `
		UPDATE tenant_model_profile
		SET label=$3, model=$4, steps=$5::text[], enabled=$6,
		    max_input_bytes=$7, max_output_tokens=$8, max_cost_per_call_micros=$9
		WHERE tenant_id=$1::uuid AND id=$2 AND deleted_at IS NULL
	`, tenantID, p.ID, p.Label, p.Model, p.Steps, p.Enabled,
		p.MaxInputBytes, p.MaxOutputTokens, p.MaxCostPerCallMicros)
	return err
}

func insertModelProfile(ctx context.Context, tx pgx.Tx, tenantID string, p modelapi.Profile) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled,
			max_input_bytes, max_output_tokens, max_cost_per_call_micros
		) VALUES ($1::uuid, $2, $3, $4, $5::text[], $6, $7, $8, $9)
	`, tenantID, p.ID, p.Label, p.Model, p.Steps, p.Enabled,
		p.MaxInputBytes, p.MaxOutputTokens, p.MaxCostPerCallMicros)
	return err
}

func upsertModelCommand(ctx context.Context, tx pgx.Tx, tenantID, actorID, routeScope string, key uuid.UUID, digest string, status string, resultVersion *int64) error {
	expiresAt := time.Now().UTC().Add(modelAPICommandTTL)
	_, err := tx.Exec(ctx, `
		INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, result_version, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, $7, $8)
		ON CONFLICT (tenant_id, actor_id, route_scope, key) DO UPDATE SET
			request_digest = EXCLUDED.request_digest,
			status = EXCLUDED.status,
			result_version = EXCLUDED.result_version,
			expires_at = EXCLUDED.expires_at,
			updated_at = now()
	`, tenantID, actorID, routeScope, key.String(), digest, status, resultVersion, expiresAt)
	return err
}

func insertModelOutbox(ctx context.Context, tx pgx.Tx, tenantID string, rev int64, kind string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1::uuid, $2, $3, $4)
	`, tenantID, modelapi.OutboxTenantScope, rev, kind)
	return err
}

func modelConfigAuditEvent(tenantID, action string, actor authz.Actor, beforeRev, afterRev int64, changedFields []string) audit.Event {
	return audit.Event{
		TenantID:   tenantID,
		Category:   audit.CategoryModelAPI,
		Action:     action,
		ActorType:  audit.ActorUser,
		ActorID:    actor.UserID,
		TargetType: modelAPITargetTenantConfig,
		TargetID:   tenantID,
		Result:     audit.ResultSuccess,
		Metadata:   modelAPIAuditMetadata("tenant", modelAPITargetTenantConfig, beforeRev, afterRev, changedFields, nil),
	}
}

// PutTenantModelAPI serves PUT /api/tenants/{tid}/model-api. The slice owns
// first-create under the tenant row lock and implements the full-save path so
// later writes share the same admission and projection semantics.
func (h *Handler) PutTenantModelAPI(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPITenantAdmin(r)
	if ce != nil {
		h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionPutRejected, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()

	idemHeader := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	idemKey, idemErr := uuid.Parse(idemHeader)
	if idemHeader == "" || idemErr != nil {
		ce := modelAPIInvalidBody("", "Idempotency-Key must be a valid UUID")
		h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionPutRejected, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))

	body, ce := readModelAPIBody(r)
	if ce != nil {
		h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionPutRejected, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req, ce := modelapi.DecodePutTenantRequest(body)
	if ce != nil {
		h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionPutRejected, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req = normalizePutTenantRequest(req)
	requestDigest := modelAPIRequestDigest(req, ifMatch)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin transaction failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPIFailure(r, requestID, res, modelAPIActionPutFailed, 0, ce)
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
		h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionPutRejected, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}
	fail := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordTenantModelAPIFailure(r, requestID, res, modelAPIActionPutFailed, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}

	// Serialize all writes for this tenant on the tenant row so two concurrent
	// first-creates cannot both observe an empty root. Authorization was checked
	// before the transaction for fast rejection; re-read and lock the tenant
	// status and the caller's current admin membership inside the transaction so
	// a revocation committed while this request waited for the lock cannot be
	// bypassed on first-create, update or replay.
	if ce := lockModelAPITenantAdminForWrite(ctx, tx, res.TenantID, res.Actor.UserID); ce != nil {
		if ce.Code == modelapi.CodeDependencyUnavailable {
			fail(0, ce)
		} else {
			reject(0, ce)
		}
		return
	}

	cmdRecord, err := loadModelAPICommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantRouteScope, idemKey)
	if err != nil {
		slog.Error("model api: load command failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}

	state, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load existing config failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	currentRev := int64(0)
	if state.root != nil {
		currentRev = state.root.Rev
	}

	switch outcome, resultVersion, cmdCE := resolveModelAPICommand(cmdRecord, requestDigest); outcome {
	case modelAPICommandConflict:
		reject(currentRev, cmdCE)
		return
	case modelAPICommandUnavailable:
		fail(currentRev, cmdCE)
		return
	case modelAPICommandReplay:
		resp := state.tenantResponse()
		if verifyErr := modelapi.ValidateTenantConfigResponse(resp); verifyErr != nil {
			slog.Error("model api: invalid replayed projection", "error", verifyErr)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		_ = tx.Rollback(ctx)
		done = true
		writeModelAPITenantPutSuccess(w, http.StatusOK, resp, resultVersion)
		return
	}

	expectedETag := modelapi.TenantETag(currentRev)
	if ifMatch == "" {
		reject(currentRev, modelAPIError(modelapi.CodePreconditionRequired, nil, "", "If-Match header is required"))
		return
	}
	if ifMatch != expectedETag {
		reject(currentRev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource version does not match If-Match"))
		return
	}

	effectiveEnabled := false
	if state.root != nil {
		effectiveEnabled = state.root.Enabled &&
			req.BaseURL == state.root.BaseURL &&
			req.Environment == state.root.Environment &&
			req.EgressPermit
	}
	if ce := modelapi.ValidatePutTenant(req, effectiveEnabled); ce != nil {
		reject(currentRev, ce)
		return
	}

	if state.root != nil {
		reqIDs := make([]string, 0, len(req.Profiles))
		for _, p := range req.Profiles {
			reqIDs = append(reqIDs, p.ID)
		}
		var reusedCount int
		err = tx.QueryRow(ctx, `
			SELECT count(*) FROM tenant_model_profile
			WHERE tenant_id=$1::uuid AND deleted_at IS NOT NULL AND id = ANY($2::text[])
		`, res.TenantID, reqIDs).Scan(&reusedCount)
		if err != nil {
			slog.Error("model api: check soft-deleted profiles failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if reusedCount > 0 {
			reject(currentRev, modelAPIError(modelapi.CodeInvalidProfile, modelapi.ReasonPtr(modelapi.ReasonInvalid), "profiles", "profile ids that were deleted cannot be reused"))
			return
		}
	}

	var changedFields []string
	noop := false
	if state.root == nil {
		changedFields = []string{"base_url", "environment", "egress_permit", "limits", "default_profiles", "profiles"}
	} else {
		changedFields = modelConfigChangedFields(state, req, effectiveEnabled)
		noop = len(changedFields) == 0
	}

	if noop {
		if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &currentRev); err != nil {
			slog.Error("model api: record noop command failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		ev := modelConfigAuditEvent(res.TenantID, modelAPIActionNoop, res.Actor, currentRev, currentRev, []string{})
		ev.RequestID = requestID
		if err := recordAudit(ctx, tx, r, ev); err != nil {
			slog.Error("model api: audit noop failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		resp := state.tenantResponse()
		if err := tx.Commit(ctx); err != nil {
			slog.Error("model api: commit noop failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		done = true
		writeModelAPITenantPutSuccess(w, http.StatusOK, resp, resp.Rev)
		return
	}

	newRev := int64(1)
	if state.root != nil {
		if state.root.Rev >= modelapi.MaxSafeInteger {
			reject(currentRev, modelAPIError(modelapi.CodeUnavailable, nil, "", "config revision limit reached"))
			return
		}
		newRev = state.root.Rev + 1
	}
	limitsJSON := marshalModelJSON(req.Limits)
	defaultsJSON := marshalModelJSON(req.DefaultProfiles)

	if state.root == nil {
		newDigest := modelConfigDigest(req.BaseURL, req.Environment, req.EgressPermit, false, req.Limits, req.DefaultProfiles, req.Profiles, "", "")
		_, err = tx.Exec(ctx, `
			INSERT INTO tenant_model_config (
				tenant_id, base_url, environment, egress_permit, enabled, limits, default_profiles,
				digest, created_by, updated_by
			) VALUES ($1::uuid, $2, $3, $4, false, $5::jsonb, $6::jsonb, $7, $8::uuid, $8::uuid)
		`, res.TenantID, req.BaseURL, req.Environment, req.EgressPermit, string(limitsJSON), string(defaultsJSON), newDigest, res.Actor.UserID)
		if err != nil {
			slog.Error("model api: create tenant config failed", "error", err)
			fail(0, modelAPIDependencyUnavailable())
			return
		}
		for _, p := range req.Profiles {
			if err := insertModelProfile(ctx, tx, res.TenantID, p); err != nil {
				slog.Error("model api: create profile failed", "error", err)
				fail(1, modelAPIDependencyUnavailable())
				return
			}
		}
		if err := insertModelOutbox(ctx, tx, res.TenantID, 1, modelAPIOutboxKindCreated); err != nil {
			slog.Error("model api: insert create outbox failed", "error", err)
			fail(1, modelAPIDependencyUnavailable())
			return
		}
	} else {
		existingProfiles := make(map[string]modelapi.Profile, len(state.profiles))
		for _, p := range state.profiles {
			existingProfiles[p.ID] = p
		}
		reqProfiles := make(map[string]modelapi.Profile, len(req.Profiles))
		for _, p := range req.Profiles {
			reqProfiles[p.ID] = p
		}
		omitted := make([]string, 0)
		for _, p := range state.profiles {
			if _, ok := reqProfiles[p.ID]; !ok {
				omitted = append(omitted, p.ID)
			}
		}
		sort.Strings(omitted)
		for _, id := range omitted {
			if _, err := tx.Exec(ctx, `
				UPDATE tenant_model_profile SET deleted_at=now()
				WHERE tenant_id=$1::uuid AND id=$2 AND deleted_at IS NULL
			`, res.TenantID, id); err != nil {
				slog.Error("model api: soft-delete profile failed", "error", err)
				fail(currentRev, modelAPIDependencyUnavailable())
				return
			}
		}
		oldCostLimit := state.root.Limits.MaxCostPerCallMicros
		updatedInPhaseA := make(map[string]bool, len(req.Profiles))
		for _, p := range req.Profiles {
			if _, exists := existingProfiles[p.ID]; exists && p.MaxCostPerCallMicros <= oldCostLimit {
				if err := updateModelProfile(ctx, tx, res.TenantID, p); err != nil {
					slog.Error("model api: update profile failed", "error", err)
					fail(currentRev, modelAPIDependencyUnavailable())
					return
				}
				updatedInPhaseA[p.ID] = true
			}
		}
		clearSecret := req.BaseURL != state.root.BaseURL || req.Environment != state.root.Environment
		newSecretVersion := state.root.SecretVersion
		if clearSecret {
			newSecretVersion = ""
		}
		newDigest := modelConfigDigest(req.BaseURL, req.Environment, req.EgressPermit, effectiveEnabled, req.Limits, req.DefaultProfiles, req.Profiles, newSecretVersion, state.root.PolicyDigest)
		var secretParam any
		if newSecretVersion != "" {
			secretParam = newSecretVersion
		}
		_, err = tx.Exec(ctx, `
			UPDATE tenant_model_config SET
				base_url=$2, environment=$3, egress_permit=$4, enabled=$5,
				limits=$6::jsonb, default_profiles=$7::jsonb, secret_version=$8::uuid,
				rev=$9, generation=nextval('tenant_model_generation_seq'),
				digest=$10, updated_at=now(), updated_by=$11::uuid
			WHERE tenant_id=$1::uuid
		`, res.TenantID, req.BaseURL, req.Environment, req.EgressPermit, effectiveEnabled,
			string(limitsJSON), string(defaultsJSON), secretParam, newRev, newDigest, res.Actor.UserID)
		if err != nil {
			slog.Error("model api: update tenant config failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		for _, p := range req.Profiles {
			if _, exists := existingProfiles[p.ID]; exists {
				if updatedInPhaseA[p.ID] {
					continue
				}
				if err := updateModelProfile(ctx, tx, res.TenantID, p); err != nil {
					slog.Error("model api: update profile phase B failed", "error", err)
					fail(currentRev, modelAPIDependencyUnavailable())
					return
				}
			} else {
				if err := insertModelProfile(ctx, tx, res.TenantID, p); err != nil {
					slog.Error("model api: insert profile failed", "error", err)
					fail(currentRev, modelAPIDependencyUnavailable())
					return
				}
			}
		}
		if err := insertModelOutbox(ctx, tx, res.TenantID, newRev, modelAPIOutboxKindUpdated); err != nil {
			slog.Error("model api: insert update outbox failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
	}

	if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &newRev); err != nil {
		slog.Error("model api: record command failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}

	action := modelAPIActionUpdated
	if state.root == nil {
		action = modelAPIActionCreated
	}
	ev := modelConfigAuditEvent(res.TenantID, action, res.Actor, currentRev, newRev, changedFields)
	ev.RequestID = requestID
	if err := recordAudit(ctx, tx, r, ev); err != nil {
		slog.Error("model api: audit write failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}

	newState, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: reload config failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	resp := newState.tenantResponse()
	if err := modelapi.ValidateTenantConfigResponse(resp); err != nil {
		slog.Error("model api: invalid saved projection", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("model api: commit config failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	done = true
	writeModelAPITenantPutSuccess(w, http.StatusOK, resp, resp.Rev)
}

// PutTenantModelAPIState serves PUT /api/tenants/{tid}/model-api/state. It
// independently enables or disables an existing tenant model config with the
// same idempotency, precondition, lock-order and audit rules as PUT T.
// Disabling never depends on the old configuration being semantically valid:
// it reads only minimal root fields, commits the disable atomically, and then
// returns the latest T projection or a safe 503 if that projection cannot be
// rendered. Enabling requires an egress permit, no pending credential rotation
// and a complete default profile for every supported step.
func (h *Handler) PutTenantModelAPIState(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPITenantAdmin(r)
	if ce != nil {
		h.recordTenantModelAPIStateRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()

	idemHeader := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	idemKey, idemErr := uuid.Parse(idemHeader)
	if idemHeader == "" || idemErr != nil {
		ce := modelAPIInvalidBody("", "Idempotency-Key must be a valid UUID")
		h.recordTenantModelAPIStateRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))

	body, ce := readModelAPIBody(r)
	if ce != nil {
		h.recordTenantModelAPIStateRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req, ce := modelapi.ParsePutStateRequest(body)
	if ce != nil {
		h.recordTenantModelAPIStateRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	requestDigest := modelAPIStateRequestDigest(req, ifMatch)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin state transaction failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPIStateFailure(r, requestID, res, 0, ce)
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
		h.recordTenantModelAPIStateRejection(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}
	fail := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordTenantModelAPIStateFailure(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}

	if ce := lockModelAPITenantAdminForWrite(ctx, tx, res.TenantID, res.Actor.UserID); ce != nil {
		if ce.Code == modelapi.CodeDependencyUnavailable {
			fail(0, ce)
		} else {
			reject(0, ce)
		}
		return
	}

	cmdRecord, err := loadModelAPICommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantStateRouteScope, idemKey)
	if err != nil {
		slog.Error("model api: load state command failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}

	root, err := loadModelConfigRootMinimal(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load minimal state root failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	currentRev := int64(0)
	if root != nil {
		currentRev = root.Rev
	}

	switch outcome, resultVersion, cmdCE := resolveModelAPICommand(cmdRecord, requestDigest); outcome {
	case modelAPICommandConflict:
		reject(currentRev, cmdCE)
		return
	case modelAPICommandUnavailable:
		fail(currentRev, cmdCE)
		return
	case modelAPICommandReplay:
		state, loadErr := loadModelConfigState(ctx, tx, res.TenantID)
		if loadErr == nil {
			resp := state.tenantResponse()
			if verifyErr := modelapi.ValidateTenantConfigResponse(resp); verifyErr == nil {
				_ = tx.Rollback(ctx)
				done = true
				writeModelAPITenantPutSuccess(w, http.StatusOK, resp, resultVersion)
				return
			} else {
				slog.Error("model api: invalid replayed state projection", "error", verifyErr)
			}
		} else {
			slog.Error("model api: unreadable replayed state projection", "error", loadErr)
		}
		_ = tx.Rollback(ctx)
		done = true
		writeModelAPIError(w, requestID, modelAPIDependencyUnavailable())
		return
	}

	expectedETag := modelapi.TenantETag(currentRev)
	if ifMatch == "" {
		reject(currentRev, modelAPIError(modelapi.CodePreconditionRequired, nil, "", "If-Match header is required"))
		return
	}
	if ifMatch != expectedETag {
		reject(currentRev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource version does not match If-Match"))
		return
	}
	if root == nil {
		reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonMissing), "enabled", "tenant model config is not configured"))
		return
	}
	if req.Enabled && root.RotationPending {
		reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied), "enabled", "enabling is blocked while credential rotation is pending"))
		return
	}

	if req.Enabled == root.Enabled {
		if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantStateRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &currentRev); err != nil {
			slog.Error("model api: record state noop command failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		ev := modelConfigAuditEvent(res.TenantID, modelAPIActionNoop, res.Actor, currentRev, currentRev, []string{})
		ev.RequestID = requestID
		if err := recordAudit(ctx, tx, r, ev); err != nil {
			slog.Error("model api: audit state noop failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		newState, err := loadModelConfigState(ctx, tx, res.TenantID)
		if err != nil {
			slog.Error("model api: reload state noop projection failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		resp := newState.tenantResponse()
		if err := modelapi.ValidateTenantConfigResponse(resp); err != nil {
			slog.Error("model api: invalid noop state projection", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("model api: commit state noop failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		done = true
		writeModelAPITenantPutSuccess(w, http.StatusOK, resp, currentRev)
		return
	}

	if root.Rev >= modelapi.MaxSafeInteger {
		reject(currentRev, modelAPIError(modelapi.CodeUnavailable, nil, "", "config revision limit reached"))
		return
	}
	newRev := root.Rev + 1

	if req.Enabled {
		state, err := loadModelConfigState(ctx, tx, res.TenantID)
		if err != nil {
			slog.Error("model api: load state for enable failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if !state.root.EgressPermit {
			reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied), "enabled", "enabling requires an egress permit"))
			return
		}
		if !modelDefaultsComplete(state.root.DefaultProfiles, state.profiles) {
			reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonInvalid), "default_profiles", "enabling requires a complete default profile for every supported step"))
			return
		}
		newDigest := modelConfigDigest(state.root.BaseURL, state.root.Environment, state.root.EgressPermit, true,
			state.root.Limits, state.root.DefaultProfiles, state.profiles, state.root.SecretVersion, state.root.PolicyDigest)
		_, err = tx.Exec(ctx, `
			UPDATE tenant_model_config SET
				enabled=true, rev=$2, generation=nextval('tenant_model_generation_seq'),
				digest=$3, updated_at=now(), updated_by=$4::uuid
			WHERE tenant_id=$1::uuid
		`, res.TenantID, newRev, newDigest, res.Actor.UserID)
		if err != nil {
			slog.Error("model api: update tenant config state failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if err := insertModelOutbox(ctx, tx, res.TenantID, newRev, modelAPIOutboxKindUpdated); err != nil {
			slog.Error("model api: insert state outbox failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantStateRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &newRev); err != nil {
			slog.Error("model api: record state command failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		ev := modelConfigAuditEvent(res.TenantID, modelAPIActionStateUpdated, res.Actor, currentRev, newRev, []string{"enabled"})
		ev.RequestID = requestID
		if err := recordAudit(ctx, tx, r, ev); err != nil {
			slog.Error("model api: audit state update failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		newState, err := loadModelConfigState(ctx, tx, res.TenantID)
		if err != nil {
			slog.Error("model api: reload state config failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		resp := newState.tenantResponse()
		if err := modelapi.ValidateTenantConfigResponse(resp); err != nil {
			slog.Error("model api: invalid saved state projection", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("model api: commit state config failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		done = true
		writeModelAPITenantPutSuccess(w, http.StatusOK, resp, newRev)
		return
	}

	// Disable path: do not parse or validate the old projection before or
	// after the atomic write. A best-effort full load is used only for the
	// stored digest and response rendering when it happens to be readable.
	newDigest := ""
	if state, loadErr := loadModelConfigState(ctx, tx, res.TenantID); loadErr == nil && state.root != nil {
		newDigest = modelConfigDigest(state.root.BaseURL, state.root.Environment, state.root.EgressPermit, false,
			state.root.Limits, state.root.DefaultProfiles, state.profiles, state.root.SecretVersion, state.root.PolicyDigest)
	} else {
		if loadErr != nil {
			slog.Warn("model api: disable with unreadable old projection", "error", loadErr)
		}
		newDigest = modelConfigRawDigest(root.BaseURL, root.Environment, root.EgressPermit, false,
			root.LimitsRaw, root.DefaultsRaw, root.SecretVersion, root.PolicyDigest)
	}
	_, err = tx.Exec(ctx, `
		UPDATE tenant_model_config SET
			enabled=false, rev=$2, generation=nextval('tenant_model_generation_seq'),
			digest=$3, updated_at=now(), updated_by=$4::uuid
		WHERE tenant_id=$1::uuid
	`, res.TenantID, newRev, newDigest, res.Actor.UserID)
	if err != nil {
		slog.Error("model api: update tenant config disable failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	if err := insertModelOutbox(ctx, tx, res.TenantID, newRev, modelAPIOutboxKindUpdated); err != nil {
		slog.Error("model api: insert disable outbox failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantStateRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &newRev); err != nil {
		slog.Error("model api: record disable command failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	ev := modelConfigAuditEvent(res.TenantID, modelAPIActionStateUpdated, res.Actor, currentRev, newRev, []string{"enabled"})
	ev.RequestID = requestID
	if err := recordAudit(ctx, tx, r, ev); err != nil {
		slog.Error("model api: audit disable state update failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	var resp modelapi.TenantConfigResponse
	projectionOK := false
	if newState, loadErr := loadModelConfigState(ctx, tx, res.TenantID); loadErr != nil {
		slog.Error("model api: disabled config projection unreadable", "error", loadErr)
	} else {
		resp = newState.tenantResponse()
		if verifyErr := modelapi.ValidateTenantConfigResponse(resp); verifyErr != nil {
			slog.Error("model api: disabled config projection invalid", "error", verifyErr)
		} else {
			projectionOK = true
		}
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("model api: commit disable config failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	done = true
	if !projectionOK {
		writeModelAPIError(w, requestID, modelAPIDependencyUnavailable())
		return
	}
	writeModelAPITenantPutSuccess(w, http.StatusOK, resp, newRev)
}
