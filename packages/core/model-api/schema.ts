import { z } from "zod";

/**
 * Enterprise model API contract (ARC-MUL-430 §3.2, M1).
 *
 * Reads are parsed leniently so installed clients survive newer backends:
 * unknown fields are ignored and missing/ill-typed values fall back to safe
 * defaults (fail-closed: `available` defaults to false, `enabled` to false).
 */

export const MODEL_API_REASONS = [
  "MISSING",
  "DISABLED",
  "INVALID",
  "NO_SECRET",
  "POLICY_DENIED",
  "STALE",
  "NO_BINDING",
  "LIMIT",
  "UPSTREAM",
] as const;
export type ModelApiReason = (typeof MODEL_API_REASONS)[number];

const boolDefault = (fallback: boolean) =>
  z.preprocess(
    (value) => (typeof value === "boolean" ? value : undefined),
    z.boolean().default(fallback),
  );

const numberDefault = (fallback: number) =>
  z.preprocess(
    (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
    z.number().default(fallback),
  );

const stringDefault = (fallback: string) =>
  z.preprocess(
    (value) => (typeof value === "string" ? value : undefined),
    z.string().default(fallback),
  );

const stringList = z.preprocess(
  (value) =>
    Array.isArray(value)
      ? value.filter((item): item is string => typeof item === "string")
      : [],
  z.array(z.string()).default([]),
);

const stringMap = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    return Object.fromEntries(
      Object.entries(value as Record<string, unknown>).filter(
        (entry): entry is [string, string] => typeof entry[1] === "string",
      ),
    );
  },
  z.record(z.string(), z.string()).default({}),
);

export const ModelApiLimitsSchema = z
  .object({
    max_concurrency: numberDefault(0),
    max_requests_per_minute: numberDefault(0),
    max_cost_per_call_micros: numberDefault(0),
  })
  .loose();
export type ModelApiLimits = z.infer<typeof ModelApiLimitsSchema>;

const limitsField = z
  .preprocess(
    (value) =>
      value && typeof value === "object" && !Array.isArray(value) ? value : null,
    ModelApiLimitsSchema.nullable(),
  )
  .catch(null);

export const ModelApiProfileSchema = z
  .object({
    id: stringDefault(""),
    label: stringDefault(""),
    model: stringDefault(""),
    steps: stringList,
    enabled: boolDefault(false),
    max_input_bytes: numberDefault(0),
    max_output_tokens: numberDefault(0),
    max_cost_per_call_micros: numberDefault(0),
  })
  .loose();
export type ModelApiProfile = z.infer<typeof ModelApiProfileSchema>;

const reasonField = z
  .preprocess(
    (value) => (typeof value === "string" ? value : null),
    z.enum(MODEL_API_REASONS).nullable(),
  )
  .catch(null);

const profilesField = z.preprocess(
  (value) => (Array.isArray(value) ? value : []),
  z.array(ModelApiProfileSchema).default([]),
);

/** `GET /api/tenants/{tid}/model-api` (tenant administrator projection). */
export const TenantModelApiViewSchema = z
  .object({
    configured: boolDefault(false),
    rev: numberDefault(0),
    generation: numberDefault(0),
    enabled: boolDefault(false),
    base_url: stringDefault(""),
    environment: stringDefault(""),
    egress_permit: boolDefault(false),
    limits: limitsField,
    default_profiles: stringMap,
    profiles: profilesField,
    secret_configured: boolDefault(false),
    available: boolDefault(false),
    reason: reasonField,
  })
  .loose();
export type TenantModelApiView = z.infer<typeof TenantModelApiViewSchema>;

/**
 * Structural check for a full tenant projection returned by a write endpoint
 * (`PUT T/secret` success returns the latest T, §3.2). Lenient parsing fills
 * missing fields with safe defaults, so callers need this check before treating
 * a 200 body as a confirmed latest projection and writing it to the cache.
 */
export function isTenantModelApiProjection(value: unknown): boolean {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  const isCount = (item: unknown) =>
    typeof item === "number" && Number.isSafeInteger(item) && item >= 0;
  return (
    typeof record.configured === "boolean" &&
    isCount(record.rev) &&
    isCount(record.generation) &&
    typeof record.enabled === "boolean" &&
    typeof record.base_url === "string" &&
    typeof record.environment === "string" &&
    typeof record.egress_permit === "boolean" &&
    (record.limits === null ||
      (typeof record.limits === "object" && !Array.isArray(record.limits))) &&
    typeof record.default_profiles === "object" &&
    record.default_profiles !== null &&
    !Array.isArray(record.default_profiles) &&
    Array.isArray(record.profiles) &&
    typeof record.secret_configured === "boolean" &&
    typeof record.available === "boolean" &&
    (record.reason === null || typeof record.reason === "string")
  );
}

