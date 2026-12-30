"use client";

import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  RELEASE_CONTENT_KINDS,
  type CollabScope,
  type FieldErrors,
  type ReleaseContentKind,
  type ReleaseContentRow,
} from "@multica/core/collab/t07";
import type { PickerKind } from "@multica/core/collab/pickers";
import { useT } from "../../../i18n";
import { EntityPicker, pickedId, pickerScopeFromCollab, singleValue } from "../../pickers";
import { validationMessage } from "./form";

function kindLabel(t: ReturnType<typeof useT<"collab_t07">>["t"], kind: ReleaseContentKind): string {
  switch (kind) {
    case "baseline":
      return t(($) => $.releases.content_kind.baseline);
    case "change":
      return t(($) => $.releases.content_kind.change);
    case "story":
      return t(($) => $.releases.content_kind.story);
    case "fix":
      return t(($) => $.releases.content_kind.fix);
    case "iteration":
      return t(($) => $.releases.content_kind.iteration);
  }
}

function pickerKindFor(kind: string): PickerKind | null {
  switch (kind) {
    case "baseline":
      return "baseline";
    case "change":
      return "change";
    case "story":
      return "story";
    case "iteration":
      return "iteration";
    case "fix":
      return null;
    default:
      return null;
  }
}

/**
 * Editor for the release `content` reference list. Each row is a kind + id
 * pair; duplicates and invalid IDs are validated in `@multica/core/collab`.
 */
export function ContentRefsEditor({
  rows,
  onChange,
  errors,
  disabled,
  scope,
}: {
  rows: ReleaseContentRow[];
  onChange: (rows: ReleaseContentRow[]) => void;
  errors: FieldErrors;
  disabled?: boolean;
  scope?: CollabScope | null;
}) {
  const { t } = useT("collab_t07");
  const pickerScope = pickerScopeFromCollab(scope);
  const kindItems = RELEASE_CONTENT_KINDS.map((kind) => ({
    value: kind,
    label: kindLabel(t, kind),
  }));
  const duplicate = errors.content === "duplicate_content";

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <span className="text-body font-medium">{t(($) => $.releases.fields.content)}</span>
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled}
          onClick={() => onChange([...rows, { kind: "change", id: "" }])}
        >
          {t(($) => $.releases.content_add)}
        </Button>
      </div>
      <p className="text-caption text-muted-foreground">{t(($) => $.releases.content_hint)}</p>
      {duplicate ? (
        <p className="text-caption text-destructive" role="alert" data-testid="error-content">
          {validationMessage(t, "duplicate_content")}
        </p>
      ) : null}
      {rows.length === 0 ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.releases.content_empty)}</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {rows.map((row, index) => {
            const kindError = errors[`content.${index}.kind`];
            const idError = errors[`content.${index}.id`];
            const pickerKind = pickerKindFor(row.kind);
            const selectedElsewhere = rows
              .filter((other, otherIndex) => otherIndex !== index && other.kind === row.kind)
              .map((other) => other.id)
              .filter(Boolean);
            return (
              <li key={index} className="flex flex-wrap items-start gap-2" data-testid={`content-row-${index}`}>
                <Select
                  items={kindItems}
                  value={row.kind}
                  disabled={disabled}
                  onValueChange={(value) => {
                    const kind = String(value) as ReleaseContentKind;
                    onChange(
                      rows.map((r, i) => (i === index ? { kind, id: kind === r.kind ? r.id : "" } : r)),
                    );
                  }}
                >
                  <SelectTrigger
                    className="w-40"
                    aria-label={t(($) => $.releases.fields.kind)}
                    data-testid={`content-kind-${index}`}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {kindItems.map((item) => (
                      <SelectItem key={item.value} value={item.value}>
                        {item.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <div className="flex min-w-56 flex-1 flex-col gap-1">
                  {pickerKind ? (
                    <EntityPicker
                      key={pickerKind}
                      kind={pickerKind}
                      scope={pickerScope}
                      value={singleValue(pickerKind, row.id)}
                      onChange={(next) => {
                        const id = pickedId(next);
                        onChange(rows.map((r, i) => (i === index ? { ...r, id } : r)));
                      }}
                      filters={selectedElsewhere.length > 0 ? { excludeIds: selectedElsewhere } : undefined}
                      disabled={disabled}
                      clearable
                      aria-label={t(($) => $.releases.fields.id)}
                      aria-invalid={idError ? true : undefined}
                      placeholder={t(($) => $.releases.fields.id)}
                      data-testid={`content-id-${index}`}
                    />
                  ) : (
                    <div className="flex min-h-9 flex-col justify-center gap-1 rounded-input border border-dashed border-border px-3 py-2">
                      <p className="text-caption text-muted-foreground">
                        {t(($) => $.releases.content_fix_unavailable)}
                      </p>
                      {row.id ? (
                        <p
                          className="break-all font-mono text-caption text-muted-foreground"
                          data-testid={`content-id-${index}`}
                        >
                          {row.id}
                        </p>
                      ) : null}
                    </div>
                  )}
                  {idError ? (
                    <p className="text-caption text-destructive" role="alert" data-testid={`error-content-${index}-id`}>
                      {validationMessage(t, idError)}
                    </p>
                  ) : null}
                  {kindError ? (
                    <p className="text-caption text-destructive" role="alert">
                      {validationMessage(t, kindError)}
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
                  {t(($) => $.releases.content_remove)}
                </Button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
