package collabv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

func splitEnterprisePolicy(choiceRev int64, choices, defaults map[string]string) SplitWorkspaceModelPolicy {
	return SplitWorkspaceModelPolicy{
		Available:          true,
		Choices:            choices,
		EnterpriseDefaults: defaults,
		ChoiceRev:          choiceRev,
		PolicyRev:          modelapi.WorkspacePolicyRev(choiceRev),
	}
}

func newSplitEnterpriseEnv(t *testing.T) (*splitExternalRealEnv, *MemorySplitWorkspaceModelPolicyLoader) {
	t.Helper()
	env := newSplitExternalRealEnv(t, splitExternalRealOptions{
		mutateWS: func(ws *SplitWorkspaceConfig) {
			// Legacy workspace default_profiles must be ignored once the
			// enterprise projection supplies the effective defaults.
			ws.DefaultProfiles = map[string]string{SplitKindEpic: "p3", SplitKindStory: "p3", SplitKindIssue: "p3"}
		},
	})
	loader := NewMemorySplitWorkspaceModelPolicyLoader()
	env.adapter.ModelPolicy = loader
	return env, loader
}

func splitAssertNoAdminFields(t *testing.T, label, raw string) {
	t.Helper()
	for _, forbidden := range []string{
		splitExtBaseURL, splitExtSecretRef, "base_url", `"secret"`, "secret_configured",
		"egress_permit", "max_concurrency", "max_cost_per_call_micros", "api_key",
		"template_body", "endpoint", "tenant_model_config",
	} {
		if strings.Contains(strings.ToLower(raw), strings.ToLower(forbidden)) {
			t.Fatalf("%s leaks admin field %q: %s", label, forbidden, raw)
		}
	}
}

func TestSplitEnterpriseOptionsProjectionChoicesDefaultsAndBindings(t *testing.T) {
	env, loader := newSplitEnterpriseEnv(t)
	member := humanP(env.memberA)
	loader.SetPolicy(env.tenantA, env.wsA1, splitEnterprisePolicy(2,
		map[string]string{SplitKindEpic: "p2"},
		map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
	))
	req, _ := env.eligibleRequirement("enterprise projection", nil)

	rec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
	options := splitDecodeOptionsData(t, rec)
	if options.Executor != SplitExecutorExternal || options.Generation != 3 {
		t.Fatalf("options executor/generation = %s/%d", options.Executor, options.Generation)
	}
	if len(options.Steps) != 3 {
		t.Fatalf("steps = %+v", options.Steps)
	}
	epic, story, issue := options.Steps[0], options.Steps[1], options.Steps[2]
	// Explicit workspace choice restricts epic to p2 even though the wrong
	// legacy workspace default points elsewhere.
	if len(epic.Profiles) != 1 || epic.Profiles[0].ID != "p2" {
		t.Fatalf("epic profiles = %+v, want only explicit choice p2", epic.Profiles)
	}
	if epic.DefaultProfileID == nil || *epic.DefaultProfileID != "p2" {
		t.Fatalf("epic default = %v, want choice p2", epic.DefaultProfileID)
	}
	// Story has no explicit choice: all enabled applicable profiles remain
	// selectable with the enterprise default as the initial value. The legacy
	// workspace default (p3) is never projected.
	if len(story.Profiles) != 3 || story.DefaultProfileID == nil || *story.DefaultProfileID != "p2" {
		t.Fatalf("story step = %+v, want enterprise default p2 and 3 profiles", story)
	}
	if issue.DefaultProfileID == nil || *issue.DefaultProfileID != "p3" {
		t.Fatalf("issue default = %v, want enterprise default p3", issue.DefaultProfileID)
	}
	splitAssertNoAdminFields(t, "business options", rec.Body.String())

	// Generation with an explicit profile outside the step's choice is refused
	// with a refresh conflict and produces no external call.
	genBefore := len(env.gen.Calls())
	bad := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", env.agent1),
	}, member)
	if bad.Code != http.StatusConflict {
		t.Fatalf("restricted profile create status = %d body=%s, want 409", bad.Code, bad.Body.String())
	}
	var badErr Error
	if err := json.Unmarshal(bad.Body.Bytes(), &badErr); err != nil || badErr.Code != "REV_CONFLICT" {
		t.Fatalf("restricted profile error = %+v body=%s", badErr, bad.Body.String())
	}
	if len(env.gen.Calls()) != genBefore || env.batchCount() != 0 {
		t.Fatalf("restricted profile created work: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount())
	}

	// Allowed explicit choice succeeds and the binding snapshot carries the
	// workspace policy revision, not the shared state revision.
	good := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p2", env.agent2),
	}, member)
	if good.Code != http.StatusAccepted {
		t.Fatalf("allowed choice create status = %d body=%s", good.Code, good.Body.String())
	}
	batch := splitDecodeBatch(t, good, http.StatusAccepted)
	if len(batch.Steps) != 1 || batch.Steps[0].PolicyRev != 3 {
		t.Fatalf("batch step policy rev = %+v, want workspace policy rev 3", batch.Steps)
	}
}

