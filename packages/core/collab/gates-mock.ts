import { ApiError } from "../api/errors";
import type {
  CollabGateApi,
  CollabGateVoteOptions,
  CollabGateWriteOptions,
} from "./gates-api";
import {
  GATE_ACTOR_KINDS,
  GATE_PROOF_TYPES,
  GATE_RECORD_RESULTS,
  GATE_SUBJECT_KINDS,
  GATE_VOTE_RESULTS,
  gateRolePassed,
  gateRoleUsers,
  gateVoteEligibility,
  normalizeGateRecord,
  type CollabGateList,
  type CollabGateListParams,
  type CollabGateSubmitInput,
  type CollabGateVoteInput,
  type GateActor,
  type GateProof,
  type GateRecord,
  type GateRoleState,
  type GateSubmission,
  type GateVote,
} from "./gates";
import type {
  CollabScope,
  CollabTemplateRecord,
  TemplateGate,
} from "./schema";

/**
 * In-memory contract mock for `docs/collab-v1-contract.md` stage gate
 * endpoints (`GET /gates`, `POST /gates`, `GET /gates/{id}`,
 * `POST /gates/{id}/vote`). It implements the documented envelopes, strict
 * request decoding, permission and human-only checks, idempotency, `If-Match`
 * revision conflicts, role resolution blocking (ROLE_UNMAPPED /
 * ROLE_FORBIDDEN), countersign modes, return/reject with re-submission rounds,
 * separation of duties, required evidence and explicit exemption so frontend
 * contract-mock tests can exercise the workbench. It is not a substitute for
 * the real T-11a integration run.
 */

export interface MockCollabGatePermissions {
  canRead: boolean;
  canCreate: boolean;
  canVote: boolean;
}

export interface MockCollabGateOptions {
  records?: GateRecord[];
  permissions?: Partial<MockCollabGatePermissions>;
  actor?: GateActor;
  templates?: CollabTemplateRecord[];
  /** Role key -> resolved human checker UUIDs (project/workspace/tenant binding). */
  roleUsers?: Record<string, string[]>;
  /** Role key -> blocked resolution reason. */
  roleBlocked?: Record<string, "ROLE_UNMAPPED" | "ROLE_FORBIDDEN">;
  /** Stage reported as the next executable stage after a passed gate. */
  nextStage?: string;
}

export interface MockCollabGateCall {
  method: "listGates" | "getGate" | "submitGate" | "voteGate";
  params?: CollabGateListParams;
  id?: string;
  input?: CollabGateSubmitInput | CollabGateVoteInput;
  options?: CollabGateWriteOptions | CollabGateVoteOptions;
}

export interface MockCollabGateApi extends CollabGateApi {
  calls: MockCollabGateCall[];
  records: GateRecord[];
  seed(records: GateRecord[]): void;
  setPermissions(permissions: Partial<MockCollabGatePermissions>): void;
  setActor(actor: GateActor): void;
  /** Simulate another actor changing the record so the next vote hits 409. */
  applyRemoteChange(id: string, patch?: Partial<GateRecord>): GateRecord;
  reset(): void;
}

const MOCK_ACTOR: GateActor = {
  kind: "user",
  id: "00000000-0000-4000-8000-000000000001",
  name: "",
};

const STAGE_PATTERN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/;
const SUBMIT_KEYS = new Set(["scope", "subject", "stage", "proof"]);
const VOTE_KEYS = new Set(["result", "reason", "returnTo", "proof"]);

function traceId(prefix: string): string {
  return `mock-${prefix}-${Date.now().toString(36)}`;
}

