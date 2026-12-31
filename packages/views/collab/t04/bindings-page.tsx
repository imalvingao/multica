"use client";

import * as React from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowLeft, Plus } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Label } from "@multica/ui/components/ui/label";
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
import { useWorkspacePaths } from "@multica/core/paths";
import {
  bindingListQueryOptions,
  orgListQueryOptions,
  orgQueryOptions,
} from "@multica/core/collab/t04/queries";
import {
  useArchiveBindingMutation,
  useCreateBindingMutation,
  useUpdateBindingMutation,
} from "@multica/core/collab/t04/mutations";
import {
  COLLAB_BINDING_MODES,
  normalizeBindingMode,
  type CollabBinding,
  type CollabScope,
} from "@multica/core/collab/t04/schema";
import type { PickerLoadInput, PickerOption } from "@multica/core/collab/pickers";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { EntityPicker, OpenCombobox } from "../pickers";
import { useCollabViewContext } from "./context";
import {
  CollabCancelButton,
  CollabEmpty,
  CollabErrorAlert,
  CollabInlineSpinner,
  CollabLoading,
  CollabModeBadge,
  CollabPageHeader,
  CollabRoleBadge,
  CollabScopeBadge,
  CollabScopeSelect,
  CollabValidation,
  defaultScopeChoice,
  toCollabPickerScope,
  useCollabRoleSuggestions,
  type ScopeChoice,
} from "./shared";

// A binding at a scope may use an organization whose scope covers it: the
// exact scope, its parent workspace (for project scopes), or the tenant.
function coveringScopesFor(scope: CollabScope | null): CollabScope[] {
  if (!scope) return [];
  const scopes: CollabScope[] = [scope];
  if (scope.kind === "project" && scope.workspace_id) {
    scopes.push({
      kind: "workspace",
      tenant_id: scope.tenant_id,
      workspace_id: scope.workspace_id,
      project_id: null,
    });
  }
  if (scope.kind !== "tenant") {
    scopes.push({
      kind: "tenant",
      tenant_id: scope.tenant_id,
      workspace_id: null,
      project_id: null,
    });
  }
  return scopes;
}

