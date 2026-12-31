import { z } from "zod";
import { parseWithFallback } from "../../api/schema";

/**
 * split.v1 DTO schemas (ARC-MUL-372 §3.3). Server payloads are parsed through
 * lenient schemas with defaults so an unknown server enum still renders; the
 * UI never trusts `as T` on wire payloads.
 */

export const SPLIT_KINDS = ["epic", "story", "issue", "sub_issue"] as const;
export type SplitKind = (typeof SPLIT_KINDS)[number];

export const SPLIT_SOURCE_KINDS = ["requirement", "epic", "story"] as const;
export type SplitSourceKind = (typeof SPLIT_SOURCE_KINDS)[number];

/** Trace lookups also support an issue id for the issue detail source card. */
export const SPLIT_TRACE_KINDS = ["requirement", "epic", "story", "issue"] as const;
export type SplitTraceKind = (typeof SPLIT_TRACE_KINDS)[number];

export const SPLIT_BATCH_STATUSES = [
  "draft",
  "generating",
  "review",
  "failed",
  "committed",
] as const;
export type SplitBatchStatus = (typeof SPLIT_BATCH_STATUSES)[number];

export const SPLIT_STORY_TYPES = ["user_story", "enabler_story"] as const;
export type SplitStoryType = (typeof SPLIT_STORY_TYPES)[number];

export const SPLIT_EXECUTORS = ["local", "external"] as const;
export type SplitExecutor = (typeof SPLIT_EXECUTORS)[number];

export const SPLIT_ACTOR_KINDS = ["user", "agent"] as const;
export type SplitActorKind = (typeof SPLIT_ACTOR_KINDS)[number];

export const SPLIT_PRIORITIES = ["urgent", "high", "medium", "low", "none"] as const;

/** Contract §3.4 limits enforced by the server and mirrored in client checks. */
export const SPLIT_MAX_NODES = 100;
export const SPLIT_MAX_DEPTH = 4;
export const SPLIT_TREE_MAX_BYTES = 1024 * 1024;
export const SPLIT_LAYER_TIMEOUT_MS = 120_000;

const stringWithDefault = (fallback = "") =>
  z.preprocess(
    (value) => (typeof value === "string" ? value : undefined),
    z.string().default(fallback),
  );

