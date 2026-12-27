"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { parseCollabProjectId } from "@multica/core/collab/nav";
import { CollabSyncRouteView } from "@multica/views/collab";

function CollabSyncRouteContent() {
  const searchParams = useSearchParams();
  const projectId = parseCollabProjectId(searchParams);
  return <CollabSyncRouteView projectId={projectId} />;
}

export default function CollabSyncRoutePage() {
  // Next.js 15 requires Suspense around useSearchParams in client pages.
  return (
    <Suspense fallback={<div className="h-full bg-background" />}>
      <CollabSyncRouteContent />
    </Suspense>
  );
}
