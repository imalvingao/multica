package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWorkspaceDeletionManifestClassifiesModelAPITables(t *testing.T) {
	want := map[string]workspaceDeleteAction{
		"workspace_model_choice":      workspaceDelete,
		"workspace_model_choice_item": workspaceDelete,
		"tenant_model_config":         workspaceDeleteKeep,
		"tenant_model_profile":        workspaceDeleteKeep,
		"model_api_deployment_mode":   workspaceDeleteKeep,
		"model_api_rate_limit_window": workspaceDeleteKeep,
		"model_change_outbox":         workspaceDeleteKeep,
		"model_command":               workspaceDeleteKeep,
	}
	for table, action := range want {
		if got, ok := workspaceDeletionManifest[table]; !ok || got != action {
			t.Errorf("workspaceDeletionManifest[%q] = %q (present=%v), want %q", table, got, ok, action)
		}
	}
}

func TestDeleteWorkspace_ClearsModelChoicesAndKeepsTenantModelAPIState(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	tenantID, adminID := newModelAPITenant(t)
	wsA := newModelAPIWorkspace(t, tenantID, "delete-choice-a", map[string]string{adminID: "owner"})
	wsB := newModelAPIWorkspace(t, tenantID, "delete-choice-b", map[string]string{adminID: "owner"})

	esSeedConfig(t, tenantID, adminID, "https://models.example.test/v1", "production", true, true,
		map[string]int64{"max_concurrency": 2, "max_requests_per_minute": 10, "max_cost_per_call_micros": 1000},
		map[string]string{"epic": "p1", "story": "p1", "issue": "p1"},
		nil, 1, 100, "", false)
	esSeedProfile(t, tenantID, "p1", "Delete choice profile", "model-a",
		[]string{"epic", "story", "issue"}, true, 4096, 512, 900)
	esSeedChoices(t, tenantID, wsA, adminID, 2, map[string]string{"epic": "p1", "story": "p1"})
	esSeedChoices(t, tenantID, wsB, adminID, 1, map[string]string{"issue": "p1"})

	// Tenant-level model API state shared across workspaces must survive the
	// deletion of one workspace.
	if _, err := testPool.Exec(ctx, `
INSERT INTO model_api_rate_limit_window (tenant_id, window_start, total_used, probe_used)
VALUES ($1::uuid, date_trunc('minute', now()), 1, 0)
`, tenantID); err != nil {
		t.Fatalf("seed model_api_rate_limit_window: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
VALUES ($1::uuid, 'tenant', 1, 'tenant_model_config.created'),
       ($1::uuid, $2, 1, 'workspace_model_choice.updated')
`, tenantID, wsA); err != nil {
		t.Fatalf("seed model_change_outbox: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, expires_at)
VALUES ($1::uuid, $2::uuid, 'tenant', gen_random_uuid(), 'sha256:keep', 'succeeded', now() + interval '1 hour')
`, tenantID, adminID); err != nil {
		t.Fatalf("seed model_command: %v", err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/workspaces/"+wsA, nil)
	req.Header.Set("X-User-ID", adminID)
	req.Header.Set("X-Workspace-ID", wsA)
	req = withURLParam(req, "id", wsA)
	w := httptest.NewRecorder()
	testHandler.DeleteWorkspace(w, req)
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteWorkspace = %d, want 204: %s", w.Code, w.Body.String())
	}

	for _, query := range []struct {
		name string
		sql  string
		args []any
		want int
	}{
		{"deleted workspace choices", `SELECT count(*) FROM workspace_model_choice WHERE workspace_id=$1::uuid`, []any{wsA}, 0},
		{"deleted workspace choice items", `SELECT count(*) FROM workspace_model_choice_item WHERE workspace_id=$1::uuid`, []any{wsA}, 0},
		{"other workspace choices", `SELECT count(*) FROM workspace_model_choice WHERE workspace_id=$1::uuid`, []any{wsB}, 1},
		{"other workspace choice items", `SELECT count(*) FROM workspace_model_choice_item WHERE workspace_id=$1::uuid`, []any{wsB}, 1},
		{"tenant model config", `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, []any{tenantID}, 1},
		{"tenant model profile", `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid`, []any{tenantID}, 1},
		{"tenant rate limit window", `SELECT count(*) FROM model_api_rate_limit_window WHERE tenant_id=$1::uuid`, []any{tenantID}, 1},
		{"tenant change outbox", `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, []any{tenantID}, 2},
		{"tenant command receipts", `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, []any{tenantID}, 1},
	} {
		var got int
		if err := testPool.QueryRow(ctx, query.sql, query.args...).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", query.name, err)
		}
		if got != query.want {
			t.Errorf("%s = %d, want %d", query.name, got, query.want)
		}
	}
}
