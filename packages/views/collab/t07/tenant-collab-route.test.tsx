import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient, setApiInstance } from "@multica/core/api";
import {
  getCurrentTenantId,
  resetTenantContextForTests,
  setCurrentTenantId,
} from "@multica/core/tenant/store";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { TenantConsoleShell } from "../../tenant";
import { IterationsPage } from "./iterations-page";
import { tenantCollabPaths } from "./paths";

const IDS = vi.hoisted(() => ({
  T: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  T2: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2",
  W: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
  ITER: "44444444-4444-4444-8444-444444444444",
  USER: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
  SYNC: "66666666-6666-4666-8666-666666666673",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (state: unknown) => unknown) => {
    const state = { user: { id: IDS.USER }, isLoading: false };
    return selector ? selector(state) : state;
  },
}));

vi.mock("@multica/core/paths", async (original) => {
  const actual = await original<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({
      id: IDS.W,
      tenant_id: IDS.T,
      slug: "acme",
      name: "Acme",
    }),
    useWorkspaceSlug: () => "acme",
  };
});

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const WORKSPACE = {
  id: IDS.W,
  name: "Acme",
  slug: "acme",
  tenant_id: IDS.T,
  created_at: "2026-01-01T00:00:00Z",
};

const TENANT_DETAIL = {
  id: IDS.T,
  name: "Acme",
  status: "active",
  source: "platform",
  contact_name: "Ada",
  contact_email: "ada@acme.test",
  contact_phone: "+1555",
  contact_title: null,
  application_note: null,
  review_note: null,
  reviewed_by: null,
  reviewed_at: null,
  submitted_at: null,
  activated_at: null,
  suspended_at: null,
  suspend_reason: null,
  authz_version: 1,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  my_role: "admin",
  workspaces: [],
};

const ITERATION = {
  id: IDS.ITER,
  scope: { kind: "workspace", tenant_id: IDS.T, workspace_id: IDS.W },
  rev: 1,
  name: "Sprint 12",
  goal: "Deliver the planning increment",
  requirement_ids: [],
  start_at: "2027-01-04T00:00:00Z",
  end_at: "2027-01-25T00:00:00Z",
  state: "plan",
  source_version: 1,
  sync_status: "pending",
  sync_event_id: IDS.SYNC,
  synced_at: null,
  source: "demand",
  created_by: IDS.USER,
  created_at: "2026-12-27T10:30:00Z",
  updated_at: "2026-12-27T10:30:00Z",
};

let fetchMock: ReturnType<typeof vi.fn>;
let collabHeaders: Array<Record<string, string>>;

beforeEach(() => {
  resetTenantContextForTests();
  collabHeaders = [];
  setApiInstance(new ApiClient("http://collab.test"));
  fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl);
    const method = (init?.method ?? "GET").toUpperCase();
    const headers = (init?.headers ?? {}) as Record<string, string>;
    if (method === "GET" && url.pathname === "/api/tenants") {
      return jsonResponse({
        items: [
          { id: IDS.T, name: "Acme", status: "active", role: "admin", workspace_ids: [IDS.W], pending: false },
          { id: IDS.T2, name: "Beta", status: "active", role: "member", workspace_ids: [], pending: false },
        ],
      });
    }
    if (method === "GET" && url.pathname === `/api/tenants/${IDS.T}`) {
      return jsonResponse(TENANT_DETAIL);
    }
    if (method === "GET" && url.pathname === "/api/workspaces") {
      return jsonResponse([WORKSPACE]);
    }
    if (method === "GET" && url.pathname === "/api/collab/v1/iterations") {
      collabHeaders.push(headers);
      return jsonResponse({ items: [ITERATION], next_cursor: null, trace_id: "trace-list" });
    }
    return jsonResponse({ code: "NOT_FOUND", message: "not found", trace_id: "t", retryable: false }, 404);
  });
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
  resetTenantContextForTests();
});

function makeNav(): NavigationAdapter {
  return {
    push: () => {},
    replace: () => {},
    back: () => {},
    pathname: `/tenants/${IDS.T}/collab/iterations`,
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path: string) => `http://collab.test${path}`,
  };
}

describe("tenant console collab direct route", () => {
  it("syncs a direct tenant URL over a stale tenant context before nested collab requests", async () => {
    // A stale tenant context (for example from the previously used tenant)
    // must not leak into collab API requests opened from the direct console URL.
    setCurrentTenantId(IDS.T2);
    expect(getCurrentTenantId()).toBe(IDS.T2);

    const queryClient = new QueryClient({
      defaultOptions: {
        queries: { retry: false, gcTime: 0, staleTime: 0 },
        mutations: { retry: false },
      },
    });
    renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <NavigationProvider value={makeNav()}>
          <TenantConsoleShell tenantId={IDS.T} section="collab">
            {() => (
              <IterationsPage tenantId={IDS.T} paths={tenantCollabPaths(IDS.T)} />
            )}
          </TenantConsoleShell>
        </NavigationProvider>
      </QueryClientProvider>,
    );

    expect(await screen.findByText("Sprint 12")).toBeInTheDocument();
    await waitFor(() => expect(collabHeaders.length).toBeGreaterThan(0));
    expect(getCurrentTenantId()).toBe(IDS.T);
    expect(collabHeaders[0]!["X-Tenant-ID"]).toBe(IDS.T);
    const listCall = fetchMock.mock.calls.find(([input]) =>
      String(input).includes("/api/collab/v1/iterations"),
    );
    expect(listCall).toBeDefined();
  });
});
