"use client";

import * as React from "react";
import { Alert, AlertDescription, AlertTitle } from "@multica/ui/components/ui/alert";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { AlertCircle, Plus, Trash2 } from "@multica/ui/icons";
import { useTransitionRequirement } from "@multica/core/collab/t10/mutations";
import type {
  CollabRequirement,
  RequirementEnvelope,
  RequirementTemplate,
} from "@multica/core/collab/t10/schema";
import {
  allowedTransitionTargets,
  findTransitionEdge,
} from "@multica/core/collab/t10/schema";
import {
  HANDOVER_STATES,
  type Receiver,
  type TransitionInput,
} from "@multica/core/collab/t10/types";
import {
  allowedReceiverKinds,
  hasAction,
  validateTransition,
  type ValidationIssueMap,
} from "@multica/core/collab/t10/validation";
import {
  collabFieldError,
  isCollabConflict,
} from "@multica/core/collab/t10/errors";
import { useT } from "../../i18n";
import { EntityPicker, TypedField, coerceTypedFieldValue } from "../pickers";
import {
  CollabErrorNotice,
  FieldError,
  InlineSpinner,
  NativeSelect,
  useCollabErrorText,
  useCollabLabel,
  useCollabValidationText,
} from "./shared";

export interface CollabTransitionDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  requirement: CollabRequirement | null;
  template: RequirementTemplate | null | undefined;
  templateLoading?: boolean;
  tenantId?: string | null;
  onTransitioned?: (envelope: RequirementEnvelope) => void;
  /** Re-fetch the latest requirement detail. Rejecting blocks stale submission. */
  onReload?: () => Promise<void>;
}

