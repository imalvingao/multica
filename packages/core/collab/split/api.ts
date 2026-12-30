/**
 * HTTP client for the split-flow endpoints under `/api/collab/v1/split`.
 *
 * Every call goes through the app's ApiClient (auth, tenant/workspace
 * headers, 401 recovery, CSRF). Writes carry an Idempotency-Key and
 * batch/template mutations carry a quoted If-Match revision.
 */
import { ApiError } from "../../api/errors";
import type { ApiClient } from "../../api/client";
import {
  parseSplitBatch,
  parseSplitOptions,
  parseSplitPolicy,
  parseSplitRetryEvent,
  parseSplitTrace,
} from "./schema";
import {
  createIdempotencyKey,
  collabQuery,
  COLLAB_API_BASE,
} from "../t08/api";
import type {
  SplitBatch,
  SplitBatchWriteOptions,
  SplitClient,
  SplitConfirmInput,
  SplitCreateBatchInput,
  SplitCreateBatchOptions,
  SplitErrorInfo,
  SplitGenerateInput,
  SplitOptions,
  SplitOptionsParams,
  SplitPolicyConfig,
  SplitPolicyRecord,
  SplitRetryEventResult,
  SplitScopeQuery,
  SplitTrace,
  SplitTraceParams,
  SplitUpdateTreeInput,
} from "./types";

export type SplitHttpClient = Pick<ApiClient, "request">;

export class SplitError extends Error {
  readonly info: SplitErrorInfo;
  constructor(info: SplitErrorInfo) {
    super(info.message);
    this.name = "SplitError";
    this.info = info;
  }
}

const RETRYABLE_CODES = new Set([
  "AGENT_TIMEOUT",
  "AGENT_FAILED",
  "AGENT_INVALID_OUTPUT",
  "RATE_LIMITED",
  "PORT_UNAVAILABLE",
]);

/** Map any thrown value to the split-flow error shape. */
export function toSplitError(err: unknown): SplitErrorInfo {
  if (err instanceof SplitError) return err.info;
  if (err instanceof ApiError) {
    const body =
      err.body && typeof err.body === "object"
        ? (err.body as Record<string, unknown>)
        : {};
    const code =
      typeof body.code === "string" && body.code
        ? body.code
        : `HTTP_${err.status}`;
    const message =
      typeof body.message === "string" && body.message
        ? body.message
        : err.message;
    const field = typeof body.field === "string" && body.field ? body.field : undefined;
    const traceId =
      typeof body.trace_id === "string" && body.trace_id ? body.trace_id : undefined;
    const existingId =
      typeof body.existing_id === "string" && body.existing_id
        ? body.existing_id
        : typeof body.existing_issue_id === "string" && body.existing_issue_id
          ? body.existing_issue_id
          : typeof body.issue_id === "string" && body.issue_id
            ? body.issue_id
            : undefined;
    const retryable =
      typeof body.retryable === "boolean"
        ? body.retryable
        : RETRYABLE_CODES.has(code) || err.status >= 500 || err.status === 429;
    return {
      code,
      message,
      ...(field ? { field } : {}),
      ...(traceId ? { traceId } : {}),
      ...(existingId ? { existingId } : {}),
      retryable,
      status: err.status,
    };
  }
  if (err instanceof Error) {
    return { code: "NETWORK", message: err.message, retryable: true, status: 0 };
  }
  return { code: "NETWORK", message: String(err), retryable: true, status: 0 };
}

function jsonInit(method: string, body: unknown, headers: Record<string, string>): RequestInit {
  return {
    method,
    headers: { "Content-Type": "application/json", ...headers },
    body: JSON.stringify(body),
  };
}

function normalizeError(err: unknown): never {
  const info = toSplitError(err);
  throw new SplitError(info);
}

function scopeQuery(scope?: SplitScopeQuery | null): Record<string, unknown> {
  if (!scope) return {};
  return {
    scope_kind: scope.scope_kind ?? undefined,
    tenant_id: scope.tenant_id ?? undefined,
    workspace_id: scope.workspace_id ?? undefined,
    project_id: scope.project_id ?? undefined,
  };
}

function quotedRev(rev?: number | null): Record<string, string> {
  if (rev === undefined || rev === null) return {};
  return { "If-Match": `"${rev}"` };
}

function writeHeaders(
  options: SplitBatchWriteOptions = {},
  extra: Record<string, string> = {},
): Record<string, string> {
  return {
    "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
    ...quotedRev(options.rev),
    ...extra,
  };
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
      const query = collabQuery({
        ...scopeQuery(params.scope),
        kind: params.sourceKind,
        id: params.sourceId,
        ...(params.existingPrimaryId
          ? { existing_primary_id: params.existingPrimaryId }
          : {}),
      });
      return requestJson(
        `${base}/options${query}`,
        undefined,
        parseSplitOptions,
        "GET /split/options",
      );
    },

    async createBatch(
      input: SplitCreateBatchInput,
      options: SplitCreateBatchOptions = {},
    ): Promise<SplitBatch> {
      const query = collabQuery(scopeQuery(options.scope));
      return requestJson(
        `${base}/batches${query}`,
        jsonInit(
          "POST",
          input,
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
      const query = collabQuery(scopeQuery(options.scope));
      return requestJson(
        `${base}/batches/${encodeURIComponent(id)}${query}`,
        undefined,
        parseSplitBatch,
        "GET /split/batches/{id}",
      );
    },

    async updateTree(
      id: string,
      input: SplitUpdateTreeInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = collabQuery(scopeQuery(options.scope));
      return requestJson(
        `${base}/batches/${encodeURIComponent(id)}/tree${query}`,
        jsonInit("PUT", input, writeHeaders(options)),
        parseSplitBatch,
        "PUT /split/batches/{id}/tree",
      );
    },

    async generate(
      id: string,
      input: SplitGenerateInput,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = collabQuery(scopeQuery(options.scope));
      return requestJson(
        `${base}/batches/${encodeURIComponent(id)}/generate${query}`,
        jsonInit("POST", input, writeHeaders(options)),
        parseSplitBatch,
        "POST /split/batches/{id}/generate",
      );
    },

    async cancel(
      id: string,
      options: SplitBatchWriteOptions = {},
    ): Promise<SplitBatch> {
      const query = collabQuery(scopeQuery(options.scope));
      return requestJson(
        `${base}/batches/${encodeURIComponent(id)}/cancel${query}`,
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
      const query = collabQuery(scopeQuery(options.scope));
      return requestJson(
        `${base}/batches/${encodeURIComponent(id)}/confirm${query}`,
        jsonInit("POST", input, writeHeaders(options)),
        parseSplitBatch,
        "POST /split/batches/{id}/confirm",
      );
    },

    async getTrace(params: SplitTraceParams): Promise<SplitTrace> {
      const query = collabQuery({
        ...scopeQuery(params.scope),
        kind: params.kind,
        id: params.id,
        cursor: params.cursor ?? undefined,
        limit: params.limit ?? undefined,
      });
      return requestJson(
        `${base}/trace${query}`,
        undefined,
        parseSplitTrace,
        "GET /split/trace",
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
        jsonInit(
          "PUT",
          { config },
          writeHeaders({ rev: options.rev, idempotencyKey: options.idempotencyKey }),
        ),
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
