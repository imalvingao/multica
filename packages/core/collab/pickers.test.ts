// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../api";
import { ApiError } from "../api/errors";
import {
  exactPickerId,
  loadPickerPage,
  normalizePickerQuery,
  pickerErrorInfo,
  pickerQueryKey,
  resolvePickerOption,
  type PickerScope,
} from "./pickers";

const TENANT = "11111111-1111-4111-8111-111111111111";
const WORKSPACE = "22222222-2222-4222-8222-222222222222";
const PROJECT = "33333333-3333-4333-8333-333333333333";
const REQ = "44444444-4444-4444-8444-444444444444";

const scope: PickerScope = {
  kind: "workspace",
  tenantId: TENANT,
  workspaceId: WORKSPACE,
};

interface RecordedRequest {
  url: string;
  method: string;
  headers: Record<string, string>;
}

function fakeResponse(status: number, body: unknown, headers: Record<string, string> = {}) {
  const headerMap = new Map(Object.entries(headers).map(([key, value]) => [key.toLowerCase(), value]));
  const response = {
    ok: status >= 200 && status < 300,
    status,
    statusText: "status",
    headers: { get: (name: string) => headerMap.get(name.toLowerCase()) ?? null },
    json: async () => body,
    clone: () => response,
  };
  return response as unknown as Response;
}

let calls: RecordedRequest[] = [];
let responder: (url: URL) => Response = () => fakeResponse(200, {});
let client: ApiClient;

beforeEach(() => {
  calls = [];
  responder = () => fakeResponse(200, {});
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), "http://test.local");
      calls.push({
        url: String(input),
        method: init?.method ?? "GET",
        headers: (init?.headers ?? {}) as Record<string, string>,
      });
      return responder(url);
    }),
  );
  client = new ApiClient("http://test.local");
  setApiInstance(client);
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("normalizePickerQuery", () => {
  it("trims free text and caps it at 128 Unicode code points", () => {
    expect(normalizePickerQuery("  hello world  ")).toBe("hello world");
    const emoji = "🚀".repeat(200);
    expect(Array.from(normalizePickerQuery(emoji))).toHaveLength(128);
    expect(normalizePickerQuery("   ")).toBe("");
    expect(normalizePickerQuery(null)).toBe("");
  });

  it("compacts a pasted full UUID (whitespace removed, lowercased)", () => {
    const pasted = `  ${REQ.toUpperCase().split("").join("  ")}  `;
    expect(normalizePickerQuery(pasted)).toBe(REQ);
    expect(exactPickerId(pasted)).toBe(REQ);
    expect(exactPickerId("not-a-uuid")).toBeNull();
  });
});

