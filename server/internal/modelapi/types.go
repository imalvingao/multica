// Package modelapi defines the frozen M1 contract for tenant model API
// configuration (ARC-MUL-430 3.1/3.2). It holds the strict JSON DTOs, their
// validation rules and the machine-readable positive/negative samples shared by
// downstream server slices and frontend mocks.
package modelapi

import (
	"strconv"

	"github.com/google/uuid"
)

const (
	// ContractVersion is the frozen DTO sample set version from ARC-MUL-430.
	ContractVersion = "M1"
	// MaxProfiles is the maximum number of profiles in one tenant config save.
	MaxProfiles = 100
	// MaxSafeInteger is the largest integer an IEEE-754 JSON client represents
	// exactly (2^53 - 1). Every positive integer field is bounded by it.
	MaxSafeInteger int64 = 9007199254740991
	// MaxJSONNestingDepth bounds decoded payload nesting before duplicate-key
	// scanning.
	MaxJSONNestingDepth = 32
	// MaxEnvironmentBytes bounds the environment identifier accepted in a
	// config save.
	MaxEnvironmentBytes = 128
	// OutboxTenantScope is the fixed non-empty workspace_scope used by
	// tenant-wide model_change_outbox events.
	OutboxTenantScope = "tenant"
)

// model_command.status values.
const (
	CommandStatusInProgress = "in_progress"
	CommandStatusSucceeded  = "succeeded"
	CommandStatusFailed     = "failed"
)

// Supported split steps in the frozen display/validation order.
const (
	StepEpic  = "epic"
	StepStory = "story"
	StepIssue = "issue"
)

// SupportedSteps lists the supported split steps in canonical order.
var SupportedSteps = []string{StepEpic, StepStory, StepIssue}

// Limits is the tenant-wide L object. All three values are positive integers.
type Limits struct {
	MaxConcurrency       int64 `json:"max_concurrency"`
	MaxRequestsPerMinute int64 `json:"max_requests_per_minute"`
	MaxCostPerCallMicros int64 `json:"max_cost_per_call_micros"`
}

// Profile is one P entry under a tenant config root. The provider template is
// bound by deployment catalog using ID; label and model are display/provider
// labels, never template text or credentials.
type Profile struct {
	ID                   string   `json:"id"`
	Label                string   `json:"label"`
	Model                string   `json:"model"`
	Steps                []string `json:"steps"`
	Enabled              bool     `json:"enabled"`
	MaxInputBytes        int64    `json:"max_input_bytes"`
	MaxOutputTokens      int64    `json:"max_output_tokens"`
	MaxCostPerCallMicros int64    `json:"max_cost_per_call_micros"`
}

// Reason is the fixed availability/error reason enum.
type Reason string

const (
	ReasonMissing      Reason = "MISSING"
	ReasonDisabled     Reason = "DISABLED"
	ReasonInvalid      Reason = "INVALID"
	ReasonNoSecret     Reason = "NO_SECRET"
	ReasonPolicyDenied Reason = "POLICY_DENIED"
	ReasonStale        Reason = "STALE"
	ReasonNoBinding    Reason = "NO_BINDING"
	ReasonLimit        Reason = "LIMIT"
	ReasonUpstream     Reason = "UPSTREAM"
)

// ErrorCode is the fixed public error code enum.
type ErrorCode string

const (
	CodeInvalidBody           ErrorCode = "INVALID_BODY"
	CodeUnauthenticated       ErrorCode = "UNAUTHENTICATED"
	CodeForbidden             ErrorCode = "FORBIDDEN"
	CodeNotFound              ErrorCode = "NOT_FOUND"
	CodePreconditionRequired  ErrorCode = "PRECONDITION_REQUIRED"
	CodeRevConflict           ErrorCode = "REV_CONFLICT"
	CodeKeyReused             ErrorCode = "KEY_REUSED"
	CodeInProgress            ErrorCode = "IN_PROGRESS"
	CodeUnavailable           ErrorCode = "UNAVAILABLE"
	CodeInvalidConfig         ErrorCode = "INVALID_CONFIG"
	CodeInvalidProfile        ErrorCode = "INVALID_PROFILE"
	CodeUnsafeEndpoint        ErrorCode = "UNSAFE_ENDPOINT"
	CodeRateLimited           ErrorCode = "RATE_LIMITED"
	CodeProviderFailed        ErrorCode = "PROVIDER_FAILED"
	CodeDependencyUnavailable ErrorCode = "DEPENDENCY_UNAVAILABLE"
	CodeTimeout               ErrorCode = "TIMEOUT"
)

