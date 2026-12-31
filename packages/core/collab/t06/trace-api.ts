import { z } from "zod";

import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import {
  CollabAuditListSchema,
  CollabContextPackSchema,
  CollabEventListSchema,
  EMPTY_AUDIT_LIST,
  EMPTY_CONTEXT_PACK,
  EMPTY_EVENT_LIST,
  type CollabAuditList,
  type CollabContextPack,
  type CollabEventList,
} from "./schema";

/** Collaboration API base path (contract v0.1 §1). */
export const COLLAB_API_BASE = "/api/collab/v1";

export interface CollabListScope {
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
}

export interface CollabRequestOptions {
  signal?: AbortSignal;
}

/**
 * Event timeline query. Mirrors the server implementation in
 * `docs/collab-trace-v1.md` Endpoints (§`GET /events`).
 */
export interface CollabEventQuery extends CollabListScope {
  entity?: string;
  entityType?: string;
  entityId?: string;
  type?: string;
  source?: string;
  actorType?: string;
  actorId?: string;
  taskId?: string;
  failureKind?: string;
  since?: string;
  until?: string;
  cursor?: string;
  limit?: number;
  format?: "json" | "csv";
}

/**
 * Audit log query. Filter names mirror the server
 * `docs/collab-trace-v1.md` §`GET /audit` implementation; `action` is exact
 * and `actionPrefix` is a prefix match rule.
 */
export interface CollabAuditQuery extends CollabListScope {
  category?: string;
  action?: string;
  actionPrefix?: string;
  actorType?: string;
  actorId?: string;
  targetType?: string;
  targetId?: string;
  result?: string;
  reasonCode?: string;
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
}

/** CSV export response metadata from the HTTP layer. */
export interface CollabExportResult {
  blob: Blob;
  /** True when the server set `X-Export-Truncated: true` (2,000-row cap). */
  truncated: boolean;
  /** Response trace id from `X-Trace-ID`, when the server sent one. */
  traceId: string | null;
}

export interface CollabContextQuery extends CollabListScope {
  taskId?: string;
  asOf?: string;
}

export interface CollabOptionsScope extends CollabListScope {
  q?: string;
  cursor?: string;
  limit?: number;
}

export interface CollabEventOptionsQuery extends CollabOptionsScope {
  field: "entity" | "actor";
  entityType?: string;
  actorType?: string;
}

export interface CollabAuditOptionsQuery extends CollabOptionsScope {
  field: "actor";
  actorType?: string;
}

export interface CollabContextOptionsQuery extends CollabOptionsScope {
  asOf?: string;
}

export interface CollabPickerOptionDto {
  kind: string;
  id: string;
  label: string;
  hint?: string;
}

export interface CollabOptionsPage {
  items: CollabPickerOptionDto[];
  nextCursor: string | null;
  traceId: string | null;
}

const EMPTY_OPTIONS_PAGE: CollabOptionsPage = Object.freeze({
  items: [],
  nextCursor: null,
  traceId: null,
});

const CollabPickerOptionSchema = z.object({
  kind: z.string().default(""),
  id: z.string(),
  label: z.string().default(""),
  hint: z.string().optional(),
});

const CollabOptionsEnvelopeSchema = z.object({
  items: z.array(CollabPickerOptionSchema).default([]),
  next_cursor: z
    .preprocess((value) => (typeof value === "string" && value.trim() ? value : null), z.string().nullable())
    .default(null),
  trace_id: z
    .preprocess((value) => (typeof value === "string" && value.trim() ? value : null), z.string().nullable())
    .default(null),
});

function withQuery(path: string, params: URLSearchParams): string {
  const query = params.toString();
  return query ? `${path}?${query}` : path;
}

function appendScope(params: URLSearchParams, scope: CollabListScope): void {
  const workspaceId = scope.workspaceId?.trim() || undefined;
  const projectId = scope.projectId?.trim() || undefined;
  const tenantId = scope.tenantId?.trim() || undefined;

  if (projectId && workspaceId) {
    params.set("scope_kind", "project");
    if (tenantId) params.set("tenant_id", tenantId);
    params.set("workspace_id", workspaceId);
    params.set("project_id", projectId);
  } else if (workspaceId) {
    params.set("scope_kind", "workspace");
    if (tenantId) params.set("tenant_id", tenantId);
    params.set("workspace_id", workspaceId);
  } else if (tenantId) {
    params.set("scope_kind", "tenant");
    params.set("tenant_id", tenantId);
  }
}

