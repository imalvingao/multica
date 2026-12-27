import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient, setApiInstance } from "@multica/core/api";
import {
  getCurrentTenantId,
  resetTenantContextForTests,
} from "@multica/core/tenant/store";
import { renderWithI18n } from "../test/i18n";
import { TenantOverviewPage } from "./overview-page";

const nav = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }));

vi.mock("../navigation/context", () => ({
  useNavigation: () => nav,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (s: unknown) => unknown) => {
    const state = { user: { id: "u1" }, isLoading: false };
    return selector ? selector(state) : state;
  },
}));

const memberships = {
  items: [
    { id: "t1", name: "Acme", status: "active", role: "member", workspace_ids: ["ws1"], pending: false },
    { id: "t2", name: "Beta", status: "active", role: "member", workspace_ids: ["ws2"], pending: false },
  ],
};

const detail = {
  id: "t1",
  name: "Acme",
  status: "active",
  source: "platform",
  contact_name: "Ada",
  contact_email: "ada@acme.test",
  contact_phone: null,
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
  my_role: "member",
  workspaces: [],
};

let client: ApiClient;
let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  resetTenantContextForTests();
  nav.push.mockReset();
  nav.replace.mockReset();
  fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.endsWith("/api/tenants")) return Response.json(memberships);
    if (url.endsWith("/api/tenants/t1")) return Response.json(detail);
    return Response.json({ error: "not_found" }, { status: 404 });
  });
  vi.stubGlobal("fetch", fetchMock);
  client = new ApiClient("https://api.example.test");
  client.setTenantId("t1");
  setApiInstance(client);
});

afterEach(() => {
  cleanup();
  resetTenantContextForTests();
  vi.unstubAllGlobals();
});

describe("tenant switcher integration", () => {
  it("switches context, clears stale tenant caches, updates the header and navigates", async () => {
    const user = userEvent.setup();
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(["workspaces", "ws1"], [{ id: "ws1" }]);
    qc.setQueryData(["issues", "ws1"], [{ id: "issue-secret" }]);
    qc.setQueryData(["permissions", "ws1", "v3"], { role: "admin" });
    qc.setQueryData(["platform", "tenants"], [{ id: "t1" }]);
    qc.setQueryData(["me"], { id: "u1" });
    qc.setQueryData(["app-config", "billing-available"], true);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <TenantOverviewPage tenantId="t1" />
      </QueryClientProvider>,
    );

    const switcher = await screen.findByRole("combobox", { name: "Enterprise ID" });
    await user.click(switcher);
    await user.click(await screen.findByRole("option", { name: "Beta" }));

    await waitFor(() => expect(nav.push).toHaveBeenCalledWith("/tenants/t2"));
    expect(getCurrentTenantId()).toBe("t2");
    expect(client.getTenantId()).toBe("t2");

    expect(qc.getQueryData(["tenant", "t1", "detail"])).toBeUndefined();
    expect(qc.getQueryData(["workspaces", "ws1"])).toBeUndefined();
    expect(qc.getQueryData(["issues", "ws1"])).toBeUndefined();
    expect(qc.getQueryData(["permissions", "ws1", "v3"])).toBeUndefined();
    expect(qc.getQueryData(["platform", "tenants"])).toBeUndefined();
    expect(qc.getQueryData(["me"])).toEqual({ id: "u1" });
    expect(qc.getQueryData(["app-config", "billing-available"])).toBe(true);

    const roots = qc
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey[0]);
    expect(roots.every((root) => root === "me" || root === "app-config" || root === "tenant")).toBe(
      true,
    );
  });
});
