"use client";

import * as React from "react";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { ApiError } from "@multica/core/api/errors";
import {
  collabErrorInfo,
  collabErrorKey,
  isCollabPermissionError,
} from "@multica/core/collab/t04/errors";
import {
  COLLAB_BINDING_MODES,
  COLLAB_SCOPE_KINDS,
  normalizeBindingMode,
  scopeLabelKey,
  type CollabScope,
  type CollabScopeKind,
} from "@multica/core/collab/t04/schema";
import { useT } from "../../i18n";
import type { CollabPerson, CollabProjectOption } from "./context";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(
  i18n: LooseI18n,
  key: string,
  options?: Record<string, unknown>,
): string {
  const value = i18n.t(key, { ns: "collab_t04", ...options });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Dynamic lookup for enum labels (`mode.*`, `source.*`, `scope.*`, `errors.*`). */
export function useCollabLabel() {
  const { i18n } = useT("collab_t04");
  return React.useCallback(
    (key: string, options?: Record<string, unknown>) =>
      dynamicKey(i18n as unknown as LooseI18n, key, options) || key,
    [i18n],
  );
}

export function useCollabErrorText() {
  const { i18n } = useT("collab_t04");
  return React.useCallback(
    (error: unknown) => {
      const lang = i18n as unknown as LooseI18n;
      const info = collabErrorInfo(error);
      if (info.code) {
        const key = collabErrorKey(info.code);
        const translated = dynamicKey(lang, key);
        if (translated) return translated;
      }
      if (error instanceof ApiError && error.status === 0) {
        const network = dynamicKey(lang, "errors.network");
        if (network) return network;
      }
      return dynamicKey(lang, "errors.generic") || (info.message ?? "");
    },
    [i18n],
  );
}

export function CollabErrorAlert({
  error,
  onRetry,
  className,
}: {
  error: unknown;
  onRetry?: () => void;
  className?: string;
}) {
  const { t } = useT("collab_t04");
  const message = useCollabErrorText()(error);
  const info = collabErrorInfo(error);
  const permission = isCollabPermissionError(error);
  return (
    <Alert variant="destructive" className={className}>
      <AlertCircle />
      <AlertTitle>
        {permission ? t(($) => $.errors.permissionTitle) : t(($) => $.common.error)}
      </AlertTitle>
      <AlertDescription>
        <div className="flex flex-wrap items-center gap-2">
          <span>{message}</span>
          {onRetry ? (
            <button
              type="button"
              onClick={onRetry}
              className="underline underline-offset-4"
            >
              {t(($) => $.common.retry)}
            </button>
          ) : null}
        </div>
        {info.traceId ? (
          <p className="mt-1 text-caption text-muted-foreground">
            {t(($) => $.errors.traceId, { trace: info.traceId })}
          </p>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

export function CollabInlineSpinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-4 animate-spin motion-reduce:animate-none", className)} />;
}

export function CollabLoading({ className }: { className?: string }) {
  return (
    <div className={cn("flex flex-col gap-3", className)} role="status" aria-live="polite">
      <Skeleton className="h-8 w-48" />
      <Skeleton className="h-4 w-full max-w-xl" />
      <Skeleton className="h-4 w-full max-w-md" />
    </div>
  );
}

export function CollabEmpty({
  title,
  description,
  action,
}: {
  title: string;
  description?: string;
  action?: React.ReactNode;
}) {
  return (
    <Empty framed className="py-10">
      <EmptyHeader>
        <EmptyTitle>{title}</EmptyTitle>
        {description ? <EmptyDescription>{description}</EmptyDescription> : null}
      </EmptyHeader>
      {action ? <EmptyContent>{action}</EmptyContent> : null}
    </Empty>
  );
}

export function CollabPageHeader({
  title,
  subtitle,
  back,
  actions,
}: {
  title: string;
  subtitle?: React.ReactNode;
  back?: React.ReactNode;
  actions?: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      {back ? <div className="text-caption text-muted-foreground">{back}</div> : null}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="font-heading text-heading font-semibold tracking-tight">{title}</h1>
          {subtitle ? (
            <p className="mt-1 max-w-2xl text-body text-muted-foreground">{subtitle}</p>
          ) : null}
        </div>
        {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
      </div>
    </div>
  );
}

export function CollabScopeBadge({
  scope,
  projectTitle,
}: {
  scope: CollabScope;
  projectTitle?: string | null;
}) {
  const label = useCollabLabel();
  const variant: NonNullable<BadgeProps["variant"]> =
    scope.kind === "tenant"
      ? "category"
      : scope.kind === "workspace"
        ? "info"
        : scope.kind === "project"
          ? "success"
          : "neutral";
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <Badge variant={variant}>{label(scopeLabelKey(scope.kind))}</Badge>
      {scope.kind === "project" && scope.project_id ? (
        <span className="text-caption text-muted-foreground">
          {projectTitle || scope.project_id}
        </span>
      ) : null}
    </span>
  );
}

export function CollabRoleBadge({ role }: { role: string | null | undefined }) {
  const { t } = useT("collab_t04");
  if (!role) {
    return <Badge variant="neutral">{t(($) => $.common.unknown)}</Badge>;
  }
  return <Badge variant="neutral">{role}</Badge>;
}

export function CollabModeBadge({ mode }: { mode: string | null | undefined }) {
  const { t } = useT("collab_t04");
  const label = useCollabLabel();
  const normalized = normalizeBindingMode(mode);
  const known = (COLLAB_BINDING_MODES as readonly string[]).includes(normalized);
  if (!normalized) {
    return <Badge variant="neutral">{t(($) => $.mode.unknown)}</Badge>;
  }
  const variant: NonNullable<BadgeProps["variant"]> =
    normalized === "primary"
      ? "category"
      : normalized === "all"
        ? "info"
        : normalized === "any"
          ? "success"
          : normalized === "sequential"
            ? "warning"
            : "neutral";
  return (
    <Badge variant={variant}>
      {known ? label(`mode.${normalized}`) : label("mode.unknown")}
    </Badge>
  );
}

export function CollabSourceBadge({ source }: { source: string | null | undefined }) {
  const { t } = useT("collab_t04");
  const label = useCollabLabel();
  if (!source) {
    return <Badge variant="neutral">{t(($) => $.source.none)}</Badge>;
  }
  const known = ["requirement", "project", "workspace", "tenant"].includes(source);
  const variant: NonNullable<BadgeProps["variant"]> =
    source === "requirement"
      ? "category"
      : source === "project"
        ? "success"
        : source === "workspace"
          ? "info"
          : source === "tenant"
            ? "neutral"
            : "neutral";
  return (
    <Badge variant={variant}>
      {known ? label(`source.${source}`) : label("source.unknown")}
    </Badge>
  );
}

export interface ScopeChoice {
  kind: CollabScopeKind;
  projectId: string | null;
}

export function defaultScopeChoice(kind: CollabScopeKind = "workspace"): ScopeChoice {
  return { kind, projectId: null };
}

export function CollabScopeSelect({
  value,
  onChange,
  projects,
  idPrefix,
  disabled,
}: {
  value: ScopeChoice;
  onChange: (next: ScopeChoice) => void;
  projects: CollabProjectOption[];
  idPrefix: string;
  disabled?: boolean;
}) {
  const { t } = useT("collab_t04");
  const kindItems = COLLAB_SCOPE_KINDS.map((kind) => ({
    value: kind,
    label: t(($) => $.scope[kind]),
  }));
  const projectItems = projects.map((project) => ({
    value: project.id,
    label: project.title,
  }));
  const hint =
    value.kind === "tenant"
      ? t(($) => $.scope.tenantHint)
      : value.kind === "workspace"
        ? t(($) => $.scope.workspaceHint)
        : t(($) => $.scope.projectHint);
  return (
    <div className="flex flex-col gap-2">
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-kind`}>{t(($) => $.scope.kindLabel)}</Label>
          <Select
            items={kindItems}
            value={value.kind}
            onValueChange={(next) => {
              const kind = String(next ?? "workspace") as CollabScopeKind;
              if (!COLLAB_SCOPE_KINDS.includes(kind)) return;
              onChange({ kind, projectId: kind === value.kind ? value.projectId : null });
            }}
            disabled={disabled}
          >
            <SelectTrigger
              id={`${idPrefix}-kind`}
              aria-label={t(($) => $.scope.kindLabel)}
              className="w-full"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {kindItems.map((item) => (
                <SelectItem key={item.value} value={item.value}>
                  {item.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        {value.kind === "project" ? (
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${idPrefix}-project`}>{t(($) => $.scope.projectLabel)}</Label>
            <Select
              items={projectItems}
              value={value.projectId ?? ""}
              onValueChange={(next) => {
                const projectId = String(next ?? "");
                onChange({ kind: "project", projectId: projectId || null });
              }}
              disabled={disabled}
            >
              <SelectTrigger
                id={`${idPrefix}-project`}
                aria-label={t(($) => $.scope.projectLabel)}
                className="w-full"
              >
                <SelectValue placeholder={t(($) => $.scope.projectPlaceholder)} />
              </SelectTrigger>
              <SelectContent>
                {projectItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        ) : null}
      </div>
      <p className="text-caption text-muted-foreground">{hint}</p>
    </div>
  );
}

export function CollabSinglePersonSelect({
  value,
  onChange,
  people,
  label,
  id,
  disabled,
}: {
  value: string;
  onChange: (next: string) => void;
  people: CollabPerson[];
  label: string;
  id: string;
  disabled?: boolean;
}) {
  const { t } = useT("collab_t04");
  const items = people.map((person) => ({
    value: person.id,
    label: person.name || person.email || person.id,
  }));
  if (people.length === 0) {
    return (
      <p className="text-caption text-muted-foreground">{t(($) => $.orgDetail.noPeople)}</p>
    );
  }
  return (
    <Select
      items={items}
      value={value}
      onValueChange={(next) => onChange(String(next ?? ""))}
      disabled={disabled}
    >
      <SelectTrigger id={id} aria-label={label} className="w-full">
        <SelectValue placeholder={t(($) => $.orgDetail.selectPerson)} />
      </SelectTrigger>
      <SelectContent>
        {items.map((item) => (
          <SelectItem key={item.value} value={item.value}>
            {item.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export function CollabPersonMultiPicker({
  people,
  selected,
  onChange,
  disabled,
  ariaLabelPrefix,
}: {
  people: CollabPerson[];
  selected: string[];
  onChange: (next: string[]) => void;
  disabled?: boolean;
  ariaLabelPrefix?: string;
}) {
  const { t } = useT("collab_t04");
  if (people.length === 0) {
    return (
      <p className="text-caption text-muted-foreground">{t(($) => $.orgDetail.noPeople)}</p>
    );
  }
  return (
    <div className="flex max-h-48 flex-col gap-2 overflow-y-auto rounded-input border border-input p-2">
      {people.map((person) => {
        const checked = selected.includes(person.id);
        return (
          <div
            key={person.id}
            className="flex items-center gap-2 rounded-sm px-1 py-0.5 text-body"
          >
            <Checkbox
              checked={checked}
              onCheckedChange={(next) => {
                if (next === true) {
                  if (!selected.includes(person.id)) onChange([...selected, person.id]);
                } else {
                  onChange(selected.filter((id) => id !== person.id));
                }
              }}
              disabled={disabled}
              aria-label={
                ariaLabelPrefix
                  ? `${ariaLabelPrefix}: ${person.name || person.email || person.id}`
                  : person.name || person.email || person.id
              }
            />
            <span className="min-w-0 select-none">
              <span className="block truncate">{person.name || person.email || person.id}</span>
              {person.email ? (
                <span className="block truncate text-caption text-muted-foreground">
                  {person.email}
                </span>
              ) : null}
            </span>
          </div>
        );
      })}
    </div>
  );
}

/** Small inline validation message rendered with role="alert". */
export function CollabValidation({
  message,
}: {
  message: string | null | undefined;
}) {
  if (!message) return null;
  return (
    <p role="alert" className="text-caption text-destructive">
      {message}
    </p>
  );
}

/** Permission notice shown when the server omitted management capabilities. */
export function CollabPermissionNotice({ className }: { className?: string }) {
  const { t } = useT("collab_t04");
  return (
    <Alert className={className}>
      <AlertCircle />
      <AlertTitle>{t(($) => $.errors.permissionTitle)}</AlertTitle>
      <AlertDescription>{t(($) => $.errors.DENIED)}</AlertDescription>
    </Alert>
  );
}

export function isArchivedState(state: string | null | undefined): boolean {
  return (state ?? "").toLowerCase() === "archived";
}

export function confirmButtonLabel(label: string, pending: boolean): React.ReactNode {
  return (
    <>
      {pending ? <CollabInlineSpinner /> : null}
      {label}
    </>
  );
}

export function CollabDialogFooter({
  children,
}: {
  children: React.ReactNode;
}) {
  return <div className="flex flex-wrap justify-end gap-2">{children}</div>;
}

export function CollabCancelButton({
  onClick,
  disabled,
}: {
  onClick: () => void;
  disabled?: boolean;
}) {
  const { t } = useT("collab_t04");
  return (
    <Button type="button" variant="outline" onClick={onClick} disabled={disabled}>
      {t(($) => $.common.cancel)}
    </Button>
  );
}
