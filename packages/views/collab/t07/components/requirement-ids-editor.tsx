"use client";

import type { CollabScope, FieldErrors } from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
import { EntityPicker, multiValue, pickedIds, pickerScopeFromCollab } from "../../pickers";
import { validationMessage } from "./form";

/**
 * Editor for iteration `requirement_ids`. The contract treats the array as an
 * ordered whole-set replacement (`[]` clears it); the shared picker preserves
 * selection order and existing validation rejects invalid or duplicate ids.
 */
export function RequirementIdsEditor({
  rows,
  onChange,
  errors,
  disabled,
  scope,
}: {
  rows: string[];
  onChange: (rows: string[]) => void;
  errors: FieldErrors;
  disabled?: boolean;
  scope?: CollabScope | null;
}) {
  const { t } = useT("collab_t07");
  const duplicate = errors.requirement_ids === "duplicate_requirement";
  const rowErrors = Object.entries(errors).filter(
    ([key]) => key.startsWith("requirement_ids.") || key === "requirement_ids",
  );

  return (
    <div className="flex flex-col gap-2">
      <span className="text-body font-medium" id="collab-iteration-requirements-label">
        {t(($) => $.iterations.fields.requirement_ids)}
      </span>
      <p className="text-caption text-muted-foreground">{t(($) => $.iterations.requirements_hint)}</p>
      {duplicate ? (
        <p className="text-caption text-destructive" role="alert" data-testid="error-requirement-ids">
          {validationMessage(t, "duplicate_requirement")}
        </p>
      ) : null}
      <EntityPicker
        kind="requirement"
        scope={pickerScopeFromCollab(scope)}
        multiple
        value={multiValue("requirement", rows)}
        onChange={(next) => onChange(pickedIds(next))}
        disabled={disabled}
        aria-labelledby="collab-iteration-requirements-label"
        aria-label={t(($) => $.iterations.fields.requirement_ids)}
        data-testid="requirement-ids-picker"
      />
      {rowErrors
        .filter(([key]) => key !== "requirement_ids")
        .map(([key, error]) => (
          <p
            key={key}
            className="text-caption text-destructive"
            role="alert"
            data-testid={`error-${key}`}
          >
            {validationMessage(t, error)}
          </p>
        ))}
    </div>
  );
}
