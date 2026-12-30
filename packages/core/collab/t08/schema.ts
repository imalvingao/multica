/**
 * Lenient Zod schemas for the Collab v1 payloads this slice consumes.
 *
 * Only envelope fields fixed by docs/collab-v1-contract.md (id, rev, data,
 * items, allowed_actions, trace_id) are treated as stable. Business fields
 * accept common aliases and stay optional so an unfamiliar response degrades
 * to a usable projection instead of throwing.
 */
import { z } from "zod";
import { parseWithFallback } from "../../api/schema";
import type {
  AttachmentInfo,
  BaselineOption,
  CollabList,
  Epic,
  SolutionType,
  SolutionVersion,
  StorySummary,
} from "./types";

const nullableString = z.string().nullable().optional();
const nullableNumber = z.coerce.number().nullable().optional();

const idLike = z.union([z.string(), z.object({ id: z.string() })]);
const idList = z.array(idLike).optional();

const RawEpicSchema = z.object({
  id: z.string(),
  rev: z.coerce.number().optional(),
  code: nullableString,
  title: nullableString,
  name: nullableString,
  state: nullableString,
  status: nullableString,
  baseline: nullableString,
  baseline_id: nullableString,
  requirement: nullableString,
  requirement_id: nullableString,
  requirement_title: nullableString,
  requirement_name: nullableString,
  owner: idLike.nullable().optional(),
  owner_id: nullableString,
  followers: idList,
  progress: z.union([z.number(), z.object({ percent: z.number().optional(), total: z.number().optional(), done: z.number().optional() })]).nullable().optional(),
  created_at: nullableString,
  updated_at: nullableString,
  archived_at: nullableString,
  allowed_actions: z.array(z.string()).optional(),
});

const RawEpicEnvelopeSchema = z.object({
  data: RawEpicSchema,
  allowed_actions: z.array(z.string()).optional(),
  trace_id: nullableString,
});

const RawEpicListSchema = z.object({
  items: z.array(RawEpicSchema),
  next_cursor: nullableString,
  trace_id: nullableString,
});

const RawFileSchema = z.union([
  z.string(),
  z.object({
    id: z.string(),
    name: nullableString,
    filename: nullableString,
    file_name: nullableString,
    content_type: nullableString,
    mime_type: nullableString,
    size: nullableNumber,
  }),
]);

const RawSolutionSchema = z.object({
  id: z.string(),
  rev: z.coerce.number().optional(),
  epic: idLike.nullable().optional(),
  epic_id: nullableString,
  type: nullableString,
  no: z.union([z.string(), z.number()]).nullable().optional(),
  version_no: z.union([z.string(), z.number()]).nullable().optional(),
  tag: nullableString,
  reason: nullableString,
  change_note: nullableString,
  description: nullableString,
  file: RawFileSchema.nullable().optional(),
  file_id: nullableString,
  file_name: nullableString,
  file_content_type: nullableString,
  file_size: nullableNumber,
  active: z.boolean().optional(),
  is_active: z.boolean().optional(),
  state: nullableString,
  stale: z.boolean().optional(),
  stale_reason: nullableString,
  activated_by: idLike.nullable().optional(),
  activated_at: nullableString,
  activation_reason: nullableString,
  archived_at: nullableString,
  created_by: idLike.nullable().optional(),
  creator: idLike.nullable().optional(),
  created_at: nullableString,
  updated_at: nullableString,
  allowed_actions: z.array(z.string()).optional(),
});

const RawSolutionEnvelopeSchema = z.object({
  data: RawSolutionSchema,
  allowed_actions: z.array(z.string()).optional(),
  trace_id: nullableString,
});

const RawSolutionListSchema = z.object({
  items: z.array(RawSolutionSchema),
  next_cursor: nullableString,
  trace_id: nullableString,
});

