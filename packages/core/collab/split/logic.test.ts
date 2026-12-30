// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  addChild,
  addSibling,
  allowedStepKinds,
  ancestorsOf,
  attemptCountForStep,
  blockingViolations,
  buildManualRootNode,
  countByKind,
  defaultStepsFromOptions,
  diffNodes,
  emptyFields,
  errorCodeAction,
  hydrateNodes,
  isEditableBatch,
  isPollingStatus,
  isTerminalBatchStatus,
  latestAttempt,
  latestFailure,
  layerOfKind,
  makeNode,
  nextLayerKind,
  nextLocalId,
  nextPollDelay,
  prefillFields,
  removeSubtree,
  reparentNode,
  restoreSubtree,
  rootNodes,
  stepsEqual,
  subtreeCount,
  toTreePayload,
  updateNode,
  validateSplitTree,
  violationsByNode,
} from "./logic";
import type { SplitBatch, SplitNode } from "./types";

function node(
  local_id: string,
  kind: SplitNode["kind"],
  parent_local_id: string | null = null,
  title = `Node ${local_id}`,
): SplitNode {
  return makeNode(
    kind,
    parent_local_id,
    { title, ...(kind === "story" ? { type: "user_story" } : {}) },
    { origin: "ai" },
    local_id,
  );
}

describe("split layer rules", () => {
  it("maps kinds to layers and next layer kinds", () => {
    expect(layerOfKind("epic")).toBe(1);
    expect(layerOfKind("story")).toBe(2);
    expect(layerOfKind("issue")).toBe(3);
    expect(layerOfKind("sub_issue")).toBe(4);
    expect(nextLayerKind("requirement")).toBe("epic");
    expect(nextLayerKind("epic")).toBe("story");
    expect(nextLayerKind("story")).toBe("issue");
  });

  it("limits allowed step kinds by source and append mode", () => {
    expect(allowedStepKinds("requirement")).toEqual(["epic", "story", "issue"]);
    expect(allowedStepKinds("epic")).toEqual(["story", "issue"]);
    expect(allowedStepKinds("story")).toEqual(["issue"]);
    expect(allowedStepKinds("story", true)).toEqual(["sub_issue"]);
  });

  it("builds default steps from server options in layer order", () => {
    const steps = defaultStepsFromOptions("requirement", false, false, [
      { kind: "issue", default_agent_id: "agent-c", manual_allowed: true },
      { kind: "epic", default_agent_id: "agent-a", manual_allowed: true },
    ]);
    expect(steps.map((step) => step.kind)).toEqual(["epic", "story", "issue"]);
    expect(steps[0]?.agent_id).toBe("agent-a");
    expect(steps[1]?.agent_id).toBeNull();
    expect(steps[2]?.agent_id).toBe("agent-c");
    expect(defaultStepsFromOptions("story", true, true, []).map((s) => s.kind)).toEqual([
      "sub_issue",
    ]);
  });

  it("compares step selections", () => {
    const a = [{ kind: "epic" as const, agent_id: "x" }];
    expect(stepsEqual(a, [{ kind: "epic", agent_id: "x" }])).toBe(true);
    expect(stepsEqual(a, [{ kind: "epic", agent_id: null }])).toBe(false);
    expect(stepsEqual(a, [])).toBe(false);
  });
});

describe("split field helpers", () => {
  it("normalizes partial fields", () => {
    const fields = emptyFields({ title: "T", criteria: ["a", 3 as unknown as string], comment: "hi" });
    expect(fields.title).toBe("T");
    expect(fields.criteria).toEqual(["a"]);
    expect(fields.comment).toBe("hi");
    expect(fields.custom).toEqual({});
  });

  it("accepts wrapped and flat prefill shapes", () => {
    expect(prefillFields({ fields: { title: "Wrapped", owner: { type: "agent", id: "a1" } } })).toEqual({
      title: "Wrapped",
      owner: { type: "agent", id: "a1" },
    });
    expect(prefillFields({ title: "Flat", custom: { team: "core" } })).toEqual({
      title: "Flat",
      custom: { team: "core" },
    });
    expect(prefillFields(null)).toEqual({});
  });

  it("creates a manual root node for each source", () => {
    const req = buildManualRootNode({
      sourceKind: "requirement",
      includeChildren: false,
      appendToExisting: false,
      prefill: { fields: { title: "Epic draft", description: "d" } },
    });
    expect(req.local_id).toBe("e1");
    expect(req.kind).toBe("epic");
    expect(req.fields.title).toBe("Epic draft");
    expect(req.meta?.origin).toBe("manual");

    const story = buildManualRootNode({
      sourceKind: "story",
      includeChildren: false,
      appendToExisting: true,
      prefill: null,
    });
    expect(story.kind).toBe("sub_issue");
    expect(story.local_id).toBe("sub1");
  });

  it("hydrates server nodes with provenance meta", () => {
    const hydrated = hydrateNodes([
      { local_id: "e1", parent_local_id: null, kind: "epic", reason: "r", fields: emptyFields({ title: "A" }) },
    ]);
    expect(hydrated[0]?.meta?.origin).toBe("ai");
  });
});

