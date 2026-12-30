"use client";

import { getActiveLocale } from "../../i18n/locale-state";

import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { AlertCircle, LoaderCircle, Plus, RefreshCw, Trash2 } from "@multica/ui/icons";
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
  describeDelta,
  deltaFieldLabelKey,
  emptyImpact,
  errorKind,
  errorMessageKey,
  snapshotFormValue,
  type BaselineFieldKey,
  type BaselineRole,
  type BaselineSnapshot,
  type ChangeDelta,
  type ChangeImpactAssessment,
  type CollabErrorKind,
  type CollabScope,
  type Proof,
  type ProofType,
} from "@multica/core/collab/t03";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  EntityPicker,
  OpenCombobox,
  multiValue,
  pickedId,
  pickedIds,
  pickerScopeFromIds,
} from "../pickers";
import { useCollabQueryContext } from "./context";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function translateDynamic(
  i18n: LooseI18n,
  key: string,
  options?: Record<string, unknown>,
): string {
  const value = i18n.t(key, { ns: "collab_t03", ...(options ?? {}) });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolve a dynamic enum label (`states.reviewing`, `fields.goal`, ...). */
export function useCollabLabel() {
  const { i18n } = useT("collab_t03");
  return useCallback(
    (key: string, options?: Record<string, unknown>) =>
      translateDynamic(i18n as unknown as LooseI18n, key, options) || key,
    [i18n],
  );
}

export function useCollabErrorText() {
  const { i18n } = useT("collab_t03");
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
  canceled: "neutral",
  suspended: "warning",
  confirmed: "success",
  superseded: "neutral",
  pending: "warning",
  pending_confirm: "warning",
  assessing: "info",
  rejected: "destructive",
  merged: "success",
  passed: "success",
  returned: "warning",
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
  const { t } = useT("collab_t03");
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
  const { t } = useT("collab_t03");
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
  const { t } = useT("collab_t03");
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
  const { t } = useT("collab_t03");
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
    a.goal === b.goal &&
    a.target === b.target &&
    a.scope_boundary === b.scope_boundary &&
    a.acceptance_criteria === b.acceptance_criteria &&
    a.priority === b.priority &&
    a.constraints === b.constraints &&
    a.roles === b.roles &&
    a.dependency_risks === b.dependency_risks &&
    a.expected_at === b.expected_at
  );
}

export function isSameImpactForm(a: ImpactFormState, b: ImpactFormState): boolean {
  return (
    a.affected_acceptance_criteria === b.affected_acceptance_criteria &&
    a.affected_epics === b.affected_epics &&
    a.affected_stories === b.affected_stories &&
    a.affected_iterations === b.affected_iterations &&
    a.affected_versions === b.affected_versions &&
    a.affected_duration === b.affected_duration
  );
}

