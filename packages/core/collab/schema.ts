import { z } from "zod";
import type {
  Baseline,
  BaselineConfirmResult,
  BaselineFieldKey,
  BaselineSnapshot,
  ChangeDecideResult,
  ChangeDelta,
  ChangeDeltaField,
  ChangeImpactAssessment,
  ChangeRequest,
  CollabActor,
  CollabEvent,
  CollabRequirement,
  CollabScope,
  HandoverTarget,
  Proof,
  ReviewRecord,
  RoleAssignment,
} from "./types";

const optionalString = z.preprocess(
  (value) => (value == null ? undefined : typeof value === "string" ? value : String(value)),
  z.string().optional(),
);

const nullableString = z.preprocess(
  (value) => (value == null ? null : typeof value === "string" ? value : String(value)),
  z.string().nullable(),
);

const stringWithDefault = (fallback: string) =>
  z.preprocess((value) => (typeof value === "string" ? value : undefined), z.string().default(fallback));

const numberWithDefault = (fallback: number) =>
  z.preprocess(
    (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
    z.number().default(fallback),
  );

const nullableNumber = z.preprocess(
  (value) => (typeof value === "number" && Number.isFinite(value) ? value : null),
  z.number().nullable().default(null),
);

const stringList = z.preprocess((value) => {
  if (Array.isArray(value)) return value.filter((item): item is string => typeof item === "string");
  if (typeof value === "string") {
    return value
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
  }
  return [];
}, z.array(z.string()).default([]));

const optionalStringList = z.preprocess((value) => {
  if (Array.isArray(value)) return value.filter((item): item is string => typeof item === "string");
  return undefined;
}, z.array(z.string()).optional());

const rolesSchema = z.preprocess((value) => {
  if (Array.isArray(value)) {
    return value
      .map((item) => {
        if (typeof item === "string") return parseRoleLine(item);
        if (item && typeof item === "object") {
          const rec = item as Record<string, unknown>;
          const role = typeof rec.role === "string" ? rec.role : "";
          const assignee =
            typeof rec.assignee === "string"
              ? rec.assignee
              : typeof rec.user === "string"
                ? rec.user
                : typeof rec.id === "string"
                  ? rec.id
                  : "";
          return role && assignee ? { role, assignee } : null;
        }
        return null;
      })
      .filter((item): item is RoleAssignment => item !== null);
  }
  if (typeof value === "string") return parseRoleLines(value);
  return [];
}, z.array(z.object({ role: z.string(), assignee: z.string() })).default([]));

function parseRoleLine(line: string): RoleAssignment | null {
  const trimmed = line.trim();
  if (!trimmed) return null;
  const idx = trimmed.search(/[:=：]/);
  if (idx <= 0) return null;
  const role = trimmed.slice(0, idx).trim();
  const assignee = trimmed.slice(idx + 1).trim();
  return role && assignee ? { role, assignee } : null;
}

function parseRoleLines(value: string): RoleAssignment[] {
  return value
    .split(/\r?\n/)
    .map(parseRoleLine)
    .filter((item): item is RoleAssignment => item !== null);
}

const handoverTargetSchema = z.preprocess(
  (value) => (value && typeof value === "object" ? value : {}),
  z
    .object({
      project_id: optionalString,
      scope: optionalString,
    })
    .default({})
    .transform((value): HandoverTarget => ({
      ...(value.project_id ? { project_id: value.project_id } : {}),
      ...(value.scope ? { scope: value.scope } : {}),
    })),
);

export const CollabScopeSchema = z.object({
  kind: z.preprocess(
    (value) => (value === "tenant" || value === "workspace" || value === "project" ? value : "workspace"),
    z.enum(["tenant", "workspace", "project"]),
  ),
  tenant_id: stringWithDefault(""),
  workspace_id: optionalString,
  project_id: optionalString,
});

export const ProofSchema = z.object({
  type: z.preprocess(
    (value) => (typeof value === "string" && value ? value : "text"),
    z.enum(["file", "link", "text", "commit", "pr", "test", "run"]),
  ),
  ref: stringWithDefault(""),
  note: optionalString,
});

export const BaselineSnapshotSchema = z
  .object({
    title: stringWithDefault(""),
    objective: optionalString,
    goal: optionalString,
    target: optionalString,
    scope_boundary: stringWithDefault(""),
    acceptance_criteria: stringList,
    priority: stringWithDefault(""),
    constraints: stringList,
    roles: rolesSchema,
    dependencies_risks: stringList,
    expected_at: stringWithDefault(""),
    handover_target: handoverTargetSchema,
  })
  .transform((value): BaselineSnapshot => ({
    title: value.title,
    objective: value.objective || value.goal || value.target || "",
    scope_boundary: value.scope_boundary,
    acceptance_criteria: value.acceptance_criteria,
    priority: value.priority,
    constraints: value.constraints,
    roles: value.roles,
    dependencies_risks: value.dependencies_risks,
    expected_at: value.expected_at,
    handover_target: value.handover_target,
  }));

const nullableProof = z.preprocess(
  (value) => (value && typeof value === "object" ? value : null),
  ProofSchema.nullable(),
);

export const BaselineSchema = z
  .object({
    id: z.string().min(1),
    requirement_id: stringWithDefault(""),
    requirement_title: optionalString,
    no: numberWithDefault(1),
    status: optionalString,
    state: optionalString,
    snapshot: BaselineSnapshotSchema,
    target: stringWithDefault(""),
    proof: nullableProof,
    confirmed_by: nullableString,
    confirmed_by_name: nullableString,
    confirmed_at: nullableString,
    source_change_id: nullableString,
    supersedes_baseline_id: nullableString,
    superseded_by_baseline_id: nullableString,
    event_id: nullableString,
    sync_status: nullableString,
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    rev: numberWithDefault(1),
    created_by: optionalString,
    created_by_name: optionalString,
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
    allowed_actions: optionalStringList,
  })
  .transform((value): Baseline => ({
    id: value.id,
    requirement_id: value.requirement_id,
    ...(value.requirement_title ? { requirement_title: value.requirement_title } : {}),
    no: value.no,
    status: normalizeBaselineStatus(value.status ?? value.state),
    snapshot: value.snapshot,
    target: value.target,
    proof: value.proof,
    confirmed_by: value.confirmed_by,
    confirmed_by_name: value.confirmed_by_name,
    confirmed_at: value.confirmed_at,
    source_change_id: value.source_change_id,
    supersedes_baseline_id: value.supersedes_baseline_id,
    superseded_by_baseline_id: value.superseded_by_baseline_id,
    event_id: value.event_id,
    sync_status: value.sync_status,
    ...(value.scope ? { scope: value.scope } : {}),
    rev: value.rev,
    ...(value.created_by ? { created_by: value.created_by } : {}),
    ...(value.created_by_name ? { created_by_name: value.created_by_name } : {}),
    created_at: value.created_at,
    updated_at: value.updated_at,
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
  }));

function normalizeBaselineStatus(value: string | undefined): Baseline["status"] {
  if (value === "confirmed" || value === "active") return "confirmed";
  if (value === "superseded" || value === "replaced" || value === "archived") return "superseded";
  return "draft";
}

export const BaselineConfirmResultSchema = z
  .object({
    baseline_id: stringWithDefault(""),
    requirement_id: stringWithDefault(""),
    no: numberWithDefault(1),
    target: stringWithDefault(""),
    event_id: stringWithDefault(""),
    confirmed_at: stringWithDefault(""),
  })
  .transform((value): BaselineConfirmResult => ({ ...value }));

export const ReviewRecordSchema = z
  .object({
    id: stringWithDefault(""),
    requirement_id: stringWithDefault(""),
    result: stringWithDefault("passed"),
    opinion: stringWithDefault(""),
    reviewer_id: optionalString,
    reviewer_name: optionalString,
    created_at: stringWithDefault(""),
    rev: optionalString,
    allowed_actions: optionalStringList,
  })
  .transform((value): ReviewRecord => ({
    id: value.id,
    requirement_id: value.requirement_id,
    result: value.result,
    opinion: value.opinion,
    ...(value.reviewer_id ? { reviewer_id: value.reviewer_id } : {}),
    ...(value.reviewer_name ? { reviewer_name: value.reviewer_name } : {}),
    created_at: value.created_at,
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
  }));

export const BASELINE_FIELD_KEYS: BaselineFieldKey[] = [
  "objective",
  "scope_boundary",
  "acceptance_criteria",
  "priority",
  "constraints",
  "roles",
  "dependencies_risks",
  "expected_at",
  "handover_target",
];

function isBaselineFieldKey(value: unknown): value is BaselineFieldKey {
  return typeof value === "string" && (BASELINE_FIELD_KEYS as string[]).includes(value);
}

const changeDeltaFieldSchema = z
  .object({
    field: z.preprocess((value) => (isBaselineFieldKey(value) ? value : "objective"), z.string()),
    before: optionalString,
    after: z.preprocess((value) => (typeof value === "string" ? value : value == null ? "" : String(value)), z.string()),
  })
  .transform((value): ChangeDeltaField => ({
    field: value.field as BaselineFieldKey,
    ...(value.before ? { before: value.before } : {}),
    after: value.after,
  }));

export const ChangeDeltaSchema = z.preprocess(
  (value) => {
    if (typeof value === "string") return { summary: value, fields: [] };
    if (value && typeof value === "object") return value;
    return {};
  },
  z
    .object({
      summary: stringWithDefault(""),
      fields: z.preprocess((value) => (Array.isArray(value) ? value : []), z.array(changeDeltaFieldSchema).default([])),
    })
    .transform((value): ChangeDelta => ({ summary: value.summary, fields: value.fields })),
);

export const ChangeImpactSchema = z.preprocess(
  (value) => (value && typeof value === "object" ? value : {}),
  z
    .object({
      affected_criteria: stringList,
      affected_epics: stringList,
      affected_stories: stringList,
      affected_iterations: stringList,
      affected_releases: stringList,
      schedule_days: nullableNumber,
      notes: stringWithDefault(""),
    })
    .transform((value): ChangeImpactAssessment => ({ ...value })),
);

export const ChangeRequestSchema = z
  .object({
    id: stringWithDefault(""),
    requirement_id: stringWithDefault(""),
    from_id: stringWithDefault(""),
    from_baseline_id: optionalString,
    from_no: nullableNumber,
    to_baseline_id: nullableString,
    to_baseline_no: nullableNumber,
    reason: stringWithDefault(""),
    delta: ChangeDeltaSchema,
    impact: ChangeImpactSchema,
    status: stringWithDefault("draft"),
    proposed_by: nullableString,
    proposed_by_name: nullableString,
    decided_by: nullableString,
    decided_by_name: nullableString,
    decided_at: nullableString,
    proof: nullableProof,
    event_id: nullableString,
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    rev: numberWithDefault(1),
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
    allowed_actions: optionalStringList,
  })
  .transform((value): ChangeRequest => ({
    id: value.id,
    requirement_id: value.requirement_id,
    from_id: value.from_id || value.from_baseline_id || "",
    from_no: value.from_no,
    to_baseline_id: value.to_baseline_id,
    to_baseline_no: value.to_baseline_no,
    reason: value.reason,
    delta: value.delta,
    impact: value.impact,
    status: value.status,
    proposed_by: value.proposed_by,
    proposed_by_name: value.proposed_by_name,
    decided_by: value.decided_by,
    decided_by_name: value.decided_by_name,
    decided_at: value.decided_at,
    proof: value.proof,
    event_id: value.event_id,
    ...(value.scope ? { scope: value.scope } : {}),
    rev: value.rev,
    created_at: value.created_at,
    updated_at: value.updated_at,
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
  }));

export const ChangeDecideResultSchema = z
  .object({
    change_id: stringWithDefault(""),
    status: stringWithDefault(""),
    baseline_id: nullableString,
    baseline_no: nullableNumber,
    event_id: nullableString,
    decided_by: nullableString,
    decided_at: stringWithDefault(""),
  })
  .transform((value): ChangeDecideResult => ({
    change_id: value.change_id,
    status: value.status,
    baseline_id: value.baseline_id,
    baseline_no: value.baseline_no,
    event_id: value.event_id,
    decided_by: value.decided_by,
    decided_at: value.decided_at,
  }));

export const RequirementSchema = z
  .object({
    id: stringWithDefault(""),
    title: stringWithDefault(""),
    state: stringWithDefault(""),
    rev: numberWithDefault(1),
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    priority: optionalString,
    owner: optionalString,
    current_baseline_id: nullableString,
    current_baseline_no: nullableNumber,
    baseline_confirmed: z.preprocess((value) => (typeof value === "boolean" ? value : undefined), z.boolean().optional()),
    allowed_actions: optionalStringList,
    allowed_transitions: optionalStringList,
    reopen_transitions: optionalStringList,
    created_at: optionalString,
    updated_at: optionalString,
  })
  .transform((value): CollabRequirement => ({
    id: value.id,
    title: value.title,
    state: value.state,
    rev: value.rev,
    ...(value.scope ? { scope: value.scope } : {}),
    ...(value.priority ? { priority: value.priority } : {}),
    ...(value.owner ? { owner: value.owner } : {}),
    current_baseline_id: value.current_baseline_id,
    current_baseline_no: value.current_baseline_no,
    ...(value.baseline_confirmed !== undefined ? { baseline_confirmed: value.baseline_confirmed } : {}),
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
    allowed_transitions: value.allowed_transitions ?? [],
    ...(value.reopen_transitions !== undefined ? { reopen_transitions: value.reopen_transitions } : {}),
    ...(value.created_at ? { created_at: value.created_at } : {}),
    ...(value.updated_at ? { updated_at: value.updated_at } : {}),
  }));

const optionalNumber = z.preprocess(
  (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
  z.number().optional(),
);

const actorSchema = z.preprocess(
  (value) => (value && typeof value === "object" ? value : {}),
  z.object({
    type: stringWithDefault("system"),
    id: nullableString,
    task_id: optionalString,
    name: optionalString,
  }),
);

export const CollabEventSchema = z
  .object({
    event_id: stringWithDefault(""),
    tenant_id: optionalString,
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    source: optionalString,
    stream_id: optionalString,
    seq: optionalNumber,
    schema_version: optionalString,
    type: stringWithDefault(""),
    actor: actorSchema,
    occurred_at: stringWithDefault(""),
    trace_id: optionalString,
    refs: z.preprocess((value) => (value && typeof value === "object" ? value : {}), z.record(z.string(), z.unknown()).default({})),
    payload: z.preprocess((value) => (value && typeof value === "object" ? value : {}), z.record(z.string(), z.unknown()).default({})),
  })
  .transform((value): CollabEvent => ({
    event_id: value.event_id,
    ...(value.tenant_id ? { tenant_id: value.tenant_id } : {}),
    ...(value.scope ? { scope: value.scope } : {}),
    ...(value.source ? { source: value.source } : {}),
    ...(value.stream_id ? { stream_id: value.stream_id } : {}),
    ...(value.seq !== undefined ? { seq: value.seq } : {}),
    ...(value.schema_version ? { schema_version: value.schema_version } : {}),
    type: value.type,
    actor: value.actor as CollabActor,
    occurred_at: value.occurred_at,
    ...(value.trace_id ? { trace_id: value.trace_id } : {}),
    refs: value.refs,
    payload: value.payload,
  }));

export const CollabEnvelopeSchema = z.object({
  data: z.unknown(),
  allowed_actions: z.preprocess((value) => (Array.isArray(value) ? value : []), z.array(z.string()).default([])),
  trace_id: z.string().default(""),
});

export const CollabListEnvelopeSchema = z.object({
  items: z.preprocess((value) => (Array.isArray(value) ? value : []), z.array(z.unknown()).default([])),
  next_cursor: nullableString,
  trace_id: z.string().default(""),
});

export const CollabErrorSchema = z.object({
  code: stringWithDefault("INTERNAL"),
  message: stringWithDefault(""),
  field: optionalString,
  trace_id: optionalString,
  retryable: z.preprocess((value) => (typeof value === "boolean" ? value : false), z.boolean().default(false)),
});

export function emptySnapshot(): BaselineSnapshot {
  return {
    title: "",
    objective: "",
    scope_boundary: "",
    acceptance_criteria: [],
    priority: "",
    constraints: [],
    roles: [],
    dependencies_risks: [],
    expected_at: "",
    handover_target: {},
  };
}

export function emptyImpact(): ChangeImpactAssessment {
  return {
    affected_criteria: [],
    affected_epics: [],
    affected_stories: [],
    affected_iterations: [],
    affected_releases: [],
    schedule_days: null,
    notes: "",
  };
}

export function makeScope(input: {
  tenantId?: string | null;
  workspaceId?: string | null;
  projectId?: string | null;
  kind?: CollabScope["kind"];
}): CollabScope {
  const kind = input.kind ?? (input.projectId ? "project" : input.workspaceId ? "workspace" : "tenant");
  if (kind === "project" && input.projectId) {
    return {
      kind: "project",
      tenant_id: input.tenantId ?? "",
      workspace_id: input.workspaceId ?? "",
      project_id: input.projectId,
    };
  }
  if (kind === "workspace" && input.workspaceId) {
    return {
      kind: "workspace",
      tenant_id: input.tenantId ?? "",
      workspace_id: input.workspaceId,
    };
  }
  return { kind: "tenant", tenant_id: input.tenantId ?? "" };
}

export type { Proof };
