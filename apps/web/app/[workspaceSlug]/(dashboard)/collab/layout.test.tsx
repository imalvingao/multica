import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { NavigationProvider, type NavigationAdapter } from "@multica/views/navigation";
import enCollab from "@multica/views/locales/en/collab.json";
import CollabLayout from "./layout";

const adapter: NavigationAdapter = {
  pathname: "/acme/collab/sync",
  searchParams: new URLSearchParams(),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  getShareableUrl: (path: string) => `https://app.example.test${path}`,
};

describe("web collab dashboard layout", () => {
  it("renders the shared collab shell and sync destination around its route", () => {
    render(
      <I18nProvider locale="en" resources={{ en: { collab: enCollab } }}>
        <WorkspaceSlugProvider slug="acme">
          <NavigationProvider value={adapter}>
            <CollabLayout>
              <div data-testid="collab-route-child">route</div>
            </CollabLayout>
          </NavigationProvider>
        </WorkspaceSlugProvider>
      </I18nProvider>,
    );
    expect(screen.getByTestId("collab-shell")).toContainElement(screen.getByTestId("collab-route-child"));
    expect(screen.getByRole("link", { name: "Sync records" })).toHaveAttribute(
      "href",
      "/acme/collab/sync",
    );
  });
});