describe("loadPickerPage", () => {
  it("loads requirements with scope, q, cursor, limit and explicit workspace headers", async () => {
    responder = () =>
      fakeResponse(200, {
        items: [
          { id: REQ, title: "Checkout", type: "feature", state: "draft", rev: 2 },
          { id: "bad-item" },
          { title: "missing id" },
        ],
        next_cursor: "cursor-2",
        trace_id: "trace",
      });
    const page = await loadPickerPage("requirement", {
      scope,
      q: "  checkout ",
      cursor: "cursor-1",
      limit: 20,
      filters: { type: "feature", state: "draft" },
    });
    expect(page.nextCursor).toBe("cursor-2");
    expect(page.items).toHaveLength(2);
    expect(page.items[0]).toMatchObject({
      kind: "requirement",
      id: REQ,
      label: "Checkout",
    });
    expect(page.items[0]?.hint).toContain("feature");
    const request = calls[0]!;
    const url = new URL(request.url);
    expect(url.pathname).toBe("/api/collab/v1/requirements");
    expect(url.searchParams.get("scope_kind")).toBe("workspace");
    expect(url.searchParams.get("tenant_id")).toBe(TENANT);
    expect(url.searchParams.get("workspace_id")).toBe(WORKSPACE);
    expect(url.searchParams.get("q")).toBe("checkout");
    expect(url.searchParams.get("cursor")).toBe("cursor-1");
    expect(url.searchParams.get("limit")).toBe("20");
    expect(url.searchParams.get("type")).toBe("feature");
    expect(url.searchParams.get("state")).toBe("draft");
    expect(url.searchParams.get("view")).toBe("all");
    expect(request.headers["X-Tenant-ID"]).toBe(TENANT);
    expect(request.headers["X-Workspace-ID"]).toBe(WORKSPACE);
    expect(request.headers["X-Workspace-Slug"]).toBe("");
  });

  it("falls back to an empty page for malformed envelopes", async () => {
    responder = () => fakeResponse(200, { items: "broken", next_cursor: 42 });
    const page = await loadPickerPage("epic", { scope });
    expect(page).toEqual({ items: [], nextCursor: null });
  });

  it("always sends q (even empty) for baselines and changes to enable pagination", async () => {
    responder = () =>
      fakeResponse(200, {
        items: [
          { id: "b1", no: 2, title: "First", state: "confirmed", requirement_id: REQ },
        ],
        next_cursor: "c2",
      });
    const page = await loadPickerPage("baseline", {
      scope,
      filters: { requirementId: REQ },
    });
    const url = new URL(calls[0]!.url);
    expect(url.pathname).toBe("/api/collab/v1/baselines");
    expect(url.searchParams.has("q")).toBe(true);
    expect(url.searchParams.get("q")).toBe("");
    expect(url.searchParams.get("requirement_id")).toBe(REQ);
    expect(page.items[0]).toMatchObject({ id: "b1", kind: "baseline" });
    expect(page.items[0]?.label).toContain("#2");

    await loadPickerPage("change", { scope, q: "rollback", filters: { requirementId: REQ } });
    const changeUrl = new URL(calls[1]!.url);
    expect(changeUrl.pathname).toBe("/api/collab/v1/changes");
    expect(changeUrl.searchParams.get("q")).toBe("rollback");
  });

  it("requests effective templates only and filters locally without sending q", async () => {
    responder = () =>
      fakeResponse(200, {
        items: [
          { id: "t1", name: "Feature request", type: "feature", rev: 3, state: "active" },
          { id: "t2", name: "Archived feature", type: "feature", rev: 2, state: "archived" },
        ],
        next_cursor: "next",
      });
    const page = await loadPickerPage("template", {
      scope,
      q: "feature",
      filters: { type: "feature", view: "effective" },
    });
    const url = new URL(calls[0]!.url);
    expect(url.pathname).toBe("/api/collab/v1/templates");
    expect(url.searchParams.get("view")).toBe("effective");
    expect(url.searchParams.get("type")).toBe("feature");
    expect(url.searchParams.has("q")).toBe(false);
    expect(page.items.map((item) => item.id)).toEqual(["t1"]);
    expect(page.nextCursor).toBe("next");

    await loadPickerPage("template", { scope, filters: { view: "versions" } });
    expect(new URL(calls[1]!.url).searchParams.get("view")).toBe("versions");
  });

  it("loads local directories and filters by name or id", async () => {
    const members = [
      { id: "m1", workspace_id: WORKSPACE, user_id: "u1", role: "member", name: "Alice", email: "alice@example.com" },
      { id: "m2", workspace_id: WORKSPACE, user_id: "u2", role: "member", name: "Bob", email: "bob@example.com" },
    ];
    const agents = [
      { id: "a1", workspace_id: WORKSPACE, name: "Planner", archived_at: null },
      { id: "a2", workspace_id: WORKSPACE, name: "Old agent", archived_at: "2026-01-01T00:00:00Z" },
    ];
    vi.spyOn(client, "listMembers").mockResolvedValue(members as never);
    vi.spyOn(client, "listAgents").mockResolvedValue(agents as never);

    const users = await loadPickerPage("user", { scope, q: "ali" });
    expect(users.items).toEqual([
      { kind: "user", id: "u1", label: "Alice", hint: "alice@example.com" },
    ]);
    expect(client.listMembers).toHaveBeenCalledWith(WORKSPACE);

    const restricted = await loadPickerPage("user", { scope, filters: { ids: ["u2"] } });
    expect(restricted.items.map((item) => item.id)).toEqual(["u2"]);

    const agentPage = await loadPickerPage("agent", { scope });
    expect(agentPage.items.map((item) => item.id)).toEqual(["a1"]);
    expect(client.listAgents).toHaveBeenCalledWith({ workspace_id: WORKSPACE });
  });

  it("lists visible workspaces filtered by tenant", async () => {
    vi.spyOn(client, "listWorkspaces").mockResolvedValue([
      { id: WORKSPACE, name: "Alpha", slug: "alpha", tenant_id: TENANT },
      { id: "w2", name: "Beta", slug: "beta", tenant_id: "other-tenant" },
      { id: "w3", name: "Legacy", slug: "legacy" },
    ] as never);
    const page = await loadPickerPage("workspace", {
      scope: { kind: "tenant", tenantId: TENANT },
    });
    expect(page.items.map((item) => item.id)).toEqual([WORKSPACE, "w3"]);
  });

  it("uses the exact issue endpoint for a pasted UUID and search/list otherwise", async () => {
    const getIssue = vi.spyOn(client, "getIssue").mockResolvedValue({
      id: REQ,
      title: "Fix checkout",
      identifier: "MUL-12",
      status: "todo",
    } as never);
    const exactPage = await loadPickerPage("issue", { scope, q: `  ${REQ.toUpperCase().split("").join("  ")}  ` });
    expect(getIssue).toHaveBeenCalledWith(REQ, {
      signal: undefined,
      workspace: { workspaceId: WORKSPACE },
    });
    expect(exactPage.items).toEqual([
      { kind: "issue", id: REQ, label: "Fix checkout", hint: "MUL-12 · todo" },
    ]);

    getIssue.mockRejectedValueOnce(new ApiError("missing", 404, "Not Found"));
    const missingPage = await loadPickerPage("issue", { scope, q: REQ });
    expect(missingPage.items).toEqual([]);

    const search = vi.spyOn(client, "searchIssues").mockResolvedValue({
      issues: [
        { id: REQ, title: "Fix checkout", identifier: "MUL-12", status: "todo" },
      ],
    } as never);
    const searchPage = await loadPickerPage("issue", { scope, q: "checkout", limit: 20 });
    expect(search).toHaveBeenCalledWith({
      q: "checkout",
      limit: 20,
      offset: 0,
      include_closed: true,
      allow_partial: true,
      signal: undefined,
      workspace: { workspaceId: WORKSPACE },
    });
    expect(searchPage.nextCursor).toBeNull();

    const list = vi.spyOn(client, "listIssues").mockResolvedValue({
      issues: [{ id: REQ, title: "Fix checkout", identifier: "MUL-12", status: "todo" }],
      total: 1,
    } as never);
    await loadPickerPage("issue", { scope });
    expect(list).toHaveBeenCalledWith({
      workspace_id: WORKSPACE,
      limit: 20,
      offset: 0,
    });
  });

  it("calls the read-only options endpoints with field, type and q", async () => {
    responder = () =>
      fakeResponse(200, {
        items: [
          { kind: "requirement", id: REQ, label: "Checkout", hint: "feature" },
          { kind: "requirement", id: "", label: "skip" },
        ],
        next_cursor: "",
        trace_id: "t",
      });
    const events = await loadPickerPage("event_entity", {
      scope,
      q: "checkout",
      filters: { eventEntityType: "requirement" },
    });
    const url = new URL(calls[0]!.url);
    expect(url.pathname).toBe("/api/collab/v1/events/options");
    expect(url.searchParams.get("field")).toBe("entity");
    expect(url.searchParams.get("entity_type")).toBe("requirement");
    expect(url.searchParams.get("q")).toBe("checkout");
    expect(events.items).toEqual([
      { kind: "requirement", id: REQ, label: "Checkout", hint: "feature" },
    ]);
    expect(events.nextCursor).toBeNull();

    await loadPickerPage("event_actor", {
      scope,
      filters: { eventActorType: "agent" },
    });
    const actorUrl = new URL(calls[1]!.url);
    expect(actorUrl.searchParams.get("field")).toBe("actor");
    expect(actorUrl.searchParams.get("actor_type")).toBe("agent");
    expect(actorUrl.searchParams.has("q")).toBe(false);

    await loadPickerPage("audit_actor", {
      scope,
      filters: { auditActorType: "user" },
    });
    const auditUrl = new URL(calls[2]!.url);
    expect(auditUrl.pathname).toBe("/api/collab/v1/audit/options");
    expect(auditUrl.searchParams.get("field")).toBe("actor");

    await loadPickerPage("context_task", {
      scope,
      filters: { asOf: "2026-12-30T00:00:00Z" },
    });
    const contextUrl = new URL(calls[3]!.url);
    expect(contextUrl.pathname).toBe("/api/collab/v1/context/options");
    expect(contextUrl.searchParams.get("as_of")).toBe("2026-12-30T00:00:00Z");
  });
});

