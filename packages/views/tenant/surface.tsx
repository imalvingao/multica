"use client";

import { resolveTenantSurfacePath, type TenantSurfaceRoute } from "@multica/core/tenant/entries";
import { ApplyPage } from "../apply";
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
} from "../platform-console";
import {
  TenantCollabAcceptancesPage,
  TenantCollabChecksPage,
  TenantCollabTemplatesPage,
} from "../collab";
import { TenantAgentsPage } from "./agents-page";
import { TenantAuditPage } from "./audit-page";
import { TenantDirectoryPage } from "./directory-page";
import { TenantInvitationsPage } from "./invitations-page";
import { TenantMembersPage } from "./members-page";
import { TenantMigrationPage } from "./migration-page";
import { TenantOverviewPage } from "./overview-page";
import { TenantSettingsPage } from "./settings-page";
import { TenantInitPage } from "./init-page";
import { TenantWorkspacesPage } from "./workspaces-page";
import { TenantsHomePage } from "./tenants-page";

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
    case "collab/templates":
      return <TenantCollabTemplatesPage tenantId={tenantId} />;
    case "collab/checks":
      return <TenantCollabChecksPage tenantId={tenantId} />;
    case "collab/acceptances":
      return <TenantCollabAcceptancesPage tenantId={tenantId} />;
    case "agents":
      return <TenantAgentsPage tenantId={tenantId} />;
    case "audit":
      return <TenantAuditPage tenantId={tenantId} />;
    case "migration":
      return <TenantMigrationPage tenantId={tenantId} />;
    case "settings":
      return <TenantSettingsPage tenantId={tenantId} />;
    case "init":
      return <TenantInitPage tenantId={tenantId} />;
    default:
      // Unknown sections (and the bare tenant path) fall back to overview so a
      // stale bookmark still lands inside the tenant console.
      return <TenantOverviewPage tenantId={tenantId} />;
  }
}

function SurfaceRouteContent({
  route,
  auditTenantId,
}: {
  route: TenantSurfaceRoute;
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
        <PlatformContentPersonalAgentPage
          tenantId={route.tenantId}
          agentId={route.agentId}
        />
      );
  }
}

/**
 * Shared Web/Desktop view host for every tenant surface path (`/apply`,
 * `/tenants/*`, `/platform/*`). Web routes and the Desktop window overlay both
 * render through here, so path parsing and page selection cannot drift between
 * the two entries. Hosts own their scroll container and Desktop's DragStrip.
 */
export function TenantSurfaceView({
  path,
  initialAuditTenantId,
}: {
  path: string;
  initialAuditTenantId?: string;
}) {
  const route = resolveTenantSurfacePath(path);
  if (!route) return null;
  const queryIndex = path.indexOf("?");
  const search =
    queryIndex === -1
      ? null
      : new URLSearchParams(path.slice(queryIndex + 1).split("#")[0]);
  const auditTenantId = initialAuditTenantId ?? search?.get("tenant_id") ?? undefined;
  return <SurfaceRouteContent route={route} auditTenantId={auditTenantId} />;
}
