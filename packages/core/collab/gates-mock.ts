import { ApiError } from "../api/errors";
import type {
  CollabGateApi,
  CollabGateVoteOptions,
  CollabGateWriteOptions,
} from "./gates-api";
import {
  GATE_ACTOR_KINDS,
  GATE_EXEMPT_BASIS,
  GATE_PROOF_TYPES,
  GATE_RECORD_RESULTS,
  GATE_SOD_OVERRIDE_BASIS,
  GATE_SUBJECT_KINDS,
  GATE_VOTE_RESULTS,
  GateRecordSchema,
  gateIsPending,
  gateRoleUsers,
  gateVoteEligibility,
  normalizeGateRecord,
  type CollabGateList,
  type CollabGateListParams,
  type CollabGateReopenInput,
  type CollabGateSubmitInput,
  type CollabGateVoteInput,
  type GateActor,
  type GateConfigSnapshot,
  type GateListView,
  type GateProof,
  type GateRecord,
  type GateRoleState,
  type GateRosterRole,
  type GateSubjectKind,
  type GateVote,
} from "./gates";
import type {
  CollabScope,
  CollabTemplateRecord,
  GateCountersignMode,
  TemplateGate,
} from "./schema";

/**
 * In-memory contract mock for `docs/collab-v1-contract.md` §6.11 stage gate
 * endpoints (`GET /gates`, `POST /gates`, `GET /gates/{id}`,
 * `POST /gates/{id}/vote`, `POST /gates/{id}/reopen`). It mirrors the T-11a
 * server semantics: frozen templates, enabled stage order, explicit whole-gate
 * exemption after evidence validation, role resolution errors, countersign
 * modes per role group, sequential order (including return/reject), SoD based
 * on `actual_executor_user_id`, pause/reopen, and decision/return superseding.
 * It is not a substitute for the live T-11a integration run.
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
  /** Role key -> resolution outcome error. */
  roleBlocked?: Record<string, "ROLE_UNMAPPED" | "ROLE_FORBIDDEN">;
  /** Role key -> resolution source label. */
  roleSources?: Record<string, string>;
  /** Legacy fallback next stage when a template has no later enabled stage. */
  nextStage?: string;
  /** Effective user attribution for agent principals (audit/notifications only). */
  effectiveUserId?: string;
}

