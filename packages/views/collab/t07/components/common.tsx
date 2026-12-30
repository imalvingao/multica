"use client";

import { getActiveLocale } from "../../../i18n/locale-state";

import * as React from "react";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import {
  collabErrorInfo,
  type CollabScope,
  type Iteration,
  type Release,
} from "@multica/core/collab/t07";
import { AppLink } from "../../../navigation";
import { useT } from "../../../i18n";
import type { CollabPaths } from "../paths";

export type CollabT = ReturnType<typeof useT<"collab_t07">>["t"];

export function formatDateTime(value: string | null | undefined): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString(getActiveLocale());
}

export function errorMessage(t: CollabT, error: unknown): string {
  const info = collabErrorInfo(error);
  let message: string;
  switch (info.code) {
    case "INVALID_FIELD":
      if (info.field === "scope") message = t(($) => $.errors.scope_locked);
      else if (info.field === "parent") message = t(($) => $.errors.parent_invalid);
      else if (info.field === "X-Tenant-ID") message = t(($) => $.errors.tenant_selection);
      else message = t(($) => $.errors.invalid_field);
      break;
    case "UNAUTHENTICATED":
      message = t(($) => $.errors.unauthenticated);
      break;
    case "DENIED":
      message = t(($) => $.errors.denied);
      break;
    case "HUMAN_REQUIRED":
      message = t(($) => $.errors.human_required);
      break;
    case "NOT_FOUND":
      message = t(($) => $.errors.not_found);
      break;
    case "REV_CONFLICT":
      message = t(($) => $.errors.rev_conflict);
      break;
    case "KEY_REUSED":
      message = t(($) => $.errors.key_reused);
      break;
    case "HANDOVER_LOCKED":
      message = t(($) => $.errors.handover_locked);
      break;
    case "BASELINE_REQUIRED":
      message = t(($) => $.errors.baseline_required);
      break;
    case "MERGE_REQUIRED":
      message = t(($) => $.errors.merge_required);
      break;
    case "GATE_PENDING":
      message = t(($) => $.errors.gate_pending);
      break;
    case "INVALID_EDGE":
      message = t(($) => $.errors.invalid_edge);
      break;
    case "SCOPE_MISMATCH":
      message = t(($) => $.errors.scope_mismatch);
      break;
    case "ROLE_UNMAPPED":
      message = t(($) => $.errors.role_unmapped);
      break;
    case "ROLE_FORBIDDEN":
      message = t(($) => $.errors.role_forbidden);
      break;
    case "EVIDENCE_REQUIRED":
      message = t(($) => $.errors.evidence_required);
      break;
    case "RATE_LIMIT":
      message = t(($) => $.errors.rate_limit);
      break;
    case "SYNC_UNAVAILABLE":
      message = t(($) => $.errors.sync_unavailable);
      break;
    case "INTERNAL":
      message = t(($) => $.errors.internal);
      break;
    default:
      message = t(($) => $.errors.unknown);
  }
  if (info.field && info.code !== "INVALID_FIELD" && info.code !== "UNKNOWN") {
    return `${message} (${t(($) => $.errors.field, { field: info.field })})`;
  }
  if (
    info.field &&
    info.code === "INVALID_FIELD" &&
    info.field !== "scope" &&
    info.field !== "parent" &&
    info.field !== "X-Tenant-ID"
  ) {
    return `${message} (${t(($) => $.errors.field, { field: info.field })})`;
  }
  return message;
}

