"use client";

import * as React from "react";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  buildSplitDiff,
  isSplitConflictError,
  type SplitEditableNode,
  type SplitExistingItem,
  type SplitNodeFields,
  type SplitResultItem,
  type SplitSourceKind,
  type SplitStep,
  type SplitTreeDiff,
  type SplitValidationIssue,
} from "@multica/core/collab/split";
import {
  kindLabel,
  SplitSection,
  splitErrorMessage,
  useSplitT,
  type SplitT,
} from "./shared";

function fieldLabel(t: SplitT, field: string): string {
  switch (field) {
    case "title":
      return t(($) => $.editor.title_field);
    case "description":
      return t(($) => $.editor.description);
    case "criteria":
      return t(($) => $.editor.criteria);
    case "type":
      return t(($) => $.editor.type);
    case "priority":
      return t(($) => $.editor.priority);
    case "owner":
      return t(($) => $.editor.owner);
    case "followers":
      return t(($) => $.editor.followers);
    case "solution_refs":
      return t(($) => $.editor.solution_refs);
    case "custom":
      return t(($) => $.editor.custom);
    case "comment":
      return t(($) => $.editor.comment);
    default:
      return field as keyof SplitNodeFields;
  }
}

export function validationCodeLabel(t: SplitT, code: string): string {
  switch (code) {
    case "MAX_NODES":
      return t(($) => $.validation.codes.MAX_NODES);
    case "TREE_TOO_LARGE":
      return t(($) => $.validation.codes.TREE_TOO_LARGE);
    case "EMPTY_TREE":
      return t(($) => $.validation.codes.EMPTY_TREE);
    case "EMPTY_LOCAL_ID":
      return t(($) => $.validation.codes.EMPTY_LOCAL_ID);
    case "DUPLICATE_LOCAL_ID":
      return t(($) => $.validation.codes.DUPLICATE_LOCAL_ID);
    case "INVALID_PARENT":
    case "CYCLE":
      return t(($) => $.validation.codes.INVALID_PARENT);
    case "MAX_DEPTH":
      return t(($) => $.validation.codes.MAX_DEPTH);
    case "CHILDREN_DISABLED":
      return t(($) => $.validation.codes.CHILDREN_DISABLED);
    case "INVALID_KIND":
      return t(($) => $.validation.codes.INVALID_KIND);
    case "TITLE_REQUIRED":
      return t(($) => $.validation.codes.TITLE_REQUIRED);
    case "INVALID_TYPE":
      return t(($) => $.validation.codes.INVALID_TYPE);
    case "INVALID_OWNER":
      return t(($) => $.validation.codes.INVALID_OWNER);
    case "MULTIPLE_PRIMARY":
      return t(($) => $.validation.codes.MULTIPLE_PRIMARY);
    case "INVALID_STEPS":
      return t(($) => $.validation.codes.INVALID_STEPS);
    case "MISSING_LAYER":
      return t(($) => $.validation.codes.MISSING_LAYER);
    case "MISSING_CHILD":
      return t(($) => $.validation.codes.MISSING_CHILD);
    case "MISSING_PRIMARY":
      return t(($) => $.validation.codes.MISSING_PRIMARY);
    case "LAYER_INVALID":
      return t(($) => $.validation.codes.LAYER_INVALID);
    default:
      return t(($) => $.validation.codes.GENERIC);
  }
}

