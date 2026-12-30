import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
import type { ZodType } from "zod";
import {
  EMPTY_STORY_FALLBACK,
  EMPTY_STORY_LIST_FALLBACK,
  StoryEnvelopeSchema,
  StoryListSchema,
  type Receiver,
  type StoryDispatchInput,
  type StoryEnvelope,
  type StoryInput,
  type StoryLinkInput,
  type StoryListParams,
  type StoryListResult,
  type StoryPatchInput,
} from "./schema";
import type { z } from "zod";
import {
  EMPTY_ITERATION_LIST,
  EMPTY_RELEASE_LIST,
  IterationEnvelopeSchema,
  IterationListSchema,
  ReleaseEnvelopeSchema,
  ReleaseListSchema,
  normalizeIterationEnvelope,
  normalizeIterationList,
  normalizeReleaseEnvelope,
  normalizeReleaseList,
} from "./schema";
import { scopeQueryParams } from "./scope";
import {
  EMPTY_EXECUTION_ITERATION_LIST,
  EMPTY_EXECUTION_RELEASE_LIST,
  ExecutionIterationListSchema,
  ExecutionReleaseListSchema,
  ReleaseMergeEnvelopeSchema,
  normalizeExecutionIterationList,
  normalizeExecutionReleaseList,
  normalizeReleaseMergeEnvelope,
} from "./schema";
import type {
  CollabEnvelope,
  CollabListPage,
  CollabListParams,
  CollabScope,
  ExecutionIterationItem,
  ExecutionListParams,
  ExecutionReleaseItem,
  Iteration,
  IterationCreateInput,
  IterationTransitionInput,
  IterationUpdateInput,
  Release,
  ReleaseCreateInput,
  ReleaseMergeInput,
  ReleaseMergeResult,
  ReleaseTransitionInput,
  ReleaseUpdateInput,
} from "./types";

export const COLLAB_API_PREFIX = "/api/collab/v1";
export const COLLAB_BASE = COLLAB_API_PREFIX;

type WriteInit = {
  idempotencyKey?: string;
};

let fallbackCounter = 0;

/** Opaque 1–255 char idempotency key for one logical write. */
export function newIdempotencyKey(): string {
  const cryptoObj = typeof globalThis !== "undefined" ? globalThis.crypto : undefined;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return cryptoObj.randomUUID();
  }
  fallbackCounter += 1;
  return `collab-${Date.now()}-${fallbackCounter}-${Math.random().toString(36).slice(2, 10)}`;
}

function writeHeaders(rev: number | undefined, opts?: WriteInit | string): Record<string, string> {
  const key = typeof opts === "string" ? opts : (opts?.idempotencyKey ?? newIdempotencyKey());
  const headers: Record<string, string> = { "Idempotency-Key": key };
  if (rev !== undefined) headers["If-Match"] = String(rev);
  return headers;
}

function listPath(resource: string, params: CollabListParams): string {
  const query = new URLSearchParams(scopeQueryParams(params.scope));
  if (params.state) query.set("state", params.state);
  if (params.q?.trim()) query.set("q", params.q.trim());
  if (params.cursor) query.set("cursor", params.cursor);
  if (params.limit !== undefined) query.set("limit", String(params.limit));
  return `${COLLAB_API_PREFIX}/${resource}?${query.toString()}`;
}

function decode<T>(
  raw: unknown,
  schema: z.ZodType,
  normalize: (value: never) => T,
  endpoint: string,
): T {
  const parsed = parseWithFallback<unknown>(raw, schema, null, { endpoint });
  if (parsed === null) throw new Error(`Malformed response from ${endpoint}`);
  return normalize(parsed as never);
}

type QueryValue = string | number | boolean | undefined | null;

function withQuery(path: string, params?: Record<string, QueryValue>): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

function jsonBody(body: unknown): RequestInit {
  return { body: JSON.stringify(body) };
}

function parseRead<T>(raw: unknown, schema: ZodType<T>, fallback: T, endpoint: string): T {
  return parseWithFallback<T>(raw, schema, fallback, { endpoint });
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

function toQuery(params: StoryListParams = {}): Record<string, QueryValue> {
  return {
    scope_kind: params.scope_kind,
    tenant_id: params.tenant_id,
    workspace_id: params.workspace_id,
    project_id: params.project_id,
    limit: params.limit,
    cursor: params.cursor,
    epic_id: params.epic_id,
    type: params.type,
    owner: params.owner,
    state: params.state,
    iteration_id: params.iteration_id,
    release_id: params.release_id,
    q: params.q?.trim() ? params.q.trim() : undefined,
  };
}

function storyPath(id: string, suffix = ""): string {
  return `${COLLAB_BASE}/stories/${encodeURIComponent(id)}${suffix}`;
}

function cleanBody<T extends object>(input: T): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(input)) {
    if (value !== undefined) out[key] = value;
  }
  return out;
}

