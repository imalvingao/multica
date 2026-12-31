"use client";

import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import {
  invalidateSplitSuccess,
  splitEligibilityHidden,
  useSplitOptions,
  useSplitTrace,
  type SplitBatch,
  type SplitResultItem,
  type SplitTraceNode,
} from "@multica/core/collab/split";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { CollabSection, CollabLink, useCollabLinks } from "../t10/shared";
import { useSplitQueryContext, useSplitWorkspaceReady } from "./context";
import { SplitEntryButton } from "./split-entry-button";
import { SplitSidebar, type SplitSidebarContext } from "./split-sidebar";
import type { SplitT } from "./shared";

export interface RequirementSplitSectionProps {
  requirementId: string;
  requirementTitle?: string | null;
  requirementCode?: string | null;
  scope?: {
    kind?: string;
    project_id?: string | null;
  } | null;
}

interface LinkedEpic {
  id: string;
  code: string;
  title: string;
  status: string;
  source: "split" | "manual";
  href: string;
}

function epicStatusLabel(t: SplitT, status: string): string {
  if (!status) return "—";
  switch (status) {
    case "draft":
      return t(($) => $.epic_status.draft);
    case "active":
      return t(($) => $.epic_status.active);
    case "blocked":
      return t(($) => $.epic_status.blocked);
    case "done":
      return t(($) => $.epic_status.done);
    default:
      return status;
  }
}

function sourceFromEdgeType(type: string | undefined): "split" | "manual" {
  if (!type) return "split";
  const normalized = type.toLowerCase();
  if (normalized.includes("manual") || normalized.includes("link")) return "manual";
  return "split";
}

function edgeMatches(edgeTo: string, nodeId: string): boolean {
  return (
    edgeTo === nodeId ||
    edgeTo === `epic/${nodeId}` ||
    edgeTo === `epic:${nodeId}` ||
    edgeTo === `epic-${nodeId}`
  );
}

function epicSourceLabel(t: SplitT, source: "split" | "manual"): string {
  return source === "manual"
    ? t(($) => $.epics_source_manual)
    : t(($) => $.epics_source_split);
}

/**
 * Requirement detail entry for split.v1 (ARC-MUL-372 §3.1, row F1): the
 * eligibility-gated "create epics" entry, the fixed source breadcrumb/baseline
 * passed to the shared split sidebar, and the read-only list of linked epics
 * (code, title, status, source and open link). Linked epics come from
 * `GET /split/trace`; freshly committed results are shown immediately and the
 * trace is invalidated so both sides refresh from the server.
 */
