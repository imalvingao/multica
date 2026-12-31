"use client";

import * as React from "react";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  buildSplitSolutionLock,
  resolveSolutionRefs,
  type SplitBatch,
  type SplitResultItem,
  type SplitSolutionVersionInfo,
} from "@multica/core/collab/split";
import type { Epic, SolutionVersion } from "@multica/core/collab/t08";
import { useCollabScope } from "../t08/api-context";
import { useSplitT } from "./shared";
import { SplitEntryButton } from "./split-entry-button";
import { SplitSolutionLockPanel, splitSolutionRefLabel } from "./solution-lock";
import {
  SplitSidebar,
  type SplitSidebarContext,
  type SplitSidebarProps,
} from "./split-sidebar";

/** Map t08 solution versions to the split catalog shape. */
export function toSplitSolutionVersions(
  solutions: readonly SolutionVersion[],
): SplitSolutionVersionInfo[] {
  return solutions.map((solution) => ({
    id: solution.id,
    type: solution.type,
    no: solution.no,
    tag: solution.tag ?? null,
    active: solution.active,
    stale: solution.stale,
    staleReason: solution.staleReason ?? null,
    state: solution.state ?? null,
  }));
}

/**
 * Fixed solution versions currently locked for an epic (shown on epic detail).
 * Old/stale references remain readable through the story list.
 */
export function EpicSolutionLockSummary({
  solutions,
  className,
}: {
  solutions: readonly SolutionVersion[];
  className?: string;
}) {
  const versions = React.useMemo(() => toSplitSolutionVersions(solutions), [solutions]);
  const lock = React.useMemo(
    () =>
      buildSplitSolutionLock({
        snapshotHash: "",
        refs: versions.filter((version) => version.active).map((version) => version.id),
        versions,
      }),
    [versions],
  );
  return <SplitSolutionLockPanel lock={lock} className={className} />;
}

export interface EpicSplitHostProps {
  epic: Epic;
  solutions: readonly SolutionVersion[];
  /** Called after a split batch commits so the host can refresh epic data. */
  onCommitted?: (batch: SplitBatch) => void;
}

/**
 * Epic detail "create / split stories" entry: opens the shared split sidebar
 * with the epic's fixed (locked) solution versions and a version-change
 * conflict re-review flow (ARC-MUL-372 §3.1, AC2).
 */
export function EpicSplitHost({ epic, solutions, onCommitted }: EpicSplitHostProps) {
  const t = useSplitT();
  const wsId = useWorkspaceId();
  const p = useWorkspacePaths();
  const scope = useCollabScope();
  const userId = useAuthStore((state) => state.user?.id ?? null);
  const [open, setOpen] = React.useState(false);

  const versions = React.useMemo(() => toSplitSolutionVersions(solutions), [solutions]);

  const solutionOptions = React.useMemo(
    () =>
      solutions.map((solution) => {
        const resolved = resolveSolutionRefs([solution.id], versions)[0];
        const name = resolved
          ? splitSolutionRefLabel(t, resolved, { markNotCurrent: true })
          : solution.no;
        return {
          id: solution.id,
          name,
          // New story nodes only bind the current (active) versions; old refs
          // stay visible and readable but cannot be newly selected.
          disabled: !solution.active,
        };
      }),
    [solutions, t, versions],
  );

  const context = React.useMemo<SplitSidebarContext>(
    () => ({
      tenantId: scope.tenant_id ?? null,
      workspaceId: wsId,
      projectId: scope.project_id ?? null,
      userId,
      scopeKind: "workspace",
    }),
    [scope.tenant_id, scope.project_id, wsId, userId],
  );

  const breadcrumb = React.useMemo(() => {
    const items: Array<{ label: string; href?: string }> = [];
    if (epic.requirementId) {
      items.push({
        label: epic.requirementTitle || epic.requirementId,
        href: p.collabRequirement(epic.requirementId),
      });
    }
    items.push({ label: epic.code ? `${epic.code} ${epic.title}`.trim() : epic.title });
    return items;
  }, [epic.requirementId, epic.requirementTitle, epic.code, epic.title, p]);

  const resolveTargetHref = React.useCallback(
    (item: SplitResultItem) => {
      if (item.kind === "story") return p.collabStoryDetail(item.id);
      return undefined;
    },
    [p],
  );

  const source: SplitSidebarProps["source"] = {
    kind: "epic",
    id: epic.id,
    title: epic.title,
    code: epic.code ?? "",
  };

  return (
    <>
      <SplitEntryButton
        kind="epic"
        id={epic.id}
        title={epic.title}
        code={epic.code ?? null}
        projectId={scope.project_id ?? null}
        baselineId={epic.baselineId ?? null}
        buttonTestId="epic-split-entry"
        onOpen={() => setOpen(true)}
      />
      {open ? (
        <SplitSidebar
          open={open}
          onOpenChange={setOpen}
          onClose={() => setOpen(false)}
          source={source}
          context={context}
          breadcrumb={breadcrumb}
          baselineLabel={epic.baselineId ?? undefined}
          solutionOptions={solutionOptions}
          solutionVersions={versions}
          resolveTargetHref={resolveTargetHref}
          onCommitted={onCommitted}
        />
      ) : null}
    </>
  );
}
