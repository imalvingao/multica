import { COLLAB_API_PREFIX } from "./api";
import { codePointLength, type CollabErrorEnvelope, type CollabSyncScope, type SyncRecord } from "./schema";

/**
 * In-memory contract simulation for the sync endpoints of contract v0.1
 * (docs/collab-v1-contract.md §3, §4, §6.4, §9).
 *
 * It implements only what slice T-06b exercises — GET /sync, POST
 * /sync/{event}/retry, and the absence of an execution-side master create
 * entry — and keeps every rule from the contract that the sync view relies on:
 * tenant/scope visibility, sync.read / sync.retry permissions, denial audit,
 * pagination, strict write validation, Idempotency-Key replay, stable event
 * IDs, and stale-event handling. It is used by contract-simulation tests and
 * never ships as a production API.
 */

export const MOCK_TENANT_A = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
export const MOCK_WORKSPACE_A = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
export const MOCK_PROJECT_A = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
export const MOCK_TENANT_B = "11111111-1111-4111-8111-111111111111";
export const MOCK_WORKSPACE_B = "22222222-2222-4222-8222-222222222222";
export const MOCK_PROJECT_B = "33333333-3333-4333-8333-333333333333";

export const MOCK_EVENT_ITERATION_CREATE = "66666666-6666-4666-8666-666666666673";
export const MOCK_EVENT_ITERATION_CHANGE = "66666666-6666-4666-8666-666666666674";
export const MOCK_EVENT_RELEASE_CREATE = "66666666-6666-4666-8666-666666666675";
export const MOCK_EVENT_RELEASE_STALE = "66666666-6666-4666-8666-666666666676";
export const MOCK_EVENT_ITERATION_CANCEL = "66666666-6666-4666-8666-666666666677";
export const MOCK_EVENT_RELEASE_ARCHIVE = "66666666-6666-4666-8666-666666666678";
export const MOCK_EVENT_TENANT_B = "66666666-6666-4666-8666-666666666679";

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export interface MockSyncRecord extends SyncRecord {
  tenant_id: string;
  workspace_id: string;
  project_id: string;
}

export interface MockPrincipal {
  id: string;
  /** Tenants the caller may address. Defaults to tenant A. */
  tenantIds?: string[];
  canReadSync?: boolean;
  canRetrySync?: boolean;
  /** Optional workspace / project allowlist inside the caller's tenants. */
  visibleWorkspaces?: string[];
  visibleProjects?: string[];
  /** Demand-side create permission; execution-side callers never hold it. */
  canCreateMaster?: boolean;
}

export interface MockAuditEntry {
  id: string;
  at: string;
  actor: string;
  action: string;
  result: "applied" | "denied" | "replayed" | "ignored_stale";
  target_id: string;
  reason_code?: string;
  reason?: string;
  tenant_id?: string;
  attempt?: number;
}

export interface MockRetryHistoryEntry {
  at: string;
  event_id: string;
  actor: string;
  reason: string;
  attempt: number;
  replayed: boolean;
}

export interface MockWorkspaceSeed {
  id: string;
  tenant_id: string;
  project_ids?: string[];
}

export interface CollabMockOptions {
  records?: MockSyncRecord[];
  principal?: MockPrincipal;
  workspaces?: MockWorkspaceSeed[];
  now?: () => string;
}

export interface MockRequest {
  method: string;
  path: string;
  headers?: Record<string, string | undefined>;
  body?: string | null;
}

export interface MockResponse {
  status: number;
  headers: Record<string, string>;
  body: unknown;
}

export interface DeliverResult {
  outcome: "created" | "duplicate" | "skipped_stale";
  event_id: string;
}

interface StoredRetry {
  fingerprint: string;
  status: number;
  body: unknown;
  headers: Record<string, string>;
}

const DEFAULT_TIME_START = Date.parse("2026-12-27T11:00:00Z");

function publicRecord(record: MockSyncRecord): SyncRecord {
  return {
    event_id: record.event_id,
    rev: record.rev ?? 1,
    object_type: record.object_type,
    object_id: record.object_id,
    event_type: record.event_type,
    action: record.action,
    target_state: record.target_state,
    source_version: record.source_version,
    status: record.status,
    attempt: record.attempt,
    last_error: record.last_error,
    updated_at: record.updated_at,
  };
}

