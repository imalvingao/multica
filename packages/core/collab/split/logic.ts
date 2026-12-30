/**
 * Pure split-flow logic: layer rules, candidate tree editing, cascade delete
 * with undo, client-side validation mirroring the contract limits, diffing
 * for the confirmation preview, and polling/error helpers.
 */
import {
  SPLIT_LIMITS,
  SPLIT_POLL_MAX_MS,
  SPLIT_POLL_MIN_MS,
  type SplitBatch,
  type SplitFields,
  type SplitKind,
  type SplitNode,
  type SplitNodeMeta,
  type SplitNodeOrigin,
  type SplitPrefill,
  type SplitSourceKind,
  type SplitStepConfig,
  type SplitViolation,
} from "./types";

const LAYER_OF: Record<SplitKind, number> = {
  epic: 1,
  story: 2,
  issue: 3,
  sub_issue: 4,
};

const SOURCE_LAYER: Record<SplitSourceKind, number> = {
  requirement: 0,
  epic: 1,
  story: 2,
};

const LOCAL_PREFIX: Record<SplitKind, string> = {
  epic: "e",
  story: "s",
  issue: "i",
  sub_issue: "sub",
};

export function layerOfKind(kind: SplitKind): number {
  return LAYER_OF[kind];
}

export function nextLayerKind(sourceKind: SplitSourceKind): SplitKind {
  const next = SOURCE_LAYER[sourceKind] + 1;
  if (next === 1) return "epic";
  if (next === 2) return "story";
  return "issue";
}

/** Step kinds offered for a source, in layer order. */
export function allowedStepKinds(
  sourceKind: SplitSourceKind,
  appendToExisting = false,
): SplitKind[] {
  if (sourceKind === "requirement") return ["epic", "story", "issue"];
  if (sourceKind === "epic") return ["story", "issue"];
  return appendToExisting ? ["sub_issue"] : ["issue"];
}

/** Step kinds the server options may describe; sub_issue joins when children are on. */
export function plannedStepKinds(
  sourceKind: SplitSourceKind,
  includeChildren: boolean,
  appendToExisting = false,
  serverSteps: readonly { kind: SplitKind }[] = [],
): SplitKind[] {
  if (appendToExisting) return ["sub_issue"];
  const base = allowedStepKinds(sourceKind);
  if (includeChildren) return [...base, "sub_issue"];
  const filtered = serverSteps
    .map((step) => step.kind)
    .filter((kind) => kind !== "sub_issue");
  const kinds = new Set<SplitKind>([...base, ...filtered]);
  return [...kinds].sort((a, b) => LAYER_OF[a] - LAYER_OF[b]);
}

export function emptyFields(patch: Partial<SplitFields> = {}): SplitFields {
  return {
    title: patch.title ?? "",
    description: patch.description ?? "",
    criteria: Array.isArray(patch.criteria) ? patch.criteria.filter((c) => typeof c === "string") : [],
    type: patch.type ?? "",
    priority: patch.priority ?? "",
    owner: patch.owner && typeof patch.owner === "object" ? { type: patch.owner.type ?? "", id: patch.owner.id ?? "" } : null,
    followers: Array.isArray(patch.followers) ? patch.followers.filter((f) => typeof f === "string") : [],
    solution_refs: Array.isArray(patch.solution_refs)
      ? patch.solution_refs.filter((r) => typeof r === "string")
      : [],
    custom: patch.custom && typeof patch.custom === "object" ? { ...patch.custom } : {},
    ...(patch.comment ? { comment: patch.comment } : {}),
  };
}

