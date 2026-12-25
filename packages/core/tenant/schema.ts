import { z } from "zod";

/**
 * Multi-tenant SaaS contract types and lenient Zod schemas
 * (architecture design v1.1.1 §6.2).
 *
 * Every UI-consumed payload is parsed through these schemas so installed
 * desktop clients survive newer backends (unknown fields are stripped by the
 * `.loose()` objects / tolerated by `.catch()` fallbacks). Unknown enum values
 * degrade to a safe string instead of crashing the page.
 */

const optionalString = z.preprocess(
  (value) => (value == null ? undefined : typeof value === "string" ? value : String(value)),
  z.string().optional(),
);

const nullableString = z.preprocess(
  (value) => (value == null ? null : typeof value === "string" ? value : String(value)),
  z.string().nullable(),
);

const boolWithDefault = (fallback: boolean) =>
  z.preprocess(
    (value) => (typeof value === "boolean" ? value : undefined),
    z.boolean().default(fallback),
  );

const numberWithDefault = (fallback: number) =>
  z.preprocess(
    (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
    z.number().default(fallback),
  );

export const listOf = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(schema).default([]),
  );

export const TENANT_STATUSES = [
  "pending_verification",
  "pending_review",
  "pending_admin",
  "rejected",
  "active",
  "suspended",
] as const;
export type TenantStatus = (typeof TENANT_STATUSES)[number];

export const TENANT_SOURCES = ["self_service", "platform", "migration"] as const;
export type TenantSource = (typeof TENANT_SOURCES)[number];

export const TENANT_ROLES = ["admin", "member", "guest"] as const;
export type TenantRole = (typeof TENANT_ROLES)[number];

export const TENANT_MEMBERSHIP_STATUSES = [
  "active",
  "restricted",
  "left",
  "removed",
] as const;
export type TenantMembershipStatus = (typeof TENANT_MEMBERSHIP_STATUSES)[number];

export const AGENT_SCOPE_TYPES = [
  "tenant",
  "workspace",
  "project",
  "personal",
] as const;
export type AgentScopeType = (typeof AGENT_SCOPE_TYPES)[number];

export const AGENT_LIFECYCLE_STATUSES = [
  "active",
  "paused_pending_transfer",
  "suspended",
  "archived",
] as const;
export type AgentLifecycleStatus = (typeof AGENT_LIFECYCLE_STATUSES)[number];

export const TENANT_MODE_VALUES = ["legacy", "dual", "tenant"] as const;
export type TenantMode = (typeof TENANT_MODE_VALUES)[number];

export const VERIFICATION_MODES = [
  "smtp",
  "resend",
  "log",
  "sms",
  "aliyun",
  "tencent",
] as const;
export type VerificationMode = (typeof VERIFICATION_MODES)[number];

export const TenantStatusSchema = z.enum(TENANT_STATUSES).catch("pending_review");
export const TenantRoleSchema = z.enum(TENANT_ROLES).catch("member");
export const TenantSourceSchema = z.enum(TENANT_SOURCES).catch("platform");

export const TenantSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    status: TenantStatusSchema,
    source: TenantSourceSchema,
    contact_name: nullableString,
    contact_email: nullableString,
    contact_phone: nullableString,
    contact_title: nullableString,
    application_note: nullableString,
    review_note: nullableString,
    reviewed_by: nullableString,
    reviewed_at: nullableString,
    submitted_at: nullableString,
    activated_at: nullableString,
    suspended_at: nullableString,
    suspend_reason: nullableString,
    authz_version: numberWithDefault(1),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();
export type Tenant = z.infer<typeof TenantSchema>;

/**
 * Single-tenant responses come either as a bare Tenant or wrapped in
 * `{ tenant: ... }` depending on the endpoint; accept both.
 */
export const TenantEnvelopeSchema = z.preprocess(
  (value) =>
    value && typeof value === "object" && !Array.isArray(value) && "tenant" in value
      ? (value as { tenant: unknown }).tenant
      : value,
  TenantSchema,
);

/** Governance view of one agent returned by `GET /api/tenants/{tid}/agents`. */
export const TenantAgentSummarySchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    description: nullableString,
    scope_type: optionalString,
    scope_id: nullableString,
    lifecycle_status: optionalString,
    manager_user_id: nullableString,
    created_at: z.string().default(""),
  })
  .loose();
