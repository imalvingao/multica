"use client";

import * as React from "react";
import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { Sparkles } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  splitOptionsQueryOptions,
  type SplitPanelTarget,
  type SplitSourceKind,
} from "@multica/core/collab/split";
import { useWorkspaceSlug } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import { splitBlockerMessage } from "./messages";
import { SplitPanel } from "./split-panel";

export interface SplitEntryButtonProps {
  kind: SplitSourceKind;
  id: string;
  title?: string | null;
  code?: string | null;
  projectId?: string | null;
  baselineId?: string | null;
  existingPrimary?: { id: string; title?: string | null; code?: string | null } | null;
  className?: string;
}

/**
 * Shared entry point shown on requirement, epic and story detail pages.
 * Renders nothing when the source cannot be resolved or the split options
 * endpoint is unavailable; renders a disabled button with the localized
 * reason when the server reports blockers.
 */
export function SplitEntryButton(props: SplitEntryButtonProps) {
  const queryClient = React.useContext(QueryClientContext);
  const slug = useWorkspaceSlug();
  if (!queryClient || !slug) return null;
  return <SplitEntryButtonInner {...props} />;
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
}: SplitEntryButtonProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const scope = useSplitScope(projectId ?? null);
  const cacheCtx = useSplitCacheContext(projectId ?? null);
  const [open, setOpen] = React.useState(false);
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

  // Without readable options the entry stays hidden so existing pages do not
  // surface broken controls when the feature is off or unavailable.
  if (!id || optionsQuery.isError || !optionsQuery.data) return null;
  const options = optionsQuery.data;
  const blockers = options.blockers ?? [];
  const blocked = !options.allowed || blockers.length > 0;
  const reason = blocked
    ? blockers.length > 0
      ? blockers.map((blocker) => splitBlockerMessage(t, blocker)).join(" ")
      : t(($) => $.panel.blockedGeneric)
    : null;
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
    <span className={cn("inline-flex flex-wrap items-center gap-2", className)}>
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={blocked}
        onClick={() => setOpen(true)}
        data-testid="split-entry-button"
        title={reason ?? undefined}
      >
        <Sparkles className="size-4" />
        {label}
      </Button>
      {reason ? (
        <span
          className="text-caption text-muted-foreground"
          data-testid="split-entry-reason"
        >
          {reason}
        </span>
      ) : null}
      {open ? <SplitPanel open={open} onOpenChange={setOpen} target={target} /> : null}
    </span>
  );
}
