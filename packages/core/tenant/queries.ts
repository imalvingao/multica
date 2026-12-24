import { queryOptions } from "@tanstack/react-query";
import { onboardingApi, platformApi, tenantAgentApi, tenantApi, tenantWorkspaceApi } from "./api";
import { tenantQueryKey } from "./store";

/** Query keys for the tenant console (all under ["tenant", tenantId]). */
export const tenantKeys = {
  all: () => ["tenant"] as const,
  mine: () => ["tenant", "mine"] as const,
  detail: (tid: string) => ["tenant", tid, "detail"] as const,
  directory: (tid: string) => ["tenant", tid, "directory"] as const,
  members: (tid: string, includeRestricted = false) =>
    ["tenant", tid, "members", includeRestricted ? "restricted" : "active"] as const,
  invitations: (tid: string) => ["tenant", tid, "invitations"] as const,
  workspaces: (tid: string) => ["tenant", tid, "workspaces"] as const,
  agents: (tid: string, scopeType?: string) =>
    ["tenant", tid, "agents", scopeType ?? "all"] as const,
  migration: (tid: string) => ["tenant", tid, "migration"] as const,
  audit: (tid: string, filters?: Record<string, unknown>) =>
    ["tenant", tid, "audit", filters ?? {}] as const,
  scopeChangeRequests: (tid: string, status?: string) =>
    ["tenant", tid, "scope-change-requests", status ?? "pending"] as const,
  pendingTransfers: (tid: string) => ["tenant", tid, "pending-transfers"] as const,
};

/** Query keys for the platform console. Never tenant-scoped. */
export const platformKeys = {
  all: () => ["platform"] as const,
  me: () => ["platform", "me"] as const,
  tenants: (filters?: Record<string, unknown>) =>
    ["platform", "tenants", filters ?? {}] as const,
  tenant: (tid: string) => ["platform", "tenant", tid] as const,
  tenantAdmins: (tid: string) => ["platform", "tenant", tid, "admins"] as const,
  applications: (filters?: Record<string, unknown>) =>
    ["platform", "applications", filters ?? {}] as const,
  application: (id: string) => ["platform", "application", id] as const,
  migration: (tid: string) => ["platform", "migration", tid] as const,
  audit: (filters?: Record<string, unknown>) =>
    ["platform", "audit", filters ?? {}] as const,
  contentAccessLog: (filters?: Record<string, unknown>) =>
    ["platform", "content-access-log", filters ?? {}] as const,
  content: (tid: string) => ["platform", "content", tid] as const,
  contentWorkspaces: (tid: string) => ["platform", "content", tid, "workspaces"] as const,
  contentWorkspace: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid] as const,
  contentProjects: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "projects"] as const,
  contentIssues: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "issues"] as const,
  contentIssueComments: (tid: string, wid: string, iid: string) =>
    ["platform", "content", tid, "workspaces", wid, "issues", iid, "comments"] as const,
  contentDocs: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "docs"] as const,
  contentChatSessions: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "chat-sessions"] as const,
  contentChatMessages: (tid: string, wid: string, sid: string) =>
    ["platform", "content", tid, "workspaces", wid, "chat-sessions", sid, "messages"] as const,
  contentAgents: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "agents"] as const,
  contentAgentRuns: (tid: string, wid: string, aid: string) =>
    ["platform", "content", tid, "workspaces", wid, "agents", aid, "runs"] as const,
  contentAutopilots: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "autopilots"] as const,
  contentAutopilotRuns: (tid: string, wid: string, aid: string) =>
    ["platform", "content", tid, "workspaces", wid, "autopilots", aid, "runs"] as const,
  contentAttachments: (tid: string, wid: string) =>
    ["platform", "content", tid, "workspaces", wid, "attachments"] as const,
  tenantAgentsContent: (tid: string) =>
    ["platform", "content", tid, "agents"] as const,
  tenantAgentSessions: (tid: string, aid: string) =>
    ["platform", "content", tid, "agents", aid, "chat-sessions"] as const,
  tenantAgentMessages: (tid: string, aid: string, sid: string) =>
    ["platform", "content", tid, "agents", aid, "chat-sessions", sid, "messages"] as const,
  personalAgentsContent: (tid: string) =>
    ["platform", "content", tid, "personal-agents"] as const,
  personalAgentSessions: (tid: string, aid: string) =>
    ["platform", "content", tid, "personal-agents", aid, "chat-sessions"] as const,
  personalAgentMessages: (tid: string, aid: string, sid: string) =>
    ["platform", "content", tid, "personal-agents", aid, "chat-sessions", sid, "messages"] as const,
  personalAgentRuns: (tid: string, aid: string) =>
    ["platform", "content", tid, "personal-agents", aid, "runs"] as const,
  contentSearch: (tid: string, q: string) =>
    ["platform", "content", tid, "search", q] as const,
};

