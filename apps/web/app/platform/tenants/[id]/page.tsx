"use client";

import { use } from "react";
import { PlatformTenantDetailPage } from "@multica/views/platform-console";

export default function PlatformTenantDetailRoutePage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformTenantDetailPage tenantId={id} />
    </div>
  );
}
