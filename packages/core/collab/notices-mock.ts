import { COLLAB_NOTICES_API_PREFIX, type NoticeScope } from "./notices-api";
import {
  isCollabNoticeKind,
  normalizeNoticeKind,
  type Notice,
  type NoticeList,
  type NoticeReadEnvelope,
} from "./notices-schema";

/**
 * In-memory contract simulation for the notice endpoints of contract v0.1
 * (docs/collab-v1-contract.md §2, §3, §4, §6.1, §8, §9).
 *
 * It implements GET /notices and POST /notices/{id}/read with the contract
 * rules the inbox relies on: scope/tenant visibility, own-only filtering,
 * notice.read permission and denial audit, pagination cursors bound to the
 * filters, Idempotency-Key required/replay/reuse semantics, If-Match rev
 * checks, immutable event dedupe on delivery and an audit trail. It is used
 * by contract-simulation tests and never ships as a production API.
 */

export const MOCK_NOTICE_TENANT_A = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
export const MOCK_NOTICE_WORKSPACE_A = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
export const MOCK_NOTICE_PROJECT_A = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
export const MOCK_NOTICE_TENANT_B = "11111111-1111-4111-8111-111111111111";
export const MOCK_NOTICE_WORKSPACE_B = "22222222-2222-4222-8222-222222222222";
export const MOCK_NOTICE_PROJECT_B = "33333333-3333-4333-8333-333333333333";

export const MOCK_NOTICE_PRINCIPAL_ID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";
export const MOCK_NOTICE_OTHER_USER_ID = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee";

export const MOCK_NOTICE_IDS = {
  review_pending: "77000000-0000-4000-8000-000000000001",
  baseline_pending: "77000000-0000-4000-8000-000000000002",
  handover_pending: "77000000-0000-4000-8000-000000000003",
  gate_pending: "77000000-0000-4000-8000-000000000004",
  acceptance_pending: "77000000-0000-4000-8000-000000000005",
  returned: "77000000-0000-4000-8000-000000000006",
  status_changed: "77000000-0000-4000-8000-000000000007",
  sync_failed: "77000000-0000-4000-8000-000000000008",
  agent_blocked: "77000000-0000-4000-8000-000000000009",
  agent_failed: "77000000-0000-4000-8000-000000000010",
  role_unmapped: "77000000-0000-4000-8000-000000000011",
  other_recipient: "77000000-0000-4000-8000-000000000012",
  tenant_b: "77000000-0000-4000-8000-000000000013",
} as const;

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export interface MockNoticeRecord {
  id: string;
  rev: number;
  kind: string;
  state: "unread" | "read";
  title?: string;
  body?: string;
  link: string | null;
  target_kind: string;
  target_id: string;
  recipient_id: string;
  event_id: string | null;
  event_type: string;
  occurred_at?: string | null;
  source?: string | null;
  created_at: string;
  updated_at?: string | null;
  read_at: string | null;
  tenant_id: string;
  workspace_id: string;
  project_id: string | null;
}

export interface MockNoticePrincipal {
  id: string;
  tenantIds?: string[];
  canReadNotices?: boolean;
  visibleWorkspaces?: string[];
  visibleProjects?: string[];
}

export interface MockNoticeAuditEntry {
  id: string;
  at: string;
  actor: string;
  action: string;
  result: "applied" | "denied" | "replayed";
  target_id: string;
  reason_code?: string;
  tenant_id?: string;
}

export interface MockNoticeWorkspaceSeed {
  id: string;
  tenant_id: string;
  project_ids?: string[];
}

export interface CollabNoticesMockOptions {
  records?: MockNoticeRecord[];
  principal?: MockNoticePrincipal;
  workspaces?: MockNoticeWorkspaceSeed[];
  now?: () => string;
}

export interface MockNoticeRequest {
  method: string;
  path: string;
  headers?: Record<string, string | undefined>;
  body?: string | null;
}

export interface MockNoticeResponse {
  status: number;
  headers: Record<string, string>;
  body: unknown;
}

export interface MockNoticeDeliveryResult {
  outcome: "created" | "duplicate";
  notice: MockNoticeRecord;
}

interface StoredWrite {
  fingerprint: string;
  status: number;
  body: unknown;
  headers: Record<string, string>;
}

