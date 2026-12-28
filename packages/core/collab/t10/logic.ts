import { ApiError } from "../../api/errors";
import {
  HANDOVER_ACTIONS,
  ReceiverDecisionSchema,
  SCOPE_KINDS,
  SUBJECT_KINDS,
  HANDOVER_STATUSES,
  type Handover,
  type HandoverAction,
  type HandoverConfig,
  type HandoverDecision,
  type HandoverReceiverCandidate,
  type HandoverTargetConfig,
  type HandoverTargetScope,
  type ParsedReceiverDecisionStatus,
  type ReceiverDecision,
  type ReceiverKind,
  type SubjectKind,
  type SubjectRef,
} from "./schema";
import type { ScopeKind } from "./types";

export const HANDOVER_ACTION_SET: ReadonlySet<string> = new Set(HANDOVER_ACTIONS);

export function isHandoverAction(value: string): value is HandoverAction {
  return HANDOVER_ACTION_SET.has(value);
}

export function isInFlightStatus(status: string): boolean {
  return status === "pending" || status === "partially_accepted";
}

export function sameSubject(
  handover: Handover,
  subject: SubjectRef,
): boolean {
  return (
    handover.subject !== undefined &&
    handover.subject.kind === subject.kind &&
    handover.subject.id === subject.id
  );
}

export function receiverKey(receiver: { kind: string; id: string }): string {
  return `${receiver.kind}:${receiver.id}`;
}

/** True when the actor still has a pending decision on this handover. */
export function isPendingReceiver(
  handover: Pick<Handover, "remaining_receivers">,
  actorId: string,
): boolean {
  return handover.remaining_receivers.some(
    (receiver) => receiver.kind === "user" && receiver.id === actorId,
  );
}

export interface PartitionedHandovers {
  /** In-flight handovers where the actor is a pending receiver. */
  pendingForMe: Handover[];
  /** Handovers created by the actor (any status). */
  initiatedByMe: Handover[];
}

export function partitionHandovers(
  items: readonly Handover[],
  actorId: string,
  subject?: SubjectRef,
): PartitionedHandovers {
  const scoped = subject ? items.filter((item) => sameSubject(item, subject)) : items;
  return {
    pendingForMe: scoped.filter(
      (item) => isInFlightStatus(item.status) && isPendingReceiver(item, actorId),
    ),
    initiatedByMe: scoped.filter(
      (item) => actorId.length > 0 && item.created_by === actorId,
    ),
  };
}

/**
 * Actions offered for a handover.
 *
 * When the server supplied `allowed_actions` (GET detail / decide envelopes),
 * that list is authoritative — this is how the contract expresses dynamic
 * permission and state gating. List responses have no per-item actions, so the
 * fallback derives the same rules from the REQ-MUL-002 state machine.
 */
export function allowedActionsForHandover(
  handover: Handover,
  actorId: string,
  serverAllowed?: readonly string[] | null,
): HandoverAction[] {
  // Unknown or terminal statuses must never expose actions, even if a newer
  // server sent a non-empty allowed_actions list we cannot interpret safely.
  if (!isInFlightStatus(handover.status)) return [];
  if (serverAllowed) {
    const seen = new Set<HandoverAction>();
    for (const action of serverAllowed) {
      if (isHandoverAction(action)) seen.add(action);
    }
    return HANDOVER_ACTIONS.filter((action) => seen.has(action));
  }
  const actions = new Set<HandoverAction>();
  if (isPendingReceiver(handover, actorId)) {
    actions.add("accept");
    actions.add("reject");
  }
  if (actorId.length > 0 && handover.created_by === actorId) {
    actions.add("remind");
    actions.add("revoke");
  }
  return HANDOVER_ACTIONS.filter((action) => actions.has(action));
}

export interface ReceiverRow {
  receiver: { kind: ReceiverKind; id: string };
  status: ParsedReceiverDecisionStatus;
  decided_by?: string | null;
  decided_at?: string | null;
  reason?: string | null;
}

/**
 * Normalize the receiver list for display.
 *
 * Prefers the `receiver_decisions` extension (REQ-MUL-002 §6.2 receiver
 * statuses). Falls back to `receivers` + `remaining_receivers`, and finally to
 * the contract-only `remaining_receivers` (pending rows only) so the page
 * still renders before T-10a returns the richer read shape.
 */
