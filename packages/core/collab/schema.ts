import { z } from "zod";

/**
 * Collaboration domain v0.1 contract schemas — handover slice (T-10b).
 *
 * Source of truth: `docs/collab-v1-contract.md` (T-00b, contract v0.1,
 * commit 9439ca809f). Objects are parsed leniently (`.passthrough()`) so a
 * newer backend can add fields without breaking the page. Fields the T-00b
 * contract documents as required stay validated; fields required by
 * REQ-MUL-002 §6.2 but missing from the T-00b handover sample are modelled as
 * optional extensions so the UI degrades instead of crashing.
 */

export const HANDOVER_STATUSES = [
  "pending",
  "partially_accepted",
  "accepted",
  "rejected",
  "revoked",
] as const;
export type HandoverStatus = (typeof HANDOVER_STATUSES)[number];

export const HANDOVER_ACTIONS = ["accept", "reject", "remind", "revoke"] as const;
export type HandoverAction = (typeof HANDOVER_ACTIONS)[number];

export const SUBJECT_KINDS = ["requirement", "epic", "story"] as const;
export type SubjectKind = (typeof SUBJECT_KINDS)[number];

export const RECEIVER_KINDS = ["user", "agent"] as const;
export type ReceiverKind = (typeof RECEIVER_KINDS)[number];

export const RECEIVER_DECISION_STATUSES = [
  "pending",
  "accepted",
  "rejected",
  "invalidated",
  "revoked",
] as const;
export type ReceiverDecisionStatus = (typeof RECEIVER_DECISION_STATUSES)[number];

export const SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type ScopeKind = (typeof SCOPE_KINDS)[number];

export const HANDOVER_ERROR_CODES = [
  "INVALID_FIELD",
  "UNAUTHENTICATED",
  "DENIED",
  "HUMAN_REQUIRED",
  "NOT_FOUND",
  "REV_CONFLICT",
  "KEY_REUSED",
  "HANDOVER_LOCKED",
  "BASELINE_REQUIRED",
  "MERGE_REQUIRED",
  "GATE_PENDING",
  "INVALID_EDGE",
  "SCOPE_MISMATCH",
  "ROLE_UNMAPPED",
  "ROLE_FORBIDDEN",
  "EVIDENCE_REQUIRED",
  "RATE_LIMIT",
  "SYNC_UNAVAILABLE",
  "INTERNAL",
] as const;
export type HandoverErrorCode = (typeof HANDOVER_ERROR_CODES)[number];

export type SubjectRef = z.infer<typeof SubjectRefSchema>;

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export const UuidSchema = z.string().regex(UUID_RE, "expected a canonical lowercase UUID");

export const ScopeSchema = z
  .object({
    kind: z.enum(SCOPE_KINDS),
    tenant_id: UuidSchema,
    workspace_id: UuidSchema.optional(),
    project_id: UuidSchema.optional(),
  })
  .passthrough();

export const SubjectRefSchema = z
  .object({
    kind: z.enum(SUBJECT_KINDS),
    id: UuidSchema,
  })
  .passthrough();

export const ReceiverSchema = z
  .object({
    kind: z.enum(RECEIVER_KINDS),
    id: UuidSchema,
  })
  .passthrough();

/**
 * Installed clients may talk to newer backends: an unknown status degrades to
 * "unknown" (rendered as a neutral badge, never actionable) instead of
 * failing the whole response parse.
 */
export const HandoverStatusSchema = z.preprocess(
  (value) =>
    typeof value === "string" &&
    (HANDOVER_STATUSES as readonly string[]).includes(value)
      ? value
      : "unknown",
  z.enum([...HANDOVER_STATUSES, "unknown"]),
);
export type ParsedHandoverStatus = z.infer<typeof HandoverStatusSchema>;

export const ReceiverDecisionStatusSchema = z.preprocess(
  (value) =>
    typeof value === "string" &&
    (RECEIVER_DECISION_STATUSES as readonly string[]).includes(value)
      ? value
      : "unknown",
  z.enum([...RECEIVER_DECISION_STATUSES, "unknown"]),
);
export type ParsedReceiverDecisionStatus = z.infer<
  typeof ReceiverDecisionStatusSchema
>;

export const HandoverActionSchema = z.enum(HANDOVER_ACTIONS);

