"use client";

import * as React from "react";
import { Check, ChevronDown, X as XIcon } from "@multica/ui/icons";
import { Input } from "@multica/ui/components/ui/input";
import { cn } from "@multica/ui/lib/utils";
import { isImeComposing } from "@multica/core/utils";
import { useT } from "../../i18n";

export interface OpenComboboxOption {
  value: string;
  label?: string;
  hint?: string;
  disabled?: boolean;
}

export interface OpenComboboxProps {
  id?: string;
  value: string | string[] | null | undefined;
  onChange: (next: string | string[]) => void;
  options?: Array<string | OpenComboboxOption>;
  multiple?: boolean;
  /** Permit values outside the suggestion list (default true). */
  allowCustom?: boolean;
  placeholder?: string;
  disabled?: boolean;
  required?: boolean;
  clearable?: boolean;
  className?: string;
  "aria-label"?: string;
  "aria-invalid"?: boolean;
  "aria-describedby"?: string;
  "aria-labelledby"?: string;
  idPrefix?: string;
}

function normalizeOptions(options?: Array<string | OpenComboboxOption>): OpenComboboxOption[] {
  const out: OpenComboboxOption[] = [];
  const seen = new Set<string>();
  for (const raw of options ?? []) {
    const item = typeof raw === "string" ? { value: raw } : raw;
    if (!item || !item.value || seen.has(item.value)) continue;
    seen.add(item.value);
    out.push(item);
  }
  return out;
}

/**
 * Free-text combobox for enum-like fields: options are suggestions, not a
 * closed set. Historical values outside the current suggestion list stay
 * selected and are marked as custom instead of being rewritten.
 */
