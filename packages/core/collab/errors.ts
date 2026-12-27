import { ApiError, errorCode } from "../api/errors";
import type { CollabErrorBody } from "./types";

/**
 * Collab-domain error codes surfaced by `/api/collab/v1` (contract §2.1).
 * These map 1:1 to the localized messages in the `collab.errors` namespace.
 */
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

export interface CollabErrorInfo {
  code: CollabErrorCode | "UNKNOWN";
  field?: string;
  retryable: boolean;
  status?: number;
  message?: string;
}

function asCollabBody(body: unknown): Partial<CollabErrorBody> | null {
  if (!body || typeof body !== "object") return null;
  const record = body as Record<string, unknown>;
  if (typeof record.code !== "string") return null;
  return {
    code: record.code,
    message: typeof record.message === "string" ? record.message : undefined,
    field: typeof record.field === "string" ? record.field : undefined,
    trace_id: typeof record.trace_id === "string" ? record.trace_id : undefined,
    retryable: typeof record.retryable === "boolean" ? record.retryable : undefined,
  };
}

export function isCollabErrorCode(value: string | undefined): value is CollabErrorCode {
  return !!value && (COLLAB_ERROR_CODES as readonly string[]).includes(value);
}

/** Reads the structured collab error (code / field / retryable) from any error. */
export function collabErrorInfo(err: unknown): CollabErrorInfo {
  const body = err instanceof ApiError ? asCollabBody(err.body) : asCollabBody((err as { body?: unknown })?.body);
  const rawCode = body?.code ?? errorCode(err);
  const code = isCollabErrorCode(rawCode) ? rawCode : "UNKNOWN";
  const retryable =
    body?.retryable ??
    (code === "RATE_LIMIT" || code === "SYNC_UNAVAILABLE" || code === "INTERNAL");
  return {
    code,
    ...(body?.field ? { field: body.field } : {}),
    retryable,
    ...(err instanceof ApiError ? { status: err.status } : {}),
    ...(body?.message ? { message: body.message } : err instanceof Error ? { message: err.message } : {}),
  };
}

/**
 * The i18n key (under the `collab` namespace) describing an error. Field-
 * specific cases are named so the UI can say *what* was rejected (e.g. a
 * locked scope change after sync).
 */
export function collabErrorKey(err: unknown): string {
  const info = collabErrorInfo(err);
  if (info.code === "INVALID_FIELD" && info.field === "scope") return "errors.scope_locked";
  if (info.code === "INVALID_FIELD" && info.field === "parent") return "errors.parent_invalid";
  if (info.code === "INVALID_FIELD" && info.field === "X-Tenant-ID") return "errors.tenant_selection";
  if (info.code === "INVALID_FIELD" && info.field) return "errors.invalid_field";
  if (info.code === "INVALID_FIELD") return "errors.invalid_field";
  if (info.code === "UNKNOWN") return "errors.unknown";
  return `errors.${info.code.toLowerCase()}`;
}

/** Whether the error means the object is absent *or* hidden (indistinguishable). */
export function isNotFoundOrHidden(err: unknown): boolean {
  const info = collabErrorInfo(err);
  return info.code === "NOT_FOUND";
}

export function isDenied(err: unknown): boolean {
  const info = collabErrorInfo(err);
  return info.code === "DENIED" || info.code === "HUMAN_REQUIRED";
}

export function isConflict(err: unknown): boolean {
  const info = collabErrorInfo(err);
  return info.code === "REV_CONFLICT" || info.code === "KEY_REUSED";
}