func TestSplitEnterpriseOptionsInvalidChoiceNoFallbackAndNoBinding(t *testing.T) {
	t.Run("explicit invalid choice never falls back", func(t *testing.T) {
		env, loader := newSplitEnterpriseEnv(t)
		member := humanP(env.memberA)
		loader.SetPolicy(env.tenantA, env.wsA1, splitEnterprisePolicy(1,
			map[string]string{SplitKindEpic: "p9"},
			map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
		))
		req, _ := env.eligibleRequirement("invalid explicit choice", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
		epic := options.Steps[0]
		if len(epic.Profiles) != 0 || epic.DefaultProfileID != nil || epic.AgentAvailable {
			t.Fatalf("invalid choice fell back: %+v", epic)
		}
		if epic.Blocker == nil || epic.Blocker.Code != "NO_ELIGIBLE_PROFILE" || !epic.ManualAllowed {
			t.Fatalf("invalid choice blocker = %+v", epic)
		}
		if options.Steps[1].DefaultProfileID == nil || *options.Steps[1].DefaultProfileID != "p2" {
			t.Fatalf("other steps must keep enterprise defaults: %+v", options.Steps[1])
		}
	})

	t.Run("missing binding surfaces NO_BINDING", func(t *testing.T) {
		env, loader := newSplitEnterpriseEnv(t)
		member := humanP(env.memberA)
		// Workspace bindings only cover p1/p2 for epic; the explicit p3 choice
		// has no effective binding.
		env.wsConfig.SetConfig(env.tenantA, env.wsA1, SplitWorkspaceConfig{
			DefaultAgents: map[string]string{},
			Bindings: map[string]map[string]string{
				SplitKindEpic:  {"p1": env.agent1, "p2": env.agent2},
				SplitKindStory: {"p1": env.agent1, "p2": env.agent2, "p3": env.agent3},
				SplitKindIssue: {"p1": env.agent1, "p2": env.agent2, "p3": env.agent3},
			},
		})
		loader.SetPolicy(env.tenantA, env.wsA1, splitEnterprisePolicy(1,
			map[string]string{SplitKindEpic: "p3"},
			map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
		))
		req, _ := env.eligibleRequirement("missing binding", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
		epic := options.Steps[0]
		if len(epic.Profiles) != 0 || epic.DefaultProfileID != nil || epic.AgentAvailable {
			t.Fatalf("unbound profile exposed: %+v", epic)
		}
		if epic.Blocker == nil || epic.Blocker.Code != "NO_BINDING" || epic.AgentUnavailableReason != "NO_BINDING" {
			t.Fatalf("missing binding blocker = %+v", epic)
		}
		if !epic.ManualAllowed {
			t.Fatalf("manual fallback disabled: %+v", epic)
		}
		genBefore := len(env.gen.Calls())
		create := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
			splitExternalStepJSON(SplitKindEpic, "p3", env.agent3),
		}, member)
		if create.Code != http.StatusForbidden {
			t.Fatalf("unbound create status = %d body=%s, want 403", create.Code, create.Body.String())
		}
		if len(env.gen.Calls()) != genBefore || env.batchCount() != 0 {
			t.Fatalf("unbound choice produced external work: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount())
		}
	})
}

func TestSplitEnterpriseOptionsUnavailableSafeReasons(t *testing.T) {
	for _, reason := range []string{"MISSING", "DISABLED", "POLICY_DENIED", "NO_SECRET", "INVALID"} {
		t.Run(reason, func(t *testing.T) {
			env, loader := newSplitEnterpriseEnv(t)
			member := humanP(env.memberA)
			loader.SetPolicy(env.tenantA, env.wsA1, SplitWorkspaceModelPolicy{
				Available: false, UnavailableReason: reason, ChoiceRev: 0, PolicyRev: 1,
			})
			req, _ := env.eligibleRequirement("unavailable "+reason, nil)
			rec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("options status = %d body=%s", rec.Code, rec.Body.String())
			}
			options := splitDecodeOptionsData(t, rec)
			if options.Executor != SplitExecutorExternal {
				t.Fatalf("executor = %q, want external unavailable projection", options.Executor)
			}
			for i, step := range options.Steps {
				if len(step.Profiles) != 0 || step.DefaultProfileID != nil || step.AgentAvailable {
					t.Fatalf("step[%d] exposed data while unavailable: %+v", i, step)
				}
				if step.Blocker == nil || step.Blocker.Code != reason || step.AgentUnavailableReason != reason {
					t.Fatalf("step[%d] safe reason = %+v / %q, want %s", i, step.Blocker, step.AgentUnavailableReason, reason)
				}
				if !step.ManualAllowed {
					t.Fatalf("step[%d] manual fallback disabled: %+v", i, step)
				}
			}
			splitAssertNoAdminFields(t, "unavailable options", rec.Body.String())

			genBefore := len(env.gen.Calls())
			create := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
				splitExternalStepJSON(SplitKindEpic, "p1", env.agent1),
			}, member)
			if create.Code != http.StatusServiceUnavailable {
				t.Fatalf("unavailable create status = %d body=%s, want 503", create.Code, create.Body.String())
			}
			if !strings.Contains(create.Body.String(), SplitCodeLLMUnavailable) {
				t.Fatalf("unavailable create error = %s, want %s", create.Body.String(), SplitCodeLLMUnavailable)
			}
			splitAssertNoAdminFields(t, "unavailable create error", create.Body.String())
			if len(env.gen.Calls()) != genBefore || env.batchCount() != 0 {
				t.Fatalf("unavailable config produced external work: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount())
			}
		})
	}
}

