"use client";

import * as React from "react";
import { ApiError } from "@multica/core/api/errors";
import {
  collabErrorCode,
  gateRoleStatus,
  type GateRecord,
  type GateRoleState,
  type GateRoleStatus,
  type GateVoteResult,
} from "@multica/core/collab";
import type { BadgeProps } from "@multica/ui/components/ui/badge";
import { useCollabText } from "./helpers";

export function shortId(id: string | null | undefined): string {
  const value = (id ?? "").trim();
  if (!value) return "—";
  return value.length > 12 ? value.slice(0, 8) : value;
}

export type GateBadgeVariant = NonNullable<BadgeProps["variant"]>;

export function gateResultBadgeVariant(result: GateRecord["result"]): GateBadgeVariant {
  switch (result) {
    case "passed":
      return "success";
    case "exempt":
      return "info";
    case "rejected":
      return "destructive";
    case "returned":
    case "partially_passed":
    case "paused":
      return "warning";
    case "superseded":
      return "neutral";
    case "pending":
    default:
      return "warning";
  }
}

export function gateRoleStatusVariant(status: GateRoleStatus): GateBadgeVariant {
  switch (status) {
    case "passed":
      return "success";
    case "exempt":
      return "info";
    case "blocked":
      return "destructive";
    case "pending":
    default:
      return "warning";
  }
}

export function gateVoteBadgeVariant(result: GateVoteResult): GateBadgeVariant {
  if (result === "pass") return "success";
  if (result === "reject") return "destructive";
  return "warning";
}

export function gateRoleStatusLabel(
  text: (key: string, options?: Record<string, unknown>) => string,
  record: GateRecord,
  role: GateRoleState,
): string {
  const status = gateRoleStatus(record, role);
  if (
    status === "pending" &&
    (record.result === "returned" || record.result === "rejected") &&
    role.votes.some(
      (vote) =>
        vote.round === record.round &&
        (vote.result === "return" || vote.result === "reject"),
    )
  ) {
    return text("checks.roleStatus.failed");
  }
  return text(`checks.roleStatus.${status}`);
}

export function useGateErrorText() {
  const text = useCollabText();
  return React.useCallback(
    (error: unknown) => {
      const code = collabErrorCode(error);
      if (code) {
        const specific = text(`checks.errors.${code}`);
        if (specific !== `checks.errors.${code}`) return specific;
        const generic = text(`errors.${code}`);
        if (generic !== `errors.${code}`) return generic;
      }
      if (error instanceof ApiError && error.status === 0) {
        return text("checks.errors.network");
      }
      if (error instanceof Error && error.message) return error.message;
      return text("checks.errors.generic");
    },
    [text],
  );
}
