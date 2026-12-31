// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import { ApiError, setApiInstance } from "../../api";
import { collabSplitApi } from "./api";
import { splitErrorCode } from "./errors";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_SNAPSHOT_HASH,
  createSplitMockServer,
  type MockSplitServer,
} from "./mock";
import {
  buildSplitSolutionLock,
  detectSplitSolutionConflict,
  isSplitSolutionType,
  remapSplitSolutionNodes,
  remapSplitSolutionRefs,
  resolveSolutionRefs,
  sourceLocksSolutions,
  splitSolutionChangeField,
  type SplitSolutionVersionInfo,
} from "./solution-lock";
import { createSplitNode, toWireNodes, type SplitEditableNode } from "./tree";

const PRODUCT_V1 = "61000000-0000-4000-8000-000000000001";
const PRODUCT_V2 = "61000000-0000-4000-8000-000000000002";
const TECH_V1 = "62000000-0000-4000-8000-000000000001";
const TECH_V2 = "62000000-0000-4000-8000-000000000002";
const BASELINE_V2 = "21000000-0000-4000-8000-000000000002";

const VERSIONS: SplitSolutionVersionInfo[] = [
  {
    id: PRODUCT_V1,
    type: "product",
    no: "P1",
    tag: "Initial",
    active: false,
    stale: true,
    staleReason: "Superseded by P2",
    state: "inactive",
  },
  { id: PRODUCT_V2, type: "product", no: "P2", tag: "Refined", active: true, stale: false, state: "active" },
  {
    id: TECH_V1,
    type: "tech",
    no: "T1",
    tag: "Initial",
    active: false,
    stale: true,
    staleReason: "Superseded by T2",
    state: "inactive",
  },
  { id: TECH_V2, type: "tech", no: "T2", tag: "Hardened", active: true, stale: false, state: "active" },
];

function story(localId: string, solutionRefs: string[]): SplitEditableNode {
  return {
    ...createSplitNode("story", null, {
      title: `Story ${localId}`,
      type: "user_story",
      solution_refs: solutionRefs,
    }),
    local_id: localId,
  };
}

function epic(localId: string, solutionRefs: string[]): SplitEditableNode {
  return {
    ...createSplitNode("epic", null, {
      title: `Epic ${localId}`,
      solution_refs: solutionRefs,
    }),
    local_id: localId,
  };
}