/**
 * Receiver row as returned by the T-10a handover read model. The flat
 * `decision` field is authoritative; the legacy nested `receiver_decisions`
 * extension below is still parsed for compatibility with older fixtures.
 */
export const HandoverRecipientSchema = z
  .object({
    kind: z.enum(RECEIVER_KINDS),
    id: UuidSchema,
    decision: ReceiverDecisionStatusSchema.optional(),
    decided_at: z.string().nullable().optional(),
    reason: z.string().nullable().optional(),
  })
  .passthrough();

export type HandoverRecipient = z.infer<typeof HandoverRecipientSchema>;

export const ReceiverDecisionSchema = z
  .object({
    receiver: ReceiverSchema,
    status: ReceiverDecisionStatusSchema,
    decided_by: UuidSchema.nullable().optional(),
    decided_at: z.string().nullable().optional(),
    reason: z.string().nullable().optional(),
  })
  .passthrough();

export const RemindRecordSchema = z
  .object({
    id: UuidSchema.optional(),
    actor_id: UuidSchema,
    receiver_ids: z.array(UuidSchema).default([]),
    created_at: z.string(),
    note: z.string().nullable().optional(),
  })
  .passthrough();

/**
 * Handover resource. The first block is required by the T-00b contract
 * (§6.2 create response fields). The second block is the REQ-MUL-002 §6.2
 * record shape that the T-00b sample does not yet include — optional here,
 * requested from T-10a / the architect.
 */
export const HandoverSchema = z
  .object({
    id: UuidSchema,
    scope: ScopeSchema,
    rev: z.number().int().nonnegative(),
    source_state: z.string().min(1),
    status: HandoverStatusSchema,
    remaining_receivers: z.array(ReceiverSchema),
    created_by: UuidSchema,
    created_at: z.string(),
    updated_at: z.string(),
    // Optional read-model extensions (REQ-MUL-002 §6.2).
    subject: SubjectRefSchema.optional(),
    from_state: z.string().optional(),
    to_state: z.string().optional(),
    created_by_kind: z.string().optional(),
    receivers: z.array(HandoverRecipientSchema).optional(),
    receiver_decisions: z.array(ReceiverDecisionSchema).optional(),
    comment: z.string().optional(),
    reminds: z.array(RemindRecordSchema).optional(),
    remind_count: z.number().int().nonnegative().optional(),
    last_reminded_at: z.string().nullable().optional(),
    accepted_at: z.string().nullable().optional(),
    closed_at: z.string().nullable().optional(),
    close_reason: z.string().nullable().optional(),
  })
  .passthrough();

export type Handover = z.infer<typeof HandoverSchema>;
export type ReceiverDecision = z.infer<typeof ReceiverDecisionSchema>;
export type RemindRecord = z.infer<typeof RemindRecordSchema>;

export const HandoverEnvelopeSchema = z
  .object({
    data: HandoverSchema,
    allowed_actions: z.array(z.string()),
    trace_id: z.string(),
  })
  .passthrough();

export const HandoverListEnvelopeSchema = z
  .object({
    items: z.array(HandoverSchema),
    next_cursor: z.string(),
    trace_id: z.string(),
  })
  .passthrough();

export const HandoverDecisionSchema = z
  .object({
    id: UuidSchema,
    status: HandoverStatusSchema,
    source_state: z.string().min(1),
    to_state: z.string().min(1),
    remaining_receivers: z.array(ReceiverSchema),
    action: HandoverActionSchema,
    decided_by: UuidSchema,
    decided_at: z.string(),
    event_id: UuidSchema,
    rev: z.number().int().nonnegative().optional(),
    scope: ScopeSchema.optional(),
    receivers: z.array(HandoverRecipientSchema).optional(),
    close_reason: z.string().nullable().optional(),
    remind_count: z.number().int().nonnegative().optional(),
  })
  .passthrough();

export type HandoverDecision = z.infer<typeof HandoverDecisionSchema>;

export const HandoverDecisionEnvelopeSchema = z
  .object({
    data: HandoverDecisionSchema,
    allowed_actions: z.array(z.string()),
    trace_id: z.string(),
  })
  .passthrough();

export const RequirementRoleAssignmentSchema = z
  .object({
    role: z.string().min(1),
    users: z.array(UuidSchema).default([]),
  })
  .passthrough();

