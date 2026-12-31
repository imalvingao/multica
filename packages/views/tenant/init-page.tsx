"use client";

import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { clearModelApiQuery, modelApiKeys } from "@multica/core/model-api";
import { ModelApiTab } from "../settings/components/model-api-tab";
import { ModelApiScopeProvider } from "../settings/components/model-api-scope";
import type { ModelApiAccess } from "../settings/components/model-api-access";
import { TenantConsoleShell } from "./shell";

function TenantInitBody({
  tenantId,
  isAdmin,
  isActive,
}: {
  tenantId: string;
  isAdmin: boolean;
  isActive: boolean;
}) {
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const queryClient = useQueryClient();
  const canViewTenant = isAdmin && isActive;
  const access = React.useMemo<ModelApiAccess>(
    () => ({
      status: "resolved",
      userId,
      tenantId,
      workspaceId: null,
      canViewTenant,
      canViewWorkspace: false,
      canViewAny: false,
    }),
    [canViewTenant, tenantId, userId],
  );
  React.useEffect(() => {
    if (canViewTenant || !userId) return;
    clearModelApiQuery(queryClient, modelApiKeys.tenant(userId, tenantId));
  }, [canViewTenant, queryClient, tenantId, userId]);
  React.useEffect(
    () => () => {
      if (!userId) return;
      clearModelApiQuery(queryClient, modelApiKeys.tenant(userId, tenantId));
    },
    [queryClient, tenantId, userId],
  );
  return (
    <ModelApiScopeProvider surface="tenant" tenantId={tenantId} access={access}>
      <div
        className="mx-auto w-full max-w-[47.5rem]"
        data-testid="tenant-init-page"
      >
        <ModelApiTab />
      </div>
    </ModelApiScopeProvider>
  );
}

/**
 * Tenant governance entry for enterprise settings. A tenant administrator
 * without a workspace lands here and reads only the tenant projection; a
 * non-admin or suspended tenant renders the forbidden state without mounting
 * the model API card, so no configuration request is sent.
 */
export function TenantInitPage({ tenantId }: { tenantId: string }) {
  return (
    <TenantConsoleShell tenantId={tenantId} section="init">
      {({ isAdmin, isActive }) => (
        <TenantInitBody
          tenantId={tenantId}
          isAdmin={isAdmin}
          isActive={isActive}
        />
      )}
    </TenantConsoleShell>
  );
}
