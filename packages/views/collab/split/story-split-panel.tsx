"use client";

import * as React from "react";
import { ExternalLink } from "@multica/ui/icons";
import {
  issueRouteRef,
  paths,
  useWorkspaceSlug,
} from "@multica/core/paths";
import type { SplitResultItem } from "@multica/core/collab/split";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { SplitEntryButton } from "./split-entry-button";
import { SplitSidebar } from "./split-sidebar";
import { useSplitCacheContext } from "./context";

export interface StorySplitPanelProps {
  storyId: string;
  storyCode?: string | null;
  storyTitle?: string | null;
  storyRev?: number;
  baselineId?: string | null;
  /** Story's current primary issue, when one already exists. */
  existingPrimary?: { id: string; title?: string | null; code?: string | null } | null;
}

function primaryIssueHref(
  slug: string,
  primary: { id: string; code?: string | null },
): string {
  return paths.workspace(slug).issueDetail(
    issueRouteRef({ id: primary.id, identifier: primary.code || primary.id }),
  );
}

function resultHref(
  slug: string,
  item: SplitResultItem,
): string | undefined {
  if (item.kind !== "issue" && item.kind !== "sub_issue") return undefined;
  if (!item.id) return undefined;
  return paths.workspace(slug).issueDetail(
    issueRouteRef({ id: item.id, identifier: item.code || item.id }),
  );
}

/**
 * Story detail entry for the split flow (§3.1, AC3): creates the main issue
 * when the story has none, or opens / appends execution sub-issues to the
 * existing primary issue. The eligibility decision always comes from the
 * server options response.
 */
export function StorySplitPanel({
  storyId,
  storyCode,
  storyTitle,
  storyRev,
  baselineId,
  existingPrimary,
}: StorySplitPanelProps) {
  const { t } = useT("collab_split");
  const slug = useWorkspaceSlug();
  const { push } = useNavigation();
  const context = useSplitCacheContext(null);
  const [open, setOpen] = React.useState(false);
  const appendMode = !!existingPrimary?.id;

  const source = React.useMemo(
    () => ({
      kind: "story" as const,
      id: storyId,
      title: storyTitle ?? undefined,
      code: storyCode ?? undefined,
    }),
    [storyId, storyCode, storyTitle],
  );

  if (!slug) return null;

  return (
    <>
      {appendMode && existingPrimary ? (
        <AppLink
          href={primaryIssueHref(slug, existingPrimary)}
          className="inline-flex items-center gap-1 text-caption text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
          data-testid="split-open-primary"
        >
          {t(($) => $.entry.openPrimary)}
          <ExternalLink className="size-3.5" />
        </AppLink>
      ) : null}
      <SplitEntryButton
        kind="story"
        id={storyId}
        title={storyTitle}
        code={storyCode}
        baselineId={baselineId}
        existingPrimary={existingPrimary ?? null}
        onOpen={() => setOpen(true)}
      />
      <SplitSidebar
        open={open}
        onOpenChange={setOpen}
        source={source}
        context={context}
        existingPrimaryId={existingPrimary?.id}
        sourceRev={storyRev}
        baselineLabel={baselineId ?? undefined}
        includeChildren={appendMode}
        breadcrumb={[
          { label: t(($) => $.source_story) },
          { label: storyCode || storyTitle || storyId },
        ]}
        resolveTargetHref={(item) => resultHref(slug, item)}
        onOpenTarget={(item) => {
          const href = resultHref(slug, item);
          if (href) push(href);
        }}
      />
    </>
  );
}
