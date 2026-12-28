// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../../api";
import { collabApi } from "./api";
import { collabErrorInfo, collabErrorKey } from "./errors";
import { defaultIterationEnd } from "./datetime";

const T = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const W = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
const P = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
const ITER = "44444444-4444-4444-8444-444444444444";
const REL = "55555555-5555-4555-8555-555555555555";
const PARENT = "55555555-5555-4555-8555-555555555551";
const scope = { kind: "project" as const, tenant_id: T, workspace_id: W, project_id: P };

const SCOPE_JSON = { kind: "project", tenant_id: T, workspace_id: W, project_id: P };

function iterationResponse(overrides: Record<string, unknown> = {}) {
  return {
    data: {
      id: ITER,
      scope: SCOPE_JSON,
      rev: 1,
      name: "Sprint 12",
      goal: "Deliver the first planning increment",
      requirement_ids: ["11111111-1111-4111-8111-111111111111"],
      start_at: "2027-01-04T00:00:00Z",
      end_at: "2027-01-25T00:00:00Z",
      state: "plan",
      source_version: 1,
      sync_status: "pending",
      sync_event_id: "66666666-6666-4666-8666-666666666673",
      synced_at: null,
      source: "demand",
      created_by: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      created_at: "2026-12-27T10:30:00Z",
      updated_at: "2026-12-27T10:30:00Z",
      ...overrides,
    },
    allowed_actions: ["update", "transition", "archive"],
    trace_id: "7d1f1a7c2f4e4a9c",
  };
}

