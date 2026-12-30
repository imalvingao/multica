/**
 * Contract types for the multi-level split flow (requirement → epic → story
 * → main issue). The fixed wire shape lives in the split.v1 contract; this
 * module is the frontend projection consumed by the split panel and cache.
 */

export const SPLIT_KINDS = ["epic", "story", "issue", "sub_issue"] as const;
export type SplitKind = (typeof SPLIT_KINDS)[number];

export const SPLIT_SOURCE_KINDS = ["requirement", "epic", "story"] as const;
export type SplitSourceKind = (typeof SPLIT_SOURCE_KINDS)[number];

export const SPLIT_BATCH_STATUSES = [
  "draft",
  "generating",
  "review",
  "failed",
  "committed",
  "cancelled",
] as const;

export const SPLIT_LIMITS = {
  maxNodes: 100,
  maxLayers: 4,
  maxBytes: 1024 * 1024,
} as const;

export const SPLIT_POLL_MIN_MS = 2000;
export const SPLIT_POLL_MAX_MS = 10000;

export const SPLIT_AGENT_TIMEOUT_MS = 120000;

export interface SplitScopeQuery {
  scope_kind?: string | null;
  tenant_id?: string | null;
  workspace_id?: string | null;
  project_id?: string | null;
  cursor?: string | null;
  limit?: number | null;
}

export interface SplitSource {
  kind: SplitSourceKind;
  id: string;
  rev?: number;
}

export interface SplitOwner {
  type: "user" | "agent" | "";
  id: string;
}

/** Editable candidate fields. `comment` is only sent when non-empty. */
export interface SplitFields {
  title: string;
  description: string;
  criteria: string[];
  type: string;
  priority: string;
  owner: SplitOwner | null;
  followers: string[];
  solution_refs: string[];
  custom: Record<string, unknown>;
  comment?: string;
}

export type SplitNodeOrigin = "ai" | "manual" | "prefill" | "human";

/** UI-only provenance markers, stripped before writing to the server. */
export interface SplitNodeMeta {
  origin?: SplitNodeOrigin;
  agent_id?: string | null;
  edited?: boolean;
  /** Set when an ancestor changed its parent field and this node needs review. */
  review_required?: boolean;
}

export interface SplitNode {
  local_id: string;
  parent_local_id: string | null;
  kind: SplitKind;
  reason: string;
  fields: SplitFields;
  meta?: SplitNodeMeta;
}

export interface SplitStepConfig {
  kind: SplitKind;
  agent_id: string | null;
  default_agent_id?: string | null;
  manual_allowed?: boolean;
}

export interface SplitAttempt {
  step: SplitKind | string;
  attempt: number;
  run_id?: string | null;
  status: string;
  error_code?: string | null;
}

export interface SplitViolation {
  local_id?: string;
  field?: string;
  code: string;
}

export interface SplitResultItem {
  local_id: string;
  kind: SplitKind | string;
  id: string;
  code?: string | null;
  parent_id?: string | null;
}

export interface SplitBatch {
  id: string;
  rev: number;
  status: string;
  source: SplitSource;
  snapshot_hash: string;
  steps: SplitStepConfig[];
  include_children: boolean;
  existing_primary_id?: string | null;
  baseline_id?: string | null;
  nodes: SplitNode[];
  attempts: SplitAttempt[];
  violations: SplitViolation[];
  tree_hash: string;
  result: SplitResultItem[] | null;
}

export interface SplitOptionStep {
  kind: SplitKind;
  default_agent_id: string | null;
  manual_allowed: boolean;
}

export interface SplitExistingItem {
  kind: SplitKind | string;
  id: string;
  title: string;
  code?: string | null;
  state?: string | null;
}

export interface SplitPrefill {
  fields: Partial<SplitFields>;
  custom?: Record<string, unknown>;
  unmapped_custom?: string[];
}

export interface SplitOptions {
  allowed: boolean;
  blockers: SplitViolation[];
  source_rev: number;
  baseline_id: string | null;
  snapshot_hash: string;
  policy_rev?: number | null;
  steps: SplitOptionStep[];
  prefill: SplitPrefill | null;
  existing: SplitExistingItem[];
}

