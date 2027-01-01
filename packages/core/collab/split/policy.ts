/**
 * Split-policy configuration helpers (ARC-MUL-372 §3.6): mapping validation
 * for the template editor and read-only presentation helpers for the
 * requirement development-status summary and issue/run summaries.
 *
 * Aggregation itself lives on the server; this module only validates what the
 * user edits and formats what the server returns.
 */
import type {
  SplitPolicyConfig,
  SplitProgress,
  SplitTrace,
  SplitTraceNode,
} from "./schema";

/** Epic lifecycle states accepted as story→epic mapping targets (contract example). */
export const SPLIT_EPIC_STATES = ["draft", "active", "blocked", "done"] as const;
export type SplitEpicState = (typeof SPLIT_EPIC_STATES)[number];

/** Story states every template policy must map unless the template declares its own. */
export const SPLIT_STORY_STATES = [
  "draft",
  "todo",
  "in_progress",
  "active",
  "blocked",
  "done",
] as const;
export type SplitStoryState = (typeof SPLIT_STORY_STATES)[number];

/** Read-only requirement development-status values produced by epic→requirement. */
export const SPLIT_DEV_STATUSES = ["pending", "in_progress", "blocked", "done"] as const;
export type SplitDevStatus = (typeof SPLIT_DEV_STATUSES)[number];

const SLUG_RE = /^[a-z][a-z0-9_-]{0,63}$/;

export type SplitPolicyMapping = "story_to_epic" | "epic_to_requirement";

export type SplitPolicyIssueCode = "INVALID_SLUG" | "MISSING_MAPPING" | "INVALID_TARGET";

export interface SplitPolicyIssue {
  mapping: SplitPolicyMapping;
  source: string;
  code: SplitPolicyIssueCode;
  target?: string;
}

export interface SplitPolicyValidationOptions {
  /** Additional story state slugs declared by the template (`story_state_linkage`). */
  storyStates?: readonly string[];
  /** Additional epic states accepted as story→epic targets. */
  epicStates?: readonly string[];
  /** Additional development-status values accepted as epic→requirement targets. */
  devStatuses?: readonly string[];
}

function uniqueStates(
  canonical: readonly string[],
  extra: readonly string[] | undefined,
): string[] {
  const out: string[] = [];
  for (const state of [...canonical, ...(extra ?? [])]) {
    const trimmed = state.trim();
    if (trimmed && !out.includes(trimmed)) out.push(trimmed);
  }
  return out;
}

export function splitPolicyStoryStates(extra?: readonly string[]): string[] {
  return uniqueStates(SPLIT_STORY_STATES, extra);
}

export function splitPolicyEpicStates(extra?: readonly string[]): string[] {
  return uniqueStates(SPLIT_EPIC_STATES, extra);
}

export function splitPolicyDevStatuses(extra?: readonly string[]): string[] {
  return uniqueStates(SPLIT_DEV_STATUSES, extra);
}

function validateMapping(
  mapping: SplitPolicyMapping,
  values: Record<string, string> | null | undefined,
  sources: readonly string[],
  targets: readonly string[],
): SplitPolicyIssue[] {
  const issues: SplitPolicyIssue[] = [];
  const map = values && typeof values === "object" ? values : {};
  const targetSet = new Set(targets);

  for (const source of sources) {
    if (!SLUG_RE.test(source)) {
      issues.push({ mapping, source, code: "INVALID_SLUG" });
      continue;
    }
    const target = (map[source] ?? "").trim();
    if (!target) {
      issues.push({ mapping, source, code: "MISSING_MAPPING" });
      continue;
    }
    if (!SLUG_RE.test(target)) {
      issues.push({ mapping, source, code: "INVALID_SLUG", target });
      continue;
    }
    if (!targetSet.has(target)) {
      issues.push({ mapping, source, code: "INVALID_TARGET", target });
    }
  }

  // Extra entries are allowed for custom states, but their keys and targets
  // must still be valid slugs and enum members.
  for (const rawKey of Object.keys(map).sort()) {
    const source = rawKey.trim();
    if (sources.includes(source)) continue;
    if (!SLUG_RE.test(source)) {
      issues.push({ mapping, source: rawKey, code: "INVALID_SLUG" });
      continue;
    }
    const target = (map[rawKey] ?? "").trim();
    if (!target) continue;
    if (!SLUG_RE.test(target)) {
      issues.push({ mapping, source, code: "INVALID_SLUG", target });
    } else if (!targetSet.has(target)) {
      issues.push({ mapping, source, code: "INVALID_TARGET", target });
    }
  }

  return issues;
}

/**
 * Validate a template split-policy. Every required source state must map to a
 * member of the target enum; custom slug sources declared by the template must
 * also be mapped. UI treats an empty result as saveable.
 */
export function validateSplitPolicyConfig(
  config: SplitPolicyConfig,
  options: SplitPolicyValidationOptions = {},
): SplitPolicyIssue[] {
  const storyStates = splitPolicyStoryStates(options.storyStates);
  const epicStates = splitPolicyEpicStates(options.epicStates);
  const devStatuses = splitPolicyDevStatuses(options.devStatuses);
  return [
    ...validateMapping("story_to_epic", config.story_to_epic, storyStates, epicStates),
    ...validateMapping(
      "epic_to_requirement",
      config.epic_to_requirement,
      epicStates,
      devStatuses,
    ),
  ];
}

