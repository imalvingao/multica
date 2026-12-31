package modelapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	putTenantFields = []string{
		"base_url", "environment", "egress_permit", "limits", "default_profiles", "profiles",
	}
	limitsFields = []string{
		"max_concurrency", "max_requests_per_minute", "max_cost_per_call_micros",
	}
	profileFields = []string{
		"id", "label", "model", "steps", "enabled",
		"max_input_bytes", "max_output_tokens", "max_cost_per_call_micros",
	}
	tenantResponseFields = []string{
		"configured", "rev", "generation", "enabled", "base_url", "environment",
		"egress_permit", "limits", "default_profiles", "profiles",
		"secret_configured", "available", "reason",
	}
	workspaceResponseFields = []string{
		"configured", "rev", "generation", "enabled", "base_url", "environment",
		"limits", "default_profiles", "profiles", "available", "reason",
		"choice_rev", "choices", "invalid_steps",
	}
	testResponseFields  = []string{"ok", "latency_ms", "request_id"}
	errorResponseFields = []string{"code", "reason", "request_id", "field"}
)

func invalidBody(field, msg string) *ContractError {
	return &ContractError{
		Code:    CodeInvalidBody,
		Reason:  ReasonPtr(ReasonInvalid),
		Field:   field,
		Message: msg,
	}
}

// checkStrictJSON requires a single valid UTF-8 JSON object root and rejects
// duplicate keys at every nesting level, excessive nesting depth and trailing
// content before any typed decoding runs.
func checkStrictJSON(raw []byte) *ContractError {
	if !utf8.Valid(raw) {
		return invalidBody("", "payload is not valid UTF-8")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return invalidBody("", "payload must be a single JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := scanJSONValue(dec, 0, MaxJSONNestingDepth); err != nil {
		return invalidBody("", err.Error())
	}
	if _, err := dec.Token(); err != io.EOF {
		return invalidBody("", "payload has trailing content")
	}
	return nil
}

func scanJSONValue(dec *json.Decoder, depth, maxDepth int) error {
	tok, err := dec.Token()
	if err != nil {
		return errors.New("payload is not valid JSON")
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	depth++
	if depth > maxDepth {
		return errors.New("payload exceeds the JSON nesting limit")
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return errors.New("payload is not valid JSON")
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("payload object key is invalid")
			}
			if seen[key] {
				return errors.New("payload contains a duplicate key")
			}
			seen[key] = true
			if err := scanJSONValue(dec, depth, maxDepth); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("payload is not valid JSON")
		}
		return nil
	case '[':
		for dec.More() {
			if err := scanJSONValue(dec, depth, maxDepth); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("payload is not valid JSON")
		}
		return nil
	default:
		return errors.New("payload is not valid JSON")
	}
}

func firstJSONByte(raw []byte) byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0
	}
	return trimmed[0]
}

func decodeObjectRaw(raw []byte) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, false
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	return obj, true
}

func decodeArrayRaw(raw []byte) ([]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(trimmed, &arr); err != nil {
		return nil, false
	}
	if arr == nil {
		arr = []json.RawMessage{}
	}
	return arr, true
}

func decodeStringRaw(raw []byte) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeBoolRaw(raw []byte) (bool, bool) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		return false, false
	}
}

