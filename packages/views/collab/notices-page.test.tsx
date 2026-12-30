import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient } from "@multica/core/api/client";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { setApiInstance } from "@multica/core/api";
import {
  CollabNoticesContractMock,
  createNoticesMockFetch,
  MOCK_NOTICE_IDS,
  MOCK_NOTICE_PRINCIPAL_ID,
  MOCK_NOTICE_TENANT_A,
  MOCK_NOTICE_WORKSPACE_A,
  noticeMockFixture,
} from "@multica/core/collab/notices-mock";
import { resolveNoticeLink } from "@multica/core/collab/notices-schema";
import { renderWithI18n } from "../test/i18n";
import {
  CollabNoticeBadge,
  CollabNoticesPage,
  type CollabNoticesPageProps,
} from "./notices-index";
import { NavigationProvider } from "../navigation";
import type { NavigationAdapter } from "../navigation/types";

interface CapturedCall {
  method: string;
  path: string;
  idempotencyKey?: string;
  ifMatch?: string;
  body?: string;
}

type FetchWrapper = (
  base: typeof fetch,
  input: RequestInfo | URL,
  init?: RequestInit,
) => Promise<Response>;

const DEFAULT_PROPS: CollabNoticesPageProps = {
  workspaceId: MOCK_NOTICE_WORKSPACE_A,
  tenantId: MOCK_NOTICE_TENANT_A,
  workspaceSlug: "acme",
  userId: MOCK_NOTICE_PRINCIPAL_ID,
};

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/collab/notices",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
    ...overrides,
  };
}

function installMock(mock: CollabNoticesContractMock, wrap?: FetchWrapper) {
  const baseFetch = createNoticesMockFetch(mock);
  const calls: CapturedCall[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const url = new URL(rawUrl, "https://api.example.test");
    const headers = new Headers(init?.headers);
    calls.push({
      method: (init?.method ?? "GET").toUpperCase(),
      path: `${url.pathname}${url.search}`,
      idempotencyKey: headers.get("Idempotency-Key") ?? undefined,
      ifMatch: headers.get("If-Match") ?? undefined,
      body: typeof init?.body === "string" ? init.body : undefined,
    });
    return wrap ? wrap(baseFetch, input, init) : baseFetch(input, init);
  }) as typeof fetch;
  vi.stubGlobal("fetch", fetchImpl);
  setApiInstance(new ApiClient("https://api.example.test"));
  return calls;
}

function renderPage(
  props: Partial<CollabNoticesPageProps> = {},
  options: { mock?: CollabNoticesContractMock; wrap?: FetchWrapper; locale?: "en" | "zh-Hans" } = {},
) {
  const mock = options.mock ?? new CollabNoticesContractMock();
  const calls = installMock(mock, options.wrap);
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const adapter = makeAdapter();
  const utils = renderWithI18n(
    <NavigationProvider value={adapter}>
      <QueryClientProvider client={queryClient}>
        <CollabNoticesPage {...DEFAULT_PROPS} {...props} />
      </QueryClientProvider>
    </NavigationProvider>,
    options.locale ? { locale: options.locale } : {},
  );
  return { queryClient, adapter, mock, calls, ...utils };
}

function rowFor(noticeId: string): HTMLElement {
  return screen.getByTestId(`notice-row-${noticeId}`);
}

