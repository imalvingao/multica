"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ChevronLeft, ChevronRight, Plus, RefreshCw } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { collabStoriesOptions } from "@multica/core/collab/queries";
import { useCreateStory } from "@multica/core/collab/mutations";
import {
  issueRouteRef,
  paths,
  useCurrentWorkspace,
  useWorkspaceSlug,
} from "@multica/core/paths";
import type { StoryListParams } from "@multica/core/collab/schema";
import { useNavigation, AppLink } from "../navigation";
import { useT } from "../i18n";
import { EmptyBlock, LoadingBlock, PageHeader } from "../tenant/shared";
import {
  CollabErrorNotice,
  OwnerLabel,
  StoryStateBadge,
  StoryTypeBadge,
  hasAction,
  useCollabContext,
} from "./shared";
import { StoryFormDialog, type StoryFormPayload } from "./story-form";

const PAGE_SIZE = 20;

type TypeFilter = "all" | "user_story" | "enabler_story";
type OwnerFilter = "all" | "user" | "agent";

export function StoryListPage() {
  const { t } = useT("collab");
  const slug = useWorkspaceSlug();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const p = React.useMemo(() => paths.workspace(slug ?? ""), [slug]);
  const baseCtx = useCollabContext();
  const ctx = React.useMemo(
    () => ({
      tenantId: baseCtx.tenantId,
      workspaceId: wsId || null,
      projectId: null,
    }),
    [baseCtx.tenantId, wsId],
  );
  const { push } = useNavigation();

  const [typeFilter, setTypeFilter] = React.useState<TypeFilter>("all");
  const [ownerFilter, setOwnerFilter] = React.useState<OwnerFilter>("all");
  const [stateDraft, setStateDraft] = React.useState("");
  const [stateFilter, setStateFilter] = React.useState("");
  const [cursor, setCursor] = React.useState<string | undefined>(undefined);
  const [cursorHistory, setCursorHistory] = React.useState<string[]>([]);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [createError, setCreateError] = React.useState<unknown>(null);

  const resetPaging = React.useCallback(() => {
    setCursor(undefined);
    setCursorHistory([]);
  }, []);

  const params = React.useMemo<StoryListParams>(() => {
    const scope: StoryListParams = wsId
      ? {
          scope_kind: "workspace",
          tenant_id: baseCtx.tenantId ?? undefined,
          workspace_id: wsId,
        }
      : {
          scope_kind: "tenant",
          tenant_id: baseCtx.tenantId ?? undefined,
        };
    return {
      ...scope,
      limit: PAGE_SIZE,
      cursor,
      type: typeFilter === "all" ? undefined : typeFilter,
      owner_kind: ownerFilter === "all" ? undefined : ownerFilter,
      state: stateFilter || undefined,
    };
  }, [wsId, baseCtx.tenantId, cursor, typeFilter, ownerFilter, stateFilter]);

  const stories = useQuery(collabStoriesOptions(ctx, params));
  const createStory = useCreateStory(ctx);

  const items = stories.data?.items ?? [];
  const allowed = stories.data?.allowed_actions ?? [];
  const canCreate = hasAction(allowed, "story.create");
  const nextCursor = stories.data?.next_cursor ?? null;
  const filtersActive = typeFilter !== "all" || ownerFilter !== "all" || stateFilter.length > 0;
  const pageNumber = cursorHistory.length + 1;

  function handleCreateSubmit(payload: StoryFormPayload) {
    setCreateError(null);
    const scope = baseCtx.tenantId
      ? wsId
        ? { kind: "workspace" as const, tenant_id: baseCtx.tenantId, workspace_id: wsId }
        : { kind: "tenant" as const, tenant_id: baseCtx.tenantId }
      : undefined;
    const input = {
      title: payload.title,
      description: payload.description,
      type: payload.type,
      epic_id: payload.epic_id,
      owner: payload.owner,
      solution_refs: payload.solution_refs,
      criteria: payload.criteria,
      custom: payload.custom,
      ...(scope ? { scope } : {}),
    };
    createStory.mutate(input, {
      onSuccess: (envelope) => {
        setCreateOpen(false);
        toast.success(t(($) => $.toast.created));
        if (envelope.story.id) push(p.collabStoryDetail(envelope.story.id));
      },
      onError: (error) => {
        setCreateError(error);
      },
    });
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.stories.title)}
        subtitle={t(($) => $.stories.subtitle)}
        actions={
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => void stories.refetch()}
              disabled={stories.isFetching}
              aria-label={t(($) => $.common.refresh)}
            >
              <RefreshCw className="size-4" />
              {t(($) => $.common.refresh)}
            </Button>
            <Button size="sm" onClick={() => setCreateOpen(true)} disabled={!canCreate || !stories.data}>
              <Plus className="size-4" />
              {t(($) => $.stories.new)}
            </Button>
          </div>
        }
      />

      <Card>
        <CardContent className="flex flex-col gap-3 p-3">
          <div className="flex flex-wrap items-end gap-2">
            <div className="flex flex-col gap-1">
              <span className="text-caption text-muted-foreground">{t(($) => $.filters.type)}</span>
              <Select
                items={[
                  { value: "all", label: t(($) => $.filters.allTypes) },
                  { value: "user_story", label: t(($) => $.storyType.user_story) },
                  { value: "enabler_story", label: t(($) => $.storyType.enabler_story) },
                ]}
                value={typeFilter}
                onValueChange={(value) => {
                  const next = String(value);
                  setTypeFilter(
                    next === "user_story" || next === "enabler_story" ? next : "all",
                  );
                  resetPaging();
                }}
              >
                <SelectTrigger className="w-44" aria-label={t(($) => $.filters.type)}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t(($) => $.filters.allTypes)}</SelectItem>
                  <SelectItem value="user_story">{t(($) => $.storyType.user_story)}</SelectItem>
                  <SelectItem value="enabler_story">{t(($) => $.storyType.enabler_story)}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1">
              <span className="text-caption text-muted-foreground">{t(($) => $.filters.owner)}</span>
              <Select
                items={[
                  { value: "all", label: t(($) => $.filters.allOwners) },
                  { value: "user", label: t(($) => $.ownerKind.user) },
                  { value: "agent", label: t(($) => $.ownerKind.agent) },
                ]}
                value={ownerFilter}
                onValueChange={(value) => {
                  const next = String(value);
                  setOwnerFilter(next === "user" || next === "agent" ? next : "all");
                  resetPaging();
                }}
              >
                <SelectTrigger className="w-40" aria-label={t(($) => $.filters.owner)}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t(($) => $.filters.allOwners)}</SelectItem>
                  <SelectItem value="user">{t(($) => $.ownerKind.user)}</SelectItem>
                  <SelectItem value="agent">{t(($) => $.ownerKind.agent)}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <form
              className="flex items-end gap-2"
              onSubmit={(event) => {
                event.preventDefault();
                setStateFilter(stateDraft.trim());
                resetPaging();
              }}
            >
              <div className="flex flex-col gap-1">
                <label
                  className="text-caption text-muted-foreground"
                  htmlFor="collab-story-state-filter"
                >
                  {t(($) => $.filters.state)}
                </label>
                <Input
                  id="collab-story-state-filter"
                  className="w-40"
                  value={stateDraft}
                  onChange={(event) => setStateDraft(event.target.value)}
                  placeholder={t(($) => $.filters.statePlaceholder)}
                />
              </div>
              <Button type="submit" variant="outline" size="sm">
                {t(($) => $.filters.apply)}
              </Button>
            </form>
            {filtersActive ? (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => {
                  setTypeFilter("all");
                  setOwnerFilter("all");
                  setStateDraft("");
                  setStateFilter("");
                  resetPaging();
                }}
              >
                {t(($) => $.filters.clear)}
              </Button>
            ) : null}
          </div>
        </CardContent>
      </Card>

      {stories.isLoading ? (
        <LoadingBlock />
      ) : stories.error ? (
        <CollabErrorNotice error={stories.error} onRetry={() => void stories.refetch()} />
      ) : items.length === 0 ? (
        <EmptyBlock
          title={
            filtersActive
              ? t(($) => $.stories.noResultsTitle)
              : t(($) => $.stories.emptyTitle)
          }
          description={
            filtersActive
              ? t(($) => $.stories.noResultsDesc)
              : t(($) => $.stories.emptyDesc)
          }
        />
      ) : (
        <>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(($) => $.table.story)}</TableHead>
                <TableHead>{t(($) => $.table.type)}</TableHead>
                <TableHead>{t(($) => $.table.state)}</TableHead>
                <TableHead>{t(($) => $.table.owner)}</TableHead>
                <TableHead>{t(($) => $.table.epic)}</TableHead>
                <TableHead>{t(($) => $.table.iteration)}</TableHead>
                <TableHead>{t(($) => $.table.release)}</TableHead>
                <TableHead>{t(($) => $.table.linkedIssue)}</TableHead>
                <TableHead>{t(($) => $.table.evidence)}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((story) => {
                const mainIssue = story.links.issue;
                return (
                  <TableRow key={story.id}>
                    <TableCell className="max-w-72">
                      <AppLink
                        href={p.collabStoryDetail(story.id)}
                        className="flex flex-col gap-0.5 rounded-button outline-none hover:underline focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                      >
                        <span className="truncate font-medium">{story.title || story.id}</span>
                        <span className="text-caption text-muted-foreground">
                          {story.code || story.id}
                        </span>
                      </AppLink>
                    </TableCell>
                    <TableCell>
                      <StoryTypeBadge type={story.type} />
                    </TableCell>
                    <TableCell>
                      <StoryStateBadge story={story} />
                    </TableCell>
                    <TableCell className="max-w-48">
                      <OwnerLabel owner={story.owner} />
                    </TableCell>
                    <TableCell className="max-w-40 truncate text-caption">
                      {story.epic?.title || story.epic_id || "—"}
                    </TableCell>
                    <TableCell className="max-w-40 truncate text-caption">
                      {story.links.iteration?.title || story.iteration_id || "—"}
                    </TableCell>
                    <TableCell className="max-w-40 truncate text-caption">
                      {story.links.release?.title || story.release_id || "—"}
                    </TableCell>
                    <TableCell>
                      {mainIssue ? (
                        <AppLink
                          href={p.issueDetail(issueRouteRef(mainIssue))}
                          className="text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                        >
                          {mainIssue.identifier || mainIssue.id}
                        </AppLink>
                      ) : (
                        <span className="text-caption text-muted-foreground">—</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <Badge variant={story.evidence.length > 0 ? "info" : "neutral"}>
                        {story.evidence.length}
                      </Badge>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
          <div className="flex items-center justify-between gap-2">
            <span className="text-caption text-muted-foreground">
              {t(($) => $.pagination.page, { page: pageNumber })}
            </span>
            <div className="flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                disabled={cursorHistory.length === 0 || stories.isFetching}
                onClick={() => {
                  const previous = cursorHistory[cursorHistory.length - 1];
                  setCursorHistory((history) => history.slice(0, -1));
                  setCursor(previous);
                }}
              >
                <ChevronLeft className="size-4" />
                {t(($) => $.pagination.previous)}
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={!nextCursor || stories.isFetching}
                onClick={() => {
                  if (!nextCursor) return;
                  setCursorHistory((history) => [...history, cursor ?? ""]);
                  setCursor(nextCursor);
                }}
              >
                {t(($) => $.pagination.next)}
                <ChevronRight className="size-4" />
              </Button>
            </div>
          </div>
        </>
      )}

      <StoryFormDialog
        open={createOpen}
        onOpenChange={(open) => {
          setCreateOpen(open);
          if (!open) setCreateError(null);
        }}
        pending={createStory.isPending}
        error={createError}
        onSubmit={handleCreateSubmit}
      />
    </>
  );
}
