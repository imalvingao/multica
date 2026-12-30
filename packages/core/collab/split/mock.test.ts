// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createMockSplitClient, mockManualNode } from "./mock";
import { SplitError } from "./api";
import { defaultSplitPolicyConfig } from "./schema";
import type { SplitCreateBatchInput } from "./types";

const input: SplitCreateBatchInput = {
  source: { kind: "requirement", id: "req-1", rev: 1 },
  snapshot_hash: "snap-requirement-req-1",
  steps: [
    { kind: "epic", agent_id: "agent-1" },
    { kind: "story", agent_id: null },
    { kind: "issue", agent_id: null },
  ],
  include_children: false,
};

describe("mock split client", () => {
  it("derives options per source kind and append mode", async () => {
    const client = createMockSplitClient();
    const req = await client.getOptions({ sourceKind: "requirement", sourceId: "req-1" });
    expect(req.allowed).toBe(true);
    expect(req.steps.map((s) => s.kind)).toEqual(["epic", "story", "issue"]);

    const epic = await client.getOptions({ sourceKind: "epic", sourceId: "e-1" });
    expect(epic.steps.map((s) => s.kind)).toEqual(["story", "issue"]);

    const story = await client.getOptions({
      sourceKind: "story",
      sourceId: "s-1",
      existingPrimaryId: "issue-1",
    });
    expect(story.steps.map((s) => s.kind)).toEqual(["sub_issue"]);
    expect(story.existing[0]?.id).toBe("issue-1");

    client.mock.setOptions("requirement", "req-2", {
      allowed: false,
      blockers: [{ code: "HANDOVER_PENDING", field: "handover" }],
    });
    const blocked = await client.getOptions({ sourceKind: "requirement", sourceId: "req-2" });
    expect(blocked.allowed).toBe(false);
    expect(blocked.blockers[0]?.code).toBe("HANDOVER_PENDING");
  });

  it("runs generate → polling → review layer by layer", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 1;
    const created = await client.createBatch(input, { idempotencyKey: "k1" });
    expect(created.status).toBe("draft");

    let current = await client.generate(created.id, { step: "epic" }, { rev: created.rev });
    expect(current.status).toBe("generating");
    expect(current.attempts.map((a) => a.step)).toEqual(["epic"]);

    const stillGenerating = await client.getBatch(created.id);
    expect(stillGenerating.status).toBe("generating");

    current = await client.getBatch(created.id);
    expect(current.status).toBe("review");
    expect(current.nodes.map((n) => n.kind)).toEqual(["epic"]);
    expect(current.nodes[0]?.meta?.agent_id).toBe("agent-1");

    for (const step of ["story", "issue"] as const) {
      const generating = await client.generate(created.id, { step }, { rev: current.rev });
      expect(generating.status).toBe("generating");
      expect((await client.getBatch(created.id)).status).toBe("generating");
      current = await client.getBatch(created.id);
      expect(current.status).toBe("review");
    }

    expect(current.nodes.map((n) => n.kind)).toEqual(["epic", "story", "issue"]);
    expect(current.nodes.find((n) => n.kind === "epic")?.parent_local_id).toBeNull();
    expect(current.nodes.find((n) => n.kind === "story")?.parent_local_id).toBe(
      current.nodes.find((n) => n.kind === "epic")?.local_id,
    );
    expect(current.nodes.find((n) => n.kind === "issue")?.parent_local_id).toBe(
      current.nodes.find((n) => n.kind === "story")?.local_id,
    );
    expect(current.tree_hash).toBeTruthy();
    expect(current.attempts.every((a) => a.status === "succeeded")).toBe(true);
  });

  it("replays an idempotent create for the same key", async () => {
    const client = createMockSplitClient();
    const first = await client.createBatch(input, { idempotencyKey: "same" });
    const second = await client.createBatch(input, { idempotencyKey: "same" });
    const third = await client.createBatch(input, { idempotencyKey: "other" });
    expect(second.id).toBe(first.id);
    expect(third.id).not.toBe(first.id);
  });

  it("supports seeded multi-node generation and sub-issues", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.seeds.story = ["Story A", "Story B"];
    client.mock.seeds.sub_issue = ["Sub 1", "Sub 2"];
    const created = await client.createBatch({
      ...input,
      include_children: true,
      steps: [
        { kind: "epic", agent_id: null },
        { kind: "story", agent_id: null },
        { kind: "issue", agent_id: null },
        { kind: "sub_issue", agent_id: null },
      ],
    });
    let batch = created;
    for (const step of ["epic", "story", "issue", "sub_issue"] as const) {
      batch = await client.generate(created.id, { step }, { rev: batch.rev });
    }
    expect(batch.status).toBe("review");
    expect(batch.nodes.filter((n) => n.kind === "story").map((n) => n.fields.title)).toEqual([
      "Story A",
      "Story B",
    ]);
    expect(batch.nodes.filter((n) => n.kind === "issue")).toHaveLength(2);
    expect(batch.nodes.filter((n) => n.kind === "sub_issue")).toHaveLength(4);
  });

  it("fails generation then succeeds on retry", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    client.mock.generation.failGenerations = 1;
    client.mock.generation.failingCode = "AGENT_TIMEOUT";
    const created = await client.createBatch(input);
    const failed = await client.generate(created.id, { step: "epic" });
    expect(failed.status).toBe("failed");
    expect(failed.attempts[0]?.error_code).toBe("AGENT_TIMEOUT");

    const retrying = await client.generate(
      created.id,
      { step: "epic", retry_of: 1 },
      { rev: failed.rev },
    );
    expect(retrying.status).toBe("review");
    expect(retrying.attempts.at(-1)?.attempt).toBe(2);
    expect(retrying.attempts.at(-1)?.status).toBe("succeeded");
  });

  it("cancels a generating batch and rejects writes on stale revisions", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 3;
    const created = await client.createBatch(input);
    const generating = await client.generate(created.id, { step: "epic" });
    await expect(client.cancel(created.id, { rev: created.rev })).rejects.toBeInstanceOf(SplitError);
    const cancelled = await client.cancel(created.id, { rev: generating.rev });
    expect(cancelled.status).toBe("cancelled");
    expect((await client.getBatch(created.id)).status).toBe("cancelled");
  });

  it("validates tree hash, snapshot hash and rev on confirm", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    const created = await client.createBatch(input);
    const review = await client.generate(created.id, { step: "epic" });

    await expect(
      client.confirm(
        created.id,
        { tree_hash: review.tree_hash, snapshot_hash: "other" },
        { rev: review.rev },
      ),
    ).rejects.toMatchObject({ info: { code: "BASELINE_CHANGED" } });

    await expect(
      client.confirm(
        created.id,
        { tree_hash: "wrong", snapshot_hash: review.snapshot_hash },
        { rev: review.rev },
      ),
    ).rejects.toMatchObject({ info: { code: "REV_CONFLICT" } });

    await expect(
      client.confirm(
        created.id,
        { tree_hash: review.tree_hash, snapshot_hash: review.snapshot_hash },
        { rev: review.rev - 1 },
      ),
    ).rejects.toMatchObject({ info: { code: "REV_CONFLICT" } });

    const committed = await client.confirm(
      created.id,
      { tree_hash: review.tree_hash, snapshot_hash: review.snapshot_hash },
      { rev: review.rev },
    );
    expect(committed.status).toBe("committed");
    expect(committed.result).toHaveLength(review.nodes.length);
    expect(committed.result?.[0]).toMatchObject({ local_id: "e1", kind: "epic", code: "MUL-901" });
  });

  it("updates the tree with a new revision and appends sub-issues under the existing primary", async () => {
    const client = createMockSplitClient();
    client.mock.generation.pendingPolls = 0;
    const appendInput: SplitCreateBatchInput = {
      source: { kind: "story", id: "story-1", rev: 2 },
      snapshot_hash: "snap-story-story-1",
      steps: [{ kind: "sub_issue", agent_id: null }],
      include_children: true,
      existing_primary_id: "issue-1",
    };
    const created = await client.createBatch(appendInput);
    const review = await client.generate(created.id, { step: "sub_issue" });
    expect(review.status).toBe("review");
    expect(review.nodes.every((n) => n.kind === "sub_issue" && n.parent_local_id === null)).toBe(true);
    const edited = await client.updateTree(
      created.id,
      {
        nodes: [{ ...review.nodes[0]!, fields: { ...review.nodes[0]!.fields, title: "Edited sub-task" } }],
        steps: [{ kind: "sub_issue", agent_id: null }],
        include_children: true,
      },
      { rev: review.rev },
    );
    expect(edited.rev).toBe(review.rev + 1);
    expect(edited.nodes[0]?.fields.title).toBe("Edited sub-task");
    const committed = await client.confirm(
      created.id,
      { tree_hash: edited.tree_hash, snapshot_hash: edited.snapshot_hash },
      { rev: edited.rev },
    );
    expect(committed.result?.[0]?.parent_id).toBe("issue-1");
  });

  it("serves traces, policies and retry events", async () => {
    const client = createMockSplitClient();
    expect((await client.getTrace({ kind: "requirement", id: "r1" })).nodes).toEqual([]);
    client.mock.setTrace("requirement", "r1", {
      nodes: [],
      edges: [],
      progress: { value: "1/1", updated_at: null, sync_status: "ok" },
      next_cursor: null,
    });
    expect((await client.getTrace({ kind: "requirement", id: "r1" })).progress?.value).toBe("1/1");

    const initial = await client.getPolicy("tpl-1");
    expect(initial.rev).toBe(1);
    expect(initial.config).toEqual(defaultSplitPolicyConfig());
    const updated = await client.putPolicy(
      "tpl-1",
      { ...defaultSplitPolicyConfig(), enabled: false },
      { rev: 1 },
    );
    expect(updated.rev).toBe(2);
    expect(updated.config.enabled).toBe(false);
    await expect(
      client.putPolicy("tpl-1", defaultSplitPolicyConfig(), { rev: 1 }),
    ).rejects.toMatchObject({ info: { code: "REV_CONFLICT" } });

    expect((await client.retryEvent("evt-1")).status).toBe("pending");
  });

  it("supports one-shot injected errors and manual nodes", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getOptions", { code: "FORBIDDEN", status: 403 });
    await expect(client.getOptions({ sourceKind: "requirement", sourceId: "r1" })).rejects.toMatchObject({
      info: { code: "FORBIDDEN" },
    });
    await expect(client.getOptions({ sourceKind: "requirement", sourceId: "r1" })).resolves.toBeTruthy();

    const manual = mockManualNode("epic", { fields: { title: "Manual story" } });
    expect(manual.kind).toBe("story");
    expect(manual.fields.title).toBe("Manual story");
    expect(client.mock.calls.map((c) => c.method)).toEqual(["getOptions", "getOptions"]);
  });
});