/**
 * `GET /api/workspaces/{wid}/model-api` (workspace administrator projection):
 * the tenant projection minus secret availability and egress policy, only
 * enabled profiles, plus the workspace's per-step choices.
 */
export const WorkspaceModelApiViewSchema = z
  .object({
    configured: boolDefault(false),
    rev: numberDefault(0),
    generation: numberDefault(0),
    enabled: boolDefault(false),
    base_url: stringDefault(""),
    environment: stringDefault(""),
    limits: limitsField,
    default_profiles: stringMap,
    profiles: profilesField,
    available: boolDefault(false),
    reason: reasonField,
    choice_rev: numberDefault(0),
    choices: stringMap,
    invalid_steps: stringList,
  })
  .loose();
export type WorkspaceModelApiView = z.infer<typeof WorkspaceModelApiViewSchema>;

/** Error envelope `{code, reason, request_id, field?}` from §3.2. */
export const ModelApiErrorBodySchema = z
  .object({
    code: z.string().default(""),
    reason: z.string().nullable().default(null),
    request_id: z.string().nullable().default(null),
    field: z.string().nullable().default(null),
  })
  .loose();
export type ModelApiErrorBody = z.infer<typeof ModelApiErrorBodySchema>;

/** `PUT /api/tenants/{tid}/model-api` limits object (all positive). */
export interface ModelApiLimitsInput {
  max_concurrency: number;
  max_requests_per_minute: number;
  max_cost_per_call_micros: number;
}

/** One profile in the full-save payload (`P` in §3.2). */
export interface ModelApiProfileInput {
  id: string;
  label: string;
  model: string;
  steps: string[];
  enabled: boolean;
  max_input_bytes: number;
  max_output_tokens: number;
  max_cost_per_call_micros: number;
}

/**
 * `PUT /api/tenants/{tid}/model-api` full-save payload (§3.2):
 * `{base_url, environment, egress_permit, limits, default_profiles, profiles}`.
 * Profiles omitted from the list are soft-deleted by the server.
 */
export interface TenantModelApiSavePayload {
  base_url: string;
  environment: string;
  egress_permit: boolean;
  limits: ModelApiLimitsInput;
  default_profiles: Record<string, string>;
  profiles: ModelApiProfileInput[];
}

/** `PUT /api/tenants/{tid}/model-api/state` payload (§3.2). */
export interface TenantModelApiStatePayload {
  enabled: boolean;
}

/**
 * `PUT /api/tenants/{tid}/model-api/secret` payload (§3.2/§3.3). The browser
 * submits only the immutable version ID from the controlled credential
 * handoff; provider secrets are never typed into or sent from the browser.
 */
export interface TenantModelApiSecretPayload {
  version_id: string;
}

/** `POST /api/tenants/{tid}/model-api/test` payload (§3.2). */
export interface TenantModelApiTestPayload {
  profile_id: string;
}

/**
 * Success body of `POST /api/tenants/{tid}/model-api/test` (§3.2):
 * `{ok: true, latency_ms, request_id}`. Every field is required: missing or
 * malformed fields fail parsing and fall back to a safe failure, so a damaged
 * response never presents as a passing test (for example with 0 ms).
 */
export const ModelApiTestResultSchema = z
  .object({
    ok: z.preprocess(
      (value) => (typeof value === "boolean" ? value : undefined),
      z.boolean(),
    ),
    latency_ms: z.preprocess(
      (value) =>
        typeof value === "number" && Number.isFinite(value) ? value : undefined,
      z.number().nonnegative(),
    ),
    request_id: z.preprocess(
      (value) => (typeof value === "string" ? value : undefined),
      z.string().min(1),
    ),
  })
  .loose();
export type ModelApiTestResult = z.infer<typeof ModelApiTestResultSchema>;

export function emptyModelApiTestResult(): ModelApiTestResult {
  return { ok: false, latency_ms: 0, request_id: "" };
}

export function emptyTenantModelApiView(): TenantModelApiView {
  return {
    configured: false,
    rev: 0,
    generation: 0,
    enabled: false,
    base_url: "",
    environment: "",
    egress_permit: false,
    limits: null,
    default_profiles: {},
    profiles: [],
    secret_configured: false,
    available: false,
    reason: "MISSING",
  };
}

export function emptyWorkspaceModelApiView(): WorkspaceModelApiView {
  return {
    configured: false,
    rev: 0,
    generation: 0,
    enabled: false,
    base_url: "",
    environment: "",
    limits: null,
    default_profiles: {},
    profiles: [],
    available: false,
    reason: "MISSING",
    choice_rev: 0,
    choices: {},
    invalid_steps: [],
  };
}