const RawStorySchema = z.object({
  id: z.string(),
  rev: z.coerce.number().optional(),
  epic: idLike.nullable().optional(),
  epic_id: nullableString,
  type: nullableString,
  title: nullableString,
  name: nullableString,
  state: nullableString,
  status: nullableString,
  owner_type: nullableString,
  owner_id: nullableString,
  owner: idLike.nullable().optional(),
  solution_refs: z.array(z.union([idLike, z.object({ id: z.string().optional(), solution_id: z.string().optional(), version_id: z.string().optional() })])).optional(),
  solution_ref: idLike.nullable().optional(),
  solution: idLike.nullable().optional(),
  baseline_id: nullableString,
  stale: z.boolean().optional(),
  stale_reason: nullableString,
  progress: nullableNumber,
});

const RawStoryListSchema = z.object({
  items: z.array(RawStorySchema),
  next_cursor: nullableString,
  trace_id: nullableString,
});

const RawAttachmentSchema = z.object({
  id: z.string(),
  name: nullableString,
  filename: nullableString,
  file_name: nullableString,
  content_type: nullableString,
  mime_type: nullableString,
  size: nullableNumber,
  size_bytes: nullableNumber,
});

const RawAttachmentEnvelopeSchema = z.object({
  data: RawAttachmentSchema,
  allowed_actions: z.array(z.string()).optional(),
  trace_id: nullableString,
});

const RawBaselineSchema = z.object({
  id: z.string(),
  no: z.union([z.string(), z.number()]).nullable().optional(),
  number: z.union([z.string(), z.number()]).nullable().optional(),
  requirement_id: nullableString,
  requirement_title: nullableString,
  title: nullableString,
  state: nullableString,
  status: nullableString,
  confirmed: z.boolean().optional(),
  scope: z.unknown().optional(),
});

const RawBaselineListSchema = z.object({
  items: z.array(RawBaselineSchema),
  next_cursor: nullableString,
  trace_id: nullableString,
});

function idOf(value: unknown): string | null {
  if (typeof value === "string") return value || null;
  if (value && typeof value === "object" && "id" in value) {
    const id = (value as { id?: unknown }).id;
    return typeof id === "string" && id ? id : null;
  }
  return null;
}

function progressOf(value: unknown): number | null {
  if (typeof value === "number" && Number.isFinite(value)) {
    return Math.max(0, Math.min(100, Math.round(value)));
  }
  if (value && typeof value === "object") {
    const p = value as { percent?: number; total?: number; done?: number };
    if (typeof p.percent === "number" && Number.isFinite(p.percent)) {
      return Math.max(0, Math.min(100, Math.round(p.percent)));
    }
    if (typeof p.total === "number" && typeof p.done === "number" && p.total > 0) {
      return Math.max(0, Math.min(100, Math.round((p.done / p.total) * 100)));
    }
  }
  return null;
}

function nonEmpty(...values: (string | null | undefined)[]): string | null {
  for (const value of values) {
    if (typeof value === "string" && value.trim()) return value;
  }
  return null;
}

type RawEpic = z.infer<typeof RawEpicSchema>;
function normalizeEpic(raw: RawEpic, allowedActions: string[] | null = null): Epic {
  return {
    id: raw.id,
    rev: raw.rev ?? 0,
    code: nonEmpty(raw.code),
    title: nonEmpty(raw.title, raw.name) ?? "",
    state: nonEmpty(raw.state, raw.status) ?? "draft",
    baselineId: nonEmpty(raw.baseline_id, raw.baseline),
    requirementId: nonEmpty(raw.requirement_id, raw.requirement),
    requirementTitle: nonEmpty(raw.requirement_title, raw.requirement_name),
    ownerId: nonEmpty(raw.owner_id, idOf(raw.owner)),
    followers: (raw.followers ?? []).map(idOf).filter((v): v is string => !!v),
    progress: progressOf(raw.progress),
    createdAt: nonEmpty(raw.created_at),
    updatedAt: nonEmpty(raw.updated_at),
    archivedAt: nonEmpty(raw.archived_at),
    allowedActions,
  };
}

function attachmentName(raw: z.infer<typeof RawAttachmentSchema>): string {
  return nonEmpty(raw.name, raw.filename, raw.file_name) ?? raw.id;
}

