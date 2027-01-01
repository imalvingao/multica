import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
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
  it("renders the editable enterprise configuration from GET T without requesting the workspace projection", async () => {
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

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByText("Enterprise configuration")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Model API" })).toBeInTheDocument();
    expect(screen.getAllByText("Enabled").length).toBeGreaterThan(0);
    expect(screen.getByText("Available")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Endpoint URL" })).toHaveValue(
      "https://models.example.test",
    );
    expect(screen.getByRole("textbox", { name: "Environment" })).toHaveValue(
      "production",
    );
    expect(
      screen.getByRole("checkbox", { name: "Egress permitted" }),
    ).toHaveAttribute("aria-checked", "true");
    expect(screen.getByTestId("model-api-secret-status")).toHaveTextContent(
      "Configured",
    );
    expect(
      screen.getByRole("textbox", { name: "Concurrent requests" }),
    ).toHaveValue("8");
    expect(
      screen.getByRole("textbox", { name: "Requests per minute" }),
    ).toHaveValue("120");
    expect(
      screen.getByRole("textbox", { name: "Cost limit per call (micros)" }),
    ).toHaveValue("5000");
    expect(
      screen.getByRole("textbox", { name: "Profile ID (cannot be changed)" }),
    ).toHaveValue("fast");
    expect(screen.getByRole("textbox", { name: "Label" })).toHaveValue("Fast");
    expect(screen.getByRole("textbox", { name: "Model" })).toHaveValue(
      "model-fast",
    );
    expect(screen.getByRole("checkbox", { name: "Issue" })).toHaveAttribute(
      "aria-checked",
      "true",
    );
    expect(
      screen.getByRole("combobox", { name: "Issue default profile" }),
    ).toHaveValue("fast");
    expect(
      screen.getByRole("switch", { name: "Enable model API" }),
    ).toHaveAttribute("aria-checked", "true");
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
      await screen.findByDisplayValue("https://tenant.models.example.test"),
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
      screen.queryByDisplayValue("https://tenant.models.example.test"),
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
      await screen.findByDisplayValue("https://tenant.models.example.test"),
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
      screen.getByDisplayValue("https://tenant.models.example.test"),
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
      screen.getByDisplayValue("https://tenant.models.example.test"),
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
    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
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

      const showsUrl = async (url: string) => {
        if (surface === "tenant") {
          expect(await screen.findByDisplayValue(url)).toBeInTheDocument();
        } else {
          expect(await screen.findByText(url)).toBeInTheDocument();
        }
      };
      const hasUrl = (url: string) =>
        surface === "tenant"
          ? screen.queryByDisplayValue(url)
          : screen.queryByText(url);

      await showsUrl(initialUrl);
      act(() => {
        window.dispatchEvent(new Event("visibilitychange"));
      });

      await waitFor(() => expect(attempts).toBe(2));
      const staleNotice = await screen.findByText(
        "Could not refresh the model API configuration. Showing the last loaded values.",
      );
      expect(staleNotice.closest('[role="alert"]')).not.toBeNull();
      if (surface === "tenant") {
        expect(screen.getByDisplayValue(initialUrl)).toBeInTheDocument();
      } else {
        expect(screen.getByText(initialUrl)).toBeInTheDocument();
      }
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));

      await waitFor(() => expect(attempts).toBe(3));
      if (surface === "tenant") {
        await waitFor(() =>
          expect(screen.getByDisplayValue(updatedUrl)).toBeInTheDocument(),
        );
      } else {
        expect(await screen.findByText(updatedUrl)).toBeInTheDocument();
      }
      await waitFor(() => {
        expect(
          screen.queryByText(
            "Could not refresh the model API configuration. Showing the last loaded values.",
          ),
        ).not.toBeInTheDocument();
      });
      expect(hasUrl(initialUrl)).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    },
  );
});

const EDITABLE_VIEW = {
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
  default_profiles: { epic: "fast", story: "fast", issue: "balanced" },
  profiles: [
    {
      id: "fast",
      label: "Fast",
      model: "model-fast",
      steps: ["epic", "story", "issue"],
      enabled: true,
      max_input_bytes: 12000,
      max_output_tokens: 2048,
      max_cost_per_call_micros: 3000,
    },
    {
      id: "balanced",
      label: "Balanced",
      model: "model-balanced",
      steps: ["story", "issue"],
      enabled: true,
      max_input_bytes: 8000,
      max_output_tokens: 1024,
      max_cost_per_call_micros: 1500,
    },
  ],
  secret_configured: true,
  available: true,
  reason: null,
};

const TENANT_PATH = "/api/tenants/t1/model-api";
const TENANT_STATE_PATH = "/api/tenants/t1/model-api/state";
const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

function renderTenantAdmin(handler: Handler) {
  const installed = installFetch(handler);
  renderTab({
    surface: "tenant",
    tenantId: "t1",
    access: {
      ...ADMIN_ACCESS,
      workspaceId: null,
      canViewTenant: true,
      canViewWorkspace: false,
      canViewAny: false,
    },
  });
  return installed;
}

function requestsFor(
  requests: { pathname: string; init: RequestInit }[],
  pathname: string,
  method: string,
) {
  return requests.filter(
    (request) =>
      request.pathname === pathname && (request.init.method ?? "GET") === method,
  );
}

function headersOf(init: RequestInit): Record<string, string> {
  return (init.headers ?? {}) as Record<string, string>;
}