describe("candidate tree editing", () => {
  const base = [
    node("e1", "epic"),
    node("s1", "story", "e1"),
    node("i1", "issue", "s1"),
    node("s2", "story", "e1"),
  ];

  it("allocates local ids per kind prefix", () => {
    expect(nextLocalId([node("e1", "epic"), node("e3", "epic")], "epic")).toBe("e4");
    expect(nextLocalId([], "sub_issue")).toBe("sub1");
  });

  it("finds roots, descendants and ancestors", () => {
    expect(rootNodes(base).map((n) => n.local_id)).toEqual(["e1"]);
    expect(subtreeCount(base, "e1")).toBe(4);
    expect(subtreeCount(base, "s1")).toBe(2);
    expect(ancestorsOf(base, "i1").map((n) => n.local_id)).toEqual(["e1", "s1", "i1"]);
  });

  it("adds siblings and children", () => {
    const withSibling = addSibling(base, base[1]!);
    expect(withSibling.added.kind).toBe("story");
    expect(withSibling.added.parent_local_id).toBe("e1");
    expect(withSibling.added.meta?.origin).toBe("manual");
    expect(withSibling.nodes.map((n) => n.local_id)).toContain("s3");

    const withChild = addChild(base, base[1]!, "issue");
    expect(withChild.added.kind).toBe("issue");
    expect(withChild.added.parent_local_id).toBe("s1");
  });

  it("cascades delete and restores the removed subtree at original indexes", () => {
    const { next, removed } = removeSubtree(base, "s1");
    expect(next.map((n) => n.local_id)).toEqual(["e1", "s2"]);
    expect(removed.entries.map((entry) => entry.node.local_id)).toEqual(["s1", "i1"]);
    const restored = restoreSubtree(next, removed);
    expect(restored.map((n) => n.local_id)).toEqual(["e1", "s1", "i1", "s2"]);
  });

  it("updates node fields and marks edited", () => {
    const next = updateNode(base, "s1", { reason: "manual edit" }, { title: "Edited" });
    const updated = next.find((n) => n.local_id === "s1")!;
    expect(updated.fields.title).toBe("Edited");
    expect(updated.meta?.edited).toBe(true);
    expect(updated.reason).toBe("manual edit");
  });

  it("reparents and flags descendants for review, rejecting cycles", () => {
    const moved = reparentNode(base, "i1", null);
    expect(moved.changed).toBe(true);
    expect(moved.nodes.find((n) => n.local_id === "i1")?.parent_local_id).toBeNull();

    const withGrandchild = addChild(base, base[2]!, "sub_issue").nodes;
    const movedStory = reparentNode(withGrandchild, "s1", "s2");
    expect(movedStory.changed).toBe(true);
    expect(movedStory.nodes.find((n) => n.local_id === "i1")?.meta?.review_required).toBe(true);

    const cycle = reparentNode(withGrandchild, "e1", "i1");
    expect(cycle.changed).toBe(false);
    const self = reparentNode(base, "s1", "s1");
    expect(self.changed).toBe(false);
  });

  it("counts kinds and sorts parents before children", () => {
    expect(countByKind(base)).toEqual({ epic: 1, story: 2, issue: 1, sub_issue: 0 });
    const shuffled = [base[2]!, base[1]!, base[0]!];
    expect(toTreePayload(shuffled).map((n) => n.local_id)).toEqual(["e1", "s1", "i1"]);
  });

  it("strips meta and empty comments from the wire payload", () => {
    const payload = toTreePayload([makeNode("epic", null, { title: "A", comment: "" }, { origin: "ai" }, "e1")]);
    expect(payload[0]).toEqual({
      local_id: "e1",
      parent_local_id: null,
      kind: "epic",
      reason: "",
      fields: {
        title: "A",
        description: "",
        criteria: [],
        type: "",
        priority: "",
        owner: null,
        followers: [],
        solution_refs: [],
        custom: {},
      },
    });
  });
});

