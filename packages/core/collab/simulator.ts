import type {
  Baseline,
  BaselineConfirmResult,
  BaselineSnapshot,
  ChangeDecideResult,
  ChangeDelta,
  ChangeImpactAssessment,
  ChangeRequest,
  CollabEvent,
  CollabRequirement,
  CollabScope,
  Proof,
  ReviewRecord,
  RoleAssignment,
} from "./types";
import type { CollabRawResponse, CollabRequest, CollabTransport } from "./client";
import { CollabClient } from "./client";
import type { CollabErrorCode } from "./types";
import {
  applyDeltaToSnapshot,
  encodeSnapshotFieldValue,
  normalizeDeltaEncodedValue,
} from "./baseline-diff";

/**
 * In-memory contract simulator for `/api/collab/v1` slices 03 (reviews,
 * baselines and change requests). It is the "contract simulation" test rail:
 * the UI and client run against it without a live server, exercising the
 * response envelopes, If-Match/rev checks, Idempotency-Key replay, human-only
 * actions, baseline immutability/new-version semantics, the baseline gate and
 * the sync event emitted only on confirmation.
 */

export interface SimulatorActor {
  type: "user" | "agent";
  id: string;
  name?: string;
  /** Defaults to true for users. */
  human?: boolean;
  /** null/undefined means all permissions; an array restricts them. */
  permissions?: string[] | null;
}

export interface SimulatorOptions {
  actor?: SimulatorActor | null;
  clockStart?: string;
  tenantId?: string;
  workspaceId?: string;
  projectId?: string;
}

interface RequirementRecord extends CollabRequirement {
  allowed_transitions: string[];
  reopen_transitions: string[];
}

interface IdempotencyEntry {
  fingerprint: string;
  response: CollabRawResponse;
}

export interface AuditEntry {
  action: string;
  result: "allowed" | "denied";
  reason?: string;
  actor_type: string;
  path: string;
  method: string;
}

const HUMAN_ONLY = new Set(["baseline.confirm", "change.decide"]);
const SYNC_EVENT_TYPES = new Set(["demand.baseline.confirmed"]);
const MATERIALIZED_STATES = new Set(["baselined", "handing_over", "in_development", "accepting", "done"]);

const SNAPSHOT_KEYS = new Set([
  "title",
  "objective",
  "goal",
  "target",
  "scope_boundary",
  "acceptance_criteria",
  "priority",
  "constraints",
  "roles",
  "dependencies_risks",
  "expected_at",
  "handover_target",
]);
const HANDOVER_TARGET_KEYS = new Set(["project_id", "scope"]);
const PROOF_KEYS = new Set(["type", "ref", "note"]);
const DELTA_KEYS = new Set(["summary", "fields"]);
const DELTA_FIELD_KEYS = new Set(["field", "before", "after"]);
const IMPACT_KEYS = new Set([
  "affected_criteria",
  "affected_epics",
  "affected_stories",
  "affected_iterations",
  "affected_releases",
  "schedule_days",
  "notes",
]);
const TRANSITION_KEYS = new Set(["to", "comment", "receivers", "values"]);
const BASELINE_FIELD_KEYS = new Set([
  "objective",
  "scope_boundary",
  "acceptance_criteria",
  "priority",
  "constraints",
  "roles",
  "dependencies_risks",
  "expected_at",
  "handover_target",
]);

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function unknownField(value: Record<string, unknown>, allowed: Set<string>): string | null {
  for (const key of Object.keys(value)) {
    if (!allowed.has(key)) return key;
  }
  return null;
}

