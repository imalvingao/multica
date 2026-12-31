import type { ZodType } from "zod";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import {
  SplitBatchSchema,
  SplitCallDetailSchema,
  SplitCallListSchema,
  SplitOptionsSchema,
  SplitTraceSchema,
  emptySplitBatch,
  emptySplitCallDetail,
  emptySplitCallList,
  emptySplitOptions,
  emptySplitTrace,
  unwrapSplitEnvelope,
  wireSplitStepsForExecutor,
  type SplitBatch,
  type SplitBatchCreateInput,
  type SplitBindingInput,
  type SplitCallDetail,
  type SplitCallList,
  type SplitKind,
  type SplitNode,
  type SplitOptions,
  type SplitSourceKind,
  type SplitTraceKind,
  type SplitTrace,
  type SplitTreeInput,
} from "./schema";

/**
 * split.v1 client (ARC-MUL-372 §3.3). All requests go through the shared
 * `ApiClient` so auth, workspace scoping and the structured error envelope
 * stay identical across web and desktop.
 */

export const COLLAB_SPLIT_API_PREFIX = "/api/collab/v1/split";

export interface SplitRequestOptions {
  tenantId?: string | null;
  signal?: AbortSignal;
}

export interface SplitOptionsRequestOptions extends SplitRequestOptions {
  existingPrimaryId?: string | null;
  /** Explicit scope query carried on the options read (§3.3). */
  scope?: {
    scope_kind?: string;
    tenant_id?: string;
    workspace_id?: string;
    project_id?: string;
  } | null;
}

export interface SplitWriteOptions extends SplitRequestOptions {
  idempotencyKey?: string;
  /** Current batch rev; batch mutations (tree/generate/cancel/confirm) require If-Match. */
  ifMatch?: number | null;
}

let keyCounter = 0;

/** UUID Idempotency-Key (contract requires UUID for every split write). */
export function newSplitIdempotencyKey(): string {
  const cryptoObj = typeof globalThis !== "undefined" ? globalThis.crypto : undefined;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return cryptoObj.randomUUID();
  }
  keyCounter += 1;
  const hex = (n: number) => Math.floor(Math.random() * n).toString(16);
  // RFC 4122 v4 shape fallback for runtimes without crypto.randomUUID.
  return "xxxxxxxx-xxxx-4xxx-8xxx-xxxxxxxxxxxx".replace(/x/g, () => hex(16));
}

function readHeaders(tenantId: string | null | undefined): Record<string, string> | undefined {
  return tenantId ? { "X-Tenant-ID": tenantId } : undefined;
}

function writeHeaders(
  tenantId: string | null | undefined,
  options: { idempotencyKey?: string; ifMatch?: number | string } = {},
): Record<string, string> {
  const headers: Record<string, string> = {
    "Idempotency-Key": options.idempotencyKey ?? newSplitIdempotencyKey(),
  };
  if (options.ifMatch !== undefined && options.ifMatch !== null) {
    headers["If-Match"] = String(options.ifMatch);
  }
  if (tenantId) headers["X-Tenant-ID"] = tenantId;
  return headers;
}

function parseRead<T>(raw: unknown, schema: ZodType<T>, fallback: T, endpoint: string): T {
  return parseWithFallback<T>(unwrapSplitEnvelope(raw), schema, fallback, { endpoint });
}

