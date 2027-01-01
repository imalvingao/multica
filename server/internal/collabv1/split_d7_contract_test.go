package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSplitD7ContractSamples(t *testing.T) {
	t.Run("external options with three profiles and defaults", func(t *testing.T) {
		raw := readSplitSample(t, "options_response_external_profiles.json")
		var options SplitOptionsResponse
		if err := DecodeStrict(raw, &options); err != nil {
			t.Fatalf("decode external options sample: %+v", err)
		}
		if options.Executor != SplitExecutorExternal || options.Generation != 3 || options.PolicyRev != 4 {
			t.Fatalf("external options mode = %s/%d policy=%d", options.Executor, options.Generation, options.PolicyRev)
		}
		if len(options.Steps) != 3 {
			t.Fatalf("steps = %+v", options.Steps)
		}
		defaults := []string{"p1", "p2", "p3"}
		kinds := []string{SplitKindEpic, SplitKindStory, SplitKindIssue}
		for i, step := range options.Steps {
			if step.Kind != kinds[i] {
				t.Fatalf("step[%d].kind = %q", i, step.Kind)
			}
			if step.DefaultProfileID == nil || *step.DefaultProfileID != defaults[i] {
				t.Fatalf("step[%d].default_profile_id = %v, want %s", i, step.DefaultProfileID, defaults[i])
			}
			if len(step.Profiles) != 3 {
				t.Fatalf("step[%d].profiles = %+v", i, step.Profiles)
			}
			if !step.ManualAllowed || !step.AgentAvailable || step.Blocker != nil {
				t.Fatalf("step[%d] availability = %+v", i, step)
			}
			for j, profile := range step.Profiles {
				if profile.ID != defaults[j] || profile.Label == "" || profile.Model == "" ||
					profile.TemplateVersion < 1 || !validUUID(profile.AgentID) {
					t.Fatalf("step[%d].profiles[%d] = %+v", i, j, profile)
				}
			}
		}
		for _, forbidden := range []string{"base_url", "secret", "template_body", "endpoint", "api_key"} {
			if bytes.Contains(raw, []byte(forbidden)) {
				t.Errorf("external options sample leaks %q", forbidden)
			}
		}
	})

	t.Run("external options unavailable keeps manual fallback", func(t *testing.T) {
		raw := readSplitSample(t, "options_response_external_unavailable.json")
		var options SplitOptionsResponse
		if err := DecodeStrict(raw, &options); err != nil {
			t.Fatalf("decode external unavailable sample: %+v", err)
		}
		if options.Executor != SplitExecutorExternal || len(options.Steps) != 3 {
			t.Fatalf("unavailable options = %+v", options)
		}
		blocked := options.Steps[2]
		if blocked.DefaultProfileID != nil || blocked.Profiles == nil || len(blocked.Profiles) != 0 {
			t.Fatalf("blocked step profiles = %+v", blocked)
		}
		if blocked.Blocker == nil || blocked.Blocker.Code != "NO_ELIGIBLE_PROFILE" || blocked.Blocker.Field != "steps[2].profiles" {
			t.Fatalf("blocked step blocker = %+v", blocked.Blocker)
		}
		if !blocked.ManualAllowed || blocked.AgentAvailable {
			t.Fatalf("blocked step fallback = %+v", blocked)
		}
	})

	t.Run("external create and manual create requests validate", func(t *testing.T) {
		var external SplitBatchCreateRequest
		if err := DecodeStrict(readSplitSample(t, "batch_create_external_request.json"), &external); err != nil {
			t.Fatalf("decode external create request: %+v", err)
		}
		if err := external.Validate(); err != nil {
			t.Fatalf("external create request invalid: %+v", err)
		}
		if external.Executor != SplitExecutorExternal || external.Generation != 3 || len(external.Steps) != 3 {
			t.Fatalf("external create request = %+v", external)
		}
		for i, want := range []string{"p1", "p2", "p3"} {
			step := external.Steps[i]
			if step.ProfileID == nil || *step.ProfileID != want || step.AgentID == nil || step.SplitManual() {
				t.Fatalf("external step[%d] = %+v", i, step)
			}
		}

		var manual SplitBatchCreateRequest
		if err := DecodeStrict(readSplitSample(t, "batch_create_external_manual_request.json"), &manual); err != nil {
			t.Fatalf("decode external manual request: %+v", err)
		}
		if err := manual.Validate(); err != nil {
			t.Fatalf("external manual request invalid: %+v", err)
		}
		if manual.Executor != SplitExecutorExternal || manual.Generation != 3 || len(manual.Steps) != 2 {
			t.Fatalf("external manual request = %+v", manual)
		}
		for i, step := range manual.Steps {
			if !step.SplitManual() {
				t.Fatalf("external manual step[%d] = %+v", i, step)
			}
		}
	})

	t.Run("generate binding request and external responses", func(t *testing.T) {
		var generate SplitGenerateRequest
		if err := DecodeStrict(readSplitSample(t, "batch_generate_binding_request.json"), &generate); err != nil {
			t.Fatalf("decode generate binding request: %+v", err)
		}
		if generate.Binding == nil {
			t.Fatal("generate binding request missing binding")
		}
		if err := generate.Binding.Validate(); err != nil {
			t.Fatalf("generate binding invalid: %+v", err)
		}
		if generate.Step != SplitKindStory || generate.RetryOf == nil || *generate.RetryOf != 1 ||
			generate.Binding.ProfileID != "p2" || generate.Binding.Generation != 4 {
			t.Fatalf("generate binding request = %+v binding=%+v", generate, generate.Binding)
		}

		for _, tc := range []struct {
			file       string
			rev        int64
			generation int64
			attempts   int
		}{
			{"batch_response_external.json", 1, 3, 1},
			{"batch_generate_response_external.json", 3, 4, 3},
		} {
			var batch SplitBatch
			if err := DecodeStrict(readSplitSample(t, tc.file), &batch); err != nil {
				t.Fatalf("decode %s: %+v", tc.file, err)
			}
			if batch.Executor != SplitExecutorExternal || batch.Generation != tc.generation ||
				batch.Rev != tc.rev || batch.Status != SplitBatchStatusGenerating || len(batch.Attempts) != tc.attempts {
				t.Fatalf("%s batch = %+v", tc.file, batch)
			}
			for i, step := range batch.Steps {
				if step.ProfileID == nil || step.AgentID == nil || step.Generation < 1 ||
					step.Model == "" || step.TemplateDigest == "" || step.PolicyRev < 1 {
					t.Fatalf("%s step[%d] snapshot incomplete: %+v", tc.file, i, step)
				}
			}
			seenCall := map[string]bool{}
			for _, attempt := range batch.Attempts {
				if attempt.CallID == nil || !validUUID(*attempt.CallID) || seenCall[*attempt.CallID] {
					t.Fatalf("%s attempt call_id = %v", tc.file, attempt.CallID)
				}
				seenCall[*attempt.CallID] = true
				if attempt.RunID != nil {
					t.Fatalf("%s attempt run_id = %v, want null for external", tc.file, *attempt.RunID)
				}
			}
		}
	})

	t.Run("legacy samples keep local semantics", func(t *testing.T) {
		var localReq SplitBatchCreateRequest
		if err := DecodeStrict(readSplitSample(t, "batch_create_request.json"), &localReq); err != nil {
			t.Fatalf("decode legacy create request: %+v", err)
		}
		if localReq.Executor != "" || localReq.Generation != 0 {
			t.Fatalf("legacy request executor/generation = %q/%d, want omitted/0", localReq.Executor, localReq.Generation)
		}
		if err := localReq.Validate(); err != nil {
			t.Fatalf("legacy create request invalid: %+v", err)
		}
		var localBatch SplitBatch
		if err := DecodeStrict(readSplitSample(t, "batch_response.json"), &localBatch); err != nil {
			t.Fatalf("decode legacy batch: %+v", err)
		}
		if localBatch.Executor != "" || localBatch.Generation != 0 {
			t.Fatalf("legacy batch executor/generation = %q/%d", localBatch.Executor, localBatch.Generation)
		}
		for _, attempt := range localBatch.Attempts {
			if attempt.CallID != nil {
				t.Fatalf("legacy local attempt has call_id %q", *attempt.CallID)
			}
		}
		var localOptions SplitOptionsResponse
		if err := DecodeStrict(readSplitSample(t, "options_response.json"), &localOptions); err != nil {
			t.Fatalf("decode legacy options: %+v", err)
		}
		if localOptions.Executor != "" || localOptions.Generation != 0 {
			t.Fatalf("legacy options executor/generation = %q/%d", localOptions.Executor, localOptions.Generation)
		}
	})
}

