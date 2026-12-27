"use client";

import * as React from "react";
import { AlertCircle, Plus, Save, Trash2, X } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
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
import { Switch } from "@multica/ui/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  ACCEPTANCE_KINDS,
  BUILT_IN_FIELDS,
  COLLAB_TAB_KEYS,
  FIELD_TYPES,
  GATE_SIGN_MODES,
  RECEIVER_SCOPES,
  STATE_CATEGORIES,
  issuesAtPath,
  issuesForTab,
  type CollabScope,
  type CollabTabKey,
  type CollabTemplateConfig,
  type CollabValidationIssue,
  validateTemplateConfig,
} from "@multica/core/collab";
import { useT } from "../i18n";
import { useCollabText, type CollabEditorModel } from "./helpers";

type UpdateDraft = (mutate: (draft: CollabTemplateConfig) => void) => void;

interface TemplateEditorProps {
  editor: CollabEditorModel;
  scope: CollabScope;
  readOnly: boolean;
  permissionBlocked: boolean;
  issues: CollabValidationIssue[];
  pending: boolean;
  canSubmit: boolean;
  onDraftChange: UpdateDraft;
  onSave: () => void;
  onArchive: () => void;
  onOverride: () => void;
}

function splitList(value: string): string[] {
  return value
    .split(",")
    .map((item) => item.trim())
    .filter(Boolean);
}

function toggleValue(list: string[], value: string, checked: boolean): string[] {
  if (checked) return list.includes(value) ? list : [...list, value];
  return list.filter((item) => item !== value);
}

function FieldBlock({
  id,
  label,
  hint,
  children,
}: {
  id?: string;
  label: string;
  hint?: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {hint ? <p className="text-caption text-muted-foreground">{hint}</p> : null}
    </div>
  );
}

function SwitchField({
  label,
  checked,
  disabled,
  onChange,
}: {
  label: string;
  checked: boolean;
  disabled: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="flex items-center gap-2 text-caption text-foreground">
      <Switch
        checked={checked}
        onCheckedChange={(next) => onChange(next === true)}
        disabled={disabled}
      />
      <span>{label}</span>
    </label>
  );
}

function issueText(
  text: (key: string, options?: Record<string, unknown>) => string,
  issues: CollabValidationIssue[],
): string[] {
  return issues.map((issue) =>
    text(`validation.${issue.code}`, issue.params ?? {}),
  );
}

