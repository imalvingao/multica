import type {
  SplitBlockerFixKind,
  SplitErrorInfo,
  SplitViolation,
} from "@multica/core/collab/split";
import { toSplitError } from "@multica/core/collab/split";
import type { SplitTranslate } from "./labels";

export type { SplitTranslate };

export function splitErrorInfo(err: unknown): SplitErrorInfo {
  return toSplitError(err);
}

/**
 * Localized reason shown when options reject the source. Unknown codes map to
 * a generic sentence instead of echoing raw server text or object details.
 */
export function splitBlockerMessage(
  t: SplitTranslate,
  violation: Pick<SplitViolation, "code" | "field">,
): string {
  switch (violation.code) {
    case "ARCHIVED":
      return t(($) => $.blocker.archived);
    case "BASELINE_REQUIRED":
      return t(($) => $.blocker.baselineRequired);
    case "BASELINE_CHANGED":
      return t(($) => $.blocker.baselineChanged);
    case "HANDOVER_PENDING":
      return t(($) => $.blocker.handoverPending);
    case "REVIEW_PENDING":
      return t(($) => $.blocker.REVIEW_PENDING);
    case "NOT_RD_ALLOWED":
      return violation.field === "template"
        ? t(($) => $.blocker.notRdAllowedTemplate)
        : t(($) => $.blocker.notRdAllowedState);
    case "ROLE_UNMAPPED":
      return t(($) => $.blocker.roleUnmapped);
    case "SOLUTION_REQUIRED":
      return t(($) => $.blocker.solutionRequired);
    case "ALREADY_LINKED":
      return t(($) => $.blocker.alreadyLinked);
    case "NO_ELIGIBLE_PROFILE":
      return t(($) => $.blocker.NO_ELIGIBLE_PROFILE);
    default:
      return t(($) => $.blocker.generic);
  }
}

export function splitGenericBlockerMessage(t: SplitTranslate): string {
  return t(($) => $.blocker.generic);
}

export function splitFixLabel(t: SplitTranslate, fix: SplitBlockerFixKind): string {
  switch (fix) {
    case "review":
      return t(($) => $.fix.review);
    case "handover":
      return t(($) => $.fix.handover);
    case "baseline":
      return t(($) => $.fix.baseline);
    case "template":
      return t(($) => $.fix.template);
  }
}
