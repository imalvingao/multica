"use client";

import { useQuery } from "@tanstack/react-query";
import { History } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import {
  collabBaselinesOptions,
  collabEventsOptions,
  type CollabEvent,
  type CollabScope,
} from "@multica/core/collab/t03";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { useCollabClient, useCollabPaths, useCollabQueryContext } from "./context";
import { BaselineVersionList } from "./baseline-section";
import {
  EmptyBlock,
  ErrorBlock,
  LoadingBlock,
  actorName,
  formatDateTime,
  useCollabLabel,
} from "./shared";

const SYNC_EVENT_TYPES = new Set(["demand.baseline.confirmed"]);

function stringField(payload: Record<string, unknown> | undefined, key: string): string | undefined {
  const value = payload?.[key];
  return typeof value === "string" && value ? value : undefined;
}

function numberField(payload: Record<string, unknown> | undefined, key: string): number | undefined {
  const value = payload?.[key];
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function EventRow({ event, showRequirement }: { event: CollabEvent; showRequirement?: boolean }) {
  const { t } = useT("collab_t03");
  const label = useCollabLabel();
  const wsPaths = useCollabPaths();
  const typeLabel =
    label(`history.event_types.${event.type}`) === `history.event_types.${event.type}`
      ? event.type
      : label(`history.event_types.${event.type}`);
  const isSync = SYNC_EVENT_TYPES.has(event.type);
  const toState = stringField(event.payload, "to_state");
  const reopened = event.payload?.reopen === true;
  const baselineNo = numberField(event.payload, "no");
  const requirementId = stringField(event.refs, "requirement_id");
  const baselineId = stringField(event.refs, "baseline_id");
  const changeId = stringField(event.refs, "change_id");

  return (
    <li className="rounded-lg border p-3" data-event-type={event.type}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-body font-medium">{typeLabel}</span>
        {isSync ? <Badge variant="info">{t(($) => $.history.sync_event)}</Badge> : null}
        {reopened ? <Badge variant="warning">{t(($) => $.history.reopened)}</Badge> : null}
        {baselineNo != null ? (
          <Badge variant="neutral">{t(($) => $.common.baseline_version, { no: baselineNo })}</Badge>
        ) : null}
        <span className="ml-auto text-caption text-muted-foreground">
          {formatDateTime(event.occurred_at)}
        </span>
      </div>
      {toState ? (
        <p className="mt-2 text-body">
          {t(($) => $.history.transitioned_to, {
            state: label(`states.${toState}`) === `states.${toState}` ? toState : label(`states.${toState}`),
          })}
        </p>
      ) : null}
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground">
        <span>
          {t(($) => $.history.actor)}:{" "}
          {actorName(event.actor?.name, event.actor?.id, event.actor?.type ?? t(($) => $.common.unknown_actor))}
        </span>
        {showRequirement && requirementId && wsPaths ? (
          <AppLink
            href={wsPaths.collabRequirement(requirementId)}
            className="underline underline-offset-4"
          >
            {requirementId}
          </AppLink>
        ) : null}
        {baselineId && wsPaths ? (
          <AppLink href={wsPaths.collabBaseline(baselineId)} className="underline underline-offset-4">
            {t(($) => $.common.open_baseline)}
          </AppLink>
        ) : null}
        {changeId && wsPaths ? (
          <AppLink href={wsPaths.collabChange(changeId)} className="underline underline-offset-4">
            {t(($) => $.common.open_change)}
          </AppLink>
        ) : null}
        {event.event_id ? (
          <span>{t(($) => $.common.event_id, { id: event.event_id })}</span>
        ) : null}
        {event.trace_id ? (
          <span>{t(($) => $.common.trace_id, { id: event.trace_id })}</span>
        ) : null}
      </div>
      {event.payload && Object.keys(event.payload).length > 0 ? (
        <details className="mt-2">
          <summary className="cursor-pointer text-caption text-muted-foreground">
            {t(($) => $.history.payload)}
          </summary>
          <pre className="mt-2 max-h-60 overflow-auto rounded-md bg-muted p-2 text-caption">
            {JSON.stringify(event.payload, null, 2)}
          </pre>
        </details>
      ) : null}
    </li>
  );
}

export function HistoryEventList({
  events,
  showRequirement,
}: {
  events: CollabEvent[];
  showRequirement?: boolean;
}) {
  const { t } = useT("collab_t03");
  if (events.length === 0) {
    return <EmptyBlock title={t(($) => $.history.empty)} />;
  }
  const sorted = [...events].sort((a, b) => (b.occurred_at || "").localeCompare(a.occurred_at || ""));
  return (
    <ul className="flex flex-col gap-3">
      {sorted.map((event) => (
        <EventRow key={event.event_id || `${event.type}-${event.occurred_at}-${event.seq ?? ""}`} event={event} showRequirement={showRequirement} />
      ))}
    </ul>
  );
}

export function EventsPanel({
  requirementId,
  showRequirement,
  title,
  scope,
}: {
  requirementId?: string;
  showRequirement?: boolean;
  title?: string;
  scope?: CollabScope;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const query = useQuery(collabEventsOptions(client, ctx, requirementId, scope));
  const events = query.data ?? [];

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="text-title-sm font-medium">{title ?? t(($) => $.history.events_title)}</h2>
        <p className="text-caption text-muted-foreground">{t(($) => $.history.subtitle)}</p>
      </div>
      <Alert>
        <History />
        <AlertDescription>{t(($) => $.history.sync_note)}</AlertDescription>
      </Alert>
      {query.isLoading ? (
        <LoadingBlock />
      ) : query.error ? (
        <ErrorBlock error={query.error} onRetry={() => void query.refetch()} />
      ) : (
        <HistoryEventList events={events} showRequirement={showRequirement} />
      )}
    </div>
  );
}

export function HistoryPanel({
  requirementId,
  showRequirement,
  scope,
}: {
  requirementId?: string;
  showRequirement?: boolean;
  scope?: CollabScope;
}) {
  const { t } = useT("collab_t03");
  const client = useCollabClient();
  const ctx = useCollabQueryContext();
  const baselinesQuery = useQuery({
    ...collabBaselinesOptions(client, ctx, requirementId ?? "", scope),
    enabled: Boolean(requirementId),
  });
  const baselines = baselinesQuery.data ?? [];

  return (
    <div className="flex flex-col gap-6">
      {requirementId ? (
        <section className="flex flex-col gap-3">
          <h2 className="text-title-sm font-medium">{t(($) => $.history.versions_title)}</h2>
          {baselinesQuery.isLoading ? (
            <LoadingBlock />
          ) : baselinesQuery.error ? (
            <ErrorBlock error={baselinesQuery.error} onRetry={() => void baselinesQuery.refetch()} />
          ) : baselines.length === 0 ? (
            <EmptyBlock title={t(($) => $.baselines.empty_requirement)} />
          ) : (
            <BaselineVersionList baselines={baselines} showConfirm={false} />
          )}
        </section>
      ) : null}
      <EventsPanel requirementId={requirementId} showRequirement={showRequirement} scope={scope} />
    </div>
  );
}
