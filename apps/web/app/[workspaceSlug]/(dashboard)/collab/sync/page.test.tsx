import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCollab from "@multica/views/locales/en/collab_t06.json";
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
} from "@multica/core/collab/t06/mock";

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

const RESOURCES = { en: { collab_t06: enCollab, common: enCommon } };

function rowFor(eventId: string): HTMLElement {
  return screen.getByTestId(`sync-row-${eventId}`);
}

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

function routeTree(queryClient: QueryClient): ReactNode {
  return (
    <I18nProvider locale="en" resources={RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <CollabSyncRoutePage />
      </QueryClientProvider>
    </I18nProvider>
  );
}

function renderRoute() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return {
    queryClient,
    ...render(routeTree(queryClient)),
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
    renderRoute();
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const workspaceGet = callsWithoutProject.find((call) => call.method === "GET");
    expect(workspaceGet?.path).toContain("scope_kind=workspace");
    expect(workspaceGet?.path).not.toContain("project_id=");
  });

  it("selects and expands the sync record named by the event query parameter", async () => {
    routeMock.searchParams = new URLSearchParams({ event: MOCK_EVENT_RELEASE_CREATE });
    const mock = new CollabContractMock();
    installMock(mock);
    renderRoute();

    const selectedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`);
    expect(selectedRow).toHaveAttribute("data-state", "selected");
    const detail = await screen.findByTestId("sync-detail");
    expect(within(detail).getByText(MOCK_EVENT_RELEASE_CREATE)).toBeInTheDocument();
    expect(within(detail).queryByTestId("sync-detail-retry-result")).toBeNull();
  });

  it("disables writes when GET /sync permissions metadata denies sync.retry", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), canRetrySync: false },
    });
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

  it("treats legacy list responses without permissions metadata as a read denial", async () => {
    const mock = new CollabContractMock();
    const baseFetch = createCollabMockFetch(mock);
    const calls: CapturedCall[] = [];
    vi.stubGlobal(
      "fetch",
      (async (input: RequestInfo | URL, init?: RequestInit) => {
        const rawUrl =
          typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
        const url = new URL(rawUrl, "https://api.example.test");
        calls.push({
          method: (init?.method ?? "GET").toUpperCase(),
          path: `${url.pathname}${url.search}`,
        });
        const response = await baseFetch(input, init);
        if ((init?.method ?? "GET").toUpperCase() === "GET") {
          const body = (await response.json()) as Record<string, unknown>;
          delete body.permissions;
          return new Response(JSON.stringify(body), {
            status: response.status,
            headers: { "Content-Type": "application/json" },
          });
        }
        return response;
      }) as typeof fetch,
    );
    setApiInstance(new ApiClient("https://api.example.test"));
    renderRoute();

    expect(await screen.findByText("Sync records are not available")).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    expect(mock.retryHistory).toHaveLength(0);
  });

  it("hides route records when sync.read is revoked, ignores cached filter rows and restores access", async () => {
    const user = userEvent.setup();
    const mock = new CollabContractMock();
    const baseFetch = createCollabMockFetch(mock);
    const calls: CapturedCall[] = [];
    vi.stubGlobal(
      "fetch",
      (async (input: RequestInfo | URL, init?: RequestInit) => {
        const rawUrl =
          typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
        const url = new URL(rawUrl, "https://api.example.test");
        calls.push({
          method: (init?.method ?? "GET").toUpperCase(),
          path: `${url.pathname}${url.search}`,
        });
        return baseFetch(input, init);
      }) as typeof fetch,
    );
    setApiInstance(new ApiClient("https://api.example.test"));
    renderRoute();

    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    // Cache the Failed filter while read access is granted.
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    await waitFor(() => {
      expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();
    });
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "All" }));
    const row = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(row).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");

    mock.principal.canReadSync = false;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(
        screen.getByText("You do not have permission for this operation."),
      ).toBeInTheDocument();
    });
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();

    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    await waitFor(() => {
      expect(
        screen.getByText("You do not have permission for this operation."),
      ).toBeInTheDocument();
    });

    mock.principal.canReadSync = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(
      calls.filter((call) => call.method === "POST").length,
    ).toBe(0);
    // Multi-step filter + refresh + permission-revocation flow. It runs in
    // ~350ms alone, but jsdom/user-event CPU contention during the parallel
    // turbo test run stretched it past Vitest's 5s default in CI. Keep the
    // same assertions with explicit headroom.
  }, 15_000);

  it("handles 403 refresh, revoked permissions, restored permissions and context switching through the route", async () => {
    const mock = new CollabContractMock();
    let denyNextPost = true;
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
        if ((init?.method ?? "GET").toUpperCase() === "POST" && denyNextPost) {
          denyNextPost = false;
          mock.principal.canRetrySync = false;
        }
        return baseFetch(input, init);
      }) as typeof fetch,
    );
    setApiInstance(new ApiClient("https://api.example.test"));
    const { queryClient, rerender } = renderRoute();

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

    // The 403 advances the permission version and re-requests GET /sync; the
    // fresh metadata revokes write access on the dialog and the row.
    await waitFor(() => {
      expect(
        calls.filter(
          (call) => call.method === "GET" && call.path.startsWith("/api/collab/v1/sync"),
        ).length,
      ).toBeGreaterThanOrEqual(2);
    });
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: "Retry" })).toBeDisabled();
    });
    expect(
      screen.getAllByText(
        "Retrying sync events requires the sync.retry permission, so retry is disabled.",
      ).length,
    ).toBeGreaterThan(0);
    const deniedPosts = calls.filter(
      (call) =>
        call.method === "POST" &&
        call.path === `/api/collab/v1/sync/${MOCK_EVENT_ITERATION_CREATE}/retry`,
    );
    expect(deniedPosts).toHaveLength(1);

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(
      within(
        await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`),
      ).getByRole("button", { name: "Retry" }),
    ).toBeDisabled();

    // Permissions are restored on the server; a refresh re-enables retry.
    mock.principal.canRetrySync = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(
        within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
      ).not.toBeDisabled();
    });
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
    rerender(routeTree(queryClient));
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
    // Same jsdom/user-event contention headroom as the test above: this flow
    // exercises the retry dialog, permission refresh and context switching.
  }, 15_000);

  it("preserves the failed-filter retry snapshot through the real route", async () => {
    const user = userEvent.setup();
    const mock = new CollabContractMock();
    installMock(mock);
    renderRoute();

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
