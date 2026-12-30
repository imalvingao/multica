"use client";

import * as React from "react";
import {
  CircleAlert,
  ListTree,
  Plus,
  RotateCcw,
  Trash2,
} from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import { NativeSelect } from "./native-select";
import {
  addChild,
  addSibling,
  ancestorsOf,
  childKindFor,
  childrenOf,
  countByKind,
  descendantIds,
  emptyFields,
  layerOfKind,
  makeNode,
  nextLayerKind,
  nextLocalId,
  originLabelKey,
  removeSubtree,
  reparentNode,
  restoreSubtree,
  updateNode,
  validateSplitTree,
  violationsByNode,
  type RemovedSubtree,
} from "@multica/core/collab/split";
import type {
  SplitFields,
  SplitKind,
  SplitNode,
  SplitPrefill,
  SplitSourceKind,
  SplitViolation,
} from "@multica/core/collab/split";
import { useT } from "../../i18n";

export interface TreeEditorProps {
  nodes: SplitNode[];
  onChange: (nodes: SplitNode[]) => void;
  sourceKind: SplitSourceKind;
  existingPrimaryId?: string | null;
  includeChildren: boolean;
  violations: SplitViolation[];
  prefill?: SplitPrefill | null;
  disabled?: boolean;
}

const STORY_TYPES = ["user_story", "enabler_story"] as const;
const PRIORITIES = ["", "low", "medium", "high", "urgent"] as const;

function splitComma(value: string): string[] {
  return value
    .split(/[,\n]/)
    .map((item) => item.trim())
    .filter(Boolean);
}

function splitLines(value: string): string[] {
  return value
    .split(/\n/)
    .map((line) => line.trim())
    .filter(Boolean);
}

