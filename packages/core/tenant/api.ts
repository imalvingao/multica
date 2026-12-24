import type { ZodType } from "zod";
import { api } from "../api";
import { ApiError } from "../api/errors";
import { parseWithFallback } from "../api/schema";
import {
  AccessConversionPreviewSchema,
  AccessConversionResultSchema,
  AgentLifecycleMutationSchema,
  AgentTransferListSchema,
  AgentTransferSchema,
  AuditEventListSchema,
  ConflictResolutionResultSchema,
  DirectoryListSchema,
  JoinRequestListSchema,
  JoinRequestSchema,
  MigrationReportSchema,
  MyTenantDetailSchema,
  MyTenantListSchema,
  OnboardingApplicationResponseSchema,
  OnboardingApplicationSchema,
  OnboardingVerificationSendResponseSchema,
  PlatformApplicationListSchema,
  PlatformContentAgentListSchema,
  PlatformContentAgentSchema,
  PlatformContentAttachmentListSchema,
  PlatformContentAttachmentSchema,
  PlatformContentAutopilotListSchema,
  PlatformContentChatSessionListSchema,
  PlatformContentCommentListSchema,
  PlatformContentDocListSchema,
  PlatformContentIssueListSchema,
  PlatformContentMessageListSchema,
  PlatformContentProjectListSchema,
  PlatformContentRunListSchema,
  PlatformContentSearchListSchema,
  PlatformContentWorkspaceListSchema,
  PlatformContentWorkspaceSchema,
  PlatformMeSchema,
  PlatformTenantAdminsSchema,
  PlatformTenantDetailSchema,
  PlatformTenantListSchema,
  PlatformTenantMutationSchema,
  ScopeChangeRequestListSchema,
  ScopeChangeRequestSchema,
  TenantAgentListSchema,
  TenantEnvelopeSchema,
  TenantInvitationEnvelopeSchema,
  TenantInvitationListSchema,
  MyInvitationsEnvelopeSchema,
  TenantMemberListSchema,
  TenantMemberSchema,
  TenantWorkspaceListSchema,
  TenantWorkspaceSummarySchema,
  type ConflictDecision,
  type ConflictResolutionItem,
  type TenantMember,
} from "./schema";

export type { AccessConversionPreview, AccessConversionResult } from "./schema";

function withQuery(path: string, params?: object): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params) as [string, string | number | boolean | undefined | null][]) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

function jsonBody(body: unknown): RequestInit {
  return { body: JSON.stringify(body) };
}

function parseRead<T>(raw: unknown, schema: ZodType<T>, fallback: T, endpoint: string): T {
  return parseWithFallback<T>(raw, schema, fallback, { endpoint });
}

function parseWrite<T>(raw: unknown, schema: ZodType<T>, endpoint: string): T {
  try {
    return schema.parse(raw);
  } catch (err) {
    throw new Error(`Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`);
  }
}

/**
 * PATCH member / admin transfer final contract returns a single member
 * object. Older builds returned a member list or `{admins}` snapshot; unwrap
 * and pick the affected user so upgrades and the final server stay compatible.
 */
function normalizeMemberPayload(
  raw: unknown,
  expectedUserId: string,
  defaultRole?: "admin" | "member",
): unknown {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return raw;
  const obj = raw as Record<string, unknown>;
  if (obj.member && typeof obj.member === "object") return obj.member;
  if (typeof obj.user_id === "string") return obj;
  for (const list of [obj.items, obj.admins]) {
    if (!Array.isArray(list) || list.length === 0) continue;
    const found =
      list.find(
        (item) =>
          item &&
          typeof item === "object" &&
          (item as Record<string, unknown>).user_id === expectedUserId,
      ) ?? list[0];
    if (found && typeof found === "object") {
      const item = { ...(found as Record<string, unknown>) };
      if (!item.role && defaultRole) item.role = defaultRole;
      if (!item.status) item.status = "active";
      return item;
    }
  }
  return raw;
}

export interface PageParams {
  cursor?: string | null;
  limit?: number;
}

export interface OnboardingApplicationInput {
  company_name: string;
  contact_name: string;
  contact_email: string;
  contact_phone: string;
  note?: string;
}

