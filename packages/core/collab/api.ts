import type { ZodType } from "zod";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  AttachmentEnvelopeSchema,
  AttachmentListSchema,
  buildRequirementCreateBody,
  buildTransitionBody,
  emptyAttachmentEnvelope,
  emptyAttachmentList,
  emptyEventList,
  emptyNoteList,
  emptyRequirementEnvelope,
  emptyRequirementList,
  emptyReviewList,
  emptyTemplateEnvelope,
  emptyTemplateList,
  EventListSchema,
  normalizeScope,
  NoteEnvelopeSchema,
  NoteListSchema,
  RequirementEnvelopeSchema,
  RequirementListSchema,
  ReviewEnvelopeSchema,
  ReviewListSchema,
  scopeToQuery,
  TemplateEnvelopeSchema,
  TemplateListSchema,
  type AttachmentEnvelope,
  type AttachmentList,
  type CollabRequirement,
  type EventList,
  type NoteEnvelope,
  type NoteList,
  type RequirementEnvelope,
  type RequirementList,
  type ReviewEnvelope,
  type ReviewList,
  type TemplateEnvelope,
  type TemplateList,
} from "./schema";
import {
  COLLAB_API_BASE,
  type CollabScope,
  type CreateNoteInput,
  type CreateRequirementInput,
  type CreateReviewInput,
  type ListRequirementsParams,
  type RequestOptions,
  type TransitionInput,
  type WriteOptions,
} from "./types";

function withQuery(path: string, params?: object): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(
    params as Record<string, string | number | boolean | undefined | null>,
  )) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

function parseRead<T>(
  raw: unknown,
  schema: ZodType<T>,
  fallback: T,
  endpoint: string,
): T {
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

/** Generate a unique `Idempotency-Key` (1–255 chars) for a collab write. */
export function newIdempotencyKey(): string {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return cryptoObj.randomUUID();
  }
  const rand = Math.random().toString(36).slice(2, 12);
  return `collab-${Date.now().toString(36)}-${rand}`;
}

function writeHeaders(
  tenantId: string | null | undefined,
  options: { idempotencyKey?: string; ifMatch?: number | string } = {},
): Record<string, string> {
  const headers: Record<string, string> = {
    "Idempotency-Key": options.idempotencyKey ?? newIdempotencyKey(),
  };
  if (options.ifMatch !== undefined && options.ifMatch !== null) {
    headers["If-Match"] = String(options.ifMatch);
  }
  if (tenantId) headers["X-Tenant-ID"] = tenantId;
  return headers;
}

function readHeaders(tenantId: string | null | undefined): Record<string, string> | undefined {
  return tenantId ? { "X-Tenant-ID": tenantId } : undefined;
}

export interface UploadAttachmentInput {
  scope: CollabScope;
  requirement_id: string;
  note_id?: string;
}

/**
 * Collab v1 client (`/api/collab/v1`). Every request goes through the shared
 * `ApiClient` so auth, workspace scoping and the structured error envelope
 * stay identical across web and desktop.
 */
