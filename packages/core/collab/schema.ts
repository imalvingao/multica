import { z } from "zod";
import type {
  AcceptanceRef,
  Baseline,
  BaselineConfirmResult,
  BaselineFieldKey,
  BaselineRole,
  BaselineSnapshot,
  ChangeDecideResult,
  ChangeDelta,
  ChangeImpactAssessment,
  ChangeRequest,
  CollabActor,
  CollabEvent,
  CollabRequirement,
  CollabScope,
  CollabTemplate,
  Proof,
  ReviewRecord,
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

function parseRoleLine(line: string): { role: string; users: string[] } | null {
  const trimmed = line.trim();
  if (!trimmed) return null;
  const idx = trimmed.search(/[:=：]/);
  if (idx <= 0) {
    return { role: trimmed, users: [] };
  }
  const role = trimmed.slice(0, idx).trim();
  const users = trimmed
    .slice(idx + 1)
    .split(/[,\n]/)
    .map((item) => item.trim())
    .filter(Boolean);
  return role ? { role, users } : null;
}

const roleListSchema = z.preprocess((value) => {
  const raw = Array.isArray(value)
    ? value
    : typeof value === "string"
      ? value.split(/\r?\n/)
      : [];
  const out: { role: string; users: string[] }[] = [];
  for (const item of raw) {
    if (typeof item === "string") {
      const parsed = parseRoleLine(item);
      if (parsed) out.push(parsed);
      continue;
    }
    if (item && typeof item === "object") {
      const rec = item as Record<string, unknown>;
      const role = typeof rec.role === "string" ? rec.role.trim() : "";
      if (!role) continue;
      let users: string[] = [];
      if (Array.isArray(rec.users)) {
        users = rec.users.filter((entry): entry is string => typeof entry === "string" && entry.trim() !== "");
      } else if (typeof rec.assignee === "string" && rec.assignee.trim()) {
        users = rec.assignee.split(",").map((entry) => entry.trim()).filter(Boolean);
      } else if (typeof rec.user === "string" && rec.user.trim()) {
        users = [rec.user.trim()];
      }
      out.push({ role, users });
    }
  }
  return out;
}, z.array(z.object({ role: z.string(), users: z.array(z.string()) })).default([]));

const acceptanceRefSchema = z.object({
  kind: stringWithDefault("stage_acceptance"),
  criteria: stringWithDefault(""),
  assignee: stringWithDefault(""),
});

const acceptanceRefsSchema = z.preprocess(
  (value) => (Array.isArray(value) ? value : []),
  z.array(acceptanceRefSchema).default([]),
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
    goal: optionalString,
    value: optionalString,
    objective: optionalString,
    target: optionalString,
    handover_target: optionalString,
    scope_boundary: optionalString,
    acceptance_criteria: stringList,
    priority: stringWithDefault(""),
    constraints: stringList,
    roles: roleListSchema,
    dependency_risks: stringList,
    dependencies_risks: stringList,
    expected_at: optionalString,
    expected_time: optionalString,
  })
  .transform((value): BaselineSnapshot => ({
    title: value.title,
    goal: value.goal || value.value || value.objective || "",
    target: value.target || value.handover_target || "",
    scope_boundary: value.scope_boundary ?? "",
    acceptance_criteria: value.acceptance_criteria,
    priority: value.priority,
    constraints: value.constraints,
    roles: value.roles,
    dependency_risks: value.dependency_risks.length > 0 ? value.dependency_risks : value.dependencies_risks,
    expected_at: value.expected_at || value.expected_time || "",
  }));

const nullableProof = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object") return null;
    const rec = value as Record<string, unknown>;
    if (!rec.ref && !rec.type) return null;
    return value;
  },
  ProofSchema.nullable(),
);

export const BaselineSchema = z
  .object({
    id: z.string().min(1),
    requirement_id: stringWithDefault(""),
    requirement_title: optionalString,
    no: numberWithDefault(0),
    state: optionalString,
    status: optionalString,
    title: optionalString,
    snapshot: BaselineSnapshotSchema,
    target: stringWithDefault(""),
    proof: nullableProof,
    acceptance_refs: acceptanceRefsSchema,
    confirmed_by: nullableString,
    confirmed_by_name: nullableString,
    confirmed_at: nullableString,
    source_change_id: nullableString,
    source_baseline_id: nullableString,
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    rev: numberWithDefault(1),
    created_by: optionalString,
    created_by_name: optionalString,
    updated_by: optionalString,
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
    allowed_actions: optionalStringList,
  })
  .transform((value): Baseline => ({
    id: value.id,
    requirement_id: value.requirement_id,
    ...(value.requirement_title ? { requirement_title: value.requirement_title } : {}),
    no: value.no,
    state: normalizeBaselineState(value.state ?? value.status),
    title: value.title || value.snapshot.title,
    snapshot: value.snapshot,
    target: value.target || value.snapshot.target,
    proof: value.proof,
    acceptance_refs: value.acceptance_refs as AcceptanceRef[],
    confirmed_by: value.confirmed_by,
    confirmed_by_name: value.confirmed_by_name,
    confirmed_at: value.confirmed_at,
    source_change_id: value.source_change_id,
    source_baseline_id: value.source_baseline_id,
    ...(value.scope ? { scope: value.scope } : {}),
    rev: value.rev,
    ...(value.created_by ? { created_by: value.created_by } : {}),
    ...(value.created_by_name ? { created_by_name: value.created_by_name } : {}),
    ...(value.updated_by ? { updated_by: value.updated_by } : {}),
    created_at: value.created_at,
    updated_at: value.updated_at,
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
  }));

