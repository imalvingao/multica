"use client";

import * as React from "react";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import type { Receiver } from "@multica/core/collab/t07/schema";
import {
  applySplitTreeEdit,
  canRedoSplitTree,
  canUndoSplitTree,
  childKindOf,
  collectSubtreeIds,
  countDescendants,
  flattenSplitTree,
  markNodeReviewed,
  redoSplitTreeEdit,
  rootKindForSource,
  SPLIT_MAX_DEPTH,
  SPLIT_MAX_NODES,
  undoSplitTreeEdit,
  type SplitEditableNode,
  type SplitKind,
  type SplitNodeFields,
  type SplitSourceKind,
  type SplitStep,
  type SplitTreeEditState,
  type SplitValidationIssue,
} from "@multica/core/collab/split";
import { ActorPicker, useCollabActorDirectory } from "../t07/actor-picker";
import { kindLabel, useSplitT } from "./shared";

export interface SplitTreeEditorProps {
  sourceKind: SplitSourceKind;
  existingPrimaryId?: string | null;
  state: SplitTreeEditState;
  onStateChange: (state: SplitTreeEditState) => void;
  selectedId: string | null;
  onSelect: (id: string | null) => void;
  includeChildren: boolean;
  onIncludeChildrenChange?: (includeChildren: boolean) => void;
  editable?: boolean;
  issues?: SplitValidationIssue[];
  solutionOptions?: Array<{ id: string; name: string; disabled?: boolean }>;
  /** Fixed solution references bound to newly added story nodes (e.g. epic split). */
  defaultSolutionRefs?: string[];
  onCascadeDelete?: (removedCount: number) => void;
  onRegenerate?: () => void;
  regenerating?: boolean;
  steps?: SplitStep[];
  onNotice?: (message: string) => void;
}

const PRIORITY_VALUES = ["urgent", "high", "medium", "low"] as const;
const STORY_TYPE_VALUES = ["user_story", "enabler_story"] as const;

function fieldIssueCodes(
  issues: SplitValidationIssue[],
  localId: string,
): Map<string, string[]> {
  const map = new Map<string, string[]>();
  for (const issue of issues) {
    if (issue.local_id !== localId) continue;
    const list = map.get(issue.field) ?? [];
    list.push(issue.code);
    map.set(issue.field, list);
  }
  return map;
}

function toReceiver(actor: SplitNodeFields["owner"]): Receiver | null {
  if (!actor) return null;
  return { kind: actor.type, id: actor.id };
}

function fromReceiver(receiver: Receiver | null): SplitNodeFields["owner"] {
  if (!receiver) return null;
  return { type: receiver.kind, id: receiver.id };
}

/**
 * Candidate tree editor: left pane edits structure (add sibling/child, cascade
 * delete, undo/redo, include-children); right pane edits the selected node's
 * fields. Parent edits always go through `updateNodeParent` so descendants are
 * flagged for human re-review.
 */