export const collabApi = {
  async listRequirements(
    params: ListRequirementsParams,
    options?: RequestOptions,
  ): Promise<RequirementList> {
    const path = withQuery(`${COLLAB_API_BASE}/requirements`, {
      ...scopeToQuery(params.scope),
      view: params.view ?? "all",
      state: params.state,
      type: params.type,
      handover_pending: params.handoverPending === true ? "true" : undefined,
      cursor: params.cursor ?? undefined,
      limit: params.limit,
    });
    const raw = await api.request(path, {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId ?? normalizeScope(params.scope).tenant_id),
    });
    return parseRead(
      raw,
      RequirementListSchema,
      emptyRequirementList(),
      "GET /api/collab/v1/requirements",
    );
  },

  async createRequirement(
    input: CreateRequirementInput,
    options?: WriteOptions,
  ): Promise<RequirementEnvelope> {
    const body = buildRequirementCreateBody(input);
    const raw = await api.request(`${COLLAB_API_BASE}/requirements`, {
      method: "POST",
      body: JSON.stringify(body),
      signal: options?.signal,
      headers: writeHeaders(
        options?.tenantId ?? normalizeScope(input.scope).tenant_id,
        { idempotencyKey: options?.idempotencyKey },
      ),
    });
    return parseWrite(
      raw,
      RequirementEnvelopeSchema,
      "POST /api/collab/v1/requirements",
    );
  },

  async getRequirement(
    id: string,
    options?: RequestOptions,
  ): Promise<RequirementEnvelope> {
    const raw = await api.request(
      `${COLLAB_API_BASE}/requirements/${encodeURIComponent(id)}`,
      {
        signal: options?.signal,
        headers: readHeaders(options?.tenantId),
      },
    );
    return parseRead(
      raw,
      RequirementEnvelopeSchema,
      emptyRequirementEnvelope(),
      "GET /api/collab/v1/requirements/{id}",
    );
  },

  async transitionRequirement(
    id: string,
    rev: number,
    input: TransitionInput,
    options?: WriteOptions,
  ): Promise<RequirementEnvelope> {
    const raw = await api.request(
      `${COLLAB_API_BASE}/requirements/${encodeURIComponent(id)}/transition`,
      {
        method: "POST",
        body: JSON.stringify(buildTransitionBody(input)),
        signal: options?.signal,
        headers: writeHeaders(options?.tenantId, {
          idempotencyKey: options?.idempotencyKey,
          ifMatch: rev,
        }),
      },
    );
    return parseWrite(
      raw,
      RequirementEnvelopeSchema,
      "POST /api/collab/v1/requirements/{id}/transition",
    );
  },

  async listNotes(
    requirementId: string,
    params?: { cursor?: string | null; limit?: number },
    options?: RequestOptions,
  ): Promise<NoteList> {
    const path = withQuery(
      `${COLLAB_API_BASE}/requirements/${encodeURIComponent(requirementId)}/notes`,
      { cursor: params?.cursor ?? undefined, limit: params?.limit },
    );
    const raw = await api.request(path, {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId),
    });
    return parseRead(
      raw,
      NoteListSchema,
      emptyNoteList(),
      "GET /api/collab/v1/requirements/{id}/notes",
    );
  },

  async createNote(
    requirementId: string,
    requirementRev: number,
    input: CreateNoteInput,
    options?: WriteOptions,
  ): Promise<NoteEnvelope> {
    const body: Record<string, unknown> = {
      kind: input.kind,
      body: input.body,
    };
    if (input.file_ref) body.file_ref = input.file_ref;
    const raw = await api.request(
      `${COLLAB_API_BASE}/requirements/${encodeURIComponent(requirementId)}/notes`,
      {
        method: "POST",
        body: JSON.stringify(body),
        signal: options?.signal,
        headers: writeHeaders(options?.tenantId, {
          idempotencyKey: options?.idempotencyKey,
          ifMatch: requirementRev,
        }),
      },
    );
    return parseWrite(
      raw,
      NoteEnvelopeSchema,
      "POST /api/collab/v1/requirements/{id}/notes",
    );
  },

  async listAttachments(
    params: { scope: CollabScope; requirement_id?: string },
    page?: { cursor?: string | null; limit?: number },
    options?: RequestOptions,
  ): Promise<AttachmentList> {
    const path = withQuery(`${COLLAB_API_BASE}/attachments`, {
      ...scopeToQuery(params.scope),
      requirement_id: params.requirement_id,
      cursor: page?.cursor ?? undefined,
      limit: page?.limit,
    });
    const raw = await api.request(path, {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId ?? normalizeScope(params.scope).tenant_id),
    });
    return parseRead(
      raw,
      AttachmentListSchema,
      emptyAttachmentList(),
      "GET /api/collab/v1/attachments",
    );
  },

  /**
   * Upload a file as multipart/form-data. The scope travels as flat form
   * fields (`scope_kind`, `tenant_id`, `workspace_id`, `project_id`) alongside
   * the required `requirement_id` and the single `file` part.
   */
  async uploadAttachment(
    file: Blob & { name?: string },
    input: UploadAttachmentInput,
    options?: WriteOptions,
  ): Promise<AttachmentEnvelope> {
    const scope = normalizeScope(input.scope);
    const form = new FormData();
    form.append("scope_kind", scope.kind);
    if (scope.tenant_id) form.append("tenant_id", scope.tenant_id);
    if (scope.workspace_id) form.append("workspace_id", scope.workspace_id);
    if (scope.project_id) form.append("project_id", scope.project_id);
    form.append("requirement_id", input.requirement_id.trim());
    if (input.note_id && input.note_id.trim()) {
      form.append("note_id", input.note_id.trim());
    }
    form.append("file", file, file.name ?? "file");
    const raw = await api.requestForm(`${COLLAB_API_BASE}/attachments`, form, {
      signal: options?.signal,
      headers: writeHeaders(
        options?.tenantId ?? scope.tenant_id,
        { idempotencyKey: options?.idempotencyKey },
      ),
    });
    return parseWrite(
      raw,
      AttachmentEnvelopeSchema,
      "POST /api/collab/v1/attachments",
    );
  },

  async getAttachment(
    id: string,
    options?: RequestOptions,
  ): Promise<AttachmentEnvelope> {
    const raw = await api.request(
      `${COLLAB_API_BASE}/attachments/${encodeURIComponent(id)}`,
      {
        signal: options?.signal,
        headers: readHeaders(options?.tenantId),
      },
    );
    return parseRead(
      raw,
      AttachmentEnvelopeSchema,
      emptyAttachmentEnvelope(),
      "GET /api/collab/v1/attachments/{id}",
    );
  },

  async downloadAttachment(id: string, options?: RequestOptions): Promise<Blob> {
    return api.fetchBlob(
      `${COLLAB_API_BASE}/attachments/${encodeURIComponent(id)}/download`,
      {
        signal: options?.signal,
        headers: readHeaders(options?.tenantId),
      },
    );
  },

  async listReviews(
    requirementId: string,
    params?: { cursor?: string | null; limit?: number },
    options?: RequestOptions,
  ): Promise<ReviewList> {
    const path = withQuery(
      `${COLLAB_API_BASE}/requirements/${encodeURIComponent(requirementId)}/reviews`,
      { cursor: params?.cursor ?? undefined, limit: params?.limit },
    );
    const raw = await api.request(path, {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId),
    });
    return parseRead(
      raw,
      ReviewListSchema,
      emptyReviewList(),
      "GET /api/collab/v1/requirements/{id}/reviews",
    );
  },

  async createReview(
    requirementId: string,
    requirementRev: number,
    input: CreateReviewInput,
    options?: WriteOptions,
  ): Promise<ReviewEnvelope> {
    const raw = await api.request(
      `${COLLAB_API_BASE}/requirements/${encodeURIComponent(requirementId)}/reviews`,
      {
        method: "POST",
        body: JSON.stringify({ result: input.result, opinion: input.opinion }),
        signal: options?.signal,
        headers: writeHeaders(options?.tenantId, {
          idempotencyKey: options?.idempotencyKey,
          ifMatch: requirementRev,
        }),
      },
    );
    return parseWrite(
      raw,
      ReviewEnvelopeSchema,
      "POST /api/collab/v1/requirements/{id}/reviews",
    );
  },

  async listTemplates(
    params?: { scope?: CollabScope; type?: string; cursor?: string | null; limit?: number },
    options?: RequestOptions,
  ): Promise<TemplateList> {
    const path = withQuery(`${COLLAB_API_BASE}/templates`, {
      ...(params?.scope ? scopeToQuery(params.scope) : {}),
      type: params?.type,
      cursor: params?.cursor ?? undefined,
      limit: params?.limit,
    });
    const raw = await api.request(path, {
      signal: options?.signal,
      headers: readHeaders(
        options?.tenantId ??
          (params?.scope ? normalizeScope(params.scope).tenant_id : undefined),
      ),
    });
    return parseRead(
      raw,
      TemplateListSchema,
      emptyTemplateList(),
      "GET /api/collab/v1/templates",
    );
  },

  async getTemplate(
    id: string,
    options?: RequestOptions,
  ): Promise<TemplateEnvelope> {
    const raw = await api.request(
      `${COLLAB_API_BASE}/templates/${encodeURIComponent(id)}`,
      {
        signal: options?.signal,
        headers: readHeaders(options?.tenantId),
      },
    );
    return parseRead(
      raw,
      TemplateEnvelopeSchema,
      emptyTemplateEnvelope(),
      "GET /api/collab/v1/templates/{id}",
    );
  },

  async listEvents(
    params: {
      entity: string;
      since?: string;
      cursor?: string | null;
      limit?: number;
    },
    options?: RequestOptions,
  ): Promise<EventList> {
    const path = withQuery(`${COLLAB_API_BASE}/events`, {
      entity: params.entity,
      since: params.since,
      cursor: params.cursor ?? undefined,
      limit: params.limit,
      format: "json",
    });
    const raw = await api.request(path, {
      signal: options?.signal,
      headers: readHeaders(options?.tenantId),
    });
    return parseRead(
      raw,
      EventListSchema,
      emptyEventList(),
      "GET /api/collab/v1/events",
    );
  },
};

export type CollabRequirementEntity = CollabRequirement;
