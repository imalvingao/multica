import {
  SPLIT_MAX_DEPTH,
  SPLIT_MAX_NODES,
  SPLIT_TREE_MAX_BYTES,
  emptySplitNodeFields,
  isSplitStoryType,
  type SplitExistingItem,
  type SplitKind,
  type SplitNode,
  type SplitNodeFields,
  type SplitSourceKind,
  type SplitStep,
} from "./schema";

/**
 * Client-side candidate tree editing state machine, validation and diff
 * preview for split.v1 (§3.1, §3.3). The server remains the source of truth:
 * every helper here mirrors the contract limits so the UI can preview and
 * disable submission before a round trip.
 */

export interface SplitEditableNode extends SplitNode {
  /** Local-only marker: a parent field changed after this node existed, so the
   *  descendant needs a human re-check ("父字段修改标记后代待复核"). */
  review_pending?: boolean;
  /** Local-only editing metadata; server-derived and never sent on the wire. */
  origin?: string | null;
  attempt_id?: string | null;
  edited?: boolean;
  target_id?: string | null;
}

export interface SplitValidationIssue {
  local_id: string;
  field: string;
  code: string;
}

export interface SplitFieldChange {
  field: string;
  before: string;
  after: string;
}

export interface SplitNodeDiff {
  local_id: string;
  kind: SplitKind;
  title: string;
  changes: SplitFieldChange[];
}

export type SplitDiffRiskCode =
  | "PENDING_REVIEW"
  | "CUSTOM_FIELD"
  | "DUPLICATE_TITLE"
  | "EXISTING_SIMILAR";

export interface SplitDiffRisk {
  local_id: string;
  code: SplitDiffRiskCode;
  field?: string;
}

export interface SplitTreeDiff {
  counts: Record<SplitKind, number>;
  total: number;
  added: Array<{ local_id: string; kind: SplitKind; title: string }>;
  removed: Array<{ local_id: string; kind: SplitKind; title: string }>;
  edited: SplitNodeDiff[];
  unchanged: number;
  existing: SplitExistingItem[];
  risks: SplitDiffRisk[];
}

const KIND_PREFIX: Record<SplitKind, string> = {
  epic: "e",
  story: "s",
  issue: "i",
  sub_issue: "u",
};

/** Next layer kind directly below a source object. Appending execution
 *  sub-issues to a story's existing primary issue roots at sub_issue. */
export function rootKindForSource(
  sourceKind: SplitSourceKind,
  existingPrimaryId?: string | null,
): SplitKind {
  if (sourceKind === "requirement") return "epic";
  if (sourceKind === "epic") return "story";
  return existingPrimaryId ? "sub_issue" : "issue";
}

/** Next layer kind allowed below a node of the given kind. */
export function childKindOf(kind: SplitKind): SplitKind | null {
  if (kind === "epic") return "story";
  if (kind === "story") return "issue";
  if (kind === "issue") return "sub_issue";
  return null;
}

export function splitKindLabelKey(kind: SplitKind): string {
  if (kind === "epic") return "kind.epic";
  if (kind === "story") return "kind.story";
  if (kind === "issue") return "kind.issue";
  return "kind.sub_issue";
}

export function nextLocalId(nodes: Array<{ local_id: string }>, kind: SplitKind): string {
  const prefix = KIND_PREFIX[kind];
  const pattern = new RegExp(`^${prefix}(\\d+)$`);
  let max = 0;
  for (const node of nodes) {
    const match = pattern.exec(node.local_id);
    if (match) {
      const n = Number(match[1]);
      if (Number.isFinite(n) && n > max) max = n;
    }
  }
  let candidate = max + 1;
  const taken = new Set(nodes.map((node) => node.local_id));
  while (taken.has(`${prefix}${candidate}`)) candidate += 1;
  return `${prefix}${candidate}`;
}

export function createSplitNode(
  kind: SplitKind,
  parentLocalId: string | null,
  fields?: Partial<SplitNodeFields>,
): SplitEditableNode {
  return {
    local_id: "",
    parent_local_id: parentLocalId,
    kind,
    reason: "",
    origin: "manual",
    attempt_id: null,
    edited: true,
    target_id: null,
    fields: { ...emptySplitNodeFields(), ...fields },
  };
}