func TestSplitD7RequestValidation(t *testing.T) {
	agentA := "30000000-0000-4000-8000-000000000001"
	agentB := "30000000-0000-4000-8000-000000000002"
	profileP1 := "p1"
	profileP2 := "p2"
	source := SplitSource{Kind: SplitSourceRequirement, ID: "20000000-0000-4000-8000-000000000001", Rev: 5}
	base := SplitBatchCreateRequest{
		Source:       source,
		SnapshotHash: "hash",
		Steps:        []SplitStep{{Kind: SplitKindEpic, AgentID: &agentA}, {Kind: SplitKindStory, AgentID: &agentB}},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("legacy local request rejected: %+v", err)
	}

	cases := []struct {
		name   string
		req    SplitBatchCreateRequest
		status int
		code   string
		field  string
	}{
		{
			name: "unknown executor",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Executor: "remote",
				Steps: []SplitStep{{Kind: SplitKindEpic}}},
			status: 400, code: CodeInvalidField, field: "executor",
		},
		{
			name: "local generation rejected",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Generation: 2,
				Steps: []SplitStep{{Kind: SplitKindEpic}}},
			status: 400, code: CodeInvalidField, field: "generation",
		},
		{
			name: "external missing generation",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Executor: SplitExecutorExternal,
				Steps: []SplitStep{{Kind: SplitKindEpic, ProfileID: &profileP1, AgentID: &agentA}}},
			status: 400, code: CodeInvalidField, field: "generation",
		},
		{
			name: "local profile rejected",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash",
				Steps: []SplitStep{{Kind: SplitKindEpic, ProfileID: &profileP1, AgentID: &agentA}}},
			status: 400, code: CodeInvalidField, field: "steps[0].profile_id",
		},
		{
			name: "external old agent-only rejected",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Executor: SplitExecutorExternal, Generation: 3,
				Steps: []SplitStep{{Kind: SplitKindEpic, AgentID: &agentA}}},
			status: 409, code: "REV_CONFLICT", field: "steps[0].profile_id",
		},
		{
			name: "client snapshot rejected",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Executor: SplitExecutorExternal, Generation: 3,
				Steps: []SplitStep{{Kind: SplitKindEpic, ProfileID: &profileP1, AgentID: &agentA, Generation: 3, Model: "m"}}},
			status: 400, code: CodeInvalidField, field: "steps[0].profile_id",
		},
		{
			name: "external sub_issue rejected",
			req: SplitBatchCreateRequest{Source: SplitSource{Kind: SplitSourceStory, ID: source.ID, Rev: 5},
				SnapshotHash: "hash", Executor: SplitExecutorExternal, Generation: 3,
				Steps: []SplitStep{{Kind: SplitKindSubIssue}}},
			status: 400, code: CodeInvalidField, field: "steps[0].kind",
		},
		{
			name: "external manual accepted",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Executor: SplitExecutorExternal, Generation: 3,
				Steps: []SplitStep{{Kind: SplitKindEpic}, {Kind: SplitKindStory}}},
			status: 0,
		},
		{
			name: "external profile without agent accepted for server resolution",
			req: SplitBatchCreateRequest{Source: source, SnapshotHash: "hash", Executor: SplitExecutorExternal, Generation: 3,
				Steps: []SplitStep{{Kind: SplitKindEpic, ProfileID: &profileP1}}},
			status: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.req.Validate()
			if tc.status == 0 {
				if err != nil {
					t.Fatalf("request rejected: %+v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("invalid request accepted")
			}
			if err.Status != tc.status || err.Code != tc.code || err.Field != tc.field {
				t.Fatalf("error = %d/%s/%s, want %d/%s/%s", err.Status, err.Code, err.Field, tc.status, tc.code, tc.field)
			}
		})
	}

	// Generate binding shape errors are plain 400s.
	goodBinding := SplitGenerateBinding{ProfileID: profileP2, AgentID: agentB, Generation: 2}
	if err := goodBinding.Validate(); err != nil {
		t.Fatalf("valid binding rejected: %+v", err)
	}
	for _, tc := range []struct {
		name  string
		bind  SplitGenerateBinding
		field string
	}{
		{"blank profile", SplitGenerateBinding{ProfileID: " ", AgentID: agentB, Generation: 2}, "binding.profile_id"},
		{"bad agent", SplitGenerateBinding{ProfileID: profileP2, AgentID: "A", Generation: 2}, "binding.agent_id"},
		{"zero generation", SplitGenerateBinding{ProfileID: profileP2, AgentID: agentB, Generation: 0}, "binding.generation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.bind.Validate()
			if err == nil || err.Status != http.StatusBadRequest || err.Field != tc.field {
				t.Fatalf("binding error = %+v, want 400 %s", err, tc.field)
			}
		})
	}

	// Profile snapshot fields require profile_id on the contract step.
	step := SplitStep{Kind: SplitKindEpic, Generation: 2}
	if err := step.Validate("steps[0]"); err == nil || err.Field != "steps[0].profile_id" {
		t.Fatalf("snapshot without profile error = %+v", err)
	}
	step.ProfileID = &profileP1
	if err := step.Validate("steps[0]"); err != nil {
		t.Fatalf("profile snapshot step rejected: %+v", err)
	}
}