const DEFAULT_TIME_START = Date.parse("2026-12-27T12:00:00Z");

export function defaultNoticeMockPrincipal(): MockNoticePrincipal {
  return {
    id: MOCK_NOTICE_PRINCIPAL_ID,
    tenantIds: [MOCK_NOTICE_TENANT_A],
    canReadNotices: true,
  };
}

export function defaultNoticeMockWorkspaces(): MockNoticeWorkspaceSeed[] {
  return [
    { id: MOCK_NOTICE_WORKSPACE_A, tenant_id: MOCK_NOTICE_TENANT_A, project_ids: [MOCK_NOTICE_PROJECT_A] },
    { id: MOCK_NOTICE_WORKSPACE_B, tenant_id: MOCK_NOTICE_TENANT_B, project_ids: [MOCK_NOTICE_PROJECT_B] },
  ];
}

/**
 * Fixture covering every contract notice type (P2-NOT-01: review, baseline,
 * handover, gate, acceptance, returned, sync failure, agent blocked/failed,
 * plus status changed and unmapped role), one notice addressed to another
 * recipient and one in another tenant. All principal notices except
 * acceptance_pending are unread (ten unread).
 */
export function noticeMockFixture(): MockNoticeRecord[] {
  const base = {
    tenant_id: MOCK_NOTICE_TENANT_A,
    workspace_id: MOCK_NOTICE_WORKSPACE_A,
    project_id: MOCK_NOTICE_PROJECT_A,
    recipient_id: MOCK_NOTICE_PRINCIPAL_ID,
    event_id: null as string | null,
    event_type: "demand.requirement.transitioned",
    occurred_at: null as string | null,
    source: "requirements",
    read_at: null as string | null,
    rev: 1,
    state: "unread" as const,
  };
  return [
    {
      ...base,
      id: MOCK_NOTICE_IDS.review_pending,
      kind: "review_pending",
      link: "/collab/requirements/44444444-4444-4444-8444-444444444401",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444401",
      event_id: "88888888-8888-4888-8888-888888888801",
      event_type: "review.requested",
      source: "review",
      created_at: "2026-12-27T11:00:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.baseline_pending,
      kind: "baseline_pending",
      link: "/collab/requirements/44444444-4444-4444-8444-444444444402",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444402",
      event_id: "88888888-8888-4888-8888-888888888802",
      event_type: "baseline.requested",
      source: "baseline",
      created_at: "2026-12-27T10:50:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.handover_pending,
      kind: "handover_pending",
      link: "/collab/handovers/44444444-4444-4444-8444-444444444403",
      target_kind: "handover",
      target_id: "44444444-4444-4444-8444-444444444403",
      event_id: "88888888-8888-4888-8888-888888888803",
      event_type: "handover.created",
      source: "handover",
      created_at: "2026-12-27T10:40:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.gate_pending,
      kind: "gate_pending",
      link: "/collab/reviews/44444444-4444-4444-8444-444444444404",
      target_kind: "gate",
      target_id: "44444444-4444-4444-8444-444444444404",
      event_id: "88888888-8888-4888-8888-888888888804",
      event_type: "gate.created",
      source: "gate",
      created_at: "2026-12-27T10:30:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.acceptance_pending,
      kind: "acceptance_pending",
      state: "read",
      read_at: "2026-12-27T09:30:00Z",
      link: "/collab/acceptances/44444444-4444-4444-8444-444444444405",
      target_kind: "acceptance",
      target_id: "44444444-4444-4444-8444-444444444405",
      event_id: "88888888-8888-4888-8888-888888888805",
      event_type: "acceptance.requested",
      source: "acceptance",
      created_at: "2026-12-27T10:20:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.returned,
      kind: "returned",
      link: "/collab/requirements/44444444-4444-4444-8444-444444444406",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444406",
      event_id: "88888888-8888-4888-8888-888888888806",
      event_type: "review.returned",
      source: "review",
      created_at: "2026-12-27T10:10:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.status_changed,
      kind: "status_changed",
      link: "/collab/requirements/44444444-4444-4444-8444-444444444407",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444407",
      event_id: "88888888-8888-4888-8888-888888888807",
      event_type: "demand.baseline.confirmed",
      source: "baseline",
      created_at: "2026-12-27T10:05:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.sync_failed,
      kind: "sync_failed",
      link: "/collab/sync?event=88888888-8888-4888-8888-888888888808",
      target_kind: "iteration",
      target_id: "44444444-4444-4444-8444-444444444408",
      event_id: "88888888-8888-4888-8888-888888888808",
      event_type: "sync.failed",
      source: "sync",
      created_at: "2026-12-27T10:00:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.agent_blocked,
      kind: "agent_blocked",
      link: "/collab/history?event=88888888-8888-4888-8888-888888888809",
      target_kind: "task",
      target_id: "44444444-4444-4444-8444-444444444409",
      event_id: "88888888-8888-4888-8888-888888888809",
      event_type: "agent.blocked",
      source: "execution",
      created_at: "2026-12-27T09:58:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.agent_failed,
      kind: "agent_failed",
      link: "/collab/history?event=88888888-8888-4888-8888-888888888810",
      target_kind: "task",
      target_id: "44444444-4444-4444-8444-444444444410",
      event_id: "88888888-8888-4888-8888-888888888810",
      event_type: "agent.failed",
      source: "execution",
      created_at: "2026-12-27T09:55:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.role_unmapped,
      kind: "role_unmapped",
      link: "/collab/history?event=88888888-8888-4888-8888-888888888811",
      target_kind: "task",
      target_id: "44444444-4444-4444-8444-444444444411",
      event_id: "88888888-8888-4888-8888-888888888811",
      event_type: "blocking.role_unmapped",
      source: "role",
      created_at: "2026-12-27T09:52:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.other_recipient,
      kind: "review_pending",
      recipient_id: MOCK_NOTICE_OTHER_USER_ID,
      link: "/collab/requirements/44444444-4444-4444-8444-444444444412",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444412",
      event_id: "88888888-8888-4888-8888-888888888812",
      event_type: "review.requested",
      source: "review",
      created_at: "2026-12-27T09:40:00Z",
    },
    {
      ...base,
      id: MOCK_NOTICE_IDS.tenant_b,
      kind: "review_pending",
      tenant_id: MOCK_NOTICE_TENANT_B,
      workspace_id: MOCK_NOTICE_WORKSPACE_B,
      project_id: MOCK_NOTICE_PROJECT_B,
      link: "/collab/requirements/44444444-4444-4444-8444-444444444413",
      target_kind: "requirement",
      target_id: "44444444-4444-4444-8444-444444444413",
      event_id: "88888888-8888-4888-8888-888888888813",
      event_type: "review.requested",
      source: "review",
      created_at: "2026-12-27T09:30:00Z",
    },
  ];
}

