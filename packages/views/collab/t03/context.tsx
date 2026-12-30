"use client";

import { createContext, use, useCallback, useMemo, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  collabClient,
  makeScope,
  type CollabClient,
  type CollabQueryContext,
} from "@multica/core/collab/t03";
import { paths, useCurrentWorkspace, useWorkspaceSlug, type WorkspacePaths } from "@multica/core/paths";

const CollabClientContext = createContext<CollabClient | null>(null);

/**
 * Supplies the collaboration API client to the collab views. Production keeps
 * the default `api`-backed singleton; contract simulation and tests inject a
 * simulator-backed client.
 */
export function CollabClientProvider({
  client,
  children,
}: {
  client?: CollabClient | null;
  children: ReactNode;
}) {
  return (
    <CollabClientContext.Provider value={client ?? null}>
      {children}
    </CollabClientContext.Provider>
  );
}

export function useCollabClient(): CollabClient {
  return use(CollabClientContext) ?? collabClient;
}

/**
 * Query context for the collab queries: workspace-scoped key parts (workspace
 * id, resolved scope and a permission/workspace version so role or membership
 * changes drop cached permissions/actions).
 */
export function useCollabQueryContext(): CollabQueryContext {
  const workspace = useCurrentWorkspace();
  const workspaceId = workspace?.id ?? "";
  const tenantId = workspace?.tenant_id ?? "";
  const permissionVersion = workspace?.updated_at ?? "";
  return useMemo(
    () => ({
      workspaceId,
      scope: makeScope({
        tenantId,
        workspaceId: workspaceId || undefined,
      }),
      permissionVersion,
    }),
    [workspaceId, tenantId, permissionVersion],
  );
}

/** Path builders for the current workspace slug, or null when outside one. */
export function useCollabPaths(): WorkspacePaths | null {
  const slug = useWorkspaceSlug();
  return useMemo(() => (slug ? paths.workspace(slug) : null), [slug]);
}

/** Invalidate every collab query for the current workspace/scope. */
export function useInvalidateCollab() {
  const queryClient = useQueryClient();
  const ctx = useCollabQueryContext();
  return useCallback(
    () =>
      // List queries may be keyed by the requirement's project scope rather
      // than the workspace-scoped query context, so invalidate the workspace
      // prefix to cover every collab scope.
      queryClient.invalidateQueries({ queryKey: ["collab", ctx.workspaceId] }),
    [queryClient, ctx.workspaceId],
  );
}
