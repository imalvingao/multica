import { z } from "zod";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import { createIdempotencyKey, COLLAB_API_BASE } from "./api";
import {
  AcceptanceEnvelopeSchema,
  AcceptanceListSchema,
  AcceptanceRecordSchema,
  normalizeAcceptanceRecord,
  parseAcceptanceRecord,
  type AcceptanceList,
  type AcceptanceProof,
  type AcceptanceRecord,
  type CollabAcceptanceCreateInput,
  type CollabAcceptanceDecideInput,
  type CollabAcceptanceListParams,
} from "./acceptances";
import { stringList, type CollabScope } from "./schema";

export interface CollabAcceptanceWriteOptions {
  idempotencyKey?: string;
}

export interface CollabAcceptanceDecideOptions extends CollabAcceptanceWriteOptions {
  /** Current record revision; sent as `If-Match` per contract §4/§6.12. */
  rev: number;
}

export interface CollabAcceptanceApi {
  listAcceptances(
    params: CollabAcceptanceListParams,
    signal?: AbortSignal,
  ): Promise<AcceptanceList>;
  getAcceptance(id: string): Promise<AcceptanceRecord>;
  /** `POST /acceptances`: create a pending acceptance round. */
  createAcceptance(
    input: CollabAcceptanceCreateInput,
    options?: CollabAcceptanceWriteOptions,
  ): Promise<AcceptanceRecord>;
  /** `POST /acceptances/{id}/decide`: passed, returned or rejected (human only). */
  decideAcceptance(
    id: string,
    input: CollabAcceptanceDecideInput,
    options: CollabAcceptanceDecideOptions,
  ): Promise<AcceptanceRecord>;
}

function withQuery(path: string, params?: object): string {
  if (!params) return path;
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params) as [
    string,
    string | number | undefined | null,
  ][]) {
    if (value === undefined || value === null || value === "") continue;
    search.set(key, String(value));
  }
  const query = search.toString();
  return query ? `${path}?${query}` : path;
}

function encodeScope(scope: CollabScope): Record<string, string> {
  const out: Record<string, string> = {
    kind: scope.kind,
    tenant_id: scope.tenant_id,
  };
  if (scope.kind !== "tenant" && scope.workspace_id) out.workspace_id = scope.workspace_id;
  if (scope.kind === "project" && scope.project_id) out.project_id = scope.project_id;
  return out;
}

function serializeProof(
  proof: AcceptanceProof | null | undefined,
): Record<string, string> | undefined {
  if (!proof || !proof.ref.trim()) return undefined;
  const out: Record<string, string> = { type: proof.type, ref: proof.ref.trim() };
  const note = proof.note?.trim();
  if (note) out.note = note;
  return out;
}

function serializeValues<T extends string>(
  value: T | T[] | undefined,
): string | undefined {
  if (!value) return undefined;
  if (Array.isArray(value)) {
    const values = value.filter(Boolean);
    return values.length > 0 ? values.join(",") : undefined;
  }
  return value;
}

function acceptancePath(id: string): string {
  return `${COLLAB_API_BASE}/acceptances/${encodeURIComponent(id)}`;
}

