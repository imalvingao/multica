"use client";

import { useEffect, useMemo, useRef } from "react";
import {
  useQuery,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { useTenantMode } from "@multica/core/config";
import { clearModelApiQuery, modelApiKeys } from "@multica/core/model-api";
import { useCurrentWorkspace } from "@multica/core/paths";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import { memberListOptions } from "@multica/core/workspace/queries";

export type ModelApiAccessStatus = "loading" | "resolved";

/**
 * Capability snapshot for the enterprise model API read-only card.
 *
 * Visibility is fail-closed: while the tenant membership, workspace role, or
 * viewer is still loading the status stays `loading` (the entry is hidden and
 * no model API request is sent), and any read failure resolves to no access.
 */
export interface ModelApiAccess {
  status: ModelApiAccessStatus;
  userId: string | null;
  tenantId: string | null;
  workspaceId: string | null;
  /** Tenant administrator: may read the tenant projection (`GET T`). */
  canViewTenant: boolean;
  /** Workspace owner/admin: may read the workspace projection (`GET W`). */
  canViewWorkspace: boolean;
  canViewAny: boolean;
}

const NO_ACCESS: ModelApiAccess = {
  status: "resolved",
  userId: null,
  tenantId: null,
  workspaceId: null,
  canViewTenant: false,
  canViewWorkspace: false,
  canViewAny: false,
};

const activeConsumers = new WeakMap<QueryClient, number>();

function sameKey(a: readonly unknown[], b: readonly unknown[]): boolean {
  return a.length === b.length && a.every((part, index) => part === b[index]);
}

/**
 * Resolve model API read capabilities for the current workspace. The hook
 * requires a QueryClient (it shares the members and `my tenants` caches) and
 * cancels/removes cached model API projections whenever the viewer, tenant,
 * workspace, or capability changes — including on revoke.
 */
export function useModelApiAccess(): ModelApiAccess {
  const user = useAuthStore((s) => s.user);
  const authLoading = useAuthStore((s) => s.isLoading);
  const tenantMode = useTenantMode();
  const workspace = useCurrentWorkspace();
  const queryClient = useQueryClient();
  const tenantEnabled = tenantMode !== "legacy";
  const userId = user?.id ?? null;
  const workspaceId = workspace?.id ?? null;
  const workspaceTenantId = workspace?.tenant_id ?? null;

  const memberQuery = useQuery({
    ...memberListOptions(workspaceId ?? ""),
    enabled: tenantEnabled && !!workspaceId && !!userId,
  });
  const mineQuery = useQuery({
    ...myTenantsOptions(),
    enabled: tenantEnabled && !!workspaceId && !!userId,
    staleTime: 0,
    refetchOnWindowFocus: true,
    retry: false,
  });

  const access = useMemo<ModelApiAccess>(() => {
    if (!tenantEnabled) return { ...NO_ACCESS, userId, workspaceId };
    if (authLoading || (!!userId && (!workspaceId || memberQuery.isLoading || mineQuery.isLoading))) {
      return {
        status: "loading",
        userId,
        tenantId: workspaceTenantId,
        workspaceId,
        canViewTenant: false,
        canViewWorkspace: false,
        canViewAny: false,
      };
    }
    if (!userId || !workspaceId) return { ...NO_ACCESS, userId, workspaceId };
    if (mineQuery.isError || memberQuery.isError) {
      // Fail closed: a failed capability read must not fall back to stale roles.
      return {
        ...NO_ACCESS,
        userId,
        tenantId: workspaceTenantId,
        workspaceId,
      };
    }

    const tenants = mineQuery.data ?? [];
    // An explicit workspace tenant id is authoritative: if that tenant is not
    // in the viewer's memberships, do not fall back to workspace_ids.
    const tenant = workspaceTenantId
      ? (tenants.find((item) => item.id === workspaceTenantId) ?? null)
      : (tenants.find((item) => item.workspace_ids.includes(workspaceId)) ??
        null);
    const tenantActive = !!tenant && tenant.status === "active" && !tenant.pending;
    const role =
      memberQuery.data?.find((member) => member.user_id === userId)?.role ?? null;
    // Guests and unknown tenant roles parse to null and must not read W.
    const tenantRole =
      tenant?.role === "admin" || tenant?.role === "member" ? tenant.role : null;
    const canViewTenant = tenantActive && tenantRole === "admin";
    const canViewWorkspace =
      tenantActive &&
      tenantRole !== null &&
      (role === "owner" || role === "admin");
    return {
      status: "resolved",
      userId,
      tenantId: tenant?.id ?? null,
      workspaceId,
      canViewTenant,
      canViewWorkspace,
      canViewAny: canViewTenant || canViewWorkspace,
    };
  }, [
    authLoading,
    memberQuery.data,
    memberQuery.isError,
    memberQuery.isLoading,
    mineQuery.data,
    mineQuery.isError,
    mineQuery.isLoading,
    tenantEnabled,
    userId,
    workspaceId,
    workspaceTenantId,
  ]);

  const currentKeys = useMemo<readonly (readonly unknown[])[]>(() => {
    if (access.status !== "resolved" || !access.userId || !access.tenantId) return [];
    const keys: (readonly unknown[])[] = [];
    if (access.canViewTenant) {
      keys.push(modelApiKeys.tenant(access.userId, access.tenantId));
    }
    if (access.canViewWorkspace && access.workspaceId) {
      keys.push(
        modelApiKeys.workspace(access.userId, access.tenantId, access.workspaceId),
      );
    }
    return keys;
  }, [
    access.canViewTenant,
    access.canViewWorkspace,
    access.status,
    access.tenantId,
    access.userId,
    access.workspaceId,
  ]);

  const previousKeysRef = useRef<readonly (readonly unknown[])[]>([]);
  useEffect(() => {
    const previous = previousKeysRef.current;
    for (const key of previous) {
      if (!currentKeys.some((next) => sameKey(key, next))) {
        clearModelApiQuery(queryClient, key);
      }
    }
    previousKeysRef.current = currentKeys;
  }, [currentKeys, queryClient]);

  useEffect(() => {
    activeConsumers.set(queryClient, (activeConsumers.get(queryClient) ?? 0) + 1);
    return () => {
      const remaining = (activeConsumers.get(queryClient) ?? 1) - 1;
      if (remaining > 0) {
        activeConsumers.set(queryClient, remaining);
        return;
      }
      activeConsumers.delete(queryClient);
      // The last capability consumer left: drop any cached projections.
      void queryClient.cancelQueries({ queryKey: modelApiKeys.all() });
      queryClient.removeQueries({ queryKey: modelApiKeys.all() });
    };
  }, [queryClient]);

  return access;
}