export function SplitValidationList({
  issues,
  nodes,
}: {
  issues: SplitValidationIssue[];
  nodes: SplitEditableNode[];
}) {
  const t = useSplitT();
  if (issues.length === 0) {
    return (
      <p className="text-caption text-muted-foreground" data-testid="split-validation-ok">
        {t(($) => $.validation.ok)}
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-1" data-testid="split-validation-issues" role="alert">
      {issues.map((issue) => {
        const node = nodes.find((item) => item.local_id === issue.local_id);
        return (
          <p
            key={`${issue.local_id}|${issue.field}|${issue.code}`}
            className="text-caption text-destructive"
          >
            {t(($) => $.validation.issue, {
              id: issue.local_id || node?.local_id || "-",
              field: issue.field,
              message: validationCodeLabel(t, issue.code),
            })}
          </p>
        );
      })}
    </div>
  );
}

function SplitDiffDetails({
  diff,
  testIdPrefix = "split-diff",
}: {
  diff: SplitTreeDiff;
  testIdPrefix?: string;
}) {
  const t = useSplitT();
  if (diff.added.length === 0 && diff.removed.length === 0 && diff.edited.length === 0) {
    return (
      <p className="text-caption text-muted-foreground">{t(($) => $.diff.no_changes)}</p>
    );
  }
  return (
    <div className="flex flex-col gap-2">
      {diff.added.length > 0 ? (
        <div className="flex flex-col gap-1" data-testid={`${testIdPrefix}-added`}>
          <h4 className="text-caption font-medium">{t(($) => $.diff.added)}</h4>
          {diff.added.map((item) => (
            <p key={item.local_id} className="text-caption">
              <span className="font-medium">{item.local_id}</span>{" "}
              <Badge variant="category">{kindLabel(t, item.kind)}</Badge>{" "}
              {item.title || t(($) => $.tree.new_node)}
            </p>
          ))}
        </div>
      ) : null}
      {diff.removed.length > 0 ? (
        <div className="flex flex-col gap-1" data-testid={`${testIdPrefix}-removed`}>
          <h4 className="text-caption font-medium">{t(($) => $.diff.removed)}</h4>
          {diff.removed.map((item) => (
            <p key={item.local_id} className="text-caption line-through">
              <span className="font-medium">{item.local_id}</span>{" "}
              <Badge variant="neutral">{kindLabel(t, item.kind)}</Badge>{" "}
              {item.title || t(($) => $.tree.new_node)}
            </p>
          ))}
        </div>
      ) : null}
      {diff.edited.length > 0 ? (
        <div className="flex flex-col gap-1" data-testid={`${testIdPrefix}-edited`}>
          <h4 className="text-caption font-medium">{t(($) => $.diff.edited)}</h4>
          {diff.edited.map((item) => (
            <div key={item.local_id} className="flex flex-col gap-0.5">
              <p className="text-caption font-medium">
                {item.local_id} · {item.title || t(($) => $.tree.new_node)}
              </p>
              {item.changes.map((change) => (
                <p key={change.field} className="text-caption text-muted-foreground">
                  {t(($) => $.diff.field_diff, {
                    field: fieldLabel(t, change.field),
                    before: change.before || t(($) => $.diff.field_empty),
                    after: change.after || t(($) => $.diff.field_empty),
                  })}
                </p>
              ))}
            </div>
          ))}
        </div>
      ) : null}
      {diff.unchanged > 0 ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.diff.unchanged, { count: diff.unchanged })}
        </p>
      ) : null}
    </div>
  );
}

export interface SplitConflictCompareProps {
  serverRev: number;
  serverNodes: SplitEditableNode[];
  localNodes: SplitEditableNode[];
  existing?: SplitExistingItem[];
  onKeepLocal: () => void;
  onUseServer: () => void;
}

/**
 * Post-refresh conflict review: compares the local unsaved tree snapshot with
 * the refreshed server tree and makes the user choose before editing again.
 */