function recordKey(tenantId: string, objectType: string, objectId: string): string {
  return `${tenantId}:${objectType}:${objectId}`;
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

/** Deterministic sync-record fixture used by contract-simulation tests. */
export function syncMockFixture(): MockSyncRecord[] {
  const base = {
    tenant_id: MOCK_TENANT_A,
    workspace_id: MOCK_WORKSPACE_A,
    project_id: MOCK_PROJECT_A,
  };
  return [
    {
      ...base,
      event_id: MOCK_EVENT_ITERATION_CREATE,
      rev: 1,
      object_type: "iteration",
      object_id: "44444444-4444-4444-8444-444444444444",
      event_type: "planning.iteration.changed",
      action: "create",
      target_state: "plan",
      source_version: 1,
      status: "failed",
      attempt: 3,
      last_error: "consumer timeout after 10s (worker lease expired)",
      updated_at: "2026-12-27T10:31:00Z",
    },
    {
      ...base,
      event_id: MOCK_EVENT_ITERATION_CHANGE,
      rev: 1,
      object_type: "iteration",
      object_id: "44444444-4444-4444-8444-444444444444",
      event_type: "planning.iteration.changed",
      action: "change",
      target_state: "in_progress",
      source_version: 3,
      status: "success",
      attempt: 1,
      last_error: null,
      updated_at: "2026-12-27T10:40:00Z",
    },
    {
      ...base,
      event_id: MOCK_EVENT_RELEASE_CREATE,
      rev: 1,
      object_type: "release",
      object_id: "55555555-5555-4555-8555-555555555555",
      event_type: "planning.release.changed",
      action: "create",
      target_state: "plan",
      source_version: 1,
      status: "pending",
      attempt: 0,
      last_error: null,
      updated_at: "2026-12-27T10:41:00Z",
    },
    {
      ...base,
      event_id: MOCK_EVENT_RELEASE_STALE,
      rev: 1,
      object_type: "release",
      object_id: "55555555-5555-4555-8555-555555555556",
      event_type: "planning.release.changed",
      action: "change",
      target_state: "plan",
      source_version: 2,
      status: "skipped_stale",
      attempt: 1,
      last_error: "stale source_version 2 < applied 5",
      updated_at: "2026-12-27T10:42:00Z",
    },
    {
      ...base,
      event_id: MOCK_EVENT_ITERATION_CANCEL,
      rev: 1,
      object_type: "iteration",
      object_id: "44444444-4444-4444-8444-444444444444",
      event_type: "planning.iteration.changed",
      action: "cancel",
      target_state: "cancelled",
      source_version: 4,
      status: "success",
      attempt: 1,
      last_error: null,
      updated_at: "2026-12-27T10:43:00Z",
    },
    {
      ...base,
      event_id: MOCK_EVENT_RELEASE_ARCHIVE,
      rev: 1,
      object_type: "release",
      object_id: "55555555-5555-4555-8555-555555555555",
      event_type: "planning.release.changed",
      action: "archive",
      target_state: "plan",
      source_version: 5,
      status: "success",
      attempt: 2,
      last_error: null,
      updated_at: "2026-12-27T10:44:00Z",
    },
    {
      tenant_id: MOCK_TENANT_B,
      workspace_id: MOCK_WORKSPACE_B,
      project_id: MOCK_PROJECT_B,
      event_id: MOCK_EVENT_TENANT_B,
      rev: 1,
      object_type: "iteration",
      object_id: "44444444-4444-4444-8444-444444444446",
      event_type: "planning.iteration.changed",
      action: "create",
      target_state: "plan",
      source_version: 1,
      status: "failed",
      attempt: 1,
      last_error: "tenant B consumer failure",
      updated_at: "2026-12-27T10:45:00Z",
    },
  ];
}

export function defaultMockWorkspaces(): MockWorkspaceSeed[] {
  return [
    { id: MOCK_WORKSPACE_A, tenant_id: MOCK_TENANT_A, project_ids: [MOCK_PROJECT_A] },
    { id: MOCK_WORKSPACE_B, tenant_id: MOCK_TENANT_B, project_ids: [MOCK_PROJECT_B] },
  ];
}

export function defaultMockPrincipal(): MockPrincipal {
  return {
    id: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    tenantIds: [MOCK_TENANT_A],
    canReadSync: true,
    canRetrySync: true,
    canCreateMaster: false,
  };
}

export class CollabContractMock {
  records: MockSyncRecord[];
  audit: MockAuditEntry[] = [];
  retryHistory: MockRetryHistoryEntry[] = [];
  principal: MockPrincipal;
  private workspaces: MockWorkspaceSeed[];
  private idempotency = new Map<string, StoredRetry>();
  private appliedVersions = new Map<string, number>();
  private clockStep = 0;
  private traceStep = 0;
  private auditStep = 0;
  private now: () => string;

  constructor(options: CollabMockOptions = {}) {
    this.records = (options.records ?? syncMockFixture()).map((record) => ({
      ...record,
      rev: record.rev ?? 1,
    }));
    this.principal = { ...defaultMockPrincipal(), ...(options.principal ?? {}) };
    this.workspaces = options.workspaces ?? defaultMockWorkspaces();
    this.now = options.now ?? (() => this.advanceClock());
    for (const record of this.records) {
      if (record.status === "success") this.noteApplied(record);
    }
  }

  private advanceClock(): string {
    const at = new Date(DEFAULT_TIME_START + this.clockStep * 1000).toISOString();
    this.clockStep += 1;
    return at.replace(".000Z", "Z");
  }

  private traceId(): string {
    this.traceStep += 1;
    return `mock-trace-${this.traceStep.toString(16).padStart(8, "0")}`;
  }

  private auditEntry(entry: Omit<MockAuditEntry, "id" | "at">): void {
    this.auditStep += 1;
    this.audit.push({
      id: `mock-audit-${this.auditStep.toString(16).padStart(8, "0")}`,
      at: this.now(),
      ...entry,
    });
  }

  private noteApplied(record: MockSyncRecord): void {
    const key = recordKey(record.tenant_id, record.object_type, record.object_id);
    const current = this.appliedVersions.get(key);
    if (current === undefined || record.source_version > current) {
      this.appliedVersions.set(key, record.source_version);
    }
  }

  private error(
    status: number,
    code: string,
    message: string,
    field?: string,
    retryable = false,
  ): MockResponse {
    const body: CollabErrorEnvelope & { field?: string } = {
      code,
      message,
      trace_id: this.traceId(),
      retryable,
    };
    if (field) body.field = field;
    return { status, headers: {}, body };
  }

  private invalid(field: string, message: string): MockResponse {
    return this.error(400, "INVALID_FIELD", message, field);
  }

  private denied(action: string, targetId: string, tenantId?: string): MockResponse {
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

  private notFound(action: string, targetId: string, tenantId?: string): MockResponse {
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
    return (this.principal.tenantIds ?? [MOCK_TENANT_A]).includes(tenantId);
  }

  private workspaceVisible(tenantId: string, workspaceId: string): boolean {
    const ws = this.workspaces.find((item) => item.id === workspaceId);
    if (!ws) return false;
    if (ws.tenant_id !== tenantId) return false;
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

  private parseQueryScope(search: URLSearchParams, headers: Record<string, string>): CollabSyncScope | MockResponse {
    const kindRaw = search.get("scope_kind") || "tenant";
    if (kindRaw !== "tenant" && kindRaw !== "workspace" && kindRaw !== "project") {
      return this.invalid("scope_kind", "scope_kind must be tenant, workspace or project");
    }
    const tenantId = search.get("tenant_id") || headers["x-tenant-id"] || (this.principal.tenantIds ?? [MOCK_TENANT_A])[0] || "";
    const workspaceId = search.get("workspace_id") || undefined;
    const projectId = search.get("project_id") || undefined;
    if (!UUID_RE.test(tenantId)) {
      return this.invalid("tenant_id", "tenant_id must be a UUID");
    }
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

  handle(req: MockRequest): MockResponse {
    const method = req.method.toUpperCase();
    const url = new URL(req.path, "https://api.example.test");
    const headers = normalizeHeaders(req.headers);
    const path = url.pathname;
    if (!path.startsWith(COLLAB_API_PREFIX)) {
      return this.error(404, "NOT_FOUND", "route not found");
    }
    const rel = path.slice(COLLAB_API_PREFIX.length) || "/";

    if (rel === "/sync") {
      if (method !== "GET") return this.methodNotAllowed(method, rel);
      return this.listSync(url.searchParams, headers);
    }
    const retryMatch = /^\/sync\/([^/]+)\/retry$/.exec(rel);
    if (retryMatch) {
      if (method !== "POST") return this.methodNotAllowed(method, rel);
      return this.retrySync(decodeURIComponent(retryMatch[1] ?? ""), url.searchParams, headers, req.body ?? null);
    }
    if (rel === "/iterations" || rel === "/releases") {
      if (method === "GET") return { status: 200, headers: {}, body: { items: [], next_cursor: "", trace_id: this.traceId() } };
      if (method === "POST") {
        return this.createMaster(rel === "/iterations" ? "iterations" : "releases", req.body ?? null);
      }
      if (method === "PATCH" || method === "DELETE") return this.methodNotAllowed(method, rel);
    }
    return this.error(404, "NOT_FOUND", "route not found");
  }

  private methodNotAllowed(method: string, rel: string): MockResponse {
    return {
      status: 405,
      headers: { Allow: "GET" },
      body: {
        code: "METHOD_NOT_ALLOWED",
        message: `${method} ${rel} is not supported`,
        trace_id: this.traceId(),
        retryable: false,
      },
    };
  }

  /** Execution-side callers have no create entry: the API denies them. */
  private createMaster(kind: "iterations" | "releases", body: string | null): MockResponse {
    const action = kind === "iterations" ? "iteration.create" : "release.create";
    if (!this.principal.canCreateMaster) {
      return this.denied(action, "collection", this.principal.tenantIds?.[0]);
    }
    let payload: unknown;
    try {
      payload = body ? JSON.parse(body) : null;
    } catch {
      return this.invalid("body", "body must be valid JSON");
    }
    return {
      status: 201,
      headers: {},
      body: {
        data: { ...(payload && typeof payload === "object" ? payload : {}), source: "demand", sync_status: "pending" },
        allowed_actions: [],
        trace_id: this.traceId(),
      },
    };
  }

  private listSync(search: URLSearchParams, headers: Record<string, string>): MockResponse {
    const scopeResult = this.parseQueryScope(search, headers);
    if (!("kind" in scopeResult)) return scopeResult;
    const scope = scopeResult;

    if (!this.tenantVisible(scope.tenant_id)) {
      return this.notFound("sync.read", "sync", scope.tenant_id);
    }
    if (scope.workspace_id && !this.workspaceVisible(scope.tenant_id, scope.workspace_id)) {
      return this.notFound("sync.read", "sync", scope.tenant_id);
    }
    if (scope.project_id && scope.workspace_id && !this.workspaceVisible(scope.tenant_id, scope.workspace_id)) {
      return this.notFound("sync.read", "sync", scope.tenant_id);
    }
    if (scope.project_id && scope.workspace_id && !this.projectVisible(scope.tenant_id, scope.workspace_id, scope.project_id)) {
      const ws = this.workspaces.find((item) => item.id === scope.workspace_id);
      if (!ws) return this.notFound("sync.read", "sync", scope.tenant_id);
      return this.error(422, "SCOPE_MISMATCH", "requested scope is not contained in the authorized scope");
    }
    if (!this.principal.canReadSync) {
      return this.denied("sync.read", "sync", scope.tenant_id);
    }

    const status = search.get("status") || "";
    const objectType = search.get("object_type") || "";
    if (status && !["pending", "success", "failed", "skipped_stale"].includes(status)) {
      return this.invalid("status", "invalid sync status filter");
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
      status,
      object_type: objectType,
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

    const filtered = this.records
      .filter((record) => record.tenant_id === scope.tenant_id)
      .filter((record) => !scope.workspace_id || record.workspace_id === scope.workspace_id)
      .filter((record) => !scope.project_id || record.project_id === scope.project_id)
      .filter((record) => !status || record.status === status)
      .filter((record) => !objectType || record.object_type === objectType)
      .sort((a, b) => {
        const byUpdated = (b.updated_at ?? "").localeCompare(a.updated_at ?? "");
        if (byUpdated !== 0) return byUpdated;
        return a.event_id.localeCompare(b.event_id);
      });

    const page = filtered.slice(offset, offset + limit);
    const nextOffset = offset + page.length;
    const nextCursor = nextOffset < filtered.length ? encodeCursor({ o: nextOffset, f: fingerprint }) : "";

    const read = this.principal.canReadSync === true;
    const retry = read && this.principal.canRetrySync === true;
    return {
      status: 200,
      headers: {},
      body: {
        items: page.map(publicRecord),
        next_cursor: nextCursor,
        trace_id: this.traceId(),
        permissions: {
          "sync.read": read,
          "sync.retry": retry,
        },
      },
    };
  }

  private retrySync(
    eventId: string,
    search: URLSearchParams,
    headers: Record<string, string>,
    rawBody: string | null,
  ): MockResponse {
    const action = "sync.retry";
    if (!UUID_RE.test(eventId)) {
      return this.invalid("event", "event must be a UUID");
    }
    const idempotencyKey = headers["idempotency-key"];
    if (!idempotencyKey || idempotencyKey.length < 1 || idempotencyKey.length > 255) {
      return this.invalid("Idempotency-Key", "Idempotency-Key header is required (1-255 characters)");
    }
    let body: unknown;
    try {
      body = rawBody === null || rawBody === "" ? null : JSON.parse(rawBody);
    } catch {
      return this.invalid("body", "body must be valid JSON");
    }
    if (!body || typeof body !== "object" || Array.isArray(body)) {
      return this.invalid("body", "body must be a JSON object");
    }
    for (const key of Object.keys(body as Record<string, unknown>)) {
      if (key !== "reason") return this.invalid(key, `unknown field ${key}`);
    }
    const reasonRaw = (body as { reason?: unknown }).reason;
    const reason = typeof reasonRaw === "string" ? reasonRaw.trim() : "";
    const reasonLength = codePointLength(reason);
    if (reasonLength < 1 || reasonLength > 500) {
      return this.invalid("reason", "reason must be 1-500 characters");
    }

    // Optional requested visibility scope on an object route.
    if (search.get("tenant_id") || search.get("scope_kind")) {
      const requested = this.parseQueryScope(search, headers);
      if (!("kind" in requested)) return requested;
      if (requested.tenant_id !== this.recordTenant(eventId)) {
        return this.notFound(action, eventId, requested.tenant_id);
      }
    }

    const record = this.records.find((item) => item.event_id === eventId);
    if (!record || !this.tenantVisible(record.tenant_id)) {
      this.auditEntry({
        actor: this.principal.id,
        action,
        result: "denied",
        target_id: eventId,
        reason_code: "NOT_FOUND",
        reason,
      });
      return this.error(404, "NOT_FOUND", "sync event not found");
    }
    if (!this.workspaceVisible(record.tenant_id, record.workspace_id)) {
      this.auditEntry({
        actor: this.principal.id,
        action,
        result: "denied",
        target_id: eventId,
        reason_code: "NOT_FOUND",
        reason,
      });
      return this.error(404, "NOT_FOUND", "sync event not found");
    }
    if (!this.principal.canRetrySync) {
      this.auditEntry({
        actor: this.principal.id,
        action,
        result: "denied",
        target_id: eventId,
        reason_code: "DENIED",
        tenant_id: record.tenant_id,
        reason,
      });
      return this.error(403, "DENIED", "sync.retry permission is required");
    }

    // Authorization precedes idempotency replay (contract §3.4).
    const fingerprint = JSON.stringify({
      actor: this.principal.id,
      eventId,
      reason,
    });
    const existing = this.idempotency.get(idempotencyKey);
    if (existing) {
      if (existing.fingerprint !== fingerprint) {
        return this.error(409, "KEY_REUSED", "Idempotency-Key reused with a different request");
      }
      this.auditEntry({
        actor: this.principal.id,
        action,
        result: "replayed",
        target_id: eventId,
        tenant_id: record.tenant_id,
        reason,
        attempt: record.attempt,
      });
      return {
        status: existing.status,
        headers: { ...existing.headers, "Idempotent-Replayed": "true" },
        body: existing.body,
      };
    }

    // If-Match is checked after idempotency replay (contract §3.3): a replayed
    // request with the original key and body returns the cached 202 even if
    // the record's rev has since advanced.
    const rawIfMatch = (headers["if-match"] ?? "").trim();
    if (rawIfMatch === "") {
      return this.invalid("If-Match", "If-Match with the current rev is required");
    }
    if (rawIfMatch.startsWith("W/")) {
      return this.invalid("If-Match", "If-Match must carry an integer rev");
    }
    const normalizedIfMatch = rawIfMatch.replace(/^"+|"+$/g, "");
    const expectedRev = /^-?\d+$/.test(normalizedIfMatch) ? Number(normalizedIfMatch) : NaN;
    if (!Number.isFinite(expectedRev) || expectedRev < 0) {
      return this.invalid("If-Match", "If-Match must carry an integer rev");
    }
    if (expectedRev !== (record.rev ?? 1)) {
      return this.error(409, "REV_CONFLICT", "rev precondition failed; reload the resource and retry");
    }

    record.attempt += 1;
    record.rev = (record.rev ?? 1) + 1;
    record.status = "pending";
    const scheduledAt = this.now();
    record.updated_at = scheduledAt;
    this.retryHistory.push({
      at: scheduledAt,
      event_id: eventId,
      actor: this.principal.id,
      reason,
      attempt: record.attempt,
      replayed: false,
    });
    this.auditEntry({
      actor: this.principal.id,
      action,
      result: "applied",
      target_id: eventId,
      tenant_id: record.tenant_id,
      reason,
      attempt: record.attempt,
    });
    const traceId = this.traceId();
    const responseBody = {
      data: {
        event_id: record.event_id,
        original_event_id: record.event_id,
        status: "pending",
        attempt: record.attempt,
        reason,
        scheduled_at: scheduledAt,
      },
      allowed_actions: [],
      trace_id: traceId,
    };
    const response: MockResponse = {
      status: 202,
      headers: { "X-Trace-ID": traceId },
      body: responseBody,
    };
    this.idempotency.set(idempotencyKey, {
      fingerprint,
      status: response.status,
      body: response.body,
      headers: response.headers,
    });
    return response;
  }

  private recordTenant(eventId: string): string | undefined {
    return this.records.find((item) => item.event_id === eventId)?.tenant_id;
  }

  /**
   * Simulates a demand-side sync delivery: stable IDs are idempotent upserts
   * and a lower `source_version` never overwrites newer master data; the
   * stale delivery is recorded as `skipped_stale`.
   */
  deliver(record: MockSyncRecord): DeliverResult {
    if (this.records.some((item) => item.event_id === record.event_id)) {
      return { outcome: "duplicate", event_id: record.event_id };
    }
    const key = recordKey(record.tenant_id, record.object_type, record.object_id);
    const applied = this.appliedVersions.get(key);
    if (record.status === "success" && applied !== undefined && record.source_version <= applied) {
      const stale: MockSyncRecord = {
        ...record,
        rev: record.rev ?? 1,
        status: "skipped_stale",
        last_error: `stale source_version ${record.source_version} < applied ${applied}`,
      };
      this.records.push(stale);
      this.auditEntry({
        actor: "demand-sync",
        action: "sync.consume",
        result: "ignored_stale",
        target_id: record.event_id,
        reason_code: "SKIPPED_STALE",
        tenant_id: record.tenant_id,
      });
      return { outcome: "skipped_stale", event_id: record.event_id };
    }
    this.records.push({ ...record, rev: record.rev ?? 1 });
    if (record.status === "success") this.noteApplied(record);
    return { outcome: "created", event_id: record.event_id };
  }
}

/**
 * A `fetch` implementation that routes the real ApiClient through the
 * contract mock, so core API code and views exercise the same HTTP envelope,
 * headers and error path as production.
 */
export function createCollabMockFetch(mock: CollabContractMock): typeof fetch {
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
