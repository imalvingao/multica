import type { ZodType } from "zod";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  CollabTemplateEnvelopeSchema,
  CollabTemplateListSchema,
  emptyTemplateConfig,
  emptyTemplateRecord,
  makeCollabScope,
  type CollabTemplateConfig,
  type CollabTemplateList,
  type CollabTemplateListParams,
  type CollabTemplateRecord,
} from "./schema";

export const COLLAB_API_BASE = "/api/collab/v1";

export interface CollabWriteOptions {
  idempotencyKey?: string;
}

export interface CollabUpdateOptions extends CollabWriteOptions {
  /** Current revision; sent as `If-Match` per contract §3.2. */
  rev: number;
}

export interface CollabTemplateApi {
  listTemplates(params: CollabTemplateListParams, signal?: AbortSignal): Promise<CollabTemplateList>;
  getTemplate(id: string): Promise<CollabTemplateRecord>;
  createTemplate(
    config: CollabTemplateConfig,
    options?: CollabWriteOptions,
  ): Promise<CollabTemplateRecord>;
  updateTemplate(
    id: string,
    config: CollabTemplateConfig,
    options: CollabUpdateOptions,
  ): Promise<CollabTemplateRecord>;
  archiveTemplate(
    id: string,
    options: CollabUpdateOptions,
  ): Promise<CollabTemplateRecord | null>;
}

function withQuery(path: string, params?: object): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params) as [string, string | number | undefined | null][]) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

function jsonBody(body: unknown): RequestInit {
  return { body: JSON.stringify(body) };
}

function parseWrite<T>(raw: unknown, schema: ZodType<T>, endpoint: string): T {
  try {
    return schema.parse(raw);
  } catch (err) {
    throw new Error(
      `Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
}

function parseRead<T>(raw: unknown, schema: ZodType<T>, fallback: T, endpoint: string): T {
  return parseWithFallback<T>(raw, schema, fallback, { endpoint });
}

export function createIdempotencyKey(): string {
  const cryptoApi = globalThis.crypto as { randomUUID?: () => string } | undefined;
  if (cryptoApi?.randomUUID) return cryptoApi.randomUUID();
  return `collab-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function templatePath(id: string): string {
  return `${COLLAB_API_BASE}/templates/${encodeURIComponent(id)}`;
}

function templatePayload(config: CollabTemplateConfig): Record<string, unknown> {
  return {
    scope: config.scope,
    type: config.type,
    fields: config.fields,
    states: config.states,
    edges: config.edges,
    gates: config.gates,
    acceptances: config.acceptances,
  };
}

function mergeAllowedActions(
  record: CollabTemplateRecord,
  envelopeActions: string[],
): CollabTemplateRecord {
  return {
    ...record,
    allowed_actions: envelopeActions.length > 0 ? envelopeActions : record.allowed_actions,
  };
}

function normalizeRecordScope(
  record: CollabTemplateRecord,
  fallback: CollabTemplateConfig["scope"],
): CollabTemplateRecord {
  return record.scope.tenant_id ? record : { ...record, scope: fallback };
}

export const collabTemplateApi: CollabTemplateApi = {
  async listTemplates(params, signal) {
    const query = withQuery(`${COLLAB_API_BASE}/templates`, {
      scope_kind: params.scope.kind,
      tenant_id: params.scope.tenant_id,
      workspace_id: params.scope.workspace_id,
      project_id: params.scope.project_id,
      type: params.type,
      limit: params.limit,
      cursor: params.cursor,
    });
    const raw = await api.request(query, signal ? { method: "GET", signal } : { method: "GET" });
    const parsed = parseRead(
      raw,
      CollabTemplateListSchema,
      { items: [], next_cursor: null, trace_id: "" },
      "GET /api/collab/v1/templates",
    );
    return {
      ...parsed,
      items: parsed.items.map((item) => normalizeRecordScope(item, params.scope)),
    };
  },

  async getTemplate(id) {
    const raw = await api.request(templatePath(id), { method: "GET" });
    const fallback = emptyTemplateRecord(
      id,
      emptyTemplateConfig(makeCollabScope("tenant", "")),
    );
    const envelope = parseRead(
      raw,
      CollabTemplateEnvelopeSchema,
      { data: fallback, allowed_actions: [], trace_id: "" },
      "GET /api/collab/v1/templates/{id}",
    );
    return mergeAllowedActions(envelope.data, envelope.allowed_actions);
  },

  async createTemplate(config, options) {
    const endpoint = "POST /api/collab/v1/templates";
    const raw = await api.request(`${COLLAB_API_BASE}/templates`, {
      method: "POST",
      headers: { "Idempotency-Key": options?.idempotencyKey ?? createIdempotencyKey() },
      ...jsonBody(templatePayload(config)),
    });
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return normalizeRecordScope(
      mergeAllowedActions(envelope.data, envelope.allowed_actions),
      config.scope,
    );
  },

  async updateTemplate(id, config, options) {
    const endpoint = `PATCH /api/collab/v1/templates/${id}`;
    const raw = await api.request(templatePath(id), {
      method: "PATCH",
      headers: {
        "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        "If-Match": String(options.rev),
      },
      ...jsonBody(templatePayload(config)),
    });
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return normalizeRecordScope(
      mergeAllowedActions(envelope.data, envelope.allowed_actions),
      config.scope,
    );
  },

  async archiveTemplate(id, options) {
    const endpoint = `DELETE /api/collab/v1/templates/${id}`;
    const raw = await api.request(templatePath(id), {
      method: "DELETE",
      headers: {
        "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        "If-Match": String(options.rev),
      },
    });
    if (raw === undefined || raw === null || raw === "") return null;
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return mergeAllowedActions(envelope.data, envelope.allowed_actions);
  },
};
