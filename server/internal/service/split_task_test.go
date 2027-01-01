package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	splitTestTenant    = "00000000-0000-4000-8000-000000000101"
	splitTestWorkspace = "00000000-0000-4000-8000-000000000102"
	splitTestProject   = "00000000-0000-4000-8000-000000000103"
	splitTestBatch     = "00000000-0000-4000-8000-000000000104"
	splitTestAttemptID = "00000000-0000-4000-8000-000000000105"
	splitTestAgent     = "00000000-0000-4000-8000-000000000106"
	splitTestInitiator = "00000000-0000-4000-8000-000000000107"
)

func splitTaskTestUUID(s string) pgtype.UUID {
	u, err := util.ParseUUID(s)
	if err != nil {
		panic(err)
	}
	return u
}

func splitTaskTestContext() SplitCandidateContext {
	return SplitCandidateContext{
		Type:         SplitCandidateContextType,
		TenantID:     splitTestTenant,
		WorkspaceID:  splitTestWorkspace,
		ScopeKind:    "project",
		ProjectID:    splitTestProject,
		ScopeKey:     splitTestProject,
		BatchID:      splitTestBatch,
		Step:         "story",
		Attempt:      1,
		AttemptID:    splitTestAttemptID,
		Input:        json.RawMessage(`{"source":{"title":"Add filter"},"parents":[]}`),
		Restrictions: SplitCandidateRequiredRestrictions(),
	}
}

func TestSplitCandidateContextRoundTripAndValidation(t *testing.T) {
	sc := splitTaskTestContext()
	raw, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	task := db.AgentTaskQueue{Context: raw}
	got, ok := ParseSplitCandidateContext(task)
	if !ok {
		t.Fatalf("valid context rejected: %s", raw)
	}
	if got.BatchID != sc.BatchID || got.Step != sc.Step || got.Attempt != sc.Attempt || got.AttemptID != sc.AttemptID {
		t.Fatalf("parsed context = %+v", got)
	}
	if got.Restrictions != SplitCandidateRequiredRestrictions() {
		t.Fatalf("restrictions = %+v", got.Restrictions)
	}
	if !TaskHasSplitCandidateContext(task) {
		t.Fatal("context type not detected")
	}

	// Issue-linked tasks and explicitly linked runs are never split tasks.
	linked := task
	linked.IssueID = splitTaskTestUUID(splitTestBatch)
	if _, ok := ParseSplitCandidateContext(linked); ok {
		t.Fatal("issue-linked split context accepted")
	}
	chatLinked := task
	chatLinked.ChatSessionID = splitTaskTestUUID(splitTestBatch)
	if _, ok := ParseSplitCandidateContext(chatLinked); ok {
		t.Fatal("chat-linked split context accepted")
	}

	valid := splitTaskTestContext()
	cases := []struct {
		name   string
		mutate func(*SplitCandidateContext)
	}{
		{"missing tenant", func(c *SplitCandidateContext) { c.TenantID = "" }},
		{"missing workspace", func(c *SplitCandidateContext) { c.WorkspaceID = "" }},
		{"invalid batch", func(c *SplitCandidateContext) { c.BatchID = "batch" }},
		{"invalid attempt id", func(c *SplitCandidateContext) { c.AttemptID = "attempt" }},
		{"invalid step", func(c *SplitCandidateContext) { c.Step = "requirement" }},
		{"zero attempt", func(c *SplitCandidateContext) { c.Attempt = 0 }},
		{"bad scope kind", func(c *SplitCandidateContext) { c.ScopeKind = "personal" }},
		{"project scope mismatch", func(c *SplitCandidateContext) { c.ProjectID = splitTestWorkspace }},
		{"workspace scope with project", func(c *SplitCandidateContext) { c.ScopeKind = "workspace"; c.ScopeKey = splitTestWorkspace }},
		{"tenant scope key mismatch", func(c *SplitCandidateContext) {
			c.ScopeKind = "tenant"
			c.ProjectID = ""
			c.ScopeKey = splitTestWorkspace
		}},
		{"wrong type", func(c *SplitCandidateContext) { c.Type = "quick_create" }},
		{"write token allowed", func(c *SplitCandidateContext) { c.Restrictions.WorkspaceWriteToken = true }},
		{"tools write allowed", func(c *SplitCandidateContext) { c.Restrictions.DisableToolsWrite = false }},
		{"network write allowed", func(c *SplitCandidateContext) { c.Restrictions.DisableNetworkWrite = false }},
		{"user proxy allowed", func(c *SplitCandidateContext) { c.Restrictions.DisableUserProxy = false }},
		{"input not read-only", func(c *SplitCandidateContext) { c.Restrictions.IsolatedReadOnlyInput = false }},
		{"invalid input json", func(c *SplitCandidateContext) { c.Input = json.RawMessage(`{"broken":`) }},
		{"oversized input", func(c *SplitCandidateContext) {
			c.Input = json.RawMessage(`{"x":"` + strings.Repeat("a", SplitCandidateMaxInputBytes) + `"}`)
		}},
	}
	for _, tc := range cases {
		ctx := valid
		tc.mutate(&ctx)
		if err := ctx.Validate(); err == nil {
			t.Errorf("%s Validate accepted, want error", tc.name)
		}
		raw, err := json.Marshal(ctx)
		if err != nil {
			// A tampered invalid input payload cannot even be marshaled back
			// into the stored JSON shape; Validate already rejected it.
			continue
		}
		if _, ok := ParseSplitCandidateContext(db.AgentTaskQueue{Context: raw}); ok {
			t.Errorf("%s accepted, want rejection", tc.name)
		}
	}
	// Raw context type detection still sees a malformed split payload so the
	// claim handler can fail closed instead of dispatching it generically.
	if !TaskHasSplitCandidateContext(db.AgentTaskQueue{Context: []byte(`{"type":"split_candidate"}`)}) {
		t.Fatal("malformed split context type not detected")
	}
}

