"use client";

import { use } from "react";
import { PlatformApplicationDetailPage } from "@multica/views/platform-console";

export default function PlatformApplicationDetailRoutePage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = use(params);
  return (
    <div className="h-full overflow-y-auto bg-background">
      <PlatformApplicationDetailPage applicationId={id} />
    </div>
  );
}
