package main

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// mountWorkspaceFixtures serves the small read-only workspace/directory
// endpoints the shared frontend pickers and pages call outside collab v1. They
// return the same synthetic fixture identities as the collab v1 workspace so
// page-level real-backend suites can render real pickers without mocking HTTP.
func mountWorkspaceFixtures(r chi.Router) {
	r.Get("/api/tenants", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"items": []map[string]any{{
				"id":            tenantID,
				"name":          "E2E Tenant",
				"status":        "active",
				"role":          "admin",
				"workspace_ids": []string{workspaceID},
				"pending":       false,
			}},
		})
	})
	r.Get("/api/workspaces", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{
			"id":           workspaceID,
			"name":         "E2E Workspace",
			"slug":         "e2e",
			"description":  nil,
			"context":      nil,
			"settings":     map[string]any{},
			"repos":        []any{},
			"issue_prefix": "E2E",
			"avatar_url":   nil,
			"tenant_id":    tenantID,
			"created_at":   "2026-01-01T00:00:00Z",
			"updated_at":   "2026-01-01T00:00:00Z",
		}})
	})
	r.Get("/api/workspaces/{id}/members", func(w http.ResponseWriter, req *http.Request) {
		if chi.URLParam(req, "id") != workspaceID {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		members := []map[string]any{}
		for i, id := range []string{adminID, leadID, memberID, guestID} {
			role := "member"
			if i == 0 {
				role = "admin"
			} else if i == 3 {
				role = "guest"
			}
			members = append(members, map[string]any{
				"id":           "m-" + id[len(id)-4:],
				"workspace_id": workspaceID,
				"user_id":      id,
				"role":         role,
				"name":         fixtureUserNames[id],
				"email":        fixtureUserEmails[id],
				"avatar_url":   nil,
				"created_at":   "2026-01-01T00:00:00Z",
			})
		}
		writeJSON(w, members)
	})
	r.Get("/api/agents", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, []map[string]any{{
			"id":           agentID,
			"name":         "E2E Agent",
			"description":  "Synthetic fixture agent",
			"workspace_id": workspaceID,
			"archived_at":  nil,
		}})
	})
	r.Get("/api/projects", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"projects": []map[string]any{{
				"id":           projectID,
				"workspace_id": workspaceID,
				"title":        "E2E Project",
				"visibility":   "members",
				"description":  nil,
				"icon":         nil,
				"status":       "active",
				"priority":     "medium",
				"lead_type":    "user",
				"lead_id":      leadID,
				"creator_type": "user",
				"creator_id":   adminID,
				"start_date":   nil,
				"due_date":     nil,
				"created_at":   "2026-01-01T00:00:00Z",
				"updated_at":   "2026-01-01T00:00:00Z",
				"issue_count":  0,
				"done_count":   0,
			}},
			"total": 1,
		})
	})
	r.Get("/api/projects/{id}", func(w http.ResponseWriter, req *http.Request) {
		if chi.URLParam(req, "id") != projectID {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "not found"})
			return
		}
		writeJSON(w, map[string]any{
			"id":           projectID,
			"workspace_id": workspaceID,
			"title":        "E2E Project",
			"visibility":   "members",
			"description":  nil,
			"icon":         nil,
			"status":       "active",
			"priority":     "medium",
			"lead_type":    "user",
			"lead_id":      leadID,
			"creator_type": "user",
			"creator_id":   adminID,
			"start_date":   nil,
			"due_date":     nil,
			"created_at":   "2026-01-01T00:00:00Z",
			"updated_at":   "2026-01-01T00:00:00Z",
			"issue_count":  0,
			"done_count":   0,
		})
	})
	r.Get("/api/issues/search", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"issues": []any{}})
	})
	r.Get("/api/issues", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"issues": []any{}, "total": 0})
	})
}

var fixtureUserEmails = map[string]string{
	adminID:  "ada@example.test",
	leadID:   "lea@example.test",
	memberID: "mo@example.test",
	guestID:  "gus@example.test",
}