func TestSplitCandidateEnqueueParamsValidation(t *testing.T) {
	p := SplitCandidateEnqueueParams{
		TenantID:        splitTestTenant,
		WorkspaceID:     splitTestWorkspace,
		ScopeKind:       "project",
		ProjectID:       splitTestProject,
		ScopeKey:        splitTestProject,
		BatchID:         splitTestBatch,
		Step:            "epic",
		Attempt:         1,
		AttemptID:       splitTestAttemptID,
		AgentID:         splitTestAgent,
		InitiatorUserID: splitTestInitiator,
		Input:           json.RawMessage(`{"source":{"title":"Add filter"}}`),
	}
	ctx, agentID, initiatorID, err := p.validate()
	if err != nil {
		t.Fatalf("validate valid params: %v", err)
	}
	if ctx.Type != SplitCandidateContextType || ctx.Restrictions != SplitCandidateRequiredRestrictions() {
		t.Fatalf("built context = %+v", ctx)
	}
	if util.UUIDToString(agentID) == "" || util.UUIDToString(initiatorID) == "" {
		t.Fatalf("ids = %v / %v", agentID, initiatorID)
	}
	// The built context must omit any write capability by construction.
	raw, _ := json.Marshal(ctx)
	for _, forbidden := range []string{`"workspace_write_token":true`, `"disable_tools_write":false`, `"disable_network_write":false`, `"disable_user_proxy":false`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("built context contains %s: %s", forbidden, raw)
		}
	}

	bad := []SplitCandidateEnqueueParams{
		func() SplitCandidateEnqueueParams { q := p; q.AgentID = "agent"; return q }(),
		func() SplitCandidateEnqueueParams { q := p; q.InitiatorUserID = "user"; return q }(),
		func() SplitCandidateEnqueueParams { q := p; q.Step = "story"; q.Attempt = -1; return q }(),
		func() SplitCandidateEnqueueParams { q := p; q.WorkspaceID = ""; return q }(),
		func() SplitCandidateEnqueueParams { q := p; q.Input = json.RawMessage(`not-json`); return q }(),
	}
	for i, q := range bad {
		if _, _, _, err := q.validate(); err == nil {
			t.Fatalf("bad params %d accepted", i)
		}
	}
}
