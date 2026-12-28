// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../../api";
import { ApiError } from "../../api/errors";
import {
  buildHandoverScopeObject,
  buildListPath,
  collabApi,
  getHandover,
  getRequirementRoles,
  listHandovers,
  newIdempotencyKey,
} from "./api";
import type { CollabScope } from "./types";

const TENANT = "11111111-1111-4111-8111-111111111111";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const USER = "44444444-4444-4444-8444-444444444444";

const scope: CollabScope = {
  kind: "workspace",
  tenant_id: TENANT,
  workspace_id: WORKSPACE,
};

interface RecordedRequest {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: BodyInit | null | undefined;
}

function fakeResponse(status: number, body: unknown, headers: Record<string, string> = {}) {
  const headerMap = new Map(
    Object.entries(headers).map(([key, value]) => [key.toLowerCase(), value]),
  );
  const response = {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 204 ? "No Content" : "status",
    headers: {
      get: (name: string) => headerMap.get(name.toLowerCase()) ?? null,
    },
    json: async () => body,
    blob: async () => new Blob([typeof body === "string" ? body : JSON.stringify(body)]),
    clone: () => response,
  };
  return response as unknown as Response;
}

let calls: RecordedRequest[] = [];
let nextResponse: () => Response = () => fakeResponse(200, {});

