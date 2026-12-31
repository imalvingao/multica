"use client";

import * as React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Building2 } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import {
  tenantSectionPath,
  type TenantConsoleSection,
} from "@multica/core/tenant/entries";
import { myTenantsOptions, tenantDetailOptions } from "@multica/core/tenant/queries";
import type { MyTenantDetail } from "@multica/core/tenant/schema";
import { switchTenant, useCurrentTenantId } from "@multica/core/tenant/store";
import { cn } from "@multica/ui/lib/utils";
import { AppLink, useNavigation } from "../navigation";
import { useT } from "../i18n";
import {
  EmptyBlock,
  ErrorNotice,
  LoadingBlock,
  RoleBadge,
  TenantStatusBadge,
} from "./shared";

export type TenantSection = TenantConsoleSection | "collab";

export interface TenantShellContext {
  tenant: MyTenantDetail;
  isAdmin: boolean;
  isActive: boolean;
}

function NavLink({
  href,
  active,
  children,
}: {
  href: string;
  active: boolean;
  children: React.ReactNode;
}) {
  return (
    <AppLink
      href={href}
      className={cn(
        "rounded-button px-2.5 py-1.5 text-body whitespace-nowrap transition-colors",
        active
          ? "bg-accent text-accent-foreground"
          : "text-muted-foreground hover:bg-muted hover:text-foreground",
      )}
    >
      {children}
    </AppLink>
  );
}

