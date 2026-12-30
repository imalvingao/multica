"use client";

import * as React from "react";
import { QueryClientContext, useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, RefreshCw, RotateCcw } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import {
  splitKeys,
  splitTraceQueryOptions,
} from "@multica/core/collab/split";
import { createIdempotencyKey } from "@multica/core/collab/t08/api";
import { useWorkspaceSlug } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import { splitErrorInfo, splitErrorMessage } from "./messages";

export interface SplitRdStatusProps {
  requirementId: string;
  projectId?: string | null;
  className?: string;
}

/**
 * Requirement-level RD progress card. Reads the split trace for the
 * requirement and surfaces the latest progress value, its sync status, and a
 * retry control when a downstream sync event failed. Hidden while loading or
 * when the requirement has no split progress yet.
 */
export function SplitRdStatus(props: SplitRdStatusProps) {
  const queryClient = React.useContext(QueryClientContext);
  const slug = useWorkspaceSlug();
  if (!queryClient || !slug) return null;
  return <SplitRdStatusInner {...props} />;
}

function SplitRdStatusInner({ requirementId, projectId, className }: SplitRdStatusProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const queryClient = useQueryClient();
  const scope = useSplitScope(projectId ?? null);
  const cacheCtx = useSplitCacheContext(projectId ?? null);
  const [retrying, setRetrying] = React.useState(false);
  const [retried, setRetried] = React.useState(false);
  const [retryError, setRetryError] = React.useState<string | null>(null);

  const traceOptions = splitTraceQueryOptions(client, cacheCtx, {
    kind: "requirement",
    id: requirementId,
    scope,
    poll: true,
  });
  const traceQuery = useQuery({
    ...traceOptions,
    enabled: !!requirementId && !!cacheCtx.workspaceId,
  });

  if (!requirementId || !cacheCtx.workspaceId || traceQuery.isError || traceQuery.isLoading || !traceQuery.data) {
    return null;
  }
  const progress = traceQuery.data.progress;
  if (!progress) return null;
  const trace = traceQuery.data;
  const syncPending =
    !!progress.event_id &&
    progress.sync_status !== "synced" &&
    progress.sync_status !== "done";
  const nodeCount = trace.nodes.length;

  const handleRefresh = () => {
    setRetried(false);
    setRetryError(null);
    void traceQuery.refetch();
  };

  const handleRetry = async () => {
    if (!progress.event_id || retrying) return;
    setRetrying(true);
    setRetryError(null);
    setRetried(false);
    try {
      await client.retryEvent(progress.event_id, {
        idempotencyKey: createIdempotencyKey(),
      });
      await queryClient.invalidateQueries({
        queryKey: splitKeys.trace(cacheCtx, "requirement", requirementId),
      });
      setRetried(true);
      await traceQuery.refetch();
    } catch (err) {
      setRetryError(splitErrorMessage(t, splitErrorInfo(err)));
    } finally {
      setRetrying(false);
    }
  };

  return (
    <Card className={cn(className)} data-testid="split-rd-status">
      <CardHeader className="flex flex-row items-center justify-between gap-2">
        <CardTitle className="flex items-center gap-1.5 text-body">
          <Activity className="size-4" />
          {t(($) => $.rd.title)}
        </CardTitle>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          onClick={handleRefresh}
          data-testid="split-rd-refresh"
        >
          <RefreshCw className="size-3.5" />
          {t(($) => $.rd.refresh)}
        </Button>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2 text-caption">
          <span className="text-muted-foreground">{t(($) => $.rd.statusLabel)}</span>
          <Badge variant="info" size="sm" data-testid="split-rd-value">
            {progress.value}
          </Badge>
          <span className="text-muted-foreground">{t(($) => $.rd.syncLabel)}</span>
          <Badge variant="outline" size="sm" data-testid="split-rd-sync">
            {progress.sync_status}
          </Badge>
        </div>
        <div className="flex flex-wrap items-center gap-3 text-caption text-muted-foreground">
          {progress.updated_at ? (
            <span>{t(($) => $.rd.updatedAt, { time: progress.updated_at })}</span>
          ) : null}
          <span>{t(($) => $.rd.nodeCount, { count: nodeCount })}</span>
        </div>
        {syncPending ? (
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={retrying}
              onClick={() => void handleRetry()}
              data-testid="split-rd-retry"
            >
              <RotateCcw className="size-3.5" />
              {t(($) => $.rd.retry)}
            </Button>
            {retried ? (
              <span className="text-caption text-muted-foreground" data-testid="split-rd-retried">
                {t(($) => $.rd.retrySent)}
              </span>
            ) : null}
          </div>
        ) : null}
        {retryError ? (
          <Alert variant="destructive">
            <AlertDescription data-testid="split-rd-retry-error">{retryError}</AlertDescription>
          </Alert>
        ) : null}
      </CardContent>
    </Card>
  );
}