function asString(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function asStringArray(value: unknown): string[] {
  if (Array.isArray(value)) return value.filter((item): item is string => typeof item === "string");
  if (typeof value === "string") {
    return value
      .split(/\r?\n|,/)
      .map((item) => item.trim())
      .filter(Boolean);
  }
  return [];
}

function parseRoles(value: unknown): RoleAssignment[] {
  if (Array.isArray(value)) {
    return value
      .map((item) => {
        if (typeof item === "string") return parseRole(item);
        if (isPlainObject(item)) {
          const role = asString(item.role);
          const assignee = asString(item.assignee) || asString(item.user) || asString(item.id);
          return role && assignee ? { role, assignee } : null;
        }
        return null;
      })
      .filter((item): item is RoleAssignment => item !== null);
  }
  if (typeof value === "string") {
    return value
      .split(/\r?\n/)
      .map(parseRole)
      .filter((item): item is RoleAssignment => item !== null);
  }
  return [];
}

function parseRole(line: string): RoleAssignment | null {
  const trimmed = line.trim();
  const idx = trimmed.search(/[:=：]/);
  if (idx <= 0) return null;
  const role = trimmed.slice(0, idx).trim();
  const assignee = trimmed.slice(idx + 1).trim();
  return role && assignee ? { role, assignee } : null;
}

function normalizeSnapshot(raw: unknown): { snapshot: BaselineSnapshot | null; error?: string } {
  if (!isPlainObject(raw)) return { snapshot: null, error: "snapshot" };
  const bad = unknownField(raw, SNAPSHOT_KEYS);
  if (bad) return { snapshot: null, error: `snapshot.${bad}` };
  const handoverRaw = isPlainObject(raw.handover_target) ? raw.handover_target : {};
  const handoverBad = unknownField(handoverRaw, HANDOVER_TARGET_KEYS);
  if (handoverBad) return { snapshot: null, error: `snapshot.handover_target.${handoverBad}` };
  if (Array.isArray(raw.roles)) {
    for (const item of raw.roles) {
      if (isPlainObject(item)) {
        const badRole = unknownField(item, new Set(["role", "assignee"]));
        if (badRole) return { snapshot: null, error: `snapshot.roles.${badRole}` };
      }
    }
  }
  const snapshot: BaselineSnapshot = {
    title: asString(raw.title),
    objective: asString(raw.objective) || asString(raw.goal) || asString(raw.target),
    scope_boundary: asString(raw.scope_boundary),
    acceptance_criteria: asStringArray(raw.acceptance_criteria),
    priority: asString(raw.priority),
    constraints: asStringArray(raw.constraints),
    roles: parseRoles(raw.roles),
    dependencies_risks: asStringArray(raw.dependencies_risks),
    expected_at: asString(raw.expected_at),
    handover_target: {
      ...(asString(handoverRaw.project_id) ? { project_id: asString(handoverRaw.project_id) } : {}),
      ...(asString(handoverRaw.scope) ? { scope: asString(handoverRaw.scope) } : {}),
    },
  };
  return { snapshot };
}

function snapshotMissingField(snapshot: BaselineSnapshot): string | null {
  if (!snapshot.objective.trim()) return "objective";
  if (!snapshot.scope_boundary.trim()) return "scope_boundary";
  if (snapshot.acceptance_criteria.length === 0) return "acceptance_criteria";
  if (!snapshot.priority.trim()) return "priority";
  if (snapshot.constraints.length === 0) return "constraints";
  if (snapshot.roles.length === 0) return "roles";
  if (snapshot.dependencies_risks.length === 0) return "dependencies_risks";
  if (!snapshot.expected_at.trim()) return "expected_at";
  if (!snapshot.handover_target.project_id && !snapshot.handover_target.scope) return "handover_target";
  return null;
}

function normalizeImpact(raw: unknown): ChangeImpactAssessment | null {
  if (!isPlainObject(raw)) return null;
  if (unknownField(raw, IMPACT_KEYS)) return null;
  const arrayKeys = [
    "affected_criteria",
    "affected_epics",
    "affected_stories",
    "affected_iterations",
    "affected_releases",
  ] as const;
  for (const key of arrayKeys) {
    if (!Array.isArray(raw[key]) || raw[key].some((item) => typeof item !== "string")) return null;
  }
  if (!("schedule_days" in raw)) return null;
  if (raw.schedule_days !== null && (typeof raw.schedule_days !== "number" || !Number.isFinite(raw.schedule_days))) {
    return null;
  }
  if (typeof raw.notes !== "string") return null;
  return {
    affected_criteria: [...(raw.affected_criteria as string[])],
    affected_epics: [...(raw.affected_epics as string[])],
    affected_stories: [...(raw.affected_stories as string[])],
    affected_iterations: [...(raw.affected_iterations as string[])],
    affected_releases: [...(raw.affected_releases as string[])],
    schedule_days: raw.schedule_days as number | null,
    notes: raw.notes,
  };
}

function normalizeDelta(
  raw: unknown,
  source: BaselineSnapshot,
): { delta: ChangeDelta | null; error?: string } {
  if (!isPlainObject(raw)) return { delta: null, error: "delta" };
  const bad = unknownField(raw, DELTA_KEYS);
  if (bad) return { delta: null, error: `delta.${bad}` };
  if (raw.fields !== undefined && !Array.isArray(raw.fields)) return { delta: null, error: "delta.fields" };
  const fieldsRaw = Array.isArray(raw.fields) ? raw.fields : [];
  const fields: ChangeDelta["fields"] = [];
  const seen = new Set<string>();
  for (const item of fieldsRaw) {
    if (!isPlainObject(item)) return { delta: null, error: "delta.fields" };
    const badField = unknownField(item, DELTA_FIELD_KEYS);
    if (badField) return { delta: null, error: `delta.fields.${badField}` };
    const field = asString(item.field);
    if (!BASELINE_FIELD_KEYS.has(field)) return { delta: null, error: "delta.fields.field" };
    if (seen.has(field)) return { delta: null, error: "delta.fields.field" };
    seen.add(field);
    if (!("after" in item) || typeof item.after !== "string") {
      return { delta: null, error: "delta.fields.after" };
    }
    const after = normalizeDeltaEncodedValue(
      field as ChangeDelta["fields"][number]["field"],
      item.after,
    );
    if (after === null) return { delta: null, error: "delta.fields.after" };
    const authoritativeBefore = encodeSnapshotFieldValue(
      source,
      field as ChangeDelta["fields"][number]["field"],
    );
    if (item.before !== undefined) {
      if (typeof item.before !== "string") return { delta: null, error: "delta.fields.before" };
      if (item.before !== authoritativeBefore) return { delta: null, error: "delta.fields.before" };
    }
    fields.push({
      field: field as ChangeDelta["fields"][number]["field"],
      before: authoritativeBefore,
      after,
    });
  }
  return { delta: { summary: asString(raw.summary), fields } };
}

function normalizeProof(raw: unknown, required: boolean): { proof: Proof | null; error?: string } {
  if (raw == null) {
    return required ? { proof: null, error: "proof" } : { proof: null };
  }
  if (!isPlainObject(raw)) return { proof: null, error: "proof" };
  const bad = unknownField(raw, PROOF_KEYS);
  if (bad) return { proof: null, error: `proof.${bad}` };
  const type = asString(raw.type);
  const allowedTypes = ["file", "link", "text", "commit", "pr", "test", "run"];
  if (!allowedTypes.includes(type)) return { proof: null, error: "proof.type" };
  const ref = asString(raw.ref);
  if (!ref.trim()) return { proof: null, error: "proof.ref" };
  return {
    proof: {
      type: type as Proof["type"],
      ref,
      ...(asString(raw.note) ? { note: asString(raw.note) } : {}),
    },
  };
}

export class CollabContractSimulator {
  actor: SimulatorActor | null;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  requirements = new Map<string, RequirementRecord>();
  reviews: ReviewRecord[] = [];
  baselines: Baseline[] = [];
  changes: ChangeRequest[] = [];
  events: CollabEvent[] = [];
  audit: AuditEntry[] = [];
  private idempotency = new Map<string, IdempotencyEntry>();
  private counter = 0;
  private clock: number;

  constructor(options: SimulatorOptions = {}) {
    this.actor = options.actor === undefined ? { type: "user", id: this.uuid(), name: "Reviewer" } : options.actor;
    this.tenantId = options.tenantId ?? "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
    this.workspaceId = options.workspaceId ?? "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
    this.projectId = options.projectId ?? "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
    this.clock = parseClock(options.clockStart ?? "2026-12-27T10:00:00Z");
  }

  private uuid(): string {
    this.counter += 1;
    const hex = this.counter.toString(16).padStart(12, "0");
    return `00000000-0000-4000-8000-${hex}`;
  }

  private now(): string {
    this.clock += 1000;
    return new Date(this.clock).toISOString().replace(".000Z", "Z");
  }

  defaultScope(): CollabScope {
    return {
      kind: "project",
      tenant_id: this.tenantId,
      workspace_id: this.workspaceId,
      project_id: this.projectId,
    };
  }

  seedRequirement(input: Partial<CollabRequirement> & { id?: string } = {}): CollabRequirement {
    const id = input.id ?? this.uuid();
    const state = input.state ?? "reviewing";
    const transitions = input.allowed_transitions ?? allowedTransitions(state);
    const record: RequirementRecord = {
      id,
      title: input.title ?? "Add audit export",
      state,
      rev: input.rev ?? 1,
      scope: input.scope ?? this.defaultScope(),
      ...(input.priority ? { priority: input.priority } : { priority: "high" }),
      current_baseline_id: input.current_baseline_id ?? null,
      current_baseline_no: input.current_baseline_no ?? null,
      baseline_confirmed: input.baseline_confirmed ?? false,
      allowed_actions: [],
      allowed_transitions: transitions,
      reopen_transitions: input.reopen_transitions ?? reopenTransitionsFor(state, transitions),
      created_at: this.now(),
      updated_at: this.now(),
    };
    this.requirements.set(id, record);
    return record;
  }

  seedBaseline(input: {
    requirementId: string;
    status?: Baseline["status"];
    no?: number;
    snapshot?: Partial<BaselineSnapshot>;
    target?: string;
    proof?: Proof;
    confirmed_at?: string;
    restoreRequirement?: boolean;
  }): Baseline {
    const existing = this.baselines.filter((b) => b.requirement_id === input.requirementId);
    const no = input.no ?? existing.length + 1;
    const status = input.status ?? "draft";
    const base = input.snapshot ?? {};
    const snapshot: BaselineSnapshot = {
      title: base.title ?? "Add audit export",
      objective: base.objective ?? "Provide audited export for compliance",
      scope_boundary: base.scope_boundary ?? "Workspace audit log export only",
      acceptance_criteria: base.acceptance_criteria ?? ["Export completes within 5 minutes", "All rows are authorized"],
      priority: base.priority ?? "high",
      constraints: base.constraints ?? ["No external credentials"],
      roles: base.roles ?? [{ role: "owner", assignee: "user-1" }],
      dependencies_risks: base.dependencies_risks ?? ["Depends on audit storage retention"],
      expected_at: base.expected_at ?? "2027-01-15T00:00:00Z",
      handover_target: base.handover_target ?? { project_id: this.projectId, scope: "workspace" },
    };
    const baseline: Baseline = {
      id: this.uuid(),
      requirement_id: input.requirementId,
      requirement_title: this.requirements.get(input.requirementId)?.title ?? "Add audit export",
      no,
      status,
      snapshot,
      target: input.target ?? "handing_over",
      proof: input.proof ?? null,
      confirmed_by: status === "confirmed" ? this.actor?.id ?? null : null,
      confirmed_at: status === "confirmed" ? input.confirmed_at ?? this.now() : null,
      source_change_id: null,
      supersedes_baseline_id: null,
      superseded_by_baseline_id: null,
      event_id: status === "confirmed" ? this.uuid() : null,
      sync_status: status === "confirmed" ? "pending" : null,
      scope: this.requirements.get(input.requirementId)?.scope ?? this.defaultScope(),
      rev: 1,
      created_by: this.actor?.id ?? this.uuid(),
      created_by_name: this.actor?.name ?? "Reviewer",
      created_at: this.now(),
      updated_at: this.now(),
      allowed_actions: [],
    };
    this.baselines.push(baseline);
    const requirement = this.requirements.get(input.requirementId);
    if (requirement && status === "confirmed" && input.restoreRequirement !== false) {
      for (const other of this.baselines) {
        if (other.id !== baseline.id && other.requirement_id === requirement.id && other.status === "confirmed") {
          other.status = "superseded";
          other.superseded_by_baseline_id = baseline.id;
          other.rev += 1;
        }
      }
      requirement.current_baseline_id = baseline.id;
      requirement.current_baseline_no = no;
      requirement.baseline_confirmed = true;
      requirement.state = "baselined";
      requirement.allowed_transitions = allowedTransitions("baselined");
      requirement.reopen_transitions = reopenTransitionsFor("baselined");
      requirement.rev += 1;
    }
    return baseline;
  }

  seedChange(input: {
    fromBaselineId: string;
    reason?: string;
    delta?: ChangeDelta;
    impact?: ChangeImpactAssessment;
    status?: ChangeRequest["status"];
    rev?: number;
  }): ChangeRequest {
    const source = this.baselines.find((b) => b.id === input.fromBaselineId);
    const requirementId = source?.requirement_id ?? "";
    const change: ChangeRequest = {
      id: this.uuid(),
      requirement_id: requirementId,
      from_id: input.fromBaselineId,
      from_no: source?.no ?? null,
      to_baseline_id: null,
      to_baseline_no: null,
      reason: input.reason ?? "Clarify acceptance criteria",
      delta: input.delta ?? {
        summary: "Update acceptance criteria",
        fields: [
          {
            field: "acceptance_criteria",
            before: JSON.stringify(["Export completes within 5 minutes", "All rows are authorized"]),
            after: JSON.stringify(["Export completes within 3 minutes", "All rows are authorized"]),
          },
        ],
      },
      impact: input.impact ?? {
        affected_criteria: ["Export completes within 5 minutes"],
        affected_epics: ["Epic A"],
        affected_stories: [],
        affected_iterations: [],
        affected_releases: [],
        schedule_days: 2,
        notes: "No scope impact",
      },
      status: input.status ?? "pending",
      proposed_by: this.actor?.id ?? null,
      proposed_by_name: this.actor?.name ?? "Reviewer",
      decided_by: null,
      decided_by_name: null,
      decided_at: null,
      proof: null,
      event_id: null,
      scope: source?.scope ?? this.defaultScope(),
      rev: input.rev ?? 1,
      created_at: this.now(),
      updated_at: this.now(),
      allowed_actions: [],
    };
    this.changes.push(change);
    return change;
  }

  syncEvents(): CollabEvent[] {
    return this.events.filter((event) => SYNC_EVENT_TYPES.has(event.type));
  }

  baselinesFor(requirementId: string): Baseline[] {
    return this.baselines.filter((b) => b.requirement_id === requirementId);
  }

  currentBaseline(requirementId: string): Baseline | undefined {
    return this.baselines.find((b) => b.requirement_id === requirementId && b.status === "confirmed");
  }

  // --- transport ---------------------------------------------------------

  handle(request: CollabRequest): Promise<CollabRawResponse> {
    return Promise.resolve(this.dispatch(request));
  }

  asTransport(): CollabTransport {
    return (request) => this.handle(request);
  }

  asClient(): CollabClient {
    return new CollabClient(this.asTransport());
  }

  private dispatch(request: CollabRequest): CollabRawResponse {
    const method = request.method.toUpperCase();
    const [rawPathname, queryString = ""] = request.path.split("?");
    const pathname = rawPathname ?? "";
    const query = new URLSearchParams(queryString);
    const traceId = `trace-${this.counter + 1}`;
    const write = method !== "GET";

    if (write) {
      const key = request.headers?.["Idempotency-Key"];
      if (!key || key.length > 255) {
        return this.error(400, "INVALID_FIELD", "Idempotency-Key is required on writes", "Idempotency-Key", traceId);
      }
    }

    if (!this.actor) {
      return this.error(401, "UNAUTHENTICATED", "Authentication required", undefined, traceId);
    }

    const body = request.body;
    const requiresJsonBody = method === "POST" || method === "PATCH" || method === "PUT";
    if (requiresJsonBody && !isPlainObject(body)) {
      return this.error(400, "INVALID_FIELD", "Request body must be a JSON object", undefined, traceId);
    }

    const route = `${method} ${pathname}`;

    // Requirements -------------------------------------------------------
    let match = /^\/requirements\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) {
      return this.getRequirement(decodeURIComponent(match[1]!), traceId);
    }
    match = /^\/requirements\/([^/]+)\/transition$/.exec(pathname);
    if (method === "POST" && match) {
      return this.transitionRequirement(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }
    match = /^\/requirements\/([^/]+)\/reviews$/.exec(pathname);
    if (method === "GET" && match) {
      return this.listReviews(decodeURIComponent(match[1]!), traceId);
    }
    if (method === "POST" && match) {
      return this.createReview(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }

    match = /^\/reviews\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) {
      return this.getReview(decodeURIComponent(match[1]!), traceId);
    }

    // Baselines ----------------------------------------------------------
    if (method === "GET" && pathname === "/baselines") {
      return this.listBaselines(query, traceId);
    }
    if (method === "POST" && pathname === "/baselines") {
      return this.createBaseline(body as Record<string, unknown>, request, traceId);
    }
    match = /^\/baselines\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) {
      return this.getBaseline(decodeURIComponent(match[1]!), traceId);
    }
    match = /^\/baselines\/([^/]+)\/confirm$/.exec(pathname);
    if (method === "POST" && match) {
      return this.confirmBaseline(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }

    // Changes ------------------------------------------------------------
    if (method === "GET" && pathname === "/changes") {
      return this.listChanges(query, traceId);
    }
    if (method === "POST" && pathname === "/changes") {
      return this.createChange(body as Record<string, unknown>, request, traceId);
    }
    match = /^\/changes\/([^/]+)$/.exec(pathname);
    if (match) {
      const id = decodeURIComponent(match[1]!);
      if (method === "GET") return this.getChange(id, traceId);
      if (method === "PATCH") return this.updateChange(id, body as Record<string, unknown>, request, traceId);
      if (method === "DELETE") return this.archiveChange(id, request, traceId);
    }
    match = /^\/changes\/([^/]+)\/decide$/.exec(pathname);
    if (method === "POST" && match) {
      return this.decideChange(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }

    // Events -------------------------------------------------------------
    if (method === "GET" && pathname === "/events") {
      return this.listEvents(query, traceId);
    }

    return this.error(404, "NOT_FOUND", `Unknown route ${route}`, undefined, traceId);
  }

  // --- response helpers --------------------------------------------------

  private ok(data: unknown, allowed_actions: string[] = [], traceId: string, status = 200): CollabRawResponse {
    return { status, body: { data, allowed_actions, trace_id: traceId } };
  }

  private list(items: unknown[], traceId: string, next_cursor: string | null = null): CollabRawResponse {
    return { status: 200, body: { items, next_cursor, trace_id: traceId } };
  }

  private error(
    status: number,
    code: CollabErrorCode,
    message: string,
    field: string | undefined,
    traceId: string,
    retryable = false,
  ): CollabRawResponse {
    return {
      status,
      body: {
        code,
        message,
        ...(field ? { field } : {}),
        trace_id: traceId,
        retryable,
      },
    };
  }

  private deny(action: string, method: string, path: string, reason: string, traceId: string, status = 403, code: CollabErrorCode = "DENIED", field?: string) {
    this.audit.push({
      action,
      result: "denied",
      reason,
      actor_type: this.actor?.type ?? "unknown",
      path,
      method,
    });
    return this.error(status, code, reason, field, traceId);
  }

  private has(permission: string): boolean {
    const actor = this.actor;
    if (!actor) return false;
    if (actor.permissions == null) return true;
    return actor.permissions.includes(permission);
  }

  private isHuman(): boolean {
    const actor = this.actor;
    if (!actor) return false;
    return actor.type === "user" && actor.human !== false;
  }

  private authorizeRead(permission: string, method: string, path: string, traceId: string): CollabRawResponse | null {
    if (!this.has(permission)) {
      return this.deny(permission, method, path, "Not found", traceId, 404, "NOT_FOUND");
    }
    return null;
  }

  private authorizeAction(
    permission: string,
    method: string,
    path: string,
    traceId: string,
    options: { humanOnly?: boolean } = {},
  ): CollabRawResponse | null {
    if (!this.has(permission)) {
      return this.deny(permission, method, path, "Permission denied", traceId, 403, "DENIED");
    }
    if ((options.humanOnly || HUMAN_ONLY.has(permission)) && !this.isHuman()) {
      return this.deny(permission, method, path, "Human confirmation required", traceId, 403, "HUMAN_REQUIRED");
    }
    return null;
  }

  private replay<T extends CollabRawResponse>(
    request: CollabRequest,
    handler: () => T,
  ): T | CollabRawResponse {
    const key = request.headers?.["Idempotency-Key"];
    if (!key) return handler();
    const fingerprint = JSON.stringify({ method: request.method, path: request.path, body: request.body ?? null });
    const existing = this.idempotency.get(key);
    if (existing) {
      if (existing.fingerprint !== fingerprint) {
        return this.error(409, "KEY_REUSED", "Idempotency-Key reused with a different request", "Idempotency-Key", "trace-replay");
      }
      return existing.response;
    }
    const response = handler();
    if (response.status < 400) {
      this.idempotency.set(key, { fingerprint, response });
    }
    return response;
  }

  private checkIfMatch(resourceRev: number, request: CollabRequest, traceId: string): CollabRawResponse | null {
    const raw = request.headers?.["If-Match"];
    if (raw === undefined || raw === "") {
      return this.error(400, "INVALID_FIELD", "If-Match is required", "If-Match", traceId);
    }
    if (/^W\//.test(raw)) {
      return this.error(400, "INVALID_FIELD", "Weak If-Match is not accepted", "If-Match", traceId);
    }
    const normalized = raw.replace(/^"|"$/g, "");
    if (!/^\d+$/.test(normalized)) {
      return this.error(400, "INVALID_FIELD", "If-Match must be an integer revision", "If-Match", traceId);
    }
    if (Number(normalized) !== resourceRev) {
      return this.error(409, "REV_CONFLICT", "rev precondition failed; reload the resource and retry", undefined, traceId);
    }
    return null;
  }

  private validateScope(raw: unknown): string {
    if (!isPlainObject(raw)) return "scope";
    const kind = raw.kind;
    if (kind !== "tenant" && kind !== "workspace" && kind !== "project") return "scope.kind";
    if (!asString(raw.tenant_id)) return "scope.tenant_id";
    if (kind === "tenant" && (raw.workspace_id || raw.project_id)) return "scope";
    if (kind === "workspace") {
      if (!asString(raw.workspace_id)) return "scope.workspace_id";
      if (raw.project_id) return "scope";
    }
    if (kind === "project") {
      if (!asString(raw.workspace_id)) return "scope.workspace_id";
      if (!asString(raw.project_id)) return "scope.project_id";
    }
    return "ok";
  }

  private requirementAllowedActions(_requirement: RequirementRecord): string[] {
    const actions = ["view"];
    if (this.has("requirement.transition")) actions.push("transition");
    return actions;
  }

  private baselineAllowedActions(baseline: Baseline): string[] {
    const actions = ["view", "history", "compare"];
    if (baseline.status === "draft" && this.has("baseline.confirm") && this.isHuman()) {
      actions.push("confirm");
    }
    return actions;
  }

  private changeAllowedActions(change: ChangeRequest): string[] {
    const actions = ["view"];
    if (["draft", "assessing", "pending"].includes(change.status)) {
      if (this.has("change.update")) actions.push("update");
      if (this.has("change.archive")) actions.push("archive");
      if (this.has("change.decide") && this.isHuman()) actions.push("decide");
    }
    return actions;
  }

  private presentRequirement(requirement: RequirementRecord): CollabRequirement {
    const canTransition = this.has("requirement.transition");
    return {
      ...requirement,
      allowed_actions: this.requirementAllowedActions(requirement),
      allowed_transitions: canTransition ? requirement.allowed_transitions : [],
      reopen_transitions: canTransition
        ? requirement.reopen_transitions.filter((to) => requirement.allowed_transitions.includes(to))
        : [],
    };
  }

  private presentBaseline(baseline: Baseline): Baseline {
    return {
      ...baseline,
      requirement_title: this.requirements.get(baseline.requirement_id)?.title ?? baseline.requirement_title,
      allowed_actions: this.baselineAllowedActions(baseline),
    };
  }

  private presentChange(change: ChangeRequest): ChangeRequest {
    return { ...change, allowed_actions: this.changeAllowedActions(change) };
  }

  // --- requirements ------------------------------------------------------

  private getRequirement(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("requirement.read", "GET", `/requirements/${id}`, traceId);
    if (visibility) return visibility;
    const requirement = this.requirements.get(id);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    return this.ok(this.presentRequirement(requirement), this.requirementAllowedActions(requirement), traceId);
  }

  private transitionRequirement(
    id: string,
    body: Record<string, unknown>,
    request: CollabRequest,
    traceId: string,
  ): CollabRawResponse {
    const requirement = this.requirements.get(id);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    const visibility = this.authorizeRead("requirement.read", "POST", `/requirements/${id}/transition`, traceId);
    if (visibility) return visibility;
    const actionError = this.authorizeAction("requirement.transition", "POST", `/requirements/${id}/transition`, traceId);
    if (actionError) return actionError;
    const bad = unknownField(body, TRANSITION_KEYS);
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const to = asString(body.to);
    if (!to) return this.error(400, "INVALID_FIELD", "to is required", "to", traceId);
    if (!requirement.allowed_transitions.includes(to)) {
      return this.error(422, "INVALID_EDGE", `Transition ${requirement.state} -> ${to} is not allowed`, "to", traceId);
    }
    const reopen = requirement.reopen_transitions.includes(to);
    if (MATERIALIZED_STATES.has(to) && !this.requirementsHaveConfirmedBaseline(requirement)) {
      return this.error(409, "BASELINE_REQUIRED", "Operation requires a confirmed baseline", undefined, traceId);
    }
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(requirement.rev, request, traceId);
      if (ifMatch) return ifMatch;
      const fromState = requirement.state;
      requirement.state = to;
      requirement.rev += 1;
      requirement.updated_at = this.now();
      requirement.allowed_transitions = allowedTransitions(to);
      requirement.reopen_transitions = reopenTransitionsFor(to);
      this.emit({
        type: "demand.requirement.transitioned",
        requirementId: requirement.id,
        scope: requirement.scope,
        traceId,
        payload: { from_state: fromState, to_state: to, ...(reopen ? { reopen: true, reason: asString(body.comment) } : {}) },
      });
      return this.ok(this.presentRequirement(requirement), this.requirementAllowedActions(requirement), traceId);
    });
  }

  private requirementsHaveConfirmedBaseline(requirement: RequirementRecord): boolean {
    return this.baselines.some((b) => b.requirement_id === requirement.id && b.status === "confirmed");
  }

  // --- reviews -----------------------------------------------------------

  private listReviews(requirementId: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("review.read", "GET", `/requirements/${requirementId}/reviews`, traceId);
    if (visibility) return visibility;
    if (!this.requirements.has(requirementId)) {
      return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    }
    const items = this.reviews
      .filter((review) => review.requirement_id === requirementId)
      .map((review) => ({ ...review, allowed_actions: ["view"] }));
    return this.list(items, traceId);
  }

  private getReview(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("review.read", "GET", `/reviews/${id}`, traceId);
    if (visibility) return visibility;
    const review = this.reviews.find((item) => item.id === id);
    if (!review) return this.error(404, "NOT_FOUND", "Review not found", undefined, traceId);
    return this.ok({ ...review, allowed_actions: ["view"] }, ["view"], traceId);
  }

  private createReview(
    requirementId: string,
    body: Record<string, unknown>,
    request: CollabRequest,
    traceId: string,
  ): CollabRawResponse {
    const visibility = this.authorizeRead("requirement.read", "POST", `/requirements/${requirementId}/reviews`, traceId);
    if (visibility) return visibility;
    const requirement = this.requirements.get(requirementId);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    const actionError = this.authorizeAction("review.create", "POST", `/requirements/${requirementId}/reviews`, traceId);
    if (actionError) return actionError;
    const bad = unknownField(body, new Set(["result", "opinion"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const result = asString(body.result);
    const opinion = asString(body.opinion);
    if (!["passed", "changes_requested", "rejected"].includes(result)) {
      return this.error(400, "INVALID_FIELD", "result must be passed, changes_requested or rejected", "result", traceId);
    }
    if (!opinion.trim()) return this.error(400, "INVALID_FIELD", "opinion is required", "opinion", traceId);
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(requirement.rev, request, traceId);
      if (ifMatch) return ifMatch;
      const review: ReviewRecord = {
        id: this.uuid(),
        requirement_id: requirementId,
        result,
        opinion: opinion.trim(),
        reviewer_id: this.actor?.id,
        reviewer_name: this.actor?.name,
        created_at: this.now(),
        rev: 1,
        scope: requirement.scope,
        allowed_actions: ["view"],
      };
      this.reviews.push(review);
      requirement.updated_at = this.now();
      this.emit({
        type: "demand.review.submitted",
        requirementId,
        scope: requirement.scope,
        traceId,
        refs: { review_id: review.id },
        payload: { review_id: review.id, requirement_id: requirementId, result },
      });
      return this.ok(review, ["view"], traceId);
    });
  }

  // --- baselines ---------------------------------------------------------

  private listBaselines(query: URLSearchParams, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("baseline.read", "GET", "/baselines", traceId);
    if (visibility) return visibility;
    const requirementId = query.get("requirement_id");
    const items = this.baselines
      .filter((baseline) => !requirementId || baseline.requirement_id === requirementId)
      .map((baseline) => this.presentBaseline(baseline));
    return this.list(items, traceId);
  }

  private getBaseline(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("baseline.read", "GET", `/baselines/${id}`, traceId);
    if (visibility) return visibility;
    const baseline = this.baselines.find((b) => b.id === id);
    if (!baseline) return this.error(404, "NOT_FOUND", "Baseline not found", undefined, traceId);
    return this.ok(this.presentBaseline(baseline), this.baselineAllowedActions(baseline), traceId);
  }

  private createBaseline(
    body: Record<string, unknown>,
    request: CollabRequest,
    traceId: string,
  ): CollabRawResponse {
    const actionError = this.authorizeAction("baseline.create", "POST", "/baselines", traceId);
    if (actionError) return actionError;
    const bad = unknownField(body, new Set(["scope", "requirement_id", "snapshot", "target", "proof"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const scopeResult = this.validateScope(body.scope);
    if (scopeResult !== "ok") return this.error(400, "INVALID_FIELD", "Invalid scope", scopeResult, traceId);
    const requirementId = asString(body.requirement_id);
    if (!requirementId) return this.error(400, "INVALID_FIELD", "requirement_id is required", "requirement_id", traceId);
    const requirement = this.requirements.get(requirementId);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    if (this.currentBaseline(requirementId)) {
      return this.error(
        409,
        "INVALID_EDGE",
        "A confirmed baseline already exists; create a change request instead",
        "requirement_id",
        traceId,
      );
    }
    const normalized = normalizeSnapshot(body.snapshot);
    if (!normalized.snapshot) {
      return this.error(400, "INVALID_FIELD", "Invalid snapshot", normalized.error, traceId);
    }
    const missing = snapshotMissingField(normalized.snapshot);
    if (missing) {
      return this.error(400, "INVALID_FIELD", `${missing} is required in the baseline snapshot`, `snapshot.${missing}`, traceId);
    }
    const target = asString(body.target);
    if (!target) return this.error(400, "INVALID_FIELD", "target is required", "target", traceId);
    const proofResult = normalizeProof(body.proof, false);
    if (proofResult.error) return this.error(400, "INVALID_FIELD", "Invalid proof", proofResult.error, traceId);
    return this.replay(request, () => {
      const existing = this.baselinesFor(requirementId);
      const no = existing.reduce((max, baseline) => Math.max(max, baseline.no), 0) + 1;
      const baseline: Baseline = {
        id: this.uuid(),
        requirement_id: requirementId,
        requirement_title: requirement.title,
        no,
        status: "draft",
        snapshot: { ...normalized.snapshot!, title: normalized.snapshot!.title || requirement.title },
        target,
        proof: proofResult.proof,
        confirmed_by: null,
        confirmed_at: null,
        source_change_id: null,
        supersedes_baseline_id: null,
        superseded_by_baseline_id: null,
        event_id: null,
        sync_status: null,
        scope: requirement.scope,
        rev: 1,
        created_by: this.actor?.id,
        created_by_name: this.actor?.name,
        created_at: this.now(),
        updated_at: this.now(),
        allowed_actions: [],
      };
      this.baselines.push(baseline);
      return this.ok(this.presentBaseline(baseline), this.baselineAllowedActions(baseline), traceId);
    });
  }

  private confirmBaseline(
    id: string,
    body: Record<string, unknown>,
    request: CollabRequest,
    traceId: string,
  ): CollabRawResponse {
    const visibility = this.authorizeRead("baseline.read", "POST", `/baselines/${id}/confirm`, traceId);
    if (visibility) return visibility;
    const actionError = this.authorizeAction("baseline.confirm", "POST", `/baselines/${id}/confirm`, traceId, {
      humanOnly: true,
    });
    if (actionError) return actionError;
    const baseline = this.baselines.find((b) => b.id === id);
    if (!baseline) return this.error(404, "NOT_FOUND", "Baseline not found", undefined, traceId);
    const bad = unknownField(body, new Set(["proof"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const proofResult = normalizeProof(body.proof, true);
    if (!proofResult.proof) {
      return this.error(400, "INVALID_FIELD", "proof is required", proofResult.error, traceId);
    }
    return this.replay(request, () => {
      if (baseline.status !== "draft") {
        return this.error(409, "INVALID_FIELD", "Baseline is immutable after confirmation; create a change request", undefined, traceId);
      }
      if (!baseline.source_change_id && this.currentBaseline(baseline.requirement_id)) {
        return this.error(
          409,
          "INVALID_EDGE",
          "A confirmed baseline already exists; create a change request instead",
          "requirement_id",
          traceId,
        );
      }
      const ifMatch = this.checkIfMatch(baseline.rev, request, traceId);
      if (ifMatch) return ifMatch;
      const requirement = this.requirements.get(baseline.requirement_id);
      const result = this.confirmBaselineRecord(baseline, requirement, proofResult.proof!, traceId);
      return this.ok(result, ["view", "history"], traceId);
    });
  }

  private confirmBaselineRecord(
    baseline: Baseline,
    requirement: RequirementRecord | undefined,
    proof: Proof,
    traceId: string,
  ): BaselineConfirmResult {
    for (const other of this.baselines) {
      if (
        other.id !== baseline.id &&
        other.requirement_id === baseline.requirement_id &&
        other.status === "confirmed"
      ) {
        other.status = "superseded";
        other.superseded_by_baseline_id = baseline.id;
        other.rev += 1;
        other.updated_at = this.now();
      }
    }
    const confirmedAt = this.now();
    baseline.status = "confirmed";
    baseline.proof = proof;
    baseline.confirmed_by = this.actor?.id ?? null;
    baseline.confirmed_by_name = this.actor?.name ?? null;
    baseline.confirmed_at = confirmedAt;
    baseline.rev += 1;
    baseline.updated_at = confirmedAt;
    const event = this.emit({
      type: "demand.baseline.confirmed",
      requirementId: baseline.requirement_id,
      scope: baseline.scope ?? requirement?.scope,
      traceId,
      refs: { requirement_id: baseline.requirement_id, baseline_id: baseline.id, ...(baseline.source_change_id ? { change_id: baseline.source_change_id } : {}) },
      payload: {
        baseline_id: baseline.id,
        requirement_id: baseline.requirement_id,
        no: baseline.no,
        source_version: this.nextSourceVersion(baseline.requirement_id),
        snapshot: baseline.snapshot,
        target: baseline.target,
        acceptance_refs: [],
        proof,
      },
    });
    baseline.event_id = event.event_id;
    baseline.sync_status = "pending";
    if (requirement) {
      requirement.current_baseline_id = baseline.id;
      requirement.current_baseline_no = baseline.no;
      requirement.baseline_confirmed = true;
      if (!MATERIALIZED_STATES.has(requirement.state) || requirement.state === "baselined") {
        if (["reviewing", "to_baseline_confirm", "clarifying", "draft"].includes(requirement.state)) {
          requirement.state = "baselined";
          requirement.allowed_transitions = allowedTransitions("baselined");
          requirement.reopen_transitions = reopenTransitionsFor("baselined");
        }
      }
      requirement.rev += 1;
      requirement.updated_at = confirmedAt;
    }
    return {
      baseline_id: baseline.id,
      requirement_id: baseline.requirement_id,
      no: baseline.no,
      target: baseline.target,
      event_id: event.event_id,
      confirmed_at: confirmedAt,
    };
  }

  private nextSourceVersion(requirementId: string): number {
    const confirmed = this.baselines.filter(
      (b) => b.requirement_id === requirementId && b.status === "confirmed",
    );
    const maxNo = confirmed.reduce((max, b) => Math.max(max, b.no), 0);
    return Math.max(1, maxNo);
  }

  // --- changes -----------------------------------------------------------

  private changeRequirementId(change: ChangeRequest): string {
    return change.requirement_id;
  }

  private listChanges(query: URLSearchParams, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("change.read", "GET", "/changes", traceId);
    if (visibility) return visibility;
    const requirementId = query.get("requirement_id");
    const items = this.changes
      .filter((change) => !requirementId || this.changeRequirementId(change) === requirementId)
      .map((change) => this.presentChange(change));
    return this.list(items, traceId);
  }

  private getChange(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("change.read", "GET", `/changes/${id}`, traceId);
    if (visibility) return visibility;
    const change = this.changes.find((c) => c.id === id);
    if (!change) return this.error(404, "NOT_FOUND", "Change request not found", undefined, traceId);
    return this.ok(this.presentChange(change), this.changeAllowedActions(change), traceId);
  }

  private createChange(body: Record<string, unknown>, request: CollabRequest, traceId: string): CollabRawResponse {
    const actionError = this.authorizeAction("change.create", "POST", "/changes", traceId);
    if (actionError) return actionError;
    const bad = unknownField(body, new Set(["scope", "from_id", "reason", "delta", "impact"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const scopeResult = this.validateScope(body.scope);
    if (scopeResult !== "ok") return this.error(400, "INVALID_FIELD", "Invalid scope", scopeResult, traceId);
    const fromId = asString(body.from_id);
    if (!fromId) return this.error(400, "INVALID_FIELD", "from_id is required", "from_id", traceId);
    const reason = asString(body.reason);
    if (!reason.trim()) return this.error(400, "INVALID_FIELD", "reason is required", "reason", traceId);
    const source = this.baselines.find((b) => b.id === fromId);
    if (!source) return this.error(404, "NOT_FOUND", "Source baseline not found", undefined, traceId);
    const requirement = this.requirements.get(source.requirement_id);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    const current = this.currentBaseline(requirement.id);
    if (!current) {
      return this.error(409, "BASELINE_REQUIRED", "Operation requires a confirmed baseline", undefined, traceId);
    }
    if (current.id !== source.id) {
      return this.error(409, "REV_CONFLICT", "Source baseline is not the current confirmed baseline", "from_id", traceId);
    }
    const deltaResult = normalizeDelta(body.delta, source.snapshot);
    if (!deltaResult.delta) {
      return this.error(400, "INVALID_FIELD", "Invalid delta", deltaResult.error, traceId);
    }
    const impact = normalizeImpact(body.impact);
    if (!impact) return this.error(400, "INVALID_FIELD", "impact is required", "impact", traceId);
    return this.replay(request, () => {
      const change: ChangeRequest = {
        id: this.uuid(),
        requirement_id: requirement.id,
        from_id: source.id,
        from_no: source.no,
        to_baseline_id: null,
        to_baseline_no: null,
        reason: reason.trim(),
        delta: deltaResult.delta!,
        impact,
        status: "pending",
        proposed_by: this.actor?.id ?? null,
        proposed_by_name: this.actor?.name ?? null,
        decided_by: null,
        decided_by_name: null,
        decided_at: null,
        proof: null,
        event_id: null,
        scope: requirement.scope,
        rev: 1,
        created_at: this.now(),
        updated_at: this.now(),
        allowed_actions: [],
      };
      this.changes.push(change);
      this.emit({
        type: "demand.change.created",
        requirementId: requirement.id,
        scope: requirement.scope,
        traceId,
        refs: { requirement_id: requirement.id, change_id: change.id, baseline_id: source.id },
        payload: { change_id: change.id, requirement_id: requirement.id, from_id: source.id },
      });
      return this.ok(this.presentChange(change), this.changeAllowedActions(change), traceId);
    });
  }

  private updateChange(
    id: string,
    body: Record<string, unknown>,
    request: CollabRequest,
    traceId: string,
  ): CollabRawResponse {
    const visibility = this.authorizeRead("change.read", "PATCH", `/changes/${id}`, traceId);
    if (visibility) return visibility;
    const actionError = this.authorizeAction("change.update", "PATCH", `/changes/${id}`, traceId);
    if (actionError) return actionError;
    const change = this.changes.find((c) => c.id === id);
    if (!change) return this.error(404, "NOT_FOUND", "Change request not found", undefined, traceId);
    const bad = unknownField(body, new Set(["reason", "delta", "impact"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const reason = body.reason === undefined ? change.reason : asString(body.reason);
    if (!reason.trim()) return this.error(400, "INVALID_FIELD", "reason is required", "reason", traceId);
    let delta = change.delta;
    if (body.delta !== undefined) {
      const source = this.baselines.find((b) => b.id === change.from_id);
      if (!source) return this.error(409, "REV_CONFLICT", "Source baseline is no longer available", "from_id", traceId);
      const parsed = normalizeDelta(body.delta, source.snapshot);
      if (!parsed.delta) return this.error(400, "INVALID_FIELD", "Invalid delta", parsed.error, traceId);
      delta = parsed.delta;
    }
    let impact = change.impact;
    if (body.impact !== undefined) {
      const parsed = normalizeImpact(body.impact);
      if (!parsed) return this.error(400, "INVALID_FIELD", "Invalid impact", "impact", traceId);
      impact = parsed;
    }
    return this.replay(request, () => {
      if (!["draft", "assessing", "pending"].includes(change.status)) {
        return this.error(409, "INVALID_FIELD", "Only unconfirmed change requests can be edited", undefined, traceId);
      }
      const ifMatch = this.checkIfMatch(change.rev, request, traceId);
      if (ifMatch) return ifMatch;
      change.reason = reason.trim();
      change.delta = delta;
      change.impact = impact;
      change.rev += 1;
      change.updated_at = this.now();
      return this.ok(this.presentChange(change), this.changeAllowedActions(change), traceId);
    });
  }

  private archiveChange(id: string, request: CollabRequest, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("change.read", "DELETE", `/changes/${id}`, traceId);
    if (visibility) return visibility;
    const actionError = this.authorizeAction("change.archive", "DELETE", `/changes/${id}`, traceId);
    if (actionError) return actionError;
    const change = this.changes.find((c) => c.id === id);
    if (!change) return this.error(404, "NOT_FOUND", "Change request not found", undefined, traceId);
    return this.replay(request, () => {
      if (!["draft", "assessing", "pending"].includes(change.status)) {
        return this.error(409, "INVALID_FIELD", "Only unconfirmed change drafts can be archived", undefined, traceId);
      }
      const ifMatch = this.checkIfMatch(change.rev, request, traceId);
      if (ifMatch) return ifMatch;
      change.status = "closed";
      change.rev += 1;
      change.updated_at = this.now();
      return this.ok(this.presentChange(change), this.changeAllowedActions(change), traceId);
    });
  }

  private decideChange(
    id: string,
    body: Record<string, unknown>,
    request: CollabRequest,
    traceId: string,
  ): CollabRawResponse {
    const visibility = this.authorizeRead("change.read", "POST", `/changes/${id}/decide`, traceId);
    if (visibility) return visibility;
    const actionError = this.authorizeAction("change.decide", "POST", `/changes/${id}/decide`, traceId, {
      humanOnly: true,
    });
    if (actionError) return actionError;
    const change = this.changes.find((c) => c.id === id);
    if (!change) return this.error(404, "NOT_FOUND", "Change request not found", undefined, traceId);
    const bad = unknownField(body, new Set(["result", "proof"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const result = asString(body.result);
    if (result !== "approved" && result !== "rejected") {
      return this.error(400, "INVALID_FIELD", "result must be approved or rejected", "result", traceId);
    }
    const proofResult = normalizeProof(body.proof, true);
    if (!proofResult.proof) return this.error(400, "INVALID_FIELD", "proof is required", proofResult.error, traceId);
    return this.replay(request, () => {
      if (!["draft", "assessing", "pending"].includes(change.status)) {
        return this.error(409, "INVALID_EDGE", `Change request is already ${change.status}`, undefined, traceId);
      }
      const ifMatch = this.checkIfMatch(change.rev, request, traceId);
      if (ifMatch) return ifMatch;
      const requirement = this.requirements.get(change.requirement_id);
      if (result === "rejected") {
        change.status = "rejected";
        change.decided_by = this.actor?.id ?? null;
        change.decided_by_name = this.actor?.name ?? null;
        change.decided_at = this.now();
        change.proof = proofResult.proof!;
        change.rev += 1;
        change.updated_at = change.decided_at;
        this.emit({
          type: "demand.change.rejected",
          requirementId: change.requirement_id,
          scope: change.scope,
          traceId,
          refs: { requirement_id: change.requirement_id, change_id: change.id, baseline_id: change.from_id },
          payload: { change_id: change.id, from_id: change.from_id, result: "rejected" },
        });
        const decision: ChangeDecideResult = {
          change_id: change.id,
          status: "rejected",
          baseline_id: null,
          baseline_no: null,
          event_id: null,
          decided_by: change.decided_by,
          decided_at: change.decided_at,
        };
        return this.ok(decision, ["view"], traceId);
      }
      const source = this.baselines.find((b) => b.id === change.from_id);
      if (!source || source.status !== "confirmed") {
        return this.error(409, "REV_CONFLICT", "Source baseline is no longer current", "from_id", traceId);
      }
      const nextNo = this.baselinesFor(change.requirement_id).reduce((max, b) => Math.max(max, b.no), 0) + 1;
      const nextBaseline: Baseline = {
        id: this.uuid(),
        requirement_id: change.requirement_id,
        requirement_title: requirement?.title ?? source.requirement_title,
        no: nextNo,
        status: "draft",
        snapshot: { ...applyDeltaToSnapshot(source.snapshot, change.delta), title: source.snapshot.title || requirement?.title || "" },
        target: source.target,
        proof: proofResult.proof!,
        confirmed_by: null,
        confirmed_at: null,
        source_change_id: change.id,
        supersedes_baseline_id: source.id,
        superseded_by_baseline_id: null,
        event_id: null,
        sync_status: null,
        scope: source.scope,
        rev: 1,
        created_by: this.actor?.id,
        created_by_name: this.actor?.name,
        created_at: this.now(),
        updated_at: this.now(),
        allowed_actions: [],
      };
      this.baselines.push(nextBaseline);
      const confirmed = this.confirmBaselineRecord(nextBaseline, requirement, proofResult.proof!, traceId);
      change.status = "confirmed";
      change.to_baseline_id = nextBaseline.id;
      change.to_baseline_no = nextNo;
      change.event_id = confirmed.event_id;
      change.decided_by = this.actor?.id ?? null;
      change.decided_by_name = this.actor?.name ?? null;
      change.decided_at = confirmed.confirmed_at;
      change.proof = proofResult.proof!;
      change.rev += 1;
      change.updated_at = confirmed.confirmed_at;
      this.emit({
        type: "demand.change.confirmed",
        requirementId: change.requirement_id,
        scope: change.scope,
        traceId,
        refs: { requirement_id: change.requirement_id, change_id: change.id, baseline_id: nextBaseline.id },
        payload: { change_id: change.id, baseline_id: nextBaseline.id, no: nextNo },
      });
      const decision: ChangeDecideResult = {
        change_id: change.id,
        status: "confirmed",
        baseline_id: nextBaseline.id,
        baseline_no: nextNo,
        event_id: confirmed.event_id,
        decided_by: change.decided_by,
        decided_at: confirmed.confirmed_at,
      };
      return this.ok(decision, ["view", "compare", "history"], traceId);
    });
  }

  // --- events ------------------------------------------------------------

  private emit(input: {
    type: string;
    requirementId: string;
    scope?: CollabScope;
    traceId: string;
    refs?: Record<string, unknown>;
    payload?: Record<string, unknown>;
  }): CollabEvent {
    const streamId = `requirement:${input.requirementId}`;
    const seq = this.events.filter((event) => event.stream_id === streamId).length + 1;
    const event: CollabEvent = {
      event_id: this.uuid(),
      tenant_id: this.tenantId,
      scope: input.scope ?? this.defaultScope(),
      source: "demand",
      stream_id: streamId,
      seq,
      schema_version: "v0.1",
      type: input.type,
      actor: this.actor
        ? {
            type: this.actor.type,
            id: this.actor.id,
            ...(this.actor.name ? { name: this.actor.name } : {}),
          }
        : { type: "system", id: null },
      occurred_at: this.now(),
      trace_id: input.traceId,
      refs: { requirement_id: input.requirementId, ...(input.refs ?? {}) },
      payload: input.payload ?? {},
    };
    this.events.push(event);
    return event;
  }

  private listEvents(query: URLSearchParams, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("event.read", "GET", "/events", traceId);
    if (visibility) return visibility;
    const requirementId = query.get("requirement_id");
    const entity = query.get("entity");
    const entityId = entity?.startsWith("requirement:") ? entity.slice("requirement:".length) : entity;
    const since = query.get("since");
    const items = this.events.filter((event) => {
      const reqId = typeof event.refs?.requirement_id === "string" ? event.refs.requirement_id : undefined;
      if (requirementId && reqId !== requirementId && event.stream_id !== `requirement:${requirementId}`) return false;
      if (entityId && reqId !== entityId && event.stream_id !== `requirement:${entityId}`) return false;
      if (since && event.occurred_at < since) return false;
      return true;
    });
    return this.list(items, traceId);
  }
}

function parseClock(value: string): number {
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : Date.parse("2026-12-27T10:00:00Z");
}

const REOPEN_SOURCE_STATES = new Set(["rejected", "cancelled", "closed", "suspended", "done"]);

function reopenTransitionsFor(state: string, transitions: string[] = allowedTransitions(state)): string[] {
  if (!REOPEN_SOURCE_STATES.has(state)) return [];
  return transitions.filter((to) => !REOPEN_SOURCE_STATES.has(to));
}

function allowedTransitions(state: string): string[] {
  if (state === "closed") return ["reviewing", "suspended"];
  if (state === "suspended") return ["reviewing", "closed"];
  if (state === "rejected" || state === "cancelled") return ["clarifying", "reviewing"];
  if (state === "done") return ["reviewing", "closed"];
  if (state === "reviewing" || state === "to_baseline_confirm" || state === "draft" || state === "clarifying") {
    return ["to_baseline_confirm", "suspended", "closed"];
  }
  return ["suspended", "closed"];
}

export function createSimulatedCollabClient(options: SimulatorOptions = {}): {
  simulator: CollabContractSimulator;
  client: CollabClient;
} {
  const simulator = new CollabContractSimulator(options);
  return { simulator, client: simulator.asClient() };
}