function normalizeAttachment(raw: z.infer<typeof RawAttachmentSchema>): AttachmentInfo {
  return {
    id: raw.id,
    name: attachmentName(raw),
    contentType: nonEmpty(raw.content_type, raw.mime_type),
    size: raw.size ?? raw.size_bytes ?? null,
  };
}

type RawSolution = z.infer<typeof RawSolutionSchema>;
function normalizeSolution(raw: RawSolution, allowedActions: string[] | null = null): SolutionVersion {
  const file =
    raw.file && typeof raw.file === "object"
      ? raw.file
      : null;
  const fileId = nonEmpty(file?.id, typeof raw.file === "string" ? raw.file : null, raw.file_id);
  const active = raw.active ?? raw.is_active ?? (raw.state ? raw.state === "active" : false);
  return {
    id: raw.id,
    rev: raw.rev ?? 0,
    epicId: nonEmpty(raw.epic_id, idOf(raw.epic)) ?? "",
    type: (nonEmpty(raw.type) === "product" ? "product" : "tech") satisfies SolutionType,
    no: nonEmpty(
      raw.no !== null && raw.no !== undefined ? String(raw.no) : null,
      raw.version_no !== null && raw.version_no !== undefined ? String(raw.version_no) : null,
    ) ?? "",
    tag: nonEmpty(raw.tag) ?? "",
    reason: nonEmpty(raw.reason, raw.change_note, raw.description) ?? "",
    fileId,
    fileName: nonEmpty(file?.name, file?.filename, file?.file_name, raw.file_name),
    fileContentType: nonEmpty(file?.content_type, file?.mime_type, raw.file_content_type),
    fileSize: file?.size ?? raw.file_size ?? null,
    active,
    state: nonEmpty(raw.state) ?? (active ? "active" : null),
    stale: raw.stale ?? (!active && !!raw.stale_reason),
    staleReason: nonEmpty(raw.stale_reason),
    activatedBy: nonEmpty(idOf(raw.activated_by)),
    activatedAt: nonEmpty(raw.activated_at),
    activationReason: nonEmpty(raw.activation_reason),
    archivedAt: nonEmpty(raw.archived_at),
    createdBy: nonEmpty(idOf(raw.created_by), idOf(raw.creator)),
    createdAt: nonEmpty(raw.created_at),
    allowedActions,
  };
}

type RawStory = z.infer<typeof RawStorySchema>;
function normalizeStory(raw: RawStory): StorySummary {
  const refs: string[] = [];
  if (raw.solution_refs) {
    for (const ref of raw.solution_refs) {
      const id = typeof ref === "string"
        ? ref
        : "solution_id" in ref
          ? ref.solution_id ?? ref.id ?? ref.version_id ?? null
          : idOf(ref);
      if (id) refs.push(id);
    }
  }
  const solo = idOf(raw.solution_ref) ?? idOf(raw.solution);
  if (solo && !refs.includes(solo)) refs.push(solo);
  const type: StorySummary["type"] = nonEmpty(raw.type) === "enabler_story" ? "enabler_story" : "user_story";
  return {
    id: raw.id,
    rev: raw.rev ?? 0,
    epicId: nonEmpty(raw.epic_id, idOf(raw.epic)) ?? "",
    type,
    title: nonEmpty(raw.title, raw.name) ?? "",
    state: nonEmpty(raw.state, raw.status) ?? "draft",
    ownerType: nonEmpty(raw.owner_type),
    ownerId: nonEmpty(raw.owner_id, idOf(raw.owner)),
    solutionRefs: refs,
    baselineId: nonEmpty(raw.baseline_id),
    stale: raw.stale ?? !!raw.stale_reason,
    staleReason: nonEmpty(raw.stale_reason),
    progress: progressOf(raw.progress),
    allowedActions: null,
  };
}

