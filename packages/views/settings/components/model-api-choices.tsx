"use client";

import React, { useEffect, useId, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { errorCode } from "@multica/core/api/errors";
import {
  createModelApiIdempotencyKey,
  modelApiApi,
  modelApiKeys,
  workspaceChoicesIfMatch,
  type WorkspaceModelApiView,
} from "@multica/core/model-api";
import { AlertTriangle } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { StepLabel } from "./model-api-labels";
import { SettingsCard } from "./settings-layout";

/** Split steps with a per-workspace profile choice (ARC-MUL-430 §3.2). */
const CHOICE_STEPS = ["epic", "story", "issue"] as const;
type ChoiceStep = (typeof CHOICE_STEPS)[number];
type ChoiceDraft = Record<ChoiceStep, string>;

function emptyDraft(): ChoiceDraft {
  return { epic: "", story: "", issue: "" };
}

/** Drop empty strings: an absent step inherits the enterprise default. */
function normalizeChoices(choices: Record<string, string>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [step, profileId] of Object.entries(choices)) {
    if (typeof profileId === "string" && profileId.length > 0) out[step] = profileId;
  }
  return out;
}

function canonicalJson(value: Record<string, string>): string {
  return JSON.stringify(
    Object.keys(value)
      .sort()
      .map((key) => [key, value[key]]),
  );
}

function draftFromChoices(choices: Record<string, string>): ChoiceDraft {
  const normalized = normalizeChoices(choices);
  const draft = emptyDraft();
  for (const step of CHOICE_STEPS) {
    draft[step] = normalized[step] ?? "";
  }
  return draft;
}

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

function errorStatus(error: unknown): number | undefined {
  const status = (error as { status?: unknown } | null)?.status;
  return typeof status === "number" ? status : undefined;
}

type SaveErrorKind = "generic" | "invalid" | "conflict";

interface ChoiceRequest {
  choices: Record<string, string>;
  ifMatch: string;
  idempotencyKey: string;
}

export interface WorkspaceChoicesCardProps {
  view: WorkspaceModelApiView;
  userId: string;
  tenantId: string;
  workspaceId: string;
  /** Re-read the workspace projection after a stale-revision conflict (412). */
  onRefresh: () => Promise<boolean>;
  /** A save was rejected as forbidden/not found: hide and clear the projection. */
  onDenied: () => void;
}

/**
 * Per-step workspace profile choices with restore-inheritance (ARC-MUL-430
 * §3.2 / §3.5, MAP-05 / MAP-11 / MAP-13 / MAP-14).
 *
 * The widget only ever edits `choices`; enterprise connection, secret and
 * profiles stay read-only, and the PUT body carries no other field. An invalid
 * persisted choice is surfaced and left untouched until the admin explicitly
 * picks another profile or restores inheritance — it is never auto-replaced.
 */
