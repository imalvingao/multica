import type { ReactElement } from "react";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { ApiError } from "@multica/core/api/errors";
import {
  SplitError,
  createMockSplitClient,
  createSplitClient,
  type MockSplitClient,
  type SplitClient,
  type SplitProgress,
  type SplitTrace,
  type SplitTraceNode,
} from "@multica/core/collab/split";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { SplitClientProvider } from "./context";
import { SplitRequirementDevStatus } from "./split-requirement-dev-status";
import {
  createSplitQueryClient,
  makeNavigationAdapter,
  renderWithSplit,
  TENANT_ID,
  WORKSPACE_ID,
  WORKSPACE_SLUG,
} from "./test-utils";

function node(patch: Partial<SplitTraceNode>): SplitTraceNode {
  return {
    kind: "epic",
    id: "node-1",
    code: null,
    title: null,
    rev: null,
    status: null,
    url: null,
    ...patch,
  };
}

function traceWith(progress: SplitProgress | null, nodes: SplitTraceNode[] = []): SplitTrace {
  return { nodes, edges: [], progress, next_cursor: null };
}

function renderWithRealClient(ui: ReactElement, client: SplitClient) {
  const queryClient = createSplitQueryClient();
  const navigation = makeNavigationAdapter();
  const result = renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <SplitClientProvider client={client}>
        <WorkspaceSlugProvider slug={WORKSPACE_SLUG}>
          <NavigationProvider value={navigation}>{ui}</NavigationProvider>
        </WorkspaceSlugProvider>
      </SplitClientProvider>
    </QueryClientProvider>,
  );
  return { ...result, queryClient, navigation };
}

const LINKED_NODES: SplitTraceNode[] = [
  node({
    kind: "epic",
    id: "epic-1",
    code: "EP-1",
    title: "Epic one",
    status: "active",
    url: "/acme/collab/epics/epic-1",
  }),
  node({
    kind: "story",
    id: "story-1",
    code: "ST-1",
    title: "Story one",
    status: "in_progress",
    url: "/acme/collab/stories/story-1",
  }),
  node({
    kind: "issue",
    id: "issue-secret",
    code: "ACM-77",
    title: "Main issue",
    status: "todo",
    url: "/acme/issues/ACM-77",
  }),
];

