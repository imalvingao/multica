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
  type SplitBatch,
  type SplitBatchStatus,
  type SplitBlocker,
  type SplitExistingItem,
  type SplitKind,
  type SplitNode,
  type SplitNodeFields,
  type SplitOptions,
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

export interface MockSplitServer {
  client: { request(path: string, init?: RequestInit): Promise<unknown> };
  requests: MockSplitRequest[];
  audit: MockSplitAuditEntry[];
  getOptions(): SplitOptions;
  setOptions(patch: Partial<SplitOptions>): void;
  getBatch(id: string): SplitBatch | null;
  seedBatch(input?: SeedSplitBatchInput): SplitBatch;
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
  return {
    allowed: config.allowed ?? true,
    blockers: config.blockers ?? [],
    source_rev: config.sourceRev ?? 5,
    baseline_id: config.baselineId === undefined ? SPLIT_FIXTURE_IDS.baseline : config.baselineId,
    snapshot_hash: config.snapshotHash ?? SPLIT_FIXTURE_SNAPSHOT_HASH,
    steps:
      config.steps ??
      SPLIT_FIXTURE_STEPS.map((step) => ({
        kind: step.kind,
        default_agent_id: step.agent_id,
        manual_allowed: true,
      })),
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
    policy_rev: config.policyRev ?? 1,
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

function parseWireSteps(raw: unknown, trace: string): SplitStep[] {
  if (!Array.isArray(raw)) fail(400, "INVALID_FIELD", "steps must be an array", trace, "steps");
  return raw.map((item, index) => {
    if (!item || typeof item !== "object" || Array.isArray(item)) {
      fail(400, "INVALID_FIELD", "step must be an object", trace, `steps[${index}]`);
    }
    const obj = item as Record<string, unknown>;
    for (const key of Object.keys(obj)) {
      if (key !== "kind" && key !== "agent_id") {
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
    return { kind: obj.kind as SplitKind, agent_id: typeof agentId === "string" ? agentId : null };
  });
}

function validateStepChain(
  steps: SplitStep[],
  sourceKind: SplitSourceKind,
  includeChildren: boolean,
  existingPrimaryId: string | undefined,
  trace: string,
): void {
  if (steps.length === 0) {
    fail(400, "INVALID_FIELD", "steps must not be empty", trace, "steps");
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
    expected = childKindOf(step.kind);
  }
  if (steps.some((step) => step.kind === "sub_issue") && !includeChildren) {
    fail(400, "INVALID_FIELD", "include_children must be true for sub_issue steps", trace, "include_children");
  }
  // A manual layer (agent_id=null) pauses generation: later layers must be
  // manual too, otherwise an agent would run below the paused layer.
  let paused = false;
  for (const step of steps) {
    if (step.agent_id === null) {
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
  function optionsFor(
    kind: string,
    existingPrimaryId: string | null,
  ): SplitOptions {
    if (kind === "requirement") return options;
    const append = kind === "story" && !!existingPrimaryId;
    const fallbackSteps: SplitOptionsStep[] =
      kind === "epic"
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
    if (options.snapshot_hash && obj.snapshot_hash !== options.snapshot_hash) {
      fail(409, "BASELINE_CHANGED", "Baseline snapshot changed", traceId, "snapshot_hash");
    }
    if (typeof obj.include_children !== "boolean") {
      fail(400, "INVALID_FIELD", "include_children must be a boolean", traceId, "include_children");
    }
    const steps = parseWireSteps(obj.steps, traceId);
    const existingPrimaryId =
      typeof obj.existing_primary_id === "string" && obj.existing_primary_id.length > 0
        ? obj.existing_primary_id
        : undefined;
    if (obj.existing_primary_id !== undefined && typeof obj.existing_primary_id !== "string") {
      fail(400, "INVALID_FIELD", "existing_primary_id must be a string", traceId, "existing_primary_id");
    }
    validateStepChain(steps, source.kind, obj.include_children, existingPrimaryId, traceId);

    const id = nextBatchId();
    const firstAgentStep = steps.find((step) => step.agent_id !== null);
    const status: SplitBatchStatus = firstAgentStep ? "generating" : "review";
    const attempts = firstAgentStep
      ? [
          {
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
      steps,
      include_children: obj.include_children,
      nodes: [],
      attempts,
      violations: violationsOf([], steps, obj.include_children, source.kind, false),
      tree_hash: computeTreeHash([], steps, obj.include_children),
      result: null,
    };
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
    const steps = parseWireSteps(obj.steps, traceId);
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
      if (field !== "step" && field !== "retry_of") {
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
        attempt.status === "running"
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
        status: attempt.status === "running" ? "succeeded" : attempt.status,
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
    const running = [...batch.attempts].reverse().find((attempt) => attempt.status === "running");
    const existingIds = new Set(batch.nodes.map((node) => node.local_id));
    const added = (nodes ?? []).filter((node) => !existingIds.has(node.local_id));
    const merged = [...batch.nodes, ...added];
    const editable = merged as SplitEditableNode[];
    const attempts = batch.attempts.map((attempt) =>
      attempt.status === "running" ? { ...attempt, status: "succeeded" as const } : attempt,
    );
    const currentIndex = running
      ? batch.steps.findIndex((step) => step.kind === running.step)
      : batch.steps.length - 1;
    const nextAgentStep = batch.steps
      .slice(currentIndex + 1)
      .find((step) => step.agent_id !== null && !attempts.some((a) => a.step === step.kind));
    if (nextAgentStep) {
      attempts.push({
        step: nextAgentStep.kind,
        attempt: 1,
        run_id: nextRunId(),
        status: "running",
        error_code: "",
      });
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
        status: attempt.status === "running" ? "failed" : attempt.status,
        error_code: attempt.status === "running" ? errorCode : attempt.error_code,
      })),
    };
    return saveBatch(batchId, updated);
  }

  return {
    client: { request },
    requests,
    audit,
    getOptions: () => cloneJson(options),
    setOptions(patch: Partial<SplitOptions>) {
      options = { ...options, ...patch };
    },
    getBatch: (id: string) => {
      const batch = batches.get(id);
      return batch ? cloneJson(batch) : null;
    },
    seedBatch,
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
