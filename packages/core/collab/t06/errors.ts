import { ApiError, errorCode } from "../../api/errors";

/**
 * Collab contract v0.1 error codes (section 2.1) mapped to localization keys
 * in the `collab` i18n namespace. Views render a stable localized sentence
 * instead of the raw English server message; unknown codes fall back to the
 * generic message.
 */
export const COLLAB_ERROR_KEYS: Record<string, string> = {
  INVALID_FIELD: "errors.INVALID_FIELD",
  UNAUTHENTICATED: "errors.UNAUTHENTICATED",
  DENIED: "errors.DENIED",
  HUMAN_REQUIRED: "errors.DENIED",
  NOT_FOUND: "errors.NOT_FOUND",
  REV_CONFLICT: "errors.REV_CONFLICT",
  KEY_REUSED: "errors.KEY_REUSED",
  SCOPE_MISMATCH: "errors.SCOPE_MISMATCH",
  RATE_LIMIT: "errors.RATE_LIMIT",
  SYNC_UNAVAILABLE: "errors.SYNC_UNAVAILABLE",
  INTERNAL: "errors.generic",
};

export function collabErrorKey(code: string | undefined): string | undefined {
  return code ? COLLAB_ERROR_KEYS[code] : undefined;
}

/** A denied write: disable the action and refresh permissions. */
export function isCollabForbiddenError(error: unknown): boolean {
  const code = errorCode(error);
  if (code === "DENIED" || code === "HUMAN_REQUIRED") return true;
  return error instanceof ApiError && error.status === 403;
}

/** Network failure or `retryable: true` contract errors (429/503/500). */
export function isCollabRetryableError(error: unknown): boolean {
  // fetch() rejects with a TypeError when the connection fails or the
  // response is lost after the server may already have applied the write.
  if (error instanceof TypeError) return true;
  if (!(error instanceof ApiError)) return false;
  if (error.status === 0 || error.status >= 500 || error.status === 429) return true;
  const body = error.body;
  return !!body && typeof body === "object" && (body as { retryable?: unknown }).retryable === true;
}