export type TenantAgentSummary = z.infer<typeof TenantAgentSummarySchema>;
export const TenantAgentListSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    return {
      ...obj,
      pending_scope_change_count:
        obj.pending_scope_change_count ?? obj.pending_scope_changes ?? 0,
      pending_transfer_count: obj.pending_transfer_count ?? obj.pending_transfers ?? 0,
    };
  },
  z
    .object({
      items: listOf(TenantAgentSummarySchema),
      pending_scope_change_count: numberWithDefault(0),
      pending_transfer_count: numberWithDefault(0),
    })
    .loose(),
);

/** One row of `GET /api/tenants` — tenants the caller actively belongs to. */
export const MyTenantSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    status: TenantStatusSchema,
    role: z.enum(["admin", "member"]).nullable().catch(null),
    workspace_ids: listOf(z.string()),
    pending: boolWithDefault(false),
  })
  .loose();
export type MyTenant = z.infer<typeof MyTenantSchema>;

export const MyTenantListSchema = z
  .object({ items: listOf(MyTenantSchema) })
  .loose();

export const MyTenantDetailSchema = TenantSchema.extend({
  my_role: z.enum(["admin", "member"]).nullable().catch(null),
  workspaces: listOf(
    z
      .object({
        id: z.string(),
        name: z.string().default(""),
        slug: z.string().default(""),
        role: optionalString,
        join_state: optionalString,
      })
      .loose(),
  ),
}).loose();
export type MyTenantDetail = z.infer<typeof MyTenantDetailSchema>;

export const DirectoryEntrySchema = z
  .object({
    user_id: z.string(),
    name: z.string().default(""),
    avatar_url: nullableString,
    department: z.string().default(""),
    title: z.string().default(""),
    joined_at: nullableString,
  })
  .loose();
export type DirectoryEntry = z.infer<typeof DirectoryEntrySchema>;
export const DirectoryListSchema = z.object({ items: listOf(DirectoryEntrySchema) }).loose();

export const TenantMemberSchema = z
  .object({
    user_id: z.string(),
    name: z.string().default(""),
    email: z.string().default(""),
    role: TenantRoleSchema,
    status: z.enum(TENANT_MEMBERSHIP_STATUSES).catch("active"),
    department: z.string().default(""),
    title: z.string().default(""),
    invited_by: nullableString,
    joined_at: nullableString,
    left_at: nullableString,
    last_active_at: nullableString,
  })
  .loose();
export type TenantMember = z.infer<typeof TenantMemberSchema>;
export const TenantMemberListSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    // §6.2C final contract is `restricted_items`; older dual/tenant builds
    // returned `restricted_guests`. Normalize both so migrated guests never
    // silently disappear from the pending-confirmation group.
    return {
      ...obj,
      items: obj.items ?? [],
      restricted_items: obj.restricted_items ?? obj.restricted_guests ?? [],
    };
  },
  z
    .object({ items: listOf(TenantMemberSchema), restricted_items: listOf(TenantMemberSchema) })
    .loose(),
);

export const TenantInvitationSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    // Tenant admin lists mask the address as `email`; the inbox contract uses
    // `invitee_email`. Accept either spelling.
    return {
      ...obj,
      invitee_email:
        obj.invitee_email ?? obj.email ?? obj.masked_email ?? "",
    };
  },
  z
    .object({
      id: z.string(),
      tenant_id: z.string().default(""),
      tenant_name: optionalString,
      inviter_id: optionalString,
      invitee_email: z.string().default(""),
      role: z.enum(["admin", "member"]).catch("member"),
      status: z
        .enum(["pending", "accepted", "declined", "expired", "revoked"])
        .catch("pending"),
      expires_at: nullableString,
      accepted_at: nullableString,
      accepted_by: nullableString,
      created_at: z.string().default(""),
    })
    .loose(),
);
export type TenantInvitation = z.infer<typeof TenantInvitationSchema>;

export const TenantInvitationEnvelopeSchema = z.preprocess(
  (value) =>
    value && typeof value === "object" && !Array.isArray(value) && "invitation" in value
      ? (value as { invitation: unknown }).invitation
      : value,
  TenantInvitationSchema,
);

export const TenantInvitationListSchema = z
  .object({ items: listOf(TenantInvitationSchema) })
  .loose();

/** Workspace invitation row returned inside the extended `/api/invitations`. */
export const WorkspaceInvitationSchema = z
  .object({
    id: z.string(),
    workspace_id: z.string().default(""),
    inviter_id: z.string().default(""),
    invitee_email: z.string().default(""),
    invitee_user_id: nullableString,
    role: z.enum(["owner", "admin", "member", "guest"]).catch("member"),
    status: z.enum(["pending", "accepted", "declined", "expired"]).catch("pending"),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
    expires_at: z.string().default(""),
    inviter_name: optionalString,
    inviter_email: optionalString,
    workspace_name: optionalString,
    project_ids: z.array(z.string()).optional(),
  })
  .loose();
