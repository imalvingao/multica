"use client";

import * as React from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  Download,
  FilterX,
  RefreshCw,
  TriangleAlert,
} from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  COLLAB_ENTITY_TYPES,
  COLLAB_EVENT_SOURCES,
  COLLAB_EVENT_TYPES,
  EMPTY_HISTORY_FILTERS,
  activeHistoryFilterCount,
  eventKey,
  filterCollabEvents,
  hasActiveHistoryFilters,
  historyExportBlocker,
  historyServerFilters,
  sortEventsDescending,
  uniqueEventTypes,
  type CollabEvent,
  type CollabHistoryFilters,
} from "@multica/core/collab/t06";
import { collabApi, type CollabExportResult } from "@multica/core/collab/t06/api";
import {
  collabEventsInfiniteOptions,
  collabEventsQueryFromServerFilters,
  type CollabScope,
} from "@multica/core/collab/t06/queries";
import type { PickerFilters, PickerKind } from "@multica/core/collab/pickers";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useT } from "../../i18n";
import { useOptionalNavigation } from "../../navigation";
import { EmptyBlock, PageHeader } from "../../tenant/shared";
import { EntityPicker, pickedId, pickerScopeFromIds } from "../pickers";
import { EventDetailPanel, EventTimelineList } from "./event-timeline";
import {
  CollabErrorNotice,
  CollabLoading,
  ReadOnlyNotice,
  collabErrorDetails,
  exportDateStamp,
  saveBlob,
  useCollabLabels,
} from "./shared";

const PAGE_SIZE = 50;
const ALL = "all";

function resolveInitialFilters(
  searchParams: URLSearchParams | null,
  initial?: Partial<CollabHistoryFilters>,
): CollabHistoryFilters {
  let entityType = initial?.entityType ?? "";
  let entityId = initial?.entityId ?? "";
  const entityParam = searchParams?.get("entity")?.trim();
  if (entityParam && entityParam.includes(":")) {
    const idx = entityParam.indexOf(":");
    entityType = entityParam.slice(0, idx);
    entityId = entityParam.slice(idx + 1);
  }
  entityType = searchParams?.get("entity_type")?.trim() || entityType;
  entityId = searchParams?.get("entity_id")?.trim() || entityId;
  const failuresParam = searchParams?.get("failures") ?? searchParams?.get("failures_only");
  return {
    ...EMPTY_HISTORY_FILTERS,
    ...initial,
    entityType,
    entityId,
    source: searchParams?.get("source")?.trim() || initial?.source || "",
    actorType: searchParams?.get("actor_type")?.trim() || initial?.actorType || "",
    actorId: searchParams?.get("actor_id")?.trim() || initial?.actorId || "",
    eventType: searchParams?.get("event_type")?.trim() || initial?.eventType || "",
    since: searchParams?.get("since")?.trim() || initial?.since || "",
    until: searchParams?.get("until")?.trim() || initial?.until || "",
    failuresOnly:
      failuresParam === "1" || failuresParam === "true" ? true : (initial?.failuresOnly ?? false),
  };
}

