"use client";

import { use } from "react";
import { TenantInvitationsPage } from "@multica/views/tenant";

export default function TenantRoutePage({ params }: { params: Promise<{ tenantId: string }> }) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantInvitationsPage tenantId={tenantId} />
    </div>
  );
}
