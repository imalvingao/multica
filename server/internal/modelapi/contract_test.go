package modelapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type sampleManifest struct {
	Contract string        `json:"contract"`
	Source   string        `json:"source"`
	Notes    string        `json:"notes"`
	Samples  []sampleEntry `json:"samples"`
}

type sampleEntry struct {
	ID           string             `json:"id"`
	Kind         string             `json:"kind"`
	Schema       string             `json:"schema"`
	Endpoint     string             `json:"endpoint"`
	Status       int                `json:"status"`
	StatusByCode bool               `json:"status_by_code"`
	File         string             `json:"file"`
	Headers      map[string]string  `json:"headers"`
	StateEnabled bool               `json:"state_enabled"`
	Expect       *sampleExpectation `json:"expect"`
}

type sampleExpectation struct {
	Status int     `json:"status"`
	Code   string  `json:"code"`
	Reason *string `json:"reason"`
	Field  *string `json:"field"`
}

func loadManifest(t *testing.T) sampleManifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "contracts", "v1", "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest sampleManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if manifest.Contract != ContractVersion {
		t.Fatalf("manifest contract = %q, want %q", manifest.Contract, ContractVersion)
	}
	if len(manifest.Samples) == 0 {
		t.Fatal("manifest has no samples")
	}
	return manifest
}

func TestContractSamples(t *testing.T) {
	manifest := loadManifest(t)
	root := filepath.Join("testdata", "contracts", "v1")
	for _, sample := range manifest.Samples {
		sample := sample
		t.Run(sample.ID, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(root, sample.File))
			if err != nil {
				t.Fatalf("read sample %s: %v", sample.File, err)
			}
			if sample.Kind == "response" {
				checkResponseSample(t, sample, raw)
				return
			}
			if sample.Kind != "request" {
				t.Fatalf("unknown sample kind %q", sample.Kind)
			}
			checkRequestSample(t, sample, raw)
		})
	}
}

func checkResponseSample(t *testing.T, sample sampleEntry, raw []byte) {
	t.Helper()
	if got := sample.Headers["cache-control"]; got != "no-store" {
		t.Fatalf("cache-control = %q, want no-store", got)
	}
	switch sample.Schema {
	case "TenantConfigResponse":
		resp, err := DecodeTenantConfigResponse(raw)
		if err != nil {
			t.Fatalf("decode T response: %v", err)
		}
		if err := ValidateTenantConfigResponse(resp); err != nil {
			t.Fatalf("validate T response: %v", err)
		}
		if etag := sample.Headers["etag"]; etag != "" && etag != TenantETag(resp.Rev) {
			t.Fatalf("T etag = %q, want %q", etag, TenantETag(resp.Rev))
		}
		reencoded, err := json.Marshal(resp)
		if err != nil {
			t.Fatalf("re-encode T response: %v", err)
		}
		roundtripped, err := DecodeTenantConfigResponse(reencoded)
		if err != nil {
			t.Fatalf("re-decode T response: %v", err)
		}
		if !reflect.DeepEqual(resp, roundtripped) {
			t.Fatalf("T response roundtrip changed value:\nbefore=%+v\nafter=%+v", resp, roundtripped)
		}
	case "WorkspaceConfigResponse":
		resp, err := DecodeWorkspaceConfigResponse(raw)
		if err != nil {
			t.Fatalf("decode W response: %v", err)
		}
		if err := ValidateWorkspaceConfigResponse(resp); err != nil {
			t.Fatalf("validate W response: %v", err)
		}
		if etag := sample.Headers["etag"]; etag != "" && etag != WorkspaceETag(resp.Rev, resp.ChoiceRev) {
			t.Fatalf("W etag = %q, want %q", etag, WorkspaceETag(resp.Rev, resp.ChoiceRev))
		}
		reencoded, err := json.Marshal(resp)
		if err != nil {
			t.Fatalf("re-encode W response: %v", err)
		}
		roundtripped, err := DecodeWorkspaceConfigResponse(reencoded)
		if err != nil {
			t.Fatalf("re-decode W response: %v", err)
		}
		if !reflect.DeepEqual(resp, roundtripped) {
			t.Fatalf("W response roundtrip changed value:\nbefore=%+v\nafter=%+v", resp, roundtripped)
		}
	case "TestResponse":
		resp, err := DecodeTestResponse(raw)
		if err != nil {
			t.Fatalf("decode test response: %v", err)
		}
		if err := ValidateTestResponse(resp); err != nil {
			t.Fatalf("validate test response: %v", err)
		}
	case "ErrorResponse":
		resp, err := DecodeErrorResponse(raw)
		if err != nil {
			t.Fatalf("decode error response: %v", err)
		}
		if err := ValidateErrorResponse(resp); err != nil {
			t.Fatalf("validate error response: %v", err)
		}
		if sample.StatusByCode {
			if got := ErrorStatus(resp.Code); got < 400 {
				t.Fatalf("error status for %s = %d", resp.Code, got)
			}
		}
		if sample.Expect != nil {
			if string(resp.Code) != sample.Expect.Code {
				t.Fatalf("error code = %q, want %q", resp.Code, sample.Expect.Code)
			}
			assertNullableString(t, "reason", reasonString(resp.Reason), sample.Expect.Reason)
			field := ""
			if resp.Field != "" {
				field = resp.Field
			}
			assertNullableString(t, "field", fieldOrNil(field), sample.Expect.Field)
		}
	default:
		t.Fatalf("unknown response schema %q", sample.Schema)
	}
}

