"use client";

import { getActiveLocale } from "../i18n/locale-state";

import * as React from "react";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { ApiError, errorCode } from "@multica/core/api/errors";
import { tenantErrorKey } from "@multica/core/tenant/errors";
import type { TenantStatus } from "@multica/core/tenant/schema";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(i18n: LooseI18n, key: string): string {
  const value = i18n.t(key, { ns: "tenant" });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolve an API error to a localized sentence from the `tenant` bundle. */
export function tenantErrorText(t: (key: unknown) => string, i18n: LooseI18n, error: unknown): string {
  const code = errorCode(error);
  const key = tenantErrorKey(code);
  if (key) {
    const translated = dynamicKey(i18n, `errors.${key}`);
    if (translated) return translated;
  }
  if (error instanceof ApiError && error.status === 0) {
    const network = dynamicKey(i18n, "errors.network");
    if (network) return network;
  }
  if (!code && error instanceof ApiError && error.status === 405) {
    const readOnly = dynamicKey(i18n, "errors.method_not_allowed");
    if (readOnly) return readOnly;
  }
  return dynamicKey(i18n, "errors.generic") || (t as (key: unknown) => string)(() => "Error");
}

/** Dynamic lookup for enum labels (status.*, scope.*, roles.*) in the tenant bundle. */
export function useTenantLabel() {
  const { i18n } = useT("tenant");
  return React.useCallback(
    (key: string) => dynamicKey(i18n as unknown as LooseI18n, key) || key,
    [i18n],
  );
}

export function useTenantErrorText() {
  const { t, i18n } = useT("tenant");
  return React.useCallback(
    (error: unknown) => tenantErrorText(t as unknown as (key: unknown) => string, i18n as unknown as LooseI18n, error),
    [t, i18n],
  );
}

const TENANT_STATUS_VARIANT: Record<TenantStatus, NonNullable<BadgeProps["variant"]>> = {
  active: "success",
  pending_admin: "warning",
  pending_review: "warning",
  pending_verification: "neutral",
  rejected: "destructive",
  suspended: "destructive",
};

export function TenantStatusBadge({ status }: { status: string }) {
  const { i18n } = useT("tenant");
  const known = (Object.keys(TENANT_STATUS_VARIANT) as string[]).includes(status);
  const label = dynamicKey(i18n as unknown as LooseI18n, `status.tenant.${status}`) || status;
  return (
    <Badge variant={known ? TENANT_STATUS_VARIANT[status as TenantStatus] : "neutral"}>
      {label}
    </Badge>
  );
}

export function RoleBadge({ role }: { role: string | null | undefined }) {
  const { i18n } = useT("tenant");
  const lang = i18n as unknown as LooseI18n;
  if (!role) return <Badge variant="neutral">{dynamicKey(lang, "common.unknown")}</Badge>;
  const variant =
    role === "admin" || role === "owner" ? "info" : role === "guest" ? "warning" : "neutral";
  return (
    <Badge variant={variant}>{dynamicKey(lang, `roles.${role}`) || role}</Badge>
  );
}

export function ScopeBadge({ scope }: { scope: string | null | undefined }) {
  const { i18n } = useT("tenant");
  if (!scope) return null;
  const lang = i18n as unknown as LooseI18n;
  const variant =
    scope === "tenant"
      ? "category"
      : scope === "workspace"
        ? "info"
        : scope === "project"
          ? "success"
          : "neutral";
  return <Badge variant={variant}>{dynamicKey(lang, `scope.${scope}`) || scope}</Badge>;
}

export function AgentLifecycleBadge({ status }: { status: string | null | undefined }) {
  const { i18n } = useT("tenant");
  if (!status) return null;
  const lang = i18n as unknown as LooseI18n;
  const variant =
    status === "paused_pending_transfer"
      ? "warning"
      : status === "active"
        ? "success"
        : status === "suspended"
          ? "destructive"
          : "neutral";
  return (
    <Badge variant={variant}>{dynamicKey(lang, `status.agent.${status}`) || status}</Badge>
  );
}

export function ErrorNotice({
  error,
  onRetry,
  className,
}: {
  error: unknown;
  onRetry?: () => void;
  className?: string;
}) {
  const { t } = useT("tenant");
  const message = useTenantErrorText()(error);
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
      </AlertDescription>
    </Alert>
  );
}

export function LoadingBlock({ className }: { className?: string }) {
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

export function EmptyBlock({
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

export function PageHeader({
  title,
  subtitle,
  back,
  actions,
}: {
  title: string;
  subtitle?: string;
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

export function LogModeBanner() {
  const { t } = useT("tenant");
  return (
    <Alert>
      <AlertCircle />
      <AlertTitle>{t(($) => $.config.channelLogMode)}</AlertTitle>
      <AlertDescription>{t(($) => $.config.logModeBanner)}</AlertDescription>
    </Alert>
  );
}

export function MigrationModeBanner() {
  const { t } = useT("tenant");
  return (
    <Alert>
      <AlertCircle />
      <AlertTitle>{t(($) => $.config.migrationBanner)}</AlertTitle>
    </Alert>
  );
}

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString(getActiveLocale());
}

export function tenantRoleOf(
  tenants: Array<{ id: string; role: "admin" | "member" | null }> | undefined,
  tenantId: string,
): "admin" | "member" | null {
  return tenants?.find((item) => item.id === tenantId)?.role ?? null;
}