// splitFakeExternalDeps is a deterministic contract-level stand-in for the
// external configuration, options and binding ports implemented by A-S.
type splitFakeExternalDeps struct {
	cfg        SplitExternalConfig
	cfgErr     *Error
	options    []SplitOptionStep
	optionsErr *Error
	resolveErr *Error
	resolved   []SplitExternalBindingRequest
}

func splitFakeProfile(step, id, label, model string, templateVersion int64, agentID string) SplitProfileOption {
	return SplitProfileOption{ID: id, Label: label, Model: model, TemplateVersion: templateVersion, AgentID: agentID}
}

func (f *splitFakeExternalDeps) LoadSplitExternalConfig(context.Context, string, string) (SplitExternalConfig, *Error) {
	if f.cfgErr != nil {
		return SplitExternalConfig{}, f.cfgErr
	}
	return f.cfg, nil
}

func (f *splitFakeExternalDeps) ResolveSplitExternalOptions(context.Context, Identity, *SplitResolvedSource, SplitWorkspaceConfig, SplitExternalConfig) (SplitExternalOptions, *Error) {
	if f.optionsErr != nil {
		return SplitExternalOptions{}, f.optionsErr
	}
	return SplitExternalOptions{Steps: f.options}, nil
}

func (f *splitFakeExternalDeps) ResolveSplitBinding(_ context.Context, _ Identity, _ *SplitResolvedSource, req SplitExternalBindingRequest) (SplitExternalBindingResolution, *Error) {
	f.resolved = append(f.resolved, req)
	if f.resolveErr != nil {
		return SplitExternalBindingResolution{}, f.resolveErr
	}
	profiles := map[string]struct {
		profileID string
		agentID   string
		model     string
		digest    string
	}{
		"p1": {"p1", "30000000-0000-4000-8000-000000000001", "model-epic", "digest-epic-2"},
		"p2": {"p2", "30000000-0000-4000-8000-000000000002", "model-story", "digest-story-3"},
		"p3": {"p3", "30000000-0000-4000-8000-000000000003", "model-issue", "digest-issue-2"},
	}
	p, ok := profiles[req.ProfileID]
	if !ok || (req.AgentID != "" && req.AgentID != p.agentID) {
		return SplitExternalBindingResolution{}, newError(http.StatusForbidden, CodeRoleForbidden, "profile binding is not allowed", "binding")
	}
	return SplitExternalBindingResolution{
		ProfileID:      p.profileID,
		AgentID:        p.agentID,
		Generation:     req.Generation,
		Model:          p.model,
		TemplateDigest: p.digest,
		PolicyRev:      f.cfg.PolicyRev,
	}, nil
}

func newSplitFakeExternalReady(cfg SplitExternalConfig) *splitFakeExternalDeps {
	fake := &splitFakeExternalDeps{cfg: cfg}
	profiles := []SplitProfileOption{
		splitFakeProfile(SplitKindEpic, "p1", "Epic drafting", "model-epic", 2, "30000000-0000-4000-8000-000000000001"),
		splitFakeProfile(SplitKindStory, "p2", "Story drafting", "model-story", 3, "30000000-0000-4000-8000-000000000002"),
		splitFakeProfile(SplitKindIssue, "p3", "Issue drafting", "model-issue", 2, "30000000-0000-4000-8000-000000000003"),
	}
	defaults := []string{"p1", "p2", "p3"}
	agents := []string{
		"30000000-0000-4000-8000-000000000001",
		"30000000-0000-4000-8000-000000000002",
		"30000000-0000-4000-8000-000000000003",
	}
	for i, kind := range []string{SplitKindEpic, SplitKindStory, SplitKindIssue} {
		defaultProfile := defaults[i]
		defaultAgent := agents[i]
		fake.options = append(fake.options, SplitOptionStep{
			Kind:             kind,
			DefaultAgentID:   &defaultAgent,
			DefaultProfileID: &defaultProfile,
			ManualAllowed:    true,
			AgentAvailable:   true,
			Profiles:         append([]SplitProfileOption{}, profiles...),
		})
	}
	return fake
}

func newSplitD7ExternalEnv(t *testing.T, cfg SplitExternalConfig) (*splitBatchTestEnv, *splitFakeExternalDeps) {
	t.Helper()
	fake := newSplitFakeExternalReady(cfg)
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.ExternalConfig = fake
		deps.ExternalOptions = fake
		deps.ExternalBindings = fake
	})
	return env, fake
}

func newSplitD7ExternalSchedulerEnv(t *testing.T, cfg SplitExternalConfig) (*splitSchedulerEnv, *splitFakeExternalDeps) {
	t.Helper()
	fake := newSplitFakeExternalReady(cfg)
	env := newSplitSchedulerEnv(t, func(deps *SplitDeps) {
		deps.ExternalConfig = fake
		deps.ExternalOptions = fake
		deps.ExternalBindings = fake
	})
	return env, fake
}

func splitStepJSON(kind string, profileID, agentID string) map[string]any {
	step := map[string]any{"kind": kind}
	if profileID != "" {
		step["profile_id"] = profileID
	}
	if agentID != "" {
		step["agent_id"] = agentID
	}
	return step
}

func splitPostExternalBatch(t *testing.T, env *splitBatchTestEnv, req RequirementRecord, snapshot, executor string, generation int64, steps []map[string]any) (*httptest.ResponseRecorder, SplitBatch) {
	t.Helper()
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    snapshot,
		"steps":            steps,
		"include_children": false,
	}
	if executor != "" {
		body["executor"] = executor
		body["generation"] = generation
	}
	rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	if rec.Code >= 400 {
		return rec, SplitBatch{}
	}
	return rec, splitDecodeBatch(t, rec, rec.Code)
}

