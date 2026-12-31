"use client";

import { useQuery } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import {
  splitProjectionFailureEventId,
  splitProjectionPhase,
  splitClientTraceQueryOptions,
} from "@multica/core/collab/split";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { CollabLink } from "../t10/shared";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import {
  splitDevStatusLabel,
  splitDevStatusVariant,
  splitSyncStatusKeyOrUnknown,
  splitSyncStatusLabel,
  splitSyncVariant,
} from "./labels";

export interface SplitRequirementListStatusProps {
  requirementId: string;
  projectId?: string | null;
  /** Where the failure entry sends the user to retry the event. */
  detailHref?: string;
  className?: string;
}

/**
 * Read-only development-status indicator for the requirement list (§3.1).
 * Unreadable or failed traces render nothing so no object details leak; a
 * failed projection exposes a failure entry that links to the detail page
 * where the event can be inspected and retried.
 */
export function SplitRequirementListStatus({
  requirementId,
  projectId = null,
  detailHref,
  className,
}: SplitRequirementListStatusProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const scope = useSplitScope(projectId);
  const cacheCtx = useSplitCacheContext(projectId);
  const query = useQuery(
    splitClientTraceQueryOptions(client, cacheCtx, {
      kind: "requirement",
      id: requirementId,
      scope,
      poll: true,
      enabled: !!requirementId,
    }),
  );

  if (!requirementId || query.isError || !query.data) return null;
  const progress = query.data.progress;
  const phase = splitProjectionPhase(progress);
  const failed = phase === "failed";
  const eventId = splitProjectionFailureEventId(progress);
  const syncKey = splitSyncStatusKeyOrUnknown(progress?.sync_status);

  return (
    <span
      className={cn("inline-flex flex-wrap items-center gap-1.5", className)}
      data-testid="split-list-status"
      data-sync-status={syncKey}
      data-projection-phase={phase}
      data-event-id={eventId ?? undefined}
    >
      {progress?.value ? (
        <Badge variant={splitDevStatusVariant(progress.value)} data-testid="split-list-dev-status">
          {splitDevStatusLabel(t, progress.value)}
        </Badge>
      ) : null}
      {phase === "empty" ? (
        <span className="text-caption text-muted-foreground">—</span>
      ) : (
        <Badge
          variant={splitSyncVariant(progress?.sync_status)}
          data-testid="split-list-sync-status"
        >
          {splitSyncStatusLabel(t, progress?.sync_status)}
        </Badge>
      )}
      {failed ? (
        detailHref ? (
          <CollabLink
            href={detailHref}
            className="text-caption font-medium text-destructive underline underline-offset-2"
            data-testid="split-list-failure-entry"
          >
            {t(($) => $.list.failureEntry)}
          </CollabLink>
        ) : (
          <span
            className="text-caption font-medium text-destructive"
            data-testid="split-list-failure-entry"
          >
            {t(($) => $.list.failureEntry)}
          </span>
        )
      ) : null}
    </span>
  );
}