// TenantConfigResponse is the GET /api/tenants/{tid}/model-api projection and
// the response of successful PUT T, PUT T/state and PUT T/secret calls.
type TenantConfigResponse struct {
	Configured       bool              `json:"configured"`
	Rev              int64             `json:"rev"`
	Generation       int64             `json:"generation"`
	Enabled          bool              `json:"enabled"`
	BaseURL          string            `json:"base_url"`
	Environment      string            `json:"environment"`
	EgressPermit     bool              `json:"egress_permit"`
	Limits           *Limits           `json:"limits"`
	DefaultProfiles  map[string]string `json:"default_profiles"`
	Profiles         []Profile         `json:"profiles"`
	SecretConfigured bool              `json:"secret_configured"`
	Available        bool              `json:"available"`
	Reason           *Reason           `json:"reason"`
}

// WorkspaceConfigResponse is the GET /api/workspaces/{wid}/model-api projection
// and the response of a successful PUT W/choices call. It omits secret state
// and egress permission, lists only enabled profiles, and adds the workspace
// choice revision, explicit choices and invalid explicit steps.
type WorkspaceConfigResponse struct {
	Configured      bool              `json:"configured"`
	Rev             int64             `json:"rev"`
	Generation      int64             `json:"generation"`
	Enabled         bool              `json:"enabled"`
	BaseURL         string            `json:"base_url"`
	Environment     string            `json:"environment"`
	Limits          *Limits           `json:"limits"`
	DefaultProfiles map[string]string `json:"default_profiles"`
	Profiles        []Profile         `json:"profiles"`
	Available       bool              `json:"available"`
	Reason          *Reason           `json:"reason"`
	ChoiceRev       int64             `json:"choice_rev"`
	Choices         map[string]string `json:"choices"`
	InvalidSteps    []string          `json:"invalid_steps"`
}

// PutTenantRequest is the full-save body for PUT /api/tenants/{tid}/model-api.
type PutTenantRequest struct {
	BaseURL         string            `json:"base_url"`
	Environment     string            `json:"environment"`
	EgressPermit    bool              `json:"egress_permit"`
	Limits          Limits            `json:"limits"`
	DefaultProfiles map[string]string `json:"default_profiles"`
	Profiles        []Profile         `json:"profiles"`
}

// PutStateRequest is the body for PUT /api/tenants/{tid}/model-api/state.
type PutStateRequest struct {
	Enabled bool `json:"enabled"`
}

// PutSecretRequest is the body for PUT /api/tenants/{tid}/model-api/secret.
// VersionID is an opaque controlled version identifier, never key material.
type PutSecretRequest struct {
	VersionID uuid.UUID `json:"version_id"`
}

// PutChoicesRequest is the full-replace body for PUT
// /api/workspaces/{wid}/model-api/choices. An empty object restores inherit.
type PutChoicesRequest struct {
	Choices map[string]string `json:"choices"`
}

// TestRequest is the body for POST /api/tenants/{tid}/model-api/test.
type TestRequest struct {
	ProfileID string `json:"profile_id"`
}

// TestResponse is the public success body for POST T/test. Failure returns
// only ErrorResponse.
type TestResponse struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	RequestID string `json:"request_id"`
}

// ErrorResponse is the public error envelope {code,reason,request_id,field?}.
// Field is omitted when not applicable and is always a whitelisted name.
type ErrorResponse struct {
	Code      ErrorCode `json:"code"`
	Reason    *Reason   `json:"reason"`
	RequestID string    `json:"request_id"`
	Field     string    `json:"field,omitempty"`
}

// ContractError describes a rejected request using the frozen public contract.
// Message is a server-side description and is never serialized to clients.
type ContractError struct {
	Code    ErrorCode
	Reason  *Reason
	Field   string
	Message string
}

