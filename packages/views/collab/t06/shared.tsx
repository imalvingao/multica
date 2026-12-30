"use client";

import { getActiveLocale } from "../../i18n/locale-state";

import * as React from "react";
import { AlertCircle, History, Loader2, RefreshCw, TriangleAlert } from "@multica/ui/icons";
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
import { ApiError, errorCode } from "@multica/core/api/errors";
import {
  eventActorTypeKey,
  eventCategory,
  eventSourceKey,
  eventTypeKey,
  type FailureKind,
} from "@multica/core/collab/t06/events";
import { collabErrorKey } from "@multica/core/collab/t06/errors";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(i18n: LooseI18n, key: string): string {
  const value = i18n.t(key, { ns: "collab_t06" });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolve an API error to a localized sentence from the `collab` bundle. */
export function useCollabErrorText() {
  const { i18n } = useT("collab_t06");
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
  const { i18n } = useT("collab_t06");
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
  const { t } = useT("collab_t06");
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
  return date.toLocaleString(getActiveLocale());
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
  const { t } = useT("collab_t06");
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
  return <Loader2 className={cn("size-4 animate-spin motion-reduce:animate-none", className)} />;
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
  const { t } = useT("collab_t06");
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

/** Dynamic lookup in the `collab` namespace, falling back when a key is absent. */
export function collabText(i18n: unknown, key: string, fallback = ""): string {
  const loose = i18n as LooseI18n;
  if (!loose || typeof loose.t !== "function") return fallback;
  const value = loose.t(key, { ns: "collab_t06" });
  return typeof value === "string" && value.length > 0 && value !== key ? value : fallback;
}

export function useCollabLabels() {
  const { i18n } = useT("collab_t06");
  return React.useMemo(() => {
    const lookup = (key: string, fallback = "") => collabText(i18n, key, fallback);
    return {
      entity: (type: string) => lookup(`entity.${type}`, type),
      source: (source: string) => lookup(`source.${source}`, source || lookup("sourceUnknown")),
      actorType: (type: string) => lookup(`actorType.${type}`, type || lookup("actorUnknown")),
      eventType: (type: string) => {
        const key = eventTypeKey(type);
        return key ? lookup(`eventType.${key}`, type) : type || lookup("eventType.unknown");
      },
      category: (type: string) => {
        const category = eventCategory(type);
        return lookup(`category.${category}`, category);
      },
      failureKind: (kind: FailureKind) => lookup(`failureKind.${kind}`, kind.replace(/_/g, " ")),
      field: (field: string) => lookup(`field.${field.replace(/\./g, "_")}`, field),
      evidenceKind: (kind: string) => lookup(`evidence.${kind}`, kind),
      contextSection: (section: string) => lookup(`context.sections.${section}`, section),
      auditCategory: (category: string) => lookup(`audit.category.${category}`, category),
      auditResult: (result: string) => lookup(`audit.result.${result}`, result),
    };
  }, [i18n]);
}

/** Human-readable summary of any read error for tests and fallback copy. */
export function collabErrorDetails(error: unknown): {
  code: string | null;
  status: number | null;
  traceId: string | null;
  retryable: boolean;
} {
  const body =
    error instanceof ApiError && error.body && typeof error.body === "object"
      ? (error.body as Record<string, unknown>)
      : null;
  const code = errorCode(error) ?? (typeof body?.code === "string" ? body.code : null);
  const traceId = typeof body?.trace_id === "string" && body.trace_id ? body.trace_id : null;
  const retryable = body?.retryable === true;
  return {
    code,
    status: error instanceof ApiError ? error.status : null,
    traceId,
    retryable,
  };
}

function errorMessage(i18n: unknown, details: ReturnType<typeof collabErrorDetails>): string {
  const generic = collabText(i18n, "traceErrors.generic", "The request failed.");
  let key: string | null = null;
  if (details.code) key = details.code;
  else if (details.status === 0) key = "network";
  else if (details.status === 401) key = "UNAUTHENTICATED";
  else if (details.status === 403) key = "DENIED";
  else if (details.status === 404) key = "NOT_FOUND";
  else if (details.status === 409) key = "REV_CONFLICT";
  if (!key) return generic;
  return collabText(i18n, `traceErrors.${key}`, generic);
}

/**
 * Read-side error state mapped from the contract error catalog:
 * - 401 UNAUTHENTICATED / 403 DENIED|HUMAN_REQUIRED / 404 NOT_FOUND render an
 *   access block (no existence leak for hidden objects);
 * - 409 REV_CONFLICT asks for a reload;
 * - retryable/server/network failures render an error notice with retry.
 */
export function CollabErrorNotice({
  error,
  onRetry,
  onReload,
  title,
}: {
  error: unknown;
  onRetry?: () => void;
  onReload?: () => void;
  title?: string;
}) {
  const { t, i18n } = useT("collab_t06");
  const details = collabErrorDetails(error);
  const message = errorMessage(i18n, details);
  const reload = onReload ?? onRetry;

  const traceLine = details.traceId ? (
    <p className="text-caption text-muted-foreground">
      {t(($) => $.traceErrors.traceId)}: <span className="font-mono">{details.traceId}</span>
    </p>
  ) : null;

  if (details.status === 401 || details.code === "UNAUTHENTICATED") {
    return (
      <div className="flex flex-col gap-2">
        <EmptyBlock
          title={t(($) => $.traceErrors.unauthTitle)}
          description={t(($) => $.traceErrors.unauthDescription)}
          action={
            onRetry ? (
              <Button type="button" variant="outline" size="sm" onClick={onRetry}>
                <RefreshCw className="size-4" />
                {t(($) => $.common.refresh)}
              </Button>
            ) : undefined
          }
        />
        {traceLine}
      </div>
    );
  }

  if (details.status === 403 || details.code === "DENIED" || details.code === "HUMAN_REQUIRED") {
    return (
      <div className="flex flex-col gap-2">
        <EmptyBlock
          title={title ?? t(($) => $.traceErrors.permissionTitle)}
          description={message || t(($) => $.traceErrors.permissionDescription)}
          action={
            reload ? (
              <Button type="button" variant="outline" size="sm" onClick={reload}>
                <RefreshCw className="size-4" />
                {t(($) => $.common.refresh)}
              </Button>
            ) : undefined
          }
        />
        {traceLine}
      </div>
    );
  }

  if (details.status === 404 || details.code === "NOT_FOUND") {
    return (
      <div className="flex flex-col gap-2">
        <EmptyBlock
          title={t(($) => $.traceErrors.notFoundTitle)}
          description={message || t(($) => $.traceErrors.notFoundDescription)}
          action={
            reload ? (
              <Button type="button" variant="outline" size="sm" onClick={reload}>
                <RefreshCw className="size-4" />
                {t(($) => $.common.reload)}
              </Button>
            ) : undefined
          }
        />
        {traceLine}
      </div>
    );
  }

  if (details.status === 409 || details.code === "REV_CONFLICT") {
    return (
      <div role="alert" className="flex flex-col gap-2">
        <Alert>
          <TriangleAlert />
          <AlertTitle>{t(($) => $.traceErrors.conflictTitle)}</AlertTitle>
          <AlertDescription>
            <span>{t(($) => $.traceErrors.conflictDescription)}</span>
            {reload ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="ml-2"
                onClick={reload}
              >
                <RefreshCw className="size-4" />
                {t(($) => $.common.reload)}
              </Button>
            ) : null}
          </AlertDescription>
        </Alert>
        {traceLine}
      </div>
    );
  }

  return (
    <div role="alert" className="flex flex-col gap-2">
      <Alert variant="destructive">
        <AlertCircle />
        <AlertTitle>{title ?? t(($) => $.common.error)}</AlertTitle>
        <AlertDescription>
          <span>{message}</span>
          {onRetry ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="ml-2"
              onClick={onRetry}
            >
              <RefreshCw className="size-4" />
              {t(($) => $.common.retry)}
            </Button>
          ) : null}
        </AlertDescription>
      </Alert>
      {traceLine}
    </div>
  );
}