/** Accepts either `{fields: {...}}` or a flat field bag; never throws. */
export function prefillFields(prefill: SplitPrefill | Record<string, unknown> | null | undefined): Partial<SplitFields> {
  if (!prefill || typeof prefill !== "object") return {};
  const record = prefill as Record<string, unknown>;
  const raw =
    record.fields && typeof record.fields === "object" && !Array.isArray(record.fields)
      ? (record.fields as Record<string, unknown>)
      : record;
  const out: Partial<SplitFields> = {};
  if (typeof raw.title === "string") out.title = raw.title;
  if (typeof raw.description === "string") out.description = raw.description;
  if (Array.isArray(raw.criteria)) {
    out.criteria = raw.criteria.filter((c): c is string => typeof c === "string");
  }
  if (typeof raw.type === "string") out.type = raw.type;
  if (typeof raw.priority === "string") out.priority = raw.priority;
  if (raw.owner && typeof raw.owner === "object") {
    const owner = raw.owner as Record<string, unknown>;
    if (typeof owner.id === "string") {
      out.owner = { type: owner.type === "agent" ? "agent" : "user", id: owner.id };
    }
  }
  if (Array.isArray(raw.followers)) {
    out.followers = raw.followers.filter((f): f is string => typeof f === "string");
  }
  if (Array.isArray(raw.solution_refs)) {
    out.solution_refs = raw.solution_refs.filter((r): r is string => typeof r === "string");
  }
  const custom =
    raw.custom && typeof raw.custom === "object" && !Array.isArray(raw.custom)
      ? (raw.custom as Record<string, unknown>)
      : record.custom && typeof record.custom === "object" && !Array.isArray(record.custom)
        ? (record.custom as Record<string, unknown>)
        : null;
  if (custom) out.custom = { ...custom };
  if (typeof raw.comment === "string" && raw.comment) out.comment = raw.comment;
  return out;
}

export function makeNode(
  kind: SplitKind,
  parentLocalId: string | null,
  fields: Partial<SplitFields> = {},
  meta: SplitNodeMeta = {},
  localId?: string,
): SplitNode {
  return {
    local_id: localId ?? "",
    parent_local_id: parentLocalId,
    kind,
    reason: "",
    fields: emptyFields(fields),
    meta: { origin: "manual", ...meta },
  };
}

export function nextLocalId(nodes: readonly SplitNode[], kind: SplitKind): string {
  const prefix = LOCAL_PREFIX[kind];
  const used = new Set(nodes.map((node) => node.local_id));
  let max = 0;
  for (const id of used) {
    const match = new RegExp(`^${prefix}(\\d+)$`).exec(id);
    if (match) max = Math.max(max, Number(match[1]));
  }
  let n = max + 1;
  while (used.has(`${prefix}${n}`)) n += 1;
  return `${prefix}${n}`;
}

export function rootNodes(nodes: readonly SplitNode[]): SplitNode[] {
  return nodes.filter((node) => !node.parent_local_id);
}

export function childrenOf(nodes: readonly SplitNode[], parentId: string | null): SplitNode[] {
  return nodes.filter((node) => (node.parent_local_id ?? null) === parentId);
}

export function descendantIds(nodes: readonly SplitNode[], localId: string): string[] {
  const out: string[] = [];
  const queue = [localId];
  while (queue.length > 0) {
    const current = queue.shift()!;
    for (const child of childrenOf(nodes, current)) {
      out.push(child.local_id);
      queue.push(child.local_id);
    }
  }
  return out;
}

export function subtreeCount(nodes: readonly SplitNode[], localId: string): number {
  return 1 + descendantIds(nodes, localId).length;
}

/** Chain from root to the node, used for the tree breadcrumb. */
export function ancestorsOf(nodes: readonly SplitNode[], localId: string): SplitNode[] {
  const byId = new Map(nodes.map((node) => [node.local_id, node]));
  const chain: SplitNode[] = [];
  let current = byId.get(localId);
  const seen = new Set<string>();
  while (current && !seen.has(current.local_id)) {
    seen.add(current.local_id);
    chain.unshift(current);
    current = current.parent_local_id ? byId.get(current.parent_local_id) : undefined;
  }
  return chain;
}

export interface RemovedSubtree {
  entries: Array<{ node: SplitNode; index: number }>;
}

export function removeSubtree(
  nodes: readonly SplitNode[],
  localId: string,
): { next: SplitNode[]; removed: RemovedSubtree } {
  const ids = new Set([localId, ...descendantIds(nodes, localId)]);
  const next: SplitNode[] = [];
  const entries: RemovedSubtree["entries"] = [];
  nodes.forEach((node, index) => {
    if (ids.has(node.local_id)) entries.push({ node, index });
    else next.push(node);
  });
  return { next, removed: { entries } };
}