beforeEach(() => {
  calls = [];
  nextResponse = () => fakeResponse(200, {});
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method ?? "GET",
        headers: (init?.headers ?? {}) as Record<string, string>,
        body: init?.body,
      });
      return nextResponse();
    }),
  );
  setApiInstance(new ApiClient("http://test.local"));
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("collabApi requests", () => {
  it("lists requirements with scope query, view, filters and tenant header", async () => {
    nextResponse = () =>
      fakeResponse(200, {
        items: [{ id: "r1", title: "One" }],
        next_cursor: "next-1",
        trace_id: "t1",
      });
    const result = await collabApi.listRequirements({
      scope,
      view: "pending",
      state: "reviewing",
      type: "feature",
      handoverPending: true,
      cursor: "c1",
      limit: 20,
    });
    expect(result.items[0]).toMatchObject({ id: "r1", title: "One" });
    expect(result.next_cursor).toBe("next-1");
    const request = calls[0]!;
    expect(request.method).toBe("GET");
    const url = new URL(request.url);
    expect(url.pathname).toBe("/api/collab/v1/requirements");
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe(TENANT);
    expect(url.searchParams.get("workspace_id")).toBe(WORKSPACE);
    expect(url.searchParams.get("project_id")).toBeNull();
    expect(url.searchParams.get("view")).toBe("pending");
    expect(url.searchParams.get("state")).toBe("reviewing");
    expect(url.searchParams.get("type")).toBe("feature");
    expect(url.searchParams.get("handover_pending")).toBe("true");
    expect(url.searchParams.get("cursor")).toBe("c1");
    expect(url.searchParams.get("limit")).toBe("20");
    expect(request.headers["X-Tenant-ID"]).toBe(TENANT);
  });

  it("falls back to an empty page when a list payload is malformed", async () => {
    nextResponse = () => fakeResponse(200, { items: "broken", next_cursor: 42 });
    const result = await collabApi.listRequirements({ scope });
    expect(result).toEqual({ items: [], next_cursor: null, trace_id: "" });
  });

  it("creates a requirement with trimmed body and idempotency headers", async () => {
    nextResponse = () =>
      fakeResponse(200, {
        data: { id: "r1", title: "Title", state: "draft", rev: 1 },
        allowed_actions: ["update", "transition"],
        trace_id: "t2",
      });
    const result = await collabApi.createRequirement(
      {
        scope,
        type: " feature ",
        title: " Title ",
        owner: USER,
        priority: " high ",
        values: { background: " why " },
        roles: [{ role: "owner", user: USER }],
      },
      { idempotencyKey: "key-1" },
    );
    expect(result.data).toMatchObject({ id: "r1", state: "draft" });
    expect(result.allowed_actions).toEqual(["update", "transition"]);
    const request = calls[0]!;
    expect(request.method).toBe("POST");
    expect(new URL(request.url).pathname).toBe("/api/collab/v1/requirements");
    expect(request.headers["Idempotency-Key"]).toBe("key-1");
    expect(request.headers["X-Tenant-ID"]).toBe(TENANT);
    expect(request.headers["If-Match"]).toBeUndefined();
    expect(JSON.parse(String(request.body))).toEqual({
      scope,
      type: "feature",
      title: "Title",
      owner: USER,
      priority: "high",
      values: { background: "why" },
      roles: [{ role: "owner", users: [USER] }],
    });
  });

  it("transitions with integer If-Match and a generated idempotency key", async () => {
    nextResponse = () =>
      fakeResponse(200, {
        data: { id: "r1", state: "reviewing", rev: 4 },
        allowed_actions: ["transition"],
        trace_id: "t3",
      });
    await collabApi.transitionRequirement("r1", 3, {
      to: "reviewing",
      comment: " Ready ",
      values: { level: "p0" },
    });
    const request = calls[0]!;
    expect(request.method).toBe("POST");
    expect(new URL(request.url).pathname).toBe("/api/collab/v1/requirements/r1/transition");
    expect(request.headers["If-Match"]).toBe("3");
    expect(request.headers["Idempotency-Key"]).toBeTruthy();
    expect(request.headers["Idempotency-Key"]!.length).toBeLessThanOrEqual(255);
    expect(request.headers["X-Tenant-ID"]).toBeUndefined();
    expect(JSON.parse(String(request.body))).toEqual({
      to: "reviewing",
      comment: "Ready",
      values: { level: "p0" },
    });
  });

  it("surfaces the contract error envelope as ApiError", async () => {
    nextResponse = () =>
      fakeResponse(
        409,
        {
          code: "REV_CONFLICT",
          message: "revision changed",
          trace_id: "t4",
          retryable: false,
        },
        { "X-Trace-ID": "t4" },
      );
    await expect(
      collabApi.transitionRequirement("r1", 3, { to: "reviewing" }),
    ).rejects.toMatchObject({
      status: 409,
      body: { code: "REV_CONFLICT", trace_id: "t4", retryable: false },
    });
    await expect(
      collabApi.getRequirement("r1"),
    ).rejects.toBeInstanceOf(ApiError);
  });

  it("creates notes and reviews with JSON bodies", async () => {
    nextResponse = () =>
      fakeResponse(200, {
        data: { id: "n1", kind: "clarification", body: "Question" },
        allowed_actions: [],
        trace_id: "t5",
      });
    const note = await collabApi.createNote(
      "r1",
      3,
      { kind: "clarification", body: " Question ", file_ref: "file-1" },
      { idempotencyKey: "n-key" },
    );
    expect(note.data).toMatchObject({ id: "n1", kind: "clarification" });
    expect(new URL(calls[0]!.url).pathname).toBe("/api/collab/v1/requirements/r1/notes");
    expect(calls[0]!.headers["Idempotency-Key"]).toBe("n-key");
    expect(calls[0]!.headers["If-Match"]).toBe("3");
    expect(JSON.parse(String(calls[0]!.body))).toEqual({
      kind: "clarification",
      body: " Question ",
      file_ref: "file-1",
    });

    nextResponse = () =>
      fakeResponse(200, {
        data: { id: "v1", result: "passed", opinion: "Good" },
        allowed_actions: [],
        trace_id: "t6",
      });
    const review = await collabApi.createReview(
      "r1",
      4,
      { result: "passed", opinion: "Good" },
      { tenantId: TENANT },
    );
    expect(review.data).toMatchObject({ id: "v1", result: "passed" });
    expect(new URL(calls[1]!.url).pathname).toBe("/api/collab/v1/requirements/r1/reviews");
    expect(calls[1]!.headers["X-Tenant-ID"]).toBe(TENANT);
    expect(calls[1]!.headers["If-Match"]).toBe("4");
    expect(JSON.parse(String(calls[1]!.body))).toEqual({ result: "passed", opinion: "Good" });
  });

  it("lists notes, reviews, attachments, templates and events", async () => {
    nextResponse = () =>
      fakeResponse(200, { items: [], next_cursor: null, trace_id: "t" });
    await collabApi.listNotes("r1", { limit: 10 }, { tenantId: TENANT });
    await collabApi.listReviews("r1", undefined, { tenantId: TENANT });
    await collabApi.listAttachments(
      { scope, requirement_id: "r1" },
      { cursor: "c9" },
      { tenantId: TENANT },
    );
    await collabApi.listTemplates({ scope, type: "feature" }, { tenantId: TENANT });
    await collabApi.listEvents(
      { entity: "requirement:r1", since: "2026-01-01T00:00:00Z" },
      { tenantId: TENANT },
    );

    const urls = calls.map((call) => new URL(call.url));
    expect(urls[0]!.pathname).toBe("/api/collab/v1/requirements/r1/notes");
    expect(urls[0]!.searchParams.get("limit")).toBe("10");
    expect(urls[1]!.pathname).toBe("/api/collab/v1/requirements/r1/reviews");
    expect(urls[2]!.pathname).toBe("/api/collab/v1/attachments");
    expect(urls[2]!.searchParams.get("scope_kind")).toBe("workspace");
    expect(urls[2]!.searchParams.get("requirement_id")).toBe("r1");
    expect(urls[2]!.searchParams.get("cursor")).toBe("c9");
    expect(urls[3]!.pathname).toBe("/api/collab/v1/templates");
    expect(urls[3]!.searchParams.get("type")).toBe("feature");
    expect(urls[4]!.pathname).toBe("/api/collab/v1/events");
    expect(urls[4]!.searchParams.get("entity")).toBe("requirement:r1");
    expect(urls[4]!.searchParams.get("format")).toBe("json");
    expect(urls[4]!.searchParams.get("since")).toBe("2026-01-01T00:00:00Z");
    for (const call of calls) {
      expect(call.headers["X-Tenant-ID"]).toBe(TENANT);
    }
  });

  it("uploads attachments as multipart form data without a JSON content type", async () => {
    nextResponse = () =>
      fakeResponse(200, {
        data: { id: "a1", name: "spec.pdf", size: 3 },
        allowed_actions: [],
        trace_id: "t7",
      });
    const file = new File(["abc"], "spec.pdf", { type: "application/pdf" });
    const result = await collabApi.uploadAttachment(
      file,
      { scope, requirement_id: "r1" },
      { idempotencyKey: "a-key" },
    );
    expect(result.data).toMatchObject({ id: "a1", name: "spec.pdf" });
    const request = calls[0]!;
    expect(request.method).toBe("POST");
    expect(new URL(request.url).pathname).toBe("/api/collab/v1/attachments");
    expect(request.headers["Idempotency-Key"]).toBe("a-key");
    expect(request.headers["X-Tenant-ID"]).toBe(TENANT);
    expect(request.headers["Content-Type"]).toBeUndefined();
    expect(request.body).toBeInstanceOf(FormData);
    const form = request.body as FormData;
    expect(form.get("requirement_id")).toBe("r1");
    expect(form.get("scope_kind")).toBe("workspace");
    expect(form.get("tenant_id")).toBe(TENANT);
    expect(form.get("workspace_id")).toBe(WORKSPACE);
    expect(form.get("project_id")).toBeNull();
    expect(form.get("scope")).toBeNull();
    expect(form.get("file")).toBeInstanceOf(File);
  });

  it("downloads attachment blobs and fetches a single template", async () => {
    nextResponse = () => fakeResponse(200, "binary-body");
    const blob = await collabApi.downloadAttachment("a1", { tenantId: TENANT });
    expect(blob).toBeInstanceOf(Blob);
    expect(new URL(calls[0]!.url).pathname).toBe("/api/collab/v1/attachments/a1/download");
    expect(calls[0]!.headers["X-Tenant-ID"]).toBe(TENANT);

    nextResponse = () =>
      fakeResponse(200, {
        data: { id: "tpl-1", name: "Feature", fields: ["summary"] },
        allowed_actions: [],
        trace_id: "t8",
      });
    const tpl = await collabApi.getTemplate("tpl-1");
    expect(tpl.data.name).toBe("Feature");
    expect(tpl.data.fields[0]!.key).toBe("summary");
  });
});