describe("resolvePickerOption", () => {
  it("returns the exact matching id and ignores unrelated rows from a server that ignored q", async () => {
    let page = 1;
    responder = () => {
      const current = page;
      page += 1;
      return fakeResponse(200, {
        items:
          current === 1
            ? [{ id: "other-1", title: "Unrelated", type: "feature", state: "draft" }]
            : [{ id: REQ, title: "Target", type: "feature", state: "draft" }],
        next_cursor: current === 1 ? "p2" : null,
      });
    };
    const resolved = await resolvePickerOption("epic", REQ, { scope });
    expect(resolved?.id).toBe(REQ);
    expect(resolved?.label).toBe("Target");
    expect(calls).toHaveLength(2);
    expect(new URL(calls[0]!.url).searchParams.get("q")).toBe(REQ);
  });

  it("returns null when the id never matches", async () => {
    responder = () =>
      fakeResponse(200, {
        items: [{ id: "other-1", title: "Unrelated", type: "feature", state: "draft" }],
        next_cursor: null,
      });
    const resolved = await resolvePickerOption("epic", REQ, { scope });
    expect(resolved).toBeNull();
  });
});

describe("pickerQueryKey", () => {
  const base = {
    accountId: "user-a",
    tenantId: TENANT,
    workspaceId: WORKSPACE,
    kind: "requirement" as const,
    scope,
    filters: { type: "feature", state: "draft" },
    q: " checkout ",
    limit: 20,
  };

  it("normalizes q and sorts filters so equivalent requests share a cache entry", () => {
    const a = pickerQueryKey(base);
    const b = pickerQueryKey({
      ...base,
      q: "checkout",
      filters: { state: "draft", type: "feature" },
    });
    expect(a).toEqual(b);
  });

  it("isolates cache entries across account, scope, kind, filters and query", () => {
    const baseKey = pickerQueryKey(base);
    expect(pickerQueryKey({ ...base, accountId: "user-b" })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, tenantId: "other" })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, workspaceId: "other" })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, scope: { ...scope, kind: "project", projectId: PROJECT } })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, kind: "epic" })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, filters: { ...base.filters, type: "bug" } })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, q: "other" })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, cacheKey: "members:a" })).not.toEqual(baseKey);
    expect(pickerQueryKey({ ...base, cacheKey: "members:a" })).toEqual(
      pickerQueryKey({ ...base, cacheKey: "members:a" }),
    );
    expect(pickerQueryKey({ ...base, cacheKey: "members:a" })).not.toEqual(
      pickerQueryKey({ ...base, cacheKey: "members:b" }),
    );
  });
});

