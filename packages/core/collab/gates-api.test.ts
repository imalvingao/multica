// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { setApiInstance } from "../api";
import { COLLAB_API_BASE } from "./api";
import { errorCode } from "../api/errors";
import { collabGateApi } from "./gates-api";
import { makeCollabScope } from "./schema";

type CapturedRequest = {
  url: string;
  init: { method?: string; headers?: Record<string, string>; body?: string; signal?: AbortSignal };
};

function installFetch(...responses: Response[]) {
  const requests: CapturedRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({
      url: String(input),
      init: (init ?? {}) as CapturedRequest["init"],
    });
    const next = responses.shift();
    if (!next) throw new Error("unexpected fetch call");
    return next;
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return { requests, fetchMock };
}

const REQUIREMENT_ID = "11111111-1111-4111-8111-111111111111";
const CHECKER_A = "00000000-0000-4000-8000-000000000002";
const AGENT_ID = "00000000-0000-4000-8000-000000000777";
const ACTUAL_EXECUTOR = "00000000-0000-4000-8000-000000000004";
const EFFECTIVE_USER = "00000000-0000-4000-8000-000000000005";

function rawRecord(overrides: Record<string, unknown> = {}) {
  return {
    id: "00000000-0000-4000-8000-000000000100",
    scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
    rev: 2,
    subject: { kind: "requirement", id: REQUIREMENT_ID },
    stage: "arch_review",
    name: "Architecture review",
    round: 1,
    template_id: "00000000-0000-4000-8000-000000000555",
    template_version: 2,
    template_rev: 3,
    status: "pending",
    source: "votes",
    exempt: false,
    config: {
      stage: "arch_review",
      name: "Architecture review",
      enabled: true,
      roles: ["tech_manager"],
      countersign_mode: "all",
      evidence_required: false,
      allow_exempt: false,
      separation_of_duties: true,
      handover_required: false,
      return_to: "current",
      stage_order: ["arch_review", "development"],
    },
    roster: [
      {
        role: "tech_manager",
        users: [CHECKER_A],
        source: "project",
        mode: "all",
        policy_rev: 3,
      },
    ],
    checkers: [CHECKER_A],
    votes: [],
    submitted_by: AGENT_ID,
    submitted_by_kind: "agent",
    submitted_by_user: EFFECTIVE_USER,
    next_executable_stage: "arch_review",
    created_by: AGENT_ID,
    updated_by: AGENT_ID,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function envelope(data: Record<string, unknown>, allowed: string[] = ["vote"]) {
  return { data, allowed_actions: allowed, trace_id: "trace-1" };
}

function decisionEnvelope(gate: Record<string, unknown>, allowed: string[] = []) {
  return {
    data: {
      gate,
      id: gate.id,
      gate_id: gate.id,
      scope: gate.scope,
      rev: gate.rev,
      stage: gate.stage,
      round: gate.round,
      result: "pass",
      status: gate.status,
      actual_checker: CHECKER_A,
      source: "votes",
      next_executable_stage: gate.next_executable_stage,
      separation_of_duties: true,
      separation_of_duties_override: false,
      vote: gate.votes && Array.isArray(gate.votes) ? gate.votes[0] : undefined,
      event_id: "event-1",
    },
    allowed_actions: allowed,
    trace_id: "trace-vote",
  };
}

const scope = makeCollabScope("workspace", "t1", "ws1");

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("stage gate API contract (mock fetch)", () => {
  it("lists gates with scope, view, comma status, stage, subject and cursor params", async () => {
    const { requests } = installFetch(
      Response.json({
        items: [rawRecord()],
        next_cursor: "20",
        trace_id: "trace-list",
      }),
    );
    const result = await collabGateApi.listGates({
      scope,
      view: "to_me",
      status: ["pending", "partially_passed"],
      stage: "arch_review",
      subjectKind: "requirement",
      subjectId: REQUIREMENT_ID,
      limit: 20,
      cursor: "0",
    });

    expect(result.items).toHaveLength(1);
    expect(result.items[0]?.allowed_actions).toEqual([]);
    expect(result.items[0]?.snapshot.roles).toEqual(["tech_manager"]);
    expect(result.items[0]?.snapshot.stage_order).toEqual(["arch_review", "development"]);
    expect(result.items[0]?.submitted_by_kind).toBe("agent");
    expect(result.items[0]?.submitted_by_user).toBe(EFFECTIVE_USER);
    expect(result.items[0]?.actual_executor_user_id).toBeNull();
    expect(result.next_cursor).toBe("20");
    const request = requests[0]!;
    const url = new URL(request.url);
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/gates`);
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe("t1");
    expect(url.searchParams.get("workspace_id")).toBe("ws1");
    expect(url.searchParams.get("project_id")).toBeNull();
    expect(url.searchParams.get("view")).toBe("to_me");
    expect(url.searchParams.get("status")).toBe("pending,partially_passed");
    expect(url.searchParams.get("stage")).toBe("arch_review");
    expect(url.searchParams.get("subject_kind")).toBe("requirement");
    expect(url.searchParams.get("subject_id")).toBe(REQUIREMENT_ID);
    expect(url.searchParams.get("limit")).toBe("20");
    expect(url.searchParams.get("cursor")).toBe("0");
    expect(request.init.method).toBe("GET");
    expect(request.init.headers?.Authorization).toBe("Bearer token-1");
  });

  it("defaults list view to all and supports abort signals", async () => {
    const { requests } = installFetch(
      Response.json({ items: "not-an-array", next_cursor: 12, trace_id: 7 }),
    );
    const controller = new AbortController();
    const result = await collabGateApi.listGates({ scope }, controller.signal);
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBe("");
    expect(new URL(requests[0]!.url).searchParams.get("view")).toBe("all");
    expect(requests[0]!.init.signal).toBe(controller.signal);
  });

  it("gets a gate record with detail actions and falls back safely on malformed bodies", async () => {
    const first = installFetch(
      Response.json(envelope(rawRecord({ actual_executor_user_id: ACTUAL_EXECUTOR }), ["vote"])),
    );
    const record = await collabGateApi.getGate("gate/1");
    expect(new URL(first.requests[0]!.url).pathname).toBe(
      `${COLLAB_API_BASE}/gates/gate%2F1`,
    );
    expect(record.id).toBe("00000000-0000-4000-8000-000000000100");
    expect(record.allowed_actions).toEqual(["vote"]);
    expect(record.roles[0]?.users).toEqual([CHECKER_A]);
    expect(record.actual_executor_user_id).toBe(ACTUAL_EXECUTOR);
    vi.unstubAllGlobals();

    installFetch(Response.json("not-an-envelope"));
    const fallback = await collabGateApi.getGate("gate-missing");
    expect(fallback.id).toBe("gate-missing");
    expect(fallback.allowed_actions).toEqual([]);
    expect(fallback.result).toBe("pending");
  });

  it("submits deliverables with Idempotency-Key, actual executor and documented body", async () => {
    const { requests } = installFetch(
      Response.json(
        envelope(
          rawRecord({
            id: "00000000-0000-4000-8000-000000000101",
            status: "exempt",
            source: "exempt",
            basis: "template_allow_exempt",
            exempt: true,
            roster: [],
            checkers: [],
            actual_executor_user_id: ACTUAL_EXECUTOR,
          }),
          [],
        ),
        { status: 201 },
      ),
    );
    const record = await collabGateApi.submitGate(
      {
        scope,
        subject: { kind: "requirement", id: ` ${REQUIREMENT_ID} ` },
        stage: " arch_review ",
        proof: { type: "pr", ref: " https://example.test/pr/9 ", note: " Ready " },
        actualExecutorUserId: ` ${ACTUAL_EXECUTOR} `,
      },
      { idempotencyKey: "idem-submit-1" },
    );
    expect(record.id).toBe("00000000-0000-4000-8000-000000000101");
    expect(record.result).toBe("exempt");
    expect(record.basis).toBe("template_allow_exempt");
    expect(record.roles).toEqual([]);

    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/gates`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-submit-1");
    expect(request.init.headers?.["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.init.body))).toEqual({
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      stage: "arch_review",
      proof: { type: "pr", ref: "https://example.test/pr/9", note: "Ready" },
      actual_executor_user_id: ACTUAL_EXECUTOR,
    });
  });

  it("omits blank proof and executor on submit and generates an Idempotency-Key when absent", async () => {
    const { requests } = installFetch(Response.json(envelope(rawRecord({ id: "gate-new" }))));
    await collabGateApi.submitGate({
      scope,
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      stage: "arch_review",
      proof: { type: "link", ref: "   ", note: "" },
      actualExecutorUserId: "   ",
    });
    const request = requests[0]!;
    expect(request.init.headers?.["Idempotency-Key"]).toBeTruthy();
    const body = JSON.parse(String(request.init.body));
    expect(body).not.toHaveProperty("proof");
    expect(body).not.toHaveProperty("actual_executor_user_id");
  });

  it("serializes proof ref when the optional note is omitted", async () => {
    const { requests } = installFetch(
      Response.json(envelope(rawRecord({ id: "gate-no-note" }))),
    );
    await collabGateApi.submitGate({
      scope,
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      stage: "arch_review",
      proof: { type: "pr", ref: " https://example.test/pr/10 " } as never,
    });
    const body = JSON.parse(String(requests[0]!.init.body));
    expect(body.proof).toEqual({ type: "pr", ref: "https://example.test/pr/10" });
  });

  it("votes with If-Match/Idempotency-Key and parses the GateDecisionView gate field", async () => {
    const returnedGate = rawRecord({
      status: "returned",
      rev: 3,
      return_to: "previous",
      returned_stage: "arch_review",
      outcome_reason: "Add rollback evidence",
      decided_by: CHECKER_A,
      decided_at: "2026-01-01T01:00:00Z",
      next_executable_stage: "arch_review",
      votes: [
        {
          id: "vote-1",
          gate_id: "00000000-0000-4000-8000-000000000100",
          user_id: CHECKER_A,
          actual_checker: CHECKER_A,
          role: "tech_manager",
          round: 1,
          result: "return",
          reason: "Add rollback evidence",
          proof: { type: "test", ref: "run/42" },
          separation_of_duties: true,
          separation_of_duties_override: false,
          voted_at: "2026-01-01T01:00:00Z",
        },
      ],
    });
    const { requests } = installFetch(
      Response.json(decisionEnvelope(returnedGate, ["vote"])),
    );
    const record = await collabGateApi.voteGate(
      "00000000-0000-4000-8000-000000000100",
      {
        result: "return",
        reason: "  Add rollback evidence  ",
        returnTo: "previous",
        proof: { type: "test", ref: "run/42", note: "" },
      },
      { rev: 2, idempotencyKey: "idem-vote-1" },
    );
    expect(record.result).toBe("returned");
    expect(record.status).toBe("returned");
    expect(record.reason).toBe("Add rollback evidence");
    expect(record.returned_stage).toBe("arch_review");
    expect(record.allowed_actions).toEqual(["vote"]);
    expect(record.votes).toHaveLength(1);
    expect(record.votes[0]).toMatchObject({
      actor_id: CHECKER_A,
      result: "return",
      reason: "Add rollback evidence",
    });
    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(
      `${COLLAB_API_BASE}/gates/00000000-0000-4000-8000-000000000100/vote`,
    );
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["If-Match"]).toBe("2");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-vote-1");
    expect(JSON.parse(String(request.init.body))).toEqual({
      result: "return",
      reason: "Add rollback evidence",
      return_to: "previous",
      proof: { type: "test", ref: "run/42" },
    });
  });

  it("accepts a legacy direct gate data vote response", async () => {
    installFetch(Response.json(envelope(rawRecord({ status: "passed", rev: 3 }), [])));
    const record = await collabGateApi.voteGate(
      "00000000-0000-4000-8000-000000000100",
      { result: "pass" },
      { rev: 2 },
    );
    expect(record.status).toBe("passed");
    expect(record.result).toBe("passed");
  });

  it("reopens a paused gate with If-Match, Idempotency-Key and optional body fields", async () => {
    const reopened = rawRecord({
      id: "00000000-0000-4000-8000-000000000200",
      rev: 1,
      round: 2,
      status: "pending",
      previous_gate_id: "00000000-0000-4000-8000-000000000100",
      actual_executor_user_id: ACTUAL_EXECUTOR,
    });
    const { requests } = installFetch(
      Response.json(envelope(reopened, []), { status: 201 }),
    );
    const record = await collabGateApi.reopenGate(
      "00000000-0000-4000-8000-000000000100",
      {
        proof: { type: "link", ref: " https://example.test/new ", note: "" },
        actualExecutorUserId: ` ${ACTUAL_EXECUTOR} `,
      },
      { rev: 4, idempotencyKey: "idem-reopen-1" },
    );
    expect(record.id).toBe("00000000-0000-4000-8000-000000000200");
    expect(record.round).toBe(2);
    expect(record.previous_gate_id).toBe("00000000-0000-4000-8000-000000000100");
    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(
      `${COLLAB_API_BASE}/gates/00000000-0000-4000-8000-000000000100/reopen`,
    );
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["If-Match"]).toBe("4");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-reopen-1");
    expect(JSON.parse(String(request.init.body))).toEqual({
      proof: { type: "link", ref: "https://example.test/new" },
      actual_executor_user_id: ACTUAL_EXECUTOR,
    });
  });

  it("rejects malformed write envelopes and surfaces API error codes", async () => {
    installFetch(Response.json({ data: "not-a-gate" }));
    await expect(
      collabGateApi.submitGate({
        scope,
        subject: { kind: "requirement", id: REQUIREMENT_ID },
        stage: "arch_review",
      }),
    ).rejects.toThrow(/Malformed response from POST \/api\/collab\/v1\/gates/);
    vi.unstubAllGlobals();

    installFetch(Response.json({ data: "not-a-decision" }));
    await expect(
      collabGateApi.voteGate(
        "00000000-0000-4000-8000-000000000100",
        { result: "pass" },
        { rev: 1 },
      ),
    ).rejects.toThrow(/Malformed response from POST \/api\/collab\/v1\/gates\//);
    vi.unstubAllGlobals();

    installFetch(
      Response.json(
        {
          code: "REV_CONFLICT",
          message: "changed",
          trace_id: "trace-conflict",
          retryable: false,
        },
        { status: 409, statusText: "Conflict" },
      ),
    );
    const conflict = await collabGateApi
      .voteGate(
        "00000000-0000-4000-8000-000000000100",
        { result: "pass" },
        { rev: 1 },
      )
      .catch((err: unknown) => err);
    expect(conflict).toMatchObject({ status: 409 });
    expect(errorCode(conflict)).toBe("REV_CONFLICT");
  });
});
