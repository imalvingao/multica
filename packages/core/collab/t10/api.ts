import type { ZodType } from "zod";
import { api } from "../../api";
import { parseWithFallback } from "../../api/schema";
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

import {
  EMPTY_HANDOVER_LIST,
  HandoverDecisionEnvelopeSchema,
  HandoverEnvelopeSchema,
  HandoverListEnvelopeSchema,
  RequirementRolesEnvelopeSchema,
  type Handover,
  type HandoverAction,
  type HandoverConfig,
  type HandoverDecision,
  type ReceiverKind,
  type RequirementRoleAssignment,
  type SubjectKind,
  type SubjectRef,
} from "./schema";
import {
  defaultHandoverConfig,
  readHandoverConfigFromTemplate,
} from "./logic";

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
      q: params.q?.trim() ? params.q.trim() : undefined,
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

export interface HandoverScope {
  tenantId?: string | null;
  workspaceId: string;
  projectId?: string | null;
  kind?: "tenant" | "workspace" | "project";
}

export interface HandoverScopeObject {
  kind: "tenant" | "workspace" | "project";
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export interface HandoverEnvelope {
  handover: Handover;
  allowed_actions: string[];
  trace_id: string;
}

export interface HandoverListResult {
  items: Handover[];
  next_cursor: string;
  trace_id: string;
}

export interface HandoverDecisionEnvelope {
  decision: HandoverDecision;
  allowed_actions: string[];
  trace_id: string;
}

export type HandoverListView = "all" | "pending" | "initiated";

export interface HandoverListParams {
  cursor?: string;
  limit?: number;
  /** Server-side view filter (`pending`: waiting on me, `initiated`: created by me). */
  view?: HandoverListView;
  status?: string;
  subjectKind?: SubjectRef["kind"];
  subjectId?: string;
  requirementId?: string;
  active?: boolean;
  signal?: AbortSignal;
}

export interface CreateHandoverInput {
  scope: HandoverScope;
  subject: SubjectRef;
  to_state: string;
  receivers: { kind: ReceiverKind; id: string }[];
  comment?: string;
  idempotencyKey: string;
  signal?: AbortSignal;
}

export interface DecideHandoverInput {
  id: string;
  rev: number;
  action: HandoverAction;
  reason?: string;
  idempotencyKey: string;
  signal?: AbortSignal;
}

export function createIdempotencyKey(): string {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj && typeof cryptoObj.randomUUID === "function") {
    return cryptoObj.randomUUID();
  }
  return `handover-${Date.now()}-${Math.random().toString(36).slice(2, 12)}`;
}

function appendScopeQuery(
  params: URLSearchParams,
  scope: HandoverScope,
): void {
  const kind = scope.kind ?? (scope.projectId ? "project" : "workspace");
  params.set("scope_kind", kind);
  if (scope.tenantId) params.set("tenant_id", scope.tenantId);
  if (kind !== "tenant" && scope.workspaceId) {
    params.set("workspace_id", scope.workspaceId);
  }
  if (kind === "project" && scope.projectId) {
    params.set("project_id", scope.projectId);
  }
}

export function buildListPath(
  scope: HandoverScope,
  params: HandoverListParams = {},
): string {
  const search = new URLSearchParams();
  appendScopeQuery(search, scope);
  if (params.view) search.set("view", params.view);
  if (params.status) search.set("status", params.status);
  if (params.subjectKind) search.set("subject_kind", params.subjectKind);
  if (params.subjectId) search.set("subject_id", params.subjectId);
  if (params.requirementId) search.set("requirement_id", params.requirementId);
  if (params.active !== undefined) search.set("active", String(params.active));
  if (params.limit !== undefined) search.set("limit", String(params.limit));
  if (params.cursor) search.set("cursor", params.cursor);
  return `${COLLAB_API_BASE}/handovers?${search.toString()}`;
}

export function buildHandoverScopeObject(
  scope: HandoverScope,
): HandoverScopeObject {
  if (!scope.tenantId) {
    throw new Error("tenant context is required to create a handover");
  }
  const kind = scope.kind ?? (scope.projectId ? "project" : "workspace");
  const result: HandoverScopeObject = {
    kind,
    tenant_id: scope.tenantId,
  };
  if (kind !== "tenant") result.workspace_id = scope.workspaceId;
  if (kind === "project") {
    if (!scope.projectId) {
      throw new Error("project context is required for a project-scope handover");
    }
    result.project_id = scope.projectId;
  }
  return result;
}

export async function listHandovers(
  scope: HandoverScope,
  params: HandoverListParams = {},
): Promise<HandoverListResult> {
  const path = buildListPath(scope, params);
  const raw = await api.request(path, { signal: params.signal });
  const envelope = parseWithFallback(
    raw,
    HandoverListEnvelopeSchema,
    EMPTY_HANDOVER_LIST,
    { endpoint: "GET /api/collab/v1/handovers" },
  );
  return {
    items: envelope.items,
    next_cursor: envelope.next_cursor,
    trace_id: envelope.trace_id,
  };
}

