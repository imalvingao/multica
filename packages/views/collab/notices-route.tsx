"use client";

import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useAuthStore } from "@multica/core/auth";
import { memberListOptions } from "@multica/core/workspace/queries";
import { CollabNoticesPage } from "./notices-page";
import { CollapsedNavTrigger } from "../layout/page-header";

/** Workspace route body shared by Web and Desktop notices routes. */
export function CollabNoticesRouteView() {
  const workspace = useCurrentWorkspace();
  const currentTenantId = useCurrentTenantId();
  const user = useAuthStore((s) => s.user);
  const queryClient = useQueryClient();
  const tenantId = currentTenantId ?? workspace?.tenant_id ?? null;
  const [permissionVersion, setPermissionVersion] = React.useState(0);

  const contextKey =
    workspace && tenantId
      ? `${user?.id ?? "anonymous"}:${tenantId}:${workspace.id}`
      : "";
  const contextKeyRef = React.useRef(contextKey);
  contextKeyRef.current = contextKey;

  // ARCH §3.5: a 403 disables the page and refreshes permissions. Refetch the
  // real workspace membership source, then bump the permission version so
  // notice queries run under a fresh context. A late refresh from an old
  // workspace/user/tenant must not bump the page that replaced it.
  const handlePermissionRefresh = React.useCallback(() => {
    const workspaceId = workspace?.id;
    const requestContext = contextKey;
    if (!workspaceId || !requestContext) return;
    void queryClient
      .fetchQuery({ ...memberListOptions(workspaceId), staleTime: 0 })
      .catch(() => undefined)
      .then(() => {
        if (contextKeyRef.current !== requestContext) return;
        setPermissionVersion((version) => version + 1);
      });
  }, [contextKey, queryClient, workspace?.id]);

  if (!workspace || !tenantId) {
    return (
      <div className="h-full overflow-y-auto bg-background p-4">
        <CollapsedNavTrigger />
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto bg-background">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-4 p-6">
        <CollabNoticesPage
          workspaceId={workspace.id}
          tenantId={tenantId}
          workspaceSlug={workspace.slug}
          userId={user?.id}
          permissionVersion={permissionVersion}
          onPermissionRefresh={handlePermissionRefresh}
        />
      </div>
    </div>
  );
}