/** Root-level "add" for an empty/non-empty tree (kind derived from the source). */
export function addRootNode(
  nodes: SplitEditableNode[],
  sourceKind: SplitSourceKind,
  fields?: Partial<SplitNodeFields>,
  existingPrimaryId?: string | null,
): { nodes: SplitEditableNode[]; addedId: string } {
  const kind = rootKindForSource(sourceKind, existingPrimaryId);
  const node = createSplitNode(kind, null, fields);
  node.local_id = nextLocalId(nodes, kind);
  return { nodes: [...nodes, node], addedId: node.local_id };
}

export function addSiblingNode(
  nodes: SplitEditableNode[],
  nodeId: string,
  fields?: Partial<SplitNodeFields>,
): { nodes: SplitEditableNode[]; addedId: string } | null {
  const target = nodes.find((node) => node.local_id === nodeId);
  if (!target) return null;
  const node = createSplitNode(target.kind, target.parent_local_id, fields);
  node.local_id = nextLocalId(nodes, target.kind);
  return { nodes: [...nodes, node], addedId: node.local_id };
}

export function addChildNode(
  nodes: SplitEditableNode[],
  parentId: string,
  includeChildren = true,
  fields?: Partial<SplitNodeFields>,
): { nodes: SplitEditableNode[]; addedId: string } | null {
  const parent = nodes.find((node) => node.local_id === parentId);
  if (!parent) return null;
  const kind = childKindOf(parent.kind);
  if (!kind) return null;
  if (kind === "sub_issue" && !includeChildren) return null;
  if (nodes.length >= SPLIT_MAX_NODES) return null;
  const node = createSplitNode(kind, parent.local_id, fields);
  node.local_id = nextLocalId(nodes, kind);
  return { nodes: [...nodes, node], addedId: node.local_id };
}

export function collectSubtreeIds(
  nodes: SplitEditableNode[],
  nodeId: string,
): string[] {
  const childrenByParent = new Map<string | null, SplitEditableNode[]>();
  for (const node of nodes) {
    const list = childrenByParent.get(node.parent_local_id) ?? [];
    list.push(node);
    childrenByParent.set(node.parent_local_id, list);
  }
  const out: string[] = [];
  const walk = (id: string) => {
    out.push(id);
    for (const child of childrenByParent.get(id) ?? []) walk(child.local_id);
  };
  if (nodes.some((node) => node.local_id === nodeId)) walk(nodeId);
  return out;
}

export function countDescendants(nodes: SplitEditableNode[], nodeId: string): number {
  return Math.max(0, collectSubtreeIds(nodes, nodeId).length - 1);
}

/** Remove a node and every descendant; returns the removed ids for the cascade notice. */
export function deleteNodeCascade(
  nodes: SplitEditableNode[],
  nodeId: string,
): { nodes: SplitEditableNode[]; removedIds: string[]; removedCount: number } {
  const removedIds = collectSubtreeIds(nodes, nodeId);
  if (removedIds.length === 0) {
    return { nodes, removedIds: [], removedCount: 0 };
  }
  const removed = new Set(removedIds);
  return {
    nodes: nodes.filter((node) => !removed.has(node.local_id)),
    removedIds,
    removedCount: removedIds.length,
  };
}

/**
 * Update fields on a node and flag every descendant pending review because
 * inherited candidate content may now be stale.
 */
export function updateNodeFields(
  nodes: SplitEditableNode[],
  nodeId: string,
  patch: Partial<SplitNodeFields>,
): SplitEditableNode[] {
  if (!nodes.some((node) => node.local_id === nodeId)) return nodes;
  const descendants = new Set(collectSubtreeIds(nodes, nodeId).slice(1));
  return nodes.map((node) => {
    if (node.local_id === nodeId) {
      return {
        ...node,
        fields: { ...node.fields, ...patch },
        edited: true,
      };
    }
    if (descendants.has(node.local_id)) {
      return { ...node, review_pending: true };
    }
    return node;
  });
}