func splitUpdateStoredBatch(t *testing.T, env *splitBatchTestEnv, batchID string, mutate func(*SplitBatchRecord)) SplitBatchRecord {
	t.Helper()
	rec, rerr := env.store.GetBatch(env.ctx, env.tenantA, batchID)
	if rerr != nil {
		t.Fatalf("get batch %s: %+v", batchID, rerr)
	}
	mutate(&rec)
	rec.Rev++
	if err := env.store.RunSplitTx(env.ctx, rec.Scope, nil, func(ctx context.Context, tx SplitTx) *Error {
		return tx.UpdateBatch(ctx, rec)
	}); err != nil {
		t.Fatalf("update batch %s: %+v", batchID, err)
	}
	updated, rerr := env.store.GetBatch(env.ctx, env.tenantA, batchID)
	if rerr != nil {
		t.Fatalf("reread batch %s: %+v", batchID, rerr)
	}
	return updated
}

func TestSplitD7ExternalOptionsCreateGenerateAndRefresh(t *testing.T) {
	env, fake := newSplitD7ExternalEnv(t, SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4})
	req, _ := env.eligibleRequirement("External executor requirement", nil)

	// Options expose executor/generation, three distinct profiles, defaults and
	// preserve manual fallback without exposing local runtime capability needs.
	rec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(env.memberA), "", nil)
	options := splitDecodeOptionsData(t, rec)
	if options.Executor != SplitExecutorExternal || options.Generation != 3 {
		t.Fatalf("options executor/generation = %s/%d", options.Executor, options.Generation)
	}
	if len(options.Steps) != 3 {
		t.Fatalf("options steps = %+v", options.Steps)
	}
	for i, step := range options.Steps {
		if step.DefaultProfileID == nil || *step.DefaultProfileID != []string{"p1", "p2", "p3"}[i] {
			t.Fatalf("options step[%d] default_profile_id = %v", i, step.DefaultProfileID)
		}
		if len(step.Profiles) != 3 || !step.ManualAllowed {
			t.Fatalf("options step[%d] profiles=%+v manual=%v", i, step.Profiles, step.ManualAllowed)
		}
	}

	// Old agent-only request is rejected in external mode with a refresh hint.
	oldRec, _ := splitPostExternalBatch(t, env, req, options.SnapshotHash, "", 0, []map[string]any{
		splitStepJSON(SplitKindEpic, "", "30000000-0000-4000-8000-000000000001"),
		splitStepJSON(SplitKindStory, "", "30000000-0000-4000-8000-000000000002"),
	})
	if oldRec.Code != http.StatusConflict {
		t.Fatalf("old agent-only request status = %d body=%s, want 409", oldRec.Code, oldRec.Body.String())
	}
	if body := oldRec.Body.String(); !strings.Contains(body, "REV_CONFLICT") || !strings.Contains(body, "refresh split options") {
		t.Fatalf("old agent-only error = %s", body)
	}

	// Explicit distinct profiles create an external generating batch. The
	// second step omits agent_id and is resolved server-side from the binding.
	createRec, batch := splitPostExternalBatch(t, env, req, options.SnapshotHash, SplitExecutorExternal, 3, []map[string]any{
		splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001"),
		splitStepJSON(SplitKindStory, "p2", ""),
		splitStepJSON(SplitKindIssue, "p3", "30000000-0000-4000-8000-000000000003"),
	})
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("external create status = %d body=%s, want 202", createRec.Code, createRec.Body.String())
	}
	if batch.Executor != SplitExecutorExternal || batch.Generation != 3 || batch.Status != SplitBatchStatusGenerating {
		t.Fatalf("external create batch = %+v", batch)
	}
	if len(batch.Steps) != 3 || len(batch.Attempts) != 1 {
		t.Fatalf("external create steps/attempts = %+v / %+v", batch.Steps, batch.Attempts)
	}
	for i, want := range []string{"p1", "p2", "p3"} {
		step := batch.Steps[i]
		if step.ProfileID == nil || *step.ProfileID != want || step.AgentID == nil ||
			step.Generation != 3 || step.Model == "" || step.TemplateDigest == "" || step.PolicyRev != 4 {
			t.Fatalf("create step[%d] snapshot = %+v", i, step)
		}
	}
	firstAttempt := batch.Attempts[0]
	if firstAttempt.CallID == nil || !validUUID(*firstAttempt.CallID) || firstAttempt.RunID != nil || firstAttempt.Status != SplitAttemptStatusPending {
		t.Fatalf("external initial attempt = %+v", firstAttempt)
	}
	if len(fake.resolved) != 3 {
		t.Fatalf("binding resolutions = %+v, want 3 server resolutions", fake.resolved)
	}

	// Refresh (GET) retains the selected binding snapshots and call id.
	getRec := env.do(http.MethodGet, splitBatchPath(batch.ID), humanP(env.memberA), "", nil)
	refreshed := splitDecodeBatch(t, getRec, http.StatusOK)
	if refreshed.Executor != SplitExecutorExternal || refreshed.Generation != 3 ||
		refreshed.Steps[1].ProfileID == nil || *refreshed.Steps[1].ProfileID != "p2" ||
		refreshed.Attempts[0].CallID == nil || *refreshed.Attempts[0].CallID != *firstAttempt.CallID {
		t.Fatalf("refreshed batch lost binding/call selection: %+v", refreshed)
	}

	// External manual request with double-empty steps is accepted as 201 and
	// never starts generation.
	manualRec, manualBatch := splitPostExternalBatch(t, env, req, options.SnapshotHash, SplitExecutorExternal, 3, []map[string]any{
		{"kind": SplitKindEpic},
		{"kind": SplitKindStory},
	})
	if manualRec.Code != http.StatusCreated {
		t.Fatalf("external manual create status = %d body=%s, want 201", manualRec.Code, manualRec.Body.String())
	}
	if manualBatch.Executor != SplitExecutorExternal || manualBatch.Generation != 3 ||
		manualBatch.Status != SplitBatchStatusReview || len(manualBatch.Attempts) != 0 {
		t.Fatalf("external manual batch = %+v", manualBatch)
	}
	for i, step := range manualBatch.Steps {
		if !step.SplitManual() {
			t.Fatalf("external manual step[%d] = %+v", i, step)
		}
	}
	if fake.resolveErr != nil {
		t.Fatal("manual creation must not require binding resolution")
	}
	// Confirming the external manual batch records executor and generation on
	// the confirmation event while still using the manual writer path.
	treeRec := env.putTree(t, manualBatch, uuid.NewString(), splitTestTreeEpicStory(), manualBatch.Steps, false)
	editedManual := splitDecodeBatch(t, treeRec, http.StatusOK)
	confirmRec := env.confirmBatch(t, humanP(env.memberA), editedManual, uuid.NewString(), editedManual.TreeHash, editedManual.SnapshotHash, editedManual.Rev)
	confirmedManual := splitDecodeBatch(t, confirmRec, http.StatusOK)
	if confirmedManual.Status != SplitBatchStatusCommitted || len(confirmedManual.Result) != 3 {
		t.Fatalf("external manual confirm = %+v", confirmedManual)
	}
	foundEvent := false
	for _, ev := range env.store.Events() {
		if ev.BatchID != manualBatch.ID {
			continue
		}
		foundEvent = true
		if ev.Executor != SplitExecutorExternal || ev.Generation != 3 || len(ev.RunIDs) != 0 {
			t.Fatalf("external confirmation event = %+v", ev)
		}
	}
	if !foundEvent {
		t.Fatalf("missing confirmation event for external manual batch %s", manualBatch.ID)
	}

	// Old manual request (no executor) against external-enabled config stays a
	// local review batch: old requests never auto-switch to external.
	localRec, localBatch := splitPostExternalBatch(t, env, req, options.SnapshotHash, "", 0, []map[string]any{
		{"kind": SplitKindEpic},
		{"kind": SplitKindStory},
	})
	if localRec.Code != http.StatusCreated {
		t.Fatalf("legacy manual request status = %d body=%s, want 201", localRec.Code, localRec.Body.String())
	}
	if localBatch.Executor != SplitExecutorLocal || localBatch.Generation != 0 {
		t.Fatalf("legacy manual batch executor/generation = %s/%d, want local/0", localBatch.Executor, localBatch.Generation)
	}
}

