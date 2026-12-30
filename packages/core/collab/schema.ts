import { z } from "zod";

/**
 * Collaboration v1 template configuration types and lenient Zod schemas.
 *
 * Shapes mirror the T-01a server contract in `docs/collab-v1-contract.md`
 * (§5, §6.6, §8.3, §9) and `server/internal/collabv1/template_config.go`.
 * Parsing stays lenient on reads so an older/newer server degrades gracefully,
 * while writes serialize only documented request fields.
 */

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
    (value) => (typeof value === "string" ? value : undefined),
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

/** Free-form JSON object used by typed field/transition default values. */
const defaultValuesRecord = z.preprocess(
  (value) =>
    value && typeof value === "object" && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {},
  z.record(z.string(), z.unknown()).default({}),
);

const optionalJsonValue = z.preprocess(
  (value) => (value === null ? undefined : value),
  z.unknown().optional(),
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

export const FIELD_TYPES = [
  "text",
  "textarea",
  "number",
  "date",
  "select",
  "multiselect",
  "user",
  "boolean",
] as const;
export type FieldType = (typeof FIELD_TYPES)[number];
const FieldTypeSchema = z.enum(FIELD_TYPES).catch("text");

export const GATE_COUNTERSIGN_MODES = ["all", "any", "sequential"] as const;
export type GateCountersignMode = (typeof GATE_COUNTERSIGN_MODES)[number];
const GateCountersignModeSchema = z.enum(GATE_COUNTERSIGN_MODES).catch("all");

export const GATE_RETURN_TARGETS = ["current", "previous"] as const;
export type GateReturnTarget = (typeof GATE_RETURN_TARGETS)[number];
const GateReturnTargetSchema = z.enum(GATE_RETURN_TARGETS).catch("current");

export const ACCEPTANCE_KINDS = ["stage_acceptance", "final_acceptance", "user_final"] as const;
export type AcceptanceKind = (typeof ACCEPTANCE_KINDS)[number];
const AcceptanceKindSchema = z.enum(ACCEPTANCE_KINDS).catch("stage_acceptance");

export const RECEIVER_KINDS = ["user", "agent"] as const;
export type ReceiverKind = (typeof RECEIVER_KINDS)[number];

export const TEMPLATE_LIFECYCLES = ["draft", "active", "archived"] as const;
export type TemplateLifecycle = (typeof TEMPLATE_LIFECYCLES)[number];
const TemplateLifecycleSchema = z.enum(TEMPLATE_LIFECYCLES).catch("draft");

export const TEMPLATE_VIEWS = ["effective", "versions"] as const;
export type TemplateView = (typeof TEMPLATE_VIEWS)[number];

export const TEMPLATE_ACTIONS = ["update", "activate", "archive"] as const;
export type TemplateAction = (typeof TEMPLATE_ACTIONS)[number];

/** Built-in requirement fields every template may reference. */
export const BUILT_IN_FIELDS = [
  "title",
  "goal",
  "scope",
  "acceptance_criteria",
  "constraints",
  "priority",
  "owner",
  "expected_at",
] as const;

export interface DefaultStateDefinition {
  code: string;
  name: string;
  initial: boolean;
  terminal: boolean;
  baseline_confirmed: boolean;
  editable_fields: string[];
  visible_fields: string[];
}

/** Default state codes from contract §5; templates may override codes and names. */
export const DEFAULT_STATE_DEFINITIONS: ReadonlyArray<DefaultStateDefinition> = [
  { code: "draft", name: "Draft", initial: true, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "clarifying", name: "Clarifying", initial: false, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "reviewing", name: "Reviewing", initial: false, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "to_baseline_confirm", name: "To baseline confirm", initial: false, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "baselined", name: "Baselined", initial: false, terminal: false, baseline_confirmed: true, editable_fields: [], visible_fields: [] },
  { code: "handing_over", name: "Handing over", initial: false, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "in_development", name: "In development", initial: false, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "accepting", name: "Accepting", initial: false, terminal: false, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "done", name: "Done", initial: false, terminal: true, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
  { code: "closed", name: "Closed", initial: false, terminal: true, baseline_confirmed: false, editable_fields: [], visible_fields: [] },
];

export const TemplateFieldSchema = z
  .object({
    key: stringWithDefault(""),
    label: stringWithDefault(""),
    type: FieldTypeSchema,
    required: boolWithDefault(false),
    default: optionalJsonValue,
    options: stringList,
  })
  .loose();
export type TemplateField = z.infer<typeof TemplateFieldSchema>;

export const TemplateStateSchema = z
  .object({
    code: stringWithDefault(""),
    name: stringWithDefault(""),
    initial: boolWithDefault(false),
    terminal: boolWithDefault(false),
    baseline_confirmed: boolWithDefault(false),
    editable_fields: stringList,
    visible_fields: stringList,
  })
  .loose();
export type TemplateState = z.infer<typeof TemplateStateSchema>;

export const TemplateReceiverScopeSchema = z
  .object({
    kinds: stringList,
    roles: stringList,
    user_ids: stringList,
  })
  .loose();
export type TemplateReceiverScope = z.infer<typeof TemplateReceiverScopeSchema>;

export const TemplateEdgeSchema = z
  .object({
    from: stringWithDefault(""),
    to: stringWithDefault(""),
    label: stringWithDefault(""),
    required_fields: stringList,
    defaults: defaultValuesRecord,
    editable_fields: stringList,
    comment_required: boolWithDefault(false),
    handover_required: boolWithDefault(false),
    receiver_scope: z
      .preprocess(
        (value) =>
          value && typeof value === "object" && !Array.isArray(value) ? value : null,
        TemplateReceiverScopeSchema.nullable(),
      )
      .optional(),
  })
  .loose();
export type TemplateEdge = z.infer<typeof TemplateEdgeSchema>;

export const TemplateGateSchema = z
  .object({
    stage: stringWithDefault(""),
    name: stringWithDefault(""),
    enabled: boolWithDefault(true),
    roles: stringList,
    countersign_mode: GateCountersignModeSchema,
    evidence_required: boolWithDefault(false),
    allow_exempt: boolWithDefault(false),
    separation_of_duties: boolWithDefault(true),
    handover_required: boolWithDefault(false),
    return_to: GateReturnTargetSchema,
  })
  .loose();
export type TemplateGate = z.infer<typeof TemplateGateSchema>;

export const TemplateAcceptanceSchema = z
  .object({
    key: stringWithDefault(""),
    name: stringWithDefault(""),
    kind: AcceptanceKindSchema,
    roles: stringList,
    assignees: stringList,
    criteria: stringWithDefault(""),
    evidence_required: boolWithDefault(false),
    return_to: stringWithDefault("resubmit"),
  })
  .loose();
export type TemplateAcceptance = z.infer<typeof TemplateAcceptanceSchema>;

export const CollabTemplateConfigSchema = z
  .object({
    scope: CollabScopeSchema,
    type: stringWithDefault(""),
    name: stringWithDefault(""),
    fields: listOf(TemplateFieldSchema),
    states: listOf(TemplateStateSchema),
    edges: listOf(TemplateEdgeSchema),
    gates: listOf(TemplateGateSchema),
    acceptances: listOf(TemplateAcceptanceSchema),
  })
  .loose();
export type CollabTemplateConfig = z.infer<typeof CollabTemplateConfigSchema>;

export const ShadowedTemplateSchema = z
  .object({
    scope: CollabScopeSchema,
    template_id: stringWithDefault(""),
    version: numberWithDefault(0),
  })
  .loose();
export type ShadowedTemplate = z.infer<typeof ShadowedTemplateSchema>;

export const CollabTemplateRecordSchema = CollabTemplateConfigSchema.extend({
  id: stringWithDefault(""),
  version: numberWithDefault(0),
  rev: numberWithDefault(0),
  state: TemplateLifecycleSchema,
  created_by: stringWithDefault(""),
  updated_by: stringWithDefault(""),
  created_at: stringWithDefault(""),
  updated_at: stringWithDefault(""),
  allowed_actions: stringList,
  inherited: boolWithDefault(false),
  source_scope: CollabScopeSchema.nullable().optional(),
  shadowed: listOf(ShadowedTemplateSchema),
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
    next_cursor: stringWithDefault(""),
    trace_id: stringWithDefault(""),
  })
  .loose();
export type CollabTemplateList = z.infer<typeof CollabTemplateListSchema>;

export interface CollabTemplateListParams {
  scope: CollabScope;
  view?: TemplateView;
  type?: string;
  state?: TemplateLifecycle;
  limit?: number;
  cursor?: string;
}

/** Build a contract-valid scope; fields that do not belong to the kind are null internally. */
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
    type: "",
    name: "",
    fields: [],
    states: DEFAULT_STATE_DEFINITIONS.map((state) => ({
      ...state,
      editable_fields: [...state.editable_fields],
      visible_fields: [...state.visible_fields],
    })),
    edges: [],
    gates: [],
    acceptances: [],
  };
}

export function templateConfigOf(record: CollabTemplateRecord): CollabTemplateConfig {
  return {
    scope: record.scope,
    type: record.type,
    name: record.name,
    fields: record.fields,
    states: record.states,
    edges: record.edges,
    gates: record.gates,
    acceptances: record.acceptances,
  };
}

export function cloneTemplateConfig(config: CollabTemplateConfig): CollabTemplateConfig {
  return JSON.parse(JSON.stringify(config)) as CollabTemplateConfig;
}

export function emptyTemplateRecord(id: string, config: CollabTemplateConfig): CollabTemplateRecord {
  return {
    id,
    version: 0,
    rev: 0,
    state: "draft",
    created_by: "",
    updated_by: "",
    created_at: "",
    updated_at: "",
    allowed_actions: [],
    inherited: false,
    source_scope: null,
    shadowed: [],
    ...cloneTemplateConfig(config),
  };
}

export function parseCollabTemplateList(raw: unknown): CollabTemplateList {
  return CollabTemplateListSchema.parse(raw);
}

export { boolWithDefault, nullableString, numberWithDefault, stringWithDefault };