function wireReceiver(receiver: Receiver): Record<string, unknown> {
  return { type: receiver.kind, id: receiver.id };
}

function wireCreate(input: StoryInput): Record<string, unknown> {
  const { owner, ...rest } = input;
  return cleanBody({
    ...rest,
    ...(owner === undefined ? {} : { owner: owner === null ? null : wireReceiver(owner) }),
  });
}

function wirePatch(input: StoryPatchInput): Record<string, unknown> {
  const { owner, ...rest } = input;
  return cleanBody({
    ...rest,
    ...(owner === undefined ? {} : { owner: owner === null ? null : wireReceiver(owner) }),
  });
}

function wireDispatch(input: StoryDispatchInput): Record<string, unknown> {
  const { assignee, ...rest } = input;
  return cleanBody({
    ...rest,
    ...(assignee === undefined ? {} : { assignee: assignee === null ? null : wireReceiver(assignee) }),
  });
}

export const collabApi = {
  async listIterations(params: CollabListParams): Promise<CollabListPage<Iteration>> {
    const raw = await api.request(listPath("iterations", params));
    const page = parseWithFallback<{
      items: never[];
      next_cursor?: string | null;
      trace_id?: string;
    }>(raw, IterationListSchema, EMPTY_ITERATION_LIST as never, {
      endpoint: "GET /api/collab/v1/iterations",
    });
    return normalizeIterationList(page);
  },

  async getIteration(id: string): Promise<CollabEnvelope<Iteration>> {
    const raw = await api.request(`${COLLAB_API_PREFIX}/iterations/${encodeURIComponent(id)}`);
    return decode(raw, IterationEnvelopeSchema, normalizeIterationEnvelope as never, "GET /api/collab/v1/iterations/{id}");
  },

  async createIteration(
    input: IterationCreateInput,
    opts?: WriteInit,
  ): Promise<CollabEnvelope<Iteration>> {
    const raw = await api.request(`${COLLAB_API_PREFIX}/iterations`, {
      method: "POST",
      headers: writeHeaders(undefined, opts),
      body: JSON.stringify(input),
    });
    return decode(raw, IterationEnvelopeSchema, normalizeIterationEnvelope as never, "POST /api/collab/v1/iterations");
  },

  async updateIteration(
    id: string,
    input: IterationUpdateInput,
    rev: number,
    opts?: WriteInit,
  ): Promise<CollabEnvelope<Iteration>> {
    const raw = await api.request(`${COLLAB_API_PREFIX}/iterations/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: writeHeaders(rev, opts),
      body: JSON.stringify(input),
    });
    return decode(raw, IterationEnvelopeSchema, normalizeIterationEnvelope as never, "PATCH /api/collab/v1/iterations/{id}");
  },

  async transitionIteration(
    id: string,
    input: IterationTransitionInput,
    rev: number,
    opts?: WriteInit,
  ): Promise<CollabEnvelope<Iteration>> {
    const raw = await api.request(
      `${COLLAB_API_PREFIX}/iterations/${encodeURIComponent(id)}/transition`,
      {
        method: "POST",
        headers: writeHeaders(rev, opts),
        body: JSON.stringify(input),
      },
    );
    return decode(raw, IterationEnvelopeSchema, normalizeIterationEnvelope as never, "POST /api/collab/v1/iterations/{id}/transition");
  },

  async listReleases(params: CollabListParams): Promise<CollabListPage<Release>> {
    const raw = await api.request(listPath("releases", params));
    const page = parseWithFallback<{
      items: never[];
      next_cursor?: string | null;
      trace_id?: string;
    }>(raw, ReleaseListSchema, EMPTY_RELEASE_LIST as never, {
      endpoint: "GET /api/collab/v1/releases",
    });
    return normalizeReleaseList(page);
  },

  async getRelease(id: string): Promise<CollabEnvelope<Release>> {
    const raw = await api.request(`${COLLAB_API_PREFIX}/releases/${encodeURIComponent(id)}`);
    return decode(raw, ReleaseEnvelopeSchema, normalizeReleaseEnvelope as never, "GET /api/collab/v1/releases/{id}");
  },

  async createRelease(
    input: ReleaseCreateInput,
    opts?: WriteInit,
  ): Promise<CollabEnvelope<Release>> {
    const raw = await api.request(`${COLLAB_API_PREFIX}/releases`, {
      method: "POST",
      headers: writeHeaders(undefined, opts),
      body: JSON.stringify(input),
    });
    return decode(raw, ReleaseEnvelopeSchema, normalizeReleaseEnvelope as never, "POST /api/collab/v1/releases");
  },

  async updateRelease(
    id: string,
    input: ReleaseUpdateInput,
    rev: number,
    opts?: WriteInit,
  ): Promise<CollabEnvelope<Release>> {
    const raw = await api.request(`${COLLAB_API_PREFIX}/releases/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: writeHeaders(rev, opts),
      body: JSON.stringify(input),
    });
    return decode(raw, ReleaseEnvelopeSchema, normalizeReleaseEnvelope as never, "PATCH /api/collab/v1/releases/{id}");
  },

  async transitionRelease(
    id: string,
    input: ReleaseTransitionInput,
    rev: number,
    opts?: WriteInit,
  ): Promise<CollabEnvelope<Release>> {
    const raw = await api.request(
      `${COLLAB_API_PREFIX}/releases/${encodeURIComponent(id)}/transition`,
      {
        method: "POST",
        headers: writeHeaders(rev, opts),
        body: JSON.stringify(input),
      },
    );
    return decode(raw, ReleaseEnvelopeSchema, normalizeReleaseEnvelope as never, "POST /api/collab/v1/releases/{id}/transition");
  },
};

