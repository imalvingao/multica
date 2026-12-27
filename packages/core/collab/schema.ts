import { z } from "zod";

/**
 * Collaboration domain contract v0.1 — story slice (T-09b) schemas.
 *
 * The contract fixes the envelopes, error codes, pagination, scope, proof and
 * idempotency rules, but only summarizes the story request/response shapes.
 * These schemas are therefore deliberately lenient: every optional field
 * carries a default, unknown enum values degrade to a safe fallback, and the
 * envelope unwraps `data` / `story` aliases so a newer or slightly diverging
 * backend keeps the page alive.
 */

const optionalString = z.preprocess(
  (value) => (value == null ? undefined : typeof value === "string" ? value : String(value)),
  z.string().optional(),
);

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

export const COLLAB_SCOPE_KINDS = ["tenant", "workspace", "project"] as const;
export type CollabScopeKind = (typeof COLLAB_SCOPE_KINDS)[number];

export const STORY_TYPES = ["user_story", "enabler_story"] as const;
export type StoryType = (typeof STORY_TYPES)[number];

export const RECEIVER_KINDS = ["user", "agent"] as const;
export type ReceiverKind = (typeof RECEIVER_KINDS)[number];

export const PROOF_TYPES = ["file", "link", "text", "commit", "pr", "test", "run"] as const;
export type ProofType = (typeof PROOF_TYPES)[number];

export const ACCEPTANCE_RESULTS = ["pending", "passed", "returned", "exempt", "rejected"] as const;
export type AcceptanceResult = (typeof ACCEPTANCE_RESULTS)[number];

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

export const ProofSchema = z
  .object({
    type: stringWithDefault("text"),
    ref: stringWithDefault(""),
    note: nullableString.default(null),
    url: nullableString.default(null),
  })
  .loose();
export type Proof = z.infer<typeof ProofSchema>;

export const SolutionRefSchema = z.preprocess(
  (value) => {
    if (typeof value === "string") return { id: value };
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    const raw = value as Record<string, unknown>;
    const id = raw.id ?? raw.solution_id ?? raw.ref ?? "";
    const active = typeof raw.active === "boolean" ? raw.active : undefined;
    const stale =
      typeof raw.stale === "boolean"
        ? raw.stale
        : typeof raw.is_stale === "boolean"
          ? raw.is_stale
          : active === false
            ? true
            : undefined;
    return { ...raw, id, stale };
  },
  z
    .object({
      id: stringWithDefault(""),
      type: nullableString.default(null),
      no: z.preprocess(
        (value) => (typeof value === "number" || typeof value === "string" ? value : undefined),
        z.union([z.number(), z.string()]).nullable(),
      ).default(null),
      tag: nullableString.default(null),
      stale: boolWithDefault(false),
    }),
);
export type SolutionRef = z.infer<typeof SolutionRefSchema>;

export const ReceiverSchema = z
  .object({
    kind: ReceiverKindSchema.default("user"),
    id: stringWithDefault(""),
    name: nullableString.default(null),
    email: nullableString.default(null),
  })
  .loose();
export type Receiver = z.infer<typeof ReceiverSchema>;

export const IssueRefSchema = z.preprocess(
  (value) => {
    if (typeof value === "string") return { id: value, identifier: value };
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    const raw = value as Record<string, unknown>;
    return {
      ...raw,
      identifier: raw.identifier ?? raw.key ?? raw.issue_identifier ?? "",
    };
  },
  z
    .object({
      id: stringWithDefault(""),
      identifier: stringWithDefault(""),
      title: nullableString.default(null),
      status: nullableString.default(null),
      url: nullableString.default(null),
    })
    .loose(),
);
export type IssueRef = z.infer<typeof IssueRefSchema>;

export const RunRefSchema = z.preprocess(
  (value) => {
    if (typeof value === "string") return { id: value };
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    const raw = value as Record<string, unknown>;
    return {
      ...raw,
      issue_identifier:
        raw.issue_identifier ??
        (typeof raw.issue === "object" && raw.issue && !Array.isArray(raw.issue)
          ? (raw.issue as Record<string, unknown>).identifier ?? null
          : null),
    };
  },
  z
    .object({
      id: stringWithDefault(""),
      issue_id: nullableString.default(null),
      issue_identifier: nullableString.default(null),
      agent_id: nullableString.default(null),
      agent_name: nullableString.default(null),
      status: nullableString.default(null),
      started_at: nullableString.default(null),
      completed_at: nullableString.default(null),
      url: nullableString.default(null),
    })
    .loose(),
);
export type RunRef = z.infer<typeof RunRefSchema>;

