package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

const (
	modelAPITenantSecretRouteScope = "PUT /api/tenants/{tid}/model-api/secret"
	modelAPITenantTestRouteScope   = "POST /api/tenants/{tid}/model-api/test"

	// modelAPIProbePerMinuteLimit is the fixed per-tenant probe budget per
	// calendar minute. The tenant's shared max_requests_per_minute limit can
	// only tighten it.
	modelAPIProbePerMinuteLimit = 3
	// modelAPIProbeTimeout bounds one probe call including connect, TLS,
	// request write and response read.
	modelAPIProbeTimeout = 5 * time.Second
	// modelAPIProbeMaxResponseBytes bounds the probe response body.
	modelAPIProbeMaxResponseBytes = 64 * 1024
	// modelAPIProbeMaxTokens caps probe completion tokens.
	modelAPIProbeMaxTokens = 16

	// modelAPIProbeSystemPrompt and modelAPIProbeUserPrompt are the fixed
	// non-business probe prompts. Callers cannot supply prompts, headers,
	// URLs or business data.
	modelAPIProbeSystemPrompt = "You are a connectivity probe. Reply with the single word OK."
	modelAPIProbeUserPrompt   = "Reply with OK."

	modelAPIActionSecretBound    = "tenant_model_config.secret_bound"
	modelAPIActionSecretRejected = "tenant_model_config.secret_rejected"
	modelAPIActionSecretFailed   = "tenant_model_config.secret_failed"
	modelAPIActionTestDispatched = "tenant_model_config.test_dispatched"
	modelAPIActionTestSucceeded  = "tenant_model_config.test_succeeded"
	modelAPIActionTestRejected   = "tenant_model_config.test_rejected"
	modelAPIActionTestFailed     = "tenant_model_config.test_failed"
)

func (h *Handler) modelAPIClock() time.Time {
	if h.ModelAPINow != nil {
		return h.ModelAPINow().UTC()
	}
	return time.Now().UTC()
}

func (h *Handler) recordTenantModelAPISecretRejection(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionSecretRejected, beforeVersion, ce)
}

func (h *Handler) recordTenantModelAPISecretFailure(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordTenantModelAPIFailure(r, requestID, res, modelAPIActionSecretFailed, beforeVersion, ce)
}

func (h *Handler) recordTenantModelAPITestRejection(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordTenantModelAPIRejection(r, requestID, res, modelAPIActionTestRejected, beforeVersion, ce)
}

func (h *Handler) recordTenantModelAPITestFailure(r *http.Request, requestID string, res modelAPIAuthResult, beforeVersion int64, ce *modelapi.ContractError) {
	h.recordTenantModelAPIFailure(r, requestID, res, modelAPIActionTestFailed, beforeVersion, ce)
}

func modelAPISecretRequestDigest(req modelapi.PutSecretRequest, ifMatch string) string {
	payload := struct {
		Body    modelapi.PutSecretRequest `json:"body"`
		IfMatch string                    `json:"if_match"`
	}{Body: req, IfMatch: ifMatch}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func modelAPITestRequestDigest(req modelapi.TestRequest, ifMatch string) string {
	payload := struct {
		Body    modelapi.TestRequest `json:"body"`
		IfMatch string               `json:"if_match"`
	}{Body: req, IfMatch: ifMatch}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (h *Handler) modelAPISecretCatalog() (*modelapi.SecretCatalog, error) {
	if h.ModelAPISecretCatalog != nil {
		return h.ModelAPISecretCatalog()
	}
	return modelapi.LoadSecretCatalogFromEnv()
}

// checkModelAPISecretBinding verifies deployment version validity and obtains
// a readability proof without reading credential plaintext. Management
// endpoints and probe admission call this; only the authorized send boundary
// calls ResolveSecret.
func (h *Handler) checkModelAPISecretBinding(catalog *modelapi.SecretCatalog, tenantUUID, versionID uuid.UUID, baseURL, environment string, forBind bool) *modelapi.ContractError {
	field := "profile_id"
	if forBind {
		field = "version_id"
	}
	if _, bindingErr := catalog.LookupBinding(tenantUUID, versionID, baseURL, environment, h.modelAPIClock()); bindingErr != nil {
		if forBind && bindingErr.Status == modelapi.SecretBindingNotFound {
			return modelAPINotFound()
		}
		return modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied), field, "credential version is not valid for this endpoint, environment or time window")
	}
	if err := catalog.ProveReadable(tenantUUID, versionID); err != nil {
		if forBind {
			return modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonNoSecret), "version_id", "credential version file is unreadable")
		}
		return modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonNoSecret), "profile_id", "credential file is unavailable")
	}
	return nil
}

// modelAPISendFence owns the shared tenant row lock taken by the probe send
// boundary. Release must run once the request bytes have been written (or the
// send aborted) so writes can proceed without waiting for the provider
// response.
type modelAPISendFence struct {
	tx   pgx.Tx
	once sync.Once
}

func (f *modelAPISendFence) Release() {
	if f == nil || f.tx == nil {
		return
	}
	f.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = f.tx.Rollback(ctx)
	})
}

