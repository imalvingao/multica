import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { modelApiKeys } from "@multica/core/model-api";
import { renderWithI18n } from "../../test/i18n";
import { ModelApiScopeProvider, type ModelApiScopeValue } from "./model-api-scope";
import type { ModelApiAccess } from "./model-api-access";
import { ModelApiTab } from "./model-api-tab";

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

const WORKSPACE_VIEW = {
  configured: true,
  rev: 7,
  generation: 4,
  enabled: true,
  base_url: "https://models.example.test",
  environment: "production",
  limits: TENANT_VIEW.limits,
  default_profiles: { issue: "fast" },
  profiles: TENANT_VIEW.profiles,
  available: true,
  reason: null,
  choice_rev: 9,
  choices: { issue: "fast", epic: "" },
  invalid_steps: ["story"],
};

const EMPTY_VIEW = {
  configured: false,
  rev: 0,
  generation: 0,
  enabled: false,
  base_url: "",
  environment: "",
  limits: null,
  default_profiles: {},
  profiles: [],
  available: false,
  reason: "MISSING",
};

const EMPTY_WORKSPACE_VIEW = {
  configured: false,
  rev: 0,
  generation: 0,
  enabled: false,
  base_url: "",
  environment: "",
  limits: null,
  default_profiles: {},
  profiles: [],
  available: false,
  reason: "MISSING",
  choice_rev: 0,
  choices: {},
  invalid_steps: [],
};

const ADMIN_ACCESS: ModelApiAccess = {
  status: "resolved",
  userId: "u1",
  tenantId: "t1",
  workspaceId: "ws1",
  canViewTenant: true,
  canViewWorkspace: true,
  canViewAny: true,
};

type Handler = (
  pathname: string,
  init: RequestInit,
) => Response | Promise<Response>;

function installFetch(handler: Handler) {
  const requests: { pathname: string; init: RequestInit }[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input));
    const requestInit = init ?? {};
    requests.push({ pathname: url.pathname, init: requestInit });
    return handler(url.pathname, requestInit);
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return { requests, fetchMock };
}

let qc: QueryClient;

