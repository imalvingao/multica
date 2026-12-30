"use client";

import { use } from "react";
import { TenantCollabAcceptancesPage } from "@multica/views/collab";

export default function TenantCollabAcceptancesRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string }>;
}) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantCollabAcceptancesPage tenantId={tenantId} />
    </div>
  );
}
