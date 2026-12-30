// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import {
  clearAllSplitCaches,
  clearSplitCache,
  invalidateSplitAfterCommit,
  splitBatchQueryOptions,
  splitContextKey,
  splitKeys,
  splitOptionsQueryOptions,
  splitPolicyQueryOptions,
  splitTraceQueryOptions,
} from "./queries";
import type { SplitBatch, SplitClient, SplitNode } from "./types";

const ctx = { tenantId: "t1", workspaceId: "w1", projectId: "p1", userId: "u1", version: 1 };

function batch(status: string): SplitBatch {
  return {
    id: "b1",
    rev: 1,
    status,
    source: { kind: "requirement", id: "r1" },
    snapshot_hash: "s",
    steps: [],
    include_children: false,
    nodes: [],
    attempts: [],
    violations: [],
    tree_hash: "t",
    result: null,
  };
}

describe("split query keys", () => {
  it("scopes keys by tenant, workspace, project, user and version", () => {
    expect(splitContextKey(ctx)).toBe("t1:w1:p1:u1:1");
    expect(splitContextKey({ ...ctx, workspaceId: "w2" })).not.toBe(splitContextKey(ctx));
    expect(splitContextKey({ ...ctx, userId: "u2" })).not.toBe(splitContextKey(ctx));
    expect(splitContextKey({ ...ctx, version: 2 })).not.toBe(splitContextKey(ctx));
    expect(splitKeys.all(ctx).slice(0, 2)).toEqual(["collab", "split"]);
    expect(splitKeys.options(ctx, "requirement", "r1", "i1")).toContain("requirement");
    expect(splitKeys.batch(ctx, "b1")).toContain("b1");
    expect(splitKeys.trace(ctx, "issue", "i1", null)).toContain("issue");
    expect(splitKeys.policy(ctx, "tpl-1")).toContain("tpl-1");
  });
});

describe("split query options", () => {
  it("passes source, primary and scope to getOptions and disables on empty id", async () => {
    const getOptions = vi.fn(async () => ({
      allowed: true,
      blockers: [],
      source_rev: 1,
      baseline_id: null,
      snapshot_hash: "s",
      steps: [],
      prefill: null,
      existing: [],
    }));
    const client = { getOptions } as unknown as SplitClient;
    const opts = splitOptionsQueryOptions(client, ctx, {
      sourceKind: "story",
      sourceId: "st1",
      existingPrimaryId: "i1",
      scope: { workspace_id: "w1" },
    });
    await (opts.queryFn as () => Promise<unknown>)();
    expect(getOptions).toHaveBeenCalledWith({
      sourceKind: "story",
      sourceId: "st1",
      existingPrimaryId: "i1",
      scope: { workspace_id: "w1" },
    });
    const disabled = splitOptionsQueryOptions(client, ctx, { sourceKind: "story", sourceId: "" });
    expect(disabled.enabled).toBe(false);
    expect(disabled.retry).toBe(false);
  });

  it("polls a generating batch with backoff and stops on terminal states", async () => {
    const client = { getBatch: vi.fn() } as unknown as SplitClient;
    const polling = splitBatchQueryOptions(client, ctx, "b1", { poll: true });
    const interval = polling.refetchInterval as (q: { state: { data: SplitBatch; dataUpdateCount: number } }) => number | false;
    expect(interval({ state: { data: batch("generating"), dataUpdateCount: 1 } })).toBe(2000);
    expect(interval({ state: { data: batch("generating"), dataUpdateCount: 3 } })).toBe(8000);
    expect(interval({ state: { data: batch("generating"), dataUpdateCount: 9 } })).toBe(10000);
    expect(interval({ state: { data: batch("review"), dataUpdateCount: 1 } })).toBe(false);
    expect(interval({ state: { data: batch("failed"), dataUpdateCount: 1 } })).toBe(false);

    const noPoll = splitBatchQueryOptions(client, ctx, "b1", { poll: false });
    expect((noPoll.refetchInterval as typeof interval)({ state: { data: batch("generating"), dataUpdateCount: 1 } })).toBe(false);
  });

  it("polls a trace only while progress is pending", async () => {
    const client = { getTrace: vi.fn() } as unknown as SplitClient;
    const trace = splitTraceQueryOptions(client, ctx, {
      kind: "requirement",
      id: "r1",
      poll: true,
    });
    const interval = trace.refetchInterval as (q: { state: { data: { progress: { sync_status: string } | null } } }) => number | false;
    expect(interval({ state: { data: { progress: { sync_status: "pending" } } } })).toBe(5000);
    expect(interval({ state: { data: { progress: { sync_status: "ok" } } } })).toBe(false);
    expect(interval({ state: { data: { progress: null } } })).toBe(false);
    expect(
      splitTraceQueryOptions(client, ctx, { kind: "requirement", id: "" }).enabled,
    ).toBe(false);
  });

  it("disables the policy query without a template id", () => {
    const client = { getPolicy: vi.fn() } as unknown as SplitClient;
    expect(splitPolicyQueryOptions(client, ctx, "").enabled).toBe(false);
    expect(splitPolicyQueryOptions(client, ctx, "tpl-1").enabled).toBe(true);
  });
});

describe("split cache lifecycle", () => {
  it("invalidates split, collab and issue caches after a commit", async () => {
    const qc = new QueryClient();
    qc.setQueryData(splitKeys.batch(ctx, "b1"), batch("review"));
    qc.setQueryData(["collab", "t08", "epics", "w1"], ["epic"]);
    qc.setQueryData(["issues", "list"], []);
    qc.setQueryData(["unrelated"], 1);
    await invalidateSplitAfterCommit(qc, ctx);
    expect(qc.getQueryState(splitKeys.batch(ctx, "b1"))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["collab", "t08", "epics", "w1"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["issues", "list"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["unrelated"])?.isInvalidated).toBe(false);
  });

  it("clears only this context's split cache on close", () => {
    const qc = new QueryClient();
    const other = { ...ctx, workspaceId: "w2" };
    qc.setQueryData(splitKeys.batch(ctx, "b1"), batch("review"));
    qc.setQueryData(splitKeys.batch(other, "b2"), batch("review"));
    clearSplitCache(qc, ctx);
    expect(qc.getQueryData(splitKeys.batch(ctx, "b1"))).toBeUndefined();
    expect(qc.getQueryData(splitKeys.batch(other, "b2"))).toBeDefined();
  });

  it("clears every split cache across users, workspaces and projects on logout", () => {
    const qc = new QueryClient();
    const otherUser = { ...ctx, userId: "u2" };
    const otherWorkspace = { ...ctx, workspaceId: "w2" };
    qc.setQueryData(splitKeys.options(ctx, "requirement", "r1"), { allowed: true });
    qc.setQueryData(splitKeys.batch(ctx, "b1"), batch("review"));
    qc.setQueryData(splitKeys.trace(ctx, "issue", "i1"), { nodes: [] });
    qc.setQueryData(splitKeys.policy(ctx, "tpl-1"), { rev: 1 });
    qc.setQueryData(splitKeys.batch(otherUser, "b2"), batch("review"));
    qc.setQueryData(splitKeys.batch(otherWorkspace, "b3"), batch("review"));
    qc.setQueryData(["collab", "t10", "requirements"], ["keep"]);

    clearAllSplitCaches(qc);

    expect(qc.getQueryCache().findAll({ queryKey: splitKeys.root })).toHaveLength(0);
    expect(qc.getQueryData(["collab", "t10", "requirements"])).toEqual(["keep"]);
  });
});

// Keep the unused import check honest for node types used in helpers.
export type _Node = SplitNode;