export function LoadingBlock({ label }: { label?: string }) {
  const { t } = useT("collab_t03");
  return (
    <div className="flex flex-col gap-2" role="status" aria-live="polite">
      <span className="flex items-center gap-2 text-caption text-muted-foreground">
        <LoaderCircle className="size-4 animate-spin motion-reduce:animate-none" />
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
  const { t } = useT("collab_t03");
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
  return new Intl.DateTimeFormat(getActiveLocale(), {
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
  const { t } = useT("collab_t03");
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
  goal: string;
  target: string;
  scope_boundary: string;
  acceptance_criteria: string;
  priority: string;
  constraints: string;
  roles: string;
  dependency_risks: string;
  expected_at: string;
}

export type SnapshotFormField = BaselineFieldKey;

function roleToLine(role: BaselineRole): string {
  if (typeof role === "string") return role;
  const users = role.users ?? [];
  return users.length > 0 ? `${role.role}: ${users.join(", ")}` : role.role;
}

export function snapshotToForm(snapshot: BaselineSnapshot): SnapshotFormState {
  return {
    goal: snapshot.goal,
    target: snapshot.target,
    scope_boundary: snapshot.scope_boundary,
    acceptance_criteria: snapshot.acceptance_criteria.join("\n"),
    priority: snapshot.priority,
    constraints: snapshot.constraints.join("\n"),
    roles: snapshot.roles.map(roleToLine).join("\n"),
    dependency_risks: snapshot.dependency_risks.join("\n"),
    expected_at: snapshot.expected_at,
  };
}

export function emptyFormState(): SnapshotFormState {
  return {
    goal: "",
    target: "",
    scope_boundary: "",
    acceptance_criteria: "",
    priority: "",
    constraints: "",
    roles: "",
    dependency_risks: "",
    expected_at: "",
  };
}

function splitLines(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
}

export function parseRolesInput(value: string): BaselineRole[] {
  const roles: BaselineRole[] = [];
  for (const line of splitLines(value)) {
    const idx = line.search(/[:=：]/);
    if (idx <= 0) {
      roles.push(line);
      continue;
    }
    const role = line.slice(0, idx).trim();
    const users = line
      .slice(idx + 1)
      .split(",")
      .map((item) => item.trim())
      .filter(Boolean);
    if (!role) continue;
    roles.push(users.length > 0 ? { role, users } : role);
  }
  return roles;
}

export function formStateToSnapshot(state: SnapshotFormState, title: string): BaselineSnapshot {
  return {
    title: title.trim(),
    goal: state.goal.trim(),
    target: state.target.trim(),
    scope_boundary: state.scope_boundary.trim(),
    acceptance_criteria: splitLines(state.acceptance_criteria),
    priority: state.priority.trim(),
    constraints: splitLines(state.constraints),
    roles: parseRolesInput(state.roles),
    dependency_risks: splitLines(state.dependency_risks),
    expected_at: state.expected_at.trim(),
  };
}

/** Returns the missing/invalid baseline fields for client-side validation. */
export function validateSnapshotForm(state: SnapshotFormState): SnapshotFormField[] {
  const missing: SnapshotFormField[] = [];
  if (!state.goal.trim()) missing.push("goal");
  if (!state.target.trim()) missing.push("target");
  if (!state.scope_boundary.trim()) missing.push("scope_boundary");
  if (splitLines(state.acceptance_criteria).length === 0) missing.push("acceptance_criteria");
  if (!state.priority.trim()) missing.push("priority");
  if (splitLines(state.constraints).length === 0) missing.push("constraints");
  if (parseRolesInput(state.roles).length === 0) missing.push("roles");
  if (splitLines(state.dependency_risks).length === 0) missing.push("dependency_risks");
  if (!state.expected_at.trim()) missing.push("expected_at");
  return missing;
}

interface SnapshotRoleRow {
  role: string;
  users: string[];
}

function snapshotRoleRows(value: string): SnapshotRoleRow[] {
  return parseRolesInput(value).map((entry) =>
    typeof entry === "string"
      ? { role: entry, users: [] }
      : { role: entry.role, users: [...(entry.users ?? [])] },
  );
}

function formatSnapshotRoleRows(rows: SnapshotRoleRow[]): string {
  return rows
    .filter((row) => row.role.trim())
    .map((row) => {
      const role = row.role.trim();
      return row.users.length > 0 ? `${role}: ${row.users.join(", ")}` : role;
    })
    .join("\n");
}

function SnapshotRolesEditor({
  value,
  onChange,
  idPrefix,
  scope,
  disabled,
  roleOptions,
}: {
  value: string;
  onChange: (next: string) => void;
  idPrefix: string;
  scope?: CollabScope;
  disabled?: boolean;
  roleOptions?: string[];
}) {
  const { t } = useT("collab_t03");
  const ctx = useCollabQueryContext();
  const effectiveScope = scope ?? ctx.scope;
  const workspaceId = effectiveScope.workspace_id || ctx.workspaceId;
  const pickerScope = pickerScopeFromIds(
    effectiveScope.tenant_id || ctx.scope.tenant_id,
    workspaceId,
    effectiveScope.project_id,
  );
  const blankRow = (): SnapshotRoleRow => ({ role: "", users: [] });
  const [rows, setRows] = useState<SnapshotRoleRow[]>(() => {
    const parsed = snapshotRoleRows(value);
    return parsed.length > 0 ? parsed : [blankRow()];
  });
  const lastEmitted = useRef(value);
  useEffect(() => {
    if (value === lastEmitted.current) return;
    lastEmitted.current = value;
    const parsed = snapshotRoleRows(value);
    setRows(parsed.length > 0 ? parsed : [blankRow()]);
  }, [value]);

  const roleSuggestions = Array.from(
    new Set(
      [...(roleOptions ?? []), ...rows.map((row) => row.role.trim())]
        .map((role) => role.trim())
        .filter(Boolean),
    ),
  );

  const apply = (next: SnapshotRoleRow[]) => {
    setRows(next);
    const formatted = formatSnapshotRoleRows(next);
    lastEmitted.current = formatted;
    onChange(formatted);
  };

  const updateRow = (index: number, patch: Partial<SnapshotRoleRow>) => {
    apply(rows.map((row, i) => (i === index ? { ...row, ...patch } : row)));
  };

  const removeRow = (index: number) => {
    const next = rows.filter((_, i) => i !== index);
    apply(next.length > 0 ? next : [blankRow()]);
  };

  const addRow = () => {
    setRows([...rows, blankRow()]);
  };

  return (
    <div className="flex flex-col gap-2">
      {rows.map((row, index) => (
        <div key={index} className="flex flex-col gap-2 sm:flex-row sm:items-start">
          <div className="min-w-0 flex-1">
            <OpenCombobox
              id={`${idPrefix}-role-${index}`}
              aria-label={t(($) => $.rolesEditor.role)}
              placeholder={t(($) => $.fields.roles_placeholder)}
              value={row.role}
              options={roleSuggestions}
              disabled={disabled}
              onChange={(next) => {
                const role = typeof next === "string" ? next : next[0] ?? "";
                updateRow(index, { role });
              }}
            />
          </div>
          <div className="min-w-0 flex-1">
            <EntityPicker
              id={`${idPrefix}-role-${index}-users`}
              idPrefix={`${idPrefix}-role-${index}-users`}
              kind="user"
              multiple
              scope={pickerScope}
              workspaceId={workspaceId}
              value={multiValue("user", row.users)}
              onChange={(next) => updateRow(index, { users: pickedIds(next) })}
              disabled={disabled || !row.role.trim()}
              aria-label={t(($) => $.rolesEditor.users)}
              placeholder={t(($) => $.rolesEditor.usersPlaceholder)}
            />
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => removeRow(index)}
            disabled={disabled}
            aria-label={t(($) => $.rolesEditor.removeRole)}
            className="shrink-0"
          >
            <Trash2 />
          </Button>
        </div>
      ))}
      <div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={addRow}
          disabled={disabled}
        >
          <Plus />
          {t(($) => $.rolesEditor.addRole)}
        </Button>
      </div>
    </div>
  );
}

export function SnapshotForm({
  value,
  onChange,
  idPrefix,
  errors,
  scope,
  priorityOptions,
  roleOptions,
}: {
  value: SnapshotFormState;
  onChange: (next: SnapshotFormState) => void;
  idPrefix: string;
  errors?: SnapshotFormField[];
  scope?: CollabScope;
  priorityOptions?: string[];
  roleOptions?: string[];
}) {
  const { t } = useT("collab_t03");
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
    labelText: string,
    placeholder: string | undefined,
    rows: number,
  ) => (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={`${idPrefix}-${key}`}>{labelText}</Label>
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
  const inputField = (key: keyof SnapshotFormState, field: SnapshotFormField, labelText: string) => (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={`${idPrefix}-${key}`}>{labelText}</Label>
      <Input
        id={`${idPrefix}-${key}`}
        value={value[key]}
        onChange={(event) => set(key, event.target.value)}
        aria-invalid={missing.has(field) ? true : undefined}
      />
      {fieldError(field)}
    </div>
  );
  const prioritySuggestions = Array.from(
    new Set(
      [...(priorityOptions ?? []), value.priority]
        .map((item) => item.trim())
        .filter(Boolean),
    ),
  );
  return (
    <div className="flex flex-col gap-4">
      {textareaField("goal", "goal", t(($) => $.fields.goal), undefined, 3)}
      {inputField("target", "target", t(($) => $.fields.target))}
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
        <OpenCombobox
          id={`${idPrefix}-priority`}
          value={value.priority}
          options={prioritySuggestions}
          onChange={(next) => set("priority", typeof next === "string" ? next : next[0] ?? "")}
          aria-invalid={missing.has("priority") ? true : undefined}
        />
        {fieldError("priority")}
      </div>
      {textareaField("constraints", "constraints", t(($) => $.fields.constraints), t(($) => $.common.one_per_line), 2)}
      <div className="flex flex-col gap-1.5">
        <Label>{t(($) => $.fields.roles)}</Label>
        <SnapshotRolesEditor
          value={value.roles}
          onChange={(next) => set("roles", next)}
          idPrefix={`${idPrefix}-roles`}
          scope={scope}
          roleOptions={roleOptions}
        />
        {fieldError("roles")}
      </div>
      {textareaField(
        "dependency_risks",
        "dependency_risks",
        t(($) => $.fields.dependency_risks),
        t(($) => $.common.one_per_line),
        2,
      )}
      {inputField("expected_at", "expected_at", t(($) => $.fields.expected_at))}
    </div>
  );
}

/** Read-only rendering of a baseline snapshot's fixed fields. */
export function SnapshotView({ snapshot }: { snapshot: BaselineSnapshot }) {
  const label = useCollabLabel();
  const rows: { field: BaselineFieldKey; node: ReactNode }[] = [
    { field: "title", node: <p>{snapshot.title}</p> },
    { field: "goal", node: <p className="whitespace-pre-wrap">{snapshot.goal}</p> },
    { field: "target", node: <p>{snapshot.target}</p> },
    { field: "scope_boundary", node: <p className="whitespace-pre-wrap">{snapshot.scope_boundary}</p> },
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
            <li key={`${index}-${roleToLine(role)}`}>{roleToLine(role)}</li>
          ))}
        </ul>
      ),
    },
    {
      field: "dependency_risks",
      node: (
        <ul className="list-disc pl-4">
          {snapshot.dependency_risks.map((item, index) => (
            <li key={`${item}-${index}`}>{item}</li>
          ))}
        </ul>
      ),
    },
    { field: "expected_at", node: <p>{snapshot.expected_at}</p> },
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

