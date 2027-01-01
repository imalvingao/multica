// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  SPLIT_FIXTURE_MANUAL_STEPS,
  SPLIT_FIXTURE_SNAPSHOT_HASH,
} from "./mock";
import {
  SPLIT_MAX_NODES,
  emptySplitNodeFields,
  type SplitNode,
  type SplitNodeFields,
  type SplitStep,
} from "./schema";
import {
  addChildNode,
  addRootNode,
  addSiblingNode,
  applySplitTreeEdit,
  buildSplitDiff,
  canRedoSplitTree,
  canUndoSplitTree,
  childKindOf,
  collectSubtreeIds,
  countDescendants,
  createSplitNode,
  createSplitTreeState,
  deleteNodeCascade,
  flattenSplitTree,
  hashSplitTree,
  markNodeReviewed,
  mergeSplitViolations,
  nextLocalId,
  redoSplitTreeEdit,
  rootKindForSource,
  toEditableNodes,
  toWireNodes,
  undoSplitTreeEdit,
  updateNodeFields,
  updateNodeParent,
  validateSplitTree,
  type SplitEditableNode,
} from "./tree";

function fields(partial: Partial<SplitNodeFields> = {}): SplitNodeFields {
  return { ...emptySplitNodeFields(), title: "Node", ...partial };
}

function node(
  local_id: string,
  kind: SplitNode["kind"],
  parent_local_id: string | null,
  partial: Partial<SplitNodeFields> = {},
): SplitEditableNode {
  return {
    local_id,
    parent_local_id,
    kind,
    reason: "",
    fields: fields(partial),
    origin: "manual",
    attempt_id: null,
    edited: false,
    target_id: null,
  };
}

const STEPS: SplitStep[] = SPLIT_FIXTURE_MANUAL_STEPS;