describe("SplitRequirementDevStatus read-only summary", () => {
  it("shows the requirement flow state separately from the mapped development status, sync time and status", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith(
        {
          value: "in_progress",
          updated_at: "2026-12-31T08:00:00Z",
          sync_status: "ok",
        },
        LINKED_NODES,
      ),
    );
    const { container } = renderWithSplit(
      <SplitRequirementDevStatus
        requirementId="req-1"
        flowState="in_development"
        projectId="proj-1"
      />,
      { client },
    );
    const section = await screen.findByTestId("split-dev-status");
    expect(screen.getByTestId("split-flow-state")).toHaveTextContent(
      "In development",
    );
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent(
      "In progress",
    );
    expect(screen.getByTestId("split-sync-updated").textContent).toMatch(/2026/);
    expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Synced");
    expect(section).toHaveAttribute("data-sync-status", "synced");
    expect(screen.getByText("Read only")).toBeInTheDocument();
    expect(screen.queryByTestId("split-sync-retry")).toBeNull();
    expect(screen.queryByTestId("split-dev-status-empty")).toBeNull();

    const linked = within(screen.getByTestId("split-linked-items"));
    expect(linked.getByTestId("split-run-node-epic")).toHaveTextContent("EP-1 · Epic one");
    expect(linked.getByTestId("split-run-node-story")).toHaveTextContent("ST-1 · Story one");
    expect(linked.queryByTestId("split-run-node-issue")).toBeNull();
    expect(container.textContent).not.toContain("ACM-77");

    const traceCall = client.mock.calls.find((call) => call.method === "getTrace")!;
    expect(traceCall.args[0]).toMatchObject({
      kind: "requirement",
      id: "req-1",
      scope: {
        scope_kind: "workspace",
        tenant_id: TENANT_ID,
        workspace_id: WORKSPACE_ID,
        project_id: "proj-1",
      },
    });
    expect(
      client.mock.calls.some(
        (call) =>
          call.method !== "getTrace" &&
          call.method !== "getOptions" &&
          call.method !== "getPolicy",
      ),
    ).toBe(false);
  });

  it("queues a retry for a failed sync event and refreshes the trace", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "in_progress",
        updated_at: "2026-12-31T08:00:00Z",
        sync_status: "failed",
        event_id: "evt-9",
      }),
    );
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    const retry = await screen.findByTestId("split-sync-retry");
    expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Sync failed");
    await user.click(retry);

    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "retryEvent")).toBe(true);
    });
    const retryCall = client.mock.calls.find((call) => call.method === "retryEvent")!;
    expect(retryCall.args[0]).toBe("evt-9");
    expect(await screen.findByTestId("split-sync-retried")).toHaveTextContent(
      "Retry queued. The status will refresh shortly.",
    );
    await waitFor(() => {
      expect(
        client.mock.calls.filter((call) => call.method === "getTrace").length,
      ).toBeGreaterThanOrEqual(2);
    });
  });

  it("shows a permission message when retry is forbidden", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "in_progress",
        updated_at: "2026-12-31T08:00:00Z",
        sync_status: "failed",
        event_id: "evt-9",
      }),
    );
    client.mock.failNext("retryEvent", {
      code: "DENIED",
      message: "Caller lacks retry permission",
      status: 403,
      retryable: false,
    });
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    await user.click(await screen.findByTestId("split-sync-retry"));
    expect(await screen.findByTestId("split-sync-retry-error")).toHaveTextContent(
      "You do not have permission to retry this sync.",
    );
    expect(screen.queryByTestId("split-sync-retried")).toBeNull();
  });

  it("hides retry when a failed status carries no event id", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "in_progress",
        updated_at: "2026-12-31T08:00:00Z",
        sync_status: "failed",
        event_id: null,
      }),
    );
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    await screen.findByTestId("split-dev-status");
    expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Sync failed");
    expect(screen.queryByTestId("split-sync-retry")).toBeNull();
  });

  it("marks a disabled mapping as sync off and keeps the previous status", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "blocked",
        updated_at: "2026-12-31T08:00:00Z",
        sync_status: "disabled",
      }),
    );
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    await screen.findByTestId("split-dev-status");
    expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Sync off");
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent("Blocked");
    expect(screen.getByTestId("split-sync-disabled")).toHaveTextContent(
      "Split status sync is disabled for this template. Linked items will not update the development status.",
    );
    expect(screen.queryByTestId("split-sync-retry")).toBeNull();
  });

  it("renders an empty state when no progress has been reported and keeps the flow state", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", traceWith(null));
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="reviewing" />,
      { client },
    );
    await screen.findByTestId("split-dev-status");
    expect(screen.getByTestId("split-flow-state")).toHaveTextContent("In review");
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent("—");
    expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Not synced");
    expect(screen.getByTestId("split-dev-status-empty")).toHaveTextContent(
      "No development status yet",
    );
    expect(screen.getByTestId("split-linked-items")).toHaveTextContent(
      "No linked epics or stories yet.",
    );
  });

  it("hides the whole summary when the trace is unreadable", async () => {
    const client = createMockSplitClient();
    client.mock.failNext("getTrace", {
      code: "FORBIDDEN",
      message: "Requirement req-secret is not visible",
      status: 403,
    });
    const { container } = renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-secret" flowState="in_development" />,
      { client },
    );
    await waitFor(() => {
      expect(client.mock.calls.some((call) => call.method === "getTrace")).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-dev-status")).toBeNull();
    });
    expect(container.textContent).not.toContain("req-secret");
    expect(container.textContent).not.toContain("In development");
  });

  it("localizes status values in zh-Hans", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "done",
        updated_at: "2026-12-31T08:00:00Z",
        sync_status: "ok",
      }),
    );
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client, locale: "zh-Hans" },
    );
    await screen.findByTestId("split-dev-status");
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent("已完成");
    expect(screen.getByTestId("split-sync-status")).toHaveTextContent("已同步");
    expect(screen.getByText("研发状态", { selector: "dt" })).toBeInTheDocument();
    expect(screen.getByText("研发状态", { selector: '[data-slot="card-title"]' })).toBeInTheDocument();
  });
});

