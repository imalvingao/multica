// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/errors";
import { COLLAB_API_BASE } from "../t08/api";
import { SplitError, createSplitClient, toSplitError, type SplitHttpClient } from "./api";
import {
  parseSplitBatch,
  parseSplitOptions,
  parseSplitPolicy,
  parseSplitRetryEvent,
  parseSplitTrace,
  defaultSplitPolicyConfig,
} from "./schema";

function setup(responses: Array<unknown | Error>) {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  const request = vi.fn(async (url: string, init?: RequestInit) => {
    requests.push({ url, init });
    const next = responses.shift();
    if (next instanceof Error) throw next;
    return next;
  });
  const client = createSplitClient({ request } as unknown as SplitHttpClient);
  return { client, requests, request };
}

const BATCH = {
  id: "batch-1",
  rev: 2,
  status: "review",
  source: { kind: "requirement", id: "req-1", rev: 3 },
  snapshot_hash: "snap-1",
  steps: [{ kind: "epic", agent_id: "agent-1" }],
  include_children: false,
  nodes: [
    {
      local_id: "e1",
      parent_local_id: null,
      kind: "epic",
      reason: "r",
      fields: { title: "Epic", criteria: ["c"] },
    },
  ],
  attempts: [{ step: "epic", attempt: 1, status: "succeeded" }],
  violations: [],
  tree_hash: "tree-1",
  result: null,
};