export interface SplitTraceNode {
  kind: string;
  id: string;
  code: string | null;
  title: string | null;
  rev: number | null;
  status: string | null;
  url: string | null;
}

export interface SplitTraceEdge {
  from: string;
  to: string;
  type: string;
  primary: boolean;
}

export interface SplitProgress {
  value: string;
  updated_at: string | null;
  sync_status: string;
  event_id?: string | null;
}

export interface SplitTrace {
  nodes: SplitTraceNode[];
  edges: SplitTraceEdge[];
  progress: SplitProgress | null;
  next_cursor: string | null;
}

export interface SplitStatusMapping {
  story_to_epic: Record<string, string>;
  epic_to_requirement: Record<string, string>;
}

export interface SplitPolicyConfig {
  enabled: boolean;
  agents: {
    epic: string | null;
    story: string | null;
    issue: string | null;
  };
  story_to_epic: Record<string, string>;
  epic_to_requirement: Record<string, string>;
}

export interface SplitPolicyRecord {
  rev: number;
  config: SplitPolicyConfig;
}

export interface SplitRetryEventResult {
  event_id: string;
  status: string;
}

export interface SplitErrorInfo {
  code: string;
  message: string;
  field?: string;
  traceId?: string;
  retryable: boolean;
  status: number;
  existingId?: string;
}

export interface SplitCreateBatchInput {
  source: { kind: SplitSourceKind; id: string; rev: number };
  snapshot_hash: string;
  steps: Array<{ kind: SplitKind; agent_id: string | null }>;
  include_children: boolean;
  existing_primary_id?: string;
}

export interface SplitUpdateTreeInput {
  nodes: SplitNode[];
  steps: Array<Pick<SplitStepConfig, "kind" | "agent_id">>;
  include_children: boolean;
}

export interface SplitGenerateInput {
  step: SplitKind;
  retry_of?: number;
}

export interface SplitConfirmInput {
  tree_hash: string;
  snapshot_hash: string;
}

export interface SplitOptionsParams {
  sourceKind: SplitSourceKind;
  sourceId: string;
  existingPrimaryId?: string;
  scope?: SplitScopeQuery | null;
}

export interface SplitCreateBatchOptions {
  scope?: SplitScopeQuery | null;
  idempotencyKey?: string;
}

export interface SplitBatchWriteOptions {
  rev?: number | null;
  scope?: SplitScopeQuery | null;
  idempotencyKey?: string;
}

export interface SplitTraceParams {
  kind: string;
  id: string;
  cursor?: string | null;
  limit?: number | null;
  scope?: SplitScopeQuery | null;
}

export interface SplitClient {
  getOptions(params: SplitOptionsParams): Promise<SplitOptions>;
  createBatch(input: SplitCreateBatchInput, options?: SplitCreateBatchOptions): Promise<SplitBatch>;
  getBatch(id: string, options?: { scope?: SplitScopeQuery | null }): Promise<SplitBatch>;
  updateTree(id: string, input: SplitUpdateTreeInput, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  generate(id: string, input: SplitGenerateInput, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  cancel(id: string, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  confirm(id: string, input: SplitConfirmInput, options?: SplitBatchWriteOptions): Promise<SplitBatch>;
  getTrace(params: SplitTraceParams): Promise<SplitTrace>;
  getPolicy(templateId: string): Promise<SplitPolicyRecord>;
  putPolicy(
    templateId: string,
    config: SplitPolicyConfig,
    options?: { rev?: number | null; idempotencyKey?: string },
  ): Promise<SplitPolicyRecord>;
  retryEvent(eventId: string, options?: { idempotencyKey?: string }): Promise<SplitRetryEventResult>;
}

/** Options passed when a split entry point opens the shared side panel. */
export interface SplitPanelTarget {
  kind: SplitSourceKind;
  id: string;
  title?: string | null;
  code?: string | null;
  projectId?: string | null;
  baselineId?: string | null;
  existingPrimary?: { id: string; title?: string | null; code?: string | null } | null;
}