describe("SplitRequirementDevStatus failure entry, retry keys and refresh", () => {
  const failedProgress = (eventId: string | null = "evt-9"): SplitProgress => ({
    value: "in_progress",
    updated_at: "2026-12-31T08:00:00Z",
    sync_status: "failed",
    event_id: eventId,
  });

  it("shows a failed-sync entry with the event id and exposes it through data attributes", async () => {
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", traceWith(failedProgress("evt-9")));
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    const failed = await screen.findByTestId("split-sync-failed");
    expect(failed).toHaveAttribute("data-event-id", "evt-9");
    expect(screen.getByTestId("split-sync-failed-event")).toHaveTextContent(
      "Failed event: evt-9",
    );
    expect(screen.queryByTestId("split-sync-pending")).toBeNull();
  });

  it("reuses one idempotency key per event across clicks and clears it on success or event change", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", traceWith(failedProgress("evt-9")));
    client.mock.failNext("retryEvent", {
      code: "DENIED",
      message: "not allowed",
      status: 403,
      retryable: false,
    });
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    const retry = await screen.findByTestId("split-sync-retry");
    await user.click(retry);
    await screen.findByTestId("split-sync-retry-error");
    await user.click(retry);
    await screen.findByTestId("split-sync-retried");

    const keys = client.mock.calls
      .filter((call) => call.method === "retryEvent")
      .map((call) => (call.args[1] as { idempotencyKey?: string }).idempotencyKey);
    expect(keys).toHaveLength(2);
    expect(keys[0]).toBeTruthy();
    expect(keys[1]).toBe(keys[0]);

    // A new failing event gets a fresh key instead of replaying the old one.
    client.mock.setTrace("requirement", "req-1", traceWith(failedProgress("evt-10")));
    await user.click(screen.getByTestId("split-sync-refresh"));
    await waitFor(() => {
      expect(screen.getByTestId("split-sync-failed")).toHaveAttribute(
        "data-event-id",
        "evt-10",
      );
    });
    await user.click(screen.getByTestId("split-sync-retry"));
    await waitFor(() => {
      const all = client.mock.calls
        .filter((call) => call.method === "retryEvent")
        .map((call) => (call.args[1] as { idempotencyKey?: string }).idempotencyKey);
      expect(all).toHaveLength(3);
      expect(all[2]).not.toBe(all[0]);
    });
  });

  it("retries transient 429/503 with backoff and the same key", async () => {
    const user = userEvent.setup();
    const base = createMockSplitClient();
    base.mock.setTrace("requirement", "req-1", traceWith(failedProgress("evt-9")));
    const attempts: Array<{ eventId: string; key?: string }> = [];
    const client: MockSplitClient = {
      ...base,
      async retryEvent(eventId, options) {
        attempts.push({ eventId, key: options?.idempotencyKey });
        if (attempts.length === 1) {
          throw new SplitError({
            code: "RATE_LIMITED",
            message: "slow down",
            status: 429,
            retryable: true,
          });
        }
        if (attempts.length === 2) {
          throw new SplitError({
            code: "PORT_UNAVAILABLE",
            message: "starting",
            status: 503,
            retryable: true,
          });
        }
        return base.retryEvent(eventId, options);
      },
    };
    const waits: number[] = [];
    renderWithSplit(
      <SplitRequirementDevStatus
        requirementId="req-1"
        flowState="in_development"
        retryWait={async (ms) => {
          waits.push(ms);
        }}
      />,
      { client },
    );
    await user.click(await screen.findByTestId("split-sync-retry"));
    await screen.findByTestId("split-sync-retried");
    expect(attempts).toHaveLength(3);
    expect(new Set(attempts.map((attempt) => attempt.key)).size).toBe(1);
    expect(attempts.every((attempt) => attempt.eventId === "evt-9")).toBe(true);
    expect(waits).toEqual([1000, 2000]);
  });

  it("refetches the trace on demand and shows the refreshed status", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setTrace("requirement", "req-1", traceWith(failedProgress("evt-9")));
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client },
    );
    await screen.findByTestId("split-sync-failed");
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "done",
        updated_at: "2026-12-31T09:10:00Z",
        sync_status: "ok",
      }),
    );
    await user.click(screen.getByTestId("split-sync-refresh"));
    await waitFor(() => {
      expect(screen.getByTestId("split-sync-status")).toHaveTextContent("Synced");
    });
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent("Done");
    expect(screen.queryByTestId("split-sync-failed")).toBeNull();
    expect(
      client.mock.calls.filter((call) => call.method === "getTrace").length,
    ).toBeGreaterThanOrEqual(2);
  });

  it("shows pending progress and reports recovery once it becomes visible, refreshing collab caches", async () => {
    const user = userEvent.setup();
    const client = createMockSplitClient();
    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "in_progress",
        updated_at: "2026-12-31T08:00:00Z",
        sync_status: "pending",
        event_id: "evt-1",
      }),
    );
    const queryClient = createSplitQueryClient();
    queryClient.setQueryData(["collab", "t10", "requirements"], ["req-1"]);
    queryClient.setQueryData(["issues", "ACM-1"], { id: "ACM-1" });
    renderWithSplit(
      <SplitRequirementDevStatus requirementId="req-1" flowState="in_development" />,
      { client, queryClient },
    );
    await screen.findByTestId("split-dev-status");
    expect(screen.getByTestId("split-sync-pending")).toHaveTextContent(
      "The development status is updating. It normally becomes visible within 30 seconds.",
    );
    expect(screen.queryByTestId("split-sync-recovered")).toBeNull();

    client.mock.setTrace(
      "requirement",
      "req-1",
      traceWith({
        value: "done",
        updated_at: "2026-12-31T09:10:00Z",
        sync_status: "ok",
        event_id: "evt-1",
      }),
    );
    await user.click(screen.getByTestId("split-sync-refresh"));
    expect(await screen.findByTestId("split-sync-recovered")).toHaveTextContent(
      "Sync recovered. The development status is now up to date.",
    );
    expect(screen.getByTestId("split-dev-status-value")).toHaveTextContent("Done");
    expect(screen.queryByTestId("split-sync-pending")).toBeNull();
    expect(
      queryClient.getQueryState(["collab", "t10", "requirements"])?.isInvalidated,
    ).toBe(true);
    expect(queryClient.getQueryState(["issues", "ACM-1"])?.isInvalidated).toBe(true);
  });
});

