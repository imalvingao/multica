import { fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { configStore } from "@multica/core/config";
import { useV1LayoutOverrideStore } from "@multica/core/navigation";
import {
  BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG,
  PLUGINS_V1_FLAG,
} from "@multica/core/feature-flags";
import { renderWithI18n } from "../../test/i18n";
import { ScrollRestorationProvider } from "../../platform";

// This file tests the settings SHELL — the chrome around the tabs — so every
// tab panel is stubbed out. Their contents have their own test files. Profile
// and Messaging keep the real SettingsTab, which is what feeds the page header.
const stub = vi.hoisted(() => (name: string) => () => ({
  [name]: () => <div>{name}</div>,
}));
const tabs = vi.hoisted(() => ({ channelDetail: false }));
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
vi.mock("./account-tab", async () => {
  const { SettingsTab } = await import("./settings-layout");
  return {
    AccountTab: () => (
      <SettingsTab
        title="Profile"
        description="How you appear to your team."
        scope="account"
        actions={<button type="button">Sign out</button>}
      >
        <div>AccountTab</div>
      </SettingsTab>
    ),
  };
});
vi.mock("./channels-tab", async () => {
  const { SettingsTab } = await import("./settings-layout");
  return {
    ChannelsTab: () =>
      tabs.channelDetail ? (
        <SettingsTab title="Slack" scope="workspace" breadcrumb={<nav>Messaging</nav>}>
          <div>SlackDetail</div>
        </SettingsTab>
      ) : (
        <SettingsTab title="Messaging" scope="workspace">
          <div>ChannelsTab</div>
        </SettingsTab>
      ),
  };
});
vi.mock("./preferences-tab", stub("PreferencesTab"));
vi.mock("./developer-access-tab", stub("DeveloperAccessTab"));
vi.mock("./workspace-tab", stub("WorkspaceTab"));
vi.mock("./members-tab", stub("MembersTab"));
vi.mock("./code-tab", stub("CodeTab"));
vi.mock("./notifications-tab", stub("NotificationsTab"));
vi.mock("./taxonomy-tab", stub("TaxonomyTab"));
vi.mock("../../workflows/workflows-tab", stub("WorkflowsTab"));
vi.mock("./quick-actions-tab", stub("QuickActionsTab"));
vi.mock("./keyboard-shortcuts-tab", stub("KeyboardShortcutsTab"));
vi.mock("./voice-input-tab", stub("VoiceInputTab"));
vi.mock("./plugins-tab", stub("PluginsTab"));
vi.mock("./mcp-tab", stub("McpTab"));
vi.mock("./billing-tab", stub("BillingTab"));
vi.mock("./model-api-tab", stub("ModelApiTab"));
// The search index reads cached notification preferences; the shell has none.
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: undefined }),
}));

const refetchRole = vi.hoisted(() => vi.fn(() => Promise.resolve()));
const shell = vi.hoisted(() => ({
  appsAvailable: false,
  role: "owner" as "owner" | "admin" | "member" | "guest" | null,
  roleLoading: false,
  roleError: false,
  roleFetching: false,
  v1Enabled: false,
}));
vi.mock("../../common/use-composio-available", () => ({
  useComposioAvailable: () => shell.appsAvailable,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: "ws-1",
    name: "Acme",
    feature_flags: shell.v1Enabled ? { multica_v1: true } : {},
  }),
  useWorkspacePaths: () => ({
    autopilots: () => "/acme/autopilots",
    apps: () => "/acme/apps",
    settings: () => "/acme/settings",
  }),
}));
vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({
    role: shell.role,
    isLoading: shell.roleLoading,
    isError: shell.roleError,
    isFetching: shell.roleFetching,
    refetch: refetchRole,
  }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1", name: "Ada Lovelace", avatar_url: null } };
  const useAuthStore = Object.assign(
    (selector?: (s: typeof state) => unknown) =>
      selector ? selector(state) : state,
    { getState: () => state },
  );
  return { useAuthStore };
});

const replace = vi.fn();
const push = vi.fn();
const navigationState = { search: "" };
vi.mock("../../navigation/context", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../navigation/context")>()),
  useNavigation: () => ({
    searchParams: new URLSearchParams(navigationState.search),
    hash: "",
    pathname: "/acme/settings",
    replace,
    push,
  }),
}));

