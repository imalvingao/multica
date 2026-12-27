import { api } from "../api";
import { parseWithFallback } from "../api/schema";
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
import type {
  CollabEnvelope,
  CollabListPage,
  CollabListParams,
  CollabScope,
  Iteration,
  IterationCreateInput,
  IterationTransitionInput,
  IterationUpdateInput,
  Release,
  ReleaseCreateInput,
  ReleaseTransitionInput,
  ReleaseUpdateInput,
} from "./types";

export const COLLAB_API_PREFIX = "/api/collab/v1";

type WriteInit = {
  idempotencyKey?: string;
};

function newIdempotencyKey(): string {
  const c = (globalThis as { crypto?: { randomUUID?: () => string } }).crypto;
  if (c?.randomUUID) return c.randomUUID();
  return `collab-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

function writeHeaders(rev: number | undefined, opts?: WriteInit): Record<string, string> {
  const headers: Record<string, string> = {
    "Idempotency-Key": opts?.idempotencyKey ?? newIdempotencyKey(),
  };
  if (rev !== undefined) headers["If-Match"] = String(rev);
  return headers;
}

function listPath(resource: string, params: CollabListParams): string {
  const query = new URLSearchParams(scopeQueryParams(params.scope));
  if (params.state) query.set("state", params.state);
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
