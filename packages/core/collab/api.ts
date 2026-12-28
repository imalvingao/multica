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
  type CollabScope,
} from "./schema";

export const COLLAB_API_BASE = "/api/collab/v1";

export interface CollabWriteOptions {
  idempotencyKey?: string;
}

export interface CollabUpdateOptions extends CollabWriteOptions {
  /** Current revision; sent as `If-Match` per contract §1/§4. */
  rev: number;
}

export interface CollabTemplateApi {
  listTemplates(params: CollabTemplateListParams, signal?: AbortSignal): Promise<CollabTemplateList>;
  getTemplate(id: string): Promise<CollabTemplateRecord>;
  createTemplate(
    config: CollabTemplateConfig,
    options?: CollabWriteOptions,
  ): Promise<CollabTemplateRecord>;
  /**
   * `POST /templates/default`: idempotently create and activate the default
   * S1–S5 requirement workflow template in the exact requested scope.
   */
  createDefaultTemplate(
    scope: CollabScope,
    options?: CollabWriteOptions,
  ): Promise<CollabTemplateRecord>;
  updateTemplate(
    id: string,
    config: CollabTemplateConfig,
    options: CollabUpdateOptions,
  ): Promise<CollabTemplateRecord>;
  /** `POST /templates/{id}/activate`: draft → active. */
  activateTemplate(
    id: string,
    options: CollabUpdateOptions,
  ): Promise<CollabTemplateRecord>;
  /** `DELETE /templates/{id}`: archives a draft version. */
  archiveTemplate(
    id: string,
    options: CollabUpdateOptions,
  ): Promise<CollabTemplateRecord | null>;
  /** `POST /templates/{id}/archive`: deactivates an active version (active → archived). */
  archiveActiveTemplate(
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

function encodeScope(scope: CollabScope): Record<string, string> {
  const out: Record<string, string> = {
    kind: scope.kind,
    tenant_id: scope.tenant_id,
  };
  if (scope.kind !== "tenant" && scope.workspace_id) out.workspace_id = scope.workspace_id;
  if (scope.kind === "project" && scope.project_id) out.project_id = scope.project_id;
  return out;
}

function serializeConfig(config: CollabTemplateConfig) {
  return {
    name: config.name,
    fields: config.fields.map((field) => {
      const out: Record<string, unknown> = {
        key: field.key,
        label: field.label,
        type: field.type,
        required: field.required,
      };
      if (field.default !== undefined && field.default !== null) out.default = field.default;
      if (field.options.length > 0) out.options = field.options;
      return out;
    }),
    states: config.states.map((state) => ({
      code: state.code,
      name: state.name,
      initial: state.initial,
      terminal: state.terminal,
      baseline_confirmed: state.baseline_confirmed,
      editable_fields: state.editable_fields,
      visible_fields: state.visible_fields,
    })),
    edges: config.edges.map((edge) => {
      const out: Record<string, unknown> = {
        from: edge.from,
        to: edge.to,
        required_fields: edge.required_fields,
        defaults: edge.defaults,
        editable_fields: edge.editable_fields,
        comment_required: edge.comment_required,
        handover_required: edge.handover_required,
      };
      if (edge.label.trim()) out.label = edge.label;
      if (edge.handover_required && edge.receiver_scope) {
        const receiver: Record<string, unknown> = { kinds: edge.receiver_scope.kinds };
        if (edge.receiver_scope.roles.length > 0) receiver.roles = edge.receiver_scope.roles;
        if (edge.receiver_scope.user_ids.length > 0) receiver.user_ids = edge.receiver_scope.user_ids;
        out.receiver_scope = receiver;
      }
      return out;
    }),
    gates: config.gates.map((gate) => ({
      stage: gate.stage,
      name: gate.name,
      enabled: gate.enabled,
      roles: gate.roles,
      countersign_mode: gate.countersign_mode,
      evidence_required: gate.evidence_required,
      allow_exempt: gate.allow_exempt,
      separation_of_duties: gate.separation_of_duties,
      handover_required: gate.handover_required,
      return_to: gate.return_to,
    })),
    acceptances: config.acceptances.map((acceptance) => ({
      key: acceptance.key,
      name: acceptance.name,
      kind: acceptance.kind,
      roles: acceptance.roles,
      assignees: acceptance.assignees,
      criteria: acceptance.criteria,
      evidence_required: acceptance.evidence_required,
      return_to: acceptance.return_to,
    })),
  };
}

function templateCreatePayload(config: CollabTemplateConfig): Record<string, unknown> {
  return {
    scope: encodeScope(config.scope),
    type: config.type,
    ...serializeConfig(config),
  };
}

/** PATCH accepts only mutable sections; scope and type are immutable. */
function templateUpdatePayload(config: CollabTemplateConfig): Record<string, unknown> {
  return serializeConfig(config);
}

function mergeAllowedActions(
  record: CollabTemplateRecord,
  envelopeActions: string[],
): CollabTemplateRecord {
  return {
    ...record,
    allowed_actions: envelopeActions,
  };
}

function normalizeRecordScope(
  record: CollabTemplateRecord,
  fallback: CollabScope,
): CollabTemplateRecord {
  return record.scope.tenant_id ? record : { ...record, scope: fallback };
}

export const collabTemplateApi: CollabTemplateApi = {
  async listTemplates(params, signal) {
    const query = withQuery(`${COLLAB_API_BASE}/templates`, {
      scope_kind: params.scope.kind,
      tenant_id: params.scope.tenant_id,
      workspace_id: params.scope.kind === "tenant" ? undefined : params.scope.workspace_id,
      project_id: params.scope.kind === "project" ? params.scope.project_id : undefined,
      view: params.view,
      type: params.type,
      state: params.state,
      limit: params.limit,
      cursor: params.cursor,
    });
    const raw = await api.request(query, signal ? { method: "GET", signal } : { method: "GET" });
    const parsed = parseRead(
      raw,
      CollabTemplateListSchema,
      { items: [], next_cursor: "", trace_id: "" },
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
      ...jsonBody(templateCreatePayload(config)),
    });
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return normalizeRecordScope(
      mergeAllowedActions(envelope.data, envelope.allowed_actions),
      config.scope,
    );
  },

  async createDefaultTemplate(scope, options) {
    const endpoint = "POST /api/collab/v1/templates/default";
    const raw = await api.request(`${COLLAB_API_BASE}/templates/default`, {
      method: "POST",
      headers: { "Idempotency-Key": options?.idempotencyKey ?? createIdempotencyKey() },
      ...jsonBody({ scope: encodeScope(scope) }),
    });
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return normalizeRecordScope(
      mergeAllowedActions(envelope.data, envelope.allowed_actions),
      scope,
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
      ...jsonBody(templateUpdatePayload(config)),
    });
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return normalizeRecordScope(
      mergeAllowedActions(envelope.data, envelope.allowed_actions),
      config.scope,
    );
  },

  async activateTemplate(id, options) {
    const endpoint = `POST /api/collab/v1/templates/${id}/activate`;
    const raw = await api.request(`${templatePath(id)}/activate`, {
      method: "POST",
      headers: {
        "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        "If-Match": String(options.rev),
      },
    });
    const envelope = parseWrite(raw, CollabTemplateEnvelopeSchema, endpoint);
    return mergeAllowedActions(envelope.data, envelope.allowed_actions);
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

  async archiveActiveTemplate(id, options) {
    const endpoint = `POST /api/collab/v1/templates/${id}/archive`;
    const raw = await api.request(`${templatePath(id)}/archive`, {
      method: "POST",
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
