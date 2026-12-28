import { z } from "zod";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import { createIdempotencyKey, COLLAB_API_BASE } from "./api";
import {
  CollabGateEnvelopeSchema,
  CollabGateListSchema,
  GateRecordSchema,
  normalizeGateRecord,
  parseGateRecord,
  type CollabGateList,
  type CollabGateListParams,
  type CollabGateReopenInput,
  type CollabGateSubmitInput,
  type CollabGateVoteInput,
  type GateProof,
  type GateRecord,
} from "./gates";
import { stringList, type CollabScope } from "./schema";

export interface CollabGateWriteOptions {
  idempotencyKey?: string;
}

export interface CollabGateVoteOptions extends CollabGateWriteOptions {
  /** Current record revision; sent as `If-Match` per contract §4/§6.11. */
  rev: number;
}

export interface CollabGateApi {
  listGates(params: CollabGateListParams, signal?: AbortSignal): Promise<CollabGateList>;
  getGate(id: string): Promise<GateRecord>;
  /** `POST /gates`: submit stage deliverables (humans and agents may submit). */
  submitGate(
    input: CollabGateSubmitInput,
    options?: CollabGateWriteOptions,
  ): Promise<GateRecord>;
  /** `POST /gates/{id}/vote`: pass, return or reject (human only). */
  voteGate(
    id: string,
    input: CollabGateVoteInput,
    options: CollabGateVoteOptions,
  ): Promise<GateRecord>;
  /** `POST /gates/{id}/reopen`: explicit reopen of the latest paused round. */
  reopenGate(
    id: string,
    input: CollabGateReopenInput | undefined,
    options: CollabGateVoteOptions,
  ): Promise<GateRecord>;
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

function serializeProof(proof: GateProof | null | undefined): Record<string, string> | undefined {
  if (!proof || !proof.ref.trim()) return undefined;
  const out: Record<string, string> = { type: proof.type, ref: proof.ref.trim() };
  const note = proof.note?.trim();
  if (note) out.note = note;
  return out;
}

function gatePath(id: string): string {
  return `${COLLAB_API_BASE}/gates/${encodeURIComponent(id)}`;
}

function fromEnvelope(raw: unknown, endpoint: string): GateRecord {
  let envelope;
  try {
    envelope = CollabGateEnvelopeSchema.parse(raw);
  } catch (err) {
    throw new Error(
      `Malformed response from ${endpoint}: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
  const record = normalizeGateRecord(envelope.data);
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
 * `POST /gates/{id}/vote` returns a GateDecisionView: `data.gate` carries the
 * updated gate record while top-level decision fields repeat result/round/etc.
 * Older servers returned the gate directly under `data`; accept that fallback.
 */
function fromDecisionEnvelope(raw: unknown, endpoint: string): GateRecord {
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
  const gate = data.gate;
  if (gate && typeof gate === "object" && !Array.isArray(gate)) {
    const record = normalizeGateRecord(GateRecordSchema.parse(gate));
    return {
      ...record,
      allowed_actions:
        envelope.allowed_actions.length > 0
          ? envelope.allowed_actions
          : record.allowed_actions,
    };
  }
  const record = normalizeGateRecord(GateRecordSchema.parse(data));
  return {
    ...record,
    allowed_actions:
      envelope.allowed_actions.length > 0
        ? envelope.allowed_actions
        : record.allowed_actions,
  };
}

function serializeStatus(
  status: CollabGateListParams["status"],
): string | undefined {
  if (!status) return undefined;
  if (Array.isArray(status)) {
    const values = status.filter(Boolean);
    return values.length > 0 ? values.join(",") : undefined;
  }
  return status;
}

export const collabGateApi: CollabGateApi = {
  async listGates(params, signal) {
    const query = withQuery(`${COLLAB_API_BASE}/gates`, {
      scope_kind: params.scope.kind,
      tenant_id: params.scope.tenant_id,
      workspace_id: params.scope.kind === "tenant" ? undefined : params.scope.workspace_id,
      project_id: params.scope.kind === "project" ? params.scope.project_id : undefined,
      view: params.view ?? "all",
      status: serializeStatus(params.status),
      stage: params.stage,
      subject_kind: params.subjectKind,
      subject_id: params.subjectId,
      limit: params.limit,
      cursor: params.cursor,
    });
    const raw = await api.request(
      query,
      signal ? { method: "GET", signal } : { method: "GET" },
    );
    const parsed = parseWithFallback<CollabGateList>(
      raw,
      CollabGateListSchema,
      { items: [], next_cursor: "", trace_id: "" },
      { endpoint: "GET /api/collab/v1/gates" },
    );
    return {
      ...parsed,
      items: parsed.items.map((item) => normalizeGateRecord(item)),
    };
  },

  async getGate(id) {
    const raw = await api.request(gatePath(id), { method: "GET" });
    const fallbackRaw = GateRecordSchema.parse({ id });
    const fallback: { data: GateRecord; allowed_actions: string[]; trace_id: string } = {
      data: normalizeGateRecord(fallbackRaw),
      allowed_actions: [],
      trace_id: "",
    };
    const envelope = parseWithFallback(
      raw,
      CollabGateEnvelopeSchema,
      fallback,
      { endpoint: "GET /api/collab/v1/gates/{id}" },
    );
    const record = normalizeGateRecord(envelope.data);
    return {
      ...record,
      allowed_actions:
        envelope.allowed_actions.length > 0
          ? envelope.allowed_actions
          : record.allowed_actions,
    };
  },

  async submitGate(input, options) {
    const endpoint = "POST /api/collab/v1/gates";
    const body: Record<string, unknown> = {
      scope: encodeScope(input.scope),
      subject: { kind: input.subject.kind, id: input.subject.id.trim() },
      stage: input.stage.trim(),
    };
    const proof = serializeProof(input.proof);
    if (proof) body.proof = proof;
    const executor = input.actualExecutorUserId?.trim();
    if (executor) body.actual_executor_user_id = executor;
    const raw = await api.request(`${COLLAB_API_BASE}/gates`, {
      method: "POST",
      headers: {
        "Idempotency-Key": options?.idempotencyKey ?? createIdempotencyKey(),
      },
      body: JSON.stringify(body),
    });
    return fromEnvelope(raw, endpoint);
  },

  async voteGate(id, input, options) {
    const endpoint = `POST /api/collab/v1/gates/${id}/vote`;
    const body: Record<string, unknown> = { result: input.result };
    if (input.reason?.trim()) body.reason = input.reason.trim();
    if (input.returnTo) body.return_to = input.returnTo;
    const proof = serializeProof(input.proof);
    if (proof) body.proof = proof;
    const raw = await api.request(`${gatePath(id)}/vote`, {
      method: "POST",
      headers: {
        "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        "If-Match": String(options.rev),
      },
      body: JSON.stringify(body),
    });
    return fromDecisionEnvelope(raw, endpoint);
  },

  async reopenGate(id, input, options) {
    const endpoint = `POST /api/collab/v1/gates/${id}/reopen`;
    const body: Record<string, unknown> = {};
    const proof = serializeProof(input?.proof);
    if (proof) body.proof = proof;
    const executor = input?.actualExecutorUserId?.trim();
    if (executor) body.actual_executor_user_id = executor;
    const raw = await api.request(`${gatePath(id)}/reopen`, {
      method: "POST",
      headers: {
        "Idempotency-Key": options.idempotencyKey ?? createIdempotencyKey(),
        "If-Match": String(options.rev),
      },
      body: JSON.stringify(body),
    });
    return fromEnvelope(raw, endpoint);
  },
};

export { parseGateRecord };
