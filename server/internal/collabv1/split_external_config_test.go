package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

const (
	splitExtTemplateOne   = "template-one-body-secret"
	splitExtTemplateTwo   = "template-two-body-secret"
	splitExtTemplateThree = "template-three-body-secret"
	splitExtBaseURL       = "https://provider.example.test/v1"
	splitExtSecretRef     = "env:SPLIT_EXTERNAL_TEST_KEY"
)

func splitExternalTestConfig(t *testing.T, tenantID, workspaceID string) splitllm.Config {
	t.Helper()
	cfg := splitllm.Config{
		Enabled:                true,
		Environment:            "test",
		ProductionEgressPermit: true,
		ProviderControls: splitllm.ProviderControls{
			ToolsDisabled:              true,
			BrowsingDisabled:           true,
			CodeExecutionDisabled:      true,
			PersistentSessionsDisabled: true,
			DelegatedAnswersDisabled:   true,
		},
		TenantWhitelist:    []string{tenantID},
		WorkspaceWhitelist: []string{workspaceID},
		BaseURL:            splitExtBaseURL,
		SecretRef:          splitExtSecretRef,
		Generation:         3,
		Limits: splitllm.Limits{
			MaxConcurrency:                2,
			MaxRequestsPerMinute:          30,
			MaxCostPerCallMicros:          5000,
			MaxConcurrencyPerTenant:       2,
			MaxRequestsPerMinutePerTenant: 30,
			MaxCostPerTenantMicros:        1_000_000,
			CostWindowMinutes:             1,
		},
		Templates: []splitllm.Template{
			{ID: "tpl-one", Version: 1, Body: splitExtTemplateOne},
			{ID: "tpl-two", Version: 2, Body: splitExtTemplateTwo},
			{ID: "tpl-three", Version: 3, Body: splitExtTemplateThree},
		},
		Profiles: []splitllm.Profile{
			{ID: "p1", Label: "Profile one", Steps: []string{"epic", "story", "issue"}, Model: "model-one", TemplateID: "tpl-one", TemplateVersion: 1, TemplateDigest: splitllm.TemplateBodyDigest(splitExtTemplateOne), Enabled: true, MaxInputBytes: 4096, MaxOutputTokens: 1024, InputMicrosPerMillionTokens: 1000, OutputMicrosPerMillionTokens: 1000},
			{ID: "p2", Label: "Profile two", Steps: []string{"epic", "story", "issue"}, Model: "model-two", TemplateID: "tpl-two", TemplateVersion: 2, TemplateDigest: splitllm.TemplateBodyDigest(splitExtTemplateTwo), Enabled: true, MaxInputBytes: 8192, MaxOutputTokens: 2048, InputMicrosPerMillionTokens: 1000, OutputMicrosPerMillionTokens: 1000},
			{ID: "p3", Label: "Profile three", Steps: []string{"epic", "story", "issue"}, Model: "model-three", TemplateID: "tpl-three", TemplateVersion: 3, TemplateDigest: splitllm.TemplateBodyDigest(splitExtTemplateThree), Enabled: true, MaxInputBytes: 3072, MaxOutputTokens: 768, InputMicrosPerMillionTokens: 1000, OutputMicrosPerMillionTokens: 1000},
		},
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("external test config invalid: %v", err)
	}
	return cfg
}

func splitExternalDefaultWorkspaceConfig(agent1, agent2, agent3 string) SplitWorkspaceConfig {
	bindings := map[string]string{"p1": agent1, "p2": agent2, "p3": agent3}
	return SplitWorkspaceConfig{
		DefaultAgents:   map[string]string{},
		DefaultProfiles: map[string]string{SplitKindEpic: "p1", SplitKindStory: "p2", SplitKindIssue: "p3"},
		Bindings: map[string]map[string]string{
			SplitKindEpic:  cloneStringMap(bindings),
			SplitKindStory: cloneStringMap(bindings),
			SplitKindIssue: cloneStringMap(bindings),
		},
		BannedAgents: []string{},
		BannedGroups: []string{},
	}
}

type splitExternalRealEnv struct {
	*splitBatchTestEnv
	adapter   *SplitExternalConfigAdapter
	localCfg  *splitllm.Config
	localErr  error
	state     *splitllm.MemoryStateStore
	recorder  *splitllm.MemoryChangeRecorder
	wsConfig  *MemorySplitWorkspaceConfigReader
	agent1    string
	agent2    string
	agent3    string
	agent1Pos SplitAgentCandidate
	agent2Pos SplitAgentCandidate
	agent3Pos SplitAgentCandidate
}

type splitExternalRealOptions struct {
	mutateConfig func(*splitllm.Config)
	mutateState  func(*splitllm.SharedState)
	mutateWS     func(*SplitWorkspaceConfig)
	noAgents     bool
}

func newSplitExternalRealEnv(t *testing.T, opts ...splitExternalRealOptions) *splitExternalRealEnv {
	t.Helper()
	var opt splitExternalRealOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	wsConfig := NewMemorySplitWorkspaceConfigReader()
	env := &splitExternalRealEnv{wsConfig: wsConfig}
	env.splitBatchTestEnv = newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.WorkspaceConfig = wsConfig
	})
	cfg := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	env.agent1 = testUUID(t, 41001)
	env.agent2 = testUUID(t, 41002)
	env.agent3 = testUUID(t, 41003)
	env.agent1Pos = SplitAgentCandidate{ID: env.agent1, Name: "Author One", TenantID: env.tenantA, WorkspaceID: env.wsA1, ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true}
	env.agent2Pos = SplitAgentCandidate{ID: env.agent2, Name: "Author Two", TenantID: env.tenantA, WorkspaceID: env.wsA1, ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true}
	env.agent3Pos = SplitAgentCandidate{ID: env.agent3, Name: "Author Three", TenantID: env.tenantA, WorkspaceID: env.wsA1, ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true}
	if !opt.noAgents {
		env.agents.AddAgent(env.agent1Pos)
		env.agents.AddAgent(env.agent2Pos)
		env.agents.AddAgent(env.agent3Pos)
	}
	for _, agentID := range []string{env.agent1, env.agent2, env.agent3} {
		env.grantAgentStepPermissions(agentID)
	}
	wsCfg := splitExternalDefaultWorkspaceConfig(env.agent1, env.agent2, env.agent3)
	if opt.mutateWS != nil {
		opt.mutateWS(&wsCfg)
	}
	wsConfig.SetConfig(env.tenantA, env.wsA1, wsCfg)
	if opt.mutateConfig != nil {
		opt.mutateConfig(&cfg)
		cfg.Normalize()
	}
	state := splitllm.SharedState{Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4}
	if opt.mutateState != nil {
		opt.mutateState(&state)
	}
	env.localCfg = &cfg
	env.recorder = &splitllm.MemoryChangeRecorder{}
	env.state = splitllm.NewMemoryStateStore(state, env.recorder)
	localCfg := &env.localCfg
	env.adapter = NewSplitExternalConfigAdapter(SplitExternalConfigAdapter{
		LocalConfig: func() (splitllm.Config, error) {
			if env.localErr != nil {
				return splitllm.Config{}, env.localErr
			}
			return **localCfg, nil
		},
		State:          env.state,
		Authz:          env.rt.Authorizer(),
		Resolver:       env.svc.Resolver(),
		Guard:          env.svc.Guard(),
		Config:         wsConfig,
		Directory:      env.agents,
		IssueSupported: func() bool { return true },
		BannedAgents:   []string{testUUID(t, 47001), testUUID(t, 47002)},
		BannedGroups:   []string{testUUID(t, 47003)},
		Batches:        env.store,
		Now:            func() time.Time { return env.now },
	})
	env.svc.ExternalConfig = env.adapter
	env.svc.ExternalOptions = env.adapter
	env.svc.ExternalBindings = env.adapter
	return env
}

func (e *splitExternalRealEnv) grantAgentStepPermissions(agentID string) {
	e.dir.AddAgent(AgentRecord{
		ID: agentID, TenantID: e.tenantA, WorkspaceID: e.wsA1,
		ScopeType: "workspace", ScopeID: e.wsA1, ManagerUserID: e.memberA,
	})
	for _, action := range []Permission{PermEpicCreate, PermStoryCreate, PermStoryDispatch} {
		e.policies.Add(Policy{
			ID: uuid.NewString(), TenantID: e.tenantA, Scope: e.projAScope(),
			Action: action, SubjectKind: SubjectAgent, SubjectID: agentID, Effect: EffectAllow,
		})
	}
}

func (e *splitExternalRealEnv) addAuthorizedExternalAgent(agentID, name string, groups []string) {
	e.agents.AddAgent(SplitAgentCandidate{
		ID: agentID, Name: name, TenantID: e.tenantA, WorkspaceID: e.wsA1,
		ScopeType: "workspace", ScopeID: e.wsA1, LifecycleStatus: "active", Visibility: "workspace",
		RestrictedCapable: true, GroupIDs: groups,
	})
	e.grantAgentStepPermissions(agentID)
}

func (e *splitExternalRealEnv) createExternalRec(req RequirementRecord, snapshot string, steps []map[string]any, p *middleware.Principal) *httptest.ResponseRecorder {
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    snapshot,
		"steps":            steps,
		"include_children": false,
		"executor":         SplitExecutorExternal,
		"generation":       e.localCfg.Generation,
	}
	return e.do(http.MethodPost, APIPrefix+"/split/batches", p, jsonBody(body), writeHeaders(uuid.NewString(), ""))
}