export function WorkspaceChoicesCard({
  view,
  userId,
  tenantId,
  workspaceId,
  onRefresh,
  onDenied,
}: WorkspaceChoicesCardProps) {
  const { t } = useT("settings");
  const queryClient = useQueryClient();
  const baseId = useId();
  const contentRef = useRef<HTMLDivElement>(null);
  const idemRef = useRef<{ signature: string; key: string } | null>(null);
  // Exact failed request snapshot so Retry replays the failed operation (same
  // body, If-Match and Idempotency-Key) rather than whatever the draft holds now.
  const failedRef = useRef<ChoiceRequest | null>(null);
  // Synchronous double-submit guard: `mutation.isPending` lags a rapid click.
  const pendingRef = useRef(false);

  const persistedChoices = useMemo(
    () => normalizeChoices(view.choices),
    [view.choices],
  );
  const [draft, setDraft] = useState<ChoiceDraft>(() =>
    draftFromChoices(view.choices),
  );
  const [errorKind, setErrorKind] = useState<SaveErrorKind | null>(null);
  const [announceSaved, setAnnounceSaved] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [focusTick, setFocusTick] = useState(0);

  // Entries for steps this client does not know yet are preserved untouched.
  const extraChoices = useMemo(() => {
    const extra: Record<string, string> = {};
    for (const [step, profileId] of Object.entries(persistedChoices)) {
      if (!(CHOICE_STEPS as readonly string[]).includes(step)) extra[step] = profileId;
    }
    return extra;
  }, [persistedChoices]);

  // Reset the draft whenever the server projection actually changes (new rev,
  // choice_rev, choices, invalid steps, or profile set) - including after a
  // conflict refresh. A background refetch with identical values leaves the
  // admin's in-progress edits alone.
  const serverSignature = useMemo(
    () =>
      JSON.stringify([
        view.rev,
        view.choice_rev,
        canonicalJson(persistedChoices),
        [...view.invalid_steps].sort(),
        view.profiles.map((profile) => [profile.id, profile.enabled, [...profile.steps].sort()]),
      ]),
    [persistedChoices, view.choice_rev, view.invalid_steps, view.profiles, view.rev],
  );
  useEffect(() => {
    setDraft(draftFromChoices(view.choices));
    idemRef.current = null;
    // A failed request must not be replayed against a newer server revision.
    if (
      failedRef.current &&
      failedRef.current.ifMatch !== workspaceChoicesIfMatch(view)
    ) {
      failedRef.current = null;
      setErrorKind((current) => (current === "generic" ? "conflict" : current));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- signature keys the projection
  }, [serverSignature]);

  useEffect(() => {
    if (focusTick === 0) return;
    contentRef.current?.focus();
  }, [focusTick]);

  const invalidStepSet = useMemo(
    () => new Set(view.invalid_steps),
    [view.invalid_steps],
  );
  const unresolvedInvalidSteps = CHOICE_STEPS.filter(
    (step) =>
      invalidStepSet.has(step) && draft[step] === (persistedChoices[step] ?? ""),
  );
  const hasUnknownInvalidStep = view.invalid_steps.some(
    (step) => !(CHOICE_STEPS as readonly string[]).includes(step),
  );

  const optionsForStep = (step: ChoiceStep) => {
    const persistedInvalid = invalidStepSet.has(step);
    return view.profiles.filter(
      (profile) =>
        profile.enabled &&
        profile.steps.includes(step) &&
        !(persistedInvalid && profile.id === persistedChoices[step]),
    );
  };

  const draftPayload = useMemo(() => {
    const choices: Record<string, string> = { ...extraChoices };
    for (const step of CHOICE_STEPS) {
      if (draft[step].length > 0) choices[step] = draft[step];
    }
    return choices;
  }, [draft, extraChoices]);

  const dirty = canonicalJson(draftPayload) !== canonicalJson(persistedChoices);
  const canRestore =
    dirty || view.invalid_steps.length > 0 || Object.keys(persistedChoices).length > 0;

  const mutation = useMutation({
    mutationFn: (input: ChoiceRequest) =>
      modelApiApi.updateWorkspaceChoices(workspaceId, {
        choices: input.choices,
        ifMatch: input.ifMatch,
        idempotencyKey: input.idempotencyKey,
      }),
    onSuccess: (updated) => {
      pendingRef.current = false;
      failedRef.current = null;
      queryClient.setQueryData(
        modelApiKeys.workspace(userId, tenantId, workspaceId),
        updated,
      );
      setErrorKind(null);
      setAnnounceSaved(true);
      setFocusTick((n) => n + 1);
    },
    onError: (error, request) => {
      pendingRef.current = false;
      failedRef.current = null;
      if (isDeniedError(error)) {
        onDenied();
        return;
      }
      const status = errorStatus(error);
      const code = errorCode(error);
      if (status === 412 || code === "REV_CONFLICT") {
        setErrorKind("conflict");
        return;
      }
      if (
        status === 422 ||
        code === "INVALID_CONFIG" ||
        code === "INVALID_PROFILE"
      ) {
        setErrorKind("invalid");
        return;
      }
      failedRef.current = request;
      setErrorKind("generic");
    },
  });

  const send = (request: ChoiceRequest) => {
    if (pendingRef.current || mutation.isPending) return;
    pendingRef.current = true;
    failedRef.current = null;
    mutation.mutate(request);
  };

  const submit = (choices: Record<string, string>) => {
    if (pendingRef.current || mutation.isPending) return;
    const ifMatch = workspaceChoicesIfMatch(view);
    const signature = `${ifMatch}|${canonicalJson(choices)}`;
    // Reuse the key while retrying the exact same body against the same
    // precondition; any change to either starts a fresh idempotency record.
    if (idemRef.current?.signature !== signature) {
      idemRef.current = { signature, key: createModelApiIdempotencyKey() };
    }
    send({ choices, ifMatch, idempotencyKey: idemRef.current.key });
  };

  const onRetryClick = () => {
    const failed = failedRef.current;
    if (!failed) return;
    if (workspaceChoicesIfMatch(view) !== failed.ifMatch) {
      failedRef.current = null;
      setErrorKind("conflict");
      return;
    }
    send(failed);
  };

  const onSelect = (step: ChoiceStep, profileId: string) => {
    setDraft((current) => ({ ...current, [step]: profileId }));
    setAnnounceSaved(false);
    if (errorKind === "generic" || errorKind === "invalid") {
      failedRef.current = null;
      setErrorKind(null);
    }
  };

  const onRefreshClick = async () => {
    if (refreshing) return;
    setRefreshing(true);
    const ok = await onRefresh();
    setRefreshing(false);
    if (ok) {
      setErrorKind(null);
      idemRef.current = null;
    }
  };

  const blockedByInvalid =
    unresolvedInvalidSteps.length > 0 || hasUnknownInvalidStep;

  return (
    <SettingsCard>
      <div ref={contentRef} tabIndex={-1} data-testid="model-api-choices" className="scroll-mt-6">
        <div className="px-4 py-3">
          <div className="text-label font-medium text-foreground">
            {t(($) => $.model_api.choices.title)}
          </div>
          <div className="mt-0.5 text-caption leading-5 text-muted-foreground">
            {t(($) => $.model_api.choices.description)}
          </div>
        </div>

        <div role="status" aria-live="polite" className="sr-only" data-testid="model-api-choices-status">
          {announceSaved ? t(($) => $.model_api.choices.saved) : ""}
        </div>

        {view.invalid_steps.length > 0 && blockedByInvalid ? (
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
                {view.invalid_steps.map((step, index) => (
                  <React.Fragment key={step}>
                    {index > 0 ? ", " : null}
                    <StepLabel step={step} />
                  </React.Fragment>
                ))}
              </div>
              <div className="mt-0.5 text-muted-foreground">
                {t(($) => $.model_api.choices.reselect_required)}
              </div>
            </div>
          </div>
        ) : null}

        {CHOICE_STEPS.map((step) => {
          const selectId = `${baseId}-${step}`;
          const hintId = `${baseId}-${step}-hint`;
          const persistedInvalidId = persistedChoices[step] ?? "";
          const unresolved = unresolvedInvalidSteps.includes(step);
          const showInvalidOption =
            invalidStepSet.has(step) && persistedInvalidId.length > 0;
          const options = optionsForStep(step);
          const value = unresolved ? persistedInvalidId : draft[step];
          return (
            <div
              key={step}
              className="flex flex-wrap items-center justify-between gap-x-6 gap-y-1.5 px-4 py-2.5"
              data-testid={`model-api-choice-step-${step}`}
            >
              <label
                htmlFor={selectId}
                className="text-label text-foreground"
              >
                <StepLabel step={step} />
              </label>
              <div className="flex min-w-0 flex-col items-end gap-1">
                <select
                  id={selectId}
                  value={value}
                  disabled={mutation.isPending}
                  aria-invalid={unresolved || undefined}
                  aria-describedby={unresolved ? hintId : undefined}
                  onChange={(event) => onSelect(step, event.target.value)}
                  className="h-8 max-w-full rounded-md border border-input bg-background px-2 text-label text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50"
                >
                  <option value="">
                    {t(($) => $.model_api.choices.inherited)}
                  </option>
                  {showInvalidOption ? (
                    <option value={persistedInvalidId}>
                      {t(($) => $.model_api.choices.invalid_option, {
                        profile: persistedInvalidId,
                      })}
                    </option>
                  ) : null}
                  {options.map((profile) => (
                    <option key={profile.id} value={profile.id}>
                      {profile.label.length > 0
                        ? `${profile.label} (${profile.id})`
                        : profile.id}
                    </option>
                  ))}
                </select>
                {unresolved ? (
                  <div
                    id={hintId}
                    className="text-caption leading-4 text-destructive"
                  >
                    {t(($) => $.model_api.choices.invalid_step_hint)}
                  </div>
                ) : null}
                {!unresolved && options.length === 0 && draft[step] === "" ? (
                  <div className="text-caption leading-4 text-muted-foreground">
                    {t(($) => $.model_api.choices.no_options)}
                  </div>
                ) : null}
              </div>
            </div>
          );
        })}

        {errorKind === "conflict" ? (
          <div
            role="alert"
            className="flex flex-wrap items-start justify-between gap-3 border-t border-surface-border px-4 py-3 text-caption leading-5 text-foreground"
            data-testid="model-api-choices-conflict"
          >
            <div className="flex min-w-0 items-start gap-2">
              <AlertTriangle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <div className="min-w-0">
                <div className="font-medium">
                  {t(($) => $.model_api.choices.conflict_title)}
                </div>
                <div className="mt-0.5 text-muted-foreground">
                  {t(($) => $.model_api.choices.conflict_description)}
                </div>
              </div>
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={refreshing}
              onClick={() => void onRefreshClick()}
            >
              {refreshing
                ? t(($) => $.model_api.choices.refreshing)
                : t(($) => $.model_api.choices.conflict_refresh)}
            </Button>
          </div>
        ) : null}

        {errorKind === "invalid" ? (
          <div
            role="alert"
            className="flex flex-wrap items-start justify-between gap-3 border-t border-surface-border px-4 py-3 text-caption leading-5 text-foreground"
            data-testid="model-api-choices-invalid"
          >
            <div className="flex min-w-0 items-start gap-2">
              <AlertTriangle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <span className="min-w-0">
                {t(($) => $.model_api.choices.invalid_request)}
              </span>
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={refreshing}
              onClick={() => void onRefreshClick()}
            >
              {refreshing
                ? t(($) => $.model_api.choices.refreshing)
                : t(($) => $.model_api.choices.conflict_refresh)}
            </Button>
          </div>
        ) : null}

        {errorKind === "generic" ? (
          <div
            role="alert"
            className="flex flex-wrap items-start justify-between gap-3 border-t border-surface-border px-4 py-3 text-caption leading-5 text-foreground"
            data-testid="model-api-choices-error"
          >
            <div className="flex min-w-0 items-start gap-2">
              <AlertTriangle
                aria-hidden="true"
                className="mt-0.5 size-4 shrink-0 text-destructive"
              />
              <span className="min-w-0">
                {t(($) => $.model_api.choices.save_failed)}
              </span>
            </div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={mutation.isPending}
              onClick={onRetryClick}
            >
              {t(($) => $.model_api.retry)}
            </Button>
          </div>
        ) : null}

        <div className="flex flex-wrap items-center gap-2 border-t border-surface-border px-4 py-3">
          <Button
            type="button"
            size="sm"
            disabled={!dirty || blockedByInvalid || mutation.isPending}
            onClick={() => submit(draftPayload)}
          >
            {mutation.isPending
              ? t(($) => $.model_api.choices.saving)
              : t(($) => $.model_api.choices.save)}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={!canRestore || mutation.isPending}
            onClick={() => {
              setAnnounceSaved(false);
              setErrorKind(null);
              submit({});
            }}
          >
            {t(($) => $.model_api.choices.restore)}
          </Button>
        </div>
      </div>
    </SettingsCard>
  );
}
