import { ApiError } from "../api/errors";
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
  type ParsedReceiverDecisionStatus,
  type ReceiverDecision,
  type ReceiverKind,
  type ScopeKind,
  type SubjectKind,
  type SubjectRef,
} from "./schema";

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
  if (serverAllowed) {
    const seen = new Set<HandoverAction>();
    for (const action of serverAllowed) {
      if (isHandoverAction(action)) seen.add(action);
    }
    return HANDOVER_ACTIONS.filter((action) => seen.has(action));
  }
  if (!isInFlightStatus(handover.status)) return [];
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
}

function candidateMatches(
  candidates: readonly HandoverReceiverCandidate[],
  receiver: { kind: ReceiverKind; id: string },
): boolean {
  if (candidates.length === 0) return true;
  return candidates.some(
    (candidate) =>
      candidate.kind === receiver.kind && candidate.id === receiver.id,
  );
}

/**
 * Client-side receiver-scope validation (P2-HO-03), mirroring the create
 * contract ("each recipient must be in the allowed receiver scope"). The
 * server stays authoritative; this gives immediate feedback and is the piece
 * the contract mock exercises.
 */
export function validateReceiverScope(
  receivers: readonly { kind: ReceiverKind; id: string }[],
  config: HandoverConfig,
): HandoverDraftError | null {
  if (receivers.length === 0) return "empty";
  const seen = new Set<string>();
  for (const receiver of receivers) {
    const key = receiverKey(receiver);
    if (seen.has(key)) return "duplicate";
    seen.add(key);
    if (!config.allowed_kinds.includes(receiver.kind)) return "kind_not_allowed";
  }
  if (!config.configured) return null;
  if (config.users.length === 0 && config.agents.length === 0) return null;
  for (const receiver of receivers) {
    const candidates = receiver.kind === "user" ? config.users : config.agents;
    if (!candidateMatches(candidates, receiver)) return "out_of_scope";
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
  const receiverError = validateReceiverScope(draft.receivers, config);
  if (receiverError) errors.receivers = receiverError;
  return errors;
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
      const toStates: string[] = [];
      const allowedKinds = new Set<ReceiverKind>();
      const roles = new Set<string>();
      const userIDs = new Set<string>();
      let sawScope = false;
      let unrestricted = false;
      for (const edge of applicable) {
        if (typeof edge.to === "string" && !toStates.includes(edge.to)) {
          toStates.push(edge.to);
        }
        const scope = edge.receiver_scope;
        if (scope && typeof scope === "object" && !Array.isArray(scope)) {
          sawScope = true;
          const row = scope as Record<string, unknown>;
          const kinds = Array.isArray(row.kinds)
            ? row.kinds
            : Array.isArray(row.allowed_kinds)
              ? row.allowed_kinds
              : [];
          for (const kind of kinds) {
            if (kind === "user" || kind === "agent") allowedKinds.add(kind);
          }
          if (Array.isArray(row.roles)) {
            for (const role of row.roles) {
              if (typeof role === "string" && role.length > 0) roles.add(role);
            }
          }
          if (Array.isArray(row.user_ids)) {
            for (const id of row.user_ids) {
              if (typeof id === "string" && id.length > 0) userIDs.add(id);
            }
          }
        } else {
          unrestricted = true;
        }
      }
      const users: HandoverReceiverCandidate[] = [];
      for (const id of userIDs) users.push({ kind: "user", id });
      // Preserve legacy explicit candidate lists when a fixture still carries them.
      const legacy = normalizeHandoverConfig(
        selected.handover ?? selected.handover_config ?? {},
        subjectKind,
      );
      const mergedUsers = [...users];
      for (const candidate of legacy.users) {
        if (!mergedUsers.some((item) => item.id === candidate.id)) {
          mergedUsers.push(candidate);
        }
      }
      return {
        subject_kind: subjectKind,
        requires_handover: (currentState ? applicable.length : edges.length) > 0,
        to_states: toStates,
        allowed_kinds:
          sawScope && !unrestricted
            ? [...allowedKinds]
            : (["user", "agent"] as ReceiverKind[]),
        users: mergedUsers,
        agents: legacy.agents,
        roles: roles.size > 0 ? [...roles] : legacy.roles,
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
  const users = readCandidates(scope.users, "user");
  if (Array.isArray(scope.user_ids)) {
    for (const id of scope.user_ids) {
      if (typeof id === "string" && id.length > 0 && !users.some((u) => u.id === id)) {
        users.push({ kind: "user", id });
      }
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
    configured,
  };
}

/**
 * Merge users assigned to allowed roles (from the requirement's role
 * assignments) into a template-derived config. The template only names roles;
 * the requirement carries the concrete user IDs.
 */
export function mergeRoleUsersIntoConfig(
  config: HandoverConfig,
  roles: readonly { role: string; users: readonly string[] }[],
): HandoverConfig {
  const allowedRoles = new Set(config.roles ?? []);
  if (allowedRoles.size === 0 || roles.length === 0) return config;
  const users = [...config.users];
  for (const assignment of roles) {
    if (!allowedRoles.has(assignment.role)) continue;
    for (const userId of assignment.users) {
      if (users.some((user) => user.kind === "user" && user.id === userId)) {
        continue;
      }
      users.push({ kind: "user", id: userId });
    }
  }
  return { ...config, users };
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
