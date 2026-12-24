"use client";

import { use } from "react";
import { PlatformContentAgentPage } from "@multica/views/platform-console";

export default function PlatformContentAgentRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string; agentId: string }>;
}) {
  const { tenantId, agentId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformContentAgentPage tenantId={tenantId} agentId={agentId} />
    </div>
  );
}
