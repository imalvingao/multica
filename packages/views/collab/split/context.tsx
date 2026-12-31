"use client";

import {
  createContext,
  useContext,
  useMemo,
  type ReactNode,
} from "react";
import { api as defaultApi } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace, useWorkspaceSlug } from "@multica/core/paths";
import { useTenantGeneration } from "@multica/core/tenant/store";
import {
  createSplitClient,
  type SplitClient,
  type SplitQueryContext,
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
 * Split query context for the current workspace (ARC-MUL-372 §3.1): cache and
 * offline-draft keys carry tenant, workspace, project, user and permission
 * version so switching context never reuses another context's candidate tree.
 */
function useSplitUserId(): string | null {
  try {
    return useAuthStore((state) => state.user?.id ?? null);
  } catch {
    // Auth store is not registered in isolated component tests.
    return null;
  }
}

export function useSplitQueryContext(projectId?: string | null): SplitQueryContext {
  const workspace = useCurrentWorkspace();
  const userId = useSplitUserId();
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
