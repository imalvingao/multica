"use client";

import * as React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { LogOut } from "@multica/ui/icons";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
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
import { useAuthStore } from "@multica/core/auth";
import { clearModelApiQuery, modelApiKeys } from "@multica/core/model-api";
import { paths } from "@multica/core/paths";
import { useLeaveTenant, useUpdateTenant } from "@multica/core/tenant/mutations";
import { useNavigation, AppLink } from "../navigation";
import { useT } from "../i18n";
import { ModelApiScopeProvider } from "../settings/components/model-api-scope";
import { ModelApiTab } from "../settings/components/model-api-tab";
import type { ModelApiAccess } from "../settings/components/model-api-access";
import { TenantConsoleShell } from "./shell";
import {
  ErrorNotice,
  InlineSpinner,
  PageHeader,
  TenantStatusBadge,
  useTenantErrorText,
} from "./shared";

type TenantSettingsTab = "general" | "model-api";

function TenantModelApiBody({
  tenantId,
  isAdmin,
  isActive,
}: {
  tenantId: string;
  isAdmin: boolean;
  isActive: boolean;
}) {
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const queryClient = useQueryClient();
  const canViewTenant = isAdmin && isActive;
  const access = React.useMemo<ModelApiAccess>(
    () => ({
      status: "resolved",
      userId,
      tenantId,
      workspaceId: null,
      canViewTenant,
      canViewWorkspace: false,
      canViewAny: false,
    }),
    [canViewTenant, tenantId, userId],
  );
  React.useEffect(() => {
    if (canViewTenant || !userId) return;
    clearModelApiQuery(queryClient, modelApiKeys.tenant(userId, tenantId));
  }, [canViewTenant, queryClient, tenantId, userId]);
  React.useEffect(
    () => () => {
      if (!userId) return;
      clearModelApiQuery(queryClient, modelApiKeys.tenant(userId, tenantId));
    },
    [queryClient, tenantId, userId],
  );
  return (
    <ModelApiScopeProvider surface="tenant" tenantId={tenantId} access={access}>
      <div className="mx-auto w-full max-w-[47.5rem]" data-testid="tenant-init-page">
        <ModelApiTab />
      </div>
    </ModelApiScopeProvider>
  );
}

function TenantSettingsTabs({
  tenantId,
  active,
}: {
  tenantId: string;
  active: TenantSettingsTab;
}) {
  const { t } = useT("settings");
  const tabs: { key: TenantSettingsTab; label: string }[] = [
    { key: "general", label: t(($) => $.page.tabs.general) },
    { key: "model-api", label: t(($) => $.page.tabs.model_api) },
  ];
  return (
    <nav
      aria-label={t(($) => $.page.title)}
      className="flex flex-wrap items-center gap-1"
      data-slot="tenant-settings-tabs"
    >
      {tabs.map((tab) => (
        <AppLink
          key={tab.key}
          href={
            tab.key === "general"
              ? paths.tenantSettings(tenantId)
              : `${paths.tenantSettings(tenantId)}?tab=${tab.key}`
          }
          data-tab={tab.key}
          aria-current={active === tab.key ? "page" : undefined}
          className={
            active === tab.key
              ? "rounded-button bg-accent px-2.5 py-1.5 text-body whitespace-nowrap text-accent-foreground"
              : "rounded-button px-2.5 py-1.5 text-body whitespace-nowrap text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
          }
        >
          {tab.label}
        </AppLink>
      ))}
    </nav>
  );
}

export function TenantSettingsPage({ tenantId }: { tenantId: string }) {
  const { t } = useT("tenant");
  const { searchParams } = useNavigation();
  const tab: TenantSettingsTab =
    searchParams.get("tab") === "model-api" ? "model-api" : "general";
  return (
    <TenantConsoleShell tenantId={tenantId} section="settings">
      {({ tenant, isAdmin, isActive }) => (
        <>
          {isAdmin && isActive ? (
            <TenantSettingsTabs tenantId={tenantId} active={tab} />
          ) : null}
          {tab === "model-api" ? (
            <TenantModelApiBody
              tenantId={tenantId}
              isAdmin={isAdmin}
              isActive={isActive}
            />
          ) : (
            <SettingsBody
              tenantId={tenantId}
              tenantName={tenant.name}
              status={tenant.status}
              isAdmin={isAdmin}
              isActive={isActive}
              t={t}
            />
          )}
        </>
      )}
    </TenantConsoleShell>
  );
}