// decodeInt64Raw accepts only a JSON integer token (no fraction or exponent)
// and rejects values that do not fit int64. Range/business bounds are checked
// by validation so they map to the contract's 422 errors.
func decodeInt64Raw(raw []byte) (int64, bool) {
	trimmed := string(bytes.TrimSpace(raw))
	if trimmed == "" {
		return 0, false
	}
	digits := trimmed
	if digits[0] == '-' {
		digits = digits[1:]
		if digits == "0" {
			return 0, false
		}
	}
	if len(digits) == 0 || (len(digits) > 1 && digits[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// strictObject parses a JSON object and enforces the exact allowed key set
// (case-sensitive), required keys and JSON object type. ownerField is the
// whitelisted top-level field reported for nested malformed objects.
func strictObject(raw []byte, name, ownerField string, allowed, required []string) (map[string]json.RawMessage, *ContractError) {
	obj, ok := decodeObjectRaw(raw)
	if !ok {
		return nil, invalidBody(ownerField, name+" must be a JSON object")
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = true
	}
	for key := range obj {
		if !allowedSet[key] {
			return nil, invalidBody(ownerField, name+" contains an unknown or case-aliased field")
		}
	}
	for _, key := range required {
		if _, exists := obj[key]; !exists {
			field := ownerField
			if ownerField == "" && IsErrorField(key) {
				field = key
			}
			return nil, invalidBody(field, name+" is missing required field "+key)
		}
	}
	return obj, nil
}

func decodeStringField(obj map[string]json.RawMessage, key, ownerField, name string) (string, *ContractError) {
	s, ok := decodeStringRaw(obj[key])
	if !ok {
		return "", invalidBody(ownerField, name+"."+key+" must be a string")
	}
	return s, nil
}

func decodeBoolField(obj map[string]json.RawMessage, key, ownerField, name string) (bool, *ContractError) {
	b, ok := decodeBoolRaw(obj[key])
	if !ok {
		return false, invalidBody(ownerField, name+"."+key+" must be a boolean")
	}
	return b, nil
}

func decodeInt64Field(obj map[string]json.RawMessage, key, ownerField, name string) (int64, *ContractError) {
	v, ok := decodeInt64Raw(obj[key])
	if !ok {
		return 0, invalidBody(ownerField, name+"."+key+" must be an integer")
	}
	return v, nil
}

func decodeStringMap(raw []byte, ownerField, name string) (map[string]string, *ContractError) {
	obj, ok := decodeObjectRaw(raw)
	if !ok {
		return nil, invalidBody(ownerField, name+" must be a JSON object")
	}
	out := make(map[string]string, len(obj))
	for key, valueRaw := range obj {
		value, ok := decodeStringRaw(valueRaw)
		if !ok {
			return nil, invalidBody(ownerField, name+" values must be strings")
		}
		out[key] = value
	}
	return out, nil
}

func decodeStringArray(raw []byte, ownerField, name string) ([]string, *ContractError) {
	arr, ok := decodeArrayRaw(raw)
	if !ok {
		return nil, invalidBody(ownerField, name+" must be a JSON array")
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := decodeStringRaw(item)
		if !ok {
			return nil, invalidBody(ownerField, name+" entries must be strings")
		}
		out = append(out, s)
	}
	return out, nil
}

func decodeProfile(raw []byte) (Profile, *ContractError) {
	var profile Profile
	obj, err := strictObject(raw, "profile", "profiles", profileFields, profileFields)
	if err != nil {
		return profile, err
	}
	if profile.ID, err = decodeStringField(obj, "id", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	if profile.Label, err = decodeStringField(obj, "label", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	if profile.Model, err = decodeStringField(obj, "model", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	if profile.Steps, err = decodeStringArray(obj["steps"], "profiles", "profile.steps"); err != nil {
		return Profile{}, err
	}
	if profile.Enabled, err = decodeBoolField(obj, "enabled", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	if profile.MaxInputBytes, err = decodeInt64Field(obj, "max_input_bytes", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	if profile.MaxOutputTokens, err = decodeInt64Field(obj, "max_output_tokens", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	if profile.MaxCostPerCallMicros, err = decodeInt64Field(obj, "max_cost_per_call_micros", "profiles", "profile"); err != nil {
		return Profile{}, err
	}
	return profile, nil
}

func decodeLimits(raw []byte) (Limits, *ContractError) {
	var limits Limits
	obj, err := strictObject(raw, "limits", "limits", limitsFields, limitsFields)
	if err != nil {
		return limits, err
	}
	if limits.MaxConcurrency, err = decodeInt64Field(obj, "max_concurrency", "limits", "limits"); err != nil {
		return Limits{}, err
	}
	if limits.MaxRequestsPerMinute, err = decodeInt64Field(obj, "max_requests_per_minute", "limits", "limits"); err != nil {
		return Limits{}, err
	}
	if limits.MaxCostPerCallMicros, err = decodeInt64Field(obj, "max_cost_per_call_micros", "limits", "limits"); err != nil {
		return Limits{}, err
	}
	return limits, nil
}

func decodeProfilesArray(raw []byte) ([]Profile, *ContractError) {
	arr, ok := decodeArrayRaw(raw)
	if !ok {
		return nil, invalidBody("profiles", "profiles must be a JSON array")
	}
	out := make([]Profile, 0, len(arr))
	for _, item := range arr {
		profile, err := decodeProfile(item)
		if err != nil {
			return nil, err
		}
		out = append(out, profile)
	}
	return out, nil
}

// DecodePutTenantRequest strictly decodes a PUT T full-save body. It only
// checks JSON shape and types; use ParsePutTenantRequest or ValidatePutTenant
// for the 422 configuration rules.
func DecodePutTenantRequest(raw []byte) (PutTenantRequest, *ContractError) {
	var req PutTenantRequest
	if err := checkStrictJSON(raw); err != nil {
		return req, err
	}
	obj, err := strictObject(raw, "PUT tenant model config", "", putTenantFields, putTenantFields)
	if err != nil {
		return req, err
	}
	if req.BaseURL, err = decodeStringField(obj, "base_url", "base_url", "body"); err != nil {
		return PutTenantRequest{}, err
	}
	if req.Environment, err = decodeStringField(obj, "environment", "environment", "body"); err != nil {
		return PutTenantRequest{}, err
	}
	if req.EgressPermit, err = decodeBoolField(obj, "egress_permit", "egress_permit", "body"); err != nil {
		return PutTenantRequest{}, err
	}
	if req.Limits, err = decodeLimits(obj["limits"]); err != nil {
		return PutTenantRequest{}, err
	}
	if req.DefaultProfiles, err = decodeStringMap(obj["default_profiles"], "default_profiles", "default_profiles"); err != nil {
		return PutTenantRequest{}, err
	}
	if req.Profiles, err = decodeProfilesArray(obj["profiles"]); err != nil {
		return PutTenantRequest{}, err
	}
	return req, nil
}

// ParsePutTenantRequest decodes and validates a PUT T body. stateEnabled is
// the tenant's current enabled state; when true the request must leave a
// complete default for every supported step.
func ParsePutTenantRequest(raw []byte, stateEnabled bool) (PutTenantRequest, *ContractError) {
	req, err := DecodePutTenantRequest(raw)
	if err != nil {
		return PutTenantRequest{}, err
	}
	if err := ValidatePutTenant(req, stateEnabled); err != nil {
		return PutTenantRequest{}, err
	}
	return req, nil
}

// DecodePutStateRequest strictly decodes a PUT T/state body.
func DecodePutStateRequest(raw []byte) (PutStateRequest, *ContractError) {
	var req PutStateRequest
	if err := checkStrictJSON(raw); err != nil {
		return req, err
	}
	obj, err := strictObject(raw, "PUT tenant model state", "", []string{"enabled"}, []string{"enabled"})
	if err != nil {
		return req, err
	}
	if req.Enabled, err = decodeBoolField(obj, "enabled", "enabled", "body"); err != nil {
		return req, err
	}
	return req, nil
}

// ParsePutStateRequest decodes and validates a PUT T/state body. Any boolean
// is valid; state-transition checks belong to the write service.
func ParsePutStateRequest(raw []byte) (PutStateRequest, *ContractError) {
	req, err := DecodePutStateRequest(raw)
	if err != nil {
		return PutStateRequest{}, err
	}
	if err := ValidatePutStateRequest(req); err != nil {
		return PutStateRequest{}, err
	}
	return req, nil
}

func decodeUUIDString(raw []byte, field string) (uuid.UUID, *ContractError) {
	s, ok := decodeStringRaw(raw)
	if !ok {
		return uuid.Nil, invalidBody(field, field+" must be a UUID string")
	}
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return uuid.Nil, invalidBody(field, field+" must be a canonical UUID")
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return uuid.Nil, invalidBody(field, field+" must be a canonical UUID")
		}
	}
	parsed, err := uuid.Parse(strings.ToLower(s))
	if err != nil {
		return uuid.Nil, invalidBody(field, field+" must be a canonical UUID")
	}
	return parsed, nil
}

// DecodePutSecretRequest strictly decodes a PUT T/secret body.
func DecodePutSecretRequest(raw []byte) (PutSecretRequest, *ContractError) {
	var req PutSecretRequest
	if err := checkStrictJSON(raw); err != nil {
		return req, err
	}
	obj, err := strictObject(raw, "PUT tenant model secret", "", []string{"version_id"}, []string{"version_id"})
	if err != nil {
		return req, err
	}
	if req.VersionID, err = decodeUUIDString(obj["version_id"], "version_id"); err != nil {
		return req, err
	}
	return req, nil
}

// ParsePutSecretRequest decodes and validates a PUT T/secret body.
func ParsePutSecretRequest(raw []byte) (PutSecretRequest, *ContractError) {
	req, err := DecodePutSecretRequest(raw)
	if err != nil {
		return PutSecretRequest{}, err
	}
	if err := ValidatePutSecretRequest(req); err != nil {
		return PutSecretRequest{}, err
	}
	return req, nil
}

// DecodePutChoicesRequest strictly decodes a PUT W/choices body.
func DecodePutChoicesRequest(raw []byte) (PutChoicesRequest, *ContractError) {
	var req PutChoicesRequest
	if err := checkStrictJSON(raw); err != nil {
		return req, err
	}
	obj, err := strictObject(raw, "PUT workspace choices", "", []string{"choices"}, []string{"choices"})
	if err != nil {
		return req, err
	}
	if req.Choices, err = decodeStringMap(obj["choices"], "choices", "choices"); err != nil {
		return req, err
	}
	return req, nil
}

// ParsePutChoicesRequest decodes and validates a PUT W/choices body shape. The
// selected profile availability/allowed-step checks belong to
// ValidateChoiceTargets with the workspace's enabled profiles.
func ParsePutChoicesRequest(raw []byte) (PutChoicesRequest, *ContractError) {
	req, err := DecodePutChoicesRequest(raw)
	if err != nil {
		return PutChoicesRequest{}, err
	}
	if err := ValidatePutChoicesRequest(req); err != nil {
		return PutChoicesRequest{}, err
	}
	return req, nil
}

// DecodeTestRequest strictly decodes a POST T/test body.
func DecodeTestRequest(raw []byte) (TestRequest, *ContractError) {
	var req TestRequest
	if err := checkStrictJSON(raw); err != nil {
		return req, err
	}
	obj, err := strictObject(raw, "POST tenant model test", "", []string{"profile_id"}, []string{"profile_id"})
	if err != nil {
		return req, err
	}
	if req.ProfileID, err = decodeStringField(obj, "profile_id", "profile_id", "body"); err != nil {
		return TestRequest{}, err
	}
	return req, nil
}

// ParseTestRequest decodes and validates a POST T/test body.
func ParseTestRequest(raw []byte) (TestRequest, *ContractError) {
	req, err := DecodeTestRequest(raw)
	if err != nil {
		return TestRequest{}, err
	}
	if err := ValidateTestRequest(req); err != nil {
		return TestRequest{}, err
	}
	return req, nil
}

func asResponseError(ce *ContractError) error {
	if ce == nil {
		return errors.New("invalid payload")
	}
	return fmt.Errorf("%s: %s", ce.Code, ce.Message)
}

func decodeNullableLimits(raw []byte) (*Limits, *ContractError) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	limits, err := decodeLimits(raw)
	if err != nil {
		return nil, err
	}
	return &limits, nil
}

func decodeNullableReason(raw []byte) (*Reason, *ContractError) {
	if string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	s, ok := decodeStringRaw(raw)
	if !ok {
		return nil, invalidBody("reason", "reason must be a string or null")
	}
	reason := Reason(s)
	if !IsKnownReason(reason) {
		return nil, invalidBody("reason", "reason is not in the frozen enum")
	}
	return &reason, nil
}

// DecodeTenantConfigResponse strictly decodes a T projection sample/response.
func DecodeTenantConfigResponse(raw []byte) (TenantConfigResponse, error) {
	var resp TenantConfigResponse
	if err := checkStrictJSON(raw); err != nil {
		return resp, asResponseError(err)
	}
	obj, err := strictObject(raw, "tenant config response", "", tenantResponseFields, tenantResponseFields)
	if err != nil {
		return resp, asResponseError(err)
	}
	if resp.Configured, err = decodeBoolField(obj, "configured", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Rev, err = decodeInt64Field(obj, "rev", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Generation, err = decodeInt64Field(obj, "generation", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Enabled, err = decodeBoolField(obj, "enabled", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.BaseURL, err = decodeStringField(obj, "base_url", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Environment, err = decodeStringField(obj, "environment", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.EgressPermit, err = decodeBoolField(obj, "egress_permit", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Limits, err = decodeNullableLimits(obj["limits"]); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.DefaultProfiles, err = decodeStringMap(obj["default_profiles"], "default_profiles", "default_profiles"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Profiles, err = decodeProfilesArray(obj["profiles"]); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.SecretConfigured, err = decodeBoolField(obj, "secret_configured", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Available, err = decodeBoolField(obj, "available", "", "body"); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	if resp.Reason, err = decodeNullableReason(obj["reason"]); err != nil {
		return TenantConfigResponse{}, asResponseError(err)
	}
	return resp, nil
}

// DecodeWorkspaceConfigResponse strictly decodes a W projection sample/response.
func DecodeWorkspaceConfigResponse(raw []byte) (WorkspaceConfigResponse, error) {
	var resp WorkspaceConfigResponse
	if err := checkStrictJSON(raw); err != nil {
		return resp, asResponseError(err)
	}
	obj, err := strictObject(raw, "workspace config response", "", workspaceResponseFields, workspaceResponseFields)
	if err != nil {
		return resp, asResponseError(err)
	}
	if resp.Configured, err = decodeBoolField(obj, "configured", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Rev, err = decodeInt64Field(obj, "rev", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Generation, err = decodeInt64Field(obj, "generation", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Enabled, err = decodeBoolField(obj, "enabled", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.BaseURL, err = decodeStringField(obj, "base_url", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Environment, err = decodeStringField(obj, "environment", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Limits, err = decodeNullableLimits(obj["limits"]); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.DefaultProfiles, err = decodeStringMap(obj["default_profiles"], "default_profiles", "default_profiles"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Profiles, err = decodeProfilesArray(obj["profiles"]); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Available, err = decodeBoolField(obj, "available", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Reason, err = decodeNullableReason(obj["reason"]); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.ChoiceRev, err = decodeInt64Field(obj, "choice_rev", "", "body"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.Choices, err = decodeStringMap(obj["choices"], "choices", "choices"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	if resp.InvalidSteps, err = decodeStringArray(obj["invalid_steps"], "invalid_steps", "invalid_steps"); err != nil {
		return WorkspaceConfigResponse{}, asResponseError(err)
	}
	return resp, nil
}

// DecodeTestResponse strictly decodes a POST T/test success response.
func DecodeTestResponse(raw []byte) (TestResponse, error) {
	var resp TestResponse
	if err := checkStrictJSON(raw); err != nil {
		return resp, asResponseError(err)
	}
	obj, err := strictObject(raw, "test response", "", testResponseFields, testResponseFields)
	if err != nil {
		return resp, asResponseError(err)
	}
	if resp.OK, err = decodeBoolField(obj, "ok", "", "body"); err != nil {
		return TestResponse{}, asResponseError(err)
	}
	if resp.LatencyMS, err = decodeInt64Field(obj, "latency_ms", "", "body"); err != nil {
		return TestResponse{}, asResponseError(err)
	}
	if resp.RequestID, err = decodeStringField(obj, "request_id", "", "body"); err != nil {
		return TestResponse{}, asResponseError(err)
	}
	return resp, nil
}

// DecodeErrorResponse strictly decodes a public error body sample.
func DecodeErrorResponse(raw []byte) (ErrorResponse, error) {
	var resp ErrorResponse
	if err := checkStrictJSON(raw); err != nil {
		return resp, asResponseError(err)
	}
	obj, err := strictObject(raw, "error response", "", errorResponseFields, []string{"code", "reason", "request_id"})
	if err != nil {
		return resp, asResponseError(err)
	}
	codeStr, ok := decodeStringRaw(obj["code"])
	if !ok {
		return ErrorResponse{}, errors.New("error response code must be a string")
	}
	resp.Code = ErrorCode(codeStr)
	if !IsKnownErrorCode(resp.Code) {
		return ErrorResponse{}, errors.New("error response code is not in the frozen enum")
	}
	if resp.Reason, err = decodeNullableReason(obj["reason"]); err != nil {
		return ErrorResponse{}, asResponseError(err)
	}
	if resp.RequestID, err = decodeStringField(obj, "request_id", "", "body"); err != nil {
		return ErrorResponse{}, asResponseError(err)
	}
	if fieldRaw, exists := obj["field"]; exists {
		field, ok := decodeStringRaw(fieldRaw)
		if !ok {
			return ErrorResponse{}, errors.New("error response field must be a string")
		}
		resp.Field = field
	}
	return resp, nil
}