func TestSplitD7GenerateBindingSwitchConflictsAndIdempotency(t *testing.T) {
	env, fake := newSplitD7ExternalSchedulerEnv(t, SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4})
	benv := env.splitBatchTestEnv
	req, _ := env.eligibleRequirement("External generate requirement", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))

	// External batch with epic succeeded and story failed, ready for a retry.
	createRec, batch := splitPostExternalBatch(t, benv, req, options.SnapshotHash, SplitExecutorExternal, 3, []map[string]any{
		splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001"),
		splitStepJSON(SplitKindStory, "p2", "30000000-0000-4000-8000-000000000002"),
		splitStepJSON(SplitKindIssue, "p3", "30000000-0000-4000-8000-000000000003"),
	})
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d body=%s", createRec.Code, createRec.Body.String())
	}
	// Simulate an examined tree after the epic layer and a failed story attempt.
	var failedCallID string
	seeded := splitUpdateStoredBatch(t, benv, batch.ID, func(rec *SplitBatchRecord) {
		rec.Attempts[0].Status = SplitAttemptStatusSucceeded
		rec.Nodes = []SplitNodeRecord{{SplitNode: splitTestNode("e1", "", SplitKindEpic, "Epic one")}}
		failedCallID = uuid.NewString()
		rec.Attempts = append(rec.Attempts, SplitAttemptRecord{
			ID:             uuid.NewString(),
			Step:           SplitKindStory,
			Attempt:        1,
			AgentID:        "30000000-0000-4000-8000-000000000002",
			Executor:       SplitExecutorExternal,
			ProfileID:      "p2",
			Generation:     3,
			Model:          "model-story",
			TemplateDigest: "digest-story-3",
			PolicyRev:      4,
			CallID:         failedCallID,
			InputHash:      "story-attempt-1",
			Status:         SplitAttemptStatusFailed,
			Deadline:       env.now.Add(SplitLayerTimeout),
			ErrorCode:      SplitAttemptErrorFailed,
		})
		rec.Status = SplitBatchStatusFailed
	})
	batch = seeded.Contract()

	// Configuration generation changed: an explicit binding for the old
	// generation is rejected with 409 before any write.
	fake.cfg.Generation = 4
	oldGenRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
		"binding": map[string]any{
			"profile_id": "p2",
			"agent_id":   "30000000-0000-4000-8000-000000000002",
			"generation": 3,
		},
	}), writeHeaders(uuid.NewString(), "2"))
	if oldGenRec.Code != http.StatusConflict {
		t.Fatalf("old generation binding status = %d body=%s, want 409", oldGenRec.Code, oldGenRec.Body.String())
	}

	// Switching to p1/agent A at current generation 4 is allowed on the failed
	// story layer; a new attempt and call id are issued, while the first epic
	// snapshot and generation remain unchanged.
	key := uuid.NewString()
	body := map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
		"binding": map[string]any{
			"profile_id": "p1",
			"agent_id":   "30000000-0000-4000-8000-000000000001",
			"generation": 4,
		},
	}
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(body), writeHeaders(key, "2"))
	switched := splitDecodeBatch(t, genRec, http.StatusAccepted)
	if switched.Generation != 4 || len(switched.Attempts) != 3 || switched.Steps[1].ProfileID == nil || *switched.Steps[1].ProfileID != "p1" {
		t.Fatalf("switched batch = %+v", switched)
	}
	newAttempt := switched.Attempts[2]
	if newAttempt.Step != SplitKindStory || newAttempt.Attempt != 2 || newAttempt.Status != SplitAttemptStatusPending ||
		newAttempt.RunID != nil || newAttempt.CallID == nil || *newAttempt.CallID == failedCallID {
		t.Fatalf("switched new attempt = %+v", newAttempt)
	}
	if switched.Steps[0].ProfileID == nil || *switched.Steps[0].ProfileID != "p1" || switched.Steps[0].Generation != 3 {
		t.Fatalf("upstream epic binding changed: %+v", switched.Steps[0])
	}
	switchedAttempts := len(env.getBatch(t, batch.ID).Attempts)
	switchedJobs := len(env.store.state.jobs)
	if switchedAttempts != 3 || switchedJobs != 2 {
		t.Fatalf("after switch attempts=%d jobs=%d, want 3/2", switchedAttempts, switchedJobs)
	}

	// Same key/body replays the exact accepted response without adding an
	// attempt or external outbox job.
	replayRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(body), writeHeaders(key, "2"))
	replay := splitDecodeBatch(t, replayRec, http.StatusAccepted)
	if replay.Rev != switched.Rev || replay.Attempts[2].CallID == nil || *replay.Attempts[2].CallID != *newAttempt.CallID {
		t.Fatalf("generate replay = %+v, want call %s", replay, *newAttempt.CallID)
	}
	if got := len(env.getBatch(t, batch.ID).Attempts); got != switchedAttempts {
		t.Fatalf("replay added attempts: %d, want %d", got, switchedAttempts)
	}
	if got := len(env.store.state.jobs); got != switchedJobs {
		t.Fatalf("replay added outbox jobs: %d, want %d", got, switchedJobs)
	}
	// Normalized equivalent binding content is still the same request body.
	normalizedBody := map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
		"binding": map[string]any{
			"profile_id": " p1 ",
			"agent_id":   strings.ToUpper("30000000-0000-4000-8000-000000000001"),
			"generation": 4,
		},
	}
	normalizedRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(normalizedBody), writeHeaders(key, "2"))
	normalizedReplay := splitDecodeBatch(t, normalizedRec, http.StatusAccepted)
	if normalizedReplay.Rev != switched.Rev || normalizedReplay.Attempts[2].CallID == nil || *normalizedReplay.Attempts[2].CallID != *newAttempt.CallID {
		t.Fatalf("normalized binding replay = %+v, want call %s", normalizedReplay, *newAttempt.CallID)
	}
	if got := len(env.store.state.jobs); got != switchedJobs {
		t.Fatalf("normalized replay added outbox jobs: %d, want %d", got, switchedJobs)
	}
	// Omitting the binding after an explicit switch resolves to the same stored
	// snapshot but is a different request body and must be 409 KEY_REUSED.
	omitBody := map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
	}
	omitRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(omitBody), writeHeaders(key, "2"))
	if omitRec.Code != http.StatusConflict || !strings.Contains(omitRec.Body.String(), "KEY_REUSED") {
		t.Fatalf("omitted binding reuse = %d body=%s, want 409 KEY_REUSED", omitRec.Code, omitRec.Body.String())
	}
	if got := len(env.getBatch(t, batch.ID).Attempts); got != switchedAttempts {
		t.Fatalf("omitted binding reuse added attempts: %d, want %d", got, switchedAttempts)
	}
	if got := len(env.store.state.jobs); got != switchedJobs {
		t.Fatalf("omitted binding reuse added outbox jobs: %d, want %d", got, switchedJobs)
	}
	// Same key with a different explicit binding is 409 KEY_REUSED.
	otherBody := map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
		"binding": map[string]any{
			"profile_id": "p2",
			"agent_id":   "30000000-0000-4000-8000-000000000002",
			"generation": 4,
		},
	}
	reuseRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(otherBody), writeHeaders(key, "2"))
	if reuseRec.Code != http.StatusConflict || !strings.Contains(reuseRec.Body.String(), "KEY_REUSED") {
		t.Fatalf("generate key reuse = %d body=%s", reuseRec.Code, reuseRec.Body.String())
	}
	if got := len(env.getBatch(t, batch.ID).Attempts); got != switchedAttempts {
		t.Fatalf("different binding reuse added attempts: %d, want %d", got, switchedAttempts)
	}
	if got := len(env.store.state.jobs); got != switchedJobs {
		t.Fatalf("different binding reuse added outbox jobs: %d, want %d", got, switchedJobs)
	}

	// Reverse path: omitting binding first reuses the stored snapshot and
	// succeeds; replaying that exact omitted body returns the same call id, but
	// explicitly repeating the same binding with that key is 409 KEY_REUSED.
	reverseRec, reverseBatch := splitPostExternalBatch(t, benv, req, options.SnapshotHash, SplitExecutorExternal, 4, []map[string]any{
		splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001"),
		splitStepJSON(SplitKindStory, "p2", "30000000-0000-4000-8000-000000000002"),
		splitStepJSON(SplitKindIssue, "p3", "30000000-0000-4000-8000-000000000003"),
	})
	if reverseRec.Code != http.StatusAccepted {
		t.Fatalf("reverse create status = %d body=%s", reverseRec.Code, reverseRec.Body.String())
	}
	splitUpdateStoredBatch(t, benv, reverseBatch.ID, func(rec *SplitBatchRecord) {
		rec.Attempts[0].Status = SplitAttemptStatusSucceeded
		rec.Nodes = []SplitNodeRecord{{SplitNode: splitTestNode("e1", "", SplitKindEpic, "Epic one")}}
		rec.Attempts = append(rec.Attempts, SplitAttemptRecord{
			ID:             uuid.NewString(),
			Step:           SplitKindStory,
			Attempt:        1,
			AgentID:        "30000000-0000-4000-8000-000000000002",
			Executor:       SplitExecutorExternal,
			ProfileID:      "p2",
			Generation:     4,
			Model:          "model-story",
			TemplateDigest: "digest-story-3",
			PolicyRev:      4,
			CallID:         uuid.NewString(),
			InputHash:      "reverse-story-attempt-1",
			Status:         SplitAttemptStatusFailed,
			Deadline:       env.now.Add(SplitLayerTimeout),
			ErrorCode:      SplitAttemptErrorFailed,
		})
		rec.Status = SplitBatchStatusFailed
	})
	reverseKey := uuid.NewString()
	reverseJobsBefore := len(env.store.state.jobs)
	reverseGenRec := env.do(http.MethodPost, splitBatchPath(reverseBatch.ID)+"/generate", humanP(env.memberA), jsonBody(omitBody), writeHeaders(reverseKey, "2"))
	reverseSwitched := splitDecodeBatch(t, reverseGenRec, http.StatusAccepted)
	if len(reverseSwitched.Attempts) != 3 || reverseSwitched.Attempts[2].CallID == nil || reverseSwitched.Attempts[2].Status != SplitAttemptStatusPending {
		t.Fatalf("reverse omitted generate = %+v", reverseSwitched)
	}
	reverseCallID := *reverseSwitched.Attempts[2].CallID
	reverseAttempts := len(env.getBatch(t, reverseBatch.ID).Attempts)
	reverseJobs := len(env.store.state.jobs)
	if reverseAttempts != 3 || reverseJobs != reverseJobsBefore+1 {
		t.Fatalf("reverse after omitted generate attempts=%d jobs=%d, want 3/%d", reverseAttempts, reverseJobs, reverseJobsBefore+1)
	}
	reverseReplayRec := env.do(http.MethodPost, splitBatchPath(reverseBatch.ID)+"/generate", humanP(env.memberA), jsonBody(omitBody), writeHeaders(reverseKey, "2"))
	reverseReplay := splitDecodeBatch(t, reverseReplayRec, http.StatusAccepted)
	if reverseReplay.Rev != reverseSwitched.Rev || reverseReplay.Attempts[2].CallID == nil || *reverseReplay.Attempts[2].CallID != reverseCallID {
		t.Fatalf("reverse omit replay = %+v, want call %s", reverseReplay, reverseCallID)
	}
	if got := len(env.getBatch(t, reverseBatch.ID).Attempts); got != reverseAttempts {
		t.Fatalf("reverse replay added attempts: %d, want %d", got, reverseAttempts)
	}
	if got := len(env.store.state.jobs); got != reverseJobs {
		t.Fatalf("reverse replay added outbox jobs: %d, want %d", got, reverseJobs)
	}
	reverseExplicitRec := env.do(http.MethodPost, splitBatchPath(reverseBatch.ID)+"/generate", humanP(env.memberA), jsonBody(otherBody), writeHeaders(reverseKey, "2"))
	if reverseExplicitRec.Code != http.StatusConflict || !strings.Contains(reverseExplicitRec.Body.String(), "KEY_REUSED") {
		t.Fatalf("reverse explicit binding reuse = %d body=%s, want 409 KEY_REUSED", reverseExplicitRec.Code, reverseExplicitRec.Body.String())
	}
	if got := len(env.getBatch(t, reverseBatch.ID).Attempts); got != reverseAttempts {
		t.Fatalf("reverse explicit reuse added attempts: %d, want %d", got, reverseAttempts)
	}
	if got := len(env.store.state.jobs); got != reverseJobs {
		t.Fatalf("reverse explicit reuse added outbox jobs: %d, want %d", got, reverseJobs)
	}

	// Local batches never accept an external binding.
	localRec, localBatch := splitPostExternalBatch(t, benv, req, options.SnapshotHash, SplitExecutorLocal, 0, []map[string]any{
		{"kind": SplitKindEpic},
	})
	if localRec.Code != http.StatusCreated {
		t.Fatalf("local manual status = %d body=%s", localRec.Code, localRec.Body.String())
	}
	localGen := env.do(http.MethodPost, splitBatchPath(localBatch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step": SplitKindEpic,
		"binding": map[string]any{
			"profile_id": "p1",
			"agent_id":   "30000000-0000-4000-8000-000000000001",
			"generation": 4,
		},
	}), writeHeaders(uuid.NewString(), "1"))
	if localGen.Code != http.StatusConflict {
		t.Fatalf("local batch external binding status = %d body=%s, want 409", localGen.Code, localGen.Body.String())
	}

	// Tree edits cannot switch an external binding but keep existing snapshots.
	reviewRow := splitUpdateStoredBatch(t, benv, batch.ID, func(rec *SplitBatchRecord) {
		rec.Status = SplitBatchStatusReview
	})
	treeRev := fmt.Sprintf("%d", reviewRow.Rev)
	treeBody := map[string]any{
		"nodes":            []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Epic one")},
		"steps":            []SplitStep{{Kind: SplitKindEpic, ProfileID: strPtr("p2"), AgentID: strPtr("30000000-0000-4000-8000-000000000002")}},
		"include_children": false,
	}
	treeRec := env.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", humanP(env.memberA), jsonBody(treeBody), writeHeaders(uuid.NewString(), treeRev))
	if treeRec.Code != http.StatusConflict {
		t.Fatalf("tree binding switch status = %d body=%s, want 409", treeRec.Code, treeRec.Body.String())
	}
	keepBody := map[string]any{
		"nodes":            []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Epic one")},
		"steps":            []SplitStep{{Kind: SplitKindEpic, ProfileID: strPtr("p1"), AgentID: strPtr("30000000-0000-4000-8000-000000000001"), Generation: 3, Model: "model-epic", TemplateDigest: "digest-epic-2", PolicyRev: 4}},
		"include_children": false,
	}
	keepRec := env.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", humanP(env.memberA), jsonBody(keepBody), writeHeaders(uuid.NewString(), treeRev))
	if keepRec.Code != http.StatusOK {
		t.Fatalf("tree binding preserve status = %d body=%s, want 200", keepRec.Code, keepRec.Body.String())
	}
	kept := splitDecodeBatch(t, keepRec, http.StatusOK)
	if kept.Executor != SplitExecutorExternal || kept.Generation != 4 || kept.Steps[0].ProfileID == nil || *kept.Steps[0].ProfileID != "p1" {
		t.Fatalf("tree preserve changed binding/generation: %+v", kept)
	}
}