func (e *ContractError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// Status returns the HTTP status bound to an error code.
func (e *ContractError) Status() int {
	if e == nil {
		return 0
	}
	return ErrorStatus(e.Code)
}

// ToResponse renders the public error envelope for a request id.
func (e *ContractError) ToResponse(requestID string) ErrorResponse {
	if e == nil {
		return ErrorResponse{RequestID: requestID}
	}
	return ErrorResponse{
		Code:      e.Code,
		Reason:    e.Reason,
		RequestID: requestID,
		Field:     e.Field,
	}
}

// ReasonPtr returns a pointer to a reason for nullable DTO fields.
func ReasonPtr(r Reason) *Reason {
	return &r
}

// IsSupportedStep reports whether s is one of epic/story/issue.
func IsSupportedStep(s string) bool {
	return s == StepEpic || s == StepStory || s == StepIssue
}

// ErrorStatus maps a public error code to its HTTP status.
func ErrorStatus(code ErrorCode) int {
	switch code {
	case CodeInvalidBody:
		return 400
	case CodeUnauthenticated:
		return 401
	case CodeForbidden:
		return 403
	case CodeNotFound:
		return 404
	case CodePreconditionRequired:
		return 428
	case CodeRevConflict:
		return 412
	case CodeKeyReused, CodeInProgress, CodeUnavailable:
		return 409
	case CodeInvalidConfig, CodeInvalidProfile, CodeUnsafeEndpoint:
		return 422
	case CodeRateLimited:
		return 429
	case CodeProviderFailed:
		return 502
	case CodeDependencyUnavailable:
		return 503
	case CodeTimeout:
		return 504
	default:
		return 0
	}
}

// IsKnownErrorCode reports whether code is part of the frozen error enum.
func IsKnownErrorCode(code ErrorCode) bool {
	return ErrorStatus(code) != 0
}

// IsKnownReason reports whether reason is part of the frozen reason enum.
func IsKnownReason(reason Reason) bool {
	switch reason {
	case ReasonMissing, ReasonDisabled, ReasonInvalid, ReasonNoSecret,
		ReasonPolicyDenied, ReasonStale, ReasonNoBinding, ReasonLimit, ReasonUpstream:
		return true
	default:
		return false
	}
}

// ErrorFields is the whitelist of public field names allowed in
// ErrorResponse.field.
var ErrorFields = map[string]bool{
	"base_url":         true,
	"environment":      true,
	"egress_permit":    true,
	"limits":           true,
	"default_profiles": true,
	"profiles":         true,
	"enabled":          true,
	"version_id":       true,
	"choices":          true,
	"profile_id":       true,
}

// IsErrorField reports whether field is in the public whitelist.
func IsErrorField(field string) bool {
	return ErrorFields[field]
}

// TenantETag returns the quoted rev ETag for GET T / write responses.
func TenantETag(rev int64) string {
	return `"` + strconv.FormatInt(rev, 10) + `"`
}

// WorkspaceETag returns the quoted rev-choice_rev ETag for GET W / write
// responses.
func WorkspaceETag(rev, choiceRev int64) string {
	return `"` + strconv.FormatInt(rev, 10) + `-` + strconv.FormatInt(choiceRev, 10) + `"`
}

// UnconfiguredTenantResponse returns the projection for a tenant with no root
// row: versions 0, empty strings/collections, limits null, booleans false and
// reason MISSING.
func UnconfiguredTenantResponse() TenantConfigResponse {
	return TenantConfigResponse{
		Configured:       false,
		Rev:              0,
		Generation:       0,
		Enabled:          false,
		BaseURL:          "",
		Environment:      "",
		EgressPermit:     false,
		Limits:           nil,
		DefaultProfiles:  map[string]string{},
		Profiles:         []Profile{},
		SecretConfigured: false,
		Available:        false,
		Reason:           ReasonPtr(ReasonMissing),
	}
}

// UnconfiguredWorkspaceResponse returns the W projection for a tenant with no
// root row: the T unconfigured projection without secret/egress fields, plus
// choice_rev 0, empty choices and no invalid steps.
func UnconfiguredWorkspaceResponse() WorkspaceConfigResponse {
	return WorkspaceConfigResponse{
		Configured:      false,
		Rev:             0,
		Generation:      0,
		Enabled:         false,
		BaseURL:         "",
		Environment:     "",
		Limits:          nil,
		DefaultProfiles: map[string]string{},
		Profiles:        []Profile{},
		Available:       false,
		Reason:          ReasonPtr(ReasonMissing),
		ChoiceRev:       0,
		Choices:         map[string]string{},
		InvalidSteps:    []string{},
	}
}

// InvalidSteps returns the explicit choice steps that no longer resolve to an
// enabled profile containing that step, in canonical step order. The caller
// provides enabled profiles already scoped to the same tenant and workspace
// projection.
func InvalidSteps(choices map[string]string, enabledProfiles []Profile) []string {
	invalid := make([]string, 0)
	for _, step := range SupportedSteps {
		profileID, ok := choices[step]
		if !ok {
			continue
		}
		resolved := false
		for _, profile := range enabledProfiles {
			if profile.ID == profileID && profile.Enabled && profileSupportsStep(profile, step) {
				resolved = true
				break
			}
		}
		if !resolved {
			invalid = append(invalid, step)
		}
	}
	return invalid
}

func profileSupportsStep(profile Profile, step string) bool {
	for _, s := range profile.Steps {
		if s == step {
			return true
		}
	}
	return false
}
