import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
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

const nav = vi.hoisted(() => ({
  search: "tab=model-api",
  hash: "",
  replace: vi.fn(),
  push: vi.fn(),
}));

vi.mock("../navigation/context", () => ({
  useNavigation: () => ({
    searchParams: new URLSearchParams(nav.search),
    hash: nav.hash,
    pathname: "/tenants/t1/settings",
    replace: nav.replace,
    push: nav.push,
  }),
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

import { TenantInitPage, tenantInitRedirectHref } from "./init-page";
import { TenantSettingsPage } from "./settings-page";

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
      <TenantSettingsPage tenantId="t1" />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  nav.search = "tab=model-api";
  nav.hash = "";
  nav.replace.mockReset();
  nav.push.mockReset();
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

describe("TenantInitPage legacy redirect", () => {
  it.each([
    ["", "/tenants/t1/settings?tab=model-api"],
    ["tab=model-api", "/tenants/t1/settings?tab=model-api"],
    ["tab=model-api&keep=1", "/tenants/t1/settings?tab=model-api&keep=1"],
  ])("redirects /tenants/t1/init?%s into tenant Settings", (search, expected) => {
    nav.search = search;
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <TenantInitPage tenantId="t1" />
      </QueryClientProvider>,
    );
    expect(nav.replace).toHaveBeenCalledWith(expected);
  });

  it("keeps the fragment and helper never targets the retired init path", () => {
    nav.search = "tab=model-api";
    nav.hash = "#model-api";
    expect(
      tenantInitRedirectHref("t1", new URLSearchParams(nav.search), nav.hash),
    ).toBe("/tenants/t1/settings?tab=model-api#model-api");
  });
});

describe("TenantSettingsPage model API tabs", () => {
  it("shows general enterprise settings by default with a Model API tab link", async () => {
    nav.search = "";
    installFetch();
    renderInitPage();
    expect(
      await screen.findByRole("link", { name: "Model API" }),
    ).toHaveAttribute("href", "/tenants/t1/settings?tab=model-api");
    expect(screen.getByRole("heading", { name: "Enterprise settings" })).toBeInTheDocument();
  });
});

describe("TenantInitPage", () => {
  it("lets a tenant administrator without workspaces edit the enterprise card from the governance shell using GET T only", async () => {
    const { requests } = installFetch();
    renderInitPage();

    const modelApiTab = await screen.findByRole("link", { name: "Model API" });
    expect(modelApiTab).toHaveAttribute("href", "/tenants/t1/settings?tab=model-api");
    expect(modelApiTab).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "Settings" })).toHaveAttribute(
      "href",
      "/tenants/t1/settings",
    );
    expect(
      await screen.findByRole("heading", { level: 3, name: "Enterprise configuration" }),
    ).toBeInTheDocument();
    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Label" })).toHaveValue("Fast");
    expect(screen.getByRole("textbox", { name: "Model" })).toHaveValue(
      "model-fast",
    );
    expect(
      screen.getByRole("textbox", { name: "Endpoint URL" }),
    ).toHaveValue("https://models.example.test");
    expect(
      screen.getByRole("switch", { name: "Enable model API" }),
    ).toHaveAttribute("aria-checked", "true");
    expect(screen.queryByText("Workspace projection")).toBeNull();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.pathname).toBe("/api/tenants/t1/model-api");
    expect(requests[0]!.init.method).toBe("GET");
    expect(api.listWorkspaces).not.toHaveBeenCalled();
  });

  it("saves the enterprise configuration from the governance shell with PUT T", async () => {
    const user = userEvent.setup();
    const requests: { pathname: string; init: RequestInit }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const pathname = new URL(String(input)).pathname;
        const requestInit = init ?? {};
        requests.push({ pathname, init: requestInit });
        if (pathname === "/api/tenants/t1/model-api" && (requestInit.method ?? "GET") === "GET") {
          return Response.json(TENANT_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api" && requestInit.method === "PUT") {
          const body = JSON.parse(String(requestInit.body));
          return Response.json({
            ...TENANT_VIEW,
            ...body,
            enabled: false,
            rev: 4,
            generation: 3,
            secret_configured: false,
            available: false,
            reason: "DISABLED",
          });
        }
        return new Response("unexpected", { status: 500 });
      }),
    );
    const client = new ApiClient("https://api.example.test");
    client.setToken("token-1");
    setApiInstance(client);
    renderInitPage();

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    await user.click(
      screen.getByRole("checkbox", { name: "Egress permitted" }),
    );
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    const dialog = await screen.findByTestId("model-api-save-dialog");
    expect(
      within(dialog).getByTestId("model-api-impact-egress"),
    ).toHaveTextContent(
      "Revoking egress permission disables the model API.",
    );
    await user.click(within(dialog).getByTestId("model-api-save-confirm"));
    await waitFor(() => {
      expect(
        requests.filter((request) => request.init.method === "PUT"),
      ).toHaveLength(1);
    });
    const put = requests.find((request) => request.init.method === "PUT")!;
    const headers = (put.init.headers ?? {}) as Record<string, string>;
    expect(headers["If-Match"]).toBe('"3"');
    expect(headers["Idempotency-Key"]).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i,
    );
    expect(JSON.parse(String(put.init.body))).toMatchObject({
      egress_permit: false,
      default_profiles: { issue: "fast" },
    });
    expect(
      await screen.findByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API configuration saved");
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
    expect(screen.queryByRole("link", { name: "Model API" })).toBeNull();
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
    expect(screen.queryByRole("link", { name: "Model API" })).toBeNull();
    expect(screen.getByText(/This enterprise is suspended/i)).toBeInTheDocument();
    await waitFor(() => expect(requests).toEqual([]));
  });
});
