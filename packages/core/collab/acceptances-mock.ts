import { ApiError } from "../api/errors";
import type {
  CollabAcceptanceApi,
  CollabAcceptanceDecideOptions,
  CollabAcceptanceWriteOptions,
} from "./acceptances-api";
import { ACCEPTANCE_KINDS, type AcceptanceKind } from "./schema";
import {
  ACCEPTANCE_DECISION_RESULTS,
  ACCEPTANCE_PROOF_TYPES,
  ACCEPTANCE_RESULTS,
  ACCEPTANCE_VIEWS,
  AcceptanceRecordSchema,
  acceptanceDecideEligibility,
  acceptanceIsPending,
  normalizeAcceptanceRecord,
  type AcceptanceList,
  type AcceptanceProof,
  type AcceptanceRecord,
  type AcceptanceResult,
  type AcceptanceSource,
  type CollabAcceptanceCreateInput,
  type CollabAcceptanceDecideInput,
  type CollabAcceptanceListParams,
} from "./acceptances";
import type {
  CollabScope,
  CollabTemplateRecord,
  TemplateAcceptance,
} from "./schema";

/**
 * In-memory contract mock for `docs/collab-v1-contract.md` §6.12 acceptance
 * endpoints (`GET /acceptances`, `POST /acceptances`, `GET /acceptances/{id}`,
 * `POST /acceptances/{id}/decide`). It mirrors the T-12a server rules:
 * template-driven acceptance definitions (with ad-hoc rows only for templates
 * with zero acceptance definitions), role/assignee resolution, the final
 * acceptance fallback chain (requirement owner → project lead → requirement
 * creator, blocking without falling through), user final confirmation
 * isolation, human-only decisions, evidence/reason validation, rev conflict
 * and round history with `previous_acceptance_id`.
 *
 * It mirrors the T-12a remediation rules as well: final acceptance requires
 * every enabled stage gate to have a passed/exempt latest round, user final
 * acceptance requires every configured final acceptance to be passed before
 * creation or decision, and non-assignee/human-only eligibility is checked
 * before payload validation. It is a contract simulation, not a substitute for
 * the env-gated live integration suite against the real server.
 */

export interface MockCollabAcceptancePermissions {
  canRead: boolean;
  canCreate: boolean;
  /** `acceptance.decide` for stage and final acceptance. */
  canDecide: boolean;
  /** `acceptance.user_confirm` for user final confirmation. */
  canUserConfirm: boolean;
}

export interface MockAcceptanceRequirement {
  id: string;
  title?: string;
  /** Requirement owner (final acceptance fallback chain level 1). */
  owner?: string;
  /** Project lead (level 2, only resolved when the request scope is project). */
  projectLead?: string;
  /** Requirement creator (level 3 and user final default). */
  createdBy?: string;
  baselineId?: string;
  baselineNo?: number;
}

/** Minimal gate projection used to enforce final-acceptance ordering. */
export interface MockAcceptanceGate {
  id?: string;
  subjectId?: string;
  stage: string;
  round?: number;
  status: string;
  updatedAt?: string;
}

export interface MockCollabAcceptanceOptions {
  records?: AcceptanceRecord[];
  templates?: CollabTemplateRecord[];
  gates?: MockAcceptanceGate[];
  permissions?: Partial<MockCollabAcceptancePermissions>;
  actor?: { kind: "user" | "agent"; id: string; name?: string };
  requirements?: Record<string, MockAcceptanceRequirement>;
  /** Role key -> resolved human acceptor ids (fixture values may be simple ids). */
  roleUsers?: Record<string, string[]>;
  roleBlocked?: Record<string, "ROLE_UNMAPPED" | "ROLE_FORBIDDEN">;
  /** Whether a candidate user holds the required acceptance permission. */
  candidateAllowed?: Record<string, boolean>;
}

export interface MockCollabAcceptanceCall {
  method:
    | "listAcceptances"
    | "getAcceptance"
    | "createAcceptance"
    | "decideAcceptance";
  params?: CollabAcceptanceListParams;
  id?: string;
  input?: CollabAcceptanceCreateInput | CollabAcceptanceDecideInput;
  options?: CollabAcceptanceWriteOptions | CollabAcceptanceDecideOptions;
}

export interface MockCollabAcceptanceEvent {
  type:
    | "acceptance.submitted"
    | "acceptance.resubmitted"
    | "acceptance.passed"
    | "acceptance.returned"
    | "acceptance.rejected";
  acceptanceId: string;
  subjectId: string;
  key: string;
  kind: AcceptanceKind;
  round: number;
  actorId: string;
  actorKind: "user" | "agent";
  source: string;
  fallbackSource: string;
  actualAcceptor: string;
  result: AcceptanceResult;
}

