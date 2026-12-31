"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, Plus, RefreshCw, Search, Sparkles } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge, type BadgeProps } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { useAuthStore } from "@multica/core/auth";
import {
  cloneTemplateConfig,
  collabKeys,
  collabTemplateApi,
  collabTemplateListOptions,
  collectTemplateTypeCodes,
  createIdempotencyKey,
  isCollabDeniedError,
  isCollabRevConflictError,
  previewActiveArchiveFallback,
  versionsInScope,
  type ActiveArchiveFallback,
  type CollabScope,
  type CollabScopeKind,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
  useActivateCollabTemplate,
  useArchiveActiveCollabTemplate,
  useArchiveCollabTemplate,
  useCreateCollabTemplate,
  useCreateDefaultCollabTemplate,
  useUpdateCollabTemplate,
  validateTemplateConfig,
} from "@multica/core/collab";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { useCurrentTenantId, tenantQueryKey } from "@multica/core/tenant/store";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useT } from "../i18n";
import { TenantConsoleShell } from "../tenant/shell";
import {
  availableScopes,
  defaultScopeKind,
  diffConfigPaths as localDiffConfigPaths,
  editorCanActivate,
  editorCanArchive,
  editorCanUpdate,
  editorFromInherited,
  editorFromOwn,
  editorFromOverride,
  editorFromVersion,
  editorNew,
  identityFor,
  isEditorDirty,
  isEditorRecordEditable,
  scopePermissionsRecord,
  updateEditorDraft,
  useCollabErrorText,
  useCollabText,
  type CollabEditorModel,
} from "./helpers";
import { TemplateEditor } from "./template-editor";
import {
  EntityPicker,
  pickedId,
  pickerScopeFromIds,
  singleValue,
} from "./pickers";
import { pickerSourceFingerprint } from "./pickers/fingerprint";
import type { PickerLoadInput, PickerOption, PickerPage } from "@multica/core/collab/pickers";

export interface CollabTemplatesPageProps {
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
  userId?: string | null;
  permissionVersion?: string | number | null;
  scopePermissions?: Partial<Record<CollabScopeKind, boolean>>;
  /** Optional workspace project switcher shown beside the scope selector. */
  projectOptions?: Array<{ id: string; label: string }>;
  selectedProjectId?: string | null;
  projectListLoading?: boolean;
  onProjectChange?: (projectId: string | null) => void;
  /** Also refetch role/permission sources owned by the host route. */
  onPermissionRefresh?: () => void | Promise<void>;
}

interface ConflictState {
  server: CollabTemplateRecord;
  paths: string[];
}

interface TypeRow {
  typeCode: string;
  name: string;
  effective: CollabTemplateRecord | null;
  inheritedFrom: CollabScopeKind | null;
  shadowed: CollabTemplateRecord["shadowed"];
  ownVersions: CollabTemplateRecord[];
  activeVersions: CollabTemplateRecord[];
  draftVersions: CollabTemplateRecord[];
}

const WORKSPACE_ONLY_PROJECT = "__workspace_only__";

function lifecycleBadgeVariant(state: string): NonNullable<BadgeProps["variant"]> {
  if (state === "active") return "success";
  if (state === "archived") return "neutral";
  return "warning";
}

function buildRows(
  effectiveRecords: CollabTemplateRecord[],
  versionRecords: CollabTemplateRecord[],
  scope: CollabScope,
): TypeRow[] {
  const codes = collectTemplateTypeCodes(effectiveRecords, versionRecords);
  return codes
    .map((typeCode) => {
      const effective = effectiveRecords.find((item) => item.type.trim() === typeCode) ?? null;
      const ownVersions = versionsInScope(versionRecords, scope, typeCode);
      const activeVersions = ownVersions.filter((item) => item.state === "active");
      const draftVersions = ownVersions.filter((item) => item.state === "draft");
      const inheritedFrom =
        effective?.inherited
          ? effective.source_scope?.kind ?? effective.scope.kind
          : null;
      return {
        typeCode,
        name: effective?.name || ownVersions[0]?.name || typeCode,
        effective,
        inheritedFrom,
        shadowed: effective?.shadowed ?? [],
        ownVersions,
        activeVersions,
        draftVersions,
      };
    })
    .filter(
      (row) =>
        row.effective !== null ||
        row.ownVersions.length > 0 ||
        versionRecords.some((item) => item.type.trim() === row.typeCode),
    );
}

