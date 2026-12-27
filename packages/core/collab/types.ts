// Shared types for the collaboration (demand management) API v0.1 frontend
// module. Shapes follow the contract in docs/collab-v1-contract.md. Schemas in
// ./schema.ts are deliberately lenient so a newer backend cannot white-screen
// the UI.

export type CollabScopeKind = "tenant" | "workspace" | "project";

export interface CollabScope {
  kind: CollabScopeKind;
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export type ProofType = "file" | "link" | "text" | "commit" | "pr" | "test" | "run";

export interface Proof {
  type: ProofType;
  ref: string;
  note?: string;
}

export type CollabErrorCode =
  | "INVALID_FIELD"
  | "UNAUTHENTICATED"
  | "DENIED"
  | "HUMAN_REQUIRED"
  | "NOT_FOUND"
  | "REV_CONFLICT"
  | "KEY_REUSED"
  | "HANDOVER_LOCKED"
  | "BASELINE_REQUIRED"
  | "MERGE_REQUIRED"
  | "GATE_PENDING"
  | "INVALID_EDGE"
  | "SCOPE_MISMATCH"
  | "ROLE_UNMAPPED"
  | "ROLE_FORBIDDEN"
  | "EVIDENCE_REQUIRED"
  | "RATE_LIMIT"
  | "SYNC_UNAVAILABLE"
  | "INTERNAL";

export interface RoleAssignment {
  role: string;
  assignee: string;
}

export interface HandoverTarget {
  project_id?: string;
  scope?: string;
}

/**
 * Frozen baseline snapshot. The contract (§6/§10) fixes the required content:
 * objective, scope boundary, acceptance criteria, priority, constraints,
 * related roles, dependencies and risks, expected time and handover target.
 */
export interface BaselineSnapshot {
  title: string;
  objective: string;
  scope_boundary: string;
  acceptance_criteria: string[];
  priority: string;
  constraints: string[];
  roles: RoleAssignment[];
  dependencies_risks: string[];
  expected_at: string;
  handover_target: HandoverTarget;
}

export type BaselineStatus = "draft" | "confirmed" | "superseded";

export interface Baseline {
  id: string;
  requirement_id: string;
  requirement_title?: string;
  no: number;
  status: BaselineStatus;
  snapshot: BaselineSnapshot;
  /** Handover target state recorded in the baseline. */
  target: string;
  proof?: Proof | null;
  confirmed_by?: string | null;
  confirmed_by_name?: string | null;
  confirmed_at?: string | null;
  source_change_id?: string | null;
  supersedes_baseline_id?: string | null;
  superseded_by_baseline_id?: string | null;
  event_id?: string | null;
  sync_status?: string | null;
  scope?: CollabScope;
  rev: number;
  created_by?: string;
  created_by_name?: string;
  created_at: string;
  updated_at: string;
  allowed_actions?: string[];
}

export interface BaselineConfirmResult {
  baseline_id: string;
  requirement_id: string;
  no: number;
  target: string;
  event_id: string;
  confirmed_at: string;
  allowed_actions?: string[];
}

export type ReviewResultInput = "passed" | "changes_requested" | "rejected";
/** Read-side result: tolerate historical or template-defined values. */
export type ReviewResult = ReviewResultInput | string;

export interface ReviewRecord {
  id: string;
  requirement_id: string;
  result: ReviewResult;
  opinion: string;
  reviewer_id?: string;
  reviewer_name?: string;
  created_at: string;
  rev?: number;
  scope?: CollabScope;
  allowed_actions?: string[];
}

export type ChangeStatus =
  | "draft"
  | "assessing"
  | "pending"
  | "confirmed"
  | "rejected"
  | "merged"
  | "suspended"
  | "closed"
  | string;

export type BaselineFieldKey =
  | "objective"
  | "scope_boundary"
  | "acceptance_criteria"
  | "priority"
  | "constraints"
  | "roles"
  | "dependencies_risks"
  | "expected_at"
  | "handover_target";

export interface ChangeDeltaField {
  field: BaselineFieldKey;
  before?: string;
  after: string;
}

/**
 * Change content. The contract names the request field `delta` but does not
 * pin its inner shape yet; the UI sends `{summary, fields}` so the impact can
 * be shown against the source baseline and rendered in the compare view.
 */
export interface ChangeDelta {
  summary: string;
  fields: ChangeDeltaField[];
}

export interface ChangeImpactAssessment {
  affected_criteria: string[];
  affected_epics: string[];
  affected_stories: string[];
  affected_iterations: string[];
  affected_releases: string[];
  schedule_days: number | null;
  notes: string;
}

export interface ChangeRequest {
  id: string;
  requirement_id: string;
  /** Source baseline version (`from_id` in the contract). */
  from_id: string;
  from_no?: number | null;
  /** New baseline generated when the change is approved. */
  to_baseline_id?: string | null;
  to_baseline_no?: number | null;
  reason: string;
  delta: ChangeDelta;
  impact: ChangeImpactAssessment;
  status: ChangeStatus;
  proposed_by?: string | null;
  proposed_by_name?: string | null;
  decided_by?: string | null;
  decided_by_name?: string | null;
  decided_at?: string | null;
  proof?: Proof | null;
  event_id?: string | null;
  scope?: CollabScope;
  rev: number;
  created_at: string;
  updated_at: string;
  allowed_actions?: string[];
}

export type ChangeDecision = "approved" | "rejected";

export interface ChangeDecideResult {
  change_id: string;
  status: ChangeStatus;
  baseline_id?: string | null;
  baseline_no?: number | null;
  event_id?: string | null;
  decided_by?: string | null;
  decided_at: string;
}

export interface CollabRequirement {
  id: string;
  title: string;
  state: string;
  rev: number;
  scope?: CollabScope;
  priority?: string;
  owner?: string;
  current_baseline_id?: string | null;
  current_baseline_no?: number | null;
  baseline_confirmed?: boolean;
  allowed_actions?: string[];
  /** Target states the pinned template currently allows (lenient, optional). */
  allowed_transitions?: string[];
  /** Transitions the pinned template designates as reopens (lenient, optional). */
  reopen_transitions?: string[];
  created_at?: string;
  updated_at?: string;
}

export interface CollabActor {
  type: "user" | "agent" | "system" | string;
  id?: string | null;
  task_id?: string;
  name?: string;
}

export interface CollabEvent {
  event_id: string;
  tenant_id?: string;
  scope?: CollabScope;
  source?: string;
  stream_id?: string;
  seq?: number;
  schema_version?: string;
  type: string;
  actor?: CollabActor;
  occurred_at: string;
  trace_id?: string;
  refs?: Record<string, unknown>;
  payload?: Record<string, unknown>;
}

export interface CollabWriteOptions {
  idempotencyKey?: string;
  ifMatch?: number;
}

export interface CollabListParams {
  requirementId?: string;
  scope?: CollabScope;
  limit?: number;
  cursor?: string;
}

export interface BaselineComparisonRow {
  field: BaselineFieldKey;
  labelKey: string;
  before: string;
  after: string;
  changed: boolean;
}

export interface BaselineComparison {
  rows: BaselineComparisonRow[];
  changedCount: number;
}