export function TemplateEditor({
  editor,
  scope,
  readOnly,
  permissionBlocked,
  issues,
  pending,
  canSubmit,
  onDraftChange,
  onSave,
  onArchive,
  onOverride,
}: TemplateEditorProps) {
  const { t } = useT("collab");
  const text = useCollabText();
  const [activeTab, setActiveTab] = React.useState<CollabTabKey>("basics");

  const draft = editor.draft;
  const scopeLabel = text(`scopeLabel.${scope.kind}`);
  const sourceLabel = editor.inheritedSource
    ? text(`scopeLabel.${editor.inheritedSource}`)
    : scopeLabel;

  const title =
    editor.mode === "new"
      ? t(($) => $.editor.newTitle)
      : editor.mode === "override"
        ? t(($) => $.editor.overrideTitle, { source: sourceLabel })
        : editor.mode === "inherited"
          ? t(($) => $.editor.inheritedTitle)
          : t(($) => $.editor.editTitle, {
              type:
                draft.type.name ||
                draft.type.code ||
                t(($) => $.list.noCode),
            });

  const dirty = JSON.stringify(draft) !== editor.baseline;
  const locked = readOnly || permissionBlocked;
  const ownIncomplete =
    editor.mode === "own" &&
    !!editor.record &&
    !!editor.fallbackRecord &&
    validateTemplateConfig(editor.record).length > 0;

  const stateOptions = React.useMemo(() => {
    const seen = new Set<string>();
    const options: Array<{ value: string; label: string }> = [];
    for (const state of draft.states) {
      const code = state.code.trim();
      if (!code || seen.has(code)) continue;
      seen.add(code);
      options.push({ value: code, label: state.name ? `${state.name} (${code})` : code });
    }
    return options;
  }, [draft.states]);

  const fromOptions = React.useMemo(
    () => [{ value: "", label: t(($) => $.transitionsTab.selectPlaceholder) }, ...stateOptions],
    [stateOptions, t],
  );

  const tabLabel: Record<CollabTabKey, string> = {
    basics: t(($) => $.tabs.basics),
    states: t(($) => $.tabs.states),
    transitions: t(($) => $.tabs.transitions),
    fields: t(($) => $.tabs.fields),
    gates: t(($) => $.tabs.gates),
    acceptances: t(($) => $.tabs.acceptances),
  };

  return (
    <>
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex flex-col gap-1.5">
              <div className="flex flex-wrap items-center gap-2">
                <CardTitle>{title}</CardTitle>
                <Badge variant="neutral">{scopeLabel}</Badge>
                {editor.mode === "inherited" || ownIncomplete ? (
                  <Badge variant="info">
                    {t(($) => $.inheritance.sourceBadgeInherited, {
                      source: text(`scopeLabel.${editor.mode === "own" ? editor.fallbackSource ?? "tenant" : editor.inheritedSource ?? "tenant"}`),
                    })}
                  </Badge>
                ) : editor.mode === "own" ? (
                  <Badge variant="success">{t(($) => $.inheritance.sourceBadgeOwn)}</Badge>
                ) : editor.mode === "override" ? (
                  <Badge variant="warning">{t(($) => $.inheritance.ownOverride)}</Badge>
                ) : null}
                {editor.mode === "inherited" ? (
                  <Badge variant="neutral">{t(($) => $.editor.readOnly)}</Badge>
                ) : null}
              </div>
              <CardDescription>
                {editor.mode === "inherited"
                  ? t(($) => $.editor.readOnlyHint)
                  : editor.mode === "override"
                    ? t(($) => $.editor.draftOverridesInherited, {
                        source: sourceLabel,
                        scope: scopeLabel,
                      })
                    : editor.mode === "new"
                      ? t(($) => $.editor.createNewHint)
                      : ownIncomplete
                        ? t(($) => $.inheritance.ownDraftIncomplete)
                        : t(($) => $.inheritance.ownOverrideHint, { scope: scopeLabel })}
              </CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {editor.mode === "inherited" && !permissionBlocked ? (
                <Button size="sm" onClick={onOverride} disabled={pending}>
                  {t(($) => $.editor.startOverride)}
                </Button>
              ) : null}
              {editor.mode === "own" && editor.id && !permissionBlocked ? (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={onArchive}
                  disabled={pending || readOnly}
                >
                  <Trash2 className="size-4" />
                  {t(($) => $.editor.archive)}
                </Button>
              ) : null}
              {editor.mode !== "inherited" ? (
                <Button size="sm" onClick={onSave} disabled={!canSubmit || pending || readOnly}>
                  <Save className="size-4" />
                  {pending ? t(($) => $.editor.saving) : t(($) => $.editor.save)}
                </Button>
              ) : null}
            </div>
          </div>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {editor.mode === "inherited" ? (
            <Alert>
              <AlertDescription>
                {t(($) => $.inheritance.inheritedHint, { source: sourceLabel })}
              </AlertDescription>
            </Alert>
          ) : ownIncomplete ? (
            <Alert>
              <AlertDescription>{t(($) => $.inheritance.ownDraftIncomplete)}</AlertDescription>
            </Alert>
          ) : null}

          {issues.length > 0 ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>
                {t(($) => $.editor.validationSummary, { count: issues.length })}
              </AlertTitle>
              <AlertDescription>
                <ul className="mt-1 list-disc space-y-1 pl-4">
                  {issueText(text, issues).map((message, index) => (
                    <li key={`${issues[index]?.path ?? index}-${index}`}>{message}</li>
                  ))}
                </ul>
              </AlertDescription>
            </Alert>
          ) : null}

          <Tabs
            value={activeTab}
            onValueChange={(value) => setActiveTab(value as CollabTabKey)}
          >
            <TabsList className="flex h-auto w-full flex-wrap justify-start gap-1">
              {COLLAB_TAB_KEYS.map((tab) => {
                const count = issuesForTab(issues, tab).length;
                return (
                  <TabsTrigger key={tab} value={tab} className="flex-none">
                    {tabLabel[tab]}
                    {count > 0 ? (
                      <Badge variant="destructive" className="ml-1">
                        {t(($) => $.editor.invalidTab, { count })}
                      </Badge>
                    ) : null}
                  </TabsTrigger>
                );
              })}
            </TabsList>

            <TabsContent value="basics">
              <BasicsTab
                editor={editor}
                scopeLabel={scopeLabel}
                readOnly={locked}
                issues={issues}
                onDraftChange={onDraftChange}
              />
            </TabsContent>
            <TabsContent value="states">
              <StatesTab
                draft={draft}
                readOnly={locked}
                issues={issues}
                onDraftChange={onDraftChange}
              />
            </TabsContent>
            <TabsContent value="transitions">
              <TransitionsTab
                draft={draft}
                stateOptions={fromOptions}
                readOnly={locked}
                issues={issues}
                onDraftChange={onDraftChange}
              />
            </TabsContent>
            <TabsContent value="fields">
              <FieldsTab
                draft={draft}
                readOnly={locked}
                issues={issues}
                onDraftChange={onDraftChange}
              />
            </TabsContent>
            <TabsContent value="gates">
              <GatesTab
                draft={draft}
                stateOptions={fromOptions}
                readOnly={locked}
                issues={issues}
                onDraftChange={onDraftChange}
              />
            </TabsContent>
            <TabsContent value="acceptances">
              <AcceptancesTab
                draft={draft}
                stateOptions={fromOptions}
                readOnly={locked}
                issues={issues}
                onDraftChange={onDraftChange}
              />
            </TabsContent>
          </Tabs>

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
            <span className="text-caption text-muted-foreground">
              {dirty ? t(($) => $.editor.dirty) : t(($) => $.editor.unchanged)}
            </span>
            <span className="text-caption text-muted-foreground">
              {editor.mode === "inherited"
                ? t(($) => $.inheritance.effectiveInherited, {
                    source: sourceLabel,
                    rev: editor.rev ?? 0,
                  })
                : ownIncomplete && editor.fallbackRecord
                  ? t(($) => $.inheritance.effectiveInherited, {
                      source: text(`scopeLabel.${editor.fallbackSource ?? "tenant"}`),
                      rev: editor.fallbackRecord.rev,
                    })
                  : editor.mode === "own" && editor.rev !== null
                    ? t(($) => $.inheritance.effectiveOwn, { rev: editor.rev })
                  : editor.mode === "new"
                    ? t(($) => $.inheritance.effectiveNone)
                    : t(($) => $.inheritance.effectiveDraft)}
            </span>
          </div>
        </CardContent>
      </Card>
    </>
  );
}

