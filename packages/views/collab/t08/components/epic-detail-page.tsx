"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronLeft } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from "@multica/ui/components/ui/tabs";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import {
  baselineListOptions,
  epicDetailOptions,
  epicSolutionsOptions,
  epicStoriesOptions,
  toCollabError,
  type SolutionVersion,
  type StorySummary,
} from "@multica/core/collab/t08";
import { PAGE_GUTTER, PAGE_RAIL } from "../../../layout/page-header";
import { AppLink } from "../../../navigation";
import { useT } from "../../../i18n";
import { useCollabClient, useCollabScope } from "../api-context";
import { useCollabErrorMessage } from "../errors";
import {
  CollabErrorState,
  EpicProgress,
  StaleNotice,
  effectiveEpicState,
  memberName,
  staleMessage,
  useEpicStateBadgeVariant,
  useEpicStateLabel,
} from "./collab-ui";
import { SolutionVersionsTab } from "./solution-versions-tab";

function StorySolutionRefs({
  story,
  solutionById,
}: {
  story: StorySummary;
  solutionById: Map<string, SolutionVersion>;
}) {
  const { t } = useT("collab_t08");
  const { t: tCollab } = useT("collab");
  if (story.solutionRefs.length === 0) {
    return (
      <span className="text-caption text-muted-foreground">
        {t(($) => $.stories.no_solution_refs)}
      </span>
    );
  }
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {story.solutionRefs.map((ref) => {
        const sol = solutionById.get(ref);
        const stale = sol?.stale ?? false;
        return (
          <Badge
            key={ref}
            variant={stale ? "destructive" : "outline"}
            size="sm"
            title={sol?.staleReason ?? undefined}
          >
            {sol
              ? `${sol.type === "product" ? t(($) => $.solutions.product) : t(($) => $.solutions.tech)} ${sol.no}`
              : `${tCollab(($) => $.pickers.unavailable)} · ${ref.slice(0, 8)}`}
            {stale ? ` (${t(($) => $.stories.ref_stale)})` : ""}
          </Badge>
        );
      })}
    </div>
  );
}

