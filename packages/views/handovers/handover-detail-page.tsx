"use client";

import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  ArrowLeft,
  ArrowLeftRight,
  RefreshCw,
} from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useActorName } from "@multica/core/workspace/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  allowedActionsForHandover,
  handoverDetailQueryOptions,
  handoverKeys,
  isInFlightStatus,
  type Handover,
  type HandoverAction,
  type HandoverScope,
} from "@multica/core/collab/t10";
import { AppLink } from "../navigation";
import { PageHeader } from "../layout/page-header";
import { CollectionPageState } from "../layout/collection-page";
import { useT } from "../i18n";
import { useHandoverActorId, useHandoverScope } from "./hooks";
import {
  isForbiddenError,
  isNotFoundError,
  useHandoverErrorText,
} from "./errors";
import { formatHandoverTime, shortHandoverId } from "./format";
import { HandoverStatusBadge } from "./components/status-badge";
import { ReceiverList } from "./components/receiver-list";
import { HandoverActionDialog } from "./components/handover-action-dialog";

function fallbackScope(): HandoverScope {
  return { tenantId: null, workspaceId: "__none__", kind: "workspace" };
}

function actionLabelKey(action: HandoverAction) {
  return action;
}

function HandoverDetailBanner({ handover }: { handover: Handover }) {
  const { t } = useT("handovers");
  if (isInFlightStatus(handover.status)) {
    return (
      <Alert data-slot="handover-detail-banner" data-state="in_flight">
        <ArrowLeftRight />
        <AlertTitle>{t(($) => $.detail.in_flight_title)}</AlertTitle>
        <AlertDescription>
          {t(($) => $.detail.in_flight_description)}
        </AlertDescription>
      </Alert>
    );
  }
  if (handover.status === "accepted") {
    return (
      <Alert data-slot="handover-detail-banner" data-state="accepted">
        <AlertTitle>{t(($) => $.detail.terminal_accepted_title)}</AlertTitle>
        <AlertDescription>
          {t(($) => $.detail.terminal_accepted_description)}
        </AlertDescription>
      </Alert>
    );
  }
  if (handover.status === "rejected") {
    return (
      <Alert data-slot="handover-detail-banner" data-state="rejected">
        <AlertTitle>{t(($) => $.detail.terminal_rejected_title)}</AlertTitle>
        <AlertDescription>
          {t(($) => $.detail.terminal_rejected_description)}
        </AlertDescription>
      </Alert>
    );
  }
  if (handover.status === "revoked") {
    return (
      <Alert data-slot="handover-detail-banner" data-state="revoked">
        <AlertTitle>{t(($) => $.detail.terminal_revoked_title)}</AlertTitle>
        <AlertDescription>
          {t(($) => $.detail.terminal_revoked_description)}
        </AlertDescription>
      </Alert>
    );
  }
  return null;
}