// Compact by default: that is the width where the nav is a sheet and this
// trigger is the only way to reach it.
const layout = { compact: true };
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => layout.compact,
  useIsCompact: () => layout.compact,
}));

import { SettingsPage } from "./settings-page";

function NavStateProbe() {
  const { openMobile } = useSidebar();
  return <div data-testid="nav-open">{String(openMobile)}</div>;
}

function trigger() {
  return screen.getByRole("button", { name: "Toggle left sidebar" });
}

function nav() {
  return screen.getByRole("navigation", { name: "Settings" });
}

beforeEach(() => {
  layout.compact = true;
  navigationState.search = "";
  shell.appsAvailable = false;
  shell.role = "owner";
  shell.roleLoading = false;
  shell.roleError = false;
  shell.roleFetching = false;
  refetchRole.mockClear();
  shell.v1Enabled = false;
  tabs.channelDetail = false;
  modelApiAccess.current = {
    status: "resolved",
    userId: "user-1",
    tenantId: null,
    workspaceId: "ws-1",
    canViewTenant: false,
    canViewWorkspace: false,
    canViewAny: false,
  };
  configStore.getState().setFeatureFlags({});
  replace.mockClear();
  push.mockClear();
});

const deviceTabs = [
  {
    value: "daemon",
    label: "Daemon",
    icon: () => null,
    content: <div>DaemonTab</div>,
  },
];

