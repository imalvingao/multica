import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCollab from "@multica/views/locales/en/collab.json";
import enCommon from "@multica/views/locales/en/common.json";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import { paths } from "@multica/core/paths";
import {
  CollabContractMock,
  createCollabMockFetch,
  defaultMockPrincipal,
  MOCK_EVENT_ITERATION_CREATE,
  MOCK_EVENT_RELEASE_CREATE,
  MOCK_PROJECT_A,
  MOCK_TENANT_A,
  MOCK_WORKSPACE_A,
} from "@multica/core/collab/mock";
import {
  CollabPermissionProvider,
  type CollabPermissionSnapshot,
} from "@multica/views/collab";

interface RouteMockState {
  searchParams: URLSearchParams;
  workspace: { id: string; tenant_id: string } | null;
  tenantId: string | null;
  user: { id: string } | null;
}

const routeMock = vi.hoisted<RouteMockState>(() => ({
  searchParams: new URLSearchParams(),
  workspace: {
    id: "11111111-1111-4111-8111-111111111111",
    tenant_id: "22222222-2222-4222-8222-222222222222",
  },
  tenantId: "22222222-2222-4222-8222-222222222222",
  user: { id: "dddddddd-dddd-4ddd-8ddd-dddddddddddd" },
}));

vi.mock("next/navigation", () => ({
  useSearchParams: () => routeMock.searchParams,
}));

vi.mock("@multica/core/paths", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/paths")>(
    "@multica/core/paths",
  );
  return { ...actual, useCurrentWorkspace: () => routeMock.workspace };
});

vi.mock("@multica/core/tenant/store", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/tenant/store")>(
    "@multica/core/tenant/store",
  );
  return { ...actual, useCurrentTenantId: () => routeMock.tenantId };
});

vi.mock("@multica/core/auth", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/auth")>(
    "@multica/core/auth",
  );
  const useAuthStore = Object.assign(
    (selector: (state: RouteMockState) => unknown) => selector(routeMock),
    { getState: () => routeMock },
  );
  return { ...actual, useAuthStore };
});

import CollabSyncRoutePage from "./page";

interface CapturedCall {
  method: string;
  path: string;
  ifMatch?: string;
  body?: string;
}

const RESOURCES = { en: { collab: enCollab, common: enCommon } };