export type WorkspaceInvitation = z.infer<typeof WorkspaceInvitationSchema>;

/**
 * `GET /api/invitations` returns workspace and enterprise invitations in one
 * payload. Older servers return a bare workspace invitation array.
 */
export const MyInvitationsEnvelopeSchema = z.preprocess(
  (value) => {
    if (Array.isArray(value)) {
      return { workspace_invitations: value, tenant_invitations: [] };
    }
    if (value && typeof value === "object") {
      const obj = value as Record<string, unknown>;
      return {
        tenant_invitations:
          obj.tenant_invitations ?? obj.tenantInvitations ?? obj.tenants ?? obj.tenant ?? [],
        workspace_invitations:
          obj.workspace_invitations ??
          obj.workspaceInvitations ??
          obj.workspaces ??
          obj.workspace ??
          obj.invitations ??
          obj.items ??
          [],
      };
    }
    return { workspace_invitations: [], tenant_invitations: [] };
  },
  z
    .object({
      tenant_invitations: listOf(TenantInvitationSchema),
      workspace_invitations: listOf(WorkspaceInvitationSchema),
    })
    .loose(),
);

export const TenantWorkspaceSummarySchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    slug: z.string().default(""),
    member_count: numberWithDefault(0),
    role: optionalString,
    join_state: optionalString,
    created_at: z.string().default(""),
    archived_at: nullableString,
  })
  .loose();
export type TenantWorkspaceSummary = z.infer<typeof TenantWorkspaceSummarySchema>;
export const TenantWorkspaceListSchema = z
  .object({ items: listOf(TenantWorkspaceSummarySchema) })
  .loose();

export const AuditEventSchema = z
  .object({
    id: z.string(),
    occurred_at: z.string().default(""),
    tenant_id: nullableString,
    workspace_id: nullableString,
    project_id: nullableString,
    category: z.string().default(""),
    action: z.string().default(""),
    actor_type: z.string().default(""),
    actor_id: nullableString,
    target_type: nullableString,
    target_id: nullableString,
    result: z.string().default("success"),
    reason_code: nullableString,
    metadata: z.record(z.string(), z.unknown()).catch({}),
    request_id: nullableString,
    ip: nullableString,
  })
  .loose();
export type AuditEvent = z.infer<typeof AuditEventSchema>;
export const AuditEventListSchema = z
  .object({
    items: listOf(AuditEventSchema),
    next_cursor: nullableString,
    total: z.number().optional(),
  })
  .loose();

// ---------------------------------------------------------------------------
// Onboarding / self-service application (§6.2B)
// ---------------------------------------------------------------------------

export const OnboardingApplicationSchema = z
  .object({
    id: z.string(),
    status: TenantStatusSchema,
    company_name: z.string().default(""),
    contact_name: z.string().default(""),
    contact_email: z.string().default(""),
    contact_phone: z.string().default(""),
    note: nullableString,
    email_verified: boolWithDefault(false),
    phone_verified: boolWithDefault(false),
    email_verified_at: nullableString,
    phone_verified_at: nullableString,
    review_note: nullableString,
    submitted_at: nullableString,
    reviewed_at: nullableString,
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
    history: listOf(
      z
        .object({
          status: z.string().default(""),
          note: nullableString,
          at: z.string().default(""),
        })
        .loose(),
    ),
  })
  .loose();
export type OnboardingApplication = z.infer<typeof OnboardingApplicationSchema>;

export const OnboardingApplicationResponseSchema = z
  .object({
    application: OnboardingApplicationSchema,
  })
  .loose();

export const OnboardingVerificationSendResponseSchema = z
  .object({
    mode: z.string().catch("log"),
    target_masked: z.string().default(""),
    expires_in: numberWithDefault(600),
    next_send_at: nullableString,
  })
  .loose();
export type OnboardingVerificationSendResponse = z.infer<
  typeof OnboardingVerificationSendResponseSchema
>;

// ---------------------------------------------------------------------------
// Platform console (§6.2A)
// ---------------------------------------------------------------------------

export const PlatformMeSchema = z
  .object({
    is_platform_admin: boolWithDefault(false),
    user_id: z.string().default(""),
    granted_at: nullableString,
  })
  .loose();
