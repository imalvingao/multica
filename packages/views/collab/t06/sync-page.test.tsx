import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiClient } from "@multica/core/api/client";
import { setApiInstance } from "@multica/core/api";
import {
  CollabContractMock,
  createCollabMockFetch,
  defaultMockPrincipal,
  MOCK_EVENT_ITERATION_CANCEL,
  MOCK_EVENT_ITERATION_CHANGE,
  MOCK_EVENT_ITERATION_CREATE,
  MOCK_EVENT_RELEASE_ARCHIVE,
  MOCK_EVENT_RELEASE_CREATE,
  MOCK_EVENT_RELEASE_STALE,
  MOCK_EVENT_TENANT_B,
  MOCK_TENANT_A,
  MOCK_TENANT_B,
  MOCK_WORKSPACE_A,
  MOCK_WORKSPACE_B,
  syncMockFixture,
  type MockSyncRecord,
} from "@multica/core/collab/t06/mock";
import { renderWithI18n } from "../../test/i18n";
import { CollabSyncPage, type CollabSyncPageProps } from "./sync-page";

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

const DEFAULT_PROPS: CollabSyncPageProps = {
  workspaceId: MOCK_WORKSPACE_A,
  tenantId: MOCK_TENANT_A,
  userId: "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
};

function installMock(mock: CollabContractMock, wrap?: FetchWrapper) {
  const baseFetch = createCollabMockFetch(mock);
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

function renderPage(props: Partial<CollabSyncPageProps> = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const utils = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <CollabSyncPage {...DEFAULT_PROPS} {...props} />
    </QueryClientProvider>,
  );
  return { queryClient, ...utils };
}

function rowFor(eventId: string): HTMLElement {
  return screen.getByTestId(`sync-row-${eventId}`);
}

beforeEach(() => {
  setApiInstance(new ApiClient("https://api.example.test"));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("T-06-C01@06b-M: no execution-side create entry and read-only source marker", () => {
  it("renders sync records with read-only provenance and no create entry for iterations or releases", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderPage();

    expect(await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).toBeInTheDocument();
    expect(screen.getByTestId("read-only-source")).toBeInTheDocument();
    expect(screen.getByTestId("read-only-notice")).toHaveTextContent(
      "Multica does not provide create entries for iterations or releases",
    );

    const buttonNames = screen.getAllByRole("button").map((button) => button.textContent ?? "");
    expect(buttonNames.some((name) => /create|new|add/i.test(name))).toBe(false);
    expect(buttonNames.some((name) => /retry|resend/i.test(name))).toBe(true);

    expect(calls.length).toBeGreaterThan(0);
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    expect(calls.every((call) => call.path.startsWith("/api/collab/v1/sync"))).toBe(true);
    expect(calls.some((call) => /\/iterations|\/releases/.test(call.path))).toBe(false);
  });

  it("localizes the sync view in Chinese", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage {...DEFAULT_PROPS} />
      </QueryClientProvider>,
      { locale: "zh-Hans" },
    );
    expect(await screen.findByRole("heading", { name: "同步记录" })).toBeInTheDocument();
    expect((await screen.findAllByText("来源：需求管理侧 · 只读")).length).toBeGreaterThan(0);
    expect(await screen.findByText("重试")).toBeInTheDocument();
    expect(await screen.findAllByText("迭代 · 创建")).not.toHaveLength(0);
    expect(screen.getAllByText("迭代 · 取消")).not.toHaveLength(0);
    expect(screen.getAllByText("版本 · 归档")).not.toHaveLength(0);
  });
});

