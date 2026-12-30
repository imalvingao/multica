"use client";

import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import type { FieldErrors } from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
import { validationMessage } from "./form";

/**
 * Editor for iteration `requirement_ids`. The contract treats the array as an
 * ordered whole-set replacement (`[]` clears it), so the editor works on rows
 * that are validated as UUIDs with duplicates rejected.
 */
export function RequirementIdsEditor({
  rows,
  onChange,
  errors,
  disabled,
}: {
  rows: string[];
  onChange: (rows: string[]) => void;
  errors: FieldErrors;
  disabled?: boolean;
}) {
  const { t } = useT("collab_t07");
  const duplicate = errors.requirement_ids === "duplicate_requirement";

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <span className="text-body font-medium">{t(($) => $.iterations.fields.requirement_ids)}</span>
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled}
          data-testid="add-requirement"
          onClick={() => onChange([...rows, ""])}
        >
          {t(($) => $.iterations.requirements_add)}
        </Button>
      </div>
      <p className="text-caption text-muted-foreground">{t(($) => $.iterations.requirements_hint)}</p>
      {duplicate ? (
        <p className="text-caption text-destructive" role="alert" data-testid="error-requirement-ids">
          {validationMessage(t, "duplicate_requirement")}
        </p>
      ) : null}
      {rows.length === 0 ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.iterations.requirements_empty)}</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {rows.map((row, index) => {
            const rowError = errors[`requirement_ids.${index}`];
            return (
              <li
                key={index}
                className="flex items-start gap-2"
                data-testid={`requirement-row-${index}`}
              >
                <div className="flex min-w-56 flex-1 flex-col gap-1">
                  <Input
                    value={row}
                    disabled={disabled}
                    aria-label={t(($) => $.iterations.fields.requirement_ids)}
                    aria-invalid={rowError ? true : undefined}
                    data-testid={`requirement-id-${index}`}
                    placeholder={t(($) => $.iterations.fields.id)}
                    onChange={(event) => {
                      const id = event.target.value;
                      onChange(rows.map((r, i) => (i === index ? id : r)));
                    }}
                  />
                  {rowError ? (
                    <p
                      className="text-caption text-destructive"
                      role="alert"
                      data-testid={`error-requirement-${index}`}
                    >
                      {validationMessage(t, rowError)}
                    </p>
                  ) : null}
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={disabled}
                  onClick={() => onChange(rows.filter((_, i) => i !== index))}
                >
                  {t(($) => $.iterations.requirements_remove)}
                </Button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