describe("split solution lock core", () => {
  it("recognizes solution types and solution-locking sources", () => {
    expect(isSplitSolutionType("product")).toBe(true);
    expect(isSplitSolutionType("tech")).toBe(true);
    expect(isSplitSolutionType("other")).toBe(false);
    expect(sourceLocksSolutions("epic")).toBe(true);
    expect(sourceLocksSolutions("requirement")).toBe(false);
    expect(sourceLocksSolutions("story")).toBe(false);
  });

  it("resolves locked refs and keeps stale or unknown references readable", () => {
    const resolved = resolveSolutionRefs([TECH_V1, PRODUCT_V1, TECH_V1, "missing-id"], VERSIONS);
    expect(resolved.map((ref) => ref.id)).toEqual([TECH_V1, PRODUCT_V1, "missing-id"]);
    expect(resolved[0]).toMatchObject({
      type: "tech",
      no: "T1",
      tag: "Initial",
      active: false,
      stale: true,
      staleReason: "Superseded by T2",
      resolved: true,
    });
    expect(resolved[1]).toMatchObject({ type: "product", no: "P1", stale: true, resolved: true });
    expect(resolved[2]).toMatchObject({
      type: null,
      no: null,
      active: false,
      stale: false,
      resolved: false,
    });
  });

  it("builds a lock from explicit refs or falls back to the active versions", () => {
    const explicit = buildSplitSolutionLock({
      snapshotHash: "hash-1",
      baselineId: "base-1",
      refs: [PRODUCT_V1, TECH_V1],
      versions: VERSIONS,
    });
    expect(explicit.snapshotHash).toBe("hash-1");
    expect(explicit.baselineId).toBe("base-1");
    expect(explicit.refs).toEqual([PRODUCT_V1, TECH_V1]);
    expect(explicit.resolvedRefs.map((ref) => ref.no)).toEqual(["P1", "T1"]);
    expect(explicit.activeVersions.product?.id).toBe(PRODUCT_V2);
    expect(explicit.activeVersions.tech?.id).toBe(TECH_V2);

    const fallback = buildSplitSolutionLock({ versions: VERSIONS });
    expect(fallback.refs).toEqual([PRODUCT_V2, TECH_V2]);
    expect(fallback.resolvedRefs.every((ref) => ref.active && !ref.stale)).toBe(true);

    const empty = buildSplitSolutionLock({ versions: [] });
    expect(empty.refs).toEqual([]);
    expect(empty.resolvedRefs).toEqual([]);
    expect(empty.activeVersions).toEqual({ product: null, tech: null });
  });

  it("returns no conflict while the draft and current snapshot hashes match", () => {
    expect(
      detectSplitSolutionConflict({
        draftSnapshotHash: "same",
        currentSnapshotHash: "same",
        draftRefs: [PRODUCT_V1, TECH_V1],
        currentRefs: [PRODUCT_V1, TECH_V1],
        versions: VERSIONS,
      }),
    ).toBeNull();
  });

  it("detects product and tech version changes and maps old refs to the current active versions", () => {
    const conflict = detectSplitSolutionConflict({
      draftSnapshotHash: "hash-v1",
      currentSnapshotHash: "hash-v2",
      draftRefs: [PRODUCT_V1, TECH_V1],
      currentRefs: [PRODUCT_V2, TECH_V2],
      draftBaselineId: SPLIT_FIXTURE_IDS.baseline,
      currentBaselineId: SPLIT_FIXTURE_IDS.baseline,
      versions: VERSIONS,
    });
    expect(conflict).not.toBeNull();
    expect(conflict!.refMap).toEqual({ [PRODUCT_V1]: PRODUCT_V2, [TECH_V1]: TECH_V2 });
    expect(conflict!.currentActiveRefs).toEqual([PRODUCT_V2, TECH_V2]);

    const solutionChanges = conflict!.changes.filter((change) => change.kind === "solution");
    expect(solutionChanges).toHaveLength(2);
    expect(solutionChanges[0]).toMatchObject({
      type: "product",
      before: { id: PRODUCT_V1, no: "P1", stale: true, resolved: true },
      after: { id: PRODUCT_V2, no: "P2", active: true },
    });
    expect(solutionChanges[1]).toMatchObject({
      type: "tech",
      before: { id: TECH_V1, no: "T1", stale: true, resolved: true },
      after: { id: TECH_V2, no: "T2", active: true },
    });
    // Old references resolved from the full catalog stay readable.
    expect(conflict!.draftRefs.map((ref) => ref.no)).toEqual(["P1", "T1"]);
    expect(conflict!.currentRefs.map((ref) => ref.no)).toEqual(["P2", "T2"]);
    expect(splitSolutionChangeField(solutionChanges[0]!)).toBe("product");
    expect(splitSolutionChangeField(solutionChanges[1]!)).toBe("tech");
  });

  it("reports only the changed type when one solution version moved", () => {
    const conflict = detectSplitSolutionConflict({
      draftSnapshotHash: "hash-v1",
      currentSnapshotHash: "hash-v2",
      draftRefs: [PRODUCT_V1, TECH_V2],
      currentRefs: [PRODUCT_V2, TECH_V2],
      versions: VERSIONS,
    });
    expect(conflict!.refMap).toEqual({ [PRODUCT_V1]: PRODUCT_V2 });
    expect(conflict!.changes).toHaveLength(1);
    expect(conflict!.changes[0]).toMatchObject({ kind: "solution", type: "product" });
    expect(conflict!.draftRefs.find((ref) => ref.id === TECH_V2)).toMatchObject({
      active: true,
      resolved: true,
    });
  });

  it("surfaces baseline and snapshot-only changes", () => {
    const baseline = detectSplitSolutionConflict({
      draftSnapshotHash: "hash-v1",
      currentSnapshotHash: "hash-v2",
      draftRefs: [PRODUCT_V2, TECH_V2],
      currentRefs: [PRODUCT_V2, TECH_V2],
      draftBaselineId: SPLIT_FIXTURE_IDS.baseline,
      currentBaselineId: BASELINE_V2,
      versions: VERSIONS,
    });
    expect(baseline!.changes).toEqual([
      {
        kind: "baseline",
        type: null,
        before: null,
        after: null,
        beforeText: SPLIT_FIXTURE_IDS.baseline,
        afterText: BASELINE_V2,
      },
    ]);
    expect(baseline!.refMap).toEqual({});

    const snapshotOnly = detectSplitSolutionConflict({
      draftSnapshotHash: "hash-v1",
      currentSnapshotHash: "hash-v2",
      draftRefs: [PRODUCT_V2, TECH_V2],
      currentRefs: [PRODUCT_V2, TECH_V2],
      draftBaselineId: SPLIT_FIXTURE_IDS.baseline,
      currentBaselineId: SPLIT_FIXTURE_IDS.baseline,
      versions: VERSIONS,
    });
    expect(snapshotOnly!.changes).toHaveLength(1);
    expect(snapshotOnly!.changes[0]).toMatchObject({
      kind: "snapshot",
      beforeText: "hash-v1",
      afterText: "hash-v2",
    });
    expect(splitSolutionChangeField(snapshotOnly!.changes[0]!)).toBe("snapshot");
  });

  it("surfaces a removed active version even when the draft ref is not marked stale", () => {
    const versions: SplitSolutionVersionInfo[] = [
      { id: PRODUCT_V1, type: "product", no: "P1", active: false, stale: false, state: "inactive" },
      { id: TECH_V1, type: "tech", no: "T1", active: true, stale: false, state: "active" },
    ];
    const conflict = detectSplitSolutionConflict({
      draftSnapshotHash: "h1",
      currentSnapshotHash: "h2",
      draftRefs: [PRODUCT_V1, TECH_V1],
      currentRefs: [TECH_V1],
      versions,
    });
    expect(conflict!.changes).toEqual([
      {
        kind: "solution",
        type: "product",
        before: expect.objectContaining({ id: PRODUCT_V1, resolved: true, active: false }),
        after: null,
        beforeText: PRODUCT_V1,
        afterText: "",
      },
    ]);
    expect(conflict!.currentActiveRefs).toEqual([TECH_V1]);
  });

  it("remaps refs and story nodes without mutating the input tree", () => {
    expect(
      remapSplitSolutionRefs([PRODUCT_V1, TECH_V1, PRODUCT_V1, "unknown"], {
        [PRODUCT_V1]: PRODUCT_V2,
        [TECH_V1]: TECH_V2,
      }),
    ).toEqual([PRODUCT_V2, TECH_V2, "unknown"]);

    const nodes = [
      epic("e1", [PRODUCT_V1]),
      story("s1", [PRODUCT_V1, TECH_V1]),
      story("s2", [TECH_V1]),
      story("s3", []),
      epic("e2", [PRODUCT_V2]),
    ];
    const remapped = remapSplitSolutionNodes(nodes, {
      refMap: { [PRODUCT_V1]: PRODUCT_V2, [TECH_V1]: TECH_V2 },
      currentActiveRefs: [PRODUCT_V2, TECH_V2],
      versions: VERSIONS,
    });
    expect(remapped.map((node) => node.fields.solution_refs)).toEqual([
      [PRODUCT_V2],
      [PRODUCT_V2, TECH_V2],
      [TECH_V2, PRODUCT_V2],
      [PRODUCT_V2, TECH_V2],
      [PRODUCT_V2],
    ]);
    // Input nodes are untouched and unchanged nodes keep their identity.
    expect(nodes[1]!.fields.solution_refs).toEqual([PRODUCT_V1, TECH_V1]);
    expect(remapped[0]).not.toBe(nodes[0]);
    expect(remapped[2]).not.toBe(nodes[2]);
    expect(remapped[2]!.local_id).toBe("s2");
    expect(remapped[4]).toBe(nodes[4]);

    const noFill = remapSplitSolutionNodes([story("s3", [])], {
      refMap: {},
      currentActiveRefs: [PRODUCT_V2, TECH_V2],
      versions: VERSIONS,
      fillMissing: false,
    });
    expect(noFill[0]!.fields.solution_refs).toEqual([]);
  });
});

