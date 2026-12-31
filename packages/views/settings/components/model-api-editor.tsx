"use client";

import React, { useEffect, useId, useMemo, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  createModelApiIdempotencyKey,
  formatModelApiIfMatch,
  isModelApiUuid,
  MODEL_API_REASONS,
  modelApiApi,
  modelApiErrorInfo,
  type ModelApiErrorInfo,
  type ModelApiProfileInput,
  type ModelApiReason,
  type TenantModelApiSavePayload,
  type TenantModelApiView,
} from "@multica/core/model-api";
import { AlertCircle, AlertTriangle, Loader2 } from "@multica/ui/icons";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  buildSavePayload,
  compareWithLatest,
  computeSaveImpact,
  draftFromView,
  draftSignature,
  MODEL_API_STEPS,
  newProfileDraft,
  validateTenantDraft,
  type DraftFieldErrors,
  type LimitsDraft,
  type ModelApiStep,
  type ProfileDraft,
  type TenantDraft,
  type TenantDraftComparison,
  type ValidationCode,
} from "./model-api-form";
import {
  SettingsCard,
  SettingsRow,
  SettingsSaveState,
  type SettingsSaveStatus,
} from "./settings-layout";

function useStepLabel() {
  const { t } = useT("settings");
  return (step: string): string => {
    switch (step) {
      case "epic":
        return t(($) => $.model_api.steps.epic);
      case "story":
        return t(($) => $.model_api.steps.story);
      case "issue":
        return t(($) => $.model_api.steps.issue);
      default:
        return step;
    }
  };
}

function ValidationMessage({ code }: { code: ValidationCode }) {
  const { t } = useT("settings");
  switch (code) {
    case "required":
      return <>{t(($) => $.model_api.validation.required)}</>;
    case "invalid_url":
      return <>{t(($) => $.model_api.validation.invalid_url)}</>;
    case "invalid_integer":
      return <>{t(($) => $.model_api.validation.invalid_integer)}</>;
    case "invalid_profile_id":
      return <>{t(($) => $.model_api.validation.invalid_profile_id)}</>;
    case "duplicate_profile_id":
      return <>{t(($) => $.model_api.validation.duplicate_profile_id)}</>;
    case "invalid_length":
      return <>{t(($) => $.model_api.validation.invalid_length)}</>;
    case "steps_required":
      return <>{t(($) => $.model_api.validation.steps_required)}</>;
    case "cost_exceeds_limit":
      return <>{t(($) => $.model_api.validation.cost_exceeds_limit)}</>;
    case "default_invalid":
      return <>{t(($) => $.model_api.validation.default_invalid)}</>;
    case "default_required":
      return <>{t(($) => $.model_api.validation.default_required)}</>;
    case "too_many_profiles":
      return <>{t(($) => $.model_api.validation.too_many_profiles)}</>;
  }
}

function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  confirmLabel,
  cancelLabel,
  pending,
  onConfirm,
  testId,
  confirmTestId,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  children?: React.ReactNode;
  confirmLabel: string;
  cancelLabel: string;
  pending: boolean;
  onConfirm: () => void;
  testId?: string;
  confirmTestId?: string;
}) {
  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!next && pending) return;
        onOpenChange(next);
      }}
    >
      <AlertDialogContent data-testid={testId}>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        {children}
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>{cancelLabel}</AlertDialogCancel>
          <AlertDialogAction
            type="button"
            disabled={pending}
            onClick={onConfirm}
            data-testid={confirmTestId}
          >
            {pending ? (
              <Loader2
                className="size-4 animate-spin motion-reduce:animate-none"
                aria-hidden="true"
              />
            ) : null}
            {confirmLabel}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function FormRow({
  id,
  label,
  error,
  children,
}: {
  id: string;
  label: React.ReactNode;
  error?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <div className="flex flex-col gap-4 px-4 py-3 sm:flex-row sm:items-start sm:justify-between sm:gap-6">
      <div className="min-w-0 flex-1">
        <label
          htmlFor={id}
          className="text-label font-medium leading-5 text-foreground"
        >
          {label}
        </label>
        {error ? (
          <div
            id={`${id}-error`}
            className="mt-0.5 text-caption leading-4 text-destructive"
          >
            {error}
          </div>
        ) : null}
      </div>
      <div className="w-full shrink-0 sm:w-64">{children}</div>
    </div>
  );
}

function ProfileField({
  id,
  label,
  error,
  children,
  className,
}: {
  id: string;
  label: React.ReactNode;
  error?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("min-w-0 space-y-1", className)}>
      <label
        htmlFor={id}
        className="block text-caption font-medium leading-4 text-foreground"
      >
        {label}
      </label>
      {children}
      {error ? (
        <p
          id={`${id}-error`}
          className="text-caption leading-4 text-destructive"
        >
          {error}
        </p>
      ) : null}
    </div>
  );
}

function ProfileSummary({ profile }: { profile: ModelApiProfileInput }) {
  const { t } = useT("settings");
  const stepLabel = useStepLabel();
  const steps =
    profile.steps.length > 0
      ? profile.steps.map(stepLabel).join(", ")
      : t(($) => $.model_api.editor.compare_not_set);
  const status = profile.enabled
    ? t(($) => $.model_api.profiles.enabled)
    : t(($) => $.model_api.profiles.disabled);
  return (
    <span>
      {profile.label} · {profile.model} · {steps} · {status} ·{" "}
      {profile.max_input_bytes}/{profile.max_output_tokens}/
      {profile.max_cost_per_call_micros}
    </span>
  );
}

