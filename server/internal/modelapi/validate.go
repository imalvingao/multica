package modelapi

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

var profileIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

var reservedIPv4CIDRs = []*net.IPNet{
	// Shared address space (RFC 6598), benchmarking (RFC 2544), and the
	// protocol/documentation reserved blocks that are never a provider host.
	mustParseCIDR("100.64.0.0/10"),
	mustParseCIDR("192.0.0.0/24"),
	mustParseCIDR("198.18.0.0/15"),
	mustParseCIDR("192.0.2.0/24"),
	mustParseCIDR("198.51.100.0/24"),
	mustParseCIDR("203.0.113.0/24"),
	mustParseCIDR("240.0.0.0/4"),
}

func mustParseCIDR(s string) *net.IPNet {
	_, network, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return network
}

func unsafeEndpoint(msg string) *ContractError {
	return &ContractError{
		Code:    CodeUnsafeEndpoint,
		Reason:  ReasonPtr(ReasonInvalid),
		Field:   "base_url",
		Message: msg,
	}
}

// validateBaseURL applies the static endpoint safety rules of the contract:
// an absolute HTTPS URL with a global-unicast host, no userinfo, query,
// fragment, ambiguous encoding or literal loopback/private/link-local/reserved
// address. Deployment policy matching is checked by the endpoint slice.
func validateBaseURL(raw string) *ContractError {
	if raw == "" {
		return unsafeEndpoint("base_url is required")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] == 0x7f || raw[i] == '\\' {
			return unsafeEndpoint("base_url contains whitespace, a control character or a backslash")
		}
	}
	lowerRaw := strings.ToLower(raw)
	if strings.Contains(lowerRaw, "%2f") || strings.Contains(lowerRaw, "%5c") {
		return unsafeEndpoint("base_url contains an ambiguous encoded path separator")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" {
		return unsafeEndpoint("base_url is not a valid absolute URL")
	}
	if parsed.Scheme != "https" {
		return unsafeEndpoint("base_url must use https")
	}
	if parsed.User != nil {
		return unsafeEndpoint("base_url must not contain userinfo")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return unsafeEndpoint("base_url must not contain a query or fragment")
	}
	host := parsed.Hostname()
	if host == "" {
		return unsafeEndpoint("base_url must contain a host")
	}
	if strings.Contains(host, "%") {
		return unsafeEndpoint("base_url host must not contain an IPv6 zone")
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return unsafeEndpoint("base_url port is out of range")
		}
	} else if parsed.Host != host && !strings.HasPrefix(parsed.Host, "[") {
		// A colon without a parseable port is malformed.
		return unsafeEndpoint("base_url port is malformed")
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") ||
		lowerHost == "metadata.google.internal" || lowerHost == "metadata.goog" ||
		strings.HasSuffix(lowerHost, ".local") {
		return unsafeEndpoint("base_url host is local, link-local or metadata")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.To4() != nil && strings.Contains(host, ":") {
			return unsafeEndpoint("base_url host is an IPv4-mapped IPv6 address")
		}
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
			!ip.IsGlobalUnicast() {
			return unsafeEndpoint("base_url host is a loopback, private, link-local or reserved address")
		}
		if ip4 := ip.To4(); ip4 != nil {
			for _, network := range reservedIPv4CIDRs {
				if network.Contains(ip4) {
					return unsafeEndpoint("base_url host is a reserved address")
				}
			}
		}
	}
	// The send-time egress policy is stricter than the syntax checks above
	// (no trailing slash, canonical path, DNS-safe host labels). Reuse it so
	// every saved endpoint can be parsed by the controlled egress client.
	if _, err := splitllm.NewEgressPolicy(raw); err != nil {
		return unsafeEndpoint("base_url must be a canonical HTTPS endpoint accepted by the egress policy")
	}
	return nil
}

func validateEnvironment(env string) *ContractError {
	if len(env) == 0 || len(env) > MaxEnvironmentBytes {
		return &ContractError{
			Code:    CodeInvalidConfig,
			Reason:  ReasonPtr(ReasonInvalid),
			Field:   "environment",
			Message: "environment must be 1 to 128 bytes",
		}
	}
	if strings.TrimSpace(env) != env {
		return &ContractError{
			Code:    CodeInvalidConfig,
			Reason:  ReasonPtr(ReasonInvalid),
			Field:   "environment",
			Message: "environment must not have leading or trailing whitespace",
		}
	}
	for i := 0; i < len(env); i++ {
		if env[i] < 0x20 || env[i] == 0x7f {
			return &ContractError{
				Code:    CodeInvalidConfig,
				Reason:  ReasonPtr(ReasonInvalid),
				Field:   "environment",
				Message: "environment must not contain control characters",
			}
		}
	}
	return nil
}