describe("split mock snapshot rotation (B2 contract substitute)", () => {
  let server: MockSplitServer;

  beforeEach(() => {
    server = createSplitMockServer();
    setApiInstance({
      request: (path: string, init?: RequestInit) => server.client.request(path, init),
    } as never);
  });

  it("rejects confirm on the old snapshot with 409 BASELINE_CHANGED and keeps the old draft readable", async () => {
    const epicSteps = [
      { kind: "story" as const, agent_id: null },
      { kind: "issue" as const, agent_id: null },
    ];
    server.setOptions({
      prefill: {
        ...server.getOptions().prefill,
        solution_refs: [PRODUCT_V1, TECH_V1],
      },
    });
    server.seedBatch({
      id: SPLIT_FIXTURE_IDS.batch,
      status: "review",
      source: { kind: "epic", id: SPLIT_FIXTURE_IDS.existingEpic, rev: 5 },
      nodes: toWireNodes([story("s1", [PRODUCT_V1, TECH_V1])]),
      steps: epicSteps,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    });

    // Activate new solution versions: the source snapshot hash changes.
    const nextHash = "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b";
    server.setOptions({
      snapshot_hash: nextHash,
      prefill: {
        ...server.getOptions().prefill,
        solution_refs: [PRODUCT_V2, TECH_V2],
      },
    });

    const oldBatch = await collabSplitApi.getBatch(SPLIT_FIXTURE_IDS.batch);
    expect(oldBatch.snapshot_hash).toBe(SPLIT_FIXTURE_SNAPSHOT_HASH);
    expect(oldBatch.nodes.map((node) => node.fields.solution_refs)).toEqual([
      [PRODUCT_V1, TECH_V1],
    ]);

    try {
      await collabSplitApi.confirm(
        SPLIT_FIXTURE_IDS.batch,
        {
          tree_hash: oldBatch.tree_hash,
          snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        },
        { idempotencyKey: "11111111-1111-4111-8111-111111111111" },
      );
      throw new Error("expected BASELINE_CHANGED");
    } catch (error) {
      expect(error).toBeInstanceOf(ApiError);
      expect((error as ApiError).status).toBe(409);
      expect(splitErrorCode(error)).toBe("BASELINE_CHANGED");
    }

    // Create a fresh batch against the new snapshot and carry the remapped tree.
    const created = await collabSplitApi.createBatch(
      {
        source: { kind: "epic", id: SPLIT_FIXTURE_IDS.existingEpic, rev: 5 },
        snapshot_hash: nextHash,
        steps: epicSteps,
        include_children: false,
      },
      { idempotencyKey: "33333333-3333-4333-8333-333333333333" },
    );
    expect(created.snapshot_hash).toBe(nextHash);

    const conflict = detectSplitSolutionConflict({
      draftSnapshotHash: oldBatch.snapshot_hash,
      currentSnapshotHash: nextHash,
      draftRefs: [PRODUCT_V1, TECH_V1],
      currentRefs: [PRODUCT_V2, TECH_V2],
      versions: VERSIONS,
    })!;
    const remapped = remapSplitSolutionNodes(oldBatch.nodes, {
      refMap: conflict.refMap,
      currentActiveRefs: conflict.currentActiveRefs,
      versions: VERSIONS,
    });
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes: toWireNodes(remapped), steps: created.steps, include_children: false },
      { rev: created.rev, idempotencyKey: "44444444-4444-4444-8444-444444444444" },
    );
    expect(saved.status).toBe("review");
    expect(saved.nodes[0]!.fields.solution_refs).toEqual([PRODUCT_V2, TECH_V2]);
    expect(saved.nodes[0]!.fields.type).toBe("user_story");

    const confirmed = await collabSplitApi.confirm(
      saved.id,
      { tree_hash: saved.tree_hash, snapshot_hash: nextHash },
      { idempotencyKey: "55555555-5555-4555-8555-555555555555" },
    );
    expect(confirmed.status).toBe("committed");

    // The old draft remains readable with its original locked references.
    const oldAfter = await collabSplitApi.getBatch(SPLIT_FIXTURE_IDS.batch);
    expect(oldAfter.status).toBe("review");
    expect(oldAfter.snapshot_hash).toBe(SPLIT_FIXTURE_SNAPSHOT_HASH);
    expect(oldAfter.nodes[0]!.fields.solution_refs).toEqual([PRODUCT_V1, TECH_V1]);
  });

});
