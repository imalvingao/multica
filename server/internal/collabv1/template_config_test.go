package collabv1

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func validTemplateConfig(t *testing.T) TemplateConfig {
	t.Helper()
	ownerID := testUUID(t, 700)
	cfg := TemplateConfig{
		Fields: []FieldDef{
			{Key: "estimate", Label: "Estimate", Type: "number", Default: float64(3)},
			{Key: "category", Label: "Category", Type: "select", Required: true, Options: []string{"feature", "bug"}},
			{Key: "tags", Label: "Tags", Type: "multiselect", Options: []string{"frontend", "backend"}},
			{Key: "reviewer", Label: "Reviewer", Type: "user"},
			{Key: "is_urgent", Label: "Urgent", Type: "boolean", Default: false},
			{Key: "due", Label: "Due", Type: "date", Default: "2026-12-31"},
		},
		States: []StateDef{
			{
				Code: "draft", Name: "Draft", Initial: true,
				EditableFields: []string{"title", "goal", "estimate", "category", "tags", "reviewer", "is_urgent", "due"},
				VisibleFields:  []string{"title", "goal", "estimate", "category", "tags", "reviewer", "is_urgent", "due"},
			},
			{
				Code: "baselined", Name: "Baselined", BaselineConfirmed: true,
				EditableFields: []string{"title"},
				VisibleFields:  []string{"title", "estimate"},
			},
			{
				Code: "done", Name: "Done", Terminal: true,
				EditableFields: []string{},
				VisibleFields:  []string{"title"},
			},
		},
		Edges: []EdgeDef{
			{
				From: "draft", To: "baselined", Label: "Submit baseline",
				RequiredFields: []string{"title", "category"},
				Defaults:       map[string]any{"estimate": float64(5), "tags": []any{"frontend"}, "is_urgent": false},
				EditableFields: []string{"title", "category", "estimate", "tags"},
			},
			{
				From: "baselined", To: "done", Label: "Finish",
				RequiredFields: []string{}, Defaults: map[string]any{},
				EditableFields:  []string{"title"},
				CommentRequired: true, HandoverRequired: true,
				ReceiverScope: &ReceiverScope{
					Kinds:   []string{"user", "agent"},
					Roles:   []string{"owner"},
					UserIDs: []string{ownerID},
				},
			},
		},
		Gates: []GateDef{
			{
				Stage: "baseline_review", Name: "Baseline review",
				Roles: []string{"reviewer"}, CountersignMode: "all",
				ReturnTo: "current",
			},
		},
		Acceptances: []AcceptanceDef{
			{
				Key: "final", Name: "Final acceptance", Kind: AcceptanceKindUserFinal,
				Roles: []string{"acceptor"}, Criteria: "All acceptance criteria verified.",
				EvidenceRequired: true, ReturnTo: "baseline_review",
			},
		},
	}
	return cfg
}

