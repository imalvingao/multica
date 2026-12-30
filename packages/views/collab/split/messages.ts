import type { SplitErrorInfo, SplitViolation } from "@multica/core/collab/split";
import { toSplitError } from "@multica/core/collab/split";
import type { useT } from "../../i18n";

export type SplitTranslate = ReturnType<typeof useT<"collab_split">>["t"];

export function splitErrorInfo(err: unknown): SplitErrorInfo {
  return toSplitError(err);
}

/** Localized message for any split-flow error code, falling back to server text. */
export function splitErrorMessage(t: SplitTranslate, info: SplitErrorInfo): string {
  switch (info.code) {
    case "INVALID_FIELD":
      return t(($) => $.errors.invalidField);
    case "FORBIDDEN":
      return t(($) => $.errors.forbidden);
    case "NOT_FOUND":
      return t(($) => $.errors.notFound);
    case "BASELINE_CHANGED":
      return t(($) => $.errors.baselineChanged);
    case "HANDOVER_PENDING":
      return t(($) => $.errors.handoverPending);
    case "REV_CONFLICT":
      return t(($) => $.errors.revConflict);
    case "KEY_REUSED":
      return t(($) => $.errors.keyReused);
    case "ALREADY_LINKED":
      return t(($) => $.errors.alreadyLinked);
    case "BASELINE_REQUIRED":
      return t(($) => $.errors.baselineRequired);
    case "ROLE_UNMAPPED":
      return t(($) => $.errors.roleUnmapped);
    case "INVALID_TREE":
      return t(($) => $.errors.invalidTree);
    case "SOLUTION_REQUIRED":
      return t(($) => $.errors.solutionRequired);
    case "AGENT_TIMEOUT":
      return t(($) => $.errors.agentTimeout);
    case "AGENT_FAILED":
      return t(($) => $.errors.agentFailed);
    case "AGENT_INVALID_OUTPUT":
      return t(($) => $.errors.agentInvalidOutput);
    case "RATE_LIMITED":
      return t(($) => $.errors.rateLimited);
    case "PORT_UNAVAILABLE":
      return t(($) => $.errors.portUnavailable);
    case "NETWORK":
      return t(($) => $.errors.network);
    default:
      return info.message || t(($) => $.errors.generic);
  }
}

/** Localized reason shown when options reject the source or confirm is blocked. */
export function splitBlockerMessage(
  t: SplitTranslate,
  violation: Pick<SplitViolation, "code">,
): string {
  switch (violation.code) {
    case "BASELINE_REQUIRED":
      return t(($) => $.errors.baselineRequired);
    case "HANDOVER_PENDING":
      return t(($) => $.errors.handoverPending);
    case "SOLUTION_REQUIRED":
      return t(($) => $.errors.solutionRequired);
    case "ROLE_UNMAPPED":
      return t(($) => $.errors.roleUnmapped);
    case "BASELINE_CHANGED":
      return t(($) => $.errors.baselineChanged);
    case "FORBIDDEN":
      return t(($) => $.errors.forbidden);
    case "NOT_FOUND":
      return t(($) => $.errors.notFound);
    case "ALREADY_LINKED":
      return t(($) => $.errors.alreadyLinked);
    default:
      return violation.code;
  }
}

export function kindLabelKey(
  kind: string,
): "epic" | "story" | "issue" | "sub_issue" | "unknown" {
  if (kind === "epic" || kind === "story" || kind === "issue" || kind === "sub_issue") return kind;
  return "unknown";
}

/** Localized title for each layer. */
export function splitKindLabel(t: SplitTranslate, kind: string): string {
  return t(($) => $.steps.kind[kindLabelKey(kind)]);
}
