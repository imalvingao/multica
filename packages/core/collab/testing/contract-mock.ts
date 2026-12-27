/**
 * In-memory contract mock for collaboration v0.1 handover endpoints.
 *
 * Implements the HTTP surface documented in `docs/collab-v1-contract.md`
 * (T-00b, contract v0.1) closely enough to exercise the real API adapter,
 * TanStack Query hooks and React components at the network boundary:
 *
 *   GET  /api/collab/v1/handovers
 *   POST /api/collab/v1/handovers
 *   GET  /api/collab/v1/handovers/{id}
 *   POST /api/collab/v1/handovers/{id}/decide
 *   GET  /api/collab/v1/templates
 *
 * Enforced here: envelopes, `Idempotency-Key` (replay + `KEY_REUSED`),
 * `If-Match` / `REV_CONFLICT`, unknown body fields, receiver scope, the
 * in-flight lock (`HANDOVER_LOCKED`), state transitions, `allowed_actions`,
 * audit events and notification stubs. This is a TEST DOUBLE — it is not the
 * T-10a server and its behaviour is not evidence for 联调 (@10b-J).
 */
import type {
  Handover,
  HandoverAction,
  HandoverConfig,
  ReceiverDecision,
  ReceiverKind,
  RemindRecord,
  SubjectKind,
  SubjectRef,
} from "../schema";
import type { ScopeKind } from "../types";

export const MOCK_API_BASE = "/api/collab/v1";

export interface ContractMockPermissions {
  read?: boolean;
  create?: boolean;
  decide?: boolean;
}

export interface ContractMockOptions {
  tenantId?: string;
  workspaceId?: string;
  projectId?: string;
  actorId?: string;
  permissions?: ContractMockPermissions;
  /**
   * "extended" returns the REQ-MUL-002 §6.2 read-model fields (subject,
   * to_state, receivers, receiver_decisions, reminds, ...). "contract-only"
   * returns only the fields the T-00b handover sample documents, so tests can
   * verify the UI degrades gracefully against the strict contract sample.
   */
  readModel?: "extended" | "contract-only";
  templateConfig?: TemplateHandoverConfigInput | null;
  clockStart?: string;
}

export interface TemplateReceiverScopeInput {
  allowed_kinds?: ReceiverKind[];
  kinds?: ReceiverKind[];
  roles?: string[];
  user_ids?: string[];
  users?: { kind?: "user"; id: string; name?: string }[];
  agents?: { kind?: "agent"; id: string; name?: string }[];
}

export interface TemplateEdgeInput {
  from: string;
  to: string;
  label?: string;
  required_fields?: string[];
  defaults?: Record<string, unknown>;
  editable_fields?: string[];
  comment_required?: boolean;
  handover_required?: boolean;
  receiver_scope?: TemplateReceiverScopeInput;
}

export interface TemplateHandoverConfigInput {
  require_handover?: boolean;
  to_states?: string[];
  receiver_scope?: TemplateReceiverScopeInput;
  /** Optional explicit edges, used to model per-target receiver scopes. */
  edges?: TemplateEdgeInput[];
}

export interface RequirementRoleAssignmentInput {
  role: string;
  users: string[];
}

export interface MockRequestRecord {
  method: string;
  path: string;
  query: Record<string, string>;
  headers: Record<string, string>;
  body: unknown;
  status: number;
  response: unknown;
  traceId: string;
  replayed: boolean;
}

export interface MockAuditEvent {
  event_id: string;
  type:
    | "handover.created"
    | "handover.accepted"
    | "handover.partially_accepted"
    | "handover.rejected"
    | "handover.revoked"
    | "handover.reminded";
  handover_id: string;
  subject?: SubjectRef;
  actor_id: string;
  at: string;
  from_status?: string;
  to_status?: string;
  reason?: string;
  receiver_ids?: string[];
}

export interface MockNotification {
  id: string;
  type:
    | "handover.pending"
    | "handover.remind"
    | "handover.accepted"
    | "handover.partially_accepted"
    | "handover.rejected"
    | "handover.revoked";
  recipient_id: string;
  handover_id: string;
  actor_id: string;
  created_at: string;
}

export interface MockFailure {
  status: number;
  code: string;
  message?: string;
  field?: string;
  retryable?: boolean;
  times?: number;
}

export interface SeedHandoverInput {
  actor_id?: string;
  subject: SubjectRef;
  to_state: string;
  receivers: { kind: ReceiverKind; id: string }[];
  comment?: string;
  source_state?: string;
  created_at?: string;
  id?: string;
}

export interface HandoverContractMock {
  fetch: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  requests: MockRequestRecord[];
  events: MockAuditEvent[];
  notifications: MockNotification[];
  setActor: (actorId: string) => void;
  setPermissions: (permissions: ContractMockPermissions) => void;
  setReadModel: (mode: "extended" | "contract-only") => void;
  setTemplateConfig: (config: TemplateHandoverConfigInput | null) => void;
  setRequirementRoles: (
    requirementId: string,
    roles: RequirementRoleAssignmentInput[],
  ) => void;
  /** Directly seed a handover, bypassing HTTP (for setup of其他人的 records). */
  seedHandover: (input: SeedHandoverInput) => Handover;
  getHandoverRecord: (id: string) => Handover | undefined;
  listHandoverRecords: () => Handover[];
  /** State of the business subject after accepted transitions. */
  getSubjectState: (subject: SubjectRef, fallback?: string) => string | undefined;
  /** One-shot error injection for failure-path tests. */
  failNext: (failure: MockFailure) => void;
  advance: (ms: number) => void;
  reset: () => void;
}

interface IdempotencyEntry {
  fingerprint: string;
  status: number;
  body: unknown;
  traceId: string;
}

const DEFAULT_TENANT = "11111111-1111-4111-8111-111111111111";
const DEFAULT_WORKSPACE = "22222222-2222-4222-8222-222222222222";
const DEFAULT_PROJECT = "33333333-3333-4333-8333-333333333333";
const DEFAULT_ACTOR = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const DEFAULT_RECEIVER = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const DEFAULT_AGENT = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const UNKNOWN_RECEIVER = "dddddddd-dddd-4ddd-8ddd-dddddddddddd";

const KNOWN_USER_NAMES: Record<string, string> = {
  [DEFAULT_ACTOR]: "Casey Mock",
  [DEFAULT_RECEIVER]: "Riley Mock",
  [UNKNOWN_RECEIVER]: "Out Of Scope Mock",
};

