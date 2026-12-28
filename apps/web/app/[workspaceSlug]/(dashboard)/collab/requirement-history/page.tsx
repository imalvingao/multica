"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { HistoryPage } from "@multica/views/collab/t03";

function CollabRequirementHistoryRouteContent() {
  const searchParams = useSearchParams();
  const requirementId = searchParams.get("requirement_id") ?? undefined;
  return <HistoryPage requirementId={requirementId} />;
}

export default function CollabRequirementHistoryRoutePage() {
  return (
    <Suspense fallback={<div className="h-full bg-background" />}>
      <CollabRequirementHistoryRouteContent />
    </Suspense>
  );
}