export function restoreSubtree(nodes: readonly SplitNode[], removed: RemovedSubtree): SplitNode[] {
  if (removed.entries.length === 0) return [...nodes];
  const result = [...nodes];
  const sorted = [...removed.entries].sort((a, b) => a.index - b.index);
  for (const { node, index } of sorted) {
    if (result.some((existing) => existing.local_id === node.local_id)) continue;
    result.splice(Math.min(index, result.length), 0, node);
  }
  return result;
}

export function addSibling(
  nodes: readonly SplitNode[],
  siblingOf: SplitNode,
): { nodes: SplitNode[]; added: SplitNode } {
  const added: SplitNode = {
    local_id: nextLocalId(nodes, siblingOf.kind),
    parent_local_id: siblingOf.parent_local_id ?? null,
    kind: siblingOf.kind,
    reason: "",
    fields: emptyFields({ type: siblingOf.kind === "story" ? "user_story" : "" }),
    meta: { origin: "manual" },
  };
  const index = nodes.findIndex((node) => node.local_id === siblingOf.local_id);
  const next = [...nodes];
  next.splice(index >= 0 ? index + 1 : next.length, 0, added);
  return { nodes: next, added };
}

export function addChild(
  nodes: readonly SplitNode[],
  parent: SplitNode,
  kind: SplitKind,
): { nodes: SplitNode[]; added: SplitNode } {
  const added: SplitNode = {
    local_id: nextLocalId(nodes, kind),
    parent_local_id: parent.local_id,
    kind,
    reason: "",
    fields: emptyFields({ type: kind === "story" ? "user_story" : "" }),
    meta: { origin: "manual" },
  };
  return { nodes: [...nodes, added], added };
}

/** Next layer kind allowed under a node, or null at the deepest layer. */
export function childKindFor(parentKind: SplitKind): SplitKind | null {
  if (parentKind === "epic") return "story";
  if (parentKind === "story") return "issue";
  if (parentKind === "issue") return "sub_issue";
  return null;
}

export function updateNode(
  nodes: readonly SplitNode[],
  localId: string,
  patch: Partial<SplitNode>,
  fieldsPatch?: Partial<SplitFields>,
  markEdited = true,
): SplitNode[] {
  return nodes.map((node) => {
    if (node.local_id !== localId) return node;
    const fields = fieldsPatch
      ? emptyFields({ ...node.fields, ...fieldsPatch })
      : node.fields;
    return {
      ...node,
      ...patch,
      fields,
      meta: {
        ...node.meta,
        ...(markEdited ? { edited: true } : {}),
        ...(patch.meta ?? {}),
      },
      reason: patch.reason ?? node.reason,
    };
  });
}

/**
 * Move a node under another parent. Cycles are rejected; descendants are
 * flagged for review because their path changed.
 */
export function reparentNode(
  nodes: readonly SplitNode[],
  localId: string,
  parentLocalId: string | null,
): { nodes: SplitNode[]; changed: boolean } {
  if (parentLocalId === localId) return { nodes: [...nodes], changed: false };
  if (parentLocalId && descendantIds(nodes, localId).includes(parentLocalId)) {
    return { nodes: [...nodes], changed: false };
  }
  const target = nodes.find((node) => node.local_id === localId);
  if (!target) return { nodes: [...nodes], changed: false };
  if ((target.parent_local_id ?? null) === parentLocalId) {
    return { nodes: [...nodes], changed: false };
  }
  const descendants = new Set(descendantIds(nodes, localId));
  const next = nodes.map((node) => {
    if (node.local_id === localId) {
      return {
        ...node,
        parent_local_id: parentLocalId,
        meta: { ...node.meta, edited: true },
      };
    }
    if (descendants.has(node.local_id)) {
      return { ...node, meta: { ...node.meta, review_required: true } };
    }
    return node;
  });
  return { nodes: next, changed: true };
}

export function countByKind(nodes: readonly SplitNode[]): Record<SplitKind, number> {
  const counts: Record<SplitKind, number> = { epic: 0, story: 0, issue: 0, sub_issue: 0 };
  for (const node of nodes) {
    if (node.kind in counts) counts[node.kind] += 1;
  }
  return counts;
}

