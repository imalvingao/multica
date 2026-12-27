import { ApiError, errorCode } from "../api/errors";

/**
 * Collab contract v0.1 error catalog (section 2.1) mapped onto the `collab`
 * i18n namespace. Unknown codes fall back to the generic sentence.
 */
export const COLLAB_NOTICE_ERROR_KEYS: Record<string, string> = {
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

export function collabNoticeErrorKey(code: string | undefined): string | undefined {
  return code ? COLLAB_NOTICE_ERROR_KEYS[code] : undefined;
}

/** Authorization failure: disable writes and ask the host to refresh permissions. */
export function isNoticeForbiddenError(error: unknown): boolean {
  const code = errorCode(error);
  if (code === "DENIED" || code === "HUMAN_REQUIRED") return true;
  return error instanceof ApiError && error.status === 403;
}

/** Optimistic concurrency conflict: reload the list and diff before retrying. */
export function isNoticeConflictError(error: unknown): boolean {
  if (errorCode(error) === "REV_CONFLICT") return true;
  return error instanceof ApiError && error.status === 409 && errorCode(error) !== "KEY_REUSED";
}

export function isNoticeRetryableError(error: unknown): boolean {
  if (!(error instanceof ApiError)) return error instanceof TypeError;
  if (error.status === 0 || error.status >= 500 || error.status === 429) return true;
  const body = error.body;
  return !!body && typeof body === "object" && (body as { retryable?: unknown }).retryable === true;
}
