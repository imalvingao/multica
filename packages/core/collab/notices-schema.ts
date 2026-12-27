import { z } from "zod";

/**
 * Collaboration API contract v0.1 (docs/collab-v1-contract.md §6.1, §9)
 * in-app notices for slice T-14b.
 *
 * The contract fixes the endpoints and permission (`notice.read`: list own
 * notices, mark own notice read) but not the full notice payload shape, which
 * is owned by T-14a. These schemas are intentionally lenient and accept the
 * likely server field names (type/state/object_type/object_id/link/read_at)
 * as well as already-canonical values, so the inbox keeps rendering when the
 * server adds fields or evolves enum names.
 */

export const COLLAB_NOTICE_KINDS = [
  "pending_review",
  "pending_baseline",
  "pending_handover",
  "pending_gate",
  "pending_acceptance",
  "returned",
  "sync_failed",
  "agent_failed",
] as const;
export type CollabNoticeKind = (typeof COLLAB_NOTICE_KINDS)[number];

export const COLLAB_NOTICE_STATES = ["unread", "read"] as const;
export type CollabNoticeState = (typeof COLLAB_NOTICE_STATES)[number];

const KIND_ALIASES: Record<string, CollabNoticeKind> = {
  pending_review: "pending_review",
  review_pending: "pending_review",
  review: "pending_review",
  "待评审": "pending_review",
  pending_baseline: "pending_baseline",
  pending_baseline_confirmation: "pending_baseline",
  baseline_pending: "pending_baseline",
  baseline_confirm: "pending_baseline",
  "待基线确认": "pending_baseline",
  "待基线": "pending_baseline",
  pending_handover: "pending_handover",
  handover_pending: "pending_handover",
  handover: "pending_handover",
  "待交接": "pending_handover",
  pending_gate: "pending_gate",
  gate_pending: "pending_gate",
  pending_check: "pending_gate",
  check_pending: "pending_gate",
  check: "pending_gate",
  gate: "pending_gate",
  "待检查": "pending_gate",
  pending_acceptance: "pending_acceptance",
  acceptance_pending: "pending_acceptance",
  acceptance: "pending_acceptance",
  "待验收": "pending_acceptance",
  returned: "returned",
  return: "returned",
  rejected: "returned",
  "退回": "returned",
  sync_failed: "sync_failed",
  sync_failure: "sync_failed",
  sync_error: "sync_failed",
  "同步失败": "sync_failed",
  agent_failed: "agent_failed",
  agent_failure: "agent_failed",
  agent_blocked: "agent_failed",
  agent_error: "agent_failed",
  agent_fail: "agent_failed",
  "agent_阻塞失败": "agent_failed",
  "agent_失败": "agent_failed",
  "agent 阻塞失败": "agent_failed",
  "agent 失败": "agent_failed",
};

/** Canonicalize a server notice kind; unknown values survive as raw strings. */
export function normalizeNoticeKind(value: unknown): string {
  if (typeof value !== "string") return "unknown";
  const raw = value.trim();
  if (!raw) return "unknown";
  const direct = KIND_ALIASES[raw] ?? KIND_ALIASES[raw.toLowerCase()];
  if (direct) return direct;
  const key = raw.toLowerCase().replace(/[\s.-]+/g, "_");
  return KIND_ALIASES[key] ?? raw;
}

export function isCollabNoticeKind(value: string): value is CollabNoticeKind {
  return (COLLAB_NOTICE_KINDS as readonly string[]).includes(value);
}

/** 待处理 group: the five pending-* kinds that wait on a human decision. */
export function isPendingNoticeKind(kind: string): boolean {
  return (
    kind === "pending_review" ||
    kind === "pending_baseline" ||
    kind === "pending_handover" ||
    kind === "pending_gate" ||
    kind === "pending_acceptance"
  );
}

export function isFailureNoticeKind(kind: string): boolean {
  return kind === "sync_failed" || kind === "agent_failed";
}

/**
 * Every REQ-MUL-002 §6.2 notice kind (待评审/待基线确认/待交接/待检查/待验收/
 * 退回/同步失败/Agent 失败) asks the recipient to act, so all eight belong to
 * the 待办 entry. Unknown future kinds stay listable but are not counted as
 * actionable todos.
 */
export function isActionableNoticeKind(kind: string): boolean {
  return isCollabNoticeKind(kind);
}

const optionalString = z.preprocess(
  (value) => (value == null ? undefined : typeof value === "string" ? value : String(value)),
  z.string().optional(),
);

function firstString(...values: unknown[]): string | undefined {
  for (const value of values) {
    if (typeof value === "string" && value.trim().length > 0) return value.trim();
  }
  return undefined;
}

function firstNullableString(...values: unknown[]): string | null {
  return firstString(...values) ?? null;
}

function firstNumber(...values: unknown[]): number {
  for (const value of values) {
    if (typeof value === "number" && Number.isFinite(value) && value >= 0) {
      return Math.floor(value);
    }
    if (typeof value === "string" && /^\d+$/.test(value.trim())) {
      return Number(value.trim());
    }
  }
  return 0;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  return value as Record<string, unknown>;
}

