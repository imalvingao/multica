"use client";

import { useCallback, useId, useState, type ReactNode } from "react";
import { AlertCircle, LoaderCircle, RefreshCw } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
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
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  CollabApiError,
  deltaFieldLabelKey,
  emptyImpact,
  errorKind,
  errorMessageKey,
  formatDeltaDisplay,
  snapshotFormValue,
  type BaselineFieldKey,
  type BaselineSnapshot,
  type ChangeDelta,
  type ChangeImpactAssessment,
  type CollabErrorKind,
  type Proof,
  type ProofType,
} from "@multica/core/collab";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function translateDynamic(
  i18n: LooseI18n,
  key: string,
  options?: Record<string, unknown>,
): string {
  const value = i18n.t(key, { ns: "collab", ...(options ?? {}) });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolve a dynamic enum label (`states.reviewing`, `fields.objective`, ...). */
export function useCollabLabel() {
  const { i18n } = useT("collab");
  return useCallback(
    (key: string, options?: Record<string, unknown>) =>
      translateDynamic(i18n as unknown as LooseI18n, key, options) || key,
    [i18n],
  );
}

export function useCollabErrorText() {
  const { i18n } = useT("collab");
  return useCallback(
    (error: unknown) => {
      const kind = errorKind(error);
      const field = error instanceof CollabApiError ? error.field : undefined;
      const translated = translateDynamic(
        i18n as unknown as LooseI18n,
        errorMessageKey(kind),
        field ? { field } : undefined,
      );
      if (translated) return translated;
      return translateDynamic(i18n as unknown as LooseI18n, "errors.unknown");
    },
    [i18n],
  );
}

const STATE_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  draft: "neutral",
  clarifying: "neutral",
  reviewing: "info",
  to_baseline_confirm: "warning",
  baselined: "success",
  handing_over: "info",
  in_development: "info",
  accepting: "warning",
  done: "success",
  closed: "neutral",
  cancelled: "neutral",
  suspended: "warning",
  confirmed: "success",
  superseded: "neutral",
  pending: "warning",
  assessing: "info",
  rejected: "destructive",
  merged: "success",
  passed: "success",
  changes_requested: "warning",
  synced: "success",
  failed: "destructive",
};

function StatusBadgeFor({
  labelKey,
  value,
  fallback,
}: {
  labelKey: string;
  value: string | null | undefined;
  fallback?: string;
}) {
  const { t } = useT("collab");
  const label = useCollabLabel();
  if (!value) {
    return <Badge variant="neutral">{fallback ?? t(($) => $.common.not_set)}</Badge>;
  }
  const variant = STATE_VARIANT[value] ?? "neutral";
  const text = label(`${labelKey}.${value}`);
  return (
    <Badge variant={variant} data-status={value}>
      {text}
    </Badge>
  );
}

export function RequirementStateBadge({ state }: { state: string }) {
  return <StatusBadgeFor labelKey="states" value={state} />;
}

export function BaselineStatusBadge({ status }: { status: string }) {
  return <StatusBadgeFor labelKey="baseline_status" value={status} />;
}

export function ChangeStatusBadge({ status }: { status: string }) {
  return <StatusBadgeFor labelKey="change_status" value={status} />;
}

export function ReviewResultBadge({ result }: { result: string }) {
  return <StatusBadgeFor labelKey="review_result" value={result} />;
}

export function SyncStatusBadge({ status }: { status: string | null | undefined }) {
  const { t } = useT("collab");
  if (!status) return null;
  return <StatusBadgeFor labelKey="sync_status" value={status} fallback={t(($) => $.common.not_set)} />;
}