export function ErrorAlert({
  error,
  onRetry,
  retryLabel,
}: {
  error: unknown;
  onRetry?: () => void;
  retryLabel?: string;
}) {
  const { t } = useT("collab_t07");
  return (
    <Alert variant="destructive" data-testid="collab-error">
      <AlertTitle>{t(($) => $.errors.unknown)}</AlertTitle>
      <AlertDescription className="flex flex-wrap items-center gap-2">
        <span>{errorMessage(t, error)}</span>
        {onRetry ? (
          <Button variant="outline" size="sm" onClick={onRetry}>
            {retryLabel ?? t(($) => $.common.retry)}
          </Button>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

export function IterationStateBadge({ state }: { state: string }) {
  const { t } = useT("collab_t07");
  const variant =
    state === "completed" ? "success" : state === "cancelled" ? "neutral" : state === "in_progress" ? "info" : "warning";
  let label: string;
  switch (state) {
    case "plan":
      label = t(($) => $.iterations.state.plan);
      break;
    case "in_progress":
      label = t(($) => $.iterations.state.in_progress);
      break;
    case "completed":
      label = t(($) => $.iterations.state.completed);
      break;
    case "cancelled":
      label = t(($) => $.iterations.state.cancelled);
      break;
    default:
      label = state;
  }
  return <Badge variant={variant}>{label}</Badge>;
}

export function ReleaseStateBadge({ state }: { state: string }) {
  const { t } = useT("collab_t07");
  const variant =
    state === "published" || state === "closed"
      ? "success"
      : state === "cancelled"
        ? "neutral"
        : state === "pending_publish"
          ? "warning"
          : "info";
  let label: string;
  switch (state) {
    case "plan":
      label = t(($) => $.releases.state.plan);
      break;
    case "in_development":
      label = t(($) => $.releases.state.in_development);
      break;
    case "pending_publish":
      label = t(($) => $.releases.state.pending_publish);
      break;
    case "published":
      label = t(($) => $.releases.state.published);
      break;
    case "closed":
      label = t(($) => $.releases.state.closed);
      break;
    case "cancelled":
      label = t(($) => $.releases.state.cancelled);
      break;
    default:
      label = state;
  }
  return <Badge variant={variant}>{label}</Badge>;
}

export function ReleaseKindBadge({ kind }: { kind: string }) {
  const { t } = useT("collab_t07");
  let label: string;
  switch (kind) {
    case "major":
      label = t(($) => $.releases.kind.major);
      break;
    case "patch":
      label = t(($) => $.releases.kind.patch);
      break;
    case "temp":
      label = t(($) => $.releases.kind.temp);
      break;
    default:
      label = kind;
  }
  return <Badge variant="outline">{label}</Badge>;
}

export function SyncStatusBadge({ status }: { status: string | null | undefined }) {
  const { t } = useT("collab_t07");
  const variant = status === "success" ? "success" : status === "failed" ? "destructive" : "warning";
  let label: string;
  switch (status) {
    case "pending":
      label = t(($) => $.sync.pending);
      break;
    case "success":
      label = t(($) => $.sync.success);
      break;
    case "failed":
      label = t(($) => $.sync.failed);
      break;
    case "skipped_stale":
      label = t(($) => $.sync.skipped_stale);
      break;
    default:
      label = t(($) => $.sync.unknown);
  }
  return <Badge variant={variant}>{label}</Badge>;
}

export function SourceBadge({ source }: { source: string | null | undefined }) {
  const { t } = useT("collab_t07");
  let label: string;
  switch (source) {
    case "demand":
      label = t(($) => $.source.demand);
      break;
    case "execution":
      label = t(($) => $.source.execution);
      break;
    default:
      label = source ? source : t(($) => $.source.unknown);
  }
  return <Badge variant={source === "demand" ? "category" : "outline"}>{label}</Badge>;
}

export function ScopeSummary({ scope }: { scope: CollabScope | null | undefined }) {
  const { t } = useT("collab_t07");
  if (!scope) return <span className="text-muted-foreground">{t(($) => $.common.not_set)}</span>;
  const kindLabel =
    scope.kind === "tenant"
      ? t(($) => $.scope.kind_tenant)
      : scope.kind === "workspace"
        ? t(($) => $.scope.kind_workspace)
        : t(($) => $.scope.kind_project);
  return (
    <div className="flex flex-col gap-0.5 text-body">
      <span>{kindLabel}</span>
      <span className="text-caption text-muted-foreground break-all">
        {[scope.tenant_id, scope.workspace_id, scope.project_id].filter(Boolean).join(" / ")}
      </span>
    </div>
  );
}

export function DetailField({
  label,
  children,
  mono,
}: {
  label: string;
  children: React.ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="flex flex-col gap-1">
      <dt className="text-caption text-muted-foreground">{label}</dt>
      <dd className={cn("text-body break-words", mono && "font-mono text-caption")}>{children}</dd>
    </div>
  );
}

export function LoadingRows({ rows = 3 }: { rows?: number }) {
  const { t } = useT("collab_t07");
  return (
    <div className="flex flex-col gap-2" role="status" aria-label={t(($) => $.common.loading)}>
      {Array.from({ length: rows }).map((_, i) => (
        <Skeleton key={i} className="h-9 w-full" />
      ))}
    </div>
  );
}

export function PermissionHint({ children }: { children: React.ReactNode }) {
  return (
    <p className="text-caption text-muted-foreground" data-testid="permission-hint">
      {children}
    </p>
  );
}

export function CollabPageShell({
  title,
  subtitle,
  paths,
  active,
  actions,
  children,
}: {
  title: React.ReactNode;
  subtitle?: string;
  paths: CollabPaths;
  active: "iterations" | "releases" | "detail";
  actions?: React.ReactNode;
  children: React.ReactNode;
}) {
  const { t } = useT("collab_t07");
  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5 px-4 py-6 md:px-6">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h1 className="font-heading text-title-lg font-semibold">{title}</h1>
          {subtitle ? <p className="text-body text-muted-foreground">{subtitle}</p> : null}
        </div>
        {actions ? <div className="flex flex-wrap items-center gap-2">{actions}</div> : null}
      </div>
      <nav className="flex items-center gap-1 border-b border-border pb-2" aria-label={t(($) => $.shell.title)}>
        <AppLink
          href={paths.iterations()}
          className={cn(
            "rounded-button px-2.5 py-1.5 text-body transition-colors",
            active === "iterations"
              ? "bg-accent text-accent-foreground"
              : "text-muted-foreground hover:bg-muted hover:text-foreground",
          )}
        >
          {t(($) => $.shell.tab_iterations)}
        </AppLink>
        <AppLink
          href={paths.releases()}
          className={cn(
            "rounded-button px-2.5 py-1.5 text-body transition-colors",
            active === "releases"
              ? "bg-accent text-accent-foreground"
              : "text-muted-foreground hover:bg-muted hover:text-foreground",
          )}
        >
          {t(($) => $.shell.tab_releases)}
        </AppLink>
      </nav>
      <Alert>
        <AlertDescription>{t(($) => $.shell.demand_only)}</AlertDescription>
      </Alert>
      {children}
    </div>
  );
}

export function itemTitle(item: Iteration | Release): string {
  return "number" in item ? item.number : item.name;
}