func TestTemplateConfigValidation(t *testing.T) {
	t.Run("valid configuration normalizes and validates", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("valid config rejected: %+v", err)
		}
		// Normalize is idempotent.
		before := cfg
		before.Fields = append([]FieldDef(nil), cfg.Fields...)
		cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("normalized config rejected after second Normalize: %+v", err)
		}
	})

	t.Run("normalize fills defaults and non-nil collections", func(t *testing.T) {
		cfg := TemplateConfig{
			Fields: []FieldDef{{Key: "num", Type: "number", Default: int64(3)}},
			Edges: []EdgeDef{{
				From: "a", To: "b",
				Defaults:      map[string]any{"num": int(2)},
				ReceiverScope: &ReceiverScope{},
			}},
			Gates: []GateDef{{Stage: "gate_one"}},
			Acceptances: []AcceptanceDef{{
				Key: "final", Kind: AcceptanceKindStage, Assignees: []string{testUUID(t, 701)}, Criteria: "ok",
			}},
		}
		cfg.Normalize()
		if cfg.States == nil || cfg.Fields == nil || cfg.Gates == nil || cfg.Acceptances == nil {
			t.Fatalf("nil top-level collection after Normalize: %+v", cfg)
		}
		f := cfg.Fields[0]
		if f.Label != "num" {
			t.Errorf("field label = %q, want key default", f.Label)
		}
		if f.Default != float64(3) {
			t.Errorf("field default = %#v, want float64(3)", f.Default)
		}
		e := cfg.Edges[0]
		if e.RequiredFields == nil || e.EditableFields == nil {
			t.Errorf("edge field slices must be non-nil: %+v", e)
		}
		if e.Defaults["num"] != float64(2) {
			t.Errorf("edge default = %#v, want float64(2)", e.Defaults["num"])
		}
		if e.ReceiverScope != nil {
			t.Errorf("empty receiver scope should normalize to nil: %+v", e.ReceiverScope)
		}
		g := cfg.Gates[0]
		if g.Name != "gate_one" || g.Enabled == nil || !*g.Enabled || g.SeparationOfDuties == nil || !*g.SeparationOfDuties {
			t.Errorf("gate defaults = %+v", g)
		}
		if g.CountersignMode != GateModeAll || g.ReturnTo != GateReturnCurrent || g.Roles == nil {
			t.Errorf("gate enum/collection defaults = %+v", g)
		}
		a := cfg.Acceptances[0]
		if a.Name != "final" || a.ReturnTo != AcceptanceReturnResubmit || a.Roles == nil {
			t.Errorf("acceptance defaults = %+v", a)
		}
	})

	invalid := []struct {
		name     string
		mutate   func(t *testing.T, cfg *TemplateConfig)
		field    string
		contains string
	}{
		{
			name: "field key reserved for builtin",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields = append(cfg.Fields, FieldDef{Key: "title", Label: "Title", Type: "text"})
			},
			field: "fields[6].key", contains: "reserved",
		},
		{
			name: "field key invalid format",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[0].Key = "Estimate!"
			},
			field: "fields[0].key", contains: "must match",
		},
		{
			name: "duplicate field key",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[1].Key = "estimate"
			},
			field: "fields[1].key", contains: "duplicate",
		},
		{
			name: "field type invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[0].Type = "currency"
			},
			field: "fields[0].type", contains: "field type",
		},
		{
			name: "select requires options",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[1].Options = nil
			},
			field: "fields[1].options", contains: "require non-empty options",
		},
		{
			name: "options rejected for non-select field",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[0].Options = []string{"one"}
			},
			field: "fields[0].options", contains: "only allowed",
		},
		{
			name: "duplicate select option",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[1].Options = []string{"feature", "feature"}
			},
			field: "fields[1].options[1]", contains: "duplicate option",
		},
		{
			name: "number default wrong type",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[0].Default = "three"
			},
			field: "fields[0].default", contains: "number",
		},
		{
			name: "date default wrong format",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[5].Default = "27-12-2026"
			},
			field: "fields[5].default", contains: "YYYY-MM-DD",
		},
		{
			name: "select default outside options",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[1].Default = "other"
			},
			field: "fields[1].default", contains: "configured options",
		},
		{
			name: "multiselect default wrong type",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Fields[2].Default = "frontend"
			},
			field: "fields[2].default", contains: "array",
		},
		{
			name: "fewer than two states",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States = cfg.States[:1]
			},
			field: "states", contains: "at least two states",
		},
		{
			name: "duplicate state code",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[1].Code = "draft"
			},
			field: "states[1].code", contains: "duplicate",
		},
		{
			name: "state code invalid format",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[0].Code = "Draft!"
			},
			field: "states[0].code", contains: "must match",
		},
		{
			name: "state name blank",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[0].Name = "  "
			},
			field: "states[0].name", contains: "required",
		},
		{
			name: "missing initial state",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[0].Initial = false
			},
			field: "states", contains: "exactly one initial",
		},
		{
			name: "multiple initial states",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[1].Initial = true
			},
			field: "states", contains: "exactly one initial",
		},
		{
			name: "missing baseline confirmed state",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[1].BaselineConfirmed = false
			},
			field: "states", contains: "exactly one baseline_confirmed",
		},
		{
			name: "initial cannot equal baseline confirmed",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[0].BaselineConfirmed = true
				cfg.States[1].BaselineConfirmed = false
			},
			field: "states", contains: "initial state cannot be the baseline_confirmed",
		},
		{
			name: "baseline confirmed cannot be terminal",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[1].Terminal = true
			},
			field: "states[1].baseline_confirmed", contains: "cannot be terminal",
		},
		{
			name: "initial cannot be terminal",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[0].Terminal = true
			},
			field: "states[0].terminal", contains: "cannot be terminal",
		},
		{
			name: "editable fields must be visible",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[1].VisibleFields = []string{"title"}
				cfg.States[1].EditableFields = []string{"title", "estimate"}
			},
			field: "states[1].editable_fields", contains: "must be visible",
		},
		{
			name: "state references unknown field",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States[0].VisibleFields = append(cfg.States[0].VisibleFields, "missing")
			},
			field: "states[0].visible_fields[8]", contains: "not a built-in or configured",
		},
		{
			name: "edges required",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges = nil
			},
			field: "edges", contains: "at least one transition edge",
		},
		{
			name: "edge from unknown state",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[0].From = "missing"
			},
			field: "edges[0].from", contains: "not defined",
		},
		{
			name: "edge to unknown state",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[1].To = "missing"
			},
			field: "edges[1].to", contains: "not defined",
		},
		{
			name: "edge self transition rejected",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[0].To = "draft"
			},
			field: "edges[0].to", contains: "self transitions",
		},
		{
			name: "edge from terminal state rejected",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges = append(cfg.Edges, EdgeDef{From: "done", To: "draft", RequiredFields: []string{}, EditableFields: []string{}})
			},
			field: "edges[2].from", contains: "terminal states",
		},
		{
			name: "duplicate transition edge rejected",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				dup := cfg.Edges[0]
				dup.RequiredFields = append([]string(nil), dup.RequiredFields...)
				dup.EditableFields = append([]string(nil), dup.EditableFields...)
				dup.Defaults = map[string]any{}
				cfg.Edges = append(cfg.Edges, dup)
			},
			field: "edges[2]", contains: "duplicate transition edge",
		},
		{
			name: "required fields must be editable",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[0].EditableFields = []string{"title"}
				cfg.Edges[0].RequiredFields = []string{"title", "category"}
			},
			field: "edges[0].required_fields", contains: "required fields must also be listed",
		},
		{
			name: "edge default unknown field",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[0].Defaults["missing"] = 1
			},
			field: "edges[0].defaults.missing", contains: "unknown field",
		},
		{
			name: "edge default wrong type",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[0].Defaults["estimate"] = "five"
			},
			field: "edges[0].defaults.estimate", contains: "number",
		},
		{
			name: "handover requires receiver kinds",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[1].ReceiverScope = nil
			},
			field: "edges[1].receiver_scope", contains: "required",
		},
		{
			name: "receiver scope rejected without handover",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[0].ReceiverScope = &ReceiverScope{Kinds: []string{"user"}}
			},
			field: "edges[0].receiver_scope", contains: "must be empty",
		},
		{
			name: "receiver kind invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[1].ReceiverScope.Kinds = []string{"team"}
			},
			field: "edges[1].receiver_scope.kinds", contains: "user or agent",
		},
		{
			name: "receiver role invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[1].ReceiverScope.Roles = []string{"Owner!"}
			},
			field: "edges[1].receiver_scope.roles[0]", contains: "role must match",
		},
		{
			name: "receiver user id invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Edges[1].ReceiverScope.UserIDs = []string{"not-a-uuid"}
			},
			field: "edges[1].receiver_scope.user_ids[0]", contains: "canonical UUID",
		},
		{
			name: "unreachable state rejected",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States = append(cfg.States, StateDef{Code: "orphan", Name: "Orphan", EditableFields: []string{"title"}, VisibleFields: []string{"title"}})
				cfg.Edges = append(cfg.Edges, EdgeDef{From: "orphan", To: "done", RequiredFields: []string{}, EditableFields: []string{"title"}})
			},
			field: "edges", contains: "state orphan is not reachable",
		},
		{
			name: "non-terminal state without outgoing edge",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.States = append(cfg.States, StateDef{Code: "stuck", Name: "Stuck", EditableFields: []string{"title"}, VisibleFields: []string{"title"}})
				cfg.Edges = append(cfg.Edges, EdgeDef{From: "draft", To: "stuck", RequiredFields: []string{}, EditableFields: []string{"title"}})
			},
			field: "edges", contains: "non-terminal state stuck has no outgoing transition",
		},
		{
			name: "duplicate gate stage",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				dup := cfg.Gates[0]
				cfg.Gates = append(cfg.Gates, dup)
			},
			field: "gates[1].stage", contains: "duplicate",
		},
		{
			name: "gate stage invalid format",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Gates[0].Stage = "bad stage"
			},
			field: "gates[0].stage", contains: "must match",
		},
		{
			name: "gate name blank",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Gates[0].Name = "  "
			},
			field: "gates[0].name", contains: "required",
		},
		{
			name: "gate countersign mode invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Gates[0].CountersignMode = "majority"
			},
			field: "gates[0].countersign_mode", contains: "all, any or sequential",
		},
		{
			name: "gate return target invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Gates[0].ReturnTo = "origin"
			},
			field: "gates[0].return_to", contains: "current or previous",
		},
		{
			name: "enabled gate requires roles",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Gates[0].Roles = nil
			},
			field: "gates[0].roles", contains: "at least one check role",
		},
		{
			name: "gate role invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Gates[0].Roles = []string{"Bad Role"}
			},
			field: "gates[0].roles[0]", contains: "role must match",
		},
		{
			name: "acceptance key invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Acceptances[0].Key = "Final!"
			},
			field: "acceptances[0].key", contains: "must match",
		},
		{
			name: "duplicate acceptance key",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				dup := cfg.Acceptances[0]
				cfg.Acceptances = append(cfg.Acceptances, dup)
			},
			field: "acceptances[1].key", contains: "duplicate",
		},
		{
			name: "acceptance kind invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Acceptances[0].Kind = "automatic"
			},
			field: "acceptances[0].kind", contains: "stage_acceptance, final_acceptance or user_final",
		},
		{
			name: "acceptance requires role or assignee",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Acceptances = append(cfg.Acceptances, AcceptanceDef{
					Key: "second", Kind: AcceptanceKindStage, Criteria: "ok",
				})
			},
			field: "acceptances[1]", contains: "at least one role or assignee",
		},
		{
			name: "acceptance assignee invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Acceptances[0].Assignees = []string{"bad"}
			},
			field: "acceptances[0].assignees[0]", contains: "canonical UUID",
		},
		{
			name: "acceptance criteria blank",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Acceptances[0].Criteria = "  "
			},
			field: "acceptances[0].criteria", contains: "required",
		},
		{
			name: "acceptance return target invalid",
			mutate: func(t *testing.T, cfg *TemplateConfig) {
				cfg.Acceptances[0].ReturnTo = "missing_stage"
			},
			field: "acceptances[0].return_to", contains: "resubmit or a configured gate stage",
		},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validTemplateConfig(t)
			cfg.Normalize()
			tc.mutate(t, &cfg)
			cfg.Normalize()
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("expected validation error at %s, got nil", tc.field)
			}
			if err.Code != CodeInvalidField || err.Status != 400 {
				t.Errorf("error = %+v, want 400 INVALID_FIELD", err)
			}
			if err.Field != tc.field {
				t.Errorf("error field = %q, want %q (message=%q)", err.Field, tc.field, err.Message)
			}
			if tc.contains != "" && !strings.Contains(err.Message, tc.contains) {
				t.Errorf("error message = %q, want substring %q", err.Message, tc.contains)
			}
		})
	}

	t.Run("disabled gate without roles is allowed", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		disabled := false
		cfg.Gates[0].Enabled = &disabled
		cfg.Gates[0].Roles = nil
		cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("disabled gate without roles rejected: %+v", err)
		}
	})

	t.Run("empty visible fields skips editable subset check", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		cfg.States[1].VisibleFields = nil
		cfg.States[1].EditableFields = []string{"title", "estimate"}
		cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("state with empty visible list rejected: %+v", err)
		}
	})

	t.Run("nil config rejected", func(t *testing.T) {
		var cfg *TemplateConfig
		err := cfg.Validate()
		if err == nil || err.Code != CodeInvalidField {
			t.Fatalf("nil config error = %+v, want 400 INVALID_FIELD", err)
		}
	})
}

