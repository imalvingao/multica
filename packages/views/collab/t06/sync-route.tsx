"use client";

import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { CollabSyncPage } from "./sync-page";

/**
 * Platform-neutral sync route body. Web and Desktop resolve their URL search
 * state into `projectId` and render this view inside their route shell.
 */
export function CollabSyncRouteView({
  projectId,
  eventId,
}: {
  projectId?: string;
  eventId?: string;
}) {
  const workspace = useCurrentWorkspace();
  const currentTenantId = useCurrentTenantId();
  const user = useAuthStore((s) => s.user);
  const tenantId = currentTenantId ?? workspace?.tenant_id ?? null;

  if (!workspace || !tenantId) {
    return <div className="h-full bg-background" />;
  }

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-4 p-6">
      <CollabSyncPage
        workspaceId={workspace.id}
        tenantId={tenantId}
        userId={user?.id}
        projectId={projectId}
        eventId={eventId}
      />
    </div>
  );
}