export function SplitTreeEditor({
  sourceKind,
  existingPrimaryId = null,
  state,
  onStateChange,
  selectedId,
  onSelect,
  includeChildren,
  onIncludeChildrenChange,
  editable = true,
  issues = [],
  solutionOptions = [],
  defaultSolutionRefs = [],
  onCascadeDelete,
  onRegenerate,
  regenerating = false,
  steps,
  onNotice,
}: SplitTreeEditorProps) {
  const t = useSplitT();
  const { people } = useCollabActorDirectory();
  const [customText, setCustomText] = React.useState("{}");
  const [customInvalid, setCustomInvalid] = React.useState(false);

  const flat = React.useMemo(() => flattenSplitTree(state.nodes), [state.nodes]);
  const selected = state.nodes.find((node) => node.local_id === selectedId) ?? null;
  const rootKind = rootKindForSource(sourceKind, existingPrimaryId);
  const issuesByNode = React.useMemo(() => {
    const map = new Map<string, string[]>();
    for (const issue of issues) {
      if (!issue.local_id) continue;
      const list = map.get(issue.local_id) ?? [];
      list.push(issue.code);
      map.set(issue.local_id, list);
    }
    return map;
  }, [issues]);

  // Reset the custom JSON draft whenever the selection changes.
  const selectedRef = React.useRef(selected);
  selectedRef.current = selected;
  React.useEffect(() => {
    const current = selectedRef.current;
    if (!current) return;
    setCustomText(JSON.stringify(current.fields.custom ?? {}, null, 2));
    setCustomInvalid(false);
  }, [selectedId]);

  function apply(action: Parameters<typeof applySplitTreeEdit>[1]) {
    if (!editable) return;
    const result = applySplitTreeEdit(state, action);
    if (result.error) return;
    onStateChange(result.state);
    if (result.addedId) onSelect(result.addedId);
    if (result.removedIds && selectedId && result.removedIds.includes(selectedId)) {
      onSelect(null);
    }
    if (result.removedCount && result.removedCount > 1) {
      onNotice?.(t(($) => $.tree.deleted, { count: result.removedCount }));
    }
  }

  function patchFields(patch: Partial<SplitNodeFields>) {
    if (!selected) return;
    apply({ type: "update_fields", nodeId: selected.local_id, patch });
  }

  function reparent(parentId: string) {
    if (!selected) return;
    const nextParentId = parentId === "__none__" ? null : parentId;
    apply({ type: "update_parent", nodeId: selected.local_id, parentLocalId: nextParentId });
  }

  function toggleFollower(actorId: string, checked: boolean) {
    if (!selected) return;
    const current = selected.fields.followers;
    const next = checked
      ? current.includes(actorId)
        ? current
        : [...current, actorId]
      : current.filter((id) => id !== actorId);
    patchFields({ followers: next });
  }

  function addFieldsForKind(kind: SplitKind): Partial<SplitNodeFields> | undefined {
    if (kind === "story" && defaultSolutionRefs.length > 0) {
      return { solution_refs: [...defaultSolutionRefs] };
    }
    return undefined;
  }

  function toggleSolution(id: string, checked: boolean) {
    if (!selected) return;
    const current = selected.fields.solution_refs;
    const next = checked
      ? current.includes(id)
        ? current
        : [...current, id]
      : current.filter((item) => item !== id);
    patchFields({ solution_refs: next });
  }

  function handleCustomChange(text: string) {
    setCustomText(text);
    if (!selected) return;
    try {
      const parsed: unknown = JSON.parse(text.trim() || "{}");
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        setCustomInvalid(false);
        patchFields({ custom: parsed as Record<string, unknown> });
      } else {
        setCustomInvalid(true);
      }
    } catch {
      setCustomInvalid(true);
    }
  }

  const selectedIssues = selected ? fieldIssueCodes(issues, selected.local_id) : new Map();
  const messageFor = (field: string): string | null => {
    const codes = selectedIssues.get(field);
    if (!codes || codes.length === 0) return null;
    return t(($) => $.validation.issue, {
      id: selected?.local_id ?? "",
      field,
      message: codes.join(", "),
    });
  };

  const selectedHasChildren = selected ? countDescendants(state.nodes, selected.local_id) > 0 : false;
  const selectedChildKind = selected ? childKindOf(selected.kind) : null;
  const childLayerEnabled =
    selectedChildKind === null ||
    !steps ||
    steps.some((step) => step.kind === selectedChildKind);
  const canAddChild =
    !!selected && selectedChildKind !== null && childLayerEnabled && state.nodes.length < SPLIT_MAX_NODES;

  // Valid new parents exclude the node itself and its subtree, and must be
  // one kind above so the layer chain stays valid.
  const parentCandidates = selected
    ? state.nodes.filter((candidate) => {
        if (childKindOf(candidate.kind) !== selected.kind) return false;
        return !collectSubtreeIds(state.nodes, selected.local_id).includes(candidate.local_id);
      })
    : [];

  const solutionName = (id: string) =>
    solutionOptions.find((option) => option.id === id)?.name ?? id;

  return (
    <div className="grid gap-4 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]" data-testid="split-tree-editor">
      <div className="flex flex-col gap-2 rounded-md border border-border p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-label font-medium">{t(($) => $.tree.title)}</h3>
          <div className="flex flex-wrap items-center gap-1">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!editable || !canUndoSplitTree(state)}
              onClick={() => {
                onStateChange(undoSplitTreeEdit(state));
                if (selectedId && !state.nodes.some((n) => n.local_id === selectedId)) {
                  onSelect(null);
                }
              }}
              data-testid="split-undo"
            >
              {t(($) => $.tree.undo)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!editable || !canRedoSplitTree(state)}
              onClick={() => onStateChange(redoSplitTreeEdit(state))}
              data-testid="split-redo"
            >
              {t(($) => $.tree.redo)}
            </Button>
            {onRegenerate ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!editable || regenerating}
                onClick={onRegenerate}
                data-testid="split-regenerate"
              >
                {regenerating ? t(($) => $.tree.regenerating) : t(($) => $.tree.regenerate)}
              </Button>
            ) : null}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!editable || state.nodes.length >= SPLIT_MAX_NODES}
            onClick={() =>
              apply({
                type: "add_root",
                sourceKind,
                existingPrimaryId,
                defaultFields: addFieldsForKind(rootKind),
              })
            }
            data-testid="split-add-root"
          >
            {t(($) => $.tree.empty_action)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!editable || !selected || state.nodes.length >= SPLIT_MAX_NODES}
            onClick={() => {
              if (selected) {
                apply({
                  type: "add_sibling",
                  nodeId: selected.local_id,
                  defaultFields: addFieldsForKind(selected.kind),
                });
              }
            }}
            data-testid="split-add-sibling"
          >
            {t(($) => $.tree.add_sibling)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!editable || !selected || !canAddChild}
            onClick={() => {
              if (selected) {
                apply({
                  type: "add_child",
                  nodeId: selected.local_id,
                  includeChildren,
                  defaultFields: addFieldsForKind(childKindOf(selected.kind) ?? "story"),
                });
              }
            }}
            data-testid="split-add-child"
          >
            {t(($) => $.tree.add_child)}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!editable || !selected}
            onClick={() => {
              if (!selected) return;
              const descendants = countDescendants(state.nodes, selected.local_id);
              const removedCount = descendants + 1;
              apply({ type: "delete", nodeId: selected.local_id });
              if (descendants > 0) onCascadeDelete?.(removedCount);
            }}
            data-testid="split-delete"
          >
            {selected && selectedHasChildren
              ? t(($) => $.tree.delete_cascade, {
                  count: countDescendants(state.nodes, selected.local_id) + 1,
                })
              : t(($) => $.tree.delete)}
          </Button>
        </div>

        <label className="flex items-center gap-2 text-caption">
          <Checkbox
            checked={includeChildren}
            disabled={!editable || !onIncludeChildrenChange}
            onCheckedChange={(checked) => onIncludeChildrenChange?.(checked === true)}
            data-testid="split-include-children"
          />
          <span>{t(($) => $.tree.children_toggle)}</span>
        </label>

        {state.nodes.length === 0 ? (
          <p className="rounded-md border border-dashed border-border p-3 text-caption text-muted-foreground" data-testid="split-tree-empty">
            {t(($) => $.tree.empty)}
          </p>
        ) : (
          <ul className="flex flex-col gap-1" role="tree" aria-label={t(($) => $.tree.title)}>
            {flat.map(({ node, depth }) => {
              const bound = issuesByNode.get(node.local_id) ?? [];
              const active = node.local_id === selectedId;
              return (
                <li key={node.local_id} role="treeitem" aria-selected={active}>
                  <button
                    type="button"
                    onClick={() => onSelect(node.local_id)}
                    className={cn(
                      "flex w-full items-center gap-1.5 rounded-menu-item px-2 py-1.5 text-left text-label transition-colors hover:bg-accent",
                      active && "bg-accent/60 font-medium",
                    )}
                    style={{ paddingLeft: `${8 + (depth - 1) * 14}px` }}
                    data-testid={`split-node-${node.local_id}`}
                  >
                    <span className="shrink-0 text-caption text-muted-foreground">
                      {node.local_id}
                    </span>
                    <Badge variant="neutral">{kindLabel(t, node.kind)}</Badge>
                    <span className="min-w-0 flex-1 truncate">
                      {node.fields.title.trim() || t(($) => $.tree.new_node)}
                    </span>
                    {node.edited ? (
                      <Badge variant="neutral">{t(($) => $.tree.edited)}</Badge>
                    ) : null}
                    {node.review_pending ? (
                      <Badge variant="category">{t(($) => $.tree.pending_review)}</Badge>
                    ) : null}
                    {bound.length > 0 ? (
                      <Badge variant="destructive" aria-label={t(($) => $.validation.title)}>
                        {bound.length}
                      </Badge>
                    ) : null}
                  </button>
                </li>
              );
            })}
          </ul>
        )}
        <p className="text-caption text-muted-foreground">
          {t(($) => $.diff.counts, { count: state.nodes.length })}
          {" · "}
          {t(($) => $.validation.title)}
        </p>
      </div>

      <div className="flex flex-col gap-3 rounded-md border border-border p-3" data-testid="split-node-editor">
        <div className="flex items-center justify-between gap-2">
          <h3 className="text-label font-medium">{t(($) => $.editor.title)}</h3>
          {selected?.review_pending ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!editable}
              onClick={() => {
                onStateChange({
                  nodes: markNodeReviewed(state.nodes, selected.local_id),
                  past: [...state.past, state.nodes],
                  future: [],
                });
              }}
              data-testid="split-mark-reviewed"
            >
              {t(($) => $.tree.mark_reviewed)}
            </Button>
          ) : null}
        </div>
        {!selected ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.editor.select_node)}</p>
        ) : (
          <>
            {selected.parent_local_id || selected.kind !== rootKind ? (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="split-parent">{t(($) => $.editor.parent)}</Label>
                <Select
                  items={[
                    ...(selected.kind === rootKind
                      ? [{ value: "__none__", label: t(($) => $.editor.parent_none) }]
                      : []),
                    ...parentCandidates.map((candidate) => ({
                      value: candidate.local_id,
                      label: `${candidate.local_id} · ${candidate.fields.title || t(($) => $.tree.new_node)}`,
                    })),
                  ]}
                  value={selected.parent_local_id ?? "__none__"}
                  onValueChange={(value) => reparent(String(value))}
                  disabled={!editable}
                >
                  <SelectTrigger id="split-parent" data-testid="split-parent-select">
                    <SelectValue placeholder={t(($) => $.editor.parent)} />
                  </SelectTrigger>
                  <SelectContent>
                    {selected.kind === rootKind ? (
                      <SelectItem value="__none__">{t(($) => $.editor.parent_none)}</SelectItem>
                    ) : null}
                    {parentCandidates.map((candidate) => (
                      <SelectItem key={candidate.local_id} value={candidate.local_id}>
                        {candidate.local_id} · {candidate.fields.title || t(($) => $.tree.new_node)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {messageFor("parent_local_id") ? (
                  <p className="text-caption text-destructive">{messageFor("parent_local_id")}</p>
                ) : null}
              </div>
            ) : null}

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-title">{t(($) => $.editor.title_field)}</Label>
              <Input
                id="split-title"
                value={selected.fields.title}
                placeholder={t(($) => $.editor.title_placeholder)}
                disabled={!editable}
                onChange={(event) => patchFields({ title: event.target.value })}
                aria-invalid={selectedIssues.has("title") || undefined}
                data-testid="split-title-input"
              />
              {messageFor("title") ? (
                <p className="text-caption text-destructive" role="alert">
                  {messageFor("title")}
                </p>
              ) : null}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-description">{t(($) => $.editor.description)}</Label>
              <Textarea
                id="split-description"
                value={selected.fields.description}
                disabled={!editable}
                onChange={(event) => patchFields({ description: event.target.value })}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-criteria">{t(($) => $.editor.criteria)}</Label>
              <Textarea
                id="split-criteria"
                value={selected.fields.criteria.join("\n")}
                disabled={!editable}
                onChange={(event) =>
                  patchFields({
                    criteria: event.target.value
                      .split("\n")
                      .map((line) => line.trim())
                      .filter((line) => line.length > 0),
                  })
                }
              />
              <p className="text-caption text-muted-foreground">{t(($) => $.editor.criteria_hint)}</p>
            </div>

            {selected.kind === "story" ? (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="split-type">{t(($) => $.editor.type)}</Label>
                <Select
                  items={[
                    { value: "__none__", label: t(($) => $.editor.type_none) },
                    { value: "user_story", label: t(($) => $.editor.type_user_story) },
                    { value: "enabler_story", label: t(($) => $.editor.type_enabler_story) },
                  ]}
                  value={selected.fields.type ?? "__none__"}
                  onValueChange={(value) =>
                    patchFields({ type: String(value) === "__none__" ? null : String(value) })
                  }
                  disabled={!editable}
                >
                  <SelectTrigger id="split-type" data-testid="split-type-select">
                    <SelectValue placeholder={t(($) => $.editor.type)} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="__none__">{t(($) => $.editor.type_none)}</SelectItem>
                    {STORY_TYPE_VALUES.map((value) => (
                      <SelectItem key={value} value={value}>
                        {value === "user_story"
                          ? t(($) => $.editor.type_user_story)
                          : t(($) => $.editor.type_enabler_story)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {messageFor("type") ? (
                  <p className="text-caption text-destructive">{messageFor("type")}</p>
                ) : null}
              </div>
            ) : null}

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-priority">{t(($) => $.editor.priority)}</Label>
              <Select
                items={[
                  { value: "__none__", label: t(($) => $.editor.priority_none) },
                  { value: "urgent", label: t(($) => $.editor.priority_urgent) },
                  { value: "high", label: t(($) => $.editor.priority_high) },
                  { value: "medium", label: t(($) => $.editor.priority_medium) },
                  { value: "low", label: t(($) => $.editor.priority_low) },
                ]}
                value={selected.fields.priority ?? "__none__"}
                onValueChange={(value) =>
                  patchFields({ priority: String(value) === "__none__" ? null : String(value) })
                }
                disabled={!editable}
              >
                <SelectTrigger id="split-priority" data-testid="split-priority-select">
                  <SelectValue placeholder={t(($) => $.editor.priority)} />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="__none__">{t(($) => $.editor.priority_none)}</SelectItem>
                  {PRIORITY_VALUES.map((value) => (
                    <SelectItem key={value} value={value}>
                      {value === "urgent"
                        ? t(($) => $.editor.priority_urgent)
                        : value === "high"
                          ? t(($) => $.editor.priority_high)
                          : value === "medium"
                            ? t(($) => $.editor.priority_medium)
                            : t(($) => $.editor.priority_low)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-owner">{t(($) => $.editor.owner)}</Label>
              <ActorPicker
                id="split-owner"
                value={toReceiver(selected.fields.owner)}
                onChange={(receiver) => patchFields({ owner: fromReceiver(receiver) })}
                disabled={!editable}
                allowClear
                placeholder={t(($) => $.editor.owner_placeholder)}
                aria-label={t(($) => $.editor.owner)}
              />
              {messageFor("owner") ? (
                <p className="text-caption text-destructive">{messageFor("owner")}</p>
              ) : null}
            </div>

            <fieldset className="flex flex-col gap-1" disabled={!editable}>
              <legend className="text-caption font-medium">{t(($) => $.editor.followers)}</legend>
              {selected.fields.followers.length === 0 && people.length === 0 ? (
                <p className="text-caption text-muted-foreground">{t(($) => $.editor.followers_empty)}</p>
              ) : (
                <div className="flex flex-col gap-1">
                  {people.map((person) => (
                    <label key={person.id} className="flex items-center gap-2 text-caption">
                      <Checkbox
                        checked={selected.fields.followers.includes(person.id)}
                        disabled={!editable}
                        onCheckedChange={(checked) => toggleFollower(person.id, checked === true)}
                      />
                      <span>{person.name}</span>
                    </label>
                  ))}
                </div>
              )}
              <p className="text-caption text-muted-foreground">{t(($) => $.editor.followers_hint)}</p>
            </fieldset>

            <fieldset className="flex flex-col gap-1" disabled={!editable}>
              <legend className="text-caption font-medium">{t(($) => $.editor.solution_refs)}</legend>
              {solutionOptions.length === 0 && selected.fields.solution_refs.length === 0 ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.editor.solution_refs_empty)}
                </p>
              ) : (
                <div className="flex flex-col gap-1">
                  {solutionOptions.map((option) => (
                    <label key={option.id} className="flex items-center gap-2 text-caption">
                      <Checkbox
                        checked={selected.fields.solution_refs.includes(option.id)}
                        disabled={
                          !editable ||
                          (option.disabled === true &&
                            !selected.fields.solution_refs.includes(option.id))
                        }
                        onCheckedChange={(checked) => toggleSolution(option.id, checked === true)}
                      />
                      <span>{option.name}</span>
                    </label>
                  ))}
                  {selected.fields.solution_refs
                    .filter((id) => !solutionOptions.some((option) => option.id === id))
                    .map((id) => (
                      <label key={id} className="flex items-center gap-2 text-caption">
                        <Checkbox
                          checked
                          disabled={!editable}
                          onCheckedChange={(checked) => toggleSolution(id, checked === true)}
                        />
                        <span>{solutionName(id)}</span>
                      </label>
                    ))}
                </div>
              )}
              <p className="text-caption text-muted-foreground">
                {t(($) => $.editor.solution_refs_hint)}
              </p>
            </fieldset>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-custom">{t(($) => $.editor.custom)}</Label>
              <Textarea
                id="split-custom"
                value={customText}
                disabled={!editable}
                onChange={(event) => handleCustomChange(event.target.value)}
                aria-invalid={customInvalid || undefined}
                data-testid="split-custom-input"
              />
              {customInvalid ? (
                <p className="text-caption text-destructive" role="alert">
                  {t(($) => $.editor.custom_invalid)}
                </p>
              ) : (
                <p className="text-caption text-muted-foreground">{t(($) => $.editor.custom_hint)}</p>
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="split-comment">{t(($) => $.editor.comment)}</Label>
              <Textarea
                id="split-comment"
                value={selected.fields.comment ?? ""}
                disabled={!editable}
                onChange={(event) => patchFields({ comment: event.target.value || null })}
              />
              <p className="text-caption text-muted-foreground">{t(($) => $.editor.comment_hint)}</p>
            </div>

            {steps && steps.length > 0 ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.steps_title)}: {steps.length}
              </p>
            ) : null}
            {selected.kind === "sub_issue" && !includeChildren ? (
              <p className="text-caption text-destructive">{messageFor("include_children")}</p>
            ) : null}
            <p className="text-caption text-muted-foreground">
              {SPLIT_MAX_NODES} / {SPLIT_MAX_DEPTH}
            </p>
          </>
        )}
      </div>
    </div>
  );
}

export type { SplitEditableNode, SplitKind };