function apiError(
  status: number,
  code: string,
  message: string,
  field?: string,
): ApiError {
  const body = {
    code,
    message,
    ...(field ? { field } : {}),
    trace_id: traceId(code.toLowerCase()),
    retryable: code === "RATE_LIMIT" || code === "SYNC_UNAVAILABLE",
  };
  const statusText =
    status === 403
      ? "Forbidden"
      : status === 404
        ? "Not Found"
        : status === 409
          ? "Conflict"
          : status === 422
            ? "Unprocessable Entity"
            : "Bad Request";
  return new ApiError(message, status, statusText, body);
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function nextTimestamp(offsetMs = 0): string {
  return new Date(Date.now() + offsetMs).toISOString();
}

function nextId(counter: number): string {
  return `00000000-0000-4000-8000-${counter.toString(16).padStart(12, "0")}`;
}

function fingerprint(value: unknown): string {
  return JSON.stringify(value ?? null);
}

function scopeCovers(outer: CollabScope, inner: CollabScope): boolean {
  if (outer.tenant_id !== inner.tenant_id) return false;
  if (outer.kind === "tenant") return true;
  if ((outer.workspace_id ?? "") !== (inner.workspace_id ?? "")) return false;
  if (outer.kind === "workspace") return inner.kind !== "tenant";
  return inner.kind === "project" && (outer.project_id ?? "") === (inner.project_id ?? "");
}

function assertScope(scope: unknown): CollabScope {
  if (!scope || typeof scope !== "object" || Array.isArray(scope)) {
    throw apiError(400, "INVALID_FIELD", "scope is required", "scope");
  }
  const value = scope as Record<string, unknown>;
  if (!["tenant", "workspace", "project"].includes(String(value.kind))) {
    throw apiError(400, "INVALID_FIELD", "scope.kind is invalid", "scope.kind");
  }
  if (typeof value.tenant_id !== "string" || !value.tenant_id.trim()) {
    throw apiError(400, "INVALID_FIELD", "scope.tenant_id is required", "scope.tenant_id");
  }
  if (value.kind !== "tenant") {
    if (typeof value.workspace_id !== "string" || !value.workspace_id.trim()) {
      throw apiError(400, "INVALID_FIELD", "scope.workspace_id is required", "scope.workspace_id");
    }
  }
  if (value.kind === "project") {
    if (typeof value.project_id !== "string" || !value.project_id.trim()) {
      throw apiError(400, "INVALID_FIELD", "scope.project_id is required", "scope.project_id");
    }
  }
  return {
    kind: value.kind as CollabScope["kind"],
    tenant_id: value.tenant_id,
    workspace_id:
      value.kind === "tenant" ? null : ((value.workspace_id as string | undefined) ?? null),
    project_id:
      value.kind === "project" ? ((value.project_id as string | undefined) ?? null) : null,
  };
}

function assertProof(proof: unknown): GateProof | null {
  if (proof === undefined || proof === null) return null;
  if (typeof proof !== "object" || Array.isArray(proof)) {
    throw apiError(400, "INVALID_FIELD", "proof must be an object", "proof");
  }
  const value = proof as Record<string, unknown>;
  const allowed = new Set(["type", "ref", "note"]);
  for (const key of Object.keys(value)) {
    if (!allowed.has(key)) {
      throw apiError(400, "INVALID_FIELD", `unknown field proof.${key}`, `proof.${key}`);
    }
  }
  if (!GATE_PROOF_TYPES.includes(String(value.type) as (typeof GATE_PROOF_TYPES)[number])) {
    throw apiError(400, "INVALID_FIELD", "proof.type is invalid", "proof.type");
  }
  if (typeof value.ref !== "string" || !value.ref.trim()) {
    throw apiError(400, "INVALID_FIELD", "proof.ref is required", "proof.ref");
  }
  if (value.note !== undefined && typeof value.note !== "string") {
    throw apiError(400, "INVALID_FIELD", "proof.note must be a string", "proof.note");
  }
  return {
    type: value.type as GateProof["type"],
    ref: value.ref.trim(),
    note: typeof value.note === "string" ? value.note.trim() : "",
  };
}

function assertKnownKeys(value: unknown, allowed: Set<string>): void {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw apiError(400, "INVALID_FIELD", "request body must be an object");
  }
  for (const key of Object.keys(value as Record<string, unknown>)) {
    if (!allowed.has(key)) {
      throw apiError(400, "INVALID_FIELD", `unknown field ${key}`, key);
    }
  }
}

function specificity(scope: CollabScope): number {
  return scope.kind === "project" ? 3 : scope.kind === "workspace" ? 2 : 1;
}