function normalizeBaseline(raw: z.infer<typeof RawBaselineSchema>): BaselineOption {
  const state = nonEmpty(raw.state, raw.status);
  const confirmed = raw.confirmed ?? (state === "confirmed" || state === "baselined");
  return {
    id: raw.id,
    no: raw.no !== null && raw.no !== undefined ? String(raw.no) : raw.number !== null && raw.number !== undefined ? String(raw.number) : null,
    requirementId: nonEmpty(raw.requirement_id),
    requirementTitle: nonEmpty(raw.requirement_title, raw.title),
    state,
    confirmed,
  };
}

const EMPTY_EPIC: Epic = {
  id: "",
  rev: 0,
  code: null,
  title: "",
  state: "draft",
  baselineId: null,
  requirementId: null,
  requirementTitle: null,
  ownerId: null,
  followers: [],
  progress: null,
  createdAt: null,
  updatedAt: null,
  archivedAt: null,
  allowedActions: [],
};

export function parseEpicEnvelope(raw: unknown, endpoint: string): Epic {
  const parsed = parseWithFallback<z.infer<typeof RawEpicEnvelopeSchema> | null>(
    raw,
    RawEpicEnvelopeSchema,
    null,
    { endpoint },
  );
  if (!parsed) return EMPTY_EPIC;
  return normalizeEpic(parsed.data, parsed.allowed_actions ?? null);
}

export function parseEpicList(raw: unknown, endpoint: string): CollabList<Epic> {
  const parsed = parseWithFallback<z.infer<typeof RawEpicListSchema>>(
    raw,
    RawEpicListSchema,
    { items: [], next_cursor: null, trace_id: null },
    { endpoint },
  );
  return {
    items: parsed.items.map((item) => normalizeEpic(item, item.allowed_actions ?? null)),
    nextCursor: parsed.next_cursor ?? null,
    traceId: parsed.trace_id ?? null,
  };
}

export function parseSolutionEnvelope(raw: unknown, endpoint: string): SolutionVersion | null {
  const parsed = parseWithFallback<z.infer<typeof RawSolutionEnvelopeSchema> | null>(
    raw,
    RawSolutionEnvelopeSchema,
    null,
    { endpoint },
  );
  if (!parsed) return null;
  return normalizeSolution(parsed.data, parsed.allowed_actions ?? null);
}

export function parseSolutionList(raw: unknown, endpoint: string): CollabList<SolutionVersion> {
  const parsed = parseWithFallback<z.infer<typeof RawSolutionListSchema>>(
    raw,
    RawSolutionListSchema,
    { items: [], next_cursor: null, trace_id: null },
    { endpoint },
  );
  return {
    items: parsed.items.map((item) => normalizeSolution(item, item.allowed_actions ?? null)),
    nextCursor: parsed.next_cursor ?? null,
    traceId: parsed.trace_id ?? null,
  };
}

export function parseStoryList(raw: unknown, endpoint: string): CollabList<StorySummary> {
  const parsed = parseWithFallback<z.infer<typeof RawStoryListSchema>>(
    raw,
    RawStoryListSchema,
    { items: [], next_cursor: null, trace_id: null },
    { endpoint },
  );
  return {
    items: parsed.items.map(normalizeStory),
    nextCursor: parsed.next_cursor ?? null,
    traceId: parsed.trace_id ?? null,
  };
}

export function parseAttachmentEnvelope(raw: unknown, endpoint: string): AttachmentInfo | null {
  const parsed = parseWithFallback<z.infer<typeof RawAttachmentEnvelopeSchema> | null>(
    raw,
    RawAttachmentEnvelopeSchema,
    null,
    { endpoint },
  );
  if (!parsed) return null;
  return normalizeAttachment(parsed.data);
}

export function parseBaselineList(raw: unknown, endpoint: string): CollabList<BaselineOption> {
  const parsed = parseWithFallback<z.infer<typeof RawBaselineListSchema>>(
    raw,
    RawBaselineListSchema,
    { items: [], next_cursor: null, trace_id: null },
    { endpoint },
  );
  return {
    items: parsed.items.map(normalizeBaseline),
    nextCursor: parsed.next_cursor ?? null,
    traceId: parsed.trace_id ?? null,
  };
}
