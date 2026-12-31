"use client";

import * as React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  splitPolicyDevStatuses,
  splitProgressRetryable,
  splitSyncStatusKey,
  splitTraceLinkedNodes,
  splitClientTraceQueryOptions,
} from "@multica/core/collab/split";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  CollabSection,
  InlineSpinner,
  RequirementStateBadge,
  formatDateTime,
} from "../t10/shared";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import { splitErrorInfo } from "./messages";
import {
  splitStateLabel,
  splitSyncStatusLabel,
  type SplitTranslate,
} from "./labels";
import { SplitTraceNodeList } from "./split-run-summary";

export interface SplitRequirementDevStatusProps {
  requirementId: string;
  /** Requirement workflow state, displayed separately from development status. */
  flowState: string | null | undefined;
  projectId?: string | null;
  className?: string;
}

const DEV_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  pending: "neutral",
  in_progress: "info",
  active: "info",
  blocked: "warning",
  done: "success",
};

const SYNC_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  synced: "success",
  pending: "info",
  failed: "destructive",
  disabled: "neutral",
  unknown: "neutral",
};

function devStatusValue(t: SplitTranslate, value: string | null | undefined): string {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return "—";
  if ((splitPolicyDevStatuses() as readonly string[]).includes(trimmed)) {
    return splitStateLabel(t, trimmed);
  }
  return trimmed;
}

/**
 * Read-only development-status rollup on the requirement detail page. It shows
 * the workflow state and mapped development status in separate columns, the
 * sync time/status, and a retry for failed sync events. It never writes the
 * requirement flow state, baseline or acceptance fields.
 */
export function SplitRequirementDevStatus({
  requirementId,
  flowState,
  projectId = null,
  className,
}: SplitRequirementDevStatusProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const queryClient = useQueryClient();
  const scope = useSplitScope(projectId);
  const cacheCtx = useSplitCacheContext(projectId);
  const [retried, setRetried] = React.useState(false);
  const [retryError, setRetryError] = React.useState<unknown>(null);

  const traceQueryOptions = splitClientTraceQueryOptions(client, cacheCtx, {
    kind: "requirement",
    id: requirementId,
    scope,
    poll: true,
    enabled: !!requirementId,
  });
  const traceQuery = useQuery(traceQueryOptions);

  const retryMutation = useMutation({
    mutationFn: (eventId: string) => client.retryEvent(eventId),
    onSuccess: async () => {
      setRetried(true);
      setRetryError(null);
      await queryClient.invalidateQueries({ queryKey: traceQueryOptions.queryKey });
    },
    onError: (err) => {
      setRetried(false);
      setRetryError(err);
    },
  });

  React.useEffect(() => {
    setRetried(false);
    setRetryError(null);
  }, [requirementId]);

  if (!requirementId || traceQuery.isError || !traceQuery.data) return null;
  const trace = traceQuery.data;
  const progress = trace.progress;
  const syncKey = splitSyncStatusKey(progress?.sync_status) ?? "unknown";
  const retryable = splitProgressRetryable(progress);
  const linked = splitTraceLinkedNodes(trace).filter(
    (node) => node.kind === "epic" || node.kind === "story",
  );
  const pending = retryMutation.isPending;
  const retryErrInfo = retryError ? splitErrorInfo(retryError) : null;
  const retryErrText =
    retryErrInfo && (retryErrInfo.status === 403 || retryErrInfo.code === "DENIED")
      ? t(($) => $.summary.retryForbidden)
      : t(($) => $.summary.retryError);

  return (
    <CollabSection
      title={t(($) => $.summary.title)}
      description={t(($) => $.summary.description)}
      actions={<Badge variant="neutral">{t(($) => $.summary.readOnly)}</Badge>}
    >
      <div
        className={cn("flex flex-col gap-4", className)}
        data-testid="split-dev-status"
        data-sync-status={syncKey}
      >
        <dl className="grid gap-4 md:grid-cols-2">
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.summary.flowState)}
            </dt>
            <dd data-testid="split-flow-state">
              <RequirementStateBadge state={flowState} />
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.summary.devStatus)}
            </dt>
            <dd data-testid="split-dev-status-value">
              {progress && progress.value ? (
                <Badge variant={DEV_VARIANT[progress.value] ?? "neutral"}>
                  {devStatusValue(t, progress.value)}
                </Badge>
              ) : (
                <Badge variant="neutral">—</Badge>
              )}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.summary.updatedAt)}
            </dt>
            <dd data-testid="split-sync-updated">
              {progress ? formatDateTime(progress.updated_at) : "—"}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-caption text-muted-foreground">
              {t(($) => $.summary.syncStatus)}
            </dt>
            <dd className="flex flex-wrap items-center gap-2">
              <Badge
                variant={SYNC_VARIANT[syncKey] ?? "neutral"}
                data-testid="split-sync-status"
              >
                {progress
                  ? splitSyncStatusLabel(t, progress.sync_status)
                  : t(($) => $.sync.unknown)}
              </Badge>
              {retryable && progress?.event_id ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={pending}
                  data-testid="split-sync-retry"
                  onClick={() => retryMutation.mutate(progress.event_id!)}
                >
                  {pending ? <InlineSpinner /> : <RefreshCw className="size-4" />}
                  {pending ? t(($) => $.summary.retrying) : t(($) => $.summary.retry)}
                </Button>
              ) : null}
            </dd>
          </div>
        </dl>

        {progress ? null : (
          <div className="flex flex-col gap-1" data-testid="split-dev-status-empty">
            <p className="text-body">{t(($) => $.summary.empty)}</p>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.summary.emptyHint)}
            </p>
          </div>
        )}
        {progress && syncKey === "disabled" ? (
          <p className="text-caption text-muted-foreground" data-testid="split-sync-disabled">
            {t(($) => $.summary.disabledHint)}
          </p>
        ) : null}
        {retried ? (
          <Alert data-testid="split-sync-retried">
            <AlertDescription>{t(($) => $.summary.retryQueued)}</AlertDescription>
          </Alert>
        ) : null}
        {retryError ? (
          <Alert variant="destructive" data-testid="split-sync-retry-error">
            <AlertDescription>{retryErrText}</AlertDescription>
          </Alert>
        ) : null}

        <div className="flex flex-col gap-2" data-testid="split-linked-items">
          <h3 className="text-body font-medium">{t(($) => $.summary.linkedTitle)}</h3>
          <SplitTraceNodeList
            nodes={linked}
            emptyLabel={t(($) => $.summary.linkedEmpty)}
          />
        </div>
      </div>
    </CollabSection>
  );
}