function BasicsTab({
  editor,
  scopeLabel,
  readOnly,
  issues,
  onDraftChange,
}: {
  editor: CollabEditorModel;
  scopeLabel: string;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
}) {
  const { t } = useT("collab");
  const draft = editor.draft;
  const codeInvalid = issuesAtPath(issues, "type.code").length > 0;
  const nameInvalid = issuesAtPath(issues, "type.name").length > 0;

  return (
    <div className="flex flex-col gap-4 py-3">
      <div>
        <h3 className="text-label font-medium">{t(($) => $.basics.title)}</h3>
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        <FieldBlock
          id="collab-type-code"
          label={t(($) => $.basics.code)}
          hint={t(($) => $.basics.codeHint)}
        >
          <Input
            id="collab-type-code"
            value={draft.type.code}
            placeholder={t(($) => $.basics.codePlaceholder)}
            aria-invalid={codeInvalid || undefined}
            disabled={readOnly}
            onChange={(event) =>
              onDraftChange((next) => {
                next.type.code = event.target.value;
              })
            }
          />
        </FieldBlock>
        <FieldBlock id="collab-type-name" label={t(($) => $.basics.name)}>
          <Input
            id="collab-type-name"
            value={draft.type.name}
            aria-invalid={nameInvalid || undefined}
            disabled={readOnly}
            onChange={(event) =>
              onDraftChange((next) => {
                next.type.name = event.target.value;
              })
            }
          />
        </FieldBlock>
      </div>
      <FieldBlock id="collab-type-description" label={t(($) => $.basics.description)}>
        <Textarea
          id="collab-type-description"
          value={draft.type.description}
          disabled={readOnly}
          onChange={(event) =>
            onDraftChange((next) => {
              next.type.description = event.target.value;
            })
          }
        />
      </FieldBlock>
      <div className="flex flex-wrap items-center gap-6">
        <SwitchField
          label={t(($) => $.basics.enabled)}
          checked={draft.type.enabled}
          disabled={readOnly}
          onChange={(checked) =>
            onDraftChange((next) => {
              next.type.enabled = checked;
            })
          }
        />
        <div className="flex items-center gap-2 text-caption text-muted-foreground">
          <span>{t(($) => $.basics.scope)}:</span>
          <span className="font-medium text-foreground">{scopeLabel}</span>
        </div>
      </div>
      <p className="text-caption text-muted-foreground">{t(($) => $.basics.enabledHint)}</p>
      {editor.mode === "inherited" ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.basics.noEditInherited)}</p>
      ) : null}
    </div>
  );
}

