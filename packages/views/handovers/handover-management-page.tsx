"use client";

import { useMemo, useState } from "react";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, ArrowLeftRight, RefreshCw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import {
  HANDOVER_STATUSES,
  allowedActionsForHandover,
  handoverKeys,
  listHandovers,
  matchesHandoverSearch,
  sortHandoverRows,
  type Handover,
  type HandoverAction,
  type HandoverScope,
  type HandoverSortOrder,
} from "@multica/core/collab/t10";
import { AppLink, rowLinkInteractiveProps } from "../navigation";
import {
  CollectionNoMatches,
  CollectionPageHeader,
  CollectionPageState,
  CollectionResetButton,
  CollectionSearch,
} from "../layout/collection-page";
import { useT } from "../i18n";
import { useHandoverActorId, useHandoverScope } from "./hooks";
import {
  isForbiddenError,
  useHandoverErrorText,
} from "./errors";
import { formatHandoverTime, shortHandoverId } from "./format";
import { HandoverStatusBadge } from "./components/status-badge";
import { ReceiverList } from "./components/receiver-list";
import { HandoverActionDialog } from "./components/handover-action-dialog";

const PAGE_SIZE = 50;

type HandoverTab = "pending" | "initiated";
type StatusFilter = "all" | (typeof HANDOVER_STATUSES)[number];

const STATUS_FILTER_OPTIONS: readonly StatusFilter[] = [
  "all",
  ...HANDOVER_STATUSES,
];

function useHandoverListInfinite(
  scope: HandoverScope | null,
  enabled: boolean,
  view: HandoverTab,
) {
  return useInfiniteQuery({
    queryKey: scope
      ? [...handoverKeys.listPrefix(scope), "infinite", view, PAGE_SIZE]
      : ["collab", "handovers", "__none__", "infinite", view, PAGE_SIZE],
    enabled: Boolean(scope && enabled),
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) =>
      listHandovers(scope ?? { workspaceId: "__none__" }, {
        view,
        limit: PAGE_SIZE,
        cursor: pageParam || undefined,
        signal,
      }),
    getNextPageParam: (lastPage) =>
      lastPage.next_cursor ? lastPage.next_cursor : undefined,
  });
}

function flattenPages(
  pages: readonly { items: Handover[] }[] | undefined,
): Handover[] {
  const seen = new Set<string>();
  const combined: Handover[] = [];
  for (const page of pages ?? []) {
    for (const item of page.items) {
      if (seen.has(item.id)) continue;
      seen.add(item.id);
      combined.push(item);
    }
  }
  return combined;
}

