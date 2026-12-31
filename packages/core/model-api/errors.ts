import { ApiError } from "../api/errors";
import { ModelApiErrorBodySchema } from "./schema";

/** Decoded failure of a model API request (`{code, reason, request_id, field?}`). */
export interface ModelApiErrorInfo {
  /** HTTP status, or 0 for a transport failure that never got a response. */
  status: number;
  code: string | null;
  reason: string | null;
  requestId: string | null;
  field: string | null;
  /** Revision conflict: the caller must refresh, compare and resubmit (§3.2 412). */
  conflict: boolean;
  /** The caller may not read or write this scope any more (403/404). */
  denied: boolean;
  /** Precondition missing/expired or request key refused (409/428). */
  retryableConflict: boolean;
  /** Upstream or transient service failure (429/502/503/504). */
  transient: boolean;
}

const TRANSIENT_CODES = new Set(["IN_PROGRESS", "UNAVAILABLE", "RATE_LIMITED"]);
const DENIED_CODES = new Set(["FORBIDDEN", "NOT_FOUND"]);
const CONFLICT_CODES = new Set(["REV_CONFLICT", "PRECONDITION_REQUIRED", "KEY_REUSED"]);

/**
 * Normalize any thrown error into the §3.2 failure envelope without trusting
 * the response body shape (older servers may omit fields).
 */
export function modelApiErrorInfo(error: unknown): ModelApiErrorInfo {
  if (!(error instanceof ApiError)) {
    return {
      status: 0,
      code: null,
      reason: null,
      requestId: null,
      field: null,
      conflict: false,
      denied: false,
      retryableConflict: false,
      transient: true,
    };
  }
  const parsed = ModelApiErrorBodySchema.safeParse(error.body);
  const body = parsed.success ? parsed.data : null;
  const code = body?.code && body.code.length > 0 ? body.code : null;
  const status = error.status;
  return {
    status,
    code,
    reason: body?.reason ?? null,
    requestId: body?.request_id ?? null,
    field: body?.field ?? null,
    conflict: status === 412 || code === "REV_CONFLICT",
    denied: status === 403 || status === 404 || (code !== null && DENIED_CODES.has(code)),
    retryableConflict: (code !== null && CONFLICT_CODES.has(code)) || status === 409 || status === 428,
    transient:
      status === 429 ||
      status === 502 ||
      status === 503 ||
      status === 504 ||
      (code !== null && TRANSIENT_CODES.has(code)),
  };
}
