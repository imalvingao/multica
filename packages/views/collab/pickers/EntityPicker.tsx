"use client";

import * as React from "react";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { AlertCircle, Check, ChevronDown, Loader2, X as XIcon } from "@multica/ui/icons";
import { Input } from "@multica/ui/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { isImeComposing } from "@multica/core/utils";
import { useAuthStore } from "@multica/core/auth";
import {
  PICKER_DEBOUNCE_MS,
  PICKER_DEFAULT_LIMIT,
  PICKER_KINDS,
  exactPickerId,
  isPickerAbortError,
  loadPickerPage,
  normalizePickerQuery,
  pickerErrorInfo,
  pickerQueryKey,
  resolvePickerOption,
  type PickerFilters,
  type PickerKind,
  type PickerLoadInput,
  type PickerOption,
  type PickerPage,
  type PickerScope,
} from "@multica/core/collab/pickers";
import { useT } from "../../i18n";
import { schedulePickerResolve } from "./resolveQueue";

export interface EntityPickerValue {
  kind: string;
  id: string;
  /** Display label captured when the option was chosen; never trusted over a fresh resolve. */
  label?: string;
  hint?: string;
}

export interface EntityPickerProps {
  id?: string;
  kind: PickerKind;
  scope?: PickerScope | null;
  workspaceId?: string | null;
  filters?: PickerFilters;
  multiple?: boolean;
  value?: EntityPickerValue | EntityPickerValue[] | null;
  onChange: (next: EntityPickerValue | EntityPickerValue[] | null) => void;
  required?: boolean;
  disabled?: boolean;
  placeholder?: string;
  clearable?: boolean;
  className?: string;
  "aria-label"?: string;
  "aria-invalid"?: boolean;
  "aria-describedby"?: string;
  "aria-labelledby"?: string;
  "data-testid"?: string;
  /** Override the data source (e.g. a mixed user/agent actor directory). */
  load?: (input: PickerLoadInput) => Promise<PickerPage>;
  /** Override single-value resolution for saved ids. */
  resolve?: (
    id: string,
    input: PickerLoadInput,
    selection: EntityPickerValue,
  ) => Promise<PickerOption | null>;
  /** Prefix for generated DOM ids; defaults to a React id. */
  idPrefix?: string;
  /** Extra cache-key fragment for loaders whose backing data changes independently. */
  cacheKey?: string;
}

function usePickerAccountId(): string | null {
  try {
    return useAuthStore((s) => s.user?.id ?? null);
  } catch {
    return null;
  }
}

