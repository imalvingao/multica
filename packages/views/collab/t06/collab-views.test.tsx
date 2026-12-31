import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api/errors";
import {
  CONTRACT_AGENT_ID,
  CONTRACT_AUDIT_LIST_WIRE,
  CONTRACT_BASELINE_ID,
  CONTRACT_CONTEXT_SAMPLE,
  CONTRACT_FILE_ID,
  CONTRACT_EVENT_SAMPLES,
  CONTRACT_FAILURE_EVENT_LIST_WIRE,
  CONTRACT_HANDOVER_ID,
  CONTRACT_ITERATION_ID,
  CONTRACT_PROJECT_ID,
  CONTRACT_RELEASE_ID,
  CONTRACT_REQUIREMENT_ID,
  CONTRACT_STORY_ID,
  CONTRACT_TASK_ID,
  CONTRACT_TENANT_ID,
  CONTRACT_WORKSPACE_ID,
  EMPTY_HISTORY_FILTERS,
  type CollabAuditList,
  type CollabEvent,
} from "@multica/core/collab/t06";
import { setCurrentTenantId } from "@multica/core/tenant/store";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";

const api = vi.hoisted(() => ({
  listEvents: vi.fn(),
  exportEventsCsv: vi.fn(),
  listAudit: vi.fn(),
  exportAuditCsv: vi.fn(),
  getContext: vi.fn(),
}));

const saveBlobMock = vi.hoisted(() => vi.fn((_blob: Blob, _filename: string) => true));

const pickerFixtures = vi.hoisted(() => ({
  options: [
    {
      kind: "requirement",
      id: "11111111-1111-4111-8111-111111111111",
      label: "Checkout requirement",
    },
    { kind: "agent", id: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", label: "Agent Runner" },
    {
      kind: "context_task",
      id: "ffffffff-ffff-4fff-8fff-ffffffffffff",
      label: "Context task",
    },
    {
      kind: "context_task",
      id: "11111111-1111-4111-8111-111111111111",
      label: "Context task alt",
    },
  ] as Array<{ kind: string; id: string; label: string }>,
}));

vi.mock("@multica/core/collab/pickers", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/pickers")>();
  return {
    ...actual,
    loadPickerPage: async (kind: string, input: { q?: string | null }) => {
      const q = (input.q ?? "").trim().toLowerCase();
      const items = pickerFixtures.options.filter(
        (item) =>
          item.kind === kind &&
          (!q ||
            item.label.toLowerCase().includes(q) ||
            item.id.toLowerCase().includes(q)),
      );
      return { items, nextCursor: null };
    },
    resolvePickerOption: async (kind: string, id: string) =>
      pickerFixtures.options.find(
        (item) => item.kind === kind && item.id.toLowerCase() === id.toLowerCase(),
      ) ?? null,
  };
});

vi.mock("@multica/core/collab/t06/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/collab/t06/api")>();
  return { ...actual, collabApi: api };
});

vi.mock("./shared", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./shared")>();
  return { ...actual, saveBlob: saveBlobMock };
});

import { CollabAuditView } from "./audit-view";
import { CollabContextView } from "./context-view";
import { CollabHistoryView } from "./history-view";

const WS = CONTRACT_WORKSPACE_ID;
const PROJECT = CONTRACT_PROJECT_ID;
const TENANT = CONTRACT_TENANT_ID;

async function pickEntity(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  optionName: RegExp | string,
) {
  await user.click(trigger);
  await user.click(await screen.findByRole("option", { name: optionName }));
}

function renderView(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

function renderViewWithSearch(ui: React.ReactElement, search: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const adapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/t13b-demo/collab",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (path: string) => path,
  };
  return renderWithI18n(
    <NavigationProvider value={adapter}>
      <QueryClientProvider client={qc}>{ui}</QueryClientProvider>
    </NavigationProvider>,
  );
}

function failureTypeEvents() {
  const timestamp = "2027-01-05T10:00:00Z";
  return {
    syncFailed: {
      ...CONTRACT_EVENT_SAMPLES[0]!,
      event_id: "66666666-6666-4666-8666-666666666701",
      stream_id: `iteration:${CONTRACT_ITERATION_ID}`,
      seq: 21,
      type: "sync.failed",
      actor: { type: "system" as const, id: null, task_id: null },
      occurred_at: timestamp,
      payload: { sync_status: "failed", failure_reason: "execution projection unavailable" },
    },
    agentFailed: {
      ...CONTRACT_EVENT_SAMPLES[0]!,
      event_id: "66666666-6666-4666-8666-666666666702",
      stream_id: `story:${CONTRACT_STORY_ID}`,
      seq: 22,
      type: "agent.failed",
      actor: { type: "agent" as const, id: CONTRACT_AGENT_ID, task_id: CONTRACT_TASK_ID },
      occurred_at: "2027-01-05T11:00:00Z",
      payload: { failure_kind: "agent_failed", reason: "agent run failed", retryable: false },
    },
    mergeChanged: {
      ...CONTRACT_EVENT_SAMPLES[0]!,
      event_id: "66666666-6666-4666-8666-666666666703",
      stream_id: `release:${CONTRACT_RELEASE_ID}`,
      seq: 23,
      type: "delivery.merge.changed",
      occurred_at: "2027-01-05T12:00:00Z",
      payload: { status: "merged" },
    },
  };
}

function apiError(status: number, code: string, traceId = "trace-err-1", retryable = false) {
  return new ApiError(code, status, code, {
    code,
    message: code,
    trace_id: traceId,
    retryable,
  });
}

function eventList(
  items: CollabEvent[] = CONTRACT_EVENT_SAMPLES,
  nextCursor: string | null = null,
) {
  return { items, next_cursor: nextCursor, trace_id: "7d1f1a7c2f4e4a9c" };
}