func validPositiveInteger(v int64) bool {
	return v >= 1 && v <= MaxSafeInteger
}

func validateLimits(limits Limits) *ContractError {
	if !validPositiveInteger(limits.MaxConcurrency) ||
		!validPositiveInteger(limits.MaxRequestsPerMinute) ||
		!validPositiveInteger(limits.MaxCostPerCallMicros) {
		return &ContractError{
			Code:    CodeInvalidConfig,
			Reason:  ReasonPtr(ReasonInvalid),
			Field:   "limits",
			Message: "limits values must be positive integers within the safe integer range",
		}
	}
	return nil
}

func invalidProfile(msg string) *ContractError {
	return &ContractError{
		Code:    CodeInvalidProfile,
		Reason:  ReasonPtr(ReasonInvalid),
		Field:   "profiles",
		Message: msg,
	}
}

func validateProfileFields(profile Profile, limitCost int64) *ContractError {
	if !profileIDPattern.MatchString(profile.ID) {
		return invalidProfile("profile id must match [A-Za-z0-9._-]{1,128}")
	}
	if len(profile.Label) < 1 || len(profile.Label) > 128 {
		return invalidProfile("profile label must be 1 to 128 bytes")
	}
	if len(profile.Model) < 1 || len(profile.Model) > 128 {
		return invalidProfile("profile model must be 1 to 128 bytes")
	}
	if len(profile.Steps) < 1 || len(profile.Steps) > len(SupportedSteps) {
		return invalidProfile("profile steps must contain one to three supported steps")
	}
	seen := map[string]bool{}
	for _, step := range profile.Steps {
		if !IsSupportedStep(step) {
			return invalidProfile("profile steps must be a subset of epic, story and issue")
		}
		if seen[step] {
			return invalidProfile("profile steps must not contain duplicates")
		}
		seen[step] = true
	}
	if !validPositiveInteger(profile.MaxInputBytes) ||
		!validPositiveInteger(profile.MaxOutputTokens) ||
		!validPositiveInteger(profile.MaxCostPerCallMicros) {
		return invalidProfile("profile limits must be positive integers within the safe integer range")
	}
	if profile.MaxCostPerCallMicros > limitCost {
		return invalidProfile("profile max_cost_per_call_micros exceeds the tenant limit")
	}
	return nil
}

func invalidDefaultProfiles(msg string) *ContractError {
	return &ContractError{
		Code:    CodeInvalidConfig,
		Reason:  ReasonPtr(ReasonInvalid),
		Field:   "default_profiles",
		Message: msg,
	}
}

func validateDefaults(defaults map[string]string, profiles []Profile, enabled bool) *ContractError {
	byID := make(map[string]Profile, len(profiles))
	for _, profile := range profiles {
		byID[profile.ID] = profile
	}
	for step, profileID := range defaults {
		if !IsSupportedStep(step) {
			return invalidDefaultProfiles("default_profiles keys must be supported steps")
		}
		if !profileIDPattern.MatchString(profileID) {
			return invalidDefaultProfiles("default_profiles values must be profile ids")
		}
		profile, exists := byID[profileID]
		if !exists || !profile.Enabled || !profileSupportsStep(profile, step) {
			return invalidDefaultProfiles("default_profiles must reference an enabled profile that supports the step")
		}
	}
	if enabled {
		for _, step := range SupportedSteps {
			if _, exists := defaults[step]; !exists {
				return invalidDefaultProfiles("an enabled config requires exactly one default for every supported step")
			}
		}
	}
	return nil
}

func validateProfiles(profiles []Profile, limitCost int64) *ContractError {
	if len(profiles) > MaxProfiles {
		return invalidProfile("profiles must not contain more than 100 entries")
	}
	seen := make(map[string]bool, len(profiles))
	for _, profile := range profiles {
		if err := validateProfileFields(profile, limitCost); err != nil {
			return err
		}
		if seen[profile.ID] {
			return invalidProfile("profile ids must be unique")
		}
		seen[profile.ID] = true
	}
	return nil
}

// ValidatePutTenant applies the 422 configuration rules to a decoded PUT T
// body. stateEnabled is the current enabled state; a true state requires the
// request to keep a complete default for every supported step. Rules that
// depend on stored rows (for example new profiles are created disabled) belong
// to the write slice.
func ValidatePutTenant(req PutTenantRequest, stateEnabled bool) *ContractError {
	if err := validateBaseURL(req.BaseURL); err != nil {
		return err
	}
	if err := validateEnvironment(req.Environment); err != nil {
		return err
	}
	if err := validateLimits(req.Limits); err != nil {
		return err
	}
	if err := validateProfiles(req.Profiles, req.Limits.MaxCostPerCallMicros); err != nil {
		return err
	}
	if err := validateDefaults(req.DefaultProfiles, req.Profiles, stateEnabled); err != nil {
		return err
	}
	return nil
}

