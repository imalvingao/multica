"use client";

import React, { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { errorCode } from "@multica/core/api/errors";
import {
  clearModelApiQuery,
  modelApiKeys,
  tenantModelApiOptions,
  workspaceModelApiOptions,
  type TenantModelApiView,
  type WorkspaceModelApiView,
} from "@multica/core/model-api";
import { AlertTriangle, Building2, LockKeyhole } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { useModelApiScope } from "./model-api-scope";
import {
  SettingsCard,
  SettingsInfoNote,
  SettingsLoadError,
  SettingsRow,
  SettingsSection,
  SettingsSkeleton,
  SettingsSkeletonRow,
  SettingsTab,
} from "./settings-layout";

function isDeniedError(error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status;
  const code = errorCode(error);
  return (
    status === 403 ||
    status === 404 ||
    code === "FORBIDDEN" ||
    code === "NOT_FOUND"
  );
}

function ReadOnlyValue({ value }: { value: string }) {
  const { t } = useT("settings");
  return (
    <span className="text-label text-foreground" data-testid="model-api-value">
      {value.length > 0 ? value : t(($) => $.model_api.meta.not_set)}
    </span>
  );
}

function ReasonLabel({ reason }: { reason: string }) {
  const { t } = useT("settings");
  switch (reason) {
    case "MISSING":
      return <>{t(($) => $.model_api.reasons.MISSING)}</>;
    case "DISABLED":
      return <>{t(($) => $.model_api.reasons.DISABLED)}</>;
    case "INVALID":
      return <>{t(($) => $.model_api.reasons.INVALID)}</>;
    case "NO_SECRET":
      return <>{t(($) => $.model_api.reasons.NO_SECRET)}</>;
    case "POLICY_DENIED":
      return <>{t(($) => $.model_api.reasons.POLICY_DENIED)}</>;
    case "STALE":
      return <>{t(($) => $.model_api.reasons.STALE)}</>;
    case "NO_BINDING":
      return <>{t(($) => $.model_api.reasons.NO_BINDING)}</>;
    case "LIMIT":
      return <>{t(($) => $.model_api.reasons.LIMIT)}</>;
    case "UPSTREAM":
      return <>{t(($) => $.model_api.reasons.UPSTREAM)}</>;
    default:
      return <>{t(($) => $.model_api.reasons.UNKNOWN)}</>;
  }
}

function StepLabel({ step }: { step: string }) {
  const { t } = useT("settings");
  switch (step) {
    case "epic":
      return <>{t(($) => $.model_api.steps.epic)}</>;
    case "story":
      return <>{t(($) => $.model_api.steps.story)}</>;
    case "issue":
      return <>{t(($) => $.model_api.steps.issue)}</>;
    default:
      return <>{step}</>;
  }
}

function BooleanLabel({ value }: { value: boolean }) {
  const { t } = useT("settings");
  return (
    <>
      {value
        ? t(($) => $.model_api.meta.yes)
        : t(($) => $.model_api.meta.no)}
    </>
  );
}

interface SummaryModel {
  rev: number;
  generation: number;
  enabled: boolean;
  available: boolean;
  reason: string | null;
}

function OverviewCard({
  scope,
  view,
}: {
  scope: "enterprise" | "workspace";
  view: SummaryModel;
}) {
  const { t } = useT("settings");
  return (
    <SettingsCard>
      <SettingsRow label={t(($) => $.model_api.meta.scope)}>
        <span className="text-label text-foreground">
          {scope === "enterprise"
            ? t(($) => $.model_api.scope.enterprise)
            : t(($) => $.model_api.scope.workspace)}
        </span>
      </SettingsRow>
      <SettingsRow label={t(($) => $.model_api.meta.status)}>
        <span className="text-label text-foreground">
          {view.enabled
            ? t(($) => $.model_api.status.enabled)
            : t(($) => $.model_api.status.disabled)}
        </span>
      </SettingsRow>
      <SettingsRow label={t(($) => $.model_api.meta.availability)}>
        <span className="text-label text-foreground">
          {view.available
            ? t(($) => $.model_api.status.available)
            : t(($) => $.model_api.status.unavailable)}
        </span>
      </SettingsRow>
      <SettingsRow label={t(($) => $.model_api.meta.revision)}>
        <ReadOnlyValue value={String(view.rev)} />
      </SettingsRow>
      <SettingsRow label={t(($) => $.model_api.meta.generation)}>
        <ReadOnlyValue value={String(view.generation)} />
      </SettingsRow>
      {view.reason ? (
        <SettingsRow label={t(($) => $.model_api.meta.reason)}>
          <span className="text-label text-foreground">
            <ReasonLabel reason={view.reason} />
          </span>
        </SettingsRow>
      ) : null}
    </SettingsCard>
  );
}

function LimitsRows({
  limits,
}: {
  limits: TenantModelApiView["limits"];
}) {
  const { t } = useT("settings");
  if (!limits) {
    return (
      <SettingsRow label={t(($) => $.model_api.connection.limits)}>
        <ReadOnlyValue value="" />
      </SettingsRow>
    );
  }
  return (
    <>
      <SettingsRow label={t(($) => $.model_api.connection.limit_concurrency)}>
        <ReadOnlyValue value={String(limits.max_concurrency)} />
      </SettingsRow>
      <SettingsRow label={t(($) => $.model_api.connection.limit_rpm)}>
        <ReadOnlyValue value={String(limits.max_requests_per_minute)} />
      </SettingsRow>
      <SettingsRow label={t(($) => $.model_api.connection.limit_cost)}>
        <ReadOnlyValue value={String(limits.max_cost_per_call_micros)} />
      </SettingsRow>
    </>
  );
}

function ProfilesRows({ view }: { view: TenantModelApiView | WorkspaceModelApiView }) {
  const { t } = useT("settings");
  const defaultEntries = Object.entries(view.default_profiles);
  return (
    <SettingsCard>
      {view.profiles.length === 0 ? (
        <div className="px-4 py-3 text-caption leading-5 text-muted-foreground">
          {t(($) => $.model_api.profiles.empty)}
        </div>
      ) : (
        view.profiles.map((profile) => (
          <div
            key={profile.id}
            className="space-y-1.5 px-4 py-3"
            data-testid="model-api-profile"
          >
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <span className="text-label font-medium text-foreground">
                {profile.label.length > 0 ? profile.label : profile.id}
              </span>
              <span className="font-mono text-caption text-muted-foreground">
                {profile.id}
              </span>
              <span className="text-caption text-muted-foreground">
                {profile.enabled
                  ? t(($) => $.model_api.profiles.enabled)
                  : t(($) => $.model_api.profiles.disabled)}
              </span>
            </div>
            <div className="flex flex-wrap gap-x-4 gap-y-0.5 text-caption leading-5 text-muted-foreground">
              <span>
                {t(($) => $.model_api.profiles.model)}: {profile.model}
              </span>
              <span>
                {t(($) => $.model_api.profiles.steps)}:{" "}
                {profile.steps.map((step, index) => (
                  <React.Fragment key={step}>
                    {index > 0 ? ", " : null}
                    <StepLabel step={step} />
                  </React.Fragment>
                ))}
              </span>
              <span>
                {t(($) => $.model_api.profiles.limit_input)}:{" "}
                {profile.max_input_bytes}
              </span>
              <span>
                {t(($) => $.model_api.profiles.limit_output)}:{" "}
                {profile.max_output_tokens}
              </span>
              <span>
                {t(($) => $.model_api.profiles.limit_cost)}:{" "}
                {profile.max_cost_per_call_micros}
              </span>
            </div>
          </div>
        ))
      )}
      <div className="space-y-1.5 px-4 py-3">
        <div className="text-label font-medium text-foreground">
          {t(($) => $.model_api.profiles.defaults_title)}
        </div>
        {defaultEntries.length === 0 ? (
          <div className="text-caption leading-5 text-muted-foreground">
            {t(($) => $.model_api.profiles.defaults_empty)}
          </div>
        ) : (
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-caption leading-5 text-muted-foreground">
            {defaultEntries.map(([step, profileId]) => (
              <span key={step} data-testid="model-api-default-profile">
                <StepLabel step={step} />: {profileId}
              </span>
            ))}
          </div>
        )}
      </div>
    </SettingsCard>
  );
}

function SectionAnnouncement({
  retrying,
  isError,
  data,
}: {
  retrying: boolean;
  isError: boolean;
  data: { configured: boolean } | undefined;
}) {
  const { t } = useT("settings");
  const message = retrying
    ? t(($) => $.model_api.announce.retrying)
    : isError
      ? t(($) => $.model_api.announce.failed)
      : data
        ? data.configured
          ? t(($) => $.model_api.announce.loaded)
          : t(($) => $.model_api.announce.empty)
        : t(($) => $.model_api.announce.loading);
  return (
    <div role="status" aria-live="polite" className="sr-only">
      {message}
    </div>
  );
}

function ForbiddenCard() {
  const { t } = useT("settings");
  return (
    <SettingsCard>
      <div
        role="alert"
        className="flex items-start gap-2 px-4 py-3 text-label text-foreground"
      >
        <LockKeyhole
          aria-hidden="true"
          className="mt-0.5 size-4 shrink-0 text-muted-foreground"
        />
        <div className="min-w-0">
          <div className="font-medium">
            {t(($) => $.model_api.forbidden_title)}
          </div>
          <div className="mt-0.5 text-caption leading-5 text-muted-foreground">
            {t(($) => $.model_api.forbidden_description)}
          </div>
        </div>
      </div>
    </SettingsCard>
  );
}

function LoadingCard() {
  const { t } = useT("settings");
  return (
    <SettingsSkeleton label={t(($) => $.model_api.loading)}>
      <SettingsSkeletonRow
        title={t(($) => $.model_api.meta.scope)}
        control={
          <span className="block h-4 w-16 rounded bg-muted" aria-hidden="true" />
        }
      />
      <SettingsSkeletonRow
        title={t(($) => $.model_api.meta.status)}
        control={
          <span className="block h-4 w-16 rounded bg-muted" aria-hidden="true" />
        }
      />
      <SettingsSkeletonRow
        title={t(($) => $.model_api.meta.generation)}
        control={
          <span className="block h-4 w-10 rounded bg-muted" aria-hidden="true" />
        }
      />
    </SettingsSkeleton>
  );
}

function EnterpriseProjectionSection({
  userId,
  tenantId,
  recheckKey,
}: {
  userId: string;
  tenantId: string;
  recheckKey: string;
}) {
  const { t } = useT("settings");
  const queryClient = useQueryClient();
  const [denied, setDenied] = useState(false);
  const query = useQuery(
    tenantModelApiOptions({
      userId,
      tenantId,
      enabled: !denied,
    }),
  );
  const [retrying, setRetrying] = useState(false);
  const [focusTick, setFocusTick] = useState(0);
  const contentRef = useRef<HTMLDivElement>(null);
  const data = query.data;
  const deniedError = query.isError && isDeniedError(query.error);

  useEffect(() => {
    setDenied(false);
  }, [recheckKey, tenantId, userId]);

  useEffect(() => {
    if (deniedError && !denied) setDenied(true);
  }, [denied, deniedError]);

  useEffect(() => {
    if (!denied) return;
    clearModelApiQuery(queryClient, modelApiKeys.tenant(userId, tenantId));
  }, [denied, queryClient, tenantId, userId]);

  useEffect(() => {
    if (focusTick === 0) return;
    contentRef.current?.focus();
  }, [focusTick]);

  const onRetry = () => {
    if (retrying) return;
    setRetrying(true);
    void query.refetch().finally(() => {
      setRetrying(false);
      setFocusTick((n) => n + 1);
    });
  };

  if (denied || deniedError) {
    return (
      <SettingsSection
        title={t(($) => $.model_api.section_enterprise_title)}
        description={t(($) => $.model_api.section_enterprise_description)}
      >
        <div
          ref={contentRef}
          tabIndex={-1}
          data-testid="model-api-enterprise"
          className="scroll-mt-6 space-y-2.5"
        >
          <ForbiddenCard />
        </div>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection
      title={t(($) => $.model_api.section_enterprise_title)}
      description={t(($) => $.model_api.section_enterprise_description)}
    >
      <SectionAnnouncement
        retrying={retrying}
        isError={query.isError}
        data={data}
      />
      <div
        ref={contentRef}
        tabIndex={-1}
        data-testid="model-api-enterprise"
        className="scroll-mt-6 space-y-2.5"
      >
        {data && query.isError ? (
          <SettingsLoadError
            message={t(($) => $.model_api.stale_data)}
            retryLabel={t(($) => $.model_api.retry)}
            retrying={retrying || query.isFetching}
            onRetry={onRetry}
          />
        ) : null}
        {!data && (query.isError || retrying) ? (
          <SettingsLoadError
            message={t(($) => $.model_api.load_failed)}
            retryLabel={t(($) => $.model_api.retry)}
            retrying={retrying || query.isFetching}
            onRetry={onRetry}
          />
        ) : query.isLoading && !data ? (
          <LoadingCard />
        ) : data ? (
          <>
            <OverviewCard scope="enterprise" view={data} />
            {!data.configured ? (
              <SettingsInfoNote icon={<Building2 aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />}>
                <span className="font-medium text-foreground">
                  {t(($) => $.model_api.empty_title)}
                </span>
                <span className="mx-1.5 text-faint-foreground">·</span>
                <span>{t(($) => $.model_api.empty_description)}</span>
              </SettingsInfoNote>
            ) : (
              <SettingsCard>
                <SettingsRow label={t(($) => $.model_api.connection.base_url)}>
                  <ReadOnlyValue value={data.base_url} />
                </SettingsRow>
                <SettingsRow label={t(($) => $.model_api.connection.environment)}>
                  <ReadOnlyValue value={data.environment} />
                </SettingsRow>
                <SettingsRow label={t(($) => $.model_api.connection.egress_permit)}>
                  <BooleanLabel value={data.egress_permit} />
                </SettingsRow>
                <SettingsRow label={t(($) => $.model_api.connection.secret)}>
                  <span className="text-label text-foreground">
                    {data.secret_configured
                      ? t(($) => $.model_api.connection.secret_configured)
                      : t(($) => $.model_api.connection.secret_not_configured)}
                  </span>
                </SettingsRow>
                <LimitsRows limits={data.limits} />
              </SettingsCard>
            )}
            {data.configured ? <ProfilesRows view={data} /> : null}
          </>
        ) : null}
      </div>
    </SettingsSection>
  );
}

function ChoiceRows({
  choices,
  invalidSteps,
}: {
  choices: Record<string, string>;
  invalidSteps: string[];
}) {
  const { t } = useT("settings");
  const entries = Object.entries(choices);
  return (
    <>
      {entries.length === 0 ? (
        <div className="px-4 py-3 text-caption leading-5 text-muted-foreground">
          {t(($) => $.model_api.choices.empty)}
        </div>
      ) : (
        entries.map(([step, profileId]) => (
          <div
            key={step}
            className="flex min-h-12 flex-wrap items-center justify-between gap-x-6 gap-y-1 px-4 py-2.5"
            data-testid="model-api-choice"
          >
            <span className="text-label text-foreground">
              <StepLabel step={step} />
            </span>
            <span className="text-label text-foreground">
              {profileId.length > 0 ? (
                profileId
              ) : (
                <>{t(($) => $.model_api.choices.inherited)}</>
              )}
            </span>
          </div>
        ))
      )}
      {invalidSteps.length > 0 ? (
        <div
          role="alert"
          className="flex items-start gap-2 px-4 py-3 text-caption leading-5 text-foreground"
          data-testid="model-api-invalid-steps"
        >
          <AlertTriangle
            aria-hidden="true"
            className="mt-0.5 size-4 shrink-0 text-destructive"
          />
          <div className="min-w-0">
            <div className="font-medium">
              {t(($) => $.model_api.choices.invalid_title)}
            </div>
            <div className="mt-0.5 text-muted-foreground">
              <span>{t(($) => $.model_api.choices.invalid_steps)}: </span>
              {invalidSteps.map((step, index) => (
                <React.Fragment key={step}>
                  {index > 0 ? ", " : null}
                  <StepLabel step={step} />
                </React.Fragment>
              ))}
            </div>
          </div>
        </div>
      ) : null}
    </>
  );
}

function WorkspaceProjectionSection({
  userId,
  tenantId,
  workspaceId,
  recheckKey,
}: {
  userId: string;
  tenantId: string;
  workspaceId: string;
  recheckKey: string;
}) {
  const { t } = useT("settings");
  const queryClient = useQueryClient();
  const [denied, setDenied] = useState(false);
  const query = useQuery(
    workspaceModelApiOptions({
      userId,
      tenantId,
      workspaceId,
      enabled: !denied,
    }),
  );
  const [retrying, setRetrying] = useState(false);
  const [focusTick, setFocusTick] = useState(0);
  const contentRef = useRef<HTMLDivElement>(null);
  const data = query.data;
  const deniedError = query.isError && isDeniedError(query.error);

  useEffect(() => {
    setDenied(false);
  }, [recheckKey, tenantId, userId, workspaceId]);

  useEffect(() => {
    if (deniedError && !denied) setDenied(true);
  }, [denied, deniedError]);

  useEffect(() => {
    if (!denied) return;
    clearModelApiQuery(
      queryClient,
      modelApiKeys.workspace(userId, tenantId, workspaceId),
    );
  }, [denied, queryClient, tenantId, userId, workspaceId]);

  useEffect(() => {
    if (focusTick === 0) return;
    contentRef.current?.focus();
  }, [focusTick]);

  const onRetry = () => {
    if (retrying) return;
    setRetrying(true);
    void query.refetch().finally(() => {
      setRetrying(false);
      setFocusTick((n) => n + 1);
    });
  };

  if (denied || deniedError) {
    return (
      <SettingsSection
        title={t(($) => $.model_api.section_workspace_title)}
        description={t(($) => $.model_api.section_workspace_description)}
      >
        <div
          ref={contentRef}
          tabIndex={-1}
          data-testid="model-api-workspace"
          className="scroll-mt-6 space-y-2.5"
        >
          <ForbiddenCard />
        </div>
      </SettingsSection>
    );
  }

  return (
    <SettingsSection
      title={t(($) => $.model_api.section_workspace_title)}
      description={t(($) => $.model_api.section_workspace_description)}
    >
      <SectionAnnouncement
        retrying={retrying}
        isError={query.isError}
        data={data}
      />
      <div
        ref={contentRef}
        tabIndex={-1}
        data-testid="model-api-workspace"
        className="scroll-mt-6 space-y-2.5"
      >
        <SettingsInfoNote icon={<LockKeyhole aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />}>
          {t(($) => $.model_api.workspace_read_only_notice)}
        </SettingsInfoNote>
        {data && query.isError ? (
          <SettingsLoadError
            message={t(($) => $.model_api.stale_data)}
            retryLabel={t(($) => $.model_api.retry)}
            retrying={retrying || query.isFetching}
            onRetry={onRetry}
          />
        ) : null}
        {!data && (query.isError || retrying) ? (
          <SettingsLoadError
            message={t(($) => $.model_api.load_failed)}
            retryLabel={t(($) => $.model_api.retry)}
            retrying={retrying || query.isFetching}
            onRetry={onRetry}
          />
        ) : query.isLoading && !data ? (
          <LoadingCard />
        ) : data ? (
          <>
            <OverviewCard scope="workspace" view={data} />
            {!data.configured ? (
              <SettingsInfoNote icon={<Building2 aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />}>
                <span className="font-medium text-foreground">
                  {t(($) => $.model_api.empty_title)}
                </span>
                <span className="mx-1.5 text-faint-foreground">·</span>
                <span>{t(($) => $.model_api.empty_description)}</span>
              </SettingsInfoNote>
            ) : (
              <>
                <SettingsCard>
                  <SettingsRow label={t(($) => $.model_api.connection.base_url)}>
                    <ReadOnlyValue value={data.base_url} />
                  </SettingsRow>
                  <SettingsRow label={t(($) => $.model_api.connection.environment)}>
                    <ReadOnlyValue value={data.environment} />
                  </SettingsRow>
                  <LimitsRows limits={data.limits} />
                </SettingsCard>
                <ProfilesRows view={data} />
                <SettingsCard>
                  <div className="px-4 py-3">
                    <div className="text-label font-medium text-foreground">
                      {t(($) => $.model_api.choices.title)}
                    </div>
                    <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
                      {t(($) => $.model_api.choices.description)}
                    </div>
                  </div>
                  <ChoiceRows
                    choices={data.choices}
                    invalidSteps={data.invalid_steps}
                  />
                </SettingsCard>
              </>
            )}
          </>
        ) : null}
      </div>
    </SettingsSection>
  );
}

export function ModelApiTab() {
  const { t } = useT("settings");
  const scope = useModelApiScope();
  const { access } = scope;
  // Only a real identity or capability change re-opens a denied projection.
  const recheckKey = [
    access.userId ?? "",
    access.tenantId ?? "",
    access.workspaceId ?? "",
    access.canViewTenant ? "t" : "-",
    access.canViewWorkspace ? "w" : "-",
  ].join("|");

  const shell = (children: React.ReactNode) => (
    <SettingsTab
      title={t(($) => $.model_api.title)}
      description={t(($) => $.model_api.description)}
    >
      {children}
    </SettingsTab>
  );

  if (scope.surface === "tenant") {
    if (access.status === "loading") {
      return shell(<LoadingCard />);
    }
    if (
      !access.userId ||
      !scope.tenantId ||
      !access.canViewTenant
    ) {
      return shell(<ForbiddenCard />);
    }
    return shell(
      <EnterpriseProjectionSection
        userId={access.userId}
        tenantId={scope.tenantId}
        recheckKey={recheckKey}
      />,
    );
  }

  if (access.status === "loading") {
    return shell(<LoadingCard />);
  }
  if (!access.canViewAny || !access.userId || !access.tenantId) {
    return shell(<ForbiddenCard />);
  }
  return shell(
    <>
      {access.canViewTenant ? (
        <EnterpriseProjectionSection
          userId={access.userId}
          tenantId={access.tenantId}
          recheckKey={recheckKey}
        />
      ) : null}
      {access.canViewWorkspace && access.workspaceId ? (
        <WorkspaceProjectionSection
          userId={access.userId}
          tenantId={access.tenantId}
          workspaceId={access.workspaceId}
          recheckKey={recheckKey}
        />
      ) : null}
    </>,
  );
}
