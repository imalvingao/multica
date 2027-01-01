// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApiError } from "@multica/core/api/errors";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  splitKeys,
  type SplitTrace,
} from "@multica/core/collab/split";
import { SplitIssueSourceCard } from "./issue-source-card";
import { renderWithSplit, requestsOf } from "./test-utils";

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const ISSUE_ID = SPLIT_FIXTURE_IDS.traceIssue;

function makeTrace(): SplitTrace {
  return {
    nodes: [
      {
        kind: "issue",
        id: ISSUE_ID,
        code: SPLIT_FIXTURE_IDS.traceIssueCode,
        title: "Filter by project",
        rev: 2,
        status: "in_progress",
        url: "/issues/MUL-101",
      },
      {
        kind: "run",
        id: SPLIT_FIXTURE_IDS.run,
        code: "RUN-1",
        title: "Execution run",
        rev: 1,
        status: "succeeded",
        url: "/runs/run-1",
      },
      {
        kind: "solution",
        id: SPLIT_FIXTURE_IDS.solution1,
        code: "",
        title: "Solution one",
        rev: 1,
        status: "approved",
        url: "/acme/collab/epics/82000000-0000-4000-8000-000000000001?tab=solutions",
      },
      {
        kind: "requirement",
        id: SPLIT_FIXTURE_IDS.requirement,
        code: SPLIT_FIXTURE_IDS.requirementCode,
        title: "Project filtering requirement",
        rev: 5,
        status: "in_development",
        url: "",
      },
      {
        kind: "epic",
        id: "82000000-0000-4000-8000-000000000001",
        code: "EP-9",
        title: "Project epic",
        rev: 3,
        status: "in_progress",
        url: "",
      },
      {
        kind: "story",
        id: SPLIT_FIXTURE_IDS.existingEpic,
        code: "ST-42",
        title: "Story one",
        rev: 4,
        status: "in_progress",
        url: "",
      },
    ],
    edges: [
      {
        from: `issue/${ISSUE_ID}`,
        to: `story/${SPLIT_FIXTURE_IDS.existingEpic}`,
        type: "work_link",
        primary: true,
      },
      {
        from: `issue/${ISSUE_ID}`,
        to: `epic/82000000-0000-4000-8000-000000000001`,
        type: "work_link",
        primary: false,
      },
    ],
    progress: { value: "in_progress", updated_at: "2026-12-31T09:00:00Z", sync_status: "success" },
    next_cursor: "",
  };
}

