import type { ZodType } from "zod";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  EMPTY_STORY_FALLBACK,
  EMPTY_STORY_LIST_FALLBACK,
  StoryEnvelopeSchema,
  StoryListSchema,
  type StoryDispatchInput,
  type StoryEnvelope,
  type StoryInput,
  type StoryLinkInput,
  type StoryListParams,
  type StoryListResult,
  type StoryPatchInput,
} from "./schema";

export const COLLAB_BASE = "/api/collab/v1";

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

function writeHeaders(rev: number | undefined, idempotencyKey: string): Record<string, string> {
  const headers: Record<string, string> = { "Idempotency-Key": idempotencyKey };
  if (rev !== undefined) headers["If-Match"] = String(rev);
  return headers;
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
    owner_kind: params.owner_kind,
    owner_id: params.owner_id,
    state: params.state,
    iteration_id: params.iteration_id,
    release_id: params.release_id,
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
      ...jsonBody(cleanBody(input)),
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
      ...jsonBody(cleanBody(input)),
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
      ...jsonBody(input),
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
