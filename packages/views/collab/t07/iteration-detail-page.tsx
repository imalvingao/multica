"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  executionIterationListOptions,
  executionReleaseListOptions,
  findRuntimeItem,
  isNotFoundOrHidden,
  isScopeChangeLocked,
  iterationDetailOptions,
  iterationTransitions,
  toDatetimeLocal,
  useTransitionIteration,
  useUpdateIteration,
  validateIterationEdit,
  type FieldErrors,
  type Iteration,
  type IterationStatus,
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
  IterationStateBadge,
  LoadingRows,
  PermissionHint,
  ScopeSummary,
  SourceBadge,
  SyncStatusBadge,
  formatDateTime,
} from "./components/common";
import { IterationExecutionCard } from "./components/execution";
import { FormErrorsSummary, FormField } from "./components/form";
import { RequirementIdsEditor } from "./components/requirement-ids-editor";
import { ScopeSelector } from "./components/scope-selector";
import { TransitionPanel } from "./components/transition-panel";
import { EntityRefLabel, pickerScopeFromCollab } from "../pickers";

function iterationTargetLabel(t: ReturnType<typeof useT<"collab_t07">>["t"], to: IterationStatus): string {
  switch (to) {
    case "plan":
      return t(($) => $.iterations.state.plan);
    case "in_progress":
      return t(($) => $.iterations.state.in_progress);
    case "completed":
      return t(($) => $.iterations.state.completed);
    case "cancelled":
      return t(($) => $.iterations.state.cancelled);
  }
}

/**
 * Iteration detail (REQ P2-IV-01 / P2-IV-06): read-only metadata, edit form
 * with sync-locked scope, and state transitions including reason-gated reopen.
 */
