"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  evaluateReleaseMergeGate,
  executionReleaseListOptions,
  findRuntimeItem,
  isNotFoundOrHidden,
  isScopeChangeLocked,
  releaseDetailOptions,
  releaseParentOptionsOptions,
  releaseTransitions,
  toReleaseFormValues,
  useTransitionRelease,
  useUpdateRelease,
  validateReleaseEdit,
  type FieldErrors,
  type Release,
  type ReleaseContentKind,
  type ReleaseContentRow,
  type ReleaseMergeGate,
  type ReleaseStatus,
} from "@multica/core/collab/t07";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import type { CollabPaths } from "./paths";
import {
  scopeDraftFromScope,
  scopeDraftToScope,
  useCollabPageContext,
  type ScopeDraft,
} from "./context";
import {
  CollabPageShell,
  DetailField,
  ErrorAlert,
  LoadingRows,
  PermissionHint,
  ReleaseKindBadge,
  ReleaseStateBadge,
  ScopeSummary,
  SourceBadge,
  SyncStatusBadge,
  formatDateTime,
} from "./components/common";
import { ContentRefsEditor } from "./components/content-refs-editor";
import { CloseGateNotice, ReleaseExecutionCard } from "./components/execution";
import { FormErrorsSummary, FormField } from "./components/form";
import {
  loadReleaseParentPage,
  releaseParentText,
  resolveReleaseParent,
  resolveReleaseParentOption,
} from "./components/release-parent";
import { ScopeSelector } from "./components/scope-selector";
import { EntityPicker, EntityRefLabel, pickedId, pickerScopeFromCollab, singleValue } from "../pickers";
import { pickerSourceFingerprint } from "../pickers/fingerprint";
import { TransitionPanel } from "./components/transition-panel";

function releaseTargetLabel(t: ReturnType<typeof useT<"collab_t07">>["t"], to: ReleaseStatus): string {
  switch (to) {
    case "plan":
      return t(($) => $.releases.state.plan);
    case "in_development":
      return t(($) => $.releases.state.in_development);
    case "pending_publish":
      return t(($) => $.releases.state.pending_publish);
    case "published":
      return t(($) => $.releases.state.published);
    case "closed":
      return t(($) => $.releases.state.closed);
    case "cancelled":
      return t(($) => $.releases.state.cancelled);
  }
}

function contentKindLabel(t: ReturnType<typeof useT<"collab_t07">>["t"], kind: ReleaseContentKind): string {
  switch (kind) {
    case "baseline":
      return t(($) => $.releases.content_kind.baseline);
    case "change":
      return t(($) => $.releases.content_kind.change);
    case "story":
      return t(($) => $.releases.content_kind.story);
    case "fix":
      return t(($) => $.releases.content_kind.fix);
    case "iteration":
      return t(($) => $.releases.content_kind.iteration);
  }
}

