// Shared types for the collaboration (demand management) API v0.1 frontend
// module. Shapes follow the authoritative contract in
// docs/collab-v1-contract.md (merged at 8922311d). Schemas in ./schema.ts are
// deliberately lenient so a newer backend cannot white-screen the UI.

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

/** A baseline snapshot role: either a plain role name or `{role, users[]}`. */
export type BaselineRole = string | { role: string; users?: string[] };

export type AcceptanceRefKind = "stage_acceptance" | "final_acceptance" | "user_final" | string;

export interface AcceptanceRef {
  kind: AcceptanceRefKind;
  criteria: string;
  assignee: string;
}

/**
 * Canonical frozen baseline snapshot fields (§6.8/§10). The server normalizes
 * accepted aliases on write; the UI always emits these canonical keys.
 */
export interface BaselineSnapshot {
  title: string;
  goal: string;
  target: string;
  scope_boundary: string;
  acceptance_criteria: string[];
  priority: string;
  constraints: string[];
  roles: BaselineRole[];
  dependency_risks: string[];
  expected_at: string;
}

export type BaselineState = "draft" | "confirmed" | "superseded";

export interface Baseline {
  id: string;
  requirement_id: string;
  requirement_title?: string;
  no: number;
  state: BaselineState;
  title: string;
  snapshot: BaselineSnapshot;
  /** Target requirement state recorded in the baseline. */
  target: string;
  proof?: Proof | null;
  acceptance_refs: AcceptanceRef[];
  confirmed_by?: string | null;
  confirmed_by_name?: string | null;
  confirmed_at?: string | null;
  source_change_id?: string | null;
  source_baseline_id?: string | null;
  scope?: CollabScope;
  rev: number;
  created_by?: string;
  created_by_name?: string;
  updated_by?: string;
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

/** Authoritative review result enum (§6.7). */
export type ReviewResultInput = "passed" | "returned" | "rejected";
/** Read-side result: tolerate historical or template-defined values. */
export type ReviewResult = ReviewResultInput | string;

export interface ReviewRecord {
  id: string;
  requirement_id: string;
  result: ReviewResult;
  opinion: string;
  reviewer_id?: string;
  reviewer_type?: "user" | "agent" | string;
  reviewer_name?: string;
  created_at: string;
  rev?: number;
  scope?: CollabScope;
  allowed_actions?: string[];
}

export type ChangeState =
  | "draft"
  | "assessing"
  | "pending_confirm"
  | "confirmed"
  | "rejected"
  | "merged"
  | string;

export type BaselineFieldKey =
  | "title"
  | "goal"
  | "target"
  | "scope_boundary"
  | "acceptance_criteria"
  | "priority"
  | "constraints"
  | "roles"
  | "dependency_risks"
  | "expected_at";

/** Partial canonical baseline fields; omitted fields keep the source value. */
export interface ChangeDelta extends Partial<BaselineSnapshot> {
  acceptance_refs?: AcceptanceRef[];
}

/** Canonical impact assessment keys (§6.8). */
export interface ChangeImpactAssessment {
  affected_acceptance_criteria: string[];
  affected_epics: string[];
  affected_stories: string[];
  affected_iterations: string[];
  affected_versions: string[];
  affected_duration: string;
}

export interface ChangeRequest {
  id: string;
  requirement_id: string;
  /** Source baseline version (`from_id`). */
  from_id: string;
  /** New baseline generated when the change is approved. */
  to_id?: string | null;
  kind: string;
  reason: string;
  delta: ChangeDelta;
  impact: ChangeImpactAssessment;
  state: ChangeState;
  decided_by?: string | null;
  decided_by_name?: string | null;
  decided_at?: string | null;
  decision_proof?: Proof | null;
  archived: boolean;
  scope?: CollabScope;
  rev: number;
  created_by?: string;
  created_by_name?: string;
  updated_by?: string;
  created_at: string;
  updated_at: string;
  allowed_actions?: string[];
}

export type ChangeDecision = "approve" | "reject";

export type ChangeDecideResult = ChangeRequest & {
  baseline_id?: string | null;
  event_id?: string | null;
  no?: number | null;
};

export interface CollabTemplateState {
  code: string;
  name?: string;
  initial?: boolean;
  terminal?: boolean;
  baseline_confirmed?: boolean;
}

export interface CollabTemplateEdge {
  from: string;
  to: string;
  label?: string;
  comment_required?: boolean;
  handover_required?: boolean;
}

export interface CollabTemplate {
  id: string;
  scope?: CollabScope;
  type: string;
  name?: string;
  version: number;
  state: string;
  states: CollabTemplateState[];
  edges: CollabTemplateEdge[];
  rev: number;
}

export interface CollabRequirement {
  id: string;
  title: string;
  state: string;
  rev: number;
  scope?: CollabScope;
  type?: string;
  template_id?: string;
  template_version?: number;
  template_rev?: number;
  priority?: string;
  owner?: string;
  values?: Record<string, unknown>;
  roles?: { role: string; users: string[] }[];
  current_baseline?: string | null;
  handover_locked?: boolean;
  archived?: boolean;
  allowed_actions?: string[];
  created_by?: string;
  updated_by?: string;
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
  /**
   * Optional search text. Passing the key at all (including an empty string)
   * enables cursor pagination on `/baselines` and `/changes`.
   */
  q?: string;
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