describe("SplitRequirementDevStatus over the split.v1 contract", () => {
  it("reads the trace and retries a failed event without touching the requirement", async () => {
    const user = userEvent.setup();
    let progress: SplitProgress = {
      value: "in_progress",
      updated_at: "2026-12-31T08:00:00Z",
      sync_status: "failed",
      event_id: "evt-1",
    };
    const request = vi.fn(async (url: string, init?: RequestInit) => {
      if (url.includes("/events/evt-1/retry")) {
        expect(init?.method).toBe("POST");
        progress = {
          value: "in_progress",
          updated_at: "2026-12-31T08:05:00Z",
          sync_status: "pending",
        };
        return { event_id: "evt-1", status: "queued" };
      }
      expect(url).toMatch(/\/api\/collab\/v1\/split\/trace\?/);
      return traceWith(progress, LINKED_NODES);
    });
    const client = createSplitClient({ request });
    renderWithRealClient(
      <SplitRequirementDevStatus
        requirementId="req-1"
        flowState="in_development"
        projectId="proj-1"
      />,
      client,
    );
    await user.click(await screen.findByTestId("split-sync-retry"));
    expect(await screen.findByTestId("split-sync-retried")).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByTestId("split-sync-status")).toHaveTextContent(
        "Pending sync",
      );
    });

    const traceCall = request.mock.calls.find(([url]) => String(url).includes("/split/trace"))!;
    const params = new URL(String(traceCall[0]), "https://app.test").searchParams;
    expect(params.get("kind")).toBe("requirement");
    expect(params.get("id")).toBe("req-1");
    expect(params.get("scope_kind")).toBe("workspace");
    expect(params.get("tenant_id")).toBe(TENANT_ID);
    expect(params.get("workspace_id")).toBe(WORKSPACE_ID);
    expect(params.get("project_id")).toBe("proj-1");

    const retryCall = request.mock.calls.find(([url]) =>
      String(url).includes("/split/events/evt-1/retry"),
    )!;
    const retryInit = retryCall[1] as RequestInit;
    const headers = retryInit.headers as Record<string, string>;
    expect(headers["Idempotency-Key"]).toBeTruthy();
    expect(JSON.parse(String(retryInit.body))).toEqual({});

    // Only trace reads and the explicit retry POST were issued; nothing writes
    // requirement state, baselines or acceptance fields.
    for (const [url, init] of request.mock.calls as Array<[string, RequestInit | undefined]>) {
      if ((init?.method ?? "GET") === "GET") {
        expect(url).toContain("/api/collab/v1/split/trace");
      } else {
        expect(url).toContain("/api/collab/v1/split/events/evt-1/retry");
      }
    }
  });

  it("hides the summary on a 404 trace through the real client", async () => {
    const request = vi.fn(async () => {
      throw new ApiError("Not found", 404, "Not Found", {
        code: "NOT_FOUND",
        message: "Requirement req-secret not found",
      });
    });
    const client = createSplitClient({ request });
    const { container } = renderWithRealClient(
      <SplitRequirementDevStatus requirementId="req-secret" flowState="in_development" />,
      client,
    );
    await waitFor(() => {
      expect(request).toHaveBeenCalledTimes(1);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-dev-status")).toBeNull();
    });
    expect(container.textContent).not.toContain("req-secret");
  });
});
