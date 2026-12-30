"use client";

import * as React from "react";
import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { Sparkles } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  paths,
  useWorkspaceSlug,
} from "@multica/core/paths";
import {
  splitBlockerFixKinds,
  splitEligibilityHidden,
  splitOptionsQueryOptions,
  type SplitBlockerFixKind,
  type SplitPanelTarget,
  type SplitSourceKind,
} from "@multica/core/collab/split";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { CollabLink } from "../t10/shared";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import { splitBlockerMessage, splitFixLabel, splitGenericBlockerMessage } from "./messages";

export interface SplitEntryButtonProps {
  kind: SplitSourceKind;
  id: string;
  title?: string | null;
  code?: string | null;
  projectId?: string | null;
  baselineId?: string | null;
  existingPrimary?: { id: string; title?: string | null; code?: string | null } | null;
  className?: string;
  /** Open the shared split panel; omitted when the caller renders its own. */
  onOpen?: (target: SplitPanelTarget) => void;
}

function fixHref(
  slug: string,
  fix: SplitBlockerFixKind,
  kind: SplitSourceKind,
  id: string,
): string {
  const workspacePaths = paths.workspace(slug);
  switch (fix) {
    case "review":
      return workspacePaths.collabReviews(kind === "requirement" ? id : undefined);
    case "handover":
      return workspacePaths.handovers();
    case "baseline":
      return workspacePaths.collabBaselines(kind === "requirement" ? id : undefined);
    case "template":
      return workspacePaths.collabTemplates();
  }
}

/**
 * Shared eligibility-gated entry point for requirement, epic and story
 * surfaces. A readable but ineligible source shows a disabled button with a
 * localized reason and review/handover/baseline fix links; a source the user
 * cannot read (outside a workspace, 403/404, forbidden/not-found blocker or
 * any transport error) renders nothing and leaks no object details.
 */
export function SplitEntryButton(props: SplitEntryButtonProps) {
  const queryClient = React.useContext(QueryClientContext);
  const slug = useWorkspaceSlug();
  if (!queryClient || !slug) return null;
  return <SplitEntryButtonInner {...props} slug={slug} />;
}

function SplitEntryButtonInner({
  kind,
  id,
  title,
  code,
  projectId,
  baselineId,
  existingPrimary,
  className,
  onOpen,
  slug,
}: SplitEntryButtonProps & { slug: string }) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const scope = useSplitScope(projectId ?? null);
  const cacheCtx = useSplitCacheContext(projectId ?? null);
  const reasonId = React.useId();
  const appendMode = kind === "story" && !!existingPrimary?.id;
  const existingPrimaryId = appendMode ? existingPrimary?.id : undefined;

  const optionsQuery = useQuery({
    ...splitOptionsQueryOptions(client, cacheCtx, {
      sourceKind: kind,
      sourceId: id,
      existingPrimaryId,
      scope,
    }),
    enabled: !!id && !!cacheCtx.workspaceId,
  });

  // Loading, unreadable and failed sources render nothing. In particular the
  // server error text, trace id and any object fields are never surfaced.
  if (!id || optionsQuery.isError || !optionsQuery.data) return null;
  const options = optionsQuery.data;
  const blockers = options.blockers ?? [];
  if (splitEligibilityHidden(blockers)) return null;

  const blocked = !options.allowed || blockers.length > 0;
  const reason = blocked
    ? Array.from(new Set(blockers.map((blocker) => splitBlockerMessage(t, blocker)))).join(" ") ||
      splitGenericBlockerMessage(t)
    : null;
  const fixes = blocked ? splitBlockerFixKinds(blockers) : [];
  const label = appendMode
    ? t(($) => $.entry.appendSubIssues)
    : kind === "requirement"
      ? t(($) => $.entry.createEpic)
      : kind === "epic"
        ? t(($) => $.entry.createStory)
        : t(($) => $.entry.createMainIssue);

  const target: SplitPanelTarget = {
    kind,
    id,
    title: title ?? null,
    code: code ?? null,
    projectId: projectId ?? null,
    baselineId: baselineId ?? null,
    existingPrimary: existingPrimary ?? null,
  };

  return (
    <span
      className={cn("inline-flex flex-wrap items-center gap-2", className)}
      data-testid="split-entry"
    >
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={blocked}
        onClick={() => onOpen?.(target)}
        data-testid="split-entry-button"
        title={reason ?? undefined}
        aria-describedby={reason ? reasonId : undefined}
      >
        <Sparkles className="size-4" />
        {label}
      </Button>
      {reason ? (
        <>
          <span
            id={reasonId}
            className="text-caption text-muted-foreground"
            data-testid="split-entry-reason"
          >
            {reason}
          </span>
          {fixes.length > 0 ? (
            <span
              className="inline-flex flex-wrap items-center gap-2"
              data-testid="split-entry-fixes"
            >
              {fixes.map((fix) => (
                <CollabLink
                  key={fix}
                  href={fixHref(slug, fix, kind, id)}
                  className="text-caption text-muted-foreground underline underline-offset-2 hover:text-foreground"
                  data-testid={`split-entry-fix-${fix}`}
                >
                  {splitFixLabel(t, fix)}
                </CollabLink>
              ))}
            </span>
          ) : null}
        </>
      ) : null}
    </span>
  );
}
