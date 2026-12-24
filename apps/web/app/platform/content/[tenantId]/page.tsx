"use client";

import { use } from "react";
import { PlatformContentPage } from "@multica/views/platform-console";

export default function PlatformContentRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string }>;
}) {
  const { tenantId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformContentPage tenantId={tenantId} />
    </div>
  );
}
