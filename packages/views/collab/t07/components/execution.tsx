"use client";

import { useState } from "react";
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
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  ACCEPTANCE_RESULTS,
  COLLAB_PROOF_TYPES,
  MERGE_BACK_STATUSES,
  childReleases,
  findRuntimeItem,
  mergeBackComplete,
  mergeBackFormValues,
  releasesForIteration,
  useMergeRelease,
  validateMergeBackForm,
  type AcceptanceResult,
  type ExecutionIterationItem,
  type ExecutionReleaseItem,
  type MergeBack,
  type MergeBackFieldErrors,
  type MergeBackFormValues,
  type MergeBackStatus,
  type Release,
  type ReleaseMergeGate,
} from "@multica/core/collab/t07";
import { AppLink } from "../../../navigation";
import { useT } from "../../../i18n";
import type { CollabPaths } from "../paths";
import {
  DetailField,
  ErrorAlert,
  type CollabT,
  LoadingRows,
  ReleaseKindBadge,
  ReleaseStateBadge,
  formatDateTime,
} from "./common";
import { releaseOptionLabel } from "./release-parent";

export function MasterReadOnlyBadge({ testId }: { testId?: string }) {
  const { t } = useT("collab_t07");
  return (
    <Badge variant="outline" data-testid={testId}>
      {t(($) => $.execution.master_readonly_badge)}
    </Badge>
  );
}

function acceptanceLabel(t: CollabT, result: AcceptanceResult): string {
  switch (result) {
    case "pending":
      return t(($) => $.execution.release.acceptance_result_value.pending);
    case "passed":
      return t(($) => $.execution.release.acceptance_result_value.passed);
    case "returned":
      return t(($) => $.execution.release.acceptance_result_value.returned);
    case "rejected":
      return t(($) => $.execution.release.acceptance_result_value.rejected);
    case "exempt":
      return t(($) => $.execution.release.acceptance_result_value.exempt);
  }
}

export function AcceptanceResultBadge({ result }: { result: string }) {
  const { t } = useT("collab_t07");
  const normalized = (ACCEPTANCE_RESULTS as readonly string[]).includes(result)
    ? (result as AcceptanceResult)
    : "pending";
  const variant =
    normalized === "passed" || normalized === "exempt"
      ? "success"
      : normalized === "rejected"
        ? "destructive"
        : normalized === "returned"
          ? "warning"
          : "neutral";
  return (
    <Badge variant={variant} data-testid="acceptance-result-badge">
      {acceptanceLabel(t, normalized)}
    </Badge>
  );
}

export function mergeBackStatusLabel(t: CollabT, status: MergeBackStatus): string {
  switch (status) {
    case "pending":
      return t(($) => $.execution.release.merge_back.status_value.pending);
    case "merged":
      return t(($) => $.execution.release.merge_back.status_value.merged);
    case "verified":
      return t(($) => $.execution.release.merge_back.status_value.verified);
  }
}

export function MergeBackStatusBadge({ status }: { status: string }) {
  const { t } = useT("collab_t07");
  const normalized = (MERGE_BACK_STATUSES as readonly string[]).includes(status)
    ? (status as MergeBackStatus)
    : "pending";
  const variant =
    normalized === "verified" ? "success" : normalized === "merged" ? "info" : "warning";
  return (
    <Badge variant={variant} data-testid="merge-back-status-badge">
      {mergeBackStatusLabel(t, normalized)}
    </Badge>
  );
}

function proofTypeLabel(t: CollabT, type: string): string {
  switch (type) {
    case "file":
      return t(($) => $.proofType.file);
    case "link":
      return t(($) => $.proofType.link);
    case "text":
      return t(($) => $.proofType.text);
    case "commit":
      return t(($) => $.proofType.commit);
    case "pr":
      return t(($) => $.proofType.pr);
    case "test":
      return t(($) => $.proofType.test);
    case "run":
      return t(($) => $.proofType.run);
    default:
      return type;
  }
}