function SettingsBody({
  tenantId,
  tenantName,
  status,
  isAdmin,
  isActive,
  t,
}: {
  tenantId: string;
  tenantName: string;
  status: string;
  isAdmin: boolean;
  isActive: boolean;
  t: ReturnType<typeof useT<"tenant">>["t"];
}) {
  const errorText = useTenantErrorText();
  const { push } = useNavigation();
  const update = useUpdateTenant(tenantId);
  const leave = useLeaveTenant(tenantId);
  const [name, setName] = React.useState(tenantName);
  const [error, setError] = React.useState<unknown>(null);
  const [leaveOpen, setLeaveOpen] = React.useState(false);
  const [leaveError, setLeaveError] = React.useState<unknown>(null);

  React.useEffect(() => {
    setName(tenantName);
  }, [tenantName]);

  async function handleSave() {
    setError(null);
    try {
      await update.mutateAsync({ name: name.trim() });
      toast.success(t(($) => $.tenant.settingsSaved));
    } catch (err) {
      setError(err);
    }
  }

  async function handleLeave() {
    setLeaveError(null);
    try {
      await leave.mutateAsync();
      setLeaveOpen(false);
      push(paths.tenants());
    } catch (err) {
      setLeaveError(err);
    }
  }

  return (
    <>
      <PageHeader
        title={t(($) => $.tenant.settingsTitle)}
        subtitle={t(($) => $.tenant.settingsSubtitle)}
      />
      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.tenant.companyInfo)}</CardTitle>
          <CardDescription className="flex items-center gap-2">
            <TenantStatusBadge status={status} />
            <span className="font-mono text-caption">{tenantId}</span>
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="tenant-settings-name">{t(($) => $.common.name)}</Label>
            <Input
              id="tenant-settings-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              disabled={!isAdmin || !isActive}
            />
            {!isAdmin ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.tenant.forbiddenDesc)}
              </p>
            ) : null}
          </div>
          {error ? <ErrorNotice error={error} /> : null}
          {isAdmin ? (
            <div>
              <Button
                onClick={() => void handleSave()}
                disabled={!name.trim() || !isActive || update.isPending}
              >
                {update.isPending ? <InlineSpinner /> : null}
                {t(($) => $.common.save)}
              </Button>
            </div>
          ) : null}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.tenant.leave)}</CardTitle>
          <CardDescription>{t(($) => $.tenant.leaveDesc)}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <Alert>
            <AlertDescription>{t(($) => $.workspace.offboardingNote)}</AlertDescription>
          </Alert>
          <div>
            <Button variant="destructive" onClick={() => setLeaveOpen(true)}>
              <LogOut className="size-4" />
              {t(($) => $.tenant.leave)}
            </Button>
          </div>
        </CardContent>
      </Card>

      <Dialog open={leaveOpen} onOpenChange={setLeaveOpen}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t(($) => $.tenant.leaveTitle)}</DialogTitle>
            <DialogDescription>{t(($) => $.tenant.leaveDesc)}</DialogDescription>
          </DialogHeader>
          {leaveError ? (
            <Alert variant="destructive">
              <AlertDescription>{errorText(leaveError)}</AlertDescription>
            </Alert>
          ) : null}
          <DialogFooter>
            <Button variant="outline" onClick={() => setLeaveOpen(false)}>
              {t(($) => $.common.cancel)}
            </Button>
            <Button
              variant="destructive"
              onClick={() => void handleLeave()}
              disabled={leave.isPending}
            >
              {leave.isPending ? <InlineSpinner /> : null}
              {t(($) => $.tenant.leave)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
