import { z } from "zod";
import type {
  AcceptanceSummary,
  CollabEnvelope,
  CollabListPage,
  CollabProof,
  CollabScope,
  ExecutionIterationItem,
  ExecutionReleaseItem,
  Iteration,
  MergeBack,
  Release,
  ReleaseContentRef,
  ReleaseMergeResult,
} from "./types";
import {
  ACCEPTANCE_RESULTS,
  COLLAB_PROOF_TYPES,
  COLLAB_SCOPE_KINDS,
  ITERATION_STATUSES,
  MERGE_BACK_STATUSES,
  RELEASE_CONTENT_KINDS,
  RELEASE_KINDS,
  RELEASE_STATUSES,
  SYNC_STATUSES,
  type CollabScopeKind,
} from "./types";

/**
 * Lenient response schemas (per repo convention: unknown server enums still
 * parse as strings, optional fields get defaults). The UI never trusts
 * `as T` on wire payloads.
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

const BaseRecord = {
  id: z.string(),
  scope: CollabScopeSchema,
  rev: z.number(),
  source_version: z.number(),
  sync_status: z.string(),
  sync_event_id: z.string().nullish(),
  synced_at: z.string().nullish(),
  source: z.string().optional(),
  created_by: z.string().optional(),
  created_at: z.string().optional(),
  updated_at: z.string().optional(),
};

export const IterationSchema = z.object({
  ...BaseRecord,
  name: z.string(),
  // Added in contract v0.1.1; default keeps older payloads readable.
  goal: z.string().default(""),
  requirement_ids: z.array(z.string()).default([]),
  start_at: z.string(),
  end_at: z.string(),
  state: z.string(),
});

export const ReleaseContentRefSchema = z.object({
  kind: z.string(),
  id: z.string(),
});

export const ReleaseSchema = z.object({
  ...BaseRecord,
  number: z.string(),
  // Added in contract v0.1.1; default keeps older payloads readable.
  name: z.string().default(""),
  kind: z.string(),
  parent: z.string().nullish(),
  main: z.string(),
  target: z.string(),
  must_merge: z.boolean(),
  content: z.array(ReleaseContentRefSchema).default([]),
  state: z.string(),
  published_at: z.string().nullish(),
  closed_at: z.string().nullish(),
});

function envelopeSchema<T extends z.ZodTypeAny>(dataSchema: T) {
  return z.object({
    data: dataSchema,
    allowed_actions: z.array(z.string()).nullish(),
    trace_id: z.string().optional(),
  });
}

export const IterationEnvelopeSchema = envelopeSchema(IterationSchema);
export const ReleaseEnvelopeSchema = envelopeSchema(ReleaseSchema);

function listSchema<T extends z.ZodTypeAny>(itemSchema: T) {
  return z.object({
    items: z.array(itemSchema).default([]),
    next_cursor: z.string().nullish(),
    trace_id: z.string().optional(),
  });
}

export const IterationListSchema = listSchema(IterationSchema);
export const ReleaseListSchema = listSchema(ReleaseSchema);

export const EMPTY_ITERATION_LIST: CollabListPage<Iteration> = { items: [], next_cursor: null };
export const EMPTY_RELEASE_LIST: CollabListPage<Release> = { items: [], next_cursor: null };

/** Normalizes a parsed envelope to the public shape (nullable ids → null). */
export function normalizeScope(scope: z.infer<typeof CollabScopeSchema>): CollabScope {
  const kind = scope.kind === "workspace" || scope.kind === "project" ? scope.kind : "tenant";
  return {
    kind,
    tenant_id: scope.tenant_id,
    ...(scope.workspace_id ? { workspace_id: scope.workspace_id } : {}),
    ...(scope.project_id ? { project_id: scope.project_id } : {}),
  };
}

export function normalizeIteration(raw: z.infer<typeof IterationSchema>): Iteration {
  return {
    ...raw,
    scope: normalizeScope(raw.scope),
    goal: raw.goal ?? "",
    requirement_ids: raw.requirement_ids ?? [],
    state: raw.state as Iteration["state"],
    sync_status: raw.sync_status as Iteration["sync_status"],
    sync_event_id: raw.sync_event_id ?? null,
    synced_at: raw.synced_at ?? null,
    source: (raw.source ?? "demand") as Iteration["source"],
    created_by: raw.created_by ?? "",
    created_at: raw.created_at ?? "",
    updated_at: raw.updated_at ?? "",
  };
}

