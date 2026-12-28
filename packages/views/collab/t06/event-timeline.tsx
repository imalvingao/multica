"use client";

import * as React from "react";
import { Bot, Clock, Link2, Server, UserRound } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { cn } from "@multica/ui/lib/utils";
import {
  eventKey,
  extractEventChanges,
  extractEventCorrection,
  extractEventEvidence,
  extractEventRefs,
  failureKind,
  formatTimestamp,
  parseStreamId,
  type CollabEvent,
} from "@multica/core/collab/t06";
import { useT } from "../../i18n";
import {
  ActorTypeBadge,
  categoryBadgeVariant,
  FailureBadge,
  JsonBlock,
  ShortId,
  SourceBadge,
  useCollabLabels,
} from "./shared";

export function ActorIcon({ type }: { type: string }) {
  if (type === "agent") return <Bot className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
  if (type === "system") return <Server className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
  return <UserRound className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />;
}

export function EventTimelineList({
  events,
  selectedKey,
  onSelect,
}: {
  events: CollabEvent[];
  selectedKey: string | null;
  onSelect: (key: string) => void;
}) {
  const { t } = useT("collab_t06");
  const labels = useCollabLabels();

  return (
    <div
      role="list"
      aria-label={t(($) => $.history.timelineLabel)}
      className="flex flex-col gap-2"
    >
      {events.map((event) => {
        const key = eventKey(event);
        const selected = key === selectedKey;
        const stream = parseStreamId(event.stream_id);
        const failure = failureKind(event);
        const actorType = event.actor?.type ?? "system";
        return (
          <div role="listitem" key={key}>
            <button
              type="button"
              data-testid="collab-timeline-item"
              aria-pressed={selected}
              onClick={() => onSelect(key)}
              className={cn(
                "w-full rounded-lg border p-3 text-left transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring",
                selected
                  ? "border-brand bg-brand/5 ring-1 ring-brand/30"
                  : "border-border bg-card hover:bg-muted/40",
              )}
            >
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <Badge variant={categoryBadgeVariant(event.type)}>
                    {labels.category(event.type)}
                  </Badge>
                  <span className="font-medium">{labels.eventType(event.type)}</span>
                  {failure ? <FailureBadge kind={failure} /> : null}
                </div>
                <time
                  dateTime={event.occurred_at}
                  className="flex shrink-0 items-center gap-1 text-caption text-muted-foreground"
                >
                  <Clock className="size-3" aria-hidden="true" />
                  {formatTimestamp(event.occurred_at)}
                </time>
              </div>
              <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-muted-foreground">
                <span className="inline-flex items-center gap-1">
                  <Badge variant="outline">{labels.entity(stream.entityType)}</Badge>
                  <ShortId value={stream.entityId} />
                </span>
                <SourceBadge source={event.source} />
                <span className="inline-flex items-center gap-1">
                  <ActorIcon type={actorType} />
                  <span>{labels.actorType(actorType)}</span>
                  {event.actor?.id ? <ShortId value={event.actor.id} /> : null}
                </span>
                <span>#{event.seq}</span>
              </div>
            </button>
          </div>
        );
      })}
    </div>
  );
}

function MetaRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[minmax(7rem,auto)_1fr] gap-2 py-1">
      <dt className="text-caption text-muted-foreground">{label}</dt>
      <dd className="min-w-0 text-body break-words">{children}</dd>
    </div>
  );
}

