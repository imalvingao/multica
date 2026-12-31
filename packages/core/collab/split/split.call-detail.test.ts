// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { beforeEach, describe, expect, it } from "vitest";
import { setApiInstance } from "../../api";
import { ApiError, errorCode } from "../../api/errors";
import { collabSplitApi } from "./api";
import { createSplitClient } from "./client";
import type { SplitQueryContext } from "./context";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  type MockSplitServer,
} from "./mock";
import { clearSplitBatches, splitBatchCallsQueryOptions, splitKeys } from "./queries";
import {
  emptySplitCallDetail,
  emptySplitCallList,
  parseSplitCallDetail,
  parseSplitCallList,
  type SplitCallDetail,
  type SplitCallList,
} from "./schema";

const CTX: SplitQueryContext = {
  tenantId: SPLIT_FIXTURE_IDS.tenant,
  workspaceId: SPLIT_FIXTURE_IDS.workspace,
  projectId: SPLIT_FIXTURE_IDS.project,
  userId: SPLIT_FIXTURE_IDS.user,
  permissionVersion: 1,
};

const BATCH_ID = SPLIT_FIXTURE_IDS.batch;

function sampleEvent(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    event: "layer_failed",
    result: "failed",
    disposition: "failed",
    reason_code: "AGENT_FAILED",
    occurred_at: "2026-12-31T08:00:05Z",
    ...overrides,
  };
}

function sampleCall(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    batch_id: BATCH_ID,
    step: "epic",
    attempt: 1,
    attempt_id: "d0000000-0000-4000-8000-000000010001",
    call_id: "c0000000-0000-4000-8000-000000000001",
    executor: "external",
    status: "failed",
    error_code: "AGENT_FAILED",
    agent_id: SPLIT_FIXTURE_IDS.agentEpic,
    profile_id: "p1",
    model: "model-epic",
    template_digest: "digest-epic-2",
    policy_rev: 4,
    generation: 3,
    deadline: "2026-12-31T08:01:00Z",
    last_event: "layer_failed",
    last_event_at: "2026-12-31T08:00:05Z",
    disposition: "failed",
    reason_code: "AGENT_FAILED",
    rejection_reason: "AGENT_FAILED",
    status_class: "4xx",
    provider_status: 429,
    duration_ms: 1500,
    input_tokens: 120,
    output_tokens: 0,
    cost_micros: 0,
    usage_known: true,
    input_digest: "sha256:in",
    result_digest: "",
    events: [
      sampleEvent({ event: "layer_dispatched", result: "success", disposition: "", reason_code: "" }),
      sampleEvent(),
    ],
    ...overrides,
  };
}

function install(server: MockSplitServer): void {
  setApiInstance({
    request: (path: string, init?: RequestInit) => server.client.request(path, init),
  } as never);
}

async function expectError(promise: Promise<unknown>, status: number, code: string) {
  await expect(promise).rejects.toMatchObject({ status });
  try {
    await promise;
  } catch (error) {
    expect(errorCode(error as ApiError)).toBe(code);
  }
}

