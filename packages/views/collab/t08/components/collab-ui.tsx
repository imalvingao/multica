"use client";

import { AlertTriangle, AlertCircle, RotateCw } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Badge } from "@multica/ui/components/ui/badge";
import { cn } from "@multica/ui/lib/utils";
import type { MemberWithUser } from "@multica/core/types";
import type { Epic, SolutionType } from "@multica/core/collab/t08";
import { useT } from "../../../i18n";

/** Localized label for an epic lifecycle state. Unknown states render raw. */
export function useEpicStateLabel(): (state: string) => string {
  const { t } = useT("collab_t08");
  return (state) => {
    switch (state) {
      case "draft":
        return t(($) => $.states.draft);
      case "planning":
        return t(($) => $.states.planning);
      case "active":
      case "in_progress":
        return t(($) => $.states.active);
      case "completed":
      case "done":
        return t(($) => $.states.completed);
      case "on_hold":
      case "paused":
        return t(($) => $.states.on_hold);
      case "archived":
        return t(($) => $.states.archived);
      default:
        return state;
    }
  };
}

export function useEpicStateBadgeVariant(): (state: string) => "default" | "secondary" | "outline" | "destructive" {
  return (state) => {
    switch (state) {
      case "active":
      case "in_progress":
        return "default";
      case "completed":
      case "done":
        return "secondary";
      case "archived":
        return "outline";
      default:
        return "outline";
    }
  };
}

export function useSolutionTypeLabel(): (type: SolutionType) => string {
  const { t } = useT("collab_t08");
  return (type) =>
    type === "product"
      ? t(($) => $.solutions.product)
      : t(($) => $.solutions.tech);
}

export function EpicProgress({ value }: { value: number | null }) {
  const pct = typeof value === "number" && Number.isFinite(value) ? Math.max(0, Math.min(100, Math.round(value))) : null;
  if (pct === null) return null;
  return (
    <div className="flex items-center gap-2">
      <div
        className="h-1.5 w-24 overflow-hidden rounded-full bg-muted"
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
      >
        <div className="h-full rounded-full bg-primary" style={{ width: `${pct}%` }} />
      </div>
      <span className="text-caption text-muted-foreground tabular-nums">{pct}%</span>
    </div>
  );
}

/**
 * Pick the user-facing stale message. Server reasons may arrive as short
 * machine codes (for example `non_current_reference`); those fall back to the
 * localized title instead of showing an untranslated identifier.
 */
export function staleMessage(reason: string | null | undefined, fallback: string): string {
  if (!reason) return fallback;
  if (/^[A-Za-z0-9_.:-]+$/.test(reason)) return fallback;
  return reason;
}

export function StaleNotice({ message, hint }: { message: string; hint?: string }) {
  return (
    <div
      role="status"
      className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-caption"
    >
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning" />
      <div className="min-w-0">
        <p className="font-medium text-foreground">{message}</p>
        {hint ? <p className="mt-0.5 text-muted-foreground">{hint}</p> : null}
      </div>
    </div>
  );
}

export function CollabErrorState({
  title,
  description,
  onRetry,
  retryLabel,
}: {
  title: string;
  description?: string;
  onRetry?: () => void;
  retryLabel: string;
}) {
  return (
    <div
      role="alert"
      className="flex flex-col items-center gap-3 rounded-lg border border-destructive/30 bg-destructive/5 px-4 py-8 text-center"
    >
      <AlertCircle className="h-5 w-5 text-destructive" />
      <div className="space-y-1">
        <p className="text-body font-medium">{title}</p>
        {description ? (
          <p className="text-caption text-muted-foreground">{description}</p>
        ) : null}
      </div>
      {onRetry ? (
        <Button variant="outline" size="sm" onClick={onRetry}>
          <RotateCw className="size-3.5" />
          {retryLabel}
        </Button>
      ) : null}
    </div>
  );
}

export function memberName(
  members: MemberWithUser[] | undefined,
  id: string | null | undefined,
): string | null {
  if (!id || !members) return null;
  return members.find((m) => m.user_id === id)?.name ?? null;
}

/** Show archived when either the state or archived_at says the epic is archived. */
export function effectiveEpicState(
  epic: Pick<Epic, "state" | "archivedAt">,
): string {
  return epic.state === "archived" || epic.archivedAt ? "archived" : epic.state;
}

export function CollabNotice({ message }: { message: string }) {
  return (
    <p
      role="status"
      className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-caption text-foreground"
    >
      {message}
    </p>
  );
}

export function EpicSummaryLine({
  epic,
  baselineNo,
  baselineLoading = false,
}: {
  epic: Epic;
  baselineNo?: string | null;
  baselineLoading?: boolean;
}) {
  const { t } = useT("collab_t08");
  const { t: tCollab } = useT("collab");
  const req = epic.requirementTitle ?? epic.requirementId;
  const baselineText = baselineNo ?? (
    baselineLoading
      ? epic.baselineId?.slice(0, 8)
      : epic.baselineId
        ? `${tCollab(($) => $.pickers.unavailable)} · ${epic.baselineId.slice(0, 8)}`
        : null
  );
  return (
    <div className={cn("flex flex-wrap items-center gap-x-3 gap-y-0.5 text-caption text-muted-foreground")}>
      <p className="truncate">
        {req ? (
          <>
            {t(($) => $.epic.requirement)}: {req}
          </>
        ) : (
          t(($) => $.epic.requirements_unavailable)
        )}
      </p>
      {epic.baselineId ? (
        <p className="truncate">
          {t(($) => $.epic.baseline)}: {baselineText}
        </p>
      ) : null}
    </div>
  );
}

export { Badge };