export const onboardingKeys = {
  mine: () => ["onboarding", "mine"] as const,
  application: (id: string) => ["onboarding", "application", id] as const,
};

export const joinRequestKeys = {
  list: (wsId: string) => ["workspaces", wsId, "join-requests"] as const,
};

// ---------------------------------------------------------------------------
// Onboarding
// ---------------------------------------------------------------------------

export function myOnboardingApplicationOptions() {
  return queryOptions({
    queryKey: onboardingKeys.mine(),
    queryFn: () => onboardingApi.getMine(),
    retry: false,
  });
}

// ---------------------------------------------------------------------------
// Tenant console
// ---------------------------------------------------------------------------

export function myTenantInvitationsOptions() {
  return queryOptions({
    queryKey: ["tenant", "my-invitations"] as const,
    queryFn: () => tenantApi.listMyTenantInvitations(),
    retry: false,
  });
}

export function myTenantsOptions() {
  return queryOptions({
    queryKey: tenantKeys.mine(),
    queryFn: () => tenantApi.listMine().then((res) => res.items),
  });
}

export function tenantDetailOptions(tid: string) {
  return queryOptions({
    queryKey: tenantKeys.detail(tid),
    queryFn: () => tenantApi.getTenant(tid),
    enabled: !!tid,
  });
}

export function tenantDirectoryOptions(tid: string) {
  return queryOptions({
    queryKey: tenantKeys.directory(tid),
    queryFn: () => tenantApi.getDirectory(tid),
    enabled: !!tid,
  });
}

export function tenantMembersOptions(tid: string, includeRestricted = false) {
  return queryOptions({
    queryKey: tenantKeys.members(tid, includeRestricted),
    queryFn: () => tenantApi.listMembers(tid, includeRestricted),
    enabled: !!tid,
  });
}

export function tenantInvitationsOptions(tid: string) {
  return queryOptions({
    queryKey: tenantKeys.invitations(tid),
    queryFn: () => tenantApi.listInvitations(tid),
    enabled: !!tid,
  });
}

export function tenantWorkspacesOptions(tid: string) {
  return queryOptions({
    queryKey: tenantKeys.workspaces(tid),
    queryFn: () => tenantApi.listWorkspaces(tid),
    enabled: !!tid,
  });
}

export function tenantAgentsOptions(tid: string, scopeType?: string) {
  return queryOptions({
    queryKey: tenantKeys.agents(tid, scopeType),
    queryFn: () => tenantApi.listTenantAgents(tid, { scope_type: scopeType }),
    enabled: !!tid,
  });
}

export function tenantMigrationReportOptions(tid: string) {
  return queryOptions({
    queryKey: tenantKeys.migration(tid),
    queryFn: () => tenantApi.getMigrationReport(tid),
    enabled: !!tid,
  });
}

export function tenantScopeChangeRequestsOptions(tid: string, status = "pending") {
  return queryOptions({
    queryKey: tenantKeys.scopeChangeRequests(tid, status),
    queryFn: () => tenantApi.listScopeChangeRequests(tid, { status }),
    enabled: !!tid,
  });
}

export function tenantAuditOptions(
  tid: string,
  filters?: { category?: string; action?: string; from?: string; to?: string; cursor?: string | null },
) {
  return queryOptions({
    queryKey: tenantKeys.audit(tid, filters as Record<string, unknown> | undefined),
    queryFn: () => tenantApi.listAuditEvents(tid, filters),
    enabled: !!tid,
  });
}

export function tenantPendingTransfersOptions(tid: string) {
  return queryOptions({
    queryKey: tenantKeys.pendingTransfers(tid),
    queryFn: async () => {
      const agents = await tenantApi.listTenantAgents(tid);
      const perAgent = await Promise.all(
        agents.items.map(async (agent) => {
          try {
            return await tenantAgentApi.listTransfers(agent.id);
          } catch {
            return [];
          }
        }),
      );
      return perAgent.flat().filter((transfer) => transfer.status === "pending");
    },
    enabled: !!tid,
  });
}

