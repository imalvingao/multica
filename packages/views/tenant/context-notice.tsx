"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertCircle } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { useAuthStore } from "@multica/core/auth";
import { useTenantMode } from "@multica/core/config";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIsGuest } from "@multica/core/permissions";
import { paths } from "@multica/core/paths";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import { getCurrentTenantId, setCurrentTenantId } from "@multica/core/tenant/store";
import { AppLink } from "../navigation";
import { useT } from "../i18n";

/**
 * Resolves the tenant that owns the current workspace and keeps the API
 * client's `X-Tenant-ID` header in lockstep before workspace-scoped children
 * issue requests. Restricted guests (no active tenant membership) clear any
 * persisted tenant so a stale id never leaks into their workspace session.
 */
export function WorkspaceTenantSync({ workspaceId }: { workspaceId: string }) {
  const user = useAuthStore((s) => s.user);
  const tenantMode = useTenantMode();
  const enabled = !!user && tenantMode !== "legacy" && !!workspaceId;
  const { data } = useQuery({ ...myTenantsOptions(), enabled });

  React.useEffect(() => {
    if (tenantMode === "legacy") {
      if (getCurrentTenantId()) setCurrentTenantId(null);
      return;
    }
    if (!enabled || !data) return;
    const match = data.find((tenant) => tenant.workspace_ids.includes(workspaceId));
    if (match) {
      if (getCurrentTenantId() !== match.id) setCurrentTenantId(match.id);
    } else if (getCurrentTenantId()) {
      setCurrentTenantId(null);
    }
  }, [tenantMode, enabled, data, workspaceId]);

  return null;
}

/**
 * Enterprise state banner shown inside the workspace shell. Mirrors the
 * server's tenant lifecycle: suspended enterprises are read-only, pending
 * ones are not ready, and restricted guests have limited navigation.
 */
export function TenantContextNotice() {
  const { t } = useT("tenant");
  const user = useAuthStore((s) => s.user);
  const tenantMode = useTenantMode();
  const wsId = useWorkspaceId();
  const guest = useIsGuest(wsId);
  const enabled = !!user && tenantMode !== "legacy" && !!wsId;
  const { data } = useQuery({ ...myTenantsOptions(), enabled });
  if (!enabled) return null;

  if (guest) {
    return (
      <div className="px-4 pt-3" data-testid="restricted-guest-notice">
        <Alert>
          <AlertCircle />
          <AlertDescription>{t(($) => $.workspace.restrictedBanner)}</AlertDescription>
        </Alert>
      </div>
    );
  }

  const tenant = (data ?? []).find((item) => item.workspace_ids.includes(wsId));
  if (!tenant) return null;

  const message =
    tenant.status === "suspended"
      ? t(($) => $.workspace.suspendedBanner)
      : tenant.status === "pending_admin"
        ? t(($) => $.workspace.pendingAdminBanner)
        : tenant.status === "pending_review" || tenant.status === "pending_verification"
          ? t(($) => $.workspace.pendingReviewBanner)
          : null;
  if (!message) return null;

  return (
    <div className="px-4 pt-3" data-testid="tenant-context-notice">
      <Alert variant={tenant.status === "suspended" ? "destructive" : "default"}>
        <AlertCircle />
        <AlertDescription>
          <span>{message}</span>{" "}
          <AppLink href={paths.tenant(tenant.id)} className="underline underline-offset-4">
            {t(($) => $.nav.tenantConsole)}
          </AppLink>
        </AlertDescription>
      </Alert>
    </div>
  );
}
