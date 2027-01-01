import type {
  ModelApiLimitsInput,
  ModelApiProfileInput,
  TenantModelApiSavePayload,
  TenantModelApiView,
} from "@multica/core/model-api";

/** Supported steps for the first phase (ARC-MUL-430 §3.2, `epic/story/issue`). */
export const MODEL_API_STEPS = ["epic", "story", "issue"] as const;
export type ModelApiStep = (typeof MODEL_API_STEPS)[number];

export const MAX_MODEL_API_PROFILES = 100;
export const MODEL_API_PROFILE_ID_PATTERN = /^[A-Za-z0-9._-]{1,128}$/;
const MAX_NAME_BYTES = 128;

/** Raw text inputs keep exactly what the admin typed so validation can explain errors. */
export interface LimitsDraft {
  max_concurrency: string;
  max_requests_per_minute: string;
  max_cost_per_call_micros: string;
}

export interface ProfileDraft {
  /** Stable client identity for React keys; never sent to the server. */
  key: string;
  id: string;
  /** Saved profiles keep a fixed ID; new profiles choose one. */
  existing: boolean;
  label: string;
  model: string;
  steps: ModelApiStep[];
  enabled: boolean;
  max_input_bytes: string;
  max_output_tokens: string;
  max_cost_per_call_micros: string;
}

export interface TenantDraft {
  base_url: string;
  environment: string;
  egress_permit: boolean;
  limits: LimitsDraft;
  default_profiles: Record<string, string>;
  profiles: ProfileDraft[];
}

export type ValidationCode =
  | "required"
  | "invalid_url"
  | "invalid_integer"
  | "invalid_profile_id"
  | "duplicate_profile_id"
  | "invalid_length"
  | "steps_required"
  | "cost_exceeds_limit"
  | "default_invalid"
  | "default_required"
  | "too_many_profiles";

/** Field key (e.g. `base_url`, `profiles.<key>.id`, `default_profiles.issue`) → code. */
export type DraftFieldErrors = Record<string, ValidationCode>;

function normalizeSteps(steps: readonly string[]): ModelApiStep[] {
  return MODEL_API_STEPS.filter((step) => steps.includes(step));
}

function canonicalDefaults(
  defaults: Record<string, string>,
): Record<string, string> {
  const result: Record<string, string> = {};
  for (const step of MODEL_API_STEPS) {
    const value = defaults[step];
    if (typeof value === "string" && value.trim().length > 0) {
      result[step] = value.trim();
    }
  }
  return result;
}

export function draftFromView(view: TenantModelApiView): TenantDraft {
  return {
    base_url: view.base_url,
    environment: view.environment,
    egress_permit: view.egress_permit,
    limits: {
      max_concurrency: view.limits ? String(view.limits.max_concurrency) : "",
      max_requests_per_minute: view.limits
        ? String(view.limits.max_requests_per_minute)
        : "",
      max_cost_per_call_micros: view.limits
        ? String(view.limits.max_cost_per_call_micros)
        : "",
    },
    default_profiles: canonicalDefaults(view.default_profiles),
    profiles: view.profiles.map((profile) => ({
      key: profile.id,
      id: profile.id,
      existing: true,
      label: profile.label,
      model: profile.model,
      steps: normalizeSteps(profile.steps),
      enabled: profile.enabled,
      max_input_bytes: String(profile.max_input_bytes),
      max_output_tokens: String(profile.max_output_tokens),
      max_cost_per_call_micros: String(profile.max_cost_per_call_micros),
    })),
  };
}

export function newProfileDraft(key: string): ProfileDraft {
  return {
    key,
    id: "",
    existing: false,
    label: "",
    model: "",
    steps: [],
    enabled: false,
    max_input_bytes: "",
    max_output_tokens: "",
    max_cost_per_call_micros: "",
  };
}

/** Strict positive safe integer; returns null for empty or non-integer text. */
export function parsePositiveInt(value: string): number | null {
  const trimmed = value.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed <= 0) return null;
  return parsed;
}

function byteLength(value: string): number {
  return new TextEncoder().encode(value).length;
}

