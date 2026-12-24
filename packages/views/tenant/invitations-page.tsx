"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Mail, Plus, Trash2 } from "@multica/ui/icons";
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
import {
  useCreateTenantInvitation,
  useRevokeTenantInvitation,
} from "@multica/core/tenant/mutations";
import { tenantInvitationsOptions } from "@multica/core/tenant/queries";
import type { TenantInvitation } from "@multica/core/tenant/schema";
import { useT } from "../i18n";
import { TenantConsoleShell } from "./shell";
import {
  EmptyBlock,
  ErrorNotice,
  formatDateTime,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  RoleBadge,
  useTenantErrorText,
  useTenantLabel,
} from "./shared";

export function TenantInvitationsPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="invitations">
      {({ isAdmin }) => <InvitationsBody tenantId={tenantId} isAdmin={isAdmin} t={t} />}
    </TenantConsoleShell>
  );
}

function InvitationsBody({
  tenantId,
  isAdmin,
  t,
}: {
  tenantId: string;
  isAdmin: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const label = useTenantLabel();
  const errorText = useTenantErrorText();
  const { data, isLoading, error, refetch } = useQuery({
    ...tenantInvitationsOptions(tenantId),
    enabled: isAdmin,
  });
  const create = useCreateTenantInvitation(tenantId);
  const revoke = useRevokeTenantInvitation(tenantId);
  const [createOpen, setCreateOpen] = React.useState(false);
  const [email, setEmail] = React.useState("");
  const [role, setRole] = React.useState<"admin" | "member">("member");
  const [createError, setCreateError] = React.useState<unknown>(null);
  const [revokeTarget, setRevokeTarget] = React.useState<TenantInvitation | null>(null);
  const [actionError, setActionError] = React.useState<unknown>(null);

  if (!isAdmin) {
    return (
      <EmptyBlock
        title={t(($) => $.tenant.forbiddenTitle)}
        description={t(($) => $.tenant.forbiddenDesc)}
      />
    );
  }

  const items = data ?? [];

  async function handleCreate() {
    setCreateError(null);
    if (!email.trim()) return;
    try {
      await create.mutateAsync({ email: email.trim(), role });
      setCreateOpen(false);
      setEmail("");
      setRole("member");
      toast.success(t(($) => $.tenant.sendInvitation));
    } catch (err) {
      setCreateError(err);
    }
  }

  async function handleRevoke() {
    if (!revokeTarget) return;
    setActionError(null);
    try {
      await revoke.mutateAsync(revokeTarget.id);
      setRevokeTarget(null);
      toast.success(t(($) => $.tenant.revokeInvitation));
    } catch (err) {
      setActionError(err);
    }
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.invitationsTitle)}
        subtitle={t(($) => $.tenant.invitationsSubtitle)}
        actions={
          <Button size="sm" onClick={() => setCreateOpen(true)}>
            <Plus className="size-4" />
            {t(($) => $.tenant.createInvitation)}
          </Button>
        }
      />
      {actionError ? <ErrorNotice error={actionError} /> : null}
      {isLoading ? (
        <LoadingBlock />
      ) : error ? (
        <ErrorNotice error={error} onRetry={() => void refetch()} />
      ) : items.length === 0 ? (
        <EmptyBlock title={t(($) => $.tenant.invitationsEmpty)} />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.tenant.invitationEmail)}</TableHead>
              <TableHead>{t(($) => $.tenant.invitationRole)}</TableHead>
              <TableHead>{t(($) => $.common.status)}</TableHead>
              <TableHead>{t(($) => $.tenant.expiresAt)}</TableHead>
              <TableHead>{t(($) => $.common.actions)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((invitation) => (
              <TableRow key={invitation.id}>
                <TableCell className="font-medium">{invitation.invitee_email || "—"}</TableCell>
                <TableCell>
                  <RoleBadge role={invitation.role} />
                </TableCell>
                <TableCell>{label(`status.invitation.${invitation.status}`)}</TableCell>
                <TableCell className="text-caption text-muted-foreground">
                  {formatDateTime(invitation.expires_at)}
                </TableCell>
                <TableCell>
                  {invitation.status === "pending" ? (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => setRevokeTarget(invitation)}
                    >
                      <Trash2 className="size-4" />
                      {t(($) => $.tenant.revokeInvitation)}
                    </Button>
                  ) : (
                    "—"
                  )}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.tenant.createInvitation)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="tenant-invite-email">{t(($) => $.tenant.invitationEmail)}</Label>
              <Input
                id="tenant-invite-email"
                type="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                // eslint-disable-next-line no-restricted-syntax -- example email placeholder, not user-facing copy
                placeholder="name@company.com"
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label>{t(($) => $.tenant.invitationRole)}</Label>
              <Select
                items={[
                  { value: "member", label: t(($) => $.roles.member) },
                  { value: "admin", label: t(($) => $.roles.admin) },
                ]}
                value={role}
                onValueChange={(value) =>
                  setRole(String(value) === "admin" ? "admin" : "member")
                }
              >
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="member">{t(($) => $.roles.member)}</SelectItem>
                  <SelectItem value="admin">{t(($) => $.roles.admin)}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            {createError ? (
              <p className="text-caption text-destructive">{errorText(createError)}</p>
            ) : null}
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setCreateOpen(false)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              onClick={() => void handleCreate()}
              disabled={!email.trim() || create.isPending}
            >
              {create.isPending ? <InlineSpinner /> : <Mail className="size-4" />}
              {t(($) => $.tenant.sendInvitation)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={!!revokeTarget}
        onOpenChange={(open) => !open && setRevokeTarget(null)}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.tenant.revokeTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.tenant.revokeDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRevokeTarget(null)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => void handleRevoke()}
              disabled={revoke.isPending}
            >
              {revoke.isPending ? <InlineSpinner /> : null}
              {t(($) => $.tenant.revokeInvitation)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
