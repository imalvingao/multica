import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import {
  SPLIT_FIXTURE_IDS,
  createSplitMockServer,
  type SplitBlocker,
} from "@multica/core/collab/split";
import type { Epic, SolutionVersion } from "@multica/core/collab/t08";
import { EpicSplitHost } from "./epic-split-host";
import { expectNoSplitWrites, renderWithSplit, requestsOf } from "./test-utils";

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "50000000-0000-4000-8000-000000000001" } };
  const hook = (select: (s: typeof state) => unknown) => select(state);
  return { useAuthStore: Object.assign(hook, { getState: () => state }) };
});

const EPIC_ID = "82000000-0000-4000-8000-000000000001";

const EPIC: Epic = {
  id: EPIC_ID,
  rev: 3,
  code: "EP-7",
  title: "Checkout epic",
  state: "active",
  baselineId: SPLIT_FIXTURE_IDS.baseline,
  requirementId: SPLIT_FIXTURE_IDS.requirement,
  requirementTitle: "Checkout requirement",
  ownerId: SPLIT_FIXTURE_IDS.user,
  followers: [],
  progress: null,
  createdAt: "2026-01-01T00:00:00Z",
  updatedAt: "2026-01-02T00:00:00Z",
  archivedAt: null,
  allowedActions: null,
};

const SOLUTIONS: SolutionVersion[] = [];

function serverWith(blockers: SplitBlocker[], allowed: boolean) {
  const server = createSplitMockServer({ existing: [] });
  server.setOptions({ allowed, blockers });
  return server;
}

describe("EpicSplitHost entry eligibility (F2 + F7)", () => {
  it("renders an enabled SplitEntryButton for an eligible epic and opens the split sidebar", async () => {
    const user = userEvent.setup();
    const server = createSplitMockServer({ existing: [] });
    const { server: installed } = renderWithSplit(
      <EpicSplitHost epic={EPIC} solutions={SOLUTIONS} />,
      { server },
    );

    const entry = await screen.findByTestId("epic-split-entry");
    expect(entry).toHaveAttribute("data-testid", "epic-split-entry");
    expect(entry).toBeEnabled();
    expect(entry.textContent).toBe("Create stories with AI");
    expect(screen.queryByTestId("split-entry-reason")).toBeNull();

    const options = requestsOf(installed, "GET", "/split/options");
    expect(options[0]?.path).toContain("kind=epic");
    expect(options[0]?.path).toContain(`id=${EPIC_ID}`);

    await user.click(entry);
    expect(await screen.findByTestId("split-sidebar-panel")).toBeInTheDocument();
    expectNoSplitWrites(installed);
  });

  it("disables the entry, shows the blocker reason and links to the baseline fix", async () => {
    const server = serverWith(
      [{ code: "BASELINE_REQUIRED", field: "baseline" }],
      false,
    );
    renderWithSplit(<EpicSplitHost epic={EPIC} solutions={SOLUTIONS} />, { server });

    const entry = await screen.findByTestId("epic-split-entry");
    expect(entry).toBeDisabled();
    expect(await screen.findByTestId("split-entry-reason")).toHaveTextContent(
      "Select and confirm a baseline before splitting.",
    );
    const fix = await screen.findByTestId("split-entry-fix-baseline");
    expect(fix).toHaveAttribute("href");
    expect(fix.getAttribute("href")).toContain("/collab/baselines");
    expectNoSplitWrites(server);
  });

  it("disables the entry with the archived reason for an archived epic", async () => {
    const server = serverWith([{ code: "ARCHIVED", field: "" }], false);
    renderWithSplit(<EpicSplitHost epic={EPIC} solutions={SOLUTIONS} />, { server });

    const entry = await screen.findByTestId("epic-split-entry");
    expect(entry).toBeDisabled();
    expect(await screen.findByTestId("split-entry-reason")).toHaveTextContent(
      "This source is archived and cannot be split.",
    );
    expect(screen.queryByTestId("split-entry-fixes")).toBeNull();
    expectNoSplitWrites(server);
  });

  it("shows both review and handover fix links when both blockers apply", async () => {
    const server = serverWith(
      [
        { code: "REVIEW_PENDING", field: "" },
        { code: "HANDOVER_PENDING", field: "" },
      ],
      false,
    );
    renderWithSplit(<EpicSplitHost epic={EPIC} solutions={SOLUTIONS} />, { server });

    const entry = await screen.findByTestId("epic-split-entry");
    expect(entry).toBeDisabled();
    expect(await screen.findByTestId("split-entry-reason")).toHaveTextContent(
      "The source has not passed review yet.",
    );
    expect(screen.getByTestId("split-entry-fix-review")).toHaveAttribute(
      "href",
      expect.stringContaining("/collab/reviews"),
    );
    expect(screen.getByTestId("split-entry-fix-handover")).toHaveAttribute(
      "href",
      expect.stringContaining("/handovers"),
    );
  });

  it("hides the entry completely for an unreadable epic and leaks no object details", async () => {
    const server = serverWith([{ code: "FORBIDDEN", field: "" }], false);
    const { container } = renderWithSplit(
      <EpicSplitHost epic={EPIC} solutions={SOLUTIONS} />,
      { server },
    );

    await waitFor(() => {
      expect(requestsOf(server, "GET", "/split/options")).toHaveLength(1);
    });
    await waitFor(() => {
      expect(screen.queryByTestId("epic-split-entry")).toBeNull();
    });
    expect(screen.queryByTestId("split-entry-reason")).toBeNull();
    expect(container.textContent).not.toContain("Checkout epic");
    expect(container.textContent).not.toContain(EPIC_ID);
    expectNoSplitWrites(server);
  });
});
