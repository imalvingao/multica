"use client";

import { getActiveLocale } from "../../i18n/locale-state";

import * as React from "react";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { ApiError } from "@multica/core/api/errors";
import { useAuthStore } from "@multica/core/auth";
import {
  collabErrorInfo,
  collabErrorKey,
} from "@multica/core/collab/t10/errors";
import type { CollabCacheContext } from "@multica/core/collab/t10/queries";
import { normalizeScope } from "@multica/core/collab/t10/schema";
import type { CollabScope, ScopeKind } from "@multica/core/collab/t10/types";
import {
  VALIDATION_KEYS,
  validateScope,
  type ValidationIssueMap,
  type ValidationReason,
  type ScopeField,
} from "@multica/core/collab/t10/validation";
import {
  paths,
  useCurrentWorkspace,
  useWorkspaceSlug,
} from "@multica/core/paths";
import { useCurrentTenantId, useTenantGeneration } from "@multica/core/tenant/store";
import { useT } from "../../i18n";
import { useOptionalNavigation } from "../../navigation";

/**
 * Internal link that uses the injected navigation adapter when present
 * (web/desktop SPA) and falls back to native anchor behavior otherwise.
 */
export function CollabLink({
  href,
  children,
  className,
  onClick,
  ...props
}: React.AnchorHTMLAttributes<HTMLAnchorElement> & { href: string }) {
  const navigation = useOptionalNavigation();
  return (
    <a
      {...props}
      href={href}
      className={className}
      onClick={(event) => {
        onClick?.(event);
        if (event.defaultPrevented || !navigation) return;
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        if (event.button !== 0) return;
        event.preventDefault();
        navigation.push(href);
      }}
    >
      {children}
    </a>
  );
}

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(i18n: LooseI18n, key: string, options?: Record<string, unknown>): string {
  const value = i18n.t(key, { ns: "collab_t10", ...(options ?? {}) });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Translate a dynamic key (states, errors, roles) inside the `collab` bundle. */
export function useCollabLabel() {
  const { i18n } = useT("collab_t10");
  return React.useCallback(
    (key: string, options?: Record<string, unknown>) =>
      dynamicKey(i18n as unknown as LooseI18n, key, options) || key,
    [i18n],
  );
}

/** Resolve any API error into a localized collab message. */
export function collabErrorText(
  i18n: LooseI18n,
  error: unknown,
): string {
  const info = collabErrorInfo(error);
  const key = collabErrorKey(info.code, info.field, info.message);
  if (key) {
    const translated = dynamicKey(i18n, key);
    if (translated) return translated;
  }
  if (error instanceof ApiError && error.status === 0) {
    const network = dynamicKey(i18n, "errors.network");
    if (network) return network;
  }
  return dynamicKey(i18n, "errors.generic") || info.message || "Error";
}

export function useCollabErrorText() {
  const { i18n } = useT("collab_t10");
  return React.useCallback(
    (error: unknown) => collabErrorText(i18n as unknown as LooseI18n, error),
    [i18n],
  );
}

export function useCollabErrorKey() {
  return React.useCallback((error: unknown) => {
    const info = collabErrorInfo(error);
    return collabErrorKey(info.code, info.field, info.message);
  }, []);
}

export function useCollabValidationText() {
  const label = useCollabLabel();
  return React.useCallback(
    (reason: ValidationReason) => label(VALIDATION_KEYS[reason]),
    [label],
  );
}

export function attachmentValidationTextKey(code: string): string {
  return code === "svg_forbidden" ? "attachments.svgForbidden" : "attachments.tooLarge";
}

export function useCollabAttachmentErrorText() {
  const label = useCollabLabel();
  return React.useCallback(
    (code: string) => label(attachmentValidationTextKey(code)),
    [label],
  );
}

/** Base cache context: actor identity + permission version. */
export function useCollabBaseContext(): CollabCacheContext {
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const permissionVersion = useTenantGeneration();
  return React.useMemo(
    () => ({ userId, permissionVersion }),
    [userId, permissionVersion],
  );
}

/** Cache context for scope-bound queries (includes tenant/workspace/project). */
export function useCollabScopeContext(scope: CollabScope | null): CollabCacheContext {
  const base = useCollabBaseContext();
  return React.useMemo(() => {
    if (!scope) return base;
    const normalized = normalizeScope(scope);
    return {
      ...base,
      tenantId: normalized.tenant_id || null,
      workspaceId: normalized.workspace_id ?? null,
      projectId: normalized.project_id ?? null,
    };
  }, [base, scope]);
}

/**
 * Derive the default collaboration scope from the current workspace/tenant.
 * Returns null when neither has resolved yet (e.g. tenant console context).
 */
export function useDefaultCollabScope(): CollabScope | null {
  const workspace = useCurrentWorkspace();
  const currentTenantId = useCurrentTenantId();
  const tenantId = workspace?.tenant_id ?? currentTenantId ?? "";
  if (!tenantId) return null;
  if (workspace?.id) {
    return {
      kind: "workspace",
      tenant_id: tenantId,
      workspace_id: workspace.id,
    };
  }
  return { kind: "tenant", tenant_id: tenantId };
}

export function useCollabLinks() {
  const slug = useWorkspaceSlug();
  return React.useMemo(() => {
    const ws = slug ? paths.workspace(slug) : null;
    return {
      list: ws ? ws.collabRequirements() : "/collab/requirements",
      create: ws ? ws.collabNew() : "/collab/new",
      detail: (id: string) =>
        ws ? ws.collabRequirement(id) : `/collab/requirements/${encodeURIComponent(id)}`,
    };
  }, [slug]);
}

const STATE_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  draft: "neutral",
  clarifying: "info",
  reviewing: "warning",
  to_baseline_confirm: "warning",
  baselined: "success",
  handing_over: "info",
  in_development: "info",
  accepting: "warning",
  done: "success",
  closed: "neutral",
};

