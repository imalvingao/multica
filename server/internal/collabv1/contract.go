// Package collabv1 implements the shared foundation of the phase-1
// collaboration domain contract v0.1: request/response envelopes, the unified
// authentication and RBAC middleware, the permission key catalog, scope
// filtering and idempotency conventions.
//
// The package is intentionally isolated from the live co-editing client in
// internal/collab so both can evolve independently.
package collabv1

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

const (
	// APIPrefix is the versioned base path of the collaboration API.
	APIPrefix = "/api/collab/v1"

	// DefaultPageSize and MaxPageSize bound list pagination.
	DefaultPageSize = 50
	MaxPageSize     = 500

	// MaxBodyBytes caps request bodies accepted by the contract middleware.
	MaxBodyBytes = 2 << 20

	HeaderIdempotencyKey = "Idempotency-Key"
	HeaderIfMatch        = "If-Match"
	HeaderTenantID       = "X-Tenant-ID"
	HeaderTraceID        = "X-Trace-ID"
	HeaderReplayed       = "Idempotent-Replayed"
)

// ScopeKind identifies the widest unit a resource belongs to.
type ScopeKind string

const (
	ScopeKindTenant    ScopeKind = "tenant"
	ScopeKindWorkspace ScopeKind = "workspace"
	ScopeKindProject   ScopeKind = "project"
)