/** Trim keys/values, drop empty mappings and sort keys for stable payloads. */
export function normalizeSplitPolicyConfig(config: SplitPolicyConfig): SplitPolicyConfig {
  function cleanMap(values: Record<string, string> | null | undefined): Record<string, string> {
    const out: Record<string, string> = {};
    if (!values || typeof values !== "object") return out;
    for (const key of Object.keys(values).sort()) {
      const source = key.trim();
      const target = (values[key] ?? "").trim();
      if (!source || !target) continue;
      out[source] = target;
    }
    return out;
  }
  return {
    enabled: config.enabled !== false,
    agents: {
      epic: config.agents?.epic ?? null,
      story: config.agents?.story ?? null,
      issue: config.agents?.issue ?? null,
    },
    story_to_epic: cleanMap(config.story_to_epic),
    epic_to_requirement: cleanMap(config.epic_to_requirement),
  };
}

export function splitPolicyConfigsEqual(
  a: SplitPolicyConfig | null | undefined,
  b: SplitPolicyConfig | null | undefined,
): boolean {
  if (!a || !b) return a === b;
  return (
    JSON.stringify(normalizeSplitPolicyConfig(a)) ===
    JSON.stringify(normalizeSplitPolicyConfig(b))
  );
}

/**
 * Read-only view of the workspace-level external model profile mapping
 * (`settings.split_config`, D7). Template split-policy editing never writes
 * this block, so the editor shows it read-only next to the legacy `agents`.
 */
export interface SplitWorkspaceProfileMapping {
  enabled: boolean;
  defaultProfiles: { epic: string | null; story: string | null; issue: string | null };
  defaultAgents: { epic: string | null; story: string | null; issue: string | null };
  bindings: Array<{ step: string; profileId: string; agentId: string }>;
  bannedAgents: string[];
  bannedGroups: string[];
}

function readStringOrNull(value: unknown): string | null {
  return typeof value === "string" && value.trim().length > 0 ? value : null;
}

function readStringList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value.filter((item): item is string => typeof item === "string" && item.length > 0);
}

function readLayerRecord(value: unknown): { epic: string | null; story: string | null; issue: string | null } {
  const record =
    value && typeof value === "object" && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {};
  return {
    epic: readStringOrNull(record.epic),
    story: readStringOrNull(record.story),
    issue: readStringOrNull(record.issue),
  };
}

export function splitWorkspaceProfileMapping(
  settings: Record<string, unknown> | null | undefined,
): SplitWorkspaceProfileMapping | null {
  const raw = settings && typeof settings === "object" ? settings.split_config : undefined;
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
  const obj = raw as Record<string, unknown>;
  const bindingsRaw =
    obj.bindings && typeof obj.bindings === "object" && !Array.isArray(obj.bindings)
      ? (obj.bindings as Record<string, unknown>)
      : {};
  const bindings: SplitWorkspaceProfileMapping["bindings"] = [];
  for (const step of Object.keys(bindingsRaw).sort()) {
    const byProfile = bindingsRaw[step];
    if (!byProfile || typeof byProfile !== "object" || Array.isArray(byProfile)) continue;
    for (const profileId of Object.keys(byProfile as Record<string, unknown>).sort()) {
      const agentId = readStringOrNull((byProfile as Record<string, unknown>)[profileId]);
      if (agentId) bindings.push({ step, profileId, agentId });
    }
  }
  return {
    enabled: obj.enabled === true,
    defaultProfiles: readLayerRecord(obj.default_profiles),
    defaultAgents: readLayerRecord(obj.default_agents),
    bindings,
    bannedAgents: readStringList(obj.banned_agents),
    bannedGroups: readStringList(obj.banned_groups),
  };
}

/** Read custom story state slugs declared by a template's `story_state_linkage`. */
export function splitTemplateStoryStateSlugs(template: unknown): string[] {
  if (!template || typeof template !== "object") return [];
  const linkage = (template as { story_state_linkage?: unknown }).story_state_linkage;
  if (!linkage || typeof linkage !== "object" || Array.isArray(linkage)) return [];
  const out: string[] = [];
  for (const rawKey of Object.keys(linkage as Record<string, unknown>)) {
    const key = rawKey.trim();
    if (key && !out.includes(key)) out.push(key);
  }
  return out.sort();
}

export type SplitSyncStatusKey = "synced" | "pending" | "failed" | "disabled";

/** Normalize a server sync_status token; unknown tokens return null. */
export function splitSyncStatusKey(status: string | null | undefined): SplitSyncStatusKey | null {
  switch ((status ?? "").trim().toLowerCase()) {
    case "ok":
    case "synced":
    case "success":
    case "done":
      return "synced";
    case "pending":
    case "queued":
    case "running":
      return "pending";
    case "failed":
    case "error":
      return "failed";
    case "disabled":
    case "off":
      return "disabled";
    default:
      return null;
  }
}

/** A failed sync event can be replayed only when the server exposes its id. */
export function splitProgressRetryable(
  progress: Pick<SplitProgress, "sync_status" | "event_id"> | null | undefined,
): boolean {
  return (
    !!progress &&
    splitSyncStatusKey(progress.sync_status) === "failed" &&
    typeof progress.event_id === "string" &&
    progress.event_id.trim().length > 0
  );
}

/** Nodes that describe split outputs (epics, stories, issues), excluding the source. */
export function splitTraceLinkedNodes(trace: SplitTrace | null | undefined): SplitTraceNode[] {
  return (trace?.nodes ?? []).filter(
    (node) =>
      node.kind === "epic" ||
      node.kind === "story" ||
      node.kind === "issue" ||
      node.kind === "sub_issue",
  );
}

/** Issue and run nodes shown in the read-only run summary. */
export function splitTraceRunNodes(trace: SplitTrace | null | undefined): SplitTraceNode[] {
  return (trace?.nodes ?? []).filter(
    (node) => node.kind === "issue" || node.kind === "sub_issue" || node.kind === "run",
  );
}