describe("ModelApiTab enterprise editing", () => {
  it("C01FB edits two profiles, defaults and limits and submits the M1-shaped payload", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...EDITABLE_VIEW,
          ...body,
          rev: 4,
          generation: 3,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByText("Profile Balanced")).toBeInTheDocument();

    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "12");
    const rpm = screen.getByRole("textbox", { name: "Requests per minute" });
    await user.clear(rpm);
    await user.type(rpm, "240");
    const tenantCost = screen.getByRole("textbox", {
      name: "Cost limit per call (micros)",
    });
    await user.clear(tenantCost);
    await user.type(tenantCost, "7000");

    const [fastEditor, balancedEditor] = screen.getAllByTestId(
      "model-api-profile-editor",
    );
    const fastLabel = within(fastEditor!).getByRole("textbox", {
      name: "Label",
    });
    await user.clear(fastLabel);
    await user.type(fastLabel, "Fast v2");
    const fastOutput = within(fastEditor!).getByRole("textbox", {
      name: "Output tokens",
    });
    await user.clear(fastOutput);
    await user.type(fastOutput, "4096");
    const fastCost = within(fastEditor!).getByRole("textbox", {
      name: "Cost per call (micros)",
    });
    await user.clear(fastCost);
    await user.type(fastCost, "4000");

    const balancedLabel = within(balancedEditor!).getByRole("textbox", {
      name: "Label",
    });
    await user.clear(balancedLabel);
    await user.type(balancedLabel, "Balanced v2");
    const balancedModel = within(balancedEditor!).getByRole("textbox", {
      name: "Model",
    });
    await user.clear(balancedModel);
    await user.type(balancedModel, "model-balanced-v2");
    await user.click(
      within(balancedEditor!).getByRole("checkbox", { name: "Epic" }),
    );

    await user.selectOptions(
      screen.getByRole("combobox", { name: "Story default profile" }),
      "balanced",
    );
    await user.selectOptions(
      screen.getByRole("combobox", { name: "Issue default profile" }),
      "fast",
    );

    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(
      await screen.findByText("Save model API configuration?"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Applies to every workspace in this tenant."),
    ).toBeInTheDocument();
    expect(screen.getByText("No profiles are deleted.")).toBeInTheDocument();
    await user.click(screen.getByTestId("model-api-save-confirm"));

    await waitFor(() => {
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    });
    const put = requestsFor(requests, TENANT_PATH, "PUT")[0]!;
    expect(headersOf(put.init)["If-Match"]).toBe('"3"');
    expect(headersOf(put.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(JSON.parse(String(put.init.body))).toEqual({
      base_url: "https://models.example.test",
      environment: "production",
      egress_permit: true,
      limits: {
        max_concurrency: 12,
        max_requests_per_minute: 240,
        max_cost_per_call_micros: 7000,
      },
      default_profiles: { epic: "fast", story: "balanced", issue: "fast" },
      profiles: [
        {
          id: "fast",
          label: "Fast v2",
          model: "model-fast",
          steps: ["epic", "story", "issue"],
          enabled: true,
          max_input_bytes: 12000,
          max_output_tokens: 4096,
          max_cost_per_call_micros: 4000,
        },
        {
          id: "balanced",
          label: "Balanced v2",
          model: "model-balanced-v2",
          steps: ["epic", "story", "issue"],
          enabled: true,
          max_input_bytes: 8000,
          max_output_tokens: 1024,
          max_cost_per_call_micros: 1500,
        },
      ],
    });

    expect(
      await screen.findByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API configuration saved");
    expect(screen.getByText("4")).toBeInTheDocument();
    expect(screen.getByText("Profile Fast v2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled();
    expect(
      screen.getByRole("textbox", { name: "Endpoint URL" }),
    ).toHaveValue("https://models.example.test");
  });

  it("validates fields and required defaults before opening save confirmation", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname) => {
      if (pathname === TENANT_PATH) return Response.json(EDITABLE_VIEW);
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const endpoint = screen.getByRole("textbox", { name: "Endpoint URL" });
    await user.clear(endpoint);
    await user.type(endpoint, "http://models.example.test");
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "0");
    await user.selectOptions(
      screen.getByRole("combobox", { name: "Issue default profile" }),
      "",
    );
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    const validation = await screen.findByTestId("model-api-validation-error");
    expect(validation).toHaveAttribute("role", "alert");
    expect(validation).toHaveTextContent(
      "Fix the highlighted fields before saving.",
    );
    expect(endpoint).toHaveAttribute("aria-invalid", "true");
    expect(endpoint).toHaveFocus();
    expect(concurrency).toHaveAttribute("aria-invalid", "true");
    const issueDefault = screen.getByRole("combobox", {
      name: "Issue default profile",
    });
    expect(screen.queryByTestId("model-api-save-dialog")).not.toBeInTheDocument();
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API configuration has invalid fields");
    expect(endpoint).toHaveValue("http://models.example.test");

    // Restoring the endpoint keeps the configuration enabled, so defaults are mandatory.
    await user.clear(endpoint);
    await user.type(endpoint, "https://models.example.test");
    await user.clear(concurrency);
    await user.type(concurrency, "8");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(issueDefault).toHaveAttribute("aria-invalid", "true");
    expect(
      await screen.findByText(
        "Select a default profile for this step while the model API is enabled.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("model-api-save-dialog")).not.toBeInTheDocument();
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);

    await user.selectOptions(issueDefault, "fast");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(
      await screen.findByTestId("model-api-save-dialog"),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(
        screen.queryByTestId("model-api-save-dialog"),
      ).not.toBeInTheDocument();
    });
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
  });

  it("shows profile deletion impact and omits deleted profiles from the payload", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        const body = JSON.parse(String(init.body));
        return Response.json({ ...EDITABLE_VIEW, ...body, rev: 4 });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Balanced")).toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: "Remove profile Balanced" }),
    );
    await user.selectOptions(
      screen.getByRole("combobox", { name: "Story default profile" }),
      "fast",
    );
    await user.selectOptions(
      screen.getByRole("combobox", { name: "Issue default profile" }),
      "fast",
    );
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    expect(
      await screen.findByText("Profiles to delete: balanced"),
    ).toBeInTheDocument();
    await user.click(screen.getByTestId("model-api-save-confirm"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    });
    const body = JSON.parse(
      String(requestsFor(requests, TENANT_PATH, "PUT")[0]!.init.body),
    );
    expect(body.profiles.map((profile: { id: string }) => profile.id)).toEqual([
      "fast",
    ]);
    expect(body.default_profiles).toEqual({
      epic: "fast",
      story: "fast",
      issue: "fast",
    });
  });

  it("sends a single PUT when the save confirmation is double-clicked", async () => {
    const user = userEvent.setup();
    let resolvePut!: (response: Response) => void;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        return new Promise<Response>((resolve) => {
          resolvePut = resolve;
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const environment = screen.getByRole("textbox", { name: "Environment" });
    await user.clear(environment);
    await user.type(environment, "staging");
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    const confirm = await screen.findByTestId("model-api-save-confirm");
    expect(
      screen.getByTestId("model-api-impact-environment"),
    ).toHaveTextContent(
      "Changing the environment clears the bound credential and disables the model API.",
    );
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    });
    await act(async () => {
      resolvePut(
        Response.json({
          ...EDITABLE_VIEW,
          environment: "staging",
          rev: 4,
          generation: 3,
        }),
      );
    });
    await waitFor(() => {
      expect(
        screen.getByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API configuration saved");
    });
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
  });

  it("blocks non-tenant administrators from any submit control or write", async () => {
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

    expect(
      (await screen.findAllByText("Inherit enterprise default")).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByTestId("model-api-editor")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Save changes" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(requests[0]!.pathname).toBe("/api/workspaces/ws1/model-api");
    expect(requests[0]!.init.method).toBe("GET");
  });

  it("creates an unconfigured tenant configuration with If-Match 0 and shows the disabled impact", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EMPTY_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...body,
          configured: true,
          rev: 1,
          generation: 1,
          enabled: false,
          secret_configured: false,
          available: false,
          reason: "DISABLED",
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(
      (await screen.findAllByText("Model API is not configured")).length,
    ).toBeGreaterThan(0);
    const endpoint = screen.getByRole("textbox", { name: "Endpoint URL" });
    await user.type(endpoint, "https://models.example.test");
    await user.type(screen.getByRole("textbox", { name: "Environment" }), "production");
    await user.type(
      screen.getByRole("textbox", { name: "Concurrent requests" }),
      "4",
    );
    await user.type(
      screen.getByRole("textbox", { name: "Requests per minute" }),
      "60",
    );
    await user.type(
      screen.getByRole("textbox", { name: "Cost limit per call (micros)" }),
      "5000",
    );
    await user.click(screen.getByTestId("model-api-add-profile"));
    const editor = screen.getByTestId("model-api-profile-editor");
    await user.type(
      within(editor).getByRole("textbox", { name: "Profile ID" }),
      "fast",
    );
    await user.type(
      within(editor).getByRole("textbox", { name: "Label" }),
      "Fast",
    );
    await user.type(
      within(editor).getByRole("textbox", { name: "Model" }),
      "model-fast",
    );
    await user.click(within(editor).getByRole("checkbox", { name: "Issue" }));
    await user.click(
      within(editor).getByRole("checkbox", { name: "Profile enabled" }),
    );
    await user.type(
      within(editor).getByRole("textbox", { name: "Input bytes" }),
      "12000",
    );
    await user.type(
      within(editor).getByRole("textbox", { name: "Output tokens" }),
      "2048",
    );
    await user.type(
      within(editor).getByRole("textbox", { name: "Cost per call (micros)" }),
      "3000",
    );

    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(
      await screen.findByTestId("model-api-impact-disabled"),
    ).toHaveTextContent("Creates the configuration in the disabled state.");
    await user.click(screen.getByTestId("model-api-save-confirm"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    });
    const put = requestsFor(requests, TENANT_PATH, "PUT")[0]!;
    expect(headersOf(put.init)["If-Match"]).toBe('"0"');
    expect(JSON.parse(String(put.init.body))).toEqual({
      base_url: "https://models.example.test",
      environment: "production",
      egress_permit: false,
      limits: {
        max_concurrency: 4,
        max_requests_per_minute: 60,
        max_cost_per_call_micros: 5000,
      },
      default_profiles: {},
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
    });
  });

  it("C05F handles a 412 conflict by refreshing and comparing without overwriting the draft", async () => {
    const user = userEvent.setup();
    const latestView = {
      ...EDITABLE_VIEW,
      rev: 5,
      generation: 3,
      environment: "staging",
      limits: { ...EDITABLE_VIEW.limits, max_concurrency: 10 },
      profiles: [
        { ...EDITABLE_VIEW.profiles[0], label: "Fast server" },
        EDITABLE_VIEW.profiles[1],
      ],
    };
    let getCount = 0;
    let putCount = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        getCount += 1;
        return Response.json(getCount === 1 ? EDITABLE_VIEW : latestView);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        putCount += 1;
        if (putCount === 1) {
          return Response.json(
            {
              code: "REV_CONFLICT",
              reason: "revision conflict",
              request_id: "req-c1",
            },
            { status: 412 },
          );
        }
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...latestView,
          ...body,
          rev: 6,
          generation: 4,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "11");
    const [fastEditor] = screen.getAllByTestId("model-api-profile-editor");
    const fastLabel = within(fastEditor!).getByRole("textbox", {
      name: "Label",
    });
    await user.clear(fastLabel);
    await user.type(fastLabel, "Fast draft");

    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(await screen.findByTestId("model-api-save-confirm"));

    const conflict = await screen.findByTestId("model-api-conflict");
    expect(conflict).toHaveAttribute("role", "alert");
    expect(conflict).toHaveTextContent(
      "This configuration changed since you loaded it.",
    );
    expect(conflict).toHaveTextContent(
      "Refresh to compare the latest saved configuration with your draft. Your draft has not been overwritten.",
    );
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent(
      "Model API configuration changed on the server. Refresh and compare.",
    );
    // A conflict never refreshes or overwrites the draft automatically.
    expect(requestsFor(requests, TENANT_PATH, "GET")).toHaveLength(1);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    expect(concurrency).toHaveValue("11");
    expect(fastLabel).toHaveValue("Fast draft");
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeDisabled();
    expect(screen.queryByTestId("model-api-compare")).not.toBeInTheDocument();

    await user.click(screen.getByTestId("model-api-conflict-refresh"));
    const compare = await screen.findByTestId("model-api-compare");
    expect(compare).toHaveTextContent(
      "Compare latest saved configuration with your draft",
    );
    expect(compare).toHaveTextContent(
      "Latest saved revision 5. Nothing is saved until you choose.",
    );
    expect(requestsFor(requests, TENANT_PATH, "GET")).toHaveLength(2);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);

    const rows = screen.getAllByTestId("model-api-compare-row");
    const concurrencyRow = rows.find((row) =>
      within(row).getAllByRole("cell")[0]!.textContent?.includes(
        "Concurrent requests",
      ),
    );
    expect(concurrencyRow).toBeDefined();
    expect(within(concurrencyRow!).getAllByRole("cell")[1]).toHaveTextContent(
      "10",
    );
    expect(within(concurrencyRow!).getAllByRole("cell")[2]).toHaveTextContent(
      "11",
    );
    const profileRow = rows.find((row) =>
      within(row).getAllByRole("cell")[0]!.textContent?.includes(
        "Profile fast",
      ),
    );
    expect(profileRow).toBeDefined();
    expect(within(profileRow!).getAllByRole("cell")[0]).toHaveTextContent(
      "Changed in draft: Label",
    );
    expect(within(profileRow!).getAllByRole("cell")[1]).toHaveTextContent(
      "Fast server",
    );
    expect(within(profileRow!).getAllByRole("cell")[2]).toHaveTextContent(
      "Fast draft",
    );
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeDisabled();

    await user.click(screen.getByTestId("model-api-keep-draft"));
    expect(screen.queryByTestId("model-api-compare")).not.toBeInTheDocument();
    expect(screen.queryByTestId("model-api-conflict")).not.toBeInTheDocument();
    expect(concurrency).toHaveValue("11");
    expect(fastLabel).toHaveValue("Fast draft");

    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(await screen.findByTestId("model-api-save-confirm"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(2);
    });
    const puts = requestsFor(requests, TENANT_PATH, "PUT");
    expect(headersOf(puts[0]!.init)["If-Match"]).toBe('"3"');
    expect(headersOf(puts[0]!.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(headersOf(puts[1]!.init)["If-Match"]).toBe('"5"');
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).not.toBe(
      headersOf(puts[0]!.init)["Idempotency-Key"],
    );
    const body = JSON.parse(String(puts[1]!.init.body));
    expect(body.limits.max_concurrency).toBe(11);
    expect(body.environment).toBe("production");
    expect(body.profiles[0].label).toBe("Fast draft");
    expect(
      await screen.findByText("Model API configuration saved"),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("model-api-compare")).not.toBeInTheDocument();
  });

  it("C05F lets the administrator adopt the latest saved values without saving", async () => {
    const user = userEvent.setup();
    const latestView = {
      ...EDITABLE_VIEW,
      rev: 5,
      environment: "staging",
      limits: { ...EDITABLE_VIEW.limits, max_concurrency: 10 },
      profiles: [
        { ...EDITABLE_VIEW.profiles[0], label: "Fast server" },
        EDITABLE_VIEW.profiles[1],
      ],
    };
    let getCount = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        getCount += 1;
        return Response.json(getCount === 1 ? EDITABLE_VIEW : latestView);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        return Response.json(
          {
            code: "REV_CONFLICT",
            reason: "revision conflict",
            request_id: "req-c2",
          },
          { status: 412 },
        );
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "11");
    const [fastEditor] = screen.getAllByTestId("model-api-profile-editor");
    const fastLabel = within(fastEditor!).getByRole("textbox", {
      name: "Label",
    });
    await user.clear(fastLabel);
    await user.type(fastLabel, "Fast draft");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(await screen.findByTestId("model-api-save-confirm"));
    await user.click(
      await screen.findByTestId("model-api-conflict-refresh"),
    );
    await screen.findByTestId("model-api-compare");

    await user.click(screen.getByTestId("model-api-use-latest"));
    expect(screen.queryByTestId("model-api-compare")).not.toBeInTheDocument();
    expect(screen.queryByTestId("model-api-conflict")).not.toBeInTheDocument();
    expect(
      screen.getByRole("textbox", { name: "Environment" }),
    ).toHaveValue("staging");
    expect(concurrency).toHaveValue("10");
    expect(
      within(
        screen.getAllByTestId("model-api-profile-editor")[0]!,
      ).getByRole("textbox", { name: "Label" }),
    ).toHaveValue("Fast server");
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeDisabled();
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Draft changes discarded");
    expect(requestsFor(requests, TENANT_PATH, "GET")).toHaveLength(2);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    expect(
      screen.getByText("Profile Fast server"),
    ).toBeInTheDocument();
  });

  it.each([
    {
      name: "missing egress permission",
      override: {
        enabled: false,
        egress_permit: false,
        secret_configured: true,
        available: false,
        reason: "DISABLED",
      },
      blocker:
        "Egress is not permitted for this tenant. Allow egress in the connection settings and save before enabling.",
      reasonLabel: "Disabled",
    },
    {
      name: "deployment egress policy denial",
      override: {
        enabled: false,
        egress_permit: true,
        secret_configured: true,
        available: false,
        reason: "POLICY_DENIED",
      },
      blocker:
        "The deployment egress policy denies this endpoint. Enabling is unavailable until the policy allows it.",
      reasonLabel: "Denied by egress policy",
    },
  ])(
    "C06F1 blocks enabling and explains the reason for $name",
    async ({ override, blocker, reasonLabel }) => {
      const { requests } = renderTenantAdmin((pathname) => {
        if (pathname === TENANT_PATH) {
          return Response.json({ ...EDITABLE_VIEW, ...override });
        }
        return new Response("unexpected", { status: 500 });
      });

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const reasonRow = screen.getByText("Reason").parentElement?.parentElement;
      expect(reasonRow).toHaveTextContent(reasonLabel);
      const blocked = screen.getByTestId("model-api-enable-blocked");
      expect(blocked).toHaveTextContent(blocker);
      const toggle = screen.getByRole("switch", {
        name: "Enable model API",
      });
      expect(toggle).toHaveAttribute("aria-disabled", "true");
      expect(toggle).toHaveAttribute("data-disabled", "");
      expect(toggle).toHaveAttribute("aria-checked", "false");
      expect(toggle).toHaveAccessibleDescription(blocker);
      fireEvent.click(toggle);
      expect(
        screen.queryByTestId("model-api-state-dialog"),
      ).not.toBeInTheDocument();
      expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(0);
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
      expect(requests).toHaveLength(1);
    },
  );

  it("C06FB announces a save failure and retries with the same idempotency key", async () => {
    const user = userEvent.setup();
    let putCount = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        putCount += 1;
        if (putCount === 1) {
          return Response.json(
            {
              code: "DEPENDENCY_UNAVAILABLE",
              reason: "try again shortly",
              request_id: "req-s1",
            },
            { status: 503 },
          );
        }
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...EDITABLE_VIEW,
          ...body,
          rev: 4,
          generation: 3,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "12");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(await screen.findByTestId("model-api-save-confirm"));

    const saveError = await screen.findByTestId("model-api-save-error");
    expect(saveError).toHaveAttribute("role", "alert");
    expect(saveError).toHaveTextContent(
      "Could not save the model API configuration.",
    );
    expect(saveError).toHaveTextContent(
      "The server rejected the configuration: try again shortly",
    );
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Could not save model API configuration");
    expect(concurrency).toHaveValue("12");
    expect(screen.queryByTestId("model-api-save-dialog")).not.toBeInTheDocument();
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    const retry = screen.getByTestId("model-api-save-retry");
    expect(retry).toBeEnabled();

    await user.click(retry);
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(2);
    });
    const puts = requestsFor(requests, TENANT_PATH, "PUT");
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).toBe(
      headersOf(puts[0]!.init)["Idempotency-Key"],
    );
    expect(headersOf(puts[1]!.init)["If-Match"]).toBe('"3"');
    expect(String(puts[1]!.init.body)).toBe(String(puts[0]!.init.body));
    expect(
      await screen.findByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API configuration saved");
    await waitFor(() => {
      expect(
        screen.queryByTestId("model-api-save-error"),
      ).not.toBeInTheDocument();
    });
    expect(screen.getAllByText("4").length).toBeGreaterThan(0);
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeDisabled();
  });

  it("C06FB shows the validation reason and field for 422 save failures", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        return Response.json(
          {
            code: "INVALID_PROFILE",
            reason: "profile cost exceeds limit",
            field: "profiles[0].max_cost_per_call_micros",
            request_id: "req-v1",
          },
          { status: 422 },
        );
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "12");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(await screen.findByTestId("model-api-save-confirm"));

    const saveError = await screen.findByTestId("model-api-save-error");
    expect(saveError).toHaveTextContent(
      "The server rejected the configuration: profile cost exceeds limit · profiles[0].max_cost_per_call_micros",
    );
    expect(screen.getByTestId("model-api-save-retry")).toBeEnabled();
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
  });

  it("changes the tenant model API state through PUT T/state after confirmation", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_STATE_PATH && init.method === "PUT") {
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...EDITABLE_VIEW,
          enabled: body.enabled,
          rev: 4,
          available: body.enabled,
          reason: body.enabled ? null : "DISABLED",
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const toggle = screen.getByRole("switch", { name: "Enable model API" });
    expect(toggle).toHaveAttribute("aria-checked", "true");

    await user.click(toggle);
    const dialog = await screen.findByTestId("model-api-state-dialog");
    expect(dialog).toHaveTextContent("Disable the model API?");
    expect(dialog).toHaveTextContent(
      "Disabling applies to every workspace in this tenant. In-flight and new model calls will fail until it is enabled again.",
    );
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(
        screen.queryByTestId("model-api-state-dialog"),
      ).not.toBeInTheDocument();
    });
    expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(0);

    await user.click(toggle);
    await screen.findByTestId("model-api-state-dialog");
    await user.click(screen.getByTestId("model-api-state-confirm"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(1);
    });
    const put = requestsFor(requests, TENANT_STATE_PATH, "PUT")[0]!;
    expect(headersOf(put.init)["If-Match"]).toBe('"3"');
    expect(headersOf(put.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(JSON.parse(String(put.init.body))).toEqual({ enabled: false });
    expect(
      await screen.findByText("Model API is disabled. No workspace can call a model."),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API disabled");
    expect(toggle).toHaveAttribute("aria-checked", "false");
    expect(
      screen.queryByTestId("model-api-state-dialog"),
    ).not.toBeInTheDocument();
  });

  it("enables the tenant model API after confirmation", async () => {
    const user = userEvent.setup();
    const disabledView = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
      rev: 4,
    };
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(disabledView);
      }
      if (pathname === TENANT_STATE_PATH && init.method === "PUT") {
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...disabledView,
          enabled: body.enabled,
          rev: 5,
          available: true,
          reason: null,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const toggle = screen.getByRole("switch", { name: "Enable model API" });
    expect(toggle).toBeEnabled();
    expect(toggle).toHaveAttribute("aria-checked", "false");
    await user.click(toggle);
    const dialog = await screen.findByTestId("model-api-state-dialog");
    expect(dialog).toHaveTextContent("Enable the model API?");
    expect(dialog).toHaveTextContent(
      "Enabling applies to every workspace in this tenant and allows model calls once a credential version is bound and tested.",
    );
    await user.click(screen.getByTestId("model-api-state-confirm"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(1);
    });
    const put = requestsFor(requests, TENANT_STATE_PATH, "PUT")[0]!;
    expect(headersOf(put.init)["If-Match"]).toBe('"4"');
    expect(headersOf(put.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(JSON.parse(String(put.init.body))).toEqual({ enabled: true });
    expect(
      await screen.findByText(
        "Model API is enabled for all workspaces in this tenant.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API enabled");
    expect(toggle).toHaveAttribute("aria-checked", "true");
  });

  it("handles a 412 state conflict by refreshing before another attempt", async () => {
    const user = userEvent.setup();
    const view = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
    };
    const latestView = {
      ...view,
      rev: 5,
      generation: 3,
      limits: { ...view.limits, max_concurrency: 10 },
    };
    let getCount = 0;
    let putCount = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        getCount += 1;
        return Response.json(getCount === 1 ? view : latestView);
      }
      if (pathname === TENANT_STATE_PATH && init.method === "PUT") {
        putCount += 1;
        if (putCount === 1) {
          return Response.json(
            {
              code: "REV_CONFLICT",
              reason: "revision conflict",
              request_id: "req-sc1",
            },
            { status: 412 },
          );
        }
        const body = JSON.parse(String(init.body));
        return Response.json({
          ...latestView,
          enabled: body.enabled,
          rev: 6,
          available: true,
          reason: null,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const toggle = screen.getByRole("switch", { name: "Enable model API" });
    await user.click(toggle);
    await screen.findByTestId("model-api-state-dialog");
    await user.click(screen.getByTestId("model-api-state-confirm"));

    const stateConflict = await screen.findByTestId("model-api-state-conflict");
    expect(stateConflict).toHaveAttribute("role", "alert");
    expect(stateConflict).toHaveTextContent(
      "The configuration changed before the status could be updated. Refresh and try again.",
    );
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent(
      "The model API status changed on the server. Refresh before trying again.",
    );
    expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(1);
    expect(requestsFor(requests, TENANT_PATH, "GET")).toHaveLength(1);

    await user.click(screen.getByTestId("model-api-state-refresh"));
    await waitFor(() => {
      expect(
        screen.queryByTestId("model-api-state-conflict"),
      ).not.toBeInTheDocument();
    });
    expect(requestsFor(requests, TENANT_PATH, "GET")).toHaveLength(2);
    expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(1);
    expect(
      screen.getByRole("textbox", { name: "Concurrent requests" }),
    ).toHaveValue("10");

    await user.click(toggle);
    await screen.findByTestId("model-api-state-dialog");
    await user.click(screen.getByTestId("model-api-state-confirm"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(2);
    });
    const puts = requestsFor(requests, TENANT_STATE_PATH, "PUT");
    expect(headersOf(puts[1]!.init)["If-Match"]).toBe('"5"');
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).not.toBe(
      headersOf(puts[0]!.init)["Idempotency-Key"],
    );
    expect(
      await screen.findByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API enabled");
  });

  it("retries a failed state change with the same idempotency key", async () => {
    const user = userEvent.setup();
    const view = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
    };
    let putCount = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(view);
      }
      if (pathname === TENANT_STATE_PATH && init.method === "PUT") {
        putCount += 1;
        if (putCount === 1) {
          return Response.json(
            {
              code: "DEPENDENCY_UNAVAILABLE",
              reason: "try later",
              request_id: "req-sf1",
            },
            { status: 503 },
          );
        }
        return Response.json({
          ...view,
          enabled: true,
          rev: 4,
          available: true,
          reason: null,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    await user.click(screen.getByRole("switch", { name: "Enable model API" }));
    await screen.findByTestId("model-api-state-dialog");
    await user.click(screen.getByTestId("model-api-state-confirm"));

    const stateError = await screen.findByTestId("model-api-state-error");
    expect(stateError).toHaveAttribute("role", "alert");
    expect(stateError).toHaveTextContent(
      "Could not update the model API status.",
    );
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Could not update the model API status");
    expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(1);

    await user.click(screen.getByTestId("model-api-state-retry"));
    await waitFor(() => {
      expect(requestsFor(requests, TENANT_STATE_PATH, "PUT")).toHaveLength(2);
    });
    const puts = requestsFor(requests, TENANT_STATE_PATH, "PUT");
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(headersOf(puts[1]!.init)["Idempotency-Key"]).toBe(
      headersOf(puts[0]!.init)["Idempotency-Key"],
    );
    expect(headersOf(puts[1]!.init)["If-Match"]).toBe('"3"');
    expect(String(puts[1]!.init.body)).toBe(String(puts[0]!.init.body));
    expect(
      await screen.findByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Model API enabled");
    await waitFor(() => {
      expect(
        screen.queryByTestId("model-api-state-error"),
      ).not.toBeInTheDocument();
    });
  });

  it("shows the forbidden state and clears cached data when a save is denied", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TENANT_PATH && init.method === "PUT") {
        return Response.json(
          {
            code: "FORBIDDEN",
            reason: "not tenant admin",
            request_id: "req-f1",
          },
          { status: 403 },
        );
      }
      if (pathname === TENANT_PATH) {
        return new Response("unexpected", { status: 403 });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "12");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    await user.click(await screen.findByTestId("model-api-save-confirm"));

    expect(
      await screen.findByText("You do not have access to model API settings"),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("model-api-editor")).not.toBeInTheDocument();
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(1);
    expect(requestsFor(requests, TENANT_PATH, "GET")).toHaveLength(1);
    expect(qc.getQueryData(modelApiKeys.tenant("u1", "t1"))).toBeUndefined();
  });

  it("discards local draft changes without sending a request", async () => {
    const user = userEvent.setup();
    const { requests } = renderTenantAdmin((pathname) => {
      if (pathname === TENANT_PATH) return Response.json(EDITABLE_VIEW);
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const concurrency = screen.getByRole("textbox", {
      name: "Concurrent requests",
    });
    await user.clear(concurrency);
    await user.type(concurrency, "12");
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeEnabled();
    await user.click(screen.getByTestId("model-api-discard"));
    expect(concurrency).toHaveValue("8");
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeDisabled();
    expect(
      screen.getByTestId("model-api-editor-announce"),
    ).toHaveTextContent("Draft changes discarded");
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
    expect(requests).toHaveLength(1);
  });
});

const SECRET_PATH = "/api/tenants/t1/model-api/secret";
const TEST_PATH = "/api/tenants/t1/model-api/test";

function expectNoLeak(value: string) {
  expect(document.body.innerHTML).not.toContain(value);
  expect(window.location.href).not.toContain(value);
  for (const storage of [window.localStorage, window.sessionStorage]) {
    for (let index = 0; index < storage.length; index += 1) {
      const key = storage.key(index) ?? "";
      expect(key).not.toContain(value);
      expect(storage.getItem(key) ?? "").not.toContain(value);
    }
  }
}

describe("ModelApiTab credential version binding and probe (CF)", () => {
  it("C04F binds a credential version without prefilling, retaining or persisting the input", async () => {
    const user = userEvent.setup();
    const versionId = "12345678-1234-4123-8123-123456789abc";
    const plaintext = "sk-live-should-never-appear";
    const base = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
      secret_configured: false,
    };
    const updated = {
      ...base,
      rev: 4,
      generation: 3,
      secret_configured: true,
    };
    let secretPuts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(base);
      }
      if (pathname === SECRET_PATH && init.method === "PUT") {
        secretPuts += 1;
        return Response.json(updated);
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const input = screen.getByTestId("model-api-credential-input");
    expect(input).toHaveValue("");
    expect(input).toHaveAttribute("autocomplete", "off");

    // A provider secret is not accepted by the version field and is cleared.
    await user.type(input, plaintext);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    expect(await screen.findByTestId("model-api-credential-invalid")).toHaveTextContent(
      "Enter a valid credential version ID (UUID).",
    );
    expect(input).toHaveValue("");
    expect(secretPuts).toBe(0);
    expectNoLeak(plaintext);

    // Opening the confirmation clears the input; cancel leaves it empty.
    await user.type(input, versionId);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    const dialog = await screen.findByTestId("model-api-secret-dialog");
    expect(dialog).toHaveTextContent(
      "This binds the credential for every workspace in the tenant",
    );
    expect(input).toHaveValue("");
    expectNoLeak(versionId);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("model-api-secret-dialog")).not.toBeInTheDocument();
    });
    expect(input).toHaveValue("");
    expect(secretPuts).toBe(0);
    expectNoLeak(versionId);

    // Confirming submits only the version ID and leaves the input empty.
    await user.type(input, versionId);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    const confirmDialog = await screen.findByTestId("model-api-secret-dialog");
    expect(input).toHaveValue("");
    expectNoLeak(versionId);
    await user.click(within(confirmDialog).getByTestId("model-api-secret-confirm"));
    await waitFor(() => expect(secretPuts).toBe(1));
    expect(await screen.findByTestId("model-api-credential-status")).toHaveTextContent(
      "Configured",
    );
    await waitFor(() => {
      expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
        "Credential version bound",
      );
    });
    const puts = requestsFor(requests, SECRET_PATH, "PUT");
    expect(puts).toHaveLength(1);
    expect(headersOf(puts[0]!.init)["If-Match"]).toBe('"3"');
    expect(headersOf(puts[0]!.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(JSON.parse(String(puts[0]!.init.body))).toEqual({
      version_id: versionId,
    });
    expect(String(puts[0]!.init.body)).not.toContain(plaintext);
    expect(input).toHaveValue("");
    expectNoLeak(plaintext);
    expectNoLeak(versionId);
  });

  it("C04F requires the configuration to be disabled before replacing the credential version", async () => {
    const { requests } = renderTenantAdmin((pathname) => {
      if (pathname === TENANT_PATH) return Response.json(EDITABLE_VIEW);
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByTestId("model-api-credential-input")).toBeDisabled();
    expect(screen.getByTestId("model-api-credential-submit")).toBeDisabled();
    expect(screen.getByTestId("model-api-credential-submit")).toHaveTextContent(
      "Replace credential version",
    );
    expect(screen.getByTestId("model-api-credential-blocked")).toHaveTextContent(
      "Disable the model API before replacing the credential version.",
    );
    expect(requestsFor(requests, SECRET_PATH, "PUT")).toHaveLength(0);
  });

  it("C04F replaces the credential version with tenant-wide impact and sends one PUT on double-click", async () => {
    const versionId = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee";
    const base = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
    };
    let putCount = 0;
    let resolvePut: ((response: Response) => void) | undefined;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(base);
      }
      if (pathname === SECRET_PATH && init.method === "PUT") {
        putCount += 1;
        return new Promise<Response>((resolve) => {
          resolvePut = resolve;
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const user = userEvent.setup();
    const input = screen.getByTestId("model-api-credential-input");
    await user.type(input, versionId);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    const dialog = await screen.findByTestId("model-api-secret-dialog");
    expect(dialog).toHaveTextContent(
      "This replaces the credential version for every workspace in the tenant",
    );
    expect(within(dialog).getByTestId("model-api-secret-impact-rotation")).toHaveTextContent(
      "the previous credential is not restored",
    );
    expect(input).toHaveValue("");
    const confirm = within(dialog).getByTestId("model-api-secret-confirm");
    fireEvent.click(confirm);
    fireEvent.click(confirm);
    await waitFor(() => expect(putCount).toBe(1));
    await act(async () => {
      resolvePut?.(
        Response.json({
          ...base,
          rev: 4,
          generation: 3,
          secret_configured: true,
        }),
      );
    });
    await waitFor(() => {
      expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
        "Credential version bound",
      );
    });
    const puts = requestsFor(requests, SECRET_PATH, "PUT");
    expect(puts).toHaveLength(1);
    expect(headersOf(puts[0]!.init)["If-Match"]).toBe('"3"');
    expect(JSON.parse(String(puts[0]!.init.body))).toEqual({
      version_id: versionId,
    });
    expect(input).toHaveValue("");
    expectNoLeak(versionId);
  });

  it("C04F refreshes on a 412 binding conflict and only submits again after re-entering the version ID", async () => {
    const user = userEvent.setup();
    const firstVersion = "11111111-1111-4111-8111-111111111111";
    const secondVersion = "22222222-2222-4222-8222-222222222222";
    const base = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
      secret_configured: false,
    };
    const latest = { ...base, rev: 4, generation: 3 };
    let gets = 0;
    let puts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        gets += 1;
        return Response.json(gets === 1 ? base : latest);
      }
      if (pathname === SECRET_PATH && init.method === "PUT") {
        puts += 1;
        if (puts === 1) {
          return Response.json(
            { code: "REV_CONFLICT", reason: "STALE", request_id: "req-bind-c1" },
            { status: 412 },
          );
        }
        return Response.json({
          ...latest,
          rev: 5,
          generation: 4,
          secret_configured: true,
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const input = screen.getByTestId("model-api-credential-input");
    await user.type(input, firstVersion);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    await user.click(await screen.findByTestId("model-api-secret-confirm"));

    const conflict = await screen.findByTestId("model-api-credential-conflict");
    expect(conflict).toHaveAttribute("role", "alert");
    expect(conflict).toHaveTextContent(
      "The configuration changed since you loaded it.",
    );
    expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
      "Model API configuration changed on the server. Refresh before binding again.",
    );
    expect(input).toHaveValue("");
    expect(input).toBeDisabled();
    expect(puts).toBe(1);
    expect(gets).toBe(1);

    await user.click(screen.getByTestId("model-api-credential-refresh"));
    await waitFor(() => expect(gets).toBe(2));
    await waitFor(() => {
      expect(screen.queryByTestId("model-api-credential-conflict")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
      "Latest configuration loaded. Enter the credential version ID again to submit.",
    );
    expect(input).toHaveValue("");
    expect(input).toBeEnabled();
    expect(puts).toBe(1);

    await user.type(input, secondVersion);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    await user.click(await screen.findByTestId("model-api-secret-confirm"));
    await waitFor(() => expect(puts).toBe(2));
    const secondPut = requestsFor(requests, SECRET_PATH, "PUT")[1]!;
    expect(headersOf(secondPut.init)["If-Match"]).toBe('"4"');
    expect(JSON.parse(String(secondPut.init.body))).toEqual({
      version_id: secondVersion,
    });
  });

  it("C04F maps a safe binding failure reason without echoing raw server detail or retrying", async () => {
    const user = userEvent.setup();
    const versionId = "33333333-3333-4333-8333-333333333333";
    const base = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
      secret_configured: false,
    };
    let puts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(base);
      }
      if (pathname === SECRET_PATH && init.method === "PUT") {
        puts += 1;
        return Response.json(
          {
            code: "INVALID_CONFIG",
            reason: "NO_SECRET",
            request_id: "req-bind-fail",
            raw_detail: "secret sk-live-raw-detail",
          },
          { status: 422 },
        );
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const input = screen.getByTestId("model-api-credential-input");
    await user.type(input, versionId);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    await user.click(await screen.findByTestId("model-api-secret-confirm"));
    await waitFor(() => expect(puts).toBe(1));
    const error = await screen.findByTestId("model-api-credential-error");
    expect(error).toHaveTextContent("Binding failed: Secret is not configured.");
    expect(error).toHaveTextContent("Request ID: req-bind-fail");
    expect(error).not.toHaveTextContent("secret sk-live-raw-detail");
    expect(document.body.innerHTML).not.toContain("sk-live-raw-detail");
    expect(input).toHaveValue("");
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30));
    });
    expect(requestsFor(requests, SECRET_PATH, "PUT")).toHaveLength(1);
  });

  it("C04F rejects a malformed binding response, keeps the trusted view and recovers after refresh", async () => {
    const user = userEvent.setup();
    const versionId = "44444444-4444-4444-8444-444444444444";
    const base = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
      secret_configured: false,
    };
    const latest = { ...base, rev: 4, generation: 3, secret_configured: true };
    let gets = 0;
    let puts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        gets += 1;
        return Response.json(gets === 1 ? base : latest);
      }
      if (pathname === SECRET_PATH && init.method === "PUT") {
        puts += 1;
        return Response.json({ unexpected: true });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const key = modelApiKeys.tenant("u1", "t1");
    expect(qc.getQueryData(key)).toMatchObject({
      configured: true,
      rev: 3,
      secret_configured: false,
    });
    expect(screen.getByTestId("model-api-credential-status")).toHaveTextContent(
      "Not configured",
    );
    const input = screen.getByTestId("model-api-credential-input");
    await user.type(input, versionId);
    await user.click(screen.getByTestId("model-api-credential-submit"));
    await user.click(await screen.findByTestId("model-api-secret-confirm"));
    await waitFor(() => expect(puts).toBe(1));

    const alert = await screen.findByTestId("model-api-credential-conflict");
    expect(alert).toHaveAttribute("role", "alert");
    expect(alert).toHaveTextContent(
      "The binding result could not be confirmed. Refresh the latest configuration to verify the credential status before trying again.",
    );
    const announce = screen.getByTestId("model-api-editor-announce");
    expect(announce).toHaveTextContent(
      "Could not confirm the credential binding result. Refresh the latest configuration before trying again.",
    );
    expect(announce).not.toHaveTextContent("Credential version bound");
    expect(input).toHaveValue("");
    expect(input).toBeDisabled();
    expect(screen.getByTestId("model-api-credential-status")).toHaveTextContent(
      "Not configured",
    );
    expect(screen.queryByTestId("model-api-secret-dialog")).not.toBeInTheDocument();
    expect(qc.getQueryData(key)).toMatchObject({
      configured: true,
      rev: 3,
      secret_configured: false,
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 40));
    });
    expect(puts).toBe(1);
    expect(gets).toBe(1);
    expect(requestsFor(requests, SECRET_PATH, "PUT")).toHaveLength(1);

    await user.click(screen.getByTestId("model-api-credential-refresh"));
    await waitFor(() => expect(gets).toBe(2));
    await waitFor(() => {
      expect(
        screen.queryByTestId("model-api-credential-conflict"),
      ).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("model-api-credential-status")).toHaveTextContent(
      "Configured",
    );
    expect(screen.getByTestId("model-api-credential-input")).toBeEnabled();
    expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
      "Latest configuration loaded. Enter the credential version ID again to submit.",
    );
    expect(qc.getQueryData(key)).toMatchObject({
      rev: 4,
      configured: true,
      secret_configured: true,
    });
    expect(puts).toBe(1);
  });

  it("C06F2 disables testing while the model API is disabled and does not send a probe", async () => {
    const base = {
      ...EDITABLE_VIEW,
      enabled: false,
      available: false,
      reason: "DISABLED",
    };
    const { requests } = renderTenantAdmin((pathname) => {
      if (pathname === TENANT_PATH) return Response.json(base);
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByTestId("model-api-test-button")).toBeDisabled();
    expect(screen.getByTestId("model-api-test-blocked")).toHaveTextContent(
      "Testing is unavailable while the model API is disabled. Enable it before testing.",
    );
    fireEvent.click(screen.getByTestId("model-api-test-button"));
    expect(requestsFor(requests, TEST_PATH, "POST")).toHaveLength(0);
  });

  it("C06F2 blocks testing when no credential is bound or egress is denied", async () => {
    const noSecret = { ...EDITABLE_VIEW, secret_configured: false };
    const first = renderTenantAdmin((pathname) => {
      if (pathname === TENANT_PATH) return Response.json(noSecret);
      return new Response("unexpected", { status: 500 });
    });
    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByTestId("model-api-test-blocked")).toHaveTextContent(
      "Bind a credential version before testing.",
    );
    expect(screen.getByTestId("model-api-test-button")).toBeDisabled();
    expect(requestsFor(first.requests, TEST_PATH, "POST")).toHaveLength(0);

    cleanup();
    const denied = {
      ...EDITABLE_VIEW,
      egress_permit: false,
      available: false,
      reason: "POLICY_DENIED",
    };
    const second = renderTenantAdmin((pathname) => {
      if (pathname === TENANT_PATH) return Response.json(denied);
      return new Response("unexpected", { status: 500 });
    });
    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    expect(screen.getByTestId("model-api-test-blocked")).toHaveTextContent(
      "Testing is blocked by the egress policy.",
    );
    expect(screen.getByTestId("model-api-test-button")).toBeDisabled();
    expect(requestsFor(second.requests, TEST_PATH, "POST")).toHaveLength(0);
  });

  it("C06F2 shows a safe timeout reason and does not resend the probe", async () => {
    const user = userEvent.setup();
    let posts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TEST_PATH && init.method === "POST") {
        posts += 1;
        return Response.json(
          { code: "TIMEOUT", reason: "UPSTREAM", request_id: "req-timeout-1" },
          { status: 504 },
        );
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    await user.click(screen.getByTestId("model-api-test-button"));
    expect(await screen.findByTestId("model-api-test-failure")).toHaveTextContent(
      "Connection test failed: the connection test timed out. No automatic retry was sent.",
    );
    expect(screen.getByTestId("model-api-test-request-id")).toHaveTextContent(
      "Request ID: req-timeout-1",
    );
    await waitFor(() => {
      expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
        "Connection test failed: the connection test timed out. No automatic retry was sent.",
      );
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 40));
    });
    expect(posts).toBe(1);
    expect(requestsFor(requests, TEST_PATH, "POST")).toHaveLength(1);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
    expect(screen.getByTestId("model-api-test-button")).toBeEnabled();
  });

  it("C06F2 treats a 200 probe result with missing fields as a safe failure without resending", async () => {
    const user = userEvent.setup();
    let posts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TEST_PATH && init.method === "POST") {
        posts += 1;
        return Response.json({ ok: true });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    await user.click(screen.getByTestId("model-api-test-button"));
    expect(await screen.findByTestId("model-api-test-failure")).toHaveTextContent(
      "Connection test failed: the test did not pass. No automatic retry was sent.",
    );
    expect(screen.queryByTestId("model-api-test-success")).not.toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("0 ms");
    await waitFor(() => {
      expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
        "Connection test failed: the test did not pass. No automatic retry was sent.",
      );
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 40));
    });
    expect(posts).toBe(1);
    expect(requestsFor(requests, TEST_PATH, "POST")).toHaveLength(1);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
    expect(screen.getByTestId("model-api-test-button")).toBeEnabled();
  });

  it("C06F2 treats a 200 probe result with an invalid latency as a safe failure without resending", async () => {
    const user = userEvent.setup();
    let posts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(EDITABLE_VIEW);
      }
      if (pathname === TEST_PATH && init.method === "POST") {
        posts += 1;
        return Response.json({
          ok: true,
          latency_ms: "fast",
          request_id: "req-bad-latency",
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    await user.click(screen.getByTestId("model-api-test-button"));
    expect(await screen.findByTestId("model-api-test-failure")).toHaveTextContent(
      "Connection test failed: the test did not pass. No automatic retry was sent.",
    );
    expect(screen.queryByTestId("model-api-test-success")).not.toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("0 ms");
    await waitFor(() => {
      expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
        "Connection test failed: the test did not pass. No automatic retry was sent.",
      );
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 40));
    });
    expect(posts).toBe(1);
    expect(requestsFor(requests, TEST_PATH, "POST")).toHaveLength(1);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
    expect(screen.getByTestId("model-api-test-button")).toBeEnabled();
  });

  it("C06FC prevents double clicks while testing and announces the successful result", async () => {
    const view = {
      ...EDITABLE_VIEW,
      profiles: [
        ...EDITABLE_VIEW.profiles,
        {
          ...EDITABLE_VIEW.profiles[0]!,
          id: "slow",
          label: "Slow",
          enabled: false,
        },
      ],
    };
    let posts = 0;
    let resolveTest: ((response: Response) => void) | undefined;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        return Response.json(view);
      }
      if (pathname === TEST_PATH && init.method === "POST") {
        posts += 1;
        return new Promise<Response>((resolve) => {
          resolveTest = resolve;
        });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    const select = screen.getByTestId("model-api-test-profile");
    expect(
      Array.from(select.querySelectorAll("option")).map((option) => option.textContent),
    ).toEqual(["Fast (fast)", "Balanced (balanced)"]);
    const button = screen.getByTestId("model-api-test-button");
    fireEvent.click(button);
    fireEvent.click(button);
    await waitFor(() => expect(posts).toBe(1));
    expect(button).toBeDisabled();
    expect(button).toHaveTextContent("Testing connection...");
    await act(async () => {
      resolveTest?.(
        Response.json({ ok: true, latency_ms: 142, request_id: "req-probe-1" }),
      );
    });
    expect(await screen.findByTestId("model-api-test-success")).toHaveTextContent(
      "Connection test passed in 142 ms. Request ID: req-probe-1",
    );
    await waitFor(() => {
      expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
        "Connection test passed in 142 ms. Request ID: req-probe-1",
      );
    });
    const post = requestsFor(requests, TEST_PATH, "POST")[0]!;
    expect(headersOf(post.init)["If-Match"]).toBe('"3"');
    expect(headersOf(post.init)["Idempotency-Key"]).toMatch(UUID_RE);
    expect(JSON.parse(String(post.init.body))).toEqual({ profile_id: "fast" });
    expect(posts).toBe(1);
    expect(requestsFor(requests, TENANT_PATH, "PUT")).toHaveLength(0);
    expect(button).toBeEnabled();
  });

  it("C06FC refreshes on a 412 test conflict without auto-resending", async () => {
    const user = userEvent.setup();
    const latest = { ...EDITABLE_VIEW, rev: 4, generation: 3 };
    let gets = 0;
    let posts = 0;
    const { requests } = renderTenantAdmin((pathname, init) => {
      if (pathname === TENANT_PATH && (init.method ?? "GET") === "GET") {
        gets += 1;
        return Response.json(gets === 1 ? EDITABLE_VIEW : latest);
      }
      if (pathname === TEST_PATH && init.method === "POST") {
        posts += 1;
        if (posts === 1) {
          return Response.json(
            { code: "REV_CONFLICT", reason: "STALE", request_id: "req-test-c1" },
            { status: 412 },
          );
        }
        return Response.json({ ok: true, latency_ms: 20, request_id: "req-ok-2" });
      }
      return new Response("unexpected", { status: 500 });
    });

    expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
    await user.click(screen.getByTestId("model-api-test-button"));
    await waitFor(() => expect(posts).toBe(1));
    expect(await screen.findByTestId("model-api-test-failure")).toHaveTextContent(
      "Connection test failed: the configuration changed on the server.",
    );
    expect(screen.getByTestId("model-api-test-button")).toBeDisabled();
    expect(gets).toBe(1);
    expect(screen.getByTestId("model-api-editor-announce")).toHaveTextContent(
      "Model API configuration changed on the server. Refresh before testing again.",
    );

    await user.click(screen.getByTestId("model-api-test-refresh"));
    await waitFor(() => expect(gets).toBe(2));
    await waitFor(() => {
      expect(screen.queryByTestId("model-api-test-result")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("model-api-test-button")).toBeEnabled();
    expect(posts).toBe(1);

    await user.click(screen.getByTestId("model-api-test-button"));
    await waitFor(() => expect(posts).toBe(2));
    const postsList = requestsFor(requests, TEST_PATH, "POST");
    expect(headersOf(postsList[1]!.init)["If-Match"]).toBe('"4"');
    expect(headersOf(postsList[1]!.init)["Idempotency-Key"]).not.toBe(
      headersOf(postsList[0]!.init)["Idempotency-Key"],
    );
  });

  it("C03FC exposes no credential binding or probe controls to non-tenant administrators", async () => {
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

    expect(
      (await screen.findAllByText("Inherit enterprise default")).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByTestId("model-api-credential-input")).not.toBeInTheDocument();
    expect(screen.queryByTestId("model-api-credential-submit")).not.toBeInTheDocument();
    expect(screen.queryByTestId("model-api-test-profile")).not.toBeInTheDocument();
    expect(screen.queryByTestId("model-api-test-button")).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Test connection" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Bind credential version" }),
    ).not.toBeInTheDocument();
    expect(requests.map((request) => request.pathname)).toEqual([
      "/api/workspaces/ws1/model-api",
    ]);
    expect(
      requests.filter((request) => (request.init.method ?? "GET") !== "GET"),
    ).toHaveLength(0);
  });
});