export type RequirementRoleAssignment = z.infer<
  typeof RequirementRoleAssignmentSchema
>;

/** Lenient subset of `GET /requirements/{id}` used to resolve role receivers. */
export const RequirementRolesEnvelopeSchema = z
  .object({
    data: z
      .object({
        roles: z.array(RequirementRoleAssignmentSchema).default([]),
      })
      .passthrough(),
  })
  .passthrough();

export const HandoverErrorSchema = z
  .object({
    code: z.string(),
    message: z.string(),
    trace_id: z.string().optional(),
    retryable: z.boolean().optional(),
    field: z.string().optional(),
  })
  .passthrough();

export type HandoverErrorBody = z.infer<typeof HandoverErrorSchema>;

/**
 * Template handover configuration (P2-HO-03). T-00b documents `GET /templates`
 * and says templates configure "receiver/role rules", but does not pin the
 * field shape yet. The adapter reads `handover` / `handover_config` off a
 * template item; everything inside is additive and optional.
 */
export const HandoverReceiverCandidateSchema = z
  .object({
    kind: z.enum(RECEIVER_KINDS),
    id: UuidSchema,
    name: z.string().optional(),
  })
  .passthrough();

export type HandoverReceiverCandidate = z.infer<
  typeof HandoverReceiverCandidateSchema
>;

export const HandoverReceiverScopeSchema = z
  .object({
    kinds: z.array(z.enum(RECEIVER_KINDS)).optional(),
    roles: z.array(z.string()).optional(),
    user_ids: z.array(UuidSchema).optional(),
    // Legacy normalized names used by the pre-T-10a fixtures.
    allowed_kinds: z.array(z.enum(RECEIVER_KINDS)).default(["user", "agent"]),
    users: z.array(HandoverReceiverCandidateSchema).default([]),
    agents: z.array(HandoverReceiverCandidateSchema).default([]),
  })
  .passthrough();

export const HandoverTemplateEdgeSchema = z
  .object({
    from: z.string(),
    to: z.string(),
    handover_required: z.boolean().optional(),
    receiver_scope: HandoverReceiverScopeSchema.optional(),
  })
  .passthrough();

export const HandoverTemplateConfigSchema = z
  .object({
    require_handover: z.boolean().default(false),
    to_states: z.array(z.string()).default([]),
    receiver_scope: HandoverReceiverScopeSchema.optional(),
    edges: z.array(HandoverTemplateEdgeSchema).optional(),
  })
  .passthrough();

export type TemplateHandoverConfig = z.infer<typeof HandoverTemplateConfigSchema>;

/**
 * Exact receiver scope of one handover-required template edge. `roles` and
 * `user_ids` are enforced server-side as an intersection for users; an agent
 * is only eligible when neither restriction is present. `role_users` is
 * filled at runtime from the requirement's role assignments.
 */
export interface HandoverTargetScope {
  kinds: ReceiverKind[];
  roles: string[];
  user_ids: string[];
  /** Explicit candidates carried by legacy template fixtures. */
  users: HandoverReceiverCandidate[];
  agents: HandoverReceiverCandidate[];
  /** Users resolved from the requirement's assignments for `roles`. */
  role_users?: HandoverReceiverCandidate[];
}

/** Per-target handover rule. `scope: null` means the edge has no receiver scope. */
export interface HandoverTargetConfig {
  to_state: string;
  scope: HandoverTargetScope | null;
}

/** Normalized handover config consumed by the UI. */
export interface HandoverConfig {
  subject_kind: SubjectKind;
  requires_handover: boolean;
  to_states: string[];
  allowed_kinds: ReceiverKind[];
  users: HandoverReceiverCandidate[];
  agents: HandoverReceiverCandidate[];
  /** Role names allowed by receiver_scope; resolved server-side. */
  roles?: string[];
  /** Explicit receiver_scope.user_ids (users only). */
  user_ids?: string[];
  /** Users resolved from `roles` via the requirement's role assignments. */
  role_users?: HandoverReceiverCandidate[];
  /** Per-target exact scopes parsed from T-10a handover-required edges. */
  targets?: HandoverTargetConfig[];
  /** True when the template came from the server; false for the fallback. */
  configured: boolean;
}

export const EMPTY_HANDOVER_LIST = {
  items: [] as Handover[],
  next_cursor: "",
  trace_id: "",
};
