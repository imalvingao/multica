"use client";

import * as React from "react";
import { QueryClientContext, useQuery } from "@tanstack/react-query";
import { ExternalLink, Link2 } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import {
  splitTraceQueryOptions,
  type SplitTraceNode,
} from "@multica/core/collab/split";
import { issueRouteRef, paths, useWorkspaceSlug } from "@multica/core/paths";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { useSplitCacheContext, useSplitClient, useSplitScope } from "./context";
import { splitKindLabel } from "./messages";

export interface SplitIssueSourceCardProps {
  issueId: string;
  className?: string;
}

function isTraceKind(kind: string): boolean {
  return kind === "epic" || kind === "story" || kind === "issue" || kind === "sub_issue";
}

/**
 * Issue-side trace card: shows the requirement/epic/story source and related
 * links recorded by the split flow, plus the sync status. Hidden when the
 * issue has no split trace (manual issues keep the existing sidebar).
 */
export function SplitIssueSourceCard(props: SplitIssueSourceCardProps) {
  const queryClient = React.useContext(QueryClientContext);
  const slug = useWorkspaceSlug();
  if (!queryClient || !slug) return null;
  return <SplitIssueSourceCardInner {...props} />;
}

function SplitIssueSourceCardInner({ issueId, className }: SplitIssueSourceCardProps) {
  const { t } = useT("collab_split");
  const client = useSplitClient();
  const slug = useWorkspaceSlug();
  const p = React.useMemo(() => paths.workspace(slug ?? ""), [slug]);
  const scope = useSplitScope(null);
  const cacheCtx = useSplitCacheContext(null);

  const traceQuery = useQuery({
    ...splitTraceQueryOptions(client, cacheCtx, {
      kind: "issue",
      id: issueId,
      scope,
      poll: true,
    }),
    enabled: !!issueId && !!cacheCtx.workspaceId,
  });

  if (!issueId || traceQuery.isError || traceQuery.isLoading || !traceQuery.data) return null;
  const trace = traceQuery.data;
  const nodes = trace.nodes.filter(
    (node) => !(node.kind === "issue" && node.id === issueId),
  );
  const hasContent = nodes.length > 0 || trace.edges.length > 0 || !!trace.progress;
  if (!hasContent) return null;

  const hrefFor = (node: SplitTraceNode): string | null => {
    switch (node.kind) {
      case "requirement":
        return p.collabRequirement(node.id);
      case "epic":
        return p.collabEpicDetail(node.id);
      case "story":
        return p.collabStoryDetail(node.id);
      case "issue":
      case "sub_issue":
        return p.issueDetail(issueRouteRef({ id: node.id, identifier: node.code ?? null }));
      default:
        return node.url;
    }
  };

  const isPrimary = (node: SplitTraceNode): boolean =>
    trace.edges.some(
      (edge) =>
        edge.primary &&
        (edge.from === node.id ||
          edge.to === node.id ||
          edge.from.endsWith(`:${node.id}`) ||
          edge.to.endsWith(`:${node.id}`)),
    );

  const progress = trace.progress;

  return (
    <Card className={className} data-testid="split-issue-source-card">
      <CardHeader>
        <CardTitle className="flex items-center gap-1.5 text-body">
          <Link2 className="size-4" />
          {t(($) => $.sourceCard.title)}
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        {nodes.length === 0 ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.sourceCard.empty)}</p>
        ) : (
          <ul className="flex flex-col gap-1.5">
            {nodes.map((node) => {
              const href = hrefFor(node);
              const label = node.code || node.title || node.id;
              const primary = isPrimary(node);
              return (
                <li
                  key={`${node.kind}-${node.id}`}
                  className="flex flex-wrap items-center gap-1.5 text-caption"
                  data-testid={`split-source-node-${node.kind}`}
                >
                  <Badge variant="outline" size="sm">
                    {isTraceKind(node.kind) ? splitKindLabel(t, node.kind) : node.kind}
                  </Badge>
                  {primary ? (
                    <Badge variant="info" size="sm">
                      {t(($) => $.sourceCard.primary)}
                    </Badge>
                  ) : null}
                  {href ? (
                    <AppLink
                      href={href}
                      className="inline-flex items-center gap-1 text-primary underline underline-offset-4"
                    >
                      {label}
                      <ExternalLink className="size-3" />
                    </AppLink>
                  ) : (
                    <span>{label}</span>
                  )}
                  {node.code && node.title ? (
                    <span className="text-muted-foreground">{node.title}</span>
                  ) : null}
                  {node.status ? (
                    <Badge variant="neutral" size="sm">
                      {node.status}
                    </Badge>
                  ) : null}
                </li>
              );
            })}
          </ul>
        )}
        {progress ? (
          <div className="flex flex-wrap items-center gap-1.5 text-caption">
            <span className="text-muted-foreground">{t(($) => $.rd.syncLabel)}</span>
            <Badge variant="outline" size="sm" data-testid="split-source-sync">
              {progress.sync_status}
            </Badge>
          </div>
        ) : null}
        {trace.next_cursor ? (
          <p className="text-caption text-muted-foreground" data-testid="split-source-partial">
            {t(($) => $.sourceCard.partial)}
          </p>
        ) : null}
      </CardContent>
    </Card>
  );
}
