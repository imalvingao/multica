"use client";

import * as React from "react";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Switch } from "@multica/ui/components/ui/switch";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import type { PickerScope } from "@multica/core/collab/pickers";
import { EntityPicker } from "./EntityPicker";
import { OpenCombobox, type OpenComboboxOption } from "./OpenCombobox";

export type NormalizedFieldType =
  | "text"
  | "textarea"
  | "number"
  | "date"
  | "boolean"
  | "user"
  | "select"
  | "multiselect"
  | "unknown";

export interface TypedFieldDefinition {
  key: string;
  label?: string;
  type: string;
  required?: boolean;
  options?: Array<string | OpenComboboxOption>;
  placeholder?: string;
}

export interface TypedFieldProps {
  id?: string;
  field: TypedFieldDefinition;
  value: unknown;
  onChange: (value: unknown) => void;
  disabled?: boolean;
  scope?: PickerScope | null;
  workspaceId?: string | null;
  error?: string | null;
  hideLabel?: boolean;
  className?: string;
  idPrefix?: string;
  "aria-describedby"?: string;
}

/** Collapse legacy field type aliases onto the 8 supported value kinds. */
export function normalizeFieldType(type: string | null | undefined): NormalizedFieldType {
  switch ((type ?? "").trim().toLowerCase()) {
    case "text":
    case "string":
    case "short_text":
    case "input":
      return "text";
    case "textarea":
    case "long_text":
    case "text_long":
    case "multiline":
      return "textarea";
    case "number":
    case "numeric":
    case "integer":
    case "float":
      return "number";
    case "date":
    case "date_only":
      return "date";
    case "boolean":
    case "bool":
    case "checkbox":
    case "switch":
      return "boolean";
    case "user":
    case "member":
    case "person":
      return "user";
    case "select":
    case "enum":
    case "radio":
    case "single_select":
      return "select";
    case "multiselect":
    case "multi_select":
    case "multi":
    case "checkbox_group":
    case "tags":
      return "multiselect";
    default:
      return "unknown";
  }
}

export function fieldOptionItems(
  field: Pick<TypedFieldDefinition, "options">,
): OpenComboboxOption[] {
  const out: OpenComboboxOption[] = [];
  const seen = new Set<string>();
  for (const raw of field.options ?? []) {
    const item = typeof raw === "string" ? { value: raw } : raw;
    if (!item || !item.value || seen.has(item.value)) continue;
    seen.add(item.value);
    out.push(item);
  }
  return out;
}

/**
 * Convert a form value to the wire JSON type for its field. Empty optional
 * values are omitted (`include: false`); explicit `false` and `0` are kept.
 */
export function coerceTypedFieldValue(
  type: string,
  raw: unknown,
): { value: unknown; include: boolean } {
  const normalized = normalizeFieldType(type);
  switch (normalized) {
    case "number": {
      if (raw === undefined || raw === null || raw === "") return { value: undefined, include: false };
      if (typeof raw === "number") {
        return Number.isFinite(raw) ? { value: raw, include: true } : { value: undefined, include: false };
      }
      const trimmed = String(raw).trim();
      if (!trimmed) return { value: undefined, include: false };
      const parsed = Number(trimmed);
      return Number.isFinite(parsed) ? { value: parsed, include: true } : { value: trimmed, include: true };
    }
    case "boolean": {
      if (typeof raw === "boolean") return { value: raw, include: true };
      if (raw === "true") return { value: true, include: true };
      if (raw === "false") return { value: false, include: true };
      if (raw === undefined || raw === null) return { value: undefined, include: false };
      return { value: Boolean(raw), include: true };
    }
    case "multiselect": {
      const list = Array.isArray(raw) ? raw : typeof raw === "string" && raw ? [raw] : [];
      const seen = new Set<string>();
      const out: string[] = [];
      for (const item of list) {
        const text = typeof item === "string" ? item.trim() : "";
        if (!text || seen.has(text)) continue;
        seen.add(text);
        out.push(text);
      }
      return out.length > 0 ? { value: out, include: true } : { value: undefined, include: false };
    }
    case "select":
    case "user":
    case "date":
    case "textarea":
    case "text":
    case "unknown": {
      if (raw === undefined || raw === null) return { value: undefined, include: false };
      if (Array.isArray(raw)) {
        const text = raw.map((item) => String(item ?? "")).join(", ").trim();
        return text ? { value: text, include: true } : { value: undefined, include: false };
      }
      const text = String(raw).trim();
      return text ? { value: text, include: true } : { value: undefined, include: false };
    }
    default:
      return { value: raw, include: raw !== undefined && raw !== null && raw !== "" };
  }
}

