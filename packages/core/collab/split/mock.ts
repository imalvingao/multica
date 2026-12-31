import { ApiError } from "../../api/errors";
import { splitErrorCode } from "./errors";
import {
  SPLIT_KINDS,
  SPLIT_MAX_DEPTH,
  SPLIT_TRACE_KINDS,
  SPLIT_MAX_NODES,
  SPLIT_SOURCE_KINDS,
  emptySplitBatch,
  emptySplitNodeFields,
  type SplitActor,
  type SplitAttempt,
  type SplitBatch,
  type SplitBatchStatus,
  type SplitBlocker,
  type SplitCallDetail,
  type SplitCallEvent,
  type SplitExistingItem,
  type SplitExecutor,
  type SplitKind,
  type SplitNode,
  type SplitNodeFields,
  type SplitOptions,
  type SplitProfile,
  type SplitSource,
  type SplitSourceKind,
  type SplitStep,
  type SplitTrace,
  type SplitOptionsStep,
  type SplitViolation,
} from "./schema";
import {
  childKindOf,
  hashSplitTree,
  rootKindForSource,
  validateSplitTree,
  type SplitEditableNode,
} from "./tree";

/**
 * In-memory split.v1 contract simulation (ARC-MUL-372 §3.3, §3.5; B0 fixtures).
 *
 * It enforces the rules the split sidebar and query layer rely on:
 * - every write requires a UUID `Idempotency-Key`; the same key + payload
 *   replays the stored response, the same key + different payload fails 409
 *   `KEY_REUSED`; a different key + same tree returns the frozen commit
 *   without creating duplicate objects;
 * - `PUT /tree` requires a quoted `If-Match` rev and only edits `review` /
 *   `failed` batches, recomputing `tree_hash` and `violations`;
 * - `POST /confirm` accepts only `tree_hash` + `snapshot_hash` (never object
 *   fields), rejects invalid trees and snapshots, and can inject a last-link
 *   failure that rolls the whole batch back (no objects, no success receipt);
 * - concurrent confirms with one key share a single in-flight result, and the
 *   audit trail records the confirmer, run ids and result ids.
 */

export const SPLIT_FIXTURE_IDS = {
  tenant: "10000000-0000-4000-8000-000000000001",
  workspace: "11000000-0000-4000-8000-000000000001",
  project: "12000000-0000-4000-8000-000000000001",
  requirement: "20000000-0000-4000-8000-000000000001",
  baseline: "21000000-0000-4000-8000-000000000001",
  agentEpic: "30000000-0000-4000-8000-000000000001",
  agentStory: "30000000-0000-4000-8000-000000000002",
  agentIssue: "30000000-0000-4000-8000-000000000003",
  batch: "40000000-0000-4000-8000-000000000001",
  user: "50000000-0000-4000-8000-000000000001",
  follower: "50000000-0000-4000-8000-000000000002",
  solution1: "60000000-0000-4000-8000-000000000001",
  solution2: "60000000-0000-4000-8000-000000000002",
  run: "70000000-0000-4000-8000-000000000001",
  existingEpic: "81000000-0000-4000-8000-000000000001",
  traceIssue: "90000000-0000-4000-8000-000000000001",
  traceIssueCode: "MUL-101",
  requirementCode: "REQ-1",
} as const;

export const SPLIT_FIXTURE_SNAPSHOT_HASH =
  "3f7c9a2e5b1d4c8a9e6f0b2d4a8c1e7f3b5d9a0c2e4f6b8d1a3c5e7f9b0d2a4c";

export const SPLIT_FIXTURE_STEPS: SplitStep[] = [
  { kind: "epic", agent_id: SPLIT_FIXTURE_IDS.agentEpic },
  { kind: "story", agent_id: SPLIT_FIXTURE_IDS.agentStory },
  { kind: "issue", agent_id: SPLIT_FIXTURE_IDS.agentIssue },
];

export const SPLIT_FIXTURE_MANUAL_STEPS: SplitStep[] = [
  { kind: "epic", agent_id: null },
  { kind: "story", agent_id: null },
  { kind: "issue", agent_id: null },
];

/** D7 external model profiles matching the frozen contract fixture. */
export const SPLIT_FIXTURE_PROFILES: SplitProfile[] = [
  {
    id: "p1",
    label: "Epic drafting",
    model: "model-epic",
    template_version: "2",
    agent_id: SPLIT_FIXTURE_IDS.agentEpic,
  },
  {
    id: "p2",
    label: "Story drafting",
    model: "model-story",
    template_version: "3",
    agent_id: SPLIT_FIXTURE_IDS.agentStory,
  },
  {
    id: "p3",
    label: "Issue drafting",
    model: "model-issue",
    template_version: "2",
    agent_id: SPLIT_FIXTURE_IDS.agentIssue,
  },
];

const FIXTURE_PROFILE_BY_KIND: Record<"epic" | "story" | "issue", SplitProfile> = {
  epic: SPLIT_FIXTURE_PROFILES[0]!,
  story: SPLIT_FIXTURE_PROFILES[1]!,
  issue: SPLIT_FIXTURE_PROFILES[2]!,
};

function externalOptionStep(kind: "epic" | "story" | "issue", profiles: SplitProfile[]): SplitOptionsStep {
  const own = FIXTURE_PROFILE_BY_KIND[kind];
  const available = profiles.some((profile) => profile.id === own.id && profile.agent_id === own.agent_id);
  return {
    kind,
    default_agent_id: available ? own.agent_id : null,
    default_profile_id: available ? own.id : null,
    manual_allowed: true,
    agent_available: available,
    ...(available
      ? {}
      : {
          agent_unavailable_reason: "NO_ELIGIBLE_PROFILE",
          blocker: { code: "NO_ELIGIBLE_PROFILE", field: `steps[${["epic", "story", "issue"].indexOf(kind)}].profiles` },
        }),
    profiles: profiles.map((profile) => ({ ...profile })),
  };
}

export const SPLIT_FIXTURE_EXTERNAL_OPTIONS_STEPS: SplitOptions["steps"] =
  (["epic", "story", "issue"] as const).map((kind) =>
    externalOptionStep(kind, SPLIT_FIXTURE_PROFILES),
  );

export const SPLIT_FIXTURE_EXTERNAL_UNAVAILABLE_OPTIONS_STEPS: SplitOptions["steps"] = [
  externalOptionStep("epic", [FIXTURE_PROFILE_BY_KIND.epic]),
  externalOptionStep("story", [FIXTURE_PROFILE_BY_KIND.story]),
  externalOptionStep("issue", []),
];

export function splitFixtureExternalBindingStep(kind: "epic" | "story" | "issue"): SplitStep {
  const profile = FIXTURE_PROFILE_BY_KIND[kind];
  return {
    kind,
    agent_id: profile.agent_id,
    profile_id: profile.id,
    generation: 3,
    model: profile.model,
    template_digest: `digest-${kind}-${profile.template_version}`,
    policy_rev: 4,
  };
}

/** Snapshot steps matching `batch_response_external.json`. */
export const SPLIT_FIXTURE_EXTERNAL_SNAPSHOT_STEPS: SplitStep[] = [
  splitFixtureExternalBindingStep("epic"),
  splitFixtureExternalBindingStep("story"),
  splitFixtureExternalBindingStep("issue"),
];

export function splitFixtureNodes(): SplitNode[] {
  return [
    {
      local_id: "e1",
      parent_local_id: null,
      kind: "epic",
      reason: "Deliver project filtering",
      fields: {
        title: "Project filtering",
        description: "Let users narrow lists to one project",
        criteria: ["Filtering works on every list view"],
        type: null,
        priority: "high",
        owner: { type: "user", id: SPLIT_FIXTURE_IDS.user },
        followers: [SPLIT_FIXTURE_IDS.follower],
        solution_refs: [SPLIT_FIXTURE_IDS.solution1],
        custom: {},
        comment: null,
      },
    },
    {
      local_id: "s1",
      parent_local_id: "e1",
      kind: "story",
      reason: "Can be accepted independently",
      fields: {
        title: "Filter by project",
        description: "Limit the list to the active project",
        criteria: ["Only records from the active project are returned"],
        type: "user_story",
        priority: "high",
        owner: { type: "user", id: SPLIT_FIXTURE_IDS.user },
        followers: [SPLIT_FIXTURE_IDS.follower],
        solution_refs: [SPLIT_FIXTURE_IDS.solution1, SPLIT_FIXTURE_IDS.solution2],
        custom: {},
        comment: null,
      },
    },
    {
      local_id: "i1",
      parent_local_id: "s1",
      kind: "issue",
      reason: "Primary issue implementing the story",
      fields: {
        title: "Implement project filter",
        description: "Return only records from the active project",
        criteria: ["The active project filter applies on every list view"],
        type: null,
        priority: "high",
        owner: { type: "user", id: SPLIT_FIXTURE_IDS.user },
        followers: [SPLIT_FIXTURE_IDS.follower],
        solution_refs: [SPLIT_FIXTURE_IDS.solution1, SPLIT_FIXTURE_IDS.solution2],
        custom: {},
        comment: null,
      },
    },
  ];
}

export const SPLIT_FIXTURE_PREFILL: SplitNodeFields = {
  title: "Project filtering requirement",
  description: "Let users narrow lists to one project",
  criteria: ["Filtering works on every list view"],
  type: null,
  priority: "high",
  owner: { type: "user", id: SPLIT_FIXTURE_IDS.user },
  followers: [SPLIT_FIXTURE_IDS.follower],
  solution_refs: [],
  custom: {},
  comment: null,
};