async function chooseOption(name: string, optionName: string) {
  const user = userEvent.setup();
  await user.click(screen.getByRole("combobox", { name }));
  await user.click(await screen.findByRole("option", { name: optionName }));
}

beforeEach(() => {
  setCurrentTenantId(TENANT);
  api.listEvents.mockReset().mockResolvedValue(eventList());
  api.exportEventsCsv.mockReset().mockResolvedValue({
    blob: new Blob(["event_id,type\n"], { type: "text/csv" }),
    truncated: false,
    traceId: "trace-export-1",
  });
  api.listAudit.mockReset().mockResolvedValue(CONTRACT_AUDIT_LIST_WIRE);
  api.exportAuditCsv.mockReset().mockResolvedValue({
    blob: new Blob(["id,action\n"], { type: "text/csv" }),
    truncated: false,
    traceId: "trace-audit-export-1",
  });
  api.getContext.mockReset().mockResolvedValue(CONTRACT_CONTEXT_SAMPLE);
  saveBlobMock.mockReset().mockReturnValue(true);
});

afterEach(() => {
  cleanup();
  setCurrentTenantId(null);
  vi.clearAllMocks();
});

describe("T-13-C01@13b-M timeline view: shared immutable history, actors, refs and evidence", () => {
  it("renders all seven contract event types with actor, source, time, sequence, entity and read-only detail", async () => {
    const { container } = renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));

    expect(screen.getByText("Shared change history")).toBeInTheDocument();
    expect(screen.getAllByText("Read-only timeline").length).toBeGreaterThan(0);
    expect(screen.getByText(/Events are immutable/)).toBeInTheDocument();

    for (const label of [
      "Baseline confirmed",
      "Handover accepted",
      "Iteration changed",
      "Release changed",
      "Delivery progress changed",
      "Acceptance changed",
      "Merge status changed",
    ]) {
      expect(screen.getAllByText(label).length).toBeGreaterThan(0);
    }
    const timelineItems = screen.getAllByTestId("collab-timeline-item");
    expect(timelineItems.filter((item) => within(item).queryByText("Demand"))).toHaveLength(4);
    expect(timelineItems.filter((item) => within(item).queryByText("Execution"))).toHaveLength(3);
    expect(timelineItems.filter((item) => within(item).queryByText("Human")).length).toBeGreaterThanOrEqual(5);
    expect(timelineItems.filter((item) => within(item).queryByText("Agent")).length).toBeGreaterThanOrEqual(2);
    expect(container.querySelectorAll("time[datetime]").length).toBeGreaterThanOrEqual(7);
    expect(screen.getByText("#12")).toBeInTheDocument();
    expect(screen.getByText("#7")).toBeInTheDocument();

    // The newest event is selected automatically and rendered read-only.
    const detail = await screen.findByTestId("collab-event-detail");
    expect(within(detail).getAllByText("Merge status changed").length).toBeGreaterThan(0);
    expect(within(detail).getByText("66666666-6666-4666-8666-666666666676")).toBeInTheDocument();
    expect(within(detail).getByText("delivery.merge.changed")).toBeInTheDocument();
    expect(within(detail).getByText(`release:${CONTRACT_RELEASE_ID}`)).toBeInTheDocument();
    expect(within(detail).getByText("7d1f1a7c2f4e4a9c")).toBeInTheDocument();
    expect(within(detail).getByText("v0.1")).toBeInTheDocument();
    expect(within(detail).getAllByText("4b825dc642cb6eb9a060e54bf8d69288fbee4904").length).toBeGreaterThan(0);
    expect(within(detail).getByText(/cannot be edited or deleted/)).toBeInTheDocument();
    expect(within(detail).getByText(/append a new event/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /edit|delete|remove/i })).toBeNull();
  });

  it("switches detail when selecting another event and shows before/after, refs and evidence", async () => {
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));

    const baselineItem = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryByText("Baseline confirmed"));
    expect(baselineItem).toBeTruthy();
    fireEvent.click(baselineItem!);

    const detail = await screen.findByTestId("collab-event-detail");
    await waitFor(() =>
      expect(within(detail).getByText("66666666-6666-4666-8666-666666666666")).toBeInTheDocument(),
    );
    expect(within(detail).getByText("demand.baseline.confirmed")).toBeInTheDocument();
    expect(within(detail).getByText(`requirement:${CONTRACT_REQUIREMENT_ID}`)).toBeInTheDocument();
    expect(within(detail).getByText("Add audit export")).toBeInTheDocument();
    expect(within(detail).getByText("Signed baseline record")).toBeInTheDocument();
    expect(within(detail).getAllByText(/Stage output passes review/).length).toBeGreaterThan(0);
    expect(within(detail).getByText("stage_acceptance")).toBeInTheDocument();
    expect(within(detail).getAllByText(CONTRACT_BASELINE_ID).length).toBeGreaterThan(0);
    expect(within(detail).getAllByText(/Audit export completes within the agreed SLA/).length).toBeGreaterThan(0);
    expect(baselineItem).toHaveAttribute("aria-pressed", "true");

    const handoverItem = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryByText("Handover accepted"));
    fireEvent.click(handoverItem!);
    await waitFor(() =>
      expect(
        within(screen.getByTestId("collab-event-detail")).getByText("handover.accepted"),
      ).toBeInTheDocument(),
    );
    const handoverDetail = screen.getByTestId("collab-event-detail");
    expect(within(handoverDetail).getByText("handing_over")).toBeInTheDocument();
    expect(within(handoverDetail).getByText("in_development")).toBeInTheDocument();
    expect(within(handoverDetail).getByText(CONTRACT_HANDOVER_ID)).toBeInTheDocument();
    expect(within(handoverDetail).getByText("Handover confirmation")).toBeInTheDocument();
  });

  it("selects the event named by the event query parameter or initialEventId", async () => {
    const linkedEventId = "66666666-6666-4666-8666-666666666666";
    const { unmount } = renderViewWithSearch(
      <CollabHistoryView workspaceId={WS} projectId={PROJECT} />,
      `event=${linkedEventId}`,
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));
    const detail = await screen.findByTestId("collab-event-detail");
    expect(within(detail).getByText("demand.baseline.confirmed")).toBeInTheDocument();
    expect(within(detail).getAllByText(linkedEventId).length).toBeGreaterThan(0);
    const selectedItem = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryByText("Baseline confirmed"));
    expect(selectedItem).toHaveAttribute("aria-pressed", "true");
    unmount();

    renderView(
      <CollabHistoryView workspaceId={WS} projectId={PROJECT} initialEventId={linkedEventId} />,
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));
    const propDetail = await screen.findByTestId("collab-event-detail");
    expect(within(propDetail).getByText("demand.baseline.confirmed")).toBeInTheDocument();
  });

  it("shows a loading state and localized read-only error states with trace ids", async () => {
    let resolve!: (value: ReturnType<typeof eventList>) => void;
    api.listEvents.mockReturnValueOnce(
      new Promise<ReturnType<typeof eventList>>((res) => {
        resolve = res;
      }),
    );
    renderView(<CollabHistoryView workspaceId={WS} />);
    expect(await screen.findByRole("status")).toHaveTextContent("Loading events");
    await act(async () => resolve(eventList(CONTRACT_EVENT_SAMPLES.slice(0, 1))));
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(1));
    cleanup();

    api.listEvents.mockRejectedValueOnce(apiError(403, "DENIED", "trace-denied"));
    renderView(<CollabHistoryView workspaceId={WS} />);
    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to view this content.")).toBeInTheDocument();
    expect(screen.getByText("trace-denied")).toBeInTheDocument();
    cleanup();

    api.listEvents.mockRejectedValueOnce(apiError(404, "NOT_FOUND", "trace-hidden"));
    renderView(<CollabHistoryView workspaceId={WS} />);
    expect(await screen.findByText("Not available")).toBeInTheDocument();
    expect(screen.getByText("This record is unavailable or hidden by permissions.")).toBeInTheDocument();
    expect(screen.getByText("trace-hidden")).toBeInTheDocument();
    cleanup();

    api.listEvents.mockRejectedValueOnce(apiError(409, "REV_CONFLICT", "trace-conflict"));
    renderView(<CollabHistoryView workspaceId={WS} />);
    expect(await screen.findByText("Content changed")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reload" })).toBeInTheDocument();
    expect(screen.getByText("trace-conflict")).toBeInTheDocument();
    cleanup();

    api.listEvents
      .mockRejectedValueOnce(apiError(500, "INTERNAL", "trace-internal", true))
      .mockResolvedValueOnce(eventList(CONTRACT_EVENT_SAMPLES.slice(0, 1)));
    renderView(<CollabHistoryView workspaceId={WS} />);
    expect(await screen.findByText("The server could not complete the request. Retry later.")).toBeInTheDocument();
    expect(screen.getByText("trace-internal")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(1));

    api.listEvents.mockRejectedValueOnce(apiError(401, "UNAUTHENTICATED", "trace-unauth"));
    cleanup();
    renderView(<CollabHistoryView workspaceId={WS} />);
    expect(await screen.findByText("Sign-in required")).toBeInTheDocument();
    expect(screen.getByText("trace-unauth")).toBeInTheDocument();
  });

  it("loads the next page with the cursor and deduplicates overlapping events", async () => {
    const pageOne = CONTRACT_EVENT_SAMPLES.slice(0, 2);
    const extra: CollabEvent = {
      ...CONTRACT_EVENT_SAMPLES[0]!,
      event_id: "66666666-6666-4666-8666-666666666699",
      seq: 20,
      occurred_at: "2027-02-01T00:00:00Z",
    };
    api.listEvents
      .mockResolvedValueOnce(eventList(pageOne, "cursor-page-2"))
      .mockResolvedValueOnce(eventList([pageOne[1]!, extra], null));
    renderView(<CollabHistoryView workspaceId={WS} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));

    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(3));
    expect(api.listEvents).toHaveBeenCalledTimes(2);
    expect(api.listEvents.mock.calls[1]?.[0]).toMatchObject({ cursor: "cursor-page-2" });
    expect(screen.getByTestId("collab-history-count")).toHaveTextContent("3 of 3 loaded events");
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });
});

