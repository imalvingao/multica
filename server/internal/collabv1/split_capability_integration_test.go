package collabv1

import (
	"testing"
)

func TestPGSplitCapabilityWorkspaceConfigAndClaimGuardIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, `DROP TABLE IF EXISTS workspace, agent, agent_runtime, squad_member, member`)
		conn.Release()
	}()
	if _, err := conn.Exec(ctx, `
		CREATE TEMP TABLE workspace (
			id uuid PRIMARY KEY,
			tenant_id uuid NOT NULL,
			settings jsonb NOT NULL DEFAULT '{}'::jsonb
		);
		CREATE TEMP TABLE agent_runtime (
			id uuid PRIMARY KEY,
			metadata jsonb NOT NULL DEFAULT '{}'::jsonb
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
			manager_user_id uuid,
			runtime_id uuid
		);
		CREATE TEMP TABLE squad_member (
			squad_id uuid NOT NULL,
			member_type text NOT NULL,
			member_id uuid NOT NULL
		);
		CREATE TEMP TABLE member (
			workspace_id uuid NOT NULL,
			user_id uuid NOT NULL,
			role text NOT NULL
		);
	`); err != nil {
		t.Fatalf("create temp platform tables: %v", err)
	}

	tenantA := pgActor(9401)
	tenantB := pgActor(9402)
	wsA := pgActor(9410)
	wsB := pgActor(9411)
	initiator := pgActor(9430)
	capableRuntime := pgActor(9440)
	plainRuntime := pgActor(9441)
	agentCapable := pgActor(9450)
	agentPlain := pgActor(9451)
	agentNoRuntime := pgActor(9452)
	agentArchived := pgActor(9453)
	agentBanned := pgActor(9454)
	agentGroupMember := pgActor(9455)
	bannedGroup := pgActor(9460)
	otherGroup := pgActor(9461)
	explicitBannedGroup := pgActor(9462)
	agentExplicitGroupMember := pgActor(9456)

	epicDefault := pgActor(9470)
	if _, err := conn.Exec(ctx, `
		INSERT INTO workspace (id, tenant_id, settings) VALUES
			($1::uuid, $2::uuid, $5::jsonb),
			($3::uuid, $4::uuid, '{}'::jsonb)
	`, wsA, tenantA, wsB, tenantB, `{"split_config":{"default_agents":{"epic":"`+epicDefault+`"},"banned_agents":["`+agentBanned+`"],"banned_groups":["`+explicitBannedGroup+`"]}}`); err != nil {
		t.Fatalf("seed workspaces: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO agent_runtime (id, metadata) VALUES
			($1::uuid, '{"capabilities":["split-restricted-v1"]}'::jsonb),
			($2::uuid, '{"capabilities":["doc-comment-v1"]}'::jsonb)
	`, capableRuntime, plainRuntime); err != nil {
		t.Fatalf("seed runtimes: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO agent (id, name, tenant_id, workspace_id, scope_type, scope_id,
			lifecycle_status, archived_at, visibility, owner_id, manager_user_id, runtime_id) VALUES
			($1::uuid, 'Capable', $7::uuid, $8::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL, $9::uuid),
			($2::uuid, 'Plain', $7::uuid, $8::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL, $10::uuid),
			($3::uuid, 'NoRuntime', $7::uuid, $8::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL, NULL),
			($4::uuid, 'Archived', $7::uuid, $8::uuid, 'workspace', NULL, 'active', now(), 'workspace', NULL, NULL, $9::uuid),
			($5::uuid, 'Banned', $7::uuid, $8::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL, $9::uuid),
			($6::uuid, 'GroupMember', $7::uuid, $8::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL, $9::uuid),
			($11::uuid, 'ExplicitGroupMember', $7::uuid, $8::uuid, 'workspace', NULL, 'active', NULL, 'workspace', NULL, NULL, $9::uuid)
	`, agentCapable, agentPlain, agentNoRuntime, agentArchived, agentBanned, agentGroupMember, tenantA, wsA, capableRuntime, plainRuntime, agentExplicitGroupMember); err != nil {
		t.Fatalf("seed agents: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO squad_member (squad_id, member_type, member_id) VALUES
			($1::uuid, 'agent', $3::uuid),
			($1::uuid, 'agent', $4::uuid),
			($2::uuid, 'agent', $4::uuid)
	`, bannedGroup, otherGroup, agentBanned, agentGroupMember); err != nil {
		t.Fatalf("seed groups: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1::uuid, 'agent', $2::uuid)`, explicitBannedGroup, agentExplicitGroupMember); err != nil {
		t.Fatalf("seed explicit banned group: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'member')`, wsA, initiator); err != nil {
		t.Fatalf("seed member: %v", err)
	}
	batchID := pgActor(9490)
	sourceID := pgActor(9491)
	if _, err := conn.Exec(ctx, `
		INSERT INTO collab.split_batch (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, actor, source_kind, source_id, source_rev,
			baseline_id, template_rev, snapshot_hash, steps, status
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, $4::uuid, 'requirement', $5::uuid, 1,
			$6::uuid, 1, 'snapshot', '[]'::jsonb, 'generating'
		)
	`, batchID, tenantA, wsA, initiator, sourceID, pgActor(9492)); err != nil {
		t.Fatalf("seed split batch: %v", err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, `DELETE FROM collab.split_batch WHERE id = $1::uuid`, batchID)
	}()

	t.Run("workspace config reader", func(t *testing.T) {
		reader := NewPGSplitWorkspaceConfigReader(conn)
		cfg, aerr := reader.LoadSplitWorkspaceConfig(ctx, tenantA, wsA)
		if aerr != nil {
			t.Fatalf("load config: %+v", aerr)
		}
		if cfg.DefaultAgents[SplitKindEpic] != epicDefault {
			t.Fatalf("default agents = %+v, want epic %s", cfg.DefaultAgents, epicDefault)
		}
		if len(cfg.BannedAgents) != 1 || cfg.BannedAgents[0] != agentBanned || len(cfg.BannedGroups) != 1 || cfg.BannedGroups[0] != explicitBannedGroup {
			t.Fatalf("bans = %+v / %+v", cfg.BannedAgents, cfg.BannedGroups)
		}
		// Wrong tenant must not leak tenant A's settings.
		empty, aerr := reader.LoadSplitWorkspaceConfig(ctx, tenantB, wsA)
		if aerr != nil || len(empty.DefaultAgents) != 0 || len(empty.BannedAgents) != 0 || len(empty.BannedGroups) != 0 {
			t.Fatalf("cross-tenant config = %+v, %+v", empty, aerr)
		}
		// An empty workspace config yields no bans.
		emptyOwn, aerr := reader.LoadSplitWorkspaceConfig(ctx, tenantB, wsB)
		if aerr != nil || len(emptyOwn.DefaultAgents) != 0 || len(emptyOwn.BannedAgents) != 0 || len(emptyOwn.BannedGroups) != 0 {
			t.Fatalf("empty workspace config = %+v, %+v", emptyOwn, aerr)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO workspace (id, tenant_id, settings) VALUES ($1::uuid, $2::uuid, '{"split_config":{"default_agents":{"epic":"bad"}}}'::jsonb)`, pgActor(9480), tenantA); err != nil {
			t.Fatalf("seed invalid workspace config: %v", err)
		}
		if _, aerr := reader.LoadSplitWorkspaceConfig(ctx, tenantA, pgActor(9480)); aerr == nil || aerr.Code != CodeInternal {
			t.Fatalf("malformed config err = %+v, want INTERNAL", aerr)
		}
	})

	t.Run("capability checker reads runtime metadata", func(t *testing.T) {
		checker := NewPGSplitAgentCapabilityChecker(conn)
		cases := []struct {
			name    string
			agentID string
			want    bool
		}{
			{"capable", agentCapable, true},
			{"plain runtime", agentPlain, false},
			{"no runtime", agentNoRuntime, false},
			{"archived", agentArchived, false},
			{"other tenant", agentCapable, false},
		}
		for _, tc := range cases {
			candidate := SplitAgentCandidate{ID: tc.agentID, TenantID: tenantA, WorkspaceID: wsA}
			if tc.name == "other tenant" {
				candidate.TenantID = tenantB
			}
			got, aerr := checker.SupportsRestrictedTask(ctx, candidate)
			if aerr != nil {
				t.Fatalf("%s: %+v", tc.name, aerr)
			}
			if got != tc.want {
				t.Fatalf("%s capable = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("claim guard revalidates eligibility and membership", func(t *testing.T) {
		source := &splitClaimSourceStub{}
		guard := &SplitClaimGuard{
			Directory:  NewPGSplitAgentDirectory(conn),
			Capability: NewPGSplitAgentCapabilityChecker(conn),
			Config:     NewPGSplitWorkspaceConfigReader(conn),
			Source:     source,
			DB:         conn,
		}
		claim := func(agentID string) SplitClaimInput {
			return SplitClaimInput{
				TenantID: tenantA, WorkspaceID: wsA, ScopeKind: "workspace", ScopeKey: wsA,
				BatchID: batchID, Step: SplitKindEpic, Attempt: 1, AgentID: agentID, InitiatorID: initiator,
			}
		}
		if err := guard.AuthorizeClaim(ctx, claim(agentCapable)); err != nil {
			t.Fatalf("eligible claim denied: %+v", err)
		}
		for name, id := range map[string]string{
			"plain runtime":                agentPlain,
			"no runtime":                   agentNoRuntime,
			"archived":                     agentArchived,
			"banned agent":                 agentBanned,
			"group of banned agent":        agentGroupMember,
			"explicit banned group member": agentExplicitGroupMember,
		} {
			if err := guard.AuthorizeClaim(ctx, claim(id)); err == nil || err.Code != CodeRoleForbidden {
				t.Fatalf("%s err = %+v, want ROLE_FORBIDDEN", name, err)
			}
		}
		// Losing current source read or step permission blocks dispatch while
		// the initiating member is retained.
		source.err = ErrNotFound()
		if err := guard.AuthorizeClaim(ctx, claim(agentCapable)); err == nil || err.Code != CodeNotFound {
			t.Fatalf("source read revoked err = %+v, want NOT_FOUND", err)
		}
		source.err = ErrDenied("permission denied: epic.create")
		if err := guard.AuthorizeClaim(ctx, claim(agentCapable)); err == nil || err.Code != CodeDenied {
			t.Fatalf("step permission revoked err = %+v, want DENIED", err)
		}
		source.err = nil
		// Revoke the runtime capability at the stored metadata level.
		if _, err := conn.Exec(ctx, `UPDATE agent_runtime SET metadata = '{"capabilities":[]}'::jsonb WHERE id = $1::uuid`, capableRuntime); err != nil {
			t.Fatalf("revoke capability: %v", err)
		}
		if err := guard.AuthorizeClaim(ctx, claim(agentCapable)); err == nil || err.Code != CodeRoleForbidden {
			t.Fatalf("revoked capability err = %+v, want ROLE_FORBIDDEN", err)
		}
		if _, err := conn.Exec(ctx, `UPDATE agent_runtime SET metadata = '{"capabilities":["split-restricted-v1"]}'::jsonb WHERE id = $1::uuid`, capableRuntime); err != nil {
			t.Fatalf("restore capability: %v", err)
		}
		// A malformed workspace split config fails closed.
		if _, err := conn.Exec(ctx, `UPDATE workspace SET settings = '{"split_config":{"banned_agents":"bad"}}'::jsonb WHERE id = $1::uuid`, wsA); err != nil {
			t.Fatalf("corrupt split config: %v", err)
		}
		if err := guard.AuthorizeClaim(ctx, claim(agentCapable)); err == nil || err.Code != CodeInternal {
			t.Fatalf("malformed workspace config err = %+v, want INTERNAL", err)
		}
		if _, err := conn.Exec(ctx, `UPDATE workspace SET settings = '{}'::jsonb WHERE id = $1::uuid`, wsA); err != nil {
			t.Fatalf("reset split config: %v", err)
		}
		// Removing the initiator blocks the run even though the agent is eligible.
		if _, err := conn.Exec(ctx, `DELETE FROM member WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, wsA, initiator); err != nil {
			t.Fatalf("remove member: %v", err)
		}
		if err := guard.AuthorizeClaim(ctx, claim(agentCapable)); err == nil || err.Code != CodeDenied {
			t.Fatalf("removed initiator err = %+v, want DENIED", err)
		}
	})
}
