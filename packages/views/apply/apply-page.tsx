"use client";

import * as React from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertCircle, CheckCircle2, Mail, Send } from "@multica/ui/icons";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useAuthStore } from "@multica/core/auth";
import { useTenantConfig } from "@multica/core/config";
import { paths } from "@multica/core/paths";
import {
  myOnboardingApplicationOptions,
  useCreateOnboardingApplication,
  useSendOnboardingVerification,
  useSubmitOnboardingApplication,
  useUpdateOnboardingApplication,
  useVerifyOnboardingCode,
} from "@multica/core/tenant";
import type {
  OnboardingApplication,
  OnboardingVerificationSendResponse,
} from "@multica/core/tenant/schema";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import {
  ErrorNotice,
  InlineSpinner,
  LoadingBlock,
  MigrationModeBanner,
  PageHeader,
  TenantStatusBadge,
  useTenantErrorText,
} from "../tenant/shared";

type Step = "company" | "verify" | "review" | "status";

interface FormState {
  company_name: string;
  contact_name: string;
  contact_email: string;
  contact_phone: string;
  note: string;
}

const EMPTY_FORM: FormState = {
  company_name: "",
  contact_name: "",
  contact_email: "",
  contact_phone: "",
  note: "",
};

function formFromApplication(app: OnboardingApplication | null): FormState {
  if (!app) return EMPTY_FORM;
  return {
    company_name: app.company_name,
    contact_name: app.contact_name,
    contact_email: app.contact_email,
    contact_phone: app.contact_phone,
    note: app.note ?? "",
  };
}

function cooldownSeconds(nextSendAt: string | null | undefined, now: number): number {
  if (!nextSendAt) return 0;
  const target = new Date(nextSendAt).getTime();
  if (Number.isNaN(target)) return 0;
  return Math.max(0, Math.ceil((target - now) / 1000));
}

