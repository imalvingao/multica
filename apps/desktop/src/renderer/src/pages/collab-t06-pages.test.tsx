import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "@multica/views/navigation";
import enCollab from "@multica/views/locales/en/collab.json";
import {
  CollabHistoryRoute,
  CollabIndexRoute,
  CollabLayoutRoute,
  CollabSyncRoute,
} from "./collab-t06-pages";

vi.mock("@multica/views/collab", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/views/collab")>();
  return {
    ...actual,
    CollabSyncRouteView: ({ projectId, eventId }: { projectId?: string; eventId?: string }) => (
      <div
        data-testid="collab-sync-view"
        data-project-id={projectId ?? ""}
        data-event-id={eventId ?? ""}
      />
    ),
    CollabHistoryRouteView: ({ projectId, eventId }: { projectId?: string; eventId?: string }) => (
      <div
        data-testid="collab-history-view"
        data-project-id={projectId ?? ""}
        data-event-id={eventId ?? ""}
      />
    ),
  };
});

const PROJECT_ID = "11111111-1111-4111-8111-111111111111";

function CollabTestRouter({ initialEntry }: { initialEntry: string }) {
  const [entry, setEntry] = useState(initialEntry);
  const url = new URL(entry, "https://app.example.test");
  const adapter: NavigationAdapter = {
    pathname: url.pathname,
    searchParams: new URLSearchParams(url.search),
    hash: url.hash,
    push: (path: string) => setEntry(path),
    replace: (path: string) => setEntry(path),
    back: vi.fn(),
    getShareableUrl: (path: string) => `https://app.example.test${path}`,
  };
  return (
    <NavigationProvider value={adapter}>
      <MemoryRouter key={entry} initialEntries={[entry]}>
        <Routes>
          <Route path="/:workspaceSlug/collab" element={<CollabLayoutRoute />}>
            <Route index element={<CollabIndexRoute />} />
            <Route path="overview" element={<div data-testid="collab-overview-view" />} />
            <Route path="sync" element={<CollabSyncRoute />} />
            <Route path="history" element={<CollabHistoryRoute />} />
            <Route path="*" element={<CollabIndexRoute />} />
          </Route>
        </Routes>
      </MemoryRouter>
    </NavigationProvider>
  );
}

function renderCollabRoute(entry: string) {
  return render(
    <I18nProvider locale="en" resources={{ en: { collab: enCollab } }}>
      <WorkspaceSlugProvider slug="acme">
        <CollabTestRouter initialEntry={entry} />
      </WorkspaceSlugProvider>
    </I18nProvider>,
  );
}

describe("desktop collab routes", () => {
  it("renders the collab shell and sync route inside the workspace layout", () => {
    renderCollabRoute("/acme/collab/sync");
    expect(screen.getByTestId("collab-shell")).toBeInTheDocument();
    expect(screen.getByTestId("collab-sync-view")).toHaveAttribute("data-project-id", "");
    const link = screen.getByRole("link", { name: "Sync records" });
    expect(link).toHaveAttribute("href", "/acme/collab/sync");
    expect(link).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "History" })).toHaveAttribute(
      "href",
      "/acme/collab/history",
    );
  });

  it("redirects bare /collab to the shared entry destination (overview)", async () => {
    renderCollabRoute("/acme/collab");
    expect(await screen.findByTestId("collab-overview-view")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Overview" });
    expect(link).toHaveAttribute("href", "/acme/collab/overview");
    expect(link).toHaveAttribute("aria-current", "page");
  });

  it("redirects an unknown collab subroute to the shared entry destination", async () => {
    renderCollabRoute("/acme/collab/unknown");
    expect(await screen.findByTestId("collab-overview-view")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Overview" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("renders the history route with its active destination and permission", () => {
    renderCollabRoute("/acme/collab/history");
    expect(screen.getByTestId("collab-shell")).toBeInTheDocument();
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute("data-project-id", "");
    const historyLink = screen.getByRole("link", { name: "History" });
    expect(historyLink).toHaveAttribute("href", "/acme/collab/history");
    expect(historyLink).toHaveAttribute("data-permission", "event.read");
    expect(historyLink).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "Sync records" })).not.toHaveAttribute("aria-current");
  });

  it("forwards a valid project_id query parameter and ignores malformed values", () => {
    const valid = renderCollabRoute(`/acme/collab/sync?project_id=${PROJECT_ID}`);
    expect(screen.getByTestId("collab-sync-view")).toHaveAttribute("data-project-id", PROJECT_ID);
    valid.unmount();

    renderCollabRoute("/acme/collab/sync?project_id=not-a-uuid");
    expect(screen.getByTestId("collab-sync-view")).toHaveAttribute("data-project-id", "");
  });

  it("forwards project_id to the history route", () => {
    const valid = renderCollabRoute(`/acme/collab/history?project_id=${PROJECT_ID}`);
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute(
      "data-project-id",
      PROJECT_ID,
    );
    valid.unmount();

    renderCollabRoute("/acme/collab/history?project_id=not-a-uuid");
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute("data-project-id", "");
  });

  it("forwards event deep-link parameters to sync and history", () => {
    const sync = renderCollabRoute("/acme/collab/sync?event=evt-sync-1");
    expect(screen.getByTestId("collab-sync-view")).toHaveAttribute("data-event-id", "evt-sync-1");
    sync.unmount();

    renderCollabRoute("/acme/collab/history?event=evt-history-1");
    expect(screen.getByTestId("collab-history-view")).toHaveAttribute(
      "data-event-id",
      "evt-history-1",
    );
  });
});