func TestSplitEnterpriseDeletedChoiceNeverAutoSelectsAndRejectsGeneration(t *testing.T) {
	env, loader := newSplitEnterpriseEnv(t)
	member := humanP(env.memberA)
	loader.SetPolicy(env.tenantA, env.wsA1, splitEnterprisePolicy(1,
		map[string]string{SplitKindEpic: "p1"},
		map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
	))
	req, _ := env.eligibleRequirement("deleted choice", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	batch := splitDecodeBatch(t, env.createExternalRec(req, options.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", env.agent1),
	}, member), http.StatusAccepted)
	if batch.Steps[0].PolicyRev != 2 {
		t.Fatalf("initial policy rev = %d, want 2", batch.Steps[0].PolicyRev)
	}

	// Remove p1 from the tenant profile catalog while the explicit choice still
	// points at it. The step must not fall back to the enterprise default and
	// generation with the old binding must be refused without external calls.
	cfgWithoutP1 := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	cfgWithoutP1.Profiles = []splitllm.Profile{cfgWithoutP1.Profiles[1], cfgWithoutP1.Profiles[2]}
	cfgWithoutP1.Normalize()
	*env.localCfg = cfgWithoutP1
	env.state = splitllm.NewMemoryStateStore(splitllm.SharedState{
		Enabled: true, Generation: cfgWithoutP1.Generation, Digest: cfgWithoutP1.Digest(), Rev: 4,
	}, env.recorder)
	env.adapter.State = env.state

	optionsAfter := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	epic := optionsAfter.Steps[0]
	if len(epic.Profiles) != 0 || epic.DefaultProfileID != nil || epic.AgentAvailable {
		t.Fatalf("deleted choice was auto-selected: %+v", epic)
	}
	if epic.Blocker == nil || epic.Blocker.Code != "NO_ELIGIBLE_PROFILE" {
		t.Fatalf("deleted choice blocker = %+v", epic)
	}
	genBefore := len(env.gen.Calls())
	// Refresh-free generate (persisted snapshot path) with the old binding.
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", member,
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), "1"))
	if genRec.Code < 400 {
		t.Fatalf("generate with deleted choice status = %d body=%s, want rejection", genRec.Code, genRec.Body.String())
	}
	// Explicit binding to the deleted choice is refused too.
	explicitRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", member,
		jsonBody(map[string]any{
			"step": SplitKindEpic,
			"binding": map[string]any{
				"profile_id": "p1", "agent_id": env.agent1, "generation": env.localCfg.Generation,
			},
		}),
		writeHeaders(uuid.NewString(), "1"))
	if explicitRec.Code < 400 {
		t.Fatalf("explicit generate with deleted choice status = %d body=%s, want rejection", explicitRec.Code, explicitRec.Body.String())
	}
	if len(env.gen.Calls()) != genBefore {
		t.Fatalf("deleted choice generation produced %d external calls", len(env.gen.Calls())-genBefore)
	}
}

