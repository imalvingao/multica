// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance } from "../../api";
import type { StorageAdapter } from "../../types/storage";
import { collabSplitApi, newSplitIdempotencyKey } from "./api";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_MANUAL_STEPS,
  createSplitMockServer,
  splitFixtureNodes,
} from "./mock";
import {
  clearSplitOfflineDraft,
  clearSplitOfflineDrafts,
  compareSplitOfflineDraft,
  diffOfflineDraftNodes,
  listSplitOfflineDrafts,
  loadSplitOfflineDraft,
  saveSplitOfflineDraft,
  setSplitDraftStorage,
  splitOfflineStorageKey,
  type SplitOfflineDraft,
} from "./offline";
import {
  SPLIT_POLL_BASE_MS,
  SPLIT_POLL_MAX_MS,
  clearSplitBatches,
  clearSplitCache,
  clearSplitSession,
  invalidateSplitSuccess,
  refreshSplitProjectionCaches,
  splitBatchQueryOptions,
  splitClientTraceQueryOptions,
  splitContextKey,
  splitKeys,
  splitOptionsQueryOptions,
  splitPollInterval,
  type SplitQueryContext,
} from "./queries";
import { withSplitRetry } from "./retry";
import { toEditableNodes, type SplitEditableNode } from "./tree";
import type { SplitClient } from "./client";

const CTX_A: SplitQueryContext = {
  tenantId: "tenant-a",
  workspaceId: "ws-a",
  projectId: "project-a",
  userId: "user-a",
  permissionVersion: 1,
};
const CTX_B: SplitQueryContext = {
  tenantId: "tenant-b",
  workspaceId: "ws-b",
  projectId: "project-b",
  userId: "user-b",
  permissionVersion: 1,
};

function createMemoryStorage(): StorageAdapter & { map: Map<string, string> } {
  const map = new Map<string, string>();
  return {
    map,
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => {
      map.set(key, value);
    },
    removeItem: (key) => {
      map.delete(key);
    },
    keys: () => [...map.keys()],
  };
}

function draftFor(batchId: string, nodes: SplitEditableNode[]): Omit<SplitOfflineDraft, "savedAt"> {
  return {
    batchId,
    rev: 3,
    treeHash: "hash-3",
    nodes,
    steps: SPLIT_FIXTURE_MANUAL_STEPS,
    includeChildren: false,
    idempotencyKey: newSplitIdempotencyKey(),
  };
}