function appendOptional(params: URLSearchParams, key: string, value: string | number | undefined | null): void {
  if (value === undefined || value === null) return;
  const text = String(value).trim();
  if (!text) return;
  params.set(key, text);
}

export function buildEventsParams(query: CollabEventQuery = {}): URLSearchParams {
  const params = new URLSearchParams();
  appendScope(params, query);
  appendOptional(params, "entity", query.entity);
  appendOptional(params, "entity_type", query.entityType);
  appendOptional(params, "entity_id", query.entityId);
  appendOptional(params, "type", query.type);
  appendOptional(params, "source", query.source);
  appendOptional(params, "actor_type", query.actorType);
  appendOptional(params, "actor_id", query.actorId);
  appendOptional(params, "task_id", query.taskId);
  appendOptional(params, "failure_kind", query.failureKind);
  appendOptional(params, "since", query.since);
  appendOptional(params, "until", query.until);
  if (query.format) params.set("format", query.format);
  appendOptional(params, "cursor", query.cursor);
  appendOptional(params, "limit", query.limit);
  return params;
}

export function buildAuditParams(query: CollabAuditQuery = {}): URLSearchParams {
  const params = new URLSearchParams();
  appendScope(params, query);
  appendOptional(params, "category", query.category);
  appendOptional(params, "action", query.action);
  appendOptional(params, "action_prefix", query.actionPrefix);
  appendOptional(params, "actor_type", query.actorType);
  appendOptional(params, "actor_id", query.actorId);
  appendOptional(params, "target_type", query.targetType);
  appendOptional(params, "target_id", query.targetId);
  appendOptional(params, "result", query.result);
  appendOptional(params, "reason_code", query.reasonCode);
  appendOptional(params, "from", query.from);
  appendOptional(params, "to", query.to);
  appendOptional(params, "cursor", query.cursor);
  appendOptional(params, "limit", query.limit);
  return params;
}

export function buildContextParams(query: CollabContextQuery = {}): URLSearchParams {
  const params = new URLSearchParams();
  appendScope(params, query);
  appendOptional(params, "task_id", query.taskId);
  appendOptional(params, "as_of", query.asOf);
  return params;
}

export function buildEventOptionsParams(query: CollabEventOptionsQuery): URLSearchParams {
  const params = new URLSearchParams();
  appendScope(params, query);
  params.set("field", query.field);
  appendOptional(params, "entity_type", query.entityType);
  appendOptional(params, "actor_type", query.actorType);
  appendOptional(params, "q", query.q);
  appendOptional(params, "cursor", query.cursor);
  appendOptional(params, "limit", query.limit);
  return params;
}

export function buildAuditOptionsParams(query: CollabAuditOptionsQuery): URLSearchParams {
  const params = new URLSearchParams();
  appendScope(params, query);
  params.set("field", "actor");
  appendOptional(params, "actor_type", query.actorType);
  appendOptional(params, "q", query.q);
  appendOptional(params, "cursor", query.cursor);
  appendOptional(params, "limit", query.limit);
  return params;
}

export function buildContextOptionsParams(query: CollabContextOptionsQuery): URLSearchParams {
  const params = new URLSearchParams();
  appendScope(params, query);
  appendOptional(params, "as_of", query.asOf);
  appendOptional(params, "q", query.q);
  appendOptional(params, "cursor", query.cursor);
  appendOptional(params, "limit", query.limit);
  return params;
}

function normalizeListRaw(raw: unknown): unknown {
  if (Array.isArray(raw)) return { items: raw, next_cursor: null, trace_id: null };
  if (raw && typeof raw === "object") {
    const record = raw as Record<string, unknown>;
    const data = record.data;
    if (data && typeof data === "object" && !Array.isArray(data)) {
      const inner = data as Record<string, unknown>;
      if (Array.isArray(inner.items)) {
        return {
          items: inner.items,
          next_cursor: inner.next_cursor ?? null,
          trace_id: inner.trace_id ?? record.trace_id ?? null,
        };
      }
    }
    return record;
  }
  return raw;
}

