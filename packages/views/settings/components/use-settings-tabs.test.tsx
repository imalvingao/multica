import type { ReactNode } from "react";
import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { getTestResources } from "../../test/i18n";

const state = vi.hoisted(() => ({
  modelApi: {
    status: "resolved" as "resolved" | "loading",
    userId: "u1",
    tenantId: "t1",
    workspaceId: "ws1",
    canViewTenant: false,
    canViewWorkspace: false,
    canViewAny: false,
  },
  desktop: false,
  voice: false,
  plugins: false,
}));

vi.mock("./model-api-access", () => ({
  useModelApiAccess: () => state.modelApi,
}));
vi.mock("../../platform/local-directory", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../platform/local-directory")>()),
  isDesktopShell: () => state.desktop,
}));
vi.mock("../../platform/local-voice", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../platform/local-voice")>()),
  localVoiceAPI: () => (state.voice ? ({} as never) : undefined),
}));
vi.mock("@multica/core/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/config")>()),
  useFeatureEnabled: (flag: string) => flag === "plugins_v1" && state.plugins,
  useConfigStore: <T,>(selector: (s: { vcsIntegrationAvailable: boolean }) => T) =>
    selector({ vcsIntegrationAvailable: false }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "ws1", name: "Acme", feature_flags: {} }),
}));

import { useVisibleSettingsTabs } from "./use-settings-tabs";

const resources = getTestResources("en");
function wrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={resources}>
      {children}
    </I18nProvider>
  );
}

function renderTabs(isGuest = false) {
  return renderHook(() => useVisibleSettingsTabs({ isGuest }), { wrapper });
}

beforeEach(() => {
  state.modelApi = {
    status: "resolved",
    userId: "u1",
    tenantId: "t1",
    workspaceId: "ws1",
    canViewTenant: false,
    canViewWorkspace: false,
    canViewAny: false,
  };
  state.desktop = false;
  state.voice = false;
  state.plugins = false;
});

describe("useVisibleSettingsTabs group order", () => {
  it("keeps Personal -> Workspace -> Enterprise -> Integrations -> This device on desktop", () => {
    state.desktop = true;
    state.voice = true;
    state.plugins = true;
    state.modelApi = { ...state.modelApi, canViewAny: true };

    const { result } = renderTabs();
    const { groups, tabs } = result.current;

    expect(groups.map((group) => group.key)).toEqual([
      "personal",
      "workspace",
      "enterprise",
      "integrations",
      "device",
    ]);
    expect(groups.map((group) => group.label)).toEqual([
      "Personal",
      "Acme",
      "Enterprise",
      "Integrations & access",
      "This device",
    ]);
    expect(
      groups.find((group) => group.key === "enterprise")?.subgroups[0]?.entries.map((e) => e.value),
    ).toEqual(["model-api"]);
    expect(
      groups.find((group) => group.key === "integrations")?.subgroups[0]?.entries.map((e) => e.value),
    ).toEqual(["code", "channels", "mcp", "plugins", "access"]);
    expect(
      groups.find((group) => group.key === "device")?.subgroups[0]?.entries.map((e) => e.value),
    ).toEqual(["daemon", "voice-input", "storage", "updates"]);
    expect(tabs.map((tab) => tab.value)).toEqual([
      "profile",
      "preferences",
      "appearance",
      "notifications",
      "shortcuts",
      "workspace",
      "members",
      "workflows",
      "taxonomy",
      "quick-actions",
      "model-api",
      "code",
      "channels",
      "mcp",
      "plugins",
      "access",
      "daemon",
      "voice-input",
      "storage",
      "updates",
    ]);
  });

  it("omits Enterprise and This device when they have no visible entries on web", () => {
    const { result } = renderTabs();
    expect(result.current.groups.map((group) => group.key)).toEqual([
      "personal",
      "workspace",
      "integrations",
    ]);
    expect(
      result.current.groups.find((group) => group.key === "integrations")?.subgroups[0]?.entries
        .map((entry) => entry.value),
    ).toEqual(["code", "channels", "mcp", "access"]);
  });

  it("keeps only Personal and Developer access for guests", () => {
    const { result } = renderTabs(true);
    expect(result.current.groups.map((group) => group.key)).toEqual([
      "personal",
      "integrations",
    ]);
    expect(
      result.current.groups.find((group) => group.key === "integrations")?.subgroups[0]?.entries
        .map((entry) => entry.value),
    ).toEqual(["access"]);
    expect(result.current.tabByValue.has("code")).toBe(false);
    expect(result.current.tabByValue.has("model-api")).toBe(false);
  });

  it("hides Enterprise while model API access is undecided but keeps its metadata for pending deep links", () => {
    state.desktop = true;
    state.modelApi = { ...state.modelApi, status: "loading" };
    const { result } = renderTabs();
    expect(result.current.groups.map((group) => group.key)).not.toContain("enterprise");
    expect(result.current.modelApiTab.value).toBe("model-api");
  });

  it("labels every group's tabs with the group scope for search results", () => {
    state.desktop = true;
    state.modelApi = { ...state.modelApi, canViewAny: true };
    const { result } = renderTabs();
    expect(result.current.tabByValue.get("model-api")?.scopeLabel).toBe("Enterprise");
    expect(result.current.tabByValue.get("code")?.scopeLabel).toBe("Integrations & access");
    expect(result.current.tabByValue.get("access")?.scopeLabel).toBe("Integrations & access");
    expect(result.current.tabByValue.get("daemon")?.scopeLabel).toBe("This device");
    expect(result.current.tabByValue.get("workspace")?.scopeLabel).toBe("Acme");
    expect(result.current.tabByValue.get("workspace")?.scopeNavLabel).toBe("Workspace");
  });
});