/** Topological order (parents before children) so servers can key parents. */
export function sortTopologically(nodes: readonly SplitNode[]): SplitNode[] {
  const byId = new Map(nodes.map((node) => [node.local_id, node]));
  const depth = (node: SplitNode): number => {
    let d = 0;
    let current: SplitNode | undefined = node;
    const seen = new Set<string>();
    while (current?.parent_local_id && !seen.has(current.local_id)) {
      seen.add(current.local_id);
      current = byId.get(current.parent_local_id);
      d += 1;
    }
    return d;
  };
  return nodes
    .map((node, index) => ({ node, index, depth: depth(node) }))
    .sort((a, b) => a.depth - b.depth || a.index - b.index)
    .map((entry) => entry.node);
}

/** Strip UI-only meta and empty comment before writing the tree. */
export function toTreePayload(nodes: readonly SplitNode[]): SplitNode[] {
  return sortTopologically(nodes).map((node) => {
    const fields = emptyFields(node.fields);
    if (!fields.comment) delete fields.comment;
    return {
      local_id: node.local_id,
      parent_local_id: node.parent_local_id ?? null,
      kind: node.kind,
      reason: node.reason ?? "",
      fields,
    };
  });
}

export function treeSizeBytes(nodes: readonly SplitNode[]): number {
  const json = JSON.stringify(toTreePayload(nodes));
  if (typeof TextEncoder !== "undefined") return new TextEncoder().encode(json).length;
  return json.length;
}

export interface TreeValidationInput {
  nodes: readonly SplitNode[];
  sourceKind: SplitSourceKind;
  existingPrimaryId?: string | null;
  includeChildren?: boolean;
  maxNodes?: number;
  maxLayers?: number;
  maxBytes?: number;
}

const STORY_TYPES = new Set(["user_story", "enabler_story"]);