function releaseResponse(overrides: Record<string, unknown> = {}) {
  return {
    data: {
      id: REL,
      scope: SCOPE_JSON,
      rev: 1,
      number: "1.2.0",
      name: "Payments patch",
      kind: "patch",
      parent: PARENT,
      main: "main",
      target: "release/1.2.0",
      must_merge: true,
      content: [{ kind: "baseline", id: "22222222-2222-4222-8222-222222222222" }],
      state: "plan",
      published_at: null,
      closed_at: null,
      source_version: 1,
      sync_status: "pending",
      sync_event_id: "66666666-6666-4666-8666-666666666674",
      synced_at: null,
      source: "demand",
      created_by: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      created_at: "2026-12-27T10:40:00Z",
      updated_at: "2026-12-27T10:40:00Z",
      ...overrides,
    },
    allowed_actions: ["update", "transition", "archive"],
    trace_id: "7d1f1a7c2f4e4a9c",
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
  setApiInstance(new ApiClient("http://collab.test"));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

function lastCall(): { url: string; init: RequestInit } {
  const call = fetchMock.mock.calls.at(-1);
  if (!call) throw new Error("fetch was not called");
  return { url: String(call[0]), init: (call[1] ?? {}) as RequestInit };
}

function headersOf(init: RequestInit): Record<string, string> {
  return (init.headers ?? {}) as Record<string, string>;
}

describe("collab contract simulation: iterations", () => {
  it("POST /iterations sends the contract body with Idempotency-Key and parses the envelope", async () => {
    fetchMock.mockResolvedValue(jsonResponse(iterationResponse(), 201));
    const input = {
      scope,
      name: "Sprint 12",
      start_at: "2027-01-04T00:00:00Z",
      end_at: defaultIterationEnd("2027-01-04T00:00:00Z")!,
    };
    const res = await collabApi.createIteration(input, { idempotencyKey: "idem-create-1" });

    const { url, init } = lastCall();
    expect(url).toBe("http://collab.test/api/collab/v1/iterations");
    expect(init.method).toBe("POST");
    expect(JSON.parse(String(init.body))).toEqual(input);
    const headers = headersOf(init);
    expect(headers["Idempotency-Key"]).toBe("idem-create-1");
    expect(headers["Content-Type"]).toBe("application/json");
    expect(headers["If-Match"]).toBeUndefined();

    expect(res.data.id).toBe(ITER);
    expect(res.data.scope).toEqual(scope);
    expect(res.data.state).toBe("plan");
    expect(res.data.goal).toBe("Deliver the first planning increment");
    expect(res.data.requirement_ids).toEqual(["11111111-1111-4111-8111-111111111111"]);
    expect(res.data.source).toBe("demand");
    expect(res.data.synced_at).toBeNull();
    expect(res.allowed_actions).toEqual(["update", "transition", "archive"]);
    expect(res.trace_id).toBe("7d1f1a7c2f4e4a9c");
  });

  it("POST /iterations sends goal and requirement_ids per contract v0.1.1", async () => {
    const reqId = "11111111-1111-4111-8111-111111111111";
    fetchMock.mockResolvedValue(
      jsonResponse(iterationResponse({ goal: "Ship v0.1.1", requirement_ids: [reqId] }), 201),
    );
    const input = {
      scope,
      name: "Sprint 12",
      goal: "Ship v0.1.1",
      requirement_ids: [reqId],
      start_at: "2027-01-04T00:00:00Z",
    };
    const res = await collabApi.createIteration(input, { idempotencyKey: "idem-v011" });
    expect(JSON.parse(String(lastCall().init.body))).toEqual(input);
    expect(res.data.goal).toBe("Ship v0.1.1");
    expect(res.data.requirement_ids).toEqual([reqId]);
  });

  it("PATCH /iterations/{id} sends whole-set requirement_ids replacements and [] to clear", async () => {
    const req1 = "11111111-1111-4111-8111-111111111111";
    const req2 = "11111111-1111-4111-8111-111111111112";
    fetchMock.mockResolvedValue(jsonResponse(iterationResponse({ rev: 2, requirement_ids: [req2, req1] })));
    await collabApi.updateIteration(ITER, { requirement_ids: [req2, req1] }, 1);
    expect(JSON.parse(String(lastCall().init.body))).toEqual({ requirement_ids: [req2, req1] });

    fetchMock.mockResolvedValue(jsonResponse(iterationResponse({ rev: 3, requirement_ids: [] })));
    const cleared = await collabApi.updateIteration(ITER, { requirement_ids: [] }, 2);
    expect(JSON.parse(String(lastCall().init.body))).toEqual({ requirement_ids: [] });
    expect(cleared.data.requirement_ids).toEqual([]);
  });

  it("PATCH /iterations/{id} sends goal updates including clearing to an empty string", async () => {
    fetchMock.mockResolvedValue(jsonResponse(iterationResponse({ rev: 2, goal: "" })));
    const res = await collabApi.updateIteration(ITER, { goal: "" }, 1);
    expect(JSON.parse(String(lastCall().init.body))).toEqual({ goal: "" });
    expect(res.data.goal).toBe("");
  });

  it("tolerates older payloads without goal or requirement_ids", async () => {
    const legacy = iterationResponse().data as Record<string, unknown>;
    delete legacy.goal;
    delete legacy.requirement_ids;
    fetchMock.mockResolvedValue(jsonResponse({ data: legacy, allowed_actions: [], trace_id: "t-old" }));
    const res = await collabApi.getIteration(ITER);
    expect(res.data.goal).toBe("");
    expect(res.data.requirement_ids).toEqual([]);
  });

  it("generates an Idempotency-Key when the caller does not supply one", async () => {
    fetchMock.mockResolvedValue(jsonResponse(iterationResponse(), 201));
    await collabApi.createIteration({
      scope,
      name: "Sprint 12",
      start_at: "2027-01-04T00:00:00Z",
    });
    const headers = headersOf(lastCall().init);
    expect(headers["Idempotency-Key"]).toMatch(/^[0-9a-f-]{36}$|^collab-/);
  });

  it("GET /iterations builds the scope query and pagination parameters", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({
        items: [iterationResponse().data],
        next_cursor: "eyJrIjoiMjAyNi0wMS0wMVQwMDowMDowMFoiLCJpIjoiLi4uIiwiZiI6Ii4uLiJ9",
        trace_id: "trace-list",
      }),
    );
    const page = await collabApi.listIterations({
      scope,
      state: "plan",
      cursor: "cur-1",
      limit: 50,
    });
    const { url } = lastCall();
    const parsed = new URL(url);
    expect(parsed.pathname).toBe("/api/collab/v1/iterations");
    expect(parsed.searchParams.get("scope_kind")).toBe("project");
    expect(parsed.searchParams.get("tenant_id")).toBe(T);
    expect(parsed.searchParams.get("workspace_id")).toBe(W);
    expect(parsed.searchParams.get("project_id")).toBe(P);
    expect(parsed.searchParams.get("state")).toBe("plan");
    expect(parsed.searchParams.get("cursor")).toBe("cur-1");
    expect(parsed.searchParams.get("limit")).toBe("50");
    expect(page.items).toHaveLength(1);
    expect(page.items[0]!.name).toBe("Sprint 12");
    expect(page.next_cursor).toContain("eyJ");
  });

  it("GET /iterations tolerates a list with missing next_cursor and no items", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ items: [] }));
    const page = await collabApi.listIterations({ scope: { kind: "tenant", tenant_id: T } });
    expect(page.items).toEqual([]);
    expect(page.next_cursor).toBeNull();
  });

  it("PATCH /iterations/{id} sends If-Match=rev and the patch body", async () => {
    fetchMock.mockResolvedValue(jsonResponse(iterationResponse({ rev: 2, name: "Sprint 13" })));
    const res = await collabApi.updateIteration(ITER, { name: "Sprint 13" }, 1, {
      idempotencyKey: "idem-patch-1",
    });
    const { url, init } = lastCall();
    expect(url).toBe(`http://collab.test/api/collab/v1/iterations/${ITER}`);
    expect(init.method).toBe("PATCH");
    expect(headersOf(init)["If-Match"]).toBe("1");
    expect(headersOf(init)["Idempotency-Key"]).toBe("idem-patch-1");
    expect(JSON.parse(String(init.body))).toEqual({ name: "Sprint 13" });
    expect(res.data.rev).toBe(2);
  });

  it("POST /iterations/{id}/transition sends the target state and reason", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(iterationResponse({ rev: 3, state: "in_progress" })),
    );
    const res = await collabApi.transitionIteration(
      ITER,
      { to: "in_progress", reason: "Rollover work requires another active sprint" },
      2,
    );
    const { url, init } = lastCall();
    expect(url).toBe(`http://collab.test/api/collab/v1/iterations/${ITER}/transition`);
    expect(init.method).toBe("POST");
    expect(headersOf(init)["If-Match"]).toBe("2");
    expect(JSON.parse(String(init.body))).toEqual({
      to: "in_progress",
      reason: "Rollover work requires another active sprint",
    });
    expect(res.data.state).toBe("in_progress");
  });

  it("surfaces 422 INVALID_EDGE and maps it to a localized key", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          code: "INVALID_EDGE",
          message: "transition not allowed",
          trace_id: "t-edge",
          retryable: false,
        },
        422,
      ),
    );
    let thrown: unknown;
    try {
      await collabApi.transitionIteration(ITER, { to: "completed" }, 1);
    } catch (err) {
      thrown = err;
    }
    const info = collabErrorInfo(thrown);
    expect(info.code).toBe("INVALID_EDGE");
    expect(info.status).toBe(422);
    expect(info.retryable).toBe(false);
    expect(collabErrorKey(thrown)).toBe("errors.invalid_edge");
  });

  it("surfaces 400 INVALID_FIELD field=scope as the locked-scope message", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          code: "INVALID_FIELD",
          message: "scope change is locked after sync",
          field: "scope",
          trace_id: "t-scope",
          retryable: false,
        },
        400,
      ),
    );
    let thrown: unknown;
    try {
      await collabApi.updateIteration(ITER, { scope: { kind: "tenant", tenant_id: T } }, 4);
    } catch (err) {
      thrown = err;
    }
    const info = collabErrorInfo(thrown);
    expect(info.code).toBe("INVALID_FIELD");
    expect(info.field).toBe("scope");
    expect(collabErrorKey(thrown)).toBe("errors.scope_locked");
  });

  it("surfaces 409 REV_CONFLICT from a stale If-Match", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          code: "REV_CONFLICT",
          message: "rev precondition failed; reload the resource and retry",
          trace_id: "t-rev",
          retryable: false,
        },
        409,
      ),
    );
    let thrown: unknown;
    try {
      await collabApi.updateIteration(ITER, { name: "Sprint 13" }, 1);
    } catch (err) {
      thrown = err;
    }
    expect(collabErrorInfo(thrown).code).toBe("REV_CONFLICT");
    expect(collabErrorKey(thrown)).toBe("errors.rev_conflict");
  });

  it("surfaces 404 NOT_FOUND without revealing existence", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({ code: "NOT_FOUND", message: "not found", trace_id: "t-404", retryable: false }, 404),
    );
    let thrown: unknown;
    try {
      await collabApi.getIteration(ITER);
    } catch (err) {
      thrown = err;
    }
    expect(collabErrorInfo(thrown).code).toBe("NOT_FOUND");
    expect(collabErrorKey(thrown)).toBe("errors.not_found");
  });

  it("throws on a malformed detail response instead of fabricating data", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ data: { id: ITER } }));
    await expect(collabApi.getIteration(ITER)).rejects.toThrow(/Malformed response/);
  });
});

