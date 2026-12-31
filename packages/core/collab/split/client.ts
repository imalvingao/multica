/**
 * split.v1 HTTP client (ARC-MUL-372 §3.3). Every call goes through the app's
 * ApiClient (auth, tenant/workspace headers, 401 recovery, CSRF). Writes
 * carry an Idempotency-Key and batch/template mutations carry a quoted
 * If-Match revision.
 */
import type { ApiClient } from "../../api/client";
import { COLLAB_API_BASE, collabQuery, createIdempotencyKey } from "../t08/api";
import { SplitError, toSplitError } from "./errors";
import {
  parseSplitBatch,
  parseSplitCallDetail,
  parseSplitCallList,
  parseSplitOptions,
  parseSplitPolicy,
  parseSplitRetryEvent,
  parseSplitTrace,
  wireSplitStepsForExecutor,
  type SplitBatch,
  type SplitBindingInput,
  type SplitCallDetail,
  type SplitCallList,
  type SplitExecutor,
  type SplitNode,
  type SplitOptions,
  type SplitPolicyConfig,
  type SplitPolicyRecord,
  type SplitRetryEventResult,
  type SplitScopeQuery,
  type SplitSourceKind,
  type SplitStep,
  type SplitTrace,
} from "./schema";

export type SplitHttpClient = Pick<ApiClient, "request">;

export interface SplitOptionsParams {
  sourceKind: SplitSourceKind;
  sourceId: string;
  existingPrimaryId?: string;
  scope?: SplitScopeQuery | null;
}

export interface SplitCreateBatchInput {
  source: { kind: SplitSourceKind; id: string; rev: number };
  snapshot_hash: string;
  steps: SplitStep[];
  include_children: boolean;
  existing_primary_id?: string;
  executor?: SplitExecutor;
  generation?: number;
}

export interface SplitCreateBatchOptions {
  scope?: SplitScopeQuery | null;
  idempotencyKey?: string;
}

export interface SplitBatchWriteOptions {
  rev?: number | null;
  scope?: SplitScopeQuery | null;
  idempotencyKey?: string;
}

export interface SplitUpdateTreeInput {
  nodes: SplitNode[];
  steps: SplitStep[];
  include_children: boolean;
  executor?: SplitExecutor;
}

export interface SplitGenerateInput {
  step: SplitNode["kind"];
  retry_of?: number;
  binding?: SplitBindingInput;
}

export interface SplitConfirmInput {
  tree_hash: string;
  snapshot_hash: string;
}

export interface SplitTraceParams {
  kind: string;
  id: string;
  cursor?: string | null;
  limit?: number | null;
  scope?: SplitScopeQuery | null;
}

