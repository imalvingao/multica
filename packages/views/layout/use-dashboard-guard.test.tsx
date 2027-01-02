import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDashboardGuard } from "./use-dashboard-guard";

const state = vi.hoisted(() => ({
  pathname: "/acme/init",
  replace: vi.fn(),
  guest: false,
  workspace: { id: "ws-1", name: "Acme", slug: "acme" } as
    | { id: string; name: string; slug: string }
    | null,
  workspaces: [{ id: "ws-1", name: "Acme", slug: "acme" }],
  workspaceListReady: true,
  hasOnboarded: true,
  user: { id: "u-1" } as { id: string } | null,
  isLoading: false,
  onPathChange: vi.fn(),
  pruneIssues: vi.fn(),
  pruneVisits: vi.fn(),
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: state.pathname,
    replace: state.replace,
  }),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: typeof state.user; isLoading: boolean }) => unknown) =>
    selector({ user: state.user, isLoading: state.isLoading }),
}));
vi.mock("@multica/core/workspace", () => ({
  useWorkspaceList: () => ({
    workspaces: state.workspaces,
    ready: state.workspaceListReady,
  }),
}));
vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => state.guest,
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => state.workspace,
    useHasOnboarded: () => state.hasOnboarded,
  };
});
vi.mock("@multica/core/navigation", () => ({
  useNavigationStore: {
    getState: () => ({ onPathChange: state.onPathChange }),
  },
}));
vi.mock("@multica/core/issues/stores", () => ({
  useRecentIssuesStore: {
    getState: () => ({ pruneWorkspaces: state.pruneIssues }),
  },
}));
vi.mock("@multica/core/command-bar", () => ({
  useRecentVisitsStore: {
    getState: () => ({ pruneWorkspaces: state.pruneVisits }),
  },
}));

beforeEach(() => {
  state.pathname = "/acme/init";
  state.replace.mockReset();
  state.guest = true;
  state.workspace = { id: "ws-1", name: "Acme", slug: "acme" };
  state.workspaceListReady = true;
  state.hasOnboarded = true;
  state.user = { id: "u-1" };
  state.isLoading = false;
  state.onPathChange.mockReset();
  state.pruneIssues.mockReset();
  state.pruneVisits.mockReset();
});

describe("useDashboardGuard guest sections", () => {
  it("lets a guest open the legacy init link so it can redirect into settings", () => {
    const { result } = renderHook(() => useDashboardGuard());

    expect(result.current.guestBlocked).toBe(false);
    expect(state.replace).not.toHaveBeenCalled();
  });

  it("keeps guest-visible existing sections reachable", () => {
    for (const section of ["inbox", "my-issues", "issues", "projects", "settings"]) {
      state.pathname = `/acme/${section}`;
      const { result, unmount } = renderHook(() => useDashboardGuard());
      expect(result.current.guestBlocked).toBe(false);
      expect(state.replace).not.toHaveBeenCalled();
      unmount();
    }
  });

  it("still blocks a guest from workspace administration and agent sections", async () => {
    for (const section of ["agents", "autopilots", "runtimes", "docs", "notices"]) {
      state.pathname = `/acme/${section}`;
      const { result, unmount } = renderHook(() => useDashboardGuard());
      expect(result.current.guestBlocked).toBe(true);
      await waitFor(() => expect(state.replace).toHaveBeenCalledWith("/acme/inbox"));
      state.replace.mockReset();
      unmount();
    }
  });

  it("does not block members from the Setup page", () => {
    state.guest = false;
    const { result } = renderHook(() => useDashboardGuard());
    expect(result.current.guestBlocked).toBe(false);
    expect(state.replace).not.toHaveBeenCalled();
  });
});