describe("split query keys and polling", () => {
  it("includes tenant, workspace, project, user, permission version and batch id in keys", () => {
    expect(splitContextKey(CTX_A)).not.toBe(splitContextKey(CTX_B));
    expect(splitContextKey({ ...CTX_A, permissionVersion: 2 })).not.toBe(splitContextKey(CTX_A));
    expect(splitContextKey({ ...CTX_A, userId: "other" })).not.toBe(splitContextKey(CTX_A));
    expect(splitContextKey({ ...CTX_A, projectId: "other" })).not.toBe(splitContextKey(CTX_A));

    const optionsA = splitKeys.options(CTX_A, "requirement", "req-1");
    const batchA = splitKeys.batch(CTX_A, "batch-1");
    const traceA = splitKeys.trace(CTX_A, "requirement", "req-1");
    expect(batchA).toContain("batch-1");
    expect(optionsA.slice(0, 2)).toEqual([...splitKeys.context(CTX_A)]);
    expect(batchA.slice(0, 2)).toEqual([...splitKeys.context(CTX_A)]);
    expect(traceA.slice(0, 2)).toEqual([...splitKeys.context(CTX_A)]);
    expect(splitKeys.batch(CTX_B, "batch-1")).not.toEqual(batchA);
    expect(splitKeys.batch(CTX_A, "batch-2")).not.toEqual(batchA);
  });

  it("polls generating batches from 2s up to 10s and stops on terminal or idle statuses", () => {
    expect(splitPollInterval({ status: "generating" }, 0)).toBe(SPLIT_POLL_BASE_MS);
    expect(splitPollInterval({ status: "generating" }, 1)).toBe(SPLIT_POLL_BASE_MS * 2);
    expect(splitPollInterval({ status: "generating" }, 2)).toBe(SPLIT_POLL_BASE_MS * 4);
    expect(splitPollInterval({ status: "generating" }, 3)).toBe(SPLIT_POLL_MAX_MS);
    expect(splitPollInterval({ status: "generating" }, 9)).toBe(SPLIT_POLL_MAX_MS);
    expect(splitPollInterval({ status: "review" }, 0)).toBe(false);
    expect(splitPollInterval({ status: "failed" }, 0)).toBe(false);
    expect(splitPollInterval({ status: "committed" }, 0)).toBe(false);
    expect(splitPollInterval({ status: "draft" }, 0)).toBe(false);
    expect(splitPollInterval(undefined, 0)).toBe(false);
  });

  it("wires polling through splitBatchQueryOptions and stops when a batch reaches review", async () => {
    const server = createSplitMockServer();
    setApiInstance({
      request: (path: string, init?: RequestInit) => server.client.request(path, init),
    } as never);
    const created = await collabSplitApi.createBatch({
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: server.getOptions().snapshot_hash,
      steps: server.getOptions().steps.map((step) => ({ kind: step.kind, agent_id: step.default_agent_id })),
      include_children: false,
    });
    const qc = new QueryClient();
    const options = splitBatchQueryOptions(CTX_A, created.id);
    const fetched = await qc.fetchQuery(options);
    expect(fetched.status).toBe("generating");
    const interval = options.refetchInterval as (query: {
      state: { data: typeof fetched; fetchFailureCount: number };
    }) => number | false;
    expect(interval({ state: { data: fetched, fetchFailureCount: 0 } })).toBe(SPLIT_POLL_BASE_MS);
    expect(interval({ state: { data: fetched, fetchFailureCount: 2 } })).toBe(SPLIT_POLL_BASE_MS * 4);
    expect(interval({ state: { data: fetched, fetchFailureCount: 3 } })).toBe(SPLIT_POLL_MAX_MS);

    const review = server.completeGeneration(created.id);
    expect(interval({ state: { data: review, fetchFailureCount: 0 } })).toBe(false);
  });

  it("polls a pending trace with 2s→10s backoff and stops on terminal states", () => {
    const client = { getTrace: vi.fn() } as unknown as SplitClient;
    const trace = splitClientTraceQueryOptions(client, CTX_A, {
      kind: "requirement",
      id: "req-1",
      poll: true,
    });
    const interval = trace.refetchInterval as (q: {
      state: { data: { progress: { sync_status: string } | null }; dataUpdateCount: number };
    }) => number | false;
    const at = (sync_status: string | null, dataUpdateCount = 1) =>
      interval({
        state: {
          data: { progress: sync_status === null ? null : { sync_status } },
          dataUpdateCount,
        },
      });
    expect(at("pending", 1)).toBe(2000);
    expect(at("pending", 2)).toBe(4000);
    expect(at("pending", 3)).toBe(8000);
    expect(at("pending", 9)).toBe(10000);
    expect(at("ok")).toBe(false);
    expect(at("failed")).toBe(false);
    expect(at("disabled")).toBe(false);
    expect(at(null)).toBe(false);
    expect(
      splitClientTraceQueryOptions(client, CTX_A, { kind: "requirement", id: "" }).enabled,
    ).toBe(false);
  });

  it("disables empty options queries and fetches options for a source", async () => {
    const server = createSplitMockServer();
    setApiInstance({
      request: (path: string, init?: RequestInit) => server.client.request(path, init),
    } as never);
    expect(splitOptionsQueryOptions(CTX_A, "requirement", "").enabled).toBe(false);
    const qc = new QueryClient();
    const options = await qc.fetchQuery(
      splitOptionsQueryOptions(CTX_A, "requirement", SPLIT_FIXTURE_IDS.requirement),
    );
    expect(options.allowed).toBe(true);
  });
});