function installMock(mock: CollabContractMock): CapturedCall[] {
  const baseFetch = createCollabMockFetch(mock);
  const calls: CapturedCall[] = [];
  vi.stubGlobal(
    "fetch",
    (async (input: RequestInfo | URL, init?: RequestInit) => {
      const rawUrl =
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const url = new URL(rawUrl, "https://api.example.test");
      const headers = new Headers(init?.headers);
      calls.push({
        method: (init?.method ?? "GET").toUpperCase(),
        path: `${url.pathname}${url.search}`,
        ifMatch: headers.get("If-Match") ?? undefined,
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return baseFetch(input, init);
    }) as typeof fetch,
  );
  setApiInstance(new ApiClient("https://api.example.test"));
  return calls;
}

function routeTree(queryClient: QueryClient, snapshot?: CollabPermissionSnapshot): ReactNode {
  return (
    <I18nProvider locale="en" resources={RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <CollabPermissionProvider value={snapshot ?? {}}>
          <CollabSyncRoutePage />
        </CollabPermissionProvider>
      </QueryClientProvider>
    </I18nProvider>
  );
}

function renderRoute(snapshot?: CollabPermissionSnapshot) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return {
    queryClient,
    ...render(routeTree(queryClient, snapshot)),
  };
}

beforeEach(() => {
  routeMock.searchParams = new URLSearchParams();
  routeMock.workspace = { id: MOCK_WORKSPACE_A, tenant_id: MOCK_TENANT_A };
  routeMock.tenantId = MOCK_TENANT_A;
  routeMock.user = { id: defaultMockPrincipal().id };
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("collab sync real route: scope, permission wiring and isolation", () => {
  it("builds the project-scoped sync address and only forwards valid project context", async () => {
    const link = paths.workspace("acme").collabSync(MOCK_PROJECT_A);
    const url = new URL(link, "https://app.example.test");
    expect(url.pathname).toBe("/acme/collab/sync");
    expect(url.searchParams.get("project_id")).toBe(MOCK_PROJECT_A);

    routeMock.searchParams = new URLSearchParams(url.search);
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderRoute();

    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const get = calls.find((call) => call.method === "GET");
    expect(get?.path).toContain("scope_kind=project");
    expect(get?.path).toContain(`project_id=${MOCK_PROJECT_A}`);

    cleanup();
    routeMock.searchParams = new URLSearchParams({ project_id: "not-a-uuid" });
    const callsWithoutProject = installMock(new CollabContractMock());
    renderRoute({ permissions: { readSync: true, retrySync: true }, version: "v1" });
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const workspaceGet = callsWithoutProject.find((call) => call.method === "GET");
    expect(workspaceGet?.path).toContain("scope_kind=workspace");
    expect(workspaceGet?.path).not.toContain("project_id=");
  });

  it("keeps writes disabled while effective permissions are unresolved", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderRoute();

    const row = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const retry = within(row).getByRole("button", { name: "Retry" });
    expect(retry).toBeDisabled();
    fireEvent.click(retry);
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(
      screen.getByText(
        "Retrying sync events requires the sync.retry permission, so retry is disabled.",
      ),
    ).toBeInTheDocument();
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    expect(mock.retryHistory).toHaveLength(0);
  });

  it("handles 403 refresh, revoked permissions, restored permissions and context switching through the route", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), canRetrySync: false },
    });
    const calls = installMock(mock);
    const refresh = vi.fn();
    const { queryClient, rerender } = renderRoute({
      permissions: { readSync: true, retrySync: true },
      version: "v1",
      refresh,
    });

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const retryButton = within(failedRow).getByRole("button", { name: "Retry" });
    expect(retryButton).not.toBeDisabled();
    fireEvent.click(retryButton);
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Route denied retry" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "You do not have permission for this operation.",
      );
    });
    expect(refresh).toHaveBeenCalledTimes(1);

    // Host refreshes after the 403 and reports revoked permissions with a new version.
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: false },
        version: "v2",
        refresh,
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(
      within(
        await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`),
      ).getByRole("button", { name: "Retry" }),
    ).toBeDisabled();
    expect(
      screen.getByText(
        "Retrying sync events requires the sync.retry permission, so retry is disabled.",
      ),
    ).toBeInTheDocument();
    const deniedPosts = calls.filter(
      (call) =>
        call.method === "POST" &&
        call.path === `/api/collab/v1/sync/${MOCK_EVENT_ITERATION_CREATE}/retry`,
    );
    expect(deniedPosts).toHaveLength(1);

    // Permissions are restored (server now allows the retry) and the same route context can submit again.
    mock.principal.canRetrySync = true;
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: true },
        version: "v3",
        refresh,
      }),
    );
    const restoredRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const restoredRetry = within(restoredRow).getByRole("button", { name: "Retry" });
    expect(restoredRetry).not.toBeDisabled();
    fireEvent.click(restoredRetry);
    const restoredDialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(restoredDialog).getByLabelText("Reason"), {
      target: { value: "Route restored retry" },
    });
    fireEvent.click(within(restoredDialog).getByRole("button", { name: "Retry" }));
    await within(restoredDialog).findByTestId("sync-retry-result");
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]).toMatchObject({
      event_id: MOCK_EVENT_ITERATION_CREATE,
      reason: "Route restored retry",
      attempt: 4,
    });
    fireEvent.click(within(restoredDialog).getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });

    // Switching user/tenant/workspace/project isolates state and cache keys.
    routeMock.searchParams = new URLSearchParams({ project_id: MOCK_PROJECT_A });
    routeMock.user = { id: "u-other" };
    routeMock.tenantId = "33333333-3333-4333-8333-333333333333";
    routeMock.workspace = {
      id: "44444444-4444-4444-8444-444444444444",
      tenant_id: routeMock.tenantId,
    };
    rerender(
      routeTree(queryClient, {
        permissions: { readSync: true, retrySync: true },
        version: "v3",
        refresh,
      }),
    );
    await waitFor(() => {
      expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    });
    await waitFor(() => {
      expect(
        calls.some(
          (call) =>
            call.method === "GET" &&
            call.path.includes("tenant_id=33333333-3333-4333-8333-333333333333"),
        ),
      ).toBe(true);
    });
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();
  });

  it("preserves the failed-filter retry snapshot through the real route", async () => {
    const user = userEvent.setup();
    const mock = new CollabContractMock();
    installMock(mock);
    renderRoute({
      permissions: { readSync: true, retrySync: true },
      version: "v1",
    });

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    await waitFor(() => {
      expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();
    });

    fireEvent.click(
      within(screen.getByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).getByRole("button", {
        name: "Retry",
      }),
    );
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Route failed filter retry" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");
    await waitFor(() => {
      expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    });
    expect(within(dialog).getByTestId("sync-retry-result")).toBeInTheDocument();
    expect(within(await screen.findByTestId("sync-detail")).getByTestId("sync-detail-retry-result")).toBeInTheDocument();
  });
});
