import { z } from "zod";

/**
 * Collaboration API contract v0.1 (docs/collab-v1-contract.md §6.1, §9)
 * in-app notices for slice T-14b, aligned with the T-14a NoticeView payload
 * (docs/collab-notice-v1.md): `type`, `state`, `rev`, `business_object`,
 * `jump_link`, `scope`, `event_id`, `event_type`, `source`, `occurred_at`,
 * `read_at` and the 11 canonical notice types. Notice copy is not stored by
 * the server; the client localizes it from `type`, `business_object` and
 * `jump_link`.
 *
 * The schemas stay lenient about field aliases and unknown enum values so the
 * inbox keeps rendering when the server adds fields or evolves type names.
 */

export const COLLAB_NOTICE_KINDS = [
  "review_pending",
  "baseline_pending",
  "handover_pending",
  "gate_pending",
  "acceptance_pending",
  "returned",
  "status_changed",
  "sync_failed",
  "agent_blocked",
  "agent_failed",
  "role_unmapped",
] as const;
export type CollabNoticeKind = (typeof COLLAB_NOTICE_KINDS)[number];

export const COLLAB_NOTICE_STATES = ["unread", "read"] as const;
export type CollabNoticeState = (typeof COLLAB_NOTICE_STATES)[number];

const KIND_ALIASES: Record<string, CollabNoticeKind> = {
  review_pending: "review_pending",
  pending_review: "review_pending",
  review: "review_pending",
  "待评审": "review_pending",
  baseline_pending: "baseline_pending",
  pending_baseline: "baseline_pending",
  pending_baseline_confirmation: "baseline_pending",
  baseline_confirm: "baseline_pending",
  "待基线确认": "baseline_pending",
  "待基线": "baseline_pending",
  handover_pending: "handover_pending",
  pending_handover: "handover_pending",
  handover: "handover_pending",
  "待交接": "handover_pending",
  gate_pending: "gate_pending",
  pending_gate: "gate_pending",
  pending_check: "gate_pending",
  check_pending: "gate_pending",
  check: "gate_pending",
  gate: "gate_pending",
  "待检查": "gate_pending",
  acceptance_pending: "acceptance_pending",
  pending_acceptance: "acceptance_pending",
  acceptance: "acceptance_pending",
  "待验收": "acceptance_pending",
  returned: "returned",
  return: "returned",
  rejected: "returned",
  "退回": "returned",
  status_changed: "status_changed",
  changed: "status_changed",
  "状态变更": "status_changed",
  sync_failed: "sync_failed",
  sync_failure: "sync_failed",
  sync_error: "sync_failed",
  "同步失败": "sync_failed",
  agent_blocked: "agent_blocked",
  agent_block: "agent_blocked",
  "agent阻塞": "agent_blocked",
  "agent 阻塞": "agent_blocked",
  agent_failed: "agent_failed",
  agent_failure: "agent_failed",
  agent_error: "agent_failed",
  agent_fail: "agent_failed",
  "agent_阻塞失败": "agent_failed",
  "agent_失败": "agent_failed",
  "agent 阻塞失败": "agent_failed",
  "agent 失败": "agent_failed",
  role_unmapped: "role_unmapped",
  role_unassignable: "role_unmapped",
  "角色未映射": "role_unmapped",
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

/** Pending group: the five pending categories that wait on a human decision. */
export function isPendingNoticeKind(kind: string): boolean {
  return (
    kind === "review_pending" ||
    kind === "baseline_pending" ||
    kind === "handover_pending" ||
    kind === "gate_pending" ||
    kind === "acceptance_pending"
  );
}

export function isFailureNoticeKind(kind: string): boolean {
  return (
    kind === "sync_failed" ||
    kind === "agent_blocked" ||
    kind === "agent_failed" ||
    kind === "role_unmapped"
  );
}

/**
 * Every T-14a canonical notice type (the five pending categories, returned,
 * status changed, sync failed, agent blocked, agent failed and role unmapped)
 * asks the recipient to act, so all belong to the 待办 entry. Unknown future
 * types stay listable but are not counted as actionable todos.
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
    raw.jump_link,
    raw.jumpLink,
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
    event_type: firstNullableString(raw.event_type, raw.eventType),
    occurred_at: firstNullableString(raw.occurred_at, raw.occurredAt),
    source: firstNullableString(raw.source),
    created_at: firstNullableString(raw.created_at, raw.createdAt, raw.occurred_at, raw.occurredAt, raw.sent_at),
    updated_at: firstNullableString(raw.updated_at, raw.updatedAt),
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
      event_type: z.string().nullable(),
      occurred_at: z.string().nullable(),
      source: z.string().nullable(),
      created_at: z.string().nullable(),
      updated_at: z.string().nullable(),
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
  review_pending: "reviews",
  baseline_pending: "requirements",
  handover_pending: "handovers",
  gate_pending: "reviews",
  acceptance_pending: "acceptances",
  returned: "requirements",
  status_changed: "requirements",
  sync_failed: "sync",
  agent_blocked: "history",
  agent_failed: "history",
  role_unmapped: "history",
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

/**
 * Normalizes an in-app notice path to the active workspace's collab route.
 * Only paths under `/collab/...` (or already scoped to the active workspace as
 * `/{workspaceSlug}/collab/...`) are accepted; any other path is rejected so a
 * notice cannot jump into another workspace or surface. Valid query strings are
 * preserved (for example `/collab/sync?event=123`).
 */
function normalizeWorkspaceCollabPath(
  value: string,
  workspaceSlug?: string | null,
): string | null {
  const safe = sanitizeNoticePath(value);
  if (!safe) return null;
  // Validate encoded path segments before the URL parser collapses dot segments.
  const rawPath = safe.split(/[?#]/, 1)[0] ?? "";
  let rawDecodedPath: string;
  try {
    rawDecodedPath = decodeURIComponent(rawPath);
  } catch {
    return null;
  }
  if (rawDecodedPath.includes("\\") || rawDecodedPath.includes("//")) return null;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(rawDecodedPath)) return null;
  if (
    rawDecodedPath
      .split("/")
      .some((segment) => segment === "." || segment === "..")
  ) {
    return null;
  }
  let parsed: URL;
  try {
    parsed = new URL(safe, "https://collab.invalid");
  } catch {
    return null;
  }
  if (parsed.origin !== "https://collab.invalid") return null;
  let decodedPath: string;
  try {
    decodedPath = decodeURIComponent(parsed.pathname);
  } catch {
    return null;
  }
  if (decodedPath.includes("\\") || decodedPath.includes("//")) return null;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(decodedPath)) return null;
  if (decodedPath.split("/").some((segment) => segment === "." || segment === "..")) {
    return null;
  }

  const slug = workspaceSlug?.trim().replace(/^\/+|\/+$/g, "");
  const pathname = parsed.pathname;
  const base = slug ? `/${slug}` : "";

  // Determine the workspace-relative path: accept both the server's
  // workspace-relative links (`/collab/...`) and already-scoped paths.
  let relativePath: string | null = null;
  if (pathname === "/collab" || pathname.startsWith("/collab/")) {
    relativePath = pathname;
  } else if (
    slug &&
    (pathname === `/${slug}/collab` ||
      pathname.startsWith(`/${slug}/collab/`) ||
      pathname === `/${slug}/handovers` ||
      pathname.startsWith(`/${slug}/handovers/`))
  ) {
    relativePath = pathname.slice(slug.length + 1) || "/";
  }
  if (!relativePath) return null;

  const segments = relativePath.split("/").filter(Boolean).map((segment) => {
    try {
      return decodeURIComponent(segment);
    } catch {
      return segment;
    }
  });

  // T-10b handovers live at the workspace top level, not under /collab.
  if (segments[0] === "handovers") {
    const rest = segments.slice(1).map((segment) => encodeURIComponent(segment));
    return `${base}/handovers${rest.length ? `/${rest.join("/")}` : ""}${parsed.search}`;
  }
  if (segments[0] === "collab" && segments[1] === "handovers") {
    const rest = segments.slice(2).map((segment) => encodeURIComponent(segment));
    return `${base}/handovers${rest.length ? `/${rest.join("/")}` : ""}${parsed.search}`;
  }

  // Server JumpLinkFor emits /collab/reviews/:gateId and
  // /collab/acceptances/:id, while the integrated pages expose list routes
  // with selection query parameters. Translate them without touching the
  // server contract; direct list paths are left untouched.
  if (
    segments[0] === "collab" &&
    (segments[1] === "reviews" || segments[1] === "acceptances") &&
    segments.length === 3
  ) {
    const section = segments[1];
    const targetId = segments[2] ?? "";
    if (!targetId) return null;
    const params = new URLSearchParams(parsed.search.startsWith("?") ? parsed.search.slice(1) : "");
    const key = section === "reviews" ? "gate_id" : "acceptance_id";
    if (!params.has(key)) params.set(key, targetId);
    const query = params.toString();
    return `${base}/collab/${section}${query ? `?${query}` : ""}`;
  }

  const scoped = segments.map((segment) => encodeURIComponent(segment)).join("/");
  return `${base}/${scoped}${parsed.search}`;
}

export interface ResolveNoticeLinkOptions {
  workspaceSlug?: string | null;
}

/**
 * Resolves the jump target for a notice: an explicit server link is normalized
 * onto the integrated workspace route (detail ids become query params or
 * workspace-scoped paths) and returned as-is when already canonical (or null
 * when invalid, without falling back to the object). Only when no link is
 * present does the route fall back to the notice's business object or kind
 * section.
 */
export function resolveNoticeLink(
  notice: Pick<Notice, "link" | "target_kind" | "target_id" | "kind">,
  options: ResolveNoticeLinkOptions = {},
): string | null {
  const explicitRaw = typeof notice.link === "string" ? notice.link.trim() : "";
  if (explicitRaw) {
    return normalizeWorkspaceCollabPath(explicitRaw, options.workspaceSlug);
  }

  const targetKind = (notice.target_kind || "").trim().toLowerCase();
  const section = TARGET_SECTION[targetKind];
  const targetId = (notice.target_id || "").trim();
  if (section) {
    const path = targetId
      ? `/collab/${section}/${encodeURIComponent(targetId)}`
      : `/collab/${section}`;
    return normalizeWorkspaceCollabPath(path, options.workspaceSlug);
  }
  if (targetKind === "event" && targetId) {
    return normalizeWorkspaceCollabPath(
      `/collab/history?event=${encodeURIComponent(targetId)}`,
      options.workspaceSlug,
    );
  }
  if (targetId) return null;

  const fallbackSection = KIND_SECTION[notice.kind];
  if (fallbackSection) {
    return normalizeWorkspaceCollabPath(
      `/collab/${fallbackSection}`,
      options.workspaceSlug,
    );
  }
  return null;
}

export function noticeKindLabelKey(kind: string): string | null {
  return isCollabNoticeKind(kind) ? `kind.${kind}` : null;
}
