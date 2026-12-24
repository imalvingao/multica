"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { tenantAuditOptions } from "@multica/core/tenant/queries";
import { useT } from "../i18n";
import { AuditEventsTable } from "./audit-table";
import { TenantConsoleShell } from "./shell";
import { EmptyBlock, ErrorNotice, LoadingBlock, PageHeader } from "./shared";

export function TenantAuditPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="audit">
      {({ isAdmin }) => <AuditBody tenantId={tenantId} isAdmin={isAdmin} t={t} />}
    </TenantConsoleShell>
  );
}

function AuditBody({
  tenantId,
  isAdmin,
  t,
}: {
  tenantId: string;
  isAdmin: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const [category, setCategory] = React.useState("");
  const [action, setAction] = React.useState("");
  const [from, setFrom] = React.useState("");
  const [to, setTo] = React.useState("");
  const { data, isLoading, error, refetch } = useQuery({
    ...tenantAuditOptions(tenantId, {
      category: category.trim() || undefined,
      action: action.trim() || undefined,
      from: from ? new Date(from).toISOString() : undefined,
      to: to ? new Date(to).toISOString() : undefined,
    }),
    enabled: isAdmin,
  });

  if (!isAdmin) {
    return (
      <EmptyBlock
        title={t(($) => $.tenant.forbiddenTitle)}
        description={t(($) => $.tenant.forbiddenDesc)}
      />
    );
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.auditTitle)}
        subtitle={t(($) => $.tenant.auditSubtitle)}
      />
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="tenant-audit-category">{t(($) => $.platform.audit.category)}</Label>
          <Input
            id="tenant-audit-category"
            value={category}
            onChange={(e) => setCategory(e.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="tenant-audit-action">{t(($) => $.platform.audit.action)}</Label>
          <Input
            id="tenant-audit-action"
            value={action}
            onChange={(e) => setAction(e.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="tenant-audit-from">{t(($) => $.common.from)}</Label>
          <Input
            id="tenant-audit-from"
            type="date"
            value={from}
            onChange={(e) => setFrom(e.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="tenant-audit-to">{t(($) => $.common.to)}</Label>
          <Input
            id="tenant-audit-to"
            type="date"
            value={to}
            onChange={(e) => setTo(e.target.value)}
          />
        </div>
      </div>
      {isLoading ? (
        <LoadingBlock />
      ) : error ? (
        <ErrorNotice error={error} onRetry={() => void refetch()} />
      ) : (
        <AuditEventsTable
          items={data?.items ?? []}
          emptyTitle={t(($) => $.tenant.auditEmpty)}
        />
      )}
    </>
  );
}