function normalizeHeaders(headers: Record<string, string | undefined> | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(headers ?? {})) {
    if (typeof value === "string") out[key.toLowerCase()] = value;
  }
  return out;
}

function encodeCursor(payload: { o: number; f: string }): string {
  return globalThis.btoa(JSON.stringify(payload));
}

function decodeCursor(cursor: string): { o: number; f: string } | null {
  try {
    const parsed: unknown = JSON.parse(globalThis.atob(cursor));
    if (!parsed || typeof parsed !== "object") return null;
    const { o, f } = parsed as { o?: unknown; f?: unknown };
    if (typeof o !== "number" || !Number.isInteger(o) || o < 0 || typeof f !== "string") return null;
    return { o, f };
  } catch {
    return null;
  }
}

/** Parses `If-Match`: bare or quoted integer; weak `W/` prefix is invalid. */
export function parseIfMatchRev(raw: string | undefined): number | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (trimmed.startsWith("W/") || trimmed.startsWith("w/")) return null;
  const unquoted =
    trimmed.length >= 2 && trimmed.startsWith('"') && trimmed.endsWith('"')
      ? trimmed.slice(1, -1)
      : trimmed;
  if (!/^\d+$/.test(unquoted)) return null;
  return Number(unquoted);
}

/** Wire shape mirrors the T-14a `NoticeView` payload from docs/collab-notice-v1.md. */
function wireNotice(record: MockNoticeRecord): Record<string, unknown> {
  const type = normalizeNoticeKind(record.kind);
  const scope: Record<string, unknown> = {
    kind: record.project_id ? "project" : "workspace",
    tenant_id: record.tenant_id,
    workspace_id: record.workspace_id,
  };
  if (record.project_id) scope.project_id = record.project_id;
  return {
    id: record.id,
    rev: record.rev,
    scope,
    event_id: record.event_id,
    event_type: record.event_type,
    user_id: record.recipient_id,
    type,
    state: record.state,
    read_at: record.read_at,
    business_object: { kind: record.target_kind, id: record.target_id },
    jump_link: record.link ?? "",
    source: record.source ?? "",
    occurred_at: record.occurred_at ?? record.created_at,
    created_at: record.created_at,
    updated_at: record.updated_at ?? record.read_at ?? record.created_at,
  };
}

