import type { SplitViolation } from "./schema";

export type SplitBlockerFixKind = "review" | "handover" | "baseline" | "template";

const HIDDEN_BLOCKER_CODES = new Set(["FORBIDDEN", "NOT_FOUND", "ROLE_FORBIDDEN"]);

/**
 * Blockers that mean the caller cannot read or address the source. The entry
 * point hides completely on these instead of explaining the denial, so no
 * object id, title or server message leaks across a workspace or tenant.
 */
export function isHiddenSplitBlocker(blocker: Pick<SplitViolation, "code">): boolean {
  return HIDDEN_BLOCKER_CODES.has(blocker.code);
}

export function splitEligibilityHidden(
  blockers: readonly Pick<SplitViolation, "code">[],
): boolean {
  return blockers.some(isHiddenSplitBlocker);
}

/**
 * Where the user can fix a blocker. Only well-known server codes map to a
 * destination; unknown codes fall back to a generic reason without inventing
 * a link.
 */
export function splitBlockerFixKind(
  blocker: Pick<SplitViolation, "code" | "field">,
): SplitBlockerFixKind | null {
  switch (blocker.code) {
    case "NOT_RD_ALLOWED":
      return blocker.field === "template" ? "template" : "review";
    case "HANDOVER_PENDING":
      return "handover";
    case "BASELINE_REQUIRED":
    case "BASELINE_CHANGED":
      return "baseline";
    default:
      return null;
  }
}

/** Unique fix destinations for a blocker list, in a stable display order. */
export function splitBlockerFixKinds(
  blockers: readonly Pick<SplitViolation, "code" | "field">[],
): SplitBlockerFixKind[] {
  const found = new Set<SplitBlockerFixKind>();
  for (const blocker of blockers) {
    const fix = splitBlockerFixKind(blocker);
    if (fix) found.add(fix);
  }
  const order: SplitBlockerFixKind[] = ["review", "handover", "baseline", "template"];
  return order.filter((fix) => found.has(fix));
}
