// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it } from "vitest";
import { ApiError, setApiInstance } from "../../api";
import { collabSplitApi } from "./api";
import type { SplitQueryContext } from "./context";
import { isSplitOfflineError } from "./errors";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_MANUAL_STEPS,
  SPLIT_FIXTURE_SNAPSHOT_HASH,
  createSplitMockServer,
  type MockSplitServer,
} from "./mock";
import {
  clearSplitOfflineDraft,
  compareSplitOfflineDraft,
  loadSplitOfflineDraft,
  saveSplitOfflineDraft,
  setSplitDraftStorage,
} from "./offline";
import {
  invalidateSplitSuccess,
  splitBatchQueryOptions,
  splitKeys,
  splitOptionsQueryOptions,
  type SplitQueryContext as QueryContext,
} from "./queries";
import {
  addChildNode,
  addRootNode,
  applySplitTreeEdit,
  createSplitTreeState,
  toEditableNodes,
  toWireNodes,
  updateNodeFields,
} from "./tree";

const CTX: SplitQueryContext = {
  tenantId: SPLIT_FIXTURE_IDS.tenant,
  workspaceId: SPLIT_FIXTURE_IDS.workspace,
  projectId: SPLIT_FIXTURE_IDS.project,
  userId: SPLIT_FIXTURE_IDS.user,
  permissionVersion: 1,
};