export interface MockCollabGateCall {
  method: "listGates" | "getGate" | "submitGate" | "voteGate" | "reopenGate";
  params?: CollabGateListParams;
  id?: string;
  input?: CollabGateSubmitInput | CollabGateVoteInput | CollabGateReopenInput;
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

const UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const SUBMIT_KEYS = new Set([
  "scope",
  "subject",
  "stage",
  "proof",
  "actualExecutorUserId",
]);
const VOTE_KEYS = new Set(["result", "reason", "returnTo", "proof"]);
const REOPEN_KEYS = new Set(["proof", "actualExecutorUserId"]);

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

function invalidEdge(message: string): ApiError {
  return apiError(422, "INVALID_EDGE", message);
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

function canonicalUuid(value: string): boolean {
  return UUID_PATTERN.test(value) && value === value.toLowerCase();
}

function dedupe(values: string[]): string[] {
  return [...new Set(values.map((value) => value.trim()).filter(Boolean))];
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
  const target = stage.trim();
  const candidates = templates
    .filter((template) => template.state === "active")
    .filter((template) => scopeCovers(template.scope, scope))
    .flatMap((template) => {
      const gate = template.gates.find((item) => item.stage.trim() === target);
      return gate ? [{ template, gate }] : [];
    })
    .sort((a, b) => {
      const byScope = specificity(b.template.scope) - specificity(a.template.scope);
      if (byScope !== 0) return byScope;
      return b.template.version - a.template.version;
    });
  return candidates[0] ?? null;
}

function snapshotFor(
  template: CollabTemplateRecord,
  gate: TemplateGate,
): GateConfigSnapshot {
  const stageOrder = dedupe(
    template.gates
      .filter((item) => item.enabled !== false)
      .map((item) => item.stage),
  );
  return {
    stage: gate.stage.trim(),
    name: gate.name.trim() || gate.stage.trim(),
    enabled: gate.enabled !== false,
    roles: dedupe(gate.roles),
    countersign_mode: gate.countersign_mode,
    evidence_required: gate.evidence_required,
    allow_exempt: gate.allow_exempt,
    separation_of_duties: gate.separation_of_duties,
    handover_required: gate.handover_required,
    return_to: gate.return_to,
    stage_order: stageOrder,
  };
}

function nextExecutableStage(
  snapshot: GateConfigSnapshot,
  status: string,
  returnTo: string,
  fallback = "",
): string {
  const order =
    snapshot.stage_order.length > 0 ? snapshot.stage_order : [snapshot.stage];
  const current = snapshot.stage;
  const idx = order.indexOf(current);
  switch (status) {
    case "passed":
    case "exempt": {
      if (idx >= 0 && idx + 1 < order.length) return order[idx + 1]!;
      return fallback;
    }
    case "returned":
      if (returnTo === "previous" && idx > 0) return order[idx - 1]!;
      return current;
    case "rejected":
    default:
      return current;
  }
}

function supersededStages(
  snapshot: GateConfigSnapshot,
  returnedStage: string,
  currentStage: string,
): string[] {
  if (!returnedStage || returnedStage === currentStage) return [];
  const order = snapshot.stage_order;
  const start = order.indexOf(returnedStage);
  if (start < 0) return [];
  return order.slice(start).filter((stage) => stage !== currentStage);
}

function roleGroupSatisfied(
  users: string[],
  mode: GateCountersignMode,
  votes: GateVote[],
): boolean {
  if (users.length === 0) return false;
  const hasPass = (user: string) =>
    votes.some((vote) => vote.actor_id === user && vote.result === "pass");
  if (mode === "any") return users.some((user) => hasPass(user));
  return users.every((user) => hasPass(user));
}

function countersignSatisfied(
  roster: GateRosterRole[],
  mode: GateCountersignMode,
  votes: GateVote[],
): boolean {
  if (roster.length === 0) return false;
  return roster.every((role) => roleGroupSatisfied(role.users, mode, votes));
}

function checkerVoted(votes: GateVote[], actorId: string): boolean {
  return votes.some((vote) => vote.actor_id === actorId);
}

function checkerSequentialReady(
  roster: GateRosterRole[],
  mode: GateCountersignMode,
  actorId: string,
  votes: GateVote[],
): boolean {
  if (mode !== "sequential") return true;
  let member = false;
  for (const role of roster) {
    if (!role.users.includes(actorId)) continue;
    member = true;
    const next = role.users.find((user) => !checkerVoted(votes, user));
    if (next !== actorId) return false;
  }
  return member;
}

function rosterSatisfiable(
  snapshot: GateConfigSnapshot,
  roster: GateRosterRole[],
  executor: string,
): void {
  if (snapshot.separation_of_duties && executor) {
    for (const role of roster) {
      let eligible = 0;
      let containsExec = false;
      for (const user of role.users) {
        if (user === executor) containsExec = true;
        else eligible += 1;
      }
      if (snapshot.countersign_mode === "any") {
        if (eligible === 0) {
          throw invalidEdge(
            "检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任",
          );
        }
      } else if (containsExec || eligible === 0) {
        throw invalidEdge(
          "检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任",
        );
      }
    }
  }
  if (snapshot.countersign_mode === "sequential") {
    const nodes = new Set<string>();
    const adj = new Map<string, string[]>();
    const indegree = new Map<string, number>();
    for (const role of roster) {
      for (const user of role.users) {
        nodes.add(user);
        if (!indegree.has(user)) indegree.set(user, 0);
      }
      for (let index = 0; index + 1 < role.users.length; index += 1) {
        const from = role.users[index]!;
        const to = role.users[index + 1]!;
        if (!from || !to || from === to) continue;
        adj.set(from, [...(adj.get(from) ?? []), to]);
        indegree.set(to, (indegree.get(to) ?? 0) + 1);
      }
    }
    const queue = [...nodes].filter((node) => (indegree.get(node) ?? 0) === 0);
    let processed = 0;
    while (queue.length > 0) {
      const node = queue.pop()!;
      processed += 1;
      for (const next of adj.get(node) ?? []) {
        const deg = (indegree.get(next) ?? 0) - 1;
        indegree.set(next, deg);
        if (deg === 0) queue.push(next);
      }
    }
    if (processed < nodes.size) {
      throw invalidEdge("stage gate sequential role order is not jointly satisfiable");
    }
  }
}

function buildRecord(raw: Record<string, unknown>): GateRecord {
  return normalizeGateRecord(GateRecordSchema.parse(raw));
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
  const roleSources = options?.roleSources ?? {};
  const nextStageFallback = options?.nextStage ?? "";
  const effectiveUserId = options?.effectiveUserId ?? "";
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

  function actorId(): string {
    return actor.id.trim();
  }

  function submittedByUserFor(nextActor: GateActor): string {
    if (nextActor.kind === "agent") return effectiveUserId.trim();
    return nextActor.id.trim();
  }

  function eligibilityFor(record: GateRecord) {
    return gateVoteEligibility(record, {
      id: actor.id,
      kind: actor.kind === "agent" ? "agent" : "user",
    });
  }

  function decorate(record: GateRecord): GateRecord {
    const normalized = normalizeGateRecord(clone(record));
    if (normalized.status === "paused") {
      return {
        ...normalized,
        allowed_actions: permissions.canCreate ? ["reopen"] : [],
      };
    }
    const eligible = eligibilityFor(normalized).allowed;
    return {
      ...normalized,
      allowed_actions: eligible && permissions.canVote ? ["vote"] : [],
    };
  }

  function listItem(record: GateRecord): GateRecord {
    return { ...normalizeGateRecord(clone(record)), allowed_actions: [] };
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

  function resolveRoster(snapshot: GateConfigSnapshot): GateRosterRole[] {
    if (snapshot.roles.length === 0) {
      throw apiError(
        422,
        "ROLE_UNMAPPED",
        "角色未分配：stage gate has no configured check roles",
      );
    }
    const roster: GateRosterRole[] = [];
    for (const rawRole of snapshot.roles) {
      const role = rawRole.trim();
      if (!role) continue;
      const blocked = roleBlocked[role];
      if (blocked === "ROLE_FORBIDDEN") {
        throw apiError(
          422,
          "ROLE_FORBIDDEN",
          `checker lacks human gate.vote permission for role "${role}"`,
        );
      }
      if (blocked === "ROLE_UNMAPPED") {
        throw apiError(
          422,
          "ROLE_UNMAPPED",
          `角色未分配：role "${role}" has no eligible checker`,
        );
      }
      const users = dedupe(roleUsers[role] ?? []);
      if (users.length === 0) {
        throw apiError(
          422,
          "ROLE_UNMAPPED",
          `角色未分配：role "${role}" has no eligible checker`,
        );
      }
      roster.push({
        role,
        users,
        source: roleSources[role] ?? "project",
        mode: snapshot.countersign_mode,
        policy_rev: 1,
      });
    }
    if (roster.length === 0) {
      throw apiError(
        422,
        "ROLE_UNMAPPED",
        "角色未分配：stage gate resolved no eligible checker",
      );
    }
    return roster;
  }

  function resolveSubmitExecutor(rawExecutor: string | undefined): string {
    const raw = (rawExecutor ?? "").trim();
    if (actor.kind === "agent") {
      if (!raw) return "";
      if (!canonicalUuid(raw)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "actual_executor_user_id must be a canonical UUID",
          "actual_executor_user_id",
        );
      }
      return raw;
    }
    const human = actor.id.trim();
    if (!UUID_PATTERN.test(human)) {
      throw apiError(400, "INVALID_FIELD", "submitter user id is required");
    }
    const canonicalHuman = human.toLowerCase();
    if (raw) {
      if (!canonicalUuid(raw)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "actual_executor_user_id must be a canonical UUID",
          "actual_executor_user_id",
        );
      }
      if (raw !== canonicalHuman) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "actual_executor_user_id is only valid for agent submissions",
          "actual_executor_user_id",
        );
      }
    }
    return canonicalHuman;
  }

  function latestByStage(subjectId: string, tenantId: string): Map<string, GateRecord> {
    const map = new Map<string, GateRecord>();
    for (const record of records) {
      if (record.scope.tenant_id !== tenantId) continue;
      if (record.subject.kind !== "requirement" || record.subject.id !== subjectId) {
        continue;
      }
      const current = map.get(record.stage);
      if (!current || record.round > current.round) map.set(record.stage, record);
    }
    return map;
  }

  function checkPriorStages(
    snapshot: GateConfigSnapshot,
    byStage: Map<string, GateRecord>,
  ): void {
    const order = snapshot.stage_order;
    for (const candidate of order) {
      if (candidate === snapshot.stage) break;
      const latest = byStage.get(candidate);
      if (!latest || (latest.status !== "passed" && latest.status !== "exempt")) {
        throw invalidEdge(`prior stage gate "${candidate}" has not passed; 前序阶段尚未通过`);
      }
    }
  }

  function makeSubmissionRecord(args: {
    id: string;
    scope: CollabScope;
    subjectId: string;
    snapshot: GateConfigSnapshot;
    template: { id: string; version: number; rev: number } | null;
    status: "pending" | "exempt";
    source: "votes" | "exempt";
    basis: string;
    roster: GateRosterRole[];
    proof: GateProof | null;
    actualExecutor: string;
    round: number;
    previousGateId: string;
    now: string;
  }): GateRecord {
    const {
      id,
      scope,
      subjectId,
      snapshot,
      template,
      status,
      source,
      basis,
      roster,
      proof,
      actualExecutor,
      round,
      previousGateId,
      now,
    } = args;
    const exempt = status === "exempt";
    const nextStage = nextExecutableStage(
      snapshot,
      status,
      "",
      nextStageFallback,
    );
    const record = buildRecord({
      id,
      scope,
      rev: 1,
      subject: { kind: "requirement", id: subjectId },
      stage: snapshot.stage,
      name: snapshot.name,
      stage_name: snapshot.name,
      template_id: template?.id ?? "",
      template_version: template?.version ?? 0,
      template_rev: template?.rev ?? 0,
      status,
      result: status,
      config: snapshot,
      snapshot,
      roster,
      checkers: roster.flatMap((role) => role.users),
      votes: [],
      proof: proof ?? undefined,
      submitted_by: { ...actor },
      submitted_by_kind: actor.kind,
      submitted_by_user: submittedByUserFor(actor) || null,
      actual_executor_user_id: actualExecutor || null,
      source,
      basis,
      allow_basis: basis,
      exempt,
      round,
      previous_gate_id: previousGateId || null,
      return_to: "",
      returned_stage: "",
      next_executable_stage: nextStage,
      next_stage: nextStage,
      outcome_reason: "",
      reason: "",
      decided_by: null,
      decided_at: null,
      created_by: actor.id,
      updated_by: actor.id,
      created_at: now,
      updated_at: now,
      allowed_actions: [],
      submissions: [],
      roles: [],
      evidence: [],
      separation_of_duties: snapshot.separation_of_duties,
    });
    return record;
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
      const updated: GateRecord = normalizeGateRecord({
        ...clone(record),
        ...(patch ? clone(patch) : {}),
        id: record.id,
        rev: (patch?.rev ?? record.rev) + 1,
        updated_at: nextTimestamp(),
      });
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
      const view = (params.view ?? "all") as GateListView;
      if (!["to_me", "pending", "all", "submitted"].includes(view)) {
        throw apiError(400, "INVALID_FIELD", "view must be all, pending, to_me or submitted", "view");
      }
      const statuses = params.status
        ? Array.isArray(params.status)
          ? params.status
          : [params.status]
        : [];
      for (const status of statuses) {
        if (!GATE_RECORD_RESULTS.includes(status)) {
          throw apiError(400, "INVALID_FIELD", "status is invalid", "status");
        }
      }
      if (
        params.limit !== undefined &&
        (!Number.isInteger(params.limit) || params.limit < 1 || params.limit > 500)
      ) {
        throw apiError(400, "INVALID_FIELD", "limit must be between 1 and 500", "limit");
      }
      const currentActor = actorId().toLowerCase();
      const filtered = records
        .filter((record) => scopeCovers(params.scope, record.scope))
        .filter((record) => {
          if (statuses.length > 0 && !statuses.includes(record.status)) return false;
          return true;
        })
        .filter((record) => {
          if (view === "all") return true;
          if (view === "pending") return gateIsPending(record);
          if (view === "to_me") {
            return gateVoteEligibility(record, {
              id: actor.id,
              kind: actor.kind === "agent" ? "agent" : "user",
            }).allowed;
          }
          if (!currentActor) return false;
          return (
            record.created_by.toLowerCase() === currentActor ||
            (record.submitted_by_user ?? "").toLowerCase() === currentActor ||
            (record.submitted_by?.id ?? "").toLowerCase() === currentActor
          );
        })
        .filter((record) => !params.stage || record.stage === params.stage)
        .filter(
          (record) =>
            !params.subjectKind || record.subject.kind === params.subjectKind,
        )
        .filter((record) => !params.subjectId || record.subject.id === params.subjectId)
        .sort((a, b) => {
          if (a.updated_at !== b.updated_at) return b.updated_at.localeCompare(a.updated_at);
          return b.id.localeCompare(a.id);
        })
        .map(listItem);
      const limit = params.limit ?? 50;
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
      if (!input.subject || typeof input.subject !== "object") {
        throw apiError(400, "INVALID_FIELD", "subject is invalid", "subject");
      }
      if (
        !GATE_SUBJECT_KINDS.includes(input.subject.kind as (typeof GATE_SUBJECT_KINDS)[number])
      ) {
        throw apiError(400, "INVALID_FIELD", "subject.kind must be requirement", "subject.kind");
      }
      const subjectId = typeof input.subject.id === "string" ? input.subject.id.trim() : "";
      if (!canonicalUuid(subjectId)) {
        throw apiError(400, "INVALID_FIELD", "subject id must be a canonical UUID", "subject.id");
      }
      const stage = typeof input.stage === "string" ? input.stage.trim() : "";
      if (!stage) {
        throw apiError(400, "INVALID_FIELD", "stage is required", "stage");
      }
      const proof = assertProof(input.proof);
      const rawExecutor =
        typeof input.actualExecutorUserId === "string"
          ? input.actualExecutorUserId
          : undefined;
      const body = clone({
        scope: input.scope,
        subject: { ...input.subject, id: subjectId },
        stage,
        proof: proof ?? undefined,
        actual_executor_user_id: rawExecutor?.trim() || undefined,
      });
      const replayed = replay(writeOptions?.idempotencyKey, body, "submitGate");
      if (replayed) return replayed;

      const configured = findGateConfig(templates, scope, stage);
      if (!configured) {
        throw invalidEdge(`stage "${stage}" is not configured as a stage gate in the pinned template`);
      }
      const { template, gate } = configured;
      if (gate.enabled === false) {
        throw invalidEdge(`stage gate "${stage}" is disabled in the pinned template`);
      }
      const snapshot = snapshotFor(template, gate);
      if (snapshot.evidence_required && !proof) {
        throw apiError(
          422,
          "EVIDENCE_REQUIRED",
          "evidence is required for this stage gate",
          "proof",
        );
      }
      const actualExecutor = resolveSubmitExecutor(rawExecutor);
      let roster: GateRosterRole[] = [];
      let exempt = false;
      if (snapshot.allow_exempt) {
        exempt = true;
      } else {
        roster = resolveRoster(snapshot);
        rosterSatisfiable(snapshot, roster, actualExecutor);
      }
      const byStage = latestByStage(subjectId, scope.tenant_id);
      checkPriorStages(snapshot, byStage);
      const latest = byStage.get(snapshot.stage);
      let round = 1;
      let previousGateId = "";
      if (latest) {
        if (gateIsPending(latest)) {
          throw invalidEdge("stage gate already has an in-flight check");
        }
        if (latest.status === "passed" || latest.status === "exempt") {
          throw invalidEdge("stage gate has already passed");
        }
        if (latest.status === "paused") {
          throw invalidEdge("stage gate is paused after checker eligibility changed; reopen a new round");
        }
        round = latest.round + 1;
        previousGateId = latest.id;
      }
      const now = nextTimestamp();
      counter += 1;
      const id = nextId(counter);
      const created = makeSubmissionRecord({
        id,
        scope,
        subjectId,
        snapshot,
        template,
        status: exempt ? "exempt" : "pending",
        source: exempt ? "exempt" : "votes",
        basis: exempt ? GATE_EXEMPT_BASIS : "",
        roster: exempt ? [] : roster,
        proof,
        actualExecutor,
        round,
        previousGateId,
        now,
      });
      records = [...records, created];
      if (writeOptions?.idempotencyKey) {
        idempotency.set(writeOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: id,
        });
      }
      return decorate(created);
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
      if (!GATE_VOTE_RESULTS.includes(input.result as (typeof GATE_VOTE_RESULTS)[number])) {
        throw apiError(400, "INVALID_FIELD", "result must be pass, return or reject", "result");
      }
      const reason = typeof input.reason === "string" ? input.reason.trim() : "";
      if (reason.length > 4000) {
        throw apiError(400, "INVALID_FIELD", "reason must be at most 4000 characters", "reason");
      }
      if ((input.result === "return" || input.result === "reject") && !reason) {
        throw apiError(400, "INVALID_FIELD", "reason is required", "reason");
      }
      if (
        input.returnTo !== undefined &&
        input.returnTo !== null &&
        !["current", "previous"].includes(input.returnTo)
      ) {
        throw apiError(400, "INVALID_FIELD", "return_to must be current or previous", "return_to");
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
      if (record.status === "paused") {
        throw invalidEdge("stage gate is paused after checker eligibility changed; reopen a new round");
      }
      if (record.rev !== voteOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The stage check record was changed by someone else.");
      }
      const normalized = normalizeGateRecord(clone(record));
      if (!gateIsPending(normalized)) {
        throw invalidEdge(`stage gate is already ${normalized.status}`);
      }
      const voter = actorId();
      const roster = normalized.roster;
      const inRoster = roster.some((role) => role.users.includes(voter));
      if (!inRoster) {
        throw apiError(403, "DENIED", "only a checker in the frozen stage gate roster may vote");
      }
      const currentVotes = normalized.votes;
      if (checkerVoted(currentVotes, voter)) {
        throw invalidEdge("checker has already voted in this round");
      }
      if (
        !checkerSequentialReady(
          roster,
          normalized.config.countersign_mode,
          voter,
          currentVotes,
        )
      ) {
        throw apiError(403, "DENIED", "checkers must vote in the frozen sequential order");
      }
      const executor = (normalized.actual_executor_user_id ?? "").trim();
      const sameAsExecutor = !!executor && voter === executor;
      if (sameAsExecutor && normalized.config.separation_of_duties) {
        throw apiError(
          403,
          "DENIED",
          "separation of duties prohibits the executor from checking their own stage gate",
        );
      }
      const sodOverride = sameAsExecutor && !normalized.config.separation_of_duties;
      if (sodOverride && !reason) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "reason is required when separation_of_duties override is used",
          "reason",
        );
      }
      let returnTo = "";
      if (input.result === "return") {
        const raw = (
          input.returnTo ?? normalized.config.return_to ?? "current"
        ).toLowerCase();
        if (raw !== "current" && raw !== "previous") {
          throw apiError(400, "INVALID_FIELD", "return_to must be current or previous", "return_to");
        }
        if (raw === "previous" && normalized.config.return_to !== "previous") {
          throw invalidEdge("return_to=previous is not allowed by the stage gate configuration");
        }
        returnTo = raw;
      }
      const role = roster
        .filter((item) => item.users.includes(voter))
        .map((item) => item.role)
        .join(",");
      const now = nextTimestamp();
      const vote: GateVote = {
        id: nextId((counter += 1)),
        gate_id: normalized.id,
        user_id: voter,
        actual_checker: voter,
        actor_id: voter,
        actor_kind: "user",
        actor_name: actor.name ?? "",
        role,
        round: normalized.round,
        result: input.result,
        reason,
        return_to: returnTo,
        proof: proof ?? undefined,
        voted_at: now,
        separation_of_duties: normalized.config.separation_of_duties,
        separation_of_duties_override: sodOverride,
        separation_of_duties_override_basis: sodOverride
          ? GATE_SOD_OVERRIDE_BASIS
          : null,
      };
      const votes = [...currentVotes, vote];
      let status = normalized.status;
      let returnToRecord = normalized.return_to;
      let returnedStage = normalized.returned_stage;
      let outcomeReason = normalized.outcome_reason;
      let decidedBy: string | null = null;
      let decidedAt: string | null = null;
      let nextStage = nextExecutableStage(
        normalized.config,
        status,
        returnToRecord,
        nextStageFallback,
      );
      if (input.result === "return") {
        status = "returned";
        returnToRecord = returnTo;
        returnedStage = nextExecutableStage(
          normalized.config,
          "returned",
          returnTo,
          nextStageFallback,
        );
        nextStage = returnedStage;
        outcomeReason = reason;
        decidedBy = voter;
        decidedAt = now;
      } else if (input.result === "reject") {
        status = "rejected";
        outcomeReason = reason;
        decidedBy = voter;
        decidedAt = now;
        nextStage = nextExecutableStage(
          normalized.config,
          "rejected",
          returnToRecord,
          nextStageFallback,
        );
      } else if (
        countersignSatisfied(
          roster,
          normalized.config.countersign_mode,
          votes,
        )
      ) {
        status = "passed";
        outcomeReason = "";
        decidedBy = voter;
        decidedAt = now;
        nextStage = nextExecutableStage(
          normalized.config,
          "passed",
          returnToRecord,
          nextStageFallback,
        );
      } else {
        status = "partially_passed";
        nextStage = nextExecutableStage(
          normalized.config,
          "partially_passed",
          returnToRecord,
          nextStageFallback,
        );
      }
      let nextRecords = records;
      const supersededIds: string[] = [];
      if (status === "returned" && returnTo === "previous") {
        const stages = supersededStages(normalized.config, returnedStage, normalized.stage);
        if (stages.length > 0) {
          nextRecords = nextRecords.map((other) => {
            if (
              other.id === normalized.id ||
              other.scope.tenant_id !== normalized.scope.tenant_id ||
              other.subject.kind !== normalized.subject.kind ||
              other.subject.id !== normalized.subject.id ||
              !stages.includes(other.stage)
            ) {
              return other;
            }
            if (
              other.status !== "passed" &&
              other.status !== "exempt" &&
              !gateIsPending(other)
            ) {
              return other;
            }
            supersededIds.push(other.id);
            return normalizeGateRecord({
              ...clone(other),
              status: "superseded",
              result: "superseded",
              rev: other.rev + 1,
              updated_by: voter,
              updated_at: now,
            });
          });
        }
      }
      const updated = normalizeGateRecord({
        ...clone(normalized),
        votes,
        status,
        result: status,
        return_to: returnToRecord,
        returned_stage: returnedStage,
        next_executable_stage: nextStage,
        next_stage: nextStage,
        outcome_reason: outcomeReason,
        reason: outcomeReason,
        decided_by: decidedBy,
        decided_at: decidedAt,
        rev: normalized.rev + 1,
        updated_by: voter,
        updated_at: now,
      });
      records = [
        ...nextRecords.filter((item) => item.id !== updated.id),
        updated,
      ];
      if (voteOptions.idempotencyKey) {
        idempotency.set(voteOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: updated.id,
        });
      }
      return decorate(updated);
    },

    async reopenGate(id, input, reopenOptions) {
      calls.push({ method: "reopenGate", id, input, options: reopenOptions });
      requirePermission("canCreate");
      const payload = input ?? {};
      assertKnownKeys(payload, REOPEN_KEYS);
      const previous = find(id);
      if (previous.rev !== reopenOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The stage check record was changed by someone else.");
      }
      if (previous.status !== "paused") {
        throw invalidEdge("only a paused stage gate can be reopened as a new round");
      }
      let proof: GateProof | null = null;
      if (payload.proof !== undefined && payload.proof !== null) {
        proof = assertProof(payload.proof);
      } else {
        proof = previous.proof ?? null;
      }
      const rawExecutor = (
        typeof payload.actualExecutorUserId === "string"
          ? payload.actualExecutorUserId
          : ""
      ).trim();
      const preserved = (previous.actual_executor_user_id ?? "").trim();
      if (rawExecutor) {
        if (!canonicalUuid(rawExecutor)) {
          throw apiError(
            400,
            "INVALID_FIELD",
            "actual_executor_user_id must be a canonical UUID",
            "actual_executor_user_id",
          );
        }
        if (!preserved || rawExecutor !== preserved) {
          throw apiError(
            400,
            "INVALID_FIELD",
            "actual_executor_user_id cannot change when reopening a paused round",
            "actual_executor_user_id",
          );
        }
      }
      const body = clone({
        proof: proof ?? undefined,
        actual_executor_user_id: rawExecutor || undefined,
      });
      const replayed = replay(reopenOptions.idempotencyKey, body, "reopenGate");
      if (replayed) return replayed;

      let configured: { template: CollabTemplateRecord; gate: TemplateGate } | null = null;
      let snapshot: GateConfigSnapshot;
      if (templates.length === 0) {
        snapshot = clone(previous.config);
      } else {
        configured = findGateConfig(templates, previous.scope, previous.stage);
        if (!configured) {
          throw invalidEdge(
            `stage "${previous.stage}" is not configured as a stage gate in the pinned template`,
          );
        }
        if (configured.gate.enabled === false) {
          throw invalidEdge(
            `stage gate "${previous.stage}" is disabled in the pinned template`,
          );
        }
        snapshot = snapshotFor(configured.template, configured.gate);
      }
      if (snapshot.evidence_required && !proof) {
        throw apiError(
          422,
          "EVIDENCE_REQUIRED",
          "evidence is required for this stage gate",
          "proof",
        );
      }
      const byStage = latestByStage(previous.subject.id, previous.scope.tenant_id);
      const latest = byStage.get(previous.stage);
      if (!latest || latest.id !== previous.id) {
        throw invalidEdge("stage gate to reopen is no longer the latest round");
      }
      if (latest.rev !== reopenOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "The stage check record was changed by someone else.");
      }
      checkPriorStages(snapshot, byStage);
      let roster: GateRosterRole[] = [];
      let exempt = false;
      if (snapshot.allow_exempt) {
        exempt = true;
      } else {
        roster = resolveRoster(snapshot);
        rosterSatisfiable(snapshot, roster, preserved);
      }
      const now = nextTimestamp();
      counter += 1;
      const newId = nextId(counter);
      const created = makeSubmissionRecord({
        id: newId,
        scope: previous.scope,
        subjectId: previous.subject.id,
        snapshot,
        template: configured?.template ?? null,
        status: exempt ? "exempt" : "pending",
        source: exempt ? "exempt" : "votes",
        basis: exempt ? GATE_EXEMPT_BASIS : "",
        roster: exempt ? [] : roster,
        proof,
        actualExecutor: preserved,
        round: previous.round + 1,
        previousGateId: previous.id,
        now,
      });
      records = [...records, created];
      if (reopenOptions.idempotencyKey) {
        idempotency.set(reopenOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: newId,
        });
      }
      return decorate(created);
    },
  };

  return mock;
}

