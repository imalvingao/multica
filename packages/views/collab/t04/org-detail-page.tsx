"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, ArrowLeft, Pencil, Plus, Trash2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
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
import { useWorkspacePaths } from "@multica/core/paths";
import {
  orgMembersQueryOptions,
  orgQueryOptions,
} from "@multica/core/collab/t04/queries";
import {
  useAddOrgMemberMutation,
  useArchiveOrgMutation,
  useRemoveOrgMemberMutation,
  useUpdateOrgMemberMutation,
  useUpdateOrgMutation,
} from "@multica/core/collab/t04/mutations";
import type { CollabOrgMember } from "@multica/core/collab/t04/schema";
import { AppLink, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { OpenCombobox } from "../pickers";
import { useCollabViewContext } from "./context";
import {
  CollabCancelButton,
  CollabEmpty,
  CollabErrorAlert,
  CollabInlineSpinner,
  CollabLoading,
  CollabPageHeader,
  CollabScopeBadge,
  CollabSinglePersonSelect,
  CollabValidation,
  isArchivedState,
  useCollabRoleSuggestions,
} from "./shared";

function parseRank(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return 0;
  const value = Number(trimmed);
  if (!Number.isInteger(value) || value < 0) return null;
  return value;
}

export function CollabOrgDetailPage({ orgId }: { orgId: string }) {
  const { t } = useT("collab_t04");
  const ctx = useCollabViewContext();
  const p = useWorkspacePaths();
  const { push } = useNavigation();

  const orgQuery = useQuery(orgQueryOptions(ctx.queryContext, orgId));
  const org = orgQuery.data?.data;

  const membersQuery = useQuery(
    orgMembersQueryOptions(ctx.queryContext, orgId, undefined, Boolean(org)),
  );
  const members = membersQuery.data?.items ?? [];

  const renameOrg = useUpdateOrgMutation(ctx.queryContext);
  const archiveOrg = useArchiveOrgMutation(ctx.queryContext);
  const addMember = useAddOrgMemberMutation(ctx.queryContext);
  const updateMember = useUpdateOrgMemberMutation(ctx.queryContext);
  const removeMember = useRemoveOrgMemberMutation(ctx.queryContext);

  const displayPerson = React.useCallback(
    (member: CollabOrgMember) =>
      member.name || ctx.personName(member.user_id) || member.email || member.user_id,
    [ctx],
  );

  const [renameOpen, setRenameOpen] = React.useState(false);
  const [renameName, setRenameName] = React.useState("");
  const [renameNameError, setRenameNameError] = React.useState<string | null>(null);
  const [renameError, setRenameError] = React.useState<unknown>(null);

  const [archiveOpen, setArchiveOpen] = React.useState(false);
  const [archiveError, setArchiveError] = React.useState<unknown>(null);

  const [addOpen, setAddOpen] = React.useState(false);
  const [addUser, setAddUser] = React.useState("");
  const [addRole, setAddRole] = React.useState("");
  const [addRank, setAddRank] = React.useState("0");
  const [addPrimary, setAddPrimary] = React.useState(false);
  const [addUserError, setAddUserError] = React.useState<string | null>(null);
  const [addRoleError, setAddRoleError] = React.useState<string | null>(null);
  const [addRankError, setAddRankError] = React.useState<string | null>(null);
  const [addError, setAddError] = React.useState<unknown>(null);

  const [editTarget, setEditTarget] = React.useState<CollabOrgMember | null>(null);
  const [editRole, setEditRole] = React.useState("");
  const [editRank, setEditRank] = React.useState("0");
  const [editPrimary, setEditPrimary] = React.useState(false);
  const [editRankError, setEditRankError] = React.useState<string | null>(null);
  const [editError, setEditError] = React.useState<unknown>(null);

  const [removeTarget, setRemoveTarget] = React.useState<CollabOrgMember | null>(null);
  const [removeError, setRemoveError] = React.useState<unknown>(null);

  const roleSuggestions = useCollabRoleSuggestions(
    ctx,
    org?.scope,
    [addRole, editRole, ...members.map((member) => member.role)],
    Boolean(org),
  );
  const duplicateUserIds = React.useMemo(() => {
    const role = addRole.trim();
    if (!role) return [];
    return members.filter((member) => member.role === role).map((member) => member.user_id);
  }, [addRole, members]);


  const openRename = () => {
    if (!org) return;
    setRenameName(org.name);
    setRenameNameError(null);
    setRenameError(null);
    setRenameOpen(true);
  };

  const submitRename = async () => {
    if (!org) return;
    const name = renameName.trim();
    if (!name) {
      setRenameNameError(t(($) => $.orgDetail.nameRequired));
      return;
    }
    setRenameNameError(null);
    setRenameError(null);
    try {
      await renameOrg.mutateAsync({ id: org.id, rev: org.rev, patch: { name } });
      setRenameOpen(false);
    } catch (error) {
      setRenameError(error);
    }
  };

  const submitArchive = async () => {
    if (!org) return;
    setArchiveError(null);
    try {
      await archiveOrg.mutateAsync({ id: org.id, rev: org.rev });
      setArchiveOpen(false);
      push(p.collabOverview());
    } catch (error) {
      setArchiveError(error);
    }
  };

  const openAdd = () => {
    setAddUser("");
    setAddRole("");
    setAddRank("0");
    setAddPrimary(false);
    setAddUserError(null);
    setAddRoleError(null);
    setAddRankError(null);
    setAddError(null);
    setAddOpen(true);
  };

  const submitAdd = async () => {
    if (!org) return;
    let invalid = false;
    if (!addUser) {
      setAddUserError(t(($) => $.orgDetail.userRequired));
      invalid = true;
    } else {
      setAddUserError(null);
    }
    const role = addRole.trim();
    if (!role) {
      setAddRoleError(t(($) => $.orgDetail.roleRequired));
      invalid = true;
    } else if (members.some((row) => row.user_id === addUser && row.role === role)) {
      setAddRoleError(t(($) => $.orgDetail.roleDupe));
      invalid = true;
    } else {
      setAddRoleError(null);
    }
    const rank = parseRank(addRank);
    if (rank === null) {
      setAddRankError(t(($) => $.orgDetail.rankInvalid));
      invalid = true;
    } else {
      setAddRankError(null);
    }
    if (invalid) return;
    setAddError(null);
    try {
      await addMember.mutateAsync({
        orgId: org.id,
        rev: org.rev,
        input: { user: addUser, role, rank: rank ?? 0, primary: addPrimary },
      });
      toast.success(t(($) => $.orgDetail.memberAdded));
      setAddOpen(false);
    } catch (error) {
      setAddError(error);
    }
  };

  const openEdit = (member: CollabOrgMember) => {
    setEditTarget(member);
    setEditRole(member.role);
    setEditRank(String(member.rank));
    setEditPrimary(member.primary);
    setEditRankError(null);
    setEditError(null);
  };

  const submitEdit = async () => {
    if (!org || !editTarget) return;
    let invalid = false;
    const rank = parseRank(editRank);
    if (rank === null) {
      setEditRankError(t(($) => $.orgDetail.rankInvalid));
      invalid = true;
    } else {
      setEditRankError(null);
    }
    if (invalid) return;
    setEditError(null);
    try {
      await updateMember.mutateAsync({
        orgId: org.id,
        userId: editTarget.user_id,
        rev: org.rev,
        patch: { role: editTarget.role, rank: rank ?? 0, primary: editPrimary },
      });
      toast.success(t(($) => $.orgDetail.memberUpdated));
      setEditTarget(null);
    } catch (error) {
      setEditError(error);
    }
  };

  const submitRemove = async () => {
    if (!org || !removeTarget) return;
    setRemoveError(null);
    try {
      await removeMember.mutateAsync({
        orgId: org.id,
        userId: removeTarget.user_id,
        rev: org.rev,
        role: removeTarget.role,
      });
      toast.success(t(($) => $.orgDetail.memberRemoved));
      setRemoveTarget(null);
    } catch (error) {
      setRemoveError(error);
    }
  };

  const backLink = (
    <AppLink href={p.collabOverview()} className="inline-flex items-center gap-1 hover:underline">
      <ArrowLeft className="size-4" />
      {t(($) => $.common.back)}
    </AppLink>
  );

  if (orgQuery.isLoading) {
    return (
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
        <CollabPageHeader title={t(($) => $.orgDetail.title)} back={backLink} />
        <CollabLoading />
      </div>
    );
  }

  if (orgQuery.error || !org) {
    return (
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
        <CollabPageHeader title={t(($) => $.orgDetail.title)} back={backLink} />
        <CollabErrorAlert
          error={orgQuery.error ?? new Error("NOT_FOUND")}
          onRetry={() => void orgQuery.refetch()}
        />
      </div>
    );
  }

  const archived = isArchivedState(org.state);

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6 p-6">
      <CollabPageHeader
        title={org.name || org.id}
        subtitle={
          <span className="inline-flex flex-wrap items-center gap-2">
            <CollabScopeBadge
              scope={org.scope}
              projectTitle={ctx.projectTitle(org.scope.project_id)}
            />
            {ctx.workspaceName ? <span>{ctx.workspaceName}</span> : null}
          </span>
        }
        back={backLink}
        actions={
          !archived ? (
            <>
              <Button type="button" variant="outline" size="sm" onClick={openRename}>
                <Pencil />
                {t(($) => $.orgs.rename)}
              </Button>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  setArchiveError(null);
                  setArchiveOpen(true);
                }}
              >
                {t(($) => $.orgs.archive)}
              </Button>
            </>
          ) : null
        }
      />

      {archived ? (
        <Alert>
          <AlertCircle />
          <AlertTitle>{t(($) => $.orgs.archived)}</AlertTitle>
          <AlertDescription>{t(($) => $.orgs.archivedNotice)}</AlertDescription>
        </Alert>
      ) : null}

      <section className="flex flex-col gap-3">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="font-heading text-subheading font-semibold">
              {t(($) => $.orgDetail.membersTitle)}
            </h2>
            <p className="mt-1 max-w-2xl text-body text-muted-foreground">
              {t(($) => $.orgDetail.membersSubtitle)}
            </p>
          </div>
          {!archived ? (
            <Button type="button" onClick={openAdd}>
              <Plus />
              {t(($) => $.orgDetail.addMember)}
            </Button>
          ) : null}
        </div>

        {membersQuery.isLoading ? (
          <CollabLoading />
        ) : membersQuery.error ? (
          <CollabErrorAlert
            error={membersQuery.error}
            onRetry={() => void membersQuery.refetch()}
          />
        ) : members.length === 0 ? (
          <CollabEmpty
            title={t(($) => $.orgDetail.emptyMembers)}
            description={t(($) => $.orgDetail.emptyMembersHint)}
          />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(($) => $.orgDetail.memberUser)}</TableHead>
                <TableHead>{t(($) => $.orgDetail.memberRole)}</TableHead>
                <TableHead>{t(($) => $.orgDetail.memberRank)}</TableHead>
                <TableHead>{t(($) => $.common.actions)}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {members.map((member) => (
                <TableRow key={`${member.user_id}:${member.role}`}>
                  <TableCell>
                    <div className="flex flex-wrap items-center gap-2">
                      <div className="flex flex-col">
                        <span className="font-medium">{displayPerson(member)}</span>
                        {member.email ? (
                          <span className="text-caption text-muted-foreground">
                            {member.email}
                          </span>
                        ) : null}
                      </div>
                      {member.primary ? (
                        <Badge variant="category">
                          {t(($) => $.orgDetail.primaryBadge)}
                        </Badge>
                      ) : null}
                    </div>
                  </TableCell>
                  <TableCell>
                    <Badge variant="neutral">{member.role}</Badge>
                  </TableCell>
                  <TableCell>{member.rank}</TableCell>
                  <TableCell>
                    {!archived ? (
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => openEdit(member)}
                        >
                          {t(($) => $.common.edit)}
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => {
                            setRemoveError(null);
                            setRemoveTarget(member);
                          }}
                        >
                          <Trash2 />
                          {t(($) => $.orgDetail.removeMember)}
                        </Button>
                      </div>
                    ) : null}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </section>

      <Dialog
        open={renameOpen}
        onOpenChange={(open) => {
          setRenameOpen(open);
          if (!open) setRenameError(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.orgs.editTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-org-detail-rename">{t(($) => $.orgs.nameLabel)}</Label>
              <Input
                id="collab-org-detail-rename"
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
              onClick={() => setRenameOpen(false)}
              disabled={renameOrg.isPending}
            />
            <Button type="button" onClick={() => void submitRename()} disabled={renameOrg.isPending}>
              {renameOrg.isPending ? <CollabInlineSpinner /> : null}
              {renameOrg.isPending ? t(($) => $.common.saving) : t(($) => $.common.save)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={archiveOpen}
        onOpenChange={(open) => {
          setArchiveOpen(open);
          if (!open) setArchiveError(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.orgs.archiveTitle)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.orgs.archiveDesc, { name: org.name })}
            </DialogDescription>
          </DialogHeader>
          <CollabErrorAlert error={archiveError} />
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setArchiveOpen(false)}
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

      <Dialog
        open={addOpen}
        onOpenChange={(open) => {
          setAddOpen(open);
          if (!open) setAddError(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.orgDetail.addMemberTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-member-add-user">{t(($) => $.orgDetail.memberUser)}</Label>
              <CollabSinglePersonSelect
                id="collab-member-add-user"
                label={t(($) => $.orgDetail.memberUser)}
                value={addUser}
                onChange={(next) => {
                  setAddUser(next);
                  setAddUserError(null);
                }}
                tenantId={ctx.tenantId}
                workspaceId={ctx.workspaceId}
                excludeIds={duplicateUserIds}
              />
              <CollabValidation message={addUserError} />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-member-add-role">{t(($) => $.orgDetail.memberRole)}</Label>
              <OpenCombobox
                id="collab-member-add-role"
                aria-label={t(($) => $.orgDetail.memberRole)}
                value={addRole}
                options={roleSuggestions}
                onChange={(next) => {
                  setAddRole(typeof next === "string" ? next : next[0] ?? "");
                  setAddRoleError(null);
                }}
              />
              <CollabValidation message={addRoleError} />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-member-add-rank">{t(($) => $.orgDetail.memberRank)}</Label>
              <Input
                id="collab-member-add-rank"
                aria-label={t(($) => $.orgDetail.memberRank)}
                type="number"
                min={0}
                value={addRank}
                onChange={(event) => {
                  setAddRank(event.target.value);
                  setAddRankError(null);
                }}
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.orgDetail.memberRankHint)}
              </p>
              <CollabValidation message={addRankError} />
            </div>
            <div className="flex flex-col gap-1">
              <div className="flex items-center gap-2 text-body">
                <Checkbox
                  id="collab-member-add-primary"
                  checked={addPrimary}
                  onCheckedChange={(next) => setAddPrimary(next === true)}
                  aria-label={t(($) => $.orgDetail.memberPrimary)}
                />
                <span>{t(($) => $.orgDetail.memberPrimary)}</span>
              </div>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.orgDetail.memberPrimaryHint)}
              </p>
            </div>
            <CollabErrorAlert error={addError} />
          </div>
          <DialogFooter>
            <CollabCancelButton onClick={() => setAddOpen(false)} disabled={addMember.isPending} />
            <Button type="button" onClick={() => void submitAdd()} disabled={addMember.isPending}>
              {addMember.isPending ? <CollabInlineSpinner /> : null}
              {t(($) => $.orgDetail.addMember)}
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
            <DialogTitle>{t(($) => $.orgDetail.editMemberTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1">
              <span className="text-body text-muted-foreground">
                {t(($) => $.orgDetail.memberUser)}
              </span>
              <span className="font-medium">
                {editTarget ? displayPerson(editTarget) : ""}
              </span>
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-body text-muted-foreground">
                {t(($) => $.orgDetail.memberRole)}
              </span>
              <div>
                <Badge variant="neutral">{editTarget?.role ?? editRole}</Badge>
              </div>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.orgDetail.roleReadonly)}
              </p>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="collab-member-edit-rank">{t(($) => $.orgDetail.memberRank)}</Label>
              <Input
                id="collab-member-edit-rank"
                aria-label={t(($) => $.orgDetail.memberRank)}
                type="number"
                min={0}
                value={editRank}
                onChange={(event) => {
                  setEditRank(event.target.value);
                  setEditRankError(null);
                }}
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.orgDetail.memberRankHint)}
              </p>
              <CollabValidation message={editRankError} />
            </div>
            <div className="flex flex-col gap-1">
              <div className="flex items-center gap-2 text-body">
                <Checkbox
                  id="collab-member-edit-primary"
                  checked={editPrimary}
                  onCheckedChange={(next) => setEditPrimary(next === true)}
                  aria-label={t(($) => $.orgDetail.memberPrimary)}
                />
                <span>{t(($) => $.orgDetail.memberPrimary)}</span>
              </div>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.orgDetail.memberPrimaryHint)}
              </p>
            </div>
            <CollabErrorAlert error={editError} />
          </div>
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setEditTarget(null)}
              disabled={updateMember.isPending}
            />
            <Button
              type="button"
              onClick={() => void submitEdit()}
              disabled={updateMember.isPending}
            >
              {updateMember.isPending ? <CollabInlineSpinner /> : null}
              {updateMember.isPending ? t(($) => $.common.saving) : t(($) => $.common.save)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(removeTarget)}
        onOpenChange={(open) => {
          if (!open) setRemoveTarget(null);
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.orgDetail.removeMemberTitle)}</DialogTitle>
            <DialogDescription>
              {t(($) => $.orgDetail.removeMemberDesc, {
                user: removeTarget ? displayPerson(removeTarget) : "",
                role: removeTarget?.role ?? "",
              })}
            </DialogDescription>
          </DialogHeader>
          <CollabErrorAlert error={removeError} />
          <DialogFooter>
            <CollabCancelButton
              onClick={() => setRemoveTarget(null)}
              disabled={removeMember.isPending}
            />
            <Button
              type="button"
              variant="destructive"
              onClick={() => void submitRemove()}
              disabled={removeMember.isPending}
            >
              {removeMember.isPending ? <CollabInlineSpinner /> : null}
              {removeMember.isPending
                ? t(($) => $.common.removing)
                : t(($) => $.common.remove)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

export default CollabOrgDetailPage;