export const SPLIT_FIXTURE_TRACE: SplitTrace = {
  nodes: [
    {
      kind: "issue",
      id: SPLIT_FIXTURE_IDS.traceIssue,
      code: SPLIT_FIXTURE_IDS.traceIssueCode,
      title: "Filter by project",
      rev: 2,
      status: "in_progress",
      url: "/issues/MUL-101",
    },
    {
      kind: "requirement",
      id: SPLIT_FIXTURE_IDS.requirement,
      code: SPLIT_FIXTURE_IDS.requirementCode,
      title: "Project filtering requirement",
      rev: 5,
      status: "in_development",
      url: `/collab/requirements/${SPLIT_FIXTURE_IDS.requirement}`,
    },
  ],
  edges: [
    {
      from: `issue/${SPLIT_FIXTURE_IDS.traceIssue}`,
      to: `story/${SPLIT_FIXTURE_IDS.existingEpic}`,
      type: "work_link",
      primary: true,
    },
  ],
  progress: { value: "in_progress", updated_at: "2026-12-31T09:00:00Z", sync_status: "success" },
  next_cursor: "",
};

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const QUOTED_REV_RE = /^"(\d+)"$/;

const CODE_PREFIX: Record<SplitKind, string> = {
  epic: "EP",
  story: "ST",
  issue: "IS",
  sub_issue: "SUB",
};

const NODE_KEYS = new Set([
  "local_id",
  "parent_local_id",
  "kind",
  "reason",
  "fields",
]);
const FIELD_KEYS = new Set([
  "title",
  "description",
  "criteria",
  "type",
  "priority",
  "owner",
  "followers",
  "solution_refs",
  "custom",
  "comment",
]);
const CREATE_KEYS = new Set([
  "source",
  "snapshot_hash",
  "steps",
  "include_children",
  "existing_primary_id",
  "executor",
  "generation",
]);
const TREE_KEYS = new Set(["nodes", "steps", "include_children"]);
const CONFIRM_KEYS = new Set(["tree_hash", "snapshot_hash"]);

export interface SplitMockOptions {
  allowed?: boolean;
  blockers?: SplitBlocker[];
  sourceRev?: number;
  baselineId?: string | null;
  snapshotHash?: string;
  steps?: SplitOptions["steps"];
  executor?: SplitExecutor;
  generation?: number;
  llmUnavailable?: boolean;
  /** Simulates workspace policy denying every external profile binding (403). */
  bindingDenied?: boolean;
  /** Simulates the call detail read failing (500). */
  callsUnavailable?: boolean;
  prefill?: SplitNodeFields;
  existing?: SplitExistingItem[];
  policyRev?: number;
  principalId?: string;
  trace?: SplitTrace;
  autoCompleteGenerate?: boolean;
  confirmLatencyMs?: number;
  /** Overrides the server-computed tree hash (lets tests model a real server hash). */
  treeHash?: (nodes: SplitEditableNode[], steps: SplitStep[], includeChildren: boolean) => string;
}

export interface MockSplitRequest {
  method: string;
  path: string;
  idempotencyKey?: string;
  ifMatch?: string;
  body?: unknown;
  status: number;
  code?: string;
}

export interface MockSplitAuditEntry {
  id: string;
  at: string;
  actor: string;
  action: "confirm";
  outcome: "committed" | "rolled_back";
  batch_id: string;
  idempotency_key?: string;
  tree_hash: string;
  snapshot_hash: string;
  run_ids: string[];
  result_ids: string[];
}

export interface MockSplitCreatedObject {
  id: string;
  kind: SplitKind;
  code: string;
  title: string;
  parent_id: string | null;
  batch_id: string;
}

export interface SeedSplitBatchInput extends Partial<Omit<SplitBatch, "id">> {
  id?: string;
  existing_primary_id?: string | null;
}

export interface MockSplitExternalCall {
  batchId: string;
  step: SplitKind;
  profileId: string;
  agentId: string;
  generation: number;
}

export interface MockSplitServer {
  client: { request(path: string, init?: RequestInit): Promise<unknown> };
  requests: MockSplitRequest[];
  audit: MockSplitAuditEntry[];
  externalCalls(): MockSplitExternalCall[];
  externalCallCount(): number;
  setLlmUnavailable(value: boolean): void;
  getOptions(): SplitOptions;
  setOptions(patch: Partial<SplitOptions>): void;
  getBatch(id: string): SplitBatch | null;
  seedBatch(input?: SeedSplitBatchInput): SplitBatch;
  /** Seeds explicit call detail rows for one batch (simulates C-S3 responses). */
  seedCallDetails(batchId: string, calls: SplitCallDetail[]): void;
  setCallsUnavailable(value: boolean): void;
  createdObjects(): MockSplitCreatedObject[];
  completeGeneration(id: string, nodes?: SplitNode[]): SplitBatch;
  /**
   * Complete the current running layer, merging generated nodes without
   * overwriting existing (manual or edited) nodes. Starts the next agent
   * layer when one remains; otherwise moves the batch to review.
   */
  completeGenerationLayer(id: string, nodes?: SplitNode[]): SplitBatch;
  failGeneration(id: string, errorCode?: string): SplitBatch;
  setOffline(value: boolean): void;
  setFailNextConfirmLastLink(count?: number): void;
  setConfirmLatency(ms: number): void;
  setAutoCompleteGenerate(value: boolean): void;
  setTrace(trace: SplitTrace): void;
}