describe("SplitIssueSourceCard reverse trace (AC3)", () => {
  it("shows story, epic, requirement, solution and read-only run in stable order with links", async () => {
    const { server } = renderWithSplit(<SplitIssueSourceCard issueId={ISSUE_ID} />, {
      config: { trace: makeTrace() },
    });

    const card = await screen.findByTestId("issue-source-card");
    expect(within(card).getByText("Source trace")).toBeTruthy();

    const items = within(card).getAllByRole("listitem");
    expect(
      items.map((item) => item.getAttribute("data-testid")),
    ).toEqual([
      "issue-source-node-story",
      "issue-source-node-epic",
      "issue-source-node-requirement",
      "issue-source-node-solution",
      "issue-source-node-run",
    ]);

    // The issue itself is never echoed as an ancestor.
    expect(screen.queryByTestId("issue-source-node-issue")).toBeNull();

    const story = screen.getByTestId("issue-source-node-story");
    expect(within(story).getByTestId("issue-source-primary").textContent).toBe("Primary link");
    expect(within(story).getByTestId("issue-source-link-story")).toHaveAttribute(
      "href",
      `/acme/collab/stories/${SPLIT_FIXTURE_IDS.existingEpic}`,
    );
    expect(story.textContent).toContain("ST-42");
    expect(story.textContent).toContain("v4");

    const epic = screen.getByTestId("issue-source-node-epic");
    expect(within(epic).queryByTestId("issue-source-primary")).toBeNull();
    expect(within(epic).getByTestId("issue-source-link-epic")).toHaveAttribute(
      "href",
      "/acme/collab/epics/82000000-0000-4000-8000-000000000001",
    );

    expect(
      within(screen.getByTestId("issue-source-node-requirement")).getByTestId(
        "issue-source-link-requirement",
      ),
    ).toHaveAttribute("href", `/acme/collab/requirements/${SPLIT_FIXTURE_IDS.requirement}`);

    expect(
      within(screen.getByTestId("issue-source-node-solution")).getByTestId(
        "issue-source-link-solution",
      ),
    ).toHaveAttribute(
      "href",
      "/acme/collab/epics/82000000-0000-4000-8000-000000000001?tab=solutions",
    );

    const run = screen.getByTestId("issue-source-node-run");
    expect(within(run).getByTestId("issue-source-readonly").textContent).toBe("Read-only");
    expect(within(run).queryByTestId("issue-source-link-run")).toBeNull();
    expect(run.querySelector("a")).toBeNull();
    expect(run.textContent).toContain("RUN-1");

    const traceRequests = requestsOf(server, "GET", "/split/trace");
    expect(traceRequests).toHaveLength(1);
    expect(traceRequests[0]?.path).toContain(`kind=issue`);
    expect(traceRequests[0]?.path).toContain(`id=${ISSUE_ID}`);
    expect(server.requests.filter((request) => request.method !== "GET")).toHaveLength(0);
  });

  it("navigates to the ancestor page from a source link", async () => {
    const user = userEvent.setup();
    const { navigation } = renderWithSplit(<SplitIssueSourceCard issueId={ISSUE_ID} />, {
      config: { trace: makeTrace() },
    });
    await user.click(await screen.findByTestId("issue-source-link-story"));
    expect(navigation.pushed).toEqual([
      `/acme/collab/stories/${SPLIT_FIXTURE_IDS.existingEpic}`,
    ]);
  });

  it("uses the server-provided url for readable ancestors when present", async () => {
    const trace = makeTrace();
    trace.nodes = trace.nodes.map((node) =>
      node.kind === "story" ? { ...node, url: "/acme/collab/stories/from-server" } : node,
    );
    renderWithSplit(<SplitIssueSourceCard issueId={ISSUE_ID} />, {
      config: { trace },
    });
    expect(await screen.findByTestId("issue-source-link-story")).toHaveAttribute(
      "href",
      "/acme/collab/stories/from-server",
    );
  });

  it("renders nothing when the trace fails without leaking server error text", async () => {
    const server = createSplitMockServer();
    const originalRequest = server.client.request;
    server.client.request = async (path, init) => {
      if (path.includes("/split/trace")) {
        throw new ApiError("Secret issue MUL-9997 trace is forbidden", 403, "FORBIDDEN", {
          code: "FORBIDDEN",
          message: "Secret issue MUL-9997 trace is forbidden",
        });
      }
      return originalRequest(path, init);
    };
    const { container, queryClient } = renderWithSplit(
      <SplitIssueSourceCard issueId={ISSUE_ID} />,
      { server },
    );
    await waitFor(() => {
      const traceQuery = queryClient
        .getQueryCache()
        .findAll({ queryKey: splitKeys.all() })
        .find((query) => query.queryKey.includes("trace"));
      expect(traceQuery?.state.status).toBe("error");
    });
    expect(screen.queryByTestId("issue-source-card")).toBeNull();
    expect(container.textContent).toBe("");
  });

  it("renders nothing when the trace has no readable ancestors", async () => {
    const trace = makeTrace();
    trace.nodes = trace.nodes.filter((node) => node.kind === "issue");
    trace.edges = [];
    renderWithSplit(<SplitIssueSourceCard issueId={ISSUE_ID} />, {
      config: { trace },
    });
    await waitFor(() => {
      expect(splitKeys.all()).toBeTruthy();
    });
    expect(screen.queryByTestId("issue-source-card")).toBeNull();
  });

  it("renders nothing and does not fetch outside a workspace", async () => {
    const server = createSplitMockServer();
    const { container } = renderWithSplit(<SplitIssueSourceCard issueId={ISSUE_ID} />, {
      server,
      slug: null,
    });
    await waitFor(() => {
      expect(container.textContent).toBe("");
    });
    expect(server.requests).toHaveLength(0);
  });

  it("renders localized card copy in zh-Hans", async () => {
    renderWithSplit(<SplitIssueSourceCard issueId={ISSUE_ID} />, {
      config: { trace: makeTrace() },
      locale: "zh-Hans",
    });
    const card = await screen.findByTestId("issue-source-card");
    expect(within(card).getByText("来源追溯")).toBeTruthy();
    expect(within(card).getByTestId("issue-source-readonly").textContent).toBe("只读");
  });
});