function renderTab(
  scope: Partial<ModelApiScopeValue> & { access: ModelApiAccess },
) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const value: ModelApiScopeValue = {
    surface: "workspace",
    tenantId: "t1",
    workspaces: undefined,
    ...scope,
  } as ModelApiScopeValue;
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <ModelApiScopeProvider
        surface={value.surface}
        tenantId={value.tenantId}
        access={value.access}
      >
        <ModelApiTab />
      </ModelApiScopeProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  qc = new QueryClient();
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("ModelApiTab tenant surface", () => {
  it("renders the enterprise read-only card from GET T without requesting the workspace projection", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        return Response.json(TENANT_VIEW);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "tenant",
      tenantId: "t1",
      access: {
        ...ADMIN_ACCESS,
        workspaceId: null,
        canViewWorkspace: false,
        canViewAny: false,
      },
    });

    expect(await screen.findByText("Fast")).toBeInTheDocument();
    expect(screen.getByText("Enterprise configuration")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Model API" })).toBeInTheDocument();
    expect(screen.getAllByText("Enabled").length).toBeGreaterThan(0);
    expect(screen.getByText("Available")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
    expect(screen.getAllByText("https://models.example.test").length).toBeGreaterThan(0);
    expect(screen.getAllByText("production").length).toBeGreaterThan(0);
    expect(screen.getByText("Configured")).toBeInTheDocument();
    expect(screen.getByText("120")).toBeInTheDocument();
    expect(screen.getByText("Fast")).toBeInTheDocument();
    expect(screen.getByText(/model-fast/)).toBeInTheDocument();
    expect(screen.queryByText("Egress permitted")).toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.pathname).toBe("/api/tenants/t1/model-api");
    expect(requests[0]!.init.method).toBe("GET");
    expect(screen.queryByText("Workspace projection")).not.toBeInTheDocument();
  });

  it("sends no request while access is loading or denied on the tenant surface", () => {
    const { fetchMock } = installFetch(() => Response.json(TENANT_VIEW));
    const loading = renderTab({
      surface: "tenant",
      tenantId: "t1",
      access: {
        status: "loading",
        userId: "u1",
        tenantId: "t1",
        workspaceId: null,
        canViewTenant: false,
        canViewWorkspace: false,
        canViewAny: false,
      },
    });
    expect(
      screen.getByRole("status", { name: "Loading model API configuration" }),
    ).toHaveAttribute("aria-busy", "true");
    expect(fetchMock).not.toHaveBeenCalled();
    loading.unmount();

    renderTab({
      surface: "tenant",
      tenantId: "t1",
      access: {
        ...ADMIN_ACCESS,
        canViewTenant: false,
        canViewWorkspace: false,
        canViewAny: false,
      },
    });
    expect(
      screen.getByText("You do not have access to model API settings"),
    ).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe("ModelApiTab workspace surface", () => {
  it("shows a workspace admin the read-only enterprise projection from GET W only", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(WORKSPACE_VIEW);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "workspace",
      tenantId: null,
      access: {
        ...ADMIN_ACCESS,
        canViewTenant: false,
        canViewWorkspace: true,
        canViewAny: true,
      },
    });

    expect(await screen.findByText("Fast")).toBeInTheDocument();
    expect(screen.getByText("Workspace projection")).toBeInTheDocument();
    expect(
      screen.getByText(/managed by a tenant administrator and are read-only/),
    ).toBeInTheDocument();
    expect(screen.getByText("Workspace")).toBeInTheDocument();
    expect(screen.getByText("7")).toBeInTheDocument();
    expect(screen.getByText("4")).toBeInTheDocument();
    expect(screen.getAllByText("https://models.example.test").length).toBeGreaterThan(0);
    expect(screen.getAllByRole("combobox")).toHaveLength(3);
    expect(
      screen.getAllByRole("option", { name: "Inherit enterprise default" }),
    ).toHaveLength(3);
    expect(screen.getByText("Some steps are invalid")).toBeInTheDocument();
    expect(screen.getByText(/Invalid steps/)).toBeInTheDocument();
    expect(screen.queryByText("Enterprise configuration")).not.toBeInTheDocument();
    expect(screen.queryByText("Secret")).not.toBeInTheDocument();
    expect(screen.queryByText("Egress permitted")).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save choices" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Restore enterprise defaults" })).toBeEnabled();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.pathname).toBe("/api/workspaces/ws1/model-api");
  });

  it("loads both projections for a dual tenant and workspace administrator", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") return Response.json(TENANT_VIEW);
      if (pathname === "/api/workspaces/ws1/model-api") return Response.json(WORKSPACE_VIEW);
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "workspace",
      tenantId: null,
      access: ADMIN_ACCESS,
    });

    expect(await screen.findByText("Enterprise configuration")).toBeInTheDocument();
    expect(await screen.findByText("Workspace projection")).toBeInTheDocument();
    expect(requests.map((request) => request.pathname).sort()).toEqual([
      "/api/tenants/t1/model-api",
      "/api/workspaces/ws1/model-api",
    ]);
  });

  it("renders the forbidden card without a retry when the backend denies the read", async () => {
    installFetch(() =>
      Response.json(
        { code: "FORBIDDEN", reason: "NOT_WORKSPACE_ADMIN", request_id: "r1" },
        { status: 403 },
      ),
    );
    renderTab({
      surface: "workspace",
      tenantId: null,
      access: ADMIN_ACCESS,
    });
    expect(
      await screen.findByText("You do not have access to model API settings"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  });

  it("hides and clears the tenant projection when a focus refetch is denied while keeping the workspace projection", async () => {
    let tenantAttempts = 0;
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        tenantAttempts += 1;
        if (tenantAttempts === 1) {
          return Response.json({
            ...TENANT_VIEW,
            base_url: "https://tenant.models.example.test",
          });
        }
        return Response.json(
          { code: "FORBIDDEN", reason: "NOT_TENANT_ADMIN", request_id: "r-t" },
          { status: 403 },
        );
      }
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json({
          ...WORKSPACE_VIEW,
          base_url: "https://workspace.models.example.test",
        });
      }
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "workspace",
      tenantId: null,
      access: ADMIN_ACCESS,
    });

    expect(
      await screen.findByText("https://tenant.models.example.test"),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("https://workspace.models.example.test"),
    ).toBeInTheDocument();
    const tenantKey = modelApiKeys.tenant("u1", "t1");
    const workspaceKey = modelApiKeys.workspace("u1", "t1", "ws1");
    expect(qc.getQueryData(tenantKey)).toBeDefined();

    act(() => {
      window.dispatchEvent(new Event("visibilitychange"));
    });

    await waitFor(() => expect(tenantAttempts).toBe(2));
    const enterprise = screen.getByTestId("model-api-enterprise");
    expect(
      await within(enterprise).findByText(
        "You do not have access to model API settings",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("https://tenant.models.example.test"),
    ).not.toBeInTheDocument();
    expect(
      screen.getByText("https://workspace.models.example.test"),
    ).toBeInTheDocument();
    await waitFor(() => expect(qc.getQueryData(tenantKey)).toBeUndefined());
    expect(qc.getQueryData(workspaceKey)).toBeDefined();

    act(() => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 25));
    });
    expect(tenantAttempts).toBe(2);
    expect(
      requests.filter((request) => request.pathname === "/api/tenants/t1/model-api"),
    ).toHaveLength(2);
    expect(
      screen.getByText("https://workspace.models.example.test"),
    ).toBeInTheDocument();
  });

  it("hides and clears the workspace projection when a focus refetch is denied while keeping the tenant projection", async () => {
    let workspaceAttempts = 0;
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        return Response.json({
          ...TENANT_VIEW,
          base_url: "https://tenant.models.example.test",
        });
      }
      if (pathname === "/api/workspaces/ws1/model-api") {
        workspaceAttempts += 1;
        if (workspaceAttempts === 1) {
          return Response.json({
            ...WORKSPACE_VIEW,
            base_url: "https://workspace.models.example.test",
          });
        }
        return Response.json(
          {
            code: "FORBIDDEN",
            reason: "NOT_WORKSPACE_ADMIN",
            request_id: "r-w",
          },
          { status: 403 },
        );
      }
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "workspace",
      tenantId: null,
      access: ADMIN_ACCESS,
    });

    expect(
      await screen.findByText("https://tenant.models.example.test"),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("https://workspace.models.example.test"),
    ).toBeInTheDocument();
    const tenantKey = modelApiKeys.tenant("u1", "t1");
    const workspaceKey = modelApiKeys.workspace("u1", "t1", "ws1");
    expect(qc.getQueryData(workspaceKey)).toBeDefined();

    act(() => {
      window.dispatchEvent(new Event("visibilitychange"));
    });

    await waitFor(() => expect(workspaceAttempts).toBe(2));
    const workspace = screen.getByTestId("model-api-workspace");
    expect(
      await within(workspace).findByText(
        "You do not have access to model API settings",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("https://workspace.models.example.test"),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("Inherit enterprise default")).not.toBeInTheDocument();
    expect(
      screen.getByText("https://tenant.models.example.test"),
    ).toBeInTheDocument();
    await waitFor(() => expect(qc.getQueryData(workspaceKey)).toBeUndefined());
    expect(qc.getQueryData(tenantKey)).toBeDefined();

    act(() => {
      window.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 25));
    });
    expect(workspaceAttempts).toBe(2);
    expect(
      requests.filter(
        (request) => request.pathname === "/api/workspaces/ws1/model-api",
      ),
    ).toHaveLength(2);
    expect(
      screen.getByText("https://tenant.models.example.test"),
    ).toBeInTheDocument();
  });

  it("shows the empty enterprise card from GET T when no row exists", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        return Response.json(EMPTY_VIEW);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "tenant",
      tenantId: "t1",
      access: {
        ...ADMIN_ACCESS,
        workspaceId: null,
        canViewWorkspace: false,
        canViewAny: false,
      },
    });
    expect(
      (await screen.findAllByText("Model API is not configured")).length,
    ).toBeGreaterThan(0);
    expect(screen.getAllByText("Not configured").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Disabled").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Unavailable").length).toBeGreaterThan(0);
    expect(
      screen.getAllByText(/Tenant administrators can create it/).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText("Workspace projection")).not.toBeInTheDocument();
    expect(screen.queryByText("Fast")).not.toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.pathname).toBe("/api/tenants/t1/model-api");
    expect(requests[0]!.init.method).toBe("GET");
  });

  it("shows empty choices and projections when no tenant or workspace row exists", async () => {
    const { requests } = installFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        return Response.json(EMPTY_VIEW);
      }
      if (pathname === "/api/workspaces/ws1/model-api") {
        return Response.json(EMPTY_WORKSPACE_VIEW);
      }
      return new Response("unexpected", { status: 500 });
    });
    renderTab({
      surface: "workspace",
      tenantId: null,
      access: ADMIN_ACCESS,
    });
    expect(
      (await screen.findAllByText("Model API is not configured")).length,
    ).toBeGreaterThan(0);
    expect(screen.getAllByText("Not configured").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Disabled").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Unavailable").length).toBeGreaterThan(0);
    expect(
      screen.getAllByText(/contact a tenant administrator/).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText("Workspace projection")).toBeInTheDocument();
    expect(screen.queryByText("Fast")).not.toBeInTheDocument();
    expect(requests.map((request) => request.pathname).sort()).toEqual([
      "/api/tenants/t1/model-api",
      "/api/workspaces/ws1/model-api",
    ]);
  });

  it("shows loading, retries a failed request, restores focus, and announces the result", async () => {
    let rejectFirst!: (response: Response) => void;
    let resolveSecond!: (view: unknown) => void;
    let attempt = 0;
    installFetch(() => {
      attempt += 1;
      if (attempt === 1) {
        return new Promise<Response>((_resolve, reject) => {
          rejectFirst = reject;
        });
      }
      return new Promise<Response>((resolve) => {
        resolveSecond = (view) => resolve(Response.json(view));
      });
    });
    renderTab({
      surface: "tenant",
      tenantId: "t1",
      access: {
        ...ADMIN_ACCESS,
        workspaceId: null,
        canViewWorkspace: false,
        canViewAny: false,
      },
    });

    expect(
      screen.getAllByRole("status", { name: "Loading model API configuration" })
        .length,
    ).toBeGreaterThan(0);
    rejectFirst(new Response("boom", { status: 500 }));
    expect(
      await screen.findByText("Could not load the model API configuration."),
    ).toBeInTheDocument();
    const retry = screen.getByRole("button", { name: "Retry" });
    fireEvent.click(retry);
    await waitFor(() => expect(retry).toBeDisabled());
    expect(
      screen.getByText("Retrying model API request"),
    ).toBeInTheDocument();

    resolveSecond(TENANT_VIEW);
    expect(await screen.findByText("Fast")).toBeInTheDocument();
    await waitFor(() => {
      expect(document.activeElement).toHaveAttribute(
        "data-testid",
        "model-api-enterprise",
      );
    });
    expect(
      screen.getByText("Model API configuration loaded"),
    ).toBeInTheDocument();
  });

  it.each([
    [
      "tenant",
      "/api/tenants/t1/model-api",
      "https://tenant.models.example.test",
      "https://tenant-updated.models.example.test",
    ],
    [
      "workspace",
      "/api/workspaces/ws1/model-api",
      "https://workspace.models.example.test",
      "https://workspace-updated.models.example.test",
    ],
  ] as const)(
    "shows a visible stale warning with retry when a focus refetch fails after load (%s)",
    async (surface, path, initialUrl, updatedUrl) => {
      const baseView = surface === "tenant" ? TENANT_VIEW : WORKSPACE_VIEW;
      let attempts = 0;
      installFetch((pathname) => {
        if (pathname !== path) return new Response("unexpected", { status: 500 });
        attempts += 1;
        if (attempts === 1) {
          return Response.json({ ...baseView, base_url: initialUrl });
        }
        if (attempts === 2) {
          return new Response("boom", { status: 500 });
        }
        return Response.json({ ...baseView, base_url: updatedUrl, rev: 99 });
      });
      renderTab({
        surface,
        tenantId: surface === "tenant" ? "t1" : null,
        access:
          surface === "tenant"
            ? {
                ...ADMIN_ACCESS,
                workspaceId: null,
                canViewTenant: true,
                canViewWorkspace: false,
                canViewAny: false,
              }
            : {
                ...ADMIN_ACCESS,
                canViewTenant: false,
                canViewWorkspace: true,
                canViewAny: true,
              },
      });

      expect(await screen.findByText(initialUrl)).toBeInTheDocument();
      act(() => {
        window.dispatchEvent(new Event("visibilitychange"));
      });

      await waitFor(() => expect(attempts).toBe(2));
      const staleNotice = await screen.findByText(
        "Could not refresh the model API configuration. Showing the last loaded values.",
      );
      expect(staleNotice.closest('[role="alert"]')).not.toBeNull();
      expect(screen.getByText(initialUrl)).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));

      await waitFor(() => expect(attempts).toBe(3));
      expect(await screen.findByText(updatedUrl)).toBeInTheDocument();
      await waitFor(() => {
        expect(
          screen.queryByText(
            "Could not refresh the model API configuration. Showing the last loaded values.",
          ),
        ).not.toBeInTheDocument();
      });
      expect(screen.queryByText(initialUrl)).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    },
  );
});
