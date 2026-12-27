import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

const nav = vi.hoisted(() => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn((url: string) => {
    throw new Error(`NEXT_REDIRECT:${url}`);
  }),
}));

vi.mock("next/navigation", () => nav);

vi.mock("@multica/views/tenant", () => ({
  TenantSurfaceView: ({ path, initialAuditTenantId }: { path: string; initialAuditTenantId?: string }) => (
    <div
      data-testid="tenant-surface"
      data-path={path}
      data-audit-tenant={initialAuditTenantId ?? ""}
    />
  ),
}));

import TenantCatchAllRoutePage from "./page";
import PlatformCatchAllRoutePage from "../../platform/[[...slug]]/page";
import ApplyRoutePage from "../../apply/page";

describe("/tenants catch-all route", () => {
  it("renders valid tenant deep links in a page-owned scroll container", async () => {
    const element = await TenantCatchAllRoutePage({
      params: Promise.resolve({ slug: ["t1", "members"] }),
    });
    render(element);
    const surface = screen.getByTestId("tenant-surface");
    expect(surface).toHaveAttribute("data-path", "/tenants/t1/members");
    expect(surface.parentElement).toHaveClass("h-full", "overflow-y-auto");
  });

  it("renders the tenants home", async () => {
    const element = await TenantCatchAllRoutePage({ params: Promise.resolve({}) });
    render(element);
    expect(screen.getByTestId("tenant-surface")).toHaveAttribute("data-path", "/tenants");
  });

  it("keeps stale tenant section links on the shared surface", async () => {
    const element = await TenantCatchAllRoutePage({
      params: Promise.resolve({ slug: ["t1", "legacy-section"] }),
    });
    render(element);
    expect(screen.getByTestId("tenant-surface")).toHaveAttribute(
      "data-path",
      "/tenants/t1/legacy-section",
    );
    expect(nav.notFound).not.toHaveBeenCalled();
  });
});

describe("/platform catch-all route", () => {
  it("redirects /platform to the tenant list", async () => {
    await expect(
      PlatformCatchAllRoutePage({
        params: Promise.resolve({}),
        searchParams: Promise.resolve({}),
      }),
    ).rejects.toThrow("NEXT_REDIRECT:/platform/tenants");
    expect(nav.redirect).toHaveBeenCalledWith("/platform/tenants");
  });

  it("forwards platform routes and the audit tenant filter", async () => {
    const element = await PlatformCatchAllRoutePage({
      params: Promise.resolve({ slug: ["audit"] }),
      searchParams: Promise.resolve({ tenant_id: "t1" }),
    });
    render(element);
    const surface = screen.getByTestId("tenant-surface");
    expect(surface).toHaveAttribute("data-path", "/platform/audit");
    expect(surface).toHaveAttribute("data-audit-tenant", "t1");
    expect(surface.parentElement).toHaveClass("h-full", "overflow-y-auto");
  });

  it("rejects non-platform or unknown routes", async () => {
    await expect(
      PlatformCatchAllRoutePage({
        params: Promise.resolve({ slug: ["not-a-route"] }),
        searchParams: Promise.resolve({}),
      }),
    ).rejects.toThrow("NEXT_NOT_FOUND");
  });
});

describe("/apply route", () => {
  it("renders the shared apply surface", () => {
    render(<ApplyRoutePage />);
    const surface = screen.getByTestId("tenant-surface");
    expect(surface).toHaveAttribute("data-path", "/apply");
    expect(surface.parentElement).toHaveClass("h-full", "overflow-y-auto");
  });
});
