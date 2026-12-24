"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Lock, Shield, UserPlus, X } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { projectMembersOptions } from "@multica/core/projects/queries";
import { useProjectAccessMutation } from "@multica/core/projects/access";
import { tenantWorkspaceApi } from "@multica/core/tenant/api";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import type { Project } from "@multica/core/types";
import { memberListOptions } from "@multica/core/workspace/queries";
import { useT } from "../../i18n";
import { useTenantErrorText } from "../../tenant/shared";
import type { AccessConversionPreview as Preview } from "@multica/core/tenant/schema";

/**
 * Members-only project access governance (MUL multi-tenant D6): only listed
 * members can access the project, and nobody can add themselves. Legacy
 * projects keep their original access until an enterprise admin converts
 * them after a preview.
 */
export function ProjectMembersAccessControl({ project }: { project: Project }) {
  const { t } = useT("tenant");
  const [open, setOpen] = useState(false);
  const isLegacy = !!project.legacy_access;
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-auto min-h-7 max-w-full justify-start gap-1.5 px-0 text-caption font-normal hover:bg-transparent dark:hover:bg-transparent"
            aria-label={t(($) => $.workspace.projectAccessTitle)}
          >
            <Lock className="size-3.5 text-muted-foreground" />
            <span className="truncate">
              {isLegacy
                ? t(($) => $.workspace.legacyAccessBadge)
                : t(($) => $.workspace.membersOnlyLabel)}
            </span>
          </Button>
        }
      />
      <DialogContent className="flex max-h-[90%] flex-col sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t(($) => $.workspace.projectMembersTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.workspace.projectMembersDesc)}</DialogDescription>
        </DialogHeader>
        {open ? <ProjectMembersAccessEditor project={project} /> : null}
      </DialogContent>
    </Dialog>
  );
}