// ValidatePutStateRequest accepts any boolean state body; transition rules
// (for example refusing enable without egress permit) belong to the write
// service.
func ValidatePutStateRequest(_ PutStateRequest) *ContractError {
	return nil
}

// ValidatePutSecretRequest rejects a nil version UUID. Version validity and
// rotation rules belong to the secret slice.
func ValidatePutSecretRequest(req PutSecretRequest) *ContractError {
	if req.VersionID == uuid.Nil {
		return invalidBody("version_id", "version_id must not be nil")
	}
	return nil
}

// ValidatePutChoicesRequest checks the static shape of a PUT W/choices body:
// supported step keys and syntactically valid profile ids. Empty choices are
// always allowed.
func ValidatePutChoicesRequest(req PutChoicesRequest) *ContractError {
	for step := range req.Choices {
		if !IsSupportedStep(step) {
			return invalidBody("choices", "choices keys must be supported steps")
		}
	}
	for _, profileID := range req.Choices {
		if !profileIDPattern.MatchString(profileID) {
			return invalidBody("choices", "choices values must be profile ids")
		}
	}
	return nil
}

// ValidateChoiceTargets checks that every explicit choice resolves to an
// enabled profile of the same scope that supports that step. The caller passes
// enabled profiles already scoped to the tenant; cross-tenant probing must be
// answered as 404 NOT_FOUND by the handler before this helper runs.
func ValidateChoiceTargets(choices map[string]string, enabledProfiles []Profile) *ContractError {
	if err := ValidatePutChoicesRequest(PutChoicesRequest{Choices: choices}); err != nil {
		return err
	}
	for _, step := range SupportedSteps {
		profileID, exists := choices[step]
		if !exists {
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
			return &ContractError{
				Code:    CodeInvalidProfile,
				Reason:  ReasonPtr(ReasonInvalid),
				Field:   "choices",
				Message: "choices must reference enabled profiles that support the step",
			}
		}
	}
	return nil
}

// ValidateTestRequest checks the profile_id syntax of a POST T/test body.
func ValidateTestRequest(req TestRequest) *ContractError {
	if !profileIDPattern.MatchString(req.ProfileID) {
		return invalidBody("profile_id", "profile_id must match [A-Za-z0-9._-]{1,128}")
	}
	return nil
}

func responseErr(msg string) error {
	return fmt.Errorf("modelapi contract violation: %s", msg)
}

func validateResponseReason(configured, available bool, reason *Reason) error {
	if reason != nil && !IsKnownReason(*reason) {
		return responseErr("reason is not in the frozen enum")
	}
	if !configured {
		if reason == nil || *reason != ReasonMissing {
			return responseErr("an unconfigured projection must have reason MISSING")
		}
		return nil
	}
	if reason != nil && *reason == ReasonMissing {
		return responseErr("a configured projection must not have reason MISSING")
	}
	if available && reason != nil {
		return responseErr("an available projection must have reason null")
	}
	if !available && reason == nil {
		return responseErr("an unavailable configured projection must have a reason")
	}
	return nil
}

func validateResponseProfiles(profiles []Profile, limits *Limits, onlyEnabled bool) error {
	if err := validateProfiles(profiles, limits.MaxCostPerCallMicros); err != nil {
		return responseErr(err.Message)
	}
	if onlyEnabled {
		for _, profile := range profiles {
			if !profile.Enabled {
				return responseErr("workspace projection must list only enabled profiles")
			}
		}
	}
	return nil
}

func validateEmptyResponseFields(configured bool, rev, generation int64, enabled bool, baseURL, environment string, limits *Limits, defaults map[string]string, profiles []Profile, available bool) error {
	if configured {
		return nil
	}
	if rev != 0 || generation != 0 || enabled || baseURL != "" || environment != "" ||
		limits != nil || len(defaults) != 0 || len(profiles) != 0 || available {
		return responseErr("unconfigured projection must use zero values and empty collections")
	}
	return nil
}