/** Reparent a node safely (no cycles) and flag its descendants pending review. */
export function updateNodeParent(
  nodes: SplitEditableNode[],
  nodeId: string,
  newParentLocalId: string | null,
): { nodes: SplitEditableNode[]; error?: "NOT_FOUND" | "CYCLE" | "INVALID_PARENT" } {
  const target = nodes.find((node) => node.local_id === nodeId);
  if (!target) return { nodes, error: "NOT_FOUND" };
  if (newParentLocalId !== null) {
    const parent = nodes.find((node) => node.local_id === newParentLocalId);
    if (!parent) return { nodes, error: "INVALID_PARENT" };
    if (newParentLocalId === nodeId) return { nodes, error: "CYCLE" };
    if (collectSubtreeIds(nodes, nodeId).includes(newParentLocalId)) {
      return { nodes, error: "CYCLE" };
    }
    if (childKindOf(parent.kind) !== target.kind) {
      return { nodes, error: "INVALID_PARENT" };
    }
  }
  if (target.parent_local_id === newParentLocalId) return { nodes };
  const descendants = new Set(collectSubtreeIds(nodes, nodeId).slice(1));
  return {
    nodes: nodes.map((node) => {
      if (node.local_id === nodeId) {
        return { ...node, parent_local_id: newParentLocalId, edited: true };
      }
      if (descendants.has(node.local_id)) {
        return { ...node, review_pending: true };
      }
      return node;
    }),
  };
}

/** Human review of a descendant's inherited content clears its pending flag. */
export function markNodeReviewed(
  nodes: SplitEditableNode[],
  nodeId: string,
): SplitEditableNode[] {
  return nodes.map((node) =>
    node.local_id === nodeId && node.review_pending
      ? { ...node, review_pending: false }
      : node,
  );
}

export function toEditableNodes(nodes: SplitNode[]): SplitEditableNode[] {
  return nodes.map((node) => ({ ...node, fields: { ...emptySplitNodeFields(), ...node.fields } }));
}

/** Strip client-only markers before sending the preview tree to the server. */
export function toWireNodes(nodes: SplitEditableNode[]): SplitNode[] {
  return nodes.map((node) => ({
    local_id: node.local_id,
    parent_local_id: node.parent_local_id,
    kind: node.kind,
    reason: node.reason ?? "",
    fields: {
      ...emptySplitNodeFields(),
      ...node.fields,
      custom: { ...(node.fields.custom ?? {}) },
      criteria: [...(node.fields.criteria ?? [])],
      followers: [...(node.fields.followers ?? [])],
      solution_refs: [...(node.fields.solution_refs ?? [])],
    },
  }));
}

export interface FlatTreeNode {
  node: SplitEditableNode;
  depth: number;
}

/** Depth-first ordering used by the left tree pane (depth 1 = root layer). */
export function flattenSplitTree(nodes: SplitEditableNode[]): FlatTreeNode[] {
  const children = new Map<string | null, SplitEditableNode[]>();
  for (const node of nodes) {
    const key = node.parent_local_id ?? null;
    const list = children.get(key) ?? [];
    list.push(node);
    children.set(key, list);
  }
  const out: FlatTreeNode[] = [];
  const seen = new Set<string>();
  const walk = (parentId: string | null, depth: number) => {
    for (const child of children.get(parentId) ?? []) {
      if (seen.has(child.local_id)) continue;
      seen.add(child.local_id);
      out.push({ node: child, depth });
      walk(child.local_id, depth + 1);
    }
  };
  walk(null, 1);
  // Orphans (missing parent) stay visible so the user can repair or delete them.
  for (const node of nodes) {
    if (!seen.has(node.local_id)) {
      out.push({ node, depth: 1 });
      seen.add(node.local_id);
    }
  }
  return out;
}

export function splitTreeDepth(nodes: SplitEditableNode[]): number {
  let depth = 0;
  for (const { depth: d } of flattenSplitTree(nodes)) {
    if (d > depth) depth = d;
  }
  return depth;
}

export function splitTreeByteSize(nodes: SplitNode[]): number {
  const json = JSON.stringify({ nodes: toWireNodes(nodes as SplitEditableNode[]) });
  return typeof TextEncoder !== "undefined"
    ? new TextEncoder().encode(json).length
    : json.length;
}

