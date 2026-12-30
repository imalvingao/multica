"use client";

import * as React from "react";
import { AlertCircle, Copy, Loader2 } from "@multica/ui/icons";
import { toast } from "sonner";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { ApiError, errorCode } from "@multica/core/api/errors";
import { collabErrorKey, isRevisionConflict } from "@multica/core/collab/t07/errors";
import type { Receiver, StoryType } from "@multica/core/collab/t07/schema";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId } from "@multica/core/tenant/store";
import { useT } from "../../i18n";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useCollabActorDirectory } from "./actor-picker";

export function InlineSpinner({ className }: { className?: string }) {
  return <Loader2 className={cn("size-4 animate-spin motion-reduce:animate-none", className)} />;
}

type LooseI18n = {
  t: (key: string, options?: Record<string, unknown>) => string;
};

function dynamicKey(i18n: LooseI18n, key: string, options?: Record<string, unknown>): string {
  const value = i18n.t(key, { ns: "collab_t07", ...options });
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
  const { i18n } = useT("collab_t07");
  return React.useCallback(
    (error: unknown) => collabErrorText(error, i18n as unknown as LooseI18n),
    [i18n],
  );
}

export function useCollabLabel() {
  const { i18n } = useT("collab_t07");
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
  const { t } = useT("collab_t07");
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
  const tenantIdState = useCurrentTenantId();
  const workspace = useCurrentWorkspace();
  const tenantId = tenantIdState ?? workspace?.tenant_id ?? null;
  return React.useMemo(() => ({ tenantId }), [tenantId]);
}

const TYPE_VARIANT: Record<StoryType, NonNullable<BadgeProps["variant"]>> = {
  user_story: "info",
  enabler_story: "category",
};

export function StoryTypeBadge({ type }: { type: string }) {
  const { t } = useT("collab_t07");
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

export function StoryStateBadge({ state }: { state: string }) {
  const label = useCollabLabel();
  const text = (state ? label(`state.${state}`) : "") || state;
  if (!text) return <Badge variant="neutral">—</Badge>;
  const variant: NonNullable<BadgeProps["variant"]> =
    state === "done"
      ? "success"
      : state === "draft"
        ? "neutral"
        : state === "review"
          ? "warning"
          : "info";
  return <Badge variant={variant}>{text}</Badge>;
}

export function OwnerLabel({
  owner,
  anyKind = false,
}: {
  owner: Receiver | null;
  anyKind?: boolean;
}) {
  const { t } = useT("collab_t07");
  const { resolveActor, resolveAnyActor } = useCollabActorDirectory();
  if (!owner || !owner.id) return <span className="text-muted-foreground">—</span>;

  const resolved = anyKind
    ? resolveAnyActor(owner.id)
    : resolveActor(owner.kind, owner.id);
  const displayKind = resolved?.kind ?? owner.kind;
  const displayName = resolved?.name ?? owner.name ?? null;
  const email = resolved?.email ?? owner.email ?? null;
  const kindLabel =
    displayKind === "agent" ? t(($) => $.ownerKind.agent) : t(($) => $.ownerKind.user);

  const copyIdButton = (
    <TooltipHint label={t(($) => $.actorPicker.copyId)}>
      <button
        type="button"
        aria-label={t(($) => $.actorPicker.copyId)}
        onClick={() => {
          void copyText(owner.id).then((ok) => {
            if (ok) toast.success(t(($) => $.actorPicker.copied));
          });
        }}
        className="inline-flex size-4 shrink-0 items-center justify-center rounded-button text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-1 focus-visible:outline-ring"
      >
        <Copy className="size-3.5" />
      </button>
    </TooltipHint>
  );

  if (!displayName) {
    return (
      <span className="inline-flex min-w-0 max-w-full flex-wrap items-center gap-1.5">
        <Badge variant={displayKind === "agent" ? "category" : "neutral"}>{kindLabel}</Badge>
        <TooltipHint label={owner.id}>
          <span className="min-w-0 break-all font-mono text-caption">{owner.id}</span>
        </TooltipHint>
        {copyIdButton}
      </span>
    );
  }

  const tooltip = [displayName, email, owner.id].filter(Boolean).join(" · ");
  return (
    <span className="inline-flex min-w-0 max-w-full items-center gap-1.5">
      <Badge variant={displayKind === "agent" ? "category" : "neutral"}>{kindLabel}</Badge>
      <TooltipHint label={tooltip}>
        <span className="min-w-0 truncate">{displayName}</span>
      </TooltipHint>
      {copyIdButton}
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
  delivery: "success",
};

export function ProofTypeBadge({ type }: { type: string }) {
  const { t } = useT("collab_t07");
  const known = ["file", "link", "text", "commit", "pr", "test", "run", "delivery"].includes(type);
  const label = known ? t(($) => $.proofType[type as keyof typeof $.proofType]) : type || "—";
  return <Badge variant={PROOF_VARIANTS[type] ?? "neutral"}>{label}</Badge>;
}

export function hasAction(allowedActions: string[] | undefined, action: string): boolean {
  return Array.isArray(allowedActions) && allowedActions.includes(action);
}
