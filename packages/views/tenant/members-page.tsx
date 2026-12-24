"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { LogOut, Shield, Trash2, UserPlus } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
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
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import {
  useAdminTransfer,
  useLeaveTenant,
  useRemoveTenantMember,
  useResolveMigrationConflicts,
  useUpdateTenantMember,
} from "@multica/core/tenant/mutations";
import {
  tenantMembersOptions,
  tenantMigrationReportOptions,
} from "@multica/core/tenant/queries";
import type { TenantMember } from "@multica/core/tenant/schema";
import { useNavigation } from "../navigation";
import { useT } from "../i18n";
import { TenantConsoleShell } from "./shell";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  RoleBadge,
  useTenantErrorText,
} from "./shared";

export function TenantMembersPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="members">
      {({ isAdmin }) => <MembersBody tenantId={tenantId} isAdmin={isAdmin} t={t} />}
    </TenantConsoleShell>
  );
}

function MembersBody({
  tenantId,
  isAdmin,
  t,
}: {
  tenantId: string;
  isAdmin: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const currentUserId = useAuthStore((s) => s.user?.id ?? "");
  const { push } = useNavigation();
  const [includeRestricted, setIncludeRestricted] = React.useState(false);
  const [roleError, setRoleError] = React.useState<unknown>(null);
  const members = useQuery(tenantMembersOptions(tenantId, includeRestricted));
  const report = useQuery({
    ...tenantMigrationReportOptions(tenantId),
    enabled: isAdmin && includeRestricted,
  });
  const updateMember = useUpdateTenantMember(tenantId);
  const removeMember = useRemoveTenantMember(tenantId);
  const resolveConflicts = useResolveMigrationConflicts(tenantId);
  const [removeTarget, setRemoveTarget] = React.useState<TenantMember | null>(null);
  const [transferOpen, setTransferOpen] = React.useState(false);
  const [leaveOpen, setLeaveOpen] = React.useState(false);

  if (!isAdmin) {
    return (
      <EmptyBlock
        title={t(($) => $.tenant.forbiddenTitle)}
        description={t(($) => $.tenant.forbiddenDesc)}
      />
    );
  }

  const items = members.data?.items ?? [];
  const restricted = members.data?.restricted_items ?? [];
  const pendingConflicts = (report.data?.conflicts ?? []).filter(
    (conflict) => conflict.type === "guest_membership" && conflict.status !== "resolved",
  );

  async function handleRoleChange(member: TenantMember, role: "admin" | "member") {
    setRoleError(null);
    try {
      await updateMember.mutateAsync({ userId: member.user_id, role });
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setRoleError(err);
    }
  }

  async function handleRemove() {
    if (!removeTarget) return;
    try {
      await removeMember.mutateAsync(removeTarget.user_id);
      setRemoveTarget(null);
      toast.success(t(($) => $.tenant.removeMember));
    } catch (err) {
      setRoleError(err);
    }
  }

  async function handleRestrictedDecision(member: TenantMember, decision: "promote_member" | "keep_guest") {
    const conflict = pendingConflicts.find((item) => item.user_id === member.user_id);
    if (!conflict) {
      setRoleError(new Error(t(($) => $.tenant.restrictedDesc)));
      return;
    }
    setRoleError(null);
    try {
      await resolveConflicts.mutateAsync([
        { conflict_id: conflict.id, decision, expected_hash: conflict.hash },
      ]);
      setIncludeRestricted(true);
      toast.success(t(($) => $.platform.migration.resolveSuccess));
    } catch (err) {
      setRoleError(err);
    }
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.membersTitle)}
        subtitle={t(($) => $.tenant.membersSubtitle)}
        actions={
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" onClick={() => setTransferOpen(true)}>
              <Shield className="size-4" />
              {t(($) => $.tenant.transferAdmin)}
            </Button>
            <Button variant="outline" size="sm" onClick={() => setLeaveOpen(true)}>
              <LogOut className="size-4" />
              {t(($) => $.tenant.leave)}
            </Button>
          </div>
        }
      />
      {roleError ? <ErrorNotice error={roleError} /> : null}
      <label className="inline-flex w-fit items-center gap-2 text-body">
        <Checkbox
          checked={includeRestricted}
          onCheckedChange={(checked) => setIncludeRestricted(checked === true)}
          aria-label={t(($) => $.tenant.includeRestricted)}
        />
        {t(($) => $.tenant.includeRestricted)}
      </label>
      {members.isLoading ? (
        <LoadingBlock />
      ) : members.error ? (
        <ErrorNotice error={members.error} onRetry={() => void members.refetch()} />
      ) : items.length === 0 ? (
        <EmptyBlock title={t(($) => $.common.empty)} />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t(($) => $.common.name)}</TableHead>
              <TableHead>{t(($) => $.common.email)}</TableHead>
              <TableHead>{t(($) => $.common.role)}</TableHead>
              <TableHead>{t(($) => $.tenant.department)}</TableHead>
              <TableHead>{t(($) => $.tenant.jobTitle)}</TableHead>
              <TableHead>{t(($) => $.common.actions)}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((member) => {
              const self = member.user_id === currentUserId;
              return (
                <TableRow key={member.user_id}>
                  <TableCell className="font-medium">{member.name || "—"}</TableCell>
                  <TableCell className="text-caption">{member.email || "—"}</TableCell>
                  <TableCell>
                    <RoleBadge role={member.role} />
                  </TableCell>
                  <TableCell>{member.department || "—"}</TableCell>
                  <TableCell>{member.title || "—"}</TableCell>
                  <TableCell>
                    <div className="flex flex-wrap items-center gap-2">
                      <Select
                        items={[
                          { value: "admin", label: t(($) => $.roles.admin) },
                          { value: "member", label: t(($) => $.roles.member) },
                        ]}
                        value={member.role === "admin" ? "admin" : "member"}
                        onValueChange={(value) =>
                          void handleRoleChange(
                            member,
                            String(value) === "admin" ? "admin" : "member",
                          )
                        }
                        disabled={updateMember.isPending}
                      >
                        <SelectTrigger className="w-36" aria-label={t(($) => $.tenant.changeRole)}>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="admin">{t(($) => $.roles.admin)}</SelectItem>
                          <SelectItem value="member">{t(($) => $.roles.member)}</SelectItem>
                        </SelectContent>
                      </Select>
                      {!self ? (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => setRemoveTarget(member)}
                          aria-label={t(($) => $.tenant.removeMember)}
                        >
                          <Trash2 className="size-4" />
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

      {includeRestricted ? (
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.tenant.restrictedTitle)}</CardTitle>
            <CardDescription>{t(($) => $.tenant.restrictedDesc)}</CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            {restricted.length === 0 ? (
              <p className="text-body text-muted-foreground">{t(($) => $.common.empty)}</p>
            ) : (
              restricted.map((member) => {
                const conflict = pendingConflicts.find(
                  (item) => item.user_id === member.user_id,
                );
                const self = member.user_id === currentUserId;
                return (
                  <div
                    key={member.user_id}
                    className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-border p-3"
                  >
                    <div className="flex flex-col gap-0.5">
                      <span className="text-body font-medium">{member.name || member.user_id}</span>
                      <span className="text-caption text-muted-foreground">
                        {member.email || "—"}
                      </span>
                    </div>
                    <div className="flex items-center gap-2">
                      <Badge variant="warning">{t(($) => $.roles.restricted)}</Badge>
                      <Button
                        size="sm"
                        disabled={!conflict || self || resolveConflicts.isPending}
                        onClick={() => void handleRestrictedDecision(member, "promote_member")}
                      >
                        <UserPlus className="size-4" />
                        {t(($) => $.tenant.promote)}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={!conflict || self || resolveConflicts.isPending}
                        onClick={() => void handleRestrictedDecision(member, "keep_guest")}
                      >
                        {t(($) => $.tenant.keepGuest)}
                      </Button>
                    </div>
                  </div>
                );
              })
            )}
            <p className="text-caption text-muted-foreground">{t(($) => $.tenant.selfGrantNote)}</p>
          </CardContent>
        </Card>
      ) : null}

      <Dialog open={!!removeTarget} onOpenChange={(open) => !open && setRemoveTarget(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.tenant.removeTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.tenant.removeDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoveTarget(null)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => void handleRemove()}
              disabled={removeMember.isPending}
            >
              {removeMember.isPending ? <InlineSpinner /> : null}
              {t(($) => $.tenant.removeMember)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <TransferAdminDialog
        tenantId={tenantId}
        members={items.filter((member) => member.user_id !== currentUserId)}
        open={transferOpen}
        onOpenChange={setTransferOpen}
        onError={setRoleError}
      />

      <LeaveDialog
        tenantId={tenantId}
        open={leaveOpen}
        onOpenChange={setLeaveOpen}
        onDone={() => push(paths.tenants())}
      />
    </>
  );
}

function TransferAdminDialog({
  tenantId,
  members,
  open,
  onOpenChange,
  onError,
}: {
  tenantId: string;
  members: TenantMember[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onError: (error: unknown) => void;
}) {
  const { t } = useT("tenant");
  const transfer = useAdminTransfer(tenantId);
  const [target, setTarget] = React.useState("");
  const [demoteSelf, setDemoteSelf] = React.useState(false);

  async function handleSubmit() {
    if (!target) return;
    try {
      await transfer.mutateAsync({ user_id: target, demote_self: demoteSelf });
      onOpenChange(false);
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      onError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.transferTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.tenant.transferDesc)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label>{t(($) => $.tenant.selectMember)}</Label>
            <Select
              items={members.map((member) => ({
                value: member.user_id,
                label: member.name || member.email || member.user_id,
              }))}
              value={target}
              onValueChange={(value) => setTarget(String(value ?? ""))}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {members.length === 0 ? (
                  <p className="px-2 py-1.5 text-caption text-muted-foreground">
                    {t(($) => $.workspace.noCandidates)}
                  </p>
                ) : (
                  members.map((member) => (
                    <SelectItem key={member.user_id} value={member.user_id}>
                      {member.name || member.email || member.user_id}
                    </SelectItem>
                  ))
                )}
              </SelectContent>
            </Select>
          </div>
          <label className="inline-flex items-center gap-2 text-body">
            <Checkbox
              checked={demoteSelf}
              onCheckedChange={(checked) => setDemoteSelf(checked === true)}
              aria-label={t(($) => $.tenant.demoteSelf)}
            />
            {t(($) => $.tenant.demoteSelf)}
          </label>
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={() => void handleSubmit()} disabled={!target || transfer.isPending}>
            {transfer.isPending ? <InlineSpinner /> : null}
            {t(($) => $.common.confirm)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function LeaveDialog({
  tenantId,
  open,
  onOpenChange,
  onDone,
}: {
  tenantId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDone: () => void;
}) {
  const { t } = useT("tenant");
  const errorText = useTenantErrorText();
  const leave = useLeaveTenant(tenantId);
  const [error, setError] = React.useState<unknown>(null);

  async function handleLeave() {
    setError(null);
    try {
      await leave.mutateAsync();
      onOpenChange(false);
      onDone();
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.tenant.leaveTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.tenant.leaveDesc)}</DialogDescription>
        </DialogHeader>
        <Alert>
          <AlertDescription>{t(($) => $.workspace.offboardingNote)}</AlertDescription>
        </Alert>
        {error ? (
          <Alert variant="destructive">
            <AlertDescription>{errorText(error)}</AlertDescription>
          </Alert>
        ) : null}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button variant="destructive" onClick={() => void handleLeave()} disabled={leave.isPending}>
            {leave.isPending ? <InlineSpinner /> : null}
            {t(($) => $.tenant.leave)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
