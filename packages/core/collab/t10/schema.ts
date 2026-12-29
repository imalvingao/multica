import { z } from "zod";
import type {
  CollabScope,
  CollabView,
  CreateRequirementInput,
  Receiver,
  RoleAssignmentInput,
  TransitionInput,
} from "./types";
import { COLLAB_VIEWS, DEFAULT_REQUIREMENT_STATES } from "./types";

/**
 * Lenient Zod schemas for the collab v1 contract.
 *
 * Responses are normalized before parsing so newer servers adding fields or
 * wrapping template configuration do not blank a page. Unknown enums stay
 * strings; missing collections default to empty arrays.
 */

const str = (fallback = "") =>
  z.preprocess(
    (value) =>
      typeof value === "string"
        ? value
        : value == null
          ? fallback
          : typeof value === "number" || typeof value === "boolean"
            ? String(value)
            : fallback,
    z.string(),
  );

const optStr = z.preprocess(
  (value) =>
    value == null
      ? undefined
      : typeof value === "string"
        ? value
        : typeof value === "number" || typeof value === "boolean"
          ? String(value)
          : undefined,
  z.string().optional(),
);

const nullableStr = z.preprocess(
  (value) =>
    value == null
      ? null
      : typeof value === "string"
        ? value
        : typeof value === "number" || typeof value === "boolean"
          ? String(value)
          : null,
  z.string().nullable(),
);

const num = (fallback = 0) =>
  z.preprocess((value) => {
    if (typeof value === "number" && Number.isFinite(value)) return value;
    if (typeof value === "string" && value.trim() !== "") {
      const parsed = Number(value);
      if (Number.isFinite(parsed)) return parsed;
    }
    return undefined;
  }, z.number().default(fallback));

const bool = (fallback = false) =>
  z.preprocess(
    (value) => (typeof value === "boolean" ? value : undefined),
    z.boolean().default(fallback),
  );

const listOf = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(schema).default([]),
  );

const stringList = z.preprocess(
  (value) =>
    Array.isArray(value)
      ? value.filter((item): item is string => typeof item === "string")
      : [],
  z.array(z.string()).default([]),
);

const recordOfUnknown = z.preprocess(
  (value) =>
    value && typeof value === "object" && !Array.isArray(value)
      ? value
      : {},
  z.record(z.string(), z.unknown()),
);

const asRecord = (value: unknown): Record<string, unknown> | null =>
  value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;

const DEFAULT_SCOPE: CollabScope = {
  kind: "tenant",
  tenant_id: "",
};

export const RequirementScopeSchema = z
  .object({
    kind: z.preprocess(
      (value) => (value === "workspace" || value === "project" ? value : "tenant"),
      z.enum(["tenant", "workspace", "project"]),
    ),
    tenant_id: str(""),
    workspace_id: optStr,
    project_id: optStr,
  });

/** Loose scope that never fails parsing (used as a nested field fallback). */
const SafeScopeSchema = z.preprocess(
  (value) => (asRecord(value) ?? {}),
  RequirementScopeSchema,
).catch(DEFAULT_SCOPE);

export const RoleAssignmentSchema = z.preprocess(
  (raw) => {
    if (typeof raw === "string") return { role: raw };
    const obj = asRecord(raw);
    if (!obj) return raw;
    return {
      ...obj,
      role: obj.role ?? obj.code ?? obj.name ?? "",
      user: obj.user ?? obj.user_id ?? obj.assignee ?? obj.assignee_id,
      users: obj.users,
      name: obj.name,
      kind: obj.kind,
    };
  },
  z
    .object({
      role: str(""),
      user: nullableStr,
      users: stringList,
      name: nullableStr,
      kind: nullableStr,
    })
    .loose(),
);

export const AttachmentSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    return {
      ...obj,
      name: obj.name ?? obj.filename ?? obj.file_name ?? "",
      size: obj.size ?? obj.size_bytes ?? 0,
      content_type: obj.content_type ?? obj.mime_type ?? obj.contentType,
      created_by: obj.created_by ?? obj.uploaded_by ?? obj.uploader_id,
    };
  },
  z
    .object({
      id: str(""),
      requirement_id: nullableStr,
      name: str(""),
      size: num(0),
      content_type: nullableStr,
      created_by: nullableStr,
      author_name: nullableStr,
      created_at: nullableStr,
      download_url: nullableStr,
      allowed_actions: stringList,
    })
    .loose(),
);

