import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  createMockSplitClient,
  type SplitProgress,
  type SplitTrace,
} from "@multica/core/collab/split";
import { SplitRequirementListStatus } from "./split-requirement-list-status";
import { renderWithSplit } from "./test-utils";

function traceWith(progress: SplitProgress | null): SplitTrace {
  return { nodes: [], edges: [], progress, next_cursor: null };
}

describe("SplitRequirementListStatus", () => {
  it("shows the read-only development status and a failure entry linking to the detail page", async () => {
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
      <SplitRequirementListStatus
        requirementId="req-1"
        projectId="proj-1"
        detailHref="/acme/collab/requirements/req-1"
      />,
      { client },
    );
    const status = await screen.findByTestId("split-list-status");
    expect(status).toHaveAttribute("data-sync-status", "failed");
    expect(status).toHaveAttribute("data-projection-phase", "failed");
    expect(status).toHaveAttribute("data-event-id", "evt-9");
    expect(screen.getByTestId("split-list-dev-status")).toHaveTextContent("In progress");
    expect(screen.getByTestId("split-list-sync-status")).toHaveTextContent("Sync failed");
    const entry = screen.getByTestId("split-list-failure-entry");
    expect(entry).toHaveTextContent("Sync failed · open to retry");
    expect(entry).toHaveAttribute("href", "/acme/collab/requirements/req-1");

    const traceCall = client.mock.calls.find((call) => call.method === "getTrace")!;
    expect(traceCall.args[0]).toMatchObject({
      kind: "requirement",
      id: "req-1",
      scope: { scope_kind: "workspace", project_id: "proj-1" },
    });
  });

  it("marks a visible projection without a failure entry", async () => {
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
    renderWithSplit(<SplitRequirementListStatus requirementId="req-1" />, { client });
    await screen.findByTestId("split-list-status");
    expect(screen.getByTestId("split-list-dev-status")).toHaveTextContent("Done");
    expect(screen.getByTestId("split-list-sync-status")).toHaveTextContent("Synced");
    expect(screen.queryByTestId("split-list-failure-entry")).toBeNull();
  });

  it("shows a dash when no progress has been reported and hides unreadable traces", async () => {
    const empty = createMockSplitClient();
    empty.mock.setTrace("requirement", "req-1", traceWith(null));
    const first = renderWithSplit(
      <SplitRequirementListStatus requirementId="req-1" />,
      { client: empty },
    );
    await screen.findByTestId("split-list-status");
    expect(screen.getByTestId("split-list-status")).toHaveTextContent("—");
    expect(screen.queryByTestId("split-list-dev-status")).toBeNull();
    first.unmount();

    const denied = createMockSplitClient();
    denied.mock.failNext("getTrace", {
      code: "FORBIDDEN",
      message: "Requirement req-secret is not visible",
      status: 403,
    });
    const second = renderWithSplit(
      <SplitRequirementListStatus requirementId="req-secret" detailHref="/x" />,
      { client: denied },
    );
    await waitFor(() => {
      expect(denied.mock.calls.some((call) => call.method === "getTrace")).toBe(true);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("split-list-status")).toBeNull();
    });
    expect(second.container.textContent).not.toContain("req-secret");
    expect(second.container.textContent).not.toContain("Sync failed");
  });

  it("localizes the list indicator in zh-Hans", async () => {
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
      <SplitRequirementListStatus requirementId="req-1" detailHref="/x" />,
      { client, locale: "zh-Hans" },
    );
    await screen.findByTestId("split-list-status");
    expect(screen.getByTestId("split-list-dev-status")).toHaveTextContent("已完成");
    expect(screen.getByTestId("split-list-sync-status")).toHaveTextContent("已同步");
  });
});
