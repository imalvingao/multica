"use client";

import * as React from "react";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { ApiError, errorCode } from "@multica/core/api/errors";
import { collabErrorKey, isRevisionConflict } from "@multica/core/collab/errors";
import type { Proof, Receiver, Story, StoryType } from "@multica/core/collab/schema";
import { getCurrentTenantId } from "@multica/core/tenant/store";
import { useT } from "../i18n";
import { cn } from "@multica/ui/lib/utils";

export function InlineSpinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-4 animate-spin", className)} />;
}

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(i18n: LooseI18n, key: string, options?: Record<string, unknown>): string {
  const value = i18n.t(key, { ns: "collab", ...options });
  return typeof value === "string" && value.length > 0 && value !== key ? value : "";
}

/** Resolve an API error to a localized sentence from the `collab` bundle. */
export function collabErrorText(error: unknown, i18n: LooseI18n): string {
  const code = errorCode(error);
  const key = collabErrorKey(code);
  if (key) {
    const translated = dynamicKey(i18n, key);
    if (translated) return translated;
  }
  if (error instanceof ApiError && error.status === 0) {
    const network = dynamicKey(i18n, "errors.network");
    if (network) return network;
  }
  return dynamicKey(i18n, "errors.generic") || (error instanceof Error ? error.message : "Error");
}

export function useCollabErrorText() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (error: unknown) => collabErrorText(error, i18n as unknown as LooseI18n),
    [i18n],
  );
}

export function useCollabLabel() {
  const { i18n } = useT("collab");
  return React.useCallback(
    (key: string, options?: Record<string, unknown>) =>
      dynamicKey(i18n as unknown as LooseI18n, key, options) || key,
    [i18n],
  );
}

export function CollabErrorNotice({
  error,
  onRetry,
  retryLabel,
  className,
}: {
  error: unknown;
  onRetry?: () => void;
  retryLabel?: string;
  className?: string;
}) {
  const { t } = useT("collab");
  const message = useCollabErrorText()(error);
  const conflict = isRevisionConflict(error);
  return (
    <Alert variant="destructive" className={className}>
      <AlertCircle />
      <AlertTitle>
        {conflict ? t(($) => $.errors.conflictTitle) : t(($) => $.errors.title)}
      </AlertTitle>
      <AlertDescription>
        <span>{message}</span>
        {onRetry ? (
          <button
            type="button"
            onClick={onRetry}
            className="ml-2 underline underline-offset-4"
          >
            {retryLabel ?? (conflict ? t(($) => $.actions.reload) : t(($) => $.common.retry))}
          </button>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

export function useCollabContext() {
  const tenantId = getCurrentTenantId();
  return React.useMemo(() => ({ tenantId }), [tenantId]);
}

const TYPE_VARIANT: Record<StoryType, NonNullable<BadgeProps["variant"]>> = {
  user_story: "info",
  enabler_story: "category",
};

export function StoryTypeBadge({ type }: { type: string }) {
  const { t } = useT("collab");
  const known = type === "user_story" || type === "enabler_story";
  const label =
    type === "user_story"
      ? t(($) => $.storyType.user_story)
      : type === "enabler_story"
        ? t(($) => $.storyType.enabler_story)
        : t(($) => $.storyType.unknown);
  return (
    <Badge variant={known ? TYPE_VARIANT[type as StoryType] : "neutral"}>{label}</Badge>
  );
}

export function StoryStateBadge({ story }: { story: Pick<Story, "state" | "state_label"> & Partial<Pick<Story, "state_options">> }) {
  const label = useCollabLabel();
  const option = story.state_options?.find((item) => item.key === story.state);
  const text = story.state_label || option?.label || (story.state ? label(`state.${story.state}`) : "") || story.state;
  if (!text) return <Badge variant="neutral">—</Badge>;
  const category = option?.category;
  const variant: NonNullable<BadgeProps["variant"]> =
    story.state === "done" || category === "completed"
      ? "success"
      : story.state === "draft" || category === "unstarted"
        ? "neutral"
        : story.state === "review"
          ? "warning"
          : "info";
  return <Badge variant={variant}>{text}</Badge>;
}

export function OwnerLabel({ owner }: { owner: Receiver }) {
  const { t } = useT("collab");
  if (!owner.id) return <span className="text-muted-foreground">—</span>;
  const kindLabel =
    owner.kind === "agent" ? t(($) => $.ownerKind.agent) : t(($) => $.ownerKind.user);
  return (
    <span className="inline-flex items-center gap-1.5">
      <Badge variant={owner.kind === "agent" ? "category" : "neutral"}>{kindLabel}</Badge>
      <span className="truncate">{owner.name || owner.id}</span>
    </span>
  );
}

const PROOF_VARIANTS: Record<string, NonNullable<BadgeProps["variant"]>> = {
  file: "neutral",
  link: "info",
  text: "neutral",
  commit: "category",
  pr: "category",
  test: "success",
  run: "warning",
};

export function ProofTypeBadge({ type }: { type: Proof["type"] }) {
  const { t } = useT("collab");
  const known = ["file", "link", "text", "commit", "pr", "test", "run"].includes(type);
  const label = known ? t(($) => $.proofType[type as keyof typeof $.proofType]) : type;
  return <Badge variant={PROOF_VARIANTS[type] ?? "neutral"}>{label}</Badge>;
}

export function hasAction(allowedActions: string[] | undefined, action: string): boolean {
  return Array.isArray(allowedActions) && allowedActions.includes(action);
}