export function deriveReceiverRows(handover: Handover): ReceiverRow[] {
  const rows: ReceiverRow[] = [];
  const seen = new Set<string>();
  const push = (row: ReceiverRow) => {
    const key = receiverKey(row.receiver);
    if (seen.has(key)) return;
    seen.add(key);
    rows.push(row);
  };

  if (handover.receiver_decisions && handover.receiver_decisions.length > 0) {
    for (const decision of handover.receiver_decisions) {
      push({
        receiver: decision.receiver,
        status: decision.status,
        decided_by: decision.decided_by ?? null,
        decided_at: decision.decided_at ?? null,
        reason: decision.reason ?? null,
      });
    }
  } else if (handover.receivers && handover.receivers.length > 0) {
    const remaining = new Set(handover.remaining_receivers.map(receiverKey));
    for (const receiver of handover.receivers) {
      const key = receiverKey(receiver);
      if (receiver.decision) {
        push({
          receiver: { kind: receiver.kind, id: receiver.id },
          status: receiver.decision,
          decided_by: null,
          decided_at: receiver.decided_at ?? null,
          reason: receiver.reason ?? null,
        });
        continue;
      }
      push({
        receiver: { kind: receiver.kind, id: receiver.id },
        status: remaining.has(key)
          ? "pending"
          : handover.status === "accepted"
            ? "accepted"
            : "unknown",
        decided_by: null,
        decided_at: null,
        reason: null,
      });
    }
  }

  for (const receiver of handover.remaining_receivers) {
    push({
      receiver,
      status: "pending",
      decided_by: null,
      decided_at: null,
      reason: null,
    });
  }
  return rows;
}

export function receiverStatusFromDecision(
  decision: ReceiverDecision,
): ParsedReceiverDecisionStatus {
  return decision.status;
}

export function subjectKey(subject: SubjectRef): string {
  return `${subject.kind}:${subject.id}`;
}

export type HandoverDraftError =
  | "required"
  | "not_allowed"
  | "empty"
  | "duplicate"
  | "invalid_id"
  | "kind_not_allowed"
  | "out_of_scope";

export interface HandoverDraft {
  to_state: string;
  receivers: { kind: ReceiverKind; id: string }[];
  comment?: string;
}

export interface HandoverDraftErrors {
  to_state?: HandoverDraftError;
  receivers?: HandoverDraftError;
  comment?: "required";
}

const CANONICAL_UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export function isCanonicalReceiverId(value: string): boolean {
  return CANONICAL_UUID_RE.test(value);
}

export interface HandoverReceiverOptions {
  /** Receiver kinds that can actually be submitted for the selected target. */
  allowedKinds: ReceiverKind[];
  users: HandoverReceiverCandidate[];
  agents: HandoverReceiverCandidate[];
  /** Kinds the UI may accept by entering a canonical UUID manually. */
  manualKinds: ReceiverKind[];
}

interface TargetScopeInfo {
  found: boolean;
  scope: HandoverTargetScope | null;
}

function targetScopeInfo(
  config: HandoverConfig,
  toState?: string,
): TargetScopeInfo {
  if (config.targets && config.targets.length > 0) {
    const state = toState?.trim() ?? "";
    let target = state
      ? config.targets.find((item) => item.to_state === state)
      : undefined;
    if (!target && state.length === 0 && config.targets.length === 1) {
      target = config.targets[0];
    }
    if (!target) return { found: false, scope: null };
    return { found: true, scope: target.scope };
  }
  return {
    found: true,
    scope: {
      kinds: config.allowed_kinds,
      roles: config.roles ?? [],
      user_ids: config.user_ids ?? [],
      users: config.users,
      agents: config.agents,
      role_users: config.role_users,
    },
  };
}

function dedupeCandidates(
  candidates: readonly HandoverReceiverCandidate[],
): HandoverReceiverCandidate[] {
  const seen = new Set<string>();
  const result: HandoverReceiverCandidate[] = [];
  for (const candidate of candidates) {
    if (seen.has(candidate.id)) continue;
    seen.add(candidate.id);
    result.push(candidate);
  }
  return result;
}

function scopeRoleUsers(
  scope: HandoverTargetScope,
  names: readonly HandoverReceiverCandidate[],
): HandoverReceiverCandidate[] {
  return dedupeCandidates(scope.role_users ?? []).map((candidate) => {
    const named = names.find((item) => item.id === candidate.id);
    return named?.name && !candidate.name
      ? { ...candidate, name: named.name }
      : candidate;
  });
}