export function validateSplitTree(input: TreeValidationInput): SplitViolation[] {
  const {
    nodes,
    sourceKind,
    existingPrimaryId,
    includeChildren = false,
    maxNodes = SPLIT_LIMITS.maxNodes,
    maxLayers = SPLIT_LIMITS.maxLayers,
    maxBytes = SPLIT_LIMITS.maxBytes,
  } = input;
  const violations: SplitViolation[] = [];
  if (nodes.length === 0) {
    violations.push({ code: "TREE_EMPTY" });
    return violations;
  }
  if (nodes.length > maxNodes) {
    violations.push({ code: "NODE_LIMIT" });
  }
  const appendMode = sourceKind === "story" && !!existingPrimaryId;
  const expectedRootKind = appendMode ? "sub_issue" : nextLayerKind(sourceKind);
  const maxLayer = Math.min(SOURCE_LAYER[sourceKind] + maxLayers, LAYER_OF.sub_issue);
  const byId = new Map(nodes.map((node) => [node.local_id, node]));

  const seenIds = new Set<string>();
  for (const node of nodes) {
    if (!node.local_id) {
      violations.push({ code: "MISSING_LOCAL_ID", field: "local_id" });
    } else if (seenIds.has(node.local_id)) {
      violations.push({ local_id: node.local_id, code: "DUPLICATE_LOCAL_ID", field: "local_id" });
    } else {
      seenIds.add(node.local_id);
    }
    if (!node.fields.title || !node.fields.title.trim()) {
      violations.push({ local_id: node.local_id, code: "TITLE_REQUIRED", field: "title" });
    }
    if (node.kind === "story" && node.fields.type && !STORY_TYPES.has(node.fields.type)) {
      violations.push({ local_id: node.local_id, code: "INVALID_TYPE", field: "type" });
    }
    if (node.fields.owner && node.fields.owner.id && node.fields.owner.type !== "user" && node.fields.owner.type !== "agent") {
      violations.push({ local_id: node.local_id, code: "INVALID_OWNER", field: "owner" });
    }
    if (node.fields.criteria.some((c) => typeof c !== "string")) {
      violations.push({ local_id: node.local_id, code: "INVALID_FIELD", field: "criteria" });
    }
    if (
      node.fields.owner?.type === "agent" &&
      !node.fields.owner.id
    ) {
      violations.push({ local_id: node.local_id, code: "INVALID_FIELD", field: "owner" });
    }
    const layer = LAYER_OF[node.kind];
    if (!layer) {
      violations.push({ local_id: node.local_id, code: "INVALID_KIND", field: "kind" });
      continue;
    }
    if (layer > maxLayer) {
      violations.push({ local_id: node.local_id, code: "LAYER_LIMIT", field: "kind" });
    }
    if (appendMode) {
      if (node.kind !== "sub_issue") {
        violations.push({ local_id: node.local_id, code: "INVALID_ROOT_KIND", field: "kind" });
      }
      if (node.parent_local_id) {
        violations.push({ local_id: node.local_id, code: "INVALID_PARENT", field: "parent_local_id" });
      }
      continue;
    }
    if (!node.parent_local_id) {
      if (node.kind !== expectedRootKind) {
        violations.push({ local_id: node.local_id, code: "INVALID_ROOT_KIND", field: "kind" });
      }
    } else {
      const parent = byId.get(node.parent_local_id);
      if (!parent) {
        violations.push({ local_id: node.local_id, code: "MISSING_PARENT", field: "parent_local_id" });
      } else if (LAYER_OF[node.kind] !== LAYER_OF[parent.kind] + 1) {
        violations.push({ local_id: node.local_id, code: "INVALID_PARENT", field: "parent_local_id" });
      }
    }
    if (node.kind === "sub_issue" && !includeChildren && sourceKind !== "story") {
      violations.push({ local_id: node.local_id, code: "SUB_ISSUE_DISABLED", field: "kind" });
    }
    if (node.kind === "sub_issue" && includeChildren && sourceKind === "story" && !node.parent_local_id) {
      violations.push({ local_id: node.local_id, code: "INVALID_PARENT", field: "parent_local_id" });
    }
  }

  // A story may have at most one primary issue child.
  for (const story of nodes.filter((node) => node.kind === "story")) {
    const issueChildren = nodes.filter(
      (node) => node.parent_local_id === story.local_id && node.kind === "issue",
    );
    if (issueChildren.length > 1) {
      for (const issue of issueChildren.slice(1)) {
        violations.push({ local_id: issue.local_id, code: "PRIMARY_CONFLICT", field: "parent_local_id" });
      }
    }
  }

  // Story source: a new main issue needs exactly one issue root.
  if (sourceKind === "story" && !appendMode) {
    const issueRoots = nodes.filter((node) => !node.parent_local_id && node.kind === "issue");
    if (issueRoots.length > 1) {
      for (const issue of issueRoots.slice(1)) {
        violations.push({ local_id: issue.local_id, code: "PRIMARY_CONFLICT", field: "kind" });
      }
    }
  }

  if (treeSizeBytes(nodes) > maxBytes) {
    violations.push({ code: "TREE_TOO_LARGE" });
  }
  return violations;
}

export function violationsByNode(violations: readonly SplitViolation[]): Record<string, SplitViolation[]> {
  const map: Record<string, SplitViolation[]> = {};
  for (const violation of violations) {
    if (!violation.local_id) continue;
    (map[violation.local_id] ??= []).push(violation);
  }
  return map;
}

export function blockingViolations(violations: readonly SplitViolation[]): SplitViolation[] {
  return violations.filter((violation) => violation.code !== "TREE_EMPTY");
}

export interface NodeFieldChange {
  local_id: string;
  title: string;
  field: keyof SplitFields | "parent_local_id" | "kind";
  before: string;
  after: string;
}

function formatFieldValue(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (Array.isArray(value)) return value.map((item) => formatFieldValue(item)).join(", ");
  if (typeof value === "object") {
    const owner = value as { type?: string; id?: string };
    if (typeof owner.id === "string") return owner.type ? `${owner.type}:${owner.id}` : owner.id;
    return JSON.stringify(value);
  }
  return String(value);
}

const DIFF_FIELDS: Array<keyof SplitFields> = [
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
];

