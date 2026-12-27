"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Archive, ArrowLeft, ExternalLink, Link2, Pencil, RefreshCw, Send } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { collabStoryOptions } from "@multica/core/collab/queries";
import {
  useArchiveStory,
  useDispatchStory,
  useLinkStory,
  useUpdateStory,
} from "@multica/core/collab/mutations";
import { isNotFoundError } from "@multica/core/collab/errors";
import type {
  IssueRef,
  Proof,
  ReceiverKind,
  Story,
  StoryDispatchInput,
  StoryLinkInput,
} from "@multica/core/collab/schema";
import {
  issueRouteRef,
  paths,
  useCurrentWorkspace,
  useWorkspaceSlug,
} from "@multica/core/paths";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import { EmptyBlock, LoadingBlock, PageHeader, formatDateTime } from "../tenant/shared";
import {
  CollabErrorNotice,
  InlineSpinner,
  OwnerLabel,
  ProofTypeBadge,
  StoryStateBadge,
  StoryTypeBadge,
  hasAction,
  useCollabContext,
} from "./shared";
import { StoryFormDialog, type StoryFormPayload } from "./story-form";

function isExternalUrl(value: string | null | undefined): boolean {
  return !!value && /^https?:\/\//i.test(value.trim());
}

function ProofRow({ proof }: { proof: Proof }) {
  const href = proof.url || (isExternalUrl(proof.ref) ? proof.ref : null);
  return (
    <li className="flex flex-wrap items-center gap-2 rounded-card border border-border p-2">
      <ProofTypeBadge type={proof.type} />
      {href ? (
        <a
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex min-w-0 items-center gap-1 text-body underline-offset-4 hover:underline"
        >
          <span className="truncate">{proof.ref}</span>
          <ExternalLink className="size-3.5 shrink-0" />
        </a>
      ) : (
        <span className="min-w-0 truncate text-body">{proof.ref || "—"}</span>
      )}
      {proof.note ? (
        <span className="text-caption text-muted-foreground">{proof.note}</span>
      ) : null}
    </li>
  );
}

function IssueLinkRow({ issue, showOpenLabel }: { issue: IssueRef; showOpenLabel?: boolean }) {
  const { t } = useT("collab");
  const slug = useWorkspaceSlug();
  const p = paths.workspace(slug ?? "");
  return (
    <li className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-2">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <AppLink
          href={p.issueDetail(issueRouteRef(issue))}
          className="text-body font-medium underline-offset-4 hover:underline"
        >
          {issue.identifier || issue.id}
        </AppLink>
        <span className="min-w-0 truncate text-caption text-muted-foreground">
          {issue.title || ""}
        </span>
        {issue.status ? <Badge variant="neutral">{issue.status}</Badge> : null}
      </div>
      <AppLink
        href={p.issueDetail(issueRouteRef(issue))}
        className="inline-flex items-center gap-1 text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
      >
        {showOpenLabel ? t(($) => $.links.openIssue) : t(($) => $.links.open)}
        <ExternalLink className="size-3.5" />
      </AppLink>
    </li>
  );
}

