package handler

import "github.com/go-chi/chi/v5"

// RegisterTenantSaaSRoutes mounts the multi-tenant SaaS API surface. The caller
// must wrap it with the standard authenticated REST middleware chain so rate
// limiting and auth behave identically to other authenticated routes.
func (h *Handler) RegisterTenantSaaSRoutes(r chi.Router) {
	// Platform administration / audit / read-only content namespace.
	r.Route("/api/platform", func(r chi.Router) {
		r.Use(requireTenantSaaSEnabled)
		r.Get("/me", h.PlatformMe)
		r.Get("/tenants", h.PlatformListTenants)
		r.Post("/tenants", h.PlatformCreateTenant)
		r.Get("/tenants/{id}", h.PlatformGetTenant)
		r.Patch("/tenants/{id}", h.PlatformUpdateTenant)
		r.Get("/tenants/{id}/admins", h.PlatformListAdmins)
		r.Post("/tenants/{id}/admins", h.PlatformAssignAdmin)
		r.Delete("/tenants/{id}/admins/{userId}", h.PlatformRevokeAdmin)
		r.Post("/tenants/{id}/activate", h.PlatformActivateTenant)
		r.Post("/tenants/{id}/suspend", h.PlatformSuspendTenant)
		r.Post("/tenants/{id}/resume", h.PlatformResumeTenant)
		r.Get("/applications", h.PlatformListApplications)
		r.Get("/applications/{id}", h.PlatformGetApplication)
		r.Post("/applications/{id}/approve", h.PlatformApproveApplication)
		r.Post("/applications/{id}/reject", h.PlatformRejectApplication)
		r.Get("/tenants/{tid}/migration/reports", h.PlatformMigrationReports)
		r.Post("/tenants/{tid}/migration/conflicts/resolve", h.PlatformResolveConflicts)
		r.Get("/audit-events", h.PlatformAuditEvents)
		r.Get("/content-access-log", h.PlatformContentAccessLog)

		// Read-only content namespace: GET only, allowlisted DTOs, one audit
		// row per read written before any response byte is emitted.
		r.Route("/tenants/{tid}/content", func(r chi.Router) {
			r.Use(contentReadOnlyMiddleware)
			r.Get("/workspaces", h.PlatformContentWorkspaces)
			r.Get("/workspaces/{wid}", h.PlatformContentWorkspace)
			r.Get("/workspaces/{wid}/projects", h.PlatformContentProjects)
			r.Get("/workspaces/{wid}/projects/{pid}", h.PlatformContentProject)
			r.Get("/workspaces/{wid}/issues", h.PlatformContentIssues)
			r.Get("/workspaces/{wid}/issues/{issueId}", h.PlatformContentIssue)
			r.Get("/workspaces/{wid}/issues/{issueId}/comments", h.PlatformContentIssueComments)
			r.Get("/workspaces/{wid}/docs", h.PlatformContentDocs)
			r.Get("/workspaces/{wid}/docs/{docId}", h.PlatformContentDoc)
			r.Get("/workspaces/{wid}/chat-sessions", h.PlatformContentChatSessions)
			r.Get("/workspaces/{wid}/chat-sessions/{sid}/messages", h.PlatformContentChatMessages)
			r.Get("/workspaces/{wid}/agents", h.PlatformContentWorkspaceAgents)
			r.Get("/workspaces/{wid}/agents/{aid}", h.PlatformContentWorkspaceAgent)
			r.Get("/workspaces/{wid}/agents/{aid}/runs", h.PlatformContentAgentRuns)
			r.Get("/workspaces/{wid}/autopilots", h.PlatformContentAutopilots)
			r.Get("/workspaces/{wid}/autopilots/{autopilotId}/runs", h.PlatformContentAutopilotRuns)
			r.Get("/workspaces/{wid}/attachments", h.PlatformContentAttachments)
			r.Get("/workspaces/{wid}/attachments/{attachmentId}", h.PlatformContentAttachmentMeta)
			r.Get("/workspaces/{wid}/attachments/{attachmentId}/download", h.PlatformContentAttachmentDownload)
			r.Get("/agents", h.PlatformContentAgents)
			r.Get("/agents/{aid}", h.PlatformContentAgentByID)
			r.Get("/agents/{aid}/runs", h.PlatformContentAgentRunsAny)
			r.Get("/agents/{aid}/chat-sessions", h.PlatformContentAgentChatSessions)
			r.Get("/agents/{aid}/chat-sessions/{sid}/messages", h.PlatformContentAgentChatMessages)
			r.Get("/personal-agents", h.PlatformContentPersonalAgents)
			r.Get("/personal-agents/{aid}", h.PlatformContentPersonalAgent)
			r.Get("/personal-agents/{aid}/runs", h.PlatformContentPersonalAgentRuns)
			r.Get("/personal-agents/{aid}/chat-sessions", h.PlatformContentPersonalAgentChatSessions)
			r.Get("/personal-agents/{aid}/chat-sessions/{sid}/messages", h.PlatformContentPersonalAgentChatMessages)
			r.Get("/personal-agents/{aid}/attachments/{attachmentId}/download", h.PlatformContentAttachmentAny)
			r.Get("/search", h.PlatformContentSearch)
		})
	})

	// Self-service onboarding.
	r.Route("/api/onboarding", func(r chi.Router) {
		r.Use(requireTenantOnboardingMode)
		r.Post("/applications", h.CreateOnboardingApplication)
		r.Get("/applications/mine", h.GetMyOnboardingApplication)
		r.Get("/applications/{id}", h.GetOnboardingApplication)
		r.Patch("/applications/{id}", h.PatchOnboardingApplication)
		r.Post("/applications/{id}/verification/send", h.SendOnboardingVerification)
		r.Post("/applications/{id}/verification/verify", h.VerifyOnboardingChannel)
		r.Post("/applications/{id}/submit", h.SubmitOnboardingApplication)
	})

	// Tenant console APIs.
	r.Route("/api/tenants", func(r chi.Router) {
		r.Use(requireTenantControlPlaneMode)
		r.Get("/", h.ListTenants)
		r.Get("/{tid}", h.GetTenant)
		r.Patch("/{tid}", h.PatchTenant)
		r.Get("/{tid}/directory", h.GetTenantDirectory)
		r.Get("/{tid}/members", h.ListTenantMembers)
		r.Patch("/{tid}/members/{userId}", h.PatchTenantMember)
		r.Delete("/{tid}/members/{userId}", h.RemoveTenantMember)
		r.Post("/{tid}/leave", h.LeaveTenant)
		r.Post("/{tid}/admin-transfer", h.TenantAdminTransfer)
		r.Get("/{tid}/invitations", h.ListTenantInvitations)
		r.Post("/{tid}/invitations", h.CreateTenantInvitation)
		r.Delete("/{tid}/invitations/{invId}", h.RevokeTenantInvitation)
		r.Get("/{tid}/workspaces", h.ListTenantWorkspaces)
		r.Post("/{tid}/workspaces", h.CreateTenantWorkspace)
		r.Get("/{tid}/audit-events", h.ListTenantAuditEvents)
		r.Get("/{tid}/agents", h.ListTenantAgents)
		r.Get("/{tid}/scope-change-requests", h.ListTenantScopeChangeRequests)
		r.Get("/{tid}/migration/reports", h.ListTenantMigrationReports)
		r.Post("/{tid}/migration/conflicts/resolve", h.TenantResolveConflicts)
		r.Post("/{tid}/migration/access-conversion/batch", h.BatchAccessConversion)
		r.Get("/{tid}/model-api", h.GetTenantModelAPI)
		r.Put("/{tid}/model-api", h.PutTenantModelAPI)
		r.Put("/{tid}/model-api/state", h.PutTenantModelAPIState)
		r.Put("/{tid}/model-api/secret", h.PutTenantModelAPISecret)
		r.Post("/{tid}/model-api/test", h.TestTenantModelAPI)
	})

}

