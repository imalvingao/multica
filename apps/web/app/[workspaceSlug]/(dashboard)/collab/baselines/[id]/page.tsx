"use client";

import { use } from "react";
import { BaselineDetailPage } from "@multica/views/collab/t03";
import { ErrorBoundary } from "@multica/ui/components/common/error-boundary";

export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return (
    <ErrorBoundary resetKeys={[id]}>
      <BaselineDetailPage baselineId={id} />
    </ErrorBoundary>
  );
}