describe("SettingsPage nav trigger", () => {
  it("opens the nav from settings at compact widths", () => {
    // At compact widths the nav is a sheet, so without this control a touch
    // user who lands here has no way back to it at all — the keyboard
    // shortcut is not an answer on a tablet.
    renderWithI18n(
      <SidebarProvider>
        <NavStateProbe />
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(screen.getByTestId("nav-open").textContent).toBe("false");

    fireEvent.click(trigger());

    expect(screen.getByTestId("nav-open").textContent).toBe("true");
  });

  it("hides the trigger only where the nav is a permanent column", () => {
    // The nav is in-flow from `lg` up, so the control is CSS-gated rather than
    // unmounted — jsdom applies no stylesheet, hence the class assertion.
    renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(trigger().className).toContain("lg:hidden");
  });

  it("still renders standalone, without a sidebar around it", () => {
    // Desktop mounts settings inside its own shell; the trigger has to no-op
    // rather than throw when there is no SidebarProvider above it.
    renderWithI18n(<SettingsPage />);

    expect(
      screen.queryByRole("button", { name: "Toggle left sidebar" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Settings" })).toBeInTheDocument();
  });
});

describe("SettingsPage header", () => {
  function pageHeader() {
    return within(screen.getByRole("banner"));
  }

  it.each([
    { search: "", label: "Profile" },
    { search: "tab=preferences", label: "Preferences" },
    { search: "tab=shortcuts", label: "Shortcuts" },
    { search: "tab=members", label: "Members" },
    { search: "tab=taxonomy", label: "Labels & properties" },
    { search: "tab=labels", label: "Labels & properties" },
    { search: "tab=properties", label: "Labels & properties" },
  ])("marks the $label nav item active for ?$search", ({ search, label }) => {
    navigationState.search = search;
    renderWithI18n(<SettingsPage />);

    expect(within(nav()).getByRole("link", { name: label })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("renders the page display title, description, and actions cleanly inside the reading column", () => {
    renderWithI18n(<SettingsPage />);

    expect(screen.getByRole("heading", { level: 2, name: "Profile" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Sign out" })).toBeInTheDocument();
    expect(screen.getByText("How you appear to your team.")).toBeInTheDocument();
    // Scope pill is hidden when the page's scope already matches its sidebar group.
    expect(screen.queryByText("Account · synced")).toBeNull();
    // Top chrome stays quiet until scrolled or in a drill-in detail page.
    expect(pageHeader().queryByRole("heading", { level: 2 })).toBeNull();
  });

});

describe("SettingsPage scroll restoration", () => {
  // Every settings page shares the route, so one page's offset must not land
  // on another when the content remounts.
  it("gives each page its own saved offset", () => {
    const get = vi.fn((key: string) =>
      key === "settings:members:" ? { top: 360, height: 1400 } : undefined,
    );
    navigationState.search = "tab=members";
    const { rerender } = renderWithI18n(
      <ScrollRestorationProvider adapter={{ get }}>
        <SettingsPage />
      </ScrollRestorationProvider>,
    );

    const members = screen.getByText("MembersTab").closest<HTMLElement>("[data-tab-scroll-root]")!;
    expect(members.getAttribute("data-tab-scroll-root")).toBe("settings:members:");
    expect(members.scrollTop).toBe(360);

    navigationState.search = "tab=labels";
    rerender(
      <ScrollRestorationProvider adapter={{ get }}>
        <SettingsPage />
      </ScrollRestorationProvider>,
    );
    const taxonomy = screen.getByText("TaxonomyTab").closest<HTMLElement>("[data-tab-scroll-root]")!;
    expect(taxonomy.getAttribute("data-tab-scroll-root")).toBe("settings:taxonomy:");
    expect(taxonomy.scrollTop).toBe(0);
  });

  it("reserves symmetrical scrollbar gutters so switching between long and short tab views does not jump page width", () => {
    renderWithI18n(<SettingsPage />);

    const scrollRoot = screen
      .getByText("AccountTab")
      .closest<HTMLElement>("[data-tab-scroll-root]")!;
    expect(scrollRoot.className).toContain("[scrollbar-gutter:stable_both-edges]");

    const nav = screen.getByRole("navigation", { name: "Settings" });
    expect(nav).toHaveClass("overflow-x-hidden", "overflow-y-auto", "scrollbar-gutter-panel");
  });
});

describe("SettingsPage legacy setup links", () => {
  it.each([
    ["tab=access", "DeveloperAccessTab", "Developer access"],
    ["tab=tokens", "DeveloperAccessTab", "Developer access"],
    ["tab=multica-mcp", "DeveloperAccessTab", "Developer access"],
    ["tab=channels&integration=slack&keep=1", "ChannelsTab", "Messaging"],
    ["tab=mcp", "McpTab", "Shared MCP tools"],
    ["tab=repositories&github_connected=1", "CodeTab", "Code"],
  ])("opens ?%s directly inside Settings without a route redirect", (search, tabText, linkName) => {
    navigationState.search = search;
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText(tabText)).toBeInTheDocument();
    if (linkName) {
      expect(within(nav()).getByRole("link", { name: linkName })).toHaveAttribute(
        "aria-current",
        "page",
      );
    }
    expect(replace).not.toHaveBeenCalled();
  });

  it("opens the Plugins tab from its legacy link when the plugin feature is enabled", () => {
    configStore.getState().setFeatureFlags({ [PLUGINS_V1_FLAG]: true });
    navigationState.search = "tab=plugins";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("PluginsTab")).toBeInTheDocument();
    expect(within(nav()).getByRole("link", { name: "Plugins" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(replace).not.toHaveBeenCalled();
  });

  it("opens the voice-input tab from its legacy deep link", () => {
    navigationState.search = "tab=voice-input&section=voice-model";
    renderWithI18n(
      <SettingsPage
        extraDeviceTabs={[
          ...deviceTabs,
          {
            value: "voice-input",
            label: "Voice input",
            icon: () => null,
            content: <div>VoiceInputTab</div>,
          },
        ]}
      />,
    );
    expect(screen.getByText("VoiceInputTab")).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();
  });

  it("opens a migrated desktop device tab from its legacy deep link", () => {
    navigationState.search = "tab=daemon&section=storage";
    renderWithI18n(<SettingsPage extraDeviceTabs={deviceTabs} />);
    expect(screen.getByText("DaemonTab")).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();
  });

  it("keeps guest legacy setup links on the visible Developer access tab", () => {
    shell.role = "guest";
    navigationState.search = "tab=tokens&section=tokens";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("DeveloperAccessTab")).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();
  });

  it("falls back to the first visible tab for setup tabs hidden from guests", () => {
    shell.role = "guest";
    navigationState.search = "tab=code";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("AccountTab")).toBeInTheDocument();
    expect(screen.queryByText("CodeTab")).not.toBeInTheDocument();
  });
});

describe("SettingsPage workflows", () => {
  it("mounts workflows without feature flag configuration", () => {
    navigationState.search = "tab=workflows";

    renderWithI18n(<SettingsPage />);

    expect(screen.getByText("WorkflowsTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Workflows & statuses" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.queryByRole("link", { name: "Issue statuses" })).not.toBeInTheDocument();
  });

  it("opens old status catalog links in workflows", () => {
    navigationState.search = "tab=issue-statuses";

    renderWithI18n(<SettingsPage />);

    expect(screen.getByText("WorkflowsTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Workflows & statuses" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("sends old wakeup default links to the issue wakeups list", () => {
    navigationState.search = "tab=wakeups";

    renderWithI18n(<SettingsPage />);

    expect(replace).toHaveBeenCalledWith("/acme/autopilots?tab=wakeups");
  });
});

describe("SettingsPage workspace subscription feature flag", () => {
  it("hides Billing and falls back to Workspace General from a direct URL", () => {
    navigationState.search = "tab=billing";

    renderWithI18n(<SettingsPage />);

    expect(
      screen.queryByRole("link", { name: "Billing" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("BillingTab")).not.toBeInTheDocument();
    expect(screen.getByText("WorkspaceTab")).toBeInTheDocument();
  });

  it("shows and mounts Billing only when explicitly enabled", () => {
    navigationState.search = "tab=billing";
    configStore.getState().setFeatureFlags({
      [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
    });

    renderWithI18n(<SettingsPage />);

    expect(screen.getByRole("link", { name: "Billing" })).toBeInTheDocument();
    expect(screen.getByText("BillingTab")).toBeInTheDocument();
  });

  it("does not mount Billing for a guest, even before the role is known", () => {
    navigationState.search = "tab=billing";
    configStore.getState().setFeatureFlags({
      [BILLING_WORKSPACE_SUBSCRIPTIONS_FLAG]: true,
    });
    shell.role = null;
    shell.roleLoading = true;

    const { rerender } = renderWithI18n(<SettingsPage />);
    expect(screen.queryByText("BillingTab")).not.toBeInTheDocument();

    shell.role = "guest";
    shell.roleLoading = false;
    rerender(<SettingsPage />);
    expect(screen.queryByText("BillingTab")).not.toBeInTheDocument();
  });

  it("shows a retryable load error instead of mounting workspace tabs when the initial member read fails", async () => {
    navigationState.search = "tab=members";
    shell.role = null;
    shell.roleLoading = false;
    shell.roleError = true;

    renderWithI18n(<SettingsPage />);

    expect(screen.queryByText("MembersTab")).not.toBeInTheDocument();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Couldn't load members.");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(refetchRole).toHaveBeenCalledTimes(1);
    await screen.findByRole("button", { name: "Retry" });
  });

  it("keeps TaxonomyTab mounted when the initial member read fails", () => {
    navigationState.search = "tab=taxonomy";
    shell.role = null;
    shell.roleLoading = false;
    shell.roleError = true;

    renderWithI18n(<SettingsPage />);

    expect(screen.getByText("TaxonomyTab")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("SettingsPage information architecture", () => {
  it("lists Personal, Workspace, Integrations and This device in the fixed order with migrated setup entries", () => {
    renderWithI18n(<SettingsPage extraDeviceTabs={deviceTabs} />);
    const sections = within(nav()).getAllByRole("region");
    expect(sections.map((section) => within(section).getByRole("heading").textContent)).toEqual([
      "Personal",
      "Acme",
      "Issues",
      "Integrations & access",
      "This device",
    ]);
    const personal = within(nav()).getByRole("region", { name: "Personal" });
    expect(within(personal).getByRole("link", { name: "Preferences" })).toBeInTheDocument();
    expect(within(personal).queryByRole("link", { name: "Developer access" })).toBeNull();

    const workspace = within(nav()).getByRole("region", { name: "Acme" });
    expect(within(workspace).getByRole("link", { name: "General" })).toBeInTheDocument();
    expect(within(workspace).getByRole("link", { name: "Members" })).toBeInTheDocument();

    const issues = within(nav()).getByRole("region", { name: "Issues" });
    expect(within(issues).getByRole("link", { name: "Workflows & statuses" })).toBeInTheDocument();
    expect(within(issues).getByRole("link", { name: "Labels & properties" })).toBeInTheDocument();

    const integrations = within(nav()).getByRole("region", {
      name: "Integrations & access",
    });
    expect(
      within(integrations)
        .getAllByRole("link")
        .map((link) => link.textContent?.trim()),
    ).toEqual(["Code", "Messaging", "Shared MCP tools", "Developer access"]);
    for (const link of within(integrations).getAllByRole("link")) {
      expect(link.getAttribute("href")).toMatch(/^\/acme\/settings\?tab=/);
    }

    const device = within(nav()).getByRole("region", { name: "This device" });
    expect(within(device).getByRole("link", { name: "Daemon" })).toHaveAttribute(
      "href",
      "/acme/settings?tab=daemon",
    );
  });

  it("orders Personal, Workspace, Enterprise, Integrations and This device with the enterprise model API entry", () => {
    modelApiAccess.current = {
      status: "resolved",
      userId: "user-1",
      tenantId: "t1",
      workspaceId: "ws-1",
      canViewTenant: true,
      canViewWorkspace: true,
      canViewAny: true,
    };
    renderWithI18n(<SettingsPage extraDeviceTabs={deviceTabs} />);
    expect(
      within(nav())
        .getAllByRole("region")
        .map((section) => within(section).getByRole("heading").textContent),
    ).toEqual([
      "Personal",
      "Acme",
      "Issues",
      "Enterprise",
      "Integrations & access",
      "This device",
    ]);
    const enterprise = within(nav()).getByRole("region", { name: "Enterprise" });
    expect(within(enterprise).getByRole("link", { name: "Model API" })).toHaveAttribute(
      "href",
      "/acme/settings?tab=model-api",
    );
  });

  it("hides the enterprise group and falls back to the first tab for a denied model-api deep link", () => {
    navigationState.search = "tab=model-api";
    renderWithI18n(<SettingsPage />);
    expect(within(nav()).queryByRole("region", { name: "Enterprise" })).toBeNull();
    expect(within(nav()).queryByRole("link", { name: "Model API" })).toBeNull();
    expect(screen.getByText("AccountTab")).toBeInTheDocument();
    expect(screen.queryByText("ModelApiTab")).not.toBeInTheDocument();
  });

  it("mounts the pending model API shell for a deep link while access is loading", () => {
    navigationState.search = "tab=model-api";
    modelApiAccess.current = {
      status: "loading",
      userId: "user-1",
      tenantId: "t1",
      workspaceId: "ws-1",
      canViewTenant: false,
      canViewWorkspace: false,
      canViewAny: false,
    };
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("ModelApiTab")).toBeInTheDocument();
  });

  it("keeps guests out of workspace integration entries", () => {
    shell.role = "guest";
    renderWithI18n(<SettingsPage />);
    expect(within(nav()).queryByRole("region", { name: "Acme" })).toBeNull();
    const integrations = within(nav()).getByRole("region", {
      name: "Integrations & access",
    });
    expect(
      within(integrations)
        .getAllByRole("link")
        .map((link) => link.textContent?.trim()),
    ).toEqual(["Developer access"]);
  });

  it("keeps legacy labels and properties links landing in taxonomy", () => {
    navigationState.search = "tab=properties";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("TaxonomyTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Labels & properties" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("keeps retired pages out of navigation", () => {
    renderWithI18n(<SettingsPage />);
    expect(
      within(nav()).queryByRole("link", {
        name: /^(Issue|Chat|GitHub|Labs|Integrations|Repositories|Wakeups)$/,
      }),
    ).not.toBeInTheDocument();
  });

  it("opens old issue bookmarks in preferences", () => {
    navigationState.search = "tab=issue";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("PreferencesTab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Preferences" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("keeps the GitHub App return URL on the Settings Code page", () => {
    navigationState.search = "tab=repositories&github_connected=1";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("CodeTab")).toBeInTheDocument();
    expect(within(nav()).getByRole("link", { name: "Code" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(replace).not.toHaveBeenCalled();
  });

  it("keeps accounts out of settings, sending old links to the Apps page's Accounts", () => {
    shell.appsAvailable = true;
    const first = renderWithI18n(<SettingsPage />);
    expect(within(nav()).queryByRole("link", { name: /Accounts|Connected apps/ })).toBeNull();
    first.unmount();

    navigationState.search = "tab=accounts";
    const second = renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?tab=accounts");
    second.unmount();

    navigationState.search = "tab=connected-accounts";
    renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?tab=accounts");
  });

  it("sends the retired Apps tab and team connect returns to the Apps page", () => {
    shell.appsAvailable = true;
    navigationState.search = "tab=apps";
    const first = renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps");
    first.unmount();

    navigationState.search = "tab=apps&connected=notion&scope=team";
    renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?connected=notion");
  });

  it("sends a personal connect return to the Apps page's Accounts", () => {
    navigationState.search = "tab=apps&connected=notion";
    renderWithI18n(<SettingsPage />);
    expect(replace).toHaveBeenLastCalledWith("/acme/apps?tab=accounts&connected=notion");
  });

  it("marks pages a member can only view", () => {
    shell.role = "member";
    renderWithI18n(<SettingsPage />);
    const general = screen.getByRole("link", { name: /^General/ });
    expect(
      within(general).getByLabelText("Only owners and admins can change this"),
    ).toBeInTheDocument();
    // Labels & properties stays available to every member, so it carries no lock.
    const taxonomy = screen.getByRole("link", { name: "Labels & properties" });
    expect(within(taxonomy).queryByLabelText(/Only owners/)).toBeNull();
  });

  it("navigates from the compact selector and clears the old detail", () => {
    navigationState.search = "tab=profile&section=preferences&keep=1";
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("combobox", { name: "Go to settings page" }),
      { target: { value: "preferences" } },
    );
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=preferences&keep=1");
  });
});

describe("SettingsPage search", () => {
  it("finds settings inside pages and opens the one chosen", () => {
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });

    fireEvent.change(input, { target: { value: "time zone" } });

    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Time zone/ });
    expect(option).toHaveTextContent("Personal › Preferences");

    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=preferences&section=timezone",
    );
  });

  it("opens the highlighted result from the keyboard and clears on Escape", () => {
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });

    fireEvent.change(input, { target: { value: "slack" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=channels&section=slack",
    );

    fireEvent.keyDown(input, { key: "Escape" });
    expect(input).toHaveValue("");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("finds the issue-opening preference by the name of its options", () => {
    renderWithI18n(<SettingsPage />);
    fireEvent.change(screen.getByRole("searchbox", { name: "Search settings" }), {
      target: { value: "side preview" },
    });
    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Opening issues/ });
    expect(within(results).getAllByRole("option")).toHaveLength(1);
    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=preferences&section=issue-opening",
    );
  });

  it("does not offer pages hidden by feature flags", () => {
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search settings" }),
      { target: { value: "plugins" } },
    );
    expect(screen.getByText("No matching settings")).toBeInTheDocument();
  });

  it.each(["Init", "Setup"])("finds the Setup keywords for %s and opens Settings", (query) => {
    renderWithI18n(<SettingsPage />);
    fireEvent.change(screen.getByRole("searchbox", { name: "Search settings" }), {
      target: { value: query },
    });
    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getAllByRole("option")[0]!;
    expect(option).toHaveTextContent("Setup");
    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=code");
  });

  it.each(["初始化", "初始化设置", "Init", "Setup"])(
    "finds the Setup keywords in zh-Hans for %s and opens Settings",
    (query) => {
      renderWithI18n(<SettingsPage />, { locale: "zh-Hans" });
      const input = screen.getByRole("searchbox", { name: "搜索设置" });
      fireEvent.change(input, { target: { value: query } });
      const results = screen.getByRole("listbox", { name: "搜索设置" });
      const option = within(results).getAllByRole("option")[0]!;
      expect(option).toHaveTextContent("初始化");
      fireEvent.click(option);
      expect(push).toHaveBeenCalledWith("/acme/settings?tab=code");
    },
  );

  it("hides the model API search entry when access is denied and finds it for an admitted administrator", () => {
    const first = renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search settings" }),
      { target: { value: "model API" } },
    );
    expect(screen.getByText("No matching settings")).toBeInTheDocument();
    first.unmount();

    modelApiAccess.current = {
      status: "resolved",
      userId: "user-1",
      tenantId: "t1",
      workspaceId: "ws-1",
      canViewTenant: true,
      canViewWorkspace: true,
      canViewAny: true,
    };
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search settings" }),
      { target: { value: "model API" } },
    );
    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Model API/ });
    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=model-api");
  });

  it("keeps opening migrated Setup tabs from Chinese search", () => {
    renderWithI18n(<SettingsPage />, { locale: "zh-Hans" });
    fireEvent.change(screen.getByRole("searchbox", { name: "搜索设置" }), {
      target: { value: "代码托管" },
    });
    const results = screen.getByRole("listbox", { name: "搜索设置" });
    fireEvent.click(within(results).getAllByRole("option")[0]!);
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=code");
  });

  it("hides owner-only and manager-only anchors from plain members", () => {
    shell.role = "member";
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });
    for (const query of ["Delete workspace", "Private projects", "Share links"]) {
      fireEvent.change(input, { target: { value: query } });
      expect(screen.getByText("No matching settings")).toBeInTheDocument();
    }
    fireEvent.change(input, { target: { value: "Pending invitations" } });
    expect(screen.getByRole("option", { name: /Pending invitations/ })).toBeInTheDocument();
  });
});

describe("SettingsPage search for platform-specific preferences", () => {
  // The row only renders on web with the Notification API, so search must
  // follow the same rule or a result opens the page and finds nothing.
  class FakeNotification {
    static permission: NotificationPermission = "default";
  }

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function search(value: string) {
    fireEvent.change(screen.getByRole("searchbox", { name: "Search settings" }), {
      target: { value },
    });
  }

  it("links desktop searches for the new-tab target to its preference", () => {
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    renderWithI18n(<SettingsPage />);
    search("new tab");
    fireEvent.click(screen.getByRole("option", { name: /New tabs open/ }));
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=preferences&section=new-tab");
  });

  it("does not offer the desktop new-tab preference on web", () => {
    renderWithI18n(<SettingsPage />);
    search("new tab");
    expect(screen.queryByRole("option", { name: /New tabs open/ })).toBeNull();
  });

  it("offers it on web when the Notification API exists", () => {
    vi.stubGlobal("Notification", FakeNotification);
    renderWithI18n(<SettingsPage />);
    search("browser");
    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Browser notifications/ });
    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=notifications&section=browser",
    );
  });

  it.each(["browser", "notifi"])("leaves it out on desktop when searching %s", (query) => {
    // Electron exposes Notification too; the desktop shell alone rules it out.
    vi.stubGlobal("Notification", FakeNotification);
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    renderWithI18n(<SettingsPage />);
    search(query);
    expect(
      screen.queryByRole("option", { name: /Browser notifications/ }),
    ).not.toBeInTheDocument();
  });

  it("offers browser setup guidance even when the Notification API is missing", () => {
    vi.stubGlobal("Notification", undefined);
    renderWithI18n(<SettingsPage />);
    search("browser");
    expect(
      screen.queryByRole("option", { name: /Browser notifications/ }),
    ).toBeInTheDocument();
  });

  it("keeps the other notification results on desktop", () => {
    vi.stubGlobal("Notification", FakeNotification);
    vi.stubGlobal("desktopAPI", { pickDirectory: vi.fn() });
    renderWithI18n(<SettingsPage />);
    search("notifi");
    const results = screen.getByRole("listbox", { name: "Search settings" });
    expect(
      within(results).getByRole("option", { name: /Show system notifications/ }),
    ).toBeInTheDocument();
  });
});

describe("SettingsPage under multica_v1", () => {
  it("unmounts the inner ListColumn and its resize handle on wide screens so only the outer sidebar handle exists", () => {
    shell.v1Enabled = true;
    layout.compact = false;
    const { container } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(container.querySelector("[data-slot='list-column']")).toBeNull();
    expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(0);
  });

  it("keeps the narrow-screen navigation select without mounting a resize handle on compact screens", () => {
    shell.v1Enabled = true;
    layout.compact = true;
    const { container } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(screen.getByRole("combobox", { name: "Go to settings page" })).toBeInTheDocument();
    expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(0);
  });

  it("restores the inner ListColumn on wide screens when the user opted into classic layout under multica_v1", () => {
    shell.v1Enabled = true;
    layout.compact = false;
    useV1LayoutOverrideStore.setState({ classicByUserId: { "user-1": true } });
    const { container, unmount } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );
    try {
      expect(container.querySelector("[data-slot='list-column']")).not.toBeNull();
      expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(1);
    } finally {
      unmount();
      useV1LayoutOverrideStore.setState({ classicByUserId: {} });
    }
  });

  it("control: keeps the inner ListColumn and its resize handle on wide screens when multica_v1 is off", () => {
    shell.v1Enabled = false;
    layout.compact = false;
    const { container } = renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(container.querySelector("[data-slot='list-column']")).not.toBeNull();
    expect(container.querySelectorAll("[data-slot='space-panel-resize']")).toHaveLength(1);
  });
});