func reasonString(reason *Reason) *string {
	if reason == nil {
		return nil
	}
	s := string(*reason)
	return &s
}

func fieldOrNil(field string) *string {
	if field == "" {
		return nil
	}
	return &field
}

func assertNullableString(t *testing.T, name string, got, want *string) {
	t.Helper()
	switch {
	case want == nil && got != nil:
		t.Fatalf("%s = %q, want null/omitted", name, *got)
	case want != nil && got == nil:
		t.Fatalf("%s = null/omitted, want %q", name, *want)
	case want != nil && got != nil && *want != *got:
		t.Fatalf("%s = %q, want %q", name, *got, *want)
	}
}

func checkRequestSample(t *testing.T, sample sampleEntry, raw []byte) {
	t.Helper()
	var contractErr *ContractError
	switch sample.Schema {
	case "PutTenantRequest":
		_, contractErr = ParsePutTenantRequest(raw, sample.StateEnabled)
	case "PutStateRequest":
		_, contractErr = ParsePutStateRequest(raw)
	case "PutSecretRequest":
		_, contractErr = ParsePutSecretRequest(raw)
	case "PutChoicesRequest":
		_, contractErr = ParsePutChoicesRequest(raw)
	case "TestRequest":
		_, contractErr = ParseTestRequest(raw)
	default:
		t.Fatalf("unknown request schema %q", sample.Schema)
	}
	if sample.Expect == nil {
		if contractErr != nil {
			t.Fatalf("positive sample rejected: %s (field=%q)", contractErr.Message, contractErr.Field)
		}
		return
	}
	if contractErr == nil {
		t.Fatal("negative sample accepted, want rejection")
	}
	if got := contractErr.Status(); got != sample.Expect.Status {
		t.Fatalf("status = %d, want %d (%v)", got, sample.Expect.Status, contractErr)
	}
	if string(contractErr.Code) != sample.Expect.Code {
		t.Fatalf("code = %q, want %q", contractErr.Code, sample.Expect.Code)
	}
	assertNullableString(t, "reason", reasonString(contractErr.Reason), sample.Expect.Reason)
	assertNullableString(t, "field", fieldOrNil(contractErr.Field), sample.Expect.Field)
}