export async function getHandover(
  id: string,
  options: { signal?: AbortSignal } = {},
): Promise<HandoverEnvelope> {
  const raw = await api.request(
    `${COLLAB_API_BASE}/handovers/${encodeURIComponent(id)}`,
    { signal: options.signal },
  );
  const parsed = parseWithFallback<HandoverEnvelopeSchemaOutput | null>(
    raw,
    HandoverEnvelopeSchema,
    null,
    { endpoint: "GET /api/collab/v1/handovers/{id}" },
  );
  if (!parsed) {
    throw new Error("Malformed response from GET /api/collab/v1/handovers/{id}");
  }
  return {
    handover: parsed.data,
    allowed_actions: parsed.allowed_actions,
    trace_id: parsed.trace_id,
  };
}

type HandoverEnvelopeSchemaOutput = {
  data: Handover;
  allowed_actions: string[];
  trace_id: string;
};

export async function createHandover(
  input: CreateHandoverInput,
): Promise<HandoverEnvelope> {
  const scope = buildHandoverScopeObject(input.scope);
  const body: Record<string, unknown> = {
    scope,
    subject: { kind: input.subject.kind, id: input.subject.id },
    to_state: input.to_state,
    receivers: input.receivers.map((receiver) => ({
      kind: receiver.kind,
      id: receiver.id,
    })),
  };
  const comment = input.comment?.trim();
  if (comment) body.comment = comment;

  const raw = await api.request(`${COLLAB_API_BASE}/handovers`, {
    method: "POST",
    headers: {
      "Idempotency-Key": input.idempotencyKey,
    },
    body: JSON.stringify(body),
    signal: input.signal,
  });
  const parsed = parseWrite(
    raw,
    HandoverEnvelopeSchema,
    "POST /api/collab/v1/handovers",
  );
  return {
    handover: parsed.data,
    allowed_actions: parsed.allowed_actions,
    trace_id: parsed.trace_id,
  };
}

export async function decideHandover(
  input: DecideHandoverInput,
): Promise<HandoverDecisionEnvelope> {
  const body: Record<string, unknown> = { action: input.action };
  const reason = input.reason?.trim();
  if (reason) body.reason = reason;

  const raw = await api.request(
    `${COLLAB_API_BASE}/handovers/${encodeURIComponent(input.id)}/decide`,
    {
      method: "POST",
      headers: {
        "Idempotency-Key": input.idempotencyKey,
        "If-Match": String(input.rev),
      },
      body: JSON.stringify(body),
      signal: input.signal,
    },
  );
  const parsed = parseWrite(
    raw,
    HandoverDecisionEnvelopeSchema,
    "POST /api/collab/v1/handovers/{id}/decide",
  );
  return {
    decision: parsed.data,
    allowed_actions: parsed.allowed_actions,
    trace_id: parsed.trace_id,
  };
}

export interface HandoverConfigOptions {
  signal?: AbortSignal;
  /** Workflow template type/slug (template `type` may differ from subject kind). */
  templateType?: string | null;
  /** Current workflow state, used to select the handover edge in effect. */
  currentState?: string | null;
}

export async function getHandoverConfig(
  scope: HandoverScope,
  subjectKind: SubjectKind,
  options: HandoverConfigOptions = {},
): Promise<HandoverConfig> {
  const search = new URLSearchParams();
  appendScopeQuery(search, scope);
  search.set("view", "effective");
  if (options.templateType) search.set("type", options.templateType);
  const raw = await api.request(
    `${COLLAB_API_BASE}/templates?${search.toString()}`,
    { signal: options.signal },
  );
  const config = readHandoverConfigFromTemplate(raw, subjectKind, {
    templateType: options.templateType,
    currentState: options.currentState,
  });
  return config ?? defaultHandoverConfig(subjectKind);
}

/**
 * Read the role -> user assignments of a requirement so role-scoped receiver
 * rules (`receiver_scope.roles`) can be resolved into selectable receivers.
 * Effective templates intentionally expose only role names.
 */
export async function getRequirementRoles(
  id: string,
  options: { signal?: AbortSignal } = {},
): Promise<RequirementRoleAssignment[]> {
  const raw = await api.request(
    `${COLLAB_API_BASE}/requirements/${encodeURIComponent(id)}`,
    { signal: options.signal },
  );
  const parsed = parseWithFallback(
    raw,
    RequirementRolesEnvelopeSchema,
    { data: { roles: [] } },
    { endpoint: "GET /api/collab/v1/requirements/{id}" },
  );
  return parsed.data.roles;
}