export function IterationDetailPage({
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
  const query = useQuery(iterationDetailOptions(ctx.tenantId, id));
  const loadedScope = query.data?.data?.scope ?? null;
  const executionIterations = useQuery(
    executionIterationListOptions(ctx.tenantId, loadedScope, { includeArchived: true }),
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
      <CollabPageShell title={t(($) => $.iterations.detail.title)} paths={paths} active="detail">
        <LoadingRows rows={5} />
      </CollabPageShell>
    );
  }

  if (query.error) {
    if (isNotFoundOrHidden(query.error)) {
      return (
        <CollabPageShell title={t(($) => $.iterations.detail.not_found)} paths={paths} active="detail">
          <div className="flex flex-col items-start gap-2 rounded-lg border border-dashed border-border p-6">
            <p className="text-body">{t(($) => $.iterations.detail.not_found_hint)}</p>
            <Button
              variant="outline"
              render={<AppLink href={paths.iterations()} />}
              nativeButton={false}
            >
              {t(($) => $.common.back_to_list)}
            </Button>
          </div>
        </CollabPageShell>
      );
    }
    return (
      <CollabPageShell title={t(($) => $.iterations.detail.title)} paths={paths} active="detail">
        <ErrorAlert error={query.error} onRetry={() => void query.refetch()} />
      </CollabPageShell>
    );
  }

  const iteration = query.data?.data;
  if (!iteration) return null;
  const pickerScope = pickerScopeFromCollab(iteration.scope);
  const allowedActions = query.data?.allowed_actions ?? [];
  const canUpdate = allowedActions.includes("update");
  const canTransition = allowedActions.includes("transition");

  return (
    <CollabPageShell
      title={iteration.name}
      subtitle={t(($) => $.iterations.subtitle)}
      paths={paths}
      active="detail"
      actions={
        <Button
          variant="outline"
          render={<AppLink href={paths.iterations()} />}
          nativeButton={false}
        >
          {t(($) => $.common.back_to_list)}
        </Button>
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <IterationStateBadge state={iteration.state} />
        <SyncStatusBadge status={iteration.sync_status} />
        <SourceBadge source={iteration.source} />
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.iterations.detail.overview)}</CardTitle>
        </CardHeader>
        <CardContent>
          <dl className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
            <DetailField label={t(($) => $.iterations.fields.name)}>{iteration.name}</DetailField>
            <DetailField label={t(($) => $.iterations.fields.goal)}>
              {iteration.goal ? (
                <span className="whitespace-pre-wrap" data-testid="iteration-goal-value">{iteration.goal}</span>
              ) : (
                t(($) => $.common.not_set)
              )}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.requirement_ids)}>
              {iteration.requirement_ids.length === 0 ? (
                <span className="text-muted-foreground">{t(($) => $.iterations.requirements_empty)}</span>
              ) : (
                <ul className="flex flex-col gap-1">
                  {iteration.requirement_ids.map((reqId) => (
                    <li key={reqId} className="text-caption break-all" data-testid={`iteration-requirement-${reqId}`}>
                      <EntityRefLabel
                        kind="requirement"
                        id={reqId}
                        scope={pickerScope}
                        workspaceId={iteration.scope.workspace_id ?? undefined}
                      />
                    </li>
                  ))}
                </ul>
              )}
              <p
                className="pt-1 text-caption text-muted-foreground"
                data-testid="iteration-requirements-filter-hint"
              >
                {t(($) => $.iterations.requirements_filter_hint)}
              </p>
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.state)}>
              <IterationStateBadge state={iteration.state} />
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.scope)}>
              <ScopeSummary scope={iteration.scope} />
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.start_at)}>
              {formatDateTime(iteration.start_at)}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.end_at)}>
              {formatDateTime(iteration.end_at)}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.period)}>
              {t(($) => $.iterations.days, {
                count: Math.max(
                  1,
                  Math.round(
                    (Date.parse(iteration.end_at) - Date.parse(iteration.start_at)) / 86_400_000,
                  ),
                ),
              })}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.source)}>
              <SourceBadge source={iteration.source} />
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.source_version)}>
              {iteration.source_version}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.rev)}>{iteration.rev}</DetailField>
            <DetailField label={t(($) => $.iterations.fields.sync_status)}>
              <SyncStatusBadge status={iteration.sync_status} />
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.synced_at)}>
              {iteration.synced_at ? formatDateTime(iteration.synced_at) : t(($) => $.common.not_set)}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.created_by)} mono>
              {iteration.created_by}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.created_at)}>
              {formatDateTime(iteration.created_at)}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.updated_at)}>
              {formatDateTime(iteration.updated_at)}
            </DetailField>
            <DetailField label={t(($) => $.iterations.fields.id)} mono>
              {iteration.id}
            </DetailField>
          </dl>
        </CardContent>
      </Card>

      <Card>
        <CardContent className="pt-6">
          <IterationExecutionCard
            iteration={iteration}
            runtime={findRuntimeItem(executionIterations.data?.items, iteration.id)}
            releases={executionReleases.data?.items ?? []}
            loading={executionIterations.isLoading || executionReleases.isLoading}
            error={executionIterations.isError || executionReleases.isError}
            onRetry={() => {
              void executionIterations.refetch();
              void executionReleases.refetch();
            }}
            paths={paths}
          />
        </CardContent>
      </Card>

      {canTransition ? (
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.iterations.transitions.title)}</CardTitle>
          </CardHeader>
          <CardContent>
            <IterationTransitionSection iteration={iteration} tenantId={ctx.tenantId} />
          </CardContent>
        </Card>
      ) : null}

      {canUpdate ? (
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.iterations.edit.title)}</CardTitle>
          </CardHeader>
          <CardContent>
            <IterationEditForm key={iteration.rev} iteration={iteration} tenantId={ctx.tenantId} />
          </CardContent>
        </Card>
      ) : null}
    </CollabPageShell>
  );
}

function IterationTransitionSection({ iteration, tenantId }: { iteration: Iteration; tenantId: string }) {
  const { t } = useT("collab_t07");
  const ctx = useCollabPageContext(tenantId);
  const transition = useTransitionIteration(ctx.tenantId);
  const options = iterationTransitions(iteration.state);
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-2">
        <span className="text-caption text-muted-foreground">{t(($) => $.iterations.transitions.current)}</span>
        <IterationStateBadge state={iteration.state} />
      </div>
      <TransitionPanel
        options={options}
        targetLabels={(to) => iterationTargetLabel(t, to)}
        reopenHint={t(($) => $.permission.reopen_hint)}
        pending={transition.isPending}
        error={transition.error}
        onApply={(to, reason) => {
          transition.mutate({
            id: iteration.id,
            rev: iteration.rev,
            input: reason ? { to, reason } : { to },
          });
        }}
      />
    </div>
  );
}

