"use client";

import { useMemo, useSyncExternalStore } from "react";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { SplitQueryContext } from "@multica/core/collab/split";

/** Workspace id without throwing when rendered outside a workspace route. */
export function useSplitWorkspaceId(): string {
  const workspace = useCurrentWorkspace();
  return workspace?.id ?? "";
}

function useSplitTenantId(wsId: string): string | null {
  const workspace = useCurrentWorkspace();
  if (!workspace || workspace.id !== wsId) return null;
  return workspace.tenant_id ?? null;
}

/**
 * Cache context: candidate batches, options and traces are keyed by user,
 * tenant, workspace and project so switching context never reuses another
 * context's draft.
 */
type AuthStoreLike = {
  getState?: () => { user?: { id?: string | null } | null } | undefined;
  subscribe?: (listener: () => void) => () => void;
};

function useSplitUserId(): string | null {
  const store = useAuthStore as unknown as AuthStoreLike;
  return useSyncExternalStore(
    (listener) => (typeof store.subscribe === "function" ? store.subscribe(listener) : () => {}),
    () => {
      const getState = store.getState;
      if (typeof getState !== "function") return null;
      return getState()?.user?.id ?? null;
    },
    () => null,
  );
}

export function useSplitCacheContext(projectId?: string | null): SplitQueryContext {
  const wsId = useSplitWorkspaceId();
  const tenantId = useSplitTenantId(wsId);
  const userId = useSplitUserId();
  return useMemo(
    () => ({
      userId,
      tenantId,
      workspaceId: wsId || null,
      projectId: projectId ?? null,
    }),
    [userId, tenantId, wsId, projectId],
  );
}
