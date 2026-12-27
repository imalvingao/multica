"use client";

import { CollabNoticesPage } from "@multica/views/collab/notices";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useAuthStore } from "@multica/core/auth";

export default function CollabNoticesRoutePage() {
  const workspace = useCurrentWorkspace();
  const currentTenantId = useCurrentTenantId();
  const user = useAuthStore((s) => s.user);
  const tenantId = currentTenantId ?? workspace?.tenant_id ?? null;

  if (!workspace || !tenantId) {
    return <div className="h-full overflow-y-auto bg-background" />;
  }

  return (
    <div className="h-full overflow-y-auto bg-background">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-4 p-6">
        <CollabNoticesPage
          workspaceId={workspace.id}
          tenantId={tenantId}
          workspaceSlug={workspace.slug}
          userId={user?.id}
        />
      </div>
    </div>
  );
}
