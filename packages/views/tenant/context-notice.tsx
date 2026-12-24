"use client";

import { useQuery } from "@tanstack/react-query";
import { AlertCircle } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { useAuthStore } from "@multica/core/auth";
import { useTenantMode } from "@multica/core/config";
import { useWorkspaceId } from "@multica/core/hooks";
import { paths } from "@multica/core/paths";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import { AppLink } from "../navigation";
import { useT } from "../i18n";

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
  const enabled = !!user && tenantMode !== "legacy" && !!wsId;
  const { data } = useQuery({ ...myTenantsOptions(), enabled });
  if (!enabled) return null;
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
    <div className="px-4 pt-3">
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
