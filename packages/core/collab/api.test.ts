// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "../api";
import {
  buildHandoverScopeObject,
  buildListPath,
  getHandover,
  getRequirementRoles,
  listHandovers,
} from "./api";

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