export function RequirementStateBadge({ state }: { state: string | null | undefined }) {
  const label = useCollabLabel();
  if (!state) return <Badge variant="neutral">—</Badge>;
  return (
    <Badge variant={STATE_VARIANT[state] ?? "neutral"}>
      {label(`state.${state}`)}
    </Badge>
  );
}

export function ScopeBadge({ scope }: { scope: CollabScope | null | undefined }) {
  const label = useCollabLabel();
  if (!scope) return null;
  return <Badge variant="category">{label(`scope.${scope.kind}`)}</Badge>;
}

export function CollabShell({
  children,
  className,
}: {
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("mx-auto flex w-full max-w-6xl flex-col gap-6 p-4 md:p-6", className)}>
      {children}
    </div>
  );
}

export function CollabPageHeader({
  title,
  subtitle,
  back,
  actions,
}: {
  title: React.ReactNode;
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
        {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
      </div>
    </div>
  );
}

export function CollabErrorNotice({
  error,
  onRetry,
  action,
  className,
}: {
  error: unknown;
  onRetry?: () => void;
  action?: React.ReactNode;
  className?: string;
}) {
  const { t } = useT("collab_t10");
  const message = useCollabErrorText()(error);
  return (
    <Alert variant="destructive" className={className}>
      <AlertCircle />
      <AlertTitle>{t(($) => $.common.error)}</AlertTitle>
      <AlertDescription>
        <span>{message}</span>
        {onRetry ? (
          <button
            type="button"
            onClick={onRetry}
            className="ml-2 underline underline-offset-4"
          >
            {t(($) => $.common.retry)}
          </button>
        ) : null}
        {action}
      </AlertDescription>
    </Alert>
  );
}

export function CollabLoadingBlock({ className }: { className?: string }) {
  return (
    <div className={cn("flex flex-col gap-3", className)} role="status" aria-live="polite">
      <Skeleton className="h-8 w-48" />
      <Skeleton className="h-4 w-full max-w-xl" />
      <Skeleton className="h-4 w-full max-w-md" />
    </div>
  );
}

export function InlineSpinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-4 animate-spin motion-reduce:animate-none", className)} />;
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

export function CollabSection({
  title,
  description,
  actions,
  children,
}: {
  title: string;
  description?: string;
  actions?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <CardTitle>{title}</CardTitle>
            {description ? <CardDescription>{description}</CardDescription> : null}
          </div>
          {actions ? <div className="flex items-center gap-2">{actions}</div> : null}
        </div>
      </CardHeader>
      <CardContent>{children}</CardContent>
    </Card>
  );
}

export function FieldError({ message }: { message?: string | null }) {
  if (!message) return null;
  return (
    <p className="text-caption text-destructive" role="alert">
      {message}
    </p>
  );
}

const NATIVE_SELECT_CLASS =
  "h-8 w-full min-w-0 rounded-input border border-input bg-transparent px-2.5 py-1 text-title-sm outline-none transition-colors hover:border-ring/70 focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:bg-input/50 disabled:opacity-50 aria-invalid:border-destructive md:text-body dark:bg-input/30";

export function NativeSelect({
  className,
  ...props
}: React.ComponentProps<"select">) {
  return <select {...props} className={cn(NATIVE_SELECT_CLASS, className)} />;
}

const SCOPE_FIELDS: ScopeField[] = ["tenant_id", "workspace_id", "project_id"];

/**
 * Scope editor used by the list filter and the create form. `issues` uses the
 * `scope.<field>` keys produced by `validateCreateRequirement`.
 */
export function ScopeFields({
  value,
  onChange,
  issues,
  disabled,
  idPrefix = "collab-scope",
}: {
  value: CollabScope;
  onChange: (scope: CollabScope) => void;
  issues?: ValidationIssueMap;
  disabled?: boolean;
  idPrefix?: string;
}) {
  const { t } = useT("collab_t10");
  const label = useCollabLabel();
  const validationText = useCollabValidationText();

  const errors = React.useMemo(() => {
    const map: Partial<Record<ScopeField, string>> = {};
    if (issues) {
      for (const field of SCOPE_FIELDS) {
        const reason = issues[`scope.${field}`];
        if (reason) map[field] = validationText(reason);
      }
    }
    return map;
  }, [issues, validationText]);

  const update = (patch: Partial<CollabScope>) => {
    onChange({ ...value, ...patch });
  };

  return (
    <div className="grid gap-3 md:grid-cols-2">
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-kind`}>{t(($) => $.scope.kind)}</Label>
        <NativeSelect
          id={`${idPrefix}-kind`}
          value={value.kind}
          disabled={disabled}
          onChange={(event) =>
            update({ kind: event.target.value as ScopeKind })
          }
        >
          <option value="tenant">{label("scope.tenant")}</option>
          <option value="workspace">{label("scope.workspace")}</option>
          <option value="project">{label("scope.project")}</option>
        </NativeSelect>
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${idPrefix}-tenant`}>{t(($) => $.scope.tenantId)}</Label>
        <Input
          id={`${idPrefix}-tenant`}
          value={value.tenant_id}
          disabled={disabled}
          aria-invalid={errors.tenant_id ? true : undefined}
          onChange={(event) => update({ tenant_id: event.target.value })}
        />
        <FieldError message={errors.tenant_id} />
      </div>
      {(value.kind === "workspace" || value.kind === "project") && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-workspace`}>{t(($) => $.scope.workspaceId)}</Label>
          <Input
            id={`${idPrefix}-workspace`}
            value={value.workspace_id ?? ""}
            disabled={disabled}
            aria-invalid={errors.workspace_id ? true : undefined}
            onChange={(event) => update({ workspace_id: event.target.value })}
          />
          <FieldError message={errors.workspace_id} />
        </div>
      )}
      {value.kind === "project" && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${idPrefix}-project`}>{t(($) => $.scope.projectId)}</Label>
          <Input
            id={`${idPrefix}-project`}
            value={value.project_id ?? ""}
            disabled={disabled}
            aria-invalid={errors.project_id ? true : undefined}
            onChange={(event) => update({ project_id: event.target.value })}
          />
          <FieldError message={errors.project_id} />
        </div>
      )}
    </div>
  );
}

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString(getActiveLocale());
}

export function formatBytes(size: number | null | undefined): string {
  if (!size || size <= 0) return "0 B";
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`;
  return `${(size / (1024 * 1024)).toFixed(1)} MB`;
}

export function valueText(value: unknown): string {
  if (value === undefined || value === null || value === "") return "—";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (Array.isArray(value)) {
    return value.length > 0 ? value.map((item) => valueText(item)).join(", ") : "—";
  }
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

export { validateScope };