// Scope selects the tenant / workspace / project an operation targets. It is
// carried in the request body on creates and in query parameters on lists.
type Scope struct {
	Kind        ScopeKind `json:"kind"`
	TenantID    string    `json:"tenant_id"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	ProjectID   string    `json:"project_id,omitempty"`
}

// Validate checks the shape of the scope, including UUID formatting and the
// containment invariant that every finer identifier is present and coarser
// identifiers are absent.
func (s Scope) Validate() *Error {
	if s.Kind != ScopeKindTenant && s.Kind != ScopeKindWorkspace && s.Kind != ScopeKindProject {
		return ErrInvalidField("scope.kind", "scope kind must be tenant, workspace or project")
	}
	if !validUUID(s.TenantID) {
		return ErrInvalidField("scope.tenant_id", "tenant_id must be a UUID")
	}
	switch s.Kind {
	case ScopeKindTenant:
		if s.WorkspaceID != "" || s.ProjectID != "" {
			return ErrInvalidField("scope", "tenant scope must not set workspace_id or project_id")
		}
	case ScopeKindWorkspace:
		if !validUUID(s.WorkspaceID) {
			return ErrInvalidField("scope.workspace_id", "workspace_id must be a UUID")
		}
		if s.ProjectID != "" {
			return ErrInvalidField("scope.project_id", "workspace scope must not set project_id")
		}
	case ScopeKindProject:
		if !validUUID(s.WorkspaceID) {
			return ErrInvalidField("scope.workspace_id", "workspace_id must be a UUID")
		}
		if !validUUID(s.ProjectID) {
			return ErrInvalidField("scope.project_id", "project_id must be a UUID")
		}
	}
	return nil
}

// ScopeKey returns the identifying column of the finest scope level.
func (s Scope) ScopeKey() string {
	switch s.Kind {
	case ScopeKindProject:
		return s.ProjectID
	case ScopeKindWorkspace:
		return s.WorkspaceID
	default:
		return s.TenantID
	}
}

// ScopeCovers reports whether outer contains inner. Tenant covers every
// workspace and project of the same tenant, a workspace covers itself and its
// projects, and a project covers only itself.
func ScopeCovers(outer, inner Scope) bool {
	if outer.TenantID == "" || inner.TenantID == "" || outer.TenantID != inner.TenantID {
		return false
	}
	switch outer.Kind {
	case ScopeKindTenant:
		return true
	case ScopeKindWorkspace:
		if outer.WorkspaceID == "" || outer.WorkspaceID != inner.WorkspaceID {
			return false
		}
		return inner.Kind == ScopeKindWorkspace || inner.Kind == ScopeKindProject
	case ScopeKindProject:
		return inner.Kind == ScopeKindProject &&
			outer.ProjectID == inner.ProjectID &&
			outer.WorkspaceID == inner.WorkspaceID
	default:
		return false
	}
}

// ValidateAssociationScopes checks that both ends of a new association share a
// tenant and that the planned (outer) scope covers the execution (inner)
// scope. Callers return 422 SCOPE_MISMATCH when the plan scope does not cover
// the execution project.
func ValidateAssociationScopes(plan, target Scope) *Error {
	if plan.Validate() != nil || target.Validate() != nil {
		return ErrScopeMismatch("invalid scope in association")
	}
	if plan.TenantID != target.TenantID {
		return ErrNotFound()
	}
	if !ScopeCovers(plan, target) {
		return ErrScopeMismatch("planned scope does not cover the target scope")
	}
	return nil
}

// ---- envelopes ----

// Envelope is the uniform single-resource response body.
type Envelope struct {
	Data           any      `json:"data"`
	AllowedActions []string `json:"allowed_actions"`
	TraceID        string   `json:"trace_id"`
}

// ListResponse is the uniform list response body.
type ListResponse struct {
	Items      any    `json:"items"`
	NextCursor string `json:"next_cursor"`
	TraceID    string `json:"trace_id"`
}

// Error is the uniform API error body.
type Error struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Field     string `json:"field,omitempty"`
	TraceID   string `json:"trace_id"`
	Retryable bool   `json:"retryable"`

	// resolution carries identity/tenant selection denial details so the
	// middleware can write a desensitized security audit before responding.
	resolution *resolutionAudit

	// commitUnknown marks a transaction whose commit outcome could not be
	// confirmed; callers must reload and replay rather than assume rollback.
	commitUnknown bool
	// txNotStarted marks a failure before any transaction began, so no
	// rollback happened.
	txNotStarted bool
}

type resolutionAudit struct {
	security            bool
	crossTenant         bool
	unverifiedSelection bool
	reason              string
	field               string
}

func withResolutionAudit(err *Error, info resolutionAudit) *Error {
	if err != nil {
		err.resolution = &info
	}
	return err
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

// Error codes agreed in contract v0.1, plus GATE_PENDING and the internal
// fallback.
const (
	CodeInvalidField        = "INVALID_FIELD"
	CodeUnauthenticated     = "UNAUTHENTICATED"
	CodeDenied              = "DENIED"
	CodeHumanRequired       = "HUMAN_REQUIRED"
	CodeNotFound            = "NOT_FOUND"
	CodeRevConflict         = "REV_CONFLICT"
	CodeKeyReused           = "KEY_REUSED"
	CodeHandoverLocked      = "HANDOVER_LOCKED"
	CodeBaselineRequired    = "BASELINE_REQUIRED"
	CodeMergeRequired       = "MERGE_REQUIRED"
	CodeGatePending         = "GATE_PENDING"
	CodeInvalidEdge         = "INVALID_EDGE"
	CodeInvalidTree         = "INVALID_TREE"
	CodeScopeMismatch       = "SCOPE_MISMATCH"
	CodeRoleUnmapped        = "ROLE_UNMAPPED"
	CodeRoleForbidden       = "ROLE_FORBIDDEN"
	CodeEvidenceRequired    = "EVIDENCE_REQUIRED"
	CodeRateLimit           = "RATE_LIMIT"
	CodeSyncUnavailable     = "SYNC_UNAVAILABLE"
	CodeInternal            = "INTERNAL"
	HTTPStatusUnprocessable = http.StatusUnprocessableEntity
)

func newError(status int, code, message, field string) *Error {
	return &Error{
		Status:    status,
		Code:      code,
		Message:   message,
		Field:     field,
		Retryable: status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable || status >= 500,
	}
}

func ErrInvalidField(field, message string) *Error {
	return newError(http.StatusBadRequest, CodeInvalidField, message, field)
}

func ErrUnauthenticated(message string) *Error {
	return newError(http.StatusUnauthorized, CodeUnauthenticated, message, "")
}

func ErrDenied(message string) *Error {
	return newError(http.StatusForbidden, CodeDenied, message, "")
}

func ErrHumanRequired(message string) *Error {
	return newError(http.StatusForbidden, CodeHumanRequired, message, "")
}

func ErrNotFound() *Error {
	return newError(http.StatusNotFound, CodeNotFound, "resource not found", "")
}

func ErrRevConflict(message string) *Error {
	if message == "" {
		message = "rev precondition failed; reload the resource and retry"
	}
	return newError(http.StatusConflict, CodeRevConflict, message, "")
}

func ErrKeyReused() *Error {
	return newError(http.StatusConflict, CodeKeyReused, "Idempotency-Key was already used with a different request", HeaderIdempotencyKey)
}

func ErrHandoverLocked(message string) *Error {
	return newError(http.StatusConflict, CodeHandoverLocked, message, "")
}

func ErrBaselineRequired(message string) *Error {
	return newError(http.StatusConflict, CodeBaselineRequired, message, "")
}

func ErrMergeRequired(message string) *Error {
	return newError(http.StatusConflict, CodeMergeRequired, message, "")
}

func ErrGatePending(message string) *Error {
	return newError(http.StatusConflict, CodeGatePending, message, "")
}

func ErrInvalidEdge(message string) *Error {
	return newError(HTTPStatusUnprocessable, CodeInvalidEdge, message, "")
}

func ErrScopeMismatch(message string) *Error {
	return newError(HTTPStatusUnprocessable, CodeScopeMismatch, message, "")
}

func ErrRoleUnmapped(message string) *Error {
	return newError(HTTPStatusUnprocessable, CodeRoleUnmapped, message, "")
}

func ErrRoleForbidden(message string) *Error {
	return newError(HTTPStatusUnprocessable, CodeRoleForbidden, message, "")
}

func ErrEvidenceRequired(message string) *Error {
	return newError(HTTPStatusUnprocessable, CodeEvidenceRequired, message, "")
}

func ErrRateLimit() *Error {
	return newError(http.StatusTooManyRequests, CodeRateLimit, "rate limit exceeded", "")
}

func ErrSyncUnavailable(message string) *Error {
	return newError(http.StatusServiceUnavailable, CodeSyncUnavailable, message, "")
}

func ErrInternal() *Error {
	return newError(http.StatusInternalServerError, CodeInternal, "internal error", "")
}

// ErrorCodeCatalog lists every client-visible error code with the HTTP status
// it is served with. It is the single source for the contract document.
type ErrorCodeSpec struct {
	Code      string `json:"code"`
	Status    int    `json:"status"`
	Retryable bool   `json:"retryable"`
}

var ErrorCodeCatalog = []ErrorCodeSpec{
	{Code: CodeInvalidField, Status: http.StatusBadRequest},
	{Code: CodeUnauthenticated, Status: http.StatusUnauthorized},
	{Code: CodeDenied, Status: http.StatusForbidden},
	{Code: CodeHumanRequired, Status: http.StatusForbidden},
	{Code: CodeNotFound, Status: http.StatusNotFound},
	{Code: CodeRevConflict, Status: http.StatusConflict},
	{Code: CodeKeyReused, Status: http.StatusConflict},
	{Code: CodeHandoverLocked, Status: http.StatusConflict},
	{Code: CodeBaselineRequired, Status: http.StatusConflict},
	{Code: CodeMergeRequired, Status: http.StatusConflict},
	{Code: CodeGatePending, Status: http.StatusConflict},
	{Code: CodeInvalidEdge, Status: HTTPStatusUnprocessable},
	{Code: CodeInvalidTree, Status: HTTPStatusUnprocessable},
	{Code: CodeScopeMismatch, Status: HTTPStatusUnprocessable},
	{Code: CodeRoleUnmapped, Status: HTTPStatusUnprocessable},
	{Code: CodeRoleForbidden, Status: HTTPStatusUnprocessable},
	{Code: CodeEvidenceRequired, Status: HTTPStatusUnprocessable},
	{Code: CodeRateLimit, Status: http.StatusTooManyRequests, Retryable: true},
	{Code: CodeSyncUnavailable, Status: http.StatusServiceUnavailable, Retryable: true},
	{Code: CodeInternal, Status: http.StatusInternalServerError, Retryable: true},
}

// ---- domain enums ----

const (
	HandoverActionAccept = "accept"
	HandoverActionReject = "reject"
	HandoverActionRevoke = "revoke"
	HandoverActionRemind = "remind"

	HandoverStatusPending           = "pending"
	HandoverStatusPartiallyAccepted = "partially_accepted"
	HandoverStatusAccepted          = "accepted"
	HandoverStatusRejected          = "rejected"
	HandoverStatusRevoked           = "revoked"

	GateVotePass   = "pass"
	GateVoteReturn = "return"
	GateVoteReject = "reject"

	AcceptanceKindStage     = "stage_acceptance"
	AcceptanceKindFinal     = "final_acceptance"
	AcceptanceKindUserFinal = "user_final"

	AcceptanceResultPending  = "pending"
	AcceptanceResultPassed   = "passed"
	AcceptanceResultReturned = "returned"
	AcceptanceResultExempt   = "exempt"
	AcceptanceResultRejected = "rejected"

	IterationStatusPlan       = "plan"
	IterationStatusInProgress = "in_progress"
	IterationStatusCompleted  = "completed"
	IterationStatusCancelled  = "cancelled"

	ReleaseKindMajor = "major"
	ReleaseKindPatch = "patch"
	ReleaseKindTemp  = "temp"

	ReleaseStatusPlan           = "plan"
	ReleaseStatusInDevelopment  = "in_development"
	ReleaseStatusPendingPublish = "pending_publish"
	ReleaseStatusPublished      = "published"
	ReleaseStatusClosed         = "closed"
	ReleaseStatusCancelled      = "cancelled"

	MergeBackStatusPending  = "pending"
	MergeBackStatusMerged   = "merged"
	MergeBackStatusVerified = "verified"

	SyncStatusPending = "pending"
	SyncStatusSuccess = "success"
	SyncStatusFailed  = "failed"
	SyncStatusSkipped = "skipped_stale"

	SolutionTypeProduct = "product"
	SolutionTypeTech    = "tech"

	StoryTypeUser    = "user_story"
	StoryTypeEnabler = "enabler_story"

	TemplateStateDraft          = "draft"
	TemplateStateClarifying     = "clarifying"
	TemplateStateReviewing      = "reviewing"
	TemplateStateBaselineReview = "to_baseline_confirm"
	TemplateStateBaselined      = "baselined"
	TemplateStateHandingOver    = "handing_over"
	TemplateStateInDevelopment  = "in_development"
	TemplateStateAccepting      = "accepting"
	TemplateStateDone           = "done"
	TemplateStateClosed         = "closed"

	DefaultIterationWeeks = 3
)

// DefaultRequirementStates is the recommended default requirement state set.
// Templates may override codes, but must keep a state equivalent to
// "baseline confirmed".
var DefaultRequirementStates = []string{
	TemplateStateDraft,
	TemplateStateClarifying,
	TemplateStateReviewing,
	TemplateStateBaselineReview,
	TemplateStateBaselined,
	TemplateStateHandingOver,
	TemplateStateInDevelopment,
	TemplateStateAccepting,
	TemplateStateDone,
	TemplateStateClosed,
}

// ---- response helpers ----

// TraceID returns the server-generated request id used as trace_id.
func TraceID(r *http.Request) string {
	if r != nil {
		if id := traceFromContext(r.Context()); id != "" && id != "-" {
			return id
		}
		if id := chimw.GetReqID(r.Context()); id != "" {
			return id
		}
	}
	return uuid.NewString()
}

func writeJSONBody(w http.ResponseWriter, r *http.Request, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	if r != nil {
		w.Header().Set(HeaderTraceID, TraceID(r))
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// WriteData writes the single-resource envelope.
func WriteData(w http.ResponseWriter, r *http.Request, status int, data any, allowedActions []string) {
	if status == 0 {
		status = http.StatusOK
	}
	if allowedActions == nil {
		allowedActions = []string{}
	}
	writeJSONBody(w, r, status, Envelope{
		Data:           data,
		AllowedActions: allowedActions,
		TraceID:        TraceID(r),
	})
}

// WriteList writes the list envelope. Items must never be nil so the response
// encodes as [] rather than null.
func WriteList(w http.ResponseWriter, r *http.Request, items any, nextCursor string) {
	if items == nil {
		items = []any{}
	}
	writeJSONBody(w, r, http.StatusOK, ListResponse{
		Items:      items,
		NextCursor: nextCursor,
		TraceID:    TraceID(r),
	})
}

// WriteError writes the uniform error envelope.
func WriteError(w http.ResponseWriter, r *http.Request, err *Error) {
	if err == nil {
		err = ErrInternal()
	}
	if err.Status == 0 {
		err.Status = http.StatusInternalServerError
	}
	if err.TraceID == "" {
		err.TraceID = TraceID(r)
	}
	writeJSONBody(w, r, err.Status, err)
}

// ---- strict decoding & request helpers ----

// ScopedRequest is implemented by request bodies that carry a scope. On
// create routes (ScopeFromBody) the scope is the target scope of the new
// resource. On iteration and release PATCH routes it is the target new scope
// of the scope change, not the caller's requested visibility scope.
type ScopedRequest interface {
	RequestScope() *Scope
}

// TransitionRequest is implemented by transition bodies that carry the target
// state. The guard uses it (or the raw JSON "to" field as a fallback) to map
// terminal-state transitions to the effective runtime permission.
type TransitionRequest interface {
	TransitionTarget() string
}

// DecodeStrict decodes exactly one JSON object into dst and rejects unknown
// fields, non-object values and trailing data.
func DecodeStrict(data []byte, dst any) *Error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ErrInvalidField("", "request body must be a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		msg := err.Error()
		field := ""
		if strings.HasPrefix(msg, "json: unknown field ") {
			field = strings.Trim(strings.TrimPrefix(msg, "json: unknown field "), "\"")
			msg = "unknown field"
		}
		return ErrInvalidField(field, msg)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return ErrInvalidField("", "request body must contain a single JSON object")
	}
	return nil
}

// DecodeBody decodes the request body strictly into dst. Route guards buffer
// the raw body so handlers can decode it after authorization ran.
func DecodeBody(r *http.Request, dst any) *Error {
	raw, ok := bodyFromContext(r.Context())
	if !ok {
		limited := io.LimitReader(r.Body, MaxBodyBytes+1)
		data, err := io.ReadAll(limited)
		if err != nil {
			return ErrInvalidField("", "request body could not be read")
		}
		if len(data) > MaxBodyBytes {
			return ErrInvalidField("", "request body too large")
		}
		raw = data
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return ErrInvalidField("", "request body is required")
	}
	return DecodeStrict(raw, dst)
}

// ParseQueryScope parses the scope query parameters of a list endpoint.
// tenant_id falls back to the X-Tenant-ID hint and then defaultTenantID.
func ParseQueryScope(r *http.Request, defaultTenantID string) (Scope, *Error) {
	q := r.URL.Query()
	scope := Scope{
		Kind:        ScopeKind(q.Get("scope_kind")),
		TenantID:    q.Get("tenant_id"),
		WorkspaceID: q.Get("workspace_id"),
		ProjectID:   q.Get("project_id"),
	}
	if scope.TenantID == "" {
		scope.TenantID = strings.TrimSpace(r.Header.Get(HeaderTenantID))
	}
	if scope.TenantID == "" {
		scope.TenantID = defaultTenantID
	}
	if scope.Kind == "" {
		scope.Kind = ScopeKindTenant
	}
	if err := scope.Validate(); err != nil {
		return Scope{}, err
	}
	return scope, nil
}

// ParseIfMatch parses an If-Match header carrying a rev (bare or quoted).
// Weak validator prefixes such as W/"7" are rejected.
func ParseIfMatch(r *http.Request) (int64, *Error) {
	raw := strings.TrimSpace(r.Header.Get(HeaderIfMatch))
	if raw == "" {
		return 0, ErrInvalidField(HeaderIfMatch, "If-Match with the current rev is required")
	}
	if strings.HasPrefix(raw, "W/") {
		return 0, ErrInvalidField(HeaderIfMatch, "If-Match must carry an integer rev")
	}
	raw = strings.Trim(raw, "\"")
	rev, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || rev < 0 {
		return 0, ErrInvalidField(HeaderIfMatch, "If-Match must carry an integer rev")
	}
	return rev, nil
}

// ---- pagination ----

// Page is the parsed pagination request of a list endpoint.
type Page struct {
	Limit       int
	Cursor      string
	AfterKey    string
	AfterID     string
	Fingerprint string
}

type cursorPayload struct {
	Key        string `json:"k"`
	ID         string `json:"i"`
	FilterHash string `json:"f"`
}

// cursorTenant returns the tenant selected by the authorized context or
// identity, falling back to the request tenant hint for contexts that do not
// carry an authorized scope (for example direct contract tests).
func cursorTenant(r *http.Request) string {
	if scope, ok := ScopeFromContext(r.Context()); ok && scope.TenantID != "" {
		return scope.TenantID
	}
	if id, ok := IdentityFromContext(r.Context()); ok && id.TenantID != "" {
		return id.TenantID
	}
	return strings.TrimSpace(r.Header.Get(HeaderTenantID))
}

// FilterFingerprint binds a cursor to its tenant context, path, scope and
// filters. cursor and limit are excluded so paging through pages keeps the
// same fingerprint. Including the context tenant prevents a cursor issued for
// one tenant from being replayed after the tenant context changes.
func FilterFingerprint(r *http.Request) string {
	q := r.URL.Query()
	filtered := url.Values{}
	for k, vs := range q {
		if k == "cursor" || k == "limit" {
			continue
		}
		cp := append([]string(nil), vs...)
		sort.Strings(cp)
		filtered[k] = cp
	}
	h := sha256.New()
	h.Write([]byte(cursorTenant(r)))
	h.Write([]byte{0})
	h.Write([]byte(r.URL.Path))
	h.Write([]byte{'?'})
	h.Write([]byte(filtered.Encode()))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// ParsePage parses limit/cursor and verifies the cursor was issued for the
// same filters.
func ParsePage(r *http.Request) (Page, *Error) {
	q := r.URL.Query()
	page := Page{Limit: DefaultPageSize, Fingerprint: FilterFingerprint(r)}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > MaxPageSize {
			return Page{}, ErrInvalidField("limit", fmt.Sprintf("limit must be between 1 and %d", MaxPageSize))
		}
		page.Limit = n
	}
	if raw := q.Get("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			return Page{}, ErrInvalidField("cursor", "cursor is malformed")
		}
		var cp cursorPayload
		if err := json.Unmarshal(decoded, &cp); err != nil {
			return Page{}, ErrInvalidField("cursor", "cursor is malformed")
		}
		if cp.FilterHash != page.Fingerprint {
			return Page{}, ErrInvalidField("cursor", "cursor does not match the current filters")
		}
		if cp.Key == "" || cp.ID == "" {
			return Page{}, ErrInvalidField("cursor", "cursor is malformed")
		}
		page.Cursor = raw
		page.AfterKey = cp.Key
		page.AfterID = cp.ID
	}
	return page, nil
}

// EncodeCursor builds the opaque cursor for the next page.
func EncodeCursor(r *http.Request, sortKey, id string) string {
	payload, _ := json.Marshal(cursorPayload{
		Key:        sortKey,
		ID:         id,
		FilterHash: FilterFingerprint(r),
	})
	return base64.RawURLEncoding.EncodeToString(payload)
}

// ValidUUID reports whether s is a canonical UUID string.
func ValidUUID(s string) bool { return validUUID(s) }

func validUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

// RFC3339 is the contract timestamp layout.
const RFC3339 = time.RFC3339

func formatTime(t time.Time) string { return t.UTC().Format(RFC3339) }
