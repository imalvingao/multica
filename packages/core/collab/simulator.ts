import type {
  AcceptanceRef,
  Baseline,
  BaselineConfirmResult,
  BaselineRole,
  BaselineSnapshot,
  ChangeDecideResult,
  ChangeDelta,
  ChangeImpactAssessment,
  ChangeRequest,
  CollabEvent,
  CollabRequirement,
  CollabScope,
  CollabTemplate,
  Proof,
  ReviewRecord,
} from "./types";
import type { CollabRawResponse, CollabRequest, CollabTransport } from "./client";
import { CollabClient } from "./client";
import type { CollabErrorCode } from "./types";
import { applyDeltaToSnapshot } from "./baseline-diff";
import { isRequirementClosedState } from "./requirement-state";

/**
 * In-memory contract simulator for `/api/collab/v1` slices 03 (reviews,
 * baselines and change requests). It is a unit-test rail only: UI and client
 * tests run against it without a live server. Shapes and state names follow
 * the authoritative v0.1 contract (8922311d); real integration evidence is
 * produced against the Go server, never this simulator.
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
const DEFAULT_TEMPLATE_ID = "00000000-0000-4000-8000-000000000101";
const CHANGE_STATES = new Set(["draft", "assessing", "pending_confirm", "confirmed", "rejected", "merged"]);

const SNAPSHOT_KEYS = new Set([
  "title",
  "goal",
  "value",
  "objective",
  "target",
  "handover_target",
  "scope_boundary",
  "acceptance_criteria",
  "priority",
  "constraints",
  "roles",
  "dependency_risks",
  "dependencies_risks",
  "expected_at",
  "expected_time",
  "acceptance_refs",
]);
const PROOF_KEYS = new Set(["type", "ref", "note"]);
const IMPACT_KEYS = new Set([
  "affected_acceptance_criteria",
  "affected_epics",
  "affected_stories",
  "affected_iterations",
  "affected_versions",
  "affected_duration",
]);
const TRANSITION_KEYS = new Set(["to", "comment", "receivers", "values"]);
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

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

function asStringArray(value: unknown): string[] | null {
  if (!Array.isArray(value)) return null;
  const out: string[] = [];
  for (const item of value) {
    if (typeof item !== "string" || !item.trim()) return null;
    out.push(item.trim());
  }
  return out;
}

function parseRoles(value: unknown): BaselineRole[] | null {
  if (!Array.isArray(value) || value.length === 0) return null;
  const out: BaselineRole[] = [];
  for (const item of value) {
    if (typeof item === "string") {
      if (!item.trim()) return null;
      out.push(item.trim());
      continue;
    }
    if (!isPlainObject(item)) return null;
    const role = asString(item.role).trim();
    if (!role) return null;
    if ("users" in item) {
      const users = asStringArray(item.users);
      if (!users || users.length === 0) return null;
      if (users.some((user) => !UUID_RE.test(user) || user !== user.toLowerCase())) return null;
      out.push({ role, users });
    } else {
      out.push({ role });
    }
  }
  return out;
}

function normalizeSnapshot(raw: unknown, prefix = "snapshot", partial = false): { snapshot: BaselineSnapshot | null; error?: string } {
  if (!isPlainObject(raw)) return { snapshot: null, error: prefix };
  const bad = unknownField(raw, SNAPSHOT_KEYS);
  if (bad) return { snapshot: null, error: `${prefix}.${bad}` };
  for (const [key, value] of Object.entries(raw)) {
    if (value === null) return { snapshot: null, error: `${prefix}.${key}` };
  }
  for (const key of ["goal", "value", "objective", "target", "handover_target", "scope_boundary", "priority", "expected_at", "expected_time"]) {
    if (key in raw && (typeof raw[key] !== "string" || !(raw[key] as string).trim())) {
      return { snapshot: null, error: `${prefix}.${key}` };
    }
  }
  const stringField = (keys: string[], required = true): string | null | undefined => {
    let found: string | undefined;
    for (const key of keys) {
      if (!(key in raw)) continue;
      if (typeof raw[key] !== "string") return null;
      const trimmed = (raw[key] as string).trim();
      if (!trimmed) return null;
      found = trimmed;
      break;
    }
    if (found === undefined && required && !partial) return null;
    return found ?? "";
  };
  const goal = stringField(["goal", "value", "objective"]);
  const target = stringField(["target", "handover_target"]);
  const scopeBoundary = stringField(["scope_boundary"], false);
  const priority = stringField(["priority"], false);
  const expectedAt = stringField(["expected_at", "expected_time"], false);
  if (goal === null || target === null || scopeBoundary === null || priority === null || expectedAt === null) {
    return { snapshot: null, error: `${prefix}.field` };
  }
  const title = "title" in raw ? asString(raw.title).trim() : "";
  let acceptanceCriteria: string[] = [];
  if ("acceptance_criteria" in raw) {
    if (typeof raw.acceptance_criteria === "string" && raw.acceptance_criteria.trim()) {
      acceptanceCriteria = [raw.acceptance_criteria.trim()];
    } else {
      const parsed = asStringArray(raw.acceptance_criteria);
      if (!parsed || parsed.length === 0) return { snapshot: null, error: `${prefix}.acceptance_criteria` };
      acceptanceCriteria = parsed;
    }
  }
  let constraints: string[] = [];
  if ("constraints" in raw) {
    const parsed = asStringArray(raw.constraints);
    if (!parsed || parsed.length === 0) return { snapshot: null, error: `${prefix}.constraints` };
    constraints = parsed;
  }
  let roles: BaselineRole[] = [];
  if ("roles" in raw) {
    const parsed = parseRoles(raw.roles);
    if (!parsed) return { snapshot: null, error: `${prefix}.roles` };
    roles = parsed;
  }
  let dependencyRisks: string[] = [];
  if ("dependency_risks" in raw || "dependencies_risks" in raw) {
    const val = "dependency_risks" in raw ? raw.dependency_risks : raw.dependencies_risks;
    const parsed = asStringArray(val);
    if (!parsed || parsed.length === 0) return { snapshot: null, error: `${prefix}.dependency_risks` };
    dependencyRisks = parsed;
  }
  return {
    snapshot: {
      title,
      goal: goal ?? "",
      target: target ?? "",
      scope_boundary: scopeBoundary ?? "",
      acceptance_criteria: acceptanceCriteria,
      priority: priority ?? "",
      constraints,
      roles,
      dependency_risks: dependencyRisks,
      expected_at: expectedAt ?? "",
    },
  };
}

function missingFinalSnapshotField(snapshot: BaselineSnapshot): string | null {
  if (!snapshot.title.trim()) return "title";
  if (!snapshot.goal.trim()) return "goal";
  if (!snapshot.target.trim()) return "target";
  if (!snapshot.scope_boundary.trim()) return "scope_boundary";
  if (snapshot.acceptance_criteria.length === 0) return "acceptance_criteria";
  if (!snapshot.priority.trim()) return "priority";
  if (snapshot.constraints.length === 0) return "constraints";
  if (snapshot.roles.length === 0) return "roles";
  if (snapshot.dependency_risks.length === 0) return "dependency_risks";
  if (!snapshot.expected_at.trim()) return "expected_at";
  return null;
}

function normalizeImpact(raw: unknown): { impact: ChangeImpactAssessment | null; error?: string } {
  if (raw === undefined) {
    return {
      impact: {
        affected_acceptance_criteria: [],
        affected_epics: [],
        affected_stories: [],
        affected_iterations: [],
        affected_versions: [],
        affected_duration: "",
      },
    };
  }
  if (!isPlainObject(raw)) return { impact: null, error: "impact" };
  const bad = unknownField(raw, IMPACT_KEYS);
  if (bad) return { impact: null, error: `impact.${bad}` };
  const impact: ChangeImpactAssessment = {
    affected_acceptance_criteria: [],
    affected_epics: [],
    affected_stories: [],
    affected_iterations: [],
    affected_versions: [],
    affected_duration: "",
  };
  for (const key of [
    "affected_acceptance_criteria",
    "affected_epics",
    "affected_stories",
    "affected_iterations",
    "affected_versions",
  ] as const) {
    if (!(key in raw)) continue;
    if (raw[key] === null) return { impact: null, error: `impact.${key}` };
    const parsed = asStringArray(raw[key]);
    if (!parsed) return { impact: null, error: `impact.${key}` };
    impact[key] = parsed;
  }
  if ("affected_duration" in raw) {
    if (raw.affected_duration === null || typeof raw.affected_duration !== "string" || !raw.affected_duration.trim()) {
      return { impact: null, error: "impact.affected_duration" };
    }
    impact.affected_duration = raw.affected_duration.trim();
  }
  return { impact };
}

function normalizeAcceptanceRefs(raw: unknown): AcceptanceRef[] | null {
  if (raw === undefined || raw === null) return [];
  if (!Array.isArray(raw)) return null;
  const refs: AcceptanceRef[] = [];
  for (const item of raw) {
    if (!isPlainObject(item)) return null;
    const bad = unknownField(item, new Set(["kind", "criteria", "assignee"]));
    if (bad) return null;
    const kind = asString(item.kind).trim();
    const criteria = asString(item.criteria).trim();
    const assignee = asString(item.assignee).trim();
    if (!kind || !criteria || !assignee) return null;
    refs.push({ kind, criteria, assignee });
  }
  return refs;
}

function normalizeDelta(raw: unknown): { delta: ChangeDelta | null; error?: string } {
  if (raw === undefined) return { delta: {} };
  if (!isPlainObject(raw)) return { delta: null, error: "delta" };
  const bad = unknownField(raw, SNAPSHOT_KEYS);
  if (bad) return { delta: null, error: `delta.${bad}` };
  const delta: ChangeDelta = {};
  const parsed = normalizeSnapshot(raw, "delta", true);
  if (!parsed.snapshot) return { delta: null, error: parsed.error };
  const s = parsed.snapshot;
  if ("title" in raw) delta.title = s.title;
  if ("goal" in raw || "value" in raw || "objective" in raw) delta.goal = s.goal;
  if ("target" in raw || "handover_target" in raw) delta.target = s.target;
  if ("scope_boundary" in raw) delta.scope_boundary = s.scope_boundary;
  if ("acceptance_criteria" in raw) delta.acceptance_criteria = s.acceptance_criteria;
  if ("priority" in raw) delta.priority = s.priority;
  if ("constraints" in raw) delta.constraints = s.constraints;
  if ("roles" in raw) delta.roles = s.roles;
  if ("dependency_risks" in raw || "dependencies_risks" in raw) delta.dependency_risks = s.dependency_risks;
  if ("expected_at" in raw || "expected_time" in raw) delta.expected_at = s.expected_at;
  if ("acceptance_refs" in raw) {
    const refs = normalizeAcceptanceRefs(raw.acceptance_refs);
    if (!refs) return { delta: null, error: "delta.acceptance_refs" };
    delta.acceptance_refs = refs;
  }
  return { delta };
}

function normalizeProof(raw: unknown, required: boolean): { proof: Proof | null; error?: string } {
  if (raw == null) return required ? { proof: null, error: "proof" } : { proof: null };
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
      ref: ref.trim(),
      ...(asString(raw.note) ? { note: asString(raw.note) } : {}),
    },
  };
}

function templateEdges(state: string): string[] {
  if (state === "closed") return ["reviewing", "suspended"];
  if (state === "suspended") return ["reviewing", "closed"];
  if (state === "rejected" || state === "cancelled") return ["clarifying", "reviewing"];
  if (state === "done") return ["reviewing", "closed"];
  if (state === "reviewing" || state === "to_baseline_confirm" || state === "draft" || state === "clarifying") {
    return ["to_baseline_confirm", "suspended", "closed"];
  }
  return ["suspended", "closed"];
}

const TEMPLATE_STATES = [
  { code: "draft", name: "Draft", initial: true, terminal: false, baseline_confirmed: false },
  { code: "clarifying", name: "Clarifying", initial: false, terminal: false, baseline_confirmed: false },
  { code: "reviewing", name: "Reviewing", initial: false, terminal: false, baseline_confirmed: false },
  { code: "to_baseline_confirm", name: "Baseline confirmation", initial: false, terminal: false, baseline_confirmed: false },
  { code: "baselined", name: "Baselined", initial: false, terminal: false, baseline_confirmed: true },
  { code: "handing_over", name: "Handing over", initial: false, terminal: false, baseline_confirmed: false },
  { code: "in_development", name: "In development", initial: false, terminal: false, baseline_confirmed: false },
  { code: "accepting", name: "Accepting", initial: false, terminal: false, baseline_confirmed: false },
  { code: "done", name: "Done", initial: false, terminal: true, baseline_confirmed: false },
  { code: "closed", name: "Closed", initial: false, terminal: true, baseline_confirmed: false },
  { code: "suspended", name: "Suspended", initial: false, terminal: false, baseline_confirmed: false },
  { code: "rejected", name: "Rejected", initial: false, terminal: true, baseline_confirmed: false },
  { code: "cancelled", name: "Cancelled", initial: false, terminal: true, baseline_confirmed: false },
];

const TEMPLATE_EDGES = Array.from(
  new Set(
    TEMPLATE_STATES.flatMap((state) =>
      templateEdges(state.code).map((to) => `${state.code}->${to}`),
    ),
  ),
).map((pair) => {
  const [from, to] = pair.split("->") as [string, string];
  return { from, to };
});

export class CollabContractSimulator {
  actor: SimulatorActor | null;
  tenantId: string;
  workspaceId: string;
  projectId: string;
  requirements = new Map<string, CollabRequirement>();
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

  private defaultTemplate(): CollabTemplate {
    return {
      id: DEFAULT_TEMPLATE_ID,
      scope: this.defaultScope(),
      type: "requirement",
      name: "Requirement workflow",
      version: 1,
      state: "active",
      states: TEMPLATE_STATES,
      edges: TEMPLATE_EDGES,
      rev: 1,
    };
  }

  seedRequirement(input: Partial<CollabRequirement> & { id?: string } = {}): CollabRequirement {
    const id = input.id ?? this.uuid();
    const record: CollabRequirement = {
      id,
      title: input.title ?? "Add audit export",
      state: input.state ?? "reviewing",
      rev: input.rev ?? 1,
      scope: input.scope ?? this.defaultScope(),
      type: input.type ?? "requirement",
      template_id: input.template_id ?? DEFAULT_TEMPLATE_ID,
      template_version: input.template_version ?? 1,
      template_rev: input.template_rev ?? 1,
      ...(input.priority ? { priority: input.priority } : { priority: "high" }),
      ...(input.owner !== undefined ? { owner: input.owner } : {}),
      ...(input.values ? { values: input.values } : {}),
      roles: input.roles ?? [],
      current_baseline: input.current_baseline ?? null,
      handover_locked: input.handover_locked ?? false,
      archived: input.archived ?? false,
      created_by: input.created_by ?? this.actor?.id ?? this.uuid(),
      updated_by: input.updated_by ?? this.actor?.id ?? this.uuid(),
      created_at: input.created_at ?? this.now(),
      updated_at: input.updated_at ?? this.now(),
    };
    this.requirements.set(id, record);
    return record;
  }

  seedReview(input: {
    requirementId: string;
    result?: ReviewRecord["result"];
    opinion?: string;
    reviewerId?: string;
  }): ReviewRecord {
    const requirement = this.requirements.get(input.requirementId);
    const review: ReviewRecord = {
      id: this.uuid(),
      requirement_id: input.requirementId,
      result: input.result ?? "passed",
      opinion: input.opinion ?? "Reviewed",
      reviewer_id: input.reviewerId ?? this.actor?.id ?? this.uuid(),
      reviewer_type: this.actor?.type ?? "user",
      created_at: this.now(),
      rev: 1,
      ...(requirement?.scope ? { scope: requirement.scope } : {}),
    };
    this.reviews.push(review);
    return review;
  }

  seedBaseline(input: {
    requirementId: string;
    state?: Baseline["state"];
    status?: Baseline["state"];
    no?: number;
    snapshot?: Partial<BaselineSnapshot>;
    target?: string;
    proof?: Proof;
    confirmed_at?: string;
    acceptance_refs?: AcceptanceRef[];
  }): Baseline {
    const existing = this.baselines.filter((b) => b.requirement_id === input.requirementId);
    const state = input.state ?? input.status ?? "draft";
    const no = input.no ?? (state === "draft" ? 0 : existing.reduce((m, b) => Math.max(m, b.no), 0) + 1);
    const base = input.snapshot ?? {};
    const snapshot: BaselineSnapshot = {
      title: base.title ?? "Add audit export",
      goal: base.goal ?? "Provide audited export for compliance",
      target: base.target ?? input.target ?? "baseline_confirmed",
      scope_boundary: base.scope_boundary ?? "Workspace audit log export only",
      acceptance_criteria: base.acceptance_criteria ?? ["Export completes within 5 minutes", "All rows are authorized"],
      priority: base.priority ?? "high",
      constraints: base.constraints ?? ["No external credentials"],
      roles: base.roles ?? [{ role: "owner", users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"] }],
      dependency_risks: base.dependency_risks ?? ["Depends on audit storage retention"],
      expected_at: base.expected_at ?? "2027-01-15T00:00:00Z",
    };
    const baseline: Baseline = {
      id: this.uuid(),
      requirement_id: input.requirementId,
      requirement_title: this.requirements.get(input.requirementId)?.title ?? "Add audit export",
      no,
      state,
      title: snapshot.title,
      snapshot,
      target: input.target ?? snapshot.target,
      proof: input.proof ?? null,
      acceptance_refs: input.acceptance_refs ?? [],
      confirmed_by: state === "confirmed" ? this.actor?.id ?? null : null,
      confirmed_by_name: state === "confirmed" ? this.actor?.name ?? null : null,
      confirmed_at: state === "confirmed" ? input.confirmed_at ?? this.now() : null,
      source_change_id: null,
      source_baseline_id: null,
      scope: this.requirements.get(input.requirementId)?.scope ?? this.defaultScope(),
      rev: 1,
      created_by: this.actor?.id ?? this.uuid(),
      created_by_name: this.actor?.name ?? "Reviewer",
      created_at: this.now(),
      updated_at: this.now(),
    };
    this.baselines.push(baseline);
    const requirement = this.requirements.get(input.requirementId);
    if (requirement && state === "confirmed") {
      for (const other of this.baselines) {
        if (other.id !== baseline.id && other.requirement_id === requirement.id && other.state === "confirmed") {
          other.state = "superseded";
          other.rev += 1;
        }
      }
      requirement.current_baseline = baseline.id;
      requirement.rev += 1;
    }
    return baseline;
  }

  seedChange(input: {
    fromBaselineId: string;
    reason?: string;
    delta?: ChangeDelta;
    impact?: ChangeImpactAssessment;
    state?: ChangeRequest["state"];
    status?: ChangeRequest["state"];
    rev?: number;
  }): ChangeRequest {
    const source = this.baselines.find((b) => b.id === input.fromBaselineId);
    const requirementId = source?.requirement_id ?? "";
    const change: ChangeRequest = {
      id: this.uuid(),
      requirement_id: requirementId,
      from_id: input.fromBaselineId,
      to_id: null,
      kind: "standard",
      reason: input.reason ?? "Clarify acceptance criteria",
      delta: input.delta ?? {
        acceptance_criteria: ["Export completes within 3 minutes", "All rows are authorized"],
      },
      impact: input.impact ?? {
        affected_acceptance_criteria: ["Export completes within 5 minutes"],
        affected_epics: ["Epic A"],
        affected_stories: [],
        affected_iterations: [],
        affected_versions: [],
        affected_duration: "2 days",
      },
      state: input.state ?? input.status ?? "pending_confirm",
      decided_by: null,
      decided_by_name: null,
      decided_at: null,
      decision_proof: null,
      archived: false,
      scope: source?.scope ?? this.defaultScope(),
      rev: input.rev ?? 1,
      created_by: this.actor?.id,
      created_by_name: this.actor?.name ?? "Reviewer",
      created_at: this.now(),
      updated_at: this.now(),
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
    return this.baselines.find((b) => b.requirement_id === requirementId && b.state === "confirmed");
  }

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

    let match = /^\/templates\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) {
      return this.getTemplate(decodeURIComponent(match[1]!), traceId);
    }
    if (method === "GET" && pathname === "/templates") {
      const visibility = this.authorizeRead("template.read", "GET", "/templates", traceId);
      if (visibility) return visibility;
      return this.list([this.defaultTemplate()], traceId);
    }

    match = /^\/requirements\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) return this.getRequirement(decodeURIComponent(match[1]!), traceId);
    match = /^\/requirements\/([^/]+)\/transition$/.exec(pathname);
    if (method === "POST" && match) {
      return this.transitionRequirement(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }
    match = /^\/requirements\/([^/]+)\/reviews$/.exec(pathname);
    if (method === "GET" && match) return this.listReviews(decodeURIComponent(match[1]!), traceId);
    if (method === "POST" && match) {
      return this.createReview(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }
    match = /^\/reviews\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) return this.getReview(decodeURIComponent(match[1]!), traceId);

    if (method === "GET" && pathname === "/baselines") return this.listBaselines(query, traceId);
    if (method === "POST" && pathname === "/baselines") {
      return this.createBaseline(body as Record<string, unknown>, request, traceId);
    }
    match = /^\/baselines\/([^/]+)$/.exec(pathname);
    if (method === "GET" && match) return this.getBaseline(decodeURIComponent(match[1]!), traceId);
    match = /^\/baselines\/([^/]+)\/confirm$/.exec(pathname);
    if (method === "POST" && match) {
      return this.confirmBaseline(decodeURIComponent(match[1]!), body as Record<string, unknown>, request, traceId);
    }

    if (method === "GET" && pathname === "/changes") return this.listChanges(query, traceId);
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
    if (method === "GET" && pathname === "/events") return this.listEvents(query, traceId);
    return this.error(404, "NOT_FOUND", `Unknown route ${method} ${pathname}`, undefined, traceId);
  }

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
      body: { code, message, ...(field ? { field } : {}), trace_id: traceId, retryable },
    };
  }

  private deny(action: string, method: string, path: string, reason: string, traceId: string, status = 403, code: CollabErrorCode = "DENIED", field?: string) {
    this.audit.push({ action, result: "denied", reason, actor_type: this.actor?.type ?? "unknown", path, method });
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
    if (!this.has(permission)) return this.deny(permission, method, path, "Not found", traceId, 404, "NOT_FOUND");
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

  private replay<T extends CollabRawResponse>(request: CollabRequest, handler: () => T): T | CollabRawResponse {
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
    if (response.status < 400) this.idempotency.set(key, { fingerprint, response });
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

  private requirementAllowedActions(_requirement: CollabRequirement): string[] {
    const actions = ["view"];
    if (this.has("requirement.transition")) actions.push("transition");
    return actions;
  }

  private baselineAllowedActions(baseline: Baseline): string[] {
    const actions = ["view"];
    if (
      baseline.state === "draft" &&
      this.has("baseline.confirm") &&
      this.isHuman() &&
      !this.currentBaseline(baseline.requirement_id)
    ) {
      actions.push("confirm");
    }
    if (baseline.state === "confirmed") actions.push("history");
    return actions;
  }

  private changeAllowedActions(change: ChangeRequest): string[] {
    const actions = ["view"];
    if (change.archived) return actions;
    if (["draft", "assessing", "pending_confirm"].includes(change.state)) {
      if (this.has("change.update")) actions.push("update");
      if (this.has("change.archive")) actions.push("archive");
    }
    if (change.state === "pending_confirm" && this.has("change.decide") && this.isHuman()) {
      actions.push("decide");
    }
    return actions;
  }

  private presentRequirement(requirement: CollabRequirement): CollabRequirement {
    const copy = { ...requirement };
    delete copy.allowed_actions;
    return copy;
  }

  private presentBaseline(baseline: Baseline, requirementTitle?: string): Baseline {
    const copy = { ...baseline };
    delete copy.allowed_actions;
    if (requirementTitle) copy.requirement_title = requirementTitle;
    return copy;
  }

  private presentChange(change: ChangeRequest): ChangeRequest {
    const copy = { ...change };
    delete copy.allowed_actions;
    return copy;
  }

  // --- templates ---------------------------------------------------------

  private getTemplate(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("template.read", "GET", `/templates/${id}`, traceId);
    if (visibility) return visibility;
    const template = this.defaultTemplate();
    if (id !== template.id) return this.error(404, "NOT_FOUND", "Template not found", undefined, traceId);
    return this.ok(template, ["view"], traceId);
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
    const to = asString(body.to).trim();
    if (!to) return this.error(400, "INVALID_FIELD", "to is required", "to", traceId);
    const allowed = templateEdges(requirement.state);
    if (!allowed.includes(to)) {
      return this.error(422, "INVALID_EDGE", `Transition ${requirement.state} -> ${to} is not allowed`, "to", traceId);
    }
    const reopen = isRequirementClosedState(requirement.state);
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(requirement.rev, request, traceId);
      if (ifMatch) return ifMatch;
      const fromState = requirement.state;
      requirement.state = to;
      requirement.rev += 1;
      requirement.updated_at = this.now();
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

  // --- reviews -----------------------------------------------------------

  private listReviews(requirementId: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("review.read", "GET", `/requirements/${requirementId}/reviews`, traceId);
    if (visibility) return visibility;
    if (!this.requirements.has(requirementId)) {
      return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    }
    return this.list(this.reviews.filter((review) => review.requirement_id === requirementId), traceId);
  }

  private getReview(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("review.read", "GET", `/reviews/${id}`, traceId);
    if (visibility) return visibility;
    const review = this.reviews.find((item) => item.id === id);
    if (!review) return this.error(404, "NOT_FOUND", "Review not found", undefined, traceId);
    return this.ok(review, ["view"], traceId);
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
    if (!["passed", "returned", "rejected"].includes(result)) {
      return this.error(400, "INVALID_FIELD", "result must be passed, returned or rejected", "result", traceId);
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
        reviewer_type: this.actor?.type ?? "user",
        created_at: this.now(),
        rev: 1,
        ...(requirement.scope ? { scope: requirement.scope } : {}),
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
      .map((baseline) =>
        this.presentBaseline(baseline, this.requirements.get(baseline.requirement_id)?.title),
      );
    return this.list(items, traceId);
  }

  private getBaseline(id: string, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("baseline.read", "GET", `/baselines/${id}`, traceId);
    if (visibility) return visibility;
    const baseline = this.baselines.find((b) => b.id === id);
    if (!baseline) return this.error(404, "NOT_FOUND", "Baseline not found", undefined, traceId);
    const title = this.requirements.get(baseline.requirement_id)?.title;
    return this.ok(this.presentBaseline(baseline, title), this.baselineAllowedActions(baseline), traceId);
  }

  private createBaseline(body: Record<string, unknown>, request: CollabRequest, traceId: string): CollabRawResponse {
    const actionError = this.authorizeAction("baseline.create", "POST", "/baselines", traceId);
    if (actionError) return actionError;
    const bad = unknownField(body, new Set(["scope", "requirement_id", "snapshot", "target", "proof", "title", "acceptance_refs"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const scopeResult = this.validateScope(body.scope);
    if (scopeResult !== "ok") return this.error(400, "INVALID_FIELD", "Invalid scope", scopeResult, traceId);
    const requirementId = asString(body.requirement_id);
    if (!requirementId) return this.error(400, "INVALID_FIELD", "requirement_id is required", "requirement_id", traceId);
    const requirement = this.requirements.get(requirementId);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    const normalized = normalizeSnapshot(body.snapshot ?? {});
    if (!normalized.snapshot) {
      return this.error(400, "INVALID_FIELD", "Invalid snapshot", normalized.error, traceId);
    }
    const snapshot = { ...normalized.snapshot };
    snapshot.title = asString(body.title).trim() || snapshot.title || requirement.title;
    snapshot.target = asString(body.target).trim() || snapshot.target || "baseline_confirmed";
    if (!snapshot.title) return this.error(400, "INVALID_FIELD", "title is required", "title", traceId);
    if (!snapshot.target) return this.error(400, "INVALID_FIELD", "target is required", "target", traceId);
    const proofResult = normalizeProof(body.proof, false);
    if (proofResult.error) return this.error(400, "INVALID_FIELD", "Invalid proof", proofResult.error, traceId);
    const refs = normalizeAcceptanceRefs(body.acceptance_refs);
    if (!refs) return this.error(400, "INVALID_FIELD", "Invalid acceptance_refs", "acceptance_refs", traceId);
    return this.replay(request, () => {
      const baseline: Baseline = {
        id: this.uuid(),
        requirement_id: requirementId,
        requirement_title: requirement.title,
        no: 0,
        state: "draft",
        title: snapshot.title,
        snapshot,
        target: snapshot.target,
        proof: proofResult.proof,
        acceptance_refs: refs,
        confirmed_by: null,
        confirmed_at: null,
        source_change_id: null,
        source_baseline_id: null,
        scope: requirement.scope,
        rev: 1,
        created_by: this.actor?.id,
        created_by_name: this.actor?.name,
        created_at: this.now(),
        updated_at: this.now(),
      };
      this.baselines.push(baseline);
      return this.ok(this.presentBaseline(baseline, requirement.title), this.baselineAllowedActions(baseline), traceId, 201);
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
    const actionError = this.authorizeAction("baseline.confirm", "POST", `/baselines/${id}/confirm`, traceId, { humanOnly: true });
    if (actionError) return actionError;
    const baseline = this.baselines.find((b) => b.id === id);
    if (!baseline) return this.error(404, "NOT_FOUND", "Baseline not found", undefined, traceId);
    const bad = unknownField(body, new Set(["proof"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const proofResult = normalizeProof(body.proof, true);
    if (!proofResult.proof) return this.error(400, "INVALID_FIELD", "proof is required", proofResult.error, traceId);
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(baseline.rev, request, traceId);
      if (ifMatch) return ifMatch;
      if (baseline.state !== "draft") {
        return this.error(422, "INVALID_EDGE", "Only draft baselines can be confirmed", "state", traceId);
      }
      if (this.currentBaseline(baseline.requirement_id)) {
        return this.error(422, "INVALID_EDGE", "A confirmed baseline already exists; create a change request instead", "requirement_id", traceId);
      }
      const requirement = this.requirements.get(baseline.requirement_id);
      const reviews = this.reviews.filter((review) => review.requirement_id === baseline.requirement_id);
      const latest = reviews.at(-1);
      if (!latest || latest.result !== "passed") {
        return this.error(422, "EVIDENCE_REQUIRED", "baseline confirmation requires a passed review", undefined, traceId);
      }
      const missing = missingFinalSnapshotField(baseline.snapshot);
      if (missing) {
        return this.error(400, "INVALID_FIELD", `${missing} is required`, `snapshot.${missing}`, traceId);
      }
      const result = this.confirmBaselineRecord(baseline, requirement, proofResult.proof!, traceId);
      return this.ok(result, ["view", "history"], traceId);
    });
  }

  private confirmBaselineRecord(
    baseline: Baseline,
    requirement: CollabRequirement | undefined,
    proof: Proof,
    traceId: string,
    opts: { sourceBaselineId?: string; sourceChangeId?: string } = {},
  ): BaselineConfirmResult {
    const confirmedAt = this.now();
    const nextNo = this.baselinesFor(baseline.requirement_id).reduce((max, b) => Math.max(max, b.no), 0) + 1;
    for (const other of this.baselines) {
      if (other.id !== baseline.id && other.requirement_id === baseline.requirement_id && other.state === "confirmed") {
        other.state = "superseded";
        other.rev += 1;
        other.updated_at = confirmedAt;
      }
    }
    baseline.no = nextNo;
    baseline.state = "confirmed";
    baseline.proof = proof;
    baseline.confirmed_by = this.actor?.id ?? null;
    baseline.confirmed_by_name = this.actor?.name ?? null;
    baseline.confirmed_at = confirmedAt;
    baseline.source_baseline_id = opts.sourceBaselineId ?? baseline.source_baseline_id ?? null;
    baseline.source_change_id = opts.sourceChangeId ?? baseline.source_change_id ?? null;
    baseline.rev += 1;
    baseline.updated_at = confirmedAt;
    const event = this.emit({
      type: "demand.baseline.confirmed",
      requirementId: baseline.requirement_id,
      scope: baseline.scope ?? requirement?.scope,
      traceId,
      refs: {
        requirement_id: baseline.requirement_id,
        baseline_id: baseline.id,
        ...(baseline.source_change_id ? { change_id: baseline.source_change_id } : {}),
      },
      payload: {
        baseline_id: baseline.id,
        requirement_id: baseline.requirement_id,
        no: baseline.no,
        source_version: Math.max(1, nextNo - 1),
        snapshot: baseline.snapshot,
        target: baseline.target,
        acceptance_refs: baseline.acceptance_refs,
        proof,
      },
    });
    if (requirement) {
      requirement.current_baseline = baseline.id;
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

  // --- changes -----------------------------------------------------------

  private listChanges(query: URLSearchParams, traceId: string): CollabRawResponse {
    const visibility = this.authorizeRead("change.read", "GET", "/changes", traceId);
    if (visibility) return visibility;
    const requirementId = query.get("requirement_id");
    const items = this.changes
      .filter((change) => !requirementId || change.requirement_id === requirementId)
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
    const bad = unknownField(body, new Set(["scope", "requirement_id", "from_id", "reason", "delta", "impact", "kind"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const scopeResult = this.validateScope(body.scope);
    if (scopeResult !== "ok") return this.error(400, "INVALID_FIELD", "Invalid scope", scopeResult, traceId);
    const fromId = asString(body.from_id);
    if (!fromId) return this.error(400, "INVALID_FIELD", "from_id is required", "from_id", traceId);
    const reason = asString(body.reason);
    if (!reason.trim()) return this.error(400, "INVALID_FIELD", "reason is required", "reason", traceId);
    const source = this.baselines.find((b) => b.id === fromId);
    if (!source) return this.error(404, "NOT_FOUND", "Source baseline not found", undefined, traceId);
    if (source.state !== "confirmed") {
      return this.error(422, "INVALID_EDGE", "change requests must start from a confirmed baseline", "from_id", traceId);
    }
    const requirement = this.requirements.get(source.requirement_id);
    if (!requirement) return this.error(404, "NOT_FOUND", "Requirement not found", undefined, traceId);
    if (body.requirement_id !== undefined && asString(body.requirement_id) !== source.requirement_id) {
      return this.error(422, "SCOPE_MISMATCH", "requirement_id does not match the source baseline", "requirement_id", traceId);
    }
    if (requirement.current_baseline !== source.id) {
      return this.error(422, "INVALID_EDGE", "change requests must start from the current confirmed baseline", "from_id", traceId);
    }
    const deltaResult = normalizeDelta(body.delta);
    if (!deltaResult.delta) return this.error(400, "INVALID_FIELD", "Invalid delta", deltaResult.error, traceId);
    const impactResult = normalizeImpact(body.impact);
    if (!impactResult.impact) return this.error(400, "INVALID_FIELD", "Invalid impact", impactResult.error, traceId);
    const kind = asString(body.kind) || "standard";
    if (!["standard", "temporary_insertion", "production_hotfix"].includes(kind)) {
      return this.error(400, "INVALID_FIELD", "kind must be standard, temporary_insertion, or production_hotfix", "kind", traceId);
    }
    return this.replay(request, () => {
      const change: ChangeRequest = {
        id: this.uuid(),
        requirement_id: requirement.id,
        from_id: source.id,
        to_id: null,
        kind,
        reason: reason.trim(),
        delta: deltaResult.delta!,
        impact: impactResult.impact!,
        state: "draft",
        decided_by: null,
        decided_by_name: null,
        decided_at: null,
        decision_proof: null,
        archived: false,
        scope: requirement.scope,
        rev: 1,
        created_by: this.actor?.id,
        created_by_name: this.actor?.name,
        created_at: this.now(),
        updated_at: this.now(),
      };
      this.changes.push(change);
      return this.ok(this.presentChange(change), this.changeAllowedActions(change), traceId, 201);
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
    const bad = unknownField(body, new Set(["reason", "delta", "impact", "state"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    if (body.reason === undefined && body.delta === undefined && body.impact === undefined && body.state === undefined) {
      return this.error(400, "INVALID_FIELD", "at least one editable field is required", undefined, traceId);
    }
    if (change.archived) return this.error(422, "INVALID_EDGE", "archived change requests cannot be modified", undefined, traceId);
    if (["confirmed", "rejected", "merged"].includes(change.state)) {
      return this.error(422, "INVALID_EDGE", "decided change requests cannot be modified", undefined, traceId);
    }
    const reason = body.reason === undefined ? change.reason : asString(body.reason);
    if (!reason.trim()) return this.error(400, "INVALID_FIELD", "reason is required", "reason", traceId);
    let delta = change.delta;
    if (body.delta !== undefined) {
      const parsed = normalizeDelta(body.delta);
      if (!parsed.delta) return this.error(400, "INVALID_FIELD", "Invalid delta", parsed.error, traceId);
      delta = parsed.delta;
    }
    let impact = change.impact;
    if (body.impact !== undefined) {
      const parsed = normalizeImpact(body.impact);
      if (!parsed.impact) return this.error(400, "INVALID_FIELD", "Invalid impact", parsed.error, traceId);
      impact = parsed.impact;
    }
    let nextState = change.state;
    if (body.state !== undefined) {
      const to = asString(body.state).trim();
      if (!CHANGE_STATES.has(to) || ["confirmed", "rejected", "merged"].includes(to)) {
        return this.error(400, "INVALID_FIELD", "state must be draft, assessing, or pending_confirm", "state", traceId);
      }
      if (to !== change.state) {
        const ok =
          (change.state === "draft" && to === "assessing") ||
          (change.state === "assessing" && to === "pending_confirm");
        if (!ok) {
          return this.error(422, "INVALID_EDGE", `change state transition from ${change.state} to ${to} is not allowed`, "state", traceId);
        }
      }
      nextState = to;
    }
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(change.rev, request, traceId);
      if (ifMatch) return ifMatch;
      change.reason = reason.trim();
      change.delta = delta;
      change.impact = impact;
      change.state = nextState;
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
    if (change.archived) return this.error(422, "INVALID_EDGE", "change request is already archived", undefined, traceId);
    if (["confirmed", "rejected", "merged"].includes(change.state)) {
      return this.error(422, "INVALID_EDGE", "only unconfirmed change requests can be archived", undefined, traceId);
    }
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(change.rev, request, traceId);
      if (ifMatch) return ifMatch;
      change.archived = true;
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
    const actionError = this.authorizeAction("change.decide", "POST", `/changes/${id}/decide`, traceId, { humanOnly: true });
    if (actionError) return actionError;
    const change = this.changes.find((c) => c.id === id);
    if (!change) return this.error(404, "NOT_FOUND", "Change request not found", undefined, traceId);
    const bad = unknownField(body, new Set(["result", "proof"]));
    if (bad) return this.error(400, "INVALID_FIELD", `Unknown field ${bad}`, bad, traceId);
    const rawResult = asString(body.result).toLowerCase();
    const result = ["approve", "approved", "confirm", "confirmed"].includes(rawResult)
      ? "confirmed"
      : ["reject", "rejected"].includes(rawResult)
        ? "rejected"
        : null;
    if (!result) {
      return this.error(400, "INVALID_FIELD", "result must be approve or reject", "result", traceId);
    }
    const proofResult = normalizeProof(body.proof, true);
    if (!proofResult.proof) return this.error(400, "INVALID_FIELD", "proof is required", proofResult.error, traceId);
    if (change.archived) return this.error(422, "INVALID_EDGE", "archived change requests cannot be decided", undefined, traceId);
    if (change.state !== "pending_confirm") {
      return this.error(422, "INVALID_EDGE", "only pending_confirm change requests can be decided", "state", traceId);
    }
    return this.replay(request, () => {
      const ifMatch = this.checkIfMatch(change.rev, request, traceId);
      if (ifMatch) return ifMatch;
      const requirement = this.requirements.get(change.requirement_id);
      if (result === "rejected") {
        change.state = "rejected";
        change.decided_by = this.actor?.id ?? null;
        change.decided_by_name = this.actor?.name ?? null;
        change.decided_at = this.now();
        change.decision_proof = proofResult.proof!;
        change.rev += 1;
        change.updated_at = change.decided_at;
        return this.ok(this.presentChange(change), this.changeAllowedActions(change), traceId);
      }
      const source = this.baselines.find((b) => b.id === change.from_id);
      if (!source || source.state !== "confirmed" || source.id !== requirement?.current_baseline) {
        return this.error(409, "REV_CONFLICT", "Source baseline is no longer current", "from_id", traceId);
      }
      const snapshot = applyDeltaToSnapshot(source.snapshot, change.delta);
      if (change.delta.acceptance_refs === undefined) {
        // source acceptance refs are preserved
      }
      const missing = missingFinalSnapshotField(snapshot);
      if (missing) {
        return this.error(400, "INVALID_FIELD", `${missing} is required`, `snapshot.${missing}`, traceId);
      }
      const nextBaseline: Baseline = {
        id: this.uuid(),
        requirement_id: change.requirement_id,
        requirement_title: requirement?.title ?? source.requirement_title,
        no: 0,
        state: "draft",
        title: snapshot.title || requirement?.title || "",
        snapshot,
        target: snapshot.target || source.target,
        proof: proofResult.proof!,
        acceptance_refs: change.delta.acceptance_refs ?? [...source.acceptance_refs],
        confirmed_by: null,
        confirmed_at: null,
        source_change_id: change.id,
        source_baseline_id: source.id,
        scope: source.scope,
        rev: 1,
        created_by: this.actor?.id,
        created_by_name: this.actor?.name,
        created_at: this.now(),
        updated_at: this.now(),
      };
      this.baselines.push(nextBaseline);
      const confirmed = this.confirmBaselineRecord(nextBaseline, requirement, proofResult.proof!, traceId, {
        sourceBaselineId: source.id,
        sourceChangeId: change.id,
      });
      change.state = "confirmed";
      change.to_id = nextBaseline.id;
      change.decided_by = this.actor?.id ?? null;
      change.decided_by_name = this.actor?.name ?? null;
      change.decided_at = confirmed.confirmed_at;
      change.decision_proof = proofResult.proof!;
      change.rev += 1;
      change.updated_at = confirmed.confirmed_at;
      this.emit({
        type: "demand.change.confirmed",
        requirementId: change.requirement_id,
        scope: change.scope,
        traceId,
        refs: { requirement_id: change.requirement_id, change_id: change.id, baseline_id: nextBaseline.id },
        payload: { change_id: change.id, baseline_id: nextBaseline.id, no: confirmed.no },
      });
      const decision: ChangeDecideResult = {
        ...this.presentChange(change),
        baseline_id: nextBaseline.id,
        event_id: confirmed.event_id,
        no: confirmed.no,
      };
      return this.ok(decision, ["view", "history"], traceId);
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
        ? { type: this.actor.type, id: this.actor.id, ...(this.actor.name ? { name: this.actor.name } : {}) }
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

export function createSimulatedCollabClient(options: SimulatorOptions = {}): {
  simulator: CollabContractSimulator;
  client: CollabClient;
} {
  const simulator = new CollabContractSimulator(options);
  return { simulator, client: simulator.asClient() };
}
