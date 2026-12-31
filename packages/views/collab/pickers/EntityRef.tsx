"use client";

import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import {
  pickerQueryKey,
  resolvePickerOption,
  type PickerFilters,
  type PickerKind,
  type PickerLoadInput,
  type PickerOption,
  type PickerScope,
} from "@multica/core/collab/pickers";
import { useT } from "../../i18n";
import type { EntityPickerValue } from "./EntityPicker";

function usePickerAccountId(): string | null {
  try {
    return useAuthStore((s) => s.user?.id ?? null);
  } catch {
    return null;
  }
}

export interface ResolvedPickerOptionInput {
  kind: PickerKind;
  id?: string | null;
  scope?: PickerScope | null;
  workspaceId?: string | null;
  filters?: PickerFilters;
  cacheKey?: string | null;
  enabled?: boolean;
  resolve?: (
    id: string,
    input: PickerLoadInput,
    selection: EntityPickerValue,
  ) => Promise<PickerOption | null>;
}

/**
 * Resolve a saved object id for read-only display through the same picker
 * data source used by form controls. Missing or hidden objects resolve to
 * `null` so callers can keep the stored id visible as unavailable rather than
 * dropping it or leaking a raw identifier.
 */
export function useResolvedPickerOption({
  kind,
  id,
  scope,
  workspaceId,
  filters,
  cacheKey,
  enabled = true,
  resolve,
}: ResolvedPickerOptionInput) {
  const cleanId = (id ?? "").trim();
  const accountId = usePickerAccountId();
  const query = useQuery({
    queryKey: [
      ...pickerQueryKey({
        accountId,
        tenantId: scope?.tenantId ?? null,
        workspaceId: workspaceId ?? scope?.workspaceId ?? null,
        kind,
        scope,
        filters,
        cacheKey,
        q: cleanId,
        limit: 50,
      }),
      "resolve",
      cleanId.toLowerCase(),
    ],
    queryFn: ({ signal }) => {
      const input: PickerLoadInput = { scope, workspaceId, filters, signal };
      if (resolve) {
        return resolve(cleanId, input, { kind, id: cleanId });
      }
      return resolvePickerOption(kind, cleanId, input);
    },
    enabled: enabled && cleanId.length > 0,
    staleTime: 30_000,
    retry: false,
  });
  return {
    option: query.data ?? null,
    loading: query.isLoading,
    error: query.error ?? null,
  };
}

export interface EntityRefLabelProps extends ResolvedPickerOptionInput {
  className?: string;
  fallback?: string;
  showHint?: boolean;
}

/** Read-only association label that resolves ids to names with a short-id fallback. */
export function EntityRefLabel({
  className,
  fallback = "—",
  showHint = false,
  ...input
}: EntityRefLabelProps) {
  const { t } = useT("collab");
  const cleanId = (input.id ?? "").trim();
  const { option, loading } = useResolvedPickerOption(input);
  if (!cleanId) return <span className={className}>{fallback}</span>;
  if (option) {
    return (
      <span
        className={className}
        title={[option.label, option.hint, cleanId].filter(Boolean).join(" · ")}
      >
        {option.label}
        {showHint && option.hint ? (
          <span className="ml-1 text-caption text-muted-foreground">{option.hint}</span>
        ) : null}
      </span>
    );
  }
  if (loading) {
    return (
      <span className={className} title={cleanId}>
        {cleanId.slice(0, 8)}
      </span>
    );
  }
  return (
    <span className={className} title={cleanId}>
      {t(($) => $.pickers.unavailable)} · {cleanId.slice(0, 8)}
    </span>
  );
}