function recordToNotice(record: MockNoticeRecord): Notice {
  return {
    id: record.id,
    rev: record.rev,
    kind: normalizeNoticeKind(record.kind),
    state: record.state,
    title: record.title ?? "",
    body: record.body ?? "",
    link: record.link,
    target_kind: record.target_kind,
    target_id: record.target_id,
    recipient_id: record.recipient_id,
    event_id: record.event_id,
    event_type: record.event_type,
    occurred_at: record.occurred_at ?? record.created_at,
    source: record.source ?? null,
    created_at: record.created_at,
    updated_at: record.updated_at ?? record.read_at ?? record.created_at,
    read_at: record.read_at,
    tenant_id: record.tenant_id,
    workspace_id: record.workspace_id,
    project_id: record.project_id,
  };
}

export class CollabNoticesContractMock {
  notices: MockNoticeRecord[];
  audit: MockNoticeAuditEntry[] = [];
  principal: MockNoticePrincipal;
  private workspaces: MockNoticeWorkspaceSeed[];
  private idempotency = new Map<string, StoredWrite>();
  private clockStep = 0;
  private traceStep = 0;
  private auditStep = 0;
  private now: () => string;

  constructor(options: CollabNoticesMockOptions = {}) {
    this.notices = (options.records ?? noticeMockFixture()).map((record) => ({ ...record }));
    this.principal = { ...defaultNoticeMockPrincipal(), ...(options.principal ?? {}) };
    this.workspaces = options.workspaces ?? defaultNoticeMockWorkspaces();
    this.now = options.now ?? (() => this.advanceClock());
  }

  private advanceClock(): string {
    const at = new Date(DEFAULT_TIME_START + this.clockStep * 1000).toISOString();
    this.clockStep += 1;
    return at.replace(".000Z", "Z");
  }

  private traceId(): string {
    this.traceStep += 1;
    return `mock-notice-trace-${this.traceStep.toString(16).padStart(8, "0")}`;
  }

  private auditEntry(entry: Omit<MockNoticeAuditEntry, "id" | "at">): void {
    this.auditStep += 1;
    this.audit.push({
      id: `mock-notice-audit-${this.auditStep.toString(16).padStart(8, "0")}`,
      at: this.now(),
      ...entry,
    });
  }

  private error(
    status: number,
    code: string,
    message: string,
    field?: string,
    retryable = false,
  ): MockNoticeResponse {
    const body: Record<string, unknown> = {
      code,
      message,
      trace_id: this.traceId(),
      retryable,
    };
    if (field) body.field = field;
    return { status, headers: {}, body };
  }

  private invalid(field: string, message: string): MockNoticeResponse {
    return this.error(400, "INVALID_FIELD", message, field);
  }

  private denied(action: string, targetId: string, tenantId?: string): MockNoticeResponse {
    this.auditEntry({
      actor: this.principal.id,
      action,
      result: "denied",
      target_id: targetId,
      reason_code: "DENIED",
      tenant_id: tenantId,
    });
    return this.error(403, "DENIED", "caller is not authorized for this operation");
  }

  private notFound(action: string, targetId: string, tenantId?: string): MockNoticeResponse {
    this.auditEntry({
      actor: this.principal.id,
      action,
      result: "denied",
      target_id: targetId,
      reason_code: "NOT_FOUND",
      tenant_id: tenantId,
    });
    return this.error(404, "NOT_FOUND", "resource not found");
  }

  private tenantVisible(tenantId: string): boolean {
    return (this.principal.tenantIds ?? [MOCK_NOTICE_TENANT_A]).includes(tenantId);
  }