describe("newIdempotencyKey", () => {
  it("produces a non-empty key within the contract length limit", () => {
    const key = newIdempotencyKey();
    expect(key.length).toBeGreaterThan(0);
    expect(key.length).toBeLessThanOrEqual(255);
    expect(newIdempotencyKey()).not.toBe(key);
  });
});

describe("collab API adapter helpers", () => {
  it("builds list paths with contract query parameters", () => {
    const path = buildListPath(
      {
        tenantId: "11111111-1111-4111-8111-111111111111",
        workspaceId: "22222222-2222-4222-8222-222222222222",
      },
      { limit: 20, cursor: "abc" },
    );
    expect(path).toContain("/api/collab/v1/handovers?");
    const query = new URLSearchParams(path.split("?")[1]);
    expect(query.get("scope_kind")).toBe("workspace");
    expect(query.get("tenant_id")).toBe("11111111-1111-4111-8111-111111111111");
    expect(query.get("workspace_id")).toBe("22222222-2222-4222-8222-222222222222");
    expect(query.get("limit")).toBe("20");
    expect(query.get("cursor")).toBe("abc");
  });

  it("builds scope objects and rejects missing tenant/project context", () => {
    expect(
      buildHandoverScopeObject({
        tenantId: "11111111-1111-4111-8111-111111111111",
        workspaceId: "22222222-2222-4222-8222-222222222222",
      }),
    ).toEqual({
      kind: "workspace",
      tenant_id: "11111111-1111-4111-8111-111111111111",
      workspace_id: "22222222-2222-4222-8222-222222222222",
    });
    expect(() =>
      buildHandoverScopeObject({ tenantId: null, workspaceId: "ws" }),
    ).toThrow(/tenant/);
    expect(() =>
      buildHandoverScopeObject({
        tenantId: "11111111-1111-4111-8111-111111111111",
        workspaceId: "ws",
        kind: "project",
      }),
    ).toThrow(/project/);
  });

  it("falls back to an empty list when the list response is malformed", async () => {
    const client = new ApiClient("");
    setApiInstance(client);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ unexpected: true }), { status: 200 })),
    );
    const result = await listHandovers({
      tenantId: "11111111-1111-4111-8111-111111111111",
      workspaceId: "22222222-2222-4222-8222-222222222222",
    });
    expect(result.items).toEqual([]);
    expect(result.next_cursor).toBe("");
    vi.unstubAllGlobals();
  });

  it("throws a readable error when a single-resource response is malformed", async () => {
    const client = new ApiClient("");
    setApiInstance(client);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ data: { id: "bad" } }), { status: 200 })),
    );
    await expect(getHandover("11111111-1111-4111-8111-111111111111")).rejects.toThrow(
      /Malformed response/,
    );
    vi.unstubAllGlobals();
  });
});

