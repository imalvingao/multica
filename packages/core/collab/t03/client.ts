import { api } from "../../api";
import { ApiError } from "../../api/errors";
import type {
  AcceptanceRef,
  BaselineSnapshot,
  ChangeDecision,
  ChangeDelta,
  ChangeImpactAssessment,
  CollabListParams,
  CollabScope,
  CollabWriteOptions,
  Proof,
  ReviewResultInput,
} from "./types";
import {
  BaselineConfirmResultSchema,
  BaselineSchema,
  ChangeDecideResultSchema,
  ChangeRequestSchema,
  CollabEnvelopeSchema,
  CollabErrorSchema,
  CollabEventSchema,
  CollabListEnvelopeSchema,
  RequirementSchema,
  ReviewRecordSchema,
  TemplateSchema,
} from "./schema";
import type { CollabErrorCode } from "./types";

export const COLLAB_BASE_PATH = "/api/collab/v1";

export interface CollabRequest {
  method: string;
  path: string;
  body?: unknown;
  headers?: Record<string, string>;
}

export interface CollabRawResponse {
  status: number;
  body: unknown;
}

export type CollabTransport = (request: CollabRequest) => Promise<CollabRawResponse>;

export class CollabApiError extends Error {
  readonly code: CollabErrorCode | string;
  readonly status: number;
  readonly field?: string;
  readonly traceId?: string;
  readonly retryable: boolean;
  readonly body?: unknown;

  constructor(input: {
    code: string;
    message: string;
    status: number;
    field?: string;
    traceId?: string;
    retryable: boolean;
    body?: unknown;
  }) {
    super(input.message || input.code);
    this.name = "CollabApiError";
    this.code = input.code;
    this.status = input.status;
    this.field = input.field;
    this.traceId = input.traceId;
    this.retryable = input.retryable;
    this.body = input.body;
  }
}

export function isCollabError(error: unknown, code?: string): error is CollabApiError {
  if (!(error instanceof CollabApiError)) return false;
  return code ? error.code === code : true;
}

