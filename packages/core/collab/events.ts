import type { CollabEvent } from "./schema";

/**
 * Presentation and filtering helpers for the shared process event timeline.
 * These functions are pure and framework-free so both the web/desktop views
 * and the contract-mock tests classify events identically.
 */

export const COLLAB_ENTITY_TYPES = [
  "requirement",
  "epic",
  "story",
  "iteration",
  "release",
  "acceptance",
  "handover",
  "baseline",
  "issue",
  "run",
  "pr",
] as const;
export type CollabEntityType = (typeof COLLAB_ENTITY_TYPES)[number];

export interface ParsedStreamId {
  entityType: string;
  entityId: string;
  raw: string;
}

/** `stream_id` is `<object_type>:<stable_id>` per contract §10. */
export function parseStreamId(streamId: string): ParsedStreamId {
  const raw = streamId ?? "";
  const idx = raw.indexOf(":");
  if (idx < 0) return { entityType: raw, entityId: "", raw };
  return { entityType: raw.slice(0, idx), entityId: raw.slice(idx + 1), raw };
}

export function eventKey(event: CollabEvent): string {
  if (event.event_id) return event.event_id;
  return `${event.stream_id}:${event.seq}:${event.occurred_at}:${event.type}`;
}

// Event-type classification. Keys are resolved through the `collab` i18n
// namespace's `eventType.*` map; unknown server types keep rendering raw.
const EVENT_TYPE_KEYS: Record<string, string> = {
  "demand.baseline.confirmed": "demandBaselineConfirmed",
  "handover.accepted": "handoverAccepted",
  "planning.iteration.changed": "planningIterationChanged",
  "planning.release.changed": "planningReleaseChanged",
  "delivery.progress.changed": "deliveryProgressChanged",
  "delivery.acceptance.changed": "deliveryAcceptanceChanged",
  "delivery.merge.changed": "deliveryMergeChanged",
  "sync.failed": "syncFailed",
  "agent.blocked": "agentBlocked",
  "agent.failed": "agentFailed",
};

export function eventTypeKey(type: string): string | null {
  return EVENT_TYPE_KEYS[type] ?? null;
}

export type CollabEventCategory = "baseline" | "handover" | "planning" | "delivery" | "failure" | "other";

export function eventCategory(type: string): CollabEventCategory {
  if (type.startsWith("demand.baseline")) return "baseline";
  if (type.startsWith("handover.")) return "handover";
  if (type.startsWith("planning.")) return "planning";
  if (type.startsWith("delivery.")) return "delivery";
  if (failureKindFromType(type)) return "failure";
  return "other";
}

export function eventSourceKey(source: string): string | null {
  if (source === "demand") return "demand";
  if (source === "execution") return "execution";
  return null;
}

export function eventActorTypeKey(type: string): string | null {
  if (type === "user" || type === "agent" || type === "system") return type;
  return null;
}

// ---------------------------------------------------------------------------
// Failure observability (P2-NFR-06)
// ---------------------------------------------------------------------------

export type FailureKind =
  | "sync_failed"
  | "role_unmapped"
  | "agent_blocked"
  | "agent_failed"
  | "blocked"
  | "failed";

const FAILURE_STATUS_VALUES = new Set([
  "failed",
  "error",
  "blocked",
  "sync_failed",
  "blocked_unmapped",
  "unmapped",
]);

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

function readString(obj: Record<string, unknown>, keys: string[]): string | null {
  for (const key of keys) {
    const value = obj[key];
    if (typeof value === "string" && value.trim().length > 0) return value.trim();
  }
  return null;
}

function failureKindFromType(type: string): FailureKind | null {
  const lower = (type ?? "").toLowerCase();
  if (!lower) return null;
  if (lower.includes("unmapped") || lower.includes("role_unmapped")) return "role_unmapped";
  if (lower.includes("sync") && (lower.includes("fail") || lower.includes("error"))) return "sync_failed";
  if (lower.includes("agent") && lower.includes("block")) return "agent_blocked";
  if (lower.includes("agent") && (lower.includes("fail") || lower.includes("error"))) return "agent_failed";
  if (lower.includes("block")) return "blocked";
  if (lower.includes("fail") || lower.includes("error")) return "failed";
  return null;
}