func splitExternalStepJSON(kind, profileID, agentID string) map[string]any {
	step := map[string]any{"kind": kind}
	if profileID != "" {
		step["profile_id"] = profileID
	}
	if agentID != "" {
		step["agent_id"] = agentID
	}
	return step
}

func TestSplitExternalRealK1OptionsSelectionManualAndRefresh(t *testing.T) {
	env := newSplitExternalRealEnv(t)
	req, _ := env.eligibleRequirement("K1 real external profiles", nil)
	member := humanP(env.memberA)

	optionsRec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
	options := splitDecodeOptionsData(t, optionsRec)
	if options.Executor != SplitExecutorExternal || options.Generation != 3 {
		t.Fatalf("options executor/generation = %s/%d, want external/3", options.Executor, options.Generation)
	}
	if len(options.Steps) != 3 {
		t.Fatalf("options steps = %+v", options.Steps)
	}
	wantDefaults := map[string]struct{ profile, agent, model string }{
		SplitKindEpic:  {"p1", env.agent1, "model-one"},
		SplitKindStory: {"p2", env.agent2, "model-two"},
		SplitKindIssue: {"p3", env.agent3, "model-three"},
	}
	for _, step := range options.Steps {
		want, ok := wantDefaults[step.Kind]
		if !ok {
			t.Fatalf("unexpected step %q", step.Kind)
		}
		if step.DefaultProfileID == nil || *step.DefaultProfileID != want.profile {
			t.Fatalf("step %s default_profile_id = %v, want %s", step.Kind, step.DefaultProfileID, want.profile)
		}
		if step.DefaultAgentID == nil || *step.DefaultAgentID != want.agent {
			t.Fatalf("step %s default_agent_id = %v, want %s", step.Kind, step.DefaultAgentID, want.agent)
		}
		if !step.ManualAllowed || !step.AgentAvailable || step.Blocker != nil {
			t.Fatalf("step %s availability = %+v", step.Kind, step)
		}
		if len(step.Profiles) != 3 {
			t.Fatalf("step %s profiles = %+v", step.Kind, step.Profiles)
		}
		for i, profile := range step.Profiles {
			wantID := []string{"p1", "p2", "p3"}[i]
			wantAgent := []string{env.agent1, env.agent2, env.agent3}[i]
			if profile.ID != wantID || profile.AgentID != wantAgent || profile.Label == "" || profile.Model == "" || profile.TemplateVersion < 1 {
				t.Fatalf("step %s profile[%d] = %+v", step.Kind, i, profile)
			}
		}
	}
	raw := optionsRec.Body.String()
	for _, forbidden := range []string{splitExtBaseURL, splitExtSecretRef, splitExtTemplateOne, splitExtTemplateTwo, splitExtTemplateThree, "secret", "template_body", "api_key", "endpoint"} {
		if strings.Contains(strings.ToLower(raw), strings.ToLower(forbidden)) {
			t.Fatalf("options response leaks %q: %s", forbidden, raw)
		}
	}

	// Explicit non-default selection: epic -> p3, story -> p1, issue -> p2.
	explicitSteps := []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p3", env.agent3),
		splitExternalStepJSON(SplitKindStory, "p1", env.agent1),
		splitExternalStepJSON(SplitKindIssue, "p2", env.agent2),
	}
	createRec := env.createExternalRec(req, options.SnapshotHash, explicitSteps, member)
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("explicit create status = %d body=%s, want 202", createRec.Code, createRec.Body.String())
	}
	batch := splitDecodeBatch(t, createRec, http.StatusAccepted)
	if batch.Executor != SplitExecutorExternal || batch.Generation != 3 || batch.Status != SplitBatchStatusGenerating {
		t.Fatalf("explicit batch = %+v", batch)
	}
	wantProfiles := []string{"p3", "p1", "p2"}
	wantAgents := []string{env.agent3, env.agent1, env.agent2}
	wantModels := []string{"model-three", "model-one", "model-two"}
	wantDigests := []string{
		splitllm.TemplateBodyDigest(splitExtTemplateThree),
		splitllm.TemplateBodyDigest(splitExtTemplateOne),
		splitllm.TemplateBodyDigest(splitExtTemplateTwo),
	}
	if len(batch.Steps) != 3 || len(batch.Attempts) != 1 {
		t.Fatalf("explicit batch steps/attempts = %+v / %+v", batch.Steps, batch.Attempts)
	}
	for i, step := range batch.Steps {
		if step.ProfileID == nil || *step.ProfileID != wantProfiles[i] || step.AgentID == nil || *step.AgentID != wantAgents[i] {
			t.Fatalf("step[%d] binding = %+v", i, step)
		}
		if step.Generation != 3 || step.PolicyRev != 4 || step.Model != wantModels[i] || step.TemplateDigest != wantDigests[i] {
			t.Fatalf("step[%d] snapshot = %+v", i, step)
		}
	}
	attempt := batch.Attempts[0]
	if attempt.CallID == nil || !ValidUUID(*attempt.CallID) || attempt.RunID != nil || attempt.Status != SplitAttemptStatusPending {
		t.Fatalf("external attempt = %+v", attempt)
	}
	stored, rerr := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if rerr != nil || len(stored.Attempts) != 1 {
		t.Fatalf("stored batch = %+v, %+v", stored.Attempts, rerr)
	}
	storedAttempt := stored.Attempts[0]
	if storedAttempt.ProfileID != "p3" || storedAttempt.Model != "model-three" || storedAttempt.Generation != 3 ||
		storedAttempt.PolicyRev != 4 || storedAttempt.CallID == "" || storedAttempt.TaskID != "" || storedAttempt.RunID != "" {
		t.Fatalf("external attempt binding = %+v", storedAttempt)
	}

	// Refreshing options keeps the same generation and defaults; the batch keeps
	// the explicit selections.
	refreshed := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	if refreshed.Executor != SplitExecutorExternal || refreshed.Generation != 3 {
		t.Fatalf("refreshed options = %+v", refreshed)
	}
	if refreshed.Steps[0].DefaultProfileID == nil || *refreshed.Steps[0].DefaultProfileID != "p1" {
		t.Fatalf("refreshed default profile changed: %+v", refreshed.Steps[0])
	}
	getRec := env.do(http.MethodGet, splitBatchPath(batch.ID), member, "", nil)
	got := splitDecodeBatch(t, getRec, http.StatusOK)
	if got.Steps[0].ProfileID == nil || *got.Steps[0].ProfileID != "p3" || got.Steps[2].ProfileID == nil || *got.Steps[2].ProfileID != "p2" {
		t.Fatalf("refetched batch lost explicit selections: %+v", got.Steps)
	}

	// Explicit switch via generate after the first attempt fails.
	failed := env.markLatestAttemptFailed(t, batch.ID, SplitKindEpic)
	genBody := map[string]any{
		"step":     SplitKindEpic,
		"retry_of": 1,
		"binding":  map[string]any{"profile_id": "p1", "agent_id": env.agent1, "generation": 3},
	}
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", member, jsonBody(genBody), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", failed.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("explicit switch generate status = %d body=%s, want 202", genRec.Code, genRec.Body.String())
	}
	switched := splitDecodeBatch(t, genRec, http.StatusAccepted)
	if switched.Steps[0].ProfileID == nil || *switched.Steps[0].ProfileID != "p1" ||
		switched.Steps[0].AgentID == nil || *switched.Steps[0].AgentID != env.agent1 ||
		switched.Steps[0].Model != "model-one" || switched.Steps[0].Generation != 3 || switched.Steps[0].PolicyRev != 4 {
		t.Fatalf("switched step = %+v", switched.Steps[0])
	}
	if len(switched.Attempts) != 2 {
		t.Fatalf("attempts after switch = %d, want 2", len(switched.Attempts))
	}
	storedSwitched, serr := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if serr != nil || len(storedSwitched.Attempts) != 2 {
		t.Fatalf("stored switched batch = %+v, %+v", storedSwitched.Attempts, serr)
	}
	storedLast := storedSwitched.Attempts[len(storedSwitched.Attempts)-1]
	if storedLast.CallID == "" || storedLast.ProfileID != "p1" || storedLast.Model != "model-one" || storedLast.Generation != 3 {
		t.Fatalf("switched attempt = %+v", storedLast)
	}
	afterRefresh := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	if afterRefresh.Generation != 3 || afterRefresh.Steps[0].DefaultProfileID == nil || *afterRefresh.Steps[0].DefaultProfileID != "p1" {
		t.Fatalf("options after switch refresh = %+v", afterRefresh)
	}
	reswitched := splitDecodeBatch(t, env.do(http.MethodGet, splitBatchPath(batch.ID), member, "", nil), http.StatusOK)
	if reswitched.Steps[0].ProfileID == nil || *reswitched.Steps[0].ProfileID != "p1" {
		t.Fatalf("batch after refresh = %+v", reswitched.Steps[0])
	}

	// Tree edit cannot switch an external binding.
	treeBody := map[string]any{
		"nodes":            []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Epic via external")},
		"steps":            []SplitStep{{Kind: SplitKindEpic, ProfileID: strPtr("p2"), AgentID: strPtr(env.agent2)}},
		"include_children": false,
	}
	treeRec := env.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", member, jsonBody(treeBody), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", reswitched.Rev)))
	if treeRec.Code != http.StatusConflict {
		t.Fatalf("tree binding switch status = %d body=%s, want 409", treeRec.Code, treeRec.Body.String())
	}

	// Conflicting switch on an active attempt is rejected.
	activeBody := map[string]any{
		"step":    SplitKindEpic,
		"binding": map[string]any{"profile_id": "p2", "agent_id": env.agent2, "generation": 3},
	}
	activeRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", member, jsonBody(activeBody), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", reswitched.Rev)))
	if activeRec.Code != http.StatusConflict {
		t.Fatalf("active attempt switch status = %d body=%s, want 409", activeRec.Code, activeRec.Body.String())
	}

	// Manual double-empty selection returns 201 review with no external attempt.
	genBefore := len(env.gen.Calls())
	manualSteps := []map[string]any{{"kind": SplitKindEpic}, {"kind": SplitKindStory}}
	manualRec := env.createExternalRec(req, options.SnapshotHash, manualSteps, member)
	if manualRec.Code != http.StatusCreated {
		t.Fatalf("manual external create status = %d body=%s, want 201", manualRec.Code, manualRec.Body.String())
	}
	manualBatch := splitDecodeBatch(t, manualRec, http.StatusCreated)
	if manualBatch.Status != SplitBatchStatusReview || manualBatch.Executor != SplitExecutorExternal || manualBatch.Generation != 3 {
		t.Fatalf("manual external batch = %+v", manualBatch)
	}
	if len(manualBatch.Attempts) != 0 || len(env.gen.Calls()) != genBefore {
		t.Fatalf("manual external batch generated attempts=%d genCallsDiff=%d", len(manualBatch.Attempts), len(env.gen.Calls())-genBefore)
	}
	for _, step := range manualBatch.Steps {
		if step.ProfileID != nil || step.AgentID != nil {
			t.Fatalf("manual step not double-empty: %+v", step)
		}
	}

	// Old local agent-only request is rejected with a refresh hint.
	batchCount := env.batchCount()
	oldBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            []map[string]any{{"kind": SplitKindEpic, "agent_id": env.agent1}},
		"include_children": false,
	}
	oldRec := env.do(http.MethodPost, APIPrefix+"/split/batches", member, jsonBody(oldBody), writeHeaders(uuid.NewString(), ""))
	oldErr := assertError(t, oldRec, http.StatusConflict, CodeRevConflict)
	if oldErr.Field != "steps[0].profile_id" || !strings.Contains(strings.ToLower(oldErr.Message), "refresh split options") {
		t.Fatalf("old request error = %+v", oldErr)
	}
	externalAgentOnly := env.createExternalRec(req, options.SnapshotHash, []map[string]any{{"kind": SplitKindEpic, "agent_id": env.agent1}}, member)
	extErr := assertError(t, externalAgentOnly, http.StatusConflict, CodeRevConflict)
	if extErr.Field != "steps[0].profile_id" {
		t.Fatalf("external agent-only error = %+v", extErr)
	}
	if env.batchCount() != batchCount || len(env.gen.Calls()) != genBefore {
		t.Fatalf("rejected old requests created work: batches=%d genCalls=%d", env.batchCount()-batchCount, len(env.gen.Calls())-genBefore)
	}
}