describe("T-13-C02@13b-M change history filters, audit query and CSV export", () => {
  it("filters timeline events by entity and date range, and clears filters", async () => {
    const user = userEvent.setup();
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));

    await chooseOption("Entity type", "Requirement");
    await pickEntity(user, screen.getByLabelText("Entity ID"), /Checkout requirement/);
    await waitFor(() =>
      expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(4),
    );
    expect(screen.getByTestId("collab-history-count")).toHaveTextContent("4 of 7 loaded events");
    expect(api.listEvents.mock.calls.at(-1)?.[0]).toMatchObject({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
      limit: 50,
    });

    fireEvent.change(screen.getByLabelText("From date"), { target: { value: "2027-01-13" } });
    await waitFor(() => expect(screen.getByText("No events match these filters")).toBeInTheDocument());
    expect(api.listEvents.mock.calls.at(-1)?.[0]).toMatchObject({
      since: "2027-01-13T00:00:00.000Z",
      entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
    });

    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));
    expect(api.listEvents.mock.calls.at(-1)?.[0]).toMatchObject({
      entity: undefined,
      since: undefined,
    });
  });

  it("filters timeline events by source, actor type, actor id, event type and failures-only", async () => {
    const user = userEvent.setup();
    renderView(<CollabHistoryView workspaceId={WS} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));

    await chooseOption("Source", "Execution");
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(3));

    await chooseOption("Actor type", "Agent");
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));

    await pickEntity(user, screen.getByLabelText("Actor ID"), /Agent Runner/);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));

    await chooseOption("Event type", "Merge status changed");
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(1));

    fireEvent.click(screen.getByRole("button", { name: "Failures only" }));
    await waitFor(() => expect(screen.getByText("No events match these filters")).toBeInTheDocument());
    expect(api.listEvents.mock.calls.at(-1)?.[0]).toMatchObject({
      type: "delivery.merge.changed",
      source: "execution",
      actorType: "agent",
      actorId: CONTRACT_AGENT_ID,
    });

    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));
  });

  it("exports the event timeline CSV with the active contract query", async () => {
    renderView(
      <CollabHistoryView
        workspaceId={WS}
        projectId={PROJECT}
        initialFilters={{
          ...EMPTY_HISTORY_FILTERS,
          entityType: "requirement",
          entityId: CONTRACT_REQUIREMENT_ID,
          since: "2026-12-27",
        }}
      />,
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(4));

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    await waitFor(() => expect(saveBlobMock).toHaveBeenCalledTimes(1));
    expect(api.exportEventsCsv).toHaveBeenCalledWith({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      entity: `requirement:${CONTRACT_REQUIREMENT_ID}`,
      type: undefined,
      source: undefined,
      actorType: undefined,
      actorId: undefined,
      since: "2026-12-27T00:00:00.000Z",
      until: undefined,
      limit: 50,
    });
    const [blob, filename] = saveBlobMock.mock.calls[0]!;
    expect(blob).toBeInstanceOf(Blob);
    expect(filename).toMatch(/^collab-events-\d{4}-\d{2}-\d{2}\.csv$/);
    expect(screen.queryByTestId("collab-export-truncated")).toBeNull();
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled();
  });

  it("blocks export when an entity type is selected without a UUID entity ID", async () => {
    renderView(
      <CollabHistoryView
        workspaceId={WS}
        projectId={PROJECT}
        initialFilters={{ ...EMPTY_HISTORY_FILTERS, entityType: "requirement" }}
      />,
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));
    expect(screen.queryByText("Iteration changed")).toBeNull();

    const blocked = screen.getByTestId("collab-export-blocked");
    expect(blocked).toHaveTextContent("Export blocked");
    expect(blocked).toHaveTextContent(/Select an entity type and a valid entity/);
    const exportButton = screen.getByRole("button", { name: "Export CSV" });
    expect(exportButton).toBeDisabled();
    fireEvent.click(exportButton);
    expect(api.exportEventsCsv).not.toHaveBeenCalled();
    expect(saveBlobMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled(),
    );
    expect(screen.queryByTestId("collab-export-blocked")).toBeNull();
  });

  it("blocks export for a non-failure event type combined with failures only", async () => {
    renderView(
      <CollabHistoryView
        workspaceId={WS}
        projectId={PROJECT}
        initialFilters={{
          ...EMPTY_HISTORY_FILTERS,
          eventType: "delivery.merge.changed",
          failuresOnly: true,
        }}
      />,
    );
    await waitFor(() =>
      expect(screen.getByText("No events match these filters")).toBeInTheDocument(),
    );
    const blocked = screen.getByTestId("collab-export-blocked");
    expect(blocked).toHaveTextContent("Export blocked");
    expect(blocked).toHaveTextContent(/not a failure event/);
    const exportButton = screen.getByRole("button", { name: "Export CSV" });
    expect(exportButton).toBeDisabled();
    fireEvent.click(exportButton);
    expect(api.exportEventsCsv).not.toHaveBeenCalled();
    expect(saveBlobMock).not.toHaveBeenCalled();

    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled(),
    );
  });

  it("allows export when failures only is combined with a failure event type", async () => {
    renderView(
      <CollabHistoryView
        workspaceId={WS}
        projectId={PROJECT}
        initialFilters={{
          ...EMPTY_HISTORY_FILTERS,
          eventType: "sync.failed",
          failuresOnly: true,
        }}
      />,
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled(),
    );
    expect(screen.queryByTestId("collab-export-blocked")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    await waitFor(() => expect(api.exportEventsCsv).toHaveBeenCalledTimes(1));
    expect(api.exportEventsCsv.mock.calls[0]?.[0]).toMatchObject({
      type: "sync.failed",
    });
  });

  it("supports comma-separated URL event types with failures-only off", async () => {
    const events = failureTypeEvents();
    api.listEvents.mockResolvedValue(
      eventList([events.syncFailed, events.agentFailed, events.mergeChanged]),
    );
    renderViewWithSearch(
      <CollabHistoryView workspaceId={WS} projectId={PROJECT} />,
      "event_type=sync.failed,agent.failed",
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));
    expect(screen.getByTestId("collab-history-count")).toHaveTextContent("2 of 3 loaded events");
    expect(screen.queryByText("Merge status changed")).toBeNull();
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    await waitFor(() => expect(api.exportEventsCsv).toHaveBeenCalledTimes(1));
    expect(api.exportEventsCsv.mock.calls[0]?.[0]).toMatchObject({
      type: "sync.failed,agent.failed",
    });
    expect(saveBlobMock).toHaveBeenCalledTimes(1);
  });

  it("supports comma-separated URL failure types with failures-only on", async () => {
    const events = failureTypeEvents();
    api.listEvents.mockResolvedValue(
      eventList([events.syncFailed, events.agentFailed, events.mergeChanged]),
    );
    renderViewWithSearch(
      <CollabHistoryView workspaceId={WS} projectId={PROJECT} />,
      "event_type=sync.failed,agent.failed&failures=1",
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));
    expect(screen.queryByTestId("collab-export-blocked")).toBeNull();
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    await waitFor(() => expect(api.exportEventsCsv).toHaveBeenCalledTimes(1));
    expect(api.exportEventsCsv.mock.calls[0]?.[0]).toMatchObject({
      type: "sync.failed,agent.failed",
    });
  });

  it("blocks export when a mixed URL type list is combined with failures-only", async () => {
    const events = failureTypeEvents();
    api.listEvents.mockResolvedValue(
      eventList([events.syncFailed, events.agentFailed, events.mergeChanged]),
    );
    renderViewWithSearch(
      <CollabHistoryView workspaceId={WS} projectId={PROJECT} />,
      "event_type=sync.failed,delivery.merge.changed&failures=1",
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(1));
    expect(screen.getByTestId("collab-export-blocked")).toHaveTextContent(/not a failure event/);
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeDisabled();
    // Failed intersections cannot be represented by CSV export; the page only shows sync.failed.
    expect(screen.getByTestId("collab-history-count")).toHaveTextContent("1 of 3 loaded events");
    expect(api.exportEventsCsv).not.toHaveBeenCalled();
  });

  it("shows the server truncation notice when an event export sets X-Export-Truncated", async () => {
    api.exportEventsCsv.mockResolvedValueOnce({
      blob: new Blob(["event_id,type\n"], { type: "text/csv" }),
      truncated: true,
      traceId: "trace-truncated-events",
    });
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    const notice = await screen.findByTestId("collab-export-truncated");
    expect(notice).toHaveTextContent("Export truncated");
    expect(notice).toHaveTextContent("2,000-row limit");
    expect(notice).toHaveTextContent("trace-truncated-events");
  });

  it("shows a permission-aware error when event export is denied", async () => {
    api.exportEventsCsv.mockRejectedValueOnce(apiError(403, "DENIED", "trace-export-denied"));
    renderView(<CollabHistoryView workspaceId={WS} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(7));

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    expect(
      await screen.findByText("You do not have permission to export the event timeline."),
    ).toBeInTheDocument();
    expect(screen.getByText(/trace-export-denied/)).toBeInTheDocument();
    expect(saveBlobMock).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled();
  });

  it("renders audit rows, metadata detail, filters, pagination and CSV export", async () => {
    api.listAudit
      .mockResolvedValueOnce({ ...CONTRACT_AUDIT_LIST_WIRE, next_cursor: "audit-cursor-2" })
      .mockResolvedValueOnce({
        items: [
          {
            ...CONTRACT_AUDIT_LIST_WIRE.items[0]!,
            id: "a0000000-0000-4000-8000-000000000099",
            action: "handover.accept",
            occurred_at: "2027-01-21T00:00:00Z",
          },
        ],
        next_cursor: null,
        trace_id: "7d1f1a7c2f4e4a9c",
      });
    renderView(<CollabAuditView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(6));
    expect(screen.getByText("Audit log")).toBeInTheDocument();
    expect(screen.getByText("Read-only audit trail")).toBeInTheDocument();
    for (const action of [
      "iteration.transition",
      "template.update",
      "policy.update",
      "sync.retry",
      "audit.export",
      "request.scope",
    ]) {
      expect(screen.getByText(action)).toBeInTheDocument();
    }
    expect(screen.getAllByText("Security")).toHaveLength(1);
    expect(screen.getByText("SYNC_UNAVAILABLE")).toBeInTheDocument();
    expect(screen.getByTestId("collab-audit-count")).toHaveTextContent("6 of 6 loaded records");

    const iterationRow = screen
      .getAllByTestId("collab-audit-row")
      .find((row) => within(row).queryByText("iteration.transition"));
    expect(iterationRow).toBeTruthy();
    fireEvent.click(within(iterationRow!).getByRole("button", { name: "View" }));
    const detail = await screen.findByTestId("collab-audit-detail");
    expect(within(detail).getByText("a0000000-0000-4000-8000-000000000001")).toBeInTheDocument();
    expect(within(detail).getAllByText("req-state-1").length).toBeGreaterThan(0);
    expect(within(detail).getByText(/"from_state": "plan"/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Hide" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(7));
    expect(api.listAudit.mock.calls[1]?.[0]).toMatchObject({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      cursor: "audit-cursor-2",
    });
    expect(screen.getByText("handover.accept")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("filters audit records by result, category, action and date range and exports CSV", async () => {
    renderView(<CollabAuditView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(6));

    await chooseOption("Result", "Failure");
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(1));
    expect(screen.getByText("sync.retry")).toBeInTheDocument();

    await chooseOption("Category", "Collaboration");
    fireEvent.change(screen.getByRole("combobox", { name: "Action" }), { target: { value: "sync" } });
    fireEvent.change(screen.getByLabelText("From date"), { target: { value: "2027-01-05" } });
    fireEvent.change(screen.getByLabelText("To date"), { target: { value: "2027-01-05" } });
    await waitFor(() =>
      expect(api.listAudit.mock.calls.at(-1)?.[0]).toMatchObject({
        category: "collab",
        actionPrefix: "sync",
        result: "failure",
        from: "2027-01-05T00:00:00.000Z",
        to: "2027-01-05T23:59:59.999Z",
        limit: 50,
      }),
    );
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(1));

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    await waitFor(() => expect(saveBlobMock).toHaveBeenCalledTimes(1));
    expect(api.exportAuditCsv).toHaveBeenCalledWith({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      category: "collab",
      action: undefined,
      actionPrefix: "sync",
      actorType: undefined,
      actorId: undefined,
      targetType: undefined,
      targetId: undefined,
      result: "failure",
      reasonCode: undefined,
      from: "2027-01-05T00:00:00.000Z",
      to: "2027-01-05T23:59:59.999Z",
      limit: 50,
    });
    expect(saveBlobMock.mock.calls[0]![1]).toMatch(/^collab-audit-\d{4}-\d{2}-\d{2}\.csv$/);

    fireEvent.click(screen.getAllByRole("button", { name: "Clear filters" })[0]!);
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(6));
    expect(api.listAudit.mock.calls.at(-1)?.[0]).toMatchObject({
      category: undefined,
      actionPrefix: undefined,
      result: undefined,
      from: undefined,
      to: undefined,
    });

    // Local filtering mirrors the server's case-sensitive prefix match.
    fireEvent.change(screen.getByRole("combobox", { name: "Action" }), { target: { value: "SYNC." } });
    await waitFor(() =>
      expect(screen.getByText("No audit records match these filters")).toBeInTheDocument(),
    );
  });

  it("shows the server truncation notice when an audit export is truncated", async () => {
    api.exportAuditCsv.mockResolvedValueOnce({
      blob: new Blob(["id,action\n"], { type: "text/csv" }),
      truncated: true,
      traceId: "trace-truncated-audit",
    });
    renderView(<CollabAuditView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(6));

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    const notice = await screen.findByTestId("collab-export-truncated");
    expect(notice).toHaveTextContent("Export truncated");
    expect(notice).toHaveTextContent("2,000-row limit");
    expect(notice).toHaveTextContent("trace-truncated-audit");
  });
});

