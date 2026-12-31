// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { collabSplitApi, type SplitTrace } from "@multica/core/collab/split";
import {
  TEST_RESOURCES,
  createTestQueryClient,
  resetIssueDetailTestState,
} from "../../test/issue-detail-harness";
import { IssueDetail } from "./issue-detail";

function renderIssueDetailWithWorkspace(issueId = "issue-1") {
  const queryClient = createTestQueryClient();
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={queryClient}>
        <WorkspaceSlugProvider slug="test">
          <IssueDetail issueId={issueId} />
        </WorkspaceSlugProvider>
      </QueryClientProvider>
    </I18nProvider>,
  );
}

const TRACE: SplitTrace = {
  nodes: [
    {
      kind: "issue",
      id: "issue-1",
      code: "TES-1",
      title: "Implement authentication",
      rev: 3,
      status: "in_progress",
      url: "/issues/TES-1",
    },
    {
      kind: "story",
      id: "story-1",
      code: "ST-1",
      title: "Story one",
      rev: 2,
      status: "in_progress",
      url: "",
    },
    {
      kind: "run",
      id: "run-1",
      code: "RUN-1",
      title: "Run one",
      rev: 1,
      status: "succeeded",
      url: "",
    },
  ],
  edges: [
    { from: "issue/issue-1", to: "story/story-1", type: "work_link", primary: true },
  ],
  progress: { value: "in_progress", updated_at: null, sync_status: "success" },
  next_cursor: "",
};

describe("IssueDetail source trace card", () => {
  beforeEach(() => {
    resetIssueDetailTestState();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders the reverse trace card inside the issue detail and hides read-only runs", async () => {
    const getTrace = vi
      .spyOn(collabSplitApi, "getTrace")
      .mockResolvedValue(TRACE);

    renderIssueDetailWithWorkspace("issue-1");

    const card = await screen.findByTestId("issue-source-card");
    expect(card.textContent).toContain("Source trace");
    expect(getTrace).toHaveBeenCalledWith(
      { kind: "issue", id: "issue-1", cursor: undefined },
      expect.objectContaining({ tenantId: null }),
    );
    const storyLink = screen.getByTestId("issue-source-link-story");
    expect(storyLink).toHaveAttribute("href", "/test/collab/stories/story-1");
    expect(screen.getByTestId("issue-source-node-story").textContent).toContain("ST-1");
    expect(screen.getByTestId("issue-source-node-run").textContent).toContain("Read-only");
    expect(screen.queryByTestId("issue-source-link-run")).toBeNull();
  });

  it("renders no source card when the trace request fails", async () => {
    vi.spyOn(collabSplitApi, "getTrace").mockRejectedValue(new Error("trace unavailable"));
    renderIssueDetailWithWorkspace("issue-1");
    await vi.waitFor(() => {
      expect(collabSplitApi.getTrace).toHaveBeenCalled();
    });
    await vi.waitFor(() => {
      expect(screen.queryByTestId("issue-source-card")).toBeNull();
    });
  });
});