func TestSplitExternalRealK2RefusalMatrixZeroEgress(t *testing.T) {
	type matrixCase struct {
		name         string
		opts         splitExternalRealOptions
		after        func(*splitExternalRealEnv)
		principal    string // member | guest | outsider
		steps        func(*splitExternalRealEnv) []map[string]any
		wantStatus   int
		wantCode     string
		wantField    string
		optStatus    int
		checkOptions func(*testing.T, SplitOptionsResponse)
	}
	cases := []matrixCase{
		{
			name:       "unconfigured config error",
			after:      func(e *splitExternalRealEnv) { e.localErr = errors.New("splitllm configuration missing or invalid") },
			principal:  "member",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   SplitCodeLLMUnavailable,
			optStatus:  http.StatusServiceUnavailable,
		},
		{
			name: "disabled shared flag",
			opts: splitExternalRealOptions{mutateState: func(s *splitllm.SharedState) {
				*s = splitllm.SharedState{Enabled: false, Generation: 0, Digest: "", Rev: 1}
			}},
			principal:  "member",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   SplitCodeLLMUnavailable,
			optStatus:  http.StatusOK,
			checkOptions: func(t *testing.T, opt SplitOptionsResponse) {
				if opt.Executor != SplitExecutorLocal || opt.Generation != 0 {
					t.Fatalf("disabled options executor/generation = %s/%d", opt.Executor, opt.Generation)
				}
			},
		},
		{
			name: "missing production egress permit",
			opts: splitExternalRealOptions{mutateConfig: func(c *splitllm.Config) {
				c.ProductionEgressPermit = false
			}},
			principal:  "member",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   SplitCodeLLMUnavailable,
			optStatus:  http.StatusServiceUnavailable,
		},
		{
			name: "missing limits validation failure",
			opts: splitExternalRealOptions{mutateConfig: func(c *splitllm.Config) {
				c.Limits.MaxConcurrency = 0
			}},
			principal:  "member",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   SplitCodeLLMUnavailable,
			optStatus:  http.StatusServiceUnavailable,
		},
		{
			name: "workspace not whitelisted",
			opts: splitExternalRealOptions{mutateConfig: func(c *splitllm.Config) {
				c.WorkspaceWhitelist = []string{testUUID(t, 777)}
			}},
			principal:  "member",
			wantStatus: http.StatusForbidden,
			wantCode:   CodeRoleForbidden,
			optStatus:  http.StatusOK,
			checkOptions: func(t *testing.T, opt SplitOptionsResponse) {
				if opt.Executor != SplitExecutorExternal || opt.Generation != 3 {
					t.Fatalf("non-whitelisted options mode = %+v", opt)
				}
				for _, step := range opt.Steps {
					if len(step.Profiles) != 0 || step.Blocker == nil || step.Blocker.Code != "NO_ELIGIBLE_PROFILE" || !step.ManualAllowed {
						t.Fatalf("non-whitelisted step = %+v", step)
					}
				}
			},
		},
		{
			name: "banned individual agent",
			opts: splitExternalRealOptions{mutateWS: func(ws *SplitWorkspaceConfig) {
				ws.BannedAgents = []string{testUUID(t, 41001)}
			}},
			principal:  "member",
			wantStatus: http.StatusForbidden,
			wantCode:   CodeRoleForbidden,
			optStatus:  http.StatusOK,
			checkOptions: func(t *testing.T, opt SplitOptionsResponse) {
				if opt.Steps[0].DefaultProfileID != nil {
					t.Fatalf("banned default profile still selected: %+v", opt.Steps[0])
				}
				if len(opt.Steps[0].Profiles) != 2 || opt.Steps[0].Profiles[0].ID == "p1" || opt.Steps[0].Profiles[1].ID == "p1" {
					t.Fatalf("banned agent profile listed: %+v", opt.Steps[0].Profiles)
				}
			},
		},
		{
			name: "banned group",
			after: func(e *splitExternalRealEnv) {
				groupID := testUUID(t, 42001)
				agent := e.agent1Pos
				agent.GroupIDs = []string{groupID}
				e.agents.AddAgent(agent)
				wsCfg := splitExternalDefaultWorkspaceConfig(e.agent1, e.agent2, e.agent3)
				wsCfg.BannedGroups = []string{groupID}
				e.wsConfig.SetConfig(e.tenantA, e.wsA1, wsCfg)
			},
			principal:  "member",
			wantStatus: http.StatusForbidden,
			wantCode:   CodeRoleForbidden,
			optStatus:  http.StatusOK,
			checkOptions: func(t *testing.T, opt SplitOptionsResponse) {
				if len(opt.Steps[0].Profiles) != 2 {
					t.Fatalf("banned group profiles = %+v", opt.Steps[0].Profiles)
				}
			},
		},
		{
			name: "all profiles unqualified rejects generation",
			opts: splitExternalRealOptions{mutateWS: func(ws *SplitWorkspaceConfig) {
				ws.BannedAgents = []string{testUUID(t, 41001), testUUID(t, 41002), testUUID(t, 41003)}
			}},
			principal:  "member",
			wantStatus: http.StatusForbidden,
			wantCode:   CodeRoleForbidden,
			optStatus:  http.StatusOK,
			checkOptions: func(t *testing.T, opt SplitOptionsResponse) {
				for _, step := range opt.Steps {
					if len(step.Profiles) != 0 || step.DefaultProfileID != nil || step.Blocker == nil || step.Blocker.Code != "NO_ELIGIBLE_PROFILE" {
						t.Fatalf("unqualified step = %+v", step)
					}
				}
			},
		},
		{
			name:       "guest",
			principal:  "guest",
			wantStatus: http.StatusForbidden,
			wantCode:   CodeRoleForbidden,
			optStatus:  http.StatusOK,
			checkOptions: func(t *testing.T, opt SplitOptionsResponse) {
				for _, step := range opt.Steps {
					if len(step.Profiles) != 0 || step.DefaultProfileID != nil || step.Blocker == nil || step.Blocker.Code != "NO_ELIGIBLE_PROFILE" {
						t.Fatalf("guest step profiles = %+v", step)
					}
					if !step.ManualAllowed {
						t.Fatalf("guest manual fallback disabled: %+v", step)
					}
				}
			},
		},
		{
			name:       "cross tenant",
			principal:  "outsider",
			wantStatus: http.StatusNotFound,
			wantCode:   CodeNotFound,
			optStatus:  http.StatusNotFound,
		},
		{
			name: "tampered binding agent",
			steps: func(e *splitExternalRealEnv) []map[string]any {
				return []map[string]any{splitExternalStepJSON(SplitKindEpic, "p1", e.agent2)}
			},
			principal:  "member",
			wantStatus: http.StatusForbidden,
			wantCode:   CodeRoleForbidden,
			optStatus:  http.StatusOK,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			env := newSplitExternalRealEnv(t, tc.opts)
			if tc.after != nil {
				tc.after(env)
			}
			req, _ := env.eligibleRequirement("K2 refusal "+tc.name, nil)
			member := humanP(env.memberA)
			principal := member
			switch tc.principal {
			case "guest":
				principal = humanP(env.guestA)
			case "outsider":
				principal = humanP(env.outsiderB)
			}
			genBefore := len(env.gen.Calls())
			batchBefore := env.batchCount()

			optionsRec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), principal, "", nil)
			if optionsRec.Code != tc.optStatus {
				t.Fatalf("options status = %d body=%s, want %d", optionsRec.Code, optionsRec.Body.String(), tc.optStatus)
			}
			if tc.optStatus == http.StatusOK {
				options := splitDecodeOptionsData(t, optionsRec)
				if tc.checkOptions != nil {
					tc.checkOptions(t, options)
				}
			}
			steps := tc.steps
			if steps == nil {
				steps = func(e *splitExternalRealEnv) []map[string]any {
					return []map[string]any{splitExternalStepJSON(SplitKindEpic, "p1", e.agent1)}
				}
			}
			create := env.createExternalRec(req, "snapshot-hash", steps(env), principal)
			if create.Code != tc.wantStatus {
				t.Fatalf("create status = %d body=%s, want %d", create.Code, create.Body.String(), tc.wantStatus)
			}
			var e Error
			if err := json.Unmarshal(create.Body.Bytes(), &e); err != nil {
				t.Fatalf("error body is not JSON: %s", create.Body.String())
			}
			if e.Code != tc.wantCode {
				t.Fatalf("create code = %q body=%s, want %q", e.Code, create.Body.String(), tc.wantCode)
			}
			if tc.wantField != "" && e.Field != tc.wantField {
				t.Fatalf("create field = %q want %q body=%s", e.Field, tc.wantField, create.Body.String())
			}
			if len(env.gen.Calls()) != genBefore {
				t.Fatalf("refused request produced %d external generation calls", len(env.gen.Calls())-genBefore)
			}
			if env.batchCount() != batchBefore {
				t.Fatalf("refused request created %d batches", env.batchCount()-batchBefore)
			}
		})
	}
}

