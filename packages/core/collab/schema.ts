import { z } from "zod";

/**
 * Collaboration v1 template configuration types and lenient Zod schemas.
 *
 * The v0.1 HTTP contract (docs/collab-v1-contract.md) fixes the template
 * endpoints, envelopes, scopes and lifecycle codes, but leaves the detailed
 * template payload shape to T-01a. The config shape below follows the field
 * names named in that contract (`scope, type, fields, states, edges, gates,
 * acceptances`) and the REQ-MUL-002 §6.2/§7.2/§7.3 configuration fields. It is
 * intentionally lenient on read so older/newer servers degrade gracefully;
 * alignment with T-01a's concrete payload is tracked in the integration
 * record.
 */

const optionalString = z.preprocess(
  (value) => (value == null ? undefined : typeof value === "string" ? value : String(value)),
  z.string().optional(),
);

const nullableString = z.preprocess(
  (value) => (value == null ? null : typeof value === "string" ? value : String(value)),
  z.string().nullable(),
);

const boolWithDefault = (fallback: boolean) =>
  z.preprocess(
    (value) => (typeof value === "boolean" ? value : undefined),
    z.boolean().default(fallback),
  );

const numberWithDefault = (fallback: number) =>
  z.preprocess(
    (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
    z.number().default(fallback),
  );

const stringWithDefault = (fallback = "") =>
  z.preprocess(
    (value) => (typeof value === "string" ? value : value == null ? undefined : String(value)),
    z.string().default(fallback),
  );

export const stringList = z.preprocess(
  (value) => (Array.isArray(value) ? value : []),
  z
    .array(
      z.preprocess(
        (value) => (typeof value === "string" ? value : value == null ? "" : String(value)),
        z.string(),
      ),
    )
    .default([]),
);

export const listOf = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(schema).default([]),
  );

const stringRecord = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  z
    .record(
      z.string(),
      z.preprocess(
        (value) => (typeof value === "string" ? value : value == null ? "" : String(value)),
        z.string(),
      ),
    )
    .default({}),
);

export const COLLAB_SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type CollabScopeKind = (typeof COLLAB_SCOPE_KINDS)[number];
export const CollabScopeKindSchema = z.enum(COLLAB_SCOPE_KINDS).catch("tenant");

export const CollabScopeSchema = z
  .object({
    kind: CollabScopeKindSchema,
    tenant_id: stringWithDefault(""),
    workspace_id: nullableString,
    project_id: nullableString,
  })
  .loose()
  .default({ kind: "tenant", tenant_id: "", workspace_id: null, project_id: null });
export type CollabScope = z.infer<typeof CollabScopeSchema>;

export const STATE_CATEGORIES = ["normal", "baseline", "closed"] as const;
export type StateCategory = (typeof STATE_CATEGORIES)[number];
const StateCategorySchema = z.enum(STATE_CATEGORIES).catch("normal");

export const FIELD_TYPES = [
  "text",
  "textarea",
  "number",
  "date",
  "select",
  "multi_select",
  "user",
  "bool",
] as const;
export type FieldType = (typeof FIELD_TYPES)[number];
const FieldTypeSchema = z.enum(FIELD_TYPES).catch("text");

export const RECEIVER_SCOPES = ["none", "creator", "owner", "role", "members"] as const;
export type ReceiverScope = (typeof RECEIVER_SCOPES)[number];
const ReceiverScopeSchema = z.enum(RECEIVER_SCOPES).catch("none");

export const GATE_SIGN_MODES = ["all", "any", "sequential"] as const;
export type GateSignMode = (typeof GATE_SIGN_MODES)[number];
const GateSignModeSchema = z.enum(GATE_SIGN_MODES).catch("all");

export const ACCEPTANCE_KINDS = ["stage_acceptance", "final_acceptance", "user_final"] as const;
export type AcceptanceKind = (typeof ACCEPTANCE_KINDS)[number];
const AcceptanceKindSchema = z.enum(ACCEPTANCE_KINDS).catch("stage_acceptance");

export const TEMPLATE_LIFECYCLES = ["draft", "published", "archived"] as const;
export type TemplateLifecycle = (typeof TEMPLATE_LIFECYCLES)[number];
const TemplateLifecycleSchema = z.enum(TEMPLATE_LIFECYCLES).catch("draft");

