/**
 * Client-side view of the Collab v1 contract (docs/collab-v1-contract.md).
 *
 * The contract fixes the envelopes, error codes, permissions and request
 * summaries, but leaves the business payload of each resource to the owning
 * slice. The shapes below are the frontend's assumed projection of the
 * epic / solution / story tables; `schema.ts` normalizes aliases so a server
 * field-name change degrades instead of crashing (parseWithFallback).
 */

export interface CollabScope {
  kind: string;
  tenant_id?: string | null;
  workspace_id?: string | null;
  project_id?: string | null;
}

/** Query filters shared by every list endpoint (`scope_kind` defaults to tenant). */
export interface CollabScopeQuery {
  scope_kind?: string | null;
  tenant_id?: string | null;
  workspace_id?: string | null;
  project_id?: string | null;
  cursor?: string | null;
  limit?: number | null;
  /** Optional search text; empty lists every candidate in scope. */
  q?: string | null;
  /** Filter stories to a single iteration. */
  iteration_id?: string | null;
  /** Filter stories to a single release. */
  release_id?: string | null;
}

export interface ListStoriesParams extends CollabScopeQuery {
  epic?: string | null;
  type?: string | null;
  owner?: string | null;
  state?: string | null;
}

export type SolutionType = "product" | "tech";
export type StoryType = "user_story" | "enabler_story";

export interface Epic {
  id: string;
  rev: number;
  code: string | null;
  title: string;
  state: string;
  baselineId: string | null;
  requirementId: string | null;
  requirementTitle: string | null;
  ownerId: string | null;
  followers: string[];
  /** Completion percentage 0–100, or null when not reported. */
  progress: number | null;
  createdAt: string | null;
  updatedAt: string | null;
  archivedAt: string | null;
  /**
   * Actions allowed on this epic, or `null` when the payload did not carry
   * an allowed_actions list (list items). An explicit empty array denies all
   * writes and must not fall back to the role default.
   */
  allowedActions: string[] | null;
}

export interface SolutionVersion {
  id: string;
  rev: number;
  epicId: string;
  type: SolutionType;
  /** Version number / identifier within the epic + type. */
  no: string;
  tag: string;
  /** Change description (变更说明). */
  reason: string;
  fileId: string | null;
  fileName: string | null;
  fileContentType: string | null;
  fileSize: number | null;
  active: boolean;
  /** Server lifecycle state: `inactive`, `active`, or `archived`. */
  state: string | null;
  /**
   * True when the version is referenced by a story and is no longer the
   * current (active) version for its epic + type. The server marks it; the
   * client never re-pins or silently swaps it.
   */
  stale: boolean;
  staleReason: string | null;
  activatedBy: string | null;
  activatedAt: string | null;
  activationReason: string | null;
  archivedAt: string | null;
  createdBy: string | null;
  createdAt: string | null;
  /** See Epic.allowedActions: `null` means not supplied, `[]` denies all. */
  allowedActions: string[] | null;
}

export interface StorySummary {
  id: string;
  rev: number;
  epicId: string;
  type: StoryType;
  title: string;
  state: string;
  ownerType: string | null;
  ownerId: string | null;
  solutionRefs: string[];
  baselineId: string | null;
  stale: boolean;
  staleReason: string | null;
  progress: number | null;
  /** See Epic.allowedActions: `null` means not supplied, `[]` denies all. */
  allowedActions: string[] | null;
}

export interface AttachmentInfo {
  id: string;
  name: string;
  contentType: string | null;
  size: number | null;
}

export interface BaselineOption {
  id: string;
  no: string | null;
  requirementId: string | null;
  requirementTitle: string | null;
  state: string | null;
  confirmed: boolean;
}

export interface CollabList<T> {
  items: T[];
  nextCursor: string | null;
  traceId: string | null;
}

export interface CollabErrorInfo {
  code: string;
  message: string;
  field?: string;
  traceId?: string;
  retryable: boolean;
  status: number;
}

export interface CreateEpicInput {
  scope: CollabScope;
  title: string;
  baseline: string;
  owner?: string | null;
  followers?: string[];
}

export interface UpdateEpicInput {
  title?: string;
  owner?: string | null;
  followers?: string[];
}

export interface CreateSolutionInput {
  scope: CollabScope;
  epic: string;
  type: SolutionType;
  no: string;
  tag: string;
  reason: string;
  file?: string | null;
}

export interface ListSolutionsParams extends CollabScopeQuery {
  epic?: string | null;
  type?: SolutionType | null;
}

export const MAX_ATTACHMENT_BYTES = 50 * 1024 * 1024;
