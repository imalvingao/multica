"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Check, Plus, Send, X } from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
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
import { Textarea } from "@multica/ui/components/ui/textarea";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@multica/ui/components/ui/table";
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import {
  useApproveJoinRequest,
  useCreateJoinRequest,
  useCreateTenantWorkspace,
  useRejectJoinRequest,
} from "@multica/core/tenant/mutations";
import {
  tenantWorkspacesOptions,
  workspaceJoinRequestsOptions,
} from "@multica/core/tenant/queries";
import type { TenantWorkspaceSummary } from "@multica/core/tenant/schema";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { TenantConsoleShell } from "./shell";
import {
  EmptyBlock,
  ErrorNotice,
  formatDateTime,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  useTenantErrorText,
} from "./shared";

export function TenantWorkspacesPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="workspaces">
      {({ isAdmin, isActive }) => (
        <WorkspacesBody tenantId={tenantId} isAdmin={isAdmin} isActive={isActive} t={t} />
      )}
    </TenantConsoleShell>
  );
}

function WorkspacesBody({
  tenantId,
  isAdmin,
  isActive,
  t,
}: {
  tenantId: string;
  isAdmin: boolean;
  isActive: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const { data, isLoading, error, refetch } = useQuery(tenantWorkspacesOptions(tenantId));
  const create = useCreateTenantWorkspace(tenantId);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [name, setName] = React.useState("");
  const [slug, setSlug] = React.useState("");
  const [createError, setCreateError] = React.useState<unknown>(null);
  const [joinTarget, setJoinTarget] = React.useState<TenantWorkspaceSummary | null>(null);
  const [requestsTarget, setRequestsTarget] = React.useState<TenantWorkspaceSummary | null>(null);

  const items = data ?? [];

  async function handleCreate() {
    setCreateError(null);
    if (!name.trim()) return;
    try {
      await create.mutateAsync({
        name: name.trim(),
        slug: slug.trim() || undefined,
      });
      setCreateOpen(false);
      setName("");
      setSlug("");
      toast.success(t(($) => $.common.create));
    } catch (err) {
      setCreateError(err);
    }
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.workspacesTitle)}
        subtitle={t(($) => $.tenant.workspacesSubtitle)}
        actions={
          isAdmin ? (
            <Button size="sm" disabled={!isActive} onClick={() => setCreateOpen(true)}>
              <Plus className="size-4" />
              {t(($) => $.tenant.createWorkspace)}
            </Button>
          ) : undefined
        }
      />
      {!isAdmin ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.tenant.joinedOnlyNotice)}</p>
      ) : null}
      {isLoading ? (
        <LoadingBlock />
      ) : error ? (
        <ErrorNotice error={error} onRetry={() => void refetch()} />
      ) : items.length === 0 ? (
        <EmptyBlock title={t(($) => $.tenant.workspacesEmpty)} />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.common.name)}</TableHead>
              <TableHead>{t(($) => $.tenant.workspaceSlug)}</TableHead>
              {isAdmin ? <TableHead>{t(($) => $.tenant.memberCount)}</TableHead> : null}
              <TableHead>{t(($) => $.common.role)}</TableHead>
              <TableHead>{t(($) => $.platform.tenants.colCreated)}</TableHead>
              <TableHead>{t(($) => $.common.actions)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((ws) => {
              const joined = !!ws.role;
              const pending = ws.join_state === "pending";
              return (
                <TableRow key={ws.id}>
                  <TableCell className="font-medium">{ws.name || ws.id}</TableCell>
                  <TableCell className="font-mono text-caption">{ws.slug || "—"}</TableCell>
                  {isAdmin ? <TableCell>{ws.member_count}</TableCell> : null}
                  <TableCell>
                    {ws.role ? (
                      <Badge variant="info">{ws.role}</Badge>
                    ) : ws.join_state ? (
                      <Badge variant="neutral">{ws.join_state}</Badge>
                    ) : (
                      "—"
                    )}
                  </TableCell>
                  <TableCell className="text-caption text-muted-foreground">
                    {formatDateTime(ws.created_at)}
                  </TableCell>
                  <TableCell>
                    <div className="flex flex-wrap items-center gap-2">
                      {joined ? (
                        <Button
                          variant="outline"
                          size="sm"
                          render={<AppLink href={paths.workspace(ws.slug).issues()} />}
                          nativeButton={false}
                        >
                          {t(($) => $.tenant.openWorkspace)}
                        </Button>
                      ) : pending ? (
                        <Badge variant="warning">{t(($) => $.tenant.pendingJoin)}</Badge>
                      ) : isActive && ws.slug ? (
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => setJoinTarget(ws)}
                        >
                          <Send className="size-4" />
                          {t(($) => $.tenant.requestJoin)}
                        </Button>
                      ) : null}
                      {isAdmin && ws.slug ? (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => setRequestsTarget(ws)}
                        >
                          {t(($) => $.workspace.joinRequestsSection)}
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

      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.tenant.createWorkspace)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="tenant-ws-name">{t(($) => $.tenant.workspaceName)}</Label>
              <Input
                id="tenant-ws-name"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="tenant-ws-slug">{t(($) => $.tenant.workspaceSlug)}</Label>
              <Input
                id="tenant-ws-slug"
                value={slug}
                onChange={(e) => setSlug(e.target.value)}
                // eslint-disable-next-line no-restricted-syntax -- example slug placeholder, not user-facing copy
                placeholder="my-team"
              />
              <p className="text-caption text-muted-foreground">
                {t(($) => $.tenant.workspaceSlugHint)}
              </p>
            </div>
            {createError ? (
              <ErrorNotice error={createError} />
            ) : null}
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setCreateOpen(false)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button onClick={() => void handleCreate()} disabled={!name.trim() || create.isPending}>
              {create.isPending ? <InlineSpinner /> : null}
              {t(($) => $.common.create)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {joinTarget ? (
        <JoinRequestDialog
          workspace={joinTarget}
          open={!!joinTarget}
          onOpenChange={(open) => !open && setJoinTarget(null)}
        />
      ) : null}
      {requestsTarget ? (
        <JoinRequestsDialog
          workspace={requestsTarget}
          open={!!requestsTarget}
          onOpenChange={(open) => !open && setRequestsTarget(null)}
        />
      ) : null}
    </>
  );
}

function JoinRequestDialog({
  workspace,
  open,
  onOpenChange,
}: {
  workspace: TenantWorkspaceSummary;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("tenant");
  const create = useCreateJoinRequest(workspace.id);
  const [message, setMessage] = React.useState("");
  const [error, setError] = React.useState<unknown>(null);

  async function handleSend() {
    setError(null);
    try {
      await create.mutateAsync(message.trim() || undefined);
      toast.success(t(($) => $.workspace.joinRequestSent));
      onOpenChange(false);
      setMessage("");
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.requestJoinTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.tenant.requestJoinDesc)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="join-request-message">{t(($) => $.tenant.joinMessage)}</Label>
          <Textarea
            id="join-request-message"
            value={message}
            onChange={(e) => setMessage(e.target.value)}
            placeholder={t(($) => $.workspace.joinMessagePlaceholder)}
          />
        </div>
        {error ? <ErrorNotice error={error} /> : null}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={() => void handleSend()} disabled={create.isPending}>
            {create.isPending ? <InlineSpinner /> : <Send className="size-4" />}
            {t(($) => $.tenant.requestJoin)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function JoinRequestsPanel({ workspaceId }: { workspaceId: string }) {
  const { t } = useT("tenant");
  const currentUserId = useAuthStore((s) => s.user?.id ?? "");
  const errorText = useTenantErrorText();
  const { data, isLoading, error, refetch } = useQuery(
    workspaceJoinRequestsOptions(workspaceId),
  );
  const approve = useApproveJoinRequest(workspaceId);
  const reject = useRejectJoinRequest(workspaceId);
  const [actionError, setActionError] = React.useState<unknown>(null);
  const items = (data ?? []).filter((item) => item.status === "pending");

  async function decide(id: string, approved: boolean) {
    setActionError(null);
    try {
      if (approved) await approve.mutateAsync(id);
      else await reject.mutateAsync(id);
    } catch (err) {
      setActionError(err);
    }
  }

  if (isLoading) return <LoadingBlock />;
  if (error) return <ErrorNotice error={error} onRetry={() => void refetch()} />;
  return (
    <div className="flex flex-col gap-3">
      {actionError ? (
        <p className="text-caption text-destructive">{errorText(actionError)}</p>
      ) : null}
      {items.length === 0 ? (
        <EmptyBlock title={t(($) => $.tenant.joinRequestsEmpty)} />
      ) : (
        items.map((item) => {
          const self = item.user_id === currentUserId;
          return (
            <div
              key={item.id}
              className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-3"
            >
              <div className="flex flex-col gap-0.5">
                <span className="text-body font-medium">{item.name || item.user_id}</span>
                <span className="text-caption text-muted-foreground">{item.email}</span>
                {item.message ? (
                  <span className="text-caption">{item.message}</span>
                ) : null}
              </div>
              <div className="flex items-center gap-2">
                <Button
                  size="sm"
                  disabled={self || approve.isPending}
                  onClick={() => void decide(item.id, true)}
                >
                  <Check className="size-4" />
                  {t(($) => $.tenant.approve)}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={reject.isPending}
                  onClick={() => void decide(item.id, false)}
                >
                  <X className="size-4" />
                  {t(($) => $.tenant.reject)}
                </Button>
              </div>
            </div>
          );
        })
      )}
    </div>
  );
}

function JoinRequestsDialog({
  workspace,
  open,
  onOpenChange,
}: {
  workspace: TenantWorkspaceSummary;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("tenant");
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {t(($) => $.tenant.joinRequestsTitle)} — {workspace.name}
          </DialogTitle>
          <DialogDescription>{t(($) => $.tenant.joinRequestsDesc)}</DialogDescription>
        </DialogHeader>
        <JoinRequestsPanel workspaceId={workspace.id} />
      </DialogContent>
    </Dialog>
  );
}
