"use client";

import { Suspense, useCallback, useMemo } from "react";
import { useSearchParams } from "next/navigation";
import {
  CollabSyncPage,
  useCollabPermissionSnapshot,
  type CollabPermissions,
} from "@multica/views/collab";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useAuthStore } from "@multica/core/auth";

const UUID_RE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function projectIdFromSearch(search: { get(name: string): string | null }): string | undefined {
  const projectId = search.get("project_id")?.trim();
  return projectId && UUID_RE.test(projectId) ? projectId : undefined;
}

function CollabSyncRouteContent() {
  const workspace = useCurrentWorkspace();
  const currentTenantId = useCurrentTenantId();
  const user = useAuthStore((s) => s.user);
  const searchParams = useSearchParams();
  const permissionSnapshot = useCollabPermissionSnapshot();
  const tenantId = currentTenantId ?? workspace?.tenant_id ?? null;
  const projectId = projectIdFromSearch(searchParams);

  // Effective permissions are authoritative only when the host supplies them.
  // Unresolved permissions keep retry/resend disabled (never infer from role);
  // read stays server-enforced by GET /sync.
  const permissions = useMemo<CollabPermissions>(
    () => ({
      readSync: permissionSnapshot.permissions?.readSync,
      retrySync: permissionSnapshot.permissions?.retrySync === true,
    }),
    [permissionSnapshot.permissions],
  );
  const permissionVersion = permissionSnapshot.version ?? "unresolved";
  const refreshPermissions = permissionSnapshot.refresh;
  const onPermissionRefresh = useCallback(() => {
    refreshPermissions?.();
  }, [refreshPermissions]);

  if (!workspace || !tenantId) {
    return <div className="h-full overflow-y-auto bg-background" />;
  }

  return (
    <div className="h-full overflow-y-auto bg-background">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-4 p-6">
        <CollabSyncPage
          workspaceId={workspace.id}
          tenantId={tenantId}
          userId={user?.id}
          projectId={projectId}
          permissions={permissions}
          permissionVersion={permissionVersion}
          onPermissionRefresh={onPermissionRefresh}
        />
      </div>
    </div>
  );
}

export default function CollabSyncRoutePage() {
  // Next.js 15 requires Suspense around useSearchParams in client pages.
  return (
    <Suspense fallback={<div className="h-full overflow-y-auto bg-background" />}>
      <CollabSyncRouteContent />
    </Suspense>
  );
}