export interface SplitClient {
  getOptions(params: SplitOptionsParams): Promise<SplitOptions>;
  createBatch(input: SplitCreateBatchInput, options?: SplitCreateBatchOptions): Promise<SplitBatch>;
  getBatch(id: string, options?: { scope?: SplitScopeQuery | null }): Promise<SplitBatch>;
  updateTree(id: string, input: SplitUpdateTreeInput, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  generate(id: string, input: SplitGenerateInput, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  cancel(id: string, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  confirm(id: string, input: SplitConfirmInput, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  getTrace(params: SplitTraceParams): Promise<SplitTrace>;
  listBatchCalls(
    batchId: string,
    options?: { scope?: SplitScopeQuery | null },
  ): Promise<SplitCallList>;
  getBatchCall(
    batchId: string,
    callRef: string,
    options?: { scope?: SplitScopeQuery | null },
  ): Promise<SplitCallDetail>;
  getPolicy(templateId: string): Promise<SplitPolicyRecord>;
  putPolicy(
    templateId: string,
    config: SplitPolicyConfig,
    options?: { rev?: number | null; idempotencyKey?: string },
  ): Promise<SplitPolicyRecord>;
  retryEvent(eventId: string, options?: { idempotencyKey?: string }): Promise<SplitRetryEventResult>;
}

function jsonInit(method: string, body: unknown, headers: Record<string, string>): RequestInit {
  return {
    method,
    headers: { "Content-Type": "application/json", ...headers },
    body: JSON.stringify(body),
  };
}

function scopeQuery(scope?: SplitScopeQuery | null): Record<string, string | number | undefined> {
  if (!scope) return {};
  return {
    scope_kind: scope.scope_kind ?? undefined,
    tenant_id: scope.tenant_id ?? undefined,
    workspace_id: scope.workspace_id ?? undefined,
    project_id: scope.project_id ?? undefined,
  };
}

function writeHeaders(
  options: SplitBatchWriteOptions = {},
  extra: Record<string, string> = {},
): Record<string, string> {
  return {
    "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
    ...(options.rev !== undefined && options.rev !== null
      ? { "If-Match": `"${options.rev}"` }
      : {}),
    ...extra,
  };
}

function withQuery(path: string, params?: Record<string, string | number | undefined>): string {
  const search = collabQuery(params ?? {});
  return `${path}${search}`;
}

function wireCreateBatchBody(input: SplitCreateBatchInput): Record<string, unknown> {
  const body: Record<string, unknown> = {
    source: input.source,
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

function wireGenerateBody(input: SplitGenerateInput): Record<string, unknown> {
  const body: Record<string, unknown> = { step: input.step };
  if (input.retry_of !== undefined) body.retry_of = input.retry_of;
  if (input.binding) {
    body.binding = {
      profile_id: input.binding.profile_id,
      agent_id: input.binding.agent_id,
      generation: input.binding.generation,
    };
  }
  return body;
}

function normalizeError(err: unknown): never {
  if (err instanceof SplitError) throw err;
  throw new SplitError(toSplitError(err));
}

export function createSplitClient(http: SplitHttpClient): SplitClient {
  const base = `${COLLAB_API_BASE}/split`;

  async function requestJson<T>(
    url: string,
    init: RequestInit | undefined,
    parse: (raw: unknown, endpoint: string) => T,
    endpoint: string,
  ): Promise<T> {
    try {
      const raw = await http.request(url, init);
      return parse(raw, endpoint);
    } catch (err) {
      normalizeError(err);
    }
  }

  return {
    async getOptions(params: SplitOptionsParams): Promise<SplitOptions> {
      const query = withQuery(`${base}/options`, {
        ...scopeQuery(params.scope),
        kind: params.sourceKind,
        id: params.sourceId,
        ...(params.existingPrimaryId
          ? { existing_primary_id: params.existingPrimaryId }
          : {}),
      });
      return requestJson(query, undefined, parseSplitOptions, "GET /split/options");
    },

    async createBatch(
      input: SplitCreateBatchInput,
      options: SplitCreateBatchOptions = {},
    ): Promise<SplitBatch> {
      const query = withQuery(`${base}/batches`, scopeQuery(options.scope));
      return requestJson(
        query,
        jsonInit(
          "POST",
          wireCreateBatchBody(input),
          writeHeaders({ idempotencyKey: options.idempotencyKey }),
        ),
        parseSplitBatch,
        "POST /split/batches",
      );
    },

    async getBatch(
      id: string,
      options: { scope?: SplitScopeQuery | null } = {},
    ): Promise<SplitBatch> {
      const query = withQuery(`${base}/batches/${encodeURIComponent(id)}`, scopeQuery(options.scope));
      return requestJson(query, undefined, parseSplitBatch, "GET /split/batches/{id}");
    },

    async updateTree(
      id: string,
      input: SplitUpdateTreeInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = withQuery(
        `${base}/batches/${encodeURIComponent(id)}/tree`,
        scopeQuery(options.scope),
      );
      return requestJson(
        query,
        jsonInit(
          "PUT",
          {
            nodes: input.nodes,
            steps: wireSplitStepsForExecutor(input.steps, input.executor),
            include_children: input.include_children,
          },
          writeHeaders(options),
        ),
        parseSplitBatch,
        "PUT /split/batches/{id}/tree",
      );
    },

    async generate(
      id: string,
      input: SplitGenerateInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = withQuery(
        `${base}/batches/${encodeURIComponent(id)}/generate`,
        scopeQuery(options.scope),
      );
      return requestJson(
        query,
        jsonInit("POST", wireGenerateBody(input), writeHeaders(options)),
        parseSplitBatch,
        "POST /split/batches/{id}/generate",
      );
    },

    async cancel(
      id: string,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = withQuery(
        `${base}/batches/${encodeURIComponent(id)}/cancel`,
        scopeQuery(options.scope),
      );
      return requestJson(
        query,
        jsonInit("POST", {}, writeHeaders(options)),
        parseSplitBatch,
        "POST /split/batches/{id}/cancel",
      );
    },

    async confirm(
      id: string,
      input: SplitConfirmInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = withQuery(
        `${base}/batches/${encodeURIComponent(id)}/confirm`,
        scopeQuery(options.scope),
      );
      return requestJson(
        query,
        jsonInit("POST", input, writeHeaders(options)),
        parseSplitBatch,
        "POST /split/batches/{id}/confirm",
      );
    },

    async getTrace(params: SplitTraceParams): Promise<SplitTrace> {
      const query = withQuery(`${base}/trace`, {
        ...scopeQuery(params.scope),
        kind: params.kind,
        id: params.id,
        cursor: params.cursor ?? undefined,
        limit: params.limit ?? undefined,
      });
      return requestJson(query, undefined, parseSplitTrace, "GET /split/trace");
    },

    async listBatchCalls(
      batchId: string,
      options: { scope?: SplitScopeQuery | null } = {},
    ): Promise<SplitCallList> {
      const query = withQuery(
        `${base}/batches/${encodeURIComponent(batchId)}/calls`,
        scopeQuery(options.scope),
      );
      return requestJson(query, undefined, parseSplitCallList, "GET /split/batches/{id}/calls");
    },

    async getBatchCall(
      batchId: string,
      callRef: string,
      options: { scope?: SplitScopeQuery | null } = {},
    ): Promise<SplitCallDetail> {
      const query = withQuery(
        `${base}/batches/${encodeURIComponent(batchId)}/calls/${encodeURIComponent(callRef)}`,
        scopeQuery(options.scope),
      );
      return requestJson(
        query,
        undefined,
        parseSplitCallDetail,
        "GET /split/batches/{id}/calls/{callRef}",
      );
    },

    async getPolicy(templateId: string): Promise<SplitPolicyRecord> {
      return requestJson(
        `${COLLAB_API_BASE}/templates/${encodeURIComponent(templateId)}/split-policy`,
        undefined,
        parseSplitPolicy,
        "GET /templates/{id}/split-policy",
      );
    },

    async putPolicy(
      templateId: string,
      config: SplitPolicyConfig,
      options: { rev?: number | null; idempotencyKey?: string } = {},
    ): Promise<SplitPolicyRecord> {
      return requestJson(
        `${COLLAB_API_BASE}/templates/${encodeURIComponent(templateId)}/split-policy`,
        jsonInit("PUT", { config }, writeHeaders({ rev: options.rev, idempotencyKey: options.idempotencyKey })),
        parseSplitPolicy,
        "PUT /templates/{id}/split-policy",
      );
    },

    async retryEvent(
      eventId: string,
      options: { idempotencyKey?: string } = {},
    ): Promise<SplitRetryEventResult> {
      return requestJson(
        `${base}/events/${encodeURIComponent(eventId)}/retry`,
        jsonInit("POST", {}, {
          "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        }),
        parseSplitRetryEvent,
        "POST /split/events/{id}/retry",
      );
    },
  };
}

