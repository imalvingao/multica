"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Ban, KeyRound, Play, RotateCcw, Trash2, UserPlus } from "@multica/ui/icons";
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
import { ApiError } from "@multica/core/api/errors";
import { paths } from "@multica/core/paths";
import {
  platformMigrationReportOptions,
  platformTenantOptions,
} from "@multica/core/tenant/queries";
import {
  useAssignPlatformAdmin,
  usePlatformTenantStatusAction,
  useRevokePlatformAdmin,
  useUpdatePlatformTenant,
} from "@multica/core/tenant/mutations";
import type { PlatformTenantAdmin } from "@multica/core/tenant/schema";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { MigrationConflictsPanel } from "../tenant/migration-conflicts";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  TenantStatusBadge,
  formatDateTime,
  useTenantErrorText,
} from "../tenant/shared";
import { PlatformGate, PlatformShell } from "./shared";

function RenameDialog({
  tenantId,
  currentName,
  open,
  onOpenChange,
}: {
  tenantId: string;
  currentName: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("tenant");
  const update = useUpdatePlatformTenant(tenantId);
  const [name, setName] = React.useState(currentName);
  const [error, setError] = React.useState<unknown>(null);
  React.useEffect(() => {
    if (open) {
      setName(currentName);
      setError(null);
    }
  }, [open, currentName]);

  async function handleSave() {
    setError(null);
    try {
      await update.mutateAsync({ name: name.trim() });
      onOpenChange(false);
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.platform.tenants.editName)}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="platform-rename">{t(($) => $.platform.tenants.name)}</Label>
          <Input id="platform-rename" value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        {error ? <ErrorNotice error={error} /> : null}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={handleSave} disabled={!name.trim() || update.isPending}>
            {update.isPending ? <InlineSpinner /> : null}
            {t(($) => $.platform.tenants.saveName)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function AssignAdminDialog({
  tenantId,
  open,
  onOpenChange,
}: {
  tenantId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("tenant");
  const assign = useAssignPlatformAdmin(tenantId);
  const [mode, setMode] = React.useState<"email" | "user_id">("email");
  const [value, setValue] = React.useState("");
  const [activate, setActivate] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);

  React.useEffect(() => {
    if (open) {
      setMode("email");
      setValue("");
      setActivate(false);
      setError(null);
    }
  }, [open]);

  async function handleAssign() {
    setError(null);
    try {
      await assign.mutateAsync({
        ...(mode === "email" ? { email: value.trim() } : { user_id: value.trim() }),
        activate,
      });
      onOpenChange(false);
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.platform.tenantDetail.assignTitle)}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label>{t(($) => $.common.role)}</Label>
            <Select
              items={[
                { value: "email", label: t(($) => $.platform.tenantDetail.assignByEmail) },
                { value: "user_id", label: t(($) => $.platform.tenantDetail.assignByUserId) },
              ]}
              value={mode}
              onValueChange={(v) => setMode(String(v) as "email" | "user_id")}
            >
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="email">{t(($) => $.platform.tenantDetail.assignByEmail)}</SelectItem>
                <SelectItem value="user_id">{t(($) => $.platform.tenantDetail.assignByUserId)}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-assign-value">
              {mode === "email" ? t(($) => $.common.email) : t(($) => $.platform.tenantDetail.assignByUserId)}
            </Label>
            <Input
              id="platform-assign-value"
              type={mode === "email" ? "email" : "text"}
              value={value}
              onChange={(e) => setValue(e.target.value)}
            />
          </div>
          <label className="flex items-center gap-2 text-body">
            <Checkbox
              checked={activate}
              onCheckedChange={(checked) => setActivate(checked === true)}
              aria-label={t(($) => $.platform.tenantDetail.activateOnAssign)}
            />
            <span>{t(($) => $.platform.tenantDetail.activateOnAssign)}</span>
          </label>
          {error ? <ErrorNotice error={error} /> : null}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={handleAssign} disabled={!value.trim() || assign.isPending}>
            {assign.isPending ? <InlineSpinner /> : null}
            {t(($) => $.platform.tenantDetail.assignAdmin)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function PlatformTenantDetailPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  const errorText = useTenantErrorText();
  const { data, isLoading, error, refetch } = useQuery(platformTenantOptions(tenantId));
  const migrationQuery = useQuery(platformMigrationReportOptions(tenantId));
  const statusAction = usePlatformTenantStatusAction(tenantId);
  const revoke = useRevokePlatformAdmin(tenantId);
  const [renameOpen, setRenameOpen] = React.useState(false);
  const [assignOpen, setAssignOpen] = React.useState(false);
  const [suspendOpen, setSuspendOpen] = React.useState(false);
  const [suspendReason, setSuspendReason] = React.useState("");
  const [revokeTarget, setRevokeTarget] = React.useState<PlatformTenantAdmin | null>(null);
  const [actionError, setActionError] = React.useState<unknown>(null);

  const back = (
    <AppLink href={paths.platformTenants()} className="inline-flex items-center gap-1 hover:underline">
      <ArrowLeft className="size-3.5" />
      {t(($) => $.platform.content.backToTenants)}
    </AppLink>
  );

  if (isLoading) {
    return (
      <PlatformGate>
        <PlatformShell section="tenants">
          <LoadingBlock />
        </PlatformShell>
      </PlatformGate>
    );
  }

  if (error) {
    const notFound = error instanceof ApiError && error.status === 404;
    return (
      <PlatformGate>
        <PlatformShell section="tenants">
          <div className="flex flex-col gap-4">
            {back}
            {notFound ? (
              <EmptyBlock
                title={t(($) => $.platform.tenantDetail.notFoundTitle)}
                description={t(($) => $.platform.tenantDetail.notFoundDesc)}
              />
            ) : (
              <ErrorNotice error={error} onRetry={() => void refetch()} />
            )}
          </div>
        </PlatformShell>
      </PlatformGate>
    );
  }

  if (!data) return null;
  // The detail contract exposes administrators rather than a precomputed
  // flag; activate/resume are allowed once at least one active admin exists.
  const readyToActivate =
    data.ready_to_activate || data.admins.some((admin) => admin.status === "active");

  async function runStatus(action: "activate" | "suspend" | "resume", reason?: string) {
    setActionError(null);
    try {
      await statusAction.mutateAsync({ action, reason });
      setSuspendOpen(false);
      setSuspendReason("");
    } catch (err) {
      setActionError(err);
    }
  }

  async function handleRevoke() {
    if (!revokeTarget) return;
    setActionError(null);
    try {
      await revoke.mutateAsync(revokeTarget.user_id);
      setRevokeTarget(null);
    } catch (err) {
      setActionError(err);
    }
  }

  return (
    <PlatformGate>
      <PlatformShell section="tenants">
        <PageHeader
          back={back}
          title={data.name || tenantId}
          subtitle={`${t(($) => $.tenant.tenantId)}: ${data.id}`}
          actions={
            <>
              <Button variant="outline" size="sm" onClick={() => setRenameOpen(true)}>
                {t(($) => $.platform.tenants.editName)}
              </Button>
              <Button
                size="sm"
                variant="outline"
                render={<AppLink href={paths.platformContent(tenantId)} />}
                nativeButton={false}
              >
                {t(($) => $.platform.tenantDetail.content)}
              </Button>
              <Button
                size="sm"
                variant="outline"
                render={<AppLink href={`${paths.platformAudit()}?tenant_id=${encodeURIComponent(tenantId)}`} />}
                nativeButton={false}
              >
                {t(($) => $.platform.tenantDetail.audit)}
              </Button>
            </>
          }
        />

        {actionError ? (
          <Alert variant="destructive">
            <AlertDescription>{errorText(actionError)}</AlertDescription>
          </Alert>
        ) : null}

        <div className="grid gap-4 md:grid-cols-2">
          <Card>
            <CardHeader>
              <CardTitle className="flex flex-wrap items-center gap-2">
                {t(($) => $.platform.tenantDetail.statusActions)}
                <TenantStatusBadge status={data.status} />
              </CardTitle>
              <CardDescription>
                {data.contact_name || data.contact_email
                  ? `${data.contact_name ?? ""} ${data.contact_email ?? ""}`.trim()
                  : undefined}
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              {data.status === "suspended" && data.suspend_reason ? (
                <p className="text-body text-muted-foreground">{data.suspend_reason ? String(data.suspend_reason) : null}</p>
              ) : null}
              <dl className="grid grid-cols-2 gap-2 text-body">
                <div>
                  <dt className="text-caption text-muted-foreground">{t(($) => $.tenant.memberCount)}</dt>
                  <dd>{data.usage.members}</dd>
                </div>
                <div>
                  <dt className="text-caption text-muted-foreground">{t(($) => $.tenant.workspaceCount)}</dt>
                  <dd>{data.usage.workspaces}</dd>
                </div>
                <div>
                  <dt className="text-caption text-muted-foreground">{t(($) => $.scope.project)}</dt>
                  <dd>{data.usage.projects}</dd>
                </div>
                <div>
                  <dt className="text-caption text-muted-foreground">{t(($) => $.nav.agents)}</dt>
                  <dd>{data.usage.agents}</dd>
                </div>
              </dl>
              <div className="flex flex-wrap gap-2">
                {data.status === "suspended" ? (
                  <Button
                    size="sm"
                    onClick={() => void runStatus("resume")}
                    disabled={statusAction.isPending || !readyToActivate}
                    title={
                      readyToActivate
                        ? undefined
                        : t(($) => $.platform.tenantDetail.activateDesc)
                    }
                  >
                    <RotateCcw />
                    {t(($) => $.platform.tenantDetail.resume)}
                  </Button>
                ) : (
                  <>
                    {data.status !== "active" ? (
                      <Button
                        size="sm"
                        onClick={() => void runStatus("activate")}
                        disabled={statusAction.isPending || !readyToActivate}
                        title={
                          readyToActivate
                            ? undefined
                            : t(($) => $.platform.tenantDetail.activateDesc)
                        }
                      >
                        <Play />
                        {t(($) => $.platform.tenantDetail.activate)}
                      </Button>
                    ) : null}
                    {data.status === "active" ? (
                      <Button
                        size="sm"
                        variant="destructive"
                        onClick={() => setSuspendOpen(true)}
                        disabled={statusAction.isPending}
                      >
                        <Ban />
                        {t(($) => $.platform.tenantDetail.suspend)}
                      </Button>
                    ) : null}
                  </>
                )}
              </div>
              {!readyToActivate ? (
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.platform.tenantDetail.activateDesc)}
                </p>
              ) : null}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>{t(($) => $.tenant.companyInfo)}</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-2 text-body">
              <div className="flex justify-between gap-2">
                <span className="text-muted-foreground">{t(($) => $.platform.applications.contact)}</span>
                <span>{data.contact_name || "—"}</span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-muted-foreground">{t(($) => $.common.email)}</span>
                <span>{data.contact_email || "—"}</span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-muted-foreground">{t(($) => $.common.phone)}</span>
                <span>{data.contact_phone || "—"}</span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-muted-foreground">{t(($) => $.platform.tenants.colCreated)}</span>
                <span>{formatDateTime(data.created_at)}</span>
              </div>
              <div className="flex justify-between gap-2">
                <span className="text-muted-foreground">{t(($) => $.platform.migration.statusPending)}</span>
                <span>{data.migration.pending_conflicts}</span>
              </div>
            </CardContent>
          </Card>
        </div>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              <KeyRound className="size-4" />
              {t(($) => $.platform.tenantDetail.adminsTitle)}
            </CardTitle>
            <CardDescription>{t(($) => $.platform.tenantDetail.adminsDesc)}</CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            {data.admins.length === 0 ? (
              <p className="text-body text-muted-foreground">{t(($) => $.platform.tenantDetail.noAdmins)}</p>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t(($) => $.common.name)}</TableHead>
                    <TableHead>{t(($) => $.common.email)}</TableHead>
                    <TableHead>{t(($) => $.common.status)}</TableHead>
                    <TableHead className="text-right">{t(($) => $.common.actions)}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {data.admins.map((admin) => (
                    <TableRow key={admin.user_id}>
                      <TableCell>{admin.name || admin.user_id}</TableCell>
                      <TableCell>{admin.email || "—"}</TableCell>
                      <TableCell>
                        <Badge variant={admin.status === "active" ? "success" : "neutral"}>
                          {admin.status}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-right">
                        <Button
                          size="sm"
                          variant="destructive"
                          onClick={() => setRevokeTarget(admin)}
                          disabled={revoke.isPending}
                        >
                          <Trash2 />
                          {t(($) => $.platform.tenantDetail.revoke)}
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
            {data.pending_admin_invitations.length > 0 ? (
              <div className="flex flex-col gap-1.5">
                <div className="text-label font-medium">
                  {t(($) => $.platform.tenantDetail.pendingInvites)}
                </div>
                <ul className="flex flex-col gap-1 text-body">
                  {data.pending_admin_invitations.map((inv) => (
                    <li key={inv.id} className="flex justify-between gap-2">
                      <span>{inv.email}</span>
                      <span className="text-muted-foreground">{formatDateTime(inv.expires_at)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
            <div>
              <Button size="sm" onClick={() => setAssignOpen(true)}>
                <UserPlus />
                {t(($) => $.platform.tenantDetail.assignAdmin)}
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.platform.tenantDetail.migration)}</CardTitle>
            <CardDescription>{t(($) => $.platform.migration.subtitle)}</CardDescription>
          </CardHeader>
          <CardContent>
            {migrationQuery.isLoading ? (
              <LoadingBlock />
            ) : migrationQuery.error ? (
              <ErrorNotice error={migrationQuery.error} onRetry={() => void migrationQuery.refetch()} />
            ) : migrationQuery.data ? (
              <MigrationConflictsPanel tenantId={tenantId} report={migrationQuery.data} platform />
            ) : null}
          </CardContent>
        </Card>
      </PlatformShell>

      <RenameDialog
        tenantId={tenantId}
        currentName={data.name}
        open={renameOpen}
        onOpenChange={setRenameOpen}
      />
      <AssignAdminDialog tenantId={tenantId} open={assignOpen} onOpenChange={setAssignOpen} />

      <Dialog open={suspendOpen} onOpenChange={setSuspendOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.platform.tenantDetail.suspendTitle)}</DialogTitle>
          </DialogHeader>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-suspend-reason">
              {t(($) => $.platform.tenantDetail.suspendReason)}
            </Label>
            <Input
              id="platform-suspend-reason"
              value={suspendReason}
              onChange={(e) => setSuspendReason(e.target.value)}
            />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setSuspendOpen(false)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => void runStatus("suspend", suspendReason.trim())}
              disabled={statusAction.isPending}
            >
              {statusAction.isPending ? <InlineSpinner /> : null}
              {t(($) => $.platform.tenantDetail.suspend)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={!!revokeTarget} onOpenChange={(open) => !open && setRevokeTarget(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.platform.tenantDetail.revokeTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.platform.tenantDetail.revokeDesc)}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRevokeTarget(null)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button variant="destructive" onClick={handleRevoke} disabled={revoke.isPending}>
              {revoke.isPending ? <InlineSpinner /> : null}
              {t(($) => $.platform.tenantDetail.revoke)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </PlatformGate>
  );
}