// ---------------------------------------------------------------------------
// Platform console (/api/platform/*) — platform_admin only
// ---------------------------------------------------------------------------

export const platformApi = {
  async getMe() {
    const raw = await api.request("/api/platform/me");
    return parseRead(raw, PlatformMeSchema, { is_platform_admin: false, user_id: "", granted_at: null }, "GET /api/platform/me");
  },

  async listTenants(params?: PageParams & {
    status?: string;
    q?: string;
    admin_state?: "ok" | "missing" | "pending";
  }) {
    const raw = await api.request(
      withQuery("/api/platform/tenants", {
        status: params?.status,
        q: params?.q,
        admin_state: params?.admin_state,
        cursor: params?.cursor,
        limit: params?.limit,
      }),
    );
    return parseRead(raw, PlatformTenantListSchema, { items: [], next_cursor: null }, "GET /api/platform/tenants");
  },

  async createTenant(input: { name: string; admin_email?: string; activate?: boolean }) {
    const raw = await api.request("/api/platform/tenants", {
      method: "POST",
      ...jsonBody({
        name: input.name,
        ...(input.admin_email ? { admin_email: input.admin_email } : {}),
        ...(input.activate === undefined ? {} : { activate: input.activate }),
      }),
    });
    return parseWrite(raw, PlatformTenantMutationSchema, "POST /api/platform/tenants");
  },

  async getTenant(id: string) {
    const raw = await api.request(`/api/platform/tenants/${id}`);
    return parseWrite(raw, PlatformTenantDetailSchema, "GET /api/platform/tenants/{id}");
  },

  async updateTenant(id: string, input: { name?: string }) {
    const raw = await api.request(`/api/platform/tenants/${id}`, {
      method: "PATCH",
      ...jsonBody(input),
    });
    return parseWrite(raw, TenantEnvelopeSchema, "PATCH /api/platform/tenants/{id}");
  },

  async listAdmins(id: string) {
    const raw = await api.request(`/api/platform/tenants/${id}/admins`);
    return parseRead(
      raw,
      PlatformTenantAdminsSchema,
      { admins: [], pending_admin_invitations: [] },
      "GET /api/platform/tenants/{id}/admins",
    );
  },

  async assignAdmin(
    id: string,
    input: { user_id?: string; email?: string; activate?: boolean },
  ) {
    const raw = await api.request(`/api/platform/tenants/${id}/admins`, {
      method: "POST",
      ...jsonBody({
        ...(input.user_id ? { user_id: input.user_id } : {}),
        ...(input.email ? { email: input.email } : {}),
        ...(input.activate === undefined ? {} : { activate: input.activate }),
      }),
    });
    return parseWrite(raw, PlatformTenantMutationSchema, "POST /api/platform/tenants/{id}/admins");
  },

  async revokeAdmin(id: string, userId: string) {
    const raw = await api.request(`/api/platform/tenants/${id}/admins/${userId}`, {
      method: "DELETE",
    });
    return parseWrite(raw, TenantEnvelopeSchema, "DELETE /api/platform/tenants/{id}/admins/{userId}");
  },

  async activateTenant(id: string) {
    const raw = await api.request(`/api/platform/tenants/${id}/activate`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, TenantEnvelopeSchema, "POST /api/platform/tenants/{id}/activate");
  },

  async suspendTenant(id: string, reason: string) {
    const raw = await api.request(`/api/platform/tenants/${id}/suspend`, {
      method: "POST",
      ...jsonBody({ reason }),
    });
    return parseWrite(raw, TenantEnvelopeSchema, "POST /api/platform/tenants/{id}/suspend");
  },

  async resumeTenant(id: string) {
    const raw = await api.request(`/api/platform/tenants/${id}/resume`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, TenantEnvelopeSchema, "POST /api/platform/tenants/{id}/resume");
  },

  async listApplications(params?: PageParams & { status?: string }) {
    const raw = await api.request(withQuery("/api/platform/applications", params));
    return parseRead(raw, PlatformApplicationListSchema, { items: [], next_cursor: null }, "GET /api/platform/applications");
  },

  async getApplication(id: string) {
    const raw = await api.request(`/api/platform/applications/${id}`);
    const unwrapped =
      raw && typeof raw === "object" && !Array.isArray(raw) && "application" in raw
        ? (raw as { application: unknown }).application
        : raw;
    return parseWrite(unwrapped, OnboardingApplicationSchema, "GET /api/platform/applications/{id}");
  },

  async approveApplication(id: string, note?: string) {
    const raw = await api.request(`/api/platform/applications/${id}/approve`, {
      method: "POST",
      ...jsonBody({ ...(note ? { note } : {}) }),
    });
    return parseWrite(raw, PlatformTenantMutationSchema, "POST /api/platform/applications/{id}/approve");
  },

  async rejectApplication(id: string, reason: string) {
    const raw = await api.request(`/api/platform/applications/${id}/reject`, {
      method: "POST",
      ...jsonBody({ reason }),
    });
    return parseWrite(raw, TenantEnvelopeSchema, "POST /api/platform/applications/{id}/reject");
  },

  async getMigrationReport(tenantId: string) {
    const raw = await api.request(`/api/platform/tenants/${tenantId}/migration/reports`);
    return parseRead(
      raw,
      MigrationReportSchema,
      { tenant_id: tenantId, readiness: { ready_for_tenant_mode: false, blockers: [] }, conflicts: [], pending_project_count: 0, pending_guest_count: 0 },
      "GET /api/platform/tenants/{tid}/migration/reports",
    );
  },

  async resolveMigrationConflicts(tenantId: string, items: ConflictResolutionItem[]) {
    const raw = await api.request(`/api/platform/tenants/${tenantId}/migration/conflicts/resolve`, {
      method: "POST",
      ...jsonBody({ items }),
    });
    return parseWrite(raw, ConflictResolutionResultSchema, "POST /api/platform/tenants/{tid}/migration/conflicts/resolve");
  },

  async listAuditEvents(params?: PageParams & {
    tenant_id?: string;
    category?: string;
    action?: string;
    from?: string;
    to?: string;
  }) {
    const raw = await api.request(withQuery("/api/platform/audit-events", params));
    return parseRead(raw, AuditEventListSchema, { items: [], next_cursor: null }, "GET /api/platform/audit-events");
  },

  async listContentAccessLog(params?: PageParams & { tenant_id?: string; from?: string; to?: string }) {
    const raw = await api.request(withQuery("/api/platform/content-access-log", params));
    return parseRead(raw, AuditEventListSchema, { items: [], next_cursor: null }, "GET /api/platform/content-access-log");
  },

  // Read-only content namespace (§4.7). No write methods exist by design.
  async listContentWorkspaces(tenantId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces`, params));
    return parseRead(raw, PlatformContentWorkspaceListSchema, { items: [], next_cursor: null }, "GET platform content workspaces");
  },
  async getContentWorkspace(tenantId: string, workspaceId: string) {
    const raw = await api.request(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}`);
    return parseWrite(raw, PlatformContentWorkspaceSchema, "GET platform content workspace");
  },
  async listContentProjects(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/projects`, params));
    return parseRead(raw, PlatformContentProjectListSchema, { items: [], next_cursor: null }, "GET platform content projects");
  },
  async listContentIssues(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/issues`, params));
    return parseRead(raw, PlatformContentIssueListSchema, { items: [], next_cursor: null }, "GET platform content issues");
  },
  async listContentIssueComments(tenantId: string, workspaceId: string, issueId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/issues/${issueId}/comments`, params));
    return parseRead(raw, PlatformContentCommentListSchema, { items: [], next_cursor: null }, "GET platform content comments");
  },
  async listContentDocs(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/docs`, params));
    return parseRead(raw, PlatformContentDocListSchema, { items: [], next_cursor: null }, "GET platform content docs");
  },
  async listContentChatSessions(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/chat-sessions`, params));
    return parseRead(raw, PlatformContentChatSessionListSchema, { items: [], next_cursor: null }, "GET platform content chat sessions");
  },
  async listContentChatMessages(tenantId: string, workspaceId: string, sessionId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/chat-sessions/${sessionId}/messages`, params));
    return parseRead(raw, PlatformContentMessageListSchema, { items: [], next_cursor: null }, "GET platform content chat messages");
  },
  async listContentAgents(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/agents`, params));
    return parseRead(raw, PlatformContentAgentListSchema, { items: [], next_cursor: null }, "GET platform content agents");
  },
  async listContentAgentRuns(tenantId: string, workspaceId: string, agentId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/agents/${agentId}/runs`, params));
    return parseRead(raw, PlatformContentRunListSchema, { items: [], next_cursor: null }, "GET platform content agent runs");
  },
  async listContentAutopilots(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/autopilots`, params));
    return parseRead(raw, PlatformContentAutopilotListSchema, { items: [], next_cursor: null }, "GET platform content autopilots");
  },
  async listContentAutopilotRuns(tenantId: string, workspaceId: string, autopilotId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/autopilots/${autopilotId}/runs`, params));
    return parseRead(raw, PlatformContentRunListSchema, { items: [], next_cursor: null }, "GET platform content autopilot runs");
  },
  async listContentAttachments(tenantId: string, workspaceId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/attachments`, params));
    return parseRead(raw, PlatformContentAttachmentListSchema, { items: [], next_cursor: null }, "GET platform content attachments");
  },
  async getContentAttachment(tenantId: string, workspaceId: string, attachmentId: string) {
    const raw = await api.request(`/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/attachments/${attachmentId}`);
    return parseWrite(raw, PlatformContentAttachmentSchema, "GET platform content attachment");
  },
  async listTenantContentAgents(tenantId: string, params?: PageParams & { scope_type?: string }) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/agents`, params));
    return parseRead(raw, PlatformContentAgentListSchema, { items: [], next_cursor: null }, "GET platform content tenant agents");
  },
  async getTenantContentAgent(tenantId: string, agentId: string) {
    const raw = await api.request(`/api/platform/tenants/${tenantId}/content/agents/${agentId}`);
    return parseWrite(raw, PlatformContentAgentSchema, "GET platform content agent");
  },
  async listTenantContentAgentRuns(tenantId: string, agentId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/agents/${agentId}/runs`, params));
    return parseRead(raw, PlatformContentRunListSchema, { items: [], next_cursor: null }, "GET platform content agent runs");
  },
  async listTenantContentAgentChatSessions(tenantId: string, agentId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/agents/${agentId}/chat-sessions`, params));
    return parseRead(raw, PlatformContentChatSessionListSchema, { items: [], next_cursor: null }, "GET platform tenant agent chat sessions");
  },
  async listTenantContentAgentChatMessages(tenantId: string, agentId: string, sessionId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/agents/${agentId}/chat-sessions/${sessionId}/messages`, params));
    return parseRead(raw, PlatformContentMessageListSchema, { items: [], next_cursor: null }, "GET platform tenant agent chat messages");
  },
  async listPersonalAgents(tenantId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/personal-agents`, params));
    return parseRead(raw, PlatformContentAgentListSchema, { items: [], next_cursor: null }, "GET platform content personal agents");
  },
  async listPersonalAgentChatSessions(tenantId: string, agentId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/personal-agents/${agentId}/chat-sessions`, params));
    return parseRead(raw, PlatformContentChatSessionListSchema, { items: [], next_cursor: null }, "GET platform personal agent chat sessions");
  },
  async listPersonalAgentChatMessages(tenantId: string, agentId: string, sessionId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/personal-agents/${agentId}/chat-sessions/${sessionId}/messages`, params));
    return parseRead(raw, PlatformContentMessageListSchema, { items: [], next_cursor: null }, "GET platform personal agent messages");
  },
  async listPersonalAgentRuns(tenantId: string, agentId: string, params?: PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/personal-agents/${agentId}/runs`, params));
    return parseRead(raw, PlatformContentRunListSchema, { items: [], next_cursor: null }, "GET platform personal agent runs");
  },
  async searchContent(tenantId: string, params: { q: string; types?: string } & PageParams) {
    const raw = await api.request(withQuery(`/api/platform/tenants/${tenantId}/content/search`, params));
    return parseRead(raw, PlatformContentSearchListSchema, { items: [], next_cursor: null }, "GET platform content search");
  },
  /** Streams a whitelisted attachment; audited per request server-side. */
  async downloadWorkspaceAttachment(tenantId: string, workspaceId: string, attachmentId: string) {
    return api.fetchBlob(
      `/api/platform/tenants/${tenantId}/content/workspaces/${workspaceId}/attachments/${attachmentId}/download`,
    );
  },
  async downloadPersonalAgentAttachment(tenantId: string, agentId: string, attachmentId: string) {
    return api.fetchBlob(
      `/api/platform/tenants/${tenantId}/content/personal-agents/${agentId}/attachments/${attachmentId}/download`,
    );
  },
};

// ---------------------------------------------------------------------------
// Onboarding (/api/onboarding/*) — any signed-in user, no tenant needed
// ---------------------------------------------------------------------------

export const onboardingApi = {
  async createApplication(input: OnboardingApplicationInput) {
    const raw = await api.request("/api/onboarding/applications", {
      method: "POST",
      ...jsonBody(input),
    });
    return parseWrite(raw, OnboardingApplicationResponseSchema, "POST /api/onboarding/applications").application;
  },

  async getMine() {
    // No application yet: the server answers 404 or `{application: null}`.
    let raw: unknown;
    try {
      raw = await api.request("/api/onboarding/applications/mine");
    } catch (err) {
      if (err instanceof ApiError && (err.status === 404 || err.status === 405)) return null;
      throw err;
    }
    if (raw == null) return null;
    const parsed = OnboardingApplicationResponseSchema.safeParse(raw);
    return parsed.success ? parsed.data.application : null;
  },

  async getApplication(id: string) {
    const raw = await api.request(`/api/onboarding/applications/${id}`);
    return parseWrite(raw, OnboardingApplicationResponseSchema, "GET /api/onboarding/applications/{id}").application;
  },

  async updateApplication(id: string, input: Partial<OnboardingApplicationInput>) {
    const raw = await api.request(`/api/onboarding/applications/${id}`, {
      method: "PATCH",
      ...jsonBody(input),
    });
    return parseWrite(raw, OnboardingApplicationResponseSchema, "PATCH /api/onboarding/applications/{id}").application;
  },

  async sendVerification(id: string, channel: "email" | "phone") {
    const raw = await api.request(`/api/onboarding/applications/${id}/verification/send`, {
      method: "POST",
      ...jsonBody({ channel }),
    });
    return parseWrite(raw, OnboardingVerificationSendResponseSchema, "POST /api/onboarding/applications/{id}/verification/send");
  },

  async verifyCode(id: string, channel: "email" | "phone", code: string) {
    const raw = await api.request(`/api/onboarding/applications/${id}/verification/verify`, {
      method: "POST",
      ...jsonBody({ channel, code }),
    });
    return parseWrite(raw, OnboardingApplicationResponseSchema, "POST /api/onboarding/applications/{id}/verification/verify").application;
  },

  async submit(id: string) {
    const raw = await api.request(`/api/onboarding/applications/${id}/submit`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, OnboardingApplicationResponseSchema, "POST /api/onboarding/applications/{id}/submit").application;
  },
};

// ---------------------------------------------------------------------------
// Tenant console (/api/tenants/*)
// ---------------------------------------------------------------------------

export interface TenantInvitationInput {
  email: string;
  role: "admin" | "member";
}

export const tenantApi = {
  async listMine() {
    const raw = await api.request("/api/tenants");
    return parseRead(raw, MyTenantListSchema, { items: [] }, "GET /api/tenants");
  },

  async getTenant(tenantId: string) {
    const raw = await api.request(`/api/tenants/${tenantId}`);
    return parseWrite(raw, MyTenantDetailSchema, "GET /api/tenants/{tid}");
  },

  async getDirectory(tenantId: string) {
    const raw = await api.request(`/api/tenants/${tenantId}/directory`);
    return parseRead(raw, DirectoryListSchema, { items: [] }, "GET /api/tenants/{tid}/directory").items;
  },

  async updateTenant(tenantId: string, input: { name?: string }) {
    const raw = await api.request(`/api/tenants/${tenantId}`, {
      method: "PATCH",
      ...jsonBody(input),
    });
    return parseWrite(raw, TenantEnvelopeSchema, "PATCH /api/tenants/{tid}");
  },

  async listMembers(tenantId: string, includeRestricted = false) {
    const raw = await api.request(
      withQuery(`/api/tenants/${tenantId}/members`, {
        include_restricted: includeRestricted ? "true" : undefined,
      }),
    );
    return parseRead(
      raw,
      TenantMemberListSchema,
      { items: [], restricted_items: [] },
      "GET /api/tenants/{tid}/members",
    );
  },

  async updateMember(
    tenantId: string,
    userId: string,
    input: { role?: "admin" | "member"; department?: string; title?: string },
  ): Promise<TenantMember> {
    const raw = await api.request(`/api/tenants/${tenantId}/members/${userId}`, {
      method: "PATCH",
      ...jsonBody(input),
    });
    return parseWrite(
      normalizeMemberPayload(raw, userId, input.role),
      TenantMemberSchema,
      "PATCH /api/tenants/{tid}/members/{userId}",
    );
  },

  async removeMember(tenantId: string, userId: string) {
    await api.request(`/api/tenants/${tenantId}/members/${userId}`, { method: "DELETE" });
  },

  async leave(tenantId: string) {
    await api.request(`/api/tenants/${tenantId}/leave`, { method: "POST", ...jsonBody({}) });
  },

  async adminTransfer(
    tenantId: string,
    input: { user_id: string; demote_self?: boolean },
  ): Promise<TenantMember> {
    const raw = await api.request(`/api/tenants/${tenantId}/admin-transfer`, {
      method: "POST",
      ...jsonBody(input),
    });
    return parseWrite(
      normalizeMemberPayload(raw, input.user_id, "admin"),
      TenantMemberSchema,
      "POST /api/tenants/{tid}/admin-transfer",
    );
  },

  async listMyTenantInvitations() {
    const raw = await api.request("/api/invitations");
    return parseRead(
      raw,
      MyInvitationsEnvelopeSchema,
      { workspace_invitations: [], tenant_invitations: [] },
      "GET /api/invitations",
    ).tenant_invitations.filter((invitation) => invitation.status === "pending");
  },

  async listInvitations(tenantId: string) {
    const raw = await api.request(`/api/tenants/${tenantId}/invitations`);
    return parseRead(raw, TenantInvitationListSchema, { items: [] }, "GET /api/tenants/{tid}/invitations").items;
  },

  async createInvitation(tenantId: string, input: TenantInvitationInput) {
    const raw = await api.request(`/api/tenants/${tenantId}/invitations`, {
      method: "POST",
      ...jsonBody(input),
    });
    return parseWrite(raw, TenantInvitationEnvelopeSchema, "POST /api/tenants/{tid}/invitations");
  },

  async revokeInvitation(tenantId: string, invitationId: string) {
    await api.request(`/api/tenants/${tenantId}/invitations/${invitationId}`, { method: "DELETE" });
  },

  async acceptInvitation(invitationId: string) {
    await api.request(`/api/invitations/${invitationId}/accept`, { method: "POST", ...jsonBody({}) });
  },

  async declineInvitation(invitationId: string) {
    await api.request(`/api/invitations/${invitationId}/decline`, { method: "POST", ...jsonBody({}) });
  },

  async listWorkspaces(tenantId: string) {
    const raw = await api.request(`/api/tenants/${tenantId}/workspaces`);
    return parseRead(raw, TenantWorkspaceListSchema, { items: [] }, "GET /api/tenants/{tid}/workspaces").items;
  },

  async createWorkspace(tenantId: string, input: { name: string; slug?: string }) {
    const raw = await api.request(`/api/tenants/${tenantId}/workspaces`, {
      method: "POST",
      ...jsonBody(input),
    });
    return parseWrite(raw, TenantWorkspaceSummarySchema, "POST /api/tenants/{tid}/workspaces");
  },

  async listAuditEvents(
    tenantId: string,
    params?: PageParams & { category?: string; action?: string; from?: string; to?: string },
  ) {
    const raw = await api.request(withQuery(`/api/tenants/${tenantId}/audit-events`, params));
    return parseRead(raw, AuditEventListSchema, { items: [], next_cursor: null }, "GET /api/tenants/{tid}/audit-events");
  },

  async listTenantAgents(tenantId: string, params?: PageParams & { scope_type?: string }) {
    const raw = await api.request(withQuery(`/api/tenants/${tenantId}/agents`, params));
    return parseRead(
      raw,
      TenantAgentListSchema,
      { items: [], pending_scope_change_count: 0, pending_transfer_count: 0 },
      "GET /api/tenants/{tid}/agents",
    );
  },

  async getMigrationReport(tenantId: string) {
    const raw = await api.request(`/api/tenants/${tenantId}/migration/reports`);
    return parseRead(
      raw,
      MigrationReportSchema,
      { tenant_id: tenantId, readiness: { ready_for_tenant_mode: false, blockers: [] }, conflicts: [], pending_project_count: 0, pending_guest_count: 0 },
      "GET /api/tenants/{tid}/migration/reports",
    );
  },

  async resolveMigrationConflicts(tenantId: string, items: ConflictResolutionItem[]) {
    const raw = await api.request(`/api/tenants/${tenantId}/migration/conflicts/resolve`, {
      method: "POST",
      ...jsonBody({ items }),
    });
    return parseWrite(raw, ConflictResolutionResultSchema, "POST /api/tenants/{tid}/migration/conflicts/resolve");
  },

  async batchConvertProjectAccess(
    tenantId: string,
    items: { workspace_id: string; project_id: string; expected_hash: string }[],
    confirm = true,
  ) {
    const raw = await api.request(`/api/tenants/${tenantId}/migration/access-conversion/batch`, {
      method: "POST",
      ...jsonBody({ items, confirm }),
    });
    return parseWrite(raw, ConflictResolutionResultSchema, "POST /api/tenants/{tid}/migration/access-conversion/batch");
  },

  async listScopeChangeRequests(tenantId: string, params?: PageParams & { status?: string }) {
    const raw = await api.request(withQuery(`/api/tenants/${tenantId}/scope-change-requests`, params));
    return parseRead(raw, ScopeChangeRequestListSchema, { items: [] }, "GET /api/tenants/{tid}/scope-change-requests").items;
  },
};

// ---------------------------------------------------------------------------
// Workspace / project / agent extensions (§6.2D)
// ---------------------------------------------------------------------------

export const tenantWorkspaceApi = {
  async listJoinRequests(workspaceId: string) {
    const raw = await api.request(`/api/workspaces/${workspaceId}/join-requests`);
    return parseRead(raw, JoinRequestListSchema, { items: [] }, "GET /api/workspaces/{id}/join-requests").items;
  },
  async createJoinRequest(workspaceId: string, input: { message?: string }) {
    const raw = await api.request(`/api/workspaces/${workspaceId}/join-requests`, {
      method: "POST",
      ...jsonBody({ ...(input.message ? { message: input.message } : {}) }),
    });
    return parseWrite(raw, JoinRequestSchema, "POST /api/workspaces/{id}/join-requests");
  },
  async approveJoinRequest(workspaceId: string, requestId: string) {
    const raw = await api.request(`/api/workspaces/${workspaceId}/join-requests/${requestId}/approve`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, JoinRequestSchema, "POST /api/workspaces/{id}/join-requests/{reqId}/approve");
  },
  async rejectJoinRequest(workspaceId: string, requestId: string) {
    const raw = await api.request(`/api/workspaces/${workspaceId}/join-requests/${requestId}/reject`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, JoinRequestSchema, "POST /api/workspaces/{id}/join-requests/{reqId}/reject");
  },
  async previewAccessConversion(workspaceId: string, projectId: string) {
    const raw = await api.request(`/api/workspaces/${workspaceId}/projects/${projectId}/access-conversion`, {
      method: "POST",
      ...jsonBody({ mode: "preview" }),
    });
    return parseWrite(raw, AccessConversionPreviewSchema, "POST /api/workspaces/{id}/projects/{pid}/access-conversion");
  },
  async applyAccessConversion(workspaceId: string, projectId: string, expectedHash: string) {
    const raw = await api.request(`/api/workspaces/${workspaceId}/projects/${projectId}/access-conversion`, {
      method: "POST",
      ...jsonBody({ mode: "apply", expected_hash: expectedHash }),
    });
    return parseWrite(raw, AccessConversionResultSchema, "POST /api/workspaces/{id}/projects/{pid}/access-conversion");
  },
};

export const tenantAgentApi = {
  async createScopeChangeRequest(
    agentId: string,
    input: { to_scope_type: string; to_scope_id: string; reason?: string },
  ) {
    const raw = await api.request(`/api/agents/${agentId}/scope-change-requests`, {
      method: "POST",
      ...jsonBody(input),
    });
    return parseWrite(raw, ScopeChangeRequestSchema, "POST /api/agents/{id}/scope-change-requests");
  },
  async listScopeChangeRequests(agentId: string) {
    const raw = await api.request(`/api/agents/${agentId}/scope-change-requests`);
    return parseRead(raw, ScopeChangeRequestListSchema, { items: [] }, "GET /api/agents/{id}/scope-change-requests").items;
  },
  async approveScopeChangeRequest(agentId: string, requestId: string) {
    const raw = await api.request(`/api/agents/${agentId}/scope-change-requests/${requestId}/approve`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, ScopeChangeRequestSchema, "POST /api/agents/{id}/scope-change-requests/{reqId}/approve");
  },
  async rejectScopeChangeRequest(agentId: string, requestId: string) {
    const raw = await api.request(`/api/agents/${agentId}/scope-change-requests/${requestId}/reject`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, ScopeChangeRequestSchema, "POST /api/agents/{id}/scope-change-requests/{reqId}/reject");
  },
  async createTransfer(agentId: string, input: { to_user_id: string; reason?: string }) {
    const raw = await api.request(`/api/agents/${agentId}/transfers`, {
      method: "POST",
      ...jsonBody(input),
    });
    return parseWrite(raw, AgentTransferSchema, "POST /api/agents/{id}/transfers");
  },
  async listTransfers(agentId: string) {
    const raw = await api.request(`/api/agents/${agentId}/transfers`);
    return parseRead(raw, AgentTransferListSchema, { items: [] }, "GET /api/agents/{id}/transfers").items;
  },
  async acceptTransfer(agentId: string, transferId: string) {
    const raw = await api.request(`/api/agents/${agentId}/transfers/${transferId}/accept`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, AgentTransferSchema, "POST /api/agents/{id}/transfers/{tid}/accept");
  },
  async rejectTransfer(agentId: string, transferId: string) {
    const raw = await api.request(`/api/agents/${agentId}/transfers/${transferId}/reject`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, AgentTransferSchema, "POST /api/agents/{id}/transfers/{tid}/reject");
  },
  async pause(agentId: string, input?: { reason?: string }) {
    const raw = await api.request(`/api/agents/${agentId}/pause`, {
      method: "POST",
      ...jsonBody({ ...(input?.reason ? { reason: input.reason } : {}) }),
    });
    return parseWrite(raw, AgentLifecycleMutationSchema, "POST /api/agents/{id}/pause");
  },
  async resume(agentId: string) {
    const raw = await api.request(`/api/agents/${agentId}/resume`, {
      method: "POST",
      ...jsonBody({}),
    });
    return parseWrite(raw, AgentLifecycleMutationSchema, "POST /api/agents/{id}/resume");
  },
  async listPendingTransfers(tenantId: string) {
    const raw = await api.request(withQuery(`/api/tenants/${tenantId}/agents`, { pending: "transfer" }));
    return parseRead(raw, AgentTransferListSchema, { items: [] }, "GET /api/tenants/{tid}/agents?pending=transfer").items;
  },
};

export function describeConflictDecision(decision: ConflictDecision): string {
  switch (decision) {
    case "convert_project":
      return "convert_project";
    case "keep_legacy":
      return "keep_legacy";
    case "promote_member":
      return "promote_member";
    case "keep_guest":
      return "keep_guest";
  }
}