function mergeErrorText(t: CollabT, code: string): string {
  switch (code) {
    case "required":
      return t(($) => $.form_errors.required);
    case "too_long":
      return t(($) => $.form_errors.too_long);
    case "invalid_uuid":
      return t(($) => $.form_errors.invalid_uuid);
    case "invalid_commit":
      return t(($) => $.execution.errors.invalid_commit);
    case "invalid_status":
      return t(($) => $.execution.errors.invalid_status);
    case "invalid_type":
      return t(($) => $.execution.errors.invalid_type);
    default:
      return t(($) => $.form_errors.required);
  }
}

export function ExecutionStaleAlert({
  reason,
  onRetry,
  testId,
}: {
  reason: string | null;
  onRetry: () => void;
  testId: string;
}) {
  const { t } = useT("collab_t07");
  return (
    <Alert variant="destructive" data-testid={testId}>
      <AlertTitle>{t(($) => $.execution.stale_title)}</AlertTitle>
      <AlertDescription className="flex flex-wrap items-center gap-2">
        <span>
          {t(($) => $.execution.stale_hint)}
          {reason ? ` (${reason})` : ""}
        </span>
        <Button variant="outline" size="sm" onClick={onRetry}>
          {t(($) => $.execution.retry)}
        </Button>
      </AlertDescription>
    </Alert>
  );
}

function ExecutionLoadError({
  onRetry,
  testId,
}: {
  onRetry: () => void;
  testId: string;
}) {
  const { t } = useT("collab_t07");
  return (
    <Alert data-testid={testId}>
      <AlertTitle>{t(($) => $.execution.load_error)}</AlertTitle>
      <AlertDescription className="flex flex-wrap items-center gap-2">
        <Button variant="outline" size="sm" onClick={onRetry}>
          {t(($) => $.execution.retry)}
        </Button>
      </AlertDescription>
    </Alert>
  );
}

export function CloseGateNotice({
  gate,
  onRetry,
}: {
  gate: ReleaseMergeGate;
  onRetry?: () => void;
}) {
  const { t } = useT("collab_t07");
  const retryButton = onRetry ? (
    <Button
      variant="outline"
      size="sm"
      onClick={onRetry}
      data-testid="close-gate-retry"
    >
      {t(($) => $.execution.retry)}
    </Button>
  ) : null;
  if (gate.reason === "complete") {
    return (
      <p
        className="text-caption text-muted-foreground"
        data-testid="close-gate-satisfied"
      >
        {t(($) => $.execution.release.merge_back.gate.complete)}
      </p>
    );
  }
  if (gate.reason === "merge_required") {
    return (
      <p className="text-caption text-destructive" role="alert" data-testid="close-gate-blocked">
        {t(($) => $.execution.release.merge_back.gate.merge_required)}
      </p>
    );
  }
  if (gate.reason === "merge_back_mismatch") {
    return (
      <p className="text-caption text-destructive" role="alert" data-testid="close-gate-blocked">
        {t(($) => $.execution.release.merge_back.gate.merge_back_mismatch)}
      </p>
    );
  }
  if (gate.reason === "projection_stale") {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <p className="text-caption text-destructive" role="alert" data-testid="close-gate-blocked">
          {t(($) => $.execution.release.merge_back.gate.projection_stale)}
        </p>
        {retryButton}
      </div>
    );
  }
  if (gate.reason === "projection_mismatch") {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <p className="text-caption text-destructive" role="alert" data-testid="close-gate-blocked">
          {t(($) => $.execution.release.merge_back.gate.projection_mismatch)}
        </p>
        {retryButton}
      </div>
    );
  }
  if (gate.reason === "projection_unavailable") {
    return (
      <div className="flex flex-wrap items-center gap-2">
        <p
          className="text-caption text-destructive"
          role="alert"
          data-testid="close-gate-unavailable"
        >
          {t(($) => $.execution.release.merge_back.gate.projection_unavailable)}
        </p>
        {retryButton}
      </div>
    );
  }
  return null;
}

/**
 * Read-only execution view for an iteration: master snapshot badge, period,
 * attributed story/task IDs, progress and versions that include the iteration.
 */