export function EpicDetailPage({ epicId }: { epicId: string }) {
  const { t } = useT("collab_t08");
  const { t: tCollab } = useT("collab");
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const client = useCollabClient();
  const scope = useCollabScope();
  const errorMessage = useCollabErrorMessage();
  const stateLabel = useEpicStateLabel();
  const stateVariant = useEpicStateBadgeVariant();

  const epicQuery = useQuery(epicDetailOptions(client, scope, epicId));
  const storiesQuery = useQuery(epicStoriesOptions(client, scope, epicId));
  const solutionsQuery = useQuery(epicSolutionsOptions(client, scope, epicId));
  const baselinesQuery = useQuery(baselineListOptions(client, scope));
  const membersQuery = useQuery(memberListOptions(wsId));

  const [tab, setTab] = useState("overview");

  const members = membersQuery.data;
  const stories = storiesQuery.data?.items ?? [];
  const solutions = solutionsQuery.data?.items ?? [];

  const solutionById = useMemo(() => {
    const map = new Map<string, SolutionVersion>();
    for (const s of solutions) map.set(s.id, s);
    return map;
  }, [solutions]);

  const staleStories = useMemo(
    () => stories.filter((s) => s.stale),
    [stories],
  );
  const staleSolutions = useMemo(
    () => solutions.filter((s) => s.stale),
    [solutions],
  );

  const backLink = (
    <AppLink
      href={p.collabEpics()}
      className="inline-flex items-center gap-1 text-caption text-muted-foreground transition-colors hover:text-foreground"
    >
      <ChevronLeft className="size-3.5" />
      {t(($) => $.detail.back)}
    </AppLink>
  );

  if (epicQuery.isLoading) {
    return (
      <div className={PAGE_GUTTER}>
        <div className={PAGE_RAIL}>
          <div className="flex flex-col gap-3 py-4">
            <Skeleton className="h-4 w-24" />
            <Skeleton className="h-8 w-2/3" />
            <Skeleton className="h-4 w-1/2" />
            <Skeleton className="h-32 w-full rounded-lg" />
          </div>
        </div>
      </div>
    );
  }

  if (epicQuery.isError) {
    const code = toCollabError(epicQuery.error).code;
    const notFound = code === "NOT_FOUND";
    return (
      <div className={PAGE_GUTTER}>
        <div className={PAGE_RAIL}>
          <div className="flex flex-col gap-3 py-4">
            {backLink}
            <CollabErrorState
              title={
                notFound
                  ? t(($) => $.detail.not_found_title)
                  : t(($) => $.detail.load_error_title)
              }
              description={
                notFound
                  ? t(($) => $.detail.not_found_desc)
                  : errorMessage(epicQuery.error)
              }
              onRetry={notFound ? undefined : () => void epicQuery.refetch()}
              retryLabel={t(($) => $.detail.retry)}
            />
          </div>
        </div>
      </div>
    );
  }

  const epic = epicQuery.data;
  if (!epic) return null;
  const baselineNo = epic.baselineId
    ? baselinesQuery.data?.items.find((item) => item.id === epic.baselineId)?.no ?? null
    : null;
  const baselineText = epic.baselineId
    ? baselineNo ??
      (baselinesQuery.isLoading
        ? epic.baselineId.slice(0, 8)
        : `${tCollab(($) => $.pickers.unavailable)} · ${epic.baselineId.slice(0, 8)}`)
    : null;

  const epicState = effectiveEpicState(epic);
  const epicArchived = epicState === "archived";
  const owner = memberName(members, epic.ownerId) ?? epic.ownerId;
  const followerNames = epic.followers
    .map((id) => memberName(members, id))
    .filter((n): n is string => !!n);

  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className={PAGE_GUTTER}>
        <div className={PAGE_RAIL}>
          <div className="flex flex-col gap-4 py-4">
            {backLink}

            <header className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center gap-2">
                {epic.code ? (
                  <span className="text-caption font-medium text-muted-foreground tabular-nums">
                    {epic.code}
                  </span>
                ) : null}
                <h1 className="min-w-0 flex-1 truncate text-title font-semibold">
                  {epic.title}
                </h1>
                <Badge variant={stateVariant(epicState)} size="sm">
                  {stateLabel(epicState)}
                </Badge>
              </div>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 text-caption text-muted-foreground">
                <EpicProgress value={epic.progress} />
                {owner ? (
                  <span>
                    {t(($) => $.epic.owner)}: {owner}
                  </span>
                ) : null}
                {followerNames.length > 0 ? (
                  <span>
                    {t(($) => $.epic.followers)}: {followerNames.join(", ")}
                  </span>
                ) : epic.followers.length > 0 ? (
                  <span>
                    {t(($) => $.epic.followers)}: {epic.followers.length}
                  </span>
                ) : null}
              </div>
            </header>

            {staleStories.length > 0 || staleSolutions.length > 0 ? (
              <StaleNotice
                message={t(($) => $.detail.stale_banner, {
                  total: String(staleStories.length + staleSolutions.length),
                })}
                hint={t(($) => $.detail.stale_banner_hint)}
              />
            ) : null}

            <Tabs
              value={tab}
              onValueChange={(value) => setTab(value)}
              className="gap-4"
            >
              <TabsList variant="line" className="w-full justify-start border-b border-border">
                <TabsTrigger value="overview">
                  {t(($) => $.detail.tab_overview)}
                </TabsTrigger>
                <TabsTrigger value="solutions">
                  {t(($) => $.detail.tab_solutions)}
                </TabsTrigger>
              </TabsList>

              <TabsContent value="overview" className="flex flex-col gap-4">
                <section
                  aria-label={t(($) => $.epic.requirement)}
                  className="rounded-lg border border-border bg-card p-3"
                >
                  <h2 className="text-caption font-medium text-muted-foreground">
                    {t(($) => $.epic.requirement)}
                  </h2>
                  {epic.requirementTitle || epic.requirementId ? (
                    <div className="mt-1 flex flex-col gap-0.5">
                      {epic.requirementTitle ? (
                        <p className="text-body font-medium">
                          {epic.requirementTitle}
                        </p>
                      ) : null}
                      {epic.requirementId ? (
                        <p className="break-all text-caption text-muted-foreground">
                          {epic.requirementId}
                        </p>
                      ) : null}
                    </div>
                  ) : (
                    <p className="mt-1 text-body text-muted-foreground">
                      {t(($) => $.epic.requirements_unavailable)}
                    </p>
                  )}
                  {epic.baselineId ? (
                    <div className="mt-2 flex flex-wrap items-baseline gap-x-2 text-caption">
                      <span className="text-muted-foreground">
                        {t(($) => $.epic.baseline)}
                      </span>
                      <span className="break-all text-foreground">
                        {baselineText}
                      </span>
                    </div>
                  ) : null}
                </section>

                <section
                  aria-label={t(($) => $.stories.title)}
                  className="flex flex-col gap-2"
                >
                  <div className="flex items-center gap-2">
                    <h2 className="text-body font-medium">
                      {t(($) => $.stories.title)}
                    </h2>
                    {!storiesQuery.isLoading && !storiesQuery.isError ? (
                      <span className="text-caption text-muted-foreground tabular-nums">
                        {stories.length}
                      </span>
                    ) : null}
                  </div>

                  {storiesQuery.isLoading ? (
                    <Skeleton className="h-20 w-full rounded-lg" />
                  ) : storiesQuery.isError ? (
                    <CollabErrorState
                      title={t(($) => $.stories.load_error_title)}
                      description={errorMessage(storiesQuery.error)}
                      onRetry={() => void storiesQuery.refetch()}
                      retryLabel={t(($) => $.detail.retry)}
                    />
                  ) : stories.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center">
                      <p className="text-body">{t(($) => $.stories.empty_title)}</p>
                      <p className="mt-1 text-caption text-muted-foreground">
                        {t(($) => $.stories.empty_desc)}
                      </p>
                    </div>
                  ) : (
                    <ul className="flex flex-col gap-2">
                      {stories.map((story) => (
                        <li
                          key={story.id}
                          className="rounded-lg border border-border bg-card p-3"
                        >
                          <div className="flex flex-wrap items-start gap-2">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <Badge variant="outline" size="sm">
                                  {story.type === "enabler_story"
                                    ? t(($) => $.stories.type_enabler)
                                    : t(($) => $.stories.type_user)}
                                </Badge>
                                <span className="truncate text-body font-medium">
                                  {story.title}
                                </span>
                              </div>
                              <div className="mt-1.5 flex flex-wrap items-center gap-2">
                                <span className="text-caption text-muted-foreground">
                                  {t(($) => $.stories.solution_refs)}:
                                </span>
                                <StorySolutionRefs
                                  story={story}
                                  solutionById={solutionById}
                                />
                              </div>
                            </div>
                            <EpicProgress value={story.progress} />
                          </div>
                          {story.stale ? (
                            <div className="mt-2">
                              <StaleNotice
                                message={staleMessage(
                                  story.staleReason,
                                  t(($) => $.stories.stale_title),
                                )}
                                hint={t(($) => $.stories.stale_hint)}
                              />
                            </div>
                          ) : null}
                        </li>
                      ))}
                    </ul>
                  )}
                </section>
              </TabsContent>

              <TabsContent value="solutions">
                <SolutionVersionsTab
                  epicId={epicId}
                  requirementId={epic.requirementId}
                  epicArchived={epicArchived}
                  onReload={() => {
                    void epicQuery.refetch();
                    void storiesQuery.refetch();
                    void solutionsQuery.refetch();
                  }}
                />
              </TabsContent>
            </Tabs>
          </div>
        </div>
      </div>
    </div>
  );
}