export function SplitConflictCompare({
  serverRev,
  serverNodes,
  localNodes,
  existing = [],
  onKeepLocal,
  onUseServer,
}: SplitConflictCompareProps) {
  const t = useSplitT();
  const diff = React.useMemo(
    () => buildSplitDiff(serverNodes, localNodes, existing),
    [serverNodes, localNodes, existing],
  );
  return (
    <SplitSection
      title={t(($) => $.diff.conflict_compare_title, { rev: serverRev })}
      data-testid="split-conflict-compare"
    >
      <p className="text-caption text-muted-foreground">
        {t(($) => $.diff.conflict_compare_hint)}
      </p>
      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant="neutral">{t(($) => $.diff.counts, { count: diff.total })}</Badge>
      </div>
      <SplitDiffDetails diff={diff} testIdPrefix="split-conflict-diff" />
      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          size="sm"
          onClick={onKeepLocal}
          data-testid="split-conflict-keep-local"
        >
          {t(($) => $.diff.conflict_keep_local)}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={onUseServer}
          data-testid="split-conflict-use-server"
        >
          {t(($) => $.diff.conflict_use_server)}
        </Button>
      </div>
    </SplitSection>
  );
}

export interface SplitDiffPreviewProps {
  sourceKind: SplitSourceKind;
  originalNodes: SplitEditableNode[];
  nodes: SplitEditableNode[];
  existing?: SplitExistingItem[];
  issues: SplitValidationIssue[];
  steps: SplitStep[];
  includeChildren: boolean;
  canConfirm: boolean;
  confirming?: boolean;
  conflictError?: unknown;
  onRefreshConflict?: () => void;
  onConfirm: () => void;
}

/**
 * Diff and validation preview of the editable tree against the last
 * server-persisted preview, plus the confirm action. Confirm is blocked while
 * any validation issue remains; conflict errors surface a refresh action.
 */
export function SplitDiffPreview({
  originalNodes,
  nodes,
  existing = [],
  issues,
  canConfirm,
  confirming = false,
  conflictError,
  onRefreshConflict,
  onConfirm,
}: SplitDiffPreviewProps) {
  const t = useSplitT();
  const diff = React.useMemo(
    () => buildSplitDiff(originalNodes, nodes, existing),
    [originalNodes, nodes, existing],
  );
  const kinds = React.useMemo(
    () => (["epic", "story", "issue", "sub_issue"] as const).filter((kind) => diff.counts[kind] > 0),
    [diff.counts],
  );
  const blocked = !canConfirm || issues.length > 0 || diff.total === 0 || confirming;
  const conflict = conflictError && isSplitConflictError(conflictError);

  return (
    <div className="flex flex-col gap-3" data-testid="split-diff-preview">
      <SplitSection
        title={t(($) => $.diff.title)}
        action={
          <Button
            type="button"
            size="sm"
            disabled={blocked}
            onClick={onConfirm}
            data-testid="split-confirm"
          >
            {confirming ? t(($) => $.diff.confirming) : t(($) => $.diff.confirm)}
          </Button>
        }
      >
        <p className="text-caption text-muted-foreground">{t(($) => $.diff.subtitle)}</p>
        {conflict ? (
          <Alert variant="destructive" role="alert" data-testid="split-conflict">
            <AlertTitle>{t(($) => $.diff.conflict_title)}</AlertTitle>
            <AlertDescription className="flex flex-wrap items-center gap-2">
              <span>
                {splitErrorMessage(t, conflictError)} {t(($) => $.diff.conflict_hint)}
              </span>
              {onRefreshConflict ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={onRefreshConflict}
                  data-testid="split-conflict-refresh"
                >
                  {t(($) => $.diff.conflict_refresh)}
                </Button>
              ) : null}
            </AlertDescription>
          </Alert>
        ) : null}

        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant="neutral">{t(($) => $.diff.counts, { count: diff.total })}</Badge>
          {kinds.map((kind) => (
            <Badge key={kind} variant="neutral">
              {kindLabel(t, kind)}: {diff.counts[kind]}
            </Badge>
          ))}
        </div>

        <SplitDiffDetails diff={diff} />
        <div className="flex flex-col gap-1" data-testid="split-diff-existing">
          <h4 className="text-caption font-medium">{t(($) => $.diff.existing_title)}</h4>
          {diff.existing.length === 0 ? (
            <p className="text-caption text-muted-foreground">{t(($) => $.diff.existing_none)}</p>
          ) : (
            diff.existing.map((item) => (
              <p key={`${item.kind}:${item.id}`} className="text-caption">
                <Badge variant="neutral">{kindLabel(t, item.kind)}</Badge> {item.title}
              </p>
            ))
          )}
        </div>

        {diff.risks.length > 0 ? (
          <div className="flex flex-col gap-1" data-testid="split-diff-risks">
            <h4 className="text-caption font-medium">{t(($) => $.diff.risks_title)}</h4>
            {diff.risks.map((risk, index) => (
              <p
                key={`${risk.local_id}|${risk.code}|${index}`}
                className="text-caption text-destructive"
              >
                {risk.code === "PENDING_REVIEW"
                  ? t(($) => $.diff.risk_PENDING_REVIEW, { id: risk.local_id })
                  : risk.code === "CUSTOM_FIELD"
                    ? t(($) => $.diff.risk_CUSTOM_FIELD, {
                        id: risk.local_id,
                        field: risk.field ?? "custom",
                      })
                    : risk.code === "DUPLICATE_TITLE"
                      ? t(($) => $.diff.risk_DUPLICATE_TITLE, { id: risk.local_id })
                      : t(($) => $.diff.risk_EXISTING_SIMILAR, { id: risk.local_id })}
              </p>
            ))}
          </div>
        ) : null}

        <div className="flex flex-col gap-1" data-testid="split-validation-block">
          <h4 className="text-caption font-medium">{t(($) => $.validation.title)}</h4>
          <SplitValidationList issues={issues} nodes={nodes} />
        </div>

        {blocked && !confirming ? (
          <p className="text-caption text-muted-foreground" data-testid="split-confirm-blocked">
            {t(($) => $.diff.confirm_blocked)}
          </p>
        ) : null}
      </SplitSection>
    </div>
  );
}

