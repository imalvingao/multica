import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "@multica/views/navigation";
import enCollab from "@multica/views/locales/en/collab.json";
import CollabLayout from "./layout";

function adapter(pathname: string): NavigationAdapter {
  return {
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    getShareableUrl: (path: string) => `https://app.example.test${path}`,
  };
}

function renderLayout(pathname: string) {
  return render(
    <I18nProvider locale="en" resources={{ en: { collab: enCollab } }}>
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={adapter(pathname)}>
          <CollabLayout>
            <div data-testid="collab-route-child">route</div>
          </CollabLayout>
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </I18nProvider>,
  );
}

describe("web collab dashboard layout", () => {
  it("renders the shared collab shell and sync destination around its route", () => {
    renderLayout("/acme/collab/sync");
    expect(screen.getByTestId("collab-shell")).toContainElement(screen.getByTestId("collab-route-child"));
    const syncLink = screen.getByRole("link", { name: "Sync records" });
    expect(syncLink).toHaveAttribute("href", "/acme/collab/sync");
    expect(syncLink).toHaveAttribute("data-permission", "sync.read");
    expect(syncLink).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "History" })).toHaveAttribute(
      "href",
      "/acme/collab/history",
    );
  });

  it("marks the history destination active on the history route", () => {
    renderLayout("/acme/collab/history");
    const historyLink = screen.getByRole("link", { name: "History" });
    expect(historyLink).toHaveAttribute("href", "/acme/collab/history");
    expect(historyLink).toHaveAttribute("data-permission", "event.read");
    expect(historyLink).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "Sync records" })).not.toHaveAttribute("aria-current");
  });
});