function IterationEditForm({ iteration, tenantId }: { iteration: Iteration; tenantId: string }) {
  const { t } = useT("collab_t07");
  const ctx = useCollabPageContext(tenantId);
  const update = useUpdateIteration(ctx.tenantId);
  const [draft, setDraft] = useState<ScopeDraft>(scopeDraftFromScope(iteration.scope));
  const [name, setName] = useState(iteration.name);
  const [goal, setGoal] = useState(iteration.goal);
  const [requirementIds, setRequirementIds] = useState<string[]>(iteration.requirement_ids);
  const [startAtLocal, setStartAtLocal] = useState(toDatetimeLocal(iteration.start_at));
  const [endAtLocal, setEndAtLocal] = useState(toDatetimeLocal(iteration.end_at));
  const [errors, setErrors] = useState<FieldErrors>({});
  const locked = isScopeChangeLocked(iteration);

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    const result = validateIterationEdit(iteration, {
      scope: scopeDraftToScope(draft),
      name,
      goal,
      requirementIds,
      startAtLocal,
      endAtLocal,
    });
    setErrors(result.errors);
    if (!result.patch) return;
    try {
      await update.mutateAsync({ id: iteration.id, rev: iteration.rev, input: result.patch });
    } catch {
      // Mutation error is rendered from `update.error`.
    }
  }

  return (
    <form className="flex flex-col gap-4" onSubmit={handleSubmit} noValidate>
      <ScopeSelector
        draft={draft}
        onChange={setDraft}
        tenantId={ctx.tenantId}
        workspaces={ctx.workspaces}
        locked={locked}
      />
      {errors.scope ? (
        <p className="text-caption text-destructive" role="alert">
          {t(($) => $.scope.invalid)}
        </p>
      ) : null}
      <FormField id="iteration-edit-name" label={t(($) => $.iterations.fields.name)} error={errors.name}>
        <Input
          id="iteration-edit-name"
          value={name}
          aria-invalid={errors.name ? true : undefined}
          onChange={(event) => setName(event.target.value)}
        />
      </FormField>
      <FormField
        id="iteration-edit-goal"
        label={t(($) => $.iterations.fields.goal)}
        error={errors.goal}
        hint={t(($) => $.iterations.goal_hint)}
      >
        <Textarea
          id="iteration-edit-goal"
          value={goal}
          aria-invalid={errors.goal ? true : undefined}
          data-testid="iteration-edit-goal-input"
          onChange={(event) => setGoal(event.target.value)}
        />
      </FormField>
      <RequirementIdsEditor
        rows={requirementIds}
        onChange={setRequirementIds}
        errors={errors}
        disabled={update.isPending}
        scope={scopeDraftToScope(draft)}
      />
      <p className="text-caption text-muted-foreground">{t(($) => $.iterations.requirements_filter_hint)}</p>
      <div className="grid gap-4 md:grid-cols-2">
        <FormField
          id="iteration-edit-start-at"
          label={t(($) => $.iterations.fields.start_at)}
          error={errors.start_at}
        >
          <Input
            id="iteration-edit-start-at"
            type="datetime-local"
            value={startAtLocal}
            aria-invalid={errors.start_at ? true : undefined}
            onChange={(event) => setStartAtLocal(event.target.value)}
          />
        </FormField>
        <FormField
          id="iteration-edit-end-at"
          label={t(($) => $.iterations.fields.end_at)}
          error={errors.end_at}
        >
          <Input
            id="iteration-edit-end-at"
            type="datetime-local"
            value={endAtLocal}
            aria-invalid={errors.end_at ? true : undefined}
            onChange={(event) => setEndAtLocal(event.target.value)}
          />
        </FormField>
      </div>
      <FormErrorsSummary errors={errors} />
      {locked ? null : <PermissionHint>{t(($) => $.permission.scope_change_hint)}</PermissionHint>}
      {update.error ? <ErrorAlert error={update.error} /> : null}
      <div>
        <Button type="submit" disabled={update.isPending} data-testid="save-iteration">
          {t(($) => $.iterations.edit.submit)}
        </Button>
      </div>
    </form>
  );
}
