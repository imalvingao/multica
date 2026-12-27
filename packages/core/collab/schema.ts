import { z } from "zod";
import type { CollabEnvelope, CollabListPage, CollabScope, Iteration, Release } from "./types";

/**
 * Lenient response schemas (per repo convention: unknown server enums still
 * parse as strings, optional fields get defaults). The UI never trusts
 * `as T` on wire payloads.
 */
export const CollabScopeSchema = z.object({
  kind: z.string(),
  tenant_id: z.string(),
  workspace_id: z.string().nullish(),
  project_id: z.string().nullish(),
});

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