function TenantSwitcher({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  const queryClient = useQueryClient();
  const { push } = useNavigation();
  const { data: tenants } = useQuery(myTenantsOptions());
  const items = tenants ?? [];
  if (items.length <= 1) return null;

  return (
    <Select
      items={items.map((item) => ({ value: item.id, label: item.name || item.id }))}
      value={tenantId}
      onValueChange={(value) => {
        const next = String(value ?? "");
        if (!next || next === tenantId) return;
        switchTenant(queryClient, next);
        push(paths.tenant(next));
      }}
    >
      <SelectTrigger className="w-56" aria-label={t(($) => $.tenant.tenantId)}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {items.map((item) => (
          <SelectItem key={item.id} value={item.id}>
            {item.name || item.id}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

/**
 * Shared layout and access gate for the tenant console. Membership and role
 * come from `GET /api/tenants` and `GET /api/tenants/{id}`; the server remains
 * the authority on every action.
 */
export function TenantConsoleShell({
  tenantId,
  section,
  children,
}: {
  tenantId: string;
  section: TenantSection;
  children: (ctx: TenantShellContext) => React.ReactNode;
}) {
  const { t } = useT("tenant");
  const user = useAuthStore((s) => s.user);
  const authLoading = useAuthStore((s) => s.isLoading);
  const mine = useQuery({ ...myTenantsOptions(), enabled: !!user });
  const queryClient = useQueryClient();
  const currentTenantId = useCurrentTenantId();
  const detail = useQuery({
    ...tenantDetailOptions(tenantId),
    enabled: !!user && !!tenantId && currentTenantId === tenantId,
  });
  const memberships = mine.data ?? [];
  const membership = memberships.find((item) => item.id === tenantId);
  const isMember = !!membership;

  // A direct console URL must become the active tenant context so the API
  // client stamps the matching X-Tenant-ID on nested collab requests. Only
  // sync once per console tenantId so a user-initiated switcher transition
  // that is about to navigate away is not reverted before the route updates.
  const syncedTenantRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (!tenantId || !isMember) return;
    if (syncedTenantRef.current === tenantId) return;
    syncedTenantRef.current = tenantId;
    if (currentTenantId !== tenantId) {
      switchTenant(queryClient, tenantId);
    }
  }, [tenantId, isMember, currentTenantId, queryClient]);

  const nextPath = React.useMemo(() => {
    if (typeof window !== "undefined") return window.location.pathname;
    return paths.tenant(tenantId);
  }, [tenantId]);

  if (authLoading || (user && (mine.isLoading || detail.isLoading))) {
    return (
      <div className="mx-auto w-full max-w-6xl px-6 py-10">
        <LoadingBlock />
      </div>
    );
  }

  if (!user) {
    return (
      <div className="mx-auto flex w-full max-w-xl flex-col gap-4 px-6 py-16">
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.tenant.forbiddenTitle)}</CardTitle>
            <CardDescription>{t(($) => $.tenant.forbiddenDesc)}</CardDescription>
          </CardHeader>
          <CardContent>
            <Button
              render={<AppLink href={`${paths.login()}?next=${encodeURIComponent(nextPath)}`} />}
              nativeButton={false}
            >
              {t(($) => $.apply.signIn)}
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  if (mine.error && mine.error === detail.error) {
    return (
      <div className="mx-auto w-full max-w-xl px-6 py-10">
        <ErrorNotice error={mine.error} onRetry={() => void mine.refetch()} />
      </div>
    );
  }

  if (mine.isSuccess && !membership) {
    return (
      <div className="mx-auto flex w-full max-w-xl flex-col gap-6 px-6 py-16">
        <EmptyBlock
          title={t(($) => $.tenant.forbiddenTitle)}
          description={t(($) => $.tenant.forbiddenDesc)}
          action={
            <div className="flex gap-2">
              <Button render={<AppLink href={paths.tenants()} />} nativeButton={false}>
                {t(($) => $.nav.tenantConsole)}
              </Button>
              <Button variant="outline" render={<AppLink href={paths.root()} />} nativeButton={false}>
                {t(($) => $.platform.backToApp)}
              </Button>
            </div>
          }
        />
      </div>
    );
  }

  if (detail.error) {
    return (
      <div className="mx-auto w-full max-w-xl px-6 py-10">
        <ErrorNotice error={detail.error} onRetry={() => void detail.refetch()} />
      </div>
    );
  }

  const tenant = detail.data;
  if (!tenant || !membership || currentTenantId !== tenantId) {
    return (
      <div className="mx-auto w-full max-w-6xl px-6 py-10">
        <LoadingBlock />
      </div>
    );
  }

  const isAdmin = tenant.my_role === "admin";
  const isActive = tenant.status === "active" && !membership.pending;
  const isRestricted = tenant.my_role === null && isActive;

  const navItems: Array<{ key: TenantSection; href: string; label: string }> = [
    { key: "overview", href: tenantSectionPath(tenantId, "overview"), label: t(($) => $.nav.overview) },
    { key: "directory", href: tenantSectionPath(tenantId, "directory"), label: t(($) => $.nav.directory) },
  ];
  if (isAdmin) {
    navItems.push(
      { key: "members", href: tenantSectionPath(tenantId, "members"), label: t(($) => $.nav.members) },
      {
        key: "invitations",
        href: tenantSectionPath(tenantId, "invitations"),
        label: t(($) => $.nav.invitations),
      },
    );
  }
  navItems.push(
    { key: "workspaces", href: tenantSectionPath(tenantId, "workspaces"), label: t(($) => $.nav.workspaces) },
    { key: "agents", href: tenantSectionPath(tenantId, "agents"), label: t(($) => $.nav.agents) },
    { key: "collab", href: paths.tenantCollabIterations(tenantId), label: t(($) => $.nav.collab) },
    {
      key: "collabTemplates",
      href: tenantSectionPath(tenantId, "collabTemplates"),
      label: t(($) => $.nav.collabTemplates),
    },
    {
      key: "collabChecks",
      href: tenantSectionPath(tenantId, "collabChecks"),
      label: t(($) => $.nav.collabChecks),
    },
    {
      key: "collabAcceptances",
      href: tenantSectionPath(tenantId, "collabAcceptances"),
      label: t(($) => $.nav.collabAcceptances),
    },
  );
  if (isAdmin) {
    navItems.push(
      { key: "migration", href: tenantSectionPath(tenantId, "migration"), label: t(($) => $.nav.migration) },
      { key: "audit", href: tenantSectionPath(tenantId, "audit"), label: t(($) => $.tenant.auditTitle) },
    );
  }
  if (isAdmin && isActive) {
    navItems.push({
      key: "init",
      href: `${tenantSectionPath(tenantId, "init")}?tab=model-api`,
      label: t(($) => $.nav.init),
    });
  }
  navItems.push({ key: "settings", href: tenantSectionPath(tenantId, "settings"), label: t(($) => $.nav.settings) });

  return (
    <div className="flex min-h-full flex-col bg-background">
      <header className="sticky top-0 z-10 border-b border-border bg-background/95 backdrop-blur">
        <div className="mx-auto flex w-full max-w-6xl flex-col gap-3 px-6 py-3">
          <div className="flex flex-wrap items-center gap-3">
            <div className="flex min-w-0 items-center gap-2 font-heading text-body font-semibold">
              <Building2 className="size-4 shrink-0" />
              <span className="truncate">{tenant.name || tenantId}</span>
            </div>
            <TenantStatusBadge status={tenant.status} />
            <RoleBadge role={tenant.my_role} />
            <div className="ml-auto flex items-center gap-2">
              <TenantSwitcher tenantId={tenantId} />
              <Button variant="ghost" size="sm" render={<AppLink href={paths.root()} />} nativeButton={false}>
                {t(($) => $.platform.backToApp)}
              </Button>
            </div>
          </div>
          <nav className="flex flex-wrap items-center gap-1" aria-label={t(($) => $.nav.tenantConsole)}>
            {navItems.map((item) => (
              <NavLink key={item.key} href={item.href} active={section === item.key}>
                {item.label}
              </NavLink>
            ))}
          </nav>
        </div>
      </header>
      <main className="mx-auto flex w-full max-w-6xl flex-1 flex-col gap-6 px-6 py-6">
        {tenant.status === "suspended" ? (
          <Alert variant="destructive">
            <AlertTitle>{t(($) => $.nav.tenantConsole)}</AlertTitle>
            <AlertDescription>{t(($) => $.workspace.suspendedBanner)}</AlertDescription>
          </Alert>
        ) : null}
        {tenant.status === "pending_admin" ? (
          <Alert>
            <AlertDescription>{t(($) => $.workspace.pendingAdminBanner)}</AlertDescription>
          </Alert>
        ) : null}
        {tenant.status === "pending_review" || tenant.status === "pending_verification" ? (
          <Alert>
            <AlertDescription>{t(($) => $.workspace.pendingReviewBanner)}</AlertDescription>
          </Alert>
        ) : null}
        {isRestricted ? (
          <Alert>
            <AlertDescription>{t(($) => $.workspace.restrictedBanner)}</AlertDescription>
          </Alert>
        ) : null}
        {children({ tenant, isAdmin, isActive })}
      </main>
    </div>
  );
}