/**
 * Client-side deterministic digest used only for local dirty detection and
 * mock fixtures. The server `tree_hash` is an opaque value recomputed by the
 * server; never compare this digest with a server `tree_hash`.
 */
export function hashSplitTree(
  nodes: SplitEditableNode[],
  steps?: SplitStep[],
  includeChildren?: boolean,
): string {
  const payload = JSON.stringify({
    nodes: toWireNodes(nodes).map((node) => ({
      local_id: node.local_id,
      parent_local_id: node.parent_local_id,
      kind: node.kind,
      fields: node.fields,
    })),
    steps: steps?.map((step) => ({ kind: step.kind, agent_id: step.agent_id ?? null })),
    include_children: includeChildren,
  });
  // Two independent 32-bit FNV-1a lanes produce a stable 64-hex digest.
  let h1 = 0x811c9dc5;
  let h2 = 0x01000193;
  for (let i = 0; i < payload.length; i += 1) {
    const code = payload.charCodeAt(i);
    h1 ^= code;
    h1 = Math.imul(h1, 0x01000193) >>> 0;
    h2 ^= code + i;
    h2 = Math.imul(h2, 0x85ebca6b) >>> 0;
  }
  const part = (seed: number) => {
    let value = seed;
    let out = "";
    for (let i = 0; i < 8; i += 1) {
      value = Math.imul(value ^ (value >>> 15), 0x2c1b3c6d) >>> 0;
      out += value.toString(16).padStart(8, "0");
    }
    return out;
  };
  const a = part(h1);
  const b = part(h2);
  return (a + b).slice(0, 64);
}

export interface SplitValidationInput {
  nodes: SplitEditableNode[];
  steps: SplitStep[];
  includeChildren: boolean;
  sourceKind: SplitSourceKind;
  /** Present when appending sub-issues to a story's existing primary issue. */
  existingPrimaryId?: string | null;
  /** Confirm requires at least one node; drafts may save an empty tree. */
  requireNonEmpty?: boolean;
}

