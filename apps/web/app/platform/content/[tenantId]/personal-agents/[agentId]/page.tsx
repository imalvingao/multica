"use client";

import { use } from "react";
import { PlatformContentPersonalAgentPage } from "@multica/views/platform-console";

export default function PlatformContentPersonalAgentRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string; agentId: string }>;
}) {
  const { tenantId, agentId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformContentPersonalAgentPage tenantId={tenantId} agentId={agentId} />
    </div>
  );
}