func TestSplitExternalRealProtectedDispatchTargetsAndSquads(t *testing.T) {
	h1 := testUUID(t, 43001)
	m1 := testUUID(t, 43002)
	squad := testUUID(t, 43003)
	env := newSplitExternalRealEnv(t, splitExternalRealOptions{
		mutateWS: func(ws *SplitWorkspaceConfig) {
			ws.Bindings[SplitKindEpic] = map[string]string{"p1": h1, "p2": m1, "p3": testUUID(t, 41003)}
		},
	})
	env.agents.AddAgent(SplitAgentCandidate{
		ID: h1, Name: "DSHarness Primary", TenantID: env.tenantA, WorkspaceID: env.wsA1,
		ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace",
		RestrictedCapable: true, GroupIDs: []string{squad},
	})
	env.agents.AddAgent(SplitAgentCandidate{
		ID: m1, Name: "Squad Mate", TenantID: env.tenantA, WorkspaceID: env.wsA1,
		ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace",
		RestrictedCapable: true, GroupIDs: []string{squad},
	})
	req, _ := env.eligibleRequirement("protected targets", nil)
	member := humanP(env.memberA)
	optionsRec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
	options := splitDecodeOptionsData(t, optionsRec)
	if len(options.Steps) != 3 {
		t.Fatalf("steps = %+v", options.Steps)
	}
	epic := options.Steps[0]
	if len(epic.Profiles) != 1 || epic.Profiles[0].ID != "p3" || epic.Profiles[0].AgentID != env.agent3 {
		t.Fatalf("epic profiles = %+v, want only p3 (protected target and its squad excluded)", epic.Profiles)
	}
	if epic.DefaultProfileID != nil {
		t.Fatalf("epic default profile = %v, want nil", *epic.DefaultProfileID)
	}
	// p2 and p3 still resolve on story where their bindings are not protected.
	story := options.Steps[1]
	if len(story.Profiles) != 3 {
		t.Fatalf("story profiles = %+v, want 3", story.Profiles)
	}
	genBefore := len(env.gen.Calls())
	for _, caseStep := range []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", h1),
		splitExternalStepJSON(SplitKindEpic, "p2", m1),
	} {
		rec := env.createExternalRec(req, "snapshot-hash", []map[string]any{caseStep}, member)
		assertError(t, rec, http.StatusForbidden, CodeRoleForbidden)
	}
	if len(env.gen.Calls()) != genBefore || env.batchCount() != 0 {
		t.Fatalf("protected targets caused egress: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount())
	}
}

func TestSplitExternalRealSubIssueUnsupported(t *testing.T) {
	env := newSplitExternalRealEnv(t)
	scope := env.projAScope()
	src := &SplitResolvedSource{
		Kind: SplitSourceStory, ID: testUUID(t, 44001), Rev: 1, Scope: scope,
		TemplateID: env.template.ID, Policy: DefaultSplitPolicyConfig(), PolicyRev: 1,
		ExistingPrimaryID: testUUID(t, 44002),
	}
	cfg := SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4}
	ident := env.human(env.memberA)
	resolved, err := env.adapter.ResolveSplitExternalOptions(env.ctx, ident, src, emptySplitWorkspaceConfig(), cfg)
	if err != nil {
		t.Fatalf("resolve options: %+v", err)
	}
	if len(resolved.Steps) != 1 || resolved.Steps[0].Kind != SplitKindSubIssue {
		t.Fatalf("sub-issue steps = %+v", resolved.Steps)
	}
	step := resolved.Steps[0]
	if len(step.Profiles) != 0 || step.DefaultProfileID != nil || !step.ManualAllowed ||
		step.AgentAvailable || step.Blocker == nil || step.Blocker.Code != "NO_ELIGIBLE_PROFILE" {
		t.Fatalf("external sub_issue profile must be unavailable with manual fallback: %+v", step)
	}
	// External create rejects sub_issue layers at validation.
	req := SplitBatchCreateRequest{
		Source:       SplitSource{Kind: SplitSourceStory, ID: testUUID(t, 44001), Rev: 1},
		SnapshotHash: "snapshot", Executor: SplitExecutorExternal, Generation: 3,
		Steps: []SplitStep{{Kind: SplitKindSubIssue}}, IncludeChildren: true,
		ExistingPrimary: strPtr(testUUID(t, 44002)),
	}
	if err := req.Validate(); err == nil || err.Field != "steps[0].kind" {
		t.Fatalf("external sub_issue create validation = %+v", err)
	}
}

func TestWorkspaceSplitConfigProfilesAndBindingsDecode(t *testing.T) {
	agentID := testUUID(t, 45001)
	raw := fmt.Sprintf(`{"default_profiles":{"epic":"p1","story":"p2","issue":"p3"},"bindings":{"epic":{"p1":%q},"story":{"p2":%q}},"banned_agents":[],"banned_groups":[]}`, agentID, agentID)
	cfg, err := DecodeSplitWorkspaceConfig([]byte(raw))
	if err != nil {
		t.Fatalf("decode workspace config: %+v", err)
	}
	if cfg.DefaultProfiles[SplitKindEpic] != "p1" || cfg.DefaultProfiles[SplitKindStory] != "p2" || cfg.DefaultProfiles[SplitKindIssue] != "p3" {
		t.Fatalf("default profiles = %+v", cfg.DefaultProfiles)
	}
	if cfg.Bindings[SplitKindEpic]["p1"] != agentID || cfg.Bindings[SplitKindStory]["p2"] != agentID {
		t.Fatalf("bindings = %+v", cfg.Bindings)
	}
	clone := cfg.Clone()
	clone.Bindings[SplitKindEpic]["p1"] = testUUID(t, 45002)
	clone.DefaultProfiles[SplitKindEpic] = "p9"
	if cfg.Bindings[SplitKindEpic]["p1"] != agentID || cfg.DefaultProfiles[SplitKindEpic] != "p1" {
		t.Fatalf("clone mutation leaked into original config")
	}
	invalid := []string{
		`{"default_profiles":{"sub_issue":"p1"}}`,
		`{"default_profiles":{"epic":""}}`,
		`{"default_profiles":{"epic":"bad profile"}}`,
		`{"bindings":{"sub_issue":{"p1":"` + agentID + `"}}}`,
		`{"bindings":{"epic":{"p1":"not-a-uuid"}}}`,
		`{"bindings":{"epic":{"":"` + agentID + `"}}}`,
		`{"bindings":{"epic":null}}`,
		`{"bindings":{"epic":{"p1":"` + agentID + `"}},"unknown":true}`,
	}
	for _, raw := range invalid {
		if _, err := DecodeSplitWorkspaceConfig([]byte(raw)); err == nil {
			t.Fatalf("invalid workspace config accepted: %s", raw)
		}
	}
	empty, err := DecodeSplitWorkspaceConfig([]byte(`{}`))
	if err != nil || empty.DefaultProfiles == nil || empty.Bindings == nil {
		t.Fatalf("empty workspace config = %+v, %+v", empty, err)
	}
}