export function DeltaView({
  delta,
  sourceSnapshot,
}: {
  delta: ChangeDelta;
  sourceSnapshot?: BaselineSnapshot | null;
}) {
  const { t } = useT("collab_t03");
  const label = useCollabLabel();
  const rows = describeDelta(sourceSnapshot ?? null, delta);
  if (rows.length === 0 && delta.acceptance_refs === undefined) {
    return <p className="text-caption text-muted-foreground">{t(($) => $.changes.no_fields_changed)}</p>;
  }
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-col gap-2">
        {rows.map((row) => (
          <div key={row.field} className="rounded-md border p-2" data-delta-field={row.field}>
            <p className="text-caption font-medium">{label(deltaFieldLabelKey(row.field))}</p>
            <div className="mt-1 grid gap-2 sm:grid-cols-2">
              <div>
                <p className="text-caption text-muted-foreground">{t(($) => $.compare.before)}</p>
                <p className="whitespace-pre-wrap text-body">
                  {row.before || t(($) => $.common.not_set)}
                </p>
              </div>
              <div>
                <p className="text-caption text-muted-foreground">{t(($) => $.compare.after)}</p>
                <p className="whitespace-pre-wrap text-body">
                  {row.after || t(($) => $.common.not_set)}
                </p>
              </div>
            </div>
          </div>
        ))}
        {delta.acceptance_refs !== undefined ? (
          <div className="rounded-md border p-2" data-delta-field="acceptance_refs">
            <p className="text-caption font-medium">{t(($) => $.fields.acceptance_refs)}</p>
            <ul className="mt-1 list-disc pl-4 text-body">
              {delta.acceptance_refs.map((ref, index) => (
                <li key={`${ref.kind}-${index}`}>
                  {ref.kind} · {ref.criteria} · {ref.assignee}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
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
  const { t } = useT("collab_t03");
  const none = t(($) => $.impact_view.none);
  const rows: { key: string; label: string; node: ReactNode }[] = [
    {
      key: "criteria",
      label: t(($) => $.impact_view.criteria),
      node: <ImpactList items={impact.affected_acceptance_criteria} emptyLabel={none} />,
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
      key: "versions",
      label: t(($) => $.impact_view.versions),
      node: <ImpactList items={impact.affected_versions} emptyLabel={none} />,
    },
    {
      key: "duration",
      label: t(($) => $.impact_view.duration),
      node: (
        <span>
          {impact.affected_duration ? impact.affected_duration : none}
        </span>
      ),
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
  affected_acceptance_criteria: string;
  affected_epics: string;
  affected_stories: string;
  affected_iterations: string;
  affected_versions: string;
  affected_duration: string;
}

export function impactToForm(impact: ChangeImpactAssessment): ImpactFormState {
  return {
    affected_acceptance_criteria: impact.affected_acceptance_criteria.join("\n"),
    affected_epics: impact.affected_epics.join("\n"),
    affected_stories: impact.affected_stories.join("\n"),
    affected_iterations: impact.affected_iterations.join("\n"),
    affected_versions: impact.affected_versions.join("\n"),
    affected_duration: impact.affected_duration,
  };
}

export function emptyImpactForm(): ImpactFormState {
  return impactToForm(emptyImpact());
}

export function impactFormToValue(state: ImpactFormState): ChangeImpactAssessment {
  return {
    affected_acceptance_criteria: splitLines(state.affected_acceptance_criteria),
    affected_epics: splitLines(state.affected_epics),
    affected_stories: splitLines(state.affected_stories),
    affected_iterations: splitLines(state.affected_iterations),
    affected_versions: splitLines(state.affected_versions),
    affected_duration: state.affected_duration.trim(),
  };
}

export function ImpactForm({
  value,
  onChange,
  idPrefix,
  scope,
  requirementId,
  snapshotCriteria = [],
}: {
  value: ImpactFormState;
  onChange: (next: ImpactFormState) => void;
  idPrefix: string;
  scope?: CollabScope;
  requirementId?: string;
  snapshotCriteria?: string[];
}) {
  const { t } = useT("collab_t03");
  const ctx = useCollabQueryContext();
  const effectiveScope = scope ?? ctx.scope;
  const workspaceId = effectiveScope.workspace_id || ctx.workspaceId;
  const pickerScope = pickerScopeFromIds(
    effectiveScope.tenant_id || ctx.scope.tenant_id,
    workspaceId,
    effectiveScope.project_id,
  );
  const set = (key: keyof ImpactFormState, next: string) => onChange({ ...value, [key]: next });
  const entityFields: {
    key: "affected_epics" | "affected_stories" | "affected_iterations" | "affected_versions";
    label: string;
    kind: "epic" | "story" | "iteration" | "release";
  }[] = [
    { key: "affected_epics", label: t(($) => $.changes.affected_epics), kind: "epic" },
    { key: "affected_stories", label: t(($) => $.changes.affected_stories), kind: "story" },
    { key: "affected_iterations", label: t(($) => $.changes.affected_iterations), kind: "iteration" },
    { key: "affected_versions", label: t(($) => $.changes.affected_versions), kind: "release" },
  ];
  void requirementId;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-affected_acceptance_criteria`}>
          {t(($) => $.changes.affected_acceptance_criteria)}
        </Label>
        <OpenCombobox
          id={`${idPrefix}-affected_acceptance_criteria`}
          aria-label={t(($) => $.changes.affected_acceptance_criteria)}
          multiple
          value={splitLines(value.affected_acceptance_criteria)}
          options={snapshotCriteria}
          placeholder={t(($) => $.common.one_per_line)}
          onChange={(next) =>
            set(
              "affected_acceptance_criteria",
              Array.isArray(next) ? next.join("\n") : next,
            )
          }
        />
      </div>
      {entityFields.map(({ key, label, kind }) => (
        <div key={key} className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-${key}`}>{label}</Label>
          <EntityPicker
            id={`${idPrefix}-${key}`}
            idPrefix={`${idPrefix}-${key}`}
            kind={kind}
            multiple
            scope={pickerScope}
            workspaceId={workspaceId}
            value={multiValue(kind, splitLines(value[key]))}
            onChange={(next) => set(key, pickedIds(next).join("\n"))}
            aria-label={label}
            placeholder={t(($) => $.common.one_per_line)}
          />
        </div>
      ))}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-affected_duration`}>{t(($) => $.changes.affected_duration)}</Label>
        <Input
          id={`${idPrefix}-affected_duration`}
          value={value.affected_duration}
          onChange={(event) => set("affected_duration", event.target.value)}
          placeholder={t(($) => $.changes.affected_duration_placeholder)}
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
  const { t } = useT("collab_t03");
  const ctx = useCollabQueryContext();
  const pickerScope = pickerScopeFromIds(
    ctx.scope.tenant_id,
    ctx.workspaceId,
    ctx.scope.project_id,
  );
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
        <EntityPicker
          id={inputId}
          idPrefix={inputId}
          kind="requirement"
          scope={pickerScope}
          workspaceId={ctx.workspaceId}
          value={value ? { kind: "requirement", id: value } : null}
          onChange={(next) => {
            const id = pickedId(next);
            setValue(id);
            if (error && id.trim()) setError(false);
          }}
          aria-label={t(($) => $.common.requirement_id)}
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
