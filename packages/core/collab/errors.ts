import { ApiError, errorCode } from "../api/errors";
import {
  COLLAB_ERROR_CODES,
  type CollabErrorCode,
} from "./types";

/**
 * Collab v1 error codes mapped to keys in the `collab` i18n namespace.
 * Views render a stable localized sentence from the code instead of the
 * server's English message; unknown codes fall back to the message.
 */
export const COLLAB_ERROR_KEYS: Record<CollabErrorCode, string> = {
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

export interface CollabErrorInfo {
  code?: string;
  message?: string;
  field?: string;
  traceId?: string;
  retryable: boolean;
  status?: number;
}

const COLLAB_CODE_SET = new Set<string>(COLLAB_ERROR_CODES);

function readString(obj: Record<string, unknown>, key: string): string | undefined {
  const value = obj[key];
  return typeof value === "string" && value.length > 0 ? value : undefined;
}

/** Extract the contract error envelope fields from any thrown error. */
export function collabErrorInfo(error: unknown): CollabErrorInfo {
  const status = error instanceof ApiError ? error.status : undefined;
  const body =
    error instanceof ApiError && error.body && typeof error.body === "object"
      ? (error.body as Record<string, unknown>)
      : null;
  const code = errorCode(error) ?? undefined;
  const message =
    readString(body ?? {}, "message") ??
    (error instanceof Error ? error.message : undefined);
  const field = readString(body ?? {}, "field");
  const traceId = readString(body ?? {}, "trace_id");
  const retryable =
    typeof body?.retryable === "boolean"
      ? body.retryable
      : code === "RATE_LIMIT" ||
        code === "SYNC_UNAVAILABLE" ||
        code === "INTERNAL" ||
        status === 429 ||
        status === 503 ||
        status === 500 ||
        status === 0;
  return {
    code,
    message,
    field,
    traceId,
    retryable,
    status,
  };
}

export function isCollabErrorCode(error: unknown, ...codes: string[]): boolean {
  const code = errorCode(error);
  return !!code && codes.includes(code);
}

export function isCollabNotFound(error: unknown): boolean {
  if (isCollabErrorCode(error, "NOT_FOUND")) return true;
  // A route that is not mounted yet (for example the event timeline before
  // its serving slice lands) answers with a plain HTTP 404 rather than the
  // JSON error envelope, so treat a bare 404 as not found too.
  return error instanceof ApiError && error.status === 404;
}

export function isCollabDenied(error: unknown): boolean {
  return isCollabErrorCode(error, "DENIED", "HUMAN_REQUIRED");
}

export function isCollabConflict(error: unknown): boolean {
  return isCollabErrorCode(error, "REV_CONFLICT");
}

export function isCollabRetryable(error: unknown): boolean {
  return collabErrorInfo(error).retryable;
}

function looksLikeDuplicateTitle(field: string | undefined, message: string | undefined): boolean {
  if (field !== "title" || !message) return false;
  return /duplicate|already\s+exists?|exists|unique|重名|已存在|重复/i.test(message);
}

/**
 * i18n key (relative to the `collab` namespace) for an error. Returns
 * `errors.duplicateTitle` when the server reports a title collision through
 * `INVALID_FIELD` with `field=title`, so in-scope duplicate titles get a
 * dedicated prompt.
 */
export function collabErrorKey(
  code: string | undefined,
  field?: string,
  message?: string,
): string | undefined {
  if (!code) return undefined;
  if (code === "INVALID_FIELD" && looksLikeDuplicateTitle(field, message)) {
    return "errors.duplicateTitle";
  }
  if (COLLAB_CODE_SET.has(code)) return COLLAB_ERROR_KEYS[code as CollabErrorCode];
  return undefined;
}
