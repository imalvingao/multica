"use client";

import { createContext, useContext, useMemo, useSyncExternalStore, type ReactNode } from "react";
import { api as defaultApi } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  createSplitClient,
  type SplitCacheContext,
  type SplitClient,
  type SplitScopeQuery,
} from "@multica/core/collab/split";

const SplitClientContext = createContext<SplitClient | null>(null);

let fallbackClient: SplitClient | null = null;

function getFallbackSplitClient(): SplitClient {
  if (!fallbackClient) {
    fallbackClient = createSplitClient(defaultApi);
  }
  return fallbackClient;
}

/** Injects the split client; tests and previews pass an in-memory mock. */
export function SplitClientProvider({
  client,
  children,
}: {
  client?: SplitClient;
  children: ReactNode;
}) {
  const value = useMemo(() => client ?? getFallbackSplitClient(), [client]);
  return (
    <SplitClientContext.Provider value={value}>{children}</SplitClientContext.Provider>
  );
}

export function useSplitClient(): SplitClient {
  return useContext(SplitClientContext) ?? getFallbackSplitClient();
}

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

/** Request scope for the current workspace, optionally narrowed to a project. */
export function useSplitScope(projectId?: string | null): SplitScopeQuery {
  const wsId = useSplitWorkspaceId();
  const tenantId = useSplitTenantId(wsId);
  return useMemo(
    () => ({
      scope_kind: "workspace",
      ...(tenantId ? { tenant_id: tenantId } : {}),
      workspace_id: wsId,
      ...(projectId ? { project_id: projectId } : {}),
    }),
    [wsId, tenantId, projectId],
  );
}

/**
 * Cache context: candidate batches and traces are keyed by user, tenant,
 * workspace, project and version so switching context never reuses another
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

export function useSplitCacheContext(projectId?: string | null): SplitCacheContext {
  const wsId = useSplitWorkspaceId();
  const tenantId = useSplitTenantId(wsId);
  const userId = useSplitUserId();
  return useMemo(
    () => ({
      userId,
      tenantId,
      workspaceId: wsId,
      projectId: projectId ?? null,
      version: 1,
    }),
    [userId, tenantId, wsId, projectId],
  );
}
