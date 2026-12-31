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
import { Label } from "@multica/ui/components/ui/label";
import { collabStoryOptions } from "@multica/core/collab/t07/queries";
import type { PickerScope } from "@multica/core/collab/pickers";
import {
  useArchiveStory,
  useDispatchStory,
  useLinkStory,
  useUpdateStory,
} from "@multica/core/collab/t07/mutations";
import { isNotFoundError } from "@multica/core/collab/t07/errors";
import {
  storyOwner,
  type Receiver,
  type Story,
  type StoryDispatchInput,
  type StoryEvidence,
  type StoryLink,
  type StoryLinkInput,
} from "@multica/core/collab/t07/schema";
import {
  issueRouteRef,
  paths,
  useCurrentWorkspace,
  useWorkspaceSlug,
} from "@multica/core/paths";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { EmptyBlock, LoadingBlock, PageHeader, formatDateTime } from "../../tenant/shared";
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
import { ActorPicker } from "./actor-picker";
import {
  EntityPicker,
  EntityRefLabel,
  OpenCombobox,
  multiValue,
  pickedId,
  pickedIds,
  pickerScopeFromCollab,
  singleValue,
} from "../pickers";
import { exactPickerId } from "@multica/core/collab/pickers";

function isExternalUrl(value: string | null | undefined): boolean {
  return !!value && /^https?:\/\//i.test(value.trim());
}

function issueIdentifier(
  issueId: string | null | undefined,
  issueNumber: number | null | undefined,
  prefix: string | undefined,
): string {
  if (issueNumber != null) return prefix ? `${prefix}-${issueNumber}` : `#${issueNumber}`;
  return issueId || "";
}


function EvidenceRow({
  evidence,
  story,
  prefix,
}: {
  evidence: StoryEvidence;
  story: Story;
  prefix: string | undefined;
}) {
  const { t } = useT("collab_t07");
  const slug = useWorkspaceSlug();
  const p = paths.workspace(slug ?? "");
  const issueLink = evidence.issue_id
    ? story.links.find((link) => link.kind === "issue" && link.issue_id === evidence.issue_id)
    : undefined;
  const identifier = evidence.issue_id
    ? issueIdentifier(evidence.issue_id, issueLink?.issue_number, prefix)
    : "";
  const headline =
    evidence.title ||
    evidence.test_ref ||
    evidence.delivery_note ||
    evidence.run_id ||
    evidence.pr_id ||
    evidence.id ||
    "—";
  const sourceLabel =
    evidence.source === "upstream"
      ? t(($) => $.evidence.sourceUpstream)
      : t(($) => $.evidence.sourceExplicit);
  return (
    <li className="flex flex-col gap-1 rounded-card border border-border p-2">
      <div className="flex flex-wrap items-center gap-2">
        <ProofTypeBadge type={evidence.kind} />
        <Badge variant={evidence.source === "upstream" ? "info" : "neutral"}>
          {sourceLabel}
        </Badge>
        {evidence.status ? <Badge variant="neutral">{evidence.status}</Badge> : null}
        {evidence.unavailable ? (
          <Badge variant="warning">{t(($) => $.evidence.unavailable)}</Badge>
        ) : null}
      </div>
      <span className="min-w-0 truncate text-body">{headline}</span>
      {evidence.test_ref && evidence.test_ref !== headline ? (
        <span className="break-all font-mono text-caption text-muted-foreground">
          {evidence.test_ref}
        </span>
      ) : null}
      {evidence.delivery_note && evidence.delivery_note !== headline ? (
        <span className="text-caption text-muted-foreground">{evidence.delivery_note}</span>
      ) : null}
      {evidence.run_id ? (
        <span className="truncate font-mono text-caption text-muted-foreground">
          {evidence.run_id}
        </span>
      ) : null}
      {evidence.pr_id ? (
        <span className="truncate font-mono text-caption text-muted-foreground">
          {evidence.pr_id}
        </span>
      ) : null}
      <div className="flex flex-wrap items-center gap-2">
        {evidence.issue_id && identifier ? (
          <AppLink
            href={p.issueDetail(
              issueRouteRef({
                id: evidence.issue_id,
                identifier: identifier || evidence.issue_id,
              }),
            )}
            className="text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
          >
            {identifier}
          </AppLink>
        ) : null}
        {isExternalUrl(evidence.url) ? (
          <a
            href={evidence.url ?? ""}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex min-w-0 items-center gap-1 text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
          >
            <span className="truncate">{evidence.url}</span>
            <ExternalLink className="size-3.5 shrink-0" />
          </a>
        ) : null}
        {evidence.created_at ? (
          <span className="text-caption text-muted-foreground">
            {formatDateTime(evidence.created_at)}
          </span>
        ) : null}
      </div>
    </li>
  );
}