function useDebouncedQuery(raw: string, composing: boolean): string {
  const [debounced, setDebounced] = React.useState(raw);
  React.useEffect(() => {
    if (composing) return;
    if (!raw.trim() || exactPickerId(raw)) {
      setDebounced(raw);
      return;
    }
    const timer = window.setTimeout(() => setDebounced(raw), PICKER_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [raw, composing]);
  return debounced;
}

function optionKey(item: { kind: string; id: string }): string {
  return `${item.kind}:${item.id}`.toLowerCase();
}

function dedupeOptions(items: PickerOption[]): PickerOption[] {
  const seen = new Set<string>();
  const out: PickerOption[] = [];
  for (const item of items) {
    const key = optionKey(item);
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(item);
  }
  return out;
}

export function EntityPicker(props: EntityPickerProps) {
  const {
    id,
    kind,
    scope,
    workspaceId,
    filters,
    disabled = false,
    className,
    "aria-label": ariaLabel,
    "aria-invalid": ariaInvalid,
    "aria-describedby": ariaDescribedBy,
    "aria-labelledby": ariaLabelledBy,
    "data-testid": dataTestId,
    load,
    resolve,
    clearable = true,
    cacheKey,
  } = props;
  const multiple = props.multiple ?? false;
  const required = props.required ?? false;
  const { t } = useT("collab");
  const reactId = React.useId();
  const baseId = props.idPrefix ?? id ?? `entity-picker-${reactId}`;
  const listboxId = `${baseId}-listbox`;
  const searchId = `${baseId}-search`;

  const [open, setOpen] = React.useState(false);
  const [search, setSearch] = React.useState("");
  const [composing, setComposing] = React.useState(false);
  const [activeIndex, setActiveIndex] = React.useState(0);
  const triggerRef = React.useRef<HTMLDivElement | null>(null);
  const searchRef = React.useRef<HTMLInputElement | null>(null);

  const selections = React.useMemo<EntityPickerValue[]>(() => {
    if (!props.value) return [];
    const list = Array.isArray(props.value) ? props.value : [props.value];
    return list.filter((item): item is EntityPickerValue => !!item && !!item.id);
  }, [props.value]);

  const queryClient = useQueryClient();
  const accountId = usePickerAccountId();
  const tenantId = scope?.tenantId ?? null;
  const wsId = scope?.workspaceId ?? workspaceId ?? null;
  const debouncedQ = useDebouncedQuery(search, composing);

  const loader = React.useCallback(
    (input: PickerLoadInput) => (load ? load(input) : loadPickerPage(kind, input)),
    [kind, load],
  );

  const query = useInfiniteQuery({
    queryKey: [
      ...pickerQueryKey({
        accountId,
        tenantId,
        workspaceId: wsId,
        kind,
        scope,
        filters,
        q: debouncedQ,
        limit: PICKER_DEFAULT_LIMIT,
        ...(cacheKey ? { cacheKey } : {}),
      }),
      "infinite",
    ],
    queryFn: ({ pageParam, signal }) =>
      loader({
        scope,
        workspaceId,
        q: debouncedQ,
        cursor: pageParam,
        limit: PICKER_DEFAULT_LIMIT,
        filters,
        signal,
      }),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.nextCursor ?? undefined,
    enabled: open && !disabled,
    retry: (failureCount, error) => {
      // Rate limits back off automatically (honoring Retry-After); every other
      // failure keeps the selection and offers a manual retry instead.
      return pickerErrorInfo(error).kind === "rate_limited" && failureCount < 2;
    },
    retryDelay: (failureCount, error) => {
      const info = pickerErrorInfo(error);
      if (info.kind === "rate_limited") {
        return info.retryAfterMs ?? Math.min(1000 * 2 ** failureCount, 10_000);
      }
      return Math.min(300 * 2 ** failureCount, 3000);
    },
  });

  const options = React.useMemo(
    () => dedupeOptions(query.data?.pages.flatMap((page) => page.items) ?? []),
    [query.data],
  );
  const optionsById = React.useMemo(() => {
    const map = new Map<string, PickerOption>();
    for (const item of options) map.set(item.id.toLowerCase(), item);
    return map;
  }, [options]);

  // Resolve saved values that are not in the currently loaded page. Domain
  // cache first: the page map above wins; only missing ids hit the resolver.
  // Duplicate ids are resolved once through a shared four-slot queue, and a
  // scope/source switch aborts or discards late results from the old domain.
  const missingSelections = React.useMemo(() => {
    const seen = new Set<string>();
    const out: EntityPickerValue[] = [];
    for (const item of selections) {
      if (optionsById.has(item.id.toLowerCase())) continue;
      const key = optionKey(item);
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(item);
    }
    return out;
  }, [selections, optionsById]);
  const resolveKeyFor = React.useCallback(
    (selection: EntityPickerValue) =>
      [
        ...pickerQueryKey({
          accountId,
          tenantId,
          workspaceId: wsId,
          kind: (selection.kind || kind) as PickerKind,
          scope,
          filters,
          q: selection.id,
          limit: 50,
          ...(cacheKey ? { cacheKey: `${cacheKey}:resolve` } : {}),
        }),
        "resolve",
        selection.id.toLowerCase(),
      ] as const,
    [accountId, tenantId, wsId, kind, scope, filters, cacheKey],
  );
  const resolveSelection = React.useCallback(
    (selection: EntityPickerValue, signal: AbortSignal): Promise<PickerOption | null> => {
      if (resolve) {
        return resolve(
          selection.id,
          { scope, workspaceId, filters, signal },
          selection,
        );
      }
      const selectionKind = (selection.kind || kind) as PickerKind;
      if (!PICKER_KINDS.includes(selectionKind)) return Promise.resolve(null);
      return resolvePickerOption(selectionKind, selection.id, {
        scope,
        workspaceId,
        filters,
        signal,
      });
    },
    [filters, kind, resolve, scope, workspaceId],
  );
  type ResolvedState = { option: PickerOption | null; pending: boolean; error: unknown };
  const [resolvedState, setResolvedState] = React.useState<{
    signature: string;
    entries: Record<string, ResolvedState>;
  }>({ signature: "", entries: {} });
  const missingSelectionsRef = React.useRef(missingSelections);
  missingSelectionsRef.current = missingSelections;
  const resolveKeyForRef = React.useRef(resolveKeyFor);
  resolveKeyForRef.current = resolveKeyFor;
  const resolveSelectionRef = React.useRef(resolveSelection);
  resolveSelectionRef.current = resolveSelection;
  const missingSignature = missingSelections.map((item) => optionKey(item)).join("|");
  const resolveContextSignature = JSON.stringify({
    scope: scope ?? null,
    workspaceId: workspaceId ?? null,
    kind,
    filters: filters ?? null,
    cacheKey: cacheKey ?? null,
    accountId,
    tenantId,
    wsId,
  });
  const resolveSignature = `${resolveContextSignature}\u0000${missingSignature}`;
  const resolvedByKey =
    resolvedState.signature === resolveSignature ? resolvedState.entries : {};
  React.useEffect(() => {
    if (missingSignature.length === 0) {
      setResolvedState({ signature: resolveSignature, entries: {} });
      return;
    }
    let cancelled = false;
    const cleanups: Array<() => void> = [];
    const initial: Record<string, ResolvedState> = {};
    const tasks: Array<{
      key: string;
      selection: EntityPickerValue;
      cacheKey: readonly unknown[];
      controller: AbortController;
    }> = [];
    for (const selection of missingSelectionsRef.current) {
      const key = optionKey(selection);
      const cacheKeyValue = resolveKeyForRef.current(selection);
      const state = queryClient.getQueryState(cacheKeyValue);
      const cached = queryClient.getQueryData<PickerOption | null>(cacheKeyValue);
      const fresh =
        cached !== undefined &&
        !!state &&
        Date.now() - state.dataUpdatedAt < 30_000;
      if (fresh) {
        initial[key] = { option: cached, pending: false, error: null };
      } else {
        initial[key] = { option: null, pending: true, error: null };
        tasks.push({
          key,
          selection,
          cacheKey: cacheKeyValue,
          controller: new AbortController(),
        });
      }
    }
    setResolvedState({ signature: resolveSignature, entries: initial });
    for (const task of tasks) {
      const cancelQueued = schedulePickerResolve(task.controller.signal, async () => {
        try {
          const option = await resolveSelectionRef.current(
            task.selection,
            task.controller.signal,
          );
          if (cancelled || task.controller.signal.aborted) return;
          queryClient.setQueryData(task.cacheKey, option);
          setResolvedState((previous) =>
            previous.signature !== resolveSignature
              ? previous
              : {
                  signature: resolveSignature,
                  entries: {
                    ...previous.entries,
                    [task.key]: { option, pending: false, error: null },
                  },
                },
          );
        } catch (error) {
          if (
            cancelled ||
            task.controller.signal.aborted ||
            isPickerAbortError(error)
          ) {
            return;
          }
          setResolvedState((previous) =>
            previous.signature !== resolveSignature
              ? previous
              : {
                  signature: resolveSignature,
                  entries: {
                    ...previous.entries,
                    [task.key]: { option: null, pending: false, error },
                  },
                },
          );
        }
      });
      cleanups.push(() => {
        task.controller.abort();
        cancelQueued();
      });
    }
    return () => {
      cancelled = true;
      for (const cleanup of cleanups) cleanup();
    };
  }, [missingSignature, resolveContextSignature, resolveSignature, queryClient]);

  const selectedKeySet = React.useMemo(
    () => new Set(selections.map((item) => optionKey({ kind: item.kind || kind, id: item.id }))),
    [selections, kind],
  );

  React.useEffect(() => {
    setActiveIndex(0);
  }, [debouncedQ, open, options.length]);

  const close = React.useCallback((restoreFocus: boolean) => {
    setOpen(false);
    setSearch("");
    setComposing(false);
    if (restoreFocus) {
      triggerRef.current?.focus();
    }
  }, []);

  const handleOpenChange = React.useCallback(
    (next: boolean) => {
      if (disabled) return;
      if (!next) {
        close(false);
        return;
      }
      setOpen(true);
      setSearch("");
    },
    [close, disabled],
  );

  const selectionValue = React.useCallback(
    (option: PickerOption): EntityPickerValue => ({
      kind: option.kind || kind,
      id: option.id,
      label: option.label,
      hint: option.hint,
    }),
    [kind],
  );

  const choose = React.useCallback(
    (option: PickerOption) => {
      if (option.disabled) return;
      if (!multiple) {
        const selected = selectionValue(option);
        queryClient.setQueryData(resolveKeyFor(selected), option);
        props.onChange(selected);
        close(true);
        return;
      }
      const key = optionKey({ kind: option.kind || kind, id: option.id });
      const exists = selections.some(
        (item) => optionKey({ kind: item.kind || kind, id: item.id }) === key,
      );
      const selected = selectionValue(option);
      if (!exists) queryClient.setQueryData(resolveKeyFor(selected), option);
      const next = exists
        ? selections.filter(
            (item) => optionKey({ kind: item.kind || kind, id: item.id }) !== key,
          )
        : [...selections, selected];
      props.onChange(next.map((item) => ({ kind: item.kind, id: item.id })));
    },
    [close, kind, multiple, props, queryClient, resolveKeyFor, selectionValue, selections],
  );

  const removeSelection = React.useCallback(
    (target: EntityPickerValue) => {
      const key = optionKey({ kind: target.kind || kind, id: target.id });
      if (!multiple) {
        props.onChange(null);
        return;
      }
      const next = selections
        .filter((item) => optionKey({ kind: item.kind || kind, id: item.id }) !== key)
        .map((item) => ({ kind: item.kind, id: item.id }));
      props.onChange(next);
    },
    [kind, multiple, props, selections],
  );

  const clearAll = React.useCallback(
    (event: React.MouseEvent) => {
      event.preventDefault();
      event.stopPropagation();
      props.onChange(multiple ? [] : null);
    },
    [multiple, props],
  );

  const errorInfo = query.error ? pickerErrorInfo(query.error) : null;
  const errorMessage = React.useMemo(() => {
    if (!errorInfo) return null;
    switch (errorInfo.kind) {
      case "forbidden":
        return t(($) => $.pickers.forbidden);
      case "not_found":
        return t(($) => $.pickers.notFound);
      case "rate_limited":
        return t(($) => $.pickers.rateLimited);
      case "network":
        return t(($) => $.pickers.network);
      case "server":
        return t(($) => $.pickers.server);
      default:
        return t(($) => $.pickers.error);
    }
  }, [errorInfo, t]);

  const moveActive = React.useCallback(
    (delta: number) => {
      if (options.length === 0) return;
      setActiveIndex((current) => {
        let next = current;
        for (let step = 0; step < options.length; step += 1) {
          next = (next + delta + options.length) % options.length;
          if (!options[next]?.disabled) return next;
        }
        return current;
      });
    },
    [options],
  );

  const handleSearchKeyDown = React.useCallback(
    (event: React.KeyboardEvent<HTMLInputElement>) => {
      if (isImeComposing(event)) return;
      switch (event.key) {
        case "ArrowDown":
          event.preventDefault();
          moveActive(1);
          break;
        case "ArrowUp":
          event.preventDefault();
          moveActive(-1);
          break;
        case "Enter": {
          const option = options[activeIndex];
          if (option) {
            event.preventDefault();
            choose(option);
          }
          break;
        }
        case "Escape":
          event.preventDefault();
          event.stopPropagation();
          close(true);
          break;
        case "Tab":
          setOpen(false);
          setSearch("");
          break;
        case "Backspace":
          if (
            multiple &&
            search === "" &&
            selections.length > 0 &&
            !event.nativeEvent.isComposing
          ) {
            event.preventDefault();
            removeSelection(selections[selections.length - 1]!);
          }
          break;
        default:
          break;
      }
    },
    [activeIndex, choose, close, moveActive, multiple, options, removeSelection, search, selections],
  );

  const handleTriggerKeyDown = React.useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      if (disabled) return;
      if (event.key === "ArrowDown" || event.key === "Enter" || event.key === " ") {
        if (event.target !== event.currentTarget) return;
        event.preventDefault();
        if (!open) handleOpenChange(true);
        window.requestAnimationFrame(() => searchRef.current?.focus());
      } else if (event.key === "Escape" && open) {
        event.preventDefault();
        close(true);
      }
    },
    [close, disabled, handleOpenChange, open],
  );

  const activeOptionId =
    open && options.length > 0 && activeIndex < options.length
      ? `${listboxId}-option-${activeIndex}`
      : undefined;

  const busy = query.isLoading || query.isFetching;
  const hasNextPage = !!query.hasNextPage;

  const renderSelection = (selection: EntityPickerValue) => {
    const key = optionKey(selection);
    const known = optionsById.get(selection.id.toLowerCase());
    const resolved = resolvedByKey[key];
    const option = known ?? resolved?.option ?? null;
    const pending = !known && (resolved?.pending ?? true);
    const unavailable = !known && !pending && !option;
    const label =
      option?.label ||
      (pending ? selection.id.slice(0, 8) : t(($) => $.pickers.unavailable));
    const hint = option?.hint;
    return (
      <span
        key={key}
        className={cn(
          "inline-flex min-w-0 max-w-full items-center gap-1 rounded-chip px-1.5 py-0.5 text-caption",
          unavailable
            ? "bg-destructive/10 text-destructive"
            : "bg-accent text-accent-foreground",
        )}
        data-unavailable={unavailable ? "true" : undefined}
        title={unavailable ? `${label} · ${selection.id}` : `${label}${hint ? ` · ${hint}` : ""}`}
      >
        {pending ? (
          <Loader2 aria-hidden="true" className="size-3 shrink-0 animate-spin motion-reduce:animate-none" />
        ) : null}
        <span className="truncate">{label}</span>
        {unavailable ? (
          <span className="shrink-0 font-mono text-[0.6875rem] opacity-75">
            {selection.id.slice(0, 8)}
          </span>
        ) : null}
        {!disabled ? (
          <button
            type="button"
            className="shrink-0 rounded-md p-0.5 outline-none hover:bg-background/60 focus-visible:ring-1 focus-visible:ring-ring"
            aria-label={t(($) => $.pickers.remove, { label })}
            onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              removeSelection(selection);
            }}
          >
            <XIcon aria-hidden="true" className="size-3" />
          </button>
        ) : null}
      </span>
    );
  };

  return (
    <Popover open={open && !disabled} onOpenChange={handleOpenChange}>
      <PopoverTrigger
        nativeButton={false}
        render={
          <div
            id={id}
            ref={triggerRef}
            role="combobox"
            tabIndex={disabled ? -1 : 0}
            aria-expanded={open && !disabled}
            aria-controls={open && !disabled ? listboxId : undefined}
            aria-haspopup="listbox"
            aria-required={required || undefined}
            aria-invalid={ariaInvalid || undefined}
            aria-describedby={ariaDescribedBy}
            aria-label={ariaLabel}
            aria-labelledby={ariaLabelledBy}
            data-testid={dataTestId}
            aria-disabled={disabled || undefined}
            onKeyDown={handleTriggerKeyDown}
            className={cn(
              "flex min-h-8 w-full min-w-0 cursor-pointer items-center gap-1.5 rounded-input border border-input bg-transparent px-2.5 py-1 text-title-sm outline-none transition-colors duration-150 ease-ui-out hover:border-ring/70 focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring motion-reduce:transition-none aria-invalid:border-destructive aria-disabled:cursor-not-allowed aria-disabled:bg-input/50 aria-disabled:opacity-50 dark:bg-input/30 md:text-body",
              className,
            )}
          />
        }
      >
        <span className="flex min-w-0 flex-1 flex-wrap items-center gap-1">
          {selections.length === 0 ? (
            <span className="truncate text-muted-foreground">
              {props.placeholder ?? t(($) => $.pickers.selectPlaceholder)}
            </span>
          ) : (
            selections.map(renderSelection)
          )}
        </span>
        {clearable && selections.length > 0 && !disabled ? (
          <button
            type="button"
            className="shrink-0 rounded-md p-0.5 text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring"
            aria-label={t(($) => $.pickers.clear)}
            onClick={clearAll}
          >
            <XIcon aria-hidden="true" className="size-3.5" />
          </button>
        ) : null}
        <ChevronDown
          aria-hidden="true"
          className={cn(
            "size-3.5 shrink-0 text-muted-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
            open && "rotate-180",
          )}
        />
      </PopoverTrigger>
      <PopoverContent
        align="start"
        sideOffset={4}
        className="flex max-h-[min(24rem,70vh)] w-[min(22rem,calc(100vw-2rem))] flex-col gap-2 overflow-hidden rounded-menu p-2"
      >
        <Input
          ref={searchRef}
          id={searchId}
          value={search}
          autoFocus
          role="searchbox"
          aria-label={t(($) => $.pickers.searchLabel)}
          aria-controls={listboxId}
          aria-activedescendant={activeOptionId}
          aria-autocomplete="list"
          placeholder={t(($) => $.pickers.searchPlaceholder)}
          disabled={disabled}
          onChange={(event) => {
            const next = event.target.value;
            setSearch(next);
            if (!composing) setActiveIndex(0);
          }}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={(event) => {
            setComposing(false);
            setSearch(event.currentTarget.value);
            setActiveIndex(0);
          }}
          onKeyDown={handleSearchKeyDown}
          className="h-8 text-label md:text-label"
        />
        <div
          id={listboxId}
          role="listbox"
          aria-busy={busy || undefined}
          aria-label={ariaLabel ?? t(($) => $.pickers.searchLabel)}
          aria-multiselectable={multiple || undefined}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain"
        >
          {query.isLoading ? (
            <div
              role="status"
              aria-live="polite"
              className="flex items-center gap-2 px-2 py-3 text-caption text-muted-foreground"
            >
              <Loader2 aria-hidden="true" className="size-3.5 animate-spin motion-reduce:animate-none" />
              {t(($) => $.pickers.loading)}
            </div>
          ) : errorMessage && options.length === 0 ? (
            <div role="alert" className="flex flex-col items-start gap-2 px-2 py-3 text-caption text-destructive">
              <span className="inline-flex items-center gap-1.5">
                <AlertCircle aria-hidden="true" className="size-3.5" />
                {errorMessage}
              </span>
              {errorInfo?.retryable ? (
                <button
                  type="button"
                  className="rounded-input border border-input px-2 py-1 text-caption text-foreground outline-none hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring"
                  onClick={() => void query.refetch()}
                >
                  {t(($) => $.pickers.retry)}
                </button>
              ) : null}
            </div>
          ) : options.length === 0 ? (
            <div className="px-2 py-3 text-caption text-muted-foreground">
              {normalizePickerQuery(search) ? t(($) => $.pickers.empty) : t(($) => $.pickers.emptyScope)}
            </div>
          ) : (
            options.map((item, index) => {
              const key = optionKey({ kind: item.kind || kind, id: item.id });
              const selected = selectedKeySet.has(key);
              const active = index === activeIndex;
              return (
                <button
                  key={`${key}-${index}`}
                  id={`${listboxId}-option-${index}`}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  aria-disabled={item.disabled || undefined}
                  disabled={item.disabled}
                  tabIndex={-1}
                  onMouseEnter={() => setActiveIndex(index)}
                  onClick={() => choose(item)}
                  className={cn(
                    "flex w-full items-center gap-2 rounded-menu-item px-2 py-1.5 text-left text-label outline-none transition-colors duration-100 ease-ui-out motion-reduce:transition-none",
                    active ? "bg-accent" : "hover:bg-accent/60",
                    selected && "font-medium",
                    item.disabled && "cursor-not-allowed opacity-50",
                  )}
                >
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate">{item.label}</span>
                    {item.hint ? (
                      <span className="truncate text-caption text-muted-foreground">
                        {item.hint}
                      </span>
                    ) : null}
                  </span>
                  {selected ? <Check aria-hidden="true" className="size-3.5 shrink-0" /> : null}
                </button>
              );
            })
          )}
        </div>
        {errorMessage && options.length > 0 ? (
          <div role="alert" className="flex items-center justify-between gap-2 px-2 text-caption text-destructive">
            <span>{errorMessage}</span>
            {errorInfo?.retryable ? (
              <button
                type="button"
                className="underline underline-offset-4"
                onClick={() => void query.refetch()}
              >
                {t(($) => $.pickers.retry)}
              </button>
            ) : null}
          </div>
        ) : null}
        {hasNextPage ? (
          <button
            type="button"
            disabled={query.isFetchingNextPage}
            onClick={() => void query.fetchNextPage()}
            className="flex h-8 shrink-0 items-center justify-center gap-1.5 rounded-input border border-input text-caption outline-none hover:bg-accent focus-visible:ring-1 focus-visible:ring-ring disabled:opacity-50"
          >
            {query.isFetchingNextPage ? (
              <Loader2 aria-hidden="true" className="size-3.5 animate-spin motion-reduce:animate-none" />
            ) : null}
            {t(($) => $.pickers.loadMore)}
          </button>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