function parseWrite<T>(raw: unknown, schema: ZodType<T>, endpoint: string): T {
  try {
    return schema.parse(unwrapSplitEnvelope(raw));
  } catch (err) {
    throw new Error(
      `Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
}

function withQuery(path: string, params?: Record<string, string | number | undefined>): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

export function quotedRev(rev: number | null | undefined): string | undefined {
  if (rev === undefined || rev === null) return undefined;
  return `"${rev}"`;
}

/** Strip client-only markers and clone mutable arrays/objects before sending. */
export function wireSplitNode(node: SplitNode): Record<string, unknown> {
  const fields = node.fields;
  return {
    local_id: node.local_id,
    parent_local_id: node.parent_local_id ?? null,
    kind: node.kind,
    reason: node.reason ?? "",
    fields: {
      title: fields.title,
      description: fields.description,
      criteria: [...fields.criteria],
      type: fields.type ?? null,
      priority: fields.priority ?? null,
      owner: fields.owner ? { type: fields.owner.type, id: fields.owner.id } : null,
      followers: [...fields.followers],
      solution_refs: [...fields.solution_refs],
      custom: { ...fields.custom },
      comment: fields.comment ?? null,
    },
  };
}

function wireTreeBody(input: SplitTreeInput): Record<string, unknown> {
  return {
    nodes: input.nodes.map(wireSplitNode),
    steps: wireSplitStepsForExecutor(input.steps, input.executor),
    include_children: input.include_children,
  };
}

function wireCreateBody(input: SplitBatchCreateInput): Record<string, unknown> {
  const body: Record<string, unknown> = {
    source: { kind: input.source.kind, id: input.source.id, rev: input.source.rev },
    snapshot_hash: input.snapshot_hash,
    steps: wireSplitStepsForExecutor(input.steps, input.executor),
    include_children: input.include_children,
  };
  if (input.existing_primary_id) body.existing_primary_id = input.existing_primary_id;
  if (input.executor === "external") {
    body.executor = "external";
    if (input.generation !== undefined) body.generation = input.generation;
  }
  return body;
}

function batchPath(id: string, suffix = ""): string {
  return `${COLLAB_SPLIT_API_PREFIX}/batches/${encodeURIComponent(id)}${suffix}`;
}

export const collabSplitApi = {
  async getOptions(
    kind: SplitSourceKind,
    id: string,
    options?: SplitOptionsRequestOptions,
  ): Promise<SplitOptions> {
    const raw = await api.request(
      withQuery(`${COLLAB_SPLIT_API_PREFIX}/options`, {
        kind,
        id,
        existing_primary_id: options?.existingPrimaryId ?? undefined,
        scope_kind: options?.scope?.scope_kind,
        tenant_id: options?.scope?.tenant_id ?? options?.tenantId ?? undefined,
        workspace_id: options?.scope?.workspace_id,
        project_id: options?.scope?.project_id,
      }),
      { signal: options?.signal, headers: readHeaders(options?.tenantId) },
    );
    return parseRead(
      raw,
      SplitOptionsSchema,
      emptySplitOptions(),
      "GET /api/collab/v1/split/options",
    );
  },

  async createBatch(
    input: SplitBatchCreateInput,
    options?: SplitWriteOptions,
  ): Promise<SplitBatch> {
    const raw = await api.request(`${COLLAB_SPLIT_API_PREFIX}/batches`, {
      method: "POST",
      headers: writeHeaders(options?.tenantId, { idempotencyKey: options?.idempotencyKey }),
      body: JSON.stringify(wireCreateBody(input)),
      signal: options?.signal,
    });
    return parseWrite(raw, SplitBatchSchema, "POST /api/collab/v1/split/batches");
  },

  async getBatch(id: string, options?: SplitRequestOptions): Promise<SplitBatch> {
    const raw = await api.request(batchPath(id), {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId),
    });
    return parseRead(
      raw,
      SplitBatchSchema,
      emptySplitBatch(id),
      "GET /api/collab/v1/split/batches/{b}",
    );
  },

  async putTree(
    id: string,
    input: SplitTreeInput,
    options: SplitWriteOptions & { rev: number },
  ): Promise<SplitBatch> {
    const raw = await api.request(batchPath(id, "/tree"), {
      method: "PUT",
      headers: writeHeaders(options.tenantId, {
        idempotencyKey: options.idempotencyKey,
        ifMatch: quotedRev(options.rev),
      }),
      body: JSON.stringify(wireTreeBody(input)),
      signal: options.signal,
    });
    return parseWrite(raw, SplitBatchSchema, "PUT /api/collab/v1/split/batches/{b}/tree");
  },

  async generate(
    id: string,
    input: { step: SplitKind; retry_of?: number; binding?: SplitBindingInput },
    options?: SplitWriteOptions,
  ): Promise<SplitBatch> {
    const body: Record<string, unknown> = { step: input.step };
    if (input.retry_of !== undefined) body.retry_of = input.retry_of;
    if (input.binding) {
      body.binding = {
        profile_id: input.binding.profile_id,
        agent_id: input.binding.agent_id,
        generation: input.binding.generation,
      };
    }
    const raw = await api.request(batchPath(id, "/generate"), {
      method: "POST",
      headers: writeHeaders(options?.tenantId, {
        idempotencyKey: options?.idempotencyKey,
        ifMatch: quotedRev(options?.ifMatch),
      }),
      body: JSON.stringify(body),
      signal: options?.signal,
    });
    return parseWrite(raw, SplitBatchSchema, "POST /api/collab/v1/split/batches/{b}/generate");
  },

  async cancel(id: string, options?: SplitWriteOptions): Promise<SplitBatch> {
    const raw = await api.request(batchPath(id, "/cancel"), {
      method: "POST",
      headers: writeHeaders(options?.tenantId, {
        idempotencyKey: options?.idempotencyKey,
        ifMatch: quotedRev(options?.ifMatch),
      }),
      body: JSON.stringify({}),
      signal: options?.signal,
    });
    return parseWrite(raw, SplitBatchSchema, "POST /api/collab/v1/split/batches/{b}/cancel");
  },

  async confirm(
    id: string,
    input: { tree_hash: string; snapshot_hash: string },
    options?: SplitWriteOptions,
  ): Promise<SplitBatch> {
    const raw = await api.request(batchPath(id, "/confirm"), {
      method: "POST",
      headers: writeHeaders(options?.tenantId, {
        idempotencyKey: options?.idempotencyKey,
        ifMatch: quotedRev(options?.ifMatch),
      }),
      body: JSON.stringify({ tree_hash: input.tree_hash, snapshot_hash: input.snapshot_hash }),
      signal: options?.signal,
    });
    return parseWrite(raw, SplitBatchSchema, "POST /api/collab/v1/split/batches/{b}/confirm");
  },

  async getTrace(
    params: { kind: SplitTraceKind; id: string; cursor?: string },
    options?: SplitRequestOptions,
  ): Promise<SplitTrace> {
    const raw = await api.request(
      withQuery(`${COLLAB_SPLIT_API_PREFIX}/trace`, {
        kind: params.kind,
        id: params.id,
        cursor: params.cursor,
      }),
      { signal: options?.signal, headers: readHeaders(options?.tenantId) },
    );
    return parseRead(
      raw,
      SplitTraceSchema,
      emptySplitTrace(),
      "GET /api/collab/v1/split/trace",
    );
  },

  /** In-batch call details for every attempt (D7.1; no content or credentials). */
  async listBatchCalls(
    batchId: string,
    options?: SplitRequestOptions,
  ): Promise<SplitCallList> {
    const raw = await api.request(batchPath(batchId, "/calls"), {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId),
    });
    return parseRead(
      raw,
      SplitCallListSchema,
      emptySplitCallList(),
      "GET /api/collab/v1/split/batches/{b}/calls",
    );
  },

  /** One call detail addressed by external call_id or attempt_id. */
  async getBatchCall(
    batchId: string,
    callRef: string,
    options?: SplitRequestOptions,
  ): Promise<SplitCallDetail> {
    const raw = await api.request(
      batchPath(batchId, `/calls/${encodeURIComponent(callRef)}`),
      { signal: options?.signal, headers: readHeaders(options?.tenantId) },
    );
    return parseRead(
      raw,
      SplitCallDetailSchema,
      emptySplitCallDetail(),
      "GET /api/collab/v1/split/batches/{b}/calls/{callRef}",
    );
  },
};

export type CollabSplitApi = typeof collabSplitApi;