export type PlatformMe = z.infer<typeof PlatformMeSchema>;

export const PlatformTenantSummarySchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    status: TenantStatusSchema,
    source: TenantSourceSchema,
    contact_name: nullableString,
    contact_email: nullableString,
    contact_phone: nullableString,
    created_at: z.string().default(""),
    activated_at: nullableString,
    member_count: numberWithDefault(0),
    workspace_count: numberWithDefault(0),
    admin_count: numberWithDefault(0),
    pending_admin_invitation_count: numberWithDefault(0),
    admin_state: z.enum(["ok", "missing", "pending"]).catch("missing"),
    ready_to_activate: boolWithDefault(false),
  })
  .loose();
export type PlatformTenantSummary = z.infer<typeof PlatformTenantSummarySchema>;
export const PlatformTenantListSchema = z
  .object({
    items: listOf(PlatformTenantSummarySchema),
    next_cursor: nullableString,
    total: z.number().optional(),
  })
  .loose();

export const PlatformTenantAdminSchema = z
  .object({
    user_id: z.string(),
    name: z.string().default(""),
    email: z.string().default(""),
    status: z.string().catch("active"),
    granted_at: nullableString,
  })
  .loose();
export type PlatformTenantAdmin = z.infer<typeof PlatformTenantAdminSchema>;

export const PlatformAdminInvitationSchema = z
  .object({
    id: z.string(),
    email: z.string().default(""),
    expires_at: nullableString,
  })
  .loose();

const PlatformTenantDetailBase = PlatformTenantSummarySchema.extend({
  admins: listOf(PlatformTenantAdminSchema),
  pending_admin_invitations: listOf(PlatformAdminInvitationSchema),
  application: OnboardingApplicationSchema.nullable().catch(null),
  usage: z
    .object({
      members: numberWithDefault(0),
      workspaces: numberWithDefault(0),
      projects: numberWithDefault(0),
      agents: numberWithDefault(0),
    })
    .loose()
    .catch({ members: 0, workspaces: 0, projects: 0, agents: 0 }),
  migration: z
    .object({
      ready_for_tenant_mode: boolWithDefault(false),
      pending_conflicts: numberWithDefault(0),
    })
    .loose()
    .catch({ ready_for_tenant_mode: false, pending_conflicts: 0 }),
}).loose();

/**
 * Detail response may be flat or wrapped as `{ tenant, admins, ... }`.
 * Admin-list endpoints return `{ items, pending_invitations }`; normalize
 * both spellings so the platform console can render without downgrading.
 */
export const PlatformTenantDetailSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    const tenant =
      obj.tenant && typeof obj.tenant === "object"
        ? (obj.tenant as Record<string, unknown>)
        : {};
    return {
      ...tenant,
      ...obj,
      admins: obj.admins ?? obj.items ?? [],
      pending_admin_invitations:
        obj.pending_admin_invitations ?? obj.pending_invitations ?? [],
    };
  },
  PlatformTenantDetailBase,
);
export type PlatformTenantDetail = z.infer<typeof PlatformTenantDetailSchema>;

export const PlatformTenantAdminsSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    return {
      ...obj,
      admins: obj.admins ?? obj.items ?? [],
      pending_admin_invitations:
        obj.pending_admin_invitations ?? obj.pending_invitations ?? [],
    };
  },
  z
    .object({
      admins: listOf(PlatformTenantAdminSchema),
      pending_admin_invitations: listOf(PlatformAdminInvitationSchema),
    })
    .loose(),
);

export const PlatformTenantMutationSchema = z
  .object({
    tenant: TenantSchema,
    admin: PlatformTenantAdminSchema.nullable().catch(null),
    invitation: PlatformAdminInvitationSchema.nullable().catch(null),
  })
  .loose();

export const PlatformApplicationListSchema = z
  .object({
    items: listOf(OnboardingApplicationSchema),
    next_cursor: nullableString,
  })
  .loose();

// ---------------------------------------------------------------------------
// Migration reports & conflicts (§6.2A/C)
// ---------------------------------------------------------------------------