describe("D7 call detail schema", () => {
  it("parses the C-S3 calls list and single call payload with events and reason fields", () => {
    const list = parseSplitCallList({
      batch_id: BATCH_ID,
      calls: [
        sampleCall(),
        sampleCall({
          step: "story",
          attempt: 2,
          call_id: "c0000000-0000-4000-8000-000000000003",
          status: "pending",
          error_code: "",
          rejection_reason: "",
          reason_code: "",
          disposition: "",
          deadline: null,
          last_event_at: null,
          events: [],
          usage_known: false,
        }),
      ],
    });
    expect(list.batch_id).toBe(BATCH_ID);
    expect(list.calls).toHaveLength(2);
    expect(list.calls[0]).toMatchObject({
      step: "epic",
      attempt: 1,
      attempt_id: "d0000000-0000-4000-8000-000000010001",
      call_id: "c0000000-0000-4000-8000-000000000001",
      executor: "external",
      status: "failed",
      error_code: "AGENT_FAILED",
      rejection_reason: "AGENT_FAILED",
      disposition: "failed",
      template_digest: "digest-epic-2",
      policy_rev: 4,
      provider_status: 429,
      duration_ms: 1500,
      input_tokens: 120,
      usage_known: true,
    });
    expect(list.calls[0]?.events).toHaveLength(2);
    expect(list.calls[0]?.events[1]).toMatchObject({
      event: "layer_failed",
      result: "failed",
      reason_code: "AGENT_FAILED",
    });
    expect(list.calls[1]?.deadline).toBeNull();
    expect(list.calls[1]?.events).toEqual([]);

    const single = parseSplitCallDetail(sampleCall({ discard_reason: "dropped_late" }));
    expect(single.discard_reason).toBe("dropped_late");

    // No provider address, credential or generated content fields exist.
    expect(JSON.stringify(list)).not.toMatch(/api[_-]?key|secret|https?:\/\//i);
  });

  it("falls back leniently for malformed payloads and unknown enum values", () => {
    expect(parseSplitCallDetail(null)).toEqual(emptySplitCallDetail());
    expect(parseSplitCallList({ calls: "nope" })).toEqual(emptySplitCallList());
    const lenient = parseSplitCallDetail({
      batch_id: 42,
      step: "mystery_layer",
      attempt: "3",
      executor: "remote-executor",
      events: [{ event: "unknown_event", result: "unexpected", occurred_at: "not-a-date" }],
    });
    expect(lenient.batch_id).toBe("");
    expect(lenient.step).toBe("epic");
    expect(lenient.attempt).toBe(0);
    expect(lenient.executor).toBe("local");
    expect(lenient.events).toHaveLength(1);
    expect(lenient.events[0]?.occurred_at).toBe("not-a-date");
    const nullTimestamp = parseSplitCallDetail({
      deadline: null,
      events: [{ event: "layer_dispatched", result: "success", occurred_at: null }],
    });
    expect(nullTimestamp.deadline).toBeNull();
    expect(nullTimestamp.events[0]?.occurred_at).toBeNull();
  });
});

describe("D7 call detail API and mock", () => {
  let server: MockSplitServer;

  beforeEach(() => {
    server = createSplitMockServer({ executor: "external" });
    install(server);
  });

  it("requests the C-S3 calls list and single-call paths through collabSplitApi", async () => {
    server.seedBatch({
      id: BATCH_ID,
      executor: "external",
      generation: 3,
      status: "failed",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: "c0000000-0000-4000-8000-000000000001",
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });

    const list = await collabSplitApi.listBatchCalls(BATCH_ID, {
      tenantId: SPLIT_FIXTURE_IDS.tenant,
    });
    expect(list.batch_id).toBe(BATCH_ID);
    expect(list.calls).toHaveLength(1);
    expect(list.calls[0]?.call_id).toBe("c0000000-0000-4000-8000-000000000001");
    expect(list.calls[0]?.rejection_reason).toBe("AGENT_FAILED");
    expect(list.calls[0]?.events.map((event) => event.event)).toEqual([
      "layer_dispatched",
      "layer_failed",
    ]);

    const listRequest = server.requests.find(
      (request) => request.method === "GET" && request.path.endsWith(`/batches/${BATCH_ID}/calls`),
    );
    expect(listRequest?.status).toBe(200);

    const byCallId = await collabSplitApi.getBatchCall(
      BATCH_ID,
      "c0000000-0000-4000-8000-000000000001",
    );
    expect(byCallId.attempt).toBe(1);
    expect(byCallId.rejection_reason).toBe("AGENT_FAILED");

    const byAttemptId = await collabSplitApi.getBatchCall(
      BATCH_ID,
      list.calls[0]!.attempt_id,
    );
    expect(byAttemptId.call_id).toBe("c0000000-0000-4000-8000-000000000001");

    await expectError(
      collabSplitApi.getBatchCall(BATCH_ID, "missing-call"),
      404,
      "NOT_FOUND",
    );
    await expectError(
      collabSplitApi.listBatchCalls("00000000-0000-4000-8000-000000000000"),
      404,
      "NOT_FOUND",
    );
  });

  it("serves seeded call details, refreshes them, and reports an internal failure", async () => {
    server.seedBatch({
      id: BATCH_ID,
      executor: "external",
      generation: 3,
      status: "failed",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: "c0000000-0000-4000-8000-000000000001",
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    const seeded = parseSplitCallDetail(
      sampleCall({
        rejection_reason: "ATTEMPT_SUPERSEDED",
        disposition: "dropped_superseded",
        discard_reason: "dropped_superseded",
        events: [sampleEvent({ event: "layer_result_dropped", result: "denied" })],
      }),
    );
    server.seedCallDetails(BATCH_ID, [seeded]);
    const seededList = await collabSplitApi.listBatchCalls(BATCH_ID);
    expect(seededList.calls[0]?.discard_reason).toBe("dropped_superseded");
    expect(seededList.calls[0]?.events[0]?.event).toBe("layer_result_dropped");

    server.setCallsUnavailable(true);
    await expectError(collabSplitApi.listBatchCalls(BATCH_ID), 500, "INTERNAL");
    server.setCallsUnavailable(false);
    expect((await collabSplitApi.listBatchCalls(BATCH_ID)).calls).toHaveLength(1);
  });

  it("exposes the same calls routes through createSplitClient", async () => {
    server.seedBatch({
      id: BATCH_ID,
      executor: "external",
      generation: 3,
      status: "failed",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: "c0000000-0000-4000-8000-000000000001",
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    const client = createSplitClient({
      request: (path: string, init?: RequestInit) => server.client.request(path, init),
    } as never);
    const scope = { scope_kind: "tenant" as const, tenant_id: SPLIT_FIXTURE_IDS.tenant };
    const list = await client.listBatchCalls(BATCH_ID, { scope });
    expect(list.calls[0]?.status).toBe("failed");
    const single = await client.getBatchCall(BATCH_ID, list.calls[0]!.call_id, { scope });
    expect(single.attempt_id).toBe(list.calls[0]!.attempt_id);
  });
});

describe("D7 call detail queries", () => {
  it("builds scoped call keys, loads batch calls, and clears them with batch caches", async () => {
    const server = createSplitMockServer({ executor: "external" });
    install(server);
    server.seedBatch({
      id: BATCH_ID,
      executor: "external",
      generation: 3,
      status: "failed",
      source: { kind: "requirement", id: SPLIT_FIXTURE_IDS.requirement, rev: 5 },
      attempts: [
        {
          step: "epic",
          attempt: 1,
          run_id: null,
          call_id: "c0000000-0000-4000-8000-000000000001",
          status: "failed",
          error_code: "AGENT_FAILED",
        },
      ],
    });
    const qc = new QueryClient();
    const options = splitBatchCallsQueryOptions(CTX, BATCH_ID);
    expect(options.queryKey).toEqual(splitKeys.calls(CTX, BATCH_ID));
    expect(splitKeys.call(CTX, BATCH_ID, "ref")).toEqual([
      ...splitKeys.calls(CTX, BATCH_ID),
      "ref",
    ]);
    const data = (await qc.fetchQuery(options)) as SplitCallList;
    expect(data.calls[0]?.call_id).toBe("c0000000-0000-4000-8000-000000000001");

    qc.setQueryData(splitKeys.call(CTX, BATCH_ID, "ref"), { ...data.calls[0] } as SplitCallDetail);
    clearSplitBatches(qc, CTX);
    expect(qc.getQueryData(splitKeys.calls(CTX, BATCH_ID))).toBeUndefined();
    expect(qc.getQueryData(splitKeys.call(CTX, BATCH_ID, "ref"))).toBeUndefined();
  });

  it("clears all calls caches across contexts when no context is given", () => {
    const qc = new QueryClient();
    const other = { ...CTX, workspaceId: "11111111-1111-4111-8111-111111111111" };
    qc.setQueryData(splitKeys.calls(CTX, BATCH_ID), { batch_id: BATCH_ID, calls: [] });
    qc.setQueryData(splitKeys.calls(other, BATCH_ID), { batch_id: BATCH_ID, calls: [] });
    clearSplitBatches(qc);
    expect(qc.getQueryData(splitKeys.calls(CTX, BATCH_ID))).toBeUndefined();
    expect(qc.getQueryData(splitKeys.calls(other, BATCH_ID))).toBeUndefined();
  });
});
