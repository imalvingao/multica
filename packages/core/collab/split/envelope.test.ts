// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createSplitClient } from "./client";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
} from "./mock";
import {
  parseSplitBatch,
  parseSplitOptions,
  parseSplitPolicy,
  parseSplitTrace,
  unwrapSplitEnvelope,
} from "./schema";

function envelope<T>(data: T) {
  return { data, allowed_actions: [], trace_id: "trace-1" };
}

describe("collab split response envelope", () => {
  it("unwraps {data, allowed_actions, trace_id} and leaves raw payloads untouched", () => {
    const payload = { allowed: true };
    expect(unwrapSplitEnvelope(envelope(payload))).toEqual(payload);
    expect(unwrapSplitEnvelope(payload)).toEqual(payload);
    expect(unwrapSplitEnvelope({ data: payload })).toEqual({ data: payload });
  });

  it("parses real server envelopes for options, batch, trace and policy", () => {
    const server = createSplitMockServer();
    const options = parseSplitOptions(envelope(server.getOptions()));
    expect(options.allowed).toBe(true);
    expect(options.steps.map((step) => step.kind)).toEqual(["epic", "story", "issue"]);

    const batch = server.seedBatch({ id: SPLIT_FIXTURE_IDS.batch });
    const parsedBatch = parseSplitBatch(envelope(batch));
    expect(parsedBatch.id).toBe(SPLIT_FIXTURE_IDS.batch);
    expect(parsedBatch.status).toBe(batch.status);

    const trace = parseSplitTrace(
      envelope({
        nodes: [{ kind: "epic", id: SPLIT_FIXTURE_IDS.existingEpic, code: "EP-1", title: "Epic", rev: 1, status: "active", url: "" }],
        edges: [],
        progress: { value: "pending", updated_at: null, sync_status: "ok" },
        next_cursor: "",
      }),
    );
    expect(trace.nodes).toHaveLength(1);
    expect(trace.progress?.value).toBe("pending");

    const policy = parseSplitPolicy(
      envelope({ rev: 2, config: { enabled: true, agents: { epic: null, story: null, issue: null }, story_to_epic: { draft: "draft" }, epic_to_requirement: { draft: "pending" } } }),
    );
    expect(policy.rev).toBe(2);
  });

  it("createSplitClient unwraps envelopes on reads through the shared ApiClient shape", async () => {
    const server = createSplitMockServer();
    const client = createSplitClient({
      request: async (path, init) => envelope(await server.client.request(path, init)),
    });
    const options = await client.getOptions({
      sourceKind: "requirement",
      sourceId: SPLIT_FIXTURE_IDS.requirement,
    });
    expect(options.allowed).toBe(true);
    expect(options.source_rev).toBe(5);
    const trace = await client.getTrace({ kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement });
    expect(trace.nodes.length).toBeGreaterThan(0);
  });
});