func templateScope(t *testing.T, kind ScopeKind, tenant, workspace, project int) Scope {
	t.Helper()
	s := Scope{Kind: kind, TenantID: testUUID(t, tenant)}
	if workspace > 0 {
		s.WorkspaceID = testUUID(t, workspace)
	}
	if project > 0 {
		s.ProjectID = testUUID(t, project)
	}
	return s
}

func createTemplateRecord(t *testing.T, store TemplateStore, scope Scope, typ, name string, now time.Time) TemplateRecord {
	t.Helper()
	cfg := validTemplateConfig(t)
	rec := TemplateRecord{Scope: scope, Type: typ, Name: name}
	rec.ApplyTemplateConfig(cfg)
	created, err := store.Create(context.Background(), rec, testUUID(t, 900), now)
	if err != nil {
		t.Fatalf("Create(%s %s) error: %+v", scope.Kind, typ, err)
	}
	return created
}

func activateTemplateRecord(t *testing.T, store TemplateStore, rec TemplateRecord, now time.Time) TemplateRecord {
	t.Helper()
	active, err := store.UpdateState(context.Background(), rec.Scope.TenantID, rec.ID, rec.Rev, TemplateVersionDraft, TemplateVersionActive, testUUID(t, 900), now)
	if err != nil {
		t.Fatalf("activate template error: %+v", err)
	}
	return active
}