function findGateConfig(
  templates: CollabTemplateRecord[],
  scope: CollabScope,
  stage: string,
): { template: CollabTemplateRecord; gate: TemplateGate } | null {
  const candidates = templates
    .filter((template) => template.state === "active")
    .filter((template) => scopeCovers(template.scope, scope))
    .flatMap((template) => {
      const gate = template.gates.find((item) => item.stage.trim() === stage);
      return gate ? [{ template, gate }] : [];
    })
    .sort((a, b) => {
      const byScope = specificity(b.template.scope) - specificity(a.template.scope);
      if (byScope !== 0) return byScope;
      return b.template.version - a.template.version;
    });
  return candidates[0] ?? null;
}

function emptyRecord(id: string): GateRecord {
  return normalizeGateRecord({
    id,
    scope: { kind: "tenant", tenant_id: "", workspace_id: null, project_id: null },
    subject: { kind: "requirement", id: "" },
    subject_title: "",
    stage: "",
    stage_name: "",
    template_id: "",
    template_version: 0,
    template_rev: 0,
    snapshot: {
      stage: "",
      name: "",
      enabled: true,
      roles: [],
      countersign_mode: "all",
      evidence_required: false,
      allow_exempt: false,
      separation_of_duties: true,
      handover_required: false,
      return_to: "current",
    },
    round: 1,
    result: "pending",
    source: "",
    allow_basis: "",
    roles: [],
    submissions: [],
    submitted_by: null,
    submitted_at: null,
    decided_by: null,
    decided_at: null,
    reason: "",
    opinion: "",
    return_to: "",
    next_stage: "",
    separation_of_duties: true,
    evidence: [],
    rev: 0,
    allowed_actions: [],
    created_at: "",
    updated_at: "",
  });
}