export const CONTRACT_MOCK_IDS = {
  tenantId: DEFAULT_TENANT,
  workspaceId: DEFAULT_WORKSPACE,
  projectId: DEFAULT_PROJECT,
  actorId: DEFAULT_ACTOR,
  receiverId: DEFAULT_RECEIVER,
  agentId: DEFAULT_AGENT,
  unknownReceiverId: UNKNOWN_RECEIVER,
} as const;

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

class MockHttpError extends Error {
  readonly status: number;
  readonly code: string;
  readonly field?: string;
  readonly retryable?: boolean;
  constructor(
    status: number,
    code: string,
    message: string,
    field?: string,
    retryable?: boolean,
  ) {
    super(message);
    this.status = status;
    this.code = code;
    this.field = field;
    this.retryable = retryable;
  }
}

function jsonResponse(
  status: number,
  body: unknown,
  traceId: string,
  replayed = false,
): Response {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "X-Trace-ID": traceId,
  };
  if (replayed) headers["Idempotent-Replayed"] = "true";
  return new Response(JSON.stringify(body), { status, headers });
}

function readHeader(headers: Headers, name: string): string | null {
  return headers.get(name);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function assignNonEmpty(
  record: Record<string, unknown>,
  key: string,
  value: unknown,
) {
  if (value !== undefined) record[key] = value;
}

function decodeCursor(
  cursor: string,
): { t: string; s: string; w: string; p: string; o: number } | null {
  try {
    const binary = atob(cursor.replace(/-/g, "+").replace(/_/g, "/"));
    const bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0));
    const parsed = JSON.parse(new TextDecoder().decode(bytes)) as Record<
      string,
      unknown
    >;
    if (
      parsed &&
      typeof parsed.t === "string" &&
      typeof parsed.s === "string" &&
      typeof parsed.w === "string" &&
      typeof parsed.p === "string" &&
      typeof parsed.o === "number" &&
      Number.isInteger(parsed.o) &&
      parsed.o >= 0
    ) {
      return { t: parsed.t, s: parsed.s, w: parsed.w, p: parsed.p, o: parsed.o };
    }
    return null;
  } catch {
    return null;
  }
}