describe("split integration (mock split.v1 + query cache)", () => {
  let server: MockSplitServer;

  beforeEach(() => {
    server = createSplitMockServer();
    setApiInstance({
      request: (path: string, init?: RequestInit) => server.client.request(path, init),
    } as never);
    const map = new Map<string, string>();
    setSplitDraftStorage({
      getItem: (key) => map.get(key) ?? null,
      setItem: (key, value) => {
        map.set(key, value);
      },
      removeItem: (key) => {
        map.delete(key);
      },
      keys: () => [...map.keys()],
    });
  });

  it("builds an edited tree client-side, saves only the preview tree, and sends only hashes on confirm", async () => {
    const epicStorySteps = SPLIT_FIXTURE_MANUAL_STEPS.slice(0, 2);
    const created = await collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: epicStorySteps,
      include_children: false,
    });
    let state = createSplitTreeState([]);
    state = applySplitTreeEdit(state, { type: "add_root", sourceKind: "requirement" }).state;
    state = applySplitTreeEdit(state, { type: "update_fields", nodeId: "e1", patch: { title: "Epic one" } }).state;
    state = applySplitTreeEdit(state, { type: "add_child", nodeId: "e1" }).state;
    state = applySplitTreeEdit(state, { type: "add_sibling", nodeId: "s1" }).state;
    state = applySplitTreeEdit(state, { type: "update_fields", nodeId: "s1", patch: { title: "Story one", type: "user_story" } }).state;
    state = applySplitTreeEdit(state, { type: "update_fields", nodeId: "s2", patch: { title: "Story two", type: "enabler_story" } }).state;
    state = applySplitTreeEdit(state, { type: "delete", nodeId: "s2" }).state;
    expect(state.nodes.map((node) => node.local_id)).toEqual(["e1", "s1"]);

    const saved = await collabSplitApi.putTree(
      created.id,
      {
        nodes: toWireNodes(state.nodes),
        steps: epicStorySteps,
        include_children: false,
      },
      { rev: created.rev },
    );
    expect(saved.violations).toEqual([]);
    expect(saved.nodes).toHaveLength(2);
    expect(saved.nodes[0]).not.toHaveProperty("review_pending");
    const putRequest = server.requests.find((item) => item.method === "PUT");
    expect(JSON.stringify(putRequest?.body)).not.toContain("review_pending");

    const committed = await collabSplitApi.confirm(created.id, {
      tree_hash: saved.tree_hash,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    });
    expect(committed.status).toBe("committed");
    expect(committed.result?.map((item) => item.local_id)).toEqual(["e1", "s1"]);
    const confirmRequest = server.requests.find((item) =>
      item.path.endsWith("/confirm") && item.status === 200,
    );
    expect(Object.keys(confirmRequest?.body as Record<string, unknown>).sort()).toEqual([
      "snapshot_hash",
      "tree_hash",
    ]);
    expect(server.createdObjects()).toHaveLength(2);
    expect(server.createdObjects().every((item) => item.parent_id === null || typeof item.parent_id === "string")).toBe(true);
  });

  it("saves a per-batch offline draft when saving fails, then recovers by retrying with the same key", async () => {
    const epicStorySteps = SPLIT_FIXTURE_MANUAL_STEPS.slice(0, 2);
    const created = await collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: epicStorySteps,
      include_children: false,
    });
    const local = addRootNode([], "requirement");
    let nodes = local.nodes;
    nodes = updateNodeFields(nodes, local.addedId, { title: "Offline epic" });
    const child = addChildNode(nodes, "e1");
    nodes = child ? updateNodeFields(child.nodes, child.addedId, { title: "Offline story", type: "user_story" }) : nodes;
    const key = "11111111-1111-4111-8111-111111111111";

    server.setOffline(true);
    let failed: unknown;
    try {
      await collabSplitApi.putTree(
        created.id,
        { nodes: toWireNodes(nodes), steps: epicStorySteps, include_children: false },
        { rev: created.rev, idempotencyKey: key },
      );
    } catch (error) {
      failed = error;
    }
    expect(failed).toBeInstanceOf(ApiError);
    expect(isSplitOfflineError(failed)).toBe(true);
    saveSplitOfflineDraft(CTX, {
      batchId: created.id,
      rev: created.rev,
      treeHash: "",
      nodes,
      steps: epicStorySteps,
      includeChildren: false,
      idempotencyKey: key,
    });
    const draft = loadSplitOfflineDraft(CTX, created.id);
    expect(draft?.nodes.map((node) => node.fields.title)).toEqual(["Offline epic", "Offline story"]);
    expect(compareSplitOfflineDraft(draft!, server.getBatch(created.id)!).stale).toBe(false);

    server.setOffline(false);
    const recovered = await collabSplitApi.putTree(
      created.id,
      { nodes: toWireNodes(draft!.nodes), steps: draft!.steps, include_children: draft!.includeChildren },
      { rev: draft!.rev, idempotencyKey: draft!.idempotencyKey },
    );
    expect(recovered.rev).toBe(created.rev + 1);
    expect(recovered.nodes.map((node) => node.fields.title)).toEqual(["Offline epic", "Offline story"]);
    // Replaying the same draft key returns the stored save rather than a second revision.
    const replay = await collabSplitApi.putTree(
      created.id,
      { nodes: toWireNodes(draft!.nodes), steps: draft!.steps, include_children: draft!.includeChildren },
      { rev: draft!.rev, idempotencyKey: draft!.idempotencyKey },
    );
    expect(replay.rev).toBe(recovered.rev);
    clearSplitOfflineDraft(CTX, created.id);
    expect(loadSplitOfflineDraft(CTX, created.id)).toBeNull();
  });

  it("keeps the batch in review when confirm goes offline, then commits on reconnect", async () => {
    const epicSteps = SPLIT_FIXTURE_MANUAL_STEPS.slice(0, 1);
    const created = await collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: epicSteps,
      include_children: false,
    });
    const nodes = toEditableNodes(
      addRootNode([], "requirement").nodes.map((node) => ({
        ...node,
        fields: { ...node.fields, title: "Epic" },
      })),
    );
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes, steps: epicSteps, include_children: false },
      { rev: created.rev },
    );
    server.setOffline(true);
    let offlineError: unknown;
    try {
      await collabSplitApi.confirm(created.id, {
        tree_hash: saved.tree_hash,
        snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      });
    } catch (error) {
      offlineError = error;
    }
    expect(isSplitOfflineError(offlineError)).toBe(true);
    expect(server.getBatch(created.id)?.status).toBe("review");
    expect(server.createdObjects()).toHaveLength(0);

    server.setOffline(false);
    const committed = await collabSplitApi.confirm(created.id, {
      tree_hash: saved.tree_hash,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    });
    expect(committed.status).toBe("committed");
    expect(server.createdObjects()).toHaveLength(1);
  });

  it("invalidates both collaboration and issue caches after a commit and keeps split batch cache fresh", async () => {
    const qc = new QueryClient();
    const ctx: SplitQueryContext = CTX;
    const created = await collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
      include_children: false,
    });
    const batchKey = splitKeys.batch(ctx, created.id);
    qc.setQueryData(batchKey, created);
    qc.setQueryData(["collab", "ctx", "story", "s1"], { story: { id: "s1" } });
    qc.setQueryData(["issues", SPLIT_FIXTURE_IDS.workspace, "list", {}], { items: [] });

    const options = splitOptionsQueryOptions(ctx, "requirement", SPLIT_FIXTURE_IDS.requirement);
    const fetchedOptions = await qc.fetchQuery(options);
    expect(fetchedOptions.allowed).toBe(true);

    const batchOptions = splitBatchQueryOptions(ctx, created.id);
    const batch = await qc.fetchQuery(batchOptions);
    expect(batch.id).toBe(created.id);

    await invalidateSplitSuccess(qc, ctx, {
      batchId: created.id,
      sourceKind: "requirement",
      sourceId: SPLIT_FIXTURE_IDS.requirement,
    });
    const cache = qc.getQueryCache();
    const isInvalidated = (key: readonly unknown[]) =>
      cache.find({ queryKey: key, exact: true })?.state.isInvalidated ?? false;
    expect(isInvalidated(["collab", "ctx", "story", "s1"])).toBe(true);
    expect(isInvalidated(["issues", SPLIT_FIXTURE_IDS.workspace, "list", {}])).toBe(true);
    expect(isInvalidated(batchKey)).toBe(true);
    expect(isInvalidated(options.queryKey)).toBe(true);
  });

  it("isolates cached batches per workspace context", async () => {
    const qc = new QueryClient();
    const other: QueryContext = { ...CTX, workspaceId: "other-workspace" };
    const created = await collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: SPLIT_FIXTURE_MANUAL_STEPS,
      include_children: false,
    });
    const batchA = await qc.fetchQuery(splitBatchQueryOptions(CTX, created.id));
    expect(batchA.id).toBe(created.id);
    expect(qc.getQueryData(splitKeys.batch(other, created.id))).toBeUndefined();
  });
});