export function OpenCombobox(props: OpenComboboxProps) {
  const {
    id,
    disabled = false,
    multiple = false,
    allowCustom = true,
    clearable = true,
    className,
    "aria-label": ariaLabel,
    "aria-invalid": ariaInvalid,
    "aria-describedby": ariaDescribedBy,
    "aria-labelledby": ariaLabelledBy,
  } = props;
  const { t } = useT("collab");
  const reactId = React.useId();
  const baseId = props.idPrefix ?? id ?? `open-combobox-${reactId}`;
  const listboxId = `${baseId}-listbox`;

  const optionList = React.useMemo(() => normalizeOptions(props.options), [props.options]);
  const optionValues = React.useMemo(
    () => new Set(optionList.map((item) => item.value)),
    [optionList],
  );

  const selections = React.useMemo<string[]>(() => {
    const value = props.value;
    if (multiple) {
      if (!Array.isArray(value)) return value ? [String(value)] : [];
      const seen = new Set<string>();
      const out: string[] = [];
      for (const item of value) {
        const text = typeof item === "string" ? item.trim() : "";
        if (!text || seen.has(text)) continue;
        seen.add(text);
        out.push(text);
      }
      return out;
    }
    if (Array.isArray(value)) return value.length > 0 ? [String(value[0] ?? "")] : [];
    return value ? [String(value)] : [];
  }, [multiple, props.value]);

  const [open, setOpen] = React.useState(false);
  const [draft, setDraft] = React.useState("");
  // Fixed single-value mode (allowCustom=false) needs a search draft so typing
  // filters the options without committing a value outside the closed set.
  const [singleDraft, setSingleDraft] = React.useState<string | null>(null);
  const [activeIndex, setActiveIndex] = React.useState(-1);

  const singleFixed = !multiple && !allowCustom;
  const singleValue = multiple ? "" : selections[0] ?? "";
  const filterText = multiple
    ? draft
    : singleFixed
      ? (singleDraft ?? singleValue)
      : singleValue;

  const lastSingleValueRef = React.useRef(singleValue);
  React.useEffect(() => {
    if (!singleFixed) return;
    if (lastSingleValueRef.current === singleValue) return;
    lastSingleValueRef.current = singleValue;
    // Only an external non-empty value change discards the search draft; a
    // draft that no longer matches clears the committed value to empty.
    if (singleValue !== "") setSingleDraft(null);
  }, [singleFixed, singleValue]);
  const normalizedFilter = filterText.trim().toLowerCase();
  const suggestions = React.useMemo(
    () =>
      optionList.filter((item) => {
        if (!normalizedFilter) return true;
        return (
          item.value.toLowerCase().includes(normalizedFilter) ||
          (item.label ?? "").toLowerCase().includes(normalizedFilter) ||
          (item.hint ?? "").toLowerCase().includes(normalizedFilter)
        );
      }),
    [optionList, normalizedFilter],
  );

  React.useEffect(() => {
    if (!open) setActiveIndex(-1);
  }, [open]);

  const customValue = multiple
    ? false
    : !!singleValue && !optionValues.has(singleValue);

  const commitDraft = React.useCallback(
    (raw: string) => {
      const text = raw.trim();
      if (!text) return;
      if (!allowCustom && !optionValues.has(text)) return;
      if (!multiple) {
        props.onChange(text);
        setDraft("");
        setOpen(false);
        return;
      }
      if (selections.includes(text)) {
        setDraft("");
        return;
      }
      props.onChange([...selections, text]);
      setDraft("");
      setActiveIndex(-1);
    },
    [allowCustom, multiple, optionValues, props, selections],
  );

  const chooseOption = React.useCallback(
    (item: OpenComboboxOption) => {
      if (item.disabled) return;
      if (!multiple) {
        props.onChange(item.value);
        setDraft("");
        setSingleDraft(null);
        setOpen(false);
        return;
      }
      const next = selections.includes(item.value)
        ? selections.filter((value) => value !== item.value)
        : [...selections, item.value];
      props.onChange(next);
      setDraft("");
      setActiveIndex(-1);
    },
    [multiple, props, selections],
  );

  const removeValue = React.useCallback(
    (target: string) => {
      if (!multiple) {
        props.onChange("");
        setSingleDraft(null);
        return;
      }
      props.onChange(selections.filter((value) => value !== target));
    },
    [multiple, props, selections],
  );

  const handleKeyDown = React.useCallback(
    (event: React.KeyboardEvent<HTMLInputElement>) => {
      if (isImeComposing(event)) return;
      switch (event.key) {
        case "ArrowDown":
          event.preventDefault();
          if (!open) setOpen(true);
          setActiveIndex((current) => {
            if (suggestions.length === 0) return -1;
            for (let step = 1; step <= suggestions.length; step += 1) {
              const next = (current + step + suggestions.length) % suggestions.length;
              if (!suggestions[next]?.disabled) return next;
            }
            return current;
          });
          break;
        case "ArrowUp":
          event.preventDefault();
          setActiveIndex((current) => {
            if (suggestions.length === 0) return -1;
            for (let step = 1; step <= suggestions.length; step += 1) {
              const next = (current - step + suggestions.length) % suggestions.length;
              if (!suggestions[next]?.disabled) return next;
            }
            return current;
          });
          break;
        case "Enter": {
          if (!open) break;
          const active = suggestions[activeIndex];
          if (active && activeIndex >= 0) {
            event.preventDefault();
            chooseOption(active);
          } else if (multiple && draft.trim()) {
            event.preventDefault();
            commitDraft(draft);
          } else if (!multiple && singleFixed && singleDraft !== null) {
            const exact = optionList.find(
              (item) => !item.disabled && item.value === singleDraft.trim(),
            );
            if (exact) {
              event.preventDefault();
              chooseOption(exact);
            }
          } else if (!multiple && allowCustom && singleValue.trim()) {
            event.preventDefault();
            props.onChange(singleValue.trim());
            setOpen(false);
          }
          break;
        }
        case "Escape":
          if (open) {
            event.preventDefault();
            event.stopPropagation();
            if (singleFixed) setSingleDraft(null);
            setOpen(false);
          }
          break;
        case "Tab":
          if (multiple && draft.trim()) commitDraft(draft);
          setOpen(false);
          break;
        case "Backspace":
          if (
            multiple &&
            draft === "" &&
            selections.length > 0 &&
            !event.nativeEvent.isComposing
          ) {
            event.preventDefault();
            removeValue(selections[selections.length - 1]!);
          }
          break;
        default:
          break;
      }
    },
    [
      activeIndex,
      allowCustom,
      chooseOption,
      commitDraft,
      draft,
      multiple,
      open,
      optionList,
      props,
      removeValue,
      selections,
      singleDraft,
      singleFixed,
      singleValue,
      suggestions,
    ],
  );

  const activeOptionId =
    open && activeIndex >= 0 && activeIndex < suggestions.length
      ? `${listboxId}-option-${activeIndex}`
      : undefined;

  return (
    <div className={cn("relative flex flex-col gap-1", className)}>
      <div
        className={cn(
          "flex min-h-8 w-full min-w-0 flex-wrap items-center gap-1 rounded-input border border-input bg-transparent px-2.5 py-1 text-title-sm transition-colors duration-150 ease-ui-out focus-within:border-ring focus-within:ring-1 focus-within:ring-ring has-[input[aria-invalid=true]]:border-destructive md:text-body dark:bg-input/30",
          disabled && "cursor-not-allowed bg-input/50 opacity-50",
        )}
      >
        {multiple
          ? selections.map((item) => (
              <span
                key={item}
                className="inline-flex max-w-full items-center gap-1 rounded-chip bg-accent px-1.5 py-0.5 text-caption text-accent-foreground"
              >
                <span className="truncate">{item}</span>
                {!disabled ? (
                  <button
                    type="button"
                    className="shrink-0 rounded-md p-0.5 outline-none hover:bg-background/60 focus-visible:ring-1 focus-visible:ring-ring"
                    aria-label={t(($) => $.pickers.remove, { label: item })}
                    onClick={() => removeValue(item)}
                  >
                    <XIcon aria-hidden="true" className="size-3" />
                  </button>
                ) : null}
              </span>
            ))
          : null}
        <Input
          id={id}
          value={multiple ? draft : singleFixed ? (singleDraft ?? singleValue) : singleValue}
          disabled={disabled}
          role="combobox"
          aria-expanded={open && !disabled}
          aria-controls={open && !disabled ? listboxId : undefined}
          aria-activedescendant={activeOptionId}
          aria-autocomplete="list"
          aria-haspopup="listbox"
          aria-required={props.required || undefined}
          aria-invalid={ariaInvalid || undefined}
          aria-describedby={ariaDescribedBy}
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          placeholder={props.placeholder ?? t(($) => $.pickers.selectPlaceholder)}
          onChange={(event) => {
            const next = event.target.value;
            if (multiple) {
              setDraft(next);
              setActiveIndex(-1);
              if (!open) setOpen(true);
            } else if (singleFixed) {
              setSingleDraft(next);
              setActiveIndex(-1);
              setOpen(true);
              if (next !== singleValue && singleValue) {
                props.onChange("");
              }
            } else {
              props.onChange(next);
              setActiveIndex(-1);
              setOpen(true);
            }
          }}
          onFocus={() => {
            if (!disabled) setOpen(true);
          }}
          onBlur={() => {
            if (singleFixed) setSingleDraft(null);
            setOpen(false);
          }}
          onKeyDown={handleKeyDown}
          className="h-6 min-w-24 flex-1 border-0 bg-transparent p-0 text-title-sm shadow-none focus-visible:ring-0 md:text-body dark:bg-transparent"
        />
        {clearable && selections.length > 0 && !disabled ? (
          <button
            type="button"
            className="shrink-0 rounded-md p-0.5 text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
            aria-label={t(($) => $.pickers.clear)}
            onClick={() => {
              if (multiple) {
                props.onChange([]);
                setDraft("");
              } else {
                props.onChange("");
                setSingleDraft(null);
              }
            }}
          >
            <XIcon aria-hidden="true" className="size-3.5" />
          </button>
        ) : null}
        <ChevronDown aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />
      </div>
      {customValue ? (
        <p className="text-caption text-muted-foreground">{t(($) => $.pickers.customValue)}</p>
      ) : null}
      {open && !disabled && suggestions.length > 0 ? (
        <div
          id={listboxId}
          role="listbox"
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          aria-multiselectable={multiple || undefined}
          className="absolute top-full left-0 z-50 mt-1 max-h-60 w-full overflow-y-auto overscroll-contain rounded-menu bg-surface-raised p-1 text-body shadow-menu ring-1 ring-floating-border"
        >
          {suggestions.map((item, index) => {
            const selected = selections.includes(item.value);
            return (
              <button
                key={item.value}
                id={`${listboxId}-option-${index}`}
                type="button"
                role="option"
                aria-selected={selected}
                aria-disabled={item.disabled || undefined}
                disabled={item.disabled}
                tabIndex={-1}
                onMouseDown={(event) => event.preventDefault()}
                onMouseEnter={() => setActiveIndex(index)}
                onClick={() => chooseOption(item)}
                className={cn(
                  "flex w-full items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-label outline-none transition-colors duration-100 ease-ui-out motion-reduce:transition-none",
                  index === activeIndex ? "bg-accent" : "hover:bg-accent/60",
                  selected && "font-medium",
                  item.disabled && "cursor-not-allowed opacity-50",
                )}
              >
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate">{item.label || item.value}</span>
                  {item.hint ? (
                    <span className="truncate text-caption text-muted-foreground">
                      {item.hint}
                    </span>
                  ) : null}
                </span>
                {selected ? <Check aria-hidden="true" className="size-3.5 shrink-0" /> : null}
              </button>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}