function fromEnvelope(raw: unknown, endpoint: string): AcceptanceRecord {
  let envelope;
  try {
    envelope = AcceptanceEnvelopeSchema.parse(raw);
  } catch (err) {
    throw new Error(
      `Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
  const record = normalizeAcceptanceRecord(envelope.data);
  return {
    ...record,
    allowed_actions:
      envelope.allowed_actions.length > 0
        ? envelope.allowed_actions
        : record.allowed_actions,
  };
}

const DecisionEnvelopeSchema = z
  .object({
    data: z.unknown(),
    allowed_actions: stringList,
    trace_id: z.string().optional(),
  })
  .loose();

/**
 * `POST /acceptances/{id}/decide` returns an `AcceptanceDecisionView`:
 * `data.acceptance` carries the updated record while top-level decision
 * fields repeat result/round/actual acceptor/source. Accept a plain
 * `AcceptanceView` or `AcceptanceDecisionView` directly under `data` too.
 */
function fromDecisionEnvelope(raw: unknown, endpoint: string): AcceptanceRecord {
  let envelope: z.infer<typeof DecisionEnvelopeSchema>;
  try {
    envelope = DecisionEnvelopeSchema.parse(raw);
  } catch (err) {
    throw new Error(
      `Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
  if (!envelope.data || typeof envelope.data !== "object" || Array.isArray(envelope.data)) {
    throw new Error(`Malformed response from ${endpoint}: data must be an object`);
  }
  const data = envelope.data as Record<string, unknown>;
  const nested = data.acceptance;
  const source =
    nested && typeof nested === "object" && !Array.isArray(nested)
      ? { ...(data as Record<string, unknown>), ...(nested as Record<string, unknown>) }
      : data;
  const record = parseAcceptanceRecord(source);
  return {
    ...record,
    allowed_actions:
      envelope.allowed_actions.length > 0
        ? envelope.allowed_actions
        : record.allowed_actions,
  };
}

export const collabAcceptanceApi: CollabAcceptanceApi = {
  async listAcceptances(params, signal) {
    const query = withQuery(`${COLLAB_API_BASE}/acceptances`, {
      scope_kind: params.scope.kind,
      tenant_id: params.scope.tenant_id,
      workspace_id: params.scope.kind === "tenant" ? undefined : params.scope.workspace_id,
      project_id: params.scope.kind === "project" ? params.scope.project_id : undefined,
      view: params.view ?? "all",
      status: serializeValues(params.status),
      kind: serializeValues(params.kind),
      subject_kind: params.subjectKind,
      subject_id: params.subjectId,
      key: params.key,
      limit: params.limit,
      cursor: params.cursor,
    });
    const raw = await api.request(
      query,
      signal ? { method: "GET", signal } : { method: "GET" },
    );
    const parsed = parseWithFallback<AcceptanceList>(
      raw,
      AcceptanceListSchema,
      { items: [], next_cursor: "", trace_id: "" },
      { endpoint: "GET /api/collab/v1/acceptances" },
    );
    return {
      ...parsed,
      items: parsed.items.map((item) => normalizeAcceptanceRecord(item)),
    };
  },

  async getAcceptance(id) {
    const raw = await api.request(acceptancePath(id), { method: "GET" });
    const fallbackRaw = AcceptanceRecordSchema.parse({ id });
    const fallback: {
      data: AcceptanceRecord;
      allowed_actions: string[];
      trace_id: string;
    } = {
      data: normalizeAcceptanceRecord(fallbackRaw),
      allowed_actions: [],
      trace_id: "",
    };
    const envelope = parseWithFallback(
      raw,
      AcceptanceEnvelopeSchema,
      fallback,
      { endpoint: "GET /api/collab/v1/acceptances/{id}" },
    );
    const record = normalizeAcceptanceRecord(envelope.data);
    return {
      ...record,
      allowed_actions:
        envelope.allowed_actions.length > 0
          ? envelope.allowed_actions
          : record.allowed_actions,
    };
  },

  async createAcceptance(input, options) {
    const endpoint = "POST /api/collab/v1/acceptances";
    const body: Record<string, unknown> = {
      scope: encodeScope(input.scope),
      subject: { kind: input.subject.kind, id: input.subject.id.trim() },
    };
    if (input.key?.trim()) body.key = input.key.trim();
    if (input.kind) body.kind = input.kind;
    if (input.name?.trim()) body.name = input.name.trim();
    if (input.criteria?.trim()) body.criteria = input.criteria.trim();
    if (input.assignee?.trim()) body.assignee = input.assignee.trim();
    if (input.assignees && input.assignees.length > 0) {
      body.assignees = input.assignees.map((id) => id.trim()).filter(Boolean);
    }
    if (input.roles && input.roles.length > 0) {
      body.roles = input.roles.map((role) => role.trim()).filter(Boolean);
    }
    const proof = serializeProof(input.proof);
    if (proof) body.proof = proof;
    const raw = await api.request(`${COLLAB_API_BASE}/acceptances`, {
      method: "POST",
      headers: {
        "Idempotency-Key": options?.idempotencyKey ?? createIdempotencyKey(),
      },
      body: JSON.stringify(body),
    });
    return fromEnvelope(raw, endpoint);
  },

  async decideAcceptance(id, input, options) {
    const endpoint = `POST /api/collab/v1/acceptances/${id}/decide`;
    const body: Record<string, unknown> = { result: input.result };
    if (input.reason?.trim()) body.reason = input.reason.trim();
    if (input.opinion?.trim()) body.opinion = input.opinion.trim();
    const proof = serializeProof(input.proof);
    if (proof) body.proof = proof;
    const raw = await api.request(`${acceptancePath(id)}/decide`, {
      method: "POST",
      headers: {
        "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        "If-Match": String(options.rev),
      },
      body: JSON.stringify(body),
    });
    return fromDecisionEnvelope(raw, endpoint);
  },
};
