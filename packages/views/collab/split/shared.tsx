"use client";

import * as React from "react";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import {
  splitErrorCode,
  splitErrorKey,
  splitGenerationErrorKey,
  type SplitKind,
  type SplitStep,
} from "@multica/core/collab/split";
import { useT } from "../../i18n";
import { getActiveLocale } from "../../i18n/locale-state";

export type SplitT = ReturnType<typeof useT<"collab_split">>["t"];

export function useSplitT(): SplitT {
  return useT("collab_split").t;
}

/**
 * Resolve an API error to localized copy. Unknown codes fall back to the
 * generic message; callers render the result in an alert.
 */
export function splitErrorMessage(t: SplitT, error: unknown): string {
  const code = splitErrorCode(error);
  switch (code) {
    case "INVALID_FIELD":
      return t(($) => $.errors.INVALID_FIELD);
    case "UNAUTHENTICATED":
      return t(($) => $.errors.UNAUTHENTICATED);
    case "FORBIDDEN":
      return t(($) => $.errors.FORBIDDEN);
    case "NOT_FOUND":
      return t(($) => $.errors.NOT_FOUND);
    case "BASELINE_CHANGED":
      return t(($) => $.errors.BASELINE_CHANGED);
    case "HANDOVER_PENDING":
      return t(($) => $.errors.HANDOVER_PENDING);
    case "REV_CONFLICT":
      return t(($) => $.errors.REV_CONFLICT);
    case "KEY_REUSED":
      return t(($) => $.errors.KEY_REUSED);
    case "ALREADY_LINKED":
      return t(($) => $.errors.ALREADY_LINKED);
    case "BASELINE_REQUIRED":
      return t(($) => $.errors.BASELINE_REQUIRED);
    case "ROLE_UNMAPPED":
      return t(($) => $.errors.ROLE_UNMAPPED);
    case "INVALID_TREE":
      return t(($) => $.errors.INVALID_TREE);
    case "SOLUTION_REQUIRED":
      return t(($) => $.errors.SOLUTION_REQUIRED);
    case "RATE_LIMITED":
      return t(($) => $.errors.RATE_LIMITED);
    case "PORT_UNAVAILABLE":
      return t(($) => $.errors.PORT_UNAVAILABLE);
    case "SPLIT_LLM_UNAVAILABLE":
      return t(($) => $.errors.SPLIT_LLM_UNAVAILABLE);
    case "NETWORK":
      return t(($) => $.errors.NETWORK);
    default:
      return t(($) => $.errors.GENERIC);
  }
}

export function splitErrorTranslationKey(error: unknown): string | undefined {
  return splitErrorKey(splitErrorCode(error));
}

export function formatSplitTime(value: string | number | null | undefined): string {
  if (value === null || value === undefined || value === "") return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return date.toLocaleString(getActiveLocale());
}

export function kindLabel(t: SplitT, kind: SplitKind): string {
  switch (kind) {
    case "epic":
      return t(($) => $.kind.epic);
    case "story":
      return t(($) => $.kind.story);
    case "issue":
      return t(($) => $.kind.issue);
    default:
      return t(($) => $.kind.sub_issue);
  }
}

export function titleKeyForSource(
  sourceKind: "requirement" | "epic" | "story" | "issue",
): "title" | "title_epic" | "title_story" | "title_issue" {
  if (sourceKind === "requirement") return "title";
  if (sourceKind === "epic") return "title_epic";
  if (sourceKind === "story") return "title_story";
  return "title_issue";
}

export function sourceLabel(t: SplitT, sourceKind: "requirement" | "epic" | "story" | "issue"): string {
  if (sourceKind === "requirement") return t(($) => $.source_requirement);
  if (sourceKind === "epic") return t(($) => $.source_epic);
  if (sourceKind === "story") return t(($) => $.source_story);
  return t(($) => $.source_issue);
}

export function stepLabel(t: SplitT, step: SplitStep, name?: string | null): string {
  if (!step.agent_id) return t(($) => $.step_manual);
  return t(($) => $.step_agent, { name: name || step.agent_id });
}

/**
 * Localized copy for a candidate generation failure (§3.4: AGENT_INVALID_OUTPUT,
 * AGENT_TIMEOUT, AGENT_FAILED). Unknown codes keep the raw code in the generic
 * message so the failure stays diagnosable.
 */
export function splitGenerationErrorMessage(
  t: SplitT,
  code: string | null | undefined,
): string {
  let normalized = (code ?? "").trim().toUpperCase();
  if (normalized.startsWith("AGENT_ERROR.")) {
    normalized = normalized.slice("AGENT_ERROR.".length);
  }
  switch (normalized) {
    case "AGENT_INVALID_OUTPUT":
      return t(($) => $.generate.error.AGENT_INVALID_OUTPUT);
    case "AGENT_TIMEOUT":
      return t(($) => $.generate.error.AGENT_TIMEOUT);
    case "AGENT_FAILED":
      return t(($) => $.generate.error.AGENT_FAILED);
    case "CANCELLED":
      return t(($) => $.generate.error.CANCELLED);
    case "PROVIDER_NETWORK":
      return t(($) => $.generate.error.PROVIDER_NETWORK);
    case "PROVIDER_SERVER_ERROR":
      return t(($) => $.generate.error.PROVIDER_SERVER_ERROR);
    case "PROVIDER_CAPACITY_OR_RATE_LIMIT":
      return t(($) => $.generate.error.PROVIDER_CAPACITY_OR_RATE_LIMIT);
    default:
      return t(($) => $.generate.error.GENERIC, { code: code || "-" });
  }
}