/**
 * Derive the exact receiver choices for one target edge.
 *
 * Mirrors the server: `roles` and `user_ids` restrict users and combine as an
 * intersection; agents are only allowed when both restrictions are empty. A
 * configured kind without candidates (e.g. `kinds: ["agent"]`) stays open for
 * manual canonical UUID entry instead of turning into an empty list.
 */
export function receiverOptionsForTarget(
  config: HandoverConfig,
  toState?: string,
): HandoverReceiverOptions {
  if (!config.configured) {
    return {
      allowedKinds: [...config.allowed_kinds],
      users: [],
      agents: [],
      manualKinds: [],
    };
  }
  const info = targetScopeInfo(config, toState);
  if (!info.found) {
    return { allowedKinds: [], users: [], agents: [], manualKinds: [] };
  }
  const scope = info.scope;
  const baseKinds: ReceiverKind[] = scope
    ? scope.kinds.length > 0
      ? scope.kinds
      : ["user", "agent"]
    : ["user", "agent"];
  const roles = scope?.roles ?? [];
  const userIds = scope?.user_ids ?? [];
  const explicitUsers = scope?.users ?? [];
  const explicitAgents = scope?.agents ?? [];
  const restrictedByRoles = roles.length > 0;
  const restrictedByIds = userIds.length > 0;
  const restrictedUsers = restrictedByRoles || restrictedByIds;
  const agentAllowed =
    baseKinds.includes("agent") && !restrictedUsers;
  const allowedKinds = baseKinds.filter(
    (kind) => kind !== "agent" || agentAllowed,
  );

  let users: HandoverReceiverCandidate[] = [];
  if (restrictedByRoles && restrictedByIds) {
    const roleById = new Map(
      scopeRoleUsers(scope!, explicitUsers).map((user) => [user.id, user]),
    );
    users = userIds
      .map((id) => roleById.get(id))
      .filter((user): user is HandoverReceiverCandidate => Boolean(user));
  } else if (restrictedByRoles) {
    users = scopeRoleUsers(scope!, explicitUsers);
  } else if (restrictedByIds) {
    const names = new Map(explicitUsers.map((user) => [user.id, user]));
    users = userIds.map((id) => names.get(id) ?? { kind: "user", id });
  } else {
    users = [...explicitUsers];
  }
  if (restrictedUsers && users.length > 0) {
    const names = new Map(
      explicitUsers.map((user) => [user.id, user.name]),
    );
    users = users.map((user) => {
      const name = names.get(user.id);
      return name && !user.name ? { ...user, name } : user;
    });
  }
  const agents = agentAllowed ? [...explicitAgents] : [];

  const manualKinds: ReceiverKind[] = [];
  if (
    baseKinds.includes("user") &&
    !restrictedUsers &&
    explicitUsers.length === 0
  ) {
    manualKinds.push("user");
  }
  if (agentAllowed && explicitAgents.length === 0) {
    manualKinds.push("agent");
  }
  return { allowedKinds, users, agents, manualKinds };
}

/**
 * Client-side receiver-scope validation (P2-HO-03), mirroring the server's
 * per-edge create contract. The server stays authoritative; this gives
 * immediate feedback and is the piece the contract mock exercises.
 */
export function validateReceiverScope(
  receivers: readonly { kind: ReceiverKind; id: string }[],
  config: HandoverConfig,
  toState?: string,
): HandoverDraftError | null {
  if (receivers.length === 0) return "empty";
  const info = targetScopeInfo(config, toState);
  if (config.configured && !info.found) return "kind_not_allowed";
  const scope = info.found ? info.scope : null;
  const options = receiverOptionsForTarget(config, toState);
  const baseKinds: ReceiverKind[] = !config.configured
    ? config.allowed_kinds
    : scope
      ? scope.kinds.length > 0
        ? scope.kinds
        : ["user", "agent"]
      : ["user", "agent"];
  const restrictedByRolesOrIds = Boolean(
    scope &&
      ((scope.roles?.length ?? 0) > 0 || (scope.user_ids?.length ?? 0) > 0),
  );
  const explicitUsersRestricted = Boolean(
    scope &&
      (scope.roles?.length ?? 0) === 0 &&
      (scope.user_ids?.length ?? 0) === 0 &&
      (scope.users?.length ?? 0) > 0,
  );
  const explicitAgentsRestricted = Boolean(
    scope && (scope.agents?.length ?? 0) > 0,
  );
  const seen = new Set<string>();
  for (const receiver of receivers) {
    const key = receiverKey(receiver);
    if (seen.has(key)) return "duplicate";
    seen.add(key);
    if (!isCanonicalReceiverId(receiver.id)) return "invalid_id";
    if (!baseKinds.includes(receiver.kind)) return "kind_not_allowed";
    if (!config.configured) continue;
    if (receiver.kind === "agent") {
      if (restrictedByRolesOrIds) return "kind_not_allowed";
      if (
        explicitAgentsRestricted &&
        !options.agents.some((agent) => agent.id === receiver.id)
      ) {
        return "out_of_scope";
      }
    } else {
      if (
        (restrictedByRolesOrIds || explicitUsersRestricted) &&
        !options.users.some((user) => user.id === receiver.id)
      ) {
        return "out_of_scope";
      }
    }
  }
  return null;
}

