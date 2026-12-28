"use client";

import { toCollabError } from "@multica/core/collab/t08";
import { useT } from "../../i18n";

/**
 * Maps a collab failure to a localized message. Error codes come from the
 * contract error catalog; unknown codes fall back to the server message or a
 * generic request failure.
 */
export function useCollabErrorMessage(): (err: unknown) => string {
  const { t } = useT("collab_t08");
  return (err: unknown) => {
    const info = toCollabError(err);
    switch (info.code) {
      case "REV_CONFLICT":
        return t(($) => $.errors.rev_conflict);
      case "KEY_REUSED":
        return t(($) => $.errors.key_reused);
      case "BASELINE_REQUIRED":
        return t(($) => $.errors.baseline_required);
      case "INVALID_EDGE":
      case "SOLUTION_REFERENCED":
        return t(($) => $.errors.invalid_edge);
      case "DENIED":
      case "ROLE_FORBIDDEN":
      case "ROLE_UNMAPPED":
        return t(($) => $.errors.denied);
      case "HUMAN_REQUIRED":
        return t(($) => $.errors.human_required);
      case "NOT_FOUND":
        return t(($) => $.errors.not_found);
      case "INVALID_FIELD":
        return t(($) => $.errors.invalid_field);
      default:
        return info.message || t(($) => $.errors.request_failed);
    }
  };
}

/** Whether a failure means the caller's view of the record is stale. */
export function isRevConflict(err: unknown): boolean {
  return toCollabError(err).code === "REV_CONFLICT";
}