/** Some single-resource-style endpoints wrap the payload in `{data, ...}`. */
function unwrapSingleRaw(raw: unknown): unknown {
  if (raw && typeof raw === "object" && !Array.isArray(raw)) {
    const record = raw as Record<string, unknown>;
    if (record.data && typeof record.data === "object" && !Array.isArray(record.data)) {
      return record.data;
    }
  }
  return raw;
}

export const collabApi = {
  async listEvents(query: CollabEventQuery = {}, options?: CollabRequestOptions): Promise<CollabEventList> {
    const path = withQuery(`${COLLAB_API_BASE}/events`, buildEventsParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(normalizeListRaw(raw), CollabEventListSchema, EMPTY_EVENT_LIST, {
      endpoint: "GET /api/collab/v1/events",
    });
  },

  /** Authorized CSV export of the process timeline (`format=csv`, `event.read`). */
  async exportEventsCsv(
    query: CollabEventQuery = {},
    options?: CollabRequestOptions,
  ): Promise<CollabExportResult> {
    const path = withQuery(`${COLLAB_API_BASE}/events`, buildEventsParams({ ...query, format: "csv" }));
    const { blob, headers } = await api.fetchBlobWithHeaders(
      path,
      options?.signal ? { signal: options.signal } : undefined,
    );
    return {
      blob,
      truncated: headers.get("x-export-truncated")?.trim().toLowerCase() === "true",
      traceId: headers.get("x-trace-id"),
    };
  },

  async listAudit(query: CollabAuditQuery = {}, options?: CollabRequestOptions): Promise<CollabAuditList> {
    const path = withQuery(`${COLLAB_API_BASE}/audit`, buildAuditParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(normalizeListRaw(raw), CollabAuditListSchema, EMPTY_AUDIT_LIST, {
      endpoint: "GET /api/collab/v1/audit",
    });
  },

  /** Authorized audit CSV export (`GET /audit/export`, `audit.export`). */
  async exportAuditCsv(
    query: CollabAuditQuery = {},
    options?: CollabRequestOptions,
  ): Promise<CollabExportResult> {
    const path = withQuery(`${COLLAB_API_BASE}/audit/export`, buildAuditParams(query));
    const { blob, headers } = await api.fetchBlobWithHeaders(
      path,
      options?.signal ? { signal: options.signal } : undefined,
    );
    return {
      blob,
      truncated: headers.get("x-export-truncated")?.trim().toLowerCase() === "true",
      traceId: headers.get("x-trace-id"),
    };
  },

  async listEventOptions(
    query: CollabEventOptionsQuery,
    options?: CollabRequestOptions,
  ): Promise<CollabOptionsPage> {
    const path = withQuery(`${COLLAB_API_BASE}/events/options`, buildEventOptionsParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(raw, CollabOptionsEnvelopeSchema, EMPTY_OPTIONS_PAGE, {
      endpoint: "GET /api/collab/v1/events/options",
    });
  },

  async listAuditOptions(
    query: CollabAuditOptionsQuery,
    options?: CollabRequestOptions,
  ): Promise<CollabOptionsPage> {
    const path = withQuery(`${COLLAB_API_BASE}/audit/options`, buildAuditOptionsParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(raw, CollabOptionsEnvelopeSchema, EMPTY_OPTIONS_PAGE, {
      endpoint: "GET /api/collab/v1/audit/options",
    });
  },

  async listContextOptions(
    query: CollabContextOptionsQuery,
    options?: CollabRequestOptions,
  ): Promise<CollabOptionsPage> {
    const path = withQuery(`${COLLAB_API_BASE}/context/options`, buildContextOptionsParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(raw, CollabOptionsEnvelopeSchema, EMPTY_OPTIONS_PAGE, {
      endpoint: "GET /api/collab/v1/context/options",
    });
  },

  async getContext(query: CollabContextQuery = {}, options?: CollabRequestOptions): Promise<CollabContextPack> {
    const path = withQuery(`${COLLAB_API_BASE}/context`, buildContextParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(unwrapSingleRaw(raw), CollabContextPackSchema, EMPTY_CONTEXT_PACK, {
      endpoint: "GET /api/collab/v1/context",
    });
  },
};
