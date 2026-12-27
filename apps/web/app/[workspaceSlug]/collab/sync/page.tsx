"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { CollabSyncPage } from "@multica/views/collab";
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
  const tenantId = currentTenantId ?? workspace?.tenant_id ?? null;
  const projectId = projectIdFromSearch(searchParams);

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