/** Built-in issue fields that transitions may reference without a custom field row. */
export const BUILT_IN_FIELDS = ["title", "description", "priority", "owner"] as const;

/** Default state codes from the v1 contract; templates may override the names/codes. */
export const DEFAULT_STATE_DEFINITIONS: ReadonlyArray<{
  code: string;
  name: string;
  is_start: boolean;
  is_terminal: boolean;
  category: StateCategory;
}> = [
  { code: "draft", name: "Draft", is_start: true, is_terminal: false, category: "normal" },
  { code: "clarifying", name: "Clarifying", is_start: false, is_terminal: false, category: "normal" },
  { code: "reviewing", name: "Reviewing", is_start: false, is_terminal: false, category: "normal" },
  {
    code: "to_baseline_confirm",
    name: "To baseline confirm",
    is_start: false,
    is_terminal: false,
    category: "normal",
  },
  { code: "baselined", name: "Baselined", is_start: false, is_terminal: false, category: "baseline" },
  { code: "handing_over", name: "Handing over", is_start: false, is_terminal: false, category: "normal" },
  {
    code: "in_development",
    name: "In development",
    is_start: false,
    is_terminal: false,
    category: "normal",
  },
  { code: "accepting", name: "Accepting", is_start: false, is_terminal: false, category: "normal" },
  { code: "done", name: "Done", is_start: false, is_terminal: true, category: "closed" },
  { code: "closed", name: "Closed", is_start: false, is_terminal: true, category: "closed" },
];

export const TemplateTypeSchema = z
  .object({
    code: stringWithDefault(""),
    name: stringWithDefault(""),
    description: stringWithDefault(""),
    enabled: boolWithDefault(true),
  })
  .loose();
export type TemplateTypeConfig = z.infer<typeof TemplateTypeSchema>;

export const TemplateStateSchema = z
  .object({
    code: stringWithDefault(""),
    name: stringWithDefault(""),
    is_start: boolWithDefault(false),
    is_terminal: boolWithDefault(false),
    category: StateCategorySchema,
  })
  .loose();
export type TemplateState = z.infer<typeof TemplateStateSchema>;

export const TemplateFieldSchema = z
  .object({
    key: stringWithDefault(""),
    label: stringWithDefault(""),
    type: FieldTypeSchema,
    required: boolWithDefault(false),
    options: stringList,
    default_value: stringWithDefault(""),
  })
  .loose();
export type TemplateField = z.infer<typeof TemplateFieldSchema>;

export const TemplateEdgeSchema = z
  .object({
    from: stringWithDefault(""),
    to: stringWithDefault(""),
    required_fields: stringList,
    default_values: stringRecord,
    comment_required: boolWithDefault(false),
    receiver_scope: ReceiverScopeSchema,
    receiver_roles: stringList,
    handover_required: boolWithDefault(false),
    editable_fields: stringList,
    visible_fields: stringList,
  })
  .loose();
export type TemplateEdge = z.infer<typeof TemplateEdgeSchema>;

export const TemplateGateSchema = z
  .object({
    key: stringWithDefault(""),
    name: stringWithDefault(""),
    stage: stringWithDefault(""),
    enabled: boolWithDefault(true),
    check_roles: stringList,
    sign_mode: GateSignModeSchema,
    evidence_required: boolWithDefault(true),
    pass_condition: stringWithDefault(""),
    return_condition: stringWithDefault(""),
    handover_required: boolWithDefault(false),
    allow_exempt: boolWithDefault(false),
    separation_of_duties: boolWithDefault(false),
    timeout_hours: z.preprocess(
      (value) => (typeof value === "number" && Number.isFinite(value) ? value : null),
      z.number().nullable().default(null),
    ),
  })
  .loose();
export type TemplateGate = z.infer<typeof TemplateGateSchema>;

export const TemplateAcceptanceSchema = z
  .object({
    key: stringWithDefault(""),
    name: stringWithDefault(""),
    kind: AcceptanceKindSchema,
    enabled: boolWithDefault(true),
    roles: stringList,
    assignees: stringList,
    criteria: stringWithDefault(""),
    evidence_required: boolWithDefault(true),
    comment_required: boolWithDefault(true),
    return_path: stringWithDefault(""),
  })
  .loose();