function normalizeBaselineState(value: string | undefined): Baseline["state"] {
  if (value === "confirmed" || value === "active") return "confirmed";
  if (value === "superseded" || value === "replaced" || value === "archived") return "superseded";
  return "draft";
}

export const BaselineConfirmResultSchema = z
  .object({
    baseline_id: stringWithDefault(""),
    requirement_id: stringWithDefault(""),
    no: numberWithDefault(0),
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
    reviewer_type: optionalString,
    reviewer_name: optionalString,
    created_at: stringWithDefault(""),
    rev: optionalString,
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    allowed_actions: optionalStringList,
  })
  .transform((value): ReviewRecord => ({
    id: value.id,
    requirement_id: value.requirement_id,
    result: value.result,
    opinion: value.opinion,
    ...(value.reviewer_id ? { reviewer_id: value.reviewer_id } : {}),
    ...(value.reviewer_type ? { reviewer_type: value.reviewer_type } : {}),
    ...(value.reviewer_name ? { reviewer_name: value.reviewer_name } : {}),
    created_at: value.created_at,
    ...(value.scope ? { scope: value.scope } : {}),
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
  }));

export const BASELINE_FIELD_KEYS: BaselineFieldKey[] = [
  "title",
  "goal",
  "target",
  "scope_boundary",
  "acceptance_criteria",
  "priority",
  "constraints",
  "roles",
  "dependency_risks",
  "expected_at",
];

/** Partial canonical baseline field object. Unknown keys are ignored on read. */
export const ChangeDeltaSchema = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  z
    .record(z.string(), z.unknown())
    .transform((raw): ChangeDelta => {
      const delta: ChangeDelta = {};
      for (const key of BASELINE_FIELD_KEYS) {
        if (!(key in raw)) continue;
        const parsed = BaselineSnapshotSchema.safeParse({ ...raw, title: raw.title ?? "" });
        if (!parsed.success) continue;
        (delta as Record<string, unknown>)[key] = parsed.data[key];
      }
      if ("acceptance_refs" in raw) {
        const refs = acceptanceRefsSchema.safeParse(raw.acceptance_refs);
        if (refs.success) delta.acceptance_refs = refs.data as AcceptanceRef[];
      }
      return delta;
    }),
);

export const ChangeImpactSchema = z.preprocess(
  (value) => (value && typeof value === "object" ? value : {}),
  z
    .object({
      affected_acceptance_criteria: stringList,
      affected_epics: stringList,
      affected_stories: stringList,
      affected_iterations: stringList,
      affected_versions: stringList,
      affected_duration: stringWithDefault(""),
    })
    .transform((value): ChangeImpactAssessment => ({ ...value })),
);

export const ChangeRequestSchema = z
  .object({
    id: stringWithDefault(""),
    requirement_id: stringWithDefault(""),
    from_id: stringWithDefault(""),
    from_baseline_id: optionalString,
    to_id: nullableString,
    kind: stringWithDefault("standard"),
    reason: stringWithDefault(""),
    delta: ChangeDeltaSchema,
    impact: ChangeImpactSchema,
    state: stringWithDefault("draft"),
    status: optionalString,
    decided_by: nullableString,
    decided_by_name: nullableString,
    decided_at: nullableString,
    decision_proof: nullableProof,
    archived: z.preprocess((value) => (typeof value === "boolean" ? value : false), z.boolean().default(false)),
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    rev: numberWithDefault(1),
    created_by: optionalString,
    created_by_name: optionalString,
    updated_by: optionalString,
    created_at: stringWithDefault(""),
    updated_at: stringWithDefault(""),
    allowed_actions: optionalStringList,
  })
  .transform((value): ChangeRequest => ({
    id: value.id,
    requirement_id: value.requirement_id,
    from_id: value.from_id || value.from_baseline_id || "",
    to_id: value.to_id,
    kind: value.kind,
    reason: value.reason,
    delta: value.delta,
    impact: value.impact,
    state: value.state || value.status || "draft",
    decided_by: value.decided_by,
    decided_by_name: value.decided_by_name,
    decided_at: value.decided_at,
    decision_proof: value.decision_proof,
    archived: value.archived,
    ...(value.scope ? { scope: value.scope } : {}),
    rev: value.rev,
    ...(value.created_by ? { created_by: value.created_by } : {}),
    ...(value.created_by_name ? { created_by_name: value.created_by_name } : {}),
    ...(value.updated_by ? { updated_by: value.updated_by } : {}),
    created_at: value.created_at,
    updated_at: value.updated_at,
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
  }));

