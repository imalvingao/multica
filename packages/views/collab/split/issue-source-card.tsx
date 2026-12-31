"use client";

import { useQuery } from "@tanstack/react-query";
import { Badge } from "@multica/ui/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import {
  splitTraceQueryOptions,
  type SplitTraceNode,
} from "@multica/core/collab/split";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { useSplitCacheContext } from "./context";
import type { SplitT } from "./shared";

const SOURCE_KINDS = new Set(["requirement", "epic", "story", "solution"]);
const READ_ONLY_KINDS = new Set(["run"]);

const KIND_ORDER: Record<string, number> = {
  story: 0,
  epic: 1,
  requirement: 2,
  solution: 3,
  run: 4,
};

function kindLabel(t: SplitT, kind: string): string {
  switch (kind) {
    case "requirement":
      return t(($) => $.source_requirement);
    case "epic":
      return t(($) => $.source_epic);
    case "story":
      return t(($) => $.source_story);
    case "issue":
      return t(($) => $.source_issue);
    case "solution":
      return t(($) => $.kind.solution);
    case "run":
      return t(($) => $.kind.run);
    default:
      return kind;
  }
}

function nodeHref(slug: string, node: SplitTraceNode): string | undefined {
  if (!SOURCE_KINDS.has(node.kind)) return undefined;
  if (node.url && node.url.startsWith("/")) return node.url;
  const p = paths.workspace(slug);
  switch (node.kind) {
    case "requirement":
      return node.id ? p.collabRequirement(node.id) : undefined;
    case "epic":
      return node.id ? p.collabEpicDetail(node.id) : undefined;
    case "story":
      return node.id ? p.collabStoryDetail(node.id) : undefined;
    default:
      return undefined;
  }
}

/**
 * Issue detail source card (§3.1, AC3). Reads the reverse trace so an issue
 * can be traced back to its story, epic, requirement and solution per
 * permission, and links back to readable ancestors. Runs are shown read-only.
 * A failed or unreadable trace renders nothing (no object data leaks).
 */
export function SplitIssueSourceCard({
  issueId,
  className,
}: {
  issueId: string;
  className?: string;
}) {
  const { t } = useT("collab_split");
  const slug = useWorkspaceSlug();
  const context = useSplitCacheContext(null);
  const enabled = !!issueId && !!slug && !!context.workspaceId;
  const traceQuery = useQuery({
    ...splitTraceQueryOptions(context, "issue", issueId),
    enabled,
  });
  const trace = traceQuery.data;
  if (!enabled || traceQuery.isError || !trace) return null;

  const nodes = trace.nodes
    .filter((node) => node.kind !== "issue")
    .sort(
      (a, b) =>
        (KIND_ORDER[a.kind] ?? 99) - (KIND_ORDER[b.kind] ?? 99),
    );
  if (nodes.length === 0) return null;

  const primaryStoryByNode = new Map<string, boolean>();
  for (const edge of trace.edges) {
    if (edge.primary) primaryStoryByNode.set(edge.to, true);
  }

  return (
    <Card className={cn(className)} data-testid="issue-source-card">
      <CardHeader>
        <CardTitle>{t(($) => $.sourceCard.title)}</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        <ul className="flex flex-col gap-1.5">
          {nodes.map((node) => {
            const href = nodeHref(slug ?? "", node);
            const label = node.code || node.title || node.id || t(($) => $.step_unknown);
            const readOnly = READ_ONLY_KINDS.has(node.kind);
            const key = `${node.kind}:${node.id}`;
            const primaryKey = `story/${node.id}`;
            const primary = primaryStoryByNode.get(primaryKey) ?? false;
            return (
              <li
                key={key}
                className="flex flex-wrap items-center gap-2 rounded-card border border-border px-2 py-1.5 text-caption"
                data-testid={`issue-source-node-${node.kind}`}
              >
                <Badge variant="neutral">{kindLabel(t, node.kind)}</Badge>
                {readOnly ? (
                  <Badge variant="neutral" data-testid="issue-source-readonly">
                    {t(($) => $.sourceCard.runReadOnly)}
                  </Badge>
                ) : null}
                {primary ? (
                  <Badge variant="info" data-testid="issue-source-primary">
                    {t(($) => $.sourceCard.primary)}
                  </Badge>
                ) : null}
                {href && !readOnly ? (
                  <AppLink
                    href={href}
                    className="min-w-0 truncate font-medium underline-offset-4 hover:underline"
                    data-testid={`issue-source-link-${node.kind}`}
                  >
                    {label}
                  </AppLink>
                ) : (
                  <span className="min-w-0 truncate font-medium">{label}</span>
                )}
                {node.code && node.title && node.code !== node.title ? (
                  <span className="min-w-0 truncate text-muted-foreground">{node.title}</span>
                ) : null}
                {node.status ? <Badge variant="neutral">{node.status}</Badge> : null}
                {node.rev ? (
                  <span className="font-mono text-muted-foreground">
                    {t(($) => $.sourceCard.version, { rev: node.rev })}
                  </span>
                ) : null}
              </li>
            );
          })}
        </ul>
      </CardContent>
    </Card>
  );
}