function validateBaseUrl(value: string): ValidationCode | null {
  const trimmed = value.trim();
  if (trimmed.length === 0) return "required";
  if (/\s/.test(trimmed)) return "invalid_url";
  // Reject userinfo, query and fragment without relying on URL normalization.
  if (/[?#]/.test(trimmed)) return "invalid_url";
  let url: URL;
  try {
    url = new URL(trimmed);
  } catch {
    return "invalid_url";
  }
  if (url.protocol !== "https:") return "invalid_url";
  if (url.hostname.length === 0) return "invalid_url";
  if (url.username.length > 0 || url.password.length > 0) return "invalid_url";
  if (url.search.length > 0 || url.hash.length > 0) return "invalid_url";
  return null;
}

function requiredPositiveInt(value: string): ValidationCode | null {
  if (value.trim().length === 0) return "required";
  if (parsePositiveInt(value) === null) return "invalid_integer";
  return null;
}

function requiredName(value: string): ValidationCode | null {
  const trimmed = value.trim();
  if (trimmed.length === 0) return "required";
  if (byteLength(trimmed) > MAX_NAME_BYTES) return "invalid_length";
  return null;
}

export interface SaveImpact {
  /** First save creates the configuration in the disabled state (§3.2). */
  createsDisabled: boolean;
  /** Changing the endpoint clears the credential binding and disables (§3.2). */
  endpointChanged: boolean;
  /** Changing the environment clears the credential binding and disables (§3.2). */
  environmentChanged: boolean;
  /** Revoking egress permission also disables (§3.2). */
  egressRevoked: boolean;
  /** Saved profiles omitted from the draft are soft-deleted (§3.2). */
  deletedProfileIds: string[];
  /** Whether the saved configuration stays enabled afterwards. */
  remainsEnabled: boolean;
  /** Saved configuration is enabled and kept enabled, so defaults stay mandatory. */
  requireDefaults: boolean;
}

export function computeSaveImpact(
  view: TenantModelApiView,
  draft: TenantDraft,
): SaveImpact {
  const nextBaseUrl = draft.base_url.trim();
  const nextEnvironment = draft.environment.trim();
  const createsDisabled = !view.configured;
  const endpointChanged = view.configured && nextBaseUrl !== view.base_url.trim();
  const environmentChanged =
    view.configured && nextEnvironment !== view.environment.trim();
  const egressRevoked =
    view.configured && view.egress_permit && !draft.egress_permit;
  const draftIds = new Set(
    draft.profiles.map((profile) => profile.id.trim()).filter((id) => id.length > 0),
  );
  const deletedProfileIds = view.profiles
    .map((profile) => profile.id)
    .filter((id) => !draftIds.has(id));
  const willDisable =
    createsDisabled || endpointChanged || environmentChanged || egressRevoked;
  const remainsEnabled = view.configured && view.enabled && !willDisable;
  return {
    createsDisabled,
    endpointChanged,
    environmentChanged,
    egressRevoked,
    deletedProfileIds,
    remainsEnabled,
    requireDefaults: remainsEnabled,
  };
}

export function validateTenantDraft(
  draft: TenantDraft,
  options: { requireDefaults: boolean },
): DraftFieldErrors {
  const errors: DraftFieldErrors = {};

  const baseUrlError = validateBaseUrl(draft.base_url);
  if (baseUrlError) errors.base_url = baseUrlError;

  if (draft.environment.trim().length === 0) {
    errors.environment = "required";
  } else if (byteLength(draft.environment.trim()) > MAX_NAME_BYTES) {
    errors.environment = "invalid_length";
  }

  const tenantCost = parsePositiveInt(draft.limits.max_cost_per_call_micros);
  for (const key of [
    "max_concurrency",
    "max_requests_per_minute",
    "max_cost_per_call_micros",
  ] as const) {
    const error = requiredPositiveInt(draft.limits[key]);
    if (error) errors[`limits.${key}`] = error;
  }

  if (draft.profiles.length > MAX_MODEL_API_PROFILES) {
    errors._form = "too_many_profiles";
  }

  const idCounts = new Map<string, number>();
  for (const profile of draft.profiles) {
    const id = profile.id.trim();
    if (id.length > 0) idCounts.set(id, (idCounts.get(id) ?? 0) + 1);
  }

  for (const profile of draft.profiles) {
    const prefix = `profiles.${profile.key}`;
    const id = profile.id.trim();
    if (id.length === 0) {
      errors[`${prefix}.id`] = "required";
    } else if (!MODEL_API_PROFILE_ID_PATTERN.test(id)) {
      errors[`${prefix}.id`] = "invalid_profile_id";
    } else if ((idCounts.get(id) ?? 0) > 1) {
      errors[`${prefix}.id`] = "duplicate_profile_id";
    }

    const labelError = requiredName(profile.label);
    if (labelError) errors[`${prefix}.label`] = labelError;
    const modelError = requiredName(profile.model);
    if (modelError) errors[`${prefix}.model`] = modelError;

    if (profile.steps.length === 0) {
      errors[`${prefix}.steps`] = "steps_required";
    }

    for (const key of [
      "max_input_bytes",
      "max_output_tokens",
      "max_cost_per_call_micros",
    ] as const) {
      const error = requiredPositiveInt(profile[key]);
      if (error) errors[`${prefix}.${key}`] = error;
    }

    const profileCost = parsePositiveInt(profile.max_cost_per_call_micros);
    if (
      profileCost !== null &&
      tenantCost !== null &&
      profileCost > tenantCost
    ) {
      errors[`${prefix}.max_cost_per_call_micros`] = "cost_exceeds_limit";
    }
  }

  // Defaults must name an enabled profile that serves the step.
  const defaults = canonicalDefaults(draft.default_profiles);
  const profilesById = new Map<string, ProfileDraft>();
  for (const profile of draft.profiles) {
    const id = profile.id.trim();
    if (id.length > 0) profilesById.set(id, profile);
  }
  for (const step of MODEL_API_STEPS) {
    const profileId = defaults[step];
    if (!profileId) {
      if (options.requireDefaults) {
        errors[`default_profiles.${step}`] = "default_required";
      }
      continue;
    }
    const profile = profilesById.get(profileId);
    if (
      !profile ||
      !profile.enabled ||
      !profile.steps.includes(step)
    ) {
      errors[`default_profiles.${step}`] = "default_invalid";
    }
  }

  return errors;
}

/** Exact `PUT T` body shape (ARC-MUL-430 §3.2): trimmed strings, integers, supported steps only. */
export function buildSavePayload(draft: TenantDraft): TenantModelApiSavePayload {
  const limits: ModelApiLimitsInput = {
    max_concurrency: parsePositiveInt(draft.limits.max_concurrency) ?? 0,
    max_requests_per_minute:
      parsePositiveInt(draft.limits.max_requests_per_minute) ?? 0,
    max_cost_per_call_micros:
      parsePositiveInt(draft.limits.max_cost_per_call_micros) ?? 0,
  };
  const profiles: ModelApiProfileInput[] = draft.profiles.map((profile) => ({
    id: profile.id.trim(),
    label: profile.label.trim(),
    model: profile.model.trim(),
    steps: normalizeSteps(profile.steps),
    enabled: profile.enabled,
    max_input_bytes: parsePositiveInt(profile.max_input_bytes) ?? 0,
    max_output_tokens: parsePositiveInt(profile.max_output_tokens) ?? 0,
    max_cost_per_call_micros:
      parsePositiveInt(profile.max_cost_per_call_micros) ?? 0,
  }));
  return {
    base_url: draft.base_url.trim(),
    environment: draft.environment.trim(),
    egress_permit: draft.egress_permit,
    limits,
    default_profiles: canonicalDefaults(draft.default_profiles),
    profiles,
  };
}

/**
 * Stable fingerprint of the payload a draft would submit. Used for dirty
 * checks and to decide whether a retry can reuse its Idempotency-Key.
 */
export function draftSignature(draft: TenantDraft): string {
  return JSON.stringify(buildSavePayload(draft));
}

export function sameDraft(a: TenantDraft, b: TenantDraft): boolean {
  return draftSignature(a) === draftSignature(b);
}

/* ---------- 412 refresh-and-compare model ---------- */

export interface CompareValueRow<K extends string> {
  key: K;
  latest: string;
  draft: string;
  changed: boolean;
}

export interface CompareProfileRow {
  id: string;
  status: "added" | "removed" | "changed" | "unchanged";
  changedFields: string[];
  latest: ModelApiProfileInput | null;
  draft: ModelApiProfileInput | null;
}

export interface TenantDraftComparison {
  base_url: CompareValueRow<"base_url">;
  environment: CompareValueRow<"environment">;
  egress_permit: { latest: boolean; draft: boolean; changed: boolean };
  limits: CompareValueRow<keyof ModelApiLimitsInput>[];
  defaults: CompareValueRow<ModelApiStep>[];
  profiles: CompareProfileRow[];
  changedCount: number;
  hasChanges: boolean;
}

const PROFILE_COMPARE_FIELDS = [
  "label",
  "model",
  "steps",
  "enabled",
  "max_input_bytes",
  "max_output_tokens",
  "max_cost_per_call_micros",
] as const;

function normalizeProfile(profile: ModelApiProfileInput): ModelApiProfileInput {
  return {
    id: profile.id,
    label: profile.label,
    model: profile.model,
    steps: normalizeSteps(profile.steps),
    enabled: profile.enabled,
    max_input_bytes: profile.max_input_bytes,
    max_output_tokens: profile.max_output_tokens,
    max_cost_per_call_micros: profile.max_cost_per_call_micros,
  };
}

function profileFieldValue(
  profile: ModelApiProfileInput,
  field: (typeof PROFILE_COMPARE_FIELDS)[number],
): string | boolean | number | string[] {
  return profile[field];
}

function sameProfileField(
  field: (typeof PROFILE_COMPARE_FIELDS)[number],
  latest: ModelApiProfileInput,
  draft: ModelApiProfileInput,
): boolean {
  if (field === "steps") {
    return (
      JSON.stringify(normalizeSteps(latest.steps)) ===
      JSON.stringify(normalizeSteps(draft.steps))
    );
  }
  return profileFieldValue(latest, field) === profileFieldValue(draft, field);
}

/**
 * Describe what changed on the server since the draft's base revision so the
 * admin can compare before choosing latest or keeping their draft (§3.5 412).
 */
export function compareWithLatest(
  latestView: TenantModelApiView,
  draft: TenantDraft,
): TenantDraftComparison {
  const draftPayload = buildSavePayload(draft);
  const latestLimits = latestView.limits
    ? {
        max_concurrency: String(latestView.limits.max_concurrency),
        max_requests_per_minute: String(
          latestView.limits.max_requests_per_minute,
        ),
        max_cost_per_call_micros: String(
          latestView.limits.max_cost_per_call_micros,
        ),
      }
    : { max_concurrency: "", max_requests_per_minute: "", max_cost_per_call_micros: "" };
  const draftDefaults = draftPayload.default_profiles;
  const latestDefaults = canonicalDefaults(latestView.default_profiles);

  let changedCount = 0;

  const baseUrlChanged = latestView.base_url.trim() !== draftPayload.base_url;
  if (baseUrlChanged) changedCount += 1;
  const environmentChanged =
    latestView.environment.trim() !== draftPayload.environment;
  if (environmentChanged) changedCount += 1;
  const egressChanged = latestView.egress_permit !== draftPayload.egress_permit;
  if (egressChanged) changedCount += 1;

  const limits = (
    [
      "max_concurrency",
      "max_requests_per_minute",
      "max_cost_per_call_micros",
    ] as const
  ).map((key) => {
    const latest = latestLimits[key];
    const next = String(draftPayload.limits[key]);
    const changed = latest !== next;
    if (changed) changedCount += 1;
    return { key, latest, draft: next, changed };
  });

  const defaults = MODEL_API_STEPS.map((step) => {
    const latest = latestDefaults[step] ?? "";
    const next = draftDefaults[step] ?? "";
    const changed = latest !== next;
    if (changed) changedCount += 1;
    return { key: step, latest, draft: next, changed };
  });

  const latestProfiles = new Map(
    latestView.profiles.map((profile) => [
      profile.id,
      normalizeProfile(profile),
    ]),
  );
  const draftProfiles = new Map(
    draftPayload.profiles.map((profile) => [profile.id, normalizeProfile(profile)]),
  );
  const profileIds: string[] = [];
  for (const id of latestProfiles.keys()) profileIds.push(id);
  for (const id of draftProfiles.keys()) {
    if (!latestProfiles.has(id)) profileIds.push(id);
  }

  const profiles: CompareProfileRow[] = profileIds.map((id) => {
    const latest = latestProfiles.get(id) ?? null;
    const draftProfile = draftProfiles.get(id) ?? null;
    if (latest && !draftProfile) {
      changedCount += 1;
      return { id, status: "removed", changedFields: [], latest, draft: null };
    }
    if (!latest && draftProfile) {
      changedCount += 1;
      return { id, status: "added", changedFields: [], latest: null, draft: draftProfile };
    }
    if (latest && draftProfile) {
      const changedFields = PROFILE_COMPARE_FIELDS.filter(
        (field) => !sameProfileField(field, latest, draftProfile),
      );
      if (changedFields.length > 0) {
        changedCount += 1;
        return {
          id,
          status: "changed",
          changedFields: [...changedFields],
          latest,
          draft: draftProfile,
        };
      }
      return { id, status: "unchanged", changedFields: [], latest, draft: draftProfile };
    }
    return { id, status: "unchanged", changedFields: [], latest: null, draft: null };
  });

  return {
    base_url: {
      key: "base_url",
      latest: latestView.base_url.trim(),
      draft: draftPayload.base_url,
      changed: baseUrlChanged,
    },
    environment: {
      key: "environment",
      latest: latestView.environment.trim(),
      draft: draftPayload.environment,
      changed: environmentChanged,
    },
    egress_permit: {
      latest: latestView.egress_permit,
      draft: draftPayload.egress_permit,
      changed: egressChanged,
    },
    limits,
    defaults,
    profiles,
    changedCount,
    hasChanges: changedCount > 0,
  };
}