export function IterationExecutionCard({
  iteration,
  runtime,
  releases,
  loading,
  error,
  onRetry,
  paths,
}: {
  iteration: { id: string };
  runtime: ExecutionIterationItem | undefined;
  releases: ExecutionReleaseItem[];
  loading: boolean;
  error: boolean;
  onRetry: () => void;
  paths: CollabPaths;
}) {
  const { t } = useT("collab_t07");
  const related = releasesForIteration(iteration.id, releases);
  return (
    <div className="flex flex-col gap-4" data-testid="iteration-execution-section">
      <div className="flex flex-wrap items-center gap-2">
        <MasterReadOnlyBadge testId="iteration-master-readonly-badge" />
      </div>
      <p className="text-caption text-muted-foreground" data-testid="iteration-master-readonly-hint">
        {t(($) => $.execution.master_readonly_hint)}
      </p>

      {error ? <ExecutionLoadError testId="iteration-execution-error" onRetry={onRetry} /> : null}
      {loading ? <LoadingRows rows={2} /> : null}

      {runtime ? (
        <>
          {runtime.stale ? (
            <ExecutionStaleAlert
              reason={runtime.stale_reason}
              onRetry={onRetry}
              testId="iteration-stale-alert"
            />
          ) : null}
          <dl className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
            <DetailField label={t(($) => $.execution.iteration.period)}>
              <span data-testid="iteration-execution-period">
                {formatDateTime(runtime.master.start_at)} - {formatDateTime(runtime.master.end_at)}
              </span>
            </DetailField>
            <DetailField label={t(($) => $.execution.iteration.progress)}>
              <span data-testid="iteration-execution-progress">
                {t(($) => $.execution.iteration.progress_value, {
                  done: runtime.local.progress.done,
                  total: runtime.local.progress.total,
                })}
              </span>
            </DetailField>
            <DetailField label={t(($) => $.execution.iteration.tasks)}>
              {runtime.local.story_ids.length === 0 ? (
                <span className="text-muted-foreground" data-testid="iteration-execution-tasks-empty">
                  {t(($) => $.execution.iteration.tasks_empty)}
                </span>
              ) : (
                <ul className="flex flex-col gap-1">
                  {runtime.local.story_ids.map((storyId) => (
                    <li
                      key={storyId}
                      className="font-mono text-caption break-all"
                      data-testid={`iteration-execution-story-${storyId}`}
                    >
                      {storyId}
                    </li>
                  ))}
                </ul>
              )}
            </DetailField>
            <DetailField label={t(($) => $.execution.iteration.releases)}>
              {related.length === 0 ? (
                <span className="text-muted-foreground" data-testid="iteration-execution-releases-empty">
                  {t(($) => $.execution.iteration.releases_empty)}
                </span>
              ) : (
                <ul className="flex flex-col gap-1">
                  {related.map((item) => (
                    <li key={item.id} data-testid={`iteration-execution-release-${item.id}`}>
                      <AppLink
                        href={paths.releaseDetail(item.id)}
                        className="text-primary underline-offset-4 hover:underline"
                      >
                        {releaseOptionLabel({ number: item.master.number, name: item.master.name })}
                      </AppLink>{" "}
                      <ReleaseStateBadge state={item.master.state} />
                    </li>
                  ))}
                </ul>
              )}
            </DetailField>
          </dl>
        </>
      ) : !loading && !error ? (
        <p className="text-body text-muted-foreground" data-testid="iteration-execution-unavailable">
          {t(($) => $.execution.not_loaded)}
        </p>
      ) : null}
    </div>
  );
}

function MergeBackField({
  id,
  label,
  error,
  children,
}: {
  id: string;
  label: string;
  error?: string;
  children: React.ReactNode;
}) {
  const { t } = useT("collab_t07");
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {error ? (
        <p className="text-caption text-destructive" role="alert" data-testid={`error-${id}`}>
          {mergeErrorText(t, error)}
        </p>
      ) : null}
    </div>
  );
}

