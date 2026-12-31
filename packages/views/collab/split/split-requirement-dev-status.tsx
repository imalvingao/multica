"use client";

import * as React from "react";
import { useMutation } from "@tanstack/react-query";
import { RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  createSplitRetryKeyStore,
  retrySplitEvent,
  splitProjectionFailureEventId,
} from "@multica/core/collab/split";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  CollabSection,
  InlineSpinner,
  RequirementStateBadge,
  formatDateTime,
} from "../t10/shared";
import { useSplitClient } from "./context";
import { splitErrorInfo } from "./messages";
import {
  splitDevStatusLabel,
  splitDevStatusVariant,
  splitSyncStatusLabel,
  splitSyncVariant,
  type SplitTranslate,
} from "./labels";
import { useSplitProjectionSync } from "./split-projection-sync";
import { SplitTraceNodeList } from "./split-run-summary";

export interface SplitRequirementDevStatusProps {
  requirementId: string;
  /** Requirement workflow state, displayed separately from development status. */
  flowState: string | null | undefined;
  projectId?: string | null;
  className?: string;
  /** Injectable delay for deterministic 429/503 retry tests. */
  retryWait?: (ms: number) => Promise<void>;
  /** Total retry attempts per click; defaults to the contract backoff budget. */
  retryMaxAttempts?: number;
}

function devStatusValue(t: SplitTranslate, value: string | null | undefined): string {
  return splitDevStatusLabel(t, value);
}

/**
 * Read-only development-status rollup on the requirement detail page. It shows
 * the workflow state and mapped development status in separate columns, the
 * sync time/status, and a retry for failed sync events. While a projection is
 * pending it polls with backoff; a pending → visible transition refreshes the
 * collab caches so the recovered rollup is visible without losing context.
 * It never writes the requirement flow state, baseline or acceptance fields.
 */
export function SplitRequirementDevStatus({
  requirementId,
  flowState,
  projectId = null,
  className,
  retryWait,
  retryMaxAttempts,
}: SplitRequirementDevStatusProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const { query: traceQuery, phase, recovered, refresh } = useSplitProjectionSync({
    kind: "requirement",
    id: requirementId,
    projectId,
    enabled: !!requirementId,
    poll: true,
  });
  const [retried, setRetried] = React.useState(false);
  const [retryError, setRetryError] = React.useState<unknown>(null);
  const retryKeysRef = React.useRef<ReturnType<typeof createSplitRetryKeyStore> | null>(null);
  if (!retryKeysRef.current) retryKeysRef.current = createSplitRetryKeyStore();

  const activeEventId = traceQuery.data?.progress?.event_id ?? null;

  const retryMutation = useMutation({
    mutationFn: (eventId: string) =>
      retrySplitEvent(client, eventId, {
        keys: retryKeysRef.current ?? undefined,
        wait: retryWait,
        maxAttempts: retryMaxAttempts,
      }),
    onSuccess: async () => {
      setRetried(true);
      setRetryError(null);
      await refresh();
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

  // One idempotency key per event id; drop keys from earlier failed events.
  React.useEffect(() => {
    retryKeysRef.current?.retainOnly(activeEventId);
  }, [activeEventId]);

  if (!requirementId || traceQuery.isError || !traceQuery.data) return null;
  const trace = traceQuery.data;
  const progress = trace.progress;
  const syncKey = phaseToSyncKey(phase);
  const retryableEventId = splitProjectionFailureEventId(progress);
  const linked = trace.nodes.filter(
    (node) => node.kind === "epic" || node.kind === "story",
  );
  const pending = retryMutation.isPending;
  const refreshing = traceQuery.isFetching;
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
        data-projection-phase={phase}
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
                <Badge variant={splitDevStatusVariant(progress.value)}>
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
                variant={splitSyncVariant(progress?.sync_status)}
                data-testid="split-sync-status"
              >
                {progress
                  ? splitSyncStatusLabel(t, progress.sync_status)
                  : t(($) => $.sync.unknown)}
              </Badge>
              {retryableEventId ? (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={pending}
                  data-testid="split-sync-retry"
                  onClick={() => retryMutation.mutate(retryableEventId)}
                >
                  {pending ? <InlineSpinner /> : <RefreshCw className="size-4" />}
                  {pending ? t(($) => $.summary.retrying) : t(($) => $.summary.retry)}
                </Button>
              ) : null}
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={refreshing}
                data-testid="split-sync-refresh"
                onClick={() => void refresh()}
              >
                <RefreshCw className={cn("size-4", refreshing && "animate-spin")} />
                {t(($) => $.summary.refresh)}
              </Button>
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
        {phase === "failed" ? (
          <Alert
            variant="destructive"
            data-testid="split-sync-failed"
            data-event-id={progress?.event_id ?? undefined}
          >
            <AlertDescription>
              <div className="flex flex-col gap-1">
                <span>{t(($) => $.summary.failedHint)}</span>
                {retryableEventId ? (
                  <span className="text-caption" data-testid="split-sync-failed-event">
                    {t(($) => $.summary.failedEvent, { eventId: retryableEventId })}
                  </span>
                ) : null}
              </div>
            </AlertDescription>
          </Alert>
        ) : null}
        {phase === "pending" ? (
          <Alert data-testid="split-sync-pending">
            <AlertDescription>{t(($) => $.summary.pendingHint)}</AlertDescription>
          </Alert>
        ) : null}
        {recovered ? (
          <Alert data-testid="split-sync-recovered">
            <AlertDescription>{t(($) => $.summary.recovered)}</AlertDescription>
          </Alert>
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

function phaseToSyncKey(phase: string): string {
  switch (phase) {
    case "visible":
      return "synced";
    case "pending":
      return "pending";
    case "failed":
      return "failed";
    case "disabled":
      return "disabled";
    default:
      return "unknown";
  }
}