export interface SplitResultListProps {
  items: SplitResultItem[];
  onOpenTarget?: (item: SplitResultItem) => void;
  resolveTargetHref?: (item: SplitResultItem) => string | undefined;
}

/** Committed split objects with identifiers and parent references. */
export function SplitResultList({ items, onOpenTarget, resolveTargetHref }: SplitResultListProps) {
  const t = useSplitT();
  if (items.length === 0) {
    return (
      <SplitSection title={t(($) => $.result.title)}>
        <p className="text-caption text-muted-foreground">{t(($) => $.result.empty)}</p>
      </SplitSection>
    );
  }
  const codeById = new Map(items.map((item) => [item.id, item.code]));
  return (
    <SplitSection title={t(($) => $.result.title)} data-testid="split-result-list">
      <p className="text-caption text-muted-foreground">{t(($) => $.result.subtitle)}</p>
      <ul className="flex flex-col gap-1">
        {items.map((item) => {
          const href = resolveTargetHref?.(item);
          const parentCode = item.parent_id ? codeById.get(item.parent_id) : undefined;
          return (
            <li
              key={`${item.kind}:${item.id}`}
              className="flex flex-wrap items-center gap-2 rounded-md border border-border px-2 py-1.5 text-caption"
              data-testid={`split-result-${item.local_id}`}
            >
              <Badge variant="neutral">{kindLabel(t, item.kind)}</Badge>
              <span className="font-medium">{item.code || item.local_id}</span>
              {parentCode ? (
                <span className="text-muted-foreground">
                  {t(($) => $.result.parent, { code: parentCode })}
                </span>
              ) : null}
              {onOpenTarget ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="ml-auto"
                  onClick={() => onOpenTarget(item)}
                  data-testid={`split-open-${item.local_id}`}
                >
                  {t(($) => $.result.open)}
                </Button>
              ) : href ? (
                <a className="ml-auto underline" href={href}>
                  {t(($) => $.result.open)}
                </a>
              ) : null}
            </li>
          );
        })}
      </ul>
    </SplitSection>
  );
}