export const CheckRecordSchema = z
  .object({
    id: stringWithDefault(""),
    name: nullableString.default(null),
    status: nullableString.default(null),
    note: nullableString.default(null),
    at: nullableString.default(null),
    proof: ProofSchema.nullable().default(null),
  })
  .loose();
export type CheckRecord = z.infer<typeof CheckRecordSchema>;

export const StateOptionSchema = z
  .object({
    key: stringWithDefault(""),
    label: nullableString.default(null),
    category: nullableString.default(null),
  })
  .loose();
export type StateOption = z.infer<typeof StateOptionSchema>;

export const StoryLinksSchema = z
  .object({
    issue: IssueRefSchema.nullable().default(null),
    sub_issues: listOf(IssueRefSchema),
    iteration: z
      .object({ id: stringWithDefault(""), title: nullableString.default(null) })
      .loose()
      .nullable()
      .default(null),
    release: z
      .object({ id: stringWithDefault(""), title: nullableString.default(null) })
      .loose()
      .nullable()
      .default(null),
  })
  .loose();
export type StoryLinks = z.infer<typeof StoryLinksSchema>;

export const StoryDispatchSchema = z
  .object({
    assignee: ReceiverSchema.nullable().default(null),
    stage: nullableString.default(null),
    main_issue: IssueRefSchema.nullable().default(null),
    sub_issues: listOf(IssueRefSchema),
    dispatched_at: nullableString.default(null),
  })
  .loose();
export type StoryDispatch = z.infer<typeof StoryDispatchSchema>;

const CriteriaSchema = z.preprocess(
  (value) => {
    if (!Array.isArray(value)) return [];
    return value.map((item) => {
      if (typeof item === "string") return item;
      if (item && typeof item === "object" && !Array.isArray(item)) {
        const raw = item as Record<string, unknown>;
        const text = raw.text ?? raw.description ?? raw.label ?? raw.title ?? "";
        return typeof text === "string" ? text : String(text);
      }
      return item == null ? "" : String(item);
    });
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
    const linksRaw =
      raw.links && typeof raw.links === "object" && !Array.isArray(raw.links)
        ? (raw.links as Record<string, unknown>)
        : {};
    const dispatchRaw =
      raw.dispatch ?? raw.dispatch_result ?? raw.execution ?? null;
    const mainIssue = linksRaw.issue ?? raw.main_issue ?? raw.issue ?? null;
    const subIssues = linksRaw.sub_issues ?? linksRaw.subIssues ?? raw.sub_issues ?? undefined;
    return {
      ...raw,
      epic_id: raw.epic_id ?? raw.epic ?? undefined,
      iteration_id:
        raw.iteration_id ??
        (typeof linksRaw.iteration === "string"
          ? linksRaw.iteration
          : (linksRaw.iteration as Record<string, unknown> | null | undefined)?.id) ??
        undefined,
      release_id:
        raw.release_id ??
        (typeof linksRaw.release === "string"
          ? linksRaw.release
          : (linksRaw.release as Record<string, unknown> | null | undefined)?.id) ??
        undefined,
      links: { ...linksRaw, issue: mainIssue ?? null, sub_issues: subIssues },
      dispatch: dispatchRaw,
      state_label: raw.state_label ?? raw.state_name ?? undefined,
      epic_state: raw.epic_state ?? undefined,
      allowed_actions: raw.allowed_actions ?? undefined,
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
      title: stringWithDefault(""),
      description: nullableString.default(null),
      type: StoryTypeSchema.default("user_story"),
      state: stringWithDefault(""),
      state_label: nullableString.default(null),
      epic_state: nullableString.default(null),
      state_options: listOf(StateOptionSchema),
      epic_id: optionalString,
      epic: z
        .object({ id: stringWithDefault(""), title: nullableString.default(null) })
        .loose()
        .nullable()
        .default(null),
      owner: ReceiverSchema.default({ kind: "user", id: "", name: null, email: null }),
      followers: listOf(ReceiverSchema),
      iteration_id: nullableString.default(null),
      release_id: nullableString.default(null),
      solution_refs: listOf(SolutionRefSchema),
      criteria: CriteriaSchema,
      custom: CustomSchema,
      links: StoryLinksSchema.default({
        issue: null,
        sub_issues: [],
        iteration: null,
        release: null,
      }),
      runs: listOf(RunRefSchema),
      evidence: listOf(ProofSchema),
      check_records: listOf(CheckRecordSchema),
      dispatch: StoryDispatchSchema.nullable().default(null),
      allowed_actions: listOf(z.string()),
      created_at: nullableString.default(null),
      updated_at: nullableString.default(null),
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
      const data = dataRaw && typeof dataRaw === "object" && !Array.isArray(dataRaw) ? (dataRaw as Record<string, unknown>) : {};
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
        return { items: value, next_cursor: null, allowed_actions: [], trace_id: null };
      }
      if (!value || typeof value !== "object") {
        return { items: [], next_cursor: null, allowed_actions: [], trace_id: null };
      }
      const raw = value as Record<string, unknown>;
      const items = Array.isArray(raw.items)
        ? raw.items
        : Array.isArray(raw.data)
          ? raw.data
          : Array.isArray(raw.stories)
            ? raw.stories
            : [];
      const nextCursor =
        typeof raw.next_cursor === "string" && raw.next_cursor.length > 0
          ? raw.next_cursor
          : null;
      return {
        items,
        next_cursor: nextCursor,
        allowed_actions: pickAllowedActions(raw, {}),
        trace_id: pickTraceId(raw),
      };
    },
    z.object({
      items: listOf(StorySchema),
      next_cursor: nullableString.default(null),
      allowed_actions: listOf(z.string()),
      trace_id: nullableString.default(null),
    }),
  )
  .transform((value) => ({
    items: value.items.map((item) => ({
      ...item,
      allowed_actions: item.allowed_actions.length > 0 ? item.allowed_actions : value.allowed_actions,
    })),
    next_cursor: value.next_cursor,
    allowed_actions: value.allowed_actions,
    trace_id: value.trace_id,
  }));
