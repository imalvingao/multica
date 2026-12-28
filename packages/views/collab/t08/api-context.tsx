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
} from "@multica/core/collab/t08";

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

export type CollabWriteScopeUnavailableReason =
  | "workspace_unavailable"
  | "workspace_mismatch"
  | "tenant_missing";

export interface CollabWriteScopeState {
  scope: CollabScope;
  workspaceId: string;
  /** True only when the loaded workspace matches and carries a tenant id. */
  ready: boolean;
  reason: CollabWriteScopeUnavailableReason | null;
}

/**
 * Pure completeness check for a workspace write scope. The server validates
 * the tenant id in write bodies directly, so a scope missing any part must
 * never be used for a write request.
 */
export function isCompleteCollabWriteScope(
  scope: CollabScope,
  wsId: string,
): boolean {
  return (
    scope.kind === "workspace" &&
    scope.workspace_id === wsId &&
    typeof scope.tenant_id === "string" &&
    scope.tenant_id.trim().length > 0
  );
}

/**
 * Workspace write scope plus readiness. Writes require a loaded workspace
 * whose id matches the current workspace route and a non-empty tenant id.
 */
export function useCollabWriteScopeState(): CollabWriteScopeState {
  const wsId = useWorkspaceId();
  const workspace = useCurrentWorkspace();
  let reason: CollabWriteScopeUnavailableReason | null = null;
  if (!workspace) {
    reason = "workspace_unavailable";
  } else if (workspace.id !== wsId) {
    reason = "workspace_mismatch";
  } else if (!workspace.tenant_id || !workspace.tenant_id.trim()) {
    reason = "tenant_missing";
  }
  const tenantId = reason === null ? workspace?.tenant_id ?? null : null;
  const scope = useMemo(() => workspaceScope(wsId, tenantId), [wsId, tenantId]);
  const ready = reason === null && isCompleteCollabWriteScope(scope, wsId);
  return useMemo(
    () => ({ scope, workspaceId: wsId, ready, reason }),
    [scope, wsId, ready, reason],
  );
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
  return useCollabWriteScopeState().scope;
}