function CompareTable({
  comparison,
  latestRev,
}: {
  comparison: TenantDraftComparison;
  latestRev: number;
}) {
  const { t } = useT("settings");
  const stepLabel = useStepLabel();
  const notSet = t(($) => $.model_api.editor.compare_not_set);

  const limitLabels: Record<string, string> = {
    max_concurrency: t(($) => $.model_api.connection.limit_concurrency),
    max_requests_per_minute: t(($) => $.model_api.connection.limit_rpm),
    max_cost_per_call_micros: t(($) => $.model_api.connection.limit_cost),
  };
  const profileFieldLabels: Record<string, string> = {
    label: t(($) => $.model_api.editor.compare_field_label),
    model: t(($) => $.model_api.editor.compare_field_model),
    steps: t(($) => $.model_api.editor.compare_field_steps),
    enabled: t(($) => $.model_api.editor.compare_field_enabled),
    max_input_bytes: t(($) => $.model_api.editor.compare_field_max_input_bytes),
    max_output_tokens: t(
      ($) => $.model_api.editor.compare_field_max_output_tokens,
    ),
    max_cost_per_call_micros: t(
      ($) => $.model_api.editor.compare_field_max_cost_per_call_micros,
    ),
  };

  const rows: { key: string; field: React.ReactNode; latest: React.ReactNode; draft: React.ReactNode }[] = [];

  if (comparison.base_url.changed) {
    rows.push({
      key: "base_url",
      field: t(($) => $.model_api.editor.compare_field_base_url),
      latest: comparison.base_url.latest || notSet,
      draft: comparison.base_url.draft || notSet,
    });
  }
  if (comparison.environment.changed) {
    rows.push({
      key: "environment",
      field: t(($) => $.model_api.editor.compare_field_environment),
      latest: comparison.environment.latest || notSet,
      draft: comparison.environment.draft || notSet,
    });
  }
  if (comparison.egress_permit.changed) {
    const yesNo = (value: boolean) =>
      value
        ? t(($) => $.model_api.meta.yes)
        : t(($) => $.model_api.meta.no);
    rows.push({
      key: "egress_permit",
      field: t(($) => $.model_api.editor.compare_field_egress_permit),
      latest: yesNo(comparison.egress_permit.latest),
      draft: yesNo(comparison.egress_permit.draft),
    });
  }
  for (const row of comparison.limits) {
    if (!row.changed) continue;
    rows.push({
      key: `limits.${row.key}`,
      field: limitLabels[row.key] ?? row.key,
      latest: row.latest || notSet,
      draft: row.draft || notSet,
    });
  }
  for (const row of comparison.defaults) {
    if (!row.changed) continue;
    rows.push({
      key: `default_profiles.${row.key}`,
      field: t(($) => $.model_api.editor.defaults_row_label, {
        step: stepLabel(row.key),
      }),
      latest: row.latest || notSet,
      draft: row.draft || notSet,
    });
  }
  for (const row of comparison.profiles) {
    if (row.status === "unchanged") continue;
    const statusText =
      row.status === "added"
        ? t(($) => $.model_api.editor.compare_added)
        : row.status === "removed"
          ? t(($) => $.model_api.editor.compare_removed)
          : `${t(($) => $.model_api.editor.compare_changed)}: ${row.changedFields
              .map((field) => profileFieldLabels[field] ?? field)
              .join(", ")}`;
    rows.push({
      key: `profile.${row.id}`,
      field: (
        <span>
          <span className="font-medium text-foreground">
            {t(($) => $.model_api.editor.profile_heading, { name: row.id })}
          </span>{" "}
          <span className="text-caption text-muted-foreground">
            ({statusText})
          </span>
        </span>
      ),
      latest: row.latest ? <ProfileSummary profile={row.latest} /> : notSet,
      draft: row.draft ? <ProfileSummary profile={row.draft} /> : notSet,
    });
  }

  return (
    <SettingsCard>
      <div className="space-y-1 px-4 py-3" data-testid="model-api-compare">
        <div className="text-label font-medium text-foreground">
          {t(($) => $.model_api.editor.compare_title)}
        </div>
        <div className="text-caption leading-4 text-muted-foreground">
          {t(($) => $.model_api.editor.compare_description, {
            rev: latestRev,
          })}
        </div>
        {rows.length === 0 ? (
          <div className="pt-2 text-caption leading-5 text-muted-foreground">
            {t(($) => $.model_api.editor.compare_no_differences)}
          </div>
        ) : (
          <div className="overflow-x-auto pt-2">
            <table className="w-full border-collapse text-left text-caption leading-5">
              <thead>
                <tr className="border-b border-surface-border text-muted-foreground">
                  <th scope="col" className="py-1.5 pr-3 font-medium">
                    {t(($) => $.model_api.editor.compare_field)}
                  </th>
                  <th scope="col" className="py-1.5 pr-3 font-medium">
                    {t(($) => $.model_api.editor.compare_latest)}
                  </th>
                  <th scope="col" className="py-1.5 font-medium">
                    {t(($) => $.model_api.editor.compare_draft)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr
                    key={row.key}
                    className="border-b border-surface-border last:border-b-0"
                    data-testid="model-api-compare-row"
                  >
                    <td className="py-1.5 pr-3 align-top text-foreground">
                      {row.field}
                    </td>
                    <td className="py-1.5 pr-3 align-top text-muted-foreground">
                      {row.latest}
                    </td>
                    <td className="py-1.5 align-top text-foreground">
                      {row.draft}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </SettingsCard>
  );
}

type EnableBlocker =
  | "not_configured"
  | "policy_denied"
  | "no_egress_permit"
  | "no_secret";

function enableBlockerFor(view: TenantModelApiView): EnableBlocker | null {
  if (!view.configured) return "not_configured";
  if (view.reason === "POLICY_DENIED") return "policy_denied";
  if (!view.egress_permit) return "no_egress_permit";
  if (!view.secret_configured) return "no_secret";
  return null;
}

function EnableBlockerMessage({ blocker }: { blocker: EnableBlocker }) {
  const { t } = useT("settings");
  switch (blocker) {
    case "not_configured":
      return <>{t(($) => $.model_api.activation.blocked_not_configured)}</>;
    case "policy_denied":
      return <>{t(($) => $.model_api.activation.blocked_policy_denied)}</>;
    case "no_egress_permit":
      return <>{t(($) => $.model_api.activation.blocked_no_egress_permit)}</>;
    case "no_secret":
      return <>{t(($) => $.model_api.activation.blocked_no_secret)}</>;
  }
}

interface PendingSave {
  signature: string;
  ifMatch: string;
  idempotencyKey: string;
  payload: TenantModelApiSavePayload;
}

interface PendingState {
  enabled: boolean;
  ifMatch: string;
  idempotencyKey: string;
}

interface SaveFailure {
  status: number;
  code: string | null;
  reason: string | null;
  field: string | null;
}

type ConflictState =
  | "none"
  | "detected"
  | "refreshing"
  | "comparing"
  | "refresh_failed";

type StateError =
  | { kind: "failed"; enabled: boolean }
  | { kind: "conflict" }
  | { kind: "refresh_failed" };

/** Give the server's 5s probe a small margin before the client gives up. */
const TEST_CLIENT_TIMEOUT_MS = 8000;

/** Server request IDs are public support identifiers; ignore anything odd. */
function safeRequestId(value: string | null | undefined): string | null {
  if (!value) return null;
  const trimmed = value.trim();
  return /^[A-Za-z0-9._:-]{1,64}$/.test(trimmed) ? trimmed : null;
}

function isModelApiReason(value: string | null): value is ModelApiReason {
  return value !== null && (MODEL_API_REASONS as readonly string[]).includes(value);
}

type TestFailureKind =
  | ModelApiReason
  | "timeout"
  | "rate_limited"
  | "provider_failed"
  | "dependency_unavailable"
  | "unavailable"
  | "conflict"
  | "forbidden"
  | "network"
  | "invalid_profile"
  | "generic";

function classifyTestFailure(
  info: ModelApiErrorInfo,
  timedOut: boolean,
): TestFailureKind {
  if (timedOut || info.status === 504 || info.code === "TIMEOUT") {
    return "timeout";
  }
  if (info.status === 429 || info.code === "RATE_LIMITED") {
    return "rate_limited";
  }
  if (info.status === 502 || info.code === "PROVIDER_FAILED") {
    return "provider_failed";
  }
  if (info.status === 503 || info.code === "DEPENDENCY_UNAVAILABLE") {
    return "dependency_unavailable";
  }
  if (info.conflict) return "conflict";
  if (isModelApiReason(info.reason)) return info.reason;
  if (info.code === "INVALID_PROFILE") return "invalid_profile";
  if (info.code === "INVALID_CONFIG" || info.code === "UNSAFE_ENDPOINT") {
    return "INVALID";
  }
  if (info.status === 409 || info.code === "UNAVAILABLE") return "unavailable";
  if (info.denied) return "forbidden";
  if (info.status === 0) return "network";
  return "generic";
}

type CredentialFeedback =
  | { kind: "failed"; reason: ModelApiReason | null; requestId: string | null }
  | { kind: "conflict" }
  | { kind: "enabled" }
  | { kind: "unconfirmed" }
  | { kind: "refresh_failed" };

type TestFeedback =
  | { state: "success"; latencyMs: number; requestId: string | null }
  | { state: "failure"; kind: TestFailureKind; requestId: string | null };

type CredentialBlocker = "not_configured" | "enabled" | "dirty" | "conflict";

type TestBlocker =
  | "not_configured"
  | "dirty"
  | "disabled"
  | "conflict"
  | "no_secret"
  | "policy_denied"
  | "no_egress"
  | { reason: ModelApiReason }
  | "unavailable"
  | "no_profiles";

export interface ModelApiEnterpriseEditorProps {
  userId: string;
  tenantId: string;
  view: TenantModelApiView;
  /** Persist the latest projection returned by a successful write. */
  onSaved: (view: TenantModelApiView) => void;
  /** The server denied a write; the caller hides the editor and clears cache. */
  onForbidden: () => void;
  /** Refetch the latest projection; resolves null when the refresh fails. */
  onRefresh: () => Promise<TenantModelApiView | null>;
}

export function ModelApiEnterpriseEditor({
  tenantId,
  view,
  onSaved,
  onForbidden,
  onRefresh,
}: ModelApiEnterpriseEditorProps) {
  const { t } = useT("settings");
  const idBase = useId();
  const stepLabel = useStepLabel();
  const formRef = useRef<HTMLFormElement>(null);

  const [baseView, setBaseView] = useState<TenantModelApiView>(view);
  const [draft, setDraft] = useState<TenantDraft>(() => draftFromView(view));
  const [errors, setErrors] = useState<DraftFieldErrors>({});
  const [saveStatus, setSaveStatus] = useState<SettingsSaveStatus>("idle");
  const [saveError, setSaveError] = useState<SaveFailure | null>(null);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  const [confirmSaveOpen, setConfirmSaveOpen] = useState(false);
  const [conflictState, setConflictState] = useState<ConflictState>("none");
  const [latestForCompare, setLatestForCompare] =
    useState<TenantModelApiView | null>(null);
  const [focusTick, setFocusTick] = useState(0);
  const [announcement, setAnnouncement] = useState("");
  const [stateConfirm, setStateConfirm] = useState<"enable" | "disable" | null>(
    null,
  );
  const [stateSaving, setStateSaving] = useState(false);
  const stateSavingRef = useRef(false);
  const [stateRefreshing, setStateRefreshing] = useState(false);
  const [stateError, setStateError] = useState<StateError | null>(null);

  // Credential version binding (§3.3). The typed version ID is transient: it
  // is cleared on submit or cancel, never prefilled, and never persisted.
  const [secretVersion, setSecretVersion] = useState("");
  const [secretInvalid, setSecretInvalid] = useState(false);
  const [secretFeedback, setSecretFeedback] = useState<CredentialFeedback | null>(
    null,
  );
  const [secretConfirmOpen, setSecretConfirmOpen] = useState(false);
  const [secretSubmitting, setSecretSubmitting] = useState(false);
  const [secretRefreshing, setSecretRefreshing] = useState(false);

  // Connection probe (§3.2). One fixed server-side call per click; no retry.
  const [selectedProfileId, setSelectedProfileId] = useState("");
  const [testing, setTesting] = useState(false);
  const [testFeedback, setTestFeedback] = useState<TestFeedback | null>(null);
  const [testRefreshing, setTestRefreshing] = useState(false);
  const [testRefreshFailed, setTestRefreshFailed] = useState(false);

  const pendingSaveRef = useRef<PendingSave | null>(null);
  const pendingStateRef = useRef<PendingState | null>(null);
  const pendingSecretRef = useRef<{
    versionId: string;
    ifMatch: string;
    idempotencyKey: string;
  } | null>(null);
  const secretSubmittingRef = useRef(false);
  const testingRef = useRef(false);
  const testAbortRef = useRef<AbortController | null>(null);
  const testTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(true);
  const lastViewRevRef = useRef(view.rev);
  const stateConfirmRevRef = useRef<number | null>(null);
  const profileKeyRef = useRef(0);

  const draftPayloadSignature = useMemo(() => draftSignature(draft), [draft]);
  const baseSignature = useMemo(
    () => draftSignature(draftFromView(baseView)),
    [baseView],
  );
  const dirty = draftPayloadSignature !== baseSignature;
  const serverAhead = view.rev > baseView.rev;
  const impact = useMemo(
    () => computeSaveImpact(baseView, draft),
    [baseView, draft],
  );

  // Adopt a newer server projection only while the draft is clean; a dirty
  // draft is never overwritten (412/refresh-and-compare handles that).
  useEffect(() => {
    if (view.rev <= baseView.rev) return;
    if (dirty || saving || stateSaving || secretSubmitting) return;
    if (conflictState !== "none") return;
    setBaseView(view);
    setDraft(draftFromView(view));
    setErrors({});
    setSaveError(null);
  }, [view, baseView.rev, dirty, saving, stateSaving, secretSubmitting, conflictState]);

  // A newer saved projection invalidates probe and credential feedback from
  // the previous revision; the transient version ID is always cleared.
  useEffect(() => {
    if (lastViewRevRef.current === view.rev) return;
    lastViewRevRef.current = view.rev;
    setSecretVersion("");
    setSecretInvalid(false);
    setSecretFeedback(null);
    pendingSecretRef.current = null;
    setTestFeedback(null);
    setTestRefreshFailed(false);
  }, [view.rev]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (testTimerRef.current) {
        clearTimeout(testTimerRef.current);
        testTimerRef.current = null;
      }
      testAbortRef.current?.abort();
      testAbortRef.current = null;
    };
  }, []);

  useEffect(() => {
    setSecretVersion("");
    setSecretInvalid(false);
    setSecretFeedback(null);
    setSecretConfirmOpen(false);
    pendingSecretRef.current = null;
    setTestFeedback(null);
    setTestRefreshFailed(false);
    setSelectedProfileId("");
  }, [tenantId]);

  // A newer projection invalidates any activation confirmation or retry bound
  // to the previous revision. A stale retry must never send a new write.
  useEffect(() => {
    if (stateSavingRef.current || savingRef.current) return;
    if (stateConfirm !== null && stateConfirmRevRef.current !== view.rev) {
      stateConfirmRevRef.current = null;
      setStateConfirm(null);
    }
    const pending = pendingStateRef.current;
    if (pending && pending.ifMatch !== formatModelApiIfMatch(view.rev)) {
      pendingStateRef.current = null;
      setStateError(null);
    }
  }, [view.rev, stateConfirm, stateError, stateSaving, saving]);

  useEffect(() => {
    if (focusTick === 0) return;
    const first = formRef.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]',
    );
    first?.focus();
  }, [focusTick]);

  const saveMutation = useMutation({
    mutationFn: (vars: {
      payload: TenantModelApiSavePayload;
      ifMatch: string;
      idempotencyKey: string;
    }) =>
      modelApiApi.saveTenant(tenantId, vars.payload, {
        ifMatch: vars.ifMatch,
        idempotencyKey: vars.idempotencyKey,
      }),
  });

  const stateMutation = useMutation({
    mutationFn: (vars: {
      enabled: boolean;
      ifMatch: string;
      idempotencyKey: string;
    }) =>
      modelApiApi.setTenantState(
        tenantId,
        { enabled: vars.enabled },
        { ifMatch: vars.ifMatch, idempotencyKey: vars.idempotencyKey },
      ),
  });

  const secretMutation = useMutation({
    retry: false,
    mutationFn: (vars: {
      versionId: string;
      ifMatch: string;
      idempotencyKey: string;
    }) =>
      modelApiApi.bindTenantSecret(
        tenantId,
        { version_id: vars.versionId },
        { ifMatch: vars.ifMatch, idempotencyKey: vars.idempotencyKey },
      ),
  });

  const testMutation = useMutation({
    retry: false,
    mutationFn: (vars: {
      profileId: string;
      ifMatch: string;
      idempotencyKey: string;
      signal?: AbortSignal;
    }) =>
      modelApiApi.testTenantProfile(
        tenantId,
        { profile_id: vars.profileId },
        {
          ifMatch: vars.ifMatch,
          idempotencyKey: vars.idempotencyKey,
          ...(vars.signal ? { signal: vars.signal } : {}),
        },
      ),
  });

  const clearFieldErrors = (...keys: string[]) => {
    setErrors((current) => {
      let changed = false;
      const next = { ...current };
      for (const key of keys) {
        if (key in next) {
          delete next[key];
          changed = true;
        }
      }
      return changed ? next : current;
    });
  };

  const mutationInFlight = () =>
    savingRef.current || stateSavingRef.current || secretSubmittingRef.current;

  const markEdited = () => {
    setSaveError(null);
    setSaveStatus((current) => (current === "idle" ? current : "idle"));
  };

  const updateConnection = (
    key: "base_url" | "environment" | "egress_permit",
    value: string | boolean,
  ) => {
    if (mutationInFlight()) return;
    setDraft((current) => ({ ...current, [key]: value }));
    clearFieldErrors(key);
    markEdited();
  };

  const updateLimit = (key: keyof LimitsDraft, value: string) => {
    if (mutationInFlight()) return;
    setDraft((current) => ({
      ...current,
      limits: { ...current.limits, [key]: value },
    }));
    clearFieldErrors(`limits.${key}`);
    markEdited();
  };

  const updateProfile = (
    key: string,
    patch: Partial<ProfileDraft>,
    errorField?: string,
  ) => {
    if (mutationInFlight()) return;
    setDraft((current) => ({
      ...current,
      profiles: current.profiles.map((profile) =>
        profile.key === key ? { ...profile, ...patch } : profile,
      ),
    }));
    if (errorField) clearFieldErrors(`profiles.${key}.${errorField}`);
    markEdited();
  };

  const toggleProfileStep = (key: string, step: ModelApiStep) => {
    if (mutationInFlight()) return;
    setDraft((current) => ({
      ...current,
      profiles: current.profiles.map((profile) => {
        if (profile.key !== key) return profile;
        const has = profile.steps.includes(step);
        return {
          ...profile,
          steps: MODEL_API_STEPS.filter((candidate) =>
            candidate === step ? !has : profile.steps.includes(candidate),
          ),
        };
      }),
    }));
    clearFieldErrors(`profiles.${key}.steps`);
    markEdited();
  };

  const addProfile = () => {
    if (mutationInFlight()) return;
    let key = "";
    do {
      profileKeyRef.current += 1;
      key = `draft-profile-${profileKeyRef.current}`;
    } while (draft.profiles.some((profile) => profile.key === key));
    setDraft((current) => ({
      ...current,
      profiles: [...current.profiles, newProfileDraft(key)],
    }));
    markEdited();
  };

  const removeProfile = (key: string) => {
    if (mutationInFlight()) return;
    setDraft((current) => {
      const nextProfiles = current.profiles.filter(
        (profile) => profile.key !== key,
      );
      const remainingIds = new Set(
        nextProfiles.map((profile) => profile.id.trim()),
      );
      const nextDefaults: Record<string, string> = {};
      for (const [step, profileId] of Object.entries(current.default_profiles)) {
        if (remainingIds.has(profileId)) nextDefaults[step] = profileId;
      }
      return { ...current, profiles: nextProfiles, default_profiles: nextDefaults };
    });
    setErrors((current) => {
      const next: DraftFieldErrors = {};
      for (const [field, code] of Object.entries(current)) {
        if (!field.startsWith(`profiles.${key}.`)) next[field] = code;
      }
      return next;
    });
    markEdited();
  };

  const updateDefault = (step: ModelApiStep, value: string) => {
    if (mutationInFlight()) return;
    setDraft((current) => {
      const next = { ...current.default_profiles };
      if (value.length > 0) next[step] = value;
      else delete next[step];
      return { ...current, default_profiles: next };
    });
    clearFieldErrors(`default_profiles.${step}`);
    markEdited();
  };

  const describeFieldKey = (field: string): string => {
    if (field === "base_url") return t(($) => $.model_api.connection.base_url);
    if (field === "environment") {
      return t(($) => $.model_api.connection.environment);
    }
    if (field === "limits.max_concurrency") {
      return t(($) => $.model_api.connection.limit_concurrency);
    }
    if (field === "limits.max_requests_per_minute") {
      return t(($) => $.model_api.connection.limit_rpm);
    }
    if (field === "limits.max_cost_per_call_micros") {
      return t(($) => $.model_api.connection.limit_cost);
    }
    if (field.startsWith("profiles.")) {
      const [, key, sub] = field.split(".");
      const profile = draft.profiles.find((item) => item.key === key);
      const name =
        profile?.label.trim() || profile?.id.trim() || t(($) => $.model_api.editor.new_profile);
      switch (sub) {
        case "id":
          return `${name} · ${t(($) => $.model_api.editor.profile_id)}`;
        case "label":
          return `${name} · ${t(($) => $.model_api.editor.profile_label)}`;
        case "model":
          return `${name} · ${t(($) => $.model_api.editor.profile_model)}`;
        case "steps":
          return `${name} · ${t(($) => $.model_api.editor.profile_steps)}`;
        case "max_input_bytes":
          return `${name} · ${t(($) => $.model_api.profiles.limit_input)}`;
        case "max_output_tokens":
          return `${name} · ${t(($) => $.model_api.profiles.limit_output)}`;
        case "max_cost_per_call_micros":
          return `${name} · ${t(($) => $.model_api.profiles.limit_cost)}`;
        default:
          return name;
      }
    }
    if (field.startsWith("default_profiles.")) {
      const step = field.slice("default_profiles.".length);
      return t(($) => $.model_api.editor.defaults_row_label, {
        step: stepLabel(step),
      });
    }
    return field;
  };

  const errorKeys = Object.keys(errors).filter((key) => key !== "_form");
  const validationSummary = errorKeys.map(describeFieldKey).join(", ");

  const handleSubmit = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (savingRef.current || saving || stateSaving) return;
    const nextImpact = computeSaveImpact(baseView, draft);
    const nextErrors = validateTenantDraft(draft, {
      requireDefaults: nextImpact.requireDefaults,
    });
    if (Object.keys(nextErrors).length > 0) {
      setErrors(nextErrors);
      setSaveError(null);
      setConfirmSaveOpen(false);
      setFocusTick((tick) => tick + 1);
      setAnnouncement(t(($) => $.model_api.announce.validation_failed));
      return;
    }
    setErrors({});
    setSaveError(null);
    setConfirmSaveOpen(true);
  };

  const executeSave = (pending: PendingSave) => {
    setAnnouncement(t(($) => $.model_api.announce.saving));
    setSaveStatus("saving");
    saveMutation
      .mutateAsync({
        payload: pending.payload,
        ifMatch: pending.ifMatch,
        idempotencyKey: pending.idempotencyKey,
      })
      .then(
        (updated) => {
          savingRef.current = false;
          setSaving(false);
          pendingSaveRef.current = null;
          setConfirmSaveOpen(false);
          setConflictState("none");
          setLatestForCompare(null);
          setSaveError(null);
          setErrors({});
          setSaveStatus("saved");
          setBaseView(updated);
          setDraft(draftFromView(updated));
          onSaved(updated);
          setAnnouncement(t(($) => $.model_api.announce.saved));
        },
        (error: unknown) => {
          savingRef.current = false;
          setSaving(false);
          setConfirmSaveOpen(false);
          const info = modelApiErrorInfo(error);
          if (info.denied) {
            pendingSaveRef.current = null;
            setSaveStatus("idle");
            setAnnouncement(t(($) => $.model_api.announce.save_failed));
            onForbidden();
            return;
          }
          if (info.conflict) {
            pendingSaveRef.current = null;
            setSaveStatus("idle");
            setSaveError(null);
            setConflictState("detected");
            setLatestForCompare(null);
            setAnnouncement(t(($) => $.model_api.announce.conflict));
            return;
          }
          setSaveStatus("error");
          setSaveError({
            status: info.status,
            code: info.code,
            reason: info.reason,
            field: info.field,
          });
          setAnnouncement(t(($) => $.model_api.announce.save_failed));
        },
      );
  };

  const confirmSave = () => {
    if (savingRef.current) return;
    const signature = draftPayloadSignature;
    const ifMatch = formatModelApiIfMatch(baseView.rev);
    const existing = pendingSaveRef.current;
    const pending: PendingSave =
      existing && existing.signature === signature && existing.ifMatch === ifMatch
        ? existing
        : {
            signature,
            ifMatch,
            idempotencyKey: createModelApiIdempotencyKey(),
            payload: buildSavePayload(draft),
          };
    pendingSaveRef.current = pending;
    savingRef.current = true;
    setSaving(true);
    executeSave(pending);
  };

  const retrySave = () => {
    if (savingRef.current || saving) return;
    const pending = pendingSaveRef.current;
    if (!pending) return;
    savingRef.current = true;
    setSaving(true);
    executeSave(pending);
  };

  const discardChanges = () => {
    if (saving || stateSaving) return;
    setDraft(draftFromView(baseView));
    setErrors({});
    setSaveError(null);
    setSaveStatus("idle");
    setConflictState("none");
    setLatestForCompare(null);
    pendingSaveRef.current = null;
    setAnnouncement(t(($) => $.model_api.announce.discarded));
  };

  const refreshAndCompare = () => {
    if (conflictState === "refreshing") return;
    setConflictState("refreshing");
    setAnnouncement(t(($) => $.model_api.announce.refreshing));
    void onRefresh().then(
      (latest) => {
        if (!latest) {
          setConflictState("refresh_failed");
          setAnnouncement(t(($) => $.model_api.announce.refresh_failed));
          return;
        }
        setLatestForCompare(latest);
        setConflictState("comparing");
        setAnnouncement(t(($) => $.model_api.announce.compared));
      },
      () => {
        setConflictState("refresh_failed");
        setAnnouncement(t(($) => $.model_api.announce.refresh_failed));
      },
    );
  };

  const useLatestSaved = () => {
    if (!latestForCompare) return;
    setBaseView(latestForCompare);
    setDraft(draftFromView(latestForCompare));
    setLatestForCompare(null);
    setConflictState("none");
    setErrors({});
    setSaveError(null);
    setSaveStatus("idle");
    pendingSaveRef.current = null;
    setAnnouncement(t(($) => $.model_api.announce.discarded));
  };

  const keepMyDraft = () => {
    if (!latestForCompare) return;
    setBaseView(latestForCompare);
    setLatestForCompare(null);
    setConflictState("none");
    setErrors({});
    setSaveError(null);
    setSaveStatus("idle");
    pendingSaveRef.current = null;
    setAnnouncement(t(($) => $.model_api.announce.compared));
  };

  const runStateChange = (
    enabled: boolean,
    options?: { confirmedRev?: number },
  ) => {
    if (stateSavingRef.current || savingRef.current) return;
    if (
      options?.confirmedRev !== undefined &&
      options.confirmedRev !== view.rev
    ) {
      stateConfirmRevRef.current = null;
      setStateConfirm(null);
      return;
    }
    const ifMatch = formatModelApiIfMatch(view.rev);
    const existing = pendingStateRef.current;
    if (existing && existing.ifMatch !== ifMatch) {
      // The projection moved on; invalidate the old retry instead of sending
      // a fresh write with the new revision.
      pendingStateRef.current = null;
      stateConfirmRevRef.current = null;
      setStateConfirm(null);
      setStateError(null);
      return;
    }
    if (
      dirty ||
      conflictState !== "none" ||
      stateError?.kind === "conflict" ||
      stateError?.kind === "refresh_failed"
    ) {
      return;
    }
    if (enabled && enableBlockerFor(view) !== null) {
      pendingStateRef.current = null;
      stateConfirmRevRef.current = null;
      setStateConfirm(null);
      setStateError(null);
      return;
    }
    const pending: PendingState =
      existing && existing.enabled === enabled && existing.ifMatch === ifMatch
        ? existing
        : { enabled, ifMatch, idempotencyKey: createModelApiIdempotencyKey() };
    pendingStateRef.current = pending;
    stateSavingRef.current = true;
    setStateSaving(true);
    setStateError(null);
    setAnnouncement(
      enabled
        ? t(($) => $.model_api.activation.announce_enabling)
        : t(($) => $.model_api.activation.announce_disabling),
    );
    stateMutation
      .mutateAsync({
        enabled,
        ifMatch: pending.ifMatch,
        idempotencyKey: pending.idempotencyKey,
      })
      .then(
        (updated) => {
          stateSavingRef.current = false;
          setStateSaving(false);
          pendingStateRef.current = null;
          stateConfirmRevRef.current = null;
          setStateConfirm(null);
          setStateError(null);
          onSaved(updated);
          if (!dirty) {
            setBaseView(updated);
            setDraft(draftFromView(updated));
            setErrors({});
            setSaveError(null);
            setSaveStatus("idle");
            setConflictState("none");
            setLatestForCompare(null);
          }
          setAnnouncement(
            enabled
              ? t(($) => $.model_api.activation.announce_enabled)
              : t(($) => $.model_api.activation.announce_disabled),
          );
        },
        (error: unknown) => {
          stateSavingRef.current = false;
          setStateSaving(false);
          stateConfirmRevRef.current = null;
          setStateConfirm(null);
          const info = modelApiErrorInfo(error);
          if (info.denied) {
            pendingStateRef.current = null;
            setAnnouncement(
              t(($) => $.model_api.activation.announce_state_failed),
            );
            onForbidden();
            return;
          }
          if (info.conflict) {
            pendingStateRef.current = null;
            setStateError({ kind: "conflict" });
            setAnnouncement(
              t(($) => $.model_api.activation.announce_state_conflict),
            );
            return;
          }
          setStateError({ kind: "failed", enabled });
          setAnnouncement(
            t(($) => $.model_api.activation.announce_state_failed),
          );
        },
      );
  };

  const refreshStateConflict = () => {
    if (stateRefreshing) return;
    setStateRefreshing(true);
    void onRefresh().then(
      (latest) => {
        setStateRefreshing(false);
        if (!latest) {
          setStateError({ kind: "refresh_failed" });
          return;
        }
        if (!dirty) {
          setBaseView(latest);
          setDraft(draftFromView(latest));
          setErrors({});
          setSaveError(null);
          setConflictState("none");
          setLatestForCompare(null);
        }
        pendingStateRef.current = null;
        setStateError(null);
        setAnnouncement(t(($) => $.model_api.announce.loaded));
      },
      () => {
        setStateRefreshing(false);
        setStateError({ kind: "refresh_failed" });
      },
    );
  };

  const blocker = view.enabled ? null : enableBlockerFor(view);
  const conflictBlocked = conflictState !== "none" || (serverAhead && dirty);
  const stateConflictBlocked =
    stateError?.kind === "conflict" || stateError?.kind === "refresh_failed";
  const testableProfiles = useMemo(
    () =>
      view.profiles.filter(
        (profile) => profile.enabled && profile.id.trim().length > 0,
      ),
    [view.profiles],
  );
  const effectiveTestProfileId = testableProfiles.some(
    (profile) => profile.id === selectedProfileId,
  )
    ? selectedProfileId
    : (testableProfiles[0]?.id ?? "");
  const credentialBlocker: CredentialBlocker | null = !view.configured
    ? "not_configured"
    : view.enabled
      ? "enabled"
      : dirty
        ? "dirty"
        : conflictBlocked
          ? "conflict"
          : null;
  const secretConflictPending =
    secretFeedback?.kind === "conflict" ||
    secretFeedback?.kind === "unconfirmed" ||
    secretFeedback?.kind === "refresh_failed";
  let testBlocker: TestBlocker | null = null;
  if (!view.configured) testBlocker = "not_configured";
  else if (!view.enabled) testBlocker = "disabled";
  else if (dirty) testBlocker = "dirty";
  else if (conflictBlocked) testBlocker = "conflict";
  else if (!view.secret_configured) testBlocker = "no_secret";
  else if (view.reason === "POLICY_DENIED") testBlocker = "policy_denied";
  else if (!view.egress_permit) testBlocker = "no_egress";
  else if (view.reason !== null) testBlocker = { reason: view.reason };
  else if (!view.available) testBlocker = "unavailable";
  else if (testableProfiles.length === 0) testBlocker = "no_profiles";
  const testConflictPending =
    testFeedback?.state === "failure" && testFeedback.kind === "conflict";
  const credentialActionDisabled =
    credentialBlocker !== null ||
    secretConflictPending ||
    saving ||
    stateSaving ||
    secretSubmitting ||
    testing ||
    secretRefreshing;
  const testActionDisabled =
    testBlocker !== null ||
    testConflictPending ||
    saving ||
    stateSaving ||
    secretSubmitting ||
    testing ||
    testRefreshing;
  const switchDisabled =
    saving ||
    stateSaving ||
    secretSubmitting ||
    testing ||
    dirty ||
    conflictBlocked ||
    stateConflictBlocked ||
    blocker !== null;
  const stateRetryBlocked =
    dirty ||
    conflictBlocked ||
    (stateError?.kind === "failed" &&
      stateError.enabled &&
      enableBlockerFor(view) !== null);
  const activationHintId = `${idBase}-activation-hint`;
  const showConflictAlert = conflictBlocked && conflictState !== "comparing";
  const formLocked = saving || stateSaving || secretSubmitting;

  const saveFailureDetail = (failure: SaveFailure): string => {
    if (failure.status === 0) {
      return t(($) => $.model_api.editor.save_failed_generic);
    }
    const detail =
      failure.reason ??
      failure.code ??
      `HTTP ${failure.status}`;
    const withField = failure.field ? `${detail} · ${failure.field}` : detail;
    return t(($) => $.model_api.editor.save_failed_validation, {
      reason: withField,
    });
  };

  const reasonText = (reason: ModelApiReason): string => {
    switch (reason) {
      case "MISSING":
        return t(($) => $.model_api.reasons.MISSING);
      case "DISABLED":
        return t(($) => $.model_api.reasons.DISABLED);
      case "INVALID":
        return t(($) => $.model_api.reasons.INVALID);
      case "NO_SECRET":
        return t(($) => $.model_api.reasons.NO_SECRET);
      case "POLICY_DENIED":
        return t(($) => $.model_api.reasons.POLICY_DENIED);
      case "STALE":
        return t(($) => $.model_api.reasons.STALE);
      case "NO_BINDING":
        return t(($) => $.model_api.reasons.NO_BINDING);
      case "LIMIT":
        return t(($) => $.model_api.reasons.LIMIT);
      case "UPSTREAM":
        return t(($) => $.model_api.reasons.UPSTREAM);
    }
  };

  const failureText = (kind: TestFailureKind): string => {
    if (isModelApiReason(kind)) return reasonText(kind);
    switch (kind) {
      case "timeout":
        return t(($) => $.model_api.test.failures.timeout);
      case "rate_limited":
        return t(($) => $.model_api.test.failures.rate_limited);
      case "provider_failed":
        return t(($) => $.model_api.test.failures.provider_failed);
      case "dependency_unavailable":
        return t(($) => $.model_api.test.failures.dependency_unavailable);
      case "unavailable":
        return t(($) => $.model_api.test.failures.unavailable);
      case "conflict":
        return t(($) => $.model_api.test.failures.conflict);
      case "forbidden":
        return t(($) => $.model_api.test.failures.forbidden);
      case "network":
        return t(($) => $.model_api.test.failures.network);
      case "invalid_profile":
        return t(($) => $.model_api.test.failures.invalid_profile);
      case "generic":
        return t(($) => $.model_api.test.failures.generic);
    }
  };

  const credentialBlockerText = (value: CredentialBlocker): string => {
    switch (value) {
      case "not_configured":
        return t(($) => $.model_api.credential.blocked_not_configured);
      case "enabled":
        return t(($) => $.model_api.credential.blocked_enabled);
      case "dirty":
        return t(($) => $.model_api.credential.blocked_dirty);
      case "conflict":
        return t(($) => $.model_api.credential.blocked_conflict);
    }
  };

  const testBlockerText = (value: TestBlocker): string => {
    if (typeof value === "object") {
      return t(($) => $.model_api.test.blocked_reason, {
        reason: reasonText(value.reason),
      });
    }
    switch (value) {
      case "not_configured":
        return t(($) => $.model_api.test.blocked_not_configured);
      case "disabled":
        return t(($) => $.model_api.test.blocked_disabled);
      case "dirty":
        return t(($) => $.model_api.test.blocked_dirty);
      case "conflict":
        return t(($) => $.model_api.test.blocked_conflict);
      case "no_secret":
        return t(($) => $.model_api.test.blocked_no_secret);
      case "policy_denied":
        return t(($) => $.model_api.test.blocked_policy_denied);
      case "no_egress":
        return t(($) => $.model_api.test.blocked_no_egress);
      case "unavailable":
        return t(($) => $.model_api.test.blocked_unavailable);
      case "no_profiles":
        return t(($) => $.model_api.test.blocked_no_profiles);
    }
  };

  const resetCredentialInput = () => {
    setSecretVersion("");
    setSecretInvalid(false);
  };

  const openCredentialConfirm = () => {
    if (
      secretSubmittingRef.current ||
      savingRef.current ||
      stateSavingRef.current ||
      testingRef.current ||
      secretRefreshing
    ) {
      return;
    }
    if (credentialBlocker !== null || secretConflictPending) return;
    const trimmed = secretVersion.trim();
    // The typed value never stays in the DOM after submit or cancel.
    resetCredentialInput();
    if (!isModelApiUuid(trimmed)) {
      setSecretFeedback(null);
      setSecretInvalid(true);
      setAnnouncement(t(($) => $.model_api.announce.credential_invalid));
      return;
    }
    setSecretFeedback(null);
    pendingSecretRef.current = {
      versionId: trimmed,
      ifMatch: formatModelApiIfMatch(view.rev),
      idempotencyKey: createModelApiIdempotencyKey(),
    };
    setSecretConfirmOpen(true);
  };

  const closeCredentialConfirm = () => {
    if (secretSubmittingRef.current) return;
    pendingSecretRef.current = null;
    resetCredentialInput();
    setSecretConfirmOpen(false);
  };

  const confirmCredentialBind = () => {
    if (
      secretSubmittingRef.current ||
      savingRef.current ||
      stateSavingRef.current
    ) {
      return;
    }
    const pending = pendingSecretRef.current;
    if (!pending) return;
    if (pending.ifMatch !== formatModelApiIfMatch(view.rev)) {
      pendingSecretRef.current = null;
      setSecretConfirmOpen(false);
      setSecretFeedback({ kind: "conflict" });
      setAnnouncement(t(($) => $.model_api.announce.credential_conflict));
      return;
    }
    if (view.enabled) {
      pendingSecretRef.current = null;
      setSecretConfirmOpen(false);
      setSecretFeedback({ kind: "enabled" });
      setAnnouncement(t(($) => $.model_api.announce.credential_failed));
      return;
    }
    secretSubmittingRef.current = true;
    setSecretSubmitting(true);
    setSecretFeedback(null);
    setAnnouncement(t(($) => $.model_api.announce.credential_binding));
    secretMutation.mutateAsync(pending).then(
      (updated) => {
        secretSubmittingRef.current = false;
        if (!mountedRef.current) return;
        setSecretSubmitting(false);
        pendingSecretRef.current = null;
        setSecretConfirmOpen(false);
        resetCredentialInput();
        const confirmed =
          Number.isSafeInteger(updated.rev) &&
          updated.rev > view.rev &&
          updated.configured &&
          updated.secret_configured &&
          !updated.enabled;
        if (!confirmed) {
          // Never write an unverified projection into the cache or report a
          // binding as successful. Keep the last trusted view and ask the
          // administrator to refresh before trying again.
          setSecretFeedback({ kind: "unconfirmed" });
          setAnnouncement(
            t(($) => $.model_api.announce.credential_unconfirmed),
          );
          return;
        }
        setSecretFeedback(null);
        onSaved(updated);
        if (!dirty) {
          setBaseView(updated);
          setDraft(draftFromView(updated));
          setErrors({});
          setSaveError(null);
          setSaveStatus("idle");
          setConflictState("none");
          setLatestForCompare(null);
        }
        setAnnouncement(t(($) => $.model_api.announce.credential_bound));
      },
      (error: unknown) => {
        secretSubmittingRef.current = false;
        if (!mountedRef.current) return;
        setSecretSubmitting(false);
        pendingSecretRef.current = null;
        setSecretConfirmOpen(false);
        resetCredentialInput();
        const info = modelApiErrorInfo(error);
        if (info.denied) {
          setSecretFeedback(null);
          setAnnouncement(t(($) => $.model_api.announce.credential_failed));
          onForbidden();
          return;
        }
        if (info.conflict) {
          setSecretFeedback({ kind: "conflict" });
          setAnnouncement(t(($) => $.model_api.announce.credential_conflict));
          return;
        }
        if (info.status === 409 || info.code === "UNAVAILABLE") {
          setSecretFeedback({ kind: "enabled" });
          setAnnouncement(t(($) => $.model_api.announce.credential_failed));
          return;
        }
        setSecretFeedback({
          kind: "failed",
          reason: isModelApiReason(info.reason) ? info.reason : null,
          requestId: safeRequestId(info.requestId),
        });
        setAnnouncement(t(($) => $.model_api.announce.credential_failed));
      },
    );
  };

  const refreshCredentialConflict = () => {
    if (
      secretRefreshing ||
      saving ||
      stateSaving ||
      secretSubmitting ||
      testing
    ) {
      return;
    }
    setSecretRefreshing(true);
    setAnnouncement(t(($) => $.model_api.announce.credential_refreshing));
    void onRefresh().then(
      (latest) => {
        if (!mountedRef.current) return;
        setSecretRefreshing(false);
        if (!latest) {
          setSecretFeedback({ kind: "refresh_failed" });
          setAnnouncement(t(($) => $.model_api.announce.refresh_failed));
          return;
        }
        if (!dirty) {
          setBaseView(latest);
          setDraft(draftFromView(latest));
          setErrors({});
          setSaveError(null);
          setConflictState("none");
          setLatestForCompare(null);
        }
        pendingSecretRef.current = null;
        setSecretFeedback(null);
        resetCredentialInput();
        setAnnouncement(t(($) => $.model_api.announce.credential_refreshed));
      },
      () => {
        if (!mountedRef.current) return;
        setSecretRefreshing(false);
        setSecretFeedback({ kind: "refresh_failed" });
        setAnnouncement(t(($) => $.model_api.announce.refresh_failed));
      },
    );
  };

  const runTest = () => {
    if (
      testingRef.current ||
      savingRef.current ||
      stateSavingRef.current ||
      secretSubmittingRef.current
    ) {
      return;
    }
    if (
      testBlocker !== null ||
      testConflictPending ||
      testRefreshing ||
      testActionDisabled
    ) {
      return;
    }
    const profileId = effectiveTestProfileId;
    if (!profileId) return;
    const ifMatch = formatModelApiIfMatch(view.rev);
    const idempotencyKey = createModelApiIdempotencyKey();
    testingRef.current = true;
    setTesting(true);
    setTestFeedback(null);
    setTestRefreshFailed(false);
    setAnnouncement(t(($) => $.model_api.announce.test_started));
    const controller =
      typeof AbortController !== "undefined" ? new AbortController() : null;
    testAbortRef.current = controller;
    let settled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    const finish = (apply: () => void) => {
      if (settled) return;
      settled = true;
      if (timer !== null && testTimerRef.current === timer) {
        clearTimeout(timer);
        testTimerRef.current = null;
      }
      testAbortRef.current = null;
      testingRef.current = false;
      if (!mountedRef.current) return;
      setTesting(false);
      apply();
    };
    timer = setTimeout(() => {
      controller?.abort();
      finish(() => {
        setTestFeedback({ state: "failure", kind: "timeout", requestId: null });
        setAnnouncement(
          t(($) => $.model_api.test.result_failure, {
            reason: failureText("timeout"),
          }),
        );
      });
    }, TEST_CLIENT_TIMEOUT_MS);
    testTimerRef.current = timer;
    testMutation
      .mutateAsync({
        profileId,
        ifMatch,
        idempotencyKey,
        ...(controller ? { signal: controller.signal } : {}),
      })
      .then(
        (result) => {
          if (settled) return;
          const validSuccess =
            result.ok &&
            Number.isFinite(result.latency_ms) &&
            result.latency_ms >= 0 &&
            typeof result.request_id === "string" &&
            result.request_id.trim().length > 0;
          if (validSuccess) {
            const latencyMs = Math.round(result.latency_ms);
            const requestId = safeRequestId(result.request_id);
            finish(() => {
              setTestFeedback({ state: "success", latencyMs, requestId });
              setAnnouncement(
                requestId
                  ? t(($) => $.model_api.test.result_success, {
                      ms: latencyMs,
                      requestId,
                    })
                  : t(($) => $.model_api.test.result_success_no_request, {
                      ms: latencyMs,
                    }),
              );
            });
            return;
          }
          const requestId = safeRequestId(result.request_id);
          finish(() => {
            setTestFeedback({ state: "failure", kind: "generic", requestId });
            setAnnouncement(
              t(($) => $.model_api.test.result_failure, {
                reason: failureText("generic"),
              }),
            );
          });
        },
        (error: unknown) => {
          if (settled) return;
          const info = modelApiErrorInfo(error);
          if (info.denied) {
            finish(() => {
              setTestFeedback(null);
              setAnnouncement(
                t(($) => $.model_api.test.result_failure, {
                  reason: failureText("forbidden"),
                }),
              );
              onForbidden();
            });
            return;
          }
          const kind = classifyTestFailure(info, false);
          const requestId = safeRequestId(info.requestId);
          finish(() => {
            setTestFeedback({ state: "failure", kind, requestId });
            setAnnouncement(
              kind === "conflict"
                ? t(($) => $.model_api.announce.test_conflict)
                : t(($) => $.model_api.test.result_failure, {
                    reason: failureText(kind),
                  }),
            );
          });
        },
      );
  };

  const refreshTestConflict = () => {
    if (
      testRefreshing ||
      saving ||
      stateSaving ||
      secretSubmitting ||
      testing
    ) {
      return;
    }
    setTestRefreshing(true);
    setTestRefreshFailed(false);
    setAnnouncement(t(($) => $.model_api.announce.refreshing));
    void onRefresh().then(
      (latest) => {
        if (!mountedRef.current) return;
        setTestRefreshing(false);
        if (!latest) {
          setTestRefreshFailed(true);
          setAnnouncement(t(($) => $.model_api.announce.refresh_failed));
          return;
        }
        if (!dirty) {
          setBaseView(latest);
          setDraft(draftFromView(latest));
          setErrors({});
          setSaveError(null);
          setConflictState("none");
          setLatestForCompare(null);
        }
        setTestFeedback(null);
        setAnnouncement(t(($) => $.model_api.announce.loaded));
      },
      () => {
        if (!mountedRef.current) return;
        setTestRefreshing(false);
        setTestRefreshFailed(true);
        setAnnouncement(t(($) => $.model_api.announce.refresh_failed));
      },
    );
  };

  const comparison = useMemo(
    () =>
      conflictState === "comparing" && latestForCompare
        ? compareWithLatest(latestForCompare, draft)
        : null,
    [conflictState, latestForCompare, draft],
  );

  const baseUrlId = `${idBase}-base-url`;
  const credentialInputId = `${idBase}-credential-version`;
  const testProfileId = `${idBase}-test-profile`;
  const environmentId = `${idBase}-environment`;
  const limitIds: Record<keyof LimitsDraft, string> = {
    max_concurrency: `${idBase}-limit-concurrency`,
    max_requests_per_minute: `${idBase}-limit-rpm`,
    max_cost_per_call_micros: `${idBase}-limit-cost`,
  };
  const limitLabels: Record<keyof LimitsDraft, string> = {
    max_concurrency: t(($) => $.model_api.connection.limit_concurrency),
    max_requests_per_minute: t(($) => $.model_api.connection.limit_rpm),
    max_cost_per_call_micros: t(($) => $.model_api.connection.limit_cost),
  };
  const limitTestIds: Record<keyof LimitsDraft, string> = {
    max_concurrency: "model-api-limit-concurrency",
    max_requests_per_minute: "model-api-limit-rpm",
    max_cost_per_call_micros: "model-api-limit-cost",
  };

  return (
    <div className="space-y-2.5" data-testid="model-api-editor">
      <div
        role="status"
        aria-live="polite"
        className="sr-only"
        data-testid="model-api-editor-announce"
      >
        {announcement}
      </div>

      <SettingsCard>
        <SettingsRow
          label={t(($) => $.model_api.activation.title)}
          description={t(($) => $.model_api.activation.description)}
        >
          <div className="flex items-center gap-3">
            <span className="text-label text-foreground">
              {view.enabled
                ? t(($) => $.model_api.activation.enabled)
                : t(($) => $.model_api.activation.disabled)}
            </span>
            <Switch
              checked={view.enabled}
              disabled={switchDisabled}
              onCheckedChange={(checked) => {
                if (switchDisabled || stateSavingRef.current || savingRef.current) {
                  return;
                }
                setStateError(null);
                stateConfirmRevRef.current = view.rev;
                setStateConfirm(checked ? "enable" : "disable");
              }}
              aria-label={t(($) => $.model_api.activation.switch_label)}
              aria-describedby={
                blocker !== null || dirty ? activationHintId : undefined
              }
              data-testid="model-api-activation-switch"
            />
          </div>
        </SettingsRow>
        {blocker !== null ? (
          <div
            id={activationHintId}
            data-testid="model-api-enable-blocked"
            className="flex items-start gap-2 px-4 py-3 text-caption leading-5 text-muted-foreground"
          >
            <AlertTriangle
              aria-hidden="true"
              className="mt-0.5 size-4 shrink-0 text-destructive"
            />
            <span>
              <EnableBlockerMessage blocker={blocker} />
            </span>
          </div>
        ) : dirty ? (
          <div
            id={activationHintId}
            data-testid="model-api-activation-hint"
            className="px-4 py-3 text-caption leading-5 text-muted-foreground"
          >
            {t(($) => $.model_api.activation.blocked_unsaved)}
          </div>
        ) : null}
        {stateError ? (
          <div
            role="alert"
            data-testid={
              stateError.kind === "failed"
                ? "model-api-state-error"
                : "model-api-state-conflict"
            }
            className="flex min-h-14 items-center justify-between gap-3 px-4 py-3"
          >
            <div className="flex min-w-0 items-start gap-2 text-label text-foreground">
              <AlertCircle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <span className="min-w-0 text-pretty">
                {stateError.kind === "failed"
                  ? t(($) => $.model_api.activation.state_failed)
                  : stateError.kind === "conflict"
                    ? t(($) => $.model_api.activation.state_conflict)
                    : t(($) => $.model_api.activation.state_refresh_failed)}
              </span>
            </div>
            {stateError.kind === "failed" ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={formLocked || stateRetryBlocked}
                onClick={() => runStateChange(stateError.enabled)}
                data-testid="model-api-state-retry"
              >
                {t(($) => $.model_api.activation.state_retry)}
              </Button>
            ) : (
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={stateRefreshing}
                onClick={refreshStateConflict}
                data-testid="model-api-state-refresh"
              >
                {t(($) => $.model_api.activation.state_conflict_refresh)}
              </Button>
            )}
          </div>
        ) : null}
      </SettingsCard>

      {showConflictAlert ? (
        <SettingsCard>
          <div
            role="alert"
            data-testid="model-api-conflict"
            className="space-y-2 px-4 py-3"
          >
            <div className="flex items-start gap-2 text-label text-foreground">
              <AlertTriangle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <div className="min-w-0">
                <div className="font-medium">
                  {t(($) => $.model_api.editor.conflict_title)}
                </div>
                <div className="mt-0.5 text-caption leading-5 text-muted-foreground">
                  {conflictState === "refresh_failed"
                    ? t(($) => $.model_api.editor.conflict_refresh_failed)
                    : t(($) => $.model_api.editor.conflict_description)}
                </div>
              </div>
            </div>
            <div className="flex justify-end">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={conflictState === "refreshing"}
                onClick={refreshAndCompare}
                data-testid="model-api-conflict-refresh"
              >
                {conflictState === "refreshing"
                  ? t(($) => $.model_api.editor.conflict_refreshing)
                  : t(($) => $.model_api.editor.conflict_refresh)}
              </Button>
            </div>
          </div>
        </SettingsCard>
      ) : null}

      {comparison && latestForCompare ? (
        <>
          <CompareTable comparison={comparison} latestRev={latestForCompare.rev} />
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-end">
            <div className="text-caption leading-5 text-muted-foreground sm:mr-auto">
              {t(($) => $.model_api.editor.keep_draft_hint)}
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={useLatestSaved}
              data-testid="model-api-use-latest"
            >
              {t(($) => $.model_api.editor.use_latest)}
            </Button>
            <Button
              type="button"
              variant="default"
              size="sm"
              onClick={keepMyDraft}
              data-testid="model-api-keep-draft"
            >
              {t(($) => $.model_api.editor.keep_draft)}
            </Button>
          </div>
        </>
      ) : null}

      <form
        ref={formRef}
        noValidate
        onSubmit={handleSubmit}
        aria-busy={formLocked || undefined}
        className="space-y-2.5"
      >
        {errors._form ? (
          <SettingsCard>
            <div
              role="alert"
              data-testid="model-api-validation-error"
              className="flex items-start gap-2 px-4 py-3 text-caption leading-5 text-foreground"
            >
              <AlertCircle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <span>
                <ValidationMessage code={errors._form} />
              </span>
            </div>
          </SettingsCard>
        ) : null}
        {errorKeys.length > 0 ? (
          <SettingsCard>
            <div
              role="alert"
              data-testid="model-api-validation-error"
              className="flex items-start gap-2 px-4 py-3 text-caption leading-5 text-foreground"
            >
              <AlertCircle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <div className="min-w-0">
                <div className="font-medium">
                  {t(($) => $.model_api.editor.validation_title)}
                </div>
                <div className="mt-0.5 text-muted-foreground">
                  {t(($) => $.model_api.editor.validation_summary, {
                    fields: validationSummary,
                  })}
                </div>
              </div>
            </div>
          </SettingsCard>
        ) : null}

        {saveError ? (
          <SettingsCard>
            <div
              role="alert"
              data-testid="model-api-save-error"
              className="flex min-h-14 items-center justify-between gap-3 px-4 py-3"
            >
              <div className="flex min-w-0 items-start gap-2 text-label text-foreground">
                <AlertCircle
                  aria-hidden="true"
                  className="mt-0.5 size-4 shrink-0 text-destructive"
                />
                <div className="min-w-0">
                  <div className="font-medium">
                    {t(($) => $.model_api.editor.save_failed_title)}
                  </div>
                  <div className="mt-0.5 text-caption leading-5 text-muted-foreground">
                    {saveFailureDetail(saveError)}
                  </div>
                </div>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={formLocked}
                onClick={retrySave}
                data-testid="model-api-save-retry"
              >
                {t(($) => $.model_api.editor.retry)}
              </Button>
            </div>
          </SettingsCard>
        ) : null}

        <SettingsCard>
          <div className="px-4 py-3">
            <div className="text-label font-medium text-foreground">
              {t(($) => $.model_api.editor.connection_title)}
            </div>
            <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
              {t(($) => $.model_api.editor.connection_description)}
            </div>
          </div>
          <FormRow
            id={baseUrlId}
            label={t(($) => $.model_api.connection.base_url)}
            error={
              errors.base_url ? (
                <ValidationMessage code={errors.base_url} />
              ) : null
            }
          >
            <Input
              id={baseUrlId}
              type="text"
              inputMode="url"
              value={draft.base_url}
              disabled={formLocked}
              onChange={(event) => updateConnection("base_url", event.target.value)}
              aria-invalid={errors.base_url ? true : undefined}
              aria-describedby={
                errors.base_url ? `${baseUrlId}-error` : undefined
              }
              data-testid="model-api-base-url"
              data-field="base_url"
            />
          </FormRow>
          <FormRow
            id={environmentId}
            label={t(($) => $.model_api.connection.environment)}
            error={
              errors.environment ? (
                <ValidationMessage code={errors.environment} />
              ) : null
            }
          >
            <Input
              id={environmentId}
              type="text"
              value={draft.environment}
              disabled={formLocked}
              onChange={(event) =>
                updateConnection("environment", event.target.value)
              }
              aria-invalid={errors.environment ? true : undefined}
              aria-describedby={
                errors.environment ? `${environmentId}-error` : undefined
              }
              data-testid="model-api-environment"
              data-field="environment"
            />
          </FormRow>
          <SettingsRow label={t(($) => $.model_api.connection.egress_permit)}>
            <Checkbox
              checked={draft.egress_permit}
              disabled={formLocked}
              onCheckedChange={(checked) =>
                updateConnection("egress_permit", checked === true)
              }
              aria-label={t(($) => $.model_api.connection.egress_permit)}
              data-testid="model-api-egress-permit"
            />
          </SettingsRow>
          <SettingsRow
            label={t(($) => $.model_api.connection.secret)}
            description={t(($) => $.model_api.editor.secret_hint)}
          >
            <span
              className="text-label text-foreground"
              data-testid="model-api-secret-status"
            >
              {view.secret_configured
                ? t(($) => $.model_api.connection.secret_configured)
                : t(($) => $.model_api.connection.secret_not_configured)}
            </span>
          </SettingsRow>
          {(
            [
              "max_concurrency",
              "max_requests_per_minute",
              "max_cost_per_call_micros",
            ] as const
          ).map((key) => {
            const id = limitIds[key];
            const error = errors[`limits.${key}`];
            return (
              <FormRow
                key={key}
                id={id}
                label={limitLabels[key]}
                error={error ? <ValidationMessage code={error} /> : null}
              >
                <Input
                  id={id}
                  type="text"
                  inputMode="numeric"
                  value={draft.limits[key]}
                  disabled={formLocked}
                  onChange={(event) => updateLimit(key, event.target.value)}
                  aria-invalid={error ? true : undefined}
                  aria-describedby={error ? `${id}-error` : undefined}
                  data-testid={limitTestIds[key]}
                  data-field={`limits.${key}`}
                />
              </FormRow>
            );
          })}
        </SettingsCard>

        <SettingsCard>
          <div className="flex items-start justify-between gap-4 px-4 py-3">
            <div className="min-w-0">
              <div className="text-label font-medium text-foreground">
                {t(($) => $.model_api.editor.profiles_title)}
              </div>
              <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
                {t(($) => $.model_api.editor.profiles_description)}
              </div>
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={formLocked}
              onClick={addProfile}
              data-testid="model-api-add-profile"
            >
              {t(($) => $.model_api.editor.add_profile)}
            </Button>
          </div>
          {draft.profiles.length === 0 ? (
            <div className="px-4 py-3 text-caption leading-5 text-muted-foreground">
              {t(($) => $.model_api.profiles.empty)}
            </div>
          ) : (
            draft.profiles.map((profile) => {
              const prefix = `profiles.${profile.key}`;
              const profileName =
                profile.label.trim() ||
                profile.id.trim() ||
                t(($) => $.model_api.editor.new_profile);
              const fieldId = (field: string) =>
                `${idBase}-profile-${profile.key}-${field}`;
              const idFieldId = fieldId("id");
              const labelFieldId = fieldId("label");
              const modelFieldId = fieldId("model");
              const stepsErrorId = fieldId("steps-error");
              const idError = errors[`${prefix}.id`];
              const labelError = errors[`${prefix}.label`];
              const modelError = errors[`${prefix}.model`];
              const stepsError = errors[`${prefix}.steps`];
              const inputError = errors[`${prefix}.max_input_bytes`];
              const outputError = errors[`${prefix}.max_output_tokens`];
              const costError = errors[`${prefix}.max_cost_per_call_micros`];
              const stepsLabelId = fieldId("steps-label");
              return (
                <fieldset
                  key={profile.key}
                  className="min-w-0 space-y-3 px-4 py-4"
                  data-testid="model-api-profile-editor"
                  data-profile-key={profile.key}
                >
                  <legend className="float-none mb-1 w-full p-0 text-label font-medium text-foreground">
                    {t(($) => $.model_api.editor.profile_heading, {
                      name: profileName,
                    })}
                  </legend>
                  <div className="flex justify-end">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={formLocked}
                      onClick={() => removeProfile(profile.key)}
                      aria-label={`${t(($) => $.model_api.editor.remove_profile)} ${profileName}`}
                      data-testid="model-api-profile-remove"
                    >
                      {t(($) => $.model_api.editor.remove_profile)}
                    </Button>
                  </div>
                  <div className="grid gap-3 sm:grid-cols-2">
                    <ProfileField
                      id={idFieldId}
                      label={
                        profile.existing
                          ? t(($) => $.model_api.editor.profile_id_readonly)
                          : t(($) => $.model_api.editor.profile_id)
                      }
                      error={
                        idError ? <ValidationMessage code={idError} /> : null
                      }
                    >
                      <Input
                        id={idFieldId}
                        type="text"
                        value={profile.id}
                        readOnly={profile.existing}
                        disabled={formLocked}
                        onChange={(event) =>
                          updateProfile(profile.key, { id: event.target.value }, "id")
                        }
                        aria-invalid={idError ? true : undefined}
                        aria-describedby={
                          idError ? `${idFieldId}-error` : undefined
                        }
                        data-testid="model-api-profile-id"
                        data-field={`${prefix}.id`}
                      />
                    </ProfileField>
                    <ProfileField
                      id={labelFieldId}
                      label={t(($) => $.model_api.editor.profile_label)}
                      error={
                        labelError ? (
                          <ValidationMessage code={labelError} />
                        ) : null
                      }
                    >
                      <Input
                        id={labelFieldId}
                        type="text"
                        value={profile.label}
                        disabled={formLocked}
                        onChange={(event) =>
                          updateProfile(
                            profile.key,
                            { label: event.target.value },
                            "label",
                          )
                        }
                        aria-invalid={labelError ? true : undefined}
                        aria-describedby={
                          labelError ? `${labelFieldId}-error` : undefined
                        }
                        data-testid="model-api-profile-label"
                        data-field={`${prefix}.label`}
                      />
                    </ProfileField>
                    <ProfileField
                      id={modelFieldId}
                      label={t(($) => $.model_api.editor.profile_model)}
                      error={
                        modelError ? (
                          <ValidationMessage code={modelError} />
                        ) : null
                      }
                    >
                      <Input
                        id={modelFieldId}
                        type="text"
                        value={profile.model}
                        disabled={formLocked}
                        onChange={(event) =>
                          updateProfile(
                            profile.key,
                            { model: event.target.value },
                            "model",
                          )
                        }
                        aria-invalid={modelError ? true : undefined}
                        aria-describedby={
                          modelError ? `${modelFieldId}-error` : undefined
                        }
                        data-testid="model-api-profile-model"
                        data-field={`${prefix}.model`}
                      />
                    </ProfileField>
                    <div className="min-w-0 space-y-1">
                      <div
                        id={stepsLabelId}
                        className="text-caption font-medium leading-4 text-foreground"
                      >
                        {t(($) => $.model_api.editor.profile_steps)}
                      </div>
                      <div
                        role="group"
                        aria-labelledby={stepsLabelId}
                        className="flex flex-wrap items-center gap-x-4 gap-y-2 py-1"
                      >
                        {MODEL_API_STEPS.map((step) => (
                          <div
                            key={step}
                            className="inline-flex items-center gap-1.5 text-label text-foreground"
                          >
                            <Checkbox
                              checked={profile.steps.includes(step)}
                              disabled={formLocked}
                              onCheckedChange={() =>
                                toggleProfileStep(profile.key, step)
                              }
                              aria-label={stepLabel(step)}
                              aria-invalid={stepsError ? true : undefined}
                              aria-describedby={
                                stepsError ? stepsErrorId : undefined
                              }
                              data-testid={`model-api-profile-step-${step}`}
                            />
                            <span>{stepLabel(step)}</span>
                          </div>
                        ))}
                      </div>
                      {stepsError ? (
                        <p
                          id={stepsErrorId}
                          className="text-caption leading-4 text-destructive"
                        >
                          <ValidationMessage code={stepsError} />
                        </p>
                      ) : null}
                    </div>
                    <div className="flex items-center gap-2 sm:col-span-2">
                      <Checkbox
                        id={fieldId("enabled")}
                        checked={profile.enabled}
                        disabled={formLocked}
                        onCheckedChange={(checked) =>
                          updateProfile(profile.key, { enabled: checked === true })
                        }
                        aria-label={t(($) => $.model_api.editor.profile_enabled)}
                        data-testid="model-api-profile-enabled"
                      />
                      <span className="text-label text-foreground">
                        {t(($) => $.model_api.editor.profile_enabled)}
                      </span>
                    </div>
                    <ProfileField
                      id={fieldId("max_input_bytes")}
                      label={t(($) => $.model_api.profiles.limit_input)}
                      error={
                        inputError ? (
                          <ValidationMessage code={inputError} />
                        ) : null
                      }
                    >
                      <Input
                        id={fieldId("max_input_bytes")}
                        type="text"
                        inputMode="numeric"
                        value={profile.max_input_bytes}
                        disabled={formLocked}
                        onChange={(event) =>
                          updateProfile(
                            profile.key,
                            { max_input_bytes: event.target.value },
                            "max_input_bytes",
                          )
                        }
                        aria-invalid={inputError ? true : undefined}
                        aria-describedby={
                          inputError
                            ? `${fieldId("max_input_bytes")}-error`
                            : undefined
                        }
                        data-testid="model-api-profile-limit-input"
                        data-field={`${prefix}.max_input_bytes`}
                      />
                    </ProfileField>
                    <ProfileField
                      id={fieldId("max_output_tokens")}
                      label={t(($) => $.model_api.profiles.limit_output)}
                      error={
                        outputError ? (
                          <ValidationMessage code={outputError} />
                        ) : null
                      }
                    >
                      <Input
                        id={fieldId("max_output_tokens")}
                        type="text"
                        inputMode="numeric"
                        value={profile.max_output_tokens}
                        disabled={formLocked}
                        onChange={(event) =>
                          updateProfile(
                            profile.key,
                            { max_output_tokens: event.target.value },
                            "max_output_tokens",
                          )
                        }
                        aria-invalid={outputError ? true : undefined}
                        aria-describedby={
                          outputError
                            ? `${fieldId("max_output_tokens")}-error`
                            : undefined
                        }
                        data-testid="model-api-profile-limit-output"
                        data-field={`${prefix}.max_output_tokens`}
                      />
                    </ProfileField>
                    <ProfileField
                      id={fieldId("max_cost_per_call_micros")}
                      label={t(($) => $.model_api.profiles.limit_cost)}
                      error={
                        costError ? (
                          <ValidationMessage code={costError} />
                        ) : null
                      }
                    >
                      <Input
                        id={fieldId("max_cost_per_call_micros")}
                        type="text"
                        inputMode="numeric"
                        value={profile.max_cost_per_call_micros}
                        disabled={formLocked}
                        onChange={(event) =>
                          updateProfile(
                            profile.key,
                            { max_cost_per_call_micros: event.target.value },
                            "max_cost_per_call_micros",
                          )
                        }
                        aria-invalid={costError ? true : undefined}
                        aria-describedby={
                          costError
                            ? `${fieldId("max_cost_per_call_micros")}-error`
                            : undefined
                        }
                        data-testid="model-api-profile-limit-cost"
                        data-field={`${prefix}.max_cost_per_call_micros`}
                      />
                    </ProfileField>
                  </div>
                </fieldset>
              );
            })
          )}
        </SettingsCard>

        <SettingsCard>
          <div className="px-4 py-3">
            <div className="text-label font-medium text-foreground">
              {t(($) => $.model_api.editor.defaults_title)}
            </div>
            <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
              {t(($) => $.model_api.editor.defaults_description)}
            </div>
          </div>
          {MODEL_API_STEPS.map((step) => {
            const id = `${idBase}-default-${step}`;
            const value = draft.default_profiles[step] ?? "";
            const candidates = draft.profiles.filter(
              (profile) =>
                profile.id.trim().length > 0 &&
                profile.enabled &&
                profile.steps.includes(step),
            );
            const valueIsCandidate = candidates.some(
              (profile) => profile.id.trim() === value,
            );
            const error = errors[`default_profiles.${step}`];
            return (
              <FormRow
                key={step}
                id={id}
                label={t(($) => $.model_api.editor.step_default, {
                  step: stepLabel(step),
                })}
                error={error ? <ValidationMessage code={error} /> : null}
              >
                <select
                  id={id}
                  value={value}
                  disabled={formLocked}
                  onChange={(event) => updateDefault(step, event.target.value)}
                  aria-invalid={error ? true : undefined}
                  aria-describedby={error ? `${id}-error` : undefined}
                  data-testid={`model-api-default-${step}`}
                  data-field={`default_profiles.${step}`}
                  className="h-8 w-full rounded-input border border-input bg-background px-2.5 text-body text-foreground outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring aria-invalid:border-destructive aria-invalid:ring-1 aria-invalid:ring-destructive/40"
                >
                  <option value="">
                    {t(($) => $.model_api.editor.default_none)}
                  </option>
                  {value.length > 0 && !valueIsCandidate ? (
                    <option value={value}>
                      {t(($) => $.model_api.editor.default_unavailable, {
                        id: value,
                      })}
                    </option>
                  ) : null}
                  {candidates.map((profile) => (
                    <option
                      key={profile.key}
                      value={profile.id.trim()}
                    >
                      {t(($) => $.model_api.editor.default_option, {
                        label:
                          profile.label.trim() || profile.id.trim(),
                        id: profile.id.trim(),
                      })}
                    </option>
                  ))}
                </select>
              </FormRow>
            );
          })}
        </SettingsCard>

        {!baseView.configured ? (
          <p className="text-caption leading-5 text-muted-foreground">
            {t(($) => $.model_api.editor.first_save_note)}
          </p>
        ) : null}

        <div
          className="flex flex-wrap items-center justify-between gap-3"
          data-testid="model-api-save-bar"
        >
          <div className="text-caption leading-5 text-muted-foreground">
            {dirty ? t(($) => $.model_api.editor.unsaved_changes) : null}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <SettingsSaveState
              status={saveStatus}
              savingLabel={t(($) => $.model_api.editor.saving)}
              savedLabel={t(($) => $.model_api.editor.saved)}
              errorLabel={t(($) => $.model_api.editor.save_failed_title)}
            />
            <Button
              type="button"
              variant="outline"
              onClick={discardChanges}
              disabled={!dirty || saving || stateSaving}
              data-testid="model-api-discard"
            >
              {t(($) => $.model_api.editor.discard)}
            </Button>
            <Button
              type="submit"
              disabled={!dirty || saving || stateSaving || conflictBlocked}
              data-testid="model-api-save"
            >
              {saving
                ? t(($) => $.model_api.editor.saving)
                : t(($) => $.model_api.editor.save)}
            </Button>
          </div>
        </div>
      </form>

      <SettingsCard>
        <div className="px-4 py-3" data-testid="model-api-credential-card">
          <div className="text-label font-medium text-foreground">
            {t(($) => $.model_api.credential.title)}
          </div>
          <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
            {t(($) => $.model_api.credential.description)}
          </div>
        </div>
        <SettingsRow label={t(($) => $.model_api.connection.secret)}>
          <span
            className="text-label text-foreground"
            data-testid="model-api-credential-status"
          >
            {view.secret_configured
              ? t(($) => $.model_api.connection.secret_configured)
              : t(($) => $.model_api.connection.secret_not_configured)}
          </span>
        </SettingsRow>
        <FormRow
          id={credentialInputId}
          label={t(($) => $.model_api.credential.label)}
          error={
            secretInvalid ? (
              <span data-testid="model-api-credential-invalid">
                {t(($) => $.model_api.credential.invalid)}
              </span>
            ) : null
          }
        >
          <Input
            id={credentialInputId}
            type="text"
            value={secretVersion}
            disabled={credentialActionDisabled || secretConflictPending}
            autoComplete="off"
            autoCorrect="off"
            autoCapitalize="off"
            spellCheck={false}
            data-1p-ignore
            data-lpignore="true"
            onChange={(event) => {
              if (credentialActionDisabled || secretConflictPending) return;
              setSecretVersion(event.target.value);
              if (secretInvalid) setSecretInvalid(false);
            }}
            aria-invalid={secretInvalid ? true : undefined}
            aria-describedby={
              secretInvalid ? `${credentialInputId}-error` : undefined
            }
            data-testid="model-api-credential-input"
            data-field="secret_version_id"
          />
        </FormRow>
        <div className="px-4 pb-3 text-caption leading-5 text-muted-foreground">
          {t(($) => $.model_api.credential.hint)}
        </div>
        {credentialBlocker !== null ? (
          <div
            data-testid="model-api-credential-blocked"
            className="flex items-start gap-2 px-4 py-3 text-caption leading-5 text-muted-foreground"
          >
            <AlertTriangle
              aria-hidden="true"
              className="mt-0.5 size-4 shrink-0 text-destructive"
            />
            <span>{credentialBlockerText(credentialBlocker)}</span>
          </div>
        ) : null}
        {secretFeedback ? (
          secretFeedback.kind === "conflict" ||
          secretFeedback.kind === "unconfirmed" ||
          secretFeedback.kind === "refresh_failed" ? (
            <div
              role="alert"
              data-testid="model-api-credential-conflict"
              className="flex min-h-14 items-center justify-between gap-3 px-4 py-3"
            >
              <div className="flex min-w-0 items-start gap-2 text-label text-foreground">
                <AlertCircle
                  aria-hidden="true"
                  className="mt-0.5 size-4 shrink-0 text-destructive"
                />
                <span className="min-w-0 text-pretty">
                  {secretFeedback.kind === "conflict"
                    ? t(($) => $.model_api.credential.conflict)
                    : secretFeedback.kind === "unconfirmed"
                      ? t(($) => $.model_api.credential.unconfirmed)
                      : t(($) => $.model_api.credential.refresh_failed)}
                </span>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={secretRefreshing}
                onClick={refreshCredentialConflict}
                data-testid="model-api-credential-refresh"
              >
                {secretRefreshing
                  ? t(($) => $.model_api.credential.refreshing)
                  : t(($) => $.model_api.credential.refresh)}
              </Button>
            </div>
          ) : (
            <div
              role="alert"
              data-testid="model-api-credential-error"
              className="flex items-start gap-2 px-4 py-3 text-label text-foreground"
            >
              <AlertCircle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <div className="min-w-0">
                <div className="text-pretty">
                  {secretFeedback.kind === "enabled"
                    ? t(($) => $.model_api.credential.enabled)
                    : secretFeedback.kind === "failed"
                      ? secretFeedback.reason
                        ? t(($) => $.model_api.credential.failed_reason, {
                            reason: reasonText(secretFeedback.reason),
                          })
                        : t(($) => $.model_api.credential.failed)
                      : null}
                </div>
                {secretFeedback.kind === "failed" &&
                secretFeedback.requestId ? (
                  <div className="mt-0.5 text-caption leading-5 text-muted-foreground">
                    {t(($) => $.model_api.editor.request_id, {
                      requestId: secretFeedback.requestId,
                    })}
                  </div>
                ) : null}
              </div>
            </div>
          )
        ) : null}
        <div className="flex justify-end px-4 py-3">
          <Button
            type="button"
            variant="default"
            size="sm"
            disabled={credentialActionDisabled}
            onClick={openCredentialConfirm}
            data-testid="model-api-credential-submit"
          >
            {secretSubmitting ? (
              <Loader2
                className="size-4 animate-spin motion-reduce:animate-none"
                aria-hidden="true"
              />
            ) : null}
            {view.secret_configured
              ? t(($) => $.model_api.credential.replace)
              : t(($) => $.model_api.credential.submit)}
          </Button>
        </div>
      </SettingsCard>

      <SettingsCard>
        <div className="px-4 py-3" data-testid="model-api-test-card">
          <div className="text-label font-medium text-foreground">
            {t(($) => $.model_api.test.title)}
          </div>
          <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
            {t(($) => $.model_api.test.description)}
          </div>
        </div>
        <FormRow
          id={testProfileId}
          label={t(($) => $.model_api.test.profile_label)}
        >
          <select
            id={testProfileId}
            value={effectiveTestProfileId}
            disabled={
              saving ||
              stateSaving ||
              secretSubmitting ||
              testing ||
              testConflictPending ||
              testRefreshing
            }
            onChange={(event) => setSelectedProfileId(event.target.value)}
            data-testid="model-api-test-profile"
            className="h-8 w-full rounded-input border border-input bg-background px-2.5 text-body text-foreground outline-none focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
          >
            {testableProfiles.length === 0 ? (
              <option value="">
                {t(($) => $.model_api.editor.default_none)}
              </option>
            ) : (
              testableProfiles.map((profile) => (
                <option key={profile.id} value={profile.id}>
                  {t(($) => $.model_api.test.profile_option, {
                    label: profile.label.trim() || profile.id,
                    id: profile.id,
                  })}
                </option>
              ))
            )}
          </select>
        </FormRow>
        {testBlocker !== null ? (
          <div
            data-testid="model-api-test-blocked"
            className="flex items-start gap-2 px-4 py-3 text-caption leading-5 text-muted-foreground"
          >
            <AlertTriangle
              aria-hidden="true"
              className="mt-0.5 size-4 shrink-0 text-destructive"
            />
            <span>{testBlockerText(testBlocker)}</span>
          </div>
        ) : null}
        {testFeedback ? (
          <div
            data-testid="model-api-test-result"
            role="group"
            aria-label={t(($) => $.model_api.test.title)}
            className="space-y-1 px-4 py-3"
          >
            {testFeedback.state === "success" ? (
              <div
                data-testid="model-api-test-success"
                className="text-label text-foreground"
              >
                <span className="text-pretty">
                  {testFeedback.requestId
                    ? t(($) => $.model_api.test.result_success, {
                        ms: testFeedback.latencyMs,
                        requestId: testFeedback.requestId,
                      })
                    : t(($) => $.model_api.test.result_success_no_request, {
                        ms: testFeedback.latencyMs,
                      })}
                </span>
              </div>
            ) : (
              <div className="flex min-h-10 items-start justify-between gap-3">
                <div className="flex min-w-0 items-start gap-2 text-label text-foreground">
                  <AlertCircle
                    aria-hidden="true"
                    className="mt-0.5 size-4 shrink-0 text-destructive"
                  />
                  <div className="min-w-0">
                    <div
                      data-testid="model-api-test-failure"
                      className="text-pretty"
                    >
                      {t(($) => $.model_api.test.result_failure, {
                        reason: failureText(testFeedback.kind),
                      })}
                    </div>
                    {testFeedback.requestId ? (
                      <div
                        data-testid="model-api-test-request-id"
                        className="mt-0.5 text-caption leading-5 text-muted-foreground"
                      >
                        {t(($) => $.model_api.editor.request_id, {
                          requestId: testFeedback.requestId,
                        })}
                      </div>
                    ) : null}
                    {testFeedback.kind === "conflict" &&
                    testRefreshFailed ? (
                      <div className="mt-0.5 text-caption leading-5 text-muted-foreground">
                        {t(($) => $.model_api.test.refresh_failed)}
                      </div>
                    ) : null}
                  </div>
                </div>
                {testFeedback.kind === "conflict" ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={testRefreshing}
                    onClick={refreshTestConflict}
                    data-testid="model-api-test-refresh"
                  >
                    {testRefreshing
                      ? t(($) => $.model_api.test.refreshing)
                      : t(($) => $.model_api.test.refresh)}
                  </Button>
                ) : null}
              </div>
            )}
          </div>
        ) : null}
        <div className="flex justify-end px-4 py-3">
          <Button
            type="button"
            variant="default"
            size="sm"
            disabled={testActionDisabled}
            onClick={runTest}
            data-testid="model-api-test-button"
          >
            {testing ? (
              <Loader2
                className="size-4 animate-spin motion-reduce:animate-none"
                aria-hidden="true"
              />
            ) : null}
            {testing
              ? t(($) => $.model_api.test.testing)
              : t(($) => $.model_api.test.submit)}
          </Button>
        </div>
      </SettingsCard>

      <ConfirmDialog
        open={confirmSaveOpen}
        onOpenChange={(open) => {
          if (!open && saving) return;
          setConfirmSaveOpen(open);
        }}
        title={t(($) => $.model_api.editor.save_confirm_title)}
        description={t(($) => $.model_api.editor.save_confirm_description)}
        confirmLabel={t(($) => $.model_api.editor.save_confirm_button)}
        cancelLabel={t(($) => $.model_api.editor.cancel)}
        pending={saving}
        onConfirm={confirmSave}
        testId="model-api-save-dialog"
        confirmTestId="model-api-save-confirm"
      >
        <ul
          className="space-y-1 text-caption leading-5 text-muted-foreground"
          data-testid="model-api-save-impact"
        >
          <li className="font-medium text-foreground">
            {t(($) => $.model_api.editor.save_confirm_impact)}
          </li>
          <li>{t(($) => $.model_api.editor.impact_tenant_wide)}</li>
          {impact.createsDisabled ? (
            <li data-testid="model-api-impact-disabled">
              {t(($) => $.model_api.editor.impact_creates_disabled)}
            </li>
          ) : null}
          {impact.endpointChanged ? (
            <li data-testid="model-api-impact-endpoint">
              {t(($) => $.model_api.editor.impact_endpoint_changed)}
            </li>
          ) : null}
          {impact.environmentChanged ? (
            <li data-testid="model-api-impact-environment">
              {t(($) => $.model_api.editor.impact_environment_changed)}
            </li>
          ) : null}
          {impact.egressRevoked ? (
            <li data-testid="model-api-impact-egress">
              {t(($) => $.model_api.editor.impact_egress_revoked)}
            </li>
          ) : null}
          <li data-testid="model-api-impact-deletions">
            {impact.deletedProfileIds.length > 0
              ? t(($) => $.model_api.editor.impact_deleted_profiles, {
                  ids: impact.deletedProfileIds.join(", "),
                })
              : t(($) => $.model_api.editor.impact_no_deletions)}
          </li>
        </ul>
      </ConfirmDialog>

      <ConfirmDialog
        open={stateConfirm !== null}
        onOpenChange={(open) => {
          if (!open && stateSaving) return;
          if (!open) {
            stateConfirmRevRef.current = null;
            setStateConfirm(null);
          }
        }}
        title={
          stateConfirm === "disable"
            ? t(($) => $.model_api.activation.disable_title)
            : t(($) => $.model_api.activation.enable_title)
        }
        description={
          stateConfirm === "disable"
            ? t(($) => $.model_api.activation.disable_description)
            : t(($) => $.model_api.activation.enable_description)
        }
        confirmLabel={
          stateConfirm === "disable"
            ? t(($) => $.model_api.activation.disable_confirm)
            : t(($) => $.model_api.activation.enable_confirm)
        }
        cancelLabel={t(($) => $.model_api.editor.cancel)}
        pending={stateSaving}
        onConfirm={() => {
          if (stateConfirm !== null) {
            runStateChange(stateConfirm === "enable", {
              confirmedRev: stateConfirmRevRef.current ?? -1,
            });
          }
        }}
        testId="model-api-state-dialog"
        confirmTestId="model-api-state-confirm"
      />

      <ConfirmDialog
        open={secretConfirmOpen}
        onOpenChange={(open) => {
          if (!open) {
            closeCredentialConfirm();
            return;
          }
          setSecretConfirmOpen(true);
        }}
        title={
          view.secret_configured
            ? t(($) => $.model_api.credential.confirm_title_replace)
            : t(($) => $.model_api.credential.confirm_title_set)
        }
        description={
          view.secret_configured
            ? t(($) => $.model_api.credential.confirm_description_replace)
            : t(($) => $.model_api.credential.confirm_description_set)
        }
        confirmLabel={
          view.secret_configured
            ? t(($) => $.model_api.credential.confirm_replace_button)
            : t(($) => $.model_api.credential.confirm_button)
        }
        cancelLabel={t(($) => $.model_api.editor.cancel)}
        pending={secretSubmitting}
        onConfirm={confirmCredentialBind}
        testId="model-api-secret-dialog"
        confirmTestId="model-api-secret-confirm"
      >
        <ul
          className="space-y-1 text-caption leading-5 text-muted-foreground"
          data-testid="model-api-secret-impact"
        >
          <li>{t(($) => $.model_api.credential.confirm_impact_tenant)}</li>
          <li data-testid="model-api-secret-impact-disabled">
            {t(($) => $.model_api.credential.confirm_impact_disabled)}
          </li>
          {view.secret_configured ? (
            <li data-testid="model-api-secret-impact-rotation">
              {t(($) => $.model_api.credential.confirm_impact_rotation)}
            </li>
          ) : null}
        </ul>
      </ConfirmDialog>
    </div>
  );
}