/** Release detail (REQ P2-IV-02 / P2-IV-06): metadata, content, transitions, edit. */
export function ReleaseDetailPage({
  id,
  paths: pathsProp,
  tenantId: tenantIdProp,
}: {
  id: string;
  paths?: CollabPaths;
  tenantId?: string;
}) {
  const { t } = useT("collab_t07");
  const ctx = useCollabPageContext(tenantIdProp, pathsProp);
  const query = useQuery(releaseDetailOptions(ctx.tenantId, id));
  const loadedScope = query.data?.data?.scope ?? null;
  const parentQuery = useQuery(
    releaseParentOptionsOptions(ctx.tenantId, loadedScope),
  );
  const executionReleases = useQuery(
    executionReleaseListOptions(ctx.tenantId, loadedScope, { includeArchived: true }),
  );
  const paths = ctx.paths;

  if (!paths) {
    return (
      <div className="mx-auto w-full max-w-6xl px-4 py-6">
        <p className="text-body text-muted-foreground">{t(($) => $.shell.workspace_only)}</p>
      </div>
    );
  }

  if (query.isLoading) {
    return (
      <CollabPageShell title={t(($) => $.releases.detail.title)} paths={paths} active="detail">
        <LoadingRows rows={5} />
      </CollabPageShell>
    );
  }

  if (query.error) {
    if (isNotFoundOrHidden(query.error)) {
      return (
        <CollabPageShell title={t(($) => $.releases.detail.not_found)} paths={paths} active="detail">
          <div className="flex flex-col items-start gap-2 rounded-lg border border-dashed border-border p-6">
            <p className="text-body">{t(($) => $.releases.detail.not_found_hint)}</p>
            <Button
              variant="outline"
              render={<AppLink href={paths.releases()} />}
              nativeButton={false}
            >
              {t(($) => $.common.back_to_list)}
            </Button>
          </div>
        </CollabPageShell>
      );
    }
    return (
      <CollabPageShell title={t(($) => $.releases.detail.title)} paths={paths} active="detail">
        <ErrorAlert error={query.error} onRetry={() => void query.refetch()} />
      </CollabPageShell>
    );
  }

  const release = query.data?.data;
  if (!release) return null;
  const releasePickerScope = pickerScopeFromCollab(release.scope);
  // The server returns allowed_actions on every detail envelope; hide edit and
  // transition surfaces the caller cannot use.
  const allowedActions = query.data?.allowed_actions ?? [];
  const canUpdate = allowedActions.includes("update");
  const canTransition = allowedActions.includes("transition");
  const executionItems = executionReleases.data?.items ?? [];
  const runtime = findRuntimeItem(executionItems, release.id);
  // Review R-2: the current release detail is authoritative for must_merge,
  // main and source_version; the projection supplies freshness and evidence.
  const mergeGate = evaluateReleaseMergeGate(release, runtime);
  const parentDisplay = resolveReleaseParent({
    parent: release.parent,
    releaseKind: release.kind,
    options: parentQuery.data?.items ?? [],
    loading: parentQuery.isLoading,
    loaded: parentQuery.isSuccess,
    selfId: release.id,
  });

  return (
    <CollabPageShell
      title={`${release.number}`}
      subtitle={t(($) => $.releases.subtitle)}
      paths={paths}
      active="detail"
      actions={
        <Button
          variant="outline"
          render={<AppLink href={paths.releases()} />}
          nativeButton={false}
        >
          {t(($) => $.common.back_to_list)}
        </Button>
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <ReleaseKindBadge kind={release.kind} />
        <ReleaseStateBadge state={release.state} />
        <SyncStatusBadge status={release.sync_status} />
        <SourceBadge source={release.source} />
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.releases.detail.overview)}</CardTitle>
        </CardHeader>
        <CardContent>
          <dl className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
            <DetailField label={t(($) => $.releases.fields.number)}>{release.number}</DetailField>
            <DetailField label={t(($) => $.releases.fields.name)}>
              {release.name || t(($) => $.common.not_set)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.kind)}>
              <ReleaseKindBadge kind={release.kind} />
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.state)}>
              <ReleaseStateBadge state={release.state} />
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.parent)}>
              <span data-testid="release-parent-value">{releaseParentText(t, parentDisplay)}</span>
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.main)} mono>
              {release.main}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.target)} mono>
              {release.target}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.must_merge)}>
              {release.must_merge ? t(($) => $.common.yes) : t(($) => $.common.no)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.scope)}>
              <ScopeSummary scope={release.scope} />
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.published_at)}>
              {release.published_at ? formatDateTime(release.published_at) : t(($) => $.common.not_set)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.closed_at)}>
              {release.closed_at ? formatDateTime(release.closed_at) : t(($) => $.common.not_set)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.source)}>
              <SourceBadge source={release.source} />
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.source_version)}>
              {release.source_version}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.rev)}>{release.rev}</DetailField>
            <DetailField label={t(($) => $.releases.fields.sync_status)}>
              <SyncStatusBadge status={release.sync_status} />
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.synced_at)}>
              {release.synced_at ? formatDateTime(release.synced_at) : t(($) => $.common.not_set)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.created_by)} mono>
              {release.created_by}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.created_at)}>
              {formatDateTime(release.created_at)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.updated_at)}>
              {formatDateTime(release.updated_at)}
            </DetailField>
            <DetailField label={t(($) => $.releases.fields.id)} mono>
              {release.id}
            </DetailField>
          </dl>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.releases.detail.content)}</CardTitle>
        </CardHeader>
        <CardContent>
          {release.content.length === 0 ? (
            <p className="text-body text-muted-foreground">{t(($) => $.releases.content_empty)}</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {release.content.map((ref) => {
                const pickerKind =
                  ref.kind === "fix" ? null : ref.kind;
                return (
                  <li key={`${ref.kind}:${ref.id}`} className="flex flex-wrap items-center gap-2" data-testid={`release-content-${ref.kind}-${ref.id}`}>
                    <Badge variant="outline">{contentKindLabel(t, ref.kind)}</Badge>
                    {pickerKind ? (
                      <EntityRefLabel
                        kind={pickerKind}
                        id={ref.id}
                        scope={releasePickerScope}
                        workspaceId={release.scope.workspace_id ?? undefined}
                        className="break-all text-caption"
                      />
                    ) : (
                      <>
                        <span className="font-mono text-caption" title={ref.id}>
                          {ref.id.slice(0, 8)}
                        </span>
                        <span className="text-caption text-muted-foreground">
                          {t(($) => $.releases.content_fix_unavailable)}
                        </span>
                      </>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
          <p
            className="pt-2 text-caption text-muted-foreground"
            data-testid="release-references-filter-hint"
          >
            {t(($) => $.releases.references_filter_hint)}
          </p>
        </CardContent>
      </Card>

      <Card>
        <CardContent className="pt-6">
          <ReleaseExecutionCard
            tenantId={ctx.tenantId}
            release={release}
            runtime={runtime}
            allReleases={executionItems}
            loading={executionReleases.isLoading}
            error={executionReleases.isError}
            onRetry={() => void executionReleases.refetch()}
            paths={paths}
            canEdit={canUpdate}
          />
        </CardContent>
      </Card>

      {canTransition ? (
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.releases.transitions.title)}</CardTitle>
          </CardHeader>
          <CardContent>
            <ReleaseTransitionSection
              release={release}
              tenantId={ctx.tenantId}
              mergeGate={mergeGate}
              onRetry={() => void executionReleases.refetch()}
            />
          </CardContent>
        </Card>
      ) : null}

      {canUpdate ? (
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.releases.edit.title)}</CardTitle>
          </CardHeader>
          <CardContent>
            <ReleaseEditForm key={release.rev} release={release} tenantId={ctx.tenantId} />
          </CardContent>
        </Card>
      ) : null}
    </CollabPageShell>
  );
}

function ReleaseTransitionSection({
  release,
  tenantId,
  mergeGate,
  onRetry,
}: {
  release: Release;
  tenantId: string;
  mergeGate: ReleaseMergeGate;
  onRetry: () => void;
}) {
  const { t } = useT("collab_t07");
  const ctx = useCollabPageContext(tenantId);
  const transition = useTransitionRelease(ctx.tenantId);
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-2">
        <span className="text-caption text-muted-foreground">{t(($) => $.releases.transitions.current)}</span>
        <ReleaseStateBadge state={release.state} />
      </div>
      <TransitionPanel
        options={releaseTransitions(release.state)}
        targetLabels={(to) => releaseTargetLabel(t, to)}
        pending={transition.isPending}
        error={transition.error}
        guard={(to) =>
          to === "closed"
            ? {
                content: <CloseGateNotice gate={mergeGate} onRetry={onRetry} />,
                blocked: !mergeGate.canClose,
              }
            : null
        }
        onApply={(to, reason) => {
          transition.mutate({
            id: release.id,
            rev: release.rev,
            input: reason ? { to, reason } : { to },
          });
        }}
      />
    </div>
  );
}

function ReleaseEditForm({ release, tenantId }: { release: Release; tenantId: string }) {
  const { t } = useT("collab_t07");
  const ctx = useCollabPageContext(tenantId);
  const update = useUpdateRelease(ctx.tenantId);
  const initial = toReleaseFormValues(release);
  const [scopeDraft, setScopeDraft] = useState<ScopeDraft>(scopeDraftFromScope(release.scope));
  const [number, setNumber] = useState(initial.number);
  const [name, setName] = useState(initial.name);
  const [parent, setParent] = useState(initial.parent);
  const [main, setMain] = useState(initial.main);
  const [target, setTarget] = useState(initial.target);
  const [mustMerge, setMustMerge] = useState(initial.mustMerge);
  const [content, setContent] = useState<ReleaseContentRow[]>(initial.content);
  const [errors, setErrors] = useState<FieldErrors>({});
  const locked = isScopeChangeLocked(release);
  const targetScope = scopeDraftToScope(scopeDraft);

  // Parent candidates follow the currently selected edit scope (which starts
  // as the release scope and is locked after sync).
  const { data: parentPage, isLoading: parentsLoading } = useQuery(
    releaseParentOptionsOptions(ctx.tenantId, targetScope),
  );
  const parentOptions = (parentPage?.items ?? []).filter((item) => item.id !== release.id);
  const pickerScope = pickerScopeFromCollab(targetScope);

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    const result = validateReleaseEdit(release, {
      scope: scopeDraftToScope(scopeDraft),
      number,
      name,
      kind: release.kind,
      parent,
      main,
      target,
      mustMerge,
      content,
    });
    setErrors(result.errors);
    if (!result.patch) return;
    try {
      await update.mutateAsync({ id: release.id, rev: release.rev, input: result.patch });
    } catch {
      // Mutation error is rendered from `update.error`.
    }
  }

  return (
    <form className="flex flex-col gap-4" onSubmit={handleSubmit} noValidate>
      <ScopeSelector
        draft={scopeDraft}
        onChange={setScopeDraft}
        tenantId={ctx.tenantId}
        workspaces={ctx.workspaces}
        locked={locked}
      />
      {errors.scope ? (
        <p className="text-caption text-destructive" role="alert">
          {t(($) => $.scope.invalid)}
        </p>
      ) : null}

      <div className="grid gap-4 md:grid-cols-2">
        <FormField id="release-edit-number" label={t(($) => $.releases.fields.number)} error={errors.number}>
          <Input
            id="release-edit-number"
            value={number}
            aria-invalid={errors.number ? true : undefined}
            onChange={(event) => setNumber(event.target.value)}
          />
        </FormField>

        <FormField
          id="release-edit-name"
          label={t(($) => $.releases.fields.name)}
          error={errors.name}
          hint={t(($) => $.releases.name_hint)}
        >
          <Input
            id="release-edit-name"
            value={name}
            aria-invalid={errors.name ? true : undefined}
            onChange={(event) => setName(event.target.value)}
          />
        </FormField>

        <FormField
          id="release-edit-parent"
          label={t(($) => $.releases.fields.parent)}
          error={errors.parent}
          hint={t(($) => $.releases.parent_hint)}
        >
          <EntityPicker
            id="release-edit-parent"
            kind="release"
            scope={pickerScope}
            filters={{ excludeIds: [release.id] }}
            value={singleValue("release", parent)}
            onChange={(next) => setParent(pickedId(next))}
            load={(input) =>
              parentsLoading && !(input.q ?? "").trim()
                ? Promise.resolve({ items: [], nextCursor: null })
                : loadReleaseParentPage(parentOptions, input)
            }
            resolve={(id) => resolveReleaseParentOption(parentOptions, pickerScope, id)}
            cacheKey={pickerSourceFingerprint(`parents:${parentsLoading ? "loading" : "ready"}`, parentOptions)}
            clearable={!release.parent}
            placeholder={
              release.kind === "major"
                ? t(($) => $.releases.parent_none)
                : t(($) => $.releases.parent_hidden)
            }
            aria-label={t(($) => $.releases.fields.parent)}
            data-testid="release-edit-parent-select"
          />
        </FormField>

        <FormField id="release-edit-main" label={t(($) => $.releases.fields.main)} error={errors.main}>
          <Input
            id="release-edit-main"
            value={main}
            aria-invalid={errors.main ? true : undefined}
            onChange={(event) => setMain(event.target.value)}
          />
        </FormField>
        <FormField id="release-edit-target" label={t(($) => $.releases.fields.target)} error={errors.target}>
          <Input
            id="release-edit-target"
            value={target}
            aria-invalid={errors.target ? true : undefined}
            onChange={(event) => setTarget(event.target.value)}
          />
        </FormField>

        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-2">
            <Switch
              id="release-edit-must-merge"
              checked={mustMerge}
              onCheckedChange={(checked) => setMustMerge(Boolean(checked))}
              aria-label={t(($) => $.releases.fields.must_merge)}
            />
            <Label htmlFor="release-edit-must-merge">{t(($) => $.releases.fields.must_merge)}</Label>
          </div>
          <p className="text-caption text-muted-foreground">{t(($) => $.releases.must_merge_hint)}</p>
        </div>
      </div>

      <ContentRefsEditor
        rows={content}
        onChange={setContent}
        errors={errors}
        disabled={update.isPending}
        scope={targetScope}
      />
      <p className="text-caption text-muted-foreground">{t(($) => $.releases.references_filter_hint)}</p>

      <FormErrorsSummary errors={errors} />
      {locked ? null : <PermissionHint>{t(($) => $.permission.scope_change_hint)}</PermissionHint>}
      {update.error ? <ErrorAlert error={update.error} /> : null}

      <div>
        <Button type="submit" disabled={update.isPending} data-testid="save-release">
          {t(($) => $.releases.edit.submit)}
        </Button>
      </div>
    </form>
  );
}
