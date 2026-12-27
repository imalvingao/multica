"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, Plus, RefreshCw } from "@multica/ui/icons";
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
  createIdempotencyKey,
  isCollabDeniedError,
  isCollabRevConflictError,
  isCompleteTemplate,
  listTemplateTypeCodes,
  resolveTemplateInheritance,
  type CollabScope,
  type CollabScopeKind,
  type CollabTemplateConfig,
  type CollabTemplateRecord,
  type TemplateInheritance,
  useArchiveCollabTemplate,
  useCreateCollabTemplate,
  useUpdateCollabTemplate,
  validateTemplateConfig,
} from "@multica/core/collab";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentTenantId, tenantQueryKey } from "@multica/core/tenant/store";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { useT } from "../i18n";
import { TenantConsoleShell } from "../tenant/shell";
import {
  availableScopes,
  defaultScopeKind,
  diffConfigPaths as localDiffConfigPaths,
  editorFromInherited,
  editorFromOwn,
  editorFromOverride,
  editorNew,
  identityFor,
  isEditorDirty,
  scopePermissionsRecord,
  updateEditorDraft,
  useCollabErrorText,
  useCollabText,
  type CollabEditorModel,
} from "./helpers";
import { TemplateEditor } from "./template-editor";

export interface CollabTemplatesPageProps {
  tenantId: string;
  workspaceId?: string | null;
  projectId?: string | null;
  userId?: string | null;
  permissionVersion?: string | number | null;
  scopePermissions?: Partial<Record<CollabScopeKind, boolean>>;
  /** Also refetch role/permission sources owned by the host route. */
  onPermissionRefresh?: () => void | Promise<void>;
}

interface ConflictState {
  server: CollabTemplateRecord;
  paths: string[];
}

function lifecycleBadgeVariant(state: string): NonNullable<BadgeProps["variant"]> {
  if (state === "published") return "success";
  if (state === "archived") return "neutral";
  return "warning";
}