export const MigrationConflictSchema = z
  .object({
    id: z.string(),
    type: z.string().default(""),
    status: z.string().catch("pending_confirmation"),
    hash: z.string().default(""),
    summary: optionalString,
    workspace_id: nullableString,
    workspace_name: nullableString,
    project_id: nullableString,
    project_title: nullableString,
    project_visibility: nullableString,
    user_id: nullableString,
    user_name: nullableString,
    user_email: nullableString,
    member_count: numberWithDefault(0),
    self_grant_blocked: boolWithDefault(false),
    object_type: optionalString,
    object_id: optionalString,
    object_name: optionalString,
    agent_name: optionalString,
    recommended_resolution: optionalString,
    impact: optionalString,
    supported_decisions: listOf(z.string()),
    items: z.array(z.record(z.string(), z.unknown())).catch([]),
  })
  .loose();
export type MigrationConflict = z.infer<typeof MigrationConflictSchema>;

export const MigrationReportSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    const inventory = (obj.inventory ?? {}) as {
      workspaces?: Array<{
        id?: string;
        slug?: string;
        projects?: Array<{ id?: string; title?: string }>;
      }>;
    };
    const workspaceNames = new Map<string, string>();
    const projectTitles = new Map<string, string>();
    for (const ws of inventory.workspaces ?? []) {
      if (ws.id) workspaceNames.set(ws.id, ws.slug ?? ws.id);
      for (const project of ws.projects ?? []) {
        if (project.id) projectTitles.set(project.id, project.title ?? "");
      }
    }
    const conflictSource = obj.conflicts;
    const rawItems: unknown[] = Array.isArray(conflictSource)
      ? conflictSource
      : conflictSource && typeof conflictSource === "object"
        ? Array.isArray((conflictSource as { items?: unknown }).items)
          ? ((conflictSource as { items: unknown[] }).items)
          : []
        : [];
    const rawReadinessRaw =
      conflictSource && typeof conflictSource === "object" && "readiness" in conflictSource
        ? (conflictSource as { readiness?: unknown }).readiness
        : obj.readiness;
    const rawReadiness =
      rawReadinessRaw && typeof rawReadinessRaw === "object"
        ? (rawReadinessRaw as Record<string, unknown>)
        : {};
    const blockersRaw = Array.isArray(rawReadiness.blockers) ? rawReadiness.blockers : [];
    const blockers = blockersRaw.map((blocker) => {
      if (typeof blocker === "string") return blocker;
      if (blocker && typeof blocker === "object") {
        const b = blocker as { code?: unknown; message?: unknown };
        const code = typeof b.code === "string" ? b.code : "";
        const message = typeof b.message === "string" ? b.message : "";
        return code && message ? `${code}: ${message}` : code || message || "unknown";
      }
      return String(blocker);
    });
    const conflicts = rawItems.map((raw) => {
      const item = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
      const objectType = typeof item.object_type === "string" ? item.object_type : "";
      const objectID = typeof item.object_id === "string" ? item.object_id : "";
      const workspaceID = typeof item.workspace_id === "string" ? item.workspace_id : null;
      const projectID =
        typeof item.project_id === "string"
          ? item.project_id
          : objectType === "project" && objectID
            ? objectID
            : null;
      return {
        ...item,
        id: item.id ?? "",
        type: item.type ?? "",
        status: item.status ?? "pending_confirmation",
        hash: item.hash ?? item.expected_hash ?? "",
        summary: item.summary ?? item.impact ?? undefined,
        workspace_id: workspaceID,
        workspace_name: item.workspace_name ?? (workspaceID ? workspaceNames.get(workspaceID) : null),
        project_id: projectID,
        project_title: item.project_title ?? (projectID ? projectTitles.get(projectID) ?? null : null),
        user_id: item.user_id ?? null,
        self_grant_blocked:
          typeof item.self_grant_blocked === "boolean" ? item.self_grant_blocked : false,
        items: Array.isArray(item.items) ? item.items : [],
      };
    });
    const pendingProjects =
      typeof obj.pending_projects === "number"
        ? obj.pending_projects
        : typeof obj.pending_project_count === "number"
          ? obj.pending_project_count
          : conflicts.filter(
              (c) =>
                c.status !== "resolved" &&
                (c.type === "legacy_project_visibility" || c.type === "legacy_private_project_admin_access"),
            ).length;
    const pendingGuests =
      typeof obj.pending_guests === "number"
        ? obj.pending_guests
        : typeof obj.pending_guest_count === "number"
          ? obj.pending_guest_count
          : conflicts.filter((c) => c.status !== "resolved" && c.type === "guest_membership").length;
    return {
      ...obj,
      readiness: {
        ready_for_tenant_mode:
          typeof rawReadiness.ready_for_tenant_mode === "boolean"
            ? rawReadiness.ready_for_tenant_mode
            : false,
        blockers,
      },
      conflicts,
      pending_project_count: pendingProjects,
      pending_guest_count: pendingGuests,
    };
  },
  z
    .object({
      tenant_id: z.string().default(""),
      readiness: z
        .object({
          ready_for_tenant_mode: boolWithDefault(false),
          blockers: listOf(z.string()),
        })
        .loose()
        .catch({ ready_for_tenant_mode: false, blockers: [] }),
      conflicts: listOf(MigrationConflictSchema),
      pending_project_count: numberWithDefault(0),
      pending_guest_count: numberWithDefault(0),
      default_tenant_admin_state: z.string().optional().catch(undefined),
    })
    .loose(),
);
export type MigrationReport = z.infer<typeof MigrationReportSchema>;