func TestMemoryTemplateStoreVersioningLifecycleAndIsolation(t *testing.T) {
	store := NewMemoryTemplateStore()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	actor := testUUID(t, 900)

	tenantA := templateScope(t, ScopeKindTenant, 1, 0, 0)
	tenantB := templateScope(t, ScopeKindTenant, 2, 0, 0)
	wsA1 := templateScope(t, ScopeKindWorkspace, 1, 10, 0)
	projA1 := templateScope(t, ScopeKindProject, 1, 10, 20)

	tenantReq1 := createTemplateRecord(t, store, tenantA, "requirement", "Tenant requirement", now)
	if tenantReq1.Version != 1 || tenantReq1.State != TemplateVersionDraft || tenantReq1.Rev != 1 {
		t.Fatalf("tenantReq1 = %+v, want version 1 draft rev 1", tenantReq1)
	}
	if !ValidUUID(tenantReq1.ID) || tenantReq1.CreatedBy != actor || tenantReq1.UpdatedBy != actor {
		t.Errorf("created metadata = %+v", tenantReq1)
	}
	if !tenantReq1.CreatedAt.Equal(now) || !tenantReq1.UpdatedAt.Equal(now) {
		t.Errorf("timestamps = %v/%v, want %v", tenantReq1.CreatedAt, tenantReq1.UpdatedAt, now)
	}

	wsReq1 := createTemplateRecord(t, store, wsA1, "requirement", "Workspace requirement", now)
	if wsReq1.Version != 1 {
		t.Errorf("workspace first version = %d, want 1", wsReq1.Version)
	}
	wsReq2 := createTemplateRecord(t, store, wsA1, "requirement", "Workspace requirement v2", now)
	if wsReq2.Version != 2 {
		t.Errorf("workspace second version = %d, want 2", wsReq2.Version)
	}
	wsBug1 := createTemplateRecord(t, store, wsA1, "bug", "Workspace bug", now)
	if wsBug1.Version != 1 {
		t.Errorf("workspace other type version = %d, want 1", wsBug1.Version)
	}
	projReq1 := createTemplateRecord(t, store, projA1, "requirement", "Project requirement", now)
	if projReq1.Version != 1 {
		t.Errorf("project first version = %d, want 1", projReq1.Version)
	}
	tenantBReq1 := createTemplateRecord(t, store, tenantB, "requirement", "Other tenant requirement", now)
	if tenantBReq1.Version != 1 {
		t.Errorf("other tenant first version = %d, want 1", tenantBReq1.Version)
	}

	// GetByID is global across tenants and validates IDs.
	got, err := store.GetByID(ctx, tenantBReq1.ID)
	if err != nil || got.Scope.TenantID != tenantB.TenantID {
		t.Fatalf("global GetByID = %+v, %+v", got, err)
	}
	for _, badID := range []string{"", "not-a-uuid", testUUID(t, 9999)} {
		if _, err := store.GetByID(ctx, badID); err == nil || err.Code != CodeNotFound {
			t.Errorf("GetByID(%q) = %+v, want 404", badID, err)
		}
	}

	// List filters by tenant, scope set, type, and state.
	allA, err := store.List(ctx, tenantA.TenantID, nil, "", nil)
	if err != nil || len(allA) != 5 {
		t.Fatalf("tenant A list = %d, %+v, want 5", len(allA), err)
	}
	for _, rec := range allA {
		if rec.Scope.TenantID != tenantA.TenantID {
			t.Errorf("tenant A list leaked %+v", rec)
		}
	}
	scoped, err := store.List(ctx, tenantA.TenantID, []Scope{projA1}, "requirement", []string{TemplateVersionDraft})
	if err != nil || len(scoped) != 1 || scoped[0].ID != projReq1.ID {
		t.Fatalf("scoped list = %+v, %+v", scoped, err)
	}
	typList, err := store.List(ctx, tenantA.TenantID, nil, "bug", nil)
	if err != nil || len(typList) != 1 || typList[0].ID != wsBug1.ID {
		t.Fatalf("type list = %+v, %+v", typList, err)
	}
	stateList, err := store.List(ctx, tenantA.TenantID, nil, "", []string{TemplateVersionActive})
	if err != nil || len(stateList) != 0 {
		t.Fatalf("active list = %+v, %+v, want empty", stateList, err)
	}

	// Draft updates increment rev and persist changes; stale rev and wrong tenant fail.
	updated, err := store.UpdateConfig(ctx, tenantA.TenantID, tenantReq1.ID, 1, "Renamed requirement", TemplateConfig{
		States: tenantReq1.TemplateConfig().States,
		Edges:  tenantReq1.TemplateConfig().Edges,
	}, actor, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("UpdateConfig draft error: %+v", err)
	}
	if updated.Rev != 2 || updated.Name != "Renamed requirement" || !updated.UpdatedAt.Equal(now.Add(time.Minute)) {
		t.Errorf("updated = %+v", updated)
	}
	if _, err := store.UpdateConfig(ctx, tenantA.TenantID, tenantReq1.ID, 1, "Stale", validTemplateConfig(t), actor, now); err == nil || err.Code != CodeRevConflict {
		t.Errorf("stale UpdateConfig error = %+v, want REV_CONFLICT", err)
	}
	if _, err := store.UpdateConfig(ctx, tenantB.TenantID, tenantReq1.ID, 2, "Wrong tenant", validTemplateConfig(t), actor, now); err == nil || err.Code != CodeNotFound {
		t.Errorf("cross-tenant UpdateConfig error = %+v, want NOT_FOUND", err)
	}

	// Returned records are copies; mutating them does not mutate the store.
	updated.States[0].Name = "Mutated"
	reloaded, err := store.GetByID(ctx, tenantReq1.ID)
	if err != nil || reloaded.States[0].Name != "Draft" {
		t.Errorf("store leaked mutable state: %+v, %+v", reloaded.States[0], err)
	}

	// Lifecycle: draft -> active makes the version immutable and non-draft.
	activated, err := store.UpdateState(ctx, tenantA.TenantID, tenantReq1.ID, 2, TemplateVersionDraft, TemplateVersionActive, actor, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("activate error: %+v", err)
	}
	if activated.State != TemplateVersionActive || activated.Rev != 3 {
		t.Errorf("activated = %+v", activated)
	}
	if _, err := store.UpdateConfig(ctx, tenantA.TenantID, tenantReq1.ID, 3, "Late edit", validTemplateConfig(t), actor, now); err == nil || err.Status != 422 || err.Code != CodeInvalidEdge {
		t.Errorf("active UpdateConfig error = %+v, want 422 INVALID_EDGE", err)
	}
	if _, err := store.UpdateState(ctx, tenantA.TenantID, tenantReq1.ID, 3, TemplateVersionDraft, TemplateVersionActive, actor, now); err == nil || err.Code != CodeInvalidEdge {
		t.Errorf("re-activate error = %+v, want INVALID_EDGE", err)
	}
	if _, err := store.UpdateState(ctx, tenantA.TenantID, tenantReq1.ID, 2, TemplateVersionDraft, TemplateVersionActive, actor, now); err == nil || err.Code != CodeInvalidEdge {
		t.Errorf("activate stale rev from active error = %+v, want INVALID_EDGE", err)
	}
	// Draft version can be archived.
	archived, err := store.UpdateState(ctx, tenantA.TenantID, wsReq1.ID, wsReq1.Rev, TemplateVersionDraft, TemplateVersionArchived, actor, now)
	if err != nil || archived.State != TemplateVersionArchived || archived.Rev != wsReq1.Rev+1 {
		t.Fatalf("archive error = %+v, state=%q", err, archived.State)
	}
	activeList, err := store.List(ctx, tenantA.TenantID, nil, "", []string{TemplateVersionActive})
	if err != nil || len(activeList) != 1 || activeList[0].ID != tenantReq1.ID {
		t.Fatalf("active list after lifecycle = %+v, %+v", activeList, err)
	}
	// Wrong rev while still draft returns rev conflict.
	if _, err := store.UpdateState(ctx, tenantA.TenantID, wsReq2.ID, wsReq2.Rev+5, TemplateVersionDraft, TemplateVersionActive, actor, now); err == nil || err.Code != CodeRevConflict {
		t.Errorf("activate wrong rev error = %+v, want REV_CONFLICT", err)
	}
}

