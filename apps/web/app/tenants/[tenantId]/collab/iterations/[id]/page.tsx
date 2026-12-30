"use client";

import { use } from "react";
import { TenantConsoleShell } from "@multica/views/tenant";
import { IterationDetailPage, tenantCollabPaths } from "@multica/views/collab/t07";

export default function TenantRoutePage({ params }: { params: Promise<{ tenantId: string } & { id: string }> }) {
  const { tenantId, id } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantConsoleShell tenantId={tenantId} section="collab">
        {() => <IterationDetailPage tenantId={tenantId} paths={tenantCollabPaths(tenantId)} id={id} />}
      </TenantConsoleShell>
    </div>
  );
}