export function normalizeRelease(raw: z.infer<typeof ReleaseSchema>): Release {
  return {
    ...raw,
    scope: normalizeScope(raw.scope),
    name: raw.name ?? "",
    kind: raw.kind as Release["kind"],
    state: raw.state as Release["state"],
    parent: raw.parent ?? null,
    content: raw.content.map((item) => ({
      kind: item.kind as Release["content"][number]["kind"],
      id: item.id,
    })),
    published_at: raw.published_at ?? null,
    closed_at: raw.closed_at ?? null,
    sync_status: raw.sync_status as Release["sync_status"],
    sync_event_id: raw.sync_event_id ?? null,
    synced_at: raw.synced_at ?? null,
    source: (raw.source ?? "demand") as Release["source"],
    created_by: raw.created_by ?? "",
    created_at: raw.created_at ?? "",
    updated_at: raw.updated_at ?? "",
  };
}

export function normalizeIterationList(page: {
  items: z.infer<typeof IterationSchema>[];
  next_cursor?: string | null;
  trace_id?: string;
}): CollabListPage<Iteration> {
  return {
    items: page.items.map(normalizeIteration),
    next_cursor: page.next_cursor ?? null,
    ...(page.trace_id ? { trace_id: page.trace_id } : {}),
  };
}

export function normalizeReleaseList(page: {
  items: z.infer<typeof ReleaseSchema>[];
  next_cursor?: string | null;
  trace_id?: string;
}): CollabListPage<Release> {
  return {
    items: page.items.map(normalizeRelease),
    next_cursor: page.next_cursor ?? null,
    ...(page.trace_id ? { trace_id: page.trace_id } : {}),
  };
}

export function normalizeIterationEnvelope(raw: {
  data: z.infer<typeof IterationSchema>;
  allowed_actions?: string[] | null;
  trace_id?: string;
}): CollabEnvelope<Iteration> {
  return {
    data: normalizeIteration(raw.data),
    allowed_actions: raw.allowed_actions ?? [],
    trace_id: raw.trace_id ?? "",
  };
}

export function normalizeReleaseEnvelope(raw: {
  data: z.infer<typeof ReleaseSchema>;
  allowed_actions?: string[] | null;
  trace_id?: string;
}): CollabEnvelope<Release> {
  return {
    data: normalizeRelease(raw.data),
    allowed_actions: raw.allowed_actions ?? [],
    trace_id: raw.trace_id ?? "",
  };
}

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
  /** Optional search text; empty lists every candidate in scope. */
  q?: string;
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

/* ------------------------------------------------------------------ */
/* Execution projections and release merge-back (T-07b)               */
/* ------------------------------------------------------------------ */

const objectWithFallback = <T extends z.ZodTypeAny>(schema: T) =>
  z.preprocess(
    (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : {}),
    schema,
  );

export const CollabProofSchema = z.object({
  type: stringWithDefault("text"),
  ref: stringWithDefault(""),
  note: nullableString.default(null),
});

export const ExecutionProgressSchema = objectWithFallback(
  z.object({
    total: numberWithDefault(0),
    done: numberWithDefault(0),
  }),
);

export const AcceptanceSummarySchema = objectWithFallback(
  z.object({
    result: stringWithDefault("pending"),
    round: numberWithDefault(0),
    updated_at: nullableString.default(null),
  }),
);

export const MergeBackSchema = objectWithFallback(
  z.object({
    status: stringWithDefault("pending"),
    source: stringWithDefault(""),
    target: stringWithDefault(""),
    commit: nullableString.default(null),
    pr: nullableString.default(null),
    proof: CollabProofSchema.nullish(),
    updated_at: nullableString.default(null),
  }),
);

export const IterationExecutionMasterSchema = objectWithFallback(
  z
    .object({
      name: stringWithDefault(""),
      goal: stringWithDefault(""),
      requirement_ids: stringList,
      start_at: stringWithDefault(""),
      end_at: stringWithDefault(""),
      state: stringWithDefault("plan"),
      source_version: numberWithDefault(0),
      updated_at: stringWithDefault(""),
    })
    .loose(),
);

export const IterationExecutionLocalSchema = objectWithFallback(
  z
    .object({
      story_ids: stringList,
      progress: ExecutionProgressSchema.default({ total: 0, done: 0 }),
    })
    .loose(),
);

export const ExecutionIterationItemSchema = z
  .object({
    id: z.string(),
    scope: CollabScopeSchema,
    master: IterationExecutionMasterSchema,
    local: IterationExecutionLocalSchema,
    stale: boolWithDefault(false),
    stale_reason: nullableString.default(null),
    sync_status: z.string().default("pending"),
  })
  .loose();

