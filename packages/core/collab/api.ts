import { api } from "../api";
import { parseWithFallback } from "../api/schema";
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

/**
 * Collaboration API v0.1 adapter for the handover slice.
 *
 * Base path, envelopes, required headers (`Idempotency-Key` on writes,
 * `If-Match` on resource writes) and query naming follow
 * `docs/collab-v1-contract.md` (T-00b, contract v0.1).
 */
export const COLLAB_API_BASE = "/api/collab/v1";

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

function parseWrite<T>(
  raw: unknown,
  schema: { parse: (value: unknown) => T },
  endpoint: string,
): T {
  try {
    return schema.parse(raw);
  } catch (err) {
    throw new Error(
      `Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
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
