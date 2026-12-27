import { z } from "zod";

/**
 * Collaboration domain contract v0.1.1 — story slice (T-09b) schemas.
 *
 * Shapes follow `docs/collab-v1-contract.md` §6.10. Parsing stays lenient:
 * optional fields carry defaults, unknown enum values degrade safely, and
 * legacy object aliases collapse onto the canonical contract fields so a
 * slightly older or newer backend keeps the pages alive.
 */

const nullableString = z.preprocess(
  (value) => (value == null ? null : typeof value === "string" ? value : String(value)),
  z.string().nullable(),
);

const stringWithDefault = (fallback: string) =>
  z.preprocess(
    (value) => (typeof value === "string" ? value : undefined),
    z.string().default(fallback),
  );

const numberWithDefault = (fallback: number) =>
  z.preprocess(
    (value) => (typeof value === "number" && Number.isFinite(value) ? value : undefined),
    z.number().default(fallback),
  );

const nullableNumber = z.preprocess(
  (value) => {
    if (typeof value === "number" && Number.isFinite(value)) return value;
    if (typeof value === "string" && /^\d+$/.test(value.trim())) return Number(value);
    return null;
  },
  z.number().nullable(),
);

const boolWithDefault = (fallback: boolean) =>
  z.preprocess(
    (value) => (typeof value === "boolean" ? value : undefined),
    z.boolean().default(fallback),
  );

export const listOf = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess(
    (value) => (Array.isArray(value) ? value : []),
    z.array(schema).default([]),
  );

const stringList = z.preprocess(
  (value) => {
    if (!Array.isArray(value)) return [];
    const out: string[] = [];
    for (const item of value) {
      if (typeof item === "string") {
        if (item.length > 0) out.push(item);
      } else if (item && typeof item === "object" && !Array.isArray(item)) {
        const raw = item as Record<string, unknown>;
        const id = raw.id ?? raw.solution_id ?? raw.ref ?? raw.user_id;
        if (typeof id === "string" && id.length > 0) out.push(id);
      }
    }
    return out;
  },
  z.array(z.string()).default([]),
);

const stringMap = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    const out: Record<string, string> = {};
    for (const [key, raw] of Object.entries(value as Record<string, unknown>)) {
      if (typeof raw === "string") out[key] = raw;
    }
    return out;
  },
  z.record(z.string(), z.string()).default({}),
);

export const COLLAB_SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type CollabScopeKind = (typeof COLLAB_SCOPE_KINDS)[number];

export const STORY_TYPES = ["user_story", "enabler_story"] as const;
export type StoryType = (typeof STORY_TYPES)[number];

export const RECEIVER_KINDS = ["user", "agent"] as const;
export type ReceiverKind = (typeof RECEIVER_KINDS)[number];

export const PROOF_TYPES = ["file", "link", "text", "commit", "pr", "test", "run", "delivery"] as const;
export type ProofType = (typeof PROOF_TYPES)[number];

export const COLLAB_MISSING_EVIDENCE_KINDS = ["run", "pr", "test", "delivery"] as const;
export type MissingEvidenceKind = (typeof COLLAB_MISSING_EVIDENCE_KINDS)[number];

export const STORY_PERMISSION_ACTIONS = [
  "story.read",
  "story.create",
  "story.update",
  "story.archive",
  "story.dispatch",
] as const;
export type StoryPermissionAction = (typeof STORY_PERMISSION_ACTIONS)[number];

export const CollabScopeKindSchema = z.enum(COLLAB_SCOPE_KINDS).catch("tenant");
export const StoryTypeSchema = z.enum(STORY_TYPES).catch("user_story");
export const ReceiverKindSchema = z.enum(RECEIVER_KINDS).catch("user");

export const CollabScopeSchema = z
  .object({
    kind: CollabScopeKindSchema.default("tenant"),
    tenant_id: stringWithDefault(""),
    workspace_id: nullableString.default(null),
    project_id: nullableString.default(null),
  })
  .loose();
export type CollabScope = z.infer<typeof CollabScopeSchema>;

