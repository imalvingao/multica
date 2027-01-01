package collabv1

import (
	"encoding/json"
	"testing"
)

func TestPGSplitPolicyReaderIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	reader := NewPGSplitPolicyReader(pool)

	tenantA := pgActor(9001)
	tenantB := pgActor(9002)
	workspace := pgActor(9010)
	project := pgActor(9020)
	actor := pgActor(9030)
	templateA := pgActor(9101)
	templateInvalid := pgActor(9102)
	templateWrongShape := pgActor(9103)

	insert := func(tenant, template string, rev int, config string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO collab.split_policy (
				tenant_id, scope_kind, workspace_id, project_id, scope_key,
				rev, created_by, updated_by, template_id, config
			) VALUES (
				$1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid,
				$4, $5::uuid, $5::uuid, $6::uuid, $7::jsonb
			)
		`, tenant, workspace, project, rev, actor, template, config); err != nil {
			t.Fatalf("insert split policy rev %d: %v", rev, err)
		}
	}

	t.Run("missing policy falls back to defaults", func(t *testing.T) {
		rev, cfg, aerr := reader.LatestPolicy(ctx, tenantA, templateA)
		if aerr != nil {
			t.Fatalf("latest policy: %+v", aerr)
		}
		if rev != SplitDefaultPolicyRev {
			t.Fatalf("rev = %d, want %d", rev, SplitDefaultPolicyRev)
		}
		if got, want := splitMustJSONString(t, cfg), splitMustJSONString(t, DefaultSplitPolicyConfig()); got != want {
			t.Fatalf("config = %s, want default %s", got, want)
		}
	})

	cfgV1 := DefaultSplitPolicyConfig()
	cfgV1.Enabled = false
	cfgV1.StoryToEpic["active"] = "in_progress"
	insert(tenantA, templateA, 1, splitMustJSONString(t, cfgV1))

	cfgV2 := DefaultSplitPolicyConfig()
	epicAgent := pgActor(9201)
	cfgV2.Agents.Epic = &epicAgent
	cfgV2.EpicToRequirement["done"] = "completed"
	insert(tenantA, templateA, 2, splitMustJSONString(t, cfgV2))
	// Another tenant using the same template id must not leak into tenant A.
	cfgB := DefaultSplitPolicyConfig()
	cfgB.Enabled = false
	insert(tenantB, templateA, 9, splitMustJSONString(t, cfgB))

	t.Run("latest revision wins within tenant", func(t *testing.T) {
		rev, cfg, aerr := reader.LatestPolicy(ctx, tenantA, templateA)
		if aerr != nil {
			t.Fatalf("latest policy: %+v", aerr)
		}
		if rev != 2 {
			t.Fatalf("rev = %d, want 2", rev)
		}
		if got, want := splitMustJSONString(t, cfg), splitMustJSONString(t, cfgV2); got != want {
			t.Fatalf("config = %s, want %s", got, want)
		}
		if cfg.Agents.Epic == nil || *cfg.Agents.Epic != epicAgent {
			t.Fatalf("agents.epic = %v, want %s", cfg.Agents.Epic, epicAgent)
		}
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT config FROM collab.split_policy WHERE tenant_id = $1::uuid AND template_id = $2::uuid AND rev = 2`, tenantA, templateA).Scan(&raw); err != nil {
			t.Fatalf("reload stored config: %v", err)
		}
		if string(raw) == "" {
			t.Fatal("stored config is empty")
		}
	})

	t.Run("tenant isolation", func(t *testing.T) {
		rev, cfg, aerr := reader.LatestPolicy(ctx, tenantB, templateA)
		if aerr != nil {
			t.Fatalf("latest policy: %+v", aerr)
		}
		if rev != 9 || cfg.Enabled {
			t.Fatalf("tenant B policy = rev %d enabled %v, want rev 9 disabled", rev, cfg.Enabled)
		}
	})

	t.Run("invalid identifiers fall back to defaults without querying", func(t *testing.T) {
		for _, tc := range [][2]string{
			{"not-a-uuid", templateA},
			{tenantA, "not-a-uuid"},
		} {
			rev, cfg, aerr := reader.LatestPolicy(ctx, tc[0], tc[1])
			if aerr != nil {
				t.Fatalf("latest policy(%q, %q): %+v", tc[0], tc[1], aerr)
			}
			if rev != SplitDefaultPolicyRev {
				t.Fatalf("rev = %d, want default", rev)
			}
			if got, want := splitMustJSONString(t, cfg), splitMustJSONString(t, DefaultSplitPolicyConfig()); got != want {
				t.Fatalf("config = %s, want default %s", got, want)
			}
		}
	})

	t.Run("invalid stored configuration fails closed", func(t *testing.T) {
		insert(tenantA, templateInvalid, 1, `{"enabled":true}`)
		if _, _, aerr := reader.LatestPolicy(ctx, tenantA, templateInvalid); aerr == nil || aerr.Code != CodeInternal {
			t.Fatalf("missing mappings error = %+v, want INTERNAL", aerr)
		}
		insert(tenantA, templateWrongShape, 1, `{"enabled":true,"story_to_epic":[],"epic_to_requirement":{}}`)
		if _, _, aerr := reader.LatestPolicy(ctx, tenantA, templateWrongShape); aerr == nil || aerr.Code != CodeInternal {
			t.Fatalf("wrong shape error = %+v, want INTERNAL", aerr)
		}
	})
}

