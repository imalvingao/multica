/**
 * Collaboration domain (collab v0.1) client types for the demand-side
 * iteration and release master data. Mirrors `docs/collab-v1-contract.md`
 * sections 1, 2, 5, 6.3 and 9.
 */

export const COLLAB_SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type CollabScopeKind = (typeof COLLAB_SCOPE_KINDS)[number];

export interface CollabScope {
  kind: CollabScopeKind;
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export const ITERATION_STATUSES = ["plan", "in_progress", "completed", "cancelled"] as const;
export type IterationStatus = (typeof ITERATION_STATUSES)[number];

export const RELEASE_KINDS = ["major", "patch", "temp"] as const;
export type ReleaseKind = (typeof RELEASE_KINDS)[number];

export const RELEASE_STATUSES = [
  "plan",
  "in_development",
  "pending_publish",
  "published",
  "closed",
  "cancelled",
] as const;
export type ReleaseStatus = (typeof RELEASE_STATUSES)[number];

export const RELEASE_CONTENT_KINDS = ["baseline", "change", "story", "fix", "iteration"] as const;
export type ReleaseContentKind = (typeof RELEASE_CONTENT_KINDS)[number];

export interface ReleaseContentRef {
  kind: ReleaseContentKind;
  id: string;
}

export const SYNC_STATUSES = ["pending", "success", "failed", "skipped_stale"] as const;
export type SyncStatus = (typeof SYNC_STATUSES)[number];

/** Master data source is always the demand-management side. */
export type CollabSource = "demand";

export interface CollabEnvelope<T> {
  data: T;
  allowed_actions: string[];
  trace_id: string;
}

export interface CollabListPage<T> {
  items: T[];
  next_cursor: string | null;
  trace_id?: string;
}

export interface Iteration {
  id: string;
  scope: CollabScope;
  rev: number;
  name: string;
  start_at: string;
  end_at: string;
  state: IterationStatus;
  source_version: number;
  sync_status: SyncStatus;
  sync_event_id: string | null;
  synced_at: string | null;
  source: CollabSource;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface Release {
  id: string;
  scope: CollabScope;
  rev: number;
  number: string;
  kind: ReleaseKind;
  parent: string | null;
  main: string;
  target: string;
  must_merge: boolean;
  content: ReleaseContentRef[];
  state: ReleaseStatus;
  published_at: string | null;
  closed_at: string | null;
  source_version: number;
  sync_status: SyncStatus;
  sync_event_id: string | null;
  synced_at: string | null;
  source: CollabSource;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface IterationCreateInput {
  scope: CollabScope;
  name: string;
  start_at: string;
  end_at?: string;
}

export interface IterationUpdateInput {
  name?: string;
  start_at?: string;
  end_at?: string;
  /** Target new scope (contract §6.3); locked after sync. */
  scope?: CollabScope;
}

export interface IterationTransitionInput {
  to: IterationStatus;
  /** Required when leaving `completed` or `cancelled` for a different state. */
  reason?: string;
}

export interface ReleaseCreateInput {
  scope: CollabScope;
  number: string;
  kind: ReleaseKind;
  parent?: string;
  main: string;
  target: string;
  must_merge?: boolean;
  content: ReleaseContentRef[];
}

export interface ReleaseUpdateInput {
  number?: string;
  parent?: string;
  main?: string;
  target?: string;
  must_merge?: boolean;
  content?: ReleaseContentRef[];
  /** Target new scope (contract §6.3); locked after sync. */
  scope?: CollabScope;
}

export interface ReleaseTransitionInput {
  to: ReleaseStatus;
  reason?: string;
}

export interface CollabListParams {
  scope: CollabScope;
  state?: string;
  cursor?: string;
  limit?: number;
}

/** Error envelope returned by `/api/collab/v1` (contract §2). */
export interface CollabErrorBody {
  code: string;
  message: string;
  field?: string;
  trace_id?: string;
  retryable?: boolean;
}

export const ITERATION_NAME_MIN = 1;
export const ITERATION_NAME_MAX = 200;
export const RELEASE_NUMBER_MIN = 1;
export const RELEASE_NUMBER_MAX = 64;
export const BRANCH_NAME_MIN = 1;
export const BRANCH_NAME_MAX = 255;
export const DEFAULT_ITERATION_WEEKS = 3;
export const DEFAULT_ITERATION_DAYS = DEFAULT_ITERATION_WEEKS * 7;