export function CollabTransitionDialog({
  open,
  onOpenChange,
  requirement,
  template,
  templateLoading,
  tenantId,
  onTransitioned,
  onReload,
}: CollabTransitionDialogProps) {
  const { t } = useT("collab_t10");
  const label = useCollabLabel();
  const errorText = useCollabErrorText();
  const validationText = useCollabValidationText();
  const transition = useTransitionRequirement();

  const [target, setTarget] = React.useState("");
  const [comment, setComment] = React.useState("");
  const [receivers, setReceivers] = React.useState<Receiver[]>([
    { kind: "user", id: "" },
  ]);
  const [values, setValues] = React.useState<Record<string, unknown>>({});
  const [issues, setIssues] = React.useState<ValidationIssueMap>({});
  const [submitError, setSubmitError] = React.useState<unknown>(null);
  const [conflict, setConflict] = React.useState(false);
  const [reloading, setReloading] = React.useState(false);
  const [reloadFailed, setReloadFailed] = React.useState(false);
  const [reloadError, setReloadError] = React.useState<unknown>(null);

  const requirementId = requirement?.id ?? "";

  React.useEffect(() => {
    if (!open) return;
    setTarget("");
    setComment("");
    setReceivers([{ kind: "user", id: "" }]);
    setValues({});
    setIssues({});
    setSubmitError(null);
    setConflict(false);
    setReloading(false);
    setReloadFailed(false);
    setReloadError(null);
  }, [open, requirementId]);

  const targets = requirement
    ? allowedTransitionTargets(template, requirement.state)
    : [];
  const targetAllowed = target === "" || targets.includes(target);
  const edge =
    requirement && target && targetAllowed
      ? findTransitionEdge(template, requirement.state, target)
      : null;

  // A reload can change the requirement state so the chosen target is no
  // longer part of the matrix. Clear it and surface the validation reason.
  // While a revision conflict is on screen, keep it (and its Reload action)
  // until an explicit user action clears it, even if a background detail
  // refresh already brought the newer requirement into the dialog.
  React.useEffect(() => {
    if (!open || !target || targetAllowed || conflict) return;
    setTarget("");
    setIssues((current) => ({ ...current, to: "not_allowed" }));
    setSubmitError(null);
  }, [open, target, targetAllowed, conflict]);

  const baseAllowedKinds = allowedReceiverKinds(edge);
  const receiverRestriction = React.useMemo(() => {
    const scope = edge?.receiver_scope;
    if (!scope) return null;
    const allowedRoles = scope.roles ?? [];
    const explicit = scope.user_ids ?? [];
    if (allowedRoles.length === 0 && explicit.length === 0) return null;
    let ids: Set<string> | null = null;
    if (allowedRoles.length > 0) {
      const roleSet = new Set(allowedRoles);
      ids = new Set<string>();
      for (const assignment of requirement?.roles ?? []) {
        if (!roleSet.has(assignment.role)) continue;
        if (assignment.user) ids.add(assignment.user);
        for (const user of assignment.users ?? []) ids.add(user);
      }
    }
    if (explicit.length > 0) {
      const explicitSet = new Set(explicit);
      ids = ids
        ? new Set([...ids].filter((id) => explicitSet.has(id)))
        : explicitSet;
    }
    return ids;
  }, [edge, requirement?.roles]);
  // Any role/user restriction narrows receivers to users; agents are excluded.
  const allowedKinds = receiverRestriction
    ? baseAllowedKinds.filter((kind) => kind === "user")
    : baseAllowedKinds;
  const allowedKindsKey = allowedKinds.join(",");
  const defaultReceiverKind: Receiver["kind"] = allowedKinds[0] ?? "user";

  const pickerScope = React.useMemo(
    () => ({
      kind: requirement?.scope.kind ?? "workspace",
      tenantId: requirement?.scope.tenant_id ?? "",
      workspaceId: requirement?.scope.workspace_id ?? "",
      projectId: requirement?.scope.project_id ?? "",
    }),
    [requirement?.scope],
  );

  // Keep existing receiver rows inside the current edge's allowed kinds.
  React.useEffect(() => {
    if (!open || !target) return;
    const kinds = allowedKindsKey.split(",").filter(Boolean);
    if (kinds.length === 0) return;
    setReceivers((current) => {
      let changed = false;
      const next = current.map((receiver) => {
        if (kinds.includes(receiver.kind)) return receiver;
        changed = true;
        return { ...receiver, kind: kinds[0] as Receiver["kind"] };
      });
      return changed ? next : current;
    });
  }, [open, target, requirementId, requirement?.rev, requirement?.state, allowedKindsKey]);

  if (!requirement) return null;

  const receiverRequired = target
    ? edge?.requires_receivers === true ||
      (edge?.requires_receivers === undefined && HANDOVER_STATES.includes(target))
    : false;

  const fieldKeys: string[] = [];
  const seenKeys = new Set<string>();
  for (const key of edge?.required_fields ?? []) {
    if (!seenKeys.has(key)) {
      seenKeys.add(key);
      fieldKeys.push(key);
    }
  }
  for (const field of template?.fields ?? []) {
    if (field.required_on_transition && !seenKeys.has(field.key)) {
      seenKeys.add(field.key);
      fieldKeys.push(field.key);
    }
  }

  const locked = requirement.handover_locked || requirement.in_flight;
  const permitted = hasAction(requirement, "transition");
  const pending = transition.isPending;
  const staleBlocked = reloadFailed;
  const disabled =
    pending || reloading || staleBlocked || locked || !permitted || !template;

  function dedupeReceiverRows(list: Receiver[]): Receiver[] {
    const seen = new Set<string>();
    const out: Receiver[] = [];
    for (const receiver of list) {
      const id = (receiver.id ?? "").trim();
      const key = id ? `${receiver.kind}:${id}` : "";
      if (key) {
        if (seen.has(key)) continue;
        seen.add(key);
      }
      out.push(id === receiver.id ? receiver : { ...receiver, id });
    }
    return out.length > 0 ? out : [{ kind: defaultReceiverKind, id: "" }];
  }

  function updateReceiver(index: number, patch: Partial<Receiver>) {
    setReceivers((current) => {
      const next = current.map((receiver, i) =>
        i === index ? { ...receiver, ...patch } : receiver,
      );
      return patch.id !== undefined ? dedupeReceiverRows(next) : next;
    });
  }

  function addReceiver() {
    setReceivers((current) => [...current, { kind: defaultReceiverKind, id: "" }]);
  }

  function removeReceiver(index: number) {
    setReceivers((current) => current.filter((_, i) => i !== index));
  }

  function applyServerFieldError(error: unknown): boolean {
    const fieldError = collabFieldError(error);
    if (!fieldError) return false;
    if (fieldError.field === "receivers") {
      if (!receiverRequired) return false;
      setIssues((current) => ({ ...current, receivers: "receiver_out_of_scope" }));
      return true;
    }
    if (fieldError.field === "comment") {
      setIssues((current) => ({ ...current, comment: "required" }));
      return true;
    }
    if (fieldKeys.includes(fieldError.field)) {
      setIssues((current) => ({
        ...current,
        [`fields.${fieldError.field}`]: "invalid",
      }));
      return true;
    }
    return false;
  }

  function buildValues(): Record<string, unknown> {
    const out: Record<string, unknown> = {};
    for (const key of fieldKeys) {
      const field = template?.fields.find((item) => item.key === key);
      const coerced = coerceTypedFieldValue(field?.type ?? "text", values[key]);
      if (coerced.include) out[key] = coerced.value;
    }
    return out;
  }

  async function handleReload() {
    if (reloading || !onReload) return;
    setReloading(true);
    setReloadError(null);
    try {
      await onReload();
      setConflict(false);
      setSubmitError(null);
      setReloadFailed(false);
      setIssues({});
    } catch (err) {
      setReloadFailed(true);
      setReloadError(err);
    } finally {
      setReloading(false);
    }
  }

  async function handleSubmit(event: React.FormEvent) {
    event.preventDefault();
    if (!requirement || disabled) return;
    const input: TransitionInput = {
      to: target,
      comment,
      receivers: receiverRequired ? receivers : undefined,
      values: buildValues(),
    };
    const nextIssues = validateTransition(input, { requirement, template });
    setIssues(nextIssues);
    setConflict(false);
    setSubmitError(null);
    if (Object.keys(nextIssues).length > 0) return;
    try {
      const result = await transition.mutateAsync({
        id: requirement.id,
        rev: requirement.rev,
        input,
        tenantId: tenantId ?? requirement.scope.tenant_id ?? null,
      });
      onOpenChange(false);
      onTransitioned?.(result);
    } catch (err) {
      if (isCollabConflict(err)) {
        setConflict(true);
        setReloadFailed(false);
        setReloadError(null);
        setSubmitError(err);
      } else if (!applyServerFieldError(err)) {
        setSubmitError(err);
      }
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => !pending && !reloading && onOpenChange(next)}
    >
      <DialogContent className="max-w-lg">
        <DialogHeader>
          <DialogTitle>{t(($) => $.transition.title)}</DialogTitle>
          <DialogDescription>
            {requirement.title} · {label(`state.${requirement.state}`)}
          </DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-4" onSubmit={handleSubmit} noValidate>
          {locked || !permitted ? (
            <Alert>
              <AlertCircle />
              <AlertTitle>{t(($) => $.transition.unavailableTitle)}</AlertTitle>
              <AlertDescription>
                {validationText(locked ? "locked" : "no_permission")}
              </AlertDescription>
            </Alert>
          ) : null}
          {!template && !locked && permitted ? (
            <Alert>
              <AlertCircle />
              <AlertTitle>{t(($) => $.transition.unavailableTitle)}</AlertTitle>
              <AlertDescription>
                {templateLoading
                  ? t(($) => $.common.loading)
                  : validationText("template_missing")}
              </AlertDescription>
            </Alert>
          ) : null}

          <div className="flex flex-col gap-1.5">
            <Label htmlFor="collab-transition-target">
              {t(($) => $.transition.target)}
            </Label>
            <NativeSelect
              id="collab-transition-target"
              value={target}
              disabled={disabled}
              aria-invalid={issues.to ? true : undefined}
              onChange={(event) => {
                setTarget(event.target.value);
                setIssues({});
                setSubmitError(null);
                setConflict(false);
              }}
            >
              <option value="">{t(($) => $.transition.targetPlaceholder)}</option>
              {targets.map((state) => (
                <option key={state} value={state}>
                  {label(`state.${state}`)}
                </option>
              ))}
            </NativeSelect>
            <FieldError message={issues.to ? validationText(issues.to) : null} />
            {template && targets.length === 0 ? (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.transition.noTargets)}
              </p>
            ) : null}
          </div>

          {target ? (
            <>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="collab-transition-comment">
                  {t(($) => $.transition.comment)}
                  {edge?.requires_comment ? (
                    <span aria-hidden="true" className="text-destructive">
                      *
                    </span>
                  ) : null}
                </Label>
                <Textarea
                  id="collab-transition-comment"
                  value={comment}
                  disabled={disabled}
                  aria-invalid={issues.comment ? true : undefined}
                  onChange={(event) => setComment(event.target.value)}
                />
                <FieldError
                  message={issues.comment ? validationText(issues.comment) : null}
                />
              </div>

              {receiverRequired ? (
                <div className="flex flex-col gap-2">
                  <div className="flex items-center justify-between">
                    <Label>
                      {t(($) => $.transition.receivers)}
                      <span aria-hidden="true" className="text-destructive">
                        *
                      </span>
                    </Label>
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={disabled}
                      onClick={addReceiver}
                    >
                      <Plus />
                      {t(($) => $.transition.addReceiver)}
                    </Button>
                  </div>
                  {receivers.map((receiver, index) => (
                    <div key={index} className="flex items-start gap-2">
                      <NativeSelect
                        aria-label={t(($) => $.transition.receiverKind)}
                        className="w-28"
                        value={receiver.kind}
                        disabled={disabled || allowedKinds.length <= 1}
                        aria-invalid={issues.receivers ? true : undefined}
                        onChange={(event) =>
                          updateReceiver(index, {
                            kind: event.target.value as Receiver["kind"],
                          })
                        }
                      >
                        {allowedKinds.map((kind) => (
                          <option key={kind} value={kind}>
                            {kind === "user"
                              ? t(($) => $.transition.receiverUser)
                              : t(($) => $.transition.receiverAgent)}
                          </option>
                        ))}
                      </NativeSelect>
                      <EntityPicker
                        id={`collab-transition-receiver-${index}`}
                        idPrefix={`collab-transition-receiver-${index}-picker`}
                        kind={receiver.kind === "agent" ? "agent" : "user"}
                        scope={pickerScope}
                        workspaceId={requirement.scope.workspace_id ?? null}
                        filters={
                          receiver.kind === "agent"
                            ? undefined
                            : receiverRestriction
                              ? { ids: [...receiverRestriction] }
                              : undefined
                        }
                        value={
                          receiver.id
                            ? { kind: receiver.kind, id: receiver.id }
                            : null
                        }
                        disabled={disabled}
                        clearable
                        aria-label={t(($) => $.transition.receiverId)}
                        aria-invalid={issues.receivers ? true : undefined}
                        onChange={(next) => {
                          const id = Array.isArray(next) ? next[0]?.id : next?.id;
                          updateReceiver(index, { id: id ?? "" });
                        }}
                      />
                      {receivers.length > 1 ? (
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          aria-label={t(($) => $.transition.removeReceiver)}
                          disabled={disabled}
                          onClick={() => removeReceiver(index)}
                        >
                          <Trash2 />
                        </Button>
                      ) : null}
                    </div>
                  ))}
                  <FieldError
                    message={issues.receivers ? validationText(issues.receivers) : null}
                  />
                </div>
              ) : null}

              {fieldKeys.map((key) => {
                const field = template?.fields.find((item) => item.key === key);
                const inputId = `collab-transition-field-${key}`;
                const error = issues[`fields.${key}`];
                return (
                  <TypedField
                    key={key}
                    id={inputId}
                    idPrefix={inputId}
                    field={{
                      key,
                      label: field?.label ?? key,
                      type: field?.type ?? "text",
                      required: true,
                      options: field?.options ?? [],
                    }}
                    value={values[key] ?? ""}
                    disabled={disabled}
                    scope={pickerScope}
                    workspaceId={requirement.scope.workspace_id ?? null}
                    error={error ? validationText(error) : null}
                    onChange={(value) =>
                      setValues((current) => ({
                        ...current,
                        [key]: value,
                      }))
                    }
                  />
                );
              })}
            </>
          ) : null}

          {issues.general ? (
            <Alert>
              <AlertCircle />
              <AlertDescription>{validationText(issues.general)}</AlertDescription>
            </Alert>
          ) : null}

          {staleBlocked ? (
            <Alert variant="destructive">
              <AlertCircle />
              <AlertTitle>{t(($) => $.transition.reloadFailedTitle)}</AlertTitle>
              <AlertDescription>
                <span>{t(($) => $.transition.reloadFailedDesc)}</span>
                {reloadError ? <span> {errorText(reloadError)}</span> : null}
              </AlertDescription>
            </Alert>
          ) : null}

          {submitError ? (
            conflict ? (
              <CollabErrorNotice
                error={submitError}
                action={
                  onReload ? (
                    <button
                      type="button"
                      className="ml-2 underline underline-offset-4 disabled:cursor-not-allowed disabled:opacity-50"
                      disabled={reloading}
                      onClick={() => void handleReload()}
                    >
                      {reloading
                        ? t(($) => $.transition.reloading)
                        : t(($) => $.transition.reload)}
                    </button>
                  ) : null
                }
              />
            ) : (
              <CollabErrorNotice error={submitError} />
            )
          ) : null}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={pending || reloading}
              onClick={() => onOpenChange(false)}
            >
              {t(($) => $.common.cancel)}
            </Button>
            <Button type="submit" disabled={disabled || !target}>
              {pending ? <InlineSpinner /> : null}
              {pending ? t(($) => $.transition.submitting) : t(($) => $.transition.submit)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