function IssueLinkRow({
  link,
  prefix,
  showOpenLabel,
}: {
  link: StoryLink;
  prefix: string | undefined;
  showOpenLabel?: boolean;
}) {
  const { t } = useT("collab_t07");
  const slug = useWorkspaceSlug();
  const p = paths.workspace(slug ?? "");
  const identifier =
    issueIdentifier(link.issue_id, link.issue_number, prefix) || link.id || "—";
  const openable = !link.unavailable && !!link.issue_id;
  return (
    <li className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-2">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {openable ? (
          <AppLink
            href={p.issueDetail(
              issueRouteRef({ id: link.issue_id ?? "", identifier }),
            )}
            className="text-body font-medium underline-offset-4 hover:underline"
          >
            {identifier}
          </AppLink>
        ) : (
          <span className="text-body font-medium">{identifier}</span>
        )}
        <span className="min-w-0 truncate text-caption text-muted-foreground">
          {link.target_title || ""}
        </span>
        {link.target_state ? <Badge variant="neutral">{link.target_state}</Badge> : null}
        {link.unavailable ? (
          <Badge variant="warning">{t(($) => $.links.unavailable)}</Badge>
        ) : null}
      </div>
      {openable ? (
        <AppLink
          href={p.issueDetail(
            issueRouteRef({ id: link.issue_id ?? "", identifier }),
          )}
          className="inline-flex items-center gap-1 text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
        >
          {showOpenLabel ? t(($) => $.links.openIssue) : t(($) => $.links.open)}
          <ExternalLink className="size-3.5" />
        </AppLink>
      ) : null}
    </li>
  );
}