/**
 * Renders one collab field with the control that matches its declared type.
 * Legacy type names stay readable; unknown future types fall back to a text
 * input and keep the saved value as-is.
 */
export function TypedField({
  id,
  field,
  value,
  onChange,
  disabled = false,
  scope,
  workspaceId,
  error,
  hideLabel = false,
  className,
  idPrefix,
  "aria-describedby": ariaDescribedBy,
}: TypedFieldProps) {
  const inputId = id ?? `${idPrefix ?? `typed-field-${field.key}`}`;
  const errorId = `${inputId}-error`;
  const type = normalizeFieldType(field.type);
  const options = React.useMemo(() => fieldOptionItems(field), [field]);
  const labelText = field.label || field.key;
  const describedBy = [ariaDescribedBy, error ? errorId : null].filter(Boolean).join(" ") || undefined;

  const textValue = (() => {
    if (value === undefined || value === null) return "";
    if (Array.isArray(value)) return value.map((item) => String(item ?? "")).join(", ");
    return String(value);
  })();

  let control: React.ReactNode;
  switch (type) {
    case "textarea":
      control = (
        <Textarea
          id={inputId}
          value={textValue}
          disabled={disabled}
          placeholder={field.placeholder}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          onChange={(event) => onChange(event.target.value)}
        />
      );
      break;
    case "number":
      control = (
        <Input
          id={inputId}
          inputMode="decimal"
          value={textValue}
          disabled={disabled}
          placeholder={field.placeholder}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          onChange={(event) => {
            const next = event.target.value;
            if (next === "") {
              onChange("");
              return;
            }
            const parsed = Number(next);
            onChange(Number.isFinite(parsed) ? parsed : next);
          }}
        />
      );
      break;
    case "date":
      control = (
        <Input
          id={inputId}
          type="date"
          value={textValue}
          disabled={disabled}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          onChange={(event) => onChange(event.target.value)}
        />
      );
      break;
    case "boolean":
      control = (
        <Switch
          id={inputId}
          checked={value === true}
          disabled={disabled}
          aria-label={labelText}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          onCheckedChange={(checked) => onChange(checked)}
        />
      );
      break;
    case "user":
      control = (
        <EntityPicker
          id={inputId}
          idPrefix={`${inputId}-user`}
          kind="user"
          scope={scope}
          workspaceId={workspaceId}
          value={textValue ? { kind: "user", id: textValue } : null}
          disabled={disabled}
          clearable
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          aria-label={labelText}
          onChange={(next) => {
            const nextValue = Array.isArray(next) ? next[0]?.id : next?.id;
            onChange(nextValue ?? "");
          }}
        />
      );
      break;
    case "select":
      control = (
        <OpenCombobox
          id={inputId}
          idPrefix={`${inputId}-select`}
          value={textValue}
          options={options}
          disabled={disabled}
          placeholder={field.placeholder}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          aria-label={labelText}
          onChange={(next) => onChange(typeof next === "string" ? next : "")}
        />
      );
      break;
    case "multiselect":
      control = (
        <OpenCombobox
          id={inputId}
          idPrefix={`${inputId}-multiselect`}
          multiple
          value={Array.isArray(value) ? value.map((item) => String(item)) : textValue ? [textValue] : []}
          options={options}
          disabled={disabled}
          placeholder={field.placeholder}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          aria-label={labelText}
          onChange={(next) => onChange(Array.isArray(next) ? next : next ? [next] : [])}
        />
      );
      break;
    case "text":
    case "unknown":
    default:
      control = (
        <Input
          id={inputId}
          value={textValue}
          disabled={disabled}
          placeholder={field.placeholder}
          aria-invalid={error ? true : undefined}
          aria-describedby={describedBy}
          onChange={(event) => onChange(event.target.value)}
        />
      );
      break;
  }

  return (
    <div
      className={cn(
        "flex flex-col gap-1.5",
        type === "textarea" && "md:col-span-2",
        className,
      )}
    >
      {!hideLabel ? (
        <Label htmlFor={inputId}>
          {labelText}
          {field.required ? (
            <span aria-hidden="true" className="text-destructive">
              *
            </span>
          ) : null}
        </Label>
      ) : null}
      {control}
      {error ? (
        <p id={errorId} className="text-caption text-destructive" role="alert">
          {error}
        </p>
      ) : null}
    </div>
  );
}
