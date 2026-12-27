import { api } from "../api";
import { parseWithFallback } from "../api/schema";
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

/** Event timeline query. Only contract-documented server filters are sent. */
export interface CollabEventQuery extends CollabListScope {
  entity?: string;
  since?: string;
  cursor?: string;
  limit?: number;
  format?: "json" | "csv";
}

/** Audit log query. Filter names mirror the existing audit event endpoints. */
export interface CollabAuditQuery extends CollabListScope {
  category?: string;
  action?: string;
  actorType?: string;
  actorId?: string;
  targetType?: string;
  targetId?: string;
  result?: string;
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
}

export interface CollabContextQuery extends CollabListScope {
  taskId?: string;
  asOf?: string;
}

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
  appendOptional(params, "since", query.since);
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
  appendOptional(params, "actor_type", query.actorType);
  appendOptional(params, "actor_id", query.actorId);
  appendOptional(params, "target_type", query.targetType);
  appendOptional(params, "target_id", query.targetId);
  appendOptional(params, "result", query.result);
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
  exportEventsCsv(query: CollabEventQuery = {}, options?: CollabRequestOptions): Promise<Blob> {
    const path = withQuery(`${COLLAB_API_BASE}/events`, buildEventsParams({ ...query, format: "csv" }));
    return api.fetchBlob(path, options?.signal ? { signal: options.signal } : undefined);
  },

  async listAudit(query: CollabAuditQuery = {}, options?: CollabRequestOptions): Promise<CollabAuditList> {
    const path = withQuery(`${COLLAB_API_BASE}/audit`, buildAuditParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(normalizeListRaw(raw), CollabAuditListSchema, EMPTY_AUDIT_LIST, {
      endpoint: "GET /api/collab/v1/audit",
    });
  },

  /** Authorized audit CSV export (`GET /audit/export`, `audit.export`). */
  exportAuditCsv(query: CollabAuditQuery = {}, options?: CollabRequestOptions): Promise<Blob> {
    const path = withQuery(`${COLLAB_API_BASE}/audit/export`, buildAuditParams(query));
    return api.fetchBlob(path, options?.signal ? { signal: options.signal } : undefined);
  },

  async getContext(query: CollabContextQuery = {}, options?: CollabRequestOptions): Promise<CollabContextPack> {
    const path = withQuery(`${COLLAB_API_BASE}/context`, buildContextParams(query));
    const raw = await api.request(path, options?.signal ? { signal: options.signal } : undefined);
    return parseWithFallback(unwrapSingleRaw(raw), CollabContextPackSchema, EMPTY_CONTEXT_PACK, {
      endpoint: "GET /api/collab/v1/context",
    });
  },
};