export function validateHandoverDraft(
  draft: HandoverDraft,
  config: HandoverConfig,
): HandoverDraftErrors {
  const errors: HandoverDraftErrors = {};
  const toState = draft.to_state.trim();
  if (toState.length === 0) {
    errors.to_state = "required";
  } else if (
    config.to_states.length > 0 &&
    !config.to_states.includes(toState)
  ) {
    errors.to_state = "not_allowed";
  }
  const receiverError = validateReceiverScope(
    draft.receivers,
    config,
    toState,
  );
  if (receiverError) errors.receivers = receiverError;
  if (
    commentRequiredForTarget(config, toState) &&
    (draft.comment ?? "").trim().length === 0
  ) {
    errors.comment = "required";
  }
  return errors;
}

/** True when the selected target edge requires a non-empty comment. */
export function commentRequiredForTarget(
  config: HandoverConfig,
  toState?: string,
): boolean {
  const targets = config.targets ?? [];
  if (targets.length > 0) {
    const state = toState?.trim() ?? "";
    const target = state
      ? targets.find((item) => item.to_state === state)
      : targets.length === 1
        ? targets[0]
        : undefined;
    return target?.comment_required === true;
  }
  return config.comment_required === true;
}

export function hasDraftErrors(errors: HandoverDraftErrors): boolean {
  return Object.keys(errors).length > 0;
}

export function matchesHandoverSearch(
  handover: Handover,
  rawQuery: string,
): boolean {
  const query = rawQuery.trim().toLowerCase();
  if (query.length === 0) return true;
  const haystack = [
    handover.id,
    handover.created_by,
    handover.source_state,
    handover.to_state ?? "",
    handover.subject?.id ?? "",
    handover.comment ?? "",
    ...handover.remaining_receivers.map((receiver) => receiver.id),
    ...(handover.receivers ?? []).map((receiver) => receiver.id),
  ]
    .join(" ")
    .toLowerCase();
  return haystack.includes(query);
}

export type HandoverSortOrder = "newest" | "oldest";

export function sortHandoverRows(
  items: readonly Handover[],
  order: HandoverSortOrder,
): Handover[] {
  const direction = order === "newest" ? -1 : 1;
  return [...items].sort((a, b) => {
    const left = a.updated_at || a.created_at;
    const right = b.updated_at || b.created_at;
    if (left === right) return a.id.localeCompare(b.id) * direction;
    return left < right ? -1 * direction : 1 * direction;
  });
}

export function errorBodyField(err: unknown): string | undefined {
  if (!(err instanceof ApiError)) return undefined;
  const body = err.body;
  if (!body || typeof body !== "object") return undefined;
  const field = (body as { field?: unknown }).field;
  return typeof field === "string" ? field : undefined;
}

export function errorBodyCode(err: unknown): string | undefined {
  if (!(err instanceof ApiError)) return undefined;
  const body = err.body;
  if (!body || typeof body !== "object") return undefined;
  const code = (body as { code?: unknown }).code;
  return typeof code === "string" ? code : undefined;
}

export function isScopeKind(value: string): value is ScopeKind {
  return (SCOPE_KINDS as readonly string[]).includes(value);
}

export function isSubjectKind(value: string): value is SubjectKind {
  return (SUBJECT_KINDS as readonly string[]).includes(value);
}

export function isContractHandoverStatus(value: string): boolean {
  return (HANDOVER_STATUSES as readonly string[]).includes(value);
}