function HandoverRow({
  handover,
  actorId,
  onAction,
}: {
  handover: Handover;
  actorId: string | null;
  onAction: (handover: Handover, action: HandoverAction) => void;
}) {
  const { t } = useT("handovers");
  const p = useWorkspacePaths();
  const { getActorName } = useActorName();
  const actions = allowedActionsForHandover(handover, actorId ?? "");
  const waiting = handover.remaining_receivers.length;

  return (
    <li
      data-slot="handover-row"
      data-handover-id={handover.id}
      data-status={handover.status}
      className="rounded-lg border bg-card transition-colors hover:bg-muted/30"
    >
      <div className="flex flex-col gap-3 p-3 sm:flex-row sm:items-start">
        <div className="min-w-0 flex-1 space-y-1.5">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <AppLink
              href={p.handoverDetail(handover.id)}
              className="min-w-0 truncate text-body font-medium underline-offset-2 hover:underline"
              {...rowLinkInteractiveProps}
            >
              {handover.subject
                ? `${handover.subject.kind} · ${shortHandoverId(handover.subject.id)}`
                : shortHandoverId(handover.id)}
            </AppLink>
            <HandoverStatusBadge status={handover.status} size="sm" />
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-caption text-muted-foreground">
            <span data-slot="handover-transition">
              {t(($) => $.list.source_to_target, {
                source: handover.source_state,
                target: handover.to_state ?? t(($) => $.list.no_target),
              })}
            </span>
            <span data-slot="handover-initiator">
              {t(($) => $.list.initiated_by, {
                name: getActorName("member", handover.created_by),
              })}
            </span>
            <span data-slot="handover-updated">
              {t(($) => $.list.updated, {
                time: formatHandoverTime(handover.updated_at),
              })}
            </span>
            {waiting > 0 ? (
              <span data-slot="handover-waiting">
                {t(($) => $.list.receivers_waiting, { count: waiting })}
              </span>
            ) : null}
          </div>
          <ReceiverList handover={handover} compact />
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          {actions.map((action) => (
            <Button
              key={action}
              type="button"
              size="sm"
              variant={
                action === "accept"
                  ? "default"
                  : action === "reject" || action === "revoke"
                    ? "outline"
                    : "outline"
              }
              onClick={() => onAction(handover, action)}
              data-slot="handover-row-action"
              data-action={action}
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
        </div>
      </div>
    </li>
  );
}

export function HandoverManagementPage() {
  const { t } = useT("handovers");
  const queryClient = useQueryClient();
  const scope = useHandoverScope();
  const actorId = useHandoverActorId();
  const errorText = useHandoverErrorText();
  const [tab, setTab] = useState<HandoverTab>("pending");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [sortOrder, setSortOrder] = useState<HandoverSortOrder>("newest");
  const [search, setSearch] = useState("");
  const [dialog, setDialog] = useState<{
    handover: Handover;
    action: HandoverAction;
  } | null>(null);

  const pendingQuery = useHandoverListInfinite(scope, Boolean(actorId), "pending");
  const initiatedQuery = useHandoverListInfinite(scope, Boolean(actorId), "initiated");
  const listQuery = tab === "pending" ? pendingQuery : initiatedQuery;

  const pendingItems = useMemo(
    () => flattenPages(pendingQuery.data?.pages),
    [pendingQuery.data],
  );
  const initiatedItems = useMemo(
    () => flattenPages(initiatedQuery.data?.pages),
    [initiatedQuery.data],
  );
  const source = tab === "pending" ? pendingItems : initiatedItems;

  const filtered = useMemo(() => {
    const byStatus =
      statusFilter === "all"
        ? source
        : source.filter((item) => item.status === statusFilter);
    const bySearch = byStatus.filter((item) =>
      matchesHandoverSearch(item, search),
    );
    return sortHandoverRows(bySearch, sortOrder);
  }, [source, statusFilter, search, sortOrder]);

  const refresh = () => {
    if (scope) {
      void queryClient.invalidateQueries({ queryKey: handoverKeys.all(scope) });
    }
  };

  const title = t(($) => $.title);
  const hasFilters = statusFilter !== "all";
  const hasSearch = search.trim().length > 0;

  return (
    <div className="flex h-full min-h-0 flex-col">
      <CollectionPageHeader
        icon={ArrowLeftRight}
        title={title}
        tools={
          <>
            <select
              aria-label={t(($) => $.filters.status)}
              data-slot="handover-status-filter"
              className="h-7 rounded-button-sm border border-input bg-transparent px-2 text-label outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring"
              value={statusFilter}
              onChange={(event) =>
                setStatusFilter(event.target.value as StatusFilter)
              }
            >
              {STATUS_FILTER_OPTIONS.map((status) => (
                <option key={status} value={status}>
                  {status === "all"
                    ? t(($) => $.filters.all_statuses)
                    : status === "pending"
                      ? t(($) => $.status.pending)
                      : status === "partially_accepted"
                        ? t(($) => $.status.partially_accepted)
                        : status === "accepted"
                          ? t(($) => $.status.accepted)
                          : status === "rejected"
                            ? t(($) => $.status.rejected)
                            : t(($) => $.status.revoked)}
                </option>
              ))}
            </select>
            <select
              aria-label={t(($) => $.filters.sort)}
              data-slot="handover-sort"
              className="h-7 rounded-button-sm border border-input bg-transparent px-2 text-label outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring"
              value={sortOrder}
              onChange={(event) =>
                setSortOrder(event.target.value as HandoverSortOrder)
              }
            >
              <option value="newest">{t(($) => $.filters.newest)}</option>
              <option value="oldest">{t(($) => $.filters.oldest)}</option>
            </select>
            <CollectionSearch
              value={search}
              onChange={setSearch}
              label={t(($) => $.search.label)}
            />
            {hasFilters || hasSearch ? (
              <CollectionResetButton
                onClick={() => {
                  setStatusFilter("all");
                  setSearch("");
                }}
              />
            ) : null}
          </>
        }
        actions={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 px-2"
            onClick={refresh}
            aria-label={t(($) => $.list.refresh)}
          >
            <RefreshCw />
          </Button>
        }
      />

      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-[var(--page-padding-x,var(--space-md,1rem))] pb-8">
        <div className="flex flex-wrap items-center justify-between gap-2 py-3">
          <Tabs
            value={tab}
            onValueChange={(value) => setTab(value as HandoverTab)}
          >
            <TabsList aria-label={t(($) => $.tabs.label)}>
              <TabsTrigger value="pending" data-slot="handover-tab-pending">
                {t(($) => $.tabs.pending_for_me)}
                <span className="tabular-nums text-muted-foreground">
                  {pendingItems.length}
                </span>
              </TabsTrigger>
              <TabsTrigger value="initiated" data-slot="handover-tab-initiated">
                {t(($) => $.tabs.initiated)}
                <span className="tabular-nums text-muted-foreground">
                  {initiatedItems.length}
                </span>
              </TabsTrigger>
            </TabsList>
          </Tabs>
          {!listQuery.isLoading && !listQuery.isError ? (
            <span className="text-caption text-muted-foreground" data-slot="handover-result-count">
              {t(($) => $.list.count, { count: filtered.length })}
            </span>
          ) : null}
        </div>

        {listQuery.isLoading ? (
          <div className="space-y-2" aria-label={t(($) => $.list.loading)} role="status">
            <Skeleton className="h-24 w-full" />
            <Skeleton className="h-24 w-full" />
            <Skeleton className="h-24 w-full" />
          </div>
        ) : listQuery.isError ? (
          isForbiddenError(listQuery.error) ? (
            <CollectionPageState
              icon={AlertCircle}
              tone="destructive"
              title={t(($) => $.list.forbidden_title)}
              description={t(($) => $.list.forbidden_description)}
            />
          ) : (
            <CollectionPageState
              icon={AlertCircle}
              tone="destructive"
              role="alert"
              title={t(($) => $.list.error_title)}
              description={errorText(listQuery.error)}
              actions={
                <Button
                  type="button"
                  size="sm"
                  onClick={() => void listQuery.refetch()}
                >
                  {t(($) => $.list.retry)}
                </Button>
              }
            />
          )
        ) : source.length === 0 && !listQuery.hasNextPage ? (
          <CollectionPageState
            icon={ArrowLeftRight}
            title={
              tab === "pending"
                ? t(($) => $.list.empty_pending_title)
                : t(($) => $.list.empty_initiated_title)
            }
            description={
              tab === "pending"
                ? t(($) => $.list.empty_pending_description)
                : t(($) => $.list.empty_initiated_description)
            }
          />
        ) : filtered.length === 0 ? (
          <CollectionNoMatches
            title={t(($) => $.list.no_matches_title)}
            description={t(($) => $.list.no_matches_description)}
            hasFilters={hasFilters}
            hasSearch={hasSearch}
            onReset={() => {
              setStatusFilter("all");
              setSearch("");
            }}
          />
        ) : (
          <ul className="space-y-2" data-slot="handover-list">
            {filtered.map((handover) => (
              <HandoverRow
                key={handover.id}
                handover={handover}
                actorId={actorId}
                onAction={(target, action) =>
                  setDialog({ handover: target, action })
                }
              />
            ))}
          </ul>
        )}

        {!listQuery.isLoading && !listQuery.isError && listQuery.hasNextPage ? (
          <div className="mt-4 flex justify-center">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void listQuery.fetchNextPage()}
              disabled={listQuery.isFetchingNextPage}
            >
              {listQuery.isFetchingNextPage
                ? t(($) => $.list.loading_more)
                : t(($) => $.list.load_more)}
            </Button>
          </div>
        ) : null}
      </div>

      {scope && dialog ? (
        <HandoverActionDialog
          scope={scope}
          handover={dialog.handover}
          action={dialog.action}
          onOpenChange={(open) => {
            if (!open) setDialog(null);
          }}
          onRefresh={refresh}
        />
      ) : null}
    </div>
  );
}