export interface MockCollabAcceptanceApi extends CollabAcceptanceApi {
  calls: MockCollabAcceptanceCall[];
  records: AcceptanceRecord[];
  events: MockCollabAcceptanceEvent[];
  seed(records: AcceptanceRecord[]): void;
  setPermissions(permissions: Partial<MockCollabAcceptancePermissions>): void;
  setActor(actor: { kind: "user" | "agent"; id: string; name?: string }): void;
  setRequirements(requirements: Record<string, MockAcceptanceRequirement>): void;
  setGates(gates: MockAcceptanceGate[]): void;
  /** Simulate another actor changing the record so the next decide hits 409. */
  applyRemoteChange(id: string, patch?: Partial<AcceptanceRecord>): AcceptanceRecord;
  reset(): void;
}

const MOCK_ACTOR: { kind: "user" | "agent"; id: string; name?: string } = {
  kind: "user",
  id: "00000000-0000-4000-8000-000000000001",
  name: "",
};

const UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const CREATE_KEYS = new Set([
  "scope",
  "subject",
  "key",
  "kind",
  "name",
  "criteria",
  "assignee",
  "assignees",
  "roles",
  "proof",
]);
const DECIDE_KEYS = new Set(["result", "reason", "opinion", "proof"]);
const KIND_SLUG = /^[a-z][a-z0-9_-]{0,63}$/;
const MAX_REASON_BYTES = 4000;
const MAX_CRITERIA_BYTES = 4000;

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