describe("T-13-C03@13b-M task context pack and permission-prefiltered display", () => {
  it("loads context for task/as_of, renders all sections, relations and valid-at summary", async () => {
    renderView(
      <CollabContextView
        workspaceId={WS}
        projectId={PROJECT}
        initialTaskId={CONTRACT_TASK_ID}
        initialAsOf="2027-01-08"
      />,
    );
    await waitFor(() => expect(screen.getByText("Context summary")).toBeInTheDocument());
    expect(api.getContext.mock.calls[0]?.[0]).toEqual({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      taskId: CONTRACT_TASK_ID,
      asOf: "2027-01-08T23:59:59.999Z",
    });
    expect(screen.getByText(/Only content the caller is authorized to read/)).toBeInTheDocument();
    expect(screen.getAllByText(CONTRACT_TASK_ID).length).toBeGreaterThan(0);
    expect(screen.getAllByText(CONTRACT_AGENT_ID).length).toBeGreaterThan(0);
    expect(screen.getByText("6 reference(s)")).toBeInTheDocument();
    expect(screen.getByText("2 relation(s)")).toBeInTheDocument();
    expect(screen.getByText("2027-01-08T09:00:00Z")).toBeInTheDocument();

    for (const section of [
      "requirement",
      "solution",
      "acceptance",
      "decision",
      "handover",
      "evidence",
    ]) {
      expect(await screen.findByTestId(`collab-context-section-${section}`)).toBeInTheDocument();
    }
    expect(screen.getByText("Add audit export")).toBeInTheDocument();
    expect(screen.getByText("Export pipeline")).toBeInTheDocument();
    expect(screen.getByText("Stage output passes review")).toBeInTheDocument();
    expect(screen.getByText("Change request approved")).toBeInTheDocument();
    expect(screen.getByText("Handover accepted")).toBeInTheDocument();
    expect(screen.getByText("Signed baseline record")).toBeInTheDocument();
    expect(screen.getByText("implemented_by")).toBeInTheDocument();
    expect(screen.getByText("verified_by")).toBeInTheDocument();
    expect(screen.getAllByText(`requirement:${CONTRACT_REQUIREMENT_ID}`).length).toBeGreaterThan(0);
    expect(screen.getByText(`solution:${CONTRACT_FILE_ID}`)).toBeInTheDocument();
    expect(screen.getAllByText(/rev: 1/).length).toBeGreaterThan(0);
  });

  it("preserves RFC3339 as-of instants from the URL and submitted input", async () => {
    renderView(
      <CollabContextView
        workspaceId={WS}
        projectId={PROJECT}
        initialTaskId={CONTRACT_TASK_ID}
        initialAsOf="2027-01-08T09:00:00Z"
      />,
    );
    await waitFor(() => expect(api.getContext).toHaveBeenCalledTimes(1));
    expect(api.getContext.mock.calls[0]?.[0]).toMatchObject({
      taskId: CONTRACT_TASK_ID,
      asOf: "2027-01-08T09:00:00.000Z",
    });
    const asOfInput = screen.getByLabelText("Valid at");
    expect(asOfInput).toHaveValue("2027-01-08T09:00:00Z");

    fireEvent.change(asOfInput, { target: { value: "2027-01-08T17:00:00Z" } });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));
    await waitFor(() => expect(api.getContext).toHaveBeenCalledTimes(2));
    expect(api.getContext.mock.calls[1]?.[0]).toMatchObject({
      taskId: CONTRACT_TASK_ID,
      asOf: "2027-01-08T17:00:00.000Z",
    });
  });

  it("preserves sub-millisecond RFC3339 as-of instants in the context request", async () => {
    renderView(
      <CollabContextView
        workspaceId={WS}
        projectId={PROJECT}
        initialTaskId={CONTRACT_TASK_ID}
        initialAsOf="2027-01-08T09:00:00.123100Z"
      />,
    );
    await waitFor(() => expect(api.getContext).toHaveBeenCalledTimes(1));
    expect(api.getContext.mock.calls[0]?.[0]).toMatchObject({
      asOf: "2027-01-08T09:00:00.123100Z",
    });
    const asOfInput = screen.getByLabelText("Valid at");
    expect(asOfInput).toHaveValue("2027-01-08T09:00:00.123100Z");

    fireEvent.change(asOfInput, { target: { value: "2027-01-08T09:00:00.123900Z" } });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));
    await waitFor(() => expect(api.getContext).toHaveBeenCalledTimes(2));
    expect(api.getContext.mock.calls[1]?.[0]).toMatchObject({
      asOf: "2027-01-08T09:00:00.123900Z",
    });
  });

  it("prompts for a task id and loads context when the task id and as-of date are submitted", async () => {
    const user = userEvent.setup();
    api.getContext.mockResolvedValueOnce({
      ...CONTRACT_CONTEXT_SAMPLE,
      task_id: "11111111-1111-4111-8111-111111111111",
      valid_at: "2027-01-01T00:00:00Z",
    });
    renderView(<CollabContextView workspaceId={WS} projectId={PROJECT} />);
    expect(await screen.findByText("Select a task")).toBeInTheDocument();
    expect(api.getContext).not.toHaveBeenCalled();

    await pickEntity(
      user,
      screen.getByLabelText("Task ID"),
      /Context task alt/,
    );
    fireEvent.change(screen.getByLabelText("Valid at"), { target: { value: "2027-01-01" } });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));

    await waitFor(() => expect(api.getContext).toHaveBeenCalledTimes(1));
    expect(api.getContext.mock.calls[0]?.[0]).toMatchObject({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      taskId: "11111111-1111-4111-8111-111111111111",
      asOf: "2027-01-01T23:59:59.999Z",
    });
    await waitFor(() => expect(screen.getAllByText("2027-01-01T00:00:00Z").length).toBeGreaterThan(0));
  });

  it("renders empty and permission-denied context states", async () => {
    api.getContext.mockResolvedValueOnce({
      principal: {},
      refs: {},
      relations: [],
      valid_at: null,
      task_id: null,
    });
    renderView(
      <CollabContextView workspaceId={WS} projectId={PROJECT} initialTaskId={CONTRACT_TASK_ID} />,
    );
    expect(await screen.findByText("No context references")).toBeInTheDocument();
    cleanup();

    api.getContext.mockRejectedValueOnce(apiError(403, "DENIED", "trace-context-denied"));
    renderView(
      <CollabContextView workspaceId={WS} projectId={PROJECT} initialTaskId={CONTRACT_TASK_ID} />,
    );
    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(screen.getByText("trace-context-denied")).toBeInTheDocument();
  });
});