export function createMockCollabGateApi(
  options?: MockCollabGateOptions,
): MockCollabGateApi {
  let permissions: MockCollabGatePermissions = {
    canRead: true,
    canCreate: true,
    canVote: true,
    ...options?.permissions,
  };
  let actor: GateActor = { ...MOCK_ACTOR, ...options?.actor };
  let records: GateRecord[] = (options?.records ?? []).map((record) =>
    normalizeGateRecord(clone(record)),
  );
  const templates: CollabTemplateRecord[] = (options?.templates ?? []).map((record) =>
    clone(record),
  );
  const roleUsers = options?.roleUsers ?? {};
  const roleBlocked = options?.roleBlocked ?? {};
  const nextStage = options?.nextStage ?? "";
  const calls: MockCollabGateCall[] = [];
  const idempotency = new Map<string, { fingerprint: string; recordId: string }>();
  let counter = records.length;

  function requirePermission(action: keyof MockCollabGatePermissions) {
    if (!permissions[action]) {
      throw apiError(403, "DENIED", "You do not have permission for this stage check action.");
    }
  }

  function find(id: string): GateRecord {
    const record = records.find((item) => item.id === id);
    if (!record) throw apiError(404, "NOT_FOUND", "Stage check record not found.");
    return record;
  }

  function eligibilityFor(record: GateRecord) {
    return gateVoteEligibility(record, {
      id: actor.id,
      kind: actor.kind === "agent" ? "agent" : "user",
    });
  }

  function decorate(record: GateRecord): GateRecord {
    const normalized = normalizeGateRecord(clone(record));
    const eligible = eligibilityFor(normalized).allowed;
    return {
      ...normalized,
      allowed_actions: eligible ? ["vote"] : [],
    };
  }

  function replay(key: string | undefined, body: unknown, endpoint: string): GateRecord | null {
    if (!key) return null;
    const existing = idempotency.get(key);
    if (!existing) return null;
    if (existing.fingerprint !== fingerprint(body)) {
      throw apiError(
        409,
        "KEY_REUSED",
        "The idempotency key was reused with different content.",
      );
    }
    const stored = records.find((item) => item.id === existing.recordId);
    if (!stored) {
      throw apiError(409, "KEY_REUSED", `Idempotency replay is unavailable for ${endpoint}.`);
    }
    return decorate(stored);
  }

  function buildRolesFromSnapshot(
    snapshot: TemplateGate,
    record: { result: string; source: string },
  ): GateRoleState[] {
    const stageExempt =
      record.result === "exempt" || record.source === "exempt" || !snapshot.enabled;
    return snapshot.roles.map((rawRole) => {
      const role = rawRole.trim();
      const blocked = roleBlocked[role];
      if (stageExempt) {
        return {
          role,
          users: [] as string[],
          candidates: [] as string[],
          source: "exempt",
          mode: snapshot.countersign_mode,
          exempt: true,
          blocked_reason: null,
          votes: [] as GateVote[],
        };
      }
      if (blocked) {
        return {
          role,
          users: [] as string[],
          candidates: [] as string[],
          source: "none",
          mode: snapshot.countersign_mode,
          exempt: false,
          blocked_reason: blocked,
          votes: [] as GateVote[],
        };
      }
      const users = (roleUsers[role] ?? []).map((user) => user.trim()).filter(Boolean);
      return {
        role,
        users,
        candidates: [],
        source: users.length > 0 ? "project" : "none",
        mode: snapshot.countersign_mode,
        exempt: false,
        blocked_reason: users.length > 0 ? null : "ROLE_UNMAPPED",
        votes: [] as GateVote[],
      };
    });
  }

  const mock: MockCollabGateApi = {
    calls,
    get records() {
      return records;
    },
    seed(next) {
      records = next.map((record) => normalizeGateRecord(clone(record)));
      counter = records.length;
      idempotency.clear();
    },
    setPermissions(next) {
      permissions = { ...permissions, ...next };
    },
    setActor(next) {
      actor = { ...actor, ...next };
    },
    applyRemoteChange(id, patch) {
      const record = find(id);
      const updated: GateRecord = {
        ...clone(record),
        ...(patch ? clone(patch) : {}),
        id: record.id,
        rev: (patch?.rev ?? record.rev) + 1,
        updated_at: nextTimestamp(),
      };
      records = records.map((item) => (item.id === id ? updated : item));
      return clone(updated);
    },
    reset() {
      records = [];
      calls.length = 0;
      idempotency.clear();
      counter = 0;
      permissions = { canRead: true, canCreate: true, canVote: true };
      actor = { ...MOCK_ACTOR };
    },

    async listGates(params: CollabGateListParams): Promise<CollabGateList> {
      calls.push({ method: "listGates", params });
      requirePermission("canRead");
      const view = params.view ?? "all";
      if (!["pending", "all"].includes(view)) {
        throw apiError(400, "INVALID_FIELD", "view must be pending or all", "view");
      }
      if (params.status && !GATE_RECORD_RESULTS.includes(params.status)) {
        throw apiError(400, "INVALID_FIELD", "status is invalid", "status");
      }
      const filtered = records
        .filter((record) => scopeCovers(params.scope, record.scope))
        .filter((record) => (view === "pending" ? record.result === "pending" : true))
        .filter((record) => !params.status || record.result === params.status)
        .filter((record) => !params.stage || record.stage === params.stage)
        .filter((record) => !params.subjectKind || record.subject.kind === params.subjectKind)
        .filter((record) => !params.subjectId || record.subject.id === params.subjectId)
        .sort((a, b) => {
          if (a.updated_at !== b.updated_at) return b.updated_at.localeCompare(a.updated_at);
          return b.id.localeCompare(a.id);
        })
        .map((record) => decorate(record));
      const limit = params.limit && params.limit > 0 ? params.limit : 100;
      const offset = params.cursor ? Number.parseInt(params.cursor, 10) || 0 : 0;
      const page = filtered.slice(offset, offset + limit);
      const nextOffset = offset + limit;
      return {
        items: page,
        next_cursor: nextOffset < filtered.length ? String(nextOffset) : "",
        trace_id: traceId("gates-list"),
      };
    },

    async getGate(id): Promise<GateRecord> {
      calls.push({ method: "getGate", id });
      requirePermission("canRead");
      return decorate(find(id));
    },

    async submitGate(input, writeOptions) {
      calls.push({ method: "submitGate", input, options: writeOptions });
      requirePermission("canCreate");
      assertKnownKeys(input, SUBMIT_KEYS);
      const scope = assertScope(input.scope);
      if (
        !input.subject ||
        typeof input.subject !== "object" ||
        !GATE_SUBJECT_KINDS.includes(input.subject.kind as (typeof GATE_SUBJECT_KINDS)[number]) ||
        typeof input.subject.id !== "string" ||
        !input.subject.id.trim()
      ) {
        throw apiError(400, "INVALID_FIELD", "subject is invalid", "subject");
      }
      const stage = typeof input.stage === "string" ? input.stage.trim() : "";
      if (!stage || !STAGE_PATTERN.test(stage)) {
        throw apiError(400, "INVALID_FIELD", "stage is invalid", "stage");
      }
      const proof = assertProof(input.proof);
      const body = clone({
        scope: input.scope,
        subject: input.subject,
        stage,
        proof: proof ?? undefined,
      });
      const replayed = replay(writeOptions?.idempotencyKey, body, "submitGate");
      if (replayed) return replayed;

      const configured = findGateConfig(templates, scope, stage);
      if (!configured) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "No stage gate is configured for this stage.",
          "stage",
        );
      }
      const { template, gate } = configured;
      const snapshot: TemplateGate = clone(gate);
      const exempt = !snapshot.enabled;
      const priorRounds = records
        .filter(
          (record) =>
            record.subject.kind === input.subject.kind &&
            record.subject.id === input.subject.id &&
            record.stage === stage,
        )
        .map((record) => record.round);
      const round = Math.max(0, ...priorRounds) + 1;
      const now = nextTimestamp();
      counter += 1;
      const id = nextId(counter);
      const base: GateRecord = {
        ...emptyRecord(id),
        scope,
        subject: { kind: input.subject.kind, id: input.subject.id },
        subject_title: "",
        stage,
        stage_name: snapshot.name || stage,
        template_id: template.id,
        template_version: template.version,
        template_rev: template.rev,
        snapshot,
        round,
        result: exempt ? "exempt" : "pending",
        source: exempt ? "exempt" : "",
        allow_basis: exempt ? "exempt" : "",
        roles: [] as GateRoleState[],
        submissions: [] as GateSubmission[],
        submitted_by: { ...actor },
        submitted_at: now,
        decided_by: null,
        decided_at: null,
        reason: "",
        opinion: "",
        return_to: "",
        next_stage: "",
        separation_of_duties: snapshot.separation_of_duties,
        evidence: proof ? [proof] : [],
        rev: 1,
        allowed_actions: [],
        created_at: now,
        updated_at: now,
      };
      base.roles = buildRolesFromSnapshot(snapshot, {
        result: String(base.result),
        source: String(base.source),
      });
      const submission: GateSubmission = {
        id: `${id}-s${round}`,
        round,
        submitted_by: { ...actor },
        submitted_at: now,
        proof: proof ?? undefined,
        proofs: proof ? [proof] : [],
      };
      base.submissions = [submission];
      records = [...records, base];
      if (writeOptions?.idempotencyKey) {
        idempotency.set(writeOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: id,
        });
      }
      return decorate(base);
    },

    async voteGate(id, input, voteOptions) {
      calls.push({ method: "voteGate", id, input, options: voteOptions });
      if (actor.kind === "agent") {
        throw apiError(
          403,
          "HUMAN_REQUIRED",
          "Stage checks must be confirmed by a human checker.",
        );
      }
      requirePermission("canVote");
      assertKnownKeys(input, VOTE_KEYS);
      if (
        !GATE_VOTE_RESULTS.includes(input.result as (typeof GATE_VOTE_RESULTS)[number])
      ) {
        throw apiError(400, "INVALID_FIELD", "result must be pass, return or reject", "result");
      }
      const reason = typeof input.reason === "string" ? input.reason.trim() : "";
      if ((input.result === "return" || input.result === "reject") && !reason) {
        throw apiError(400, "INVALID_FIELD", "reason is required", "reason");
      }
      if (
        input.returnTo !== undefined &&
        input.returnTo !== null &&
        !["current", "previous"].includes(input.returnTo)
      ) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "return_to must be current or previous",
          "return_to",
        );
      }
      const proof = assertProof(input.proof);
      const body = clone({
        result: input.result,
        reason,
        return_to: input.returnTo ?? undefined,
        proof: proof ?? undefined,
      });
      const record = find(id);
      const replayed = replay(voteOptions?.idempotencyKey, body, "voteGate");
      if (replayed) return replayed;
      if (record.rev !== voteOptions.rev) {
        throw apiError(
          409,
          "REV_CONFLICT",
          "The stage check record was changed by someone else.",
          "If-Match",
        );
      }
      const normalized = normalizeGateRecord(clone(record));
      if (normalized.result !== "pending") {
        throw apiError(
          422,
          "INVALID_EDGE",
          `stage check in state "${normalized.result}" cannot be voted on`,
        );
      }
      const blocked = normalized.roles.find((role) => role.blocked_reason);
      if (blocked?.blocked_reason) {
        const code = blocked.blocked_reason === "ROLE_FORBIDDEN" ? "ROLE_FORBIDDEN" : "ROLE_UNMAPPED";
        throw apiError(
          422,
          code,
          code === "ROLE_FORBIDDEN"
            ? "A resolved checker lacks permission for the role action."
            : "A configured role has no human checker mapped.",
        );
      }
      const eligibility = eligibilityFor(normalized);
      if (!eligibility.allowed) {
        switch (eligibility.reason) {
          case "sod":
            throw apiError(
              422,
              "INVALID_FIELD",
              "Submitter cannot check the same stage under separation of duties.",
              "separation_of_duties",
            );
          case "already_voted":
            throw apiError(422, "INVALID_EDGE", "You already voted on this stage check round.");
          case "agent":
            throw apiError(403, "HUMAN_REQUIRED", "Stage checks must be confirmed by a human checker.");
          case "exempt":
          case "finalized":
          default:
            throw apiError(403, "DENIED", "You are not a resolved checker for this stage.");
        }
      }
      const role = normalized.roles.find((item) => item.role === eligibility.role);
      if (!role) {
        throw apiError(403, "DENIED", "You are not a resolved checker for this stage.");
      }
      if (input.result === "pass" && normalized.snapshot.evidence_required) {
        const hasEvidence =
          (proof && proof.ref.trim() !== "") ||
          normalized.evidence.some((item) => item.ref.trim() !== "");
        if (!hasEvidence) {
          throw apiError(
            422,
            "EVIDENCE_REQUIRED",
            "Required proof or evidence is missing.",
            "proof",
          );
        }
      }
      const configReturnTo = normalized.snapshot.return_to;
      const requestedReturnTo = input.returnTo ?? null;
      if (
        input.result === "return" &&
        requestedReturnTo === "previous" &&
        configReturnTo !== "previous"
      ) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "return_to previous is not allowed by this stage gate configuration",
          "return_to",
        );
      }
      const returnTo =
        input.result === "return" ? (requestedReturnTo ?? configReturnTo) : "";
      const now = nextTimestamp();
      const vote: GateVote = {
        actor_id: actor.id,
        actor_kind: "user",
        actor_name: actor.name ?? "",
        role: role.role,
        result: input.result,
        reason,
        return_to: returnTo,
        proof: proof ?? undefined,
        round: normalized.round,
        voted_at: now,
      };
      role.votes = [...role.votes, vote];
      const updated: GateRecord = {
        ...normalized,
        roles: normalized.roles,
        rev: normalized.rev + 1,
        updated_at: now,
        decided_by: actor.id,
        decided_at: now,
      };
      if (input.result === "return") {
        updated.result = "returned";
        updated.return_to = returnTo;
        updated.reason = reason;
        updated.next_stage = "";
      } else if (input.result === "reject") {
        updated.result = "rejected";
        updated.reason = reason;
        updated.next_stage = "";
      } else {
        const allPassed = updated.roles.every((item) =>
          gateRolePassed({ ...updated, result: "pending" }, item),
        );
        if (allPassed) {
          updated.result = "passed";
          updated.next_stage = nextStage;
        }
      }
      records = records.map((item) => (item.id === id ? updated : item));
      if (voteOptions.idempotencyKey) {
        idempotency.set(voteOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: id,
        });
      }
      return decorate(updated);
    },
  };

  return mock;
}

