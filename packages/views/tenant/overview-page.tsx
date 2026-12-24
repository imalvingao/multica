"use client";

import { useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { paths } from "@multica/core/paths";
import { tenantMigrationReportOptions } from "@multica/core/tenant/queries";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { TenantConsoleShell } from "./shell";
import { formatDateTime, PageHeader } from "./shared";

export function TenantOverviewPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="overview">
      {({ tenant, isAdmin }) => <OverviewBody tenantId={tenantId} tenant={tenant} isAdmin={isAdmin} t={t} />}
    </TenantConsoleShell>
  );
}

function OverviewBody({
  tenantId,
  tenant,
  isAdmin,
  t,
}: {
  tenantId: string;
  tenant: {
    name: string;
    status: string;
    contact_name: string | null;
    contact_email: string | null;
    contact_phone: string | null;
    contact_title: string | null;
    created_at: string;
    my_role: "admin" | "member" | null;
    workspaces: Array<{ id: string; name: string }>;
  };
  isAdmin: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const migration = useQuery({
    ...tenantMigrationReportOptions(tenantId),
    enabled: isAdmin,
  });

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.overviewTitle)}
        subtitle={t(($) => $.tenant.overviewSubtitle)}
      />
      <div className="grid gap-4 md:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.tenant.companyInfo)}</CardTitle>
            <CardDescription>{tenant.name || tenantId}</CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-2 text-body">
            <Row label={t(($) => $.common.name)} value={tenant.name || "—"} />
            <Row label={t(($) => $.tenant.tenantId)} value={tenantId} mono />
            <Row label={t(($) => $.apply.contactName)} value={tenant.contact_name || "—"} />
            <Row label={t(($) => $.apply.contactEmail)} value={tenant.contact_email || "—"} />
            <Row label={t(($) => $.apply.contactPhone)} value={tenant.contact_phone || "—"} />
            <Row
              label={t(($) => $.apply.submittedAt)}
              value={formatDateTime(tenant.created_at)}
            />
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.tenant.quickLinks)}</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-2 text-body">
            <Row
              label={t(($) => $.tenant.workspaceCount)}
              value={String(tenant.workspaces.length)}
            />
            {isAdmin ? (
              <Row
                label={t(($) => $.tenant.pendingConflicts)}
                value={
                  migration.isLoading
                    ? t(($) => $.common.loading)
                    : migration.error
                      ? "—"
                      : String(migration.data?.pending_project_count ?? 0)
                }
              />
            ) : null}
            <div className="mt-2 flex flex-wrap gap-2">
              <Button
                variant="outline"
                size="sm"
                render={<AppLink href={paths.tenantDirectory(tenantId)} />}
                nativeButton={false}
              >
                {t(($) => $.nav.directory)}
              </Button>
              <Button
                variant="outline"
                size="sm"
                render={<AppLink href={paths.tenantWorkspaces(tenantId)} />}
                nativeButton={false}
              >
                {t(($) => $.nav.workspaces)}
              </Button>
              <Button
                variant="outline"
                size="sm"
                render={<AppLink href={paths.tenantAgents(tenantId)} />}
                nativeButton={false}
              >
                {t(($) => $.nav.agents)}
              </Button>
              {isAdmin ? (
                <Button
                  variant="outline"
                  size="sm"
                  render={<AppLink href={paths.tenantMigration(tenantId)} />}
                  nativeButton={false}
                >
                  {t(($) => $.nav.migration)}
                </Button>
              ) : null}
              <Button
                variant="ghost"
                size="sm"
                render={<AppLink href={paths.tenants()} />}
                nativeButton={false}
              >
                <ArrowLeft className="size-4" />
                {t(($) => $.nav.tenantConsole)}
              </Button>
            </div>
          </CardContent>
        </Card>
      </div>
    </>
  );
}

function Row({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex justify-between gap-3">
      <span className="text-muted-foreground">{label}</span>
      <span className={mono ? "font-mono text-caption" : undefined}>{value}</span>
    </div>
  );
}
