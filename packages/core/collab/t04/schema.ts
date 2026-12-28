import { z } from "zod";

/**
 * Lenient schemas for the Collab v1 contract (`/api/collab/v1`).
 *
 * Installed desktop clients may talk to a newer backend, so every schema
 * tolerates unknown fields and missing optional data and falls back to safe
 * defaults for malformed values.
 */

const optionalString = z
  .preprocess(
    (value) => (typeof value === "string" ? value : value == null ? undefined : String(value)),
    z.string().optional(),
  )
  .catch(undefined);

const nullableString = z
  .preprocess(
    (value) => (typeof value === "string" ? value : value == null ? null : String(value)),
    z.string().nullable(),
  )
  .catch(null);

const stringWithDefault = (fallback: string) =>
  z
    .preprocess(
      (value) => (typeof value === "string" ? value : value == null ? undefined : String(value)),
      z.string(),
    )
    .catch(fallback);

const numberWithDefault = (fallback: number) =>
  z.preprocess((value) => {
    if (typeof value === "number" && Number.isFinite(value)) return value;
    if (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))) {
      return Number(value);
    }
    return undefined;
  }, z.number()).catch(fallback);

const boolWithDefault = (fallback: boolean) =>
  z.preprocess((value) => {
    if (typeof value === "boolean") return value;
    if (value === "true") return true;
    if (value === "false") return false;
    return undefined;
  }, z.boolean()).catch(fallback);

const stringValue = z
  .preprocess(
    (value) => (typeof value === "string" ? value : value == null ? "" : String(value)),
    z.string(),
  )
  .catch("");

const listOf = <T extends z.ZodTypeAny>(item: T) =>
  z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(item).catch([]),
  );

export const COLLAB_BASE_PATH = "/api/collab/v1";

export const COLLAB_SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type CollabScopeKind = (typeof COLLAB_SCOPE_KINDS)[number];

