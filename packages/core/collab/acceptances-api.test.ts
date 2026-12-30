// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { setApiInstance } from "../api";
import { ApiClient } from "../api/client";
import { COLLAB_API_BASE } from "./api";
import { collabAcceptanceApi } from "./acceptances-api";
import { makeCollabScope } from "./schema";

type CapturedRequest = {
  url: string;
  init: { method?: string; headers?: Record<string, string>; body?: string; signal?: AbortSignal };
};

function installFetch(...responses: Response[]) {
  const requests: CapturedRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    requests.push({ url: String(input), init: (init ?? {}) as CapturedRequest["init"] });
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
const USER_A = "00000000-0000-4000-8000-000000000001";
const ACCEPTANCE_ID = "00000000-0000-4000-8000-000000000100";
const WORKSPACE_SCOPE = makeCollabScope("workspace", "t1", "ws1");
const PROJECT_SCOPE = makeCollabScope("project", "t1", "ws1", "p1");

function rawRecord(overrides: Record<string, unknown> = {}) {
  return {
    id: ACCEPTANCE_ID,
    scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
    rev: 2,
    subject: { kind: "requirement", id: REQUIREMENT_ID },
    key: "qa_acceptance",
    name: "QA acceptance",
    kind: "stage_acceptance",
    round: 1,
    status: "pending",
    source: "configured_role",
    fallback_source: "configured_role",
    decision_source: "stage",
    assignees: [USER_A],
    roles: ["qa"],
    criteria: "All checks pass",
    evidence_required: true,
    return_to: "S3",
    created_by: USER_A,
    updated_by: USER_A,
    created_by_kind: "user",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    allowed_actions: [],
    ...overrides,
  };
}

function envelope(data: Record<string, unknown>, allowed: string[] = ["decide"]) {
  return { data, allowed_actions: allowed, trace_id: "trace-1" };
}

function decisionEnvelope(record: Record<string, unknown>, allowed: string[] = []) {
  return {
    data: {
      acceptance: record,
      id: record.id,
      scope: record.scope,
      rev: record.rev,
      result: "passed",
      round: 1,
      actual_acceptor: USER_A,
      source: "configured_role",
      event_id: "event-1",
    },
    allowed_actions: allowed,
    trace_id: "trace-decide",
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("acceptance API contract (mock fetch)", () => {
  it("lists acceptances with scope, filters, comma values, pagination and abort signal", async () => {
    const { requests } = installFetch(
      Response.json({
        items: [rawRecord({ proof: { type: "link", ref: " https://example.test/run ", note: " ok " } })],
        next_cursor: "20",
        trace_id: "trace-list",
      }),
    );
    const controller = new AbortController();
    const result = await collabAcceptanceApi.listAcceptances(
      {
        scope: WORKSPACE_SCOPE,
        view: "pending",
        status: ["pending", "returned"],
        kind: ["stage_acceptance", "final_acceptance"],
        subjectKind: "requirement",
        subjectId: REQUIREMENT_ID,
        key: "qa_acceptance",
        limit: 20,
        cursor: "0",
      },
      controller.signal,
    );

    expect(result.items).toHaveLength(1);
    expect(result.items[0]?.status).toBe("pending");
    expect(result.items[0]?.result).toBe("pending");
    expect(result.items[0]?.state).toBe("pending");
    expect(result.items[0]?.proof).toEqual({
      type: "link",
      ref: "https://example.test/run",
      note: "ok",
    });
    expect(result.next_cursor).toBe("20");

    const request = requests[0]!;
    const url = new URL(request.url);
    expect(url.pathname).toBe(`${COLLAB_API_BASE}/acceptances`);
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe("t1");
    expect(url.searchParams.get("workspace_id")).toBe("ws1");
    expect(url.searchParams.get("project_id")).toBeNull();
    expect(url.searchParams.get("view")).toBe("pending");
    expect(url.searchParams.get("status")).toBe("pending,returned");
    expect(url.searchParams.get("kind")).toBe("stage_acceptance,final_acceptance");
    expect(url.searchParams.get("subject_kind")).toBe("requirement");
    expect(url.searchParams.get("subject_id")).toBe(REQUIREMENT_ID);
    expect(url.searchParams.get("key")).toBe("qa_acceptance");
    expect(url.searchParams.get("limit")).toBe("20");
    expect(url.searchParams.get("cursor")).toBe("0");
    expect(request.init.method).toBe("GET");
    expect(request.init.signal).toBe(controller.signal);
    expect(request.init.headers?.Authorization).toBe("Bearer token-1");
  });

  it("encodes project scope, defaults view to all and falls back safely on malformed lists", async () => {
    const { requests } = installFetch(
      Response.json({ items: "not-an-array", next_cursor: 12, trace_id: 7 }),
    );
    const result = await collabAcceptanceApi.listAcceptances({ scope: PROJECT_SCOPE });
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBe("");
    expect(result.trace_id).toBe("");
    const url = new URL(requests[0]!.url);
    expect(url.searchParams.get("scope_kind")).toBe("project");
    expect(url.searchParams.get("workspace_id")).toBe("ws1");
    expect(url.searchParams.get("project_id")).toBe("p1");
    expect(url.searchParams.get("view")).toBe("all");

    vi.unstubAllGlobals();
    const tenant = installFetch(Response.json("not-an-object"));
    const tenantResult = await collabAcceptanceApi.listAcceptances({
      scope: makeCollabScope("tenant", "t1"),
    });
    expect(tenantResult.items).toEqual([]);
    const tenantUrl = new URL(tenant.requests[0]!.url);
    expect(tenantUrl.searchParams.get("workspace_id")).toBeNull();
    expect(tenantUrl.searchParams.get("project_id")).toBeNull();
  });

  it("gets an acceptance with allowed_actions and falls back safely on malformed bodies", async () => {
    const first = installFetch(
      Response.json(envelope(rawRecord({ allowed_actions: ["view"] }), ["decide"])),
    );
    const record = await collabAcceptanceApi.getAcceptance("acc/1");
    expect(new URL(first.requests[0]!.url).pathname).toBe(
      `${COLLAB_API_BASE}/acceptances/acc%2F1`,
    );
    expect(record.id).toBe(ACCEPTANCE_ID);
    expect(record.allowed_actions).toEqual(["decide"]);
    expect(record.assignees).toEqual([USER_A]);
    vi.unstubAllGlobals();

    installFetch(Response.json("not-an-envelope"));
    const fallback = await collabAcceptanceApi.getAcceptance("acc-missing");
    expect(fallback.id).toBe("acc-missing");
    expect(fallback.status).toBe("pending");
    expect(fallback.allowed_actions).toEqual([]);
  });

  it("creates acceptances with serialized body, trimmed proof and Idempotency-Key", async () => {
    const { requests } = installFetch(
      Response.json(
        envelope(
          rawRecord({
            id: "00000000-0000-4000-8000-000000000101",
            key: "design_review",
            kind: "stage_acceptance",
            roles: ["tech_manager"],
            assignees: [USER_A],
            proof: { type: "link", ref: "https://example.test/design", note: "spec" },
          }),
          [],
        ),
        { status: 201 },
      ),
    );
    const record = await collabAcceptanceApi.createAcceptance(
      {
        scope: WORKSPACE_SCOPE,
        subject: { kind: "requirement", id: ` ${REQUIREMENT_ID} ` },
        key: " design_review ",
        kind: "stage_acceptance",
        name: " Design review ",
        criteria: " Architecture matches ",
        roles: [" tech_manager ", "  "],
        assignees: [` ${USER_A} `, ""],
        proof: { type: "link", ref: " https://example.test/design ", note: " spec " },
      },
      { idempotencyKey: "idem-create-1" },
    );
    expect(record.id).toBe("00000000-0000-4000-8000-000000000101");
    expect(record.key).toBe("design_review");
    expect(record.allowed_actions).toEqual([]);

    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(`${COLLAB_API_BASE}/acceptances`);
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-create-1");
    expect(request.init.headers?.["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.init.body))).toEqual({
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      key: "design_review",
      kind: "stage_acceptance",
      name: "Design review",
      criteria: "Architecture matches",
      roles: ["tech_manager"],
      assignees: [USER_A],
      proof: { type: "link", ref: "https://example.test/design", note: "spec" },
    });
  });

  it("serializes proof ref when the optional note is omitted", async () => {
    const { requests } = installFetch(
      Response.json(envelope(rawRecord({ id: "acc-no-note" }), []), { status: 201 }),
    );
    await collabAcceptanceApi.createAcceptance({
      scope: WORKSPACE_SCOPE,
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      kind: "final_acceptance",
      proof: { type: "link", ref: " https://example.test/evidence " } as never,
    });
    const body = JSON.parse(String(requests[0]!.init.body));
    expect(body.proof).toEqual({ type: "link", ref: "https://example.test/evidence" });
  });

  it("omits blank proof and generates an Idempotency-Key; rejects malformed create responses", async () => {
    const { requests } = installFetch(Response.json(envelope(rawRecord({ id: "acc-new" }))));
    await collabAcceptanceApi.createAcceptance({
      scope: WORKSPACE_SCOPE,
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      kind: "final_acceptance",
      proof: { type: "link", ref: "   ", note: "ignored" },
    });
    const request = requests[0]!;
    expect(request.init.headers?.["Idempotency-Key"]).toBeTruthy();
    const body = JSON.parse(String(request.init.body));
    expect(body).not.toHaveProperty("proof");
    expect(body).not.toHaveProperty("key");
    expect(body).toMatchObject({
      scope: { kind: "workspace", tenant_id: "t1", workspace_id: "ws1" },
      subject: { kind: "requirement", id: REQUIREMENT_ID },
      kind: "final_acceptance",
    });

    vi.unstubAllGlobals();
    installFetch(Response.json({ data: "not-a-record" }));
    await expect(
      collabAcceptanceApi.createAcceptance({
        scope: WORKSPACE_SCOPE,
        subject: { kind: "requirement", id: REQUIREMENT_ID },
        kind: "final_acceptance",
      }),
    ).rejects.toThrow(/Malformed response from POST \/api\/collab\/v1\/acceptances/);
  });

  it("decides with If-Match rev, Idempotency-Key and body, and parses the decision view", async () => {
    const decided = rawRecord({
      status: "passed",
      rev: 3,
      reason: "Looks good",
      opinion: "Looks good",
      decided_by: USER_A,
      actual_acceptor: USER_A,
      decided_at: "2026-01-01T02:00:00Z",
      proof: { type: "test", ref: "pnpm test", note: "green" },
    });
    const { requests } = installFetch(
      Response.json(decisionEnvelope(decided, ["view"])),
    );
    const record = await collabAcceptanceApi.decideAcceptance(
      ACCEPTANCE_ID,
      {
        result: "passed",
        reason: " Looks good ",
        proof: { type: "test", ref: " pnpm test ", note: " green " },
      },
      { rev: 2, idempotencyKey: "idem-decide-1" },
    );
    expect(record.status).toBe("passed");
    expect(record.rev).toBe(3);
    expect(record.decided_by).toBe(USER_A);
    expect(record.actual_acceptor).toBe(USER_A);
    expect(record.proof).toEqual({ type: "test", ref: "pnpm test", note: "green" });
    expect(record.allowed_actions).toEqual(["view"]);

    const request = requests[0]!;
    expect(new URL(request.url).pathname).toBe(
      `${COLLAB_API_BASE}/acceptances/${ACCEPTANCE_ID}/decide`,
    );
    expect(request.init.method).toBe("POST");
    expect(request.init.headers?.["If-Match"]).toBe("2");
    expect(request.init.headers?.["Idempotency-Key"]).toBe("idem-decide-1");
    expect(JSON.parse(String(request.init.body))).toEqual({
      result: "passed",
      reason: "Looks good",
      proof: { type: "test", ref: "pnpm test", note: "green" },
    });
  });

  it("accepts a plain acceptance view from decide, supports opinion-only input, and rejects malformed decisions", async () => {
    const { requests } = installFetch(
      Response.json(
        decisionEnvelope(rawRecord({ status: "returned", rev: 3, reason: "Need evidence" }), []),
      ),
    );
    const record = await collabAcceptanceApi.decideAcceptance(
      ACCEPTANCE_ID,
      { result: "returned", opinion: " Need evidence " },
      { rev: 2 },
    );
    expect(record.status).toBe("returned");
    expect(record.reason).toBe("Need evidence");
    expect(record.returned_to).toBe("S3");
    const body = JSON.parse(String(requests[0]!.init.body));
    expect(requests[0]!.init.headers?.["Idempotency-Key"]).toBeTruthy();
    expect(body.result).toBe("returned");
    expect(body).not.toHaveProperty("proof");

    vi.unstubAllGlobals();
    installFetch(Response.json({ data: rawRecord({ status: "passed", rev: 3 }) }));
    const plain = await collabAcceptanceApi.decideAcceptance(
      ACCEPTANCE_ID,
      { result: "passed" },
      { rev: 2 },
    );
    expect(plain.status).toBe("passed");

    vi.unstubAllGlobals();
    installFetch(Response.json({ data: [] }));
    await expect(
      collabAcceptanceApi.decideAcceptance(ACCEPTANCE_ID, { result: "passed" }, { rev: 2 }),
    ).rejects.toThrow(/Malformed response from POST/);
  });
});
