import React from "react";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DragEndEvent } from "@dnd-kit/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Download, HardDrive, Terminal } from "@multica/ui/icons";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { useInitMenuOrderStore } from "@multica/core/navigation";
import { renderWithI18n } from "../../test/i18n";
import { AppShellProvider } from "../../layout/app-shell-context";
import { SpacePanel } from "../../layout/space-panel";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";

vi.mock("../../layout/panels/work-panel", () => ({
  WorkPanel: () => null,
  KeptRowsRelease: () => null,
}));

const stub = vi.hoisted(() => (name: string) => () => ({
  [name]: () => <div>{name}</div>,
}));
const modelApiAccess = vi.hoisted(() => ({
  current: {
    status: "resolved" as "loading" | "resolved",
    userId: "user-1" as string | null,
    tenantId: null as string | null,
    workspaceId: "ws-1" as string | null,
    canViewTenant: false,
    canViewWorkspace: false,
    canViewAny: false,
  },
}));
vi.mock("./model-api-access", () => ({
  useModelApiAccess: () => modelApiAccess.current,
}));
vi.mock("./account-tab", stub("AccountTab"));
vi.mock("./preferences-tab", stub("PreferencesTab"));
vi.mock("./appearance-tab", stub("AppearanceTab"));
vi.mock("./developer-access-tab", stub("DeveloperAccessTab"));
vi.mock("./workspace-tab", stub("WorkspaceTab"));
vi.mock("./members-tab", stub("MembersTab"));
vi.mock("./code-tab", stub("CodeTab"));
vi.mock("./channels-tab", stub("ChannelsTab"));
vi.mock("./notifications-tab", stub("NotificationsTab"));
vi.mock("./taxonomy-tab", stub("TaxonomyTab"));
vi.mock("../../workflows/workflows-tab", stub("WorkflowsTab"));
vi.mock("./quick-actions-tab", stub("QuickActionsTab"));
vi.mock("./keyboard-shortcuts-tab", stub("KeyboardShortcutsTab"));
vi.mock("./voice-input-tab", stub("VoiceInputTab"));
vi.mock("./plugins-tab", stub("PluginsTab"));
vi.mock("./mcp-tab", stub("McpTab"));
vi.mock("./billing-tab", stub("BillingTab"));

const dnd = vi.hoisted(() => ({
  onDragEnd: undefined as ((event: DragEndEvent) => void) | undefined,
}));
vi.mock("@dnd-kit/core", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@dnd-kit/core")>();
  return {
    ...actual,
    DndContext: (props: React.ComponentProps<typeof actual.DndContext>) => {
      dnd.onDragEnd = props.onDragEnd;
      return <actual.DndContext {...props} />;
    },
  };
});

const refetchRole = vi.hoisted(() => vi.fn(() => Promise.resolve()));
const shell = vi.hoisted(() => ({
  role: "owner" as "owner" | "admin" | "member" | "guest" | null,
  roleLoading: false,
  roleError: false,
  roleFetching: false,
  desktop: false,
  voice: false,
}));

vi.mock("@multica/core/paths", () => ({
  spaceForPath: () => "init",
  useCurrentWorkspace: () => ({
    id: "ws-1",
    name: "Acme",
    feature_flags: {},
  }),
  useWorkspacePaths: () => ({
    init: () => "/acme/init",
    settings: () => "/acme/settings",
    workspace: () => ({ settings: () => "/acme/settings" }),
  }),
}));
vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => false,
  useCurrentMember: () => ({
    role: shell.role,
    isLoading: shell.roleLoading,
    isError: shell.roleError,
    isFetching: shell.roleFetching,
    refetch: refetchRole,
  }),
}));
vi.mock("../../platform/local-directory", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../platform/local-directory")>()),
  isDesktopShell: () => shell.desktop,
}));
vi.mock("../../platform/local-voice", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../platform/local-voice")>()),
  localVoiceAPI: () => (shell.voice ? ({} as never) : undefined),
}));

const navigationState = { search: "" };
const replace = vi.fn();
const push = vi.fn();
vi.mock("../../navigation/context", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../navigation/context")>()),
  useNavigation: () => ({
    searchParams: new URLSearchParams(navigationState.search),
    hash: "",
    pathname: "/acme/init",
    replace,
    push,
  }),
}));

import { InitPage, type InitPageProps } from "./init-page";

const STORAGE_KEY = "multica_init_menu_order";

function deviceTabs(): NonNullable<InitPageProps["extraDeviceTabs"]> {
  return [
    {
      value: "daemon",
      label: "Daemon",
      icon: Terminal,
      content: <div>DaemonPanel</div>,
    },
    {
      value: "storage",
      label: "Storage",
      icon: HardDrive,
      content: <div>StoragePanel</div>,
    },
    {
      value: "updates",
      label: "Updates",
      icon: Download,
      content: <div>UpdatesPanel</div>,
    },
  ];
}

function tabOrder(group: "integrations" | "device" | "enterprise"): string[] {
  return Array.from(
    document.querySelectorAll<HTMLElement>(
      `[data-init-group="${group}"] [data-init-tab]`,
    ),
  ).map((el) => el.getAttribute("data-init-tab") ?? "");
}

function drag(from: string, to: string) {
  act(() => {
    dnd.onDragEnd?.({
      active: { id: from },
      over: { id: to },
    } as DragEndEvent);
  });
}

beforeEach(() => {
  localStorage.clear();
  useInitMenuOrderStore.setState({
    order: { integrations: null, device: null },
  });
  localStorage.clear();
  navigationState.search = "";
  shell.role = "owner";
  shell.roleLoading = false;
  shell.roleError = false;
  shell.roleFetching = false;
  shell.desktop = false;
  shell.voice = false;
  replace.mockClear();
  push.mockClear();
  refetchRole.mockClear();
  configStore.getState().setFeatureFlags({});
  modelApiAccess.current = {
    status: "resolved",
    userId: "user-1",
    tenantId: null,
    workspaceId: "ws-1",
    canViewTenant: false,
    canViewWorkspace: false,
    canViewAny: false,
  };
});

afterEach(() => {
  configStore.getState().setFeatureFlags({});
  vi.unstubAllGlobals();
});

