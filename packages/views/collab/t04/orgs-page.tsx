"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Plus } from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { AppLink } from "../../navigation";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  orgListQueryOptions,
} from "@multica/core/collab/t04/queries";
import {
  useArchiveOrgMutation,
  useCreateOrgMutation,
  useUpdateOrgMutation,
} from "@multica/core/collab/t04/mutations";
import type { CollabOrg } from "@multica/core/collab/t04/schema";
import { useT } from "../../i18n";
import { useCollabViewContext } from "./context";
import {
  CollabCancelButton,
  CollabEmpty,
  CollabErrorAlert,
  CollabInlineSpinner,
  CollabLoading,
  CollabPageHeader,
  CollabScopeBadge,
  CollabScopeSelect,
  CollabValidation,
  defaultScopeChoice,
  isArchivedState,
  type ScopeChoice,
} from "./shared";

export function CollabOrgsPage() {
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
  const orgsQuery = useQuery(
    orgListQueryOptions(ctx.queryContext, listParams, Boolean(filterScope)),
  );
  const orgs = orgsQuery.data?.items ?? [];

  const createOrg = useCreateOrgMutation(ctx.queryContext);
  const updateOrg = useUpdateOrgMutation(ctx.queryContext);
  const archiveOrg = useArchiveOrgMutation(ctx.queryContext);

  const [createOpen, setCreateOpen] = React.useState(false);
  const [createName, setCreateName] = React.useState("");
  const [createScope, setCreateScope] = React.useState<ScopeChoice>(() =>
    defaultScopeChoice("workspace"),
  );
  const [createNameError, setCreateNameError] = React.useState<string | null>(null);
  const [createScopeError, setCreateScopeError] = React.useState<string | null>(null);
  const [createError, setCreateError] = React.useState<unknown>(null);

  const [renameTarget, setRenameTarget] = React.useState<CollabOrg | null>(null);
  const [renameName, setRenameName] = React.useState("");
  const [renameNameError, setRenameNameError] = React.useState<string | null>(null);
  const [renameError, setRenameError] = React.useState<unknown>(null);

  const [archiveTarget, setArchiveTarget] = React.useState<CollabOrg | null>(null);
  const [archiveError, setArchiveError] = React.useState<unknown>(null);

  const openCreate = () => {
    setCreateName("");
    setCreateNameError(null);
    setCreateScopeError(null);
    setCreateError(null);
    setCreateScope({
      kind: filterChoice.kind,
      workspaceId: filterChoice.workspaceId ?? null,
      projectId: filterChoice.projectId,
    });
    setCreateOpen(true);
  };

  const submitCreate = async () => {
    const name = createName.trim();
    if (!name) {
      setCreateNameError(t(($) => $.orgs.nameRequired));
      return;
    }
    setCreateNameError(null);
    const scope = ctx.buildScope(createScope.kind, createScope.projectId, createScope.workspaceId);
    if (!scope) {
      setCreateScopeError(
        createScope.kind === "tenant"
          ? t(($) => $.scope.tenant_required)
          : createScope.kind === "workspace"
            ? t(($) => $.scope.workspace_required)
            : t(($) => $.scope.project_required),
      );
      return;
    }
    setCreateScopeError(null);
    setCreateError(null);
    try {
      await createOrg.mutateAsync({ name, scope });
      setCreateOpen(false);
    } catch (error) {
      setCreateError(error);
    }
  };

  const openRename = (org: CollabOrg) => {
    setRenameTarget(org);
    setRenameName(org.name);
    setRenameNameError(null);
    setRenameError(null);
  };

  const submitRename = async () => {
    if (!renameTarget) return;
    const name = renameName.trim();
    if (!name) {
      setRenameNameError(t(($) => $.orgs.nameRequired));
      return;
    }
    setRenameNameError(null);
    setRenameError(null);
    try {
      await updateOrg.mutateAsync({
        id: renameTarget.id,
        rev: renameTarget.rev,
        patch: { name },
      });
      setRenameTarget(null);
    } catch (error) {
      setRenameError(error);
    }
  };

  const submitArchive = async () => {
    if (!archiveTarget) return;
    setArchiveError(null);
    try {
      await archiveOrg.mutateAsync({ id: archiveTarget.id, rev: archiveTarget.rev });
      setArchiveTarget(null);
    } catch (error) {
      setArchiveError(error);
    }
  };

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
      <CollabPageHeader
        title={t(($) => $.orgs.title)}
        subtitle={t(($) => $.orgs.subtitle)}
        actions={
          <>
            <AppLink
              href={p.collabBindings()}
              className={buttonVariants({ variant: "outline", size: "sm" })}
            >
              {t(($) => $.bindings.title)}
            </AppLink>
            <Button type="button" onClick={openCreate}>
              <Plus />
              {t(($) => $.orgs.create)}
            </Button>
          </>
        }
      />

      <div className="flex max-w-md flex-col gap-1.5">
        <Label htmlFor="collab-orgs-filter-kind">{t(($) => $.orgs.scopeFilter)}</Label>
        <CollabScopeSelect
          value={filterChoice}
          onChange={setFilterChoice}
          tenantId={ctx.tenantId}
          workspaceId={ctx.workspaceId}
          idPrefix="collab-orgs-filter"
          disabled={!ctx.tenantId}
        />
      </div>

      {orgsQuery.isLoading || filterWaitingForWorkspace ? (
        <CollabLoading />
      ) : filterMissingProject ? (
        <p className="text-body text-muted-foreground">{t(($) => $.scope.projectPlaceholder)}</p>
      ) : orgsQuery.error ? (
        <CollabErrorAlert error={orgsQuery.error} onRetry={() => void orgsQuery.refetch()} />
      ) : !filterScope ? (
        <p className="text-body text-muted-foreground">{t(($) => $.scope.project_required)}</p>
      ) : orgs.length === 0 ? (
        <CollabEmpty title={t(($) => $.orgs.empty)} description={t(($) => $.orgs.emptyHint)} />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.common.name)}</TableHead>
              <TableHead>{t(($) => $.scope.label)}</TableHead>
              <TableHead>{t(($) => $.common.actions)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {orgs.map((org) => (
              <TableRow key={org.id}>
                <TableCell>
                  <div className="flex flex-col gap-1">
                    <AppLink
                      href={p.collabOrg(org.id)}
                      className="font-medium underline-offset-4 hover:underline"
                    >
                      {org.name || org.id}
                    </AppLink>
                    {isArchivedState(org.state) ? (
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.orgs.archived)}
                      </span>
                    ) : null}
                  </div>
                </TableCell>
                <TableCell>
                  <CollabScopeBadge
                    scope={org.scope}
                    projectTitle={ctx.projectTitle(org.scope.project_id)}
                  />
                </TableCell>
                <TableCell>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => openRename(org)}
                    >
                      {t(($) => $.orgs.rename)}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={isArchivedState(org.state)}
                      onClick={() => {
                        setArchiveError(null);
                        setArchiveTarget(org);
                      }}
                    >
                      {t(($) => $.orgs.archive)}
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
            <DialogTitle>{t(($) => $.orgs.createTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-org-create-name">{t(($) => $.orgs.nameLabel)}</Label>
              <Input
                id="collab-org-create-name"
                aria-label={t(($) => $.orgs.nameLabel)}
                placeholder={t(($) => $.orgs.namePlaceholder)}
                value={createName}
                onChange={(event) => {
                  setCreateName(event.target.value);
                  setCreateNameError(null);
                }}
              />
              <CollabValidation message={createNameError} />
            </div>
            <CollabScopeSelect
              value={createScope}
              onChange={(next) => {
                setCreateScope(next);
                setCreateScopeError(null);
              }}
              tenantId={ctx.tenantId}
              workspaceId={ctx.workspaceId}
              idPrefix="collab-org-create-scope"
            />
            <CollabValidation message={createScopeError} />
            <CollabErrorAlert error={createError} />
          </div>
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setCreateOpen(false)}
              disabled={createOrg.isPending}
            />
            <Button type="button" onClick={() => void submitCreate()} disabled={createOrg.isPending}>
              {createOrg.isPending ? <CollabInlineSpinner /> : null}
              {createOrg.isPending ? t(($) => $.common.creating) : t(($) => $.common.create)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(renameTarget)}
        onOpenChange={(open) => {
          if (!open) setRenameTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.orgs.editTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-org-rename-name">{t(($) => $.orgs.nameLabel)}</Label>
              <Input
                id="collab-org-rename-name"
                aria-label={t(($) => $.orgs.nameLabel)}
                placeholder={t(($) => $.orgs.namePlaceholder)}
                value={renameName}
                onChange={(event) => {
                  setRenameName(event.target.value);
                  setRenameNameError(null);
                }}
              />
              <CollabValidation message={renameNameError} />
            </div>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.orgs.scopeReadonly)}
            </p>
            <CollabErrorAlert error={renameError} />
          </div>
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setRenameTarget(null)}
              disabled={updateOrg.isPending}
            />
            <Button type="button" onClick={() => void submitRename()} disabled={updateOrg.isPending}>
              {updateOrg.isPending ? <CollabInlineSpinner /> : null}
              {updateOrg.isPending ? t(($) => $.common.saving) : t(($) => $.common.save)}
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
            <DialogTitle>{t(($) => $.orgs.archiveTitle)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.orgs.archiveDesc, { name: archiveTarget?.name ?? "" })}
            </DialogDescription>
          </DialogHeader>
          <CollabErrorAlert error={archiveError} />
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setArchiveTarget(null)}
              disabled={archiveOrg.isPending}
            />
            <Button
              type="button"
              variant="destructive"
              onClick={() => void submitArchive()}
              disabled={archiveOrg.isPending}
            >
              {archiveOrg.isPending ? <CollabInlineSpinner /> : null}
              {t(($) => $.orgs.archive)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

export default CollabOrgsPage;