describe("getRequirementRoles", () => {
  it("requests the requirement and returns parsed role assignments", async () => {
    const client = new ApiClient("http://127.0.0.1:9999");
    setApiInstance(client);
    const fetchMock = vi.fn(
      async () =>
        new Response(
          JSON.stringify({
            data: {
              id: "11111111-1111-4111-8111-111111111111",
              roles: [
                {
                  role: "owner",
                  users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"],
                },
              ],
            },
          }),
          { status: 200 },
        ),
    );
    vi.stubGlobal("fetch", fetchMock);
    const roles = await getRequirementRoles("11111111-1111-4111-8111-111111111111");
    expect(roles).toEqual([
      { role: "owner", users: ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"] },
    ]);
    expect(String((fetchMock.mock.calls[0] as unknown[])[0])).toContain(
      "/api/collab/v1/requirements/11111111-1111-4111-8111-111111111111",
    );
    vi.unstubAllGlobals();
  });

  it("falls back to an empty role list for malformed responses", async () => {
    const client = new ApiClient("");
    setApiInstance(client);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ unexpected: true }), { status: 200 })),
    );
    await expect(
      getRequirementRoles("11111111-1111-4111-8111-111111111111"),
    ).resolves.toEqual([]);
    vi.unstubAllGlobals();
  });
});