describe("split cache invalidation and clearing", () => {
  it("refreshes collab caches, issue caches, batch and trace after a commit", async () => {
    const qc = new QueryClient();
    const spy = vi.spyOn(qc, "invalidateQueries");
    await invalidateSplitSuccess(qc, CTX_A, {
      batchId: "batch-1",
      sourceKind: "requirement",
      sourceId: "req-1",
    });
    const calledKeys = spy.mock.calls.map(([filters]) => filters?.queryKey);
    expect(calledKeys).toContainEqual(["collab"]);
    expect(calledKeys).toContainEqual(["issues", CTX_A.workspaceId]);
    expect(calledKeys).toContainEqual(splitKeys.batch(CTX_A, "batch-1"));
    expect(calledKeys).toContainEqual(splitKeys.context(CTX_A));
    expect(calledKeys).toContainEqual(splitKeys.trace(CTX_A, "requirement", "req-1"));
  });

  it("refreshes the trace plus collab and issue caches when a projection becomes visible", async () => {
    const qc = new QueryClient();
    qc.setQueryData(splitKeys.trace(CTX_A, "requirement", "r1"), {
      nodes: [],
      edges: [],
      progress: null,
      next_cursor: "",
    });
    qc.setQueryData(splitKeys.trace(CTX_A, "requirement", "r2"), {
      nodes: [],
      edges: [],
      progress: null,
      next_cursor: "",
    });
    qc.setQueryData(["collab", "t10", "requirements"], ["req"]);
    qc.setQueryData(["issues", "ACM-1"], { id: "ACM-1" });
    qc.setQueryData(["unrelated"], 1);
    await refreshSplitProjectionCaches(qc, CTX_A, "requirement", "r1");
    expect(qc.getQueryState(splitKeys.trace(CTX_A, "requirement", "r1"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(splitKeys.trace(CTX_A, "requirement", "r2"))?.isInvalidated).toBe(false);
    expect(qc.getQueryState(["collab", "t10", "requirements"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["issues", "ACM-1"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["unrelated"])?.isInvalidated).toBe(false);
  });

  it("clears only the requested context cache, or all split caches when omitted", () => {
    const qc = new QueryClient();
    const keyA = splitKeys.batch(CTX_A, "batch-a");
    const keyB = splitKeys.batch(CTX_B, "batch-b");
    const other = ["collab", "ctx", "stories"] as const;
    qc.setQueryData(keyA, { id: "batch-a" });
    qc.setQueryData(keyB, { id: "batch-b" });
    qc.setQueryData(other, { items: [] });

    clearSplitCache(qc, CTX_A);
    expect(qc.getQueryData(keyA)).toBeUndefined();
    expect(qc.getQueryData(keyB)).toEqual({ id: "batch-b" });
    expect(qc.getQueryData(other)).toEqual({ items: [] });

    clearSplitCache(qc);
    expect(qc.getQueryData(keyB)).toBeUndefined();
    expect(qc.getQueryData(other)).toEqual({ items: [] });
  });

  it("clears candidate batches on panel unmount without evicting host options and trace", () => {
    const qc = new QueryClient();
    const batchA = splitKeys.batch(CTX_A, "batch-a");
    const optionsA = splitKeys.options(CTX_A, "requirement", "req-1");
    const traceA = splitKeys.trace(CTX_A, "requirement", "req-1");
    const batchB = splitKeys.batch(CTX_B, "batch-b");
    qc.setQueryData(batchA, { id: "batch-a" });
    qc.setQueryData(batchB, { id: "batch-b" });
    qc.setQueryData(optionsA, { steps: [] });
    qc.setQueryData(traceA, { nodes: [] });

    clearSplitBatches(qc, CTX_A);
    expect(qc.getQueryData(batchA)).toBeUndefined();
    expect(qc.getQueryData(optionsA)).toEqual({ steps: [] });
    expect(qc.getQueryData(traceA)).toEqual({ nodes: [] });
    expect(qc.getQueryData(batchB)).toEqual({ id: "batch-b" });

    clearSplitBatches(qc);
    expect(qc.getQueryData(batchB)).toBeUndefined();
    expect(qc.getQueryData(optionsA)).toEqual({ steps: [] });
    expect(qc.getQueryData(traceA)).toEqual({ nodes: [] });
  });

  it("clears cache and offline drafts for one context on session exit", () => {
    const storage = createMemoryStorage();
    setSplitDraftStorage(storage);
    const qc = new QueryClient();
    const nodes = toEditableNodes(splitFixtureNodes());
    saveSplitOfflineDraft(CTX_A, draftFor("batch-a", nodes));
    saveSplitOfflineDraft(CTX_B, draftFor("batch-b", nodes));
    qc.setQueryData(splitKeys.batch(CTX_A, "batch-a"), { id: "batch-a" });
    qc.setQueryData(splitKeys.batch(CTX_B, "batch-b"), { id: "batch-b" });

    clearSplitSession(qc, CTX_A);
    expect(qc.getQueryData(splitKeys.batch(CTX_A, "batch-a"))).toBeUndefined();
    expect(qc.getQueryData(splitKeys.batch(CTX_B, "batch-b"))).toEqual({ id: "batch-b" });
    expect(loadSplitOfflineDraft(CTX_A, "batch-a")).toBeNull();
    expect(loadSplitOfflineDraft(CTX_B, "batch-b")).not.toBeNull();
  });
});

describe("split offline drafts", () => {
  let storage: ReturnType<typeof createMemoryStorage>;
  beforeEach(() => {
    storage = createMemoryStorage();
    setSplitDraftStorage(storage);
  });

  it("keys drafts by full context and batch id", () => {
    const keyA = splitOfflineStorageKey(CTX_A, "batch-1");
    expect(keyA).not.toBe(splitOfflineStorageKey(CTX_B, "batch-1"));
    expect(keyA).not.toBe(splitOfflineStorageKey(CTX_A, "batch-2"));
    expect(keyA).not.toBe(splitOfflineStorageKey({ ...CTX_A, permissionVersion: 2 }, "batch-1"));
  });

  it("saves, loads and restores nodes, steps, flags and key per batch", () => {
    const nodes = toEditableNodes(splitFixtureNodes());
    nodes[1] = { ...nodes[1]!, review_pending: true };
    const saved = saveSplitOfflineDraft(CTX_A, draftFor("batch-a", nodes));
    expect(saved.savedAt).toBeGreaterThan(0);
    const loaded = loadSplitOfflineDraft(CTX_A, "batch-a");
    expect(loaded).not.toBeNull();
    expect(loaded?.batchId).toBe("batch-a");
    expect(loaded?.rev).toBe(3);
    expect(loaded?.treeHash).toBe("hash-3");
    expect(loaded?.includeChildren).toBe(false);
    expect(loaded?.idempotencyKey).toBe(saved.idempotencyKey);
    expect(loaded?.nodes.map((node) => node.local_id)).toEqual(["e1", "s1", "i1"]);
    expect(loaded?.nodes[1]?.review_pending).toBe(true);
    expect(loaded?.nodes[0]?.fields.title).toBe("Project filtering");
    expect(loaded?.steps).toEqual(SPLIT_FIXTURE_MANUAL_STEPS);
  });

  it("lists drafts per batch and context, then clears one or all", () => {
    const nodes = toEditableNodes(splitFixtureNodes());
    saveSplitOfflineDraft(CTX_A, draftFor("batch-a", nodes), storage);
    saveSplitOfflineDraft(CTX_A, draftFor("batch-b", nodes), storage);
    saveSplitOfflineDraft(CTX_B, draftFor("batch-c", nodes), storage);

    expect(listSplitOfflineDrafts(CTX_A).map((draft) => draft.batchId).sort()).toEqual([
      "batch-a",
      "batch-b",
    ]);
    expect(listSplitOfflineDrafts(CTX_B).map((draft) => draft.batchId)).toEqual(["batch-c"]);

    clearSplitOfflineDraft(CTX_A, "batch-a");
    expect(loadSplitOfflineDraft(CTX_A, "batch-a")).toBeNull();
    expect(loadSplitOfflineDraft(CTX_A, "batch-b")).not.toBeNull();

    clearSplitOfflineDrafts(CTX_A);
    expect(listSplitOfflineDrafts(CTX_A)).toEqual([]);
    expect(loadSplitOfflineDraft(CTX_B, "batch-c")).not.toBeNull();
  });

  it("returns null for corrupt or mismatched drafts", () => {
    storage.setItem(splitOfflineStorageKey(CTX_A, "batch-bad"), "{not-json");
    expect(loadSplitOfflineDraft(CTX_A, "batch-bad")).toBeNull();
    const nodes = toEditableNodes(splitFixtureNodes());
    saveSplitOfflineDraft(CTX_A, draftFor("batch-ok", nodes));
    storage.setItem(splitOfflineStorageKey(CTX_A, "batch-other"), storage.map.get(splitOfflineStorageKey(CTX_A, "batch-ok"))!);
    expect(loadSplitOfflineDraft(CTX_A, "batch-other")).toBeNull();
  });

  it("reports stale drafts against the server rev and tree hash", () => {
    const draft = { ...draftFor("batch-a", toEditableNodes(splitFixtureNodes())), savedAt: 1 };
    expect(
      compareSplitOfflineDraft(draft, { rev: 3, tree_hash: "hash-3", status: "review" }).stale,
    ).toBe(false);
    const staleRev = compareSplitOfflineDraft(draft, { rev: 4, tree_hash: "hash-4", status: "review" });
    expect(staleRev).toMatchObject({ stale: true, staleRev: true, staleHash: true, serverRev: 4 });
    const staleHash = compareSplitOfflineDraft(draft, { rev: 3, tree_hash: "hash-x", status: "review" });
    expect(staleHash).toMatchObject({ stale: true, staleRev: false, staleHash: true });
  });

  it("diffs draft nodes against server nodes for conflict comparison", () => {
    const draft = toEditableNodes(splitFixtureNodes());
    const server = toEditableNodes(splitFixtureNodes());
    draft[0]!.fields.title = "Edited offline";
    draft.push({ ...draft[0]!, local_id: "e2", fields: { ...draft[0]!.fields, title: "New epic" } });
    const changed = diffOfflineDraftNodes(draft, server);
    expect(changed.map((item) => item.local_id)).toEqual(["e1", "e2"]);
  });
});

describe("split write retry", () => {
  it("retries 503 with the same idempotency key and backoff delays", async () => {
    const delays: number[] = [];
    let calls = 0;
    const keys: string[] = [];
    const result = await withSplitRetry(
      async () => {
        calls += 1;
        keys.push("same-key");
        if (calls < 3) {
          throw new ApiError("unavailable", 503, "PORT_UNAVAILABLE", { code: "PORT_UNAVAILABLE" });
        }
        return "ok";
      },
      {
        sleep: async (ms) => {
          delays.push(ms);
        },
      },
    );
    expect(result).toBe("ok");
    expect(calls).toBe(3);
    expect(keys).toEqual(["same-key", "same-key", "same-key"]);
    expect(delays).toEqual([2000, 4000]);
  });

  it("honors Retry-After on 429 and stops after max attempts", async () => {
    const delays: number[] = [];
    await expect(
      withSplitRetry(
        async () => {
          throw new ApiError("slow down", 429, "RATE_LIMITED", { code: "RATE_LIMITED" }, 5000);
        },
        {
          maxAttempts: 2,
          sleep: async (ms) => {
            delays.push(ms);
          },
        },
      ),
    ).rejects.toMatchObject({ status: 429 });
    expect(delays).toEqual([5000]);
  });

  it("never retries offline or validation failures", async () => {
    let offlineCalls = 0;
    await expect(
      withSplitRetry(
        async () => {
          offlineCalls += 1;
          throw new ApiError("offline", 0, "NETWORK", { code: "NETWORK" });
        },
        { sleep: async () => {} },
      ),
    ).rejects.toMatchObject({ status: 0 });
    expect(offlineCalls).toBe(1);

    let validationCalls = 0;
    await expect(
      withSplitRetry(
        async () => {
          validationCalls += 1;
          throw new ApiError("bad", 400, "INVALID_FIELD", { code: "INVALID_FIELD" });
        },
        { sleep: async () => {} },
      ),
    ).rejects.toMatchObject({ status: 400 });
    expect(validationCalls).toBe(1);
  });
});