describe("split tree model", () => {
  it("derives root and child kinds per layer", () => {
    expect(rootKindForSource("requirement")).toBe("epic");
    expect(rootKindForSource("epic")).toBe("story");
    expect(rootKindForSource("story")).toBe("issue");
    expect(childKindOf("epic")).toBe("story");
    expect(childKindOf("story")).toBe("issue");
    expect(childKindOf("issue")).toBe("sub_issue");
    expect(childKindOf("sub_issue")).toBeNull();
  });

  it("roots execution sub-issues at sub_issue when appending to an existing primary", () => {
    expect(rootKindForSource("story", "80000000-0000-4000-8000-000000000001")).toBe("sub_issue");
    const result = applySplitTreeEdit(createSplitTreeState([]), {
      type: "add_root",
      sourceKind: "story",
      existingPrimaryId: "80000000-0000-4000-8000-000000000001",
    });
    expect(result.state.nodes[0]?.kind).toBe("sub_issue");
    const issues = validateSplitTree({
      nodes: result.state.nodes.map((item) => ({
        ...item,
        fields: { ...item.fields, title: "Follow-up" },
      })),
      steps: [{ kind: "sub_issue", agent_id: null }],
      includeChildren: true,
      sourceKind: "story",
      existingPrimaryId: "80000000-0000-4000-8000-000000000001",
    });
    expect(issues).toEqual([]);
  });

  it("allocates monotonic local ids per kind", () => {
    const nodes = [node("e1", "epic", null), node("e3", "epic", null)];
    expect(nextLocalId(nodes, "epic")).toBe("e4");
    expect(nextLocalId(nodes, "story")).toBe("s1");
    expect(nextLocalId([node("s1", "story", "e1"), node("s2", "story", "e1")], "story")).toBe("s3");
  });

  it("adds a root node for an empty tree", () => {
    const { nodes, addedId } = addRootNode([], "requirement");
    expect(addedId).toBe("e1");
    expect(nodes).toHaveLength(1);
    expect(nodes[0]?.kind).toBe("epic");
    expect(nodes[0]?.parent_local_id).toBeNull();
  });

  it("adds siblings at the same parent and kind", () => {
    const base = [node("e1", "epic", null)];
    const result = addSiblingNode(base, "e1");
    expect(result).not.toBeNull();
    expect(result?.addedId).toBe("e2");
    expect(result?.nodes[1]).toMatchObject({ local_id: "e2", kind: "epic", parent_local_id: null });
    expect(addSiblingNode(base, "missing")).toBeNull();
  });

  it("adds children only for the next layer and gates sub_issue on include_children", () => {
    const epic = node("e1", "epic", null);
    const child = addChildNode([epic], "e1");
    expect(child?.addedId).toBe("s1");
    expect(child?.nodes[1]).toMatchObject({ kind: "story", parent_local_id: "e1" });

    const story = node("s1", "story", "e1");
    const issue = addChildNode([epic, story], "s1");
    expect(issue?.nodes[2]).toMatchObject({ kind: "issue", parent_local_id: "s1" });

    const issueNode = node("i1", "issue", "s1");
    const tree = [epic, story, issueNode];
    expect(addChildNode(tree, "i1", false)).toBeNull();
    const sub = addChildNode(tree, "i1", true);
    expect(sub?.nodes[3]).toMatchObject({ kind: "sub_issue", parent_local_id: "i1" });

    const subNode = node("u1", "sub_issue", "i1");
    expect(addChildNode([...tree, subNode], "u1", true)).toBeNull();
  });

  it("rejects adding beyond the node limit", () => {
    const many = Array.from({ length: SPLIT_MAX_NODES }, (_, index) =>
      node(`e${index + 1}`, "epic", null),
    );
    expect(addChildNode(many, "e1")).toBeNull();
  });

  it("deletes a subtree in cascade and reports the count", () => {
    const tree = [
      node("e1", "epic", null),
      node("s1", "story", "e1"),
      node("i1", "issue", "s1"),
      node("s2", "story", "e1"),
      node("e2", "epic", null),
    ];
    expect(collectSubtreeIds(tree, "e1")).toEqual(["e1", "s1", "i1", "s2"]);
    expect(countDescendants(tree, "e1")).toBe(3);
    const removed = deleteNodeCascade(tree, "e1");
    expect(removed.removedIds).toEqual(["e1", "s1", "i1", "s2"]);
    expect(removed.removedCount).toBe(4);
    expect(removed.nodes.map((item) => item.local_id)).toEqual(["e2"]);

    const leaf = deleteNodeCascade(tree, "i1");
    expect(leaf.removedCount).toBe(1);
    expect(leaf.nodes.map((item) => item.local_id)).toEqual(["e1", "s1", "s2", "e2"]);
    expect(deleteNodeCascade(tree, "missing").removedCount).toBe(0);
  });

  it("marks descendants pending review when a parent field changes", () => {
    const tree = [
      node("e1", "epic", null),
      node("s1", "story", "e1"),
      node("i1", "issue", "s1"),
      node("e2", "epic", null),
    ];
    const next = updateNodeFields(tree, "e1", { title: "Renamed epic" });
    expect(next.find((item) => item.local_id === "e1")?.edited).toBe(true);
    expect(next.find((item) => item.local_id === "e1")?.fields.title).toBe("Renamed epic");
    expect(next.find((item) => item.local_id === "s1")?.review_pending).toBe(true);
    expect(next.find((item) => item.local_id === "i1")?.review_pending).toBe(true);
    expect(next.find((item) => item.local_id === "e2")?.review_pending).toBeUndefined();

    const reviewed = markNodeReviewed(next, "s1");
    expect(reviewed.find((item) => item.local_id === "s1")?.review_pending).toBe(false);
    expect(reviewed.find((item) => item.local_id === "i1")?.review_pending).toBe(true);
    expect(updateNodeFields(tree, "missing", { title: "x" })).toBe(tree);
  });

  it("reparents safely, validating kind and rejecting cycles", () => {
    const tree = [
      node("e1", "epic", null),
      node("e2", "epic", null),
      node("s1", "story", "e1"),
      node("i1", "issue", "s1"),
      node("s2", "story", null),
    ];
    const moved = updateNodeParent(tree, "s1", "e2");
    expect(moved.error).toBeUndefined();
    expect(moved.nodes.find((item) => item.local_id === "s1")?.parent_local_id).toBe("e2");
    expect(moved.nodes.find((item) => item.local_id === "i1")?.review_pending).toBe(true);

    const rootToParent = updateNodeParent(tree, "s2", "e1");
    expect(rootToParent.error).toBeUndefined();
    expect(rootToParent.nodes.find((item) => item.local_id === "s2")?.parent_local_id).toBe("e1");

    expect(updateNodeParent(tree, "s1", "i1").error).toBe("CYCLE");
    expect(updateNodeParent(tree, "s1", "s1").error).toBe("CYCLE");
    expect(updateNodeParent(tree, "s1", "s2").error).toBe("INVALID_PARENT");
    expect(updateNodeParent(tree, "e1", "e2").error).toBe("INVALID_PARENT");
    expect(updateNodeParent(tree, "missing", "e1").error).toBe("NOT_FOUND");
    expect(updateNodeParent(tree, "s1", "missing").error).toBe("INVALID_PARENT");
  });

  it("tracks undo/redo history across add, edit, and delete", () => {
    let state = createSplitTreeState([]);
    expect(canUndoSplitTree(state)).toBe(false);
    expect(canRedoSplitTree(state)).toBe(false);

    let result = applySplitTreeEdit(state, { type: "add_root", sourceKind: "requirement" });
    state = result.state;
    expect(result.addedId).toBe("e1");
    result = applySplitTreeEdit(state, { type: "add_child", nodeId: "e1" });
    state = result.state;
    expect(result.addedId).toBe("s1");

    result = applySplitTreeEdit(state, { type: "delete", nodeId: "s1" });
    state = result.state;
    expect(result.removedCount).toBe(1);
    expect(state.nodes.map((item) => item.local_id)).toEqual(["e1"]);

    state = undoSplitTreeEdit(state);
    expect(state.nodes.map((item) => item.local_id)).toEqual(["e1", "s1"]);
    expect(canRedoSplitTree(state)).toBe(true);
    state = redoSplitTreeEdit(state);
    expect(state.nodes.map((item) => item.local_id)).toEqual(["e1"]);

    // A new edit clears the redo stack.
    state = undoSplitTreeEdit(state);
    state = applySplitTreeEdit(state, { type: "add_sibling", nodeId: "e1" }).state;
    expect(canRedoSplitTree(state)).toBe(false);

    expect(applySplitTreeEdit(state, { type: "delete", nodeId: "missing" }).error).toBe("NOT_FOUND");
    expect(applySplitTreeEdit(state, { type: "update_fields", nodeId: "missing", patch: { title: "x" } }).error).toBe("NOT_FOUND");
    expect(applySplitTreeEdit(state, { type: "add_child", nodeId: "missing" }).error).toBe("NOT_ALLOWED");
    expect(applySplitTreeEdit(state, { type: "update_parent", nodeId: "e2", parentLocalId: "s1" }).error).toBe("INVALID_PARENT");
  });
});