function cloneJson<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function stableStringify(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(stableStringify).join(",")}]`;
  if (value && typeof value === "object") {
    const obj = value as Record<string, unknown>;
    return `{${Object.keys(obj)
      .sort()
      .map((key) => `${JSON.stringify(key)}:${stableStringify(obj[key])}`)
      .join(",")}}`;
  }
  return JSON.stringify(value) ?? "null";
}

function headerValue(headers: HeadersInit | undefined, name: string): string | undefined {
  if (!headers) return undefined;
  if (typeof Headers !== "undefined" && headers instanceof Headers) {
    return headers.get(name) ?? undefined;
  }
  if (Array.isArray(headers)) {
    const found = headers.find(([key]) => key.toLowerCase() === name.toLowerCase());
    return found?.[1];
  }
  const record = headers as Record<string, string>;
  const key = Object.keys(record).find((item) => item.toLowerCase() === name.toLowerCase());
  return key ? record[key] : undefined;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function fail(
  status: number,
  code: string,
  message: string,
  trace: string,
  field?: string,
  extra?: Record<string, unknown>,
): never {
  const body: Record<string, unknown> = {
    code,
    message,
    trace_id: trace,
    retryable: code === "RATE_LIMITED" || code === "PORT_UNAVAILABLE",
    ...(extra ?? {}),
  };
  if (field) body.field = field;
  throw new ApiError(message, status, code, body);
}

function buildDefaultOptions(config: SplitMockOptions): SplitOptions {
  const external = config.executor === "external";
  return {
    allowed: config.allowed ?? true,
    blockers: config.blockers ?? [],
    source_rev: config.sourceRev ?? 5,
    baseline_id: config.baselineId === undefined ? SPLIT_FIXTURE_IDS.baseline : config.baselineId,
    snapshot_hash: config.snapshotHash ?? SPLIT_FIXTURE_SNAPSHOT_HASH,
    ...(external
      ? { executor: "external" as const, generation: config.generation ?? 3 }
      : {}),
    steps:
      config.steps ??
      (external
        ? SPLIT_FIXTURE_EXTERNAL_OPTIONS_STEPS.map((step) => ({ ...step }))
        : SPLIT_FIXTURE_STEPS.map((step) => ({
            kind: step.kind,
            default_agent_id: step.agent_id,
            manual_allowed: true,
          }))),
    prefill: { ...emptySplitNodeFields(), ...(config.prefill ?? SPLIT_FIXTURE_PREFILL) },
    existing: config.existing ?? [
      {
        kind: "epic",
        id: SPLIT_FIXTURE_IDS.existingEpic,
        title: "Existing project filtering epic",
        code: null,
        status: null,
        source: null,
      },
    ],
    policy_rev: config.policyRev ?? (external ? 4 : 1),
  };
}

function parseWireFields(raw: unknown, trace: string, fieldPrefix: string): SplitNodeFields {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    fail(400, "INVALID_FIELD", "fields must be an object", trace, `${fieldPrefix}.fields`);
  }
  const obj = raw as Record<string, unknown>;
  for (const key of Object.keys(obj)) {
    if (!FIELD_KEYS.has(key)) {
      fail(400, "INVALID_FIELD", `unknown field ${key}`, trace, `${fieldPrefix}.fields.${key}`);
    }
  }
  const asString = (value: unknown, fallback: string, field: string): string => {
    if (value === undefined || value === null) return fallback;
    if (typeof value !== "string") {
      fail(400, "INVALID_FIELD", `${field} must be a string`, trace, field);
    }
    return value;
  };
  const asNullableString = (value: unknown, field: string): string | null => {
    if (value === undefined || value === null) return null;
    if (typeof value !== "string") {
      fail(400, "INVALID_FIELD", `${field} must be a string or null`, trace, field);
    }
    return value;
  };
  const asStringArray = (value: unknown, field: string): string[] => {
    if (value === undefined || value === null) return [];
    if (!Array.isArray(value) || value.some((item) => typeof item !== "string")) {
      fail(400, "INVALID_FIELD", `${field} must be an array of strings`, trace, field);
    }
    return [...(value as string[])];
  };

  let owner: SplitActor | null = null;
  if (obj.owner !== undefined && obj.owner !== null) {
    if (typeof obj.owner !== "object" || Array.isArray(obj.owner)) {
      fail(400, "INVALID_FIELD", "owner must be an object or null", trace, `${fieldPrefix}.owner`);
    }
    const rawOwner = obj.owner as Record<string, unknown>;
    if (rawOwner.type !== "user" && rawOwner.type !== "agent") {
      fail(400, "INVALID_FIELD", "owner.type must be user or agent", trace, `${fieldPrefix}.owner.type`);
    }
    if (typeof rawOwner.id !== "string") {
      fail(400, "INVALID_FIELD", "owner.id must be a string", trace, `${fieldPrefix}.owner.id`);
    }
    owner = { type: rawOwner.type, id: rawOwner.id };
  }

  let custom: Record<string, unknown> = {};
  if (obj.custom !== undefined && obj.custom !== null) {
    if (typeof obj.custom !== "object" || Array.isArray(obj.custom)) {
      fail(400, "INVALID_FIELD", "custom must be an object", trace, `${fieldPrefix}.custom`);
    }
    custom = { ...(obj.custom as Record<string, unknown>) };
  }

  return {
    title: asString(obj.title, "", `${fieldPrefix}.title`),
    description: asString(obj.description, "", `${fieldPrefix}.description`),
    criteria: asStringArray(obj.criteria, `${fieldPrefix}.criteria`),
    type: asNullableString(obj.type, `${fieldPrefix}.type`),
    priority: asNullableString(obj.priority, `${fieldPrefix}.priority`),
    owner,
    followers: asStringArray(obj.followers, `${fieldPrefix}.followers`),
    solution_refs: asStringArray(obj.solution_refs, `${fieldPrefix}.solution_refs`),
    custom,
    comment: asNullableString(obj.comment, `${fieldPrefix}.comment`),
  };
}

function parseWireNode(raw: unknown, index: number, trace: string): SplitEditableNode {
  const prefix = `nodes[${index}]`;
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    fail(400, "INVALID_FIELD", "node must be an object", trace, prefix);
  }
  const obj = raw as Record<string, unknown>;
  for (const key of Object.keys(obj)) {
    if (!NODE_KEYS.has(key)) {
      fail(400, "INVALID_FIELD", `unknown node field ${key}`, trace, `${prefix}.${key}`);
    }
  }
  if (typeof obj.local_id !== "string" || obj.local_id.length === 0) {
    fail(400, "INVALID_FIELD", "local_id is required", trace, `${prefix}.local_id`);
  }
  const parent = obj.parent_local_id;
  if (parent !== null && parent !== undefined && typeof parent !== "string") {
    fail(400, "INVALID_FIELD", "parent_local_id must be a string or null", trace, `${prefix}.parent_local_id`);
  }
  if (typeof obj.kind !== "string" || !(SPLIT_KINDS as readonly string[]).includes(obj.kind)) {
    fail(400, "INVALID_FIELD", "kind is invalid", trace, `${prefix}.kind`);
  }
  const reason = obj.reason === undefined || obj.reason === null ? "" : obj.reason;
  if (typeof reason !== "string") {
    fail(400, "INVALID_FIELD", "reason must be a string", trace, `${prefix}.reason`);
  }
  return {
    local_id: obj.local_id,
    parent_local_id: parent === undefined ? null : (parent as string | null),
    kind: obj.kind as SplitKind,
    reason,
    fields: parseWireFields(obj.fields, trace, prefix),
  };
}

function parseWireNodes(raw: unknown, trace: string): SplitEditableNode[] {
  if (!Array.isArray(raw)) fail(400, "INVALID_FIELD", "nodes must be an array", trace, "nodes");
  if (raw.length > SPLIT_MAX_NODES) {
    fail(422, "INVALID_TREE", "tree exceeds the node limit", trace, "nodes", {
      violations: [{ local_id: "", field: "nodes", code: "MAX_NODES" }],
    });
  }
  return raw.map((item, index) => parseWireNode(item, index, trace));
}

const STEP_SNAPSHOT_KEYS = new Set([
  "generation",
  "model",
  "template_digest",
  "policy_rev",
]);

function parseWireSteps(raw: unknown, trace: string, external = false): SplitStep[] {
  if (!Array.isArray(raw)) fail(400, "INVALID_FIELD", "steps must be an array", trace, "steps");
  return raw.map((item, index) => {
    if (!item || typeof item !== "object" || Array.isArray(item)) {
      fail(400, "INVALID_FIELD", "step must be an object", trace, `steps[${index}]`);
    }
    const obj = item as Record<string, unknown>;
    for (const key of Object.keys(obj)) {
      if (STEP_SNAPSHOT_KEYS.has(key)) {
        fail(
          400,
          "INVALID_FIELD",
          "binding snapshot fields are server-owned",
          trace,
          `steps[${index}].profile_id`,
        );
      }
      if (key !== "kind" && key !== "agent_id" && !(external && key === "profile_id")) {
        fail(400, "INVALID_FIELD", `unknown step field ${key}`, trace, `steps[${index}].${key}`);
      }
    }
    if (typeof obj.kind !== "string" || !(SPLIT_KINDS as readonly string[]).includes(obj.kind)) {
      fail(400, "INVALID_FIELD", "step kind is invalid", trace, `steps[${index}].kind`);
    }
    const agentId = obj.agent_id;
    if (agentId !== null && agentId !== undefined && (typeof agentId !== "string" || !agentId.trim())) {
      fail(400, "INVALID_FIELD", "step agent_id must be a string or null", trace, `steps[${index}].agent_id`);
    }
    if (!external) {
      return { kind: obj.kind as SplitKind, agent_id: typeof agentId === "string" ? agentId : null };
    }
    const profileRaw = obj.profile_id;
    if (profileRaw !== null && profileRaw !== undefined && (typeof profileRaw !== "string" || !profileRaw.trim())) {
      fail(400, "INVALID_FIELD", "step profile_id must be a string or null", trace, `steps[${index}].profile_id`);
    }
    return {
      kind: obj.kind as SplitKind,
      agent_id: typeof agentId === "string" ? agentId : null,
      ...(typeof profileRaw === "string" && profileRaw.trim() ? { profile_id: profileRaw } : {}),
    };
  });
}

function stepIsManual(step: Pick<SplitStep, "agent_id" | "profile_id">): boolean {
  return !step.agent_id && !step.profile_id;
}

function validateStepChain(
  steps: SplitStep[],
  sourceKind: SplitSourceKind,
  includeChildren: boolean,
  existingPrimaryId: string | undefined,
  trace: string,
  external = false,
): void {
  if (steps.length === 0) {
    fail(400, "INVALID_FIELD", "steps must not be empty", trace, "steps");
  }
  if (external && steps.some((step) => step.kind === "sub_issue")) {
    fail(400, "INVALID_FIELD", "sub_issue layers are not extended to external executor", trace, "steps");
  }
  if (sourceKind === "story" && steps.length === 1 && steps[0]?.kind === "sub_issue") {
    if (!existingPrimaryId) {
      fail(400, "INVALID_FIELD", "existing_primary_id is required for a sub_issue step", trace, "existing_primary_id");
    }
    if (!includeChildren) {
      fail(400, "INVALID_FIELD", "include_children must be true for sub_issue steps", trace, "include_children");
    }
    return;
  }
  let expected: SplitKind | null = rootKindForSource(sourceKind, existingPrimaryId);
  for (const step of steps) {
    if (expected === null || step.kind !== expected) {
      fail(400, "INVALID_FIELD", "steps must follow contiguous layers from the source", trace, "steps");
    }
    if (external && step.kind === "sub_issue") {
      fail(400, "INVALID_FIELD", "sub_issue layers are not extended to external executor", trace, "steps");
    }
    expected = childKindOf(step.kind);
  }
  if (steps.some((step) => step.kind === "sub_issue") && !includeChildren) {
    fail(400, "INVALID_FIELD", "include_children must be true for sub_issue steps", trace, "include_children");
  }
  // A manual layer (agent_id and profile_id both empty) pauses generation:
  // later layers must be manual too, otherwise an agent would run below it.
  let paused = false;
  for (const step of steps) {
    if (stepIsManual(step)) {
      paused = true;
    } else if (paused) {
      fail(400, "INVALID_FIELD", "steps after a manual layer must be manual", trace, "steps");
    }
  }
}

function violationsOf(
  nodes: SplitEditableNode[],
  steps: SplitStep[],
  includeChildren: boolean,
  sourceKind: SplitSourceKind,
  requireNonEmpty: boolean,
  existingPrimaryId?: string | null,
): SplitViolation[] {
  return validateSplitTree({
    nodes,
    steps,
    includeChildren,
    sourceKind,
    existingPrimaryId,
    requireNonEmpty,
  }).map((issue) => ({ local_id: issue.local_id, field: issue.field, code: issue.code }));
}

export function createSplitMockServer(config: SplitMockOptions = {}): MockSplitServer {
  const computeTreeHash =
    config.treeHash ??
    ((nodes: SplitEditableNode[], steps: SplitStep[], includeChildren: boolean) =>
      `server-${hashSplitTree(nodes, steps, includeChildren)}`);
  const batches = new Map<string, SplitBatch>();
  const meta = new Map<string, { existingPrimaryId: string | null }>();
  const receipts = new Map<string, { requestHash: string; response: unknown }>();
  const committed = new Map<
    string,
    { tree_hash: string; snapshot_hash: string; response: SplitBatch }
  >();
  const created = new Map<string, MockSplitCreatedObject>();
  const audit: MockSplitAuditEntry[] = [];
  const requests: MockSplitRequest[] = [];
  const confirmInFlight = new Map<string, Promise<unknown>>();

  let options = buildDefaultOptions(config);
  let llmUnavailable = config.llmUnavailable ?? false;
  let callsUnavailable = config.callsUnavailable ?? false;
  const seededCallDetails = new Map<string, SplitCallDetail[]>();
  const externalCallsLog: MockSplitExternalCall[] = [];
  const external = () => options.executor === "external";

  function optionsFor(
    kind: string,
    existingPrimaryId: string | null,
  ): SplitOptions {
    if (kind === "requirement") return options;
    const append = kind === "story" && !!existingPrimaryId;
    const externalSteps: SplitOptionsStep[] =
      kind === "epic"
        ? [
            externalOptionStep("story", SPLIT_FIXTURE_PROFILES),
            externalOptionStep("issue", SPLIT_FIXTURE_PROFILES),
          ]
        : [{ ...externalOptionStep("issue", SPLIT_FIXTURE_PROFILES) }];
    const fallbackSteps: SplitOptionsStep[] =
      external() && !append
        ? externalSteps
        : kind === "epic"
          ? [
              { kind: "story", default_agent_id: SPLIT_FIXTURE_IDS.agentStory, manual_allowed: true },
              { kind: "issue", default_agent_id: SPLIT_FIXTURE_IDS.agentIssue, manual_allowed: true },
            ]
          : append
            ? [{ kind: "sub_issue", default_agent_id: null, manual_allowed: true }]
            : [{ kind: "issue", default_agent_id: SPLIT_FIXTURE_IDS.agentIssue, manual_allowed: true }];
    return {
      ...options,
      steps: config.steps ?? fallbackSteps,
      existing: append && existingPrimaryId
        ? [{ kind: "issue", id: existingPrimaryId, title: "Existing primary issue" }]
        : [],
    };
  }
  let offline = false;
  let failLastLink = 0;
  let confirmLatencyMs = config.confirmLatencyMs ?? 0;
  let autoCompleteGenerate = config.autoCompleteGenerate ?? false;
  let trace = config.trace ?? SPLIT_FIXTURE_TRACE;
  const principalId = config.principalId ?? SPLIT_FIXTURE_IDS.user;

  let traceCounter = 0;
  let batchCounter = 0;
  let generationCounter = 0;
  let auditCounter = 0;
  let resultCounter = 0;
  const codeCounters: Record<SplitKind, number> = {
    epic: 0,
    story: 0,
    issue: 0,
    sub_issue: 0,
  };

  const nextTrace = () => `trace-split-${String((traceCounter += 1)).padStart(4, "0")}`;
  const nextBatchId = () => {
    batchCounter += 1;
    if (batchCounter === 1 && !batches.has(SPLIT_FIXTURE_IDS.batch)) {
      return SPLIT_FIXTURE_IDS.batch;
    }
    let id = `40000000-0000-4000-8000-${String(batchCounter).padStart(12, "0")}`;
    while (batches.has(id)) {
      batchCounter += 1;
      id = `40000000-0000-4000-8000-${String(batchCounter).padStart(12, "0")}`;
    }
    return id;
  };
  const nextRunId = () => {
    generationCounter += 1;
    return `70000000-0000-4000-8000-${String(generationCounter).padStart(12, "0")}`;
  };
  let callCounter = 0;
  const nextCallId = () => {
    callCounter += 1;
    return `c0000000-0000-4000-8000-${String(callCounter).padStart(12, "0")}`;
  };

  function externalProfile(stepKind: SplitKind, profileId: string): SplitProfile | null {
    const optionStep = options.steps.find((step) => step.kind === stepKind);
    return optionStep?.profiles?.find((profile) => profile.id === profileId) ?? null;
  }

  function externalSnapshotFromProfile(
    kind: SplitKind,
    profileId: string,
    agentId: string,
    generation: number,
    traceId: string,
    field: string,
  ): SplitStep {
    if (config.bindingDenied) {
      fail(403, "FORBIDDEN", "external binding is not allowed", traceId, field);
    }
    const profile = externalProfile(kind, profileId);
    if (!profile || profile.agent_id !== agentId) {
      fail(409, "REV_CONFLICT", "selected profile binding is not allowed for this layer", traceId, field);
    }
    return {
      kind,
      agent_id: profile.agent_id,
      profile_id: profile.id,
      generation,
      model: profile.model,
      template_digest: `digest-${kind}-${profile.template_version}`,
      policy_rev: options.policy_rev ?? 0,
    };
  }

  function resolveCreateExternalSteps(steps: SplitStep[], traceId: string): SplitStep[] {
    return steps.map((step, index) => {
      const field = `steps[${index}]`;
      if (stepIsManual(step)) return { kind: step.kind, agent_id: null };
      if (step.agent_id && !step.profile_id) {
        fail(
          409,
          "REV_CONFLICT",
          "refresh split options; external executor requires profile_id and agent_id bindings",
          traceId,
          `${field}.profile_id`,
        );
      }
      if (!step.profile_id || !step.agent_id) {
        fail(
          409,
          "REV_CONFLICT",
          "refresh split options; external executor requires profile_id and agent_id bindings",
          traceId,
          `${field}.profile_id`,
        );
      }
      return externalSnapshotFromProfile(
        step.kind,
        step.profile_id,
        step.agent_id,
        options.generation ?? 0,
        traceId,
        `${field}.profile_id`,
      );
    });
  }

  function mergeExternalTreeSteps(
    batch: SplitBatch,
    requested: SplitStep[],
    traceId: string,
  ): SplitStep[] {
    return requested.map((step, index) => {
      const field = `steps[${index}]`;
      const existing = batch.steps.find((item) => item.kind === step.kind);
      if (!existing || !existing.profile_id) {
        if (step.profile_id || step.agent_id) {
          fail(
            409,
            "REV_CONFLICT",
            "external binding changes require the generate endpoint",
            traceId,
            `${field}.profile_id`,
          );
        }
        return { kind: step.kind, agent_id: null };
      }
      if (step.profile_id && step.profile_id !== existing.profile_id) {
        fail(
          409,
          "REV_CONFLICT",
          "external binding changes require the generate endpoint",
          traceId,
          `${field}.profile_id`,
        );
      }
      if (step.agent_id && existing.agent_id && step.agent_id !== existing.agent_id) {
        fail(
          409,
          "REV_CONFLICT",
          "external binding changes require the generate endpoint",
          traceId,
          `${field}.agent_id`,
        );
      }
      if (stepIsManual(step) || !step.profile_id) {
        if (stepIsManual(step)) return { kind: step.kind, agent_id: null };
      }
      if (stepIsManual(step)) return { kind: step.kind, agent_id: null };
      return {
        kind: existing.kind,
        agent_id: existing.agent_id,
        profile_id: existing.profile_id,
        generation: existing.generation ?? 0,
        model: existing.model ?? "",
        template_digest: existing.template_digest ?? "",
        policy_rev: existing.policy_rev ?? 0,
      };
    });
  }

  function recordExternalCall(batch: SplitBatch, step: SplitStep): void {
    externalCallsLog.push({
      batchId: batch.id,
      step: step.kind,
      profileId: step.profile_id ?? "",
      agentId: step.agent_id ?? "",
      generation: step.generation ?? 0,
    });
  }

  function splitStepManual(step: Pick<SplitStep, "agent_id" | "profile_id">): boolean {
    return stepIsManual(step);
  }

  function requireWriteKey(headers: HeadersInit | undefined, traceId: string): string {
    const key = headerValue(headers, "Idempotency-Key");
    if (!key) fail(400, "INVALID_FIELD", "Idempotency-Key is required", traceId, "Idempotency-Key");
    if (!UUID_RE.test(key)) {
      fail(400, "INVALID_FIELD", "Idempotency-Key must be a UUID", traceId, "Idempotency-Key");
    }
    return key;
  }

  function requireIfMatchRev(headers: HeadersInit | undefined, traceId: string): number {
    const raw = headerValue(headers, "If-Match");
    if (!raw) fail(400, "INVALID_FIELD", "If-Match is required", traceId, "If-Match");
    const match = QUOTED_REV_RE.exec(raw.trim());
    if (!match) {
      fail(400, "INVALID_FIELD", "If-Match must be a quoted revision", traceId, "If-Match");
    }
    return Number(match[1]);
  }

  function checkReceipt(
    operation: string,
    key: string,
    requestHash: string,
    traceId: string,
  ): unknown | null {
    const existing = receipts.get(`${principalId}:${operation}:${key}`);
    if (!existing) return null;
    if (existing.requestHash !== requestHash) {
      fail(409, "KEY_REUSED", "Idempotency-Key was already used with a different payload", traceId);
    }
    return cloneJson(existing.response);
  }

  function storeReceipt(operation: string, key: string, requestHash: string, response: unknown): void {
    receipts.set(`${principalId}:${operation}:${key}`, {
      requestHash,
      response: cloneJson(response),
    });
  }

  function addAudit(entry: Omit<MockSplitAuditEntry, "id" | "at" | "actor">): void {
    auditCounter += 1;
    audit.push({
      id: `audit-${auditCounter}`,
      at: new Date(Date.UTC(2026, 11, 31, 9, 0, auditCounter)).toISOString(),
      actor: principalId,
      ...entry,
    });
  }

  function seedBatch(input: SeedSplitBatchInput = {}): SplitBatch {
    const id = input.id ?? nextBatchId();
    const steps = input.steps ?? SPLIT_FIXTURE_MANUAL_STEPS;
    const nodes = input.nodes ?? [];
    const includeChildren = input.include_children ?? false;
    const source: SplitSource = input.source ?? {
      kind: "requirement",
      id: SPLIT_FIXTURE_IDS.requirement,
      rev: options.source_rev,
    };
    const base: SplitBatch = {
      ...emptySplitBatch(id),
      rev: input.rev ?? 1,
      status: input.status ?? "review",
      source,
      snapshot_hash: input.snapshot_hash ?? options.snapshot_hash,
      ...(input.executor ? { executor: input.executor } : {}),
      ...(input.generation !== undefined ? { generation: input.generation } : {}),
      steps,
      include_children: includeChildren,
      nodes,
      attempts: input.attempts ?? [],
      violations:
        input.violations ??
          violationsOf(
            nodes,
            steps,
            includeChildren,
            source.kind,
            false,
            input.existing_primary_id ?? null,
          ),
      tree_hash: "",
      result: input.result ?? null,
    };
    base.tree_hash = input.tree_hash ?? computeTreeHash(nodes, steps, includeChildren);
    batches.set(id, cloneJson(base));
    meta.set(id, { existingPrimaryId: input.existing_primary_id ?? null });
    return cloneJson(base);
  }

  function getBatchInternal(id: string, traceId: string): SplitBatch {
    const batch = batches.get(id);
    if (!batch) fail(404, "NOT_FOUND", "Batch not found", traceId);
    return batch;
  }

  function mockAttemptId(step: SplitKind, attempt: number): string {
    const stepNo = step === "epic" ? 1 : step === "story" ? 2 : step === "issue" ? 3 : 4;
    return `d0000000-0000-4000-8000-00000${stepNo}${String(attempt).padStart(6, "0")}`;
  }

  function mockCallEvent(
    event: string,
    result: string,
    extra: Partial<SplitCallEvent> = {},
  ): SplitCallEvent {
    return {
      event,
      result,
      disposition: "",
      reason_code: "",
      discard_reason: "",
      next_step: "",
      node_count: 0,
      status_class: "",
      provider_status: 0,
      duration_ms: 0,
      input_tokens: 0,
      output_tokens: 0,
      cost_micros: 0,
      usage_known: false,
      input_digest: "",
      result_digest: "",
      retry_after_ms: 0,
      occurred_at: "2026-12-31T08:00:00Z",
      ...extra,
    };
  }

  function defaultCallDetail(batch: SplitBatch, attempt: SplitAttempt): SplitCallDetail {
    const step = batch.steps.find((item) => item.kind === attempt.step);
    const errorCode = attempt.error_code ?? "";
    let lastEvent = "";
    let disposition = "";
    let reasonCode = errorCode;
    let rejectionReason = "";
    let discardReason = "";
    const events: SplitCallEvent[] = [];
    if (attempt.status === "running") {
      lastEvent = "layer_dispatched";
      events.push(mockCallEvent("layer_dispatched", "success"));
    } else if (attempt.status === "succeeded") {
      lastEvent = "layer_saved";
      disposition = "saved";
      events.push(
        mockCallEvent("layer_dispatched", "success"),
        mockCallEvent("layer_saved", "success", { disposition: "saved" }),
      );
    } else if (attempt.status === "failed" && errorCode === "CANCELLED") {
      lastEvent = "layer_result_dropped";
      disposition = "dropped_cancelled";
      reasonCode = "ATTEMPT_CANCELLED";
      rejectionReason = "ATTEMPT_CANCELLED";
      discardReason = "dropped_cancelled";
      events.push(
        mockCallEvent("layer_result_dropped", "denied", {
          disposition,
          reason_code: reasonCode,
          discard_reason: discardReason,
        }),
      );
    } else if (attempt.status === "failed") {
      lastEvent = errorCode === "AGENT_TIMEOUT" ? "layer_timeout" : "layer_failed";
      disposition = "failed";
      rejectionReason = errorCode;
      events.push(
        mockCallEvent("layer_dispatched", "success"),
        mockCallEvent(lastEvent, "failed", {
          disposition,
          reason_code: errorCode,
        }),
      );
    } else if (attempt.status === "cancelled") {
      lastEvent = "layer_result_dropped";
      disposition = "dropped_cancelled";
      reasonCode = "ATTEMPT_CANCELLED";
      rejectionReason = "ATTEMPT_CANCELLED";
      discardReason = "dropped_cancelled";
      events.push(
        mockCallEvent("layer_result_dropped", "denied", {
          disposition,
          reason_code: reasonCode,
          discard_reason: discardReason,
        }),
      );
    } else if (attempt.status === "superseded") {
      lastEvent = "layer_result_dropped";
      disposition = "dropped_superseded";
      reasonCode = "ATTEMPT_SUPERSEDED";
      rejectionReason = "ATTEMPT_SUPERSEDED";
      discardReason = "dropped_superseded";
      events.push(
        mockCallEvent("layer_result_dropped", "denied", {
          disposition,
          reason_code: reasonCode,
          discard_reason: discardReason,
        }),
      );
    }
    const executor: SplitExecutor = batch.executor ?? (step?.profile_id ? "external" : "local");
    return {
      batch_id: batch.id,
      step: attempt.step,
      attempt: attempt.attempt,
      attempt_id: mockAttemptId(attempt.step, attempt.attempt),
      call_id: attempt.call_id ?? "",
      executor,
      status: attempt.status,
      error_code: errorCode,
      agent_id: step?.agent_id ?? "",
      run_id: attempt.run_id ?? "",
      task_id: "",
      profile_id: step?.profile_id ?? "",
      model: step?.model ?? "",
      template_digest: step?.template_digest ?? "",
      policy_rev: step?.policy_rev ?? 0,
      generation: step?.generation ?? batch.generation ?? 0,
      deadline: null,
      last_event: lastEvent,
      last_event_at: null,
      disposition,
      reason_code: reasonCode,
      rejection_reason: rejectionReason,
      discard_reason: discardReason,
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
      events,
    };
  }

  function callDetailsForBatch(batch: SplitBatch): SplitCallDetail[] {
    const seeded = seededCallDetails.get(batch.id);
    if (seeded) return cloneJson(seeded);
    return batch.attempts.map((attempt) => defaultCallDetail(batch, attempt));
  }

  function saveBatch(id: string, batch: SplitBatch): SplitBatch {
    batches.set(id, cloneJson(batch));
    return cloneJson(batch);
  }

  function handleCreate(body: unknown, headers: HeadersInit | undefined, traceId: string): SplitBatch {
    const key = requireWriteKey(headers, traceId);
    const requestHash = stableStringify({ body });
    const replay = checkReceipt("create", key, requestHash, traceId);
    if (replay !== null) return replay as SplitBatch;

    if (!body || typeof body !== "object" || Array.isArray(body)) {
      fail(400, "INVALID_FIELD", "request body must be an object", traceId);
    }
    const obj = body as Record<string, unknown>;
    for (const field of Object.keys(obj)) {
      if (!CREATE_KEYS.has(field)) {
        fail(400, "INVALID_FIELD", `unknown field ${field}`, traceId, field);
      }
    }
    const rawSource = obj.source;
    if (!rawSource || typeof rawSource !== "object" || Array.isArray(rawSource)) {
      fail(400, "INVALID_FIELD", "source is required", traceId, "source");
    }
    const sourceObj = rawSource as Record<string, unknown>;
    if (typeof sourceObj.kind !== "string" || !(SPLIT_SOURCE_KINDS as readonly string[]).includes(sourceObj.kind)) {
      fail(400, "INVALID_FIELD", "source.kind is invalid", traceId, "source.kind");
    }
    if (typeof sourceObj.id !== "string" || !sourceObj.id.trim()) {
      fail(400, "INVALID_FIELD", "source.id is required", traceId, "source.id");
    }
    if (typeof sourceObj.rev !== "number" || !Number.isInteger(sourceObj.rev) || sourceObj.rev < 0) {
      fail(400, "INVALID_FIELD", "source.rev must be a non-negative integer", traceId, "source.rev");
    }
    const source: SplitSource = {
      kind: sourceObj.kind as SplitSourceKind,
      id: sourceObj.id,
      rev: sourceObj.rev,
    };
    if (typeof obj.snapshot_hash !== "string" || !obj.snapshot_hash) {
      fail(400, "INVALID_FIELD", "snapshot_hash is required", traceId, "snapshot_hash");
    }
    if (obj.executor !== undefined && obj.executor !== "local" && obj.executor !== "external") {
      fail(400, "INVALID_FIELD", "executor must be local or external", traceId, "executor");
    }
    const requestExecutor: SplitExecutor = obj.executor === "external" ? "external" : "local";
    const generationRaw = obj.generation;
    if (requestExecutor === "local") {
      if (generationRaw !== undefined && generationRaw !== 0) {
        fail(400, "INVALID_FIELD", "generation must be omitted for local executor", traceId, "generation");
      }
    } else {
      if (typeof generationRaw !== "number" || !Number.isInteger(generationRaw) || generationRaw < 1) {
        fail(400, "INVALID_FIELD", "generation must be at least 1 for external executor", traceId, "generation");
      }
      if (llmUnavailable || !external()) {
        fail(503, "SPLIT_LLM_UNAVAILABLE", "external execution is unavailable", traceId, "executor");
      }
      if (generationRaw !== options.generation) {
        fail(
          409,
          "REV_CONFLICT",
          "external configuration generation changed; refresh split options",
          traceId,
          "generation",
        );
      }
    }
    if (options.snapshot_hash && obj.snapshot_hash !== options.snapshot_hash) {
      fail(409, "BASELINE_CHANGED", "Baseline snapshot changed", traceId, "snapshot_hash");
    }
    if (typeof obj.include_children !== "boolean") {
      fail(400, "INVALID_FIELD", "include_children must be a boolean", traceId, "include_children");
    }
    const parsedSteps = parseWireSteps(obj.steps, traceId, requestExecutor === "external");
    if (requestExecutor === "local" && external()) {
      // External execution enabled: legacy agent-only requests fail closed so
      // the client refreshes options and sends profile bindings.
      const legacyAgentIndex = parsedSteps.findIndex((step) => step.agent_id !== null);
      if (legacyAgentIndex >= 0) {
        fail(
          409,
          "REV_CONFLICT",
          "refresh split options; external executor requires profile_id and agent_id bindings",
          traceId,
          `steps[${legacyAgentIndex}].profile_id`,
        );
      }
    }
    const existingPrimaryId =
      typeof obj.existing_primary_id === "string" && obj.existing_primary_id.length > 0
        ? obj.existing_primary_id
        : undefined;
    if (obj.existing_primary_id !== undefined && typeof obj.existing_primary_id !== "string") {
      fail(400, "INVALID_FIELD", "existing_primary_id must be a string", traceId, "existing_primary_id");
    }
    validateStepChain(
      parsedSteps,
      source.kind,
      obj.include_children,
      existingPrimaryId,
      traceId,
      requestExecutor === "external",
    );
    const steps =
      requestExecutor === "external"
        ? resolveCreateExternalSteps(parsedSteps, traceId)
        : parsedSteps;

    const id = nextBatchId();
    const firstAgentStep = steps.find((step) => !splitStepManual(step));
    const status: SplitBatchStatus = firstAgentStep ? "generating" : "review";
    const attempts = firstAgentStep
      ? [
          requestExecutor === "external"
            ? {
                step: firstAgentStep.kind,
                attempt: 1,
                run_id: null,
                call_id: nextCallId(),
                status: "pending",
                error_code: "",
              }
            : {
                step: firstAgentStep.kind,
                attempt: 1,
                run_id: nextRunId(),
                status: "running",
                error_code: "",
              },
        ]
      : [];
    const batch: SplitBatch = {
      ...emptySplitBatch(id),
      rev: 1,
      status,
      source,
      snapshot_hash: obj.snapshot_hash,
      ...(requestExecutor === "external"
        ? { executor: "external" as const, generation: options.generation ?? 0 }
        : {}),
      steps,
      include_children: obj.include_children,
      nodes: [],
      attempts,
      violations: violationsOf([], steps, obj.include_children, source.kind, false),
      tree_hash: computeTreeHash([], steps, obj.include_children),
      result: null,
    };
    if (requestExecutor === "external" && firstAgentStep) {
      recordExternalCall(batch, firstAgentStep);
    }
    batches.set(id, cloneJson(batch));
    meta.set(id, { existingPrimaryId: existingPrimaryId ?? null });
    storeReceipt("create", key, requestHash, batch);
    return cloneJson(batch);
  }

  function handlePutTree(
    batchId: string,
    body: unknown,
    headers: HeadersInit | undefined,
    traceId: string,
  ): SplitBatch {
    const key = requireWriteKey(headers, traceId);
    const requestHash = stableStringify({ batchId, body });
    const replay = checkReceipt(`put_tree:${batchId}`, key, requestHash, traceId);
    if (replay !== null) return replay as SplitBatch;

    const rev = requireIfMatchRev(headers, traceId);
    const batch = getBatchInternal(batchId, traceId);
    if (!body || typeof body !== "object" || Array.isArray(body)) {
      fail(400, "INVALID_FIELD", "request body must be an object", traceId);
    }
    const obj = body as Record<string, unknown>;
    for (const field of Object.keys(obj)) {
      if (!TREE_KEYS.has(field)) {
        fail(400, "INVALID_FIELD", `unknown field ${field}`, traceId, field);
      }
    }
    if (rev !== batch.rev) {
      fail(409, "REV_CONFLICT", "Batch revision conflict", traceId, "If-Match");
    }
    if (batch.status !== "review" && batch.status !== "failed") {
      fail(409, "REV_CONFLICT", "Batch is not editable in its current status", traceId, "status");
    }
    if (typeof obj.include_children !== "boolean") {
      fail(400, "INVALID_FIELD", "include_children must be a boolean", traceId, "include_children");
    }
    const externalBatch = batch.executor === "external";
    const requestedSteps = parseWireSteps(obj.steps, traceId, externalBatch);
    const steps = externalBatch
      ? mergeExternalTreeSteps(batch, requestedSteps, traceId)
      : requestedSteps;
    if (externalBatch) {
      validateStepChain(steps, batch.source.kind, obj.include_children, undefined, traceId, true);
    }
    const nodes = parseWireNodes(obj.nodes, traceId);
    const violations = violationsOf(
      nodes,
      steps,
      obj.include_children,
      batch.source.kind,
      false,
      meta.get(batchId)?.existingPrimaryId ?? null,
    );
    const updated: SplitBatch = {
      ...batch,
      rev: batch.rev + 1,
      nodes: nodes.map((node) => ({ ...node })),
      steps,
      include_children: obj.include_children,
      violations,
      tree_hash: computeTreeHash(nodes, steps, obj.include_children),
    };
    if (violations.length === 0 && updated.status === "failed") updated.status = "review";
    const saved = saveBatch(batchId, updated);
    storeReceipt(`put_tree:${batchId}`, key, requestHash, saved);
    return saved;
  }

  function handleGenerate(
    batchId: string,
    body: unknown,
    headers: HeadersInit | undefined,
    traceId: string,
  ): SplitBatch {
    const key = requireWriteKey(headers, traceId);
    const requestHash = stableStringify({ batchId, body });
    const replay = checkReceipt(`generate:${batchId}`, key, requestHash, traceId);
    if (replay !== null) return replay as SplitBatch;
    const batch = getBatchInternal(batchId, traceId);
    if (!body || typeof body !== "object" || Array.isArray(body)) {
      fail(400, "INVALID_FIELD", "request body must be an object", traceId);
    }
    const obj = body as Record<string, unknown>;
    for (const field of Object.keys(obj)) {
      if (field !== "step" && field !== "retry_of" && field !== "binding") {
        fail(400, "INVALID_FIELD", `unknown field ${field}`, traceId, field);
      }
    }
    if (typeof obj.step !== "string" || !(SPLIT_KINDS as readonly string[]).includes(obj.step)) {
      fail(400, "INVALID_FIELD", "step is invalid", traceId, "step");
    }
    if (batch.status === "committed") {
      fail(409, "REV_CONFLICT", "Batch is already committed", traceId, "status");
    }
    if (batch.status === "generating") {
      fail(409, "REV_CONFLICT", "Generation is already in progress", traceId, "status");
    }
    const step = obj.step as SplitKind;
    const externalBatch = batch.executor === "external";

    let requestBinding: { profile_id: string; agent_id: string; generation: number } | null = null;
    if (obj.binding !== undefined && obj.binding !== null) {
      if (typeof obj.binding !== "object" || Array.isArray(obj.binding)) {
        fail(400, "INVALID_FIELD", "binding must be an object", traceId, "binding");
      }
      const bindingObj = obj.binding as Record<string, unknown>;
      for (const field of Object.keys(bindingObj)) {
        if (field !== "profile_id" && field !== "agent_id" && field !== "generation") {
          fail(400, "INVALID_FIELD", `unknown binding field ${field}`, traceId, `binding.${field}`);
        }
      }
      if (typeof bindingObj.profile_id !== "string" || !bindingObj.profile_id.trim()) {
        fail(400, "INVALID_FIELD", "binding.profile_id is required", traceId, "binding.profile_id");
      }
      if (typeof bindingObj.agent_id !== "string" || !bindingObj.agent_id.trim()) {
        fail(400, "INVALID_FIELD", "binding.agent_id is required", traceId, "binding.agent_id");
      }
      if (
        typeof bindingObj.generation !== "number" ||
        !Number.isInteger(bindingObj.generation) ||
        bindingObj.generation < 1
      ) {
        fail(400, "INVALID_FIELD", "binding.generation must be at least 1", traceId, "binding.generation");
      }
      requestBinding = {
        profile_id: bindingObj.profile_id,
        agent_id: bindingObj.agent_id,
        generation: bindingObj.generation,
      };
    }
    if (!externalBatch && requestBinding) {
      fail(409, "REV_CONFLICT", "local batch cannot use an external binding", traceId, "binding");
    }

    if (externalBatch) {
      if (llmUnavailable || !external()) {
        fail(503, "SPLIT_LLM_UNAVAILABLE", "external execution is unavailable", traceId, "binding");
      }
      const stepIdx = batch.steps.findIndex((item) => item.kind === step);
      if (stepIdx < 0) {
        fail(400, "INVALID_FIELD", "step is not an agent layer of this batch", traceId, "step");
      }
      const existingStep = batch.steps[stepIdx]!;
      const sameStepAttempts = batch.attempts.filter((attempt) => attempt.step === step);
      const activeAttempt = sameStepAttempts.find(
        (attempt) => attempt.status === "pending" || attempt.status === "running",
      );
      if (activeAttempt) {
        fail(409, "REV_CONFLICT", "step already has an active attempt", traceId, "step");
      }
      let latest: SplitAttempt | undefined;
      for (const attempt of sameStepAttempts) {
        if (!latest || attempt.attempt >= latest.attempt) latest = attempt;
      }
      if (obj.retry_of !== undefined) {
        if (
          typeof obj.retry_of !== "number" ||
          !latest ||
          latest.attempt !== obj.retry_of ||
          latest.status !== "failed"
        ) {
          fail(
            400,
            "INVALID_FIELD",
            "retry_of must reference the latest failed attempt of this step",
            traceId,
            "retry_of",
          );
        }
      }
      let resolvedStep: SplitStep;
      if (requestBinding) {
        if (requestBinding.generation !== options.generation) {
          fail(
            409,
            "REV_CONFLICT",
            "external configuration generation changed; refresh split options",
            traceId,
            "binding.generation",
          );
        }
        resolvedStep = externalSnapshotFromProfile(
          step,
          requestBinding.profile_id,
          requestBinding.agent_id,
          requestBinding.generation,
          traceId,
          "binding.profile_id",
        );
        if (resolvedStep.generation! < (batch.generation ?? 0)) {
          fail(
            409,
            "REV_CONFLICT",
            "binding generation cannot move backwards",
            traceId,
            "binding.generation",
          );
        }
      } else {
        if (!existingStep.profile_id || !existingStep.agent_id) {
          fail(400, "INVALID_FIELD", "step is not an agent layer of this batch", traceId, "step");
        }
        if ((existingStep.generation ?? 0) !== options.generation) {
          fail(
            409,
            "REV_CONFLICT",
            "external configuration generation changed; provide a binding for the current generation",
            traceId,
            "binding.generation",
          );
        }
        resolvedStep = {
          kind: existingStep.kind,
          agent_id: existingStep.agent_id,
          profile_id: existingStep.profile_id,
          generation: existingStep.generation ?? 0,
          model: existingStep.model ?? "",
          template_digest: existingStep.template_digest ?? "",
          policy_rev: existingStep.policy_rev ?? 0,
        };
      }
      const bindingChanged =
        resolvedStep.profile_id !== existingStep.profile_id ||
        resolvedStep.agent_id !== existingStep.agent_id ||
        (resolvedStep.generation ?? 0) !== (existingStep.generation ?? 0) ||
        (resolvedStep.model ?? "") !== (existingStep.model ?? "") ||
        (resolvedStep.template_digest ?? "") !== (existingStep.template_digest ?? "") ||
        (resolvedStep.policy_rev ?? 0) !== (existingStep.policy_rev ?? 0);
      if (bindingChanged && hasReviewedDownstreamNodes(batch, stepIdx)) {
        fail(
          409,
          "REV_CONFLICT",
          "reviewed downstream nodes must be discarded before changing the binding",
          traceId,
          "binding",
        );
      }
      const nextAttemptNo = Math.max(0, ...sameStepAttempts.map((attempt) => attempt.attempt)) + 1;
      const attempt = {
        step,
        attempt: nextAttemptNo,
        run_id: null,
        call_id: nextCallId(),
        status: "pending",
        error_code: "",
      };
      const nextSteps = batch.steps.map((item, index) => (index === stepIdx ? resolvedStep : item));
      const updated: SplitBatch = {
        ...batch,
        rev: batch.rev + 1,
        status: "generating",
        generation: Math.max(batch.generation ?? 0, resolvedStep.generation ?? 0),
        steps: nextSteps,
        attempts: [...batch.attempts, attempt],
      };
      externalCallsLog.push({
        batchId,
        step,
        profileId: resolvedStep.profile_id ?? "",
        agentId: resolvedStep.agent_id ?? "",
        generation: resolvedStep.generation ?? 0,
      });
      if (autoCompleteGenerate) {
        updated.attempts = updated.attempts.map((item) => ({
          ...item,
          status: item.status === "pending" || item.status === "running" ? "succeeded" : item.status,
        }));
        updated.status = "review";
      }
      const saved = saveBatch(batchId, updated);
      storeReceipt(`generate:${batchId}`, key, requestHash, saved);
      return saved;
    }

    const sameStepAttempts = batch.attempts.filter((attempt) => attempt.step === step);
    const nextAttemptNo =
      obj.retry_of !== undefined && typeof obj.retry_of === "number"
        ? obj.retry_of + 1
        : Math.max(0, ...sameStepAttempts.map((attempt) => attempt.attempt)) + 1;
    const attempt = {
      step,
      attempt: nextAttemptNo,
      run_id: nextRunId(),
      status: "running",
      error_code: "",
    };
    const updated: SplitBatch = {
      ...batch,
      rev: batch.rev + 1,
      status: "generating",
      attempts: [...batch.attempts, attempt],
    };
    if (autoCompleteGenerate) {
      updated.attempts = updated.attempts.map((item) =>
        item === attempt || (item.run_id === attempt.run_id && item.step === attempt.step)
          ? { ...item, status: "succeeded" }
          : { ...item, status: item.status === "running" ? "succeeded" : item.status },
      );
      updated.status = "review";
    }
    const saved = saveBatch(batchId, updated);
    storeReceipt(`generate:${batchId}`, key, requestHash, saved);
    return saved;
  }

  function hasReviewedDownstreamNodes(batch: SplitBatch, stepIdx: number): boolean {
    const kinds = new Set(batch.steps.slice(stepIdx).map((item) => item.kind));
    return batch.nodes.some((node) => kinds.has(node.kind));
  }

  function handleCancel(
    batchId: string,
    body: unknown,
    headers: HeadersInit | undefined,
    traceId: string,
  ): SplitBatch {
    const key = requireWriteKey(headers, traceId);
    const requestHash = stableStringify({ batchId, body });
    const replay = checkReceipt(`cancel:${batchId}`, key, requestHash, traceId);
    if (replay !== null) return replay as SplitBatch;
    if (body === undefined || body === null || typeof body !== "object" || Array.isArray(body) || Object.keys(body).length > 0) {
      fail(400, "INVALID_FIELD", "cancel body must be an empty object", traceId);
    }
    const batch = getBatchInternal(batchId, traceId);
    const updated: SplitBatch = {
      ...batch,
      status: batch.status === "generating" ? "review" : batch.status,
      rev: batch.status === "generating" ? batch.rev + 1 : batch.rev,
      attempts: batch.attempts.map((attempt) =>
        attempt.status === "running" || attempt.status === "pending"
          ? { ...attempt, status: "failed", error_code: "CANCELLED" }
          : attempt,
      ),
    };
    const saved = saveBatch(batchId, updated);
    storeReceipt(`cancel:${batchId}`, key, requestHash, saved);
    return saved;
  }

  function handleConfirm(
    batchId: string,
    body: unknown,
    headers: HeadersInit | undefined,
    traceId: string,
  ): SplitBatch {
    const key = requireWriteKey(headers, traceId);
    if (!body || typeof body !== "object" || Array.isArray(body)) {
      fail(400, "INVALID_FIELD", "request body must be an object", traceId);
    }
    const obj = body as Record<string, unknown>;
    for (const field of Object.keys(obj)) {
      if (!CONFIRM_KEYS.has(field)) {
        fail(400, "INVALID_FIELD", `confirm does not accept ${field}`, traceId, field);
      }
    }
    if (typeof obj.tree_hash !== "string" || !obj.tree_hash) {
      fail(400, "INVALID_FIELD", "tree_hash is required", traceId, "tree_hash");
    }
    if (typeof obj.snapshot_hash !== "string" || !obj.snapshot_hash) {
      fail(400, "INVALID_FIELD", "snapshot_hash is required", traceId, "snapshot_hash");
    }
    const treeHash = obj.tree_hash;
    const snapshotHash = obj.snapshot_hash;
    const requestHash = stableStringify({ batchId, tree_hash: treeHash, snapshot_hash: snapshotHash });

    const replay = checkReceipt(`confirm:${batchId}`, key, requestHash, traceId);
    if (replay !== null) return replay as SplitBatch;

    const frozen = committed.get(batchId);
    if (frozen) {
      if (frozen.tree_hash === treeHash && frozen.snapshot_hash === snapshotHash) {
        storeReceipt(`confirm:${batchId}`, key, requestHash, frozen.response);
        return cloneJson(frozen.response);
      }
      fail(409, "REV_CONFLICT", "Batch was committed with a different tree", traceId);
    }

    const batch = getBatchInternal(batchId, traceId);
    if (snapshotHash !== batch.snapshot_hash || (options.snapshot_hash && batch.snapshot_hash !== options.snapshot_hash)) {
      fail(409, "BASELINE_CHANGED", "Baseline snapshot changed", traceId, "snapshot_hash");
    }
    if (treeHash !== batch.tree_hash) {
      fail(409, "REV_CONFLICT", "Tree changed since it was saved", traceId, "tree_hash");
    }
    if (batch.status !== "review") {
      fail(409, "REV_CONFLICT", "Batch is not in review status", traceId, "status");
    }
    const nodes = batch.nodes as SplitEditableNode[];
    const violations = violationsOf(
      nodes,
      batch.steps,
      batch.include_children,
      batch.source.kind,
      true,
      meta.get(batchId)?.existingPrimaryId ?? null,
    );
    if (violations.length > 0) {
      fail(422, "INVALID_TREE", "Tree failed validation", traceId, undefined, { violations });
    }

    const runIds = batch.attempts
      .map((attempt) => attempt.run_id)
      .filter((runId): runId is string => typeof runId === "string" && runId.length > 0);

    if (failLastLink > 0) {
      failLastLink -= 1;
      addAudit({
        action: "confirm",
        outcome: "rolled_back",
        batch_id: batchId,
        idempotency_key: key,
        tree_hash: treeHash,
        snapshot_hash: snapshotHash,
        run_ids: runIds,
        result_ids: [],
      });
      fail(503, "PORT_UNAVAILABLE", "Last link failed; the whole batch was rolled back", traceId);
    }

    const idByLocal = new Map<string, string>();
    const nextCodes: Record<SplitKind, number> = { ...codeCounters };
    let nextResultCounter = resultCounter;
    const result = nodes.map((node) => {
      nextResultCounter += 1;
      const id = `80000000-0000-4000-8000-${String(nextResultCounter).padStart(12, "0")}`;
      idByLocal.set(node.local_id, id);
      nextCodes[node.kind] += 1;
      return {
        local_id: node.local_id,
        kind: node.kind,
        id,
        code: `${CODE_PREFIX[node.kind]}-${nextCodes[node.kind]}`,
        parent_id: null as string | null,
      };
    });
    const existingPrimaryId = meta.get(batchId)?.existingPrimaryId ?? null;
    const withParents = result.map((item) => {
      const node = nodes.find((candidate) => candidate.local_id === item.local_id);
      const parentId = node?.parent_local_id
        ? (idByLocal.get(node.parent_local_id) ?? null)
        : node?.kind === "sub_issue"
          ? existingPrimaryId
          : null;
      return { ...item, parent_id: parentId };
    });

    resultCounter = nextResultCounter;
    for (const kind of SPLIT_KINDS) codeCounters[kind] = nextCodes[kind];

    for (const item of withParents) {
      const node = nodes.find((candidate) => candidate.local_id === item.local_id);
      created.set(item.id, {
        id: item.id,
        kind: item.kind,
        code: item.code,
        title: node?.fields.title ?? "",
        parent_id: item.parent_id,
        batch_id: batchId,
      });
    }

    const committedBatch: SplitBatch = {
      ...batch,
      rev: batch.rev + 1,
      status: "committed",
      violations: [],
      result: withParents,
    };
    const saved = saveBatch(batchId, committedBatch);
    committed.set(batchId, {
      tree_hash: treeHash,
      snapshot_hash: snapshotHash,
      response: cloneJson(saved),
    });
    addAudit({
      action: "confirm",
      outcome: "committed",
      batch_id: batchId,
      idempotency_key: key,
      tree_hash: treeHash,
      snapshot_hash: snapshotHash,
      run_ids: runIds,
      result_ids: withParents.map((item) => item.id),
    });
    storeReceipt(`confirm:${batchId}`, key, requestHash, saved);
    return saved;
  }

  async function dispatch(
    method: string,
    url: URL,
    body: unknown,
    headers: HeadersInit | undefined,
    traceId: string,
  ): Promise<unknown> {
    const subPath = url.pathname.slice("/api/collab/v1/split".length);
    if (method === "GET" && subPath === "/options") {
      const kind = url.searchParams.get("kind");
      const id = url.searchParams.get("id");
      if (!kind || !(SPLIT_SOURCE_KINDS as readonly string[]).includes(kind)) {
        fail(400, "INVALID_FIELD", "kind is invalid", traceId, "kind");
      }
      if (!id) fail(400, "INVALID_FIELD", "id is required", traceId, "id");
      const existingPrimaryId = url.searchParams.get("existing_primary_id");
      if (llmUnavailable) {
        fail(503, "SPLIT_LLM_UNAVAILABLE", "external execution is unavailable", traceId, "executor");
      }
      return cloneJson(optionsFor(kind, existingPrimaryId));
    }
    if (method === "GET" && subPath === "/trace") {
      const kind = url.searchParams.get("kind");
      const id = url.searchParams.get("id");
      if (!kind || !(SPLIT_TRACE_KINDS as readonly string[]).includes(kind)) {
        fail(400, "INVALID_FIELD", "kind is invalid", traceId, "kind");
      }
      if (!id) fail(400, "INVALID_FIELD", "id is required", traceId, "id");
      return cloneJson(trace);
    }
    if (method === "POST" && subPath === "/batches") {
      return handleCreate(body, headers, traceId);
    }
    const callsMatch = /^\/batches\/([^/]+)\/calls$/.exec(subPath);
    if (method === "GET" && callsMatch) {
      if (callsUnavailable) {
        fail(500, "INTERNAL", "call details are unavailable", traceId);
      }
      const batchId = decodeURIComponent(callsMatch[1] ?? "");
      const batch = getBatchInternal(batchId, traceId);
      return cloneJson({ batch_id: batch.id, calls: callDetailsForBatch(batch) });
    }
    const callMatch = /^\/batches\/([^/]+)\/calls\/([^/]+)$/.exec(subPath);
    if (method === "GET" && callMatch) {
      if (callsUnavailable) {
        fail(500, "INTERNAL", "call details are unavailable", traceId);
      }
      const batchId = decodeURIComponent(callMatch[1] ?? "");
      const callRef = decodeURIComponent(callMatch[2] ?? "");
      const batch = getBatchInternal(batchId, traceId);
      const found = callDetailsForBatch(batch).find(
        (call) => call.call_id === callRef || call.attempt_id === callRef,
      );
      if (!found) fail(404, "NOT_FOUND", "Call not found", traceId);
      return cloneJson(found);
    }
    const batchMatch = /^\/batches\/([^/]+)(\/[a-z]+)?$/.exec(subPath);
    if (batchMatch) {
      const batchId = decodeURIComponent(batchMatch[1] ?? "");
      const action = batchMatch[2] ?? "";
      if (method === "GET" && action === "") {
        return cloneJson(getBatchInternal(batchId, traceId));
      }
      if (method === "PUT" && action === "/tree") {
        return handlePutTree(batchId, body, headers, traceId);
      }
      if (method === "POST" && action === "/generate") {
        return handleGenerate(batchId, body, headers, traceId);
      }
      if (method === "POST" && action === "/cancel") {
        return handleCancel(batchId, body, headers, traceId);
      }
      if (method === "POST" && action === "/confirm") {
        return handleConfirm(batchId, body, headers, traceId);
      }
    }
    fail(404, "NOT_FOUND", "Route not found", traceId);
  }

  async function request(path: string, init?: RequestInit): Promise<unknown> {
    const method = (init?.method ?? "GET").toUpperCase();
    const url = new URL(path, "http://split.mock");
    const headers = init?.headers;
    const traceId = nextTrace();
    let body: unknown;
    const entry: MockSplitRequest = {
      method,
      path,
      idempotencyKey: headerValue(headers, "Idempotency-Key"),
      ifMatch: headerValue(headers, "If-Match"),
      status: 0,
    };
    if (typeof init?.body === "string" && init.body.length > 0) {
      try {
        body = JSON.parse(init.body);
      } catch {
        entry.status = 400;
        entry.code = "INVALID_FIELD";
        requests.push(entry);
        fail(400, "INVALID_FIELD", "Malformed JSON body", traceId);
      }
    }
    entry.body = body;
    requests.push(entry);
    try {
      if (offline) {
        fail(0, "NETWORK", "Network unavailable", traceId);
      }
      const subPath = url.pathname.slice("/api/collab/v1/split".length);
      const confirmMatch = /^\/batches\/([^/]+)\/confirm$/.exec(subPath);
      let result: unknown;
      if (method === "POST" && confirmMatch) {
        const key = entry.idempotencyKey;
        if (key && UUID_RE.test(key)) {
          const pending = confirmInFlight.get(key);
          if (pending) {
            result = await pending;
          } else {
            const batchId = decodeURIComponent(confirmMatch[1] ?? "");
            const promise = (async () => {
              if (confirmLatencyMs > 0) await sleep(confirmLatencyMs);
              return handleConfirm(batchId, body, headers, traceId);
            })();
            confirmInFlight.set(key, promise);
            try {
              result = await promise;
            } finally {
              confirmInFlight.delete(key);
            }
          }
        } else {
          result = await dispatch(method, url, body, headers, traceId);
        }
      } else {
        result = await dispatch(method, url, body, headers, traceId);
      }
      entry.status = 200;
      return cloneJson(result);
    } catch (error) {
      if (error instanceof ApiError) {
        entry.status = error.status;
        entry.code = splitErrorCode(error);
      }
      throw error;
    }
  }

  function completeGeneration(batchId: string, nodes?: SplitNode[]): SplitBatch {
    const batch = batches.get(batchId);
    if (!batch) throw new Error(`Batch ${batchId} not found`);
    const nextNodes = nodes ?? batch.nodes;
    const editable = nextNodes as SplitEditableNode[];
    const updated: SplitBatch = {
      ...batch,
      rev: batch.rev + 1,
      status: "review",
      nodes: nextNodes,
      attempts: batch.attempts.map((attempt) => ({
        ...attempt,
        status:
          attempt.status === "running" || attempt.status === "pending"
            ? "succeeded"
            : attempt.status,
      })),
      violations: violationsOf(
        editable,
        batch.steps,
        batch.include_children,
        batch.source.kind,
        false,
        meta.get(batchId)?.existingPrimaryId ?? null,
      ),
      tree_hash: computeTreeHash(editable, batch.steps, batch.include_children),
    };
    return saveBatch(batchId, updated);
  }

  function completeGenerationLayer(batchId: string, nodes?: SplitNode[]): SplitBatch {
    const batch = batches.get(batchId);
    if (!batch) throw new Error(`Batch ${batchId} not found`);
    const running = [...batch.attempts]
      .reverse()
      .find((attempt) => attempt.status === "running" || attempt.status === "pending");
    const existingIds = new Set(batch.nodes.map((node) => node.local_id));
    const added = (nodes ?? []).filter((node) => !existingIds.has(node.local_id));
    const merged = [...batch.nodes, ...added];
    const editable = merged as SplitEditableNode[];
    const attempts = batch.attempts.map((attempt) =>
      attempt.status === "running" || attempt.status === "pending"
        ? { ...attempt, status: "succeeded" as const }
        : attempt,
    );
    const currentIndex = running
      ? batch.steps.findIndex((step) => step.kind === running.step)
      : batch.steps.length - 1;
    const nextAgentStep = batch.steps
      .slice(currentIndex + 1)
      .find(
        (step) => !splitStepManual(step) && !attempts.some((a) => a.step === step.kind),
      );
    if (nextAgentStep) {
      if (batch.executor === "external") {
        attempts.push({
          step: nextAgentStep.kind,
          attempt: 1,
          run_id: null,
          call_id: nextCallId(),
          status: "pending",
          error_code: "",
        });
        externalCallsLog.push({
          batchId,
          step: nextAgentStep.kind,
          profileId: nextAgentStep.profile_id ?? "",
          agentId: nextAgentStep.agent_id ?? "",
          generation: nextAgentStep.generation ?? 0,
        });
      } else {
        attempts.push({
          step: nextAgentStep.kind,
          attempt: 1,
          run_id: nextRunId(),
          status: "running",
          error_code: "",
        });
      }
    }
    const updated: SplitBatch = {
      ...batch,
      rev: batch.rev + 1,
      status: nextAgentStep ? "generating" : "review",
      nodes: merged.map((node) => ({ ...node })),
      attempts,
      violations: violationsOf(
        editable,
        batch.steps,
        batch.include_children,
        batch.source.kind,
        false,
        meta.get(batchId)?.existingPrimaryId ?? null,
      ),
      tree_hash: computeTreeHash(editable, batch.steps, batch.include_children),
    };
    return saveBatch(batchId, updated);
  }

  function failGeneration(batchId: string, errorCode = "PORT_UNAVAILABLE"): SplitBatch {
    const batch = batches.get(batchId);
    if (!batch) throw new Error(`Batch ${batchId} not found`);
    const updated: SplitBatch = {
      ...batch,
      rev: batch.rev + 1,
      status: "failed",
      attempts: batch.attempts.map((attempt) => ({
        ...attempt,
        status:
          attempt.status === "running" || attempt.status === "pending"
            ? "failed"
            : attempt.status,
        error_code:
          attempt.status === "running" || attempt.status === "pending"
            ? errorCode
            : attempt.error_code,
      })),
    };
    return saveBatch(batchId, updated);
  }

  return {
    client: { request },
    requests,
    audit,
    externalCalls: () => externalCallsLog.map((call) => ({ ...call })),
    externalCallCount: () => externalCallsLog.length,
    setLlmUnavailable(value: boolean) {
      llmUnavailable = value;
    },
    getOptions: () => cloneJson(options),
    setOptions(patch: Partial<SplitOptions>) {
      options = { ...options, ...patch };
    },
    getBatch: (id: string) => {
      const batch = batches.get(id);
      return batch ? cloneJson(batch) : null;
    },
    seedBatch,
    seedCallDetails(batchId: string, calls: SplitCallDetail[]) {
      seededCallDetails.set(batchId, cloneJson(calls));
    },
    setCallsUnavailable(value: boolean) {
      callsUnavailable = value;
    },
    createdObjects: () => [...created.values()].map((item) => ({ ...item })),
    completeGeneration,
    completeGenerationLayer,
    failGeneration,
    setOffline(value: boolean) {
      offline = value;
    },
    setFailNextConfirmLastLink(count = 1) {
      failLastLink = count;
    },
    setConfirmLatency(ms: number) {
      confirmLatencyMs = ms;
    },
    setAutoCompleteGenerate(value: boolean) {
      autoCompleteGenerate = value;
    },
    setTrace(next: SplitTrace) {
      trace = next;
    },
  };
}

export const SPLIT_FIXTURE_MAX_DEPTH = SPLIT_MAX_DEPTH;
