import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "@multica/views/navigation";
import enCollab from "@multica/views/locales/en/collab.json";
import { CollabLayoutRoute, CollabSyncRoute } from "./collab-pages";

vi.mock("@multica/views/collab", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/views/collab")>();
  return {
    ...actual,
    CollabSyncRouteView: ({ projectId }: { projectId?: string }) => (
      <div data-testid="collab-sync-view" data-project-id={projectId ?? ""} />
    ),
  };
});

const PROJECT_ID = "11111111-1111-4111-8111-111111111111";
const adapter: NavigationAdapter = {
  pathname: "/acme/collab/sync",
  searchParams: new URLSearchParams(),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  getShareableUrl: (path: string) => `https://app.example.test${path}`,
};

function renderCollabRoute(entry: string) {
  return render(
    <I18nProvider locale="en" resources={{ en: { collab: enCollab } }}>
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={adapter}>
          <MemoryRouter initialEntries={[entry]}>
            <Routes>
              <Route path="/:workspaceSlug/collab" element={<CollabLayoutRoute />}>
                <Route path="sync" element={<CollabSyncRoute />} />
              </Route>
            </Routes>
          </MemoryRouter>
        </NavigationProvider>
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
  });

  it("forwards a valid project_id query parameter and ignores malformed values", () => {
    const valid = renderCollabRoute(`/acme/collab/sync?project_id=${PROJECT_ID}`);
    expect(screen.getByTestId("collab-sync-view")).toHaveAttribute("data-project-id", PROJECT_ID);
    valid.unmount();

    renderCollabRoute("/acme/collab/sync?project_id=not-a-uuid");
    expect(screen.getByTestId("collab-sync-view")).toHaveAttribute("data-project-id", "");
  });
});
