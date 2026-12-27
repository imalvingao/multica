"use client";

import { createContext, useContext, useMemo, type ReactNode } from "react";
import { api as defaultApi } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  createCollabClient,
  workspaceScope,
  type CollabClient,
  type CollabScope,
  type CollabScopeQuery,
} from "@multica/core/collab";

const CollabApiContext = createContext<CollabClient | null>(null);

let fallbackClient: CollabClient | null = null;

/** The app-wide client backed by the shared ApiClient singleton. */
function getFallbackClient(): CollabClient {
  if (!fallbackClient) {
    fallbackClient = createCollabClient(defaultApi);
  }
  return fallbackClient;
}

export function CollabApiProvider({
  client,
  children,
}: {
  client?: CollabClient;
  children: ReactNode;
}) {
  const value = useMemo(() => client ?? getFallbackClient(), [client]);
  return (
    <CollabApiContext.Provider value={value}>
      {children}
    </CollabApiContext.Provider>
  );
}

export function useCollabClient(): CollabClient {
  return useContext(CollabApiContext) ?? getFallbackClient();
}

/** The current workspace's tenant id, when the server returns one. */
function useCollabTenantId(wsId: string): string | null {
  const workspace = useCurrentWorkspace();
  if (!workspace || workspace.id !== wsId) return null;
  return workspace.tenant_id ?? null;
}

/** Query scope for the current workspace (default `scope_kind=workspace`). */
export function useCollabScope(): CollabScopeQuery {
  const wsId = useWorkspaceId();
  const tenantId = useCollabTenantId(wsId);
  return useMemo(
    () => ({
      scope_kind: "workspace",
      ...(tenantId ? { tenant_id: tenantId } : {}),
      workspace_id: wsId,
    }),
    [wsId, tenantId],
  );
}

/** Body scope for writes in the current workspace. */
export function useCollabWriteScope(): CollabScope {
  const wsId = useWorkspaceId();
  const tenantId = useCollabTenantId(wsId);
  return useMemo(() => workspaceScope(wsId, tenantId), [wsId, tenantId]);
}