export function EventDetailPanel({ event }: { event: CollabEvent | null }) {
  const { t } = useT("collab_t06");
  const labels = useCollabLabels();
  if (!event) {
    return (
      <div className="rounded-lg border border-dashed p-6 text-body text-muted-foreground">
        {t(($) => $.history.selectPrompt)}
      </div>
    );
  }

  const stream = parseStreamId(event.stream_id);
  const failure = failureKind(event);
  const changes = extractEventChanges(event);
  const correction = extractEventCorrection(event);
  const refs = extractEventRefs(event);
  const evidence = extractEventEvidence(event);
  const actorType = event.actor?.type ?? "system";

  return (
    <div className="flex flex-col gap-4 rounded-lg border bg-card p-4" data-testid="collab-event-detail">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex flex-col gap-1">
          <h2 className="font-heading text-title-sm font-semibold">
            {labels.eventType(event.type)}
          </h2>
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant={categoryBadgeVariant(event.type)}>
              {labels.category(event.type)}
            </Badge>
            <Badge variant="outline">{event.type}</Badge>
            {failure ? <FailureBadge kind={failure} /> : null}
          </div>
        </div>
        <Badge variant="neutral">{t(($) => $.history.readOnly)}</Badge>
      </div>

      <p className="text-caption text-muted-foreground">
        {t(($) => $.eventDetail.immutable)} {t(($) => $.eventDetail.correctionHint)}
      </p>

      {correction ? (
        <section
          className="flex flex-col gap-2 rounded-md border border-warning/50 bg-warning/5 p-3"
          data-testid="collab-event-correction"
        >
          <h3 className="font-heading text-label font-medium">
            {t(($) => $.eventDetail.correction)}
          </h3>
          <dl className="divide-y">
            <MetaRow label={t(($) => $.eventDetail.correctionReason)}>
              {correction.reason ? (
                <span>{correction.reason}</span>
              ) : (
                <span className="italic text-muted-foreground">
                  {t(($) => $.eventDetail.correctionReasonMissing)}
                </span>
              )}
            </MetaRow>
            <MetaRow label={t(($) => $.eventDetail.correctsEvent)}>
              <span className="font-mono text-caption break-all">
                {correction.correctsEventId || "—"}
              </span>
            </MetaRow>
          </dl>
        </section>
      ) : null}

      <dl className="divide-y">
        <MetaRow label={t(($) => $.eventDetail.eventId)}>
          <span className="font-mono text-caption break-all">{event.event_id || "—"}</span>
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.entity)}>
          <span className="inline-flex flex-wrap items-center gap-2">
            <Badge variant="outline">{labels.entity(stream.entityType)}</Badge>
            <span className="font-mono text-caption break-all">{stream.entityId || "—"}</span>
          </span>
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.source)}>
          <SourceBadge source={event.source} />
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.actor)}>
          <span className="inline-flex flex-wrap items-center gap-2">
            <ActorIcon type={actorType} />
            <ActorTypeBadge type={actorType} />
            <span className="font-mono text-caption">{event.actor?.id ?? "—"}</span>
          </span>
        </MetaRow>
        {event.actor?.task_id ? (
          <MetaRow label={t(($) => $.eventDetail.taskId)}>
            <span className="font-mono text-caption break-all">{event.actor.task_id}</span>
          </MetaRow>
        ) : null}
        <MetaRow label={t(($) => $.eventDetail.time)}>
          <time dateTime={event.occurred_at}>{formatTimestamp(event.occurred_at)}</time>
          <span className="ml-2 font-mono text-caption text-muted-foreground">
            {event.occurred_at}
          </span>
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.stream)}>
          <span className="font-mono text-caption break-all">{event.stream_id || "—"}</span>
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.sequence)}>
          <span className="tabular-nums">#{event.seq}</span>
          <span className="ml-2 text-caption text-muted-foreground">
            {t(($) => $.eventDetail.sequencePerSource, { source: labels.source(event.source) })}
          </span>
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.schemaVersion)}>
          <span className="font-mono text-caption">{event.schema_version || "—"}</span>
        </MetaRow>
        <MetaRow label={t(($) => $.eventDetail.traceId)}>
          <span className="font-mono text-caption break-all">{event.trace_id || "—"}</span>
        </MetaRow>
      </dl>

      <section className="flex flex-col gap-2">
        <h3 className="font-heading text-label font-medium">
          {t(($) => $.eventDetail.beforeAfter)}
        </h3>
        {changes.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.eventDetail.noChanges)}
          </p>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(($) => $.eventDetail.field)}</TableHead>
                <TableHead>{t(($) => $.eventDetail.before)}</TableHead>
                <TableHead>{t(($) => $.eventDetail.after)}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {changes.map((row) => (
                <TableRow key={row.field}>
                  <TableCell className="align-top text-caption font-medium">
                    {labels.field(row.field)}
                  </TableCell>
                  <TableCell className="align-top text-caption break-all">
                    {row.before || "—"}
                  </TableCell>
                  <TableCell className="align-top text-caption break-all">
                    {row.after || "—"}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="flex items-center gap-1.5 font-heading text-label font-medium">
          <Link2 className="size-3.5" aria-hidden="true" />
          {t(($) => $.eventDetail.refs)}
        </h3>
        {refs.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.eventDetail.refsEmpty)}
          </p>
        ) : (
          <dl className="grid gap-1.5 sm:grid-cols-2">
            {refs.map((row) => (
              <div key={row.key} className="rounded-md border px-2.5 py-1.5">
                <dt className="text-caption text-muted-foreground">{row.key}</dt>
                <dd className="font-mono text-caption break-all">
                  {row.values.length > 0 ? row.values.join(", ") : "—"}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="font-heading text-label font-medium">
          {t(($) => $.eventDetail.evidence)}
        </h3>
        {evidence.length === 0 ? (
          <p className="text-caption text-muted-foreground">
            {t(($) => $.eventDetail.evidenceEmpty)}
          </p>
        ) : (
          <ul className="flex flex-col gap-1.5">
            {evidence.map((item, index) => (
              <li key={`${item.kind}-${index}`} className="rounded-md border px-2.5 py-1.5">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="info">{labels.evidenceKind(item.kind)}</Badge>
                  {item.type ? <Badge variant="outline">{item.type}</Badge> : null}
                  {item.ref ? (
                    <span className="font-mono text-caption break-all">{item.ref}</span>
                  ) : null}
                </div>
                {item.note ? <p className="mt-1 text-caption">{item.note}</p> : null}
                {item.criteria ? (
                  <p className="mt-1 text-caption">
                    {t(($) => $.evidence.criteria)}: {item.criteria}
                  </p>
                ) : null}
                {item.assignee ? (
                  <p className="mt-1 font-mono text-caption text-muted-foreground">
                    {t(($) => $.evidence.assignee)}: {item.assignee}
                  </p>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </section>

      <details className="rounded-md border px-3 py-2">
        <summary className="cursor-pointer text-caption font-medium">
          {t(($) => $.eventDetail.rawPayload)}
        </summary>
        <div className="mt-2">
          <JsonBlock value={event.payload} />
        </div>
      </details>
    </div>
  );
}