describe("split tree validation", () => {
  const base = (): SplitEditableNode[] => [
    node("e1", "epic", null, { title: "Epic" }),
    node("s1", "story", "e1", { title: "Story", type: "user_story" }),
  ];

  it("accepts a valid tree and flags incomplete selected layers", () => {
    expect(
      validateSplitTree({
        nodes: base(),
        steps: STEPS.slice(0, 2),
        includeChildren: false,
        sourceKind: "requirement",
      }),
    ).toEqual([]);
    const missingPrimary = validateSplitTree({
      nodes: base(),
      steps: STEPS,
      includeChildren: false,
      sourceKind: "requirement",
    });
    expect(missingPrimary).toContainEqual({
      local_id: "s1",
      field: "nodes",
      code: "MISSING_PRIMARY",
    });
  });

  it("requires a non-empty tree on confirm but allows empty drafts", () => {
    const confirm = validateSplitTree({ nodes: [], steps: STEPS, includeChildren: false, sourceKind: "requirement" });
    expect(confirm.map((issue) => issue.code)).toContain("EMPTY_TREE");
    const draft = validateSplitTree({
      nodes: [],
      steps: STEPS,
      includeChildren: false,
      sourceKind: "requirement",
      requireNonEmpty: false,
    });
    expect(draft).toEqual([]);
  });

  it("reports title, kind, parent and duplicate problems with local ids", () => {
    const issues = validateSplitTree({
      nodes: [
        node("e1", "epic", null, { title: "  " }),
        node("s1", "story", "missing", { title: "Story" }),
        node("s2", "issue", "e1", { title: "Wrong kind" }),
        node("s3", "story", "e1", { title: "Story", type: "invalid_type" }),
        node("s3", "story", "e1", { title: "Dup" }),
      ],
      steps: STEPS,
      includeChildren: false,
      sourceKind: "requirement",
    });
    const codes = issues.map((issue) => `${issue.local_id}:${issue.code}`);
    expect(codes).toContain("e1:TITLE_REQUIRED");
    expect(codes).toContain("s1:INVALID_PARENT");
    expect(codes).toContain("s2:INVALID_KIND");
    expect(codes).toContain("s3:INVALID_TYPE");
    expect(codes).toContain("s3:DUPLICATE_LOCAL_ID");
  });

  it("rejects sub_issue nodes when include_children is off", () => {
    const tree = [
      node("e1", "epic", null),
      node("s1", "story", "e1"),
      node("i1", "issue", "s1"),
      node("u1", "sub_issue", "i1"),
    ];
    const issues = validateSplitTree({ nodes: tree, steps: STEPS, includeChildren: false, sourceKind: "requirement" });
    expect(issues.some((issue) => issue.local_id === "u1" && issue.code === "CHILDREN_DISABLED")).toBe(true);
  });

  it("flags more than one primary issue under the same story", () => {
    const tree = [
      node("e1", "epic", null),
      node("s1", "story", "e1"),
      node("i1", "issue", "s1"),
      node("i2", "issue", "s1"),
    ];
    const issues = validateSplitTree({ nodes: tree, steps: STEPS, includeChildren: false, sourceKind: "requirement" });
    expect(issues.some((issue) => issue.local_id === "s1" && issue.code === "MULTIPLE_PRIMARY")).toBe(true);
  });

  it("flags invalid owner and invalid step chain", () => {
    const tree = [
      node("e1", "epic", null, { owner: { type: "user", id: " " } }),
    ];
    const issues = validateSplitTree({
      nodes: tree,
      steps: [{ kind: "story", agent_id: null }],
      includeChildren: false,
      sourceKind: "requirement",
    });
    expect(issues.map((issue) => issue.code)).toContain("INVALID_OWNER");
    expect(issues.map((issue) => issue.code)).toContain("INVALID_STEPS");
    expect(validateSplitTree({ nodes: tree, steps: [], includeChildren: false, sourceKind: "requirement" }).map((issue) => issue.code)).toContain("INVALID_STEPS");
  });

  it("flags a root kind that does not match the source layer", () => {
    const issues = validateSplitTree({
      nodes: [node("s1", "story", null)],
      steps: STEPS,
      includeChildren: false,
      sourceKind: "requirement",
    });
    expect(issues.some((issue) => issue.local_id === "s1" && issue.code === "INVALID_KIND")).toBe(true);
  });

  it("merges server and local violations without duplicates", () => {
    const merged = mergeSplitViolations(
      [{ local_id: "e1", field: "title", code: "TITLE_REQUIRED" }],
      [{ local_id: "e1", field: "title", code: "TITLE_REQUIRED" }, { local_id: "s1", field: "type", code: "INVALID_TYPE" }],
    );
    expect(merged).toHaveLength(2);
  });
});