// --- worker integration over the real adapter guard ---

type splitExtFakeInvoker struct {
	mu     sync.Mutex
	calls  int
	invoke func(context.Context, splitllm.Invocation) (splitllm.Result, error)
}

func (f *splitExtFakeInvoker) Invoke(ctx context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
	f.mu.Lock()
	f.calls++
	fn := f.invoke
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, inv)
	}
	return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}, nil
}

func (f *splitExtFakeInvoker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type splitExtFakeWriter struct {
	mu     sync.Mutex
	writes int
	jobs   []splitllm.Job
}

func (f *splitExtFakeWriter) WriteBack(_ context.Context, job splitllm.Job, _ splitllm.Result) error {
	f.mu.Lock()
	f.writes++
	f.jobs = append(f.jobs, job)
	f.mu.Unlock()
	return nil
}

func (f *splitExtFakeWriter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

type splitExtFakeSecrets struct{ value string }

func (f splitExtFakeSecrets) ResolveSecret(context.Context, string) (string, error) {
	if f.value == "" {
		return "", errors.New("secret is unavailable")
	}
	return f.value, nil
}

func splitExtFacts(job splitllm.Job) SplitExternalCallFacts {
	return SplitExternalCallFacts{
		TenantID: job.TenantID, WorkspaceID: job.WorkspaceID, ProjectID: job.ProjectID,
		BatchID: job.BatchID, AttemptID: job.AttemptID, CallID: job.CallID,
		Step: job.Step, Attempt: job.Attempt, ProfileID: job.ProfileID, AgentID: job.AgentID,
		Model: job.Model, TemplateDigest: job.TemplateDigest, Generation: job.Generation,
		PolicyRev: job.PolicyRev, SourceKind: job.SourceKind, SourceID: job.SourceID,
		SourceRev: job.SourceRev, SnapshotHash: job.SnapshotHash, BaselineID: job.BaselineID,
	}
}

func (e *splitExternalRealEnv) newExternalWorker(invoker *splitExtFakeInvoker, writer *splitExtFakeWriter) *splitllm.Worker {
	localCfg := &e.localCfg
	return splitllm.NewWorker(splitllm.WorkerOptions{
		LocalConfig: func() (splitllm.Config, error) {
			if e.localErr != nil {
				return splitllm.Config{}, e.localErr
			}
			return **localCfg, nil
		},
		State:   e.state,
		Secrets: splitExtFakeSecrets{value: "provider-secret"},
		Now:     func() time.Time { return e.now },
		Guard: splitllm.Guard{
			AuthorizeSend: func(ctx context.Context, job splitllm.Job) error {
				if err := e.adapter.RevalidateSplitExternalCall(ctx, splitExtFacts(job), "send"); err != nil {
					return fmt.Errorf("send denied: %s", err.Code)
				}
				return nil
			},
			AuthorizeWriteBack: func(ctx context.Context, job splitllm.Job) error {
				if err := e.adapter.RevalidateSplitExternalCall(ctx, splitExtFacts(job), "writeback"); err != nil {
					return fmt.Errorf("writeback denied: %s", err.Code)
				}
				return nil
			},
		},
		Invoker: invoker,
		Writer:  writer,
	})
}

func (e *splitExternalRealEnv) jobFromBatch(t *testing.T, batchID string) splitllm.Job {
	t.Helper()
	rec, err := e.store.GetBatch(e.ctx, e.tenantA, batchID)
	if err != nil {
		t.Fatalf("load batch %s: %+v", batchID, err)
	}
	if len(rec.Attempts) == 0 {
		t.Fatalf("batch %s has no attempts", batchID)
	}
	attempt := rec.Attempts[len(rec.Attempts)-1]
	step, ok := splitFindStep(rec.Steps, attempt.Step)
	if !ok || step.ProfileID == nil || step.AgentID == nil {
		t.Fatalf("step binding missing in batch %s", batchID)
	}
	return splitllm.Job{
		ID: uuid.NewString(), TenantID: rec.Scope.TenantID, WorkspaceID: rec.Scope.WorkspaceID,
		ProjectID: rec.Scope.ProjectID, BatchID: rec.ID, AttemptID: attempt.ID, CallID: attempt.CallID,
		SourceKind: rec.Source.Kind, SourceID: rec.Source.ID, SourceRev: rec.Source.Rev,
		BaselineID: rec.BaselineID, SnapshotHash: rec.SnapshotHash, Step: attempt.Step,
		Attempt: attempt.Attempt, Executor: SplitExecutorExternal, ProfileID: attempt.ProfileID,
		AgentID: attempt.AgentID, Generation: attempt.Generation, PolicyRev: attempt.PolicyRev,
		Model: attempt.Model, TemplateDigest: attempt.TemplateDigest, ActorID: rec.CreatedBy,
		Deadline: attempt.Deadline,
	}
}

func (e *splitExternalRealEnv) createExternalGenerating(t *testing.T, req RequirementRecord, snapshot string) SplitBatch {
	t.Helper()
	rec := e.createExternalRec(req, snapshot, []map[string]any{splitExternalStepJSON(SplitKindEpic, "p1", e.agent1)}, humanP(e.memberA))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create external batch status = %d body=%s", rec.Code, rec.Body.String())
	}
	return splitDecodeBatch(t, rec, http.StatusAccepted)
}

func TestSplitExternalRealGuardQueueRevocationNoSend(t *testing.T) {
	t.Run("binding revoked while queued", func(t *testing.T) {
		env := newSplitExternalRealEnv(t)
		req, _ := env.eligibleRequirement("queued binding revocation", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		batch := env.createExternalGenerating(t, req, options.SnapshotHash)
		job := env.jobFromBatch(t, batch.ID)
		// Revoke the bound Agent while the job is queued.
		archived := env.agent1Pos
		archived.Archived = true
		env.agents.AddAgent(archived)
		invoker, writer := &splitExtFakeInvoker{}, &splitExtFakeWriter{}
		worker := env.newExternalWorker(invoker, writer)
		err := worker.Process(env.ctx, job)
		if !errors.Is(err, splitllm.ErrSendDenied) {
			t.Fatalf("Process = %v, want ErrSendDenied", err)
		}
		if invoker.count() != 0 || writer.count() != 0 {
			t.Fatalf("revoked queued call egress invoker=%d writer=%d", invoker.count(), writer.count())
		}
	})
	t.Run("shared state disabled while queued", func(t *testing.T) {
		env := newSplitExternalRealEnv(t)
		req, _ := env.eligibleRequirement("queued state revocation", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		batch := env.createExternalGenerating(t, req, options.SnapshotHash)
		job := env.jobFromBatch(t, batch.ID)
		if _, err := env.state.Publish(env.ctx, splitllm.PublishRequest{
			Operator: "ops", ChangeSummary: "disable before send", Enabled: false,
			Generation: 3, Digest: env.localCfg.Digest(),
		}); err != nil {
			t.Fatalf("disable state: %v", err)
		}
		invoker, writer := &splitExtFakeInvoker{}, &splitExtFakeWriter{}
		worker := env.newExternalWorker(invoker, writer)
		if err := worker.Process(env.ctx, job); !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
		if invoker.count() != 0 || writer.count() != 0 {
			t.Fatalf("disabled queued call egress invoker=%d writer=%d", invoker.count(), writer.count())
		}
	})
}

func TestSplitExternalRealGuardInFlightRevocationNoAdoption(t *testing.T) {
	env := newSplitExternalRealEnv(t)
	req, _ := env.eligibleRequirement("in-flight revocation", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	batch := env.createExternalGenerating(t, req, options.SnapshotHash)
	job := env.jobFromBatch(t, batch.ID)
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	invoker := &splitExtFakeInvoker{invoke: func(ctx context.Context, _ splitllm.Invocation) (splitllm.Result, error) {
		close(started)
		select {
		case <-ctx.Done():
			close(canceled)
			return splitllm.Result{}, ctx.Err()
		case <-release:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"stale":true}`), UsageKnown: true, CostMicros: 1}, nil
		}
	}}
	writer := &splitExtFakeWriter{}
	worker := env.newExternalWorker(invoker, writer)
	done := make(chan error, 1)
	go func() { done <- worker.Process(env.ctx, job) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("invoker did not start")
	}
	if _, err := env.state.Publish(env.ctx, splitllm.PublishRequest{
		Operator: "ops-oncall", ChangeSummary: "disable external split during in-flight call", Enabled: false,
		Generation: 3, Digest: env.localCfg.Digest(),
	}); err != nil {
		t.Fatalf("disable shared state: %v", err)
	}
	if err := worker.RefreshState(env.ctx); !errors.Is(err, splitllm.ErrRevoked) {
		t.Fatalf("RefreshState = %v, want ErrRevoked", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Process did not return after revocation")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight invocation was not cancelled")
	}
	if writer.count() != 0 {
		t.Fatalf("revoked in-flight result was adopted: writes=%d", writer.count())
	}
	records := env.recorder.Records()
	if len(records) != 1 || records[0].Operator != "ops-oncall" || !strings.Contains(records[0].ChangeSummary, "disable") {
		t.Fatalf("change record missing operator/summary: %+v", records)
	}
}

func TestSplitExternalRealGuardGenerationSwitchNotAdopted(t *testing.T) {
	env := newSplitExternalRealEnv(t)
	req, _ := env.eligibleRequirement("generation switch in-flight", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	batch := env.createExternalGenerating(t, req, options.SnapshotHash)
	job := env.jobFromBatch(t, batch.ID)
	started := make(chan struct{})
	release := make(chan struct{})
	invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		close(started)
		<-release
		return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"stale":true}`), UsageKnown: true, CostMicros: 1}, nil
	}}
	writer := &splitExtFakeWriter{}
	worker := env.newExternalWorker(invoker, writer)
	done := make(chan error, 1)
	go func() { done <- worker.Process(env.ctx, job) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("invoker did not start")
	}
	cfg4 := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	cfg4.Generation = 4
	cfg4.Normalize()
	if err := cfg4.Validate(); err != nil {
		t.Fatalf("cfg4 invalid: %v", err)
	}
	*env.localCfg = cfg4
	if _, err := env.state.Publish(env.ctx, splitllm.PublishRequest{
		Operator: "ops", ChangeSummary: "rotate model generation 4", Enabled: true,
		Generation: 4, Digest: cfg4.Digest(),
	}); err != nil {
		t.Fatalf("publish generation 4: %v", err)
	}
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, splitllm.ErrRevoked) && !errors.Is(err, splitllm.ErrStale) {
			t.Fatalf("Process = %v, want ErrRevoked or ErrStale", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Process did not return after generation switch")
	}
	if invoker.count() != 1 || writer.count() != 0 {
		t.Fatalf("switched generation result adoption invoker=%d writer=%d", invoker.count(), writer.count())
	}
	// Old generation batch generate without an explicit binding is rejected with a refresh hint.
	genAfter := len(env.gen.Calls())
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{
		"step": SplitKindEpic,
	}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", batch.Rev)))
	err := assertError(t, genRec, http.StatusConflict, CodeRevConflict)
	if err.Field != "binding.generation" {
		t.Fatalf("stale batch generate error = %+v", err)
	}
	if len(env.gen.Calls()) != genAfter {
		t.Fatalf("stale generation batch enqueued %d calls", len(env.gen.Calls())-genAfter)
	}
	// Refreshed options report the new generation.
	refreshed := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if refreshed.Executor != SplitExecutorExternal || refreshed.Generation != 4 {
		t.Fatalf("refreshed options after generation switch = %+v", refreshed)
	}
}

func TestSplitExternalRealOldLocalBatchZeroExternalSends(t *testing.T) {
	env := newSplitExternalRealEnv(t, splitExternalRealOptions{
		mutateState: func(s *splitllm.SharedState) {
			*s = splitllm.SharedState{Enabled: false, Generation: 0, Digest: "", Rev: 1}
		},
	})
	req, _ := env.eligibleRequirement("old local batch", nil)
	member := humanP(env.memberA)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	if options.Executor != SplitExecutorLocal || options.Generation != 0 {
		t.Fatalf("disabled options executor/generation = %s/%d", options.Executor, options.Generation)
	}
	createRec, localBatch := splitPostExternalBatch(t, env.splitBatchTestEnv, req, options.SnapshotHash, SplitExecutorLocal, 0, []map[string]any{
		{"kind": SplitKindEpic, "agent_id": env.agent1},
	})
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("local agent batch status = %d body=%s", createRec.Code, createRec.Body.String())
	}
	if localBatch.Executor != SplitExecutorLocal || localBatch.Generation != 0 || len(localBatch.Attempts) != 1 {
		t.Fatalf("local batch = %+v", localBatch)
	}
	if localBatch.Attempts[0].CallID != nil {
		t.Fatalf("local attempt carries external call id: %+v", localBatch.Attempts[0])
	}
	storedLocal, lerr := env.store.GetBatch(env.ctx, env.tenantA, localBatch.ID)
	if lerr != nil || len(storedLocal.Attempts) != 1 || storedLocal.Attempts[0].ProfileID != "" || storedLocal.Attempts[0].CallID != "" ||
		storedLocal.Attempts[0].Executor != SplitExecutorLocal || storedLocal.Attempts[0].Generation != 0 {
		t.Fatalf("local stored attempt carries external fields: %+v %+v", storedLocal.Attempts, lerr)
	}
	// Enable external execution after the old batch exists.
	cfgDigest := env.localCfg.Digest()
	if _, err := env.state.Publish(env.ctx, splitllm.PublishRequest{
		Operator: "ops", ChangeSummary: "enable external executor generation 3",
		Enabled: true, Generation: 3, Digest: cfgDigest,
	}); err != nil {
		t.Fatalf("enable external state: %v", err)
	}
	enabledOptions := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	if enabledOptions.Executor != SplitExecutorExternal || enabledOptions.Generation != 3 {
		t.Fatalf("enabled options = %+v", enabledOptions)
	}
	oldBatch := splitDecodeBatch(t, env.do(http.MethodGet, splitBatchPath(localBatch.ID), member, "", nil), http.StatusOK)
	if oldBatch.Executor != SplitExecutorLocal || oldBatch.Generation != 0 {
		t.Fatalf("old batch switched executor after external enable: %+v", oldBatch)
	}
	// Retrying the old local batch stays local and never enqueues external work.
	failed := env.markLatestAttemptFailed(t, localBatch.ID, SplitKindEpic)
	genRec := env.do(http.MethodPost, splitBatchPath(localBatch.ID)+"/generate", member, jsonBody(map[string]any{
		"step": SplitKindEpic, "retry_of": 1,
	}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", failed.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("old batch generate status = %d body=%s", genRec.Code, genRec.Body.String())
	}
	updated := splitDecodeBatch(t, genRec, http.StatusAccepted)
	if updated.Executor != SplitExecutorLocal || updated.Generation != 0 || len(updated.Attempts) != 2 {
		t.Fatalf("old batch after generate = %+v", updated)
	}
	for _, attempt := range updated.Attempts {
		if attempt.CallID != nil {
			t.Fatalf("old local batch attempt carries external call id: %+v", attempt)
		}
	}
	storedUpdated, uerr := env.store.GetBatch(env.ctx, env.tenantA, localBatch.ID)
	if uerr != nil || len(storedUpdated.Attempts) != 2 {
		t.Fatalf("stored updated local batch = %+v, %+v", storedUpdated.Attempts, uerr)
	}
	for _, attempt := range storedUpdated.Attempts {
		if attempt.Executor == SplitExecutorExternal || attempt.CallID != "" || attempt.ProfileID != "" || attempt.Generation != 0 || attempt.PolicyRev != 0 {
			t.Fatalf("old local batch attempt carries external fields: %+v", attempt)
		}
	}
	for _, call := range env.gen.Calls() {
		if splitExecutorOrDefault(call.Batch.Executor) != SplitExecutorLocal {
			t.Fatalf("old local batch called generator with executor %q", call.Batch.Executor)
		}
	}
	env.store.mu.Lock()
	for _, job := range env.store.state.jobs {
		if job.destination == SplitExternalGenerateOutboxDestination {
			env.store.mu.Unlock()
			t.Fatalf("old local batch created external outbox job: %+v", job.job)
		}
		if job.job.BatchID == localBatch.ID && job.job.Executor == SplitExecutorExternal {
			env.store.mu.Unlock()
			t.Fatalf("old local batch external job = %+v", job.job)
		}
	}
	env.store.mu.Unlock()
}

func TestSplitExternalBindingPrecedenceAndSharedAgent(t *testing.T) {
	agentExplicit := testUUID(t, 46001)
	agentPolicy := testUUID(t, 46002)
	agentDefault := testUUID(t, 46003)
	policyAgent := agentPolicy
	src := &SplitResolvedSource{Policy: SplitPolicyConfig{Agents: SplitPolicyAgents{Epic: &policyAgent}}}
	ws := SplitWorkspaceConfig{
		Bindings:      map[string]map[string]string{SplitKindEpic: {"p1": agentExplicit}},
		DefaultAgents: map[string]string{SplitKindEpic: agentDefault},
	}
	if got, ok := splitExternalBindingAgent(SplitKindEpic, "p1", src, ws); !ok || got != agentExplicit {
		t.Fatalf("explicit binding precedence = %q, %v", got, ok)
	}
	// Missing key continues to the policy agent.
	if got, ok := splitExternalBindingAgent(SplitKindEpic, "p2", src, ws); !ok || got != agentPolicy {
		t.Fatalf("policy agent precedence = %q, %v", got, ok)
	}
	// Present but invalid explicit value stops fallback (cannot bypass).
	ws.Bindings[SplitKindEpic]["p1"] = ""
	if got, ok := splitExternalBindingAgent(SplitKindEpic, "p1", src, ws); !ok || got != "" {
		t.Fatalf("invalid explicit binding fallback = %q, %v", got, ok)
	}
	// Invalid policy agent stops fallback rather than falling to default_agents.
	empty := ""
	src.Policy.Agents.Epic = &empty
	if got, ok := splitExternalBindingAgent(SplitKindEpic, "p2", src, ws); !ok || got != "" {
		t.Fatalf("invalid policy agent fallback = %q, %v", got, ok)
	}
	// With policy absent the workspace default applies, then nothing.
	src.Policy.Agents.Epic = nil
	if got, ok := splitExternalBindingAgent(SplitKindStory, "p2", src, SplitWorkspaceConfig{DefaultAgents: map[string]string{SplitKindStory: agentDefault}}); !ok || got != agentDefault {
		t.Fatalf("workspace default agent fallback = %q, %v", got, ok)
	}
	if _, ok := splitExternalBindingAgent(SplitKindStory, "p2", src, SplitWorkspaceConfig{}); ok {
		t.Fatalf("absent binding must not resolve")
	}

	// Multiple profiles may bind the same eligible Agent.
	env := newSplitExternalRealEnv(t, splitExternalRealOptions{
		mutateWS: func(ws *SplitWorkspaceConfig) {
			for _, step := range []string{SplitKindEpic, SplitKindStory, SplitKindIssue} {
				ws.Bindings[step] = map[string]string{"p1": testUUID(t, 41001), "p2": testUUID(t, 41001), "p3": testUUID(t, 41001)}
			}
		},
	})
	req, _ := env.eligibleRequirement("shared agent binding", nil)
	optionsRec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), humanP(env.memberA), "", nil)
	options := splitDecodeOptionsData(t, optionsRec)
	for _, step := range options.Steps {
		if len(step.Profiles) != 3 {
			t.Fatalf("shared agent step %s profiles = %+v", step.Kind, step.Profiles)
		}
		for _, profile := range step.Profiles {
			if profile.AgentID != testUUID(t, 41001) {
				t.Fatalf("shared agent profile %+v", profile)
			}
		}
	}
	createRec := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", testUUID(t, 41001)),
		splitExternalStepJSON(SplitKindStory, "p2", testUUID(t, 41001)),
		splitExternalStepJSON(SplitKindIssue, "p3", testUUID(t, 41001)),
	}, humanP(env.memberA))
	if createRec.Code != http.StatusAccepted {
		t.Fatalf("shared agent create status = %d body=%s", createRec.Code, createRec.Body.String())
	}
}