export interface MockGateRecordOptions {
  scope: CollabScope;
  subject?: { kind: "requirement" | "epic" | "story"; id: string };
  stage?: string;
  stageName?: string;
  roles?: GateRecord["roles"];
  snapshot?: Partial<TemplateGate>;
  result?: GateRecord["result"];
  source?: string;
  round?: number;
  submittedBy?: GateActor | null;
  evidence?: GateProof[];
  rev?: number;
  rolesConfig?: string[];
  roleUsers?: Record<string, string[]>;
  roleBlocked?: Record<string, "ROLE_UNMAPPED" | "ROLE_FORBIDDEN">;
  separationOfDuties?: boolean;
  allowedActions?: string[];
}

/** Build a normalized gate record for seeding mocks; not used in production paths. */
export function mockGateRecord(
  id: string,
  options: MockGateRecordOptions,
): GateRecord {
  const stage = options.stage ?? "arch_review";
  const snapshot: TemplateGate = {
    stage,
    name: options.stageName ?? "Architecture review",
    enabled: true,
    roles: options.rolesConfig ?? (options.roles ?? []).map((role) => role.role),
    countersign_mode: "all",
    evidence_required: false,
    allow_exempt: false,
    separation_of_duties: options.separationOfDuties ?? true,
    handover_required: false,
    return_to: "current",
    ...(options.snapshot ?? {}),
  };
  const result = options.result ?? "pending";
  const roles: GateRecord["roles"] =
    options.roles ??
    snapshot.roles.map((role) => {
      const users = options.roleUsers?.[role] ?? [];
      const blocked = options.roleBlocked?.[role] ?? null;
      const exempt = result === "exempt" || !snapshot.enabled;
      return {
        role,
        users,
        candidates: [],
        source: exempt ? "exempt" : blocked ? "none" : users.length > 0 ? "project" : "none",
        mode: snapshot.countersign_mode,
        exempt,
        blocked_reason: exempt ? null : blocked ?? (users.length > 0 ? null : "ROLE_UNMAPPED"),
        votes: [],
      };
    });
  const now = "2026-01-01T00:00:00.000Z";
  return normalizeGateRecord({
    id,
    scope: options.scope,
    subject: options.subject ?? {
      kind: "requirement",
      id: "00000000-0000-4000-8000-000000000111",
    },
    subject_title: "",
    stage,
    stage_name: snapshot.name,
    template_id: "00000000-0000-4000-8000-000000000555",
    template_version: 1,
    template_rev: 1,
    snapshot,
    round: options.round ?? 1,
    result,
    source: options.source ?? (result === "exempt" ? "exempt" : ""),
    allow_basis: result === "exempt" ? "exempt" : "",
    roles,
    submissions:
      options.submittedBy === null
        ? []
        : [
            {
              id: `${id}-s1`,
              round: options.round ?? 1,
              submitted_by: options.submittedBy ?? {
                kind: "agent",
                id: "00000000-0000-4000-8000-000000000777",
                name: "Dev Agent",
              },
              submitted_at: now,
              proofs: options.evidence ?? [],
            },
          ],
    submitted_by:
      options.submittedBy === null
        ? null
        : (options.submittedBy ?? {
            kind: "agent",
            id: "00000000-0000-4000-8000-000000000777",
            name: "Dev Agent",
          }),
    submitted_at: options.submittedBy === null ? null : now,
    decided_by: null,
    decided_at: null,
    reason: "",
    opinion: "",
    return_to: "",
    next_stage: result === "passed" ? "development" : "",
    separation_of_duties: snapshot.separation_of_duties,
    evidence: options.evidence ?? [],
    rev: options.rev ?? 1,
    allowed_actions: options.allowedActions ?? [],
    created_at: now,
    updated_at: now,
  });
}

/** Unused helper kept next to the mock to mirror role helpers. */
export function mockGateRoleUsers(role: GateRoleState): string[] {
  return gateRoleUsers(role);
}

export { GATE_ACTOR_KINDS };
