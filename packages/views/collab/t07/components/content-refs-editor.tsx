"use client";

import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  RELEASE_CONTENT_KINDS,
  type FieldErrors,
  type ReleaseContentKind,
  type ReleaseContentRow,
} from "@multica/core/collab/t07";
import { useT } from "../../../i18n";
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

/**
 * Editor for the release `content` reference list. Each row is a kind + UUID
 * pair; duplicates and invalid IDs are validated in `@multica/core/collab`.
 */
export function ContentRefsEditor({
  rows,
  onChange,
  errors,
  disabled,
}: {
  rows: ReleaseContentRow[];
  onChange: (rows: ReleaseContentRow[]) => void;
  errors: FieldErrors;
  disabled?: boolean;
}) {
  const { t } = useT("collab_t07");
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
            return (
              <li key={index} className="flex flex-wrap items-start gap-2" data-testid={`content-row-${index}`}>
                <Select
                  items={kindItems}
                  value={row.kind}
                  disabled={disabled}
                  onValueChange={(value) => {
                    const kind = String(value) as ReleaseContentKind;
                    onChange(rows.map((r, i) => (i === index ? { ...r, kind } : r)));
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
                  <Input
                    value={row.id}
                    disabled={disabled}
                    aria-label={t(($) => $.releases.fields.id)}
                    aria-invalid={idError ? true : undefined}
                    data-testid={`content-id-${index}`}
                    placeholder={t(($) => $.releases.fields.id)}
                    onChange={(event) => {
                      const id = event.target.value;
                      onChange(rows.map((r, i) => (i === index ? { ...r, id } : r)));
                    }}
                  />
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