export function CollabTemplatesPage({
  tenantId,
  workspaceId,
  projectId,
  userId,
  permissionVersion,
  scopePermissions,
  projectOptions,
  selectedProjectId,
  projectListLoading,
  onProjectChange,
  onPermissionRefresh,
}: CollabTemplatesPageProps) {
  const { t } = useT("collab");
  const text = useCollabText();
  const errorText = useCollabErrorText();
  const queryClient = useQueryClient();
  const authUserId = useAuthStore((s) => s.user?.id ?? null);
  const resolvedUserId = userId ?? authUserId;

  const scopes = React.useMemo(
    () => availableScopes(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const initialKind = defaultScopeKind(workspaceId, projectId);
  const [scopeKind, setScopeKind] = React.useState<CollabScopeKind>(initialKind);
  const scope = React.useMemo(
    () => scopes.find((item) => item.kind === scopeKind) ?? scopes[0]!,
    [scopes, scopeKind],
  );
  const pickerScope = React.useMemo(
    () => pickerScopeFromIds(tenantId, workspaceId, projectId),
    [tenantId, workspaceId, projectId],
  );
  const scopeKeyStr = `${scope.kind}:${scope.tenant_id}:${scope.workspace_id ?? ""}:${scope.project_id ?? ""}`;
  const scopeKeyRef = React.useRef(scopeKeyStr);
  scopeKeyRef.current = scopeKeyStr;

  const [permissionEpoch, setPermissionEpoch] = React.useState(0);
  const [permissionDenied, setPermissionDenied] = React.useState(false);
  const permissions = React.useMemo(
    () => scopePermissionsRecord(scopePermissions, true),
    [scopePermissions],
  );
  const permissionBlocked = !permissions[scope.kind] || permissionDenied;

  const identity = React.useMemo(
    () =>
      identityFor(
        resolvedUserId,
        tenantId,
        workspaceId,
        projectId,
        permissionVersion,
        permissionEpoch,
      ),
    [resolvedUserId, tenantId, workspaceId, projectId, permissionVersion, permissionEpoch],
  );

  const effectiveQuery = useQuery(
    collabTemplateListOptions(identity, scope, { view: "effective" }),
  );
  const versionsQuery = useQuery(
    collabTemplateListOptions(identity, scope, { view: "versions" }),
  );
  const effectiveRecords = React.useMemo(() => effectiveQuery.data ?? [], [effectiveQuery.data]);
  const versionRecords = React.useMemo(() => versionsQuery.data ?? [], [versionsQuery.data]);
  const [listSearch, setListSearch] = React.useState("");
  const rows = React.useMemo(
    () => buildRows(effectiveRecords, versionRecords, scope),
    [effectiveRecords, versionRecords, scope],
  );
  const typeSuggestions = React.useMemo(
    () => [...new Set(rows.map((row) => row.typeCode).filter(Boolean))],
    [rows],
  );
  const filteredRows = React.useMemo(() => {
    const q = listSearch.trim().toLowerCase();
    if (!q) return rows;
    return rows.filter(
      (row) =>
        row.typeCode.toLowerCase().includes(q) ||
        row.name.toLowerCase().includes(q) ||
        row.ownVersions.some(
          (version) =>
            String(version.version).includes(q) ||
            version.state.toLowerCase().includes(q) ||
            (version.name ?? "").toLowerCase().includes(q),
        ),
    );
  }, [rows, listSearch]);

  const [editor, setEditor] = React.useState<CollabEditorModel | null>(null);
  const [selectedType, setSelectedType] = React.useState<string | null>(null);
  const [openingId, setOpeningId] = React.useState<string | null>(null);
  const [pendingSwitch, setPendingSwitch] = React.useState<{ run: () => void } | null>(null);
  const [pendingScope, setPendingScope] = React.useState<CollabScope | null>(null);
  const [pendingProject, setPendingProject] = React.useState<{ projectId: string | null } | null>(
    null,
  );
  const [conflict, setConflict] = React.useState<ConflictState | null>(null);
  const [archiveOpen, setArchiveOpen] = React.useState(false);
  const [saveError, setSaveError] = React.useState<unknown>(null);
  const autoOpenedRef = React.useRef(false);

  const createMutation = useCreateCollabTemplate(identity, scope);
  const defaultTemplateMutation = useCreateDefaultCollabTemplate(identity, scope);
  const updateMutation = useUpdateCollabTemplate(identity, scope);
  const activateMutation = useActivateCollabTemplate(identity, scope);
  const archiveMutation = useArchiveCollabTemplate(identity, scope);
  const archiveActiveMutation = useArchiveActiveCollabTemplate(identity, scope);
  const pending =
    createMutation.isPending ||
    defaultTemplateMutation.isPending ||
    updateMutation.isPending ||
    activateMutation.isPending ||
    archiveMutation.isPending ||
    archiveActiveMutation.isPending;

  const issues = React.useMemo(
    () => (editor ? validateTemplateConfig(editor.draft) : []),
    [editor],
  );
  const dirty = isEditorDirty(editor);
  const readOnly = !isEditorRecordEditable(editor);
  const canUpdate = editorCanUpdate(editor, permissionBlocked);
  const canActivate = editorCanActivate(editor, permissionBlocked);
  const canArchive = editorCanArchive(editor, permissionBlocked);
  const startsNewDraft =
    editor?.mode === "new" || editor?.mode === "override" || editor?.mode === "version";
  const canSubmit =
    !!editor &&
    canUpdate &&
    !pending &&
    issues.length === 0 &&
    (dirty || startsNewDraft);
  const isLoading = effectiveQuery.isLoading || versionsQuery.isLoading;
  const loadError = effectiveQuery.error ?? versionsQuery.error;

  // Scope changes start a fresh editing session; late responses from the old
  // scope land under its own query key and cannot overwrite this draft.
  React.useEffect(() => {
    autoOpenedRef.current = false;
    setEditor(null);
    setSelectedType(null);
    setOpeningId(null);
    setPendingSwitch(null);
    setPendingScope(null);
    setPendingProject(null);
    setConflict(null);
    setPermissionDenied(false);
    setSaveError(null);
    setArchiveOpen(false);
  }, [scopeKeyStr]);

  React.useEffect(() => {
    if (isCollabDeniedError(effectiveQuery.error) || isCollabDeniedError(versionsQuery.error)) {
      setPermissionDenied(true);
    }
  }, [effectiveQuery.error, versionsQuery.error]);

  async function loadOwnRecord(
    record: CollabTemplateRecord,
    options: { keepSelection?: boolean } = {},
  ): Promise<void> {
    const requestScope = scopeKeyStr;
    setOpeningId(record.id);
    setSaveError(null);
    try {
      const latest = await collabTemplateApi.getTemplate(record.id);
      if (scopeKeyRef.current !== requestScope) return;
      setSelectedType(latest.type.trim());
      setEditor(editorFromOwn(latest, scope));
      setConflict(null);
      autoOpenedRef.current = true;
      if (!options.keepSelection) {
        setPendingSwitch(null);
      }
    } catch (err) {
      if (scopeKeyRef.current !== requestScope) return;
      await handleWriteError(err, null);
    } finally {
      if (scopeKeyRef.current === requestScope) {
        setOpeningId((current) => (current === record.id ? null : current));
      }
    }
  }

  React.useEffect(() => {
    if (
      autoOpenedRef.current ||
      editor ||
      isLoading ||
      loadError ||
      rows.length === 0
    ) {
      return;
    }
    const row = rows[0]!;
    autoOpenedRef.current = true;
    const draft = row.draftVersions[0];
    if (draft) {
      void loadOwnRecord(draft);
      return;
    }
    if (row.effective?.inherited) {
      setSelectedType(row.typeCode);
      setEditor(
        editorFromInherited(
          row.effective,
          scope,
          row.inheritedFrom ?? "tenant",
        ),
      );
      return;
    }
    const own = row.ownVersions[0] ?? row.effective;
    if (own) {
      void loadOwnRecord(own);
    }
    // loadOwnRecord depends on scope/identity; scope changes reset the session.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows, editor, isLoading, loadError, scope]);

  function guardUnsaved(action: () => void) {
    if (isEditorDirty(editor)) {
      setPendingSwitch({ run: action });
      return;
    }
    action();
  }

  function openOwnRow(record: CollabTemplateRecord) {
    guardUnsaved(() => {
      void loadOwnRecord(record);
    });
  }

  function openInheritedRow(row: TypeRow) {
    if (!row.effective || !row.effective.inherited) return;
    guardUnsaved(() => {
      setSelectedType(row.typeCode);
      setEditor(
        editorFromInherited(
          row.effective!,
          scope,
          row.inheritedFrom ?? "tenant",
        ),
      );
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function startOverride(row: TypeRow) {
    if (!row.effective || !row.effective.inherited || permissionBlocked) return;
    guardUnsaved(() => {
      setSelectedType(row.typeCode);
      setEditor(
        editorFromOverride(
          row.effective!,
          scope,
          row.inheritedFrom ?? "tenant",
        ),
      );
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function startOverrideFromEditor() {
    if (!editor?.record || permissionBlocked) return;
    const source = editor.inheritedSource ?? editor.record.scope.kind;
    setEditor(editorFromOverride(editor.record, scope, source));
    setConflict(null);
    setSaveError(null);
  }

  function startVersionFromRow(row: TypeRow) {
    if (permissionBlocked) return;
    const source = row.activeVersions[0] ?? row.ownVersions[0];
    if (!source) return;
    guardUnsaved(() => {
      setSelectedType(row.typeCode);
      setEditor(editorFromVersion(source, scope));
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function startVersionFromEditor() {
    if (!editor?.record || permissionBlocked) return;
    setEditor(editorFromVersion(editor.record, scope));
    setConflict(null);
    setSaveError(null);
  }

  function openNew() {
    if (permissionBlocked) return;
    guardUnsaved(() => {
      setSelectedType(null);
      setEditor(editorNew(scope));
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function applyScopeKind(kind: CollabScopeKind) {
    if (kind === scope.kind) return;
    setScopeKind(kind);
  }

  function requestScopeChange(kind: CollabScopeKind) {
    if (kind === scope.kind) return;
    const next = scopes.find((item) => item.kind === kind);
    if (!next) return;
    if (isEditorDirty(editor)) {
      setPendingScope(next);
      return;
    }
    applyScopeKind(kind);
  }

  function requestProjectChange(value: string) {
    if (!onProjectChange) return;
    const nextProjectId = value === WORKSPACE_ONLY_PROJECT ? null : value;
    if (nextProjectId === (selectedProjectId ?? null)) return;
    if (isEditorDirty(editor)) {
      setPendingProject({ projectId: nextProjectId });
      return;
    }
    onProjectChange(nextProjectId);
  }

  function handleDraftChange(mutate: (draft: CollabTemplateConfig) => void) {
    setEditor((current) => updateEditorDraft(current, mutate));
  }

  async function handleWriteError(err: unknown, current: CollabEditorModel | null) {
    if (isCollabDeniedError(err)) {
      setPermissionDenied(true);
      return;
    }
    if (isCollabRevConflictError(err) && current?.id) {
      try {
        const latest = await collabTemplateApi.getTemplate(current.id);
        setConflict({
          server: latest,
          paths: localDiffConfigPaths(current.draft, latest),
        });
        return;
      } catch {
        setSaveError(err);
        return;
      }
    }
    setSaveError(err);
  }

  async function createDefaultTemplate() {
    if (permissionBlocked) return;
    setSaveError(null);
    try {
      const saved = await defaultTemplateMutation.mutateAsync({
        scope,
        idempotencyKey: createIdempotencyKey(),
      });
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setEditor(editorFromOwn(saved, scope));
      setSelectedType(saved.type.trim());
      setConflict(null);
      autoOpenedRef.current = true;
      toast.success(t(($) => $.list.defaultReady));
    } catch (err) {
      await handleWriteError(err, null);
    }
  }

  function handleDefaultTemplate() {
    if (permissionBlocked) return;
    guardUnsaved(() => {
      void createDefaultTemplate();
    });
  }

  async function handleSave() {
    if (!editor || !canSubmit) return;
    setSaveError(null);
    try {
      const config: CollabTemplateConfig = {
        ...cloneTemplateConfig(editor.draft),
        scope: { ...scope },
      };
      let saved: CollabTemplateRecord;
      if (editor.mode === "own" && editor.id && editor.rev !== null) {
        saved = await updateMutation.mutateAsync({
          id: editor.id,
          config,
          rev: editor.rev,
          idempotencyKey: createIdempotencyKey(),
        });
      } else {
        saved = await createMutation.mutateAsync({
          config,
          idempotencyKey: createIdempotencyKey(),
        });
      }
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setEditor(editorFromOwn(saved, scope));
      setSelectedType(saved.type.trim());
      setConflict(null);
      autoOpenedRef.current = true;
      toast.success(t(($) => $.editor.saved));
    } catch (err) {
      await handleWriteError(err, editor);
    }
  }

  async function handleActivate() {
    if (!editor?.id || editor.rev === null || !canActivate) return;
    setSaveError(null);
    try {
      const saved = await activateMutation.mutateAsync({
        id: editor.id,
        rev: editor.rev,
        idempotencyKey: createIdempotencyKey(),
      });
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setEditor(editorFromOwn(saved, scope));
      setSelectedType(saved.type.trim());
      toast.success(t(($) => $.editor.activateSuccess));
    } catch (err) {
      await handleWriteError(err, editor);
    }
  }

  async function handleArchive() {
    if (!editor?.id || editor.rev === null) return;
    const isActive = editor.record?.state === "active";
    setSaveError(null);
    try {
      const variables = {
        id: editor.id,
        rev: editor.rev,
        idempotencyKey: createIdempotencyKey(),
      };
      if (isActive) {
        await archiveActiveMutation.mutateAsync(variables);
      } else {
        await archiveMutation.mutateAsync(variables);
      }
      if (scopeKeyRef.current !== scopeKeyStr) return;
      setArchiveOpen(false);
      setEditor(null);
      setSelectedType(null);
      toast.success(
        t(($) => (isActive ? $.editor.archiveActiveSuccess : $.editor.archiveSuccess)),
      );
    } catch (err) {
      setArchiveOpen(false);
      await handleWriteError(err, editor);
    }
  }

  function reloadLatest() {
    if (!conflict) return;
    const latest = conflict.server;
    setEditor(editorFromOwn(latest, scope));
    setSelectedType(latest.type.trim());
    setConflict(null);
    setSaveError(null);
    autoOpenedRef.current = true;
    void queryClient.invalidateQueries({ queryKey: collabKeys.all() });
  }

  function refreshPermissions() {
    setPermissionDenied(false);
    setPermissionEpoch((value) => value + 1);
    void queryClient.invalidateQueries({ queryKey: collabKeys.all() });
    void onPermissionRefresh?.();
  }

  const archiveRecord = editor?.mode === "own" ? editor.record : null;
  const archiveRow = rows.find((row) => row.typeCode === editor?.typeCode) ?? null;
  const archivePreview: ActiveArchiveFallback | null =
    archiveRecord?.state === "active" && archiveRow
      ? previewActiveArchiveFallback(
          archiveRecord,
          archiveRow.ownVersions,
          archiveRow.effective,
        )
      : null;
  const archivingActive = archiveRecord?.state === "active";

  function archiveFallbackText(preview: ActiveArchiveFallback): string {
    switch (preview.mode) {
      case "same_scope":
        return t(($) => $.editor.archiveFallbackSameScope, {
          version: preview.nextActive?.version ?? 0,
        });
      case "inherited":
        return t(($) => $.editor.archiveFallbackInherited, {
          source: text(`scopeLabel.${preview.inheritedScope?.kind ?? "tenant"}`),
          version: preview.inheritedVersion ?? 0,
        });
      case "none":
        return t(($) => $.editor.archiveFallbackNone);
      case "unchanged":
      default:
        return t(($) => $.editor.archiveFallbackUnchanged, {
          version: preview.nextActive?.version ?? 0,
        });
    }
  }

  const scopeLabel = text(`scopeLabel.${scope.kind}`);
  const scopeItems = scopes.map((item) => ({
    value: item.kind,
    label: text(`scopeLabel.${item.kind}`),
  }));
  const projectPickerOptions = React.useMemo<PickerOption[]>(
    () =>
      (projectOptions ?? []).map((project) => ({
        kind: "project",
        id: project.id,
        label: project.label,
      })),
    [projectOptions],
  );
  const loadProjects = React.useCallback(
    async (input: PickerLoadInput): Promise<PickerPage> => {
      const q = (input.q ?? "").trim().toLowerCase();
      const list = projectPickerOptions.filter(
        (option) =>
          !q ||
          option.label.toLowerCase().includes(q) ||
          option.id.toLowerCase().includes(q),
      );
      const limit = input.limit ?? 20;
      const offset = Math.max(0, Number.parseInt(input.cursor ?? "0", 10) || 0);
      return {
        items: list.slice(offset, offset + limit),
        nextCursor: offset + limit < list.length ? String(offset + limit) : null,
      };
    },
    [projectPickerOptions],
  );
  const resolveProject = React.useCallback(
    async (id: string): Promise<PickerOption | null> =>
      projectPickerOptions.find((option) => option.id === id) ?? null,
    [projectPickerOptions],
  );

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h1 className="font-heading text-title font-semibold">{t(($) => $.title)}</h1>
          <p className="text-caption text-muted-foreground">{t(($) => $.subtitle)}</p>
          {scopes.length === 1 ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.scopeFixed, { scope: scopeLabel })}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          {onProjectChange ? (
            <div className="flex items-center gap-2">
              <span className="text-caption text-muted-foreground">
                {t(($) => $.projectContext)}
              </span>
              <EntityPicker
                id="template-project-context"
                kind="project"
                scope={pickerScope}
                workspaceId={workspaceId}
                value={singleValue("project", selectedProjectId)}
                onChange={(next) =>
                  requestProjectChange(pickedId(next) || WORKSPACE_ONLY_PROJECT)
                }
                load={loadProjects}
                resolve={resolveProject}
                cacheKey={pickerSourceFingerprint(`projects:${projectListLoading ? "loading" : "ready"}`, projectPickerOptions)}
                placeholder={t(($) => $.projectContextWorkspaceOnly)}
                aria-label={t(($) => $.projectContext)}
                disabled={projectListLoading}
                className="w-64"
                data-testid="template-project-picker"
              />
            </div>
          ) : null}
          {scopes.length > 1 ? (
            <div className="flex items-center gap-2">
              <span className="text-caption text-muted-foreground">{t(($) => $.scope)}</span>
              <Select
                items={scopeItems}
                value={scope.kind}
                onValueChange={(value) =>
                  requestScopeChange(String(value ?? scope.kind) as CollabScopeKind)
                }
              >
                <SelectTrigger aria-label={t(($) => $.scope)} className="w-52">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {scopeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          ) : null}
        </div>
      </div>

      {permissionBlocked ? (
        <Alert variant="destructive">
          <AlertCircle />
          <AlertTitle>
            {permissionDenied ? t(($) => $.editor.permissionDeniedTitle) : t(($) => $.forbiddenTitle)}
          </AlertTitle>
          <AlertDescription>
            <span>
              {permissionDenied ? t(($) => $.editor.permissionDeniedDesc) : t(($) => $.forbiddenDesc)}
            </span>
            <Button
              size="sm"
              variant="outline"
              className="ml-2"
              onClick={refreshPermissions}
            >
              <RefreshCw className="size-4" />
              {t(($) => $.refreshPermissions)}
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}

      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-col gap-1">
              <CardTitle>{t(($) => $.list.title)}</CardTitle>
              <CardDescription>
                {t(($) => $.inheritance.effective)}:{" "}
                {scope.kind !== "tenant"
                  ? t(($) => $.inheritance.tenantDefault)
                  : scopeLabel}
              </CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="outline"
                onClick={handleDefaultTemplate}
                disabled={permissionBlocked || defaultTemplateMutation.isPending}
              >
                <Sparkles className="size-4" />
                {t(($) => $.list.defaultTemplate)}
              </Button>
              <Button
                size="sm"
                variant="outline"
                onClick={openNew}
                disabled={permissionBlocked}
              >
                <Plus className="size-4" />
                {t(($) => $.list.new)}
              </Button>
            </div>
          </div>
        </CardHeader>
        <CardContent>
          <div className="relative mb-3 max-w-sm">
            <Search className="pointer-events-none absolute top-1/2 left-2 size-4 -translate-y-1/2 text-muted-foreground" />
            <input
              value={listSearch}
              onChange={(event) => setListSearch(event.target.value)}
              placeholder={t(($) => $.list.searchPlaceholder)}
              aria-label={t(($) => $.list.searchPlaceholder)}
              className="h-8 w-full rounded-input border border-input bg-transparent pr-2 pl-8 text-body outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring"
            />
          </div>
          {isLoading ? (
            <p className="text-caption text-muted-foreground" role="status">
              {t(($) => $.list.loading)}
            </p>
          ) : loadError ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>{t(($) => $.list.loadError)}</AlertTitle>
              <AlertDescription>
                <span>{errorText(loadError)}</span>
                <Button
                  size="sm"
                  variant="outline"
                  className="ml-2"
                  onClick={() => {
                    void effectiveQuery.refetch();
                    void versionsQuery.refetch();
                  }}
                >
                  {t(($) => $.list.retry)}
                </Button>
              </AlertDescription>
            </Alert>
          ) : rows.length === 0 ? (
            <div className="flex flex-col items-start gap-2 py-2">
              <p className="text-label font-medium">{t(($) => $.list.empty)}</p>
              <p className="text-caption text-muted-foreground">{t(($) => $.list.emptyDesc)}</p>
            </div>
          ) : filteredRows.length === 0 ? (
            <p className="py-2 text-caption text-muted-foreground">
              {t(($) => $.list.noMatches)}
            </p>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t(($) => $.list.type)}</TableHead>
                  <TableHead>{t(($) => $.list.source)}</TableHead>
                  <TableHead>{t(($) => $.list.versions)}</TableHead>
                  <TableHead>{t(($) => $.list.actions)}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filteredRows.map((row) => {
                  const effective = row.effective;
                  const latestDraft = row.draftVersions[0] ?? null;
                  const ownActive = row.activeVersions[0] ?? null;
                  const versionToCopy = ownActive ?? row.ownVersions[0] ?? null;
                  const selected = selectedType === row.typeCode && !!editor;
                  const inheritedActive = !!effective?.inherited;
                  return (
                    <TableRow
                      key={row.typeCode}
                      data-state={selected ? "selected" : undefined}
                    >
                      <TableCell>
                        <div className="flex flex-col">
                          <span className="font-medium">{row.name}</span>
                          <span className="font-mono text-caption text-muted-foreground">
                            {row.typeCode}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-col items-start gap-1">
                          {effective ? (
                            <>
                              <div className="flex flex-wrap items-center gap-1">
                                {inheritedActive ? (
                                  <Badge variant="info">
                                    {t(($) => $.inheritance.sourceBadgeInherited, {
                                      source: text(
                                        `scopeLabel.${row.inheritedFrom ?? effective.scope.kind ?? "tenant"}`,
                                      ),
                                    })}
                                  </Badge>
                                ) : (
                                  <Badge variant="success">
                                    {t(($) => $.inheritance.sourceBadgeOwn)}
                                  </Badge>
                                )}
                                <Badge variant={lifecycleBadgeVariant(effective.state)}>
                                  {text(`states.${effective.state}`)}
                                </Badge>
                                <span className="text-caption tabular-nums text-muted-foreground">
                                  {t(($) => $.list.versionRev, {
                                    version: effective.version,
                                    rev: effective.rev,
                                  })}
                                </span>
                              </div>
                              {inheritedActive ? (
                                <span className="text-caption text-muted-foreground">
                                  {t(($) => $.inheritance.inheritedHint, {
                                    source: text(
                                      `scopeLabel.${row.inheritedFrom ?? effective.scope.kind ?? "tenant"}`,
                                    ),
                                  })}
                                </span>
                              ) : null}
                            </>
                          ) : (
                            <Badge variant="neutral">{t(($) => $.inheritance.noneEffective)}</Badge>
                          )}
                          {row.shadowed.length > 0 ? (
                            <span className="text-caption text-muted-foreground">
                              {t(($) => $.inheritance.shadowed, {
                                items: row.shadowed
                                  .map(
                                    (item) =>
                                      `${text(`scopeLabel.${item.scope.kind}`)} v${item.version}`,
                                  )
                                  .join(", "),
                              })}
                            </span>
                          ) : null}
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-col items-start gap-1">
                          {row.ownVersions.length === 0 ? (
                            <span className="text-caption text-muted-foreground">
                              {t(($) => $.inheritance.noOwnVersions)}
                            </span>
                          ) : (
                            <div className="flex flex-wrap items-center gap-1">
                              {row.ownVersions.map((version) => (
                                <Button
                                  key={version.id}
                                  size="sm"
                                  variant={
                                    editor?.record?.id === version.id ? "default" : "outline"
                                  }
                                  disabled={openingId === version.id}
                                  onClick={() => openOwnRow(version)}
                                >
                                  {t(($) => $.list.versionBadge, {
                                    version: version.version,
                                  })}{" "}
                                  · {text(`states.${version.state}`)}
                                </Button>
                              ))}
                            </div>
                          )}
                          {row.activeVersions.length > 0 ? (
                            <span className="text-caption text-muted-foreground">
                              {t(($) => $.inheritance.activeStack, {
                                versions: row.activeVersions
                                  .map((version) => `v${version.version}`)
                                  .join(", "),
                              })}
                            </span>
                          ) : null}
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1">
                          {latestDraft ? (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={openingId === latestDraft.id}
                              onClick={() => openOwnRow(latestDraft)}
                            >
                              {t(($) => $.list.editDraft)}
                            </Button>
                          ) : null}
                          {inheritedActive ? (
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => openInheritedRow(row)}
                            >
                              {t(($) => $.list.viewInherited)}
                            </Button>
                          ) : null}
                          {inheritedActive && !latestDraft ? (
                            <Button
                              size="sm"
                              onClick={() => startOverride(row)}
                              disabled={permissionBlocked}
                            >
                              {t(($) => $.list.override, { scope: scopeLabel })}
                            </Button>
                          ) : null}
                          {versionToCopy && !latestDraft ? (
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => startVersionFromRow(row)}
                              disabled={permissionBlocked}
                            >
                              <Plus className="size-4" />
                              {t(($) => $.list.newVersion)}
                            </Button>
                          ) : null}
                        </div>
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {editor ? (
        <>
          {saveError ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>{t(($) => $.errors.generic)}</AlertTitle>
              <AlertDescription>{errorText(saveError)}</AlertDescription>
            </Alert>
          ) : null}
          <TemplateEditor
            editor={editor}
            scope={scope}
            readOnly={readOnly}
            canUpdate={canUpdate}
            canActivate={canActivate}
            canArchive={canArchive}
            permissionBlocked={permissionBlocked}
            issues={issues}
            pending={pending || openingId !== null}
            canSubmit={canSubmit}
            onDraftChange={handleDraftChange}
            onSave={() => void handleSave()}
            onActivate={() => void handleActivate()}
            onArchive={() => setArchiveOpen(true)}
            onOverride={startOverrideFromEditor}
            onNewVersion={startVersionFromEditor}
            typeSuggestions={typeSuggestions}
          />
        </>
      ) : null}

      <Dialog
        open={!!pendingSwitch}
        onOpenChange={(open) => {
          if (!open) setPendingSwitch(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.editor.unsavedSwitchTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.editor.unsavedSwitchDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setPendingSwitch(null)}>
              {t(($) => $.editor.keepEditing)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                const run = pendingSwitch?.run;
                setPendingSwitch(null);
                run?.();
              }}
            >
              {t(($) => $.editor.unsavedSwitchConfirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={!!pendingScope}
        onOpenChange={(open) => {
          if (!open) setPendingScope(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.editor.unsavedScopeTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.editor.unsavedScopeDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setPendingScope(null)}>
              {t(($) => $.editor.keepEditing)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                if (pendingScope) applyScopeKind(pendingScope.kind);
                setPendingScope(null);
              }}
            >
              {t(($) => $.editor.unsavedScopeConfirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={!!pendingProject}
        onOpenChange={(open) => {
          if (!open) setPendingProject(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.editor.unsavedScopeTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.editor.unsavedScopeDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setPendingProject(null)}>
              {t(($) => $.editor.keepEditing)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                const nextProjectId = pendingProject?.projectId ?? null;
                setPendingProject(null);
                onProjectChange?.(nextProjectId);
              }}
            >
              {t(($) => $.editor.unsavedScopeConfirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={!!conflict}
        onOpenChange={(open) => {
          if (!open) setConflict(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.editor.conflictTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.editor.conflictDesc)}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-2">
            <p className="text-caption font-medium">{t(($) => $.editor.conflictDiffTitle)}</p>
            {conflict && conflict.paths.length > 0 ? (
              <ul className="flex max-h-56 flex-col gap-1 overflow-y-auto rounded-input border border-border p-2 font-mono text-caption">
                {conflict.paths.map((path) => (
                  <li key={path}>{t(($) => $.editor.conflictChanged, { path })}</li>
                ))}
              </ul>
            ) : (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.editor.conflictNoDiff)}
              </p>
            )}
          </div>
          <DialogFooter>
            <Button onClick={reloadLatest}>{t(($) => $.editor.conflictReload)}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={archiveOpen} onOpenChange={setArchiveOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>
              {archivingActive
                ? t(($) => $.editor.archiveActiveConfirmTitle)
                : t(($) => $.editor.archiveConfirmTitle)}
            </DialogTitle>
            <DialogDescription>
              {archivingActive
                ? t(($) => $.editor.archiveActiveConfirmDesc)
                : t(($) => $.editor.archiveConfirmDesc)}
            </DialogDescription>
          </DialogHeader>
          {archivingActive && archivePreview ? (
            <Alert>
              <AlertDescription>
                <span className="font-medium">{t(($) => $.editor.archiveFallbackTitle)}</span>{" "}
                {archiveFallbackText(archivePreview)}
              </AlertDescription>
            </Alert>
          ) : null}
          {archivingActive ? (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.editor.archiveNoReenableHint)}
            </p>
          ) : null}
          <DialogFooter>
            <Button variant="outline" onClick={() => setArchiveOpen(false)}>
              {t(($) => $.editor.cancel)}
            </Button>
            <Button
              variant="destructive"
              disabled={pending}
              onClick={() => void handleArchive()}
            >
              {pending
                ? t(($) => $.editor.archivePending)
                : archivingActive
                  ? t(($) => $.editor.deactivateConfirm)
                  : t(($) => $.editor.archiveConfirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

export function TenantCollabTemplatesPage({ tenantId }: { tenantId: string }) {
  const queryClient = useQueryClient();
  return (
    <TenantConsoleShell tenantId={tenantId} section="collabTemplates">
      {({ isAdmin }) => (
        <CollabTemplatesPage
          tenantId={tenantId}
          scopePermissions={{ tenant: isAdmin }}
          onPermissionRefresh={() => {
            void queryClient.invalidateQueries({ queryKey: tenantQueryKey(tenantId) });
          }}
        />
      )}
    </TenantConsoleShell>
  );
}

export function WorkspaceCollabTemplatesPage() {
  const workspace = useCurrentWorkspace();
  const tenantId = useCurrentTenantId();
  const queryClient = useQueryClient();
  const member = useCurrentMember(workspace?.id ?? "");
  const { t } = useT("collab");
  const [projectId, setProjectId] = React.useState<string | null>(null);

  const projectsQuery = useQuery({
    ...projectListOptions(workspace?.id ?? ""),
    enabled: !!workspace?.id,
  });
  const tenantsQuery = useQuery({
    ...myTenantsOptions(),
    enabled: !!workspace?.id && !!tenantId,
  });
  const projects = React.useMemo(
    () => (projectsQuery.data ?? []).filter((project) => !project.archived_at),
    [projectsQuery.data],
  );
  const selectedProject = projects.find((project) => project.id === projectId) ?? null;

  React.useEffect(() => {
    setProjectId(null);
  }, [workspace?.id]);

  if (!workspace || !tenantId) {
    return (
      <div className="mx-auto w-full max-w-6xl px-6 py-10">
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.title)}
        </p>
      </div>
    );
  }

  const isTenantAdmin = (tenantsQuery.data ?? []).some(
    (tenant) =>
      tenant.id === tenantId &&
      tenant.role === "admin" &&
      !tenant.pending &&
      tenant.workspace_ids.includes(workspace.id),
  );
  const canEditWorkspace =
    isTenantAdmin || member.role === "owner" || member.role === "admin";
  const canEditProject =
    !!selectedProject &&
    (canEditWorkspace ||
      isTenantAdmin ||
      (selectedProject.lead_type === "member" &&
        selectedProject.lead_id === member.userId));
  const projectOptions = projects.map((project) => ({
    id: project.id,
    label: project.title.trim() || project.id,
  }));

  return (
    <div className="mx-auto w-full max-w-6xl px-6 py-6">
      <CollabTemplatesPage
        key={selectedProject?.id ?? WORKSPACE_ONLY_PROJECT}
        tenantId={tenantId}
        workspaceId={workspace.id}
        projectId={selectedProject?.id ?? null}
        projectOptions={projectOptions}
        selectedProjectId={selectedProject?.id ?? null}
        projectListLoading={projectsQuery.isLoading}
        onProjectChange={(nextProjectId) => setProjectId(nextProjectId)}
        scopePermissions={{
          tenant: false,
          workspace: canEditWorkspace,
          project: canEditProject,
        }}
        onPermissionRefresh={() => {
          void queryClient.invalidateQueries({
            queryKey: workspaceKeys.members(workspace.id),
          });
        }}
      />
    </div>
  );
}