export const RequirementSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    return {
      ...obj,
      archived: obj.archived === true,
      allowed_actions_known: Array.isArray(obj.allowed_actions),
    };
  },
  z
    .object({
      id: str(""),
      scope: SafeScopeSchema,
      rev: num(0),
      state: str(""),
      type: str(""),
      title: str(""),
      owner: nullableStr,
      priority: nullableStr,
      values: recordOfUnknown,
      roles: listOf(RoleAssignmentSchema),
      template_id: nullableStr,
      template_version: num(0),
      template_rev: num(0),
      created_by: nullableStr,
      updated_by: nullableStr,
      created_at: nullableStr,
      updated_at: nullableStr,
      handover_locked: bool(false),
      in_flight: bool(false),
      archived: bool(false),
      attachments: listOf(AttachmentSchema),
      allowed_actions: stringList,
      allowed_actions_known: bool(false),
    })
    .loose(),
);

export type CollabRoleAssignment = z.infer<typeof RoleAssignmentSchema>;
export type CollabAttachment = z.infer<typeof AttachmentSchema>;
export type CollabRequirement = z.infer<typeof RequirementSchema>;

export const RequirementEnvelopeSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const data = { ...(asRecord(obj.data) ?? {}) };
    if (Array.isArray(obj.allowed_actions)) {
      data.allowed_actions = obj.allowed_actions;
    }
    return { ...obj, data };
  },
  z
    .object({
      data: RequirementSchema,
      allowed_actions: stringList,
      trace_id: str(""),
    })
    .loose(),
);

export type RequirementEnvelope = z.infer<typeof RequirementEnvelopeSchema>;

const cursorSchema = z.preprocess(
  (value) =>
    value == null || value === ""
      ? null
      : typeof value === "string"
        ? value
        : null,
  z.string().nullable(),
);

export const RequirementListSchema = z
  .object({
    items: listOf(RequirementSchema),
    next_cursor: cursorSchema,
    trace_id: str(""),
  })
  .loose();

export type RequirementList = z.infer<typeof RequirementListSchema>;

export const NoteSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const author = asRecord(obj.author) ?? asRecord(obj.actor);
    const rawRefs = Array.isArray(obj.file_refs)
      ? obj.file_refs.filter((item): item is string => typeof item === "string")
      : [];
    return {
      ...obj,
      kind: obj.kind ?? "comment",
      file_refs: rawRefs,
      file_ref:
        obj.file_ref ??
        (rawRefs.length > 0 ? rawRefs[0] : null),
      author_id: obj.author_id ?? author?.id ?? obj.created_by ?? null,
      author_name:
        obj.author_name ??
        author?.name ??
        (typeof obj.author === "string" ? obj.author : null),
    };
  },
  z
    .object({
      id: str(""),
      requirement_id: nullableStr,
      kind: str("comment"),
      body: str(""),
      file_ref: nullableStr,
      file_refs: stringList,
      author_id: nullableStr,
      author_name: nullableStr,
      created_by: nullableStr,
      created_at: nullableStr,
      updated_at: nullableStr,
      rev: num(0),
      scope: SafeScopeSchema,
      allowed_actions: stringList,
    })
    .loose(),
);

export type CollabNote = z.infer<typeof NoteSchema>;

export const NoteEnvelopeSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const data = { ...(asRecord(obj.data) ?? {}) };
    if (Array.isArray(obj.allowed_actions)) {
      data.allowed_actions = obj.allowed_actions;
    }
    return { ...obj, data };
  },
  z
    .object({
      data: NoteSchema,
      allowed_actions: stringList,
      trace_id: str(""),
    })
    .loose(),
);

export type NoteEnvelope = z.infer<typeof NoteEnvelopeSchema>;

export const NoteListSchema = z
  .object({
    items: listOf(NoteSchema),
    next_cursor: cursorSchema,
    trace_id: str(""),
  })
  .loose();

export type NoteList = z.infer<typeof NoteListSchema>;