export const ReleaseExecutionMasterSchema = objectWithFallback(
  z
    .object({
      number: stringWithDefault(""),
      name: stringWithDefault(""),
      kind: stringWithDefault("major"),
      parent: nullableString.default(null),
      main: stringWithDefault(""),
      target: stringWithDefault(""),
      must_merge: boolWithDefault(false),
      content: listOf(ReleaseContentRefSchema),
      state: stringWithDefault("plan"),
      published_at: nullableString.default(null),
      closed_at: nullableString.default(null),
      source_version: numberWithDefault(0),
      updated_at: stringWithDefault(""),
    })
    .loose(),
);

export const ReleaseExecutionLocalSchema = objectWithFallback(
  z
    .object({
      story_ids: stringList,
      progress: ExecutionProgressSchema.default({ total: 0, done: 0 }),
      acceptance_summary: AcceptanceSummarySchema.default({
        result: "pending",
        round: 0,
        updated_at: null,
      }),
      merge_back: MergeBackSchema.default({
        status: "pending",
        source: "",
        target: "",
        commit: null,
        pr: null,
        proof: null,
        updated_at: null,
      }),
    })
    .loose(),
);

export const ExecutionReleaseItemSchema = z
  .object({
    id: z.string(),
    scope: CollabScopeSchema,
    master: ReleaseExecutionMasterSchema,
    local: ReleaseExecutionLocalSchema,
    stale: boolWithDefault(false),
    stale_reason: nullableString.default(null),
    sync_status: z.string().default("pending"),
  })
  .loose();

export const ExecutionIterationEnvelopeSchema = envelopeSchema(ExecutionIterationItemSchema);
export const ExecutionReleaseEnvelopeSchema = envelopeSchema(ExecutionReleaseItemSchema);
export const ExecutionIterationListSchema = listSchema(ExecutionIterationItemSchema);
export const ExecutionReleaseListSchema = listSchema(ExecutionReleaseItemSchema);

export const MissingGateItemSchema = z
  .object({
    gate_id: stringWithDefault(""),
    stage: stringWithDefault(""),
    status: stringWithDefault(""),
    reason: stringWithDefault(""),
  })
  .loose();

export const ReleaseMergeResultSchema = z
  .object({
    release_id: stringWithDefault(""),
    merge_back: MergeBackSchema,
    missing_gate_items: listOf(MissingGateItemSchema),
    required_merge_satisfied: boolWithDefault(false),
  })
  .loose();

export const ReleaseMergeEnvelopeSchema = envelopeSchema(ReleaseMergeResultSchema);

export const EMPTY_EXECUTION_ITERATION_LIST: CollabListPage<ExecutionIterationItem> = {
  items: [],
  next_cursor: null,
};
export const EMPTY_EXECUTION_RELEASE_LIST: CollabListPage<ExecutionReleaseItem> = {
  items: [],
  next_cursor: null,
};

export function normalizeCollabProof(raw: z.infer<typeof CollabProofSchema>): CollabProof {
  const type = (COLLAB_PROOF_TYPES as readonly string[]).includes(raw.type)
    ? (raw.type as CollabProof["type"])
    : "text";
  return { type, ref: raw.ref, note: raw.note ?? null };
}

function enumOrDefault<T extends string>(value: string, allowed: readonly T[], fallback: T): T {
  return (allowed as readonly string[]).includes(value) ? (value as T) : fallback;
}

function normalizedProgress(progress: { total: number; done: number }): { total: number; done: number } {
  const total = Math.max(0, Math.floor(progress.total));
  const done = Math.min(total, Math.max(0, Math.floor(progress.done)));
  return { total, done };
}

export function normalizeIterationExecutionItem(
  raw: z.infer<typeof ExecutionIterationItemSchema>,
): ExecutionIterationItem {
  return {
    id: raw.id,
    scope: normalizeScope(raw.scope),
    master: {
      name: raw.master.name,
      goal: raw.master.goal,
      requirement_ids: raw.master.requirement_ids,
      start_at: raw.master.start_at,
      end_at: raw.master.end_at,
      state: enumOrDefault(raw.master.state, ITERATION_STATUSES, "plan"),
      source_version: raw.master.source_version,
      updated_at: raw.master.updated_at,
    },
    local: {
      story_ids: raw.local.story_ids,
      progress: normalizedProgress(raw.local.progress),
    },
    stale: raw.stale,
    stale_reason: raw.stale_reason ?? null,
    sync_status: enumOrDefault(raw.sync_status, SYNC_STATUSES, "pending"),
  };
}

