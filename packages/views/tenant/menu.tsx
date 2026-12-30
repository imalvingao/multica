"use client";

import { useContext, useMemo } from "react";
import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { Building2, Shield, UserPlus } from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { useTenantConfig, useTenantMode } from "@multica/core/config";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { myTenantsOptions, platformMeOptions } from "@multica/core/tenant/queries";
import type { MyTenant } from "@multica/core/tenant/schema";
import type { Workspace } from "@multica/core/types";
import {
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import type {
  TenantMenuExtension,
  TenantWorkspaceGroup,
  TenantWorkspaceGrouping,
} from "../extensions";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { TenantStatusBadge } from "./shared";

// Stable empty defaults: an inline `= []` is a new array every render.
const EMPTY_TENANTS: MyTenant[] = [];

/**
 * Account menu entries for the tenant surfaces. Mounted by `AccountMenu` via
 * the tenant menu registry, so the layout shell knows nothing about tenants.
 */
export function TenantAccountMenuItems() {
  const { t: tt } = useT("tenant");
  const user = useAuthStore((s) => s.user);
  const tenantMode = useTenantMode();
  const tenantConfig = useTenantConfig();
  const hasQueryClient = useContext(QueryClientContext) != null;
  const enabled = !!user && tenantMode !== "legacy" && hasQueryClient;
  const tenantList = useQuery({ ...myTenantsOptions(), enabled });
  const platformMe = useQuery({
    ...platformMeOptions(),
    enabled: enabled && tenantConfig.platform_console_enabled,
  });
  if (!enabled) return null;

  const showPlatformConsole = !!platformMe.data?.is_platform_admin;
  const showTenantConsole = (tenantList.data?.length ?? 0) > 0;
  const showApply = tenantConfig.onboarding_enabled && !showTenantConsole;
  if (!showPlatformConsole && !showTenantConsole && !showApply) return null;
  return (
    <>
      {showPlatformConsole ? (
        <DropdownMenuItem render={<AppLink href={paths.platformTenants()} />}>
          <Shield />
          <span>{tt(($) => $.platform.title)}</span>
        </DropdownMenuItem>
      ) : null}
      {showTenantConsole ? (
        <DropdownMenuItem render={<AppLink href={paths.tenants()} />}>
          <Building2 />
          <span>{tt(($) => $.nav.tenantConsole)}</span>
        </DropdownMenuItem>
      ) : null}
      {showApply ? (
        <DropdownMenuItem render={<AppLink href={paths.apply()} />}>
          <Building2 />
          <span>{tt(($) => $.nav.apply)}</span>
        </DropdownMenuItem>
      ) : null}
    </>
  );
}

/** Groups the rail's workspace list under the caller's enterprises. */
export function useTenantWorkspaceGroups(workspaces: readonly Workspace[]): TenantWorkspaceGrouping {
  const tenantMode = useTenantMode();
  const tenantEnabled = tenantMode !== "legacy";
  const userId = useAuthStore((s) => s.user?.id);
  const { data: tenants = EMPTY_TENANTS } = useQuery({
    ...myTenantsOptions(),
    enabled: !!userId && tenantEnabled,
  });

  return useMemo<TenantWorkspaceGrouping>(() => {
    if (!tenantEnabled) {
      return {
        enabled: false,
        groups: [{ key: "all", tenant: null, workspaces }],
      };
    }
    const byWorkspace = new Map<string, MyTenant>();
    for (const tenant of tenants) {
      for (const id of tenant.workspace_ids) {
        if (!byWorkspace.has(id)) byWorkspace.set(id, tenant);
      }
    }
    const groups: TenantWorkspaceGroup[] = [];
    for (const tenant of tenants) {
      const scoped = workspaces.filter((ws) => byWorkspace.get(ws.id)?.id === tenant.id);
      if (scoped.length > 0) {
        groups.push({
          key: tenant.id,
          tenant: { id: tenant.id, name: tenant.name, status: tenant.status },
          workspaces: scoped,
        });
      }
    }
    const unassigned = workspaces.filter((ws) => !byWorkspace.has(ws.id));
    if (unassigned.length > 0) {
      groups.push({ key: "unassigned", tenant: null, workspaces: unassigned });
    }
    return { enabled: true, groups };
  }, [tenantEnabled, tenants, workspaces]);
}

/** Enterprise heading above a grouped set of workspace rows in the rail menu. */
export function TenantWorkspaceGroupLabel({ group }: { group: TenantWorkspaceGroup }) {
  const { t: tenantT } = useT("tenant");
  return (
    <DropdownMenuLabel
      className="flex items-center justify-between gap-2 text-caption text-muted-foreground"
      data-testid={`workspace-group-${group.key}`}
    >
      <span className="min-w-0 truncate">
        {group.tenant
          ? group.tenant.name || group.tenant.id
          : tenantT(($) => $.workspace.unassignedGroup)}
      </span>
      {group.tenant ? <TenantStatusBadge status={group.tenant.status} /> : null}
    </DropdownMenuLabel>
  );
}

/** "Request to join a workspace" entry for tenant mode; hidden from guests. */
export function TenantRailMenuItems() {
  const { t: tenantT } = useT("tenant");
  const tenantMode = useTenantMode();
  const workspace = useCurrentWorkspace();
  const guest = useIsGuest(workspace?.id);
  if (tenantMode === "legacy" || guest) return null;
  return (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuGroup>
        <DropdownMenuItem render={<AppLink href={paths.tenants()} />}>
          <UserPlus />
          <span className="min-w-0 flex-1 truncate">
            {tenantT(($) => $.workspace.requestJoinWorkspace)}
          </span>
        </DropdownMenuItem>
      </DropdownMenuGroup>
    </>
  );
}

export const tenantMenuExtension: TenantMenuExtension = {
  AccountMenuItems: TenantAccountMenuItems,
  useWorkspaceGroups: useTenantWorkspaceGroups,
  WorkspaceGroupLabel: TenantWorkspaceGroupLabel,
  RailMenuItems: TenantRailMenuItems,
};