func TestSplitExternalStrictWorkspaceAndAgentStepPermissions(t *testing.T) {
	t.Run("same tenant other workspace tenant agent excluded and rejected", func(t *testing.T) {
		otherWorkspaceAgent := testUUID(t, 48001)
		env := newSplitExternalRealEnv(t, splitExternalRealOptions{
			mutateWS: func(ws *SplitWorkspaceConfig) {
				ws.Bindings[SplitKindEpic]["p1"] = otherWorkspaceAgent
			},
		})
		// The Agent is tenant-scoped in another workspace of the same tenant and
		// has delegate permission, so only the strict workspace filter excludes it.
		env.agents.AddAgent(SplitAgentCandidate{
			ID: otherWorkspaceAgent, Name: "Other Workspace Agent", TenantID: env.tenantA, WorkspaceID: env.wsA2,
			ScopeType: "tenant", ScopeID: env.tenantA, LifecycleStatus: "active", Visibility: "workspace",
			RestrictedCapable: true,
		})
		env.dir.AddAgent(AgentRecord{
			ID: otherWorkspaceAgent, TenantID: env.tenantA, WorkspaceID: env.wsA2,
			ScopeType: "tenant", ScopeID: env.tenantA, ManagerUserID: env.memberA,
		})
		for _, action := range []Permission{PermEpicCreate, PermStoryCreate, PermStoryDispatch} {
			env.policies.Add(Policy{
				ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
				Action: action, SubjectKind: SubjectAgent, SubjectID: otherWorkspaceAgent, Effect: EffectAllow,
			})
		}
		req, _ := env.eligibleRequirement("strict workspace tenant agent", nil)
		member := humanP(env.memberA)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
		epic := options.Steps[0]
		if len(epic.Profiles) != 2 {
			t.Fatalf("epic profiles = %+v, want p2 and p3", epic.Profiles)
		}
		for _, profile := range epic.Profiles {
			if profile.ID == "p1" || profile.AgentID == otherWorkspaceAgent {
				t.Fatalf("cross-workspace tenant agent listed in options: %+v", profile)
			}
		}
		genBefore := len(env.gen.Calls())
		batchBefore := env.batchCount()
		rec := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
			splitExternalStepJSON(SplitKindEpic, "p1", otherWorkspaceAgent),
		}, member)
		assertError(t, rec, http.StatusForbidden, CodeRoleForbidden)
		if len(env.gen.Calls()) != genBefore || env.batchCount() != batchBefore {
			t.Fatalf("cross-workspace tenant agent caused egress: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount()-batchBefore)
		}
	})

	t.Run("caller permitted but bound agent lacks step permission", func(t *testing.T) {
		noEpicAgent := testUUID(t, 48002)
		env := newSplitExternalRealEnv(t, splitExternalRealOptions{
			mutateWS: func(ws *SplitWorkspaceConfig) {
				ws.Bindings[SplitKindEpic]["p1"] = noEpicAgent
			},
		})
		env.agents.AddAgent(SplitAgentCandidate{
			ID: noEpicAgent, Name: "Story Only Agent", TenantID: env.tenantA, WorkspaceID: env.wsA1,
			ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace",
			RestrictedCapable: true,
		})
		env.dir.AddAgent(AgentRecord{
			ID: noEpicAgent, TenantID: env.tenantA, WorkspaceID: env.wsA1,
			ScopeType: "workspace", ScopeID: env.wsA1, ManagerUserID: env.memberA,
		})
		// The Agent may create stories/issues but has no epic.create grant.
		for _, action := range []Permission{PermStoryCreate, PermStoryDispatch} {
			env.policies.Add(Policy{
				ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
				Action: action, SubjectKind: SubjectAgent, SubjectID: noEpicAgent, Effect: EffectAllow,
			})
		}
		req, _ := env.eligibleRequirement("agent lacks step permission", nil)
		member := humanP(env.memberA)
		if caller, perr := env.rt.Authorizer().EffectiveScopePermission(env.ctx, env.human(env.memberA), PermEpicCreate, env.projAScope()); perr != nil || !caller {
			t.Fatalf("caller epic permission = %v, %+v", caller, perr)
		}
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
		epic := options.Steps[0]
		if len(epic.Profiles) != 2 || epic.DefaultProfileID != nil {
			t.Fatalf("epic options = %+v, want p1 excluded and no default", epic)
		}
		for _, profile := range epic.Profiles {
			if profile.ID == "p1" || profile.AgentID == noEpicAgent {
				t.Fatalf("unpermitted agent profile listed: %+v", profile)
			}
		}
		genBefore := len(env.gen.Calls())
		batchBefore := env.batchCount()
		rec := env.createExternalRec(req, options.SnapshotHash, []map[string]any{
			splitExternalStepJSON(SplitKindEpic, "p1", noEpicAgent),
		}, member)
		assertError(t, rec, http.StatusForbidden, CodeRoleForbidden)
		if len(env.gen.Calls()) != genBefore || env.batchCount() != batchBefore {
			t.Fatalf("unpermitted agent caused egress: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount()-batchBefore)
		}
	})

	t.Run("queued agent permission revocation no send", func(t *testing.T) {
		env := newSplitExternalRealEnv(t)
		req, _ := env.eligibleRequirement("queued agent permission revocation", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		batch := env.createExternalGenerating(t, req, options.SnapshotHash)
		job := env.jobFromBatch(t, batch.ID)
		env.policies.Add(Policy{
			ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
			Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agent1, Effect: EffectDeny,
		})
		invoker, writer := &splitExtFakeInvoker{}, &splitExtFakeWriter{}
		worker := env.newExternalWorker(invoker, writer)
		if err := worker.Process(env.ctx, job); !errors.Is(err, splitllm.ErrSendDenied) {
			t.Fatalf("Process = %v, want ErrSendDenied after agent permission revocation", err)
		}
		if invoker.count() != 0 || writer.count() != 0 {
			t.Fatalf("revoked queued agent permission egress invoker=%d writer=%d", invoker.count(), writer.count())
		}
	})

	t.Run("agent permission revoked before writeback not adopted", func(t *testing.T) {
		env := newSplitExternalRealEnv(t)
		req, _ := env.eligibleRequirement("writeback agent permission revocation", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		batch := env.createExternalGenerating(t, req, options.SnapshotHash)
		job := env.jobFromBatch(t, batch.ID)
		invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
			env.policies.Add(Policy{
				ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
				Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agent1, Effect: EffectDeny,
			})
			return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}, nil
		}}
		writer := &splitExtFakeWriter{}
		worker := env.newExternalWorker(invoker, writer)
		if err := worker.Process(env.ctx, job); !errors.Is(err, splitllm.ErrWriteBackDenied) {
			t.Fatalf("Process = %v, want ErrWriteBackDenied", err)
		}
		if invoker.count() != 1 || writer.count() != 0 {
			t.Fatalf("permission-revoked writeback invoker=%d writer=%d, want 1/0", invoker.count(), writer.count())
		}
	})
}