// RegisterTenantWorkspaceRoutes mounts workspace governance routes inside the
// existing /api/workspaces/{id} route tree. Mounting a second chi route for
// that pattern would replace the workspace subtree and hide its content routes.
func (h *Handler) RegisterTenantWorkspaceRoutes(r chi.Router) {
	r.With(requireTenantControlPlaneMode).Get("/model-api", h.GetWorkspaceModelAPI)
	r.With(requireTenantControlPlaneMode).Put("/model-api/choices", h.PutWorkspaceModelAPIChoices)
	r.With(requireTenantModeFull).Post("/join-requests", h.CreateWorkspaceJoinRequest)
	r.With(requireTenantModeFull).Get("/join-requests", h.ListWorkspaceJoinRequests)
	r.With(requireTenantModeFull).Post("/join-requests/{reqId}/approve", h.DecideWorkspaceJoinRequest(true))
	r.With(requireTenantModeFull).Post("/join-requests/{reqId}/reject", h.DecideWorkspaceJoinRequest(false))
	r.With(requireTenantSaaSEnabled).Post("/projects/{pid}/access-conversion", h.AccessConversion)
}

// RegisterTenantAgentGovernanceRoutes mounts agent scope-change, transfer and
// lifecycle routes as user-scoped endpoints. They are mounted outside the
// workspace-scoped /api/agents route tree because the tenant console manages
// agents across workspaces and carries no workspace header; each handler
// resolves the agent's workspace from {id} and enforces tenant/workspace/project
// authorization itself.
func (h *Handler) RegisterTenantAgentGovernanceRoutes(r chi.Router) {
	r.With(requireTenantModeFull).Post("/api/agents/{id}/scope-change-requests", h.CreateAgentScopeChangeRequest)
	r.With(requireTenantModeFull).Get("/api/agents/{id}/scope-change-requests", h.ListAgentScopeChangeRequests)
	r.With(requireTenantModeFull).Post("/api/agents/{id}/scope-change-requests/{reqId}/approve", h.DecideAgentScopeChange(true))
	r.With(requireTenantModeFull).Post("/api/agents/{id}/scope-change-requests/{reqId}/reject", h.DecideAgentScopeChange(false))
	r.With(requireTenantModeFull).Get("/api/agents/{id}/transfers", h.ListAgentTransfers)
	r.With(requireTenantModeFull).Post("/api/agents/{id}/transfers", h.CreateAgentTransfer)
	r.With(requireTenantModeFull).Post("/api/agents/{id}/transfers/{transferId}/accept", h.DecideAgentTransfer(true))
	r.With(requireTenantModeFull).Post("/api/agents/{id}/transfers/{transferId}/reject", h.DecideAgentTransfer(false))
	r.With(requireTenantModeFull).Post("/api/agents/{id}/pause", h.SetAgentPaused(true))
	r.With(requireTenantModeFull).Post("/api/agents/{id}/resume", h.SetAgentPaused(false))
}
