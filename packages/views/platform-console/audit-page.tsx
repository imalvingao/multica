"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import {
  platformAuditOptions,
  platformContentAccessLogOptions,
} from "@multica/core/tenant/queries";
import { useT } from "../i18n";
import { AuditEventsTable } from "../tenant/audit-table";
import {
  EmptyBlock,
  ErrorNotice,
  LoadingBlock,
  PageHeader,
} from "../tenant/shared";
import { PlatformGate, PlatformShell } from "./shared";

/** Platform-wide audit events and read-only content access log. */
export function PlatformAuditPage({ initialTenantId }: { initialTenantId?: string }) {
  const { t } = useT("tenant");
  const [tenantId, setTenantId] = React.useState(initialTenantId ?? "");
  const [category, setCategory] = React.useState("");
  const [action, setAction] = React.useState("");
  const [from, setFrom] = React.useState("");
  const [to, setTo] = React.useState("");

  const tenantFilter = tenantId.trim() || undefined;
  const fromFilter = from ? new Date(from).toISOString() : undefined;
  const toFilter = to ? new Date(to).toISOString() : undefined;

  const events = useQuery(
    platformAuditOptions({
      tenant_id: tenantFilter,
      category: category.trim() || undefined,
      action: action.trim() || undefined,
      from: fromFilter,
      to: toFilter,
    }),
  );
  const access = useQuery(
    platformContentAccessLogOptions({
      tenant_id: tenantFilter,
      from: fromFilter,
      to: toFilter,
    }),
  );

  return (
    <PlatformGate>
      <PlatformShell section="audit">
        <PageHeader
          title={t(($) => $.platform.audit.title)}
          subtitle={t(($) => $.platform.audit.subtitle)}
        />

        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-audit-tenant">{t(($) => $.platform.audit.tenant)}</Label>
            <Input
              id="platform-audit-tenant"
              value={tenantId}
              onChange={(e) => setTenantId(e.target.value)}
              // eslint-disable-next-line no-restricted-syntax -- example ID placeholder, not user-facing copy
              placeholder="tenant id"
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-audit-category">{t(($) => $.platform.audit.category)}</Label>
            <Input
              id="platform-audit-category"
              value={category}
              onChange={(e) => setCategory(e.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-audit-action">{t(($) => $.platform.audit.action)}</Label>
            <Input
              id="platform-audit-action"
              value={action}
              onChange={(e) => setAction(e.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-audit-from">{t(($) => $.common.from)}</Label>
            <Input
              id="platform-audit-from"
              type="date"
              value={from}
              onChange={(e) => setFrom(e.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="platform-audit-to">{t(($) => $.common.to)}</Label>
            <Input
              id="platform-audit-to"
              type="date"
              value={to}
              onChange={(e) => setTo(e.target.value)}
            />
          </div>
        </div>

        <Tabs defaultValue="events">
          <TabsList>
            <TabsTrigger value="events">{t(($) => $.platform.audit.eventsTab)}</TabsTrigger>
            <TabsTrigger value="access">{t(($) => $.platform.audit.accessTab)}</TabsTrigger>
          </TabsList>
          <TabsContent value="events" className="mt-4">
            {events.isLoading ? (
              <LoadingBlock />
            ) : events.error ? (
              <ErrorNotice error={events.error} onRetry={() => void events.refetch()} />
            ) : (
              <AuditEventsTable
                items={events.data?.items ?? []}
                emptyTitle={t(($) => $.platform.audit.empty)}
                showTenant
              />
            )}
          </TabsContent>
          <TabsContent value="access" className="mt-4">
            {access.isLoading ? (
              <LoadingBlock />
            ) : access.error ? (
              <ErrorNotice error={access.error} onRetry={() => void access.refetch()} />
            ) : (access.data?.items?.length ?? 0) === 0 ? (
              <EmptyBlock title={t(($) => $.platform.audit.accessEmpty)} />
            ) : (
              <AuditEventsTable
                items={access.data?.items ?? []}
                emptyTitle={t(($) => $.platform.audit.accessEmpty)}
                showTenant
              />
            )}
          </TabsContent>
        </Tabs>
      </PlatformShell>
    </PlatformGate>
  );
}
