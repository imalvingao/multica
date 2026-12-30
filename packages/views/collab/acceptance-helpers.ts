"use client";

import * as React from "react";
import { ApiError } from "@multica/core/api/errors";
import {
  collabErrorCode,
  type AcceptanceKind,
  type AcceptanceRecord,
  type AcceptanceResult,
} from "@multica/core/collab";
import type { BadgeProps } from "@multica/ui/components/ui/badge";
import { useCollabText } from "./helpers";

export function shortAcceptanceId(id: string | null | undefined): string {
  const value = (id ?? "").trim();
  if (!value) return "—";
  return value.length > 12 ? value.slice(0, 8) : value;
}

export type AcceptanceBadgeVariant = NonNullable<BadgeProps["variant"]>;

export function acceptanceResultBadgeVariant(
  result: AcceptanceResult | AcceptanceRecord["status"],
): AcceptanceBadgeVariant {
  switch (result) {
    case "passed":
      return "success";
    case "exempt":
      return "info";
    case "rejected":
      return "destructive";
    case "returned":
      return "warning";
    case "pending":
    default:
      return "warning";
  }
}

export function acceptanceKindBadgeVariant(kind: AcceptanceKind): AcceptanceBadgeVariant {
  switch (kind) {
    case "user_final":
      return "category";
    case "final_acceptance":
      return "info";
    case "stage_acceptance":
    default:
      return "neutral";
  }
}

export function useAcceptanceErrorText() {
  const text = useCollabText();
  return React.useCallback(
    (error: unknown) => {
      const code = collabErrorCode(error);
      if (code) {
        const specific = text(`acceptances.errors.${code}`);
        if (specific !== `acceptances.errors.${code}`) return specific;
        const generic = text(`errors.${code}`);
        if (generic !== `errors.${code}`) return generic;
      }
      if (error instanceof ApiError && error.status === 0) {
        return text("acceptances.errors.network");
      }
      if (error instanceof Error && error.message) return error.message;
      return text("acceptances.errors.generic");
    },
    [text],
  );
}
