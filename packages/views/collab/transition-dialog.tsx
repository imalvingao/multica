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
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { AlertCircle, Plus, Trash2 } from "@multica/ui/icons";
import { useTransitionRequirement } from "@multica/core/collab/mutations";
import type {
  CollabRequirement,
  RequirementEnvelope,
  RequirementTemplate,
} from "@multica/core/collab/schema";
import {
  allowedTransitionTargets,
  findTransitionEdge,
} from "@multica/core/collab/schema";
import {
  HANDOVER_STATES,
  type Receiver,
  type TransitionInput,
} from "@multica/core/collab/types";
import {
  hasAction,
  validateTransition,
  type ValidationIssueMap,
} from "@multica/core/collab/validation";
import { isCollabConflict } from "@multica/core/collab/errors";
import { useT } from "../i18n";
import {
  CollabErrorNotice,
  FieldError,
  InlineSpinner,
  NativeSelect,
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
  onReload?: () => void;
}

function isSelectField(type: string): boolean {
  return (
    type === "select" ||
    type === "enum" ||
    type === "radio" ||
    type === "single_select"
  );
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
  const { t } = useT("collab");
  const label = useCollabLabel();
  const validationText = useCollabValidationText();
  const transition = useTransitionRequirement();

  const [target, setTarget] = React.useState("");
  const [comment, setComment] = React.useState("");
  const [receivers, setReceivers] = React.useState<Receiver[]>([
    { kind: "user", id: "" },
  ]);
  const [values, setValues] = React.useState<Record<string, string>>({});
  const [issues, setIssues] = React.useState<ValidationIssueMap>({});
  const [submitError, setSubmitError] = React.useState<unknown>(null);
  const [conflict, setConflict] = React.useState(false);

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
  }, [open, requirementId]);

  if (!requirement) return null;

  const targets = allowedTransitionTargets(template, requirement.state);
  const edge = target ? findTransitionEdge(template, requirement.state, target) : null;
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
  const disabled = pending || locked || !permitted || !template;

  function updateReceiver(index: number, patch: Partial<Receiver>) {
    setReceivers((current) =>
      current.map((receiver, i) => (i === index ? { ...receiver, ...patch } : receiver)),
    );
  }

  function addReceiver() {
    setReceivers((current) => [...current, { kind: "user", id: "" }]);
  }

  function removeReceiver(index: number) {
    setReceivers((current) => current.filter((_, i) => i !== index));
  }

  function buildValues(): Record<string, unknown> {
    const out: Record<string, unknown> = {};
    for (const key of fieldKeys) {
      const raw = values[key];
      if (raw === undefined || raw.trim() === "") continue;
      const field = template?.fields.find((item) => item.key === key);
      out[key] =
        field?.type === "number" && Number.isFinite(Number(raw)) ? Number(raw) : raw.trim();
    }
    return out;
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
      if (isCollabConflict(err)) setConflict(true);
      setSubmitError(err);
    }
  }

  return (
    <Dialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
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
                        disabled={disabled}
                        onChange={(event) =>
                          updateReceiver(index, {
                            kind: event.target.value as Receiver["kind"],
                          })
                        }
                      >
                        <option value="user">{t(($) => $.transition.receiverUser)}</option>
                        <option value="agent">{t(($) => $.transition.receiverAgent)}</option>
                      </NativeSelect>
                      <Input
                        aria-label={t(($) => $.transition.receiverId)}
                        value={receiver.id}
                        disabled={disabled}
                        aria-invalid={issues.receivers ? true : undefined}
                        onChange={(event) =>
                          updateReceiver(index, { id: event.target.value })
                        }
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
                  <div key={key} className="flex flex-col gap-1.5">
                    <Label htmlFor={inputId}>
                      {field?.label ?? key}
                      <span aria-hidden="true" className="text-destructive">
                        *
                      </span>
                    </Label>
                    {field && isSelectField(field.type) && field.options.length > 0 ? (
                      <NativeSelect
                        id={inputId}
                        value={values[key] ?? ""}
                        disabled={disabled}
                        aria-invalid={error ? true : undefined}
                        onChange={(event) =>
                          setValues((current) => ({
                            ...current,
                            [key]: event.target.value,
                          }))
                        }
                      >
                        <option value="">{t(($) => $.common.selectPlaceholder)}</option>
                        {field.options.map((option) => (
                          <option key={option.value} value={option.value}>
                            {option.label || option.value}
                          </option>
                        ))}
                      </NativeSelect>
                    ) : (
                      <Input
                        id={inputId}
                        value={values[key] ?? ""}
                        disabled={disabled}
                        inputMode={field?.type === "number" ? "decimal" : undefined}
                        aria-invalid={error ? true : undefined}
                        onChange={(event) =>
                          setValues((current) => ({
                            ...current,
                            [key]: event.target.value,
                          }))
                        }
                      />
                    )}
                    <FieldError message={error ? validationText(error) : null} />
                  </div>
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

          {submitError ? (
            conflict ? (
              <CollabErrorNotice
                error={submitError}
                action={
                  onReload ? (
                    <button
                      type="button"
                      className="ml-2 underline underline-offset-4"
                      onClick={() => onReload()}
                    >
                      {t(($) => $.transition.reload)}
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
              disabled={pending}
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