export type ConflictDecision =
  | "convert_project"
  | "keep_legacy"
  | "promote_member"
  | "keep_guest";

export interface ConflictResolutionItem {
  conflict_id: string;
  decision: ConflictDecision;
  expected_hash: string;
}

export const ConflictResolutionResultSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    return {
      ...obj,
      items: obj.items ?? obj.results ?? [],
    };
  },
  z
    .object({
      items: listOf(
        z
          .object({
            conflict_id: z.string().default(""),
            status: z.string().default(""),
            error: nullableString,
            code: nullableString,
          })
          .loose(),
      ),
    })
    .loose(),
);
export type ConflictResolutionResult = z.infer<typeof ConflictResolutionResultSchema>;

// ---------------------------------------------------------------------------
// Workspace join requests, agent scope changes & transfers (§6.2D)
// ---------------------------------------------------------------------------

export const JoinRequestSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    const inner =
      obj.request && typeof obj.request === "object"
        ? (obj.request as Record<string, unknown>)
        : obj;
    return inner;
  },
  z
    .object({
      id: z.string().default(""),
      tenant_id: z.string().default(""),
      workspace_id: z.string().default(""),
      user_id: z.string().default(""),
      name: z.string().default(""),
      email: z.string().default(""),
      message: nullableString,
      status: z.enum(["pending", "approved", "rejected", "cancelled"]).catch("pending"),
      decided_by: nullableString,
      decided_at: nullableString,
      created_at: z.string().default(""),
    })
    .loose(),
);
export type JoinRequest = z.infer<typeof JoinRequestSchema>;
export const JoinRequestListSchema = z.object({ items: listOf(JoinRequestSchema) }).loose();

export const ScopeChangeRequestSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    return obj.request && typeof obj.request === "object" ? obj.request : obj;
  },
  z
    .object({
      id: z.string().default(""),
      tenant_id: z.string().default(""),
      agent_id: z.string().default(""),
      agent_name: z.string().default(""),
      from_scope_type: z.string().default("workspace"),
      from_scope_id: z.string().default(""),
      to_scope_type: z.string().default("workspace"),
      to_scope_id: z.string().default(""),
      requested_by: z.string().default(""),
      requester_name: z.string().default(""),
      reason: nullableString,
      status: z.enum(["pending", "approved", "rejected", "cancelled"]).catch("pending"),
      decided_by: nullableString,
      decided_at: nullableString,
      created_at: z.string().default(""),
      can_decide: z.boolean().optional(),
      self_request: z.boolean().optional(),
    })
    .loose(),
);
export type ScopeChangeRequest = z.infer<typeof ScopeChangeRequestSchema>;
export const ScopeChangeRequestListSchema = z
  .object({ items: listOf(ScopeChangeRequestSchema) })
  .loose();

export const AgentTransferSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    return obj.transfer && typeof obj.transfer === "object" ? obj.transfer : obj;
  },
  z
    .object({
      id: z.string().default(""),
      tenant_id: z.string().default(""),
      agent_id: z.string().default(""),
      agent_name: z.string().default(""),
      from_user_id: z.string().default(""),
      from_user_name: z.string().default(""),
      to_user_id: z.string().default(""),
      to_user_name: z.string().default(""),
      requested_by: z.string().default(""),
      reason: nullableString,
      status: z
        .enum(["pending", "accepted", "rejected", "cancelled"])
        .catch("pending"),
      decided_by: nullableString,
      decided_at: nullableString,
      created_at: z.string().default(""),
      can_accept: boolWithDefault(false),
    })
    .loose(),
);
export type AgentTransfer = z.infer<typeof AgentTransferSchema>;
export const AgentTransferListSchema = z.object({ items: listOf(AgentTransferSchema) }).loose();