describe("T-13-C04@13b-M FDM read sample view reuses tenant scope and displays both sides", () => {
  it("queries events with the full tenant/workspace/project scope and shows demand and execution events", async () => {
    api.listEvents.mockResolvedValue(eventList(CONTRACT_FAILURE_EVENT_LIST_WIRE.items));
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(10));
    expect(api.listEvents.mock.calls[0]?.[0]).toMatchObject({
      tenantId: TENANT,
      workspaceId: WS,
      projectId: PROJECT,
      limit: 50,
    });
    const items = screen.getAllByTestId("collab-timeline-item");
    expect(items.filter((item) => within(item).queryByText("Demand"))).toHaveLength(4);
    expect(items.filter((item) => within(item).queryByText("Execution"))).toHaveLength(6);
    expect(screen.getByText("Shared change history")).toBeInTheDocument();
  });
});

describe("T-13-C05@13b-M audit coverage records: state, config, permission, sync, denial", () => {
  it("shows audit categories, denied results and metadata detail, and reports audit export denial", async () => {
    api.exportAuditCsv.mockRejectedValueOnce(apiError(403, "DENIED", "trace-audit-export"));
    renderView(<CollabAuditView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-audit-row")).toHaveLength(6));

    expect(screen.getByText("audit.export")).toBeInTheDocument();
    expect(screen.getByText("request.scope")).toBeInTheDocument();
    expect(screen.getAllByText("Denied")).toHaveLength(2);
    expect(screen.getByText("Security")).toBeInTheDocument();
    expect(screen.getByText(/append-only and cannot be edited or deleted/)).toBeInTheDocument();

    const securityRow = screen
      .getAllByTestId("collab-audit-row")
      .find((row) => within(row).queryByText("request.scope"));
    expect(securityRow).toBeTruthy();
    fireEvent.click(within(securityRow!).getByRole("button", { name: "View" }));
    const detail = await screen.findByTestId("collab-audit-detail");
    expect(within(detail).getByText(/"cross_tenant": true/)).toBeInTheDocument();

    const exportDeniedRow = screen
      .getAllByTestId("collab-audit-row")
      .find((row) => within(row).queryByText("audit.export"));
    fireEvent.click(within(exportDeniedRow!).getByRole("button", { name: "View" }));
    await waitFor(() =>
      expect(
        within(screen.getByTestId("collab-audit-detail")).getByText(
          /"required_permission": "audit.export"/,
        ),
      ).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByRole("button", { name: "Export CSV" }));
    expect(
      await screen.findByText("You do not have permission to export the audit log."),
    ).toBeInTheDocument();
    expect(screen.getByText(/trace-audit-export/)).toBeInTheDocument();
    expect(saveBlobMock).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeEnabled();
  });

  it("renders audit loading, empty, conflict and permission states", async () => {
    let resolve!: (value: CollabAuditList) => void;
    api.listAudit.mockReturnValueOnce(
      new Promise<CollabAuditList>((res) => {
        resolve = res;
      }),
    );
    renderView(<CollabAuditView workspaceId={WS} />);
    expect(await screen.findByRole("status")).toHaveTextContent("Loading audit records");
    await act(async () => resolve({ items: [], next_cursor: null, trace_id: null }));
    expect(await screen.findByText("No audit records")).toBeInTheDocument();
    cleanup();

    api.listAudit.mockRejectedValueOnce(apiError(403, "DENIED", "trace-audit-403"));
    renderView(<CollabAuditView workspaceId={WS} />);
    expect(await screen.findByText("Permission required")).toBeInTheDocument();
    expect(screen.getByText("trace-audit-403")).toBeInTheDocument();
    cleanup();

    api.listAudit.mockRejectedValueOnce(apiError(409, "REV_CONFLICT", "trace-audit-409"));
    renderView(<CollabAuditView workspaceId={WS} />);
    expect(await screen.findByText("Content changed")).toBeInTheDocument();
    expect(screen.getByText("trace-audit-409")).toBeInTheDocument();
  });
});

describe("T-13-C06@13b-M failure observability: sync failures, unmapped blocks and agent failures", () => {
  it("surfaces failure/blocker events, filters failures only and shows blocked/failed state details", async () => {
    api.listEvents.mockResolvedValue(eventList(CONTRACT_FAILURE_EVENT_LIST_WIRE.items));
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(10));
    expect(screen.getByTestId("collab-failure-banner")).toHaveTextContent(
      "3 failure or blocked event(s) detected",
    );
    expect(screen.getAllByText("Sync failed").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Role unmapped (blocked)").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Agent failed").length).toBeGreaterThan(0);
    expect(screen.getAllByText("System").length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("button", { name: "Show failures only" }));
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(3));
    expect(screen.getByTestId("collab-history-count")).toHaveTextContent("3 of 10 loaded events");

    const blockedItem = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryAllByText("Role unmapped (blocked)").length > 0);
    fireEvent.click(blockedItem!);
    const detail = await screen.findByTestId("collab-event-detail");
    await waitFor(() =>
      expect(within(detail).getByText("ROLE_UNMAPPED")).toBeInTheDocument(),
    );
    expect(within(detail).getByText("blocked")).toBeInTheDocument();
    expect(within(detail).getByText("delivery.progress.changed")).toBeInTheDocument();
    expect(within(detail).getAllByText(/blocked_reason/).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("button", { name: "Show all events" }));
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(10));

    const syncItem = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryAllByText("Sync failed").length > 0);
    fireEvent.click(syncItem!);
    const syncDetail = await screen.findByTestId("collab-event-detail");
    await waitFor(() => expect(within(syncDetail).getByText("sync.failed")).toBeInTheDocument());
    expect(within(syncDetail).getByText("failed")).toBeInTheDocument();
    expect(
      within(syncDetail).getByText(/"failure_reason": "execution projection unavailable"/),
    ).toBeInTheDocument();
    expect(within(syncDetail).getByText(/"retryable": true/)).toBeInTheDocument();
  });
});