export function CollabLoading({ label }: { label: string }) {
  return (
    <div
      role="status"
      aria-live="polite"
      className="flex items-center gap-2 rounded-lg border border-dashed px-4 py-8 text-body text-muted-foreground"
    >
      <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
      <span>{label}</span>
    </div>
  );
}

export function ReadOnlyNotice({ title, description }: { title: string; description: string }) {
  return (
    <Alert>
      <History />
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{description}</AlertDescription>
    </Alert>
  );
}

export function ShortId({ value }: { value: string }) {
  if (!value) return <span>—</span>;
  const short = value.length > 12 ? `${value.slice(0, 8)}…` : value;
  return (
    <span className="font-mono text-caption" title={value}>
      {short}
    </span>
  );
}

export function JsonBlock({ value }: { value: unknown }) {
  let text: string;
  try {
    text = JSON.stringify(value ?? null, null, 2);
  } catch {
    text = String(value);
  }
  return (
    <pre className="max-h-72 overflow-auto rounded-md border bg-muted/40 p-3 text-caption whitespace-pre-wrap break-all">
      {text}
    </pre>
  );
}

export function categoryBadgeVariant(type: string): NonNullable<BadgeProps["variant"]> {
  switch (eventCategory(type)) {
    case "requirement":
    case "baseline":
      return "category";
    case "solution":
      return "info";
    case "handover":
    case "gate":
      return "info";
    case "planning":
      return "neutral";
    case "correction":
      return "warning";
    case "delivery":
      return "success";
    case "failure":
      return "destructive";
    default:
      return "outline";
  }
}

export function failureBadgeVariant(kind: FailureKind): NonNullable<BadgeProps["variant"]> {
  return kind === "sync_failed" || kind === "role_unmapped" || kind === "agent_failed"
    ? "destructive"
    : "warning";
}

export function SourceBadge({ source }: { source: string }) {
  const labels = useCollabLabels();
  const key = eventSourceKey(source);
  return (
    <Badge variant={key === "execution" ? "success" : "info"}>
      {labels.source(source)}
    </Badge>
  );
}

export function ActorTypeBadge({ type }: { type: string }) {
  const labels = useCollabLabels();
  const key = eventActorTypeKey(type);
  const variant = key === "agent" ? "category" : key === "system" ? "neutral" : key === "user" ? "info" : "outline";
  return <Badge variant={variant}>{labels.actorType(type)}</Badge>;
}

export function FailureBadge({ kind }: { kind: FailureKind }) {
  const labels = useCollabLabels();
  return (
    <Badge variant={failureBadgeVariant(kind)} dot>
      {labels.failureKind(kind)}
    </Badge>
  );
}

/** Trigger a browser download for an exported CSV blob. */
export function saveBlob(blob: Blob, filename: string): boolean {
  if (typeof URL === "undefined" || typeof URL.createObjectURL !== "function") return false;
  const url = URL.createObjectURL(blob);
  if (!url) return false;
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  anchor.style.display = "none";
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  try {
    URL.revokeObjectURL(url);
  } catch {
    // Revocation is best-effort; older environments may not expose it.
  }
  return true;
}

export function exportDateStamp(): string {
  const now = new Date();
  const iso = Number.isNaN(now.getTime()) ? "unknown" : now.toISOString();
  return iso.slice(0, 10);
}