export const AttachmentListSchema = z
  .object({
    items: listOf(AttachmentSchema),
    next_cursor: cursorSchema,
    trace_id: str(""),
  })
  .loose();

export type AttachmentList = z.infer<typeof AttachmentListSchema>;

export const AttachmentEnvelopeSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const data = { ...(asRecord(obj.data) ?? {}) };
    if (Array.isArray(obj.allowed_actions)) {
      data.allowed_actions = obj.allowed_actions;
    }
    return { ...obj, data };
  },
  z
    .object({
      data: AttachmentSchema,
      allowed_actions: stringList,
      trace_id: str(""),
    })
    .loose(),
);

export type AttachmentEnvelope = z.infer<typeof AttachmentEnvelopeSchema>;

export const ReviewSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const reviewer = asRecord(obj.reviewer) ?? asRecord(obj.author);
    return {
      ...obj,
      reviewer_id: obj.reviewer_id ?? reviewer?.id ?? obj.created_by ?? null,
      reviewer_name:
        obj.reviewer_name ??
        reviewer?.name ??
        (typeof obj.reviewer === "string" ? obj.reviewer : null),
    };
  },
  z
    .object({
      id: str(""),
      requirement_id: nullableStr,
      result: str(""),
      opinion: str(""),
      reviewer_id: nullableStr,
      reviewer_name: nullableStr,
      reviewer_type: nullableStr,
      created_by: nullableStr,
      created_at: nullableStr,
      rev: num(0),
      scope: SafeScopeSchema,
      allowed_actions: stringList,
    })
    .loose(),
);

export type CollabReview = z.infer<typeof ReviewSchema>;

export const ReviewEnvelopeSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const data = { ...(asRecord(obj.data) ?? {}) };
    if (Array.isArray(obj.allowed_actions)) {
      data.allowed_actions = obj.allowed_actions;
    }
    return { ...obj, data };
  },
  z
    .object({
      data: ReviewSchema,
      allowed_actions: stringList,
      trace_id: str(""),
    })
    .loose(),
);

export type ReviewEnvelope = z.infer<typeof ReviewEnvelopeSchema>;

export const ReviewListSchema = z
  .object({
    items: listOf(ReviewSchema),
    next_cursor: cursorSchema,
    trace_id: str(""),
  })
  .loose();

export type ReviewList = z.infer<typeof ReviewListSchema>;

export const TemplateFieldOptionSchema = z.preprocess(
  (raw) => {
    if (typeof raw === "string") return { value: raw, label: raw };
    const obj = asRecord(raw);
    if (!obj) return raw;
    const value = obj.value ?? obj.code ?? obj.key ?? obj.label ?? "";
    return { ...obj, value, label: obj.label ?? obj.name ?? value };
  },
  z.object({ value: str(""), label: str("") }).loose(),
);

export type TemplateFieldOption = z.infer<typeof TemplateFieldOptionSchema>;

export const TemplateFieldSchema = z.preprocess(
  (raw) => {
    if (typeof raw === "string") {
      return {
        key: raw,
        label: raw,
        type: "text",
        required: false,
        required_on_transition: false,
        options: [],
      };
    }
    const obj = asRecord(raw);
    if (!obj) return raw;
    const key = obj.key ?? obj.code ?? obj.name ?? obj.id ?? "";
    const rawOptions = Array.isArray(obj.options)
      ? obj.options
      : Array.isArray(obj.enum)
        ? obj.enum
        : [];
    const type = typeof obj.type === "string" && obj.type ? obj.type : "text";
    return {
      ...obj,
      key,
      label: obj.label ?? obj.title ?? obj.name ?? key,
      type,
      required: obj.required === true,
      required_on_transition:
        obj.required_on_transition === true ||
        obj.required_for_transition === true,
      options: rawOptions,
    };
  },
  z
    .object({
      key: str(""),
      label: str(""),
      type: str("text"),
      required: bool(false),
      required_on_transition: bool(false),
      options: listOf(TemplateFieldOptionSchema),
    })
    .loose(),
);

export type TemplateField = z.infer<typeof TemplateFieldSchema>;

