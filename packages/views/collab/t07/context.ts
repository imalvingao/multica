"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceSlug, useCurrentWorkspace, paths } from "@multica/core/paths";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import type { Project, Workspace } from "@multica/core/types";
import { scopeQueryParams, type CollabScope, type CollabScopeKind } from "@multica/core/collab/t07";
import { workspaceCollabPaths, type CollabPaths } from "./paths";

/**
 * Resolves the tenant + workspace context the collab pages run under. Tenant
 * console routes pass `tenantId` explicitly; workspace routes fall back to
 * the active tenant context and the current workspace's tenant.
 */
export function useCollabContext(tenantIdProp?: string) {
  const activeTenantId = useCurrentTenantId();
  const workspace = useCurrentWorkspace();
  const slug = useWorkspaceSlug();
  const tenantId = tenantIdProp || activeTenantId || workspace?.tenant_id || "";
  const workspaceId = workspace?.id ?? "";

  const { data: workspaces = [] } = useQuery({
    ...workspaceListOptions(),
    enabled: !!tenantId,
  });

  const tenantWorkspaces = useMemo(
    () => workspaces.filter((w) => !tenantId || !w.tenant_id || w.tenant_id === tenantId),
    [workspaces, tenantId],
  );

  return {
    tenantId,
    workspaceId,
    workspace: workspace ?? null,
    workspaces: tenantWorkspaces,
    slug,
    hasTenant: tenantId.length > 0,
  };
}

/** Raw scope selection state kept in forms before it becomes a complete `CollabScope`. */
export interface ScopeDraft {
  kind: CollabScopeKind;
  tenantId: string;
  workspaceId: string;
  projectId: string;
}

export function defaultScopeDraft(ctx: {
  tenantId: string;
  workspaceId: string;
}): ScopeDraft {
  return {
    kind: ctx.workspaceId ? "workspace" : "tenant",
    tenantId: ctx.tenantId,
    workspaceId: ctx.workspaceId,
    projectId: "",
  };
}

export function scopeDraftFromScope(scope: CollabScope): ScopeDraft {
  return {
    kind: scope.kind,
    tenantId: scope.tenant_id,
    workspaceId: scope.workspace_id ?? "",
    projectId: scope.project_id ?? "",
  };
}

export function scopeDraftToScope(draft: ScopeDraft): CollabScope | null {
  if (!draft.tenantId) return null;
  if (draft.kind === "tenant") return { kind: "tenant", tenant_id: draft.tenantId };
  if (!draft.workspaceId) return null;
  if (draft.kind === "workspace") {
    return {
      kind: "workspace",
      tenant_id: draft.tenantId,
      workspace_id: draft.workspaceId,
    };
  }
  if (!draft.projectId) return null;
  return {
    kind: "project",
    tenant_id: draft.tenantId,
    workspace_id: draft.workspaceId,
    project_id: draft.projectId,
  };
}

/** Resolves a workspace + project picker list for the scope selector. */
export function useScopePickers(
  tenantId: string,
  workspaces: Workspace[],
  workspaceId: string,
): { workspaces: Workspace[]; projects: Project[] } {
  const { data: projects = [] } = useQuery({
    ...projectListOptions(workspaceId),
    enabled: !!workspaceId,
  });
  return useMemo(
    () => ({
      workspaces: tenantId ? workspaces : [],
      projects: workspaceId ? projects : [],
    }),
    [tenantId, workspaces, workspaceId, projects],
  );
}

/** Workspace-route default paths. */
export function workspacePathsFor(slug: string | null): CollabPaths | null {
  if (!slug) return null;
  return workspaceCollabPaths(paths.workspace(slug));
}

/** Page-level resolver: tenant context, current workspace list, and route paths. */
export function useCollabPageContext(tenantIdProp?: string, pathsProp?: CollabPaths) {
  const ctx = useCollabContext(tenantIdProp);
  const resolvedPaths: CollabPaths | null =
    pathsProp ?? (ctx.slug ? workspaceCollabPaths(paths.workspace(ctx.slug)) : null);
  return { ...ctx, paths: resolvedPaths };
}

/**
 * Reads a deep-linked scope from the URL query (`scope_kind`, `tenant_id`,
 * `workspace_id`, `project_id`) and falls back to the route context.
 */
export function readExplicitScopeDraft(
  ctx: { tenantId: string; workspaceId: string },
  search?: string,
): ScopeDraft | null {
  const query = search ?? (typeof window !== "undefined" ? window.location.search : "");
  if (!query) return null;
  const params = new URLSearchParams(query);
  const kind = params.get("scope_kind");
  if (kind !== "tenant" && kind !== "workspace" && kind !== "project") return null;
  const tenantId = params.get("tenant_id") || ctx.tenantId;
  const workspaceId = params.get("workspace_id") || (kind === "tenant" ? "" : ctx.workspaceId);
  const projectId = kind === "project" ? params.get("project_id") || "" : "";
  return { kind, tenantId, workspaceId, projectId };
}

export function readInitialScopeDraft(
  ctx: { tenantId: string; workspaceId: string; workspaces: Array<{ id: string }> },
  search?: string,
): ScopeDraft {
  return readExplicitScopeDraft(ctx, search) ?? defaultScopeDraft(ctx);
}

/**
 * Initial draft for create forms: creation requires an explicitly chosen
 * scope (REQ P2-IV-05), so only a deep-linked scope pre-fills the control;
 * otherwise the workspace picker starts empty and must be chosen.
 */
export function emptyCreateScopeDraft(ctx: { tenantId: string }): ScopeDraft {
  return { kind: "workspace", tenantId: ctx.tenantId, workspaceId: "", projectId: "" };
}

export function withScopeQuery(
  href: string,
  scope: CollabScope | null,
  extra?: Record<string, string>,
): string {
  if (!scope) return href;
  const params = new URLSearchParams(scopeQueryParams(scope));
  if (extra) {
    for (const [key, value] of Object.entries(extra)) params.set(key, value);
  }
  return `${href}?${params.toString()}`;
}
