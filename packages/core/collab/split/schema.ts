/**
 * Lenient Zod schemas for split-flow payloads. Responses are normalized
 * before parsing so newer servers adding fields or returning aliases do not
 * blank the panel; missing collections default to empty arrays.
 */
import { z } from "zod";
import { parseWithFallback } from "../../api/schema";
import {
  SPLIT_KINDS,
  type SplitBatch,
  type SplitFields,
  type SplitKind,
  type SplitOptions,
  type SplitPolicyConfig,
  type SplitPolicyRecord,
  type SplitRetryEventResult,
  type SplitSourceKind,
  type SplitTrace,
} from "./types";

const asRecord = (value: unknown): Record<string, unknown> =>
  value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};

const text = (fallback = "") =>
  z.preprocess(
    (value) =>
      typeof value === "string"
        ? value
        : typeof value === "number" || typeof value === "boolean"
          ? String(value)
          : fallback,
    z.string(),
  );

const nullableText = z.preprocess(
  (value) =>
    typeof value === "string"
      ? value
      : typeof value === "number" || typeof value === "boolean"
        ? String(value)
        : null,
  z.string().nullable(),
);

const numberOr = (fallback = 0) =>
  z.preprocess((value) => {
    if (typeof value === "number" && Number.isFinite(value)) return value;
    if (typeof value === "string" && value.trim() !== "") {
      const parsed = Number(value);
      if (Number.isFinite(parsed)) return parsed;
    }
    return fallback;
  }, z.number());

const boolOr = (fallback = false) =>
  z.preprocess((value) => (typeof value === "boolean" ? value : fallback), z.boolean());

const arrayOf = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess((value) => (Array.isArray(value) ? value : []), z.array(schema));

const stringList = z.preprocess(
  (value) => (Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : []),
  z.array(z.string()),
);

const objectOf = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  z.record(z.string(), z.unknown()),
);

const kindSchema = z.preprocess(
  (value) => (typeof value === "string" && (SPLIT_KINDS as readonly string[]).includes(value) ? value : "issue"),
  z.enum(SPLIT_KINDS),
) as unknown as z.ZodType<SplitKind>;

const sourceKindSchema = z.preprocess(
  (value) => (value === "epic" || value === "story" || value === "requirement" ? value : "requirement"),
  z.enum(["requirement", "epic", "story"]),
) as unknown as z.ZodType<SplitSourceKind>;

const OwnerSchema = z
  .preprocess(
    (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : null),
    z.object({ type: text(""), id: text("") }).nullable(),
  )
  .catch(null);

const FieldsSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    title: text(""),
    description: text(""),
    criteria: stringList,
    type: text(""),
    priority: text(""),
    owner: OwnerSchema,
    followers: stringList,
    solution_refs: stringList,
    custom: objectOf,
    comment: text("").optional(),
  }),
) as unknown as z.ZodType<SplitFields>;

const NodeMetaSchema = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : undefined),
  z
    .object({
      origin: text("manual"),
      agent_id: nullableText.optional(),
      edited: boolOr(false).optional(),
      review_required: boolOr(false).optional(),
    })
    .optional(),
);

const NodeSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    local_id: text(""),
    parent_local_id: nullableText,
    kind: kindSchema,
    reason: text(""),
    fields: FieldsSchema,
    meta: NodeMetaSchema,
  }),
);

const StepSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    kind: kindSchema,
    agent_id: nullableText,
    default_agent_id: nullableText.optional(),
    manual_allowed: boolOr(true).optional(),
  }),
);

const AttemptSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    step: text(""),
    attempt: numberOr(1),
    run_id: nullableText.optional(),
    status: text(""),
    error_code: nullableText.optional(),
  }),
);

const ViolationSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    local_id: text("").optional(),
    field: text("").optional(),
    code: text(""),
  }),
);

const ResultItemSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    local_id: text(""),
    kind: text(""),
    id: text(""),
    code: nullableText.optional(),
    parent_id: nullableText.optional(),
  }),
);

const SourceSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    kind: sourceKindSchema,
    id: text(""),
    rev: numberOr(0).optional(),
  }),
);

export const SplitBatchSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    id: text(""),
    rev: numberOr(0),
    status: text("draft"),
    source: SourceSchema,
    snapshot_hash: text(""),
    steps: arrayOf(StepSchema),
    include_children: boolOr(false),
    existing_primary_id: nullableText.optional(),
    baseline_id: nullableText.optional(),
    nodes: arrayOf(NodeSchema),
    attempts: arrayOf(AttemptSchema),
    violations: arrayOf(ViolationSchema),
    tree_hash: text(""),
    result: z
      .preprocess(
        (value) => (Array.isArray(value) ? value : null),
        z.array(ResultItemSchema).nullable(),
      ),
  }),
) as unknown as z.ZodType<SplitBatch>;