/**
 * Localized rejection/reason code from the call detail endpoint. Known codes
 * map to fixed copy; unknown codes show the machine code verbatim (never a
 * server message or provider body).
 */
export function splitCallReasonMessage(
  t: SplitT,
  code: string | null | undefined,
): string {
  const normalized = (code ?? "").trim();
  if (!normalized) return "—";
  const upper = normalized.toUpperCase();
  if (upper === "SPLIT_LLM_UNAVAILABLE") {
    return t(($) => $.generate.reason.SPLIT_LLM_UNAVAILABLE);
  }
  if (upper === "RATE_LIMITED") {
    return t(($) => $.errors.RATE_LIMITED);
  }
  if (splitGenerationErrorKey(normalized) !== "generate.error.GENERIC") {
    return splitGenerationErrorMessage(t, normalized);
  }
  switch (upper) {
    case "ATTEMPT_ALREADY_TERMINAL":
      return t(($) => $.generate.reason.ATTEMPT_ALREADY_TERMINAL);
    case "ATTEMPT_TIMED_OUT":
      return t(($) => $.generate.reason.ATTEMPT_TIMED_OUT);
    case "ATTEMPT_CANCELLED":
      return t(($) => $.generate.reason.ATTEMPT_CANCELLED);
    case "ATTEMPT_SUPERSEDED":
      return t(($) => $.generate.reason.ATTEMPT_SUPERSEDED);
    case "IDENTITY_MISMATCH":
      return t(($) => $.generate.reason.IDENTITY_MISMATCH);
    case "ATTEMPT_MISMATCH":
      return t(($) => $.generate.reason.ATTEMPT_MISMATCH);
    case "SCOPE_MISMATCH":
      return t(($) => $.generate.reason.SCOPE_MISMATCH);
    case "BATCH_MISSING":
      return t(($) => $.generate.reason.BATCH_MISSING);
    case "ATTEMPT_NOT_FOUND":
      return t(($) => $.generate.reason.ATTEMPT_NOT_FOUND);
    case "EXTERNAL_JOB":
      return t(($) => $.generate.reason.EXTERNAL_JOB);
    case "EXTERNAL_ATTEMPT":
      return t(($) => $.generate.reason.EXTERNAL_ATTEMPT);
    default:
      return normalized;
  }
}

/** Localized discard disposition (late/duplicate/cancelled/superseded/mismatch/stale). */
export function splitCallDiscardMessage(
  t: SplitT,
  disposition: string | null | undefined,
): string {
  const normalized = (disposition ?? "").trim();
  if (!normalized) return "—";
  switch (normalized) {
    case "dropped_duplicate":
      return t(($) => $.generate.discard.dropped_duplicate);
    case "dropped_late":
      return t(($) => $.generate.discard.dropped_late);
    case "dropped_cancelled":
      return t(($) => $.generate.discard.dropped_cancelled);
    case "dropped_superseded":
      return t(($) => $.generate.discard.dropped_superseded);
    case "dropped_mismatch":
      return t(($) => $.generate.discard.dropped_mismatch);
    case "dropped_stale":
      return t(($) => $.generate.discard.dropped_stale);
    default:
      return normalized;
  }
}

export function splitCallEventMessage(t: SplitT, event: string | null | undefined): string {
  const normalized = (event ?? "").trim();
  if (!normalized) return "—";
  switch (normalized) {
    case "layer_dispatched":
      return t(($) => $.generate.event.layer_dispatched);
    case "layer_saved":
      return t(($) => $.generate.event.layer_saved);
    case "layer_retried":
      return t(($) => $.generate.event.layer_retried);
    case "layer_failed":
      return t(($) => $.generate.event.layer_failed);
    case "layer_timeout":
      return t(($) => $.generate.event.layer_timeout);
    case "layer_result_dropped":
      return t(($) => $.generate.event.layer_result_dropped);
    default:
      return normalized;
  }
}

export function splitCallResultMessage(t: SplitT, result: string | null | undefined): string {
  const normalized = (result ?? "").trim();
  if (!normalized) return "—";
  switch (normalized) {
    case "success":
      return t(($) => $.generate.result.success);
    case "failed":
      return t(($) => $.generate.result.failed);
    case "denied":
      return t(($) => $.generate.result.denied);
    default:
      return normalized;
  }
}

export function SplitErrorAlert({
  error,
  onRetry,
  className,
}: {
  error: unknown;
  onRetry?: () => void;
  className?: string;
}) {
  const t = useSplitT();
  if (!error) return null;
  return (
    <Alert variant="destructive" className={className} role="alert">
      <AlertTitle>{t(($) => $.title)}</AlertTitle>
      <AlertDescription className="flex flex-wrap items-center gap-2">
        <span>{splitErrorMessage(t, error)}</span>
        {onRetry ? (
          <Button type="button" size="sm" variant="outline" onClick={onRetry}>
            {t(($) => $.retry)}
          </Button>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

export function SplitSection({
  title,
  action,
  children,
  className,
  "data-testid": testId,
}: {
  title: React.ReactNode;
  action?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
  "data-testid"?: string;
}) {
  return (
    <section className={cn("flex flex-col gap-2", className)} data-testid={testId}>
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-label font-medium">{title}</h3>
        {action}
      </div>
      {children}
    </section>
  );
}