function readCandidateList(
  value: unknown,
  kind: ReceiverKind,
): HandoverReceiverCandidate[] {
  if (!Array.isArray(value)) return [];
  const result: HandoverReceiverCandidate[] = [];
  const seen = new Set<string>();
  for (const candidate of value) {
    if (typeof candidate === "string" && candidate.length > 0) {
      if (!seen.has(candidate)) {
        seen.add(candidate);
        result.push({ kind, id: candidate });
      }
      continue;
    }
    if (!candidate || typeof candidate !== "object" || Array.isArray(candidate)) {
      continue;
    }
    const row = candidate as Record<string, unknown>;
    if (row.kind !== undefined && row.kind !== kind) continue;
    if (typeof row.id !== "string" || row.id.length === 0 || seen.has(row.id)) {
      continue;
    }
    seen.add(row.id);
    result.push({
      kind,
      id: row.id,
      name: typeof row.name === "string" ? row.name : undefined,
    });
  }
  return result;
}

function readEdgeReceiverScope(raw: unknown): HandoverTargetScope | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const row = raw as Record<string, unknown>;
  const rawKinds = Array.isArray(row.kinds)
    ? row.kinds
    : Array.isArray(row.allowed_kinds)
      ? row.allowed_kinds
      : [];
  const kinds = rawKinds.filter(
    (kind): kind is ReceiverKind => kind === "user" || kind === "agent",
  );
  const roles = Array.isArray(row.roles)
    ? row.roles.filter(
        (role): role is string => typeof role === "string" && role.length > 0,
      )
    : [];
  const userIds = Array.isArray(row.user_ids)
    ? row.user_ids.filter(
        (id): id is string => typeof id === "string" && id.length > 0,
      )
    : [];
  return {
    kinds: [...new Set(kinds)],
    roles: [...new Set(roles)],
    user_ids: [...new Set(userIds)],
    users: readCandidateList(row.users, "user"),
    agents: readCandidateList(row.agents, "agent"),
  };
}

/**
 * Read the handover configuration out of a template payload.
 *
 * T-10a effective templates carry the handover rule on each workflow edge
 * (`edges[].handover_required` + `edges[].receiver_scope`). Older fixtures
 * exposed a synthetic `handover` block; both shapes are normalized here.
 * `templateType` selects among multiple effective templates and `currentState`
 * narrows the edges to the subject's current workflow state.
 */
