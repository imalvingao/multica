import { errorCode } from "../api/errors";

/**
 * Collaboration contract v0.1 §2.1 error codes mapped to localization keys in
 * the `collab` i18n namespace.
 */
export const COLLAB_ERROR_KEYS: Record<string, string> = {
  INVALID_FIELD: "errors.INVALID_FIELD",
  UNAUTHENTICATED: "errors.UNAUTHENTICATED",
  DENIED: "errors.DENIED",
  HUMAN_REQUIRED: "errors.HUMAN_REQUIRED",
  NOT_FOUND: "errors.NOT_FOUND",
  REV_CONFLICT: "errors.REV_CONFLICT",
  KEY_REUSED: "errors.KEY_REUSED",
  HANDOVER_LOCKED: "errors.HANDOVER_LOCKED",
  BASELINE_REQUIRED: "errors.BASELINE_REQUIRED",
  MERGE_REQUIRED: "errors.MERGE_REQUIRED",
  GATE_PENDING: "errors.GATE_PENDING",
  INVALID_EDGE: "errors.INVALID_EDGE",
  SCOPE_MISMATCH: "errors.SCOPE_MISMATCH",
  ROLE_UNMAPPED: "errors.ROLE_UNMAPPED",
  ROLE_FORBIDDEN: "errors.ROLE_FORBIDDEN",
  EVIDENCE_REQUIRED: "errors.EVIDENCE_REQUIRED",
  RATE_LIMIT: "errors.RATE_LIMIT",
  SYNC_UNAVAILABLE: "errors.SYNC_UNAVAILABLE",
  INTERNAL: "errors.INTERNAL",
};

export function collabErrorKey(code: string | undefined): string | undefined {
  return code ? COLLAB_ERROR_KEYS[code] : undefined;
}

export function isRevisionConflict(error: unknown): boolean {
  return errorCode(error) === "REV_CONFLICT";
}

export function isPermissionError(error: unknown): boolean {
  const code = errorCode(error);
  return code === "DENIED" || code === "HUMAN_REQUIRED" || code === "ROLE_FORBIDDEN";
}

export function isNotFoundError(error: unknown): boolean {
  return errorCode(error) === "NOT_FOUND";
}
