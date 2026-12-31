"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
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
  normalizeBindingMode,
  scopeLabelKey,
  type CollabScope,
  type CollabScopeKind,
} from "@multica/core/collab/t04/schema";
import { bindingListQueryOptions } from "@multica/core/collab/t04/queries";
import { useT } from "../../i18n";
import { EntityPicker, ScopePicker } from "../pickers";
import type { CollabViewContext } from "./context";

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
  workspaceId?: string | null;
  projectId: string | null;
}

export function defaultScopeChoice(kind: CollabScopeKind = "workspace"): ScopeChoice {
  return { kind, workspaceId: null, projectId: null };
}

/** Map a t04 collab scope to the shared picker scope shape. */
export function toCollabPickerScope(scope: CollabScope | null | undefined) {
  if (!scope || !scope.tenant_id) return null;
  const kind: "tenant" | "workspace" | "project" =
    scope.kind === "project" ? "project" : scope.kind === "workspace" ? "workspace" : "tenant";
  return {
    kind,
    tenantId: scope.tenant_id,
    workspaceId: scope.workspace_id ?? "",
    projectId: scope.project_id ?? "",
  };
}

/**
 * Role suggestions for the free-text role combobox: roles from bindings that
 * are visible in the active scope plus any roles already present on the form
 * or record. Historical custom roles remain selectable.
 */
export function useCollabRoleSuggestions(
  ctx: Pick<CollabViewContext, "queryContext" | "tenantId">,
  scope: CollabScope | null | undefined,
  extra: Array<string | null | undefined> = [],
  enabled = true,
): string[] {
  const bindingsQuery = useQuery({
    ...bindingListQueryOptions(
      ctx.queryContext,
      scope ? { scope } : undefined,
      enabled && Boolean(ctx.tenantId) && Boolean(scope),
    ),
  });
  return React.useMemo(() => {
    const seen = new Set<string>();
    const roles: string[] = [];
    const add = (raw: string | null | undefined) => {
      const value = (raw ?? "").trim();
      if (!value || seen.has(value)) return;
      seen.add(value);
      roles.push(value);
    };
    for (const binding of bindingsQuery.data?.items ?? []) add(binding.role);
    for (const role of extra) add(role);
    return roles;
  }, [bindingsQuery.data, extra]);
}

export function CollabScopeSelect({
  value,
  onChange,
  tenantId,
  workspaceId,
  idPrefix,
  disabled,
}: {
  value: ScopeChoice;
  onChange: (next: ScopeChoice) => void;
  tenantId: string | null;
  workspaceId?: string | null;
  idPrefix: string;
  disabled?: boolean;
}) {
  const { t } = useT("collab_t04");
  const pickerValue = {
    kind: value.kind,
    tenantId: tenantId ?? "",
    workspaceId: value.workspaceId || workspaceId || "",
    projectId: value.kind === "project" ? value.projectId ?? "" : "",
  };
  return (
    <ScopePicker
      idPrefix={idPrefix}
      kindLabel={t(($) => $.scope.kindLabel)}
      value={pickerValue}
      disabled={disabled || !tenantId}
      onChange={(next) => {
        const kind = next.kind as CollabScopeKind;
        onChange({
          kind,
          workspaceId: next.workspaceId || null,
          projectId: kind === "project" ? next.projectId || null : null,
        });
      }}
    />
  );
}

export function CollabSinglePersonSelect({
  value,
  onChange,
  label,
  id,
  disabled,
  tenantId,
  workspaceId,
  excludeIds,
}: {
  value: string;
  onChange: (next: string) => void;
  label: string;
  id: string;
  disabled?: boolean;
  tenantId?: string | null;
  workspaceId?: string | null;
  excludeIds?: string[];
}) {
  const { t } = useT("collab_t04");
  const scope = tenantId
    ? {
        kind: workspaceId ? ("workspace" as const) : ("tenant" as const),
        tenantId,
        workspaceId: workspaceId ?? "",
      }
    : null;
  return (
    <EntityPicker
      id={id}
      idPrefix={id}
      kind="user"
      scope={scope}
      workspaceId={workspaceId}
      filters={excludeIds && excludeIds.length > 0 ? { excludeIds } : undefined}
      value={value ? { kind: "user", id: value } : null}
      onChange={(next) => {
        const picked = Array.isArray(next) ? next[0] : next;
        onChange(picked?.id ?? "");
      }}
      disabled={disabled}
      aria-label={label}
      placeholder={t(($) => $.orgDetail.selectPerson)}
    />
  );
}

export function CollabPersonMultiPicker({
  selected,
  onChange,
  disabled,
  ariaLabelPrefix,
  tenantId,
  workspaceId,
}: {
  selected: string[];
  onChange: (next: string[]) => void;
  disabled?: boolean;
  ariaLabelPrefix?: string;
  tenantId?: string | null;
  workspaceId?: string | null;
}) {
  const { t } = useT("collab_t04");
  const scope = tenantId
    ? {
        kind: workspaceId ? ("workspace" as const) : ("tenant" as const),
        tenantId,
        workspaceId: workspaceId ?? "",
      }
    : null;
  return (
    <EntityPicker
      kind="user"
      multiple
      scope={scope}
      workspaceId={workspaceId}
      value={selected.map((id) => ({ kind: "user", id }))}
      onChange={(next) => {
        const list = Array.isArray(next) ? next : next ? [next] : [];
        onChange(list.map((item) => item.id));
      }}
      disabled={disabled}
      aria-label={ariaLabelPrefix ?? t(($) => $.requirement.peopleLabel)}
      placeholder={t(($) => $.orgDetail.selectPerson)}
    />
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
