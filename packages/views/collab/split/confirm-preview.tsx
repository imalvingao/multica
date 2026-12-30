"use client";

import * as React from "react";
import { ArrowLeft, CircleAlert, ListTree } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import {
  countByKind,
  diffNodes,
  validateSplitTree,
  blockingViolations,
  type NodeFieldChange,
} from "@multica/core/collab/split";
import type {
  SplitExistingItem,
  SplitNode,
  SplitSourceKind,
  SplitViolation,
} from "@multica/core/collab/split";
import { useT } from "../../i18n";
import { violationMessage } from "./tree-editor";

export interface ConfirmPreviewProps {
  sourceKind: SplitSourceKind;
  baselineNodes: SplitNode[];
  nodes: SplitNode[];
  existing: SplitExistingItem[];
  existingPrimaryId?: string | null;
  includeChildren: boolean;
  serverViolations: SplitViolation[];
  hasAiNodes: boolean;
  confirming: boolean;
  onBack: () => void;
  onConfirm: () => void;
  extraErrors?: React.ReactNode;
}

export function ConfirmPreview({
  sourceKind,
  baselineNodes,
  nodes,
  existing,
  existingPrimaryId,
  includeChildren,
  serverViolations,
  hasAiNodes,
  confirming,
  onBack,
  onConfirm,
  extraErrors,
}: ConfirmPreviewProps) {
  const { t } = useT("collab_split");
  const counts = countByKind(nodes);
  const diff = React.useMemo(() => diffNodes(baselineNodes, nodes), [baselineNodes, nodes]);
  const localViolations = React.useMemo(
    () => validateSplitTree({ nodes, sourceKind, existingPrimaryId, includeChildren }),
    [nodes, sourceKind, existingPrimaryId, includeChildren],
  );
  const violations = React.useMemo(() => {
    const seen = new Set<string>();
    const out: SplitViolation[] = [];
    for (const violation of [...localViolations, ...serverViolations]) {
      const key = `${violation.local_id ?? ""}:${violation.field ?? ""}:${violation.code}`;
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(violation);
    }
    return out;
  }, [localViolations, serverViolations]);
  const blocking = nodes.length === 0 ? violations : blockingViolations(violations);
  const canConfirm = nodes.length > 0 && blocking.length === 0 && !confirming;

  const fieldLabel = (change: NodeFieldChange): string => {
    if (change.field === "parent_local_id") return t(($) => $.editor.fields.parent);
    if (change.field === "title") return t(($) => $.editor.fields.title);
    if (change.field === "description") return t(($) => $.editor.fields.description);
    if (change.field === "criteria") return t(($) => $.editor.fields.criteria);
    if (change.field === "type") return t(($) => $.editor.fields.type);
    if (change.field === "priority") return t(($) => $.editor.fields.priority);
    if (change.field === "owner") return t(($) => $.editor.fields.owner);
    if (change.field === "followers") return t(($) => $.editor.fields.followers);
    if (change.field === "solution_refs") return t(($) => $.editor.fields.solutionRefs);
    if (change.field === "comment") return t(($) => $.editor.fields.comment);
    return t(($) => $.editor.fields.custom);
  };

  return (
    <div className="flex flex-col gap-4" data-testid="split-confirm-preview">
      {extraErrors}

      {blocking.length > 0 ? (
        <Alert variant="destructive" data-testid="split-confirm-blocked">
          <CircleAlert />
          <AlertTitle>{t(($) => $.validation.title)}</AlertTitle>
          <AlertDescription>
            <ul className="flex flex-col gap-0.5">
              {blocking.map((violation, index) => (
                <li key={`${violation.code}-${index}`}>
                  {violation.local_id ? `${violation.local_id}: ` : ""}
                  {violationMessage(violation, t)}
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-1.5 text-body">
            <ListTree className="size-4" />
            {t(($) => $.confirm.summary)}
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
            <SummaryTile label={t(($) => $.confirm.total, { count: nodes.length })} value={nodes.length} />
            <SummaryTile label={t(($) => $.confirm.count_epic, { count: counts.epic })} value={counts.epic} />
            <SummaryTile label={t(($) => $.confirm.count_story, { count: counts.story })} value={counts.story} />
            <SummaryTile label={t(($) => $.confirm.count_issue, { count: counts.issue })} value={counts.issue} />
            <SummaryTile
              label={t(($) => $.confirm.count_sub_issue, { count: counts.sub_issue })}
              value={counts.sub_issue}
            />
          </div>
          {existingPrimaryId ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.confirm.riskExistingPrimary)}
            </p>
          ) : null}
        </CardContent>
      </Card>

      {existing.length > 0 ? (
        <Card>
          <CardHeader>
            <CardTitle className="text-body">{t(($) => $.confirm.existing)}</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-1.5">
            {existing.map((item) => (
              <div key={`${item.kind}-${item.id}`} className="flex flex-wrap items-center gap-2 text-body">
                <Badge variant="outline" size="sm">
                  {item.kind}
                </Badge>
                <span>{item.title || item.id}</span>
                {item.code ? (
                  <span className="text-caption text-muted-foreground">{item.code}</span>
                ) : null}
              </div>
            ))}
          </CardContent>
        </Card>
      ) : null}

      <Card>
        <CardHeader>
          <CardTitle className="text-body">{t(($) => $.confirm.changes)}</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-2">
          {diff.added.length === 0 && diff.removed.length === 0 && diff.changes.length === 0 ? (
            <p className="text-caption text-muted-foreground">{t(($) => $.confirm.noChanges)}</p>
          ) : (
            <>
              {diff.added.length > 0 ? (
                <p className="text-caption">
                  {t(($) => $.confirm.added, { count: diff.added.length })}
                </p>
              ) : null}
              {diff.removed.length > 0 ? (
                <p className="text-caption">
                  {t(($) => $.confirm.removed, { count: diff.removed.length })}
                </p>
              ) : null}
              {diff.changes.length > 0 ? (
                <ul className="flex flex-col gap-1" data-testid="split-diff-list">
                  {diff.changes.map((change, index) => (
                    <li key={`${change.local_id}-${change.field}-${index}`} className="text-caption">
                      <span className="font-medium">{change.title || change.local_id}</span>
                      {" · "}
                      {fieldLabel(change)}
                      {": "}
                      {change.before || "—"} {"->"} {change.after || "—"}
                    </li>
                  ))}
                </ul>
              ) : null}
            </>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-body">{t(($) => $.confirm.risks)}</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-1.5 text-caption text-muted-foreground">
          {hasAiNodes ? <p>{t(($) => $.confirm.riskAi)}</p> : null}
          {existingPrimaryId ? <p>{t(($) => $.confirm.riskExistingPrimary)}</p> : null}
          <p>{t(($) => $.confirm.unsavedNotice)}</p>
        </CardContent>
      </Card>

      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button type="button" variant="outline" onClick={onBack} disabled={confirming}>
          <ArrowLeft className="size-4" />
          {t(($) => $.confirm.backToEdit)}
        </Button>
        <Button
          type="button"
          onClick={onConfirm}
          disabled={!canConfirm}
          data-testid="split-confirm"
        >
          {confirming ? t(($) => $.confirm.confirming) : t(($) => $.confirm.confirm)}
        </Button>
      </div>
    </div>
  );
}

function SummaryTile({ label, value }: { label: string; value: number }) {
  return (
    <div className="rounded-md border border-border px-3 py-2">
      <div className="text-caption text-muted-foreground">{label}</div>
      <div className="text-title-sm font-semibold tabular-nums">{value}</div>
    </div>
  );
}