func TestSplitD7ExternalUnavailableFailClosedAndLocalCompat(t *testing.T) {
	t.Run("external config disabled keeps local options and executor", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Disabled external config", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if options.Executor != SplitExecutorLocal || options.Generation != 0 {
			t.Fatalf("local options executor/generation = %s/%d", options.Executor, options.Generation)
		}
		for _, step := range options.Steps {
			if step.Profiles == nil || len(step.Profiles) != 0 || step.DefaultProfileID != nil {
				t.Fatalf("local options step = %+v", step)
			}
		}
		// Legacy manual batch reports local executor on responses.
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash,
			[]SplitStep{splitManualStep(SplitKindEpic)}, false)
		if batch.Executor != SplitExecutorLocal || batch.Generation != 0 {
			t.Fatalf("legacy batch executor/generation = %s/%d", batch.Executor, batch.Generation)
		}
	})

	t.Run("external enabled without provider fails closed 503", func(t *testing.T) {
		fake := &splitFakeExternalDeps{cfg: SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4}}
		env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			deps.ExternalConfig = fake
		})
		req, _ := env.eligibleRequirement("Missing external provider", nil)
		rec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(env.memberA), "", nil)
		e := assertError(t, rec, http.StatusServiceUnavailable, SplitCodeLLMUnavailable)
		if e.Field != "options" {
			t.Fatalf("unavailable options field = %q", e.Field)
		}
		options := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(env.memberA), "", nil)
		_ = options
		// Explicit external create is also rejected 503 before any writes.
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    "snapshot-hash",
			"executor":         SplitExecutorExternal,
			"generation":       3,
			"steps":            []map[string]any{splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001")},
			"include_children": false,
		}
		createRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
		assertError(t, createRec, http.StatusServiceUnavailable, SplitCodeLLMUnavailable)
	})

	t.Run("external provider blocker keeps manual fallback", func(t *testing.T) {
		fake := &splitFakeExternalDeps{
			cfg: SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4},
			options: []SplitOptionStep{
				{Kind: SplitKindEpic, ManualAllowed: true, AgentAvailable: false, Profiles: []SplitProfileOption{},
					Blocker: &SplitBlocker{Code: "NO_ELIGIBLE_PROFILE", Field: "steps[0].profiles"}},
			},
		}
		env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			deps.ExternalConfig = fake
			deps.ExternalOptions = fake
		})
		req, _ := env.eligibleRequirement("Blocked external profile", nil)
		rec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(env.memberA), "", nil)
		options := splitDecodeOptionsData(t, rec)
		if options.Executor != SplitExecutorExternal || options.Generation != 3 || len(options.Steps) != 1 {
			t.Fatalf("blocked options = %+v", options)
		}
		step := options.Steps[0]
		if step.Blocker == nil || step.Blocker.Code != "NO_ELIGIBLE_PROFILE" || !step.ManualAllowed ||
			step.Profiles == nil || len(step.Profiles) != 0 {
			t.Fatalf("blocked option step = %+v", step)
		}
	})

	t.Run("external binding resolver missing fails closed", func(t *testing.T) {
		fake := &splitFakeExternalDeps{cfg: SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4}}
		env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			deps.ExternalConfig = fake
		})
		req, _ := env.eligibleRequirement("Missing binding resolver", nil)
		rec, _ := splitPostExternalBatch(t, env, req, "snapshot-hash", SplitExecutorExternal, 3, []map[string]any{
			splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001"),
		})
		assertError(t, rec, http.StatusServiceUnavailable, SplitCodeLLMUnavailable)
	})
}

