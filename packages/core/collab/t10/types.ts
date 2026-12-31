/**
 * Shared types and constants for the collab v1 contract (`/api/collab/v1`).
 * Pure TypeScript with no runtime dependencies so both core and views can use
 * these values without pulling in schemas.
 */

export const COLLAB_API_BASE = "/api/collab/v1";

export type ScopeKind = "tenant" | "workspace" | "project";

export interface CollabScope {
  kind: ScopeKind;
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export const COLLAB_VIEWS = [
  "all",
  "participating",
  "created",
  "pending",
  "stale",
] as const;
export type CollabView = (typeof COLLAB_VIEWS)[number];

/** Default requirement states from contract section 5. Templates may override. */
export const DEFAULT_REQUIREMENT_STATES = [
  "draft",
  "clarifying",
  "reviewing",
  "to_baseline_confirm",
  "baselined",
  "handing_over",
  "in_development",
  "accepting",
  "done",
  "closed",
] as const;

/** States where a handover recipient is expected by default. */
export const HANDOVER_STATES: readonly string[] = [
  "handing_over",
  "in_development",
];

/** Attachment limits enforced by the contract and mirrored client-side. */
export const COLLAB_MAX_ATTACHMENT_BYTES = 50 * 1024 * 1024;

export const ATTACHMENT_TOO_LARGE = "too_large";
export const ATTACHMENT_SVG_FORBIDDEN = "svg_forbidden";
export type AttachmentValidationError =
  | typeof ATTACHMENT_TOO_LARGE
  | typeof ATTACHMENT_SVG_FORBIDDEN;

export interface Receiver {
  kind: "user" | "agent";
  id: string;
}

export interface RoleAssignmentInput {
  role: string;
  user?: string;
  users?: string[];
}

export interface CreateRequirementInput {
  scope: CollabScope;
  type: string;
  title: string;
  owner: string;
  priority: string;
  values: Record<string, unknown>;
  roles: RoleAssignmentInput[];
}

export interface TransitionInput {
  to: string;
  comment?: string;
  receivers?: Receiver[];
  values?: Record<string, unknown>;
}

export interface CreateNoteInput {
  kind: string;
  body: string;
  file_ref?: string | null;
}

export interface CreateReviewInput {
  result: string;
  opinion: string;
}

export interface ListRequirementsParams {
  scope: CollabScope;
  view?: CollabView;
  state?: string;
  type?: string;
  /** Optional search text; empty lists every candidate in scope. */
  q?: string;
  cursor?: string | null;
  limit?: number;
  handoverPending?: boolean;
}

export interface WriteOptions {
  /** Caller-supplied idempotency key; generated when omitted. */
  idempotencyKey?: string;
  signal?: AbortSignal;
  /** Explicit tenant hint; defaults to the scope tenant. */
  tenantId?: string | null;
}

export interface RequestOptions {
  signal?: AbortSignal;
  tenantId?: string | null;
}

/** Default review result choices offered by the workbench. */
export const REVIEW_RESULTS = ["passed", "returned", "rejected"] as const;
export type ReviewResult = (typeof REVIEW_RESULTS)[number];

/** Note kinds used by the clarification and comment surface. */
export const NOTE_KINDS = ["comment", "clarification"] as const;
export type NoteKind = (typeof NOTE_KINDS)[number];

/** Machine codes from contract section 2.1. */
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
