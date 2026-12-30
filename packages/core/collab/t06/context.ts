import { formatValue } from "./events";

/**
 * Normalizers for the task context pack (`GET /context`). The contract fixes
 * the top-level shape `{principal, refs, relations, valid_at}` while the
 * contents of `refs`/`relations` are extensible across slices, so the view
 * renders both the known semantic groups and any extra keys generically.
 */

export type ContextSectionKey =
  | "requirement"
  | "solution"
  | "acceptance"
  | "decision"
  | "handover"
  | "evidence"
  | "other";

export interface ContextField {
  key: string;
  value: string;
}

export interface ContextRefRow {
  section: ContextSectionKey;
  kind: string;
  label: string;
  id: string;
  fields: ContextField[];
  raw: unknown;
}

export interface ContextRelationRow {
  type: string;
  source: string;
  sourceKind: string;
  target: string;
  targetKind: string;
  validFrom: string;
  validTo: string;
  fields: ContextField[];
  raw: unknown;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function asText(value: unknown): string {
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  return "";
}

export function contextSectionFor(key: string): ContextSectionKey {
  const lower = (key ?? "").toLowerCase();
  if (/requirement|baseline|需求/.test(lower)) return "requirement";
  if (/solution|方案/.test(lower)) return "solution";
  if (/acceptance|criteria|验收/.test(lower)) return "acceptance";
  if (/decision|change|decision_history|决策|变更/.test(lower)) return "decision";
  if (/handover|交接/.test(lower)) return "handover";
  if (/evidence|proof|attachment|artifact|test|证据/.test(lower)) return "evidence";
  return "other";
}

const LABEL_KEYS = ["title", "name", "label", "summary", "criteria", "description", "text"];
const ID_KEYS = ["id", "ref", "uuid", "stable_id", "baseline_id", "requirement_id", "story_id", "solution_id", "handover_id"];

function pickText(record: Record<string, unknown>, keys: string[]): string {
  for (const key of keys) {
    const value = asText(record[key]);
    if (value.trim()) return value.trim();
  }
  return "";
}

function fieldsOf(record: Record<string, unknown>, exclude: string[]): ContextField[] {
  const skip = new Set(exclude);
  return Object.entries(record)
    .filter(([key, value]) => !skip.has(key) && value !== null && value !== undefined && value !== "")
    .map(([key, value]) => ({ key, value: formatValue(value) }));
}

function objectRow(
  section: ContextSectionKey,
  kind: string,
  record: Record<string, unknown>,
  fallbackLabel = "",
): ContextRefRow {
  const id = pickText(record, ID_KEYS);
  const label = pickText(record, LABEL_KEYS) || fallbackLabel || id || kind;
  const fields = fieldsOf(record, [...LABEL_KEYS, ...ID_KEYS]);
  return { section, kind, label, id, fields, raw: record };
}

function rowsForValue(section: ContextSectionKey, kind: string, value: unknown): ContextRefRow[] {
  if (value === null || value === undefined) return [];
  if (Array.isArray(value)) {
    return value.flatMap((item) => rowsForValue(section, kind, item));
  }
  if (isRecord(value)) {
    // A nested map such as `{ requirement: { id, title } }` appears when the
    // caller wraps one section per key; a plain entity record is one row.
    const looksLikeEntity = [...ID_KEYS, ...LABEL_KEYS].some((key) => key in value);
    if (looksLikeEntity) {
      return [objectRow(section, kind, value)];
    }
    const entries = Object.entries(value);
    if (entries.length === 0) return [];
    return entries.flatMap(([key, child]) => {
      const childSection = contextSectionFor(`${kind}.${key}`);
      const sectionKey = childSection === "other" ? section : childSection;
      if (isRecord(child) || Array.isArray(child)) {
        return rowsForValue(sectionKey, key, child);
      }
      if (child === null || child === undefined || child === "") return [];
      return [
        {
          section: sectionKey,
          kind: key,
          label: key,
          id: formatValue(child),
          fields: [],
          raw: { [key]: child },
        },
      ];
    });
  }
  const text = formatValue(value);
  if (!text.trim()) return [];
  return [{ section, kind, label: text, id: "", fields: [], raw: value }];
}

/** Normalize `refs` (array, object, or nested map) into displayable rows. */
export function normalizeContextRefs(refs: unknown): ContextRefRow[] {
  if (refs === null || refs === undefined) return [];
  if (Array.isArray(refs)) {
    return refs.flatMap((item, index) => {
      if (isRecord(item)) {
        const kind = asText(item.kind) || asText(item.type) || asText(item.category) || "ref";
        const section = contextSectionFor(kind);
        const row = objectRow(section, kind, item, `#${index + 1}`);
        return [row];
      }
      const text = formatValue(item);
      if (!text.trim()) return [];
      return [{ section: "other" as const, kind: "ref", label: text, id: "", fields: [], raw: item }];
    });
  }
  if (isRecord(refs)) {
    return Object.entries(refs).flatMap(([key, value]) => {
      const section = contextSectionFor(key);
      return rowsForValue(section, key, value);
    });
  }
  const text = formatValue(refs);
  return text.trim() ? [{ section: "other", kind: "ref", label: text, id: "", fields: [], raw: refs }] : [];
}

function relationRow(raw: unknown, fallbackType = ""): ContextRelationRow | null {
  if (isRecord(raw)) {
    const type =
      asText(raw.type) || asText(raw.kind) || asText(raw.relation) || asText(raw.predicate) || fallbackType || "relation";
    const sourceKind = asText(raw.src_kind) || asText(raw.source_kind) || asText(raw.source_kind_name) || "";
    const targetKind = asText(raw.dst_kind) || asText(raw.target_kind) || asText(raw.target_kind_name) || "";
    const source =
      asText(raw.source) ||
      asText(raw.source_id) ||
      asText(raw.src_id) ||
      asText(raw.from) ||
      asText(raw.from_id) ||
      asText(raw.subject_id) ||
      asText(raw.subject) ||
      "";
    const target =
      asText(raw.target) ||
      asText(raw.target_id) ||
      asText(raw.dst_id) ||
      asText(raw.to) ||
      asText(raw.to_id) ||
      asText(raw.object_id) ||
      asText(raw.object) ||
      "";
    const validFrom = asText(raw.valid_from) || asText(raw.validFrom) || asText(raw.from_time) || "";
    const validTo = asText(raw.valid_to) || asText(raw.validTo) || asText(raw.to_time) || "";
    const skip = [
      "id",
      "type",
      "kind",
      "relation",
      "predicate",
      "source",
      "source_id",
      "source_kind",
      "source_kind_name",
      "src_kind",
      "src_id",
      "from",
      "from_id",
      "subject_id",
      "subject",
      "target",
      "target_id",
      "target_kind",
      "target_kind_name",
      "dst_kind",
      "dst_id",
      "to",
      "to_id",
      "object_id",
      "object",
      "valid_from",
      "validFrom",
      "from_time",
      "valid_to",
      "validTo",
      "to_time",
    ];
    return {
      type,
      source,
      sourceKind,
      target,
      targetKind,
      validFrom,
      validTo,
      fields: fieldsOf(raw, skip),
      raw,
    };
  }
  const text = formatValue(raw);
  if (!text.trim()) return null;
  return {
    type: fallbackType || "relation",
    source: "",
    sourceKind: "",
    target: text,
    targetKind: "",
    validFrom: "",
    validTo: "",
    fields: [],
    raw,
  };
}

/** Normalize `relations` (array or map) into displayable rows. */
export function normalizeContextRelations(relations: unknown): ContextRelationRow[] {
  if (relations === null || relations === undefined) return [];
  if (Array.isArray(relations)) {
    return relations
      .map((item) => relationRow(item))
      .filter((row): row is ContextRelationRow => row !== null);
  }
  if (isRecord(relations)) {
    return Object.entries(relations).flatMap(([key, value]) => {
      if (Array.isArray(value)) {
        return value
          .map((item) => relationRow(item, key))
          .filter((row): row is ContextRelationRow => row !== null);
      }
      const row = relationRow(value, key);
      return row ? [row] : [];
    });
  }
  const row = relationRow(relations);
  return row ? [row] : [];
}

export function contextPrincipalFields(principal: Record<string, unknown>): ContextField[] {
  return Object.entries(principal)
    .filter(([, value]) => value !== null && value !== undefined && value !== "")
    .map(([key, value]) => ({ key, value: formatValue(value) }));
}

export const CONTEXT_REF_SECTIONS: ContextSectionKey[] = [
  "requirement",
  "solution",
  "acceptance",
  "decision",
  "handover",
  "evidence",
  "other",
];

const RFC3339_WITH_ZONE_RE =
  /^(\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?([Zz]|[+-]\d{2}:?\d{2})$/;

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

function normalizeRfc3339Instant(trimmed: string): string | null {
  const match = RFC3339_WITH_ZONE_RE.exec(trimmed);
  if (!match) return null;
  const [
    ,
    yearText = "",
    monthText = "",
    dayText = "",
    hourText = "",
    minuteText = "",
    secondText = "",
    fraction = "",
    zone = "Z",
  ] = match;
  const year = Number(yearText);
  const month = Number(monthText);
  const day = Number(dayText);
  const hour = Number(hourText);
  const minute = Number(minuteText);
  const second = Number(secondText);
  const baseMs = Date.UTC(year, month - 1, day, hour, minute, second);
  if (!Number.isFinite(baseMs)) return null;
  const base = new Date(baseMs);
  // Reject calendar values that Date.UTC would silently roll over.
  if (
    base.getUTCFullYear() !== year ||
    base.getUTCMonth() !== month - 1 ||
    base.getUTCDate() !== day ||
    base.getUTCHours() !== hour ||
    base.getUTCMinutes() !== minute ||
    base.getUTCSeconds() !== second
  ) {
    return null;
  }
  let epochSeconds = baseMs / 1000;
  if (zone !== "Z" && zone !== "z") {
    const sign = zone[0] === "-" ? -1 : 1;
    const digits = zone.slice(1).replace(":", "");
    const offsetHours = Number(digits.slice(0, 2));
    const offsetMinutes = Number(digits.slice(2, 4));
    if (offsetHours > 23 || offsetMinutes > 59) return null;
    epochSeconds -= sign * (offsetHours * 3600 + offsetMinutes * 60);
  }
  const utc = new Date(epochSeconds * 1000);
  // Preserve sub-millisecond precision; only pad short fractions to ms so
  // timestamp comparisons stay at least millisecond precision.
  const fractional = fraction ? fraction.padEnd(3, "0") : "000";
  return `${utc.getUTCFullYear()}-${pad2(utc.getUTCMonth() + 1)}-${pad2(utc.getUTCDate())}T${pad2(utc.getUTCHours())}:${pad2(utc.getUTCMinutes())}:${pad2(utc.getUTCSeconds())}.${fractional}Z`;
}

/**
 * Normalize a date or date-time input to the RFC3339 UTC timestamp expected by
 * `GET /context?as_of=`. A date-only value means the end of that UTC day so a
 * reviewer picking a day sees everything valid through it. RFC3339 inputs keep
 * their sub-millisecond fractional precision (the server accepts RFC3339Nano).
 */
export function asOfIso(value: string | null | undefined): string | undefined {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return undefined;
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) return `${trimmed}T23:59:59.999Z`;
  const normalized = normalizeRfc3339Instant(trimmed);
  if (normalized) return normalized;
  const parsed = new Date(trimmed);
  if (Number.isNaN(parsed.getTime())) return trimmed;
  return parsed.toISOString();
}
