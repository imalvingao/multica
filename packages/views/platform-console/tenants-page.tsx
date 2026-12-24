"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Plus, Search } from "@multica/ui/icons";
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
import { paths } from "@multica/core/paths";
import { platformTenantsOptions } from "@multica/core/tenant/queries";
import {
  TENANT_STATUSES,
  type TenantStatus,
} from "@multica/core/tenant/schema";
import { useCreatePlatformTenant } from "@multica/core/tenant/mutations";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  PageHeader,
  TenantStatusBadge,
  formatDateTime,
  useTenantLabel,
} from "../tenant/shared";
import { PlatformGate, PlatformShell } from "./shared";

function AdminStateBadge({ state }: { state: "ok" | "missing" | "pending" }) {
  const { t } = useT("tenant");
  const variant = state === "ok" ? "success" : state === "pending" ? "warning" : "destructive";
  const label =
    state === "ok"
      ? t(($) => $.platform.tenants.adminOk)
      : state === "pending"
        ? t(($) => $.platform.tenants.adminPending)
        : t(($) => $.platform.tenants.adminMissing);
  return <Badge variant={variant}>{label}</Badge>;
}

function CreateTenantDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("tenant");
  const create = useCreatePlatformTenant();
  const [name, setName] = React.useState("");
  const [adminEmail, setAdminEmail] = React.useState("");
  const [activate, setActivate] = React.useState(false);
  const [error, setError] = React.useState<unknown>(null);

  React.useEffect(() => {
    if (open) {
      setName("");
      setAdminEmail("");
      setActivate(false);
      setError(null);
    }
  }, [open]);

  async function handleSubmit() {
    setError(null);
    try {
      await create.mutateAsync({
        name: name.trim(),
        admin_email: adminEmail.trim() || undefined,
        activate,
      });
      toast.success(t(($) => $.platform.tenants.created));
      onOpenChange(false);
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t(($) => $.platform.tenants.createTitle)}</DialogTitle>
          <DialogDescription>{t(($) => $.platform.tenants.createDesc)}</DialogDescription>
        </DialogHeader>
        <div className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-create-name">{t(($) => $.platform.tenants.name)}</Label>
            <Input
              id="platform-create-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-create-admin">{t(($) => $.platform.tenants.adminEmail)}</Label>
            <Input
              id="platform-create-admin"
              type="email"
              value={adminEmail}
              onChange={(e) => setAdminEmail(e.target.value)}
            />
            <p className="text-caption text-muted-foreground">
              {t(($) => $.platform.tenants.adminEmailHint)}
            </p>
          </div>
          <label className="flex items-center gap-2 text-body">
            <Checkbox
              checked={activate}
              onCheckedChange={(checked) => setActivate(checked === true)}
              aria-label={t(($) => $.platform.tenants.activateNow)}
            />
            <span>{t(($) => $.platform.tenants.activateNow)}</span>
          </label>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.platform.tenants.activateNowHint)}
          </p>
          {error ? <ErrorNotice error={error} /> : null}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            {t(($) => $.common.cancel)}
          </Button>
          <Button onClick={handleSubmit} disabled={!name.trim() || create.isPending}>
            {create.isPending ? <InlineSpinner /> : null}
            {create.isPending ? t(($) => $.common.creating) : t(($) => $.common.create)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function PlatformTenantsPage() {
  const { t } = useT("tenant");
  const label = useTenantLabel();
  const { push } = useNavigation();
  const [q, setQ] = React.useState("");
  const [status, setStatus] = React.useState("all");
  const [adminState, setAdminState] = React.useState("all");
  const [createOpen, setCreateOpen] = React.useState(false);

  const filters = {
    q: q.trim() || undefined,
    status: status === "all" ? undefined : status,
    admin_state: adminState === "all" ? undefined : (adminState as "ok" | "missing" | "pending"),
  };
  const { data, isLoading, error, refetch } = useQuery(platformTenantsOptions(filters));
  const items = data?.items ?? [];

  return (
    <PlatformGate>
      <PlatformShell section="tenants">
        <PageHeader
          title={t(($) => $.platform.tenants.title)}
          subtitle={t(($) => $.platform.tenants.subtitle)}
          actions={
            <Button onClick={() => setCreateOpen(true)}>
              <Plus />
              {t(($) => $.platform.tenants.create)}
            </Button>
          }
        />
        <div className="flex flex-wrap gap-2">
          <div className="relative min-w-52 flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder={t(($) => $.platform.tenants.searchPlaceholder)}
              className="pl-8"
              aria-label={t(($) => $.common.search)}
            />
          </div>
          <Select
            items={[
              { value: "all", label: t(($) => $.common.all) },
              ...TENANT_STATUSES.map((s) => ({ value: s, label: label(`status.tenant.${s}`) })),
            ]}
            value={status}
            onValueChange={(value) => setStatus(String(value ?? "all"))}
          >
            <SelectTrigger className="w-40" aria-label={t(($) => $.platform.tenants.statusFilter)}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t(($) => $.common.all)}</SelectItem>
              {TENANT_STATUSES.map((s: TenantStatus) => (
                <SelectItem key={s} value={s}>
                  {label(`status.tenant.${s}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select
            items={[
              { value: "all", label: t(($) => $.common.all) },
              { value: "ok", label: t(($) => $.platform.tenants.adminOk) },
              { value: "pending", label: t(($) => $.platform.tenants.adminPending) },
              { value: "missing", label: t(($) => $.platform.tenants.adminMissing) },
            ]}
            value={adminState}
            onValueChange={(value) => setAdminState(String(value ?? "all"))}
          >
            <SelectTrigger className="w-40" aria-label={t(($) => $.platform.tenants.adminFilter)}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t(($) => $.common.all)}</SelectItem>
              <SelectItem value="ok">{t(($) => $.platform.tenants.adminOk)}</SelectItem>
              <SelectItem value="pending">{t(($) => $.platform.tenants.adminPending)}</SelectItem>
              <SelectItem value="missing">{t(($) => $.platform.tenants.adminMissing)}</SelectItem>
            </SelectContent>
          </Select>
        </div>

        {isLoading ? (
          <LoadingBlock />
        ) : error ? (
          <ErrorNotice error={error} onRetry={() => void refetch()} />
        ) : items.length === 0 ? (
          <EmptyBlock
            title={t(($) => $.platform.tenants.emptyTitle)}
            description={t(($) => $.platform.tenants.emptyDesc)}
          />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(($) => $.platform.tenants.colName)}</TableHead>
                <TableHead>{t(($) => $.platform.tenants.colStatus)}</TableHead>
                <TableHead>{t(($) => $.platform.tenants.colAdmin)}</TableHead>
                <TableHead>{t(($) => $.platform.tenants.colCreated)}</TableHead>
                <TableHead className="text-right">{t(($) => $.common.actions)}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((tenant) => (
                <TableRow key={tenant.id}>
                  <TableCell>
                    <AppLink
                      href={paths.platformTenant(tenant.id)}
                      className="font-medium hover:underline"
                    >
                      {tenant.name || tenant.id}
                    </AppLink>
                    {tenant.contact_email ? (
                      <div className="text-caption text-muted-foreground">{tenant.contact_email}</div>
                    ) : null}
                  </TableCell>
                  <TableCell>
                    <TenantStatusBadge status={tenant.status} />
                  </TableCell>
                  <TableCell>
                    <AdminStateBadge state={tenant.admin_state} />
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    {formatDateTime(tenant.created_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => push(paths.platformTenant(tenant.id))}
                    >
                      {t(($) => $.platform.tenants.open)}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </PlatformShell>
      <CreateTenantDialog open={createOpen} onOpenChange={setCreateOpen} />
    </PlatformGate>
  );
}