export function CollabTemplatesPage({
  tenantId,
  workspaceId,
  projectId,
  userId,
  permissionVersion,
  scopePermissions,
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
  const scopeKeyStr = `${scope.kind}:${scope.tenant_id}:${scope.workspace_id ?? ""}:${scope.project_id ?? ""}`;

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

  const listQuery = useQuery(collabTemplateListOptions(identity, scope));
  const records = React.useMemo(
    () => (listQuery.data ?? []).filter((record) => record.state !== "archived"),
    [listQuery.data],
  );
  const rows = React.useMemo(() => {
    const codes = listTemplateTypeCodes(records, scope);
    return codes.map((code) => resolveTemplateInheritance(records, scope, code));
  }, [records, scope]);

  const [editor, setEditor] = React.useState<CollabEditorModel | null>(null);
  const [selectedType, setSelectedType] = React.useState<string | null>(null);
  const [pendingSwitch, setPendingSwitch] = React.useState<{ run: () => void } | null>(null);
  const [pendingScope, setPendingScope] = React.useState<CollabScope | null>(null);
  const [conflict, setConflict] = React.useState<ConflictState | null>(null);
  const [archiveOpen, setArchiveOpen] = React.useState(false);
  const [saveError, setSaveError] = React.useState<unknown>(null);
  const autoOpenedRef = React.useRef(false);

  const createMutation = useCreateCollabTemplate(identity, scope);
  const updateMutation = useUpdateCollabTemplate(identity, scope);
  const archiveMutation = useArchiveCollabTemplate(identity, scope);
  const pending =
    createMutation.isPending || updateMutation.isPending || archiveMutation.isPending;

  const issues = React.useMemo(
    () => (editor ? validateTemplateConfig(editor.draft) : []),
    [editor],
  );
  const dirty = isEditorDirty(editor);
  const readOnly = permissionBlocked || editor?.mode === "inherited";
  const canSubmit =
    !!editor &&
    editor.mode !== "inherited" &&
    !readOnly &&
    !pending &&
    issues.length === 0 &&
    (dirty || editor.mode === "new" || editor.mode === "override");

  // Scope changes start a fresh editing session; late responses from the old
  // scope land under its own query key and cannot overwrite this draft.
  React.useEffect(() => {
    autoOpenedRef.current = false;
    setEditor(null);
    setSelectedType(null);
    setPendingSwitch(null);
    setPendingScope(null);
    setConflict(null);
    setPermissionDenied(false);
    setSaveError(null);
    setArchiveOpen(false);
  }, [scopeKeyStr]);

  React.useEffect(() => {
    if (
      autoOpenedRef.current ||
      editor ||
      listQuery.isLoading ||
      listQuery.error ||
      rows.length === 0
    ) {
      return;
    }
    const row = rows[0]!;
    autoOpenedRef.current = true;
    setSelectedType(row.typeCode);
    if (row.own) {
      setEditor(editorFromOwnRecord(row.own, scope, row.inherited, row.inheritedFrom));
    } else if (row.inherited) {
      setEditor(editorFromInherited(row.inherited, scope, row.inheritedFrom ?? "tenant"));
    }
  }, [rows, editor, listQuery.isLoading, listQuery.error, scope]);

  function guardUnsaved(action: () => void) {
    if (isEditorDirty(editor)) {
      setPendingSwitch({ run: action });
      return;
    }
    action();
  }

  function openOwnRow(row: TemplateInheritance, record: CollabTemplateRecord) {
    guardUnsaved(() => {
      setSelectedType(row.typeCode);
      setEditor(editorFromOwnRecord(record, scope, row.inherited, row.inheritedFrom));
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function openInheritedRow(row: TemplateInheritance, record: CollabTemplateRecord) {
    guardUnsaved(() => {
      setSelectedType(row.typeCode);
      setEditor(editorFromInherited(record, scope, row.inheritedFrom ?? "tenant"));
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function startOverride(row: TemplateInheritance) {
    if (!row.inherited || permissionBlocked) return;
    guardUnsaved(() => {
      setSelectedType(row.typeCode);
      setEditor(editorFromOverride(row.inherited!, scope, row.inheritedFrom ?? "tenant"));
      setConflict(null);
      setSaveError(null);
      autoOpenedRef.current = true;
    });
  }

  function startOverrideFromEditor() {
    if (!editor?.record || permissionBlocked) return;
    const source = editor.inheritedSource ?? "tenant";
    setEditor(editorFromOverride(editor.record, scope, source));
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
      setEditor(editorFromOwnRecord(saved, scope));
      setSelectedType(saved.type.code.trim());
      setConflict(null);
      autoOpenedRef.current = true;
      toast.success(t(($) => $.editor.saved));
    } catch (err) {
      await handleWriteError(err, editor);
    }
  }

  async function handleArchive() {
    if (!editor?.id || editor.rev === null) return;
    setSaveError(null);
    try {
      await archiveMutation.mutateAsync({
        id: editor.id,
        rev: editor.rev,
        idempotencyKey: createIdempotencyKey(),
      });
      setArchiveOpen(false);
      setEditor(null);
      setSelectedType(null);
      toast.success(t(($) => $.editor.archiveSuccess));
    } catch (err) {
      setArchiveOpen(false);
      await handleWriteError(err, editor);
    }
  }

  function reloadLatest() {
    if (!conflict) return;
    const latest = conflict.server;
    setEditor(editorFromOwnRecord(latest, scope));
    setSelectedType(latest.type.code.trim());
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

  const scopeLabel = text(`scopeLabel.${scope.kind}`);
  const scopeItems = scopes.map((item) => ({
    value: item.kind,
    label: text(`scopeLabel.${item.kind}`),
  }));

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
        {scopes.length > 1 ? (
          <div className="flex items-center gap-2">
            <span className="text-caption text-muted-foreground">{t(($) => $.scope)}</span>
            <Select
              items={scopeItems}
              value={scope.kind}
              onValueChange={(value) => requestScopeChange(String(value ?? scope.kind) as CollabScopeKind)}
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
        </CardHeader>
        <CardContent>
          {listQuery.isLoading ? (
            <p className="text-caption text-muted-foreground" role="status">
              {t(($) => $.list.title)}
            </p>
          ) : listQuery.error ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>{t(($) => $.list.loadError)}</AlertTitle>
              <AlertDescription>
                <span>{errorText(listQuery.error)}</span>
                <Button
                  size="sm"
                  variant="outline"
                  className="ml-2"
                  onClick={() => void listQuery.refetch()}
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
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t(($) => $.list.type)}</TableHead>
                  <TableHead>{t(($) => $.list.source)}</TableHead>
                  <TableHead>{t(($) => $.list.state)}</TableHead>
                  <TableHead>{t(($) => $.list.revision)}</TableHead>
                  <TableHead>{t(($) => $.list.actions)}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map((row) => {
                  const effective = row.effective ?? row.own ?? row.inherited;
                  const typeName =
                    effective?.type.name || row.typeCode || t(($) => $.list.noCode);
                  const ownIncomplete =
                    !!row.own && !!row.inherited && !isCompleteTemplate(row.own);
                  const sourceKind = row.inheritedFrom ?? "tenant";
                  const lifecycle = effective?.state ?? "draft";
                  const selected = selectedType === row.typeCode && !!editor;
                  return (
                    <TableRow key={row.typeCode} data-state={selected ? "selected" : undefined}>
                      <TableCell>
                        <div className="flex flex-col">
                          <span className="font-medium">{typeName}</span>
                          <span className="font-mono text-caption text-muted-foreground">
                            {row.typeCode}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-col items-start gap-1">
                          {row.own && !ownIncomplete ? (
                            <Badge variant="success">{t(($) => $.inheritance.sourceBadgeOwn)}</Badge>
                          ) : row.inherited ? (
                            <Badge variant="info">
                              {t(($) => $.inheritance.sourceBadgeInherited, {
                                source: text(`scopeLabel.${sourceKind}`),
                              })}
                            </Badge>
                          ) : (
                            <Badge variant="neutral">{t(($) => $.scopeLabel.tenant)}</Badge>
                          )}
                          {ownIncomplete ? (
                            <span className="text-caption text-muted-foreground">
                              {t(($) => $.inheritance.ownDraftIncomplete)}
                            </span>
                          ) : null}
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge variant={lifecycleBadgeVariant(lifecycle)}>
                          {text(`states.${lifecycle}`)}
                        </Badge>
                      </TableCell>
                      <TableCell className="tabular-nums">{effective?.rev ?? 0}</TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1">
                          {row.own ? (
                            <Button
                              size="sm"
                              variant="outline"
                              onClick={() => openOwnRow(row, row.own!)}
                            >
                              {t(($) => $.list.edit)}
                            </Button>
                          ) : null}
                          {row.inherited && (!row.own || ownIncomplete) ? (
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => openInheritedRow(row, row.inherited!)}
                            >
                              {t(($) => $.list.viewInherited)}
                            </Button>
                          ) : null}
                          {!row.own && row.inherited ? (
                            <Button
                              size="sm"
                              onClick={() => startOverride(row)}
                              disabled={permissionBlocked}
                            >
                              {t(($) => $.list.override, { scope: scopeLabel })}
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
            readOnly={!!readOnly}
            permissionBlocked={permissionBlocked}
            issues={issues}
            pending={pending}
            canSubmit={canSubmit}
            onDraftChange={handleDraftChange}
            onSave={() => void handleSave()}
            onArchive={() => setArchiveOpen(true)}
            onOverride={startOverrideFromEditor}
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
            <DialogTitle>{t(($) => $.editor.archiveConfirmTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.editor.archiveConfirmDesc)}</DialogDescription>
          </DialogHeader>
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
                : t(($) => $.editor.archiveConfirm)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function editorFromOwnRecord(
  record: CollabTemplateRecord,
  scope: CollabScope,
  fallback?: CollabTemplateRecord | null,
  fallbackSource?: CollabScopeKind | null,
): CollabEditorModel {
  return {
    ...editorFromOwn(record, scope),
    fallbackRecord: fallback ?? null,
    fallbackSource: fallbackSource ?? null,
  };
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
  const canEditWorkspace = member.role === "owner" || member.role === "admin";
  const { t } = useT("collab");

  if (!workspace || !tenantId) {
    return (
      <div className="mx-auto w-full max-w-6xl px-6 py-10">
        <p className="text-caption text-muted-foreground" role="status">
          {t(($) => $.title)}
        </p>
      </div>
    );
  }

  return (
    <div className="mx-auto w-full max-w-6xl px-6 py-6">
      <CollabTemplatesPage
        tenantId={tenantId}
        workspaceId={workspace.id}
        scopePermissions={{
          tenant: false,
          workspace: canEditWorkspace,
          project: false,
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