export const TemplateStateSchema = z.preprocess(
  (raw) => {
    if (typeof raw === "string") return { code: raw, label: raw };
    const obj = asRecord(raw);
    if (!obj) return raw;
    const code = obj.code ?? obj.name ?? obj.state ?? obj.key ?? "";
    return {
      ...obj,
      code,
      label: obj.label ?? obj.title ?? obj.name ?? code,
      initial: obj.initial === true || obj.is_initial === true || obj.start === true,
      terminal: obj.terminal === true,
      baseline_confirmed:
        obj.baseline_confirmed === true || obj.baselineConfirmed === true,
    };
  },
  z
    .object({
      code: str(""),
      label: str(""),
      initial: bool(false),
      terminal: bool(false),
      baseline_confirmed: bool(false),
    })
    .loose(),
);

export type TemplateState = z.infer<typeof TemplateStateSchema>;

/*
 * Edge requirement flags distinguish "absent" (apply defaults) from an
 * explicit boolean. Anything non-boolean degrades to undefined.
 */
const optBool = z.preprocess(
  (value) => (typeof value === "boolean" ? value : undefined),
  z.boolean().optional(),
);

export const ReceiverScopeSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    return {
      kinds: obj.kinds,
      roles: obj.roles,
      user_ids: obj.user_ids ?? obj.userIds,
    };
  },
  z
    .object({
      kinds: stringList,
      roles: stringList,
      user_ids: stringList,
    })
    .loose(),
);

export type ReceiverScope = z.infer<typeof ReceiverScopeSchema>;

export const TemplateEdgeSchema = z.preprocess(
  (raw) => {
    if (Array.isArray(raw)) {
      return { from: raw[0] ?? "", to: raw[1] ?? "" };
    }
    const obj = asRecord(raw);
    if (!obj) return raw;
    const from = obj.from ?? obj.from_state ?? obj.source ?? "";
    const to = obj.to ?? obj.to_state ?? obj.target ?? "";
    const requiredFields = Array.isArray(obj.required_fields)
      ? obj.required_fields.filter((item): item is string => typeof item === "string")
      : Array.isArray(obj.fields)
        ? obj.fields.filter((item): item is string => typeof item === "string")
        : [];
    const commentFlag =
      typeof obj.requires_comment === "boolean"
        ? obj.requires_comment
        : typeof obj.comment_required === "boolean"
          ? obj.comment_required
          : typeof obj.required_comment === "boolean"
            ? obj.required_comment
            : undefined;
    const receiverFlag =
      typeof obj.requires_receivers === "boolean"
        ? obj.requires_receivers
        : typeof obj.receivers_required === "boolean"
          ? obj.receivers_required
          : typeof obj.handover_required === "boolean"
            ? obj.handover_required
            : undefined;
    const receiverScope = asRecord(obj.receiver_scope);
    return {
      ...obj,
      from,
      to,
      requires_comment: commentFlag,
      requires_receivers: receiverFlag,
      handover_required:
        typeof obj.handover_required === "boolean"
          ? obj.handover_required
          : receiverFlag,
      required_fields: requiredFields,
      receiver_scope: receiverScope ?? undefined,
    };
  },
  z
    .object({
      from: str(""),
      to: str(""),
      label: nullableStr,
      requires_comment: optBool,
      requires_receivers: optBool,
      handover_required: optBool,
      required_fields: stringList,
      receiver_scope: ReceiverScopeSchema.optional(),
    })
    .loose(),
);

export type TemplateEdge = z.infer<typeof TemplateEdgeSchema>;

export const TemplateRoleSchema = z.preprocess(
  (raw) => {
    if (typeof raw === "string") return { role: raw, label: raw };
    const obj = asRecord(raw);
    if (!obj) return raw;
    const role = obj.role ?? obj.code ?? obj.name ?? "";
    return { ...obj, role, label: obj.label ?? obj.title ?? obj.name ?? role };
  },
  z
    .object({
      role: str(""),
      label: str(""),
      required: bool(false),
    })
    .loose(),
);

export type TemplateRole = z.infer<typeof TemplateRoleSchema>;