func TestSplitEnterpriseChoiceChangeBumpsWorkspacePolicyRevOnly(t *testing.T) {
	env, loader := newSplitEnterpriseEnv(t)
	member := humanP(env.memberA)
	loader.SetPolicy(env.tenantA, env.wsA1, splitEnterprisePolicy(1,
		map[string]string{SplitKindEpic: "p1"},
		map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
	))
	// Another workspace of the same tenant keeps its own policy revision.
	loader.SetPolicy(env.tenantA, env.wsA2, splitEnterprisePolicy(1,
		nil,
		map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
	))
	req, _ := env.eligibleRequirement("choice policy bump", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	batch := splitDecodeBatch(t, env.createExternalRec(req, options.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", env.agent1),
	}, member), http.StatusAccepted)
	if batch.Steps[0].PolicyRev != 2 {
		t.Fatalf("initial workspace policy rev = %d, want 2", batch.Steps[0].PolicyRev)
	}
	job := env.jobFromBatch(t, batch.ID)
	if err := env.adapter.RevalidateSplitExternalCall(env.ctx, splitExtFacts(job), "send"); err != nil {
		t.Fatalf("initial revalidate send = %+v", err)
	}

	// Workspace A changes its choice to p2: only workspace A's choice revision
	// and policy revision advance; workspace B stays at policy rev 2.
	loader.SetPolicy(env.tenantA, env.wsA1, splitEnterprisePolicy(2,
		map[string]string{SplitKindEpic: "p2"},
		map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
	))
	policyB, perr := loader.LoadSplitWorkspaceModelPolicy(env.ctx, env.tenantA, env.wsA2)
	if perr != nil || policyB.PolicyRev != 2 || policyB.ChoiceRev != 1 {
		t.Fatalf("workspace B policy changed: %+v %+v", policyB, perr)
	}
	// The old binding snapshot is stale: send revalidation fails closed.
	if err := env.adapter.RevalidateSplitExternalCall(env.ctx, splitExtFacts(job), "send"); err == nil {
		t.Fatal("stale policy_rev binding passed send revalidation after choice change")
	}
	// Generate with the old persisted snapshot is refused; the new choice p2
	// must be selected explicitly.
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", member,
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), "1"))
	if genRec.Code < 400 {
		t.Fatalf("stale snapshot generate status = %d body=%s, want rejection", genRec.Code, genRec.Body.String())
	}
	// A new batch uses the new choice and the advanced workspace policy rev.
	optionsNew := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	if optionsNew.Steps[0].DefaultProfileID == nil || *optionsNew.Steps[0].DefaultProfileID != "p2" {
		t.Fatalf("new options default = %+v, want p2", optionsNew.Steps[0])
	}
	second := env.createExternalRec(req, optionsNew.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p2", env.agent2),
	}, member)
	if second.Code != http.StatusAccepted {
		t.Fatalf("new choice create status = %d body=%s", second.Code, second.Body.String())
	}
	batch2 := splitDecodeBatch(t, second, http.StatusAccepted)
	if batch2.Steps[0].PolicyRev != 3 {
		t.Fatalf("advanced workspace policy rev = %d, want 3", batch2.Steps[0].PolicyRev)
	}
}