func TestTemplateScopeChainAndEffectiveResolution(t *testing.T) {
	tenantA := templateScope(t, ScopeKindTenant, 1, 0, 0)
	tenantB := templateScope(t, ScopeKindTenant, 2, 0, 0)
	wsA1 := templateScope(t, ScopeKindWorkspace, 1, 10, 0)
	wsA2 := templateScope(t, ScopeKindWorkspace, 1, 11, 0)
	projA1 := templateScope(t, ScopeKindProject, 1, 10, 20)
	projA2 := templateScope(t, ScopeKindProject, 1, 10, 21)
	projB := templateScope(t, ScopeKindProject, 2, 12, 22)

	chain := ScopeChain(projA1)
	if len(chain) != 3 || chain[0] != projA1 || chain[1] != wsA1 || chain[2] != tenantA {
		t.Fatalf("project scope chain = %+v", chain)
	}
	wsChain := ScopeChain(wsA1)
	if len(wsChain) != 2 || wsChain[0] != wsA1 || wsChain[1] != tenantA {
		t.Fatalf("workspace scope chain = %+v", wsChain)
	}
	tenantChain := ScopeChain(tenantA)
	if len(tenantChain) != 1 || tenantChain[0] != tenantA {
		t.Fatalf("tenant scope chain = %+v", tenantChain)
	}

	store := NewMemoryTemplateStore()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	tenantReq1 := activateTemplateRecord(t, store, createTemplateRecord(t, store, tenantA, "requirement", "Tenant req v1", now), now)
	tenantReq2 := activateTemplateRecord(t, store, createTemplateRecord(t, store, tenantA, "requirement", "Tenant req v2", now), now)
	tenantBug1 := activateTemplateRecord(t, store, createTemplateRecord(t, store, tenantA, "bug", "Tenant bug v1", now), now)
	tenantEpicDraft := createTemplateRecord(t, store, tenantA, "epic", "Tenant epic draft", now)
	_ = tenantEpicDraft

	ws1Req1 := activateTemplateRecord(t, store, createTemplateRecord(t, store, wsA1, "requirement", "WS1 req v1", now), now)
	ws2Req1 := activateTemplateRecord(t, store, createTemplateRecord(t, store, wsA2, "requirement", "WS2 req v1", now), now)
	proj1Req1 := activateTemplateRecord(t, store, createTemplateRecord(t, store, projA1, "requirement", "Proj1 req v1", now), now)
	// Draft version in project does not override active project version.
	proj1Req2Draft := createTemplateRecord(t, store, projA1, "requirement", "Proj1 req v2 draft", now)
	// Archived project bug template does not override inherited tenant bug.
	proj1Bug := createTemplateRecord(t, store, projA1, "bug", "Proj1 bug archived", now)
	if _, err := store.UpdateState(ctx, projA1.TenantID, proj1Bug.ID, proj1Bug.Rev, TemplateVersionDraft, TemplateVersionArchived, testUUID(t, 900), now); err != nil {
		t.Fatalf("archive proj1 bug: %+v", err)
	}
	tenantBReq1 := activateTemplateRecord(t, store, createTemplateRecord(t, store, tenantB, "requirement", "Tenant B req v1", now), now)
	_ = tenantBReq1

	resolve := func(scope Scope) []EffectiveTemplate {
		records, err := store.List(ctx, scope.TenantID, ScopeChain(scope), "", []string{TemplateVersionActive})
		if err != nil {
			t.Fatalf("List(%v): %+v", scope, err)
		}
		return ResolveEffectiveTemplates(scope, records)
	}

	// Project scope: project override wins over workspace and tenant, and
	// shadowed entries list nearest wider scope first.
	projResolved := resolve(projA1)
	if len(projResolved) != 2 || projResolved[0].Template.Type != "bug" || projResolved[1].Template.Type != "requirement" {
		t.Fatalf("project1 resolved types = %+v", projResolved)
	}
	bugEff := projResolved[0]
	if bugEff.Template.ID != tenantBug1.ID || !bugEff.Inherited || bugEff.SourceScope != tenantA || len(bugEff.Shadowed) != 0 {
		t.Errorf("project1 bug effective = %+v", bugEff)
	}
	reqEff := projResolved[1]
	if reqEff.Template.ID != proj1Req1.ID || reqEff.Inherited || reqEff.SourceScope != projA1 {
		t.Errorf("project1 requirement effective = %+v", reqEff)
	}
	if len(reqEff.Shadowed) != 2 ||
		reqEff.Shadowed[0].Scope != wsA1 || reqEff.Shadowed[0].Version != 1 || reqEff.Shadowed[0].TemplateID != ws1Req1.ID ||
		reqEff.Shadowed[1].Scope != tenantA || reqEff.Shadowed[1].Version != 2 || reqEff.Shadowed[1].TemplateID != tenantReq2.ID {
		t.Errorf("project1 shadowed = %+v", reqEff.Shadowed)
	}
	_ = tenantReq1
	_ = proj1Req2Draft
	_ = ws2Req1

	// Sibling project inherits workspace override and shadows tenant.
	proj2Resolved := resolve(projA2)
	reqEff2 := proj2Resolved[1]
	if reqEff2.Template.ID != ws1Req1.ID || !reqEff2.Inherited || reqEff2.SourceScope != wsA1 {
		t.Errorf("project2 requirement effective = %+v", reqEff2)
	}
	if len(reqEff2.Shadowed) != 1 || reqEff2.Shadowed[0].Scope != tenantA || reqEff2.Shadowed[0].Version != 2 {
		t.Errorf("project2 shadowed = %+v", reqEff2.Shadowed)
	}

	// Workspace scope resolves only workspace -> tenant, never child projects.
	wsResolved := resolve(wsA1)
	if len(wsResolved) != 2 {
		t.Fatalf("workspace1 resolved = %+v", wsResolved)
	}
	wsReqEff := wsResolved[1]
	if wsReqEff.Template.ID != ws1Req1.ID || wsReqEff.Inherited || wsReqEff.SourceScope != wsA1 {
		t.Errorf("workspace1 requirement effective = %+v", wsReqEff)
	}
	if len(wsReqEff.Shadowed) != 1 || wsReqEff.Shadowed[0].Scope != tenantA || wsReqEff.Shadowed[0].Version != 2 {
		t.Errorf("workspace1 shadowed = %+v", wsReqEff.Shadowed)
	}

	// Workspace2 override stays isolated in scope; sibling workspace resolves
	// its own highest active version.
	ws2Resolved := resolve(wsA2)
	if len(ws2Resolved) != 2 || ws2Resolved[1].Template.ID != ws2Req1.ID {
		t.Errorf("workspace2 resolved = %+v", ws2Resolved)
	}

	// Tenant scope resolves only tenant active versions (highest version wins).
	tenantResolved := resolve(tenantA)
	if len(tenantResolved) != 2 || tenantResolved[0].Template.ID != tenantBug1.ID {
		t.Fatalf("tenant resolved = %+v", tenantResolved)
	}
	tenantReqEff := tenantResolved[1]
	if tenantReqEff.Template.ID != tenantReq2.ID || tenantReqEff.Inherited || tenantReqEff.SourceScope != tenantA {
		t.Errorf("tenant requirement effective = %+v", tenantReqEff)
	}

	// Other tenant sees only its own active templates.
	otherResolved := resolve(projB)
	if len(otherResolved) != 1 || otherResolved[0].Template.ID != tenantBReq1.ID || !otherResolved[0].Inherited {
		t.Errorf("projectB resolved = %+v", otherResolved)
	}
	for _, eff := range otherResolved {
		if eff.Template.Scope.TenantID != tenantB.TenantID {
			t.Errorf("tenant isolation violated: %+v", eff.Template)
		}
	}
}