function StatesTab({
  draft,
  readOnly,
  issues,
  onDraftChange,
}: {
  draft: CollabTemplateConfig;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const categoryItems = STATE_CATEGORIES.map((category) => ({
    value: category,
    label: text(`statesTab.categoryOptions.${category}`),
  }));

  return (
    <div className="flex flex-col gap-4 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h3 className="text-label font-medium">{t(($) => $.statesTab.title)}</h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.statesTab.description)}
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={readOnly}
          onClick={() =>
            onDraftChange((next) => {
              next.states.push({
                code: "",
                name: "",
                is_start: false,
                is_terminal: false,
                category: "normal",
              });
            })
          }
        >
          <Plus className="size-4" />
          {t(($) => $.statesTab.add)}
        </Button>
      </div>
      {draft.states.length === 0 ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.statesTab.empty)}</p>
      ) : (
        <div className="flex flex-col gap-3">
          {draft.states.map((state, index) => {
            const codePath = `states.${index}.code`;
            const namePath = `states.${index}.name`;
            return (
              <div
                key={index}
                className="grid items-end gap-3 rounded-input border border-border p-3 sm:grid-cols-[1fr_1fr_auto_auto_10rem_auto]"
              >
                <FieldBlock label={t(($) => $.statesTab.code)}>
                  <Input
                    value={state.code}
                    aria-label={t(($) => $.statesTab.code)}
                    aria-invalid={issuesAtPath(issues, codePath).length > 0 || undefined}
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        next.states[index]!.code = event.target.value;
                      })
                    }
                  />
                </FieldBlock>
                <FieldBlock label={t(($) => $.statesTab.name)}>
                  <Input
                    value={state.name}
                    aria-label={t(($) => $.statesTab.name)}
                    aria-invalid={issuesAtPath(issues, namePath).length > 0 || undefined}
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        next.states[index]!.name = event.target.value;
                      })
                    }
                  />
                </FieldBlock>
                <SwitchField
                  label={t(($) => $.statesTab.start)}
                  checked={state.is_start}
                  disabled={readOnly}
                  onChange={(checked) =>
                    onDraftChange((next) => {
                      next.states[index]!.is_start = checked;
                    })
                  }
                />
                <SwitchField
                  label={t(($) => $.statesTab.terminal)}
                  checked={state.is_terminal}
                  disabled={readOnly}
                  onChange={(checked) =>
                    onDraftChange((next) => {
                      next.states[index]!.is_terminal = checked;
                    })
                  }
                />
                <FieldBlock label={t(($) => $.statesTab.category)}>
                  <Select
                    items={categoryItems}
                    value={state.category}
                    onValueChange={(value) =>
                      onDraftChange((next) => {
                        next.states[index]!.category = String(
                          value ?? "normal",
                        ) as typeof state.category;
                      })
                    }
                    disabled={readOnly}
                  >
                    <SelectTrigger
                      className="w-full"
                      aria-label={t(($) => $.statesTab.category)}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {categoryItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </FieldBlock>
                <Button
                  size="icon"
                  variant="ghost"
                  aria-label={t(($) => $.statesTab.remove)}
                  disabled={readOnly}
                  onClick={() =>
                    onDraftChange((next) => {
                      next.states.splice(index, 1);
                    })
                  }
                >
                  <Trash2 className="size-4" />
                </Button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function fieldOptionList(draft: CollabTemplateConfig): Array<{ key: string; label: string }> {
  const options: Array<{ key: string; label: string }> = BUILT_IN_FIELDS.map((key) => ({
    key,
    label: key,
  }));
  const seen = new Set(BUILT_IN_FIELDS as readonly string[]);
  for (const field of draft.fields) {
    const key = field.key.trim();
    if (!key || seen.has(key)) continue;
    seen.add(key);
    options.push({ key, label: field.label ? `${field.label} (${key})` : key });
  }
  return options;
}

function FieldChecklist({
  label,
  options,
  selected,
  readOnly,
  onChange,
}: {
  label: string;
  options: Array<{ key: string; label: string }>;
  selected: string[];
  readOnly: boolean;
  onChange: (next: string[]) => void;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-caption font-medium">{label}</span>
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        {options.map((option) => {
          return (
            <label key={option.key} className="flex items-center gap-2 text-caption">
              <Checkbox
                checked={selected.includes(option.key)}
                disabled={readOnly}
                onCheckedChange={(checked) =>
                  onChange(toggleValue(selected, option.key, checked === true))
                }
              />
              <span>{option.label}</span>
            </label>
          );
        })}
      </div>
    </div>
  );
}

function TransitionsTab({
  draft,
  stateOptions,
  readOnly,
  issues,
  onDraftChange,
}: {
  draft: CollabTemplateConfig;
  stateOptions: Array<{ value: string; label: string }>;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const fieldOptions = fieldOptionList(draft);
  const receiverItems = RECEIVER_SCOPES.map((scope) => ({
    value: scope,
    label: text(`transitionsTab.receiverOptions.${scope}`),
  }));
  const fieldSelectItems = fieldOptions.map((field) => ({
    value: field.key,
    label: field.label,
  }));

  return (
    <div className="flex flex-col gap-4 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h3 className="text-label font-medium">{t(($) => $.transitionsTab.title)}</h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.transitionsTab.description)}
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={readOnly}
          onClick={() =>
            onDraftChange((next) => {
              next.edges.push({
                from: "",
                to: "",
                required_fields: [],
                default_values: {},
                comment_required: false,
                receiver_scope: "none",
                receiver_roles: [],
                handover_required: false,
                editable_fields: [],
                visible_fields: [],
              });
            })
          }
        >
          <Plus className="size-4" />
          {t(($) => $.transitionsTab.add)}
        </Button>
      </div>
      {draft.edges.length === 0 ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.transitionsTab.empty)}
        </p>
      ) : (
        <div className="flex flex-col gap-4">
          {draft.edges.map((edge, index) => {
            const defaultEntries = Object.entries(edge.default_values);
            const availableForDefault = fieldOptions.find(
              (field) => !(field.key in edge.default_values),
            );
            const stateValueItems = (() => {
              const items = [...stateOptions];
              for (const value of [edge.from, edge.to]) {
                if (value && !items.some((item) => item.value === value)) {
                  items.push({ value, label: value });
                }
              }
              return items;
            })();
            return (
              <div
                key={index}
                className="flex flex-col gap-4 rounded-input border border-border p-3"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="grid flex-1 gap-3 sm:grid-cols-2">
                    <FieldBlock label={t(($) => $.transitionsTab.from)}>
                      <Select
                        items={stateValueItems}
                        value={edge.from}
                        onValueChange={(value) =>
                          onDraftChange((next) => {
                            next.edges[index]!.from = String(value ?? "");
                          })
                        }
                        disabled={readOnly}
                      >
                        <SelectTrigger
                          className="w-full"
                          aria-label={t(($) => $.transitionsTab.from)}
                          aria-invalid={
                            issuesAtPath(issues, `edges.${index}.from`).length > 0 || undefined
                          }
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {stateValueItems.map((item) => (
                            <SelectItem key={item.value} value={item.value}>
                              {item.label}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </FieldBlock>
                    <FieldBlock label={t(($) => $.transitionsTab.to)}>
                      <Select
                        items={stateValueItems}
                        value={edge.to}
                        onValueChange={(value) =>
                          onDraftChange((next) => {
                            next.edges[index]!.to = String(value ?? "");
                          })
                        }
                        disabled={readOnly}
                      >
                        <SelectTrigger
                          className="w-full"
                          aria-label={t(($) => $.transitionsTab.to)}
                          aria-invalid={
                            issuesAtPath(issues, `edges.${index}.to`).length > 0 || undefined
                          }
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {stateValueItems.map((item) => (
                            <SelectItem key={`to-${item.value}`} value={item.value}>
                              {item.label}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </FieldBlock>
                  </div>
                  <Button
                    size="icon"
                    variant="ghost"
                    aria-label={t(($) => $.transitionsTab.remove)}
                    disabled={readOnly}
                    onClick={() =>
                      onDraftChange((next) => {
                        next.edges.splice(index, 1);
                      })
                    }
                  >
                    <Trash2 className="size-4" />
                  </Button>
                </div>

                <div className="flex flex-wrap gap-x-6 gap-y-2">
                  <SwitchField
                    label={t(($) => $.transitionsTab.commentRequired)}
                    checked={edge.comment_required}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.edges[index]!.comment_required = checked;
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.transitionsTab.handoverRequired)}
                    checked={edge.handover_required}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.edges[index]!.handover_required = checked;
                      })
                    }
                  />
                </div>

                <div className="grid gap-3 sm:grid-cols-2">
                  <FieldBlock label={t(($) => $.transitionsTab.receiverScope)}>
                    <Select
                      items={receiverItems}
                      value={edge.receiver_scope}
                      onValueChange={(value) =>
                        onDraftChange((next) => {
                          next.edges[index]!.receiver_scope = String(
                            value ?? "none",
                          ) as typeof edge.receiver_scope;
                        })
                      }
                      disabled={readOnly}
                    >
                      <SelectTrigger
                        className="w-full"
                        aria-label={t(($) => $.transitionsTab.receiverScope)}
                        aria-invalid={
                          issuesAtPath(issues, `edges.${index}.receiver_scope`).length > 0 ||
                          undefined
                        }
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {receiverItems.map((item) => (
                          <SelectItem key={item.value} value={item.value}>
                            {item.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </FieldBlock>
                  <FieldBlock
                    label={t(($) => $.transitionsTab.receiverRoles)}
                    hint={t(($) => $.transitionsTab.receiverRolesHint)}
                  >
                    <Input
                      value={edge.receiver_roles.join(", ")}
                      placeholder={t(($) => $.transitionsTab.receiverRolesPlaceholder)}
                      aria-label={t(($) => $.transitionsTab.receiverRoles)}
                      aria-invalid={
                        issuesAtPath(issues, `edges.${index}.receiver_roles`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.edges[index]!.receiver_roles = splitList(event.target.value);
                        })
                      }
                    />
                  </FieldBlock>
                </div>

                <FieldChecklist
                  label={t(($) => $.transitionsTab.requiredFields)}
                  options={fieldOptions}
                  selected={edge.required_fields}
                  readOnly={readOnly}
                  onChange={(next) =>
                    onDraftChange((draftUpdate) => {
                      draftUpdate.edges[index]!.required_fields = next;
                    })
                  }
                />
                <FieldChecklist
                  label={t(($) => $.transitionsTab.editableFields)}
                  options={fieldOptions}
                  selected={edge.editable_fields}
                  readOnly={readOnly}
                  onChange={(next) =>
                    onDraftChange((draftUpdate) => {
                      draftUpdate.edges[index]!.editable_fields = next;
                    })
                  }
                />
                <FieldChecklist
                  label={t(($) => $.transitionsTab.visibleFields)}
                  options={fieldOptions}
                  selected={edge.visible_fields}
                  readOnly={readOnly}
                  onChange={(next) =>
                    onDraftChange((draftUpdate) => {
                      draftUpdate.edges[index]!.visible_fields = next;
                    })
                  }
                />

                <div className="flex flex-col gap-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-col">
                      <span className="text-caption font-medium">
                        {t(($) => $.transitionsTab.defaultValues)}
                      </span>
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.transitionsTab.defaultValuesHint)}
                      </span>
                    </div>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={readOnly || !availableForDefault}
                      onClick={() => {
                        if (!availableForDefault) return;
                        const key = availableForDefault.key;
                        onDraftChange((next) => {
                          next.edges[index]!.default_values[key] = "";
                        });
                      }}
                    >
                      <Plus className="size-4" />
                      {t(($) => $.transitionsTab.addDefault)}
                    </Button>
                  </div>
                  {defaultEntries.length > 0 ? (
                    <div className="flex flex-col gap-2">
                      {defaultEntries.map(([fieldKey, value]) => (
                        <div key={fieldKey} className="flex flex-wrap items-center gap-2">
                          <Select
                            items={fieldSelectItems}
                            value={fieldKey}
                            onValueChange={(nextValue) =>
                              onDraftChange((next) => {
                                const newKey = String(nextValue ?? fieldKey);
                                if (newKey === fieldKey) return;
                                const edgeDraft = next.edges[index]!;
                                edgeDraft.default_values[newKey] = edgeDraft.default_values[fieldKey] ?? "";
                                delete edgeDraft.default_values[fieldKey];
                              })
                            }
                            disabled={readOnly}
                          >
                            <SelectTrigger
                              className="w-44"
                              aria-label={t(($) => $.transitionsTab.field)}
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {fieldSelectItems.map((item) => (
                                <SelectItem key={item.value} value={item.value}>
                                  {item.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          <Input
                            className="flex-1"
                            value={value}
                            aria-label={t(($) => $.transitionsTab.value)}
                            disabled={readOnly}
                            onChange={(event) =>
                              onDraftChange((next) => {
                                next.edges[index]!.default_values[fieldKey] = event.target.value;
                              })
                            }
                          />
                          <Button
                            size="icon"
                            variant="ghost"
                            aria-label={t(($) => $.transitionsTab.removeDefault)}
                            disabled={readOnly}
                            onClick={() =>
                              onDraftChange((next) => {
                                delete next.edges[index]!.default_values[fieldKey];
                              })
                            }
                          >
                            <X className="size-4" />
                          </Button>
                        </div>
                      ))}
                    </div>
                  ) : null}
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function FieldsTab({
  draft,
  readOnly,
  issues,
  onDraftChange,
}: {
  draft: CollabTemplateConfig;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const typeItems = FIELD_TYPES.map((type) => ({
    value: type,
    label: text(`fieldsTab.typeOptions.${type}`),
  }));

  return (
    <div className="flex flex-col gap-4 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h3 className="text-label font-medium">{t(($) => $.fieldsTab.title)}</h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.fieldsTab.description, { fields: BUILT_IN_FIELDS.join(", ") })}
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={readOnly}
          onClick={() =>
            onDraftChange((next) => {
              next.fields.push({
                key: "",
                label: "",
                type: "text",
                required: false,
                options: [],
                default_value: "",
              });
            })
          }
        >
          <Plus className="size-4" />
          {t(($) => $.fieldsTab.add)}
        </Button>
      </div>
      {draft.fields.length === 0 ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.fieldsTab.empty)}</p>
      ) : (
        <div className="flex flex-col gap-3">
          {draft.fields.map((field, index) => {
            const hasOptions = field.type === "select" || field.type === "multi_select";
            return (
              <div
                key={index}
                className="grid gap-3 rounded-input border border-border p-3 sm:grid-cols-2"
              >
                <FieldBlock label={t(($) => $.fieldsTab.key)}>
                  <Input
                    value={field.key}
                    aria-label={t(($) => $.fieldsTab.key)}
                    aria-invalid={
                      issuesAtPath(issues, `fields.${index}.key`).length > 0 || undefined
                    }
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        next.fields[index]!.key = event.target.value;
                      })
                    }
                  />
                </FieldBlock>
                <FieldBlock label={t(($) => $.fieldsTab.label)}>
                  <Input
                    value={field.label}
                    aria-label={t(($) => $.fieldsTab.label)}
                    aria-invalid={
                      issuesAtPath(issues, `fields.${index}.label`).length > 0 || undefined
                    }
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        next.fields[index]!.label = event.target.value;
                      })
                    }
                  />
                </FieldBlock>
                <FieldBlock label={t(($) => $.fieldsTab.type)}>
                  <Select
                    items={typeItems}
                    value={field.type}
                    onValueChange={(value) =>
                      onDraftChange((next) => {
                        next.fields[index]!.type = String(
                          value ?? "text",
                        ) as typeof field.type;
                      })
                    }
                    disabled={readOnly}
                  >
                    <SelectTrigger className="w-full" aria-label={t(($) => $.fieldsTab.type)}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {typeItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </FieldBlock>
                <div className="flex items-end pb-1">
                  <SwitchField
                    label={t(($) => $.fieldsTab.required)}
                    checked={field.required}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.fields[index]!.required = checked;
                      })
                    }
                  />
                </div>
                {hasOptions ? (
                  <FieldBlock label={t(($) => $.fieldsTab.options)}>
                    <Textarea
                      value={field.options.join("\n")}
                      placeholder={t(($) => $.fieldsTab.optionsPlaceholder)}
                      aria-label={t(($) => $.fieldsTab.options)}
                      aria-invalid={
                        issuesAtPath(issues, `fields.${index}.options`).length > 0 || undefined
                      }
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.fields[index]!.options = event.target.value.split("\n");
                        })
                      }
                    />
                  </FieldBlock>
                ) : null}
                <FieldBlock label={t(($) => $.fieldsTab.defaultValue)}>
                  <Input
                    value={field.default_value}
                    aria-label={t(($) => $.fieldsTab.defaultValue)}
                    aria-invalid={
                      issuesAtPath(issues, `fields.${index}.default_value`).length > 0 ||
                      undefined
                    }
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        next.fields[index]!.default_value = event.target.value;
                      })
                    }
                  />
                </FieldBlock>
                <div className="sm:col-span-2">
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={readOnly}
                    aria-label={t(($) => $.fieldsTab.remove)}
                    onClick={() =>
                      onDraftChange((next) => {
                        next.fields.splice(index, 1);
                      })
                    }
                  >
                    <Trash2 className="size-4" />
                    {t(($) => $.fieldsTab.remove)}
                  </Button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function GatesTab({
  draft,
  stateOptions,
  readOnly,
  issues,
  onDraftChange,
}: {
  draft: CollabTemplateConfig;
  stateOptions: Array<{ value: string; label: string }>;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const signItems = GATE_SIGN_MODES.map((mode) => ({
    value: mode,
    label: text(`gatesTab.signModeOptions.${mode}`),
  }));

  return (
    <div className="flex flex-col gap-4 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h3 className="text-label font-medium">{t(($) => $.gatesTab.title)}</h3>
          <p className="text-caption text-muted-foreground">{t(($) => $.gatesTab.description)}</p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={readOnly}
          onClick={() =>
            onDraftChange((next) => {
              next.gates.push({
                key: "",
                name: "",
                stage: "",
                enabled: true,
                check_roles: [],
                sign_mode: "all",
                evidence_required: true,
                pass_condition: "",
                return_condition: "",
                handover_required: false,
                allow_exempt: false,
                separation_of_duties: false,
                timeout_hours: null,
              });
            })
          }
        >
          <Plus className="size-4" />
          {t(($) => $.gatesTab.add)}
        </Button>
      </div>
      {draft.gates.length === 0 ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.gatesTab.empty)}</p>
      ) : (
        <div className="flex flex-col gap-4">
          {draft.gates.map((gate, index) => {
            const gateStateItems = (() => {
              const items = [...stateOptions];
              if (gate.stage && !items.some((item) => item.value === gate.stage)) {
                items.push({ value: gate.stage, label: gate.stage });
              }
              return items;
            })();
            return (
              <div
                key={index}
                className="flex flex-col gap-3 rounded-input border border-border p-3"
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="grid flex-1 gap-3 sm:grid-cols-2">
                    <FieldBlock label={t(($) => $.gatesTab.key)}>
                      <Input
                        value={gate.key}
                        aria-label={t(($) => $.gatesTab.key)}
                        aria-invalid={
                          issuesAtPath(issues, `gates.${index}.key`).length > 0 || undefined
                        }
                        disabled={readOnly}
                        onChange={(event) =>
                          onDraftChange((next) => {
                            next.gates[index]!.key = event.target.value;
                          })
                        }
                      />
                    </FieldBlock>
                    <FieldBlock label={t(($) => $.gatesTab.name)}>
                      <Input
                        value={gate.name}
                        aria-label={t(($) => $.gatesTab.name)}
                        aria-invalid={
                          issuesAtPath(issues, `gates.${index}.name`).length > 0 || undefined
                        }
                        disabled={readOnly}
                        onChange={(event) =>
                          onDraftChange((next) => {
                            next.gates[index]!.name = event.target.value;
                          })
                        }
                      />
                    </FieldBlock>
                  </div>
                  <Button
                    size="icon"
                    variant="ghost"
                    aria-label={t(($) => $.gatesTab.remove)}
                    disabled={readOnly}
                    onClick={() =>
                      onDraftChange((next) => {
                        next.gates.splice(index, 1);
                      })
                    }
                  >
                    <Trash2 className="size-4" />
                  </Button>
                </div>
                <div className="grid gap-3 sm:grid-cols-3">
                  <FieldBlock label={t(($) => $.gatesTab.stage)}>
                    <Select
                      items={gateStateItems}
                      value={gate.stage}
                      onValueChange={(value) =>
                        onDraftChange((next) => {
                          next.gates[index]!.stage = String(value ?? "");
                        })
                      }
                      disabled={readOnly}
                    >
                      <SelectTrigger
                        className="w-full"
                        aria-label={t(($) => $.gatesTab.stage)}
                        aria-invalid={
                          issuesAtPath(issues, `gates.${index}.stage`).length > 0 || undefined
                        }
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {gateStateItems.map((item) => (
                          <SelectItem key={item.value} value={item.value}>
                            {item.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </FieldBlock>
                  <FieldBlock label={t(($) => $.gatesTab.signMode)}>
                    <Select
                      items={signItems}
                      value={gate.sign_mode}
                      onValueChange={(value) =>
                        onDraftChange((next) => {
                          next.gates[index]!.sign_mode = String(
                            value ?? "all",
                          ) as typeof gate.sign_mode;
                        })
                      }
                      disabled={readOnly}
                    >
                      <SelectTrigger
                        className="w-full"
                        aria-label={t(($) => $.gatesTab.signMode)}
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {signItems.map((item) => (
                          <SelectItem key={item.value} value={item.value}>
                            {item.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </FieldBlock>
                  <FieldBlock label={t(($) => $.gatesTab.checkRoles)} hint={t(($) => $.gatesTab.checkRolesHint)}>
                    <Input
                      value={gate.check_roles.join(", ")}
                      aria-label={t(($) => $.gatesTab.checkRoles)}
                      aria-invalid={
                        issuesAtPath(issues, `gates.${index}.check_roles`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.gates[index]!.check_roles = splitList(event.target.value);
                        })
                      }
                    />
                  </FieldBlock>
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <FieldBlock label={t(($) => $.gatesTab.passCondition)}>
                    <Input
                      value={gate.pass_condition}
                      aria-label={t(($) => $.gatesTab.passCondition)}
                      aria-invalid={
                        issuesAtPath(issues, `gates.${index}.pass_condition`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.gates[index]!.pass_condition = event.target.value;
                        })
                      }
                    />
                  </FieldBlock>
                  <FieldBlock label={t(($) => $.gatesTab.returnCondition)}>
                    <Input
                      value={gate.return_condition}
                      aria-label={t(($) => $.gatesTab.returnCondition)}
                      aria-invalid={
                        issuesAtPath(issues, `gates.${index}.return_condition`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.gates[index]!.return_condition = event.target.value;
                        })
                      }
                    />
                  </FieldBlock>
                </div>
                <div className="flex flex-wrap gap-x-5 gap-y-2">
                  <SwitchField
                    label={t(($) => $.gatesTab.enabled)}
                    checked={gate.enabled}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.gates[index]!.enabled = checked;
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.gatesTab.evidenceRequired)}
                    checked={gate.evidence_required}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.gates[index]!.evidence_required = checked;
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.gatesTab.handoverRequired)}
                    checked={gate.handover_required}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.gates[index]!.handover_required = checked;
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.gatesTab.allowExempt)}
                    checked={gate.allow_exempt}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.gates[index]!.allow_exempt = checked;
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.gatesTab.separationOfDuties)}
                    checked={gate.separation_of_duties}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.gates[index]!.separation_of_duties = checked;
                      })
                    }
                  />
                </div>
                <FieldBlock label={t(($) => $.gatesTab.timeoutHours)}>
                  <Input
                    type="number"
                    min={1}
                    className="w-48"
                    value={gate.timeout_hours ?? ""}
                    aria-label={t(($) => $.gatesTab.timeoutHours)}
                    aria-invalid={
                      issuesAtPath(issues, `gates.${index}.timeout_hours`).length > 0 ||
                      undefined
                    }
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        const raw = event.target.value;
                        next.gates[index]!.timeout_hours =
                          raw === "" ? null : Number(raw);
                      })
                    }
                  />
                </FieldBlock>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function AcceptancesTab({
  draft,
  stateOptions,
  readOnly,
  issues,
  onDraftChange,
}: {
  draft: CollabTemplateConfig;
  stateOptions: Array<{ value: string; label: string }>;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const kindItems = ACCEPTANCE_KINDS.map((kind) => ({
    value: kind,
    label: text(`acceptancesTab.kindOptions.${kind}`),
  }));

  return (
    <div className="flex flex-col gap-4 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h3 className="text-label font-medium">{t(($) => $.acceptancesTab.title)}</h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.acceptancesTab.description)}
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={readOnly}
          onClick={() =>
            onDraftChange((next) => {
              next.acceptances.push({
                key: "",
                name: "",
                kind: "stage_acceptance",
                enabled: true,
                roles: [],
                assignees: [],
                criteria: "",
                evidence_required: true,
                comment_required: true,
                return_path: "",
              });
            })
          }
        >
          <Plus className="size-4" />
          {t(($) => $.acceptancesTab.add)}
        </Button>
      </div>
      {draft.acceptances.length === 0 ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.acceptancesTab.empty)}
        </p>
      ) : (
        <div className="flex flex-col gap-4">
          {draft.acceptances.map((acceptance, index) => {
            const acceptanceStateItems = (() => {
              const items = [...stateOptions];
              if (
                acceptance.return_path &&
                !items.some((item) => item.value === acceptance.return_path)
              ) {
                items.push({ value: acceptance.return_path, label: acceptance.return_path });
              }
              return items;
            })();
            return (
              <div
                key={index}
                className="flex flex-col gap-3 rounded-input border border-border p-3"
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="grid flex-1 gap-3 sm:grid-cols-3">
                    <FieldBlock label={t(($) => $.acceptancesTab.key)}>
                      <Input
                        value={acceptance.key}
                        aria-label={t(($) => $.acceptancesTab.key)}
                        aria-invalid={
                          issuesAtPath(issues, `acceptances.${index}.key`).length > 0 ||
                          undefined
                        }
                        disabled={readOnly}
                        onChange={(event) =>
                          onDraftChange((next) => {
                            next.acceptances[index]!.key = event.target.value;
                          })
                        }
                      />
                    </FieldBlock>
                    <FieldBlock label={t(($) => $.acceptancesTab.name)}>
                      <Input
                        value={acceptance.name}
                        aria-label={t(($) => $.acceptancesTab.name)}
                        aria-invalid={
                          issuesAtPath(issues, `acceptances.${index}.name`).length > 0 ||
                          undefined
                        }
                        disabled={readOnly}
                        onChange={(event) =>
                          onDraftChange((next) => {
                            next.acceptances[index]!.name = event.target.value;
                          })
                        }
                      />
                    </FieldBlock>
                    <FieldBlock label={t(($) => $.acceptancesTab.kind)}>
                      <Select
                        items={kindItems}
                        value={acceptance.kind}
                        onValueChange={(value) =>
                          onDraftChange((next) => {
                            next.acceptances[index]!.kind = String(
                              value ?? "stage_acceptance",
                            ) as typeof acceptance.kind;
                          })
                        }
                        disabled={readOnly}
                      >
                        <SelectTrigger
                          className="w-full"
                          aria-label={t(($) => $.acceptancesTab.kind)}
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {kindItems.map((item) => (
                            <SelectItem key={item.value} value={item.value}>
                              {item.label}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </FieldBlock>
                  </div>
                  <Button
                    size="icon"
                    variant="ghost"
                    aria-label={t(($) => $.acceptancesTab.remove)}
                    disabled={readOnly}
                    onClick={() =>
                      onDraftChange((next) => {
                        next.acceptances.splice(index, 1);
                      })
                    }
                  >
                    <Trash2 className="size-4" />
                  </Button>
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <FieldBlock
                    label={t(($) => $.acceptancesTab.roles)}
                    hint={t(($) => $.acceptancesTab.rolesHint)}
                  >
                    <Input
                      value={acceptance.roles.join(", ")}
                      aria-label={t(($) => $.acceptancesTab.roles)}
                      aria-invalid={
                        issuesAtPath(issues, `acceptances.${index}.roles`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.roles = splitList(event.target.value);
                        })
                      }
                    />
                  </FieldBlock>
                  <FieldBlock
                    label={t(($) => $.acceptancesTab.assignees)}
                    hint={t(($) => $.acceptancesTab.assigneesHint)}
                  >
                    <Input
                      value={acceptance.assignees.join(", ")}
                      aria-label={t(($) => $.acceptancesTab.assignees)}
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.assignees = splitList(event.target.value);
                        })
                      }
                    />
                  </FieldBlock>
                </div>
                <FieldBlock label={t(($) => $.acceptancesTab.criteria)}>
                  <Textarea
                    value={acceptance.criteria}
                    aria-label={t(($) => $.acceptancesTab.criteria)}
                    aria-invalid={
                      issuesAtPath(issues, `acceptances.${index}.criteria`).length > 0 ||
                      undefined
                    }
                    disabled={readOnly}
                    onChange={(event) =>
                      onDraftChange((next) => {
                        next.acceptances[index]!.criteria = event.target.value;
                      })
                    }
                  />
                </FieldBlock>
                <div className="grid gap-3 sm:grid-cols-2">
                  <FieldBlock
                    label={t(($) => $.acceptancesTab.returnPath)}
                    hint={t(($) => $.acceptancesTab.returnPathHint)}
                  >
                    <Select
                      items={acceptanceStateItems}
                      value={acceptance.return_path}
                      onValueChange={(value) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.return_path = String(value ?? "");
                        })
                      }
                      disabled={readOnly}
                    >
                      <SelectTrigger
                        className="w-full"
                        aria-label={t(($) => $.acceptancesTab.returnPath)}
                        aria-invalid={
                          issuesAtPath(issues, `acceptances.${index}.return_path`).length > 0 ||
                          undefined
                        }
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {acceptanceStateItems.map((item) => (
                          <SelectItem key={item.value} value={item.value}>
                            {item.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </FieldBlock>
                  <div className="flex flex-wrap gap-x-5 gap-y-2 pt-6">
                    <SwitchField
                      label={t(($) => $.acceptancesTab.enabled)}
                      checked={acceptance.enabled}
                      disabled={readOnly}
                      onChange={(checked) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.enabled = checked;
                        })
                      }
                    />
                    <SwitchField
                      label={t(($) => $.acceptancesTab.evidenceRequired)}
                      checked={acceptance.evidence_required}
                      disabled={readOnly}
                      onChange={(checked) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.evidence_required = checked;
                        })
                      }
                    />
                    <SwitchField
                      label={t(($) => $.acceptancesTab.commentRequired)}
                      checked={acceptance.comment_required}
                      disabled={readOnly}
                      onChange={(checked) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.comment_required = checked;
                        })
                      }
                    />
                  </div>
                </div>
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.acceptancesTab.resultOptions)}
                </p>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