type modelAPIProbeAdmission struct {
	Rev                int64
	Generation         int64
	BaseURL            string
	Environment        string
	SecretVersion      string
	ProfileID          string
	Model              string
	MaxOutputTokens    int64
	CatalogFingerprint string
}

// PutTenantModelAPISecret serves PUT /api/tenants/{tid}/model-api/secret. It
// binds a deployment-provided immutable credential version to a saved tenant
// config. Binding is only allowed while the config is disabled; replacing an
// existing version first persists rotation_pending in its own committed
// transaction so a failed replacement keeps the old version blocked from
// being re-enabled.
func (h *Handler) PutTenantModelAPISecret(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPITenantAdmin(r)
	if ce != nil {
		h.recordTenantModelAPISecretRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()

	idemHeader := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	idemKey, idemErr := uuid.Parse(idemHeader)
	if idemHeader == "" || idemErr != nil {
		ce := modelAPIInvalidBody("", "Idempotency-Key must be a valid UUID")
		h.recordTenantModelAPISecretRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))

	body, ce := readModelAPIBody(r)
	if ce != nil {
		h.recordTenantModelAPISecretRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req, ce := modelapi.ParsePutSecretRequest(body)
	if ce != nil {
		h.recordTenantModelAPISecretRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	requestDigest := modelAPISecretRequestDigest(req, ifMatch)

	// Phase 1: authorize under lock, resolve idempotency/precondition and, for
	// a replacement, persist rotation_pending before any credential validation
	// can fail.
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin secret transaction failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPISecretFailure(r, requestID, res, 0, ce)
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
		h.recordTenantModelAPISecretRejection(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}
	fail := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordTenantModelAPISecretFailure(r, requestID, res, beforeVersion, ce)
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
	cmdRecord, err := loadModelAPICommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantSecretRouteScope, idemKey)
	if err != nil {
		slog.Error("model api: load secret command failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	root, err := loadModelConfigRootMinimal(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load minimal secret root failed", "error", err)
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
		if loadErr != nil {
			slog.Error("model api: load replayed secret projection failed", "error", loadErr)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		resp := state.tenantResponse()
		if verifyErr := modelapi.ValidateTenantConfigResponse(resp); verifyErr != nil {
			slog.Error("model api: invalid replayed secret projection", "error", verifyErr)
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
	if root == nil {
		reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonMissing), "version_id", "tenant model config is not configured"))
		return
	}
	if root.Enabled {
		reject(currentRev, modelAPIError(modelapi.CodeUnavailable, nil, "", "disable the model config before binding a credential version"))
		return
	}

	newVersionID := req.VersionID.String()
	sameVersion := root.SecretVersion != "" && strings.EqualFold(root.SecretVersion, newVersionID)
	if sameVersion {
		if root.RotationPending {
			reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied), "version_id", "the previous credential version cannot be restored while rotation is pending"))
			return
		}
		// A same-version bind is a noop for rev/generation, but must still
		// revalidate the current catalog state (revocation, expiry, endpoint,
		// environment and readable file proof) before reporting success.
		catalog, catalogErr := h.modelAPISecretCatalog()
		if catalogErr != nil {
			slog.Error("model api: credential deployment is unavailable", "error", catalogErr)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		tenantUUID, parseErr := uuid.Parse(res.TenantID)
		if parseErr != nil {
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if ce := h.checkModelAPISecretBinding(catalog, tenantUUID, req.VersionID, root.BaseURL, root.Environment, true); ce != nil {
			reject(currentRev, ce)
			return
		}
		if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantSecretRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &currentRev); err != nil {
			slog.Error("model api: record secret noop command failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		ev := modelConfigAuditEvent(res.TenantID, modelAPIActionNoop, res.Actor, currentRev, currentRev, []string{})
		ev.RequestID = requestID
		if err := recordAudit(ctx, tx, r, ev); err != nil {
			slog.Error("model api: audit secret noop failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		state, loadErr := loadModelConfigState(ctx, tx, res.TenantID)
		if loadErr != nil {
			slog.Error("model api: load noop secret projection failed", "error", loadErr)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		resp := state.tenantResponse()
		if verifyErr := modelapi.ValidateTenantConfigResponse(resp); verifyErr != nil {
			slog.Error("model api: invalid noop secret projection", "error", verifyErr)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		if err := tx.Commit(ctx); err != nil {
			slog.Error("model api: commit secret noop failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
		done = true
		writeModelAPITenantPutSuccess(w, http.StatusOK, resp, currentRev)
		return
	}

	replacementPending := root.SecretVersion != ""
	if replacementPending && !root.RotationPending {
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_model_config
			SET rotation_pending=true, updated_at=now(), updated_by=$2::uuid
			WHERE tenant_id=$1::uuid AND rev=$3
		`, res.TenantID, res.Actor.UserID, currentRev); err != nil {
			slog.Error("model api: persist rotation_pending failed", "error", err)
			fail(currentRev, modelAPIDependencyUnavailable())
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("model api: commit secret admission failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	done = true

	h.bindTenantModelAPISecret(w, r, requestID, res, req, idemKey, requestDigest, ifMatch, currentRev)
}

// bindTenantModelAPISecret runs phase 2 of PUT T/secret: validate the
// deployment credential version, clear rotation_pending, advance rev and
// generation once and return the latest T projection.
func (h *Handler) bindTenantModelAPISecret(w http.ResponseWriter, r *http.Request, requestID string, res modelAPIAuthResult, req modelapi.PutSecretRequest, idemKey uuid.UUID, requestDigest, ifMatch string, expectedRev int64) {
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin secret bind transaction failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPISecretFailure(r, requestID, res, expectedRev, ce)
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
		h.recordTenantModelAPISecretRejection(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}
	fail := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordTenantModelAPISecretFailure(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}

	if ce := lockModelAPITenantAdminForWrite(ctx, tx, res.TenantID, res.Actor.UserID); ce != nil {
		if ce.Code == modelapi.CodeDependencyUnavailable {
			fail(expectedRev, ce)
		} else {
			reject(expectedRev, ce)
		}
		return
	}
	cmdRecord, err := loadModelAPICommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantSecretRouteScope, idemKey)
	if err != nil {
		slog.Error("model api: load secret command failed", "error", err)
		fail(expectedRev, modelAPIDependencyUnavailable())
		return
	}
	root, err := loadModelConfigRootMinimal(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load minimal secret root failed", "error", err)
		fail(expectedRev, modelAPIDependencyUnavailable())
		return
	}
	if root == nil {
		reject(expectedRev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource changed during credential binding"))
		return
	}
	switch outcome, resultVersion, cmdCE := resolveModelAPICommand(cmdRecord, requestDigest); outcome {
	case modelAPICommandConflict:
		reject(root.Rev, cmdCE)
		return
	case modelAPICommandUnavailable:
		fail(root.Rev, cmdCE)
		return
	case modelAPICommandReplay:
		state, loadErr := loadModelConfigState(ctx, tx, res.TenantID)
		if loadErr != nil {
			fail(root.Rev, modelAPIDependencyUnavailable())
			return
		}
		resp := state.tenantResponse()
		if verifyErr := modelapi.ValidateTenantConfigResponse(resp); verifyErr != nil {
			fail(root.Rev, modelAPIDependencyUnavailable())
			return
		}
		_ = tx.Rollback(ctx)
		done = true
		writeModelAPITenantPutSuccess(w, http.StatusOK, resp, resultVersion)
		return
	}
	if root.Rev != expectedRev || ifMatch != modelapi.TenantETag(root.Rev) {
		reject(root.Rev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource version does not match If-Match"))
		return
	}
	if root.Enabled {
		reject(root.Rev, modelAPIError(modelapi.CodeUnavailable, nil, "", "disable the model config before binding a credential version"))
		return
	}
	if root.SecretVersion != "" && strings.EqualFold(root.SecretVersion, req.VersionID.String()) && root.RotationPending {
		reject(root.Rev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied), "version_id", "the previous credential version cannot be restored while rotation is pending"))
		return
	}

	catalog, err := h.modelAPISecretCatalog()
	if err != nil {
		slog.Error("model api: credential deployment is unavailable", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	tenantUUID, err := uuid.Parse(res.TenantID)
	if err != nil {
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	// Management binding only obtains a readability proof; credential
	// plaintext is read exclusively by the authorized send boundary.
	if ce := h.checkModelAPISecretBinding(catalog, tenantUUID, req.VersionID, root.BaseURL, root.Environment, true); ce != nil {
		reject(root.Rev, ce)
		return
	}
	state, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load config for secret bind failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	if state.root == nil {
		reject(root.Rev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource changed during credential binding"))
		return
	}
	if root.Rev >= modelapi.MaxSafeInteger {
		reject(root.Rev, modelAPIError(modelapi.CodeUnavailable, nil, "", "config revision limit reached"))
		return
	}
	newRev := root.Rev + 1
	newVersionID := req.VersionID.String()
	newDigest := modelConfigDigest(state.root.BaseURL, state.root.Environment, state.root.EgressPermit, state.root.Enabled,
		state.root.Limits, state.root.DefaultProfiles, state.profiles, newVersionID, state.root.PolicyDigest)
	tag, err := tx.Exec(ctx, `
		UPDATE tenant_model_config SET
			secret_version=$2::uuid, rotation_pending=false, rev=$3,
			generation=nextval('tenant_model_generation_seq'),
			digest=$4, updated_at=now(), updated_by=$5::uuid
		WHERE tenant_id=$1::uuid AND rev=$6
	`, res.TenantID, newVersionID, newRev, newDigest, res.Actor.UserID, expectedRev)
	if err != nil {
		slog.Error("model api: bind credential version failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	if tag.RowsAffected() != 1 {
		reject(root.Rev, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "resource version does not match If-Match"))
		return
	}
	if err := insertModelOutbox(ctx, tx, res.TenantID, newRev, modelAPIOutboxKindUpdated); err != nil {
		slog.Error("model api: insert secret outbox failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	if err := upsertModelCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantSecretRouteScope, idemKey, requestDigest, modelapi.CommandStatusSucceeded, &newRev); err != nil {
		slog.Error("model api: record secret command failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	ev := modelConfigAuditEvent(res.TenantID, modelAPIActionSecretBound, res.Actor, root.Rev, newRev, []string{"secret_version"})
	ev.RequestID = requestID
	if err := recordAudit(ctx, tx, r, ev); err != nil {
		slog.Error("model api: audit secret bind failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	newState, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: reload bound secret config failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	resp := newState.tenantResponse()
	if err := modelapi.ValidateTenantConfigResponse(resp); err != nil {
		slog.Error("model api: invalid bound secret projection", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("model api: commit secret bind failed", "error", err)
		fail(root.Rev, modelAPIDependencyUnavailable())
		return
	}
	done = true
	writeModelAPITenantPutSuccess(w, http.StatusOK, resp, newRev)
}

type modelAPITestResultPayload struct {
	LatencyMS int64  `json:"latency_ms"`
	RequestID string `json:"request_id"`
}

type modelAPITestErrorPayload struct {
	Code   string           `json:"code"`
	Reason *modelapi.Reason `json:"reason"`
	Field  string           `json:"field,omitempty"`
}

type modelAPITestCommandOutcome int

const (
	modelAPITestProceed modelAPITestCommandOutcome = iota
	modelAPITestReplaySucceeded
	modelAPITestReplayFailed
	modelAPITestConflict
	modelAPITestUnavailable
)

func resolveModelAPITestCommand(rec *modelAPICommandRecord, digest string) (modelAPITestCommandOutcome, int64, []byte, *modelapi.ContractError) {
	if rec == nil || !rec.Active {
		return modelAPITestProceed, 0, nil, nil
	}
	if rec.Digest != digest {
		return modelAPITestConflict, 0, nil, modelAPIError(modelapi.CodeKeyReused, nil, "", "idempotency key was reused with a different request")
	}
	if rec.ResultVersion == nil {
		return modelAPITestUnavailable, 0, nil, modelAPIDependencyUnavailable()
	}
	switch rec.Status {
	case modelapi.CommandStatusSucceeded:
		return modelAPITestReplaySucceeded, *rec.ResultVersion, rec.ResultPayload, nil
	case modelapi.CommandStatusFailed:
		return modelAPITestReplayFailed, *rec.ResultVersion, rec.ResultPayload, nil
	case modelapi.CommandStatusInProgress:
		return modelAPITestConflict, 0, nil, modelAPIError(modelapi.CodeInProgress, nil, "", "request is still in progress")
	default:
		return modelAPITestConflict, 0, nil, modelAPIError(modelapi.CodeUnavailable, nil, "", "previous request cannot be replayed")
	}
}

func writeModelAPITestSuccess(w http.ResponseWriter, resultVersion int64, resp modelapi.TestResponse) {
	if err := modelapi.ValidateTestResponse(resp); err != nil {
		writeModelAPIError(w, resp.RequestID, modelAPIDependencyUnavailable())
		return
	}
	w.Header().Set(modelAPIIdempotencyResultVersionHeader, strconv.FormatInt(resultVersion, 10))
	writeModelAPISuccess(w, http.StatusOK, "", resp)
}

// replayModelAPITestCommand returns the original safe probe result without
// sending anything or writing new audit rows.
func replayModelAPITestCommand(w http.ResponseWriter, requestID string, outcome modelAPITestCommandOutcome, resultVersion int64, payload []byte) {
	switch outcome {
	case modelAPITestReplayFailed:
		var p modelAPITestErrorPayload
		if len(payload) == 0 || json.Unmarshal(payload, &p) != nil || !modelapi.IsKnownErrorCode(modelapi.ErrorCode(p.Code)) {
			writeModelAPIError(w, requestID, modelAPIDependencyUnavailable())
			return
		}
		ce := &modelapi.ContractError{Code: modelapi.ErrorCode(p.Code), Reason: p.Reason, Field: p.Field, Message: "replayed probe failure"}
		writeModelAPIError(w, requestID, ce)
	default:
		var p modelAPITestResultPayload
		if len(payload) == 0 || json.Unmarshal(payload, &p) != nil {
			writeModelAPIError(w, requestID, modelAPIDependencyUnavailable())
			return
		}
		resp := modelapi.TestResponse{OK: true, LatencyMS: p.LatencyMS, RequestID: p.RequestID}
		if err := modelapi.ValidateTestResponse(resp); err != nil {
			writeModelAPIError(w, requestID, modelAPIDependencyUnavailable())
			return
		}
		writeModelAPITestSuccess(w, resultVersion, resp)
	}
}

func upsertModelTestCommandPlaceholder(ctx context.Context, tx pgx.Tx, tenantID, actorID, routeScope string, key uuid.UUID, digest string, resultVersion int64) error {
	expiresAt := time.Now().UTC().Add(modelAPICommandTTL)
	_, err := tx.Exec(ctx, `
		INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, result_version, result_payload, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, 'in_progress', $6, NULL, $7)
		ON CONFLICT (tenant_id, actor_id, route_scope, key) DO UPDATE SET
			request_digest = EXCLUDED.request_digest,
			status = EXCLUDED.status,
			result_version = EXCLUDED.result_version,
			result_payload = NULL,
			expires_at = EXCLUDED.expires_at,
			updated_at = now()
	`, tenantID, actorID, routeScope, key.String(), digest, resultVersion, expiresAt)
	return err
}

func finalizeModelTestCommand(ctx context.Context, tx pgx.Tx, tenantID, actorID, routeScope string, key uuid.UUID, status string, resultVersion int64, payload []byte) error {
	_, err := tx.Exec(ctx, `
		UPDATE model_command SET
			status=$5, result_version=$6, result_payload=$7::jsonb, updated_at=now()
		WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='in_progress'
	`, tenantID, actorID, routeScope, key.String(), status, resultVersion, string(payload))
	return err
}

// TestTenantModelAPI serves POST /api/tenants/{tid}/model-api/test. It probes
// the saved, enabled configuration once with a fixed non-business payload,
// under a 5 second total timeout and a fixed per-tenant per-minute budget, and
// never changes the configuration version or generation.
func (h *Handler) TestTenantModelAPI(w http.ResponseWriter, r *http.Request) {
	requestID := requestID(r)
	res, ce := h.authorizeModelAPITenantAdmin(r)
	if ce != nil {
		h.recordTenantModelAPITestRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ctx := r.Context()

	idemHeader := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	idemKey, idemErr := uuid.Parse(idemHeader)
	if idemHeader == "" || idemErr != nil {
		ce := modelAPIInvalidBody("", "Idempotency-Key must be a valid UUID")
		h.recordTenantModelAPITestRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))

	body, ce := readModelAPIBody(r)
	if ce != nil {
		h.recordTenantModelAPITestRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	req, ce := modelapi.ParseTestRequest(body)
	if ce != nil {
		h.recordTenantModelAPITestRejection(r, requestID, res, 0, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	requestDigest := modelAPITestRequestDigest(req, ifMatch)

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin probe transaction failed", "error", err)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPITestFailure(r, requestID, res, 0, ce)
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
		h.recordTenantModelAPITestRejection(r, requestID, res, beforeVersion, ce)
		writeModelAPIError(w, requestID, ce)
	}
	fail := func(beforeVersion int64, ce *modelapi.ContractError) {
		_ = tx.Rollback(ctx)
		done = true
		h.recordTenantModelAPITestFailure(r, requestID, res, beforeVersion, ce)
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
	cmdRecord, err := loadModelAPICommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantTestRouteScope, idemKey)
	if err != nil {
		slog.Error("model api: load probe command failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	state, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load probe config failed", "error", err)
		fail(0, modelAPIDependencyUnavailable())
		return
	}
	currentRev := int64(0)
	if state.root != nil {
		currentRev = state.root.Rev
	}

	switch outcome, resultVersion, payload, cmdCE := resolveModelAPITestCommand(cmdRecord, requestDigest); outcome {
	case modelAPITestConflict:
		reject(currentRev, cmdCE)
		return
	case modelAPITestUnavailable:
		fail(currentRev, cmdCE)
		return
	case modelAPITestReplaySucceeded, modelAPITestReplayFailed:
		_ = tx.Rollback(ctx)
		done = true
		replayModelAPITestCommand(w, requestID, outcome, resultVersion, payload)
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
	if state.root == nil {
		reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonMissing), "profile_id", "tenant model config is not configured"))
		return
	}
	if available, reason := state.availability(); !available {
		r := modelapi.ReasonInvalid
		if reason != nil {
			r = *reason
		}
		code := modelapi.CodeInvalidConfig
		if r == modelapi.ReasonMissing {
			code = modelapi.CodeInvalidConfig
		}
		reject(currentRev, modelAPIError(code, modelapi.ReasonPtr(r), "profile_id", "tenant model config is not available for probing"))
		return
	}
	var profile *modelapi.Profile
	for i := range state.profiles {
		if state.profiles[i].ID == req.ProfileID {
			cp := state.profiles[i]
			profile = &cp
			break
		}
	}
	if profile == nil || !profile.Enabled {
		reject(currentRev, modelAPIError(modelapi.CodeInvalidProfile, modelapi.ReasonPtr(modelapi.ReasonInvalid), "profile_id", "profile_id must reference a saved enabled profile"))
		return
	}
	if _, policyErr := splitllm.NewEgressPolicy(state.root.BaseURL); policyErr != nil {
		reject(currentRev, modelAPIError(modelapi.CodeUnsafeEndpoint, modelapi.ReasonPtr(modelapi.ReasonInvalid), "base_url", "base_url is not a safe egress endpoint"))
		return
	}
	catalog, err := h.modelAPISecretCatalog()
	if err != nil {
		slog.Error("model api: credential deployment is unavailable", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	tenantUUID, err := uuid.Parse(res.TenantID)
	if err != nil {
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	versionUUID, err := uuid.Parse(state.root.SecretVersion)
	if err != nil || versionUUID == uuid.Nil {
		reject(currentRev, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonNoSecret), "profile_id", "credential version is not usable"))
		return
	}
	// Admission obtains validity and readability proof only. Plaintext is read
	// exclusively at the authorized send boundary inside the shared fence.
	if ce := h.checkModelAPISecretBinding(catalog, tenantUUID, versionUUID, state.root.BaseURL, state.root.Environment, false); ce != nil {
		reject(currentRev, ce)
		return
	}

	// Shared per-tenant per-minute request quota: the probe budget (3/min) is
	// combined with the tenant max_requests_per_minute budget in one atomic
	// database reservation, so probe and non-probe callers consume the same
	// shared meter. Refusal leaves the counters unchanged.
	reservation, err := modelapi.ReserveRateLimit(ctx, tx, res.TenantID, modelapi.RateLimitClassProbe,
		state.root.Limits.MaxRequestsPerMinute, modelAPIProbePerMinuteLimit)
	if err != nil {
		slog.Error("model api: reserve probe rate limit failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	if !reservation.Allowed {
		reject(currentRev, modelAPIError(modelapi.CodeRateLimited, modelapi.ReasonPtr(modelapi.ReasonLimit), "", "probe rate limit exceeded"))
		return
	}

	// Persist the in-progress placeholder and the pre-send audit row in one
	// transaction. A crash leaves the placeholder so a replay cannot
	// automatically re-send, and an audit pre-write failure prevents egress.
	if err := upsertModelTestCommandPlaceholder(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantTestRouteScope, idemKey, requestDigest, currentRev); err != nil {
		slog.Error("model api: insert probe placeholder failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	dispatchAudit := modelConfigAuditEvent(res.TenantID, modelAPIActionTestDispatched, res.Actor, currentRev, currentRev, []string{})
	dispatchAudit.RequestID = requestID
	if err := recordAudit(ctx, tx, r, dispatchAudit); err != nil {
		slog.Error("model api: pre-write probe audit failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Error("model api: commit probe admission failed", "error", err)
		fail(currentRev, modelAPIDependencyUnavailable())
		return
	}
	done = true

	admitted := modelAPIProbeAdmission{
		Rev:                currentRev,
		Generation:         state.root.Generation,
		BaseURL:            state.root.BaseURL,
		Environment:        state.root.Environment,
		SecretVersion:      state.root.SecretVersion,
		ProfileID:          profile.ID,
		Model:              profile.Model,
		MaxOutputTokens:    profile.MaxOutputTokens,
		CatalogFingerprint: catalog.Fingerprint(),
	}
	if h.ModelAPIProbeBeforeSend != nil {
		h.ModelAPIProbeBeforeSend(ctx)
	}

	// The send boundary takes the shared side of the tenant write fence,
	// revalidates primary-database authorization/config/generation and the
	// latest credential catalog, reads plaintext only after those checks pass,
	// and holds the fence until the request bytes have been written. It never
	// holds the fence while waiting for the provider response.
	latencyMS, probeErr := h.sendFencedModelAPIProbe(ctx, res, admitted)
	if probeErr == nil && latencyMS < 0 {
		latencyMS = 0
	}

	finalizeCtx := context.Background()
	if probeErr == nil {
		payload, _ := json.Marshal(modelAPITestResultPayload{LatencyMS: latencyMS, RequestID: requestID})
		effectiveErr, finalizeErr := h.finalizeModelProbe(finalizeCtx, r, requestID, res, currentRev, idemKey, admitted, modelapi.CommandStatusSucceeded, payload, nil)
		if finalizeErr != nil {
			slog.Error("model api: finalize succeeded probe failed", "error", finalizeErr)
			ce := modelAPIDependencyUnavailable()
			h.recordTenantModelAPITestFailure(r, requestID, res, currentRev, ce)
			writeModelAPIError(w, requestID, ce)
			return
		}
		if effectiveErr != nil {
			writeModelAPIError(w, requestID, effectiveErr)
			return
		}
		writeModelAPITestSuccess(w, currentRev, modelapi.TestResponse{OK: true, LatencyMS: latencyMS, RequestID: requestID})
		return
	}
	payload, _ := json.Marshal(modelAPITestErrorPayload{Code: string(probeErr.Code), Reason: probeErr.Reason, Field: probeErr.Field})
	effectiveErr, finalizeErr := h.finalizeModelProbe(finalizeCtx, r, requestID, res, currentRev, idemKey, admitted, modelapi.CommandStatusFailed, payload, probeErr)
	if finalizeErr != nil {
		slog.Error("model api: finalize failed probe failed", "error", finalizeErr)
		ce := modelAPIDependencyUnavailable()
		h.recordTenantModelAPITestFailure(r, requestID, res, currentRev, ce)
		writeModelAPIError(w, requestID, ce)
		return
	}
	if effectiveErr == nil {
		effectiveErr = probeErr
	}
	writeModelAPIError(w, requestID, effectiveErr)
}

// sendFencedModelAPIProbe is the only path allowed to read credential
// plaintext for a probe. It holds a shared tenant row fence (which conflicts
// with writer FOR UPDATE) through the request write, releases it from the
// HTTP trace once bytes are on the wire, and lets the response proceed
// without a lock. Before sending it rechecks the primary database for active
// authorization, enabled state, rotation_pending, revision/generation and the
// latest deployment catalog.
func (h *Handler) sendFencedModelAPIProbe(ctx context.Context, res modelAPIAuthResult, admitted modelAPIProbeAdmission) (int64, *modelapi.ContractError) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Error("model api: begin probe send fence failed", "error", err)
		return 0, modelAPIDependencyUnavailable()
	}
	fence := &modelAPISendFence{tx: tx}
	defer fence.Release()
	if ce := lockModelAPITenantAdminForSend(ctx, tx, res.TenantID, res.Actor.UserID); ce != nil {
		return 0, ce
	}
	state, err := loadModelConfigState(ctx, tx, res.TenantID)
	if err != nil {
		slog.Error("model api: load probe send state failed", "error", err)
		return 0, modelAPIDependencyUnavailable()
	}
	if state.root == nil {
		return 0, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonMissing), "profile_id", "tenant model config is not configured")
	}
	if !state.root.Enabled {
		return 0, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonDisabled), "profile_id", "tenant model config is disabled")
	}
	if state.root.RotationPending {
		return 0, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonPolicyDenied), "profile_id", "credential rotation is pending")
	}
	if available, reason := state.availability(); !available {
		r := modelapi.ReasonInvalid
		if reason != nil {
			r = *reason
		}
		return 0, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(r), "profile_id", "tenant model config is not available for probing")
	}
	if state.root.Rev != admitted.Rev || state.root.Generation != admitted.Generation ||
		state.root.SecretVersion != admitted.SecretVersion ||
		state.root.BaseURL != admitted.BaseURL || state.root.Environment != admitted.Environment {
		return 0, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "configuration changed before probe send")
	}
	var profile *modelapi.Profile
	for i := range state.profiles {
		if state.profiles[i].ID == admitted.ProfileID {
			cp := state.profiles[i]
			profile = &cp
			break
		}
	}
	if profile == nil || !profile.Enabled || profile.ID != admitted.ProfileID ||
		profile.Model != admitted.Model || profile.MaxOutputTokens != admitted.MaxOutputTokens {
		return 0, modelAPIError(modelapi.CodeInvalidProfile, modelapi.ReasonPtr(modelapi.ReasonInvalid), "profile_id", "profile changed before probe send")
	}
	catalog, err := h.modelAPISecretCatalog()
	if err != nil {
		slog.Error("model api: credential deployment is unavailable", "error", err)
		return 0, modelAPIDependencyUnavailable()
	}
	tenantUUID, err := uuid.Parse(res.TenantID)
	if err != nil {
		return 0, modelAPIDependencyUnavailable()
	}
	versionUUID, err := uuid.Parse(state.root.SecretVersion)
	if err != nil || versionUUID == uuid.Nil {
		return 0, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonNoSecret), "profile_id", "credential version is not usable")
	}
	if ce := h.checkModelAPISecretBinding(catalog, tenantUUID, versionUUID, state.root.BaseURL, state.root.Environment, false); ce != nil {
		return 0, ce
	}
	if admitted.CatalogFingerprint != "" && catalog.Fingerprint() != admitted.CatalogFingerprint {
		return 0, modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "credential catalog changed before probe send")
	}
	secret, resolveErr := catalog.ResolveSecret(ctx, tenantUUID, versionUUID)
	if resolveErr != nil {
		return 0, modelAPIError(modelapi.CodeInvalidConfig, modelapi.ReasonPtr(modelapi.ReasonNoSecret), "profile_id", "credential file is unavailable")
	}
	policy, err := splitllm.NewEgressPolicy(state.root.BaseURL)
	if err != nil {
		return 0, modelAPIError(modelapi.CodeUnsafeEndpoint, modelapi.ReasonPtr(modelapi.ReasonInvalid), "base_url", "base_url is not a safe egress endpoint")
	}
	return h.runModelAPIProbe(ctx, modelAPIProbeTarget{
		policy:           policy,
		secret:           secret,
		model:            profile.Model,
		maxOutputTokens:  profile.MaxOutputTokens,
		onRequestWritten: fence.Release,
	})
}

// finalizeModelProbe records the probe outcome on the command row and appends
// the outcome audit row. A success result is rejected as stale if the config
// changed after admission (for example disabled or rotated while the provider
// response was in flight). Neither payload contains credential material or raw
// provider output.
func (h *Handler) finalizeModelProbe(ctx context.Context, r *http.Request, requestID string, res modelAPIAuthResult, currentRev int64, idemKey uuid.UUID, admitted modelAPIProbeAdmission, status string, payload []byte, probeErr *modelapi.ContractError) (*modelapi.ContractError, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if ce := lockModelAPITenantAdminForSend(ctx, tx, res.TenantID, res.Actor.UserID); ce != nil {
		return nil, ce
	}
	root, err := loadModelConfigRootMinimal(ctx, tx, res.TenantID)
	if err != nil {
		return nil, err
	}
	stale := root == nil || root.Generation != admitted.Generation || root.Rev != admitted.Rev ||
		!root.Enabled || root.RotationPending ||
		root.SecretVersion != admitted.SecretVersion ||
		root.BaseURL != admitted.BaseURL || root.Environment != admitted.Environment
	if status == modelapi.CommandStatusSucceeded {
		if probeErr != nil {
			status = modelapi.CommandStatusFailed
		} else if stale {
			ce := modelAPIError(modelapi.CodeRevConflict, modelapi.ReasonPtr(modelapi.ReasonStale), "", "probe result was rejected after configuration changed")
			status = modelapi.CommandStatusFailed
			payload, _ = json.Marshal(modelAPITestErrorPayload{Code: string(ce.Code), Reason: ce.Reason, Field: ce.Field})
			probeErr = ce
		}
	}
	result := audit.ResultSuccess
	action := modelAPIActionTestSucceeded
	if status != modelapi.CommandStatusSucceeded || probeErr != nil {
		result = audit.ResultFailure
		action = modelAPIActionTestFailed
		if probeErr == nil {
			probeErr = modelAPIDependencyUnavailable()
		}
	}
	if err := finalizeModelTestCommand(ctx, tx, res.TenantID, res.Actor.UserID, modelAPITenantTestRouteScope, idemKey, status, currentRev, payload); err != nil {
		return nil, err
	}
	ev := modelConfigAuditEvent(res.TenantID, action, res.Actor, currentRev, currentRev, []string{})
	ev.Result = result
	ev.RequestID = requestID
	if probeErr != nil {
		ev.ReasonCode = string(probeErr.Code)
		ev.Metadata = modelAPIAuditMetadata("tenant", modelAPITargetTenantConfig, currentRev, currentRev, []string{}, probeErr)
	}
	if err := recordAudit(ctx, tx, r, ev); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return probeErr, nil
}

type modelAPIProbeTarget struct {
	policy           splitllm.EgressPolicy
	secret           string
	model            string
	maxOutputTokens  int64
	onRequestWritten func()
}

// runModelAPIProbe performs exactly one fixed non-business outbound call
// through the shared hardened egress client. It returns only a public error;
// provider bodies, headers, raw errors and the credential are never returned
// or logged.
func (h *Handler) runModelAPIProbe(ctx context.Context, target modelAPIProbeTarget) (int64, *modelapi.ContractError) {
	maxTokens := target.maxOutputTokens
	if maxTokens > modelAPIProbeMaxTokens {
		maxTokens = modelAPIProbeMaxTokens
	}
	if maxTokens < 1 {
		maxTokens = 1
	}
	type probeMessage struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body, err := json.Marshal(struct {
		Model               string         `json:"model"`
		Messages            []probeMessage `json:"messages"`
		MaxCompletionTokens int64          `json:"max_completion_tokens"`
		N                   int            `json:"n"`
		Store               bool           `json:"store"`
		Stream              bool           `json:"stream"`
	}{
		Model: target.model,
		Messages: []probeMessage{
			{Role: "system", Content: modelAPIProbeSystemPrompt},
			{Role: "user", Content: modelAPIProbeUserPrompt},
		},
		MaxCompletionTokens: maxTokens,
		N:                   1,
		Store:               false,
		Stream:              false,
	})
	if err != nil {
		return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe request could not be built")
	}
	opts := h.ModelAPIEgress
	if opts.MaxResponseBytes == 0 || opts.MaxResponseBytes > modelAPIProbeMaxResponseBytes {
		opts.MaxResponseBytes = modelAPIProbeMaxResponseBytes
	}
	client, err := splitllm.NewEgressHTTPClient(target.policy, opts)
	if err != nil {
		return 0, modelAPIError(modelapi.CodeUnsafeEndpoint, modelapi.ReasonPtr(modelapi.ReasonInvalid), "base_url", "egress endpoint is not permitted")
	}
	defer client.CloseIdleConnections()

	probeCtx, cancel := context.WithTimeout(ctx, modelAPIProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodPost, target.policy.EndpointURL(), bytes.NewReader(body))
	if err != nil {
		return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe request could not be built")
	}
	if target.onRequestWritten != nil {
		trace := &httptrace.ClientTrace{
			WroteRequest: func(httptrace.WroteRequestInfo) {
				target.onRequestWritten()
			},
		}
		req = req.WithContext(httptrace.WithClientTrace(probeCtx, trace))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+target.secret)

	started := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(started).Milliseconds()
	if latency < 0 {
		latency = 0
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || probeCtx.Err() == context.DeadlineExceeded {
			return 0, modelAPIError(modelapi.CodeTimeout, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe timed out")
		}
		if errors.Is(err, splitllm.ErrEgressDenied) {
			return 0, modelAPIError(modelapi.CodeUnsafeEndpoint, modelapi.ReasonPtr(modelapi.ReasonInvalid), "base_url", "egress endpoint is not permitted")
		}
		return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe provider request failed")
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, modelAPIProbeMaxResponseBytes+1))
	if readErr != nil || len(data) > modelAPIProbeMaxResponseBytes {
		return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe provider response is unavailable")
	}
	// Check reflected credentials before parsing or classifying the response;
	// a reflection hit is discarded without being parsed, returned or logged.
	if target.secret != "" {
		secretBytes := []byte(target.secret)
		if bytes.Contains(data, secretBytes) {
			return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe provider response was rejected")
		}
		for _, values := range resp.Header {
			for _, value := range values {
				if strings.Contains(value, target.secret) {
					return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe provider response was rejected")
				}
			}
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, modelAPIError(modelapi.CodeProviderFailed, modelapi.ReasonPtr(modelapi.ReasonUpstream), "", "probe provider returned an error")
	}
	return latency, nil
}