function specificity(scope: CollabScope): number {
  return scope.kind === "project" ? 3 : scope.kind === "workspace" ? 2 : 1;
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

function assertProof(proof: unknown): AcceptanceProof | null {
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
  const type = typeof value.type === "string" ? value.type : "";
  if (!(ACCEPTANCE_PROOF_TYPES as readonly string[]).includes(type)) {
    throw apiError(
      400,
      "INVALID_FIELD",
      "proof type must be file, link, text, commit, pr, test, or run",
      "proof.type",
    );
  }
  const ref = typeof value.ref === "string" ? value.ref.trim() : "";
  if (!ref || ref.length > 2048) {
    throw apiError(400, "INVALID_FIELD", "proof ref must be 1-2048 characters", "proof.ref");
  }
  const note = typeof value.note === "string" ? value.note.trim() : "";
  return note ? { type: type as AcceptanceProof["type"], ref, note } : { type: type as AcceptanceProof["type"], ref, note: "" };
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

function findTemplateForScope(
  templates: CollabTemplateRecord[],
  scope: CollabScope,
): CollabTemplateRecord | null {
  const candidates = templates
    .filter((template) => template.state === "active")
    .filter((template) => template.type === "" || template.type === "requirement")
    .filter((template) => scopeCovers(template.scope, scope))
    .sort((a, b) => {
      const byScope = specificity(b.scope) - specificity(a.scope);
      if (byScope !== 0) return byScope;
      return b.version - a.version;
    });
  return candidates[0] ?? null;
}

function kindLabel(kind: AcceptanceKind): string {
  return kind === "user_final"
    ? "用户最终验收"
    : kind === "final_acceptance"
      ? "最终整体验收"
      : "验收";
}

export function createMockCollabAcceptanceApi(
  options: MockCollabAcceptanceOptions = {},
): MockCollabAcceptanceApi {
  let records: AcceptanceRecord[] = (options.records ?? []).map((record) =>
    normalizeAcceptanceRecord(clone(record)),
  );
  const templates: CollabTemplateRecord[] = clone(options.templates ?? []);
  let requirements: Record<string, MockAcceptanceRequirement> = clone(
    options.requirements ?? {},
  );
  const roleUsers: Record<string, string[]> = clone(options.roleUsers ?? {});
  const roleBlocked: Record<string, "ROLE_UNMAPPED" | "ROLE_FORBIDDEN"> = clone(
    options.roleBlocked ?? {},
  );
  const candidateAllowed: Record<string, boolean> = clone(options.candidateAllowed ?? {});
  let gates: MockAcceptanceGate[] = clone(options.gates ?? []);
  let permissions: MockCollabAcceptancePermissions = {
    canRead: true,
    canCreate: true,
    canDecide: true,
    canUserConfirm: true,
    ...(options.permissions ?? {}),
  };
  let actor = { ...MOCK_ACTOR, ...(options.actor ?? {}) };
  const calls: MockCollabAcceptanceCall[] = [];
  const events: MockCollabAcceptanceEvent[] = [];
  const idempotency = new Map<string, { fingerprint: string; recordId: string }>();
  let counter = records.length;
  let clock = 0;

  function actorId(): string {
    return actor.id.trim().toLowerCase();
  }

  function requirePermission(key: keyof MockCollabAcceptancePermissions): void {
    if (!permissions[key]) {
      throw apiError(403, "DENIED", `permission denied: ${key}`);
    }
  }

  function find(id: string): AcceptanceRecord {
    const record = records.find((item) => item.id === id);
    if (!record) throw apiError(404, "NOT_FOUND", "acceptance not found");
    return record;
  }

  function allowedActions(record: AcceptanceRecord): string[] {
    if (!acceptanceIsPending(record)) return [];
    if (actor.kind !== "user") return [];
    const perm = record.kind === "user_final" ? permissions.canUserConfirm : permissions.canDecide;
    if (!perm) return [];
    const eligibility = acceptanceDecideEligibility(record, {
      id: actorId(),
      kind: actor.kind,
    });
    return eligibility.allowed ? ["decide"] : [];
  }

  function decorate(record: AcceptanceRecord): AcceptanceRecord {
    return clone({
      ...record,
      allowed_actions: allowedActions(record),
    });
  }

  function listItem(record: AcceptanceRecord): AcceptanceRecord {
    return clone(record);
  }

  function replay(
    key: string | undefined,
    body: unknown,
  ): AcceptanceRecord | null {
    if (!key) return null;
    const existing = idempotency.get(key);
    if (!existing) return null;
    if (existing.fingerprint !== fingerprint(body)) {
      throw apiError(409, "KEY_REUSED", "idempotency key reused with a different request");
    }
    return decorate(find(existing.recordId));
  }

  function templateForRecord(record: AcceptanceRecord): CollabTemplateRecord | null {
    const templateId = record.template_id.trim();
    if (!templateId) return null;
    return templates.find((template) => template.id === templateId) ?? null;
  }

  function enabledGateStages(template: CollabTemplateRecord | null): string[] {
    if (!template) return [];
    return template.gates
      .filter((gate) => gate.enabled !== false)
      .map((gate) => gate.stage.trim())
      .filter((stage) => stage !== "");
  }

  function latestGateForStage(stage: string, subjectId: string): MockAcceptanceGate | null {
    const matches = gates
      .filter(
        (gate) =>
          gate.stage.trim() === stage &&
          (!gate.subjectId || gate.subjectId === subjectId),
      )
      .slice()
      .sort(
        (a, b) =>
          (b.round ?? 1) - (a.round ?? 1) ||
          (b.updatedAt ?? "").localeCompare(a.updatedAt ?? "") ||
          (b.id ?? "").localeCompare(a.id ?? ""),
      );
    return matches[0] ?? null;
  }

  function validateFinalOrder(template: CollabTemplateRecord | null, subjectId: string): void {
    const stages = enabledGateStages(template);
    if (stages.length === 0) return;
    for (const stage of stages) {
      const latest = latestGateForStage(stage, subjectId);
      if (!latest || (latest.status !== "passed" && latest.status !== "exempt")) {
        throw invalidEdge(
          `stage gate "${stage}" has not passed; final acceptance requires all enabled stage gates passed or exempt in order`,
        );
      }
    }
  }

  function configuredFinalDefs(template: CollabTemplateRecord | null): TemplateAcceptance[] {
    if (!template) return [];
    return template.acceptances.filter(
      (definition) =>
        definition.kind === "final_acceptance" && definition.key.trim() !== "",
    );
  }

  function validateUserFinalOrder(template: CollabTemplateRecord | null, subjectId: string): void {
    const definitions = configuredFinalDefs(template);
    if (definitions.length === 0) return;
    for (const definition of definitions) {
      const key = definition.key.trim();
      const latest = records
        .filter(
          (record) =>
            record.subject.kind === "requirement" &&
            record.subject.id === subjectId &&
            record.key === key,
        )
        .slice()
        .sort(
          (a, b) =>
            b.round - a.round ||
            b.updated_at.localeCompare(a.updated_at) ||
            b.id.localeCompare(a.id),
        )[0];
      if (!latest || latest.kind !== "final_acceptance" || latest.status !== "passed") {
        throw invalidEdge(
          `final acceptance "${key}" must pass before user final acceptance`,
        );
      }
    }
  }

  function candidateHasPermission(userId: string): boolean {
    if (!canonicalUuid(userId)) return false;
    return candidateAllowed[userId] !== false;
  }

  function resolveRoles(roles: string[]): string[] {
    const users: string[] = [];
    for (const role of roles) {
      const blocked = roleBlocked[role];
      if (blocked === "ROLE_UNMAPPED") {
        throw apiError(422, "ROLE_UNMAPPED", `role ${role} has no eligible acceptance assignee`);
      }
      if (blocked === "ROLE_FORBIDDEN") {
        throw apiError(422, "ROLE_FORBIDDEN", `role ${role} is forbidden for acceptance`);
      }
      const resolved = dedupe(roleUsers[role] ?? []);
      if (resolved.length === 0) {
        throw apiError(422, "ROLE_UNMAPPED", `role ${role} has no eligible acceptance assignee`);
      }
      users.push(...resolved);
    }
    return dedupe(users);
  }

  function resolveExplicitAssignees(assignees: string[]): string[] {
    const out: string[] = [];
    for (const raw of assignees) {
      const user = raw.trim().toLowerCase();
      if (!candidateHasPermission(user)) {
        throw apiError(
          422,
          "ROLE_FORBIDDEN",
          "acceptance assignee lacks acceptance permission or is not a valid human user",
        );
      }
      out.push(user);
    }
    return dedupe(out);
  }

  function resolveFallback(
    requirement: MockAcceptanceRequirement,
    scope: CollabScope,
    perm: "decide" | "user_confirm",
  ): { assignees: string[]; source: AcceptanceSource } {
    const check = (
      raw: string | undefined,
      source: AcceptanceSource,
      message: string,
    ): { assignees: string[]; source: AcceptanceSource } | null => {
      const user = (raw ?? "").trim().toLowerCase();
      if (!user) return null;
      if (!candidateHasPermission(user)) {
        throw apiError(422, "ROLE_FORBIDDEN", message);
      }
      return { assignees: [user], source };
    };
    if (perm === "user_confirm") {
      const creator = check(
        requirement.createdBy,
        "requirement_creator",
        "requirement creator lacks user final confirmation permission",
      );
      if (!creator) {
        throw apiError(422, "ROLE_UNMAPPED", "角色未分配：用户最终验收无需求创建人");
      }
      return creator;
    }
    const owner = check(
      requirement.owner,
      "requirement_owner",
      "requirement owner lacks acceptance permission",
    );
    if (owner) return owner;
    if (scope.kind === "project") {
      const lead = check(
        requirement.projectLead,
        "project_lead",
        "project lead lacks acceptance permission",
      );
      if (lead) return lead;
    }
    const creator = check(
      requirement.createdBy,
      "requirement_creator",
      "requirement creator lacks acceptance permission",
    );
    if (creator) return creator;
    throw apiError(
      422,
      "ROLE_UNMAPPED",
      "角色未分配：最终验收无可用人员（未指定需求负责人、项目负责人或需求创建人）",
    );
  }

  function resolveAssignments(
    requirement: MockAcceptanceRequirement,
    scope: CollabScope,
    kind: AcceptanceKind,
    roles: string[],
    assignees: string[],
    requestAssigned: boolean,
  ): { assignees: string[]; source: AcceptanceSource } {
    if (roles.length > 0 || assignees.length > 0) {
      const resolved: string[] = [];
      if (roles.length > 0) resolved.push(...resolveRoles(roles));
      if (assignees.length > 0) resolved.push(...resolveExplicitAssignees(assignees));
      const unique = dedupe(resolved);
      if (unique.length === 0) {
        throw apiError(422, "ROLE_UNMAPPED", "角色未分配：acceptance has no assignee");
      }
      const source: AcceptanceSource = requestAssigned
        ? "designated"
        : roles.length > 0
          ? "configured_role"
          : "configured_assignee";
      return { assignees: unique, source };
    }
    if (kind === "final_acceptance") {
      return resolveFallback(requirement, scope, "decide");
    }
    if (kind === "user_final") {
      return resolveFallback(requirement, scope, "user_confirm");
    }
    throw apiError(
      422,
      "ROLE_UNMAPPED",
      "角色未分配：acceptance requires at least one configured role or assignee",
    );
  }

  function findDefinition(
    template: CollabTemplateRecord | null,
    input: { key?: string; kind?: string },
  ): TemplateAcceptance | null {
    const definitions = template?.acceptances ?? [];
    const key = (input.key ?? "").trim();
    const kind = (input.kind ?? "").trim();
    if (definitions.length === 0) {
      // Zero configured acceptance definitions: ad-hoc rows allowed; `kind`
      // is required and validated (B2).
      if (!kind) {
        throw apiError(400, "INVALID_FIELD", "kind is required for ad-hoc acceptance", "kind");
      }
      if (!(ACCEPTANCE_KINDS as readonly string[]).includes(kind)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "kind must be stage_acceptance, final_acceptance or user_final",
          "kind",
        );
      }
      return null;
    }
    if (key) {
      const byKey = definitions.find((definition) => definition.key.trim() === key);
      if (!byKey) {
        throw apiError(
          400,
          "INVALID_FIELD",
          `unknown acceptance key "${key}" for the pinned template`,
          "key",
        );
      }
      if (kind && byKey.kind !== kind) {
        throw apiError(
          400,
          "INVALID_FIELD",
          `acceptance kind "${kind}" does not match configured definition "${key}"`,
          "kind",
        );
      }
      return byKey;
    }
    if (!kind || !(ACCEPTANCE_KINDS as readonly string[]).includes(kind)) {
      throw apiError(
        400,
        "INVALID_FIELD",
        "key or a valid kind is required when the template configures acceptances",
        "kind",
      );
    }
    const matching = definitions.filter((definition) => definition.kind === kind);
    if (matching.length !== 1) {
      throw apiError(
        400,
        "INVALID_FIELD",
        matching.length === 0
          ? `no acceptance definition of kind "${kind}" is configured`
          : `multiple acceptance definitions of kind "${kind}" are configured; specify key`,
        "kind",
      );
    }
    return matching[0]!;
  }

  function requestKind(
    definition: TemplateAcceptance | null,
    inputKind: string | undefined,
  ): AcceptanceKind {
    if (definition) return definition.kind;
    const kind = (inputKind ?? "").trim();
    if (!(ACCEPTANCE_KINDS as readonly string[]).includes(kind)) {
      throw apiError(400, "INVALID_FIELD", "kind is invalid", "kind");
    }
    return kind as AcceptanceKind;
  }

  return {
    calls,
    records,
    events,

    seed(next) {
      records = next.map((record) => normalizeAcceptanceRecord(clone(record)));
      this.records = records;
    },
    setPermissions(next) {
      permissions = { ...permissions, ...next };
    },
    setActor(next) {
      actor = { ...actor, ...next };
    },
    setRequirements(next) {
      requirements = clone(next);
    },
    setGates(next) {
      gates = clone(next);
    },
    applyRemoteChange(id, patch) {
      const record = find(id);
      const updated = normalizeAcceptanceRecord({
        ...record,
        ...(patch ? clone(patch) : {}),
        id: record.id,
        rev: (patch?.rev ?? record.rev) + 1,
        updated_at: nextTimestamp(),
      });
      records = records.map((item) => (item.id === id ? updated : item));
      this.records = records;
      return decorate(updated);
    },
    reset() {
      records = [];
      this.records = [];
      calls.length = 0;
      events.length = 0;
      idempotency.clear();
      counter = 0;
      clock = 0;
      gates = [];
      permissions = { canRead: true, canCreate: true, canDecide: true, canUserConfirm: true };
      actor = { ...MOCK_ACTOR };
    },

    async listAcceptances(params: CollabAcceptanceListParams): Promise<AcceptanceList> {
      calls.push({ method: "listAcceptances", params });
      requirePermission("canRead");
      const view = params.view ?? "all";
      if (!(ACCEPTANCE_VIEWS as readonly string[]).includes(view)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "view must be all, pending, to_me or submitted",
          "view",
        );
      }
      const statuses = params.status
        ? Array.isArray(params.status)
          ? params.status
          : [params.status]
        : [];
      for (const status of statuses) {
        if (!(ACCEPTANCE_RESULTS as readonly string[]).includes(status)) {
          throw apiError(400, "INVALID_FIELD", "status is invalid", "status");
        }
      }
      const kinds = params.kind
        ? Array.isArray(params.kind)
          ? params.kind
          : [params.kind]
        : [];
      for (const kind of kinds) {
        if (!(ACCEPTANCE_KINDS as readonly string[]).includes(kind)) {
          throw apiError(400, "INVALID_FIELD", "kind is invalid", "kind");
        }
      }
      if (
        params.limit !== undefined &&
        (!Number.isInteger(params.limit) || params.limit < 1 || params.limit > 500)
      ) {
        throw apiError(400, "INVALID_FIELD", "limit must be between 1 and 500", "limit");
      }
      const currentActor = actorId();
      const filtered = records
        .filter((record) => scopeCovers(params.scope, record.scope))
        .filter((record) => statuses.length === 0 || statuses.includes(record.status))
        .filter((record) => kinds.length === 0 || kinds.includes(record.kind))
        .filter((record) => {
          if (view === "all") return true;
          if (view === "pending") return acceptanceIsPending(record);
          if (view === "to_me") {
            if (actor.kind !== "user") return false;
            return (
              acceptanceIsPending(record) &&
              record.assignees.includes(currentActor)
            );
          }
          return !!currentActor && record.created_by.toLowerCase() === currentActor;
        })
        .filter(
          (record) =>
            !params.subjectKind || record.subject.kind === params.subjectKind,
        )
        .filter((record) => !params.subjectId || record.subject.id === params.subjectId)
        .filter((record) => !params.key || record.key === params.key)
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
        trace_id: traceId("acceptances-list"),
      };
    },

    async getAcceptance(id): Promise<AcceptanceRecord> {
      calls.push({ method: "getAcceptance", id });
      requirePermission("canRead");
      return decorate(find(id));
    },

    async createAcceptance(input, writeOptions) {
      calls.push({ method: "createAcceptance", input, options: writeOptions });
      requirePermission("canCreate");
      assertKnownKeys(input, CREATE_KEYS);
      const scope = assertScope(input.scope);
      if (!input.subject || typeof input.subject !== "object") {
        throw apiError(400, "INVALID_FIELD", "subject is invalid", "subject");
      }
      if (input.subject.kind !== "requirement") {
        throw apiError(400, "INVALID_FIELD", "subject.kind must be requirement", "subject.kind");
      }
      const subjectId = typeof input.subject.id === "string" ? input.subject.id.trim() : "";
      if (!canonicalUuid(subjectId)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "subject.id must be a canonical UUID",
          "subject.id",
        );
      }
      const keyInput = typeof input.key === "string" ? input.key.trim() : "";
      if (keyInput && !KIND_SLUG.test(keyInput)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "key must match ^[a-z][a-z0-9_-]{0,63}$",
          "key",
        );
      }
      const kindInput = typeof input.kind === "string" ? input.kind.trim() : "";
      if (
        kindInput &&
        !(ACCEPTANCE_KINDS as readonly string[]).includes(kindInput)
      ) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "kind must be stage_acceptance, final_acceptance or user_final",
          "kind",
        );
      }
      const criteriaInput =
        typeof input.criteria === "string" ? input.criteria.trim() : "";
      if (criteriaInput.length > MAX_CRITERIA_BYTES) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "criteria must be at most 4000 characters",
          "criteria",
        );
      }
      const requestRoles = dedupe(
        Array.isArray(input.roles) ? input.roles.map(String) : [],
      );
      const requestAssignees = dedupe(
        Array.isArray(input.assignees) ? input.assignees.map(String) : [],
      );
      if (input.assignee?.trim()) {
        requestAssignees.unshift(input.assignee.trim());
      }
      const requestAssigned = requestRoles.length > 0 || requestAssignees.length > 0;
      const proof = assertProof(input.proof);
      const body = clone({
        scope: input.scope,
        subject: { kind: input.subject.kind, id: subjectId },
        key: keyInput || undefined,
        kind: kindInput || undefined,
        name: input.name?.trim() || undefined,
        criteria: criteriaInput || undefined,
        assignees: requestAssignees.length > 0 ? dedupe(requestAssignees) : undefined,
        roles: requestRoles.length > 0 ? requestRoles : undefined,
        proof: proof ?? undefined,
      });
      const replayed = replay(writeOptions?.idempotencyKey, body);
      if (replayed) return replayed;

      const template = findTemplateForScope(templates, scope);
      const definition = findDefinition(template, {
        key: keyInput || undefined,
        kind: kindInput || undefined,
      });
      const kind = requestKind(definition, kindInput || undefined);
      const key = definition?.key.trim() || keyInput || `${kind}-${counter + 1}`;
      const roles =
        requestRoles.length > 0 ? requestRoles : dedupe(definition?.roles ?? []);
      const assignees = requestAssigned
        ? requestAssignees
        : dedupe(definition?.assignees ?? []);
      if (kind === "stage_acceptance" && roles.length === 0 && assignees.length === 0) {
        throw apiError(
          422,
          "ROLE_UNMAPPED",
          "角色未分配：stage acceptance requires at least one configured role or assignee",
        );
      }
      const requirement: MockAcceptanceRequirement =
        requirements[subjectId] ?? { id: subjectId };
      if (kind === "final_acceptance") {
        validateFinalOrder(template, subjectId);
      } else if (kind === "user_final") {
        validateUserFinalOrder(template, subjectId);
      }
      const resolved = resolveAssignments(
        requirement,
        scope,
        kind,
        roles,
        assignees,
        requestAssigned,
      );
      const templateRev = template?.rev ?? 0;
      const templateVersion = template?.version ?? 0;
      const templateId = template?.id ?? "";
      const existingForKey = records
        .filter(
          (record) =>
            record.subject.id === subjectId &&
            record.subject.kind === "requirement" &&
            record.key === key,
        )
        .slice()
        .sort((a, b) => b.round - a.round || b.id.localeCompare(a.id));
      const latest = existingForKey[0] ?? null;
      let round = 1;
      let previousAcceptanceId: string | null = null;
      let resubmission = false;
      if (latest) {
        if (acceptanceIsPending(latest)) {
          throw invalidEdge("acceptance key already has a pending round");
        }
        if (latest.status === "passed" || latest.status === "exempt") {
          throw invalidEdge(`acceptance key is already ${latest.status}`);
        }
        round = latest.round + 1;
        previousAcceptanceId = latest.id;
        resubmission = true;
      }
      const now = nextTimestamp();
      clock += 1;
      counter += 1;
      const id = nextId(counter);
      const criteria = criteriaInput || (definition?.criteria ?? "").trim();
      const created: AcceptanceRecord = normalizeAcceptanceRecord(
        AcceptanceRecordSchema.parse({
          id,
          scope,
          rev: 1,
          subject: { kind: "requirement", id: subjectId },
          key,
          name:
            input.name?.trim() ||
            definition?.name.trim() ||
            key ||
            kindLabel(kind),
          kind,
          round,
          template_id: templateId,
          template_version: templateVersion,
          template_rev: templateRev,
          status: "pending",
          result: "pending",
          state: "pending",
          source: resolved.source,
          fallback_source: resolved.source,
          decision_source:
            kind === "user_final" ? "user_final" : kind === "final_acceptance" ? "final" : "stage",
          assignee: resolved.assignees[0],
          assignees: resolved.assignees,
          roles,
          criteria,
          evidence_required: definition?.evidence_required ?? false,
          proof: proof ?? undefined,
          reason: "",
          opinion: "",
          return_to: definition?.return_to?.trim() || "resubmit",
          returned_to: "",
          previous_acceptance_id: previousAcceptanceId,
          baseline_id: requirement.baselineId || undefined,
          baseline_no: requirement.baselineNo || 0,
          created_by: actorId(),
          updated_by: actorId(),
          created_by_kind: actor.kind,
          created_at: now,
          updated_at: now,
          allowed_actions: [],
        }),
      );
      records = [...records, created];
      this.records = records;
      events.push({
        type: resubmission ? "acceptance.resubmitted" : "acceptance.submitted",
        acceptanceId: created.id,
        subjectId,
        key,
        kind,
        round,
        actorId: actorId(),
        actorKind: actor.kind,
        source: resolved.source,
        fallbackSource: resolved.source,
        actualAcceptor: "",
        result: "pending",
      });
      if (writeOptions?.idempotencyKey) {
        idempotency.set(writeOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: id,
        });
      }
      return decorate(created);
    },

    async decideAcceptance(id, input, decideOptions) {
      calls.push({ method: "decideAcceptance", id, input, options: decideOptions });
      assertKnownKeys(input, DECIDE_KEYS);
      const record = find(id);
      if (record.rev !== decideOptions.rev) {
        throw apiError(409, "REV_CONFLICT", "acceptance rev is stale; reload and retry");
      }
      const body = clone({
        result: input.result,
        reason: input.reason?.trim() || undefined,
        opinion: input.opinion?.trim() || undefined,
        proof: input.proof ?? undefined,
      });
      const replayed = replay(decideOptions.idempotencyKey, body);
      if (replayed) return replayed;
      if (!acceptanceIsPending(record)) {
        throw invalidEdge(`acceptance is already ${record.status}`);
      }
      if (actor.kind === "agent") {
        throw apiError(403, "HUMAN_REQUIRED", "acceptance decisions require a human principal");
      }
      const permKey = record.kind === "user_final" ? "canUserConfirm" : "canDecide";
      requirePermission(permKey);
      const actorUuid = actorId();
      if (!record.assignees.includes(actorUuid)) {
        throw apiError(403, "DENIED", "only a designated acceptance assignee may decide");
      }
      const result = typeof input.result === "string" ? input.result.trim() : "";
      if (!(ACCEPTANCE_DECISION_RESULTS as readonly string[]).includes(result)) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "result must be passed, returned or rejected",
          "result",
        );
      }
      const reason = (input.reason ?? input.opinion ?? "").trim();
      if (reason.length > MAX_REASON_BYTES) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "reason must be at most 4000 characters",
          "reason",
        );
      }
      if ((result === "returned" || result === "rejected") && !reason) {
        throw apiError(
          400,
          "INVALID_FIELD",
          "reason is required for returned and rejected",
          "reason",
        );
      }
      const proof = assertProof(input.proof);
      if (record.evidence_required && !proof && !(record.proof && record.proof.ref.trim())) {
        throw apiError(
          422,
          "EVIDENCE_REQUIRED",
          "evidence is required for this acceptance",
          "proof",
        );
      }
      if (record.kind === "user_final") {
        validateUserFinalOrder(templateForRecord(record), record.subject.id);
      }
      const now = nextTimestamp();
      clock += 1;
      const returnedTo =
        result === "returned" || result === "rejected"
          ? record.return_to || "resubmit"
          : "";
      const updated = normalizeAcceptanceRecord({
        ...record,
        status: result as AcceptanceResult,
        result: result as AcceptanceResult,
        state: result as AcceptanceResult,
        reason,
        opinion: reason,
        proof: proof ?? record.proof,
        decided_by: actorUuid,
        actual_acceptor: actorUuid,
        decided_at: now,
        returned_to: returnedTo,
        rev: record.rev + 1,
        updated_by: actorUuid,
        updated_at: now,
      });
      records = records.map((item) => (item.id === id ? updated : item));
      this.records = records;
      events.push({
        type:
          result === "passed"
            ? "acceptance.passed"
            : result === "returned"
              ? "acceptance.returned"
              : "acceptance.rejected",
        acceptanceId: updated.id,
        subjectId: updated.subject.id,
        key: updated.key,
        kind: updated.kind,
        round: updated.round,
        actorId: actorUuid,
        actorKind: actor.kind,
        source: updated.source,
        fallbackSource: updated.fallback_source,
        actualAcceptor: updated.actual_acceptor ?? "",
        result: updated.status,
      });
      if (decideOptions.idempotencyKey) {
        idempotency.set(decideOptions.idempotencyKey, {
          fingerprint: fingerprint(body),
          recordId: id,
        });
      }
      return decorate(updated);
    },
  };
}