describe("InitPage layout", () => {
  it("renders all Setup entries grouped under Integrations and This device", () => {
    shell.desktop = true;
    shell.voice = true;
    configStore.getState().setFeatureFlags({ [PLUGINS_V1_FLAG]: true });

    renderWithI18n(<InitPage extraDeviceTabs={deviceTabs()} />);

    expect(
      screen.getByRole("heading", { level: 1, name: "Setup" }),
    ).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Setup" });
    expect(
      within(nav).getByRole("heading", { level: 2, name: "Integrations & access" }),
    ).toBeInTheDocument();
    expect(
      within(nav).getByRole("heading", { level: 2, name: "This device" }),
    ).toBeInTheDocument();

    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "plugins",
      "access",
    ]);
    expect(tabOrder("device")).toEqual([
      "daemon",
      "voice-input",
      "storage",
      "updates",
    ]);
    const links = within(nav).getAllByRole("link");
    expect(links).toHaveLength(9);
    expect(links.map((link) => link.getAttribute("href"))).toEqual([
      "/acme/init?tab=code",
      "/acme/init?tab=channels",
      "/acme/init?tab=mcp",
      "/acme/init?tab=plugins",
      "/acme/init?tab=access",
      "/acme/init?tab=daemon",
      "/acme/init?tab=voice-input",
      "/acme/init?tab=storage",
      "/acme/init?tab=updates",
    ]);
  });

  it("omits device tabs on web and when voice input is unavailable", () => {
    renderWithI18n(<InitPage />);

    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "access",
    ]);
    expect(document.querySelector('[data-init-group="device"]')).toBeNull();
    expect(screen.queryByRole("link", { name: "Voice input" })).toBeNull();
  });

  it("shows desktop device tabs inside the desktop shell", () => {
    shell.desktop = true;
    shell.voice = true;

    renderWithI18n(<InitPage />);

    expect(tabOrder("device")).toEqual([
      "daemon",
      "voice-input",
      "storage",
      "updates",
    ]);
  });

  it("keeps Developer access for guests while hiding workspace integrations", () => {
    shell.desktop = true;
    shell.voice = true;
    shell.role = "guest";
    configStore.getState().setFeatureFlags({ [PLUGINS_V1_FLAG]: true });

    renderWithI18n(<InitPage extraDeviceTabs={deviceTabs()} />);

    expect(tabOrder("integrations")).toEqual(["access"]);
    expect(tabOrder("device")).toEqual([
      "daemon",
      "voice-input",
      "storage",
      "updates",
    ]);
    expect(screen.queryByRole("link", { name: "Code" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Messaging" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Shared MCP tools" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Plugins" })).toBeNull();
    expect(
      screen.getByRole("link", { name: "Developer access" }),
    ).toHaveAttribute("href", "/acme/init?tab=access");
  });

  it("keeps only Developer access mounted for guest tokens and MCP deep links", () => {
    shell.role = "guest";
    const { rerender } = renderWithI18n(<InitPage />);

    for (const section of ["tokens", "mcp"]) {
      navigationState.search = `tab=access&section=${section}`;
      rerender(<InitPage />);
      expect(tabOrder("integrations")).toEqual(["access"]);
      expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
      expect(
        screen.getByRole("link", { name: "Developer access" }),
      ).toHaveAttribute("aria-current", "page");
      expect(screen.queryByRole("link", { name: "Code" })).toBeNull();
    }
  });

  it("gates Plugins on its feature flag and marks admin-only tabs for members", () => {
    shell.role = "member";
    const { rerender } = renderWithI18n(<InitPage />);

    expect(tabOrder("integrations")).toEqual(["code", "channels", "mcp", "access"]);
    expect(
      screen.getAllByLabelText("Only owners and admins can change this"),
    ).toHaveLength(2);

    configStore.getState().setFeatureFlags({ [PLUGINS_V1_FLAG]: true });
    rerender(<InitPage />);

    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "plugins",
      "access",
    ]);
    expect(
      screen.getAllByLabelText("Only owners and admins can change this"),
    ).toHaveLength(3);
  });

  it("does not show admin locks to owners", () => {
    renderWithI18n(<InitPage />);

    expect(
      screen.queryByLabelText("Only owners and admins can change this"),
    ).toBeNull();
  });

  it("renders Setup entries in one vertical column with wrapping labels", () => {
    renderWithI18n(<InitPage extraDeviceTabs={deviceTabs()} />);

    const nav = screen.getByRole("navigation", { name: "Setup" });
    expect(nav).toHaveAttribute("data-slot", "init-nav");
    expect(nav.closest('[data-slot="list-column"]')).not.toBeNull();
    expect(screen.getAllByRole("navigation", { name: "Setup" })).toHaveLength(1);
    expect(nav.querySelectorAll("[data-init-tab]")).toHaveLength(7);
    for (const link of within(nav).getAllByRole("link")) {
      expect(link.querySelector("span")?.className).toContain("break-words");
      expect(link.className).not.toContain("truncate");
    }
    expect(document.querySelector('[data-slot="collab-nav"]')).toBeNull();
  });

  it("owns the vertical Setup column in the V1 layout without adding a duplicate in classic", () => {
    const { rerender } = renderWithI18n(
      <AppShellProvider v1Enabled>
        <InitPage />
      </AppShellProvider>,
    );
    expect(screen.getByRole("navigation", { name: "Setup" })).toHaveAttribute(
      "data-slot",
      "init-nav",
    );

    rerender(
      <AppShellProvider v1Enabled={false}>
        <InitPage />
      </AppShellProvider>,
    );
    expect(screen.queryByRole("navigation", { name: "Setup" })).toBeNull();
    expect(screen.getByRole("heading", { level: 1, name: "Setup" })).toBeInTheDocument();
  });
});

describe("InitPage active tab and deep links", () => {
  it("selects the tab from the URL and mounts its panel", () => {
    navigationState.search = "tab=access&section=tokens&view=logs";

    renderWithI18n(<InitPage />);

    expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Developer access" }),
    ).toHaveAttribute("aria-current", "page");
  });

  it("preserves unrelated query parameters when switching tabs", () => {
    navigationState.search = "tab=channels&integration=slack&keep=1";

    renderWithI18n(<InitPage />);

    expect(screen.getByText("ChannelsTab")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Developer access" }),
    ).toHaveAttribute(
      "href",
      "/acme/init?tab=access&keep=1",
    );
  });

  it("falls back to the first tab for unknown or out-of-scope URLs", () => {
    shell.role = "guest";
    navigationState.search = "tab=code";
    renderWithI18n(<InitPage />);
    expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Developer access" }),
    ).toHaveAttribute("aria-current", "page");
  });

  it("handles the desktop tabs and their panels", () => {
    navigationState.search = "tab=storage";
    renderWithI18n(<InitPage extraDeviceTabs={deviceTabs()} />);

    expect(screen.getByText("StoragePanel")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Storage" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("gives every draggable tab an accessible reorder handle", () => {
    renderWithI18n(<InitPage />);

    const code = screen.getByRole("link", { name: "Code" }).closest("li")!;
    expect(
      within(code).getByRole("button", { name: "Reorder Code" }),
    ).toBeInTheDocument();
  });
});

describe("InitPage role loading", () => {
  it("shows a retryable error instead of mounting workspace tabs when the role read fails", async () => {
    shell.role = null;
    shell.roleError = true;

    renderWithI18n(<InitPage />);

    expect(screen.queryByText("CodeTab")).toBeNull();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Couldn't load members.");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(refetchRole).toHaveBeenCalledTimes(1);
    await screen.findByRole("button", { name: "Retry" });
  });

  it("still mounts personal tabs when the role read fails", () => {
    shell.role = null;
    shell.roleError = true;
    navigationState.search = "tab=access";

    renderWithI18n(<InitPage />);

    expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
  });

  it("hides workspace tab content while the role is loading", () => {
    shell.role = null;
    shell.roleLoading = true;

    renderWithI18n(<InitPage />);

    expect(screen.queryByText("CodeTab")).toBeNull();
  });
});