func TestSplitExternalProtectedTargetsStableIDsRenameAndMembership(t *testing.T) {
	protectedA := testUUID(t, 47001)
	protectedB := testUUID(t, 47002)
	protectedSquad := testUUID(t, 47003)
	dynamicSquad := testUUID(t, 47004)
	squadMate := testUUID(t, 47005)
	protectedSquadMate := testUUID(t, 47006)

	env := newSplitExternalRealEnv(t, splitExternalRealOptions{
		mutateWS: func(ws *SplitWorkspaceConfig) {
			ws.BannedAgents = []string{}
			ws.BannedGroups = []string{}
			ws.Bindings[SplitKindEpic] = map[string]string{"p1": protectedA, "p2": squadMate, "p3": testUUID(t, 41003)}
			ws.Bindings[SplitKindStory] = map[string]string{"p1": protectedB, "p2": protectedSquadMate, "p3": testUUID(t, 41003)}
		},
	})
	// Rename both protected Agents to innocuous names and give every candidate
	// full step permission so exclusion is proven by the fixed controlled ids
	// and current group recomputation, not by display names or lack of grants.
	env.addAuthorizedExternalAgent(protectedA, "Renamed Helper One", []string{dynamicSquad})
	env.addAuthorizedExternalAgent(protectedB, "Renamed Helper Two", []string{protectedSquad})
	env.addAuthorizedExternalAgent(squadMate, "Squad Mate", []string{dynamicSquad})
	env.addAuthorizedExternalAgent(protectedSquadMate, "Protected Squad Mate", []string{protectedSquad})

	req, _ := env.eligibleRequirement("stable protected targets", nil)
	member := humanP(env.memberA)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	epic := options.Steps[0]
	if len(epic.Profiles) != 1 || epic.Profiles[0].ID != "p3" || epic.Profiles[0].AgentID != testUUID(t, 41003) {
		t.Fatalf("epic profiles = %+v, want only p3 (renamed protected agent and derived squad excluded)", epic.Profiles)
	}
	story := options.Steps[1]
	if len(story.Profiles) != 1 || story.Profiles[0].ID != "p3" || story.Profiles[0].AgentID != testUUID(t, 41003) {
		t.Fatalf("story profiles = %+v, want only p3 (stable protected squad excluded)", story.Profiles)
	}

	// Explicitly clear any optional workspace exclusions; protected targets must
	// remain banned.
	emptyWS := splitExternalDefaultWorkspaceConfig(env.agent1, env.agent2, env.agent3)
	emptyWS.BannedAgents = []string{}
	emptyWS.BannedGroups = []string{}
	emptyWS.Bindings[SplitKindEpic] = map[string]string{"p1": protectedA, "p2": squadMate, "p3": testUUID(t, 41003)}
	emptyWS.Bindings[SplitKindStory] = map[string]string{"p1": protectedB, "p2": protectedSquadMate, "p3": testUUID(t, 41003)}
	env.wsConfig.SetConfig(env.tenantA, env.wsA1, emptyWS)

	baseAgent := testUUID(t, 41003)
	baseStep := func(kind string) map[string]any {
		return splitExternalStepJSON(kind, "p3", baseAgent)
	}
	genBefore := len(env.gen.Calls())
	for _, steps := range [][]map[string]any{
		{splitExternalStepJSON(SplitKindEpic, "p1", protectedA), baseStep(SplitKindStory), baseStep(SplitKindIssue)},
		{splitExternalStepJSON(SplitKindEpic, "p2", squadMate), baseStep(SplitKindStory), baseStep(SplitKindIssue)},
		{baseStep(SplitKindEpic), splitExternalStepJSON(SplitKindStory, "p1", protectedB), baseStep(SplitKindIssue)},
		{baseStep(SplitKindEpic), splitExternalStepJSON(SplitKindStory, "p2", protectedSquadMate), baseStep(SplitKindIssue)},
	} {
		rec := env.createExternalRec(req, options.SnapshotHash, steps, member)
		assertError(t, rec, http.StatusForbidden, CodeRoleForbidden)
	}
	if len(env.gen.Calls()) != genBefore || env.batchCount() != 0 {
		t.Fatalf("protected targets caused egress: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount())
	}

	// Membership change: the protected Agent leaves the derived squad. The
	// squad no longer contains a banned member, so squadMate becomes eligible
	// again while the protected Agents remain banned by stable id.
	env.agents.AddAgent(SplitAgentCandidate{
		ID: protectedA, Name: "Renamed Helper One", TenantID: env.tenantA, WorkspaceID: env.wsA1,
		ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace",
		RestrictedCapable: true,
	})
	afterMemberChange := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member)
	epicAfter := afterMemberChange.Steps[0]
	if len(epicAfter.Profiles) != 2 || epicAfter.Profiles[0].ID != "p2" || epicAfter.Profiles[1].ID != "p3" {
		t.Fatalf("epic profiles after membership change = %+v, want p2 and p3", epicAfter.Profiles)
	}
	// The protected Agent itself is still rejected even though its name is harmless.
	rec := env.createExternalRec(req, afterMemberChange.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p1", protectedA), baseStep(SplitKindStory), baseStep(SplitKindIssue),
	}, member)
	assertError(t, rec, http.StatusForbidden, CodeRoleForbidden)
	// The now-clean derived squad resolves normally.
	accepted := env.createExternalRec(req, afterMemberChange.SnapshotHash, []map[string]any{
		splitExternalStepJSON(SplitKindEpic, "p2", squadMate), baseStep(SplitKindStory), baseStep(SplitKindIssue),
	}, member)
	if accepted.Code != http.StatusAccepted {
		t.Fatalf("clean squad member create status = %d body=%s, want 202", accepted.Code, accepted.Body.String())
	}
	// Protected squad remains banned even after the protected member exits it.
	env.agents.AddAgent(SplitAgentCandidate{
		ID: protectedB, Name: "Renamed Helper Two", TenantID: env.tenantA, WorkspaceID: env.wsA1,
		ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active", Visibility: "workspace",
		RestrictedCapable: true, Archived: true,
	})
	stillStory := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, member).Steps[1]
	if len(stillStory.Profiles) != 1 || stillStory.Profiles[0].ID != "p3" {
		t.Fatalf("story profiles after protected member exit = %+v, want only p3", stillStory.Profiles)
	}
}

