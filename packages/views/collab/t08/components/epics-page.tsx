"use client";

import { useEffect, useMemo, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { BookOpenText, Plus, Search } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Badge } from "@multica/ui/components/ui/badge";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@multica/ui/components/ui/input-group";
import { useCurrentMember } from "@multica/core/permissions";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import { baselineListOptions, canCollabAction, epicListOptions } from "@multica/core/collab/t08";
import { PageHeader, PAGE_GUTTER, PAGE_RAIL } from "../../../layout/page-header";
import { AppLink } from "../../../navigation";
import { useT } from "../../../i18n";
import {
  useCollabClient,
  useCollabScope,
  useCollabWriteScopeState,
} from "../api-context";
import { useCollabErrorMessage } from "../errors";
import {
  CollabErrorState,
  CollabNotice,
  EpicProgress,
  EpicSummaryLine,
  effectiveEpicState,
  memberName,
  useEpicStateBadgeVariant,
  useEpicStateLabel,
} from "./collab-ui";
import { CreateEpicDialog } from "./create-epic-dialog";

export function EpicsPage() {
  const { t } = useT("collab_t08");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const client = useCollabClient();
  const scope = useCollabScope();
  const writeScopeState = useCollabWriteScopeState();
  const errorMessage = useCollabErrorMessage();
  const { userId, role } = useCurrentMember(wsId);

  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [createOpen, setCreateOpen] = useState(false);

  useEffect(() => {
    const q = search.trim();
    if (!q) {
      setDebouncedSearch("");
      return;
    }
    const timer = window.setTimeout(() => setDebouncedSearch(q), 250);
    return () => window.clearTimeout(timer);
  }, [search]);

  const epicsQuery = useQuery({
    ...epicListOptions(client, scope, debouncedSearch),
    placeholderData: keepPreviousData,
  });
  const baselinesQuery = useQuery(baselineListOptions(client, scope));
  const membersQuery = useQuery(memberListOptions(wsId));

  const createDecision = canCollabAction(undefined, "epic.create", { userId, role });
  const canCreate = createDecision.allowed && writeScopeState.ready;
  const createBlockReason = !createDecision.allowed
    ? t(($) => $.page.create_denied)
    : !writeScopeState.ready
      ? t(($) => $.scope.write_unavailable)
      : null;
  const members = membersQuery.data;
  const stateLabel = useEpicStateLabel();
  const stateVariant = useEpicStateBadgeVariant();

  const epics = epicsQuery.data?.items ?? [];
  const baselineNoById = useMemo(() => {
    const map = new Map<string, string>();
    for (const baseline of baselinesQuery.data?.items ?? []) {
      if (baseline.no) map.set(baseline.id, baseline.no);
    }
    return map;
  }, [baselinesQuery.data]);
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return epics;
    return epics.filter((e) =>
      [e.code, e.title, e.requirementTitle, e.requirementId, e.baselineId]
        .filter(Boolean)
        .some((v) => String(v).toLowerCase().includes(q)),
    );
  }, [epics, search]);

  const createButton = (
    <Button
      type="button"
      size="sm"
      disabled={!canCreate}
      onClick={() => {
        if (canCreate) setCreateOpen(true);
      }}
    >
      <Plus className="size-3.5" />
      {t(($) => $.page.new_epic)}
    </Button>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PageHeader>
        <h1 className="flex min-w-0 flex-1 items-center gap-2 text-body font-medium">
          <span className="truncate">{t(($) => $.page.title)}</span>
        </h1>
        <div className="flex shrink-0 items-center gap-2">
          {canCreate ? (
            createButton
          ) : (
            <Tooltip>
              <TooltipTrigger render={<span className="inline-flex" />}>
                {createButton}
              </TooltipTrigger>
              <TooltipContent>{createBlockReason}</TooltipContent>
            </Tooltip>
          )}
        </div>
      </PageHeader>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className={PAGE_GUTTER}>
          <div className={PAGE_RAIL}>
            {!writeScopeState.ready ? (
              <div className="pt-4">
                <CollabNotice message={t(($) => $.scope.write_unavailable)} />
              </div>
            ) : null}
            <div className="flex flex-wrap items-center gap-2 py-4">
              <InputGroup className="w-full max-w-sm">
                <InputGroupAddon>
                  <Search className="size-4 text-muted-foreground" />
                </InputGroupAddon>
                <InputGroupInput
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder={t(($) => $.page.search_placeholder)}
                  aria-label={t(($) => $.page.search_placeholder)}
                />
              </InputGroup>
            </div>

            {epicsQuery.isLoading ? (
              <div className="flex flex-col gap-2">
                {[0, 1, 2].map((i) => (
                  <Skeleton key={i} className="h-20 w-full rounded-lg" />
                ))}
              </div>
            ) : epicsQuery.isError ? (
              <CollabErrorState
                title={t(($) => $.page.load_error_title)}
                description={
                  errorMessage(epicsQuery.error) ||
                  t(($) => $.page.load_error_desc)
                }
                onRetry={() => void epicsQuery.refetch()}
                retryLabel={t(($) => $.page.retry)}
              />
            ) : epics.length === 0 ? (
              <Empty>
                <EmptyHeader>
                  <EmptyMedia>
                    <BookOpenText className="size-6 text-muted-foreground" />
                  </EmptyMedia>
                  <EmptyTitle>{t(($) => $.page.empty_title)}</EmptyTitle>
                  <EmptyDescription>{t(($) => $.page.empty_desc)}</EmptyDescription>
                </EmptyHeader>
                {canCreate ? (
                  <EmptyContent>
                    <Button type="button" size="sm" onClick={() => setCreateOpen(true)}>
                      <Plus className="size-3.5" />
                      {t(($) => $.page.new_epic)}
                    </Button>
                  </EmptyContent>
                ) : null}
              </Empty>
            ) : filtered.length === 0 ? (
              <Empty>
                <EmptyHeader>
                  <EmptyTitle>{t(($) => $.page.no_matches_title)}</EmptyTitle>
                  <EmptyDescription>{t(($) => $.page.no_matches_desc)}</EmptyDescription>
                </EmptyHeader>
              </Empty>
            ) : (
              <ul className="flex flex-col gap-2" aria-label={t(($) => $.page.title)}>
                {filtered.map((epic) => {
                  const owner = memberName(members, epic.ownerId);
                  return (
                    <li key={epic.id}>
                      <AppLink
                        href={p.collabEpicDetail(epic.id)}
                        className="block rounded-lg border border-border bg-card p-3 transition-colors hover:bg-muted/50"
                      >
                        <div className="flex flex-wrap items-start gap-2">
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              {epic.code ? (
                                <span className="text-caption font-medium text-muted-foreground tabular-nums">
                                  {epic.code}
                                </span>
                              ) : null}
                              <span className="truncate text-body font-medium text-foreground">
                                {epic.title}
                              </span>
                              <Badge variant={stateVariant(effectiveEpicState(epic))} size="sm">
                                {stateLabel(effectiveEpicState(epic))}
                              </Badge>
                            </div>
                            <EpicSummaryLine
                              epic={epic}
                              baselineNo={
                                epic.baselineId
                                  ? baselineNoById.get(epic.baselineId) ?? null
                                  : null
                              }
                              baselineLoading={baselinesQuery.isLoading}
                            />
                          </div>
                          <div className="flex shrink-0 flex-col items-end gap-1.5">
                            <EpicProgress value={epic.progress} />
                            <div className="flex items-center gap-2 text-caption text-muted-foreground">
                              {owner ? (
                                <span>
                                  {t(($) => $.epic.owner)}: {owner}
                                </span>
                              ) : null}
                              {epic.followers.length > 0 ? (
                                <span>
                                  {t(($) => $.epic.followers)}: {epic.followers.length}
                                </span>
                              ) : null}
                            </div>
                          </div>
                        </div>
                      </AppLink>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        </div>
      </div>

      <CreateEpicDialog open={createOpen} onOpenChange={setCreateOpen} />
    </div>
  );
}
