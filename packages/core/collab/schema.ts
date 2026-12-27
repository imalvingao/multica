import { z } from "zod";

/**
 * Collaboration API contract v0.1.2 (docs/collab-v1-contract.md) types and
 * lenient Zod schemas for the sync-record view (slice T-06b).
 *
 * Every UI-consumed payload is parsed through these schemas so installed
 * desktop clients survive newer backends: unknown fields are tolerated and
 * unknown enum values degrade to their raw string instead of crashing.
 */

const optionalString = z.preprocess(
  (value) => (value == null ? undefined : typeof value === "string" ? value : String(value)),
  z.string().optional(),
);

const nullableString = z.preprocess(
  (value) => (value == null ? null : typeof value === "string" ? value : String(value)),
  z.string().nullable(),
);

const stringWithDefault = (fallback: string) =>
  z.preprocess(
    (value) => (typeof value === "string" ? value : fallback),
    z.string(),
  );

const nonNegativeNumberWithDefault = (fallback: number) =>
  z.preprocess(
    (value) =>
      typeof value === "number" && Number.isFinite(value) && value >= 0
        ? value
        : fallback,
    z.number(),
  );

/** Count Unicode code points (not UTF-16 units) to match the server's rune limit. */
export function codePointLength(value: string): number {
  return Array.from(value).length;
}

export const COLLAB_SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type CollabScopeKind = (typeof COLLAB_SCOPE_KINDS)[number];

export interface CollabSyncScope {
  kind: CollabScopeKind;
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export const SYNC_STATUSES = ["pending", "success", "failed", "skipped_stale"] as const;
export type SyncStatus = (typeof SYNC_STATUSES)[number];

export const SYNC_OBJECT_TYPES = ["iteration", "release"] as const;
export type SyncObjectType = (typeof SYNC_OBJECT_TYPES)[number];

export const SYNC_EVENT_TYPES = [
  "planning.iteration.changed",
  "planning.release.changed",
] as const;
export type SyncEventType = (typeof SYNC_EVENT_TYPES)[number];

export const SYNC_ACTIONS = ["create", "change", "complete", "cancel", "archive"] as const;
export type SyncAction = (typeof SYNC_ACTIONS)[number];
export type SyncActionLabel = SyncAction | "unknown";

/**
 * Normalize the server's business action for display. The canonical contract
 * field is `action` with create/change/complete/cancel/archive; raw event
 * actions are accepted only when they are unambiguous or paired with the
 * server-supplied target_state. Never infer an action from event_type or from
 * the object's latest state.
 */
export function normalizeSyncAction(
  action?: string | null,
  targetState?: string | null,
): SyncActionLabel {
  const raw = (action ?? "").trim().toLowerCase();
  if (raw === "create" || raw === "created") return "create";
  if (raw === "change" || raw === "updated" || raw === "scope_changed") return "change";
  if (raw === "complete" || raw === "completed") return "complete";
  if (raw === "cancel" || raw === "cancelled" || raw === "canceled") return "cancel";
  if (raw === "archive" || raw === "archived") return "archive";
  if (raw === "state_changed") {
    const target = (targetState ?? "").trim().toLowerCase();
    if (target === "completed") return "complete";
    if (target === "cancelled" || target === "canceled") return "cancel";
  }
  return "unknown";
}

export function isSyncStatus(value: string): value is SyncStatus {
  return (SYNC_STATUSES as readonly string[]).includes(value);
}

/**
 * Which resend action a record offers. `failed` records offer a retry and
 * `pending` (stuck upstream) records offer a manual resend with the original
 * event ID. Successful and `skipped_stale` records are informational only:
 * re-sending an ignored stale event is skipped again.
 */
export type SyncRetryActionKind = "retry" | "resend";

export function syncRetryActionKind(status: string): SyncRetryActionKind | null {
  if (status === "failed") return "retry";
  if (status === "pending") return "resend";
  return null;
}

export const SyncRecordSchema = z.object({
  event_id: stringWithDefault(""),
  rev: nonNegativeNumberWithDefault(1),
  object_type: stringWithDefault("unknown"),
  object_id: stringWithDefault(""),
  event_type: stringWithDefault("unknown"),
  action: optionalString,
  target_state: optionalString,
  source_version: nonNegativeNumberWithDefault(0),
  status: stringWithDefault("pending"),
  attempt: nonNegativeNumberWithDefault(0),
  last_error: nullableString,
  updated_at: nullableString,
});
export type SyncRecord = z.infer<typeof SyncRecordSchema>;

export interface SyncPermissions {
  "sync.read": boolean;
  "sync.retry": boolean;
}

export const EMPTY_SYNC_PERMISSIONS: SyncPermissions = Object.freeze({
  "sync.read": false,
  "sync.retry": false,
});

/**
 * Normalize the authoritative effective permission metadata returned with
 * `GET /sync` (contract v0.1.2 §6.4). Missing, malformed, or error responses
 * default both decisions to false; `sync.retry` is always false whenever
 * `sync.read` is not effective. Clients never infer permissions from roles.
 */
export function normalizeSyncPermissions(value: unknown): SyncPermissions {
  const raw =
    value !== null && typeof value === "object" && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {};
  const read = raw["sync.read"] === true;
  const retry = read && raw["sync.retry"] === true;
  return { "sync.read": read, "sync.retry": retry };
}

export const SyncPermissionsSchema = z.preprocess(
  normalizeSyncPermissions,
  z.object({
    "sync.read": z.boolean(),
    "sync.retry": z.boolean(),
  }),
);

export const SyncRecordListSchema = z.object({
  items: z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(SyncRecordSchema),
  ),
  next_cursor: z.preprocess(
    (value) => (typeof value === "string" ? value : ""),
    z.string(),
  ),
  trace_id: optionalString,
  permissions: SyncPermissionsSchema,
});
export type SyncRecordList = z.infer<typeof SyncRecordListSchema>;

export const SyncRetryResultSchema = z.object({
  event_id: stringWithDefault(""),
  original_event_id: stringWithDefault(""),
  status: stringWithDefault("pending"),
  attempt: nonNegativeNumberWithDefault(1),
  reason: stringWithDefault(""),
  scheduled_at: stringWithDefault(""),
});
export type SyncRetryResult = z.infer<typeof SyncRetryResultSchema>;

export const SyncRetryEnvelopeSchema = z.object({
  data: SyncRetryResultSchema,
  allowed_actions: z.preprocess(
    (value) =>
      Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [],
    z.array(z.string()),
  ),
  trace_id: optionalString,
});
export type SyncRetryEnvelope = z.infer<typeof SyncRetryEnvelopeSchema>;

export const CollabErrorEnvelopeSchema = z.object({
  code: stringWithDefault("INTERNAL"),
  message: stringWithDefault(""),
  field: optionalString,
  trace_id: optionalString,
  retryable: z.preprocess((value) => (typeof value === "boolean" ? value : false), z.boolean()),
});
export type CollabErrorEnvelope = z.infer<typeof CollabErrorEnvelopeSchema>;

export const EMPTY_SYNC_RECORD_LIST: SyncRecordList = {
  items: [],
  next_cursor: "",
  permissions: { ...EMPTY_SYNC_PERMISSIONS },
};

export * from "./trace-schema";
