import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { CollabNav, CollabNavPanel, CollabShell } from "./collab-nav";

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

function renderWithNavigation(
  ui: React.ReactElement,
  pathname: string,
  slug: string | null = "acme",
) {
  return renderWithI18n(
    <WorkspaceSlugProvider slug={slug}>
      <NavigationProvider value={adapter(pathname)}>{ui}</NavigationProvider>
    </WorkspaceSlugProvider>,
  );
}

describe("CollabNav", () => {
  it("registers the sync and history destinations with their permission metadata", () => {
    renderWithNavigation(<CollabNav />, "/acme/collab/history");
    const historyLink = screen.getByRole("link", { name: "History" });
    expect(historyLink).toHaveAttribute("href", "/acme/collab/history");
    expect(historyLink).toHaveAttribute("data-collab-destination", "history");
    expect(historyLink).toHaveAttribute("data-permission", "event.read");
    expect(historyLink).toHaveAttribute("aria-current", "page");

    const syncLink = screen.getByRole("link", { name: "Sync records" });
    expect(syncLink).toHaveAttribute("href", "/acme/collab/sync");
    expect(syncLink).toHaveAttribute("data-collab-destination", "sync");
    expect(syncLink).toHaveAttribute("data-permission", "sync.read");
    expect(syncLink).not.toHaveAttribute("aria-current");
  });

  it("marks sync active on the sync route and history inactive", () => {
    renderWithNavigation(<CollabNav />, "/acme/collab/sync");
    const link = screen.getByRole("link", { name: "Sync records" });
    expect(link).toHaveAttribute("href", "/acme/collab/sync");
    expect(link).toHaveAttribute("data-collab-destination", "sync");
    expect(link).toHaveAttribute("data-permission", "sync.read");
    expect(link).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "History" })).not.toHaveAttribute("aria-current");
  });

  it("leaves both destinations available and inactive on other workspace routes", () => {
    renderWithNavigation(<CollabNav />, "/acme/issues");
    const syncLink = screen.getByRole("link", { name: "Sync records" });
    expect(syncLink).toHaveAttribute("href", "/acme/collab/sync");
    expect(syncLink).not.toHaveAttribute("aria-current");
    const historyLink = screen.getByRole("link", { name: "History" });
    expect(historyLink).toHaveAttribute("href", "/acme/collab/history");
    expect(historyLink).not.toHaveAttribute("aria-current");
  });

  it("derives the workspace slug from the navigation path outside the slug provider", () => {
    renderWithNavigation(<CollabNav />, "/beta/collab/sync", null);
    expect(screen.getByRole("link", { name: "Sync records" })).toHaveAttribute(
      "href",
      "/beta/collab/sync",
    );
    expect(screen.getByRole("link", { name: "History" })).toHaveAttribute(
      "href",
      "/beta/collab/history",
    );
  });

  it("renders nothing when no workspace slug is available", () => {
    renderWithNavigation(<CollabNav />, "/", null);
    expect(screen.queryByRole("navigation", { name: "Demand collaboration" })).toBeNull();
  });
});

describe("CollabNavPanel", () => {
  it("renders the collab panel header and active sync row", () => {
    renderWithNavigation(<CollabNavPanel />, "/acme/collab/sync");
    expect(screen.getByRole("heading", { name: "Demand collaboration" })).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Sync records" });
    expect(link).toHaveAttribute("href", "/acme/collab/sync");
    expect(link).toHaveAttribute("data-permission", "sync.read");
    expect(link).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "History" })).toHaveAttribute(
      "data-permission",
      "event.read",
    );
  });

  it("marks the history row active on the history route", () => {
    renderWithNavigation(<CollabNavPanel />, "/acme/collab/history");
    const historyLink = screen.getByRole("link", { name: "History" });
    expect(historyLink).toHaveAttribute("href", "/acme/collab/history");
    expect(historyLink).toHaveAttribute("data-permission", "event.read");
    expect(historyLink).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "Sync records" })).not.toHaveAttribute("aria-current");
  });
});

describe("CollabShell", () => {
  it("frames child routes under the collab sub-navigation", () => {
    renderWithNavigation(
      <CollabShell>
        <div data-testid="collab-child">child</div>
      </CollabShell>,
      "/acme/collab/sync",
    );
    expect(screen.getByTestId("collab-shell")).toContainElement(screen.getByTestId("collab-child"));
    expect(screen.getByRole("navigation", { name: "Demand collaboration" })).toContainElement(
      screen.getByRole("link", { name: "Sync records" }),
    );
  });
});