describe("T-13b integration alignment: correction reasons, per-source sequences and ordering", () => {
  it("shows correction reason and the missing-reason fallback for event.corrected records", async () => {
    const original = CONTRACT_EVENT_SAMPLES[0]!;
    const discussed: CollabEvent = {
      ...original,
      event_id: "66666666-6666-4666-8666-666666666691",
      type: "event.corrected",
      source: "demand",
      seq: 13,
      occurred_at: "2027-01-21T09:00:00Z",
      refs: { requirement_id: CONTRACT_REQUIREMENT_ID, corrects_event_id: original.event_id },
      payload: { corrects_event_id: original.event_id, reason: "Corrected source version" },
    };
    const missing: CollabEvent = {
      ...discussed,
      event_id: "66666666-6666-4666-8666-666666666692",
      seq: 14,
      occurred_at: "2027-01-22T09:00:00Z",
      payload: { corrects_event_id: original.event_id },
    };
    api.listEvents.mockResolvedValueOnce(eventList([original, discussed, missing]));
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(3));

    const withReason = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryByText("#13"))!;
    fireEvent.click(withReason);
    const reasonDetail = await screen.findByTestId("collab-event-correction");
    expect(within(reasonDetail).getByText("Corrected source version")).toBeInTheDocument();
    expect(within(reasonDetail).getByText(original.event_id)).toBeInTheDocument();

    const withoutReason = screen
      .getAllByTestId("collab-timeline-item")
      .find((item) => within(item).queryByText("#14"))!;
    fireEvent.click(withoutReason);
    const missingDetail = await screen.findByTestId("collab-event-correction");
    expect(within(missingDetail).getByText("No reason provided")).toBeInTheDocument();
  });

  it("renders demand and execution events with the same per-source seq as distinct timeline rows", async () => {
    const demand: CollabEvent = {
      ...CONTRACT_EVENT_SAMPLES[4]!,
      event_id: "66666666-6666-4666-8666-666666666701",
      source: "demand",
      stream_id: `story:${CONTRACT_STORY_ID}`,
      seq: 1,
      occurred_at: "2027-01-10T10:00:00Z",
    };
    const execution: CollabEvent = {
      ...CONTRACT_EVENT_SAMPLES[4]!,
      event_id: "66666666-6666-4666-8666-666666666702",
      source: "execution",
      stream_id: `story:${CONTRACT_STORY_ID}`,
      seq: 1,
      occurred_at: "2027-01-10T10:00:00Z",
    };
    api.listEvents.mockResolvedValueOnce(eventList([demand, execution]));
    renderView(<CollabHistoryView workspaceId={WS} projectId={PROJECT} />);
    await waitFor(() => expect(screen.getAllByTestId("collab-timeline-item")).toHaveLength(2));
    const items = screen.getAllByTestId("collab-timeline-item");
    expect(items.filter((item) => within(item).queryByText("Demand"))).toHaveLength(1);
    expect(items.filter((item) => within(item).queryByText("Execution"))).toHaveLength(1);
    expect(items.filter((item) => within(item).queryByText("#1"))).toHaveLength(2);
    // Same timestamp: event_id ordering decides; larger event_id sorts first
    // in the descending UI, independent of the shared seq=1.
    expect(items[0]).toHaveTextContent("Execution");
  });
});