  private workspaceVisible(tenantId: string, workspaceId: string): boolean {
    const ws = this.workspaces.find((item) => item.id === workspaceId);
    if (!ws || ws.tenant_id !== tenantId) return false;
    if (this.principal.visibleWorkspaces && !this.principal.visibleWorkspaces.includes(workspaceId)) {
      return false;
    }
    return true;
  }

  private projectVisible(tenantId: string, workspaceId: string, projectId: string): boolean {
    const ws = this.workspaces.find((item) => item.id === workspaceId);
    if (!ws || ws.tenant_id !== tenantId) return false;
    if (!(ws.project_ids ?? []).includes(projectId)) return false;
    if (this.principal.visibleProjects && !this.principal.visibleProjects.includes(projectId)) {
      return false;
    }
    return true;
  }

  private parseQueryScope(search: URLSearchParams, headers: Record<string, string>): NoticeScope | MockNoticeResponse {
    const kindRaw = search.get("scope_kind") || "tenant";
    if (kindRaw !== "tenant" && kindRaw !== "workspace" && kindRaw !== "project") {
      return this.invalid("scope_kind", "scope_kind must be tenant, workspace or project");
    }
    const tenantId =
      search.get("tenant_id") ||
      headers["x-tenant-id"] ||
      (this.principal.tenantIds ?? [MOCK_NOTICE_TENANT_A])[0] ||
      "";
    const workspaceId = search.get("workspace_id") || undefined;
    const projectId = search.get("project_id") || undefined;
    if (!UUID_RE.test(tenantId)) return this.invalid("tenant_id", "tenant_id must be a UUID");
    if (kindRaw === "tenant" && (workspaceId || projectId)) {
      return this.invalid("scope_kind", "tenant scope must not set workspace_id or project_id");
    }
    if (kindRaw === "workspace") {
      if (!workspaceId || projectId) {
        return this.invalid("scope_kind", "workspace scope requires workspace_id only");
      }
      if (!UUID_RE.test(workspaceId)) return this.invalid("workspace_id", "workspace_id must be a UUID");
    }
    if (kindRaw === "project") {
      if (!workspaceId || !projectId) {
        return this.invalid("scope_kind", "project scope requires workspace_id and project_id");
      }
      if (!UUID_RE.test(workspaceId)) return this.invalid("workspace_id", "workspace_id must be a UUID");
      if (!UUID_RE.test(projectId)) return this.invalid("project_id", "project_id must be a UUID");
    }
    return { kind: kindRaw, tenant_id: tenantId, workspace_id: workspaceId, project_id: projectId };
  }

  handle(req: MockNoticeRequest): MockNoticeResponse {
    const method = req.method.toUpperCase();
    const url = new URL(req.path, "https://api.example.test");
    const headers = normalizeHeaders(req.headers);
    const path = url.pathname;
    if (!path.startsWith(COLLAB_NOTICES_API_PREFIX)) {
      return this.error(404, "NOT_FOUND", "route not found");
    }
    const rel = path.slice(COLLAB_NOTICES_API_PREFIX.length) || "/";

    if (rel === "/notices") {
      if (method !== "GET") return this.methodNotAllowed(method, rel, "GET");
      return this.listNotices(url.searchParams, headers);
    }
    const readMatch = /^\/notices\/([^/]+)\/read$/.exec(rel);
    if (readMatch) {
      if (method !== "POST") return this.methodNotAllowed(method, rel, "POST");
      return this.markRead(
        decodeURIComponent(readMatch[1] ?? ""),
        path,
        headers,
        req.body ?? null,
      );
    }
    return this.error(404, "NOT_FOUND", "route not found");
  }

  private methodNotAllowed(method: string, rel: string, allow: string): MockNoticeResponse {
    return {
      status: 405,
      headers: { Allow: allow },
      body: {
        code: "METHOD_NOT_ALLOWED",
        message: `${method} ${rel} is not supported`,
        trace_id: this.traceId(),
        retryable: false,
      },
    };
  }