/** Field-level diff between the generated baseline and the current draft. */
export function diffNodes(
  initial: readonly SplitNode[],
  current: readonly SplitNode[],
): { added: SplitNode[]; removed: SplitNode[]; changes: NodeFieldChange[] } {
  const beforeById = new Map(initial.map((node) => [node.local_id, node]));
  const afterById = new Map(current.map((node) => [node.local_id, node]));
  const added = current.filter((node) => !beforeById.has(node.local_id));
  const removed = initial.filter((node) => !afterById.has(node.local_id));
  const changes: NodeFieldChange[] = [];
  for (const node of current) {
    const before = beforeById.get(node.local_id);
    if (!before) continue;
    const title = node.fields.title || before.fields.title;
    if ((before.parent_local_id ?? null) !== (node.parent_local_id ?? null)) {
      changes.push({
        local_id: node.local_id,
        title,
        field: "parent_local_id",
        before: before.parent_local_id ?? "",
        after: node.parent_local_id ?? "",
      });
    }
    for (const field of DIFF_FIELDS) {
      const beforeValue = formatFieldValue(before.fields[field]);
      const afterValue = formatFieldValue(node.fields[field]);
      if (beforeValue !== afterValue) {
        changes.push({ local_id: node.local_id, title, field, before: beforeValue, after: afterValue });
      }
    }
  }
  return { added, removed, changes };
}

export function latestAttempt(batch: Pick<SplitBatch, "attempts">, step?: string) {
  const attempts = step
    ? batch.attempts.filter((attempt) => attempt.step === step)
    : batch.attempts;
  if (attempts.length === 0) return null;
  return [...attempts].sort((a, b) => a.attempt - b.attempt).at(-1) ?? null;
}

export function attemptCountForStep(batch: Pick<SplitBatch, "attempts">, step: string): number {
  return batch.attempts
    .filter((attempt) => attempt.step === step)
    .reduce((max, attempt) => Math.max(max, attempt.attempt), 0);
}

/** The failure that paused generation, if any. */
export function latestFailure(batch: Pick<SplitBatch, "status" | "attempts">) {
  if (batch.status !== "failed") return null;
  const failed = batch.attempts.filter((attempt) => attempt.error_code || attempt.status === "failed");
  if (failed.length === 0) return null;
  return [...failed].sort((a, b) => a.attempt - b.attempt).at(-1) ?? null;
}

export function isPollingStatus(status: string): boolean {
  return status === "generating";
}

/** Stop polling once the batch reaches a terminal state. */
export function isTerminalBatchStatus(status: string): boolean {
  return status === "review" || status === "failed" || status === "committed" || status === "cancelled";
}

export function isEditableBatch(status: string): boolean {
  return status === "review" || status === "failed";
}

/** 2s → 4s → 8s → 10s backoff driven by completed poll count. */
export function nextPollDelay(updateCount: number): number {
  const exponent = Math.max(0, Math.min(updateCount - 1, 10));
  return Math.min(SPLIT_POLL_MIN_MS * 2 ** exponent, SPLIT_POLL_MAX_MS);
}

export type SplitErrorAction = "retry" | "manual" | "refresh" | "relogin" | "reload" | "wait";

export function errorCodeAction(code: string): SplitErrorAction {
  switch (code) {
    case "AGENT_TIMEOUT":
    case "AGENT_FAILED":
    case "AGENT_INVALID_OUTPUT":
    case "RATE_LIMITED":
    case "PORT_UNAVAILABLE":
      return "retry";
    case "BASELINE_CHANGED":
    case "HANDOVER_PENDING":
    case "BASELINE_REQUIRED":
    case "SOLUTION_REQUIRED":
    case "ROLE_UNMAPPED":
    case "ALREADY_LINKED":
    case "REV_CONFLICT":
      return "refresh";
    case "FORBIDDEN":
      return "relogin";
    case "INVALID_TREE":
    case "INVALID_FIELD":
      return "manual";
    case "KEY_REUSED":
      return "reload";
    default:
      return "retry";
  }
}

export function defaultStepsFromOptions(
  sourceKind: SplitSourceKind,
  includeChildren: boolean,
  appendToExisting: boolean,
  serverSteps: Array<{ kind: SplitKind; default_agent_id: string | null; manual_allowed: boolean }>,
): SplitStepConfig[] {
  const byKind = new Map(serverSteps.map((step) => [step.kind, step]));
  return plannedStepKinds(sourceKind, includeChildren, appendToExisting, serverSteps).map((kind) => {
    const planned = byKind.get(kind);
    return {
      kind,
      agent_id: planned ? planned.default_agent_id : null,
      default_agent_id: planned ? planned.default_agent_id : null,
      manual_allowed: planned ? planned.manual_allowed : true,
    };
  });
}