func TestManifestListsEverySampleFile(t *testing.T) {
	manifest := loadManifest(t)
	root := filepath.Join("testdata", "contracts", "v1")
	listed := map[string]bool{}
	for _, sample := range manifest.Samples {
		if listed[sample.File] {
			t.Errorf("sample file %s is listed more than once", sample.File)
		}
		listed[sample.File] = true
	}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Base(path) == "manifest.json" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !listed[rel] {
			t.Errorf("sample file %s is not listed in manifest.json", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk samples: %v", err)
	}
}

func TestUnconfiguredConstructorsMatchSamples(t *testing.T) {
	manifest := loadManifest(t)
	files := map[string]string{}
	for _, sample := range manifest.Samples {
		files[sample.ID] = sample.File
	}
	root := filepath.Join("testdata", "contracts", "v1")
	for id, want := range map[string]any{
		"tenant_get_unconfigured":    UnconfiguredTenantResponse(),
		"workspace_get_unconfigured": UnconfiguredWorkspaceResponse(),
	} {
		raw, err := os.ReadFile(filepath.Join(root, files[id]))
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		switch v := want.(type) {
		case TenantConfigResponse:
			resp, err := DecodeTenantConfigResponse(raw)
			if err != nil {
				t.Fatalf("%s: decode: %v", id, err)
			}
			if !reflect.DeepEqual(resp, v) {
				t.Fatalf("%s sample differs from UnconfiguredTenantResponse:\nsample=%+v\nvalue=%+v", id, resp, v)
			}
		case WorkspaceConfigResponse:
			resp, err := DecodeWorkspaceConfigResponse(raw)
			if err != nil {
				t.Fatalf("%s: decode: %v", id, err)
			}
			if !reflect.DeepEqual(resp, v) {
				t.Fatalf("%s sample differs from UnconfiguredWorkspaceResponse:\nsample=%+v\nvalue=%+v", id, resp, v)
			}
		}
	}
}

func validPutTenantRequest() PutTenantRequest {
	return PutTenantRequest{
		BaseURL:      "https://models.example.com/v1",
		Environment:  "production",
		EgressPermit: true,
		Limits: Limits{
			MaxConcurrency:       8,
			MaxRequestsPerMinute: 120,
			MaxCostPerCallMicros: 50000,
		},
		DefaultProfiles: map[string]string{"epic": "p1", "story": "p1", "issue": "p2"},
		Profiles: []Profile{
			{
				ID: "p1", Label: "Epic", Model: "model-a", Steps: []string{"epic", "story"},
				Enabled: true, MaxInputBytes: 200000, MaxOutputTokens: 4096, MaxCostPerCallMicros: 20000,
			},
			{
				ID: "p2", Label: "Issue", Model: "model-b", Steps: []string{"issue"},
				Enabled: true, MaxInputBytes: 100000, MaxOutputTokens: 2048, MaxCostPerCallMicros: 10000,
			},
		},
	}
}

func TestProfileCountBoundary(t *testing.T) {
	req := validPutTenantRequest()
	req.DefaultProfiles = map[string]string{}
	req.Profiles = make([]Profile, 100)
	for i := range req.Profiles {
		req.Profiles[i] = Profile{
			ID: "p" + string(rune('a'+i%26)) + string(rune('0'+i/26)), Label: "Profile", Model: "model-a",
			Steps: []string{"epic"}, Enabled: false,
			MaxInputBytes: 1000, MaxOutputTokens: 100, MaxCostPerCallMicros: 100,
		}
	}
	if err := ValidatePutTenant(req, false); err != nil {
		t.Fatalf("100 profiles rejected: %v", err)
	}
	req.Profiles = append(req.Profiles, req.Profiles[0])
	err := ValidatePutTenant(req, false)
	if err == nil || err.Code != CodeInvalidProfile || err.Field != "profiles" {
		t.Fatalf("101 profiles error = %+v, want INVALID_PROFILE profiles", err)
	}
}

func TestProfileByteLengthsAndIDBoundary(t *testing.T) {
	req := validPutTenantRequest()
	req.DefaultProfiles = map[string]string{}
	req.Profiles[0].Enabled = false
	req.Profiles[0].ID = strings.Repeat("a", 128)
	if err := ValidatePutTenant(req, false); err != nil {
		t.Fatalf("128-byte profile id rejected: %v", err)
	}
	req.Profiles[0].ID = strings.Repeat("a", 129)
	if err := ValidatePutTenant(req, false); err == nil || err.Code != CodeInvalidProfile {
		t.Fatalf("129-byte profile id error = %+v, want INVALID_PROFILE", err)
	}
	req = validPutTenantRequest()
	req.DefaultProfiles = map[string]string{}
	req.Profiles[0].Label = strings.Repeat("é", 65) // 130 bytes in UTF-8
	if err := ValidatePutTenant(req, false); err == nil || err.Code != CodeInvalidProfile {
		t.Fatalf("130-byte label error = %+v, want INVALID_PROFILE", err)
	}
	req.Profiles[0].Label = strings.Repeat("é", 64) // 128 bytes
	if err := ValidatePutTenant(req, false); err != nil {
		t.Fatalf("128-byte label rejected: %v", err)
	}
}

func TestBaseURLSafety(t *testing.T) {
	ok := []string{
		"https://models.example.com/v1",
		"https://models.example.com:8443/v1",
		"https://8.8.8.8/v1",
	}
	for _, raw := range ok {
		if err := validateBaseURL(raw); err != nil {
			t.Errorf("validateBaseURL(%q) = %v, want nil", raw, err)
		}
	}
	bad := []string{
		"",
		"http://models.example.com/v1",
		"https://user:pass@models.example.com/v1",
		"https://models.example.com/v1?x=1",
		"https://models.example.com/v1#frag",
		"https://models.example.com/v1%2f..",
		"https://localhost/v1",
		"https://foo.localhost/v1",
		"https://metadata.google.internal/",
		"https://127.0.0.1/v1",
		"https://10.0.0.1/v1",
		"https://172.16.0.1/v1",
		"https://192.168.1.1/v1",
		"https://169.254.169.254/latest",
		"https://100.64.0.1/v1",
		"https://[::1]/v1",
		"https://[fc00::1]/v1",
		"https://[fe80::1]/v1",
		"https://[::ffff:127.0.0.1]/v1",
		"https://models.example.com:99999/v1",
		"ftp://models.example.com/v1",
	}
	for _, raw := range bad {
		err := validateBaseURL(raw)
		if err == nil || err.Code != CodeUnsafeEndpoint || err.Field != "base_url" {
			t.Errorf("validateBaseURL(%q) = %+v, want UNSAFE_ENDPOINT base_url", raw, err)
		}
	}
}

func TestChoiceTargetsAndInvalidSteps(t *testing.T) {
	profiles := []Profile{
		{ID: "p1", Steps: []string{"epic", "story"}, Enabled: true},
		{ID: "p2", Steps: []string{"issue"}, Enabled: true},
		{ID: "p3", Steps: []string{"epic"}, Enabled: false},
	}
	if err := ValidateChoiceTargets(map[string]string{"epic": "p1", "issue": "p2"}, profiles); err != nil {
		t.Fatalf("valid choices rejected: %v", err)
	}
	if err := ValidateChoiceTargets(map[string]string{}, profiles); err != nil {
		t.Fatalf("empty choices rejected: %v", err)
	}
	for name, choices := range map[string]map[string]string{
		"wrong step": {"epic": "p2"},
		"disabled":   {"epic": "p3"},
		"missing":    {"story": "p9"},
	} {
		err := ValidateChoiceTargets(choices, profiles)
		if err == nil || err.Code != CodeInvalidProfile || err.Field != "choices" {
			t.Errorf("%s error = %+v, want INVALID_PROFILE choices", name, err)
		}
	}
	disabledProjection := []Profile{profiles[0], profiles[1]}
	invalid := InvalidSteps(map[string]string{"story": "p3", "epic": "p3", "issue": "p2"}, disabledProjection)
	if !reflect.DeepEqual(invalid, []string{"epic", "story"}) {
		t.Fatalf("invalid steps = %v, want [epic story] in canonical order", invalid)
	}
}

func TestWorkspaceResponseInvalidStepsConsistency(t *testing.T) {
	manifest := loadManifest(t)
	root := filepath.Join("testdata", "contracts", "v1")
	var file string
	for _, sample := range manifest.Samples {
		if sample.ID == "workspace_get_invalid_choice" {
			file = sample.File
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := DecodeWorkspaceConfigResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	resp.InvalidSteps = []string{}
	if err := ValidateWorkspaceConfigResponse(resp); err == nil {
		t.Fatal("response with missing invalid_steps was accepted")
	}
}

func TestErrorCodeAndReasonEnums(t *testing.T) {
	wantStatus := map[ErrorCode]int{
		CodeInvalidBody: 400, CodeUnauthenticated: 401, CodeForbidden: 403, CodeNotFound: 404,
		CodePreconditionRequired: 428, CodeRevConflict: 412, CodeKeyReused: 409,
		CodeInProgress: 409, CodeUnavailable: 409, CodeInvalidConfig: 422,
		CodeInvalidProfile: 422, CodeUnsafeEndpoint: 422, CodeRateLimited: 429,
		CodeProviderFailed: 502, CodeDependencyUnavailable: 503, CodeTimeout: 504,
	}
	for code, status := range wantStatus {
		if !IsKnownErrorCode(code) || ErrorStatus(code) != status {
			t.Errorf("status(%s) = %d, want %d", code, ErrorStatus(code), status)
		}
	}
	if IsKnownErrorCode("NOPE") || ErrorStatus("NOPE") != 0 {
		t.Fatal("unknown error code reported valid")
	}
	for _, reason := range []Reason{
		ReasonMissing, ReasonDisabled, ReasonInvalid, ReasonNoSecret, ReasonPolicyDenied,
		ReasonStale, ReasonNoBinding, ReasonLimit, ReasonUpstream,
	} {
		if !IsKnownReason(reason) {
			t.Errorf("known reason %q rejected", reason)
		}
	}
	if IsKnownReason("NOPE") {
		t.Fatal("unknown reason reported valid")
	}
	if len(ErrorFields) != 10 {
		t.Fatalf("error field whitelist has %d entries, want 10", len(ErrorFields))
	}
}

func TestETagHelpers(t *testing.T) {
	if got := TenantETag(0); got != `"0"` {
		t.Fatalf("TenantETag(0) = %q", got)
	}
	if got := WorkspaceETag(7, 3); got != `"7-3"` {
		t.Fatalf("WorkspaceETag(7,3) = %q", got)
	}
}

func TestContractErrorToResponse(t *testing.T) {
	ce := *invalidBody("limits", "bad limits")
	resp := ce.ToResponse("req-1")
	if resp.Code != CodeInvalidBody || resp.Field != "limits" || resp.RequestID != "req-1" ||
		resp.Reason == nil || *resp.Reason != ReasonInvalid {
		t.Fatalf("ToResponse = %+v", resp)
	}
	if ce.Status() != 400 || ce.Error() != "bad limits" {
		t.Fatalf("Status/Error = %d/%q", ce.Status(), ce.Error())
	}
	var nilErr *ContractError
	if nilErr.Error() != "" || nilErr.Status() != 0 {
		t.Fatal("nil ContractError methods should be zero")
	}
	if got := nilErr.ToResponse("req-2"); got.RequestID != "req-2" {
		t.Fatalf("nil ToResponse = %+v", got)
	}
}