const TemplateBaseSchema = z
  .object({
    id: str(""),
    scope: SafeScopeSchema,
    rev: num(0),
    state: str(""),
    type: str(""),
    name: str(""),
    description: nullableStr,
    fields: listOf(TemplateFieldSchema),
    states: listOf(TemplateStateSchema),
    edges: listOf(TemplateEdgeSchema),
    roles: listOf(TemplateRoleSchema),
    allowed_actions: stringList,
    created_at: nullableStr,
    updated_at: nullableStr,
  })
  .loose();

const normalizeEdges = (raw: unknown): unknown => {
  if (Array.isArray(raw)) return raw;
  const obj = asRecord(raw);
  if (!obj) return [];
  const edges: Array<{ from: string; to: string }> = [];
  for (const [from, targets] of Object.entries(obj)) {
    if (Array.isArray(targets)) {
      for (const target of targets) {
        if (typeof target === "string") edges.push({ from, to: target });
      }
    } else if (typeof targets === "string") {
      edges.push({ from, to: targets });
    }
  }
  return edges;
};

export const TemplateSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const config = asRecord(obj.config) ?? {};
    const merged = { ...config, ...obj };
    const mergedObj = asRecord(merged) ?? {};
    const name = mergedObj.name ?? mergedObj.title ?? config.name ?? "";
    return {
      ...merged,
      name,
      fields: mergedObj.fields ?? config.fields ?? [],
      states: mergedObj.states ?? config.states ?? [],
      edges: normalizeEdges(mergedObj.edges ?? config.edges),
      roles: mergedObj.roles ?? config.roles ?? [],
    };
  },
  TemplateBaseSchema,
);

export type RequirementTemplate = z.infer<typeof TemplateSchema>;

export const TemplateEnvelopeSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const data = { ...(asRecord(obj.data) ?? {}) };
    if (Array.isArray(obj.allowed_actions)) {
      data.allowed_actions = obj.allowed_actions;
    }
    return { ...obj, data };
  },
  z
    .object({
      data: TemplateSchema,
      allowed_actions: stringList,
      trace_id: str(""),
    })
    .loose(),
);

export type TemplateEnvelope = z.infer<typeof TemplateEnvelopeSchema>;

export const TemplateListSchema = z
  .object({
    items: listOf(TemplateSchema),
    next_cursor: cursorSchema,
    trace_id: str(""),
  })
  .loose();

export type TemplateList = z.infer<typeof TemplateListSchema>;

// Trace event envelope types and their readable action copy. Keys mirror the
// `eventType.*` entries in the collab_t10 locale resources so views can
// localize known types while unknown types fall back to the raw event type.
const EVENT_TYPE_KEYS: Record<string, string> = {
  "demand.requirement.updated": "demandRequirementUpdated",
  "demand.requirement.transitioned": "demandRequirementTransitioned",
  "demand.baseline.confirmed": "demandBaselineConfirmed",
  "delivery.solution.changed": "deliverySolutionChanged",
  "delivery.solution.activated": "deliverySolutionActivated",
  "handover.accepted": "handoverAccepted",
  "handover.decided": "handoverDecided",
  "gate.voted": "gateVoted",
  "delivery.gate.changed": "deliveryGateChanged",
  "delivery.acceptance.changed": "deliveryAcceptanceChanged",
  "planning.iteration.changed": "planningIterationChanged",
  "planning.release.changed": "planningReleaseChanged",
  "delivery.progress.changed": "deliveryProgressChanged",
  "delivery.merge.changed": "deliveryMergeChanged",
  "sync.failed": "syncFailed",
  "blocking.role_unmapped": "blockingRoleUnmapped",
  "agent.blocked": "agentBlocked",
  "agent.failed": "agentFailed",
  "event.corrected": "eventCorrected",
};

const EVENT_TYPE_ACTIONS: Record<string, string> = {
  "demand.requirement.updated": "Requirement updated",
  "demand.requirement.transitioned": "Requirement transitioned",
  "demand.baseline.confirmed": "Baseline confirmed",
  "delivery.solution.changed": "Solution changed",
  "delivery.solution.activated": "Solution activated",
  "handover.accepted": "Handover accepted",
  "handover.decided": "Handover decided",
  "gate.voted": "Stage gate voted",
  "delivery.gate.changed": "Stage gate changed",
  "delivery.acceptance.changed": "Acceptance changed",
  "planning.iteration.changed": "Iteration changed",
  "planning.release.changed": "Release changed",
  "delivery.progress.changed": "Delivery progress changed",
  "delivery.merge.changed": "Merge status changed",
  "sync.failed": "Sync failed",
  "blocking.role_unmapped": "Role unmapped (blocked)",
  "agent.blocked": "Agent blocked",
  "agent.failed": "Agent failed",
  "event.corrected": "Event corrected",
};

