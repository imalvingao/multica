"use client";

import { use } from "react";
import { TenantCollabChecksPage } from "@multica/views/collab";

export default function TenantCollabChecksRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string }>;
}) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <TenantCollabChecksPage tenantId={tenantId} />
    </div>
  );
}