describe("T-06-C02@06b-M: stable ID projection, field consistency and read-only detail", () => {
  it("shows master fields matching the source and marks them read-only in the detail panel", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    renderPage();

    const changeRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CHANGE}`);
    expect(within(changeRow).getByText("3")).toBeInTheDocument(); // source_version
    expect(within(changeRow).getByText("Synced")).toBeInTheDocument();
    expect(within(changeRow).getByText("Iteration · Change")).toBeInTheDocument();
    expect(within(changeRow).queryByText("planning.iteration.changed")).not.toBeInTheDocument();
    expect(within(changeRow).getByTitle("44444444-4444-4444-8444-444444444444")).toBeInTheDocument();

    // The same stable object keeps its create, change and cancel history rows.
    const iterationRows = syncMockFixture().filter(
      (record) =>
        record.tenant_id === MOCK_TENANT_A &&
        record.object_id === "44444444-4444-4444-8444-444444444444",
    );
    expect(iterationRows.map((record) => record.source_version).sort()).toEqual([1, 3, 4]);

    fireEvent.click(within(changeRow).getByRole("button", { name: "Details" }));
    const detail = await screen.findByTestId("sync-detail");
    expect(within(detail).getByText(MOCK_EVENT_ITERATION_CHANGE)).toBeInTheDocument();
    expect(
      within(detail).getByText("Iteration · 44444444-4444-4444-8444-444444444444"),
    ).toBeInTheDocument();
    expect(within(detail).getByText("Business action")).toBeInTheDocument();
    expect(within(detail).getByText("Change")).toBeInTheDocument();
    expect(within(detail).getByText("Event type")).toBeInTheDocument();
    expect(within(detail).getByText("planning.iteration.changed")).toBeInTheDocument();
    expect(within(detail).getByText("No error")).toBeInTheDocument();
    expect(
      within(detail).getByText(
        "Master fields come from demand management and cannot be edited in Multica.",
      ),
    ).toBeInTheDocument();
    expect(within(detail).getByTestId("read-only-source")).toBeInTheDocument();
  });
});

describe("T-06-C03@06b-M: stale events are visible and lifecycle history is retained", () => {
  it("shows skipped_stale with its reason and keeps cancel/archive records", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    renderPage();

    const staleRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_RELEASE_STALE}`);
    expect(within(staleRow).getByText("Skipped (stale)")).toBeInTheDocument();
    expect(within(staleRow).getByText("stale source_version 2 < applied 5")).toBeInTheDocument();

    const cancelRow = rowFor(MOCK_EVENT_ITERATION_CANCEL);
    expect(within(cancelRow).getByText("4")).toBeInTheDocument();
    expect(within(cancelRow).getByText("Iteration · Cancel")).toBeInTheDocument();
    expect(within(cancelRow).queryByRole("button", { name: /Retry|Resend/ })).not.toBeInTheDocument();
    const archiveRow = rowFor(MOCK_EVENT_RELEASE_ARCHIVE);
    expect(within(archiveRow).getByText("5")).toBeInTheDocument();
    expect(within(archiveRow).getByText("Release · Archive")).toBeInTheDocument();
    expect(within(archiveRow).queryByRole("button", { name: /Retry|Resend/ })).not.toBeInTheDocument();
    expect(within(staleRow).queryByRole("button", { name: /Retry|Resend/ })).not.toBeInTheDocument();

    // Earlier rows for the same stable objects keep their own action labels and versions.
    expect(within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByText("Iteration · Create")).toBeInTheDocument();
    expect(within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByText("1")).toBeInTheDocument();
    expect(within(rowFor(MOCK_EVENT_ITERATION_CHANGE)).getByText("Iteration · Change")).toBeInTheDocument();
    expect(within(rowFor(MOCK_EVENT_ITERATION_CHANGE)).getByText("3")).toBeInTheDocument();
    expect(within(rowFor(MOCK_EVENT_RELEASE_CREATE)).getByText("Release · Create")).toBeInTheDocument();
    expect(within(rowFor(MOCK_EVENT_RELEASE_CREATE)).getByText("1")).toBeInTheDocument();

    fireEvent.click(within(staleRow).getByRole("button", { name: "Details" }));
    const detail = await screen.findByTestId("sync-detail");
    expect(within(detail).getByText("stale source_version 2 < applied 5")).toBeInTheDocument();
    expect(within(detail).getByText("Skipped (stale)")).toBeInTheDocument();
    expect(within(detail).getByText("planning.release.changed")).toBeInTheDocument();
    expect(
      within(detail).getByText("Skipped stale events are kept for history and cannot be resent."),
    ).toBeInTheDocument();
  });

  it("does not guess the business action from event_type or target_state without a normalized action", async () => {
    const fixture = syncMockFixture();
    const base = fixture[0]!;
    const legacy = {
      ...base,
      event_id: "66666666-6666-4666-8666-666666666701",
      object_id: "77777777-7777-4777-8777-777777777777",
      event_type: "planning.iteration.changed",
      action: "",
    };
    const targetOnly = {
      ...base,
      event_id: "66666666-6666-4666-8666-666666666702",
      object_id: "88888888-8888-4888-8888-888888888888",
      event_type: "planning.iteration.changed",
      action: "",
      target_state: "cancelled",
    };
    const rawAction = {
      ...base,
      event_id: "66666666-6666-4666-8666-666666666703",
      object_id: "99999999-9999-4999-8999-999999999999",
      event_type: "planning.iteration.changed",
      action: "state_changed",
      target_state: "cancelled",
    };
    const mock = new CollabContractMock({ records: [legacy, targetOnly, rawAction] });
    installMock(mock);
    renderPage();

    const legacyRow = await screen.findByTestId(`sync-row-${legacy.event_id}`);
    expect(within(legacyRow).getByText("Iteration · Unknown action")).toBeInTheDocument();
    expect(
      within(rowFor(targetOnly.event_id)).getByText("Iteration · Unknown action"),
    ).toBeInTheDocument();
    const rawRow = rowFor(rawAction.event_id);
    expect(within(rawRow).getByText("Iteration · Cancel")).toBeInTheDocument();

    fireEvent.click(within(rawRow).getByRole("button", { name: "Details" }));
    const detail = await screen.findByTestId("sync-detail");
    expect(within(detail).getByText("Business action")).toBeInTheDocument();
    expect(within(detail).getByText("Cancel")).toBeInTheDocument();
    expect(within(detail).getByText("planning.iteration.changed")).toBeInTheDocument();
  });
});