export function validateSplitTree(input: SplitValidationInput): SplitValidationIssue[] {
  const { nodes, steps, includeChildren, sourceKind, existingPrimaryId } = input;
  const requireNonEmpty = input.requireNonEmpty !== false;
  const issues: SplitValidationIssue[] = [];
  const push = (local_id: string, field: string, code: string) => {
    issues.push({ local_id, field, code });
  };

  if (nodes.length > SPLIT_MAX_NODES) {
    push("", "nodes", "MAX_NODES");
  }
  if (splitTreeByteSize(nodes) > SPLIT_TREE_MAX_BYTES) {
    push("", "nodes", "TREE_TOO_LARGE");
  }
  if (requireNonEmpty && nodes.length === 0) {
    push("", "nodes", "EMPTY_TREE");
  }

  const byId = new Map<string, SplitEditableNode>();
  for (const node of nodes) {
    if (!node.local_id) {
      push("", "local_id", "EMPTY_LOCAL_ID");
      continue;
    }
    if (byId.has(node.local_id)) {
      push(node.local_id, "local_id", "DUPLICATE_LOCAL_ID");
      continue;
    }
    byId.set(node.local_id, node);
  }

  const depthOf = (node: SplitEditableNode): number => {
    let depth = 1;
    let current = node;
    const seen = new Set<string>([node.local_id]);
    while (current.parent_local_id) {
      const parent = byId.get(current.parent_local_id);
      if (!parent) break;
      if (seen.has(parent.local_id)) return Number.POSITIVE_INFINITY;
      seen.add(parent.local_id);
      depth += 1;
      current = parent;
    }
    return depth;
  };

  const rootKind = rootKindForSource(sourceKind, existingPrimaryId);

  for (const node of nodes) {
    const depth = depthOf(node);
    if (!Number.isFinite(depth)) {
      push(node.local_id, "parent_local_id", "INVALID_PARENT");
    } else if (depth > SPLIT_MAX_DEPTH) {
      push(node.local_id, "parent_local_id", "MAX_DEPTH");
    }

    if (node.kind === "sub_issue" && !includeChildren) {
      push(node.local_id, "include_children", "CHILDREN_DISABLED");
    }

    if (node.parent_local_id === null) {
      if (node.kind !== rootKind) {
        push(node.local_id, "kind", "INVALID_KIND");
      }
    } else {
      const parent = byId.get(node.parent_local_id);
      if (!parent) {
        push(node.local_id, "parent_local_id", "INVALID_PARENT");
      } else if (childKindOf(parent.kind) !== node.kind) {
        push(node.local_id, "kind", "INVALID_KIND");
      }
      if (node.kind === "sub_issue" && parent && parent.kind !== "issue") {
        push(node.local_id, "parent_local_id", "INVALID_PARENT");
      }
    }

    if (!node.fields.title || node.fields.title.trim().length === 0) {
      push(node.local_id, "title", "TITLE_REQUIRED");
    }
    if (node.kind === "story" && node.fields.type != null && node.fields.type !== "") {
      if (!isSplitStoryType(node.fields.type)) {
        push(node.local_id, "type", "INVALID_TYPE");
      }
    }
    if (node.fields.owner && !node.fields.owner.id.trim()) {
      push(node.local_id, "owner", "INVALID_OWNER");
    }
  }

  let stepsValid = steps.length > 0;
  if (steps.length === 0) {
    stepsValid = false;
    push("", "steps", "INVALID_STEPS");
  } else {
    const chain: SplitKind[] = [];
    let cursor: SplitKind | null = rootKind;
    while (cursor) {
      chain.push(cursor);
      cursor = childKindOf(cursor);
    }
    const expectedPrefix = chain.slice(0, steps.length);
    if (steps.some((step, index) => step.kind !== expectedPrefix[index])) {
      stepsValid = false;
      push("", "steps", "INVALID_STEPS");
    }
    if (steps.some((step) => step.kind === "sub_issue") && !includeChildren) {
      stepsValid = false;
      push("", "include_children", "CHILDREN_DISABLED");
    }
  }

  // Mirror server semantic completeness (ComputeSplitTreeViolations): every
  // selected layer must be present, every node must belong to a selected
  // layer, and deeper selected layers need children (stories need exactly one
  // primary issue each). Keeps the UI from showing "passed" on a tree the
  // server rejects with INVALID_TREE.
  if (stepsValid && nodes.length > 0) {
    const selected = new Map<SplitKind, number>();
    steps.forEach((step, index) => selected.set(step.kind, index));

    for (const node of nodes) {
      if (!selected.has(node.kind)) {
        push(node.local_id, "kind", "LAYER_INVALID");
      }
    }

    const firstKind = steps[0]!.kind;
    const rootCount = nodes.filter(
      (node) => node.parent_local_id === null && node.kind === firstKind,
    ).length;
    if (firstKind === "issue") {
      if (rootCount === 0) push("", "nodes", "MISSING_PRIMARY");
      else if (rootCount > 1) push("", "nodes", "MULTIPLE_PRIMARY");
    } else if (firstKind === "sub_issue") {
      if (rootCount === 0) push("", "nodes", "MISSING_CHILD");
    } else if (rootCount === 0) {
      push("", "nodes", "MISSING_LAYER");
    }

    for (const node of nodes) {
      const stepIndex = selected.get(node.kind);
      if (stepIndex === undefined || stepIndex + 1 >= steps.length) continue;
      const childKind = steps[stepIndex + 1]!.kind;
      if (childKind === "sub_issue") continue;
      const count = nodes.filter(
        (child) => child.parent_local_id === node.local_id && child.kind === childKind,
      ).length;
      if (childKind === "issue") {
        if (count === 0) push(node.local_id, "nodes", "MISSING_PRIMARY");
        else if (count > 1) push(node.local_id, "nodes", "MULTIPLE_PRIMARY");
      } else if (count === 0) {
        push(node.local_id, "nodes", "MISSING_CHILD");
      }
    }
  }

  return issues;
}

