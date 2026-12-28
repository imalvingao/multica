import { ApplyPage } from "@multica/views/apply";
import { DragStrip } from "@multica/views/platform";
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
import {
  TenantCollabAcceptancesPage,
  TenantCollabChecksPage,
  TenantCollabTemplatesPage,
} from "@multica/views/collab";
import type { WindowOverlay } from "@/stores/window-overlay-store";
import { parseTenantOverlayPath, type TenantOverlayRoute } from "./tenant-overlay-path";

type TenantOverlayData = Extract<WindowOverlay, { type: "apply" | "tenants" }>;

function TenantRouteContent({ route }: { route: TenantOverlayRoute }) {
  if (route.kind === "apply") return <ApplyPage />;
  if (route.kind === "tenants") return <TenantsHomePage />;
  switch (route.section) {
    case "directory":
      return <TenantDirectoryPage tenantId={route.tenantId} />;
    case "members":
      return <TenantMembersPage tenantId={route.tenantId} />;
    case "invitations":
      return <TenantInvitationsPage tenantId={route.tenantId} />;
    case "workspaces":
      return <TenantWorkspacesPage tenantId={route.tenantId} />;
    case "collab/templates":
      return <TenantCollabTemplatesPage tenantId={route.tenantId} />;
    case "collab/checks":
      return <TenantCollabChecksPage tenantId={route.tenantId} />;
    case "collab/acceptances":
      return <TenantCollabAcceptancesPage tenantId={route.tenantId} />;
    case "agents":
      return <TenantAgentsPage tenantId={route.tenantId} />;
    case "audit":
      return <TenantAuditPage tenantId={route.tenantId} />;
    case "migration":
      return <TenantMigrationPage tenantId={route.tenantId} />;
    case "settings":
      return <TenantSettingsPage tenantId={route.tenantId} />;
    default:
      return <TenantOverviewPage tenantId={route.tenantId} />;
  }
}

/**
 * Full-window host for the self-service apply wizard and enterprise console.
 * Desktop navigation routes `/apply` and `/tenants/*` here instead of into the
 * workspace tab store, matching the architecture's Web/Desktop shared surface
 * requirement while keeping those routes outside workspace-scoped tabs.
 */
export function TenantOverlayContent({ overlay }: { overlay: TenantOverlayData }) {
  const route = parseTenantOverlayPath(
    overlay.type === "apply" ? "/apply" : overlay.path,
  );
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DragStrip />
      <div className="min-h-0 flex-1 overflow-y-auto bg-background">
        <TenantRouteContent route={route} />
      </div>
    </div>
  );
}