export interface StoryListResult {
  items: Story[];
  next_cursor: string | null;
  allowed_actions: string[];
  trace_id: string | null;
}

export const EMPTY_STORY_FALLBACK = (id = ""): Story => ({
  id,
  rev: 1,
  scope: { kind: "tenant", tenant_id: "", workspace_id: null, project_id: null },
  code: null,
  title: "",
  description: null,
  type: "user_story",
  state: "",
  state_label: null,
  epic_state: null,
  state_options: [],
  epic_id: undefined,
  epic: null,
  owner: { kind: "user", id: "", name: null, email: null },
  followers: [],
  iteration_id: null,
  release_id: null,
  solution_refs: [],
  criteria: [],
  custom: {},
  links: { issue: null, sub_issues: [], iteration: null, release: null },
  runs: [],
  evidence: [],
  check_records: [],
  dispatch: null,
  allowed_actions: [],
  created_at: null,
  updated_at: null,
});

export const EMPTY_STORY_LIST_FALLBACK: StoryListResult = {
  items: [],
  next_cursor: null,
  allowed_actions: [],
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
  owner_kind?: ReceiverKind;
  owner_id?: string;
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
  title: string;
  description?: string | null;
  type: StoryType;
  epic_id: string;
  owner: Receiver;
  followers?: Receiver[];
  iteration_id?: string | null;
  release_id?: string | null;
  solution_refs?: SolutionRef[];
  criteria?: string[];
  custom?: Record<string, unknown>;
}

export interface StoryPatchInput {
  title?: string;
  description?: string | null;
  type?: StoryType;
  epic_id?: string;
  owner?: Receiver;
  followers?: Receiver[];
  iteration_id?: string | null;
  release_id?: string | null;
  solution_refs?: SolutionRef[];
  criteria?: string[];
  custom?: Record<string, unknown>;
  state?: string;
}

export interface StoryLinkInput {
  issue?: string;
  iteration?: string;
  release?: string;
  primary?: boolean;
}

export interface StoryDispatchInput {
  assignee: Receiver;
  stage: string;
}

export function parseSolutionRefLines(text: string): SolutionRef[] {
  return text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0)
    .map((line) => {
      const [id, type, no, tag] = line.split("|").map((part) => part.trim());
      const parsed: SolutionRef = {
        id: id ?? "",
        type: type || null,
        no: no ? (/^\d+$/.test(no) ? Number(no) : no) : null,
        tag: tag || null,
        stale: false,
      };
      return parsed;
    })
    .filter((ref) => ref.id.length > 0);
}

export function formatSolutionRefLines(refs: SolutionRef[]): string {
  return refs
    .map((ref) =>
      [ref.id, ref.type ?? "", ref.no == null ? "" : String(ref.no), ref.tag ?? ""]
        .join(" | ")
        .replace(/\s*\|\s*$/, "")
        .trim(),
    )
    .join("\n");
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
