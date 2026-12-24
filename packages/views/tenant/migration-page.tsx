"use client";

import { useQuery } from "@tanstack/react-query";
import { tenantMigrationReportOptions } from "@multica/core/tenant/queries";
import { useT } from "../i18n";
import { MigrationConflictsPanel } from "./migration-conflicts";
import { TenantConsoleShell } from "./shell";
import { EmptyBlock, ErrorNotice, LoadingBlock, PageHeader } from "./shared";

export function TenantMigrationPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  return (
    <TenantConsoleShell tenantId={tenantId} section="migration">
      {({ isAdmin }) => <MigrationBody tenantId={tenantId} isAdmin={isAdmin} t={t} />}
    </TenantConsoleShell>
  );
}

function MigrationBody({
  tenantId,
  isAdmin,
  t,
}: {
  tenantId: string;
  isAdmin: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const { data, isLoading, error, refetch } = useQuery({
    ...tenantMigrationReportOptions(tenantId),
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
        title={t(($) => $.tenant.migrationTitle)}
        subtitle={t(($) => $.tenant.migrationSubtitle)}
      />
      {isLoading ? (
        <LoadingBlock />
      ) : error ? (
        <ErrorNotice error={error} onRetry={() => void refetch()} />
      ) : data ? (
        <MigrationConflictsPanel tenantId={tenantId} report={data} />
      ) : null}
    </>
  );
}
