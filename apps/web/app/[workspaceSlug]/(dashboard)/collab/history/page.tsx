"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { parseCollabProjectId } from "@multica/core/collab/nav";
import { CollabHistoryRouteView } from "@multica/views/collab";

function CollabHistoryRouteContent() {
  const searchParams = useSearchParams();
  const projectId = parseCollabProjectId(searchParams);
  const eventId = searchParams.get("event") ?? undefined;
  return <CollabHistoryRouteView projectId={projectId} eventId={eventId} />;
}

export default function CollabHistoryRoutePage() {
  // Next.js 15 requires Suspense around useSearchParams in client pages.
  return (
    <Suspense fallback={<div className="h-full bg-background" />}>
      <CollabHistoryRouteContent />
    </Suspense>
  );
}
