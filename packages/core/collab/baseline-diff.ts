import { serializeRole } from "./schema";
import type {
  AcceptanceRef,
  Baseline,
  BaselineComparison,
  BaselineComparisonRow,
  BaselineFieldKey,
  BaselineRole,
  BaselineSnapshot,
  ChangeDelta,
} from "./types";

export const BASELINE_FIELD_LABEL_KEYS: Record<BaselineFieldKey, string> = {
  title: "fields.title",
  goal: "fields.goal",
  target: "fields.target",
  scope_boundary: "fields.scope_boundary",
  acceptance_criteria: "fields.acceptance_criteria",
  priority: "fields.priority",
  constraints: "fields.constraints",
  roles: "fields.roles",
  dependency_risks: "fields.dependency_risks",
  expected_at: "fields.expected_at",
};

export const BASELINE_FIELD_ORDER: BaselineFieldKey[] = [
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

function roleLabel(role: BaselineRole): string {
  if (typeof role === "string") return role;
  const users = role.users ?? [];
  return users.length > 0 ? `${role.role}: ${users.join(", ")}` : role.role;
}

export function snapshotValue(snapshot: BaselineSnapshot, field: BaselineFieldKey): string {
  switch (field) {
    case "title":
      return snapshot.title;
    case "goal":
      return snapshot.goal;
    case "target":
      return snapshot.target;
    case "scope_boundary":
      return snapshot.scope_boundary;
    case "acceptance_criteria":
      return snapshot.acceptance_criteria.join("\n");
    case "priority":
      return snapshot.priority;
    case "constraints":
      return snapshot.constraints.join("\n");
    case "roles":
      return snapshot.roles.map(roleLabel).join("\n");
    case "dependency_risks":
      return snapshot.dependency_risks.join("\n");
    case "expected_at":
      return snapshot.expected_at;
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
  const rows: BaselineComparisonRow[] = BASELINE_FIELD_ORDER.map((field) => {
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

function cloneRole(role: BaselineRole): BaselineRole {
  if (typeof role === "string") return role;
  return { role: role.role, users: [...(role.users ?? [])] };
}

export function cloneSnapshot(snapshot: BaselineSnapshot): BaselineSnapshot {
  return {
    title: snapshot.title,
    goal: snapshot.goal,
    target: snapshot.target,
    scope_boundary: snapshot.scope_boundary,
    acceptance_criteria: [...snapshot.acceptance_criteria],
    priority: snapshot.priority,
    constraints: [...snapshot.constraints],
    roles: snapshot.roles.map(cloneRole),
    dependency_risks: [...snapshot.dependency_risks],
    expected_at: snapshot.expected_at,
  };
}

export function valuesEqual(field: BaselineFieldKey, before: unknown, after: unknown): boolean {
  if (field === "acceptance_criteria" || field === "constraints" || field === "dependency_risks") {
    return normalizeForCompare((before as string[]).join("\n")) === normalizeForCompare((after as string[]).join("\n"));
  }
  if (field === "roles") {
    const b = (before as BaselineRole[]).map((role) => roleLabel(role));
    const a = (after as BaselineRole[]).map((role) => roleLabel(role));
    return normalizeForCompare(b.join("\n")) === normalizeForCompare(a.join("\n"));
  }
  return normalizeForCompare(String(before ?? "")) === normalizeForCompare(String(after ?? ""));
}

/** Build the canonical partial delta object sent to the server. */
export function buildChangeDelta(
  source: BaselineSnapshot,
  proposed: Partial<BaselineSnapshot> & { acceptance_refs?: AcceptanceRef[] },
): ChangeDelta {
  const delta: ChangeDelta = {};
  for (const field of BASELINE_FIELD_ORDER) {
    if (!(field in proposed)) continue;
    const next = proposed[field];
    if (next === undefined) continue;
    if (valuesEqual(field, source[field], next)) continue;
    if (field === "roles") {
      (delta as Record<string, unknown>).roles = (next as BaselineRole[]).map(serializeRole);
    } else {
      (delta as Record<string, unknown>)[field] = next;
    }
  }
  if (proposed.acceptance_refs !== undefined) {
    delta.acceptance_refs = proposed.acceptance_refs;
  }
  return delta;
}

export interface DeltaFieldChange {
  field: BaselineFieldKey;
  before: string;
  after: string;
  changed: boolean;
}

/** Human-readable changed field rows derived from source snapshot + partial delta. */
export function buildDeltaFields(source: BaselineSnapshot, proposed: Partial<BaselineSnapshot>): DeltaFieldChange[] {
  const delta = buildChangeDelta(source, proposed);
  return describeDelta(source, delta);
}

export function describeDelta(source: BaselineSnapshot | null, delta: ChangeDelta): DeltaFieldChange[] {
  const rows: DeltaFieldChange[] = [];
  for (const field of BASELINE_FIELD_ORDER) {
    if (!(field in delta)) continue;
    const afterValue = (delta as Record<string, unknown>)[field];
    if (afterValue === undefined) continue;
    const afterSnapshot = source
      ? ({ ...source, [field]: afterValue } as BaselineSnapshot)
      : ({ ...emptySnapshot(), [field]: afterValue } as BaselineSnapshot);
    const after = snapshotValue(afterSnapshot, field);
    const before = source ? snapshotValue(source, field) : "";
    rows.push({
      field,
      before,
      after,
      changed: !source || normalizeForCompare(before) !== normalizeForCompare(after),
    });
  }
  return rows;
}

export function deltaFieldLabelKey(field: string): string {
  return BASELINE_FIELD_LABEL_KEYS[field as BaselineFieldKey] ?? "fields.goal";
}

export function diffCountLabel(delta: ChangeDelta): number {
  let count = 0;
  for (const field of BASELINE_FIELD_ORDER) {
    if (field in delta) count += 1;
  }
  if (delta.acceptance_refs !== undefined) count += 1;
  return count;
}

function emptySnapshot(): BaselineSnapshot {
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

/** Apply a canonical partial delta to the source snapshot. */
export function applyDeltaToSnapshot(source: BaselineSnapshot, delta: ChangeDelta): BaselineSnapshot {
  const next = cloneSnapshot(source);
  for (const field of BASELINE_FIELD_ORDER) {
    const value = (delta as Record<string, unknown>)[field];
    if (value === undefined) continue;
    (next as unknown as Record<string, unknown>)[field] = value;
  }
  return next;
}

/** Value string for the snapshot form field. */
export function snapshotFormValue(snapshot: BaselineSnapshot, field: BaselineFieldKey): string {
  return snapshotValue(snapshot, field);
}

export function formatDeltaDisplay(_field: BaselineFieldKey, value: string): string {
  return value;
}

export function formatDeltaValue(field: BaselineFieldKey, value: string): string {
  return formatDeltaDisplay(field, value);
}