function newIdempotencyKey(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  return `collab-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

function buildQuery(params: Record<string, string | number | undefined | null>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `?${query}` : "";
}

function scopeQuery(scope?: CollabScope): Record<string, string | undefined> {
  if (!scope) return {};
  return {
    scope_kind: scope.kind,
    tenant_id: scope.tenant_id,
    workspace_id: scope.workspace_id,
    project_id: scope.project_id,
  };
}

/**
 * Default transport over the shared ApiClient, which owns auth, CSRF, tenant
 * headers and 401 handling. Contract errors are returned as data so the
 * caller can surface the structured `{code, field, trace_id}` envelope.
 */
function defaultTransport(request: CollabRequest): Promise<CollabRawResponse> {
  return (async () => {
    try {
      const body = await api.request(`${COLLAB_BASE_PATH}${request.path}`, {
        method: request.method,
        headers: request.headers,
        ...(request.body !== undefined ? { body: JSON.stringify(request.body) } : {}),
      });
      return { status: 200, body };
    } catch (error) {
      if (error instanceof ApiError) {
        return { status: error.status, body: error.body ?? { message: error.message } };
      }
      throw error;
    }
  })();
}

export interface CreateBaselineInput {
  scope: CollabScope;
  requirement_id: string;
  snapshot: BaselineSnapshot;
  target: string;
  title?: string;
  proof?: Proof;
  acceptance_refs?: AcceptanceRef[];
}

export interface CreateChangeInput {
  scope: CollabScope;
  requirement_id?: string;
  from_id: string;
  reason: string;
  delta: ChangeDelta;
  impact: ChangeImpactAssessment;
  kind?: string;
}

export interface UpdateChangeInput {
  reason?: string;
  delta?: ChangeDelta;
  impact?: ChangeImpactAssessment;
  state?: string;
}

export interface CreateReviewInput {
  result: ReviewResultInput;
  opinion: string;
}

export interface TransitionInput {
  to: string;
  comment?: string;
}

export class CollabClient {
  constructor(private readonly transport: CollabTransport = defaultTransport) {}

  private async raw(
    method: string,
    path: string,
    options: {
      body?: unknown;
      query?: Record<string, string | number | undefined | null>;
      write?: boolean;
      idempotencyKey?: string;
      ifMatch?: number;
    } = {},
  ): Promise<{ data: unknown; allowed_actions: string[]; trace_id: string; status: number }> {
    const headers: Record<string, string> = {};
    if (options.write) {
      headers["Idempotency-Key"] = options.idempotencyKey ?? newIdempotencyKey();
    }
    if (options.ifMatch !== undefined) {
      headers["If-Match"] = String(options.ifMatch);
    }
    const fullPath = `${path}${buildQuery(options.query ?? {})}`;
    const response = await this.transport({
      method,
      path: fullPath,
      ...(options.body !== undefined ? { body: options.body } : {}),
      ...(Object.keys(headers).length > 0 ? { headers } : {}),
    });
    if (response.status >= 400) {
      const parsed = CollabErrorSchema.safeParse(response.body);
      const error = parsed.success
        ? parsed.data
        : { code: "INTERNAL", message: `Request failed (${response.status})`, retryable: false, field: undefined, trace_id: undefined };
      throw new CollabApiError({
        code: error.code,
        message: error.message,
        status: response.status,
        field: error.field,
        traceId: error.trace_id,
        retryable: error.retryable,
        body: response.body,
      });
    }
    const envelope = CollabEnvelopeSchema.parse(response.body);
    const traceId =
      envelope.trace_id ||
      (response.body && typeof response.body === "object"
        ? String((response.body as { trace_id?: unknown }).trace_id ?? "")
        : "");
    return {
      data: envelope.data,
      allowed_actions: envelope.allowed_actions,
      trace_id: traceId,
      status: response.status,
    };
  }

  private async request<T>(
    method: string,
    path: string,
    parse: (data: unknown) => T,
    options: Parameters<CollabClient["raw"]>[2] = {},
  ): Promise<{ data: T; allowed_actions: string[]; trace_id: string }> {
    const result = await this.raw(method, path, options);
    const parsed = parse(result.data);
    // The envelope is authoritative for action authorization. A resource-inline
    // list (including the empty array) must never override what the server
    // authorized for this request.
    const data =
      parsed && typeof parsed === "object" && !Array.isArray(parsed)
        ? ({ ...(parsed as Record<string, unknown>), allowed_actions: result.allowed_actions } as T)
        : parsed;
    return { data, allowed_actions: result.allowed_actions, trace_id: result.trace_id };
  }

  private async list<T>(
    path: string,
    itemParse: (item: unknown) => T,
    params: CollabListParams = {},
  ): Promise<{ items: T[]; next_cursor: string | null; trace_id: string }> {
    const baseQuery = buildQuery({
      ...scopeQuery(params.scope),
      requirement_id: params.requirementId,
      limit: params.limit,
      cursor: params.cursor,
    });
    // `q` is appended verbatim when present, including the empty string: the
    // contract switches `/baselines` and `/changes` to cursor pagination the
    // moment the query carries `q`.
    const query =
      params.q === undefined
        ? baseQuery
        : `${baseQuery}${baseQuery ? "&" : "?"}q=${encodeURIComponent(params.q)}`;
    const response = await this.transport({
      method: "GET",
      path: `${path}${query}`,
    });
    if (response.status >= 400) {
      const parsed = CollabErrorSchema.safeParse(response.body);
      const error = parsed.success
        ? parsed.data
        : { code: "INTERNAL", message: `Request failed (${response.status})`, retryable: false, field: undefined, trace_id: undefined };
      throw new CollabApiError({
        code: error.code,
        message: error.message,
        status: response.status,
        field: error.field,
        traceId: error.trace_id,
        retryable: error.retryable,
        body: response.body,
      });
    }
    const envelope = CollabListEnvelopeSchema.parse(response.body);
    return {
      items: envelope.items.map(itemParse),
      next_cursor: envelope.next_cursor,
      trace_id: envelope.trace_id,
    };
  }

  // --- Requirements ------------------------------------------------------

  async getRequirement(requirementId: string) {
    return this.request("GET", `/requirements/${encodeURIComponent(requirementId)}`, (data) =>
      RequirementSchema.parse(data),
    );
  }

  async listTemplates(params: CollabListParams & { type?: string } = {}) {
    const response = await this.transport({
      method: "GET",
      path: `/templates${buildQuery({
        ...scopeQuery(params.scope),
        type: params.type,
        limit: params.limit,
        cursor: params.cursor,
      })}`,
    });
    if (response.status >= 400) {
      const parsed = CollabErrorSchema.safeParse(response.body);
      const error = parsed.success
        ? parsed.data
        : { code: "INTERNAL", message: `Request failed (${response.status})`, retryable: false, field: undefined, trace_id: undefined };
      throw new CollabApiError({
        code: error.code,
        message: error.message,
        status: response.status,
        field: error.field,
        traceId: error.trace_id,
        retryable: error.retryable,
        body: response.body,
      });
    }
    const envelope = CollabListEnvelopeSchema.parse(response.body);
    return {
      items: envelope.items.map((item) => TemplateSchema.parse(item)),
      next_cursor: envelope.next_cursor,
      trace_id: envelope.trace_id,
    };
  }

  async getTemplate(templateId: string) {
    return this.request("GET", `/templates/${encodeURIComponent(templateId)}`, (data) =>
      TemplateSchema.parse(data),
    );
  }

  async transitionRequirement(requirementId: string, input: TransitionInput, options: CollabWriteOptions = {}) {
    return this.request(
      "POST",
      `/requirements/${encodeURIComponent(requirementId)}/transition`,
      (data) => RequirementSchema.parse(data),
      {
        body: {
          to: input.to,
          ...(input.comment ? { comment: input.comment } : {}),
        },
        write: true,
        idempotencyKey: options.idempotencyKey,
        ifMatch: options.ifMatch,
      },
    );
  }

  // --- Reviews -----------------------------------------------------------

  async listReviews(requirementId: string) {
    return this.list(
      `/requirements/${encodeURIComponent(requirementId)}/reviews`,
      (item) => ReviewRecordSchema.parse(item),
    );
  }

  async getReview(reviewId: string) {
    return this.request("GET", `/reviews/${encodeURIComponent(reviewId)}`, (data) =>
      ReviewRecordSchema.parse(data),
    );
  }

  async createReview(requirementId: string, input: CreateReviewInput, options: CollabWriteOptions = {}) {
    return this.request(
      "POST",
      `/requirements/${encodeURIComponent(requirementId)}/reviews`,
      (data) => ReviewRecordSchema.parse(data),
      {
        body: input,
        write: true,
        idempotencyKey: options.idempotencyKey,
        ifMatch: options.ifMatch,
      },
    );
  }

  // --- Baselines ---------------------------------------------------------

  async listBaselines(params: CollabListParams = {}) {
    return this.list("/baselines", (item) => BaselineSchema.parse(item), params);
  }

  async getBaseline(baselineId: string) {
    return this.request("GET", `/baselines/${encodeURIComponent(baselineId)}`, (data) => BaselineSchema.parse(data));
  }

  async createBaseline(input: CreateBaselineInput, options: CollabWriteOptions = {}) {
    return this.request("POST", "/baselines", (data) => BaselineSchema.parse(data), {
      body: {
        scope: input.scope,
        requirement_id: input.requirement_id,
        snapshot: input.snapshot,
        target: input.target,
        ...(input.title ? { title: input.title } : {}),
        ...(input.proof ? { proof: input.proof } : {}),
        ...(input.acceptance_refs !== undefined ? { acceptance_refs: input.acceptance_refs } : {}),
      },
      write: true,
      idempotencyKey: options.idempotencyKey,
    });
  }

  async confirmBaseline(baselineId: string, proof: Proof, options: CollabWriteOptions = {}) {
    return this.request(
      "POST",
      `/baselines/${encodeURIComponent(baselineId)}/confirm`,
      (data) => BaselineConfirmResultSchema.parse(data),
      {
        body: { proof },
        write: true,
        idempotencyKey: options.idempotencyKey,
        ifMatch: options.ifMatch,
      },
    );
  }

  // --- Changes -----------------------------------------------------------

  async listChanges(params: CollabListParams = {}) {
    return this.list("/changes", (item) => ChangeRequestSchema.parse(item), params);
  }

  async getChange(changeId: string) {
    return this.request("GET", `/changes/${encodeURIComponent(changeId)}`, (data) =>
      ChangeRequestSchema.parse(data),
    );
  }

  async createChange(input: CreateChangeInput, options: CollabWriteOptions = {}) {
    return this.request("POST", "/changes", (data) => ChangeRequestSchema.parse(data), {
      body: {
        scope: input.scope,
        from_id: input.from_id,
        reason: input.reason,
        delta: input.delta,
        impact: input.impact,
        ...(input.requirement_id ? { requirement_id: input.requirement_id } : {}),
        ...(input.kind ? { kind: input.kind } : {}),
      },
      write: true,
      idempotencyKey: options.idempotencyKey,
    });
  }

  async updateChange(changeId: string, input: UpdateChangeInput, options: CollabWriteOptions = {}) {
    return this.request("PATCH", `/changes/${encodeURIComponent(changeId)}`, (data) =>
      ChangeRequestSchema.parse(data),
      {
        body: input,
        write: true,
        idempotencyKey: options.idempotencyKey,
        ifMatch: options.ifMatch,
      },
    );
  }

  async archiveChange(changeId: string, options: CollabWriteOptions = {}) {
    return this.request("DELETE", `/changes/${encodeURIComponent(changeId)}`, (data) =>
      data && typeof data === "object" ? ChangeRequestSchema.parse(data) : null,
      {
        write: true,
        idempotencyKey: options.idempotencyKey,
        ifMatch: options.ifMatch,
      },
    );
  }

  async decideChange(changeId: string, result: ChangeDecision, proof: Proof, options: CollabWriteOptions = {}) {
    return this.request(
      "POST",
      `/changes/${encodeURIComponent(changeId)}/decide`,
      (data) => ChangeDecideResultSchema.parse(data),
      {
        body: { result, proof },
        write: true,
        idempotencyKey: options.idempotencyKey,
        ifMatch: options.ifMatch,
      },
    );
  }

  // --- Events / history --------------------------------------------------

  async listEvents(params: { requirementId?: string; entity?: string; since?: string; scope?: CollabScope } = {}) {
    // T-13a `/events` filters requirements with `entity=requirement:<uuid>` and
    // ignores `requirement_id`. Keep the requirementId option as a convenience
    // alias so callers cannot accidentally query the whole scope history.
    const entity =
      params.entity ?? (params.requirementId ? `requirement:${params.requirementId}` : undefined);
    const response = await this.transport({
      method: "GET",
      path: `/events${buildQuery({
        ...scopeQuery(params.scope),
        entity,
        since: params.since,
      })}`,
    });
    if (response.status >= 400) {
      const parsed = CollabErrorSchema.safeParse(response.body);
      const error = parsed.success
        ? parsed.data
        : { code: "INTERNAL", message: `Request failed (${response.status})`, retryable: false, field: undefined, trace_id: undefined };
      throw new CollabApiError({
        code: error.code,
        message: error.message,
        status: response.status,
        field: error.field,
        traceId: error.trace_id,
        retryable: error.retryable,
        body: response.body,
      });
    }
    const envelope = CollabListEnvelopeSchema.parse(response.body);
    return {
      items: envelope.items.map((item) => CollabEventSchema.parse(item)),
      next_cursor: envelope.next_cursor,
      trace_id: envelope.trace_id,
    };
  }
}

export const collabClient = new CollabClient();
