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

function rawRecord(overrides: Record<string, unknown> = {}) {
  return {
    id: "gate-1",
    scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
    subject: { kind: "requirement", id: "req-1" },
    stage: "arch_review",
    stage_name: "Architecture review",
    template_id: "tpl-1",
    template_version: 2,
    template_rev: 3,
    snapshot: {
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
    },
    round: 1,
    result: "pending",
    roles: [
      {
        role: "tech_manager",
        users: ["00000000-0000-4000-8000-000000000002"],
        source: "project",
        mode: "all",
        exempt: false,
        blocked_reason: null,
        votes: [],
      },
    ],
    evidence: [],
    rev: 2,
    ...overrides,
  };
}

function envelope(data: Record<string, unknown>, allowed: string[] = ["vote"]) {
  return { data, allowed_actions: allowed, trace_id: "trace-1" };
}

const scope = makeCollabScope("workspace", "t1", "ws1");

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("stage gate API contract (mock fetch)", () => {
  it("lists gates with scope, view, status, stage, subject and cursor params", async () => {
    const { requests } = installFetch(
      Response.json({
        items: [rawRecord()],
        next_cursor: "20",
        trace_id: "trace-list",
      }),
    );
    const result = await collabGateApi.listGates({
      scope,
      view: "pending",
      status: "pending",
      stage: "arch_review",
      subjectKind: "requirement",
      subjectId: "req-1",
      limit: 20,
      cursor: "0",
    });

    expect(result.items).toHaveLength(1);
    expect(result.items[0]?.allowed_actions).toEqual([]);
    expect(result.items[0]?.snapshot.roles).toEqual(["tech_manager"]);
    expect(result.next_cursor).toBe("20");
    const request = requests[0]!;
    const url = new URL(request.url);
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/gates`);
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe("t1");
    expect(url.searchParams.get("workspace_id")).toBe("ws1");
    expect(url.searchParams.get("project_id")).toBeNull();
    expect(url.searchParams.get("view")).toBe("pending");
    expect(url.searchParams.get("status")).toBe("pending");
    expect(url.searchParams.get("stage")).toBe("arch_review");
    expect(url.searchParams.get("subject_kind")).toBe("requirement");
    expect(url.searchParams.get("subject_id")).toBe("req-1");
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

  it("gets a gate record and falls back safely on malformed bodies", async () => {
    const first = installFetch(Response.json(envelope(rawRecord(), ["vote"])));
    const record = await collabGateApi.getGate("gate/1");
    expect(new URL(first.requests[0]!.url).pathname).toBe(
      `${COLLAB_API_BASE}/gates/gate%2F1`,
    );
    expect(record.id).toBe("gate-1");
    expect(record.allowed_actions).toEqual(["vote"]);
    expect(record.roles[0]?.users).toEqual(["00000000-0000-4000-8000-000000000002"]);
    vi.unstubAllGlobals();

    installFetch(Response.json("not-an-envelope"));
    const fallback = await collabGateApi.getGate("gate-missing");
    expect(fallback.id).toBe("gate-missing");
    expect(fallback.allowed_actions).toEqual([]);
    expect(fallback.result).toBe("pending");
  });

  it("submits deliverables with Idempotency-Key and documented body", async () => {
    const { requests } = installFetch(
      Response.json(envelope(rawRecord({ id: "gate-new", result: "exempt" }), []), {
        status: 201,
      }),
    );
    const record = await collabGateApi.submitGate(
      {
        scope,
        subject: { kind: "requirement", id: "req-1" },
        stage: " arch_review ",
        proof: { type: "pr", ref: " https://example.test/pr/9 ", note: " Ready " },
      },
      { idempotencyKey: "idem-submit-1" },
    );
    expect(record.id).toBe("gate-new");
    expect(record.result).toBe("exempt");

    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/gates`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-submit-1");
    expect(request.init.headers?.["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.init.body))).toEqual({
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
      subject: { kind: "requirement", id: "req-1" },
      stage: "arch_review",
      proof: { type: "pr", ref: "https://example.test/pr/9", note: "Ready" },
    });
  });

  it("omits blank proof on submit and generates an Idempotency-Key when absent", async () => {
    const { requests } = installFetch(
      Response.json(envelope(rawRecord({ id: "gate-new" }))),
    );
    await collabGateApi.submitGate({
      scope,
      subject: { kind: "epic", id: "e-1" },
      stage: "arch_review",
      proof: { type: "link", ref: "   ", note: "" },
    });
    const request = requests[0]!;
    expect(request.init.headers?.["Idempotency-Key"]).toBeTruthy();
    expect(JSON.parse(String(request.init.body))).not.toHaveProperty("proof");
  });

  it("votes with If-Match, Idempotency-Key, trimmed reason and serialized proof", async () => {
    const { requests } = installFetch(
      Response.json(envelope(rawRecord({ result: "returned", rev: 3 }))),
    );
    const record = await collabGateApi.voteGate(
      "gate-1",
      {
        result: "return",
        reason: "  Add rollback evidence  ",
        returnTo: "previous",
        proof: { type: "test", ref: "run/42", note: "" },
      },
      { rev: 2, idempotencyKey: "idem-vote-1" },
    );
    expect(record.result).toBe("returned");
    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(
      `${COLLAB_API_BASE}/gates/gate-1/vote`,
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

  it("rejects malformed write envelopes and surfaces API error codes", async () => {
    installFetch(Response.json({ data: "not-a-gate" }));
    await expect(
      collabGateApi.submitGate({
        scope,
        subject: { kind: "requirement", id: "r1" },
        stage: "arch_review",
      }),
    ).rejects.toThrow(/Malformed response from POST \/api\/collab\/v1\/gates/);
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
      .voteGate("gate-1", { result: "pass" }, { rev: 1 })
      .catch((err: unknown) => err);
    expect(conflict).toMatchObject({ status: 409 });
    expect(errorCode(conflict)).toBe("REV_CONFLICT");
  });
});
