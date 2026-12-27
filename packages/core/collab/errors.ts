import { CollabApiError } from "./client";

export type CollabErrorKind =
  | "unauthenticated"
  | "denied"
  | "human_required"
  | "not_found"
  | "rev_conflict"
  | "key_reused"
  | "baseline_required"
  | "invalid_field"
  | "invalid_edge"
  | "rate_limit"
  | "sync_unavailable"
  | "handover_locked"
  | "internal"
  | "unknown";

export function errorKind(error: unknown): CollabErrorKind {
  if (!(error instanceof CollabApiError)) return "unknown";
  switch (error.code) {
    case "UNAUTHENTICATED":
      return "unauthenticated";
    case "DENIED":
    case "ROLE_FORBIDDEN":
    case "ROLE_UNMAPPED":
    case "EVIDENCE_REQUIRED":
      return "denied";
    case "HUMAN_REQUIRED":
      return "human_required";
    case "NOT_FOUND":
    case "SCOPE_MISMATCH":
      return "not_found";
    case "REV_CONFLICT":
      return "rev_conflict";
    case "KEY_REUSED":
      return "key_reused";
    case "BASELINE_REQUIRED":
      return "baseline_required";
    case "INVALID_FIELD":
      return "invalid_field";
    case "INVALID_EDGE":
      return "invalid_edge";
    case "RATE_LIMIT":
      return "rate_limit";
    case "SYNC_UNAVAILABLE":
      return "sync_unavailable";
    case "HANDOVER_LOCKED":
    case "MERGE_REQUIRED":
    case "GATE_PENDING":
      return "handover_locked";
    default:
      return "internal";
  }
}

/** Translation key under the `collab` namespace for an error kind. */
export function errorMessageKey(kind: CollabErrorKind): string {
  return `errors.${kind}`;
}

/**
 * Whether the current actor may use an action. The contract lists allowed
 * actions per envelope/resource; an absent list means "unknown" and callers
 * should let the server decide rather than hiding the control.
 */
export function canAct(allowedActions: string[] | undefined, action: string): boolean {
  if (!allowedActions) return true;
  return allowedActions.includes(action);
}

/** Whether the actor is known to lack an action (hide or disable it). */
export function isActionDenied(allowedActions: string[] | undefined, action: string): boolean {
  return !!allowedActions && !allowedActions.includes(action);
}