export function HandoverDetailPage({ handoverId }: { handoverId: string }) {
  const { t } = useT("handovers");
  const p = useWorkspacePaths();
  const queryClient = useQueryClient();
  const scope = useHandoverScope();
  const actorId = useHandoverActorId();
  const errorText = useHandoverErrorText();
  const { getActorName } = useActorName();
  const [dialogAction, setDialogAction] = useState<HandoverAction | null>(null);
  const resolvedScope = scope ?? fallbackScope();

  const detailQuery = useQuery({
    ...handoverDetailQueryOptions(resolvedScope, handoverId),
    enabled: Boolean(scope && handoverId),
  });

  const envelope = detailQuery.data;
  const handover = envelope?.handover;

  const actions = useMemo(
    () =>
      handover && actorId
        ? allowedActionsForHandover(handover, actorId, envelope?.allowed_actions)
        : [],
    [handover, actorId, envelope?.allowed_actions],
  );

  const refresh = () => {
    if (scope) {
      void queryClient.invalidateQueries({ queryKey: handoverKeys.all(scope) });
    }
    void detailQuery.refetch();
  };

  const headerTitle = t(($) => $.detail.title, {
    id: shortHandoverId(handoverId),
  });

  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader>
        <AppLink
          href={p.handovers()}
          aria-label={t(($) => $.detail.back)}
          className="flex size-7 shrink-0 items-center justify-center rounded-button text-muted-foreground hover:bg-muted hover:text-foreground"
        >
          <ArrowLeft className="size-4" />
        </AppLink>
        <h1 className="min-w-0 flex-1 truncate text-body font-medium">{headerTitle}</h1>
        {handover ? (
          <div className="flex shrink-0 items-center gap-1.5" data-slot="handover-detail-actions">
            {actions.map((action) => (
              <Button
                key={action}
                type="button"
                size="sm"
                variant={
                  action === "accept"
                    ? "default"
                    : action === "reject" || action === "revoke"
                      ? "destructive"
                      : "outline"
                }
                onClick={() => setDialogAction(action)}
                data-slot="handover-detail-action"
                data-action={actionLabelKey(action)}
              >
                {action === "accept"
                  ? t(($) => $.action.accept)
                  : action === "reject"
                    ? t(($) => $.action.reject)
                    : action === "revoke"
                      ? t(($) => $.action.revoke)
                      : t(($) => $.action.remind)}
              </Button>
            ))}
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={refresh}
              aria-label={t(($) => $.list.refresh)}
            >
              <RefreshCw />
            </Button>
          </div>
        ) : null}
      </PageHeader>

      <div className="min-h-0 flex-1 overflow-y-auto px-[var(--page-padding-x,var(--space-md,1rem))] py-5">
        <div className="mx-auto w-full max-w-3xl space-y-4">
          {!scope || detailQuery.isLoading ? (
            <div className="space-y-3" role="status" aria-label={t(($) => $.detail.loading)}>
              <Skeleton className="h-16 w-full" />
              <Skeleton className="h-48 w-full" />
              <Skeleton className="h-32 w-full" />
            </div>
          ) : detailQuery.isError ? (
            isNotFoundError(detailQuery.error) ? (
              <CollectionPageState
                icon={AlertCircle}
                tone="warning"
                title={t(($) => $.detail.not_found_title)}
                description={t(($) => $.detail.not_found_description)}
                actions={
                  <Button type="button" variant="outline" size="sm" render={<AppLink href={p.handovers()} />}>
                    {t(($) => $.detail.back)}
                  </Button>
                }
              />
            ) : isForbiddenError(detailQuery.error) ? (
              <CollectionPageState
                icon={AlertCircle}
                tone="destructive"
                title={t(($) => $.detail.forbidden_title)}
                description={t(($) => $.detail.forbidden_description)}
              />
            ) : (
              <CollectionPageState
                icon={AlertCircle}
                tone="destructive"
                role="alert"
                title={t(($) => $.detail.error_title)}
                description={errorText(detailQuery.error)}
                actions={
                  <Button type="button" size="sm" onClick={refresh}>
                    {t(($) => $.detail.retry)}
                  </Button>
                }
              />
            )
          ) : handover ? (
            <>
              <HandoverDetailBanner handover={handover} />

              <Card>
                <CardHeader>
                  <CardTitle role="heading" aria-level={2} className="flex items-center gap-2 text-title-sm">
                    <ArrowLeftRight className="size-4 text-muted-foreground" />
                    {t(($) => $.detail.overview_title)}
                    <HandoverStatusBadge status={handover.status} />
                  </CardTitle>
                </CardHeader>
                <CardContent>
                  <dl className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.subject)}
                      </dt>
                      <dd className="text-body break-all" data-slot="handover-subject">
                        {handover.subject
                          ? t(($) => $.detail.subject_ref, {
                              kind: handover.subject.kind,
                              id: handover.subject.id,
                            })
                          : t(($) => $.detail.subject_notice)}
                      </dd>
                    </div>
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.id)}
                      </dt>
                      <dd className="text-body break-all">{handover.id}</dd>
                    </div>
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.transition)}
                      </dt>
                      <dd className="text-body" data-slot="handover-transition">
                        {t(($) => $.list.source_to_target, {
                          source: handover.source_state,
                          target: handover.to_state ?? t(($) => $.list.no_target),
                        })}
                      </dd>
                    </div>
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.initiator)}
                      </dt>
                      <dd className="text-body">
                        {getActorName("member", handover.created_by)}
                      </dd>
                    </div>
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.created_at)}
                      </dt>
                      <dd className="text-body">
                        <time dateTime={handover.created_at}>
                          {formatHandoverTime(handover.created_at)}
                        </time>
                      </dd>
                    </div>
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.updated_at)}
                      </dt>
                      <dd className="text-body">
                        <time dateTime={handover.updated_at}>
                          {formatHandoverTime(handover.updated_at)}
                        </time>
                      </dd>
                    </div>
                    {handover.accepted_at ? (
                      <div className="min-w-0 space-y-0.5">
                        <dt className="text-caption text-muted-foreground">
                          {t(($) => $.detail.fields.accepted_at)}
                        </dt>
                        <dd className="text-body">
                          <time dateTime={handover.accepted_at}>
                            {formatHandoverTime(handover.accepted_at)}
                          </time>
                        </dd>
                      </div>
                    ) : null}
                    {handover.closed_at ? (
                      <div className="min-w-0 space-y-0.5">
                        <dt className="text-caption text-muted-foreground">
                          {t(($) => $.detail.fields.closed_at)}
                        </dt>
                        <dd className="text-body">
                          <time dateTime={handover.closed_at}>
                            {formatHandoverTime(handover.closed_at)}
                          </time>
                        </dd>
                      </div>
                    ) : null}
                    {handover.close_reason ? (
                      <div className="min-w-0 space-y-0.5 sm:col-span-2">
                        <dt className="text-caption text-muted-foreground">
                          {t(($) => $.detail.fields.closed_reason)}
                        </dt>
                        <dd className="text-body" data-slot="handover-closed-reason">
                          {handover.close_reason}
                        </dd>
                      </div>
                    ) : null}
                    {handover.comment ? (
                      <div className="min-w-0 space-y-0.5 sm:col-span-2">
                        <dt className="text-caption text-muted-foreground">
                          {t(($) => $.detail.fields.comment)}
                        </dt>
                        <dd className="text-body whitespace-pre-wrap" data-slot="handover-comment">
                          {handover.comment}
                        </dd>
                      </div>
                    ) : null}
                    <div className="min-w-0 space-y-0.5">
                      <dt className="text-caption text-muted-foreground">
                        {t(($) => $.detail.fields.rev)}
                      </dt>
                      <dd className="text-body tabular-nums" data-slot="handover-rev">
                        {handover.rev}
                      </dd>
                    </div>
                  </dl>
                  {actions.length === 0 ? (
                    <p
                      className="mt-4 text-label text-muted-foreground"
                      role="note"
                      data-slot="handover-no-actions"
                    >
                      {t(($) => $.detail.no_actions)}
                    </p>
                  ) : null}
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle role="heading" aria-level={2} className="text-title-sm">
                    {t(($) => $.detail.receivers_title)}
                  </CardTitle>
                </CardHeader>
                <CardContent>
                  <ReceiverList handover={handover} />
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle role="heading" aria-level={2} className="text-title-sm">
                    {t(($) => $.detail.reminds_title)}
                  </CardTitle>
                </CardHeader>
                <CardContent>
                  {handover.reminds && handover.reminds.length > 0 ? (
                    <ul className="space-y-2" data-slot="handover-remind-list">
                      {handover.reminds.map((remind, index) => (
                        <li
                          key={remind.id ?? `${remind.created_at}-${index}`}
                          className="rounded-md border px-3 py-2 text-label"
                          data-slot="handover-remind-row"
                        >
                          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                            <span className="font-medium">
                              {getActorName("member", remind.actor_id)}
                            </span>
                            <span className="text-muted-foreground">
                              {t(($) => $.detail.remind_summary, {
                                count: remind.receiver_ids.length,
                              })}
                            </span>
                            <span className="text-caption text-muted-foreground">
                              {formatHandoverTime(remind.created_at)}
                            </span>
                          </div>
                          {remind.note ? (
                            <p className="mt-1 text-muted-foreground">{remind.note}</p>
                          ) : null}
                        </li>
                      ))}
                    </ul>
                  ) : (handover.remind_count ?? 0) > 0 ? (
                    <div className="space-y-1 text-label" data-slot="handover-remind-summary">
                      <p className="font-medium">
                        {t(($) => $.detail.remind_count, {
                          count: handover.remind_count ?? 0,
                        })}
                      </p>
                      {handover.last_reminded_at ? (
                        <p className="text-caption text-muted-foreground">
                          {t(($) => $.detail.last_reminded, {
                            time: formatHandoverTime(handover.last_reminded_at),
                          })}
                        </p>
                      ) : null}
                    </div>
                  ) : (
                    <p className="text-label text-muted-foreground" data-slot="handover-reminds-empty">
                      {t(($) => $.detail.reminds_empty)}
                    </p>
                  )}
                </CardContent>
              </Card>
            </>
          ) : null}
        </div>
      </div>

      {scope && handover && dialogAction ? (
        <HandoverActionDialog
          scope={scope}
          handover={handover}
          action={dialogAction}
          onOpenChange={(open) => {
            if (!open) setDialogAction(null);
          }}
          onRefresh={refresh}
        />
      ) : null}
    </div>
  );
}