export function MergeBackForm({
  tenantId,
  release,
  mergeBack,
  onDone,
}: {
  tenantId: string;
  release: Pick<Release, "id" | "rev" | "main" | "must_merge">;
  mergeBack: MergeBack;
  onDone?: () => void;
}) {
  const { t } = useT("collab_t07");
  const merge = useMergeRelease(tenantId);
  const [values, setValues] = useState<MergeBackFormValues>(() =>
    mergeBackFormValues(mergeBack, { main: release.main }),
  );
  const [errors, setErrors] = useState<MergeBackFieldErrors>({});
  const [saved, setSaved] = useState(false);

  function update<K extends keyof MergeBackFormValues>(key: K, value: MergeBackFormValues[K]) {
    setValues((prev) => ({ ...prev, [key]: value }));
    setSaved(false);
  }

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    const result = validateMergeBackForm(values);
    setErrors(result.errors);
    if (!result.input) return;
    try {
      await merge.mutateAsync({ id: release.id, rev: release.rev, input: result.input });
      setSaved(true);
      onDone?.();
    } catch {
      // The mutation error renders below.
    }
  }

  const statusItems = MERGE_BACK_STATUSES.map((status) => ({
    value: status,
    label: mergeBackStatusLabel(t, status),
  }));
  const proofItems = COLLAB_PROOF_TYPES.map((type) => ({
    value: type,
    label: proofTypeLabel(t, type),
  }));

  return (
    <form
      className="flex flex-col gap-4 rounded-lg border border-border p-4"
      onSubmit={handleSubmit}
      noValidate
      data-testid="merge-back-form"
    >
      <h3 className="font-heading text-title-sm font-semibold" data-testid="merge-back-form-title">
        {release.must_merge
          ? t(($) => $.execution.release.merge_back.form.title)
          : `${t(($) => $.execution.release.merge_back.form.title)} (${t(($) => $.execution.release.merge_back.form.optional_label)})`}
      </h3>
      <div className="grid gap-4 md:grid-cols-2">
        <MergeBackField
          id="merge-back-source"
          label={t(($) => $.execution.release.merge_back.source)}
          error={errors.source}
        >
          <Input
            id="merge-back-source"
            value={values.source}
            aria-invalid={errors.source ? true : undefined}
            onChange={(event) => update("source", event.target.value)}
          />
        </MergeBackField>
        <MergeBackField
          id="merge-back-target"
          label={t(($) => $.execution.release.merge_back.target)}
          error={errors.target}
        >
          <Input
            id="merge-back-target"
            value={values.target}
            aria-invalid={errors.target ? true : undefined}
            onChange={(event) => update("target", event.target.value)}
          />
        </MergeBackField>
        <MergeBackField
          id="merge-back-status"
          label={t(($) => $.execution.release.merge_back.status)}
          error={errors.status}
        >
          <Select
            items={statusItems}
            value={values.status}
            onValueChange={(value) => update("status", String(value))}
          >
            <SelectTrigger
              id="merge-back-status"
              className="w-full"
              aria-label={t(($) => $.execution.release.merge_back.status)}
              data-testid="merge-back-status-select"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {statusItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </MergeBackField>
        <MergeBackField
          id="merge-back-commit"
          label={t(($) => $.execution.release.merge_back.commit)}
          error={errors.commit}
        >
          <Input
            id="merge-back-commit"
            value={values.commit}
            aria-invalid={errors.commit ? true : undefined}
            data-testid="merge-back-commit-input"
            onChange={(event) => update("commit", event.target.value)}
          />
        </MergeBackField>
        <MergeBackField
          id="merge-back-pr"
          label={t(($) => $.execution.release.merge_back.pr)}
          error={errors.pr}
        >
          <Input
            id="merge-back-pr"
            value={values.pr}
            aria-invalid={errors.pr ? true : undefined}
            data-testid="merge-back-pr-input"
            onChange={(event) => update("pr", event.target.value)}
          />
        </MergeBackField>
        <MergeBackField
          id="merge-back-proof-type"
          label={t(($) => $.execution.release.merge_back.proof_type)}
          error={errors.proof_type}
        >
          <Select
            items={proofItems}
            value={values.proofType}
            onValueChange={(value) => update("proofType", String(value))}
          >
            <SelectTrigger
              id="merge-back-proof-type"
              className="w-full"
              aria-label={t(($) => $.execution.release.merge_back.proof_type)}
              data-testid="merge-back-proof-type-select"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {proofItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </MergeBackField>
        <MergeBackField
          id="merge-back-proof-ref"
          label={t(($) => $.execution.release.merge_back.proof_ref)}
          error={errors.proof_ref}
        >
          <Input
            id="merge-back-proof-ref"
            value={values.proofRef}
            aria-invalid={errors.proof_ref ? true : undefined}
            data-testid="merge-back-proof-ref-input"
            onChange={(event) => update("proofRef", event.target.value)}
          />
        </MergeBackField>
      </div>
      <MergeBackField
        id="merge-back-proof-note"
        label={t(($) => $.execution.release.merge_back.proof_note)}
      >
        <Textarea
          id="merge-back-proof-note"
          value={values.proofNote}
          data-testid="merge-back-proof-note-input"
          onChange={(event) => update("proofNote", event.target.value)}
        />
      </MergeBackField>

      {merge.error ? <ErrorAlert error={merge.error} /> : null}
      {saved ? (
        <p className="text-caption text-muted-foreground" data-testid="merge-back-saved">
          {t(($) => $.execution.release.merge_back.form.saved)}
        </p>
      ) : null}

      <div>
        <Button type="submit" disabled={merge.isPending} data-testid="save-merge-back">
          {t(($) => $.execution.release.merge_back.form.submit)}
        </Button>
      </div>
    </form>
  );
}

function MergeBackEvidenceView({
  release,
  runtime,
}: {
  release: Pick<Release, "must_merge" | "main">;
  runtime: Pick<ExecutionReleaseItem, "master" | "local">;
}) {
  const { t } = useT("collab_t07");
  const mb = runtime.local.merge_back;
  const required = release.must_merge;
  const notApplicable = !required;
  const complete = mergeBackComplete(mb, release.main);
  return (
    <div className="flex flex-col gap-3" data-testid="merge-back-section">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-heading text-title-sm font-semibold">
          {t(($) => $.execution.release.merge_back.title)}
        </h3>
        <MergeBackStatusBadge status={mb.status} />
        {notApplicable ? (
          <span className="text-caption text-muted-foreground" data-testid="merge-back-not-applicable">
            {t(($) => $.execution.release.merge_back.not_applicable)}
          </span>
        ) : null}
      </div>
      <dl className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
        <DetailField label={t(($) => $.execution.release.merge_back.source)} mono>
          {mb.source || t(($) => $.common.not_set)}
        </DetailField>
        <DetailField label={t(($) => $.execution.release.merge_back.target)} mono>
          {mb.target || t(($) => $.common.not_set)}
        </DetailField>
        <DetailField label={t(($) => $.execution.release.merge_back.commit)} mono>
          <span data-testid="merge-back-commit-value">
            {mb.commit || t(($) => $.execution.release.merge_back.not_recorded)}
          </span>
        </DetailField>
        <DetailField label={t(($) => $.execution.release.merge_back.pr)} mono>
          <span data-testid="merge-back-pr-value">
            {mb.pr || t(($) => $.execution.release.merge_back.not_recorded)}
          </span>
        </DetailField>
        <DetailField label={t(($) => $.execution.release.merge_back.proof)}>
          {mb.proof ? (
            <span data-testid="merge-back-proof-value">
              {proofTypeLabel(t, mb.proof.type)}: {mb.proof.ref}
              {mb.proof.note ? ` (${mb.proof.note})` : ""}
            </span>
          ) : (
            <span data-testid="merge-back-proof-value">
              {t(($) => $.execution.release.merge_back.not_recorded)}
            </span>
          )}
        </DetailField>
        <DetailField label={t(($) => $.execution.release.merge_back.updated_at)}>
          {mb.updated_at ? formatDateTime(mb.updated_at) : t(($) => $.execution.release.merge_back.not_recorded)}
        </DetailField>
      </dl>
      <p className="text-caption text-muted-foreground" data-testid="merge-back-audit-note">
        {t(($) => $.execution.release.merge_back.audit_note)}
      </p>
      {required ? (
        <p className="text-caption" data-testid="merge-back-gate-state">
          {complete
            ? t(($) => $.execution.release.merge_back.form.gate_satisfied)
            : t(($) => $.execution.release.merge_back.form.gate_not_satisfied)}
        </p>
      ) : null}
    </div>
  );
}

/**
 * Execution view for a release: master snapshot (read only), local fields
 * (progress, attribution, acceptance summary, merge-back evidence), relations
 * to parent/child versions, and the merge-back editor.
 */
export function ReleaseExecutionCard({
  tenantId,
  release,
  runtime,
  allReleases,
  loading,
  error,
  onRetry,
  paths,
  canEdit,
}: {
  tenantId: string;
  release: Release;
  runtime: ExecutionReleaseItem | undefined;
  allReleases: ExecutionReleaseItem[];
  loading: boolean;
  error: boolean;
  onRetry: () => void;
  paths: CollabPaths;
  canEdit: boolean;
}) {
  const { t } = useT("collab_t07");
  const children = childReleases(release.id, allReleases);
  const parentItem = runtime?.master.parent
    ? findRuntimeItem(allReleases, runtime.master.parent)
    : undefined;
  return (
    <div className="flex flex-col gap-5" data-testid="release-execution-section">
      <div className="flex flex-col gap-3 rounded-lg border border-border p-4" data-testid="release-master-block">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="font-heading text-title-sm font-semibold">
            {t(($) => $.execution.release.title)}
          </h3>
          <MasterReadOnlyBadge testId="release-master-readonly-badge" />
        </div>
        <p className="text-caption text-muted-foreground" data-testid="release-master-readonly-hint">
          {t(($) => $.execution.master_readonly_hint)}
        </p>

        {error ? <ExecutionLoadError testId="release-execution-error" onRetry={onRetry} /> : null}
        {loading ? <LoadingRows rows={2} /> : null}

        {runtime ? (
          <>
            {runtime.stale ? (
              <ExecutionStaleAlert
                reason={runtime.stale_reason}
                onRetry={onRetry}
                testId="release-stale-alert"
              />
            ) : null}
            <dl className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
              <DetailField label={t(($) => $.execution.release.publish_state)}>
                <span className="flex flex-wrap items-center gap-2">
                  <ReleaseStateBadge state={runtime.master.state} />
                  <ReleaseKindBadge kind={runtime.master.kind} />
                  <span data-testid="release-execution-published-at">
                    {runtime.master.published_at
                      ? formatDateTime(runtime.master.published_at)
                      : t(($) => $.common.not_set)}
                  </span>
                </span>
              </DetailField>
              <DetailField label={t(($) => $.execution.release.parent)}>
                {runtime.master.parent ? (
                  parentItem ? (
                    <AppLink
                      href={paths.releaseDetail(parentItem.id)}
                      className="text-primary underline-offset-4 hover:underline"
                      data-testid="release-execution-parent-link"
                    >
                      {releaseOptionLabel({ number: parentItem.master.number, name: parentItem.master.name })}
                    </AppLink>
                  ) : (
                    <span data-testid="release-execution-parent-unresolved">
                      {t(($) => $.execution.release.parent_unresolved)}
                    </span>
                  )
                ) : (
                  <span data-testid="release-execution-parent-none">{t(($) => $.common.not_set)}</span>
                )}
              </DetailField>
              <DetailField label={t(($) => $.execution.release.children)}>
                {children.length === 0 ? (
                  <span className="text-muted-foreground" data-testid="release-execution-children-empty">
                    {t(($) => $.execution.release.children_empty)}
                  </span>
                ) : (
                  <ul className="flex flex-col gap-1">
                    {children.map((item) => (
                      <li key={item.id} data-testid={`release-execution-child-${item.id}`}>
                        <AppLink
                          href={paths.releaseDetail(item.id)}
                          className="text-primary underline-offset-4 hover:underline"
                        >
                          {releaseOptionLabel({ number: item.master.number, name: item.master.name })}
                        </AppLink>{" "}
                        <ReleaseStateBadge state={item.master.state} />
                      </li>
                    ))}
                  </ul>
                )}
              </DetailField>
              <DetailField label={t(($) => $.execution.release.content)}>
                {runtime.master.content.length === 0 ? (
                  <span className="text-muted-foreground" data-testid="release-execution-content-empty">
                    {t(($) => $.execution.release.content_empty)}
                  </span>
                ) : (
                  <ul className="flex flex-col gap-1">
                    {runtime.master.content.map((ref) => (
                      <li
                        key={`${ref.kind}:${ref.id}`}
                        className="font-mono text-caption break-all"
                        data-testid={`release-execution-content-${ref.kind}-${ref.id}`}
                      >
                        {ref.kind}: {ref.id}
                      </li>
                    ))}
                  </ul>
                )}
              </DetailField>
            </dl>
          </>
        ) : null}
      </div>

      {runtime ? (
        <div
          className="flex flex-col gap-5 rounded-lg border border-border p-4"
          data-testid="release-local-fields"
        >
          <div className="flex flex-col gap-1">
            <h3 className="font-heading text-title-sm font-semibold">
              {t(($) => $.execution.release.local_title)}
            </h3>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.execution.release.local_hint)}
            </p>
          </div>

          <dl className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
            <DetailField label={t(($) => $.execution.release.progress)}>
              <span data-testid="release-execution-progress">
                {t(($) => $.execution.release.progress_value, {
                  done: runtime.local.progress.done,
                  total: runtime.local.progress.total,
                })}
              </span>
            </DetailField>
            <DetailField label={t(($) => $.execution.release.tasks)}>
              {runtime.local.story_ids.length === 0 ? (
                <span className="text-muted-foreground" data-testid="release-execution-tasks-empty">
                  {t(($) => $.execution.release.tasks_empty)}
                </span>
              ) : (
                <ul className="flex flex-col gap-1">
                  {runtime.local.story_ids.map((storyId) => (
                    <li
                      key={storyId}
                      className="font-mono text-caption break-all"
                      data-testid={`release-execution-story-${storyId}`}
                    >
                      {storyId}
                    </li>
                  ))}
                </ul>
              )}
            </DetailField>
            <DetailField label={t(($) => $.execution.release.acceptance_title)}>
              <div className="flex flex-col gap-1" data-testid="acceptance-summary">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.execution.release.acceptance_result)}
                  </span>
                  <AcceptanceResultBadge result={runtime.local.acceptance_summary.result} />
                </div>
                <span data-testid="acceptance-round">
                  {t(($) => $.execution.release.acceptance_round)}:{" "}
                  {runtime.local.acceptance_summary.round}
                </span>
                <span data-testid="acceptance-updated-at">
                  {t(($) => $.execution.release.acceptance_updated_at)}:{" "}
                  {runtime.local.acceptance_summary.updated_at
                    ? formatDateTime(runtime.local.acceptance_summary.updated_at)
                    : t(($) => $.common.not_set)}
                </span>
              </div>
            </DetailField>
          </dl>
          <p className="text-caption text-muted-foreground" data-testid="acceptance-hint">
            {t(($) => $.execution.release.acceptance_hint)}
          </p>

          <MergeBackEvidenceView release={release} runtime={runtime} />

          {canEdit ? (
            <MergeBackForm
              key={`${release.id}:${release.rev}:${runtime.local.merge_back.updated_at ?? "none"}`}
              tenantId={tenantId}
              release={release}
              mergeBack={runtime.local.merge_back}
            />
          ) : null}
        </div>
      ) : !loading && !error ? (
        <p className="text-body text-muted-foreground" data-testid="release-execution-unavailable">
          {t(($) => $.execution.not_loaded)}
        </p>
      ) : null}

    </div>
  );
}

export type { MergeBackFormValues };
