"use client";

import { use } from "react";
import { PlatformContentWorkspacePage } from "@multica/views/platform-console";

export default function PlatformContentWorkspaceRoutePage({
  params,
}: {
  params: Promise<{ tenantId: string; workspaceId: string }>;
}) {
  const { tenantId, workspaceId } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformContentWorkspacePage tenantId={tenantId} workspaceId={workspaceId} />
    </div>
  );
}
