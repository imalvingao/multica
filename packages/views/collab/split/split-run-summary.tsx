"use client";

import { useQuery } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import {
  splitTraceRunNodes,
  splitClientTraceQueryOptions,
  type SplitTraceNode,
} from "@multica/core/collab/split";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { CollabLink, CollabSection } from "../t10/shared";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import { splitNodeKindLabel, splitStateLabel, type SplitTranslate } from "./labels";

export interface SplitTraceNodeListProps {
  nodes: readonly SplitTraceNode[];
  emptyLabel: string;
  className?: string;
}

function isInternalHref(url: string): boolean {
  return url.startsWith("/") && !url.startsWith("//");
}

function isExternalHref(url: string): boolean {
  return /^https?:\/\//i.test(url);
}

function nodeTitle(t: SplitTranslate, node: SplitTraceNode): string {
  const parts = [node.code, node.title].filter((part): part is string => !!part && !!part.trim());
  if (parts.length > 0) return parts.join(" · ");
  return node.id || splitNodeKindLabel(t, node.kind);
}

function nodeLink(node: SplitTraceNode, label: string) {
  const url = (node.url ?? "").trim();
  if (url && isInternalHref(url)) {
    return (
      <CollabLink href={url} className="underline underline-offset-2 hover:text-foreground">
        {label}
      </CollabLink>
    );
  }
  if (url && isExternalHref(url)) {
    return (
      <a
        href={url}
        target="_blank"
        rel="noreferrer noopener"
        className="underline underline-offset-2 hover:text-foreground"
      >
        {label}
      </a>
    );
  }
  return <span>{label}</span>;
}

/** Read-only list of trace nodes; never renders edit or transition controls. */
export function SplitTraceNodeList({
  nodes,
  emptyLabel,
  className,
}: SplitTraceNodeListProps) {
  const { t } = useT("collab_split");
  if (nodes.length === 0) {
    return (
      <p className={cn("text-caption text-muted-foreground", className)}>{emptyLabel}</p>
    );
  }
  return (
    <ul className={cn("flex flex-col gap-2", className)} data-testid="split-run-summary-list">
      {nodes.map((node) => (
        <li
          key={`${node.kind}:${node.id}`}
          className="flex flex-wrap items-center gap-2 text-body"
          data-testid={`split-run-node-${node.kind}`}
        >
          <Badge variant="neutral">{splitNodeKindLabel(t, node.kind)}</Badge>
          {nodeLink(node, nodeTitle(t, node))}
          {node.status ? (
            <Badge variant="neutral">{splitStateLabel(t, node.status)}</Badge>
          ) : null}
        </li>
      ))}
    </ul>
  );
}

export interface SplitRunSummaryProps {
  /** Source kind (`requirement`, `epic`, `story`) or `issue` / `run`. */
  kind: string;
  id: string;
  projectId?: string | null;
  className?: string;
}

/**
 * Read-only issue/run summary built from the split trace endpoint. Unreadable
 * or failed traces render nothing so no object details leak.
 */
export function SplitRunSummary({ kind, id, projectId = null, className }: SplitRunSummaryProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const scope = useSplitScope(projectId);
  const cacheCtx = useSplitCacheContext(projectId);
  const query = useQuery({
    ...splitClientTraceQueryOptions(client, cacheCtx, {
      kind,
      id,
      scope,
      poll: true,
      enabled: !!id,
    }),
  });

  if (!id || query.isError || !query.data) return null;
  const nodes = splitTraceRunNodes(query.data);
  const issues = nodes.filter((node) => node.kind === "issue" || node.kind === "sub_issue");
  const runs = nodes.filter((node) => node.kind === "run");

  return (
    <CollabSection
      title={t(($) => $.run.title)}
      description={t(($) => $.run.description)}
      actions={<Badge variant="neutral">{t(($) => $.run.readOnly)}</Badge>}
    >
      <div className={cn("flex flex-col gap-4", className)} data-testid="split-run-summary">
        {nodes.length === 0 ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.run.empty)}</p>
        ) : (
          <>
            {issues.length > 0 ? (
              <div className="flex flex-col gap-2">
                <h3 className="text-body font-medium">{t(($) => $.run.issuesTitle)}</h3>
                <SplitTraceNodeList
                  nodes={issues}
                  emptyLabel={t(($) => $.run.empty)}
                />
              </div>
            ) : null}
            {runs.length > 0 ? (
              <div className="flex flex-col gap-2">
                <h3 className="text-body font-medium">{t(($) => $.run.runsTitle)}</h3>
                <SplitTraceNodeList nodes={runs} emptyLabel={t(($) => $.run.empty)} />
              </div>
            ) : null}
          </>
        )}
      </div>
    </CollabSection>
  );
}