export function readHandoverConfigFromTemplate(
  raw: unknown,
  subjectKind: SubjectKind,
  options: { templateType?: string | null; currentState?: string | null } = {},
): HandoverConfig | null {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const items = Array.isArray((raw as { items?: unknown }).items)
    ? ((raw as { items: unknown[] }).items)
    : [raw];
  const records = items.filter(
    (item): item is Record<string, unknown> =>
      Boolean(item) && typeof item === "object" && !Array.isArray(item),
  );
  const templateType = options.templateType?.trim() ?? "";
  const hasConfig = (record: Record<string, unknown>) => {
    if (record.handover && typeof record.handover === "object") return true;
    if (record.handover_config && typeof record.handover_config === "object") return true;
    const nested = record.config;
    if (
      nested &&
      typeof nested === "object" &&
      !Array.isArray(nested) &&
      (nested as Record<string, unknown>).handover &&
      typeof (nested as Record<string, unknown>).handover === "object"
    ) {
      return true;
    }
    return (
      Array.isArray(record.edges) &&
      record.edges.some(
        (edge) =>
          edge &&
          typeof edge === "object" &&
          !Array.isArray(edge) &&
          (edge as Record<string, unknown>).handover_required === true,
      )
    );
  };
  let selected: Record<string, unknown> | null = null;
  if (templateType) {
    const typed = records.find(
      (record) => record.type === templateType && hasConfig(record),
    );
    if (!typed) return null;
    selected = typed;
  }
  if (!selected) {
    const matching = records.filter(
      (record) => record.type === subjectKind && hasConfig(record),
    );
    if (matching.length > 0) selected = matching[0] ?? null;
  }
  if (!selected) {
    const configured = records.filter(hasConfig);
    if (configured.length === 1) selected = configured[0] ?? null;
    else if (configured.length > 1) {
      selected =
        configured.find(
          (record) => record.type === subjectKind || record.type === "requirement",
        ) ?? null;
    }
  }
  if (!selected) return null;

  if (Array.isArray(selected.edges)) {
    const edges = selected.edges.filter(
      (edge): edge is Record<string, unknown> =>
        Boolean(edge) &&
        typeof edge === "object" &&
        !Array.isArray(edge) &&
        (edge as Record<string, unknown>).handover_required === true,
    );
    const currentState = options.currentState?.trim() ?? "";
    const applicable = currentState
      ? edges.filter((edge) => edge.from === currentState)
      : edges;
    if (edges.length > 0) {
      const targets: HandoverTargetConfig[] = [];
      const seenTargets = new Set<string>();
      const allowedKinds = new Set<ReceiverKind>();
      const roles = new Set<string>();
      const userIDs = new Set<string>();
      const explicitUsers: HandoverReceiverCandidate[] = [];
      const explicitAgents: HandoverReceiverCandidate[] = [];
      let sawScope = false;
      let unrestricted = false;
      for (const edge of applicable) {
        const toState = typeof edge.to === "string" ? edge.to : "";
        const scope = readEdgeReceiverScope(edge.receiver_scope);
        const commentRequired =
          edge.comment_required === true || edge.requires_comment === true;
        if (toState.length > 0 && !seenTargets.has(toState)) {
          seenTargets.add(toState);
          targets.push({
            to_state: toState,
            comment_required: commentRequired,
            scope,
          });
        }
        if (!scope) {
          unrestricted = true;
          continue;
        }
        sawScope = true;
        for (const kind of scope.kinds) allowedKinds.add(kind);
        for (const role of scope.roles) roles.add(role);
        for (const id of scope.user_ids) userIDs.add(id);
        for (const candidate of scope.users) {
          if (!explicitUsers.some((item) => item.id === candidate.id)) {
            explicitUsers.push(candidate);
          }
        }
        for (const candidate of scope.agents) {
          if (!explicitAgents.some((item) => item.id === candidate.id)) {
            explicitAgents.push(candidate);
          }
        }
      }
      const legacy = normalizeHandoverConfig(
        selected.handover ?? selected.handover_config ?? {},
        subjectKind,
      );
      const mergedUsers: HandoverReceiverCandidate[] = [];
      for (const id of userIDs) mergedUsers.push({ kind: "user", id });
      for (const candidate of [...explicitUsers, ...legacy.users]) {
        if (!mergedUsers.some((item) => item.id === candidate.id)) {
          mergedUsers.push(candidate);
        }
      }
      const mergedAgents: HandoverReceiverCandidate[] = [];
      for (const candidate of [...explicitAgents, ...legacy.agents]) {
        if (!mergedAgents.some((item) => item.id === candidate.id)) {
          mergedAgents.push(candidate);
        }
      }
      return {
        subject_kind: subjectKind,
        requires_handover: (currentState ? applicable.length : edges.length) > 0,
        to_states: targets.map((target) => target.to_state),
        allowed_kinds:
          sawScope && !unrestricted
            ? [...allowedKinds]
            : (["user", "agent"] as ReceiverKind[]),
        users: mergedUsers,
        agents: mergedAgents,
        roles: roles.size > 0 ? [...roles] : legacy.roles,
        user_ids: userIDs.size > 0 ? [...userIDs] : legacy.user_ids,
        targets,
        comment_required:
          targets.length === 1 ? targets[0]?.comment_required === true : false,
        configured: true,
      };
    }
  }

  const nested = selected.config;
  const rawConfig =
    (selected.handover && typeof selected.handover === "object"
      ? selected.handover
      : undefined) ??
    (selected.handover_config && typeof selected.handover_config === "object"
      ? selected.handover_config
      : undefined) ??
    (nested &&
    typeof nested === "object" &&
    !Array.isArray(nested) &&
    (nested as Record<string, unknown>).handover &&
    typeof (nested as Record<string, unknown>).handover === "object"
      ? (nested as Record<string, unknown>).handover
      : undefined);
  if (!rawConfig) return null;
  return normalizeHandoverConfig(rawConfig, subjectKind);
}

