"use client";

import * as React from "react";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
} from "@multica/ui/components/ui/empty";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { ApiError, errorCode } from "@multica/core/api/errors";
import { collabErrorKey } from "@multica/core/collab/errors";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(i18n: LooseI18n, key: string): string {
  const value = i18n.t(key, { ns: "collab" });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolve an API error to a localized sentence from the `collab` bundle. */
export function useCollabErrorText() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (error: unknown) => {
      const lang = i18n as unknown as LooseI18n;
      const code = errorCode(error);
      const key = collabErrorKey(code);
      if (key) {
        const translated = dynamicKey(lang, key);
        if (translated) return translated;
      }
      if (error instanceof ApiError && error.status === 0) {
        const network = dynamicKey(lang, "errors.network");
        if (network) return network;
      }
      // fetch() rejects with a TypeError when the network is unreachable; the
      // ApiClient propagates it as-is rather than wrapping it in ApiError.
      if (error instanceof TypeError) {
        const network = dynamicKey(lang, "errors.network");
        if (network) return network;
      }
      return dynamicKey(lang, "errors.generic") || String(error);
    },
    [i18n],
  );
}

export function useCollabLabel() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (key: string, fallback?: string) =>
      dynamicKey(i18n as unknown as LooseI18n, key) || fallback || key,
    [i18n],
  );
}

const SYNC_STATUS_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  pending: "warning",
  success: "success",
  failed: "destructive",
  skipped_stale: "info",
};

export function SyncStatusBadge({ status }: { status: string }) {
  const label = useCollabLabel();
  const variant = SYNC_STATUS_VARIANT[status] ?? "neutral";
  return <Badge variant={variant}>{label(`status.${status}`, status)}</Badge>;
}

/** Explicit read-only marker for master data projected from demand management. */
export function ReadOnlySourceBadge() {
  const { t } = useT("collab");
  return (
    <Badge variant="neutral" data-testid="read-only-source">
      {t(($) => $.readOnly.badge)}
    </Badge>
  );
}

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString();
}

export function shortId(value: string | null | undefined, length = 8): string {
  if (!value) return "—";
  return value.length > length ? `${value.slice(0, length)}…` : value;
}

export function PageHeader({
  title,
  subtitle,
  actions,
}: {
  title: string;
  subtitle?: string;
  actions?: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1.5">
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

export function LoadingBlock({ className }: { className?: string }) {
  const { t } = useT("collab");
  return (
    <div
      className={cn("flex flex-col gap-3", className)}
      role="status"
      aria-live="polite"
      aria-label={t(($) => $.common.loading)}
    >
      <Skeleton className="h-8 w-48" />
      <Skeleton className="h-4 w-full max-w-xl" />
      <Skeleton className="h-4 w-full max-w-md" />
    </div>
  );
}

export function InlineSpinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-4 animate-spin", className)} />;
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
  const { t } = useT("collab");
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
      </AlertDescription>
    </Alert>
  );
}

export function EmptyBlock({
  title,
  description,
}: {
  title: string;
  description?: string;
}) {
  return (
    <Empty framed className="py-10">
      <EmptyHeader>
        <EmptyTitle>{title}</EmptyTitle>
        {description ? <EmptyDescription>{description}</EmptyDescription> : null}
      </EmptyHeader>
    </Empty>
  );
}
