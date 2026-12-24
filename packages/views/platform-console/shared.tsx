"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { Shield } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@multica/ui/components/ui/card";
import { useAuthStore } from "@multica/core/auth";
import { ApiError } from "@multica/core/api/errors";
import { paths } from "@multica/core/paths";
import { platformMeOptions } from "@multica/core/tenant/queries";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { EmptyBlock, ErrorNotice, LoadingBlock } from "../tenant/shared";

type PlatformSection = "tenants" | "applications" | "audit";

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
        "rounded-button px-3 py-1.5 text-body transition-colors",
        active
          ? "bg-accent text-accent-foreground"
          : "text-muted-foreground hover:bg-muted hover:text-foreground",
      )}
    >
      {children}
    </AppLink>
  );
}

export function PlatformShell({
  section,
  children,
}: {
  section?: PlatformSection;
  children: React.ReactNode;
}) {
  const { t } = useT("tenant");
  return (
    <div className="flex min-h-full flex-col bg-background">
      <header className="sticky top-0 z-10 border-b border-border bg-background/95 backdrop-blur">
        <div className="mx-auto flex w-full max-w-6xl flex-wrap items-center gap-3 px-6 py-3">
          <div className="flex items-center gap-2 font-heading text-body font-semibold">
            <Shield className="size-4" />
            {t(($) => $.platform.title)}
          </div>
          <nav className="flex items-center gap-1" aria-label={t(($) => $.platform.title)}>
            <NavLink href={paths.platformTenants()} active={section === "tenants"}>
              {t(($) => $.nav.platformTenants)}
            </NavLink>
            <NavLink href={paths.platformApplications()} active={section === "applications"}>
              {t(($) => $.nav.platformApplications)}
            </NavLink>
            <NavLink href={paths.platformAudit()} active={section === "audit"}>
              {t(($) => $.nav.platformAudit)}
            </NavLink>
          </nav>
          <div className="ml-auto">
            <Button variant="ghost" size="sm" render={<AppLink href={paths.root()} />} nativeButton={false}>
              {t(($) => $.platform.backToApp)}
            </Button>
          </div>
        </div>
      </header>
      <main className="mx-auto flex w-full max-w-6xl flex-1 flex-col gap-6 px-6 py-6">{children}</main>
    </div>
  );
}

/**
 * Guards the platform console: only authenticated platform administrators see
 * the console. Everyone else gets an explicit denied state with no controls.
 */
export function PlatformGate({ children }: { children: React.ReactNode }) {
  const { t } = useT("tenant");
  const user = useAuthStore((s) => s.user);
  const authLoading = useAuthStore((s) => s.isLoading);
  const { data: me, isLoading, error, refetch } = useQuery({
    ...platformMeOptions(),
    enabled: !!user,
  });

  if (authLoading || (user && isLoading)) {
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
            <CardTitle>{t(($) => $.platform.accessDeniedTitle)}</CardTitle>
            <CardDescription>{t(($) => $.platform.accessDeniedDesc)}</CardDescription>
          </CardHeader>
          <CardContent>
            <Button
              render={<AppLink href={`${paths.login()}?next=${encodeURIComponent(paths.platform())}`} />}
              nativeButton={false}
            >
              {t(($) => $.apply.signIn)}
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  if (error && !(error instanceof ApiError)) {
    return (
      <div className="mx-auto w-full max-w-xl px-6 py-10">
        <ErrorNotice error={error} onRetry={() => void refetch()} />
      </div>
    );
  }

  if (!me?.is_platform_admin) {
    return (
      <div className="mx-auto flex w-full max-w-xl flex-col gap-6 px-6 py-16">
        <EmptyBlock
          title={t(($) => $.platform.accessDeniedTitle)}
          description={t(($) => $.platform.accessDeniedDesc)}
          action={
            <Button variant="outline" render={<AppLink href={paths.root()} />} nativeButton={false}>
              {t(($) => $.platform.backToApp)}
            </Button>
          }
        />
      </div>
    );
  }

  return <>{children}</>;
}