func TestSplitD7ExternalGenerateErrorsDoNotEnqueue(t *testing.T) {
	env, fake := newSplitD7ExternalEnv(t, SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4})
	req, _ := env.eligibleRequirement("External generate errors", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	rec, batch := splitPostExternalBatch(t, env, req, options.SnapshotHash, SplitExecutorExternal, 3, []map[string]any{
		splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001"),
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	before := len(env.gen.Calls())
	// Malformed binding is 400 and does not enqueue.
	bad := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step":    SplitKindEpic,
		"binding": map[string]any{"profile_id": "", "agent_id": "x", "generation": 0},
	}), writeHeaders(uuid.NewString(), "1"))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("malformed binding status = %d body=%s, want 400", bad.Code, bad.Body.String())
	}
	// Forbidden resolver result is propagated and does not enqueue.
	fake.resolveErr = newError(http.StatusForbidden, CodeRoleForbidden, "profile binding is not allowed", "binding")
	forbidden := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step":    SplitKindEpic,
		"binding": map[string]any{"profile_id": "p1", "agent_id": "30000000-0000-4000-8000-000000000001", "generation": 3},
	}), writeHeaders(uuid.NewString(), "1"))
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("forbidden binding status = %d body=%s, want 403", forbidden.Code, forbidden.Body.String())
	}
	// Active attempt cannot be replaced by a new binding.
	fake.resolveErr = nil
	active := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step":    SplitKindEpic,
		"binding": map[string]any{"profile_id": "p2", "agent_id": "30000000-0000-4000-8000-000000000002", "generation": 3},
	}), writeHeaders(uuid.NewString(), "1"))
	if active.Code != http.StatusConflict {
		t.Fatalf("active attempt switch status = %d body=%s, want 409", active.Code, active.Body.String())
	}
	// Config disabled after the batch exists fails closed 503.
	fake.cfg.Enabled = false
	disabled := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step": SplitKindEpic,
	}), writeHeaders(uuid.NewString(), "1"))
	assertError(t, disabled, http.StatusServiceUnavailable, SplitCodeLLMUnavailable)
	if got := len(env.gen.Calls()); got != before {
		t.Fatalf("failed generate calls enqueued %d generations, want 0", got-before)
	}
}