export const SplitOptionsSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    allowed: boolOr(false),
    blockers: arrayOf(ViolationSchema),
    source_rev: numberOr(0),
    baseline_id: nullableText,
    snapshot_hash: text(""),
    policy_rev: numberOr(0).nullable().optional(),
    steps: arrayOf(StepSchema),
    prefill: z
      .preprocess(
        (value) =>
          value && typeof value === "object" && !Array.isArray(value) ? value : null,
        z
          .object({
            fields: objectOf,
            custom: objectOf,
            unmapped_custom: stringList,
          })
          .nullable(),
      )
      .catch(null),
    existing: arrayOf(
      z.preprocess(
        (value) => asRecord(value),
        z.object({
          kind: text(""),
          id: text(""),
          title: text(""),
          code: nullableText.optional(),
          state: nullableText.optional(),
        }),
      ),
    ),
  }),
) as unknown as z.ZodType<SplitOptions>;

const TraceNodeSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    kind: text(""),
    id: text(""),
    code: nullableText,
    title: nullableText,
    rev: numberOr(0).nullable().optional(),
    status: nullableText,
    url: nullableText,
  }),
);

const TraceEdgeSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    from: text(""),
    to: text(""),
    type: text(""),
    primary: boolOr(false),
  }),
);

const ProgressSchema = z
  .preprocess(
    (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : null),
    z
      .object({
        value: text(""),
        updated_at: nullableText,
        sync_status: text(""),
        event_id: nullableText.optional(),
      })
      .nullable(),
  )
  .catch(null);

export const SplitTraceSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    nodes: arrayOf(TraceNodeSchema),
    edges: arrayOf(TraceEdgeSchema),
    progress: ProgressSchema,
    next_cursor: nullableText,
  }),
) as unknown as z.ZodType<SplitTrace>;

const mappingSchema = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  z.record(z.string(), z.string()),
);

export const SplitPolicyConfigSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    enabled: boolOr(true),
    agents: z.preprocess(
      (value) => asRecord(value),
      z.object({
        epic: nullableText,
        story: nullableText,
        issue: nullableText,
      }),
    ),
    story_to_epic: mappingSchema,
    epic_to_requirement: mappingSchema,
  }),
) as unknown as z.ZodType<SplitPolicyConfig>;

export const SplitPolicyRecordSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    rev: numberOr(0),
    config: SplitPolicyConfigSchema,
  }),
) as unknown as z.ZodType<SplitPolicyRecord>;

export const SplitRetryEventSchema = z.preprocess(
  (value) => asRecord(value),
  z.object({
    event_id: text(""),
    status: text("queued"),
  }),
) as unknown as z.ZodType<SplitRetryEventResult>;

const EMPTY_BATCH: SplitBatch = {
  id: "",
  rev: 0,
  status: "draft",
  source: { kind: "requirement", id: "" },
  snapshot_hash: "",
  steps: [],
  include_children: false,
  nodes: [],
  attempts: [],
  violations: [],
  tree_hash: "",
  result: null,
};

const EMPTY_OPTIONS: SplitOptions = {
  allowed: false,
  blockers: [],
  source_rev: 0,
  baseline_id: null,
  snapshot_hash: "",
  steps: [],
  prefill: null,
  existing: [],
};

const EMPTY_TRACE: SplitTrace = { nodes: [], edges: [], progress: null, next_cursor: null };

export function parseSplitBatch(data: unknown, endpoint = "split batch"): SplitBatch {
  return parseWithFallback(data, SplitBatchSchema, EMPTY_BATCH, { endpoint });
}

export function parseSplitOptions(data: unknown, endpoint = "GET /split/options"): SplitOptions {
  return parseWithFallback(data, SplitOptionsSchema, EMPTY_OPTIONS, { endpoint });
}

export function parseSplitTrace(data: unknown, endpoint = "GET /split/trace"): SplitTrace {
  return parseWithFallback(data, SplitTraceSchema, EMPTY_TRACE, { endpoint });
}

export function defaultSplitPolicyConfig(): SplitPolicyConfig {
  return {
    enabled: true,
    agents: { epic: null, story: null, issue: null },
    story_to_epic: {
      draft: "draft",
      todo: "draft",
      in_progress: "active",
      active: "active",
      blocked: "blocked",
      done: "done",
    },
    epic_to_requirement: {
      draft: "pending",
      active: "in_progress",
      blocked: "blocked",
      done: "done",
    },
  };
}

export function parseSplitPolicy(data: unknown, endpoint = "GET /templates/{id}/split-policy"): SplitPolicyRecord {
  const fallback: SplitPolicyRecord = { rev: 0, config: defaultSplitPolicyConfig() };
  return parseWithFallback(data, SplitPolicyRecordSchema, fallback, { endpoint });
}

export function parseSplitRetryEvent(data: unknown, endpoint = "POST /split/events/{id}/retry"): SplitRetryEventResult {
  return parseWithFallback(data, SplitRetryEventSchema, { event_id: "", status: "queued" }, { endpoint });
}
