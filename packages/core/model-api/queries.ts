import { queryOptions } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import { modelApiApi } from "./api";

/**
 * Query keys carry the viewer, tenant, workspace and capability so a stale
 * tenant/workspace/user projection can never be read under another identity.
 */
export const modelApiKeys = {
  all: () => ["model-api"] as const,
  tenant: (userId: string, tenantId: string) =>
    ["model-api", "tenant", "view", userId, tenantId] as const,
  workspace: (userId: string, tenantId: string, workspaceId: string) =>
    ["model-api", "workspace", "view", userId, tenantId, workspaceId] as const,
};

export function tenantModelApiOptions(params: {
  userId: string | null;
  tenantId: string | null;
  enabled?: boolean;
}) {
  const { userId, tenantId, enabled = true } = params;
  return queryOptions({
    queryKey: modelApiKeys.tenant(userId ?? "", tenantId ?? ""),
    queryFn: ({ signal }) => modelApiApi.getTenant(tenantId ?? "", signal),
    enabled: enabled && !!userId && !!tenantId,
    staleTime: 0,
    refetchOnWindowFocus: true,
    retry: false,
  });
}

export function workspaceModelApiOptions(params: {
  userId: string | null;
  tenantId: string | null;
  workspaceId: string | null;
  enabled?: boolean;
}) {
  const { userId, tenantId, workspaceId, enabled = true } = params;
  return queryOptions({
    queryKey: modelApiKeys.workspace(userId ?? "", tenantId ?? "", workspaceId ?? ""),
    queryFn: ({ signal }) => modelApiApi.getWorkspace(workspaceId ?? "", signal),
    enabled: enabled && !!userId && !!workspaceId,
    staleTime: 0,
    refetchOnWindowFocus: true,
    retry: false,
  });
}

/** Cancel in-flight reads and drop the cached projection after a revoke. */
export function clearModelApiQuery(
  queryClient: QueryClient,
  queryKey: readonly unknown[],
): void {
  void queryClient.cancelQueries({ queryKey });
  queryClient.removeQueries({ queryKey });
}