export type TemplateAcceptance = z.infer<typeof TemplateAcceptanceSchema>;

export const CollabTemplateConfigSchema = z
  .object({
    scope: CollabScopeSchema,
    type: TemplateTypeSchema,
    fields: listOf(TemplateFieldSchema),
    states: listOf(TemplateStateSchema),
    edges: listOf(TemplateEdgeSchema),
    gates: listOf(TemplateGateSchema),
    acceptances: listOf(TemplateAcceptanceSchema),
  })
  .loose();
export type CollabTemplateConfig = z.infer<typeof CollabTemplateConfigSchema>;

export const CollabTemplateRecordSchema = CollabTemplateConfigSchema.extend({
  id: stringWithDefault(""),
  rev: numberWithDefault(0),
  state: TemplateLifecycleSchema,
  created_at: stringWithDefault(""),
  updated_at: stringWithDefault(""),
  allowed_actions: stringList,
}).loose();
export type CollabTemplateRecord = z.infer<typeof CollabTemplateRecordSchema>;

export const CollabTemplateEnvelopeSchema = z
  .object({
    data: CollabTemplateRecordSchema,
    allowed_actions: stringList,
    trace_id: stringWithDefault(""),
  })
  .loose();
export type CollabTemplateEnvelope = z.infer<typeof CollabTemplateEnvelopeSchema>;

export const CollabTemplateListSchema = z
  .object({
    items: listOf(CollabTemplateRecordSchema),
    next_cursor: nullableString,
    trace_id: stringWithDefault(""),
  })
  .loose();
export type CollabTemplateList = z.infer<typeof CollabTemplateListSchema>;

export interface CollabTemplateListParams {
  scope: CollabScope;
  type?: string;
  limit?: number;
  cursor?: string;
}

/** Build a contract-valid scope; fields that do not belong to the kind are null. */
export function makeCollabScope(
  kind: CollabScopeKind,
  tenantId: string,
  workspaceId?: string | null,
  projectId?: string | null,
): CollabScope {
  return {
    kind,
    tenant_id: tenantId,
    workspace_id: kind === "tenant" ? null : workspaceId ?? null,
    project_id: kind === "project" ? projectId ?? null : null,
  };
}

export function emptyTemplateConfig(scope: CollabScope): CollabTemplateConfig {
  return {
    scope,
    type: { code: "", name: "", description: "", enabled: true },
    fields: [],
    states: DEFAULT_STATE_DEFINITIONS.map((state) => ({ ...state })),
    edges: [],
    gates: [],
    acceptances: [],
  };
}

export function templateConfigOf(record: CollabTemplateRecord): CollabTemplateConfig {
  return {
    scope: record.scope,
    type: record.type,
    fields: record.fields,
    states: record.states,
    edges: record.edges,
    gates: record.gates,
    acceptances: record.acceptances,
  };
}

export function cloneTemplateConfig(config: CollabTemplateConfig): CollabTemplateConfig {
  return {
    scope: { ...config.scope },
    type: { ...config.type },
    fields: config.fields.map((field) => ({ ...field, options: [...field.options] })),
    states: config.states.map((state) => ({ ...state })),
    edges: config.edges.map((edge) => ({
      ...edge,
      required_fields: [...edge.required_fields],
      default_values: { ...edge.default_values },
      receiver_roles: [...edge.receiver_roles],
      editable_fields: [...edge.editable_fields],
      visible_fields: [...edge.visible_fields],
    })),
    gates: config.gates.map((gate) => ({ ...gate, check_roles: [...gate.check_roles] })),
    acceptances: config.acceptances.map((acceptance) => ({
      ...acceptance,
      roles: [...acceptance.roles],
      assignees: [...acceptance.assignees],
    })),
  };
}

export function emptyTemplateRecord(id: string, config: CollabTemplateConfig): CollabTemplateRecord {
  return {
    id,
    rev: 0,
    state: "draft",
    created_at: "",
    updated_at: "",
    allowed_actions: [],
    ...cloneTemplateConfig(config),
  };
}

export function parseCollabTemplateList(raw: unknown): CollabTemplateList {
  return CollabTemplateListSchema.parse(raw);
}

// Re-export helpers used by tests/fixtures; keep the module's public surface explicit.
export { optionalString, nullableString };