// ValidateTenantConfigResponse checks a decoded T projection against the
// frozen contract projection rules.
func ValidateTenantConfigResponse(resp TenantConfigResponse) error {
	if err := validateEmptyResponseFields(resp.Configured, resp.Rev, resp.Generation, resp.Enabled,
		resp.BaseURL, resp.Environment, resp.Limits, resp.DefaultProfiles, resp.Profiles, resp.Available); err != nil {
		return err
	}
	if err := validateResponseReason(resp.Configured, resp.Available, resp.Reason); err != nil {
		return err
	}
	if !resp.Configured {
		if resp.EgressPermit || resp.SecretConfigured {
			return responseErr("unconfigured projection must have egress_permit and secret_configured false")
		}
		return nil
	}
	if resp.Rev < 1 || resp.Rev > MaxSafeInteger {
		return responseErr("rev must be a positive safe integer")
	}
	if resp.Generation < 1 || resp.Generation > MaxSafeInteger {
		return responseErr("generation must be a positive safe integer")
	}
	if err := validateBaseURL(resp.BaseURL); err != nil {
		return responseErr(err.Message)
	}
	if err := validateEnvironment(resp.Environment); err != nil {
		return responseErr(err.Message)
	}
	if resp.Limits == nil {
		return responseErr("configured projection requires limits")
	}
	if err := validateLimits(*resp.Limits); err != nil {
		return responseErr(err.Message)
	}
	if err := validateResponseProfiles(resp.Profiles, resp.Limits, false); err != nil {
		return err
	}
	if err := validateDefaults(resp.DefaultProfiles, resp.Profiles, resp.Enabled); err != nil {
		return responseErr(err.Message)
	}
	return nil
}

// ValidateWorkspaceConfigResponse checks a decoded W projection against the
// frozen contract projection rules, including invalid_steps consistency.
func ValidateWorkspaceConfigResponse(resp WorkspaceConfigResponse) error {
	if err := validateEmptyResponseFields(resp.Configured, resp.Rev, resp.Generation, resp.Enabled,
		resp.BaseURL, resp.Environment, resp.Limits, resp.DefaultProfiles, resp.Profiles, resp.Available); err != nil {
		return err
	}
	if err := validateResponseReason(resp.Configured, resp.Available, resp.Reason); err != nil {
		return err
	}
	if !resp.Configured {
		if resp.ChoiceRev != 0 || len(resp.Choices) != 0 || len(resp.InvalidSteps) != 0 {
			return responseErr("unconfigured workspace projection must have choice_rev 0 and empty choice fields")
		}
		return nil
	}
	if resp.Rev < 1 || resp.Rev > MaxSafeInteger {
		return responseErr("rev must be a positive safe integer")
	}
	if resp.Generation < 1 || resp.Generation > MaxSafeInteger {
		return responseErr("generation must be a positive safe integer")
	}
	if resp.ChoiceRev < 0 || resp.ChoiceRev > MaxSafeInteger {
		return responseErr("choice_rev must be a non-negative safe integer")
	}
	if len(resp.Choices) > 0 && resp.ChoiceRev < 1 {
		return responseErr("explicit choices require a positive choice_rev")
	}
	if err := validateBaseURL(resp.BaseURL); err != nil {
		return responseErr(err.Message)
	}
	if err := validateEnvironment(resp.Environment); err != nil {
		return responseErr(err.Message)
	}
	if resp.Limits == nil {
		return responseErr("configured workspace projection requires limits")
	}
	if err := validateLimits(*resp.Limits); err != nil {
		return responseErr(err.Message)
	}
	if err := validateResponseProfiles(resp.Profiles, resp.Limits, true); err != nil {
		return err
	}
	if err := validateDefaults(resp.DefaultProfiles, resp.Profiles, resp.Enabled); err != nil {
		return responseErr(err.Message)
	}
	if err := ValidatePutChoicesRequest(PutChoicesRequest{Choices: resp.Choices}); err != nil {
		return responseErr(err.Message)
	}
	expectedInvalid := InvalidSteps(resp.Choices, resp.Profiles)
	if len(expectedInvalid) != len(resp.InvalidSteps) {
		return responseErr("invalid_steps does not match the invalid explicit choices")
	}
	for i := range expectedInvalid {
		if expectedInvalid[i] != resp.InvalidSteps[i] {
			return responseErr("invalid_steps is not in canonical step order or contains a non-invalid step")
		}
	}
	return nil
}

// ValidateTestResponse checks a POST T/test success response.
func ValidateTestResponse(resp TestResponse) error {
	if !resp.OK {
		return responseErr("a test success response must have ok=true")
	}
	if resp.LatencyMS < 0 || resp.LatencyMS > MaxSafeInteger {
		return responseErr("latency_ms must be a non-negative safe integer")
	}
	if len(resp.RequestID) < 1 || len(resp.RequestID) > 128 {
		return responseErr("request_id must be 1 to 128 bytes")
	}
	return nil
}

// ValidateErrorResponse checks the public error envelope fields.
func ValidateErrorResponse(resp ErrorResponse) error {
	if !IsKnownErrorCode(resp.Code) {
		return responseErr("error code is not in the frozen enum")
	}
	if resp.Reason != nil && !IsKnownReason(*resp.Reason) {
		return responseErr("reason is not in the frozen enum")
	}
	if resp.Field != "" && !IsErrorField(resp.Field) {
		return responseErr("field is not in the public whitelist")
	}
	if len(resp.RequestID) < 1 || len(resp.RequestID) > 128 {
		return responseErr("request_id must be 1 to 128 bytes")
	}
	return nil
}