const DIFF_FIELDS: Array<keyof SplitNodeFields> = [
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

function renderFieldValue(fields: SplitNodeFields, field: keyof SplitNodeFields): string {
  const value = fields[field];
  if (value == null) return "";
  if (Array.isArray(value)) return value.join("\n");
  if (typeof value === "string") return value;
  if (field === "owner") {
    const owner = value as { type: string; id: string };
    return `${owner.type}:${owner.id}`;
  }
  if (field === "custom") {
    return JSON.stringify(value);
  }
  return String(value);
}

function emptyCounts(): Record<SplitKind, number> {
  return { epic: 0, story: 0, issue: 0, sub_issue: 0 };
}

/**
 * Compare the current editable tree against the last server-persisted preview
 * tree and summarize counts, added/removed/edited nodes, existing links and
 * review risks for the confirmation step.
 */
export function buildSplitDiff(
  originalNodes: SplitEditableNode[],
  currentNodes: SplitEditableNode[],
  existing: SplitExistingItem[] = [],
): SplitTreeDiff {
  const counts = emptyCounts();
  const originalById = new Map(originalNodes.map((node) => [node.local_id, node]));
  const currentById = new Map(currentNodes.map((node) => [node.local_id, node]));

  const added: SplitTreeDiff["added"] = [];
  const edited: SplitNodeDiff[] = [];
  const risks: SplitDiffRisk[] = [];
  let unchanged = 0;

  for (const node of currentNodes) {
    counts[node.kind] += 1;
    if (node.review_pending) {
      risks.push({ local_id: node.local_id, code: "PENDING_REVIEW" });
    }
    if (node.fields.custom && Object.keys(node.fields.custom).length > 0) {
      risks.push({ local_id: node.local_id, code: "CUSTOM_FIELD", field: "custom" });
    }
    const before = originalById.get(node.local_id);
    if (!before) {
      added.push({ local_id: node.local_id, kind: node.kind, title: node.fields.title });
      continue;
    }
    const changes: SplitFieldChange[] = [];
    for (const field of DIFF_FIELDS) {
      const beforeText = renderFieldValue(before.fields, field);
      const afterText = renderFieldValue(node.fields, field);
      if (beforeText !== afterText) {
        changes.push({ field, before: beforeText, after: afterText });
      }
    }
    if (changes.length > 0) {
      edited.push({
        local_id: node.local_id,
        kind: node.kind,
        title: node.fields.title,
        changes,
      });
    } else {
      unchanged += 1;
    }
  }

  const removed: SplitTreeDiff["removed"] = [];
  for (const node of originalNodes) {
    if (!currentById.has(node.local_id)) {
      removed.push({ local_id: node.local_id, kind: node.kind, title: node.fields.title });
    }
  }

  const seenTitles = new Map<string, string>();
  const existingTitles = new Set(
    existing.map((item) => `${item.kind}:${item.title.trim().toLowerCase()}`),
  );
  for (const node of currentNodes) {
    const key = `${node.kind}:${node.fields.title.trim().toLowerCase()}`;
    if (node.fields.title.trim() && seenTitles.has(key)) {
      risks.push({ local_id: node.local_id, code: "DUPLICATE_TITLE", field: "title" });
    } else if (node.fields.title.trim()) {
      seenTitles.set(key, node.local_id);
    }
    if (node.fields.title.trim() && existingTitles.has(key)) {
      risks.push({ local_id: node.local_id, code: "EXISTING_SIMILAR", field: "title" });
    }
  }

  return {
    counts,
    total: currentNodes.length,
    added,
    removed,
    edited,
    unchanged,
    existing: [...existing],
    risks,
  };
}

export interface SplitTreeEditState {
  nodes: SplitEditableNode[];
  past: SplitEditableNode[][];
  future: SplitEditableNode[][];
}

export type SplitTreeEditAction =
  | {
      type: "add_root";
      sourceKind: SplitSourceKind;
      existingPrimaryId?: string | null;
      defaultFields?: Partial<SplitNodeFields>;
    }
  | { type: "add_sibling"; nodeId: string; defaultFields?: Partial<SplitNodeFields> }
  | {
      type: "add_child";
      nodeId: string;
      includeChildren?: boolean;
      defaultFields?: Partial<SplitNodeFields>;
    }
  | { type: "delete"; nodeId: string }
  | { type: "update_fields"; nodeId: string; patch: Partial<SplitNodeFields> }
  | { type: "update_parent"; nodeId: string; parentLocalId: string | null }
  | { type: "review"; nodeId: string }
  | { type: "replace"; nodes: SplitEditableNode[] };

export interface SplitTreeEditResult {
  state: SplitTreeEditState;
  addedId?: string;
  removedIds?: string[];
  removedCount?: number;
  error?: string;
}

export function createSplitTreeState(nodes: SplitEditableNode[] = []): SplitTreeEditState {
  return { nodes, past: [], future: [] };
}

function pushHistory(state: SplitTreeEditState, nodes: SplitEditableNode[]): SplitTreeEditState {
  return { nodes, past: [...state.past, state.nodes], future: [] };
}

export function applySplitTreeEdit(
  state: SplitTreeEditState,
  action: SplitTreeEditAction,
): SplitTreeEditResult {
  switch (action.type) {
    case "add_root": {
      const result = addRootNode(
        state.nodes,
        action.sourceKind,
        action.defaultFields,
        action.existingPrimaryId,
      );
      return {
        state: pushHistory(state, result.nodes),
        addedId: result.addedId,
      };
    }
    case "add_sibling": {
      const result = addSiblingNode(state.nodes, action.nodeId, action.defaultFields);
      if (!result) return { state, error: "NOT_FOUND" };
      return { state: pushHistory(state, result.nodes), addedId: result.addedId };
    }
    case "add_child": {
      const result = addChildNode(
        state.nodes,
        action.nodeId,
        action.includeChildren ?? true,
        action.defaultFields,
      );
      if (!result) return { state, error: "NOT_ALLOWED" };
      return { state: pushHistory(state, result.nodes), addedId: result.addedId };
    }
    case "delete": {
      const result = deleteNodeCascade(state.nodes, action.nodeId);
      if (result.removedIds.length === 0) return { state, error: "NOT_FOUND" };
      return {
        state: pushHistory(state, result.nodes),
        removedIds: result.removedIds,
        removedCount: result.removedCount,
      };
    }
    case "update_fields": {
      const next = updateNodeFields(state.nodes, action.nodeId, action.patch);
      if (next === state.nodes) return { state, error: "NOT_FOUND" };
      return { state: pushHistory(state, next) };
    }
    case "update_parent": {
      const result = updateNodeParent(state.nodes, action.nodeId, action.parentLocalId);
      if (result.error) return { state, error: result.error };
      if (result.nodes === state.nodes) return { state };
      return { state: pushHistory(state, result.nodes) };
    }
    case "review": {
      return { state: pushHistory(state, markNodeReviewed(state.nodes, action.nodeId)) };
    }
    case "replace": {
      return { state: { nodes: action.nodes, past: [], future: [] } };
    }
    default:
      return { state };
  }
}

export function canUndoSplitTree(state: SplitTreeEditState): boolean {
  return state.past.length > 0;
}

export function undoSplitTreeEdit(state: SplitTreeEditState): SplitTreeEditState {
  if (state.past.length === 0) return state;
  const previous = state.past[state.past.length - 1]!;
  return {
    nodes: previous,
    past: state.past.slice(0, -1),
    future: [state.nodes, ...state.future],
  };
}

export function canRedoSplitTree(state: SplitTreeEditState): boolean {
  return state.future.length > 0;
}

export function redoSplitTreeEdit(state: SplitTreeEditState): SplitTreeEditState {
  if (state.future.length === 0) return state;
  const next = state.future[0]!;
  return {
    nodes: next,
    past: [...state.past, state.nodes],
    future: state.future.slice(1),
  };
}

/** Merge server-reported violations with local preview violations, deduped. */
export function mergeSplitViolations(
  ...groups: SplitValidationIssue[][]
): SplitValidationIssue[] {
  const seen = new Set<string>();
  const out: SplitValidationIssue[] = [];
  for (const group of groups) {
    for (const item of group) {
      const key = `${item.local_id}|${item.field}|${item.code}`;
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(item);
    }
  }
  return out;
}