export function stepsEqual(a: readonly SplitStepConfig[], b: readonly SplitStepConfig[]): boolean {
  if (a.length !== b.length) return false;
  return a.every((step, index) => {
    const other = b[index];
    return other && other.kind === step.kind && (other.agent_id ?? null) === (step.agent_id ?? null);
  });
}

export interface PrefillNodeOptions {
  sourceKind: SplitSourceKind;
  includeChildren: boolean;
  appendToExisting: boolean;
  prefill: SplitPrefill | null;
  agentByKind?: Partial<Record<SplitKind, string | null>>;
}

/**
 * Manual start: one prefilled candidate for the first layer the user fills by
 * hand. `origin` records whether an agent produced the baseline.
 */
export function buildManualRootNode(options: PrefillNodeOptions): SplitNode {
  const { sourceKind, appendToExisting, prefill } = options;
  const kind: SplitKind = appendToExisting ? "sub_issue" : nextLayerKind(sourceKind);
  const fields = prefillFields(prefill);
  if (kind === "story" && !fields.type) fields.type = "user_story";
  if (!fields.title) fields.title = "";
  return makeNode(
    kind,
    null,
    fields,
    { origin: "manual", agent_id: null },
    LOCAL_PREFIX[kind] + "1",
  );
}

export function originLabelKey(origin: SplitNodeOrigin | undefined): "ai" | "manual" | "prefill" | "human" {
  if (origin === "ai") return "ai";
  if (origin === "prefill") return "prefill";
  if (origin === "human") return "human";
  return "manual";
}

/** Server-shape nodes (without meta) become editable nodes with provenance. */
export function hydrateNodes(raw: readonly SplitNode[], origin: SplitNodeOrigin = "ai"): SplitNode[] {
  return raw.map((node) => ({
    local_id: node.local_id,
    parent_local_id: node.parent_local_id ?? null,
    kind: node.kind,
    reason: node.reason ?? "",
    fields: emptyFields(node.fields),
    meta: { ...(node.meta ?? {}), origin: node.meta?.origin ?? origin },
  }));
}

export type SplitBlockerFixKind = "review" | "handover" | "baseline" | "template";

const HIDDEN_BLOCKER_CODES = new Set(["FORBIDDEN", "NOT_FOUND", "ROLE_FORBIDDEN"]);

/**
 * Blockers that mean the caller cannot read or address the source. The entry
 * point hides completely on these instead of explaining the denial, so no
 * object id, title or server message leaks across a workspace or tenant.
 */
export function isHiddenSplitBlocker(blocker: Pick<SplitViolation, "code">): boolean {
  return HIDDEN_BLOCKER_CODES.has(blocker.code);
}

export function splitEligibilityHidden(
  blockers: readonly Pick<SplitViolation, "code">[],
): boolean {
  return blockers.some(isHiddenSplitBlocker);
}

/**
 * Where the user can fix a blocker. Only well-known server codes map to a
 * destination; unknown codes fall back to a generic reason without inventing
 * a link.
 */
export function splitBlockerFixKind(
  blocker: Pick<SplitViolation, "code" | "field">,
): SplitBlockerFixKind | null {
  switch (blocker.code) {
    case "NOT_RD_ALLOWED":
      return blocker.field === "template" ? "template" : "review";
    case "HANDOVER_PENDING":
      return "handover";
    case "BASELINE_REQUIRED":
    case "BASELINE_CHANGED":
      return "baseline";
    default:
      return null;
  }
}

/** Unique fix destinations for a blocker list, in a stable display order. */
export function splitBlockerFixKinds(
  blockers: readonly Pick<SplitViolation, "code" | "field">[],
): SplitBlockerFixKind[] {
  const found = new Set<SplitBlockerFixKind>();
  for (const blocker of blockers) {
    const fix = splitBlockerFixKind(blocker);
    if (fix) found.add(fix);
  }
  const order: SplitBlockerFixKind[] = ["review", "handover", "baseline", "template"];
  return order.filter((fix) => found.has(fix));
}