describe("InitPage custom order", () => {
  it("reorders a category by drag, persists it across reloads, and resets to default", async () => {
    const { unmount } = renderWithI18n(<InitPage />);
    const reset = screen.getByRole("button", { name: "Reset to default order" });
    expect(reset).toBeDisabled();

    drag("access", "code");

    expect(tabOrder("integrations")).toEqual([
      "access",
      "code",
      "channels",
      "mcp",
    ]);
    expect(reset).not.toBeDisabled();
    expect(
      screen.getByRole("link", { name: "Developer access" }),
    ).toHaveAttribute("aria-current", "page");

    const persisted = localStorage.getItem(STORAGE_KEY);
    expect(JSON.parse(persisted!).state.order.integrations).toEqual([
      "access",
      "code",
      "channels",
      "plugins",
      "mcp",
    ]);

    // Simulate a reload: forget in-memory state, restore the stored snapshot.
    unmount();
    localStorage.clear();
    useInitMenuOrderStore.setState({
      order: { integrations: null, device: null },
    });
    localStorage.setItem(STORAGE_KEY, persisted!);
    await useInitMenuOrderStore.persist.rehydrate();

    renderWithI18n(<InitPage />);
    expect(tabOrder("integrations")).toEqual([
      "access",
      "code",
      "channels",
      "mcp",
    ]);
    expect(
      screen.getByRole("link", { name: "Developer access" }),
    ).toHaveAttribute("aria-current", "page");
    expect(
      screen.getByRole("button", { name: "Reset to default order" }),
    ).not.toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Reset to default order" }));
    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "access",
    ]);
    expect(
      screen.getByRole("button", { name: "Reset to default order" }),
    ).toBeDisabled();
    expect(
      JSON.parse(localStorage.getItem(STORAGE_KEY)!).state.order.integrations,
    ).toBeNull();
  });

  it("keeps hidden tabs in their saved slots while reordering visible tabs", () => {
    renderWithI18n(<InitPage />);

    drag("access", "code");

    expect(JSON.parse(localStorage.getItem(STORAGE_KEY)!).state.order.integrations).toEqual([
      "access",
      "code",
      "channels",
      "plugins",
      "mcp",
    ]);
  });

  it("reorders device tabs independently of integration tabs", () => {
    shell.desktop = true;
    renderWithI18n(<InitPage extraDeviceTabs={deviceTabs()} />);

    drag("updates", "daemon");

    expect(tabOrder("device")).toEqual([
      "updates",
      "daemon",
      "storage",
    ]);
    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "access",
    ]);
    expect(
      JSON.parse(localStorage.getItem(STORAGE_KEY)!).state.order,
    ).toEqual({
      integrations: null,
      device: ["updates", "voice-input", "daemon", "storage"],
    });
  });
});

const MODEL_API_TENANT_VIEW = {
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

const MODEL_API_WORKSPACE_VIEW = {
  ...MODEL_API_TENANT_VIEW,
  rev: 7,
  generation: 4,
  egress_permit: undefined,
  secret_configured: undefined,
  choice_rev: 9,
  choices: { issue: "fast", epic: "" },
  invalid_steps: ["story"],
};

const MODEL_API_EMPTY_WORKSPACE_VIEW = {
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

const BF_TENANT_VIEW = {
  ...MODEL_API_TENANT_VIEW,
  default_profiles: { epic: "fast", story: "fast", issue: "fast" },
  profiles: [
    {
      ...MODEL_API_TENANT_VIEW.profiles[0],
      steps: ["epic", "story", "issue"],
    },
  ],
};

const INIT_UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

function installModelApiWriteFetch(
  handler: (
    pathname: string,
    init: RequestInit,
  ) => Response | Promise<Response>,
) {
  const requests: { pathname: string; init: RequestInit }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const pathname = new URL(String(input)).pathname;
      const requestInit = init ?? {};
      requests.push({ pathname, init: requestInit });
      return handler(pathname, requestInit);
    }),
  );
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return requests;
}

function renderInitLayout(layout: "classic" | "multica_v1", qc: QueryClient) {
  return layout === "classic" ? renderClassicInit(qc) : renderV1Init(qc);
}

function writeHeaders(init: RequestInit): Record<string, string> {
  return (init.headers ?? {}) as Record<string, string>;
}

function installModelApiFetch(handler: (pathname: string) => Response) {
  const requests: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const pathname = new URL(String(input)).pathname;
      requests.push(pathname);
      return handler(pathname);
    }),
  );
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return requests;
}

function grantModelApiAccess(
  overrides: Partial<typeof modelApiAccess.current> = {},
) {
  modelApiAccess.current = {
    status: "resolved",
    userId: "user-1",
    tenantId: "t1",
    workspaceId: "ws-1",
    canViewTenant: true,
    canViewWorkspace: true,
    canViewAny: true,
    ...overrides,
  };
}

function renderWithQuery(ui: React.ReactElement, qc: QueryClient) {
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <SidebarProvider>{ui}</SidebarProvider>
    </QueryClientProvider>,
  );
}

function renderClassicInit(qc: QueryClient) {
  return renderWithQuery(
    <AppShellProvider v1Enabled={false}>
      <SpacePanel />
      <InitPage />
    </AppShellProvider>,
    qc,
  );
}

function renderV1Init(qc: QueryClient) {
  return renderWithQuery(
    <AppShellProvider v1Enabled>
      <InitPage />
    </AppShellProvider>,
    qc,
  );
}

function groupOrder(): string[] {
  return Array.from(
    document.querySelectorAll<HTMLElement>("[data-init-group]"),
  ).map((el) => el.getAttribute("data-init-group") ?? "");
}