  private listNotices(search: URLSearchParams, headers: Record<string, string>): MockNoticeResponse {
    const scopeResult = this.parseQueryScope(search, headers);
    if (!("kind" in scopeResult)) return scopeResult;
    const scope = scopeResult;

    if (!this.tenantVisible(scope.tenant_id)) {
      return this.notFound("notice.read", "notices", scope.tenant_id);
    }
    if (scope.workspace_id && !this.workspaceVisible(scope.tenant_id, scope.workspace_id)) {
      return this.notFound("notice.read", "notices", scope.tenant_id);
    }
    if (scope.project_id && scope.workspace_id) {
      const ws = this.workspaces.find((item) => item.id === scope.workspace_id);
      if (!ws) return this.notFound("notice.read", "notices", scope.tenant_id);
      if (!this.projectVisible(scope.tenant_id, scope.workspace_id, scope.project_id)) {
        return this.error(422, "SCOPE_MISMATCH", "requested scope is not contained in the authorized scope");
      }
    }
    if (!this.principal.canReadNotices) {
      return this.denied("notice.read", "notices", scope.tenant_id);
    }

    const state = search.get("state") || "";
    if (state && state !== "unread" && state !== "read") {
      return this.invalid("state", "state must be unread or read");
    }
    const types: string[] = [];
    for (const part of (search.get("type") || "").split(",")) {
      const candidate = part.trim().toLowerCase();
      if (!candidate) continue;
      if (!isCollabNoticeKind(candidate)) {
        return this.invalid("type", "unknown notice type");
      }
      if (!types.includes(candidate)) types.push(candidate);
    }

    const limitRaw = search.get("limit");
    let limit = 50;
    if (limitRaw !== null && limitRaw !== "") {
      const parsed = Number(limitRaw);
      if (!Number.isInteger(parsed) || parsed < 1 || parsed > 500) {
        return this.invalid("limit", "limit must be an integer between 1 and 500");
      }
      limit = parsed;
    }

    const fingerprint = JSON.stringify({
      scope_kind: scope.kind,
      tenant_id: scope.tenant_id,
      workspace_id: scope.workspace_id ?? "",
      project_id: scope.project_id ?? "",
      state,
      types,
    });
    let offset = 0;
    const cursorRaw = search.get("cursor");
    if (cursorRaw) {
      const decoded = decodeCursor(cursorRaw);
      if (!decoded || decoded.f !== fingerprint) {
        return this.invalid("cursor", "cursor is invalid for the current filters");
      }
      offset = decoded.o;
    }

    const filtered = this.notices
      .filter((notice) => notice.recipient_id === this.principal.id)
      .filter((notice) => notice.tenant_id === scope.tenant_id)
      .filter((notice) => !scope.workspace_id || notice.workspace_id === scope.workspace_id)
      .filter((notice) => !scope.project_id || notice.project_id === scope.project_id)
      .filter((notice) => !state || notice.state === state)
      .filter((notice) => types.length === 0 || types.includes(normalizeNoticeKind(notice.kind)))
      .sort((a, b) => {
        const byCreated = (b.created_at ?? "").localeCompare(a.created_at ?? "");
        if (byCreated !== 0) return byCreated;
        return a.id.localeCompare(b.id);
      });

    const page = filtered.slice(offset, offset + limit);
    const nextOffset = offset + page.length;
    const nextCursor = nextOffset < filtered.length ? encodeCursor({ o: nextOffset, f: fingerprint }) : "";
    const traceId = this.traceId();

    return {
      status: 200,
      headers: { "X-Trace-ID": traceId },
      body: {
        items: page.map(wireNotice),
        next_cursor: nextCursor,
        trace_id: traceId,
      },
    };
  }

