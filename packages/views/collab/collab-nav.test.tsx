import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup } from "@testing-library/react";
import { COLLAB_NAV_DESTINATIONS, collabEntryHref } from "@multica/core/collab/nav";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { SidebarProvider } from "@multica/ui/components/ui/sidebar";
import { renderWithI18n } from "../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { AppShellProvider } from "../layout/app-shell-context";
import { CollapsedNavTrigger } from "../layout/page-header";
import { CollabShell } from "./collab-nav";

const originalInnerWidth = window.innerWidth;

function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    writable: true,
    value: width,
  });
}

afterEach(() => {
  cleanup();
  setViewportWidth(originalInnerWidth);
});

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

function renderCollab(
  pathname = "/acme/collab/overview",
  {
    externalTrigger = false,
    children = <div data-testid="collab-child" />,
    shell = null as boolean | null,
  } = {},
) {
  const body = <CollabShell>{children}</CollabShell>;
  return renderWithI18n(
    <SidebarProvider hasExternalTrigger={externalTrigger}>
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={adapter(pathname)}>
          {shell === null ? body : <AppShellProvider v1Enabled={shell}>{body}</AppShellProvider>}
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </SidebarProvider>,
  );
}

describe("CollabNavPanel destinations", () => {
  it("renders the ordered vertical first-level menu with overview first and no notices entry", () => {
    setViewportWidth(1280);
    const { container } = renderCollab();
    const panel = container.querySelector<HTMLElement>('[data-slot="collab-nav-panel"]');
    expect(panel).not.toBeNull();
    const links = Array.from(
      panel!.querySelectorAll<HTMLAnchorElement>("[data-collab-destination]"),
    );
    expect(COLLAB_NAV_DESTINATIONS).toHaveLength(18);
    expect(links.map((link) => link.getAttribute("data-collab-destination"))).toEqual(
      COLLAB_NAV_DESTINATIONS.map((destination) => destination.key),
    );
    expect(links[0]).toHaveAttribute("data-collab-destination", "overview");
    expect(links[0]).toHaveAttribute("href", collabEntryHref("acme"));
    expect(links[0]).toHaveAttribute("href", "/acme/collab/overview");
    expect(links.some((link) => link.getAttribute("data-collab-destination") === "notices")).toBe(
      false,
    );
    for (const [index, destination] of COLLAB_NAV_DESTINATIONS.entries()) {
      expect(links[index]).toHaveAttribute("href", destination.href("acme"));
      expect(links[index]).toHaveAttribute("data-permission", destination.permissionKey);
    }
  });

  it("marks the active destination current", () => {
    setViewportWidth(1280);
    const { container } = renderCollab("/acme/collab/sync");
    const active = container.querySelectorAll('[aria-current="page"]');
    expect(active).toHaveLength(1);
    expect(active[0]).toHaveAttribute("data-collab-destination", "sync");
  });

  it("keeps the destinations only in the vertical menu, with no horizontal strip", () => {
    setViewportWidth(1280);
    const { container } = renderCollab("/acme/collab/overview");
    expect(container.querySelector('[data-slot="collab-nav"]')).toBeNull();
    const panels = container.querySelectorAll('[data-slot="collab-nav-panel"]');
    expect(panels).toHaveLength(1);
    expect(container.querySelectorAll("[data-collab-destination]")).toHaveLength(18);
    for (const link of container.querySelectorAll("[data-collab-destination]")) {
      expect(panels[0]!.contains(link)).toBe(true);
    }
  });
  it("uses the in-page vertical column in V1 and leaves the panel to the classic shell", () => {
    setViewportWidth(1280);
    const v1 = renderCollab("/acme/collab/overview", { shell: true });
    const v1Panel = v1.container.querySelector('[data-slot="collab-nav-panel"]');
    expect(v1Panel).not.toBeNull();
    expect(v1Panel!.closest('[data-slot="list-column"]')).not.toBeNull();
    v1.unmount();

    const classic = renderCollab("/acme/collab/overview", { shell: false });
    expect(classic.container.querySelector('[data-slot="collab-nav-panel"]')).toBeNull();
  });
});

describe("CollabShell compact-layout trigger", () => {
  it("renders the nav trigger in its own top chrome below the compact breakpoint", () => {
    setViewportWidth(390);
    const { container } = renderCollab();
    const wrapper = container.querySelector<HTMLElement>('[data-slot="collab-compact-nav"]');
    expect(wrapper).not.toBeNull();
    expect(wrapper!.querySelector("[data-sidebar='trigger']")).not.toBeNull();
    expect(container.querySelector('[data-testid="collab-child"]')).not.toBeNull();
  });

  it("does not render compact chrome at desktop widths", () => {
    setViewportWidth(1280);
    const { container } = renderCollab();
    expect(container.querySelector('[data-slot="collab-compact-nav"]')).toBeNull();
  });

  it("does not duplicate a trigger owned by the surrounding shell", () => {
    setViewportWidth(390);
    const { container } = renderCollab("/acme/collab/overview", { externalTrigger: true });
    expect(container.querySelector("[data-sidebar='trigger']")).toBeNull();
  });

  it("suppresses page-header triggers inside the shell so only one remains", () => {
    setViewportWidth(390);
    const { container } = renderCollab("/acme/collab/overview", {
      children: <CollapsedNavTrigger />,
    });
    expect(container.querySelectorAll("[data-sidebar='trigger']")).toHaveLength(1);
  });
});
