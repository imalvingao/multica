import { ApiError } from "../../api/errors";
import { parseCollabErrorEnvelope } from "./schema";

export const COLLAB_ERROR_CODES = [
  "INVALID_FIELD",
  "UNAUTHENTICATED",
  "DENIED",
  "HUMAN_REQUIRED",
  "NOT_FOUND",
  "REV_CONFLICT",
  "KEY_REUSED",
  "HANDOVER_LOCKED",
  "BASELINE_REQUIRED",
  "MERGE_REQUIRED",
  "GATE_PENDING",
  "INVALID_EDGE",
  "SCOPE_MISMATCH",
  "ROLE_UNMAPPED",
  "ROLE_FORBIDDEN",
  "EVIDENCE_REQUIRED",
  "RATE_LIMIT",
  "SYNC_UNAVAILABLE",
  "INTERNAL",
] as const;

export type CollabErrorCode = (typeof COLLAB_ERROR_CODES)[number];

const COLLAB_ERROR_CODE_SET = new Set<string>(COLLAB_ERROR_CODES);

const STATUS_FALLBACK_CODES: Record<number, string> = {
  400: "INVALID_FIELD",
  401: "UNAUTHENTICATED",
  403: "DENIED",
  404: "NOT_FOUND",
  409: "REV_CONFLICT",
  429: "RATE_LIMIT",
  500: "INTERNAL",
  503: "SYNC_UNAVAILABLE",
};

const RETRYABLE_CODES = new Set<string>(["RATE_LIMIT", "SYNC_UNAVAILABLE", "INTERNAL"]);

export interface CollabErrorInfo {
  code: string | null;
  message: string | null;
  field: string | null;
  traceId: string | null;
  retryable: boolean;
  status: number | null;
}

export function collabErrorKey(code: string | null | undefined): string {
  if (code && COLLAB_ERROR_CODE_SET.has(code)) return `errors.${code}`;
  return "errors.UNKNOWN";
}

/** Extracts structured collab error details from an ApiError (or any thrown value). */
export function collabErrorInfo(error: unknown): CollabErrorInfo {
  if (error instanceof ApiError) {
    const envelope = parseCollabErrorEnvelope(error.body);
    const code = envelope?.code || STATUS_FALLBACK_CODES[error.status] || null;
    return {
      code,
      message: envelope?.message || error.message || null,
      field: envelope?.field ?? null,
      traceId: envelope?.trace_id ?? null,
      retryable: envelope?.retryable ?? (code ? RETRYABLE_CODES.has(code) : false),
      status: error.status,
    };
  }
  if (error instanceof Error) {
    return {
      code: null,
      message: error.message || null,
      field: null,
      traceId: null,
      retryable: false,
      status: null,
    };
  }
  return {
    code: null,
    message: error == null ? null : String(error),
    field: null,
    traceId: null,
    retryable: false,
    status: null,
  };
}

export function collabErrorCode(error: unknown): string | null {
  return collabErrorInfo(error).code;
}

export function isCollabPermissionError(error: unknown): boolean {
  const info = collabErrorInfo(error);
  return info.status === 403 || info.code === "DENIED" || info.code === "HUMAN_REQUIRED" || info.code === "UNAUTHENTICATED";
}

export function isCollabConflictError(error: unknown): boolean {
  const info = collabErrorInfo(error);
  return info.status === 409 || info.code === "REV_CONFLICT" || info.code === "KEY_REUSED";
}

export function isCollabNotFoundError(error: unknown): boolean {
  const info = collabErrorInfo(error);
  return info.status === 404 || info.code === "NOT_FOUND";
}

export function isCollabRoleBlockedError(error: unknown): boolean {
  const info = collabErrorInfo(error);
  return info.code === "ROLE_UNMAPPED" || info.code === "ROLE_FORBIDDEN";
}

export function isCollabRoleUnmappedCode(code: string | null | undefined): boolean {
  return (code ?? "").toUpperCase() === "ROLE_UNMAPPED";
}

export function isCollabRoleForbiddenCode(code: string | null | undefined): boolean {
  return (code ?? "").toUpperCase() === "ROLE_FORBIDDEN";
}

export function isCollabScopeMismatchError(error: unknown): boolean {
  const info = collabErrorInfo(error);
  return info.code === "SCOPE_MISMATCH" || info.code === "INVALID_FIELD";
}