func splitMustJSONString(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestPGSplitDirectoryAndIssueLookupIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, `DROP TABLE IF EXISTS agent, squad_member, issue, workspace`)
		conn.Release()
	}()
	if _, err := conn.Exec(ctx, `
		CREATE TEMP TABLE workspace (
			id uuid PRIMARY KEY,
			tenant_id uuid NOT NULL,
			issue_prefix text NOT NULL DEFAULT 'MUL'
		);
		CREATE TEMP TABLE agent (
			id uuid PRIMARY KEY,
			name text NOT NULL,
			tenant_id uuid NOT NULL,
			workspace_id uuid NOT NULL,
			scope_type text,
			scope_id uuid,
			lifecycle_status text,
			archived_at timestamptz,
			visibility text,
			owner_id uuid,
			manager_user_id uuid
		);
		CREATE TEMP TABLE squad_member (
			squad_id uuid NOT NULL,
			member_type text NOT NULL,
			member_id uuid NOT NULL
		);
		CREATE TEMP TABLE issue (
			id uuid PRIMARY KEY,
			workspace_id uuid NOT NULL,
			project_id uuid,
			title text NOT NULL,
			status text NOT NULL,
			number int NOT NULL,
			revision bigint NOT NULL DEFAULT 1,
			assignee_type text,
			assignee_id uuid,
			parent_issue_id uuid
		);
	`); err != nil {
		t.Fatalf("create temp platform tables: %v", err)
	}

	tenantA := pgActor(9301)
	tenantB := pgActor(9302)
	wsA := pgActor(9310)
	wsA2 := pgActor(9311)
	wsB := pgActor(9312)
	agentA := pgActor(9320)
	agentTenant := pgActor(9321)
	agentArchived := pgActor(9322)
	agentB := pgActor(9323)
	owner := pgActor(9330)
	manager := pgActor(9331)
	groupOne := pgActor(9340)
	groupTwo := pgActor(9341)
	issueA := pgActor(9350)
	issueB := pgActor(9351)
	projectA := pgActor(9360)

	seed := []struct {
		query string
		args  []any
	}{
		{
			`INSERT INTO workspace (id, tenant_id) VALUES ($1::uuid, $4::uuid), ($2::uuid, $4::uuid), ($3::uuid, $5::uuid)`,
			[]any{wsA, wsA2, wsB, tenantA, tenantB},
		},
		{
			`INSERT INTO agent (id, name, tenant_id, workspace_id, scope_type, scope_id,
				lifecycle_status, archived_at, visibility, owner_id, manager_user_id) VALUES
				($6::uuid, 'Beta', $4::uuid, $1::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL),
				($7::uuid, 'Alpha', $4::uuid, $2::uuid, 'tenant', NULL, 'active', NULL, 'private', $11::uuid, $12::uuid),
				($8::uuid, 'Archived', $4::uuid, $1::uuid, 'workspace', NULL, 'active', now(), 'workspace', NULL, NULL),
				($9::uuid, 'Foreign', $5::uuid, $3::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL),
				($10::uuid, 'Alpha', $4::uuid, $1::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL)`,
			[]any{wsA, wsA2, wsB, tenantA, tenantB, agentA, agentTenant, agentArchived, agentB, pgActor(9324), owner, manager},
		},
		{
			`INSERT INTO squad_member (squad_id, member_type, member_id) VALUES
				($1::uuid, 'agent', $2::uuid), ($3::uuid, 'agent', $2::uuid), ($1::uuid, 'agent', $4::uuid)`,
			[]any{groupOne, agentA, groupTwo, agentTenant},
		},
		{
			`INSERT INTO issue (id, workspace_id, project_id, title, status, number) VALUES
				($1::uuid, $2::uuid, $5::uuid, 'Tenant A issue', 'in_progress', 7),
				($3::uuid, $4::uuid, NULL, 'Tenant B issue', 'todo', 8)`,
			[]any{issueA, wsA, issueB, wsB, projectA},
		},
	}
	for _, stmt := range seed {
		if _, err := conn.Exec(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed temp platform rows: %v", err)
		}
	}

	dir := NewPGSplitAgentDirectory(conn)
	candidates, aerr := dir.ListSplitAgents(ctx, tenantA, wsA)
	if aerr != nil {
		t.Fatalf("list agents: %+v", aerr)
	}
	byID := map[string]SplitAgentCandidate{}
	for _, c := range candidates {
		byID[c.ID] = c
	}
	if len(byID) != 3 {
		t.Fatalf("candidates = %d (%+v), want 3 (no archived or tenant B rows)", len(byID), candidates)
	}
	if _, ok := byID[agentArchived]; ok {
		t.Fatal("archived agent must not be listed")
	}
	if _, ok := byID[agentB]; ok {
		t.Fatal("foreign tenant agent must not be listed")
	}
	gotA := byID[agentA]
	if gotA.Name != "Beta" || gotA.WorkspaceID != wsA || gotA.TenantID != tenantA || gotA.ScopeType != "workspace" {
		t.Fatalf("workspace agent = %+v", gotA)
	}
	if len(gotA.GroupIDs) != 2 || gotA.GroupIDs[0] != groupOne || gotA.GroupIDs[1] != groupTwo {
		t.Fatalf("group ids = %v, want [%s %s]", gotA.GroupIDs, groupOne, groupTwo)
	}
	if gotA.RestrictedCapable {
		t.Fatal("raw platform rows must not claim restricted task capability")
	}
	gotTenant := byID[agentTenant]
	if gotTenant.ScopeType != "tenant" || gotTenant.Visibility != "private" || gotTenant.OwnerID != owner || gotTenant.ManagerUserID != manager {
		t.Fatalf("tenant-scoped agent = %+v", gotTenant)
	}
	if len(gotTenant.GroupIDs) != 1 || gotTenant.GroupIDs[0] != groupOne {
		t.Fatalf("tenant agent group ids = %v, want [%s]", gotTenant.GroupIDs, groupOne)
	}
	// Verify deterministic ordering from the query: Alpha (tenant) before
	// Alpha (workspace) before Beta.
	if candidates[0].Name != "Alpha" || candidates[1].Name != "Alpha" || candidates[2].Name != "Beta" {
		t.Fatalf("candidate order = %s, %s, %s", candidates[0].Name, candidates[1].Name, candidates[2].Name)
	}

	lookup := NewPGStoryUpstreamPortWithSchema(conn, "pg_temp")
	issue, ierr := lookup.LookupIssue(ctx, tenantA, issueA)
	if ierr != nil {
		t.Fatalf("lookup issue: %+v", ierr)
	}
	if issue.ID != issueA || issue.TenantID != tenantA || issue.WorkspaceID != wsA ||
		issue.ProjectID != projectA || issue.Title != "Tenant A issue" || issue.Status != "in_progress" {
		t.Fatalf("issue projection = %+v", issue)
	}
	if issue.Scope().Kind != ScopeKindProject || issue.Scope().ProjectID != projectA {
		t.Fatalf("issue scope = %+v, want project %s", issue.Scope(), projectA)
	}
	if _, ierr := lookup.LookupIssue(ctx, tenantA, issueB); ierr == nil || ierr.Code != CodeNotFound {
		t.Fatalf("cross-tenant issue err = %+v, want NOT_FOUND", ierr)
	}
	if _, ierr := lookup.LookupIssue(ctx, tenantA, pgActor(9399)); ierr == nil || ierr.Code != CodeNotFound {
		t.Fatalf("missing issue err = %+v, want NOT_FOUND", ierr)
	}
	if _, ierr := lookup.LookupIssue(ctx, "not-a-uuid", issueA); ierr == nil || ierr.Code != CodeNotFound {
		t.Fatalf("invalid tenant err = %+v, want NOT_FOUND", ierr)
	}
}