describe("T-06-C04@06b-M: failed record retry, validation, result display and loading lock", () => {
  it("retries a failed record with a reason, shows the 202 result and refreshes the list", async () => {
    const mock = new CollabContractMock();
    let gate: { promise: Promise<void>; release: () => void } | null = null;
    const calls = installMock(mock, async (base, input, init) => {
      if ((init?.method ?? "GET").toUpperCase() === "POST" && gate) {
        await gate.promise;
      }
      return base(input, init);
    });
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(within(failedRow).getByText("3")).toBeInTheDocument(); // attempts
    expect(
      within(failedRow).getByText("consumer timeout after 10s (worker lease expired)"),
    ).toBeInTheDocument();
    expect(within(failedRow).getByText("Failed")).toBeInTheDocument();

    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    const confirm = within(dialog).getByRole("button", { name: "Retry" });

    // Empty reason is rejected client-side without calling the API.
    fireEvent.click(confirm);
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "Enter a reason between 1 and 500 characters.",
    );
    expect(mock.retryHistory).toHaveLength(0);

    // Over-long reason is rejected client-side as well.
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "x".repeat(501) },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "The reason must be 500 characters or fewer.",
    );
    expect(mock.retryHistory).toHaveLength(0);

    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Retry after consumer outage" },
    });

    let releaseGate: () => void = () => {};
    gate = {
      promise: new Promise<void>((resolve) => {
        releaseGate = resolve;
      }),
      release: () => releaseGate(),
    };
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    // While the write is in flight the submit button is locked.
    await waitFor(() => {
      const pendingButton = within(dialog).getByRole("button", { name: /Retrying/ });
      expect(pendingButton).toBeDisabled();
    });
    expect(within(dialog).getByLabelText("Reason")).toBeDisabled();
    gate.release();
    gate = null;

    await within(dialog).findByTestId("sync-retry-result");
    expect(within(dialog).getByText("Retry accepted")).toBeInTheDocument();
    expect(within(dialog).getByText(/Event .* was re-queued as attempt 4\./)).toBeInTheDocument();
    expect(within(dialog).getByText(MOCK_EVENT_ITERATION_CREATE)).toBeInTheDocument();

    const retryCalls = calls.filter((call) => call.method === "POST");
    expect(retryCalls).toHaveLength(1);
    expect(retryCalls[0]?.path).toBe(
      `/api/collab/v1/sync/${MOCK_EVENT_ITERATION_CREATE}/retry`,
    );
    expect(retryCalls[0]?.idempotencyKey).toBeTruthy();
    expect(retryCalls[0]?.ifMatch).toBe("1");
    expect(JSON.parse(retryCalls[0]?.body ?? "{}")).toEqual({
      reason: "Retry after consumer outage",
    });
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]).toMatchObject({
      event_id: MOCK_EVENT_ITERATION_CREATE,
      reason: "Retry after consumer outage",
      attempt: 4,
    });
    expect(
      mock.records.find((record) => record.event_id === MOCK_EVENT_ITERATION_CREATE)?.status,
    ).toBe("pending");

    fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });

    const detail = await screen.findByTestId("sync-detail");
    expect(within(detail).getByTestId("sync-detail-retry-result")).toBeInTheDocument();

    // The invalidated query refetches and the row now shows the pending retry.
    await waitFor(() => {
      const row = rowFor(MOCK_EVENT_ITERATION_CREATE);
      expect(within(row).getByText("Pending")).toBeInTheDocument();
      expect(within(row).getByText("4")).toBeInTheDocument();
    });
  });

  it("keeps the retry result and detail snapshot mounted under the failed filter after the record leaves the list", async () => {
    const user = userEvent.setup();
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");

    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    await waitFor(() => {
      expect(calls.some((call) => call.path.includes("status=failed"))).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();
    });
    expect(rowFor(MOCK_EVENT_ITERATION_CREATE)).toBeInTheDocument();

    fireEvent.click(
      within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
    );
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Retry while filtered to failed" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");

    // The invalidated failed-only query refetches and drops the now-pending
    // record from the list, but the dialog, result panel and detail snapshot stay mounted.
    await waitFor(() => {
      expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("sync-retry-dialog")).toBeInTheDocument();
    expect(within(dialog).getByTestId("sync-retry-result")).toBeInTheDocument();
    expect(within(dialog).getByText(/was re-queued as attempt 4\./)).toBeInTheDocument();
    const detail = await screen.findByTestId("sync-detail");
    expect(within(detail).getByTestId("sync-detail-retry-result")).toBeInTheDocument();
    expect(within(detail).getByText("Pending")).toBeInTheDocument();
    expect(within(detail).getByText("4")).toBeInTheDocument();
    expect(screen.getByText("No sync records")).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(screen.getByTestId("sync-detail")).toBeInTheDocument();
    expect(screen.getByTestId("sync-detail-retry-result")).toBeInTheDocument();
  });

  it("offers resend only for pending and retry only for failed records, never for skipped_stale or successful ones", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    renderPage();

    await screen.findByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`);
    expect(
      within(rowFor(MOCK_EVENT_RELEASE_CREATE)).getByRole("button", { name: "Resend" }),
    ).toBeInTheDocument();
    expect(
      within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
    ).toBeInTheDocument();
    // skipped_stale is informational only: resending the same event ID stays stale.
    expect(
      within(rowFor(MOCK_EVENT_RELEASE_STALE)).queryByRole("button", { name: /Retry|Resend/ }),
    ).not.toBeInTheDocument();
    expect(
      within(rowFor(MOCK_EVENT_ITERATION_CHANGE)).queryByRole("button", { name: /Retry|Resend/ }),
    ).not.toBeInTheDocument();
    expect(
      within(rowFor(MOCK_EVENT_RELEASE_ARCHIVE)).queryByRole("button", { name: /Retry|Resend/ }),
    ).not.toBeInTheDocument();

    fireEvent.click(within(rowFor(MOCK_EVENT_RELEASE_CREATE)).getByRole("button", { name: "Resend" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    expect(within(dialog).getByText("Resend sync event")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Resend" })).toBeInTheDocument();
  });

  it("keeps the same Idempotency-Key when retrying after a retryable failure and shows the mapped error", async () => {
    const mock = new CollabContractMock();
    let failFirst = true;
    let retryPostCount = 0;
    const calls = installMock(mock, async (base, input, init) => {
      const url = new URL(
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url,
        "https://api.example.test",
      );
      if ((init?.method ?? "GET").toUpperCase() === "POST" && url.pathname.endsWith("/retry")) {
        retryPostCount += 1;
        if (failFirst) {
          failFirst = false;
          return new Response(
            JSON.stringify({
              code: "SYNC_UNAVAILABLE",
              message: "sync dependency unavailable",
              trace_id: "trace-503",
              retryable: true,
            }),
            { status: 503, headers: { "Content-Type": "application/json" } },
          );
        }
      }
      return base(input, init);
    });
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Network timed out; retry same request" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "The sync service is unavailable. Try again shortly.",
      );
    });
    expect(mock.retryHistory).toHaveLength(0);

    // Same reason retries with the same Idempotency-Key (uncertain attempt).
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");
    expect(retryPostCount).toBe(2);
    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(2);
    expect(posts[0]?.idempotencyKey).toBe(posts[1]?.idempotencyKey);
    expect(posts[0]?.ifMatch).toBe("1");
    expect(posts[1]?.ifMatch).toBe("1");
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]?.attempt).toBe(4);
  });

  it("keeps the Idempotency-Key when the response is lost after the server accepted, so the same retry replays once", async () => {
    const mock = new CollabContractMock();
    let loseFirstResponse = true;
    const calls = installMock(mock, async (base, input, init) => {
      const url = new URL(
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url,
        "https://api.example.test",
      );
      if (
        (init?.method ?? "GET").toUpperCase() === "POST" &&
        url.pathname.endsWith("/retry") &&
        loseFirstResponse
      ) {
        loseFirstResponse = false;
        // The server accepts and stores the 202 before the response is lost.
        const accepted = await base(input, init);
        expect(accepted.status).toBe(202);
        throw new TypeError("Failed to fetch");
      }
      return base(input, init);
    });
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Retry after lost response" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "Network error. Check your connection and try again.",
      );
    });
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(4);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.rev).toBe(2);
    expect(within(dialog).queryByTestId("sync-retry-result")).not.toBeInTheDocument();

    // The same event and body retries with the same key and replays the 202.
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");
    expect(within(dialog).getByText(/was re-queued as attempt 4\./)).toBeInTheDocument();

    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(2);
    expect(posts[0]?.idempotencyKey).toBeTruthy();
    expect(posts[1]?.idempotencyKey).toBe(posts[0]?.idempotencyKey);
    expect(posts[0]?.ifMatch).toBe("1");
    expect(posts[1]?.ifMatch).toBe("1");
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(4);
    expect(mock.audit.some((entry) => entry.action === "sync.retry" && entry.result === "replayed")).toBe(true);
  });

  it("uses a new Idempotency-Key when the reason changes after an uncertain network failure", async () => {
    const mock = new CollabContractMock();
    let failFirst = true;
    const calls = installMock(mock, async (base, input, init) => {
      const url = new URL(
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url,
        "https://api.example.test",
      );
      if (
        (init?.method ?? "GET").toUpperCase() === "POST" &&
        url.pathname.endsWith("/retry") &&
        failFirst
      ) {
        failFirst = false;
        throw new TypeError("Failed to fetch");
      }
      return base(input, init);
    });
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "First reason" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "Network error. Check your connection and try again.",
      );
    });

    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Changed reason" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");

    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(2);
    expect(posts[0]?.idempotencyKey).toBeTruthy();
    expect(posts[1]?.idempotencyKey).toBeTruthy();
    expect(posts[1]?.idempotencyKey).not.toBe(posts[0]?.idempotencyKey);
    expect(JSON.parse(posts[1]?.body ?? "{}")).toEqual({ reason: "Changed reason" });
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]).toMatchObject({ reason: "Changed reason", attempt: 4 });
  });

  it("validates the trimmed reason by Unicode code points: 500 emoji pass and 501 are rejected", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");

    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: `  ${"😀".repeat(501)}  ` },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "The reason must be 500 characters or fewer.",
    );
    expect(mock.retryHistory).toHaveLength(0);
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(0);

    const allowed = "😀".repeat(500);
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: `  ${allowed}  ` },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByTestId("sync-retry-result");

    const posts = calls.filter((call) => call.method === "POST");
    expect(posts).toHaveLength(1);
    expect(JSON.parse(posts[0]?.body ?? "{}")).toEqual({ reason: allowed });
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]?.reason).toBe(allowed);
  });
});

describe("T-06-C05@06b-M: authoritative permissions, denial handling and tenant/scope isolation", () => {
  it("disables retry and resend from GET /sync permissions metadata without inferring roles", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), canRetrySync: false },
    });
    const calls = installMock(mock);
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(within(failedRow).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(
      within(rowFor(MOCK_EVENT_RELEASE_CREATE)).getByRole("button", { name: "Resend" }),
    ).toBeDisabled();
    expect(
      screen.getAllByText(/requires the sync\.retry permission/).length,
    ).toBeGreaterThan(0);
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
  });

  it("treats legacy list responses without permissions metadata as a read denial", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock, async (base, input, init) => {
      const response = await base(input, init);
      if ((init?.method ?? "GET").toUpperCase() === "GET" && String(input).includes("/api/collab/v1/sync")) {
        const body = (await response.json()) as Record<string, unknown>;
        delete body.permissions;
        return new Response(JSON.stringify(body), {
          status: response.status,
          headers: { "Content-Type": "application/json" },
        });
      }
      return response;
    });
    renderPage();

    expect(await screen.findByText("Sync records are not available")).toBeInTheDocument();
    expect(
      screen.getByText("Viewing sync records requires the sync.read permission in this scope."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(calls.every((call) => call.method === "GET")).toBe(true);
  });

  it("treats malformed permissions metadata as a read denial", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock, async (base, input, init) => {
      const response = await base(input, init);
      if ((init?.method ?? "GET").toUpperCase() === "GET" && String(input).includes("/api/collab/v1/sync")) {
        const body = (await response.json()) as Record<string, unknown>;
        body.permissions = { "sync.read": "true", "sync.retry": 1 };
        return new Response(JSON.stringify(body), {
          status: response.status,
          headers: { "Content-Type": "application/json" },
        });
      }
      return response;
    });
    renderPage();

    expect(await screen.findByText("Sync records are not available")).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(calls.every((call) => call.method === "GET")).toBe(true);
  });

  it("hides items when permissions.sync.read is false and shows them after restored metadata", async () => {
    const mock = new CollabContractMock();
    let allowRead = false;
    const calls = installMock(mock, async (base, input, init) => {
      const response = await base(input, init);
      if ((init?.method ?? "GET").toUpperCase() === "GET" && String(input).includes("/api/collab/v1/sync")) {
        const body = (await response.json()) as Record<string, unknown>;
        expect(Array.isArray(body.items) && body.items.length > 0).toBe(true);
        body.permissions = allowRead
          ? { "sync.read": true, "sync.retry": true }
          : { "sync.read": false, "sync.retry": true };
        return new Response(JSON.stringify(body), {
          status: response.status,
          headers: { "Content-Type": "application/json" },
        });
      }
      return response;
    });
    renderPage();

    expect(await screen.findByText("Sync records are not available")).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(
      screen.queryByText(
        "Retrying sync events requires the sync.retry permission, so retry is disabled.",
      ),
    ).not.toBeInTheDocument();

    allowRead = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    const restoredRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(within(restoredRow).getByRole("button", { name: "Retry" })).not.toBeDisabled();
    expect(calls.filter((call) => call.method === "GET").length).toBeGreaterThanOrEqual(2);
  });

  it("hides records and clears detail and retry snapshots when sync.read is revoked with 403", async () => {
    const user = userEvent.setup();
    const mock = new CollabContractMock();
    installMock(mock);
    renderPage();

    // Populate a filtered cache entry and an active detail/retry snapshot while
    // read access is still granted.
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    await waitFor(() => {
      expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();
    });
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "All" }));
    const allRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(allRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    fireEvent.click(within(allRow).getByRole("button", { name: "Retry" }));
    await screen.findByTestId("sync-retry-dialog");

    mock.principal.canReadSync = false;
    fireEvent.click(screen.getByRole("button", { name: "Refresh", hidden: true }));
    await waitFor(() => {
      expect(
        screen.getByText("You do not have permission for this operation."),
      ).toBeInTheDocument();
    });
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();

    // Switching to the previously cached Failed filter must not show the old
    // rows; the new permission version starts empty and fetches again.
    await user.click(screen.getByRole("combobox", { name: "Sync status" }));
    await user.click(await screen.findByRole("option", { name: "Failed" }));
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_RELEASE_CREATE}`)).not.toBeInTheDocument();
    await waitFor(() => {
      expect(
        screen.getByText("You do not have permission for this operation."),
      ).toBeInTheDocument();
    });
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();

    // Restoring read access shows records from the fresh response without
    // resurrecting the cleared detail or retry snapshots.
    mock.principal.canReadSync = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
  });

  it("hides records and clears detail when sync.read revocation returns 404", async () => {
    const mock = new CollabContractMock();
    installMock(mock);
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");

    mock.principal.tenantIds = [];
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(
      await screen.findByText("The record was not found or is outside your scope."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();

    mock.principal.tenantIds = [MOCK_TENANT_A];
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
  });

  it("maps a real read denial to the forbidden error without rendering records", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), canReadSync: false },
    });
    const calls = installMock(mock);
    renderPage();

    expect(
      await screen.findByText("You do not have permission for this operation."),
    ).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(calls.every((call) => call.method === "GET")).toBe(true);
    expect(mock.audit).toContainEqual(
      expect.objectContaining({
        action: "sync.read",
        result: "denied",
        reason_code: "DENIED",
      }),
    );
  });

  it("handles a server 403 denial: re-fetches GET /sync, disables writes and restores after refresh", async () => {
    const mock = new CollabContractMock();
    let denyNextPost = true;
    const calls = installMock(mock, async (base, input, init) => {
      if (
        (init?.method ?? "GET").toUpperCase() === "POST" &&
        String(input).includes("/sync/") &&
        denyNextPost
      ) {
        denyNextPost = false;
        // Revoke the server-side grant before the retry reaches the backend.
        mock.principal.canRetrySync = false;
      }
      return base(input, init);
    });
    const { queryClient } = renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    const retryButton = within(failedRow).getByRole("button", { name: "Retry" });
    expect(retryButton).not.toBeDisabled();
    fireEvent.click(retryButton);

    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Retry without permission" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(within(dialog).getByRole("alert")).toHaveTextContent(
        "You do not have permission for this operation.",
      );
    });
    expect(within(dialog).getByText(/denied and audited/)).toBeInTheDocument();

    // The 403 advances the permission version and re-requests GET /sync; the
    // fresh metadata revokes write access and disables the dialog submit.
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
    expect(mock.records.find((r) => r.event_id === MOCK_EVENT_ITERATION_CREATE)?.attempt).toBe(3);
    expect(mock.retryHistory).toHaveLength(0);
    expect(mock.audit).toContainEqual(
      expect.objectContaining({
        action: "sync.retry",
        result: "denied",
        target_id: MOCK_EVENT_ITERATION_CREATE,
        reason_code: "DENIED",
      }),
    );
    const versions = queryClient
      .getQueryCache()
      .getAll()
      .map((query) => query.queryKey)
      .filter((key) => key[0] === "collab" && key[1] === "sync")
      .map((key) => String(key[6]));
    expect(new Set(versions).size).toBeGreaterThanOrEqual(2);

    // Close the denial dialog after the automatic permission refresh; the row
    // action stays disabled from the fresh server metadata.
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    const refreshedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(within(refreshedRow).getByRole("button", { name: "Retry" })).toBeDisabled();

    // Restoring the server grant and refreshing the view re-enables retry and
    // lets the request complete against the same event.
    mock.principal.canRetrySync = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(
        within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
      ).not.toBeDisabled();
    });
    fireEvent.click(
      within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
    );
    const restoredDialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(restoredDialog).getByLabelText("Reason"), {
      target: { value: "Retry after restore" },
    });
    fireEvent.click(within(restoredDialog).getByRole("button", { name: "Retry" }));
    await within(restoredDialog).findByTestId("sync-retry-result");
    expect(mock.retryHistory).toHaveLength(1);
    expect(mock.retryHistory[0]).toMatchObject({
      event_id: MOCK_EVENT_ITERATION_CREATE,
      reason: "Retry after restore",
      attempt: 4,
    });
  });

  it("ignores a late GET /sync response from the previous permission version after a 403 refresh", async () => {
    const mock = new CollabContractMock();
    let getCount = 0;
    let holdNextGet = false;
    let releaseHeldGet: () => void = () => {};
    let heldGet: Promise<void> | null = null;
    let denyNextPost = true;
    const calls = installMock(mock, async (base, input, init) => {
      const method = (init?.method ?? "GET").toUpperCase();
      if (method === "POST" && String(input).includes("/sync/") && denyNextPost) {
        denyNextPost = false;
        mock.principal.canRetrySync = false;
      }
      const response = await base(input, init);
      if (method === "GET" && String(input).includes("/api/collab/v1/sync")) {
        getCount += 1;
        if (holdNextGet && !heldGet) {
          holdNextGet = false;
          heldGet = new Promise<void>((resolve) => {
            releaseHeldGet = resolve;
          });
          await heldGet;
        }
      }
      return response;
    });
    renderPage();

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(within(failedRow).getByRole("button", { name: "Retry" })).not.toBeDisabled();

    // Start a refresh whose response still carries the old allowed permissions.
    holdNextGet = true;
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(getCount).toBeGreaterThanOrEqual(2);
      expect(heldGet).not.toBeNull();
    });

    // A 403 forces a new permission version; the new GET denies writes.
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Retry during stale refresh" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: "Retry" })).toBeDisabled();
    });
    await waitFor(() => {
      expect(getCount).toBeGreaterThanOrEqual(3);
    });

    // Releasing the old version's response must not re-enable the write entry.
    releaseHeldGet();
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(within(dialog).getByRole("button", { name: "Retry" })).toBeDisabled();
    expect(calls.filter((call) => call.method === "POST")).toHaveLength(1);

    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => {
      expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    });
    expect(
      within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
    ).toBeDisabled();
  });

  it("does not leak records across tenants and renders the mapped NOT_FOUND error", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderPage({ tenantId: MOCK_TENANT_B, workspaceId: MOCK_WORKSPACE_B });

    expect(await screen.findByText("The record was not found or is outside your scope.")).toBeInTheDocument();
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_TENANT_B}`)).not.toBeInTheDocument();
    expect(screen.queryByText("tenant B consumer failure")).not.toBeInTheDocument();
    expect(calls[0]?.path).toContain(`tenant_id=${MOCK_TENANT_B}`);
    expect(mock.audit).toContainEqual(
      expect.objectContaining({
        action: "sync.read",
        result: "denied",
        reason_code: "NOT_FOUND",
      }),
    );
  });

  it("cancels and replaces data when the tenant context changes", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), tenantIds: [MOCK_TENANT_A, MOCK_TENANT_B] },
    });
    const calls = installMock(mock);
    const { queryClient, rerender } = renderPage();
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);

    // Re-render the same query client with a different tenant/workspace
    // context; cache keys include tenant/workspace so the old list is not reused.
    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage
          {...DEFAULT_PROPS}
          tenantId={MOCK_TENANT_B}
          workspaceId={MOCK_WORKSPACE_B}
        />
      </QueryClientProvider>,
    );
    await screen.findByTestId(`sync-row-${MOCK_EVENT_TENANT_B}`);
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(calls.some((call) => call.path.includes(`tenant_id=${MOCK_TENANT_B}`))).toBe(true);
  });

  it("ignores a late GET /sync response from an older scope and permission version", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), tenantIds: [MOCK_TENANT_A, MOCK_TENANT_B] },
    });
    let releaseOld: () => void = () => {};
    const oldGate = new Promise<void>((resolve) => {
      releaseOld = resolve;
    });
    let holdFirstGet = true;
    const calls = installMock(mock, async (base, input, init) => {
      const response = await base(input, init);
      if (
        holdFirstGet &&
        (init?.method ?? "GET").toUpperCase() === "GET" &&
        String(input).includes(`tenant_id=${MOCK_TENANT_A}`)
      ) {
        holdFirstGet = false;
        await oldGate;
      }
      return response;
    });
    const { queryClient, rerender } = renderPage();
    await waitFor(() => {
      expect(calls.some((call) => call.path.includes(`tenant_id=${MOCK_TENANT_A}`))).toBe(true);
    });

    // The old response (computed while retry was allowed) is still in flight.
    // Switching scope requests fresh permission metadata for the new context.
    mock.principal.canRetrySync = false;
    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage
          {...DEFAULT_PROPS}
          tenantId={MOCK_TENANT_B}
          workspaceId={MOCK_WORKSPACE_B}
        />
      </QueryClientProvider>,
    );
    const tenantBRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_TENANT_B}`);
    expect(within(tenantBRow).getByRole("button", { name: "Retry" })).toBeDisabled();

    releaseOld();
    await waitFor(() => {
      expect(calls.filter((call) => call.path.includes(`tenant_id=${MOCK_TENANT_A}`))).toHaveLength(1);
    });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
    expect(
      within(rowFor(MOCK_EVENT_TENANT_B)).getByRole("button", { name: "Retry" }),
    ).toBeDisabled();
  });

  it("clears selection, dialog and retry state on a user switch and ignores a late 403", async () => {
    const mock = new CollabContractMock();
    let gate: { promise: Promise<void>; release: () => void } | null = null;
    installMock(mock, async (base, input, init) => {
      if ((init?.method ?? "GET").toUpperCase() === "POST" && gate) {
        await gate.promise;
        // The backend denies the old context's retry after the user switched.
        mock.principal.canRetrySync = false;
      }
      return base(input, init);
    });
    const { queryClient, rerender } = renderPage({ userId: "user-a" });

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Details" }));
    await screen.findByTestId("sync-detail");
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Old context retry" },
    });
    let release: () => void = () => {};
    gate = {
      promise: new Promise<void>((resolve) => {
        release = resolve;
      }),
      release: () => release(),
    };
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: /Retrying/ })).toBeDisabled();
    });

    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage {...DEFAULT_PROPS} userId="user-b" />
      </QueryClientProvider>,
    );
    // Selection and dialog are cleared synchronously for the new user.
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    const newRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    expect(within(newRow).getByRole("button", { name: "Retry" })).not.toBeDisabled();

    gate.release();
    gate = null;
    await waitFor(() => {
      expect(
        mock.audit.some((entry) => entry.action === "sync.retry" && entry.result === "denied"),
      ).toBe(true);
    });
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(
      within(rowFor(MOCK_EVENT_ITERATION_CREATE)).getByRole("button", { name: "Retry" }),
    ).not.toBeDisabled();
    expect(
      screen.queryByText(
        "Retrying sync events requires the sync.retry permission, so retry is disabled.",
      ),
    ).not.toBeInTheDocument();
  });

  it("clears retry results on a scope switch and ignores a late 202", async () => {
    const mock = new CollabContractMock({
      principal: { ...defaultMockPrincipal(), tenantIds: [MOCK_TENANT_A, MOCK_TENANT_B] },
    });
    let gate: { promise: Promise<void>; release: () => void } | null = null;
    installMock(mock, async (base, input, init) => {
      if ((init?.method ?? "GET").toUpperCase() === "POST" && gate) {
        await gate.promise;
      }
      return base(input, init);
    });
    const { queryClient, rerender } = renderPage({ userId: "user-a" });

    const failedRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`);
    fireEvent.click(within(failedRow).getByRole("button", { name: "Retry" }));
    const dialog = await screen.findByTestId("sync-retry-dialog");
    fireEvent.change(within(dialog).getByLabelText("Reason"), {
      target: { value: "Late 202 reason" },
    });
    let release: () => void = () => {};
    gate = {
      promise: new Promise<void>((resolve) => {
        release = resolve;
      }),
      release: () => release(),
    };
    fireEvent.click(within(dialog).getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(within(dialog).getByRole("button", { name: /Retrying/ })).toBeDisabled();
    });

    rerender(
      <QueryClientProvider client={queryClient}>
        <CollabSyncPage
          {...DEFAULT_PROPS}
          tenantId={MOCK_TENANT_B}
          workspaceId={MOCK_WORKSPACE_B}
          userId="user-a"
        />
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    const newRow = await screen.findByTestId(`sync-row-${MOCK_EVENT_TENANT_B}`);
    expect(within(newRow).getByText("Failed")).toBeInTheDocument();

    gate.release();
    gate = null;
    await waitFor(() => {
      expect(mock.retryHistory).toHaveLength(1);
    });
    await new Promise((resolve) => setTimeout(resolve, 0));
    // The late 202 from the old context must not select a record or carry a
    // retry result into the new context.
    expect(screen.queryByTestId("sync-detail")).not.toBeInTheDocument();
    expect(screen.queryByTestId("sync-detail-retry-result")).not.toBeInTheDocument();
    expect(within(rowFor(MOCK_EVENT_TENANT_B)).getByText("Failed")).toBeInTheDocument();
    expect(screen.queryByTestId("sync-retry-dialog")).not.toBeInTheDocument();
  });
});

describe("empty, pagination and error states", () => {
  it("shows the empty state when the scope has no records", async () => {
    const mock = new CollabContractMock({ records: [] });
    installMock(mock);
    renderPage();
    expect(await screen.findByText("No sync records")).toBeInTheDocument();
  });

  it("loads subsequent pages with the returned cursor", async () => {
    const mock = new CollabContractMock();
    const calls = installMock(mock);
    renderPage({ pageSize: 2 });

    await screen.findByTestId(`sync-row-${MOCK_EVENT_RELEASE_ARCHIVE}`);
    expect(screen.getAllByTestId(/^sync-row-/)).toHaveLength(2);
    const loadMore = screen.getByRole("button", { name: "Load more" });
    fireEvent.click(loadMore);
    await waitFor(() => {
      expect(screen.getAllByTestId(/^sync-row-/)).toHaveLength(4);
    });
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => {
      expect(screen.getAllByTestId(/^sync-row-/)).toHaveLength(6);
    });
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
    const listCalls = calls.filter((call) => call.method === "GET");
    expect(listCalls).toHaveLength(3);
    expect(listCalls[0]?.path).toContain("limit=2");
    expect(listCalls[1]?.path).toContain("cursor=");
  });

  it("shows a mapped network error and recovers on retry", async () => {
    const mock = new CollabContractMock();
    let failFirst = true;
    installMock(mock, async (base, input, init) => {
      if (failFirst) {
        failFirst = false;
        throw new TypeError("Failed to fetch");
      }
      return base(input, init);
    });
    renderPage();

    expect(await screen.findByText("Network error. Check your connection and try again.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).toBeInTheDocument();
  });

  it("renders no rows for a filter that matches nothing (client-side filter path covered via mock)", async () => {
    const mock = new CollabContractMock({
      records: syncMockFixture().filter((record: MockSyncRecord) => record.status === "success"),
    });
    installMock(mock);
    renderPage();
    await screen.findByTestId(`sync-row-${MOCK_EVENT_ITERATION_CHANGE}`);
    expect(screen.queryByTestId(`sync-row-${MOCK_EVENT_ITERATION_CREATE}`)).not.toBeInTheDocument();
  });
});