function encodeCursor(value: {
  t: string;
  s: string;
  w: string;
  p: string;
  o: number;
}): string {
  const bytes = new TextEncoder().encode(JSON.stringify(value));
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function createHandoverContractMock(
  options: ContractMockOptions = {},
): HandoverContractMock {
  const tenantId = options.tenantId ?? DEFAULT_TENANT;
  const workspaceId = options.workspaceId ?? DEFAULT_WORKSPACE;

  let actorId = options.actorId ?? DEFAULT_ACTOR;
  let permissions: Required<ContractMockPermissions> = {
    read: options.permissions?.read ?? true,
    create: options.permissions?.create ?? true,
    decide: options.permissions?.decide ?? true,
  };
  let readModel = options.readModel ?? "extended";
  let templateConfig: TemplateHandoverConfigInput | null =
    options.templateConfig === undefined
      ? {
          require_handover: true,
          to_states: ["in_progress", "in_review", "done"],
          receiver_scope: {
            allowed_kinds: ["user", "agent"],
            users: [
              { kind: "user", id: DEFAULT_ACTOR, name: KNOWN_USER_NAMES[DEFAULT_ACTOR] },
              { kind: "user", id: DEFAULT_RECEIVER, name: KNOWN_USER_NAMES[DEFAULT_RECEIVER] },
            ],
            agents: [{ kind: "agent", id: DEFAULT_AGENT, name: "Mock Agent" }],
          },
        }
      : options.templateConfig;

  let clockMs = options.clockStart
    ? Date.parse(options.clockStart)
    : Date.parse("2026-01-01T00:00:00.000Z");
  let sequence = 0;
  let traceCounter = 0;
  let eventCounter = 0;
  let notificationCounter = 0;

  let handovers = new Map<string, Handover>();
  const subjectStates = new Map<string, string>();
  const requirementRoles = new Map<string, RequirementRoleAssignmentInput[]>();
  let idempotency = new Map<string, IdempotencyEntry>();
  let pendingFailure: MockFailure | null = null;

  const requests: MockRequestRecord[] = [];
  const events: MockAuditEvent[] = [];
  const notifications: MockNotification[] = [];

  const now = () => new Date(clockMs).toISOString();
  const nextUuid = () => {
    sequence += 1;
    const hex = sequence.toString(16).padStart(12, "0");
    return `00000000-0000-4000-8000-${hex}`;
  };
  const nextTraceId = () => {
    traceCounter += 1;
    return `trace-mock-${traceCounter.toString().padStart(4, "0")}`;
  };
  const nextEventId = () => {
    eventCounter += 1;
    const hex = (0xe00000000000 + eventCounter).toString(16).padStart(12, "0");
    return `00000000-0000-4000-8000-${hex}`;
  };
  const nextNotificationId = () => {
    notificationCounter += 1;
    return `notif-${notificationCounter.toString().padStart(4, "0")}`;
  };
  const subjectKey = (subject: SubjectRef) => `${subject.kind}:${subject.id}`;

  const resetTemplateConfig = () => {
    templateConfig = {
      require_handover: true,
      to_states: ["in_progress", "in_review", "done"],
      receiver_scope: {
        allowed_kinds: ["user", "agent"],
        users: [
          { kind: "user", id: DEFAULT_ACTOR, name: KNOWN_USER_NAMES[DEFAULT_ACTOR] },
          { kind: "user", id: DEFAULT_RECEIVER, name: KNOWN_USER_NAMES[DEFAULT_RECEIVER] },
        ],
        agents: [{ kind: "agent", id: DEFAULT_AGENT, name: "Mock Agent" }],
      },
    };
  };

  const reset = () => {
    handovers = new Map();
    subjectStates.clear();
    requirementRoles.clear();
    idempotency = new Map();
    pendingFailure = null;
    requests.length = 0;
    events.length = 0;
    notifications.length = 0;
    sequence = 0;
    traceCounter = 0;
    eventCounter = 0;
    notificationCounter = 0;
    clockMs = options.clockStart
      ? Date.parse(options.clockStart)
      : Date.parse("2026-01-01T00:00:00.000Z");
    resetTemplateConfig();
  };

  const resolveTargetScope = (
    toState: string,
  ):
    | {
        rawKinds: ReceiverKind[] | undefined;
        roles: string[];
        userIds: string[];
        users: { id: string }[];
        agents: { id: string }[];
      }
    | null => {
    const explicitEdges = templateConfig?.edges;
    if (explicitEdges && explicitEdges.length > 0) {
      const edge = explicitEdges.find(
        (item) => item.to === toState && item.handover_required === true,
      );
      if (!edge) return null;
      const scope = edge.receiver_scope ?? templateConfig?.receiver_scope ?? {};
      return {
        rawKinds: scope.kinds ?? scope.allowed_kinds,
        roles: scope.roles ?? [],
        userIds: scope.user_ids ?? [],
        users: scope.users ?? [],
        agents: scope.agents ?? [],
      };
    }
    const scope = templateConfig?.receiver_scope ?? {};
    return {
      rawKinds: scope.kinds ?? scope.allowed_kinds,
      roles: scope.roles ?? [],
      userIds: scope.user_ids ?? [],
      users: scope.users ?? [],
      agents: scope.agents ?? [],
    };
  };

  const isReceiverInScope = (
    receiver: { kind: ReceiverKind; id: string },
    toState: string,
    subjectId: string,
  ) => {
    const scope = resolveTargetScope(toState);
    if (!scope) return false;
    const kinds =
      scope.rawKinds && scope.rawKinds.length > 0
        ? scope.rawKinds
        : (["user", "agent"] as ReceiverKind[]);
    if (!kinds.includes(receiver.kind)) return false;
    const restrictedUsers = scope.roles.length > 0 || scope.userIds.length > 0;
    if (receiver.kind === "agent") {
      if (restrictedUsers) return false;
      if (scope.agents.length === 0) return true;
      return scope.agents.some((candidate) => candidate.id === receiver.id);
    }
    if (restrictedUsers) {
      let allowed: Set<string> | null = null;
      if (scope.roles.length > 0) {
        const roleNames = new Set(scope.roles);
        const allowedByRole = new Set<string>();
        for (const assignment of requirementRoles.get(subjectId) ?? []) {
          if (!roleNames.has(assignment.role)) continue;
          for (const userId of assignment.users) allowedByRole.add(userId);
        }
        allowed = allowedByRole;
      }
      if (scope.userIds.length > 0) {
        const allowedById = new Set(scope.userIds);
        allowed = allowed
          ? new Set([...allowed].filter((id) => allowedById.has(id)))
          : allowedById;
      }
      return allowed ? allowed.has(receiver.id) : false;
    }
    if (scope.users.length === 0) return true;
    return scope.users.some((candidate) => candidate.id === receiver.id);
  };

  const isInFlight = (status: string) =>
    status === "pending" || status === "partially_accepted";

  const allowedActionsFor = (handover: Handover): HandoverAction[] => {
    if (!isInFlight(handover.status)) return [];
    const actions = new Set<HandoverAction>();
    if (
      handover.remaining_receivers.some(
        (receiver) => receiver.kind === "user" && receiver.id === actorId,
      )
    ) {
      actions.add("accept");
      actions.add("reject");
    }
    if (handover.created_by === actorId) {
      actions.add("remind");
      actions.add("revoke");
    }
    return (["accept", "reject", "remind", "revoke"] as HandoverAction[]).filter(
      (action) => actions.has(action),
    );
  };

  const wireReceivers = (handover: Handover) => {
    if (handover.receiver_decisions && handover.receiver_decisions.length > 0) {
      return handover.receiver_decisions.map((row) => ({
        kind: row.receiver.kind,
        id: row.receiver.id,
        decision: row.status,
        ...(row.reason ? { reason: row.reason } : {}),
        ...(row.decided_at ? { decided_at: row.decided_at } : {}),
      }));
    }
    return (handover.receivers ?? handover.remaining_receivers).map((receiver) => ({
      kind: receiver.kind,
      id: receiver.id,
      decision: "pending",
    }));
  };

  const toWireHandover = (handover: Handover): Record<string, unknown> => {
    // Fields the T-00b contract documents for a handover resource.
    const base: Record<string, unknown> = {
      id: handover.id,
      scope: handover.scope,
      rev: handover.rev,
      source_state: handover.source_state,
      status: handover.status,
      remaining_receivers: handover.remaining_receivers,
      created_by: handover.created_by,
      created_at: handover.created_at,
      updated_at: handover.updated_at,
    };
    if (readModel === "contract-only") return base;
    assignNonEmpty(base, "subject", handover.subject);
    assignNonEmpty(base, "from_state", handover.source_state);
    assignNonEmpty(base, "to_state", handover.to_state);
    base.created_by_kind = handover.created_by_kind ?? "user";
    base.updated_by = handover.updated_by ?? handover.created_by;
    base.comment = handover.comment ?? "";
    base.receivers = wireReceivers(handover);
    base.remind_count = handover.remind_count ?? 0;
    if (handover.last_reminded_at !== undefined) {
      base.last_reminded_at = handover.last_reminded_at;
    }
    if (handover.accepted_at !== undefined) base.accepted_at = handover.accepted_at;
    if (handover.closed_at !== undefined) base.closed_at = handover.closed_at;
    if (handover.close_reason) {
      base.close_reason = handover.close_reason;
    }
    return base;
  };

  const toWireDecision = (input: Record<string, unknown>) => input;

  const parseJsonBody = (raw: unknown): Record<string, unknown> => {
    if (typeof raw !== "string") {
      throw new MockHttpError(400, "INVALID_FIELD", "request body must be JSON", "body");
    }
    try {
      const parsed = JSON.parse(raw);
      if (!isPlainObject(parsed)) {
        throw new MockHttpError(400, "INVALID_FIELD", "request body must be an object", "body");
      }
      return parsed;
    } catch (err) {
      if (err instanceof MockHttpError) throw err;
      throw new MockHttpError(400, "INVALID_FIELD", "request body is not valid JSON", "body");
    }
  };

  const assertNoUnknownFields = (
    body: Record<string, unknown>,
    allowed: readonly string[],
  ) => {
    for (const key of Object.keys(body)) {
      if (!allowed.includes(key)) {
        throw new MockHttpError(
          400,
          "INVALID_FIELD",
          `unknown field "${key}"`,
          key,
        );
      }
    }
  };

  const validateScope = (
    raw: unknown,
    headerTenant: string | null,
  ): {
    kind: ScopeKind;
    tenant_id: string;
    workspace_id?: string;
    project_id?: string;
  } => {
    if (!isPlainObject(raw)) {
      throw new MockHttpError(400, "INVALID_FIELD", "scope is required", "scope");
    }
    const kind = raw.kind;
    if (kind !== "tenant" && kind !== "workspace" && kind !== "project") {
      throw new MockHttpError(400, "INVALID_FIELD", "invalid scope.kind", "scope");
    }
    const scopeTenant = raw.tenant_id;
    if (typeof scopeTenant !== "string" || !UUID_RE.test(scopeTenant)) {
      throw new MockHttpError(400, "INVALID_FIELD", "scope.tenant_id must be a UUID", "scope");
    }
    if (headerTenant && headerTenant !== scopeTenant) {
      throw new MockHttpError(
        422,
        "SCOPE_MISMATCH",
        "scope.tenant_id does not match X-Tenant-ID",
        "scope.tenant_id",
      );
    }
    const result: {
      kind: ScopeKind;
      tenant_id: string;
      workspace_id?: string;
      project_id?: string;
    } = { kind, tenant_id: scopeTenant };
    if (kind !== "tenant") {
      const ws = raw.workspace_id;
      if (typeof ws !== "string" || !UUID_RE.test(ws)) {
        throw new MockHttpError(
          400,
          "INVALID_FIELD",
          "scope.workspace_id must be a UUID",
          "scope",
        );
      }
      result.workspace_id = ws;
    }
    if (kind === "project") {
      const project = raw.project_id;
      if (typeof project !== "string" || !UUID_RE.test(project)) {
        throw new MockHttpError(
          400,
          "INVALID_FIELD",
          "scope.project_id must be a UUID",
          "scope",
        );
      }
      result.project_id = project;
    }
    return result;
  };

  const validateReceivers = (raw: unknown, toState: string, subjectId: string) => {
    if (!Array.isArray(raw) || raw.length === 0) {
      throw new MockHttpError(
        400,
        "INVALID_FIELD",
        "receivers must be a non-empty array",
        "receivers",
      );
    }
    const seen = new Set<string>();
    const receivers: { kind: ReceiverKind; id: string }[] = [];
    for (const item of raw) {
      if (!isPlainObject(item)) {
        throw new MockHttpError(400, "INVALID_FIELD", "invalid receiver", "receivers");
      }
      const kind = item.kind;
      const id = item.id;
      if (kind !== "user" && kind !== "agent") {
        throw new MockHttpError(400, "INVALID_FIELD", "invalid receiver kind", "receivers");
      }
      if (typeof id !== "string" || !UUID_RE.test(id)) {
        throw new MockHttpError(400, "INVALID_FIELD", "receiver id must be a UUID", "receivers");
      }
      const key = `${kind}:${id}`;
      if (seen.has(key)) {
        throw new MockHttpError(400, "INVALID_FIELD", "duplicate receiver", "receivers");
      }
      seen.add(key);
      if (!isReceiverInScope({ kind, id }, toState, subjectId)) {
        // Contract does not pin the out-of-scope receiver code; see the
        // delivery report's contract gaps (G4). 400 INVALID_FIELD field=receivers.
        throw new MockHttpError(
          400,
          "INVALID_FIELD",
          "receiver is outside the allowed receiver scope",
          "receivers",
        );
      }
      receivers.push({ kind, id });
    }
    return receivers;
  };

  const pushNotifications = (
    type: MockNotification["type"],
    handoverId: string,
    recipientIds: string[],
    at: string,
  ) => {
    for (const recipient of recipientIds) {
      notifications.push({
        id: nextNotificationId(),
        type,
        recipient_id: recipient,
        handover_id: handoverId,
        actor_id: actorId,
        created_at: at,
      });
    }
  };

  const pushEvent = (
    event: Omit<MockAuditEvent, "event_id" | "at">,
    at: string,
  ): string => {
    const event_id = nextEventId();
    events.push({ event_id, at, ...event });
    return event_id;
  };

  const seedHandover = (input: SeedHandoverInput): Handover => {
    const at = input.created_at ?? now();
    const receivers = input.receivers.map((receiver) => ({
      kind: receiver.kind,
      id: receiver.id,
    }));
    const id = input.id ?? nextUuid();
    const decisions: ReceiverDecision[] = receivers.map((receiver) => ({
      receiver,
      status: "pending",
      decided_by: null,
      decided_at: null,
      reason: null,
    }));
    const handover: Handover = {
      id,
      scope: {
        kind: "workspace",
        tenant_id: tenantId,
        workspace_id: workspaceId,
      },
      rev: 1,
      source_state: input.source_state ?? "draft",
      to_state: input.to_state,
      status: "pending",
      remaining_receivers: receivers,
      created_by: input.actor_id ?? actorId,
      created_at: at,
      updated_at: at,
      subject: { kind: input.subject.kind, id: input.subject.id },
      receivers,
      receiver_decisions: decisions,
      comment: input.comment,
      reminds: [],
      remind_count: 0,
      last_reminded_at: null,
      accepted_at: null,
      closed_at: null,
      close_reason: null,
    };
    handovers.set(id, handover);
    subjectStates.set(subjectKey(input.subject), handover.source_state);
    events.push({
      event_id: nextEventId(),
      type: "handover.created",
      handover_id: id,
      subject: handover.subject,
      actor_id: handover.created_by,
      at,
      to_status: "pending",
      receiver_ids: receivers.map((receiver) => receiver.id),
    });
    notifications.push({
      id: nextNotificationId(),
      type: "handover.pending",
      recipient_id: receivers[0]?.id ?? "",
      handover_id: id,
      actor_id: handover.created_by,
      created_at: at,
    });
    return handover;
  };

  const recordRequest = (
    record: Omit<MockRequestRecord, "status" | "response" | "traceId" | "replayed">,
    status: number,
    response: unknown,
    traceId: string,
    replayed: boolean,
  ) => {
    requests.push({ ...record, status, response, traceId, replayed });
  };

  const handle = async (
    input: RequestInfo | URL,
    init?: RequestInit,
  ): Promise<Response> => {
    const urlString =
      typeof input === "string"
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    const url = new URL(urlString, "http://localhost");
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = new Headers(init?.headers);
    const headerRecord: Record<string, string> = {};
    headers.forEach((value, key) => {
      headerRecord[key.toLowerCase()] = value;
    });
    const query: Record<string, string> = {};
    url.searchParams.forEach((value, key) => {
      query[key] = value;
    });
    let parsedBody: unknown = undefined;
    if (typeof init?.body === "string" && init.body.length > 0) {
      try {
        parsedBody = JSON.parse(init.body);
      } catch {
        parsedBody = init.body;
      }
    }
    const traceId = nextTraceId();
    const baseRecord = {
      method,
      path: url.pathname,
      query,
      headers: headerRecord,
      body: parsedBody,
    };

    const respondError = (err: MockHttpError): Response => {
      const body: Record<string, unknown> = {
        code: err.code,
        message: err.message,
        trace_id: traceId,
        retryable: err.retryable ?? false,
      };
      if (err.field) body.field = err.field;
      recordRequest(baseRecord, err.status, body, traceId, false);
      return jsonResponse(err.status, body, traceId);
    };

    const respondSuccess = (
      status: number,
      body: unknown,
      replayed = false,
      responseTraceId = traceId,
    ): Response => {
      recordRequest(baseRecord, status, body, responseTraceId, replayed);
      return jsonResponse(status, body, responseTraceId, replayed);
    };

    if (pendingFailure) {
      const failure = pendingFailure;
      pendingFailure =
        failure.times !== undefined && failure.times > 1
          ? { ...failure, times: failure.times - 1 }
          : null;
      return respondError(
        new MockHttpError(
          failure.status,
          failure.code,
          failure.message ?? failure.code,
          failure.field,
          failure.retryable,
        ),
      );
    }

    const base = `${MOCK_API_BASE}`;
    const headerTenant = readHeader(headers, "X-Tenant-ID");
    const effectiveTenant = headerTenant ?? tenantId;

    try {
      // ---- GET /templates ------------------------------------------------
      if (method === "GET" && url.pathname === `${base}/templates`) {
        if (!permissions.read) {
          throw new MockHttpError(403, "DENIED", "read permission required");
        }
        const scopeKind = query.scope_kind ?? "tenant";
        if (
          scopeKind !== "tenant" &&
          scopeKind !== "workspace" &&
          scopeKind !== "project"
        ) {
          throw new MockHttpError(400, "INVALID_FIELD", "invalid scope_kind", "scope_kind");
        }
        const templateIds: Record<SubjectKind, string> = {
          requirement: "10000000-0000-4000-8000-000000000001",
          epic: "10000000-0000-4000-8000-000000000002",
          story: "10000000-0000-4000-8000-000000000003",
        };
        const filterType = query.type?.trim() ?? "";
        const items = (["requirement", "epic", "story"] as SubjectKind[])
          .filter((type) => !filterType || type === filterType)
          .map((type) => {
            const toStates = templateConfig?.to_states ?? [];
            const wireScope = (scope: TemplateReceiverScopeInput) => {
              const kinds = scope.kinds ?? scope.allowed_kinds ?? [
                "user",
                "agent",
              ];
              const roles = scope.roles ?? [];
              const userIds =
                scope.user_ids ??
                (scope.users ?? []).map((user) => user.id);
              return {
                kinds,
                ...(roles.length > 0 ? { roles } : {}),
                ...(userIds.length > 0 ? { user_ids: userIds } : {}),
              };
            };
            const config = templateConfig;
            const requires = config?.require_handover ?? false;
            const edges = config?.edges
              ? config.edges.map((edge) => ({
                  from: edge.from,
                  to: edge.to,
                  label: edge.label ?? edge.to,
                  required_fields: edge.required_fields ?? [],
                  defaults: edge.defaults ?? {},
                  editable_fields: edge.editable_fields ?? [],
                  comment_required: edge.comment_required ?? false,
                  handover_required: edge.handover_required ?? false,
                  ...(edge.handover_required
                    ? {
                        receiver_scope: wireScope(
                          edge.receiver_scope ??
                            config.receiver_scope ??
                            {},
                        ),
                      }
                    : {}),
                }))
              : config && toStates.length > 0
                ? toStates.map((to) => ({
                    from: "draft",
                    to,
                    label: to,
                    required_fields: [],
                    defaults: {},
                    editable_fields: [],
                    comment_required: false,
                    handover_required: requires,
                    ...(requires
                      ? {
                          receiver_scope: wireScope(
                            config.receiver_scope ?? {},
                          ),
                        }
                      : {}),
                  }))
                : [];
            return {
              id: templateIds[type],
              scope: {
                kind: scopeKind,
                tenant_id: effectiveTenant,
                ...(scopeKind !== "tenant" && query.workspace_id
                  ? { workspace_id: query.workspace_id }
                  : {}),
                ...(scopeKind === "project" && query.project_id
                  ? { project_id: query.project_id }
                  : {}),
              },
              type,
              name: `${type} template`,
              version: 1,
              state: "active",
              fields: [],
              states: [
                {
                  code: "draft",
                  name: "Draft",
                  initial: true,
                  terminal: false,
                  baseline_confirmed: false,
                  editable_fields: [],
                  visible_fields: [],
                },
              ],
              edges,
              gates: [],
              acceptances: [],
              rev: 1,
              created_by: actorId,
              updated_by: actorId,
              created_at: now(),
              updated_at: now(),
              inherited: false,
              source_scope: {
                kind: scopeKind,
                tenant_id: effectiveTenant,
                ...(scopeKind !== "tenant" && query.workspace_id
                  ? { workspace_id: query.workspace_id }
                  : {}),
                ...(scopeKind === "project" && query.project_id
                  ? { project_id: query.project_id }
                  : {}),
              },
              shadowed: [],
            };
          });
        return respondSuccess(200, {
          items,
          next_cursor: "",
          trace_id: traceId,
        });
      }

      const requirementMatch = url.pathname.match(
        new RegExp(`^${base}/requirements/([^/]+)$`),
      );
      if (method === "GET" && requirementMatch) {
        if (!permissions.read) {
          throw new MockHttpError(403, "DENIED", "read permission required");
        }
        const id = decodeURIComponent(requirementMatch[1] ?? "");
        return respondSuccess(200, {
          data: {
            id,
            roles: requirementRoles.get(id) ?? [],
          },
          trace_id: traceId,
        });
      }

      // ---- GET /handovers ------------------------------------------------
      if (method === "GET" && url.pathname === `${base}/handovers`) {
        if (!permissions.read) {
          throw new MockHttpError(403, "DENIED", "read permission required");
        }
        const scopeKind = query.scope_kind ?? "tenant";
        if (
          scopeKind !== "tenant" &&
          scopeKind !== "workspace" &&
          scopeKind !== "project"
        ) {
          throw new MockHttpError(400, "INVALID_FIELD", "invalid scope_kind", "scope_kind");
        }
        const queryTenant = query.tenant_id ?? effectiveTenant;
        if (
          query.tenant_id &&
          headerTenant &&
          query.tenant_id !== headerTenant
        ) {
          throw new MockHttpError(
            422,
            "SCOPE_MISMATCH",
            "tenant_id does not match X-Tenant-ID",
            "tenant_id",
          );
        }
        const ws = query.workspace_id ?? "";
        const project = query.project_id ?? "";
        if (scopeKind !== "tenant" && !UUID_RE.test(ws)) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "workspace_id must be a UUID",
            "workspace_id",
          );
        }
        if (scopeKind === "project" && !UUID_RE.test(project)) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "project_id must be a UUID",
            "project_id",
          );
        }
        let limit = 50;
        if (query.limit !== undefined) {
          const parsed = Number(query.limit);
          if (!Number.isInteger(parsed) || parsed < 1 || parsed > 500) {
            throw new MockHttpError(
              400,
              "INVALID_FIELD",
              "limit must be an integer between 1 and 500",
              "limit",
            );
          }
          limit = parsed;
        }
        let offset = 0;
        if (query.cursor) {
          const decoded = decodeCursor(query.cursor);
          if (
            !decoded ||
            decoded.t !== queryTenant ||
            decoded.s !== scopeKind ||
            decoded.w !== ws ||
            decoded.p !== project
          ) {
            throw new MockHttpError(
              400,
              "INVALID_FIELD",
              "cursor is invalid or bound to a different query",
              "cursor",
            );
          }
          offset = decoded.o;
        }
        const view = query.view ?? "all";
        if (view !== "all" && view !== "pending" && view !== "initiated") {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "view must be all, pending or initiated",
            "view",
          );
        }
        const activeFilter =
          query.active === undefined ? undefined : query.active === "true";
        if (
          query.active !== undefined &&
          query.active !== "true" &&
          query.active !== "false"
        ) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "active must be true or false",
            "active",
          );
        }
        const subjectKindFilter = query.subject_kind;
        if (
          subjectKindFilter !== undefined &&
          subjectKindFilter !== "requirement" &&
          subjectKindFilter !== "epic" &&
          subjectKindFilter !== "story"
        ) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "subject_kind must be requirement, epic or story",
            "subject_kind",
          );
        }
        const subjectIdFilter = query.subject_id ?? query.requirement_id;
        const filtered = [...handovers.values()]
          .filter((item) => {
            if (item.scope.tenant_id !== queryTenant) return false;
            if (
              scopeKind !== "tenant" &&
              item.scope.workspace_id !== ws
            ) {
              return false;
            }
            if (
              scopeKind === "project" &&
              item.scope.project_id !== project
            ) {
              return false;
            }
            if (view === "pending") {
              if (!isInFlight(item.status)) return false;
              if (
                !item.remaining_receivers.some(
                  (receiver) =>
                    receiver.kind === "user" && receiver.id === actorId,
                )
              ) {
                return false;
              }
            }
            if (view === "initiated" && item.created_by !== actorId) {
              return false;
            }
            if (query.status && item.status !== query.status) return false;
            if (activeFilter !== undefined && isInFlight(item.status) !== activeFilter) {
              return false;
            }
            if (
              subjectKindFilter &&
              (!item.subject || item.subject.kind !== subjectKindFilter)
            ) {
              return false;
            }
            if (
              subjectIdFilter &&
              (!item.subject || item.subject.id !== subjectIdFilter)
            ) {
              return false;
            }
            return true;
          })
          .sort((a, b) => {
            if (a.created_at === b.created_at) return a.id.localeCompare(b.id);
            return a.created_at < b.created_at ? 1 : -1;
          });
        const page = filtered.slice(offset, offset + limit);
        const nextOffset = offset + page.length;
        const nextCursor =
          nextOffset < filtered.length
            ? encodeCursor({
                t: queryTenant,
                s: scopeKind,
                w: ws,
                p: project,
                o: nextOffset,
              })
            : "";
        return respondSuccess(200, {
          items: page.map(toWireHandover),
          next_cursor: nextCursor,
          trace_id: traceId,
        });
      }

      // ---- POST /handovers ----------------------------------------------
      if (method === "POST" && url.pathname === `${base}/handovers`) {
        if (!permissions.create) {
          throw new MockHttpError(403, "DENIED", "create permission required");
        }
        const idempotencyKey = readHeader(headers, "Idempotency-Key");
        if (!idempotencyKey || idempotencyKey.trim().length === 0) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "Idempotency-Key header is required",
            "Idempotency-Key",
          );
        }
        if (idempotencyKey.length > 255) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "Idempotency-Key must be 1-255 characters",
            "Idempotency-Key",
          );
        }
        const body = parseJsonBody(init?.body);
        const fingerprint = JSON.stringify({ method, path: url.pathname, body });
        const existingKey = idempotency.get(idempotencyKey);
        if (existingKey) {
          if (existingKey.fingerprint !== fingerprint) {
            throw new MockHttpError(
              409,
              "KEY_REUSED",
              "Idempotency-Key was already used for a different request",
              "Idempotency-Key",
            );
          }
          return respondSuccess(
            existingKey.status,
            existingKey.body,
            true,
            existingKey.traceId,
          );
        }

        assertNoUnknownFields(body, [
          "scope",
          "subject",
          "to_state",
          "receivers",
          "comment",
        ]);
        const scope = validateScope(body.scope, headerTenant);
        if (!isPlainObject(body.subject)) {
          throw new MockHttpError(400, "INVALID_FIELD", "subject is required", "subject");
        }
        const subjectKind = body.subject.kind;
        const subjectId = body.subject.id;
        if (
          subjectKind !== "requirement" &&
          subjectKind !== "epic" &&
          subjectKind !== "story"
        ) {
          throw new MockHttpError(400, "INVALID_FIELD", "invalid subject.kind", "subject");
        }
        if (typeof subjectId !== "string" || !UUID_RE.test(subjectId)) {
          throw new MockHttpError(400, "INVALID_FIELD", "subject.id must be a UUID", "subject");
        }
        const subject: SubjectRef = { kind: subjectKind, id: subjectId };
        if (typeof body.to_state !== "string" || body.to_state.trim().length === 0) {
          throw new MockHttpError(400, "INVALID_FIELD", "to_state is required", "to_state");
        }
        const toState = body.to_state.trim();
        const allowedStates = templateConfig?.to_states ?? [];
        if (allowedStates.length > 0 && !allowedStates.includes(toState)) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "to_state is not allowed by handover template",
            "to_state",
          );
        }
        const receivers = validateReceivers(body.receivers, toState, subjectId);
        let comment: string | undefined;
        if (body.comment !== undefined) {
          if (typeof body.comment !== "string") {
            throw new MockHttpError(400, "INVALID_FIELD", "comment must be a string", "comment");
          }
          if (body.comment.length > 2000) {
            throw new MockHttpError(400, "INVALID_FIELD", "comment is too long", "comment");
          }
          comment = body.comment;
        }

        const inFlight = [...handovers.values()].find(
          (item) =>
            isInFlight(item.status) &&
            item.subject &&
            item.subject.kind === subject.kind &&
            item.subject.id === subject.id,
        );
        if (inFlight) {
          throw new MockHttpError(
            409,
            "HANDOVER_LOCKED",
            "an in-flight handover already locks this subject",
            "subject",
          );
        }

        const at = now();
        const existingSubjectState = subjectStates.get(subjectKey(subject));
        const sourceState = existingSubjectState ?? "draft";
        const id = nextUuid();
        const decisions: ReceiverDecision[] = receivers.map((receiver) => ({
          receiver,
          status: "pending",
          decided_by: null,
          decided_at: null,
          reason: null,
        }));
        const handover: Handover = {
          id,
          scope,
          rev: 1,
          source_state: sourceState,
          to_state: toState,
          status: "pending",
          remaining_receivers: receivers,
          created_by: actorId,
          created_at: at,
          updated_at: at,
          subject,
          receivers,
          receiver_decisions: decisions,
          comment,
          reminds: [],
          remind_count: 0,
          last_reminded_at: null,
          accepted_at: null,
          closed_at: null,
          close_reason: null,
        };
        handovers.set(id, handover);
        if (!subjectStates.has(subjectKey(subject))) {
          subjectStates.set(subjectKey(subject), sourceState);
        }
        pushEvent(
          {
            type: "handover.created",
            handover_id: id,
            subject,
            actor_id: actorId,
            to_status: "pending",
            receiver_ids: receivers.map((receiver) => receiver.id),
          },
          at,
        );
        pushNotifications(
          "handover.pending",
          id,
          receivers.filter((r) => r.kind === "user").map((r) => r.id),
          at,
        );
        const envelope = {
          data: toWireHandover(handover),
          allowed_actions: allowedActionsFor(handover),
          trace_id: traceId,
        };
        idempotency.set(idempotencyKey, {
          fingerprint,
          status: 201,
          body: envelope,
          traceId,
        });
        return respondSuccess(201, envelope);
      }

      const detailMatch = url.pathname.match(
        new RegExp(`^${base}/handovers/([^/]+)$`),
      );
      if (method === "GET" && detailMatch) {
        if (!permissions.read) {
          throw new MockHttpError(403, "DENIED", "read permission required");
        }
        const id = decodeURIComponent(detailMatch[1] ?? "");
        const handover = handovers.get(id);
        if (!handover) {
          throw new MockHttpError(404, "NOT_FOUND", "handover not found");
        }
        return respondSuccess(200, {
          data: toWireHandover(handover),
          allowed_actions: allowedActionsFor(handover),
          trace_id: traceId,
        });
      }

      const decideMatch = url.pathname.match(
        new RegExp(`^${base}/handovers/([^/]+)/decide$`),
      );
      if (method === "POST" && decideMatch) {
        if (!permissions.decide) {
          throw new MockHttpError(403, "DENIED", "decide permission required");
        }
        const id = decodeURIComponent(decideMatch[1] ?? "");
        const idempotencyKey = readHeader(headers, "Idempotency-Key");
        if (!idempotencyKey || idempotencyKey.trim().length === 0) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "Idempotency-Key header is required",
            "Idempotency-Key",
          );
        }
        if (idempotencyKey.length > 255) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "Idempotency-Key must be 1-255 characters",
            "Idempotency-Key",
          );
        }
        const body = parseJsonBody(init?.body);
        const ifMatch = readHeader(headers, "If-Match");
        const fingerprint = JSON.stringify({
          method,
          path: url.pathname,
          ifMatch,
          body,
        });
        const existingKey = idempotency.get(idempotencyKey);
        if (existingKey) {
          if (existingKey.fingerprint !== fingerprint) {
            throw new MockHttpError(
              409,
              "KEY_REUSED",
              "Idempotency-Key was already used for a different request",
              "Idempotency-Key",
            );
          }
          return respondSuccess(
            existingKey.status,
            existingKey.body,
            true,
            existingKey.traceId,
          );
        }
        if (ifMatch === null || !/^\d+$/.test(ifMatch)) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "If-Match header with the current rev is required",
            "If-Match",
          );
        }
        assertNoUnknownFields(body, ["action", "reason"]);
        const action = body.action;
        if (
          action !== "accept" &&
          action !== "reject" &&
          action !== "revoke" &&
          action !== "remind"
        ) {
          throw new MockHttpError(400, "INVALID_FIELD", "invalid action", "action");
        }
        let reason: string | undefined;
        if (body.reason !== undefined) {
          if (typeof body.reason !== "string") {
            throw new MockHttpError(400, "INVALID_FIELD", "reason must be a string", "reason");
          }
          reason = body.reason.trim();
        }
        if ((action === "reject" || action === "revoke") && (!reason || reason.length === 0)) {
          throw new MockHttpError(
            400,
            "INVALID_FIELD",
            "reason is required for reject and revoke",
            "reason",
          );
        }
        const handover = handovers.get(id);
        if (!handover) {
          throw new MockHttpError(404, "NOT_FOUND", "handover not found");
        }
        const expectedRev = Number(ifMatch);
        if (expectedRev !== handover.rev) {
          throw new MockHttpError(
            409,
            "REV_CONFLICT",
            `rev mismatch: expected ${handover.rev}, got ${expectedRev}`,
          );
        }
        if (!isInFlight(handover.status)) {
          throw new MockHttpError(
            409,
            "HANDOVER_LOCKED",
            `handover is already ${handover.status}`,
          );
        }
        if (action === "accept" || action === "reject") {
          const isPendingReceiver = handover.remaining_receivers.some(
            (receiver) => receiver.kind === "user" && receiver.id === actorId,
          );
          if (!isPendingReceiver) {
            throw new MockHttpError(
              403,
              "DENIED",
              "only a pending receiver may accept or reject",
            );
          }
        } else if (handover.created_by !== actorId) {
          throw new MockHttpError(
            403,
            "DENIED",
            "only the initiator may revoke or remind",
          );
        }

        const at = now();
        const fromStatus = handover.status;
        const toState = handover.to_state ?? "";
        let nextStatus: Handover["status"] = handover.status;
        let remaining = handover.remaining_receivers;
        let receiverDecisions: ReceiverDecision[] = (handover.receiver_decisions ?? []).map(
          (row) => ({ ...row, receiver: { ...row.receiver } }),
        );
        let reminds: RemindRecord[] = [...(handover.reminds ?? [])];
        let acceptedAt = handover.accepted_at ?? null;
        let closedAt = handover.closed_at ?? null;
        let closedReason = handover.close_reason ?? null;

        if (action === "accept") {
          remaining = remaining.filter(
            (receiver) => !(receiver.kind === "user" && receiver.id === actorId),
          );
          receiverDecisions = receiverDecisions.map((row) =>
            row.receiver.kind === "user" && row.receiver.id === actorId
              ? {
                  ...row,
                  status: "accepted",
                  decided_by: actorId,
                  decided_at: at,
                  reason: reason ?? null,
                }
              : row,
          );
          if (remaining.length === 0) {
            nextStatus = "accepted";
            acceptedAt = at;
            closedAt = at;
            if (handover.subject) {
              subjectStates.set(subjectKey(handover.subject), toState);
            }
          } else {
            const anyAccepted = receiverDecisions.some(
              (row) => row.status === "accepted",
            );
            nextStatus = anyAccepted ? "partially_accepted" : "pending";
          }
        } else if (action === "reject") {
          receiverDecisions = receiverDecisions.map((row) => {
            if (row.receiver.kind === "user" && row.receiver.id === actorId) {
              return {
                ...row,
                status: "rejected",
                decided_by: actorId,
                decided_at: at,
                reason: reason ?? null,
              };
            }
            if (row.status === "pending") {
              return {
                ...row,
                status: "invalidated",
                decided_by: actorId,
                decided_at: at,
                reason: null,
              };
            }
            return row;
          });
          remaining = [];
          nextStatus = "rejected";
          closedAt = at;
          closedReason = reason ?? null;
        } else if (action === "revoke") {
          receiverDecisions = receiverDecisions.map((row) =>
            row.status === "pending"
              ? {
                  ...row,
                  status: "invalidated",
                  decided_by: actorId,
                  decided_at: at,
                  reason: null,
                }
              : row,
          );
          remaining = [];
          nextStatus = "revoked";
          closedAt = at;
          closedReason = reason ?? null;
        } else {
          // remind: record only, no state change.
          reminds = [
            ...reminds,
            {
              actor_id: actorId,
              receiver_ids: remaining.map((receiver) => receiver.id),
              created_at: at,
              note: reason ?? null,
            },
          ];
        }

        const remindCount =
          (handover.remind_count ?? 0) + (action === "remind" ? 1 : 0);
        const updated: Handover = {
          ...handover,
          rev: handover.rev + 1,
          status: nextStatus,
          source_state: handover.source_state,
          to_state: handover.to_state,
          remaining_receivers: remaining,
          receiver_decisions: receiverDecisions,
          reminds,
          remind_count: remindCount,
          last_reminded_at: action === "remind" ? at : handover.last_reminded_at,
          accepted_at: acceptedAt,
          closed_at: closedAt,
          close_reason: closedReason,
          updated_at: at,
        };
        handovers.set(id, updated);

        const eventType: MockAuditEvent["type"] =
          action === "accept"
            ? nextStatus === "accepted"
              ? "handover.accepted"
              : "handover.partially_accepted"
            : action === "reject"
              ? "handover.rejected"
              : action === "revoke"
                ? "handover.revoked"
                : "handover.reminded";
        const event_id = pushEvent(
          {
            type: eventType,
            handover_id: id,
            subject: handover.subject,
            actor_id: actorId,
            from_status: fromStatus,
            to_status: nextStatus,
            reason: reason || undefined,
            receiver_ids: remaining.map((receiver) => receiver.id),
          },
          at,
        );

        if (action === "accept") {
          if (nextStatus === "accepted") {
            pushNotifications("handover.accepted", id, [handover.created_by], at);
          } else {
            pushNotifications(
              "handover.partially_accepted",
              id,
              [handover.created_by],
              at,
            );
          }
        } else if (action === "reject") {
          pushNotifications("handover.rejected", id, [handover.created_by], at);
        } else if (action === "revoke") {
          pushNotifications(
            "handover.revoked",
            id,
            handover.remaining_receivers
              .filter((r) => r.kind === "user" && r.id !== actorId)
              .map((r) => r.id),
            at,
          );
        } else {
          pushNotifications(
            "handover.remind",
            id,
            remaining
              .filter((r) => r.kind === "user" && r.id !== actorId)
              .map((r) => r.id),
            at,
          );
        }

        const envelope = {
          data: toWireDecision({
            id: updated.id,
            status: updated.status,
            source_state: updated.source_state,
            to_state: updated.to_state ?? "",
            remaining_receivers: updated.remaining_receivers,
            action,
            decided_by: actorId,
            decided_at: at,
            event_id,
            rev: updated.rev,
            scope: updated.scope,
            receivers: wireReceivers(updated),
            close_reason: updated.close_reason,
            remind_count: updated.remind_count,
          }),
          allowed_actions: allowedActionsFor(updated),
          trace_id: traceId,
        };
        idempotency.set(idempotencyKey, {
          fingerprint,
          status: 200,
          body: envelope,
          traceId,
        });
        return respondSuccess(200, envelope);
      }

      throw new MockHttpError(404, "NOT_FOUND", `no route for ${method} ${url.pathname}`);
    } catch (err) {
      if (err instanceof MockHttpError) return respondError(err);
      throw err;
    }
  };

  return {
    fetch: handle,
    requests,
    events,
    notifications,
    setActor: (next) => {
      actorId = next;
    },
    setPermissions: (next) => {
      permissions = {
        read: next.read ?? permissions.read,
        create: next.create ?? permissions.create,
        decide: next.decide ?? permissions.decide,
      };
    },
    setReadModel: (mode) => {
      readModel = mode;
    },
    setTemplateConfig: (config) => {
      templateConfig = config;
    },
    setRequirementRoles: (requirementId, roles) => {
      requirementRoles.set(requirementId, roles);
    },
    seedHandover,
    getHandoverRecord: (id) => handovers.get(id),
    listHandoverRecords: () => [...handovers.values()],
    getSubjectState: (subject, fallback) =>
      subjectStates.get(subjectKey(subject)) ?? fallback,
    failNext: (failure) => {
      pendingFailure = failure;
    },
    advance: (ms) => {
      clockMs += ms;
    },
    reset,
  };
}

/** Convert the mock's template config to the normalized UI shape. */
export function contractMockConfig(
  subjectKind: SubjectKind,
  config: TemplateHandoverConfigInput,
): HandoverConfig {
  return {
    subject_kind: subjectKind,
    requires_handover: config.require_handover ?? false,
    to_states: config.to_states ?? [],
    allowed_kinds: config.receiver_scope?.allowed_kinds ?? ["user", "agent"],
    users: (config.receiver_scope?.users ?? []).map((user) => ({
      kind: "user",
      id: user.id,
      name: user.name,
    })),
    agents: (config.receiver_scope?.agents ?? []).map((agent) => ({
      kind: "agent",
      id: agent.id,
      name: agent.name,
    })),
    configured: true,
  };
}
