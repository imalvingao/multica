// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import { ApiError, setApiInstance } from "../../api";
import { errorCode } from "../../api/errors";
import { collabSplitApi, newSplitIdempotencyKey } from "./api";
import {
  SPLIT_FIXTURE_IDS,
  SPLIT_FIXTURE_MANUAL_STEPS,
  SPLIT_FIXTURE_SNAPSHOT_HASH,
  SPLIT_FIXTURE_STEPS,
  createSplitMockServer,
  splitFixtureNodes,
  type MockSplitServer,
} from "./mock";
import { emptySplitNodeFields } from "./schema";
import {
  hashSplitTree,
  toEditableNodes,
  toWireNodes,
  type SplitEditableNode,
} from "./tree";

function install(server: MockSplitServer): void {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
  } as never);
}

async function expectApiError(
  action: () => Promise<unknown>,
  status: number,
  code: string,
): Promise<ApiError> {
  try {
    await action();
  } catch (error) {
    expect(error).toBeInstanceOf(ApiError);
    const apiError = error as ApiError;
    expect(apiError.status).toBe(status);
    expect(errorCode(apiError)).toBe(code);
    return apiError;
  }
  throw new Error(`Expected ApiError ${status} ${code}`);
}

function manualCreateInput(overrides: Record<string, unknown> = {}) {
  return {
    source: { kind: "requirement" as const, id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
    snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    steps: SPLIT_FIXTURE_MANUAL_STEPS,
    include_children: false,
    ...overrides,
  };
}

async function createReviewBatchWithNodes(): Promise<{
  id: string;
  nodes: SplitEditableNode[];
  tree_hash: string;
  rev: number;
}> {
  const created = await collabSplitApi.createBatch(manualCreateInput());
  const nodes = toEditableNodes(splitFixtureNodes());
  const saved = await collabSplitApi.putTree(
    created.id,
    { nodes, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
    { rev: created.rev },
  );
  expect(saved.violations).toEqual([]);
  return { id: created.id, nodes, tree_hash: saved.tree_hash, rev: saved.rev };
}

describe("split.v1 API contract", () => {
  let server: MockSplitServer;
  beforeEach(() => {
    server = createSplitMockServer();
    install(server);
  });

  it("reads options with the contract query and shape", async () => {
    const options = await collabSplitApi.getOptions("requirement", SPLIT_FIXTURE_IDS.requirement);
    expect(options.allowed).toBe(true);
    expect(options.baseline_id).toBe(SPLIT_FIXTURE_IDS.baseline);
    expect(options.source_rev).toBe(5);
    expect(options.steps.map((step) => step.kind)).toEqual(["epic", "story", "issue"]);
    expect(options.steps[0]?.default_agent_id).toBe(SPLIT_FIXTURE_IDS.agentEpic);
    expect(options.prefill.title).toBe("Project filtering requirement");
    expect(options.existing[0]?.id).toBe(SPLIT_FIXTURE_IDS.existingEpic);
    expect(server.requests[0]?.path).toContain(
      `/api/collab/v1/split/options?kind=requirement&id=${SPLIT_FIXTURE_IDS.requirement}`,
    );
  });

  it("returns story options for creating or appending a primary issue", async () => {
    const fresh = await collabSplitApi.getOptions("story", SPLIT_FIXTURE_IDS.existingEpic);
    expect(fresh.steps.map((step) => step.kind)).toEqual(["issue"]);
    expect(fresh.existing).toEqual([]);
    expect(server.requests[0]?.path).toBe(
      `/api/collab/v1/split/options?kind=story&id=${SPLIT_FIXTURE_IDS.existingEpic}`,
    );

    const append = await collabSplitApi.getOptions("story", SPLIT_FIXTURE_IDS.existingEpic, {
      existingPrimaryId: SPLIT_FIXTURE_IDS.traceIssue,
    });
    expect(append.steps.map((step) => step.kind)).toEqual(["sub_issue"]);
    expect(append.existing).toEqual([
      {
        kind: "issue",
        id: SPLIT_FIXTURE_IDS.traceIssue,
        title: "Existing primary issue",
      },
    ]);
    expect(server.requests[1]?.path).toBe(
      `/api/collab/v1/split/options?kind=story&id=${SPLIT_FIXTURE_IDS.existingEpic}&existing_primary_id=${SPLIT_FIXTURE_IDS.traceIssue}`,
    );
    expect(server.requests.every((request) => request.method === "GET")).toBe(true);
  });

  it("returns blockers and disabled eligibility untouched from the server", async () => {
    server.setOptions({
      allowed: false,
      blockers: [{ code: "HANDOVER_PENDING", field: "handover" }],
    });
    const options = await collabSplitApi.getOptions("requirement", SPLIT_FIXTURE_IDS.requirement);
    expect(options.allowed).toBe(false);
    expect(options.blockers).toEqual([{ code: "HANDOVER_PENDING", field: "handover" }]);
  });

  it("creates a manual batch in review and an AI batch in generating", async () => {
    const manual = await collabSplitApi.createBatch(manualCreateInput());
    expect(manual.status).toBe("review");
    expect(manual.rev).toBe(1);
    expect(manual.result).toBeNull();
    expect(manual.attempts).toEqual([]);
    const createRequest = server.requests.find((item) => item.method === "POST");
    expect(createRequest?.idempotencyKey).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i,
    );

    const ai = await collabSplitApi.createBatch(
      manualCreateInput({ steps: SPLIT_FIXTURE_STEPS }),
    );
    expect(ai.status).toBe("generating");
    expect(ai.attempts).toHaveLength(1);
    expect(ai.attempts[0]).toMatchObject({ step: "epic", attempt: 1, status: "running" });
    expect(ai.attempts[0]?.run_id).toBeTruthy();

    const done = server.completeGeneration(ai.id);
    expect(done.status).toBe("review");
    expect(done.attempts[0]?.status).toBe("succeeded");
  });

  it("rejects non-UUID idempotency keys and unknown fields on create", async () => {
    await expectApiError(
      () =>
        server.client.request("/api/collab/v1/split/batches", {
          method: "POST",
          headers: { "Idempotency-Key": "not-a-uuid" },
          body: JSON.stringify(manualCreateInput()),
        }),
      400,
      "INVALID_FIELD",
    );
    await expectApiError(
      () =>
        server.client.request("/api/collab/v1/split/batches", {
          method: "POST",
          headers: { "Idempotency-Key": newSplitIdempotencyKey() },
          body: JSON.stringify({ ...manualCreateInput(), nodes: [] }),
        }),
      400,
      "INVALID_FIELD",
    );
  });

  it("replays the same key + payload and rejects the same key + different payload", async () => {
    const key = newSplitIdempotencyKey();
    const first = await collabSplitApi.createBatch(manualCreateInput(), { idempotencyKey: key });
    const replay = await collabSplitApi.createBatch(manualCreateInput(), { idempotencyKey: key });
    expect(replay.id).toBe(first.id);
    expect(server.requests.filter((item) => item.method === "POST")).toHaveLength(2);

    await expectApiError(
      () =>
        collabSplitApi.createBatch(
          manualCreateInput({ include_children: true }),
          { idempotencyKey: key },
        ),
      409,
      "KEY_REUSED",
    );
  });

  it("appends execution sub-issues under an existing story primary issue", async () => {
    const primaryId = SPLIT_FIXTURE_IDS.existingEpic;
    const created = await collabSplitApi.createBatch({
      source: { kind: "story", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
      steps: [{ kind: "sub_issue", agent_id: null }],
      include_children: true,
      existing_primary_id: primaryId,
    });
    expect(created.status).toBe("review");
    const node: SplitEditableNode = {
      local_id: "u1",
      parent_local_id: null,
      kind: "sub_issue",
      reason: "",
      fields: {
        ...emptySplitNodeFields(),
        title: "Follow-up task",
      },
    };
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes: [node], steps: [{ kind: "sub_issue", agent_id: null }], include_children: true },
      { rev: created.rev },
    );
    expect(saved.violations).toEqual([]);
    const committed = await collabSplitApi.confirm(created.id, {
      tree_hash: saved.tree_hash,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    });
    expect(committed.status).toBe("committed");
    expect(committed.result?.[0]?.parent_id).toBe(primaryId);
  });

  it("rejects a stale snapshot hash on create", async () => {
    await expectApiError(
      () =>
        collabSplitApi.createBatch(
          manualCreateInput({ snapshot_hash: "stale-snapshot" }),
        ),
      409,
      "BASELINE_CHANGED",
    );
  });

  it("saves the preview tree with a quoted If-Match rev and recomputes hash and violations", async () => {
    const created = await collabSplitApi.createBatch(manualCreateInput());
    const nodes = toEditableNodes(splitFixtureNodes());
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
      { rev: created.rev },
    );
    expect(saved.rev).toBe(created.rev + 1);
    // The mock models a server-computed hash distinct from the client digest.
    expect(saved.tree_hash).not.toBe(
      hashSplitTree(nodes, SPLIT_FIXTURE_MANUAL_STEPS, false),
    );
    expect(saved.tree_hash).toBe(
      `server-${hashSplitTree(nodes, SPLIT_FIXTURE_MANUAL_STEPS, false)}`,
    );
    expect(saved.violations).toEqual([]);
    const putRequest = server.requests.find((item) => item.method === "PUT");
    expect(putRequest?.ifMatch).toBe(`"${created.rev}"`);

    // Unquoted If-Match is rejected.
    await expectApiError(
      () =>
        server.client.request(`/api/collab/v1/split/batches/${created.id}/tree`, {
          method: "PUT",
          headers: {
            "Idempotency-Key": newSplitIdempotencyKey(),
            "If-Match": String(saved.rev),
          },
          body: JSON.stringify({
            nodes: toWireNodes(nodes),
            steps: SPLIT_FIXTURE_MANUAL_STEPS,
            include_children: false,
          }),
        }),
      400,
      "INVALID_FIELD",
    );

    // Stale rev conflicts.
    await expectApiError(
      () =>
        collabSplitApi.putTree(
          created.id,
          { nodes, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
          { rev: created.rev },
        ),
      409,
      "REV_CONFLICT",
    );
  });

  it("allows saving an empty draft tree but reports violations for invalid nodes", async () => {
    const created = await collabSplitApi.createBatch(manualCreateInput());
    const empty = await collabSplitApi.putTree(
      created.id,
      { nodes: [], steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
      { rev: created.rev },
    );
    expect(empty.nodes).toEqual([]);
    expect(empty.violations).toEqual([]);

    const invalid: SplitEditableNode[] = [
      { ...toEditableNodes(splitFixtureNodes())[0]!, fields: { ...toEditableNodes(splitFixtureNodes())[0]!.fields, title: "" } },
    ];
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes: invalid, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
      { rev: empty.rev },
    );
    expect(saved.violations).toContainEqual({
      local_id: "e1",
      field: "title",
      code: "TITLE_REQUIRED",
    });
  });

  it("replays a putTree key and rejects a reused key with a different tree", async () => {
    const created = await collabSplitApi.createBatch(manualCreateInput());
    const nodes = toEditableNodes(splitFixtureNodes());
    const key = newSplitIdempotencyKey();
    const first = await collabSplitApi.putTree(
      created.id,
      { nodes, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
      { rev: created.rev, idempotencyKey: key },
    );
    const replay = await collabSplitApi.putTree(
      created.id,
      { nodes, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
      { rev: created.rev, idempotencyKey: key },
    );
    expect(replay.rev).toBe(first.rev);

    const changed = nodes.map((node) =>
      node.local_id === "e1" ? { ...node, fields: { ...node.fields, title: "Changed" } } : node,
    );
    await expectApiError(
      () =>
        collabSplitApi.putTree(
          created.id,
          { nodes: changed, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
          { rev: first.rev, idempotencyKey: key },
        ),
      409,
      "KEY_REUSED",
    );
  });

  it("generates per layer and cancels an active attempt back to review", async () => {
    const created = await collabSplitApi.createBatch(manualCreateInput());
    const generated = await collabSplitApi.generate(created.id, { step: "story" });
    expect(generated.status).toBe("generating");
    expect(generated.attempts.at(-1)).toMatchObject({ step: "story", attempt: 1, status: "running" });
    const runId = generated.attempts.at(-1)?.run_id;

    await expectApiError(
      () => collabSplitApi.generate(created.id, { step: "story", retry_of: 1 }),
      409,
      "REV_CONFLICT",
    );

    const cancelled = await collabSplitApi.cancel(created.id);
    expect(cancelled.status).toBe("review");
    expect(cancelled.attempts.at(-1)).toMatchObject({
      run_id: runId,
      status: "failed",
      error_code: "CANCELLED",
    });

    const retried = await collabSplitApi.generate(created.id, { step: "story", retry_of: 1 });
    expect(retried.attempts.at(-1)).toMatchObject({ step: "story", attempt: 2 });
  });
});

describe("split.v1 confirm contract (AC5)", () => {
  let server: MockSplitServer;
  beforeEach(() => {
    server = createSplitMockServer();
    install(server);
  });

  it("rejects object fields on confirm, enforcing preview-hash-only submission", async () => {
    const { id, tree_hash } = await createReviewBatchWithNodes();
    await expectApiError(
      () =>
        server.client.request(`/api/collab/v1/split/batches/${id}/confirm`, {
          method: "POST",
          headers: { "Idempotency-Key": newSplitIdempotencyKey() },
          body: JSON.stringify({
            tree_hash,
            snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
            nodes: toWireNodes(toEditableNodes(splitFixtureNodes())),
          }),
        }),
      400,
      "INVALID_FIELD",
    );
    expect(server.createdObjects()).toHaveLength(0);
  });

  it("rejects snapshot and tree hash mismatches", async () => {
    const { id, tree_hash } = await createReviewBatchWithNodes();
    await expectApiError(
      () => collabSplitApi.confirm(id, { tree_hash, snapshot_hash: "other" }),
      409,
      "BASELINE_CHANGED",
    );
    await expectApiError(
      () => collabSplitApi.confirm(id, { tree_hash: "other", snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH }),
      409,
      "REV_CONFLICT",
    );
    expect(server.createdObjects()).toHaveLength(0);
  });

  it("rejects an invalid tree with its violations and creates nothing", async () => {
    const created = await collabSplitApi.createBatch(manualCreateInput());
    const nodes = toEditableNodes(splitFixtureNodes());
    nodes[0]!.fields.title = "   ";
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes, steps: SPLIT_FIXTURE_MANUAL_STEPS, include_children: false },
      { rev: created.rev },
    );
    expect(saved.violations.length).toBeGreaterThan(0);
    const error = await expectApiError(
      () =>
        collabSplitApi.confirm(created.id, {
          tree_hash: saved.tree_hash,
          snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        }),
      422,
      "INVALID_TREE",
    );
    expect((error.body as { violations?: unknown[] }).violations?.length).toBeGreaterThan(0);
    expect(server.createdObjects()).toHaveLength(0);
    expect(server.getBatch(created.id)?.status).toBe("review");
  });

  it("commits once, returns the result list, and replays same-key and same-tree requests without duplicates", async () => {
    const { id, tree_hash } = await createReviewBatchWithNodes();
    const key = newSplitIdempotencyKey();
    const committed = await collabSplitApi.confirm(
      id,
      { tree_hash, snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH },
      { idempotencyKey: key },
    );
    expect(committed.status).toBe("committed");
    expect(committed.result).toHaveLength(3);
    const epic = committed.result?.find((item) => item.local_id === "e1");
    const story = committed.result?.find((item) => item.local_id === "s1");
    const issue = committed.result?.find((item) => item.local_id === "i1");
    expect(epic?.code).toBe("EP-1");
    expect(story?.code).toBe("ST-1");
    expect(story?.parent_id).toBe(epic?.id);
    expect(issue?.code).toBe("IS-1");
    expect(issue?.parent_id).toBe(story?.id);
    expect(server.createdObjects()).toHaveLength(3);

    // Same key + same payload replays the stored response.
    const replay = await collabSplitApi.confirm(
      id,
      { tree_hash, snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH },
      { idempotencyKey: key },
    );
    expect(replay.result).toEqual(committed.result);
    expect(server.createdObjects()).toHaveLength(3);

    // Different key + same tree returns the frozen commit without new objects.
    const frozen = await collabSplitApi.confirm(
      id,
      { tree_hash, snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH },
    );
    expect(frozen.result).toEqual(committed.result);
    expect(server.createdObjects()).toHaveLength(3);

    // Same key + different payload conflicts.
    await expectApiError(
      () =>
        collabSplitApi.confirm(
          id,
          { tree_hash, snapshot_hash: "different-snapshot" },
          { idempotencyKey: key },
        ),
      409,
      "KEY_REUSED",
    );
    expect(server.createdObjects()).toHaveLength(3);
  });

  it("returns one result set for two concurrent confirms with the same key", async () => {
    const { id, tree_hash } = await createReviewBatchWithNodes();
    const key = newSplitIdempotencyKey();
    server.setConfirmLatency(20);
    const [first, second] = await Promise.all([
      collabSplitApi.confirm(
        id,
        { tree_hash, snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH },
        { idempotencyKey: key },
      ),
      collabSplitApi.confirm(
        id,
        { tree_hash, snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH },
        { idempotencyKey: key },
      ),
    ]);
    expect(first.result).toEqual(second.result);
    expect(first.result?.map((item) => item.id)).toEqual(
      second.result?.map((item) => item.id),
    );
    expect(server.createdObjects()).toHaveLength(3);
    expect(server.audit.filter((entry) => entry.outcome === "committed")).toHaveLength(1);
  });

  it("rolls the whole batch back on last-link failure and creates exactly one set on retry", async () => {
    const created = await collabSplitApi.createBatch(
      manualCreateInput({ steps: SPLIT_FIXTURE_STEPS }),
    );
    const generated = server.completeGeneration(created.id);
    const runId = generated.attempts[0]?.run_id;
    const nodes = toEditableNodes(splitFixtureNodes());
    const saved = await collabSplitApi.putTree(
      created.id,
      { nodes, steps: SPLIT_FIXTURE_STEPS, include_children: false },
      { rev: generated.rev },
    );
    expect(saved.status).toBe("review");

    server.setFailNextConfirmLastLink(1);
    await expectApiError(
      () =>
        collabSplitApi.confirm(created.id, {
          tree_hash: saved.tree_hash,
          snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        }),
      503,
      "PORT_UNAVAILABLE",
    );
    expect(server.createdObjects()).toHaveLength(0);
    const afterFailure = server.getBatch(created.id);
    expect(afterFailure?.status).toBe("review");
    expect(afterFailure?.result).toBeNull();
    const rolledBack = server.audit.find((entry) => entry.outcome === "rolled_back");
    expect(rolledBack?.actor).toBe(SPLIT_FIXTURE_IDS.user);
    expect(rolledBack?.run_ids).toContain(runId);

    // Retry (new key) creates exactly one set, and audit locates confirmer + run.
    const committed = await collabSplitApi.confirm(created.id, {
      tree_hash: saved.tree_hash,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    });
    expect(committed.status).toBe("committed");
    expect(committed.result).toHaveLength(3);
    expect(server.createdObjects()).toHaveLength(3);
    const auditEntry = server.audit.find((entry) => entry.outcome === "committed");
    expect(auditEntry?.actor).toBe(SPLIT_FIXTURE_IDS.user);
    expect(auditEntry?.run_ids).toContain(runId);
    expect(auditEntry?.result_ids).toEqual(committed.result?.map((item) => item.id));
  });

  it("rejects a second confirm with a different tree after commit", async () => {
    const { id, tree_hash } = await createReviewBatchWithNodes();
    await collabSplitApi.confirm(id, {
      tree_hash,
      snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
    });
    await expectApiError(
      () =>
        collabSplitApi.confirm(id, {
          tree_hash: "different-tree",
          snapshot_hash: SPLIT_FIXTURE_SNAPSHOT_HASH,
        }),
      409,
      "REV_CONFLICT",
    );
  });

  it("reads the trace projection with nodes, edges and progress", async () => {
    const trace = await collabSplitApi.getTrace({
      kind: "requirement",
      id: SPLIT_FIXTURE_IDS.requirement,
    });
    expect(trace.nodes[0]?.code).toBe(SPLIT_FIXTURE_IDS.traceIssueCode);
    expect(trace.edges[0]?.primary).toBe(true);
    expect(trace.progress?.value).toBe("in_progress");
    expect(trace.next_cursor).toBe("");
  });

  it("reads the reverse trace for an issue source", async () => {
    const trace = await collabSplitApi.getTrace({
      kind: "issue",
      id: SPLIT_FIXTURE_IDS.traceIssue,
    });
    expect(trace.nodes.some((node) => node.kind === "requirement")).toBe(true);
    expect(server.requests[0]?.path).toBe(
      `/api/collab/v1/split/trace?kind=issue&id=${SPLIT_FIXTURE_IDS.traceIssue}`,
    );
    expect(server.requests.every((request) => request.method === "GET")).toBe(true);
  });
});