export function eventTypeKey(type: string | null | undefined): string | null {
  if (!type) return null;
  return EVENT_TYPE_KEYS[type] ?? null;
}

export function eventTypeActionLabel(type: string | null | undefined): string {
  if (!type) return "";
  return EVENT_TYPE_ACTIONS[type] ?? type;
}

const firstString = (...values: unknown[]): string | null => {
  for (const value of values) {
    if (typeof value === "string" && value.trim() !== "") return value;
    if (typeof value === "number" || typeof value === "boolean") {
      return String(value);
    }
  }
  return null;
};

export const EventSchema = z.preprocess(
  (raw) => {
    const obj = asRecord(raw);
    if (!obj) return raw;
    const payload = asRecord(obj.payload) ?? {};
    const actor =
      asRecord(obj.actor) ?? asRecord(obj.operator) ?? asRecord(payload.actor);
    const actionSource = firstString(
      obj.action,
      obj.event_type,
      obj.type,
      obj.summary,
    );
    const action = actionSource ? eventTypeActionLabel(actionSource) : "";
    const eventType = firstString(obj.event_type, obj.type);
    const actorId = firstString(
      obj.actor_id,
      actor?.id,
      payload.actor_id,
      obj.user_id,
      obj.created_by,
    );
    const actorName =
      firstString(
        obj.actor_name,
        actor?.name,
        payload.actor_name,
        typeof obj.actor === "string" ? obj.actor : null,
      ) ?? actorId;
    return {
      ...obj,
      id: firstString(obj.event_id, obj.id) ?? "",
      action,
      event_type: eventType,
      summary: firstString(
        obj.summary,
        payload.summary,
        payload.description,
        payload.comment,
        payload.message,
        payload.note,
        payload.reason,
      ),
      from_state: firstString(
        obj.from_state,
        payload.from_state,
        payload.source_state,
      ),
      to_state: firstString(obj.to_state, payload.to_state),
      actor_id: actorId,
      actor_name: actorName,
      actor_type: firstString(obj.actor_type, actor?.type, payload.actor_type),
      created_at: firstString(obj.created_at, obj.occurred_at, obj.at),
    };
  },
  z
    .object({
      id: str(""),
      action: str(""),
      event_type: nullableStr,
      summary: nullableStr,
      entity_type: nullableStr,
      entity_id: nullableStr,
      actor_id: nullableStr,
      actor_name: nullableStr,
      actor_type: nullableStr,
      created_at: nullableStr,
      from_state: nullableStr,
      to_state: nullableStr,
    })
    .loose(),
);

export type CollabEvent = z.infer<typeof EventSchema>;

export const EventListSchema = z
  .object({
    items: listOf(EventSchema),
    next_cursor: cursorSchema,
    trace_id: str(""),
  })
  .loose();

export type EventList = z.infer<typeof EventListSchema>;

export const CollabErrorEnvelopeSchema = z
  .object({
    code: str(""),
    message: str(""),
    field: optStr,
    trace_id: str(""),
    retryable: bool(false),
  })
  .loose();

export type CollabErrorEnvelope = z.infer<typeof CollabErrorEnvelopeSchema>;

export const EMPTY_SCOPE: CollabScope = { kind: "tenant", tenant_id: "" };

export function emptyRequirement(scope: CollabScope = EMPTY_SCOPE): CollabRequirement {
  return {
    id: "",
    scope,
    rev: 0,
    state: "",
    type: "",
    title: "",
    owner: null,
    priority: null,
    values: {},
    roles: [],
    template_id: null,
    template_version: 0,
    template_rev: 0,
    created_by: null,
    updated_by: null,
    created_at: null,
    updated_at: null,
    handover_locked: false,
    in_flight: false,
    archived: false,
    attachments: [],
    allowed_actions: [],
    allowed_actions_known: false,
  };
}