export function CollabErrorAlert({
  error,
  onReload,
  className,
}: {
  error: unknown;
  onReload?: () => void;
  className?: string;
}) {
  const { t } = useT("collab");
  const errorText = useCollabErrorText();
  if (!error) return null;
  const kind: CollabErrorKind = errorKind(error);
  const traceId = error instanceof CollabApiError ? error.traceId : undefined;
  const isConflict = kind === "rev_conflict";
  const isConflictStatus = error instanceof CollabApiError && error.status === 409;
  return (
    <Alert variant="destructive" className={cn(className)}>
      <AlertCircle />
      <AlertTitle>{errorText(error)}</AlertTitle>
      <AlertDescription className="flex flex-col gap-2">
        {isConflict ? <span>{t(($) => $.errors.rev_conflict_hint)}</span> : null}
        {traceId ? (
          <span className="font-mono text-caption">{t(($) => $.common.trace_id, { id: traceId })}</span>
        ) : null}
        {(isConflict || isConflictStatus) && onReload ? (
          <div>
            <Button type="button" size="sm" variant="outline" onClick={onReload}>
              <RefreshCw />
              {t(($) => $.common.reload)}
            </Button>
          </div>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

export function DiscardChangesDialog({
  open,
  onOpenChange,
  onDiscard,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDiscard: () => void;
}) {
  const { t } = useT("collab");
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t(($) => $.common.discard_title)}</AlertDialogTitle>
          <AlertDialogDescription>{t(($) => $.common.discard_description)}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t(($) => $.common.keep_editing)}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={onDiscard}>
            {t(($) => $.common.discard_confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function isSameSnapshotForm(a: SnapshotFormState, b: SnapshotFormState): boolean {
  return (
    a.objective === b.objective &&
    a.scope_boundary === b.scope_boundary &&
    a.acceptance_criteria === b.acceptance_criteria &&
    a.priority === b.priority &&
    a.constraints === b.constraints &&
    a.roles === b.roles &&
    a.dependencies_risks === b.dependencies_risks &&
    a.expected_at === b.expected_at &&
    a.handover_project === b.handover_project &&
    a.handover_scope === b.handover_scope
  );
}

export function isSameImpactForm(a: ImpactFormState, b: ImpactFormState): boolean {
  return (
    a.affected_criteria === b.affected_criteria &&
    a.affected_epics === b.affected_epics &&
    a.affected_stories === b.affected_stories &&
    a.affected_iterations === b.affected_iterations &&
    a.affected_releases === b.affected_releases &&
    a.schedule_days === b.schedule_days &&
    a.notes === b.notes
  );
}

export function LoadingBlock({ label }: { label?: string }) {
  const { t } = useT("collab");
  return (
    <div className="flex flex-col gap-2" role="status" aria-live="polite">
      <span className="flex items-center gap-2 text-caption text-muted-foreground">
        <LoaderCircle className="size-4 animate-spin" />
        {label ?? t(($) => $.common.loading)}
      </span>
      <Skeleton className="h-6 w-full" />
      <Skeleton className="h-6 w-2/3" />
    </div>
  );
}

export function ErrorBlock({
  error,
  onRetry,
}: {
  error: unknown;
  onRetry?: () => void;
}) {
  const { t } = useT("collab");
  const errorText = useCollabErrorText();
  return (
    <Alert variant="destructive">
      <AlertCircle />
      <AlertTitle>{t(($) => $.common.error_title)}</AlertTitle>
      <AlertDescription className="flex flex-col gap-2">
        <span>{errorText(error)}</span>
        {onRetry ? (
          <div>
            <Button type="button" size="sm" variant="outline" onClick={onRetry}>
              <RefreshCw />
              {t(($) => $.common.retry)}
            </Button>
          </div>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

export function EmptyBlock({ title, description }: { title: string; description?: string }) {
  return (
    <div className="flex flex-col items-center gap-1 rounded-lg border border-dashed px-4 py-8 text-center">
      <p className="text-body font-medium">{title}</p>
      {description ? <p className="text-caption text-muted-foreground">{description}</p> : null}
    </div>
  );
}

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

export function actorName(name: string | null | undefined, id: string | null | undefined, fallback: string): string {
  return name || id || fallback;
}

// --- Proof -----------------------------------------------------------------

export const EMPTY_PROOF: Proof = { type: "link", ref: "", note: "" };

export function ProofFields({
  value,
  onChange,
  idPrefix,
  refError,
}: {
  value: Proof;
  onChange: (next: Proof) => void;
  idPrefix: string;
  refError?: string;
}) {
  const { t } = useT("collab");
  const proofTypes: ProofType[] = ["link", "file", "text", "commit", "pr", "test", "run"];
  const typeId = `${idPrefix}-proof-type`;
  const refId = `${idPrefix}-proof-ref`;
  const noteId = `${idPrefix}-proof-note`;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={typeId}>{t(($) => $.proof.type)}</Label>
        <Select
          items={proofTypes.map((type) => ({
            value: type,
            label: t(($) => $.proof.types[type]),
          }))}
          value={value.type}
          onValueChange={(next) => onChange({ ...value, type: String(next ?? "link") as ProofType })}
        >
          <SelectTrigger id={typeId}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {proofTypes.map((type) => (
              <SelectItem key={type} value={type}>
                {t(($) => $.proof.types[type])}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={refId}>{t(($) => $.proof.ref)}</Label>
        <Input
          id={refId}
          value={value.ref}
          onChange={(event) => onChange({ ...value, ref: event.target.value })}
          placeholder={t(($) => $.proof.ref_placeholder)}
          aria-invalid={refError ? true : undefined}
        />
        {refError ? <p className="text-caption text-destructive">{refError}</p> : null}
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={noteId}>{t(($) => $.proof.note)}</Label>
        <Textarea
          id={noteId}
          value={value.note ?? ""}
          onChange={(event) => onChange({ ...value, note: event.target.value })}
          placeholder={t(($) => $.proof.note_placeholder)}
          rows={2}
        />
      </div>
    </div>
  );
}

// --- Baseline snapshot form / view -----------------------------------------

export interface SnapshotFormState {
  objective: string;
  scope_boundary: string;
  acceptance_criteria: string;
  priority: string;
  constraints: string;
  roles: string;
  dependencies_risks: string;
  expected_at: string;
  handover_project: string;
  handover_scope: string;
}

export type SnapshotFormField = Exclude<BaselineFieldKey, "handover_target"> | "handover_target";

export function snapshotToForm(snapshot: BaselineSnapshot): SnapshotFormState {
  return {
    objective: snapshot.objective,
    scope_boundary: snapshot.scope_boundary,
    acceptance_criteria: snapshot.acceptance_criteria.join("\n"),
    priority: snapshot.priority,
    constraints: snapshot.constraints.join("\n"),
    roles: snapshot.roles.map((role) => `${role.role}: ${role.assignee}`).join("\n"),
    dependencies_risks: snapshot.dependencies_risks.join("\n"),
    expected_at: snapshot.expected_at,
    handover_project: snapshot.handover_target.project_id ?? "",
    handover_scope: snapshot.handover_target.scope ?? "",
  };
}

export function emptyFormState(): SnapshotFormState {
  return {
    objective: "",
    scope_boundary: "",
    acceptance_criteria: "",
    priority: "",
    constraints: "",
    roles: "",
    dependencies_risks: "",
    expected_at: "",
    handover_project: "",
    handover_scope: "",
  };
}

function splitLines(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
}

export function parseRolesInput(value: string): { role: string; assignee: string }[] {
  return splitLines(value)
    .map((line) => {
      const idx = line.search(/[:=：]/);
      if (idx <= 0) return null;
      const role = line.slice(0, idx).trim();
      const assignee = line.slice(idx + 1).trim();
      return role && assignee ? { role, assignee } : null;
    })
    .filter((item): item is { role: string; assignee: string } => item !== null);
}

export function formStateToSnapshot(state: SnapshotFormState, title: string): BaselineSnapshot {
  return {
    title,
    objective: state.objective.trim(),
    scope_boundary: state.scope_boundary.trim(),
    acceptance_criteria: splitLines(state.acceptance_criteria),
    priority: state.priority.trim(),
    constraints: splitLines(state.constraints),
    roles: parseRolesInput(state.roles),
    dependencies_risks: splitLines(state.dependencies_risks),
    expected_at: state.expected_at.trim(),
    handover_target: {
      ...(state.handover_project.trim() ? { project_id: state.handover_project.trim() } : {}),
      ...(state.handover_scope.trim() ? { scope: state.handover_scope.trim() } : {}),
    },
  };
}

/** Returns the missing/invalid baseline fields for client-side validation. */
export function validateSnapshotForm(state: SnapshotFormState): SnapshotFormField[] {
  const missing: SnapshotFormField[] = [];
  if (!state.objective.trim()) missing.push("objective");
  if (!state.scope_boundary.trim()) missing.push("scope_boundary");
  if (splitLines(state.acceptance_criteria).length === 0) missing.push("acceptance_criteria");
  if (!state.priority.trim()) missing.push("priority");
  if (splitLines(state.constraints).length === 0) missing.push("constraints");
  if (parseRolesInput(state.roles).length === 0) missing.push("roles");
  if (splitLines(state.dependencies_risks).length === 0) missing.push("dependencies_risks");
  if (!state.expected_at.trim()) missing.push("expected_at");
  if (!state.handover_project.trim() && !state.handover_scope.trim()) missing.push("handover_target");
  return missing;
}

export function SnapshotForm({
  value,
  onChange,
  idPrefix,
  errors,
}: {
  value: SnapshotFormState;
  onChange: (next: SnapshotFormState) => void;
  idPrefix: string;
  errors?: SnapshotFormField[];
}) {
  const { t } = useT("collab");
  const label = useCollabLabel();
  const missing = new Set(errors ?? []);
  const set = (key: keyof SnapshotFormState, next: string) => onChange({ ...value, [key]: next });
  const fieldError = (field: SnapshotFormField) =>
    missing.has(field) ? (
      <p className="text-caption text-destructive" role="alert">
        {t(($) => $.baselines.required_field_missing, { field: label(`fields.${field}`) })}
      </p>
    ) : null;
  const textareaField = (
    key: keyof SnapshotFormState,
    field: SnapshotFormField,
    label: string,
    placeholder: string | undefined,
    rows: number,
  ) => (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={`${idPrefix}-${key}`}>{label}</Label>
      <Textarea
        id={`${idPrefix}-${key}`}
        value={value[key]}
        onChange={(event) => set(key, event.target.value)}
        placeholder={placeholder}
        rows={rows}
        aria-invalid={missing.has(field) ? true : undefined}
      />
      {fieldError(field)}
    </div>
  );
  return (
    <div className="flex flex-col gap-4">
      {textareaField("objective", "objective", t(($) => $.fields.objective), undefined, 3)}
      {textareaField("scope_boundary", "scope_boundary", t(($) => $.fields.scope_boundary), undefined, 3)}
      {textareaField(
        "acceptance_criteria",
        "acceptance_criteria",
        t(($) => $.fields.acceptance_criteria),
        t(($) => $.common.one_per_line),
        3,
      )}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-priority`}>{t(($) => $.fields.priority)}</Label>
        <Input
          id={`${idPrefix}-priority`}
          value={value.priority}
          onChange={(event) => set("priority", event.target.value)}
          aria-invalid={missing.has("priority") ? true : undefined}
        />
        {fieldError("priority")}
      </div>
      {textareaField("constraints", "constraints", t(($) => $.fields.constraints), t(($) => $.common.one_per_line), 2)}
      {textareaField("roles", "roles", t(($) => $.fields.roles), t(($) => $.fields.roles_placeholder), 2)}
      {textareaField(
        "dependencies_risks",
        "dependencies_risks",
        t(($) => $.fields.dependencies_risks),
        t(($) => $.common.one_per_line),
        2,
      )}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-expected_at`}>{t(($) => $.fields.expected_at)}</Label>
        <Input
          id={`${idPrefix}-expected_at`}
          value={value.expected_at}
          onChange={(event) => set("expected_at", event.target.value)}
          aria-invalid={missing.has("expected_at") ? true : undefined}
        />
        {fieldError("expected_at")}
      </div>
      <div className="flex flex-col gap-1.5">
        <Label>{t(($) => $.fields.handover_target)}</Label>
        <div className="grid gap-2 sm:grid-cols-2">
          <div className="flex flex-col gap-1">
            <Label htmlFor={`${idPrefix}-handover_project`} className="text-caption text-muted-foreground">
              {t(($) => $.fields.handover_project)}
            </Label>
            <Input
              id={`${idPrefix}-handover_project`}
              value={value.handover_project}
              onChange={(event) => set("handover_project", event.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor={`${idPrefix}-handover_scope`} className="text-caption text-muted-foreground">
              {t(($) => $.fields.handover_scope)}
            </Label>
            <Input
              id={`${idPrefix}-handover_scope`}
              value={value.handover_scope}
              onChange={(event) => set("handover_scope", event.target.value)}
            />
          </div>
        </div>
        {fieldError("handover_target")}
      </div>
    </div>
  );
}

/** Read-only rendering of a baseline snapshot's fixed fields. */
export function SnapshotView({ snapshot }: { snapshot: BaselineSnapshot }) {
  const { t } = useT("collab");
  const label = useCollabLabel();
  const rows: { field: BaselineFieldKey; node: ReactNode }[] = [
    {
      field: "objective",
      node: <p className="whitespace-pre-wrap">{snapshot.objective}</p>,
    },
    {
      field: "scope_boundary",
      node: <p className="whitespace-pre-wrap">{snapshot.scope_boundary}</p>,
    },
    {
      field: "acceptance_criteria",
      node: (
        <ul className="list-disc pl-4">
          {snapshot.acceptance_criteria.map((item, index) => (
            <li key={`${item}-${index}`}>{item}</li>
          ))}
        </ul>
      ),
    },
    { field: "priority", node: <p>{snapshot.priority}</p> },
    {
      field: "constraints",
      node: (
        <ul className="list-disc pl-4">
          {snapshot.constraints.map((item, index) => (
            <li key={`${item}-${index}`}>{item}</li>
          ))}
        </ul>
      ),
    },
    {
      field: "roles",
      node: (
        <ul className="list-disc pl-4">
          {snapshot.roles.map((role, index) => (
            <li key={`${role.role}-${index}`}>{`${role.role}: ${role.assignee}`}</li>
          ))}
        </ul>
      ),
    },
    {
      field: "dependencies_risks",
      node: (
        <ul className="list-disc pl-4">
          {snapshot.dependencies_risks.map((item, index) => (
            <li key={`${item}-${index}`}>{item}</li>
          ))}
        </ul>
      ),
    },
    { field: "expected_at", node: <p>{snapshot.expected_at}</p> },
    {
      field: "handover_target",
      node: (
        <p>
          {[
            snapshot.handover_target.project_id
              ? `${t(($) => $.fields.handover_project)}: ${snapshot.handover_target.project_id}`
              : "",
            snapshot.handover_target.scope
              ? `${t(($) => $.fields.handover_scope)}: ${snapshot.handover_target.scope}`
              : "",
          ]
            .filter(Boolean)
            .join(" / ")}
        </p>
      ),
    },
  ];
  return (
    <dl className="grid gap-4 sm:grid-cols-2">
      {rows.map(({ field, node }) => (
        <div key={field} className="flex flex-col gap-1" data-field={field}>
          <dt className="text-caption font-medium uppercase tracking-wide text-muted-foreground">
            {label(`fields.${field}`)}
          </dt>
          <dd className="text-body">{node}</dd>
        </div>
      ))}
    </dl>
  );
}

// --- Delta / impact --------------------------------------------------------

export function DeltaView({ delta }: { delta: ChangeDelta }) {
  const { t } = useT("collab");
  const label = useCollabLabel();
  if (delta.fields.length === 0) {
    return (
      <div className="flex flex-col gap-1">
        {delta.summary ? <p className="text-body">{delta.summary}</p> : null}
        <p className="text-caption text-muted-foreground">{t(($) => $.changes.no_fields_changed)}</p>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3">
      {delta.summary ? <p className="text-body">{delta.summary}</p> : null}
      <div className="flex flex-col gap-2">
        {delta.fields.map((field, index) => (
          <div key={`${field.field}-${index}`} className="rounded-md border p-2">
            <p className="text-caption font-medium">{label(deltaFieldLabelKey(field.field))}</p>
            <div className="mt-1 grid gap-2 sm:grid-cols-2">
              <div>
                <p className="text-caption text-muted-foreground">{t(($) => $.compare.before)}</p>
                <p className="whitespace-pre-wrap text-body">
                  {(field.before ? formatDeltaDisplay(field.field, field.before) : "") ||
                    t(($) => $.common.not_set)}
                </p>
              </div>
              <div>
                <p className="text-caption text-muted-foreground">{t(($) => $.compare.after)}</p>
                <p className="whitespace-pre-wrap text-body">
                  {(field.after ? formatDeltaDisplay(field.field, field.after) : "") ||
                    t(($) => $.common.not_set)}
                </p>
              </div>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

function ImpactList({ items, emptyLabel }: { items: string[]; emptyLabel: string }) {
  if (items.length === 0) return <span className="text-muted-foreground">{emptyLabel}</span>;
  return (
    <ul className="list-disc pl-4">
      {items.map((item, index) => (
        <li key={`${item}-${index}`}>{item}</li>
      ))}
    </ul>
  );
}

export function ImpactView({ impact }: { impact: ChangeImpactAssessment }) {
  const { t } = useT("collab");
  const none = t(($) => $.impact_view.none);
  const rows: { key: string; label: string; node: ReactNode }[] = [
    {
      key: "criteria",
      label: t(($) => $.impact_view.criteria),
      node: <ImpactList items={impact.affected_criteria} emptyLabel={none} />,
    },
    {
      key: "epics",
      label: t(($) => $.impact_view.epics),
      node: <ImpactList items={impact.affected_epics} emptyLabel={none} />,
    },
    {
      key: "stories",
      label: t(($) => $.impact_view.stories),
      node: <ImpactList items={impact.affected_stories} emptyLabel={none} />,
    },
    {
      key: "iterations",
      label: t(($) => $.impact_view.iterations),
      node: <ImpactList items={impact.affected_iterations} emptyLabel={none} />,
    },
    {
      key: "releases",
      label: t(($) => $.impact_view.releases),
      node: <ImpactList items={impact.affected_releases} emptyLabel={none} />,
    },
    {
      key: "schedule",
      label: t(($) => $.impact_view.schedule_days),
      node: (
        <span>
          {impact.schedule_days === null
            ? t(($) => $.impact_view.schedule_none)
            : t(($) => $.impact_view.days, { count: impact.schedule_days })}
        </span>
      ),
    },
    {
      key: "notes",
      label: t(($) => $.impact_view.notes),
      node: <p className="whitespace-pre-wrap">{impact.notes || none}</p>,
    },
  ];
  return (
    <dl className="grid gap-3 sm:grid-cols-2">
      {rows.map((row) => (
        <div key={row.key} className="flex flex-col gap-1" data-impact={row.key}>
          <dt className="text-caption font-medium text-muted-foreground">{row.label}</dt>
          <dd className="text-body">{row.node}</dd>
        </div>
      ))}
    </dl>
  );
}

export interface ImpactFormState {
  affected_criteria: string;
  affected_epics: string;
  affected_stories: string;
  affected_iterations: string;
  affected_releases: string;
  schedule_days: string;
  notes: string;
}

export function impactToForm(impact: ChangeImpactAssessment): ImpactFormState {
  return {
    affected_criteria: impact.affected_criteria.join("\n"),
    affected_epics: impact.affected_epics.join("\n"),
    affected_stories: impact.affected_stories.join("\n"),
    affected_iterations: impact.affected_iterations.join("\n"),
    affected_releases: impact.affected_releases.join("\n"),
    schedule_days: impact.schedule_days === null ? "" : String(impact.schedule_days),
    notes: impact.notes,
  };
}

export function emptyImpactForm(): ImpactFormState {
  const base = impactToForm(emptyImpact());
  return base;
}

export function impactFormToValue(state: ImpactFormState): ChangeImpactAssessment {
  const parsedDays = state.schedule_days.trim() === "" ? null : Number(state.schedule_days);
  return {
    affected_criteria: splitLines(state.affected_criteria),
    affected_epics: splitLines(state.affected_epics),
    affected_stories: splitLines(state.affected_stories),
    affected_iterations: splitLines(state.affected_iterations),
    affected_releases: splitLines(state.affected_releases),
    schedule_days:
      parsedDays !== null && Number.isFinite(parsedDays) ? parsedDays : null,
    notes: state.notes.trim(),
  };
}

export function ImpactForm({
  value,
  onChange,
  idPrefix,
}: {
  value: ImpactFormState;
  onChange: (next: ImpactFormState) => void;
  idPrefix: string;
}) {
  const { t } = useT("collab");
  const set = (key: keyof ImpactFormState, next: string) => onChange({ ...value, [key]: next });
  const listFields: { key: Exclude<keyof ImpactFormState, "schedule_days" | "notes">; label: string }[] = [
    { key: "affected_criteria", label: t(($) => $.changes.affected_criteria) },
    { key: "affected_epics", label: t(($) => $.changes.affected_epics) },
    { key: "affected_stories", label: t(($) => $.changes.affected_stories) },
    { key: "affected_iterations", label: t(($) => $.changes.affected_iterations) },
    { key: "affected_releases", label: t(($) => $.changes.affected_releases) },
  ];
  return (
    <div className="flex flex-col gap-3">
      {listFields.map(({ key, label }) => (
        <div key={key} className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-${key}`}>{label}</Label>
          <Textarea
            id={`${idPrefix}-${key}`}
            value={value[key]}
            onChange={(event) => set(key, event.target.value)}
            placeholder={t(($) => $.common.one_per_line)}
            rows={2}
          />
        </div>
      ))}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-schedule_days`}>{t(($) => $.changes.schedule_days)}</Label>
        <Input
          id={`${idPrefix}-schedule_days`}
          type="number"
          value={value.schedule_days}
          onChange={(event) => set("schedule_days", event.target.value)}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-notes`}>{t(($) => $.changes.notes)}</Label>
        <Textarea
          id={`${idPrefix}-notes`}
          value={value.notes}
          onChange={(event) => set("notes", event.target.value)}
          placeholder={t(($) => $.changes.impact_notes_placeholder)}
          rows={2}
        />
      </div>
    </div>
  );
}

/** Keeps unused import from tripping the build when helpers move around. */
export function snapshotText(snapshot: BaselineSnapshot, field: BaselineFieldKey): string {
  return snapshotFormValue(snapshot, field);
}

export function useSnapshotFieldId(prefix: string): string {
  const uid = useId();
  return `${prefix}-${uid}`;
}

export function RequirementLookup({
  initialValue = "",
  onSubmit,
}: {
  initialValue?: string;
  onSubmit: (requirementId: string) => void;
}) {
  const { t } = useT("collab");
  const [value, setValue] = useState(initialValue);
  const [error, setError] = useState(false);
  const inputId = useId();
  return (
    <form
      className="flex flex-col gap-3 sm:flex-row sm:items-end"
      onSubmit={(event) => {
        event.preventDefault();
        const trimmed = value.trim();
        if (!trimmed) {
          setError(true);
          return;
        }
        setError(false);
        onSubmit(trimmed);
      }}
    >
      <div className="flex flex-1 flex-col gap-1.5">
        <Label htmlFor={inputId}>{t(($) => $.common.requirement_id)}</Label>
        <Input
          id={inputId}
          value={value}
          onChange={(event) => {
            setValue(event.target.value);
            if (error && event.target.value.trim()) setError(false);
          }}
          placeholder={t(($) => $.common.requirement_placeholder)}
          aria-invalid={error ? true : undefined}
        />
        {error ? (
          <p className="text-caption text-destructive" role="alert">
            {t(($) => $.common.requirement_required)}
          </p>
        ) : null}
      </div>
      <Button type="submit">{t(($) => $.common.open_requirement)}</Button>
    </form>
  );
}
