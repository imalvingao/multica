"use client";

import { use } from "react";
import { RequirementWorkbenchPage } from "@multica/views/collab";
import { ErrorBoundary } from "@multica/ui/components/common/error-boundary";

export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return (
    <ErrorBoundary resetKeys={[id]}>
      <RequirementWorkbenchPage requirementId={id} />
    </ErrorBoundary>
  );
}