/**
 * Classify an event as a critical failure/blocker when either its event type
 * or its payload/state carries a failure or block signal. Returns null for
 * ordinary progress events.
 */
export function failureKind(event: CollabEvent): FailureKind | null {
  const type = (event.type ?? "").toLowerCase();
  const payload = isRecord(event.payload) ? event.payload : {};
  const master = isRecord(payload.master) ? payload.master : {};
  const sync = isRecord(payload.sync) ? payload.sync : {};
  const agent = isRecord(payload.agent) ? payload.agent : {};
  const sources = [payload, master, sync, agent];

  const typeKind = failureKindFromType(type);
  const statusValues = sources
    .flatMap((source) =>
      ["status", "state", "result", "sync_status", "agent_status", "sync_state"].map((key) => source[key]),
    )
    .filter((value): value is string => typeof value === "string")
    .map((value) => value.toLowerCase());
  const hasFailureStatus = statusValues.some((value) => FAILURE_STATUS_VALUES.has(value));
  const blockedReason = sources
    .map((source) => readString(source, ["blocked_reason", "blockedReason"]))
    .find((value) => value !== null) ?? null;
  const code = (
    sources.map((source) => readString(source, ["code", "error_code", "reason_code", "failure_code"])).find(Boolean) ?? ""
  ).toUpperCase();
  const hasErrorField = sources.some((source) => {
    const value = source.error ?? source.failure ?? source.failure_reason;
    if (typeof value === "string") return value.trim().length > 0;
    return !!value && typeof value === "object";
  });
  const blockedFlag = sources.some((source) => source.blocked === true);
  const syncFailed = statusValues.includes("sync_failed") || sources.some((s) => s.sync_status === "failed");
  const statusBlocked = statusValues.includes("blocked");
  const statusFailed = statusValues.includes("failed") || statusValues.includes("error");

  if (
    !typeKind &&
    !hasFailureStatus &&
    !blockedReason &&
    !hasErrorField &&
    !blockedFlag &&
    code !== "ROLE_UNMAPPED" &&
    code !== "SYNC_UNAVAILABLE"
  ) {
    return null;
  }

  if (
    typeKind === "role_unmapped" ||
    code === "ROLE_UNMAPPED" ||
    (blockedReason && /unmapped|role_unmapped|未分配/i.test(blockedReason))
  ) {
    return "role_unmapped";
  }
  if (typeKind === "sync_failed" || syncFailed || (type.includes("sync") && (statusFailed || hasErrorField))) {
    return "sync_failed";
  }
  const actorIsAgent = event.actor?.type === "agent";
  if (
    typeKind === "agent_blocked" ||
    ((statusBlocked || blockedReason) && (actorIsAgent || type.includes("agent")))
  ) {
    return "agent_blocked";
  }
  if (typeKind === "agent_failed" || (statusFailed && (actorIsAgent || type.includes("agent")))) {
    return "agent_failed";
  }
  if (typeKind === "blocked" || statusBlocked || blockedFlag) return "blocked";
  if (typeKind) return typeKind;
  return "failed";
}

export function isFailureEvent(event: CollabEvent): boolean {
  return failureKind(event) !== null;
}

// ---------------------------------------------------------------------------
// Before/after and evidence extraction
// ---------------------------------------------------------------------------

export interface EventChangeRow {
  field: string;
  before: string;
  after: string;
}

export interface EventEvidenceItem {
  kind: "proof" | "test" | "acceptance" | "evidence";
  type?: string | null;
  ref?: string | null;
  note?: string | null;
  criteria?: string | null;
  assignee?: string | null;
}

export interface EventRefRow {
  key: string;
  values: string[];
}