export function RequirementSplitSection({
  requirementId,
  requirementTitle,
  requirementCode,
  scope,
}: RequirementSplitSectionProps) {
  const { t } = useT("collab_split");
  const slug = useWorkspaceSlug();
  const ready = useSplitWorkspaceReady();
  const navigation = useNavigation();
  const queryClient = useQueryClient();
  const links = useCollabLinks();
  const projectId = scope?.kind === "project" ? (scope.project_id ?? null) : null;
  const ctx = useSplitQueryContext(projectId);
  const [open, setOpen] = React.useState(false);
  const [recentEpics, setRecentEpics] = React.useState<LinkedEpic[]>([]);

  const enabled = !!requirementId && !!slug && ready;
  const optionsQuery = useSplitOptions(ctx, "requirement", requirementId, { enabled });
  const traceQuery = useSplitTrace(ctx, "requirement", requirementId, { enabled });

  // Unreadable sources (403/404/forbidden blocker) hide the whole section and
  // leak nothing; loading/errors leave the requirement page unchanged.
  if (!enabled || !slug) return null;
  if (optionsQuery.isError || traceQuery.isError) return null;
  if (!optionsQuery.data || !traceQuery.data) return null;
  const options = optionsQuery.data;
  if (splitEligibilityHidden(options.blockers ?? [])) return null;

  const workspacePaths = paths.workspace(slug);
  const trace = traceQuery.data;
  const fromTrace: LinkedEpic[] = trace.nodes
    .filter((node: SplitTraceNode) => node.kind === "epic" && node.id)
    .map((node) => {
      const edge = trace.edges.find((candidate) => edgeMatches(candidate.to, node.id));
      return {
        id: node.id,
        code: node.code || node.id,
        title: node.title || node.code || node.id,
        status: node.status || "",
        source: sourceFromEdgeType(edge?.type),
        href: workspacePaths.collabEpicDetail(node.id),
      };
    });
  const seen = new Set<string>();
  const epics: LinkedEpic[] = [];
  // Server trace entries win over the optimistic post-commit list; committed
  // results fill in until the trace query catches up, without duplicates.
  for (const epic of [...fromTrace, ...recentEpics]) {
    if (seen.has(epic.id)) continue;
    seen.add(epic.id);
    epics.push(epic);
  }

  const sidebarContext: SplitSidebarContext = {
    ...ctx,
    scopeKind: projectId ? "project" : "workspace",
  };

  function handleCommitted(batch: SplitBatch) {
    const results = (batch.result ?? []).filter((item) => item.kind === "epic");
    if (results.length > 0) {
      const titleByLocalId = new Map(
        batch.nodes.map((node) => [node.local_id, node.fields.title ?? ""]),
      );
      const created: LinkedEpic[] = results.map((item: SplitResultItem) => ({
        id: item.id,
        code: item.code || item.id,
        title: titleByLocalId.get(item.local_id) || item.code || item.id,
        status: "",
        source: "split",
        href: workspacePaths.collabEpicDetail(item.id),
      }));
      setRecentEpics((previous) => {
        const known = new Set(previous.map((epic) => epic.id));
        return [...previous, ...created.filter((epic) => !known.has(epic.id))];
      });
    }
    void invalidateSplitSuccess(queryClient, ctx, {
      batchId: batch.id,
      sourceKind: "requirement",
      sourceId: requirementId,
    });
  }

  function resolveTargetHref(item: SplitResultItem): string | undefined {
    if (item.kind === "epic") return workspacePaths.collabEpicDetail(item.id);
    if (item.kind === "story") return workspacePaths.collabStoryDetail(item.id);
    return undefined;
  }

  return (
    <div data-testid="requirement-split-section">
      <CollabSection title={t(($) => $.epics_section_title)}>
        <SplitEntryButton
          kind="requirement"
          id={requirementId}
          title={requirementTitle ?? null}
          code={requirementCode ?? null}
          projectId={projectId}
          baselineId={options.baseline_id ?? null}
          onOpen={() => setOpen(true)}
        />

        <div className="flex flex-col gap-2" data-testid="requirement-epic-list">
          {epics.length === 0 ? (
            <p className="text-body text-muted-foreground" data-testid="requirement-epic-empty">
              {t(($) => $.epics_empty)}
            </p>
          ) : (
            <ul className="flex flex-col gap-1.5">
              {epics.map((epic) => (
                <li
                  key={epic.id}
                  className="flex flex-wrap items-center gap-2 rounded-md border border-border px-2 py-1.5 text-caption"
                  data-testid={`requirement-epic-${epic.id}`}
                >
                  <span className="font-medium" data-testid="epic-code">
                    {epic.code}
                  </span>
                  <span className="min-w-0 flex-1 truncate" data-testid="epic-title">
                    {epic.title}
                  </span>
                  <Badge variant="neutral" data-testid="epic-status">
                    {epicStatusLabel(t, epic.status)}
                  </Badge>
                  <Badge variant="neutral" data-testid="epic-source">
                    {epicSourceLabel(t, epic.source)}
                  </Badge>
                  <CollabLink
                    href={epic.href}
                    className="underline underline-offset-2 hover:text-foreground"
                    data-testid="epic-open"
                  >
                    {t(($) => $.epics_open)}
                  </CollabLink>
                </li>
              ))}
            </ul>
          )}
        </div>

        <SplitSidebar
          open={open}
          onOpenChange={setOpen}
          source={{
            kind: "requirement",
            id: requirementId,
            title: requirementTitle ?? undefined,
            code: requirementCode ?? undefined,
          }}
          context={sidebarContext}
          breadcrumb={[
            { label: t(($) => $.breadcrumb_requirements), href: links.list },
            { label: requirementCode || requirementTitle || requirementId },
          ]}
          baselineLabel={options.baseline_id ?? undefined}
          sourceRev={options.source_rev}
          snapshotHash={options.snapshot_hash}
          resolveTargetHref={resolveTargetHref}
          onOpenTarget={(item) => {
            const href = resolveTargetHref(item);
            if (href) navigation.push(href);
          }}
          onOpenReview={() => navigation.push(workspacePaths.collabReviews(requirementId))}
          onOpenHandover={() => navigation.push(workspacePaths.handovers())}
          onCommitted={handleCommitted}
        />
      </CollabSection>
    </div>
  );
}
