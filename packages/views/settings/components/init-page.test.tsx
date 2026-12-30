import React from "react";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DragEndEvent } from "@dnd-kit/core";
import { Download, HardDrive, Terminal } from "@multica/ui/icons";
import { configStore } from "@multica/core/config";
import { PLUGINS_V1_FLAG } from "@multica/core/feature-flags";
import { useInitMenuOrderStore } from "@multica/core/navigation";
import { renderWithI18n } from "../../test/i18n";
import { AppShellProvider } from "../../layout/app-shell-context";

const stub = vi.hoisted(() => (name: string) => () => ({
  [name]: () => <div>{name}</div>,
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

function tabOrder(group: "integrations" | "device"): string[] {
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
});

afterEach(() => {
  configStore.getState().setFeatureFlags({});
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