/** Render any payload value into one readable cell value. */
export function formatValue(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  if (Array.isArray(value)) {
    if (value.length === 0) return "";
    return value
      .map((item) => (typeof item === "object" && item !== null ? JSON.stringify(item) : String(item)))
      .join(", ");
  }
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

function flattenObject(value: unknown, prefix: string, maxDepth = 2): Array<[string, string]> {
  if (!isRecord(value)) return [[prefix, formatValue(value)]];
  const rows: Array<[string, string]> = [];
  for (const [key, child] of Object.entries(value)) {
    const path = prefix ? `${prefix}.${key}` : key;
    if (isRecord(child) && maxDepth > 0) {
      rows.push(...flattenObject(child, path, maxDepth - 1));
    } else if (Array.isArray(child)) {
      rows.push([path, formatValue(child)]);
    } else {
      rows.push([path, formatValue(child)]);
    }
  }
  return rows;
}

function diffSnapshots(before: unknown, after: unknown, prefix = ""): EventChangeRow[] {
  if (!isRecord(before) || !isRecord(after)) return [];
  const keys = new Set([...Object.keys(before), ...Object.keys(after)]);
  const rows: EventChangeRow[] = [];
  for (const key of keys) {
    const field = prefix ? `${prefix}.${key}` : key;
    const beforeValue = before[key];
    const afterValue = after[key];
    if (isRecord(beforeValue) && isRecord(afterValue)) {
      rows.push(...diffSnapshots(beforeValue, afterValue, field));
      continue;
    }
    const beforeText = formatValue(beforeValue);
    const afterText = formatValue(afterValue);
    if (beforeText !== afterText) rows.push({ field, before: beforeText, after: afterText });
  }
  return rows;
}

function snapshotRows(value: unknown, prefix: string): EventChangeRow[] {
  return flattenObject(value, prefix).map(([field, after]) => ({ field, before: "", after }));
}

function rowsFromPairs(pairs: Array<[string, unknown, unknown]>): EventChangeRow[] {
  return pairs
    .map(([field, before, after]) => ({
      field,
      before: formatValue(before),
      after: formatValue(after),
    }))
    .filter((row) => row.before !== row.after);
}

/**
 * Derive displayable before/after rows for an event. The envelope only carries
 * the frozen snapshot or the forward payload; when an explicit `before`
 * snapshot exists we diff it against the after snapshot, otherwise the "after"
 * column represents the append-only record issued by this event.
 */
export function extractEventChanges(event: CollabEvent): EventChangeRow[] {
  const payload = isRecord(event.payload) ? event.payload : {};
  const explicitAfter = isRecord(payload.after) ? payload.after : null;
  const explicitBefore = isRecord(payload.before) ? payload.before : isRecord(payload.previous) ? payload.previous : null;
  const explicitSnapshot = explicitAfter ?? (isRecord(payload.master) ? payload.master : explicitBefore ? payload : null);

  if (explicitBefore && explicitSnapshot) {
    const rows = diffSnapshots(explicitBefore, explicitSnapshot);
    if (rows.length > 0) return rows;
  }

  switch (event.type) {
    case "demand.baseline.confirmed": {
      const rows: EventChangeRow[] = rowsFromPairs([
        ["baseline_id", null, payload.baseline_id],
        ["no", null, payload.no],
        ["source_version", null, payload.source_version],
        ["target", null, payload.target],
      ]);
      rows.push(...snapshotRows(payload.snapshot, "snapshot"));
      return rows;
    }
    case "handover.accepted": {
      const rows: EventChangeRow[] = rowsFromPairs([
        ["state", payload.source_state, payload.to_state],
        ["status", null, payload.status],
        ["source_version", null, payload.source_version],
        ["receivers", null, payload.receivers],
      ]);
      return rows;
    }
    case "planning.iteration.changed":
    case "planning.release.changed": {
      const rows: EventChangeRow[] = [];
      if (payload.action !== undefined) {
        rows.push({ field: "action", before: "", after: formatValue(payload.action) });
      }
      if (payload.master !== undefined) rows.push(...snapshotRows(payload.master, "master"));
      return rows;
    }
    case "delivery.progress.changed": {
      return rowsFromPairs([
        ["state", null, payload.state],
        ["progress", null, payload.progress],
        ["story_id", null, payload.story_id],
        ["epic_id", null, payload.epic_id],
        ["requirement_id", null, payload.requirement_id],
        ["baseline_id", null, payload.baseline_id],
        ["issue_id", null, payload.issue_id],
        ["run_id", null, payload.run_id],
        ["pr_id", null, payload.pr_id],
        ["source_version", null, payload.source_version],
        ["blocked_reason", null, payload.blocked_reason],
        ["error", null, payload.error],
        ["failure_reason", null, payload.failure_reason],
        ["sync_status", null, payload.sync_status],
      ]);
    }
    case "sync.failed": {
      return rowsFromPairs([
        ["target", null, payload.target],
        ["sync_status", null, payload.sync_status],
        ["failure_reason", null, payload.failure_reason],
      ]);
    }
    case "delivery.acceptance.changed": {
      return rowsFromPairs([
        ["acceptance_kind", null, payload.acceptance_kind],
        ["round", null, payload.round],
        ["result", null, payload.result],
        ["decided_by", null, payload.decided_by],
        ["source", null, payload.source],
        ["source_version", null, payload.source_version],
      ]);
    }
    case "delivery.merge.changed": {
      return rowsFromPairs([
        ["status", null, payload.status],
        ["source", null, payload.source],
        ["target", null, payload.target],
        ["commit", null, payload.commit],
        ["source_version", null, payload.source_version],
      ]);
    }
    default: {
      const state = payload.state ?? payload.status ?? payload.result;
      if (state !== undefined) return [{ field: "state", before: "", after: formatValue(state) }];
      return [];
    }
  }
}

export function extractEventRefs(event: CollabEvent): EventRefRow[] {
  const refs = isRecord(event.refs) ? event.refs : {};
  return Object.entries(refs).map(([key, value]) => {
    if (Array.isArray(value)) {
      const values = value
        .filter((item) => item !== null && item !== undefined && item !== "")
        .map((item) => formatValue(item));
      return { key, values };
    }
    const text = formatValue(value);
    return { key, values: text ? [text] : [] };
  });
}

function evidenceItem(raw: unknown, kind: EventEvidenceItem["kind"]): EventEvidenceItem | null {
  if (typeof raw === "string" && raw.trim()) return { kind, ref: raw.trim() };
  if (!isRecord(raw)) return null;
  const type = typeof raw.type === "string" ? raw.type : null;
  const ref = typeof raw.ref === "string" ? raw.ref : null;
  const note = typeof raw.note === "string" ? raw.note : null;
  if (!type && !ref && !note) return null;
  return { kind, type, ref, note };
}

export function extractEventEvidence(event: CollabEvent): EventEvidenceItem[] {
  const payload = isRecord(event.payload) ? event.payload : {};
  const items: EventEvidenceItem[] = [];

  const proof = payload.proof;
  if (Array.isArray(proof)) {
    for (const entry of proof) {
      const item = evidenceItem(entry, "proof");
      if (item) items.push(item);
    }
  } else if (proof !== null && proof !== undefined) {
    const item = evidenceItem(proof, "proof");
    if (item) items.push(item);
  }

  const tests = payload.test_evidence;
  if (Array.isArray(tests)) {
    for (const entry of tests) {
      const item = evidenceItem(entry, "test");
      if (item) items.push(item);
    }
  }

  const acceptances = payload.acceptance_refs;
  if (Array.isArray(acceptances)) {
    for (const entry of acceptances) {
      if (!isRecord(entry)) continue;
      const kind = typeof entry.kind === "string" ? entry.kind : undefined;
      const criteria = typeof entry.criteria === "string" ? entry.criteria : undefined;
      const assignee = typeof entry.assignee === "string" ? entry.assignee : undefined;
      if (kind || criteria || assignee) {
        items.push({ kind: "acceptance", type: kind ?? null, criteria: criteria ?? null, assignee: assignee ?? null });
      }
    }
  }

  const generic = payload.evidence;
  if (Array.isArray(generic)) {
    for (const entry of generic) {
      const item = evidenceItem(entry, "evidence");
      if (item) items.push(item);
    }
  } else if (generic !== null && generic !== undefined) {
    const item = evidenceItem(generic, "evidence");
    if (item) items.push(item);
  }

  const commit = payload.commit;
  if (typeof commit === "string" && commit.trim() && !items.some((item) => item.ref === commit)) {
    items.push({ kind: "evidence", type: "commit", ref: commit.trim() });
  }

  return items;
}

// ---------------------------------------------------------------------------
// Filters
// ---------------------------------------------------------------------------

export interface CollabHistoryFilters {
  entityType: string;
  entityId: string;
  source: string;
  actorType: string;
  actorId: string;
  eventType: string;
  since: string;
  until: string;
  failuresOnly: boolean;
}

export const EMPTY_HISTORY_FILTERS: CollabHistoryFilters = {
  entityType: "",
  entityId: "",
  source: "",
  actorType: "",
  actorId: "",
  eventType: "",
  since: "",
  until: "",
  failuresOnly: false,
};

function dateBoundaryIso(value: string, endOfDay = false): string | undefined {
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  // Accept both YYYY-MM-DD (from <input type="date">) and full RFC3339.
  const iso = /^\d{4}-\d{2}-\d{2}$/.test(trimmed)
    ? `${trimmed}T${endOfDay ? "23:59:59.999" : "00:00:00.000"}Z`
    : trimmed;
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return undefined;
  return date.toISOString();
}

export function sinceIso(filters: Pick<CollabHistoryFilters, "since">): string | undefined {
  return dateBoundaryIso(filters.since, false);
}

export function untilIso(filters: Pick<CollabHistoryFilters, "until">): string | undefined {
  return dateBoundaryIso(filters.until, true);
}

/** Exact server `entity` filter (`<entity_type>:<stable_id>`), if complete. */
export function entityFilterValue(filters: Pick<CollabHistoryFilters, "entityType" | "entityId">): string | undefined {
  const type = filters.entityType.trim();
  const id = filters.entityId.trim();
  if (!type || !id) return undefined;
  return `${type}:${id}`;
}

export function hasActiveHistoryFilters(filters: CollabHistoryFilters): boolean {
  return Boolean(
    filters.entityType.trim() ||
      filters.entityId.trim() ||
      filters.source ||
      filters.actorType ||
      filters.actorId.trim() ||
      filters.eventType ||
      filters.since ||
      filters.until ||
      filters.failuresOnly,
  );
}

export function activeHistoryFilterCount(filters: CollabHistoryFilters): number {
  return [
    filters.entityType.trim(),
    filters.entityId.trim(),
    filters.source,
    filters.actorType,
    filters.actorId.trim(),
    filters.eventType,
    filters.since,
    filters.until,
    filters.failuresOnly ? "1" : "",
  ].filter(Boolean).length;
}

export function filterCollabEvents(events: CollabEvent[], filters: CollabHistoryFilters): CollabEvent[] {
  const since = sinceIso(filters);
  const until = untilIso(filters);
  const sinceMs = since ? Date.parse(since) : null;
  const untilMs = until ? Date.parse(until) : null;
  const entityType = filters.entityType.trim();
  const entityId = filters.entityId.trim();
  const actorId = filters.actorId.trim();

  return events.filter((event) => {
    if (entityType || entityId) {
      const stream = parseStreamId(event.stream_id);
      if (entityType && stream.entityType !== entityType) return false;
      if (entityId && stream.entityId !== entityId) return false;
    }
    if (filters.source && event.source !== filters.source) return false;
    if (filters.actorType && event.actor?.type !== filters.actorType) return false;
    if (actorId && event.actor?.id !== actorId) return false;
    if (filters.eventType && event.type !== filters.eventType) return false;
    if (filters.failuresOnly && !isFailureEvent(event)) return false;
    if (sinceMs !== null || untilMs !== null) {
      const occurred = Date.parse(event.occurred_at);
      if (!Number.isFinite(occurred)) return false;
      if (sinceMs !== null && occurred < sinceMs) return false;
      if (untilMs !== null && occurred > untilMs) return false;
    }
    return true;
  });
}

export function uniqueEventTypes(events: CollabEvent[], extraType?: string): string[] {
  const types = new Set<string>();
  for (const event of events) if (event.type) types.add(event.type);
  if (extraType) types.add(extraType);
  return [...types].sort();
}

export function uniqueActors(events: CollabEvent[]): Array<{ type: string; id: string }> {
  const seen = new Set<string>();
  const actors: Array<{ type: string; id: string }> = [];
  for (const event of events) {
    const type = event.actor?.type ?? "";
    const id = event.actor?.id ?? "";
    const key = `${type}:${id}`;
    if (seen.has(key)) continue;
    seen.add(key);
    actors.push({ type, id });
  }
  return actors;
}

export function sortEventsDescending(events: CollabEvent[]): CollabEvent[] {
  return [...events].sort((a, b) => {
    const ta = Date.parse(a.occurred_at);
    const tb = Date.parse(b.occurred_at);
    if (Number.isFinite(ta) && Number.isFinite(tb) && ta !== tb) return tb - ta;
    return (b.seq ?? 0) - (a.seq ?? 0);
  });
}

export function formatTimestamp(value: string | null | undefined): string {
  if (!value) return "—";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return value;
  return parsed.toLocaleString();
}
