import type {
  Baseline,
  BaselineComparison,
  BaselineComparisonRow,
  BaselineFieldKey,
  BaselineSnapshot,
  ChangeDelta,
  HandoverTarget,
  RoleAssignment,
} from "./types";

export const BASELINE_FIELD_LABEL_KEYS: Record<BaselineFieldKey, string> = {
  objective: "fields.objective",
  scope_boundary: "fields.scope_boundary",
  acceptance_criteria: "fields.acceptance_criteria",
  priority: "fields.priority",
  constraints: "fields.constraints",
  roles: "fields.roles",
  dependencies_risks: "fields.dependencies_risks",
  expected_at: "fields.expected_at",
  handover_target: "fields.handover_target",
};

const ORDER: BaselineFieldKey[] = [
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

export function snapshotValue(snapshot: BaselineSnapshot, field: BaselineFieldKey): string {
  switch (field) {
    case "objective":
      return snapshot.objective;
    case "scope_boundary":
      return snapshot.scope_boundary;
    case "acceptance_criteria":
      return snapshot.acceptance_criteria.join("\n");
    case "priority":
      return snapshot.priority;
    case "constraints":
      return snapshot.constraints.join("\n");
    case "roles":
      return snapshot.roles.map((role) => `${role.role}: ${role.assignee}`).join("\n");
    case "dependencies_risks":
      return snapshot.dependencies_risks.join("\n");
    case "expected_at":
      return snapshot.expected_at;
    case "handover_target": {
      const parts: string[] = [];
      if (snapshot.handover_target.project_id) parts.push(`project: ${snapshot.handover_target.project_id}`);
      if (snapshot.handover_target.scope) parts.push(`scope: ${snapshot.handover_target.scope}`);
      return parts.join(" / ");
    }
  }
}

/**
 * Reversible encoding for a baseline field inside a change delta. Scalar text
 * fields stay plain strings; arrays and objects are JSON so commas, newlines
 * and colons inside values survive the round trip.
 */
export function encodeSnapshotFieldValue(snapshot: BaselineSnapshot, field: BaselineFieldKey): string {
  switch (field) {
    case "acceptance_criteria":
      return JSON.stringify(snapshot.acceptance_criteria);
    case "constraints":
      return JSON.stringify(snapshot.constraints);
    case "roles":
      return JSON.stringify(snapshot.roles);
    case "dependencies_risks":
      return JSON.stringify(snapshot.dependencies_risks);
    case "handover_target":
      return JSON.stringify(snapshot.handover_target);
    default:
      return snapshotValue(snapshot, field);
  }
}

function snapshotOf(input: Baseline | BaselineSnapshot): BaselineSnapshot {
  return "snapshot" in input ? input.snapshot : input;
}

function normalizeForCompare(value: string): string {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .join("\n");
}

export function compareBaselines(before: Baseline | BaselineSnapshot, after: Baseline | BaselineSnapshot): BaselineComparison {
  const beforeSnapshot = snapshotOf(before);
  const afterSnapshot = snapshotOf(after);
  const rows: BaselineComparisonRow[] = ORDER.map((field) => {
    const beforeValue = snapshotValue(beforeSnapshot, field);
    const afterValue = snapshotValue(afterSnapshot, field);
    return {
      field,
      labelKey: BASELINE_FIELD_LABEL_KEYS[field],
      before: beforeValue,
      after: afterValue,
      changed: normalizeForCompare(beforeValue) !== normalizeForCompare(afterValue),
    };
  });
  return {
    rows,
    changedCount: rows.filter((row) => row.changed).length,
  };
}

function splitList(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
}

function parseRoles(value: string): RoleAssignment[] {
  return splitList(value)
    .map((line) => {
      const idx = line.search(/[:=：]/);
      if (idx <= 0) return null;
      const role = line.slice(0, idx).trim();
      const assignee = line.slice(idx + 1).trim();
      return role && assignee ? { role, assignee } : null;
    })
    .filter((item): item is RoleAssignment => item !== null);
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function parseCanonicalRoles(value: unknown): RoleAssignment[] | null {
  if (!Array.isArray(value)) return null;
  const roles: RoleAssignment[] = [];
  for (const item of value) {
    if (!isPlainRecord(item)) return null;
    if (Object.keys(item).some((key) => key !== "role" && key !== "assignee")) return null;
    if (typeof item.role !== "string" || typeof item.assignee !== "string") return null;
    roles.push({ role: item.role, assignee: item.assignee });
  }
  return roles;
}

function parseCanonicalHandoverTarget(value: unknown): HandoverTarget | null {
  if (!isPlainRecord(value)) return null;
  if (Object.keys(value).some((key) => key !== "project_id" && key !== "scope")) return null;
  const target: HandoverTarget = {};
  if ("project_id" in value) {
    if (typeof value.project_id !== "string") return null;
    if (value.project_id) target.project_id = value.project_id;
  }
  if ("scope" in value) {
    if (typeof value.scope !== "string") return null;
    if (value.scope) target.scope = value.scope;
  }
  return target;
}

export interface ParsedDeltaFieldValue {
  /** Decoded value: string for scalar fields, typed arrays/objects otherwise. */
  value: string | string[] | RoleAssignment[] | HandoverTarget;
  /** True only for the canonical JSON encoding used on writes. */
  canonical: boolean;
}

/**
 * Parse a delta field's `after` value. Canonical JSON values are marked
 * `canonical`; legacy line/text forms are still decoded for read compatibility
 * but never accepted on strict writes.
 */
export function parseDeltaFieldValue(
  field: BaselineFieldKey,
  raw: string,
): ParsedDeltaFieldValue | null {
  switch (field) {
    case "acceptance_criteria":
    case "constraints":
    case "dependencies_risks": {
      try {
        const parsed = JSON.parse(raw) as unknown;
        if (Array.isArray(parsed) && parsed.every((item) => typeof item === "string")) {
          return { value: parsed, canonical: true };
        }
      } catch {
        // Fall through to the historical line-separated representation.
      }
      return { value: splitList(raw), canonical: false };
    }
    case "roles": {
      try {
        const parsed = JSON.parse(raw) as unknown;
        const roles = parseCanonicalRoles(parsed);
        if (roles) return { value: roles, canonical: true };
      } catch {
        // Fall through to the historical role line representation.
      }
      return { value: parseRoles(raw), canonical: false };
    }
    case "handover_target": {
      try {
        const parsed = JSON.parse(raw) as unknown;
        const target = parseCanonicalHandoverTarget(parsed);
        if (target) return { value: target, canonical: true };
      } catch {
        // Fall through to the text form below.
      }
      return { value: parseHandoverTarget(raw), canonical: false };
    }
    default:
      return { value: raw, canonical: true };
  }
}

/**
 * Validate and canonicalize a delta field value for writes. Returns null when
 * the value is missing a reversible encoding for arrays/objects.
 */
export function normalizeDeltaEncodedValue(field: BaselineFieldKey, raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  const parsed = parseDeltaFieldValue(field, raw);
  if (!parsed || !parsed.canonical) return null;
  switch (field) {
    case "acceptance_criteria":
    case "constraints":
    case "dependencies_risks":
      return JSON.stringify(parsed.value);
    case "roles":
      return JSON.stringify(parsed.value);
    case "handover_target":
      return JSON.stringify(parsed.value);
    default:
      return raw;
  }
}

/** Human-readable display value for a delta field (decodes canonical JSON). */
export function formatDeltaDisplay(field: BaselineFieldKey, raw: string): string {
  const parsed = parseDeltaFieldValue(field, raw);
  if (!parsed) return raw;
  switch (field) {
    case "acceptance_criteria":
    case "constraints":
    case "dependencies_risks":
      return (parsed.value as string[]).join("\n");
    case "roles":
      return (parsed.value as RoleAssignment[]).map((role) => `${role.role}: ${role.assignee}`).join("\n");
    case "handover_target": {
      const target = parsed.value as HandoverTarget;
      const parts = [
        target.project_id ? `project: ${target.project_id}` : "",
        target.scope ? `scope: ${target.scope}` : "",
      ].filter(Boolean);
      return parts.join(" / ");
    }
    default:
      return String(parsed.value);
  }
}

export function formatDeltaValue(field: BaselineFieldKey, value: string): string {
  return formatDeltaDisplay(field, value);
}

/** Build a delta entry list from a proposed snapshot and the source baseline. */
export function buildDeltaFields(source: BaselineSnapshot, proposed: Partial<BaselineSnapshot>): ChangeDelta["fields"] {
  const fields: ChangeDelta["fields"] = [];
  for (const field of ORDER) {
    if (!(field in proposed)) continue;
    const before = snapshotValue(source, field);
    const nextSnapshot = { ...source, ...proposed } as BaselineSnapshot;
    const after = snapshotValue(nextSnapshot, field);
    if (normalizeForCompare(before) === normalizeForCompare(after)) continue;
    fields.push({
      field,
      before: encodeSnapshotFieldValue(source, field),
      after: encodeSnapshotFieldValue(nextSnapshot, field),
    });
  }
  return fields;
}

export function deltaFieldLabelKey(field: BaselineFieldKey): string {
  return BASELINE_FIELD_LABEL_KEYS[field] ?? "fields.objective";
}

export function diffCountLabel(delta: ChangeDelta): number {
  return delta.fields.length;
}

/**
 * Reconstruct the proposed snapshot of a change request by applying its delta
 * fields on top of the source baseline snapshot. Used to prefill the edit form
 * and to show the before/after comparison for a pending change.
 */
export function applyDeltaToSnapshot(source: BaselineSnapshot, delta: ChangeDelta): BaselineSnapshot {
  const next: BaselineSnapshot = {
    ...source,
    acceptance_criteria: [...source.acceptance_criteria],
    constraints: [...source.constraints],
    roles: source.roles.map((role) => ({ ...role })),
    dependencies_risks: [...source.dependencies_risks],
    handover_target: { ...source.handover_target },
  };
  for (const change of delta.fields) {
    const parsed = parseDeltaFieldValue(change.field, change.after);
    if (!parsed) continue;
    switch (change.field) {
      case "objective":
        next.objective = parsed.value as string;
        break;
      case "scope_boundary":
        next.scope_boundary = parsed.value as string;
        break;
      case "acceptance_criteria":
        next.acceptance_criteria = parsed.value as string[];
        break;
      case "priority":
        next.priority = parsed.value as string;
        break;
      case "constraints":
        next.constraints = parsed.value as string[];
        break;
      case "roles":
        next.roles = parsed.value as RoleAssignment[];
        break;
      case "dependencies_risks":
        next.dependencies_risks = parsed.value as string[];
        break;
      case "expected_at":
        next.expected_at = parsed.value as string;
        break;
      case "handover_target":
        next.handover_target = parsed.value as HandoverTarget;
        break;
    }
  }
  return next;
}

/** Value string for the snapshot form field, matching what the delta stores. */
export function snapshotFormValue(snapshot: BaselineSnapshot, field: BaselineFieldKey): string {
  if (field === "handover_target") {
    const parts = [
      snapshot.handover_target.project_id ? `project_id: ${snapshot.handover_target.project_id}` : "",
      snapshot.handover_target.scope ? `scope: ${snapshot.handover_target.scope}` : "",
    ].filter(Boolean);
    return parts.join("\n");
  }
  return snapshotValue(snapshot, field);
}

export function parseHandoverTarget(value: string): BaselineSnapshot["handover_target"] {
  const trimmed = value.trim();
  if (!trimmed) return {};
  try {
    const parsed = JSON.parse(trimmed) as unknown;
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      const rec = parsed as Record<string, unknown>;
      return {
        ...(typeof rec.project_id === "string" && rec.project_id ? { project_id: rec.project_id } : {}),
        ...(typeof rec.scope === "string" && rec.scope ? { scope: rec.scope } : {}),
      };
    }
  } catch {
    // Not JSON; fall through to the key/value form.
  }
  const target: BaselineSnapshot["handover_target"] = {};
  const parts = trimmed.split(/[\n/]/).map((part) => part.trim()).filter(Boolean);
  for (const part of parts) {
    const idx = part.search(/[:=]/);
    if (idx <= 0) continue;
    const key = part.slice(0, idx).trim().toLowerCase();
    const val = part.slice(idx + 1).trim();
    if (!val) continue;
    if (key === "project" || key === "project_id") target.project_id = val;
    if (key === "scope") target.scope = val;
  }
  if (!target.project_id && !target.scope) return { scope: trimmed };
  return target;
}
