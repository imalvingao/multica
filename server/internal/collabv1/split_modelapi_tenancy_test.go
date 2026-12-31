package collabv1

import (
	"context"
	"errors"
	"testing"

	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

type staticSplitTenantResolver struct {
	resolution SplitTenantResolution
	err        *Error
	calls      int
}

func (r *staticSplitTenantResolver) ResolveSplitTenant(context.Context, string, string) (SplitTenantResolution, *Error) {
	r.calls++
	if r.err != nil {
		return SplitTenantResolution{}, r.err
	}
	return r.resolution, nil
}

func tenantModeEnv(t *testing.T, resolver SplitTenantResolver) *splitExternalRealEnv {
	t.Helper()
	env := newSplitExternalRealEnv(t)
	env.adapter.TenantResolver = resolver
	// Legacy dependencies are deliberately poisoned: tenant mode must never
	// consult them or fall back.
	env.localCfg = nil
	env.localErr = errors.New("legacy singleton must not be read")
	env.state = nil
	return env
}

func tenantResolution(t *testing.T, env *splitExternalRealEnv, state splittllmStateOverride) SplitTenantResolution {
	t.Helper()
	cfg := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	stateCfg := splitllm.SharedState{Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4}
	if state.disable {
		stateCfg.Enabled = false
	}
	if state.generation != 0 {
		stateCfg.Generation = state.generation
	}
	if state.digest != "" {
		stateCfg.Digest = state.digest
	}
	return SplitTenantResolution{
		Config: cfg,
		State:  stateCfg,
		Policy: SplitWorkspaceModelPolicy{
			Available:          true,
			Choices:            map[string]string{SplitKindEpic: "p2"},
			EnterpriseDefaults: map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
			ChoiceRev:          2,
			PolicyRev:          modelapi.WorkspacePolicyRev(2),
		},
	}
}

type splittllmStateOverride struct {
	disable    bool
	generation int64
	digest     string
}

func TestSplitTenantModeOptionsProjectionUsesResolverOnly(t *testing.T) {
	env := newSplitExternalRealEnv(t)
	cfg := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	resolution := SplitTenantResolution{
		Config: cfg,
		State:  splitllm.SharedState{Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4},
		Policy: SplitWorkspaceModelPolicy{
			Available:          true,
			Choices:            map[string]string{SplitKindEpic: "p2"},
			EnterpriseDefaults: map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
			ChoiceRev:          2,
			PolicyRev:          modelapi.WorkspacePolicyRev(2),
		},
	}
	resolver := &staticSplitTenantResolver{resolution: resolution}
	env.adapter.TenantResolver = resolver
	env.localErr = errors.New("legacy singleton must not be read")
	env.state = nil
	member := humanP(env.memberA)
	req, _ := env.eligibleRequirement("tenant mode projection", nil)

	rec := env.do("GET", splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
	options := splitDecodeOptionsData(t, rec)
	if options.Executor != SplitExecutorExternal || options.Generation != 3 {
		t.Fatalf("options executor/generation = %s/%d", options.Executor, options.Generation)
	}
	epic := options.Steps[0]
	if len(epic.Profiles) != 1 || epic.Profiles[0].ID != "p2" || epic.DefaultProfileID == nil || *epic.DefaultProfileID != "p2" {
		t.Fatalf("epic step = %+v, want explicit choice p2", epic)
	}
	if options.Steps[1].DefaultProfileID == nil || *options.Steps[1].DefaultProfileID != "p2" {
		t.Fatalf("story default = %+v, want enterprise default p2", options.Steps[1].DefaultProfileID)
	}
	splitAssertNoAdminFields(t, "tenant business options", rec.Body.String())
	if resolver.calls == 0 {
		t.Fatal("tenant resolver was not called")
	}
}

func TestSplitTenantModeUnavailableAndInvalidStatesProjectBlockedSteps(t *testing.T) {
	t.Run("resolver unavailable reason", func(t *testing.T) {
		env := tenantModeEnv(t, UnavailableSplitTenantResolver{Reason: string(modelapi.ReasonNoSecret)})
		member := humanP(env.memberA)
		req, _ := env.eligibleRequirement("tenant unavailable", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
		for _, step := range options.Steps {
			if len(step.Profiles) != 0 || step.AgentAvailable {
				t.Fatalf("unavailable tenant exposed profiles: %+v", step)
			}
			if step.Blocker == nil || step.Blocker.Code == "" {
				t.Fatalf("unavailable tenant step missing blocker: %+v", step)
			}
		}
	})
	t.Run("invalid state digest fails closed", func(t *testing.T) {
		env := newSplitExternalRealEnv(t)
		cfg := splitExternalTestConfig(t, env.tenantA, env.wsA1)
		resolution := SplitTenantResolution{
			Config: cfg,
			State:  splitllm.SharedState{Enabled: true, Generation: cfg.Generation, Digest: "sha256:other", Rev: 4},
			Policy: SplitWorkspaceModelPolicy{
				Available:          true,
				Choices:            map[string]string{},
				EnterpriseDefaults: map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
				ChoiceRev:          1,
				PolicyRev:          modelapi.WorkspacePolicyRev(1),
			},
		}
		env.adapter.TenantResolver = &staticSplitTenantResolver{resolution: resolution}
		env.localErr = errors.New("legacy singleton must not be read")
		member := humanP(env.memberA)
		req, _ := env.eligibleRequirement("tenant invalid digest", nil)
		rec := env.do("GET", splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
		options := splitDecodeOptionsData(t, rec)
		for _, step := range options.Steps {
			if len(step.Profiles) != 0 {
				t.Fatalf("digest mismatch exposed profiles: %+v", step)
			}
			if step.Blocker == nil || step.Blocker.Code == "" {
				t.Fatalf("digest mismatch step missing blocker: %+v", step)
			}
		}
	})
	t.Run("resolver error fails closed", func(t *testing.T) {
		env := tenantModeEnv(t, &staticSplitTenantResolver{err: splitErrLLMUnavailable("config")})
		member := humanP(env.memberA)
		req, _ := env.eligibleRequirement("tenant resolver error", nil)
		rec := env.do("GET", splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
		if rec.Code != 503 {
			t.Fatalf("resolver error status = %d body=%s, want 503", rec.Code, rec.Body.String())
		}
	})
}

func TestUnavailableSplitTenantResolverNeverErrorsAndNeverFallsBack(t *testing.T) {
	res, err := (UnavailableSplitTenantResolver{}).ResolveSplitTenant(context.Background(), testUUID(t, 42901), testUUID(t, 42902))
	if err != nil {
		t.Fatalf("unavailable resolver returned error: %+v", err)
	}
	if res.Config.Enabled || res.State.Enabled || res.Policy.Available {
		t.Fatalf("unavailable resolver served enabled state: %+v", res)
	}
	if res.Policy.UnavailableReason != string(modelapi.ReasonPolicyDenied) {
		t.Fatalf("unavailable reason = %q", res.Policy.UnavailableReason)
	}
	if res.Policy.PolicyRev < 1 {
		t.Fatalf("policy rev = %d", res.Policy.PolicyRev)
	}
	// ModelAPITenantResolver with a missing resolver fails closed as unavailable
	// without panicking or serving legacy config.
	if _, rerr := (&ModelAPITenantResolver{}).ResolveSplitTenant(context.Background(), testUUID(t, 42901), testUUID(t, 42902)); rerr == nil {
		t.Fatal("nil modelapi resolver must return unavailable error")
	}
}

func TestSplitTenantModeCreateAndRevalidateCallUsesTenantResolution(t *testing.T) {
	env := newSplitExternalRealEnv(t)
	cfg := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	resolution := SplitTenantResolution{
		Config: cfg,
		State:  splitllm.SharedState{Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4},
		Policy: SplitWorkspaceModelPolicy{
			Available:          true,
			Choices:            map[string]string{},
			EnterpriseDefaults: map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
			ChoiceRev:          0,
			PolicyRev:          modelapi.WorkspacePolicyRev(0),
		},
	}
	resolver := &staticSplitTenantResolver{resolution: resolution}
	env.adapter.TenantResolver = resolver
	env.localErr = errors.New("legacy singleton must not be read")
	env.state = nil
	member := humanP(env.memberA)
	req, _ := env.eligibleRequirement("tenant mode create", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	rec := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", env.agent1),
	}, member)
	if rec.Code != 202 {
		t.Fatalf("create external status=%d body=%s", rec.Code, rec.Body.String())
	}
	batch := splitDecodeBatch(t, rec, 202)
	stored, berr := env.store.GetBatch(context.Background(), env.tenantA, batch.ID)
	if berr != nil {
		t.Fatalf("load batch: %+v", berr)
	}
	var attempt SplitAttemptRecord
	for _, a := range stored.Attempts {
		if a.Step == SplitKindEpic && a.Attempt == 1 {
			attempt = a
			break
		}
	}
	if attempt.ID == "" {
		t.Fatalf("missing attempt: %+v", stored.Attempts)
	}
	facts := SplitExternalCallFacts{
		TenantID: env.tenantA, WorkspaceID: env.wsA1, ProjectID: stored.Scope.ProjectID,
		BatchID: stored.ID, AttemptID: attempt.ID, CallID: attempt.CallID,
		Step: attempt.Step, Attempt: attempt.Attempt, ProfileID: attempt.ProfileID, AgentID: attempt.AgentID,
		Model: attempt.Model, TemplateDigest: attempt.TemplateDigest, Generation: attempt.Generation,
		PolicyRev: attempt.PolicyRev, SourceKind: stored.Source.Kind, SourceID: stored.Source.ID,
		SourceRev: stored.Source.Rev, SnapshotHash: stored.SnapshotHash, BaselineID: stored.BaselineID,
	}
	if err := env.adapter.RevalidateSplitExternalCall(context.Background(), facts, "send"); err != nil {
		t.Fatalf("tenant revalidate send: %+v", err)
	}
	if err := env.adapter.RevalidateSplitExternalCall(context.Background(), facts, "writeback"); err != nil {
		t.Fatalf("tenant revalidate writeback: %+v", err)
	}
	// A resolved state that no longer matches the call generation rejects the
	// call and write-back with unavailable/conflict rather than falling back.
	disabled := resolution
	disabled.State.Enabled = false
	resolver.resolution = disabled
	if err := env.adapter.RevalidateSplitExternalCall(context.Background(), facts, "send"); err == nil {
		t.Fatal("disabled tenant resolution accepted external call")
	}
}
