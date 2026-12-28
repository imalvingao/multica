"use client";

import { errorBodyCode, errorBodyField } from "@multica/core/collab/t10";
import { ApiError } from "@multica/core/api";
import { useT } from "../i18n";

/**
 * Localized, user-facing messages for handover contract errors. Maps the
 * stable machine-readable `code` (and `field` where it narrows the message)
 * rather than echoing the server's English message.
 */
export function useHandoverErrorText(): (err: unknown) => string {
  const { t } = useT("handovers");
  return (err: unknown) => {
    if (err instanceof ApiError) {
      const code = errorBodyCode(err);
      const field = errorBodyField(err);
      switch (code) {
        case "INVALID_FIELD":
          if (field === "receivers") return t(($) => $.errors.invalid_receivers);
          if (field === "reason") return t(($) => $.errors.invalid_reason);
          if (field === "to_state") return t(($) => $.errors.invalid_to_state);
          if (field === "comment") return t(($) => $.errors.invalid_comment);
          return t(($) => $.errors.invalid_field);
        case "UNAUTHENTICATED":
          return t(($) => $.errors.unauthenticated);
        case "DENIED":
          return t(($) => $.errors.denied);
        case "HUMAN_REQUIRED":
          return t(($) => $.errors.human_required);
        case "NOT_FOUND":
          return t(($) => $.errors.not_found);
        case "REV_CONFLICT":
          return t(($) => $.errors.rev_conflict);
        case "KEY_REUSED":
          return t(($) => $.errors.key_reused);
        case "HANDOVER_LOCKED":
          return t(($) => $.errors.handover_locked);
        case "INVALID_EDGE":
          return t(($) => $.errors.invalid_edge);
        case "SCOPE_MISMATCH":
          return t(($) => $.errors.scope_mismatch);
        case "ROLE_UNMAPPED":
          return t(($) => $.errors.role_unmapped);
        case "ROLE_FORBIDDEN":
          return t(($) => $.errors.role_forbidden);
        case "EVIDENCE_REQUIRED":
          return t(($) => $.errors.evidence_required);
        case "RATE_LIMIT":
          return t(($) => $.errors.rate_limit);
        case "SYNC_UNAVAILABLE":
          return t(($) => $.errors.sync_unavailable);
        case "INTERNAL":
          return t(($) => $.errors.internal);
        default:
          break;
      }
      if (err.status === 0) return t(($) => $.errors.network);
      return t(($) => $.errors.unknown);
    }
    if (err instanceof TypeError) return t(($) => $.errors.network);
    return t(($) => $.errors.unknown);
  };
}

export function isApiErrorCode(err: unknown, code: string): boolean {
  return errorBodyCode(err) === code;
}

export function isApiErrorStatus(err: unknown, status: number): boolean {
  return err instanceof ApiError && err.status === status;
}

export function isForbiddenError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return false;
  if (err.status === 403) return true;
  const code = errorBodyCode(err);
  return code === "DENIED" || code === "ROLE_FORBIDDEN" || code === "ROLE_UNMAPPED";
}

export function isNotFoundError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 404 || errorBodyCode(err) === "NOT_FOUND");
}
