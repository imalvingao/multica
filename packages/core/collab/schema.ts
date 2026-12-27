import { z } from "zod";

/**
 * Collaboration API contract v0.1 (docs/collab-v1-contract.md) types and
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

export interface CollabScope {
  kind: CollabScopeKind;
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export const SYNC_STATUSES = ["pending", "success", "failed", "skipped_stale"] as const;
export type SyncStatus = (typeof SYNC_STATUSES)[number];

export const SYNC_OBJECT_TYPES = ["iteration", "release"] as const;
export type SyncObjectType = (typeof SYNC_OBJECT_TYPES)[number];

export const SYNC_EVENT_TYPES = ["create", "change", "complete", "cancel", "archive"] as const;
export type SyncEventType = (typeof SYNC_EVENT_TYPES)[number];

export function isSyncStatus(value: string): value is SyncStatus {
  return (SYNC_STATUSES as readonly string[]).includes(value);
}

/**
 * Which resend action a record offers. `failed` records offer a retry;
 * `pending` (stuck upstream) and `skipped_stale` (ignored stale delivery)
 * records offer a manual resend with the original event ID. Successful
 * records have no action.
 */
export type SyncRetryActionKind = "retry" | "resend";

export function syncRetryActionKind(status: string): SyncRetryActionKind | null {
  if (status === "failed") return "retry";
  if (status === "pending" || status === "skipped_stale") return "resend";
  return null;
}

export const SyncRecordSchema = z.object({
  event_id: stringWithDefault(""),
  rev: nonNegativeNumberWithDefault(1),
  object_type: stringWithDefault("unknown"),
  object_id: stringWithDefault(""),
  event_type: stringWithDefault("unknown"),
  source_version: nonNegativeNumberWithDefault(0),
  status: stringWithDefault("pending"),
  attempt: nonNegativeNumberWithDefault(0),
  last_error: nullableString,
  updated_at: nullableString,
});
export type SyncRecord = z.infer<typeof SyncRecordSchema>;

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

export const EMPTY_SYNC_RECORD_LIST: SyncRecordList = { items: [], next_cursor: "" };
