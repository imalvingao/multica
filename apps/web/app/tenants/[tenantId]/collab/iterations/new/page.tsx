"use client";

import { use } from "react";
import { TenantConsoleShell } from "@multica/views/tenant";
import { IterationCreatePage, tenantCollabPaths } from "@multica/views/collab/t07";

export default function TenantRoutePage({ params }: { params: Promise<{ tenantId: string }> }) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantConsoleShell tenantId={tenantId} section="collab">
        {() => <IterationCreatePage tenantId={tenantId} paths={tenantCollabPaths(tenantId)} />}
      </TenantConsoleShell>
    </div>
  );
}