beforeEach(() => {
  setApiInstance(new ApiClient("https://api.example.test"));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("T-14-C01@14b-M: notice inbox list, unread badge and to-do entry", () => {
  it("lists every contract notice kind for the caller only and shows unread totals", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({}, { mock });

    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    const rows = screen.getAllByTestId(/^notice-row-/);
    expect(rows).toHaveLength(11);
    expect(screen.queryByTestId(`notice-row-${MOCK_NOTICE_IDS.other_recipient}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId(`notice-row-${MOCK_NOTICE_IDS.tenant_b}`)).not.toBeInTheDocument();

    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    expect(screen.getByTestId("notices-todo")).toHaveTextContent("To-do entry");

    for (const kind of [
      "review_pending",
      "baseline_pending",
      "handover_pending",
      "gate_pending",
      "acceptance_pending",
      "returned",
      "status_changed",
      "sync_failed",
      "agent_blocked",
      "agent_failed",
      "role_unmapped",
    ] as const) {
      const tile = screen.getByTestId(`todo-entry-${kind}`);
      expect(tile).toBeInTheDocument();
      expect(tile).toHaveTextContent(
        kind === "acceptance_pending" ? "0" : "1",
      );
    }

    const readRow = rowFor(MOCK_NOTICE_IDS.acceptance_pending);
    expect(within(readRow).getByTestId("notice-state-read")).toHaveTextContent("Read");
    const unreadRow = rowFor(MOCK_NOTICE_IDS.review_pending);
    expect(within(unreadRow).getByTestId("notice-state-unread")).toHaveTextContent("Unread");
    expect(within(unreadRow).getByText("Pending review · Requirement")).toBeInTheDocument();
    expect(within(unreadRow).getByTestId(`notice-meta-${MOCK_NOTICE_IDS.review_pending}`)).toHaveTextContent(
      "44444444-444…",
    );
    expect(within(unreadRow).getByTestId(`notice-meta-${MOCK_NOTICE_IDS.review_pending}`)).toHaveAttribute(
      "title",
      "44444444-4444-4444-8444-444444444401",
    );
  });

  it("filters by read state and kind, and the to-do entry jumps to unread notices of that kind", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({}, { mock });
    await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);

    fireEvent.click(screen.getByTestId("notice-filter-unread"));
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(10);
    });
    expect(screen.queryByTestId(`notice-row-${MOCK_NOTICE_IDS.acceptance_pending}`)).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId("notice-filter-read"));
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(1);
    });
    expect(rowFor(MOCK_NOTICE_IDS.acceptance_pending)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("todo-entry-review_pending"));
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(1);
    });
    expect(rowFor(MOCK_NOTICE_IDS.review_pending)).toBeInTheDocument();
    expect(screen.getByTestId("todo-entry-review_pending")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("notice-filter-unread")).toHaveAttribute("aria-pressed", "true");

    // Selecting a kind from the type filter keeps the explicit filters.
    fireEvent.click(screen.getByTestId("notice-filter-all"));
    fireEvent.change(screen.getByTestId("notice-type-filter"), {
      target: { value: "sync_failed" },
    });
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(1);
    });
    expect(rowFor(MOCK_NOTICE_IDS.sync_failed)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("todo-entry-all"));
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(11);
    });
  });

  it("paginates with next_cursor and loads the next page", async () => {
    const mock = new CollabNoticesContractMock();
    const { calls } = renderPage({ pageSize: 2 }, { mock });

    await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(2);
    expect(rowFor(MOCK_NOTICE_IDS.baseline_pending)).toBeInTheDocument();

    const loadMore = screen.getByTestId("notices-load-more");
    fireEvent.click(loadMore);
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(4);
    });
    expect(rowFor(MOCK_NOTICE_IDS.handover_pending)).toBeInTheDocument();
    expect(rowFor(MOCK_NOTICE_IDS.gate_pending)).toBeInTheDocument();

    expect(calls.some((call) => call.path.includes("limit=2") && call.path.includes("cursor="))).toBe(true);
  });

  it("keeps repeated event deliveries idempotent in the inbox", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({}, { mock });
    await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(11);

    const duplicate = mock.deliver({ ...noticeMockFixture()[0]! });
    expect(duplicate.outcome).toBe("duplicate");
    expect(mock.notices).toHaveLength(13);
    expect(mock.audit.some((entry) => entry.reason_code === "DUPLICATE_EVENT")).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(screen.getAllByTestId(/^notice-row-/)).toHaveLength(11);
    });
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
  });

  it("keeps the compact navigation trigger in the page header", async () => {
    const mock = new CollabNoticesContractMock();
    installMock(mock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    renderWithI18n(
      <SidebarProvider>
        <NavigationProvider value={makeAdapter({ pathname: "/acme/notices" })}>
          <QueryClientProvider client={queryClient}>
            <CollabNoticesPage {...DEFAULT_PROPS} />
          </QueryClientProvider>
        </NavigationProvider>
      </SidebarProvider>,
    );
    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(document.querySelector('[data-sidebar="trigger"]')).not.toBeNull();
  });

  it("localizes the inbox in Chinese", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({}, { mock, locale: "zh-Hans" });

    expect(await screen.findByRole("heading", { name: "站内信与通知" })).toBeInTheDocument();
    expect(await screen.findByTestId("notices-todo")).toHaveTextContent("待办入口");
    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(within(row).getByText("待评审")).toBeInTheDocument();
    expect(within(row).getByText("未读")).toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 条未读");

    fireEvent.click(within(row).getByTestId(`notice-select-${MOCK_NOTICE_IDS.review_pending}`));
    const detail = await screen.findByTestId("notice-detail");
    expect(within(detail).getByTestId("notice-jump")).toHaveTextContent("跳转处理");
  });
});

describe("T-14-C01@14b-M: mark notice as read", () => {
  it("sends Idempotency-Key and If-Match, locks the button while pending and refreshes list state", async () => {
    const mock = new CollabNoticesContractMock();
    let gate: { promise: Promise<void>; release: () => void } | null = null;
    const calls = renderPage(
      {},
      {
        mock,
        wrap: async (base, input, init) => {
          if ((init?.method ?? "GET").toUpperCase() === "POST" && gate) {
            await gate.promise;
          }
          return base(input, init);
        },
      },
    ).calls;
    expect(calls).toBeDefined();

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(within(row).getByTestId("notice-state-unread")).toBeInTheDocument();

    let releaseGate: () => void = () => {};
    gate = {
      promise: new Promise<void>((resolve) => {
        releaseGate = resolve;
      }),
      release: () => releaseGate(),
    };

    const markButton = within(row).getByTestId(`notice-mark-${MOCK_NOTICE_IDS.review_pending}`);
    fireEvent.click(markButton);

    await waitFor(() => {
      const pending = within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId(
        `notice-mark-${MOCK_NOTICE_IDS.review_pending}`,
      );
      expect(pending).toBeDisabled();
      expect(pending).toHaveTextContent("Marking...");
    });

    gate.release();
    gate = null;

    await waitFor(() => {
      expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-read")).toBeInTheDocument();
    });
    await waitFor(() => {
      expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("9 unread");
    });
    expect(
      within(rowFor(MOCK_NOTICE_IDS.review_pending)).queryByTestId(
        `notice-mark-${MOCK_NOTICE_IDS.review_pending}`,
      ),
    ).not.toBeInTheDocument();

    const readCalls = calls.filter((call) => call.method === "POST");
    expect(readCalls).toHaveLength(1);
    expect(readCalls[0]?.path).toBe(
      `/api/collab/v1/notices/${MOCK_NOTICE_IDS.review_pending}/read`,
    );
    expect(readCalls[0]?.idempotencyKey).toBeTruthy();
    expect(readCalls[0]?.ifMatch).toBe("1");
    expect(readCalls[0]?.body).toBeUndefined();

    const record = mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.review_pending);
    expect(record?.state).toBe("read");
    expect(record?.rev).toBe(2);
    expect(record?.read_at).toBeTruthy();
    expect(mock.audit.some((entry) => entry.action === "notice.read" && entry.result === "applied")).toBe(true);
  });

  it("reuses the same Idempotency-Key when retrying after a retryable failure", async () => {
    const mock = new CollabNoticesContractMock();
    let failFirst = true;
    const calls = renderPage(
      {},
      {
        mock,
        wrap: async (base, input, init) => {
          const url = new URL(
            typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url,
            "https://api.example.test",
          );
          if ((init?.method ?? "GET").toUpperCase() === "POST" && url.pathname.endsWith("/read")) {
            if (failFirst) {
              failFirst = false;
              return new Response(
                JSON.stringify({
                  code: "SYNC_UNAVAILABLE",
                  message: "upstream unavailable",
                  trace_id: "trace-503",
                  retryable: true,
                }),
                { status: 503, headers: { "Content-Type": "application/json" } },
              );
            }
          }
          return base(input, init);
        },
      },
    ).calls;

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    fireEvent.click(within(row).getByTestId(`notice-select-${MOCK_NOTICE_IDS.review_pending}`));
    const detail = await screen.findByTestId("notice-detail");
    fireEvent.click(within(detail).getByTestId("notice-mark-read"));

    await waitFor(() => {
      expect(screen.getByTestId("notices-mark-error")).toHaveTextContent(
        "The sync service is unavailable. Try again shortly.",
      );
    });
    expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-unread")).toBeInTheDocument();

    fireEvent.click(within(detail).getByTestId("notice-mark-read"));
    await waitFor(() => {
      expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-read")).toBeInTheDocument();
    });
    expect(screen.queryByTestId("notices-mark-error")).not.toBeInTheDocument();

    const postCalls = calls.filter((call) => call.method === "POST");
    expect(postCalls).toHaveLength(2);
    expect(postCalls[0]?.idempotencyKey).toBeTruthy();
    expect(postCalls[1]?.idempotencyKey).toBe(postCalls[0]?.idempotencyKey);
    expect(postCalls[1]?.ifMatch).toBe("1");
    expect(mock.audit.filter((entry) => entry.action === "notice.read" && entry.result === "applied")).toHaveLength(1);
  });

  it("disables mark-read and asks the host to refresh permissions after a 403 denial", async () => {
    const onPermissionRefresh = vi.fn();
    const mock = new CollabNoticesContractMock();
    renderPage({ onPermissionRefresh }, { mock });

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    await waitFor(() => {
      expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    });

    mock.principal.canReadNotices = false;
    fireEvent.click(within(row).getByTestId(`notice-mark-${MOCK_NOTICE_IDS.review_pending}`));

    await waitFor(() => {
      expect(screen.getByTestId("notices-permission-note")).toHaveTextContent(
        "Marking as read was denied and audited. The action stays disabled until permissions refresh.",
      );
    });
    expect(onPermissionRefresh).toHaveBeenCalledTimes(1);
    expect(
      within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId(
        `notice-mark-${MOCK_NOTICE_IDS.review_pending}`,
      ),
    ).toBeDisabled();
    expect(
      mock.audit.some(
        (entry) =>
          entry.action === "notice.read" &&
          entry.result === "denied" &&
          entry.target_id === MOCK_NOTICE_IDS.review_pending,
      ),
    ).toBe(true);
  });

  it("shows the denial state and disables actions when markRead permission is absent", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({ permissions: { readNotices: true, markRead: false } }, { mock });

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(screen.getByTestId("notices-permission-note")).toHaveTextContent(
      "Marking notices as read requires the notice.read permission, so this action is disabled.",
    );
    expect(within(row).getByTestId(`notice-mark-${MOCK_NOTICE_IDS.review_pending}`)).toBeDisabled();
  });

  it("surfaces REV_CONFLICT, refreshes to the server state and lets the user reload", async () => {
    const mock = new CollabNoticesContractMock();
    const { calls } = renderPage({}, { mock });

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    await waitFor(() => {
      expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    });

    // Another client marks the notice read, advancing its rev behind our back.
    const record = mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.review_pending)!;
    record.state = "read";
    record.rev = 2;
    record.read_at = "2026-12-27T12:00:00Z";

    fireEvent.click(within(row).getByTestId(`notice-mark-${MOCK_NOTICE_IDS.review_pending}`));

    await waitFor(() => {
      expect(screen.getByTestId("notices-mark-error")).toHaveTextContent(
        "This notice changed on the server. Reload the list and try again.",
      );
    });
    expect(screen.getByTestId("notices-reload")).toBeInTheDocument();
    // Settle invalidation brings the list in line with the server's newer rev.
    await waitFor(() => {
      expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-read")).toBeInTheDocument();
    });
    expect(
      within(rowFor(MOCK_NOTICE_IDS.review_pending)).queryByTestId(
        `notice-mark-${MOCK_NOTICE_IDS.review_pending}`,
      ),
    ).not.toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("9 unread");
    });

    const listGetsBefore = calls.filter(
      (call) => call.method === "GET" && call.path.includes("/notices"),
    ).length;
    fireEvent.click(screen.getByTestId("notices-reload"));
    await waitFor(() => {
      expect(screen.queryByTestId("notices-mark-error")).not.toBeInTheDocument();
    });
    await waitFor(() => {
      expect(
        calls.filter((call) => call.method === "GET" && call.path.includes("/notices")).length,
      ).toBeGreaterThan(listGetsBefore);
    });
    expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-read")).toBeInTheDocument();
  });
});

describe("T-14-C01@14b-M: notice detail and jump", () => {
  it("resolves an in-app jump target for every notice kind", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({}, { mock });
    await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);

    const expected: Array<[string, string]> = [
      [MOCK_NOTICE_IDS.review_pending, "/acme/collab/requirements/44444444-4444-4444-8444-444444444401"],
      [MOCK_NOTICE_IDS.baseline_pending, "/acme/collab/requirements/44444444-4444-4444-8444-444444444402"],
      [MOCK_NOTICE_IDS.handover_pending, "/acme/handovers/44444444-4444-4444-8444-444444444403"],
      [MOCK_NOTICE_IDS.gate_pending, "/acme/collab/reviews?gate_id=44444444-4444-4444-8444-444444444404"],
      [MOCK_NOTICE_IDS.acceptance_pending, "/acme/collab/acceptances?acceptance_id=44444444-4444-4444-8444-444444444405"],
      [MOCK_NOTICE_IDS.returned, "/acme/collab/requirements/44444444-4444-4444-8444-444444444406"],
      [MOCK_NOTICE_IDS.status_changed, "/acme/collab/requirements/44444444-4444-4444-8444-444444444407"],
      [MOCK_NOTICE_IDS.sync_failed, "/acme/collab/sync?event=88888888-8888-4888-8888-888888888808"],
      [MOCK_NOTICE_IDS.agent_blocked, "/acme/collab/history?event=88888888-8888-4888-8888-888888888809"],
      [MOCK_NOTICE_IDS.agent_failed, "/acme/collab/history?event=88888888-8888-4888-8888-888888888810"],
      [MOCK_NOTICE_IDS.role_unmapped, "/acme/collab/history?event=88888888-8888-4888-8888-888888888811"],
    ];

    for (const [id, href] of expected) {
      fireEvent.click(screen.getByTestId(`notice-select-${id}`));
      const detail = await screen.findByTestId("notice-detail");
      await waitFor(() => {
        expect(within(detail).getByTestId("notice-jump")).toHaveAttribute("href", href);
      });
    }
  });

  it("maps every notice fixture link onto a registered workspace route", () => {
    const registered: RegExp[] = [
      /^\/acme\/collab\/(sync|history)(\?[^#]*)?$/,
      /^\/acme\/collab\/(overview|requirements|requirements\/[^/?#]+|new|requirement-history|stories(?:\/[^/?#]+)?|iterations(?:\/[^/?#]+)?|releases(?:\/[^/?#]+)?|epics(?:\/[^/?#]+)?|templates|checks|acceptances(?:\?[^#]*)?|reviews(?:\?[^#]*)?|baselines(?:\/(?:[^/?#]+|compare))?|changes(?:\/[^/?#]+)?|orgs(?:\/[^/?#]+)?|bindings|audit|context|notices)$/,
      /^\/acme\/handovers(?:\/[^/?#]+)?$/,
    ];
    const fixtureKinds = new Set<string>();
    for (const record of noticeMockFixture()) {
      const href = resolveNoticeLink(record, { workspaceSlug: "acme" });
      fixtureKinds.add(record.kind);
      expect(href, `notice ${record.id} (${record.kind})`).not.toBeNull();
      expect(
        registered.some((pattern) => pattern.test(href ?? "")),
        `unregistered route ${href} for ${record.kind}`,
      ).toBe(true);
    }
    for (const kind of [
      "review_pending",
      "baseline_pending",
      "handover_pending",
      "gate_pending",
      "acceptance_pending",
      "returned",
      "status_changed",
      "sync_failed",
      "agent_blocked",
      "agent_failed",
      "role_unmapped",
    ]) {
      expect(fixtureKinds.has(kind)).toBe(true);
    }
  });

  it("marks an unread notice read when jumping and navigates to the related object", async () => {
    const mock = new CollabNoticesContractMock();
    const { adapter } = renderPage({}, { mock });

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(within(row).getByTestId("notice-state-unread")).toBeInTheDocument();
    fireEvent.click(within(row).getByTestId(`notice-select-${MOCK_NOTICE_IDS.review_pending}`));

    const detail = await screen.findByTestId("notice-detail");
    expect(within(detail).getByTestId("notice-kind-review_pending")).toHaveTextContent("Pending review");
        expect(within(detail).getByText("Requirement · 44444444-4444-4444-8444-444444444401")).toBeInTheDocument();
    expect(within(detail).getByTestId("notice-kind-review_pending")).toHaveTextContent("Pending review");
    expect(within(detail).getByText("review.requested")).toBeInTheDocument();
    expect(within(detail).getByText("review")).toBeInTheDocument();

    const jump = within(detail).getByTestId("notice-jump");
    expect(jump).toHaveAttribute("href", "/acme/collab/requirements/44444444-4444-4444-8444-444444444401");
    fireEvent.click(jump);

    await waitFor(() => {
      expect(mock.notices.find((item) => item.id === MOCK_NOTICE_IDS.review_pending)?.state).toBe("read");
    });
    await waitFor(() => {
      expect(adapter.push).toHaveBeenCalledWith(
        "/acme/collab/requirements/44444444-4444-4444-8444-444444444401",
      );
    });
    await waitFor(() => {
      expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-read")).toBeInTheDocument();
    });
  });

  it("does not render a jump for an unsafe or unresolved notice link", async () => {
    const records = noticeMockFixture().map((record) => ({ ...record }));
    records[0] = {
      ...records[0]!,
      link: "javascript:alert(1)",
      kind: "future_kind",
      target_kind: "",
      target_id: "",
    };
    const mock = new CollabNoticesContractMock({ records });
    const { adapter } = renderPage({}, { mock });

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    fireEvent.click(within(row).getByTestId(`notice-select-${MOCK_NOTICE_IDS.review_pending}`));

    const detail = await screen.findByTestId("notice-detail");
    expect(within(detail).queryByTestId("notice-jump")).not.toBeInTheDocument();
    expect(within(detail).getByTestId("notice-no-link")).toBeInTheDocument();
    expect(adapter.push).not.toHaveBeenCalled();
  });
});

describe("T-14-C01@14b-M: unread badge, empty and error states", () => {
  it("renders the unread count badge linking to the notice inbox", async () => {
    const mock = new CollabNoticesContractMock();
    const calls = installMock(mock);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const adapter = makeAdapter();
    renderWithI18n(
      <NavigationProvider value={adapter}>
        <QueryClientProvider client={queryClient}>
          <CollabNoticeBadge
            workspaceId={MOCK_NOTICE_WORKSPACE_A}
            tenantId={MOCK_NOTICE_TENANT_A}
            workspaceSlug="acme"
            userId={MOCK_NOTICE_PRINCIPAL_ID}
          />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    const badge = await screen.findByTestId("collab-notice-badge");
    expect(badge).toHaveTextContent("10");
    expect(badge).toHaveAttribute("aria-label", "In-app notices, 10 unread");
    expect(badge).toHaveAttribute("href", "/acme/notices");
    expect(badge).toHaveAttribute("data-slot", "notices-badge-link");
    fireEvent.click(badge);
    expect(adapter.push).toHaveBeenCalledWith("/acme/notices");
    expect(calls.some((call) => call.path.includes("state=unread"))).toBe(true);
  });

  it("hides the badge when there are no unread notices", async () => {
    const mock = new CollabNoticesContractMock({ records: [] });
    const calls = installMock(mock);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <QueryClientProvider client={queryClient}>
          <CollabNoticeBadge
            workspaceId={MOCK_NOTICE_WORKSPACE_A}
            tenantId={MOCK_NOTICE_TENANT_A}
            workspaceSlug="acme"
            userId={MOCK_NOTICE_PRINCIPAL_ID}
          />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    await waitFor(() => {
      expect(calls.length).toBeGreaterThan(0);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("collab-notice-badge")).not.toBeInTheDocument();
    });
  });

  it("shows the forbidden state and skips requests without notice.read", async () => {
    const mock = new CollabNoticesContractMock();
    const { calls } = renderPage({ permissions: { readNotices: false } }, { mock });

    expect(await screen.findByText("Notices are not available")).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("shows the empty state when no notices match", async () => {
    const mock = new CollabNoticesContractMock({ records: [] });
    renderPage({}, { mock });

    expect(await screen.findByTestId("notices-empty")).toHaveTextContent("No notices");
    expect(screen.getByTestId("notices-todo-empty")).toHaveTextContent("No unread notices.");
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("0 unread");
  });

  it("recovers from a transient list error with retry", async () => {
    const mock = new CollabNoticesContractMock();
    let failed = false;
    const calls = renderPage(
      { pageSize: 2 },
      {
        mock,
        wrap: async (base, input, init) => {
          const url = new URL(
            typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url,
            "https://api.example.test",
          );
          if (
            !failed &&
            (init?.method ?? "GET").toUpperCase() === "GET" &&
            url.pathname.endsWith("/notices") &&
            url.searchParams.get("limit") === "2"
          ) {
            failed = true;
            return new Response(
              JSON.stringify({
                code: "INTERNAL",
                message: "temporary failure",
                trace_id: "trace-500",
                retryable: true,
              }),
              { status: 500, headers: { "Content-Type": "application/json" } },
            );
          }
          return base(input, init);
        },
      },
    ).calls;

    expect(await screen.findByTestId("notices-load-error")).toHaveTextContent("The operation failed. Try again.");
    fireEvent.click(within(screen.getByTestId("notices-load-error")).getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(calls.filter((call) => call.path.includes("/notices")).length).toBeGreaterThanOrEqual(3);
  });
});

describe("T-14b remediation: localized copy, permission state and stale callbacks", () => {
  it("localizes the list and detail title/object/event labels when the notice has no title or body", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage({}, { mock, locale: "zh-Hans" });

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    expect(within(row).getByText("待评审 · 需求")).toBeInTheDocument();
    expect(within(row).getByTestId(`notice-meta-${MOCK_NOTICE_IDS.review_pending}`)).toHaveTextContent(
      "44444444-444…",
    );

    fireEvent.click(within(row).getByTestId(`notice-select-${MOCK_NOTICE_IDS.review_pending}`));
    const detail = await screen.findByTestId("notice-detail");
    expect(within(detail).getByText("待评审 · 需求")).toBeInTheDocument();
    expect(within(detail).getByText("关联对象")).toBeInTheDocument();
    expect(within(detail).getByText("需求 · 44444444-4444-4444-8444-444444444401")).toBeInTheDocument();
    expect(within(detail).getByText("事件类型（技术信息）")).toBeInTheDocument();
    expect(within(detail).getByText("消息来源（技术信息）")).toBeInTheDocument();
    expect(within(detail).getByText("review.requested")).toBeInTheDocument();
  });

  it("enters the forbidden state when GET /notices returns 403, hides counts and recovers after refresh", async () => {
    const mock = new CollabNoticesContractMock();
    mock.principal.canReadNotices = false;
    const onPermissionRefresh = vi.fn();
    const view = renderPage({ onPermissionRefresh, permissionVersion: 1 }, { mock });

    expect(await screen.findByText("Notices are not available")).toBeInTheDocument();
    expect(screen.queryByTestId("notices-unread-total")).not.toBeInTheDocument();
    expect(screen.queryByTestId("notices-todo")).not.toBeInTheDocument();
    expect(onPermissionRefresh).toHaveBeenCalledTimes(1);

    mock.principal.canReadNotices = true;
    view.rerender(
      <NavigationProvider value={view.adapter}>
        <QueryClientProvider client={view.queryClient}>
          <CollabNoticesPage
            {...DEFAULT_PROPS}
            permissionVersion={2}
            onPermissionRefresh={onPermissionRefresh}
          />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    expect(screen.getByTestId("notices-todo")).toBeInTheDocument();
  });

  it("keeps the page in the unavailable summary state when a summary page fails", async () => {
    const mock = new CollabNoticesContractMock();
    renderPage(
      {},
      {
        mock,
        wrap: async (base, input, init) => {
          const rawUrl =
            typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
          const url = new URL(rawUrl, "https://api.example.test");
          if (
            url.pathname.endsWith("/notices") &&
            url.searchParams.get("state") === "unread" &&
            url.searchParams.get("limit") === "500"
          ) {
            return new Response(
              JSON.stringify({
                code: "INTERNAL",
                message: "summary page failed",
                trace_id: "trace-summary-500",
                retryable: true,
              }),
              { status: 500, headers: { "Content-Type": "application/json" } },
            );
          }
          return base(input, init);
        },
      },
    );

    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(await screen.findByTestId("notices-summary-error")).toHaveTextContent("Unread summary unavailable");
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("Unread summary unavailable");
    expect(screen.queryByText("10 unread")).not.toBeInTheDocument();
    expect(screen.getByTestId("todo-entry-review_pending")).toHaveTextContent("—");
    expect(screen.queryByTestId("notices-todo-empty")).not.toBeInTheDocument();
  });

  it("ignores a late 403 from the previous permission context after switching", async () => {
    const mock = new CollabNoticesContractMock();
    const onPermissionRefresh = vi.fn();
    let releasePost!: () => void;
    const postGate = new Promise<void>((resolve) => {
      releasePost = resolve;
    });
    let postStarted = false;

    const view = renderPage(
      { onPermissionRefresh, permissionVersion: 1 },
      {
        mock,
        wrap: async (base, input, init) => {
          const rawUrl =
            typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
          const url = new URL(rawUrl, "https://api.example.test");
          const method = (init?.method ?? "GET").toUpperCase();
          if (method === "POST" && url.pathname.endsWith("/read")) {
            postStarted = true;
            await postGate;
            mock.principal.canReadNotices = false;
          }
          return base(input, init);
        },
      },
    );

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    await waitFor(() => {
      expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    });
    fireEvent.click(within(row).getByTestId(`notice-mark-${MOCK_NOTICE_IDS.review_pending}`));
    await waitFor(() => {
      expect(postStarted).toBe(true);
    });

    const getsBefore = view.calls.filter(
      (call) => call.method === "GET" && call.path.includes("/notices"),
    ).length;
    view.rerender(
      <NavigationProvider value={view.adapter}>
        <QueryClientProvider client={view.queryClient}>
          <CollabNoticesPage
            {...DEFAULT_PROPS}
            permissionVersion={2}
            onPermissionRefresh={onPermissionRefresh}
          />
        </QueryClientProvider>
      </NavigationProvider>,
    );

    await waitFor(() => {
      expect(
        view.calls.filter((call) => call.method === "GET" && call.path.includes("/notices")).length,
      ).toBeGreaterThan(getsBefore);
    });
    expect(await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`)).toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");

    releasePost();
    await waitFor(() => {
      expect(
        mock.audit.some(
          (entry) =>
            entry.action === "notice.read" &&
            entry.result === "denied" &&
            entry.target_id === MOCK_NOTICE_IDS.review_pending,
        ),
      ).toBe(true);
    });
    await waitFor(() => {
      expect(
        within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId(
          `notice-mark-${MOCK_NOTICE_IDS.review_pending}`,
        ),
      ).not.toBeDisabled();
    });
    expect(screen.queryByTestId("notices-permission-note")).not.toBeInTheDocument();
    expect(screen.getByTestId("notices-unread-total")).toHaveTextContent("10 unread");
    expect(onPermissionRefresh).not.toHaveBeenCalled();
  });

  it("stays on the inbox and reports failure when jump mark-read fails, then retries", async () => {
    const mock = new CollabNoticesContractMock();
    let failPost = true;
    const { adapter, calls } = renderPage(
      {},
      {
        mock,
        wrap: async (base, input, init) => {
          const rawUrl =
            typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
          const url = new URL(rawUrl, "https://api.example.test");
          const method = (init?.method ?? "GET").toUpperCase();
          if (failPost && method === "POST" && url.pathname.endsWith("/read")) {
            failPost = false;
            return new Response(
              JSON.stringify({
                code: "INTERNAL",
                message: "temporary failure",
                trace_id: "trace-jump-500",
                retryable: true,
              }),
              { status: 500, headers: { "Content-Type": "application/json" } },
            );
          }
          return base(input, init);
        },
      },
    );

    const row = await screen.findByTestId(`notice-row-${MOCK_NOTICE_IDS.review_pending}`);
    fireEvent.click(within(row).getByTestId(`notice-select-${MOCK_NOTICE_IDS.review_pending}`));
    const detail = await screen.findByTestId("notice-detail");
    const jump = within(detail).getByTestId("notice-jump");

    fireEvent.click(jump);
    expect(await screen.findByTestId("notices-mark-error")).toHaveTextContent(
      "The operation failed. Try again.",
    );
    expect(adapter.push).not.toHaveBeenCalled();
    expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-unread")).toBeInTheDocument();

    fireEvent.click(within(detail).getByTestId("notice-jump"));
    await waitFor(() => {
      expect(adapter.push).toHaveBeenCalledWith(
        "/acme/collab/requirements/44444444-4444-4444-8444-444444444401",
      );
    });
    await waitFor(() => {
      expect(within(rowFor(MOCK_NOTICE_IDS.review_pending)).getByTestId("notice-state-read")).toBeInTheDocument();
    });
    const postCalls = calls.filter((call) => call.method === "POST");
    expect(postCalls).toHaveLength(2);
    expect(postCalls[0]?.idempotencyKey).toBeTruthy();
    expect(postCalls[1]?.idempotencyKey).toBe(postCalls[0]?.idempotencyKey);
  });
});
