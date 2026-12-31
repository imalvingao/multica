"use client";

import { useMemo } from "react";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace, useWorkspaceSlug } from "@multica/core/paths";
import { useTenantGeneration } from "@multica/core/tenant/store";
import type { SplitQueryContext } from "@multica/core/collab/split";

/**
 * Split query context for the current workspace (ARC-MUL-372 §3.1): cache and
 * offline-draft keys carry tenant, workspace, project, user and permission
 * version so switching context never reuses another context's candidate tree.
 */
export function useSplitQueryContext(projectId?: string | null): SplitQueryContext {
  const workspace = useCurrentWorkspace();
  const userId = useAuthStore((state) => state.user?.id ?? null);
  const permissionVersion = useTenantGeneration();
  const tenantId = workspace?.tenant_id ?? null;
  const workspaceId = workspace?.id ?? null;
  const project = projectId ?? null;
  return useMemo(
    () => ({
      tenantId,
      workspaceId,
      projectId: project,
      userId,
      permissionVersion,
    }),
    [tenantId, workspaceId, project, userId, permissionVersion],
  );
}

/** True only when a workspace route and its workspace record are resolved. */
export function useSplitWorkspaceReady(): boolean {
  const slug = useWorkspaceSlug();
  const workspace = useCurrentWorkspace();
  return !!slug && !!workspace?.id;
}

/**
 * Alias kept for callers that name the cache-key context rather than the
 * query context; both derive the same tenant/workspace/project/user/permission
 * key so crossing contexts never reuses another context's candidate tree.
 */
export const useSplitCacheContext = useSplitQueryContext;