describe("collab contract simulation: releases", () => {
  it("POST /releases sends the contract body with parent, must_merge and content", async () => {
    fetchMock.mockResolvedValue(jsonResponse(releaseResponse(), 201));
    const input = {
      scope,
      number: "1.2.0",
      name: "Payments patch",
      kind: "patch" as const,
      parent: PARENT,
      main: "main",
      target: "release/1.2.0",
      must_merge: true,
      content: [
        { kind: "baseline" as const, id: "22222222-2222-4222-8222-222222222222" },
        { kind: "change" as const, id: "88888888-8888-4888-8888-888888888888" },
        { kind: "story" as const, id: "99999999-9999-4999-8999-999999999999" },
      ],
    };
    const res = await collabApi.createRelease(input, { idempotencyKey: "idem-rel-1" });
    const { url, init } = lastCall();
    expect(url).toBe("http://collab.test/api/collab/v1/releases");
    expect(init.method).toBe("POST");
    expect(headersOf(init)["Idempotency-Key"]).toBe("idem-rel-1");
    expect(JSON.parse(String(init.body))).toEqual(input);
    expect(res.data.number).toBe("1.2.0");
    expect(res.data.name).toBe("Payments patch");
    expect(res.data.kind).toBe("patch");
    expect(res.data.parent).toBe(PARENT);
    expect(res.data.must_merge).toBe(true);
    expect(res.data.published_at).toBeNull();
    expect(res.data.closed_at).toBeNull();
  });

  it("GET /releases/{id} normalizes missing parent to null", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(releaseResponse({ parent: null, kind: "major", must_merge: false, content: [] })),
    );
    const res = await collabApi.getRelease(REL);
    expect(res.data.parent).toBeNull();
    expect(res.data.kind).toBe("major");
    expect(res.data.must_merge).toBe(false);
    expect(res.data.content).toEqual([]);
  });

  it("PATCH /releases/{id} sends release name and a valid parent UUID", async () => {
    const parent2 = "55555555-5555-4555-8555-555555555552";
    fetchMock.mockResolvedValue(
      jsonResponse(releaseResponse({ rev: 2, name: "Payments hotfix", parent: parent2 })),
    );
    const res = await collabApi.updateRelease(REL, { name: "Payments hotfix", parent: parent2 }, 1);
    expect(JSON.parse(String(lastCall().init.body))).toEqual({
      name: "Payments hotfix",
      parent: parent2,
    });
    expect(res.data.name).toBe("Payments hotfix");
    expect(res.data.parent).toBe(parent2);
  });

  it("maps 400 INVALID_FIELD field=parent to the parent error key", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          code: "INVALID_FIELD",
          message: "parent must be a UUID",
          field: "parent",
          trace_id: "t-parent",
          retryable: false,
        },
        400,
      ),
    );
    let thrown: unknown;
    try {
      await collabApi.updateRelease(REL, { parent: "" }, 2);
    } catch (err) {
      thrown = err;
    }
    const info = collabErrorInfo(thrown);
    expect(info.code).toBe("INVALID_FIELD");
    expect(info.field).toBe("parent");
    expect(collabErrorKey(thrown)).toBe("errors.parent_invalid");
  });

  it("tolerates an older release payload without name", async () => {
    const legacy = releaseResponse().data as Record<string, unknown>;
    delete legacy.name;
    fetchMock.mockResolvedValue(jsonResponse({ data: legacy, allowed_actions: [], trace_id: "t-old" }));
    const res = await collabApi.getRelease(REL);
    expect(res.data.name).toBe("");
  });

  it("POST /releases/{id}/transition surfaces 409 MERGE_REQUIRED on close", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse(
        {
          code: "MERGE_REQUIRED",
          message: "patch/temporary release cannot close until merge-back is complete",
          trace_id: "t-merge",
          retryable: false,
        },
        409,
      ),
    );
    let thrown: unknown;
    try {
      await collabApi.transitionRelease(REL, { to: "closed" }, 5);
    } catch (err) {
      thrown = err;
    }
    const info = collabErrorInfo(thrown);
    expect(info.code).toBe("MERGE_REQUIRED");
    expect(info.status).toBe(409);
    expect(collabErrorKey(thrown)).toBe("errors.merge_required");
  });

  it("maps 403 DENIED and 422 SCOPE_MISMATCH", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({ code: "DENIED", message: "denied", trace_id: "t-d", retryable: false }, 403),
    );
    await expect(
      collabApi.createRelease({ scope, number: "2.0.0", kind: "major", main: "main", target: "r/2", content: [] }),
    ).rejects.toMatchObject({ status: 403 });
    expect(collabErrorKey(new (await import("../../api/errors")).ApiError("x", 403, "", { code: "SCOPE_MISMATCH" }))).toBe(
      "errors.scope_mismatch",
    );
  });
});
