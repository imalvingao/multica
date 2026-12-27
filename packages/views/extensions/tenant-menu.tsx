import type { ComponentType } from "react";
import type { Workspace } from "@multica/core/types";

/**
 * Tenant navigation contributions shared by Web and Desktop shells. The layout
 * package renders these slots without importing tenant queries or components;
 * `@multica/views/tenant` registers the implementation at app start (see
 * `registerTenantViews`).
 */
export interface TenantWorkspaceGroup {
  key: string;
  tenant: { id: string; name: string; status: string } | null;
  workspaces: readonly Workspace[];
}

export interface TenantWorkspaceGrouping {
  enabled: boolean;
  groups: readonly TenantWorkspaceGroup[];
}

export interface TenantMenuExtension {
  /** Signed-in account menu entries: platform console, tenant console, apply. */
  AccountMenuItems: ComponentType;
  /** Groups the rail's workspace list by enterprise when tenant mode is on. */
  useWorkspaceGroups: (workspaces: readonly Workspace[]) => TenantWorkspaceGrouping;
  /** Enterprise heading above a grouped set of rail workspace entries. */
  WorkspaceGroupLabel: ComponentType<{ group: TenantWorkspaceGroup }>;
  /** Extra rail menu entries (the "request to join a workspace" link). */
  RailMenuItems: ComponentType;
}

let extension: TenantMenuExtension | null = null;

/** Called once at app start, before the first render. */
export function registerTenantMenuExtension(next: TenantMenuExtension | null): void {
  extension = next;
}

export function getTenantMenuExtension(): TenantMenuExtension | null {
  return extension;
}