describe("tree validation", () => {
  const validTree = [
    node("e1", "epic", null, "Epic"),
    node("s1", "story", "e1", "Story"),
    node("i1", "issue", "s1", "Main issue"),
  ];

  it("accepts a valid layered tree", () => {
    expect(validateSplitTree({ nodes: validTree, sourceKind: "requirement" })).toEqual([]);
  });

  it("flags an empty tree and oversized trees", () => {
    expect(validateSplitTree({ nodes: [], sourceKind: "requirement" })).toEqual([{ code: "TREE_EMPTY" }]);
    const many = Array.from({ length: 3 }, (_, index) => node(`s${index + 1}`, "story", null, "S"));
    const violations = validateSplitTree({
      nodes: many,
      sourceKind: "epic",
      maxNodes: 2,
    });
    expect(violations.map((v) => v.code)).toContain("NODE_LIMIT");
  });

  it("flags missing titles, duplicate ids and wrong root kinds", () => {
    const violations = validateSplitTree({
      nodes: [
        node("s1", "story", null, ""),
        node("s1", "story", null, "Dup"),
        node("i1", "issue", null, "Wrong root"),
      ],
      sourceKind: "requirement",
    });
    const codes = violations.map((v) => v.code);
    expect(codes).toContain("TITLE_REQUIRED");
    expect(codes).toContain("DUPLICATE_LOCAL_ID");
    expect(codes).toContain("INVALID_ROOT_KIND");
  });

  it("flags invalid parent layers, missing parents and multiple primary issues", () => {
    const violations = validateSplitTree({
      nodes: [
        node("e1", "epic", null, "Epic"),
        node("i1", "issue", "e1", "Skipped story"),
        node("s2", "story", "missing", "Orphan"),
        node("s1", "story", "e1", "Story"),
        node("i2", "issue", "s1", "Primary"),
        node("i3", "issue", "s1", "Second primary"),
      ],
      sourceKind: "requirement",
    });
    const codes = violations.map((v) => v.code);
    expect(codes).toContain("INVALID_PARENT");
    expect(codes).toContain("MISSING_PARENT");
    expect(codes).toContain("PRIMARY_CONFLICT");
  });

  it("requires include_children for sub_issues and enforces append mode", () => {
    const withSub = [...validTree, node("sub1", "sub_issue", "i1", "Sub")];
    expect(
      validateSplitTree({ nodes: withSub, sourceKind: "requirement" }).map((v) => v.code),
    ).toContain("SUB_ISSUE_DISABLED");
    expect(
      validateSplitTree({ nodes: withSub, sourceKind: "requirement", includeChildren: true }),
    ).toEqual([]);

    const appendTree = [node("sub1", "sub_issue", null, "Sub")];
    expect(
      validateSplitTree({
        nodes: appendTree,
        sourceKind: "story",
        existingPrimaryId: "issue-1",
        includeChildren: true,
      }),
    ).toEqual([]);
    expect(
      validateSplitTree({ nodes: validTree, sourceKind: "story", existingPrimaryId: "issue-1" }).map(
        (v) => v.code,
      ),
    ).toContain("INVALID_ROOT_KIND");
  });

  it("rejects story types outside the allowed set and malformed owners", () => {
    const bad: SplitNode = {
      ...node("e1", "epic", null, "Epic"),
      fields: { ...emptyFields({ title: "Epic" }), owner: { type: "user", id: "" } },
    };
    expect(
      validateSplitTree({
        nodes: [{ ...node("s1", "story", null, "Story"), fields: emptyFields({ title: "S", type: "bug" }) }],
        sourceKind: "epic",
      }).map((v) => v.code),
    ).toContain("INVALID_TYPE");

    const badOwner: SplitNode = {
      ...node("e1", "epic", null, "Epic"),
      fields: { ...emptyFields({ title: "Epic" }), owner: { type: "agent" as const, id: "" } },
    };
    expect(
      validateSplitTree({ nodes: [bad, badOwner], sourceKind: "requirement" }).map((v) => v.code),
    ).toContain("INVALID_FIELD");
  });

  it("groups violations and separates blocking ones from emptiness", () => {
    const violations = validateSplitTree({
      nodes: [node("e1", "epic", null, "")],
      sourceKind: "requirement",
    });
    expect(violationsByNode(violations).e1?.map((v) => v.code)).toEqual(["TITLE_REQUIRED"]);
    expect(blockingViolations([{ code: "TREE_EMPTY" }])).toEqual([]);
    expect(blockingViolations([{ code: "TREE_EMPTY" }, { code: "TITLE_REQUIRED" }])).toHaveLength(1);
  });
});

