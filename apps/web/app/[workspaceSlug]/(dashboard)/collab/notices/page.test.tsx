import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import {
  CollabNoticesContractMock,
  createNoticesMockFetch,
  MOCK_NOTICE_IDS,
  MOCK_NOTICE_PRINCIPAL_ID,
  MOCK_NOTICE_TENANT_A,
  MOCK_NOTICE_WORKSPACE_A,
} from "@multica/core/collab/notices-mock";
import { NavigationProvider } from "@multica/views/navigation";
import enCollab from "@multica/views/locales/en/collab.json";

const routeState = vi.hoisted(() => ({
  workspace: {
    id: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    slug: "acme",
    tenant_id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  } as { id: string; slug: string; tenant_id: string } | null,
  tenantId: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" as string | null,
  user: { id: "dddddddd-dddd-4ddd-8ddd-dddddddddddd" } as { id: string } | null,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => routeState.workspace,
}));

vi.mock("@multica/core/tenant/store", () => ({
  useCurrentTenantId: () => routeState.tenantId,
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } | null }) => unknown) =>
    selector({ user: routeState.user }),
}));

import CollabNoticesRoutePage from "./page";

interface RecordedCall {
  method: string;
  path: string;
}

function installFetch(
  mock: CollabNoticesContractMock,
  onMembers: () => Promise<Response>,
): RecordedCall[] {
  const baseFetch = createNoticesMockFetch(mock);
  const calls: RecordedCall[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl, "https://api.example.test");
    const method = (init?.method ?? "GET").toUpperCase();
    calls.push({ method, path: `${url.pathname}${url.search}` });
    if (url.pathname.endsWith("/members")) {
      return onMembers();
    }
    return baseFetch(input, init);
  }) as typeof fetch;
  vi.stubGlobal("fetch", fetchImpl);
  setApiInstance(new ApiClient("https://api.example.test"));
  return calls;
}

function renderRoute() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const adapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/collab/notices",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path: string) => path,
  };
  const tree = (
    <I18nProvider locale="en" resources={{ en: { collab: enCollab } }}>
      <NavigationProvider value={adapter}>
        <QueryClientProvider client={queryClient}>
          <CollabNoticesRoutePage />
        </QueryClientProvider>
      </NavigationProvider>
    </I18nProvider>
  );
  const result = render(tree);
  return { queryClient, adapter, ...result };
}

beforeEach(() => {
  routeState.workspace = {
    id: MOCK_NOTICE_WORKSPACE_A,
    slug: "acme",
    tenant_id: MOCK_NOTICE_TENANT_A,
  };
  routeState.tenantId = MOCK_NOTICE_TENANT_A;
  routeState.user = { id: MOCK_NOTICE_PRINCIPAL_ID };
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("collab notices web route permission refresh wiring", () => {
  it("disables on a 403, refreshes real workspace membership, then recovers after the version bump", async () => {
    const mock = new CollabNoticesContractMock();
    mock.principal.canReadNotices = false;
    let releaseMembers!: () => void;
    const membersGate = new Promise<void>((resolve) => {
      releaseMembers = resolve;
    });
    let memberCalls = 0;
    const calls = installFetch(mock, async () => {
      memberCalls += 1;
      await membersGate;
      return new Response(JSON.stringify([]), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    renderRoute();

    expect(await screen.findByText("Notices are not available")).toBeInTheDocument();
    expect(screen.queryByTestId("notices-unread-total")).not.toBeInTheDocument();
    expect(screen.queryByTestId("notices-todo")).not.toBeInTheDocument();
    await waitFor(() => {
      expect(memberCalls).toBe(1);
    });
    expect(
      calls.some(
        (call) =>
          call.method === "GET" &&
          call.path === `/api/workspaces/${MOCK_NOTICE_WORKSPACE_A}/members`,
      ),
    ).toBe(true);

    mock.principal.canReadNotices = true;
    releaseMembers();

    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    expect(screen.getByTestId("notices-todo")).toBeInTheDocument();
    expect(memberCalls).toBe(1);
  });

  it("does not bump the new page when a refresh from the previous user context finishes late", async () => {
    const mock = new CollabNoticesContractMock();
    mock.principal.canReadNotices = false;
    let releaseMembers!: () => void;
    const membersGate = new Promise<void>((resolve) => {
      releaseMembers = resolve;
    });
    let memberCalls = 0;
    installFetch(mock, async () => {
      memberCalls += 1;
      await membersGate;
      return new Response(JSON.stringify([]), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const view = renderRoute();
    expect(await screen.findByText("Notices are not available")).toBeInTheDocument();
    await waitFor(() => {
      expect(memberCalls).toBe(1);
    });

    routeState.user = { id: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee" };
    mock.principal.canReadNotices = true;
    view.rerender(
      <I18nProvider locale="en" resources={{ en: { collab: enCollab } }}>
        <NavigationProvider value={view.adapter}>
          <QueryClientProvider client={view.queryClient}>
            <CollabNoticesRoutePage />
          </QueryClientProvider>
        </NavigationProvider>
      </I18nProvider>,
    );

    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");

    const realSetTimeout = globalThis.setTimeout;
    releaseMembers();
    await waitFor(() => {
      expect(view.queryClient.getQueryData(["workspaces", MOCK_NOTICE_WORKSPACE_A, "members"])).toBeDefined();
    });
    await act(async () => {
      await new Promise<void>((resolve) => realSetTimeout(resolve, 25));
    });

    const newUserKeys = view.queryClient
      .getQueryCache()
      .findAll({ queryKey: ["collab", "notices"] })
      .map((query) => query.queryKey)
      .filter((key) => key[2] === routeState.user?.id);
    expect(newUserKeys.length).toBeGreaterThan(0);
    expect(newUserKeys.every((key) => key[6] === "0")).toBe(true);
    expect(screen.getByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
  });
});