function ProjectMembersAccessEditor({ project }: { project: Project }) {
  const { t } = useT("tenant");
  const errorText = useTenantErrorText();
  const wsId = useWorkspaceId();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const workspaceMembers = useQuery(memberListOptions(wsId));
  const projectMembers = useQuery(projectMembersOptions(wsId, project.id));
  const changeAccess = useProjectAccessMutation(wsId, project.id);
  const tenants = useQuery(myTenantsOptions());
  const [selected, setSelected] = useState("");
  const [error, setError] = useState<unknown>(null);
  const [preview, setPreview] = useState<Preview | null>(null);
  const [previewOpen, setPreviewOpen] = useState(false);
  const [busy, setBusy] = useState(false);

  const members = workspaceMembers.data ?? [];
  const role = members.find((member) => member.user_id === userId)?.role ?? null;
  const currentMembers = projectMembers.data?.members ?? [];
  const currentIds = new Set(currentMembers.map((member) => member.user_id));
  const candidates = members.filter(
    (member) => member.user_id !== userId && !currentIds.has(member.user_id),
  );
  const isLegacy = !!project.legacy_access;
  const canManage =
    role === "owner" ||
    role === "admin" ||
    (project.lead_type === "member" && project.lead_id === userId);
  const tenantAdmin = (tenants.data ?? []).some(
    (tenant) => tenant.role === "admin" && tenant.workspace_ids.includes(wsId),
  );

  async function handleAdd() {
    if (!selected) return;
    setError(null);
    try {
      await changeAccess.mutateAsync({ type: "add", userId: selected });
      setSelected("");
    } catch (err) {
      setError(err);
    }
  }

  async function handleRemove(targetId: string) {
    setError(null);
    try {
      await changeAccess.mutateAsync({ type: "remove", userId: targetId });
    } catch (err) {
      setError(err);
    }
  }

  async function handlePreview() {
    setError(null);
    setBusy(true);
    try {
      const data = await tenantWorkspaceApi.previewAccessConversion(wsId, project.id);
      setPreview(data);
      setPreviewOpen(true);
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  async function handleApply() {
    if (!preview?.expected_hash) return;
    setError(null);
    setBusy(true);
    try {
      await tenantWorkspaceApi.applyAccessConversion(wsId, project.id, preview.expected_hash);
      setPreviewOpen(false);
      setPreview(null);
      void projectMembers.refetch();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {isLegacy ? (
          <Alert className="mb-3">
            <Badge variant="warning">{t(($) => $.workspace.legacyAccessBadge)}</Badge>
            <AlertDescription>{t(($) => $.workspace.legacyAccessNote)}</AlertDescription>
          </Alert>
        ) : null}

        {canManage && !isLegacy ? (
          <div className="mb-4 flex flex-col gap-2">
            <p className="flex items-start gap-2 text-caption text-muted-foreground">
              <Shield className="mt-0.5 size-4 shrink-0" />
              {t(($) => $.workspace.selfGrantHint)}
            </p>
            <div className="flex items-center gap-2">
              <Select
                items={candidates.map((member) => ({
                  value: member.user_id,
                  label: member.name || member.email,
                }))}
                value={selected}
                onValueChange={(value) => setSelected(String(value ?? ""))}
              >
                <SelectTrigger className="min-w-0 flex-1">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {candidates.length === 0 ? (
                    <p className="px-2 py-1.5 text-caption text-muted-foreground">
                      {t(($) => $.workspace.noCandidates)}
                    </p>
                  ) : (
                    candidates.map((member) => (
                      <SelectItem key={member.user_id} value={member.user_id}>
                        {member.name || member.email}
                      </SelectItem>
                    ))
                  )}
                </SelectContent>
              </Select>
              <Button
                type="button"
                size="sm"
                disabled={!selected || changeAccess.isPending}
                onClick={() => void handleAdd()}
              >
                <UserPlus className="size-4" />
                {t(($) => $.workspace.addProjectMember)}
              </Button>
            </div>
          </div>
        ) : null}

        <div className="divide-y rounded-lg border">
          {projectMembers.isLoading ? (
            <p className="p-3 text-caption text-muted-foreground">{t(($) => $.common.loading)}</p>
          ) : projectMembers.error ? (
            <p className="p-3 text-caption text-destructive">{errorText(projectMembers.error)}</p>
          ) : currentMembers.length === 0 ? (
            <p className="p-3 text-caption text-muted-foreground">{t(($) => $.common.empty)}</p>
          ) : (
            currentMembers.map((member) => (
              <div key={member.user_id} className="flex items-center gap-3 px-3 py-2.5">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-body">
                    {member.name || member.email}
                    {member.user_id === userId ? (
                      <span className="ml-1.5 text-caption text-muted-foreground">
                        ({t(($) => $.common.unknown)})
                      </span>
                    ) : null}
                  </p>
                  <p className="truncate text-caption text-muted-foreground">{member.email}</p>
                </div>
                {canManage && !isLegacy ? (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-xs"
                    aria-label={t(($) => $.workspace.removeMember)}
                    disabled={changeAccess.isPending}
                    onClick={() => void handleRemove(member.user_id)}
                  >
                    <X />
                  </Button>
                ) : null}
              </div>
            ))
          )}
        </div>

        {isLegacy && tenantAdmin ? (
          <div className="mt-4 flex flex-col gap-2 rounded-lg border border-border p-3">
            <span className="text-label font-medium">
              {t(($) => $.workspace.accessConversionTitle)}
            </span>
            <p className="text-caption text-muted-foreground">
              {t(($) => $.workspace.accessConversionDesc)}
            </p>
            <div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => void handlePreview()}
              >
                {t(($) => $.workspace.previewConversion)}
              </Button>
            </div>
          </div>
        ) : null}

        {error ? (
          <Alert variant="destructive" className="mt-3">
            <AlertDescription>{errorText(error)}</AlertDescription>
          </Alert>
        ) : null}
      </div>

      <Dialog open={previewOpen} onOpenChange={setPreviewOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.workspace.accessConversionTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.workspace.accessConversionDesc)}</DialogDescription>
          </DialogHeader>
          {preview ? (
            <div className="flex flex-col gap-3 text-body">
              {preview.self_grant_blocked ? (
                <Alert variant="destructive">
                  <AlertDescription>{t(($) => $.platform.migration.selfGrantBlocked)}</AlertDescription>
                </Alert>
              ) : null}
              <div>
                <div className="text-label font-medium">
                  {t(($) => $.platform.migration.willAdd)}
                </div>
                <p className="text-caption text-muted-foreground">
                  {preview.will_add.map((member) => member.name || member.email || member.user_id).join(", ") || "—"}
                </p>
              </div>
              <div>
                <div className="text-label font-medium">
                  {t(($) => $.platform.migration.willRemove)}
                </div>
                <p className="text-caption text-muted-foreground">
                  {preview.will_remove.map((member) => member.name || member.email || member.user_id).join(", ") || "—"}
                </p>
              </div>
            </div>
          ) : null}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setPreviewOpen(false)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              type="button"
              disabled={busy || !preview?.expected_hash || preview.self_grant_blocked}
              onClick={() => void handleApply()}
            >
              {t(($) => $.workspace.convertProject)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
