import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

vi.mock("@multica/views/platform", () => ({
  DragStrip: () => <div data-testid="drag-strip" />,
}));

vi.mock("@multica/views/apply", () => ({
  ApplyPage: () => <div>apply-page</div>,
}));

vi.mock("@multica/views/tenant", () => ({
  TenantsHomePage: () => <div>tenants-home</div>,
  TenantAgentsPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-agents:{tenantId}</div>
  ),
  TenantAuditPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-audit:{tenantId}</div>
  ),
  TenantDirectoryPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-directory:{tenantId}</div>
  ),
  TenantInvitationsPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-invitations:{tenantId}</div>
  ),
  TenantMembersPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-members:{tenantId}</div>
  ),
  TenantMigrationPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-migration:{tenantId}</div>
  ),
  TenantOverviewPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-overview:{tenantId}</div>
  ),
  TenantSettingsPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-settings:{tenantId}</div>
  ),
  TenantWorkspacesPage: ({ tenantId }: { tenantId: string }) => (
    <div>tenant-workspaces:{tenantId}</div>
  ),
}));

vi.mock("@multica/views/platform-console", () => ({
  PlatformTenantsPage: () => <div>platform-tenants</div>,
  PlatformTenantDetailPage: ({ tenantId }: { tenantId: string }) => (
    <div>platform-tenant:{tenantId}</div>
  ),
  PlatformApplicationsPage: () => <div>platform-applications</div>,
  PlatformApplicationDetailPage: ({ applicationId }: { applicationId: string }) => (
    <div>platform-application:{applicationId}</div>
  ),
  PlatformAuditPage: ({ initialTenantId }: { initialTenantId?: string }) => (
    <div>platform-audit:{initialTenantId ?? "none"}</div>
  ),
  PlatformContentPage: ({ tenantId }: { tenantId: string }) => (
    <div>platform-content:{tenantId}</div>
  ),
  PlatformContentWorkspacePage: ({
    tenantId,
    workspaceId,
  }: {
    tenantId: string;
    workspaceId: string;
  }) => (
    <div>
      platform-content-workspace:{tenantId}:{workspaceId}
    </div>
  ),
  PlatformContentAgentPage: ({
    tenantId,
    agentId,
  }: {
    tenantId: string;
    agentId: string;
  }) => (
    <div>
      platform-content-agent:{tenantId}:{agentId}
    </div>
  ),
  PlatformContentPersonalAgentPage: ({
    tenantId,
    agentId,
  }: {
    tenantId: string;
    agentId: string;
  }) => (
    <div>
      platform-content-personal-agent:{tenantId}:{agentId}
    </div>
  ),
}));

import { TenantOverlayContent } from "./tenant-overlay";

function renderPath(path: string) {
  return render(<TenantOverlayContent overlay={{ type: "tenants", path }} />);
}

describe("TenantOverlayContent route mapping", () => {
  it.each([
    ["/apply", "apply-page"],
    ["/tenants", "tenants-home"],
    ["/tenants/t1", "tenant-overview:t1"],
    ["/tenants/t1/directory", "tenant-directory:t1"],
    ["/tenants/t1/members", "tenant-members:t1"],
    ["/tenants/t1/invitations", "tenant-invitations:t1"],
    ["/tenants/t1/workspaces", "tenant-workspaces:t1"],
    ["/tenants/t1/agents", "tenant-agents:t1"],
    ["/tenants/t1/audit", "tenant-audit:t1"],
    ["/tenants/t1/migration", "tenant-migration:t1"],
    ["/tenants/t1/settings", "tenant-settings:t1"],
    ["/tenants/t1/unknown", "tenant-overview:t1"],
    ["/platform", "platform-tenants"],
    ["/platform/tenants", "platform-tenants"],
    ["/platform/tenants/t1", "platform-tenant:t1"],
    ["/platform/applications", "platform-applications"],
    ["/platform/applications/app-1", "platform-application:app-1"],
    ["/platform/audit", "platform-audit:none"],
    ["/platform/audit?tenant_id=t1", "platform-audit:t1"],
    ["/platform/content/t1", "platform-content:t1"],
    ["/platform/content/t1/workspaces/ws1", "platform-content-workspace:t1:ws1"],
    ["/platform/content/t1/agents/agt-1", "platform-content-agent:t1:agt-1"],
    [
      "/platform/content/t1/personal-agents/agt-1",
      "platform-content-personal-agent:t1:agt-1",
    ],
    ["/platform/unknown", "tenants-home"],
  ])("maps %s to the matching page", (path, expected) => {
    renderPath(path);
    expect(screen.getByText(expected)).toBeInTheDocument();
    expect(screen.getByTestId("drag-strip")).toBeInTheDocument();
  });

  it("handles an apply overlay with no path", () => {
    render(<TenantOverlayContent overlay={{ type: "apply" }} />);
    expect(screen.getByText("apply-page")).toBeInTheDocument();
  });
});