// ---------------------------------------------------------------------------
// Platform read-only content namespace (§4.7 / §6.2A) — DTO allowlists.
// Credential fields are never declared on these schemas; `.loose()` keeps
// forward compatibility while the UI only renders allowlisted keys.
// ---------------------------------------------------------------------------

export const PlatformContentWorkspaceSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    slug: z.string().default(""),
    description: nullableString,
    member_count: numberWithDefault(0),
    created_at: z.string().default(""),
  })
  .loose();
export type PlatformContentWorkspace = z.infer<typeof PlatformContentWorkspaceSchema>;

export const PlatformContentProjectSchema = z
  .object({
    id: z.string(),
    title: z.string().default(""),
    description: nullableString,
    status: z.string().default(""),
    visibility: optionalString,
    legacy_access: boolWithDefault(false),
    created_at: z.string().default(""),
  })
  .loose();

export const PlatformContentIssueSchema = z
  .object({
    id: z.string(),
    identifier: nullableString,
    title: z.string().default(""),
    description: nullableString,
    status: z.string().default(""),
    priority: z.string().default(""),
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();

export const PlatformContentCommentSchema = z
  .object({
    id: z.string(),
    content: nullableString,
    author_type: nullableString,
    author_name: nullableString,
    created_at: z.string().default(""),
  })
  .loose();

export const PlatformContentDocSchema = z
  .object({
    id: z.string(),
    title: z.string().default(""),
    content: nullableString,
    updated_at: z.string().default(""),
    created_at: z.string().default(""),
  })
  .loose();

export const PlatformContentChatSessionSchema = z
  .object({
    id: z.string(),
    title: nullableString,
    creator_id: nullableString,
    agent_id: nullableString,
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();

export const PlatformContentMessageSchema = z
  .object({
    id: z.string(),
    role: z.string().default(""),
    content: nullableString,
    created_at: z.string().default(""),
  })
  .loose();

export const PlatformContentAgentSchema = z
  .object({
    id: z.string(),
    name: z.string().default(""),
    description: nullableString,
    scope_type: optionalString,
    scope_id: nullableString,
    lifecycle_status: optionalString,
    model: nullableString,
    runtime_mode: optionalString,
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();
export type PlatformContentAgent = z.infer<typeof PlatformContentAgentSchema>;

export const PlatformContentRunSchema = z
  .object({
    id: z.string(),
    status: z.string().default(""),
    error: nullableString,
    summary: nullableString,
    started_at: nullableString,
    completed_at: nullableString,
    created_at: z.string().default(""),
  })
  .loose();

export const PlatformContentAttachmentSchema = z
  .object({
    id: z.string(),
    filename: z.string().default(""),
    content_type: z.string().default(""),
    size: numberWithDefault(0),
    created_at: z.string().default(""),
  })
  .loose();

export const PlatformContentAutopilotSchema = z
  .object({
    id: z.string(),
    title: z.string().default(""),
    description: nullableString,
    status: optionalString,
    schedule: optionalString,
    agent_id: nullableString,
    created_at: z.string().default(""),
    updated_at: z.string().default(""),
  })
  .loose();
export type PlatformContentAutopilot = z.infer<typeof PlatformContentAutopilotSchema>;

export const PlatformContentSearchResultSchema = z
  .object({
    type: z.string().default(""),
    id: z.string().default(""),
    title: z.string().default(""),
    workspace_id: nullableString,
    snippet: nullableString,
  })
  .loose();

const paged = <T extends z.ZodTypeAny>(schema: T) =>
  z
    .object({
      items: listOf(schema),
      next_cursor: nullableString,
      total: z.number().optional(),
    })
    .loose();

export const PlatformContentWorkspaceListSchema = paged(PlatformContentWorkspaceSchema);
export const PlatformContentProjectListSchema = paged(PlatformContentProjectSchema);
export const PlatformContentIssueListSchema = paged(PlatformContentIssueSchema);
export const PlatformContentCommentListSchema = paged(PlatformContentCommentSchema);
export const PlatformContentDocListSchema = paged(PlatformContentDocSchema);
export const PlatformContentChatSessionListSchema = paged(PlatformContentChatSessionSchema);
export const PlatformContentMessageListSchema = paged(PlatformContentMessageSchema);
export const PlatformContentAgentListSchema = paged(PlatformContentAgentSchema);
export const PlatformContentRunListSchema = paged(PlatformContentRunSchema);
export const PlatformContentAttachmentListSchema = paged(PlatformContentAttachmentSchema);
export const PlatformContentAutopilotListSchema = paged(PlatformContentAutopilotSchema);
export const PlatformContentSearchListSchema = paged(PlatformContentSearchResultSchema);

// ---------------------------------------------------------------------------
// /api/config tenant fields (§6.2D)
// ---------------------------------------------------------------------------

export const VerificationChannelConfigSchema = z
  .object({
    mode: z.string().catch("log"),
    configured: boolWithDefault(false),
    production_log_mode: boolWithDefault(false),
  })
  .loose();

export const TenantConfigSchema = z
  .object({
    tenant_mode: z.enum(TENANT_MODE_VALUES).catch("legacy"),
    onboarding_enabled: boolWithDefault(true),
    join_flow: z.string().catch("invite_or_approval"),
    platform_console_enabled: boolWithDefault(true),
    verification: z
      .object({
        email: VerificationChannelConfigSchema.default({ mode: "log", configured: false, production_log_mode: false }),
        sms: VerificationChannelConfigSchema.default({ mode: "log", configured: false, production_log_mode: false }),
      })
      .loose(),
  })
  .loose();
export type TenantConfig = z.infer<typeof TenantConfigSchema>;

export const EMPTY_TENANT_CONFIG: TenantConfig = {
  tenant_mode: "legacy",
  onboarding_enabled: true,
  join_flow: "invite_or_approval",
  platform_console_enabled: true,
  verification: {
    email: { mode: "log", configured: false, production_log_mode: false },
    sms: { mode: "log", configured: false, production_log_mode: false },
  },
};

/** True when any verification channel is running in log mode. */
export function hasLogModeChannel(config: TenantConfig): boolean {
  return config.verification.email.mode === "log" || config.verification.sms.mode === "log";
}

export const TENANT_STATUS_LABEL_KEYS: Record<TenantStatus, string> = {
  pending_verification: "pending_verification",
  pending_review: "pending_review",
  pending_admin: "pending_admin",
  rejected: "rejected",
  active: "active",
  suspended: "suspended",
};

// ---------------------------------------------------------------------------
// Access conversion & agent lifecycle responses (§6.2D)
// ---------------------------------------------------------------------------

export const AccessConversionMemberSchema = z
  .object({
    user_id: z.string().default(""),
    name: nullableString,
    email: nullableString,
  })
  .loose();

export const AccessConversionPreviewSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    const planObj =
      obj.plan && typeof obj.plan === "object"
        ? (obj.plan as Record<string, unknown>)
        : obj;
    const toMembers = (raw: unknown) =>
      Array.isArray(raw)
        ? raw.map((member) =>
            typeof member === "string" ? { user_id: member } : member,
          )
        : [];
    return {
      project_id: planObj.project_id ?? obj.project_id,
      expected_hash: planObj.expected_hash ?? obj.expected_hash,
      will_add: toMembers(planObj.will_add ?? planObj.will_add_members ?? obj.will_add),
      will_remove: toMembers(
        planObj.will_remove ?? planObj.will_remove_members ?? obj.will_remove,
      ),
      self_grant_blocked:
        typeof planObj.self_grant_blocked === "boolean"
          ? planObj.self_grant_blocked
          : typeof obj.self_grant_blocked === "boolean"
            ? obj.self_grant_blocked
            : false,
    };
  },
  z
    .object({
      project_id: optionalString,
      expected_hash: optionalString,
      will_add: listOf(AccessConversionMemberSchema),
      will_remove: listOf(AccessConversionMemberSchema),
      self_grant_blocked: boolWithDefault(false),
    })
    .loose(),
);
export type AccessConversionPreview = z.infer<typeof AccessConversionPreviewSchema>;

export const AccessConversionResultSchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return value;
    const obj = value as Record<string, unknown>;
    const planObj =
      obj.plan && typeof obj.plan === "object"
        ? (obj.plan as Record<string, unknown>)
        : {};
    return {
      ...obj,
      applied:
        typeof obj.applied === "boolean"
          ? obj.applied
          : typeof obj.mode === "string"
            ? obj.mode === "apply"
            : true,
      project_id: obj.project_id ?? planObj.project_id,
    };
  },
  z
    .object({
      applied: boolWithDefault(false),
      project_id: optionalString,
    })
    .loose(),
);
export type AccessConversionResult = z.infer<typeof AccessConversionResultSchema>;

export const AgentLifecycleMutationSchema = z
  .object({
    id: z.string().default(""),
    lifecycle_status: optionalString,
    paused_at: nullableString,
    pause_reason: nullableString,
  })
  .loose();
