import { ApplyPage } from "@multica/views/apply";
import { DragStrip } from "@multica/views/platform";
import {
  PlatformApplicationDetailPage,
  PlatformApplicationsPage,
  PlatformAuditPage,
  PlatformContentAgentPage,
  PlatformContentPage,
  PlatformContentPersonalAgentPage,
  PlatformContentWorkspacePage,
  PlatformTenantDetailPage,
  PlatformTenantsPage,
} from "@multica/views/platform-console";
import {
  TenantAgentsPage,
  TenantAuditPage,
  TenantDirectoryPage,
  TenantInvitationsPage,
  TenantMembersPage,
  TenantMigrationPage,
  TenantOverviewPage,
  TenantSettingsPage,
  TenantWorkspacesPage,
  TenantsHomePage,
} from "@multica/views/tenant";
import type { WindowOverlay } from "@/stores/window-overlay-store";
import { parseTenantOverlayPath, type TenantOverlayRoute } from "./tenant-overlay-path";

type TenantOverlayData = Extract<WindowOverlay, { type: "apply" | "tenants" }>;

function auditTenantIdForPath(path: string): string | undefined {
  const queryIndex = path.indexOf("?");
  if (queryIndex === -1) return undefined;
  return new URLSearchParams(path.slice(queryIndex + 1).split("#")[0]).get("tenant_id") ?? undefined;
}

function TenantSectionContent({ tenantId, section }: { tenantId: string; section: string }) {
  switch (section) {
    case "directory":
      return <TenantDirectoryPage tenantId={tenantId} />;
    case "members":
      return <TenantMembersPage tenantId={tenantId} />;
    case "invitations":
      return <TenantInvitationsPage tenantId={tenantId} />;
    case "workspaces":
      return <TenantWorkspacesPage tenantId={tenantId} />;
    case "agents":
      return <TenantAgentsPage tenantId={tenantId} />;
    case "audit":
      return <TenantAuditPage tenantId={tenantId} />;
    case "migration":
      return <TenantMigrationPage tenantId={tenantId} />;
    case "settings":
      return <TenantSettingsPage tenantId={tenantId} />;
    default:
      return <TenantOverviewPage tenantId={tenantId} />;
  }
}

function TenantRouteContent({
  route,
  auditTenantId,
}: {
  route: TenantOverlayRoute;
  auditTenantId: string | undefined;
}) {
  switch (route.kind) {
    case "apply":
      return <ApplyPage />;
    case "tenants":
      return <TenantsHomePage />;
    case "tenant":
      return <TenantSectionContent tenantId={route.tenantId} section={route.section} />;
    case "platform-tenants":
      return <PlatformTenantsPage />;
    case "platform-tenant":
      return <PlatformTenantDetailPage tenantId={route.tenantId} />;
    case "platform-applications":
      return <PlatformApplicationsPage />;
    case "platform-application":
      return <PlatformApplicationDetailPage applicationId={route.applicationId} />;
    case "platform-audit":
      return <PlatformAuditPage initialTenantId={auditTenantId} />;
    case "platform-content":
      return <PlatformContentPage tenantId={route.tenantId} />;
    case "platform-content-workspace":
      return (
        <PlatformContentWorkspacePage
          tenantId={route.tenantId}
          workspaceId={route.workspaceId}
        />
      );
    case "platform-content-agent":
      return <PlatformContentAgentPage tenantId={route.tenantId} agentId={route.agentId} />;
    case "platform-content-personal-agent":
      return (
        <PlatformContentPersonalAgentPage tenantId={route.tenantId} agentId={route.agentId} />
      );
  }
}

/**
 * Full-window host for the self-service apply wizard, enterprise console, and
 * platform console. Desktop navigation routes `/apply`, `/tenants/*`, and
 * `/platform/*` here instead of into the workspace tab store, matching the
 * Web/Desktop shared surface requirement while keeping those routes outside
 * workspace-scoped tabs.
 */
export function TenantOverlayContent({ overlay }: { overlay: TenantOverlayData }) {
  const path = overlay.type === "apply" ? "/apply" : overlay.path;
  const route = parseTenantOverlayPath(path);
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DragStrip />
      <div className="min-h-0 flex-1 overflow-y-auto bg-background">
        <TenantRouteContent route={route} auditTenantId={auditTenantIdForPath(path)} />
      </div>
    </div>
  );
}