export function agentTransfersOptions(agentId: string) {
  return queryOptions({
    queryKey: ["tenant", "agent", agentId, "transfers"] as const,
    queryFn: () => tenantAgentApi.listTransfers(agentId),
    enabled: !!agentId,
  });
}

// ---------------------------------------------------------------------------
// Platform console
// ---------------------------------------------------------------------------

export function platformMeOptions() {
  return queryOptions({
    queryKey: platformKeys.me(),
    queryFn: () => platformApi.getMe(),
    retry: false,
  });
}

export function platformTenantsOptions(filters?: {
  status?: string;
  q?: string;
  admin_state?: "ok" | "missing" | "pending";
  cursor?: string | null;
}) {
  return queryOptions({
    queryKey: platformKeys.tenants(filters as Record<string, unknown> | undefined),
    queryFn: () => platformApi.listTenants(filters),
  });
}

export function platformTenantOptions(tid: string) {
  return queryOptions({
    queryKey: platformKeys.tenant(tid),
    queryFn: () => platformApi.getTenant(tid),
    enabled: !!tid,
  });
}

export function platformApplicationsOptions(filters?: {
  status?: string;
  cursor?: string | null;
}) {
  return queryOptions({
    queryKey: platformKeys.applications(filters as Record<string, unknown> | undefined),
    queryFn: () => platformApi.listApplications(filters),
  });
}

export function platformApplicationOptions(id: string) {
  return queryOptions({
    queryKey: platformKeys.application(id),
    queryFn: () => platformApi.getApplication(id),
    enabled: !!id,
  });
}

export function platformMigrationReportOptions(tid: string) {
  return queryOptions({
    queryKey: platformKeys.migration(tid),
    queryFn: () => platformApi.getMigrationReport(tid),
    enabled: !!tid,
  });
}

export function platformAuditOptions(filters?: {
  tenant_id?: string;
  category?: string;
  action?: string;
  from?: string;
  to?: string;
  cursor?: string | null;
}) {
  return queryOptions({
    queryKey: platformKeys.audit(filters as Record<string, unknown> | undefined),
    queryFn: () => platformApi.listAuditEvents(filters),
  });
}

export function platformContentAccessLogOptions(filters?: {
  tenant_id?: string;
  from?: string;
  to?: string;
  cursor?: string | null;
}) {
  return queryOptions({
    queryKey: platformKeys.contentAccessLog(filters as Record<string, unknown> | undefined),
    queryFn: () => platformApi.listContentAccessLog(filters),
  });
}

// Read-only content browser options (§4.7). Every one is a plain GET.

export function platformContentWorkspacesOptions(tid: string) {
  return queryOptions({
    queryKey: platformKeys.contentWorkspaces(tid),
    queryFn: () => platformApi.listContentWorkspaces(tid),
    enabled: !!tid,
  });
}