export const ChangeDecideResultSchema = z.any().transform((raw): ChangeDecideResult => {
  const change = ChangeRequestSchema.parse(raw);
  const rec = raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
  return {
    ...change,
    ...(typeof rec.baseline_id === "string" ? { baseline_id: rec.baseline_id } : {}),
    ...(typeof rec.event_id === "string" ? { event_id: rec.event_id } : {}),
    ...(typeof rec.no === "number" && Number.isFinite(rec.no) ? { no: rec.no } : {}),
  };
});

export const TemplateSchema = z
  .object({
    id: stringWithDefault(""),
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    type: stringWithDefault("requirement"),
    name: optionalString,
    version: numberWithDefault(1),
    state: stringWithDefault(""),
    states: z.preprocess(
      (value) => (Array.isArray(value) ? value : []),
      z
        .array(
          z.object({
            code: stringWithDefault(""),
            name: optionalString,
            initial: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
            terminal: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
            baseline_confirmed: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
          }),
        )
        .default([]),
    ),
    edges: z.preprocess(
      (value) => (Array.isArray(value) ? value : []),
      z
        .array(
          z.object({
            from: stringWithDefault(""),
            to: stringWithDefault(""),
            label: optionalString,
            comment_required: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
            handover_required: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
          }),
        )
        .default([]),
    ),
    rev: numberWithDefault(1),
  })
  .transform((value): CollabTemplate => ({
    id: value.id,
    ...(value.scope ? { scope: value.scope } : {}),
    type: value.type,
    ...(value.name ? { name: value.name } : {}),
    version: value.version,
    state: value.state,
    states: value.states,
    edges: value.edges,
    rev: value.rev,
  }));

export const RequirementSchema = z
  .object({
    id: stringWithDefault(""),
    title: stringWithDefault(""),
    state: stringWithDefault(""),
    rev: numberWithDefault(1),
    scope: z.preprocess((value) => (value && typeof value === "object" ? value : undefined), CollabScopeSchema.optional()),
    type: optionalString,
    template_id: optionalString,
    template_version: z.preprocess((v) => (typeof v === "number" && Number.isFinite(v) ? v : undefined), z.number().optional()),
    template_rev: z.preprocess((v) => (typeof v === "number" && Number.isFinite(v) ? v : undefined), z.number().optional()),
    priority: optionalString,
    owner: optionalString,
    values: z.preprocess(
      (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : undefined),
      z.record(z.string(), z.unknown()).optional(),
    ),
    roles: z.preprocess(
      (value) => (Array.isArray(value) ? value : []),
      z
        .array(
          z.object({
            role: stringWithDefault(""),
            users: z.preprocess(
              (v) => (Array.isArray(v) ? v.filter((item): item is string => typeof item === "string") : []),
              z.array(z.string()).default([]),
            ),
          }),
        )
        .default([]),
    ),
    current_baseline: nullableString,
    handover_locked: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
    archived: z.preprocess((v) => (typeof v === "boolean" ? v : false), z.boolean().default(false)),
    allowed_actions: optionalStringList,
    created_by: optionalString,
    updated_by: optionalString,
    created_at: optionalString,
    updated_at: optionalString,
  })
  .transform((value): CollabRequirement => ({
    id: value.id,
    title: value.title,
    state: value.state,
    rev: value.rev,
    ...(value.scope ? { scope: value.scope } : {}),
    ...(value.type ? { type: value.type } : {}),
    ...(value.template_id ? { template_id: value.template_id } : {}),
    ...(value.template_version !== undefined ? { template_version: value.template_version } : {}),
    ...(value.template_rev !== undefined ? { template_rev: value.template_rev } : {}),
    ...(value.priority ? { priority: value.priority } : {}),
    ...(value.owner ? { owner: value.owner } : {}),
    ...(value.values ? { values: value.values } : {}),
    roles: value.roles,
    current_baseline: value.current_baseline,
    handover_locked: value.handover_locked,
    archived: value.archived,
    ...(value.allowed_actions ? { allowed_actions: value.allowed_actions } : {}),
    ...(value.created_by ? { created_by: value.created_by } : {}),
    ...(value.updated_by ? { updated_by: value.updated_by } : {}),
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
    goal: "",
    target: "",
    scope_boundary: "",
    acceptance_criteria: [],
    priority: "",
    constraints: [],
    roles: [],
    dependency_risks: [],
    expected_at: "",
  };
}

export function emptyImpact(): ChangeImpactAssessment {
  return {
    affected_acceptance_criteria: [],
    affected_epics: [],
    affected_stories: [],
    affected_iterations: [],
    affected_versions: [],
    affected_duration: "",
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

/** Serialize canonical role items, omitting an empty users array (server rejects it). */
export function serializeRole(role: BaselineRole): BaselineRole {
  if (typeof role === "string") return role;
  const name = role.role.trim();
  const users = (role.users ?? []).map((user) => user.trim()).filter(Boolean);
  return users.length > 0 ? { role: name, users } : { role: name };
}

export type { Proof, BaselineFieldKey };