// TestSplitD7ExternalGenerateReviewedDownstreamConflict verifies an explicit
// binding switch is rejected when reviewed downstream nodes already exist.
func TestSplitD7ExternalGenerateReviewedDownstreamConflict(t *testing.T) {
	env, _ := newSplitD7ExternalEnv(t, SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4})
	req, _ := env.eligibleRequirement("External reviewed downstream", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	rec, batch := splitPostExternalBatch(t, env, req, options.SnapshotHash, SplitExecutorExternal, 3, []map[string]any{
		splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001"),
		splitStepJSON(SplitKindStory, "p2", "30000000-0000-4000-8000-000000000002"),
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	splitUpdateStoredBatch(t, env, batch.ID, func(record *SplitBatchRecord) {
		record.Attempts[0].Status = SplitAttemptStatusSucceeded
		record.Nodes = []SplitNodeRecord{{SplitNode: splitTestNode("e1", "", SplitKindEpic, "Epic one")}}
		record.Attempts = append(record.Attempts, SplitAttemptRecord{
			ID: uuid.NewString(), Step: SplitKindStory, Attempt: 1,
			AgentID: "30000000-0000-4000-8000-000000000002", Executor: SplitExecutorExternal,
			ProfileID: "p2", Generation: 3, Model: "model-story", TemplateDigest: "digest-story-3", PolicyRev: 4,
			CallID: uuid.NewString(), InputHash: "story-1", Status: SplitAttemptStatusFailed,
			Deadline: env.now.Add(SplitLayerTimeout), ErrorCode: SplitAttemptErrorFailed,
		})
		record.Status = SplitBatchStatusFailed
	})
	// Simulate reviewed story nodes (downstream of the failed story layer).
	splitUpdateStoredBatch(t, env, batch.ID, func(record *SplitBatchRecord) {
		record.Nodes = append(record.Nodes, SplitNodeRecord{SplitNode: splitTestNode("s1", "e1", SplitKindStory, "Reviewed story")})
		record.TreeHash = "reviewed-tree"
	})
	conflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step": SplitKindStory, "retry_of": 1,
		"binding": map[string]any{"profile_id": "p1", "agent_id": "30000000-0000-4000-8000-000000000001", "generation": 3},
	}), writeHeaders(uuid.NewString(), "3"))
	if conflict.Code != http.StatusConflict {
		t.Fatalf("reviewed downstream switch status = %d body=%s, want 409", conflict.Code, conflict.Body.String())
	}
	// Same binding retry is still accepted with the existing snapshot.
	keep := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step": SplitKindStory, "retry_of": 1,
	}), writeHeaders(uuid.NewString(), "3"))
	if keep.Code != http.StatusAccepted {
		t.Fatalf("same binding retry status = %d body=%s", keep.Code, keep.Body.String())
	}
}

func TestSplitD7ExternalBatchResponseWireShape(t *testing.T) {
	// Encoding the external contract omits sensitive/legacy fields and emits
	// attempt call_id while keeping old local responses on the legacy shape.
	var batch SplitBatch
	if err := DecodeStrict(readSplitSample(t, "batch_generate_response_external.json"), &batch); err != nil {
		t.Fatalf("decode external response: %+v", err)
	}
	encoded, err := json.Marshal(batch)
	if err != nil {
		t.Fatalf("encode external response: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatalf("decode wire map: %v", err)
	}
	if wire["executor"] != SplitExecutorExternal || wire["generation"].(float64) != 4 {
		t.Fatalf("wire executor/generation = %v/%v", wire["executor"], wire["generation"])
	}
	attempts, _ := wire["attempts"].([]any)
	if len(attempts) != 3 {
		t.Fatalf("wire attempts = %v", wire["attempts"])
	}
	for _, raw := range attempts {
		attempt := raw.(map[string]any)
		if callID, _ := attempt["call_id"].(string); !validUUID(callID) {
			t.Fatalf("wire attempt call_id = %v", attempt["call_id"])
		}
		if attempt["run_id"] != nil {
			t.Fatalf("wire attempt run_id = %v, want null", attempt["run_id"])
		}
		if _, ok := attempt["error_code"]; !ok {
			t.Fatalf("wire attempt missing error_code: %v", attempt)
		}
	}
}
