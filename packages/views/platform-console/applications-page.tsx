"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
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
import { platformApplicationsOptions } from "@multica/core/tenant/queries";
import { TENANT_STATUSES } from "@multica/core/tenant/schema";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  LoadingBlock,
  PageHeader,
  TenantStatusBadge,
  formatDateTime,
  useTenantLabel,
} from "../tenant/shared";
import { PlatformGate, PlatformShell } from "./shared";

export function PlatformApplicationsPage() {
  const { t } = useT("tenant");
  const label = useTenantLabel();
  const [status, setStatus] = React.useState("pending_review");
  const { data, isLoading, error, refetch } = useQuery(
    platformApplicationsOptions({ status: status === "all" ? undefined : status }),
  );
  const items = data?.items ?? [];

  return (
    <PlatformGate>
      <PlatformShell section="applications">
        <PageHeader
          title={t(($) => $.platform.applications.title)}
          subtitle={t(($) => $.platform.applications.subtitle)}
        />
        <div className="flex flex-wrap items-center gap-2">
          <Select
            items={[
              { value: "all", label: t(($) => $.common.all) },
              ...TENANT_STATUSES.map((s) => ({ value: s, label: label(`status.tenant.${s}`) })),
            ]}
            value={status}
            onValueChange={(value) => setStatus(String(value ?? "all"))}
          >
            <SelectTrigger className="w-56" aria-label={t(($) => $.platform.applications.filterStatus)}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{t(($) => $.common.all)}</SelectItem>
              {TENANT_STATUSES.map((s) => (
                <SelectItem key={s} value={s}>
                  {label(`status.tenant.${s}`)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        {isLoading ? (
          <LoadingBlock />
        ) : error ? (
          <ErrorNotice error={error} onRetry={() => void refetch()} />
        ) : items.length === 0 ? (
          <EmptyBlock
            title={t(($) => $.platform.applications.emptyTitle)}
            description={t(($) => $.platform.applications.emptyDesc)}
          />
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t(($) => $.platform.applications.company)}</TableHead>
                <TableHead>{t(($) => $.platform.applications.contact)}</TableHead>
                <TableHead>{t(($) => $.common.status)}</TableHead>
                <TableHead>{t(($) => $.platform.applications.submitted)}</TableHead>
                <TableHead className="text-right">{t(($) => $.common.actions)}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((app) => (
                <TableRow key={app.id}>
                  <TableCell>
                    <AppLink
                      href={paths.platformApplication(app.id)}
                      className="font-medium hover:underline"
                    >
                      {app.company_name || app.id}
                    </AppLink>
                  </TableCell>
                  <TableCell>
                    <div>{app.contact_name}</div>
                    <div className="text-caption text-muted-foreground">{app.contact_email}</div>
                  </TableCell>
                  <TableCell>
                    <TenantStatusBadge status={app.status} />
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    {formatDateTime(app.submitted_at)}
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      variant="outline"
                      size="sm"
                      render={<AppLink href={paths.platformApplication(app.id)} />}
                      nativeButton={false}
                    >
                      {t(($) => $.common.open)}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </PlatformShell>
    </PlatformGate>
  );
}