describe("split HTTP client", () => {
  it("requests options with source and scope query", async () => {
    const { client, requests } = setup([
      {
        allowed: true,
        blockers: [],
        source_rev: 3,
        baseline_id: "b1",
        snapshot_hash: "snap-1",
        steps: [{ kind: "epic", default_agent_id: null, manual_allowed: true }],
        prefill: { fields: { title: "Prefill" } },
        existing: [],
      },
    ]);
    const options = await client.getOptions({
      sourceKind: "requirement",
      sourceId: "req-1",
      existingPrimaryId: "issue-9",
      scope: { workspace_id: "ws-1", project_id: "p-1", tenant_id: "t-1" },
    });
    const url = new URL(requests[0]!.url, "http://local");
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/split/options`);
    expect(url.searchParams.get("kind")).toBe("requirement");
    expect(url.searchParams.get("id")).toBe("req-1");
    expect(url.searchParams.get("existing_primary_id")).toBe("issue-9");
    expect(url.searchParams.get("workspace_id")).toBe("ws-1");
    expect(options.prefill?.fields.title).toBe("Prefill");
    expect(options.allowed).toBe(true);
  });

  it("creates a batch with an idempotency key and parsed response", async () => {
    const { client, requests } = setup([BATCH]);
    const batch = await client.createBatch(
      {
        source: { kind: "requirement", id: "req-1", rev: 3 },
        snapshot_hash: "snap-1",
        steps: [{ kind: "epic", agent_id: "agent-1" }],
        include_children: false,
      },
      { idempotencyKey: "idem-1", scope: { workspace_id: "ws-1" } },
    );
    const url = new URL(requests[0]!.url, "http://local");
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/split/batches`);
    expect(url.searchParams.get("workspace_id")).toBe("ws-1");
    const headers = requests[0]!.init?.headers as Record<string, string>;
    expect(headers["Idempotency-Key"]).toBe("idem-1");
    expect(requests[0]!.init?.method).toBe("POST");
    expect(JSON.parse(String(requests[0]!.init?.body))).toMatchObject({
      source: { kind: "requirement", id: "req-1", rev: 3 },
    });
    expect(batch.id).toBe("batch-1");
    expect(batch.nodes[0]?.fields.title).toBe("Epic");
  });

  it("sends quoted If-Match revisions on batch mutations", async () => {
    const { client, requests } = setup([
      BATCH,
      BATCH,
      { ...BATCH, status: "generating" },
      { ...BATCH, status: "cancelled" },
      { ...BATCH, status: "committed", result: [{ local_id: "e1", kind: "epic", id: "epic-1" }] },
    ]);
    await client.updateTree(
      "batch-1",
      { nodes: [], steps: [{ kind: "epic", agent_id: null }], include_children: false },
      { rev: 2 },
    );
    await client.generate("batch-1", { step: "epic", retry_of: 1 }, { rev: 3 });
    await client.generate("batch-1", { step: "epic" }, { rev: 4 });
    await client.cancel("batch-1", { rev: 5 });
    const committed = await client.confirm(
      "batch-1",
      { tree_hash: "tree-1", snapshot_hash: "snap-1" },
      { rev: 6, idempotencyKey: "idem-confirm" },
    );
    for (const index of [0, 1, 2, 3, 4]) {
      const headers = requests[index]!.init?.headers as Record<string, string>;
      expect(headers["If-Match"]).toBe(`"${index + 2}"`);
      expect(headers["Idempotency-Key"]).toBeTruthy();
    }
    const confirmHeaders = requests[4]!.init?.headers as Record<string, string>;
    expect(confirmHeaders["Idempotency-Key"]).toBe("idem-confirm");
    expect(JSON.parse(String(requests[4]!.init?.body))).toEqual({
      tree_hash: "tree-1",
      snapshot_hash: "snap-1",
    });
    expect(JSON.parse(String(requests[3]!.init?.body))).toEqual({});
    expect(committed.status).toBe("committed");
  });

  it("reads trace and template split policy", async () => {
    const { client, requests } = setup([
      {
        nodes: [
          { kind: "requirement", id: "req-1", code: "REQ-1", title: "Req", rev: 3, status: "in_progress", url: "/r" },
        ],
        edges: [{ from: "req-1", to: "epic-1", type: "split", primary: true }],
        progress: { value: "2/3", updated_at: "2026-12-31T00:00:00Z", sync_status: "ok" },
        next_cursor: "c2",
      },
      { rev: 4, config: { enabled: false, agents: { epic: "a1", story: null, issue: null } } },
      { rev: 5, config: defaultSplitPolicyConfig() },
      { event_id: "evt-1", status: "pending" },
    ]);
    const trace = await client.getTrace({ kind: "requirement", id: "req-1", cursor: "c1", limit: 20 });
    const traceUrl = new URL(requests[0]!.url, "http://local");
    expect(traceUrl.pathname).toBe(`${COLLAB_API_BASE}/split/trace`);
    expect(traceUrl.searchParams.get("cursor")).toBe("c1");
    expect(traceUrl.searchParams.get("limit")).toBe("20");
    expect(trace.nodes[0]?.code).toBe("REQ-1");
    expect(trace.next_cursor).toBe("c2");

    const policy = await client.getPolicy("tpl-1");
    expect(new URL(requests[1]!.url, "http://local").pathname).toBe(
      `${COLLAB_API_BASE}/templates/tpl-1/split-policy`,
    );
    expect(policy.rev).toBe(4);
    expect(policy.config.agents.epic).toBe("a1");

    const saved = await client.putPolicy(
      "tpl-1",
      { ...defaultSplitPolicyConfig(), enabled: true },
      { rev: 4, idempotencyKey: "idem-policy" },
    );
    const putHeaders = requests[2]!.init?.headers as Record<string, string>;
    expect(putHeaders["If-Match"]).toBe('"4"');
    expect(putHeaders["Idempotency-Key"]).toBe("idem-policy");
    expect(JSON.parse(String(requests[2]!.init?.body))).toMatchObject({
      config: { enabled: true },
    });
    expect(saved.rev).toBe(5);

    const retried = await client.retryEvent("evt-1", { idempotencyKey: "idem-retry" });
    expect(new URL(requests[3]!.url, "http://local").pathname).toBe(
      `${COLLAB_API_BASE}/split/events/evt-1/retry`,
    );
    expect((requests[3]!.init?.headers as Record<string, string>)["Idempotency-Key"]).toBe("idem-retry");
    expect(retried.event_id).toBe("evt-1");
  });

  it("maps API errors to split error info", async () => {
    const { client } = setup([
      new ApiError("conflict", 409, "Conflict", {
        code: "ALREADY_LINKED",
        message: "already linked",
        existing_id: "issue-7",
      }),
      new ApiError("timeout", 504, "Gateway Timeout", {
        code: "AGENT_TIMEOUT",
        message: "agent timed out",
        trace_id: "trace-1",
      }),
      new Error("offline"),
      new Error("offline-2"),
    ]);
    await expect(client.getBatch("b1")).rejects.toMatchObject({
      info: { code: "ALREADY_LINKED", existingId: "issue-7", status: 409, retryable: false },
    });
    await expect(client.getBatch("b1")).rejects.toMatchObject({
      info: { code: "AGENT_TIMEOUT", traceId: "trace-1", retryable: true, status: 504 },
    });
    await expect(client.getBatch("b1")).rejects.toBeInstanceOf(SplitError);
    await expect(client.getBatch("b1")).rejects.toMatchObject({
      info: { code: "NETWORK", retryable: true, status: 0 },
    });
  });

  it("falls back safely when payloads are malformed", () => {
    expect(parseSplitBatch(null).nodes).toEqual([]);
    expect(parseSplitOptions({ allowed: "yes" }).allowed).toBe(false);
    expect(parseSplitTrace(undefined)).toEqual({ nodes: [], edges: [], progress: null, next_cursor: null });
    expect(parseSplitPolicy({ rev: 2 }).config.enabled).toBe(true);
    expect(parseSplitRetryEvent({}).status).toBe("queued");
    const toSplit = toSplitError(new ApiError("plain", 404, "Not Found"));
    expect(toSplit.code).toBe("HTTP_404");
  });
});