const stringArray = z.preprocess(
  (value) =>
    Array.isArray(value)
      ? value.filter((item): item is string => typeof item === "string" && item.length > 0)
      : [],
  z.array(z.string()).default([]),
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

const boolWithDefault = (fallback = false) =>
  z.preprocess(
    (value) => (typeof value === "boolean" ? value : undefined),
    z.boolean().default(fallback),
  );

const objectRecord = z.preprocess(
  (value) =>
    value && typeof value === "object" && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {},
  z.record(z.string(), z.unknown()).default({}),
);

export const SplitKindSchema = z.enum(SPLIT_KINDS).catch("epic");
export const SplitSourceKindSchema = z.enum(SPLIT_SOURCE_KINDS).catch("requirement");
export const SplitBatchStatusSchema = z.enum(SPLIT_BATCH_STATUSES).catch("draft");
export const SplitActorKindSchema = z.enum(SPLIT_ACTOR_KINDS).catch("user");
export const SplitExecutorSchema = z.enum(SPLIT_EXECUTORS).catch("local");

export const SplitSourceSchema = z
  .object({
    kind: SplitSourceKindSchema,
    id: stringWithDefault(),
    rev: numberWithDefault(0),
  })
  .default({ kind: "requirement", id: "", rev: 0 });

export const SplitActorSchema = z.object({
  type: SplitActorKindSchema,
  id: stringWithDefault(),
});

const templateVersionString = z.preprocess(
  (value) =>
    typeof value === "string"
      ? value
      : typeof value === "number" && Number.isFinite(value)
        ? String(value)
        : undefined,
  z.string().default(""),
);

export const SplitProfileSchema = z.object({
  id: stringWithDefault(),
  label: stringWithDefault(),
  model: stringWithDefault(),
  template_version: templateVersionString,
  agent_id: nullableString,
});

export const SplitStepSchema = z.object({
  kind: SplitKindSchema,
  agent_id: nullableString,
  // External executor fields (D7). Absent on local-mode payloads.
  profile_id: nullableString.optional(),
  generation: numberWithDefault(0).optional(),
  model: stringWithDefault("").optional(),
  template_digest: stringWithDefault("").optional(),
  policy_rev: numberWithDefault(0).optional(),
});

export const SplitNodeFieldsSchema = z.object({
  title: stringWithDefault(),
  description: stringWithDefault(),
  criteria: stringArray,
  type: nullableString,
  priority: nullableString,
  owner: SplitActorSchema.nullable().catch(null),
  followers: stringArray,
  solution_refs: stringArray,
  custom: objectRecord,
  comment: nullableString,
});

export const SplitNodeSchema = z.object({
  local_id: stringWithDefault(),
  parent_local_id: nullableString,
  kind: SplitKindSchema,
  reason: stringWithDefault(),
  fields: SplitNodeFieldsSchema.default({
    title: "",
    description: "",
    criteria: [],
    type: null,
    priority: null,
    owner: null,
    followers: [],
    solution_refs: [],
    custom: {},
    comment: null,
  }),
});

export const SplitAttemptSchema = z.object({
  step: SplitKindSchema,
  attempt: numberWithDefault(0),
  run_id: nullableString,
  call_id: nullableString.optional(),
  status: stringWithDefault(""),
  error_code: stringWithDefault(""),
});

export const SplitViolationSchema = z.object({
  local_id: stringWithDefault(),
  field: stringWithDefault(),
  code: stringWithDefault(),
});

export const SplitResultItemSchema = z.object({
  local_id: stringWithDefault(),
  kind: SplitKindSchema,
  id: stringWithDefault(),
  code: stringWithDefault(),
  parent_id: nullableString,
});

export const SplitBatchSchema = z.object({
  id: stringWithDefault(),
  rev: numberWithDefault(0),
  status: SplitBatchStatusSchema,
  source: SplitSourceSchema,
  snapshot_hash: stringWithDefault(),
  // Absent on legacy/local payloads: local is the default.
  executor: SplitExecutorSchema.optional(),
  generation: numberWithDefault(0).optional(),
  steps: z.array(SplitStepSchema).default([]),
  include_children: boolWithDefault(false),
  nodes: z.array(SplitNodeSchema).default([]),
  attempts: z.array(SplitAttemptSchema).default([]),
  violations: z.array(SplitViolationSchema).default([]),
  tree_hash: stringWithDefault(),
  result: z.array(SplitResultItemSchema).nullable().catch(null),
});

export const SplitBlockerSchema = z.object({
  code: stringWithDefault(),
  field: stringWithDefault(),
});

export const SplitOptionsStepSchema = z.object({
  kind: SplitKindSchema,
  default_agent_id: nullableString,
  manual_allowed: boolWithDefault(true),
  // External executor fields (D7). Absent on local payloads.
  default_profile_id: nullableString.optional(),
  agent_available: boolWithDefault(true).optional(),
  agent_unavailable_reason: nullableString.optional(),
  profiles: z.array(SplitProfileSchema).optional(),
  blocker: SplitBlockerSchema.nullable().optional(),
});

export const SplitExistingItemSchema = z.object({
  kind: SplitKindSchema,
  id: stringWithDefault(),
  title: stringWithDefault(),
  code: nullableString.optional(),
  status: nullableString.optional(),
  source: nullableString.optional(),
});

export const SplitOptionsSchema = z.object({
  allowed: boolWithDefault(false),
  blockers: z.array(SplitBlockerSchema).default([]),
  source_rev: numberWithDefault(0),
  baseline_id: nullableString,
  snapshot_hash: stringWithDefault(),
  executor: SplitExecutorSchema.optional(),
  generation: numberWithDefault(0).optional(),
  steps: z.array(SplitOptionsStepSchema).default([]),
  prefill: SplitNodeFieldsSchema.default({
    title: "",
    description: "",
    criteria: [],
    type: null,
    priority: null,
    owner: null,
    followers: [],
    solution_refs: [],
    custom: {},
    comment: null,
  }),
  existing: z.array(SplitExistingItemSchema).default([]),
  policy_rev: numberWithDefault(0),
});

export const SplitTraceNodeSchema = z.object({
  kind: z.string().default(""),
  id: stringWithDefault(),
  code: stringWithDefault(),
  title: stringWithDefault(),
  rev: numberWithDefault(0),
  status: stringWithDefault(""),
  url: stringWithDefault(""),
});

export const SplitTraceEdgeSchema = z.object({
  from: stringWithDefault(),
  to: stringWithDefault(),
  type: stringWithDefault(""),
  primary: boolWithDefault(false),
});

export const SplitTraceProgressSchema = z.object({
  value: stringWithDefault(""),
  updated_at: nullableString,
  sync_status: stringWithDefault(""),
  event_id: nullableString.optional(),
});

export const SplitTraceSchema = z.object({
  nodes: z.array(SplitTraceNodeSchema).default([]),
  edges: z.array(SplitTraceEdgeSchema).default([]),
  progress: SplitTraceProgressSchema.nullable().catch(null).default(null),
  next_cursor: stringWithDefault(""),
});

const mappingRecord = z.preprocess(
  (value) =>
    value && typeof value === "object" && !Array.isArray(value)
      ? value
      : {},
  z.record(z.string(), z.string()),
);

export const SplitPolicyConfigSchema = z.object({
  enabled: boolWithDefault(true),
  agents: z
    .object({
      epic: nullableString,
      story: nullableString,
      issue: nullableString,
    })
    .default({ epic: null, story: null, issue: null }),
  story_to_epic: mappingRecord.default({}),
  epic_to_requirement: mappingRecord.default({}),
});

export const SplitPolicyRecordSchema = z.object({
  rev: numberWithDefault(0),
  config: SplitPolicyConfigSchema.default({
    enabled: true,
    agents: { epic: null, story: null, issue: null },
    story_to_epic: {},
    epic_to_requirement: {},
  }),
});

export const SplitRetryEventSchema = z.object({
  event_id: stringWithDefault(""),
  status: stringWithDefault("queued"),
});

/** Whitelisted scheduler layer events shown inside an in-batch call detail. */
export const SPLIT_CALL_EVENTS = [
  "layer_dispatched",
  "layer_saved",
  "layer_retried",
  "layer_failed",
  "layer_timeout",
  "layer_result_dropped",
] as const;

/** Layer dispositions reported by the external call detail endpoint. */
export const SPLIT_CALL_DISPOSITIONS = [
  "saved",
  "retried",
  "failed",
  "dropped_duplicate",
  "dropped_late",
  "dropped_cancelled",
  "dropped_superseded",
  "dropped_mismatch",
  "dropped_stale",
] as const;

const timestampOrNull = z.preprocess(
  (value) => (typeof value === "string" && value.length > 0 ? value : null),
  z.string().nullable(),
);

export const SplitCallEventSchema = z.object({
  event: stringWithDefault(""),
  result: stringWithDefault(""),
  disposition: stringWithDefault(""),
  reason_code: stringWithDefault(""),
  discard_reason: stringWithDefault(""),
  next_step: stringWithDefault(""),
  node_count: numberWithDefault(0),
  status_class: stringWithDefault(""),
  provider_status: numberWithDefault(0),
  duration_ms: numberWithDefault(0),
  input_tokens: numberWithDefault(0),
  output_tokens: numberWithDefault(0),
  cost_micros: numberWithDefault(0),
  usage_known: boolWithDefault(false),
  input_digest: stringWithDefault(""),
  result_digest: stringWithDefault(""),
  retry_after_ms: numberWithDefault(0),
  occurred_at: timestampOrNull,
});

/**
 * In-batch call detail (GET /split/batches/{b}/calls and /calls/{callRef}).
 * Only identifiers, binding metadata, status/reason codes, usage and timing
 * are exposed; the server never sends provider addresses, credentials,
 * template bodies or generated content.
 */
export const SplitCallDetailSchema = z.object({
  batch_id: stringWithDefault(""),
  step: SplitKindSchema,
  attempt: numberWithDefault(0),
  attempt_id: stringWithDefault(""),
  call_id: stringWithDefault(""),
  executor: SplitExecutorSchema,
  status: stringWithDefault(""),
  error_code: stringWithDefault(""),
  agent_id: stringWithDefault(""),
  run_id: stringWithDefault(""),
  task_id: stringWithDefault(""),
  profile_id: stringWithDefault(""),
  model: stringWithDefault(""),
  template_digest: stringWithDefault(""),
  policy_rev: numberWithDefault(0),
  generation: numberWithDefault(0),
  deadline: timestampOrNull,
  last_event: stringWithDefault(""),
  last_event_at: timestampOrNull,
  disposition: stringWithDefault(""),
  reason_code: stringWithDefault(""),
  rejection_reason: stringWithDefault(""),
  discard_reason: stringWithDefault(""),
  status_class: stringWithDefault(""),
  provider_status: numberWithDefault(0),
  duration_ms: numberWithDefault(0),
  input_tokens: numberWithDefault(0),
  output_tokens: numberWithDefault(0),
  cost_micros: numberWithDefault(0),
  usage_known: boolWithDefault(false),
  input_digest: stringWithDefault(""),
  result_digest: stringWithDefault(""),
  next_step: stringWithDefault(""),
  node_count: numberWithDefault(0),
  retry_after_ms: numberWithDefault(0),
  events: z.array(SplitCallEventSchema).default([]),
});

export const SplitCallListSchema = z.object({
  batch_id: stringWithDefault(""),
  calls: z.array(SplitCallDetailSchema).default([]),
});

export type SplitSource = z.infer<typeof SplitSourceSchema>;
export type SplitProfile = z.infer<typeof SplitProfileSchema>;
export type SplitActor = z.infer<typeof SplitActorSchema>;
export type SplitStep = z.infer<typeof SplitStepSchema>;
export type SplitNodeFields = z.infer<typeof SplitNodeFieldsSchema>;
export type SplitNode = z.infer<typeof SplitNodeSchema>;
export type SplitAttempt = z.infer<typeof SplitAttemptSchema>;
export type SplitViolation = z.infer<typeof SplitViolationSchema>;
export type SplitResultItem = z.infer<typeof SplitResultItemSchema>;
export type SplitBatch = z.infer<typeof SplitBatchSchema>;
export type SplitBlocker = z.infer<typeof SplitBlockerSchema>;
export type SplitOptionsStep = z.infer<typeof SplitOptionsStepSchema>;
export type SplitExistingItem = z.infer<typeof SplitExistingItemSchema>;
export type SplitOptions = z.infer<typeof SplitOptionsSchema>;
export type SplitTraceNode = z.infer<typeof SplitTraceNodeSchema>;
export type SplitTraceEdge = z.infer<typeof SplitTraceEdgeSchema>;
export type SplitTraceProgress = z.infer<typeof SplitTraceProgressSchema>;
export type SplitTrace = z.infer<typeof SplitTraceSchema>;
export type SplitPolicyConfig = z.infer<typeof SplitPolicyConfigSchema>;
export type SplitPolicyRecord = z.infer<typeof SplitPolicyRecordSchema>;
export type SplitRetryEventResult = z.infer<typeof SplitRetryEventSchema>;
export type SplitCallEvent = z.infer<typeof SplitCallEventSchema>;
export type SplitCallDetail = z.infer<typeof SplitCallDetailSchema>;
export type SplitCallList = z.infer<typeof SplitCallListSchema>;
export type SplitProgress = SplitTraceProgress;

/** Request scope carried on split reads (§3.3). */
export interface SplitScopeQuery {
  scope_kind?: string | null;
  tenant_id?: string | null;
  workspace_id?: string | null;
  project_id?: string | null;
  cursor?: string | null;
  limit?: number | null;
}

export interface SplitErrorInfo {
  code: string;
  message: string;
  field?: string;
  traceId?: string;
  retryable: boolean;
  status: number;
  existingId?: string;
}

/** Options passed when a split entry point opens the shared side panel. */
export interface SplitPanelTarget {
  kind: SplitSourceKind;
  id: string;
  title?: string | null;
  code?: string | null;
  projectId?: string | null;
  baselineId?: string | null;
  existingPrimary?: { id: string; title?: string | null; code?: string | null } | null;
}

export interface SplitBatchCreateInput {
  source: SplitSource;
  snapshot_hash: string;
  steps: SplitStep[];
  include_children: boolean;
  existing_primary_id?: string;
  executor?: SplitExecutor;
  generation?: number;
}

/** External generation binding sent to `POST /split/batches/{id}/generate`. */
export interface SplitBindingInput {
  profile_id: string;
  agent_id: string;
  generation: number;
}

export interface SplitTreeInput {
  nodes: SplitNode[];
  steps: SplitStep[];
  include_children: boolean;
  executor?: SplitExecutor;
}

/**
 * Steps wire shape for split writes. Local keeps the original `{kind, agent_id}`
 * shape; external sends the D7.1 binding `{kind, profile_id, agent_id}` or the
 * manual double-empty `{kind}`. Server-owned snapshot fields are never sent.
 */
export function wireSplitStepsForExecutor(
  steps: readonly SplitStep[],
  executor?: SplitExecutor,
): Array<Record<string, unknown>> {
  const external =
    executor === "external" ||
    (executor === undefined && steps.some((step) => step.profile_id !== undefined));
  if (!external) {
    return steps.map((step) => ({ kind: step.kind, agent_id: step.agent_id ?? null }));
  }
  return steps.map((step) => {
    if (!step.agent_id && !step.profile_id) return { kind: step.kind };
    return {
      kind: step.kind,
      profile_id: step.profile_id ?? null,
      agent_id: step.agent_id ?? null,
    };
  });
}

export function emptySplitNodeFields(): SplitNodeFields {
  return {
    title: "",
    description: "",
    criteria: [],
    type: null,
    priority: null,
    owner: null,
    followers: [],
    solution_refs: [],
    custom: {},
    comment: null,
  };
}

export function emptySplitBatch(id = ""): SplitBatch {
  return {
    id,
    rev: 0,
    status: "draft",
    source: { kind: "requirement", id: "", rev: 0 },
    snapshot_hash: "",
    steps: [],
    include_children: false,
    nodes: [],
    attempts: [],
    violations: [],
    tree_hash: "",
    result: null,
  };
}

export function emptySplitOptions(): SplitOptions {
  return {
    allowed: false,
    blockers: [],
    source_rev: 0,
    baseline_id: null,
    snapshot_hash: "",
    steps: [],
    prefill: emptySplitNodeFields(),
    existing: [],
    policy_rev: 0,
  };
}

export function emptySplitTrace(): SplitTrace {
  return {
    nodes: [],
    edges: [],
    progress: null,
    next_cursor: "",
  };
}

export function emptySplitCallDetail(): SplitCallDetail {
  return {
    batch_id: "",
    step: "epic",
    attempt: 0,
    attempt_id: "",
    call_id: "",
    executor: "local",
    status: "",
    error_code: "",
    agent_id: "",
    run_id: "",
    task_id: "",
    profile_id: "",
    model: "",
    template_digest: "",
    policy_rev: 0,
    generation: 0,
    deadline: null,
    last_event: "",
    last_event_at: null,
    disposition: "",
    reason_code: "",
    rejection_reason: "",
    discard_reason: "",
    status_class: "",
    provider_status: 0,
    duration_ms: 0,
    input_tokens: 0,
    output_tokens: 0,
    cost_micros: 0,
    usage_known: false,
    input_digest: "",
    result_digest: "",
    next_step: "",
    node_count: 0,
    retry_after_ms: 0,
    events: [],
  };
}

export function emptySplitCallList(): SplitCallList {
  return { batch_id: "", calls: [] };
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


/**
 * Collab HTTP responses are wrapped in `{data, allowed_actions, trace_id}`.
 * Split clients parse the domain payload, so unwrap the envelope when present
 * while still accepting unwrapped payloads (mocks, legacy responses).
 */
export function unwrapSplitEnvelope(raw: unknown): unknown {
  if (raw && typeof raw === "object" && !Array.isArray(raw)) {
    const obj = raw as Record<string, unknown>;
    if ("data" in obj && ("trace_id" in obj || "allowed_actions" in obj)) {
      return obj.data;
    }
  }
  return raw;
}

export function parseSplitPolicy(
  data: unknown,
  endpoint = "GET /templates/{id}/split-policy",
): SplitPolicyRecord {
  return parseWithFallback(
    unwrapSplitEnvelope(data),
    SplitPolicyRecordSchema,
    { rev: 0, config: defaultSplitPolicyConfig() },
    { endpoint },
  );
}

export function parseSplitRetryEvent(
  data: unknown,
  endpoint = "POST /split/events/{id}/retry",
): SplitRetryEventResult {
  return parseWithFallback(
    unwrapSplitEnvelope(data),
    SplitRetryEventSchema,
    { event_id: "", status: "queued" },
    { endpoint },
  );
}

export function parseSplitBatch(data: unknown, endpoint = "split batch"): SplitBatch {
  return parseWithFallback(unwrapSplitEnvelope(data), SplitBatchSchema, emptySplitBatch(), { endpoint });
}

export function parseSplitOptions(
  data: unknown,
  endpoint = "GET /split/options",
): SplitOptions {
  return parseWithFallback(unwrapSplitEnvelope(data), SplitOptionsSchema, emptySplitOptions(), { endpoint });
}

export function parseSplitTrace(data: unknown, endpoint = "GET /split/trace"): SplitTrace {
  return parseWithFallback(unwrapSplitEnvelope(data), SplitTraceSchema, emptySplitTrace(), { endpoint });
}

export function parseSplitCallList(
  data: unknown,
  endpoint = "GET /split/batches/{b}/calls",
): SplitCallList {
  return parseWithFallback(unwrapSplitEnvelope(data), SplitCallListSchema, emptySplitCallList(), {
    endpoint,
  });
}

export function parseSplitCallDetail(
  data: unknown,
  endpoint = "GET /split/batches/{b}/calls/{callRef}",
): SplitCallDetail {
  return parseWithFallback(unwrapSplitEnvelope(data), SplitCallDetailSchema, emptySplitCallDetail(), {
    endpoint,
  });
}

export function isSplitKind(value: string): value is SplitKind {
  return (SPLIT_KINDS as readonly string[]).includes(value);
}

export function isSplitTerminalStatus(status: string): boolean {
  return status === "review" || status === "failed" || status === "committed";
}

export function isSplitStoryType(value: string | null | undefined): value is SplitStoryType {
  return value === "user_story" || value === "enabler_story";
}
