import { z } from "zod";

/**
 * Collaboration contract v0.1 types and lenient Zod schemas for the shared
 * change history, process event timeline, audit log, and task context pack.
 *
 * Every payload is parsed with `parseWithFallback`: unknown server fields are
 * ignored, missing optional fields get defaults, and unknown enum values are
 * kept as strings so installed clients keep rendering when the server evolves.
 */

const stringWithDefault = (fallback = "") =>
  z.preprocess(
    (value) => (typeof value === "string" ? value : value == null ? fallback : String(value)),
    z.string(),
  );

const nullableString = z.preprocess(
  (value) => (value == null ? null : typeof value === "string" ? value : String(value)),
  z.string().nullable(),
);

const numberWithDefault = (fallback = 0) =>
  z.preprocess(
    (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
    z.number().default(fallback),
  );

export const listOf = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(schema).default([]),
  );

export const recordOf = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  z.record(z.string(), z.unknown()),
);

// ---------------------------------------------------------------------------
// Shared scope and actor shapes
// ---------------------------------------------------------------------------

export const CollabEventScopeSchema = z
  .object({
    kind: stringWithDefault("tenant"),
    tenant_id: stringWithDefault(""),
    workspace_id: nullableString,
    project_id: nullableString,
  })
  .loose();
export type CollabEventScope = z.infer<typeof CollabEventScopeSchema>;

export const COLLAB_ACTOR_TYPES = ["user", "agent", "system"] as const;
export type CollabActorType = (typeof COLLAB_ACTOR_TYPES)[number];

export const CollabEventActorSchema = z
  .object({
    type: stringWithDefault("system"),
    id: nullableString,
    task_id: nullableString,
  })
  .loose();
export type CollabEventActor = z.infer<typeof CollabEventActorSchema>;

// ---------------------------------------------------------------------------
// Process events (contract v0.1 §10)
// ---------------------------------------------------------------------------

export const COLLAB_EVENT_SOURCES = ["demand", "execution"] as const;
export type CollabEventSource = (typeof COLLAB_EVENT_SOURCES)[number];

/**
 * Process-event types consumed by the shared timeline. The list mirrors the
 * server-side coverage manifest (`trace/coverage.go`) plus `event.corrected`
 * and the four observable failure events from `docs/collab-trace-v1.md`.
 * Unknown server types still render raw; this list drives filter options.
 */
export const COLLAB_EVENT_TYPES = [
  "demand.requirement.updated",
  "demand.requirement.transitioned",
  "demand.baseline.confirmed",
  "delivery.solution.changed",
  "delivery.solution.activated",
  "handover.accepted",
  "handover.decided",
  "gate.voted",
  "delivery.gate.changed",
  "delivery.acceptance.changed",
  "planning.iteration.changed",
  "planning.release.changed",
  "delivery.progress.changed",
  "delivery.merge.changed",
  "sync.failed",
  "blocking.role_unmapped",
  "agent.blocked",
  "agent.failed",
  "event.corrected",
] as const;
export type CollabEventType = (typeof COLLAB_EVENT_TYPES)[number];

/**
 * Audit outcome values used by the server audit query (`success`, `denied`,
 * `failure`). Kept here so views and tests share the contract vocabulary.
 */
export const COLLAB_AUDIT_RESULTS = ["success", "denied", "failure"] as const;
export const COLLAB_AUDIT_CATEGORIES = ["collab", "collab_security"] as const;

const objectWithDefault = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess((value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}), schema);

export const CollabEventSchema = z
  .object({
    event_id: stringWithDefault(""),
    tenant_id: stringWithDefault(""),
    scope: objectWithDefault(CollabEventScopeSchema),
    source: stringWithDefault("demand"),
    stream_id: stringWithDefault(""),
    seq: numberWithDefault(0),
    schema_version: stringWithDefault("v0.1"),
    type: stringWithDefault(""),
    actor: objectWithDefault(CollabEventActorSchema),
    occurred_at: stringWithDefault(""),
    trace_id: stringWithDefault(""),
    refs: recordOf,
    payload: recordOf,
  })
  .loose();
export type CollabEvent = z.infer<typeof CollabEventSchema>;

export const CollabEventListSchema = z
  .object({
    items: listOf(CollabEventSchema),
    next_cursor: nullableString,
    trace_id: nullableString,
  })
  .loose();
export type CollabEventList = z.infer<typeof CollabEventListSchema>;

// ---------------------------------------------------------------------------
// Audit records (collab audit sink shape)
// ---------------------------------------------------------------------------

export const CollabAuditRecordSchema = z
  .object({
    id: stringWithDefault(""),
    event_id: nullableString,
    occurred_at: stringWithDefault(""),
    tenant_id: nullableString,
    workspace_id: nullableString,
    project_id: nullableString,
    category: stringWithDefault("collab"),
    action: stringWithDefault(""),
    actor_type: stringWithDefault(""),
    actor_id: nullableString,
    target_type: nullableString,
    target_id: nullableString,
    result: stringWithDefault(""),
    reason_code: nullableString,
    metadata: recordOf,
    request_id: nullableString,
    trace_id: nullableString,
    ip: nullableString,
  })
  .loose();
export type CollabAuditRecord = z.infer<typeof CollabAuditRecordSchema>;

export const CollabAuditListSchema = z
  .object({
    items: listOf(CollabAuditRecordSchema),
    next_cursor: nullableString,
    trace_id: nullableString,
  })
  .loose();
export type CollabAuditList = z.infer<typeof CollabAuditListSchema>;

// ---------------------------------------------------------------------------
// Task context pack (contract v0.1: {principal, refs, relations, valid_at})
// ---------------------------------------------------------------------------

export const CollabContextPackSchema = z
  .object({
    principal: recordOf,
    refs: z.unknown(),
    relations: z.unknown(),
    valid_at: nullableString,
    task_id: nullableString,
  })
  .loose();
export type CollabContextPack = z.infer<typeof CollabContextPackSchema>;

export const EMPTY_EVENT_LIST: CollabEventList = {
  items: [],
  next_cursor: null,
  trace_id: null,
};

export const EMPTY_AUDIT_LIST: CollabAuditList = {
  items: [],
  next_cursor: null,
  trace_id: null,
};

export const EMPTY_CONTEXT_PACK: CollabContextPack = {
  principal: {},
  refs: {},
  relations: [],
  valid_at: null,
  task_id: null,
};