export function TreeEditor({
  nodes,
  onChange,
  sourceKind,
  existingPrimaryId,
  includeChildren,
  violations,
  prefill,
  disabled = false,
}: TreeEditorProps) {
  const { t } = useT("collab_split");
  const [selectedId, setSelectedId] = React.useState<string | null>(null);
  const [removed, setRemoved] = React.useState<RemovedSubtree | null>(null);

  const localViolations = React.useMemo(
    () =>
      validateSplitTree({
        nodes,
        sourceKind,
        existingPrimaryId,
        includeChildren,
      }),
    [nodes, sourceKind, existingPrimaryId, includeChildren],
  );
  const allViolations = React.useMemo(() => {
    const seen = new Set<string>();
    const merged: SplitViolation[] = [];
    for (const violation of [...localViolations, ...violations]) {
      const key = `${violation.local_id ?? ""}:${violation.field ?? ""}:${violation.code}`;
      if (seen.has(key)) continue;
      seen.add(key);
      merged.push(violation);
    }
    return merged;
  }, [localViolations, violations]);
  const nodeViolations = React.useMemo(() => violationsByNode(allViolations), [allViolations]);
  const globalViolations = allViolations.filter((violation) => !violation.local_id);

  const selected = React.useMemo(
    () => nodes.find((node) => node.local_id === selectedId) ?? null,
    [nodes, selectedId],
  );

  React.useEffect(() => {
    if (selectedId && !nodes.some((node) => node.local_id === selectedId)) {
      setSelectedId(null);
    }
  }, [nodes, selectedId]);

  const appendMode = sourceKind === "story" && !!existingPrimaryId;
  const rootKind: SplitKind = appendMode ? "sub_issue" : nextLayerKind(sourceKind);
  const counts = countByKind(nodes);

  const addRoot = () => {
    if (disabled) return;
    const initial = prefill && nodes.length === 0 ? prefillFieldsCompat(prefill) : {};
    const kind = rootKind;
    const added = makeNode(
      kind,
      null,
      { ...initial, ...(kind === "story" && !initial.type ? { type: "user_story" } : {}) },
      { origin: "manual" },
      nextLocalId(nodes, kind),
    );
    onChange([...nodes, added]);
    setSelectedId(added.local_id);
  };

  const handleAddSibling = (node: SplitNode) => {
    if (disabled) return;
    const result = addSibling(nodes, node);
    onChange(result.nodes);
    setSelectedId(result.added.local_id);
  };

  const handleAddChild = (node: SplitNode) => {
    if (disabled) return;
    const kind = childKindFor(node.kind);
    if (!kind) return;
    const result = addChild(nodes, node, kind);
    onChange(result.nodes);
    setSelectedId(result.added.local_id);
  };

  const handleDelete = (node: SplitNode) => {
    if (disabled) return;
    const result = removeSubtree(nodes, node.local_id);
    onChange(result.next);
    setRemoved(result.removed);
    if (selectedId && (selectedId === node.local_id || descendantIds(nodes, node.local_id).includes(selectedId))) {
      setSelectedId(null);
    }
  };

  const handleUndo = () => {
    if (!removed || disabled) return;
    onChange(restoreSubtree(nodes, removed));
    setRemoved(null);
  };

  const patchNode = (localId: string, patch: Partial<SplitNode>, fieldsPatch?: Partial<SplitFields>) => {
    if (disabled) return;
    onChange(updateNode(nodes, localId, patch, fieldsPatch));
  };

  const moveNode = (localId: string, parentLocalId: string | null) => {
    if (disabled) return;
    const result = reparentNode(nodes, localId, parentLocalId);
    if (result.changed) onChange(result.nodes);
  };

  const validParents = React.useMemo(() => {
    if (!selected) return [];
    const layer = layerOfKind(selected.kind);
    const allowNone =
      appendMode ||
      selected.kind === rootKind ||
      layer === layerOfKind(nextLayerKind(sourceKind)) + 0;
    const candidates = nodes
      .filter((node) => node.local_id !== selected.local_id)
      .filter((node) => !descendantIds(nodes, selected.local_id).includes(node.local_id))
      .filter((node) => layerOfKind(node.kind) === layer - 1)
      .map((node) => ({
        value: node.local_id,
        label: `${node.local_id} · ${node.fields.title || t(($) => $.editor.fields.title)}`,
      }));
    return allowNone
      ? [{ value: "__none__", label: t(($) => $.editor.fields.parentNone) }, ...candidates]
      : candidates;
  }, [selected, nodes, appendMode, rootKind, sourceKind, t]);

  function renderTree(parentId: string | null, depth: number): React.ReactNode {
    return childrenOf(nodes, parentId).map((node) => {
      const childKind = childKindFor(node.kind);
      const isSelected = node.local_id === selectedId;
      const problems = nodeViolations[node.local_id] ?? [];
      const originKey = originLabelKey(node.meta?.origin);
      return (
        <li key={node.local_id} className="flex flex-col gap-1" data-testid={`split-node-${node.local_id}`}>
          <div
            className={cn(
              "flex items-center gap-1 rounded-md border px-2 py-1.5",
              isSelected ? "border-primary bg-primary/5" : "border-border bg-background",
            )}
            style={{ marginLeft: depth * 16 }}
          >
            <button
              type="button"
              className="flex min-w-0 flex-1 items-center gap-2 text-left"
              onClick={() => setSelectedId(node.local_id)}
              aria-pressed={isSelected}
            >
              <Badge variant="outline" size="sm">
                {t(($) => $.steps.kind[node.kind])}
              </Badge>
              <span className="truncate text-body font-medium">
                {node.fields.title || t(($) => $.editor.fields.title)}
              </span>
              <Badge variant={node.meta?.origin === "ai" ? "info" : "neutral"} size="sm">
                {t(($) => $.editor.origin[originKey])}
              </Badge>
              {node.meta?.edited ? (
                <Badge variant="outline" size="sm">
                  {t(($) => $.editor.edited)}
                </Badge>
              ) : null}
              {node.meta?.review_required ? (
                <Badge variant="destructive" size="sm">
                  {t(($) => $.editor.reviewRequired)}
                </Badge>
              ) : null}
              {problems.length > 0 ? (
                <CircleAlert className="size-4 shrink-0 text-destructive" aria-hidden />
              ) : null}
            </button>
            <div className="flex shrink-0 items-center gap-0.5">
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                disabled={disabled}
                aria-label={t(($) => $.editor.addSibling)}
                title={t(($) => $.editor.addSibling)}
                onClick={() => handleAddSibling(node)}
              >
                <Plus className="size-3.5" />
              </Button>
              {childKind ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  disabled={disabled}
                  aria-label={t(($) => $.editor.addChild)}
                  title={t(($) => $.editor.addChild)}
                  onClick={() => handleAddChild(node)}
                >
                  <ListTree className="size-3.5" />
                </Button>
              ) : null}
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                disabled={disabled}
                aria-label={t(($) => $.editor.delete)}
                title={t(($) => $.editor.delete)}
                onClick={() => handleDelete(node)}
              >
                <Trash2 className="size-3.5" />
              </Button>
            </div>
          </div>
          {problems.length > 0 ? (
            <ul
              className="flex flex-col gap-0.5 text-caption text-destructive"
              style={{ marginLeft: depth * 16 + 12 }}
              data-testid={`split-node-errors-${node.local_id}`}
            >
              {problems.map((violation, index) => (
                <li key={`${violation.code}-${index}`}>
                  {violationMessage(violation, t)}
                </li>
              ))}
            </ul>
          ) : null}
          {childrenOf(nodes, node.local_id).length > 0 ? (
            <ul className="flex flex-col gap-1">{renderTree(node.local_id, depth + 1)}</ul>
          ) : null}
        </li>
      );
    });
  }

  return (
    <div className="flex flex-col gap-3" data-testid="split-tree">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="flex items-center gap-1.5 text-body font-medium">
          <ListTree className="size-4" />
          {t(($) => $.editor.title)}
        </h3>
        <span className="text-caption text-muted-foreground tabular-nums">
          {t(($) => $.confirm.total)}: {nodes.length}
        </span>
        {(["epic", "story", "issue", "sub_issue"] as const).map((kind) =>
          counts[kind] > 0 ? (
            <Badge key={kind} variant="outline" size="sm">
              {t(($) => $.steps.kind[kind])}: {counts[kind]}
            </Badge>
          ) : null,
        )}
        <div className="ms-auto flex items-center gap-1">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={addRoot}
            disabled={disabled}
            data-testid="split-add-root"
          >
            <Plus className="size-4" />
            {t(($) => $.editor.addRoot)}
          </Button>
          {removed && removed.entries.length > 0 ? (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={handleUndo}
              disabled={disabled}
              data-testid="split-undo-delete"
            >
              <RotateCcw className="size-3.5" />
              {t(($) => $.editor.undo)}
            </Button>
          ) : null}
        </div>
      </div>

      {removed && removed.entries.length > 0 ? (
        <Alert>
          <AlertCircleIcon />
          <AlertTitle>
            {t(($) => $.editor.deleted, { count: removed.entries.length })}
          </AlertTitle>
        </Alert>
      ) : null}

      {globalViolations.length > 0 ? (
        <Alert variant="destructive">
          <CircleAlert />
          <AlertTitle>{t(($) => $.validation.title)}</AlertTitle>
          <AlertDescription>
            <ul className="flex flex-col gap-0.5">
              {globalViolations.map((violation, index) => (
                <li key={`${violation.code}-${index}`}>{violationMessage(violation, t)}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}

      {nodes.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center">
          <p className="text-body">{t(($) => $.editor.emptyTitle)}</p>
          <p className="mt-1 text-caption text-muted-foreground">
            {t(($) => $.editor.emptyDesc)}
          </p>
        </div>
      ) : (
        <ul className="flex flex-col gap-1">{renderTree(null, 0)}</ul>
      )}

      {selected ? (
        <div className="flex flex-col gap-3 rounded-lg border border-border p-3" data-testid="split-node-editor">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="outline" size="sm">
              {t(($) => $.steps.kind[selected.kind])}
            </Badge>
            <span className="text-caption text-muted-foreground">{selected.local_id}</span>
            {ancestorsOf(nodes, selected.local_id).length > 1 ? (
              <span className="truncate text-caption text-muted-foreground">
                {ancestorsOf(nodes, selected.local_id)
                  .map((node) => node.fields.title || node.local_id)
                  .join(" / ")}
              </span>
            ) : null}
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="split-node-title">{t(($) => $.editor.fields.title)}</Label>
            <Input
              id="split-node-title"
              value={selected.fields.title}
              disabled={disabled}
              aria-invalid={(nodeViolations[selected.local_id] ?? []).some((v) => v.field === "title") || undefined}
              onChange={(event) => patchNode(selected.local_id, {}, { title: event.target.value })}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="split-node-description">{t(($) => $.editor.fields.description)}</Label>
            <Textarea
              id="split-node-description"
              rows={3}
              value={selected.fields.description}
              disabled={disabled}
              onChange={(event) => patchNode(selected.local_id, {}, { description: event.target.value })}
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="split-node-criteria">{t(($) => $.editor.fields.criteria)}</Label>
            <Textarea
              id="split-node-criteria"
              rows={3}
              value={selected.fields.criteria.join("\n")}
              disabled={disabled}
              onChange={(event) =>
                patchNode(selected.local_id, {}, { criteria: splitLines(event.target.value) })
              }
            />
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-type">{t(($) => $.editor.fields.type)}</Label>
              {selected.kind === "story" ? (
                <NativeSelect
                  id="split-node-type"
                  value={selected.fields.type || "user_story"}
                  disabled={disabled}
                  onChange={(event) =>
                    patchNode(selected.local_id, {}, { type: event.target.value || "user_story" })
                  }
                >
                  {STORY_TYPES.map((type) => (
                    <option key={type} value={type}>
                      {t(($) => $.editor.types[type])}
                    </option>
                  ))}
                </NativeSelect>
              ) : (
                <Input
                  id="split-node-type"
                  value={selected.fields.type}
                  disabled={disabled}
                  onChange={(event) => patchNode(selected.local_id, {}, { type: event.target.value })}
                />
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-priority">{t(($) => $.editor.fields.priority)}</Label>
              <NativeSelect
                id="split-node-priority"
                value={selected.fields.priority}
                disabled={disabled}
                onChange={(event) =>
                  patchNode(selected.local_id, {}, { priority: event.target.value })
                }
              >
                {PRIORITIES.map((priority) => (
                  <option key={priority || "none"} value={priority}>
                    {priority === ""
                      ? t(($) => $.editor.priorities.none)
                      : t(($) => $.editor.priorities[priority as Exclude<(typeof PRIORITIES)[number], "">])}
                  </option>
                ))}
              </NativeSelect>
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-owner-type">{t(($) => $.editor.fields.ownerType)}</Label>
              <NativeSelect
                id="split-node-owner-type"
                value={selected.fields.owner?.type || "__none__"}
                disabled={disabled}
                onChange={(event) => {
                  const value = event.target.value;
                  if (value === "__none__") {
                    patchNode(selected.local_id, {}, { owner: null });
                  } else {
                    patchNode(selected.local_id, {}, {
                      owner: {
                        type: value === "agent" ? "agent" : "user",
                        id: selected.fields.owner?.id ?? "",
                      },
                    });
                  }
                }}
              >
                <option value="__none__">{t(($) => $.editor.priorities.none)}</option>
                <option value="user">{t(($) => $.editor.ownerTypes.user)}</option>
                <option value="agent">{t(($) => $.editor.ownerTypes.agent)}</option>
              </NativeSelect>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-owner-id">{t(($) => $.editor.fields.ownerId)}</Label>
              <Input
                id="split-node-owner-id"
                value={selected.fields.owner?.id ?? ""}
                disabled={disabled || !selected.fields.owner}
                onChange={(event) =>
                  patchNode(selected.local_id, {}, {
                    owner: selected.fields.owner
                      ? { ...selected.fields.owner, id: event.target.value }
                      : null,
                  })
                }
              />
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-solution-refs">{t(($) => $.editor.fields.solutionRefs)}</Label>
              <Input
                id="split-node-solution-refs"
                value={selected.fields.solution_refs.join(", ")}
                disabled={disabled}
                onChange={(event) =>
                  patchNode(selected.local_id, {}, { solution_refs: splitComma(event.target.value) })
                }
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-followers">{t(($) => $.editor.fields.followers)}</Label>
              <Input
                id="split-node-followers"
                value={selected.fields.followers.join(", ")}
                disabled={disabled}
                onChange={(event) =>
                  patchNode(selected.local_id, {}, { followers: splitComma(event.target.value) })
                }
              />
            </div>
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-parent">{t(($) => $.editor.fields.parent)}</Label>
              <NativeSelect
                id="split-node-parent"
                value={selected.parent_local_id ?? "__none__"}
                disabled={disabled || validParents.length === 0}
                onChange={(event) =>
                  moveNode(
                    selected.local_id,
                    event.target.value === "__none__" ? null : event.target.value,
                  )
                }
              >
                {validParents.map((parent) => (
                  <option key={parent.value} value={parent.value}>
                    {parent.label}
                  </option>
                ))}
              </NativeSelect>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-node-reason">{t(($) => $.editor.reason)}</Label>
              <Input
                id="split-node-reason"
                value={selected.reason}
                disabled={disabled}
                onChange={(event) => patchNode(selected.local_id, { reason: event.target.value })}
              />
            </div>
          </div>

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="split-node-comment">{t(($) => $.editor.fields.comment)}</Label>
            <Textarea
              id="split-node-comment"
              rows={2}
              value={selected.fields.comment ?? ""}
              disabled={disabled}
              onChange={(event) => patchNode(selected.local_id, {}, { comment: event.target.value })}
            />
          </div>

          {Object.keys(selected.fields.custom ?? {}).length > 0 ? (
            <div className="flex flex-col gap-1">
              <span className="text-caption font-medium text-muted-foreground">
                {t(($) => $.editor.fields.custom)}
              </span>
              <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-caption">
                {Object.entries(selected.fields.custom).map(([key, value]) => (
                  <React.Fragment key={key}>
                    <dt className="text-muted-foreground">{key}</dt>
                    <dd className="break-all">
                      {typeof value === "string" ? value : JSON.stringify(value)}
                    </dd>
                  </React.Fragment>
                ))}
              </dl>
            </div>
          ) : null}
        </div>
      ) : nodes.length > 0 ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.editor.selectNode)}</p>
      ) : null}
    </div>
  );
}

function prefillFieldsCompat(prefill: SplitPrefill | null): Partial<SplitFields> {
  if (!prefill) return {};
  const fields = prefill.fields ?? {};
  return emptyFields(fields);
}

function AlertCircleIcon() {
  return <CircleAlert aria-hidden />;
}

type Translate = ReturnType<typeof useT<"collab_split">>["t"];

export function violationMessage(violation: SplitViolation, t: Translate): string {
  const codes = [
    "TREE_EMPTY",
    "NODE_LIMIT",
    "MISSING_LOCAL_ID",
    "DUPLICATE_LOCAL_ID",
    "TITLE_REQUIRED",
    "INVALID_TYPE",
    "INVALID_OWNER",
    "INVALID_FIELD",
    "INVALID_KIND",
    "LAYER_LIMIT",
    "INVALID_ROOT_KIND",
    "INVALID_PARENT",
    "MISSING_PARENT",
    "SUB_ISSUE_DISABLED",
    "PRIMARY_CONFLICT",
    "TREE_TOO_LARGE",
  ] as const;
  if ((codes as readonly string[]).includes(violation.code)) {
    return t(($) => $.validation[violation.code as (typeof codes)[number]]);
  }
  return violation.code;
}
