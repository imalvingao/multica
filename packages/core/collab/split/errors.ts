import { ApiError, errorCode } from "../../api/errors";

/**
 * split.v1 machine error codes (ARC-MUL-372 §3.3) mapped to localization keys
 * in the `collab_split` i18n namespace.
 */
export const SPLIT_ERROR_CODES = [
  "INVALID_FIELD",
  "UNAUTHENTICATED",
  "FORBIDDEN",
  "NOT_FOUND",
  "BASELINE_CHANGED",
  "HANDOVER_PENDING",
  "REV_CONFLICT",
  "KEY_REUSED",
  "ALREADY_LINKED",
  "BASELINE_REQUIRED",
  "ROLE_UNMAPPED",
  "INVALID_TREE",
  "SOLUTION_REQUIRED",
  "RATE_LIMITED",
  "PORT_UNAVAILABLE",
  "SPLIT_LLM_UNAVAILABLE",
] as const;
export type SplitErrorCode = (typeof SPLIT_ERROR_CODES)[number];

export const SPLIT_ERROR_KEYS: Record<string, string> = {
  INVALID_FIELD: "errors.INVALID_FIELD",
  UNAUTHENTICATED: "errors.UNAUTHENTICATED",
  FORBIDDEN: "errors.FORBIDDEN",
  NOT_FOUND: "errors.NOT_FOUND",
  BASELINE_CHANGED: "errors.BASELINE_CHANGED",
  HANDOVER_PENDING: "errors.HANDOVER_PENDING",
  REV_CONFLICT: "errors.REV_CONFLICT",
  KEY_REUSED: "errors.KEY_REUSED",
  ALREADY_LINKED: "errors.ALREADY_LINKED",
  BASELINE_REQUIRED: "errors.BASELINE_REQUIRED",
  ROLE_UNMAPPED: "errors.ROLE_UNMAPPED",
  INVALID_TREE: "errors.INVALID_TREE",
  SOLUTION_REQUIRED: "errors.SOLUTION_REQUIRED",
  RATE_LIMITED: "errors.RATE_LIMITED",
  PORT_UNAVAILABLE: "errors.PORT_UNAVAILABLE",
  SPLIT_LLM_UNAVAILABLE: "errors.SPLIT_LLM_UNAVAILABLE",
  NETWORK: "errors.NETWORK",
};

export function normalizeSplitErrorCode(code: string | undefined): string | undefined {
  if (!code) return undefined;
  const normalized = code.trim().toUpperCase();
  return normalized.length > 0 ? normalized : undefined;
}

export function splitErrorCode(error: unknown): string | undefined {
  return normalizeSplitErrorCode(errorCode(error));
}

export function splitErrorKey(code: string | undefined): string | undefined {
  const normalized = normalizeSplitErrorCode(code);
  return normalized ? SPLIT_ERROR_KEYS[normalized] : undefined;
}

/** Network failure (fetch threw, status 0) — distinct from a server rejection. */
export function isSplitOfflineError(error: unknown): boolean {
  if (error instanceof ApiError && error.status === 0) return true;
  if (typeof error === "object" && error !== null && "status" in error) {
    const status = (error as { status?: unknown }).status;
    if (status === 0) return true;
  }
  return false;
}

/** 429 / 503 / network — retry the same idempotency key after backoff (§3.3). */
export function isSplitRetryableError(error: unknown): boolean {
  if (isSplitOfflineError(error)) return true;
  const code = splitErrorCode(error);
  // Fail-closed external configuration is not transient; retrying the write
  // would replay the same rejection. Surface it so configuration can be fixed.
  if (code === "SPLIT_LLM_UNAVAILABLE") return false;
  if (code === "RATE_LIMITED" || code === "PORT_UNAVAILABLE") return true;
  if (error instanceof ApiError && (error.status === 429 || error.status === 503)) return true;
  return false;
}

export function isSplitRateLimitedError(error: unknown): boolean {
  if (splitErrorCode(error) === "RATE_LIMITED") return true;
  return error instanceof ApiError && error.status === 429;
}

export function isSplitConflictError(error: unknown): boolean {
  const code = splitErrorCode(error);
  if (
    code === "BASELINE_CHANGED" ||
    code === "REV_CONFLICT" ||
    code === "KEY_REUSED" ||
    code === "ALREADY_LINKED"
  ) {
    return true;
  }
  return error instanceof ApiError && error.status === 409;
}

export function isSplitTreeError(error: unknown): boolean {
  return splitErrorCode(error) === "INVALID_TREE";
}

/** Exponential backoff for 429/503 retries, capped at 10s. */
export function splitRetryDelayMs(error: unknown, attempt = 0): number {
  const retryAfter =
    error instanceof ApiError && typeof error.retryAfterMs === "number"
      ? error.retryAfterMs
      : undefined;
  const base = Math.min(2000 * Math.pow(2, Math.max(0, attempt)), 10_000);
  if (retryAfter === undefined) return base;
  return Math.min(Math.max(retryAfter, 250), 10_000);
}

const SPLIT_RETRYABLE_CODES = new Set([
  "AGENT_TIMEOUT",
  "AGENT_FAILED",
  "AGENT_INVALID_OUTPUT",
  "RATE_LIMITED",
  "PORT_UNAVAILABLE",
]);

/** Typed split error wrapping the contract error envelope. */
export class SplitError extends Error {
  readonly info: import("./schema").SplitErrorInfo;
  constructor(info: import("./schema").SplitErrorInfo) {
    super(info.message);
    this.name = "SplitError";
    this.info = info;
  }
}

/** Map any thrown value onto the split.v1 error envelope shape. */
export function toSplitError(err: unknown): import("./schema").SplitErrorInfo {
  if (err instanceof SplitError) return err.info;
  if (err instanceof ApiError) {
    const body =
      err.body && typeof err.body === "object"
        ? (err.body as Record<string, unknown>)
        : {};
    const code =
      typeof body.code === "string" && body.code
        ? body.code
        : `HTTP_${err.status}`;
    const message =
      typeof body.message === "string" && body.message
        ? body.message
        : err.message;
    const field = typeof body.field === "string" && body.field ? body.field : undefined;
    const traceId =
      typeof body.trace_id === "string" && body.trace_id ? body.trace_id : undefined;
    const existingId =
      typeof body.existing_id === "string" && body.existing_id
        ? body.existing_id
        : typeof body.existing_issue_id === "string" && body.existing_issue_id
          ? body.existing_issue_id
          : typeof body.issue_id === "string" && body.issue_id
            ? body.issue_id
            : undefined;
    const retryable =
      typeof body.retryable === "boolean"
        ? body.retryable
        : SPLIT_RETRYABLE_CODES.has(code) || err.status >= 500 || err.status === 429;
    return {
      code,
      message,
      ...(field ? { field } : {}),
      ...(traceId ? { traceId } : {}),
      ...(existingId ? { existingId } : {}),
      retryable,
      status: err.status,
    };
  }
  if (err instanceof Error) {
    return { code: "NETWORK", message: err.message, retryable: true, status: 0 };
  }
  return { code: "NETWORK", message: String(err), retryable: true, status: 0 };
}