function ChannelCard({
  channel,
  label,
  target,
  verified,
  sendInfo,
  applicationId,
}: {
  channel: "email" | "phone";
  label: string;
  target: string;
  verified: boolean;
  sendInfo?: OnboardingVerificationSendResponse;
  applicationId: string;
}) {
  const { t } = useT("tenant");
  const errorText = useTenantErrorText();
  const send = useSendOnboardingVerification(applicationId);
  const verify = useVerifyOnboardingCode(applicationId);
  const [code, setCode] = React.useState("");
  const [now, setNow] = React.useState(() => Date.now());
  const [error, setError] = React.useState<unknown>(null);
  const cooldown = cooldownSeconds(send.data?.next_send_at ?? sendInfo?.next_send_at, now);

  React.useEffect(() => {
    if (cooldown <= 0) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [cooldown]);

  async function handleSend() {
    setError(null);
    try {
      const result = await send.mutateAsync(channel);
      setNow(Date.now());
      void result;
    } catch (err) {
      setError(err);
    }
  }

  async function handleVerify() {
    setError(null);
    try {
      await verify.mutateAsync({ channel, code: code.trim() });
      setCode("");
    } catch (err) {
      setError(err);
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          {channel === "email" ? <Mail className="size-4" /> : <Send className="size-4" />}
          {label}
          {verified ? (
            <Badge variant="success" className="ml-auto">
              <CheckCircle2 />
              {t(($) => $.apply.verified)}
            </Badge>
          ) : (
            <Badge variant="neutral" className="ml-auto">
              {t(($) => $.apply.pending)}
            </Badge>
          )}
        </CardTitle>
        <CardDescription>{target}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {!verified ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={handleSend}
                disabled={send.isPending || cooldown > 0}
              >
                {send.isPending ? <InlineSpinner /> : null}
                {cooldown > 0
                  ? t(($) => $.apply.resendIn, { seconds: cooldown })
                  : t(($) => $.apply.sendCode)}
              </Button>
              {send.data?.mode === "log" ? (
                <span className="text-caption text-muted-foreground">
                  {t(($) => $.config.channelLogMode)}
                </span>
              ) : null}
            </div>
            <div className="flex flex-wrap items-end gap-2">
              <div className="flex min-w-40 flex-1 flex-col gap-1.5">
                <Label htmlFor={`verify-code-${channel}`}>{t(($) => $.apply.codePlaceholder)}</Label>
                <Input
                  id={`verify-code-${channel}`}
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  maxLength={8}
                  value={code}
                  placeholder={t(($) => $.apply.codePlaceholder)}
                  onChange={(event) => setCode(event.target.value)}
                />
              </div>
              <Button
                size="sm"
                onClick={handleVerify}
                disabled={verify.isPending || code.trim().length === 0}
              >
                {verify.isPending ? <InlineSpinner /> : null}
                {t(($) => $.apply.verify)}
              </Button>
            </div>
          </>
        ) : null}
        {error ? (
          <Alert variant="destructive">
            <AlertDescription>{errorText(error)}</AlertDescription>
          </Alert>
        ) : null}
      </CardContent>
    </Card>
  );
}

function StatusView({
  application,
  onResubmit,
}: {
  application: OnboardingApplication;
  onResubmit: () => void;
}) {
  const { t } = useT("tenant");
  const status = application.status;
  const description =
    status === "pending_verification"
      ? t(($) => $.apply.pendingVerificationDesc)
      : status === "pending_review"
        ? t(($) => $.apply.pendingReviewDesc)
        : status === "pending_admin"
          ? t(($) => $.apply.pendingAdminDesc)
          : status === "rejected"
            ? t(($) => $.apply.rejectedDesc)
            : status === "active"
              ? t(($) => $.apply.activeDesc)
              : status === "suspended"
                ? t(($) => $.apply.suspendedDesc)
                : t(($) => $.tenant.companyInfo);
  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader>
          <CardTitle className="flex flex-wrap items-center gap-2">
            {application.company_name}
            <TenantStatusBadge status={status} />
          </CardTitle>
          <CardDescription>{description}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-3 text-body">
          {application.submitted_at ? (
            <p className="text-muted-foreground">
              {t(($) => $.apply.submittedAt)}: {application.submitted_at}
            </p>
          ) : null}
          {status === "rejected" && application.review_note ? (
            <Alert variant="destructive">
              <AlertTitle>{t(($) => $.apply.rejectionReason)}</AlertTitle>
              <AlertDescription>{application.review_note}</AlertDescription>
            </Alert>
          ) : null}
          <dl className="grid gap-2 sm:grid-cols-2">
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactName)}</dt>
              <dd>{application.contact_name}</dd>
            </div>
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactEmail)}</dt>
              <dd>{application.contact_email}</dd>
            </div>
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactPhone)}</dt>
              <dd>{application.contact_phone}</dd>
            </div>
          </dl>
          <div className="flex flex-wrap gap-2">
            {status === "rejected" ? (
              <Button onClick={onResubmit}>{t(($) => $.apply.resubmit)}</Button>
            ) : null}
            {status === "active" ? (
              <>
                <Button render={<AppLink href={paths.tenants()} />} nativeButton={false}>
                  {t(($) => $.apply.goToConsole)}
                </Button>
                <Button variant="outline" render={<AppLink href={paths.root()} />} nativeButton={false}>
                  {t(($) => $.apply.goToApp)}
                </Button>
              </>
            ) : null}
            {status === "pending_verification" ? (
              <Button variant="outline" onClick={onResubmit}>
                {t(($) => $.apply.edit)}
              </Button>
            ) : null}
          </div>
        </CardContent>
      </Card>
    </div>
  );
}

function SignInGate() {
  const { t } = useT("tenant");
  const next = encodeURIComponent(paths.apply());
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t(($) => $.apply.signInRequired)}</CardTitle>
      </CardHeader>
      <CardContent>
        <Button render={<AppLink href={`${paths.login()}?next=${next}`} />} nativeButton={false}>
          {t(($) => $.apply.signIn)}
        </Button>
      </CardContent>
    </Card>
  );
}