function FilterSelect({
  id,
  label,
  value,
  onChange,
  options,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  options: Array<{ value: string; label: string }>;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Select
        items={options}
        value={value || ALL}
        onValueChange={(next) => onChange(String(next ?? ALL))}
      >
        <SelectTrigger id={id} aria-label={label} className="w-full">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {options.map((option) => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

function entityPickerConfig(entityType: string): { kind: PickerKind; filters?: PickerFilters } {
  switch (entityType) {
    case "requirement":
    case "epic":
    case "story":
    case "iteration":
    case "release":
    case "baseline":
    case "issue":
      return { kind: entityType };
    default:
      return {
        kind: "event_entity",
        filters: entityType ? { eventEntityType: entityType } : undefined,
      };
  }
}

function actorPickerConfig(actorType: string): { kind: PickerKind; filters?: PickerFilters } {
  if (actorType === "user") return { kind: "user" };
  if (actorType === "agent") return { kind: "agent" };
  return {
    kind: "event_actor",
    filters: actorType ? { eventActorType: actorType } : undefined,
  };
}

export interface CollabHistoryViewProps {
  workspaceId: string;
  projectId?: string;
  initialEventId?: string;
  initialFilters?: Partial<CollabHistoryFilters>;
}

export function CollabHistoryView({
  workspaceId,
  projectId,
  initialEventId,
  initialFilters,
}: CollabHistoryViewProps) {
  const { t } = useT("collab_t06");
  const labels = useCollabLabels();
  const navigation = useOptionalNavigation();
  const tenantId = useCurrentTenantId();
  const [filters, setFilters] = React.useState<CollabHistoryFilters>(() =>
    resolveInitialFilters(navigation?.searchParams ?? null, initialFilters),
  );
  const eventParam =
    initialEventId?.trim() ||
    navigation?.searchParams.get("event")?.trim() ||
    null;
  const [selectedKey, setSelectedKey] = React.useState<string | null>(eventParam);
  React.useEffect(() => {
    if (eventParam) setSelectedKey(eventParam);
  }, [eventParam]);
  const [exporting, setExporting] = React.useState(false);
  const [exportError, setExportError] = React.useState<unknown>(null);
  const [exportResult, setExportResult] = React.useState<CollabExportResult | null>(null);

  const scope = React.useMemo<CollabScope>(
    () => ({ wsId: workspaceId, tenantId, projectId }),
    [workspaceId, tenantId, projectId],
  );
  const pickerScope = React.useMemo(
    () => pickerScopeFromIds(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const entityConfig = entityPickerConfig(filters.entityType);
  const actorConfig = actorPickerConfig(filters.actorType);

  const serverInput = React.useMemo(
    () => ({ ...historyServerFilters(filters), limit: PAGE_SIZE }),
    [filters],
  );
  const exportBlocker = React.useMemo(() => historyExportBlocker(filters), [filters]);

  const query = useInfiniteQuery(collabEventsInfiniteOptions(scope, serverInput));

  const loadedEvents = React.useMemo<CollabEvent[]>(() => {
    const seen = new Set<string>();
    const list: CollabEvent[] = [];
    for (const page of query.data?.pages ?? []) {
      for (const event of page.items) {
        const key = eventKey(event);
        if (seen.has(key)) continue;
        seen.add(key);
        list.push(event);
      }
    }
    return sortEventsDescending(list);
  }, [query.data]);

  const filteredEvents = React.useMemo(
    () => filterCollabEvents(loadedEvents, filters),
    [loadedEvents, filters],
  );

  const failureEvents = React.useMemo(
    () => filterCollabEvents(loadedEvents, { ...filters, failuresOnly: true }),
    [loadedEvents, filters],
  );

  React.useEffect(() => {
    // Keep a deep-linked event selected until its page has loaded; while the
    // first page is in flight `filteredEvents` is empty and must not clear it.
    if (query.isLoading) return;
    if (filteredEvents.length === 0) {
      if (selectedKey !== null) setSelectedKey(null);
      return;
    }
    if (!selectedKey || !filteredEvents.some((event) => eventKey(event) === selectedKey)) {
      const first = filteredEvents[0];
      setSelectedKey(first ? eventKey(first) : null);
    }
  }, [filteredEvents, selectedKey, query.isLoading]);

  const selectedEvent =
    filteredEvents.find((event) => eventKey(event) === selectedKey) ?? filteredEvents[0] ?? null;

  const eventTypeOptions = React.useMemo(() => {
    const types = new Set<string>([
      ...COLLAB_EVENT_TYPES,
      ...uniqueEventTypes(loadedEvents, filters.eventType),
      ...(filters.eventType ? [filters.eventType] : []),
    ]);
    return [
      { value: ALL, label: t(($) => $.filters.all) },
      ...[...types].sort().map((type) => ({ value: type, label: labels.eventType(type) })),
    ];
  }, [loadedEvents, filters.eventType, labels, t]);

  const entityTypeOptions = React.useMemo(
    () => [
      { value: ALL, label: t(($) => $.filters.all) },
      ...COLLAB_ENTITY_TYPES.map((type) => ({ value: type, label: labels.entity(type) })),
    ],
    [labels, t],
  );

  const sourceOptions = React.useMemo(
    () => [
      { value: ALL, label: t(($) => $.filters.all) },
      ...COLLAB_EVENT_SOURCES.map((source) => ({ value: source, label: labels.source(source) })),
    ],
    [labels, t],
  );

  const actorTypeOptions = React.useMemo(
    () => [
      { value: ALL, label: t(($) => $.filters.all) },
      { value: "user", label: labels.actorType("user") },
      { value: "agent", label: labels.actorType("agent") },
      { value: "system", label: labels.actorType("system") },
    ],
    [labels, t],
  );

  function updateFilter<K extends keyof CollabHistoryFilters>(key: K, value: CollabHistoryFilters[K]) {
    setFilters((current) => ({ ...current, [key]: value }));
  }

  function clearFilters() {
    setFilters({ ...EMPTY_HISTORY_FILTERS });
  }

  async function handleExport() {
    if (exportBlocker) return;
    setExporting(true);
    setExportError(null);
    setExportResult(null);
    try {
      const result = await collabApi.exportEventsCsv(
        collabEventsQueryFromServerFilters(scope, serverInput),
      );
      saveBlob(result.blob, `collab-events-${exportDateStamp()}.csv`);
      setExportResult(result);
    } catch (error) {
      setExportError(error);
    } finally {
      setExporting(false);
    }
  }

  const isInitialLoading = query.isLoading;
  const initialError = query.isError && !query.data ? query.error : null;
  const loadMoreError = query.isFetchNextPageError ? query.error : null;
  const activeFilters = hasActiveHistoryFilters(filters);
  const activeCount = activeHistoryFilterCount(filters);
  const exportDetails = exportError ? collabErrorDetails(exportError) : null;
  const exportDenied =
    exportDetails?.status === 403 ||
    exportDetails?.code === "DENIED" ||
    exportDetails?.code === "HUMAN_REQUIRED";

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-6 py-8">
        <PageHeader
          title={t(($) => $.title.history)}
          subtitle={t(($) => $.subtitle.history)}
          actions={
            <div className="flex items-center gap-2">
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void query.refetch()}
                disabled={query.isFetching}
              >
                <RefreshCw className={query.isFetching ? "size-4 animate-spin motion-reduce:animate-none" : "size-4"} />
                {t(($) => $.common.refresh)}
              </Button>
              <Button
                type="button"
                size="sm"
                onClick={() => void handleExport()}
                disabled={exporting || exportBlocker !== null}
              >
                <Download className="size-4" />
                {exporting ? t(($) => $.history.exporting) : t(($) => $.history.export)}
              </Button>
            </div>
          }
        />

        <ReadOnlyNotice
          title={t(($) => $.history.readOnly)}
          description={t(($) => $.history.immutableNote)}
        />

        <section className="flex flex-col gap-3 rounded-lg border p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="font-heading text-label font-medium">
              {t(($) => $.filters.title)}
              {activeCount > 0 ? (
                <Badge className="ml-2" variant="category">
                  {activeCount}
                </Badge>
              ) : null}
            </h2>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={clearFilters}
              disabled={!activeFilters}
            >
              <FilterX className="size-4" />
              {t(($) => $.filters.clear)}
            </Button>
          </div>

          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <FilterSelect
              id="collab-history-entity-type"
              label={t(($) => $.filters.entityType)}
              value={filters.entityType || ALL}
              onChange={(value) => {
                const next = value === ALL ? "" : value;
                setFilters((current) => ({
                  ...current,
                  entityType: next,
                  entityId: next === current.entityType ? current.entityId : "",
                }));
              }}
              options={entityTypeOptions}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-history-entity-id">{t(($) => $.filters.entityId)}</Label>
              <EntityPicker
                key={entityConfig.kind}
                id="collab-history-entity-id"
                idPrefix="collab-history-entity"
                kind={entityConfig.kind}
                filters={entityConfig.filters}
                scope={pickerScope}
                workspaceId={workspaceId}
                value={filters.entityId ? { kind: entityConfig.kind, id: filters.entityId } : null}
                onChange={(next) => updateFilter("entityId", pickedId(next))}
                aria-label={t(($) => $.filters.entityId)}
                placeholder={t(($) => $.filters.entityIdPlaceholder)}
              />
            </div>
            <FilterSelect
              id="collab-history-source"
              label={t(($) => $.filters.source)}
              value={filters.source || ALL}
              onChange={(value) => updateFilter("source", value === ALL ? "" : value)}
              options={sourceOptions}
            />
            <FilterSelect
              id="collab-history-actor-type"
              label={t(($) => $.filters.actorType)}
              value={filters.actorType || ALL}
              onChange={(value) => {
                const next = value === ALL ? "" : value;
                setFilters((current) => ({
                  ...current,
                  actorType: next,
                  actorId: next === current.actorType ? current.actorId : "",
                }));
              }}
              options={actorTypeOptions}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-history-actor-id">{t(($) => $.filters.actorId)}</Label>
              <EntityPicker
                key={actorConfig.kind}
                id="collab-history-actor-id"
                idPrefix="collab-history-actor"
                kind={actorConfig.kind}
                filters={actorConfig.filters}
                scope={pickerScope}
                workspaceId={workspaceId}
                value={filters.actorId ? { kind: actorConfig.kind, id: filters.actorId } : null}
                onChange={(next) => updateFilter("actorId", pickedId(next))}
                aria-label={t(($) => $.filters.actorId)}
                placeholder={t(($) => $.filters.actorIdPlaceholder)}
              />
            </div>
            <FilterSelect
              id="collab-history-event-type"
              label={t(($) => $.filters.eventType)}
              value={filters.eventType || ALL}
              onChange={(value) => updateFilter("eventType", value === ALL ? "" : value)}
              options={eventTypeOptions}
            />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-history-since">{t(($) => $.filters.since)}</Label>
              <Input
                id="collab-history-since"
                type="date"
                value={filters.since}
                onChange={(event) => updateFilter("since", event.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-history-until">{t(($) => $.filters.until)}</Label>
              <Input
                id="collab-history-until"
                type="date"
                value={filters.until}
                onChange={(event) => updateFilter("until", event.target.value)}
              />
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              variant={filters.failuresOnly ? "brand" : "outline"}
              size="sm"
              aria-pressed={filters.failuresOnly}
              onClick={() => updateFilter("failuresOnly", !filters.failuresOnly)}
            >
              <TriangleAlert className="size-4" />
              {t(($) => $.filters.failuresOnly)}
            </Button>
          </div>
        </section>

        {exportError ? (
          <Alert variant="destructive" role="alert">
            <AlertCircle />
            <AlertTitle>{t(($) => $.common.error)}</AlertTitle>
            <AlertDescription>
              <span>
                {exportDenied
                  ? t(($) => $.history.exportDenied)
                  : t(($) => $.history.exportFailed)}
              </span>
              {exportDetails?.traceId ? (
                <span className="ml-2 text-caption text-muted-foreground">
                  {t(($) => $.traceErrors.traceId)}: {exportDetails.traceId}
                </span>
              ) : null}
            </AlertDescription>
          </Alert>
        ) : null}

        {exportBlocker ? (
          <Alert data-testid="collab-export-blocked">
            <AlertCircle />
            <AlertTitle>{t(($) => $.history.exportBlockedTitle)}</AlertTitle>
            <AlertDescription>
              {exportBlocker === "incomplete_entity"
                ? t(($) => $.history.exportBlockedEntity)
                : exportBlocker === "invalid_actor_id"
                  ? t(($) => $.history.exportBlockedActor)
                  : t(($) => $.history.exportBlockedEmptyIntersection)}
            </AlertDescription>
          </Alert>
        ) : null}

        {exportResult?.truncated ? (
          <Alert data-testid="collab-export-truncated">
            <TriangleAlert />
            <AlertTitle>{t(($) => $.history.exportTruncatedTitle)}</AlertTitle>
            <AlertDescription>
              <span>{t(($) => $.history.exportTruncated)}</span>
              {exportResult.traceId ? (
                <span className="ml-2 text-caption text-muted-foreground">
                  {t(($) => $.traceErrors.traceId)}: {exportResult.traceId}
                </span>
              ) : null}
            </AlertDescription>
          </Alert>
        ) : null}

        {failureEvents.length > 0 ? (
          <Alert data-testid="collab-failure-banner">
            <TriangleAlert />
            <AlertTitle>
              {t(($) => $.history.failureBanner, { count: failureEvents.length })}
            </AlertTitle>
            <AlertDescription>
              <Button
                type="button"
                variant={filters.failuresOnly ? "outline" : "brand"}
                size="sm"
                onClick={() => updateFilter("failuresOnly", !filters.failuresOnly)}
              >
                {filters.failuresOnly
                  ? t(($) => $.history.failureBannerClear)
                  : t(($) => $.history.failureBannerAction)}
              </Button>
            </AlertDescription>
          </Alert>
        ) : null}

        {isInitialLoading ? (
          <CollabLoading label={t(($) => $.history.loading)} />
        ) : initialError ? (
          <CollabErrorNotice
            error={initialError}
            onRetry={() => void query.refetch()}
            onReload={() => void query.refetch()}
          />
        ) : (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2 text-caption text-muted-foreground">
              <span data-testid="collab-history-count">
                {t(($) => $.history.loadedCount, {
                  shown: filteredEvents.length,
                  total: loadedEvents.length,
                })}
              </span>
            </div>

            {filteredEvents.length === 0 ? (
              <EmptyBlock
                title={
                  activeFilters
                    ? t(($) => $.history.emptyFilteredTitle)
                    : t(($) => $.history.emptyTitle)
                }
                description={
                  activeFilters
                    ? t(($) => $.history.emptyFilteredDescription)
                    : t(($) => $.history.emptyDescription)
                }
                action={
                  activeFilters ? (
                    <Button type="button" variant="outline" size="sm" onClick={clearFilters}>
                      <FilterX className="size-4" />
                      {t(($) => $.filters.clear)}
                    </Button>
                  ) : undefined
                }
              />
            ) : (
              <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.05fr)]">
                <EventTimelineList
                  events={filteredEvents}
                  selectedKey={selectedKey}
                  onSelect={setSelectedKey}
                />
                <div className="lg:sticky lg:top-4 lg:self-start">
                  <EventDetailPanel event={selectedEvent} />
                </div>
              </div>
            )}

            {loadMoreError ? (
              <CollabErrorNotice
                error={loadMoreError}
                onRetry={() => void query.fetchNextPage()}
              />
            ) : null}

            {query.hasNextPage ? (
              <div className="flex justify-center">
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void query.fetchNextPage()}
                  disabled={query.isFetchingNextPage}
                >
                  {query.isFetchingNextPage
                    ? t(($) => $.history.loadingMore)
                    : t(($) => $.history.loadMore)}
                </Button>
              </div>
            ) : null}
          </>
        )}
      </div>
    </div>
  );
}