describe("InitPage enterprise model API entry", () => {
  it("appends the enterprise group after existing Setup entries in the classic layout", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    grantModelApiAccess();
    renderClassicInit(qc);

    const nav = screen.getByRole("navigation", { name: "Setup" });
    expect(screen.getAllByRole("navigation", { name: "Setup" })).toHaveLength(1);
    expect(nav).toHaveAttribute("data-slot", "init-nav");
    expect(screen.queryByRole("navigation", { name: "Setup" })).not.toBeNull();
    expect(groupOrder()).toEqual(["integrations", "enterprise"]);
    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "access",
    ]);
    expect(tabOrder("enterprise")).toEqual(["model-api"]);
    expect(
      within(nav).getByRole("heading", { level: 2, name: "Enterprise configuration" }),
    ).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: "Model API" })).toHaveAttribute(
      "href",
      "/acme/init?tab=model-api",
    );
  });

  it("appends the enterprise group at the end in the multica_v1 layout without duplicating Setup navigation", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    grantModelApiAccess();
    renderV1Init(qc);

    expect(screen.getAllByRole("navigation", { name: "Setup" })).toHaveLength(1);
    expect(groupOrder()).toEqual(["integrations", "enterprise"]);
    expect(tabOrder("integrations")).toEqual([
      "code",
      "channels",
      "mcp",
      "access",
    ]);
    expect(tabOrder("enterprise")).toEqual(["model-api"]);
    expect(screen.getByRole("link", { name: "Model API" })).toHaveAttribute(
      "href",
      "/acme/init?tab=model-api",
    );
    expect(document.querySelector('[data-slot="collab-nav"]')).toBeNull();
  });

  it("enters the read-only cards from a model-api deep link in both layouts", async () => {
    navigationState.search = "tab=model-api";
    grantModelApiAccess();
    const requests = installModelApiFetch((pathname) => {
      if (pathname === "/api/tenants/t1/model-api") {
        return Response.json(MODEL_API_TENANT_VIEW);
      }
      if (pathname === "/api/workspaces/ws-1/model-api") {
        return Response.json(MODEL_API_WORKSPACE_VIEW);
      }
      return new Response("unexpected", { status: 500 });
    });

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const classic = renderClassicInit(qc);
    expect(
      (await screen.findAllByRole("heading", { name: "Model API" })).length,
    ).toBeGreaterThan(0);
    expect(
      await screen.findByRole("heading", { level: 3, name: "Enterprise configuration" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("heading", { level: 3, name: "Workspace projection" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Model API" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(requests.map((path) => new URL(path, "https://x").pathname).sort()).toEqual([
      "/api/tenants/t1/model-api",
      "/api/workspaces/ws-1/model-api",
    ]);
    classic.unmount();

    requests.length = 0;
    const v1 = renderV1Init(qc);
    expect(
      (await screen.findAllByRole("heading", { name: "Model API" })).length,
    ).toBeGreaterThan(0);
    expect(
      await screen.findByRole("heading", { level: 3, name: "Enterprise configuration" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("heading", { level: 3, name: "Workspace projection" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Model API" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(requests.map((path) => new URL(path, "https://x").pathname).sort()).toEqual([
      "/api/tenants/t1/model-api",
      "/api/workspaces/ws-1/model-api",
    ]);
    v1.unmount();
  });

  it("keeps the entry hidden and falls back to the first tab for a denied deep link without requesting configuration", async () => {
    navigationState.search = "tab=model-api";
    const requests = installModelApiFetch(() => Response.json(MODEL_API_TENANT_VIEW));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderV1Init(qc);

    expect(screen.getByText("CodeTab")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Model API" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Enterprise configuration" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Model API" })).toBeNull();
    await waitFor(() => expect(requests).toEqual([]));
  });

  it.each([
    ["classic", "guest/null tenant role", null],
    ["classic", "conflicting tenant id", "t1"],
    ["multica_v1", "guest/null tenant role", null],
    ["multica_v1", "conflicting tenant id", "t1"],
  ] as const)(
    "hides the model API entry and sends no request for a denied deep link (%s, %s)",
    async (layout, _scenario, tenantId) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess({
        tenantId,
        canViewTenant: false,
        canViewWorkspace: false,
        canViewAny: false,
      });
      const requests = installModelApiFetch(() =>
        Response.json(MODEL_API_TENANT_VIEW),
      );
      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      });
      if (layout === "classic") {
        renderClassicInit(qc);
      } else {
        renderV1Init(qc);
      }

      expect(screen.getAllByText("CodeTab").length).toBeGreaterThan(0);
      expect(
        screen.getByRole("navigation", { name: "Setup" }),
      ).toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "Model API" })).toBeNull();
      expect(screen.queryByRole("heading", { name: "Model API" })).toBeNull();
      expect(
        screen.queryByRole("heading", { name: "Enterprise configuration" }),
      ).toBeNull();
      await waitFor(() => expect(requests).toEqual([]));
    },
  );

  it("hides the entry while access is undetermined and shows a loading card for the pending deep link", () => {
    navigationState.search = "tab=model-api";
    modelApiAccess.current = {
      status: "loading",
      userId: "user-1",
      tenantId: null,
      workspaceId: "ws-1",
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    };
    const requests = installModelApiFetch(() => Response.json(MODEL_API_TENANT_VIEW));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderV1Init(qc);

    expect(screen.queryByRole("link", { name: "Model API" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Enterprise configuration" })).toBeNull();
    expect(
      screen.getByRole("status", { name: "Loading model API configuration" }),
    ).toHaveAttribute("aria-busy", "true");
    expect(requests).toEqual([]);
  });

  it("shows the empty state to a workspace administrator when no configuration row exists", async () => {
    navigationState.search = "tab=model-api";
    grantModelApiAccess({ canViewTenant: false, canViewWorkspace: true });
    installModelApiFetch(() => Response.json(MODEL_API_EMPTY_WORKSPACE_VIEW));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderV1Init(qc);

    expect(
      (await screen.findAllByText("Model API is not configured")).length,
    ).toBeGreaterThan(0);
    expect(screen.getByText("Workspace projection")).toBeInTheDocument();
    expect(
      screen.getAllByText(/contact a tenant administrator/).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText("Secret")).toBeNull();
    expect(screen.queryByText("Egress permitted")).toBeNull();
  });

  it.each(["classic", "multica_v1"] as const)(
    "C01FB edits and saves the enterprise configuration from a model-api deep link in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(BF_TENANT_VIEW);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api" && init.method === "PUT") {
          const body = JSON.parse(String(init.body));
          return Response.json({
            ...BF_TENANT_VIEW,
            ...body,
            rev: 4,
            generation: 3,
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);
      const user = userEvent.setup();

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      expect(
        screen.getByRole("heading", { level: 3, name: "Workspace projection" }),
      ).toBeInTheDocument();
      const concurrency = screen.getByRole("textbox", {
        name: "Concurrent requests",
      });
      await user.clear(concurrency);
      await user.type(concurrency, "12");
      const fastLabel = screen.getByRole("textbox", { name: "Label" });
      await user.clear(fastLabel);
      await user.type(fastLabel, "Fast v2");
      await user.click(screen.getByRole("button", { name: "Save changes" }));
      const dialog = await screen.findByTestId("model-api-save-dialog");
      expect(dialog).toHaveTextContent(
        "This changes the model API configuration for every workspace in the tenant.",
      );
      await user.click(within(dialog).getByTestId("model-api-save-confirm"));
      await waitFor(() => {
        expect(
          requests.filter((request) => request.init.method === "PUT"),
        ).toHaveLength(1);
      });
      const put = requests.find((request) => request.init.method === "PUT")!;
      expect(put.pathname).toBe("/api/tenants/t1/model-api");
      expect(writeHeaders(put.init)["If-Match"]).toBe('"3"');
      expect(writeHeaders(put.init)["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      const body = JSON.parse(String(put.init.body));
      expect(body.limits.max_concurrency).toBe(12);
      expect(body.profiles[0].label).toBe("Fast v2");
      expect(body.default_profiles).toEqual({
        epic: "fast",
        story: "fast",
        issue: "fast",
      });
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API configuration saved");
      expect(screen.getByText("Profile Fast v2")).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Save changes" }),
      ).toBeDisabled();
      expect(screen.getAllByText("Workspace projection").length).toBeGreaterThan(0);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C05F handles a 412 conflict with refresh and compare in the %s layout",
    async (layout) => {
      const user = userEvent.setup();
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      const latestView = {
        ...BF_TENANT_VIEW,
        rev: 5,
        generation: 3,
        limits: { ...BF_TENANT_VIEW.limits, max_concurrency: 10 },
        profiles: [
          { ...BF_TENANT_VIEW.profiles[0], label: "Fast server" },
        ],
      };
      let tenantGetCount = 0;
      let putCount = 0;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          tenantGetCount += 1;
          return Response.json(
            tenantGetCount === 1 ? BF_TENANT_VIEW : latestView,
          );
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api" && init.method === "PUT") {
          putCount += 1;
          if (putCount === 1) {
            return Response.json(
              {
                code: "REV_CONFLICT",
                reason: "revision conflict",
                request_id: "req-i1",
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
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const concurrency = screen.getByRole("textbox", {
        name: "Concurrent requests",
      });
      await user.clear(concurrency);
      await user.type(concurrency, "11");
      await user.click(screen.getByRole("button", { name: "Save changes" }));
      await user.click(await screen.findByTestId("model-api-save-confirm"));

      const conflict = await screen.findByTestId("model-api-conflict");
      expect(conflict).toHaveTextContent(
        "Refresh to compare the latest saved configuration with your draft. Your draft has not been overwritten.",
      );
      expect(tenantGetCount).toBe(1);
      expect(concurrency).toHaveValue("11");
      expect(
        screen.getByRole("button", { name: "Save changes" }),
      ).toBeDisabled();

      await user.click(screen.getByTestId("model-api-conflict-refresh"));
      const compare = await screen.findByTestId("model-api-compare");
      expect(compare).toHaveTextContent(
        "Latest saved revision 5. Nothing is saved until you choose.",
      );
      const row = screen
        .getAllByTestId("model-api-compare-row")
        .find((item) =>
          within(item)
            .getAllByRole("cell")[0]!
            .textContent?.includes("Concurrent requests"),
        );
      expect(row).toBeDefined();
      expect(within(row!).getAllByRole("cell")[1]).toHaveTextContent("10");
      expect(within(row!).getAllByRole("cell")[2]).toHaveTextContent("11");
      expect(putCount).toBe(1);

      await user.click(screen.getByTestId("model-api-keep-draft"));
      expect(screen.queryByTestId("model-api-compare")).not.toBeInTheDocument();
      expect(concurrency).toHaveValue("11");
      await user.click(screen.getByRole("button", { name: "Save changes" }));
      await user.click(await screen.findByTestId("model-api-save-confirm"));
      await waitFor(() => expect(putCount).toBe(2));
      const puts = requests.filter((request) => request.init.method === "PUT");
      expect(writeHeaders(puts[0]!.init)["If-Match"]).toBe('"3"');
      expect(writeHeaders(puts[1]!.init)["If-Match"]).toBe('"5"');
      expect(writeHeaders(puts[1]!.init)["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      expect(writeHeaders(puts[1]!.init)["Idempotency-Key"]).not.toBe(
        writeHeaders(puts[0]!.init)["Idempotency-Key"],
      );
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API configuration saved");
    },
  );

  it.each([
    ["classic", "missing egress permission", {
      enabled: false,
      egress_permit: false,
      available: false,
      reason: "DISABLED",
    }, "Egress is not permitted for this tenant. Allow egress in the connection settings and save before enabling."],
    ["multica_v1", "missing egress permission", {
      enabled: false,
      egress_permit: false,
      available: false,
      reason: "DISABLED",
    }, "Egress is not permitted for this tenant. Allow egress in the connection settings and save before enabling."],
    ["classic", "egress policy denial", {
      enabled: false,
      egress_permit: true,
      available: false,
      reason: "POLICY_DENIED",
    }, "The deployment egress policy denies this endpoint. Enabling is unavailable until the policy allows it."],
    ["multica_v1", "egress policy denial", {
      enabled: false,
      egress_permit: true,
      available: false,
      reason: "POLICY_DENIED",
    }, "The deployment egress policy denies this endpoint. Enabling is unavailable until the policy allows it."],
  ] as const)(
    "C06F1 keeps enabling disabled and shows the reason in the %s layout (%s)",
    async (layout, _scenario, override, blocker) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      const requests = installModelApiWriteFetch((pathname) => {
        if (pathname === "/api/tenants/t1/model-api") {
          return Response.json({ ...BF_TENANT_VIEW, ...override });
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByTestId("model-api-enable-blocked")).toHaveTextContent(
        blocker,
      );
      const toggle = screen.getByRole("switch", { name: "Enable model API" });
      expect(toggle).toHaveAttribute("aria-disabled", "true");
      expect(toggle).toHaveAttribute("aria-checked", "false");
      fireEvent.click(toggle);
      expect(
        screen.queryByTestId("model-api-state-dialog"),
      ).not.toBeInTheDocument();
      expect(
        requests.filter((request) => (request.init.method ?? "GET") !== "GET"),
      ).toHaveLength(0);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C06FB announces a save failure and retries it in the %s layout",
    async (layout) => {
      const user = userEvent.setup();
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      let putCount = 0;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(BF_TENANT_VIEW);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api" && init.method === "PUT") {
          putCount += 1;
          if (putCount === 1) {
            return Response.json(
              {
                code: "DEPENDENCY_UNAVAILABLE",
                reason: "try again shortly",
                request_id: "req-i2",
              },
              { status: 503 },
            );
          }
          const body = JSON.parse(String(init.body));
          return Response.json({
            ...BF_TENANT_VIEW,
            ...body,
            rev: 4,
            generation: 3,
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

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
        "The server rejected the configuration: try again shortly",
      );
      expect(
        screen.getByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Could not save model API configuration");
      expect(concurrency).toHaveValue("12");
      await user.click(screen.getByTestId("model-api-save-retry"));
      await waitFor(() => expect(putCount).toBe(2));
      const puts = requests.filter((request) => request.init.method === "PUT");
      expect(writeHeaders(puts[1]!.init)["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      expect(writeHeaders(puts[1]!.init)["Idempotency-Key"]).toBe(
        writeHeaders(puts[0]!.init)["Idempotency-Key"],
      );
      expect(writeHeaders(puts[1]!.init)["If-Match"]).toBe('"3"');
      expect(String(puts[1]!.init.body)).toBe(String(puts[0]!.init.body));
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API configuration saved");
      await waitFor(() => {
        expect(
          screen.queryByTestId("model-api-save-error"),
        ).not.toBeInTheDocument();
      });
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C03FB blocks non-tenant administrators from submitting in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess({
        canViewTenant: false,
        canViewWorkspace: true,
        canViewAny: true,
      });
      const requests = installModelApiWriteFetch((pathname) => {
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(
        (await screen.findAllByText("Inherit enterprise default")).length,
      ).toBeGreaterThan(0);
      expect(screen.queryByTestId("model-api-editor")).not.toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Save changes" }),
      ).not.toBeInTheDocument();
      expect(screen.queryByRole("switch")).not.toBeInTheDocument();
      expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
      expect(requests.map((request) => request.pathname)).toEqual([
        "/api/workspaces/ws-1/model-api",
      ]);
      expect(
        requests.filter((request) => (request.init.method ?? "GET") !== "GET"),
      ).toHaveLength(0);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C03FB sends a single PUT when the save confirmation is double-clicked in the %s layout",
    async (layout) => {
      const user = userEvent.setup();
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      let resolvePut: ((response: Response) => void) | undefined;
      let putCount = 0;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(BF_TENANT_VIEW);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api" && init.method === "PUT") {
          putCount += 1;
          return new Promise<Response>((resolve) => {
            resolvePut = resolve;
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const concurrency = screen.getByRole("textbox", {
        name: "Concurrent requests",
      });
      await user.clear(concurrency);
      await user.type(concurrency, "12");
      await user.click(screen.getByRole("button", { name: "Save changes" }));
      const confirm = await screen.findByTestId("model-api-save-confirm");
      fireEvent.click(confirm);
      fireEvent.click(confirm);
      await waitFor(() => expect(putCount).toBe(1));
      expect(requests.filter((request) => request.init.method === "PUT")).toHaveLength(1);
      await act(async () => {
        resolvePut?.(
          Response.json({
            ...BF_TENANT_VIEW,
            limits: { ...BF_TENANT_VIEW.limits, max_concurrency: 12 },
            rev: 4,
            generation: 3,
          }),
        );
      });
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API configuration saved");
      expect(putCount).toBe(1);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C06F1/C05F invalidates a stale activation retry after the revision changes and requires reconfirmation in the %s layout",
    async (layout) => {
      const user = userEvent.setup();
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      const disabledView = {
        ...BF_TENANT_VIEW,
        enabled: false,
        available: false,
        reason: "DISABLED",
      };
      const revokedView = {
        ...disabledView,
        rev: 4,
        generation: 3,
        egress_permit: false,
      };
      const restoredView = {
        ...revokedView,
        rev: 5,
        generation: 4,
        egress_permit: true,
      };
      let tenantGets = 0;
      let statePuts = 0;
      const stateRequests: RequestInit[] = [];
      installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          tenantGets += 1;
          if (tenantGets === 1) return Response.json(disabledView);
          if (tenantGets === 2) return Response.json(revokedView);
          return Response.json(restoredView);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api/state" && init.method === "PUT") {
          statePuts += 1;
          stateRequests.push(init);
          if (statePuts <= 2) {
            return Response.json(
              {
                code: "DEPENDENCY_UNAVAILABLE",
                reason: "try later",
                request_id: "req-state-retry",
              },
              { status: 503 },
            );
          }
          const body = JSON.parse(String(init.body));
          return Response.json({
            ...restoredView,
            enabled: body.enabled,
            rev: 6,
            generation: 5,
            available: true,
            reason: null,
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const toggle = screen.getByRole("switch", { name: "Enable model API" });
      expect(toggle).toHaveAttribute("aria-checked", "false");
      await user.click(toggle);
      await screen.findByTestId("model-api-state-dialog");
      await user.click(screen.getByTestId("model-api-state-confirm"));

      expect(await screen.findByTestId("model-api-state-error")).toHaveTextContent(
        "Could not update the model API status.",
      );
      expect(statePuts).toBe(1);
      const firstHeaders = writeHeaders(stateRequests[0]!);

      // A same-version retry is legitimate and reuses key, revision and body.
      await user.click(screen.getByTestId("model-api-state-retry"));
      await waitFor(() => expect(statePuts).toBe(2));
      const retryHeaders = writeHeaders(stateRequests[1]!);
      expect(retryHeaders["If-Match"]).toBe('"3"');
      expect(retryHeaders["Idempotency-Key"]).toBe(firstHeaders["Idempotency-Key"]);
      expect(String(stateRequests[1]!.body)).toBe(String(stateRequests[0]!.body));
      await waitFor(() => {
        expect(screen.getByTestId("model-api-state-retry")).toBeEnabled();
      });
      const staleRetry = screen.getByTestId("model-api-state-retry");

      // Another administrator revokes egress permission; the focus refresh
      // delivers a newer revision, which must invalidate the old retry.
      act(() => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await waitFor(() => expect(tenantGets).toBe(2));
      expect(await screen.findByTestId("model-api-enable-blocked")).toHaveTextContent(
        "Egress is not permitted for this tenant. Allow egress in the connection settings and save before enabling.",
      );
      await waitFor(() => {
        expect(screen.queryByTestId("model-api-state-error")).not.toBeInTheDocument();
      });
      expect(screen.queryByTestId("model-api-state-retry")).not.toBeInTheDocument();
      expect(toggle).toHaveAttribute("aria-disabled", "true");
      fireEvent.click(toggle);
      fireEvent.click(staleRetry);
      expect(screen.queryByTestId("model-api-state-dialog")).not.toBeInTheDocument();
      await act(async () => {
        await Promise.resolve();
      });
      expect(statePuts).toBe(2);

      // Restoring the permission must not revive the old retry; the
      // administrator has to confirm enabling again on the newest revision.
      act(() => {
        window.dispatchEvent(new Event("visibilitychange"));
      });
      await waitFor(() => expect(tenantGets).toBe(3));
      await waitFor(() => {
        expect(screen.queryByTestId("model-api-enable-blocked")).not.toBeInTheDocument();
      });
      await waitFor(() => {
        expect(toggle).not.toHaveAttribute("aria-disabled", "true");
      });
      expect(statePuts).toBe(2);
      await user.click(toggle);
      await screen.findByTestId("model-api-state-dialog");
      expect(statePuts).toBe(2);
      await user.click(screen.getByTestId("model-api-state-confirm"));
      await waitFor(() => expect(statePuts).toBe(3));
      const restoredHeaders = writeHeaders(stateRequests[2]!);
      expect(restoredHeaders["If-Match"]).toBe('"5"');
      expect(restoredHeaders["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      expect(restoredHeaders["Idempotency-Key"]).not.toBe(
        firstHeaders["Idempotency-Key"],
      );
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API enabled");
      expect(toggle).toHaveAttribute("aria-checked", "true");
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C06FB locks editing during a delayed save retry and keeps the original request in the %s layout",
    async (layout) => {
      const user = userEvent.setup();
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      let putCount = 0;
      let resolveRetry: ((response: Response) => void) | undefined;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(BF_TENANT_VIEW);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === "/api/tenants/t1/model-api" && init.method === "PUT") {
          putCount += 1;
          if (putCount === 1) {
            return Response.json(
              {
                code: "DEPENDENCY_UNAVAILABLE",
                reason: "try again shortly",
                request_id: "req-locked-retry",
              },
              { status: 503 },
            );
          }
          return new Promise<Response>((resolve) => {
            resolveRetry = resolve;
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const baseUrl = screen.getByTestId("model-api-base-url");
      const concurrency = screen.getByRole("textbox", {
        name: "Concurrent requests",
      });
      await user.clear(concurrency);
      await user.type(concurrency, "12");
      await user.click(screen.getByRole("button", { name: "Save changes" }));
      await user.click(await screen.findByTestId("model-api-save-confirm"));

      expect(await screen.findByTestId("model-api-save-error")).toBeInTheDocument();
      expect(putCount).toBe(1);
      await user.click(screen.getByTestId("model-api-save-retry"));
      await waitFor(() => expect(putCount).toBe(2));

      expect(baseUrl).toBeDisabled();
      expect(concurrency).toBeDisabled();
      expect(screen.getByTestId("model-api-add-profile")).toBeDisabled();
      const saveButton = screen.getByTestId("model-api-save");
      expect(saveButton).toBeDisabled();
      expect(saveButton).toHaveTextContent("Saving");
      const firstPut = requests.filter((request) => request.init.method === "PUT")[0]!;
      const retryPut = requests.filter((request) => request.init.method === "PUT")[1]!;
      expect(writeHeaders(retryPut.init)["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      expect(writeHeaders(retryPut.init)["Idempotency-Key"]).toBe(
        writeHeaders(firstPut.init)["Idempotency-Key"],
      );
      expect(writeHeaders(retryPut.init)["If-Match"]).toBe('"3"');
      expect(String(retryPut.init.body)).toBe(String(firstPut.init.body));

      // Editing is locked while the retry is in flight, so later input cannot
      // be accepted and then silently dropped by the delayed response.
      fireEvent.change(concurrency, { target: { value: "99" } });
      fireEvent.change(baseUrl, {
        target: { value: "https://changed.models.example.test" },
      });
      expect(concurrency).toHaveValue("12");
      expect(baseUrl).toHaveValue("https://models.example.test");

      await act(async () => {
        resolveRetry?.(
          Response.json({
            ...BF_TENANT_VIEW,
            ...JSON.parse(String(retryPut.init.body)),
            rev: 4,
            generation: 3,
          }),
        );
      });
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Model API configuration saved");
      await waitFor(() => {
        expect(
          screen.queryByTestId("model-api-save-error"),
        ).not.toBeInTheDocument();
      });
      expect(putCount).toBe(2);
      expect(baseUrl).toHaveValue("https://models.example.test");
      expect(concurrency).toHaveValue("12");
      expect(concurrency).toBeEnabled();
      expect(baseUrl).toBeEnabled();
    },
  );
});

const DF_PROFILES = [
  ...MODEL_API_TENANT_VIEW.profiles,
  {
    id: "smart",
    label: "Smart",
    model: "model-smart",
    steps: ["issue", "story"],
    enabled: true,
    max_input_bytes: 32000,
    max_output_tokens: 4096,
    max_cost_per_call_micros: 8000,
  },
];

const DF_WORKSPACE_VIEW = {
  ...MODEL_API_TENANT_VIEW,
  rev: 7,
  generation: 4,
  egress_permit: undefined,
  secret_configured: undefined,
  default_profiles: { issue: "fast", story: "smart" },
  profiles: DF_PROFILES,
  choice_rev: 9,
  choices: { issue: "fast" },
  invalid_steps: [] as string[],
};

type DfWriteRequest = {
  pathname: string;
  method: string;
  headers: Record<string, string>;
  body: unknown;
};

function installDfFetch(
  handler: (pathname: string, init: RequestInit) => Response,
) {
  const requests: DfWriteRequest[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const pathname = new URL(String(input)).pathname;
      const method = (init?.method ?? "GET").toUpperCase();
      const headers = (init?.headers ?? {}) as Record<string, string>;
      let body: unknown;
      if (typeof init?.body === "string") body = JSON.parse(init.body);
      requests.push({ pathname, method, headers, body });
      return handler(pathname, init ?? {});
    }),
  );
  const client = new ApiClient("https://api.example.test");
  client.setToken("token-1");
  setApiInstance(client);
  return requests;
}

describe("InitPage workspace model API choices in both layouts (DF)", () => {
  it.each(["classic", "multica_v1"] as const)(
    "re-selects from an invalid step with keyboard, Tabs to Save and presses Enter in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess({ canViewTenant: false, canViewWorkspace: true });
      const invalidView = {
        ...DF_WORKSPACE_VIEW,
        choice_rev: 12,
        choices: { issue: "fast", story: "removed" },
        invalid_steps: ["story"],
      };
      const updated = {
        ...DF_WORKSPACE_VIEW,
        choice_rev: 13,
        choices: { issue: "fast", story: "smart" },
        invalid_steps: [],
      };
      const requests = installDfFetch((pathname, init) => {
        if (pathname === "/api/workspaces/ws-1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(invalidView);
        }
        if (
          pathname === "/api/workspaces/ws-1/model-api/choices" &&
          init.method === "PUT"
        ) {
          return Response.json(updated);
        }
        return new Response("unexpected", { status: 500 });
      });
      const user = userEvent.setup();
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      if (layout === "classic") {
        renderClassicInit(qc);
      } else {
        renderV1Init(qc);
      }

      const story = await screen.findByRole("combobox", { name: "Story" });
      expect(story.tagName).toBe("SELECT");
      expect(story).toHaveValue("removed");
      expect(story).toHaveAttribute("aria-invalid", "true");
      expect(screen.getByText("Some steps are invalid")).toBeInTheDocument();
      expect(screen.getByRole("combobox", { name: "Epic" })).toBeInTheDocument();
      expect(screen.getByRole("combobox", { name: "Issue" })).toHaveValue("fast");
      const save = screen.getByRole("button", { name: "Save choices" });
      expect(save).toBeDisabled();
      // Layout-specific shell still hosts the same shared choice controls.
      if (layout === "classic") {
        expect(document.querySelector('[data-slot="space-panel"]')).not.toBeNull();
      } else {
        expect(document.querySelector('[data-slot="list-column"]')).not.toBeNull();
        expect(document.querySelector('[data-slot="collab-nav"]')).toBeNull();
        expect(screen.getAllByRole("navigation", { name: "Setup" })).toHaveLength(1);
      }
      // No workspace override inputs are rendered in either layout.
      expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
      expect(screen.queryByRole("switch")).not.toBeInTheDocument();

      // Start on the invalid step, re-select a valid profile, Tab through the
      // remaining control to Save, and activate it with Enter.
      story.focus();
      expect(story).toHaveFocus();
      await user.selectOptions(story, "smart");
      expect(story).toHaveValue("smart");
      expect(story).not.toHaveAttribute("aria-invalid");
      expect(save).toBeEnabled();
      await user.tab();
      expect(screen.getByRole("combobox", { name: "Issue" })).toHaveFocus();
      await user.tab();
      expect(save).toHaveFocus();
      await user.keyboard("{Enter}");

      await waitFor(() =>
        expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1),
      );
      // Wait for the save to settle before checking the announcement and focus.
      expect(
        await screen.findByText("Workspace choices saved."),
      ).toBeInTheDocument();
      expect(requests.filter((request) => request.method === "PUT")).toHaveLength(1);
      const put = requests.find((request) => request.method === "PUT")!;
      expect(put.pathname).toBe("/api/workspaces/ws-1/model-api/choices");
      expect(put.headers["If-Match"]).toBe('"7-12"');
      expect(put.headers["Idempotency-Key"]).toBeTruthy();
      expect(put.body).toEqual({ choices: { issue: "fast", story: "smart" } });
      expect(Object.keys(put.body as Record<string, unknown>)).toEqual(["choices"]);
      expect(screen.queryByText("Some steps are invalid")).not.toBeInTheDocument();
      expect(screen.getByTestId("model-api-choices")).toHaveFocus();
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "exposes no override entry and shows the invalid-choice prompt in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess({ canViewTenant: false, canViewWorkspace: true });
      const invalidView = {
        ...DF_WORKSPACE_VIEW,
        choices: { issue: "fast", story: "removed" },
        invalid_steps: ["story"],
      };
      const requests = installDfFetch((pathname) => {
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(invalidView);
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      if (layout === "classic") {
        renderClassicInit(qc);
      } else {
        renderV1Init(qc);
      }

      const story = await screen.findByRole("combobox", { name: "Story" });
      expect(story).toHaveValue("removed");
      expect(screen.getByText("Some steps are invalid")).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Save choices" }),
      ).toBeDisabled();
      expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
      expect(screen.queryByRole("switch")).not.toBeInTheDocument();
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 25));
      });
      expect(requests.map((request) => request.method)).toEqual(["GET"]);
    },
  );
});

const CF_SECRET_PATH = "/api/tenants/t1/model-api/secret";
const CF_TEST_PATH = "/api/tenants/t1/model-api/test";

function initStorageContains(value: string): boolean {
  for (const storage of [window.localStorage, window.sessionStorage]) {
    for (let index = 0; index < storage.length; index += 1) {
      const key = storage.key(index) ?? "";
      if (key.includes(value)) return true;
      if ((storage.getItem(key) ?? "").includes(value)) return true;
    }
  }
  return false;
}

describe("InitPage model API credential version and probe in both layouts (CF)", () => {
  it.each(["classic", "multica_v1"] as const)(
    "C04F binds a credential version without retaining or persisting the input in the %s layout",
    async (layout) => {
      const user = userEvent.setup();
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      const versionId = "12345678-1234-4123-8123-123456789abc";
      const plaintext = "sk-live-layout-secret";
      const base = {
        ...BF_TENANT_VIEW,
        enabled: false,
        available: false,
        reason: "DISABLED",
        secret_configured: false,
      };
      let secretPuts = 0;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(base);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === CF_SECRET_PATH && init.method === "PUT") {
          secretPuts += 1;
          return Response.json({
            ...base,
            rev: 4,
            generation: 3,
            secret_configured: true,
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const input = screen.getByTestId("model-api-credential-input");
      expect(input).toHaveValue("");

      await user.type(input, plaintext);
      await user.click(screen.getByTestId("model-api-credential-submit"));
      expect(await screen.findByTestId("model-api-credential-invalid")).toBeInTheDocument();
      expect(input).toHaveValue("");
      expect(document.body.innerHTML).not.toContain(plaintext);
      expect(initStorageContains(plaintext)).toBe(false);
      expect(secretPuts).toBe(0);

      await user.type(input, versionId);
      await user.click(screen.getByTestId("model-api-credential-submit"));
      const dialog = await screen.findByTestId("model-api-secret-dialog");
      expect(input).toHaveValue("");
      await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      await waitFor(() => {
        expect(screen.queryByTestId("model-api-secret-dialog")).not.toBeInTheDocument();
      });
      expect(input).toHaveValue("");
      expect(document.body.innerHTML).not.toContain(versionId);
      expect(initStorageContains(versionId)).toBe(false);
      expect(secretPuts).toBe(0);

      await user.type(input, versionId);
      await user.click(screen.getByTestId("model-api-credential-submit"));
      await user.click(await screen.findByTestId("model-api-secret-confirm"));
      await waitFor(() => expect(secretPuts).toBe(1));
      expect(await screen.findByTestId("model-api-credential-status")).toHaveTextContent(
        "Configured",
      );
      expect(
        await screen.findByTestId("model-api-editor-announce"),
      ).toHaveTextContent("Credential version bound");
      const put = requests.find((request) => request.pathname === CF_SECRET_PATH)!;
      expect(writeHeaders(put.init)["If-Match"]).toBe('"3"');
      expect(writeHeaders(put.init)["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      expect(JSON.parse(String(put.init.body))).toEqual({ version_id: versionId });
      expect(String(put.init.body)).not.toContain(plaintext);
      expect(input).toHaveValue("");
      expect(document.body.innerHTML).not.toContain(versionId);
      expect(document.body.innerHTML).not.toContain(plaintext);
      expect(initStorageContains(versionId)).toBe(false);
      expect(initStorageContains(plaintext)).toBe(false);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C03FC hides credential binding and probe from non-tenant administrators in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess({
        canViewTenant: false,
        canViewWorkspace: true,
        canViewAny: true,
      });
      const requests = installModelApiWriteFetch((pathname) => {
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(
        (await screen.findAllByText("Inherit enterprise default")).length,
      ).toBeGreaterThan(0);
      expect(screen.queryByTestId("model-api-credential-input")).not.toBeInTheDocument();
      expect(screen.queryByTestId("model-api-credential-submit")).not.toBeInTheDocument();
      expect(screen.queryByTestId("model-api-test-profile")).not.toBeInTheDocument();
      expect(screen.queryByTestId("model-api-test-button")).not.toBeInTheDocument();
      expect(requests.map((request) => request.pathname)).toEqual([
        "/api/workspaces/ws-1/model-api",
      ]);
      expect(
        requests.filter((request) => (request.init.method ?? "GET") !== "GET"),
      ).toHaveLength(0);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C06F2 blocks testing while disabled and shows a safe timeout without resending in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      const disabled = {
        ...BF_TENANT_VIEW,
        enabled: false,
        available: false,
        reason: "DISABLED",
      };
      const requests = installModelApiWriteFetch((pathname) => {
        if (pathname === "/api/tenants/t1/model-api") return Response.json(disabled);
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      expect(screen.getByTestId("model-api-test-button")).toBeDisabled();
      expect(screen.getByTestId("model-api-test-blocked")).toHaveTextContent(
        "Testing is unavailable while the model API is disabled. Enable it before testing.",
      );
      fireEvent.click(screen.getByTestId("model-api-test-button"));
      expect(
        requests.filter((request) => request.pathname === CF_TEST_PATH),
      ).toHaveLength(0);
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C06F2 shows a safe timeout reason and C06FC announces a single probe result in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      let posts = 0;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(BF_TENANT_VIEW);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === CF_TEST_PATH && init.method === "POST") {
          posts += 1;
          return Response.json(
            { code: "TIMEOUT", reason: "UPSTREAM", request_id: "req-cf-timeout" },
            { status: 504 },
          );
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const button = screen.getByTestId("model-api-test-button");
      fireEvent.click(button);
      fireEvent.click(button);
      expect(await screen.findByTestId("model-api-test-failure")).toHaveTextContent(
        "Connection test failed: the connection test timed out. No automatic retry was sent.",
      );
      expect(
        screen.getByTestId("model-api-editor-announce"),
      ).toHaveTextContent(
        "Connection test failed: the connection test timed out. No automatic retry was sent.",
      );
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 30));
      });
      expect(posts).toBe(1);
      const post = requests.find((request) => request.pathname === CF_TEST_PATH)!;
      expect(writeHeaders(post.init)["If-Match"]).toBe('"3"');
      expect(writeHeaders(post.init)["Idempotency-Key"]).toMatch(INIT_UUID_RE);
      expect(JSON.parse(String(post.init.body))).toEqual({ profile_id: "fast" });
      expect(button).toBeEnabled();
    },
  );

  it.each(["classic", "multica_v1"] as const)(
    "C06FC prevents double clicks and announces a successful probe in the %s layout",
    async (layout) => {
      navigationState.search = "tab=model-api";
      grantModelApiAccess();
      let posts = 0;
      let resolveTest: ((response: Response) => void) | undefined;
      const requests = installModelApiWriteFetch((pathname, init) => {
        if (pathname === "/api/tenants/t1/model-api" && (init.method ?? "GET") === "GET") {
          return Response.json(BF_TENANT_VIEW);
        }
        if (pathname === "/api/workspaces/ws-1/model-api") {
          return Response.json(MODEL_API_WORKSPACE_VIEW);
        }
        if (pathname === CF_TEST_PATH && init.method === "POST") {
          posts += 1;
          return new Promise<Response>((resolve) => {
            resolveTest = resolve;
          });
        }
        return new Response("unexpected", { status: 500 });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      renderInitLayout(layout, qc);

      expect(await screen.findByText("Profile Fast")).toBeInTheDocument();
      const button = screen.getByTestId("model-api-test-button");
      fireEvent.click(button);
      fireEvent.click(button);
      await waitFor(() => expect(posts).toBe(1));
      expect(button).toBeDisabled();
      expect(button).toHaveTextContent("Testing connection...");
      await act(async () => {
        resolveTest?.(
          Response.json({ ok: true, latency_ms: 88, request_id: "req-cf-ok" }),
        );
      });
      expect(await screen.findByTestId("model-api-test-success")).toHaveTextContent(
        "Connection test passed in 88 ms. Request ID: req-cf-ok",
      );
      await waitFor(() => {
        expect(
          screen.getByTestId("model-api-editor-announce"),
        ).toHaveTextContent(
          "Connection test passed in 88 ms. Request ID: req-cf-ok",
        );
      });
      expect(posts).toBe(1);
      expect(
        requests.filter((request) => request.pathname === CF_TEST_PATH),
      ).toHaveLength(1);
      expect(
        requests.filter(
          (request) =>
            request.pathname === "/api/tenants/t1/model-api" &&
            (request.init.method ?? "GET") !== "GET",
        ),
      ).toHaveLength(0);
      expect(button).toBeEnabled();
    },
  );
});