function normalizeNoticeState(rawState: string | undefined, readAt: string | null): CollabNoticeState {
  const state = (rawState ?? "").trim().toLowerCase();
  if (state === "read" || state === "已读" || state === "is_read" || state === "done") return "read";
  if (state === "unread" || state === "未读" || state === "new") return "unread";
  return readAt ? "read" : "unread";
}

function normalizeNoticeInput(value: unknown): unknown {
  const raw = asRecord(value);
  if (!raw) return value;

  const target =
    asRecord(raw.target) ??
    asRecord(raw.business_object) ??
    asRecord(raw.object) ??
    asRecord(raw.ref) ??
    asRecord(raw.refs);
  const scope = asRecord(raw.scope);
  const action = asRecord(raw.action);

  const readAt = firstNullableString(raw.read_at, raw.readAt);
  const rawKind = firstString(raw.kind, raw.notice_kind, raw.type, raw.notice_type, raw.category);
  const targetKind = firstString(
    raw.object_type,
    raw.objectType,
    raw.resource_type,
    raw.resourceType,
    raw.ref_type,
    raw.target_type,
    raw.targetType,
    target?.kind,
    target?.type,
    target?.object_type,
    target?.objectType,
  );
  const targetId = firstString(
    raw.object_id,
    raw.objectId,
    raw.resource_id,
    raw.resourceId,
    raw.ref_id,
    raw.target_id,
    raw.targetId,
    target?.id,
    target?.object_id,
    target?.objectId,
  );
  const link = firstString(
    raw.link,
    raw.url,
    raw.href,
    raw.target_url,
    raw.targetUrl,
    raw.action_url,
    raw.actionUrl,
    raw.deep_link,
    raw.deepLink,
    target?.link,
    target?.url,
    target?.href,
    action?.link,
    action?.url,
    action?.href,
  );

  return {
    id: firstString(raw.id, raw.notice_id, raw.noticeId, raw.dedupe_key, raw.event_id) ?? "",
    rev: firstNumber(raw.rev, raw.revision, raw.version),
    kind: normalizeNoticeKind(rawKind),
    state: normalizeNoticeState(firstString(raw.state, raw.status, raw.read_state, raw.readState), readAt),
    title: firstString(raw.title, raw.subject, raw.heading) ?? "",
    body: firstString(raw.body, raw.content, raw.message, raw.summary, raw.detail, raw.description) ?? "",
    link: link ?? null,
    target_kind: targetKind ? targetKind.trim().toLowerCase() : "",
    target_id: targetId ?? "",
    recipient_id: firstNullableString(
      raw.recipient_id,
      raw.recipientId,
      raw.recipient,
      raw.user_id,
      raw.userId,
      raw.assignee_id,
    ),
    event_id: firstNullableString(raw.event_id, raw.eventId),
    dedupe_key: firstNullableString(raw.dedupe_key, raw.dedupeKey),
    created_at: firstNullableString(raw.created_at, raw.createdAt, raw.occurred_at, raw.occurredAt, raw.sent_at),
    read_at: readAt,
    tenant_id: firstNullableString(raw.tenant_id, raw.tenantId, scope?.tenant_id, scope?.tenantId),
    workspace_id: firstNullableString(raw.workspace_id, raw.workspaceId, scope?.workspace_id, scope?.workspaceId),
    project_id: firstNullableString(raw.project_id, raw.projectId, scope?.project_id, scope?.projectId),
  };
}

export const NoticeSchema = z.preprocess(
  normalizeNoticeInput,
  z
    .object({
      id: z.string(),
      rev: z.number(),
      kind: z.string(),
      state: z.enum(COLLAB_NOTICE_STATES),
      title: z.string(),
      body: z.string(),
      link: z.string().nullable(),
      target_kind: z.string(),
      target_id: z.string(),
      recipient_id: z.string().nullable(),
      event_id: z.string().nullable(),
      dedupe_key: z.string().nullable(),
      created_at: z.string().nullable(),
      read_at: z.string().nullable(),
      tenant_id: z.string().nullable(),
      workspace_id: z.string().nullable(),
      project_id: z.string().nullable(),
    })
    .loose(),
);
export type Notice = z.infer<typeof NoticeSchema>;

export const NoticeListSchema = z.preprocess(
  (value) => {
    const raw = asRecord(value) ?? {};
    const nested = asRecord(raw.data);
    const candidate = !Array.isArray(raw.items) && nested && Array.isArray(nested.items) ? nested : raw;
    const items = Array.isArray(candidate.items) ? candidate.items : [];
    const unreadRaw = candidate.unread_count ?? candidate.unreadCount ?? raw.unread_count;
    return {
      items,
      next_cursor:
        firstString(candidate.next_cursor, candidate.nextCursor, raw.next_cursor, raw.nextCursor) ?? "",
      trace_id: firstString(candidate.trace_id, candidate.traceId, raw.trace_id, raw.traceId),
      unread_count:
        typeof unreadRaw === "number" && Number.isFinite(unreadRaw) && unreadRaw >= 0
          ? Math.floor(unreadRaw)
          : undefined,
    };
  },
  z.object({
    items: z.array(NoticeSchema),
    next_cursor: z.string(),
    trace_id: optionalString,
    unread_count: z.number().optional(),
  }),
);
export type NoticeList = z.infer<typeof NoticeListSchema>;