describe("split tree diff and hashing", () => {
  it("summarizes counts, added, removed, edited fields and risks", () => {
    const original = [
      node("e1", "epic", null, { title: "Epic" }),
      node("s1", "story", "e1", { title: "Story" }),
      node("i1", "issue", "s1", { title: "Removed issue" }),
    ];
    const current = [
      node("e1", "epic", null, { title: "Epic" }),
      { ...node("s1", "story", "e1", { title: "Story renamed", custom: { key: "v" } }), review_pending: true },
      node("i2", "issue", "s1", { title: "Added issue" }),
      node("s2", "story", "e1", { title: "Story renamed" }),
    ];
    const diff = buildSplitDiff(original, current, [
      { kind: "story", id: "seed-1", title: "Story renamed", code: null, status: null, source: null },
    ]);
    expect(diff.counts).toEqual({ epic: 1, story: 2, issue: 1, sub_issue: 0 });
    expect(diff.total).toBe(4);
    expect(diff.added.map((item) => item.local_id)).toEqual(["i2", "s2"]);
    expect(diff.removed.map((item) => item.local_id)).toEqual(["i1"]);
    expect(diff.edited).toHaveLength(1);
    expect(diff.edited[0]?.changes.some((change) => change.field === "title" && change.after === "Story renamed")).toBe(true);
    expect(diff.unchanged).toBe(1);
    expect(diff.existing).toHaveLength(1);
    const riskCodes = diff.risks.map((risk) => `${risk.local_id}:${risk.code}`);
    expect(riskCodes).toContain("s1:PENDING_REVIEW");
    expect(riskCodes).toContain("s1:CUSTOM_FIELD");
    expect(riskCodes).toContain("s2:EXISTING_SIMILAR");
    expect(riskCodes).toContain("s2:DUPLICATE_TITLE");
  });

  it("hashes deterministically and ignores client-only review_pending", () => {
    const nodes = [node("e1", "epic", null, { title: "Epic" }), node("s1", "story", "e1", { title: "Story" })];
    const pending = nodes.map((item, index) => (index === 1 ? { ...item, review_pending: true } : item));
    const a = hashSplitTree(nodes, STEPS, false);
    const b = hashSplitTree(pending, STEPS, false);
    expect(a).toMatch(/^[0-9a-f]{64}$/);
    expect(a).toBe(b);
    const changed = [node("e1", "epic", null, { title: "Epic 2" }), nodes[1]!];
    expect(hashSplitTree(changed, STEPS, false)).not.toBe(a);
    expect(hashSplitTree(nodes, STEPS, true)).not.toBe(a);
  });

  it("strips review_pending and clones arrays in wire nodes", () => {
    const original = node("s1", "story", "e1", { criteria: ["a"], followers: ["u1"] });
    const withPending: SplitEditableNode = { ...original, review_pending: true };
    const wire = toWireNodes([withPending]);
    expect(wire[0]).not.toHaveProperty("review_pending");
    expect(wire[0]).not.toHaveProperty("origin");
    expect(wire[0]).not.toHaveProperty("attempt_id");
    expect(wire[0]).not.toHaveProperty("edited");
    expect(wire[0]).not.toHaveProperty("target_id");
    expect(Object.keys(wire[0] ?? {}).sort()).toEqual([
      "fields",
      "kind",
      "local_id",
      "parent_local_id",
      "reason",
    ]);
    expect(wire[0]?.fields.criteria).not.toBe(original.fields.criteria);
    expect(toEditableNodes(wire)[0]?.fields.title).toBe("Node");
  });

  it("flattens depth-first and keeps orphan nodes visible", () => {
    const tree = [
      node("e1", "epic", null),
      node("s1", "story", "e1"),
      node("i1", "issue", "s1"),
      node("e2", "epic", null),
      node("orphan", "story", "gone"),
    ];
    const flat = flattenSplitTree(tree);
    expect(flat.map(({ node: item, depth }) => `${item.local_id}:${depth}`)).toEqual([
      "e1:1",
      "s1:2",
      "i1:3",
      "e2:1",
      "orphan:1",
    ]);
  });

  it("keeps fixture snapshot hash as a stable sample value", () => {
    expect(SPLIT_FIXTURE_SNAPSHOT_HASH).toMatch(/^[0-9a-f]{64}$/);
    expect(createSplitNode("epic", null).origin).toBe("manual");
  });
});