func TestSplitProtectedTargetsControlledSourceAndFailClosed(t *testing.T) {
	agentA, agentB, squad := testUUID(t, 47001), testUUID(t, 47002), testUUID(t, 47003)
	parsed, err := ParseSplitProtectedTargets(
		strings.ToUpper(agentB)+", "+agentA+","+agentA,
		squad,
	)
	if err != nil {
		t.Fatalf("parse protected targets: %v", err)
	}
	if len(parsed.AgentIDs) != 2 || parsed.AgentIDs[0] != agentA || parsed.AgentIDs[1] != agentB ||
		len(parsed.GroupIDs) != 1 || parsed.GroupIDs[0] != squad {
		t.Fatalf("parsed protected targets = %+v", parsed)
	}
	for _, tc := range []struct{ agents, groups string }{
		{"", squad},
		{agentA, squad},
		{agentA + "," + agentB, ""},
		{"not-a-uuid," + agentB, squad},
		{agentA + "," + agentB, "not-a-uuid"},
	} {
		if _, perr := ParseSplitProtectedTargets(tc.agents, tc.groups); perr == nil {
			t.Fatalf("invalid protected targets accepted: %+v", tc)
		}
	}
	t.Setenv(EnvSplitProtectedAgentIDs, agentA+","+agentB)
	t.Setenv(EnvSplitProtectedGroupIDs, squad)
	fromEnv, err := LoadSplitProtectedTargetsFromEnv()
	if err != nil || len(fromEnv.AgentIDs) != 2 || len(fromEnv.GroupIDs) != 1 {
		t.Fatalf("protected targets from env = %+v, %v", fromEnv, err)
	}
	t.Setenv(EnvSplitProtectedAgentIDs, "")
	t.Setenv(EnvSplitProtectedGroupIDs, "")
	if _, err := LoadSplitProtectedTargetsFromEnv(); err == nil {
		t.Fatalf("missing protected target env must fail closed")
	}

	// An adapter without controlled protected targets fails closed before
	// exposing external options or accepting a batch.
	for _, tc := range []struct {
		name   string
		mutate func(*splitExternalRealEnv)
	}{
		{"missing controlled ids", func(e *splitExternalRealEnv) { e.adapter.BannedAgents = nil; e.adapter.BannedGroups = nil }},
		{"loader error", func(e *splitExternalRealEnv) {
			e.adapter.ProtectedTargetsErr = errors.New("protected targets unavailable")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newSplitExternalRealEnv(t)
			req, _ := env.eligibleRequirement("protected config fail closed", nil)
			tc.mutate(env)
			member := humanP(env.memberA)
			optionsRec := env.do(http.MethodGet, splitOptionsPath(SplitSourceRequirement, req.ID, nil), member, "", nil)
			if optionsRec.Code != http.StatusServiceUnavailable {
				t.Fatalf("options status = %d body=%s, want 503", optionsRec.Code, optionsRec.Body.String())
			}
			genBefore, batchBefore := len(env.gen.Calls()), env.batchCount()
			createRec := env.createExternalRec(req, "snapshot-hash", []map[string]any{
				splitExternalStepJSON(SplitKindEpic, "p1", env.agent1),
			}, member)
			errBody := assertError(t, createRec, http.StatusServiceUnavailable, SplitCodeLLMUnavailable)
			if errBody.Code != SplitCodeLLMUnavailable {
				t.Fatalf("create error = %+v", errBody)
			}
			if len(env.gen.Calls()) != genBefore || env.batchCount() != batchBefore {
				t.Fatalf("unprotected adapter caused egress: gen=%d batches=%d", len(env.gen.Calls())-genBefore, env.batchCount()-batchBefore)
			}
		})
	}
}