/** Tenant-wide scope helper for callers that list parents in the whole tenant. */
export function tenantScope(tenantId: string): CollabScope {
  return { kind: "tenant", tenant_id: tenantId };
}

export const collabStoriesApi = {
  async list(params?: StoryListParams): Promise<StoryListResult> {
    const raw = await api.request(withQuery(`${COLLAB_BASE}/stories`, toQuery(params)));
    return parseRead(
      raw,
      StoryListSchema,
      EMPTY_STORY_LIST_FALLBACK,
      "GET /api/collab/v1/stories",
    );
  },

  async get(id: string): Promise<StoryEnvelope> {
    const raw = await api.request(storyPath(id));
    return parseRead(
      raw,
      StoryEnvelopeSchema,
      { story: EMPTY_STORY_FALLBACK(id), allowed_actions: [], trace_id: null },
      "GET /api/collab/v1/stories/{id}",
    );
  },

  async create(input: StoryInput, options?: { idempotencyKey?: string }): Promise<StoryEnvelope> {
    const raw = await api.request(`${COLLAB_BASE}/stories`, {
      method: "POST",
      headers: writeHeaders(undefined, options?.idempotencyKey ?? newIdempotencyKey()),
      ...jsonBody(wireCreate(input)),
    });
    return parseWrite(raw, StoryEnvelopeSchema, "POST /api/collab/v1/stories");
  },

  async update(
    id: string,
    input: StoryPatchInput,
    rev: number,
    options?: { idempotencyKey?: string },
  ): Promise<StoryEnvelope> {
    const raw = await api.request(storyPath(id), {
      method: "PATCH",
      headers: writeHeaders(rev, options?.idempotencyKey ?? newIdempotencyKey()),
      ...jsonBody(wirePatch(input)),
    });
    return parseWrite(raw, StoryEnvelopeSchema, "PATCH /api/collab/v1/stories/{id}");
  },

  async archive(
    id: string,
    rev: number,
    options?: { idempotencyKey?: string },
  ): Promise<StoryEnvelope | null> {
    const raw = await api.request(storyPath(id), {
      method: "DELETE",
      headers: writeHeaders(rev, options?.idempotencyKey ?? newIdempotencyKey()),
    });
    if (raw === undefined || raw === null || raw === "") return null;
    return parseWrite(raw, StoryEnvelopeSchema, "DELETE /api/collab/v1/stories/{id}");
  },

  async link(
    id: string,
    input: StoryLinkInput,
    rev: number,
    options?: { idempotencyKey?: string },
  ): Promise<StoryEnvelope> {
    const raw = await api.request(storyPath(id, "/links"), {
      method: "POST",
      headers: writeHeaders(rev, options?.idempotencyKey ?? newIdempotencyKey()),
      ...jsonBody(cleanBody(input)),
    });
    return parseWrite(raw, StoryEnvelopeSchema, "POST /api/collab/v1/stories/{id}/links");
  },

  async dispatch(
    id: string,
    input: StoryDispatchInput,
    rev: number,
    options?: { idempotencyKey?: string },
  ): Promise<StoryEnvelope> {
    const raw = await api.request(storyPath(id, "/dispatch"), {
      method: "POST",
      headers: writeHeaders(rev, options?.idempotencyKey ?? newIdempotencyKey()),
      ...jsonBody(wireDispatch(input)),
    });
    return parseWrite(raw, StoryEnvelopeSchema, "POST /api/collab/v1/stories/{id}/dispatch");
  },

  /** Execution-side story projection (`GET /execution/stories`). */
  async listExecution(params?: Omit<StoryListParams, "epic_id" | "state">): Promise<StoryListResult> {
    const raw = await api.request(
      withQuery(`${COLLAB_BASE}/execution/stories`, toQuery(params as StoryListParams)),
    );
    return parseRead(
      raw,
      StoryListSchema,
      EMPTY_STORY_LIST_FALLBACK,
      "GET /api/collab/v1/execution/stories",
    );
  },
};