func TestTemplateStoryStateLinkageValidation(t *testing.T) {
	t.Run("normalizes keys and values without preserving dirty keys", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		cfg.StoryStateLinkage = map[string]string{" done ": " active ", "in_progress": "active"}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("valid linkage rejected: %+v", err)
		}
		if len(cfg.StoryStateLinkage) != 2 || cfg.StoryStateLinkage["done"] != "active" || cfg.StoryStateLinkage["in_progress"] != "active" {
			t.Errorf("normalized linkage = %#v", cfg.StoryStateLinkage)
		}
		if _, exists := cfg.StoryStateLinkage[" done "]; exists {
			t.Errorf("dirty key preserved in %#v", cfg.StoryStateLinkage)
		}
	})

	t.Run("rejects more than 100 entries", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		cfg.StoryStateLinkage = map[string]string{}
		for i := 0; i <= maxStoryStateLinks; i++ {
			cfg.StoryStateLinkage[fmt.Sprintf("s%d", i)] = "done"
		}
		err := cfg.Validate()
		if err == nil || err.Code != CodeInvalidField || err.Field != "story_state_linkage" {
			t.Fatalf("over-limit linkage error = %+v", err)
		}
	})

	t.Run("rejects duplicate keys after trimming", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		cfg.StoryStateLinkage = map[string]string{"done": "active", " done ": "planned"}
		err := cfg.Validate()
		if err == nil || err.Code != CodeInvalidField || err.Field != "story_state_linkage" {
			t.Fatalf("duplicate normalized linkage error = %+v", err)
		}
	})

	t.Run("rejects invalid slugs", func(t *testing.T) {
		cfg := validTemplateConfig(t)
		cfg.StoryStateLinkage = map[string]string{"Done!": "active"}
		err := cfg.Validate()
		if err == nil || err.Code != CodeInvalidField || err.Field != "story_state_linkage" {
			t.Fatalf("invalid linkage error = %+v", err)
		}
	})
}
