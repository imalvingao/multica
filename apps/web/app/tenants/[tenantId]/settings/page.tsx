"use client";

import { use } from "react";
import { TenantSettingsPage } from "@multica/views/tenant";

export default function TenantRoutePage({ params }: { params: Promise<{ tenantId: string }> }) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantSettingsPage tenantId={tenantId} />
    </div>
  );
}
