"use client";

import { getActiveLocale } from "../i18n/locale-state";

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
import { collabNoticeErrorKey } from "@multica/core/collab/notices-errors";
import type { Notice } from "@multica/core/collab/notices-schema";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { CollapsedNavTrigger } from "../layout/page-header";

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicCollabKey(i18n: LooseI18n, key: string): string {
  const value = i18n.t(key, { ns: "collab" });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolves a notices API error to a localized sentence from the `collab` bundle. */
export function useNoticeErrorText() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (error: unknown) => {
      const lang = i18n as unknown as LooseI18n;
      const code = errorCode(error);
      const key = collabNoticeErrorKey(code);
      if (key) {
        const translated = dynamicCollabKey(lang, key);
        if (translated) return translated;
      }
      if (error instanceof ApiError && error.status === 0) {
        const network = dynamicCollabKey(lang, "errors.network");
        if (network) return network;
      }
      // fetch() rejects with a TypeError when the network is unreachable; the
      // ApiClient propagates it as-is rather than wrapping it in ApiError.
      if (error instanceof TypeError) {
        const network = dynamicCollabKey(lang, "errors.network");
        if (network) return network;
      }
      return dynamicCollabKey(lang, "errors.generic") || String(error);
    },
    [i18n],
  );
}

export function useNoticeLabel() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (key: string, fallback?: string) =>
      dynamicCollabKey(i18n as unknown as LooseI18n, key) || fallback || key,
    [i18n],
  );
}

const KIND_VARIANT: Record<string, NonNullable<BadgeProps["variant"]>> = {
  review_pending: "info",
  baseline_pending: "warning",
  handover_pending: "warning",
  gate_pending: "info",
  acceptance_pending: "warning",
  returned: "warning",
  status_changed: "neutral",
  sync_failed: "destructive",
  agent_blocked: "destructive",
  agent_failed: "destructive",
  role_unmapped: "warning",
};

export function NoticeKindBadge({ kind }: { kind: string }) {
  const label = useNoticeLabel();
  return (
    <Badge variant={KIND_VARIANT[kind] ?? "neutral"} data-testid={`notice-kind-${kind}`}>
      {label(`notices.kind.${kind}`, label("notices.kind.unknown", kind))}
    </Badge>
  );
}

export function NoticeStateBadge({ state }: { state: "unread" | "read" }) {
  const label = useNoticeLabel();
  return (
    <Badge
      variant={state === "unread" ? "default" : "neutral"}
      dot={state === "unread"}
      data-testid={`notice-state-${state}`}
    >
      {label(`notices.state.${state}`, state)}
    </Badge>
  );
}

/** Localized business object kind (e.g. handover → 交接单 / Handover). */
export function noticeObjectKindLabel(
  notice: Pick<Notice, "target_kind">,
  label: (key: string, fallback?: string) => string,
): string {
  const kind = notice.target_kind.trim().toLowerCase();
  return kind ? label(`notices.objectKind.${kind}`, kind) : "";
}

/**
 * Localized primary title for a notice row or detail header. The T-14a wire
 * carries no title/body, so the title is composed from the localized notice
 * kind and business object kind; a short object id stays auxiliary metadata.
 */
export function noticeDisplayTitle(
  notice: Pick<Notice, "title" | "kind" | "target_kind">,
  label: (key: string, fallback?: string) => string,
): string {
  if (notice.title) return notice.title;
  const kindLabel = label(`notices.kind.${notice.kind}`, notice.kind);
  const objectLabel = noticeObjectKindLabel(notice, label);
  return objectLabel ? `${kindLabel} · ${objectLabel}` : kindLabel;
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
        <div className="flex min-w-0 items-start gap-2">
          <CollapsedNavTrigger />
          <div className="min-w-0">
            <h1 className="font-heading text-heading font-semibold tracking-tight">{title}</h1>
            {subtitle ? (
              <p className="mt-1 max-w-2xl text-body text-muted-foreground">{subtitle}</p>
            ) : null}
          </div>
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
  const { t } = useT("collab");
  const message = useNoticeErrorText()(error);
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
