"use client";

import * as React from "react";
import { Label } from "@multica/ui/components/ui/label";
import type { FieldErrors, ValidationCode } from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
import type { CollabT } from "./common";

export function validationMessage(t: CollabT, code: ValidationCode): string {
  switch (code) {
    case "required":
      return t(($) => $.form_errors.required);
    case "too_long":
      return t(($) => $.form_errors.too_long);
    case "invalid_time":
      return t(($) => $.form_errors.invalid_time);
    case "not_after_start":
      return t(($) => $.form_errors.not_after_start);
    case "invalid_kind":
      return t(($) => $.form_errors.invalid_kind);
    case "invalid_uuid":
      return t(($) => $.form_errors.invalid_uuid);
    case "parent_required":
      return t(($) => $.form_errors.parent_required);
    case "parent_cannot_clear":
      return t(($) => $.form_errors.parent_cannot_clear);
    case "duplicate_content":
      return t(($) => $.form_errors.duplicate_content);
    case "duplicate_requirement":
      return t(($) => $.form_errors.duplicate_requirement);
    case "no_changes":
      return t(($) => $.form_errors.no_changes);
  }
}

export function FormField({
  id,
  label,
  error,
  hint,
  children,
}: {
  id: string;
  label: string;
  error?: ValidationCode;
  hint?: string;
  children: React.ReactNode;
}) {
  const { t } = useT("collab_t07");
  return (
    <div className="flex flex-col gap-1.5">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {hint ? <p className="text-caption text-muted-foreground">{hint}</p> : null}
      {error ? (
        <p className="text-caption text-destructive" role="alert" data-testid={`error-${id}`}>
          {validationMessage(t, error)}
        </p>
      ) : null}
    </div>
  );
}

export function FormErrorsSummary({ errors }: { errors: FieldErrors }) {
  const { t } = useT("collab_t07");
  const keys = Object.keys(errors);
  if (keys.length === 0) return null;
  const codes = new Set<ValidationCode>();
  for (const key of keys) {
    if (key.startsWith("content.")) continue;
    const code = errors[key];
    if (code) codes.add(code);
  }
  if (codes.size === 0) return null;
  return (
    <div className="flex flex-col gap-1 rounded-lg border border-destructive/40 p-2" role="alert">
      {[...codes].map((code) => (
        <p key={code} className="text-caption text-destructive">
          {validationMessage(t, code)}
        </p>
      ))}
    </div>
  );
}