export function normalizeExecutionReleaseItem(
  raw: z.infer<typeof ExecutionReleaseItemSchema>,
): ExecutionReleaseItem {
  const proof = raw.local.merge_back.proof;
  const statusRaw = raw.local.merge_back.status;
  const mergeStatus = (MERGE_BACK_STATUSES as readonly string[]).includes(statusRaw)
    ? (statusRaw as MergeBack["status"])
    : "pending";
  const resultRaw = raw.local.acceptance_summary.result;
  const acceptanceResult = (ACCEPTANCE_RESULTS as readonly string[]).includes(resultRaw)
    ? (resultRaw as AcceptanceSummary["result"])
    : "pending";
  return {
    id: raw.id,
    scope: normalizeScope(raw.scope),
    master: {
      number: raw.master.number,
      name: raw.master.name,
      kind: enumOrDefault(raw.master.kind, RELEASE_KINDS, "major"),
      parent: raw.master.parent ?? null,
      main: raw.master.main,
      target: raw.master.target,
      must_merge: raw.master.must_merge,
      content: raw.master.content
        .filter((item) =>
          (RELEASE_CONTENT_KINDS as readonly string[]).includes(item.kind) && item.id.length > 0,
        )
        .map((item) => ({
          kind: item.kind as ReleaseContentRef["kind"],
          id: item.id,
        })),
      state: enumOrDefault(raw.master.state, RELEASE_STATUSES, "plan"),
      published_at: raw.master.published_at ?? null,
      closed_at: raw.master.closed_at ?? null,
      source_version: raw.master.source_version,
      updated_at: raw.master.updated_at,
    },
    local: {
      story_ids: raw.local.story_ids,
      progress: normalizedProgress(raw.local.progress),
      acceptance_summary: {
        result: acceptanceResult,
        round: raw.local.acceptance_summary.round,
        updated_at: raw.local.acceptance_summary.updated_at ?? "",
      },
      merge_back: {
        status: mergeStatus,
        source: raw.local.merge_back.source,
        target: raw.local.merge_back.target,
        commit: raw.local.merge_back.commit ?? null,
        pr: raw.local.merge_back.pr ?? null,
        proof: proof ? normalizeCollabProof(proof) : null,
        updated_at: raw.local.merge_back.updated_at ?? null,
      },
    },
    stale: raw.stale,
    stale_reason: raw.stale_reason ?? null,
    sync_status: enumOrDefault(raw.sync_status, SYNC_STATUSES, "pending"),
  };
}

export function normalizeExecutionIterationList(page: {
  items: z.infer<typeof ExecutionIterationItemSchema>[];
  next_cursor?: string | null;
  trace_id?: string;
}): CollabListPage<ExecutionIterationItem> {
  return {
    items: page.items.map(normalizeIterationExecutionItem),
    next_cursor: page.next_cursor ?? null,
    ...(page.trace_id ? { trace_id: page.trace_id } : {}),
  };
}

export function normalizeExecutionReleaseList(page: {
  items: z.infer<typeof ExecutionReleaseItemSchema>[];
  next_cursor?: string | null;
  trace_id?: string;
}): CollabListPage<ExecutionReleaseItem> {
  return {
    items: page.items.map(normalizeExecutionReleaseItem),
    next_cursor: page.next_cursor ?? null,
    ...(page.trace_id ? { trace_id: page.trace_id } : {}),
  };
}

export function normalizeReleaseMergeResult(
  raw: z.infer<typeof ReleaseMergeResultSchema>,
): ReleaseMergeResult {
  const mb = raw.merge_back;
  const status = (MERGE_BACK_STATUSES as readonly string[]).includes(mb.status)
    ? (mb.status as MergeBack["status"])
    : "pending";
  return {
    release_id: raw.release_id,
    merge_back: {
      status,
      source: mb.source,
      target: mb.target,
      commit: mb.commit ?? null,
      pr: mb.pr ?? null,
      proof: mb.proof ? normalizeCollabProof(mb.proof) : null,
      updated_at: mb.updated_at ?? null,
    },
    missing_gate_items: raw.missing_gate_items.map((item) => ({
      gate_id: item.gate_id,
      stage: item.stage,
      status: item.status,
      reason: item.reason,
    })),
    required_merge_satisfied: raw.required_merge_satisfied,
  };
}

export function normalizeReleaseMergeEnvelope(raw: {
  data: z.infer<typeof ReleaseMergeResultSchema>;
  allowed_actions?: string[] | null;
  trace_id?: string;
}): CollabEnvelope<ReleaseMergeResult> {
  return {
    data: normalizeReleaseMergeResult(raw.data),
    allowed_actions: raw.allowed_actions ?? [],
    trace_id: raw.trace_id ?? "",
  };
}