export interface MockAcceptanceRecordOptions {
  id?: string;
  scope?: CollabScope;
  subjectId?: string;
  key?: string;
  name?: string;
  kind?: AcceptanceKind;
  round?: number;
  status?: AcceptanceResult;
  source?: string;
  fallbackSource?: string;
  assignees?: string[];
  roles?: string[];
  criteria?: string;
  evidenceRequired?: boolean;
  proof?: AcceptanceProof | null;
  reason?: string;
  returnTo?: string;
  returnedTo?: string;
  decidedBy?: string;
  decidedAt?: string;
  previousAcceptanceId?: string;
  baselineId?: string;
  baselineNo?: number;
  createdBy?: string;
  createdByKind?: "user" | "agent";
  allowedActions?: string[];
  templateId?: string;
  templateVersion?: number;
  templateRev?: number;
  rev?: number;
  updatedAt?: string;
}

let mockRecordCounter = 0;

/** Build one normalized acceptance record for mock/API/view fixtures. */
export function mockAcceptanceRecord(
  options: MockAcceptanceRecordOptions = {},
): AcceptanceRecord {
  mockRecordCounter += 1;
  const status = options.status ?? "pending";
  const kind = options.kind ?? "stage_acceptance";
  const key = options.key ?? "qa";
  const source = options.source ?? "configured_role";
  const assignees = options.assignees ?? ["00000000-0000-4000-8000-000000000001"];
  const now = options.updatedAt ?? "2026-12-28T00:00:00.000Z";
  return normalizeAcceptanceRecord(
    AcceptanceRecordSchema.parse({
      id: options.id ?? nextId(9000 + mockRecordCounter),
      scope: options.scope ?? {
        kind: "workspace",
        tenant_id: "00000000-0000-4000-8000-0000000000aa",
        workspace_id: "00000000-0000-4000-8000-0000000000bb",
        project_id: null,
      },
      rev: options.rev ?? 1,
      subject: {
        kind: "requirement",
        id: options.subjectId ?? "00000000-0000-4000-8000-0000000000cc",
      },
      key,
      name: options.name ?? (kind === "user_final" ? "用户最终验收" : "验收"),
      kind,
      round: options.round ?? 1,
      template_id: options.templateId ?? "00000000-0000-4000-8000-0000000000dd",
      template_version: options.templateVersion ?? 1,
      template_rev: options.templateRev ?? 1,
      status,
      result: status,
      state: status,
      source,
      fallback_source: options.fallbackSource ?? source,
      decision_source:
        kind === "user_final" ? "user_final" : kind === "final_acceptance" ? "final" : "stage",
      assignees,
      roles: options.roles ?? [],
      criteria: options.criteria ?? "All acceptance criteria met",
      evidence_required: options.evidenceRequired ?? false,
      proof: options.proof ?? undefined,
      reason: options.reason ?? "",
      opinion: options.reason ?? "",
      return_to: options.returnTo ?? "resubmit",
      returned_to: options.returnedTo ?? "",
      decided_by: options.decidedBy ?? null,
      actual_acceptor: options.decidedBy ?? null,
      decided_at: options.decidedAt ?? null,
      previous_acceptance_id: options.previousAcceptanceId ?? null,
      baseline_id: options.baselineId ?? null,
      baseline_no: options.baselineNo ?? 0,
      created_by: options.createdBy ?? "00000000-0000-4000-8000-000000000001",
      updated_by: options.createdBy ?? "00000000-0000-4000-8000-000000000001",
      created_by_kind: options.createdByKind ?? "user",
      created_at: now,
      updated_at: now,
      allowed_actions: options.allowedActions ?? [],
    }),
  );
}