export function normalizeHandoverConfig(
  rawConfig: unknown,
  subjectKind: SubjectKind,
  configured = true,
): HandoverConfig {
  const record =
    rawConfig && typeof rawConfig === "object" && !Array.isArray(rawConfig)
      ? (rawConfig as Record<string, unknown>)
      : {};
  const toStates = Array.isArray(record.to_states)
    ? record.to_states.filter((value): value is string => typeof value === "string")
    : [];
  const scope =
    record.receiver_scope &&
    typeof record.receiver_scope === "object" &&
    !Array.isArray(record.receiver_scope)
      ? (record.receiver_scope as Record<string, unknown>)
      : {};
  const rawKinds = Array.isArray(scope.kinds)
    ? scope.kinds
    : Array.isArray(scope.allowed_kinds)
      ? scope.allowed_kinds
      : null;
  const allowedKinds = rawKinds
    ? rawKinds.filter(
        (value): value is ReceiverKind => value === "user" || value === "agent",
      )
    : (["user", "agent"] as ReceiverKind[]);
  const roles = Array.isArray(scope.roles)
    ? scope.roles.filter((value): value is string => typeof value === "string")
    : [];
  const readCandidates = (value: unknown, kind: ReceiverKind) => {
    if (!Array.isArray(value)) return [];
    const result: HandoverReceiverCandidate[] = [];
    for (const candidate of value) {
      if (!candidate || typeof candidate !== "object" || Array.isArray(candidate)) {
        continue;
      }
      const row = candidate as Record<string, unknown>;
      if (row.kind === kind && typeof row.id === "string" && row.id.length > 0) {
        result.push({
          kind,
          id: row.id,
          name: typeof row.name === "string" ? row.name : undefined,
        });
      }
    }
    return result;
  };
  const userIds = Array.isArray(scope.user_ids)
    ? scope.user_ids.filter(
        (id): id is string => typeof id === "string" && id.length > 0,
      )
    : [];
  const users = readCandidates(scope.users, "user");
  for (const id of userIds) {
    if (!users.some((u) => u.id === id)) {
      users.push({ kind: "user", id });
    }
  }
  return {
    subject_kind: subjectKind,
    requires_handover: record.require_handover === true,
    to_states: toStates,
    allowed_kinds: allowedKinds,
    users,
    agents: readCandidates(scope.agents, "agent"),
    roles,
    user_ids: userIds,
    comment_required:
      record.comment_required === true || record.requires_comment === true,
    configured,
  };
}

/** True when any target edge restricts receivers by role name. */
export function configNeedsRequirementRoles(config: HandoverConfig): boolean {
  if ((config.roles?.length ?? 0) > 0) return true;
  return Boolean(
    config.targets?.some((target) => (target.scope?.roles.length ?? 0) > 0),
  );
}

function resolveRoleUsers(
  allowedRoleNames: readonly string[],
  assignments: readonly { role: string; users: readonly string[] }[],
  names: readonly HandoverReceiverCandidate[],
): HandoverReceiverCandidate[] {
  const allowed = new Set(allowedRoleNames);
  if (allowed.size === 0 || assignments.length === 0) return [];
  const seen = new Set<string>();
  const result: HandoverReceiverCandidate[] = [];
  for (const assignment of assignments) {
    if (!allowed.has(assignment.role)) continue;
    for (const userId of assignment.users) {
      if (seen.has(userId)) continue;
      seen.add(userId);
      const named = names.find((candidate) => candidate.id === userId);
      result.push({
        kind: "user",
        id: userId,
        ...(named?.name ? { name: named.name } : {}),
      });
    }
  }
  return result;
}

/**
 * Resolve requirement role assignments into per-target `role_users` without
 * flattening them into `user_ids` or `users`. Candidate derivation and
 * validation intersect role users with `user_ids` per selected target edge.
 */
export function mergeRoleUsersIntoConfig(
  config: HandoverConfig,
  roles: readonly { role: string; users: readonly string[] }[],
): HandoverConfig {
  if (roles.length === 0) return config;
  if (config.targets && config.targets.length > 0) {
    const targets = config.targets.map((target) => {
      const scope = target.scope;
      if (!scope || scope.roles.length === 0) return target;
      const names = [...scope.users, ...config.users];
      return {
        ...target,
        scope: {
          ...scope,
          role_users: resolveRoleUsers(scope.roles, roles, names),
        },
      };
    });
    const topRoles = config.roles ?? [];
    const topNames = [...config.users];
    const role_users =
      topRoles.length > 0
        ? resolveRoleUsers(topRoles, roles, topNames)
        : config.role_users;
    return { ...config, targets, role_users };
  }
  if ((config.roles?.length ?? 0) === 0) return config;
  return {
    ...config,
    role_users: resolveRoleUsers(config.roles ?? [], roles, config.users),
  };
}

export function defaultHandoverConfig(
  subjectKind: SubjectKind,
  toStates: string[] = [],
): HandoverConfig {
  return {
    subject_kind: subjectKind,
    requires_handover: false,
    to_states: toStates,
    allowed_kinds: ["user", "agent"],
    users: [],
    agents: [],
    configured: false,
  };
}