/** UI/request owner or assignee value; serialized as `{type, id}` on the wire. */
export interface Receiver {
  kind: ReceiverKind;
  id: string;
  name?: string | null;
  email?: string | null;
}

export const StoryLinkSchema = z
  .object({
    id: stringWithDefault(""),
    kind: nullableString.default(null),
    issue_id: nullableString.default(null),
    iteration_id: nullableString.default(null),
    release_id: nullableString.default(null),
    primary: boolWithDefault(false),
    rev: numberWithDefault(1),
    unavailable: boolWithDefault(false),
    target_title: nullableString.default(null),
    target_state: nullableString.default(null),
    issue_number: nullableNumber.default(null),
    created_by: nullableString.default(null),
    updated_by: nullableString.default(null),
    created_at: nullableString.default(null),
    updated_at: nullableString.default(null),
  })
  .loose();
export type StoryLink = z.infer<typeof StoryLinkSchema>;

export const StoryEvidenceSchema = z
  .object({
    id: stringWithDefault(""),
    source: stringWithDefault("explicit"),
    kind: stringWithDefault(""),
    issue_id: nullableString.default(null),
    run_id: nullableString.default(null),
    pr_id: nullableString.default(null),
    test_ref: nullableString.default(null),
    delivery_note: nullableString.default(null),
    status: nullableString.default(null),
    title: nullableString.default(null),
    url: nullableString.default(null),
    unavailable: boolWithDefault(false),
    created_at: nullableString.default(null),
  })
  .loose();
export type StoryEvidence = z.infer<typeof StoryEvidenceSchema>;

export const StoryDispatchSchema = z
  .object({
    assignee_type: nullableString.default(null),
    assignee_id: nullableString.default(null),
    stage: stringWithDefault(""),
    dispatched_by: nullableString.default(null),
    dispatched_at: nullableString.default(null),
  })
  .loose();
export type StoryDispatch = z.infer<typeof StoryDispatchSchema>;

export const StoryTraceSchema = z
  .object({
    requirement_id: stringWithDefault(""),
    requirement_title: nullableString.default(null),
    baseline_id: stringWithDefault(""),
    epic_id: stringWithDefault(""),
    solution_refs: stringList,
    iteration: nullableString.default(null),
    release: nullableString.default(null),
    issues: stringList,
    runs: stringList,
    pull_requests: stringList,
    evidence_ids: stringList,
  })
  .loose();
export type StoryTrace = z.infer<typeof StoryTraceSchema>;

const DispatchPreprocess = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  StoryDispatchSchema,
);

const TracePreprocess = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : undefined),
  StoryTraceSchema.optional(),
);

const CriteriaSchema = z.preprocess(
  (value) => {
    if (!Array.isArray(value)) return [];
    return value
      .map((item) => {
        if (typeof item === "string") return item;
        if (item && typeof item === "object" && !Array.isArray(item)) {
          const raw = item as Record<string, unknown>;
          const text = raw.text ?? raw.description ?? raw.label ?? raw.title ?? "";
          return typeof text === "string" ? text : String(text);
        }
        return item == null ? "" : String(item);
      })
      .filter((item) => item.length > 0);
  },
  z.array(z.string()).default([]),
);