export interface MockGateRecordOptions {
  scope: CollabScope;
  subject?: { kind: GateSubjectKind; id: string };
  stage?: string;
  stageName?: string;
  roles?: GateRecord["roles"];
  snapshot?: Partial<GateConfigSnapshot>;
  stageOrder?: string[];
  result?: GateRecord["result"];
  source?: string;
  round?: number;
  submittedBy?: GateActor | null;
  submittedByUser?: string | null;
  actualExecutorUserId?: string | null;
  evidence?: GateProof[];
  proof?: GateProof | null;
  rev?: number;
  rolesConfig?: string[];
  roleUsers?: Record<string, string[]>;
  roleBlocked?: Record<string, "ROLE_UNMAPPED" | "ROLE_FORBIDDEN">;
  separationOfDuties?: boolean;
  allowedActions?: string[];
  nextStage?: string;
  returnedStage?: string;
  previousGateId?: string | null;
}

/** Build a normalized gate record for seeding mocks; not used in production paths. */
export function mockGateRecord(
  id: string,
  options: MockGateRecordOptions,
): GateRecord {
  const stage = options.stage ?? "arch_review";
  const stageOrder = options.stageOrder ?? options.snapshot?.stage_order ?? [stage];
  const snapshot: GateConfigSnapshot = {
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
    stage_order: stageOrder,
  };
  const result = options.result ?? "pending";
  const isExempt =
    result === "exempt" || options.source === "exempt";
  const roles: GateRecord["roles"] =
    options.roles ??
    (isExempt
      ? []
      : snapshot.roles.map((role) => {
          const users = options.roleUsers?.[role] ?? [];
          const blocked = options.roleBlocked?.[role] ?? null;
          return {
            role,
            users,
            candidates: [],
            source: blocked ? "none" : users.length > 0 ? "project" : "none",
            mode: snapshot.countersign_mode,
            policy_rev: 0,
            exempt: false,
            blocked_reason: blocked ?? (users.length > 0 ? null : "ROLE_UNMAPPED"),
            votes: [],
          };
        }));
  const submittedBy =
    options.submittedBy === null
      ? null
      : (options.submittedBy ?? {
          kind: "agent",
          id: "00000000-0000-4000-8000-000000000777",
          name: "Dev Agent",
        });
  const submittedByKind = submittedBy?.kind ?? "user";
  const explicitExecutor = options.actualExecutorUserId;
  const actualExecutor =
    explicitExecutor !== undefined
      ? (explicitExecutor ?? "")
      : submittedByKind === "user" && submittedBy
        ? submittedBy.id
        : "";
  const now = "2026-01-01T00:00:00.000Z";
  const proof = options.proof ?? options.evidence?.[0] ?? null;
  const nextStage =
    options.nextStage ??
    nextExecutableStage(snapshot, result, "", "");
  return normalizeGateRecord(
    GateRecordSchema.parse({
      id,
      scope: options.scope,
      rev: options.rev ?? 1,
      subject: options.subject ?? {
        kind: "requirement",
        id: "00000000-0000-4000-8000-000000000111",
      },
      stage,
      name: snapshot.name,
      stage_name: snapshot.name,
      template_id: "00000000-0000-4000-8000-000000000555",
      template_version: 1,
      template_rev: 1,
      config: snapshot,
      snapshot,
      roster: [],
      votes: [],
      proof: proof ?? undefined,
      roles,
      round: options.round ?? 1,
      status: result,
      result,
      source: options.source ?? (isExempt ? "exempt" : "votes"),
      basis: isExempt ? GATE_EXEMPT_BASIS : "",
      allow_basis: isExempt ? GATE_EXEMPT_BASIS : "",
      exempt: isExempt,
      submissions: [],
      submitted_by: submittedBy,
      submitted_by_kind: submittedByKind,
      submitted_by_user:
        options.submittedByUser !== undefined
          ? options.submittedByUser
          : submittedByKind === "user" && submittedBy
            ? submittedBy.id
            : null,
      actual_executor_user_id: actualExecutor || null,
      return_to: "",
      returned_stage: options.returnedStage ?? "",
      next_executable_stage: nextStage,
      next_stage: nextStage,
      outcome_reason: "",
      reason: "",
      opinion: "",
      decided_by: null,
      decided_at: null,
      previous_gate_id: options.previousGateId ?? null,
      separation_of_duties: snapshot.separation_of_duties,
      evidence: options.evidence ?? [],
      allowed_actions: options.allowedActions ?? [],
      created_by: submittedBy?.id ?? "",
      updated_by: submittedBy?.id ?? "",
      created_at: now,
      updated_at: now,
    }),
  );
}

/** Unused helper kept next to the mock to mirror role helpers. */
export function mockGateRoleUsers(role: GateRoleState): string[] {
  return gateRoleUsers(role);
}

export { GATE_ACTOR_KINDS };