export function emptyRequirementEnvelope(scope?: CollabScope): RequirementEnvelope {
  return {
    data: emptyRequirement(scope),
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyRequirementList(): RequirementList {
  return { items: [], next_cursor: null, trace_id: "" };
}

export function emptyNoteEnvelope(scope?: CollabScope): NoteEnvelope {
  return {
    data: {
      id: "",
      requirement_id: null,
      kind: "comment",
      body: "",
      file_ref: null,
      file_refs: [],
      author_id: null,
      author_name: null,
      created_by: null,
      created_at: null,
      updated_at: null,
      rev: 0,
      scope: scope ?? DEFAULT_SCOPE,
      allowed_actions: [],
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyNoteList(): NoteList {
  return { items: [], next_cursor: null, trace_id: "" };
}

export function emptyAttachmentEnvelope(): AttachmentEnvelope {
  return {
    data: {
      id: "",
      requirement_id: null,
      name: "",
      size: 0,
      content_type: null,
      created_by: null,
      author_name: null,
      created_at: null,
      download_url: null,
      allowed_actions: [],
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyAttachmentList(): AttachmentList {
  return { items: [], next_cursor: null, trace_id: "" };
}

export function emptyReviewEnvelope(scope?: CollabScope): ReviewEnvelope {
  return {
    data: {
      id: "",
      requirement_id: null,
      result: "",
      opinion: "",
      reviewer_id: null,
      reviewer_name: null,
      reviewer_type: null,
      created_by: null,
      created_at: null,
      rev: 0,
      scope: scope ?? DEFAULT_SCOPE,
      allowed_actions: [],
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyReviewList(): ReviewList {
  return { items: [], next_cursor: null, trace_id: "" };
}

export function emptyTemplate(): RequirementTemplate {
  return {
    id: "",
    scope: DEFAULT_SCOPE,
    rev: 0,
    state: "",
    type: "",
    name: "",
    description: null,
    fields: [],
    states: [],
    edges: [],
    roles: [],
    allowed_actions: [],
    created_at: null,
    updated_at: null,
  };
}

export function emptyTemplateEnvelope(): TemplateEnvelope {
  return { data: emptyTemplate(), allowed_actions: [], trace_id: "" };
}

export function emptyTemplateList(): TemplateList {
  return { items: [], next_cursor: null, trace_id: "" };
}

export function emptyEventList(): EventList {
  return { items: [], next_cursor: null, trace_id: "" };
}

// ---------------------------------------------------------------------------
// Helpers shared by core and views
// ---------------------------------------------------------------------------

export function normalizeScope(scope: CollabScope): CollabScope {
  if (scope.kind === "tenant") {
    return { kind: "tenant", tenant_id: scope.tenant_id.trim() };
  }
  if (scope.kind === "workspace") {
    return {
      kind: "workspace",
      tenant_id: scope.tenant_id.trim(),
      workspace_id: (scope.workspace_id ?? "").trim(),
    };
  }
  return {
    kind: "project",
    tenant_id: scope.tenant_id.trim(),
    workspace_id: (scope.workspace_id ?? "").trim(),
    project_id: (scope.project_id ?? "").trim(),
  };
}

export function scopeToQuery(scope: CollabScope): Record<string, string | undefined> {
  const normalized = normalizeScope(scope);
  return {
    scope_kind: normalized.kind,
    tenant_id: normalized.tenant_id || undefined,
    workspace_id: normalized.kind === "tenant" ? undefined : normalized.workspace_id,
    project_id: normalized.kind === "project" ? normalized.project_id : undefined,
  };
}

export function scopeLabelKey(kind: string): string {
  return kind === "workspace" || kind === "project" ? `scope.${kind}` : "scope.tenant";
}

export function templateInitialState(template: RequirementTemplate | null | undefined): string {
  if (!template) return "";
  const initial = template.states.find((state) => state.initial);
  if (initial?.code) return initial.code;
  const draft = template.states.find((state) => state.code === "draft");
  if (draft?.code) return draft.code;
  return template.states[0]?.code ?? "";
}

export function allowedTransitionTargets(
  template: RequirementTemplate | null | undefined,
  state: string,
): string[] {
  if (!template || !state) return [];
  const seen = new Set<string>();
  for (const edge of template.edges) {
    if (edge.from !== state) continue;
    if (!edge.to || edge.to === state) continue;
    const target = template.states.find((item) => item.code === edge.to);
    // Baseline-confirmed targets require the baseline confirmation flow and are
    // rejected by the transition endpoint until that slice is delivered.
    if (target?.baseline_confirmed) continue;
    seen.add(edge.to);
  }
  return [...seen];
}

export function findTransitionEdge(
  template: RequirementTemplate | null | undefined,
  state: string,
  target: string,
): TemplateEdge | null {
  if (!template) return null;
  return (
    template.edges.find((edge) => edge.from === state && edge.to === target) ?? null
  );
}

export function isCollabView(value: unknown): value is CollabView {
  return typeof value === "string" && (COLLAB_VIEWS as readonly string[]).includes(value);
}

export function requirementStateLabelKey(state: string): string | null {
  return (DEFAULT_REQUIREMENT_STATES as readonly string[]).includes(state)
    ? `state.${state}`
    : null;
}

/** Build the wire body for POST /requirements from validated form input. */
export function buildRequirementCreateBody(input: CreateRequirementInput): Record<string, unknown> {
  const roles = input.roles
    .filter((role): role is RoleAssignmentInput => !!role && typeof role.role === "string")
    .map((role) => {
      const users: string[] = [];
      if (role.user && role.user.trim()) users.push(role.user.trim());
      for (const user of role.users ?? []) {
        if (typeof user === "string" && user.trim()) users.push(user.trim());
      }
      return { role: role.role.trim(), users };
    })
    .filter((entry) => entry.role.length > 0 && entry.users.length > 0);
  const values: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(input.values ?? {})) {
    if (value === undefined || value === null) continue;
    if (typeof value === "string" && value.trim() === "") continue;
    values[key] = typeof value === "string" ? value.trim() : value;
  }
  const body: Record<string, unknown> = {
    scope: normalizeScope(input.scope),
    type: input.type.trim(),
    title: input.title.trim(),
    values,
    roles,
  };
  if (input.owner.trim()) body.owner = input.owner.trim();
  if (input.priority.trim()) body.priority = input.priority.trim();
  return body;
}

/** Build the wire body for POST /requirements/{id}/transition. */
export function buildTransitionBody(input: TransitionInput): Record<string, unknown> {
  const body: Record<string, unknown> = { to: input.to.trim() };
  if (typeof input.comment === "string" && input.comment.trim() !== "") {
    body.comment = input.comment.trim();
  }
  if (input.receivers && input.receivers.length > 0) {
    body.receivers = input.receivers
      .map((receiver) => ({ kind: receiver.kind, id: receiver.id.trim() }))
      .filter((receiver) => receiver.id.length > 0);
  }
  if (input.values && Object.keys(input.values).length > 0) {
    const values: Record<string, unknown> = {};
    for (const [key, value] of Object.entries(input.values)) {
      if (value === undefined || value === null) continue;
      if (typeof value === "string" && value.trim() === "") continue;
      values[key] = typeof value === "string" ? value.trim() : value;
    }
    if (Object.keys(values).length > 0) body.values = values;
  }
  return body;
}

export function receiversFromRaw(raw: unknown): Receiver[] {
  if (!Array.isArray(raw)) return [];
  const receivers: Receiver[] = [];
  for (const item of raw) {
    const obj = asRecord(item);
    if (!obj) continue;
    const kind = obj.kind === "agent" ? "agent" : "user";
    const id = typeof obj.id === "string" ? obj.id : "";
    if (id) receivers.push({ kind, id });
  }
  return receivers;
}

export { optBool as optionalBooleanSchema, recordOfUnknown };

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
  /** True when the edge requires a non-empty handover comment. */
  comment_required: boolean;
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
  /** Legacy single-target comment requirement when `targets` is absent. */
  comment_required?: boolean;
  /** True when the template came from the server; false for the fallback. */
  configured: boolean;
}

export const EMPTY_HANDOVER_LIST = {
  items: [] as Handover[],
  next_cursor: "",
  trace_id: "",
};