describe("diff and progress helpers", () => {
  it("diffs added, removed and changed nodes against the generated baseline", () => {
    const initial = [
      node("e1", "epic", null, "Epic A"),
      node("s1", "story", "e1", "Story A"),
    ];
    const current = [
      updateNode([initial[0]!], "e1", {}, { title: "Epic A edited" })[0]!,
      node("s2", "story", "e1", "Story B"),
    ];
    const diff = diffNodes(initial, current);
    expect(diff.added.map((n) => n.local_id)).toEqual(["s2"]);
    expect(diff.removed.map((n) => n.local_id)).toEqual(["s1"]);
    expect(diff.changes).toHaveLength(1);
    expect(diff.changes[0]).toMatchObject({ local_id: "e1", field: "title", before: "Epic A", after: "Epic A edited" });
  });

  it("tracks attempts, failures and terminal states", () => {
    const batch: Pick<SplitBatch, "attempts" | "status"> = {
      status: "failed",
      attempts: [
        { step: "epic", attempt: 1, status: "failed", error_code: "AGENT_TIMEOUT" },
        { step: "epic", attempt: 2, status: "failed", error_code: "AGENT_FAILED" },
        { step: "story", attempt: 1, status: "succeeded" },
      ],
    };
    expect(latestAttempt(batch, "epic")?.attempt).toBe(2);
    expect(attemptCountForStep(batch, "epic")).toBe(2);
    expect(latestFailure(batch)?.error_code).toBe("AGENT_FAILED");
    expect(latestFailure({ ...batch, status: "review" })).toBeNull();
  });

  it("polls only while generating with 2s..10s backoff", () => {
    expect(isPollingStatus("generating")).toBe(true);
    expect(isPollingStatus("draft")).toBe(false);
    expect(isPollingStatus("review")).toBe(false);
    expect(isTerminalBatchStatus("review")).toBe(true);
    expect(isTerminalBatchStatus("failed")).toBe(true);
    expect(isTerminalBatchStatus("committed")).toBe(true);
    expect(isTerminalBatchStatus("cancelled")).toBe(true);
    expect(isTerminalBatchStatus("generating")).toBe(false);
    expect(isEditableBatch("review")).toBe(true);
    expect(isEditableBatch("failed")).toBe(true);
    expect(isEditableBatch("committed")).toBe(false);
    expect(nextPollDelay(1)).toBe(2000);
    expect(nextPollDelay(2)).toBe(4000);
    expect(nextPollDelay(3)).toBe(8000);
    expect(nextPollDelay(4)).toBe(10000);
    expect(nextPollDelay(20)).toBe(10000);
  });

  it("maps error codes to recovery actions", () => {
    expect(errorCodeAction("AGENT_TIMEOUT")).toBe("retry");
    expect(errorCodeAction("RATE_LIMITED")).toBe("retry");
    expect(errorCodeAction("BASELINE_CHANGED")).toBe("refresh");
    expect(errorCodeAction("REV_CONFLICT")).toBe("refresh");
    expect(errorCodeAction("ALREADY_LINKED")).toBe("refresh");
    expect(errorCodeAction("FORBIDDEN")).toBe("relogin");
    expect(errorCodeAction("INVALID_TREE")).toBe("manual");
    expect(errorCodeAction("KEY_REUSED")).toBe("reload");
  });
});