export function StoryDetailPage({ storyId }: { storyId: string }) {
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
  const detail = useQuery(collabStoryOptions(ctx, storyId));
  const updateStory = useUpdateStory(ctx, storyId);
  const linkStory = useLinkStory(ctx, storyId);
  const dispatchStory = useDispatchStory(ctx, storyId);
  const archiveStory = useArchiveStory(ctx, storyId);

  const [editOpen, setEditOpen] = React.useState(false);
  const [editError, setEditError] = React.useState<unknown>(null);
  const [linkOpen, setLinkOpen] = React.useState(false);
  const [linkError, setLinkError] = React.useState<unknown>(null);
  const [dispatchOpen, setDispatchOpen] = React.useState(false);
  const [dispatchError, setDispatchError] = React.useState<unknown>(null);
  const [archiveOpen, setArchiveOpen] = React.useState(false);
  const [actionError, setActionError] = React.useState<unknown>(null);

  const story = detail.data?.story;
  const allowed = React.useMemo(() => {
    const fromEnvelope = detail.data?.allowed_actions ?? [];
    return fromEnvelope.length > 0 ? fromEnvelope : (story?.allowed_actions ?? []);
  }, [detail.data?.allowed_actions, story?.allowed_actions]);

  if (detail.isLoading) {
    return (
      <>
        <div className="text-caption text-muted-foreground">
          <AppLink href={p.collabStories()} className="underline-offset-4 hover:underline">
            {t(($) => $.stories.backToList)}
          </AppLink>
        </div>
        <LoadingBlock />
      </>
    );
  }

  if (detail.error || !story) {
    const missing = detail.error ? isNotFoundError(detail.error) : true;
    if (missing) {
      return (
        <>
          <div className="text-caption text-muted-foreground">
            <AppLink href={p.collabStories()} className="underline-offset-4 hover:underline">
              {t(($) => $.stories.backToList)}
            </AppLink>
          </div>
          <EmptyBlock
            title={t(($) => $.stories.notFoundTitle)}
            description={t(($) => $.stories.notFoundDesc)}
          />
        </>
      );
    }
    return (
      <>
        <div className="text-caption text-muted-foreground">
          <AppLink href={p.collabStories()} className="underline-offset-4 hover:underline">
            {t(($) => $.stories.backToList)}
          </AppLink>
        </div>
        <CollabErrorNotice error={detail.error} onRetry={() => void detail.refetch()} />
      </>
    );
  }

  const canUpdate = hasAction(allowed, "story.update");
  const canDispatch = hasAction(allowed, "story.dispatch");
  const canArchive = hasAction(allowed, "story.archive");
  const mainIssue = story.links.issue;
  const dispatch = story.dispatch;
  const stateSummary = `${story.epic_state ?? "—"} → ${story.state_label || story.state || "—"}`;

  function handleEditSubmit(payload: StoryFormPayload) {
    if (!story) return;
    setEditError(null);
    updateStory.mutate(
      {
        rev: story.rev,
        input: {
          title: payload.title,
          description: payload.description,
          type: payload.type,
          epic_id: payload.epic_id,
          owner: payload.owner,
          solution_refs: payload.solution_refs,
          criteria: payload.criteria,
          custom: payload.custom,
          ...(payload.state ? { state: payload.state } : {}),
        },
      },
      {
        onSuccess: () => {
          setEditOpen(false);
          toast.success(t(($) => $.toast.updated));
        },
        onError: (error) => setEditError(error),
      },
    );
  }

  function handleArchive() {
    if (!story) return;
    setActionError(null);
    archiveStory.mutate(
      { rev: story.rev },
      {
        onSuccess: () => {
          setArchiveOpen(false);
          toast.success(t(($) => $.toast.archived));
          push(p.collabStories());
        },
        onError: (error) => setActionError(error),
      },
    );
  }

  return (
    <>
      <div className="text-caption text-muted-foreground">
        <AppLink
          href={p.collabStories()}
          className="inline-flex items-center gap-1 underline-offset-4 hover:underline"
        >
          <ArrowLeft className="size-3.5" />
          {t(($) => $.stories.backToList)}
        </AppLink>
      </div>
      <PageHeader
        title={story.title || story.code || story.id}
        subtitle={story.code ? `${story.code} · ${story.id}` : story.id}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => void detail.refetch()}
              disabled={detail.isFetching}
              aria-label={t(($) => $.common.refresh)}
            >
              <RefreshCw className="size-4" />
              {t(($) => $.common.refresh)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setEditError(null);
                setEditOpen(true);
              }}
              disabled={!canUpdate}
            >
              <Pencil className="size-4" />
              {t(($) => $.actions.edit)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setLinkError(null);
                setLinkOpen(true);
              }}
              disabled={!canUpdate}
            >
              <Link2 className="size-4" />
              {t(($) => $.links.editLinks)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setDispatchError(null);
                setDispatchOpen(true);
              }}
              disabled={!canDispatch}
            >
              <Send className="size-4" />
              {t(($) => $.actions.dispatch)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setActionError(null);
                setArchiveOpen(true);
              }}
              disabled={!canArchive}
            >
              <Archive className="size-4" />
              {t(($) => $.actions.archive)}
            </Button>
          </div>
        }
      />

      {actionError ? <CollabErrorNotice error={actionError} onRetry={() => void detail.refetch()} /> : null}

      <div className="grid gap-3 lg:grid-cols-[2fr_1fr]">
        <div className="flex flex-col gap-3">
          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.reference.details)}</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <StoryTypeBadge type={story.type} />
                <StoryStateBadge story={story} />
              </div>
              <p className="whitespace-pre-wrap text-body">
                {story.description || t(($) => $.reference.noDescription)}
              </p>
              <dl className="grid gap-2 sm:grid-cols-2">
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.owner)}</dt>
                  <dd><OwnerLabel owner={story.owner} /></dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.followers)}</dt>
                  <dd className="flex flex-wrap gap-2">
                    {story.followers.length > 0 ? (
                      story.followers.map((follower) => (
                        <OwnerLabel key={`${follower.kind}:${follower.id}`} owner={follower} />
                      ))
                    ) : (
                      <span className="text-muted-foreground">{t(($) => $.common.none)}</span>
                    )}
                  </dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.epic)}</dt>
                  <dd className="truncate text-body">{story.epic?.title || story.epic_id || "—"}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.state)}</dt>
                  <dd className="text-body">{story.state_label || story.state || "—"}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.epicState)}</dt>
                  <dd className="text-body">{story.epic_state || "—"}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.stateLink)}</dt>
                  <dd className="text-body">{stateSummary}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.iteration)}</dt>
                  <dd className="truncate text-body">
                    {story.links.iteration?.title || story.links.iteration?.id || story.iteration_id || "—"}
                  </dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.release)}</dt>
                  <dd className="truncate text-body">
                    {story.links.release?.title || story.links.release?.id || story.release_id || "—"}
                  </dd>
                </div>
              </dl>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.reference.solutionRefs)}</CardTitle>
            </CardHeader>
            <CardContent>
              {story.solution_refs.length === 0 ? (
                <p className="text-body text-muted-foreground">{t(($) => $.reference.noSolutionRefs)}</p>
              ) : (
                <ul className="flex flex-col gap-2">
                  {story.solution_refs.map((ref, index) => (
                    <li
                      key={`${ref.id}-${index}`}
                      className="flex flex-wrap items-center gap-2 rounded-card border border-border p-2"
                    >
                      <span className="font-mono text-caption">{ref.id}</span>
                      {ref.type ? <Badge variant="neutral">{ref.type}</Badge> : null}
                      {ref.no != null ? (
                        <span className="text-caption text-muted-foreground">#{String(ref.no)}</span>
                      ) : null}
                      {ref.tag ? <span className="text-caption">{ref.tag}</span> : null}
                      {ref.stale ? (
                        <Badge variant="warning">{t(($) => $.reference.stale)}</Badge>
                      ) : null}
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.reference.criteria)}</CardTitle>
            </CardHeader>
            <CardContent>
              {story.criteria.length === 0 ? (
                <p className="text-body text-muted-foreground">{t(($) => $.reference.noCriteria)}</p>
              ) : (
                <ol className="flex list-decimal flex-col gap-1 pl-5 text-body">
                  {story.criteria.map((criterion, index) => (
                    <li key={`${index}-${criterion}`}>{criterion}</li>
                  ))}
                </ol>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.reference.custom)}</CardTitle>
            </CardHeader>
            <CardContent>
              {Object.keys(story.custom).length === 0 ? (
                <p className="text-body text-muted-foreground">{t(($) => $.reference.noCustom)}</p>
              ) : (
                <dl className="grid gap-1 sm:grid-cols-2">
                  {Object.entries(story.custom).map(([key, value]) => (
                    <div key={key} className="flex gap-2 text-caption">
                      <dt className="text-muted-foreground">{key}</dt>
                      <dd className="break-all">
                        {typeof value === "string" ? value : JSON.stringify(value)}
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </CardContent>
          </Card>
        </div>

        <div className="flex flex-col gap-3">
          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.links.title)}</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex flex-col gap-1">
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.links.mainIssue)}
                </span>
                {mainIssue ? (
                  <ul className="flex flex-col gap-2">
                    <IssueLinkRow issue={mainIssue} showOpenLabel />
                  </ul>
                ) : (
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.links.noIssue)}
                  </span>
                )}
              </div>
              <div className="flex flex-col gap-1">
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.links.dispatch)}
                </span>
                {dispatch ? (
                  <div className="flex flex-col gap-1 rounded-card border border-border p-2">
                    <div className="flex flex-wrap items-center gap-2 text-caption">
                      <span className="text-muted-foreground">{t(($) => $.links.assignee)}</span>
                      {dispatch.assignee ? <OwnerLabel owner={dispatch.assignee} /> : "—"}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-caption">
                      <span className="text-muted-foreground">{t(($) => $.links.stage)}</span>
                      <Badge variant="info">{dispatch.stage || "—"}</Badge>
                    </div>
                    {dispatch.dispatched_at ? (
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.links.dispatchedAt, {
                          time: formatDateTime(dispatch.dispatched_at),
                        })}
                      </span>
                    ) : null}
                  </div>
                ) : (
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.links.notDispatched)}
                  </span>
                )}
              </div>
              <div className="flex flex-col gap-1">
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.links.subIssues)}
                </span>
                {story.links.sub_issues.length > 0 ? (
                  <ul className="flex flex-col gap-2">
                    {story.links.sub_issues.map((issue) => (
                      <IssueLinkRow key={`${issue.id}-${issue.identifier}`} issue={issue} />
                    ))}
                  </ul>
                ) : (
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.links.noSubIssues)}
                  </span>
                )}
              </div>
              <div className="flex flex-col gap-1">
                <span className="text-caption text-muted-foreground">{t(($) => $.links.runs)}</span>
                {story.runs.length > 0 ? (
                  <ul className="flex flex-col gap-2">
                    {story.runs.map((run) => (
                      <li
                        key={run.id}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-2"
                      >
                        <div className="flex min-w-0 flex-col gap-0.5">
                          <span className="truncate text-body font-medium">
                            {run.agent_name || run.agent_id || run.id}
                          </span>
                          <span className="text-caption text-muted-foreground">
                            {run.id}
                            {run.status ? ` · ${run.status}` : ""}
                          </span>
                        </div>
                        {run.issue_identifier ? (
                          <AppLink
                            href={p.issueDetail(
                              issueRouteRef({
                                id: run.issue_id ?? run.issue_identifier,
                                identifier: run.issue_identifier,
                              }),
                            )}
                            className="inline-flex items-center gap-1 text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                          >
                            {t(($) => $.links.openRun)}
                            <ExternalLink className="size-3.5" />
                          </AppLink>
                        ) : null}
                      </li>
                    ))}
                  </ul>
                ) : (
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.links.noRuns)}
                  </span>
                )}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.evidence.title)}</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-2">
              {story.evidence.length === 0 ? (
                <p className="text-caption text-muted-foreground">{t(($) => $.evidence.none)}</p>
              ) : (
                <ul className="flex flex-col gap-2">
                  {story.evidence.map((proof, index) => (
                    <ProofRow key={`${proof.type}-${proof.ref}-${index}`} proof={proof} />
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.evidence.checkRecords)}</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-2">
              {story.check_records.length === 0 ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.evidence.noCheckRecords)}
                </p>
              ) : (
                <ul className="flex flex-col gap-2">
                  {story.check_records.map((record, index) => (
                    <li
                      key={`${record.id}-${index}`}
                      className="flex flex-col gap-0.5 rounded-card border border-border p-2"
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-body font-medium">
                          {record.name || record.id || "—"}
                        </span>
                        {record.status ? <Badge variant="neutral">{record.status}</Badge> : null}
                      </div>
                      {record.note ? (
                        <span className="text-caption text-muted-foreground">{record.note}</span>
                      ) : null}
                      {record.at ? (
                        <span className="text-caption text-muted-foreground">
                          {formatDateTime(record.at)}
                        </span>
                      ) : null}
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>
        </div>
      </div>

      <StoryFormDialog
        open={editOpen}
        onOpenChange={(open) => {
          setEditOpen(open);
          if (!open) setEditError(null);
        }}
        story={story}
        pending={updateStory.isPending}
        error={editError}
        onReload={() => {
          setEditError(null);
          void detail.refetch();
        }}
        onSubmit={handleEditSubmit}
      />

      <LinkStoryDialog
        story={story}
        open={linkOpen}
        onOpenChange={(open) => {
          setLinkOpen(open);
          if (!open) setLinkError(null);
        }}
        pending={linkStory.isPending}
        error={linkError}
        onReload={() => {
          setLinkError(null);
          void detail.refetch();
        }}
        onSubmit={(input) => {
          setLinkError(null);
          linkStory.mutate(
            { input, rev: story.rev },
            {
              onSuccess: () => {
                setLinkOpen(false);
                toast.success(t(($) => $.toast.linked));
              },
              onError: (error) => setLinkError(error),
            },
          );
        }}
      />

      <DispatchStoryDialog
        story={story}
        open={dispatchOpen}
        onOpenChange={(open) => {
          setDispatchOpen(open);
          if (!open) setDispatchError(null);
        }}
        pending={dispatchStory.isPending}
        error={dispatchError}
        onReload={() => {
          setDispatchError(null);
          void detail.refetch();
        }}
        onSubmit={(input) => {
          setDispatchError(null);
          dispatchStory.mutate(
            { input, rev: story.rev },
            {
              onSuccess: () => {
                setDispatchOpen(false);
                toast.success(t(($) => $.toast.dispatched));
              },
              onError: (error) => setDispatchError(error),
            },
          );
        }}
      />

      <Dialog open={archiveOpen} onOpenChange={(open) => !archiveStory.isPending && setArchiveOpen(open)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.actions.archiveConfirmTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.actions.archiveConfirmDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => setArchiveOpen(false)}
              disabled={archiveStory.isPending}
            >
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              variant="destructive"
              onClick={handleArchive}
              disabled={archiveStory.isPending}
            >
              {archiveStory.isPending ? <InlineSpinner /> : null}
              {t(($) => $.actions.archive)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

function LinkStoryDialog({
  story,
  open,
  onOpenChange,
  pending,
  error,
  onReload,
  onSubmit,
}: {
  story: Story;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  error?: unknown;
  onReload?: () => void;
  onSubmit: (input: StoryLinkInput) => void;
}) {
  const { t } = useT("collab");
  const [issue, setIssue] = React.useState("");
  const [iteration, setIteration] = React.useState("");
  const [release, setRelease] = React.useState("");
  const [primary, setPrimary] = React.useState(false);
  const [formError, setFormError] = React.useState<string | null>(null);
  const fieldId = React.useId();

  React.useEffect(() => {
    if (!open) return;
    setIssue(story.links.issue?.identifier || story.links.issue?.id || "");
    setIteration(story.iteration_id ?? "");
    setRelease(story.release_id ?? "");
    setPrimary(true);
    setFormError(null);
  }, [open, story]);

  function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const input: StoryLinkInput = {};
    if (issue.trim()) input.issue = issue.trim();
    if (iteration.trim()) input.iteration = iteration.trim();
    if (release.trim()) input.release = release.trim();
    if (!input.issue && !input.iteration && !input.release) {
      setFormError(t(($) => $.linkForm.required));
      return;
    }
    if (input.issue) input.primary = primary;
    setFormError(null);
    onSubmit(input);
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.linkForm.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.linkForm.desc)}</DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
          {error ? <CollabErrorNotice error={error} onRetry={onReload} /> : null}
          {formError ? <p className="text-caption text-destructive" role="alert">{formError}</p> : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-issue`}>{t(($) => $.linkForm.issue)}</Label>
            <Input
              id={`${fieldId}-issue`}
              value={issue}
              onChange={(event) => setIssue(event.target.value)}
              placeholder={t(($) => $.linkForm.issuePlaceholder)}
              disabled={pending}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-iteration`}>{t(($) => $.linkForm.iteration)}</Label>
            <Input
              id={`${fieldId}-iteration`}
              value={iteration}
              onChange={(event) => setIteration(event.target.value)}
              placeholder={t(($) => $.linkForm.iterationPlaceholder)}
              disabled={pending}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-release`}>{t(($) => $.linkForm.release)}</Label>
            <Input
              id={`${fieldId}-release`}
              value={release}
              onChange={(event) => setRelease(event.target.value)}
              placeholder={t(($) => $.linkForm.releasePlaceholder)}
              disabled={pending}
            />
          </div>
          <label className="inline-flex w-fit items-center gap-2 text-body">
            <Checkbox
              checked={primary}
              onCheckedChange={(checked) => setPrimary(checked === true)}
              disabled={pending}
            />
            {t(($) => $.linkForm.primary)}
          </label>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={pending}
            >
              {t(($) => $.common.cancel)}
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? <InlineSpinner /> : null}
              {pending ? t(($) => $.actions.linking) : t(($) => $.actions.save)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DispatchStoryDialog({
  story,
  open,
  onOpenChange,
  pending,
  error,
  onReload,
  onSubmit,
}: {
  story: Story;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  error?: unknown;
  onReload?: () => void;
  onSubmit: (input: StoryDispatchInput) => void;
}) {
  const { t } = useT("collab");
  const [assigneeKind, setAssigneeKind] = React.useState<ReceiverKind>("agent");
  const [assigneeId, setAssigneeId] = React.useState("");
  const [stage, setStage] = React.useState("");
  const [formError, setFormError] = React.useState<string | null>(null);
  const fieldId = React.useId();

  React.useEffect(() => {
    if (!open) return;
    setAssigneeKind(story.dispatch?.assignee?.kind ?? "agent");
    setAssigneeId(story.dispatch?.assignee?.id ?? "");
    setStage(story.dispatch?.stage ?? "");
    setFormError(null);
  }, [open, story]);

  function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!assigneeId.trim() || !stage.trim()) {
      setFormError(t(($) => $.dispatchForm.required));
      return;
    }
    setFormError(null);
    onSubmit({
      assignee: {
        kind: assigneeKind,
        id: assigneeId.trim(),
        name: story.dispatch?.assignee?.id === assigneeId.trim() ? story.dispatch.assignee.name : null,
        email: story.dispatch?.assignee?.id === assigneeId.trim() ? story.dispatch.assignee.email : null,
      },
      stage: stage.trim(),
    });
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.dispatchForm.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.dispatchForm.desc)}</DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
          {error ? <CollabErrorNotice error={error} onRetry={onReload} /> : null}
          {formError ? <p className="text-caption text-destructive" role="alert">{formError}</p> : null}
          <div className="grid gap-3 sm:grid-cols-[10rem_1fr]">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-kind`}>{t(($) => $.dispatchForm.assigneeType)}</Label>
              <Select
                items={[
                  { value: "agent", label: t(($) => $.ownerKind.agent) },
                  { value: "user", label: t(($) => $.ownerKind.user) },
                ]}
                value={assigneeKind}
                onValueChange={(value) =>
                  setAssigneeKind(String(value) === "user" ? "user" : "agent")
                }
                disabled={pending}
              >
                <SelectTrigger id={`${fieldId}-kind`} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="agent">{t(($) => $.ownerKind.agent)}</SelectItem>
                  <SelectItem value="user">{t(($) => $.ownerKind.user)}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${fieldId}-assignee`}>{t(($) => $.dispatchForm.assigneeId)}</Label>
              <Input
                id={`${fieldId}-assignee`}
                value={assigneeId}
                onChange={(event) => setAssigneeId(event.target.value)}
                placeholder={t(($) => $.form.ownerIdPlaceholder)}
                disabled={pending}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-stage`}>{t(($) => $.dispatchForm.stage)}</Label>
            <Input
              id={`${fieldId}-stage`}
              value={stage}
              onChange={(event) => setStage(event.target.value)}
              placeholder={t(($) => $.dispatchForm.stagePlaceholder)}
              disabled={pending}
            />
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={pending}
            >
              {t(($) => $.common.cancel)}
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? <InlineSpinner /> : null}
              {pending ? t(($) => $.actions.dispatching) : t(($) => $.actions.dispatch)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
