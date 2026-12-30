import { describe, expect, it, vi } from "vitest";
import { COLLAB_NAV_DESTINATIONS } from "@multica/core/collab/nav";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { CollabNav } from "./collab-nav";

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

function renderCollabNav(externalTrigger = false) {
  return renderWithI18n(
    <SidebarProvider hasExternalTrigger={externalTrigger}>
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={adapter("/acme/collab/sync")}>
          <CollabNav />
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </SidebarProvider>,
  );
}

describe("CollabNav compact-layout trigger", () => {
  it("renders the nav trigger in its own top chrome", () => {
    const { container } = renderCollabNav();
    const nav = container.querySelector<HTMLElement>('[data-slot="collab-nav"]')!;
    const trigger = nav.querySelector("[data-sidebar='trigger']");
    expect(trigger).not.toBeNull();
    expect(nav.firstElementChild).toBe(trigger);
  });

  it("does not duplicate a trigger owned by the surrounding shell", () => {
    const { container } = renderCollabNav(true);
    expect(container.querySelector("[data-sidebar='trigger']")).toBeNull();
  });
});

describe("CollabNav destinations", () => {
  it("keeps every collaboration destination reachable from the horizontal nav", () => {
    const { container } = renderCollabNav();
    const links = Array.from(
      container.querySelectorAll<HTMLAnchorElement>("[data-collab-destination]"),
    );
    expect(COLLAB_NAV_DESTINATIONS).toHaveLength(19);
    expect(links.map((link) => link.getAttribute("data-collab-destination"))).toEqual(
      COLLAB_NAV_DESTINATIONS.map((destination) => destination.key),
    );
    for (const [index, destination] of COLLAB_NAV_DESTINATIONS.entries()) {
      expect(links[index]).toHaveAttribute("href", destination.href("acme"));
      expect(links[index]).toHaveAttribute("data-permission", destination.permissionKey);
    }
  });

  it("marks the active destination current", () => {
    const { container } = renderCollabNav();
    const active = container.querySelectorAll('[aria-current="page"]');
    expect(active).toHaveLength(1);
    expect(active[0]).toHaveAttribute("data-collab-destination", "sync");
  });
});