export const EMPTY_NOTICE_LIST: NoticeList = { items: [], next_cursor: "" };

export const NoticeReadEnvelopeSchema = z.preprocess(
  (value) => {
    const raw = asRecord(value) ?? {};
    const nested = asRecord(raw.data);
    const bare = raw.id !== undefined || raw.notice_id !== undefined ? raw : null;
    const rawActions = Array.isArray(raw.allowed_actions) ? raw.allowed_actions : [];
    return {
      data: nested ?? bare,
      allowed_actions: rawActions.filter((item): item is string => typeof item === "string"),
      trace_id: firstString(raw.trace_id, raw.traceId),
    };
  },
  z.object({
    data: NoticeSchema.nullable(),
    allowed_actions: z.array(z.string()),
    trace_id: optionalString,
  }),
);
export type NoticeReadEnvelope = z.infer<typeof NoticeReadEnvelopeSchema>;

export const EMPTY_NOTICE_READ_ENVELOPE: NoticeReadEnvelope = {
  data: null,
  allowed_actions: [],
};

/**
 * Routes that own each collab object kind. T-16f registers navigation; these
 * paths match the ARCH-MUL-002 §4 route map and the collab route tree.
 */
const TARGET_SECTION: Record<string, string> = {
  requirement: "requirements",
  requirements: "requirements",
  demand: "requirements",
  story: "stories",
  stories: "stories",
  epic: "epics",
  epics: "epics",
  handover: "handovers",
  handovers: "handovers",
  review: "reviews",
  reviews: "reviews",
  gate: "reviews",
  check: "reviews",
  acceptance: "acceptances",
  acceptances: "acceptances",
  iteration: "iterations",
  iterations: "iterations",
  release: "releases",
  releases: "releases",
  sync: "sync",
  sync_record: "sync",
  execution: "execution",
  task: "execution",
  agent: "execution",
};

/** Section fallback when a notice has no concrete business object id. */
const KIND_SECTION: Record<string, string> = {
  pending_review: "reviews",
  pending_baseline: "requirements",
  pending_handover: "handovers",
  pending_gate: "reviews",
  pending_acceptance: "acceptances",
  returned: "requirements",
  sync_failed: "sync",
  agent_failed: "execution",
};

/**
 * Sanitize an in-app link from the server. Only same-origin absolute paths are
 * allowed: protocol-relative (`//host`), scheme URLs (`javascript:`, `https:`)
 * and control characters are rejected so a notice can never redirect off the
 * product or execute script.
 */
export function sanitizeNoticePath(value: string | null | undefined): string | null {
  if (typeof value !== "string") return null;
  let raw = value.trim();
  if (!raw) return null;
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(raw)) return null;
  if (raw.startsWith("//")) return null;
  if (!raw.startsWith("/")) raw = `/${raw}`;
  if (raw.startsWith("//") || raw.includes("\\")) return null;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(raw)) return null;
  return raw;
}

function withWorkspacePrefix(path: string, workspaceSlug?: string | null): string {
  const slug = workspaceSlug?.trim().replace(/^\/+|\/+$/g, "");
  if (!slug) return path;
  if (path === `/${slug}` || path.startsWith(`/${slug}/`)) return path;
  if (path === "/collab" || path.startsWith("/collab/")) return `/${slug}${path}`;
  return path;
}

export interface ResolveNoticeLinkOptions {
  workspaceSlug?: string | null;
}

/**
 * Resolves the jump target for a notice: an explicit safe in-app link wins;
 * otherwise the route is derived from the notice's business object (`target`)
 * or its kind's section. Returns null when nothing valid can be linked.
 */
export function resolveNoticeLink(
  notice: Pick<Notice, "link" | "target_kind" | "target_id" | "kind">,
  options: ResolveNoticeLinkOptions = {},
): string | null {
  const explicit = sanitizeNoticePath(notice.link);
  if (explicit) return withWorkspacePrefix(explicit, options.workspaceSlug);

  const targetKind = (notice.target_kind || "").trim().toLowerCase();
  const section = TARGET_SECTION[targetKind];
  const targetId = (notice.target_id || "").trim();
  if (section) {
    if (targetId) {
      return withWorkspacePrefix(
        `/collab/${section}/${encodeURIComponent(targetId)}`,
        options.workspaceSlug,
      );
    }
    return withWorkspacePrefix(`/collab/${section}`, options.workspaceSlug);
  }
  if (targetId) return null;

  const fallbackSection = KIND_SECTION[notice.kind];
  if (fallbackSection) {
    return withWorkspacePrefix(`/collab/${fallbackSection}`, options.workspaceSlug);
  }
  return null;
}

export function noticeKindLabelKey(kind: string): string | null {
  return isCollabNoticeKind(kind) ? `kind.${kind}` : null;
}
