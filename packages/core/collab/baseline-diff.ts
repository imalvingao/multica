import type {
  Baseline,
  BaselineComparison,
  BaselineComparisonRow,
  BaselineFieldKey,
  BaselineSnapshot,
  ChangeDelta,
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

export function formatDeltaValue(field: BaselineFieldKey, value: string): string {
  switch (field) {
    case "constraints":
    case "acceptance_criteria":
    case "dependencies_risks":
      return value
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter(Boolean)
        .join("\n");
    case "roles":
      return value.trim();
    default:
      return value.trim();
  }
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
    fields.push({ field, before, after: formatDeltaValue(field, after) });
  }
  return fields;
}

export function deltaFieldLabelKey(field: BaselineFieldKey): string {
  return BASELINE_FIELD_LABEL_KEYS[field] ?? "fields.objective";
}

export function diffCountLabel(delta: ChangeDelta): number {
  return delta.fields.length;
}

function splitList(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
}

function parseRoles(value: string) {
  return splitList(value)
    .map((line) => {
      const idx = line.search(/[:=：]/);
      if (idx <= 0) return null;
      const role = line.slice(0, idx).trim();
      const assignee = line.slice(idx + 1).trim();
      return role && assignee ? { role, assignee } : null;
    })
    .filter((item): item is { role: string; assignee: string } => item !== null);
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
    switch (change.field) {
      case "objective":
        next.objective = change.after;
        break;
      case "scope_boundary":
        next.scope_boundary = change.after;
        break;
      case "acceptance_criteria":
        next.acceptance_criteria = splitList(change.after);
        break;
      case "priority":
        next.priority = change.after;
        break;
      case "constraints":
        next.constraints = splitList(change.after);
        break;
      case "roles":
        next.roles = parseRoles(change.after);
        break;
      case "dependencies_risks":
        next.dependencies_risks = splitList(change.after);
        break;
      case "expected_at":
        next.expected_at = change.after;
        break;
      case "handover_target":
        next.handover_target = parseHandoverTarget(change.after);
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
