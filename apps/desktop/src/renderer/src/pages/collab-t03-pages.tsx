import { useParams } from "react-router-dom";
import { ErrorBoundary } from "@multica/ui/components/common/error-boundary";
import {
  BaselineComparePage,
  BaselineDetailPage,
  ChangeDetailPage,
  RequirementWorkbenchPage,
} from "@multica/views/collab/t03";

export function CollabRequirementRoute() {
  const { id } = useParams<{ id: string }>();
  const requirementId = id ?? "";
  return (
    <ErrorBoundary resetKeys={[requirementId]}>
      <RequirementWorkbenchPage requirementId={requirementId} />
    </ErrorBoundary>
  );
}

export function CollabBaselineRoute() {
  const { id } = useParams<{ id: string }>();
  const baselineId = id ?? "";
  return (
    <ErrorBoundary resetKeys={[baselineId]}>
      <BaselineDetailPage baselineId={baselineId} />
    </ErrorBoundary>
  );
}

export function CollabChangeRoute() {
  const { id } = useParams<{ id: string }>();
  const changeId = id ?? "";
  return (
    <ErrorBoundary resetKeys={[changeId]}>
      <ChangeDetailPage changeId={changeId} />
    </ErrorBoundary>
  );
}

export function CollabCompareRoute() {
  return <BaselineComparePage />;
}
