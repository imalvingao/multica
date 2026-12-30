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
  GATE_COUNTERSIGN_MODES,
  GATE_RETURN_TARGETS,
  RECEIVER_KINDS,
  issuesAtPath,
  issuesForTab,
  type CollabScope,
  type CollabTabKey,
  type CollabTemplateConfig,
  type CollabValidationIssue,
  type FieldType,
  type TemplateField,
} from "@multica/core/collab";
import type { PickerScope } from "@multica/core/collab/pickers";
import { useT } from "../i18n";
import { useCollabText, type CollabEditorModel } from "./helpers";
import {
  EntityPicker,
  OpenCombobox,
  multiValue,
  pickedId,
  pickedIds,
  pickerScopeFromCollab,
  singleValue,
} from "./pickers";

type UpdateDraft = (mutate: (draft: CollabTemplateConfig) => void) => void;

interface TemplateEditorProps {
  editor: CollabEditorModel;
  scope: CollabScope;
  readOnly: boolean;
  canUpdate: boolean;
  canActivate: boolean;
  canArchive: boolean;
  permissionBlocked: boolean;
  issues: CollabValidationIssue[];
  pending: boolean;
  canSubmit: boolean;
  onDraftChange: UpdateDraft;
  onSave: () => void;
  onActivate: () => void;
  onArchive: () => void;
  onOverride: () => void;
  onNewVersion?: () => void;
  typeSuggestions?: string[];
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
      {id ? (
        <Label htmlFor={id}>{label}</Label>
      ) : (
        <span className="flex items-center gap-2 text-body leading-none font-medium select-none">
          {label}
        </span>
      )}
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
  return issues.map((issue) => text(`validation.${issue.code}`, issue.params ?? {}));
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

function templateRoleSuggestions(draft: CollabTemplateConfig): string[] {
  const set = new Set<string>();
  for (const edge of draft.edges) {
    for (const role of edge.receiver_scope?.roles ?? []) {
      if (role.trim()) set.add(role.trim());
    }
  }
  for (const gate of draft.gates) {
    for (const role of gate.roles ?? []) if (role.trim()) set.add(role.trim());
  }
  for (const acceptance of draft.acceptances) {
    for (const role of acceptance.roles ?? []) if (role.trim()) set.add(role.trim());
  }
  return [...set];
}

function FieldChecklist({
  label,
  hint,
  options,
  selected,
  readOnly,
  onChange,
}: {
  label: string;
  hint?: string;
  options: Array<{ key: string; label: string }>;
  selected: string[];
  readOnly: boolean;
  onChange: (next: string[]) => void;
}) {
  const { t } = useT("collab");
  const [query, setQuery] = React.useState("");
  const q = query.trim().toLowerCase();
  const filtered = q
    ? options.filter(
        (option) =>
          option.key.toLowerCase().includes(q) || option.label.toLowerCase().includes(q),
      )
    : options;
  return (
    <div className="flex flex-col gap-1.5" role="group" aria-label={label}>
      <span className="text-caption font-medium">{label}</span>
      {hint ? <span className="text-caption text-muted-foreground">{hint}</span> : null}
      <Input
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        placeholder={t(($) => $.pickers.searchLabel)}
        aria-label={`${label} ${t(($) => $.pickers.searchLabel)}`}
        className="h-8 max-w-xs"
      />
      <div className="flex flex-wrap gap-x-4 gap-y-2">
        {filtered.map((option) => (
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
        ))}
      </div>
    </div>
  );
}

function defaultForType(field: Pick<TemplateField, "type" | "options">): unknown {
  switch (field.type) {
    case "number":
      return 0;
    case "boolean":
      return false;
    case "select":
      return field.options[0] ?? "";
    case "multiselect":
      return [];
    default:
      return "";
  }
}

function hasFieldDefault(field: TemplateField): boolean {
  return field.default !== undefined && field.default !== null;
}

function TypedValueEditor({
  fieldType,
  options,
  value,
  readOnly,
  label,
  onChange,
  pickerScope,
  workspaceId,
}: {
  fieldType: FieldType;
  options: string[];
  value: unknown;
  readOnly: boolean;
  label: string;
  onChange: (value: unknown) => void;
  pickerScope?: PickerScope | null;
  workspaceId?: string | null;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const selectItems = [
    { value: "", label: t(($) => $.common.selectPlaceholder) },
    ...options.map((option) => ({ value: option, label: option })),
  ];

  if (fieldType === "boolean") {
    return (
      <SwitchField
        label={label}
        checked={value === true}
        disabled={readOnly}
        onChange={onChange}
      />
    );
  }
  if (fieldType === "select") {
    const current = typeof value === "string" ? value : "";
    const items = current && !options.includes(current)
      ? [...selectItems, { value: current, label: current }]
      : selectItems;
    return (
      <Select
        items={items}
        value={current}
        onValueChange={(next) => onChange(String(next ?? ""))}
        disabled={readOnly}
      >
        <SelectTrigger className="w-full" aria-label={label}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {items.map((item) => (
            <SelectItem key={item.value || "__empty"} value={item.value}>
              {item.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    );
  }
  if (fieldType === "multiselect") {
    const selected = Array.isArray(value)
      ? value.filter((item): item is string => typeof item === "string")
      : [];
    return (
      <div className="flex flex-wrap gap-x-4 gap-y-2" role="group" aria-label={label}>
        {options.map((option) => (
          <label key={option} className="flex items-center gap-2 text-caption">
            <Checkbox
              checked={selected.includes(option)}
              disabled={readOnly}
              onCheckedChange={(checked) =>
                onChange(toggleValue(selected, option, checked === true))
              }
            />
            <span>{option}</span>
          </label>
        ))}
      </div>
    );
  }
  if (fieldType === "number") {
    const display =
      typeof value === "number" && Number.isFinite(value)
        ? String(value)
        : typeof value === "string"
          ? value
          : "";
    return (
      <Input
        type="number"
        aria-label={label}
        value={display}
        disabled={readOnly}
        onChange={(event) => {
          const raw = event.target.value;
          onChange(raw === "" ? "" : Number(raw));
        }}
      />
    );
  }
  if (fieldType === "textarea") {
    return (
      <Textarea
        aria-label={label}
        value={typeof value === "string" ? value : ""}
        disabled={readOnly}
        onChange={(event) => onChange(event.target.value)}
      />
    );
  }
  if (fieldType === "user") {
    return (
      <EntityPicker
        kind="user"
        scope={pickerScope}
        workspaceId={workspaceId}
        value={singleValue("user", typeof value === "string" ? value : "")}
        onChange={(next) => onChange(pickedId(next))}
        disabled={readOnly}
        placeholder={text("fieldsTab.userPlaceholder")}
        aria-label={label}
      />
    );
  }
  return (
    <Input
      aria-label={label}
      value={typeof value === "string" ? value : ""}
      placeholder={
        fieldType === "date"
          ? t(($) => $.fieldsTab.datePlaceholder)
          : undefined
      }
      disabled={readOnly}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

export function TemplateEditor({
  editor,
  scope,
  readOnly,
  canUpdate,
  canActivate,
  canArchive,
  permissionBlocked,
  issues,
  pending,
  canSubmit,
  onDraftChange,
  onSave,
  onActivate,
  onArchive,
  onOverride,
  onNewVersion,
  typeSuggestions,
}: TemplateEditorProps) {
  const { t } = useT("collab");
  const text = useCollabText();
  const [activeTab, setActiveTab] = React.useState<CollabTabKey>("basics");

  const draft = editor.draft;
  const scopeLabel = text(`scopeLabel.${scope.kind}`);
  const sourceLabel = editor.inheritedSource
    ? text(`scopeLabel.${editor.inheritedSource}`)
    : scopeLabel;
  const recordState = editor.record?.state ?? null;
  const isInherited = editor.mode === "inherited";
  const isOwnRecord = editor.mode === "own";
  const isDraftRecord = isOwnRecord && recordState === "draft";
  const isActiveRecord = isOwnRecord && recordState === "active";
  const isArchivedRecord = isOwnRecord && recordState === "archived";
  const locked = readOnly || permissionBlocked || !canUpdate;
  const pickerScope = pickerScopeFromCollab(scope);
  const workspaceId = scope.workspace_id ?? null;

  const title =
    editor.mode === "new"
      ? t(($) => $.editor.newTitle)
      : editor.mode === "version"
        ? t(($) => $.editor.versionTitle, {
            type: draft.name || draft.type || t(($) => $.list.noCode),
          })
        : editor.mode === "override"
          ? t(($) => $.editor.overrideTitle, { source: sourceLabel })
          : isInherited
            ? t(($) => $.editor.inheritedTitle, {
                type: draft.name || draft.type || t(($) => $.list.noCode),
              })
            : isActiveRecord
              ? t(($) => $.editor.activeTitle, {
                  type: draft.name || draft.type || t(($) => $.list.noCode),
                })
              : isArchivedRecord
                ? t(($) => $.editor.archivedTitle, {
                    type: draft.name || draft.type || t(($) => $.list.noCode),
                  })
                : t(($) => $.editor.editTitle, {
                    type: draft.name || draft.type || t(($) => $.list.noCode),
                  });

  const dirty = JSON.stringify(draft) !== editor.baseline;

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
    () => [{ value: "", label: t(($) => $.common.selectPlaceholder) }, ...stateOptions],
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

  const description = isInherited
    ? t(($) => $.editor.readOnlyHint)
    : isActiveRecord
      ? t(($) => $.editor.activeReadOnlyHint)
      : isArchivedRecord
        ? t(($) => $.editor.archivedReadOnlyHint)
        : editor.mode === "override"
          ? t(($) => $.editor.draftOverridesInherited, {
              source: sourceLabel,
              scope: scopeLabel,
            })
          : editor.mode === "version"
            ? t(($) => $.editor.versionHint, { type: draft.type })
            : editor.mode === "new"
              ? t(($) => $.editor.createNewHint)
              : t(($) => $.editor.draftHint);

  const showActivate =
    isDraftRecord &&
    !permissionBlocked &&
    editor.allowedActions.includes("activate");
  const showArchive =
    canArchive &&
    (isDraftRecord || isActiveRecord) &&
    !permissionBlocked &&
    editor.allowedActions.includes("archive");
  const canNewVersion =
    (isActiveRecord || isArchivedRecord) && !permissionBlocked && !!onNewVersion;

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex flex-col gap-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <CardTitle>{title}</CardTitle>
              <Badge variant="neutral">{scopeLabel}</Badge>
              {editor.version !== null ? (
                <Badge variant="neutral">
                  {t(($) => $.editor.versionBadge, { version: editor.version })}
                </Badge>
              ) : null}
              {recordState ? (
                <Badge
                  variant={
                    recordState === "active"
                      ? "success"
                      : recordState === "archived"
                        ? "neutral"
                        : "warning"
                  }
                >
                  {text(`states.${recordState}`)}
                </Badge>
              ) : null}
              {isInherited ? (
                <Badge variant="info">
                  {t(($) => $.inheritance.sourceBadgeInherited, { source: sourceLabel })}
                </Badge>
              ) : editor.mode === "override" ? (
                <Badge variant="warning">{t(($) => $.inheritance.ownOverride)}</Badge>
              ) : editor.mode === "new" || editor.mode === "version" ? (
                <Badge variant="warning">{text("states.draft")}</Badge>
              ) : isOwnRecord ? (
                <Badge variant="success">{t(($) => $.inheritance.sourceBadgeOwn)}</Badge>
              ) : null}
              {isInherited || isActiveRecord || isArchivedRecord ? (
                <Badge variant="neutral">{t(($) => $.editor.readOnly)}</Badge>
              ) : null}
            </div>
            <CardDescription>{description}</CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {isInherited && !permissionBlocked ? (
              <Button size="sm" onClick={onOverride} disabled={pending}>
                {t(($) => $.editor.startOverride)}
              </Button>
            ) : null}
            {canNewVersion ? (
              <Button size="sm" variant="outline" onClick={onNewVersion} disabled={pending}>
                <Plus className="size-4" />
                {t(($) => $.editor.newVersion)}
              </Button>
            ) : null}
            {showArchive ? (
              <Button
                size="sm"
                variant="outline"
                onClick={onArchive}
                disabled={pending}
              >
                <Trash2 className="size-4" />
                {isActiveRecord
                  ? t(($) => $.editor.deactivate)
                  : t(($) => $.editor.archive)}
              </Button>
            ) : null}
            {showActivate ? (
              <Button
                size="sm"
                variant="secondary"
                onClick={onActivate}
                disabled={pending || !canActivate || dirty || issues.length > 0}
              >
                {pending
                  ? t(($) => $.editor.activating)
                  : t(($) => $.editor.activate)}
              </Button>
            ) : null}
            {canUpdate ? (
              <Button size="sm" onClick={onSave} disabled={!canSubmit || pending}>
                <Save className="size-4" />
                {pending ? t(($) => $.editor.saving) : t(($) => $.editor.save)}
              </Button>
            ) : null}
          </div>
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {isInherited ? (
          <Alert>
            <AlertDescription>
              {t(($) => $.inheritance.inheritedHint, { source: sourceLabel })}
            </AlertDescription>
          </Alert>
        ) : null}
        {isDraftRecord && !permissionBlocked && !canUpdate ? (
          <Alert>
            <AlertDescription>{t(($) => $.editor.noUpdatePermission)}</AlertDescription>
          </Alert>
        ) : null}
        {isDraftRecord && dirty && showActivate ? (
          <Alert>
            <AlertDescription>{t(($) => $.editor.activateNeedsSave)}</AlertDescription>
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
              typeSuggestions={typeSuggestions}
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
              pickerScope={pickerScope}
              workspaceId={workspaceId}
            />
          </TabsContent>
          <TabsContent value="fields">
            <FieldsTab
              draft={draft}
              readOnly={locked}
              issues={issues}
              onDraftChange={onDraftChange}
              pickerScope={pickerScope}
              workspaceId={workspaceId}
            />
          </TabsContent>
          <TabsContent value="gates">
            <GatesTab
              draft={draft}
              readOnly={locked}
              issues={issues}
              onDraftChange={onDraftChange}
            />
          </TabsContent>
          <TabsContent value="acceptances">
            <AcceptancesTab
              draft={draft}
              readOnly={locked}
              issues={issues}
              onDraftChange={onDraftChange}
              pickerScope={pickerScope}
              workspaceId={workspaceId}
            />
          </TabsContent>
        </Tabs>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
          <span className="text-caption text-muted-foreground">
            {dirty ? t(($) => $.editor.dirty) : t(($) => $.editor.unchanged)}
          </span>
          <span className="text-caption text-muted-foreground">
            {isInherited && editor.record
              ? t(($) => $.inheritance.effectiveInherited, {
                  source: sourceLabel,
                  rev: editor.record.rev,
                })
              : isActiveRecord && editor.version !== null
                ? t(($) => $.inheritance.effectiveOwnVersion, {
                    version: editor.version,
                    rev: editor.rev ?? 0,
                  })
                : isArchivedRecord
                  ? t(($) => $.inheritance.effectiveArchived)
                  : isDraftRecord
                    ? t(($) => $.inheritance.effectiveDraft)
                    : editor.mode === "new" || editor.mode === "override" || editor.mode === "version"
                      ? t(($) => $.inheritance.effectiveNone)
                      : t(($) => $.inheritance.effectiveDraft)}
          </span>
        </div>
      </CardContent>
    </Card>
  );
}

function BasicsTab({
  editor,
  scopeLabel,
  readOnly,
  issues,
  onDraftChange,
  typeSuggestions,
}: {
  editor: CollabEditorModel;
  scopeLabel: string;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
  typeSuggestions?: string[];
}) {
  const { t } = useT("collab");
  const draft = editor.draft;
  const codeInvalid = issuesAtPath(issues, "type").length > 0;
  const nameInvalid = issuesAtPath(issues, "name").length > 0;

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
          <OpenCombobox
            id="collab-type-code"
            value={draft.type}
            options={[
              ...new Set([
                ...(typeSuggestions ?? []),
                ...(draft.type.trim() ? [draft.type.trim()] : []),
              ]),
            ]}
            placeholder={t(($) => $.basics.codePlaceholder)}
            aria-invalid={codeInvalid || undefined}
            disabled={readOnly || editor.mode === "own"}
            clearable={false}
            onChange={(next) =>
              onDraftChange((draftUpdate) => {
                draftUpdate.type = Array.isArray(next) ? next[0] ?? "" : next;
              })
            }
          />
        </FieldBlock>
        <FieldBlock id="collab-type-name" label={t(($) => $.basics.name)}>
          <Input
            id="collab-type-name"
            value={draft.name}
            aria-invalid={nameInvalid || undefined}
            disabled={readOnly}
            onChange={(event) =>
              onDraftChange((next) => {
                next.name = event.target.value;
              })
            }
          />
        </FieldBlock>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
        <span>{t(($) => $.basics.scope)}:</span>
        <span className="font-medium text-foreground">{scopeLabel}</span>
      </div>
      <p className="text-caption text-muted-foreground">{t(($) => $.basics.nameHint)}</p>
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
  const fieldOptions = fieldOptionList(draft);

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
                initial: false,
                terminal: false,
                baseline_confirmed: false,
                editable_fields: [],
                visible_fields: [],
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
            const stateLabel = state.name || state.code || String(index + 1);
            return (
              <div
                key={index}
                className="flex flex-col gap-3 rounded-input border border-border p-3"
              >
                <div className="grid items-end gap-3 sm:grid-cols-[1fr_1fr_auto]">
                  <FieldBlock label={t(($) => $.statesTab.code)}>
                    <Input
                      value={state.code}
                      aria-label={`${t(($) => $.statesTab.code)} ${stateLabel}`}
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
                      aria-label={`${t(($) => $.statesTab.name)} ${stateLabel}`}
                      aria-invalid={issuesAtPath(issues, namePath).length > 0 || undefined}
                      disabled={readOnly}
                      onChange={(event) =>
                        onDraftChange((next) => {
                          next.states[index]!.name = event.target.value;
                        })
                      }
                    />
                  </FieldBlock>
                  <Button
                    size="icon"
                    variant="ghost"
                    aria-label={`${t(($) => $.statesTab.remove)} ${stateLabel}`}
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
                <div className="flex flex-wrap gap-x-6 gap-y-2">
                  <SwitchField
                    label={t(($) => $.statesTab.initial)}
                    checked={state.initial}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.states.forEach((item, itemIndex) => {
                          item.initial = checked && itemIndex === index;
                        });
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.statesTab.baselineConfirmed)}
                    checked={state.baseline_confirmed}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.states.forEach((item, itemIndex) => {
                          item.baseline_confirmed = checked && itemIndex === index;
                        });
                      })
                    }
                  />
                  <SwitchField
                    label={t(($) => $.statesTab.terminal)}
                    checked={state.terminal}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        next.states[index]!.terminal = checked;
                      })
                    }
                  />
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <FieldChecklist
                    label={t(($) => $.statesTab.editableFields)}
                    hint={t(($) => $.statesTab.editableFieldsHint)}
                    options={fieldOptions}
                    selected={state.editable_fields}
                    readOnly={readOnly}
                    onChange={(next) =>
                      onDraftChange((draftUpdate) => {
                        draftUpdate.states[index]!.editable_fields = next;
                      })
                    }
                  />
                  <FieldChecklist
                    label={t(($) => $.statesTab.visibleFields)}
                    hint={t(($) => $.statesTab.visibleFieldsHint)}
                    options={fieldOptions}
                    selected={state.visible_fields}
                    readOnly={readOnly}
                    onChange={(next) =>
                      onDraftChange((draftUpdate) => {
                        draftUpdate.states[index]!.visible_fields = next;
                      })
                    }
                  />
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function TransitionsTab({
  draft,
  stateOptions,
  readOnly,
  issues,
  onDraftChange,
  pickerScope,
  workspaceId,
}: {
  draft: CollabTemplateConfig;
  stateOptions: Array<{ value: string; label: string }>;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
  pickerScope: PickerScope | null;
  workspaceId: string | null;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const fieldOptions = fieldOptionList(draft);
  const fieldSelectItems = fieldOptions.map((field) => ({
    value: field.key,
    label: field.label,
  }));
  const roleSuggestions = templateRoleSuggestions(draft);
  const receiverKindItems = RECEIVER_KINDS.map((kind) => ({
    value: kind,
    label: text(`transitionsTab.receiverKindOptions.${kind}`),
  }));

  function fieldInfo(key: string): { type: FieldType; options: string[] } {
    for (const field of draft.fields) {
      if (field.key.trim() === key) return { type: field.type, options: field.options };
    }
    const builtinTypes: Record<string, FieldType> = {
      title: "text",
      goal: "textarea",
      scope: "textarea",
      acceptance_criteria: "textarea",
      constraints: "textarea",
      priority: "text",
      owner: "user",
      expected_at: "date",
    };
    return { type: builtinTypes[key] ?? "text", options: [] };
  }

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
                label: "",
                required_fields: [],
                defaults: {},
                editable_fields: [],
                comment_required: false,
                handover_required: false,
                receiver_scope: undefined,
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
            const defaultEntries = Object.entries(edge.defaults ?? {});
            const availableForDefault = fieldOptions.find(
              (field) => !(field.key in (edge.defaults ?? {})),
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
            const scopeValues = edge.receiver_scope ?? { kinds: [], roles: [], user_ids: [] };
            return (
              <div
                key={index}
                className="flex flex-col gap-4 rounded-input border border-border p-3"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="grid flex-1 gap-3 sm:grid-cols-3">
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
                            <SelectItem key={`from-${item.value}`} value={item.value}>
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
                    <FieldBlock label={t(($) => $.transitionsTab.label)}>
                      <Input
                        value={edge.label}
                        aria-label={t(($) => $.transitionsTab.label)}
                        aria-invalid={
                          issuesAtPath(issues, `edges.${index}.label`).length > 0 || undefined
                        }
                        disabled={readOnly}
                        onChange={(event) =>
                          onDraftChange((next) => {
                            next.edges[index]!.label = event.target.value;
                          })
                        }
                      />
                    </FieldBlock>
                  </div>
                  <Button
                    size="icon"
                    variant="ghost"
                    aria-label={`${t(($) => $.transitionsTab.remove)} ${edge.from || index + 1} → ${edge.to || index + 1}`}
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
                        const target = next.edges[index]!;
                        target.handover_required = checked;
                        target.receiver_scope = checked
                          ? target.receiver_scope ?? { kinds: [], roles: [], user_ids: [] }
                          : undefined;
                      })
                    }
                  />
                </div>

                {edge.handover_required ? (
                  <div className="flex flex-col gap-3 rounded-input border border-border p-3">
                    <div className="grid gap-3 sm:grid-cols-2">
                      <div className="flex flex-col gap-1.5" role="group" aria-label={t(($) => $.transitionsTab.receiverKinds)}>
                        <span className="text-caption font-medium">
                          {t(($) => $.transitionsTab.receiverKinds)}
                        </span>
                        <div className="flex flex-wrap gap-x-4 gap-y-2">
                          {receiverKindItems.map((item) => (
                            <label key={item.value} className="flex items-center gap-2 text-caption">
                              <Checkbox
                                checked={scopeValues.kinds.includes(item.value)}
                                disabled={readOnly}
                                onCheckedChange={(checked) =>
                                  onDraftChange((next) => {
                                    const target = next.edges[index]!;
                                    const scope = target.receiver_scope ?? {
                                      kinds: [],
                                      roles: [],
                                      user_ids: [],
                                    };
                                    scope.kinds = toggleValue(
                                      scope.kinds,
                                      item.value,
                                      checked === true,
                                    );
                                    target.receiver_scope = scope;
                                  })
                                }
                              />
                              <span>{item.label}</span>
                            </label>
                          ))}
                        </div>
                      </div>
                      <FieldBlock
                        label={t(($) => $.transitionsTab.receiverRoles)}
                        hint={t(($) => $.transitionsTab.receiverRolesHint)}
                      >
                        <OpenCombobox
                          multiple
                          value={scopeValues.roles}
                          options={[
                            ...new Set([
                              ...roleSuggestions,
                              ...scopeValues.roles,
                            ]),
                          ]}
                          placeholder={t(($) => $.transitionsTab.receiverRolesPlaceholder)}
                          aria-label={t(($) => $.transitionsTab.receiverRoles)}
                          aria-invalid={
                            issuesAtPath(issues, `edges.${index}.receiver_scope`).length > 0 ||
                            undefined
                          }
                          disabled={readOnly}
                          onChange={(next) =>
                            onDraftChange((draftUpdate) => {
                              const target = draftUpdate.edges[index]!;
                              const scope = target.receiver_scope ?? {
                                kinds: [],
                                roles: [],
                                user_ids: [],
                              };
                              scope.roles = (Array.isArray(next) ? next : next ? [next] : [])
                                .map((item) => item.trim())
                                .filter(Boolean);
                              target.receiver_scope = scope;
                            })
                          }
                        />
                      </FieldBlock>
                    </div>
                    <FieldBlock
                      label={t(($) => $.transitionsTab.receiverUserIds)}
                      hint={t(($) => $.transitionsTab.receiverUserIdsHint)}
                    >
                      <EntityPicker
                        kind="user"
                        multiple
                        scope={pickerScope}
                        workspaceId={workspaceId}
                        value={multiValue("user", scopeValues.user_ids)}
                        placeholder={t(($) => $.transitionsTab.receiverUserIdsPlaceholder)}
                        aria-label={t(($) => $.transitionsTab.receiverUserIds)}
                        aria-invalid={
                          issuesAtPath(issues, `edges.${index}.receiver_scope`).length > 0 ||
                          undefined
                        }
                        disabled={readOnly}
                        onChange={(next) =>
                          onDraftChange((draftUpdate) => {
                            const target = draftUpdate.edges[index]!;
                            const scope = target.receiver_scope ?? {
                              kinds: [],
                              roles: [],
                              user_ids: [],
                            };
                            scope.user_ids = pickedIds(next);
                            target.receiver_scope = scope;
                          })
                        }
                      />
                    </FieldBlock>
                  </div>
                ) : null}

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
                  hint={t(($) => $.transitionsTab.editableFieldsHint)}
                  options={fieldOptions}
                  selected={edge.editable_fields}
                  readOnly={readOnly}
                  onChange={(next) =>
                    onDraftChange((draftUpdate) => {
                      draftUpdate.edges[index]!.editable_fields = next;
                    })
                  }
                />

                <div className="flex flex-col gap-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-col">
                      <span className="text-caption font-medium">
                        {t(($) => $.transitionsTab.defaults)}
                      </span>
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.transitionsTab.defaultsHint)}
                      </span>
                    </div>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={readOnly || !availableForDefault}
                      onClick={() => {
                        if (!availableForDefault) return;
                        const key = availableForDefault.key;
                        const info = fieldInfo(key);
                        onDraftChange((next) => {
                          next.edges[index]!.defaults = {
                            ...(next.edges[index]!.defaults ?? {}),
                            [key]: defaultForType({ type: info.type, options: info.options }),
                          };
                        });
                      }}
                    >
                      <Plus className="size-4" />
                      {t(($) => $.transitionsTab.addDefault)}
                    </Button>
                  </div>
                  {defaultEntries.length > 0 ? (
                    <div className="flex flex-col gap-2">
                      {defaultEntries.map(([fieldKey, value]) => {
                        const info = fieldInfo(fieldKey);
                        return (
                          <div key={fieldKey} className="flex flex-wrap items-center gap-2">
                            <div className="w-44">
                              <OpenCombobox
                                value={fieldKey}
                                options={fieldSelectItems}
                                allowCustom={false}
                                clearable={false}
                                aria-label={t(($) => $.transitionsTab.field)}
                                disabled={readOnly}
                                onChange={(nextValue) => {
                                  const newKey = Array.isArray(nextValue)
                                    ? nextValue[0] ?? fieldKey
                                    : nextValue;
                                  if (newKey === fieldKey) return;
                                  onDraftChange((next) => {
                                    const edgeDraft = next.edges[index]!;
                                    const nextDefaults = { ...(edgeDraft.defaults ?? {}) };
                                    const nextInfo = fieldInfo(newKey);
                                    nextDefaults[newKey] = defaultForType({
                                      type: nextInfo.type,
                                      options: nextInfo.options,
                                    });
                                    delete nextDefaults[fieldKey];
                                    edgeDraft.defaults = nextDefaults;
                                  });
                                }}
                              />
                            </div>
                            <div className="min-w-40 flex-1">
                              <TypedValueEditor
                                fieldType={info.type}
                                options={info.options}
                                value={value}
                                readOnly={readOnly}
                                label={`${t(($) => $.transitionsTab.value)} ${fieldKey}`}
                                pickerScope={pickerScope}
                                workspaceId={workspaceId}
                                onChange={(nextValue) =>
                                  onDraftChange((next) => {
                                    next.edges[index]!.defaults = {
                                      ...(next.edges[index]!.defaults ?? {}),
                                      [fieldKey]: nextValue,
                                    };
                                  })
                                }
                              />
                            </div>
                            <Button
                              size="icon"
                              variant="ghost"
                              aria-label={`${t(($) => $.transitionsTab.removeDefault)} ${fieldKey}`}
                              disabled={readOnly}
                              onClick={() =>
                                onDraftChange((next) => {
                                  const edgeDraft = next.edges[index]!;
                                  const nextDefaults = { ...(edgeDraft.defaults ?? {}) };
                                  delete nextDefaults[fieldKey];
                                  edgeDraft.defaults = nextDefaults;
                                })
                              }
                            >
                              <X className="size-4" />
                            </Button>
                          </div>
                        );
                      })}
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
  pickerScope,
  workspaceId,
}: {
  draft: CollabTemplateConfig;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
  pickerScope: PickerScope | null;
  workspaceId: string | null;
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
            const hasOptions = field.type === "select" || field.type === "multiselect";
            const defaultEnabled = hasFieldDefault(field);
            return (
              <div
                key={index}
                className="flex flex-col gap-3 rounded-input border border-border p-3"
              >
                <div className="grid gap-3 sm:grid-cols-3">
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
                  <FieldBlock
                    label={t(($) => $.fieldsTab.label)}
                    hint={t(($) => $.fieldsTab.labelHint)}
                  >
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
                          const target = next.fields[index]!;
                          const nextType = String(value ?? "text") as FieldType;
                          if (target.type !== nextType) {
                            target.type = nextType;
                            target.options =
                              nextType === "select" || nextType === "multiselect" ? [] : [];
                            delete target.default;
                          }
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
                </div>
                <div className="flex flex-wrap gap-x-6 gap-y-2">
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
                  <SwitchField
                    label={t(($) => $.fieldsTab.defaultEnabled)}
                    checked={defaultEnabled}
                    disabled={readOnly}
                    onChange={(checked) =>
                      onDraftChange((next) => {
                        const target = next.fields[index]!;
                        if (checked) {
                          target.default = defaultForType({
                            type: target.type,
                            options: target.options,
                          });
                        } else {
                          delete target.default;
                        }
                      })
                    }
                  />
                </div>
                {hasOptions ? (
                  <FieldBlock
                    label={t(($) => $.fieldsTab.options)}
                    hint={t(($) => $.fieldsTab.optionsHint)}
                  >
                    <OpenCombobox
                      multiple
                      value={field.options}
                      options={field.options}
                      allowCustom
                      placeholder={t(($) => $.fieldsTab.optionsPlaceholder)}
                      aria-label={t(($) => $.fieldsTab.options)}
                      aria-invalid={
                        issuesAtPath(issues, `fields.${index}.options`).length > 0 || undefined
                      }
                      disabled={readOnly}
                      onChange={(next) =>
                        onDraftChange((draftUpdate) => {
                          draftUpdate.fields[index]!.options = (
                            Array.isArray(next) ? next : next ? [next] : []
                          ).map((item) => item.trim());
                        })
                      }
                    />
                  </FieldBlock>
                ) : null}
                {defaultEnabled ? (
                  <FieldBlock
                    label={t(($) => $.fieldsTab.defaultValue)}
                    hint={t(($) => $.fieldsTab.defaultValueHint, { type: field.type })}
                  >
                    <TypedValueEditor
                      fieldType={field.type}
                      options={field.options}
                      value={field.default}
                      readOnly={readOnly}
                      label={t(($) => $.fieldsTab.defaultValue)}
                      pickerScope={pickerScope}
                      workspaceId={workspaceId}
                      onChange={(value) =>
                        onDraftChange((next) => {
                          next.fields[index]!.default = value;
                        })
                      }
                    />
                  </FieldBlock>
                ) : null}
                <div>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={readOnly}
                    aria-label={`${t(($) => $.fieldsTab.remove)} ${field.key || index + 1}`}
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
  const countersignItems = GATE_COUNTERSIGN_MODES.map((mode) => ({
    value: mode,
    label: text(`gatesTab.countersignModeOptions.${mode}`),
  }));
  const stageSuggestions = draft.gates
    .map((gate) => gate.stage.trim())
    .filter((stage, index, list) => stage.length > 0 && list.indexOf(stage) === index);
  const roleSuggestions = templateRoleSuggestions(draft);
  const returnItems = GATE_RETURN_TARGETS.map((target) => ({
    value: target,
    label: text(`gatesTab.returnToOptions.${target}`),
  }));

  return (
    <div className="flex flex-col gap-4 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h3 className="text-label font-medium">{t(($) => $.gatesTab.title)}</h3>
          <p className="text-caption text-muted-foreground">{t(($) => $.gatesTab.description)}</p>
          <p className="text-caption text-muted-foreground">{t(($) => $.gatesTab.policySummary)}</p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={readOnly}
          onClick={() =>
            onDraftChange((next) => {
              next.gates.push({
                stage: "",
                name: "",
                enabled: true,
                roles: [],
                countersign_mode: "all",
                evidence_required: false,
                allow_exempt: false,
                separation_of_duties: true,
                handover_required: false,
                return_to: "current",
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
          {draft.gates.map((gate, index) => (
            <div
              key={index}
              className="flex flex-col gap-3 rounded-input border border-border p-3"
            >
              <div className="flex items-start justify-between gap-2">
                <div className="grid flex-1 gap-3 sm:grid-cols-2">
                  <FieldBlock label={t(($) => $.gatesTab.stage)} hint={t(($) => $.gatesTab.stageHint)}>
                    <OpenCombobox
                      value={gate.stage}
                      options={[
                        ...new Set([
                          ...stageSuggestions,
                          ...(gate.stage.trim() ? [gate.stage.trim()] : []),
                        ]),
                      ]}
                      allowCustom
                      clearable={false}
                      aria-label={t(($) => $.gatesTab.stage)}
                      aria-invalid={
                        issuesAtPath(issues, `gates.${index}.stage`).length > 0 || undefined
                      }
                      disabled={readOnly}
                      onChange={(next) =>
                        onDraftChange((draftUpdate) => {
                          draftUpdate.gates[index]!.stage = Array.isArray(next)
                            ? next[0] ?? ""
                            : next;
                        })
                      }
                    />
                  </FieldBlock>
                  <FieldBlock label={t(($) => $.gatesTab.name)} hint={t(($) => $.gatesTab.nameHint)}>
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
                  aria-label={`${t(($) => $.gatesTab.remove)} ${gate.stage || index + 1}`}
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
                <FieldBlock
                  label={t(($) => $.gatesTab.roles)}
                  hint={t(($) => $.gatesTab.rolesHint)}
                >
                  <OpenCombobox
                    multiple
                    value={gate.roles}
                    options={[...new Set([...roleSuggestions, ...gate.roles])]}
                    aria-label={t(($) => $.gatesTab.roles)}
                    aria-invalid={
                      issuesAtPath(issues, `gates.${index}.roles`).length > 0 || undefined
                    }
                    disabled={readOnly}
                    onChange={(next) =>
                      onDraftChange((draftUpdate) => {
                        draftUpdate.gates[index]!.roles = (
                          Array.isArray(next) ? next : next ? [next] : []
                        )
                          .map((item) => item.trim())
                          .filter(Boolean);
                      })
                    }
                  />
                </FieldBlock>
                <FieldBlock label={t(($) => $.gatesTab.countersignMode)}>
                  <Select
                    items={countersignItems}
                    value={gate.countersign_mode}
                    onValueChange={(value) =>
                      onDraftChange((next) => {
                        next.gates[index]!.countersign_mode = String(
                          value ?? "all",
                        ) as typeof gate.countersign_mode;
                      })
                    }
                    disabled={readOnly}
                  >
                    <SelectTrigger
                      className="w-full"
                      aria-label={t(($) => $.gatesTab.countersignMode)}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {countersignItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </FieldBlock>
                <FieldBlock label={t(($) => $.gatesTab.returnTo)}>
                  <Select
                    items={returnItems}
                    value={gate.return_to}
                    onValueChange={(value) =>
                      onDraftChange((next) => {
                        next.gates[index]!.return_to = String(
                          value ?? "current",
                        ) as typeof gate.return_to;
                      })
                    }
                    disabled={readOnly}
                  >
                    <SelectTrigger
                      className="w-full"
                      aria-label={t(($) => $.gatesTab.returnTo)}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {returnItems.map((item) => (
                        <SelectItem key={item.value} value={item.value}>
                          {item.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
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
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function AcceptancesTab({
  draft,
  readOnly,
  issues,
  onDraftChange,
  pickerScope,
  workspaceId,
}: {
  draft: CollabTemplateConfig;
  readOnly: boolean;
  issues: CollabValidationIssue[];
  onDraftChange: UpdateDraft;
  pickerScope: PickerScope | null;
  workspaceId: string | null;
}) {
  const { t } = useT("collab");
  const text = useCollabText();
  const kindItems = ACCEPTANCE_KINDS.map((kind) => ({
    value: kind,
    label: text(`acceptancesTab.kindOptions.${kind}`),
  }));
  const roleSuggestions = templateRoleSuggestions(draft);
  const gateStages = draft.gates
    .map((gate) => gate.stage.trim())
    .filter((stage, index, list) => stage.length > 0 && list.indexOf(stage) === index);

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
                roles: [],
                assignees: [],
                criteria: "",
                evidence_required: false,
                return_to: "resubmit",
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
            const returnItems = [
              { value: "resubmit", label: t(($) => $.acceptancesTab.returnToResubmit) },
              ...gateStages.map((stage) => ({ value: stage, label: stage })),
            ];
            if (
              acceptance.return_to &&
              !returnItems.some((item) => item.value === acceptance.return_to)
            ) {
              returnItems.push({ value: acceptance.return_to, label: acceptance.return_to });
            }
            return (
              <div
                key={index}
                className="flex flex-col gap-3 rounded-input border border-border p-3"
              >
                <p className="text-caption text-muted-foreground">
                  {acceptance.kind === "final_acceptance"
                    ? t(($) => $.acceptancesTab.finalHint)
                    : acceptance.kind === "user_final"
                      ? t(($) => $.acceptancesTab.userFinalHint)
                      : t(($) => $.acceptancesTab.stageHint)}
                </p>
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
                    <FieldBlock
                      label={t(($) => $.acceptancesTab.name)}
                      hint={t(($) => $.acceptancesTab.nameHint)}
                    >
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
                    aria-label={`${t(($) => $.acceptancesTab.remove)} ${acceptance.key || index + 1}`}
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
                    <OpenCombobox
                      multiple
                      value={acceptance.roles}
                      options={[...new Set([...roleSuggestions, ...acceptance.roles])]}
                      aria-label={t(($) => $.acceptancesTab.roles)}
                      aria-invalid={
                        issuesAtPath(issues, `acceptances.${index}.roles`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(next) =>
                        onDraftChange((draftUpdate) => {
                          draftUpdate.acceptances[index]!.roles = (
                            Array.isArray(next) ? next : next ? [next] : []
                          )
                            .map((item) => item.trim())
                            .filter(Boolean);
                        })
                      }
                    />
                  </FieldBlock>
                  <FieldBlock
                    label={t(($) => $.acceptancesTab.assignees)}
                    hint={t(($) => $.acceptancesTab.assigneesHint)}
                  >
                    <EntityPicker
                      kind="user"
                      multiple
                      scope={pickerScope}
                      workspaceId={workspaceId}
                      value={multiValue("user", acceptance.assignees)}
                      aria-label={t(($) => $.acceptancesTab.assignees)}
                      aria-invalid={
                        issuesAtPath(issues, `acceptances.${index}.assignees`).length > 0 ||
                        undefined
                      }
                      disabled={readOnly}
                      onChange={(next) =>
                        onDraftChange((draftUpdate) => {
                          draftUpdate.acceptances[index]!.assignees = pickedIds(next);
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
                    label={t(($) => $.acceptancesTab.returnTo)}
                    hint={t(($) => $.acceptancesTab.returnToHint)}
                  >
                    <Select
                      items={returnItems}
                      value={acceptance.return_to}
                      onValueChange={(value) =>
                        onDraftChange((next) => {
                          next.acceptances[index]!.return_to = String(value ?? "resubmit");
                        })
                      }
                      disabled={readOnly}
                    >
                      <SelectTrigger
                        className="w-full"
                        aria-label={t(($) => $.acceptancesTab.returnTo)}
                        aria-invalid={
                          issuesAtPath(issues, `acceptances.${index}.return_to`).length > 0 ||
                          undefined
                        }
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {returnItems.map((item) => (
                          <SelectItem key={item.value} value={item.value}>
                            {item.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </FieldBlock>
                  <div className="flex flex-wrap gap-x-5 gap-y-2 pt-6">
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
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
