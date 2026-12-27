import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TenantOverlayContent } from "./tenant-overlay";

vi.mock("@multica/views/platform", () => ({
  DragStrip: () => <div data-testid="drag-strip" />,
}));

vi.mock("@multica/views/tenant", () => ({
  TenantSurfaceView: ({ path }: { path: string }) => (
    <div data-testid="tenant-surface" data-path={path} />
  ),
}));

afterEach(cleanup);

describe("TenantOverlayContent", () => {
  it("renders the apply wizard through the shared surface host", () => {
    render(<TenantOverlayContent overlay={{ type: "apply" }} />);
    expect(screen.getByTestId("drag-strip")).toBeInTheDocument();
    expect(screen.getByTestId("tenant-surface")).toHaveAttribute("data-path", "/apply");
  });

  it("forwards tenant and platform console paths to the shared surface host", () => {
    const { rerender } = render(
      <TenantOverlayContent overlay={{ type: "tenants", path: "/tenants/t1/members?tab=pending" }} />,
    );
    expect(screen.getByTestId("tenant-surface")).toHaveAttribute(
      "data-path",
      "/tenants/t1/members?tab=pending",
    );

    rerender(
      <TenantOverlayContent overlay={{ type: "tenants", path: "/platform/audit?tenant_id=t1" }} />,
    );
    expect(screen.getByTestId("tenant-surface")).toHaveAttribute(
      "data-path",
      "/platform/audit?tenant_id=t1",
    );
  });
});