export function ApplyPage() {
  const { t } = useT("tenant");
  const tenantConfig = useTenantConfig();
  const user = useAuthStore((s) => s.user);
  const authLoading = useAuthStore((s) => s.isLoading);
  const { data: application, isLoading, error, refetch } = useQuery({
    ...myOnboardingApplicationOptions(),
    enabled: !!user && tenantConfig.tenant_mode === "tenant" && tenantConfig.onboarding_enabled,
  });
  const createMutation = useCreateOnboardingApplication();
  const updateMutation = useUpdateOnboardingApplication(application?.id ?? "");
  const submitMutation = useSubmitOnboardingApplication(application?.id ?? "");

  const [step, setStep] = React.useState<Step>("company");
  const [form, setForm] = React.useState<FormState>(EMPTY_FORM);
  const [formError, setFormError] = React.useState<unknown>(null);
  const [editing, setEditing] = React.useState(false);
  const hydrated = React.useRef(false);

  React.useEffect(() => {
    if (hydrated.current || application === undefined) return;
    hydrated.current = true;
    setForm(formFromApplication(application ?? null));
    if (!application) {
      setStep("company");
    } else if (application.status === "pending_verification") {
      setStep("verify");
    } else {
      setStep("status");
    }
  }, [application]);

  function updateField<K extends keyof FormState>(key: K, value: FormState[K]) {
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  async function saveCompany(): Promise<OnboardingApplication | null> {
    setFormError(null);
    const payload = {
      company_name: form.company_name.trim(),
      contact_name: form.contact_name.trim(),
      contact_email: form.contact_email.trim(),
      contact_phone: form.contact_phone.trim(),
      note: form.note.trim() || undefined,
    };
    try {
      if (application) {
        const updated = await updateMutation.mutateAsync(payload);
        await refetch();
        return updated;
      }
      const created = await createMutation.mutateAsync(payload);
      return created;
    } catch (err) {
      setFormError(err);
      return null;
    }
  }

  async function handleContinueCompany() {
    const saved = await saveCompany();
    if (!saved) return;
    setEditing(false);
    setStep("verify");
  }

  async function handleSubmit() {
    setFormError(null);
    try {
      await submitMutation.mutateAsync();
      await refetch();
      setStep("status");
    } catch (err) {
      setFormError(err);
    }
  }

  const formValid =
    form.company_name.trim().length > 0 &&
    form.contact_name.trim().length > 0 &&
    form.contact_email.trim().length > 0 &&
    form.contact_phone.trim().length > 0;

  const savePending = createMutation.isPending || updateMutation.isPending;

  let body: React.ReactNode;
  if (authLoading) {
    body = <LoadingBlock />;
  } else if (!user) {
    body = <SignInGate />;
  } else if (
    !tenantConfig.onboarding_enabled ||
    tenantConfig.tenant_mode !== "tenant"
  ) {
    body = (
      <div className="flex flex-col gap-4">
        <Alert variant="destructive">
          <AlertCircle className="size-4" />
          <AlertDescription>{t(($) => $.errors.tenant_mode_unavailable)}</AlertDescription>
        </Alert>
        {tenantConfig.tenant_mode !== "legacy" ? <MigrationModeBanner /> : null}
      </div>
    );
  } else if (isLoading) {
    body = <LoadingBlock />;
  } else if (error) {
    body = <ErrorNotice error={error} onRetry={() => void refetch()} />;
  } else if (application && step === "status" && !editing) {
    body = (
      <StatusView
        application={application}
        onResubmit={() => {
          setEditing(true);
          setForm(formFromApplication(application));
          setStep(application.status === "pending_verification" ? "verify" : "company");
        }}
      />
    );
  } else if (step === "company") {
    body = (
      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.apply.companyTitle)}</CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="apply-company">{t(($) => $.apply.companyName)}</Label>
              <Input
                id="apply-company"
                value={form.company_name}
                onChange={(e) => updateField("company_name", e.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="apply-contact">{t(($) => $.apply.contactName)}</Label>
              <Input
                id="apply-contact"
                value={form.contact_name}
                onChange={(e) => updateField("contact_name", e.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="apply-email">{t(($) => $.apply.contactEmail)}</Label>
              <Input
                id="apply-email"
                type="email"
                value={form.contact_email}
                onChange={(e) => updateField("contact_email", e.target.value)}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="apply-phone">{t(($) => $.apply.contactPhone)}</Label>
              <Input
                id="apply-phone"
                type="tel"
                value={form.contact_phone}
                onChange={(e) => updateField("contact_phone", e.target.value)}
              />
            </div>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="apply-note">
              {t(($) => $.apply.note)}{" "}
              <span className="text-muted-foreground">({t(($) => $.common.optional)})</span>
            </Label>
            <Textarea
              id="apply-note"
              value={form.note}
              placeholder={t(($) => $.apply.notePlaceholder)}
              onChange={(e) => updateField("note", e.target.value)}
            />
          </div>
          {formError ? <ErrorNotice error={formError} /> : null}
          <div className="flex justify-end gap-2">
            {application ? (
              <Button
                variant="outline"
                onClick={() => {
                  setEditing(false);
                  setStep(application.status === "pending_verification" ? "verify" : "status");
                }}
              >
                {t(($) => $.common.cancel)}
              </Button>
            ) : null}
            <Button onClick={handleContinueCompany} disabled={!formValid || savePending}>
              {savePending ? <InlineSpinner /> : null}
              {t(($) => $.apply.continue)}
            </Button>
          </div>
        </CardContent>
      </Card>
    );
  } else if (step === "verify" && application) {
    const bothVerified = application.email_verified && application.phone_verified;
    body = (
      <div className="flex flex-col gap-4">
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.apply.verifyTitle)}</CardTitle>
            <CardDescription>{t(($) => $.apply.verifyDesc)}</CardDescription>
          </CardHeader>
        </Card>
        <ChannelCard
          channel="email"
          label={t(($) => $.apply.contactEmail)}
          target={application.contact_email}
          verified={application.email_verified}
          applicationId={application.id}
        />
        <ChannelCard
          channel="phone"
          label={t(($) => $.apply.contactPhone)}
          target={application.contact_phone}
          verified={application.phone_verified}
          applicationId={application.id}
        />
        {!bothVerified ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.apply.bothRequired)}</p>
        ) : null}
        <div className="flex justify-between gap-2">
          <Button variant="outline" onClick={() => setStep("company")}>
            {t(($) => $.common.back)}
          </Button>
          <Button disabled={!bothVerified} onClick={() => setStep("review")}>
            {t(($) => $.apply.continue)}
          </Button>
        </div>
      </div>
    );
  } else if (step === "review" && application) {
    body = (
      <Card>
        <CardHeader>
          <CardTitle>{t(($) => $.apply.reviewTitle)}</CardTitle>
          <CardDescription>{t(($) => $.apply.reviewDesc)}</CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <dl className="grid gap-3 sm:grid-cols-2">
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.companyName)}</dt>
              <dd>{application.company_name}</dd>
            </div>
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactName)}</dt>
              <dd>{application.contact_name}</dd>
            </div>
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactEmail)}</dt>
              <dd>
                {application.contact_email}{" "}
                <Badge variant={application.email_verified ? "success" : "neutral"}>
                  {application.email_verified ? t(($) => $.apply.verified) : t(($) => $.apply.pending)}
                </Badge>
              </dd>
            </div>
            <div>
              <dt className="text-caption text-muted-foreground">{t(($) => $.apply.contactPhone)}</dt>
              <dd>
                {application.contact_phone}{" "}
                <Badge variant={application.phone_verified ? "success" : "neutral"}>
                  {application.phone_verified ? t(($) => $.apply.verified) : t(($) => $.apply.pending)}
                </Badge>
              </dd>
            </div>
            {application.note ? (
              <div className="sm:col-span-2">
                <dt className="text-caption text-muted-foreground">{t(($) => $.apply.note)}</dt>
                <dd>{application.note}</dd>
              </div>
            ) : null}
          </dl>
          {formError ? <ErrorNotice error={formError} /> : null}
          <div className="flex justify-between gap-2">
            <Button variant="outline" onClick={() => setStep("verify")}>
              {t(($) => $.apply.edit)}
            </Button>
            <Button
              onClick={handleSubmit}
              disabled={
                submitMutation.isPending ||
                !application.email_verified ||
                !application.phone_verified
              }
            >
              {submitMutation.isPending ? <InlineSpinner /> : null}
              {t(($) => $.apply.submit)}
            </Button>
          </div>
        </CardContent>
      </Card>
    );
  } else {
    body = (
      <div className="flex flex-col gap-4">
        <Card>
          <CardHeader>
            <CardTitle>{t(($) => $.apply.noneTitle)}</CardTitle>
            <CardDescription>{t(($) => $.apply.noneDesc)}</CardDescription>
          </CardHeader>
          <CardContent>
            <Button
              onClick={() => {
                setForm(EMPTY_FORM);
                setStep("company");
              }}
            >
              {t(($) => $.apply.start)}
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="mx-auto flex w-full max-w-3xl flex-col gap-6 p-6">
      <PageHeader
        title={t(($) => $.apply.title)}
        subtitle={t(($) => $.apply.subtitle)}
        back={
          user ? (
            <AppLink href={paths.root()} className="hover:underline">
              {t(($) => $.nav.backToApp)}
            </AppLink>
          ) : undefined
        }
      />
      {body}
    </div>
  );
}

export { StatusView as ApplyStatusView };