export function StoryDetailPage({ storyId }: { storyId: string }) {
  const { t } = useT("collab_t07");
  const slug = useWorkspaceSlug();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const issuePrefix = workspace?.issue_prefix ?? undefined;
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
  const formScope = React.useMemo(
    () =>
      baseCtx.tenantId
        ? {
            kind: wsId ? ("workspace" as const) : ("tenant" as const),
            tenant_id: baseCtx.tenantId,
            workspace_id: wsId || null,
            project_id: null,
          }
        : null,
    [baseCtx.tenantId, wsId],
  );
  const pickerScope = React.useMemo(() => pickerScopeFromCollab(formScope), [formScope]);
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

  const canUpdate = hasAction(allowed, "update");
  const canDispatch = hasAction(allowed, "dispatch");
  const canArchive = hasAction(allowed, "archive");
  const issueLinks = story.links.filter((link) => link.kind === "issue" && !!link.issue_id);
  const mainIssue = issueLinks.find((link) => link.primary) ?? null;
  const subIssues = issueLinks.filter((link) => link !== mainIssue);
  const iterationLink = story.links.find((link) => link.kind === "iteration") ?? null;
  const releaseLink = story.links.find((link) => link.kind === "release") ?? null;
  const iterationLabel =
    iterationLink?.target_title || iterationLink?.iteration_id || "—";
  const releaseLabel = releaseLink?.target_title || releaseLink?.release_id || "—";
  const dispatch = story.dispatch;
  const hasDispatch = !!(dispatch.assignee_id || dispatch.stage || dispatch.dispatched_at);
  const dispatchAssignee = dispatch.assignee_id
    ? {
        kind: dispatch.assignee_type === "agent" ? ("agent" as const) : ("user" as const),
        id: dispatch.assignee_id,
      }
    : null;
  const stateLinkageEntries = Object.entries(story.state_linkage ?? {});
  const stateSummary =
    stateLinkageEntries.length > 0
      ? stateLinkageEntries.map(([key, value]) => `${key} → ${value}`).join(", ")
      : "—";
  const trace = story.trace;
  const runEvidence = story.evidence.filter((item) => item.kind === "run");
  const owner = storyOwner(story);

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
          owner: payload.owner,
          solution_refs: payload.solution_refs,
          criteria: payload.criteria,
          custom: payload.custom,
          ...(payload.state ? { state: payload.state } : {}),
          ...(payload.progress != null ? { progress: payload.progress } : {}),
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
                <StoryStateBadge state={story.state} />
                {story.stale ? (
                  <Badge variant="warning">{t(($) => $.reference.stale)}</Badge>
                ) : null}
              </div>
              <p className="whitespace-pre-wrap text-body">
                {story.description || t(($) => $.reference.noDescription)}
              </p>
              <dl className="grid gap-2 sm:grid-cols-2">
                <div className="flex min-w-0 flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.owner)}</dt>
                  <dd className="min-w-0"><OwnerLabel owner={owner} /></dd>
                </div>
                <div className="flex min-w-0 flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.followers)}</dt>
                  <dd className="flex min-w-0 flex-wrap gap-2">
                    {story.followers.length > 0 ? (
                      story.followers.map((follower) => (
                        <OwnerLabel key={follower} owner={{ kind: "user", id: follower }} anyKind />
                      ))
                    ) : (
                      <span className="text-muted-foreground">{t(($) => $.common.none)}</span>
                    )}
                  </dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.epic)}</dt>
                  <dd className="truncate text-caption">
                    {(() => {
                      const epicId =
                        exactPickerId(story.epic_id) ?? exactPickerId(story.epic);
                      if (!epicId) return story.epic || story.epic_id || "—";
                      return (
                        <EntityRefLabel
                          kind="epic"
                          id={epicId}
                          scope={pickerScope}
                          workspaceId={wsId}
                        />
                      );
                    })()}
                  </dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.state)}</dt>
                  <dd className="text-body">{story.state || "—"}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.progress)}</dt>
                  <dd className="text-body">{story.progress}%</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.stateLink)}</dt>
                  <dd className="text-body">{stateSummary}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.iteration)}</dt>
                  <dd className="truncate text-body">{iterationLabel}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.release)}</dt>
                  <dd className="truncate text-body">{releaseLabel}</dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.requirement)}</dt>
                  <dd className="truncate text-body">
                    {trace?.requirement_title || trace?.requirement_id || "—"}
                  </dd>
                </div>
                <div className="flex flex-col gap-0.5">
                  <dt className="text-caption text-muted-foreground">{t(($) => $.reference.baseline)}</dt>
                  <dd className="truncate text-caption">
                    {(() => {
                      const baselineId =
                        trace?.baseline_id || story.baseline_id || "";
                      if (!baselineId) return "—";
                      const resolved = exactPickerId(baselineId);
                      if (!resolved) return baselineId;
                      return (
                        <EntityRefLabel
                          kind="baseline"
                          id={resolved}
                          scope={pickerScope}
                          workspaceId={wsId}
                        />
                      );
                    })()}
                  </dd>
                </div>
                {story.stale && story.stale_reason ? (
                  <div className="flex flex-col gap-0.5 sm:col-span-2">
                    <dt className="text-caption text-muted-foreground">
                      {t(($) => $.reference.staleReason)}
                    </dt>
                    <dd className="text-body">{story.stale_reason}</dd>
                  </div>
                ) : null}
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
                      key={`${ref}-${index}`}
                      className="flex flex-wrap items-center gap-2 rounded-card border border-border p-2"
                    >
                      <EntityRefLabel
                        kind="solution"
                        id={ref}
                        scope={pickerScope}
                        workspaceId={wsId}
                        filters={story.epic_id ? { epicId: story.epic_id } : undefined}
                        className="break-all text-caption"
                      />
                      {story.stale ? (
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
                    <IssueLinkRow link={mainIssue} prefix={issuePrefix} showOpenLabel />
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
                {hasDispatch ? (
                  <div className="flex flex-col gap-1 rounded-card border border-border p-2">
                    <div className="flex flex-wrap items-center gap-2 text-caption">
                      <span className="text-muted-foreground">{t(($) => $.links.assignee)}</span>
                      {dispatchAssignee ? <OwnerLabel owner={dispatchAssignee} /> : "—"}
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
                {subIssues.length > 0 ? (
                  <ul className="flex flex-col gap-2">
                    {subIssues.map((link) => (
                      <IssueLinkRow key={link.id || link.issue_id || ""} link={link} prefix={issuePrefix} />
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
                {runEvidence.length > 0 ? (
                  <ul className="flex flex-col gap-2">
                    {runEvidence.map((run) => {
                      const runIdentifier = run.issue_id
                        ? issueIdentifier(
                            run.issue_id,
                            story.links.find(
                              (link) =>
                                link.kind === "issue" && link.issue_id === run.issue_id,
                            )?.issue_number,
                            issuePrefix,
                          )
                        : "";
                      const runKey = run.run_id || run.id;
                      return (
                        <li
                          key={runKey}
                          className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-2"
                        >
                          <div className="flex min-w-0 flex-col gap-0.5">
                            <span className="truncate text-body font-medium">
                              {run.title || run.run_id || run.id}
                            </span>
                            <span className="truncate text-caption text-muted-foreground">
                              {run.run_id || run.id}
                              {run.status ? ` · ${run.status}` : ""}
                            </span>
                          </div>
                          {run.issue_id && runIdentifier ? (
                            <AppLink
                              href={p.issueDetail(
                                issueRouteRef({
                                  id: run.issue_id,
                                  identifier: runIdentifier || run.issue_id,
                                }),
                              )}
                              className="inline-flex items-center gap-1 text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                            >
                              {t(($) => $.links.openRun)}
                              <ExternalLink className="size-3.5" />
                            </AppLink>
                          ) : null}
                        </li>
                      );
                    })}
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
              {story.missing_evidence.length > 0 ? (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.evidence.missing)}
                  </span>
                  {story.missing_evidence.map((kind) => (
                    <ProofTypeBadge key={kind} type={kind} />
                  ))}
                </div>
              ) : story.evidence.length > 0 ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.evidence.missingNone)}
                </p>
              ) : null}
              {story.evidence.length === 0 ? (
                <p className="text-caption text-muted-foreground">{t(($) => $.evidence.none)}</p>
              ) : (
                <ul className="flex flex-col gap-2">
                  {story.evidence.map((evidence, index) => (
                    <EvidenceRow
                      key={`${evidence.id}-${index}`}
                      evidence={evidence}
                      story={story}
                      prefix={issuePrefix}
                    />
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
        scope={formScope}
      />

      <LinkStoryDialog
        story={story}
        workspaceId={wsId}
        scope={pickerScope}
        mainIssue={mainIssue}
        iterationLink={iterationLink}
        releaseLink={releaseLink}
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
        workspaceId={wsId}
        scope={pickerScope}
        mainIssue={mainIssue}
        subIssues={subIssues}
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
  workspaceId,
  scope,
  mainIssue,
  iterationLink,
  releaseLink,
  open,
  onOpenChange,
  pending,
  error,
  onReload,
  onSubmit,
}: {
  story: Story;
  workspaceId: string;
  scope: PickerScope | null;
  mainIssue: StoryLink | null;
  iterationLink: StoryLink | null;
  releaseLink: StoryLink | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  error?: unknown;
  onReload?: () => void;
  onSubmit: (input: StoryLinkInput) => void;
}) {
  const { t } = useT("collab_t07");
  const [issue, setIssue] = React.useState("");
  const [iteration, setIteration] = React.useState("");
  const [release, setRelease] = React.useState("");
  const [primary, setPrimary] = React.useState(false);
  const [formError, setFormError] = React.useState<string | null>(null);
  const initial = React.useRef({ issue: "", iteration: "", release: "", primary: false });
  const fieldId = React.useId();

  React.useEffect(() => {
    if (!open) return;
    const nextIssue = mainIssue?.issue_id ?? "";
    const nextIteration = iterationLink?.iteration_id ?? "";
    const nextRelease = releaseLink?.release_id ?? "";
    const nextPrimary = !!mainIssue?.primary;
    setIssue(nextIssue);
    setIteration(nextIteration);
    setRelease(nextRelease);
    setPrimary(nextPrimary);
    initial.current = { issue: nextIssue, iteration: nextIteration, release: nextRelease, primary: nextPrimary };
    setFormError(null);
  }, [open, mainIssue, iterationLink, releaseLink, story]);

  function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const issueValue = issue.trim();
    const iterationValue = iteration.trim();
    const releaseValue = release.trim();
    if (primary && !issueValue) {
      setFormError(t(($) => $.linkForm.required));
      return;
    }
    const input: StoryLinkInput = {};
    const issueChanged = issueValue !== initial.current.issue;
    const primaryChanged = primary !== initial.current.primary;
    if (issueChanged) input.issue = issueValue || null;
    if (issueValue && (issueChanged || primaryChanged)) input.primary = primary;
    if (iterationValue !== initial.current.iteration) {
      input.iteration = iterationValue || null;
    }
    if (releaseValue !== initial.current.release) {
      input.release = releaseValue || null;
    }
    if (Object.keys(input).length === 0) {
      setFormError(t(($) => $.linkForm.required));
      return;
    }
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
            <EntityPicker
              id={`${fieldId}-issue`}
              kind="issue"
              workspaceId={workspaceId}
              scope={scope}
              value={singleValue("issue", issue || null)}
              onChange={(next) => setIssue(pickedId(next))}
              placeholder={t(($) => $.linkForm.issuePlaceholder)}
              disabled={pending}
              aria-label={t(($) => $.linkForm.issue)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-iteration`}>{t(($) => $.linkForm.iteration)}</Label>
            <EntityPicker
              id={`${fieldId}-iteration`}
              kind="iteration"
              workspaceId={workspaceId}
              scope={scope}
              value={singleValue("iteration", iteration || null)}
              onChange={(next) => setIteration(pickedId(next))}
              placeholder={t(($) => $.linkForm.iterationPlaceholder)}
              disabled={pending}
              aria-label={t(($) => $.linkForm.iteration)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-release`}>{t(($) => $.linkForm.release)}</Label>
            <EntityPicker
              id={`${fieldId}-release`}
              kind="release"
              workspaceId={workspaceId}
              scope={scope}
              value={singleValue("release", release || null)}
              onChange={(next) => setRelease(pickedId(next))}
              placeholder={t(($) => $.linkForm.releasePlaceholder)}
              disabled={pending}
              aria-label={t(($) => $.linkForm.release)}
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
  workspaceId,
  scope,
  mainIssue,
  subIssues,
  open,
  onOpenChange,
  pending,
  error,
  onReload,
  onSubmit,
}: {
  story: Story;
  workspaceId: string;
  scope: PickerScope | null;
  mainIssue: StoryLink | null;
  subIssues: StoryLink[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  error?: unknown;
  onReload?: () => void;
  onSubmit: (input: StoryDispatchInput) => void;
}) {
  const { t } = useT("collab_t07");
  const [assignee, setAssignee] = React.useState<Receiver | null>(null);
  const [stage, setStage] = React.useState("");
  const [issue, setIssue] = React.useState("");
  const [subIssueLines, setSubIssueLines] = React.useState("");
  const [formError, setFormError] = React.useState<string | null>(null);
  const initial = React.useRef({ issue: "", subIssues: "" });
  const fieldId = React.useId();

  React.useEffect(() => {
    if (!open) return;
    const nextIssue = mainIssue?.issue_id ?? "";
    const nextSubIssues = subIssues
      .map((link) => link.issue_id)
      .filter((id): id is string => !!id)
      .join("\n");
    setAssignee(
      story.dispatch.assignee_id
        ? {
            kind: story.dispatch.assignee_type === "user" ? "user" : "agent",
            id: story.dispatch.assignee_id,
          }
        : null,
    );
    setStage(story.dispatch.stage ?? "");
    setIssue(nextIssue);
    setSubIssueLines(nextSubIssues);
    initial.current = { issue: nextIssue, subIssues: nextSubIssues };
    setFormError(null);
  }, [open, story, mainIssue, subIssues]);

  function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!assignee?.id || !stage.trim()) {
      setFormError(t(($) => $.dispatchForm.required));
      return;
    }
    const issueValue = issue.trim();
    const subIssueIds = subIssueLines
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter((line) => line.length > 0);
    const input: StoryDispatchInput = {
      assignee: {
        kind: assignee.kind,
        id: assignee.id,
      },
      stage: stage.trim(),
    };
    if (issueValue && issueValue !== initial.current.issue) input.issue = issueValue;
    if (subIssueIds.join("\n") !== initial.current.subIssues && subIssueIds.length > 0) {
      input.sub_issues = subIssueIds;
    }
    setFormError(null);
    onSubmit(input);
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
      <DialogContent className="max-h-[85%] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t(($) => $.dispatchForm.title)}</DialogTitle>
          <DialogDescription>{t(($) => $.dispatchForm.desc)}</DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-3" onSubmit={handleSubmit} noValidate>
          {error ? <CollabErrorNotice error={error} onRetry={onReload} /> : null}
          {formError ? <p className="text-caption text-destructive" role="alert">{formError}</p> : null}
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-assignee`}>{t(($) => $.dispatchForm.assignee)}</Label>
            <ActorPicker
              id={`${fieldId}-assignee`}
              value={assignee}
              onChange={setAssignee}
              disabled={pending}
              allowClear
              placeholder={t(($) => $.actorPicker.placeholder)}
              aria-label={t(($) => $.dispatchForm.assignee)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-stage`}>{t(($) => $.dispatchForm.stage)}</Label>
            <OpenCombobox
              id={`${fieldId}-stage`}
              value={stage}
              onChange={(next) =>
                setStage(Array.isArray(next) ? next[0] ?? "" : next)
              }
              options={stage.trim() ? [stage.trim()] : []}
              placeholder={t(($) => $.dispatchForm.stagePlaceholder)}
              disabled={pending}
              aria-label={t(($) => $.dispatchForm.stage)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-issue`}>{t(($) => $.dispatchForm.mainIssue)}</Label>
            <EntityPicker
              id={`${fieldId}-issue`}
              kind="issue"
              workspaceId={workspaceId}
              scope={scope}
              value={singleValue("issue", issue || null)}
              onChange={(next) => setIssue(pickedId(next))}
              placeholder={t(($) => $.dispatchForm.mainIssuePlaceholder)}
              disabled={pending}
              clearable={!mainIssue}
              aria-label={t(($) => $.dispatchForm.mainIssue)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${fieldId}-sub-issues`}>{t(($) => $.dispatchForm.subIssues)}</Label>
            <EntityPicker
              id={`${fieldId}-sub-issues`}
              kind="issue"
              workspaceId={workspaceId}
              scope={scope}
              multiple
              value={multiValue(
                "issue",
                subIssueLines
                  .split(/\r?\n/)
                  .map((line) => line.trim())
                  .filter((line) => line.length > 0),
              )}
              onChange={(next) => setSubIssueLines(pickedIds(next).join("\n"))}
              placeholder={t(($) => $.dispatchForm.subIssuesPlaceholder)}
              disabled={pending}
              aria-label={t(($) => $.dispatchForm.subIssues)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.dispatchForm.subIssuesHint)}
            </p>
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