export type CollabStoriesApi = typeof collabStoriesApi;


function executionListPath(resource: string, params: ExecutionListParams): string {
  const query = new URLSearchParams(scopeQueryParams(params.scope));
  if (params.state) query.set("state", params.state);
  if (params.include_archived !== undefined) {
    query.set("include_archived", String(params.include_archived));
  }
  if (params.cursor) query.set("cursor", params.cursor);
  if (params.limit !== undefined) query.set("limit", String(params.limit));
  return `${COLLAB_API_PREFIX}/execution/${resource}?${query.toString()}`;
}

function wireMergeInput(input: ReleaseMergeInput): Record<string, unknown> {
  const body: Record<string, unknown> = {
    source: input.source.trim(),
    target: input.target.trim(),
    status: input.status,
  };
  if (input.commit) body.commit = input.commit.trim();
  if (input.pr) body.pr = input.pr.trim();
  if (input.proof) {
    const proof: Record<string, unknown> = {
      type: input.proof.type,
      ref: input.proof.ref.trim(),
    };
    if (input.proof.note) proof.note = input.proof.note;
    body.proof = proof;
  }
  return body;
}

/** Execution-side planning projections and release merge-back (T-07a). */
export const collabExecutionApi = {
  async listIterations(
    params: ExecutionListParams,
  ): Promise<CollabListPage<ExecutionIterationItem>> {
    const raw = await api.request(executionListPath("iterations", params));
    return decode(
      raw,
      ExecutionIterationListSchema,
      normalizeExecutionIterationList as never,
      "GET /api/collab/v1/execution/iterations",
    );
  },

  async listReleases(params: ExecutionListParams): Promise<CollabListPage<ExecutionReleaseItem>> {
    const raw = await api.request(executionListPath("releases", params));
    return decode(
      raw,
      ExecutionReleaseListSchema,
      normalizeExecutionReleaseList as never,
      "GET /api/collab/v1/execution/releases",
    );
  },

  async mergeRelease(
    id: string,
    input: ReleaseMergeInput,
    rev: number,
    options?: { idempotencyKey?: string },
  ): Promise<CollabEnvelope<ReleaseMergeResult>> {
    const raw = await api.request(
      `${COLLAB_API_PREFIX}/execution/releases/${encodeURIComponent(id)}/merge`,
      {
        method: "POST",
        headers: writeHeaders(rev, options?.idempotencyKey ?? newIdempotencyKey()),
        ...jsonBody(wireMergeInput(input)),
      },
    );
    return decode(
      raw,
      ReleaseMergeEnvelopeSchema,
      normalizeReleaseMergeEnvelope as never,
      "POST /api/collab/v1/execution/releases/{id}/merge",
    );
  },
};

// Re-exported fallbacks so callers can seed empty lists consistently.
export { EMPTY_EXECUTION_ITERATION_LIST, EMPTY_EXECUTION_RELEASE_LIST };
export type { ExecutionIterationItem, ExecutionReleaseItem };
