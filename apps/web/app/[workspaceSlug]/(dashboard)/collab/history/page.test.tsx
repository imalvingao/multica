import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

const routeMock = vi.hoisted(() => ({
  searchParams: new URLSearchParams(),
}));

vi.mock("next/navigation", () => ({
  useSearchParams: () => routeMock.searchParams,
}));

vi.mock("@multica/views/collab", () => ({
  CollabHistoryRouteView: ({ projectId, eventId }: { projectId?: string; eventId?: string }) => (
    <div
      data-testid="collab-history-view"
      data-project-id={projectId ?? ""}
      data-event-id={eventId ?? ""}
    />
  ),
}));

import CollabHistoryRoutePage from "./page";

const PROJECT_ID = "11111111-1111-4111-8111-111111111111";

beforeEach(() => {
  routeMock.searchParams = new URLSearchParams();
});

describe("web collab history route", () => {
  it("renders the shared history route view", () => {
    render(<CollabHistoryRoutePage />);
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute("data-project-id", "");
  });

  it("forwards a valid project_id query parameter and ignores malformed values", () => {
    routeMock.searchParams = new URLSearchParams({ project_id: PROJECT_ID });
    const valid = render(<CollabHistoryRoutePage />);
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute(
      "data-project-id",
      PROJECT_ID,
    );
    valid.unmount();

    routeMock.searchParams = new URLSearchParams({ project_id: "not-a-uuid" });
    render(<CollabHistoryRoutePage />);
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute("data-project-id", "");
  });

  it("forwards the event deep-link parameter", () => {
    routeMock.searchParams = new URLSearchParams({ event: "evt-123" });
    render(<CollabHistoryRoutePage />);
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute("data-event-id", "evt-123");
  });
});