export const CollabScopeSchema = z
  .preprocess(
    (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
    z
      .object({
        kind: stringWithDefault("tenant"),
        tenant_id: stringWithDefault(""),
        workspace_id: nullableString,
        project_id: nullableString,
      }),
  )
  .catch({ kind: "tenant", tenant_id: "", workspace_id: null, project_id: null });

export interface CollabScope {
  kind: string;
  tenant_id: string;
  workspace_id: string | null;
  project_id: string | null;
}

export interface CollabScopeInput {
  kind: CollabScopeKind;
  tenant_id: string;
  workspace_id?: string | null;
  project_id?: string | null;
}

/** Builds the canonical wire shape for a scope (drops empty optional ids). */
export function buildCollabScope(input: CollabScopeInput | CollabScope): CollabScope {
  const scope: CollabScope = {
    kind: input.kind,
    tenant_id: input.tenant_id,
    workspace_id: input.workspace_id ? input.workspace_id : null,
    project_id: input.project_id ? input.project_id : null,
  };
  if (input.kind === "tenant") {
    scope.workspace_id = null;
    scope.project_id = null;
  } else if (input.kind === "workspace") {
    scope.project_id = null;
  }
  return scope;
}

export type CollabScopeField = "tenant_id" | "workspace_id" | "project_id";

export function missingScopeFields(input: Partial<CollabScopeInput> | null | undefined): CollabScopeField[] {
  if (!input || !input.kind) return ["tenant_id"];
  const missing: CollabScopeField[] = [];
  if (!input.tenant_id) missing.push("tenant_id");
  if (input.kind === "workspace" || input.kind === "project") {
    if (!input.workspace_id) missing.push("workspace_id");
  }
  if (input.kind === "project" && !input.project_id) missing.push("project_id");
  return missing;
}

/** Converts a scope to the flat query parameters used by list endpoints. */
export function collabScopeQuery(scope?: Partial<CollabScope> | null): Record<string, string> {
  if (!scope || !scope.kind) return {};
  const query: Record<string, string> = { scope_kind: scope.kind };
  if (scope.tenant_id) query.tenant_id = scope.tenant_id;
  if (scope.workspace_id) query.workspace_id = scope.workspace_id;
  if (scope.project_id) query.project_id = scope.project_id;
  return query;
}

export function collabScopesEqual(a: CollabScope, b: CollabScope): boolean {
  return (
    a.kind === b.kind &&
    a.tenant_id === b.tenant_id &&
    (a.workspace_id ?? null) === (b.workspace_id ?? null) &&
    (a.project_id ?? null) === (b.project_id ?? null)
  );
}

export function scopeLabelKey(kind: string): string {
  switch (kind) {
    case "tenant":
      return "scope.tenant";
    case "workspace":
      return "scope.workspace";
    case "project":
      return "scope.project";
    default:
      return "scope.unknown";
  }
}

export const CollabOrgSchema = z
  .object({
    id: stringWithDefault(""),
    name: stringWithDefault(""),
    scope: CollabScopeSchema,
    rev: numberWithDefault(0),
    state: stringWithDefault("active"),
    created_at: nullableString,
    updated_at: nullableString,
  })
  .loose();

export type CollabOrg = z.infer<typeof CollabOrgSchema>;

export interface CollabOrgInput {
  name: string;
  scope: CollabScope;
}

export interface CollabOrgPatch {
  name?: string;
}

export const CollabOrgMemberSchema = z
  .object({
    user: optionalString,
    user_id: optionalString,
    name: optionalString,
    email: optionalString,
    role: stringWithDefault(""),
    rank: numberWithDefault(0),
    primary: boolWithDefault(false),
    created_at: nullableString,
    updated_at: nullableString,
  })
  .loose()
  .transform((raw) => {
    const user = raw.user ?? raw.user_id ?? "";
    return {
      user,
      user_id: raw.user_id ?? user,
      name: raw.name ?? "",
      email: raw.email ?? "",
      role: raw.role,
      rank: raw.rank,
      primary: raw.primary,
      created_at: raw.created_at,
      updated_at: raw.updated_at,
    };
  });

export type CollabOrgMember = z.infer<typeof CollabOrgMemberSchema>;

export interface CollabOrgMemberInput {
  user: string;
  role: string;
  rank?: number;
  primary?: boolean;
}

export interface CollabOrgMemberPatch {
  role?: string;
  rank?: number;
  primary?: boolean;
}

export const COLLAB_BINDING_MODES = ["primary", "all", "any", "sequential"] as const;
export type CollabBindingMode = (typeof COLLAB_BINDING_MODES)[number];

export function normalizeBindingMode(value: string | null | undefined): string {
  return (value ?? "").trim().toLowerCase();
}

export const CollabBindingSchema = z
  .object({
    id: stringWithDefault(""),
    scope: CollabScopeSchema,
    org: stringWithDefault(""),
    org_name: optionalString,
    role: stringWithDefault(""),
    mode: z
      .preprocess(
        (value) => (typeof value === "string" ? value : value == null ? "" : String(value)),
        z.string(),
      )
      .catch("all")
      .transform((value) => normalizeBindingMode(value)),
    rev: numberWithDefault(0),
    state: stringWithDefault("active"),
    created_at: nullableString,
    updated_at: nullableString,
  })
  .loose();

export type CollabBinding = z.infer<typeof CollabBindingSchema>;

export interface CollabBindingInput {
  scope: CollabScope;
  org: string;
  role: string;
  mode: string;
}

export interface CollabBindingPatch {
  role?: string;
  mode?: string;
}

export interface CollabResolveInput {
  scope: CollabScope;
  req: string;
  stage: string;
  role: string;
  executors?: string[];
}

export const CollabResolveResultSchema = z
  .object({
    users: listOf(stringValue),
    source: nullableString,
    mode: nullableString,
    blocked_reason: nullableString,
    policy_rev: numberWithDefault(0),
    exempt: boolWithDefault(false),
    allow_basis: nullableString.optional(),
    exempt_basis: nullableString.optional(),
    exemption_basis: nullableString.optional(),
  })
  .loose()
  .transform((raw) => ({
    users: raw.users,
    source: raw.source,
    mode: raw.mode,
    blocked_reason: raw.blocked_reason,
    policy_rev: raw.policy_rev,
    exempt: raw.exempt,
    allow_basis: raw.allow_basis ?? null,
    exempt_basis: raw.exempt_basis ?? raw.exemption_basis ?? null,
  }));

export type CollabResolveResult = z.infer<typeof CollabResolveResultSchema>;

export const CollabNominationSchema = z
  .object({
    role: stringWithDefault(""),
    users: listOf(stringValue),
    rev: numberWithDefault(0),
  })
  .loose();

export type CollabNomination = z.infer<typeof CollabNominationSchema>;

export interface CollabRequirementRole {
  role: string;
  users: string[];
  mode: string | null;
}

const CollabRequirementRoleSchema = z
  .object({
    role: stringWithDefault(""),
    users: listOf(stringValue),
    user: optionalString,
    mode: optionalString,
  })
  .loose()
  .transform((raw) => {
    const users = raw.users.length > 0 ? raw.users : raw.user ? [raw.user] : [];
    return {
      role: raw.role,
      users,
      mode: raw.mode ? normalizeBindingMode(raw.mode) : null,
    };
  });

export const CollabRequirementSchema = z
  .object({
    id: stringWithDefault(""),
    scope: CollabScopeSchema,
    rev: numberWithDefault(0),
    state: stringWithDefault(""),
    title: stringWithDefault(""),
    roles: listOf(CollabRequirementRoleSchema),
    created_at: nullableString,
    updated_at: nullableString,
  })
  .loose();

export type CollabRequirement = z.infer<typeof CollabRequirementSchema>;

export interface CollabErrorEnvelope {
  code: string;
  message: string;
  field?: string;
  trace_id?: string;
  retryable: boolean;
}

export const CollabErrorEnvelopeSchemaStrict = z
  .object({
    code: stringWithDefault(""),
    message: stringWithDefault(""),
    field: optionalString,
    trace_id: optionalString,
    retryable: boolWithDefault(false),
  })
  .loose()
  .transform((raw) => ({
    code: raw.code,
    message: raw.message,
    field: raw.field,
    trace_id: raw.trace_id,
    retryable: raw.retryable,
  }));

export function parseCollabErrorEnvelope(raw: unknown): CollabErrorEnvelope | null {
  if (!raw || typeof raw !== "object") return null;
  const parsed = CollabErrorEnvelopeSchemaStrict.safeParse(raw);
  if (!parsed.success) return null;
  if (!parsed.data.code && !parsed.data.message) return null;
  return {
    code: parsed.data.code,
    message: parsed.data.message,
    field: parsed.data.field,
    trace_id: parsed.data.trace_id,
    retryable: parsed.data.retryable,
  };
}

function envelopeSchema<T extends z.ZodTypeAny>(data: T) {
  return z
    .object({
      data,
      allowed_actions: listOf(stringValue),
      trace_id: stringWithDefault(""),
    })
    .loose();
}

function listSchema<T extends z.ZodTypeAny>(item: T) {
  return z
    .object({
      items: listOf(item),
      next_cursor: nullableString,
      trace_id: stringWithDefault(""),
    })
    .loose();
}

export const OrgEnvelopeSchema = envelopeSchema(CollabOrgSchema);
export const OrgListSchema = listSchema(CollabOrgSchema);
export const OrgMemberEnvelopeSchema = envelopeSchema(CollabOrgMemberSchema);
export const OrgMemberListSchema = listSchema(CollabOrgMemberSchema);
export const BindingEnvelopeSchema = envelopeSchema(CollabBindingSchema);
export const BindingListSchema = listSchema(CollabBindingSchema);
export const ResolveEnvelopeSchema = envelopeSchema(CollabResolveResultSchema);
export const RequirementEnvelopeSchema = envelopeSchema(CollabRequirementSchema);
export const NominationEnvelopeSchema = envelopeSchema(CollabNominationSchema);

export interface CollabResource<T> {
  data: T;
  allowed_actions: string[];
  trace_id: string;
}

export interface CollabListResult<T> {
  items: T[];
  next_cursor: string | null;
  trace_id: string;
}

export interface CollabListParams {
  scope?: CollabScope | null;
  cursor?: string | null;
  limit?: number;
  state?: "active" | "archived" | "all";
  role?: string;
  org?: string;
}

export interface CollabWriteOptions {
  idempotencyKey?: string;
}

export const EMPTY_COLLAB_SCOPE: CollabScope = {
  kind: "tenant",
  tenant_id: "",
  workspace_id: null,
  project_id: null,
};

export function emptyOrgResource(id = ""): CollabResource<CollabOrg> {
  return {
    data: {
      id,
      name: "",
      scope: { ...EMPTY_COLLAB_SCOPE },
      rev: 0,
      state: "",
      created_at: null,
      updated_at: null,
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyMemberResource(): CollabResource<CollabOrgMember> {
  return {
    data: {
      user: "",
      user_id: "",
      name: "",
      email: "",
      role: "",
      rank: 0,
      primary: false,
      created_at: null,
      updated_at: null,
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyBindingResource(id = ""): CollabResource<CollabBinding> {
  return {
    data: {
      id,
      scope: { ...EMPTY_COLLAB_SCOPE },
      org: "",
      org_name: undefined,
      role: "",
      mode: "all",
      rev: 0,
      state: "",
      created_at: null,
      updated_at: null,
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyResolveResource(): CollabResource<CollabResolveResult> {
  return {
    data: {
      users: [],
      source: null,
      mode: null,
      blocked_reason: null,
      policy_rev: 0,
      exempt: false,
      allow_basis: null,
      exempt_basis: null,
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyNominationResource(role = ""): CollabResource<CollabNomination> {
  return {
    data: {
      role,
      users: [],
      rev: 0,
    },
    allowed_actions: [],
    trace_id: "",
  };
}

export function emptyRequirementResource(id = ""): CollabResource<CollabRequirement> {
  return {
    data: {
      id,
      scope: { ...EMPTY_COLLAB_SCOPE },
      rev: 0,
      state: "",
      title: "",
      roles: [],
      created_at: null,
      updated_at: null,
    },
    allowed_actions: [],
    trace_id: "",
  };
}
