import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TenantSurfaceView } from "./surface";

vi.mock("../apply", () => ({
  ApplyPage: () => <div data-testid="apply" />,
}));

vi.mock("../platform-console", () => ({
  PlatformTenantsPage: () => <div data-testid="platform-tenants" />,
  PlatformTenantDetailPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="platform-tenant" data-tenant-id={tenantId} />
  ),
  PlatformApplicationsPage: () => <div data-testid="platform-applications" />,
  PlatformApplicationDetailPage: ({ applicationId }: { applicationId: string }) => (
    <div data-testid="platform-application" data-application-id={applicationId} />
  ),
  PlatformAuditPage: ({ initialTenantId }: { initialTenantId?: string }) => (
    <div data-testid="platform-audit" data-initial-tenant-id={initialTenantId ?? ""} />
  ),
  PlatformContentPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="platform-content" data-tenant-id={tenantId} />
  ),
  PlatformContentWorkspacePage: ({
    tenantId,
    workspaceId,
  }: {
    tenantId: string;
    workspaceId: string;
  }) => (
    <div
      data-testid="platform-content-workspace"
      data-tenant-id={tenantId}
      data-workspace-id={workspaceId}
    />
  ),
  PlatformContentAgentPage: ({
    tenantId,
    agentId,
  }: {
    tenantId: string;
    agentId: string;
  }) => (
    <div
      data-testid="platform-content-agent"
      data-tenant-id={tenantId}
      data-agent-id={agentId}
    />
  ),
  PlatformContentPersonalAgentPage: ({
    tenantId,
    agentId,
  }: {
    tenantId: string;
    agentId: string;
  }) => (
    <div
      data-testid="platform-content-personal-agent"
      data-tenant-id={tenantId}
      data-agent-id={agentId}
    />
  ),
}));

vi.mock("./tenants-page", () => ({ TenantsHomePage: () => <div data-testid="tenants-home" /> }));
vi.mock("./overview-page", () => ({
  TenantOverviewPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-overview" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./directory-page", () => ({
  TenantDirectoryPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-directory" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./members-page", () => ({
  TenantMembersPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-members" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./invitations-page", () => ({
  TenantInvitationsPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-invitations" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./workspaces-page", () => ({
  TenantWorkspacesPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-workspaces" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./agents-page", () => ({
  TenantAgentsPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-agents" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./audit-page", () => ({
  TenantAuditPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-audit" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./migration-page", () => ({
  TenantMigrationPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-migration" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./settings-page", () => ({
  TenantSettingsPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-settings" data-tenant-id={tenantId} />
  ),
}));
vi.mock("./init-page", () => ({
  TenantInitPage: ({ tenantId }: { tenantId: string }) => (
    <div data-testid="tenant-init" data-tenant-id={tenantId} />
  ),
}));

afterEach(cleanup);

describe("TenantSurfaceView", () => {
  it("hosts the apply wizard and tenant home", () => {
    const { rerender } = render(<TenantSurfaceView path="/apply?from=login" />);
    expect(screen.getByTestId("apply")).toBeInTheDocument();

    rerender(<TenantSurfaceView path="/tenants" />);
    expect(screen.getByTestId("tenants-home")).toBeInTheDocument();
  });

  it("maps every tenant console section to its page and passes the decoded tenant id", () => {
    const cases: [string, string][] = [
      ["/tenants/ten-1", "tenant-overview"],
      ["/tenants/ten-1/directory", "tenant-directory"],
      ["/tenants/ten-1/members", "tenant-members"],
      ["/tenants/ten-1/invitations", "tenant-invitations"],
      ["/tenants/ten-1/workspaces", "tenant-workspaces"],
      ["/tenants/ten-1/agents", "tenant-agents"],
      ["/tenants/ten-1/audit", "tenant-audit"],
      ["/tenants/ten-1/migration", "tenant-migration"],
      ["/tenants/ten-1/settings?tab=access", "tenant-settings"],
      ["/tenants/ten-1/init?tab=model-api", "tenant-init"],
      // Unknown sections fall back to the overview inside the console shell.
      ["/tenants/ten-1/unknown", "tenant-overview"],
    ];
    for (const [path, testId] of cases) {
      const { unmount } = render(<TenantSurfaceView path={path} />);
      const page = screen.getByTestId(testId);
      expect(page).toHaveAttribute("data-tenant-id", "ten-1");
      unmount();
    }

    render(<TenantSurfaceView path="/tenants/ten%201/members" />);
    expect(screen.getByTestId("tenant-members")).toHaveAttribute("data-tenant-id", "ten 1");
  });

  it("maps platform routes including content drill-downs", () => {
    const cases: [string, string, Record<string, string>][] = [
      ["/platform/tenants", "platform-tenants", {}],
      ["/platform/tenants/t1", "platform-tenant", { "data-tenant-id": "t1" }],
      ["/platform/applications", "platform-applications", {}],
      ["/platform/applications/app-1", "platform-application", { "data-application-id": "app-1" }],
      ["/platform/content/t1", "platform-content", { "data-tenant-id": "t1" }],
      [
        "/platform/content/t1/workspaces/ws1",
        "platform-content-workspace",
        { "data-tenant-id": "t1", "data-workspace-id": "ws1" },
      ],
      [
        "/platform/content/t1/agents/a1",
        "platform-content-agent",
        { "data-tenant-id": "t1", "data-agent-id": "a1" },
      ],
      [
        "/platform/content/t1/personal-agents/a2",
        "platform-content-personal-agent",
        { "data-tenant-id": "t1", "data-agent-id": "a2" },
      ],
    ];
    for (const [path, testId, attrs] of cases) {
      const { unmount } = render(<TenantSurfaceView path={path} />);
      const page = screen.getByTestId(testId);
      for (const [name, value] of Object.entries(attrs)) {
        expect(page).toHaveAttribute(name, value);
      }
      unmount();
    }
  });

  it("passes the audit tenant filter from the query string or the server-provided override", () => {
    const { rerender } = render(<TenantSurfaceView path="/platform/audit?tenant_id=t%201" />);
    expect(screen.getByTestId("platform-audit")).toHaveAttribute("data-initial-tenant-id", "t 1");

    rerender(
      <TenantSurfaceView path="/platform/audit?tenant_id=query-tenant" initialAuditTenantId="server-tenant" />,
    );
    expect(screen.getByTestId("platform-audit")).toHaveAttribute(
      "data-initial-tenant-id",
      "server-tenant",
    );

    rerender(<TenantSurfaceView path="/platform/audit" />);
    expect(screen.getByTestId("platform-audit")).toHaveAttribute("data-initial-tenant-id", "");
  });

  it("renders nothing for paths outside the tenant surfaces", () => {
    const { container } = render(<TenantSurfaceView path="/acme/issues" />);
    expect(container).toBeEmptyDOMElement();
  });
});
