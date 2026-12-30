"use client";

import { use } from "react";
import { TenantCollabTemplatesPage } from "@multica/views/collab";

export default function TenantCollabTemplatesRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string }>;
}) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantCollabTemplatesPage tenantId={tenantId} />
    </div>
  );
}
