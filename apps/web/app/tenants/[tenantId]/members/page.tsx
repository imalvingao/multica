"use client";

import { use } from "react";
import { TenantMembersPage } from "@multica/views/tenant";

export default function TenantRoutePage({ params }: { params: Promise<{ tenantId: string }> }) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantMembersPage tenantId={tenantId} />
    </div>
  );
}