describe("pickerErrorInfo", () => {
  it("classifies permission, rate limit, validation and transient failures", () => {
    const forbidden = pickerErrorInfo(new ApiError("denied", 403, "Forbidden", { code: "DENIED" }));
    expect(forbidden).toMatchObject({ kind: "forbidden", retryable: false, status: 403 });

    const missing = pickerErrorInfo(new ApiError("missing", 404, "Not Found", { code: "NOT_FOUND" }));
    expect(missing).toMatchObject({ kind: "not_found", retryable: false });

    const limited = pickerErrorInfo(
      new ApiError("slow down", 429, "Too Many Requests", { code: "RATE_LIMIT" }, 1500),
    );
    expect(limited).toMatchObject({ kind: "rate_limited", retryable: true, retryAfterMs: 1500 });

    const mismatch = pickerErrorInfo(new ApiError("bad scope", 422, "Unprocessable", { code: "SCOPE_MISMATCH" }));
    expect(mismatch).toMatchObject({ kind: "scope_mismatch", retryable: false });

    const invalid = pickerErrorInfo(new ApiError("bad q", 400, "Bad Request", { code: "INVALID_FIELD" }));
    expect(invalid).toMatchObject({ kind: "invalid", retryable: false });

    const server = pickerErrorInfo(new ApiError("boom", 503, "Unavailable", undefined));
    expect(server).toMatchObject({ kind: "server", retryable: true });

    expect(pickerErrorInfo(new TypeError("Failed to fetch"))).toMatchObject({
      kind: "network",
      retryable: true,
    });
  });
});