  private markRead(
    noticeId: string,
    path: string,
    headers: Record<string, string>,
    rawBody: string | null,
  ): MockNoticeResponse {
    const action = "notice.read";

    // Own-only: missing, hidden and other-recipient notices all return 404
    // without revealing whether the notice exists.
    const record = this.notices.find((item) => item.id === noticeId);
    if (
      !record ||
      record.recipient_id !== this.principal.id ||
      !this.tenantVisible(record.tenant_id) ||
      !this.workspaceVisible(record.tenant_id, record.workspace_id)
    ) {
      return this.notFound(action, noticeId, record?.tenant_id);
    }
    if (!this.principal.canReadNotices) {
      return this.denied(action, noticeId, record.tenant_id);
    }

    // Authorization precedes idempotency lookup and replay (contract §3.4).
    const idempotencyKey = headers["idempotency-key"];
    if (!idempotencyKey || idempotencyKey.trim().length < 1 || idempotencyKey.length > 255) {
      return this.invalid("Idempotency-Key", "Idempotency-Key header is required (1-255 characters)");
    }
    const fingerprint = JSON.stringify({
      actor: this.principal.id,
      method: "POST",
      path,
      body: rawBody ?? "",
    });
    const existing = this.idempotency.get(idempotencyKey);
    if (existing) {
      if (existing.fingerprint !== fingerprint) {
        return this.error(
          409,
          "KEY_REUSED",
          "Idempotency-Key reused with a different request",
          "Idempotency-Key",
        );
      }
      this.auditEntry({
        actor: this.principal.id,
        action,
        result: "replayed",
        target_id: noticeId,
        tenant_id: record.tenant_id,
      });
      const traceId = this.traceId();
      return {
        status: existing.status,
        headers: { ...existing.headers, "Idempotent-Replayed": "true", "X-Trace-ID": traceId },
        body: existing.body,
      };
    }

    // If-Match is required on resource writes; invalid values release the key.
    const ifMatchRaw = headers["if-match"];
    const expectedRev = parseIfMatchRev(ifMatchRaw);
    if (expectedRev === null) {
      return this.invalid("If-Match", "If-Match must be the current integer rev");
    }
    if (expectedRev !== record.rev) {
      return this.error(409, "REV_CONFLICT", "notice rev has changed; reload and retry");
    }

    if (record.state !== "read") {
      record.state = "read";
      record.read_at = this.now();
      record.updated_at = record.read_at;
      record.rev += 1;
      this.auditEntry({
        actor: this.principal.id,
        action,
        result: "applied",
        target_id: noticeId,
        tenant_id: record.tenant_id,
      });
    }

    const traceId = this.traceId();
    const responseBody: NoticeReadEnvelope = {
      data: recordToNotice(record),
      allowed_actions: [],
      trace_id: traceId,
    };
    const response: MockNoticeResponse = {
      status: 200,
      headers: { "X-Trace-ID": traceId },
      body: { ...responseBody, data: wireNotice(record) },
    };
    this.idempotency.set(idempotencyKey, {
      fingerprint,
      status: response.status,
      body: response.body,
      headers: response.headers,
    });
    return response;
  }

  /**
   * Simulates event-driven notice delivery. The event/dedupe key makes
   * delivery idempotent: a repeated event never creates a second notice.
   */
  deliver(record: MockNoticeRecord): MockNoticeDeliveryResult {
    const existing = this.notices.find(
      (item) =>
        item.tenant_id === record.tenant_id &&
        Boolean(record.event_id) &&
        item.event_id === record.event_id &&
        item.recipient_id === record.recipient_id,
    );
    if (existing) {
      this.auditEntry({
        actor: "event-consumer",
        action: "notice.deliver",
        result: "replayed",
        target_id: existing.id,
        reason_code: "DUPLICATE_EVENT",
        tenant_id: existing.tenant_id,
      });
      return { outcome: "duplicate", notice: existing };
    }
    const stored: MockNoticeRecord = { ...record };
    this.notices.push(stored);
    this.auditEntry({
      actor: "event-consumer",
      action: "notice.deliver",
      result: "applied",
      target_id: stored.id,
      tenant_id: stored.tenant_id,
    });
    return { outcome: "created", notice: stored };
  }
}

/**
 * A `fetch` implementation that routes the real ApiClient through the
 * contract mock, exercising production HTTP envelopes, headers and errors.
 */
export function createNoticesMockFetch(mock: CollabNoticesContractMock): typeof fetch {
  return (async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl, "https://api.example.test");
    const headers: Record<string, string> = {};
    new Headers(init?.headers).forEach((value, key) => {
      headers[key] = value;
    });
    let body: string | null = null;
    if (typeof init?.body === "string") body = init.body;
    const result = mock.handle({
      method: init?.method ?? "GET",
      path: `${url.pathname}${url.search}`,
      headers,
      body,
    });
    const responseHeaders = new Headers({ "Content-Type": "application/json", ...result.headers });
    return new Response(result.body === null ? null : JSON.stringify(result.body), {
      status: result.status,
      headers: responseHeaders,
    });
  }) as typeof fetch;
}

/** Convenience factory used by view tests. */
export function createNoticeListResponse(list: NoticeList): MockNoticeResponse {
  return { status: 200, headers: {}, body: list };
}
