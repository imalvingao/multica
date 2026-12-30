"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { parseCollabProjectId } from "@multica/core/collab/nav";
import { CollabSyncRouteView } from "@multica/views/collab";

function CollabSyncRouteContent() {
  const searchParams = useSearchParams();
  const projectId = parseCollabProjectId(searchParams);
  const eventId = searchParams.get("event") ?? undefined;
  return <CollabSyncRouteView projectId={projectId} eventId={eventId} />;
}

export default function CollabSyncRoutePage() {
  // Next.js 15 requires Suspense around useSearchParams in client pages.
  return (
    <Suspense fallback={<div className="h-full bg-background" />}>
      <CollabSyncRouteContent />
    </Suspense>
  );
}
