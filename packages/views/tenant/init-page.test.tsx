import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import {
  resetTenantContextForTests,
  setCurrentTenantId,
} from "@multica/core/tenant/store";
import { renderWithI18n } from "../test/i18n";

const api = vi.hoisted(() => ({
  listMine: vi.fn(),
  getTenant: vi.fn(),
  listMembers: vi.fn(),
  listWorkspaces: vi.fn(),
  listDirectory: vi.fn(),
  listJoinRequests: vi.fn(),
}));

const auth = vi.hoisted(() => ({ user: { id: "u1" } as { id: string } | null }));

vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: vi.fn(), replace: vi.fn() }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector?: (s: unknown) => unknown) => {
    const state = { user: auth.user, isLoading: false };
    return selector ? selector(state) : state;
  },
}));

vi.mock("@multica/core/tenant/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/tenant/api")>()),
  tenantApi: api,
  tenantWorkspaceApi: api,
  tenantAgentApi: api,
}));

import { TenantInitPage } from "./init-page";

const DETAIL = {
  id: "t1",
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

const TENANT_VIEW = {
  configured: true,
  rev: 3,
  generation: 2,
  enabled: true,
  base_url: "https://models.example.test",
  environment: "production",
  egress_permit: true,
  limits: {
    max_concurrency: 8,
    max_requests_per_minute: 120,
    max_cost_per_call_micros: 5000,
  },
  default_profiles: { issue: "fast" },
  profiles: [
    {
      id: "fast",
      label: "Fast",
      model: "model-fast",
      steps: ["issue"],
      enabled: true,
      max_input_bytes: 12000,
      max_output_tokens: 2048,
      max_cost_per_call_micros: 3000,
    },
  ],
  secret_configured: true,
  available: true,
  reason: null,
};

function installFetch() {
  const requests: { pathname: string; init: RequestInit }[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const pathname = new URL(String(input)).pathname;
    requests.push({ pathname, init: init ?? {} });
    if (pathname === "/api/tenants/t1/model-api") {
      return Response.json(TENANT_VIEW);
    }
    return new Response("unexpected", { status: 500 });
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return { requests, fetchMock };
}

function renderInitPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <TenantInitPage tenantId="t1" />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  resetTenantContextForTests();
  setCurrentTenantId("t1");
  auth.user = { id: "u1" };
  configStore.getState().setTenantConfig({
    tenant_mode: "tenant",
    onboarding_enabled: true,
  });
  api.listMine.mockResolvedValue({
    items: [
      {
        id: "t1",
        name: "Acme",
        status: "active",
        role: "admin",
        workspace_ids: [],
        pending: false,
      },
    ],
  });
  api.getTenant.mockResolvedValue(DETAIL);
});

afterEach(() => {
  cleanup();
  resetTenantContextForTests();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("TenantInitPage", () => {
  it("lets a tenant administrator without workspaces read the enterprise card from the governance shell using GET T only", async () => {
    const { requests } = installFetch();
    renderInitPage();

    expect(
      await screen.findByRole("link", { name: "Setup" }),
    ).toHaveAttribute("href", "/tenants/t1/init?tab=model-api");
    expect(
      await screen.findByRole("heading", { level: 3, name: "Enterprise configuration" }),
    ).toBeInTheDocument();
    expect(await screen.findByText("Fast")).toBeInTheDocument();
    expect(screen.getByText(/model-fast/)).toBeInTheDocument();
    expect(screen.getAllByText("https://models.example.test").length).toBeGreaterThan(0);
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByText("Workspace projection")).toBeNull();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.pathname).toBe("/api/tenants/t1/model-api");
    expect(requests[0]!.init.method).toBe("GET");
    expect(api.listWorkspaces).not.toHaveBeenCalled();
  });

  it("denies the direct route to a tenant member without requesting configuration", async () => {
    api.getTenant.mockResolvedValue({ ...DETAIL, my_role: "member" });
    api.listMine.mockResolvedValue({
      items: [
        {
          id: "t1",
          name: "Acme",
          status: "active",
          role: "member",
          workspace_ids: [],
          pending: false,
        },
      ],
    });
    const { requests } = installFetch();
    renderInitPage();

    expect(
      await screen.findByText("You do not have access to model API settings"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Setup" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Enterprise configuration" })).toBeNull();
    await waitFor(() => expect(requests).toEqual([]));
  });

  it("denies a suspended tenant administrator and hides the setup entry", async () => {
    api.getTenant.mockResolvedValue({ ...DETAIL, status: "suspended" });
    const { requests } = installFetch();
    renderInitPage();

    expect(
      await screen.findByText("You do not have access to model API settings"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Setup" })).toBeNull();
    expect(screen.getByText(/This enterprise is suspended/i)).toBeInTheDocument();
    await waitFor(() => expect(requests).toEqual([]));
  });
});
