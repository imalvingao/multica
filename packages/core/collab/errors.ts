import { ApiError, errorCode } from "../api/errors";

/**
 * Machine error codes from the collab v1 contract §4.4 mapped to localization
 * keys in the `collab` i18n namespace.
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
};

export function normalizeCollabErrorCode(code: string | undefined): string | undefined {
  if (!code) return undefined;
  return code.trim().toUpperCase();
}

export function collabErrorKey(code: string | undefined): string | undefined {
  const normalized = normalizeCollabErrorCode(code);
  return normalized ? COLLAB_ERROR_KEYS[normalized] : undefined;
}

export function collabErrorCode(error: unknown): string | undefined {
  return normalizeCollabErrorCode(errorCode(error));
}

export function isCollabDeniedError(error: unknown): boolean {
  if (error instanceof ApiError && (error.status === 403 || error.status === 401)) return true;
  const code = collabErrorCode(error);
  return code === "DENIED" || code === "HUMAN_REQUIRED" || code === "UNAUTHENTICATED";
}

export function isCollabRevConflictError(error: unknown): boolean {
  if (error instanceof ApiError && error.status === 409) {
    const code = collabErrorCode(error);
    if (!code) return true;
  }
  return collabErrorCode(error) === "REV_CONFLICT";
}

export function isCollabNotFoundError(error: unknown): boolean {
  return (error instanceof ApiError && error.status === 404) || collabErrorCode(error) === "NOT_FOUND";
}