export function platformContentWorkspaceOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentWorkspace(tid, wid),
    queryFn: () => platformApi.getContentWorkspace(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentProjectsOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentProjects(tid, wid),
    queryFn: () => platformApi.listContentProjects(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentIssuesOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentIssues(tid, wid),
    queryFn: () => platformApi.listContentIssues(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentIssueCommentsOptions(tid: string, wid: string, iid: string) {
  return queryOptions({
    queryKey: platformKeys.contentIssueComments(tid, wid, iid),
    queryFn: () => platformApi.listContentIssueComments(tid, wid, iid),
    enabled: !!tid && !!wid && !!iid,
  });
}

export function platformContentDocsOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentDocs(tid, wid),
    queryFn: () => platformApi.listContentDocs(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentChatSessionsOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentChatSessions(tid, wid),
    queryFn: () => platformApi.listContentChatSessions(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentChatMessagesOptions(tid: string, wid: string, sid: string) {
  return queryOptions({
    queryKey: platformKeys.contentChatMessages(tid, wid, sid),
    queryFn: () => platformApi.listContentChatMessages(tid, wid, sid),
    enabled: !!tid && !!wid && !!sid,
  });
}

export function platformContentAgentsOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentAgents(tid, wid),
    queryFn: () => platformApi.listContentAgents(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentAgentRunsOptions(tid: string, wid: string, aid: string) {
  return queryOptions({
    queryKey: platformKeys.contentAgentRuns(tid, wid, aid),
    queryFn: () => platformApi.listContentAgentRuns(tid, wid, aid),
    enabled: !!tid && !!wid && !!aid,
  });
}

export function platformContentAutopilotsOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentAutopilots(tid, wid),
    queryFn: () => platformApi.listContentAutopilots(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformContentAutopilotRunsOptions(
  tid: string,
  wid: string,
  autopilotId: string,
) {
  return queryOptions({
    queryKey: platformKeys.contentAutopilotRuns(tid, wid, autopilotId),
    queryFn: () => platformApi.listContentAutopilotRuns(tid, wid, autopilotId),
    enabled: !!tid && !!wid && !!autopilotId,
  });
}

export function platformContentAttachmentsOptions(tid: string, wid: string) {
  return queryOptions({
    queryKey: platformKeys.contentAttachments(tid, wid),
    queryFn: () => platformApi.listContentAttachments(tid, wid),
    enabled: !!tid && !!wid,
  });
}

export function platformTenantContentAgentsOptions(tid: string) {
  return queryOptions({
    queryKey: platformKeys.tenantAgentsContent(tid),
    queryFn: () => platformApi.listTenantContentAgents(tid),
    enabled: !!tid,
  });
}

export function platformTenantAgentSessionsOptions(tid: string, aid: string) {
  return queryOptions({
    queryKey: platformKeys.tenantAgentSessions(tid, aid),
    queryFn: () => platformApi.listTenantContentAgentChatSessions(tid, aid),
    enabled: !!tid && !!aid,
  });
}

export function platformTenantAgentMessagesOptions(
  tid: string,
  aid: string,
  sid: string,
) {
  return queryOptions({
    queryKey: platformKeys.tenantAgentMessages(tid, aid, sid),
    queryFn: () => platformApi.listTenantContentAgentChatMessages(tid, aid, sid),
    enabled: !!tid && !!aid && !!sid,
  });
}

export function platformPersonalAgentsOptions(tid: string) {
  return queryOptions({
    queryKey: platformKeys.personalAgentsContent(tid),
    queryFn: () => platformApi.listPersonalAgents(tid),
    enabled: !!tid,
  });
}

export function platformPersonalAgentSessionsOptions(tid: string, aid: string) {
  return queryOptions({
    queryKey: platformKeys.personalAgentSessions(tid, aid),
    queryFn: () => platformApi.listPersonalAgentChatSessions(tid, aid),
    enabled: !!tid && !!aid,
  });
}

export function platformPersonalAgentMessagesOptions(tid: string, aid: string, sid: string) {
  return queryOptions({
    queryKey: platformKeys.personalAgentMessages(tid, aid, sid),
    queryFn: () => platformApi.listPersonalAgentChatMessages(tid, aid, sid),
    enabled: !!tid && !!aid && !!sid,
  });
}

export function platformPersonalAgentRunsOptions(tid: string, aid: string) {
  return queryOptions({
    queryKey: platformKeys.personalAgentRuns(tid, aid),
    queryFn: () => platformApi.listPersonalAgentRuns(tid, aid),
    enabled: !!tid && !!aid,
  });
}

export function platformContentSearchOptions(tid: string, q: string, types?: string) {
  return queryOptions({
    queryKey: [...platformKeys.contentSearch(tid, q), types ?? "all"],
    queryFn: () => platformApi.searchContent(tid, { q, types }),
    enabled: !!tid && q.trim().length > 0,
  });
}

// ---------------------------------------------------------------------------
// Workspace join requests (tenant-scoped workspace feature)
// ---------------------------------------------------------------------------

export function workspaceJoinRequestsOptions(wsId: string) {
  return queryOptions({
    queryKey: joinRequestKeys.list(wsId),
    queryFn: () => tenantWorkspaceApi.listJoinRequests(wsId),
    enabled: !!wsId,
  });
}

/**
 * Tenant-scoped prefix for a specific tenant, exposed so callers can build
 * keys that `switchTenant` invalidates consistently.
 */
export function tenantScopedKey(tid: string | null | undefined, ...parts: unknown[]) {
  return [...tenantQueryKey(tid), ...parts] as const;
}
