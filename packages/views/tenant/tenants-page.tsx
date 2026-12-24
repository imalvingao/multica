"use client";

import { useQuery } from "@tanstack/react-query";
import { AlertCircle, Building2, Mail, Plus } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { useAuthStore } from "@multica/core/auth";
import { useTenantConfig } from "@multica/core/config";
import { paths } from "@multica/core/paths";
import { myTenantsOptions } from "@multica/core/tenant/queries";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  LoadingBlock,
  MigrationModeBanner,
  PageHeader,
  RoleBadge,
  TenantStatusBadge,
} from "./shared";

/** Tenant picker at `/tenants`: lists the caller's active enterprises. */
export function TenantsHomePage() {
  const { t } = useT("tenant");
  const user = useAuthStore((s) => s.user);
  const authLoading = useAuthStore((s) => s.isLoading);
  const tenantConfig = useTenantConfig();
  const { data, isLoading, error, refetch } = useQuery({
    ...myTenantsOptions(),
    enabled: !!user && tenantConfig.tenant_mode !== "legacy",
  });

  if (authLoading) {
    return (
      <div className="mx-auto w-full max-w-4xl px-6 py-10">
        <LoadingBlock />
      </div>
    );
  }

  if (!user) {
    return (
      <div className="mx-auto flex w-full max-w-xl flex-col gap-4 px-6 py-16">
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.nav.tenantConsole)}</CardTitle>
            <CardDescription>{t(($) => $.apply.signInRequired)}</CardDescription>
          </CardHeader>
          <CardContent>
            <Button
              render={<AppLink href={`${paths.login()}?next=${encodeURIComponent(paths.tenants())}`} />}
              nativeButton={false}
            >
              {t(($) => $.apply.signIn)}
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  const items = data ?? [];
  if (tenantConfig.tenant_mode === "legacy") {
    return (
      <div className="mx-auto flex w-full max-w-4xl flex-1 flex-col gap-6 overflow-y-auto px-6 py-8">
        <PageHeader title={t(($) => $.nav.tenantConsole)} subtitle={t(($) => $.tenant.overviewSubtitle)} />
        <Alert variant="destructive">
          <AlertCircle className="size-4" />
          <AlertDescription>{t(($) => $.errors.tenant_mode_unavailable)}</AlertDescription>
        </Alert>
      </div>
    );
  }

  return (
    <div className="mx-auto flex w-full max-w-4xl flex-1 flex-col gap-6 overflow-y-auto px-6 py-8">
      <PageHeader
        title={t(($) => $.nav.tenantConsole)}
        subtitle={t(($) => $.tenant.overviewSubtitle)}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              render={<AppLink href={paths.invitations()} />}
              nativeButton={false}
            >
              <Mail className="size-4" />
              {t(($) => $.tenant.myInvitationsTitle)}
            </Button>
            {tenantConfig.onboarding_enabled ? (
              <Button size="sm" render={<AppLink href={paths.apply()} />} nativeButton={false}>
                <Plus className="size-4" />
                {t(($) => $.nav.apply)}
              </Button>
            ) : null}
          </div>
        }
      />
      {tenantConfig.tenant_mode === "dual" ? <MigrationModeBanner /> : null}
      {isLoading ? (
        <LoadingBlock />
      ) : error ? (
        <ErrorNotice error={error} onRetry={() => void refetch()} />
      ) : items.length === 0 ? (
        <EmptyBlock
          title={t(($) => $.tenant.noTenantsTitle)}
          description={t(($) => $.tenant.noTenantsDesc)}
          action={
            tenantConfig.onboarding_enabled ? (
              <Button render={<AppLink href={paths.apply()} />} nativeButton={false}>
                {t(($) => $.nav.apply)}
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className="grid gap-3 sm:grid-cols-2">
          {items.map((item) => (
            <Card key={item.id}>
              <CardHeader>
                <div className="flex items-center gap-2">
                  <Building2 className="size-4 shrink-0" />
                  <CardTitle className="truncate">{item.name || item.id}</CardTitle>
                </div>
                <CardDescription className="flex flex-wrap items-center gap-2">
                  <TenantStatusBadge status={item.status} />
                  <RoleBadge role={item.role} />
                </CardDescription>
              </CardHeader>
              <CardContent>
                <Button
                  size="sm"
                  variant="outline"
                  render={<AppLink href={paths.tenant(item.id)} />}
                  nativeButton={false}
                >
                  {t(($) => $.common.open)}
                </Button>
              </CardContent>
            </Card>
          ))}
        </div>
      )}
    </div>
  );
}