export function CollabBindingsPage() {
  const { t } = useT("collab_t04");
  const ctx = useCollabViewContext();
  const p = useWorkspacePaths();

  const [filterChoice, setFilterChoice] = React.useState<ScopeChoice>(() =>
    defaultScopeChoice("workspace"),
  );
  const filterScope = ctx.buildScope(
    filterChoice.kind,
    filterChoice.projectId,
    filterChoice.workspaceId,
  );
  const filterWaitingForWorkspace =
    !ctx.tenantId ||
    (filterChoice.kind !== "tenant" && !(filterChoice.workspaceId || ctx.workspaceId));
  const filterMissingProject =
    filterChoice.kind === "project" && Boolean(ctx.workspaceId) && !filterChoice.projectId;

  const listParams = React.useMemo(
    () => (filterScope ? { scope: filterScope } : undefined),
    [filterScope],
  );
  const bindingsQuery = useQuery(
    bindingListQueryOptions(ctx.queryContext, listParams, Boolean(filterScope)),
  );
  const bindings = bindingsQuery.data?.items ?? [];

  const createBinding = useCreateBindingMutation(ctx.queryContext);
  const updateBinding = useUpdateBindingMutation(ctx.queryContext);
  const archiveBinding = useArchiveBindingMutation(ctx.queryContext);

  const [createOpen, setCreateOpen] = React.useState(false);
  const [createScopeChoice, setCreateScopeChoice] = React.useState<ScopeChoice>(() =>
    defaultScopeChoice("workspace"),
  );
  const [createOrg, setCreateOrg] = React.useState("");
  const [createRole, setCreateRole] = React.useState("");
  const [createMode, setCreateMode] = React.useState("all");
  const [createScopeError, setCreateScopeError] = React.useState<string | null>(null);
  const [createOrgError, setCreateOrgError] = React.useState<string | null>(null);
  const [createRoleError, setCreateRoleError] = React.useState<string | null>(null);
  const [createError, setCreateError] = React.useState<unknown>(null);

  const createScope = ctx.buildScope(
    createScopeChoice.kind,
    createScopeChoice.projectId,
    createScopeChoice.workspaceId,
  );
  const createCoveringScopes = React.useMemo(
    () => coveringScopesFor(createScope),
    [createScope],
  );
  const createOrgQueries = useQueries({
    queries: createCoveringScopes.map((scope) =>
      orgListQueryOptions(
        ctx.queryContext,
        { scope },
        createOpen && Boolean(createScope),
      ),
    ),
  });
  const createOrgsLoading = createOrgQueries.some((query) => query.isLoading);
  const createOrgsError = createOrgQueries.find((query) => query.error)?.error ?? null;
  const createOrgOptions = React.useMemo(() => {
    const seen = new Set<string>();
    const options: { id: string; name: string }[] = [];
    for (const query of createOrgQueries) {
      for (const item of query.data?.items ?? []) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
        options.push({ id: item.id, name: item.name });
      }
    }
    return options;
  }, [createOrgQueries]);

  const loadOrgPicker = React.useCallback(
    async (input: PickerLoadInput) => {
      const q = (input.q ?? "").trim().toLowerCase();
      const items: PickerOption[] = createOrgOptions
        .filter(
          (org) =>
            !q ||
            (org.name || org.id).toLowerCase().includes(q) ||
            org.id.toLowerCase().includes(q),
        )
        .map((org) => ({
          kind: "org",
          id: org.id,
          label: org.name || org.id,
          hint: org.id.slice(0, 8),
        }));
      return { items, nextCursor: null };
    },
    [createOrgOptions],
  );
  const resolveOrgPicker = React.useCallback(
    async (id: string) => {
      const found = createOrgOptions.find((org) => org.id === id);
      return found
        ? { kind: "org", id: found.id, label: found.name || found.id, hint: found.id.slice(0, 8) }
        : null;
    },
    [createOrgOptions],
  );

  // T-04a BindingView has no org_name; resolve names from organization records.
  const missingOrgIds = React.useMemo(
    () =>
      Array.from(
        new Set(
          bindings
            .filter((binding) => !binding.org_name && binding.org)
            .map((binding) => binding.org),
        ),
      ),
    [bindings],
  );
  const orgNameQueries = useQueries({
    queries: missingOrgIds.map((orgId) => orgQueryOptions(ctx.queryContext, orgId)),
  });
  const orgNames = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const binding of bindings) {
      if (binding.org_name) map.set(binding.org, binding.org_name);
    }
    for (const query of orgNameQueries) {
      const row = query.data?.data;
      if (row?.id && row.name) map.set(row.id, row.name);
    }
    return map;
  }, [bindings, orgNameQueries]);
  const orgDisplayName = React.useCallback(
    (binding: CollabBinding | null) =>
      binding ? orgNames.get(binding.org) || binding.org_name || binding.org : "",
    [orgNames],
  );

  const [editTarget, setEditTarget] = React.useState<CollabBinding | null>(null);
  const [editRole, setEditRole] = React.useState("");
  const [editMode, setEditMode] = React.useState("all");
  const [editRoleError, setEditRoleError] = React.useState<string | null>(null);
  const [editError, setEditError] = React.useState<unknown>(null);

  const [archiveTarget, setArchiveTarget] = React.useState<CollabBinding | null>(null);
  const [archiveError, setArchiveError] = React.useState<unknown>(null);

  const modeItems = COLLAB_BINDING_MODES.map((mode) => ({
    value: mode,
    label: t(($) => $.mode[mode]),
  }));

  const createRoleSuggestions = useCollabRoleSuggestions(
    ctx,
    createScope,
    [createRole, editRole, ...bindings.map((binding) => binding.role)],
    createOpen,
  );
  const editRoleSuggestions = useCollabRoleSuggestions(
    ctx,
    editTarget?.scope,
    [createRole, editRole, ...bindings.map((binding) => binding.role)],
    Boolean(editTarget),
  );
  const roleSuggestions = React.useMemo(
    () => Array.from(new Set([...createRoleSuggestions, ...editRoleSuggestions])),
    [createRoleSuggestions, editRoleSuggestions],
  );

  const openCreate = () => {
    setCreateScopeChoice({
      kind: filterChoice.kind,
      workspaceId: filterChoice.workspaceId ?? null,
      projectId: filterChoice.projectId,
    });
    setCreateOrg("");
    setCreateRole("");
    setCreateMode("all");
    setCreateScopeError(null);
    setCreateOrgError(null);
    setCreateRoleError(null);
    setCreateError(null);
    setCreateOpen(true);
  };

  const submitCreate = async () => {
    let invalid = false;
    if (!createScope) {
      setCreateScopeError(
        createScopeChoice.kind === "tenant"
          ? t(($) => $.scope.tenant_required)
          : createScopeChoice.kind === "workspace"
            ? t(($) => $.scope.workspace_required)
            : t(($) => $.scope.project_required),
      );
      invalid = true;
    } else {
      setCreateScopeError(null);
    }
    if (!createOrg) {
      setCreateOrgError(t(($) => $.bindings.orgRequired));
      invalid = true;
    } else {
      setCreateOrgError(null);
    }
    const role = createRole.trim();
    if (!role) {
      setCreateRoleError(t(($) => $.bindings.roleRequired));
      invalid = true;
    } else {
      setCreateRoleError(null);
    }
    if (invalid || !createScope) return;
    setCreateError(null);
    try {
      await createBinding.mutateAsync({
        scope: createScope,
        org: createOrg,
        role,
        mode: createMode,
      });
      toast.success(t(($) => $.bindings.bindingCreated));
      setCreateOpen(false);
    } catch (error) {
      setCreateError(error);
    }
  };

  const openEdit = (binding: CollabBinding) => {
    setEditTarget(binding);
    setEditRole(binding.role);
    setEditMode(
      (COLLAB_BINDING_MODES as readonly string[]).includes(normalizeBindingMode(binding.mode))
        ? normalizeBindingMode(binding.mode)
        : "all",
    );
    setEditRoleError(null);
    setEditError(null);
  };

  const submitEdit = async () => {
    if (!editTarget) return;
    const role = editRole.trim();
    if (!role) {
      setEditRoleError(t(($) => $.bindings.roleRequired));
      return;
    }
    setEditRoleError(null);
    setEditError(null);
    try {
      await updateBinding.mutateAsync({
        id: editTarget.id,
        rev: editTarget.rev,
        patch: { role, mode: editMode },
      });
      toast.success(t(($) => $.bindings.bindingUpdated));
      setEditTarget(null);
    } catch (error) {
      setEditError(error);
    }
  };

  const submitArchive = async () => {
    if (!archiveTarget) return;
    setArchiveError(null);
    try {
      await archiveBinding.mutateAsync({ id: archiveTarget.id, rev: archiveTarget.rev });
      toast.success(t(($) => $.bindings.bindingArchived));
      setArchiveTarget(null);
    } catch (error) {
      setArchiveError(error);
    }
  };

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
      <CollabPageHeader
        title={t(($) => $.bindings.title)}
        subtitle={t(($) => $.bindings.subtitle)}
        back={
          <AppLink href={p.collabOverview()} className="inline-flex items-center gap-1 hover:underline">
            <ArrowLeft className="size-4" />
            {t(($) => $.common.back)}
          </AppLink>
        }
        actions={
          <Button type="button" onClick={openCreate}>
            <Plus />
            {t(($) => $.bindings.create)}
          </Button>
        }
      />

      <div className="flex max-w-md flex-col gap-1.5">
        <Label htmlFor="collab-bindings-filter-kind">{t(($) => $.bindings.scopeFilter)}</Label>
        <CollabScopeSelect
          value={filterChoice}
          onChange={setFilterChoice}
          tenantId={ctx.tenantId}
          workspaceId={ctx.workspaceId}
          idPrefix="collab-bindings-filter"
          disabled={!ctx.tenantId}
        />
      </div>

      {bindingsQuery.isLoading || filterWaitingForWorkspace ? (
        <CollabLoading />
      ) : filterMissingProject ? (
        <p className="text-body text-muted-foreground">{t(($) => $.scope.projectPlaceholder)}</p>
      ) : bindingsQuery.error ? (
        <CollabErrorAlert
          error={bindingsQuery.error}
          onRetry={() => void bindingsQuery.refetch()}
        />
      ) : !filterScope ? (
        <p className="text-body text-muted-foreground">{t(($) => $.scope.project_required)}</p>
      ) : bindings.length === 0 ? (
        <CollabEmpty
          title={t(($) => $.bindings.empty)}
          description={t(($) => $.bindings.emptyHint)}
        />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.bindings.orgLabel)}</TableHead>
              <TableHead>{t(($) => $.bindings.roleLabel)}</TableHead>
              <TableHead>{t(($) => $.bindings.modeLabel)}</TableHead>
              <TableHead>{t(($) => $.common.actions)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {bindings.map((binding) => (
              <TableRow key={binding.id}>
                <TableCell>
                  <div className="flex flex-col gap-1">
                    <AppLink
                      href={p.collabOrg(binding.org)}
                      className="font-medium underline-offset-4 hover:underline"
                    >
                      {orgDisplayName(binding) || binding.org}
                    </AppLink>
                    <CollabScopeBadge
                      scope={binding.scope}
                      projectTitle={ctx.projectTitle(binding.scope.project_id)}
                    />
                  </div>
                </TableCell>
                <TableCell>
                  <CollabRoleBadge role={binding.role} />
                </TableCell>
                <TableCell>
                  <CollabModeBadge mode={binding.mode} />
                </TableCell>
                <TableCell>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => openEdit(binding)}
                    >
                      {t(($) => $.bindings.edit)}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        setArchiveError(null);
                        setArchiveTarget(binding);
                      }}
                    >
                      {t(($) => $.bindings.archive)}
                    </Button>
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      <Dialog
        open={createOpen}
        onOpenChange={(open) => {
          setCreateOpen(open);
          if (!open) setCreateError(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.bindings.createTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <CollabScopeSelect
              value={createScopeChoice}
              onChange={(next) => {
                setCreateScopeChoice(next);
                setCreateOrg("");
                setCreateScopeError(null);
                setCreateOrgError(null);
              }}
              tenantId={ctx.tenantId}
              workspaceId={ctx.workspaceId}
              idPrefix="collab-binding-create-scope"
            />
            <CollabValidation message={createScopeError} />
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-binding-create-org">{t(($) => $.bindings.orgLabel)}</Label>
              <EntityPicker
                key={createOrgsLoading ? "org-picker-loading" : "org-picker-ready"}
                id="collab-binding-create-org"
                idPrefix="collab-binding-create-org"
                kind="org"
                scope={createScope ? toCollabPickerScope(createScope) : null}
                filters={createScope ? { state: "all" } : undefined}
                value={createOrg ? { kind: "org", id: createOrg } : null}
                onChange={(next) => {
                  const picked = Array.isArray(next) ? next[0] : next;
                  setCreateOrg(picked?.id ?? "");
                  setCreateOrgError(null);
                }}
                load={loadOrgPicker}
                resolve={resolveOrgPicker}
                disabled={!createScope || createOrgsLoading || createOrgOptions.length === 0}
                aria-label={t(($) => $.bindings.orgLabel)}
                placeholder={t(($) => $.bindings.orgPlaceholder)}
              />
              {createScope && !createOrgsLoading && !createOrgsError && createOrgOptions.length === 0 ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.bindings.noOrgs)}
                </p>
              ) : (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.bindings.orgScopeMismatchHint)}
                </p>
              )}
              {createOrgsError ? <CollabErrorAlert error={createOrgsError} /> : null}
              <CollabValidation message={createOrgError} />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-binding-create-role">{t(($) => $.bindings.roleLabel)}</Label>
              <OpenCombobox
                id="collab-binding-create-role"
                aria-label={t(($) => $.bindings.roleLabel)}
                placeholder={t(($) => $.bindings.rolePlaceholder)}
                value={createRole}
                options={roleSuggestions}
                onChange={(next) => {
                  setCreateRole(typeof next === "string" ? next : next[0] ?? "");
                  setCreateRoleError(null);
                }}
              />
              <CollabValidation message={createRoleError} />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-binding-create-mode">{t(($) => $.bindings.modeLabel)}</Label>
              <Select
                items={modeItems}
                value={createMode}
                onValueChange={(next) => setCreateMode(String(next ?? "all"))}
              >
                <SelectTrigger
                  id="collab-binding-create-mode"
                  aria-label={t(($) => $.bindings.modeLabel)}
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {modeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <CollabErrorAlert error={createError} />
          </div>
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setCreateOpen(false)}
              disabled={createBinding.isPending}
            />
            <Button
              type="button"
              onClick={() => void submitCreate()}
              disabled={createBinding.isPending}
            >
              {createBinding.isPending ? <CollabInlineSpinner /> : null}
              {createBinding.isPending
                ? t(($) => $.common.creating)
                : t(($) => $.common.create)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(editTarget)}
        onOpenChange={(open) => {
          if (!open) setEditTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.bindings.editTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1">
              <span className="text-body text-muted-foreground">
                {t(($) => $.bindings.orgLabel)}
              </span>
              <span className="font-medium">
                {orgDisplayName(editTarget)}
              </span>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-binding-edit-role">{t(($) => $.bindings.roleLabel)}</Label>
              <OpenCombobox
                id="collab-binding-edit-role"
                aria-label={t(($) => $.bindings.roleLabel)}
                placeholder={t(($) => $.bindings.rolePlaceholder)}
                value={editRole}
                options={roleSuggestions}
                onChange={(next) => {
                  setEditRole(typeof next === "string" ? next : next[0] ?? "");
                  setEditRoleError(null);
                }}
              />
              <CollabValidation message={editRoleError} />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-binding-edit-mode">{t(($) => $.bindings.modeLabel)}</Label>
              <Select
                items={modeItems}
                value={editMode}
                onValueChange={(next) => setEditMode(String(next ?? "all"))}
              >
                <SelectTrigger
                  id="collab-binding-edit-mode"
                  aria-label={t(($) => $.bindings.modeLabel)}
                  className="w-full"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {modeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.bindings.scopeReadonly)}
            </p>
            <CollabErrorAlert error={editError} />
          </div>
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setEditTarget(null)}
              disabled={updateBinding.isPending}
            />
            <Button
              type="button"
              onClick={() => void submitEdit()}
              disabled={updateBinding.isPending}
            >
              {updateBinding.isPending ? <CollabInlineSpinner /> : null}
              {updateBinding.isPending ? t(($) => $.common.saving) : t(($) => $.common.save)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(archiveTarget)}
        onOpenChange={(open) => {
          if (!open) setArchiveTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.bindings.archiveTitle)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.bindings.archiveDesc, { role: archiveTarget?.role ?? "" })}
            </DialogDescription>
          </DialogHeader>
          <CollabErrorAlert error={archiveError} />
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setArchiveTarget(null)}
              disabled={archiveBinding.isPending}
            />
            <Button
              type="button"
              variant="destructive"
              onClick={() => void submitArchive()}
              disabled={archiveBinding.isPending}
            >
              {archiveBinding.isPending ? <CollabInlineSpinner /> : null}
              {t(($) => $.bindings.archive)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

export default CollabBindingsPage;