const CustomSchema = z.preprocess(
  (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
  z.record(z.string(), z.unknown()),
);

export const StorySchema = z.preprocess(
  (value) => {
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    const raw = value as Record<string, unknown>;
    const ownerRaw =
      raw.owner && typeof raw.owner === "object" && !Array.isArray(raw.owner)
        ? (raw.owner as Record<string, unknown>)
        : null;
    return {
      ...raw,
      owner_type: raw.owner_type ?? ownerRaw?.type ?? ownerRaw?.kind ?? null,
      owner_id: raw.owner_id ?? ownerRaw?.id ?? null,
      description: raw.description == null ? null : raw.description,
      state_linkage: raw.state_linkage ?? {},
      links: Array.isArray(raw.links) ? raw.links : [],
      evidence: Array.isArray(raw.evidence) ? raw.evidence : [],
      missing_evidence: Array.isArray(raw.missing_evidence) ? raw.missing_evidence : [],
      trace: raw.trace && typeof raw.trace === "object" ? raw.trace : undefined,
    };
  },
  z
    .object({
      id: stringWithDefault(""),
      rev: numberWithDefault(1),
      scope: CollabScopeSchema.default({
        kind: "tenant",
        tenant_id: "",
        workspace_id: null,
        project_id: null,
      }),
      code: nullableString.default(null),
      epic_id: stringWithDefault(""),
      epic: stringWithDefault(""),
      title: stringWithDefault(""),
      description: nullableString.default(null),
      type: StoryTypeSchema.default("user_story"),
      state: stringWithDefault("draft"),
      owner_type: nullableString.default(null),
      owner_id: nullableString.default(null),
      followers: stringList,
      solution_refs: stringList,
      criteria: CriteriaSchema,
      custom: CustomSchema,
      state_linkage: stringMap,
      baseline_id: nullableString.default(null),
      stale: boolWithDefault(false),
      stale_reason: nullableString.default(null),
      progress: numberWithDefault(0),
      dispatch: DispatchPreprocess,
      archived_at: nullableString.default(null),
      links: listOf(StoryLinkSchema),
      evidence: listOf(StoryEvidenceSchema),
      missing_evidence: stringList,
      trace: TracePreprocess,
      created_by: nullableString.default(null),
      updated_by: nullableString.default(null),
      created_at: nullableString.default(null),
      updated_at: nullableString.default(null),
      allowed_actions: listOf(z.string()),
    })
    .loose(),
);
export type Story = z.infer<typeof StorySchema>;

const pickAllowedActions = (raw: Record<string, unknown>, source: Record<string, unknown>) => {
  const value = raw.allowed_actions ?? source.allowed_actions;
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
};

const pickTraceId = (raw: Record<string, unknown>) =>
  typeof raw.trace_id === "string" ? raw.trace_id : null;

/**
 * Single-resource envelope `{ data, allowed_actions, trace_id }`, with lenient
 * unwrapping of `{ story }` and bare story bodies from older builds.
 */
export const StoryEnvelopeSchema = z
  .preprocess(
    (value) => {
      if (!value || typeof value !== "object" || Array.isArray(value)) {
        return { data: {}, allowed_actions: [], trace_id: null };
      }
      const raw = value as Record<string, unknown>;
      const dataRaw = raw.data ?? raw.story ?? raw;
      const data =
        dataRaw && typeof dataRaw === "object" && !Array.isArray(dataRaw)
          ? (dataRaw as Record<string, unknown>)
          : {};
      return {
        data,
        allowed_actions: pickAllowedActions(raw, data),
        trace_id: pickTraceId(raw),
      };
    },
    z.object({
      data: StorySchema,
      allowed_actions: listOf(z.string()),
      trace_id: nullableString.default(null),
    }),
  )
  .transform((value) => ({
    story: { ...value.data, allowed_actions: value.allowed_actions },
    allowed_actions: value.allowed_actions,
    trace_id: value.trace_id,
  }));
export interface StoryEnvelope {
  story: Story;
  allowed_actions: string[];
  trace_id: string | null;
}

export const StoryListSchema = z
  .preprocess(
    (value) => {
      if (Array.isArray(value)) {
        return { items: value, next_cursor: null, trace_id: null };
      }
      if (!value || typeof value !== "object") {
        return { items: [], next_cursor: null, trace_id: null };
      }
      const raw = value as Record<string, unknown>;
      const items = Array.isArray(raw.items)
        ? raw.items
        : Array.isArray(raw.data)
          ? raw.data
          : [];
      const nextCursor =
        typeof raw.next_cursor === "string" && raw.next_cursor.length > 0
          ? raw.next_cursor
          : null;
      return {
        items,
        next_cursor: nextCursor,
        trace_id: pickTraceId(raw),
      };
    },
    z.object({
      items: listOf(StorySchema),
      next_cursor: nullableString.default(null),
      trace_id: nullableString.default(null),
    }),
  )
  .transform((value) => ({
    items: value.items,
    next_cursor: value.next_cursor,
    trace_id: value.trace_id,
  }));
export interface StoryListResult {
  items: Story[];
  next_cursor: string | null;
  trace_id: string | null;
}

export const EMPTY_DISPATCH = (): StoryDispatch => ({
  assignee_type: null,
  assignee_id: null,
  stage: "",
  dispatched_by: null,
  dispatched_at: null,
});

export const EMPTY_STORY_FALLBACK = (id = ""): Story => ({
  id,
  rev: 1,
  scope: { kind: "tenant", tenant_id: "", workspace_id: null, project_id: null },
  code: null,
  epic_id: "",
  epic: "",
  title: "",
  description: null,
  type: "user_story",
  state: "",
  owner_type: null,
  owner_id: null,
  followers: [],
  solution_refs: [],
  criteria: [],
  custom: {},
  state_linkage: {},
  baseline_id: null,
  stale: false,
  stale_reason: null,
  progress: 0,
  dispatch: EMPTY_DISPATCH(),
  archived_at: null,
  links: [],
  evidence: [],
  missing_evidence: [],
  trace: undefined,
  created_by: null,
  updated_by: null,
  created_at: null,
  updated_at: null,
  allowed_actions: [],
});

export const EMPTY_STORY_LIST_FALLBACK: StoryListResult = {
  items: [],
  next_cursor: null,
  trace_id: null,
};

// ---------------------------------------------------------------------------
// Request shapes
// ---------------------------------------------------------------------------

export interface CollabScopeQuery {
  scope_kind?: CollabScopeKind;
  tenant_id?: string;
  workspace_id?: string;
  project_id?: string;
}

export interface StoryListParams extends CollabScopeQuery {
  limit?: number;
  cursor?: string;
  epic_id?: string;
  type?: StoryType;
  owner?: string;
  state?: string;
  iteration_id?: string;
  release_id?: string;
}

export interface StoryScopeInput {
  kind: "tenant" | "workspace" | "project";
  tenant_id: string;
  workspace_id?: string;
  project_id?: string;
}

export interface StoryInput {
  scope?: StoryScopeInput;
  epic: string;
  title: string;
  description?: string;
  type: StoryType;
  state?: string;
  owner?: Receiver | null;
  followers?: string[];
  solution_refs?: string[];
  criteria?: string[];
  custom?: Record<string, unknown>;
  state_linkage?: Record<string, string> | null;
  progress?: number;
}

export interface StoryPatchInput {
  title?: string;
  description?: string;
  type?: StoryType;
  state?: string;
  owner?: Receiver | null;
  followers?: string[];
  solution_refs?: string[];
  criteria?: string[];
  custom?: Record<string, unknown>;
  state_linkage?: Record<string, string> | null;
  progress?: number;
}

export interface StoryLinkEvidenceInput {
  issue?: string | null;
  run?: string | null;
  pr?: string | null;
  test?: string | null;
  test_ref?: string | null;
  delivery?: string | null;
  delivery_note?: string | null;
}

export interface StoryLinkInput {
  issue?: string | null;
  iteration?: string | null;
  release?: string | null;
  primary?: boolean;
  evidence?: StoryLinkEvidenceInput;
}

export interface StoryDispatchInput {
  issue?: string;
  sub_issues?: string[];
  assignee?: Receiver | null;
  stage?: string | null;
}

export function parseSolutionRefLines(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((line) => line.split("|")[0]?.trim() ?? "")
    .filter((line) => line.length > 0);
}

export function formatSolutionRefLines(refs: string[]): string {
  return refs.join("\n");
}

export function parseCustomFields(text: string): { value: Record<string, unknown> } | { error: true } {
  const trimmed = text.trim();
  if (!trimmed) return { value: {} };
  try {
    const parsed: unknown = JSON.parse(trimmed);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return { error: true };
    return { value: parsed as Record<string, unknown> };
  } catch {
    return { error: true };
  }
}

/** Derive the UI owner receiver from the flat contract response fields. */
export function storyOwner(story: Pick<Story, "owner_type" | "owner_id">): Receiver | null {
  if (!story.owner_id) return null;
  return {
    kind: story.owner_type === "agent" ? "agent" : "user",
    id: story.owner_id,
    name: null,
    email: null,
  };
}
