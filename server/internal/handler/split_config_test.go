package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

// TestUpdateWorkspaceSplitConfigValidation verifies that workspace settings
// accept the split.v1 configuration shape, reject malformed effective config
// values, and keep the previously stored valid config unchanged on rejection.
func TestUpdateWorkspaceSplitConfigValidation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsID := dbfx.Insert(t, "workspace", map[string]any{
		"name": "Split config workspace", "slug": "split-config-" + uuid.NewString()[:8],
		"description": "", "issue_prefix": "SPC",
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'owner')`, wsID, testUserID); err != nil {
		t.Fatalf("insert workspace owner: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, wsID, testUserID)
	})

	epicID := uuid.NewString()
	storyID := uuid.NewString()
	issueID := uuid.NewString()
	agentID := uuid.NewString()
	groupID := uuid.NewString()
	profileAgentID := uuid.NewString()

	patch := func(settings map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPatch, "/api/workspaces/"+wsID, map[string]any{"settings": settings}), "id", wsID)
		w := httptest.NewRecorder()
		testHandler.UpdateWorkspace(w, req)
		return w
	}
	storedConfig := func() collabv1.SplitWorkspaceConfig {
		t.Helper()
		ws, err := testHandler.Queries.GetWorkspace(ctx, parseUUID(wsID))
		if err != nil {
			t.Fatalf("load workspace: %v", err)
		}
		var settings map[string]json.RawMessage
		if err := json.Unmarshal(ws.Settings, &settings); err != nil {
			t.Fatalf("decode workspace settings: %v", err)
		}
		cfg, decodeErr := collabv1.DecodeSplitWorkspaceConfig(settings[collabv1.SplitWorkspaceConfigSettingKey])
		if decodeErr != nil {
			t.Fatalf("stored split_config invalid: %+v", decodeErr)
		}
		return cfg
	}

	// Writing the legacy workspace default_profiles override is rejected: after
	// the enterprise model API transition the effective defaults project from
	// workspace choices first and enterprise defaults second.
	legacyOverride := patch(map[string]any{
		collabv1.SplitWorkspaceConfigSettingKey: map[string]any{
			"default_profiles": map[string]any{"epic": "p1"},
		},
	})
	if legacyOverride.Code != http.StatusBadRequest {
		t.Fatalf("legacy default_profiles override status = %d body=%s, want 400", legacyOverride.Code, legacyOverride.Body.String())
	}
	enterpriseSettings := patch(map[string]any{
		"model_api": map[string]any{"base_url": "https://evil.example.com"},
	})
	if enterpriseSettings.Code != http.StatusBadRequest {
		t.Fatalf("enterprise settings override status = %d body=%s, want 400", enterpriseSettings.Code, enterpriseSettings.Body.String())
	}

	w := patch(map[string]any{
		collabv1.SplitWorkspaceConfigSettingKey: map[string]any{
			"default_agents": map[string]any{
				"epic": epicID, "story": storyID, "issue": issueID,
			},
			"bindings": map[string]any{
				"epic":  map[string]any{"p1": profileAgentID},
				"story": map[string]any{"p2": profileAgentID, "p3": profileAgentID},
			},
			"banned_agents": []string{agentID},
			"banned_groups": []string{groupID},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("save valid split_config status = %d body=%s", w.Code, w.Body.String())
	}
	cfg := storedConfig()
	if cfg.DefaultAgents[collabv1.SplitKindEpic] != epicID ||
		cfg.DefaultAgents[collabv1.SplitKindStory] != storyID ||
		cfg.DefaultAgents[collabv1.SplitKindIssue] != issueID {
		t.Fatalf("stored default_agents = %+v", cfg.DefaultAgents)
	}
	if len(cfg.BannedAgents) != 1 || cfg.BannedAgents[0] != agentID ||
		len(cfg.BannedGroups) != 1 || cfg.BannedGroups[0] != groupID {
		t.Fatalf("stored bans = %+v / %+v", cfg.BannedAgents, cfg.BannedGroups)
	}
	if cfg.Bindings[collabv1.SplitKindEpic]["p1"] != profileAgentID ||
		cfg.Bindings[collabv1.SplitKindStory]["p2"] != profileAgentID ||
		cfg.Bindings[collabv1.SplitKindStory]["p3"] != profileAgentID {
		t.Fatalf("stored bindings = %+v", cfg.Bindings)
	}

	invalid := []map[string]any{
		{"banned_agents": []string{"not-a-uuid"}},
		{"banned_groups": []string{"not-a-uuid"}},
		{"banned_groups": "not-an-array"},
		{"default_agents": map[string]any{"sub_issue": epicID}},
		{"default_agents": map[string]any{"epic": "not-a-uuid"}},
		{"bindings": map[string]any{"epic": map[string]any{"p1": "not-a-uuid"}}},
		{"bindings": map[string]any{"epic": map[string]any{"": profileAgentID}}},
		{"bindings": map[string]any{"sub_issue": map[string]any{"p1": profileAgentID}}},
		{"unknown": true},
	}
	for _, bad := range invalid {
		w = patch(map[string]any{collabv1.SplitWorkspaceConfigSettingKey: bad})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid split_config %+v status = %d body=%s", bad, w.Code, w.Body.String())
		}
		cfg = storedConfig()
		if cfg.DefaultAgents[collabv1.SplitKindEpic] != epicID ||
			cfg.Bindings[collabv1.SplitKindEpic]["p1"] != profileAgentID ||
			len(cfg.BannedAgents) != 1 || len(cfg.BannedGroups) != 1 {
			t.Fatalf("invalid split_config %+v changed stored config: %+v", bad, cfg)
		}
	}

	// An empty config is valid and means no bans or defaults.
	w = patch(map[string]any{collabv1.SplitWorkspaceConfigSettingKey: map[string]any{}})
	if w.Code != http.StatusOK {
		t.Fatalf("save empty split_config status = %d body=%s", w.Code, w.Body.String())
	}
	cfg = storedConfig()
	if len(cfg.DefaultAgents) != 0 || len(cfg.DefaultProfiles) != 0 || len(cfg.Bindings) != 0 ||
		len(cfg.BannedAgents) != 0 || len(cfg.BannedGroups) != 0 {
		t.Fatalf("empty split_config = %+v", cfg)
	}
}