export function receiverDecisionFromRaw(raw: unknown): ReceiverDecision | null {
  const parsed = ReceiverDecisionSchema.safeParse(raw);
  return parsed.success ? parsed.data : null;
}

export function findInFlightHandoverForSubject(
  items: readonly Handover[],
  subject: SubjectRef,
): Handover | null {
  return (
    items.find(
      (item) => sameSubject(item, subject) && isInFlightStatus(item.status),
    ) ?? null
  );
}

/**
 * Fold a successful decide response into a cached handover so the detail
 * screen reflects the decision immediately; the cache is invalidated right
 * after so the server's authoritative record wins once refetched.
 */
export function applyDecisionToHandover(
  handover: Handover,
  decision: Pick<
    HandoverDecision,
    | "status"
    | "source_state"
    | "to_state"
    | "remaining_receivers"
    | "action"
    | "decided_by"
    | "decided_at"
  > &
    Partial<Pick<HandoverDecision, "rev" | "receivers" | "close_reason" | "remind_count">>,
  reason?: string,
): Handover {
  const terminal = !isInFlightStatus(decision.status);
  const trimmedReason = reason?.trim() || undefined;
  let receiver_decisions = handover.receiver_decisions;
  if (receiver_decisions) {
    receiver_decisions = receiver_decisions.map((row) => {
      if (row.status !== "pending") return row;
      const isActor = row.receiver.id === decision.decided_by;
      if (decision.action === "accept" && isActor) {
        return {
          ...row,
          status: "accepted" as const,
          decided_by: decision.decided_by,
          decided_at: decision.decided_at,
          reason: trimmedReason ?? row.reason ?? null,
        };
      }
      if (decision.action === "reject" && isActor) {
        return {
          ...row,
          status: "rejected" as const,
          decided_by: decision.decided_by,
          decided_at: decision.decided_at,
          reason: trimmedReason ?? row.reason ?? null,
        };
      }
      if (decision.action === "reject" || decision.action === "revoke") {
        return {
          ...row,
          status: "invalidated" as const,
          decided_by: decision.decided_by,
          decided_at: decision.decided_at,
          reason: trimmedReason ?? row.reason ?? null,
        };
      }
      return row;
    });
  }
  let receivers = handover.receivers;
  if (decision.receivers) {
    receivers = decision.receivers;
  } else if (receivers) {
    receivers = receivers.map((row) => {
      const isActor = row.id === decision.decided_by;
      if (decision.action === "remind" || row.decision !== "pending") return row;
      if (decision.action === "accept" && isActor) {
        return {
          ...row,
          decision: "accepted" as const,
          decided_at: decision.decided_at,
          reason: trimmedReason ?? row.reason,
        };
      }
      if (decision.action === "reject" && isActor) {
        return {
          ...row,
          decision: "rejected" as const,
          decided_at: decision.decided_at,
          reason: trimmedReason ?? row.reason,
        };
      }
      if (decision.action === "reject" || decision.action === "revoke") {
        return {
          ...row,
          decision: "invalidated" as const,
          decided_at: decision.decided_at,
          reason: trimmedReason ?? row.reason,
        };
      }
      return row;
    });
  }
  const reminds =
    decision.action === "remind"
      ? [
          ...(handover.reminds ?? []),
          {
            actor_id: decision.decided_by,
            receiver_ids: decision.remaining_receivers.map((r: { id: string }) => r.id),
            created_at: decision.decided_at,
            note: trimmedReason ?? null,
          },
        ]
      : handover.reminds;
  const remindCount =
    decision.remind_count ??
    (handover.remind_count ?? 0) + (decision.action === "remind" ? 1 : 0);
  return {
    ...handover,
    status: decision.status,
    source_state: decision.source_state,
    to_state: decision.to_state,
    remaining_receivers: decision.remaining_receivers,
    rev: decision.rev ?? handover.rev + 1,
    updated_at: decision.decided_at,
    receivers,
    receiver_decisions,
    reminds,
    remind_count: remindCount,
    last_reminded_at:
      decision.action === "remind"
        ? decision.decided_at
        : handover.last_reminded_at,
    accepted_at:
      decision.status === "accepted"
        ? (handover.accepted_at ?? decision.decided_at)
        : handover.accepted_at,
    closed_at: terminal ? (handover.closed_at ?? decision.decided_at) : handover.closed_at,
    close_reason: terminal
      ? (decision.close_reason ?? trimmedReason ?? handover.close_reason ?? null)
      : handover.close_reason,
  };
}
